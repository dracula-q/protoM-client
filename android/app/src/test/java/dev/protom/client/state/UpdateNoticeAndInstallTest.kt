package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class UpdateNoticeAndInstallTest {

    private class FakeGateway : ControllerGateway {
        var currentSettings = SettingsUi(autoUpdateCheck = true)
        var release: ReleaseInfoUi? = null
        var checkResult: UpdateCheckCallResult? = null
        var downloadResult = UpdateDownloadCallResult(ok = true, path = "/tmp/updates/protom-android-arm64.apk")
        var checkCalls = 0
        var lastCheckedVersion = ""
        var downloadCalls = 0
        var lastDownloadJson = ""
        var lastDestDir = ""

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
        override fun getSettings(): SettingsUi = currentSettings

        override fun updateSettingsPatch(patchJson: String) {
            val obj = JSONObject(patchJson)
            if (obj.has("auto_update_check")) {
                currentSettings = currentSettings.copy(autoUpdateCheck = obj.getBoolean("auto_update_check"))
            }
            if (obj.has("skipped_version")) {
                currentSettings = currentSettings.copy(skippedVersion = obj.getString("skipped_version"))
            }
        }

        override fun checkForUpdate(currentVersion: String): UpdateCheckCallResult {
            checkCalls++
            lastCheckedVersion = currentVersion
            return checkResult ?: UpdateCheckCallResult(ok = true, release = release)
        }

        override fun downloadUpdate(releaseJson: String, destDir: String): UpdateDownloadCallResult {
            downloadCalls++
            lastDownloadJson = releaseJson
            lastDestDir = destDir
            if (!downloadResult.ok) return downloadResult
            val path = downloadResult.path.ifEmpty { "$destDir/protom-android-arm64.apk" }
            return downloadResult.copy(path = path)
        }
    }

    private fun sampleRelease(
        version: String = "v2.0.0",
        updateAvailable: Boolean = true,
        assetUrl: String = "https://github.com/dracula-q/protoM-client/releases/download/v2.0.0/protom-android-arm64.apk",
        checksumsUrl: String = "https://github.com/dracula-q/protoM-client/releases/download/v2.0.0/SHA256SUMS",
    ): ReleaseInfoUi = ReleaseInfoUi(
        updateAvailable = updateAvailable,
        currentVersion = "0.1.0",
        version = version,
        releaseNotes = "Should not appear in the notice",
        assetName = "protom-android-arm64.apk",
        assetUrl = assetUrl,
        checksumsUrl = checksumsUrl,
        rawJson = """{"update_available":$updateAvailable,"version":"$version","asset_url":"$assetUrl","checksums_url":"$checksumsUrl"}""",
    )

    private fun newController(
        gw: FakeGateway,
        scope: kotlinx.coroutines.CoroutineScope,
        installed: MutableList<String> = mutableListOf(),
        appVersion: String = "0.1.0",
    ): ClientStateController = ClientStateController(
        gateway = gw,
        scope = scope,
        ioDispatcher = StandardTestDispatcher((scope as kotlinx.coroutines.test.TestScope).testScheduler),
        onInstallApk = { installed.add(it) },
        updateDownloadDirProvider = { "/tmp/updates" },
        appVersion = appVersion,
    )

    @Test
    fun autoCheckShowsNoticeOncePerVersionAndAutoHidesAfterHoldWindow() = runTest {
        val gw = FakeGateway().apply { release = sampleRelease() }
        val installed = mutableListOf<String>()
        val ctrl = newController(gw, this, installed)

        // APK version is BuildConfig.VERSION_NAME passed by MainActivity, not the SDK version.
        assertEquals("0.1.0", ctrl.state.value.updateState.currentVersion)
        assertEquals("v0.1.0", ctrl.state.value.versionLabel)

        ctrl.refreshAll()
        runCurrent()
        assertEquals(1, gw.checkCalls)
        assertEquals("0.1.0", gw.lastCheckedVersion)
        assertEquals("v2.0.0", ctrl.state.value.updateNotice?.version)
        assertNull(ctrl.state.value.toastMessage)
        assertTrue(installed.isEmpty())
        assertEquals(0, gw.downloadCalls)

        assertTrue(UpdateNoticePolicy.HoldMillis in 7_000L..9_000L)
        advanceTimeBy(UpdateNoticePolicy.HoldMillis - 1)
        runCurrent()
        assertNotNull(ctrl.state.value.updateNotice)
        advanceTimeBy(1)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)

        // Same version never repeats later in the same session.
        ctrl.checkForUpdate(silent = true)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)
        assertEquals(2, gw.checkCalls)

        // A newer version can notify once, then also stays quiet.
        gw.release = sampleRelease(version = "v2.1.0")
        ctrl.checkForUpdate(silent = true)
        runCurrent()
        assertEquals("v2.1.0", ctrl.state.value.updateNotice?.version)
        advanceTimeBy(UpdateNoticePolicy.HoldMillis)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)
        ctrl.checkForUpdate(silent = true)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)
    }

    @Test
    fun autoUpdateSettingAndSkippedVersionSuppressNoticeWhileManualCheckStaysUsable() = runTest {
        val gw = FakeGateway().apply {
            currentSettings = SettingsUi(autoUpdateCheck = false)
            release = sampleRelease()
        }
        val ctrl = newController(gw, this)
        ctrl.refreshAll()
        runCurrent()
        assertEquals(0, gw.checkCalls)
        assertNull(ctrl.state.value.updateNotice)

        // Manual check still reports its result, but never creates the automatic notice.
        ctrl.checkForUpdate(silent = false)
        runCurrent()
        assertEquals(1, gw.checkCalls)
        assertTrue(ctrl.state.value.toastMessage?.contains("v2.0.0") == true)
        assertNull(ctrl.state.value.updateNotice)

        ctrl.checkForUpdate(silent = true)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)

        val skippedGw = FakeGateway().apply {
            currentSettings = SettingsUi(autoUpdateCheck = true, skippedVersion = "v2.0.0")
            release = sampleRelease(version = "v2.0.0")
        }
        val skippedCtrl = newController(skippedGw, this)
        skippedCtrl.refreshAll()
        runCurrent()
        assertEquals(1, skippedGw.checkCalls)
        assertNull(skippedCtrl.state.value.updateNotice)
    }

    @Test
    fun silent404AndOfflineCreateNoErrorNotificationButUserClickReportsFailure() = runTest {
        val gw = FakeGateway().apply {
            checkResult = UpdateCheckCallResult(
                ok = false,
                error = "updater: unexpected HTTP status: 404",
            )
        }
        val ctrl = newController(gw, this)
        ctrl.refreshAll()
        runCurrent()
        assertEquals(1, gw.checkCalls)
        assertTrue(ctrl.state.value.updateState.checkedOnce)
        assertNull(ctrl.state.value.updateNotice)
        assertNull(ctrl.state.value.toastMessage)

        // Offline/temporary failure results in the same quiet behavior.
        gw.checkResult = UpdateCheckCallResult(
            ok = false,
            error = "updater: dial tcp: no route to host",
        )
        ctrl.checkForUpdate(silent = true)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)
        assertNull(ctrl.state.value.toastMessage)

        // The manual button remains available and surfaces the failure to the user.
        ctrl.checkForUpdate(silent = false)
        runCurrent()
        assertEquals(3, gw.checkCalls)
        assertNotNull(ctrl.state.value.toastMessage)
        assertTrue(
            ctrl.state.value.toastMessage.orEmpty().contains("no route to host") ||
                ctrl.state.value.toastMessage.orEmpty().contains("Could not check"),
        )
        assertNull(ctrl.state.value.updateNotice)
    }

    @Test
    fun noUpdateAndMissingAssetProduceNoNotice() = runTest {
        val noUpdateGw = FakeGateway().apply {
            release = sampleRelease(updateAvailable = false)
        }
        val noUpdateCtrl = newController(noUpdateGw, this)
        noUpdateCtrl.refreshAll()
        runCurrent()
        assertNull(noUpdateCtrl.state.value.updateNotice)

        val noAssetGw = FakeGateway().apply {
            release = sampleRelease(assetUrl = "", checksumsUrl = "")
        }
        val noAssetCtrl = newController(noAssetGw, this)
        noAssetCtrl.refreshAll()
        runCurrent()
        assertNull(noAssetCtrl.state.value.updateNotice)
    }

    @Test
    fun installButtonIsTheOnlyTriggerAndUsesVerifiedDownloadThenInstall() = runTest {
        val gw = FakeGateway().apply { release = sampleRelease() }
        val installed = mutableListOf<String>()
        val ctrl = newController(gw, this, installed)
        ctrl.refreshAll()
        runCurrent()
        assertEquals("v2.0.0", ctrl.state.value.updateNotice?.version)
        assertEquals(0, gw.downloadCalls)
        assertTrue(installed.isEmpty())

        ctrl.installUpdateFromNotice()
        // Download starts synchronously; notice stays visible with downloading state.
        assertTrue(ctrl.state.value.updateState.downloading)
        assertNotNull(ctrl.state.value.updateNotice)
        runCurrent()
        assertEquals(1, gw.downloadCalls)
        assertEquals("/tmp/updates", gw.lastDestDir)
        assertTrue(gw.lastDownloadJson.contains("v2.0.0"))
        assertEquals(listOf("/tmp/updates/protom-android-arm64.apk"), installed)
        assertNull(ctrl.state.value.updateNotice)
        assertTrue(ctrl.state.value.toastMessage?.contains("Update downloaded") == true)

        // Calling again after the notice is gone is a no-op.
        ctrl.installUpdateFromNotice()
        runCurrent()
        assertEquals(1, gw.downloadCalls)
        assertEquals(1, installed.size)
    }

    @Test
    fun downloadErrorClearsNoticeAndUsesToastNotNoticeError() = runTest {
        val gw = FakeGateway().apply {
            release = sampleRelease()
            downloadResult = UpdateDownloadCallResult(
                ok = false,
                error = "updater: SHA-256 checksum mismatch",
            )
        }
        val installed = mutableListOf<String>()
        val ctrl = newController(gw, this, installed)
        ctrl.refreshAll()
        runCurrent()
        assertNotNull(ctrl.state.value.updateNotice)
        ctrl.installUpdateFromNotice()
        runCurrent()
        assertTrue(installed.isEmpty())
        assertNull(ctrl.state.value.updateNotice)
        assertTrue(ctrl.state.value.toastMessage?.contains("SHA-256") == true)
        assertTrue(ctrl.state.value.updateState.error.contains("SHA-256"))
    }

    @Test
    fun disablingAutoUpdateOrSkippingCancelsNoticeAndPendingTimer() = runTest {
        val gw = FakeGateway().apply { release = sampleRelease() }
        val ctrl = newController(gw, this)
        ctrl.refreshAll()
        runCurrent()
        assertNotNull(ctrl.state.value.updateNotice)
        advanceTimeBy(4_000)
        runCurrent()
        ctrl.setAutoUpdateCheck(false)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)
        advanceTimeBy(10_000)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)

        val gw2 = FakeGateway().apply { release = sampleRelease() }
        val ctrl2 = newController(gw2, this)
        ctrl2.refreshAll()
        runCurrent()
        assertNotNull(ctrl2.state.value.updateNotice)
        advanceTimeBy(4_000)
        runCurrent()
        ctrl2.skipUpdateVersion("v2.0.0")
        runCurrent()
        assertNull(ctrl2.state.value.updateNotice)
        assertEquals("v2.0.0", ctrl2.state.value.settings.skippedVersion)
        advanceTimeBy(10_000)
        runCurrent()
        assertNull(ctrl2.state.value.updateNotice)
        ctrl2.checkForUpdate(silent = true)
        runCurrent()
        assertNull(ctrl2.state.value.updateNotice)
    }

    @Test
    fun newerNoticeResetsOldAutoHideTimer() = runTest {
        val gw = FakeGateway().apply { release = sampleRelease(version = "v2.0.0") }
        val ctrl = newController(gw, this)
        ctrl.refreshAll()
        runCurrent()
        assertEquals("v2.0.0", ctrl.state.value.updateNotice?.version)
        advanceTimeBy(4_000)
        runCurrent()
        gw.release = sampleRelease(version = "v2.2.0")
        ctrl.checkForUpdate(silent = true)
        runCurrent()
        assertEquals("v2.2.0", ctrl.state.value.updateNotice?.version)
        // The old v2.0.0 timer must not hide the new notice early.
        advanceTimeBy(4_000)
        runCurrent()
        assertEquals("v2.2.0", ctrl.state.value.updateNotice?.version)
        advanceTimeBy(UpdateNoticePolicy.HoldMillis - 4_000)
        runCurrent()
        assertNull(ctrl.state.value.updateNotice)
    }

    @Test
    fun policyEligibilityFormattingAndReducedMotion() {
        val rel = sampleRelease(version = "v2.0.0")
        assertEquals("v2.0.0", UpdateNoticePolicy.eligibleVersion(rel, "", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel, "", false, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel, "v2.0.0", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel, "", true, setOf("v2.0.0")))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel.copy(updateAvailable = false), "", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel.copy(version = "  "), "", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel.copy(assetUrl = " "), "", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel.copy(checksumsUrl = " "), "", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel, "2.0.0", true, emptySet()))
        assertNull(UpdateNoticePolicy.eligibleVersion(rel, "", true, setOf("2.0.0")))
        assertTrue(UpdateNoticePolicy.sameVersion(" v2.0.0 ", "2.0.0"))
        assertFalse(UpdateNoticePolicy.sameVersion("", ""))

        assertEquals("v2.0.0", UpdateNoticePolicy.displayVersion("2.0.0"))
        assertEquals("v2.0.0", UpdateNoticePolicy.displayVersion(" v2.0.0 "))
        assertEquals("v2.0.0", UpdateNoticePolicy.displayVersion("V2.0.0"))
        assertFalse(UpdateNoticePolicy.displayVersion("v2.0.0").startsWith("vv"))

        assertTrue(UpdateNoticePolicy.enterMillis(false) > 0)
        assertEquals(0, UpdateNoticePolicy.enterMillis(true))
        assertTrue(UpdateNoticePolicy.exitMillis(false) > 0)
        assertEquals(0, UpdateNoticePolicy.exitMillis(true))
    }

    @Test
    fun apkInstallCoordinatorHandlesRevokedPermissionAndResumesOnceOnReturn() {
        val coordinator = ApkInstallCoordinator()
        assertEquals(
            ApkInstallAction.MissingApk("/tmp/missing.apk"),
            coordinator.onInstallRequested("/tmp/missing.apk", fileExists = false, canInstall = true),
        )
        assertNull(coordinator.pendingPath)

        // Permission revoked after download: open settings once and remember the APK.
        assertEquals(
            ApkInstallAction.RequestPermission("/tmp/update.apk"),
            coordinator.onInstallRequested("/tmp/update.apk", fileExists = true, canInstall = false),
        )
        assertEquals("/tmp/update.apk", coordinator.pendingPath)

        // Returning while still denied must not reopen settings or loop.
        assertEquals(ApkInstallAction.None, coordinator.onResume(canInstall = false) { true })
        assertEquals("/tmp/update.apk", coordinator.pendingPath)

        // Returning after granting permission installs exactly once.
        assertEquals(ApkInstallAction.Install("/tmp/update.apk"), coordinator.onResume(canInstall = true) { true })
        assertNull(coordinator.pendingPath)
        assertEquals(ApkInstallAction.None, coordinator.onResume(canInstall = true) { true })

        // Pending request survives activity recreation and missing files clear it cleanly.
        val restored = ApkInstallCoordinator()
        restored.restorePending("/tmp/update-2.apk")
        assertEquals(
            ApkInstallAction.MissingApk("/tmp/update-2.apk"),
            restored.onResume(canInstall = true) { false },
        )
        assertEquals(ApkInstallAction.None, restored.onResume(canInstall = true) { true })

        val fresh = ApkInstallCoordinator()
        assertEquals(
            ApkInstallAction.Install("/tmp/update-3.apk"),
            fresh.onInstallRequested("/tmp/update-3.apk", fileExists = true, canInstall = true),
        )
    }
}
