package dev.protom.client

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class PendingVpnConsentTest {
    @Test
    fun restoredRequestStartsTheOriginalProfileOnlyOnFirstGrantedResult() {
        val oldActivity = PendingVpnConsent()
        assertTrue(oldActivity.begin("qa-original"))
        assertFalse(oldActivity.begin("qa-other"))

        val recreated = PendingVpnConsent()
        recreated.restore(oldActivity.pendingProfileId)
        assertEquals("qa-original", recreated.pendingProfileId)
        assertEquals(PendingVpnConsent.Decision.Start("qa-original"), recreated.onResult(granted = true))
        assertNull(recreated.pendingProfileId)
        assertNull(recreated.onResult(granted = true))
    }

    @Test
    fun canceledRestoredRequestCannotBeStartedByAnotherResult() {
        val recreated = PendingVpnConsent()
        recreated.restore("qa-original")
        assertEquals(PendingVpnConsent.Decision.Denied, recreated.onResult(granted = false))
        assertNull(recreated.pendingProfileId)
        assertNull(recreated.onResult(granted = true))
        assertTrue(recreated.begin("qa-new"))
    }

    @Test
    fun strayResultAndAbandonedLaunchDoNotStartOrDenyARequest() {
        val pending = PendingVpnConsent()
        pending.restore(" ")
        assertNull(pending.onResult(granted = false))
        assertFalse(pending.begin(""))
        assertTrue(pending.begin("qa-original"))
        pending.clear()
        assertNull(pending.onResult(granted = true))
        assertNull(pending.onResult(granted = false))
    }
}
