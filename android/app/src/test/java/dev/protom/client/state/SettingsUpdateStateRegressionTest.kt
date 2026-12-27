package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Regression for the Settings > Updates result state: an in-flight manual
 * check must never keep showing a stale "up to date" (or a stale error)
 * before the new result arrives. Private-repo 404/offline results stay an
 * explicit error instead of a fake up-to-date state.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class SettingsUpdateStateRegressionTest {

    private class UpdateFakeGateway : ControllerGateway {
        var storedSettings = SettingsUi(autoUpdateCheck = false)
        var checkResult = UpdateCheckCallResult(
            ok = true,
            release = ReleaseInfoUi(updateAvailable = false, currentVersion = "1.0.0", version = "1.0.0"),
        )
        var checkCalls = 0

        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = false)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi()
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "", false, 0L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "", false, 0L, 0.0, "")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"
        override fun getSettings(): SettingsUi = storedSettings
        override fun checkForUpdate(currentVersion: String): UpdateCheckCallResult {
            checkCalls++
            return checkResult
        }
    }

    @Test
    fun updatePhaseNeverShowsUpToDateWhileManualCheckIsInFlight() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = UpdateFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        assertEquals(UpdatePhase.IDLE, ctrl.state.value.updateState.phase)

        ctrl.checkForUpdate(silent = false)
        assertTrue(ctrl.state.value.updateState.checking)
        assertEquals(UpdatePhase.CHECKING, ctrl.state.value.updateState.phase)
        assertNotEquals(UpdatePhase.UP_TO_DATE, ctrl.state.value.updateState.phase)
        runCurrent()

        assertFalse(ctrl.state.value.updateState.checking)
        assertTrue(ctrl.state.value.updateState.checkedOnce)
        assertEquals(UpdatePhase.UP_TO_DATE, ctrl.state.value.updateState.phase)

        // Regression: a second manual check resets checking synchronously and
        // must not keep the previous "up to date" result on screen.
        ctrl.checkForUpdate(silent = false)
        assertTrue(ctrl.state.value.updateState.checking)
        assertEquals(UpdatePhase.CHECKING, ctrl.state.value.updateState.phase)
        assertNotEquals(UpdatePhase.UP_TO_DATE, ctrl.state.value.updateState.phase)
        runCurrent()
        assertEquals(UpdatePhase.UP_TO_DATE, ctrl.state.value.updateState.phase)
        assertEquals(2, gw.checkCalls)
    }

    @Test
    fun privateRepo404AndOfflineStayFailedAndRecheckEntersChecking() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = UpdateFakeGateway()
        gw.checkResult = UpdateCheckCallResult(ok = false, error = "updater: unexpected HTTP status: 404")
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.checkForUpdate(silent = false)
        assertEquals(UpdatePhase.CHECKING, ctrl.state.value.updateState.phase)
        runCurrent()

        assertEquals(UpdatePhase.FAILED, ctrl.state.value.updateState.phase)
        assertEquals("updater: unexpected HTTP status: 404", ctrl.state.value.updateState.error)
        assertNotEquals(UpdatePhase.UP_TO_DATE, ctrl.state.value.updateState.phase)

        // Starting the next manual check clears the old error but shows CHECKING,
        // not UP_TO_DATE, until the new result is applied.
        ctrl.checkForUpdate(silent = false)
        assertTrue(ctrl.state.value.updateState.checking)
        assertEquals("", ctrl.state.value.updateState.error)
        assertEquals(UpdatePhase.CHECKING, ctrl.state.value.updateState.phase)
        runCurrent()
        assertEquals(UpdatePhase.FAILED, ctrl.state.value.updateState.phase)

        // A successful newer release switches to UPDATE_AVAILABLE and hides
        // neither the release nor the error while in flight.
        gw.checkResult = UpdateCheckCallResult(
            ok = true,
            release = ReleaseInfoUi(
                updateAvailable = true,
                currentVersion = "1.0.0",
                version = "v2.0.0",
                assetName = "protom-android-arm64.apk",
                assetUrl = "https://example.com/protom-android-arm64.apk",
                checksumsUrl = "https://example.com/SHA256SUMS",
                rawJson = """{"update_available":true,"version":"v2.0.0"}""",
            ),
        )
        ctrl.checkForUpdate(silent = false)
        assertEquals(UpdatePhase.CHECKING, ctrl.state.value.updateState.phase)
        runCurrent()
        assertEquals(UpdatePhase.UPDATE_AVAILABLE, ctrl.state.value.updateState.phase)
    }

    @Test
    fun pureUpdatePhaseDefinitionsCoverAllDisplayStates() {
        assertEquals(UpdatePhase.IDLE, UpdateUiState().phase)
        assertEquals(UpdatePhase.CHECKING, UpdateUiState(checking = true, checkedOnce = true).phase)
        assertEquals(
            UpdatePhase.UP_TO_DATE,
            UpdateUiState(
                checkedOnce = true,
                release = ReleaseInfoUi(updateAvailable = false, version = "v1.0.0"),
            ).phase,
        )
        assertEquals(
            UpdatePhase.FAILED,
            UpdateUiState(checkedOnce = true, error = "offline").phase,
        )
        assertEquals(
            UpdatePhase.UPDATE_AVAILABLE,
            UpdateUiState(
                checkedOnce = true,
                release = ReleaseInfoUi(updateAvailable = true, version = "v2.0.0"),
            ).phase,
        )
    }
}
