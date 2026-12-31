package io.github.typehere.vergil

import com.intellij.icons.AllIcons
import com.intellij.openapi.actionSystem.AnAction
import com.intellij.openapi.actionSystem.AnActionEvent
import com.intellij.openapi.editor.ComponentInlayAlignment
import com.intellij.openapi.editor.Document
import com.intellij.openapi.editor.Editor
import com.intellij.openapi.editor.EditorCustomElementRenderer
import com.intellij.openapi.editor.Inlay
import com.intellij.openapi.editor.InlayProperties
import com.intellij.openapi.editor.addComponentInlay
import com.intellij.openapi.editor.colors.EditorFontType
import com.intellij.openapi.editor.impl.DocumentMarkupModel
import com.intellij.openapi.editor.markup.GutterIconRenderer
import com.intellij.openapi.editor.markup.HighlighterLayer
import com.intellij.openapi.editor.markup.HighlighterTargetArea
import com.intellij.openapi.editor.markup.LineMarkerRenderer
import com.intellij.openapi.editor.markup.RangeHighlighter
import com.intellij.openapi.editor.markup.TextAttributes
import com.intellij.openapi.project.DumbAware
import com.intellij.openapi.project.Project
import com.intellij.openapi.util.Disposer
import com.intellij.openapi.util.IconLoader
import com.intellij.ui.JBColor
import com.intellij.ui.components.JBHtmlPane
import com.intellij.util.ui.JBUI
import java.awt.BorderLayout
import java.awt.Color
import java.awt.Cursor
import java.awt.Graphics
import java.awt.Rectangle
import javax.swing.Icon
import javax.swing.JButton
import javax.swing.JPanel
import javax.swing.event.HyperlinkEvent

object Colors {
    val accent = JBColor(0xB7791F, 0xE8B04B)
    val approved = JBColor(0x388A34, 0x73C991)
    val stale = JBColor(0xBF8803, 0xF0A35C)
    val open = JBColor(0xFBF6EC, 0x2E2A22)
    val step = JBColor(0xF6ECD6, 0x3D3423)
}

object Icons {
    @JvmField val vergil: Icon = IconLoader.getIcon("/icons/vergil.svg", Icons::class.java)
    val open: Icon = IconLoader.getIcon("/icons/open.svg", Icons::class.java)
    val approved: Icon = IconLoader.getIcon("/icons/approved.svg", Icons::class.java)
    val stale: Icon = IconLoader.getIcon("/icons/stale.svg", Icons::class.java)
}

/** The state of an explained block in the editor. */
enum class Mark(val icon: Icon, val color: Color) {
    OPEN(Icons.open, Colors.accent), APPROVED(Icons.approved, Colors.approved), STALE(Icons.stale, Colors.stale)
}

data class Block(val id: String, val lines: IntRange, val mark: Mark, val tooltip: String)

/** Highlights and gutter icons. Lines are 1-based, as in the backend. Call on the UI thread. */
class Marks(private val project: Project, private val onClick: (String) -> Unit) {
    private val blocks = HashMap<Document, List<RangeHighlighter>>()
    private var step: Pair<Document, RangeHighlighter>? = null
    private val badges = ArrayList<Inlay<*>>()

    fun show(doc: Document, list: List<Block>) {
        remove(doc)
        if (list.isEmpty()) return
        blocks[doc] = list.map { b ->
            highlight(doc, b.lines, HighlighterLayer.FIRST, if (b.mark == Mark.OPEN) Colors.open else null).apply {
                if (b.mark != Mark.APPROVED) {
                    setErrorStripeMarkColor(b.mark.color)
                    lineMarkerRenderer = Bar(b.mark.color)
                }
                gutterIconRenderer = Gutter(b, onClick)
            }
        }
    }

    fun remove(doc: Document) {
        blocks.remove(doc)?.forEach { it.dispose() }
    }

    fun step(doc: Document?, lines: IntRange?) {
        step?.second?.dispose()
        step = if (doc == null || lines == null) null else doc to highlight(doc, lines, HighlighterLayer.FIRST + 1, Colors.step).apply { lineMarkerRenderer = Bar(Colors.accent) }
    }

    /** "branch: expired" after the lines of a flow step. */
    fun badges(editor: Editor?, labels: Map<Int, String>) {
        badges.forEach { Disposer.dispose(it) }
        badges.clear()
        for ((line, text) in labels) if (editor != null && line in 1..editor.document.lineCount) {
            editor.inlayModel.addAfterLineEndElement(editor.document.getLineEndOffset(line - 1), true, Badge(text))?.let { badges += it }
        }
    }

    fun clear() {
        blocks.keys.toList().forEach(::remove)
        step(null, null)
        badges(null, emptyMap())
    }

    private fun highlight(doc: Document, lines: IntRange, layer: Int, background: Color?): RangeHighlighter {
        val last = (doc.lineCount - 1).coerceAtLeast(0)
        val from = (lines.first - 1).coerceIn(0, last)
        val to = (lines.last - 1).coerceIn(from, last)
        val attributes = TextAttributes().apply { backgroundColor = background }
        return DocumentMarkupModel.forDocument(doc, project, true)
            .addRangeHighlighter(doc.getLineStartOffset(from), doc.getLineEndOffset(to), layer, attributes, HighlighterTargetArea.LINES_IN_RANGE)
    }

    private class Bar(private val color: Color) : LineMarkerRenderer {
        override fun paint(editor: Editor, g: Graphics, r: Rectangle) {
            g.color = color
            g.fillRect(r.x, r.y, JBUI.scale(3), r.height)
        }
    }

    private class Gutter(private val block: Block, private val onClick: (String) -> Unit) : GutterIconRenderer(), DumbAware {
        override fun getIcon() = block.mark.icon
        override fun getTooltipText() = block.tooltip
        override fun isNavigateAction() = true
        override fun getClickAction(): AnAction = object : AnAction() {
            override fun actionPerformed(e: AnActionEvent) = onClick(block.id)
        }
        override fun equals(other: Any?) = other is Gutter && other.block == block
        override fun hashCode() = block.hashCode()
    }

    private class Badge(private val text: String) : EditorCustomElementRenderer {
        private fun font(editor: Editor) = editor.colorsScheme.getFont(EditorFontType.ITALIC)
        override fun calcWidthInPixels(inlay: Inlay<*>) = inlay.editor.contentComponent.getFontMetrics(font(inlay.editor)).stringWidth("  $text")
        override fun paint(inlay: Inlay<*>, g: Graphics, r: Rectangle, attributes: TextAttributes) {
            g.font = font(inlay.editor)
            g.color = Colors.accent
            g.drawString("  $text", r.x, r.y + inlay.editor.ascent)
        }
    }
}

/** The card of an explanation or flow step, between the lines of the editor. One at a time. */
class Card(private val onLink: (command: String, args: String) -> Unit, private val onClose: () -> Unit) {
    private var inlay: Inlay<*>? = null
    private var pane: JBHtmlPane? = null
    private var editor: Editor? = null
    private var html = ""

    val isOpen get() = inlay?.isValid == true

    fun show(target: Editor, lines: IntRange, content: String) {
        if (content.isEmpty()) return close()
        if (isOpen && editor === target && content == html && inlay?.offset == offset(target, lines)) return
        close()
        val text = object : JBHtmlPane() {
            // The text wraps at the width of the editor, and its height follows
            // from that: the close button and the borders take the rest.
            override fun getPreferredSize() = run {
                val width = (target.scrollingModel.visibleArea.width - JBUI.scale(60)).coerceAtLeast(JBUI.scale(160))
                setSize(width, Short.MAX_VALUE.toInt())
val view = getUI().getRootView(this)
                view.setSize(width.toFloat(), 0f)
                java.awt.Dimension(width, view.getPreferredSpan(javax.swing.text.View.Y_AXIS).toInt() + insets.top + insets.bottom)
            }
        }
        text.isEditable = false
        text.isOpaque = false
        text.text = "<html><body>$content</body></html>"
        text.addHyperlinkListener { e ->
            if (e.eventType == HyperlinkEvent.EventType.ACTIVATED) {
                val link = e.description.removePrefix("vergil:")
                onLink(link.substringBefore('?'), java.net.URLDecoder.decode(link.substringAfter('?', "").replace("+", "%2B"), Charsets.UTF_8))
            }
        }
        val dismiss = JButton(AllIcons.Actions.Close).apply {
            isBorderPainted = false
            isContentAreaFilled = false
            preferredSize = JBUI.size(22, 22)
            margin = JBUI.emptyInsets()
            toolTipText = t("Close")
            addActionListener { close(); onClose() }
        }
        val panel = JPanel(BorderLayout()).apply {
            background = JBColor.namedColor("Editor.SearchField.background", JBColor(0xFFFFFF, 0x2B2D30))
            border = JBUI.Borders.compound(JBUI.Borders.customLine(Colors.accent, 1, 3, 1, 1), JBUI.Borders.empty(4, 10))
            cursor = Cursor.getDefaultCursor()
            add(text, BorderLayout.CENTER)
            add(JPanel(BorderLayout()).apply { isOpaque = false; add(dismiss, BorderLayout.NORTH) }, BorderLayout.EAST)
        }
        val added = target.addComponentInlay(offset(target, lines), InlayProperties().showAbove(false).relatesToPrecedingText(true), panel, ComponentInlayAlignment.FIT_VIEWPORT_WIDTH)
        if (added == null) return Disposer.dispose(text)
        Disposer.register(added, text)
        inlay = added
        pane = text
        editor = target
        html = content
    }

    private fun offset(editor: Editor, lines: IntRange) = editor.document.run { getLineEndOffset((lines.last - 1).coerceIn(0, (lineCount - 1).coerceAtLeast(0))) }

    fun close() {
        inlay?.let { Disposer.dispose(it) }
        inlay = null
        pane = null
        editor = null
        html = ""
    }
}
