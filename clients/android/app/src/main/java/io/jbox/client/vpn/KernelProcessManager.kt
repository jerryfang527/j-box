package io.jbox.client.vpn

import android.content.Context
import io.jbox.client.core.ClientPrefs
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
import java.net.InetSocketAddress
import java.net.Socket

/**
 * Manages the lifecycle of the bundled Sing-Box (libsingbox.so) or Mihomo (libmihomo.so)
 * child process executed from applicationInfo.nativeLibraryDir.
 */
object KernelProcessManager {
    private const val MAX_LOG_LINES = 500
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    @Volatile
    private var process: Process? = null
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

    @Synchronized
    fun start(
        context: Context,
        kernel: String,
        configPath: String,
        workDir: File,
        mixedPort: Int
    ): Result<Unit> {
        stop()

        val nativeDir = context.applicationInfo.nativeLibraryDir
        val binaryName = if (kernel == ClientPrefs.KERNEL_MIHOMO) "libmihomo.so" else "libsingbox.so"
        val binFile = File(nativeDir, binaryName)
        if (!binFile.exists()) {
            return Result.failure(IllegalStateException("找不到内核文件: ${binFile.absolutePath}"))
        }

        val cmd = if (kernel == ClientPrefs.KERNEL_MIHOMO) {
            listOf(binFile.absolutePath, "-d", workDir.absolutePath, "-f", configPath)
        } else {
            listOf(binFile.absolutePath, "run", "-c", configPath, "-D", workDir.absolutePath)
        }

        appendLog("[J-Box] 启动内核 ($kernel): ${cmd.joinToString(" ")}")

        val pb = ProcessBuilder(cmd)
            .directory(workDir)
            .redirectErrorStream(true)
        pb.environment()["SAFE_PATHS"] = workDir.absolutePath

        val proc = runCatching { pb.start() }.getOrElse {
            appendLog("[J-Box] 启动内核进程失败: ${it.message}")
            return Result.failure(it)
        }
        process = proc

        scope.launch {
            runCatching {
                BufferedReader(InputStreamReader(proc.inputStream)).use { reader ->
                    var line: String? = reader.readLine()
                    while (line != null) {
                        appendLog(line)
                        line = reader.readLine()
                    }
                }
            }
        }

        val deadline = System.currentTimeMillis() + 8000L
        while (System.currentTimeMillis() < deadline) {
            if (!proc.isAlive) {
                val code = runCatching { proc.exitValue() }.getOrDefault(-1)
                return Result.failure(IllegalStateException("内核进程启动后立即退出 (code=$code)，请查看日志"))
            }
            if (isPortOpen("127.0.0.1", mixedPort)) {
                appendLog("[J-Box] 内核就绪，监听端口 127.0.0.1:$mixedPort")
                return Result.success(Unit)
            }
            Thread.sleep(150)
        }

        stop()
        return Result.failure(IllegalStateException("等待内核监听 127.0.0.1:$mixedPort 超时"))
    }

    @Synchronized
    fun stop() {
        val p = process ?: return
        process = null
        runCatching {
            p.destroy()
            Thread.sleep(120)
            if (p.isAlive) p.destroyForcibly()
        }
        appendLog("[J-Box] 内核进程已停止")
    }

    fun isRunning(): Boolean = process?.isAlive == true

    private fun isPortOpen(host: String, port: Int): Boolean {
        return runCatching {
            Socket().use { s ->
                s.connect(InetSocketAddress(host, port), 200)
            }
            true
        }.getOrDefault(false)
    }
}
