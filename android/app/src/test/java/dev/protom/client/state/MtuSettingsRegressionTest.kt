package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

@OptIn(ExperimentalCoroutinesApi::class)
class MtuSettingsRegressionTest {

    private class MtuFakeGateway : ControllerGateway {
        var storedMtu = MtuRules.DEFAULT
        var failPatch = false
        val patches = mutableListOf<String>()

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
            onProgress: (step: Int, total: Int, label: String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "", false, 0L, 0.0, "")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = SettingsUi(mtu = storedMtu)

        override fun updateSettingsPatch(patchJson: String) {
            patches.add(patchJson)
            if (failPatch) throw IllegalStateException("storage write failed")
            val obj = JSONObject(patchJson)
            storedMtu = obj.getInt("mtu")
        }
    }

    @Test
    fun mtuRulesValidateParseAndSanitize() {
        assertEquals(1500, MtuRules.DEFAULT)
        assertFalse(MtuRules.isValid(MtuRules.MIN - 1))
        assertTrue(MtuRules.isValid(MtuRules.MIN))
        assertTrue(MtuRules.isValid(MtuRules.MAX))
        assertFalse(MtuRules.isValid(MtuRules.MAX + 1))
        assertEquals(MtuRules.DEFAULT, MtuRules.sanitize(10))
        assertEquals(1400, MtuRules.sanitize(1400))

        assertEquals(1500, MtuRules.parseInput(" 1500 "))
        assertEquals(576, MtuRules.parseInput("576"))
        assertNull(MtuRules.parseInput(""))
        assertNull(MtuRules.parseInput("-1"))
        assertNull(MtuRules.parseInput("12.5"))
        assertNull(MtuRules.parseInput("abc"))
        assertNull(MtuRules.parseInput("123456"))
        assertNull(MtuRules.validateInput("575"))
        assertNull(MtuRules.validateInput("65536"))
        assertNull(MtuRules.validateInput("0"))
        assertEquals(1500, MtuRules.validateInput("1500"))
    }

    @Test
    fun parseSettingsDefaultsAndSanitizesInvalidMtu() {
        assertEquals(1500, MobileJsonParser.parseSettings("""{"language":"ru"}""").mtu)
        assertEquals(1400, MobileJsonParser.parseSettings("""{"mtu":1400}""").mtu)
        assertEquals(1500, MobileJsonParser.parseSettings("""{"mtu":100}""").mtu)
        assertEquals(1500, MobileJsonParser.parseSettings("""{"mtu":70000}""").mtu)
    }

    @Test
    fun stateControllerSavesRollsBackAndRejectsInvalidMtu() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = MtuFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()
        assertEquals(1500, ctrl.state.value.settings.mtu)

        ctrl.setMtu(1400)
        assertEquals(1400, ctrl.state.value.settings.mtu)
        runCurrent()
        assertEquals(1400, gw.storedMtu)
        assertEquals(1, gw.patches.size)
        assertEquals(1400, JSONObject(gw.patches.single()).getInt("mtu"))
        assertEquals("MTU saved · applies on next connect", ctrl.state.value.toastMessage)

        gw.failPatch = true
        ctrl.setMtu(1280)
        runCurrent()
        assertEquals(1400, ctrl.state.value.settings.mtu)
        assertTrue(ctrl.state.value.toastMessage.orEmpty().contains("storage write failed"))

        gw.failPatch = false
        val before = gw.patches.size
        ctrl.setMtu(100)
        runCurrent()
        assertEquals(1400, ctrl.state.value.settings.mtu)
        assertEquals(before, gw.patches.size)
        assertEquals("MTU must be from 576 to 65535", ctrl.state.value.toastMessage)
    }

    @Test
    fun mtuAndLogFilterResourcesArePresentInBothLocales() {
        fun findResDir(): File {
            var dir: File? = File(System.getProperty("user.dir") ?: ".").absoluteFile
            while (dir != null) {
                listOf(
                    File(dir, "src/main/res"),
                    File(dir, "android/app/src/main/res"),
                    File(dir, "clients/android/app/src/main/res"),
                ).firstOrNull { it.isDirectory }?.let { return it }
                dir = dir.parentFile
            }
            error("res dir not found")
        }
        fun load(file: File): Map<String, String> {
            val root = DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(file).documentElement
            val out = LinkedHashMap<String, String>()
            val nodes = root.childNodes
            for (i in 0 until nodes.length) {
                val el = nodes.item(i) as? Element ?: continue
                if (el.tagName == "string") out[el.getAttribute("name")] = el.textContent ?: ""
            }
            return out
        }
        val res = findResDir()
        val en = load(File(res, "values/strings.xml"))
        val ru = load(File(res, "values-ru/strings.xml"))
        assertEquals("Warnings", en["log_filter_warn"])
        assertEquals("Предупреждения", ru["log_filter_warn"])
        val enSettings = load(File(res, "values/settings.xml"))
        val ruSettings = load(File(res, "values-ru/settings.xml"))
        listOf("setting_mtu_title", "setting_mtu_caption", "setting_mtu_active_caption", "setting_mtu_invalid")
            .forEach { key ->
                assertTrue("missing EN $key", enSettings[key]?.isNotBlank() == true)
                assertTrue("missing RU $key", ruSettings[key]?.isNotBlank() == true)
            }
        listOf(
            "diag_running",
            "diag_cancelling",
            "diag_step_progress",
            "diag_result_title",
            "diag_result_pass",
            "diag_result_fail",
            "diag_result_cancelled",
            "diag_result_error",
            "diag_service_unavailable",
            "toast_mtu_saved",
            "toast_mtu_invalid",
            "toast_mtu_save_failed",
        ).forEach { key ->
            assertTrue("missing EN $key", en[key]?.isNotBlank() == true)
            assertTrue("missing RU $key", ru[key]?.isNotBlank() == true)
        }
    }
}
