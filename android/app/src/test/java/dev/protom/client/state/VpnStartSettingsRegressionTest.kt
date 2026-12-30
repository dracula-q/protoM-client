package dev.protom.client.state

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class VpnStartSettingsRegressionTest {
    @Test
    fun nativeStartNeverTreatsUnreadableScopeAsAllApplications() {
        for (raw in listOf("", "not json", "{}", """{"kill_switch":true}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"future"}}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"exclude"}}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"exclude","domain_mode":"future"}}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"exclude","domain_mode":"disabled","apps":"test.example"}}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"exclude","domain_mode":"disabled","apps":[3]}}""")) {
            assertNull(MobileJsonParser.parseVpnStartSettings(raw).settings)
        }
        assertEquals(true, MobileJsonParser.parseVpnStartSettings("""{"kill_switch":true}""").killSwitch)
        assertNull(MobileJsonParser.parseVpnStartSettings("").killSwitch)
    }

    @Test
    fun nativeStartAcceptsActualBridgeDefaultsAndSelectedPackages() {
        val off = MobileJsonParser.parseVpnStartSettings("""{"kill_switch":false,"split_tunnel":{"mode":"disabled","domain_mode":"disabled"}}""")
        assertEquals(SplitTunnelMode.DISABLED, off.settings?.splitTunnel?.mode)
        val incl = MobileJsonParser.parseVpnStartSettings(
            """{"kill_switch":true,"split_tunnel":{"mode":"include","domain_mode":"exclude","apps":["test.example.browser"]}}""",
        )
        assertEquals(SplitTunnelMode.INCLUDE, incl.settings?.splitTunnel?.mode)
        assertEquals(SplitTunnelMode.EXCLUDE, incl.settings?.splitTunnel?.domainMode)
        assertEquals(listOf("test.example.browser"), incl.settings?.splitTunnel?.apps)
    }

    @Test
    fun everyCombinationOfAppAndDestinationModesRoundTripsWithoutChangingLists() {
        for (app in SplitTunnelMode.entries) for (domain in SplitTunnelMode.entries) {
            val split = SplitTunnelUi(app, listOf("test.invalid"), listOf("192.0.2.0/24"), listOf("test.browser"), domain)
            val raw = MobileJsonParser.serializeSplitTunnel(split)
            val parsed = MobileJsonParser.parseVpnStartSettings("""{"kill_switch":false,"split_tunnel":$raw}""")
            assertEquals(split, parsed.settings?.splitTunnel)
        }
    }
}
