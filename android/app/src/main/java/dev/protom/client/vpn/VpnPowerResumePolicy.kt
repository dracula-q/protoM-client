package dev.protom.client.vpn

/**
 * Screen-on is frequent (notifications, pocket checks). Resetting transport
 * pools on every [android.content.Intent.ACTION_SCREEN_ON] causes extra radio
 * wakeups. Doze exit still always resumes immediately.
 */
object VpnPowerResumePolicy {
    const val MIN_SCREEN_OFF_MS = 30_000L

    fun shouldNotifyPowerResumeOnScreenOn(
        screenOffAtElapsedMs: Long,
        nowElapsedMs: Long,
        deviceIdle: Boolean,
    ): Boolean {
        if (deviceIdle) return true
        if (screenOffAtElapsedMs <= 0L) return false
        return nowElapsedMs - screenOffAtElapsedMs >= MIN_SCREEN_OFF_MS
    }
}
