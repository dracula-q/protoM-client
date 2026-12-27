package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/**
 * Integration guard: Android owns no mascot state, settings actions, signals,
 * resources or source references. Desktop keeps its mascot and persisted
 * "mascot"/legacy "shoroh" settings untouched by Android patches.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class MascotStateRemovalRegressionTest {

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
    fun androidMainSourcesContainNoMascotStateReferences() {
        val main = File(androidAppDir(), "src/main/java")
        val banned = Regex(
            "ShorohSettingsUi|MascotEngine|MascotRenderer|MascotCompiledRig|MascotRigSpec|" +
                "mascotNetworkEvent|mascotScreenKnockSignal|mascotScreenWipeSignal|" +
                "shorohResetSignal|shorohReset|updateShorohSettings|resetShorohPosition|" +
                "SettingsTab\\.SHOROH|theme_shoroh"
        )
        val offenders = main.walkTopDown()
            .filter { it.isFile && it.extension == "kt" }
            .filter { banned.containsMatchIn(it.readText(Charsets.UTF_8)) }
            .map { it.relativeTo(File(androidAppDir(), "src/main")).path }
            .toList()
        assertTrue("Mascot state references remain in Android main sources: $offenders", offenders.isEmpty())
    }

    @Test
    fun androidStringResourcesAcrossAllFilesContainNoMascotCopy() {
        val res = File(androidAppDir(), "src/main/res")
        val valuesDirs = res.listFiles()?.filter { it.isDirectory && it.name.startsWith("values") } ?: emptyList()
        assertTrue(valuesDirs.isNotEmpty())
        val offenders = mutableListOf<String>()
        for (dir in valuesDirs) {
            for (xml in dir.listFiles()?.filter { it.extension == "xml" } ?: emptyList()) {
                if (xml.readText(Charsets.UTF_8).contains("shoroh", ignoreCase = true) ||
                    xml.readText(Charsets.UTF_8).contains("mascot", ignoreCase = true)
                ) {
                    offenders.add(xml.relativeTo(res).path)
                }
            }
        }
        assertTrue("Mascot resource copy remains: $offenders", offenders.isEmpty())
    }

    @Test
    fun androidStateModelAndActionsExposeNoMascotApi() {
        val settingsFields = SettingsUi::class.java.declaredFields.map { it.name.lowercase() }
        assertTrue(settingsFields.none { "shoroh" in it || "mascot" in it })
        val uiFields = ClientUiState::class.java.declaredFields.map { it.name.lowercase() }
        assertTrue(uiFields.none { "shoroh" in it || "mascot" in it })
        val actionFields = SettingsActions::class.java.declaredFields.map { it.name.lowercase() }
        assertTrue(actionFields.none { "shoroh" in it || "mascot" in it })
        val toastMethods = ToastStrings::class.java.declaredMethods.map { it.name.lowercase() }
        assertTrue(toastMethods.none { "shoroh" in it || "mascot" in it })
        assertThrows(ClassNotFoundException::class.java) {
            Class.forName("dev.protom.client.state.ShorohSettingsUi")
        }
    }

    @Test
    fun legacyDesktopMascotKeysStillParseWithoutAffectingAndroidSettings() {
        val parsed = MobileJsonParser.parseSettings(
            """{
                "language":"ru",
                "theme":"light",
                "shoroh":{"enabled":false,"reduced_motion":true,"autonomous_freq":"rarely"},
                "mascot":{"enabled":true,"autonomous_freq":"often","pos_x":12.5},
                "workspace":{"compact_sidebar":true},
                "split_tunnel":{"mode":"exclude","domains":["example.org"],"apps":["com.example.app"]}
            }"""
        )
        assertEquals("ru", parsed.language)
        assertEquals("light", parsed.theme)
        assertFalse(parsed.wideSplitPanels)
        assertEquals(SplitTunnelMode.EXCLUDE, parsed.splitTunnel.mode)
        assertEquals(listOf("example.org"), parsed.splitTunnel.domains)
        assertEquals(listOf("com.example.app"), parsed.splitTunnel.apps)
    }

    @Test
    fun androidSettingsPatchesNeverTouchDesktopMascotSettings() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = PatchCaptureGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.setLanguage("ru")
        ctrl.setStartOnBoot(true)
        ctrl.setAutoConnect(true)
        ctrl.setWideSplitPanels(false)
        runCurrent()

        val keys = gw.patches.flatMap { obj -> obj.keys().asSequence().toList() }.toSet()
        assertTrue("Expected Android settings patches, got ${gw.patches}", keys.containsAll(
            setOf("language", "autostart", "auto_connect", "wide_split_panels")
        ))
        for (obj in gw.patches) {
            assertFalse("Patch must not carry desktop mascot state: $obj", obj.has("mascot"))
            assertFalse("Patch must not carry legacy shoroh state: $obj", obj.has("shoroh"))
        }
    }

    private class PatchCaptureGateway : ControllerGateway {
        val patches = mutableListOf<JSONObject>()

        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = false)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi()
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "", false, 0L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "", false, 0L, 0.0, "")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"
        override fun updateSettingsPatch(patchJson: String) {
            patches.add(JSONObject(patchJson))
        }
    }
}
