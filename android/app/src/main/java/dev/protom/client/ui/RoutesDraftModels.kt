package dev.protom.client.ui

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import dev.protom.client.state.PersistAck
import dev.protom.client.state.ProfileRuleSetLinkUi
import dev.protom.client.state.RouteDraftUi
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingApplyStatus
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RuleSetUi
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi

/** Unsaved personal routing rules for one edited profile. */
data class RouteRulesDraft(
    val rules: List<RouteRuleUi> = emptyList(),
    val defaultAction: String = "proxy",
)

/** One in-flight write per profile. Edits made while it is saving stay in a separate draft. */
internal data class RouteRulesSubmission(val draft: RouteRulesDraft, val previousAckSeq: Long) {
    internal data class Resolution(val clearDraft: Boolean)

    internal fun resolve(
        profileId: String,
        current: RouteRulesDraft?,
        persisted: RouteRulesDraft,
        persistedRevision: Long?,
        ack: PersistAck?,
    ): Resolution? {
        if (ack == null || ack.channel != SaveCommitLogic.routesChannel(profileId) || ack.seq <= previousAckSeq) {
            return null
        }
        val readBackRevision = ack.routingReadBackRevision
        // When returning to the editor, its last fetched profile may still be older than the ACK.
        if (ack.ok && readBackRevision != null && (persistedRevision == null || persistedRevision < readBackRevision)) {
            return null
        }
        // The store may return a canonicalized draft, not exactly the raw values sent by the editor.
        // If a *later* edit has superseded that confirmed revision, do not treat it as our own.
        val acknowledgedSnapshot = readBackRevision != null && persistedRevision == readBackRevision
        val confirmed = ack.ok && (acknowledgedSnapshot || persisted == draft)
        return Resolution(clearDraft = (confirmed && current == draft) || current == persisted)
    }
}

/** Unsaved split-tunnel domain/network draft, shared across route tabs. */
data class SplitDomainsDraft(
    val mode: SplitTunnelMode,
    val domains: List<String>,
    val cidrs: List<String>,
)

/** Unsaved split-tunnel app draft, shared across route tabs. */
data class SplitAppsDraft(
    val mode: SplitTunnelMode,
    val apps: List<String>,
)

fun SplitDomainsDraft.matches(persisted: SplitTunnelUi): Boolean =
    mode == persisted.mode && domains == persisted.domains && cidrs == persisted.cidrs

fun SplitAppsDraft.matches(persisted: SplitTunnelUi): Boolean =
    mode == persisted.mode && apps == persisted.apps

/**
 * A draft that matches the snapshot currently on disk is still the user's latest
 * value while a different write is outstanding. Dropping it would let the late
 * persisted result replace that edit and show Saved.
 */
fun shouldKeepExplicitDraft(matchesPersisted: Boolean, submittedOutstanding: Boolean): Boolean =
    submittedOutstanding || !matchesPersisted

fun RoutingConfigUi.toDraft(): RouteRulesDraft =
    RouteRulesDraft(rules = rules, defaultAction = defaultAction.ifEmpty { "proxy" })

/** Survives tab switches while composing a new personal rule without losing typed text. */
class NewRuleDraftHolder {
    var kind by mutableStateOf(RouteMatchKind.SUFFIX)
    var matcher by mutableStateOf("")
    var action by mutableStateOf("direct")
    var strict by mutableStateOf(false)
    var comment by mutableStateOf("")

    fun applyPending(draft: RouteDraftUi) {
        val raw = draft.domain.trim()
        val isCidr = raw.contains("/") || (raw.isNotEmpty() && raw.all { it.isDigit() || it == '.' || it == ':' })
        kind = if (isCidr) RouteMatchKind.CIDR else RouteMatchKind.SUFFIX
        matcher = raw
        action = draft.suggestedAction.ifBlank { "direct" }
        strict = false
        comment = ""
    }

    fun reset() {
        kind = RouteMatchKind.SUFFIX
        matcher = ""
        action = "direct"
        strict = false
        comment = ""
    }
}

/** Survives tab switches while composing a new rule set. */
class NewSetDraftHolder {
    var name by mutableStateOf("")
    var lines by mutableStateOf("")
    var remoteUrl by mutableStateOf("")

    fun reset() {
        name = ""
        lines = ""
        remoteUrl = ""
    }
}

/** Unsaved edits of an existing rule set, preserved across route tab switches. */
class RuleSetEditDraftHolder {
    var editingSetId by mutableStateOf<String?>(null)
    var lines by mutableStateOf("")
    var remoteUrl by mutableStateOf("")

    fun clear() {
        editingSetId = null
        lines = ""
        remoteUrl = ""
    }
}

/**
 * Screen-level routing drafts. Remembered by the app shell so switching bottom
 * tabs (which disposes the Routes screen) never loses unsaved user input.
 */
class RoutesScreenState {
    var showNewRuleEditor by mutableStateOf(false)
    var showNewSetEditor by mutableStateOf(false)
    var addRequestKey by mutableIntStateOf(0)
    val newRuleDraft = NewRuleDraftHolder()
    val newSetDraft = NewSetDraftHolder()
    val ruleSetEditDraft = RuleSetEditDraftHolder()
    val rulesDrafts = mutableStateMapOf<String, RouteRulesDraft>()
    var domainsDraft by mutableStateOf<SplitDomainsDraft?>(null)
    var appsDraft by mutableStateOf<SplitAppsDraft?>(null)
    internal val rulesSubmitted = mutableStateMapOf<String, RouteRulesSubmission>()
    var domainsSubmitted by mutableStateOf<SplitDomainsDraft?>(null)
    var domainsSubmittedAckSeq by mutableLongStateOf(0L)
    var appsSubmitted by mutableStateOf<SplitAppsDraft?>(null)
    var appsSubmittedAckSeq by mutableLongStateOf(0L)
}

/**
 * Pure routing UI decisions used by RoutesScreen and JVM regression tests.
 */
object RoutesScreenLogic {

    enum class StatusBadge { UNSAVED, ACTIVE, PENDING_APPLY, SAVED }

    fun statusBadge(hasUnsaved: Boolean, effectiveStatus: RoutingApplyStatus): StatusBadge = when {
        hasUnsaved -> StatusBadge.UNSAVED
        effectiveStatus == RoutingApplyStatus.ACTIVE -> StatusBadge.ACTIVE
        effectiveStatus == RoutingApplyStatus.PENDING_APPLY -> StatusBadge.PENDING_APPLY
        else -> StatusBadge.SAVED
    }

    /**
     * The save footer only uses the unsaved-changes caption for a dirty draft.
     * The app-level notification is the only success feedback.
     */
    fun showsUnsavedBannerCaption(hasUnsaved: Boolean): Boolean = hasUnsaved

    /**
     * The profile badge still reports unsaved, active, and pending-apply states.
     * Nothing needs to be shown inside the editor for an already-saved profile.
     */
    fun showsProfileStatusBadge(badge: StatusBadge): Boolean = badge != StatusBadge.SAVED

    /**
     * Per-rule outbound actions. Single-server profiles must not show a meaningless
     * per-server pin; multi-server profiles keep the explicit server choices.
     */
    fun outboundActions(serverNames: List<String>): List<String> {
        val base = mutableListOf("proxy", "direct", "block")
        val distinctServers = serverNames.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
        if (distinctServers.size > 1) {
            distinctServers.forEach { base.add("server:$it") }
        }
        return base
    }

    fun singleServerName(serverNames: List<String>): String? =
        serverNames.map { it.trim() }.filter { it.isNotEmpty() }.distinct().singleOrNull()

    fun isVpnCatchAll(action: String): Boolean {
        val norm = action.trim().lowercase()
        return norm.isEmpty() || norm == "proxy" || norm == "server" || norm.startsWith("server:")
    }

    /** Slider index for Other traffic: VPN / Direct / Block. Server pins stay on VPN. */
    fun catchAllSliderIndex(action: String): Int = when (action.trim().lowercase()) {
        "direct" -> 1
        "block" -> 2
        else -> 0
    }

    /**
     * Unique catch-all choices that the VPN/Direct/Block slider does not cover:
     * profile balancer plus each server, only when the profile has several servers.
     */
    fun catchAllServerChoices(serverNames: List<String>): List<String> {
        val distinct = serverNames.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
        if (distinct.size <= 1) return emptyList()
        return listOf("proxy") + distinct.map { "server:$it" }
    }

    fun catchAllActionAfterSlider(index: Int, current: String, serverNames: List<String>): String = when (index) {
        1 -> "direct"
        2 -> "block"
        else -> if (isVpnCatchAll(current)) current.trim().ifEmpty { "proxy" } else "proxy"
    }.let { next ->
        if (next.startsWith("server:", ignoreCase = true)) {
            val choices = catchAllServerChoices(serverNames)
            if (choices.isEmpty() || choices.any { it.equals(next, ignoreCase = true) }) next else "proxy"
        } else {
            next
        }
    }

    fun isRuleSetAttached(link: ProfileRuleSetLinkUi?, attachmentStatus: String): Boolean =
        link != null || attachmentStatus == "active" || attachmentStatus == "attached_disabled"

    /**
     * Checkbox state for the selected profile: an unattached set is always unchecked,
     * even if its global enabled flag is true. Per-profile links override the status.
     */
    fun ruleSetChecked(link: ProfileRuleSetLinkUi?, attachmentStatus: String, ruleSetEnabled: Boolean = true): Boolean = when {
        link != null -> link.enabled
        attachmentStatus == "active" -> true
        attachmentStatus == "attached_disabled" -> false
        else -> false
    }

    fun ruleSetAction(link: ProfileRuleSetLinkUi?, ruleSet: RuleSetUi): String =
        link?.action?.takeIf { it.isNotBlank() }
            ?: ruleSet.defaultAction.takeIf { it.isNotBlank() }
            ?: "direct"

    fun ruleSetUpdateVisible(ruleSet: RuleSetUi): Boolean =
        ruleSet.remoteUrl.isNotBlank() || ruleSet.remoteUrls.isNotEmpty()
}
