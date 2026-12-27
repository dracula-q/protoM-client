package dev.protom.client.ui

import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.File

/**
 * Regression guard for the Android decision to remove the mascot completely:
 * implementation classes, renderer assets, drawables, settings copy and old tests
 * must not come back into the Android application.
 */
class MascotRemovalRegressionTest {

    private fun androidAppDir(): File {
        val cwd = File("").absoluteFile
        val candidates = listOf(
            cwd,
            File(cwd, "app"),
            File(cwd, "android/app"),
            File(cwd.parentFile ?: cwd, "android/app"),
            File(cwd.parentFile?.parentFile ?: cwd, "android/app"),
        )
        return candidates.firstOrNull { File(it, "src/main").isDirectory }
            ?: error("Cannot locate android/app from ${cwd.path}")
    }

    @Test
    fun mascotImplementationAssetsAndOldTestAreRemoved() {
        val app = androidAppDir()
        assertFalse("Mascot assets must be gone", File(app, "src/main/assets/mascot").exists())
        assertFalse(File(app, "src/main/java/dev/protom/client/ui/MascotEngine.kt").exists())
        assertFalse(File(app, "src/main/java/dev/protom/client/ui/MascotRenderer.kt").exists())
        assertFalse(File(app, "src/test/java/dev/protom/client/ui/MascotEngineTest.kt").exists())
        assertFalse(File(app, "src/main/res/drawable/bg_pm_topography.xml").exists())
        assertFalse(File(app, "src/main/res/drawable/bg_pm_topography_light.xml").exists())
    }

    @Test
    fun mascotStringsAreRemovedFromBothLocales() {
        val app = androidAppDir()
        for (relative in listOf(
            "src/main/res/values/strings.xml",
            "src/main/res/values-ru/strings.xml",
        )) {
            val xml = File(app, relative).readText(Charsets.UTF_8)
            assertFalse("$relative still contains mascot strings", xml.contains("shoroh", ignoreCase = true))
        }
    }

    @Test
    fun mascotClassesAreNotOnAndroidClasspath() {
        assertThrows(ClassNotFoundException::class.java) {
            Class.forName("dev.protom.client.ui.MascotEngine")
        }
        assertThrows(ClassNotFoundException::class.java) {
            Class.forName("dev.protom.client.ui.MascotRendererKt")
        }
    }
}
