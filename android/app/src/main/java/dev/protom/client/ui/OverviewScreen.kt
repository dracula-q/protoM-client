package dev.protom.client.ui

import android.os.Build
import android.view.HapticFeedbackConstants
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.BannerAction
import dev.protom.client.state.BannerTone
import dev.protom.client.state.ChartPeriod
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ConnectionRecordUi
import dev.protom.client.state.Formatters
import dev.protom.client.state.LogEntryUi
import dev.protom.client.state.OverviewMonitorTab
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.ServerHealth
import dev.protom.client.state.SessionState
import java.util.Locale

data class OverviewCallbacks(
    val onConnectClick: () -> Unit,
    val onSelectProfile: (String) -> Unit,
    val onConfirmProfileSwitch: () -> Unit,
    val onCancelProfileSwitch: () -> Unit,
    val onEditProfile: (String) -> Unit,
    val onOpenSettings: () -> Unit,
    val onOpenDiagnostics: () -> Unit,
    val onOpenUpdates: () -> Unit,
    val onRetryStorage: () -> Unit,
    val onDisengageKillSwitch: () -> Unit,
    val onSelectMonitorTab: (OverviewMonitorTab) -> Unit,
    val onSwapMonitorTabs: (Int, Int) -> Unit,
    val onSetFullscreenTab: (OverviewMonitorTab?) -> Unit,
    val onToggleChartsPaused: () -> Unit,
    val onSetChartPeriod: (ChartPeriod) -> Unit,
    val onSetChartShowStreams: (Boolean) -> Unit,
    val onSetChartServerFilter: (String) -> Unit,
    val onToggleConnectionsPaused: () -> Unit,
    val onClearClosedConnections: () -> Unit,
    val onCreateRuleDraft: (ConnectionRecordUi) -> Unit,
    val onCopyText: (String) -> Unit,
    val onToggleLogsPaused: () -> Unit,
    val onSetLogLevel: (String) -> Unit,
    val onSetLogQuery: (String) -> Unit,
    val onClearLogs: () -> Unit,
    val onCopyLogs: () -> Unit,
    val onExportBundle: () -> Unit,
    val onUpdateShorohPosition: (x: Float, y: Float, hasCustomPos: Boolean) -> Unit = { _, _, _ -> },
)

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun OverviewScreen(
    uiState: ClientUiState,
    callbacks: OverviewCallbacks,
    isMediumWidth: Boolean,
    isExpandedWidth: Boolean,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
) {
    val view = LocalView.current
    val density = LocalDensity.current
    val killSwitchActive = uiState.killSwitchActive || uiState.snapshot.killSwitchActive
    var showProfileDetails by remember { mutableStateOf(false) }
    var serverSelectMenuOpen by remember { mutableStateOf(false) }
    var workspaceOriginY by remember { mutableFloatStateOf(0f) }
    var workspaceOriginX by remember { mutableFloatStateOf(0f) }
    var statsAnchorRect by remember { mutableStateOf<Rect?>(null) }
    var monitorAnchorRect by remember { mutableStateOf<Rect?>(null) }
    val imeBottomPx = WindowInsets.ime.getBottom(density).toFloat()

    LaunchedEffect(uiState.snapshot.state) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            when (uiState.snapshot.state) {
                SessionState.RUNNING -> view.performHapticFeedback(HapticFeedbackConstants.CONFIRM)
                SessionState.FAILED -> view.performHapticFeedback(HapticFeedbackConstants.REJECT)
                else -> Unit
            }
        }
    }

    // Fullscreen overlay for Charts / Connections / Logs with clean Back action.
    val fsTab = uiState.fullscreenMonitorTab
    if (fsTab != null) {
        FullscreenMonitorOverlay(
            tab = fsTab,
            uiState = uiState,
            callbacks = callbacks,
            gutter = gutter,
            modifier = modifier.fillMaxSize(),
        )
        return
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase)
            .onGloballyPositioned { coords ->
                val pos = coords.positionInRoot()
                workspaceOriginX = pos.x
                workspaceOriginY = pos.y
            },
    ) {
        Column(modifier = Modifier.fillMaxSize()) {
        // Top header bar matching android-home.png: "protoM" + Settings gear icon.
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(PmSize.TopBarHeight)
                .padding(start = gutter, end = (gutter - 8.dp).coerceAtLeast(8.dp)),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.app_name),
                style = PmType.Wordmark,
                maxLines = 1,
                modifier = Modifier.semantics { heading() },
            )
            Spacer(modifier = Modifier.weight(1f))
            val release = uiState.updateState.release
            if (uiState.showUpdatePill && release != null) {
                PmUpdateChip(
                    version = release.version,
                    onClick = callbacks.onOpenUpdates,
                )
                Spacer(modifier = Modifier.width(PmSpace.s2))
            }
            PmIconButton(
                iconRes = R.drawable.ic_pm_settings,
                contentDescription = stringResource(R.string.top_settings),
                onClick = callbacks.onOpenSettings,
                iconSize = 24.dp,
            )
        }

        // Contextual banners (Kill Switch / Memory-only).
        if (killSwitchActive) {
            PmBannerRow(
                message = stringResource(R.string.banner_kill_switch_active),
                tone = BannerTone.DANGER,
                actionLabel = stringResource(R.string.action_disengage),
                onAction = callbacks.onDisengageKillSwitch,
            )
        }
        val banner = uiState.banner
        if (banner != null &&
            banner.actionType != BannerAction.DISENGAGE_KILL_SWITCH &&
            banner.actionType != BannerAction.OPEN_UPDATES
        ) {
            val isStorage = banner.actionType == BannerAction.RETRY_STORAGE
            PmBannerRow(
                message = if (isStorage) stringResource(R.string.banner_storage_unavailable) else banner.message,
                tone = banner.tone,
                actionLabel = if (isStorage) stringResource(R.string.action_retry) else banner.actionLabel,
                onAction = { if (isStorage) callbacks.onRetryStorage() },
            )
        }

        // Explicit reconnect prompt when user picks a different profile while VPN is running.
        val pendingId = uiState.pendingSwitchProfileId
        if (pendingId != null) {
            val pendingName = uiState.profiles.firstOrNull { it.id == pendingId }?.name ?: ""
            SwitchProfilePromptCard(
                targetName = pendingName,
                onConfirm = callbacks.onConfirmProfileSwitch,
                onCancel = callbacks.onCancelProfileSwitch,
                gutter = gutter,
            )
        }

        // Profile detail card opened via long-press on profile name (zero keys/secrets!).
        val activeProf = uiState.activeProfile
        if (showProfileDetails && activeProf != null) {
            ProfileQuickDetailCard(
                profile = activeProf,
                isRunning = uiState.isSessionActive && uiState.snapshot.profileId == activeProf.id,
                onEdit = {
                    showProfileDetails = false
                    callbacks.onEditProfile(activeProf.id)
                },
                onClose = { showProfileDetails = false },
                gutter = gutter,
            )
        }

        if (isMediumWidth || isExpandedWidth) {
            // Tablet / wide-screen two-column layout: Hero+Stats left, Monitoring right.
            Row(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(horizontal = gutter, vertical = PmSpace.s3),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s5),
            ) {
                Column(
                    modifier = Modifier
                        .weight(0.45f)
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s5),
                ) {
                    OverviewHeroHeader(
                        uiState = uiState,
                        killSwitchActive = killSwitchActive,
                        onConnectClick = callbacks.onConnectClick,
                        onSelectProfile = callbacks.onSelectProfile,
                        onLongPressProfile = { if (uiState.activeProfile != null) showProfileDetails = true },
                        onOpenDiagnostics = callbacks.onOpenDiagnostics,
                        onProfileMenuOpenChanged = { serverSelectMenuOpen = it },
                    )
                    SessionStatsCard(
                        uiState = uiState,
                        modifier = Modifier.onGloballyPositioned { coords ->
                            val p = coords.positionInRoot()
                            val s = coords.size
                            statsAnchorRect = Rect(
                                left = p.x - workspaceOriginX,
                                top = p.y - workspaceOriginY,
                                right = p.x - workspaceOriginX + s.width,
                                bottom = p.y - workspaceOriginY + s.height,
                            )
                        },
                    )
                }

                Column(
                    modifier = Modifier
                        .weight(0.55f)
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
                ) {
                    if (isExpandedWidth && uiState.settings.wideSplitPanels) {
                        // Expanded dockable split panels: Charts + tabbed Connections/Logs side-by-side/stacked.
                        ChartsPanelCard(
                            uiState = uiState,
                            callbacks = callbacks,
                            isFullscreen = false,
                        )
                        val rightTabs = listOf(OverviewMonitorTab.CONNECTIONS, OverviewMonitorTab.LOGS)
                        val activeRight = if (uiState.activeOverviewTab == OverviewMonitorTab.LOGS) 1 else 0
                        PmUnderlineTabs(
                            tabs = rightTabs.map { monitorTabLabel(it) },
                            selectedIndex = activeRight,
                            onSelect = { idx -> callbacks.onSelectMonitorTab(rightTabs[idx]) },
                        )
                        if (activeRight == 0) {
                            ConnectionsPanelCard(uiState = uiState, callbacks = callbacks, isFullscreen = false)
                        } else {
                            LogsPanelCard(uiState = uiState, callbacks = callbacks, isFullscreen = false)
                        }
                    } else {
                        OverviewMonitorTabbedArea(uiState = uiState, callbacks = callbacks)
                    }
                }
            }
        } else {
            // Phone single-column scrollable Overview matching android-home/connections/logs.png.
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = gutter)
                    .padding(top = PmSpace.s2, bottom = PmSpace.s6),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s5),
            ) {
                OverviewHeroHeader(
                    uiState = uiState,
                    killSwitchActive = killSwitchActive,
                    onConnectClick = callbacks.onConnectClick,
                    onSelectProfile = callbacks.onSelectProfile,
                    onLongPressProfile = { if (uiState.activeProfile != null) showProfileDetails = true },
                    onOpenDiagnostics = callbacks.onOpenDiagnostics,
                    onProfileMenuOpenChanged = { serverSelectMenuOpen = it },
                )

                SessionStatsCard(
                    uiState = uiState,
                    modifier = Modifier.onGloballyPositioned { coords ->
                        val p = coords.positionInRoot()
                        val s = coords.size
                        statsAnchorRect = Rect(
                            left = p.x - workspaceOriginX,
                            top = p.y - workspaceOriginY,
                            right = p.x - workspaceOriginX + s.width,
                            bottom = p.y - workspaceOriginY + s.height,
                        )
                    },
                )

                Box(
                    modifier = Modifier.onGloballyPositioned { coords ->
                        val p = coords.positionInRoot()
                        val s = coords.size
                        monitorAnchorRect = Rect(
                            left = p.x - workspaceOriginX,
                            top = p.y - workspaceOriginY,
                            right = p.x - workspaceOriginX + s.width,
                            bottom = p.y - workspaceOriginY + s.height,
                        )
                    },
                ) {
                    OverviewMonitorTabbedArea(uiState = uiState, callbacks = callbacks)
                }
            }
        }
        }

        // A5: New rigged 2D skeletal Mascot rendered on a transparent-passthrough overlay layer
        // above Overview's workspace with continuous gaze, cloth physics, IK perches, and IME safety.
        val mascotCfg = uiState.settings.shoroh
        if (mascotCfg.enabled) {
            val runningProfile = if (uiState.isSessionActive && uiState.snapshot.profileId.isNotEmpty()) {
                uiState.profiles.firstOrNull { it.id == uiState.snapshot.profileId }
            } else {
                null
            }
            val displayedProfile = runningProfile ?: uiState.activeProfile
            val latestSample = uiState.trafficHistory.lastOrNull()
            val anchors = listOfNotNull(statsAnchorRect, monitorAnchorRect)
            MascotWorkspaceOverlay(
                state = uiState.snapshot.state,
                killSwitchActive = killSwitchActive,
                hasProfile = displayedProfile != null,
                enabled = mascotCfg.enabled,
                userReducedMotion = mascotCfg.reducedMotion,
                interactive = mascotCfg.interactive,
                roamOutsideHeader = mascotCfg.roamOutsideHeader,
                autonomousFreq = mascotCfg.autonomousFreq,
                savedPosX = mascotCfg.posX,
                savedPosY = mascotCfg.posY,
                hasCustomPos = mascotCfg.hasCustomPos,
                resetSignal = uiState.shorohResetSignal,
                onPositionChanged = callbacks.onUpdateShorohPosition,
                size = 128.dp,
                topHeaderOffset = PmSize.TopBarHeight + PmSpace.s2,
                endGutter = gutter,
                serverSelectActive = serverSelectMenuOpen,
                trafficRxBps = latestSample?.rxBps?.toLong() ?: 0L,
                trafficTxBps = latestSample?.txBps?.toLong() ?: 0L,
                panelAnchorsPx = anchors,
                profileSelectedSignal = uiState.profileSelectedSignal,
                networkEvent = uiState.mascotNetworkEvent,
                networkEventSeq = uiState.mascotNetworkEventSeq,
                imeBottomPx = imeBottomPx,
                privacyMode = uiState.snapshot.inMemoryOnly || killSwitchActive,
                serverSearchActive = serverSelectMenuOpen || uiState.diagnosticsState.probingIndices.isNotEmpty(),
                screenKnockSignal = uiState.mascotScreenKnockSignal,
                screenWipeSignal = uiState.mascotScreenWipeSignal,
                showHomePouf = true,
            )
        }
    }
}

@OptIn(ExperimentalFoundationApi::class, ExperimentalLayoutApi::class)
@Composable
private fun OverviewHeroHeader(
    uiState: ClientUiState,
    killSwitchActive: Boolean,
    onConnectClick: () -> Unit,
    onSelectProfile: (String) -> Unit,
    onLongPressProfile: () -> Unit,
    onOpenDiagnostics: () -> Unit,
    onProfileMenuOpenChanged: (Boolean) -> Unit = {},
) {
    val snap = uiState.snapshot
    val runningProfile = if (uiState.isSessionActive && snap.profileId.isNotEmpty()) {
        uiState.profiles.firstOrNull { it.id == snap.profileId }
    } else {
        null
    }
    // Never show a new profile name over an active running session (D1 invariant).
    val displayedProfile = runningProfile ?: uiState.activeProfile
    var profileMenuExpanded by remember { mutableStateOf(false) }
    val reducedMotion = rememberReducedMotion()
    val profileChevronDeg by animateFloatAsState(
        targetValue = if (profileMenuExpanded) 180f else 0f,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs, easing = FastOutSlowInEasing),
        label = "heroProfileChevron",
    )
    LaunchedEffect(profileMenuExpanded) {
        onProfileMenuOpenChanged(profileMenuExpanded)
    }

    val statusDot = when {
        killSwitchActive || snap.state == SessionState.FAILED -> DotKind.DANGER
        snap.state == SessionState.RUNNING -> DotKind.OK
        snap.state == SessionState.STARTING || snap.state == SessionState.STOPPING -> DotKind.DIM_CREAM
        else -> DotKind.UNKNOWN
    }
    val statusText = when {
        killSwitchActive && snap.state != SessionState.STARTING && snap.state != SessionState.STOPPING ->
            stringResource(R.string.state_kill_switch)
        displayedProfile == null -> stringResource(R.string.state_no_profile)
        snap.state == SessionState.RUNNING -> stringResource(R.string.state_connected)
        snap.state == SessionState.STARTING -> stringResource(R.string.state_connecting)
        snap.state == SessionState.STOPPING -> stringResource(R.string.state_disconnecting)
        snap.state == SessionState.FAILED -> stringResource(R.string.state_failed)
        else -> stringResource(R.string.state_idle)
    }
    val statusColor = when {
        killSwitchActive || snap.state == SessionState.FAILED -> PmColor.LevelError
        snap.state == SessionState.RUNNING -> PmColor.AccentBase
        else -> PmColor.TextSecondary
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        // Status + Profile name on left, topographic contour backdrop fixed behind right edge.
        // U5: Smoothly scale mascot reserve based on available width & font scale instead of abrupt hide/clip.
        val fontScale = LocalDensity.current.fontScale
        BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
            val mascotReserve = if (uiState.settings.shoroh.enabled) {
                val base = (maxWidth * 0.30f).coerceIn(72.dp, 136.dp)
                if (fontScale > 1.35f) (base * 0.82f).coerceAtLeast(64.dp) else base
            } else {
                0.dp
            }
            if (uiState.settings.shoroh.enabled) {
                MascotTopographyBackdrop(
                    size = mascotReserve,
                    modifier = Modifier.align(Alignment.TopEnd),
                )
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(end = mascotReserve)
                    .padding(top = PmSpace.s3, bottom = PmSpace.s3),
            ) {
                // Status + uptime row.
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
                ) {
                    PmStatusDot(kind = statusDot, size = 8.dp)
                    Text(
                        text = statusText,
                        style = PmType.State.copy(color = statusColor),
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (snap.state == SessionState.RUNNING) {
                        Text(
                            text = Formatters.formatUptime(snap.uptimeSec),
                            style = PmType.MonoState,
                            maxLines = 1,
                        )
                    }
                }

                Spacer(modifier = Modifier.height(PmSpace.s4))

                // Profile name + chevron selector (click = list, long-press = quick detail card).
                Box {
                    Row(
                        modifier = Modifier
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .combinedClickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                role = Role.Button,
                                onClick = {
                                    if (uiState.profiles.isNotEmpty()) {
                                        profileMenuExpanded = true
                                    } else {
                                        onConnectClick()
                                    }
                                },
                                onLongClick = onLongPressProfile,
                            ),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = displayedProfile?.name ?: stringResource(R.string.hero_no_profile),
                            style = PmType.ProfileName.copy(
                                color = if (displayedProfile != null) PmColor.TextPrimary else PmColor.TextDisabled,
                            ),
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        Spacer(modifier = Modifier.width(PmSpace.s3))
                        PmIcon(
                            resId = R.drawable.ic_pm_down,
                            contentDescription = stringResource(R.string.a11y_select_profile),
                            tint = PmColor.AccentBase,
                            size = 22.dp,
                            modifier = Modifier.rotate(profileChevronDeg),
                        )
                    }

                    DropdownMenu(
                        expanded = profileMenuExpanded,
                        onDismissRequest = { profileMenuExpanded = false },
                        containerColor = PmColor.SurfacePopover,
                        shape = RoundedCornerShape(PmRadius.Md),
                    ) {
                        uiState.profiles.forEach { p ->
                            val isRunningThis = uiState.isSessionActive && snap.profileId == p.id
                            val isSelected = p.id == uiState.activeProfileId
                            DropdownMenuItem(
                                text = {
                                    Column {
                                        Row(verticalAlignment = Alignment.CenterVertically) {
                                            Text(
                                                text = p.name,
                                                style = PmType.Body.copy(
                                                    color = if (isRunningThis || isSelected) PmColor.AccentBase else PmColor.TextPrimary,
                                                ),
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                            if (isRunningThis) {
                                                Spacer(modifier = Modifier.width(PmSpace.s2))
                                                PmMonoBadge(
                                                    text = stringResource(R.string.badge_running),
                                                    color = PmColor.LevelInfo,
                                                )
                                            }
                                        }
                                        Text(
                                            text = "${serversLabel(p.serverCount)} · ${p.balanceMode}",
                                            style = PmType.CaptionSmall,
                                            maxLines = 1,
                                        )
                                    }
                                },
                                onClick = {
                                    profileMenuExpanded = false
                                    onSelectProfile(p.id)
                                },
                            )
                        }
                    }
                }
            }
        }

        // Session error card (never replaced by mascot).
        if (snap.state == SessionState.FAILED && snap.lastError.isNotEmpty()) {
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmPanelCard(
                backgroundColor = PmColor.StatusDangerHover,
                borderColor = PmColor.StatusDangerLine,
                padding = PmSpace.s4,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmIcon(
                        resId = R.drawable.ic_pm_warning,
                        contentDescription = null,
                        tint = PmColor.LevelError,
                        size = 18.dp,
                    )
                    Spacer(modifier = Modifier.width(PmSpace.s3))
                    Text(
                        text = localizedErrorReason(snap.lastErrorCode, snap.lastError),
                        style = PmType.BodySmall.copy(color = PmColor.TextPrimary),
                        modifier = Modifier.weight(1f),
                    )
                }
                Spacer(modifier = Modifier.height(PmSpace.s3))
                Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
                    PmGhostButton(
                        label = stringResource(R.string.action_retry),
                        tint = PmColor.AccentBase,
                        onClick = onConnectClick,
                    )
                    PmGhostButton(
                        label = stringResource(R.string.top_diagnostics),
                        onClick = onOpenDiagnostics,
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s4))

        // Primary 48dp Connect/Disconnect button + Android VPN badge matching android-home.png.
        // U5: FlowRow wraps cleanly on narrow screens or 200% font scale without clipping.
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s5),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
        ) {
            PmConnectKey(
                state = snap.state,
                hasProfile = displayedProfile != null,
                onClick = onConnectClick,
            )
            Box(
                modifier = Modifier.defaultMinSize(minHeight = PmSize.ConnectKeyHeight),
                contentAlignment = Alignment.CenterStart,
            ) {
                PmAndroidVpnBadge(
                    active = snap.state == SessionState.RUNNING,
                    killSwitchActive = killSwitchActive,
                )
            }
        }
    }
}

@Composable
private fun SwitchProfilePromptCard(
    targetName: String,
    onConfirm: () -> Unit,
    onCancel: () -> Unit,
    gutter: Dp,
) {
    PmPanelCard(
        modifier = Modifier.padding(horizontal = gutter, vertical = PmSpace.s3),
        backgroundColor = PmColor.SurfaceS2,
        borderColor = PmColor.AccentEdge,
    ) {
        Text(
            text = stringResource(R.string.profile_switch_prompt, targetName),
            style = PmType.Body,
        )
        Spacer(modifier = Modifier.height(PmSpace.s4))
        Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
            PmPrimaryButton(
                label = stringResource(R.string.notif_action_reconnect),
                onClick = onConfirm,
            )
            PmSecondaryButton(
                label = stringResource(R.string.action_cancel),
                onClick = onCancel,
            )
        }
    }
}

@Composable
private fun ProfileQuickDetailCard(
    profile: ProfileMetaUi,
    isRunning: Boolean,
    onEdit: () -> Unit,
    onClose: () -> Unit,
    gutter: Dp,
) {
    PmPanelCard(
        modifier = Modifier.padding(horizontal = gutter, vertical = PmSpace.s3),
        backgroundColor = PmColor.SurfaceS2,
        borderColor = PmColor.LineStrong,
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = profile.name,
                style = PmType.Section,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            if (isRunning) {
                PmMonoBadge(text = stringResource(R.string.badge_running), color = PmColor.LevelInfo)
            }
            PmIconButton(
                iconRes = R.drawable.ic_pm_close,
                contentDescription = stringResource(R.string.action_close),
                onClick = onClose,
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s3))
        Text(
            text = "${stringResource(R.string.profile_distribution)}: ${balanceModeLabel(profile.balanceMode)}",
            style = PmType.Caption,
        )
        Text(
            text = "${stringResource(R.string.profile_failover)}: ${
                if (profile.failover) stringResource(R.string.state_enabled) else stringResource(R.string.state_disabled)
            }",
            style = PmType.Caption,
        )
        if (profile.serverNames.isNotEmpty()) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = "${stringResource(R.string.profile_servers_heading)}: ${profile.serverNames.joinToString(" → ")}",
                style = PmType.BodySmall,
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s4))
        PmSecondaryButton(
            label = stringResource(R.string.profile_open_editor),
            iconRes = R.drawable.ic_pm_edit,
            onClick = onEdit,
            fillWidth = true,
        )
    }
}

@Composable
private fun SessionStatsCard(
    uiState: ClientUiState,
    modifier: Modifier = Modifier,
) {
    val snap = uiState.snapshot
    var expanded by remember { mutableStateOf(false) }

    PmPanelCard(
        modifier = modifier.clickable(
            interactionSource = remember { MutableInteractionSource() },
            indication = null,
            onClick = { expanded = !expanded },
        ),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.stats_for_session),
                style = PmType.SectionSmall,
                modifier = Modifier.weight(1f),
            )
            PmIcon(
                resId = if (expanded) R.drawable.ic_pm_down else R.drawable.ic_pm_right,
                contentDescription = null,
                tint = PmColor.TextSecondary,
                size = 16.dp,
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s4))
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s4),
        ) {
            StatColumn(
                label = stringResource(R.string.stats_received),
                value = localizedBytesInline(snap.counters.payloadRxBytes),
                modifier = Modifier.weight(1f),
            )
            StatColumn(
                label = stringResource(R.string.stats_sent),
                value = localizedBytesInline(snap.counters.payloadTxBytes),
                modifier = Modifier.weight(1f),
            )
            StatColumn(
                label = stringResource(R.string.stats_streams),
                value = snap.counters.activeStreams.toString(),
                modifier = Modifier.weight(0.6f),
            )
        }

        if (expanded) {
            Spacer(modifier = Modifier.height(PmSpace.s4))
            PmHairlineDivider()
            Spacer(modifier = Modifier.height(PmSpace.s3))
            Text(
                text = "${stringResource(R.string.stats_transport)}: ↓ ${localizedBytesInline(snap.counters.totalWireRxBytes)} · ↑ ${localizedBytesInline(snap.counters.totalWireTxBytes)}",
                style = PmType.MonoSmall,
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = "MTU ${snap.mtu} · DNS ${snap.dnsAddr} · ${
                    stringResource(if (snap.ipv6Policy == "tunnel") R.string.tel_ipv6_tunnelled else R.string.tel_ipv6_blocked)
                }",
                style = PmType.MonoSmall,
            )
            if (snap.servers.isNotEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s3))
                snap.servers.forEach { srv ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(vertical = 3.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        PmStatusDot(
                            kind = when {
                                srv.cooling -> DotKind.WARNING
                                srv.state == ServerHealth.OK -> DotKind.OK
                                srv.state == ServerHealth.FAILED -> DotKind.DANGER
                                else -> DotKind.UNKNOWN
                            },
                            size = 6.dp,
                        )
                        Spacer(modifier = Modifier.width(PmSpace.s3))
                        Text(
                            text = srv.name,
                            style = PmType.BodySmall,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        Text(
                            text = "${Formatters.formatLatency(srv.latencyMs.takeIf { it > 0L })} · pool ${srv.poolConns}",
                            style = PmType.MonoSmall,
                            maxLines = 1,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun StatColumn(
    label: String,
    value: String,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier) {
        Text(
            text = label,
            style = PmType.Caption,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Spacer(modifier = Modifier.height(PmSpace.s2))
        Text(
            text = value,
            style = PmType.StatValue,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun OverviewMonitorTabbedArea(
    uiState: ClientUiState,
    callbacks: OverviewCallbacks,
) {
    val ordered = uiState.overviewTabOrder
    val selectedIdx = ordered.indexOf(uiState.activeOverviewTab).coerceAtLeast(0)
    var tabMenuExpanded by remember { mutableStateOf(false) }

    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmUnderlineTabs(
                tabs = ordered.map { monitorTabLabel(it) },
                selectedIndex = selectedIdx,
                onSelect = { idx -> callbacks.onSelectMonitorTab(ordered[idx]) },
                modifier = Modifier.weight(1f),
            )
            Box {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_more,
                    contentDescription = stringResource(R.string.action_more),
                    onClick = { tabMenuExpanded = true },
                    iconSize = 18.dp,
                )
                DropdownMenu(
                    expanded = tabMenuExpanded,
                    onDismissRequest = { tabMenuExpanded = false },
                    containerColor = PmColor.SurfacePopover,
                    shape = RoundedCornerShape(PmRadius.Md),
                ) {
                    if (selectedIdx > 0) {
                        DropdownMenuItem(
                            text = { Text(stringResource(R.string.action_move_left), style = PmType.BodySmall) },
                            onClick = {
                                tabMenuExpanded = false
                                callbacks.onSwapMonitorTabs(selectedIdx, selectedIdx - 1)
                            },
                        )
                    }
                    if (selectedIdx < ordered.lastIndex) {
                        DropdownMenuItem(
                            text = { Text(stringResource(R.string.action_move_right), style = PmType.BodySmall) },
                            onClick = {
                                tabMenuExpanded = false
                                callbacks.onSwapMonitorTabs(selectedIdx, selectedIdx + 1)
                            },
                        )
                    }
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.action_fullscreen), style = PmType.BodySmall) },
                        onClick = {
                            tabMenuExpanded = false
                            callbacks.onSetFullscreenTab(uiState.activeOverviewTab)
                        },
                    )
                }
            }
        }
        Spacer(modifier = Modifier.height(PmSpace.s5))

        when (uiState.activeOverviewTab) {
            OverviewMonitorTab.CHARTS -> ChartsPanelCard(
                uiState = uiState,
                callbacks = callbacks,
                isFullscreen = false,
            )
            OverviewMonitorTab.CONNECTIONS -> ConnectionsPanelCard(
                uiState = uiState,
                callbacks = callbacks,
                isFullscreen = false,
            )
            OverviewMonitorTab.LOGS -> LogsPanelCard(
                uiState = uiState,
                callbacks = callbacks,
                isFullscreen = false,
            )
        }
    }
}

@Composable
private fun monitorTabLabel(tab: OverviewMonitorTab): String = when (tab) {
    OverviewMonitorTab.CHARTS -> stringResource(R.string.overview_tab_charts)
    OverviewMonitorTab.CONNECTIONS -> stringResource(R.string.overview_tab_connections)
    OverviewMonitorTab.LOGS -> stringResource(R.string.overview_tab_logs)
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ChartsPanelCard(
    uiState: ClientUiState,
    callbacks: OverviewCallbacks,
    isFullscreen: Boolean,
) {
    val allSamples = uiState.trafficHistory
    val sliced = remember(allSamples, uiState.chartPeriod) {
        val takeN = uiState.chartPeriod.seconds
        if (allSamples.size <= takeN) allSamples else allSamples.takeLast(takeN)
    }
    var inspectedIdx by remember { mutableStateOf<Int?>(null) }
    val activeSample = inspectedIdx?.let { sliced.getOrNull(it) } ?: sliced.lastOrNull()
    val serverNames = remember(uiState.snapshot.servers, uiState.activeProfile) {
        (uiState.snapshot.servers.map { it.name } + (uiState.activeProfile?.serverNames ?: emptyList()))
            .filter { it.isNotBlank() }
            .distinct()
    }
    val periodOptions = ChartPeriod.entries
    val periodLabels = periodOptions.map { periodLabel(it) }

    val rxBps = if (uiState.chartServerFilter.isNotEmpty()) {
        activeSample?.perServerRxBps?.get(uiState.chartServerFilter) ?: 0.0
    } else {
        activeSample?.rxBps ?: 0.0
    }
    val txBps = if (uiState.chartServerFilter.isNotEmpty()) {
        activeSample?.perServerTxBps?.get(uiState.chartServerFilter) ?: 0.0
    } else {
        activeSample?.txBps ?: 0.0
    }

    PmPanelCard {
        // Header: "Трафик" + period dropdown + pause + expand.
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(
                    if (uiState.chartShowStreams) R.string.chart_streams_title else R.string.chart_traffic_title
                ),
                style = PmType.Section,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            PmCompactDropdown(
                selectedText = periodLabel(uiState.chartPeriod),
                options = periodLabels,
                onSelect = { idx -> callbacks.onSetChartPeriod(periodOptions[idx]) },
            )
            if (!isFullscreen) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_expand,
                    contentDescription = stringResource(R.string.action_fullscreen),
                    onClick = { callbacks.onSetFullscreenTab(OverviewMonitorTab.CHARTS) },
                    iconSize = 18.dp,
                )
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s3))

        // Legend row matching android-home.png: ↓ RX (#EAE3D2) + ↑ TX (#E89B72).
        if (uiState.chartShowStreams) {
            Text(
                text = "${stringResource(R.string.stats_streams)}: ${activeSample?.activeStreams ?: uiState.snapshot.counters.activeStreams}",
                style = PmType.Label.copy(color = PmColor.RxSeries),
            )
        } else {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s6),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmIcon(resId = R.drawable.ic_pm_rx, contentDescription = null, tint = PmColor.RxSeries, size = 16.dp)
                    Spacer(modifier = Modifier.width(6.dp))
                    Text(
                        text = localizedMbps(rxBps),
                        style = PmType.Label.copy(color = PmColor.RxSeries),
                        maxLines = 1,
                    )
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmIcon(resId = R.drawable.ic_pm_tx, contentDescription = null, tint = PmColor.TxSeries, size = 16.dp)
                    Spacer(modifier = Modifier.width(6.dp))
                    Text(
                        text = localizedMbps(txBps),
                        style = PmType.Label.copy(color = PmColor.TxSeries),
                        maxLines = 1,
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s4))

        PmTrafficChart(
            samples = sliced,
            periodSec = uiState.chartPeriod.seconds,
            showStreams = uiState.chartShowStreams,
            serverFilter = uiState.chartServerFilter,
            a11yLabel = stringResource(
                R.string.spark_a11y,
                localizedRate(rxBps),
                localizedRate(txBps),
            ),
            chartHeight = if (isFullscreen) 280.dp else 156.dp,
            onInspectIndex = { inspectedIdx = it },
        )

        Spacer(modifier = Modifier.height(PmSpace.s3))

        // Compact secondary controls: Traffic/Streams toggle, server filter, pause.
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            PmGhostButton(
                label = stringResource(if (uiState.chartShowStreams) R.string.chart_mode_traffic else R.string.chart_mode_streams),
                onClick = { callbacks.onSetChartShowStreams(!uiState.chartShowStreams) },
            )
            if (serverNames.isNotEmpty()) {
                val filterOptions = listOf(stringResource(R.string.chart_all_servers)) + serverNames
                val currentFilter = uiState.chartServerFilter.ifEmpty { stringResource(R.string.chart_all_servers) }
                PmCompactDropdown(
                    selectedText = currentFilter,
                    options = filterOptions,
                    onSelect = { idx ->
                        callbacks.onSetChartServerFilter(if (idx == 0) "" else serverNames[idx - 1])
                    },
                )
            }
            PmGhostButton(
                label = stringResource(if (uiState.chartsPaused) R.string.action_resume else R.string.action_pause),
                active = uiState.chartsPaused,
                onClick = callbacks.onToggleChartsPaused,
            )
        }
    }
}

@Composable
private fun ConnectionsPanelCard(
    uiState: ClientUiState,
    callbacks: OverviewCallbacks,
    isFullscreen: Boolean,
) {
    var showSearch by remember { mutableStateOf(false) }
    var searchQuery by remember { mutableStateOf("") }
    var filterMode by remember { mutableStateOf("all") } // all, active, closed, direct, proxy
    var selectedConnId by remember { mutableStateOf<Long?>(null) }

    val filtered = remember(uiState.connections.connections, searchQuery, filterMode) {
        val q = searchQuery.trim().lowercase(Locale.ROOT)
        uiState.connections.connections.filter { c ->
            val modeMatch = when (filterMode) {
                "active" -> c.active
                "closed" -> !c.active
                "direct" -> c.outbound.equals("direct", ignoreCase = true)
                "proxy" -> !c.outbound.equals("direct", ignoreCase = true) && !c.outbound.equals("block", ignoreCase = true)
                else -> true
            }
            val qMatch = q.isEmpty() ||
                c.destination.lowercase(Locale.ROOT).contains(q) ||
                c.destIp.lowercase(Locale.ROOT).contains(q) ||
                c.outbound.lowercase(Locale.ROOT).contains(q) ||
                c.rule.lowercase(Locale.ROOT).contains(q) ||
                c.app.lowercase(Locale.ROOT).contains(q)
            modeMatch && qMatch
        }
    }

    PmPanelCard {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.connections_active_title),
                style = PmType.Section,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            PmIconButton(
                iconRes = R.drawable.ic_pm_search,
                contentDescription = stringResource(R.string.action_search),
                active = showSearch,
                onClick = { showSearch = !showSearch },
                iconSize = 20.dp,
            )
            if (!isFullscreen) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_expand,
                    contentDescription = stringResource(R.string.action_fullscreen),
                    onClick = { callbacks.onSetFullscreenTab(OverviewMonitorTab.CONNECTIONS) },
                    iconSize = 18.dp,
                )
            }
        }

        if (showSearch) {
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmTextInput(
                value = searchQuery,
                onValueChange = { searchQuery = it },
                placeholder = stringResource(R.string.connections_search_hint),
                leadingIcon = R.drawable.ic_pm_search,
                imeAction = ImeAction.Search,
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            val filters = listOf("all", "active", "closed", "direct", "proxy")
            val filterLabels = listOf(
                stringResource(R.string.log_filter_all),
                stringResource(R.string.conn_filter_active),
                stringResource(R.string.conn_filter_closed),
                stringResource(R.string.route_direct),
                stringResource(R.string.conn_filter_proxy),
            )
            PmSegmentedTrack(
                options = filterLabels,
                selectedIndex = filters.indexOf(filterMode).coerceAtLeast(0),
                onSelect = { idx -> filterMode = filters[idx] },
            )
        }

        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmHairlineDivider()

        if (filtered.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = PmSpace.s7),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = stringResource(
                        if (uiState.isSessionActive) R.string.connections_empty_active else R.string.connections_empty_idle
                    ),
                    style = PmType.Caption,
                )
            }
        } else {
            val listModifier = if (isFullscreen) {
                Modifier.fillMaxWidth().heightIn(min = 240.dp, max = 560.dp)
            } else {
                Modifier.fillMaxWidth().heightIn(max = 320.dp)
            }
            LazyColumn(modifier = listModifier) {
                itemsIndexed(filtered, key = { _, item -> item.id }) { idx, conn ->
                    val expanded = selectedConnId == conn.id
                    ConnectionRow(
                        conn = conn,
                        expanded = expanded,
                        onClick = { selectedConnId = if (expanded) null else conn.id },
                        onCopyDest = { callbacks.onCopyText(conn.destination.ifEmpty { conn.destIp }) },
                        onCreateRuleDraft = { callbacks.onCreateRuleDraft(conn) },
                    )
                    if (idx < filtered.lastIndex) {
                        PmHairlineDivider(color = PmColor.LineSubtle)
                    }
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s3))
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmGhostButton(
                label = stringResource(if (uiState.connectionsPaused) R.string.action_resume else R.string.action_pause),
                active = uiState.connectionsPaused,
                onClick = callbacks.onToggleConnectionsPaused,
            )
            Spacer(modifier = Modifier.weight(1f))
            if (uiState.connections.closedCount > 0) {
                PmGhostButton(
                    label = stringResource(R.string.action_clear),
                    onClick = callbacks.onClearClosedConnections,
                )
            }
        }
    }
}

@Composable
private fun ConnectionRow(
    conn: ConnectionRecordUi,
    expanded: Boolean,
    onClick: () -> Unit,
    onCopyDest: () -> Unit,
    onCreateRuleDraft: () -> Unit,
) {
    val outboundDisplay = when (conn.outbound.trim().lowercase(Locale.ROOT)) {
        "direct" -> stringResource(R.string.route_direct)
        "block" -> stringResource(R.string.route_block)
        "" -> "—"
        else -> conn.outbound
    }
    val textColor = if (conn.active) PmColor.TextPrimary else PmColor.TextSecondary

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            )
            .padding(vertical = PmSpace.s4),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = conn.destination.ifEmpty { conn.destIp },
                style = PmType.BodySmall.copy(color = textColor),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Spacer(modifier = Modifier.width(PmSpace.s3))
            Text(
                text = conn.network.uppercase(Locale.ROOT),
                style = PmType.MonoSmall.copy(color = PmColor.TextSecondary),
                maxLines = 1,
            )
            Spacer(modifier = Modifier.width(PmSpace.s4))
            Text(
                text = outboundDisplay,
                style = PmType.BodySmall.copy(
                    color = if (conn.outbound.equals("block", ignoreCase = true)) PmColor.LevelError else PmColor.AccentBase,
                ),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (expanded) {
            Spacer(modifier = Modifier.height(PmSpace.s3))
            Text(
                text = buildString {
                    if (conn.destIp.isNotEmpty()) append("${conn.destIp}:${conn.destPort}")
                    else if (conn.destPort > 0) append(":${conn.destPort}")
                    if (conn.app.isNotEmpty()) append(" · ${conn.app}")
                    append(" · ↓ ${localizedBytesInline(conn.rxBytes)} · ↑ ${localizedBytesInline(conn.txBytes)}")
                },
                style = PmType.MonoSmall,
            )
            if (conn.rule.isNotEmpty() || conn.reason.isNotEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s1))
                Text(
                    text = listOf(conn.rule, conn.reason).filter { it.isNotEmpty() }.joinToString(" · "),
                    style = PmType.CaptionSmall,
                )
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s2)) {
                PmGhostButton(
                    label = stringResource(R.string.conn_create_rule_draft),
                    tint = PmColor.AccentBase,
                    onClick = onCreateRuleDraft,
                )
                PmGhostButton(
                    label = stringResource(R.string.action_copy),
                    onClick = onCopyDest,
                )
            }
        }
    }
}

private val OVERVIEW_LOG_LEVELS = listOf("", "info", "debug", "warn", "error")

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun LogsPanelCard(
    uiState: ClientUiState,
    callbacks: OverviewCallbacks,
    isFullscreen: Boolean,
) {
    var showFilters by remember { mutableStateOf(false) }
    val level = uiState.logLevelFilter.trim().lowercase(Locale.ROOT)
    val query = uiState.logQuery.trim()
    val entries = remember(uiState.logs, level, query) {
        uiState.logs.filter { e ->
            (level.isEmpty() || UiFormat.logLevel(e.level) == level) &&
                (query.isEmpty() || e.component.contains(query, ignoreCase = true) || e.message.contains(query, ignoreCase = true))
        }
    }

    val headerLabel = when (level) {
        "info" -> stringResource(R.string.log_filter_info)
        "debug" -> stringResource(R.string.log_filter_debug)
        "warn" -> stringResource(R.string.log_filter_warn)
        "error" -> stringResource(R.string.log_filter_error)
        else -> stringResource(R.string.logs_all_levels)
    }

    PmPanelCard {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = headerLabel,
                style = PmType.Section,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            PmIconButton(
                iconRes = R.drawable.ic_pm_filter,
                contentDescription = stringResource(R.string.action_filter),
                active = showFilters || level.isNotEmpty() || query.isNotEmpty(),
                onClick = { showFilters = !showFilters },
                iconSize = 20.dp,
            )
            if (!isFullscreen) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_expand,
                    contentDescription = stringResource(R.string.action_fullscreen),
                    onClick = { callbacks.onSetFullscreenTab(OverviewMonitorTab.LOGS) },
                    iconSize = 18.dp,
                )
            }
        }

        if (showFilters) {
            Spacer(modifier = Modifier.height(PmSpace.s3))
            val levelLabels = listOf(
                stringResource(R.string.log_filter_all),
                stringResource(R.string.log_filter_info),
                stringResource(R.string.log_filter_debug),
                stringResource(R.string.log_filter_warn),
                stringResource(R.string.log_filter_error),
            )
            PmSegmentedTrack(
                options = levelLabels,
                selectedIndex = OVERVIEW_LOG_LEVELS.indexOf(level).coerceAtLeast(0),
                onSelect = { idx -> callbacks.onSetLogLevel(OVERVIEW_LOG_LEVELS[idx]) },
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmTextInput(
                value = uiState.logQuery,
                onValueChange = callbacks.onSetLogQuery,
                placeholder = stringResource(R.string.log_filter_hint),
                leadingIcon = R.drawable.ic_pm_search,
                mono = true,
                imeAction = ImeAction.Search,
            )
        }

        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmHairlineDivider()

        if (entries.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = PmSpace.s7),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = stringResource(if (level.isNotEmpty() || query.isNotEmpty()) R.string.log_no_match else R.string.log_empty),
                    style = PmType.Caption,
                )
            }
        } else {
            val listState = rememberLazyListState()
            var seenCount by remember { mutableIntStateOf(0) }
            LaunchedEffect(entries.size, entries.lastOrNull()?.seq, uiState.logsPaused) {
                if (!uiState.logsPaused && entries.isNotEmpty()) {
                    val lastVisible = listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: -1
                    if (seenCount == 0 || lastVisible >= seenCount - 1) {
                        listState.scrollToItem(entries.lastIndex)
                    }
                }
                seenCount = entries.size
            }
            val listModifier = if (isFullscreen) {
                Modifier.fillMaxWidth().heightIn(min = 240.dp, max = 560.dp)
            } else {
                Modifier.fillMaxWidth().heightIn(max = 320.dp)
            }
            LazyColumn(
                state = listState,
                modifier = listModifier,
            ) {
                itemsIndexed(entries, key = { _, e -> e.seq }) { idx, entry ->
                    OverviewLogRow(entry = entry)
                    if (idx < entries.lastIndex) {
                        PmHairlineDivider(color = PmColor.LineSubtle)
                    }
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s3))
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            PmGhostButton(
                label = stringResource(if (uiState.logsPaused) R.string.action_resume else R.string.action_pause),
                active = uiState.logsPaused,
                onClick = callbacks.onToggleLogsPaused,
            )
            PmGhostButton(
                label = stringResource(R.string.action_copy),
                enabled = entries.isNotEmpty(),
                onClick = callbacks.onCopyLogs,
            )
            PmGhostButton(
                label = stringResource(
                    if (uiState.exportingBundle) R.string.action_exporting_bundle else R.string.action_export_bundle
                ),
                enabled = !uiState.exportingBundle,
                onClick = callbacks.onExportBundle,
            )
            PmGhostButton(
                label = stringResource(R.string.action_clear),
                enabled = uiState.logs.isNotEmpty(),
                onClick = callbacks.onClearLogs,
            )
        }
    }
}

@Composable
private fun OverviewLogRow(entry: LogEntryUi) {
    val normLevel = UiFormat.logLevel(entry.level)
    val levelColor = when (normLevel) {
        "info" -> PmColor.LevelInfo
        "debug" -> PmColor.LevelDebug
        "warn" -> PmColor.LevelWarn
        "error" -> PmColor.LevelError
        else -> PmColor.LevelInfo
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 10.dp),
        verticalAlignment = Alignment.Top,
    ) {
        Text(
            text = UiFormat.logClock(entry.time),
            style = PmType.MonoSmall.copy(color = PmColor.TextSecondary),
            maxLines = 1,
        )
        Spacer(modifier = Modifier.width(PmSpace.s3))
        Text(
            text = normLevel.uppercase(Locale.ROOT).padEnd(5),
            style = PmType.MonoSmall.copy(color = levelColor),
            maxLines = 1,
        )
        Spacer(modifier = Modifier.width(PmSpace.s3))
        Text(
            text = UiFormat.redactLogText(entry.message),
            style = PmType.BodySmall.copy(color = PmColor.TextPrimary),
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun FullscreenMonitorOverlay(
    tab: OverviewMonitorTab,
    uiState: ClientUiState,
    callbacks: OverviewCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier = modifier
            .background(PmColor.BgBase)
            .padding(horizontal = gutter),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(PmSize.TopBarHeight),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmIconButton(
                iconRes = R.drawable.ic_pm_back,
                contentDescription = stringResource(R.string.action_back),
                onClick = { callbacks.onSetFullscreenTab(null) },
            )
            Spacer(modifier = Modifier.width(PmSpace.s2))
            Text(
                text = monitorTabLabel(tab),
                style = PmType.PageTitle,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s3))
        Column(
            modifier = Modifier
                .weight(1f)
                .verticalScroll(rememberScrollState()),
        ) {
            when (tab) {
                OverviewMonitorTab.CHARTS -> ChartsPanelCard(uiState = uiState, callbacks = callbacks, isFullscreen = true)
                OverviewMonitorTab.CONNECTIONS -> ConnectionsPanelCard(uiState = uiState, callbacks = callbacks, isFullscreen = true)
                OverviewMonitorTab.LOGS -> LogsPanelCard(uiState = uiState, callbacks = callbacks, isFullscreen = true)
            }
            Spacer(modifier = Modifier.height(PmSpace.s6))
        }
    }
}

@Composable
private fun periodLabel(period: ChartPeriod): String = when (period) {
    ChartPeriod.ONE_MIN -> stringResource(R.string.chart_period_1m)
    ChartPeriod.FIVE_MIN -> stringResource(R.string.chart_period_5m)
    ChartPeriod.FIFTEEN_MIN -> stringResource(R.string.chart_period_15m)
    ChartPeriod.ONE_HOUR -> stringResource(R.string.chart_period_1h)
}

@Composable
private fun localizedMbps(bytesPerSec: Double): String {
    val clamped = if (bytesPerSec.isNaN() || bytesPerSec < 0.0) 0.0 else bytesPerSec
    val mbps = (clamped * 8.0) / 1_000_000.0
    val formatted = String.format(Locale.getDefault(), "%.1f", mbps)
    return stringResource(R.string.rate_mbps, formatted)
}

@Composable
internal fun balanceModeLabel(mode: String): String = when (mode.trim().lowercase(Locale.ROOT)) {
    "single" -> stringResource(R.string.balance_mode_single)
    "random" -> stringResource(R.string.balance_mode_random)
    else -> stringResource(R.string.balance_mode_site)
}
