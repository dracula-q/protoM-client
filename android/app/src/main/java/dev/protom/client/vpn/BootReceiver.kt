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
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent?) {
        val action = intent?.action ?: return
        if (action != Intent.ACTION_BOOT_COMPLETED &&
            action != Intent.ACTION_LOCKED_BOOT_COMPLETED &&
            action != Intent.ACTION_MY_PACKAGE_REPLACED
        ) {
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
