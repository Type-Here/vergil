package io.github.typehere.vergil

import com.google.gson.Gson
import com.google.gson.JsonElement
import com.google.gson.JsonNull
import com.google.gson.JsonObject
import com.google.gson.JsonParser
import com.intellij.ide.ui.LafManagerListener
import com.intellij.openapi.Disposable
import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.editor.colors.EditorColorsManager
import com.intellij.openapi.util.Disposer
import com.intellij.ui.ColorUtil
import com.intellij.ui.JBColor
import com.intellij.ui.jcef.JBCefBrowser
import com.intellij.ui.jcef.JBCefBrowserBase
import com.intellij.ui.jcef.JBCefJSQuery
import com.intellij.util.ui.JBFont
import com.intellij.util.ui.JBUI
import com.intellij.util.ui.UIUtil
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.withTimeoutOrNull
import java.awt.Color
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger
import javax.swing.JComponent

/**
 * The page built from ui/jetbrains.ts. It shows the sidebar, and answers the
 * plugin's questions on the data it was given, so that logic is written once.
 * It lives as long as the project, whether or not the tool window is open.
 */
class Page(private val onMessage: (JsonObject) -> Unit) : Disposable {
    private val gson = Gson()
    private val browser = JBCefBrowser.createBuilder().build()
    private val query = JBCefJSQuery.create(browser as JBCefBrowserBase)
    private val answers = ConcurrentHashMap<Int, CompletableDeferred<JsonElement>>()
    private val nextId = AtomicInteger(1)
    private var ready = false
    private var last: String? = null
    val component: JComponent get() = browser.component

    init {
        Disposer.register(this, browser)
        Disposer.register(this, query)
        query.addHandler { json ->
            val m = JsonParser.parseString(json) as JsonObject
            ApplicationManager.getApplication().invokeLater { receive(m) }
            null
        }
        ApplicationManager.getApplication().messageBus.connect(this).subscribe(LafManagerListener.TOPIC, LafManagerListener { load() })
        load()
        browser.createImmediately() // after the query; without it, the page starts when the tool window opens
    }

    private fun load() {
        ready = false
        browser.loadHTML(html())
    }

    private fun receive(m: JsonObject) {
        when (m["type"].asString) {
            "ready" -> {
                ready = true
                last?.let { run("vergilUpdate($it)") }
            }
            "answer" -> {
                val answer = answers.remove(m["id"].asInt) ?: return
                val error = m["error"]
                if (error != null) answer.completeExceptionally(IllegalStateException(error.asString)) else answer.complete(m["result"] ?: JsonNull.INSTANCE)
            }
            else -> onMessage(m)
        }
    }

    private fun run(js: String) = browser.cefBrowser.executeJavaScript(js, "vergil", 0)

    /** Call on the UI thread. */
    fun update(state: Any) {
        last = gson.toJson(state)
        if (ready) run("vergilUpdate($last)")
    }

    /** Asks one of the questions of ui/jetbrains.ts; JsonNull when there is no answer. */
    suspend fun ask(name: String, vararg args: String): JsonElement {
        val id = nextId.getAndIncrement()
        val answer = CompletableDeferred<JsonElement>()
        answers[id] = answer
        run("window.vergilAsk && vergilAsk($id, ${gson.toJson(name)}, ${gson.toJson(args)})")
        return withTimeoutOrNull(5000) { answer.await() } ?: JsonNull.INSTANCE.also { answers.remove(id) }
    }

    private fun html(): String {
        fun resource(name: String) = Page::class.java.getResource("/page/$name")!!.readText()
        val script = resource("page.js").replace("</script", "<\\/script")
        return """<!DOCTYPE html>
<html lang="${L10n.language}"><head><meta charset="utf-8"><style>${theme()}${resource("sidebar.css")}</style></head>
<body class="${if (JBColor.isBright()) "vscode-light" else "vscode-dark"}"><div id="root"></div>
<script>window.vergilPost = function (m) { ${query.inject("m")} };</script>
<script>$script</script></body></html>"""
    }

    /** The colours of the IDE, under the names sidebar.css reads. */
    private fun theme(): String {
        fun css(c: Color) = "#" + ColorUtil.toHex(c)
        val editor = EditorColorsManager.getInstance().globalScheme
        val colors = mapOf(
            "foreground" to css(UIUtil.getLabelForeground()),
            "descriptionForeground" to css(UIUtil.getContextHelpForeground()),
            "sideBar-background" to css(UIUtil.getPanelBackground()),
            "editorWidget-background" to css(UIUtil.getTextFieldBackground()),
            "widget-border" to css(JBColor.border()),
            "input-background" to css(UIUtil.getTextFieldBackground()),
            "input-foreground" to css(UIUtil.getTextFieldForeground()),
            "input-border" to css(JBColor.border()),
            "list-hoverBackground" to css(JBUI.CurrentTheme.List.Hover.background(true)),
            "list-activeSelectionBackground" to css(UIUtil.getListSelectionBackground(true)),
            "list-activeSelectionForeground" to css(UIUtil.getListSelectionForeground(true)),
            "textLink-foreground" to css(JBUI.CurrentTheme.Link.Foreground.ENABLED),
            "editorWarning-foreground" to css(Colors.stale),
            "vergil-accent" to css(Colors.accent),
            "vergil-approved" to css(Colors.approved),
            "font-family" to "'${JBFont.label().family}', sans-serif",
            "editor-font-family" to "'${editor.editorFontName}', monospace",
        )
        return colors.entries.joinToString("", ":root{", "}") { "--vscode-${it.key}:${it.value};" } + "body{background:${colors["sideBar-background"]}}"
    }

    override fun dispose() {
        answers.values.forEach { it.cancel() }
    }
}
