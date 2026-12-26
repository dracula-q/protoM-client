package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.Locale

@OptIn(ExperimentalCoroutinesApi::class)
class SettingsSubscriptionsAndUpdaterTest {

    private class RichFakeGateway : ControllerGateway {
        val storedProfiles = mutableListOf(
            ProfileMetaUi(
                id = "prof-1",
                name = "Amsterdam",
                serverCount = 1,
                serverNames = listOf("ams-1"),
                balanceMode = "site",
                hasAuth = false,
                allowExternalListen = false,
            ),
            ProfileMetaUi(
                id = "prof-2",
                name = "Frankfurt",
                serverCount = 1,
                serverNames = listOf("fra-1"),
                balanceMode = "site",
                hasAuth = false,
                allowExternalListen = false,
                subscriptionId = "sub-1",
            ),
        )
        var currentSettings = SettingsUi(
            selectedProfileId = "prof-2",
            startOnBoot = true,
            autoConnect = true,
            killSwitch = true,
            language = "en",
            autoUpdateCheck = false,
        )
        val subs = mutableListOf(
            SubscriptionUi(
                id = "sub-1",
                name = "Provider A",
                url = "https://sub.example.com/feed",
                autoUpdate = true,
                intervalHours = 12,
                uploadBytes = 1_000L,
                downloadBytes = 3_000L,
                totalBytes = 10_000L,
            )
        )
        var snap = SnapshotUi()
        var rejectSplitTunnel = false
        var disengageCalls = 0
        var lastSelectedProfile = ""
        var releaseToReturn = ReleaseInfoUi(
            updateAvailable = true,
            currentVersion = "1.0.0",
            version = "v2.0.0",
            releaseNotes = "Bug fixes",
            assetName = "protom-android-arm64.apk",
            assetUrl = "https://example.com/protom-android-arm64.apk",
            checksumsUrl = "https://example.com/SHA256SUMS",
            rawJson = """{"update_available":true,"version":"v2.0.0"}""",
        )

        override fun listProfiles(): List<ProfileMetaUi> = storedProfiles.toList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = true, profile = storedProfiles.first())
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) { storedProfiles.removeAll { it.id == id } }
        override fun snapshot(): SnapshotUi = snap
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "ams-1", true, 50L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "ams-1", true, 50L, 10.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = currentSettings
        override fun updateSettingsPatch(patchJson: String) {
            val obj = JSONObject(patchJson)
            if (obj.has("language")) currentSettings = currentSettings.copy(language = obj.getString("language"))
            if (obj.has("autostart")) currentSettings = currentSettings.copy(startOnBoot = obj.getBoolean("autostart"))
            if (obj.has("auto_connect")) currentSettings = currentSettings.copy(autoConnect = obj.getBoolean("auto_connect"))
            if (obj.has("auto_update_check")) currentSettings = currentSettings.copy(autoUpdateCheck = obj.getBoolean("auto_update_check"))
            if (obj.has("skipped_version")) currentSettings = currentSettings.copy(skippedVersion = obj.getString("skipped_version"))
        }
        override fun setSelectedProfile(profileId: String) {
            lastSelectedProfile = profileId
            currentSettings = currentSettings.copy(selectedProfileId = profileId)
        }
        override fun setSplitTunnel(splitTunnel: SplitTunnelUi) {
            if (rejectSplitTunnel) throw IllegalArgumentException("invalid CIDR")
            currentSettings = currentSettings.copy(splitTunnel = splitTunnel)
        }
        override fun setKillSwitch(enabled: Boolean) {
            currentSettings = currentSettings.copy(killSwitch = enabled)
            if (!enabled) snap = snap.copy(killSwitchActive = false)
        }
        override fun disengageKillSwitch() {
            disengageCalls++
            snap = snap.copy(killSwitchActive = false)
        }
        override fun listSubscriptions(): List<SubscriptionUi> = subs.toList()
        override fun addSubscription(
            name: String,
            rawUrl: String,
            autoUpdate: Boolean,
            intervalHours: Int,
        ): SubscriptionOpResult {
            val added = SubscriptionUi(
                id = "sub-${subs.size + 1}",
                name = name.ifEmpty { "NewSub" },
                url = rawUrl,
                autoUpdate = autoUpdate,
                intervalHours = intervalHours,
            )
            subs.add(added)
            return SubscriptionOpResult(ok = true, subscription = added, sync = SubscriptionSyncSummary(added = 2, total = 2))
        }
        override fun updateSubscription(id: String): SubscriptionOpResult =
            SubscriptionOpResult(ok = true, sync = SubscriptionSyncSummary(updated = 1, total = 1))
        override fun updateAllSubscriptions(): SubscriptionOpResult =
            SubscriptionOpResult(ok = true, sync = SubscriptionSyncSummary(updated = subs.size, total = subs.size))
        override fun setSubscriptionAutoUpdate(id: String, enabled: Boolean) {
            val idx = subs.indexOfFirst { it.id == id }
            if (idx >= 0) subs[idx] = subs[idx].copy(autoUpdate = enabled)
        }
        override fun removeSubscription(id: String, deleteProfiles: Boolean) {
            subs.removeAll { it.id == id }
            if (deleteProfiles) storedProfiles.removeAll { it.subscriptionId == id }
        }
        override fun checkForUpdate(currentVersion: String): UpdateCheckCallResult =
            UpdateCheckCallResult(ok = true, release = releaseToReturn)
        override fun downloadUpdate(releaseJson: String, destDir: String): UpdateDownloadCallResult =
            UpdateDownloadCallResult(ok = true, path = "$destDir/protom-android-arm64.apk")
    }

    @Test
    fun parsersDecodeSettingsSplitTunnelSubscriptionsUpdatesAndKillSwitch() {
        val settings = MobileJsonParser.parseSettings(
            """{
                "selected_profile_id":"prof-9",
                "autostart":true,
                "auto_connect":true,
                "kill_switch":true,
                "language":"ru",
                "auto_update_check":false,
                "skipped_version":"v1.5.0",
                "split_tunnel":{"mode":"bypass","domains":["local.test"],"cidrs":["10.0.0.0/8"],"apps":["com.bank.app"]}
            }"""
        )
        assertEquals("prof-9", settings.selectedProfileId)
        assertTrue(settings.startOnBoot)
        assertTrue(settings.autoConnect)
        assertTrue(settings.killSwitch)
        assertEquals("ru", settings.language)
        assertFalse(settings.autoUpdateCheck)
        assertEquals("v1.5.0", settings.skippedVersion)
        assertEquals(SplitTunnelMode.EXCLUDE, settings.splitTunnel.mode)
        assertEquals(listOf("local.test"), settings.splitTunnel.domains)
        assertEquals(listOf("10.0.0.0/8"), settings.splitTunnel.cidrs)
        assertEquals(listOf("com.bank.app"), settings.splitTunnel.apps)

        val subs = MobileJsonParser.parseSubscriptions(
            """[{"id":"sub-1","name":"Main","url":"https://a.example/sub","auto_update":true,"interval_hours":6,"upload":250,"download":750,"total":2000,"expire":1900000000}]"""
        )
        assertEquals(1, subs.size)
        assertEquals(1000L, subs[0].usedBytes)
        assertEquals(0.5f, subs[0].usageFraction!!, 0.001f)

        val ev = MobileJsonParser.parseEvent(
            """{"version":1,"session":7,"state":"failed","server":"failed","error":"tun eof","kill_switch_active":true,"notice":"engaged"}"""
        )
        assertNotNull(ev)
        assertTrue(ev!!.killSwitchActive)
        assertEquals("engaged", ev.notice)

        val upd = MobileJsonParser.parseUpdateCheckResult(
            """{"ok":true,"release":{"update_available":true,"current_version":"1.0.0","version":"v2.1.0","asset_name":"protom-android-arm64.apk","asset_size":42000}}"""
        )
        assertTrue(upd.ok)
        assertEquals("v2.1.0", upd.release?.version)
        assertEquals("protom-android-arm64.apk", upd.release?.assetName)
    }

    @Test
    fun refreshAllRestoresSelectedProfileAndTriggersAutoConnectOnce() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = RichFakeGateway()
        val startedProfiles = mutableListOf<String>()
        val syncedSettings = mutableListOf<SettingsUi>()

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStartVpnRequested = { startedProfiles.add(it) },
            onSyncBootPreferences = { syncedSettings.add(it) },
            isVpnPermissionGranted = { true },
        )

        ctrl.refreshAll()
        runCurrent()

        assertEquals("prof-2", ctrl.state.value.activeProfileId)
        assertEquals(listOf("prof-2"), startedProfiles)
        assertFalse(syncedSettings.isEmpty())

        // Subsequent refreshAll must NOT re-trigger auto-connect.
        ctrl.refreshAll()
        runCurrent()
        assertEquals(1, startedProfiles.size)
    }

    @Test
    fun killSwitchLifecycleAndManualDisengageUpdateStateCleanly() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = RichFakeGateway()
        var vpnDisengaged = 0

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onDisengageKillSwitchVpn = { vpnDisengaged++ },
        )

        ctrl.onLifecycleEvent(
            LifecycleEventUi(
                version = 1,
                session = 3,
                state = SessionState.FAILED,
                server = ServerHealth.FAILED,
                error = "tun closed",
                killSwitchActive = true,
            )
        )
        assertTrue(ctrl.state.value.killSwitchActive)
        // Kill switch banner is rendered directly from killSwitchActive (not duplicated in banner).
        assertEquals(null, ctrl.state.value.banner)

        ctrl.disengageKillSwitch()
        runCurrent()

        assertFalse(ctrl.state.value.killSwitchActive)
        assertEquals(1, vpnDisengaged)
        assertEquals(1, gw.disengageCalls)
    }

    @Test
    fun externalDisengageOrFailedEstablishClearsKillSwitchOnRefreshWhileFailed() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = RichFakeGateway()

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
        )

        // 1. Kill Switch engaged during FAILED session, then disengaged externally
        // (e.g. notification action or reportKillSwitchFailure) while state remains FAILED.
        gw.snap = SnapshotUi(
            sessionId = 5,
            state = SessionState.FAILED,
            serverState = ServerHealth.FAILED,
            killSwitchActive = true,
        )
        ctrl.refreshSnapshot()
        runCurrent()
        assertTrue(ctrl.state.value.killSwitchActive)

        gw.snap = SnapshotUi(
            sessionId = 5,
            state = SessionState.FAILED,
            serverState = ServerHealth.FAILED,
            killSwitchActive = false,
            lastError = "failed to establish blocking Kill Switch VPN interface",
        )
        ctrl.refreshSnapshot()
        runCurrent()
        assertFalse(ctrl.state.value.killSwitchActive)
        assertFalse(ctrl.state.value.snapshot.killSwitchActive)

        // 2. Same check for refreshAll().
        gw.snap = SnapshotUi(
            sessionId = 6,
            state = SessionState.FAILED,
            serverState = ServerHealth.FAILED,
            killSwitchActive = true,
        )
        ctrl.refreshAll()
        runCurrent()
        assertTrue(ctrl.state.value.killSwitchActive)

        gw.snap = SnapshotUi(
            sessionId = 6,
            state = SessionState.FAILED,
            serverState = ServerHealth.FAILED,
            killSwitchActive = false,
        )
        ctrl.refreshAll()
        runCurrent()
        assertFalse(ctrl.state.value.killSwitchActive)
        assertFalse(ctrl.state.value.snapshot.killSwitchActive)

        // 3. Service-owned blocking TUN (e.g. VpnStartOutcome.EstablishNull before Go
        // starts a session) must survive refreshAll/refreshSnapshot until service clears it.
        ctrl.onKillSwitchStateChanged(true)
        assertTrue(ctrl.state.value.killSwitchActive)

        ctrl.refreshAll()
        runCurrent()
        assertTrue(ctrl.state.value.killSwitchActive)
        assertTrue(ctrl.state.value.snapshot.killSwitchActive)

        ctrl.refreshSnapshot()
        runCurrent()
        assertTrue(ctrl.state.value.killSwitchActive)

        ctrl.onKillSwitchStateChanged(false)
        ctrl.refreshAll()
        runCurrent()
        assertFalse(ctrl.state.value.killSwitchActive)
        assertFalse(ctrl.state.value.snapshot.killSwitchActive)
    }

    @Test
    fun languageSplitTunnelSubscriptionsAndUpdaterActionsWorkEndToEnd() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = RichFakeGateway()
        var changedLang: String? = null
        var installedApk: String? = null

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onLanguageChanged = { changedLang = it },
            onInstallApk = { installedApk = it },
            updateDownloadDirProvider = { "/tmp/updates" },
        )

        ctrl.refreshAll()
        runCurrent()

        // Language switch
        ctrl.setLanguage("ru")
        runCurrent()
        assertEquals("ru", ctrl.state.value.settings.language)
        assertEquals("ru", changedLang)

        // Split tunnel save + validation error handling
        ctrl.saveSplitTunnel(
            SplitTunnelUi(
                mode = SplitTunnelMode.EXCLUDE,
                domains = listOf(" example.com ", "example.com"),
                cidrs = listOf("10.0.0.0/8"),
                apps = listOf("com.bank.app"),
            )
        )
        runCurrent()
        assertEquals(SplitTunnelMode.EXCLUDE, ctrl.state.value.settings.splitTunnel.mode)
        assertEquals(listOf("example.com"), ctrl.state.value.settings.splitTunnel.domains)

        gw.rejectSplitTunnel = true
        ctrl.saveSplitTunnel(SplitTunnelUi(mode = SplitTunnelMode.INCLUDE, cidrs = listOf("bad")))
        runCurrent()
        assertEquals(SplitTunnelMode.EXCLUDE, ctrl.state.value.settings.splitTunnel.mode)

        // Subscriptions add, toggle auto-update, update all, remove with profiles
        ctrl.addSubscription("Provider B", "https://b.example/sub", autoUpdate = true, intervalHours = 6)
        runCurrent()
        assertEquals(2, ctrl.state.value.subscriptionsState.items.size)

        ctrl.toggleSubscriptionAutoUpdate("sub-1", false)
        runCurrent()
        assertFalse(ctrl.state.value.subscriptionsState.items.first { it.id == "sub-1" }.autoUpdate)

        ctrl.removeSubscription("sub-1", deleteProfiles = true)
        runCurrent()
        assertEquals(1, ctrl.state.value.subscriptionsState.items.size)
        assertTrue(ctrl.state.value.profiles.none { it.subscriptionId == "sub-1" })

        // Updater check, skip pill toggle, download & install trigger
        ctrl.checkForUpdate(silent = false)
        runCurrent()
        assertTrue(ctrl.state.value.showUpdatePill)

        ctrl.skipUpdateVersion("v2.0.0")
        runCurrent()
        assertFalse(ctrl.state.value.showUpdatePill)

        ctrl.downloadUpdate()
        runCurrent()
        assertEquals("/tmp/updates/protom-android-arm64.apk", installedApk)
        assertEquals("/tmp/updates/protom-android-arm64.apk", ctrl.state.value.updateState.downloadedApkPath)
    }

    @Test
    fun subscriptionSyncWorkerOnlySyncsDueAutoUpdateFeeds() {
        val now = 1_750_000_000L
        val recentIso = java.time.Instant.ofEpochSecond(now - 3_600L).toString() // 1h ago
        val staleIso = java.time.Instant.ofEpochSecond(now - 25 * 3_600L).toString() // 25h ago

        val subs = listOf(
            SubscriptionUi(id = "disabled", name = "Off", url = "https://a", autoUpdate = false, intervalHours = 1, lastUpdated = staleIso),
            SubscriptionUi(id = "fresh", name = "Fresh", url = "https://b", autoUpdate = true, intervalHours = 24, lastUpdated = recentIso),
            SubscriptionUi(id = "stale", name = "Stale", url = "https://c", autoUpdate = true, intervalHours = 24, lastUpdated = staleIso),
            SubscriptionUi(id = "never", name = "Never", url = "https://d", autoUpdate = true, intervalHours = 12, lastUpdated = ""),
        )

        assertFalse(SubscriptionSyncWorker.isDue(subs[0], now))
        assertFalse(SubscriptionSyncWorker.isDue(subs[1], now))
        assertTrue(SubscriptionSyncWorker.isDue(subs[2], now))
        assertTrue(SubscriptionSyncWorker.isDue(subs[3], now))

        val synced = mutableListOf<String>()
        val worker = SubscriptionSyncWorker(
            scope = kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.Dispatchers.Unconfined),
            nowEpochSeconds = { now },
            listSubscriptions = { subs },
            syncSubscription = { id ->
                synced.add(id)
                SubscriptionOpResult(ok = true)
            },
        )
        val result = worker.syncDueOnce()
        assertEquals(listOf("stale", "never"), result)
        assertEquals(listOf("stale", "never"), synced)
    }

    @Test
    fun localeHelperResolvesAutoEnAndRuCleanly() {
        val sys = Locale.GERMANY
        assertEquals(sys, LocaleHelper.resolveLocale("auto", sys))
        assertEquals(Locale.ENGLISH, LocaleHelper.resolveLocale("en", sys))
        assertEquals("ru", LocaleHelper.resolveLocale("ru", sys).language)
        assertEquals("auto", BootPreferences.normalizeLanguageCode("invalid"))
    }
}
