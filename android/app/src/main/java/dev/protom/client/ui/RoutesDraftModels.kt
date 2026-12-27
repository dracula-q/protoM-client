package dev.protom.client.ui

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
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
