package dev.protom.client.vpn

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.drawable.Icon
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import androidx.annotation.RequiresApi
import androidx.core.content.ContextCompat
import dev.protom.client.MainActivity
import dev.protom.client.R
import dev.protom.client.state.BootPreferences
import dev.protom.client.state.Formatters
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.SessionState
import java.util.concurrent.atomic.AtomicReference

/**
 * Pure Quick Settings tile visual state, decoupled from Android's Tile class
 * so the state machine is 100% JVM unit-testable.
 */
enum class QsTileState {
    ACTIVE,
    INACTIVE,
    UNAVAILABLE,
}

enum class QsTileSubtitleKind {
    CONNECTED,
    CONNECTING,
    DISCONNECTED,
    KILL_SWITCH,
    NO_PROFILE,
}

enum class QsTileClickAction {
    STOP_VPN,
    START_VPN,
    OPEN_APP,
}

data class QsTileSnapshot(
    val sessionState: SessionState = SessionState.IDLE,
    val killSwitchActive: Boolean = false,
    val profileId: String = "",
    val profileName: String = "",
)

data class QsTilePresentation(
    val state: QsTileState,
    val subtitleKind: QsTileSubtitleKind,
    val profileName: String = "",
)

/**
 * Pure state machine deciding Quick Settings tile state, subtitle, and click
 * behavior without any Android framework dependency.
 */
object QsTileStateMachine {

    fun resolvePresentation(snap: QsTileSnapshot): QsTilePresentation {
        val cleanName = Formatters.sanitizeText(snap.profileName).trim()
        return when {
            snap.killSwitchActive -> QsTilePresentation(
                state = QsTileState.ACTIVE,
                subtitleKind = QsTileSubtitleKind.KILL_SWITCH,
                profileName = cleanName,
            )
            snap.sessionState == SessionState.RUNNING -> QsTilePresentation(
                state = QsTileState.ACTIVE,
                subtitleKind = QsTileSubtitleKind.CONNECTED,
                profileName = cleanName,
            )
            snap.sessionState == SessionState.STARTING || snap.sessionState == SessionState.STOPPING -> QsTilePresentation(
                state = QsTileState.ACTIVE,
                subtitleKind = QsTileSubtitleKind.CONNECTING,
                profileName = cleanName,
            )
            snap.profileId.isNotBlank() -> QsTilePresentation(
                state = QsTileState.INACTIVE,
                subtitleKind = QsTileSubtitleKind.DISCONNECTED,
                profileName = cleanName,
            )
            else -> QsTilePresentation(
                state = QsTileState.UNAVAILABLE,
                subtitleKind = QsTileSubtitleKind.NO_PROFILE,
                profileName = "",
            )
        }
    }

    fun resolveClickAction(
        snap: QsTileSnapshot,
        vpnPermissionGranted: Boolean,
    ): QsTileClickAction {
        val isActive = snap.killSwitchActive ||
            snap.sessionState == SessionState.RUNNING ||
            snap.sessionState == SessionState.STARTING ||
            snap.sessionState == SessionState.STOPPING
        if (isActive) {
            return QsTileClickAction.STOP_VPN
        }
        if (snap.profileId.isNotBlank() && vpnPermissionGranted) {
            return QsTileClickAction.START_VPN
        }
        return QsTileClickAction.OPEN_APP
    }
}

/**
 * Process-wide non-secret runtime state shared between ProtomVpnService and
 * ProtomTileService so tile refreshes never block on service binding.
 */
object VpnTileRuntimeState {
    private val live = AtomicReference<QsTileSnapshot?>(null)

    fun update(snapshot: QsTileSnapshot?) {
        live.set(snapshot)
    }

    fun current(context: Context): QsTileSnapshot {
        val persistedId = BootPreferences.getSelectedProfileId(context)
        val persistedName = BootPreferences.getSelectedProfileName(context)
        val active = live.get()
        if (active == null) {
            return QsTileSnapshot(
                sessionState = SessionState.IDLE,
                killSwitchActive = false,
                profileId = persistedId,
                profileName = persistedName,
            )
        }
        return active.copy(
            profileId = active.profileId.ifBlank { persistedId },
            profileName = active.profileName.ifBlank { persistedName },
        )
    }
}

/**
 * Android Quick Settings tile enabling one-tap VPN connect/disconnect from
 * the notification shade.
 */
@RequiresApi(Build.VERSION_CODES.N)
class ProtomTileService : TileService() {

    override fun onStartListening() {
        super.onStartListening()
        syncTile(VpnTileRuntimeState.current(this))
    }

    override fun onClick() {
        super.onClick()
        val snap = VpnTileRuntimeState.current(this)
        val vpnPermGranted = runCatching { VpnService.prepare(this) == null }.getOrDefault(false)

        when (QsTileStateMachine.resolveClickAction(snap, vpnPermGranted)) {
            QsTileClickAction.STOP_VPN -> {
                val stopIntent = Intent(this, ProtomVpnService::class.java).apply {
                    action = ProtomVpnService.ACTION_STOP
                }
                runCatching { startService(stopIntent) }
                syncTile(
                    snap.copy(
                        sessionState = SessionState.IDLE,
                        killSwitchActive = false,
                    )
                )
            }
            QsTileClickAction.START_VPN -> {
                val startIntent = Intent(this, ProtomVpnService::class.java).apply {
                    action = ProtomVpnService.ACTION_START
                    putExtra(ProtomVpnService.EXTRA_PROFILE_ID, snap.profileId)
                }
                runCatching { ContextCompat.startForegroundService(this, startIntent) }
                syncTile(snap.copy(sessionState = SessionState.STARTING))
            }
            QsTileClickAction.OPEN_APP -> {
                openMainActivityAndCollapse()
            }
        }
    }

    private fun syncTile(snap: QsTileSnapshot) {
        val tile = qsTile ?: return
        val ctx = LocaleHelper.wrapContext(this, BootPreferences.getLanguage(this))
        val pres = QsTileStateMachine.resolvePresentation(snap)

        tile.state = when (pres.state) {
            QsTileState.ACTIVE -> Tile.STATE_ACTIVE
            QsTileState.INACTIVE -> Tile.STATE_INACTIVE
            QsTileState.UNAVAILABLE -> Tile.STATE_UNAVAILABLE
        }
        tile.label = ctx.getString(R.string.qs_tile_label)
        tile.icon = Icon.createWithResource(this, R.drawable.ic_stat_protom)

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val baseSubtitle = when (pres.subtitleKind) {
                QsTileSubtitleKind.CONNECTED -> ctx.getString(R.string.qs_tile_connected)
                QsTileSubtitleKind.CONNECTING -> ctx.getString(R.string.qs_tile_connecting)
                QsTileSubtitleKind.DISCONNECTED -> ctx.getString(R.string.qs_tile_disconnected)
                QsTileSubtitleKind.KILL_SWITCH -> ctx.getString(R.string.qs_tile_kill_switch)
                QsTileSubtitleKind.NO_PROFILE -> ctx.getString(R.string.qs_tile_no_profile)
            }
            tile.subtitle = when {
                pres.subtitleKind == QsTileSubtitleKind.CONNECTED && pres.profileName.isNotEmpty() ->
                    pres.profileName
                pres.subtitleKind == QsTileSubtitleKind.DISCONNECTED && pres.profileName.isNotEmpty() ->
                    pres.profileName
                else -> baseSubtitle
            }
        }
        tile.updateTile()
    }

    private fun openMainActivityAndCollapse() {
        val intent = Intent(this, MainActivity::class.java).apply {
            addFlags(
                Intent.FLAG_ACTIVITY_NEW_TASK or
                    Intent.FLAG_ACTIVITY_SINGLE_TOP or
                    Intent.FLAG_ACTIVITY_CLEAR_TOP
            )
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            val pi = PendingIntent.getActivity(
                this,
                REQUEST_CODE_OPEN_APP,
                intent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            runCatching { startActivityAndCollapse(pi) }
        } else {
            startActivityAndCollapseLegacy(intent)
        }
    }

    @Suppress("DEPRECATION")
    @SuppressLint("StartActivityAndCollapseDeprecated")
    private fun startActivityAndCollapseLegacy(intent: Intent) {
        runCatching { startActivityAndCollapse(intent) }
    }

    companion object {
        private const val REQUEST_CODE_OPEN_APP = 1042

        fun requestRefresh(context: Context) {
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.N) return
            runCatching {
                requestListeningState(
                    context.applicationContext,
                    ComponentName(context.applicationContext, ProtomTileService::class.java),
                )
            }
        }
    }
}
