package dev.protom.client.vpn

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

/**
 * Static regressions for Android boot autostart wiring. The receiver is not
 * direct-boot aware (prefs and Keystore secrets live in credential-protected
 * storage), so it must only subscribe to post-unlock BOOT_COMPLETED and
 * MY_PACKAGE_REPLACED, and autostart must never bypass the system VPN consent.
 */
class BootAutostartRegressionTest {

    private val androidNs = "http://schemas.android.com/apk/res/android"

    private fun findManifest(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").absoluteFile
        while (dir != null) {
            val candidates = listOf(
                File(dir, "src/main/AndroidManifest.xml"),
                File(dir, "android/app/src/main/AndroidManifest.xml"),
                File(dir, "clients/android/app/src/main/AndroidManifest.xml"),
            )
            candidates.firstOrNull { it.isFile }?.let { return it }
            dir = dir.parentFile
        }
        error("AndroidManifest.xml not found from user.dir=${System.getProperty("user.dir")}")
    }

    private fun parseElements(tag: String): List<Element> {
        val factory = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }
        val doc = factory.newDocumentBuilder().parse(findManifest())
        val nodes = doc.getElementsByTagName(tag)
        return (0 until nodes.length).mapNotNull { nodes.item(it) as? Element }
    }

    private fun androidAttr(el: Element, name: String): String? =
        if (el.hasAttributeNS(androidNs, name)) el.getAttributeNS(androidNs, name) else null

    @Test
    fun bootReceiverAcceptsOnlyPostUnlockActions() {
        assertTrue(BootAutoConnectDecider.acceptsBootAction("android.intent.action.BOOT_COMPLETED"))
        assertTrue(BootAutoConnectDecider.acceptsBootAction("android.intent.action.MY_PACKAGE_REPLACED"))
        assertFalse(BootAutoConnectDecider.acceptsBootAction("android.intent.action.LOCKED_BOOT_COMPLETED"))
        assertFalse(BootAutoConnectDecider.acceptsBootAction(null))
        assertFalse(BootAutoConnectDecider.acceptsBootAction(""))

        // Explicit consent remains mandatory; no profile/permission means no start.
        assertEquals(
            null,
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = true,
                autoConnect = true,
                selectedProfileId = "p1",
                vpnPermissionGranted = false,
            ),
        )
        assertEquals(
            "p1",
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = true,
                autoConnect = true,
                selectedProfileId = " p1 ",
                vpnPermissionGranted = true,
            ),
        )
    }

    @Test
    fun manifestWiresBootReceiverAndForegroundVpnServiceCorrectly() {
        val permissions = parseElements("uses-permission")
            .mapNotNull { androidAttr(it, "name") }
            .toSet()
        assertTrue("android.permission.RECEIVE_BOOT_COMPLETED" in permissions)
        assertTrue("android.permission.FOREGROUND_SERVICE" in permissions)
        assertTrue("android.permission.FOREGROUND_SERVICE_SPECIAL_USE" in permissions)
        assertTrue("android.permission.POST_NOTIFICATIONS" in permissions)
        assertTrue("android.permission.INTERNET" in permissions)
        assertTrue("android.permission.ACCESS_NETWORK_STATE" in permissions)

        val receiver = parseElements("receiver")
            .firstOrNull { androidAttr(it, "name") == ".vpn.BootReceiver" }
        assertNotNull("BootReceiver missing", receiver)
        receiver!!
        assertEquals("true", androidAttr(receiver, "exported"))
        assertEquals("true", androidAttr(receiver, "enabled"))
        assertFalse(androidAttr(receiver, "directBootAware") == "true")
        val actions = (0 until receiver.childNodes.length)
            .map { receiver.childNodes.item(it) }
            .filterIsInstance<Element>()
            .filter { it.tagName == "intent-filter" }
            .flatMap { filter ->
                (0 until filter.childNodes.length)
                    .map { filter.childNodes.item(it) }
                    .filterIsInstance<Element>()
                    .filter { it.tagName == "action" }
                    .mapNotNull { androidAttr(it, "name") }
            }
        assertEquals(
            listOf(
                "android.intent.action.BOOT_COMPLETED",
                "android.intent.action.MY_PACKAGE_REPLACED",
            ),
            actions,
        )
        assertFalse("android.intent.action.LOCKED_BOOT_COMPLETED" in actions)

        val service = parseElements("service")
            .firstOrNull { androidAttr(it, "name") == ".vpn.ProtomVpnService" }
        assertNotNull("ProtomVpnService missing", service)
        service!!
        assertEquals("true", androidAttr(service, "exported"))
        assertEquals("specialUse", androidAttr(service, "foregroundServiceType"))
        assertEquals("android.permission.BIND_VPN_SERVICE", androidAttr(service, "permission"))
        val serviceActions = (0 until service.childNodes.length)
            .map { service.childNodes.item(it) }
            .filterIsInstance<Element>()
            .filter { it.tagName == "intent-filter" }
            .flatMap { filter ->
                (0 until filter.childNodes.length)
                    .map { filter.childNodes.item(it) }
                    .filterIsInstance<Element>()
                    .filter { it.tagName == "action" }
                    .mapNotNull { androidAttr(it, "name") }
            }
        assertTrue("android.net.VpnService" in serviceActions)
    }
}
