package io.github.typehere.vergil

import com.intellij.openapi.application.ApplicationManager
import com.intellij.openapi.components.PersistentStateComponent
import com.intellij.openapi.components.Service
import com.intellij.openapi.components.State
import com.intellij.openapi.components.Storage
import com.intellij.openapi.components.service
import com.intellij.openapi.options.BoundConfigurable
import com.intellij.openapi.project.ProjectManager
import com.intellij.ui.dsl.builder.AlignX
import com.intellij.ui.dsl.builder.bindItem
import com.intellij.ui.dsl.builder.bindSelected
import com.intellij.ui.dsl.builder.bindText
import com.intellij.ui.dsl.builder.panel
import com.intellij.util.xmlb.XmlSerializerUtil

@Service
@State(name = "Vergil", storages = [Storage("vergil.xml")])
class Settings : PersistentStateComponent<Settings> {
    var backendPath = ""
    var quiz = false
    var language = ""
    var detailProvider = ""
    var detailModel = ""
    var detailBaseUrl = ""
    var detailApiKeyEnv = ""

    override fun getState() = this
    override fun loadState(state: Settings) = XmlSerializerUtil.copyBean(state, this)

    /** Given to the backend as environment variables; empty ones are left to its configuration files. */
    fun environment(): Map<String, String> = mapOf(
        "VERGIL_LANGUAGE" to language,
        "VERGIL_DETAIL_PROVIDER" to detailProvider,
        "VERGIL_DETAIL_MODEL" to detailModel,
        "VERGIL_DETAIL_BASE_URL" to detailBaseUrl,
        "VERGIL_DETAIL_API_KEY_ENV" to detailApiKeyEnv,
    ).mapValues { it.value.trim() }.filterValues { it.isNotEmpty() }

    companion object {
        fun get(): Settings = ApplicationManager.getApplication().service()
    }
}

class SettingsPage : BoundConfigurable("Vergil") {
    override fun createPanel() = panel {
        val s = Settings.get()
        row(t("Language of the detailed explanations")) {
            textField().align(AlignX.FILL).bindText(s::language).comment(t("e.g. Italian. Empty: the language of the explanations."))
        }
        group(t("Detail model")) {
            row(t("Provider")) {
                comboBox(listOf("", "claude", "openai", "ollama", "off")).bindItem({ s.detailProvider }, { s.detailProvider = it.orEmpty() })
                    .comment(t("Empty: from the Vergil configuration file, else claude."))
            }
            row(t("Model")) { textField().align(AlignX.FILL).bindText(s::detailModel).comment(t("e.g. haiku (claude) or qwen2.5-coder (ollama)")) }
            row(t("Base URL")) { textField().align(AlignX.FILL).bindText(s::detailBaseUrl) }
            row(t("Variable with the API key")) {
                textField().align(AlignX.FILL).bindText(s::detailApiKeyEnv).comment(t("Name of the environment variable. The key itself is never stored in settings."))
            }
        }
        row { checkBox(t("Offer \"Quiz me\" in the explanation cards")).bindSelected(s::quiz) }
        row(t("Path of the vergil binary")) { textField().align(AlignX.FILL).bindText(s::backendPath).comment(t("Empty: the one that comes with the plugin.")) }
    }

    override fun apply() {
        super.apply()
        for (p in ProjectManager.getInstance().openProjects) p.vergil.settingsChanged()
    }
}
