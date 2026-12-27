package dev.protom.client.vpn

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.VpnService
import androidx.core.content.ContextCompat
import dev.protom.client.state.BootPreferences

/**
 * Starts ProtomVpnService automatically on device boot (or app update) when
 * both `startOnBoot` (autostart) and `autoConnect` are enabled, a profile is
 * selected, and Android VPN consent has already been granted.
 *
 * Uses BOOT_COMPLETED (delivered after the first user unlock) instead of
 * LOCKED_BOOT_COMPLETED because settings live in credential-protected storage.
 * Never requests VPN consent from the background: without prior explicit
 * consent the launch is skipped.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent?) {
        if (!BootAutoConnectDecider.acceptsBootAction(intent?.action)) {
            return
        }

        val startOnBoot = BootPreferences.getStartOnBoot(context)
        val autoConnect = BootPreferences.getAutoConnect(context)
        val selectedProfileId = BootPreferences.getSelectedProfileId(context)
        val vpnGranted = runCatching { VpnService.prepare(context) == null }.getOrDefault(false)

        val profileId = BootAutoConnectDecider.shouldAutoStartOnBoot(
            startOnBoot = startOnBoot,
            autoConnect = autoConnect,
            selectedProfileId = selectedProfileId,
            vpnPermissionGranted = vpnGranted,
        ) ?: return

        val svcIntent = Intent(context, ProtomVpnService::class.java).apply {
            this.action = ProtomVpnService.ACTION_START
            putExtra(ProtomVpnService.EXTRA_PROFILE_ID, profileId)
        }
        runCatching {
            ContextCompat.startForegroundService(context, svcIntent)
        }
    }
}
