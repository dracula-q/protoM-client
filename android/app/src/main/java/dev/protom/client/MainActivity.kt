package dev.protom.client

import android.Manifest
import android.app.Activity
import android.app.LocaleManager
import android.app.PendingIntent
import android.content.ClipData
import android.content.ClipboardManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.net.Uri
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.IBinder
import android.os.LocaleList
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import androidx.lifecycle.viewModelScope
import dev.protom.client.state.ApkInstallAction
import dev.protom.client.state.ApkInstallCoordinator
import dev.protom.client.state.AppSection
import dev.protom.client.state.BootPreferences
import dev.protom.client.state.ClientStateController
import dev.protom.client.state.Formatters
import dev.protom.client.state.InstalledAppInfo
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.MobileControllerGateway
import dev.protom.client.state.MorePage
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServersTab
import dev.protom.client.state.SettingsTab
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.ToastStrings
import dev.protom.client.ui.OverviewCallbacks
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomAppShell
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.ServersScreenCallbacks
import dev.protom.client.ui.THEME_LIGHT
import dev.protom.client.vpn.ProtomTileService
import dev.protom.client.vpn.ProtomVpnService
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.util.Locale

class MainActivityViewModel : ViewModel() {

    interface HostBridge {
        fun currentService(): ProtomVpnService?
        fun startVpn(profileId: String)
        fun stopVpn()
        fun reconnectVpn(profileId: String)
        fun autoReconnectVpn(profileId: String): Boolean
        fun clearClipboard()
        fun applyLanguage(language: String)
        suspend fun loadInstalledApps(): List<InstalledAppInfo>
        fun disengageKillSwitch()
        fun openSystemVpnSettings()
        fun requestVpnPermission()
        fun installApk(apkPath: String)
        fun updateDownloadDir(): String
        fun syncBootPreferences(settings: SettingsUi, activeProfileName: String, inMemoryOnly: Boolean)
        fun isVpnPermissionGranted(): Boolean
        fun copyLogsText(text: String)
        fun shareDiagnosticBundle(bundleJson: String)
        fun requestSaveDiagnosticBundle(suggestedFileName: String)
        fun toastStrings(): ToastStrings
    }

    @Volatile
    private var host: HostBridge? = null

    private val dynamicToasts = object : ToastStrings {
        private fun cur(): ToastStrings = host?.toastStrings() ?: ToastStrings.Default
        override fun alreadyStarting(): String = cur().alreadyStarting()
        override fun imported(name: String): String = cur().imported(name)
        override fun importedClipboardCleared(name: String): String = cur().importedClipboardCleared(name)
        override fun renameFailed(): String = cur().renameFailed()
        override fun disconnectToDelete(): String = cur().disconnectToDelete()
        override fun profileDeleted(): String = cur().profileDeleted()
        override fun deleteFailed(): String = cur().deleteFailed()
        override fun storageActive(): String = cur().storageActive()
        override fun storageStillUnavailable(): String = cur().storageStillUnavailable()
        override fun subscriptionAdded(): String = cur().subscriptionAdded()
        override fun subscriptionUpdated(): String = cur().subscriptionUpdated()
        override fun subscriptionRemoved(): String = cur().subscriptionRemoved()
        override fun subscriptionUpdateFailed(): String = cur().subscriptionUpdateFailed()
        override fun killSwitchDisengaged(): String = cur().killSwitchDisengaged()
        override fun settingsSaved(): String = cur().settingsSaved()
        override fun splitTunnelSaved(): String = cur().splitTunnelSaved()
        override fun upToDate(): String = cur().upToDate()
        override fun updateDownloaded(): String = cur().updateDownloaded()
        override fun updateCheckFailed(reason: String): String = cur().updateCheckFailed(reason)
        override fun updateDownloadFailed(reason: String): String = cur().updateDownloadFailed(reason)
        override fun vpnPermissionDenied(): String = cur().vpnPermissionDenied()
        override fun logsCopied(): String = cur().logsCopied()
        override fun logsCleared(): String = cur().logsCleared()
        override fun logsClearFailed(): String = cur().logsClearFailed()
        override fun bundleExportSaved(): String = cur().bundleExportSaved()
        override fun bundleExportFailed(): String = cur().bundleExportFailed()
        override fun profileSaved(): String = cur().profileSaved()
        override fun serverDeleted(): String = cur().serverDeleted()
        override fun ruleSetSaved(): String = cur().ruleSetSaved()
        override fun routesSaved(): String = cur().routesSaved()
        override fun copied(): String = cur().copied()
        override fun routeConflictError(): String = cur().routeConflictError()
        override fun themeSaveFailed(): String = cur().themeSaveFailed()
        override fun ruleSetUpdated(): String = cur().ruleSetUpdated()
        override fun routingPresetApplied(): String = cur().routingPresetApplied()
        override fun ruleSetMirrorSaved(): String = cur().ruleSetMirrorSaved()
        override fun routingReloadedLive(): String = cur().routingReloadedLive()
        override fun routingPendingApply(): String = cur().routingPendingApply()
        override fun ruleSetDuplicated(): String = cur().ruleSetDuplicated()
        override fun mtuSaved(): String = cur().mtuSaved()
        override fun mtuInvalid(): String = cur().mtuInvalid()
        override fun mtuSaveFailed(): String = cur().mtuSaveFailed()
    }

    private val gateway = MobileControllerGateway(
        controllerProvider = { host?.currentService()?.getController() },
        retryStorageFn = { host?.currentService()?.retrySecureStorage() ?: false },
    )

    val stateController: ClientStateController = ClientStateController(
        gateway = gateway,
        scope = viewModelScope,
        ioDispatcher = Dispatchers.IO,
        onStartVpnRequested = { profileId -> host?.startVpn(profileId) },
        onStopVpnRequested = { host?.stopVpn() },
        onReconnectVpnRequested = { profileId -> host?.reconnectVpn(profileId) },
        onAutoReconnectVpnRequested = { profileId -> host?.autoReconnectVpn(profileId) ?: false },
        onClearClipboard = { host?.clearClipboard() },
        onLanguageChanged = { language -> host?.applyLanguage(language) },
        onLoadInstalledApps = { checkNotNull(host) { "Activity is not attached" }.loadInstalledApps() },
        onDisengageKillSwitchVpn = { host?.disengageKillSwitch() },
        onOpenSystemVpnSettings = { host?.openSystemVpnSettings() },
        onRequestVpnPermission = { host?.requestVpnPermission() },
        onInstallApk = { apkPath -> host?.installApk(apkPath) },
        updateDownloadDirProvider = { host?.updateDownloadDir().orEmpty() },
        onSyncBootPreferences = { settings ->
            val cur = stateController.state.value
            val activeName = cur.activeProfile?.name.orEmpty()
            host?.syncBootPreferences(settings, activeName, cur.snapshot.inMemoryOnly)
        },
        isVpnPermissionGranted = { host?.isVpnPermissionGranted() ?: false },
        onCopyLogsText = { text -> host?.copyLogsText(text) },
        onShareDiagnosticBundle = { bundleJson -> host?.shareDiagnosticBundle(bundleJson) },
        onRequestSaveDiagnosticBundle = { suggestedFileName -> host?.requestSaveDiagnosticBundle(suggestedFileName) },
        toastStrings = dynamicToasts,
        abiLabel = Build.SUPPORTED_ABIS.firstOrNull() ?: "arm64-v8a",
        appVersion = BuildConfig.VERSION_NAME,
    )

    fun attachHost(bridge: HostBridge) {
        host = bridge
    }

    fun detachHost(bridge: HostBridge) {
        if (host === bridge) {
            host = null
        }
    }

    override fun onCleared() {
        host = null
        stateController.clearSensitiveBuffers()
        super.onCleared()
    }
}

/** Remembers only the requested profile identity; restoration never starts a VPN. */
internal class PendingVpnConsent {
    sealed interface Decision {
        data class Start(val profileId: String) : Decision
        data object Denied : Decision
    }

    var pendingProfileId: String? = null
        private set

    fun begin(profileId: String): Boolean {
        if (profileId.isBlank() || pendingProfileId != null) return false
        pendingProfileId = profileId
        return true
    }

    fun restore(profileId: String?) {
        pendingProfileId = profileId?.takeIf { it.isNotBlank() }
    }

    fun clear() {
        pendingProfileId = null
    }

    fun onResult(granted: Boolean): Decision? {
        val profileId = pendingProfileId ?: return null
        clear()
        return if (granted) Decision.Start(profileId) else Decision.Denied
    }
}

/** A successful binding registration is owned until one explicit unbind, even without a binder. */
internal class ActivityServiceBinding<T : Any> {
    private var registration: T? = null

    fun bind(connection: T, register: (T) -> Boolean): Boolean {
        if (registration != null || !register(connection)) return false
        registration = connection
        return true
    }

    fun accepts(connection: T): Boolean = registration === connection

    fun unbind(unregister: (T) -> Unit) {
        val connection = registration ?: return
        // Invalidate queued callbacks before asking the framework to unbind.
        registration = null
        unregister(connection)
    }
}

class MainActivity : ComponentActivity() {

    @Volatile // Read by the gateway on Dispatchers.IO; assigned by main-thread binder callbacks.
    private var vpnService: ProtomVpnService? = null
    private val serviceBinding = ActivityServiceBinding<ServiceConnection>()
    private val pendingVpnConsent = PendingVpnConsent()
    private var pendingRuleSetFileConsumer: ((String) -> Unit)? = null
    private var serviceEventsJob: Job? = null
    private var serviceErrorsJob: Job? = null
    private var serviceKillSwitchJob: Job? = null
    private val installCoordinator = ApkInstallCoordinator()

    private lateinit var viewModel: MainActivityViewModel
    private lateinit var stateController: ClientStateController
    private lateinit var hostBridge: MainActivityViewModel.HostBridge

    private val installPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) {
        resumePendingInstallIfAllowed()
    }

    private val vpnConsentLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        when (val decision = pendingVpnConsent.onResult(result.resultCode == Activity.RESULT_OK)) {
            is PendingVpnConsent.Decision.Start -> {
                stateController.onVpnPermissionResult(true)
                launchVpnService(decision.profileId)
            }
            PendingVpnConsent.Decision.Denied -> stateController.onVpnPermissionDenied()
            null -> Unit // Ignore a result without a corresponding request.
        }
    }

    private val vpnPermissionOnlyLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        if (::stateController.isInitialized) {
            stateController.onVpnPermissionResult(result.resultCode == Activity.RESULT_OK)
        }
    }

    private val notificationPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { /* Foreground VPN works regardless; permission simply allows status bar notification. */ }

    private val openProfileFileLauncher = registerForActivityResult(
        ActivityResultContracts.OpenDocument()
    ) { uri: Uri? ->
        if (uri != null) {
            importFromDocumentUri(uri)
        }
    }

    private val openRuleSetFileLauncher = registerForActivityResult(
        ActivityResultContracts.OpenDocument()
    ) { uri: Uri? ->
        val consumer = pendingRuleSetFileConsumer
        pendingRuleSetFileConsumer = null
        if (uri != null && consumer != null) {
            readRuleSetTextFromUri(uri, consumer)
        }
    }

    // U4: System Save-As picker writing directly via ContentResolver (zero temp copy, never logs URI).
    private val createDiagnosticDocumentLauncher = registerForActivityResult(
        ActivityResultContracts.CreateDocument("application/json")
    ) { uri: Uri? ->
        if (uri == null) {
            stateController.onDiagnosticBundleSaveCancelled()
        } else {
            writeDiagnosticBundleToUri(uri)
        }
    }

    // Each registration has its own identity, so callbacks left over from an older
    // stopped Activity lifetime cannot attach to a newly registered binding.
    private fun newServiceConnection(): ServiceConnection = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, service: IBinder?) {
            if (!serviceBinding.accepts(this)) return
            val binder = service as? ProtomVpnService.LocalBinder ?: return
            val svc = binder.service()
            vpnService = svc
            stateController.onSessionSourceAttached(svc.uiSessionSource)

            serviceEventsJob?.cancel()
            serviceEventsJob = lifecycleScope.launch {
                svc.events.collect { ev ->
                    stateController.onLifecycleEvent(ev)
                }
            }
            serviceErrorsJob?.cancel()
            serviceErrorsJob = lifecycleScope.launch {
                svc.startErrors.collect { err ->
                    stateController.onStartFailure(err)
                }
            }
            serviceKillSwitchJob?.cancel()
            serviceKillSwitchJob = lifecycleScope.launch {
                svc.killSwitchActive.collect { active ->
                    stateController.onKillSwitchStateChanged(active)
                }
            }
            stateController.refreshAll()
        }

        override fun onServiceDisconnected(name: ComponentName?) {
            if (!serviceBinding.accepts(this)) return
            // The registration still belongs to us; Android may reconnect it.
            clearServiceAttachment()
        }
    }

    private fun clearServiceAttachment() {
        vpnService = null
        serviceEventsJob?.cancel()
        serviceEventsJob = null
        serviceErrorsJob?.cancel()
        serviceErrorsJob = null
        serviceKillSwitchJob?.cancel()
        serviceKillSwitchJob = null
    }

    private fun releaseServiceBinding() {
        try {
            serviceBinding.unbind { connection -> unbindService(connection) }
        } finally {
            clearServiceAttachment()
        }
    }

    override fun attachBaseContext(newBase: Context) {
        super.attachBaseContext(LocaleHelper.wrapContext(newBase, BootPreferences.getLanguage(newBase)))
    }

    private fun applySystemBarTheme(isLight: Boolean) {
        val bgColorInt = if (isLight) 0xFFF8F5ED.toInt() else 0xFF0A0A0A.toInt()
        window.setBackgroundDrawable(ColorDrawable(bgColorInt))
        if (isLight) {
            enableEdgeToEdge(
                statusBarStyle = SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT),
                navigationBarStyle = SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT),
            )
        } else {
            enableEdgeToEdge(
                statusBarStyle = SystemBarStyle.dark(Color.TRANSPARENT),
                navigationBarStyle = SystemBarStyle.dark(Color.TRANSPARENT),
            )
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        val initialTheme = BootPreferences.getTheme(this)
        applySystemBarTheme(isLight = initialTheme == THEME_LIGHT)
        super.onCreate(savedInstanceState)
        installCoordinator.restorePending(savedInstanceState?.getString(STATE_PENDING_INSTALL_APK))
        pendingVpnConsent.restore(savedInstanceState?.getString(STATE_PENDING_VPN_PROFILE_ID))

        val localizedToasts = object : ToastStrings {
            override fun alreadyStarting(): String = getString(R.string.toast_already_starting)
            override fun imported(name: String): String = getString(R.string.toast_imported, name)
            override fun importedClipboardCleared(name: String): String = getString(R.string.toast_imported_clipboard_cleared, name)
            override fun renameFailed(): String = getString(R.string.toast_rename_failed)
            override fun disconnectToDelete(): String = getString(R.string.toast_disconnect_to_delete)
            override fun profileDeleted(): String = getString(R.string.toast_profile_deleted)
            override fun deleteFailed(): String = getString(R.string.toast_delete_failed)
            override fun storageActive(): String = getString(R.string.toast_storage_active)
            override fun storageStillUnavailable(): String = getString(R.string.toast_storage_still_unavailable)
            override fun subscriptionAdded(): String = getString(R.string.toast_subscription_added)
            override fun subscriptionUpdated(): String = getString(R.string.toast_subscription_updated)
            override fun subscriptionRemoved(): String = getString(R.string.toast_subscription_removed)
            override fun subscriptionUpdateFailed(): String = getString(R.string.toast_subscription_update_failed)
            override fun killSwitchDisengaged(): String = getString(R.string.toast_kill_switch_disengaged)
            override fun settingsSaved(): String = getString(R.string.toast_settings_saved)
            override fun splitTunnelSaved(): String = getString(R.string.toast_split_tunnel_saved)
            override fun upToDate(): String = getString(R.string.toast_up_to_date)
            override fun updateDownloaded(): String = getString(R.string.toast_update_downloaded)
            override fun updateCheckFailed(reason: String): String = getString(R.string.update_check_failed, reason)
            override fun updateDownloadFailed(reason: String): String = getString(R.string.update_download_failed, reason)
            override fun vpnPermissionDenied(): String = getString(R.string.error_vpn_denied)
            override fun logsCopied(): String = getString(R.string.toast_logs_copied)
            override fun logsCleared(): String = getString(R.string.toast_logs_cleared)
            override fun logsClearFailed(): String = getString(R.string.toast_logs_clear_failed)
            override fun bundleExportSaved(): String = getString(R.string.toast_bundle_export_saved)
            override fun bundleExportFailed(): String = getString(R.string.toast_bundle_export_failed)
            override fun profileSaved(): String = getString(R.string.toast_profile_saved)
            override fun serverDeleted(): String = getString(R.string.toast_server_deleted)
            override fun ruleSetSaved(): String = getString(R.string.toast_ruleset_saved)
            override fun routesSaved(): String = getString(R.string.toast_routes_saved)
            override fun copied(): String = getString(R.string.toast_copied)
            override fun routeConflictError(): String = getString(R.string.toast_profile_conflict)
            override fun themeSaveFailed(): String = getString(R.string.toast_theme_save_failed)
            override fun ruleSetUpdated(): String = getString(R.string.toast_ruleset_updated)
            override fun ruleSetTooLarge(): String = getString(R.string.toast_ruleset_too_large)
            override fun routingPresetApplied(): String = getString(R.string.toast_routing_preset_applied)
            override fun ruleSetMirrorSaved(): String = getString(R.string.toast_ruleset_mirror_saved)
            override fun routingReloadedLive(): String = getString(R.string.toast_routing_reloaded_live)
            override fun routingPendingApply(): String = getString(R.string.toast_routing_pending_apply)
            override fun ruleSetDuplicated(): String = getString(R.string.toast_ruleset_duplicated)
            override fun mtuSaved(): String = getString(R.string.toast_mtu_saved)
            override fun mtuInvalid(): String = getString(R.string.toast_mtu_invalid)
            override fun mtuSaveFailed(): String = getString(R.string.toast_mtu_save_failed)
        }

        hostBridge = object : MainActivityViewModel.HostBridge {
            override fun currentService(): ProtomVpnService? = this@MainActivity.vpnService
            override fun startVpn(profileId: String) = this@MainActivity.requestVpnStart(profileId)
            override fun stopVpn() = this@MainActivity.stopVpnSession()
            override fun reconnectVpn(profileId: String) = this@MainActivity.reconnectVpnSession(profileId)
            override fun autoReconnectVpn(profileId: String): Boolean =
                this@MainActivity.autoReconnectVpnSession(profileId)
            override fun clearClipboard() = this@MainActivity.clearClipboardSafely()
            override fun applyLanguage(language: String) = this@MainActivity.applyAppLanguage(language)
            override suspend fun loadInstalledApps(): List<InstalledAppInfo> = this@MainActivity.queryInstalledApps()
            override fun disengageKillSwitch() = this@MainActivity.disengageKillSwitchVpn()
            override fun openSystemVpnSettings() = this@MainActivity.openSystemVpnSettings()
            override fun requestVpnPermission() = this@MainActivity.requestVpnPermissionOnly()
            override fun installApk(apkPath: String) = this@MainActivity.installDownloadedApk(apkPath)
            override fun updateDownloadDir(): String = this@MainActivity.getUpdateStagingDir().absolutePath
            override fun syncBootPreferences(settings: SettingsUi, activeProfileName: String, inMemoryOnly: Boolean) {
                BootPreferences.syncFromSettings(this@MainActivity, settings, activeProfileName, inMemoryOnly)
                ProtomTileService.requestRefresh(this@MainActivity)
            }
            override fun isVpnPermissionGranted(): Boolean =
                runCatching { VpnService.prepare(this@MainActivity) == null }.getOrDefault(false)
            override fun copyLogsText(text: String) = this@MainActivity.copySanitizedLogs(text)
            override fun shareDiagnosticBundle(bundleJson: String) = this@MainActivity.shareDiagnosticBundle(bundleJson)
            override fun requestSaveDiagnosticBundle(suggestedFileName: String) =
                this@MainActivity.launchDiagnosticCreateDocument(suggestedFileName)
            override fun toastStrings(): ToastStrings = localizedToasts
        }

        viewModel = ViewModelProvider(this)[MainActivityViewModel::class.java]
        viewModel.attachHost(hostBridge)
        stateController = viewModel.stateController
        stateController.seedInitialTheme(initialTheme)

        // 1 Hz telemetry snapshot tick ONLY while foregrounded and session is active.
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.RESUMED) {
                while (isActive) {
                    if (vpnService != null && stateController.state.value.isSessionActive) {
                        stateController.refreshSnapshot()
                    }
                    delay(1_000L)
                }
            }
        }

        setContent {
            val uiState by stateController.state.collectAsState()
            val isLightTheme = uiState.settings.theme == THEME_LIGHT
            LaunchedEffect(isLightTheme) {
                applySystemBarTheme(isLight = isLightTheme)
            }
            ProtomTheme(theme = uiState.settings.theme) {
                val settingsActions = remember(stateController) {
                    stateController.buildSettingsActions()
                }
                val diagnosticsActions = remember(stateController) {
                    stateController.buildDiagnosticsActions(
                        onCopyReport = { report -> copySanitizedReport(report) },
                    )
                }

                val overviewCallbacks = remember(stateController) {
                    OverviewCallbacks(
                        onConnectClick = { stateController.onConnectKeyPressed() },
                        onSelectProfile = { id -> stateController.requestProfileSwitch(id) },
                        onConfirmProfileSwitch = { stateController.confirmSwitchAndReconnect() },
                        onCancelProfileSwitch = { stateController.cancelProfileSwitch() },
                        onEditProfile = { id ->
                            stateController.loadProfileDetail(id)
                            stateController.selectSection(AppSection.PROFILES)
                        },
                        onOpenDiagnostics = {
                            stateController.selectSection(AppSection.MORE)
                            stateController.selectMorePage(MorePage.DIAGNOSTICS)
                        },
                        onOpenUpdates = { stateController.openSettingsScreen(SettingsTab.UPDATES) },
                        onRetryStorage = { stateController.retrySecureStorage() },
                        onDisengageKillSwitch = { stateController.disengageKillSwitch() },
                        onSelectMonitorTab = { tab -> stateController.selectOverviewTab(tab) },
                        onSwapMonitorTabs = { from, to -> stateController.swapOverviewTabs(from, to) },
                        onSetFullscreenTab = { tab -> stateController.setFullscreenMonitorTab(tab) },
                        onToggleChartsPaused = { stateController.toggleChartsPaused() },
                        onSetChartPeriod = { p -> stateController.setChartPeriod(p) },
                        onSetChartShowStreams = { show -> stateController.setChartShowStreams(show) },
                        onSetChartServerFilter = { srv -> stateController.setChartServerFilter(srv) },
                        onToggleConnectionsPaused = { stateController.toggleConnectionsPaused() },
                        onClearClosedConnections = { stateController.clearClosedConnections() },
                        onCreateRuleDraft = { conn -> stateController.createRuleDraftFromConnection(conn) },
                        onCopyText = { text ->
                            copySanitizedLogs(text)
                            stateController.showToast(getString(R.string.toast_copied))
                        },
                        onToggleLogsPaused = { stateController.toggleLogsPaused() },
                        onSetLogLevel = { lvl -> stateController.setLogLevelFilter(lvl) },
                        onSetLogQuery = { q -> stateController.setLogQuery(q) },
                        onClearLogs = { stateController.clearLogs() },
                        onCopyLogs = { stateController.copyFilteredLogs() },
                        onExportBundle = { stateController.exportDiagnosticBundle() },
                    )
                }

                val profilesCallbacks = remember(stateController) {
                    ProfilesScreenCallbacks(
                        onSelectProfile = { id -> stateController.requestProfileSwitch(id) },
                        onLoadProfileDetail = { id -> stateController.loadProfileEditorDetail(id) },
                        onSaveProfileDetail = { detail -> stateController.saveProfileDetail(detail) },
                        onRenameProfile = { id, name -> stateController.renameProfile(id, name) },
                        onDuplicateProfile = { id, name -> stateController.duplicateProfile(id, name) },
                        onDeleteProfile = { id -> stateController.deleteProfile(id) },
                        onOpenRulesForProfile = { id ->
                            stateController.selectEditingRoutesProfile(id)
                            stateController.selectSection(AppSection.RULES)
                            stateController.selectRulesTab(RulesTab.RULES)
                        },
                        onOpenAddServer = {
                            stateController.selectSection(AppSection.SERVERS)
                            stateController.selectServersTab(ServersTab.ADD)
                        },
                        onReconnectNow = {
                            val pid = stateController.state.value.activeProfile?.id
                            if (!pid.isNullOrBlank()) reconnectVpnSession(pid)
                        },
                    )
                }

                val serversCallbacks = remember(stateController) {
                    ServersScreenCallbacks(
                        onSelectTab = { tab -> stateController.selectServersTab(tab) },
                        onRenameServer = { id, name -> stateController.renameServer(id, name) },
                        onDuplicateServer = { id, name -> stateController.duplicateServer(id, name) },
                        onDeleteServer = { id, repl, unlink -> stateController.deleteServer(id, repl, unlink) },
                        onProbeServer = { id -> stateController.probeLibraryServer(id) },
                        onImportTextChanged = { text ->
                            if (text.isBlank()) {
                                stateController.clearImport()
                            } else {
                                stateController.stageImportBytes(
                                    text.toByteArray(Charsets.UTF_8),
                                    fromClipboard = false,
                                    debounceMs = 150L,
                                )
                            }
                        },
                        onPasteFromClipboard = { pasteFromClipboardForEditor() },
                        onOpenFile = {
                            openProfileFileLauncher.launch(arrayOf("application/json", "text/plain", "*/*"))
                        },
                        onClearImport = { stateController.clearImport() },
                        onSetCreateProfileForSingle = { create -> stateController.setCreateProfileForSingle(create) },
                        onSetMultiImportMode = { mode -> stateController.setMultiImportMode(mode) },
                        onExternalAckChange = { checked -> stateController.setExternalAckChecked(checked) },
                        onConfirmMemoryOnlyImport = { stateController.confirmMemoryOnlyImport() },
                        onCommitImport = { stateController.commitImport() },
                    )
                }

                val routesCallbacks = remember(stateController) {
                    RoutesScreenCallbacks(
                        onSelectTab = { tab -> stateController.selectRulesTab(tab) },
                        onSelectProfile = { id -> stateController.selectEditingRoutesProfile(id) },
                        onSaveProfileRouting = { pid, routing -> stateController.saveProfileRouting(pid, routing) },
                        onPreviewProfileRouting = { pid, routing -> stateController.previewProfileRoutingChanges(pid, routing) },
                        onReloadActiveRouting = { stateController.reloadActiveRouting() },
                        onReconnectActiveSession = {
                            val pid = stateController.state.value.activeSessionProfile?.id
                                ?: stateController.state.value.activeProfile?.id
                            if (!pid.isNullOrBlank()) reconnectVpnSession(pid)
                        },
                        onEvaluateRoute = { pid, host -> stateController.evaluateRoute(pid, host) },
                        onEvaluateDraftRoute = { pid, routing, host ->
                            stateController.evaluateDraftRoute(pid, routing, host)
                        },
                        onConsumePendingDraft = { stateController.consumePendingRouteDraft() },
                        onSaveRuleSet = { rs -> stateController.saveRuleSet(rs) },
                        onDeleteRuleSet = { id -> stateController.deleteRuleSet(id) },
                        onDuplicateRuleSet = { id, newName -> stateController.duplicateRuleSetForEdit(id, newName) },
                        onOpenRuleSetFile = { onLoaded ->
                            pendingRuleSetFileConsumer = onLoaded
                            openRuleSetFileLauncher.launch(arrayOf("text/plain", "application/json", "*/*"))
                        },
                        onPreviewRemoteRuleSet = { id, url -> stateController.previewRemoteRuleSetUpdate(id, url) },
                        onApplyRemoteRuleSet = { id, url -> stateController.applyRemoteRuleSetUpdate(id, url) },
                        onClearRemoteRuleSetPreview = { stateController.clearRemoteRuleSetPreview() },
                        onApplyRoutingPreset = { pid, presetId -> stateController.applyRoutingPreset(pid, presetId) },
                        onApplyRoutingLayer = { pid, presetId, matchesOnly, catchAllChoice ->
                            stateController.applyRoutingLayer(pid, presetId, matchesOnly, catchAllChoice)
                        },
                        onToggleRoutingLayer = { pid, layerId, enabled ->
                            stateController.setRoutingLayerEnabled(pid, layerId, enabled)
                        },
                        onRemoveRoutingLayer = { pid, layerId ->
                            stateController.removeRoutingLayer(pid, layerId)
                        },
                        onSetProfileRuleSetLink = { pid, link ->
                            stateController.setProfileRuleSetLink(pid, link)
                        },
                        onAttachRuleSet = { pid, rsId, attach -> stateController.attachRuleSetToProfile(pid, rsId, attach) },
                        onSetRuleSetEnabled = { rsId, enabled -> stateController.setRuleSetEnabled(rsId, enabled) },
                        onSetRuleSetMirror = { mirror -> stateController.setRuleSetMirror(mirror) },
                        onSearchRoutingCatalog = { q -> stateController.searchRoutingCatalog(q) },
                        onMigrateLegacyAntiZapret = { target -> stateController.migrateLegacyAntiZapret(target) },
                        onOpenProfileSettings = { pid ->
                            stateController.loadProfileDetail(pid)
                            stateController.selectSection(AppSection.PROFILES)
                        },
                        onSaveSplitTunnel = { st -> stateController.saveSplitTunnel(st) },
                        onSaveSplitEdit = stateController::saveSplitEdit,
                        onRefreshInstalledApps = { stateController.refreshInstalledApps() },
                    )
                }

                ProtomAppShell(
                    uiState = uiState,
                    overviewCallbacks = overviewCallbacks,
                    profilesCallbacks = profilesCallbacks,
                    serversCallbacks = serversCallbacks,
                    routesCallbacks = routesCallbacks,
                    settingsActions = settingsActions,
                    diagnosticsActions = diagnosticsActions,
                    onSelectSection = { section -> stateController.selectSection(section) },
                    onSelectMorePage = { page -> stateController.selectMorePage(page) },
                    onHandleBack = { stateController.handleSystemBack() },
                    onOverviewSplitLayout = { enabled -> stateController.setOverviewSplitLayout(enabled) },
                )
            }
        }
    }

    override fun onStart() {
        super.onStart()
        val bindIntent = Intent(this, ProtomVpnService::class.java)
        serviceBinding.bind(newServiceConnection()) { connection ->
            bindService(bindIntent, connection, Context.BIND_AUTO_CREATE)
        }
    }

    override fun onResume() {
        super.onResume()
        resumePendingInstallIfAllowed()
        if (::stateController.isInitialized) {
            stateController.refreshVpnPermission()
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        installCoordinator.pendingPath?.let { path ->
            outState.putString(STATE_PENDING_INSTALL_APK, path)
        }
        pendingVpnConsent.pendingProfileId?.let { profileId ->
            outState.putString(STATE_PENDING_VPN_PROFILE_ID, profileId)
        }
    }

    override fun onStop() {
        super.onStop()
        stateController.stopManualCommandReadback()
        releaseServiceBinding()
    }

    override fun onDestroy() {
        releaseServiceBinding()
        if (::viewModel.isInitialized && ::hostBridge.isInitialized) {
            viewModel.detachHost(hostBridge)
        }
        if (!isChangingConfigurations && ::stateController.isInitialized) {
            stateController.clearSensitiveBuffers()
        }
        super.onDestroy()
    }

    private fun requestVpnStart(profileId: String) {
        if (profileId.isBlank()) return
        maybeRequestNotificationPermission()
        val consentIntent = VpnService.prepare(this)
        if (consentIntent != null) {
            if (!pendingVpnConsent.begin(profileId)) return
            runCatching { vpnConsentLauncher.launch(consentIntent) }.onFailure { error ->
                pendingVpnConsent.clear()
                stateController.onStartFailure(Formatters.sanitizeText(error.message))
            }
        } else {
            pendingVpnConsent.clear()
            stateController.onVpnPermissionResult(true)
            launchVpnService(profileId)
        }
    }

    /** Explicit user request from Settings to grant Android VPN consent once. */
    private fun requestVpnPermissionOnly() {
        val consentResult = runCatching { VpnService.prepare(this) }
        if (consentResult.isFailure) {
            stateController.onVpnPermissionResult(false)
            return
        }
        val consentIntent = consentResult.getOrNull()
        if (consentIntent == null) {
            stateController.onVpnPermissionResult(true)
            return
        }
        val launched = runCatching { vpnPermissionOnlyLauncher.launch(consentIntent) }.isSuccess
        if (!launched) {
            stateController.onVpnPermissionResult(false)
        }
    }

    private fun launchVpnService(profileId: String) {
        val intent = Intent(this, ProtomVpnService::class.java).apply {
            action = ProtomVpnService.ACTION_START
            putExtra(ProtomVpnService.EXTRA_PROFILE_ID, profileId)
        }
        runCatching { ContextCompat.startForegroundService(this, intent) }.onSuccess {
            stateController.onManualCommandDispatched(connected = true)
        }.onFailure { stateController.onStartFailure(Formatters.sanitizeText(it.message)) }
    }

    private fun reconnectVpnSession(profileId: String) {
        lifecycleScope.launch {
            stopVpnSession()
            delay(350L)
            requestVpnStart(profileId)
        }
    }

    /**
     * Automatic reconnect used after saving changes that need a rebuilt tunnel.
     * Never starts a disconnected VPN, never asks for consent from a background
     * save, and never disengages an engaged Kill Switch.
     */
    private fun autoReconnectVpnSession(profileId: String): Boolean {
        val svc = vpnService ?: return false
        return svc.reconnectActiveSession(profileId)
    }

    private fun stopVpnSession() {
        val svc = vpnService
        if (svc != null) {
            svc.stopSession(userRequested = true)
        } else {
            val intent = Intent(this, ProtomVpnService::class.java).apply {
                action = ProtomVpnService.ACTION_STOP
            }
            startService(intent)
        }
        stateController.onManualCommandDispatched(connected = false)
    }

    private fun disengageKillSwitchVpn() {
        val svc = vpnService
        if (svc != null) {
            svc.disengageKillSwitch()
        } else {
            val intent = Intent(this, ProtomVpnService::class.java).apply {
                action = ProtomVpnService.ACTION_DISENGAGE_KILL_SWITCH
            }
            runCatching { startService(intent) }
        }
    }

    private fun openSystemVpnSettings() {
        val intent = Intent(Settings.ACTION_VPN_SETTINGS).apply {
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        val opened = runCatching {
            startActivity(intent)
            true
        }.getOrDefault(false)
        if (!opened) {
            stateController.showToast(getString(R.string.toast_vpn_settings_unavailable))
        }
    }

    private fun applyAppLanguage(language: String) {
        val normalized = BootPreferences.normalizeLanguageCode(language)
        BootPreferences.setLanguage(this, normalized)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val localeManager = getSystemService(LocaleManager::class.java)
            if (localeManager != null) {
                val targetList = if (normalized == "auto") {
                    LocaleList.getEmptyLocaleList()
                } else {
                    LocaleList.forLanguageTags(normalized)
                }
                localeManager.applicationLocales = targetList
                return
            }
        }
        recreate()
    }

    private suspend fun queryInstalledApps(): List<InstalledAppInfo> = withContext(Dispatchers.IO) {
        val pm = packageManager
        val launcherIntent = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
        val resolved = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.queryIntentActivities(launcherIntent, PackageManager.ResolveInfoFlags.of(0L))
        } else {
            @Suppress("DEPRECATION")
            pm.queryIntentActivities(launcherIntent, 0)
        }
        val byPkg = LinkedHashMap<String, InstalledAppInfo>()
        for (ri in resolved) {
            val pkg = ri.activityInfo?.packageName ?: continue
            if (pkg == packageName || byPkg.containsKey(pkg)) continue
            val label = runCatching { ri.loadLabel(pm)?.toString()?.trim() }
                .getOrNull()
                ?.takeIf { it.isNotEmpty() }
                ?: pkg
            byPkg[pkg] = InstalledAppInfo(packageName = pkg, label = label)
        }
        byPkg.values.sortedBy { it.label.lowercase(Locale.getDefault()) }
    }

    private fun getUpdateStagingDir(): File {
        return File(filesDir, "updates").apply { mkdirs() }
    }

    private fun installDownloadedApk(apkPath: String) {
        val apkFile = File(apkPath)
        val canInstall = runCatching { packageManager.canRequestPackageInstalls() }.getOrDefault(false)
        when (val action = installCoordinator.onInstallRequested(apkPath, apkFile.isFile, canInstall)) {
            is ApkInstallAction.MissingApk -> {
                stateController.showToast(getString(R.string.update_no_apk_asset))
            }
            is ApkInstallAction.RequestPermission -> {
                stateController.showToast(getString(R.string.update_install_permission_needed))
                openUnknownSourcesSettings()
            }
            is ApkInstallAction.Install -> {
                startApkInstall(apkFile)
            }
            ApkInstallAction.None -> Unit
        }
    }

    private fun openUnknownSourcesSettings() {
        val permIntent = Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES).apply {
            data = Uri.parse("package:$packageName")
        }
        val launchedViaResult = runCatching {
            installPermissionLauncher.launch(permIntent)
            true
        }.getOrDefault(false)
        if (!launchedViaResult) {
            runCatching { startActivity(permIntent) }
        }
    }

    private fun resumePendingInstallIfAllowed() {
        if (!::stateController.isInitialized) return
        val canInstall = runCatching { packageManager.canRequestPackageInstalls() }.getOrDefault(false)
        when (val action = installCoordinator.onResume(canInstall) { path -> File(path).isFile }) {
            is ApkInstallAction.Install -> startApkInstall(File(action.path))
            is ApkInstallAction.MissingApk -> {
                stateController.showToast(getString(R.string.update_no_apk_asset))
            }
            else -> Unit
        }
    }

    private fun startApkInstall(apkFile: File) {
        lifecycleScope.launch {
            val started = withContext(Dispatchers.IO) {
                installApkViaPackageInstaller(apkFile)
            }
            if (!started) {
                stateController.showToast(getString(R.string.update_download_failed, "installer unavailable"))
            }
        }
    }

    private fun installApkViaPackageInstaller(apkFile: File): Boolean {
        return runCatching {
            val installer = packageManager.packageInstaller
            val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
            val sessionId = installer.createSession(params)
            installer.openSession(sessionId).use { session ->
                session.openWrite(apkFile.name, 0L, apkFile.length()).use { out ->
                    apkFile.inputStream().use { input -> input.copyTo(out) }
                    session.fsync(out)
                }
                val callbackIntent = Intent(this, InstallResultActivity::class.java).apply {
                    action = InstallResultActivity.ACTION_INSTALL_RESULT
                }
                val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE
                } else {
                    PendingIntent.FLAG_UPDATE_CURRENT
                }
                val pi = PendingIntent.getActivity(this, sessionId, callbackIntent, flags)
                session.commit(pi.intentSender)
            }
            true
        }.getOrDefault(false)
    }

    private fun maybeRequestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(
                this,
                Manifest.permission.POST_NOTIFICATIONS,
            ) == PackageManager.PERMISSION_GRANTED
            if (!granted) {
                notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
    }

    private fun pasteFromClipboardForEditor(): String? {
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
        val clip = cm?.primaryClip
        if (clip == null || clip.itemCount == 0) {
            stateController.showToast(getString(R.string.toast_clipboard_empty))
            return null
        }
        val text = clip.getItemAt(0).coerceToText(this)?.toString()
        if (text.isNullOrBlank()) {
            stateController.showToast(getString(R.string.toast_clipboard_empty))
            return null
        }
        val bytes = text.toByteArray(Charsets.UTF_8)
        stateController.stageImportBytes(bytes, fromClipboard = true)
        return text
    }

    private fun clearClipboardSafely() {
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                cm.clearPrimaryClip()
            } else {
                cm.setPrimaryClip(ClipData.newPlainText("", ""))
            }
        }
    }

    private fun importFromDocumentUri(uri: Uri) {
        lifecycleScope.launch {
            val bytes = withContext(Dispatchers.IO) {
                runCatching {
                    contentResolver.openInputStream(uri)?.use { stream ->
                        val maxBytes = 2_097_152 // 2 MiB safety cap
                        val out = java.io.ByteArrayOutputStream()
                        val chunk = ByteArray(8192)
                        var total = 0
                        while (true) {
                            val n = stream.read(chunk)
                            if (n <= 0) break
                            total += n
                            if (total > maxBytes) return@use null
                            out.write(chunk, 0, n)
                        }
                        out.toByteArray()
                    }
                }.getOrNull()
            }
            if (bytes == null || bytes.isEmpty()) {
                stateController.showToast(getString(R.string.toast_profile_file_unreadable))
            } else {
                stateController.stageImportBytes(bytes, fromClipboard = false)
            }
        }
    }

    private fun readRuleSetTextFromUri(uri: Uri, onLoaded: (String) -> Unit) {
        lifecycleScope.launch {
            val result = withContext(Dispatchers.IO) {
                runCatching {
                    val rawBytes = contentResolver.openInputStream(uri)?.use { stream ->
                        val maxBytes = 16 * 1024 * 1024 // 16 MiB cap matching profiles.DefaultRemoteRuleSetMaxBytes
                        val out = java.io.ByteArrayOutputStream()
                        val chunk = ByteArray(8192)
                        var total = 0
                        while (true) {
                            val n = stream.read(chunk)
                            if (n <= 0) break
                            total += n
                            if (total > maxBytes) return@use null
                            out.write(chunk, 0, n)
                        }
                        out.toByteArray()
                    } ?: throw IllegalStateException("File unavailable or exceeds 16 MiB limit")
                    stateController.parseRuleSetFileBytes(rawBytes).getOrThrow()
                }
            }
            val text = result.getOrNull()
            if (text.isNullOrBlank()) {
                val errMsg = Formatters.sanitizeText(result.exceptionOrNull()?.message)
                stateController.showToast(errMsg.ifEmpty { getString(R.string.toast_profile_file_unreadable) })
            } else {
                onLoaded(text)
            }
        }
    }

    private fun copySanitizedReport(report: String) {
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
        cm.setPrimaryClip(ClipData.newPlainText("protoM diagnostics", report))
        stateController.showToast(getString(R.string.toast_report_copied))
    }

    private fun copySanitizedLogs(logsText: String) {
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
        cm.setPrimaryClip(ClipData.newPlainText("protoM logs", logsText))
    }

    private fun launchDiagnosticCreateDocument(suggestedFileName: String) {
        val launched = runCatching {
            createDiagnosticDocumentLauncher.launch(suggestedFileName)
            true
        }.getOrDefault(false)
        if (!launched) {
            stateController.onDiagnosticBundleSaveFailed(getString(R.string.toast_bundle_export_failed))
        }
    }

    private fun writeDiagnosticBundleToUri(uri: Uri) {
        val payload = stateController.takePendingExportBundleJson()
        if (payload.isNullOrEmpty()) {
            stateController.onDiagnosticBundleSaveFailed(getString(R.string.toast_bundle_export_failed))
            return
        }
        lifecycleScope.launch {
            val writeResult = withContext(Dispatchers.IO) {
                runCatching {
                    val out = contentResolver.openOutputStream(uri, "wt")
                        ?: throw java.io.IOException("Destination unavailable")
                    out.use { stream ->
                        stream.write(payload.toByteArray(Charsets.UTF_8))
                        stream.flush()
                    }
                }
            }
            if (writeResult.isSuccess) {
                stateController.onDiagnosticBundleSaved()
            } else {
                // Never log private content:// URI or filesystem path (U4).
                stateController.onDiagnosticBundleSaveFailed(
                    Formatters.sanitizeExportError(writeResult.exceptionOrNull())
                )
            }
        }
    }

    private fun shareDiagnosticBundle(bundleJson: String) {
        val sendIntent = Intent(Intent.ACTION_SEND).apply {
            type = "application/json"
            putExtra(Intent.EXTRA_SUBJECT, "protoM diagnostic bundle")
            putExtra(Intent.EXTRA_TEXT, bundleJson)
        }
        val chooser = Intent.createChooser(sendIntent, getString(R.string.diag_export_chooser))
        runCatching { startActivity(chooser) }
    }

    private companion object {
        const val STATE_PENDING_INSTALL_APK = "pending_install_apk"
        const val STATE_PENDING_VPN_PROFILE_ID = "pending_vpn_profile_id"
    }
}
