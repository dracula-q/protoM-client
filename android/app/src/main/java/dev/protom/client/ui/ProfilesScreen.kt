package dev.protom.client.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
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
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.ServerLibraryItemUi
import kotlinx.coroutines.delay

data class ProfilesScreenCallbacks(
    val onSelectProfile: (String) -> Unit,
    val onLoadProfileDetail: (String) -> Unit,
    val onSaveProfileDetail: (ProfileDetailUi) -> Unit,
    val onRenameProfile: (String, String) -> Unit,
    val onDuplicateProfile: (String, String) -> Unit,
    val onDeleteProfile: (String) -> Unit,
    val onOpenRulesForProfile: (String) -> Unit,
    val onOpenAddServer: () -> Unit,
    val onReconnectNow: () -> Unit,
)

/**
 * Profiles management & editor screen matching design-handoff/layout/android-profile.png.
 * Sequential list/editor on phone; side-by-side list + editor on wide screens (>= 600dp).
 */
@Composable
fun ProfilesScreen(
    uiState: ClientUiState,
    callbacks: ProfilesScreenCallbacks,
    isWide: Boolean,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
) {
    var selectedEditId by remember {
        mutableStateOf(
            uiState.editingProfileDetail?.id?.takeIf { id -> uiState.profiles.any { it.id == id } }
                ?: uiState.activeProfile?.id
                ?: uiState.profiles.firstOrNull()?.id
                ?: ""
        )
    }
    var creatingNew by remember { mutableStateOf(false) }

    // Keep the user's chosen profile across metadata refreshes; only repair the
    // selection when that profile has disappeared or the list was initially empty.
    LaunchedEffect(uiState.profiles, uiState.activeProfileId, creatingNew) {
        if (!creatingNew && uiState.profiles.none { it.id == selectedEditId }) {
            selectedEditId = uiState.activeProfile?.id
                ?: uiState.profiles.firstOrNull()?.id
                ?: ""
        }
    }

    // Hardware/system Back while composing a new profile returns to the list
    // instead of leaving the Profiles section and silently dropping the draft.
    BackHandler(enabled = creatingNew) {
        creatingNew = false
    }

    LaunchedEffect(selectedEditId, creatingNew) {
        if (!creatingNew && selectedEditId.isNotEmpty()) {
            callbacks.onLoadProfileDetail(selectedEditId)
        }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(PmColor.BgBase)
            .imePadding(),
    ) {
        // Header: "Профили" + "+" icon matching android-profile.png.
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(PmSize.TopBarHeight)
                .padding(start = gutter, end = (gutter - 8.dp).coerceAtLeast(8.dp)),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.profiles_title),
                style = PmType.PageTitle,
                modifier = Modifier
                    .weight(1f)
                    .semantics { heading() },
            )
            PmIconButton(
                iconRes = R.drawable.ic_pm_add,
                contentDescription = stringResource(R.string.profile_create),
                onClick = { creatingNew = true },
                iconSize = 24.dp,
            )
        }

        if (uiState.profiles.isEmpty() && !creatingNew) {
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(horizontal = gutter, vertical = PmSpace.s7),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
            ) {
                Text(text = stringResource(R.string.profiles_empty), style = PmType.Body)
                PmPrimaryButton(
                    label = stringResource(R.string.connect_import_profile),
                    iconRes = R.drawable.ic_pm_add,
                    onClick = callbacks.onOpenAddServer,
                )
            }
            return
        }

        if (isWide) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(horizontal = gutter, vertical = PmSpace.s3),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s5),
            ) {
                // Left pane: profile list.
                Column(
                    modifier = Modifier
                        .weight(0.38f)
                        .verticalScroll(rememberScrollState()),
                ) {
                    uiState.profiles.forEachIndexed { idx, p ->
                        val isRunning = uiState.isSessionActive && uiState.snapshot.profileId == p.id
                        val selected = !creatingNew && p.id == selectedEditId
                        ProfileListRow(
                            profile = p,
                            selected = selected,
                            isRunning = isRunning,
                            onClick = {
                                creatingNew = false
                                selectedEditId = p.id
                            },
                        )
                        if (idx < uiState.profiles.lastIndex) PmHairlineDivider()
                    }
                }
                // Right pane: editor.
                Column(
                    modifier = Modifier
                        .weight(0.62f)
                        .verticalScroll(rememberScrollState())
                        .padding(bottom = PmSpace.s7),
                ) {
                    ProfileEditorBody(
                        uiState = uiState,
                        selectedId = selectedEditId,
                        creatingNew = creatingNew,
                        showSelectorDropdown = false,
                        onSelectEditId = {
                            creatingNew = false
                            selectedEditId = it
                        },
                        onCancelCreate = { creatingNew = false },
                        callbacks = callbacks,
                    )
                }
            }
        } else {
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = gutter)
                    .padding(top = PmSpace.s3, bottom = PmSpace.s7),
            ) {
                ProfileEditorBody(
                    uiState = uiState,
                    selectedId = selectedEditId,
                    creatingNew = creatingNew,
                    showSelectorDropdown = true,
                    onSelectEditId = {
                        creatingNew = false
                        selectedEditId = it
                    },
                    onCancelCreate = { creatingNew = false },
                    callbacks = callbacks,
                )
            }
        }
    }
}

@Composable
private fun ProfileListRow(
    profile: ProfileMetaUi,
    selected: Boolean,
    isRunning: Boolean,
    onClick: () -> Unit,
) {
    val shape = RoundedCornerShape(PmRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.ProfileRowHeight)
            .clip(shape)
            .background(if (selected) PmColor.SurfaceS3 else PmColor.BgBase)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = PmSpace.s4, vertical = PmSpace.s3),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PmStatusDot(kind = if (isRunning) DotKind.OK else DotKind.UNKNOWN, size = 6.dp)
        Spacer(modifier = Modifier.width(PmSpace.s3))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = profile.name,
                style = PmType.Body.copy(color = if (selected) PmColor.AccentBase else PmColor.TextPrimary),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = "${serversLabel(profile.serverCount)} · ${balanceModeLabel(profile.balanceMode)}",
                style = PmType.CaptionSmall,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProfileEditorBody(
    uiState: ClientUiState,
    selectedId: String,
    creatingNew: Boolean,
    showSelectorDropdown: Boolean,
    onSelectEditId: (String) -> Unit,
    onCancelCreate: () -> Unit,
    callbacks: ProfilesScreenCallbacks,
) {
    val meta = uiState.profiles.firstOrNull { it.id == selectedId }
    val loadedDetail = uiState.editingProfileDetail?.takeIf { it.id == selectedId }
    val isRunningThis = !creatingNew && uiState.isSessionActive && uiState.snapshot.profileId == selectedId

    val sourceName = loadedDetail?.name ?: meta?.name ?: ""
    val sourceBalanceMode = loadedDetail?.balanceMode ?: meta?.balanceMode ?: "single"
    val sourceActiveCount = loadedDetail?.activeCount ?: meta?.activeCount ?: 0
    val sourceFailover = loadedDetail?.failover ?: meta?.failover ?: true
    val sourceServerIds = loadedDetail?.serverIds?.ifEmpty { null } ?: meta?.serverIds ?: emptyList()
    val sourceServerNames = loadedDetail?.serverNames?.ifEmpty { null } ?: meta?.serverNames ?: emptyList()
    val sourceRuleSetIds = loadedDetail?.ruleSetIds ?: meta?.ruleSetIds ?: emptyList()

    var nameDraft by remember(selectedId, creatingNew) {
        mutableStateOf(if (creatingNew) "" else sourceName)
    }
    var nameEdited by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var balanceMode by remember(selectedId, creatingNew) {
        mutableStateOf(if (creatingNew) "single" else sourceBalanceMode)
    }
    var balanceEdited by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var activeCount by remember(selectedId, creatingNew) {
        mutableIntStateOf(if (creatingNew) 0 else sourceActiveCount)
    }
    var activeCountEdited by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var failover by remember(selectedId, creatingNew) {
        mutableStateOf(if (creatingNew) true else sourceFailover)
    }
    var failoverEdited by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var serverIds by remember(selectedId, creatingNew) {
        mutableStateOf(if (creatingNew) emptyList() else sourceServerIds)
    }
    var serverNames by remember(selectedId, creatingNew) {
        mutableStateOf(if (creatingNew) emptyList() else sourceServerNames)
    }
    var serversEdited by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var ruleSetIds by remember(selectedId, creatingNew) {
        mutableStateOf(if (creatingNew) emptyList() else sourceRuleSetIds)
    }
    var ruleSetEdited by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var showAddServerMenu by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var confirmingDelete by remember(selectedId, creatingNew) { mutableStateOf(false) }

    // Detail arrives asynchronously after metadata. Refresh only fields the user
    // has not edited so manual edits and an explicit empty server draft survive.
    LaunchedEffect(selectedId, creatingNew, loadedDetail, meta) {
        if (creatingNew) return@LaunchedEffect
        if (!nameEdited) nameDraft = sourceName
        if (!balanceEdited) balanceMode = sourceBalanceMode
        if (!activeCountEdited) activeCount = sourceActiveCount
        if (!failoverEdited) failover = sourceFailover
        if (!serversEdited) {
            serverIds = sourceServerIds
            serverNames = sourceServerNames
        }
        if (!ruleSetEdited) ruleSetIds = sourceRuleSetIds
    }

    LaunchedEffect(confirmingDelete) {
        if (confirmingDelete) {
            delay(5_000L)
            confirmingDelete = false
        }
    }

    if (showSelectorDropdown && !creatingNew && uiState.profiles.isNotEmpty()) {
        PmDropdownField(
            label = stringResource(R.string.profile_editing_label),
            selectedText = meta?.name ?: uiState.profiles.first().name,
            options = uiState.profiles.map { it.name },
            onSelect = { idx -> onSelectEditId(uiState.profiles[idx].id) },
        )
        Spacer(modifier = Modifier.height(PmSpace.s3))
    }

    // Profile name input + quick Duplicate / Delete / Set active row.
    Text(
        text = stringResource(if (creatingNew) R.string.profile_new_name else R.string.profile_name_label),
        style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
    )
    Spacer(modifier = Modifier.height(PmSpace.s2))
    PmTextInput(
        value = nameDraft,
        onValueChange = {
            nameEdited = true
            nameDraft = it
        },
        placeholder = stringResource(R.string.profile_name_placeholder),
    )

    if (!creatingNew && meta != null) {
        Spacer(modifier = Modifier.height(PmSpace.s2))
        if (confirmingDelete) {
            Column(modifier = Modifier.fillMaxWidth()) {
                Text(
                    text = stringResource(R.string.profile_delete_confirm, meta.name),
                    style = PmType.Caption,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    PmGhostButton(label = stringResource(R.string.action_cancel), onClick = { confirmingDelete = false })
                    PmDestructiveButton(
                        label = stringResource(R.string.action_delete),
                        onClick = {
                            confirmingDelete = false
                            callbacks.onDeleteProfile(meta.id)
                        },
                    )
                }
            }
        } else {
            FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                if (meta.id != uiState.activeProfileId) {
                    PmGhostButton(
                        label = stringResource(R.string.action_set_active),
                        tint = PmColor.AccentBase,
                        onClick = { callbacks.onSelectProfile(meta.id) },
                    )
                }
                PmGhostButton(
                    label = stringResource(R.string.action_duplicate),
                    onClick = {
                        callbacks.onDuplicateProfile(
                            meta.id,
                            uniqueDuplicateName(meta.name, uiState.profiles.map { it.name }),
                        )
                    },
                )
                PmDestructiveButton(
                    label = stringResource(R.string.action_delete),
                    enabled = !isRunningThis,
                    onClick = { confirmingDelete = true },
                )
            }
        }
    }

    Spacer(modifier = Modifier.height(PmSpace.s5))

    // Distribution / Balance mode dropdown matching android-profile.png.
    val balanceModes = listOf("single", "site", "random")
    val balanceLabels = balanceModes.map { balanceModeLabel(it) }
    PmDropdownField(
        label = stringResource(R.string.profile_distribution),
        selectedText = balanceModeLabel(balanceMode),
        options = balanceLabels,
        onSelect = { idx ->
            balanceEdited = true
            balanceMode = balanceModes[idx]
        },
    )

    if (balanceMode != "single" && serverNames.size > 1) {
        Spacer(modifier = Modifier.height(PmSpace.s4))
        val countOptions = listOf(0) + (1..serverNames.size).toList()
        val countLabels = countOptions.map { c ->
            if (c == 0) stringResource(R.string.profile_active_all) else c.toString()
        }
        PmDropdownField(
            label = stringResource(R.string.profile_active_count),
            selectedText = if (activeCount <= 0) stringResource(R.string.profile_active_all) else activeCount.toString(),
            options = countLabels,
            onSelect = { idx ->
                activeCountEdited = true
                activeCount = countOptions[idx]
            },
        )
    }

    Spacer(modifier = Modifier.height(PmSpace.s3))
    PmToggleRow(
        title = stringResource(R.string.profile_failover),
        caption = stringResource(R.string.profile_failover_caption),
        checked = failover,
        onCheckedChange = {
            failoverEdited = true
            failover = it
        },
    )

    Spacer(modifier = Modifier.height(PmSpace.s5))

    // Profile Servers header + "+" picker from Shared Server Library.
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = stringResource(R.string.profile_servers_heading),
            style = PmType.Section,
            modifier = Modifier.weight(1f),
        )
        val availableServers = uiState.serversLibrary.filter { srv -> srv.id !in serverIds }
        Box {
            PmIconButton(
                iconRes = R.drawable.ic_pm_add,
                contentDescription = stringResource(R.string.profile_add_server),
                onClick = {
                    if (uiState.serversLibrary.isNotEmpty()) {
                        showAddServerMenu = true
                    } else {
                        callbacks.onOpenAddServer()
                    }
                },
                iconSize = 22.dp,
            )
            DropdownMenu(
                expanded = showAddServerMenu,
                onDismissRequest = { showAddServerMenu = false },
                containerColor = PmColor.SurfacePopover,
                shape = RoundedCornerShape(PmRadius.Md),
            ) {
                availableServers.forEach { srv: ServerLibraryItemUi ->
                    DropdownMenuItem(
                        text = { Text(text = srv.name, style = PmType.Body) },
                        onClick = {
                            showAddServerMenu = false
                            if (srv.id !in serverIds) {
                                serversEdited = true
                                serverIds = serverIds + srv.id
                                serverNames = serverNames + srv.name
                            }
                        },
                    )
                }
                if (availableServers.isNotEmpty()) {
                    PmHairlineDivider()
                }
                DropdownMenuItem(
                    text = {
                        Text(
                            text = stringResource(R.string.profile_add_server),
                            style = PmType.Body.copy(color = PmColor.AccentBase),
                        )
                    },
                    onClick = {
                        showAddServerMenu = false
                        callbacks.onOpenAddServer()
                    },
                )
            }
        }
    }

    Spacer(modifier = Modifier.height(PmSpace.s2))

    if (serverNames.isEmpty()) {
        PmHairlineDivider()
        Text(
            text = stringResource(R.string.profile_no_servers),
            style = PmType.Caption,
            modifier = Modifier.padding(vertical = PmSpace.s4),
        )
    } else {
        serverNames.forEachIndexed { idx, srvName ->
            PmHairlineDivider()
            ProfileServerOrderRow(
                name = srvName,
                canMoveUp = idx > 0,
                canMoveDown = idx < serverNames.lastIndex,
                canRemove = true,
                onMoveUp = {
                    serversEdited = true
                    val newNames = serverNames.toMutableList()
                    val n = newNames.removeAt(idx)
                    newNames.add(idx - 1, n)
                    serverNames = newNames
                    if (idx < serverIds.size && idx - 1 >= 0) {
                        val newIds = serverIds.toMutableList()
                        val idItem = newIds.removeAt(idx)
                        newIds.add(idx - 1, idItem)
                        serverIds = newIds
                    }
                },
                onMoveDown = {
                    serversEdited = true
                    val newNames = serverNames.toMutableList()
                    val n = newNames.removeAt(idx)
                    newNames.add(idx + 1, n)
                    serverNames = newNames
                    if (idx < serverIds.size && idx + 1 < serverIds.size) {
                        val newIds = serverIds.toMutableList()
                        val idItem = newIds.removeAt(idx)
                        newIds.add(idx + 1, idItem)
                        serverIds = newIds
                    }
                },
                onRemove = {
                    serversEdited = true
                    serverNames = serverNames.filterIndexed { i, _ -> i != idx }
                    if (idx < serverIds.size) {
                        serverIds = serverIds.filterIndexed { i, _ -> i != idx }
                    }
                },
            )
        }
    }

    Spacer(modifier = Modifier.height(PmSpace.s5))

    // Routing selector matching android-profile.png ("Маршрутизация: Личные правила v"),
    // preserving multi-set order losslessly unless explicitly changed (F02).
    val primaryRuleSetId = ruleSetIds.firstOrNull() ?: ""
    val ruleSetOptions = listOf("" to stringResource(R.string.profile_personal_rules)) +
        uiState.ruleSets.map { it.id to it.name }
    val selectedRsLabel = if (ruleSetIds.size > 1) {
        val names = ruleSetIds.map { id -> uiState.ruleSets.firstOrNull { it.id == id }?.name ?: id }
        names.joinToString(", ")
    } else {
        ruleSetOptions.firstOrNull { it.first == primaryRuleSetId }?.second
            ?: stringResource(R.string.profile_personal_rules)
    }
    PmDropdownField(
        label = stringResource(R.string.profile_routing_label),
        selectedText = selectedRsLabel,
        options = ruleSetOptions.map { it.second },
        onSelect = { idx ->
            val picked = ruleSetOptions[idx].first
            ruleSetEdited = true
            ruleSetIds = if (picked.isEmpty()) {
                emptyList()
            } else {
                listOf(picked) + ruleSetIds.filter { it != picked }
            }
        },
    )
    if (!creatingNew && selectedId.isNotEmpty()) {
        Spacer(modifier = Modifier.height(PmSpace.s2))
        PmGhostButton(
            label = stringResource(R.string.profile_open_routes_editor),
            tint = PmColor.AccentBase,
            onClick = { callbacks.onOpenRulesForProfile(selectedId) },
        )
    }

    Spacer(modifier = Modifier.height(PmSpace.s5))

    Text(
        text = stringResource(R.string.profile_after_reconnect),
        style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
    )

    if (uiState.activeProfileNeedsReconnect && isRunningThis) {
        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmSecondaryButton(
            label = stringResource(R.string.notif_action_reconnect),
            iconRes = R.drawable.ic_pm_refresh,
            onClick = callbacks.onReconnectNow,
            fillWidth = true,
        )
    }

    Spacer(modifier = Modifier.height(PmSpace.s5))

    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        if (creatingNew) {
            PmSecondaryButton(
                label = stringResource(R.string.action_cancel),
                onClick = onCancelCreate,
            )
        }
        PmPrimaryButton(
            label = stringResource(R.string.action_save),
            enabled = nameDraft.trim().isNotEmpty() && (serverIds.isNotEmpty() || serverNames.isNotEmpty()),
            fillWidth = !creatingNew,
            modifier = if (creatingNew) Modifier.weight(1f) else Modifier,
            onClick = {
                val preservedRuleSetIds = if (ruleSetEdited || creatingNew) {
                    ruleSetIds
                } else {
                    loadedDetail?.ruleSetIds ?: meta?.ruleSetIds ?: ruleSetIds
                }
                val detail = ProfileDetailUi(
                    id = if (creatingNew) "" else selectedId,
                    name = nameDraft.trim(),
                    revision = if (creatingNew) 0L else (loadedDetail?.revision ?: 0L),
                    subscriptionId = if (creatingNew) "" else (loadedDetail?.subscriptionId ?: meta?.subscriptionId ?: ""),
                    serverIds = serverIds,
                    serverNames = serverNames,
                    balanceMode = balanceMode,
                    activeCount = activeCount,
                    failover = failover,
                    ruleSetIds = preservedRuleSetIds,
                    routing = loadedDetail?.routing ?: dev.protom.client.state.RoutingConfigUi(),
                    allowExternalListen = if (creatingNew) false else (loadedDetail?.allowExternalListen ?: meta?.allowExternalListen ?: false),
                    hasAuth = if (creatingNew) false else (loadedDetail?.hasAuth ?: meta?.hasAuth ?: false),
                )
                callbacks.onSaveProfileDetail(detail)
                if (creatingNew) onCancelCreate()
            },
        )
    }
}

@Composable
private fun ProfileServerOrderRow(
    name: String,
    canMoveUp: Boolean,
    canMoveDown: Boolean,
    canRemove: Boolean,
    onMoveUp: () -> Unit,
    onMoveDown: () -> Unit,
    onRemove: () -> Unit,
) {
    var menuExpanded by remember { mutableStateOf(false) }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 58.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PmIcon(
            resId = R.drawable.ic_pm_grip,
            contentDescription = null,
            tint = PmColor.TextSecondary,
            size = 20.dp,
        )
        Spacer(modifier = Modifier.width(PmSpace.s4))
        Text(
            text = name,
            style = PmType.BodyLarge,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        Box {
            PmIconButton(
                iconRes = R.drawable.ic_pm_more,
                contentDescription = stringResource(R.string.action_more),
                onClick = { menuExpanded = true },
                iconSize = 20.dp,
            )
            DropdownMenu(
                expanded = menuExpanded,
                onDismissRequest = { menuExpanded = false },
                containerColor = PmColor.SurfacePopover,
                shape = RoundedCornerShape(PmRadius.Md),
            ) {
                if (canMoveUp) {
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.action_move_up), style = PmType.BodySmall) },
                        onClick = {
                            menuExpanded = false
                            onMoveUp()
                        },
                    )
                }
                if (canMoveDown) {
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.action_move_down), style = PmType.BodySmall) },
                        onClick = {
                            menuExpanded = false
                            onMoveDown()
                        },
                    )
                }
                if (canRemove) {
                    DropdownMenuItem(
                        text = {
                            Text(
                                stringResource(R.string.action_remove),
                                style = PmType.BodySmall.copy(color = PmColor.LevelError),
                            )
                        },
                        onClick = {
                            menuExpanded = false
                            onRemove()
                        },
                    )
                }
            }
        }
    }
}
