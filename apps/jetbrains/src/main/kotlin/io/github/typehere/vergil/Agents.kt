package io.github.typehere.vergil

import com.google.gson.JsonObject
import com.google.gson.JsonParser
import com.intellij.execution.configurations.GeneralCommandLine
import com.intellij.openapi.project.Project
import com.intellij.openapi.util.SystemInfo
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.future.await
import kotlinx.coroutines.withTimeoutOrNull
import org.jetbrains.plugins.terminal.TerminalToolWindowManager
import java.io.IOException
import java.nio.file.Path

/** Runs the command line tools of the agents. */
object Agents {
    class Output(val code: Int, val out: String, val err: String)

    fun commandLine(command: List<String>, dir: Path): GeneralCommandLine =
        // On Windows the agents are .cmd files, which need a shell.
        GeneralCommandLine(if (SystemInfo.isWindows) listOf("cmd.exe", "/c") + command else command)
            .withParentEnvironmentType(GeneralCommandLine.ParentEnvironmentType.CONSOLE)
            .withWorkingDirectory(dir)
            .withCharset(Charsets.UTF_8)

    /** Runs to the end; when cancelled or out of time (null), stops the process and those it started. */
    suspend fun run(line: GeneralCommandLine, input: String, timeoutMs: Long): Output? = coroutineScope {
        val process = line.createProcess()
        try {
            val out = async(Dispatchers.IO) { process.inputStream.bufferedReader().readText() }
            val err = async(Dispatchers.IO) { process.errorStream.bufferedReader().readText() }
            async(Dispatchers.IO) {
                try {
                    process.outputStream.use { it.write(input.toByteArray()) }
                } catch (_: IOException) {
                    // it exited before reading
                }
            }
            withTimeoutOrNull(timeoutMs) { Output(process.onExit().await().exitValue(), out.await(), err.await()) }
        } finally {
            process.descendants().forEach { it.destroy() }
            process.destroy()
        }
    }

    /** "2.1.353 (Claude Code)"; null when the command is not installed. */
    suspend fun version(cli: String, dir: Path): String? = try {
        run(commandLine(listOf(cli, "--version"), dir), "", 15_000)?.takeIf { it.code == 0 }?.out?.trim()
    } catch (_: com.intellij.execution.ExecutionException) {
        null
    }

    /** The answer of `claude -p --output-format json`; throws with a readable reason. */
    fun reply(o: Output): String {
        val json = runCatching { JsonParser.parseString(o.out) as JsonObject }.getOrNull()
        val result = json?.text("result")
        if (o.code == 0 && result != null && json["is_error"]?.asBoolean != true) return result
        throw BackendError(listOf(result, o.err.trim(), o.out.trim()).firstOrNull { !it.isNullOrEmpty() }?.take(400) ?: "claude exited with code ${o.code}")
    }
}

/** Uses the Terminal plugin, which is optional: load this class only through [open]. */
private object TerminalTab {
    fun open(project: Project, dir: Path, name: String, command: String) {
        TerminalToolWindowManager.getInstance(project).createShellWidget(dir.toString(), name, true, false).sendCommandToExecute(command)
    }
}

/** Runs a command where the user sees it; false when the IDE has no terminal. */
fun openTerminal(project: Project, dir: Path, name: String, command: String): Boolean = try {
    TerminalTab.open(project, dir, name, command)
    true
} catch (_: LinkageError) {
    false
}
