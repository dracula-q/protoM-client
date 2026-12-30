package dev.protom.client.state

enum class SessionState(val wireValue: String) {
    IDLE("idle"),
    STARTING("starting"),
    RUNNING("running"),
    STOPPING("stopping"),
    FAILED("failed");

    companion object {
        fun fromWire(value: String?): SessionState =
            entries.firstOrNull { it.wireValue == value } ?: IDLE
    }
}

enum class ServerHealth(val wireValue: String) {
    UNKNOWN("unknown"),
    OK("ok"),
    DEGRADED("degraded"),
    FAILED("failed");

    companion object {
        fun fromWire(value: String?): ServerHealth =
            entries.firstOrNull { it.wireValue == value } ?: UNKNOWN
    }
}

enum class SplitTunnelMode(val wireValue: String) {
    DISABLED("disabled"),
    EXCLUDE("exclude"),
    INCLUDE("include");

    companion object {
        fun fromWire(value: String?): SplitTunnelMode = when (value?.trim()?.lowercase()) {
            "exclude", "bypass" -> EXCLUDE
            "include", "only" -> INCLUDE
            else -> DISABLED
        }
    }
}

data class SplitTunnelUi(
    /** OS package selection. Destination edits must never change this field. */
    val mode: SplitTunnelMode = SplitTunnelMode.DISABLED,
    val domains: List<String> = emptyList(),
    val cidrs: List<String> = emptyList(),
    val apps: List<String> = emptyList(),
    val domainMode: SplitTunnelMode = SplitTunnelMode.DISABLED,
)

/**
 * The two editors share one native settings object. At write time, merge only
 * the fields owned by the originating tab into the latest stored value.
 */
enum class SplitEditor(val ackChannel: String) {
    APPS("split:apps"), DESTINATIONS("split:destinations");

    fun merge(current: SplitTunnelUi, displayed: SplitTunnelUi, edited: SplitTunnelUi): SplitTunnelUi {
        return when (this) {
            APPS -> current.copy(
                mode = if (edited.mode != displayed.mode) edited.mode else current.mode,
                apps = edited.apps,
            )
            DESTINATIONS -> current.copy(
                domainMode = if (edited.domainMode != displayed.domainMode) edited.domainMode else current.domainMode,
                domains = edited.domains,
                cidrs = edited.cidrs,
            )
        }
    }
}

data class InstalledAppInfo(
    val packageName: String,
    val label: String,
)

data class SubscriptionUi(
    val id: String,
    val name: String,
    val url: String,
    val autoUpdate: Boolean = true,
    val intervalHours: Int = 24,
    val lastUpdated: String = "",
    val lastError: String = "",
    val uploadBytes: Long = 0L,
    val downloadBytes: Long = 0L,
    val totalBytes: Long = 0L,
    val expireUnix: Long = 0L,
) {
    val usedBytes: Long
        get() = (uploadBytes + downloadBytes).coerceAtLeast(0L)

    val usageFraction: Float?
        get() = if (totalBytes > 0L) (usedBytes.toFloat() / totalBytes.toFloat()).coerceIn(0f, 1f) else null
}

data class SettingsUi(
    val selectedProfileId: String = "",
    val startOnBoot: Boolean = false,
    val autoConnect: Boolean = false,
    val killSwitch: Boolean = false,
    val mtu: Int = MtuRules.DEFAULT,
    val language: String = "auto",
    val theme: String = "dark",
    val splitTunnel: SplitTunnelUi = SplitTunnelUi(),
    val autoUpdateCheck: Boolean = true,
    val updateRepo: String = "dracula-q/protoM-client",
    val updateEndpoint: String = "",
    val skippedVersion: String = "",
    val wideSplitPanels: Boolean = true,
    val ruleSetMirror: String = "direct",
)

data class ReleaseInfoUi(
    val updateAvailable: Boolean = false,
    val currentVersion: String = "",
    val version: String = "",
    val releaseNotes: String = "",
    val publishedAt: String = "",
    val assetName: String = "",
    val assetUrl: String = "",
    val assetSize: Long = 0L,
    val checksumsUrl: String = "",
    val htmlUrl: String = "",
    val rawJson: String = "",
)

enum class UpdatePhase {
    IDLE,
    CHECKING,
    UPDATE_AVAILABLE,
    UP_TO_DATE,
    FAILED,
}

data class UpdateUiState(
    val currentVersion: String = "1.0.0",
    val checking: Boolean = false,
    val downloading: Boolean = false,
    val downloadProgress: Float = 0f,
    val downloadedApkPath: String? = null,
    val release: ReleaseInfoUi? = null,
    val error: String = "",
    val checkedOnce: Boolean = false,
) {
    val hasAvailableUpdate: Boolean
        get() = release != null && release.updateAvailable

    /**
     * Result state for the Settings > Updates card. A check in progress always
     * takes precedence so a previous "up to date" result is never shown before
     * the new result arrives.
     */
    val phase: UpdatePhase
        get() = when {
            checking -> UpdatePhase.CHECKING
            release?.updateAvailable == true -> UpdatePhase.UPDATE_AVAILABLE
            error.isNotBlank() -> UpdatePhase.FAILED
            checkedOnce -> UpdatePhase.UP_TO_DATE
            else -> UpdatePhase.IDLE
        }
}

/**
 * Transient, non-modal update notice shown once per version per app session.
 * Contains no URLs, release notes, or error text; the install button is the
 * only action and always calls the existing verified download/install flow.
 */
data class UpdateNoticeUi(
    val version: String,
)

data class SubscriptionsUiState(
    val items: List<SubscriptionUi> = emptyList(),
    val adding: Boolean = false,
    val updatingIds: Set<String> = emptySet(),
    val updatingAll: Boolean = false,
    val error: String = "",
    val lastSyncDiff: SubscriptionSyncSummary? = null,
)

data class ProfileMetaUi(
    val id: String,
    val name: String,
    val serverCount: Int,
    val serverNames: List<String>,
    val balanceMode: String,
    val hasAuth: Boolean,
    val allowExternalListen: Boolean,
    val subscriptionId: String = "",
    val serverIds: List<String> = emptyList(),
    val activeCount: Int = 0,
    val failover: Boolean = true,
    val ruleSetIds: List<String> = emptyList(),
    val defaultRouteAction: String = "",
)

data class ServerLibraryItemUi(
    val id: String,
    val name: String,
    val subscriptionId: String = "",
    val tags: List<String> = emptyList(),
    val profileIds: List<String> = emptyList(),
    val profileNames: List<String> = emptyList(),
    val latencyMs: Long = 0L,
    val reachable: Boolean? = null,
)

data class RouteRuleUi(
    val id: String = "",
    val name: String = "",
    val enabled: Boolean = true,
    val strict: Boolean = false,
    val serverId: String = "",
    val comment: String = "",
    val network: String = "",
    val domains: List<String> = emptyList(),
    val domainSuffixes: List<String> = emptyList(),
    val domainKeywords: List<String> = emptyList(),
    val cidrs: List<String> = emptyList(),
    val ruleSets: List<String> = emptyList(),
    val apps: List<String> = emptyList(),
    val action: String = "proxy",
)

enum class RoutingApplyStatus(val wireValue: String) {
    SAVED("saved"),
    PENDING_APPLY("pending_apply"),
    ACTIVE("active");

    companion object {
        fun fromWire(value: String?): RoutingApplyStatus = when (value?.trim()?.lowercase()) {
            "active" -> ACTIVE
            "pending_apply", "pending" -> PENDING_APPLY
            else -> SAVED
        }
    }
}

data class ProfileRuleSetLinkUi(
    val ruleSetId: String,
    val enabled: Boolean = true,
    val action: String = "",
    val serverId: String = "",
    val serverName: String = "",
)

data class RoutingLayerUi(
    val id: String,
    val presetId: String = "",
    val name: String = "",
    val enabled: Boolean = true,
    val ruleSetIds: List<String> = emptyList(),
    val catchAllMode: String = "inherit", // "inherit" | "override"
    val defaultRouteAction: String = "",
    val bypassLan: Boolean = false,
    val dnsMode: String = "",
    val privateIpMode: String = "",
    val sourceVersion: String = "",
)

data class RoutingConflictUi(
    val code: String = "",
    val severity: String = "warning", // "warning" | "error"
    val message: String = "",
    val messageEn: String = "",
    val messageRu: String = "",
    val ruleIndex: Int = -1,
) {
    fun localizedMessage(isRussian: Boolean): String = when {
        isRussian && messageRu.isNotBlank() -> messageRu
        !isRussian && messageEn.isNotBlank() -> messageEn
        message.isNotBlank() -> message
        messageEn.isNotBlank() -> messageEn
        else -> messageRu
    }
}

data class RoutingPolicyPreviewUi(
    val effectiveCatchAll: String = "proxy",
    val conflicts: List<RoutingConflictUi> = emptyList(),
    val shadowedRuleIndices: List<Int> = emptyList(),
    val needsCatchAllChoice: Boolean = false,
    val conflictingLayerIds: List<String> = emptyList(),
    val summary: String = "",
)

data class RoutingCatalogEntryUi(
    val id: String,
    val kind: String = "ruleset", // "preset" | "ruleset" | "throne" | "service"
    val nameEn: String = "",
    val nameRu: String = "",
    val descriptionEn: String = "",
    val descriptionRu: String = "",
    val country: String = "",
    val zone: String = "",
    val service: String = "",
    val tags: List<String> = emptyList(),
    val defaultAction: String = "",
    val domainCount: Int = 0,
    val cidrCount: Int = 0,
    val dependencies: List<String> = emptyList(),
    val installed: Boolean = false,
    val enabled: Boolean = false,
    val freshness: String = "",
    val lastError: String = "",
    val migrationHint: String = "",
) {
    fun localizedName(isRussian: Boolean): String = if (isRussian) nameRu.ifBlank { nameEn }.ifBlank { id } else nameEn.ifBlank { nameRu }.ifBlank { id }
    fun localizedDescription(isRussian: Boolean): String =
        if (isRussian) descriptionRu.ifBlank { descriptionEn } else descriptionEn.ifBlank { descriptionRu }
}

data class RuleSetUi(
    val id: String = "",
    val name: String = "",
    val description: String = "",
    val builtIn: Boolean = false,
    val enabled: Boolean = true,
    val defaultAction: String = "",
    val attachmentStatus: String = "not_attached",
    val domains: List<String> = emptyList(),
    val domainSuffixes: List<String> = emptyList(),
    val domainKeywords: List<String> = emptyList(),
    val cidrs: List<String> = emptyList(),
    val apps: List<String> = emptyList(),
    val usedByProfiles: List<String> = emptyList(),
    val remoteUrl: String = "",
    val remoteUrls: List<String> = emptyList(),
    val coverageSummary: String = "",
    val coverageSummaryEn: String = "",
    val coverageSummaryRu: String = "",
    val sourceVersion: String = "",
    val sourceLicense: String = "",
    val lastFetchedAt: String = "",
    val lastError: String = "",
    val sizeBytes: Long = 0L,
    val migrationHint: String = "",
) {
    fun localizedCoverageSummary(isRussian: Boolean): String = when {
        isRussian && coverageSummaryRu.isNotBlank() -> coverageSummaryRu
        !isRussian && coverageSummaryEn.isNotBlank() -> coverageSummaryEn
        coverageSummary.isNotBlank() -> coverageSummary
        else -> description
    }
}

data class RoutingPresetUi(
    val id: String,
    val nameEn: String,
    val nameRu: String,
    val descriptionEn: String,
    val descriptionRu: String,
    val defaultRouteAction: String = "proxy",
    val ruleSetIds: List<String> = emptyList(),
) {
    fun localizedName(isRussian: Boolean): String = if (isRussian) nameRu.ifBlank { nameEn } else nameEn.ifBlank { nameRu }
    fun localizedDescription(isRussian: Boolean): String =
        if (isRussian) descriptionRu.ifBlank { descriptionEn } else descriptionEn.ifBlank { descriptionRu }
}

data class RemoteRuleSetPreviewUi(
    val ok: Boolean = false,
    val ruleSetId: String = "",
    val addedCount: Int = 0,
    val removedCount: Int = 0,
    val unchangedCount: Int = 0,
    val totalCount: Int = 0,
    val sourceVersion: String = "",
    val sourceLicense: String = "",
    val previewRuleSet: RuleSetUi? = null,
    val error: String = "",
)

data class RoutingConfigUi(
    val rules: List<RouteRuleUi> = emptyList(),
    val ruleSets: List<RuleSetUi> = emptyList(),
    val defaultAction: String = "proxy",
)

data class ProfileDetailUi(
    val id: String = "",
    val name: String = "",
    val revision: Long = 0L,
    val subscriptionId: String = "",
    val serverIds: List<String> = emptyList(),
    val serverNames: List<String> = emptyList(),
    val balanceMode: String = "single",
    val activeCount: Int = 0,
    val failover: Boolean = true,
    val ruleSetIds: List<String> = emptyList(),
    val ruleSetLinks: List<ProfileRuleSetLinkUi> = emptyList(),
    val routingLayers: List<RoutingLayerUi> = emptyList(),
    val catchAllSource: String = "",
    val routingStatus: RoutingApplyStatus = RoutingApplyStatus.SAVED,
    val policyRevision: Long = 0L,
    val isActiveSessionProfile: Boolean = false,
    val defaultRouteAction: String = "",
    val activePresetId: String = "",
    val routing: RoutingConfigUi = RoutingConfigUi(),
    val allowExternalListen: Boolean = false,
    val hasAuth: Boolean = false,
)

data class RouteDecisionUi(
    val action: String = "proxy",
    val outbound: String = "proxy",
    val ruleId: String = "",
    val rule: String = "",
    val ruleSet: String = "",
    val reason: String = "",
    val matched: Boolean = false,
    val policySource: String = "draft", // "active" | "draft"
    val insufficientData: Boolean = false,
    val explanationEn: String = "",
    val explanationRu: String = "",
) {
    fun localizedExplanation(isRussian: Boolean): String = when {
        isRussian && explanationRu.isNotBlank() -> explanationRu
        !isRussian && explanationEn.isNotBlank() -> explanationEn
        explanationEn.isNotBlank() -> explanationEn
        explanationRu.isNotBlank() -> explanationRu
        else -> reason
    }
}

data class ConnectionRecordUi(
    val id: Long,
    val network: String,
    val destination: String,
    val destIp: String = "",
    val destPort: Int = 0,
    val outbound: String = "",
    val rule: String = "",
    val reason: String = "",
    val app: String = "",
    val startedAt: String = "",
    val closedAt: String = "",
    val txBytes: Long = 0L,
    val rxBytes: Long = 0L,
    val active: Boolean = true,
)

data class ConnectionsSnapshotUi(
    val activeCount: Int = 0,
    val closedCount: Int = 0,
    val connections: List<ConnectionRecordUi> = emptyList(),
)

data class ServerSnapshotUi(
    val index: Int,
    val name: String,
    val state: ServerHealth,
    val latencyMs: Long,
    val poolConns: Int,
    val activeStreams: Int,
    val cutoffLimit: Int,
    val failures: Int,
    val cooling: Boolean,
    val transportTxBytes: Long = 0L,
    val transportRxBytes: Long = 0L,
)

data class CountersUi(
    val payloadTxBytes: Long = 0L,
    val payloadRxBytes: Long = 0L,
    val transportTxBytes: Long = 0L,
    val transportRxBytes: Long = 0L,
    val directUdpTxBytes: Long = 0L,
    val directUdpRxBytes: Long = 0L,
    val poolConns: Int = 0,
    val activeStreams: Int = 0,
    val cutoffLimit: Int = 0,
    val failures: Int = 0,
    val cooling: Int = 0,
) {
    val totalWireTxBytes: Long get() = transportTxBytes + directUdpTxBytes
    val totalWireRxBytes: Long get() = transportRxBytes + directUdpRxBytes
}

data class SnapshotUi(
    val version: Int = 1,
    val sessionId: Long = 0L,
    val state: SessionState = SessionState.IDLE,
    val profileId: String = "",
    val profileName: String = "",
    val serverState: ServerHealth = ServerHealth.UNKNOWN,
    val lastError: String = "",
    val lastErrorCode: String = "",
    val uptimeSec: Long = 0L,
    val mtu: Int = 1500,
    val dnsAddr: String = "198.18.0.2",
    val ipv6Policy: String = "block",
    val storageMode: String = "keystore",
    val inMemoryOnly: Boolean = false,
    val killSwitchActive: Boolean = false,
    val policyRevision: Long = 0L,
    val routingStatus: RoutingApplyStatus = RoutingApplyStatus.ACTIVE,
    val counters: CountersUi = CountersUi(),
    val servers: List<ServerSnapshotUi> = emptyList(),
)

data class LifecycleEventUi(
    val version: Int,
    val session: Long,
    val state: SessionState,
    val server: ServerHealth,
    val error: String,
    val killSwitchActive: Boolean = false,
    val notice: String = "",
)

data class ValidationResultUi(
    val valid: Boolean,
    val code: String = "",
    val field: String = "",
    val message: String = "",
    val serverCount: Int = 0,
    val balanceMode: String = "",
    val socks5: String = "",
    val http: String = "",
    val hasAuth: Boolean = false,
)

data class ImportPreviewLineUi(
    val line: Int,
    val name: String = "",
    val duplicate: Boolean = false,
    val duplicateOf: String = "",
    val error: String = "",
)

data class ImportPreviewUi(
    val ok: Boolean = false,
    val format: String = "",
    val serverCount: Int = 0,
    val balanceMode: String = "",
    val requiresExternalAck: Boolean = false,
    val externalListenAddress: String = "",
    val externalWithoutAuth: Boolean = false,
    val items: List<ImportPreviewLineUi> = emptyList(),
    val errors: List<ImportPreviewLineUi> = emptyList(),
)

enum class ImportModeChoice(val wireValue: String) {
    SINGLE_PROFILE("single_profile"),
    PER_SERVER("per_server"),
    LIBRARY_ONLY("library_only"),
}

data class ProbeResultUi(
    val serverIndex: Int,
    val serverName: String,
    val reachable: Boolean,
    val latencyMs: Long,
    val error: String = "",
)

data class DiagnoseResultUi(
    val serverIndex: Int,
    val serverName: String,
    val connected: Boolean,
    val handshakeMs: Long,
    val throughputMibS: Double,
    val report: String,
    val error: String = "",
    val cancelled: Boolean = false,
    val cut: Boolean = false,
    val cutDownload: Long = 0L,
    val cutUpload: Long = 0L,
    val udpDirect: Boolean = false,
    val udpAnswered: Int = 0,
    val udpSent: Int = 0,
    val udpRttMs: Long = 0L,
)

// Navigation & layout enums for the 5-tab Android redesign.
enum class AppSection {
    OVERVIEW,
    PROFILES,
    SERVERS,
    RULES,
    MORE,
}

enum class OverviewMonitorTab {
    CHARTS,
    CONNECTIONS,
    LOGS,
}

enum class ServersTab {
    LIBRARY,
    ADD,
}

enum class RulesTab {
    RULES,
    DOMAINS,
    SETS,
    APPS,
}

enum class MorePage {
    MENU,
    SUBSCRIPTIONS,
    DIAGNOSTICS,
    SETTINGS,
}

enum class ChartPeriod(val seconds: Int) {
    ONE_MIN(60),
    FIVE_MIN(300),
    FIFTEEN_MIN(900),
    ONE_HOUR(3600),
}

// Legacy sheet/tab enums preserved for existing unit test compatibility.
enum class ActiveSheet {
    NONE,
    PROFILES,
    DIAGNOSTICS,
    SETTINGS,
}

enum class SettingsTab {
    GENERAL,
    NETWORK,
    SUBSCRIPTIONS,
    UPDATES,
    APPEARANCE,
    ABOUT,
}

enum class DiagnosticsTab {
    DIAGNOSTICS,
    LOGS,
}

data class TrafficSampleUi(
    val timestampMs: Long,
    val txBps: Double,
    val rxBps: Double,
    val activeStreams: Int = 0,
    val perServerRxBps: Map<String, Double> = emptyMap(),
    val perServerTxBps: Map<String, Double> = emptyMap(),
)

data class LogEntryUi(
    val seq: Long,
    val time: String,
    val level: String,
    val component: String,
    val message: String,
)

/**
 * Strongly typed callback bundle for Diagnostics and Logs controls.
 */
data class DiagnosticsActions(
    val onSelectServer: (Int) -> Unit,
    val onProbeServer: (Int) -> Unit,
    val onRunOrCancelDiagnose: () -> Unit,
    val onCopyReport: (String) -> Unit,
    val onSelectDiagnosticsTab: (DiagnosticsTab) -> Unit,
    val onSetLogLevelFilter: (String) -> Unit,
    val onSetLogQuery: (String) -> Unit,
    val onClearLogs: () -> Unit,
    val onCopyLogs: () -> Unit,
    val onExportDiagnosticBundle: () -> Unit,
    val onShareDiagnosticBundle: () -> Unit = {},
    val onDismissExportError: () -> Unit = {},
    val onOpenLogsWithFilter: (level: String, query: String) -> Unit = { _, _ -> },
)

enum class BannerTone {
    WARNING,
    DANGER,
}

data class BannerUi(
    val tone: BannerTone,
    val message: String,
    val actionLabel: String? = null,
    val actionType: BannerAction = BannerAction.NONE,
)

enum class BannerAction {
    NONE,
    RETRY_STORAGE,
    DISENGAGE_KILL_SWITCH,
    OPEN_UPDATES,
    DISMISS,
}

/**
 * Strongly typed callback bundle for Settings, Subscriptions & Updates.
 */
data class SettingsActions(
    val onSelectTab: (SettingsTab) -> Unit,
    val onSetLanguage: (String) -> Unit,
    val onSetStartOnBoot: (Boolean) -> Unit,
    val onSetAutoConnect: (Boolean) -> Unit,
    val onSetKillSwitch: (Boolean) -> Unit,
    val onDisengageKillSwitch: () -> Unit,
    val onOpenSystemVpnSettings: () -> Unit,
    val onRequestVpnPermission: () -> Unit = {},
    val onSaveSplitTunnel: (SplitTunnelUi) -> Unit,
    val onRefreshInstalledApps: () -> Unit,
    val onAddSubscription: (name: String, url: String, autoUpdate: Boolean, intervalHours: Int) -> Unit,
    val onUpdateSubscription: (id: String) -> Unit,
    val onUpdateAllSubscriptions: () -> Unit,
    val onToggleSubscriptionAutoUpdate: (id: String, enabled: Boolean) -> Unit,
    val onRemoveSubscription: (id: String, deleteProfiles: Boolean) -> Unit,
    val onSetAutoUpdateCheck: (Boolean) -> Unit,
    val onCheckForUpdate: () -> Unit,
    val onDownloadUpdate: () -> Unit,
    val onInstallDownloadedApk: () -> Unit,
    val onSkipUpdateVersion: (String) -> Unit,
    val onSetTheme: (String) -> Unit = {},
    val onSetWideSplitPanels: (Boolean) -> Unit = {},
    val onRetryStorage: () -> Unit = {},
    val onInstallUpdateNotice: () -> Unit = {},
    val onSetMtu: (Int) -> Unit = {},
)

/**
 * Write-only UI state for the profile/server import flow.
 * IMPORTANT: NEVER holds raw link text, PSK, secrets, or passwords.
 */
data class ImportUiState(
    val hasBuffer: Boolean = false,
    val summary: ImportBufferSummary? = null,
    val validation: ValidationResultUi? = null,
    val preview: ImportPreviewUi? = null,
    val previewLoading: Boolean = false,
    val createProfileForSingle: Boolean = true,
    val multiMode: ImportModeChoice = ImportModeChoice.SINGLE_PROFILE,
    val requiresExternalAck: Boolean = false,
    val externalListenAddress: String = "",
    val externalWithoutAuth: Boolean = false,
    val externalAckChecked: Boolean = false,
    val pendingMemoryOnlyConfirm: Boolean = false,
    val fromClipboard: Boolean = false,
    val importing: Boolean = false,
) {
    val canImport: Boolean
        get() {
            if (!hasBuffer || importing) return false
            val v = validation ?: return false
            if (requiresExternalAck) return externalAckChecked
            return v.valid
        }
}

data class DiagnosticsUiState(
    val selectedServerIndex: Int = 0,
    val probingIndices: Set<Int> = emptySet(),
    val probeResults: Map<Int, ProbeResultUi> = emptyMap(),
    val diagnoseRunning: Boolean = false,
    val diagnoseStep: Int = 0,
    val diagnoseTotal: Int = 10,
    val diagnoseStepLabel: String = "",
    val diagnoseReport: String = "",
    val diagnosePassed: Boolean? = null,
    val diagnoseCancelled: Boolean = false,
    val diagnoseCancelling: Boolean = false,
    val diagnoseStages: List<String> = emptyList(),
    val diagnoseResult: DiagnoseResultUi? = null,
)

data class RouteDraftUi(
    val domain: String = "",
    val network: String = "",
    val suggestedAction: String = "direct",
)

/** Completion signal for an explicit persist action. UI must not treat a click as success. */
data class PersistAck(
    val seq: Long,
    val channel: String,
    val ok: Boolean,
    /** Revision read from storage after a successful personal routing write; other saves leave it null. */
    val routingReadBackRevision: Long? = null,
)

/** The profile editor has its own read slot, separate from routing and background refreshes. */
data class ProfileEditorReadUi(
    val profileId: String,
    val loading: Boolean,
    val detail: ProfileDetailUi? = null,
)

internal fun ProfileDetailUi?.canonicalForProfile(profileId: String): ProfileDetailUi? =
    this?.takeIf { it.id == profileId && profileId.isNotBlank() && it.revision > 0L }

data class ClientUiState(
    val profiles: List<ProfileMetaUi> = emptyList(),
    val serversLibrary: List<ServerLibraryItemUi> = emptyList(),
    val ruleSets: List<RuleSetUi> = emptyList(),
    val routingPresets: List<RoutingPresetUi> = emptyList(),
    val routingCatalog: List<RoutingCatalogEntryUi> = emptyList(),
    val routingCatalogQuery: String = "",
    val routingCatalogLoading: Boolean = false,
    val routingPolicyPreview: RoutingPolicyPreviewUi? = null,
    val routingApplyStatus: RoutingApplyStatus = RoutingApplyStatus.SAVED,
    val editingRoutesProfileId: String? = null,
    val editingProfileDetail: ProfileDetailUi? = null,
    val profileEditorRead: ProfileEditorReadUi? = null,
    val creatingProfile: Boolean = false,
    val activeProfileId: String? = null,
    val activeProfileNeedsReconnect: Boolean = false,
    val pendingSwitchProfileId: String? = null,
    val snapshot: SnapshotUi = SnapshotUi(),
    val connections: ConnectionsSnapshotUi = ConnectionsSnapshotUi(),
    val connectionsPaused: Boolean = false,
    val chartsPaused: Boolean = false,
    val logsPaused: Boolean = false,
    val chartPeriod: ChartPeriod = ChartPeriod.ONE_MIN,
    val chartShowStreams: Boolean = false,
    val chartServerFilter: String = "",
    val overviewTabOrder: List<OverviewMonitorTab> = listOf(
        OverviewMonitorTab.CHARTS,
        OverviewMonitorTab.CONNECTIONS,
        OverviewMonitorTab.LOGS,
    ),
    val activeSection: AppSection = AppSection.OVERVIEW,
    val activeOverviewTab: OverviewMonitorTab = OverviewMonitorTab.CHARTS,
    val activeServersTab: ServersTab = ServersTab.LIBRARY,
    val activeRulesTab: RulesTab = RulesTab.RULES,
    val activeMorePage: MorePage = MorePage.MENU,
    val fullscreenMonitorTab: OverviewMonitorTab? = null,
    val pendingRouteDraft: RouteDraftUi? = null,
    val lastRouteEval: RouteDecisionUi? = null,
    val lastActiveRouteEval: RouteDecisionUi? = null,
    val ruleSetRemotePreview: RemoteRuleSetPreviewUi? = null,
    val ruleSetUpdatingIds: Set<String> = emptySet(),
    val ruleSetPreviewLoadingIds: Set<String> = emptySet(),
    val profileSelectedSignal: Int = 0,
    val banner: BannerUi? = null,
    val toastMessage: String? = null,
    val activeSheet: ActiveSheet = ActiveSheet.NONE,
    val activeSettingsTab: SettingsTab = SettingsTab.GENERAL,
    val importState: ImportUiState = ImportUiState(),
    val diagnosticsState: DiagnosticsUiState = DiagnosticsUiState(),
    val exportingBundle: Boolean = false,
    val exportBundleError: String? = null,
    val trafficHistory: List<TrafficSampleUi> = emptyList(),
    val logs: List<LogEntryUi> = emptyList(),
    val logLevelFilter: String = "",
    val logQuery: String = "",
    val activeDiagnosticsTab: DiagnosticsTab = DiagnosticsTab.DIAGNOSTICS,
    val settings: SettingsUi = SettingsUi(),
    val killSwitchActive: Boolean = false,
    val installedApps: List<InstalledAppInfo> = emptyList(),
    val loadingInstalledApps: Boolean = false,
    val installedAppsCatalogKnown: Boolean = installedApps.isNotEmpty(),
    val installedAppsLoadFailed: Boolean = false,
    val subscriptionsState: SubscriptionsUiState = SubscriptionsUiState(),
    val updateState: UpdateUiState = UpdateUiState(),
    val updateNotice: UpdateNoticeUi? = null,
    val versionLabel: String = "v1.0.0",
    val abiLabel: String = "arm64-v8a",
    val vpnPermissionGranted: Boolean = false,
    /**
     * True while Overview shows charts together with Connections/Logs
     * (expanded width and wide split). Compact phone tabs show one panel,
     * so the 1 Hz tick can skip hidden telemetry. Default stays true until
     * UI reports the live layout, preserving tablet freshness.
     */
    val overviewSplitLayout: Boolean = true,
    val persistAck: PersistAck? = null,
    val persistAcks: Map<String, PersistAck> = emptyMap(),
) {
    fun persistAckFor(channel: String): PersistAck? =
        persistAcks[channel] ?: persistAck?.takeIf { it.channel == channel }

    val activeProfile: ProfileMetaUi?
        get() = profiles.firstOrNull { it.id == activeProfileId } ?: profiles.firstOrNull()

    val editingRoutesProfile: ProfileMetaUi?
        get() = profiles.firstOrNull { it.id == editingRoutesProfileId } ?: activeProfile

    val activeSessionProfile: ProfileMetaUi?
        get() = if (isSessionActive && snapshot.profileId.isNotEmpty()) {
            profiles.firstOrNull { it.id == snapshot.profileId }
        } else {
            null
        }

    val isSessionActive: Boolean
        get() = snapshot.state == SessionState.STARTING ||
            snapshot.state == SessionState.RUNNING ||
            snapshot.state == SessionState.STOPPING

    val showUpdatePill: Boolean
        get() = updateState.hasAvailableUpdate &&
            updateState.release?.version?.isNotEmpty() == true &&
            updateState.release.version != settings.skippedVersion

    /** Backward-compatible aggregate flag; UI tracks per-ID sets instead. */
    val ruleSetRemoteLoading: Boolean
        get() = ruleSetUpdatingIds.isNotEmpty() || ruleSetPreviewLoadingIds.isNotEmpty()
}
