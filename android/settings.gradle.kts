pluginManagement {
    val versionsFile = java.io.File(settingsDir, "../scripts/versions.env")
    val versions = java.util.Properties().apply {
        if (versionsFile.isFile) {
            versionsFile.inputStream().use { load(it) }
        }
    }
    val agpVersion = versions.getProperty("AGP_VERSION")
        ?: error("Missing AGP_VERSION in scripts/versions.env")
    val kotlinVersion = versions.getProperty("KOTLIN_VERSION")
        ?: error("Missing KOTLIN_VERSION in scripts/versions.env")

    repositories {
        google {
            content {
                includeGroupByRegex("com\\.android.*")
                includeGroupByRegex("com\\.google.*")
                includeGroupByRegex("androidx.*")
            }
        }
        mavenCentral()
        gradlePluginPortal()
    }
    plugins {
        id("com.android.application") version agpVersion
        id("org.jetbrains.kotlin.android") version kotlinVersion
        id("org.jetbrains.kotlin.plugin.compose") version kotlinVersion
    }
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "protoM"
include(":app")
