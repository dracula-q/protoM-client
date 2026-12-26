package dev.protom.client.ui

import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.Formatters
import dev.protom.client.state.MorePage
import dev.protom.client.state.ServerHealth
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SubscriptionUi
import kotlinx.coroutines.delay
import java.util.Locale

private val MORE_LANGUAGE_CODES = listOf("auto", "en", "ru")
private val MORE_THEME_CODES = listOf(THEME_DARK, THEME_LIGHT)
private val MORE_SHOROH_FREQS = listOf("never", "rarely", "sometimes", "often")
private val MORE_SUB_INTERVALS = listOf(6, 12, 24, 72)

/**
 * Full-page "More" hub matching design-handoff/layout/android-more.png,
 * opening full-page Subscriptions, Diagnostics, and Settings & About (including B3 version info).
 */
@Composable
fun MoreScreen(
    uiState: ClientUiState,
    settingsActions: SettingsActions,
    diagnosticsActions: DiagnosticsActions,
    onSelectPage: (MorePage) -> Unit,
    isWide: Boolean,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
) {
    if (isWide) {
        val activeRight = if (uiState.activeMorePage == MorePage.MENU) MorePage.SUBSCRIPTIONS else uiState.activeMorePage
        Row(
            modifier = modifier
                .fillMaxSize()
                .background(PmColor.BgBase)
                .padding(horizontal = gutter),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s5),
        ) {
            Column(modifier = Modifier.weight(0.35f)) {
                MoreMenuPane(
                    selectedPage = activeRight,
                    onSelectPage = onSelectPage,
                    gutter = 0.dp,
                )
            }
            Column(modifier = Modifier.weight(0.65f)) {
                MoreSubPageContent(
                    page = activeRight,
                    uiState = uiState,
                    settingsActions = settingsActions,
                    diagnosticsActions = diagnosticsActions,
                    showBack = false,
                    onBack = { onSelectPage(MorePage.MENU) },
                    gutter = 0.dp,
                )
            }
        }
    } else {
        if (uiState.activeMorePage == MorePage.MENU) {
            MoreMenuPane(
                selectedPage = null,
                onSelectPage = onSelectPage,
                gutter = gutter,
                modifier = modifier,
            )
        } else {
            MoreSubPageContent(
                page = uiState.activeMorePage,
                uiState = uiState,
                settingsActions = settingsActions,
                diagnosticsActions = diagnosticsActions,
                showBack = true,
                onBack = { onSelectPage(MorePage.MENU) },
                gutter = gutter,
                modifier = modifier,
            )
        }
    }
}

@Composable
private fun MoreMenuPane(
    selectedPage: MorePage?,
    onSelectPage: (MorePage) -> Unit,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase)
            .padding(horizontal = gutter),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(PmSize.TopBarHeight),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.nav_more),
                style = PmType.PageTitle,
                modifier = Modifier.semantics { heading() },
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s4))
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_subscriptions,
            title = stringResource(R.string.settings_tab_subscriptions),
            selected = selectedPage == MorePage.SUBSCRIPTIONS,
            onClick = { onSelectPage(MorePage.SUBSCRIPTIONS) },
        )
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_diagnostics,
            title = stringResource(R.string.diag_title),
            selected = selectedPage == MorePage.DIAGNOSTICS,
            onClick = { onSelectPage(MorePage.DIAGNOSTICS) },
        )
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_settings,
            title = stringResource(R.string.settings_title),
            selected = selectedPage == MorePage.SETTINGS,
            onClick = { onSelectPage(MorePage.SETTINGS) },
        )
        PmHairlineDivider()
    }
}

@Composable
private fun MoreMenuRow(
    @DrawableRes iconRes: Int,
    title: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .background(if (selected) PmColor.SurfaceS2 else PmColor.BgBase)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = PmSpace.s2),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PmIcon(
            resId = iconRes,
            contentDescription = null,
            tint = PmColor.AccentBase,
            size = 24.dp,
        )
        Spacer(modifier = Modifier.width(PmSpace.s5))
        Text(
            text = title,
            style = PmType.BodyLarge.copy(
                color = if (selected) PmColor.AccentBase else PmColor.TextPrimary,
            ),
            modifier = Modifier.weight(1f),
        )
        PmIcon(
            resId = R.drawable.ic_pm_right,
            contentDescription = null,
            tint = PmColor.AccentBase,
            size = 20.dp,
        )
    }
}

@Composable
private fun MoreSubPageContent(
    page: MorePage,
    uiState: ClientUiState,
    settingsActions: SettingsActions,
    diagnosticsActions: DiagnosticsActions,
    showBack: Boolean,
    onBack: () -> Unit,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase)
            .imePadding(),
    ) {
        val title = when (page) {
            MorePage.SUBSCRIPTIONS -> stringResource(R.string.settings_tab_subscriptions)
            MorePage.DIAGNOSTICS -> stringResource(R.string.diag_title)
            MorePage.SETTINGS -> stringResource(R.string.settings_title)
            MorePage.MENU -> stringResource(R.string.nav_more)
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(PmSize.TopBarHeight)
                .padding(horizontal = gutter),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (showBack) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_back,
                    contentDescription = stringResource(R.string.action_back),
                    onClick = onBack,
                )
                Spacer(modifier = Modifier.width(PmSpace.s2))
            }
            Text(
                text = title,
                style = PmType.PageTitle,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.semantics { heading() },
            )
        }

        when (page) {
            MorePage.SUBSCRIPTIONS -> FullSubscriptionsPage(
                uiState = uiState,
                actions = settingsActions,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
            MorePage.DIAGNOSTICS -> FullDiagnosticsPage(
                uiState = uiState,
                actions = diagnosticsActions,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
            MorePage.SETTINGS -> FullSettingsPage(
                uiState = uiState,
                actions = settingsActions,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
            MorePage.MENU -> Unit
        }
    }
}

@Composable
private fun FullSubscriptionsPage(
    uiState: ClientUiState,
    actions: SettingsActions,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val subs = uiState.subscriptionsState
    var url by remember { mutableStateOf("") }
    var name by remember { mutableStateOf("") }
    var autoUpdate by remember { mutableStateOf(true) }
    var intervalHours by remember { mutableStateOf(24) }
    var urlError by remember { mutableStateOf(false) }
    var pendingCount by remember { mutableStateOf<Int?>(null) }
    var confirmingId by remember { mutableStateOf<String?>(null) }
    var deleteProfiles by remember { mutableStateOf(false) }

    LaunchedEffect(subs.items.size) {
        val p = pendingCount
        if (p != null && subs.items.size > p) {
            url = ""
            name = ""
            urlError = false
            pendingCount = null
        }
    }
    LaunchedEffect(confirmingId, deleteProfiles) {
        if (confirmingId != null) {
            delay(5_000L)
            confirmingId = null
            deleteProfiles = false
        }
    }

    val submit: () -> Unit = {
        val trimmed = url.trim()
        if (!trimmed.lowercase(Locale.ROOT).startsWith("https://") || trimmed.length <= "https://".length) {
            urlError = true
        } else {
            urlError = false
            pendingCount = subs.items.size
            actions.onAddSubscription(name.trim(), trimmed, autoUpdate, intervalHours)
        }
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s3, bottom = PmSpace.s8),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
    ) {
        PmPanelCard {
            Text(text = stringResource(R.string.sub_add_section), style = PmType.Overline)
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmTextInput(
                value = url,
                onValueChange = {
                    url = it
                    urlError = false
                },
                placeholder = stringResource(R.string.sub_url_placeholder),
                isError = urlError,
                secret = true,
                keyboardType = KeyboardType.Uri,
                imeAction = ImeAction.Next,
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = stringResource(if (urlError) R.string.sub_url_invalid else R.string.sub_url_caption),
                style = PmType.Caption.copy(color = if (urlError) PmColor.LevelError else PmColor.TextSecondary),
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmTextInput(
                value = name,
                onValueChange = { name = it },
                placeholder = stringResource(R.string.sub_name_placeholder),
                imeAction = ImeAction.Done,
                onImeAction = submit,
            )
            PmToggleRow(
                title = stringResource(R.string.sub_auto_update),
                checked = autoUpdate,
                onCheckedChange = { autoUpdate = it },
            )
            if (autoUpdate) {
                PmSegmentedTrack(
                    options = MORE_SUB_INTERVALS.map { stringResource(R.string.sub_interval_hours, it) },
                    selectedIndex = MORE_SUB_INTERVALS.indexOf(intervalHours).coerceAtLeast(0),
                    onSelect = { idx -> intervalHours = MORE_SUB_INTERVALS[idx] },
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
            }
            if (subs.error.isNotEmpty()) {
                Text(
                    text = UiFormat.redactUrls(subs.error),
                    style = PmType.Caption.copy(color = PmColor.LevelError),
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
            }
            PmPrimaryButton(
                label = stringResource(if (subs.adding) R.string.sub_adding else R.string.action_add),
                enabled = url.isNotBlank() && !subs.adding,
                onClick = submit,
                fillWidth = true,
            )
        }

        // Sync diff summary card (Added / Updated / Removed server names).
        val diff = subs.lastSyncDiff
        if (diff != null && (diff.added > 0 || diff.updated > 0 || diff.removed > 0)) {
            PmPanelCard(backgroundColor = PmColor.SurfaceS2) {
                Text(
                    text = stringResource(R.string.sub_sync_diff_summary, diff.added, diff.updated, diff.removed),
                    style = PmType.BodySmall.copy(color = PmColor.AccentBase),
                )
                if (diff.addedNames.isNotEmpty()) {
                    Text(
                        text = "+ ${diff.addedNames.joinToString(", ")}",
                        style = PmType.Caption.copy(color = PmColor.LevelInfo),
                    )
                }
                if (diff.updatedNames.isNotEmpty()) {
                    Text(
                        text = "~ ${diff.updatedNames.joinToString(", ")}",
                        style = PmType.Caption.copy(color = PmColor.LevelWarn),
                    )
                }
                if (diff.removedNames.isNotEmpty()) {
                    Text(
                        text = "- ${diff.removedNames.joinToString(", ")}",
                        style = PmType.Caption.copy(color = PmColor.LevelError),
                    )
                }
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.sub_list_section),
                style = PmType.Overline,
                modifier = Modifier.weight(1f),
            )
            if (subs.items.isNotEmpty()) {
                PmGhostButton(
                    label = stringResource(if (subs.updatingAll) R.string.sub_updating else R.string.sub_update_all),
                    enabled = !subs.updatingAll,
                    onClick = actions.onUpdateAllSubscriptions,
                )
            }
        }

        if (subs.items.isEmpty()) {
            Text(text = stringResource(R.string.sub_empty), style = PmType.Caption)
        } else {
            subs.items.forEach { sub ->
                val profileCount = uiState.profiles.count { it.subscriptionId == sub.id }
                SubscriptionCardItem(
                    sub = sub,
                    profileCount = profileCount,
                    updating = subs.updatingAll || sub.id in subs.updatingIds,
                    confirmingDelete = confirmingId == sub.id,
                    deleteProfiles = deleteProfiles,
                    onDeleteProfilesChange = { deleteProfiles = it },
                    onToggleAutoUpdate = { actions.onToggleSubscriptionAutoUpdate(sub.id, it) },
                    onUpdateNow = { actions.onUpdateSubscription(sub.id) },
                    onRequestDelete = {
                        deleteProfiles = false
                        confirmingId = sub.id
                    },
                    onCancelDelete = { confirmingId = null },
                    onConfirmDelete = {
                        val alsoProfiles = deleteProfiles
                        confirmingId = null
                        deleteProfiles = false
                        actions.onRemoveSubscription(sub.id, alsoProfiles)
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SubscriptionCardItem(
    sub: SubscriptionUi,
    profileCount: Int,
    updating: Boolean,
    confirmingDelete: Boolean,
    deleteProfiles: Boolean,
    onDeleteProfilesChange: (Boolean) -> Unit,
    onToggleAutoUpdate: (Boolean) -> Unit,
    onUpdateNow: () -> Unit,
    onRequestDelete: () -> Unit,
    onCancelDelete: () -> Unit,
    onConfirmDelete: () -> Unit,
) {
    val displayName = sub.name.ifEmpty { "—" }
    val hasError = sub.lastError.isNotEmpty()
    PmPanelCard {
        if (confirmingDelete) {
            Text(text = stringResource(R.string.sub_delete_confirm, displayName), style = PmType.Body)
            if (profileCount > 0) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmCheckbox(checked = deleteProfiles, onCheckedChange = onDeleteProfilesChange)
                    Text(
                        text = pluralStringResource(R.plurals.sub_delete_profiles_count, profileCount, profileCount),
                        style = PmType.Caption,
                    )
                }
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
            ) {
                PmGhostButton(label = stringResource(R.string.action_cancel), onClick = onCancelDelete)
                PmDestructiveButton(label = stringResource(R.string.action_delete), onClick = onConfirmDelete)
            }
        } else {
            Row(verticalAlignment = Alignment.CenterVertically) {
                PmStatusDot(
                    kind = when {
                        hasError -> DotKind.DANGER
                        sub.lastUpdated.isEmpty() -> DotKind.UNKNOWN
                        else -> DotKind.OK
                    },
                    size = 8.dp,
                )
                Spacer(modifier = Modifier.width(PmSpace.s3))
                Text(
                    text = displayName,
                    style = PmType.SectionSmall,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (hasError) {
                    PmStatusWord(kind = DotKind.DANGER, text = stringResource(R.string.sub_error_badge))
                }
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            val updatedText = if (sub.lastUpdated.isEmpty()) {
                stringResource(R.string.sub_never_updated)
            } else {
                stringResource(R.string.sub_updated, UiFormat.shortTimestamp(sub.lastUpdated))
            }
            val scheduleText = if (sub.autoUpdate) {
                stringResource(R.string.sub_every_hours, sub.intervalHours)
            } else {
                stringResource(R.string.sub_manual)
            }
            Text(
                text = "${profilesLabel(profileCount)} · $updatedText · $scheduleText",
                style = PmType.Caption,
            )
            sub.usageFraction?.let { frac ->
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmProgressBar(
                    progress = frac,
                    fillColor = when {
                        frac >= 1f -> PmColor.LevelError
                        frac >= 0.9f -> PmColor.LevelWarn
                        else -> PmColor.AccentBase
                    },
                )
            }
            if (sub.uploadBytes > 0L || sub.downloadBytes > 0L || sub.totalBytes > 0L) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(
                    text = "${stringResource(R.string.sub_upload, Formatters.formatBytesInline(sub.uploadBytes))} · ${
                        stringResource(R.string.sub_download, Formatters.formatBytesInline(sub.downloadBytes))
                    }",
                    style = PmType.MonoSmall,
                )
            }
            if (hasError) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(
                    text = UiFormat.redactUrls(Formatters.sanitizeText(sub.lastError)),
                    style = PmType.Caption.copy(color = PmColor.LevelError),
                )
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmToggle(checked = sub.autoUpdate, onCheckedChange = onToggleAutoUpdate)
                    Text(
                        text = stringResource(R.string.sub_auto_update),
                        style = PmType.LabelSmall,
                    )
                }
                PmGhostButton(
                    label = stringResource(if (updating) R.string.sub_updating else R.string.sub_update_now),
                    enabled = !updating,
                    onClick = onUpdateNow,
                )
                PmDestructiveButton(
                    label = stringResource(R.string.action_delete),
                    onClick = onRequestDelete,
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun FullDiagnosticsPage(
    uiState: ClientUiState,
    actions: DiagnosticsActions,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val profile = uiState.activeProfile
    val diag = uiState.diagnosticsState
    val snapServers = uiState.snapshot.servers

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s3, bottom = PmSpace.s8),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
    ) {
        PmPanelCard {
            Text(text = stringResource(R.string.diag_servers), style = PmType.Overline)
            Spacer(modifier = Modifier.height(PmSpace.s3))
            if (profile == null || profile.serverCount == 0) {
                Text(text = stringResource(R.string.diag_no_profile), style = PmType.Caption)
            } else {
                for (idx in 0 until profile.serverCount) {
                    val snapSrv = snapServers.getOrNull(idx)
                    val probeRes = diag.probeResults[idx]
                    val isProbing = idx in diag.probingIndices
                    val isSelected = diag.selectedServerIndex == idx
                    val displayName = profile.serverNames.getOrElse(idx) {
                        stringResource(R.string.diag_server_fallback, idx + 1)
                    }
                    val dot = when {
                        snapSrv?.cooling == true -> DotKind.WARNING
                        probeRes != null -> if (probeRes.reachable) DotKind.OK else DotKind.DANGER
                        snapSrv?.state == ServerHealth.OK -> DotKind.OK
                        snapSrv?.state == ServerHealth.FAILED -> DotKind.DANGER
                        else -> DotKind.UNKNOWN
                    }
                    val latText = when {
                        isProbing -> "···"
                        snapSrv?.cooling == true -> stringResource(R.string.diag_cooling)
                        probeRes != null && probeRes.reachable -> Formatters.formatLatency(probeRes.latencyMs)
                        probeRes != null -> stringResource(R.string.diag_fail)
                        snapSrv != null && snapSrv.latencyMs > 0L -> Formatters.formatLatency(snapSrv.latencyMs)
                        else -> "—"
                    }
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                onClick = { actions.onSelectServer(idx) },
                            ),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Box(
                            modifier = Modifier
                                .width(3.dp)
                                .height(24.dp)
                                .background(if (isSelected) PmColor.AccentBase else PmColor.SurfaceS1),
                        )
                        Spacer(modifier = Modifier.width(PmSpace.s3))
                        PmStatusDot(kind = dot, size = 6.dp)
                        Spacer(modifier = Modifier.width(PmSpace.s3))
                        Text(
                            text = displayName,
                            style = PmType.Body,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        Text(text = latText, style = PmType.MonoBody)
                        Spacer(modifier = Modifier.width(PmSpace.s2))
                        PmGhostButton(
                            label = stringResource(R.string.diag_probe),
                            enabled = !isProbing,
                            onClick = { actions.onProbeServer(idx) },
                        )
                    }
                    if (idx < profile.serverCount - 1) PmHairlineDivider()
                }
            }
        }

        PmPanelCard {
            Text(text = stringResource(R.string.diag_full), style = PmType.Overline)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(text = stringResource(R.string.diag_full_caption), style = PmType.Caption)
            Spacer(modifier = Modifier.height(PmSpace.s4))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PmPrimaryButton(
                    label = stringResource(if (diag.diagnoseRunning) R.string.action_cancel else R.string.diag_run),
                    enabled = profile != null && profile.serverCount > 0,
                    onClick = actions.onRunOrCancelDiagnose,
                )
                Spacer(modifier = Modifier.weight(1f))
                if (diag.diagnoseRunning) {
                    Text(
                        text = "${diag.diagnoseStep}/${diag.diagnoseTotal} ${diag.diagnoseStepLabel}",
                        style = PmType.MonoSmall,
                    )
                }
            }
            if (diag.diagnoseRunning) {
                Spacer(modifier = Modifier.height(PmSpace.s3))
                val frac = if (diag.diagnoseTotal > 0) diag.diagnoseStep.toFloat() / diag.diagnoseTotal.toFloat() else 0f
                PmProgressBar(progress = frac)
            }

            val readyWord = stringResource(R.string.diag_report_ready)
            val reportText = diag.diagnoseReport.ifEmpty {
                buildString {
                    appendLine("client     ${uiState.versionLabel} · android/${uiState.abiLabel}")
                    if (uiState.snapshot.sessionId > 0L) appendLine("session    ${uiState.snapshot.sessionId}")
                    append("status     $readyWord")
                }
            }
            Spacer(modifier = Modifier.height(PmSpace.s4))
            val wellShape = RoundedCornerShape(PmRadius.Md)
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 260.dp)
                    .clip(wellShape)
                    .background(PmColor.BgSunken)
                    .border(1.dp, PmColor.LineDefault, wellShape)
                    .verticalScroll(rememberScrollState())
                    .padding(PmSpace.s4),
            ) {
                val reportColors = LocalProtomColors.current
                val annotated = remember(reportText, reportColors) {
                    buildAnnotatedString {
                        val lines = reportText.split("\n")
                        lines.forEachIndexed { i, line ->
                            val color = when {
                                line.trimEnd().endsWith("FAIL") -> reportColors.levelError
                                line.trimEnd().endsWith("CANCELLED") -> reportColors.levelWarn
                                else -> reportColors.textPrimary
                            }
                            withStyle(SpanStyle(color = color)) { append(line) }
                            if (i < lines.lastIndex) append("\n")
                        }
                    }
                }
                Text(text = annotated, style = PmType.MonoReport)
            }
            Spacer(modifier = Modifier.height(PmSpace.s3))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = stringResource(R.string.diag_privacy),
                    style = PmType.Caption,
                    modifier = Modifier.weight(1f),
                )
                PmGhostButton(
                    label = stringResource(R.string.action_copy),
                    enabled = diag.diagnoseReport.isNotEmpty(),
                    onClick = { actions.onCopyReport(diag.diagnoseReport) },
                )
            }
        }

        if (!uiState.exportBundleError.isNullOrBlank()) {
            PmPanelCard(
                backgroundColor = PmColor.StatusDangerHover,
                borderColor = PmColor.StatusDangerLine,
                padding = PmSpace.s4,
            ) {
                Text(
                    text = uiState.exportBundleError,
                    style = PmType.Caption.copy(color = PmColor.LevelError),
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    PmSecondaryButton(
                        label = stringResource(R.string.action_retry),
                        enabled = !uiState.exportingBundle,
                        onClick = actions.onExportDiagnosticBundle,
                    )
                    PmGhostButton(
                        label = stringResource(R.string.action_close),
                        onClick = actions.onDismissExportError,
                    )
                }
            }
        }

        // U4: System Save-As (CreateDocument), separate Share action, and jump to Logs.
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
        ) {
            PmSecondaryButton(
                label = stringResource(
                    if (uiState.exportingBundle) R.string.action_exporting_bundle else R.string.action_export_bundle
                ),
                iconRes = R.drawable.ic_pm_folder,
                enabled = !uiState.exportingBundle,
                onClick = actions.onExportDiagnosticBundle,
            )
            PmSecondaryButton(
                label = stringResource(R.string.action_share_bundle),
                iconRes = R.drawable.ic_pm_copy,
                enabled = !uiState.exportingBundle,
                onClick = actions.onShareDiagnosticBundle,
            )
            PmSecondaryButton(
                label = stringResource(R.string.diag_open_logs),
                iconRes = R.drawable.ic_pm_logs,
                onClick = { actions.onOpenLogsWithFilter("", "") },
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun FullSettingsPage(
    uiState: ClientUiState,
    actions: SettingsActions,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val settings = uiState.settings
    val update = uiState.updateState
    val killSwitchActive = uiState.killSwitchActive || uiState.snapshot.killSwitchActive

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s3, bottom = PmSpace.s8),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s5),
    ) {
        // 1. General
        PmPanelCard {
            Text(text = stringResource(R.string.settings_tab_general), style = PmType.SectionSmall)
            Spacer(modifier = Modifier.height(PmSpace.s4))
            Text(text = stringResource(R.string.settings_language), style = PmType.Overline)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmSegmentedTrack(
                options = listOf(
                    stringResource(R.string.language_auto),
                    stringResource(R.string.language_english),
                    stringResource(R.string.language_russian),
                ),
                selectedIndex = MORE_LANGUAGE_CODES.indexOf(settings.language.lowercase(Locale.ROOT)).coerceAtLeast(0),
                onSelect = { idx -> actions.onSetLanguage(MORE_LANGUAGE_CODES[idx]) },
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(text = stringResource(R.string.language_caption), style = PmType.Caption)
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_start_on_boot),
                caption = stringResource(R.string.setting_start_on_boot_caption),
                checked = settings.startOnBoot,
                onCheckedChange = actions.onSetStartOnBoot,
            )
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_auto_connect),
                caption = stringResource(R.string.setting_auto_connect_caption),
                checked = settings.autoConnect,
                onCheckedChange = actions.onSetAutoConnect,
            )
        }

        // 2. Appearance & Layout
        PmPanelCard {
            Text(text = stringResource(R.string.settings_appearance), style = PmType.SectionSmall)
            Spacer(modifier = Modifier.height(PmSpace.s4))
            Text(text = stringResource(R.string.settings_theme), style = PmType.Overline)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmSegmentedTrack(
                options = listOf(
                    stringResource(R.string.theme_dark),
                    stringResource(R.string.theme_light),
                ),
                selectedIndex = MORE_THEME_CODES.indexOf(normalizeThemeId(settings.theme)).coerceAtLeast(0),
                onSelect = { idx -> actions.onSetTheme(MORE_THEME_CODES[idx]) },
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(text = stringResource(R.string.settings_theme_caption), style = PmType.Caption)
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_wide_split_panels),
                caption = stringResource(R.string.setting_wide_split_panels_caption),
                checked = settings.wideSplitPanels,
                onCheckedChange = actions.onSetWideSplitPanels,
            )
        }

        // 3. Network & Kill Switch
        PmPanelCard {
            Text(text = stringResource(R.string.settings_tab_network), style = PmType.SectionSmall)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmToggleRow(
                title = stringResource(R.string.setting_kill_switch),
                caption = stringResource(R.string.setting_kill_switch_caption),
                checked = settings.killSwitch,
                onCheckedChange = actions.onSetKillSwitch,
            )
            if (killSwitchActive) {
                Row(
                    modifier = Modifier.fillMaxWidth().padding(bottom = PmSpace.s3),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    PmStatusWord(
                        kind = DotKind.DANGER,
                        text = stringResource(R.string.kill_switch_engaged),
                        modifier = Modifier.weight(1f),
                    )
                    PmDestructiveButton(
                        label = stringResource(R.string.action_disengage),
                        onClick = actions.onDisengageKillSwitch,
                    )
                }
            }
            PmHairlineDivider()
            PmActionRow(
                title = stringResource(R.string.setting_system_vpn),
                caption = stringResource(R.string.setting_system_vpn_caption),
                actionLabel = stringResource(R.string.action_open),
                onClick = actions.onOpenSystemVpnSettings,
            )
        }

        // 4. Mascot
        PmPanelCard {
            Text(text = stringResource(R.string.settings_shoroh), style = PmType.SectionSmall)
            if (settings.shoroh.enabled) {
                Spacer(modifier = Modifier.height(PmSpace.s3))
                Box(
                    modifier = Modifier.fillMaxWidth(),
                    contentAlignment = Alignment.Center,
                ) {
                    MascotHeaderPreview(
                        state = uiState.snapshot.state,
                        killSwitchActive = killSwitchActive,
                        hasProfile = uiState.activeProfile != null,
                        enabled = settings.shoroh.enabled,
                        userReducedMotion = settings.shoroh.reducedMotion,
                        interactive = settings.shoroh.interactive,
                        size = 112.dp,
                    )
                }
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmToggleRow(
                title = stringResource(R.string.setting_shoroh_enabled),
                caption = stringResource(R.string.setting_shoroh_enabled_caption),
                checked = settings.shoroh.enabled,
                onCheckedChange = { actions.onUpdateShorohSettings(settings.shoroh.copy(enabled = it)) },
            )
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_shoroh_reduced_motion),
                caption = stringResource(R.string.setting_shoroh_reduced_motion_caption),
                checked = settings.shoroh.reducedMotion,
                enabled = settings.shoroh.enabled,
                onCheckedChange = { actions.onUpdateShorohSettings(settings.shoroh.copy(reducedMotion = it)) },
            )
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_shoroh_interactive),
                caption = stringResource(R.string.setting_shoroh_interactive_caption),
                checked = settings.shoroh.interactive,
                enabled = settings.shoroh.enabled,
                onCheckedChange = { actions.onUpdateShorohSettings(settings.shoroh.copy(interactive = it)) },
            )
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_shoroh_roam),
                caption = stringResource(R.string.setting_shoroh_roam_caption),
                checked = settings.shoroh.roamOutsideHeader,
                enabled = settings.shoroh.enabled && !settings.shoroh.reducedMotion,
                onCheckedChange = { actions.onUpdateShorohSettings(settings.shoroh.copy(roamOutsideHeader = it)) },
            )
            PmHairlineDivider()
            Spacer(modifier = Modifier.height(PmSpace.s3))
            val freqOptions = listOf(
                stringResource(R.string.shoroh_freq_never),
                stringResource(R.string.shoroh_freq_rarely),
                stringResource(R.string.shoroh_freq_sometimes),
                stringResource(R.string.shoroh_freq_often),
            )
            val freqSelectedIdx = MORE_SHOROH_FREQS.indexOf(settings.shoroh.autonomousFreq.lowercase(Locale.ROOT)).let {
                if (it < 0) 2 else it
            }
            PmDropdownField(
                label = stringResource(R.string.setting_shoroh_freq),
                selectedText = freqOptions[freqSelectedIdx],
                options = freqOptions,
                enabled = settings.shoroh.enabled && !settings.shoroh.reducedMotion,
                onSelect = { idx ->
                    actions.onUpdateShorohSettings(settings.shoroh.copy(autonomousFreq = MORE_SHOROH_FREQS[idx]))
                },
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmSecondaryButton(
                label = stringResource(R.string.action_shoroh_reset),
                enabled = settings.shoroh.enabled,
                onClick = actions.onResetShorohPosition,
                fillWidth = true,
            )
        }

        // 5. Updates
        PmPanelCard {
            Text(text = stringResource(R.string.settings_tab_updates), style = PmType.SectionSmall)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmToggleRow(
                title = stringResource(R.string.update_auto_check),
                caption = stringResource(R.string.update_auto_check_caption),
                checked = settings.autoUpdateCheck,
                onCheckedChange = actions.onSetAutoUpdateCheck,
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmSecondaryButton(
                label = stringResource(if (update.checking) R.string.update_checking else R.string.update_check),
                enabled = !update.checking && !update.downloading,
                onClick = actions.onCheckForUpdate,
                fillWidth = true,
            )
            val release = update.release
            if (release != null && release.updateAvailable) {
                Spacer(modifier = Modifier.height(PmSpace.s4))
                Text(
                    text = stringResource(R.string.update_available_title, release.version),
                    style = PmType.SectionSmall.copy(color = PmColor.AccentBase),
                )
                if (release.releaseNotes.isNotBlank()) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(text = release.releaseNotes, style = PmType.Caption)
                }
                Spacer(modifier = Modifier.height(PmSpace.s3))
                val hasApk = release.assetUrl.isNotEmpty()
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    if (update.downloadedApkPath != null) {
                        PmPrimaryButton(
                            label = stringResource(R.string.update_install),
                            onClick = actions.onInstallDownloadedApk,
                        )
                    } else if (hasApk) {
                        PmPrimaryButton(
                            label = stringResource(if (update.downloading) R.string.update_downloading else R.string.update_download_install),
                            enabled = !update.downloading,
                            onClick = actions.onDownloadUpdate,
                        )
                    }
                    PmGhostButton(
                        label = stringResource(R.string.update_skip),
                        onClick = { actions.onSkipUpdateVersion(release.version) },
                    )
                }
            } else if (update.checkedOnce && update.error.isEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(text = stringResource(R.string.update_up_to_date), style = PmType.Caption)
            }
            if (update.error.isNotEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(text = update.error, style = PmType.Caption.copy(color = PmColor.LevelError))
            }
        }

        // 6. About (B3: version, ABI, and storage status live here, NEVER on Overview!).
        PmPanelCard {
            Text(text = stringResource(R.string.settings_about), style = PmType.SectionSmall)
            Spacer(modifier = Modifier.height(PmSpace.s3))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = stringResource(R.string.update_current),
                    style = PmType.Body,
                    modifier = Modifier.weight(1f),
                )
                PmMonoBadge(text = "${uiState.versionLabel} · ${uiState.abiLabel}")
            }
            Spacer(modifier = Modifier.height(PmSpace.s3))
            PmHairlineDivider()
            Spacer(modifier = Modifier.height(PmSpace.s3))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(text = stringResource(R.string.about_storage_title), style = PmType.Body)
                    Text(
                        text = stringResource(
                            if (uiState.snapshot.inMemoryOnly) R.string.health_memory_only else R.string.health_secure
                        ),
                        style = PmType.Caption,
                    )
                }
                if (uiState.snapshot.inMemoryOnly) {
                    PmGhostButton(
                        label = stringResource(R.string.action_retry),
                        tint = PmColor.LevelWarn,
                        onClick = actions.onRetryStorage,
                    )
                }
            }
        }
    }
}
