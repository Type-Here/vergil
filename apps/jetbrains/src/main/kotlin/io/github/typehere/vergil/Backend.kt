package io.github.typehere.vergil

import com.google.gson.Gson
import com.google.gson.JsonElement
import com.google.gson.JsonNull
import com.google.gson.JsonObject
import com.google.gson.JsonParser
import com.intellij.execution.configurations.GeneralCommandLine
import com.intellij.openapi.Disposable
import com.intellij.openapi.diagnostic.logger
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger

class BackendError(message: String) : Exception(message)

/** JSON-RPC client for `vergil serve` (one JSON per line over stdio). */
class Backend(
    private val scope: CoroutineScope,
    private val command: () -> GeneralCommandLine,
    /** .vergil/ changed: the kinds, as internal/watch names them. */
    private val onChanged: (Set<String>) -> Unit,
) : Disposable {
    private val log = logger<Backend>()
    private val gson = Gson()
    private val nextId = AtomicInteger(1)
    private val lock = Any()
    private var connection: Connection? = null
    private var disposed = false

    private inner class Connection(val process: Process) {
        val pending = ConcurrentHashMap<Int, CompletableDeferred<JsonElement>>()
        val out = process.outputStream.writer()

        fun send(id: Int, method: String, params: Any?): CompletableDeferred<JsonElement> {
            val answer = CompletableDeferred<JsonElement>()
            pending[id] = answer
            val line = gson.toJson(mapOf("jsonrpc" to "2.0", "id" to id, "method" to method, "params" to params))
            try {
                synchronized(out) {
                    out.write(line + "\n")
                    out.flush()
                }
            } catch (e: IOException) {
                close()
            }
            if (!process.isAlive) close()
            return answer
        }

        fun read() {
            try {
                process.inputStream.bufferedReader().forEachLine(::receive)
            } catch (_: IOException) {
                // closed
            }
            close()
        }

        private fun receive(line: String) {
            val msg = runCatching { JsonParser.parseString(line) as JsonObject }.getOrNull() ?: return log.warn("unparsable backend output: ${line.take(200)}")
            val id = msg["id"]?.takeIf { it.isJsonPrimitive }?.asInt
            if (id == null) {
                if (msg["method"]?.asString == "vergil/changed") onChanged(msg.getAsJsonObject("params").getAsJsonArray("kinds").map { it.asString }.toSet())
                return
            }
            val answer = pending.remove(id) ?: return
            val error = msg["error"] as? JsonObject
            if (error != null) answer.completeExceptionally(BackendError(error["message"].asString)) else answer.complete(msg["result"] ?: JsonNull.INSTANCE)
        }

        fun close() {
            synchronized(lock) { if (connection === this) connection = null }
            process.destroy()
            pending.keys.forEach { pending.remove(it)?.completeExceptionally(BackendError("the vergil backend stopped")) }
        }
    }

    private fun connect(): Connection = synchronized(lock) {
        if (disposed) throw BackendError("closed")
        connection ?: run {
            val line = command()
            log.info("starting ${line.commandLineString}")
            Connection(line.createProcess()).also { c ->
                connection = c
                scope.launch(Dispatchers.IO) { c.read() }
                scope.launch(Dispatchers.IO) { runCatching { c.process.errorStream.bufferedReader().forEachLine { log.info(it) } } }
                // The IDE may not see files written by other processes: the backend tells.
                c.send(nextId.getAndIncrement(), "watch/start", emptyMap<String, Any>())
            }
        }
    }

    /** Starts the backend when needed; throws when it cannot start or answers with an error. */
    suspend fun request(method: String, params: Any? = emptyMap<String, Any>()): JsonElement =
        withContext(Dispatchers.IO) { connect().send(nextId.getAndIncrement(), method, params) }.await()

    /** The next request starts it again, with the current settings. */
    fun stop() {
        synchronized(lock) { connection }?.close()
    }

    override fun dispose() {
        synchronized(lock) { disposed = true }
        stop()
    }
}
