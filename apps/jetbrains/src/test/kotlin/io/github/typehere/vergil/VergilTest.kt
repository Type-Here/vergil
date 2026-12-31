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
