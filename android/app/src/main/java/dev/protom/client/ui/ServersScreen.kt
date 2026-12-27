package dev.protom.client.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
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
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.Formatters
import dev.protom.client.state.ImportModeChoice
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.ServersTab
import java.util.Locale

data class ServersScreenCallbacks(
    val onSelectTab: (ServersTab) -> Unit,
    val onRenameServer: (serverId: String, newName: String) -> Unit,
    val onDuplicateServer: (serverId: String, newName: String) -> Unit,
    val onDeleteServer: (serverId: String, replacementId: String, forceUnlink: Boolean) -> Unit,
    val onProbeServer: (serverId: String) -> Unit,
    val onImportTextChanged: (String) -> Unit,
    val onPasteFromClipboard: () -> String?,
    val onOpenFile: () -> Unit,
    val onClearImport: () -> Unit,
    val onSetCreateProfileForSingle: (Boolean) -> Unit,
    val onSetMultiImportMode: (ImportModeChoice) -> Unit,
    val onExternalAckChange: (Boolean) -> Unit,
    val onConfirmMemoryOnlyImport: () -> Unit,
    val onCommitImport: () -> Unit,
)

/**
 * Shared Server Library & Multiline Import screen matching design-handoff/layout/android-import.png.
 * Fixes B2: real multiline keyboard/IME editor + direct Android SAF OpenDocument picker (never raw path).
 */
@Composable
fun ServersScreen(
    uiState: ClientUiState,
    callbacks: ServersScreenCallbacks,
    gutter: Dp = PmSpace.s5,
    modifier: Modifier = Modifier,
    onBack: (() -> Unit)? = null,
) {
    val tabs = listOf(ServersTab.LIBRARY, ServersTab.ADD)
    val tabLabels = listOf(
        stringResource(R.string.servers_tab_library),
        stringResource(R.string.servers_tab_add),
    )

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
                .padding(
                    start = if (onBack != null) (gutter - 8.dp).coerceAtLeast(8.dp) else gutter,
                    end = gutter,
                ),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (onBack != null) {
                PmIconButton(
                    iconRes = R.drawable.ic_pm_back,
                    contentDescription = stringResource(R.string.action_back),
                    onClick = onBack,
                    modifier = Modifier.testTag("servers_back"),
                )
                Spacer(modifier = Modifier.width(PmSpace.s2))
            }
            Text(
                text = stringResource(R.string.nav_servers),
                style = PmType.PageTitle,
                modifier = Modifier
                    .weight(1f)
                    .semantics { heading() },
            )
        }

        PmUnderlineTabs(
            tabs = tabLabels,
            selectedIndex = tabs.indexOf(uiState.activeServersTab).coerceAtLeast(0),
            onSelect = { idx -> callbacks.onSelectTab(tabs[idx]) },
            modifier = Modifier.padding(horizontal = gutter),
        )

        when (uiState.activeServersTab) {
            ServersTab.LIBRARY -> ServerLibraryPane(
                uiState = uiState,
                callbacks = callbacks,
                gutter = gutter,
                modifier = Modifier.weight(1f),
            )
            ServersTab.ADD -> ImportAddPane(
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
private fun ServerLibraryPane(
    uiState: ClientUiState,
    callbacks: ServersScreenCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    var searchQuery by remember { mutableStateOf("") }
    var sortByLatency by remember { mutableStateOf(false) }
    var selectedServerId by remember { mutableStateOf<String?>(null) }
    var renamingId by remember { mutableStateOf<String?>(null) }
    var renameDraft by remember { mutableStateOf("") }
    var deletingId by remember { mutableStateOf<String?>(null) }
    var replacementId by remember { mutableStateOf("") }

    val filtered = remember(uiState.serversLibrary, searchQuery, sortByLatency) {
        val q = searchQuery.trim().lowercase(Locale.ROOT)
        val base = uiState.serversLibrary.filter { s ->
            q.isEmpty() ||
                s.name.lowercase(Locale.ROOT).contains(q) ||
                s.profileNames.any { it.lowercase(Locale.ROOT).contains(q) }
        }
        if (sortByLatency) {
            base.sortedBy { if (it.latencyMs > 0L) it.latencyMs else Long.MAX_VALUE }
        } else {
            base.sortedBy { it.name.lowercase(Locale.ROOT) }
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
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            PmTextInput(
                value = searchQuery,
                onValueChange = { searchQuery = it },
                placeholder = stringResource(R.string.servers_search_hint),
                leadingIcon = R.drawable.ic_pm_search,
                imeAction = ImeAction.Search,
                modifier = Modifier.weight(1f),
            )
            PmGhostButton(
                label = stringResource(if (sortByLatency) R.string.servers_sort_latency else R.string.servers_sort_name),
                active = sortByLatency,
                onClick = { sortByLatency = !sortByLatency },
            )
        }

        if (filtered.isEmpty()) {
            PmPanelCard {
                Text(
                    text = stringResource(R.string.servers_empty),
                    style = PmType.Body,
                )
                Spacer(modifier = Modifier.height(PmSpace.s4))
                PmPrimaryButton(
                    label = stringResource(R.string.servers_tab_add),
                    iconRes = R.drawable.ic_pm_add,
                    onClick = { callbacks.onSelectTab(ServersTab.ADD) },
                )
            }
            return
        }

        filtered.forEach { srv ->
            val expanded = selectedServerId == srv.id
            val isDeleting = deletingId == srv.id
            val isRenaming = renamingId == srv.id
            val activeRunningProfile = uiState.profiles.firstOrNull {
                uiState.isSessionActive && it.id == uiState.snapshot.profileId
            }
            val isLastOfActive = activeRunningProfile != null &&
                srv.id in activeRunningProfile.serverIds &&
                activeRunningProfile.serverCount <= 1

            PmPanelCard(
                modifier = Modifier.clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = {
                        selectedServerId = if (expanded) null else srv.id
                        deletingId = null
                        renamingId = null
                        replacementId = ""
                    },
                ),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    val dot = when (srv.reachable) {
                        true -> DotKind.OK
                        false -> DotKind.DANGER
                        null -> DotKind.UNKNOWN
                    }
                    PmStatusDot(kind = dot, size = 8.dp)
                    Spacer(modifier = Modifier.width(PmSpace.s3))
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = srv.name,
                            style = PmType.BodyLarge,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        val meta = buildString {
                            append(profilesLabel(srv.profileNames.size))
                            if (srv.latencyMs > 0L) {
                                append(" · ")
                                append(Formatters.formatLatency(srv.latencyMs))
                            }
                            if (srv.subscriptionId.isNotEmpty()) {
                                append(" · ")
                                append(stringResource(R.string.profile_from_subscription))
                            }
                        }
                        Text(
                            text = meta,
                            style = PmType.Caption,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    PmIcon(
                        resId = if (expanded) R.drawable.ic_pm_down else R.drawable.ic_pm_right,
                        contentDescription = null,
                        tint = PmColor.AccentBase,
                        size = 18.dp,
                    )
                }

                if (expanded) {
                    Spacer(modifier = Modifier.height(PmSpace.s4))
                    PmHairlineDivider()
                    Spacer(modifier = Modifier.height(PmSpace.s3))

                    if (srv.profileNames.isNotEmpty()) {
                        Text(
                            text = "${stringResource(R.string.servers_used_in_profiles)}: ${srv.profileNames.joinToString(", ")}",
                            style = PmType.Caption,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                    }

                    if (isRenaming) {
                        Column(modifier = Modifier.fillMaxWidth()) {
                            PmTextInput(
                                value = renameDraft,
                                onValueChange = { renameDraft = it },
                                placeholder = stringResource(R.string.profile_name_placeholder),
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            FlowRow(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            ) {
                                PmGhostButton(
                                    label = stringResource(R.string.action_save),
                                    enabled = renameDraft.trim().isNotEmpty(),
                                    tint = PmColor.AccentBase,
                                    onClick = {
                                        val clean = renameDraft.trim()
                                        if (clean.isNotEmpty()) {
                                            callbacks.onRenameServer(srv.id, clean)
                                            renamingId = null
                                        }
                                    },
                                )
                                PmGhostButton(
                                    label = stringResource(R.string.action_cancel),
                                    onClick = { renamingId = null },
                                )
                            }
                        }
                    } else if (isDeleting) {
                        Text(
                            text = if (isLastOfActive) {
                                stringResource(R.string.server_delete_blocked_active)
                            } else if (srv.profileNames.isNotEmpty()) {
                                stringResource(R.string.server_delete_impact_warning, srv.profileNames.joinToString(", "))
                            } else {
                                stringResource(R.string.profile_delete_confirm, srv.name)
                            },
                            style = PmType.Caption.copy(
                                color = if (isLastOfActive) PmColor.LevelError else PmColor.StatusWarning,
                            ),
                        )
                        val otherServers = uiState.serversLibrary.filter { it.id != srv.id }
                        if (!isLastOfActive && srv.profileNames.isNotEmpty() && otherServers.isNotEmpty()) {
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            val opts = listOf("" to stringResource(R.string.server_delete_unlink)) +
                                otherServers.map { it.id to it.name }
                            val selectedLabel = opts.firstOrNull { it.first == replacementId }?.second
                                ?: stringResource(R.string.server_delete_unlink)
                            PmDropdownField(
                                label = stringResource(R.string.server_delete_replace_with),
                                selectedText = selectedLabel,
                                options = opts.map { it.second },
                                onSelect = { idx -> replacementId = opts[idx].first },
                            )
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        FlowRow(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            PmGhostButton(
                                label = stringResource(R.string.action_cancel),
                                onClick = { deletingId = null },
                            )
                            PmDestructiveButton(
                                label = stringResource(R.string.action_delete),
                                enabled = !isLastOfActive,
                                onClick = {
                                    callbacks.onDeleteServer(srv.id, replacementId, replacementId.isEmpty())
                                    deletingId = null
                                    replacementId = ""
                                },
                            )
                        }
                    } else {
                        FlowRow(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                        ) {
                            PmGhostButton(
                                label = stringResource(R.string.diag_probe),
                                tint = PmColor.AccentBase,
                                onClick = { callbacks.onProbeServer(srv.id) },
                            )
                            PmGhostButton(
                                label = stringResource(R.string.action_rename),
                                onClick = {
                                    renamingId = srv.id
                                    renameDraft = srv.name
                                },
                            )
                            PmGhostButton(
                                label = stringResource(R.string.action_duplicate),
                                onClick = {
                                    callbacks.onDuplicateServer(
                                        srv.id,
                                        uniqueDuplicateName(srv.name, uiState.serversLibrary.map { it.name }),
                                    )
                                },
                            )
                            PmDestructiveButton(
                                label = stringResource(R.string.action_delete),
                                onClick = {
                                    deletingId = srv.id
                                    replacementId = ""
                                },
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
private fun ImportAddPane(
    uiState: ClientUiState,
    callbacks: ServersScreenCallbacks,
    gutter: Dp,
    modifier: Modifier = Modifier,
) {
    val importState = uiState.importState
    // Plain remember (NOT rememberSaveable): never persist unimported secrets across process death/nav.
    var editorText by remember { mutableStateOf("") }

    // Clear secret input buffer & editor when leaving the Import tab (D3 invariant).
    DisposableEffect(Unit) {
        onDispose {
            editorText = ""
            callbacks.onClearImport()
        }
    }

    // Keep the visible editor in sync with the write-only import buffer:
    //  - clear leftover text once an import completes or is cleared;
    //  - drop stale editor text when a file picker (SAF) replaces the buffer,
    //    because the buffer intentionally never exposes raw file bytes to UI.
    LaunchedEffect(importState.hasBuffer, importState.importing, importState.summary) {
        if (!importState.hasBuffer && !importState.importing) {
            if (editorText.isNotEmpty()) {
                editorText = ""
            }
        } else if (importState.hasBuffer && editorText.isNotEmpty()) {
            val editorSummary = Formatters.summarizeImportBuffer(editorText.toByteArray(Charsets.UTF_8))
            if (editorSummary != importState.summary) {
                editorText = ""
            }
        }
    }

    val summary = importState.summary
    val isSingleLink = summary == null || (summary.format == "link" && summary.count <= 1)
    val isMultiLink = summary != null && summary.format == "links" && summary.count > 1
    val isJson = summary?.format == "json"

    val valResult = importState.validation
    val hasError = valResult != null && !valResult.valid && !importState.requiresExternalAck

    Column(
        modifier = modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = gutter)
            .padding(top = PmSpace.s5, bottom = PmSpace.s7),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(R.string.import_heading),
                style = PmType.Section,
                modifier = Modifier.weight(1f),
            )
            if (editorText.isNotEmpty() || importState.hasBuffer) {
                PmGhostButton(
                    label = stringResource(R.string.action_clear),
                    enabled = !importState.importing,
                    onClick = {
                        editorText = ""
                        callbacks.onClearImport()
                    },
                )
            }
        }
        Spacer(modifier = Modifier.height(PmSpace.s4))

        // Real multi-line editor with IME, cursor, selection, scroll (B2).
        PmMultiLineEditor(
            value = editorText,
            onValueChange = { next ->
                editorText = next
                callbacks.onImportTextChanged(next)
            },
            placeholder = "protom://",
            isError = hasError,
            enabled = !importState.importing,
            minHeight = 188.dp,
            maxHeight = 288.dp,
        )

        if (importState.hasBuffer && editorText.isEmpty()) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmMonoBadge(
                text = stringResource(R.string.import_from_file),
                color = PmColor.LevelInfo,
            )
        }

        Spacer(modifier = Modifier.height(PmSpace.s4))
        Text(
            text = stringResource(R.string.import_multiline_hint),
            style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
        )

        Spacer(modifier = Modifier.height(PmSpace.s5))

        // Side-by-side "Из файла" (SAF) & "Вставить" (Clipboard), stacking cleanly at 200% font scale or narrow screens (U1/U5).
        val fontScale = LocalDensity.current.fontScale
        BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
            val stackButtons = maxWidth < (320.dp * fontScale.coerceAtLeast(1f))
            if (stackButtons) {
                Column(
                    modifier = Modifier.fillMaxWidth(),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s3),
                ) {
                    PmSecondaryButton(
                        label = stringResource(R.string.import_from_file),
                        iconRes = R.drawable.ic_pm_folder,
                        enabled = !importState.importing,
                        onClick = callbacks.onOpenFile,
                        fillWidth = true,
                    )
                    PmSecondaryButton(
                        label = stringResource(R.string.action_paste),
                        iconRes = R.drawable.ic_pm_copy,
                        enabled = !importState.importing,
                        onClick = {
                            val pasted = callbacks.onPasteFromClipboard()
                            if (!pasted.isNullOrBlank()) {
                                editorText = pasted
                            }
                        },
                        fillWidth = true,
                    )
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s4),
                ) {
                    PmSecondaryButton(
                        label = stringResource(R.string.import_from_file),
                        iconRes = R.drawable.ic_pm_folder,
                        enabled = !importState.importing,
                        onClick = callbacks.onOpenFile,
                        modifier = Modifier.weight(1f),
                    )
                    PmSecondaryButton(
                        label = stringResource(R.string.action_paste),
                        iconRes = R.drawable.ic_pm_copy,
                        enabled = !importState.importing,
                        onClick = {
                            val pasted = callbacks.onPasteFromClipboard()
                            if (!pasted.isNullOrBlank()) {
                                editorText = pasted
                            }
                        },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s5))

        // Import mode choice depending on single link / multi-link / JSON (D3).
        when {
            isJson -> {
                Text(
                    text = stringResource(R.string.import_json_preserves_hint),
                    style = PmType.Caption,
                )
            }
            isMultiLink -> {
                val modes = listOf(
                    ImportModeChoice.SINGLE_PROFILE,
                    ImportModeChoice.PER_SERVER,
                    ImportModeChoice.LIBRARY_ONLY,
                )
                val labels = listOf(
                    stringResource(R.string.import_mode_combined),
                    stringResource(R.string.import_mode_per_server),
                    stringResource(R.string.import_mode_library_only),
                )
                PmDropdownField(
                    label = stringResource(R.string.import_mode_label),
                    selectedText = labels[modes.indexOf(importState.multiMode).coerceAtLeast(0)],
                    options = labels,
                    onSelect = { idx -> callbacks.onSetMultiImportMode(modes[idx]) },
                )
            }
            else -> {
                // Single link default checkbox matching android-import.png: "Создать профиль для сервера".
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            onClick = { callbacks.onSetCreateProfileForSingle(!importState.createProfileForSingle) },
                        ),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    PmCheckbox(
                        checked = importState.createProfileForSingle,
                        onCheckedChange = callbacks.onSetCreateProfileForSingle,
                    )
                    Spacer(modifier = Modifier.width(PmSpace.s2))
                    Text(
                        text = stringResource(R.string.import_create_profile_for_server),
                        style = PmType.Body,
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s4))

        // Preview & line-numbered validation status (zero secret echo!).
        val preview = importState.preview
        if (!importState.hasBuffer) {
            Text(
                text = stringResource(R.string.import_preview_placeholder),
                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
            )
        } else {
            PmPanelCard(padding = PmSpace.s4) {
                if (importState.previewLoading && valResult == null) {
                    Text(
                        text = stringResource(R.string.import_checking_preview),
                        style = PmType.Caption.copy(color = PmColor.TextSecondary),
                    )
                }
                if (valResult != null) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        val dot = when {
                            valResult.valid -> DotKind.OK
                            importState.requiresExternalAck -> DotKind.WARNING
                            else -> DotKind.DANGER
                        }
                        PmStatusDot(kind = dot, size = 8.dp)
                        Spacer(modifier = Modifier.width(PmSpace.s3))
                        val lineText = when {
                            valResult.valid -> stringResource(
                                R.string.import_valid,
                                serversLabel(valResult.serverCount),
                                balanceModeLabel(valResult.balanceMode.ifEmpty { "single" }),
                            )
                            importState.requiresExternalAck -> stringResource(R.string.import_needs_ack)
                            else -> valResult.message.ifEmpty { stringResource(R.string.import_invalid) }
                        }
                        Text(
                            text = lineText,
                            style = PmType.BodySmall.copy(
                                color = when {
                                    valResult.valid -> PmColor.LevelInfo
                                    importState.requiresExternalAck -> PmColor.LevelWarn
                                    else -> PmColor.LevelError
                                },
                            ),
                            modifier = Modifier.weight(1f),
                        )
                    }
                }

                if (preview != null && preview.items.isNotEmpty()) {
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    preview.items.forEach { item ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 3.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = "#${item.line}",
                                style = PmType.MonoSmall,
                            )
                            Spacer(modifier = Modifier.width(PmSpace.s3))
                            Text(
                                text = if (item.error.isNotEmpty()) item.error else item.name,
                                style = PmType.BodySmall.copy(
                                    color = if (item.error.isNotEmpty()) PmColor.LevelError else PmColor.TextPrimary,
                                ),
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (item.duplicate) {
                                Spacer(modifier = Modifier.width(PmSpace.s2))
                                PmMonoBadge(
                                    text = stringResource(R.string.import_duplicate_badge),
                                    color = PmColor.LevelWarn,
                                )
                            }
                        }
                    }
                }

                if (preview != null && preview.errors.isNotEmpty()) {
                    Spacer(modifier = Modifier.height(PmSpace.s3))
                    preview.errors.forEach { errItem ->
                        Text(
                            text = stringResource(R.string.import_line_error, errItem.line, errItem.error),
                            style = PmType.Caption.copy(color = PmColor.LevelError),
                        )
                    }
                }
            }
        }

        if (importState.requiresExternalAck) {
            Spacer(modifier = Modifier.height(PmSpace.s4))
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = { callbacks.onExternalAckChange(!importState.externalAckChecked) },
                    ),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PmCheckbox(
                    checked = importState.externalAckChecked,
                    onCheckedChange = callbacks.onExternalAckChange,
                )
                Spacer(modifier = Modifier.width(PmSpace.s2))
                Text(
                    text = stringResource(
                        R.string.import_allow_external,
                        importState.externalListenAddress.ifEmpty { stringResource(R.string.import_external_fallback) },
                    ),
                    style = PmType.Caption.copy(color = PmColor.TextPrimary),
                    modifier = Modifier.weight(1f),
                )
            }
            if (importState.externalWithoutAuth) {
                Text(
                    text = stringResource(R.string.import_no_auth_warning),
                    style = PmType.Caption.copy(color = PmColor.LevelWarn),
                    modifier = Modifier.padding(start = PmSpace.s7, top = PmSpace.s1),
                )
            }
        }

        if (importState.hasBuffer && importState.pendingMemoryOnlyConfirm) {
            Spacer(modifier = Modifier.height(PmSpace.s4))
            PmPanelCard(borderColor = PmColor.LevelWarn) {
                Text(
                    text = stringResource(R.string.import_memory_only_warning),
                    style = PmType.Caption.copy(color = PmColor.LevelWarn),
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                FlowRow(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    PmSecondaryButton(
                        label = stringResource(R.string.import_keep_in_memory),
                        onClick = callbacks.onConfirmMemoryOnlyImport,
                    )
                    PmGhostButton(
                        label = stringResource(R.string.action_cancel),
                        onClick = {
                            editorText = ""
                            callbacks.onClearImport()
                        },
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s6))

        PmPrimaryButton(
            label = stringResource(if (importState.importing) R.string.action_importing else R.string.action_add),
            enabled = importState.canImport && !importState.pendingMemoryOnlyConfirm,
            onClick = callbacks.onCommitImport,
            fillWidth = true,
        )
    }
}
