package io.github.typehere.vergil

import com.google.gson.Gson
import com.google.gson.JsonObject
import java.util.Locale

/**
 * Messages are written in English in the code and translated with the bundle
 * VS Code uses (apps/vscode/l10n). JetBrains has no Italian language pack, so
 * the language is the system's, not the IDE's.
 */
object L10n {
    val language: String = Locale.getDefault().language

    private val messages: Map<String, String> by lazy {
        val stream = if (language == "it") L10n::class.java.getResourceAsStream("/l10n/bundle.l10n.it.json") else null
        stream?.reader()?.use { r -> Gson().fromJson(r, JsonObject::class.java).entrySet().associate { it.key to it.value.asString } }.orEmpty()
    }

    fun translate(message: String, args: Array<out Any>): String = fill(messages[message] ?: message, args)

    fun fill(message: String, args: Array<out Any>): String =
        Regex("""\{(\d+)}""").replace(message) { m -> args.getOrNull(m.groupValues[1].toInt())?.toString() ?: m.value }
}

fun t(message: String, vararg args: Any): String = L10n.translate(message, args)
