package dev.protom.client.vpn

/**
 * Foreground VPN notification updates. The connected notification stays
 * ongoing; only the traffic text cadence changes with screen state.
 */
object VpnNotificationPolicy {
    const val INTERACTIVE_INTERVAL_MS = 1_000L
    const val SCREEN_OFF_INTERVAL_MS = 15_000L

    fun intervalMs(screenInteractive: Boolean): Long =
        if (screenInteractive) INTERACTIVE_INTERVAL_MS else SCREEN_OFF_INTERVAL_MS

    /** Traffic text is invisible while the display is off; skip JNI and notify. */
    fun shouldRefreshTraffic(screenInteractive: Boolean): Boolean = screenInteractive

    fun shouldPublish(title: String, text: String, lastTitle: String, lastText: String): Boolean =
        title != lastTitle || text != lastText
}
