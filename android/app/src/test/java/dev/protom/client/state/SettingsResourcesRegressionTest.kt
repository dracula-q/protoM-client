package dev.protom.client.state

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

/**
 * Ensures the dedicated settings.xml RU/EN resources stay in sync and are
 * actually referenced by MoreScreen. (The shared check-android-strings script
 * is owned by the integrator and may not yet scan split resource files.)
 */
class SettingsResourcesRegressionTest {

    private val expectedKeys = setOf(
        "setting_start_on_boot_help",
        "setting_auto_connect_help",
        "setting_vpn_permission",
        "setting_vpn_permission_granted",
        "setting_vpn_permission_missing",
        "setting_vpn_permission_allowed",
        "action_allow_vpn",
        "update_skipped",
        "update_error",
    )
    private val placeholder = Regex("""%(?:\d+\$)?[-#+ 0,(]*\d*(?:\.\d+)?[sdfxXc]""")

    private fun findResDir(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").absoluteFile
        while (dir != null) {
            val candidates = listOf(
                File(dir, "src/main/res"),
                File(dir, "android/app/src/main/res"),
                File(dir, "clients/android/app/src/main/res"),
            )
            candidates.firstOrNull { it.isDirectory }?.let { return it }
            dir = dir.parentFile
        }
        error("Android res dir not found from user.dir=${System.getProperty("user.dir")}")
    }

    private fun loadStrings(file: File): Map<String, String> {
        val factory = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }
        val root = factory.newDocumentBuilder().parse(file).documentElement
        val out = LinkedHashMap<String, String>()
        val children = root.childNodes
        for (i in 0 until children.length) {
            val el = children.item(i) as? Element ?: continue
            if (el.tagName == "string") {
                val name = el.getAttribute("name")
                out[name] = el.textContent ?: ""
            }
        }
        return out
    }

    @Test
    fun settingsXmlRuEnMatchAndAreReferenced() {
        val res = findResDir()
        val en = loadStrings(File(res, "values/settings.xml"))
        val ru = loadStrings(File(res, "values-ru/settings.xml"))
        assertEquals("RU/EN settings.xml key sets must match", en.keys, ru.keys)
        for (key in expectedKeys) {
            assertTrue("missing EN key $key", en[key]?.isNotBlank() == true)
            assertTrue("missing RU key $key", ru[key]?.isNotBlank() == true)
            assertEquals(
                "placeholder mismatch for $key",
                placeholder.findAll(en[key].orEmpty()).map { it.value }.toList(),
                placeholder.findAll(ru[key].orEmpty()).map { it.value }.toList(),
            )
        }
        val mainDir = res.absoluteFile.parentFile
        val moreSource = listOfNotNull(
            mainDir?.let { File(it, "java/dev/protom/client/ui/MoreScreen.kt") },
            mainDir?.parentFile?.parentFile?.let {
                File(it, "src/main/java/dev/protom/client/ui/MoreScreen.kt")
            },
        ).firstOrNull { it.isFile }
        assertTrue("MoreScreen.kt not found", moreSource != null)
        val source = moreSource!!.readText()
        for (key in expectedKeys) {
            assertTrue("MoreScreen does not reference R.string.$key", source.contains("R.string.$key"))
        }
    }
}
