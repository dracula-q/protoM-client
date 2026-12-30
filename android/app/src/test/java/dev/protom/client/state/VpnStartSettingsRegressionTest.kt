package dev.protom.client.state

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class VpnStartSettingsRegressionTest {
    @Test
    fun nativeStartNeverTreatsUnreadableScopeAsAllApplications() {
        for (raw in listOf("", "not json", "{}", """{"kill_switch":true}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"future"}}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"exclude","apps":"test.example"}}""",
            """{"kill_switch":true,"split_tunnel":{"mode":"exclude","apps":[3]}}""")) {
            assertNull(MobileJsonParser.parseVpnStartSettings(raw).settings)
        }
        assertEquals(true, MobileJsonParser.parseVpnStartSettings("""{"kill_switch":true}""").killSwitch)
        assertNull(MobileJsonParser.parseVpnStartSettings("").killSwitch)
    }

    @Test
    fun nativeStartAcceptsActualBridgeDefaultsAndSelectedPackages() {
        val off = MobileJsonParser.parseVpnStartSettings("""{"kill_switch":false,"split_tunnel":{"mode":"disabled"}}""")
        assertEquals(SplitTunnelMode.DISABLED, off.settings?.splitTunnel?.mode)
        val incl = MobileJsonParser.parseVpnStartSettings(
            """{"kill_switch":true,"split_tunnel":{"mode":"include","apps":["test.example.browser"]}}""",
        )
        assertEquals(SplitTunnelMode.INCLUDE, incl.settings?.splitTunnel?.mode)
        assertEquals(listOf("test.example.browser"), incl.settings?.splitTunnel?.apps)
    }
}
