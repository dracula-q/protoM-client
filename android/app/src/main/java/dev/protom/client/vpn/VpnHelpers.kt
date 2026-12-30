package dev.protom.client.vpn

import dev.protom.client.state.SessionState
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import org.json.JSONArray
import org.json.JSONObject

/**
 * Minimal abstraction over VpnService.Builder per-app filtering methods so
 * split-tunnel builder rules are 100% JVM unit-testable without Robolectric.
 */
interface VpnAppFilterTarget {
    /** False means the package is not installed. Any other Builder failure must abort establishment. */
    fun addAllowedApplication(packageName: String): Boolean
    fun addDisallowedApplication(packageName: String): Boolean
}

data class SplitTunnelApplyResult(
    val mode: SplitTunnelMode,
    val appliedPackages: List<String>,
    val skippedPackages: List<String>,
    val needsNativeAppAllowlist: Boolean = false,
    // Frozen Builder input for this attempt; may include an app that is no longer installed.
    val requestedPackages: List<String> = emptyList(),
) {
    val hasNativeAppAllowlist: Boolean get() = needsNativeAppAllowlist && appliedPackages.isNotEmpty()
    val canEstablish: Boolean get() = !needsNativeAppAllowlist || hasNativeAppAllowlist

    /**
     * Describe the OS filter installed on this FD, not the longer saved list.
     * A destinations-only INCLUDE has no app allowlist. protoM's own exclusion is
     * transport housekeeping, not evidence that a profile package is excluded.
     */
    internal fun nativePackageFilterJSON(ownPackageName: String): String {
        check(canEstablish) { "Cannot describe an unestablished app allowlist" }
        val effectiveMode = when {
            hasNativeAppAllowlist -> "include"
            mode == SplitTunnelMode.EXCLUDE -> "exclude"
            else -> "disabled"
        }
        val packages = if (effectiveMode == "disabled") emptyList() else appliedPackages.filterNot {
            it == ownPackageName.trim()
        }
        val requested = requestedPackages.filterNot { it == ownPackageName.trim() }
        return JSONObject().put("mode", effectiveMode).put("apps", JSONArray(packages))
            .put("requested_apps", JSONArray(requested)).toString()
    }
}

/**
 * Applies SplitTunnelUi per-app rules to a VpnService.Builder safely:
 *  - DISABLED: disallows own package so VPN transport sockets never loop.
 *  - EXCLUDE: disallows own package + every selected package (ignoring missing packages).
 *  - INCLUDE: only selected packages may enter. Android treats an empty OS allowlist as
 *    all apps; never establish in this state unless this is an explicit destinations-only policy.
 */
object SplitTunnelBuilderHelper {
    fun applyPerAppRules(
        target: VpnAppFilterTarget,
        ownPackageName: String,
        splitTunnel: SplitTunnelUi,
    ): SplitTunnelApplyResult {
        val own = ownPackageName.trim()
        val cleaned = splitTunnel.apps
            .map { it.trim() }
            .filter { it.isNotEmpty() }
            .distinct()

        return when (splitTunnel.mode) {
            SplitTunnelMode.DISABLED -> {
                val applied = ArrayList<String>()
                if (own.isNotEmpty()) {
                    check(target.addDisallowedApplication(own)) { "VPN package cannot be excluded from its interface" }
                    applied.add(own)
                }
                SplitTunnelApplyResult(
                    mode = SplitTunnelMode.DISABLED,
                    appliedPackages = applied,
                    skippedPackages = emptyList(),
                )
            }

            SplitTunnelMode.EXCLUDE -> {
                val applied = ArrayList<String>()
                val skipped = ArrayList<String>()
                val toDisallow = buildList {
                    if (own.isNotEmpty()) add(own)
                    for (pkg in cleaned) {
                        if (pkg != own) add(pkg)
                    }
                }
                for (pkg in toDisallow) {
                    val ok = target.addDisallowedApplication(pkg)
                    check(ok || pkg != own) { "VPN package cannot be excluded from its interface" }
                    if (ok) applied.add(pkg) else skipped.add(pkg)
                }
                SplitTunnelApplyResult(
                    mode = SplitTunnelMode.EXCLUDE,
                    appliedPackages = applied,
                    skippedPackages = skipped,
                    requestedPackages = cleaned,
                )
            }

            SplitTunnelMode.INCLUDE -> {
                val destinationsOnly = cleaned.isEmpty() &&
                    (splitTunnel.domains.any { it.isNotBlank() } || splitTunnel.cidrs.any { it.isNotBlank() })
                if (destinationsOnly) {
                    if (own.isNotEmpty()) {
                        check(target.addDisallowedApplication(own)) { "VPN package cannot be excluded from its interface" }
                    }
                    return SplitTunnelApplyResult(
                        mode = SplitTunnelMode.INCLUDE,
                        appliedPackages = emptyList(),
                        skippedPackages = emptyList(),
                    )
                }
                val applied = ArrayList<String>()
                val skipped = ArrayList<String>()
                for (pkg in cleaned) {
                    if (pkg == own) {
                        // Never allow own app inside the VPN tunnel to prevent transport loops.
                        skipped.add(pkg)
                        continue
                    }
                    val ok = target.addAllowedApplication(pkg)
                    if (ok) applied.add(pkg) else skipped.add(pkg)
                }
                SplitTunnelApplyResult(
                    mode = SplitTunnelMode.INCLUDE,
                    appliedPackages = applied,
                    skippedPackages = skipped,
                    needsNativeAppAllowlist = true,
                    requestedPackages = cleaned,
                )
            }
        }
    }
}

/**
 * Policy for protecting outbound sockets created by Go diagnostics/probes:
 * - With no established VPN interface (before connect, or after stop), there
 *   is no VPN to leak around and VpnService.protect() may be unavailable; allow.
 * - With an established VPN or Kill Switch blocking interface, protection is
 *   mandatory and any rejection/exception fails closed (never bypasses protect).
 */
object VpnSocketProtectionPolicy {
    fun evaluate(interfaceEstablished: Boolean, protect: () -> Boolean): Boolean {
        if (!interfaceEstablished) return true
        return runCatching(protect).getOrDefault(false)
    }
}

enum class KillSwitchStatus {
    INACTIVE,
    ACTIVE,
    FAILED,
}

/**
 * Thread-safe manager holding an Android fail-closed blocking TUN descriptor
 * whenever Kill Switch engages on unexpected VPN drop, until explicit user
 * Disconnect, Disengage, or Reconnect.
 */
class KillSwitchStateMachine {
    private val lock = Any()
    private var blockingTun: TunDescriptor? = null
    @Volatile
    private var active: Boolean = false
    @Volatile
    private var statusValue: KillSwitchStatus = KillSwitchStatus.INACTIVE
    @Volatile
    private var lastErrorValue: String? = null

    val isActive: Boolean
        get() = active

    val hasBlockingTun: Boolean
        get() = synchronized(lock) { blockingTun != null }

    val status: KillSwitchStatus
        get() = statusValue

    val lastError: String?
        get() = lastErrorValue

    /**
     * Engages Kill Switch fail-closed mode. If already holding a blocking TUN,
     * preserves it without establishing a duplicate. Never marks itself active
     * unless a blocking TUN descriptor was actually established.
     */
    fun engage(establishBlocking: () -> TunDescriptor?): Boolean {
        synchronized(lock) {
            if (active && blockingTun != null) {
                return true
            }
            val result = runCatching { establishBlocking() }
            val desc = result.getOrNull()
            if (desc != null) {
                blockingTun = desc
                active = true
                statusValue = KillSwitchStatus.ACTIVE
                lastErrorValue = null
                return true
            }
            blockingTun = null
            active = false
            statusValue = KillSwitchStatus.FAILED
            lastErrorValue = result.exceptionOrNull()?.message
                ?: "Failed to establish blocking VPN interface"
            return false
        }
    }

    /**
     * Establishes a fresh blocking TUN before closing any previous blocking
     * descriptor so reconnect failures avoid an unprotected gap.
     */
    fun reengage(establishBlocking: () -> TunDescriptor?): Boolean {
        val oldDesc: TunDescriptor?
        val engaged: Boolean
        synchronized(lock) {
            oldDesc = blockingTun
            val result = runCatching { establishBlocking() }
            val desc = result.getOrNull()
            if (desc != null) {
                blockingTun = desc
                active = true
                statusValue = KillSwitchStatus.ACTIVE
                lastErrorValue = null
                engaged = true
            } else {
                blockingTun = null
                active = false
                statusValue = KillSwitchStatus.FAILED
                lastErrorValue = result.exceptionOrNull()?.message
                    ?: "Failed to establish blocking VPN interface"
                engaged = false
            }
        }
        if (oldDesc != null) {
            runCatching { oldDesc.close() }
        }
        return engaged
    }

    /**
     * Releases any held blocking TUN descriptor cleanly (closing it once) and
     * clears Kill Switch active state. Safe and idempotent.
     */
    fun disengage() {
        val toClose: TunDescriptor?
        synchronized(lock) {
            toClose = blockingTun
            blockingTun = null
            active = false
            statusValue = KillSwitchStatus.INACTIVE
            lastErrorValue = null
        }
        if (toClose != null) {
            runCatching { toClose.close() }
        }
    }
}

/**
 * Pure safety gates for the in-place automatic restart of an already RUNNING VPN
 * session. The restart must win against manual stop/revoke, profile changes, and
 * Kill Switch activation, and must never start from IDLE/FAILED/STARTING/STOPPING.
 */
object VpnRestartPolicy {
    fun canRestart(
        state: SessionState?,
        profileId: String,
        requestedProfileId: String,
        killSwitchActive: Boolean,
        stopping: Boolean,
        startInProgress: Boolean,
    ): Boolean {
        val requested = requestedProfileId.trim()
        if (requested.isEmpty() || stopping || killSwitchActive || startInProgress) return false
        if (state != SessionState.RUNNING) return false
        return profileId.trim() == requested
    }

    fun stillOwnsRestart(
        expectedGeneration: Long,
        currentGeneration: Long,
        stopping: Boolean,
        killSwitchActive: Boolean,
    ): Boolean = !stopping && !killSwitchActive && expectedGeneration == currentGeneration

    fun stopIsClean(snapshotState: SessionState?): Boolean = snapshotState == SessionState.IDLE
}

/**
 * Pure decision helpers for BootReceiver autostart and Android Always-on VPN
 * profile selection.
 */
object BootAutoConnectDecider {
    private const val ACTION_BOOT_COMPLETED = "android.intent.action.BOOT_COMPLETED"
    private const val ACTION_MY_PACKAGE_REPLACED = "android.intent.action.MY_PACKAGE_REPLACED"

    /**
     * BootReceiver runs after the first unlock and on app update only.
     * LOCKED_BOOT_COMPLETED is intentionally unsupported because prefs/secrets
     * are not direct-boot aware.
     */
    fun acceptsBootAction(action: String?): Boolean =
        action == ACTION_BOOT_COMPLETED || action == ACTION_MY_PACKAGE_REPLACED

    /**
     * Returns the profile ID to start on device boot, or null if boot
     * autostart should not run.
     */
    fun shouldAutoStartOnBoot(
        startOnBoot: Boolean,
        autoConnect: Boolean,
        selectedProfileId: String?,
        vpnPermissionGranted: Boolean,
    ): String? {
        if (!startOnBoot || !autoConnect || !vpnPermissionGranted) return null
        val id = selectedProfileId?.trim().orEmpty()
        return id.ifEmpty { null }
    }

    /**
     * Resolves which profile ID to start for an explicit or system Always-on
     * VPN start intent (`SERVICE_INTERFACE` / null action).
     */
    fun resolveAlwaysOnProfileId(
        intentProfileId: String?,
        persistedSelectedProfileId: String?,
        bootPrefsProfileId: String?,
        availableProfileIds: List<String>,
    ): String? {
        val candidates = listOf(
            intentProfileId?.trim().orEmpty(),
            persistedSelectedProfileId?.trim().orEmpty(),
            bootPrefsProfileId?.trim().orEmpty(),
        )
        for (cand in candidates) {
            if (cand.isNotEmpty() && (availableProfileIds.isEmpty() || cand in availableProfileIds)) {
                return cand
            }
        }
        return availableProfileIds.firstOrNull()?.takeIf { it.isNotBlank() }
    }
}
