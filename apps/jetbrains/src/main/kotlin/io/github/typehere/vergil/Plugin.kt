package io.github.typehere.vergil

import com.intellij.openapi.actionSystem.ActionUpdateThread
import com.intellij.openapi.actionSystem.AnActionEvent
import com.intellij.openapi.application.EDT
import com.intellij.openapi.project.DumbAware
import com.intellij.openapi.project.DumbAwareAction
import com.intellij.openapi.project.Project
import com.intellij.openapi.startup.ProjectActivity
import com.intellij.openapi.wm.ToolWindow
import com.intellij.openapi.wm.ToolWindowFactory
import com.intellij.ui.components.JBLabel
import com.intellij.ui.content.ContentFactory
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

class Startup : ProjectActivity {
    override suspend fun execute(project: Project) {
        withContext(Dispatchers.IO) { runCatching { Binary.seedShared() } }
        withContext(Dispatchers.EDT) { project.vergil.start() }
    }
}

class Sidebar : ToolWindowFactory, DumbAware {
    override fun createToolWindowContent(project: Project, toolWindow: ToolWindow) {
        val view = project.vergil.page?.component ?: JBLabel(t("Vergil needs the embedded browser (JCEF), which this IDE does not have."))
        toolWindow.contentManager.addContent(ContentFactory.getInstance().createContent(view, null, false))
    }
}

/** An action whose name is translated like every other message. */
abstract class VergilAction(private val name: String, private val run: VergilProject.() -> Unit) : DumbAwareAction() {
    init {
        templatePresentation.text = t(name)
    }

    override fun getActionUpdateThread() = ActionUpdateThread.EDT
    override fun update(e: AnActionEvent) {
        e.presentation.text = t(name)
        e.presentation.isEnabledAndVisible = e.project?.vergil?.root != null
    }
    override fun actionPerformed(e: AnActionEvent) {
        e.project?.vergil?.run()
    }
}

class NextAction : VergilAction("Next Explanation", VergilProject::nextCommand)
class PreviousAction : VergilAction("Previous Explanation", VergilProject::previousCommand)
class ApproveAction : VergilAction("Approve Explanation", VergilProject::approveCommand)
class LinesAction : VergilAction("Explain Line by Line", VergilProject::linesCommand)
class ExplainAction : VergilAction("Explain This Function", VergilProject::explainCommand)
class HistoryAction : VergilAction("Why is this here?", VergilProject::historyCommand)
class OverviewAction : VergilAction("Overview of the Type or File at the Cursor", VergilProject::overviewCommand)
class StepModeAction : VergilAction("Turn Step Mode On or Off", VergilProject::stepModeCommand)
class NewFlowAction : VergilAction("New flow", VergilProject::newFlowCommand)
class ConnectAction : VergilAction("Connect an agent", VergilProject::connectCommand)
class RefreshAction : VergilAction("Refresh", { refresh() })
class RestartAction : VergilAction("Restart Backend", VergilProject::restart)

abstract class LineStepAction(name: String, delta: Int) : VergilAction(name, { moveStep(delta) }) {
    override fun update(e: AnActionEvent) {
        super.update(e)
        e.presentation.isEnabled = e.presentation.isEnabled && e.project!!.vergil.hasSteps
    }
}
class NextLineAction : LineStepAction("Next Line-by-Line Step", 1)
class PreviousLineAction : LineStepAction("Previous Line-by-Line Step", -1)
