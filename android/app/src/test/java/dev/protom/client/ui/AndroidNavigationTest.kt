package dev.protom.client.ui

import dev.protom.client.state.AppSection
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

class AndroidNavigationTest {

    @Test
    fun bottomNavigationHasStrictlyThreeDestinations() {
        assertEquals(
            listOf(AppSection.OVERVIEW, AppSection.RULES, AppSection.MORE),
            AndroidNavigation.bottomTabs,
        )
    }

    @Test
    fun nestedSectionsKeepMoreIndicatorActive() {
        assertEquals(AppSection.OVERVIEW, AndroidNavigation.selectedTab(AppSection.OVERVIEW))
        assertEquals(AppSection.RULES, AndroidNavigation.selectedTab(AppSection.RULES))
        assertEquals(AppSection.MORE, AndroidNavigation.selectedTab(AppSection.MORE))
        assertEquals(AppSection.MORE, AndroidNavigation.selectedTab(AppSection.PROFILES))
        assertEquals(AppSection.MORE, AndroidNavigation.selectedTab(AppSection.SERVERS))
        assertTrue(AndroidNavigation.isNestedUnderMore(AppSection.PROFILES))
        assertTrue(AndroidNavigation.isNestedUnderMore(AppSection.SERVERS))
        assertTrue(AndroidNavigation.isNestedUnderMore(AppSection.MORE))
        assertFalse(AndroidNavigation.isNestedUnderMore(AppSection.RULES))
    }

    @Test
    fun blankSwipeMovesOneMainSectionAndMirrorsInRtl() {
        assertEquals(AppSection.RULES, AndroidNavigation.swipeDestination(AppSection.OVERVIEW, HorizontalSwipe.Left, rtl = false))
        assertEquals(AppSection.MORE, AndroidNavigation.swipeDestination(AppSection.RULES, HorizontalSwipe.Left, rtl = false))
        assertEquals(AppSection.OVERVIEW, AndroidNavigation.swipeDestination(AppSection.RULES, HorizontalSwipe.Right, rtl = false))
        assertEquals(AppSection.RULES, AndroidNavigation.swipeDestination(AppSection.OVERVIEW, HorizontalSwipe.Right, rtl = true))
        assertEquals(AppSection.OVERVIEW, AndroidNavigation.swipeDestination(AppSection.RULES, HorizontalSwipe.Left, rtl = true))
        assertNull(AndroidNavigation.swipeDestination(AppSection.OVERVIEW, HorizontalSwipe.Right, rtl = false))
        assertNull(AndroidNavigation.swipeDestination(AppSection.MORE, HorizontalSwipe.Left, rtl = false))
        assertNull(AndroidNavigation.swipeDestination(AppSection.PROFILES, HorizontalSwipe.Right, rtl = false))
    }

    @Test
    fun resourcesExposeNarrowRulesLabelAndReworkedSectionsInBothLocales() {
        val res = findResDir()
        val en = loadStrings(File(res, "values"))
        val ru = loadStrings(File(res, "values-ru"))

        assertEquals("Routing rules", en["nav_rules"])
        assertEquals("Правила маршрутизации", ru["nav_rules"])
        for (key in listOf(
            "nav_overview", "nav_more", "nav_profiles", "nav_servers",
            "settings_tab_subscriptions", "diag_title", "settings_title",
            "sub_add_button", "diag_report_show", "diag_export_toggle", "badge_paused",
            "routes_check_title", "routes_layers_count",
        )) {
            assertTrue("EN missing $key", en[key]?.isNotBlank() == true)
            assertTrue("RU missing $key", ru[key]?.isNotBlank() == true)
        }
        assertEquals(en.keys, ru.keys)
    }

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

    private fun loadStrings(directory: File): Map<String, String> {
        val out = LinkedHashMap<String, String>()
        val factory = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }
        directory.listFiles { file -> file.isFile && file.name.endsWith(".xml") }
            ?.sortedBy { it.name }
            ?.forEach { file ->
                val root = factory.newDocumentBuilder().parse(file).documentElement
                val children = root.childNodes
                for (i in 0 until children.length) {
                    val el = children.item(i) as? Element ?: continue
                    if (el.tagName == "string" && el.getAttribute("translatable") != "false") {
                        out[el.getAttribute("name")] = el.textContent ?: ""
                    }
                }
            }
        return out
    }
}
