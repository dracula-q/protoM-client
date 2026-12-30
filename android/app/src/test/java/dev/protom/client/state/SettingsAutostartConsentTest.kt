package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Regression for Android autostart settings and explicit VPN consent:
 * boot prefs stay mirrored, failures roll back, and enabling autostart or
 * auto-connect requests Android's one-time system VPN consent explicitly.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class SettingsAutostartConsentTest {

    private class SettingsFakeGateway : ControllerGateway {
        var storedSettings = SettingsUi(selectedProfileId = "p1", autoUpdateCheck = false)
        var failNextPatch = false
        val patches = mutableListOf<JSONObject>()

        override fun listProfiles(): List<ProfileMetaUi> = listOf(
            ProfileMetaUi(
                id = "p1",
                name = "Home",
                serverCount = 1,
                serverNames = listOf("s1"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = false,
            )
        )
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi()
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "s1", true, 10L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "s1", true, 10L, 1.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"
        override fun getSettings(): SettingsUi = storedSettings

        override fun updateSettingsPatch(patchJson: String) {
            if (failNextPatch) {
                failNextPatch = false
                throw IllegalStateException("disk full")
            }
            val obj = JSONObject(patchJson)
            patches.add(obj)
            if (obj.has("autostart")) storedSettings = storedSettings.copy(startOnBoot = obj.getBoolean("autostart"))
            if (obj.has("auto_connect")) storedSettings = storedSettings.copy(autoConnect = obj.getBoolean("auto_connect"))
        }
    }

    @Test
    fun refreshAllTracksVpnConsentAndAutoConnectsOnlyWhenGranted() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = SettingsFakeGateway().apply {
            storedSettings = storedSettings.copy(autoConnect = true)
        }
        var granted = false
        val started = mutableListOf<String>()
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStartVpnRequested = { started.add(it) },
            isVpnPermissionGranted = { granted },
        )

        ctrl.refreshAll()
        runCurrent()
        assertFalse(ctrl.state.value.vpnPermissionGranted)
        assertTrue(started.isEmpty())

        granted = true
        ctrl.refreshVpnPermission()
        assertTrue(ctrl.state.value.vpnPermissionGranted)

        granted = false
        ctrl.refreshVpnPermission()
        assertFalse(ctrl.state.value.vpnPermissionGranted)

        // A fresh launch with prior consent auto-connects from refreshAll.
        val started2 = mutableListOf<String>()
        val ctrl2 = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStartVpnRequested = { started2.add(it) },
            isVpnPermissionGranted = { true },
        )
        ctrl2.refreshAll()
        runCurrent()
        assertTrue(ctrl2.state.value.vpnPermissionGranted)
        assertEquals(listOf("p1"), started2)
    }

    @Test
    fun failedRefreshDoesNotReplacePersistedBootPreferencesOrMakeTheProfileDisappear() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val fixture = SettingsFakeGateway().apply {
            storedSettings = storedSettings.copy(language = "ru", theme = "light", startOnBoot = true)
        }
        var available = true
        val gateway = object : ControllerGateway by fixture {
            override fun listProfiles(): List<ProfileMetaUi> { check(available); return fixture.listProfiles() }
            override fun getSettings(): SettingsUi { check(available); return fixture.getSettings() }
        }
        val mirrors = mutableListOf<SettingsUi>()
        val ctrl = ClientStateController(gateway, this, dispatcher, onSyncBootPreferences = { mirrors.add(it) })
        ctrl.refreshAll()
        runCurrent()
        val before = mirrors.toList()
        assertTrue(before.isNotEmpty())
        available = false
        ctrl.refreshAll()
        runCurrent()
        assertEquals("p1", ctrl.state.value.activeProfileId)
        assertEquals(fixture.storedSettings, ctrl.state.value.settings)
        assertEquals(before, mirrors)
    }

    @Test
    fun enablingStartOnBootOrAutoConnectRequestsExplicitVpnConsentOnce() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = SettingsFakeGateway()
        var permissionRequests = 0
        var bootSyncCalls = 0
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onRequestVpnPermission = { permissionRequests++ },
            onSyncBootPreferences = { bootSyncCalls++ },
        )

        // Permission not granted: enabling asks the host to show system consent.
        ctrl.setStartOnBoot(true)
        assertEquals(1, permissionRequests)
        assertTrue(ctrl.state.value.settings.startOnBoot)
        assertTrue(bootSyncCalls > 0)
        runCurrent()
        val startPatch = gw.patches.last()
        assertTrue(startPatch.getBoolean("autostart"))

        ctrl.setAutoConnect(true)
        assertEquals(2, permissionRequests)
        runCurrent()
        val autoPatch = gw.patches.last()
        assertTrue(autoPatch.getBoolean("auto_connect"))
        assertTrue(ctrl.state.value.settings.autoConnect)

        // Explicit result updates the permission row; granting suppresses new prompts.
        ctrl.onVpnPermissionResult(true)
        assertTrue(ctrl.state.value.vpnPermissionGranted)
        ctrl.setStartOnBoot(false)
        assertEquals(2, permissionRequests)
        runCurrent()

        // Denial updates state and surfaces a localized toast.
        ctrl.onVpnPermissionResult(false)
        assertFalse(ctrl.state.value.vpnPermissionGranted)
        assertEquals("VPN permission denied", ctrl.state.value.toastMessage)

        // Direct request API is a no-op once granted and forwards otherwise.
        ctrl.onVpnPermissionResult(true)
        ctrl.requestVpnPermission()
        assertEquals(2, permissionRequests)
    }

    @Test
    fun failedAutostartWritesRollBackAndResyncBootPreferences() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = SettingsFakeGateway()
        var bootSyncCalls = 0
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onSyncBootPreferences = { bootSyncCalls++ },
        )

        gw.failNextPatch = true
        ctrl.setStartOnBoot(true)
        assertTrue(ctrl.state.value.settings.startOnBoot)
        runCurrent()
        assertFalse(ctrl.state.value.settings.startOnBoot)
        assertTrue(bootSyncCalls >= 2)
        assertEquals("disk full", ctrl.state.value.toastMessage)

        val syncBefore = bootSyncCalls
        gw.failNextPatch = true
        ctrl.setAutoConnect(true)
        runCurrent()
        assertFalse(ctrl.state.value.settings.autoConnect)
        assertTrue(bootSyncCalls > syncBefore)
    }

    @Test
    fun vpnPermissionDeniedAlsoClearsConsentFlag() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = SettingsFakeGateway()
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            isVpnPermissionGranted = { true },
        )
        ctrl.refreshVpnPermission()
        assertTrue(ctrl.state.value.vpnPermissionGranted)

        ctrl.onVpnPermissionDenied()
        assertFalse(ctrl.state.value.vpnPermissionGranted)
        assertEquals("VPN_DENIED", ctrl.state.value.snapshot.lastErrorCode)
    }
}
