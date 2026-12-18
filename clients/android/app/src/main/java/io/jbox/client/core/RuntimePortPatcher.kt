package io.jbox.client.core

import java.io.File
import org.json.JSONArray
import org.json.JSONObject

/**
 * Rebinds the listener ports of a generated kernel config to freshly allocated
 * loopback ports (the defaults 7890 / 19090 collide with other proxy apps).
 *
 * Only the local inbound listener and the controller endpoint are rewritten; node
 * (outbound server) ports are never touched.
 *  - Sing-Box JSON:  inbounds[type = mixed|http|socks].listen_port,
 *                    experimental.clash_api.external_controller
 *  - Mihomo YAML:    top-level `mixed-port` / `external-controller` keys only
 *                    (anchored to column 0, so nested `port:` of proxies never match)
 */
object RuntimePortPatcher {

    class PatchException(message: String) : IllegalStateException(message)

    /** Address without scheme, e.g. "127.0.0.1:19090". Returns null when no port is present. */
    fun portOf(controllerAddr: String): Int? {
        val trimmed = controllerAddr.trim().removePrefix("http://").removePrefix("https://").trimEnd('/')
        val idx = trimmed.lastIndexOf(':')
        return if (idx < 0) null else trimmed.substring(idx + 1).toIntOrNull()
    }

    fun buildControllerAddr(port: Int): String = "127.0.0.1:$port"

    /**
     * Rewrites [configFile] in place so the mixed inbound listens on [mixedPort] and the
     * controller API on [controllerAddr]. Fails closed: if the expected keys cannot be
     * located and verified, the config is left untouched and an error is returned.
     */
    fun apply(
        configFile: File,
        kernel: String,
        mixedPort: Int,
        controllerAddr: String
    ): Result<Unit> = runCatching {
        val name = configFile.name.lowercase()
        when {
            kernel == ClientPrefs.KERNEL_MIHOMO || name.endsWith(".yaml") || name.endsWith(".yml") ->
                patchMihomoYaml(configFile, mixedPort, controllerAddr)
            else -> patchSingBoxJson(configFile, mixedPort, controllerAddr)
        }
    }

    private fun patchSingBoxJson(file: File, mixedPort: Int, controllerAddr: String) {
        val root = JSONObject(file.readText())
        var patchedInbounds = 0
        val inbounds = root.optJSONArray("inbounds")
        if (inbounds != null) {
            for (i in 0 until inbounds.length()) {
                val inbound = inbounds.optJSONObject(i) ?: continue
                val type = inbound.optString("type")
                val tag = inbound.optString("tag")
                if (type !in setOf("mixed", "http", "socks")) continue
                if (tag.startsWith("ai-probe")) continue
                inbound.put("listen_port", mixedPort)
                patchedInbounds++
            }
        }
        if (patchedInbounds == 0) {
            throw PatchException("Sing-Box 配置中找不到可替换的 mixed/http 入站监听端口")
        }

        val experimental = root.optJSONObject("experimental")
            ?: throw PatchException("Sing-Box 配置缺少 experimental.clash_api")
        val clashApi = experimental.optJSONObject("clash_api")
            ?: throw PatchException("Sing-Box 配置缺少 experimental.clash_api")
        clashApi.put("external_controller", controllerAddr)

        file.writeText(root.toString(2))
    }

    // Top-level YAML key: column 0, no leading space / list dash. The bundled config is
    // emitted by gopkg.in/yaml.v3, which indents nested mappings, so node ports can't match.
    private val yamlMixedPort = Regex("^(mixed-port:[ \\t]*['\"]?)(\\d+)(['\"]?[ \\t]*)$", RegexOption.MULTILINE)
    private val yamlController = Regex("^(external-controller:[ \\t]*['\"]?)([^'\"\\s#]+)(['\"]?[ \\t]*)$", RegexOption.MULTILINE)

    private fun patchMihomoYaml(file: File, mixedPort: Int, controllerAddr: String) {
        val text = file.readText()
        var count = 0
        val out = yamlMixedPort.replace(text) { m ->
            count++
            "${m.groupValues[1]}$mixedPort${m.groupValues[3]}"
        }
        if (count != 1) {
            throw PatchException("Mihomo 配置中 mixed-port 键数量异常 ($count)，无法安全替换端口")
        }
        count = 0
        val out2 = yamlController.replace(out) { m ->
            count++
            "${m.groupValues[1]}$controllerAddr${m.groupValues[3]}"
        }
        if (count != 1) {
            throw PatchException("Mihomo 配置中 external-controller 键数量异常 ($count)，无法安全替换端口")
        }
        file.writeText(out2)
    }

    /** Verifies a config really listens where expected. Read-only. */
    fun verify(file: File, kernel: String, mixedPort: Int, controllerAddr: String): Boolean = runCatching {
        val text = file.readText()
        if (kernel == ClientPrefs.KERNEL_MIHOMO) {
            val p = Regex("^mixed-port:[ \\t]*['\"]?(\\d+)", RegexOption.MULTILINE).find(text)?.groupValues?.get(1)?.toIntOrNull()
            val c = Regex("^external-controller:[ \\t]*['\"]?([^'\"\\s#]+)", RegexOption.MULTILINE).find(text)?.groupValues?.get(1)
            p == mixedPort && c == controllerAddr
        } else {
            val root = JSONObject(text)
            val inb = root.optJSONArray("inbounds") ?: JSONArray()
            val okIn = (0 until inb.length()).any { i ->
                val o = inb.optJSONObject(i) ?: return@any false
                o.optString("type") in setOf("mixed", "http", "socks") &&
                    !o.optString("tag").startsWith("ai-probe") &&
                    o.optInt("listen_port", -1) == mixedPort
            }
            val ctrl = root.optJSONObject("experimental")?.optJSONObject("clash_api")?.optString("external_controller")
            okIn && ctrl == controllerAddr
        }
    }.getOrDefault(false)
}
