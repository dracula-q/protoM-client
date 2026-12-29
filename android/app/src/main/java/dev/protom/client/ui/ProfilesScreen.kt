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
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.testTag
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
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.canonicalForProfile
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

private const val NEW_PROFILE_KEY = "__new_profile__"

/**
 * Screen-level profile selection and drafts. Remembered by the app shell so
 * switching bottom tabs (which disposes the Profiles screen) keeps drafts.
 */
class ProfilesScreenState(initialSelectedId: String = "") {
    internal val draftStore = HashMap<String, ProfileEditorDraft>()
    var selectedEditId by mutableStateOf(initialSelectedId)
    var creatingNew by mutableStateOf(false)
    var phoneEditing by mutableStateOf(false)
}

/** Persistent per-profile editor draft so Back / list navigation / metadata refreshes never drop edits. */
internal class ProfileEditorDraft {
    var name by mutableStateOf("")
    var nameEdited by mutableStateOf(false)
    var balanceMode by mutableStateOf("single")
    var balanceEdited by mutableStateOf(false)
    var activeCount by mutableIntStateOf(0)
    var activeCountEdited by mutableStateOf(false)
    var failover by mutableStateOf(true)
    var failoverEdited by mutableStateOf(false)
    var serverIds by mutableStateOf<List<String>>(emptyList())
    var serverNames by mutableStateOf<List<String>>(emptyList())
    var serversEdited by mutableStateOf(false)
    var createStartedAfter by mutableStateOf<Long?>(null)
    var createFailed by mutableStateOf(false)
}

/**
 * Profiles management & editor screen.
 * Phone: concise profile list; tap opens the editor, Back returns to the list without losing drafts.
 * Wide (>= 600dp): list + editor side by side, like desktop.
 */
@Composable
fun ProfilesScreen(
    uiState: ClientUiState,
    callbacks: ProfilesScreenCallbacks,
    isWide: Boolean,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
    state: ProfilesScreenState? = null,
    onBack: (() -> Unit)? = null,
) {
    val screenState = state ?: remember {
        ProfilesScreenState(
            uiState.editingProfileDetail?.id?.takeIf { id -> uiState.profiles.any { it.id == id } }
                ?: uiState.activeProfile?.id
                ?: uiState.profiles.firstOrNull()?.id
                ?: ""
        )
    }

    // Keep the user's chosen profile across metadata refreshes; only repair the
    // selection when that profile has disappeared or the list was initially empty.
    LaunchedEffect(uiState.profiles, uiState.activeProfileId, screenState.creatingNew) {
        if (!screenState.creatingNew && uiState.profiles.none { it.id == screenState.selectedEditId }) {
            screenState.selectedEditId = uiState.activeProfile?.id
                ?: uiState.profiles.firstOrNull()?.id
                ?: ""
            if (!isWide) screenState.phoneEditing = false
        }
    }

    LaunchedEffect(screenState.selectedEditId, screenState.creatingNew) {
        if (!screenState.creatingNew && screenState.selectedEditId.isNotEmpty()) {
            callbacks.onLoadProfileDetail(screenState.selectedEditId)
        }
    }

    val newDraft = screenState.draftStore[NEW_PROFILE_KEY]
    val createStartedAfter = newDraft?.createStartedAfter
    val createAck = uiState.persistAckFor(SaveCommitLogic.CHANNEL_PROFILE_NEW)
    fun creationIsPending(): Boolean = uiState.creatingProfile ||
        screenState.draftStore[NEW_PROFILE_KEY]?.createStartedAfter != null
    LaunchedEffect(newDraft, createStartedAfter, createAck) {
        if (newDraft != null && createStartedAfter != null &&
            createAck != null && createAck.seq > createStartedAfter
        ) {
            newDraft.createStartedAfter = null
            newDraft.createFailed = !createAck.ok
            if (createAck.ok) {
                screenState.draftStore.remove(NEW_PROFILE_KEY)
                screenState.creatingNew = false
                if (!isWide) screenState.phoneEditing = false
            }
        }
    }

    val startCreate = {
        if (!creationIsPending()) {
            if (!screenState.creatingNew) {
                screenState.draftStore[NEW_PROFILE_KEY] = ProfileEditorDraft()
            }
            screenState.creatingNew = true
            if (!isWide) screenState.phoneEditing = true
        }
    }
    val cancelCreate = {
        if (!creationIsPending()) {
            screenState.draftStore.remove(NEW_PROFILE_KEY)
            screenState.creatingNew = false
            if (!isWide) screenState.phoneEditing = false
        }
    }
    val closePhoneEditor = {
        if (screenState.creatingNew) {
            cancelCreate()
        } else {
            screenState.phoneEditing = false
        }
    }

    // A submitted creation cannot be cancelled by discarding its UI; keep the draft
    // until the backend reports success or failure.
    BackHandler(enabled = screenState.creatingNew || (!isWide && screenState.phoneEditing)) {
        closePhoneEditor()
    }

    Column(
        modifier = modifier
            .pmPageEntrance(if (!isWide && (screenState.phoneEditing || screenState.creatingNew)) 1 else 0)
            .fillMaxSize()
            .background(PmColor.BgBase)
            .imePadding(),
    ) {
        val showPhoneEditor = !isWide && (screenState.phoneEditing || screenState.creatingNew)
        if (!isWide && showPhoneEditor) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.TopBarHeight)
                    .testTag("profile_editor_header")
                    .padding(
                        start = gutter - 8.dp,
                        top = PmSpace.s2,
                        end = gutter,
                        bottom = PmSpace.s2,
                    ),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_back,
                    contentDescription = stringResource(R.string.action_back),
                    onClick = closePhoneEditor,
                    modifier = Modifier.testTag("profile_editor_back"),
                )
                Text(
                    text = stringResource(
                        if (screenState.creatingNew) R.string.profile_create else R.string.profile_open_editor
                    ),
                    style = PmType.PageTitle,
                    modifier = Modifier
                        .weight(1f)
                        .semantics { heading() },
                )
            }
        } else {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(PmSize.TopBarHeight)
                    .padding(
                        start = if (onBack != null) (gutter - 8.dp).coerceAtLeast(8.dp) else gutter,
                        end = (gutter - 8.dp).coerceAtLeast(8.dp),
                    ),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (onBack != null) {
                    PmIconButton(
                        iconRes = R.drawable.ic_pm_back,
                        contentDescription = stringResource(R.string.action_back),
                        onClick = onBack,
                        modifier = Modifier.testTag("profile_list_back"),
                    )
                    Spacer(modifier = Modifier.width(PmSpace.s2))
                }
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
                    onClick = startCreate,
                    iconSize = 24.dp,
                    modifier = Modifier.testTag("profile_add"),
                )
            }
        }

        if (uiState.profiles.isEmpty() && !screenState.creatingNew) {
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
                Column(
                    modifier = Modifier
                        .weight(0.38f)
                        .verticalScroll(rememberScrollState()),
                ) {
                    uiState.profiles.forEachIndexed { idx, p ->
                        val isRunning = uiState.isSessionActive && uiState.snapshot.profileId == p.id
                        val isActive = p.id == uiState.activeProfileId
                        val selected = !screenState.creatingNew && p.id == screenState.selectedEditId
                        ProfileListRow(
                            profile = p,
                            selected = selected,
                            isActive = isActive,
                            isRunning = isRunning,
                            showChevron = false,
                            onClick = {
                                if (!creationIsPending()) {
                                    screenState.creatingNew = false
                                    screenState.selectedEditId = p.id
                                    callbacks.onLoadProfileDetail(p.id)
                                }
                            },
                        )
                        if (idx < uiState.profiles.lastIndex) PmHairlineDivider(color = PmColor.LineSubtle)
                    }
                }
                Column(
                    modifier = Modifier
                        .weight(0.62f)
                        .verticalScroll(rememberScrollState())
                        .padding(bottom = PmSpace.s7),
                ) {
                    val draftKey = if (screenState.creatingNew) NEW_PROFILE_KEY else screenState.selectedEditId
                    val draft = remember(draftKey) {
                        screenState.draftStore.getOrPut(draftKey) { ProfileEditorDraft() }
                    }
                    ProfileEditorBody(
                        uiState = uiState,
                        selectedId = screenState.selectedEditId,
                        creatingNew = screenState.creatingNew,
                        showCancelButton = true,
                        draft = draft,
                        onCancelCreate = cancelCreate,
                        onDeleted = { id ->
                            screenState.draftStore.remove(id)
                            screenState.creatingNew = false
                        },
                        callbacks = callbacks,
                    )
                }
            }
        } else if (showPhoneEditor) {
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = gutter)
                    .padding(top = PmSpace.s3, bottom = PmSpace.s7),
            ) {
                val draftKey = if (screenState.creatingNew) NEW_PROFILE_KEY else screenState.selectedEditId
                val draft = remember(draftKey) {
                    screenState.draftStore.getOrPut(draftKey) { ProfileEditorDraft() }
                }
                ProfileEditorBody(
                    uiState = uiState,
                    selectedId = screenState.selectedEditId,
                    creatingNew = screenState.creatingNew,
                    showCancelButton = false,
                    draft = draft,
                    onCancelCreate = closePhoneEditor,
                    onDeleted = { id ->
                        screenState.draftStore.remove(id)
                        screenState.creatingNew = false
                        screenState.phoneEditing = false
                    },
                    callbacks = callbacks,
                )
            }
        } else {
            LazyColumn(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth(),
                contentPadding = PaddingValues(
                    start = gutter,
                    end = gutter,
                    top = PmSpace.s3,
                    bottom = PmSpace.s7,
                ),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s1),
            ) {
                itemsIndexed(uiState.profiles, key = { _, p -> p.id }) { idx, p ->
                    val isRunning = uiState.isSessionActive && uiState.snapshot.profileId == p.id
                    val isActive = p.id == uiState.activeProfileId
                    ProfileListRow(
                        profile = p,
                        selected = p.id == screenState.selectedEditId,
                        isActive = isActive,
                        isRunning = isRunning,
                        showChevron = true,
                        onClick = {
                            screenState.creatingNew = false
                            screenState.selectedEditId = p.id
                            screenState.phoneEditing = true
                            callbacks.onLoadProfileDetail(p.id)
                        },
                    )
                    if (idx < uiState.profiles.lastIndex) {
                        PmHairlineDivider(color = PmColor.LineSubtle)
                    }
                }
            }
        }
    }
}

@Composable
private fun ProfileListRow(
    profile: ProfileMetaUi,
    selected: Boolean,
    isActive: Boolean,
    isRunning: Boolean,
    showChevron: Boolean,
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
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                Text(
                    text = profile.name,
                    style = PmType.Body.copy(color = if (selected) PmColor.AccentBase else PmColor.TextPrimary),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (isActive) {
                    PmMonoBadge(
                        text = stringResource(R.string.routes_profile_active_badge),
                        color = PmColor.AccentBase,
                    )
                }
                if (isRunning) {
                    PmMonoBadge(
                        text = stringResource(R.string.routes_profile_running_badge),
                        color = PmColor.StatusOk,
                    )
                }
            }
            Text(
                text = buildString {
                    append(serversLabel(profile.serverCount))
                    if (profile.balanceMode != "single") {
                        append(" · ")
                        append(balanceModeLabel(profile.balanceMode))
                    }
                },
                style = PmType.CaptionSmall,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (showChevron) {
            Spacer(modifier = Modifier.width(PmSpace.s2))
            PmIcon(
                resId = R.drawable.ic_pm_right,
                contentDescription = null,
                tint = PmColor.TextSecondary,
                size = 18.dp,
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
    showCancelButton: Boolean,
    draft: ProfileEditorDraft,
    onCancelCreate: () -> Unit,
    onDeleted: (String) -> Unit,
    callbacks: ProfilesScreenCallbacks,
) {
    val meta = uiState.profiles.firstOrNull { !creatingNew && it.id == selectedId }
    val editorRead = uiState.profileEditorRead
    val canonicalDetail = when {
        editorRead == null -> uiState.editingProfileDetail
        editorRead.profileId == selectedId && !editorRead.loading -> editorRead.detail
        else -> null
    }.canonicalForProfile(selectedId)
    val loadedDetail = if (creatingNew) null else canonicalDetail
    val isRunningThis = !creatingNew && uiState.isSessionActive && uiState.snapshot.profileId == selectedId

    val sourceName = loadedDetail?.name ?: meta?.name ?: ""
    val sourceBalanceMode = loadedDetail?.balanceMode ?: meta?.balanceMode ?: "single"
    val sourceActiveCount = loadedDetail?.activeCount ?: meta?.activeCount ?: 0
    val sourceFailover = loadedDetail?.failover ?: meta?.failover ?: true
    val sourceServerIds = loadedDetail?.serverIds ?: meta?.serverIds ?: emptyList()
    val sourceServerNames = loadedDetail?.serverNames ?: meta?.serverNames ?: emptyList()
    val sourceRuleSetIds = loadedDetail?.ruleSetIds ?: meta?.ruleSetIds ?: emptyList()

    var showAddServerMenu by remember(selectedId, creatingNew) { mutableStateOf(false) }
    var confirmingDelete by remember(selectedId, creatingNew) { mutableStateOf(false) }

    // Detail arrives asynchronously after metadata. Refresh only fields the user
    // has not edited so manual edits and an explicit empty server draft survive.
    LaunchedEffect(selectedId, creatingNew, loadedDetail, meta) {
        if (creatingNew) return@LaunchedEffect
        val matchesLoaded = loadedDetail != null &&
            draft.name == loadedDetail.name &&
            draft.balanceMode == loadedDetail.balanceMode &&
            draft.activeCount == loadedDetail.activeCount &&
            draft.failover == loadedDetail.failover &&
            draft.serverIds == loadedDetail.serverIds &&
            draft.serverNames == loadedDetail.serverNames
        if (matchesLoaded) {
            draft.nameEdited = false
            draft.balanceEdited = false
            draft.activeCountEdited = false
            draft.failoverEdited = false
            draft.serversEdited = false
        }
        if (!draft.nameEdited) draft.name = sourceName
        if (!draft.balanceEdited) draft.balanceMode = sourceBalanceMode
        if (!draft.activeCountEdited) draft.activeCount = sourceActiveCount
        if (!draft.failoverEdited) draft.failover = sourceFailover
        if (!draft.serversEdited) {
            draft.serverIds = sourceServerIds
            draft.serverNames = sourceServerNames
        }
    }

    LaunchedEffect(confirmingDelete) {
        if (confirmingDelete) {
            delay(5_000L)
            confirmingDelete = false
        }
    }

    val isDirty = !creatingNew && (
        draft.name != sourceName ||
            draft.balanceMode != sourceBalanceMode ||
            draft.activeCount != sourceActiveCount ||
            draft.failover != sourceFailover ||
            draft.serverIds != sourceServerIds ||
            draft.serverNames != sourceServerNames
        )
    val profileFingerprint = listOf(
        draft.name,
        draft.balanceMode,
        draft.activeCount,
        draft.failover,
        draft.serverIds,
        draft.serverNames,
    )
    val profileSaveSession = rememberSaveCommitSession(
        key = if (creatingNew) "profile:new" else selectedId,
        dirty = isDirty,
        fingerprint = profileFingerprint,
        ack = uiState.persistAckFor(SaveCommitLogic.profileChannel(selectedId)),
        channel = SaveCommitLogic.profileChannel(selectedId),
    )
    val profileCanSubmit = draft.name.trim().isNotEmpty() &&
        (draft.serverIds.isNotEmpty() || draft.serverNames.isNotEmpty())

    if (creatingNew && (draft.createStartedAfter != null || uiState.creatingProfile)) {
        PmPanelCard {
            Text(
                text = stringResource(R.string.profile_creating),
                style = PmType.SectionSmall,
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(text = draft.name, style = PmType.Body)
            Spacer(modifier = Modifier.height(PmSpace.s4))
            PmPrimaryButton(
                label = stringResource(R.string.action_save),
                enabled = false,
                fillWidth = true,
                modifier = Modifier.testTag("profile_save"),
                onClick = {},
            )
        }
        return
    }

    if (creatingNew && draft.createFailed) {
        Text(
            text = stringResource(R.string.profile_create_failed),
            style = PmType.Caption.copy(color = PmColor.StatusDanger),
            modifier = Modifier.testTag("profile_create_error"),
        )
        Spacer(modifier = Modifier.height(PmSpace.s4))
    }

    if (!creatingNew && canonicalDetail == null) {
        val failed = editorRead != null && editorRead.profileId == selectedId && !editorRead.loading
        Text(
            text = stringResource(if (failed) R.string.profile_details_load_failed else R.string.profile_details_loading),
            style = PmType.Caption.copy(color = if (failed) PmColor.StatusDanger else PmColor.TextSecondary),
            modifier = Modifier.testTag("profile_detail_read_status"),
        )
        if (failed) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmSecondaryButton(
                label = stringResource(R.string.action_retry),
                onClick = { callbacks.onLoadProfileDetail(selectedId) },
                modifier = Modifier.testTag("profile_detail_retry"),
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s4))
    }

    // Profile name input + quick Duplicate / Delete / Set active row.
    Text(
        text = stringResource(if (creatingNew) R.string.profile_new_name else R.string.profile_name_label),
        style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
    )
    Spacer(modifier = Modifier.height(PmSpace.s2))
    PmTextInput(
        value = draft.name,
        onValueChange = {
            draft.nameEdited = true
            draft.name = it
        },
        placeholder = stringResource(R.string.profile_name_placeholder),
        modifier = Modifier.testTag("profile_name_input"),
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
                            onDeleted(meta.id)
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
        selectedText = balanceModeLabel(draft.balanceMode),
        options = balanceLabels,
        onSelect = { idx ->
            draft.balanceEdited = true
            draft.balanceMode = balanceModes[idx]
        },
    )

    if (draft.balanceMode != "single" && draft.serverNames.size > 1) {
        Spacer(modifier = Modifier.height(PmSpace.s4))
        val countOptions = listOf(0) + (1..draft.serverNames.size).toList()
        val countLabels = countOptions.map { c ->
            if (c == 0) stringResource(R.string.profile_active_all) else c.toString()
        }
        PmDropdownField(
            label = stringResource(R.string.profile_active_count),
            selectedText = if (draft.activeCount <= 0) stringResource(R.string.profile_active_all) else draft.activeCount.toString(),
            options = countLabels,
            onSelect = { idx ->
                draft.activeCountEdited = true
                draft.activeCount = countOptions[idx]
            },
        )
    }

    Spacer(modifier = Modifier.height(PmSpace.s3))
    PmToggleRow(
        title = stringResource(R.string.profile_failover),
        caption = stringResource(R.string.profile_failover_caption),
        checked = draft.failover,
        onCheckedChange = {
            draft.failoverEdited = true
            draft.failover = it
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
        val availableServers = uiState.serversLibrary.filter { srv -> srv.id !in draft.serverIds }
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
            PmDropdownMenu(
                expanded = showAddServerMenu,
                onDismissRequest = { showAddServerMenu = false },
            ) {
                availableServers.forEach { srv: ServerLibraryItemUi ->
                    DropdownMenuItem(
                        text = { Text(text = srv.name, style = PmType.Body) },
                        onClick = {
                            showAddServerMenu = false
                            if (srv.id !in draft.serverIds) {
                                draft.serversEdited = true
                                draft.serverIds = draft.serverIds + srv.id
                                draft.serverNames = draft.serverNames + srv.name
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

    if (draft.serverNames.isEmpty()) {
        PmHairlineDivider()
        Text(
            text = stringResource(R.string.profile_no_servers),
            style = PmType.Caption,
            modifier = Modifier.padding(vertical = PmSpace.s4),
        )
    } else {
        draft.serverNames.forEachIndexed { idx, srvName ->
            PmHairlineDivider()
            ProfileServerOrderRow(
                name = srvName,
                canMoveUp = idx > 0,
                canMoveDown = idx < draft.serverNames.lastIndex,
                canRemove = true,
                onMoveUp = {
                    draft.serversEdited = true
                    val newNames = draft.serverNames.toMutableList()
                    val n = newNames.removeAt(idx)
                    newNames.add(idx - 1, n)
                    draft.serverNames = newNames
                    if (idx < draft.serverIds.size && idx - 1 >= 0) {
                        val newIds = draft.serverIds.toMutableList()
                        val idItem = newIds.removeAt(idx)
                        newIds.add(idx - 1, idItem)
                        draft.serverIds = newIds
                    }
                },
                onMoveDown = {
                    draft.serversEdited = true
                    val newNames = draft.serverNames.toMutableList()
                    val n = newNames.removeAt(idx)
                    newNames.add(idx + 1, n)
                    draft.serverNames = newNames
                    if (idx < draft.serverIds.size && idx + 1 < draft.serverIds.size) {
                        val newIds = draft.serverIds.toMutableList()
                        val idItem = newIds.removeAt(idx)
                        newIds.add(idx + 1, idItem)
                        draft.serverIds = newIds
                    }
                },
                onRemove = {
                    draft.serversEdited = true
                    draft.serverNames = draft.serverNames.filterIndexed { i, _ -> i != idx }
                    if (idx < draft.serverIds.size) {
                        draft.serverIds = draft.serverIds.filterIndexed { i, _ -> i != idx }
                    }
                },
            )
        }
    }

    // Routing is not duplicated in Profiles: one read-only summary + one transition
    // to the dedicated routing screen for this profile (personal rules / ready sets).
    if (!creatingNew && selectedId.isNotEmpty()) {
        Spacer(modifier = Modifier.height(PmSpace.s5))
        val links = loadedDetail?.ruleSetLinks.orEmpty()
        val activeSetNames = buildList {
            links.filter { it.enabled }.forEach { link ->
                add(uiState.ruleSets.firstOrNull { it.id == link.ruleSetId }?.name ?: link.ruleSetId)
            }
            val linkedIds = links.map { it.ruleSetId }.toSet()
            sourceRuleSetIds.filter { it !in linkedIds }.forEach { id ->
                add(uiState.ruleSets.firstOrNull { it.id == id }?.name ?: id)
            }
        }.filter { it.isNotBlank() }.distinct()
        Text(
            text = stringResource(R.string.profile_routing_label),
            style = PmType.Section,
        )
        Spacer(modifier = Modifier.height(PmSpace.s1))
        Text(
            text = if (activeSetNames.isEmpty()) {
                stringResource(R.string.profile_personal_rules)
            } else {
                stringResource(R.string.routes_profile_routing_summary, activeSetNames.joinToString(", "))
            },
            style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
        )
        Spacer(modifier = Modifier.height(PmSpace.s2))
        PmGhostButton(
            label = stringResource(R.string.profile_open_routes_editor),
            tint = PmColor.AccentBase,
            onClick = { callbacks.onOpenRulesForProfile(selectedId) },
        )
    }

    if (uiState.activeProfileNeedsReconnect && isRunningThis) {
        Spacer(modifier = Modifier.height(PmSpace.s5))
        PmSecondaryButton(
            label = stringResource(R.string.notif_action_reconnect),
            iconRes = R.drawable.ic_pm_refresh,
            onClick = callbacks.onReconnectNow,
            fillWidth = true,
        )
    }

    if (isDirty) {
        Spacer(modifier = Modifier.height(PmSpace.s3))
        Text(
            text = stringResource(R.string.routes_profile_unsaved),
            style = PmType.Caption.copy(color = PmColor.AccentBase),
            modifier = Modifier.testTag("profile_unsaved_marker"),
        )
    }

    Spacer(modifier = Modifier.height(PmSpace.s5))

    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        if (creatingNew && showCancelButton) {
            PmSecondaryButton(
                label = stringResource(R.string.action_cancel),
                onClick = onCancelCreate,
            )
        }
        if (creatingNew) {
            PmPrimaryButton(
                label = stringResource(R.string.action_save),
                enabled = profileCanSubmit,
                fillWidth = !showCancelButton,
                modifier = (if (showCancelButton) Modifier.weight(1f) else Modifier)
                    .testTag("profile_save"),
                onClick = {
                    if (draft.createStartedAfter != null || uiState.creatingProfile) return@PmPrimaryButton
                    val detail = ProfileDetailUi(
                        id = "",
                        name = draft.name.trim(),
                        revision = 0L,
                        subscriptionId = "",
                        serverIds = draft.serverIds,
                        serverNames = draft.serverNames,
                        balanceMode = draft.balanceMode,
                        activeCount = draft.activeCount,
                        failover = draft.failover,
                        ruleSetIds = emptyList(),
                        routing = RoutingConfigUi(),
                        allowExternalListen = false,
                        hasAuth = false,
                    )
                    draft.createStartedAfter = uiState.persistAckFor(SaveCommitLogic.CHANNEL_PROFILE_NEW)?.seq ?: 0L
                    draft.createFailed = false
                    callbacks.onSaveProfileDetail(detail)
                },
            )
        } else {
            SaveCommitPrimaryButton(
                dirty = isDirty || !profileCanSubmit || canonicalDetail == null,
                saving = profileSaveSession.saving,
                canSubmit = profileCanSubmit && canonicalDetail != null,
                fillWidth = true,
                modifier = Modifier.testTag("profile_save"),
                onSave = {
                    val detail = canonicalDetail ?: return@SaveCommitPrimaryButton
                    if (!profileSaveSession.begin(profileFingerprint)) return@SaveCommitPrimaryButton
                    callbacks.onSaveProfileDetail(
                        detail.copy(
                            name = if (draft.nameEdited) draft.name.trim() else detail.name,
                            serverIds = if (draft.serversEdited) draft.serverIds else detail.serverIds,
                            serverNames = if (draft.serversEdited) draft.serverNames else detail.serverNames,
                            balanceMode = if (draft.balanceEdited) draft.balanceMode else detail.balanceMode,
                            activeCount = if (draft.activeCountEdited) draft.activeCount else detail.activeCount,
                            failover = if (draft.failoverEdited) draft.failover else detail.failover,
                        ),
                    )
                },
            )
        }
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
            PmDropdownMenu(
                expanded = menuExpanded,
                onDismissRequest = { menuExpanded = false },
            ) {
                if (canMoveUp) {
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.action_move_up), style = PmType.BodySmall) },
                        leadingIcon = {
                            PmIcon(R.drawable.ic_pm_down, null, PmColor.TextSecondary, 18.dp, Modifier.rotate(180f))
                        },
                        onClick = {
                            menuExpanded = false
                            onMoveUp()
                        },
                    )
                }
                if (canMoveDown) {
                    DropdownMenuItem(
                        text = { Text(stringResource(R.string.action_move_down), style = PmType.BodySmall) },
                        leadingIcon = {
                            PmIcon(R.drawable.ic_pm_down, null, PmColor.TextSecondary, 18.dp)
                        },
                        onClick = {
                            menuExpanded = false
                            onMoveDown()
                        },
                    )
                }
                if (canRemove) {
                    if (canMoveUp || canMoveDown) {
                        PmHairlineDivider(
                            modifier = Modifier.padding(horizontal = PmSpace.s4, vertical = PmSpace.s1),
                            color = PmColor.LineSubtle,
                        )
                    }
                    DropdownMenuItem(
                        text = {
                            Text(
                                text = stringResource(R.string.action_remove),
                                style = PmType.BodySmall.copy(color = PmColor.StatusDanger),
                            )
                        },
                        leadingIcon = {
                            // Detach from this profile, not delete from the server library.
                            PmIcon(R.drawable.ic_pm_close, null, PmColor.StatusDanger, 18.dp)
                        },
                        modifier = Modifier.defaultMinSize(minHeight = PmSize.TouchTargetMin),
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
