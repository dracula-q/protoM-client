package dev.protom.client.vpn

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidBatteryVpnPolicyTest {

    @Test
    fun notificationTickerSlowsDownWhenScreenIsOffAndSkipsUnchangedText() {
        assertEquals(1_000L, VpnNotificationPolicy.intervalMs(screenInteractive = true))
        assertEquals(15_000L, VpnNotificationPolicy.intervalMs(screenInteractive = false))
        assertTrue(VpnNotificationPolicy.shouldRefreshTraffic(screenInteractive = true))
        assertFalse(VpnNotificationPolicy.shouldRefreshTraffic(screenInteractive = false))
        assertTrue(VpnNotificationPolicy.shouldPublish("Connected", "↑ 1 KB ↓ 2 KB", "", ""))
        assertFalse(
            VpnNotificationPolicy.shouldPublish(
                "Connected",
                "↑ 1 KB ↓ 2 KB",
                "Connected",
                "↑ 1 KB ↓ 2 KB",
            ),
        )
        assertTrue(
            VpnNotificationPolicy.shouldPublish(
                "Connected",
                "↑ 2 KB ↓ 2 KB",
                "Connected",
                "↑ 1 KB ↓ 2 KB",
            ),
        )
    }

    @Test
    fun screenOnResetsTransportOnlyAfterIdleOrLongScreenOff() {
        assertFalse(
            VpnPowerResumePolicy.shouldNotifyPowerResumeOnScreenOn(
                screenOffAtElapsedMs = 1_000L,
                nowElapsedMs = 10_000L,
                deviceIdle = false,
            ),
        )
        assertTrue(
            VpnPowerResumePolicy.shouldNotifyPowerResumeOnScreenOn(
                screenOffAtElapsedMs = 1_000L,
                nowElapsedMs = 31_000L,
                deviceIdle = false,
            ),
        )
        assertTrue(
            VpnPowerResumePolicy.shouldNotifyPowerResumeOnScreenOn(
                screenOffAtElapsedMs = 0L,
                nowElapsedMs = 5_000L,
                deviceIdle = true,
            ),
        )
        assertFalse(
            VpnPowerResumePolicy.shouldNotifyPowerResumeOnScreenOn(
                screenOffAtElapsedMs = 0L,
                nowElapsedMs = 5_000L,
                deviceIdle = false,
            ),
        )
    }

    @Test
    fun androidSubscriptionWorkerStaysOffBecauseGoSchedulerOwnsPeriodicSync() {
        assertFalse(VpnBackgroundWorkPolicy.USE_ANDROID_SUBSCRIPTION_WORKER)
    }

    @Test
    fun scenarioCallBudgetIsLowerThanLegacyOneHertzBackgroundWork() {
        val screenOffMinuteLegacyNotify = 60
        val screenOffMinuteNewNotifyMax = if (VpnNotificationPolicy.shouldRefreshTraffic(false)) {
            60_000L / VpnNotificationPolicy.SCREEN_OFF_INTERVAL_MS
        } else {
            0L
        }
        assertEquals(0L, screenOffMinuteNewNotifyMax)
        assertTrue(screenOffMinuteNewNotifyMax < screenOffMinuteLegacyNotify)
        assertEquals(4L, 60_000L / VpnNotificationPolicy.SCREEN_OFF_INTERVAL_MS)

        val homeMinuteLegacyHistoryPoints = 60 * 3600
        val homeMinuteNewHistoryPoints = 60 * ChartPeriodSeconds.ONE_MIN
        assertEquals(216_000, homeMinuteLegacyHistoryPoints)
        assertEquals(3_600, homeMinuteNewHistoryPoints)
        assertTrue(homeMinuteNewHistoryPoints < homeMinuteLegacyHistoryPoints)
    }

    private object ChartPeriodSeconds {
        const val ONE_MIN = 60
    }
}
