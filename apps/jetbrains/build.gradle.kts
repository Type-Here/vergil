plugins {
    kotlin("jvm") version "2.2.20"
    id("org.jetbrains.intellij.platform") version "2.20.1"
}

val repo = rootDir.resolve("../..")

group = "io.github.typehere"
// The same version everywhere (scripts/version.sh checks the others).
version = Regex("\"version\": *\"([^\"]+)\"").find(repo.resolve("plugin/.claude-plugin/plugin.json").readText())!!.groupValues[1]

repositories {
    mavenCentral()
    intellijPlatform { defaultRepositories() }
}

dependencies {
    intellijPlatform {
        val local = providers.gradleProperty("localIde").orNull
        if (local != null) local(local) else create("PY", providers.gradleProperty("platformVersion").get())
        bundledPlugin("org.jetbrains.plugins.terminal")
    }
    testImplementation("junit:junit:4.13.2")
}

kotlin { jvmToolchain(21) }

intellijPlatform {
    buildSearchableOptions = false
    instrumentCode = false
    pluginConfiguration {
        ideaVersion {
            sinceBuild = "253"
            untilBuild = provider { null }
        }
    }
    // ./gradlew verifyPlugin -PverifyIdes=/opt/idea,/opt/clion
    pluginVerification {
        ides { providers.gradleProperty("verifyIdes").orNull?.split(",")?.forEach { local(it) } }
    }
}

// The page of the tool window, from ui/ (shared with VS Code).
val page = tasks.register<Exec>("page") {
    val out = layout.buildDirectory.file("page/page.js")
    inputs.dir(repo.resolve("ui"))
    inputs.file(repo.resolve("apps/vscode/l10n/bundle.l10n.it.json"))
    outputs.file(out)
    workingDir = repo
    commandLine("bun", "build", "ui/jetbrains.ts", "--target", "browser", "--format", "iife", "--outfile", out.get().asFile.path)
}

// scripts/package-jetbrains.sh: one package per platform, with its binary.
val binary = providers.gradleProperty("vergilBinary").orNull?.let(::file)
if (binary != null) {
    val target = providers.gradleProperty("vergilTarget").get()
    tasks.prepareSandbox {
        from(binary) {
            into(pluginName.map { "$it/bin" })
            rename { if (target.startsWith("win32")) "vergil.exe" else "vergil" }
            filePermissions { unix("755") }
        }
        from(repo.resolve("LICENSE")) { into(pluginName) }
        from(repo.resolve("THIRD_PARTY_NOTICES.txt")) { into(pluginName) }
    }
    tasks.buildPlugin {
        archiveClassifier = target
        useFileSystemPermissions() // keeps the binary executable
    }
}

tasks.processResources {
    from(page) { into("page") }
    from(repo.resolve("ui/sidebar.css")) { into("page") }
    from(repo.resolve("apps/vscode/l10n/bundle.l10n.it.json")) { into("l10n") }
}
