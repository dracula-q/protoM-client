package dev.protom.client.ui

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.drawable.BitmapDrawable
import androidx.compose.foundation.Image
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
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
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
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.InstalledAppInfo
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitEditor
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.util.Locale

/**
 * Split-tunnel domains & CIDR section rendered inside the combined "Domains & sets" tab.
 * State is hoisted by RoutesScreen so switching tabs never loses an unsaved draft.
 */
@Composable
internal fun RoutesDomainsSectionContent(
    uiState: ClientUiState,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    draft: SplitDomainsDraft,
    onDraftChange: (SplitDomainsDraft) -> Unit,
    imeVisible: Boolean,
    modifier: Modifier = Modifier,
) {
    val modes = listOf(SplitTunnelMode.DISABLED, SplitTunnelMode.EXCLUDE, SplitTunnelMode.INCLUDE)
    val modeLabels = listOf(
        stringResource(R.string.routes_split_mode_disabled),
        stringResource(R.string.routes_split_mode_exclude),
        stringResource(R.string.routes_split_mode_include),
    )
    val selectedModeIndex = modes.indexOf(draft.mode).coerceAtLeast(0)
    val modeDescription = when (draft.mode) {
        SplitTunnelMode.DISABLED -> stringResource(R.string.routes_split_desc_disabled)
        SplitTunnelMode.EXCLUDE -> stringResource(R.string.routes_split_desc_exclude)
        SplitTunnelMode.INCLUDE -> stringResource(R.string.routes_split_desc_include)
    }
    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
    ) {
        Column(modifier = Modifier.fillMaxWidth()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                Text(
                    text = stringResource(R.string.routes_domains_mode_label),
                    style = PmType.Caption,
                )
                PmCompactDropdown(
                    selectedText = modeLabels[selectedModeIndex],
                    options = modeLabels,
                    onSelect = { idx -> onDraftChange(draft.copy(mode = modes[idx])) },
                )
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = modeDescription,
                style = PmType.Caption,
            )
        }

        Column(modifier = Modifier.fillMaxWidth()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = stringResource(R.string.routes_domains_section),
                    style = PmType.SectionSmall,
                    modifier = Modifier.weight(1f),
                )
                PmMonoBadge(text = draft.domains.size.toString(), color = PmColor.TextSecondary)
            }
            Spacer(modifier = Modifier.height(PmSpace.s1))
            Text(
                text = stringResource(R.string.routes_domains_hint),
                style = PmType.CaptionSmall,
            )
            Spacer(modifier = Modifier.height(PmSpace.s2))
            RoutesListEditor(
                items = draft.domains,
                placeholder = stringResource(R.string.routes_domains_placeholder),
                emptyText = stringResource(R.string.routes_domains_empty),
                invalidText = stringResource(R.string.routes_domains_invalid),
                duplicateText = stringResource(R.string.routes_domains_duplicate),
                normalize = RoutesSplitTunnelLogic::normalizeDomainEntry,
                duplicateKey = RoutesSplitTunnelLogic::domainDuplicateKey,
                onAdd = { onDraftChange(draft.copy(domains = draft.domains + it)) },
                onRemove = { item -> onDraftChange(draft.copy(domains = draft.domains - item)) },
                testTagPrefix = "routes_domains",
            )
        }

        Column(modifier = Modifier.fillMaxWidth()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = stringResource(R.string.routes_cidrs_section),
                    style = PmType.SectionSmall,
                    modifier = Modifier.weight(1f),
                )
                PmMonoBadge(text = draft.cidrs.size.toString(), color = PmColor.TextSecondary)
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            RoutesListEditor(
                items = draft.cidrs,
                placeholder = stringResource(R.string.routes_cidrs_placeholder),
                emptyText = stringResource(R.string.routes_cidrs_empty),
                invalidText = stringResource(R.string.routes_cidrs_invalid),
                duplicateText = stringResource(R.string.routes_cidrs_duplicate),
                normalize = RoutesSplitTunnelLogic::normalizeCidrEntry,
                duplicateKey = RoutesSplitTunnelLogic::cidrDuplicateKey,
                onAdd = { onDraftChange(draft.copy(cidrs = draft.cidrs + it)) },
                onRemove = { item -> onDraftChange(draft.copy(cidrs = draft.cidrs - item)) },
                testTagPrefix = "routes_cidrs",
            )
        }

    }
}

@Composable
private fun RoutesListEditor(
    items: List<String>,
    placeholder: String,
    emptyText: String,
    invalidText: String,
    duplicateText: String,
    normalize: (String) -> String?,
    duplicateKey: (String) -> String,
    onAdd: (String) -> Unit,
    onRemove: (String) -> Unit,
    testTagPrefix: String,
    modifier: Modifier = Modifier,
) {
    var draft by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    val keyboardController = LocalSoftwareKeyboardController.current
    val focusManager = LocalFocusManager.current
    val submit: () -> Unit = {
        val raw = draft.trim()
        if (raw.isNotEmpty()) {
            val normalized = normalize(raw)
            when {
                normalized == null -> error = invalidText
                items.any { duplicateKey(it) == duplicateKey(normalized) } -> error = duplicateText
                else -> {
                    onAdd(normalized)
                    draft = ""
                    error = null
                    focusManager.clearFocus()
                    keyboardController?.hide()
                }
            }
        }
    }
    Column(modifier = modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmTextInput(
                value = draft,
                onValueChange = {
                    draft = it
                    error = null
                },
                placeholder = placeholder,
                isError = error != null,
                mono = true,
                keyboardType = KeyboardType.Uri,
                imeAction = ImeAction.Done,
                onImeAction = submit,
                modifier = Modifier
                    .weight(1f)
                    .testTag("${testTagPrefix}_input"),
            )
            Spacer(modifier = Modifier.width(PmSpace.s2))
            PmGhostButton(
                label = stringResource(R.string.action_add),
                enabled = draft.isNotBlank(),
                onClick = submit,
                modifier = Modifier.testTag("${testTagPrefix}_add"),
            )
        }
        if (error != null) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = error.orEmpty(),
                style = PmType.Caption.copy(color = PmColor.StatusDanger),
            )
        }
        Spacer(modifier = Modifier.height(PmSpace.s2))
        if (items.isEmpty()) {
            Text(
                text = emptyText,
                style = PmType.Caption.copy(color = PmColor.TextDisabled),
                modifier = Modifier.padding(vertical = PmSpace.s2),
            )
        } else {
            items.forEachIndexed { idx, item ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = PmSize.TouchTargetMin),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = item,
                        style = PmType.MonoBody,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    PmGhostButton(
                        label = stringResource(R.string.action_remove),
                        tint = PmColor.LevelError,
                        onClick = { onRemove(item) },
                    )
                }
                if (idx < items.lastIndex) PmHairlineDivider()
            }
        }
    }
}

/**
 * Compact, responsive Apps tab:
 *  - Search stays pinned above the scrolling list (never pushed off-screen by IME).
 *  - Controls/notes live inside the list header and collapse while searching/typing.
 *  - Landscape/short panes switch to a side-pane layout so the app list gets full height.
 *  - Footer keeps selected count and Save visible without hiding the list.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun AppsSplitPane(
    uiState: ClientUiState,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    imeVisible: Boolean,
    appsDraft: SplitAppsDraft? = null,
    appsSubmitted: SplitAppsDraft? = null,
    onAppsDraftChange: (SplitAppsDraft?) -> Unit = {},
    onAppsSubmitted: (SplitAppsDraft?) -> Unit = {},
    modifier: Modifier = Modifier,
) {
    val persisted = uiState.settings.splitTunnel
    val effectiveDraft = appsDraft?.followMode(persisted.mode) ?: SplitAppsDraft(persisted.mode, persisted.apps)
    val draftMode = effectiveDraft.mode
    val draftApps = effectiveDraft.apps
    val hasUnsaved = effectiveDraft.mode != persisted.mode || effectiveDraft.apps != persisted.apps
    val saveSession = rememberSaveCommitSession(
        key = "apps-split",
        dirty = hasUnsaved,
        fingerprint = effectiveDraft,
        ack = uiState.persistAckFor(SplitEditor.APPS.ackChannel),
        channel = SplitEditor.APPS.ackChannel,
    )
    val selectionEnabled = RoutesSplitTunnelLogic.appSelectionEnabled(draftMode)
    fun updateDraft(nextMode: SplitTunnelMode = draftMode, nextApps: List<String> = draftApps) {
        // In DISABLED mode the remembered selection is preserved untouched; toggling
        // or clearing apps is only allowed in EXCLUDE/INCLUDE modes.
        val safeApps = if (RoutesSplitTunnelLogic.appSelectionEnabled(nextMode)) nextApps else draftApps
        val next = effectiveDraft.copy(mode = nextMode, apps = safeApps)
        onAppsDraftChange(
            if (shouldKeepExplicitDraft(next.matches(persisted), appsSubmitted != null)) next else null,
        )
    }
    var query by remember { mutableStateOf("") }
    var selectedFirst by remember { mutableStateOf(false) }
    var showDetails by remember { mutableStateOf(false) }
    val sideListState = rememberLazyListState()
    val portraitListState = rememberLazyListState()

    LaunchedEffect(Unit) {
        if (!uiState.installedAppsCatalogKnown && !uiState.loadingInstalledApps) {
            callbacks.onRefreshInstalledApps()
        }
    }

    val installedPkgSet = remember(uiState.installedApps) {
        uiState.installedApps.mapTo(HashSet()) { it.packageName }
    }
    val catalogMessage = when {
        uiState.installedAppsCatalogKnown -> null
        uiState.installedAppsLoadFailed -> R.string.apps_catalog_unavailable
        else -> R.string.split_apps_loading
    }
    val uninstalledSelected = remember(uiState.installedAppsCatalogKnown, draftApps, installedPkgSet, query) {
        RoutesSplitTunnelLogic.missingSavedApps(uiState.installedAppsCatalogKnown, draftApps, installedPkgSet, query)
    }
    val visibleUninstalledSelected = remember(draftMode, uninstalledSelected) {
        RoutesSplitTunnelLogic.visibleUninstalledSelected(draftMode, uninstalledSelected)
    }
    val selectedSet = remember(draftApps, draftMode) {
        RoutesSplitTunnelLogic.visibleSelectedApps(draftMode, draftApps)
    }
    val sortSelectedFirst = RoutesSplitTunnelLogic.effectiveSelectedFirst(draftMode, selectedFirst)
    val filtered = remember(uiState.installedApps, query, sortSelectedFirst, selectedSet) {
        val q = query.trim().lowercase(Locale.ROOT)
        val matched = uiState.installedApps.filter { app ->
            q.isEmpty() ||
                app.label.lowercase(Locale.ROOT).contains(q) ||
                app.packageName.lowercase(Locale.ROOT).contains(q)
        }
        if (sortSelectedFirst) {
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
    val selectedModeIndex = modes.indexOf(draftMode).coerceAtLeast(0)
    val caption = when (draftMode) {
        SplitTunnelMode.DISABLED -> stringResource(R.string.split_caption_off)
        SplitTunnelMode.EXCLUDE -> stringResource(R.string.apps_caption_exclude)
        SplitTunnelMode.INCLUDE -> stringResource(R.string.apps_caption_include)
    }
    val detailsNote = stringResource(R.string.apps_vpn_filter_note)
    val includeWarning = if (draftMode == SplitTunnelMode.INCLUDE && draftApps.isEmpty()) {
        stringResource(
            if (persisted.domains.isNotEmpty() || persisted.cidrs.isNotEmpty()) {
                R.string.apps_empty_include_destinations_only
            } else {
                R.string.apps_empty_include_warning
            },
        )
    } else {
        null
    }
    val keyboardController = LocalSoftwareKeyboardController.current
    val focusManager = LocalFocusManager.current
    val dismissKeyboard: () -> Unit = {
        focusManager.clearFocus()
        keyboardController?.hide()
        Unit
    }
    val saveDraft: () -> Unit = {
        if (appsSubmitted == null && saveSession.begin(effectiveDraft)) {
            onAppsSubmitted(effectiveDraft)
            callbacks.onSaveSplitEdit(
                SplitEditor.APPS, persisted,
                RoutesSplitTunnelLogic.mergeAppsDraft(
                    persisted = persisted,
                    mode = draftMode,
                    apps = draftApps,
                )
            )
        }
    }
    val hideControls = imeVisible || query.isNotBlank()

    BoxWithConstraints(modifier = modifier.fillMaxWidth()) {
        val useSideLayout = maxWidth >= 480.dp && maxWidth > maxHeight && maxHeight < 460.dp
        if (useSideLayout) {
            // Clearing the search must bring the full list back to the top
            // instead of keeping the last filtered package as the scroll anchor.
            LaunchedEffect(query, hideControls) {
                if (query.isBlank() && !hideControls) {
                    withFrameNanos { }
                    // requestScrollToItem applies on the next remeasure. scrollToItem
                    // forces layout immediately and can crash if a measure is already running.
                    sideListState.requestScrollToItem(0)
                }
            }
            Row(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(horizontal = gutter),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s4),
            ) {
                Column(
                    modifier = Modifier
                        .width(236.dp)
                        .fillMaxHeight()
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
                ) {
                    AppsSearchBar(
                        query = query,
                        onQueryChange = { query = it },
                        onClearQuery = { query = "" },
                        onRefresh = callbacks.onRefreshInstalledApps,
                        refreshEnabled = !uiState.loadingInstalledApps,
                        onSearchAction = dismissKeyboard,
                    )
                    if (!hideControls) {
                        AppsControls(
                            draftMode = draftMode,
                            modes = modes,
                            modeLabels = modeLabels,
                            selectedModeIndex = selectedModeIndex,
                            onSelectMode = { updateDraft(nextMode = it) },
                            selectionEnabled = selectionEnabled,
                            selectedFirst = sortSelectedFirst,
                            onToggleSelectedFirst = {
                                if (selectionEnabled) selectedFirst = !selectedFirst
                            },
                            hasSelection = draftApps.isNotEmpty(),
                            onClearSelection = {
                                if (selectionEnabled) updateDraft(nextApps = emptyList())
                            },
                            showDetails = showDetails,
                            onToggleDetails = { showDetails = !showDetails },
                            caption = caption,
                            detailsNote = detailsNote,
                            includeWarning = includeWarning,
                        )
                    }
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    AppsFooter(
                        mode = draftMode,
                        draftApps = draftApps,
                        hasUnsaved = hasUnsaved,
                        saving = saveSession.saving || appsSubmitted != null,
                        onSave = saveDraft,
                        stacked = true,
                    )
                }
                LazyColumn(
                    state = sideListState,
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxHeight(),
                    contentPadding = PaddingValues(top = PmSpace.s1, bottom = PmSpace.s1),
                ) {
                    appsListItems(
                        catalogMessage = catalogMessage,
                        uninstalledSelected = visibleUninstalledSelected,
                        filtered = filtered,
                        selectedSet = selectedSet,
                        selectionEnabled = selectionEnabled,
                        onRemoveUninstalled = { pkg ->
                            if (selectionEnabled) updateDraft(nextApps = draftApps - pkg)
                        },
                        onToggleApp = { pkg, nextChecked ->
                            if (selectionEnabled) {
                                updateDraft(
                                    nextApps = if (nextChecked) {
                                        if (pkg in draftApps) draftApps else draftApps + pkg
                                    } else {
                                        draftApps - pkg
                                    }
                                )
                            }
                        },
                    )
                }
            }
        } else {
            // Clearing the search must bring the full list back to the top
            // instead of keeping the last filtered package as the scroll anchor.
            LaunchedEffect(query, hideControls) {
                if (query.isBlank() && !hideControls) {
                    withFrameNanos { }
                    // requestScrollToItem applies on the next remeasure. scrollToItem
                    // forces layout immediately and can crash if a measure is already running.
                    portraitListState.requestScrollToItem(0)
                }
            }
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(horizontal = gutter),
            ) {
                Spacer(modifier = Modifier.height(if (imeVisible) PmSpace.s2 else PmSpace.s3))
                AppsSearchBar(
                    query = query,
                    onQueryChange = { query = it },
                    onClearQuery = { query = "" },
                    onRefresh = callbacks.onRefreshInstalledApps,
                    refreshEnabled = !uiState.loadingInstalledApps,
                    onSearchAction = dismissKeyboard,
                )
                LazyColumn(
                    state = portraitListState,
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxWidth(),
                    contentPadding = PaddingValues(top = PmSpace.s2, bottom = PmSpace.s2),
                ) {
                    if (!hideControls) {
                        item(key = "apps-controls") {
                            AppsControls(
                                draftMode = draftMode,
                                modes = modes,
                                modeLabels = modeLabels,
                                selectedModeIndex = selectedModeIndex,
                                onSelectMode = { updateDraft(nextMode = it) },
                                selectionEnabled = selectionEnabled,
                                selectedFirst = sortSelectedFirst,
                                onToggleSelectedFirst = {
                                    if (selectionEnabled) selectedFirst = !selectedFirst
                                },
                                hasSelection = draftApps.isNotEmpty(),
                                onClearSelection = {
                                    if (selectionEnabled) updateDraft(nextApps = emptyList())
                                },
                                showDetails = showDetails,
                                onToggleDetails = { showDetails = !showDetails },
                                caption = caption,
                                detailsNote = detailsNote,
                                includeWarning = includeWarning,
                            )
                        }
                    }
                    appsListItems(
                        catalogMessage = catalogMessage,
                        uninstalledSelected = visibleUninstalledSelected,
                        filtered = filtered,
                        selectedSet = selectedSet,
                        selectionEnabled = selectionEnabled,
                        onRemoveUninstalled = { pkg ->
                            if (selectionEnabled) updateDraft(nextApps = draftApps - pkg)
                        },
                        onToggleApp = { pkg, nextChecked ->
                            if (selectionEnabled) {
                                updateDraft(
                                    nextApps = if (nextChecked) {
                                        if (pkg in draftApps) draftApps else draftApps + pkg
                                    } else {
                                        draftApps - pkg
                                    }
                                )
                            }
                        },
                    )
                }
                PmHairlineDivider(color = PmColor.LineDefault)
                AppsFooter(
                    mode = draftMode,
                    draftApps = draftApps,
                    hasUnsaved = hasUnsaved,
                    saving = saveSession.saving || appsSubmitted != null,
                    onSave = saveDraft,
                    stacked = false,
                )
            }
        }
    }
}

@Composable
private fun AppsSearchBar(
    query: String,
    onQueryChange: (String) -> Unit,
    onClearQuery: () -> Unit,
    onRefresh: () -> Unit,
    refreshEnabled: Boolean,
    onSearchAction: () -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PmTextInput(
            value = query,
            onValueChange = onQueryChange,
            placeholder = stringResource(R.string.split_apps_search),
            leadingIcon = R.drawable.ic_pm_search,
            imeAction = ImeAction.Search,
            onImeAction = onSearchAction,
            modifier = Modifier
                .weight(1f)
                .testTag("apps_search"),
        )
        if (query.isNotEmpty()) {
            PmIconButton(
                iconRes = R.drawable.ic_pm_close,
                contentDescription = stringResource(R.string.action_clear),
                onClick = onClearQuery,
                iconSize = 20.dp,
            )
        } else {
            PmIconButton(
                iconRes = R.drawable.ic_pm_refresh,
                contentDescription = stringResource(R.string.action_refresh),
                enabled = refreshEnabled,
                onClick = onRefresh,
                iconSize = 20.dp,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AppsControls(
    draftMode: SplitTunnelMode,
    modes: List<SplitTunnelMode>,
    modeLabels: List<String>,
    selectedModeIndex: Int,
    onSelectMode: (SplitTunnelMode) -> Unit,
    selectionEnabled: Boolean,
    selectedFirst: Boolean,
    onToggleSelectedFirst: () -> Unit,
    hasSelection: Boolean,
    onClearSelection: () -> Unit,
    showDetails: Boolean,
    onToggleDetails: () -> Unit,
    caption: String,
    detailsNote: String,
    includeWarning: String?,
) {
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
    ) {
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            PmCompactDropdown(
                selectedText = modeLabels[selectedModeIndex],
                options = modeLabels,
                onSelect = { idx -> onSelectMode(modes[idx]) },
            )
            PmGhostButton(
                label = stringResource(R.string.apps_selected_first),
                enabled = selectionEnabled,
                active = selectionEnabled && selectedFirst,
                onClick = onToggleSelectedFirst,
            )
            if (hasSelection) {
                PmGhostButton(
                    label = stringResource(R.string.apps_clear_selection),
                    enabled = selectionEnabled,
                    onClick = onClearSelection,
                )
            }
            PmIconButton(
                iconRes = R.drawable.ic_pm_info,
                contentDescription = stringResource(R.string.routes_apps_details_toggle),
                tint = if (showDetails) PmColor.AccentBase else PmColor.TextSecondary,
                onClick = onToggleDetails,
            )
        }
        Text(
            text = caption,
            style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
        )
        PmDisclosure(showDetails) {
            Text(
                text = detailsNote,
                style = PmType.CaptionSmall,
            )
        }
        if (includeWarning != null) {
            Text(
                text = includeWarning,
                style = PmType.Caption.copy(color = PmColor.LevelWarn),
            )
        }
    }
}

@Composable
private fun AppsFooter(
    mode: SplitTunnelMode,
    draftApps: List<String>,
    hasUnsaved: Boolean,
    saving: Boolean,
    onSave: () -> Unit,
    stacked: Boolean,
) {
    val countText = when {
        !RoutesSplitTunnelLogic.appFooterCountVisible(mode) -> stringResource(R.string.apps_disabled_summary)
        draftApps.isEmpty() -> stringResource(R.string.split_apps_none_selected)
        else -> pluralStringResource(R.plurals.apps_selected, draftApps.size, draftApps.size)
    }
    val prefix = if (hasUnsaved) "${stringResource(R.string.routes_unsaved_changes)} · " else ""
    val summary = "$prefix$countText"
    if (stacked) {
        Column(
            modifier = Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            Text(
                text = summary,
                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            SaveCommitPrimaryButton(
                dirty = hasUnsaved,
                saving = saving,
                canSubmit = hasUnsaved,
                onSave = onSave,
                fillWidth = true,
                modifier = Modifier.testTag("apps_save"),
            )
        }
    } else {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = PmSpace.s2),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = summary,
                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Spacer(modifier = Modifier.width(PmSpace.s2))
            SaveCommitPrimaryButton(
                dirty = hasUnsaved,
                saving = saving,
                canSubmit = hasUnsaved,
                onSave = onSave,
                modifier = Modifier.testTag("apps_save"),
            )
        }
    }
}

private fun LazyListScope.appsListItems(
    catalogMessage: Int?,
    uninstalledSelected: List<String>,
    filtered: List<InstalledAppInfo>,
    selectedSet: Set<String>,
    selectionEnabled: Boolean,
    onRemoveUninstalled: (String) -> Unit,
    onToggleApp: (String, Boolean) -> Unit,
) {
    when {
        catalogMessage != null -> {
            item(key = "apps-loading") {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = PmSpace.s8),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(text = stringResource(catalogMessage), style = PmType.Caption)
                }
            }
            return
        }
        filtered.isEmpty() && uninstalledSelected.isEmpty() -> {
            item(key = "apps-empty") {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = PmSpace.s8),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(text = stringResource(R.string.split_apps_empty), style = PmType.Caption)
                }
            }
            return
        }
    }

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
                onRemove = { onRemoveUninstalled(pkg) },
            )
            if (idx < uninstalledSelected.lastIndex || filtered.isNotEmpty()) {
                PmHairlineDivider(color = PmColor.LineSubtle)
            }
        }
    }
    itemsIndexed(filtered, key = { _, app -> app.packageName }) { idx, app ->
        AppSplitRow(
            app = app,
            checked = selectionEnabled && app.packageName in selectedSet,
            enabled = selectionEnabled,
            onToggle = { nextChecked -> if (selectionEnabled) onToggleApp(app.packageName, nextChecked) },
        )
        if (idx < filtered.lastIndex) {
            PmHairlineDivider(color = PmColor.LineSubtle)
        }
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
            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
            .padding(vertical = PmSpace.s1),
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
    enabled: Boolean,
    onToggle: (Boolean) -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
            .toggleable(
                value = enabled && checked,
                enabled = enabled,
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                role = Role.Checkbox,
                onValueChange = { if (enabled) onToggle(it) },
            )
            .padding(vertical = PmSpace.s1),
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
        PmCheckbox(
            checked = enabled && checked,
            enabled = enabled,
            onCheckedChange = { if (enabled) onToggle(it) },
        )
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
