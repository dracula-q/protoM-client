package dev.protom.client.ui

import android.view.HapticFeedbackConstants
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.zIndex
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ProfileRuleSetLinkUi
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingApplyStatus
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RoutingConflictUi
import dev.protom.client.state.RoutingPresetUi
import dev.protom.client.state.RuleSetUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import java.util.Locale
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.testTag

data class RoutesScreenCallbacks(
    val onSelectTab: (RulesTab) -> Unit,
    val onSelectProfile: (String) -> Unit,
    val onSaveProfileRouting: (profileId: String, routing: RoutingConfigUi) -> Unit,
    val onPreviewProfileRouting: (profileId: String, routing: RoutingConfigUi) -> Unit = { _, _ -> },
    val onReloadActiveRouting: () -> Unit = {},
    val onReconnectActiveSession: () -> Unit = {},
    val onEvaluateRoute: (profileId: String, host: String) -> Unit,
    val onEvaluateDraftRoute: (profileId: String, routing: RoutingConfigUi, host: String) -> Unit = { pid, _, host ->
        onEvaluateRoute(pid, host)
    },
    val onConsumePendingDraft: () -> Unit,
    val onSaveRuleSet: (RuleSetUi) -> Unit,
    val onDeleteRuleSet: (String) -> Unit,
    val onDuplicateRuleSet: (ruleSetId: String, newName: String) -> Unit = { _, _ -> },
    val onOpenRuleSetFile: ((String) -> Unit) -> Unit = {},
    val onPreviewRemoteRuleSet: (ruleSetId: String, remoteUrl: String) -> Unit = { _, _ -> },
    val onApplyRemoteRuleSet: (ruleSetId: String, remoteUrl: String) -> Unit = { _, _ -> },
    val onClearRemoteRuleSetPreview: () -> Unit = {},
    val onApplyRoutingPreset: (profileId: String, presetId: String) -> Unit = { _, _ -> },
    val onApplyRoutingLayer: (profileId: String, presetId: String, matchesOnly: Boolean, catchAllChoice: String) -> Unit = { pid, presetId, _, _ ->
        onApplyRoutingPreset(pid, presetId)
    },
    val onToggleRoutingLayer: (profileId: String, layerId: String, enabled: Boolean) -> Unit = { _, _, _ -> },
    val onRemoveRoutingLayer: (profileId: String, layerId: String) -> Unit = { _, _ -> },
    val onSetProfileRuleSetLink: (profileId: String, link: ProfileRuleSetLinkUi) -> Unit = { _, _ -> },
    val onAttachRuleSet: (profileId: String, ruleSetId: String, attach: Boolean) -> Unit = { _, _, _ -> },
    val onSetRuleSetEnabled: (ruleSetId: String, enabled: Boolean) -> Unit = { _, _ -> },
    val onSetRuleSetMirror: (mirror: String) -> Unit = {},
    val onSearchRoutingCatalog: (query: String) -> Unit = {},
    val onMigrateLegacyAntiZapret: (target: String) -> Unit = {},
    val onOpenProfileSettings: (String) -> Unit = {},
    val onSaveSplitTunnel: (SplitTunnelUi) -> Unit,
    val onRefreshInstalledApps: () -> Unit,
)

enum class RouteMatchKind {
    EXACT,
    SUFFIX,
    KEYWORD,
    CIDR,
    RULESET,
}

data class RuleSetParseReport(
    val ruleSet: RuleSetUi,
    val duplicateCount: Int,
    val invalidLines: List<Int>,
)

/**
 * Pure F03 rule-list ordering, match-type conversion, shadow/unreachable detection,
 * and lossless RuleSet parsing logic (100% JVM unit-testable).
 */
object RouteRuleEditorLogic {

    val QUICK_DOMAIN_ZONES: List<String> = listOf(".ru", ".рф", ".ir", ".cn")

    val DEFAULT_ROUTING_PRESETS: List<RoutingPresetUi> = listOf(
        RoutingPresetUi(
            id = "preset-global-proxy",
            nameEn = "Global Proxy",
            nameRu = "Весь трафик через VPN",
            descriptionEn = "Proxy all internet traffic, bypass LAN & private addresses.",
            descriptionRu = "Весь интернет через VPN, локальная сеть напрямую.",
            defaultRouteAction = "proxy",
            ruleSetIds = listOf("builtin-bypass-lan"),
        ),
        RoutingPresetUi(
            id = "preset-bypass-russia",
            nameEn = "Bypass Russia",
            nameRu = "Без РФ (RU напрямую)",
            descriptionEn = "Route Russian sites (.ru, .рф, banks, Gov) directly; everything else via VPN.",
            descriptionRu = "Российские сайты (.ru, .рф, банки, Госуслуги) напрямую, остальное через VPN.",
            defaultRouteAction = "proxy",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-bypass-ru"),
        ),
        RoutingPresetUi(
            id = "preset-proxy-antizapret",
            nameEn = "Proxy AntiZapret",
            nameRu = "Прокси AntiZapret",
            descriptionEn = "Connect directly by default; route AntiZapret blocked sites (antizapret.srs) via VPN.",
            descriptionRu = "По умолчанию напрямую; заблокированные сайты AntiZapret (antizapret.srs) через VPN.",
            defaultRouteAction = "direct",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-proxy-antizapret"),
        ),
        RoutingPresetUi(
            id = "preset-proxy-refilter",
            nameEn = "Proxy Re:filter",
            nameRu = "Прокси Re:filter",
            descriptionEn = "Connect directly by default; route Re:filter blocked domains & IPs via VPN.",
            descriptionRu = "По умолчанию напрямую; домены и IP из Re:filter через VPN.",
            defaultRouteAction = "direct",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-proxy-refilter"),
        ),
        RoutingPresetUi(
            id = "preset-proxy-ru-blocked",
            nameEn = "Proxy Russia Blocked",
            nameRu = "Только заблокированные (РФ)",
            descriptionEn = "Connect directly by default; route RunetFreedom blocked domains & IPs via VPN.",
            descriptionRu = "По умолчанию напрямую; заблокированные домены и IP (RunetFreedom) через VPN.",
            defaultRouteAction = "direct",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-proxy-ru-blocked"),
        ),
        RoutingPresetUi(
            id = "preset-bypass-iran",
            nameEn = "Bypass Iran",
            nameRu = "Без Ирана (IR напрямую)",
            descriptionEn = "Route Iranian domestic sites (.ir, GeoSite/GeoIP IR) directly; rest via VPN.",
            descriptionRu = "Иранские сервисы (.ir, GeoSite/GeoIP IR) напрямую, остальное через VPN.",
            defaultRouteAction = "proxy",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-bypass-iran"),
        ),
        RoutingPresetUi(
            id = "preset-bypass-china",
            nameEn = "Bypass China",
            nameRu = "Без Китая (CN напрямую)",
            descriptionEn = "Route Chinese domestic sites (.cn, GeoSite/GeoIP CN) directly; rest via VPN.",
            descriptionRu = "Китайские сервисы (.cn, GeoSite/GeoIP CN) напрямую, остальное через VPN.",
            defaultRouteAction = "proxy",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-bypass-china"),
        ),
        RoutingPresetUi(
            id = "preset-proxy-china-blocked",
            nameEn = "Proxy China Blocked",
            nameRu = "Заблокированные (CN)",
            descriptionEn = "Connect directly by default; route GFW-blocked domains & IPs via VPN.",
            descriptionRu = "По умолчанию напрямую; заблокированные в Китае домены и IP через VPN.",
            defaultRouteAction = "direct",
            ruleSetIds = listOf("builtin-bypass-lan", "builtin-proxy-china-blocked"),
        ),
    )

    fun isRussianLocale(settingsLanguage: String): Boolean = when (settingsLanguage.trim().lowercase(Locale.ROOT)) {
        "ru" -> true
        "en" -> false
        else -> Locale.getDefault().language.lowercase(Locale.ROOT).startsWith("ru")
    }

    fun moveRule(rules: List<RouteRuleUi>, fromIndex: Int, toIndex: Int): List<RouteRuleUi> {
        if (fromIndex !in rules.indices || toIndex !in rules.indices || fromIndex == toIndex) {
            return rules
        }
        val copy = rules.toMutableList()
        val item = copy.removeAt(fromIndex)
        copy.add(toIndex, item)
        return copy
    }

    fun matchKindOf(rule: RouteRuleUi): RouteMatchKind = when {
        rule.ruleSets.isNotEmpty() -> RouteMatchKind.RULESET
        rule.cidrs.isNotEmpty() -> RouteMatchKind.CIDR
        rule.domainKeywords.isNotEmpty() -> RouteMatchKind.KEYWORD
        rule.domainSuffixes.isNotEmpty() -> RouteMatchKind.SUFFIX
        rule.domains.any { it.startsWith("full:", ignoreCase = true) || it.startsWith("exact:", ignoreCase = true) } ->
            RouteMatchKind.EXACT
        rule.domains.any { it.startsWith("keyword:", ignoreCase = true) } -> RouteMatchKind.KEYWORD
        rule.domains.any { it.startsWith("suffix:", ignoreCase = true) } -> RouteMatchKind.SUFFIX
        rule.domains.isNotEmpty() -> RouteMatchKind.EXACT
        else -> RouteMatchKind.SUFFIX
    }

    fun matchValueOf(rule: RouteRuleUi): String {
        val raw = when (matchKindOf(rule)) {
            RouteMatchKind.RULESET -> rule.ruleSets.firstOrNull().orEmpty()
            RouteMatchKind.CIDR -> rule.cidrs.firstOrNull().orEmpty()
            RouteMatchKind.KEYWORD -> rule.domainKeywords.firstOrNull()
                ?: rule.domains.firstOrNull()?.substringAfter(':').orEmpty()
            RouteMatchKind.SUFFIX -> rule.domainSuffixes.firstOrNull()
                ?: rule.domains.firstOrNull()?.substringAfter(':').orEmpty()
            RouteMatchKind.EXACT -> rule.domains.firstOrNull()
                ?.removePrefix("full:")
                ?.removePrefix("exact:")
                .orEmpty()
        }
        return raw.trim()
    }

    fun buildRule(
        id: String,
        kind: RouteMatchKind,
        value: String,
        action: String,
        enabled: Boolean = true,
        strict: Boolean = false,
        serverId: String = "",
        comment: String = "",
    ): RouteRuleUi {
        val clean = value.trim()
        val label = comment.trim().ifEmpty { clean }
        return RouteRuleUi(
            id = id.ifBlank { "rule-${System.nanoTime()}" },
            name = label,
            enabled = enabled,
            strict = strict,
            serverId = serverId,
            comment = comment.trim(),
            domains = if (kind == RouteMatchKind.EXACT) listOf("full:$clean") else emptyList(),
            domainSuffixes = if (kind == RouteMatchKind.SUFFIX) listOf(clean.trimStart('.')) else emptyList(),
            domainKeywords = if (kind == RouteMatchKind.KEYWORD) listOf(clean) else emptyList(),
            cidrs = if (kind == RouteMatchKind.CIDR) listOf(clean) else emptyList(),
            ruleSets = if (kind == RouteMatchKind.RULESET) listOf(clean) else emptyList(),
            action = action.ifBlank { "proxy" },
        )
    }

    /**
     * Returns the 0-based index of an earlier enabled rule that completely shadows
     * `rules[index]`, or null if the rule is reachable.
     */
    fun findShadowingRuleIndex(rules: List<RouteRuleUi>, index: Int): Int? {
        if (index !in rules.indices) return null
        val target = rules[index]
        if (!target.enabled) return null
        val tKind = matchKindOf(target)
        val tVal = matchValueOf(target).lowercase(Locale.ROOT)
        if (tVal.isEmpty()) return null

        for (i in 0 until index) {
            val prev = rules[i]
            if (!prev.enabled) continue
            val pKind = matchKindOf(prev)
            val pVal = matchValueOf(prev).lowercase(Locale.ROOT)
            if (pVal.isEmpty()) continue
            val shadows = when {
                pKind == tKind && pVal == tVal -> true
                pKind == RouteMatchKind.SUFFIX && (tKind == RouteMatchKind.EXACT || tKind == RouteMatchKind.SUFFIX) ->
                    tVal == pVal || tVal.endsWith(".$pVal")
                pKind == RouteMatchKind.KEYWORD && (tKind == RouteMatchKind.EXACT || tKind == RouteMatchKind.SUFFIX || tKind == RouteMatchKind.KEYWORD) ->
                    tVal.contains(pVal)
                else -> false
            }
            if (shadows) return i
        }
        return null
    }

    /**
     * Pure pre-save conflict detector covering OS-excluded apps vs server-pinning rules,
     * Kill Switch vs direct rules, and shadowed rules (R1).
     */
    fun detectLocalConflicts(
        rules: List<RouteRuleUi>,
        defaultAction: String,
        splitTunnel: SplitTunnelUi,
        killSwitchEnabled: Boolean,
    ): List<RoutingConflictUi> {
        val out = mutableListOf<RoutingConflictUi>()
        val hasServerPin = defaultAction.startsWith("server:", ignoreCase = true) ||
            rules.any { it.enabled && it.action.startsWith("server:", ignoreCase = true) }
        val hasOsExcludedApps = (splitTunnel.mode == SplitTunnelMode.EXCLUDE && splitTunnel.apps.isNotEmpty()) ||
            (splitTunnel.mode == SplitTunnelMode.INCLUDE && splitTunnel.apps.isNotEmpty())
        if (hasServerPin && hasOsExcludedApps) {
            out.add(
                RoutingConflictUi(
                    code = "os_excluded_vs_server_pin",
                    severity = "warning",
                )
            )
        }
        val hasDirectRule = defaultAction.equals("direct", ignoreCase = true) ||
            rules.any { it.enabled && it.action.equals("direct", ignoreCase = true) }
        if (killSwitchEnabled && hasDirectRule) {
            out.add(
                RoutingConflictUi(
                    code = "kill_switch_vs_direct",
                    severity = "warning",
                )
            )
        }
        return out
    }

    fun validateRuleSetLines(
        id: String,
        name: String,
        raw: String,
        existing: RuleSetUi? = null,
    ): RuleSetParseReport {
        val domains = mutableListOf<String>()
        val suffixes = mutableListOf<String>()
        val keywords = mutableListOf<String>()
        val cidrs = mutableListOf<String>()
        var duplicates = 0
        val invalidLines = mutableListOf<Int>()

        raw.lines().forEachIndexed { idx, rawLine ->
            val line = rawLine.trim()
            if (line.isEmpty() || line.startsWith("#") || line.startsWith("//")) return@forEachIndexed
            val lineNo = idx + 1
            val lower = line.lowercase(Locale.ROOT)
            when {
                lower.startsWith("suffix:") || lower.startsWith("domain:") -> {
                    val v = line.substringAfter(':').trim().trimStart('.')
                    if (v.isEmpty() || v.contains(' ')) {
                        invalidLines.add(lineNo)
                    } else if (v in suffixes) {
                        duplicates++
                    } else {
                        suffixes.add(v)
                    }
                }
                lower.startsWith("keyword:") -> {
                    val v = line.substringAfter(':').trim()
                    if (v.isEmpty()) {
                        invalidLines.add(lineNo)
                    } else if (v in keywords) {
                        duplicates++
                    } else {
                        keywords.add(v)
                    }
                }
                lower.startsWith("exact:") || lower.startsWith("full:") -> {
                    val v = line.substringAfter(':').trim()
                    if (v.isEmpty() || v.contains(' ')) {
                        invalidLines.add(lineNo)
                    } else if (v in domains) {
                        duplicates++
                    } else {
                        domains.add(v)
                    }
                }
                lower.startsWith("cidr:") || lower.startsWith("ip:") -> {
                    val v = line.substringAfter(':').trim()
                    val norm = UiFormat.normalizeCidr(v)
                    if (norm == null) {
                        invalidLines.add(lineNo)
                    } else if (v in cidrs || norm in cidrs) {
                        duplicates++
                    } else {
                        cidrs.add(v)
                    }
                }
                line.startsWith("+.") || line.startsWith("*.") || line.startsWith(".") -> {
                    val v = line.removePrefix("+.").removePrefix("*.").trimStart('.')
                    if (v.isEmpty() || v.contains(' ')) {
                        invalidLines.add(lineNo)
                    } else if (v in suffixes) {
                        duplicates++
                    } else {
                        suffixes.add(v)
                    }
                }
                line.contains("/") || line.all { it.isDigit() || it == '.' || it == ':' } -> {
                    if (UiFormat.normalizeCidr(line) == null) {
                        invalidLines.add(lineNo)
                    } else if (line in cidrs) {
                        duplicates++
                    } else {
                        cidrs.add(line)
                    }
                }
                else -> {
                    // Bare domain matches itself and all subdomains (suffix), matching Go/Desktop InspectRuleSetLines.
                    if (line.contains(' ')) {
                        invalidLines.add(lineNo)
                    } else if (line in suffixes) {
                        duplicates++
                    } else {
                        suffixes.add(line)
                    }
                }
            }
        }

        val safeRemoteUrl = existing?.remoteUrl?.takeUnless { it.contains("[REDACTED]") }.orEmpty()
        val safeRemoteUrls = existing?.remoteUrls?.filterNot { it.contains("[REDACTED]") }.orEmpty()
        val rs = RuleSetUi(
            id = id,
            name = name,
            description = existing?.description ?: "",
            builtIn = existing?.builtIn ?: false,
            enabled = existing?.enabled ?: true,
            defaultAction = existing?.defaultAction ?: "",
            attachmentStatus = existing?.attachmentStatus ?: "not_attached",
            domains = domains,
            domainSuffixes = suffixes,
            domainKeywords = keywords,
            cidrs = cidrs,
            apps = existing?.apps ?: emptyList(),
            usedByProfiles = existing?.usedByProfiles ?: emptyList(),
            remoteUrl = safeRemoteUrl,
            remoteUrls = safeRemoteUrls,
            coverageSummary = existing?.coverageSummary ?: "",
            coverageSummaryEn = existing?.coverageSummaryEn ?: "",
            coverageSummaryRu = existing?.coverageSummaryRu ?: "",
            sourceVersion = existing?.sourceVersion ?: "",
            sourceLicense = existing?.sourceLicense ?: "",
            lastFetchedAt = existing?.lastFetchedAt ?: "",
        )
        return RuleSetParseReport(
            ruleSet = rs,
            duplicateCount = duplicates,
            invalidLines = invalidLines,
        )
    }
}
// Until a versioned snapshot for this exact profile loads, the empty fallback is not editable.
private fun ClientUiState.loadedPersonalRulesDetail() =
    editingProfileDetail?.takeIf { it.id == editingRoutesProfile?.id && it.revision > 0L }

/**
 * Android Routing screen: personal rules, combined Domains & Sets tab, and per-app split tunnel.
 * Keeps personal rules distinct from ready rule sets and clearly labels where matches and
 * unmatched traffic go.
 */
@Composable
fun RoutesScreen(
    uiState: ClientUiState,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
    state: RoutesScreenState? = null,
) {
    val screenState = state ?: remember { RoutesScreenState() }
    val tabLabels = listOf(
        stringResource(R.string.routes_tab_rules_personal),
        stringResource(R.string.routes_tab_lists),
        stringResource(R.string.routes_tab_apps),
    )
    val combinedTab = uiState.activeRulesTab == RulesTab.DOMAINS || uiState.activeRulesTab == RulesTab.SETS
    val selectedTabIndex = RoutingTabs.index(uiState.activeRulesTab)
    val selectRoutingTab: (Int) -> Unit = { index ->
        RoutingTabs.at(index)?.let(callbacks.onSelectTab)
    }

    LaunchedEffect(uiState.pendingRouteDraft) {
        val draft = uiState.pendingRouteDraft
        if (draft != null) {
            screenState.newRuleDraft.applyPending(draft)
            screenState.showNewRuleEditor = true
            screenState.addRequestKey++
        }
    }
    LaunchedEffect(uiState.settings.splitTunnel, uiState.persistAck, uiState.persistAcks) {
        val persisted = uiState.settings.splitTunnel
        val splitAck = uiState.persistAckFor(SaveCommitLogic.CHANNEL_SPLIT)
        var domainsSubmitted = screenState.domainsSubmitted
        val domainsFailed = splitAck != null && !splitAck.ok && splitAck.seq > screenState.domainsSubmittedAckSeq
        if (domainsSubmitted != null && (domainsSubmitted.matches(persisted) || domainsFailed)) {
            screenState.domainsSubmitted = null
            domainsSubmitted = null
        }
        var appsSubmitted = screenState.appsSubmitted
        val appsFailed = splitAck != null && !splitAck.ok && splitAck.seq > screenState.appsSubmittedAckSeq
        if (appsSubmitted != null && (appsSubmitted.matches(persisted) || appsFailed)) {
            screenState.appsSubmitted = null
            appsSubmitted = null
        }
        val d = screenState.domainsDraft
        if (d != null && d.matches(persisted) && domainsSubmitted == null) {
            screenState.domainsDraft = null
        }
        val a = screenState.appsDraft
        if (a != null && a.matches(persisted) && appsSubmitted == null) {
            screenState.appsDraft = null
        }
    }

    val density = LocalDensity.current
    val imeVisible = WindowInsets.ime.getBottom(density) > 0
    val onAddClick: () -> Unit = {
        when (uiState.activeRulesTab) {
            RulesTab.RULES -> {
                screenState.showNewRuleEditor = true
                screenState.addRequestKey++
            }
            RulesTab.DOMAINS, RulesTab.SETS -> {
                screenState.showNewSetEditor = true
                screenState.addRequestKey++
            }
            RulesTab.APPS -> Unit
        }
    }
    val showAddButton = combinedTab ||
        (uiState.activeRulesTab == RulesTab.RULES && uiState.loadedPersonalRulesDetail() != null)

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase)
            .imePadding(),
    ) {
        val compactHeight = maxHeight < 480.dp
        val landscape = maxWidth > maxHeight
        val compactHeader = imeVisible || (landscape && compactHeight)
        val hideTabsForIme = imeVisible && (uiState.activeRulesTab == RulesTab.APPS || combinedTab)
        Column(modifier = Modifier.fillMaxSize()) {
            if (!compactHeader) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(PmSize.TopBarHeight)
                        .padding(start = gutter, end = (gutter - 8.dp).coerceAtLeast(8.dp)),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = stringResource(R.string.routes_title),
                        style = PmType.PageTitle,
                        modifier = Modifier
                            .weight(1f)
                            .semantics { heading() },
                    )
                    if (showAddButton) {
                        PmIconButton(
                            iconRes = R.drawable.ic_pm_add,
                            contentDescription = stringResource(R.string.action_add),
                            onClick = onAddClick,
                            iconSize = 24.dp,
                            modifier = Modifier.testTag("routes_header_add"),
                        )
                    }
                }

                PmUnderlineTabs(
                    tabs = tabLabels,
                    selectedIndex = selectedTabIndex,
                    onSelect = selectRoutingTab,
                    modifier = Modifier.padding(horizontal = gutter),
                )
            } else if (!hideTabsForIme) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = gutter),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    PmUnderlineTabs(
                        tabs = tabLabels,
                        selectedIndex = selectedTabIndex,
                        onSelect = selectRoutingTab,
                        modifier = Modifier.weight(1f),
                    )
                    if (showAddButton) {
                        PmIconButton(
                            iconRes = R.drawable.ic_pm_add,
                            contentDescription = stringResource(R.string.action_add),
                            onClick = onAddClick,
                            iconSize = 24.dp,
                            modifier = Modifier.testTag("routes_header_add"),
                        )
                    }
                }
            }

            if (!imeVisible) {
                // This empty sibling is reserved for navigation between the app's main sections.
                // Routing subtabs themselves switch only through their tab buttons.
                Spacer(
                    modifier = Modifier.fillMaxWidth()
                        .padding(horizontal = gutter)
                        .height(if (compactHeader) PmSpace.s5 else PmSpace.s7)
                        .mainSectionSwipeSpace("main_swipe_rules_blank"),
                )
            }

            RoutingTabPane(
                index = selectedTabIndex,
                animate = !imeVisible,
                modifier = Modifier.weight(1f).fillMaxWidth(),
            ) {
                when (uiState.activeRulesTab) {
                    RulesTab.RULES -> ProfileRulesPane(
                        uiState = uiState,
                        showNewRuleEditor = screenState.showNewRuleEditor,
                        newRuleDraft = screenState.newRuleDraft,
                        rulesDrafts = screenState.rulesDrafts,
                        rulesSubmitted = screenState.rulesSubmitted,
                        onRulesDraftChange = { pid, draft ->
                            if (draft == null) screenState.rulesDrafts.remove(pid) else screenState.rulesDrafts[pid] = draft
                        },
                        onRulesSubmitted = { pid, submission ->
                            if (submission == null) screenState.rulesSubmitted.remove(pid)
                            else screenState.rulesSubmitted[pid] = submission
                        },
                        addRequestKey = screenState.addRequestKey,
                        onDismissNewRule = {
                            screenState.showNewRuleEditor = false
                            callbacks.onConsumePendingDraft()
                        },
                        callbacks = callbacks,
                        gutter = gutter,
                        modifier = Modifier.fillMaxSize(),
                    )
                    RulesTab.DOMAINS, RulesTab.SETS -> RoutesListsPane(
                        uiState = uiState,
                        callbacks = callbacks,
                        gutter = gutter,
                        imeVisible = imeVisible,
                        showNewSetEditor = screenState.showNewSetEditor,
                        newSetDraft = screenState.newSetDraft,
                        setEditDraft = screenState.ruleSetEditDraft,
                        onDismissNewSet = { screenState.showNewSetEditor = false },
                        addRequestKey = screenState.addRequestKey,
                        domainsDraft = screenState.domainsDraft,
                        domainsSubmitted = screenState.domainsSubmitted,
                        onDomainsDraftChange = { screenState.domainsDraft = it },
                        onDomainsSubmitted = { draft ->
                            screenState.domainsSubmitted = draft
                            screenState.domainsSubmittedAckSeq =
                                uiState.persistAckFor(SaveCommitLogic.CHANNEL_SPLIT)?.seq ?: 0L
                        },
                        modifier = Modifier.fillMaxSize(),
                    )
                    RulesTab.APPS -> AppsSplitPane(
                        uiState = uiState,
                        callbacks = callbacks,
                        gutter = gutter,
                        imeVisible = imeVisible,
                        appsDraft = screenState.appsDraft,
                        appsSubmitted = screenState.appsSubmitted,
                        onAppsDraftChange = { screenState.appsDraft = it },
                        onAppsSubmitted = { draft ->
                            screenState.appsSubmitted = draft
                            screenState.appsSubmittedAckSeq =
                                uiState.persistAckFor(SaveCommitLogic.CHANNEL_SPLIT)?.seq ?: 0L
                        },
                        modifier = Modifier.fillMaxSize(),
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProfileRulesPane(
    uiState: ClientUiState,
    showNewRuleEditor: Boolean,
    newRuleDraft: NewRuleDraftHolder,
    rulesDrafts: Map<String, RouteRulesDraft>,
    rulesSubmitted: Map<String, RouteRulesSubmission>,
    onRulesDraftChange: (String, RouteRulesDraft?) -> Unit,
    onRulesSubmitted: (String, RouteRulesSubmission?) -> Unit,
    addRequestKey: Int,
    onDismissNewRule: () -> Unit,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val selectedProfile = uiState.editingRoutesProfile ?: uiState.activeProfile ?: uiState.profiles.firstOrNull()
    val activeSessionProfile = uiState.activeSessionProfile
    val editingDiffersFromActive = activeSessionProfile != null && selectedProfile != null && activeSessionProfile.id != selectedProfile.id
    val detail = uiState.loadedPersonalRulesDetail()
    val persistedRouting = detail?.routing ?: RoutingConfigUi()
    val persistedDraft = persistedRouting.toDraft()
    val profileId = selectedProfile?.id.orEmpty()
    val storedDraft = rulesDrafts[profileId]
    val submission = rulesSubmitted[profileId]
    val ack = uiState.persistAckFor(SaveCommitLogic.routesChannel(profileId))
    val resolution = submission?.resolve(profileId, storedDraft, persistedDraft, detail?.revision, ack)
    val draft = if (resolution?.clearDraft == true) persistedDraft else storedDraft ?: persistedDraft
    val draftRules = draft.rules
    val draftDefaultAction = draft.defaultAction
    val hasUnsaved = detail != null && draft != persistedDraft
    val saving = submission != null && resolution == null
    val isRussian = RouteRuleEditorLogic.isRussianLocale(uiState.settings.language)

    fun updateDraft(newRules: List<RouteRuleUi> = draftRules, newDefault: String = draftDefaultAction) {
        if (profileId.isBlank() || detail == null) return
        val cleanDefault = newDefault.ifEmpty { "proxy" }
        val next = RouteRulesDraft(newRules, cleanDefault)
        val matchesPersisted = next == persistedDraft
        if (shouldKeepExplicitDraft(matchesPersisted, rulesSubmitted[profileId] != null)) {
            onRulesDraftChange(profileId, next)
        } else {
            onRulesDraftChange(profileId, null)
        }
    }

    LaunchedEffect(profileId, detail != null, submission, storedDraft, persistedDraft, resolution) {
        if (detail == null || rulesSubmitted[profileId] != submission) return@LaunchedEffect
        val latestDraft = rulesDrafts[profileId]
        val settled = submission?.resolve(profileId, latestDraft, persistedDraft, detail.revision, ack)
        if (settled != null) {
            if (settled.clearDraft) onRulesDraftChange(profileId, null)
            onRulesSubmitted(profileId, null)
        } else if (submission == null && latestDraft != null && latestDraft == persistedDraft) {
            onRulesDraftChange(profileId, null)
        }
    }

    // Keys move with the rule, never with the visible slot. Matchers with no
    // stored ID still get a stable local key while their immutable draft moves.
    val ruleKeys = remember(draftRules) {
        val occurrences = mutableMapOf<String, Int>()
        draftRules.map { rule ->
            val base = if (rule.id.isNotBlank()) "rule:${rule.id}" else "legacy-rule:${rule.hashCode()}"
            val occurrence = occurrences.getOrDefault(base, 0)
            occurrences[base] = occurrence + 1
            "$base#$occurrence"
        }
    }
    val ruleIndexByKey = remember(ruleKeys) { ruleKeys.withIndex().associate { it.value to it.index } }
    val currentReorderRules by rememberUpdatedState(draftRules)
    val currentRuleIndexByKey by rememberUpdatedState(ruleIndexByKey)
    val updateReorderDraft by rememberUpdatedState<(List<RouteRuleUi>) -> Unit>({ updateDraft(newRules = it) })

    var expandedRuleKey by remember(profileId) { mutableStateOf<String?>(null) }
    var draggingRuleKey by remember(profileId) { mutableStateOf<String?>(null) }
    var draggedRuleTop by remember(profileId) { mutableFloatStateOf(0f) }
    var catchAllExpanded by remember { mutableStateOf(false) }
    var conflictsExpanded by remember { mutableStateOf(false) }
    var routeCheckExpanded by remember { mutableStateOf(false) }
    var testDomain by remember { mutableStateOf("") }
    val listState = rememberLazyListState()
    val matcherFocusRequester = remember { FocusRequester() }
    val view = LocalView.current
    val density = LocalDensity.current
    val reducedMotion = rememberReducedMotion()

    LaunchedEffect(newRuleDraft.kind, uiState.ruleSets) {
        if (newRuleDraft.kind == RouteMatchKind.RULESET && uiState.ruleSets.isNotEmpty() && newRuleDraft.matcher.isBlank()) {
            newRuleDraft.matcher = uiState.ruleSets.first().id
        }
    }

    LaunchedEffect(addRequestKey, detail != null) {
        if (addRequestKey > 0 && showNewRuleEditor && detail != null) {
            listState.scrollToItem(0)
            withFrameNanos { }
            runCatching { matcherFocusRequester.requestFocus() }
        }
    }

    val serverNames = selectedProfile?.serverNames.orEmpty().filter { it.isNotBlank() }
    val singleServer = RoutesScreenLogic.singleServerName(serverNames)
    val actionKeys = RoutesScreenLogic.outboundActions(serverNames)
    val actionPairs: List<Pair<String, String>> = actionKeys.map { key ->
        key to outboundActionLabel(key, singleServer)
    }
    val matchKinds = RouteMatchKind.entries
    val matchKindLabels = matchKinds.map { matchKindLabel(it) }

    LaunchedEffect(singleServer, actionKeys) {
        if (newRuleDraft.action.startsWith("server:") && newRuleDraft.action !in actionKeys) {
            newRuleDraft.action = "proxy"
            newRuleDraft.strict = false
        }
    }

    // Re-evaluate live route check & conflict preview against UNSAVED draft order (R1/R2).
    LaunchedEffect(profileId, detail != null, draftRules, draftDefaultAction) {
        if (profileId.isNotBlank() && detail != null) {
            callbacks.onPreviewProfileRouting(
                profileId,
                RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
            )
        }
    }

    LaunchedEffect(profileId, detail != null, draftRules, draftDefaultAction, testDomain) {
        val q = testDomain.trim()
        if (profileId.isNotBlank() && detail != null && q.isNotEmpty()) {
            callbacks.onEvaluateDraftRoute(
                profileId,
                RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
                q,
            )
        }
    }

    val localConflicts = remember(draftRules, draftDefaultAction, uiState.settings.splitTunnel, uiState.settings.killSwitch) {
        RouteRuleEditorLogic.detectLocalConflicts(
            rules = draftRules,
            defaultAction = draftDefaultAction,
            splitTunnel = uiState.settings.splitTunnel,
            killSwitchEnabled = uiState.settings.killSwitch,
        )
    }
    val backendConflicts = uiState.routingPolicyPreview?.conflicts.orEmpty()
    val effectiveStatus = when {
        editingDiffersFromActive -> RoutingApplyStatus.SAVED
        !uiState.isSessionActive -> RoutingApplyStatus.SAVED
        uiState.activeProfileNeedsReconnect || uiState.routingApplyStatus == RoutingApplyStatus.PENDING_APPLY ->
            RoutingApplyStatus.PENDING_APPLY
        else -> detail?.routingStatus ?: uiState.routingApplyStatus
    }
    val badge = RoutesScreenLogic.statusBadge(hasUnsaved, effectiveStatus)

    if (uiState.profiles.isEmpty()) {
        Box(modifier = modifier.fillMaxWidth().padding(gutter)) {
            Text(text = stringResource(R.string.profiles_empty), style = PmType.Caption)
        }
        return
    }

    Column(modifier = modifier.fillMaxWidth()) {
        LazyColumn(
            state = listState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .testTag("routes_rules_list"),
            contentPadding = PaddingValues(
                start = gutter,
                end = gutter,
                top = PmSpace.s5,
                bottom = PmSpace.s7,
            ),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
        ) {
            if (showNewRuleEditor && detail != null) {
                item(key = "header-new-rule") {
                    PmPanelCard(modifier = if (reducedMotion) Modifier else Modifier.animateItem(), backgroundColor = PmColor.SurfaceS2, borderColor = PmColor.AccentEdge) {
                        Text(
                            text = stringResource(R.string.routes_add_rule_title),
                            style = PmType.SectionSmall,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmSearchableDropdownField(
                            label = stringResource(R.string.routes_match_type_label),
                            selectedText = matchKindLabel(newRuleDraft.kind),
                            options = matchKindLabels,
                            searchPlaceholder = stringResource(R.string.routes_search_match_placeholder),
                            onSelect = { idx -> newRuleDraft.kind = matchKinds[idx] },
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        if (newRuleDraft.kind == RouteMatchKind.RULESET && uiState.ruleSets.isNotEmpty()) {
                            val rsOptions = uiState.ruleSets.map { it.id to it.name }
                            val selectedRs = rsOptions.firstOrNull { it.first == newRuleDraft.matcher }?.second
                                ?: rsOptions.first().second
                            PmSearchableDropdownField(
                                label = stringResource(R.string.route_match_ruleset),
                                selectedText = selectedRs,
                                options = rsOptions.map { it.second },
                                searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                                onSelect = { idx -> newRuleDraft.matcher = rsOptions[idx].first },
                            )
                        } else {
                            PmTextInput(
                                value = newRuleDraft.matcher,
                                onValueChange = { newRuleDraft.matcher = it },
                                placeholder = stringResource(R.string.routes_matcher_placeholder),
                                mono = true,
                                modifier = Modifier
                                    .focusRequester(matcherFocusRequester)
                                    .testTag("routes_new_rule_matcher"),
                            )
                            if (newRuleDraft.kind == RouteMatchKind.SUFFIX || newRuleDraft.kind == RouteMatchKind.EXACT) {
                                Spacer(modifier = Modifier.height(PmSpace.s2))
                                Text(
                                    text = stringResource(R.string.routes_zone_chips_label),
                                    style = PmType.CaptionSmall,
                                )
                                Spacer(modifier = Modifier.height(PmSpace.s1))
                                FlowRow(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                ) {
                                    RouteRuleEditorLogic.QUICK_DOMAIN_ZONES.forEach { zone ->
                                        val cleanZone = zone.trimStart('.')
                                        val isZoneSelected = newRuleDraft.kind == RouteMatchKind.SUFFIX &&
                                            newRuleDraft.matcher.trim().trimStart('.').equals(cleanZone, ignoreCase = true)
                                        PmSelectableChip(
                                            label = zone,
                                            selected = isZoneSelected,
                                            mono = true,
                                            onClick = {
                                                newRuleDraft.kind = RouteMatchKind.SUFFIX
                                                newRuleDraft.matcher = zone
                                            },
                                        )
                                    }
                                }
                            }
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        val selectedActionLabel = actionPairs.firstOrNull { it.first == newRuleDraft.action }?.second
                            ?: outboundActionLabel(newRuleDraft.action, singleServer)
                        PmSearchableDropdownField(
                            label = stringResource(R.string.routes_target_label),
                            selectedText = selectedActionLabel,
                            options = actionPairs.map { it.second },
                            searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                            onSelect = { idx -> newRuleDraft.action = actionPairs[idx].first },
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmTextInput(
                            value = newRuleDraft.comment,
                            onValueChange = { newRuleDraft.comment = it },
                            placeholder = stringResource(R.string.routes_comment_placeholder),
                        )
                        if (newRuleDraft.action.startsWith("server:")) {
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            PmToggleRow(
                                title = stringResource(R.string.routes_strict_label),
                                checked = newRuleDraft.strict,
                                onCheckedChange = { newRuleDraft.strict = it },
                            )
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s4))
                        Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
                            PmPrimaryButton(
                                label = stringResource(R.string.action_add),
                                enabled = newRuleDraft.matcher.trim().isNotEmpty(),
                                onClick = {
                                    val targetSrvName = newRuleDraft.action.removePrefix("server:")
                                    val resolvedServerId = if (newRuleDraft.action.startsWith("server:")) {
                                        uiState.serversLibrary.firstOrNull { it.name == targetSrvName }?.id.orEmpty()
                                    } else {
                                        ""
                                    }
                                    val newRule = RouteRuleEditorLogic.buildRule(
                                        id = "rule-${System.currentTimeMillis()}",
                                        kind = newRuleDraft.kind,
                                        value = newRuleDraft.matcher,
                                        action = newRuleDraft.action,
                                        enabled = true,
                                        strict = newRuleDraft.strict && newRuleDraft.action.startsWith("server:"),
                                        serverId = resolvedServerId,
                                        comment = newRuleDraft.comment,
                                    )
                                    updateDraft(newRules = listOf(newRule) + draftRules)
                                    newRuleDraft.reset()
                                    onDismissNewRule()
                                },
                            )
                            PmSecondaryButton(
                                label = stringResource(R.string.action_cancel),
                                onClick = {
                                    newRuleDraft.reset()
                                    onDismissNewRule()
                                },
                            )
                        }
                    }
                }
            }

            item(key = "header-profile-selector") {
                PmPanelCard(padding = PmSpace.s4) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    ) {
                        Box(modifier = Modifier.weight(1f)) {
                            PmDropdownField(
                                label = stringResource(R.string.routes_profile_label),
                                selectedText = selectedProfile?.name ?: "",
                                options = uiState.profiles.map { it.name },
                                onSelect = { idx -> callbacks.onSelectProfile(uiState.profiles[idx].id) },
                            )
                        }
                        if (RoutesScreenLogic.showsProfileStatusBadge(badge)) {
                            val statusBadgeText = when (badge) {
                                RoutesScreenLogic.StatusBadge.UNSAVED -> stringResource(R.string.routes_status_unsaved)
                                RoutesScreenLogic.StatusBadge.ACTIVE -> stringResource(R.string.routes_status_active)
                                RoutesScreenLogic.StatusBadge.PENDING_APPLY -> stringResource(R.string.routes_status_pending)
                                RoutesScreenLogic.StatusBadge.SAVED -> stringResource(R.string.routes_status_saved)
                            }
                            val statusBadgeColor = when (badge) {
                                RoutesScreenLogic.StatusBadge.UNSAVED -> PmColor.LevelWarn
                                RoutesScreenLogic.StatusBadge.ACTIVE -> PmColor.LevelInfo
                                RoutesScreenLogic.StatusBadge.PENDING_APPLY -> PmColor.LevelWarn
                                RoutesScreenLogic.StatusBadge.SAVED -> PmColor.TextSecondary
                            }
                            PmMonoBadge(
                                text = statusBadgeText,
                                color = statusBadgeColor,
                                modifier = Modifier.testTag("routes_status_badge"),
                            )
                        }
                    }
                    if (activeSessionProfile != null) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        Text(
                            text = stringResource(R.string.routes_active_session_label, activeSessionProfile.name),
                            style = PmType.Caption.copy(color = PmColor.AccentBase),
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    if (editingDiffersFromActive) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        Text(
                            text = stringResource(R.string.routes_editing_differs_from_active),
                            style = PmType.Caption.copy(color = PmColor.LevelWarn),
                        )
                    }
                    if (effectiveStatus == RoutingApplyStatus.PENDING_APPLY && !editingDiffersFromActive) {
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        FlowRow(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            PmSmallPrimaryButton(
                                label = stringResource(R.string.routes_apply_live_now),
                                onClick = callbacks.onReloadActiveRouting,
                            )
                            PmSecondaryButton(
                                label = stringResource(R.string.notif_action_reconnect),
                                iconRes = R.drawable.ic_pm_refresh,
                                onClick = callbacks.onReconnectActiveSession,
                            )
                        }
                    }
                }
            }

            if (detail == null) {
                item(key = "rules-profile-loading") {
                    Text(
                        text = stringResource(R.string.routes_profile_loading),
                        style = PmType.Caption,
                        modifier = Modifier.testTag("routes_profile_loading"),
                    )
                }
                return@LazyColumn
            }

            if (localConflicts.isNotEmpty() || backendConflicts.isNotEmpty()) {
                item(key = "header-routing-conflicts") {
                    val conflictCount = localConflicts.size + backendConflicts.size
                    PmPanelCard(
                        backgroundColor = PmColor.SurfaceS2,
                        borderColor = PmColor.LevelWarn,
                        padding = PmSpace.s4,
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable(
                                    interactionSource = remember { MutableInteractionSource() },
                                    indication = null,
                                    onClick = { conflictsExpanded = !conflictsExpanded },
                                ),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = stringResource(R.string.routes_conflicts_title),
                                style = PmType.SectionSmall.copy(color = PmColor.LevelWarn),
                                modifier = Modifier.weight(1f),
                            )
                            if (conflictCount > 0) {
                                Text(
                                    text = conflictCount.toString(),
                                    style = PmType.MonoSmall.copy(color = PmColor.LevelWarn),
                                )
                                Spacer(modifier = Modifier.width(PmSpace.s2))
                            }
                            PmExpandChevron(
                                expanded = conflictsExpanded,
                                tint = PmColor.LevelWarn,
                                size = 18.dp,
                            )
                        }
                        PmAnimatedExpand(visible = conflictsExpanded) {
                            Column(modifier = Modifier.fillMaxWidth()) {
                                Spacer(modifier = Modifier.height(PmSpace.s3))
                                PmHairlineDivider()
                                Spacer(modifier = Modifier.height(PmSpace.s3))
                                localConflicts.forEach { c ->
                                    val text = when (c.code) {
                                        "os_excluded_vs_server_pin" -> stringResource(R.string.routes_conflict_os_excluded)
                                        "kill_switch_vs_direct" -> stringResource(R.string.routes_conflict_kill_switch_direct)
                                        else -> c.message
                                    }
                                    if (text.isNotBlank()) {
                                        Text(
                                            text = "• $text",
                                            style = PmType.Caption.copy(color = PmColor.TextPrimary),
                                        )
                                        Spacer(modifier = Modifier.height(PmSpace.s1))
                                    }
                                }
                                backendConflicts.forEach { c ->
                                    val msg = c.localizedMessage(isRussian)
                                    if (msg.isNotBlank()) {
                                        Text(
                                            text = "• $msg",
                                            style = PmType.Caption.copy(
                                                color = if (c.severity == "error") PmColor.LevelError else PmColor.TextPrimary,
                                            ),
                                        )
                                        Spacer(modifier = Modifier.height(PmSpace.s1))
                                    }
                                }
                            }
                        }
                    }
                }
            }

            if (draftRules.isEmpty()) {
                item(key = "rules-empty") {
                    PmPanelCard {
                        Text(
                            text = stringResource(R.string.routes_no_rules_hint),
                            style = PmType.Caption,
                        )
                    }
                }
            }

            itemsIndexed(
                items = draftRules,
                key = { idx, _ -> ruleKeys[idx] },
            ) { idx, rule ->
                val ruleKey = ruleKeys[idx]
                val expanded = expandedRuleKey == ruleKey
                val isDragging = draggingRuleKey == ruleKey
                val shadowedBy = remember(draftRules, idx) {
                    RouteRuleEditorLogic.findShadowingRuleIndex(draftRules, idx)
                }
                val kind = RouteRuleEditorLogic.matchKindOf(rule)
                val value = RouteRuleEditorLogic.matchValueOf(rule)
                val title = rule.comment.ifEmpty { rule.name }.ifEmpty { value.ifEmpty { "rule-${idx + 1}" } }
                val targetLabel = outboundActionLabel(rule.action, singleServer)

                val liftScale by animateFloatAsState(
                    targetValue = if (isDragging) 1.02f else 1f,
                    animationSpec = tween(durationMillis = if (reducedMotion) 0 else 140, easing = FastOutSlowInEasing),
                    label = "ruleDragScale",
                )
                val liftElevationPx by animateFloatAsState(
                    targetValue = if (isDragging) with(density) { 12.dp.toPx() } else 0f,
                    animationSpec = tween(durationMillis = if (reducedMotion) 0 else 140, easing = FastOutSlowInEasing),
                    label = "ruleDragElevation",
                )
                val chevronDeg by animateFloatAsState(
                    targetValue = if (expanded) 90f else 0f,
                    animationSpec = tween(durationMillis = if (reducedMotion) 0 else 150, easing = FastOutSlowInEasing),
                    label = "ruleExpandChevron",
                )

                PmPanelCard(
                    borderColor = if (isDragging) PmColor.AccentBase else PmColor.LineDefault,
                    backgroundColor = if (isDragging) PmColor.SurfaceS2 else PmColor.SurfaceS1,
                    modifier = Modifier
                        .then(if (isDragging) Modifier.zIndex(10f) else Modifier.animateItem())
                        .graphicsLayer {
                            translationY = if (isDragging) {
                                val slot = listState.layoutInfo.visibleItemsInfo.firstOrNull { it.key == ruleKey }
                                if (slot != null) draggedRuleTop - slot.offset else 0f
                            } else 0f
                            scaleX = liftScale
                            scaleY = liftScale
                            shadowElevation = liftElevationPx
                        }
                        .alpha(if (rule.enabled) 1f else 0.62f)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            onClick = { expandedRuleKey = if (expanded) null else ruleKey },
                        ),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Box(
                            modifier = Modifier
                                .defaultMinSize(minWidth = 36.dp, minHeight = PmSize.TouchTargetMin)
                                .testTag("routes_rule_grip_${rule.id.ifBlank { ruleKey }}")
                                .pointerInput(profileId, ruleKey) {
                                    // Read the latest rules on every event without restarting the
                                    // pointer coroutine when the active row changes position.
                                    var pendingOrder: List<RouteRuleUi>? = null
                                    fun stopDrag() {
                                        if (draggingRuleKey == ruleKey) draggingRuleKey = null
                                        pendingOrder = null
                                    }
                                    detectVerticalDragGestures(
                                        onDragStart = start@{
                                            val item = listState.layoutInfo.visibleItemsInfo.firstOrNull {
                                                it.key == ruleKey
                                            } ?: return@start
                                            if (draggingRuleKey != null) return@start
                                            draggingRuleKey = ruleKey
                                            draggedRuleTop = item.offset.toFloat()
                                            view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
                                        },
                                        onDragEnd = { stopDrag() },
                                        onDragCancel = { stopDrag() },
                                        onVerticalDrag = motion@{ change, dy ->
                                            if (draggingRuleKey != ruleKey) return@motion
                                            change.consume()
                                            draggedRuleTop += dy
                                            val rules = currentReorderRules
                                            if (pendingOrder != null && pendingOrder != rules) return@motion
                                            pendingOrder = null
                                            val visible = listState.layoutInfo.visibleItemsInfo.mapNotNull { item ->
                                                val key = item.key as? String ?: return@mapNotNull null
                                                RuleReorderGeometry.Slot(key, item.offset, item.size)
                                            }
                                            val move = RuleReorderGeometry.moveFor(
                                                currentRuleIndexByKey, visible, ruleKey, draggedRuleTop,
                                            ) ?: return@motion
                                            val reordered = RouteRuleEditorLogic.moveRule(rules, move.fromIndex, move.toIndex)
                                            pendingOrder = reordered
                                            updateReorderDraft(reordered)
                                            view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
                                        },
                                    )
                                },
                            contentAlignment = Alignment.CenterStart,
                        ) {
                            PmIcon(
                                resId = R.drawable.ic_pm_grip,
                                contentDescription = null,
                                tint = if (isDragging) PmColor.TextPrimary else PmColor.AccentBase,
                                size = 20.dp,
                            )
                        }
                        Spacer(modifier = Modifier.width(PmSpace.s2))
                        Column(modifier = Modifier.weight(1f)) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            ) {
                                PmMonoBadge(
                                    text = stringResource(R.string.routes_priority_badge, idx + 1),
                                    color = PmColor.TextSecondary,
                                )
                                Text(
                                    text = title,
                                    style = PmType.SectionSmall,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f, fill = false),
                                )
                            }
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            ) {
                                Text(
                                    text = "${matchKindLabel(kind)} · $targetLabel",
                                    style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f, fill = false),
                                )
                                if (!rule.enabled) {
                                    PmMonoBadge(
                                        text = stringResource(R.string.routes_disabled_badge),
                                        color = PmColor.TextDisabled,
                                    )
                                }
                                if (rule.strict) {
                                    PmMonoBadge(
                                        text = stringResource(R.string.routes_strict_badge),
                                        color = PmColor.LevelWarn,
                                    )
                                }
                            }
                            if (shadowedBy != null) {
                                Spacer(modifier = Modifier.height(PmSpace.s1))
                                Text(
                                    text = stringResource(R.string.routes_unreachable_hint, shadowedBy + 1),
                                    style = PmType.CaptionSmall.copy(color = PmColor.LevelWarn),
                                )
                            }
                        }
                        PmIcon(
                            resId = R.drawable.ic_pm_right,
                            contentDescription = null,
                            tint = PmColor.AccentBase,
                            size = 20.dp,
                            modifier = Modifier.rotate(chevronDeg),
                        )
                    }

                    AnimatedVisibility(
                        visible = expanded,
                        enter = expandVertically(
                            animationSpec = tween(durationMillis = if (reducedMotion) 0 else 150, easing = FastOutSlowInEasing),
                        ) + fadeIn(animationSpec = tween(durationMillis = if (reducedMotion) 0 else 120)),
                        exit = shrinkVertically(
                            animationSpec = tween(durationMillis = if (reducedMotion) 0 else 140, easing = FastOutSlowInEasing),
                        ) + fadeOut(animationSpec = tween(durationMillis = if (reducedMotion) 0 else 100)),
                    ) {
                        Column(modifier = Modifier.fillMaxWidth()) {
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            PmHairlineDivider()
                            Spacer(modifier = Modifier.height(PmSpace.s3))

                            PmToggleRow(
                                title = stringResource(R.string.routes_enabled_label),
                                checked = rule.enabled,
                                onCheckedChange = { nextEnabled ->
                                    updateDraft(
                                        newRules = draftRules.mapIndexed { i, r ->
                                            if (i == idx) r.copy(enabled = nextEnabled) else r
                                        }
                                    )
                                },
                            )

                            PmSearchableDropdownField(
                                label = stringResource(R.string.routes_match_type_label),
                                selectedText = matchKindLabel(kind),
                                options = matchKindLabels,
                                searchPlaceholder = stringResource(R.string.routes_search_match_placeholder),
                                onSelect = { kIdx ->
                                    val nextKind = matchKinds[kIdx]
                                    val rebuilt = RouteRuleEditorLogic.buildRule(
                                        id = rule.id,
                                        kind = nextKind,
                                        value = value,
                                        action = rule.action,
                                        enabled = rule.enabled,
                                        strict = rule.strict,
                                        serverId = rule.serverId,
                                        comment = rule.comment,
                                    )
                                    updateDraft(newRules = draftRules.mapIndexed { i, r -> if (i == idx) rebuilt else r })
                                },
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            PmTextInput(
                                value = value,
                                onValueChange = { nextVal ->
                                    val rebuilt = RouteRuleEditorLogic.buildRule(
                                        id = rule.id,
                                        kind = kind,
                                        value = nextVal,
                                        action = rule.action,
                                        enabled = rule.enabled,
                                        strict = rule.strict,
                                        serverId = rule.serverId,
                                        comment = rule.comment,
                                    )
                                    updateDraft(newRules = draftRules.mapIndexed { i, r -> if (i == idx) rebuilt else r })
                                },
                                placeholder = stringResource(R.string.routes_matcher_placeholder),
                                mono = true,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            val selectedTargetLabel = actionPairs.firstOrNull { it.first == rule.action }?.second
                                ?: targetLabel
                            PmSearchableDropdownField(
                                label = stringResource(R.string.routes_target_label),
                                selectedText = selectedTargetLabel,
                                options = actionPairs.map { it.second },
                                searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                                    onSelect = { aIdx ->
                                    val nextAction = actionPairs[aIdx].first
                                    val nextSrvId = if (nextAction.startsWith("server:")) {
                                        uiState.serversLibrary.firstOrNull { it.name == nextAction.removePrefix("server:") }?.id.orEmpty()
                                    } else {
                                        ""
                                    }
                                    updateDraft(
                                        newRules = draftRules.mapIndexed { i, r ->
                                            if (i == idx) r.copy(
                                                action = nextAction,
                                                serverId = nextSrvId,
                                                strict = r.strict && nextAction.startsWith("server:"),
                                            ) else r
                                        }
                                    )
                                },
                            )
                            if (rule.action.startsWith("server:")) {
                                Spacer(modifier = Modifier.height(PmSpace.s2))
                                PmToggleRow(
                                    title = stringResource(R.string.routes_strict_label),
                                    checked = rule.strict,
                                    onCheckedChange = { nextStrict ->
                                        updateDraft(
                                            newRules = draftRules.mapIndexed { i, r ->
                                                if (i == idx) r.copy(strict = nextStrict) else r
                                            }
                                        )
                                    },
                                )
                            }
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            FlowRow(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            ) {
                                if (idx > 0) {
                                    PmGhostButton(
                                        label = stringResource(R.string.action_move_up),
                                        onClick = {
                                            updateDraft(newRules = RouteRuleEditorLogic.moveRule(draftRules, idx, idx - 1))
                                        },
                                    )
                                }
                                if (idx < draftRules.lastIndex) {
                                    PmGhostButton(
                                        label = stringResource(R.string.action_move_down),
                                        onClick = {
                                            updateDraft(newRules = RouteRuleEditorLogic.moveRule(draftRules, idx, idx + 1))
                                        },
                                    )
                                }
                                PmDestructiveButton(
                                    label = stringResource(R.string.action_delete),
                                    onClick = {
                                        expandedRuleKey = null
                                        updateDraft(newRules = draftRules.filterIndexed { i, _ -> i != idx })
                                    },
                                )
                            }
                        }
                    }
                }
            }

            // Always-last editable "Other traffic" card.
            item(key = "footer-catch-all") {
                PmPanelCard {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                role = Role.Button,
                                onClick = { catchAllExpanded = !catchAllExpanded },
                            )
                            .testTag("routes_catch_all_toggle"),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        PmIcon(
                            resId = R.drawable.ic_pm_lock,
                            contentDescription = null,
                            tint = PmColor.AccentBase,
                            size = 20.dp,
                        )
                        Spacer(modifier = Modifier.width(PmSpace.s4))
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = stringResource(R.string.routes_other_traffic_title),
                                style = PmType.SectionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = outboundActionLabel(draftDefaultAction, singleServer),
                                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                            )
                        }
                        PmExpandChevron(
                            expanded = catchAllExpanded,
                            tint = PmColor.AccentBase,
                            size = 20.dp,
                        )
                    }
                    PmAnimatedExpand(visible = catchAllExpanded) {
                        Column(modifier = Modifier.fillMaxWidth()) {
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            PmHairlineDivider()
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            Text(
                                text = stringResource(R.string.routes_other_traffic_hint),
                                style = PmType.CaptionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            PmSegmentedTrack(
                                options = listOf(
                                    stringResource(R.string.routes_catch_all_vpn),
                                    stringResource(R.string.route_direct),
                                    stringResource(R.string.route_block),
                                ),
                                selectedIndex = RoutesScreenLogic.catchAllSliderIndex(draftDefaultAction),
                                onSelect = { idx ->
                                    updateDraft(
                                        newDefault = RoutesScreenLogic.catchAllActionAfterSlider(
                                            idx,
                                            draftDefaultAction,
                                            serverNames,
                                        ),
                                    )
                                },
                                modifier = Modifier.testTag("routes_catch_all_slider"),
                            )
                            val serverChoices = RoutesScreenLogic.catchAllServerChoices(serverNames)
                            if (serverChoices.isNotEmpty() && RoutesScreenLogic.isVpnCatchAll(draftDefaultAction)) {
                                Spacer(modifier = Modifier.height(PmSpace.s3))
                                val serverPairs = serverChoices.map { key -> key to outboundActionLabel(key, singleServer) }
                                val selectedServer = serverPairs.firstOrNull {
                                    it.first.equals(draftDefaultAction, ignoreCase = true)
                                }?.second ?: outboundActionLabel(draftDefaultAction, singleServer)
                                PmSearchableDropdownField(
                                    label = stringResource(R.string.routes_catch_all_server_label),
                                    selectedText = selectedServer,
                                    options = serverPairs.map { it.second },
                                    searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                                    onSelect = { idx -> updateDraft(newDefault = serverChoices[idx]) },
                                    modifier = Modifier.testTag("routes_catch_all_server"),
                                )
                            }
                            if (selectedProfile != null) {
                                Spacer(modifier = Modifier.height(PmSpace.s2))
                                PmGhostButton(
                                    label = stringResource(R.string.routes_open_profile_settings),
                                    tint = PmColor.AccentBase,
                                    onClick = { callbacks.onOpenProfileSettings(selectedProfile.id) },
                                )
                            }
                        }
                    }
                }
            }

            // Dry-run route checker evaluating UNSAVED draft order + reason (F03).
            item(key = "footer-route-check") {
                PmPanelCard(padding = PmSpace.s4) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                role = Role.Button,
                                onClick = { routeCheckExpanded = !routeCheckExpanded },
                            )
                            .testTag("routes_check_toggle"),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = stringResource(R.string.routes_check_title),
                            style = PmType.Body,
                            modifier = Modifier.weight(1f),
                        )
                        PmExpandChevron(
                            expanded = routeCheckExpanded,
                            tint = PmColor.AccentBase,
                            size = 18.dp,
                        )
                    }
                    PmAnimatedExpand(visible = routeCheckExpanded) {
                        Column(modifier = Modifier.fillMaxWidth()) {
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmHairlineDivider()
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        Column(verticalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
                            Text(
                                text = stringResource(R.string.routes_test_label),
                                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                            )
                            PmTextInput(
                                value = testDomain,
                                onValueChange = { next -> testDomain = next },
                                placeholder = stringResource(R.string.split_domain_placeholder),
                                mono = true,
                                imeAction = ImeAction.Done,
                                onImeAction = {
                                    if (profileId.isNotBlank()) {
                                        callbacks.onEvaluateDraftRoute(
                                            profileId,
                                            RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
                                            testDomain,
                                        )
                                    }
                                },
                            )
                            val eval = uiState.lastRouteEval
                            val activeEval = uiState.lastActiveRouteEval
                            if (testDomain.trim().isNotEmpty() && eval != null) {
                                val outLabel = when (eval.outbound.lowercase(Locale.ROOT)) {
                                    "direct" -> stringResource(R.string.route_direct)
                                    "block" -> stringResource(R.string.route_block)
                                    "proxy" -> outboundActionLabel("proxy", singleServer)
                                    "" -> "—"
                                    else -> eval.outbound
                                }
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                ) {
                                    PmMonoBadge(
                                        text = stringResource(R.string.routes_eval_draft_badge),
                                        color = PmColor.AccentBase,
                                    )
                                    Text(
                                        text = "${eval.rule.ifEmpty { testDomain.trim() }}  →  $outLabel",
                                        style = PmType.SectionSmall.copy(color = PmColor.AccentBase),
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                                if (eval.insufficientData) {
                                    Text(
                                        text = stringResource(R.string.routes_eval_insufficient_data),
                                        style = PmType.Caption.copy(color = PmColor.LevelWarn),
                                    )
                                }
                                val explain = eval.localizedExplanation(isRussian)
                                if (explain.isNotEmpty()) {
                                    Text(
                                        text = stringResource(R.string.routes_eval_reason, explain),
                                        style = PmType.Caption,
                                    )
                                }
                            }
                            if (testDomain.trim().isNotEmpty() && activeEval != null) {
                                val activeSingle = RoutesScreenLogic.singleServerName(activeSessionProfile?.serverNames.orEmpty())
                                val activeOutLabel = when (activeEval.outbound.lowercase(Locale.ROOT)) {
                                    "direct" -> stringResource(R.string.route_direct)
                                    "block" -> stringResource(R.string.route_block)
                                    "proxy" -> outboundActionLabel("proxy", activeSingle)
                                    "" -> "—"
                                    else -> activeEval.outbound
                                }
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                ) {
                                    PmMonoBadge(
                                        text = stringResource(R.string.routes_eval_active_badge),
                                        color = PmColor.LevelInfo,
                                    )
                                    Text(
                                        text = "${activeEval.rule.ifEmpty { testDomain.trim() }}  →  $activeOutLabel",
                                        style = PmType.BodySmall.copy(color = PmColor.LevelInfo),
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                                if (activeEval.insufficientData) {
                                    val explain = activeEval.localizedExplanation(isRussian)
                                    Text(
                                        text = stringResource(R.string.routes_eval_insufficient_data),
                                        style = PmType.Caption.copy(color = PmColor.LevelWarn),
                                    )
                                    if (explain.isNotEmpty()) {
                                        Text(
                                            text = stringResource(R.string.routes_eval_reason, explain),
                                            style = PmType.Caption,
                                        )
                                    }
                                }
                            }
                        }
                        }
                    }
                }
            }
        }
        if (detail != null) {
            PersonalRulesSaveFooter(
                saving = saving,
                dirty = hasUnsaved,
                canSubmit = hasUnsaved && profileId.isNotBlank(),
                gutter = gutter,
                onDiscard = { onRulesDraftChange(profileId, null) },
                onSave = {
                    if (profileId.isNotBlank() && hasUnsaved && rulesSubmitted[profileId] == null) {
                        onRulesSubmitted(profileId, RouteRulesSubmission(draft, ack?.seq ?: 0L))
                        callbacks.onSaveProfileRouting(
                            profileId,
                            RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
                        )
                    }
                },
            )
        }
    }
}

/** Show editing and pending actions only. The app-level toast owns success feedback. */
@Composable
private fun PersonalRulesSaveFooter(
    saving: Boolean,
    dirty: Boolean,
    canSubmit: Boolean,
    gutter: Dp,
    onDiscard: () -> Unit,
    onSave: () -> Unit,
) {
    val duration = if (rememberReducedMotion()) 0 else PmMotion.DropdownMs
    AnimatedVisibility(
        visible = dirty || saving,
        enter = expandVertically(tween(duration), expandFrom = Alignment.Bottom) + fadeIn(tween(duration)),
        exit = ExitTransition.None,
    ) {
        Column(modifier = Modifier.fillMaxWidth().background(PmColor.SurfaceS2)) {
            PmHairlineDivider()
            Row(
                modifier = Modifier.fillMaxWidth().padding(horizontal = gutter, vertical = PmSpace.s1)
                    .defaultMinSize(minHeight = PmSize.TouchTargetMin),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                if (RoutesScreenLogic.showsUnsavedBannerCaption(dirty)) {
                    Text(
                        text = stringResource(R.string.routes_unsaved_changes),
                        style = PmType.Caption.copy(color = PmColor.AccentBase),
                        modifier = Modifier.weight(1f),
                    )
                } else {
                    Spacer(modifier = Modifier.weight(1f))
                }
                if (dirty && !saving) {
                    PmGhostButton(label = stringResource(R.string.routes_discard_changes), onClick = onDiscard)
                }
                PmPrimaryButton(
                    label = stringResource(R.string.action_save),
                    enabled = SaveCommitLogic.buttonEnabled(dirty, saving, canSubmit),
                    modifier = Modifier.testTag("routes_save_banner"),
                    onClick = onSave,
                )
            }
        }
    }
}

@Composable
internal fun matchKindLabel(kind: RouteMatchKind): String = when (kind) {
    RouteMatchKind.EXACT -> stringResource(R.string.route_match_exact)
    RouteMatchKind.SUFFIX -> stringResource(R.string.route_match_suffix)
    RouteMatchKind.KEYWORD -> stringResource(R.string.route_match_keyword)
    RouteMatchKind.CIDR -> stringResource(R.string.route_match_cidr)
    RouteMatchKind.RULESET -> stringResource(R.string.route_match_ruleset)
}

@Composable
internal fun outboundActionLabel(action: String, singleServer: String?): String {
    val norm = action.trim()
    return when {
        norm.equals("proxy", ignoreCase = true) ->
            if (singleServer != null) stringResource(R.string.routes_vpn_server, singleServer)
            else stringResource(R.string.routes_vpn_profile)
        norm.equals("direct", ignoreCase = true) -> stringResource(R.string.route_direct)
        norm.equals("block", ignoreCase = true) -> stringResource(R.string.route_block)
        norm.startsWith("server:", ignoreCase = true) -> norm.substringAfter(":")
        else -> norm
    }
}

@Composable
internal fun routeActionLabel(action: String): String = outboundActionLabel(action, null)

@Composable
internal fun PmSelectableChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    mono: Boolean = false,
) {
    val shape = RoundedCornerShape(PmRadius.Md)
    val bg = if (selected) PmColor.SurfaceS3 else PmColor.SurfaceS2
    val borderColor = if (selected) PmColor.AccentBase else PmColor.LineStrong
    val textColor = if (selected) PmColor.AccentBase else PmColor.TextPrimary
    Box(
        modifier = Modifier
            .defaultMinSize(minHeight = 36.dp)
            .clip(shape)
            .background(bg)
            .border(1.dp, borderColor, shape)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = PmSpace.s3, vertical = PmSpace.s2),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = (if (mono) PmType.MonoSmall else PmType.BodySmall).copy(color = textColor),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
