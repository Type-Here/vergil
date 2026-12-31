package io.github.typehere.vergil

import com.intellij.execution.configurations.GeneralCommandLine
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.nio.file.Files
import java.nio.file.Path

class VergilTest {
    @get:Rule
    val temp = TemporaryFolder()

    @Test
    fun `messages fill their placeholders`() {
        assertEquals("2 of 5, {2}", L10n.fill("{0} of {1}, {2}", arrayOf(2, 5)))
        assertEquals("a {1}", L10n.fill("a {0}", arrayOf("{1}")))
    }

    @Test
    fun `the shared binary is where the launcher looks`() {
        assertEquals(Path.of("/h/.cache/vergil/bin/1.0.0/vergil"), Binary.shared("1.0.0", emptyMap(), windows = false, home = "/h"))
        assertEquals(Path.of("/c/vergil/bin/1.0.0/vergil"), Binary.shared("1.0.0", mapOf("XDG_CACHE_HOME" to "/c"), windows = false, home = "/h"))
        assertEquals(Path.of("/l/vergil/bin/1.0.0/vergil.exe"), Binary.shared("1.0.0", mapOf("LOCALAPPDATA" to "/l"), windows = true, home = "/h"))
    }

    @Test
    fun `the binary is copied once`() {
        val from = temp.newFile("vergil").toPath().also { Files.writeString(it, "v1") }
        val to = temp.root.toPath().resolve("cache/1.0.0/vergil")
        Binary.seed(from, to)
        Files.writeString(from, "v2")
        Binary.seed(from, to)
        assertEquals("v1", Files.readString(to))
        assertTrue(Files.isExecutable(to))
        assertEquals(listOf("vergil"), Files.list(to.parent).use { s -> s.map { it.fileName.toString() }.toList() })
    }

    private fun fake(script: String): GeneralCommandLine {
        assumeTrue("a shell script", !System.getProperty("os.name").startsWith("Windows"))
        val cli = temp.newFile().toPath()
        Files.writeString(cli, "#!/bin/sh\n$script\n")
        cli.toFile().setExecutable(true)
        return GeneralCommandLine(cli.toString()).withWorkingDirectory(temp.root.toPath())
    }

    @Test
    fun `the agent reads the request from stdin and its reply or reason comes back`() = runBlocking {
        val ok = Agents.run(fake("cat > asked; echo '{\"result\":\"Ready.\",\"is_error\":false}'"), "a \"$(id)\" flow", 10_000)!!
        assertEquals("Ready.", Agents.reply(ok))
        assertEquals("a \"$(id)\" flow", Files.readString(temp.root.toPath().resolve("asked")))
        val refused = Agents.run(fake("echo '{\"result\":\"Not logged in\",\"is_error\":true}'; exit 1"), "", 10_000)!!
        assertEquals("Not logged in", assertThrows(BackendError::class.java) { Agents.reply(refused) }.message)
        val broken = Agents.run(fake("echo broken >&2; exit 2"), "", 10_000)!!
        assertEquals("broken", assertThrows(BackendError::class.java) { Agents.reply(broken) }.message)
    }

    @Test
    fun `an agent that takes too long is stopped with what it started`() = runBlocking {
        val start = System.nanoTime()
        assertEquals(null, Agents.run(fake("sleep 30 & echo \$! > child; wait"), "", 500))
        assertTrue(System.nanoTime() - start < 10_000_000_000)
        val child = Files.readString(temp.root.toPath().resolve("child")).trim().toLong()
        withTimeout(5000) { while (ProcessHandle.of(child).map { it.isAlive }.orElse(false)) kotlinx.coroutines.delay(50) }
    }

    /** With the real backend (make backend). */
    @Test
    fun `requests, errors, changes and restarts`() {
        val exe = Path.of("../../plugin/build", if (System.getProperty("os.name").startsWith("Windows")) "vergil.exe" else "vergil").toAbsolutePath().normalize()
        assumeTrue("run make backend first", Files.exists(exe))
        val root = temp.newFolder("project").toPath()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val changed = CompletableDeferred<Set<String>>()
        val backend = Backend(scope, { GeneralCommandLine(exe.toString(), "serve", "--root", root.toString()) }) { changed.complete(it) }
        try {
            runBlocking {
                withTimeout(20_000) {
                    assertEquals(0, backend.request("annotations/list").asJsonArray.size())
                    assertThrows(BackendError::class.java) { runBlocking { backend.request("nope") } }
                    Files.createDirectories(root.resolve(".vergil/traces"))
                    Files.writeString(root.resolve(".vergil/traces/x.json"), "{}")
                    changed.await()
                    backend.stop()
                    assertEquals(false, backend.request("step/get").asJsonObject["enabled"].asBoolean)
                }
            }
        } finally {
            backend.dispose()
            scope.cancel()
        }
    }
}
