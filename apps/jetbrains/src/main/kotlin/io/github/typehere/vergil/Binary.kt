package io.github.typehere.vergil

import com.intellij.ide.plugins.PluginManagerCore
import com.intellij.openapi.extensions.PluginId
import com.intellij.openapi.util.SystemInfo
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING

/** Finds the vergil binary, as apps/vscode/src/backend.ts does. */
object Binary {
    private val exe = if (SystemInfo.isWindows) "vergil.exe" else "vergil"
    private val plugin get() = PluginManagerCore.getPlugin(PluginId.getId("io.github.typehere.vergil"))
    val version: String get() = plugin?.version.orEmpty()

    /**
     * The explicit setting, then plugin/build/vergil in the project or any
     * parent folder (development), then the binary bundled in the plugin, then
     * the copy shared with the agents, then the PATH.
     */
    fun find(setting: String, root: Path): String {
        if (setting.isNotBlank()) return setting.trim()
        generateSequence(root) { it.parent }.map { it.resolve("plugin/build").resolve(exe) }.firstOrNull(Files::exists)?.let { return it.toString() }
        return listOfNotNull(bundled(), shared(version)).firstOrNull(Files::exists)?.toString() ?: exe
    }

    private fun bundled(): Path? = plugin?.pluginPath?.resolve("bin")?.resolve(exe)?.also {
        // Unpacking the plugin may lose the permission.
        if (Files.exists(it) && !Files.isExecutable(it)) it.toFile().setExecutable(true, false)
    }

    /** The per-user cache the agent plugin's launcher reads the binary from. */
    fun shared(version: String, env: Map<String, String> = System.getenv(), windows: Boolean = SystemInfo.isWindows, home: String = System.getProperty("user.home")): Path {
        val cache = if (windows) env["LOCALAPPDATA"]?.ifEmpty { null }?.let(Path::of) ?: Path.of(home, "AppData", "Local")
        else env["XDG_CACHE_HOME"]?.ifEmpty { null }?.let(Path::of) ?: Path.of(home, ".cache")
        return cache.resolve("vergil").resolve("bin").resolve(version).resolve(if (windows) "vergil.exe" else "vergil")
    }

    /** Copies the bundled binary there, so the agent plugin does not download it. */
    fun seedShared() {
        val from = bundled()?.takeIf(Files::exists) ?: return
        seed(from, shared(version))
    }

    fun seed(from: Path, to: Path) {
        if (Files.exists(to)) return
        Files.createDirectories(to.parent)
        // Through a temporary file: a launcher starting meanwhile never runs a partial binary.
        val tmp = Files.createTempFile(to.parent, "vergil", ".copy")
        try {
            Files.copy(from, tmp, REPLACE_EXISTING)
            tmp.toFile().setExecutable(true, false)
            Files.move(tmp, to, ATOMIC_MOVE)
        } finally {
            Files.deleteIfExists(tmp)
        }
    }
}
