package dev.protom.client.ui

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ConnectionOutboundFilterTest {
    @Test
    fun vpnFilterRequiresAnAssignedNonDirectNonBlockedOutbound() {
        for (outbound in listOf("", "   ", "direct", "DIRECT", "block", " Block ")) {
            assertFalse("not a confirmed VPN outbound: '$outbound'", isConfirmedVpnOutbound(outbound))
        }
        for (outbound in listOf("proxy", "Helsinki", "direct-backup")) {
            assertTrue("confirmed VPN outbound: '$outbound'", isConfirmedVpnOutbound(outbound))
        }
    }
}
