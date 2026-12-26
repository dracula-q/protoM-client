package dev.protom.client.ui

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.drawable.BitmapDrawable
import android.view.HapticFeedbackConstants
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.zIndex
import androidx.compose.ui.res.pluralStringResource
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
import dev.protom.client.state.InstalledAppInfo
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
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.util.Locale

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
    val onSyncThroneIndex: (country: String) -> Unit = {},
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
        val hasServerPin = rules.any { it.enabled && it.action.startsWith("server:", ignoreCase = true) }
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

/**
 * Routing Rules, Reusable Rule Sets, and Per-App Split Tunneling screen
 * matching design-handoff/light/layout/android-routes.png and android-apps.png (F03 & F05).
 */
@Composable
fun RoutesScreen(
    uiState: ClientUiState,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
) {
    val tabs = listOf(RulesTab.RULES, RulesTab.SETS, RulesTab.APPS)
    val tabLabels = listOf(
        stringResource(R.string.routes_tab_rules),
        stringResource(R.string.routes_tab_sets),
        stringResource(R.string.routes_tab_apps),
    )

    var showNewRuleEditor by remember { mutableStateOf(false) }
    var showNewSetEditor by remember { mutableStateOf(false) }

    LaunchedEffect(uiState.pendingRouteDraft) {
        if (uiState.pendingRouteDraft != null) {
            showNewRuleEditor = true
        }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase)
            .imePadding(),
    ) {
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
            if (uiState.activeRulesTab == RulesTab.RULES || uiState.activeRulesTab == RulesTab.SETS) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_add,
                    contentDescription = stringResource(R.string.action_add),
                    onClick = {
                        if (uiState.activeRulesTab == RulesTab.RULES) {
                            showNewRuleEditor = !showNewRuleEditor
                        } else {
                            showNewSetEditor = !showNewSetEditor
                        }
                    },
                    iconSize = 24.dp,
                )
            }
        }

        PmUnderlineTabs(
            tabs = tabLabels,
            selectedIndex = tabs.indexOf(uiState.activeRulesTab).coerceAtLeast(0),
            onSelect = { idx -> callbacks.onSelectTab(tabs[idx]) },
            modifier = Modifier.padding(horizontal = gutter),
        )

        when (uiState.activeRulesTab) {
            RulesTab.RULES -> ProfileRulesPane(
                uiState = uiState,
                showNewRuleEditor = showNewRuleEditor,
                onDismissNewRule = {
                    showNewRuleEditor = false
                    callbacks.onConsumePendingDraft()
                },
                callbacks = callbacks,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
            RulesTab.SETS -> RuleSetsPane(
                uiState = uiState,
                showNewSetEditor = showNewSetEditor,
                onDismissNewSet = { showNewSetEditor = false },
                callbacks = callbacks,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
            RulesTab.APPS -> AppsSplitPane(
                uiState = uiState,
                callbacks = callbacks,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProfileRulesPane(
    uiState: ClientUiState,
    showNewRuleEditor: Boolean,
    onDismissNewRule: () -> Unit,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    // R1/R2: Edit profile independently from active VPN session profile A.
    val selectedProfile = uiState.editingRoutesProfile ?: uiState.activeProfile ?: uiState.profiles.firstOrNull()
    val activeSessionProfile = uiState.activeSessionProfile
    val editingDiffersFromActive = activeSessionProfile != null && selectedProfile != null && activeSessionProfile.id != selectedProfile.id
    val detail = uiState.editingProfileDetail?.takeIf { it.id == selectedProfile?.id }
    val persistedRouting = detail?.routing ?: RoutingConfigUi()
    val isRussian = RouteRuleEditorLogic.isRussianLocale(uiState.settings.language)
    val presets = uiState.routingPresets.ifEmpty { RouteRuleEditorLogic.DEFAULT_ROUTING_PRESETS }
    var presetMatchesOnly by remember { mutableStateOf(false) }

    var draftRules by remember(detail?.id, persistedRouting.rules) {
        mutableStateOf(persistedRouting.rules)
    }
    var draftDefaultAction by remember(detail?.id, persistedRouting.defaultAction) {
        mutableStateOf(persistedRouting.defaultAction.ifEmpty { "proxy" })
    }
    val hasUnsaved = draftRules != persistedRouting.rules ||
        draftDefaultAction != persistedRouting.defaultAction.ifEmpty { "proxy" }

    var expandedRuleKey by remember(detail?.id) { mutableStateOf<String?>(null) }
    var draggingRuleKey by remember(detail?.id) { mutableStateOf<String?>(null) }
    var dragOffsetY by remember(detail?.id) { mutableFloatStateOf(0f) }
    var catchAllExpanded by remember { mutableStateOf(false) }
    var testDomain by remember { mutableStateOf("") }
    var showAttachSetPicker by remember { mutableStateOf(false) }
    val listState = rememberLazyListState()
    val view = LocalView.current
    val density = LocalDensity.current
    val reducedMotion = rememberReducedMotion()

    val draft = uiState.pendingRouteDraft
    var newRuleKind by remember(draft) {
        val raw = draft?.domain.orEmpty().trim()
        val isCidr = raw.contains("/") || (raw.isNotEmpty() && raw.all { it.isDigit() || it == '.' || it == ':' })
        mutableStateOf(if (isCidr) RouteMatchKind.CIDR else RouteMatchKind.SUFFIX)
    }
    var newRuleMatcher by remember(draft) { mutableStateOf(draft?.domain ?: "") }
    var newRuleAction by remember(draft) { mutableStateOf(draft?.suggestedAction ?: "direct") }
    var newRuleStrict by remember(draft) { mutableStateOf(false) }
    var newRuleComment by remember(draft) { mutableStateOf("") }

    val serverNameToId = remember(uiState.serversLibrary) {
        uiState.serversLibrary.associate { it.name to it.id }
    }
    val serverChoices = remember(selectedProfile, uiState.serversLibrary) {
        val names = (selectedProfile?.serverNames ?: emptyList()) + uiState.serversLibrary.map { it.name }
        names.filter { it.isNotBlank() }.distinct()
    }
    val actionPairs: List<Pair<String, String>> = listOf(
        "proxy" to stringResource(R.string.route_default_proxy),
        "direct" to stringResource(R.string.route_direct),
        "block" to stringResource(R.string.route_block),
    ) + serverChoices.map { "server:$it" to it }

    val matchKinds = RouteMatchKind.entries
    val matchKindLabels = matchKinds.map { matchKindLabel(it) }

    // Keep newRuleMatcher initialized when switching new-rule match kind to RULESET.
    LaunchedEffect(newRuleKind, uiState.ruleSets) {
        if (newRuleKind == RouteMatchKind.RULESET && uiState.ruleSets.isNotEmpty() && newRuleMatcher.isBlank()) {
            newRuleMatcher = uiState.ruleSets.first().id
        }
    }

    // Re-evaluate live route check & conflict preview against UNSAVED draft order (R1/R2).
    LaunchedEffect(selectedProfile?.id, draftRules, draftDefaultAction) {
        val pid = selectedProfile?.id ?: return@LaunchedEffect
        callbacks.onPreviewProfileRouting(
            pid,
            RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
        )
    }

    LaunchedEffect(selectedProfile?.id, draftRules, draftDefaultAction, testDomain) {
        val pid = selectedProfile?.id ?: return@LaunchedEffect
        val q = testDomain.trim()
        if (q.isNotEmpty()) {
            callbacks.onEvaluateDraftRoute(
                pid,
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

    if (uiState.profiles.isEmpty()) {
        Box(modifier = modifier.fillMaxWidth().padding(gutter)) {
            Text(text = stringResource(R.string.profiles_empty), style = PmType.Caption)
        }
        return
    }

    val defaultServerLabel = selectedProfile?.serverNames?.firstOrNull()
        ?: stringResource(R.string.route_default_proxy)

    Column(modifier = modifier.fillMaxWidth()) {
        if (hasUnsaved) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(PmColor.SurfaceS2)
                    .padding(horizontal = gutter, vertical = PmSpace.s2),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                Text(
                    text = stringResource(R.string.routes_unsaved_changes),
                    style = PmType.Caption.copy(color = PmColor.AccentBase),
                    modifier = Modifier.weight(1f),
                )
                PmGhostButton(
                    label = stringResource(R.string.routes_discard_changes),
                    onClick = {
                        draftRules = persistedRouting.rules
                        draftDefaultAction = persistedRouting.defaultAction.ifEmpty { "proxy" }
                    },
                )
                PmPrimaryButton(
                    label = stringResource(R.string.action_save),
                    onClick = {
                        val pid = selectedProfile?.id ?: return@PmPrimaryButton
                        callbacks.onSaveProfileRouting(
                            pid,
                            RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
                        )
                    },
                )
            }
            PmHairlineDivider()
        }

        // LazyColumn handles 100+ rules smoothly with stable keys (F03).
        LazyColumn(
            state = listState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
            contentPadding = PaddingValues(
                start = gutter,
                end = gutter,
                top = PmSpace.s5,
                bottom = PmSpace.s7,
            ),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
        ) {
            item(key = "header-profile-selector") {
                PmPanelCard {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    ) {
                        Text(
                            text = stringResource(R.string.routes_editing_profile_title),
                            style = PmType.SectionSmall,
                            modifier = Modifier.weight(1f),
                        )
                        val statusBadgeText = when (effectiveStatus) {
                            RoutingApplyStatus.ACTIVE -> stringResource(R.string.routes_status_active)
                            RoutingApplyStatus.PENDING_APPLY -> stringResource(R.string.routes_status_pending)
                            RoutingApplyStatus.SAVED -> stringResource(R.string.routes_status_saved)
                        }
                        val statusBadgeColor = when (effectiveStatus) {
                            RoutingApplyStatus.ACTIVE -> PmColor.LevelInfo
                            RoutingApplyStatus.PENDING_APPLY -> PmColor.LevelWarn
                            RoutingApplyStatus.SAVED -> PmColor.TextSecondary
                        }
                        PmMonoBadge(text = statusBadgeText, color = statusBadgeColor)
                    }
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    PmDropdownField(
                        label = stringResource(R.string.routes_profile_label),
                        selectedText = selectedProfile?.name ?: "",
                        options = uiState.profiles.map { it.name },
                        onSelect = { idx -> callbacks.onSelectProfile(uiState.profiles[idx].id) },
                    )
                    if (activeSessionProfile != null) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        Text(
                            text = stringResource(R.string.routes_active_session_label, activeSessionProfile.name),
                            style = PmType.Caption.copy(color = PmColor.AccentBase),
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

            // R1: Pre-save conflicts banner (local OS-exclusion/KillSwitch + backend preview conflicts).
            if (localConflicts.isNotEmpty() || backendConflicts.isNotEmpty()) {
                item(key = "header-routing-conflicts") {
                    PmPanelCard(
                        backgroundColor = PmColor.SurfaceS2,
                        borderColor = PmColor.LevelWarn,
                        padding = PmSpace.s4,
                    ) {
                        Text(
                            text = stringResource(R.string.routes_conflicts_title),
                            style = PmType.SectionSmall.copy(color = PmColor.LevelWarn),
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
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

            // R1: Attached add-on routing layers (toggleable per profile without mutating other profiles).
            if (selectedProfile != null) {
                item(key = "header-routing-layers") {
                    val layers = detail?.routingLayers.orEmpty()
                    PmPanelCard {
                        Text(
                            text = stringResource(R.string.routes_layers_title),
                            style = PmType.SectionSmall,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        if (layers.isEmpty()) {
                            Text(
                                text = stringResource(R.string.routes_layers_empty),
                                style = PmType.Caption,
                            )
                        } else {
                            layers.forEachIndexed { idx, layer ->
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = PmSpace.s2),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = layer.name.ifBlank { layer.presetId.ifBlank { layer.id } },
                                            style = PmType.Body,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                        val layerMeta = if (layer.catchAllMode == "override" && layer.defaultRouteAction.isNotBlank()) {
                                            stringResource(
                                                R.string.routes_layer_override_catch_all,
                                                routeActionLabel(layer.defaultRouteAction),
                                            )
                                        } else {
                                            stringResource(R.string.routes_layer_matches_only)
                                        }
                                        Text(text = layerMeta, style = PmType.CaptionSmall)
                                    }
                                    PmToggle(
                                        checked = layer.enabled,
                                        onCheckedChange = { next ->
                                            callbacks.onToggleRoutingLayer(selectedProfile.id, layer.id, next)
                                        },
                                    )
                                    PmIconButton(
                                        iconRes = R.drawable.ic_pm_delete,
                                        contentDescription = stringResource(R.string.action_remove),
                                        tint = PmColor.LevelError,
                                        onClick = { callbacks.onRemoveRoutingLayer(selectedProfile.id, layer.id) },
                                    )
                                }
                                if (idx < layers.lastIndex) PmHairlineDivider(color = PmColor.LineSubtle)
                            }
                        }
                    }
                }
            }

            // 1-click Throne-style Routing Presets selector with optional matches-only layer mode.
            if (selectedProfile != null) {
                item(key = "header-routing-presets") {
                    val activePreset = presets.firstOrNull { it.id == detail?.activePresetId }
                    PmPanelCard {
                        Text(
                            text = stringResource(R.string.routes_presets_title),
                            style = PmType.SectionSmall,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = activePreset?.localizedDescription(isRussian)
                                ?: stringResource(R.string.routes_presets_caption),
                            style = PmType.Caption,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        PmToggleRow(
                            title = stringResource(R.string.routes_preset_matches_only_toggle),
                            checked = presetMatchesOnly,
                            onCheckedChange = { presetMatchesOnly = it },
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        FlowRow(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            presets.forEach { preset ->
                                val isActive = detail?.activePresetId == preset.id ||
                                    detail?.routingLayers?.any { it.presetId == preset.id && it.enabled } == true
                                PmSelectableChip(
                                    label = preset.localizedName(isRussian),
                                    selected = isActive,
                                    onClick = {
                                        callbacks.onApplyRoutingLayer(
                                            selectedProfile.id,
                                            preset.id,
                                            presetMatchesOnly,
                                            "",
                                        )
                                    },
                                )
                            }
                        }
                    }
                }
            }

            if (showNewRuleEditor) {
                item(key = "header-new-rule") {
                    PmPanelCard(backgroundColor = PmColor.SurfaceS2, borderColor = PmColor.AccentEdge) {
                        Text(
                            text = stringResource(R.string.routes_add_rule_title),
                            style = PmType.SectionSmall,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmSearchableDropdownField(
                            label = stringResource(R.string.routes_match_type_label),
                            selectedText = matchKindLabel(newRuleKind),
                            options = matchKindLabels,
                            searchPlaceholder = stringResource(R.string.routes_search_match_placeholder),
                            onSelect = { idx -> newRuleKind = matchKinds[idx] },
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        if (newRuleKind == RouteMatchKind.RULESET && uiState.ruleSets.isNotEmpty()) {
                            val rsOptions = uiState.ruleSets.map { it.id to it.name }
                            val selectedRs = rsOptions.firstOrNull { it.first == newRuleMatcher }?.second
                                ?: rsOptions.first().second
                            PmSearchableDropdownField(
                                label = stringResource(R.string.route_match_ruleset),
                                selectedText = selectedRs,
                                options = rsOptions.map { it.second },
                                searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                                onSelect = { idx -> newRuleMatcher = rsOptions[idx].first },
                            )
                        } else {
                            PmTextInput(
                                value = newRuleMatcher,
                                onValueChange = { newRuleMatcher = it },
                                placeholder = stringResource(R.string.routes_matcher_placeholder),
                                mono = true,
                            )
                            if (newRuleKind == RouteMatchKind.SUFFIX || newRuleKind == RouteMatchKind.EXACT) {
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
                                        val isZoneSelected = newRuleKind == RouteMatchKind.SUFFIX &&
                                            newRuleMatcher.trim().trimStart('.').equals(cleanZone, ignoreCase = true)
                                        PmSelectableChip(
                                            label = zone,
                                            selected = isZoneSelected,
                                            mono = true,
                                            onClick = {
                                                newRuleKind = RouteMatchKind.SUFFIX
                                                newRuleMatcher = zone
                                            },
                                        )
                                    }
                                }
                            }
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        val selectedActionLabel = actionPairs.firstOrNull { it.first == newRuleAction }?.second
                            ?: newRuleAction
                        PmSearchableDropdownField(
                            label = stringResource(R.string.routes_target_label),
                            selectedText = selectedActionLabel,
                            options = actionPairs.map { it.second },
                            searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                            onSelect = { idx -> newRuleAction = actionPairs[idx].first },
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmTextInput(
                            value = newRuleComment,
                            onValueChange = { newRuleComment = it },
                            placeholder = stringResource(R.string.routes_comment_placeholder),
                        )
                        if (newRuleAction.startsWith("server:")) {
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            PmToggleRow(
                                title = stringResource(R.string.routes_strict_label),
                                checked = newRuleStrict,
                                onCheckedChange = { newRuleStrict = it },
                            )
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s4))
                        Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
                            PmPrimaryButton(
                                label = stringResource(R.string.action_add),
                                enabled = newRuleMatcher.trim().isNotEmpty(),
                                onClick = {
                                    val targetSrvName = newRuleAction.removePrefix("server:")
                                    val resolvedServerId = if (newRuleAction.startsWith("server:")) {
                                        serverNameToId[targetSrvName].orEmpty()
                                    } else {
                                        ""
                                    }
                                    val newRule = RouteRuleEditorLogic.buildRule(
                                        id = "rule-${System.currentTimeMillis()}",
                                        kind = newRuleKind,
                                        value = newRuleMatcher,
                                        action = newRuleAction,
                                        enabled = true,
                                        strict = newRuleStrict && newRuleAction.startsWith("server:"),
                                        serverId = resolvedServerId,
                                        comment = newRuleComment,
                                    )
                                    draftRules = listOf(newRule) + draftRules
                                    newRuleMatcher = ""
                                    newRuleComment = ""
                                    newRuleStrict = false
                                    onDismissNewRule()
                                },
                            )
                            PmSecondaryButton(
                                label = stringResource(R.string.action_cancel),
                                onClick = onDismissNewRule,
                            )
                        }
                    }
                }
            }

            // Ordered rule cards with stable keys, smooth lifted drag-and-drop reorder, Move Up/Down, inline edit, priority & shadow hints.
            itemsIndexed(
                items = draftRules,
                key = { idx, rule -> rule.id.ifBlank { "rule-fallback-$idx" } },
            ) { idx, rule ->
                val ruleKey = rule.id.ifBlank { "rule-fallback-$idx" }
                val expanded = expandedRuleKey == ruleKey
                val isDragging = draggingRuleKey == ruleKey
                val shadowedBy = remember(draftRules, idx) {
                    RouteRuleEditorLogic.findShadowingRuleIndex(draftRules, idx)
                }
                val kind = RouteRuleEditorLogic.matchKindOf(rule)
                val value = RouteRuleEditorLogic.matchValueOf(rule)
                val title = rule.comment.ifEmpty { rule.name }.ifEmpty { value.ifEmpty { "rule-${idx + 1}" } }
                val targetLabel = routeActionLabel(rule.action)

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
                val swapThresholdPx = with(density) { 64.dp.toPx() }

                PmPanelCard(
                    borderColor = if (isDragging) PmColor.AccentBase else PmColor.LineDefault,
                    backgroundColor = if (isDragging) PmColor.SurfaceS2 else PmColor.SurfaceS1,
                    modifier = Modifier
                        .then(if (isDragging) Modifier.zIndex(10f) else Modifier.animateItem())
                        .graphicsLayer {
                            translationY = if (isDragging) dragOffsetY else 0f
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
                        // Draggable 6-dot grip handle with smooth visual lift & animated neighbor displacement.
                        Box(
                            modifier = Modifier
                                .defaultMinSize(minWidth = 36.dp, minHeight = PmSize.TouchTargetMin)
                                .pointerInput(ruleKey, draftRules.size) {
                                    detectVerticalDragGestures(
                                        onDragStart = {
                                            draggingRuleKey = ruleKey
                                            dragOffsetY = 0f
                                            view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
                                        },
                                        onDragEnd = {
                                            draggingRuleKey = null
                                            dragOffsetY = 0f
                                        },
                                        onDragCancel = {
                                            draggingRuleKey = null
                                            dragOffsetY = 0f
                                        },
                                        onVerticalDrag = { change, dragAmount ->
                                            change.consume()
                                            dragOffsetY += dragAmount
                                            val curIdx = draftRules.indexOfFirst { it.id.ifBlank { "" } == rule.id.ifBlank { "" } }
                                                .takeIf { it >= 0 } ?: idx
                                            if (dragOffsetY <= -swapThresholdPx && curIdx > 0) {
                                                draftRules = RouteRuleEditorLogic.moveRule(draftRules, curIdx, curIdx - 1)
                                                dragOffsetY += swapThresholdPx
                                                view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
                                            } else if (dragOffsetY >= swapThresholdPx && curIdx < draftRules.lastIndex) {
                                                draftRules = RouteRuleEditorLogic.moveRule(draftRules, curIdx, curIdx + 1)
                                                dragOffsetY -= swapThresholdPx
                                                view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
                                            }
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
                                draftRules = draftRules.mapIndexed { i, r ->
                                    if (i == idx) r.copy(enabled = nextEnabled) else r
                                }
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
                                draftRules = draftRules.mapIndexed { i, r -> if (i == idx) rebuilt else r }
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
                                draftRules = draftRules.mapIndexed { i, r -> if (i == idx) rebuilt else r }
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
                                    serverNameToId[nextAction.removePrefix("server:")].orEmpty()
                                } else {
                                    ""
                                }
                                draftRules = draftRules.mapIndexed { i, r ->
                                    if (i == idx) r.copy(
                                        action = nextAction,
                                        serverId = nextSrvId,
                                        strict = r.strict && nextAction.startsWith("server:"),
                                    ) else r
                                }
                            },
                        )
                        if (rule.action.startsWith("server:")) {
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            PmToggleRow(
                                title = stringResource(R.string.routes_strict_label),
                                checked = rule.strict,
                                onCheckedChange = { nextStrict ->
                                    draftRules = draftRules.mapIndexed { i, r ->
                                        if (i == idx) r.copy(strict = nextStrict) else r
                                    }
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
                                        draftRules = RouteRuleEditorLogic.moveRule(draftRules, idx, idx - 1)
                                    },
                                )
                            }
                            if (idx < draftRules.lastIndex) {
                                PmGhostButton(
                                    label = stringResource(R.string.action_move_down),
                                    onClick = {
                                        draftRules = RouteRuleEditorLogic.moveRule(draftRules, idx, idx + 1)
                                    },
                                )
                            }
                            PmDestructiveButton(
                                label = stringResource(R.string.action_delete),
                                onClick = {
                                    expandedRuleKey = null
                                    draftRules = draftRules.filterIndexed { i, _ -> i != idx }
                                },
                            )
                        }
                        }
                    }
                }
            }

            // Always-last editable "Remaining" ("Остальное") card (F03).
            item(key = "footer-catch-all") {
                PmPanelCard(
                    modifier = Modifier.clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = { catchAllExpanded = !catchAllExpanded },
                    ),
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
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
                                text = stringResource(R.string.route_catch_all),
                                style = PmType.SectionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = when (draftDefaultAction) {
                                    "proxy" -> "${stringResource(R.string.routes_catch_all_vpn)} ($defaultServerLabel)"
                                    else -> routeActionLabel(draftDefaultAction)
                                },
                                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                            )
                        }
                        PmIcon(
                            resId = if (catchAllExpanded) R.drawable.ic_pm_down else R.drawable.ic_pm_right,
                            contentDescription = null,
                            tint = PmColor.AccentBase,
                            size = 20.dp,
                        )
                    }
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    val quickCatchAllIndex = if (draftDefaultAction == "direct") 1 else 0
                    PmSegmentedTrack(
                        options = listOf(
                            stringResource(R.string.routes_catch_all_vpn),
                            stringResource(R.string.route_direct),
                        ),
                        selectedIndex = quickCatchAllIndex,
                        onSelect = { idx ->
                            draftDefaultAction = if (idx == 1) "direct" else "proxy"
                        },
                    )
                    if (catchAllExpanded) {
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmHairlineDivider()
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        val catchAllOptions = listOf(
                            "proxy" to "${stringResource(R.string.routes_catch_all_vpn)} ($defaultServerLabel)",
                            "direct" to stringResource(R.string.route_direct),
                            "block" to stringResource(R.string.route_block),
                        )
                        val selectedCatchAll = catchAllOptions.firstOrNull { it.first == draftDefaultAction }?.second
                            ?: routeActionLabel(draftDefaultAction)
                        PmSearchableDropdownField(
                            label = stringResource(R.string.routes_catch_all_edit_hint),
                            selectedText = selectedCatchAll,
                            options = catchAllOptions.map { it.second },
                            searchPlaceholder = stringResource(R.string.routes_search_target_placeholder),
                            onSelect = { idx -> draftDefaultAction = catchAllOptions[idx].first },
                        )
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

            // "Import set" quick attach + Save button.
            item(key = "footer-actions") {
                Column(verticalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
                    ) {
                        PmSecondaryButton(
                            label = stringResource(R.string.routes_import_set),
                            iconRes = R.drawable.ic_pm_import,
                            onClick = { showAttachSetPicker = !showAttachSetPicker },
                            modifier = Modifier.weight(1f),
                        )
                        if (hasUnsaved) {
                            PmPrimaryButton(
                                label = stringResource(R.string.action_save),
                                onClick = {
                                    val pid = selectedProfile?.id ?: return@PmPrimaryButton
                                    callbacks.onSaveProfileRouting(
                                        pid,
                                        RoutingConfigUi(rules = draftRules, defaultAction = draftDefaultAction),
                                    )
                                },
                            )
                        }
                    }

                    if (showAttachSetPicker) {
                        PmPanelCard(backgroundColor = PmColor.SurfaceS2) {
                            if (uiState.ruleSets.isEmpty()) {
                                Text(text = stringResource(R.string.rulesets_empty), style = PmType.Caption)
                            } else {
                                uiState.ruleSets.forEach { rs ->
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                                            .clickable(
                                                interactionSource = remember { MutableInteractionSource() },
                                                indication = null,
                                                onClick = {
                                                    val rsAction = rs.defaultAction.ifBlank { "direct" }
                                                    val rule = RouteRuleUi(
                                                        id = "rs-${rs.id}-${System.currentTimeMillis()}",
                                                        name = rs.name,
                                                        enabled = true,
                                                        ruleSets = listOf(rs.id),
                                                        action = rsAction,
                                                    )
                                                    draftRules = draftRules + rule
                                                    showAttachSetPicker = false
                                                },
                                            ),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            text = rs.name,
                                            style = PmType.Body,
                                            modifier = Modifier.weight(1f),
                                        )
                                        Text(
                                            text = routeActionLabel(rs.defaultAction.ifBlank { "direct" }),
                                            style = PmType.Caption,
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }

            // Dry-run route checker evaluating UNSAVED draft order + showing reason (F03).
            item(key = "footer-route-check") {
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
                            selectedProfile?.id?.let { pid ->
                                callbacks.onEvaluateDraftRoute(
                                    pid,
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
                            "proxy" -> defaultServerLabel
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
                        val activeOutLabel = when (activeEval.outbound.lowercase(Locale.ROOT)) {
                            "direct" -> stringResource(R.string.route_direct)
                            "block" -> stringResource(R.string.route_block)
                            "proxy" -> activeSessionProfile?.serverNames?.firstOrNull() ?: defaultServerLabel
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
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RuleSetsPane(
    uiState: ClientUiState,
    showNewSetEditor: Boolean,
    onDismissNewSet: () -> Unit,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    var newName by remember { mutableStateOf("") }
    var newLines by remember { mutableStateOf("") }
    var newRemoteUrl by remember { mutableStateOf("") }
    var editingSetId by remember { mutableStateOf<String?>(null) }
    var editLines by remember { mutableStateOf("") }
    var editRemoteUrl by remember { mutableStateOf("") }
    var catalogSearch by remember { mutableStateOf(uiState.routingCatalogQuery) }

    val selectedProfile = uiState.editingRoutesProfile ?: uiState.activeProfile ?: uiState.profiles.firstOrNull()
    val detail = uiState.editingProfileDetail?.takeIf { it.id == selectedProfile?.id }
    val linkByRuleSetId = remember(detail?.ruleSetLinks) {
        detail?.ruleSetLinks.orEmpty().associateBy { it.ruleSetId }
    }
    val isRussian = RouteRuleEditorLogic.isRussianLocale(uiState.settings.language)
    val mirrors = listOf("direct", "jsdelivr_fastly", "jsdelivr_cf")
    val mirrorLabels = listOf(
        stringResource(R.string.ruleset_mirror_github),
        stringResource(R.string.ruleset_mirror_fastly),
        stringResource(R.string.ruleset_mirror_cf),
    )
    val selectedMirrorIdx = mirrors.indexOf(uiState.settings.ruleSetMirror).coerceAtLeast(0)
    val filteredSets = remember(uiState.ruleSets, catalogSearch, isRussian) {
        val q = catalogSearch.trim().lowercase(Locale.ROOT)
        if (q.isEmpty()) uiState.ruleSets
        else uiState.ruleSets.filter { rs ->
            rs.name.lowercase(Locale.ROOT).contains(q) ||
                rs.id.lowercase(Locale.ROOT).contains(q) ||
                rs.description.lowercase(Locale.ROOT).contains(q) ||
                rs.localizedCoverageSummary(isRussian).lowercase(Locale.ROOT).contains(q)
        }
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s5, bottom = PmSpace.s7),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
    ) {
        // R2: Search across rule sets, Throne profiles, and GeoSite/GeoIP service groups.
        PmTextInput(
            value = catalogSearch,
            onValueChange = { next ->
                catalogSearch = next
                callbacks.onSearchRoutingCatalog(next)
            },
            placeholder = stringResource(R.string.ruleset_search_placeholder),
            leadingIcon = R.drawable.ic_pm_search,
            imeAction = ImeAction.Search,
        )

        // R3: Two-level updater — Level 1: Throne Country Profile Index refresh.
        PmPanelCard {
            Text(
                text = stringResource(R.string.ruleset_throne_index_title),
                style = PmType.SectionSmall,
            )
            Spacer(modifier = Modifier.height(PmSpace.s1))
            Text(
                text = stringResource(R.string.ruleset_throne_index_caption),
                style = PmType.Caption,
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
            FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                listOf("Russia", "Iran", "China").forEach { country ->
                    PmOutlineButton(
                        label = if (uiState.throneIndexSyncing) stringResource(R.string.ruleset_throne_syncing) else country,
                        enabled = !uiState.throneIndexSyncing,
                        onClick = { callbacks.onSyncThroneIndex(country) },
                    )
                }
            }
        }

        // Remote GeoIP / GeoSite / AntiZapret mirror selector (Level 2 content updates).
        PmPanelCard {
            Text(
                text = stringResource(R.string.ruleset_mirror_title),
                style = PmType.SectionSmall,
            )
            Spacer(modifier = Modifier.height(PmSpace.s1))
            Text(
                text = stringResource(R.string.ruleset_mirror_caption),
                style = PmType.Caption,
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmSegmentedTrack(
                options = mirrorLabels,
                selectedIndex = selectedMirrorIdx,
                onSelect = { idx -> callbacks.onSetRuleSetMirror(mirrors[idx]) },
            )
        }

        // R2: Searchable catalog & GeoSite/GeoIP service groups from core.
        if (uiState.routingCatalog.isNotEmpty() && catalogSearch.isNotBlank()) {
            PmPanelCard {
                Text(
                    text = stringResource(R.string.ruleset_catalog_title),
                    style = PmType.SectionSmall,
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                uiState.routingCatalog.take(12).forEachIndexed { idx, entry ->
                    Column(modifier = Modifier.fillMaxWidth().padding(vertical = PmSpace.s2)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            Text(
                                text = entry.localizedName(isRussian),
                                style = PmType.Body,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (entry.defaultAction.isNotBlank()) {
                                PmMonoBadge(text = routeActionLabel(entry.defaultAction), color = PmColor.AccentBase)
                            }
                        }
                        val desc = entry.localizedDescription(isRussian)
                        if (desc.isNotBlank()) {
                            Text(text = desc, style = PmType.CaptionSmall)
                        }
                        if (entry.dependencies.isNotEmpty()) {
                            Text(
                                text = stringResource(R.string.ruleset_catalog_deps, entry.dependencies.joinToString(", ")),
                                style = PmType.MonoSmall,
                            )
                        }
                        if (entry.lastError.isNotBlank()) {
                            Text(
                                text = UiFormat.redactUrls(entry.lastError),
                                style = PmType.CaptionSmall.copy(color = PmColor.LevelError),
                            )
                        }
                        if (selectedProfile != null) {
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            FlowRow(
                                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            ) {
                                if (entry.kind == "preset" || entry.kind == "throne") {
                                    PmSmallPrimaryButton(
                                        label = stringResource(R.string.ruleset_action_attach),
                                        onClick = { callbacks.onApplyRoutingLayer(selectedProfile.id, entry.id, true, "") },
                                    )
                                } else {
                                    PmSmallPrimaryButton(
                                        label = stringResource(R.string.ruleset_action_attach),
                                        onClick = {
                                            callbacks.onSetProfileRuleSetLink(
                                                selectedProfile.id,
                                                ProfileRuleSetLinkUi(
                                                    ruleSetId = entry.id,
                                                    enabled = true,
                                                    action = entry.defaultAction.ifBlank { "direct" },
                                                ),
                                            )
                                        },
                                    )
                                }
                            }
                        }
                    }
                    if (idx < uiState.routingCatalog.take(12).lastIndex) PmHairlineDivider(color = PmColor.LineSubtle)
                }
            }
        }
        if (showNewSetEditor) {
            val report = remember(newName, newLines) {
                RouteRuleEditorLogic.validateRuleSetLines("", newName.trim(), newLines)
            }
            PmPanelCard(backgroundColor = PmColor.SurfaceS2, borderColor = PmColor.AccentEdge) {
                Text(text = stringResource(R.string.ruleset_create_title), style = PmType.SectionSmall)
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmTextInput(
                    value = newName,
                    onValueChange = { newName = it },
                    placeholder = stringResource(R.string.ruleset_name_placeholder),
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmTextInput(
                    value = newRemoteUrl,
                    onValueChange = { newRemoteUrl = it },
                    placeholder = stringResource(R.string.ruleset_remote_url_placeholder),
                    mono = true,
                    keyboardType = KeyboardType.Uri,
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmMultiLineEditor(
                    value = newLines,
                    onValueChange = { newLines = it },
                    placeholder = stringResource(R.string.ruleset_entries_placeholder),
                    minHeight = 120.dp,
                )
                if (report.duplicateCount > 0) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = stringResource(R.string.ruleset_duplicates_warning, report.duplicateCount),
                        style = PmType.Caption.copy(color = PmColor.LevelWarn),
                    )
                }
                if (report.invalidLines.isNotEmpty()) {
                    Spacer(modifier = Modifier.height(PmSpace.s1))
                    Text(
                        text = stringResource(R.string.ruleset_invalid_lines_warning, report.invalidLines.joinToString(", ")),
                        style = PmType.Caption.copy(color = PmColor.LevelError),
                    )
                }
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmSecondaryButton(
                    label = stringResource(R.string.ruleset_import_file),
                    iconRes = R.drawable.ic_pm_folder,
                    onClick = {
                        callbacks.onOpenRuleSetFile { importedText ->
                            newLines = if (newLines.isBlank()) importedText else "$newLines\n$importedText"
                        }
                    },
                    fillWidth = true,
                )
                Spacer(modifier = Modifier.height(PmSpace.s4))
                Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
                    PmPrimaryButton(
                        label = stringResource(R.string.action_save),
                        enabled = newName.trim().isNotEmpty() && report.invalidLines.isEmpty(),
                        onClick = {
                            callbacks.onSaveRuleSet(report.ruleSet.copy(remoteUrl = newRemoteUrl.trim()))
                            newName = ""
                            newLines = ""
                            newRemoteUrl = ""
                            onDismissNewSet()
                        },
                    )
                    PmSecondaryButton(
                        label = stringResource(R.string.action_cancel),
                        onClick = onDismissNewSet,
                    )
                }
            }
        }

        if (filteredSets.isEmpty()) {
            Text(text = stringResource(R.string.rulesets_empty), style = PmType.Caption)
            return
        }

        filteredSets.forEach { rs ->
            val isEditing = editingSetId == rs.id
            val totalEntries = rs.domains.size + rs.domainSuffixes.size + rs.domainKeywords.size + rs.cidrs.size
            val remotePreview = uiState.ruleSetRemotePreview?.takeIf { it.ruleSetId == rs.id }
            val hasRemoteSource = rs.remoteUrls.isNotEmpty() || rs.remoteUrl.isNotBlank()
            val profileLink = linkByRuleSetId[rs.id]
            val isAttached = profileLink != null || rs.attachmentStatus == "active" || rs.attachmentStatus == "attached_disabled"
            val perProfileEnabled = profileLink?.enabled ?: rs.enabled
            val statusLabel = when (rs.attachmentStatus) {
                "active" -> stringResource(R.string.ruleset_status_active)
                "attached_disabled" -> stringResource(R.string.ruleset_status_attached_disabled)
                else -> stringResource(R.string.ruleset_status_not_attached)
            }
            val statusColor = when (rs.attachmentStatus) {
                "active" -> PmColor.StatusOk
                "attached_disabled" -> PmColor.LevelWarn
                else -> PmColor.TextSecondary
            }
            val coverageText = rs.localizedCoverageSummary(isRussian)

            PmPanelCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            Text(
                                text = rs.name,
                                style = PmType.SectionSmall,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                            PmMonoBadge(
                                text = statusLabel,
                                color = statusColor,
                            )
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = buildString {
                                append("$totalEntries")
                                if (rs.builtIn) {
                                    append(" · ")
                                    append(stringResource(R.string.ruleset_builtin_badge))
                                }
                                if (rs.usedByProfiles.isNotEmpty()) {
                                    append(" · ")
                                    append(rs.usedByProfiles.joinToString(", "))
                                }
                            },
                            style = PmType.Caption,
                        )
                        if (coverageText.isNotBlank()) {
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = coverageText,
                                style = PmType.CaptionSmall,
                            )
                        }
                        if (rs.sourceVersion.isNotEmpty() || rs.sourceLicense.isNotEmpty()) {
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = stringResource(
                                    R.string.ruleset_remote_meta,
                                    rs.sourceVersion.ifEmpty { "—" },
                                    rs.sourceLicense.ifEmpty { "—" },
                                ),
                                style = PmType.CaptionSmall,
                            )
                        }
                    }
                    Spacer(modifier = Modifier.width(PmSpace.s2))
                    PmToggle(
                        checked = perProfileEnabled,
                        onCheckedChange = { nextEnabled ->
                            if (selectedProfile != null && isAttached) {
                                // R1: Toggle per-profile link without mutating other profiles globally.
                                callbacks.onSetProfileRuleSetLink(
                                    selectedProfile.id,
                                    ProfileRuleSetLinkUi(
                                        ruleSetId = rs.id,
                                        enabled = nextEnabled,
                                        action = profileLink?.action.orEmpty().ifBlank { rs.defaultAction },
                                    ),
                                )
                            } else {
                                callbacks.onSetRuleSetEnabled(rs.id, nextEnabled)
                            }
                        },
                    )
                }

                if (rs.lastError.isNotBlank()) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = UiFormat.redactUrls(rs.lastError),
                        style = PmType.CaptionSmall.copy(color = PmColor.LevelError),
                    )
                }

                if (rs.migrationHint == "legacy_antizapret_refilter") {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    PmPanelCard(backgroundColor = PmColor.SurfaceS2, borderColor = PmColor.LevelWarn, padding = PmSpace.s3) {
                        Text(
                            text = stringResource(R.string.ruleset_migration_antizapret),
                            style = PmType.Caption.copy(color = PmColor.LevelWarn),
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            PmGhostButton(
                                label = stringResource(R.string.ruleset_migrate_to_antizapret),
                                tint = PmColor.AccentBase,
                                onClick = { callbacks.onMigrateLegacyAntiZapret("antizapret") },
                            )
                            PmGhostButton(
                                label = stringResource(R.string.ruleset_migrate_to_refilter),
                                tint = PmColor.AccentBase,
                                onClick = { callbacks.onMigrateLegacyAntiZapret("refilter") },
                            )
                        }
                    }
                }

                Spacer(modifier = Modifier.height(PmSpace.s3))
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    if (selectedProfile != null) {
                        if (isAttached) {
                            PmGhostButton(
                                label = stringResource(R.string.ruleset_action_detach),
                                onClick = {
                                    callbacks.onAttachRuleSet(selectedProfile.id, rs.id, false)
                                },
                            )
                        } else {
                            PmSmallPrimaryButton(
                                label = stringResource(R.string.ruleset_action_attach),
                                onClick = {
                                    callbacks.onAttachRuleSet(selectedProfile.id, rs.id, true)
                                },
                            )
                        }
                    }
                    if (hasRemoteSource) {
                        PmOutlineButton(
                            label = stringResource(R.string.ruleset_action_update_now),
                            enabled = !uiState.ruleSetRemoteLoading,
                            onClick = {
                                // Always pass "" so Go fetches using stored unredacted RemoteURL/RemoteURLs + active mirror.
                                callbacks.onApplyRemoteRuleSet(rs.id, "")
                            },
                        )
                    }
                    PmGhostButton(
                        label = stringResource(R.string.ruleset_copy_for_edit),
                        onClick = {
                            callbacks.onDuplicateRuleSet(rs.id, "${rs.name} (copy)")
                        },
                    )
                    PmGhostButton(
                        label = stringResource(if (isEditing) R.string.action_close else R.string.action_edit),
                        onClick = {
                            if (isEditing) {
                                editingSetId = null
                                callbacks.onClearRemoteRuleSetPreview()
                            } else {
                                editingSetId = rs.id
                                editLines = formatRuleSetLines(rs)
                                editRemoteUrl = if (rs.remoteUrls.size > 1 || rs.remoteUrl.contains("[REDACTED]")) {
                                    ""
                                } else {
                                    rs.remoteUrl
                                }
                                callbacks.onClearRemoteRuleSetPreview()
                            }
                        },
                    )
                }

                if (isEditing) {
                    val editReport = remember(rs.id, editLines) {
                        RouteRuleEditorLogic.validateRuleSetLines(rs.id, rs.name, editLines, existing = rs)
                    }
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    if (rs.usedByProfiles.isNotEmpty()) {
                        Text(
                            text = stringResource(R.string.ruleset_impact_warning, rs.usedByProfiles.joinToString(", ")),
                            style = PmType.Caption.copy(color = PmColor.LevelWarn),
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                    }
                    PmMultiLineEditor(
                        value = editLines,
                        onValueChange = { editLines = it },
                        placeholder = stringResource(R.string.ruleset_entries_placeholder),
                        minHeight = 140.dp,
                    )
                    if (editReport.duplicateCount > 0) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        Text(
                            text = stringResource(R.string.ruleset_duplicates_warning, editReport.duplicateCount),
                            style = PmType.Caption.copy(color = PmColor.LevelWarn),
                        )
                    }
                    if (editReport.invalidLines.isNotEmpty()) {
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = stringResource(R.string.ruleset_invalid_lines_warning, editReport.invalidLines.joinToString(", ")),
                            style = PmType.Caption.copy(color = PmColor.LevelError),
                        )
                    }
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    PmSecondaryButton(
                        label = stringResource(R.string.ruleset_import_file),
                        iconRes = R.drawable.ic_pm_folder,
                        onClick = {
                            callbacks.onOpenRuleSetFile { importedText ->
                                editLines = if (editLines.isBlank()) importedText else "$editLines\n$importedText"
                            }
                        },
                        fillWidth = true,
                    )
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    // Manual HTTPS remote RuleSet update with preview & last-known-good fallback (F03).
                    PmTextInput(
                        value = editRemoteUrl,
                        onValueChange = { editRemoteUrl = it },
                        placeholder = stringResource(R.string.ruleset_remote_url_placeholder),
                        mono = true,
                        keyboardType = KeyboardType.Uri,
                    )
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    PmSecondaryButton(
                        label = stringResource(R.string.ruleset_remote_check),
                        enabled = !uiState.ruleSetRemoteLoading && (
                            (editRemoteUrl.trim().lowercase(Locale.ROOT).startsWith("https://") &&
                                !editRemoteUrl.contains("[REDACTED]")) ||
                                (editRemoteUrl.isBlank() && hasRemoteSource)
                            ),
                        onClick = {
                            val cleanUrl = editRemoteUrl.trim().takeUnless { it.contains("[REDACTED]") }.orEmpty()
                            callbacks.onPreviewRemoteRuleSet(rs.id, cleanUrl)
                        },
                        fillWidth = true,
                    )
                    if (remotePreview != null) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        if (remotePreview.ok) {
                            Text(
                                text = stringResource(
                                    R.string.ruleset_remote_preview,
                                    remotePreview.addedCount,
                                    remotePreview.removedCount,
                                    remotePreview.totalCount,
                                ),
                                style = PmType.Caption.copy(color = PmColor.LevelInfo),
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            PmPrimaryButton(
                                label = stringResource(R.string.ruleset_remote_apply),
                                enabled = !uiState.ruleSetRemoteLoading,
                                onClick = {
                                    val cleanUrl = editRemoteUrl.trim().takeUnless { it.contains("[REDACTED]") }.orEmpty()
                                    callbacks.onApplyRemoteRuleSet(rs.id, cleanUrl)
                                    editingSetId = null
                                },
                                fillWidth = true,
                            )
                        } else if (remotePreview.error.isNotEmpty()) {
                            Text(
                                text = UiFormat.redactUrls(remotePreview.error),
                                style = PmType.Caption.copy(color = PmColor.LevelError),
                            )
                        }
                    }
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s2)) {
                        PmPrimaryButton(
                            label = stringResource(R.string.action_save),
                            enabled = editReport.invalidLines.isEmpty(),
                            onClick = {
                                val cleanUrl = editRemoteUrl.trim().takeUnless { it.contains("[REDACTED]") }.orEmpty()
                                callbacks.onSaveRuleSet(editReport.ruleSet.copy(remoteUrl = cleanUrl))
                                editingSetId = null
                            },
                        )
                        if (!rs.builtIn) {
                            Spacer(modifier = Modifier.weight(1f))
                            PmDestructiveButton(
                                label = stringResource(R.string.action_delete),
                                onClick = {
                                    callbacks.onDeleteRuleSet(rs.id)
                                    editingSetId = null
                                },
                            )
                        }
                    }
                }
            }
        }
    }
}

internal fun formatRuleSetLines(rs: RuleSetUi): String = buildList {
    rs.domainSuffixes.forEach { s ->
        val clean = s.trim()
        if (clean.isNotEmpty()) {
            add(clean.removePrefix("suffix:").removePrefix("SUFFIX:"))
        }
    }
    rs.domains.forEach { d ->
        val clean = d.trim()
        if (clean.isNotEmpty()) {
            add(
                if (clean.startsWith("exact:", ignoreCase = true) || clean.startsWith("full:", ignoreCase = true)) {
                    clean
                } else {
                    "exact:$clean"
                }
            )
        }
    }
    rs.domainKeywords.forEach { kw ->
        val clean = kw.trim()
        if (clean.isNotEmpty()) {
            add(if (clean.startsWith("keyword:", ignoreCase = true)) clean else "keyword:$clean")
        }
    }
    rs.cidrs.forEach { c ->
        val clean = c.trim()
        if (clean.isNotEmpty()) {
            add(clean)
        }
    }
}.joinToString("\n")

internal fun parseRuleLinesToSet(
    id: String,
    name: String,
    raw: String,
    existing: RuleSetUi? = null,
): RuleSetUi = RouteRuleEditorLogic.validateRuleSetLines(id, name, raw, existing).ruleSet

/**
 * Full-page Per-App Split Tunneling screen matching design-handoff/light/layout/android-apps.png (F05):
 *  - Mode selector (Disabled / Exclude from VPN / Only selected in VPN)
 *  - Clear explanation distinguishing Android VPN app filter vs outbound domain/IP rules
 *  - Search by package & label + real OS app icons via PackageManager
 *  - Selected-first sort toggle + Clear selection + uninstalled saved-package handling
 *  - Explicit empty-selection guidance in Include mode
 */
@Composable
private fun AppsSplitPane(
    uiState: ClientUiState,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val persisted = uiState.settings.splitTunnel
    var draftMode by remember(persisted.mode) { mutableStateOf(persisted.mode) }
    var draftApps by remember(persisted.apps) { mutableStateOf(persisted.apps) }
    var query by remember { mutableStateOf("") }
    var selectedFirst by remember { mutableStateOf(false) }

    LaunchedEffect(Unit) {
        if (uiState.installedApps.isEmpty() && !uiState.loadingInstalledApps) {
            callbacks.onRefreshInstalledApps()
        }
    }

    val installedPkgSet = remember(uiState.installedApps) {
        uiState.installedApps.mapTo(HashSet()) { it.packageName }
    }
    val uninstalledSelected = remember(draftApps, installedPkgSet, query) {
        val q = query.trim().lowercase(Locale.ROOT)
        draftApps.filter { pkg ->
            pkg !in installedPkgSet && (q.isEmpty() || pkg.lowercase(Locale.ROOT).contains(q))
        }
    }
    val selectedSet = remember(draftApps) { draftApps.toSet() }
    val filtered = remember(uiState.installedApps, query, selectedFirst, selectedSet) {
        val q = query.trim().lowercase(Locale.ROOT)
        val matched = uiState.installedApps.filter { app ->
            q.isEmpty() ||
                app.label.lowercase(Locale.ROOT).contains(q) ||
                app.packageName.lowercase(Locale.ROOT).contains(q)
        }
        if (selectedFirst) {
            matched.sortedWith(
                compareByDescending<InstalledAppInfo> { it.packageName in selectedSet }
                    .thenBy { it.label.lowercase(Locale.ROOT) }
            )
        } else {
            matched.sortedBy { it.label.lowercase(Locale.ROOT) }
        }
    }

    val modes = listOf(SplitTunnelMode.DISABLED, SplitTunnelMode.EXCLUDE, SplitTunnelMode.INCLUDE)
    val modeLabels = listOf(
        stringResource(R.string.apps_mode_off),
        stringResource(R.string.apps_mode_exclude),
        stringResource(R.string.apps_mode_include),
    )

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s5, bottom = PmSpace.s5),
    ) {
        PmDropdownField(
            label = stringResource(R.string.apps_for_apps_label),
            selectedText = modeLabels[modes.indexOf(draftMode).coerceAtLeast(0)],
            options = modeLabels,
            onSelect = { idx -> draftMode = modes[idx] },
        )
        Spacer(modifier = Modifier.height(PmSpace.s3))
        Text(
            text = stringResource(
                when (draftMode) {
                    SplitTunnelMode.DISABLED -> R.string.split_caption_off
                    SplitTunnelMode.EXCLUDE -> R.string.apps_caption_exclude
                    SplitTunnelMode.INCLUDE -> R.string.apps_caption_include
                },
            ),
            style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
        )
        Spacer(modifier = Modifier.height(PmSpace.s1))
        Text(
            text = stringResource(R.string.apps_vpn_filter_note),
            style = PmType.CaptionSmall,
        )
        if (draftMode == SplitTunnelMode.INCLUDE && draftApps.isEmpty()) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = stringResource(R.string.apps_empty_include_warning),
                style = PmType.Caption.copy(color = PmColor.LevelWarn),
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s4))

        PmTextInput(
            value = query,
            onValueChange = { query = it },
            placeholder = stringResource(R.string.split_apps_search),
            leadingIcon = R.drawable.ic_pm_search,
            imeAction = ImeAction.Search,
        )
        Spacer(modifier = Modifier.height(PmSpace.s2))

        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmGhostButton(
                label = stringResource(R.string.apps_selected_first),
                active = selectedFirst,
                onClick = { selectedFirst = !selectedFirst },
            )
            if (draftApps.isNotEmpty()) {
                PmGhostButton(
                    label = stringResource(R.string.apps_clear_selection),
                    onClick = { draftApps = emptyList() },
                )
            }
            Spacer(modifier = Modifier.weight(1f))
            PmGhostButton(
                label = stringResource(R.string.action_refresh),
                enabled = !uiState.loadingInstalledApps,
                onClick = callbacks.onRefreshInstalledApps,
            )
        }

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            when {
                uiState.loadingInstalledApps && uiState.installedApps.isEmpty() && uninstalledSelected.isEmpty() -> {
                    Text(
                        text = stringResource(R.string.split_apps_loading),
                        style = PmType.Caption,
                        modifier = Modifier.align(Alignment.Center),
                    )
                }
                filtered.isEmpty() && uninstalledSelected.isEmpty() -> {
                    Text(
                        text = stringResource(R.string.split_apps_empty),
                        style = PmType.Caption,
                        modifier = Modifier.align(Alignment.Center),
                    )
                }
                else -> {
                    LazyColumn(modifier = Modifier.fillMaxSize()) {
                        if (uninstalledSelected.isNotEmpty()) {
                            item(key = "uninstalled-header") {
                                Text(
                                    text = stringResource(R.string.apps_uninstalled_section),
                                    style = PmType.Overline,
                                    modifier = Modifier.padding(top = PmSpace.s2, bottom = PmSpace.s2),
                                )
                            }
                            itemsIndexed(uninstalledSelected, key = { _, pkg -> "missing:$pkg" }) { idx, pkg ->
                                UninstalledAppSplitRow(
                                    packageName = pkg,
                                    onRemove = { draftApps = draftApps - pkg },
                                )
                                if (idx < uninstalledSelected.lastIndex || filtered.isNotEmpty()) {
                                    PmHairlineDivider(color = PmColor.LineSubtle)
                                }
                            }
                        }
                        itemsIndexed(filtered, key = { _, app -> app.packageName }) { idx, app ->
                            val checked = app.packageName in selectedSet
                            AppSplitRow(
                                app = app,
                                checked = checked,
                                onToggle = { nextChecked ->
                                    draftApps = if (nextChecked) {
                                        if (app.packageName in draftApps) draftApps else draftApps + app.packageName
                                    } else {
                                        draftApps - app.packageName
                                    }
                                },
                            )
                            if (idx < filtered.lastIndex) {
                                PmHairlineDivider(color = PmColor.LineSubtle)
                            }
                        }
                    }
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s3))
        val countText = if (selectedSet.isEmpty()) {
            stringResource(R.string.split_apps_none_selected)
        } else {
            pluralStringResource(R.plurals.apps_selected, selectedSet.size, selectedSet.size)
        }
        Text(
            text = "$countText · ${stringResource(R.string.profile_after_reconnect)}",
            style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
        )
        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmPrimaryButton(
            label = stringResource(R.string.action_save),
            fillWidth = true,
            onClick = {
                callbacks.onSaveSplitTunnel(
                    persisted.copy(
                        mode = draftMode,
                        apps = draftApps,
                    )
                )
            },
        )
    }
}

@Composable
private fun UninstalledAppSplitRow(
    packageName: String,
    onRemove: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
            .padding(vertical = PmSpace.s2),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PmIcon(
            resId = R.drawable.ic_pm_apps,
            contentDescription = null,
            tint = PmColor.TextDisabled,
            size = 24.dp,
        )
        Spacer(modifier = Modifier.width(PmSpace.s4))
        Column(modifier = Modifier.weight(1f)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                Text(
                    text = packageName,
                    style = PmType.MonoBody.copy(color = PmColor.TextSecondary),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                PmMonoBadge(
                    text = stringResource(R.string.apps_uninstalled_badge),
                    color = PmColor.LevelWarn,
                )
            }
        }
        Spacer(modifier = Modifier.width(PmSpace.s2))
        PmGhostButton(
            label = stringResource(R.string.action_remove),
            tint = PmColor.LevelError,
            onClick = onRemove,
        )
    }
}

@Composable
private fun AppSplitRow(
    app: InstalledAppInfo,
    checked: Boolean,
    onToggle: (Boolean) -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .toggleable(
                value = checked,
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                role = Role.Checkbox,
                onValueChange = onToggle,
            )
            .padding(vertical = PmSpace.s2),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OsAppIcon(packageName = app.packageName)
        Spacer(modifier = Modifier.width(PmSpace.s4))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = app.label.ifEmpty { app.packageName },
                style = PmType.BodyLarge,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = app.packageName,
                style = PmType.MonoSmall.copy(color = PmColor.TextSecondary),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Spacer(modifier = Modifier.width(PmSpace.s2))
        PmCheckbox(checked = checked, onCheckedChange = onToggle)
    }
}

/**
 * Loads the real installed app icon asynchronously via PackageManager without blocking
 * the main thread, falling back cleanly to ic_pm_apps.
 */
@Composable
private fun OsAppIcon(packageName: String) {
    val context = LocalContext.current
    var bitmap by remember(packageName) { mutableStateOf<ImageBitmap?>(null) }

    LaunchedEffect(packageName) {
        bitmap = withContext(Dispatchers.IO) {
            runCatching {
                val drawable = context.packageManager.getApplicationIcon(packageName)
                if (drawable is BitmapDrawable && drawable.bitmap != null) {
                    drawable.bitmap.asImageBitmap()
                } else {
                    val w = drawable.intrinsicWidth.coerceIn(32, 96)
                    val h = drawable.intrinsicHeight.coerceIn(32, 96)
                    val bmp = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
                    val canvas = Canvas(bmp)
                    drawable.setBounds(0, 0, canvas.width, canvas.height)
                    drawable.draw(canvas)
                    bmp.asImageBitmap()
                }
            }.getOrNull()
        }
    }

    val img = bitmap
    if (img != null) {
        Image(
            bitmap = img,
            contentDescription = null,
            modifier = Modifier
                .size(28.dp)
                .clip(RoundedCornerShape(PmRadius.Sm)),
        )
    } else {
        PmIcon(
            resId = R.drawable.ic_pm_apps,
            contentDescription = null,
            tint = PmColor.AccentBase,
            size = 24.dp,
        )
    }
}

@Composable
private fun matchKindLabel(kind: RouteMatchKind): String = when (kind) {
    RouteMatchKind.EXACT -> stringResource(R.string.route_match_exact)
    RouteMatchKind.SUFFIX -> stringResource(R.string.route_match_suffix)
    RouteMatchKind.KEYWORD -> stringResource(R.string.route_match_keyword)
    RouteMatchKind.CIDR -> stringResource(R.string.route_match_cidr)
    RouteMatchKind.RULESET -> stringResource(R.string.route_match_ruleset)
}

@Composable
private fun PmSelectableChip(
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

@Composable
private fun routeActionLabel(action: String): String {
    val norm = action.trim()
    return when {
        norm.equals("direct", ignoreCase = true) -> stringResource(R.string.route_direct)
        norm.equals("block", ignoreCase = true) -> stringResource(R.string.route_block)
        norm.equals("proxy", ignoreCase = true) -> stringResource(R.string.route_default_proxy)
        norm.startsWith("server:", ignoreCase = true) -> norm.substringAfter(":")
        else -> norm
    }
}
