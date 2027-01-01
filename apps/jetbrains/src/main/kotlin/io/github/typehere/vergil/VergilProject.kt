package io.github.typehere.vergil

import com.google.gson.JsonArray
import com.google.gson.JsonElement
import com.google.gson.JsonObject
import com.intellij.execution.configurations.GeneralCommandLine
import com.intellij.ide.BrowserUtil
import com.intellij.notification.NotificationAction
import com.intellij.notification.NotificationGroupManager
import com.intellij.notification.NotificationType
import com.intellij.openapi.Disposable
import com.intellij.openapi.application.EDT
import com.intellij.openapi.components.Service
import com.intellij.openapi.components.service
import com.intellij.openapi.diagnostic.logger
import com.intellij.openapi.editor.Document
import com.intellij.openapi.editor.Editor
import com.intellij.openapi.editor.EditorFactory
import com.intellij.openapi.editor.ScrollType
import com.intellij.openapi.editor.event.DocumentEvent
import com.intellij.openapi.editor.event.DocumentListener
import com.intellij.openapi.fileChooser.FileChooser
import com.intellij.openapi.fileChooser.FileChooserDescriptorFactory
import com.intellij.openapi.fileEditor.FileDocumentManager
import com.intellij.openapi.fileEditor.FileEditorManager
import com.intellij.openapi.fileEditor.FileEditorManagerListener
import com.intellij.openapi.fileEditor.OpenFileDescriptor
import com.intellij.openapi.ide.CopyPasteManager
import com.intellij.openapi.options.ShowSettingsUtil
import com.intellij.openapi.project.Project
import com.intellij.openapi.project.guessProjectDir
import com.intellij.openapi.ui.MessageDialogBuilder
import com.intellij.openapi.ui.Messages
import com.intellij.openapi.ui.popup.JBPopupFactory
import com.intellij.openapi.util.Disposer
import com.intellij.openapi.util.text.StringUtil
import com.intellij.openapi.vfs.LocalFileSystem
import com.intellij.openapi.vfs.VfsUtil
import com.intellij.openapi.vfs.VirtualFile
import com.intellij.openapi.wm.ToolWindowManager
import com.intellij.testFramework.LightVirtualFile
import com.intellij.platform.ide.progress.withBackgroundProgress
import com.intellij.ui.jcef.JBCefApp
import com.intellij.util.concurrency.annotations.RequiresEdt
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.awt.datatransfer.StringSelection
import java.nio.file.Files
import java.nio.file.Path

val Project.vergil: VergilProject get() = service()

internal fun JsonObject.text(key: String): String? = this[key]?.takeIf { it.isJsonPrimitive }?.asString
internal fun JsonObject.obj(key: String): JsonObject? = this[key] as? JsonObject
private fun JsonElement?.string(): String? = this?.takeIf { it.isJsonPrimitive }?.asString
private fun JsonObject.lines(): IntRange = this["startLine"].asInt..this["endLine"].asInt

/**
 * Vergil in one project: the data of the backend, the mode of the sidebar and
 * what the editor shows. The counterpart of the Vergil class of VS Code; what
 * the views contain is computed by the page (ui/). All state is used on the UI
 * thread.
 */
@Service(Service.Level.PROJECT)
class VergilProject(private val project: Project, private val scope: CoroutineScope) : Disposable {
    private val log = logger<VergilProject>()
    val root: Path? = project.guessProjectDir()?.takeIf { it.isInLocalFileSystem }?.toNioPath()

    private val backend = Backend(scope, ::commandLine) { kinds -> ui { changed(kinds) } }
    val page: Page? = if (root != null && JBCefApp.isSupported()) Page { m -> ui { onMessage(m) } }.also { Disposer.register(this, it) } else null
    private val marks = Marks(project) { id -> ui { toggle(id) } }
    private val card = Card({ command, args -> ui { onCardLink(command, args) } }) { ui { currentId = null; updateViews() } }

    private val annotations = LinkedHashMap<String, JsonObject>()
    private var prompts = JsonArray()
    private val resolved = HashMap<String, JsonArray>()
    private val related = HashMap<String, JsonElement>()
    private var traces = JsonArray()
    private var setup: JsonObject? = null
    /** Content of the .gitignore; null outside a git repository. */
    private var gitignore: String? = null
    private var detailTest: Any? = null
    private var stepOn = false
    private var filter = "all"
    private var currentId: String? = null
    /** Explanations known so far: step mode opens only new ones. */
    private var seen: Set<String>? = null

    /** What the sidebar shows instead of the list. */
    private sealed interface Mode
    private data class Lines(val id: String, val index: Int = 0, val loading: Boolean = false, val error: String? = null, val code: JsonObject? = null, val asking: Boolean = false, val askError: String? = null) : Mode
    private data class Quiz(val id: String, val index: Int? = null, val loading: Boolean = false, val error: String? = null) : Mode
    private data class History(val file: String, val line: Int, val loading: Boolean = true, val error: String? = null, val data: JsonObject? = null) : Mode
    private data class Overview(val kind: String, val title: String, @Transient val ids: List<String>, @Transient val file: String, @Transient val line: Int, val loading: Boolean = true, val error: String? = null, val data: JsonObject? = null) : Mode
    private data class Flow(val trace: JsonObject, val current: String, val history: List<String>) : Mode

    private var mode: Mode? = null
    private val pendingDocs = HashMap<Document, Job>()
    private var failureShown = false
    private var writingFlow = false

    // ---- life -----------------------------------------------------------------

    /** Runs on the UI thread; errors end up in the log and, if any, in a notification. */
    private fun ui(block: suspend () -> Unit) {
        scope.launch(Dispatchers.EDT) {
            try {
                block()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                log.warn(e)
                notify("Vergil: ${e.message}", NotificationType.ERROR)
            }
        }
    }

    private fun commandLine() = GeneralCommandLine(Binary.find(Settings.get().backendPath, root!!), "serve", "--root", root.toString())
        .withParentEnvironmentType(GeneralCommandLine.ParentEnvironmentType.CONSOLE) // the user's PATH, to find claude
        .withEnvironment(Settings.get().environment())
        .withWorkingDirectory(root)
        .withCharset(Charsets.UTF_8)

    fun start() {
        if (root == null) return
        if (page == null) notify(t("Vergil needs the embedded browser (JCEF), which this IDE does not have."), NotificationType.WARNING)
        Disposer.register(this, backend)
        EditorFactory.getInstance().eventMulticaster.addDocumentListener(object : DocumentListener {
            override fun documentChanged(event: DocumentEvent) {
                val file = rel(event.document) ?: return
                if (file in resolved) resolveSoon(event.document)
            }
        }, this)
        project.messageBus.connect(this).subscribe(FileEditorManagerListener.FILE_EDITOR_MANAGER, object : FileEditorManagerListener {
            override fun fileOpened(source: FileEditorManager, file: VirtualFile) {
                FileDocumentManager.getInstance().getCachedDocument(file)?.let { ui { resolve(it) } }
            }
        })
        refresh()
    }

    override fun dispose() {
        marks.clear()
        card.close()
    }

    fun refresh() = ui { refreshAll() }

    fun restart() {
        backend.stop()
        refresh()
    }

    fun settingsChanged() {
        detailTest = null
        restart()
    }

    fun notify(message: String, type: NotificationType = NotificationType.INFORMATION, action: String? = null, run: suspend () -> Unit = {}) {
        val n = NotificationGroupManager.getInstance().getNotificationGroup("Vergil").createNotification(StringUtil.escapeXmlEntities(message), type)
        if (action != null) n.addAction(NotificationAction.createSimpleExpiring(action) { ui(run) })
        n.notify(project)
    }

    // ---- data -----------------------------------------------------------------

    private suspend fun call(method: String, vararg params: Pair<String, Any?>): JsonElement = backend.request(method, params.toMap().filterValues { it != null })

    /** For data the views can do without: failures only go to the log. */
    private suspend fun tryCall(method: String): JsonElement? = try {
        call(method)
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        log.warn("$method: ${e.message}")
        null
    }

    private suspend fun changed(kinds: Set<String>) {
        // The agent has just written these files: the IDE may not know yet.
        if ("edits" in kinds || "annotations" in kinds) refreshSources()
        if (kinds.any { it != "state" && it != "edits" }) refreshAll() else if ("state" in kinds) refreshSetup()
    }

    private suspend fun refreshAll() {
        val list = try {
            call("annotations/list").asJsonArray
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            log.warn(e)
            if (!failureShown) notify(t("Vergil: {0}. Check the path of the vergil binary in the settings.", e.message ?: e), NotificationType.ERROR)
            failureShown = true
            return
        }
        annotations.clear()
        for (a in list) (a as JsonObject).let { annotations[it.text("id")!!] = it }
        tryCall("prompts/list")?.let { prompts = it.asJsonArray }
        tryCall("traces/list")?.let { traces = it.asJsonArray }
        tryCall("step/get")?.let { stepOn = it.asJsonObject["enabled"].asBoolean }
        when (val m = mode) {
            is Lines -> if (!m.id.startsWith("code:") && m.id !in annotations) mode = null
            is Quiz -> if (m.id !in annotations) mode = null
            is Flow -> if (traces.none { (it as JsonObject).text("id") == m.trace.text("id") }) mode = null
            else -> Unit
        }
        if (currentId !in annotations) currentId = null
        for (doc in openDocuments()) resolve(doc, views = false)
        if (filter == "stale") resolveClosed()
        refreshSetup()
        openNewStep()
    }

    private suspend fun refreshSetup() {
        tryCall("setup/status")?.let { setup = it.asJsonObject }
        gitignore = readGitignore()
        updateViews()
    }

    /** Step mode: brings the change the agent has just made on screen. */
    private suspend fun openNewStep() {
        val keys = annotations.values.associate { it.text("id")!! to "${it.text("id")} ${it.text("createdAt")}" } // a rewritten one keeps its id
        val before = seen
        seen = keys.values.toSet()
        if (before == null || !stepOn) return
        val fresh = page?.ask("awaiting")?.takeIf { it.isJsonArray }?.asJsonArray?.firstOrNull { keys[it.asString] !in before } ?: return
        mode = null
        reveal(fresh.asString, focus = false)
    }

    private fun refreshSources() {
        val fs = LocalFileSystem.getInstance()
        val open = FileEditorManager.getInstance(project).openFiles.filter { it.fileSystem == fs }
        if (open.isNotEmpty()) VfsUtil.markDirtyAndRefresh(true, false, false, *open.toTypedArray())
    }

    private fun rel(doc: Document): String? = FileDocumentManager.getInstance().getFile(doc)?.let(::rel)

    private fun rel(file: VirtualFile): String? {
        if (!file.isInLocalFileSystem) return null
        val path = file.toNioPath()
        return if (path.startsWith(root!!)) root.relativize(path).joinToString("/") else null
    }

    private fun openDocuments(): List<Document> =
        FileEditorManager.getInstance(project).openFiles.mapNotNull { FileDocumentManager.getInstance().getCachedDocument(it) }

    private suspend fun document(file: String): Pair<VirtualFile, Document>? {
        val vf = withContext(Dispatchers.IO) { LocalFileSystem.getInstance().refreshAndFindFileByNioFile(root!!.resolve(file)) }
        val doc = vf?.takeIf { !it.isDirectory }?.let { FileDocumentManager.getInstance().getDocument(it) }
        if (doc == null) notify(t("Vergil: {0} no longer exists.", file), NotificationType.WARNING)
        return doc?.let { vf to it }
    }

    private fun resolveSoon(doc: Document) {
        pendingDocs.remove(doc)?.cancel()
        pendingDocs[doc] = scope.launch(Dispatchers.EDT) {
            delay(300)
            pendingDocs.remove(doc)
            runCatching { resolve(doc) }.onFailure { if (it is CancellationException) throw it else log.warn(it) }
        }
    }

    private fun annotationsOf(file: String) = annotations.values.filter { it.obj("anchor")?.text("file") == file }

    /** Asks the backend where the explanations of a file are in its current text. */
    private suspend fun resolve(doc: Document, views: Boolean = true) {
        val file = rel(doc) ?: return
        if (annotationsOf(file).isEmpty()) {
            if (resolved.remove(file) != null) marks.remove(doc)
            return
        }
        val stamp = doc.modificationStamp
        resolved[file] = call("anchors/resolve", "file" to file, "text" to doc.text).asJsonArray
        if (doc.modificationStamp != stamp) return resolveSoon(doc) // typed meanwhile
        render(doc, file)
        if (views) updateViews()
        scope.launch(Dispatchers.EDT) { // slow the first time: it indexes the project
            val links = runCatching { call("annotations/related", "file" to file, "text" to doc.text) }.getOrNull() as? JsonObject ?: return@launch
            links.entrySet().forEach { related[it.key] = it.value }
            if (currentId != null && annotations[currentId]?.obj("anchor")?.text("file") == file) updateViews()
        }
    }

    /** Files that are not open, for the "not aligned" filter. */
    private suspend fun resolveClosed() {
        val open = openDocuments().mapNotNull(::rel).toSet()
        for (file in annotations.values.mapNotNull { it.obj("anchor")?.text("file") }.toSet() - open) {
            val text = withContext(Dispatchers.IO) { runCatching { Files.readString(root!!.resolve(file)) }.getOrDefault("") }
            resolved[file] = call("anchors/resolve", "file" to file, "text" to text).asJsonArray
        }
    }

    private fun resolvedOf(a: JsonObject): JsonObject? =
        resolved[a.obj("anchor")?.text("file")]?.firstOrNull { (it as JsonObject).text("id") == a.text("id") } as JsonObject?

    private fun linesOf(a: JsonObject): IntRange = (resolvedOf(a)?.obj("range") ?: a.obj("anchor")!!.obj("range")!!).lines()

    // ---- views ----------------------------------------------------------------

    private fun render(doc: Document, file: String) {
        marks.show(doc, annotationsOf(file).mapNotNull { a ->
            val r = resolvedOf(a) ?: return@mapNotNull null
            val state = r.text("state")
            if (state == "lost") return@mapNotNull null
            val (mark, tip) = when {
                state == "changed" -> Mark.STALE to t("Vergil: code changed since the explanation")
                a.text("status") == "approved" -> Mark.APPROVED to t("Vergil: approved")
                a.text("why") != null -> Mark.OPEN to t("Vergil: explanation ready")
                else -> Mark.OPEN to t("Vergil: change to review")
            }
            Block(a.text("id")!!, r.obj("range")!!.lines(), mark, tip)
        })
    }

    @RequiresEdt
    private suspend fun updateViews() {
        val m = mode
        page?.update(
            mapOf(
                "language" to L10n.language, "annotations" to annotations.values, "prompts" to prompts, "resolved" to resolved, "related" to related,
                "traces" to traces, "setup" to setup, "gitignore" to gitignore, "detailTest" to detailTest, "devPlugin" to devPlugin(), "quiz" to Settings.get().quiz,
                "stepOn" to stepOn, "filter" to filter, "currentId" to currentId,
                "lines" to (m as? Lines), "quizMode" to (m as? Quiz), "historyMode" to (m as? History), "overviewMode" to (m as? Overview), "flow" to (m as? Flow),
            ),
        )
        showCard()
        highlight()
    }

    private suspend fun showCard() {
        val flow = mode as? Flow
        if (flow != null) {
            val step = flowStep(flow) ?: return card.close()
            val editor = editorOf(step.obj("anchor")!!.text("file")!!) ?: return card.close()
            val html = page?.ask("flowCard").string().orEmpty()
            if (mode === flow) card.show(editor, step.obj("range")!!.lines(), html)
            return
        }
        val a = annotations[currentId] ?: return card.close()
        val editor = editorOf(a.obj("anchor")!!.text("file")!!) ?: return
        if (resolvedOf(a)?.text("state") == "lost") return card.close()
        val html = page?.ask("card", a.text("id")!!).string().orEmpty()
        if (currentId == a.text("id") && mode !is Flow) card.show(editor, linesOf(a), html)
    }

    /** The lines of the current step: line by line, flow or answered quiz. */
    private suspend fun highlight() {
        val (file, lines) = when (val m = mode) {
            is Lines -> {
                val range = (page?.ask("step") as? JsonObject)?.get("range")?.takeIf { it.isJsonArray }?.asJsonArray
                val file = m.code?.text("file") ?: annotations[m.id]?.obj("anchor")?.text("file")
                file to range?.let { it[0].asInt..it[1].asInt }
            }
            is Flow -> flowStep(m)?.takeIf { it.text("state") != "lost" }.let { it?.obj("anchor")?.text("file") to it?.obj("range")?.lines() }
            is Quiz -> {
                val a = annotations[m.id]
                val q = m.index?.let { a?.getAsJsonArray("quizzes")?.get(it) as? JsonObject }
                val at = q?.takeIf { it.has("chosen") }?.getAsJsonArray("lines")
                if (a == null || at == null || resolvedOf(a)?.text("state") == "lost") null to null
                else a.obj("anchor")?.text("file") to linesOf(a).first.let { it + at[0].asInt - 1..it + at[1].asInt - 1 }
            }
            else -> null to null
        }
        val editor = file?.let(::editorOf)
        marks.step(editor?.document, lines)
        val labels = (mode as? Flow)?.let(::flowStep)?.getAsJsonArray("markLines")?.associate { (it as JsonObject)["line"].asInt to t("branch: {0}", it.text("label").orEmpty()) }
        marks.badges(editor, labels.orEmpty())
        if (editor != null && lines != null) scrollTo(editor, lines)
    }

    private fun scrollTo(editor: Editor, lines: IntRange) {
        val line = (lines.first - 1).coerceIn(0, (editor.document.lineCount - 1).coerceAtLeast(0))
        editor.scrollingModel.scrollTo(com.intellij.openapi.editor.LogicalPosition(line, 0), ScrollType.MAKE_VISIBLE)
    }

    private fun editorOf(file: String): Editor? {
        val vf = LocalFileSystem.getInstance().findFileByNioFile(root!!.resolve(file)) ?: return null
        return FileEditorManager.getInstance(project).getAllEditors(vf).firstNotNullOfOrNull { (it as? com.intellij.openapi.fileEditor.TextEditor)?.editor }
    }

    private suspend fun open(file: String, line: Int, focus: Boolean): Editor? {
        val (vf, doc) = document(file) ?: return null
        val at = (line - 1).coerceIn(0, (doc.lineCount - 1).coerceAtLeast(0))
        return FileEditorManager.getInstance(project).openTextEditor(OpenFileDescriptor(project, vf, at, 0), focus)
    }

    private fun showSidebar() = ToolWindowManager.getInstance(project).getToolWindow("Vergil")?.show()

    /** Development: the plugin comes from plugin/ next to the binary. */
    private fun devPluginDir(): Path? = Path.of(Binary.find(Settings.get().backendPath, root!!)).parent?.takeIf { it.endsWith("plugin/build") }?.parent

    private fun devPlugin(): String? = devPluginDir()?.let { t("Development build: start Claude Code with claude --plugin-dir {0}", it) }

    // ---- messages of the sidebar and links of the cards -------------------------

    private suspend fun onMessage(m: JsonObject) {
        val id = m.text("id").orEmpty()
        when (m.text("type")) {
            "reveal", "historyItem" -> { mode = null; reveal(id) }
            "approve" -> setStatus(id, "approved")
            "approveAll" -> approveAll(id, m["obvious"].asBoolean)
            "filter" -> { filter = m.text("filter")!!; if (filter == "stale") resolveClosed(); updateViews() }
            "lines" -> openLines(id)
            "regenerate" -> openLines(id, regenerate = true)
            "step" -> { (mode as? Lines)?.let { mode = it.copy(index = m["index"].asInt) }; updateViews() }
            "ask" -> ask(m.text("question")!!)
            "list" -> { mode = null; updateViews() }
            "openTrace" -> openFlow(id)
            "deleteTrace" -> deleteFlow(id)
            "traceStep" -> flowTo(id)
            "traceBack" -> flowBack()
            "exportTrace" -> exportFlow()
            "importTour" -> importTour()
            "newTrace" -> newFlow()
            "removeExplanation" -> removeExplanation(id)
            "removeRequest" -> request(id)?.let { r -> remove(ids(r), t("Remove the {0} explanations of \"{1}\"?", ids(r).size, r.text("title")!!)) }
            "exportRequest" -> exportRequest(id)
            "overview" -> request(id)?.let { overview(Overview("request", it.text("title")!!, ids(it), "", 0)) }
            "overviewItem" -> openOverviewItem(m["index"].asInt)
            "overviewRegenerate" -> (mode as? Overview)?.let { overview(it, regenerate = true) }
            "historyExplain" -> (mode as? History)?.let { explainCode(it.file, it.line) }
            "quiz" -> openQuiz(id)
            "quizAnother" -> (mode as? Quiz)?.let { openQuiz(it.id, another = true) }
            "quizAnswer" -> answerQuiz(m["choice"].asInt)
            "setQuiz" -> { Settings.get().quiz = m["on"].asBoolean; updateViews() }
            "stepMode" -> setStepMode(m["on"].asBoolean)
            "requestChanges" -> requestChanges(id)
            "explanations" -> chooseExplanations()
            "sharing" -> setSharing(m["shared"].asBoolean)
            "whysToAgent" -> { call("whysToAgent/set", "enabled" to m["on"].asBoolean); refreshSetup() }
            "testDetail" -> testDetail()
            "openSettings" -> ShowSettingsUtil.getInstance().showSettingsDialog(project, SettingsPage::class.java)
            "openConfig" -> openConfig(m.text("scope")!!)
            "connect" -> m.text("agent").let { if (it == null) chooseAgent() else connect(it) }
            "updatePlugin" -> updatePlugin(m.text("agent")!!)
            "allowCodex" -> allowCodex()
            else -> log.warn("unknown message: $m")
        }
    }

    private suspend fun onCardLink(command: String, json: String) {
        val args = com.google.gson.JsonParser.parseString(json).asJsonArray
        val first = args.firstOrNull().string().orEmpty()
        when (command) {
            "unapprove" -> setStatus(first, "read")
            "next" -> next(first)
            "goToSymbol" -> goToSymbol(first, args[1].asString, args[2].asInt)
            else -> onMessage(JsonObject().apply { addProperty("type", command); addProperty("id", first) })
        }
    }

    // ---- explanations -------------------------------------------------------------

    private suspend fun reveal(id: String, focus: Boolean = true) {
        val a = annotations[id] ?: return
        val file = a.obj("anchor")!!.text("file")!!
        val editor = open(file, linesOf(a).first, focus) ?: return
        resolve(editor.document, views = false)
        val now = annotations[id] ?: return
        currentId = id
        editor.caretModel.moveToOffset(editor.document.getLineStartOffset((linesOf(now).first - 1).coerceIn(0, (editor.document.lineCount - 1).coerceAtLeast(0))))
        editor.scrollingModel.scrollToCaret(ScrollType.CENTER)
        if (resolvedOf(now)?.text("state") == "lost") notify(t("Vergil: the explained code can no longer be found."), NotificationType.WARNING)
        if (now.text("status") == "pending") setStatus(id, "read") else updateViews()
    }

    private suspend fun toggle(id: String) {
        if (id == currentId && card.isOpen) {
            currentId = null
            return updateViews()
        }
        mode = null
        reveal(id)
    }

    private suspend fun setStatus(id: String, status: String, feedback: String? = null) {
        store(call("annotations/setStatus", "id" to id, "status" to status, "feedback" to feedback).asJsonObject)
        updateViews()
    }

    private fun store(a: JsonObject) {
        annotations[a.text("id")!!] = a
        val file = a.obj("anchor")!!.text("file")!!
        openDocuments().firstOrNull { rel(it) == file }?.let { render(it, file) }
    }

    private suspend fun approveAll(request: String, obvious: Boolean) {
        val plan = page?.ask("bulk", request, obvious.toString()) as? JsonObject ?: return
        if (plan.getAsJsonArray("ids").isEmpty) return
        val unopened = plan.getAsJsonArray("unopened").map { it as JsonObject }
        if (unopened.isNotEmpty()) {
            val question = if (unopened.size == 1) t("1 change to verify was never opened. Approve everything anyway?") else t("{0} changes to verify were never opened. Approve everything anyway?", unopened.size)
            val text = question + "\n\n" + unopened.joinToString("\n") { it.text("text")!! }
            when (Messages.showYesNoCancelDialog(project, text, "Vergil", t("Read them first"), t("Approve all"), Messages.getCancelButton(), Messages.getWarningIcon())) {
                Messages.YES -> { mode = null; return reveal(unopened[0].text("id")!!) }
                Messages.NO -> Unit
                else -> return
            }
        }
        call("annotations/setStatus", "ids" to plan["ids"], "status" to "approved").asJsonArray.forEach { store(it as JsonObject) }
        updateViews()
    }

    private suspend fun removeExplanation(id: String) {
        val anchor = annotations[id]?.obj("anchor") ?: return
        remove(listOf(id), t("Remove the explanation of {0}?", anchor.text("symbol") ?: anchor.text("file")!!))
    }

    private suspend fun remove(ids: List<String>, question: String) {
        if (!confirm(question, t("The code stays as it is: only the explanations go."), t("Remove"))) return
        call("annotations/delete", "ids" to ids)
        if (currentId in ids) currentId = null
        refreshAll()
    }

    private fun confirm(question: String, detail: String, yes: String): Boolean =
        MessageDialogBuilder.yesNo("Vergil", "$question\n$detail").yesText(yes).noText(Messages.getCancelButton()).ask(project)

    private suspend fun requests(): List<JsonObject> = (page?.ask("requests") as? JsonArray)?.map { it as JsonObject }.orEmpty()
    private suspend fun request(id: String): JsonObject? = requests().firstOrNull { it.text("id") == id }
    private fun ids(request: JsonObject): List<String> = request.getAsJsonArray("ids").map { it.asString }

    private suspend fun exportRequest(id: String) {
        val md = page?.ask("markdown", id).string() ?: return
        copy(md)
        FileEditorManager.getInstance(project).openFile(LightVirtualFile("vergil.md", md), true)
        notify(t("Vergil: the explanations are copied, ready for a pull request description."))
    }

    private fun copy(text: String) = CopyPasteManager.getInstance().setContents(StringSelection(text))

    private suspend fun next(from: String?) {
        val id = page?.ask("next", from.orEmpty()).string() ?: return notify(t("Vergil: every explanation of this request is approved."))
        mode = null
        reveal(id)
    }

    private suspend fun requestChanges(id: String) {
        val a = annotations[id] ?: return
        val waiting = (page?.ask("awaiting") as? JsonArray)?.any { it.asString == id } == true
        if (!stepOn || !waiting) return notify(t("Vergil: corrections reach the agent only in step mode, for the changes it is waiting on."))
        val name = a.obj("anchor")!!.run { text("symbol") ?: text("file")!! }
        val text = Messages.showMultilineInputDialog(project, t("What should the agent change in {0}? It gets your message right away.", name), t("Ask for a correction"), "", null, null)
        if (!text.isNullOrBlank()) setStatus(id, "changes", text)
    }

    private suspend fun setStepMode(on: Boolean) {
        stepOn = call("step/set", "enabled" to on).asJsonObject["enabled"].asBoolean
        updateViews()
    }

    // ---- modes of the sidebar -----------------------------------------------------

    /**
     * Shows a mode while its answer is on the way, then the mode with the
     * answer or the error, unless the user went elsewhere meanwhile.
     */
    private suspend fun <M : Mode> load(loading: M, failed: (String) -> M, answer: suspend () -> M) {
        mode = loading
        showSidebar()
        updateViews()
        val done = try {
            answer()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            log.info("${loading.javaClass.simpleName}: ${e.message}")
            failed(e.message ?: e.toString())
        }
        if (mode === loading) mode = done
        updateViews()
    }

    private suspend fun openLines(id: String, regenerate: Boolean = false) {
        Regex("code:(.*):(\\d+)").matchEntire(id)?.let { return explainCode(it.groupValues[1], it.groupValues[2].toInt(), regenerate) }
        val a = annotations[id] ?: return
        mode = null
        reveal(id)
        if (!regenerate && a["lineByLine"]?.takeIf { it.isJsonArray }?.asJsonArray?.isEmpty == false) {
            mode = Lines(id)
            showSidebar()
            return updateViews()
        }
        load(Lines(id, loading = true), { Lines(id, error = it) }) {
            store(call("annotations/detail", "id" to id).asJsonObject)
            editorOf(a.obj("anchor")!!.text("file")!!)?.let { resolve(it.document, views = false) }
            Lines(id)
        }
    }

    private suspend fun explainCode(file: String, line: Int, regenerate: Boolean = false) {
        val editor = open(file, line, focus = false) ?: return
        val id = "code:$file:$line"
        load(Lines(id, loading = true), { Lines(id, error = it) }) {
            Lines(id, code = call("symbols/explain", "file" to file, "text" to editor.document.text, "line" to line, "regenerate" to regenerate).asJsonObject)
        }
    }

    private suspend fun ask(question: String) {
        val m = mode as? Lines ?: return
        val step = page?.ask("step") as? JsonObject ?: return
        val range = step["range"]?.takeIf { it.isJsonArray }?.asJsonArray ?: return
        val a = annotations[m.id]
        val file = m.code?.text("file") ?: a?.obj("anchor")?.text("file") ?: return
        val block = m.code?.obj("range") ?: a?.let(::resolvedOf)?.obj("range") ?: a?.obj("anchor")?.obj("range")
        val text = document(file)?.second?.text ?: return
        val asking = m.copy(asking = true, askError = null)
        load(asking, { asking.copy(asking = false, askError = it) }) {
            val qa = call("lines/ask", "id" to a?.text("id"), "file" to file, "text" to text, "block" to block,
                "step" to mapOf("startLine" to range[0], "endLine" to range[1]), "symbol" to step.text("symbol"), "question" to question)
            val target = m.code ?: annotations[m.id]
            target?.let { if (it["qa"] !is JsonArray) it.add("qa", JsonArray()); it.getAsJsonArray("qa").add(qa) }
            asking.copy(asking = false)
        }
    }

    private suspend fun overview(m: Overview, regenerate: Boolean = false) {
        val loading = m.copy(loading = true, error = null, data = null)
        load(loading, { loading.copy(loading = false, error = it) }) {
            val data = if (m.kind == "request") call("overview/request", "ids" to m.ids, "regenerate" to regenerate)
            else call("overview/file", "file" to m.file, "text" to document(m.file)!!.second.text, "line" to m.line, "regenerate" to regenerate)
            loading.copy(loading = false, data = data.asJsonObject)
        }
    }

    private suspend fun openOverviewItem(index: Int) {
        val it = (mode as? Overview)?.data?.getAsJsonArray("items")?.get(index) as? JsonObject ?: return
        val id = it.text("annotationId")
        if (id != null && id in annotations) reveal(id) else if (it["line"].asInt > 0) open(it.text("file")!!, it["line"].asInt, focus = true)
    }

    private suspend fun openQuiz(id: String, another: Boolean = false) {
        val a = annotations[id] ?: return
        if (a.text("kind") == "removed") return
        mode = null
        reveal(id, focus = false)
        val open = if (another) null else page?.ask("openQuiz", id)?.takeIf { it.isJsonPrimitive }?.asInt
        if (open != null) {
            mode = Quiz(id, open)
            showSidebar()
            return updateViews()
        }
        load(Quiz(id, loading = true), { Quiz(id, error = it) }) {
            val updated = call("annotations/quiz", "id" to id).asJsonObject
            store(updated)
            Quiz(id, updated.getAsJsonArray("quizzes").size() - 1)
        }
    }

    private suspend fun answerQuiz(choice: Int) {
        val m = mode as? Quiz ?: return
        store(call("annotations/answerQuiz", "id" to m.id, "index" to (m.index ?: return), "choice" to choice).asJsonObject)
        updateViews()
    }

    // ---- flows ----------------------------------------------------------------------

    private fun flowStep(f: Flow): JsonObject? = f.trace.getAsJsonArray("steps").firstOrNull { (it as JsonObject).text("id") == f.current } as JsonObject?

    private suspend fun openFlow(id: String) {
        val trace = call("traces/get", "id" to id).asJsonObject
        val entry = trace.text("entry")!!
        showFlow(Flow(trace, entry, listOf(entry)))
    }

    private suspend fun showFlow(f: Flow) {
        mode = f
        showSidebar()
        flowStep(f)?.let { open(it.obj("anchor")!!.text("file")!!, it.obj("range")!!["startLine"].asInt, focus = false) }
        updateViews()
    }

    private suspend fun flowTo(step: String) {
        val f = mode as? Flow ?: return
        if (f.trace.getAsJsonArray("steps").none { (it as JsonObject).text("id") == step }) return
        showFlow(f.copy(current = step, history = if (step == f.current) f.history else f.history + step))
    }

    private suspend fun flowBack() {
        val f = mode as? Flow ?: return
        if (f.history.size > 1) f.history.dropLast(1).let { showFlow(f.copy(current = it.last(), history = it)) }
    }

    private suspend fun exportFlow() {
        val f = mode as? Flow ?: return
        val path = call("traces/export", "id" to f.trace.text("id"), "path" to if (f.history.size > 1) f.history else emptyList()).asJsonObject.text("path")!!
        notify(t("Vergil: flow exported to {0}.", path))
    }

    private suspend fun deleteFlow(id: String) {
        val title = traces.map { it as JsonObject }.firstOrNull { it.text("id") == id }?.text("title") ?: id
        if (!confirm(t("Delete the flow \"{0}\"?", title), "", t("Delete"))) return
        call("traces/delete", "id" to id)
        refreshAll()
    }

    private suspend fun importTour() {
        val chosen = FileChooser.chooseFile(FileChooserDescriptorFactory.createSingleFileDescriptor("tour"), project, project.guessProjectDir()) ?: return
        val file = rel(chosen) ?: chosen.path
        val summary = call("traces/import", "file" to file).asJsonObject
        refreshAll()
        openFlow(summary.text("id")!!)
        if (summary["existing"]?.asBoolean == true) notify(t("Vergil: \"{0}\" is already among your flows.", summary.text("title")!!))
    }

    /**
     * Asks what to follow, then has Claude Code explore the code and write the
     * flow in the background. Without a connected Claude Code, copies the
     * command to give to the agent instead.
     */
    private suspend fun newFlow() {
        if (writingFlow) return notify(t("Vergil: a flow is already being written."))
        val query = Messages.showInputDialog(project, t("What do you want to follow through the code? Your agent explores it and writes the flow."), t("New flow"), null)
        if (query.isNullOrBlank() || writingFlow) return
        writingFlow = true
        try {
            refreshSetup()
            val ready = agents().any { it.text("id") == "claude" && it["cli"]?.asBoolean == true && (it["connected"]?.asBoolean == true || devPluginDir() != null) }
            if (ready) writeFlow(query) else copyTraceCommand(query)
        } finally {
            writingFlow = false
        }
    }

    private suspend fun writeFlow(query: String) {
        fun dates() = traces.map { it as JsonObject }.associate { it.text("id")!! to it.text("createdAt") }
        val args = (page?.ask("traceArgs", devPluginDir()?.toString().orEmpty()) as? JsonArray)?.map { it.asString } ?: return
        val input = page.ask("traceCommand", query).string() ?: return // through stdin, never on the command line
        val before = dates()
        try {
            val title = t("Vergil: Claude is exploring the code for \"{0}\"...", query)
            val output = withBackgroundProgress(project, title, cancellable = true) {
                Agents.run(Agents.commandLine(listOf("claude") + args, root!!), input, 10 * 60_000)
            } ?: throw BackendError("timed out")
            val reply = Agents.reply(output)
            log.info("new flow: $reply")
            traces = call("traces/list").asJsonArray
            updateViews()
            // The same title replaces a flow: same id, new date.
            val made = traces.map { it as JsonObject }.firstOrNull { before[it.text("id")] != it.text("createdAt") } ?: throw BackendError(reply)
            notify(t("Vergil: the flow \"{0}\" is ready.", made.text("title")!!), NotificationType.INFORMATION, t("Open")) { openFlow(made.text("id")!!) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            log.warn("new flow: ${e.message}")
            notify(t("Vergil: could not write the flow ({0})", e.message ?: e), NotificationType.ERROR, t("Copy the command")) { copyTraceCommand(query) }
        }
    }

    private suspend fun copyTraceCommand(query: String) {
        copy(page?.ask("traceCommand", query).string() ?: return)
        notify(t("Vergil: command copied. Paste it into Claude Code in this folder; the flow appears in the sidebar when it is ready."))
    }

    // ---- setup ----------------------------------------------------------------------

    private suspend fun testDetail() {
        detailTest = "running"
        updateViews()
        detailTest = try {
            call("setup/testDetail")
        } catch (e: BackendError) {
            mapOf("ok" to false, "millis" to 0, "error" to e.message)
        }
        updateViews()
    }

    private fun chooseExplanations() {
        val levels = linkedMapOf(t("every change") to "always", t("only what is not obvious") to "essential", t("never") to "off")
        JBPopupFactory.getInstance().createPopupChooserBuilder(levels.keys.toList())
            .setTitle(t("Vergil: which changes should the agent explain?"))
            .setItemChosenCallback { ui { call("explanations/set", "level" to levels[it]); refreshSetup() } }
            .createPopup().showCenteredInCurrentWindow(project)
    }

    private suspend fun openConfig(scope: String) {
        val file = Path.of(setup?.text(if (scope == "user") "userFile" else "projectFile") ?: return)
        val vf = withContext(Dispatchers.IO) {
            if (!Files.exists(file)) {
                Files.createDirectories(file.parent)
                Files.writeString(file, "{\n  \"language\": \"\",\n  \"detail\": {\n    \"provider\": \"claude\",\n    \"model\": \"haiku\"\n  }\n}\n")
            }
            LocalFileSystem.getInstance().refreshAndFindFileByNioFile(file)
        } ?: return
        FileEditorManager.getInstance(project).openFile(vf, true)
    }

    private val agentNames = linkedMapOf("claude" to "Claude Code", "codex" to "Codex CLI")

    private fun chooseAgent() {
        JBPopupFactory.getInstance().createPopupChooserBuilder(agentNames.values.toList())
            .setTitle(t("Which agent writes the code in this project?"))
            .setItemChosenCallback { name -> ui { connect(agentNames.entries.first { it.value == name }.key) } }
            .createPopup().showCenteredInCurrentWindow(project)
    }

    /** Installs the Vergil plugin of an agent in a visible terminal, and keeps .vergil/ out of git. */
    private suspend fun connect(agent: String) {
        val name = agentNames.getValue(agent)
        val version = Agents.version(agent, root!!)
        if (version == null) {
            val url = if (agent == "claude") "https://code.claude.com/docs" else "https://developers.openai.com/codex/cli"
            return notify(t("Vergil: the {0} command was not found. Install {1}, then connect again.", agent, name), NotificationType.ERROR, t("Install {0}", name)) { BrowserUtil.browse(url) }
        }
        refreshSetup()
        val before = connectedAgents()
        if (!runInTerminal(t("Vergil: connect {0}", name), page?.ask("agentCommand", "connect", agent, version).string() ?: return)) return
        val ignored = ignoreVergil()
        if (agent == "codex") allowCodex()
        notify(
            (if (agent == "claude") t("Vergil: when the install finishes in the terminal, start (or restart) Claude Code in this folder.")
            else t("Vergil: when the install finishes, start Codex in this folder and trust the Vergil hooks when Codex asks: without them changes are not recorded.")) + ignored,
        )
        pollSetup { (connectedAgents() - before).isNotEmpty() }
    }

    private suspend fun updatePlugin(agent: String) {
        if (!runInTerminal(t("Vergil: update the plugin"), page?.ask("agentCommand", "updatePlugin", agent).string() ?: return)) return
        pollSetup { agents().none { it.text("id") == agent && it.text("problem") == "pluginOld" } }
    }

    private fun agents(): List<JsonObject> = setup?.getAsJsonArray("agents")?.map { it as JsonObject }.orEmpty()
    private fun connectedAgents(): Set<String> = agents().filter { it["connected"]?.asBoolean == true }.mapNotNull { it.text("id") }.toSet()

    /** False when the IDE has no terminal: the user gets the command to paste. */
    private fun runInTerminal(name: String, command: String): Boolean {
        if (openTerminal(project, root!!, name, command)) return true
        copy(command)
        notify(t("Vergil: command copied. Run it in a terminal, then restart the agent in this folder."))
        return false
    }

    /** Adds .vergil/ to the .gitignore of the project; returns a sentence for the user, or "". */
    private suspend fun ignoreVergil(): String {
        saveGitignore()
        val next = page?.ask("ignored", readGitignore() ?: return "").string() ?: return ""
        writeGitignore(next)
        return " " + t("Added .vergil/ to .gitignore: explanations stay local unless you remove that line.")
    }

    private suspend fun readGitignore(): String? = withContext(Dispatchers.IO) {
        val file = root!!.resolve(".gitignore")
        if (!Files.exists(root.resolve(".git"))) null else if (Files.exists(file)) Files.readString(file) else ""
    }

    /** Before changing it: what the user is typing in it must not be lost. */
    private fun saveGitignore() {
        val vf = LocalFileSystem.getInstance().findFileByNioFile(root!!.resolve(".gitignore")) ?: return
        FileDocumentManager.getInstance().run { getCachedDocument(vf)?.let(::saveDocument) }
    }

    private suspend fun writeGitignore(text: String) {
        val file = root!!.resolve(".gitignore")
        withContext(Dispatchers.IO) { Files.writeString(file, text) }
        LocalFileSystem.getInstance().refreshNioFiles(listOf(file), true, false, null)
        gitignore = text
    }

    /** Explanations and flows in git with the code, or only on this computer. */
    private suspend fun setSharing(shared: Boolean) {
        val question = t("Share the explanations and flows of this project with git? They are committed with your code; your requests, raw edits and caches stay on this computer.")
        if (shared && !confirm(question, "", t("Share"))) return
        saveGitignore()
        writeGitignore(page?.ask("shared", readGitignore() ?: return, shared.toString()).string() ?: return)
        updateViews()
        notify(
            if (shared) t("Vergil: .gitignore updated. Commit .vergil/annotations and .vergil/traces to share them.")
            else t("Vergil: .gitignore updated. Explanations stay on this computer."),
        )
    }

    private var setupPoll: Job? = null

    /** The command runs in the terminal: looks at the setup until it is done, for at most three minutes. */
    private fun pollSetup(done: () -> Boolean) {
        setupPoll?.cancel()
        setupPoll = scope.launch(Dispatchers.EDT) {
            repeat(60) {
                delay(3000)
                refreshSetup()
                if (done()) return@launch
            }
        }
    }

    /** Lets Codex call annotate without asking: a setting in ~/.codex/config.toml. */
    private suspend fun allowCodex() {
        val home = System.getenv("CODEX_HOME")?.ifEmpty { null } ?: Path.of(System.getProperty("user.home"), ".codex").toString()
        val config = Path.of(home, "config.toml")
        val question = t("Let Codex record explanations without asking each time? Vergil will add a setting for its annotate tool to {0}.", config)
        if (page?.ask("codexApproval", withContext(Dispatchers.IO) { if (Files.exists(config)) Files.readString(config) else "" }).string() == null) return
        if (!confirm(question, t("annotate only writes explanations under .vergil/ in your project."), t("Allow"))) return
        // Only appended, so that nothing else in the file is touched.
        val current = withContext(Dispatchers.IO) { if (Files.exists(config)) Files.readString(config) else "" }
        val next = page?.ask("codexApproval", current).string()
        if (next != null) withContext(Dispatchers.IO) {
            Files.createDirectories(config.parent)
            Files.writeString(config, next.substring(current.length), java.nio.file.StandardOpenOption.CREATE, java.nio.file.StandardOpenOption.APPEND)
        }
        refreshSetup()
    }

    // ---- commands -------------------------------------------------------------------

    private fun cursor(): Pair<String, Int>? {
        val editor = FileEditorManager.getInstance(project).selectedTextEditor ?: return null
        return (rel(editor.document) ?: return null) to editor.caretModel.logicalPosition.line + 1
    }

    /** The explanation at the cursor, else the current one. */
    private fun contextId(): String? {
        val (file, line) = cursor() ?: return currentId
        return resolved[file]?.map { it as JsonObject }?.firstOrNull { r -> r.text("state") != "lost" && r.obj("range")?.lines()?.contains(line) == true }?.text("id") ?: currentId
    }

    private fun onExplanation(block: suspend (String) -> Unit) = ui {
        val id = contextId()
        if (id == null) notify(t("Vergil: place the cursor in an explained block, or pick one in the Vergil view.")) else block(id)
    }

    private fun atCursor(block: suspend (String, Int) -> Unit) = ui {
        val at = cursor()
        if (at == null) notify(t("Vergil: open a file of this project first.")) else block(at.first, at.second)
    }

    fun nextCommand() = ui { next(currentId) }
    fun previousCommand() = ui { page?.ask("previous", currentId.orEmpty()).string()?.let { mode = null; reveal(it) } }
    fun approveCommand() = onExplanation { setStatus(it, "approved") }
    fun linesCommand() = onExplanation { openLines(it) }
    fun explainCommand() = atCursor { file, line -> explainCode(file, line) }
    fun overviewCommand() = atCursor { file, line -> overview(Overview("file", file, emptyList(), file, line)) }
    fun newFlowCommand() = ui { newFlow() }
    fun connectCommand() = ui { chooseAgent() }
    fun stepModeCommand() = ui { setStepMode(!stepOn) }
    fun moveStep(delta: Int) = ui {
        val m = mode as? Lines ?: return@ui
        val step = page?.ask("step") as? JsonObject ?: return@ui
        mode = m.copy(index = (step["index"].asInt + delta).coerceIn(0, (step["count"].asInt - 1).coerceAtLeast(0)))
        updateViews()
    }
    val hasSteps get() = mode is Lines

    fun historyCommand() = atCursor { file, line ->
        val text = document(file)?.second?.text ?: return@atCursor
        val loading = History(file, line)
        load(loading, { loading.copy(loading = false, error = it) }) {
            loading.copy(loading = false, data = call("history/at", "file" to file, "text" to text, "line" to line).asJsonObject)
        }
    }

    private suspend fun goToSymbol(symbol: String, file: String, line: Int) {
        if (file.isEmpty()) return notify(t("Vergil: symbol {0} not found.", symbol), NotificationType.WARNING)
        val (_, doc) = document(file) ?: return
        val name = symbol.split('.', ':', '#').last().removeSuffix("()")
        val at = if (line > 0) line else Regex("\\b${Regex.escape(name)}\\b").find(doc.text)?.let { doc.getLineNumber(it.range.first) + 1 } ?: 1
        open(file, at, focus = true)
    }
}
