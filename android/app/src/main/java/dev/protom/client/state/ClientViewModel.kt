package dev.protom.client.state

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.util.Arrays
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

/**
 * Localizable toast copy provider so Android uses R.string.* with a
 * locale-wrapped Context while JVM unit tests work with zero Android dependencies.
 */
interface ToastStrings {
    fun alreadyStarting(): String = "Already starting"
    fun imported(name: String): String = "Imported \"$name\""
    fun importedClipboardCleared(name: String): String = "Imported \"$name\" · clipboard cleared"
    fun renameFailed(): String = "Rename failed"
    fun disconnectToDelete(): String = "Disconnect to delete"
    fun profileDeleted(): String = "Profile deleted"
    fun deleteFailed(): String = "Delete failed"
    fun storageActive(): String = "Secure storage active"
    fun storageStillUnavailable(): String = "Secure storage still unavailable"
    fun subscriptionAdded(): String = "Subscription added"
    fun subscriptionUpdated(): String = "Subscription updated"
    fun subscriptionRemoved(): String = "Subscription deleted"
    fun subscriptionUpdateFailed(): String = "Subscription update failed"
    fun killSwitchDisengaged(): String = "Kill Switch disengaged · traffic unblocked"
    fun settingsSaved(): String = "Settings saved"
    fun splitTunnelSaved(): String = "Split tunneling saved"
    fun upToDate(): String = "You have the latest version"
    fun updateDownloaded(): String = "Update downloaded and verified"
    fun updateCheckFailed(reason: String): String = "Could not check for updates · $reason"
    fun updateDownloadFailed(reason: String): String = "Download failed · $reason"
    fun vpnPermissionDenied(): String = "VPN permission denied"
    fun logsCopied(): String = "Logs copied"
    fun logsCleared(): String = "Logs cleared"
    fun logsClearFailed(): String = "Could not clear logs"
    fun bundleExportSaved(): String = "Diagnostic report saved"
    fun bundleExportFailed(): String = "Could not export diagnostic bundle"
    fun profileSaved(): String = "Profile saved"
    fun serverDeleted(): String = "Server deleted"
    fun ruleSetSaved(): String = "Rule set saved"
    fun routesSaved(): String = "Routes saved"
    fun copied(): String = "Copied"

    fun routeConflictError(): String = "Profile was modified elsewhere; reloaded latest version"
    fun themeSaveFailed(): String = "Could not save theme"
    fun ruleSetUpdated(): String = "Rule set updated"
    fun ruleSetTooLarge(): String = "Rule set is too large · existing rules kept"
    fun routingPresetApplied(): String = "Routing preset applied"
    fun ruleSetMirrorSaved(): String = "Rule set mirror updated"
    fun routingReloadedLive(): String = "Routing policy active for new connections"
    fun routingPendingApply(): String = "Saved · pending apply"
    fun ruleSetDuplicated(): String = "Rule set copied for editing"
    fun mtuSaved(): String = "MTU saved"
    fun mtuInvalid(): String = "MTU must be from 576 to 65535"
    fun mtuSaveFailed(): String = "Could not save MTU"

    companion object {
        val Default: ToastStrings = object : ToastStrings {}
    }
}

private const val DIAGNOSE_TOTAL_STAGES = 10
private const val DIAGNOSE_MAX_STAGES = 60

/**
 * Unidirectional UI state store for protoM Android.
 *
 * Security invariants:
 *  - Raw imported links/JSON bytes are held ONLY inside private `importBuffer`,
 *    NEVER placed into ClientUiState or any Compose Text widget state stored here,
 *    and zeroed immediately on import completion, Clear, or leaving Import.
 *  - Stale lifecycle events from older session IDs are dropped.
 *  - Clipboard is cleared via `onClearClipboard` after a clipboard import.
 */
class ClientStateController(
    private val gateway: ControllerGateway,
    private val scope: CoroutineScope,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
    private val onStartVpnRequested: (profileId: String) -> Unit = {},
    private val onStopVpnRequested: () -> Unit = {},
    private val onReconnectVpnRequested: (profileId: String) -> Unit = { pid ->
        onStopVpnRequested()
        onStartVpnRequested(pid)
    },
    private val onAutoReconnectVpnRequested: ((profileId: String) -> Boolean)? = null,
    private val onClearClipboard: () -> Unit = {},
    private val onLanguageChanged: (language: String) -> Unit = {},
    private val onLoadInstalledApps: suspend () -> List<InstalledAppInfo> = { emptyList() },
    private val onDisengageKillSwitchVpn: () -> Unit = {},
    private val onOpenSystemVpnSettings: () -> Unit = {},
    private val onRequestVpnPermission: () -> Unit = {},
    private val onInstallApk: (apkPath: String) -> Unit = {},
    private val updateDownloadDirProvider: () -> String = { "" },
    private val onSyncBootPreferences: (SettingsUi) -> Unit = {},
    private val isVpnPermissionGranted: () -> Boolean = { false },
    private val onCopyLogsText: (String) -> Unit = {},
    private val onShareDiagnosticBundle: (String) -> Unit = {},
    private val onRequestSaveDiagnosticBundle: ((suggestedFileName: String) -> Unit)? = null,
    private val toastStrings: ToastStrings = ToastStrings.Default,
    abiLabel: String = "arm64-v8a",
    appVersion: String = "",
) {
    private val initialVersion = appVersion.trim()
        .ifEmpty { gateway.version().trim() }
        .ifEmpty { "1.0.0" }
    private val initialVersionLabel =
        if (initialVersion.startsWith("v", ignoreCase = true)) initialVersion else "v$initialVersion"

    private val _state = MutableStateFlow(
        ClientUiState(
            versionLabel = initialVersionLabel,
            abiLabel = abiLabel,
            updateState = UpdateUiState(currentVersion = initialVersion),
        )
    )
    val state: StateFlow<ClientUiState> = _state.asStateFlow()

    // Private write-only secret buffer; NEVER exposed in ClientUiState.
    private var importBuffer: ByteArray? = null
    private var snapshotRefreshJob: Job? = null
    private var manualCommandReadback: Job? = null
    private val snapshotRefreshAgain = AtomicBoolean(false)
    private val snapshotRefreshLock = Any()
    private var importGeneration: Long = 0L
    private var importSessionId: Long = 0L
    private var importPreviewJob: Job? = null
    private var pendingExportBundleJson: String? = null
    // UI controller methods and publication run on the UI scope. Assign a ticket
    // before each asynchronous snapshot read; a later event or accepted read wins.
    private var sessionSource: Any? = null
    private var nextObservation = 0L
    private var publishedObservation = 0L
    private var lastObservedSessionId: Long = 0L

    internal fun onSessionSourceAttached(source: Any) {
        if (sessionSource === source) return
        sessionSource = source
        publishedObservation = ++nextObservation
        lastObservedSessionId = 0L
        serviceKillSwitchActive = false
    }
    private val persistAckSeq = AtomicLong(0L)

    // Claim a single-flight UI write atomically, before launching the coroutine.
    private fun claimUiOperation(
        pending: (ClientUiState) -> Boolean,
        begin: (ClientUiState) -> ClientUiState,
    ): Boolean {
        while (true) {
            val current = _state.value
            if (pending(current)) return false
            if (_state.compareAndSet(current, begin(current))) return true
        }
    }

    private fun emitPersistAck(channel: String, ok: Boolean, routingReadBack: ProfileDetailUi? = null) {
        val seq = persistAckSeq.incrementAndGet()
        val ack = PersistAck(
            seq = seq,
            channel = channel,
            ok = ok,
            routingReadBackRevision = routingReadBack?.revision,
        )
        _state.update { cur ->
            val selectedId = if (cur.activeSection == AppSection.RULES) {
                cur.editingRoutesProfile?.id
            } else {
                cur.editingProfileDetail?.id
            }
            val updated = if (routingReadBack != null && routingReadBack.id == selectedId) {
                cur.withFreshProfileDetail(routingReadBack)
            } else {
                cur
            }
            updated.copy(persistAck = ack, persistAcks = updated.persistAcks + (channel to ack))
        }
    }

    private fun ClientUiState.withFreshProfileDetail(detail: ProfileDetailUi): ClientUiState {
        val current = editingProfileDetail
        return if (current?.id == detail.id && current.revision > detail.revision) this
        else copy(editingProfileDetail = detail)
    }

    private var toastJob: Job? = null
    private var diagnoseJob: Job? = null
    private val diagnoseGeneration = AtomicLong(0L)
    private val profileDetailGeneration = AtomicLong(0L)
    private val profileEditorReadGeneration = AtomicLong(0L)
    private val ruleSetRefreshGeneration = AtomicLong(0L)
    private val fullRefreshGeneration = AtomicLong(0L)
    private val logsClearGeneration = AtomicLong(0L)
    private val routingPreviewGeneration = AtomicLong(0L)
    private val routeEvalGeneration = AtomicLong(0L)
    private var updateNoticeJob: Job? = null
    private val notifiedUpdateVersions = mutableSetOf<String>()
    private var autoConnectAttempted: Boolean = false
    private var autoUpdateChecked: Boolean = false
    private val autoApplyLock = Any()
    private var autoReconnectInFlightProfileId: String? = null
    private var autoReconnectPendingProfileId: String? = null
    private var autoReconnectPendingRouting: Boolean = false
    private var autoReconnectPendingTunnel: Boolean = false
    private val ruleSetOpsLock = Any()
    private var ruleSetUpdateSeq: Long = 0L
    private val ruleSetUpdateTokens = HashMap<String, Long>()
    private var ruleSetPreviewSeq: Long = 0L
    private val ruleSetPreviewTokens = HashMap<String, Long>()
    private var ruleSetPreviewDisplaySeq: Long = 0L

    @Volatile
    private var serviceKillSwitchActive: Boolean = false

    fun seedInitialTheme(theme: String) {
        val normalized = BootPreferences.normalizeTheme(theme)
        _state.update { cur ->
            if (cur.settings.theme == normalized) cur
            else cur.copy(settings = cur.settings.copy(theme = normalized))
        }
    }

    fun setTheme(theme: String) {
        val normalized = BootPreferences.normalizeTheme(theme)
        val previous = _state.value.settings.theme
        if (normalized == previous) return
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(theme = normalized))
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("theme", normalized).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
            if (res.isSuccess) {
                onSyncBootPreferences(_state.value.settings)
            } else {
                _state.update { cur ->
                    if (cur.settings.theme == normalized) {
                        cur.copy(settings = cur.settings.copy(theme = previous))
                    } else {
                        cur
                    }
                }
                onSyncBootPreferences(_state.value.settings)
                showToast(
                    Formatters.sanitizeText(res.exceptionOrNull()?.message)
                        .ifEmpty { toastStrings.themeSaveFailed() }
                )
            }
        }
    }

    fun refreshAll() {
        val generation = fullRefreshGeneration.incrementAndGet()
        val ruleSetGen = ruleSetRefreshGeneration.incrementAndGet()
        scope.launch {
            val profilesRead = withContext(ioDispatcher) { runCatching { gateway.listProfiles() }.getOrNull() }
            val servers = withContext(ioDispatcher) { runCatching { gateway.listServers() }.getOrNull() }
            val presets = withContext(ioDispatcher) { runCatching { gateway.listRoutingPresets() }.getOrNull() }
            val sessionRead = readAndPublishSession()
            val settingsBeforeRead = _state.value.settings
            val settingsRead = withContext(ioDispatcher) { runCatching { gateway.getSettings() }.getOrNull() }
            val subs = withContext(ioDispatcher) { runCatching { gateway.listSubscriptions() }.getOrNull() }
            val curState = _state.value
            val profiles = profilesRead ?: curState.profiles
            val settings = settingsRead ?: curState.settings
            val snap = curState.snapshot
            val initialActiveId = when {
                curState.activeProfileId != null && profiles.any { it.id == curState.activeProfileId } -> curState.activeProfileId
                settings.selectedProfileId.isNotEmpty() && profiles.any { it.id == settings.selectedProfileId } -> settings.selectedProfileId
                snap.profileId.isNotEmpty() && profiles.any { it.id == snap.profileId } -> snap.profileId
                else -> profiles.firstOrNull()?.id
            }
            val rulesProfileId = curState.editingRoutesProfileId
                ?.takeIf { id -> profiles.any { it.id == id } }
                ?: initialActiveId
            val ruleSets = withContext(ioDispatcher) {
                runCatching {
                    if (!rulesProfileId.isNullOrBlank()) {
                        gateway.listRuleSetsForProfile(rulesProfileId)
                    } else {
                        gateway.listRuleSets()
                    }
                }.getOrNull()
            }
            val traffic = if (TelemetryRefreshPolicy.shouldLoadTraffic(curState)) {
                withContext(ioDispatcher) {
                    runCatching { loadTrafficHistory(curState) }.getOrNull()
                }
            } else null
            val conns = if (TelemetryRefreshPolicy.shouldLoadConnections(curState)) {
                withContext(ioDispatcher) { runCatching { gateway.getConnections() }.getOrNull() }
            } else null
            val logEpoch = logsClearGeneration.get()
            val shouldLoadLogs = TelemetryRefreshPolicy.shouldLoadLogs(curState)
            val logs = if (shouldLoadLogs) {
                withContext(ioDispatcher) {
                    runCatching { gateway.getLogs(curState.logLevelFilter, curState.logQuery) }.getOrNull()
                }
            } else null

            if (generation != fullRefreshGeneration.get()) return@launch
            val vpnGranted = runCatching { isVpnPermissionGranted() }.getOrDefault(false)
            var resolvedActiveId: String? = null
            _state.update { cur ->
                val available = profilesRead ?: cur.profiles
                val latestSettings = if (settingsRead != null && cur.settings == settingsBeforeRead) settingsRead else cur.settings
                val activeId = when {
                    cur.activeProfileId != null && available.any { it.id == cur.activeProfileId } -> cur.activeProfileId
                    latestSettings.selectedProfileId.isNotEmpty() && available.any { it.id == latestSettings.selectedProfileId } -> latestSettings.selectedProfileId
                    cur.snapshot.profileId.isNotEmpty() && available.any { it.id == cur.snapshot.profileId } -> cur.snapshot.profileId
                    else -> available.firstOrNull()?.id
                }
                resolvedActiveId = activeId
                val sameSession = cur.snapshot.sessionId == snap.sessionId && cur.snapshot.state == snap.state
                val effectiveSettings = if (profilesRead != null) latestSettings.copy(selectedProfileId = activeId ?: "") else latestSettings
                cur.copy(
                    profiles = available,
                    serversLibrary = servers ?: cur.serversLibrary,
                    ruleSets = if (ruleSetGen == ruleSetRefreshGeneration.get() && ruleSets != null) ruleSets else cur.ruleSets,
                    routingPresets = if (!presets.isNullOrEmpty()) presets else cur.routingPresets,
                    activeProfileId = activeId,
                    connections = if (sameSession && !cur.connectionsPaused) conns ?: cur.connections else cur.connections,
                    trafficHistory = if (sameSession && !cur.chartsPaused) traffic ?: cur.trafficHistory else cur.trafficHistory,
                    logs = if (logEpoch == logsClearGeneration.get() && !cur.logsPaused && cur.logLevelFilter == curState.logLevelFilter && cur.logQuery == curState.logQuery) logs ?: cur.logs else cur.logs,
                    settings = effectiveSettings,
                    subscriptionsState = cur.subscriptionsState.copy(items = subs ?: cur.subscriptionsState.items),
                    vpnPermissionGranted = vpnGranted,
                )
            }

            resolvedActiveId?.let { pid ->
                val detail = withContext(ioDispatcher) { runCatching { gateway.getProfileDetail(pid) }.getOrNull() }
                if (detail != null && generation == fullRefreshGeneration.get()) {
                    _state.update { cur ->
                        if (cur.editingProfileDetail == null || cur.editingProfileDetail.id == pid) {
                            cur.withFreshProfileDetail(detail)
                        } else {
                            cur
                        }
                    }
                }
            }

            if (generation != fullRefreshGeneration.get()) return@launch
            reconcileUpdateNotice()
            // Never replace the durable boot mirror with defaults from an unbound service.
            if (profilesRead == null || settingsRead == null || sessionRead == null) return@launch
            val latest = _state.value
            onSyncBootPreferences(latest.settings)

            // Auto-connect once on launch if enabled and VPN permission is already granted.
            if (!autoConnectAttempted) {
                autoConnectAttempted = true
                val targetId = latest.activeProfileId
                if (latest.settings.autoConnect &&
                    !targetId.isNullOrBlank() &&
                    sessionRead.state == SessionState.IDLE &&
                    latest.snapshot.state == SessionState.IDLE && latest.snapshot.sessionId == sessionRead.sessionId &&
                    !latest.killSwitchActive &&
                    vpnGranted
                ) {
                    onStartVpnRequested(targetId)
                }
            }

            // Optional background update check once per launch when enabled.
            if (!autoUpdateChecked && latest.settings.autoUpdateCheck) {
                autoUpdateChecked = true
                checkForUpdate(silent = true)
            }
        }
    }

    // An idle UI has no telemetry tick to discover a missed start event. Read just
    // session state for a bounded period after a manual command was dispatched.
    fun onManualCommandDispatched(connected: Boolean) {
        manualCommandReadback?.cancel()
        manualCommandReadback = scope.launch {
            val expected = if (connected) SessionState.RUNNING else SessionState.IDLE
            for (waitMs in listOf(160L, 400L, 1_000L, 2_500L, 5_000L)) {
                delay(waitMs)
                if (readAndPublishSession()?.state == expected) break
            }
        }
    }

    fun stopManualCommandReadback() {
        manualCommandReadback?.cancel()
        manualCommandReadback = null
    }

    fun refreshSnapshot() {
        snapshotRefreshAgain.set(true)
        synchronized(snapshotRefreshLock) {
            if (snapshotRefreshJob?.isActive == true) {
                return
            }
            snapshotRefreshJob = scope.launch {
                try {
                    while (snapshotRefreshAgain.compareAndSet(true, false)) {
                        refreshSnapshotOnce()
                    }
                } finally {
                    synchronized(snapshotRefreshLock) {
                        snapshotRefreshJob = null
                    }
                    if (snapshotRefreshAgain.get()) {
                        refreshSnapshot()
                    }
                }
            }
        }
    }

    private suspend fun readAndPublishSession(): SnapshotUi? {
        val ticket = ++nextObservation
        val snap = withContext(ioDispatcher) { runCatching { gateway.snapshot() }.getOrNull() } ?: return null
        if (ticket <= publishedObservation || snap.sessionId < lastObservedSessionId) return null
        publishedObservation = ticket
        lastObservedSessionId = snap.sessionId
        if (snap.state == SessionState.FAILED) clearAutoApplyState()
        val effectiveSnap = snap.copy(killSwitchActive = snap.killSwitchActive || serviceKillSwitchActive)
        _state.update { cur ->
            cur.copy(
                snapshot = effectiveSnap,
                killSwitchActive = effectiveSnap.killSwitchActive,
                banner = computeBanner(effectiveSnap, cur.banner),
                activeProfileNeedsReconnect = if (snap.state == SessionState.IDLE || snap.state == SessionState.FAILED) false else cur.activeProfileNeedsReconnect,
            )
        }
        return effectiveSnap
    }

    private suspend fun refreshSnapshotOnce() {
        // Publish the button state before potentially slow monitoring reads. Never
        // write that old state back when those reads eventually finish.
        val snap = readAndPublishSession() ?: return
        val curState = _state.value
        val traffic = if (TelemetryRefreshPolicy.shouldLoadTraffic(curState)) {
            withContext(ioDispatcher) {
                runCatching { loadTrafficHistory(curState) }.getOrNull()
            }
        } else {
            null
        }
        val conns = if (TelemetryRefreshPolicy.shouldLoadConnections(curState)) {
            withContext(ioDispatcher) {
                runCatching { gateway.getConnections() }.getOrNull()
            }
        } else {
            null
        }
        val logEpoch = logsClearGeneration.get()
        val refreshedLogs = if (TelemetryRefreshPolicy.shouldLoadLogs(curState)) {
            withContext(ioDispatcher) {
                runCatching { gateway.getLogs(curState.logLevelFilter, curState.logQuery) }.getOrNull()
            }
        } else {
            null
        }
        _state.update { cur ->
            if (cur.snapshot.sessionId != snap.sessionId || cur.snapshot.state != snap.state) return@update cur
            cur.copy(
                connections = if (!cur.connectionsPaused) conns ?: cur.connections else cur.connections,
                trafficHistory = if (!cur.chartsPaused) traffic ?: cur.trafficHistory else cur.trafficHistory,
                logs = if (logEpoch == logsClearGeneration.get() && !cur.logsPaused && cur.logLevelFilter == curState.logLevelFilter && cur.logQuery == curState.logQuery) refreshedLogs ?: cur.logs else cur.logs,
            )
        }
    }

    private fun loadTrafficHistory(state: ClientUiState): List<TrafficSampleUi> {
        val windowSec = TelemetryRefreshPolicy.trafficWindowSeconds(state)
        return if (windowSec >= TelemetryRefreshPolicy.FULL_HISTORY_SECONDS) {
            gateway.getTrafficHistory()
        } else {
            gateway.getTrafficHistoryWindow(windowSec)
        }
    }

    // --- Navigation & Responsive Layout ---

    fun selectSection(section: AppSection) {
        val leavingImport = _state.value.activeSection == AppSection.SERVERS && section != AppSection.SERVERS
        if (leavingImport) {
            clearImport()
        }
        _state.update { cur ->
            cur.copy(
                activeSection = section,
                activeMorePage = if (section == AppSection.MORE) MorePage.MENU else cur.activeMorePage,
                fullscreenMonitorTab = null,
            )
        }
        when (section) {
            AppSection.PROFILES -> {
                val pid = _state.value.activeProfile?.id
                if (pid != null) loadProfileDetail(pid)
                refreshServers()
                refreshRuleSets()
            }
            AppSection.SERVERS -> refreshServers()
            AppSection.RULES -> {
                val pid = _state.value.editingRoutesProfile?.id
                if (pid != null) {
                    loadProfileDetail(pid)
                    refreshRuleSets(pid)
                } else {
                    refreshRuleSets()
                }
                if (_state.value.activeRulesTab == RulesTab.APPS && !_state.value.installedAppsCatalogKnown) {
                    refreshInstalledApps()
                }
                if ((_state.value.activeRulesTab == RulesTab.SETS || _state.value.activeRulesTab == RulesTab.DOMAINS) &&
                    _state.value.routingCatalog.isEmpty()
                ) {
                    searchRoutingCatalog(_state.value.routingCatalogQuery)
                }
            }
            AppSection.OVERVIEW -> {
                if (_state.value.activeOverviewTab == OverviewMonitorTab.LOGS) {
                    refreshLogs()
                }
                refreshSnapshot()
            }
            AppSection.MORE -> Unit
        }
    }

    fun selectOverviewTab(tab: OverviewMonitorTab) {
        _state.update { it.copy(activeOverviewTab = tab) }
        if (tab == OverviewMonitorTab.LOGS) {
            refreshLogs()
        } else if (tab == OverviewMonitorTab.CONNECTIONS) {
            refreshConnections()
        } else if (tab == OverviewMonitorTab.CHARTS) {
            refreshSnapshot()
        }
    }

    fun swapOverviewTabs(fromIndex: Int, toIndex: Int) {
        _state.update { cur ->
            val list = cur.overviewTabOrder.toMutableList()
            if (fromIndex in list.indices && toIndex in list.indices && fromIndex != toIndex) {
                val item = list.removeAt(fromIndex)
                list.add(toIndex, item)
            }
            cur.copy(overviewTabOrder = list)
        }
    }

    fun setFullscreenMonitorTab(tab: OverviewMonitorTab?) {
        _state.update { it.copy(fullscreenMonitorTab = tab) }
        if (tab == OverviewMonitorTab.LOGS) refreshLogs()
        if (tab == OverviewMonitorTab.CONNECTIONS) refreshConnections()
        if (tab == OverviewMonitorTab.CHARTS) refreshSnapshot()
    }

    fun selectServersTab(tab: ServersTab) {
        if (_state.value.activeServersTab == ServersTab.ADD && tab != ServersTab.ADD) {
            clearImport()
        }
        _state.update { it.copy(activeServersTab = tab) }
        if (tab == ServersTab.LIBRARY) {
            refreshServers()
        }
    }

    fun selectRulesTab(tab: RulesTab) {
        _state.update { it.copy(activeRulesTab = tab) }
        val editPid = _state.value.editingRoutesProfile?.id
        when (tab) {
            RulesTab.APPS -> if (!_state.value.installedAppsCatalogKnown) refreshInstalledApps()
            RulesTab.SETS, RulesTab.DOMAINS -> {
                refreshRuleSets(editPid)
                if (_state.value.routingCatalog.isEmpty()) {
                    searchRoutingCatalog(_state.value.routingCatalogQuery)
                }
            }
            RulesTab.RULES -> {
                if (editPid != null) {
                    loadProfileDetail(editPid)
                    refreshRuleSets(editPid)
                } else {
                    refreshRuleSets()
                }
            }
        }
    }

    /**
     * R1/R2: Switches which profile is being edited in Routes/Rules WITHOUT modifying
     * activeProfileId or active VPN session A.
     */
    fun selectEditingRoutesProfile(profileId: String) {
        if (profileId.isBlank()) return
        _state.update { cur ->
            cur.copy(
                editingRoutesProfileId = profileId,
                lastRouteEval = null,
                routingPolicyPreview = null,
            )
        }
        loadProfileDetail(profileId)
        refreshRuleSets(profileId)
    }

    fun selectMorePage(page: MorePage) {
        _state.update { it.copy(activeMorePage = page) }
        if (page == MorePage.SUBSCRIPTIONS || page == MorePage.SETTINGS) {
            refreshAll()
        }
    }

    fun openSettingsScreen(tab: SettingsTab = SettingsTab.GENERAL) {
        _state.update {
            it.copy(
                activeSection = AppSection.MORE,
                activeMorePage = MorePage.SETTINGS,
                activeSettingsTab = tab,
                fullscreenMonitorTab = null,
            )
        }
        refreshAll()
    }

    fun openLogsFromDiagnostics(level: String = "", query: String = "") {
        _state.update {
            it.copy(
                activeSection = AppSection.OVERVIEW,
                activeOverviewTab = OverviewMonitorTab.LOGS,
                logLevelFilter = level,
                logQuery = query,
                fullscreenMonitorTab = null,
            )
        }
        refreshLogs()
    }

    fun handleSystemBack(): Boolean {
        val cur = _state.value
        if (cur.fullscreenMonitorTab != null) {
            _state.update { it.copy(fullscreenMonitorTab = null) }
            return true
        }
        if (cur.pendingSwitchProfileId != null) {
            _state.update { it.copy(pendingSwitchProfileId = null) }
            return true
        }
        if (cur.activeSection == AppSection.MORE && cur.activeMorePage != MorePage.MENU) {
            _state.update { it.copy(activeMorePage = MorePage.MENU) }
            return true
        }
        if (cur.activeSection == AppSection.SERVERS && cur.activeServersTab == ServersTab.ADD) {
            clearImport()
            _state.update { it.copy(activeServersTab = ServersTab.LIBRARY) }
            return true
        }
        // Profiles and Servers are nested under the More tab; Back returns to the More list.
        if (cur.activeSection == AppSection.PROFILES || cur.activeSection == AppSection.SERVERS) {
            selectSection(AppSection.MORE)
            return true
        }
        if (cur.activeSection != AppSection.OVERVIEW) {
            selectSection(AppSection.OVERVIEW)
            return true
        }
        return false
    }

    // --- Monitoring Controls (Charts, Connections, Logs) ---

    fun toggleChartsPaused() {
        _state.update { it.copy(chartsPaused = !it.chartsPaused) }
    }

    fun setChartPeriod(period: ChartPeriod) {
        _state.update { it.copy(chartPeriod = period) }
        refreshSnapshot()
    }

    fun setChartShowStreams(showStreams: Boolean) {
        _state.update { it.copy(chartShowStreams = showStreams) }
    }

    fun setChartServerFilter(serverName: String) {
        _state.update { it.copy(chartServerFilter = serverName.trim()) }
    }

    fun toggleConnectionsPaused() {
        val nextPaused = !_state.value.connectionsPaused
        _state.update { it.copy(connectionsPaused = nextPaused) }
        if (!nextPaused) refreshConnections()
    }

    fun refreshConnections() {
        scope.launch {
            val conns = withContext(ioDispatcher) {
                runCatching { gateway.getConnections() }.getOrNull()
            } ?: return@launch
            _state.update { it.copy(connections = conns) }
        }
    }

    fun clearClosedConnections() {
        scope.launch {
            withContext(ioDispatcher) {
                runCatching { gateway.clearClosedConnections() }
            }
            refreshConnections()
        }
    }

    fun toggleLogsPaused() {
        val nextPaused = !_state.value.logsPaused
        _state.update { it.copy(logsPaused = nextPaused) }
        if (!nextPaused) refreshLogs()
    }

    fun createRuleDraftFromConnection(conn: ConnectionRecordUi) {
        val target = conn.destination.ifBlank { conn.destIp }.trim()
        if (target.isEmpty()) return
        val suggestedAction = if (conn.outbound.equals("direct", ignoreCase = true)) "proxy" else "direct"
        _state.update {
            it.copy(
                pendingRouteDraft = RouteDraftUi(
                    domain = target,
                    network = conn.network,
                    suggestedAction = suggestedAction,
                ),
                activeSection = AppSection.RULES,
                activeRulesTab = RulesTab.RULES,
                fullscreenMonitorTab = null,
            )
        }
        _state.value.activeProfile?.id?.let { loadProfileDetail(it) }
    }

    fun consumePendingRouteDraft() {
        _state.update { it.copy(pendingRouteDraft = null) }
    }

    // --- Kill Switch & Session Events ---

    fun onKillSwitchStateChanged(active: Boolean) {
        if (serviceKillSwitchActive != active || _state.value.killSwitchActive != active) {
            publishedObservation = ++nextObservation
        }
        serviceKillSwitchActive = active
        _state.update { cur ->
            val updatedSnap = cur.snapshot.copy(killSwitchActive = active)
            cur.copy(
                killSwitchActive = active,
                snapshot = updatedSnap,
                banner = computeBanner(updatedSnap, cur.banner),
            )
        }
    }

    fun onLifecycleEvent(event: LifecycleEventUi) {
        if (event.version != 1) return
        if (event.session < lastObservedSessionId) {
            return
        }
        lastObservedSessionId = event.session
        publishedObservation = ++nextObservation
        val (errMsg, errCode) = if (event.error.isNotEmpty()) {
            Formatters.classifyError(event.error)
        } else {
            "" to ""
        }
        val replayPending = when (event.state) {
            SessionState.RUNNING -> consumePendingAutoApplyOnRunning()
            SessionState.FAILED -> {
                clearAutoApplyState()
                null
            }
            else -> null
        }
        _state.update { cur ->
            val nextKs = when {
                event.killSwitchActive -> true
                event.state == SessionState.RUNNING || event.state == SessionState.IDLE -> {
                    serviceKillSwitchActive = false
                    false
                }
                event.state == SessionState.FAILED -> serviceKillSwitchActive
                else -> cur.killSwitchActive
            }
            val updatedSnap = cur.snapshot.copy(
                sessionId = event.session,
                state = event.state,
                serverState = event.server,
                lastError = errMsg,
                lastErrorCode = errCode,
                killSwitchActive = nextKs,
            )
            val sessionApplied = event.state == SessionState.RUNNING && replayPending == null
            cur.copy(
                snapshot = updatedSnap,
                killSwitchActive = nextKs,
                banner = computeBanner(updatedSnap, cur.banner),
                activeProfileNeedsReconnect = when (event.state) {
                    SessionState.IDLE, SessionState.FAILED -> false
                    SessionState.RUNNING -> replayPending != null
                    else -> cur.activeProfileNeedsReconnect
                },
                routingApplyStatus = if (sessionApplied) RoutingApplyStatus.ACTIVE else cur.routingApplyStatus,
            )
        }
        if (replayPending != null) {
            scope.launch { replayPendingAutoApply(replayPending) }
        }
        refreshSnapshot()
    }

    fun onVpnPermissionDenied() {
        publishedObservation = ++nextObservation
        _state.update { cur ->
            cur.copy(
                vpnPermissionGranted = false,
                snapshot = cur.snapshot.copy(
                    state = SessionState.FAILED,
                    lastError = "VPN permission denied",
                    lastErrorCode = "VPN_DENIED",
                ),
            )
        }
    }

    /** Re-reads Android's one-time VpnService consent state without prompting. */
    fun refreshVpnPermission() {
        val granted = runCatching { isVpnPermissionGranted() }.getOrDefault(false)
        _state.update { cur ->
            if (cur.vpnPermissionGranted == granted) cur else cur.copy(vpnPermissionGranted = granted)
        }
    }

    /** Explicit user action: host shows Android's system VPN consent dialog. */
    fun requestVpnPermission() {
        if (_state.value.vpnPermissionGranted) return
        onRequestVpnPermission()
    }

    fun onVpnPermissionResult(granted: Boolean) {
        _state.update { cur -> cur.copy(vpnPermissionGranted = granted) }
        if (!granted) {
            showToast(toastStrings.vpnPermissionDenied())
        }
    }

    fun onStartFailure(rawError: String) {
        val (msg, code) = Formatters.classifyError(rawError)
        if (code == "BUSY") {
            showToast(toastStrings.alreadyStarting())
            return
        }
        stopManualCommandReadback()
        publishedObservation = ++nextObservation
        _state.update { cur ->
            cur.copy(
                snapshot = cur.snapshot.copy(
                    state = SessionState.FAILED,
                    lastError = msg,
                    lastErrorCode = code,
                )
            )
        }
    }

    fun onConnectKeyPressed() {
        val cur = _state.value
        val active = cur.activeProfile
        if (active == null) {
            _state.update {
                it.copy(
                    activeSection = AppSection.SERVERS,
                    activeServersTab = ServersTab.ADD,
                )
            }
            return
        }
        // A manual choice supersedes launch autoconnect, even if refreshAll is still reading disk.
        autoConnectAttempted = true
        when (cur.snapshot.state) {
            SessionState.IDLE, SessionState.FAILED -> {
                clearAutoApplyState()
                onStartVpnRequested(active.id)
            }
            SessionState.STARTING, SessionState.RUNNING -> {
                clearAutoApplyState()
                onStopVpnRequested()
            }
            SessionState.STOPPING -> Unit
        }
    }

    // Legacy sheet navigation helpers preserved for existing callers & unit tests.
    fun openSheet(sheet: ActiveSheet) {
        _state.update { it.copy(activeSheet = sheet) }
        when (sheet) {
            ActiveSheet.PROFILES, ActiveSheet.SETTINGS -> refreshAll()
            ActiveSheet.DIAGNOSTICS -> {
                if (_state.value.activeDiagnosticsTab == DiagnosticsTab.LOGS) {
                    refreshLogs()
                }
            }
            else -> Unit
        }
        if (sheet == ActiveSheet.SETTINGS && !_state.value.installedAppsCatalogKnown) {
            refreshInstalledApps()
        }
    }

    fun openSettings(tab: SettingsTab = SettingsTab.GENERAL) {
        _state.update {
            it.copy(
                activeSheet = ActiveSheet.SETTINGS,
                activeSettingsTab = tab,
                activeSection = AppSection.MORE,
                activeMorePage = MorePage.SETTINGS,
            )
        }
        refreshAll()
        if (tab == SettingsTab.NETWORK && !_state.value.installedAppsCatalogKnown) {
            refreshInstalledApps()
        }
    }

    fun selectSettingsTab(tab: SettingsTab) {
        _state.update { it.copy(activeSettingsTab = tab) }
        if (tab == SettingsTab.NETWORK && !_state.value.installedAppsCatalogKnown) {
            refreshInstalledApps()
        }
    }

    fun closeSheet() {
        _state.update { it.copy(activeSheet = ActiveSheet.NONE) }
    }

    /**
     * Selection from Overview profile picker: if a different profile is actively running,
     * ask for explicit confirmation to reconnect rather than displaying a new name over
     * the old running session (D1 invariant).
     */
    fun requestProfileSwitch(profileId: String) {
        val cur = _state.value
        if (cur.isSessionActive && cur.snapshot.profileId.isNotEmpty() && cur.snapshot.profileId != profileId) {
            _state.update { it.copy(pendingSwitchProfileId = profileId) }
        } else {
            selectActiveProfile(profileId)
        }
    }

    fun confirmSwitchAndReconnect() {
        val targetId = _state.value.pendingSwitchProfileId ?: return
        _state.update { it.copy(pendingSwitchProfileId = null) }
        clearAutoApplyState()
        selectActiveProfile(targetId)
        onReconnectVpnRequested(targetId)
    }

    fun cancelProfileSwitch() {
        _state.update { it.copy(pendingSwitchProfileId = null) }
    }

    fun selectActiveProfile(profileId: String) {
        _state.update { cur ->
            val changed = cur.activeProfileId != profileId
            val needsReconnect = changed && cur.isSessionActive && cur.snapshot.profileId != profileId
            cur.copy(
                activeProfileId = profileId,
                activeProfileNeedsReconnect = needsReconnect,
                settings = cur.settings.copy(selectedProfileId = profileId),
                diagnosticsState = if (changed) DiagnosticsUiState() else cur.diagnosticsState,
                profileSelectedSignal = if (changed) cur.profileSelectedSignal + 1 else cur.profileSelectedSignal,
            )
        }
        onSyncBootPreferences(_state.value.settings)
        scope.launch {
            withContext(ioDispatcher) {
                runCatching { gateway.setSelectedProfile(profileId) }
            }
            loadProfileDetail(profileId)
            refreshRuleSets(profileId)
        }
    }

    // --- Safe automatic apply to the active VPN session ---

    private fun activeRunningProfileId(): String? {
        val cur = _state.value
        return ActiveVpnApplyPolicy.runningSessionProfile(
            state = cur.snapshot.state,
            profileId = cur.snapshot.profileId,
            killSwitchActive = cur.killSwitchActive || cur.snapshot.killSwitchActive,
        )
    }

    private fun isRunningActiveProfile(targetProfileId: String?): Boolean {
        val cur = _state.value
        return ActiveVpnApplyPolicy.shouldApplyToProfile(
            state = cur.snapshot.state,
            profileId = cur.snapshot.profileId,
            killSwitchActive = cur.killSwitchActive || cur.snapshot.killSwitchActive,
            targetProfileId = targetProfileId,
        )
    }

    private data class PendingAutoApply(
        val profileId: String,
        val routing: Boolean,
        val tunnel: Boolean,
    )

    private fun clearAutoApplyState() {
        synchronized(autoApplyLock) {
            autoReconnectInFlightProfileId = null
            autoReconnectPendingProfileId = null
            autoReconnectPendingRouting = false
            autoReconnectPendingTunnel = false
        }
    }

    /**
     * Remembers a change saved while an automatic reconnect is already in flight so
     * the latest edit is applied once the restarted session reports RUNNING.
     */
    private fun queuePendingAutoApply(profileId: String, routing: Boolean, tunnel: Boolean): Boolean {
        val pid = profileId.trim()
        if (pid.isEmpty() || (!routing && !tunnel)) return false
        synchronized(autoApplyLock) {
            if (autoReconnectInFlightProfileId != pid) return false
            autoReconnectPendingProfileId = pid
            if (routing) autoReconnectPendingRouting = true
            if (tunnel) autoReconnectPendingTunnel = true
            return true
        }
    }

    private fun consumePendingAutoApplyOnRunning(): PendingAutoApply? {
        synchronized(autoApplyLock) {
            val hadInFlight = autoReconnectInFlightProfileId != null
            autoReconnectInFlightProfileId = null
            val pid = autoReconnectPendingProfileId
            val routing = autoReconnectPendingRouting
            val tunnel = autoReconnectPendingTunnel
            autoReconnectPendingProfileId = null
            autoReconnectPendingRouting = false
            autoReconnectPendingTunnel = false
            if (!hadInFlight || pid.isNullOrBlank() || (!routing && !tunnel)) return null
            return PendingAutoApply(pid, routing, tunnel)
        }
    }

    private suspend fun replayPendingAutoApply(pending: PendingAutoApply) {
        val cur = _state.value
        if (cur.killSwitchActive || cur.snapshot.killSwitchActive) return
        if (cur.snapshot.profileId.isBlank()) {
            _state.update { st ->
                if (st.snapshot.profileId.isBlank()) {
                    st.copy(snapshot = st.snapshot.copy(profileId = pending.profileId))
                } else {
                    st
                }
            }
        }
        if (!isRunningActiveProfile(pending.profileId)) return
        when {
            pending.tunnel -> applyTunnelChangeToActive()
            pending.routing -> applyRoutingChangeToActive(pending.profileId)
        }
    }

    private fun markActiveApplyPending(profileId: String) {
        _state.update { cur ->
            if (cur.snapshot.profileId != profileId) return@update cur
            cur.copy(
                activeProfileNeedsReconnect = true,
                routingApplyStatus = if (cur.snapshot.state == SessionState.RUNNING) {
                    RoutingApplyStatus.PENDING_APPLY
                } else {
                    cur.routingApplyStatus
                },
            )
        }
    }

    private fun markActiveRoutingApplied(profileId: String?) {
        _state.update { cur ->
            if (profileId != null && cur.snapshot.profileId != profileId) return@update cur
            cur.copy(routingApplyStatus = RoutingApplyStatus.ACTIVE, activeProfileNeedsReconnect = false)
        }
    }

    /**
     * Requests one controlled reconnect of the active running session. Coalesces
     * concurrent saves while a reconnect is already in flight, and never starts a
     * stopped/disabled session or touches an engaged Kill Switch.
     */
    private fun triggerAutoReconnect(targetProfileId: String): Boolean {
        val pid = targetProfileId.trim()
        if (pid.isEmpty()) return false
        val cur = _state.value
        val runningId = ActiveVpnApplyPolicy.runningSessionProfile(
            state = cur.snapshot.state,
            profileId = cur.snapshot.profileId,
            killSwitchActive = cur.killSwitchActive || cur.snapshot.killSwitchActive,
        ) ?: return false
        if (runningId != pid) return false
        // Automatic apply must use the guarded in-service restart only. Never fall
        // back to the manual reconnect path, which can start a stopped session.
        val autoCallback = onAutoReconnectVpnRequested ?: return false
        synchronized(autoApplyLock) {
            if (autoReconnectInFlightProfileId != null) return false
            autoReconnectInFlightProfileId = pid
        }
        val result = runCatching { autoCallback(pid) }.getOrDefault(false)
        if (!result) {
            synchronized(autoApplyLock) {
                if (autoReconnectInFlightProfileId == pid) {
                    autoReconnectInFlightProfileId = null
                }
            }
            return false
        }
        markActiveApplyPending(pid)
        return true
    }

    /**
     * Applies routing/rule changes to the active running profile: live reload first,
     * reconnecting only that active session as a fallback when reload cannot apply.
     */
    private suspend fun applyRoutingChangeToActive(targetProfileId: String?): RoutingApplyStatus {
        val cur = _state.value
        if (cur.killSwitchActive || cur.snapshot.killSwitchActive) return RoutingApplyStatus.SAVED
        if (isRunningActiveProfile(targetProfileId)) {
            val runningId = cur.snapshot.profileId
            val reload = withContext(ioDispatcher) {
                runCatching { gateway.reloadActiveRouting() }.getOrNull()
            }
            if (reload != null && reload.ok && reload.status == RoutingApplyStatus.ACTIVE) {
                if (isRunningActiveProfile(targetProfileId) && _state.value.snapshot.profileId == runningId) {
                    markActiveRoutingApplied(runningId)
                    return RoutingApplyStatus.ACTIVE
                }
                return RoutingApplyStatus.SAVED
            }
            if (triggerAutoReconnect(runningId)) return RoutingApplyStatus.PENDING_APPLY
            val inFlight = synchronized(autoApplyLock) { autoReconnectInFlightProfileId }
            if (inFlight == runningId) {
                if (queuePendingAutoApply(runningId, routing = true, tunnel = false)) {
                    markActiveApplyPending(runningId)
                }
                return RoutingApplyStatus.PENDING_APPLY
            }
            return if (isRunningActiveProfile(targetProfileId) && _state.value.snapshot.profileId == runningId) {
                markActiveApplyPending(runningId)
                RoutingApplyStatus.PENDING_APPLY
            } else {
                RoutingApplyStatus.SAVED
            }
        }
        val restartId = synchronized(autoApplyLock) { autoReconnectInFlightProfileId }
            ?: return RoutingApplyStatus.SAVED
        val target = targetProfileId?.trim()
        if (!target.isNullOrEmpty() && target != restartId) return RoutingApplyStatus.SAVED
        return if (queuePendingAutoApply(restartId, routing = true, tunnel = false)) {
            RoutingApplyStatus.PENDING_APPLY
        } else {
            RoutingApplyStatus.SAVED
        }
    }

    private fun applyTunnelChangeToActive() {
        val cur = _state.value
        if (cur.killSwitchActive || cur.snapshot.killSwitchActive) return
        val runningId = activeRunningProfileId()
        if (runningId != null) {
            if (triggerAutoReconnect(runningId)) return
            val inFlight = synchronized(autoApplyLock) { autoReconnectInFlightProfileId }
            if (inFlight == runningId) {
                if (queuePendingAutoApply(runningId, routing = false, tunnel = true)) {
                    markActiveApplyPending(runningId)
                }
            } else if (isRunningActiveProfile(runningId)) {
                markActiveApplyPending(runningId)
            }
            return
        }
        val restartId = synchronized(autoApplyLock) { autoReconnectInFlightProfileId } ?: return
        queuePendingAutoApply(restartId, routing = false, tunnel = true)
    }

    private fun ruleSetChangeAffectsRunningProfile(
        ruleSetId: String?,
        affectedProfiles: List<String>,
    ): Boolean {
        val cur = _state.value
        val runningId = activeRunningProfileId()
            ?: synchronized(autoApplyLock) { autoReconnectInFlightProfileId }
            ?: return false
        val active = cur.profiles.firstOrNull { it.id == runningId } ?: return false
        if (affectedProfiles.any { it == active.name }) return true
        if (!ruleSetId.isNullOrBlank()) {
            if (active.ruleSetIds.contains(ruleSetId)) return true
            val set = cur.ruleSets.firstOrNull { it.id == ruleSetId }
            if (set != null &&
                (set.attachmentStatus != "not_attached" || set.usedByProfiles.contains(active.name))
            ) {
                return true
            }
        }
        return false
    }

    private suspend fun applyRuleSetChangeToActive(
        ruleSetId: String?,
        affectedProfiles: List<String>,
    ) {
        if (!ruleSetChangeAffectsRunningProfile(ruleSetId, affectedProfiles)) return
        val targetId = activeRunningProfileId()
            ?: synchronized(autoApplyLock) { autoReconnectInFlightProfileId }
            ?: return
        applyRoutingChangeToActive(targetId)
    }

    // --- Shared Server Library, Profile Editor & Routing ---

    fun refreshServers() {
        scope.launch {
            val servers = withContext(ioDispatcher) { runCatching { gateway.listServers() }.getOrNull() } ?: return@launch
            _state.update { it.copy(serversLibrary = servers) }
        }
    }

    fun renameServer(serverId: String, newName: String) {
        val clean = Formatters.sanitizeText(newName).trim()
        if (clean.isEmpty()) return
        scope.launch {
            val res = withContext(ioDispatcher) { runCatching { gateway.renameServer(serverId, clean) } }
            if (res.isSuccess) {
                refreshAll()
            } else {
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { toastStrings.renameFailed() })
            }
        }
    }

    fun duplicateServer(serverId: String, newName: String = "") {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.duplicateServer(serverId, newName.trim()) }
                    .getOrElse { ServerOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                refreshServers()
                showToast(toastStrings.profileSaved())
            } else {
                showToast(res.error.ifEmpty { toastStrings.deleteFailed() })
            }
        }
    }

    fun deleteServer(serverId: String, replacementServerId: String = "", forceUnlink: Boolean = false) {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.deleteServer(serverId, replacementServerId, forceUnlink) }
                    .getOrElse { ServerDeleteResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                refreshAll()
                showToast(toastStrings.serverDeleted())
            } else {
                showToast(res.error.ifEmpty { toastStrings.deleteFailed() })
            }
        }
    }

    fun probeLibraryServer(serverId: String) {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.probeServer(serverId) }
                    .getOrElse { ProbeResultUi(0, "", false, 0L, Formatters.sanitizeText(it.message)) }
            }
            _state.update { cur ->
                cur.copy(
                    serversLibrary = cur.serversLibrary.map { s ->
                        if (s.id == serverId) s.copy(latencyMs = res.latencyMs, reachable = res.reachable) else s
                    }
                )
            }
            if (!res.reachable && res.error.isNotEmpty()) {
                showToast(res.error)
            }
        }
    }

    fun loadProfileEditorDetail(profileId: String) {
        if (profileId.isBlank()) return
        val generation = profileEditorReadGeneration.incrementAndGet()
        _state.update { it.copy(profileEditorRead = ProfileEditorReadUi(profileId, loading = true)) }
        scope.launch {
            val detail = withContext(ioDispatcher) {
                runCatching { gateway.getProfileDetail(profileId) }.getOrNull().canonicalForProfile(profileId)
            }
            _state.update { cur ->
                if (generation == profileEditorReadGeneration.get()) {
                    cur.copy(profileEditorRead = ProfileEditorReadUi(profileId, loading = false, detail = detail))
                } else cur
            }
        }
    }

    private fun reloadOpenProfileEditor(profileId: String) {
        if (profileId.isNotBlank() && _state.value.profileEditorRead?.profileId == profileId) {
            loadProfileEditorDetail(profileId)
        }
    }

    fun loadProfileDetail(profileId: String) {
        val generation = profileDetailGeneration.incrementAndGet()
        scope.launch {
            val detail = withContext(ioDispatcher) { runCatching { gateway.getProfileDetail(profileId) }.getOrNull() }
            if (detail != null) {
                _state.update { cur ->
                    if (generation == profileDetailGeneration.get()) cur.withFreshProfileDetail(detail) else cur
                }
            }
        }
    }

    fun saveProfileDetail(detail: ProfileDetailUi) {
        val creating = detail.id.isBlank()
        if (creating && !claimUiOperation({ it.creatingProfile }, { it.copy(creatingProfile = true) })) return
        val beforeWrite = _state.value
        val editorRead = beforeWrite.profileEditorRead
        val oldDetail = if (editorRead != null && editorRead.profileId == detail.id) {
            editorRead.detail.canonicalForProfile(detail.id)
        } else {
            beforeWrite.editingProfileDetail?.takeIf { it.id == detail.id }
        }
        val oldMeta = beforeWrite.profiles.firstOrNull { it.id == detail.id }
        scope.launch {
            try {
                val res = withContext(ioDispatcher) {
                    runCatching { gateway.saveProfileDetail(detail) }
                        .getOrElse { ProfileSaveResult(ok = false, error = Formatters.sanitizeText(it.message)) }
                }
                if (res.ok) {
                    val savedId = res.profile?.id ?: detail.id
                    if (savedId.isNotBlank() && isRunningActiveProfile(savedId)) {
                        val hasSnapshot = oldDetail != null || oldMeta != null
                        val needsTunnelRestart = if (hasSnapshot) {
                            ActiveVpnApplyPolicy.profileDetailNeedsTunnelRestart(oldDetail, oldMeta, detail)
                        } else {
                            res.needsReconnect
                        }
                        val routingChanged = ActiveVpnApplyPolicy.profileDetailChangesRouting(oldDetail, detail)
                        when {
                            res.routingStatus == RoutingApplyStatus.ACTIVE && !needsTunnelRestart -> {
                                markActiveRoutingApplied(savedId)
                            }
                            needsTunnelRestart -> applyTunnelChangeToActive()
                            routingChanged -> applyRoutingChangeToActive(savedId)
                            res.needsReconnect && !hasSnapshot -> applyTunnelChangeToActive()
                        }
                    }
                    refreshAll()
                    if (savedId.isNotEmpty()) {
                        loadProfileDetail(savedId)
                    }
                    showToast(toastStrings.profileSaved())
                    emitPersistAck(if (detail.id.isBlank()) "profile:new" else "profile:${detail.id}", true)
                    reloadOpenProfileEditor(savedId)
                } else {
                    showToast(res.error.ifEmpty { toastStrings.renameFailed() })
                    emitPersistAck(if (detail.id.isBlank()) "profile:new" else "profile:${detail.id}", false)
                    reloadOpenProfileEditor(detail.id)
                }
            } finally {
                if (creating) _state.update { it.copy(creatingProfile = false) }
            }
        }
    }

    fun duplicateProfile(profileId: String, newName: String = "") {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.duplicateProfile(profileId, newName.trim()) }
                    .getOrElse { ProfileSaveResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok && res.profile != null) {
                refreshAll()
                loadProfileDetail(res.profile.id)
                showToast(toastStrings.profileSaved())
            } else {
                showToast(res.error.ifEmpty { toastStrings.renameFailed() })
            }
        }
    }

    fun refreshRuleSets(profileId: String? = null) {
        val targetPid = profileId ?: _state.value.editingRoutesProfile?.id.orEmpty()
        val generation = ruleSetRefreshGeneration.incrementAndGet()
        scope.launch {
            val sets = withContext(ioDispatcher) {
                runCatching {
                    if (targetPid.isNotBlank()) gateway.listRuleSetsForProfile(targetPid) else gateway.listRuleSets()
                }.getOrNull()
            } ?: return@launch
            _state.update { cur ->
                if (generation == ruleSetRefreshGeneration.get()) cur.copy(ruleSets = sets) else cur
            }
        }
    }

    fun applyRoutingPreset(profileId: String, presetId: String) {
        applyRoutingLayer(profileId = profileId, presetId = presetId, matchesOnly = false, catchAllChoice = "")
    }

    fun applyRoutingLayer(
        profileId: String,
        presetId: String,
        matchesOnly: Boolean = false,
        catchAllChoice: String = "",
    ) {
        if (profileId.isBlank() || presetId.isBlank()) return
        val expectedRev = _state.value.editingProfileDetail?.takeIf { it.id == profileId }?.revision ?: 0L
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    gateway.applyRoutingLayer(
                        profileId = profileId,
                        presetId = presetId,
                        matchesOnly = matchesOnly,
                        catchAllChoice = catchAllChoice,
                        keepExistingLayers = true,
                        expectedRevision = expectedRev,
                    )
                }.getOrElse { ProfileSaveResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                if (isRunningActiveProfile(profileId)) {
                    if (res.routingStatus == RoutingApplyStatus.ACTIVE) {
                        markActiveRoutingApplied(profileId)
                    } else {
                        applyRoutingChangeToActive(profileId)
                    }
                }
                refreshAll()
                loadProfileDetail(profileId)
                refreshRuleSets(profileId)
                showToast(toastStrings.routingPresetApplied())
            } else {
                showToast(res.error.ifEmpty { "Failed to apply routing preset" })
            }
        }
    }

    fun setRoutingLayerEnabled(profileId: String, layerId: String, enabled: Boolean) {
        if (profileId.isBlank() || layerId.isBlank()) return
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setRoutingLayerEnabled(profileId, layerId, enabled) }
                    .getOrElse { ProfileSaveResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                if (isRunningActiveProfile(profileId)) {
                    if (res.routingStatus == RoutingApplyStatus.ACTIVE) {
                        markActiveRoutingApplied(profileId)
                    } else {
                        applyRoutingChangeToActive(profileId)
                    }
                }
                loadProfileDetail(profileId)
                refreshRuleSets(profileId)
                showToast(toastStrings.routesSaved())
            } else {
                showToast(res.error.ifEmpty { "Failed to toggle routing layer" })
            }
        }
    }

    fun removeRoutingLayer(profileId: String, layerId: String) {
        if (profileId.isBlank() || layerId.isBlank()) return
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.removeRoutingLayer(profileId, layerId) }
                    .getOrElse { ProfileSaveResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                if (isRunningActiveProfile(profileId)) {
                    if (res.routingStatus == RoutingApplyStatus.ACTIVE) {
                        markActiveRoutingApplied(profileId)
                    } else {
                        applyRoutingChangeToActive(profileId)
                    }
                }
                loadProfileDetail(profileId)
                refreshRuleSets(profileId)
                showToast(toastStrings.routesSaved())
            } else {
                showToast(res.error.ifEmpty { "Failed to remove routing layer" })
            }
        }
    }

    fun setProfileRuleSetLink(profileId: String, link: ProfileRuleSetLinkUi) {
        if (profileId.isBlank() || link.ruleSetId.isBlank()) return
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setProfileRuleSetLink(profileId, link) }
                    .getOrElse { ProfileSaveResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                if (isRunningActiveProfile(profileId)) {
                    if (res.routingStatus == RoutingApplyStatus.ACTIVE) {
                        markActiveRoutingApplied(profileId)
                    } else {
                        applyRoutingChangeToActive(profileId)
                    }
                }
                loadProfileDetail(profileId)
                refreshRuleSets(profileId)
                showToast(toastStrings.ruleSetSaved())
            } else {
                showToast(res.error.ifEmpty { "Failed to update profile rule set link" })
            }
        }
    }

    fun previewProfileRoutingChanges(profileId: String, routing: RoutingConfigUi) {
        if (profileId.isBlank()) return
        val generation = routingPreviewGeneration.incrementAndGet()
        scope.launch {
            val preview = withContext(ioDispatcher) {
                runCatching { gateway.previewProfileRoutingChanges(profileId, routing) }.getOrNull()
            }
            if (preview != null) {
                _state.update { cur ->
                    if (generation == routingPreviewGeneration.get()) cur.copy(routingPolicyPreview = preview) else cur
                }
            }
        }
    }

    fun reloadActiveRouting() {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.reloadActiveRouting() }
                    .getOrElse { RoutingReloadCallResult(ok = false, status = RoutingApplyStatus.PENDING_APPLY, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok && res.status == RoutingApplyStatus.ACTIVE) {
                markActiveRoutingApplied(null)
                refreshSnapshot()
                showToast(toastStrings.routingReloadedLive())
            } else {
                val runningId = activeRunningProfileId()
                val triggered = runningId != null && triggerAutoReconnect(runningId)
                if (runningId != null && isRunningActiveProfile(runningId)) {
                    markActiveApplyPending(runningId)
                } else {
                    _state.update { cur ->
                        if (cur.snapshot.state == SessionState.RUNNING) {
                            cur.copy(routingApplyStatus = RoutingApplyStatus.PENDING_APPLY, activeProfileNeedsReconnect = true)
                        } else {
                            cur
                        }
                    }
                }
                val error = res.error
                showToast(
                    when {
                        error.isNotBlank() -> error
                        triggered -> toastStrings.routingPendingApply()
                        else -> toastStrings.routingPendingApply()
                    }
                )
            }
        }
    }

    fun searchRoutingCatalog(query: String) {
        _state.update { it.copy(routingCatalogQuery = query, routingCatalogLoading = true) }
        scope.launch {
            val items = withContext(ioDispatcher) {
                runCatching { gateway.searchRoutingCatalog(query.trim()) }.getOrDefault(emptyList())
            }
            _state.update { cur ->
                if (cur.routingCatalogQuery == query) {
                    cur.copy(routingCatalog = items, routingCatalogLoading = false)
                } else {
                    cur
                }
            }
        }
    }

    fun migrateLegacyAntiZapret(target: String) {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.migrateLegacyAntiZapret(target) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                applyRuleSetChangeToActive(res.ruleSet?.id, res.affectedProfiles)
                refreshRuleSets()
                showToast(toastStrings.ruleSetUpdated())
            } else {
                showToast(res.error.ifEmpty { "Failed to migrate rule set source" })
            }
        }
    }

    fun duplicateRuleSetForEdit(ruleSetId: String, newName: String) {
        if (ruleSetId.isBlank()) return
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.duplicateRuleSetForEdit(ruleSetId, newName.trim()) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                refreshRuleSets()
                showToast(toastStrings.ruleSetDuplicated())
            } else {
                showToast(res.error.ifEmpty { "Failed to copy rule set" })
            }
        }
    }

    fun attachRuleSetToProfile(profileId: String, ruleSetId: String, attach: Boolean) {
        if (profileId.isBlank() || ruleSetId.isBlank()) return
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.attachRuleSetToProfile(profileId, ruleSetId, attach) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                if (isRunningActiveProfile(profileId)) {
                    applyRoutingChangeToActive(profileId)
                }
                loadProfileDetail(profileId)
                refreshRuleSets(profileId)
                showToast(toastStrings.ruleSetSaved())
            } else {
                showToast(res.error.ifEmpty { "Failed to update rule set attachment" })
            }
        }
    }

    fun setRuleSetEnabled(ruleSetId: String, enabled: Boolean) {
        if (ruleSetId.isBlank()) return
        val targetPid = _state.value.editingRoutesProfile?.id
            ?: _state.value.activeProfileId.orEmpty()
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setRuleSetEnabled(ruleSetId, enabled) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                val runningId = activeRunningProfileId()
                if (runningId != null) {
                    applyRuleSetChangeToActive(ruleSetId, res.affectedProfiles)
                }
                if (targetPid.isNotBlank()) {
                    loadProfileDetail(targetPid)
                }
                refreshRuleSets(targetPid)
            } else {
                showToast(res.error.ifEmpty { "Failed to toggle rule set" })
            }
        }
    }

    fun setRuleSetMirror(mirror: String) {
        val normalized = MobileJsonParser.normalizeMirror(mirror)
        val previous = _state.value.settings.ruleSetMirror
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(ruleSetMirror = normalized))
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setRuleSetMirror(normalized) }
            }
            if (res.isSuccess) {
                showToast(toastStrings.ruleSetMirrorSaved())
            } else {
                _state.update { cur ->
                    if (cur.settings.ruleSetMirror == normalized) {
                        cur.copy(settings = cur.settings.copy(ruleSetMirror = previous))
                    } else {
                        cur
                    }
                }
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { "Failed to save mirror" })
            }
        }
    }

    fun saveRuleSet(ruleSet: RuleSetUi) {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.saveRuleSet(ruleSet) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                applyRuleSetChangeToActive(res.ruleSet?.id ?: ruleSet.id, res.affectedProfiles)
                refreshRuleSets()
                showToast(toastStrings.ruleSetSaved())
                emitPersistAck("ruleset:${(res.ruleSet?.id ?: ruleSet.id).ifBlank { "new" }}", true)
            } else {
                showToast(res.error.ifEmpty { "Failed to save rule set" })
                emitPersistAck("ruleset:${ruleSet.id.ifBlank { "new" }}", false)
            }
        }
    }

    fun deleteRuleSet(id: String) {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.deleteRuleSet(id) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            if (res.ok) {
                applyRuleSetChangeToActive(id, res.affectedProfiles)
                refreshRuleSets()
                showToast(toastStrings.profileDeleted())
            } else {
                showToast(res.error.ifEmpty { toastStrings.deleteFailed() })
            }
        }
    }

    fun previewRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String) {
        val id = ruleSetId.trim()
        if (id.isEmpty()) return
        val cleanUrl = remoteUrl.trim()
        val token: Long
        val displayToken: Long
        synchronized(ruleSetOpsLock) {
            ruleSetPreviewSeq += 1
            token = ruleSetPreviewSeq
            ruleSetPreviewTokens[id] = token
            ruleSetPreviewDisplaySeq += 1
            displayToken = ruleSetPreviewDisplaySeq
        }
        _state.update { cur ->
            cur.copy(
                ruleSetPreviewLoadingIds = cur.ruleSetPreviewLoadingIds + id,
                ruleSetRemotePreview = if (cur.ruleSetRemotePreview?.ruleSetId == id) null else cur.ruleSetRemotePreview,
            )
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.previewRemoteRuleSetUpdate(id, cleanUrl) }
                    .getOrElse {
                        RemoteRuleSetPreviewUi(
                            ok = false,
                            ruleSetId = id,
                            error = Formatters.sanitizeText(it.message),
                        )
                    }
            }
            val stillCurrent: Boolean
            val latestDisplay: Boolean
            synchronized(ruleSetOpsLock) {
                stillCurrent = ruleSetPreviewTokens[id] == token
                if (stillCurrent) ruleSetPreviewTokens.remove(id)
                latestDisplay = ruleSetPreviewDisplaySeq == displayToken
            }
            if (!stillCurrent) return@launch
            _state.update { cur ->
                cur.copy(
                    ruleSetPreviewLoadingIds = cur.ruleSetPreviewLoadingIds - id,
                    ruleSetRemotePreview = if (latestDisplay) res else cur.ruleSetRemotePreview,
                )
            }
            if (!res.ok && res.error.isNotEmpty()) {
                showToast(
                    if (Formatters.isRuleSetTooLarge(res.error)) toastStrings.ruleSetTooLarge()
                    else res.error
                )
            }
        }
    }

    fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String) {
        val id = ruleSetId.trim()
        if (id.isEmpty()) return
        val cleanUrl = remoteUrl.trim()
        val token: Long
        synchronized(ruleSetOpsLock) {
            if (ruleSetUpdateTokens.containsKey(id)) return
            ruleSetUpdateSeq += 1
            token = ruleSetUpdateSeq
            ruleSetUpdateTokens[id] = token
            // Cancel any in-flight preview for this set; its stale result must not overwrite state.
            ruleSetPreviewTokens.remove(id)
        }
        _state.update { cur ->
            cur.copy(
                ruleSetUpdatingIds = cur.ruleSetUpdatingIds + id,
                ruleSetPreviewLoadingIds = cur.ruleSetPreviewLoadingIds - id,
            )
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.applyRemoteRuleSetUpdate(id, cleanUrl) }
                    .getOrElse { RuleSetOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            val stillCurrent: Boolean
            synchronized(ruleSetOpsLock) {
                stillCurrent = ruleSetUpdateTokens[id] == token
                if (stillCurrent) ruleSetUpdateTokens.remove(id)
            }
            if (!stillCurrent) return@launch
            _state.update { cur ->
                cur.copy(
                    ruleSetUpdatingIds = cur.ruleSetUpdatingIds - id,
                    ruleSetRemotePreview = if (cur.ruleSetRemotePreview?.ruleSetId == id) null else cur.ruleSetRemotePreview,
                )
            }
            if (res.ok) {
                applyRuleSetChangeToActive(res.ruleSet?.id ?: id, res.affectedProfiles)
                refreshRuleSets()
                showToast(toastStrings.ruleSetUpdated())
            } else {
                refreshRuleSets()
                val err = res.error
                showToast(
                    when {
                        Formatters.isRuleSetTooLarge(err) -> toastStrings.ruleSetTooLarge()
                        else -> err.ifEmpty { "Failed to update rule set" }
                    }
                )
            }
        }
    }

    fun clearRemoteRuleSetPreview() {
        synchronized(ruleSetOpsLock) {
            ruleSetPreviewDisplaySeq += 1
            ruleSetPreviewTokens.clear()
        }
        _state.update { cur ->
            cur.copy(
                ruleSetRemotePreview = null,
                ruleSetPreviewLoadingIds = emptySet(),
            )
        }
    }

    fun parseRuleSetFileBytes(raw: ByteArray): Result<String> =
        runCatching { gateway.parseRuleSetPayload(raw) }

    fun saveProfileRouting(profileId: String, routing: RoutingConfigUi) {
        val expectedRevision = _state.value.editingProfileDetail
            ?.takeIf { it.id == profileId }
            ?.revision
            ?: 0L
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setProfileRouting(profileId, routing, expectedRevision) }
            }
            if (res.isSuccess) {
                // The store canonicalizes the rules (e.g. labels, DNS names, CIDRs and resolved servers).
                // Acknowledge the fresh stored revision with its snapshot, not the pre-save draft.
                val routingReadBack = withContext(ioDispatcher) {
                    runCatching { gateway.getProfileDetail(profileId) }.getOrNull()?.takeIf {
                        // PatchProfile increments the expected revision by one; a later writer is not our read-back.
                        it.id == profileId && it.revision > 0L &&
                            (expectedRevision == 0L || it.revision - 1L == expectedRevision)
                    }
                }
                val affectsActive = isRunningActiveProfile(profileId)
                if (affectsActive) {
                    val status = applyRoutingChangeToActive(profileId)
                    if (status == RoutingApplyStatus.ACTIVE) {
                        showToast(toastStrings.routingReloadedLive())
                    } else if (status == RoutingApplyStatus.PENDING_APPLY) {
                        showToast(toastStrings.routingPendingApply())
                    } else {
                        showToast(toastStrings.routesSaved())
                    }
                } else {
                    if (_state.value.activeProfileId == profileId && !_state.value.isSessionActive) {
                        _state.update { it.copy(routingApplyStatus = RoutingApplyStatus.SAVED) }
                    }
                    showToast(toastStrings.routesSaved())
                }
                emitPersistAck("routes:$profileId", true, routingReadBack)
                if (routingReadBack == null && _state.value.editingRoutesProfile?.id == profileId) {
                    loadProfileDetail(profileId)
                }
            } else {
                val msg = Formatters.sanitizeText(res.exceptionOrNull()?.message)
                if (msg.contains("conflict", ignoreCase = true) ||
                    msg.contains("concurrent", ignoreCase = true) ||
                    msg.contains("expected version", ignoreCase = true) ||
                    msg.contains("revision", ignoreCase = true)
                ) {
                    loadProfileDetail(profileId)
                    showToast(toastStrings.routeConflictError())
                } else {
                    showToast(msg.ifEmpty { "Failed to save routes" })
                }
                emitPersistAck("routes:$profileId", false)
            }
        }
    }

    fun evaluateRoute(profileId: String, host: String, network: String = "tcp", app: String = "") {
        val generation = routeEvalGeneration.incrementAndGet()
        val cleanHost = host.trim()
        if (cleanHost.isEmpty()) {
            _state.update { it.copy(lastRouteEval = null) }
            return
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.evaluateRoute(profileId, network, cleanHost, app) }.getOrNull()
            }
            _state.update { cur ->
                if (generation == routeEvalGeneration.get()) cur.copy(lastRouteEval = res) else cur
            }
        }
    }

    fun evaluateDraftRoute(
        profileId: String,
        routing: RoutingConfigUi,
        host: String,
        network: String = "tcp",
        app: String = "",
    ) {
        val generation = routeEvalGeneration.incrementAndGet()
        val cleanHost = host.trim()
        if (cleanHost.isEmpty()) {
            _state.update { it.copy(lastRouteEval = null, lastActiveRouteEval = null) }
            return
        }
        scope.launch {
            val draftRes = withContext(ioDispatcher) {
                runCatching { gateway.evaluateDraftRoute(profileId, routing, network, cleanHost, app) }.getOrNull()
            }?.copy(policySource = "draft")
            val activeRes = if (_state.value.isSessionActive) {
                withContext(ioDispatcher) {
                    runCatching { gateway.evaluateActiveRoute(network, cleanHost, app) }.getOrNull()
                }
            } else {
                null
            }
            _state.update { cur ->
                if (generation == routeEvalGeneration.get()) {
                    cur.copy(lastRouteEval = draftRes, lastActiveRouteEval = activeRes)
                } else {
                    cur
                }
            }
        }
    }

    // --- Settings, Split Tunneling & Kill Switch ---

    fun setLanguage(language: String) {
        val normalized = BootPreferences.normalizeLanguageCode(language)
        val previous = _state.value.settings.language
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(language = normalized))
        }
        onSyncBootPreferences(_state.value.settings)
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("language", normalized).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
            if (res.isSuccess) {
                if (normalized != previous) {
                    onLanguageChanged(normalized)
                }
            } else {
                _state.update { cur ->
                    if (cur.settings.language == normalized) {
                        cur.copy(settings = cur.settings.copy(language = previous))
                    } else {
                        cur
                    }
                }
                onSyncBootPreferences(_state.value.settings)
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { "Failed to save language" })
            }
        }
    }

    fun setStartOnBoot(enabled: Boolean) {
        val previous = _state.value.settings.startOnBoot
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(startOnBoot = enabled))
        }
        onSyncBootPreferences(_state.value.settings)
        if (enabled && !_state.value.vpnPermissionGranted) {
            requestVpnPermission()
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("autostart", enabled).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
            if (res.isFailure) {
                _state.update { cur ->
                    if (cur.settings.startOnBoot == enabled) {
                        cur.copy(settings = cur.settings.copy(startOnBoot = previous))
                    } else {
                        cur
                    }
                }
                onSyncBootPreferences(_state.value.settings)
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { "Failed to update setting" })
            }
        }
    }

    fun setAutoConnect(enabled: Boolean) {
        val previous = _state.value.settings.autoConnect
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(autoConnect = enabled))
        }
        onSyncBootPreferences(_state.value.settings)
        if (enabled && !_state.value.vpnPermissionGranted) {
            requestVpnPermission()
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("auto_connect", enabled).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
            if (res.isFailure) {
                _state.update { cur ->
                    if (cur.settings.autoConnect == enabled) {
                        cur.copy(settings = cur.settings.copy(autoConnect = previous))
                    } else {
                        cur
                    }
                }
                onSyncBootPreferences(_state.value.settings)
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { "Failed to update setting" })
            }
        }
    }

    fun setOverviewSplitLayout(enabled: Boolean) {
        if (_state.value.overviewSplitLayout == enabled) return
        _state.update { it.copy(overviewSplitLayout = enabled) }
        refreshSnapshot()
    }

    fun setWideSplitPanels(enabled: Boolean) {
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(wideSplitPanels = enabled))
        }
        scope.launch {
            withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("wide_split_panels", enabled).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
        }
    }

    fun setKillSwitch(enabled: Boolean) {
        val previous = _state.value.settings.killSwitch
        if (!enabled) {
            serviceKillSwitchActive = false
        }
        _state.update { cur ->
            cur.copy(
                settings = cur.settings.copy(killSwitch = enabled),
                killSwitchActive = if (!enabled) false else cur.killSwitchActive,
                snapshot = if (!enabled) cur.snapshot.copy(killSwitchActive = false) else cur.snapshot,
            )
        }
        if (!enabled) {
            onDisengageKillSwitchVpn()
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setKillSwitch(enabled) }
            }
            if (res.isFailure) {
                _state.update { cur ->
                    if (cur.settings.killSwitch == enabled) {
                        cur.copy(settings = cur.settings.copy(killSwitch = previous))
                    } else {
                        cur
                    }
                }
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { "Failed to update Kill Switch" })
            }
        }
    }

    fun disengageKillSwitch() {
        serviceKillSwitchActive = false
        onDisengageKillSwitchVpn()
        _state.update { cur ->
            cur.copy(
                killSwitchActive = false,
                snapshot = cur.snapshot.copy(killSwitchActive = false),
            )
        }
        scope.launch {
            withContext(ioDispatcher) {
                runCatching { gateway.disengageKillSwitch() }
            }
            refreshSnapshot()
            showToast(toastStrings.killSwitchDisengaged())
        }
    }

    fun openSystemVpnSettings() {
        onOpenSystemVpnSettings()
    }

    private val splitWriteMutex = Mutex()

    fun saveSplitTunnel(splitTunnel: SplitTunnelUi) = writeSplitTunnel("split") { splitTunnel }

    fun saveSplitEdit(editor: SplitEditor, displayed: SplitTunnelUi, edited: SplitTunnelUi) =
        writeSplitTunnel(editor.ackChannel) { current -> editor.merge(current, displayed, edited) }

    private fun writeSplitTunnel(channel: String, edit: (SplitTunnelUi) -> SplitTunnelUi) {
        scope.launch {
            splitWriteMutex.withLock {
                val res = withContext(ioDispatcher) {
                    runCatching {
                        val previous = gateway.readSplitTunnelForEdit()
                        val next = edit(previous)
                        fun cleaned(entries: List<String>) = entries.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
                        val stored = next.copy(domains = cleaned(next.domains), cidrs = cleaned(next.cidrs), apps = cleaned(next.apps))
                        gateway.setSplitTunnel(stored)
                        previous to stored
                    }
                }
                res.onSuccess { (previous, stored) ->
                    _state.update { cur -> cur.copy(settings = cur.settings.copy(splitTunnel = stored)) }
                    when (ActiveVpnApplyPolicy.splitTunnelAction(previous, stored)) {
                        ActiveVpnApplyPolicy.TunnelAction.RECONNECT -> applyTunnelChangeToActive()
                        ActiveVpnApplyPolicy.TunnelAction.RELOAD_ROUTING -> applyRoutingChangeToActive(null)
                        ActiveVpnApplyPolicy.TunnelAction.NONE -> Unit
                    }
                    showToast(toastStrings.splitTunnelSaved())
                    emitPersistAck(channel, true)
                }.onFailure { error ->
                    showToast(Formatters.sanitizeText(error.message).ifEmpty { "Invalid split tunnel rules" })
                    emitPersistAck(channel, false)
                }
            }
        }
    }

    fun setMtu(value: Int) {
        if (!MtuRules.isValid(value)) {
            showToast(toastStrings.mtuInvalid())
            return
        }
        val previous = _state.value.settings.mtu
        if (value == previous) return
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(mtu = value))
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    gateway.updateSettingsPatch(JSONObject().put("mtu", value).toString())
                }
            }
            if (res.isSuccess) {
                applyTunnelChangeToActive()
                showToast(toastStrings.mtuSaved())
                emitPersistAck("mtu", true)
            } else {
                _state.update { cur ->
                    if (cur.settings.mtu == value) {
                        cur.copy(settings = cur.settings.copy(mtu = previous))
                    } else {
                        cur
                    }
                }
                showToast(
                    Formatters.sanitizeText(res.exceptionOrNull()?.message)
                        .ifEmpty { toastStrings.mtuSaveFailed() }
                )
                emitPersistAck("mtu", false)
            }
        }
    }

    fun refreshInstalledApps() {
        if (!claimUiOperation(
                pending = { it.loadingInstalledApps },
                begin = { it.copy(loadingInstalledApps = true, installedAppsLoadFailed = false) },
            )
        ) return
        scope.launch {
            val apps = withContext(ioDispatcher) { runCatching { onLoadInstalledApps() }.getOrNull() }
            _state.update { cur ->
                cur.copy(
                    installedApps = apps ?: cur.installedApps,
                    loadingInstalledApps = false,
                    installedAppsCatalogKnown = apps != null || cur.installedAppsCatalogKnown,
                    installedAppsLoadFailed = apps == null,
                )
            }
        }
    }

    // --- Subscriptions ---

    fun addSubscription(name: String, url: String, autoUpdate: Boolean, intervalHours: Int) {
        val cleanUrl = url.trim()
        if (cleanUrl.isEmpty()) return
        if (!claimUiOperation(
                pending = { it.subscriptionsState.adding },
                begin = { it.copy(subscriptionsState = it.subscriptionsState.copy(adding = true, error = "")) },
            )
        ) return
        scope.launch {
            val op = withContext(ioDispatcher) {
                runCatching { gateway.addSubscription(name.trim(), cleanUrl, autoUpdate, intervalHours) }
                    .getOrElse { SubscriptionOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            // The add operation can register a source successfully before its first sync fails.
            // A returned subscription identity is a persistence receipt, independent of list refresh.
            val receipt = op.subscription?.takeIf { it.id.isNotBlank() }
            val registered = op.ok || receipt != null
            val refreshedSubs = withContext(ioDispatcher) { runCatching { gateway.listSubscriptions() }.getOrNull() }
            val profiles = withContext(ioDispatcher) { runCatching { gateway.listProfiles() }.getOrDefault(_state.value.profiles) }
            val servers = withContext(ioDispatcher) { runCatching { gateway.listServers() }.getOrDefault(_state.value.serversLibrary) }
            _state.update { cur ->
                val subs = refreshedSubs ?: cur.subscriptionsState.items
                val visibleSubs = if (receipt != null && subs.none { it.id == receipt.id }) subs + receipt else subs
                cur.copy(
                    profiles = profiles,
                    serversLibrary = servers,
                    activeProfileId = cur.activeProfileId ?: profiles.firstOrNull()?.id,
                    subscriptionsState = cur.subscriptionsState.copy(
                        items = visibleSubs,
                        adding = false,
                        error = if (op.ok) "" else op.error,
                        lastSyncDiff = if (op.ok) op.sync else cur.subscriptionsState.lastSyncDiff,
                    ),
                )
            }
            emitPersistAck("subscription:add", registered)
            if (op.ok) {
                showToast(toastStrings.subscriptionAdded())
            } else if (registered) {
                showToast("${toastStrings.subscriptionAdded()}. ${op.error.ifEmpty { toastStrings.subscriptionUpdateFailed() }}")
            } else {
                showToast(op.error.ifEmpty { toastStrings.subscriptionUpdateFailed() })
            }
        }
    }

    fun updateSubscription(id: String) {
        if (id in _state.value.subscriptionsState.updatingIds) return
        _state.update { cur ->
            cur.copy(
                subscriptionsState = cur.subscriptionsState.copy(
                    updatingIds = cur.subscriptionsState.updatingIds + id,
                    error = "",
                )
            )
        }
        scope.launch {
            val op = withContext(ioDispatcher) {
                runCatching { gateway.updateSubscription(id) }
                    .getOrElse { SubscriptionOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            val subs = withContext(ioDispatcher) { runCatching { gateway.listSubscriptions() }.getOrDefault(_state.value.subscriptionsState.items) }
            val profiles = withContext(ioDispatcher) { runCatching { gateway.listProfiles() }.getOrDefault(_state.value.profiles) }
            val servers = withContext(ioDispatcher) { runCatching { gateway.listServers() }.getOrDefault(_state.value.serversLibrary) }
            _state.update { cur ->
                cur.copy(
                    profiles = profiles,
                    serversLibrary = servers,
                    subscriptionsState = cur.subscriptionsState.copy(
                        items = subs,
                        updatingIds = cur.subscriptionsState.updatingIds - id,
                        error = if (op.ok) "" else op.error,
                        lastSyncDiff = if (op.ok) op.sync else cur.subscriptionsState.lastSyncDiff,
                    ),
                )
            }
            if (op.ok) {
                val changedCount = op.sync?.let { s -> s.changed.takeIf { it > 0 } ?: s.updated } ?: 0
                val runningId = activeRunningProfileId()
                if (runningId != null && changedCount > 0 && op.sync?.profileIds?.contains(runningId) == true) {
                    applyTunnelChangeToActive()
                }
                showToast(toastStrings.subscriptionUpdated())
            } else {
                showToast(op.error.ifEmpty { toastStrings.subscriptionUpdateFailed() })
            }
        }
    }

    fun updateAllSubscriptions() {
        if (_state.value.subscriptionsState.updatingAll) return
        _state.update { cur ->
            cur.copy(subscriptionsState = cur.subscriptionsState.copy(updatingAll = true, error = ""))
        }
        scope.launch {
            val op = withContext(ioDispatcher) {
                runCatching { gateway.updateAllSubscriptions() }
                    .getOrElse { SubscriptionOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            val subs = withContext(ioDispatcher) { runCatching { gateway.listSubscriptions() }.getOrDefault(_state.value.subscriptionsState.items) }
            val profiles = withContext(ioDispatcher) { runCatching { gateway.listProfiles() }.getOrDefault(_state.value.profiles) }
            val servers = withContext(ioDispatcher) { runCatching { gateway.listServers() }.getOrDefault(_state.value.serversLibrary) }
            _state.update { cur ->
                cur.copy(
                    profiles = profiles,
                    serversLibrary = servers,
                    subscriptionsState = cur.subscriptionsState.copy(
                        items = subs,
                        updatingAll = false,
                        error = if (op.ok) "" else op.error,
                        lastSyncDiff = if (op.ok) op.sync else cur.subscriptionsState.lastSyncDiff,
                    ),
                )
            }
            if (op.ok) {
                val changedCount = op.sync?.let { s -> s.changed.takeIf { it > 0 } ?: s.updated } ?: 0
                val runningId = activeRunningProfileId()
                if (runningId != null && changedCount > 0 && op.sync?.profileIds?.contains(runningId) == true) {
                    applyTunnelChangeToActive()
                }
                showToast(toastStrings.subscriptionUpdated())
            } else {
                showToast(op.error.ifEmpty { toastStrings.subscriptionUpdateFailed() })
            }
        }
    }

    fun toggleSubscriptionAutoUpdate(id: String, enabled: Boolean) {
        _state.update { cur ->
            cur.copy(
                subscriptionsState = cur.subscriptionsState.copy(
                    items = cur.subscriptionsState.items.map {
                        if (it.id == id) it.copy(autoUpdate = enabled) else it
                    }
                )
            )
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.setSubscriptionAutoUpdate(id, enabled) }
            }
            if (res.isFailure) {
                refreshAll()
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { "Failed to update subscription" })
            }
        }
    }

    fun removeSubscription(id: String, deleteProfiles: Boolean) {
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.removeSubscription(id, deleteProfiles) }
            }
            if (res.isSuccess) {
                refreshAll()
                showToast(toastStrings.subscriptionRemoved())
            } else {
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { toastStrings.deleteFailed() })
            }
        }
    }

    // --- Auto-Updater ---

    fun setAutoUpdateCheck(enabled: Boolean) {
        val previous = _state.value.settings.autoUpdateCheck
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(autoUpdateCheck = enabled))
        }
        if (!enabled) dismissUpdateNotice()
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("auto_update_check", enabled).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
            if (res.isFailure) {
                _state.update { cur ->
                    if (cur.settings.autoUpdateCheck == enabled) {
                        cur.copy(settings = cur.settings.copy(autoUpdateCheck = previous))
                    } else {
                        cur
                    }
                }
            }
        }
    }

    fun checkForUpdate(silent: Boolean = false) {
        if (_state.value.updateState.checking) return
        val currentVersion = _state.value.updateState.currentVersion
        _state.update { cur ->
            cur.copy(updateState = cur.updateState.copy(checking = true, error = ""))
        }
        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.checkForUpdate(currentVersion) }
                    .getOrElse { UpdateCheckCallResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            _state.update { cur ->
                val newReleaseVersion = res.release?.version?.trim()
                val oldReleaseVersion = cur.updateState.release?.version?.trim()
                val releaseChanged = res.ok && newReleaseVersion != oldReleaseVersion
                cur.copy(
                    updateState = cur.updateState.copy(
                        checking = false,
                        checkedOnce = true,
                        release = if (res.ok) res.release else cur.updateState.release,
                        error = if (res.ok) "" else res.error,
                        downloadedApkPath = if (releaseChanged) null else cur.updateState.downloadedApkPath,
                        downloadProgress = if (releaseChanged) 0f else cur.updateState.downloadProgress,
                    ),
                )
            }
            if (res.ok) {
                reconcileUpdateNotice()
                if (silent) {
                    val cur = _state.value
                    maybeShowUpdateNotice(
                        release = cur.updateState.release,
                        autoUpdateCheck = cur.settings.autoUpdateCheck,
                        skippedVersion = cur.settings.skippedVersion,
                    )
                }
            }
            if (!silent) {
                when {
                    !res.ok -> showToast(toastStrings.updateCheckFailed(res.error.ifEmpty { "error" }))
                    res.release?.updateAvailable == true -> showToast("v${res.release.version.removePrefix("v")}")
                    else -> showToast(toastStrings.upToDate())
                }
            }
        }
    }

    private fun maybeShowUpdateNotice(
        release: ReleaseInfoUi?,
        autoUpdateCheck: Boolean,
        skippedVersion: String,
    ) {
        val version = UpdateNoticePolicy.eligibleVersion(
            release = release,
            skippedVersion = skippedVersion,
            autoUpdateCheck = autoUpdateCheck,
            notifiedVersions = notifiedUpdateVersions,
        ) ?: return
        notifiedUpdateVersions.add(version)
        updateNoticeJob?.cancel()
        val notice = UpdateNoticeUi(version = version)
        _state.update { cur -> cur.copy(updateNotice = notice) }
        updateNoticeJob = scope.launch {
            delay(UpdateNoticePolicy.HoldMillis)
            _state.update { cur ->
                if (cur.updateNotice?.version == version) cur.copy(updateNotice = null) else cur
            }
            updateNoticeJob = null
        }
    }

    private fun reconcileUpdateNotice() {
        val cur = _state.value
        val notice = cur.updateNotice ?: return
        val release = cur.updateState.release
        val valid = cur.settings.autoUpdateCheck &&
            !UpdateNoticePolicy.sameVersion(cur.settings.skippedVersion, notice.version) &&
            release != null &&
            release.updateAvailable &&
            UpdateNoticePolicy.sameVersion(release.version, notice.version)
        if (!valid) dismissUpdateNotice(notice.version)
    }

    private fun dismissUpdateNotice(version: String? = null) {
        if (version == null) {
            updateNoticeJob?.cancel()
            updateNoticeJob = null
            _state.update { cur -> if (cur.updateNotice != null) cur.copy(updateNotice = null) else cur }
            return
        }
        val activeVersion = _state.value.updateNotice?.version ?: return
        if (!UpdateNoticePolicy.sameVersion(activeVersion, version)) return
        updateNoticeJob?.cancel()
        updateNoticeJob = null
        _state.update { cur ->
            if (cur.updateNotice != null && UpdateNoticePolicy.sameVersion(cur.updateNotice.version, version)) {
                cur.copy(updateNotice = null)
            } else {
                cur
            }
        }
    }

    fun downloadUpdate() {
        val curUpdate = _state.value.updateState
        if (curUpdate.downloading) return
        val rel = curUpdate.release ?: return
        if (!rel.updateAvailable || rel.rawJson.isEmpty()) return
        val destDir = updateDownloadDirProvider()
        if (destDir.isEmpty()) {
            dismissUpdateNotice(rel.version.trim())
            showToast("Download directory unavailable")
            return
        }

        val releaseVersion = rel.version.trim()
        if (_state.value.updateNotice?.version == releaseVersion) {
            updateNoticeJob?.cancel()
            updateNoticeJob = null
        }

        _state.update { cur ->
            cur.copy(
                updateState = cur.updateState.copy(
                    downloading = true,
                    downloadProgress = 0f,
                    downloadedApkPath = null,
                    error = "",
                )
            )
        }

        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.downloadUpdate(rel.rawJson, destDir) }
                    .getOrElse { UpdateDownloadCallResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            }
            _state.update { cur ->
                cur.copy(
                    updateState = cur.updateState.copy(
                        downloading = false,
                        downloadProgress = if (res.ok) 1f else 0f,
                        downloadedApkPath = if (res.ok) res.path else null,
                        error = if (res.ok) "" else res.error,
                    )
                )
            }
            dismissUpdateNotice(releaseVersion)
            if (res.ok && res.path.isNotEmpty()) {
                showToast(toastStrings.updateDownloaded())
                onInstallApk(res.path)
            } else {
                showToast(toastStrings.updateDownloadFailed(res.error.ifEmpty { "error" }))
            }
        }
    }

    fun installUpdateFromNotice() {
        val notice = _state.value.updateNotice ?: return
        val cur = _state.value
        val rel = cur.updateState.release
        if (rel == null || !rel.updateAvailable || rel.version.trim() != notice.version) {
            dismissUpdateNotice(notice.version)
            return
        }
        if (cur.updateState.downloading) return
        val downloaded = cur.updateState.downloadedApkPath
        if (!downloaded.isNullOrBlank()) {
            dismissUpdateNotice(notice.version)
            onInstallApk(downloaded)
            return
        }
        if (rel.rawJson.isEmpty()) {
            dismissUpdateNotice(notice.version)
            return
        }
        updateNoticeJob?.cancel()
        updateNoticeJob = null
        downloadUpdate()
    }

    fun installDownloadedApk() {
        val path = _state.value.updateState.downloadedApkPath ?: return
        onInstallApk(path)
    }

    fun skipUpdateVersion(version: String) {
        val trimmed = version.trim()
        dismissUpdateNotice(trimmed)
        _state.update { cur ->
            cur.copy(settings = cur.settings.copy(skippedVersion = trimmed))
        }
        scope.launch {
            withContext(ioDispatcher) {
                runCatching {
                    val patch = JSONObject().put("skipped_version", trimmed).toString()
                    gateway.updateSettingsPatch(patch)
                }
            }
        }
    }

    fun buildSettingsActions(): SettingsActions = SettingsActions(
        onSelectTab = ::selectSettingsTab,
        onSetLanguage = ::setLanguage,
        onSetStartOnBoot = ::setStartOnBoot,
        onSetAutoConnect = ::setAutoConnect,
        onSetKillSwitch = ::setKillSwitch,
        onDisengageKillSwitch = ::disengageKillSwitch,
        onOpenSystemVpnSettings = ::openSystemVpnSettings,
        onRequestVpnPermission = ::requestVpnPermission,
        onSaveSplitTunnel = ::saveSplitTunnel,
        onRefreshInstalledApps = ::refreshInstalledApps,
        onAddSubscription = ::addSubscription,
        onUpdateSubscription = ::updateSubscription,
        onUpdateAllSubscriptions = ::updateAllSubscriptions,
        onToggleSubscriptionAutoUpdate = ::toggleSubscriptionAutoUpdate,
        onRemoveSubscription = ::removeSubscription,
        onSetAutoUpdateCheck = ::setAutoUpdateCheck,
        onCheckForUpdate = { checkForUpdate(silent = false) },
        onDownloadUpdate = ::downloadUpdate,
        onInstallDownloadedApk = ::installDownloadedApk,
        onSkipUpdateVersion = ::skipUpdateVersion,
        onSetTheme = ::setTheme,
        onSetWideSplitPanels = ::setWideSplitPanels,
        onRetryStorage = ::retrySecureStorage,
        onInstallUpdateNotice = ::installUpdateFromNotice,
        onSetMtu = ::setMtu,
    )

    // --- Profile & Server Import ---

    /**
     * Accepts raw profile/server bytes from editor, clipboard, or SAF file picker
     * into the private write-only buffer and runs immediate offline validation + preview.
     * Raw bytes are NEVER copied into ClientUiState.
     */
    fun stageImportBytes(raw: ByteArray, fromClipboard: Boolean, debounceMs: Long = 0L) {
        if (_state.value.importState.importing) return
        importGeneration++
        val myGen = importGeneration
        val mySession = importSessionId
        importPreviewJob?.cancel()
        clearImportBufferOnly()
        if (raw.isEmpty()) {
            _state.update { it.copy(importState = ImportUiState()) }
            return
        }
        val copy = raw.copyOf()
        importBuffer = copy
        val summary = Formatters.summarizeImportBuffer(copy)

        _state.update { cur ->
            cur.copy(
                importState = cur.importState.copy(
                    hasBuffer = true,
                    summary = summary,
                    fromClipboard = fromClipboard,
                    pendingMemoryOnlyConfirm = cur.snapshot.inMemoryOnly,
                    validation = null,
                    preview = null,
                    previewLoading = true,
                    requiresExternalAck = false,
                    externalAckChecked = false,
                )
            )
        }

        val validateCopy = copy.copyOf()
        importPreviewJob = scope.launch {
            try {
                if (debounceMs > 0L) {
                    delay(debounceMs)
                }
                if (myGen != importGeneration || mySession != importSessionId) return@launch

                // Fast syntax preview first so the user sees immediate feedback even on large libraries (U2).
                val syntaxPreview = withContext(ioDispatcher) {
                    runCatching { gateway.previewImportSyntax(validateCopy, allowExternal = false) }.getOrNull()
                }
                if (myGen != importGeneration || mySession != importSessionId) return@launch
                if (syntaxPreview != null) {
                    _state.update { cur ->
                        if (!cur.importState.hasBuffer || myGen != importGeneration || mySession != importSessionId) return@update cur
                        cur.copy(importState = cur.importState.copy(preview = syntaxPreview))
                    }
                }

                val strict = withContext(ioDispatcher) {
                    runCatching { gateway.validateProfile(validateCopy, allowExternal = false) }
                        .getOrElse { ValidationResultUi(valid = false, code = "invalid_config", message = Formatters.sanitizeText(it.message)) }
                }
                if (myGen != importGeneration || mySession != importSessionId) return@launch
                val preview = withContext(ioDispatcher) {
                    runCatching { gateway.previewImport(validateCopy, allowExternal = strict.code == "external_listen") }.getOrNull()
                } ?: syntaxPreview
                if (myGen != importGeneration || mySession != importSessionId) return@launch

                if (strict.code == "external_listen") {
                    val relaxed = withContext(ioDispatcher) {
                        runCatching { gateway.validateProfile(validateCopy, allowExternal = true) }.getOrNull()
                    }
                    if (myGen != importGeneration || mySession != importSessionId) return@launch
                    val listenAddr = relaxed?.socks5?.ifEmpty { relaxed.http } ?: ""
                    val noAuth = relaxed != null && !relaxed.hasAuth
                    _state.update { cur ->
                        if (!cur.importState.hasBuffer || myGen != importGeneration || mySession != importSessionId) return@update cur
                        cur.copy(
                            importState = cur.importState.copy(
                                validation = strict,
                                preview = preview,
                                previewLoading = false,
                                requiresExternalAck = relaxed?.valid == true,
                                externalListenAddress = listenAddr,
                                externalWithoutAuth = noAuth,
                                externalAckChecked = false,
                            )
                        )
                    }
                } else {
                    _state.update { cur ->
                        if (!cur.importState.hasBuffer || myGen != importGeneration || mySession != importSessionId) return@update cur
                        cur.copy(
                            importState = cur.importState.copy(
                                validation = strict,
                                preview = preview,
                                previewLoading = false,
                                requiresExternalAck = false,
                                externalListenAddress = "",
                                externalWithoutAuth = false,
                                externalAckChecked = false,
                            )
                        )
                    }
                }
            } finally {
                Arrays.fill(validateCopy, 0.toByte())
            }
        }
    }

    fun setCreateProfileForSingle(create: Boolean) {
        _state.update { cur ->
            cur.copy(importState = cur.importState.copy(createProfileForSingle = create))
        }
    }

    fun setMultiImportMode(mode: ImportModeChoice) {
        _state.update { cur ->
            cur.copy(importState = cur.importState.copy(multiMode = mode))
        }
    }

    fun setExternalAckChecked(checked: Boolean) {
        if (_state.value.importState.importing) return
        _state.update { cur ->
            cur.copy(importState = cur.importState.copy(externalAckChecked = checked))
        }
    }

    fun confirmMemoryOnlyImport() {
        if (_state.value.importState.importing) return
        _state.update { cur ->
            cur.copy(importState = cur.importState.copy(pendingMemoryOnlyConfirm = false))
        }
    }

    fun clearImport() {
        importSessionId++
        importGeneration++
        importPreviewJob?.cancel()
        importPreviewJob = null
        clearImportBufferOnly()
        _state.update { it.copy(importState = ImportUiState()) }
    }

    fun commitImport() {
        val buf = importBuffer ?: return
        val impState = _state.value.importState
        if (impState.importing || !impState.canImport || impState.pendingMemoryOnlyConfirm) return
        val allowExternal = impState.requiresExternalAck && impState.externalAckChecked
        val wasClipboard = impState.fromClipboard
        val mySession = importSessionId
        val commitCopy = buf.copyOf()

        val summary = impState.summary
        val effectiveMode = when {
            summary?.format == "json" -> ImportModeChoice.SINGLE_PROFILE
            summary != null && summary.count > 1 -> impState.multiMode
            impState.createProfileForSingle -> ImportModeChoice.SINGLE_PROFILE
            else -> ImportModeChoice.LIBRARY_ONLY
        }

        _state.update { it.copy(importState = it.importState.copy(importing = true)) }

        scope.launch {
            val result = try {
                withContext(ioDispatcher) {
                    if (effectiveMode == ImportModeChoice.SINGLE_PROFILE && (summary?.count ?: 1) <= 1) {
                        val single = runCatching { gateway.importProfile("", commitCopy, allowExternal) }
                            .getOrElse { ImportCallResult(ok = false, error = Formatters.sanitizeText(it.message)) }
                        MultiImportCallResult(
                            ok = single.ok,
                            profiles = listOfNotNull(single.profile),
                            addedServers = single.profile?.serverCount ?: 0,
                            code = single.code,
                            field = single.field,
                            error = single.error,
                        )
                    } else {
                        runCatching { gateway.importWithMode("", commitCopy, effectiveMode, allowExternal) }
                            .getOrElse { MultiImportCallResult(ok = false, error = Formatters.sanitizeText(it.message)) }
                    }
                }
            } finally {
                Arrays.fill(commitCopy, 0.toByte())
            }

            if (result.ok) {
                val stillActive = mySession == importSessionId
                if (stillActive) {
                    importGeneration++
                    clearImportBufferOnly()
                }
                if (wasClipboard) {
                    onClearClipboard()
                }
                val primaryProfile = result.profiles.firstOrNull()
                if (stillActive && primaryProfile != null) {
                    withContext(ioDispatcher) {
                        runCatching { gateway.setSelectedProfile(primaryProfile.id) }
                    }
                }
                val profiles = withContext(ioDispatcher) { runCatching { gateway.listProfiles() }.getOrDefault(emptyList()) }
                val servers = withContext(ioDispatcher) { runCatching { gateway.listServers() }.getOrDefault(emptyList()) }
                val snap = withContext(ioDispatcher) { runCatching { gateway.snapshot() }.getOrDefault(_state.value.snapshot) }
                _state.update { cur ->
                    if (mySession != importSessionId) {
                        // User left Add Server mid-save (U2): refresh library without switching active profile or clobbering a new draft.
                        cur.copy(
                            profiles = profiles,
                            serversLibrary = servers,
                            snapshot = snap,
                            banner = computeBanner(snap, cur.banner),
                        )
                    } else {
                        val nextActiveId = primaryProfile?.id ?: cur.activeProfileId ?: profiles.firstOrNull()?.id
                        cur.copy(
                            profiles = profiles,
                            serversLibrary = servers,
                            activeProfileId = nextActiveId,
                            settings = cur.settings.copy(selectedProfileId = nextActiveId ?: ""),
                            snapshot = snap,
                            banner = computeBanner(snap, cur.banner),
                            importState = ImportUiState(),
                        )
                    }
                }
                if (mySession == importSessionId) {
                    onSyncBootPreferences(_state.value.settings)
                    val toastName = primaryProfile?.name ?: "${result.addedServers}"
                    val toast = if (wasClipboard) {
                        toastStrings.importedClipboardCleared(toastName)
                    } else {
                        toastStrings.imported(toastName)
                    }
                    showToast(toast)
                }
            } else {
                if (mySession != importSessionId) return@launch
                _state.update { cur ->
                    cur.copy(
                        importState = cur.importState.copy(
                            importing = false,
                            validation = ValidationResultUi(
                                valid = false,
                                code = result.code,
                                field = result.field,
                                message = result.error,
                            ),
                        )
                    )
                }
            }
        }
    }

    fun renameProfile(id: String, newName: String) {
        val clean = Formatters.sanitizeText(newName).trim()
        if (clean.isEmpty()) return
        scope.launch {
            val ok = withContext(ioDispatcher) {
                runCatching { gateway.renameProfile(id, clean) }.isSuccess
            }
            if (ok) {
                refreshAll()
            } else {
                showToast(toastStrings.renameFailed())
            }
        }
    }

    fun deleteProfile(id: String) {
        val cur = _state.value
        if (cur.isSessionActive && cur.snapshot.profileId == id) {
            showToast(toastStrings.disconnectToDelete())
            return
        }
        scope.launch {
            val res = withContext(ioDispatcher) { runCatching { gateway.deleteProfile(id) } }
            if (res.isSuccess) {
                refreshAll()
                showToast(toastStrings.profileDeleted())
            } else {
                showToast(Formatters.sanitizeText(res.exceptionOrNull()?.message).ifEmpty { toastStrings.deleteFailed() })
            }
        }
    }

    fun retrySecureStorage() {
        scope.launch {
            val recovered = withContext(ioDispatcher) { runCatching { gateway.retrySecureStorage() }.getOrDefault(false) }
            refreshAll()
            if (recovered) {
                showToast(toastStrings.storageActive())
            } else {
                showToast(toastStrings.storageStillUnavailable())
            }
        }
    }

    fun selectDiagnoseServer(index: Int) {
        _state.update { cur ->
            cur.copy(diagnosticsState = cur.diagnosticsState.copy(selectedServerIndex = index))
        }
    }

    fun probeServer(serverIndex: Int) {
        val profileId = _state.value.activeProfile?.id ?: return
        if (serverIndex in _state.value.diagnosticsState.probingIndices) return

        _state.update { cur ->
            cur.copy(
                diagnosticsState = cur.diagnosticsState.copy(
                    probingIndices = cur.diagnosticsState.probingIndices + serverIndex
                ),
            )
        }

        scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching { gateway.probe(profileId, serverIndex) }
                    .getOrElse { ProbeResultUi(serverIndex, "", false, 0L, Formatters.sanitizeText(it.message)) }
            }
            _state.update { cur ->
                cur.copy(
                    diagnosticsState = cur.diagnosticsState.copy(
                        probingIndices = cur.diagnosticsState.probingIndices - serverIndex,
                        probeResults = cur.diagnosticsState.probeResults + (serverIndex to res),
                    )
                )
            }
            refreshSnapshot()
        }
    }

    fun runOrCancelDiagnose() {
        val diag = _state.value.diagnosticsState
        if (diag.diagnoseRunning) {
            cancelDiagnose()
            return
        }
        val profile = _state.value.activeProfile ?: return
        val serverIndex = diag.selectedServerIndex.coerceIn(0, (profile.serverCount - 1).coerceAtLeast(0))
        val generation = diagnoseGeneration.incrementAndGet()
        diagnoseJob?.cancel()

        _state.update { cur ->
            cur.copy(
                diagnosticsState = cur.diagnosticsState.copy(
                    diagnoseRunning = true,
                    diagnoseCancelling = false,
                    diagnoseStep = 0,
                    diagnoseTotal = DIAGNOSE_TOTAL_STAGES,
                    diagnoseStepLabel = "",
                    diagnoseReport = "",
                    diagnoseStages = emptyList(),
                    diagnoseResult = null,
                    diagnoseCancelled = false,
                    diagnosePassed = null,
                ),
            )
        }

        diagnoseJob = scope.launch {
            val res = withContext(ioDispatcher) {
                runCatching {
                    gateway.diagnose(profile.id, serverIndex) { step, total, label ->
                        if (generation != diagnoseGeneration.get()) return@diagnose
                        val clean = Formatters.sanitizeText(label).trim()
                        if (clean.isEmpty()) return@diagnose
                        _state.update { cur ->
                            if (generation != diagnoseGeneration.get()) return@update cur
                            val safeTotal = if (total > 0) total else cur.diagnosticsState.diagnoseTotal
                            val safeStep = step.coerceIn(0, safeTotal.coerceAtLeast(0))
                            val stages = (cur.diagnosticsState.diagnoseStages + clean).takeLast(DIAGNOSE_MAX_STAGES)
                            cur.copy(
                                diagnosticsState = cur.diagnosticsState.copy(
                                    diagnoseStep = safeStep,
                                    diagnoseTotal = safeTotal,
                                    diagnoseStepLabel = clean,
                                    diagnoseStages = stages,
                                )
                            )
                        }
                    }
                }.getOrElse {
                    DiagnoseResultUi(
                        serverIndex = serverIndex,
                        serverName = Formatters.sanitizeText(
                            profile.serverNames.getOrElse(serverIndex) { "server-${serverIndex + 1}" }
                        ),
                        connected = false,
                        handshakeMs = 0L,
                        throughputMibS = 0.0,
                        report = "",
                        error = Formatters.sanitizeText(it.message).ifEmpty { "diagnostics failed" },
                    )
                }
            }
            if (generation != diagnoseGeneration.get()) return@launch

            val curSnap = _state.value.snapshot
            val reportText = buildSanitizedReport(
                version = _state.value.versionLabel,
                abi = _state.value.abiLabel,
                sessionId = curSnap.sessionId,
                res = res,
            )
            _state.update { cur ->
                if (generation != diagnoseGeneration.get()) return@update cur
                cur.copy(
                    diagnosticsState = cur.diagnosticsState.copy(
                        diagnoseRunning = false,
                        diagnoseCancelling = false,
                        diagnoseStep = if (res.cancelled) cur.diagnosticsState.diagnoseStep else cur.diagnosticsState.diagnoseTotal,
                        diagnoseStepLabel = if (res.cancelled) "cancelled" else "done",
                        diagnoseReport = reportText,
                        diagnosePassed = if (res.cancelled) null else res.connected,
                        diagnoseCancelled = res.cancelled,
                        diagnoseResult = res,
                    )
                )
            }
            refreshSnapshot()
        }
    }

    fun cancelDiagnose() {
        val wasRunning = _state.value.diagnosticsState.diagnoseRunning
        if (wasRunning) {
            _state.update { cur ->
                if (cur.diagnosticsState.diagnoseRunning && !cur.diagnosticsState.diagnoseCancelling) {
                    cur.copy(diagnosticsState = cur.diagnosticsState.copy(diagnoseCancelling = true))
                } else {
                    cur
                }
            }
        }
        scope.launch(ioDispatcher) {
            runCatching { gateway.cancelDiagnose() }
        }
    }

    // --- Diagnostics Tabs, Filtered Logs & Redacted Bundle Export ---

    fun selectDiagnosticsTab(tab: DiagnosticsTab) {
        _state.update { it.copy(activeDiagnosticsTab = tab) }
        if (tab == DiagnosticsTab.LOGS) {
            refreshLogs()
        }
    }

    fun setLogLevelFilter(level: String) {
        val normalized = when (level.trim().lowercase()) {
            "debug", "dbg" -> "debug"
            "info" -> "info"
            "warn", "warning" -> "warn"
            "error", "err" -> "error"
            else -> ""
        }
        _state.update { it.copy(logLevelFilter = normalized) }
        refreshLogs()
    }

    fun setLogQuery(query: String) {
        _state.update { it.copy(logQuery = query) }
        refreshLogs()
    }

    fun refreshLogs() {
        val level = _state.value.logLevelFilter
        val query = _state.value.logQuery
        val logEpoch = logsClearGeneration.get()
        scope.launch {
            val entries = withContext(ioDispatcher) {
                runCatching { gateway.getLogs(level, query) }.getOrNull()
            } ?: return@launch
            _state.update { cur ->
                if (logEpoch == logsClearGeneration.get() && cur.logLevelFilter == level && cur.logQuery == query) {
                    cur.copy(logs = entries)
                } else {
                    cur
                }
            }
        }
    }

    fun clearLogs() {
        scope.launch {
            val cleared = withContext(ioDispatcher) { runCatching { gateway.clearLogs() }.isSuccess }
            if (!cleared) {
                showToast(toastStrings.logsClearFailed())
                return@launch
            }
            logsClearGeneration.incrementAndGet()
            _state.update {
                it.copy(logs = emptyList())
            }
            showToast(toastStrings.logsCleared())
        }
    }

    fun copyFilteredLogs() {
        val entries = _state.value.logs
        if (entries.isEmpty()) return
        val formatted = entries.joinToString("\n") { e ->
            val timeShort = e.time.substringAfter('T').substringBefore('Z').take(8).ifEmpty { e.time }
            val lvl = e.level.uppercase().padEnd(5)
            Formatters.sanitizeText("$timeShort [$lvl] ${e.component}: ${e.message}")
        }
        onCopyLogsText(formatted)
        showToast(toastStrings.logsCopied())
    }

    fun exportDiagnosticBundle() {
        if (_state.value.exportingBundle) return // U4 single-flight guard
        val diagText = _state.value.diagnosticsState.diagnoseReport
        _state.update { it.copy(exportingBundle = true, exportBundleError = null) }
        scope.launch {
            val bundle = withContext(ioDispatcher) {
                runCatching { gateway.exportDiagnosticBundle(diagText) }.getOrDefault("")
            }
            val trimmed = bundle.trim()
            val hasError = trimmed.isEmpty() || (trimmed.startsWith("{\"error\"") && !trimmed.contains("\"schema_version\""))
            if (hasError) {
                pendingExportBundleJson = null
                val msg = toastStrings.bundleExportFailed()
                _state.update { it.copy(exportingBundle = false, exportBundleError = msg) }
                showToast(msg)
                return@launch
            }
            val sanitized = Formatters.sanitizeText(trimmed)
            val saveRequester = onRequestSaveDiagnosticBundle
            if (saveRequester != null) {
                pendingExportBundleJson = sanitized
                saveRequester.invoke(Formatters.diagnosticBundleFileName())
            } else {
                _state.update { it.copy(exportingBundle = false, exportBundleError = null) }
                onShareDiagnosticBundle(sanitized)
            }
        }
    }

    fun shareDiagnosticBundle() {
        if (_state.value.exportingBundle) return
        val diagText = _state.value.diagnosticsState.diagnoseReport
        _state.update { it.copy(exportingBundle = true, exportBundleError = null) }
        scope.launch {
            val bundle = withContext(ioDispatcher) {
                runCatching { gateway.exportDiagnosticBundle(diagText) }.getOrDefault("")
            }
            val trimmed = bundle.trim()
            val hasError = trimmed.isEmpty() || (trimmed.startsWith("{\"error\"") && !trimmed.contains("\"schema_version\""))
            _state.update { it.copy(exportingBundle = false) }
            if (hasError) {
                showToast(toastStrings.bundleExportFailed())
            } else {
                onShareDiagnosticBundle(Formatters.sanitizeText(trimmed))
            }
        }
    }

    fun takePendingExportBundleJson(): String? {
        val payload = pendingExportBundleJson
        pendingExportBundleJson = null
        return payload
    }

    fun onDiagnosticBundleSaved() {
        pendingExportBundleJson = null
        _state.update { it.copy(exportingBundle = false, exportBundleError = null) }
        showToast(toastStrings.bundleExportSaved())
    }

    fun onDiagnosticBundleSaveCancelled() {
        pendingExportBundleJson = null
        _state.update { it.copy(exportingBundle = false, exportBundleError = null) }
    }

    fun onDiagnosticBundleSaveFailed(reason: String) {
        pendingExportBundleJson = null
        val clean = Formatters.sanitizeText(reason).ifEmpty { toastStrings.bundleExportFailed() }
        _state.update { it.copy(exportingBundle = false, exportBundleError = clean) }
        showToast(clean)
    }

    fun dismissExportBundleError() {
        _state.update { it.copy(exportBundleError = null) }
    }

    fun buildDiagnosticsActions(onCopyReport: (String) -> Unit): DiagnosticsActions =
        DiagnosticsActions(
            onSelectServer = ::selectDiagnoseServer,
            onProbeServer = ::probeServer,
            onRunOrCancelDiagnose = ::runOrCancelDiagnose,
            onCopyReport = onCopyReport,
            onSelectDiagnosticsTab = ::selectDiagnosticsTab,
            onSetLogLevelFilter = ::setLogLevelFilter,
            onSetLogQuery = ::setLogQuery,
            onClearLogs = ::clearLogs,
            onCopyLogs = ::copyFilteredLogs,
            onExportDiagnosticBundle = ::exportDiagnosticBundle,
            onShareDiagnosticBundle = ::shareDiagnosticBundle,
            onDismissExportError = ::dismissExportBundleError,
            onOpenLogsWithFilter = ::openLogsFromDiagnostics,
        )

    fun showToast(message: String) {
        val clean = Formatters.sanitizeText(message)
        toastJob?.cancel()
        _state.update { it.copy(toastMessage = clean) }
        toastJob = scope.launch {
            delay(3_200L)
            _state.update { cur ->
                if (cur.toastMessage == clean) cur.copy(toastMessage = null) else cur
            }
        }
    }

    fun clearSensitiveBuffers() {
        importPreviewJob?.cancel()
        importPreviewJob = null
        updateNoticeJob?.cancel()
        updateNoticeJob = null
        pendingExportBundleJson = null
        clearImportBufferOnly()
    }

    private fun clearImportBufferOnly() {
        importBuffer?.let { Arrays.fill(it, 0) }
        importBuffer = null
    }

    private fun computeBanner(snap: SnapshotUi, current: BannerUi?): BannerUi? {
        if (snap.inMemoryOnly) {
            return BannerUi(
                tone = BannerTone.WARNING,
                message = "Secure storage unavailable · profiles are kept in memory and lost on exit.",
                actionLabel = "Retry",
                actionType = BannerAction.RETRY_STORAGE,
            )
        }
        return if (current?.actionType == BannerAction.RETRY_STORAGE) null else current
    }

    private fun buildSanitizedReport(
        version: String,
        abi: String,
        sessionId: Long,
        res: DiagnoseResultUi,
    ): String {
        val sb = StringBuilder()
        sb.appendLine("client     $version · android/$abi")
        if (sessionId > 0L) {
            sb.appendLine("session    $sessionId")
        }
        sb.appendLine("server     ${res.serverName} (#${res.serverIndex + 1})")
        if (res.report.isNotBlank()) {
            sb.appendLine(res.report.trimEnd())
        }
        val statusWord = when {
            res.cancelled -> "CANCELLED"
            res.connected -> "PASS"
            else -> "FAIL"
        }
        if (res.handshakeMs > 0L) {
            sb.appendLine("handshake  ${Formatters.formatLatency(res.handshakeMs)}")
        }
        if (res.error.isNotBlank() && !res.cancelled) {
            sb.appendLine("error      ${res.error}")
        }
        sb.append("result     $statusWord")
        return Formatters.sanitizeText(sb.toString())
    }
}
