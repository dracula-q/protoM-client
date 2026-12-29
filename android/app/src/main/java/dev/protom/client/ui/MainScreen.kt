package dev.protom.client.ui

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
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .statusBarsPadding()
                    .displayCutoutPadding(),
            ) {
                Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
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
                    )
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
                if (uiState.fullscreenMonitorTab == null && !imeVisible) {
                    PmBottomNavigationBar(
                        activeSection = uiState.activeSection,
                        onSelectSection = onSelectSection,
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
) {
    val backToMore = { onSelectSection(AppSection.MORE) }
    when (uiState.activeSection) {
        AppSection.OVERVIEW -> OverviewScreen(
            uiState = uiState,
            callbacks = overviewCallbacks,
            isMediumWidth = isMediumWidth,
            isExpandedWidth = isExpandedWidth,
            gutter = gutter,
        )
        AppSection.PROFILES -> ProfilesScreen(
            uiState = uiState,
            callbacks = profilesCallbacks,
            isWide = isMediumWidth || isExpandedWidth,
            gutter = gutter,
            state = profilesScreenState,
            onBack = backToMore,
        )
        AppSection.SERVERS -> ServersScreen(
            uiState = uiState,
            callbacks = serversCallbacks,
            gutter = gutter,
            onBack = backToMore,
        )
        AppSection.RULES -> RoutesScreen(
            uiState = uiState,
            callbacks = routesCallbacks,
            gutter = gutter,
            state = routesScreenState,
        )
        AppSection.MORE -> MoreScreen(
            uiState = uiState,
            settingsActions = settingsActions,
            diagnosticsActions = diagnosticsActions,
            onSelectPage = onSelectMorePage,
            onSelectSection = onSelectSection,
            isWide = isMediumWidth || isExpandedWidth,
            gutter = gutter,
        )
    }
}

/**
 * Strict 3-tab bottom navigation bar (Overview / Routing rules / More):
 * #111111 fill, 1dp #2A2A2A top border, 60x34dp #232323 rounded-12dp active indicator pill,
 * 22dp icon, 12sp Medium label, minimum 48dp touch height, OS gesture bar insets handled natively.
 * The middle tab gets extra width and two lines so "Правила маршрутизации" is never truncated.
 */
@Composable
private fun PmBottomNavigationBar(
    activeSection: AppSection,
    onSelectSection: (AppSection) -> Unit,
) {
    val selectedTab = AndroidNavigation.selectedTab(activeSection)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(PmColor.SurfaceS1)
            .navigationBarsPadding(),
    ) {
        PmHairlineDivider(color = PmColor.LineDefault)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = PmSize.BottomBarHeight)
                .padding(horizontal = 6.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            APP_NAV_TABS.forEach { tab ->
                val isSelected = tab.section == selectedTab
                val tint = if (isSelected) PmColor.AccentBase else PmColor.TextSecondary
                Column(
                    modifier = Modifier
                        .weight(if (tab.section == AppSection.RULES) 1.5f else 1f)
                        .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            role = Role.Tab,
                            onClick = { onSelectSection(tab.section) },
                        )
                        .semantics { selected = isSelected }
                        .testTag("nav_tab_${tab.section.name.lowercase()}"),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                ) {
                    Box(
                        modifier = Modifier
                            .size(width = 60.dp, height = 34.dp)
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
