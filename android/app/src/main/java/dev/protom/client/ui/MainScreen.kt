package dev.protom.client.ui

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutLinearInEasing
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearOutSlowInEasing
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.VectorConverter
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.LayoutDirection
import kotlin.math.roundToInt
import androidx.activity.compose.BackHandler
import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.displayCutoutPadding
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import dev.protom.client.R
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.MorePage
import dev.protom.client.state.SettingsActions

private data class NavTabSpec(
    val section: AppSection,
    @DrawableRes val iconRes: Int,
    val labelRes: Int,
)

private val APP_NAV_TABS = listOf(
    NavTabSpec(AppSection.OVERVIEW, R.drawable.ic_pm_overview, R.string.nav_overview),
    NavTabSpec(AppSection.RULES, R.drawable.ic_pm_routes, R.string.nav_rules),
    NavTabSpec(AppSection.MORE, R.drawable.ic_pm_more, R.string.nav_more),
)

private val LocalMainSectionSwipe = staticCompositionLocalOf<((HorizontalSwipe) -> Unit)?> { null }

/** Explicit opt-in for a blank spacer only, not for pages, cards or interactive content. */
@Composable
internal fun Modifier.mainSectionSwipeSpace(tag: String): Modifier {
    val swipe = LocalMainSectionSwipe.current ?: return this
    return testTag(tag).blankPaneSwipe(onSwipe = swipe)
}

/**
 * Responsive root shell for protoM Android:
 * - Phone (<600dp or short <480dp height): 3-tab bottom navigation bar
 * - Medium tablet (>=600dp wide, >=480dp tall, <840dp): Left navigation rail + 2-pane content
 * - Expanded (>=840dp wide, >=480dp tall): Left navigation rail + 2-column & dockable split monitoring panels
 */
@Composable
fun ProtomAppShell(
    uiState: ClientUiState,
    overviewCallbacks: OverviewCallbacks,
    profilesCallbacks: ProfilesScreenCallbacks,
    serversCallbacks: ServersScreenCallbacks,
    routesCallbacks: RoutesScreenCallbacks,
    settingsActions: SettingsActions,
    diagnosticsActions: DiagnosticsActions,
    onSelectSection: (AppSection) -> Unit,
    onSelectMorePage: (MorePage) -> Unit,
    onHandleBack: () -> Boolean,
    modifier: Modifier = Modifier,
    onOverviewSplitLayout: (Boolean) -> Unit = {},
) {
    val canHandleBack = uiState.fullscreenMonitorTab != null ||
        uiState.pendingSwitchProfileId != null ||
        (uiState.activeSection == AppSection.MORE && uiState.activeMorePage != MorePage.MENU) ||
        uiState.activeSection != AppSection.OVERVIEW

    BackHandler(enabled = canHandleBack) {
        onHandleBack()
    }

    // Draft holders live above the section switch so leaving a tab (which disposes
    // the screen) never drops unsaved profile/routing edits.
    val profilesScreenState = remember { ProfilesScreenState() }
    val routesScreenState = remember { RoutesScreenState() }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase),
    ) {
        // Short landscape windows keep the bottom tabs and a single scrollable pane;
        // the vertical navigation rail would clip the tabs below ~480dp height.
        val hasWideHeight = maxHeight >= 480.dp
        val isMedium = hasWideHeight && maxWidth >= 600.dp && maxWidth < 840.dp
        val isExpanded = hasWideHeight && maxWidth >= 840.dp
        val isWide = isMedium || isExpanded
        val gutter = PmSpace.s5
        val imeVisible = WindowInsets.ime.getBottom(LocalDensity.current) > 0
        // Charts stay composed beside Connections/Logs only on expanded split layout.
        val overviewSplitLayout = isExpanded && uiState.settings.wideSplitPanels
        LaunchedEffect(overviewSplitLayout) {
            onOverviewSplitLayout(overviewSplitLayout)
        }

        if (isWide) {
            Row(
                modifier = Modifier
                    .fillMaxSize()
                    .statusBarsPadding()
                    .navigationBarsPadding()
                    .displayCutoutPadding(),
            ) {
                PmNavigationRail(
                    activeSection = uiState.activeSection,
                    onSelectSection = onSelectSection,
                )
                Box(
                    modifier = Modifier
                        .width(1.dp)
                        .fillMaxHeight()
                        .background(PmColor.LineDefault),
                )
                Box(modifier = Modifier.weight(1f).fillMaxHeight()) {
                    ActiveSectionContent(
                        uiState = uiState,
                        overviewCallbacks = overviewCallbacks,
                        profilesCallbacks = profilesCallbacks,
                        serversCallbacks = serversCallbacks,
                        routesCallbacks = routesCallbacks,
                        settingsActions = settingsActions,
                        diagnosticsActions = diagnosticsActions,
                        onSelectSection = onSelectSection,
                        onSelectMorePage = onSelectMorePage,
                        isMediumWidth = isMedium,
                        isExpandedWidth = isExpanded,
                        gutter = gutter,
                        profilesScreenState = profilesScreenState,
                        routesScreenState = routesScreenState,
                    )
                    if (!uiState.toastMessage.isNullOrEmpty()) {
                        PmToast(
                            message = uiState.toastMessage,
                            modifier = Modifier
                                .align(Alignment.BottomCenter)
                                .padding(horizontal = gutter, vertical = PmSpace.s5),
                        )
                    }
                }
            }
        } else {
            val section = uiState.activeSection
            val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
            val chooseSection by rememberUpdatedState(onSelectSection)
            val swipe: (HorizontalSwipe) -> Unit = remember(section, rtl) {
                { direction ->
                    AndroidNavigation.swipeDestination(section, direction, rtl)?.let { chooseSection(it) }
                }
            }
            val showBottomTabs = uiState.fullscreenMonitorTab == null && !imeVisible
            val blankSwipe = swipe.takeIf { showBottomTabs && uiState.pendingSwitchProfileId == null }
            var scrubbing by remember { mutableStateOf(false) }
            var requestedByScrub by remember { mutableStateOf<AppSection?>(null) }
            LaunchedEffect(section) {
                if (requestedByScrub == section) requestedByScrub = null
            }
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .statusBarsPadding()
                    .displayCutoutPadding(),
            ) {
                Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
                    CompositionLocalProvider(LocalMainSectionSwipe provides blankSwipe) {
                        ActiveSectionContent(
                            uiState = uiState,
                            overviewCallbacks = overviewCallbacks,
                            profilesCallbacks = profilesCallbacks,
                            serversCallbacks = serversCallbacks,
                            routesCallbacks = routesCallbacks,
                            settingsActions = settingsActions,
                            diagnosticsActions = diagnosticsActions,
                            onSelectSection = onSelectSection,
                            onSelectMorePage = onSelectMorePage,
                            isMediumWidth = false,
                            isExpandedWidth = false,
                            gutter = gutter,
                            profilesScreenState = profilesScreenState,
                            routesScreenState = routesScreenState,
                            scrubbing = scrubbing || requestedByScrub == section,
                        )
                    }
                    if (!uiState.toastMessage.isNullOrEmpty()) {
                        PmToast(
                            message = uiState.toastMessage,
                            modifier = Modifier
                                .align(Alignment.BottomCenter)
                                .padding(horizontal = gutter, vertical = PmSpace.s4),
                        )
                    }
                }

                // Let forms and app/domain search use the full height above the keyboard.
                if (showBottomTabs) {
                    PmBottomNavigationBar(
                        activeSection = uiState.activeSection,
                        onSelectSection = { next ->
                            requestedByScrub = null
                            onSelectSection(next)
                        },
                        onScrubSection = { next ->
                            requestedByScrub = next
                            onSelectSection(next)
                        },
                        onScrubbingChanged = { scrubbing = it },
                    )
                }
            }
        }

        UpdateNoticeHost(
            notice = uiState.updateNotice,
            downloading = uiState.updateState.downloading,
            reducedMotion = rememberReducedMotion(),
            onInstall = settingsActions.onInstallUpdateNotice,
            modifier = Modifier
                .align(Alignment.TopCenter)
                .zIndex(2f),
        )
    }
}

@Composable
private fun ActiveSectionContent(
    uiState: ClientUiState,
    overviewCallbacks: OverviewCallbacks,
    profilesCallbacks: ProfilesScreenCallbacks,
    serversCallbacks: ServersScreenCallbacks,
    routesCallbacks: RoutesScreenCallbacks,
    settingsActions: SettingsActions,
    diagnosticsActions: DiagnosticsActions,
    onSelectSection: (AppSection) -> Unit,
    onSelectMorePage: (MorePage) -> Unit,
    isMediumWidth: Boolean,
    isExpandedWidth: Boolean,
    gutter: androidx.compose.ui.unit.Dp,
    profilesScreenState: ProfilesScreenState,
    routesScreenState: RoutesScreenState,
    scrubbing: Boolean = false,
) {
    val backToMore = { onSelectSection(AppSection.MORE) }
    PmPrimaryScene(uiState, scrubbing) { scene ->
        when (scene.activeSection) {
            AppSection.OVERVIEW -> OverviewScreen(
                uiState = scene,
                callbacks = overviewCallbacks,
                isMediumWidth = isMediumWidth,
                isExpandedWidth = isExpandedWidth,
                gutter = gutter,
            )
            AppSection.PROFILES -> ProfilesScreen(
                uiState = scene,
                callbacks = profilesCallbacks,
                isWide = isMediumWidth || isExpandedWidth,
                gutter = gutter,
                state = profilesScreenState,
                onBack = backToMore,
            )
            AppSection.SERVERS -> ServersScreen(
                uiState = scene,
                callbacks = serversCallbacks,
                gutter = gutter,
                onBack = backToMore,
            )
            AppSection.RULES -> RoutesScreen(
                uiState = scene,
                callbacks = routesCallbacks,
                gutter = gutter,
                state = routesScreenState,
            )
            AppSection.MORE -> MoreScreen(
                uiState = scene,
                settingsActions = settingsActions,
                diagnosticsActions = diagnosticsActions,
                onSelectPage = onSelectMorePage,
                onSelectSection = onSelectSection,
                isWide = isMediumWidth || isExpandedWidth,
                gutter = gutter,
            )
        }
    }
}

/**
 * Fade the currently visible pane over a few frames, swap at zero opacity, then reveal
 * the destination. A rapid reversal can cancel either leg; only one pane is composed.
 */
@Composable
internal fun PmPrimaryScene(
    uiState: ClientUiState,
    scrubbing: Boolean,
    content: @Composable (ClientUiState) -> Unit,
) {
    val destination = uiState.activeSection
    val reduced = rememberReducedMotion()
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    val resting = Offset(0f, 1f) // x displacement (dp), y opacity
    val pose = remember { Animatable(resting, Offset.VectorConverter) }
    var shown by remember { mutableStateOf(destination) }
    var settling by remember { mutableStateOf(false) }
    // This transition belongs to the destination, not to the current finger-up/down
    // state, so releasing does not truncate the last page transition.
    val useScrubBridge = remember(destination) { scrubbing || settling } && !reduced
    val frame = remember { LastPrimaryScene(uiState) }
    val pane = if (useScrubBridge && shown != destination) frame.model else uiState
    SideEffect { frame.model = pane }

    LaunchedEffect(destination, reduced, rtl) {
        if (!useScrubBridge) {
            shown = destination
            pose.snapTo(resting)
            settling = false
            return@LaunchedEffect
        }

        settling = true
        if (shown != destination) {
            val side = primarySectionRank(destination).compareTo(primarySectionRank(shown)) *
                if (rtl) -1 else 1
            if (pose.value.y > 0f) {
                val exitMs = (64f * pose.value.y).roundToInt().coerceAtLeast(1)
                pose.animateTo(Offset(-7f * side, 0f), tween(exitMs, easing = FastOutLinearInEasing))
            }
            shown = destination
            pose.snapTo(Offset(10f * side, 0f))
        }
        pose.animateTo(resting, tween(178, easing = LinearOutSlowInEasing))
        settling = false
    }

    var previousDestination by remember { mutableStateOf(destination) }
    val drillingWithinMore = remember(destination) {
        AndroidNavigation.isNestedUnderMore(previousDestination) && AndroidNavigation.isNestedUnderMore(destination)
    }
    SideEffect { previousDestination = destination }
    val normalEntrance = Modifier.pmPageEntrance(
        primarySectionRank(destination), fadeOnly = drillingWithinMore, enabled = !useScrubBridge,
    )
    val entrance = if (useScrubBridge) Modifier.graphicsLayer {
        val framePose = pose.value
        alpha = framePose.y.coerceIn(0f, 1f)
        translationX = framePose.x.dp.toPx()
    } else normalEntrance
    Box(Modifier.fillMaxSize().clipToBounds().then(entrance)) { content(pane) }
}

private class LastPrimaryScene(var model: ClientUiState)

private fun primarySectionRank(section: AppSection): Int {
    val tab = AndroidNavigation.selectedTab(section)
    return APP_NAV_TABS.indexOfFirst { it.section == tab } * 3 + when (section) {
        AppSection.PROFILES -> 1
        AppSection.SERVERS -> 2
        else -> 0
    }
}

@Composable
internal fun Modifier.pmPageEntrance(
    rank: Int,
    travel: Dp = 18.dp,
    duringScrub: Boolean = false,
    fadeOnly: Boolean = false,
    enabled: Boolean = true,
): Modifier {
    val reduced = rememberReducedMotion()
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    var previous by remember { mutableStateOf(rank) }
    val fromSide = remember(rank, rtl) { rank.compareTo(previous) * if (rtl) -1 else 1 }
    // A held finger can cross several tabs without waiting for a full transition.
    // Lifting the finger does not retime the transition already on screen.
    val quick = remember(rank) { duringScrub }
    SideEffect { previous = rank }
    val reveal = remember(rank, reduced, rtl, enabled) { Animatable(if (fromSide == 0 || reduced || !enabled) 1f else 0f) }
    LaunchedEffect(reveal) {
        if (reveal.value < 1f) {
            val duration = when {
                fadeOnly -> 165
                quick -> 125
                else -> 240
            }
            reveal.animateTo(1f, tween(duration, easing = FastOutSlowInEasing))
        }
    }
    return graphicsLayer {
        val remaining = 1f - reveal.value
        val fade = when {
            fadeOnly -> 0.24f
            quick -> 0.10f
            else -> 0.32f
        }
        alpha = 1f - fade * remaining
        translationX = if (fadeOnly) 0f else travel.toPx() * (if (quick) 0.35f else 1f) * fromSide * remaining
    }
}

/**
 * Strict 3-tab bottom navigation bar (Overview / Routing rules / More):
 * #111111 fill, 1dp #2A2A2A top border, 60x34dp #232323 rounded-12dp active indicator pill,
 * 22dp icon, 12sp Medium label, minimum 48dp touch height, OS gesture bar insets handled natively.
 * The middle tab gets extra width and two lines so "Правила маршрутизации" is never truncated.
 */
@Composable
internal fun PmBottomNavigationBar(
    activeSection: AppSection,
    onScrubbingChanged: (Boolean) -> Unit = {},
    onScrubSection: ((AppSection) -> Unit)? = null,
    onSelectSection: (AppSection) -> Unit,
) {
    val selectedIndex = APP_NAV_TABS.indexOfFirst { it.section == AndroidNavigation.selectedTab(activeSection) }
    val currentIndex by rememberUpdatedState(selectedIndex)
    val choose by rememberUpdatedState(onSelectSection)
    val chooseFromDrag by rememberUpdatedState(onScrubSection ?: onSelectSection)
    val reportScrubbing by rememberUpdatedState(onScrubbingChanged)
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    val reduced = rememberReducedMotion()
    val thumb = remember { Animatable(BottomTabTrack.center(selectedIndex)) }
    var tracking by remember { mutableStateOf(false) }
    var fingerPosition by remember { mutableFloatStateOf(BottomTabTrack.center(selectedIndex)) }
    var releaseFrom by remember { mutableStateOf<Float?>(null) }
    DisposableEffect(Unit) { onDispose { reportScrubbing(false) } }
    LaunchedEffect(selectedIndex, tracking, reduced) {
        if (tracking) return@LaunchedEffect
        // Preserve the actual last finger coordinate until the spring has that value.
        releaseFrom?.let {
            thumb.snapTo(it)
            releaseFrom = null
        }
        val destination = BottomTabTrack.center(selectedIndex)
        if (reduced) thumb.snapTo(destination) else thumb.animateTo(
            destination, spring(dampingRatio = Spring.DampingRatioNoBouncy, stiffness = Spring.StiffnessMediumLow),
        )
    }
    Column(Modifier.fillMaxWidth().background(PmColor.SurfaceS1).navigationBarsPadding()) {
        PmHairlineDivider(color = PmColor.LineDefault)
        BoxWithConstraints(
            modifier = Modifier.fillMaxWidth()
                .padding(horizontal = 6.dp, vertical = 6.dp)
                .heightIn(min = PmSize.BottomBarHeight - 12.dp)
                .selectableGroup()
                .testTag("nav_tab_track")
                .pointerInput(rtl) {
                    var last = currentIndex
                    fun track(x: Float) {
                        val fraction = BottomTabTrack.fractionAt(x, size.width, rtl)
                        fingerPosition = BottomTabTrack.thumbAt(fraction)
                        val margin = (8.dp.toPx() / size.width.coerceAtLeast(1)).coerceAtMost(0.035f)
                        val next = BottomTabTrack.scrubTabAt(fraction, last, margin)
                        if (next != last) {
                            last = next
                            chooseFromDrag(APP_NAV_TABS[next].section)
                        }
                    }
                    fun finish() {
                        if (tracking) releaseFrom = fingerPosition
                        tracking = false
                        reportScrubbing(false)
                    }
                    detectHorizontalDragGestures(
                        onDragStart = {
                            last = currentIndex
                            releaseFrom = null
                            tracking = true
                            reportScrubbing(true)
                            track(it.x)
                        },
                        onDragEnd = { finish() },
                        onDragCancel = { finish() },
                        onHorizontalDrag = { change, _ -> change.consume(); track(change.position.x) },
                    )
                },
        ) {
            val width = maxWidth
            val thumbWidth = minOf(60.dp, width * BottomTabTrack.span(0))
            Box(
                Modifier.size(thumbWidth, 34.dp)
                    .graphicsLayer {
                        val position = if (tracking) fingerPosition else releaseFrom ?: thumb.value
                        val dx = width.toPx() * position - thumbWidth.toPx() * 0.5f
                        translationX = if (rtl) -dx else dx
                    }
                    .background(PmColor.SurfaceS4, RoundedCornerShape(PmRadius.Md)),
            )
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Top) {
                APP_NAV_TABS.forEachIndexed { index, tab ->
                    val isSelected = index == selectedIndex
                    val tint by animateColorAsState(
                        if (isSelected) PmColor.AccentBase else PmColor.TextSecondary,
                        tween(if (reduced) 0 else 140), label = "bottomTabInk",
                    )
                    Column(
                        modifier = Modifier.weight(BottomTabTrack.weight(index))
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .selectable(
                                selected = isSelected, interactionSource = remember { MutableInteractionSource() },
                                indication = null, role = Role.Tab, onClick = { choose(tab.section) },
                            )
                            .testTag("nav_tab_${tab.section.name.lowercase()}"),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Box(Modifier.size(60.dp, 34.dp), contentAlignment = Alignment.Center) {
                            PmIcon(tab.iconRes, contentDescription = null, tint = tint, size = PmSize.NavIconSize)
                        }
                        Spacer(Modifier.height(3.dp))
                        Text(
                            text = stringResource(tab.labelRes), style = PmType.NavLabel.copy(color = tint),
                            textAlign = TextAlign.Center, maxLines = 2, overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
        }
    }
}

/**
 * Left Navigation Rail for medium & expanded tablets (>= 600dp).
 */
@Composable
private fun PmNavigationRail(
    activeSection: AppSection,
    onSelectSection: (AppSection) -> Unit,
) {
    val selectedTab = AndroidNavigation.selectedTab(activeSection)
    Column(
        modifier = Modifier
            .width(PmSize.NavRailWidth)
            .fillMaxHeight()
            .background(PmColor.SurfaceS1)
            .verticalScroll(rememberScrollState())
            .padding(vertical = PmSpace.s5),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        APP_NAV_TABS.forEach { tab ->
            val isSelected = tab.section == selectedTab
            val tint = if (isSelected) PmColor.AccentBase else PmColor.TextSecondary
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        role = Role.Tab,
                        onClick = { onSelectSection(tab.section) },
                    )
                    .semantics { selected = isSelected }
                    .testTag("nav_tab_${tab.section.name.lowercase()}")
                    .padding(horizontal = 2.dp, vertical = PmSpace.s2),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Box(
                    modifier = Modifier
                        .size(width = 56.dp, height = 34.dp)
                        .clip(RoundedCornerShape(PmRadius.Md))
                        .background(if (isSelected) PmColor.SurfaceS4 else PmColor.SurfaceS1),
                    contentAlignment = Alignment.Center,
                ) {
                    PmIcon(
                        resId = tab.iconRes,
                        contentDescription = null,
                        tint = tint,
                        size = PmSize.NavIconSize,
                    )
                }
                Spacer(modifier = Modifier.height(3.dp))
                Text(
                    text = stringResource(tab.labelRes),
                    style = PmType.NavLabel.copy(color = tint),
                    textAlign = TextAlign.Center,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}
