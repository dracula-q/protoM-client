package dev.protom.client.ui

import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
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
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.Formatters
import dev.protom.client.state.MorePage
import dev.protom.client.state.MtuRules
import dev.protom.client.state.ServerHealth
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SubscriptionUi
import dev.protom.client.state.UpdateNoticePolicy
import dev.protom.client.state.UpdatePhase
import kotlinx.coroutines.delay
import java.util.Locale

private val MORE_LANGUAGE_CODES = listOf("auto", "en", "ru")
private val MORE_THEME_CODES = listOf(THEME_DARK, THEME_LIGHT)
private val MORE_SUB_INTERVALS = listOf(6, 12, 24, 72)

private enum class SettingsSection { GENERAL, APPEARANCE, NETWORK, UPDATES, ABOUT }

/**
 * Compact "More" hub: one list of sections (Profiles, Servers, Subscriptions,
 * Diagnostics, Settings). Secondary actions and technical details inside subpages
 * live behind clear expandable rows / overflow affordances.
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
    onSelectSection: (AppSection) -> Unit = {},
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
                    onSelectSection = onSelectSection,
                    gutter = 0.dp,
                )
            }
            Column(modifier = Modifier.weight(0.65f).pmPageEntrance(activeRight.ordinal, fadeOnly = true)) {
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
        // More opens and closes its page independently of the already-selected main tab.
        val pane = modifier.pmPageEntrance(uiState.activeMorePage.ordinal, fadeOnly = true)
        if (uiState.activeMorePage == MorePage.MENU) {
            MoreMenuPane(
                selectedPage = null,
                onSelectPage = onSelectPage,
                onSelectSection = onSelectSection,
                gutter = gutter,
                modifier = pane,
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
                modifier = pane,
            )
        }
    }
}

@Composable
private fun MoreMenuPane(
    selectedPage: MorePage?,
    onSelectPage: (MorePage) -> Unit,
    onSelectSection: (AppSection) -> Unit,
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
                .height(PmSize.TopBarHeight)
                .mainSectionSwipeSpace("main_swipe_more_heading"),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.nav_more),
                style = PmType.PageTitle,
                modifier = Modifier.semantics { heading() },
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s2))
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_profiles,
            title = stringResource(R.string.nav_profiles),
            selected = false,
            modifier = Modifier.testTag("more_menu_profiles"),
            onClick = { onSelectSection(AppSection.PROFILES) },
        )
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_servers,
            title = stringResource(R.string.nav_servers),
            selected = false,
            modifier = Modifier.testTag("more_menu_servers"),
            onClick = { onSelectSection(AppSection.SERVERS) },
        )
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_subscriptions,
            title = stringResource(R.string.settings_tab_subscriptions),
            selected = selectedPage == MorePage.SUBSCRIPTIONS,
            modifier = Modifier.testTag("more_menu_subscriptions"),
            onClick = { onSelectPage(MorePage.SUBSCRIPTIONS) },
        )
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_diagnostics,
            title = stringResource(R.string.diag_title),
            selected = selectedPage == MorePage.DIAGNOSTICS,
            modifier = Modifier.testTag("more_menu_diagnostics"),
            onClick = { onSelectPage(MorePage.DIAGNOSTICS) },
        )
        PmHairlineDivider()
        MoreMenuRow(
            iconRes = R.drawable.ic_pm_settings,
            title = stringResource(R.string.settings_title),
            selected = selectedPage == MorePage.SETTINGS,
            modifier = Modifier.testTag("more_menu_settings"),
            onClick = { onSelectPage(MorePage.SETTINGS) },
        )
        PmHairlineDivider()
        if (selectedPage == null) {
            Spacer(Modifier.weight(1f).fillMaxWidth().mainSectionSwipeSpace("main_swipe_more_background"))
        }
    }
}

@Composable
private fun MoreMenuRow(
    @DrawableRes iconRes: Int,
    title: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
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
            tint = if (selected) PmColor.AccentBase else PmColor.TextSecondary,
            size = 22.dp,
        )
        Spacer(modifier = Modifier.width(PmSpace.s4))
        Text(
            text = title,
            style = PmType.Body.copy(
                color = if (selected) PmColor.AccentBase else PmColor.TextPrimary,
            ),
            modifier = Modifier.weight(1f),
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
        PmIcon(
            resId = R.drawable.ic_pm_right,
            contentDescription = null,
            tint = PmColor.TextSecondary,
            size = 18.dp,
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
                .padding(horizontal = if (showBack) (gutter - 8.dp).coerceAtLeast(8.dp) else gutter),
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

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun FullSubscriptionsPage(
    uiState: ClientUiState,
    actions: SettingsActions,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val subs = uiState.subscriptionsState
    var showAddForm by remember { mutableStateOf(false) }
    var url by remember { mutableStateOf("") }
    var name by remember { mutableStateOf("") }
    var autoUpdate by remember { mutableStateOf(true) }
    var intervalHours by remember { mutableStateOf(24) }
    var urlError by remember { mutableStateOf(false) }
    var addStartedAfter by remember { mutableStateOf<Long?>(null) }
    var confirmingId by remember { mutableStateOf<String?>(null) }
    var deleteProfiles by remember { mutableStateOf(false) }
    var expandedIds by remember { mutableStateOf(setOf<String>()) }

    val addAck = uiState.persistAckFor("subscription:add")
    val adding = subs.adding || addStartedAfter != null
    LaunchedEffect(addAck, addStartedAfter) {
        val requested = addStartedAfter
        if (requested != null && addAck != null && addAck.seq > requested) {
            // The store can retain a registered source even if its first sync failed.
            // Only the operation's own persistence receipt confirms registration.
            if (addAck.ok) {
                url = ""
                name = ""
                urlError = false
                showAddForm = false
            }
            addStartedAfter = null
        }
    }
    LaunchedEffect(confirmingId, deleteProfiles) {
        if (confirmingId != null) {
            delay(5_000L)
            confirmingId = null
            deleteProfiles = false
        }
    }

    val submit: () -> Unit = submit@{
        if (subs.adding || addStartedAfter != null) return@submit
        val trimmed = url.trim()
        if (!trimmed.lowercase(Locale.ROOT).startsWith("https://") || trimmed.length <= "https://".length) {
            urlError = true
        } else {
            urlError = false
            addStartedAfter = uiState.persistAckFor("subscription:add")?.seq ?: 0L
            actions.onAddSubscription(name.trim(), trimmed, autoUpdate, intervalHours)
        }
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s3, bottom = PmSpace.s8),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            PmPrimaryButton(
                label = stringResource(if (showAddForm) R.string.action_cancel else R.string.sub_add_button),
                iconRes = if (showAddForm) R.drawable.ic_pm_close else R.drawable.ic_pm_add,
                modifier = Modifier.testTag("subscriptions_add_toggle"),
                enabled = !adding,
                onClick = {
                    showAddForm = !showAddForm
                    urlError = false
                },
            )
            if (subs.items.isNotEmpty()) {
                PmGhostButton(
                    label = stringResource(if (subs.updatingAll) R.string.sub_updating else R.string.sub_update_all),
                    enabled = !subs.updatingAll,
                    onClick = actions.onUpdateAllSubscriptions,
                )
            }
        }

        PmDisclosure(showAddForm) {
            PmPanelCard {
                Text(text = stringResource(R.string.sub_add_section), style = PmType.Overline)
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmTextInput(
                    value = url,
                    enabled = !adding,
                    modifier = Modifier.testTag("subscription_add_url"),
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
                    enabled = !adding,
                    modifier = Modifier.testTag("subscription_add_name"),
                    onValueChange = { name = it },
                    placeholder = stringResource(R.string.sub_name_placeholder),
                    imeAction = ImeAction.Done,
                    onImeAction = submit,
                )
                PmToggleRow(
                    title = stringResource(R.string.sub_auto_update),
                    checked = autoUpdate,
                    enabled = !adding,
                    onCheckedChange = { autoUpdate = it },
                )
                if (autoUpdate) {
                    PmSegmentedTrack(
                        options = MORE_SUB_INTERVALS.map { stringResource(R.string.sub_interval_hours, it) },
                        selectedIndex = MORE_SUB_INTERVALS.indexOf(intervalHours).coerceAtLeast(0),
                        enabled = !adding,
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
                    label = stringResource(if (adding) R.string.sub_adding else R.string.action_add),
                    enabled = url.isNotBlank() && !adding,
                    modifier = Modifier.testTag("subscription_add_submit"),
                    onClick = submit,
                    fillWidth = true,
                )
            }
        }

        // Sync diff summary card (Added / Updated / Removed server names).
        val diff = subs.lastSyncDiff
        if (diff != null && (diff.added > 0 || diff.updated > 0 || diff.removed > 0)) {
            PmPanelCard(backgroundColor = PmColor.SurfaceS2, padding = PmSpace.s4) {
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

        if (subs.items.isEmpty()) {
            Text(text = stringResource(R.string.sub_empty), style = PmType.Caption)
        } else {
            subs.items.forEach { sub ->
                val profileCount = uiState.profiles.count { it.subscriptionId == sub.id }
                SubscriptionCardItem(
                    sub = sub,
                    profileCount = profileCount,
                    updating = subs.updatingAll || sub.id in subs.updatingIds,
                    expanded = sub.id in expandedIds,
                    confirmingDelete = confirmingId == sub.id,
                    deleteProfiles = deleteProfiles,
                    onToggleExpanded = {
                        expandedIds = if (sub.id in expandedIds) expandedIds - sub.id else expandedIds + sub.id
                    },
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
    expanded: Boolean,
    confirmingDelete: Boolean,
    deleteProfiles: Boolean,
    onToggleExpanded: () -> Unit,
    onDeleteProfilesChange: (Boolean) -> Unit,
    onToggleAutoUpdate: (Boolean) -> Unit,
    onUpdateNow: () -> Unit,
    onRequestDelete: () -> Unit,
    onCancelDelete: () -> Unit,
    onConfirmDelete: () -> Unit,
) {
    val displayName = sub.name.ifEmpty { "—" }
    val hasError = sub.lastError.isNotEmpty()
    PmPanelCard(padding = PmSpace.s4) {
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
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        role = Role.Button,
                        onClick = onToggleExpanded,
                    ),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PmStatusDot(
                    kind = when {
                        hasError -> DotKind.DANGER
                        sub.lastUpdated.isEmpty() -> DotKind.UNKNOWN
                        else -> DotKind.OK
                    },
                    size = 8.dp,
                )
                Spacer(modifier = Modifier.width(PmSpace.s3))
                Column(modifier = Modifier.weight(1f)) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    ) {
                        Text(
                            text = displayName,
                            style = PmType.SectionSmall,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        if (hasError) {
                            PmStatusWord(kind = DotKind.DANGER, text = stringResource(R.string.sub_error_badge))
                        }
                    }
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
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (updating) {
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = stringResource(R.string.sub_updating),
                            style = PmType.CaptionSmall.copy(color = PmColor.AccentBase),
                        )
                    }
                }
                Spacer(modifier = Modifier.width(PmSpace.s2))
                PmExpandChevron(
                    expanded = expanded,
                    contentDescription = null,
                    tint = PmColor.AccentBase,
                    size = 18.dp,
                )
            }
            if (hasError) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(
                    text = UiFormat.redactUrls(Formatters.sanitizeText(sub.lastError)),
                    style = PmType.Caption.copy(color = PmColor.LevelError),
                )
            }
            PmDisclosure(expanded) {
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmHairlineDivider()
                Spacer(modifier = Modifier.height(PmSpace.s3))
                sub.usageFraction?.let { frac ->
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
                    if (sub.usageFraction != null) Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = "${stringResource(R.string.sub_upload, Formatters.formatBytesInline(sub.uploadBytes))} · ${
                            stringResource(R.string.sub_download, Formatters.formatBytesInline(sub.downloadBytes))
                        }",
                        style = PmType.MonoSmall,
                    )
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmToggle(checked = sub.autoUpdate, onCheckedChange = onToggleAutoUpdate)
                    Spacer(modifier = Modifier.width(PmSpace.s2))
                    Text(
                        text = stringResource(R.string.sub_auto_update),
                        style = PmType.LabelSmall,
                    )
                }
                Spacer(modifier = Modifier.height(PmSpace.s2))
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    PmOutlineButton(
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
    var serversExpanded by remember { mutableStateOf(false) }
    var showReport by remember { mutableStateOf(false) }
    var showExport by remember { mutableStateOf(false) }
    val hasServers = profile != null && profile.serverCount > 0
    val selectedIdx = diag.selectedServerIndex.takeIf { idx ->
        profile != null && idx in 0 until profile.serverCount
    } ?: 0
    val selectedServerName = profile?.let { p ->
        p.serverNames.getOrElse(selectedIdx) { stringResource(R.string.diag_server_fallback, selectedIdx + 1) }
    }.orEmpty()

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s3, bottom = PmSpace.s8),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        PmPanelCard {
            if (diag.diagnoseRunning) {
                // Status is shown in its own block; Cancel is a separate action.
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    PmStatusDot(
                        kind = if (diag.diagnoseCancelling) DotKind.WARNING else DotKind.DIM_CREAM,
                        size = 8.dp,
                    )
                    Spacer(modifier = Modifier.width(PmSpace.s3))
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = stringResource(
                                if (diag.diagnoseCancelling) R.string.diag_cancelling else R.string.diag_running
                            ),
                            style = PmType.SectionSmall.copy(color = PmColor.TextPrimary),
                        )
                        if (diag.diagnoseTotal > 0) {
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = stringResource(
                                    R.string.diag_step_progress,
                                    diag.diagnoseStep.coerceIn(0, diag.diagnoseTotal),
                                    diag.diagnoseTotal,
                                ),
                                style = PmType.MonoSmall,
                            )
                        }
                    }
                }
                if (diag.diagnoseStepLabel.isNotBlank()) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = diag.diagnoseStepLabel,
                        style = PmType.MonoSmall.copy(color = PmColor.TextPrimary),
                    )
                }
                Spacer(modifier = Modifier.height(PmSpace.s3))
                val frac = if (diag.diagnoseTotal > 0) {
                    (diag.diagnoseStep.toFloat() / diag.diagnoseTotal.toFloat()).coerceIn(0f, 1f)
                } else {
                    0f
                }
                PmProgressBar(progress = frac)
                Spacer(modifier = Modifier.height(PmSpace.s4))
                PmSecondaryButton(
                    label = stringResource(R.string.action_cancel),
                    enabled = !diag.diagnoseCancelling,
                    onClick = actions.onRunOrCancelDiagnose,
                    fillWidth = true,
                )
            } else {
                PmPrimaryButton(
                    label = stringResource(R.string.diag_run),
                    enabled = hasServers,
                    onClick = actions.onRunOrCancelDiagnose,
                    fillWidth = true,
                )
                if (!hasServers) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(text = stringResource(R.string.diag_no_profile), style = PmType.Caption)
                }
            }

            val result = diag.diagnoseResult
            if (!diag.diagnoseRunning && result != null) {
                Spacer(modifier = Modifier.height(PmSpace.s4))
                PmHairlineDivider()
                Spacer(modifier = Modifier.height(PmSpace.s4))
                Text(text = stringResource(R.string.diag_result_title), style = PmType.Overline)
                Spacer(modifier = Modifier.height(PmSpace.s3))
                val resultWord = when {
                    result.cancelled -> stringResource(R.string.diag_result_cancelled)
                    result.connected -> stringResource(R.string.diag_result_pass)
                    else -> stringResource(R.string.diag_result_fail)
                }
                val resultColor = when {
                    result.cancelled -> PmColor.LevelWarn
                    result.connected -> PmColor.LevelInfo
                    else -> PmColor.LevelError
                }
                val resultDot = when {
                    result.cancelled -> DotKind.WARNING
                    result.connected -> DotKind.OK
                    else -> DotKind.DANGER
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PmStatusDot(kind = resultDot, size = 8.dp)
                    Spacer(modifier = Modifier.width(PmSpace.s3))
                    Text(
                        text = resultWord,
                        style = PmType.SectionSmall.copy(color = resultColor),
                    )
                }
                if (result.serverName.isNotBlank()) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = "${stringResource(R.string.diag_result_server)}: ${
                            UiFormat.redactUrls(Formatters.sanitizeText(result.serverName))
                        }",
                        style = PmType.BodySmall,
                    )
                }
                if (result.connected) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = "${stringResource(R.string.diag_result_handshake)}: ${
                            Formatters.formatLatency(result.handshakeMs)
                        }",
                        style = PmType.MonoSmall,
                    )
                    if (result.throughputMibS > 0.0) {
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = "${stringResource(R.string.diag_result_throughput)}: ${
                                String.format(Locale.US, "%.1f", result.throughputMibS)
                            } MiB/s",
                            style = PmType.MonoSmall,
                        )
                    }
                    if (result.udpSent > 0) {
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        val rttText = if (result.udpRttMs > 0L) " · ${result.udpRttMs} ms" else ""
                        Text(
                            text = "${stringResource(R.string.diag_result_udp)}: ${result.udpAnswered}/${result.udpSent}$rttText",
                            style = PmType.MonoSmall,
                        )
                    } else if (result.report.contains("use the TCP tunnel", ignoreCase = true)) {
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = "${stringResource(R.string.diag_result_udp)}: ${
                                stringResource(R.string.diag_result_udp_tunnel)
                            }",
                            style = PmType.MonoSmall,
                        )
                    }
                }
                if (result.cut) {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = stringResource(
                            R.string.diag_result_cut,
                            Formatters.formatBytesInline(result.cutDownload),
                            Formatters.formatBytesInline(result.cutUpload),
                        ),
                        style = PmType.Caption.copy(color = PmColor.LevelWarn),
                    )
                }
                if (result.error.isNotBlank() && !result.cancelled) {
                    val safeError = localizedDiagError(result.error)
                    if (safeError.isNotBlank()) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        Text(
                            text = "${stringResource(R.string.diag_result_error)}: $safeError",
                            style = PmType.Caption.copy(color = PmColor.LevelError),
                        )
                    }
                }
            }
        }

        if (profile != null && profile.serverCount > 0) {
            PmPanelCard(padding = PmSpace.s4) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            role = Role.Button,
                            onClick = { serversExpanded = !serversExpanded },
                        )
                        .testTag("diag_servers_toggle"),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = selectedServerName,
                            style = PmType.Body,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = "${stringResource(R.string.diag_servers)} · ${profile.serverCount}",
                            style = PmType.CaptionSmall,
                        )
                    }
                    PmExpandChevron(
                        expanded = serversExpanded,
                        contentDescription = null,
                        tint = PmColor.AccentBase,
                        size = 18.dp,
                    )
                }
                PmDisclosure(serversExpanded) {
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    PmHairlineDivider()
                    Spacer(modifier = Modifier.height(PmSpace.s2))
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
                        if (!isProbing && probeRes != null && !probeRes.reachable && probeRes.error.isNotBlank()) {
                            val safeProbeError = localizedDiagError(probeRes.error)
                            if (safeProbeError.isNotBlank()) {
                                Text(
                                    text = safeProbeError,
                                    style = PmType.CaptionSmall.copy(color = PmColor.LevelError),
                                    modifier = Modifier.padding(start = 48.dp, bottom = PmSpace.s2),
                                )
                            }
                        }
                        if (idx < profile.serverCount - 1) PmHairlineDivider()
                    }
                }
            }
        }

        val stagesText = diag.diagnoseStages.joinToString("\n")
        val reportText = when {
            diag.diagnoseRunning && stagesText.isNotEmpty() -> stagesText
            diag.diagnoseReport.isNotEmpty() -> diag.diagnoseReport
            diag.diagnoseRunning -> ""
            else -> buildString {
                appendLine("client     ${uiState.versionLabel} · android/${uiState.abiLabel}")
                if (uiState.snapshot.sessionId > 0L) appendLine("session    ${uiState.snapshot.sessionId}")
                append("status     ${stringResource(R.string.diag_report_ready)}")
            }
        }
        if (diag.diagnoseRunning || diag.diagnoseResult != null || diag.diagnoseReport.isNotEmpty()) {
            PmPanelCard(padding = PmSpace.s4) {
                val reportToggleText = if (diag.diagnoseRunning) {
                    stringResource(R.string.diag_stages_title)
                } else {
                    stringResource(if (showReport) R.string.diag_report_hide else R.string.diag_report_show)
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            role = Role.Button,
                            onClick = { showReport = !showReport },
                        )
                        .testTag("diag_report_toggle"),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = reportToggleText,
                        style = PmType.Body,
                        modifier = Modifier.weight(1f),
                    )
                    PmExpandChevron(
                        expanded = showReport,
                        contentDescription = null,
                        tint = PmColor.AccentBase,
                        size = 18.dp,
                    )
                }
                PmDisclosure(showReport) {
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    if (reportText.isNotEmpty()) {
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
                                        val t = line.trimEnd()
                                        val color = when {
                                            t.contains("FAILED") || t.endsWith("FAIL") || t.contains(": CUT") ->
                                                reportColors.levelError
                                            t.endsWith("CANCELLED") ->
                                                reportColors.levelWarn
                                            t.contains(": ok") || t.endsWith("PASS") ->
                                                reportColors.statusOk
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
                    } else {
                        Text(text = stringResource(R.string.diag_waiting), style = PmType.Caption)
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                    }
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

        // Compact disclosure for export/share/log actions; no button wall on first open.
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    role = Role.Button,
                    onClick = { showExport = !showExport },
                )
                .testTag("diag_export_toggle"),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(vertical = PmSpace.s2),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = stringResource(R.string.diag_export_toggle),
                    style = PmType.Body,
                    modifier = Modifier.weight(1f),
                )
                PmExpandChevron(
                    expanded = showExport,
                    contentDescription = null,
                    tint = PmColor.AccentBase,
                    size = 18.dp,
                )
            }
            PmDisclosure(showExport) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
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
    }
}

@Composable
private fun SettingsSectionCard(
    title: String,
    summary: String,
    expanded: Boolean,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
    summaryColor: Color = PmColor.TextSecondary,
    content: @Composable ColumnScope.() -> Unit,
) {
    PmPanelCard(modifier = modifier, padding = PmSpace.s4) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    role = Role.Button,
                    onClick = onToggle,
                ),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(text = title, style = PmType.SectionSmall)
                if (summary.isNotBlank()) {
                    Spacer(modifier = Modifier.height(PmSpace.s1))
                    Text(
                        text = summary,
                        style = PmType.Caption.copy(color = summaryColor),
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            Spacer(modifier = Modifier.width(PmSpace.s2))
            PmExpandChevron(
                expanded = expanded,
                tint = PmColor.AccentBase,
                size = 18.dp,
            )
        }
        PmAnimatedExpand(visible = expanded) {
            Column(modifier = Modifier.fillMaxWidth()) {
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmHairlineDivider()
                Spacer(modifier = Modifier.height(PmSpace.s3))
                content()
            }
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
    var mtuInput by remember { mutableStateOf(settings.mtu.toString()) }
    var mtuEdited by remember { mutableStateOf(false) }
    val parsedMtu = MtuRules.parseInput(mtuInput)
    val mtuValid = parsedMtu != null && MtuRules.isValid(parsedMtu)
    val mtuError = mtuInput.isNotBlank() && !mtuValid
    val mtuChanged = mtuValid && parsedMtu != settings.mtu
    val mtuDirty = mtuInput != settings.mtu.toString()
    val mtuSaveSession = rememberSaveCommitSession(
        key = "mtu",
        dirty = mtuDirty,
        fingerprint = mtuInput,
        ack = uiState.persistAckFor(SaveCommitLogic.CHANNEL_MTU),
        channel = SaveCommitLogic.CHANNEL_MTU,
    )
    LaunchedEffect(settings.mtu, mtuSaveSession.saving, mtuEdited, mtuInput) {
        if (SaveCommitLogic.shouldAdoptPersistedMtu(mtuEdited, mtuSaveSession.saving) &&
            !SaveCommitLogic.mtuDraftMatchesPersisted(mtuInput, settings.mtu)
        ) {
            mtuInput = settings.mtu.toString()
        } else if (!mtuSaveSession.saving &&
            mtuEdited &&
            SaveCommitLogic.mtuDraftMatchesPersisted(mtuInput, settings.mtu)
        ) {
            mtuEdited = false
        }
    }
    val saveMtu: () -> Unit = {
        if (mtuChanged && parsedMtu != null && mtuSaveSession.begin(mtuInput)) {
            actions.onSetMtu(parsedMtu)
        }
    }
    var expandedSection by remember { mutableStateOf<SettingsSection?>(null) }

    val languageLabel = stringResource(
        when (MORE_LANGUAGE_CODES.getOrElse(
            MORE_LANGUAGE_CODES.indexOf(settings.language.lowercase(Locale.ROOT)).coerceAtLeast(0)
        ) { "auto" }) {
            "en" -> R.string.language_english
            "ru" -> R.string.language_russian
            else -> R.string.language_auto
        }
    )
    val themeLabel = stringResource(
        if (normalizeThemeId(settings.theme) == THEME_LIGHT) R.string.theme_light else R.string.theme_dark
    )
    val networkSummary = buildString {
        append(stringResource(R.string.setting_mtu_title))
        append(": ")
        append(if (mtuError) mtuInput else settings.mtu.toString())
        if (killSwitchActive) {
            append(" · ")
            append(stringResource(R.string.kill_switch_engaged))
        }
        if (!uiState.vpnPermissionGranted) {
            append(" · ")
            append(stringResource(R.string.action_allow_vpn))
        }
    }
    val networkSummaryColor = when {
        mtuError || killSwitchActive -> PmColor.LevelError
        !uiState.vpnPermissionGranted -> PmColor.LevelWarn
        else -> PmColor.TextSecondary
    }
    val updatesSummary = when {
        update.error.isNotEmpty() -> stringResource(R.string.update_error, update.error)
        update.phase == UpdatePhase.UPDATE_AVAILABLE && update.release != null ->
            stringResource(R.string.update_available_title, update.release.version)
        update.phase == UpdatePhase.CHECKING -> stringResource(R.string.update_checking)
        update.phase == UpdatePhase.UP_TO_DATE -> stringResource(R.string.update_up_to_date)
        else -> "${stringResource(R.string.sub_auto_update)}: ${
            stringResource(if (settings.autoUpdateCheck) R.string.state_enabled else R.string.state_disabled)
        }"
    }
    val aboutSummary = buildString {
        append(uiState.versionLabel)
        append(" · ")
        append(uiState.abiLabel)
        if (uiState.snapshot.inMemoryOnly) {
            append(" · ")
            append(stringResource(R.string.health_memory_only))
        }
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s3, bottom = PmSpace.s8),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        // 1. General
        SettingsSectionCard(
            title = stringResource(R.string.settings_tab_general),
            summary = languageLabel,
            expanded = expandedSection == SettingsSection.GENERAL,
            onToggle = {
                expandedSection = if (expandedSection == SettingsSection.GENERAL) null else SettingsSection.GENERAL
            },
            modifier = Modifier.testTag("settings_section_general"),
        ) {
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
                caption = stringResource(R.string.setting_start_on_boot_help),
                checked = settings.startOnBoot,
                onCheckedChange = actions.onSetStartOnBoot,
            )
            PmHairlineDivider()
            PmToggleRow(
                title = stringResource(R.string.setting_auto_connect),
                caption = stringResource(R.string.setting_auto_connect_help),
                checked = settings.autoConnect,
                onCheckedChange = actions.onSetAutoConnect,
            )
        }

        // 2. Appearance & Layout
        SettingsSectionCard(
            title = stringResource(R.string.settings_appearance),
            summary = themeLabel,
            expanded = expandedSection == SettingsSection.APPEARANCE,
            onToggle = {
                expandedSection = if (expandedSection == SettingsSection.APPEARANCE) null else SettingsSection.APPEARANCE
            },
            modifier = Modifier.testTag("settings_section_appearance"),
        ) {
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
        SettingsSectionCard(
            title = stringResource(R.string.settings_tab_network),
            summary = networkSummary,
            summaryColor = networkSummaryColor,
            expanded = expandedSection == SettingsSection.NETWORK,
            onToggle = {
                expandedSection = if (expandedSection == SettingsSection.NETWORK) null else SettingsSection.NETWORK
            },
            modifier = Modifier.testTag("settings_section_network"),
        ) {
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
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = PmSpace.s3),
            ) {
                Text(
                    text = stringResource(R.string.setting_mtu_title),
                    style = PmType.Body,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
                PmTextInput(
                    value = mtuInput,
                    onValueChange = { raw ->
                        mtuEdited = true
                        mtuInput = raw.filter { it.isDigit() }
                    },
                    placeholder = MtuRules.DEFAULT.toString(),
                    isError = mtuError,
                    mono = true,
                    keyboardType = KeyboardType.Number,
                    imeAction = ImeAction.Done,
                    onImeAction = saveMtu,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(
                    text = if (mtuError) {
                        stringResource(R.string.setting_mtu_invalid, MtuRules.MIN, MtuRules.MAX)
                    } else {
                        stringResource(
                            if (uiState.isSessionActive) R.string.setting_mtu_active_caption else R.string.setting_mtu_caption,
                            MtuRules.MIN,
                            MtuRules.MAX,
                        )
                    },
                    style = PmType.Caption.copy(
                        color = if (mtuError) PmColor.LevelError else PmColor.TextSecondary,
                    ),
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                SaveCommitSecondaryButton(
                    dirty = mtuDirty,
                    saving = mtuSaveSession.saving,
                    canSubmit = mtuChanged,
                    onSave = saveMtu,
                    modifier = Modifier.testTag("mtu_save"),
                )
            }
            PmHairlineDivider()
            if (uiState.vpnPermissionGranted) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = PmSize.ProfileRowHeight)
                        .padding(vertical = PmSpace.s3),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = stringResource(R.string.setting_vpn_permission),
                            style = PmType.Body,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = stringResource(R.string.setting_vpn_permission_granted),
                            style = PmType.Caption,
                        )
                    }
                    Spacer(modifier = Modifier.width(PmSpace.s3))
                    PmStatusWord(
                        kind = DotKind.OK,
                        text = stringResource(R.string.setting_vpn_permission_allowed),
                    )
                }
            } else {
                PmActionRow(
                    title = stringResource(R.string.setting_vpn_permission),
                    caption = stringResource(R.string.setting_vpn_permission_missing),
                    actionLabel = stringResource(R.string.action_allow_vpn),
                    onClick = actions.onRequestVpnPermission,
                )
            }
            PmHairlineDivider()
            PmActionRow(
                title = stringResource(R.string.setting_system_vpn),
                caption = stringResource(R.string.setting_system_vpn_caption),
                actionLabel = stringResource(R.string.action_open),
                onClick = actions.onOpenSystemVpnSettings,
            )
        }

        // 4. Updates
        SettingsSectionCard(
            title = stringResource(R.string.settings_tab_updates),
            summary = updatesSummary,
            summaryColor = if (update.error.isNotEmpty()) PmColor.LevelError else PmColor.TextSecondary,
            expanded = expandedSection == SettingsSection.UPDATES,
            onToggle = {
                expandedSection = if (expandedSection == SettingsSection.UPDATES) null else SettingsSection.UPDATES
            },
            modifier = Modifier.testTag("settings_section_updates"),
        ) {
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
            when (update.phase) {
                UpdatePhase.UPDATE_AVAILABLE -> {
                    if (release != null) {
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
                        val skipped = UpdateNoticePolicy.sameVersion(release.version, settings.skippedVersion)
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
                            if (skipped) {
                                Text(
                                    text = stringResource(R.string.update_skipped),
                                    style = PmType.Caption,
                                    modifier = Modifier.padding(vertical = PmSpace.s3),
                                )
                            } else {
                                PmGhostButton(
                                    label = stringResource(R.string.update_skip),
                                    onClick = { actions.onSkipUpdateVersion(release.version) },
                                )
                            }
                        }
                    }
                }
                UpdatePhase.CHECKING -> {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(text = stringResource(R.string.update_checking), style = PmType.Caption)
                }
                UpdatePhase.UP_TO_DATE -> {
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(text = stringResource(R.string.update_up_to_date), style = PmType.Caption)
                }
                UpdatePhase.FAILED, UpdatePhase.IDLE -> Unit
            }
            if (update.error.isNotEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(
                    text = stringResource(R.string.update_error, update.error),
                    style = PmType.Caption.copy(color = PmColor.LevelError),
                )
            }
        }

        // 5. About (B3: version, ABI, and storage status live here, NEVER on Overview!).
        SettingsSectionCard(
            title = stringResource(R.string.settings_about),
            summary = aboutSummary,
            summaryColor = if (uiState.snapshot.inMemoryOnly) PmColor.LevelWarn else PmColor.TextSecondary,
            expanded = expandedSection == SettingsSection.ABOUT,
            onToggle = {
                expandedSection = if (expandedSection == SettingsSection.ABOUT) null else SettingsSection.ABOUT
            },
            modifier = Modifier.testTag("settings_section_about"),
        ) {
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
