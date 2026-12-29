package dev.protom.client.vpn

/**
 * [mobile.Controller] already starts the Go subscription scheduler (1-minute
 * due check). A second Android worker would list and sync the same feeds.
 */
object VpnBackgroundWorkPolicy {
    const val USE_ANDROID_SUBSCRIPTION_WORKER = false
}
