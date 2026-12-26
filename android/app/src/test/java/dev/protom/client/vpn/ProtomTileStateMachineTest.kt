package dev.protom.client.vpn

import dev.protom.client.state.SessionState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Test

class ProtomTileStateMachineTest {

    @Test
    fun presentationMapsSessionStatesAndSanitizesProfileName() {
        val connected = QsTileStateMachine.resolvePresentation(
            QsTileSnapshot(
                sessionState = SessionState.RUNNING,
                killSwitchActive = false,
                profileId = "p-1",
                profileName = "Amsterdam",
            )
        )
        assertEquals(QsTileState.ACTIVE, connected.state)
        assertEquals(QsTileSubtitleKind.CONNECTED, connected.subtitleKind)
        assertEquals("Amsterdam", connected.profileName)

        val starting = QsTileStateMachine.resolvePresentation(
            QsTileSnapshot(
                sessionState = SessionState.STARTING,
                profileId = "p-1",
                profileName = "Amsterdam",
            )
        )
        assertEquals(QsTileState.ACTIVE, starting.state)
        assertEquals(QsTileSubtitleKind.CONNECTING, starting.subtitleKind)

        val killSwitch = QsTileStateMachine.resolvePresentation(
            QsTileSnapshot(
                sessionState = SessionState.FAILED,
                killSwitchActive = true,
                profileId = "p-1",
                profileName = "Amsterdam",
            )
        )
        assertEquals(QsTileState.ACTIVE, killSwitch.state)
        assertEquals(QsTileSubtitleKind.KILL_SWITCH, killSwitch.subtitleKind)

        val idleWithProfile = QsTileStateMachine.resolvePresentation(
            QsTileSnapshot(
                sessionState = SessionState.IDLE,
                profileId = "p-1",
                profileName = "Node protom://0123456789abcdef:secret@1.2.3.4:443",
            )
        )
        assertEquals(QsTileState.INACTIVE, idleWithProfile.state)
        assertEquals(QsTileSubtitleKind.DISCONNECTED, idleWithProfile.subtitleKind)
        assertFalse(idleWithProfile.profileName.contains("1.2.3.4"))

        val noProfile = QsTileStateMachine.resolvePresentation(
            QsTileSnapshot(
                sessionState = SessionState.IDLE,
                profileId = "",
                profileName = "",
            )
        )
        assertEquals(QsTileState.UNAVAILABLE, noProfile.state)
        assertEquals(QsTileSubtitleKind.NO_PROFILE, noProfile.subtitleKind)
    }

    @Test
    fun clickActionStopsWhenActiveStartsWithPermissionOrOpensApp() {
        val running = QsTileSnapshot(sessionState = SessionState.RUNNING, profileId = "p-1")
        assertEquals(
            QsTileClickAction.STOP_VPN,
            QsTileStateMachine.resolveClickAction(running, vpnPermissionGranted = false),
        )

        val ksActive = QsTileSnapshot(sessionState = SessionState.FAILED, killSwitchActive = true, profileId = "p-1")
        assertEquals(
            QsTileClickAction.STOP_VPN,
            QsTileStateMachine.resolveClickAction(ksActive, vpnPermissionGranted = true),
        )

        val idleWithProfile = QsTileSnapshot(sessionState = SessionState.IDLE, profileId = "p-1")
        assertEquals(
            QsTileClickAction.START_VPN,
            QsTileStateMachine.resolveClickAction(idleWithProfile, vpnPermissionGranted = true),
        )
        assertEquals(
            QsTileClickAction.OPEN_APP,
            QsTileStateMachine.resolveClickAction(idleWithProfile, vpnPermissionGranted = false),
        )

        val idleNoProfile = QsTileSnapshot(sessionState = SessionState.IDLE, profileId = "")
        assertEquals(
            QsTileClickAction.OPEN_APP,
            QsTileStateMachine.resolveClickAction(idleNoProfile, vpnPermissionGranted = true),
        )
    }
}
