package io.jbox.client.vpn

import android.content.Context
import io.jbox.client.core.AndroidSettingsStore
import io.jbox.client.core.ClientPrefs
import io.jbox.client.ui.theme.JBoxStrings
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket

/**
 * Manages the lifecycle of the bundled Sing-Box (libsingbox.so) or Mihomo (libmihomo.so)
 * child process executed from applicationInfo.nativeLibraryDir.
 *
 * Ownership of one child process is modelled by [Session]. A session that ends without
 * [stop] having been called on it first is an *unexpected exit* and is reported through
 * [onUnexpectedExit] (identity check on the session, so a replaced/stopped process can never
 * report the death of a newer one).
 */
object KernelProcessManager {
    private const val MAX_LOG_LINES = 500
    private const val TAIL_LINES = 30

    /** Language of the "[J-Box] …" log lines, taken from the app settings when a kernel starts. */
    @Volatile
    private var logLanguage: String = "zh-CN"

    private fun ls(): JBoxStrings = JBoxStrings.of(logLanguage)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    private class Session(val process: Process) {
        /** Set under the manager lock before the process is destroyed on purpose. */
        @Volatile
        var stopping: Boolean = false
    }

    @Volatile
    private var current: Session? = null

    /**
     * Invoked once on the kernel log reader thread when the running kernel exits on its own
     * (crash, OOM kill, config rejection after startup). Never invoked for a stop/switch.
     * Implementations must return quickly and must not block the reader thread.
     */
    @Volatile
    var onUnexpectedExit: ((exitCode: Int, lastError: String) -> Unit)? = null

    private val logBuffer = ArrayDeque<String>(MAX_LOG_LINES)
    private val _logs = MutableStateFlow<List<String>>(emptyList())
    val logs: StateFlow<List<String>> = _logs.asStateFlow()

    private val ansiRegex = Regex("\\u001B\\[[0-9;]*[a-zA-Z]")

    @Synchronized
    fun appendLog(line: String) {
        val clean = ansiRegex.replace(line, "")
        if (logBuffer.size >= MAX_LOG_LINES) logBuffer.removeFirst()
        logBuffer.addLast(clean)
        _logs.value = logBuffer.toList()
    }

    @Synchronized
    fun clearLogs() {
        logBuffer.clear()
        _logs.value = emptyList()
    }

    /**
     * Asks the OS for a free loopback TCP port. Falls back to [preferred] when the
     * ephemeral allocation cannot be observed (should not happen on Android/Linux).
     */
    fun allocateFreePort(preferred: Int): Int {
        return runCatching {
            ServerSocket(0, 1, InetAddress.getByName("127.0.0.1")).use { it.localPort }
        }.getOrNull()?.takeIf { it in 1024..65535 } ?: preferred
    }

    /**
     * Allocates two distinct free ports (mixed inbound, controller API) so the two
     * listeners can never be handed the same number.
     */
    fun allocatePortPair(preferredMixed: Int, preferredApi: Int): Pair<Int, Int> {
        val mixed = allocateFreePort(preferredMixed)
        var api = allocateFreePort(preferredApi)
        var guard = 0
        while (api == mixed && guard < 5) {
            api = allocateFreePort(if (preferredApi == mixed) preferredApi + 1 else preferredApi)
            guard++
        }
        if (api == mixed) api = mixed + 1
        return mixed to api
    }

    @Synchronized
    fun start(
        context: Context,
        kernel: String,
        configPath: String,
        workDir: File,
        mixedPort: Int
    ): Result<Unit> {
        stop()

        logLanguage = AndroidSettingsStore.load(context).language
        val nativeDir = context.applicationInfo.nativeLibraryDir
        val binaryName = if (kernel == ClientPrefs.KERNEL_MIHOMO) "libmihomo.so" else "libsingbox.so"
        val binFile = File(nativeDir, binaryName)
        if (!binFile.exists()) {
            return Result.failure(IllegalStateException(ls().logKernelFileMissing(binFile.absolutePath)))
        }

        val cmd = if (kernel == ClientPrefs.KERNEL_MIHOMO) {
            listOf(binFile.absolutePath, "-d", workDir.absolutePath, "-f", configPath)
        } else {
            listOf(binFile.absolutePath, "run", "-c", configPath, "-D", workDir.absolutePath)
        }

        appendLog("[J-Box] " + ls().logKernelStart(kernel, cmd.joinToString(" ")))

        val pb = ProcessBuilder(cmd)
            .directory(workDir)
            .redirectErrorStream(true)
        pb.environment()["SAFE_PATHS"] = workDir.absolutePath

        val proc = runCatching { pb.start() }.getOrElse {
            appendLog("[J-Box] " + ls().logKernelStartFailed(it.message.orEmpty()))
            return Result.failure(it)
        }
        val session = Session(proc)
        current = session

        scope.launch {
            val tail = ArrayDeque<String>(TAIL_LINES)
            var lastErrorLine: String? = null
            runCatching {
                BufferedReader(InputStreamReader(proc.inputStream)).use { reader ->
                    var line: String? = reader.readLine()
                    while (line != null) {
                        appendLog(line)
                        if (tail.size >= TAIL_LINES) tail.removeFirst()
                        tail.addLast(line)
                        val lower = line.lowercase()
                        if ("error" in lower || "fatal" in lower || "panic" in lower) {
                            lastErrorLine = line
                        }
                        line = reader.readLine()
                    }
                }
            }
            // stdout+stderr reached EOF: the process is exiting/has exited. Wait for the real code.
            val exitCode = runCatching { proc.waitFor() }.getOrDefault(-1)

            val cb = onUnexpectedExit
            if (!session.stopping && current === session && cb != null) {
                val detail = lastErrorLine ?: tail.lastOrNull { it.isNotBlank() } ?: ""
                appendLog("[J-Box] " + ls().logKernelExited(exitCode))
                runCatching { cb(exitCode, detail.take(300)) }
                    .onFailure { appendLog("[J-Box] " + ls().logExitCallbackFailed(it.message.orEmpty())) }
            }
        }

        val deadline = System.currentTimeMillis() + 8000L
        while (System.currentTimeMillis() < deadline) {
            if (!proc.isAlive) {
                val code = runCatching { proc.exitValue() }.getOrDefault(-1)
                abandon(session)
                return Result.failure(IllegalStateException(ls().errKernelExitedAtStart(code)))
            }
            if (isPortOpen("127.0.0.1", mixedPort)) {
                appendLog("[J-Box] " + ls().logKernelReady(mixedPort))
                return Result.success(Unit)
            }
            Thread.sleep(150)
        }

        stop()
        return Result.failure(IllegalStateException(ls().errKernelListenTimeout(mixedPort)))
    }

    /** Marks a failed startup as intentional so its exit is not reported as unexpected. */
    @Synchronized
    private fun abandon(session: Session) {
        session.stopping = true
        if (current === session) current = null
    }

    @Synchronized
    fun stop() {
        val s = current ?: return
        current = null
        s.stopping = true
        val p = s.process
        runCatching {
            p.destroy()
            Thread.sleep(120)
            if (p.isAlive) p.destroyForcibly()
        }
        appendLog("[J-Box] " + ls().logKernelStopped)
    }

    fun isRunning(): Boolean = current?.process?.isAlive == true

    private fun isPortOpen(host: String, port: Int): Boolean {
        return runCatching {
            Socket().use { s ->
                s.connect(InetSocketAddress(host, port), 200)
            }
            true
        }.getOrDefault(false)
    }
}
