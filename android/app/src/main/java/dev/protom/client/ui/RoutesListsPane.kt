package dev.protom.client.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.protom.client.R
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ProfileRuleSetLinkUi
import dev.protom.client.state.RuleSetUi
import java.util.Locale

/**
 * Combined "Domains & sets" tab:
 *  - split-tunnel domains / CIDR lists with a sticky Save footer and preserved drafts;
 *  - selected-profile ready templates, catalog update, rule-set checkboxes and data updates;
 *  - update catalog (index) and rule-set data downloads are clearly separate actions.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun RoutesListsPane(
    uiState: ClientUiState,
    callbacks: RoutesScreenCallbacks,
    gutter: Dp,
    imeVisible: Boolean,
    showNewSetEditor: Boolean,
    newSetDraft: NewSetDraftHolder,
    setEditDraft: RuleSetEditDraftHolder,
    onDismissNewSet: () -> Unit,
    addRequestKey: Int,
    domainsDraft: SplitDomainsDraft?,
    onDomainsDraftChange: (SplitDomainsDraft?) -> Unit,
    modifier: Modifier = Modifier,
) {
    val persistedSplit = uiState.settings.splitTunnel
    val domains = domainsDraft ?: SplitDomainsDraft(
        mode = persistedSplit.mode,
        domains = persistedSplit.domains,
        cidrs = persistedSplit.cidrs,
    )
    val domainsHasUnsaved = domains.mode != persistedSplit.mode ||
        domains.domains != persistedSplit.domains ||
        domains.cidrs != persistedSplit.cidrs
    fun updateDomains(next: SplitDomainsDraft) {
        onDomainsDraftChange(if (next.matches(persistedSplit)) null else next)
    }

    val selectedProfile = uiState.editingRoutesProfile ?: uiState.activeProfile ?: uiState.profiles.firstOrNull()
    val detail = uiState.editingProfileDetail?.takeIf { it.id == selectedProfile?.id }
    val linkByRuleSetId = remember(detail?.ruleSetLinks) {
        detail?.ruleSetLinks.orEmpty().associateBy { it.ruleSetId }
    }
    val isRussian = RouteRuleEditorLogic.isRussianLocale(uiState.settings.language)
    val presets = uiState.routingPresets.ifEmpty { RouteRuleEditorLogic.DEFAULT_ROUTING_PRESETS }
    var presetMatchesOnly by remember { mutableStateOf(false) }
    var selectedCountryIdx by remember { mutableIntStateOf(0) }
    var showAdvanced by remember { mutableStateOf(false) }
    var catalogSearch by remember { mutableStateOf(uiState.routingCatalogQuery) }
    var expandedSetIds by remember { mutableStateOf(setOf<String>()) }
    var domainsExpanded by remember { mutableStateOf(false) }
    var catalogExpanded by remember { mutableStateOf(false) }
    var searchExpanded by remember { mutableStateOf(uiState.routingCatalogQuery.isNotBlank()) }
    val editingSetId = setEditDraft.editingSetId
    val editLines = setEditDraft.lines
    val editRemoteUrl = setEditDraft.remoteUrl
    val listState = rememberLazyListState()
    val newSetNameFocus = remember { FocusRequester() }

    LaunchedEffect(addRequestKey) {
        if (addRequestKey > 0 && showNewSetEditor) {
            listState.scrollToItem(0)
            withFrameNanos { }
            runCatching { newSetNameFocus.requestFocus() }
        }
    }

    val countries = listOf("Russia", "Iran", "China")
    val countryLabels = listOf(
        stringResource(R.string.routes_country_russia),
        stringResource(R.string.routes_country_iran),
        stringResource(R.string.routes_country_china),
    )
    val mirrors = listOf("direct", "jsdelivr_fastly", "jsdelivr_cf")
    val mirrorLabels = listOf(
        stringResource(R.string.ruleset_mirror_github),
        stringResource(R.string.ruleset_mirror_fastly),
        stringResource(R.string.ruleset_mirror_cf),
    )
    val selectedMirrorIdx = mirrors.indexOf(uiState.settings.ruleSetMirror).coerceAtLeast(0)
    val filteredSets = remember(uiState.ruleSets, catalogSearch, isRussian) {
        val q = catalogSearch.trim().lowercase(Locale.ROOT)
        if (q.isEmpty()) {
            uiState.ruleSets
        } else {
            uiState.ruleSets.filter { rs ->
                rs.name.lowercase(Locale.ROOT).contains(q) ||
                    rs.id.lowercase(Locale.ROOT).contains(q) ||
                    rs.description.lowercase(Locale.ROOT).contains(q) ||
                    rs.localizedCoverageSummary(isRussian).lowercase(Locale.ROOT).contains(q)
            }
        }
    }
    val activeSessionProfile = uiState.activeSessionProfile
    val editingDiffers = activeSessionProfile != null && selectedProfile != null &&
        activeSessionProfile.id != selectedProfile.id
    val singleServer = RoutesScreenLogic.singleServerName(selectedProfile?.serverNames.orEmpty())
    val persistedDefault = detail?.routing?.defaultAction?.ifBlank { "proxy" } ?: "proxy"
    val activePreset = presets.firstOrNull { it.id == detail?.activePresetId }
    val layers = detail?.routingLayers.orEmpty()
    val catalogSummary = listOfNotNull(
        activePreset?.localizedName(isRussian)?.takeIf { it.isNotBlank() },
        if (layers.isNotEmpty()) stringResource(R.string.routes_layers_count, layers.size) else null,
    ).joinToString(" · ")

    Column(modifier = modifier.fillMaxWidth()) {
        LazyColumn(
            state = listState,
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .testTag("routes_lists_scroll"),
            contentPadding = PaddingValues(
                start = gutter,
                end = gutter,
                top = if (imeVisible) PmSpace.s2 else PmSpace.s3,
                bottom = PmSpace.s4,
            ),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s4),
        ) {
            if (showNewSetEditor) {
                item(key = "new-set-editor") {
                    NewSetEditorCard(
                        newSetDraft = newSetDraft,
                        nameFocusRequester = newSetNameFocus,
                        callbacks = callbacks,
                        onSaved = {
                            newSetDraft.reset()
                            onDismissNewSet()
                        },
                        onCancel = onDismissNewSet,
                    )
                }
            }

            item(key = "lists-profile-selector") {
                PmPanelCard(padding = PmSpace.s4) {
                    PmDropdownField(
                        label = stringResource(R.string.routes_profile_label),
                        selectedText = selectedProfile?.name ?: "",
                        options = uiState.profiles.map { it.name },
                        onSelect = { idx -> callbacks.onSelectProfile(uiState.profiles[idx].id) },
                    )
                    Spacer(modifier = Modifier.height(PmSpace.s2))
                    Text(
                        text = "${stringResource(R.string.routes_other_traffic_title)}: ${
                            outboundActionLabel(persistedDefault, singleServer)
                        }",
                        style = PmType.CaptionSmall,
                    )
                    if (activeSessionProfile != null) {
                        Spacer(modifier = Modifier.height(PmSpace.s1))
                        Text(
                            text = stringResource(R.string.routes_active_session_label, activeSessionProfile.name),
                            style = PmType.CaptionSmall.copy(color = PmColor.AccentBase),
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    if (editingDiffers) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        Text(
                            text = stringResource(R.string.routes_editing_differs_from_active),
                            style = PmType.CaptionSmall.copy(color = PmColor.LevelWarn),
                        )
                    }
                }
            }

            item(key = "sets-header") {
                Column(modifier = Modifier.fillMaxWidth()) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            text = stringResource(R.string.routes_lists_sets_section),
                            style = PmType.SectionSmall,
                            modifier = Modifier.weight(1f),
                        )
                        PmIconButton(
                            iconRes = R.drawable.ic_pm_search,
                            contentDescription = stringResource(R.string.action_search),
                            active = searchExpanded || catalogSearch.isNotBlank(),
                            onClick = { searchExpanded = !searchExpanded },
                            iconSize = 18.dp,
                        )
                    }
                    if (searchExpanded || catalogSearch.isNotBlank()) {
                        Spacer(modifier = Modifier.height(PmSpace.s2))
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
                    }
                }
            }

            if (uiState.routingCatalog.isNotEmpty() && catalogSearch.isNotBlank()) {
                item(key = "catalog-results") {
                    PmPanelCard(padding = PmSpace.s4) {
                        Text(
                            text = stringResource(R.string.routes_catalog_results),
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
                                if (entry.domainCount > 0 || entry.cidrCount > 0) {
                                    Text(
                                        text = stringResource(R.string.routes_catalog_counts, entry.domainCount, entry.cidrCount),
                                        style = PmType.CaptionSmall,
                                    )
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
                                    PmSmallPrimaryButton(
                                        label = stringResource(R.string.ruleset_action_attach),
                                        onClick = {
                                            if (entry.kind == "preset" || entry.kind == "throne") {
                                                callbacks.onApplyRoutingLayer(selectedProfile.id, entry.id, true, "")
                                            } else {
                                                callbacks.onSetProfileRuleSetLink(
                                                    selectedProfile.id,
                                                    ProfileRuleSetLinkUi(
                                                        ruleSetId = entry.id,
                                                        enabled = true,
                                                        action = entry.defaultAction.ifBlank { "direct" },
                                                    ),
                                                )
                                            }
                                        },
                                    )
                                }
                            }
                            if (idx < uiState.routingCatalog.take(12).lastIndex) {
                                PmHairlineDivider(color = PmColor.LineSubtle)
                            }
                        }
                    }
                }
            }

            if (filteredSets.isEmpty()) {
                item(key = "sets-empty") {
                    Text(text = stringResource(R.string.rulesets_empty), style = PmType.Caption)
                }
            }

            items(
                count = filteredSets.size,
                key = { idx -> "set-${filteredSets[idx].id}" },
            ) { idx ->
                val rs = filteredSets[idx]
                val isEditing = editingSetId == rs.id
                val profileLink = linkByRuleSetId[rs.id]
                val attached = RoutesScreenLogic.isRuleSetAttached(profileLink, rs.attachmentStatus)
                val checked = RoutesScreenLogic.ruleSetChecked(profileLink, rs.attachmentStatus, rs.enabled)
                val expanded = rs.id in expandedSetIds || isEditing
                val hasRemoteSource = RoutesScreenLogic.ruleSetUpdateVisible(rs)
                RuleSetCard(
                    rs = rs,
                    selectedProfileId = selectedProfile?.id,
                    profileLink = profileLink,
                    attached = attached,
                    checked = checked,
                    expanded = expanded,
                    isEditing = isEditing,
                    isRussian = isRussian,
                    loading = uiState.ruleSetRemoteLoading,
                    remotePreview = uiState.ruleSetRemotePreview?.takeIf { it.ruleSetId == rs.id },
                    editLines = editLines,
                    editRemoteUrl = editRemoteUrl,
                    onEditLinesChange = { setEditDraft.lines = it },
                    onEditRemoteUrlChange = { setEditDraft.remoteUrl = it },
                    onToggleChecked = { nextChecked ->
                        val pid = selectedProfile?.id ?: return@RuleSetCard
                        if (nextChecked) {
                            if (profileLink != null) {
                                callbacks.onSetProfileRuleSetLink(pid, profileLink.copy(enabled = true))
                            } else {
                                callbacks.onAttachRuleSet(pid, rs.id, true)
                            }
                        } else {
                            if (profileLink != null) {
                                callbacks.onSetProfileRuleSetLink(pid, profileLink.copy(enabled = false))
                            } else {
                                callbacks.onAttachRuleSet(pid, rs.id, false)
                            }
                        }
                    },
                    onToggleExpanded = {
                        expandedSetIds = if (rs.id in expandedSetIds) expandedSetIds - rs.id else expandedSetIds + rs.id
                    },
                    onDetach = {
                        val pid = selectedProfile?.id ?: return@RuleSetCard
                        callbacks.onAttachRuleSet(pid, rs.id, false)
                    },
                    onUpdate = { callbacks.onApplyRemoteRuleSet(rs.id, "") },
                    onCopy = { callbacks.onDuplicateRuleSet(rs.id, "${rs.name} (copy)") },
                    onToggleEdit = {
                        if (isEditing) {
                            setEditDraft.editingSetId = null
                            callbacks.onClearRemoteRuleSetPreview()
                        } else {
                            setEditDraft.editingSetId = rs.id
                            expandedSetIds = expandedSetIds + rs.id
                            setEditDraft.lines = formatRuleSetLines(rs)
                            setEditDraft.remoteUrl = if (rs.remoteUrls.size > 1 || rs.remoteUrl.contains("[REDACTED]")) {
                                ""
                            } else {
                                rs.remoteUrl
                            }
                            callbacks.onClearRemoteRuleSetPreview()
                        }
                    },
                    onSaveEdit = { updated ->
                        callbacks.onSaveRuleSet(updated)
                        setEditDraft.clear()
                    },
                    onDelete = {
                        callbacks.onDeleteRuleSet(rs.id)
                        setEditDraft.clear()
                    },
                    onPreviewRemote = { url ->
                        callbacks.onPreviewRemoteRuleSet(rs.id, url)
                    },
                    onApplyPreview = { url ->
                        callbacks.onApplyRemoteRuleSet(rs.id, url)
                        setEditDraft.clear()
                    },
                    onImportFile = { onLoaded ->
                        callbacks.onOpenRuleSetFile { importedText ->
                            setEditDraft.lines = if (setEditDraft.lines.isBlank()) importedText else "${setEditDraft.lines}\n$importedText"
                        }
                    },
                    onMigrateLegacy = { target -> callbacks.onMigrateLegacyAntiZapret(target) },
                    hasRemoteSource = hasRemoteSource,
                )
            }

            item(key = "domains-section") {
                PmPanelCard(padding = PmSpace.s4) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                role = Role.Button,
                                onClick = { domainsExpanded = !domainsExpanded },
                            )
                            .testTag("routes_domains_section_toggle"),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = stringResource(R.string.routes_lists_domains_section),
                                style = PmType.SectionSmall,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = if (domainsHasUnsaved) {
                                    stringResource(R.string.routes_unsaved_changes)
                                } else {
                                    stringResource(R.string.routes_domains_summary, domains.domains.size, domains.cidrs.size)
                                },
                                style = PmType.Caption.copy(
                                    color = if (domainsHasUnsaved) PmColor.AccentBase else PmColor.TextSecondary,
                                ),
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        Spacer(modifier = Modifier.width(PmSpace.s2))
                        PmIcon(
                            resId = if (domainsExpanded) R.drawable.ic_pm_down else R.drawable.ic_pm_right,
                            contentDescription = null,
                            tint = PmColor.AccentBase,
                            size = 18.dp,
                        )
                    }
                    if (domainsExpanded) {
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmHairlineDivider()
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        RoutesDomainsSectionContent(
                            uiState = uiState,
                            callbacks = callbacks,
                            gutter = 0.dp,
                            draft = domains,
                            onDraftChange = { updateDomains(it) },
                            imeVisible = imeVisible,
                        )
                    }
                }
            }

            item(key = "catalog-section") {
                PmPanelCard(padding = PmSpace.s4) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                role = Role.Button,
                                onClick = { catalogExpanded = !catalogExpanded },
                            )
                            .testTag("routes_catalog_section_toggle"),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = stringResource(R.string.routes_catalog_title),
                                style = PmType.SectionSmall,
                            )
                            if (catalogSummary.isNotBlank()) {
                                Spacer(modifier = Modifier.height(PmSpace.s1))
                                Text(
                                    text = catalogSummary,
                                    style = PmType.Caption,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                        Spacer(modifier = Modifier.width(PmSpace.s2))
                        PmIcon(
                            resId = if (catalogExpanded) R.drawable.ic_pm_down else R.drawable.ic_pm_right,
                            contentDescription = null,
                            tint = PmColor.AccentBase,
                            size = 18.dp,
                        )
                    }

                    if (catalogExpanded) {
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmHairlineDivider()
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        Text(
                            text = stringResource(R.string.routes_catalog_caption),
                            style = PmType.CaptionSmall,
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
                        ) {
                            Text(
                                text = stringResource(R.string.routes_catalog_country),
                                style = PmType.Caption,
                            )
                            PmCompactDropdown(
                                selectedText = countryLabels[selectedCountryIdx],
                                options = countryLabels,
                                onSelect = { idx -> selectedCountryIdx = idx },
                            )
                        }
                        Spacer(modifier = Modifier.height(PmSpace.s3))
                        PmPrimaryButton(
                            label = if (uiState.throneIndexSyncing) {
                                stringResource(R.string.routes_catalog_updating)
                            } else {
                                stringResource(R.string.routes_catalog_update)
                            },
                            enabled = !uiState.throneIndexSyncing,
                            fillWidth = true,
                            modifier = Modifier.testTag("routes_catalog_update_button"),
                            onClick = { callbacks.onSyncThroneIndex(countries[selectedCountryIdx]) },
                        )
                        Spacer(modifier = Modifier.height(PmSpace.s2))
                        PmGhostButton(
                            label = stringResource(R.string.routes_advanced),
                            active = showAdvanced,
                            onClick = { showAdvanced = !showAdvanced },
                        )
                        if (showAdvanced) {
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            PmHairlineDivider()
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            Text(
                                text = stringResource(R.string.routes_mirror_title),
                                style = PmType.SectionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = stringResource(R.string.routes_mirror_caption),
                                style = PmType.CaptionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            PmSegmentedTrack(
                                options = mirrorLabels,
                                selectedIndex = selectedMirrorIdx,
                                onSelect = { idx -> callbacks.onSetRuleSetMirror(mirrors[idx]) },
                            )
                        }

                        if (selectedProfile != null) {
                            Spacer(modifier = Modifier.height(PmSpace.s4))
                            PmHairlineDivider()
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            Text(
                                text = stringResource(R.string.routes_quick_templates_title),
                                style = PmType.SectionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s1))
                            Text(
                                text = activePreset?.localizedDescription(isRussian)
                                    ?: stringResource(R.string.routes_quick_templates_caption),
                                style = PmType.CaptionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            PmToggleRow(
                                title = stringResource(R.string.routes_quick_templates_matches_only),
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
                            Spacer(modifier = Modifier.height(PmSpace.s4))
                            PmHairlineDivider()
                            Spacer(modifier = Modifier.height(PmSpace.s3))
                            Text(
                                text = stringResource(R.string.routes_ready_layers_title),
                                style = PmType.SectionSmall,
                            )
                            Spacer(modifier = Modifier.height(PmSpace.s2))
                            if (layers.isEmpty()) {
                                Text(
                                    text = stringResource(R.string.routes_ready_empty),
                                    style = PmType.CaptionSmall,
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
                                                    R.string.routes_ready_catchall_override,
                                                    routeActionLabel(layer.defaultRouteAction),
                                                )
                                            } else {
                                                stringResource(R.string.routes_ready_matches_only)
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
            }
        }

        if (!showNewSetEditor && editingSetId == null && (domainsExpanded || domainsHasUnsaved)) {
            PmHairlineDivider(color = PmColor.LineDefault)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = gutter, vertical = PmSpace.s1),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                val footerSummary = if (domainsHasUnsaved) {
                    stringResource(R.string.routes_unsaved_changes)
                } else {
                    stringResource(R.string.routes_domains_summary, domains.domains.size, domains.cidrs.size)
                }
                Text(
                    text = stringResource(R.string.routes_domains_footer, footerSummary),
                    style = PmType.Caption.copy(
                        color = if (domainsHasUnsaved) PmColor.AccentBase else PmColor.TextSecondary,
                    ),
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Spacer(modifier = Modifier.width(PmSpace.s2))
                PmPrimaryButton(
                    label = stringResource(R.string.action_save),
                    onClick = {
                        callbacks.onSaveSplitTunnel(
                            RoutesSplitTunnelLogic.mergeDomainsDraft(
                                persisted = persistedSplit,
                                mode = domains.mode,
                                domains = domains.domains,
                                cidrs = domains.cidrs,
                            )
                        )
                    },
                )
            }
        }
    }
}

@Composable
private fun NewSetEditorCard(
    newSetDraft: NewSetDraftHolder,
    nameFocusRequester: FocusRequester,
    callbacks: RoutesScreenCallbacks,
    onSaved: () -> Unit,
    onCancel: () -> Unit,
) {
    val report = remember(newSetDraft.name, newSetDraft.lines) {
        RouteRuleEditorLogic.validateRuleSetLines("", newSetDraft.name.trim(), newSetDraft.lines)
    }
    PmPanelCard(backgroundColor = PmColor.SurfaceS2, borderColor = PmColor.AccentEdge) {
        Text(text = stringResource(R.string.ruleset_create_title), style = PmType.SectionSmall)
        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmTextInput(
            value = newSetDraft.name,
            onValueChange = { newSetDraft.name = it },
            placeholder = stringResource(R.string.ruleset_name_placeholder),
            modifier = Modifier
                .focusRequester(nameFocusRequester)
                .testTag("routes_new_set_name"),
        )
        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmTextInput(
            value = newSetDraft.remoteUrl,
            onValueChange = { newSetDraft.remoteUrl = it },
            placeholder = stringResource(R.string.ruleset_remote_url_placeholder),
            mono = true,
            keyboardType = KeyboardType.Uri,
        )
        Spacer(modifier = Modifier.height(PmSpace.s3))
        PmMultiLineEditor(
            value = newSetDraft.lines,
            onValueChange = { newSetDraft.lines = it },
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
                    newSetDraft.lines = if (newSetDraft.lines.isBlank()) importedText else "${newSetDraft.lines}\n$importedText"
                }
            },
            fillWidth = true,
        )
        Spacer(modifier = Modifier.height(PmSpace.s4))
        Row(horizontalArrangement = Arrangement.spacedBy(PmSpace.s3)) {
            PmPrimaryButton(
                label = stringResource(R.string.action_save),
                enabled = newSetDraft.name.trim().isNotEmpty() && report.invalidLines.isEmpty(),
                onClick = {
                    callbacks.onSaveRuleSet(report.ruleSet.copy(remoteUrl = newSetDraft.remoteUrl.trim()))
                    onSaved()
                },
            )
            PmSecondaryButton(
                label = stringResource(R.string.action_cancel),
                onClick = onCancel,
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RuleSetCard(
    rs: RuleSetUi,
    selectedProfileId: String?,
    profileLink: ProfileRuleSetLinkUi?,
    attached: Boolean,
    checked: Boolean,
    expanded: Boolean,
    isEditing: Boolean,
    isRussian: Boolean,
    loading: Boolean,
    remotePreview: dev.protom.client.state.RemoteRuleSetPreviewUi?,
    editLines: String,
    editRemoteUrl: String,
    onEditLinesChange: (String) -> Unit,
    onEditRemoteUrlChange: (String) -> Unit,
    onToggleChecked: (Boolean) -> Unit,
    onToggleExpanded: () -> Unit,
    onDetach: () -> Unit,
    onUpdate: () -> Unit,
    onCopy: () -> Unit,
    onToggleEdit: () -> Unit,
    onSaveEdit: (RuleSetUi) -> Unit,
    onDelete: () -> Unit,
    onPreviewRemote: (String) -> Unit,
    onApplyPreview: (String) -> Unit,
    onImportFile: ((String) -> Unit) -> Unit,
    onMigrateLegacy: (String) -> Unit,
    hasRemoteSource: Boolean,
) {
    val totalEntries = rs.domains.size + rs.domainSuffixes.size + rs.domainKeywords.size + rs.cidrs.size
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
    val editReport = remember(rs.id, editLines) {
        RouteRuleEditorLogic.validateRuleSetLines(rs.id, rs.name, editLines, existing = rs)
    }

    PmPanelCard {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmCheckbox(
                checked = checked,
                onCheckedChange = onToggleChecked,
                modifier = Modifier
                    .testTag("routes_ruleset_check_${rs.id}")
                    .semantics { contentDescription = rs.name },
            )
            Spacer(modifier = Modifier.width(PmSpace.s2))
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = rs.name,
                    style = PmType.SectionSmall,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Spacer(modifier = Modifier.height(PmSpace.s1))
                val matchAction = RoutesScreenLogic.ruleSetAction(profileLink, rs)
                Text(
                    text = "$totalEntries · ${
                        stringResource(R.string.routes_set_matches_action, outboundActionLabel(matchAction, null))
                    }",
                    style = PmType.Caption.copy(color = PmColor.TextSecondary),
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            PmIconButton(
                iconRes = if (expanded) R.drawable.ic_pm_down else R.drawable.ic_pm_right,
                contentDescription = stringResource(
                    if (expanded) R.string.routes_details_hide else R.string.routes_details_show
                ),
                onClick = onToggleExpanded,
                modifier = Modifier.testTag("routes_ruleset_expand_${rs.id}"),
            )
        }

        if (rs.lastError.isNotBlank()) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = UiFormat.redactUrls(rs.lastError),
                style = PmType.CaptionSmall.copy(color = PmColor.LevelError),
            )
        }
        if (loading && hasRemoteSource) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = stringResource(R.string.ruleset_update_loading),
                style = PmType.CaptionSmall.copy(color = PmColor.AccentBase),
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
                        onClick = { onMigrateLegacy("antizapret") },
                    )
                    PmGhostButton(
                        label = stringResource(R.string.ruleset_migrate_to_refilter),
                        tint = PmColor.AccentBase,
                        onClick = { onMigrateLegacy("refilter") },
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(PmSpace.s2))
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
            verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
        ) {
            if (hasRemoteSource) {
                PmOutlineButton(
                    label = if (loading) {
                        stringResource(R.string.ruleset_update_loading)
                    } else {
                        stringResource(R.string.ruleset_action_update_now)
                    },
                    enabled = !loading && selectedProfileId != null,
                    modifier = Modifier.testTag("routes_ruleset_update_${rs.id}"),
                    onClick = onUpdate,
                )
            }
        }

        if (expanded) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmHairlineDivider(color = PmColor.LineSubtle)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            PmMonoBadge(text = statusLabel, color = statusColor)
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(
                text = buildString {
                    append(totalEntries)
                    if (rs.builtIn) {
                        append(" · ")
                        append(stringResource(R.string.ruleset_builtin_badge))
                    }
                    if (rs.usedByProfiles.isNotEmpty()) {
                        append(" · ")
                        append(rs.usedByProfiles.joinToString(", "))
                    }
                },
                style = PmType.CaptionSmall,
            )
            if (coverageText.isNotBlank()) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(text = coverageText, style = PmType.CaptionSmall)
            }
            if (rs.lastFetchedAt.isNotBlank()) {
                Spacer(modifier = Modifier.height(PmSpace.s2))
                Text(
                    text = stringResource(R.string.routes_set_updated_at, rs.lastFetchedAt),
                    style = PmType.CaptionSmall,
                )
            }
            Spacer(modifier = Modifier.height(PmSpace.s2))
            if (selectedProfileId != null && attached) {
                PmGhostButton(
                    label = stringResource(R.string.routes_detach),
                    tint = PmColor.LevelError,
                    onClick = onDetach,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
            }
            if (rs.sourceVersion.isNotEmpty() || rs.sourceLicense.isNotEmpty()) {
                Text(
                    text = stringResource(
                        R.string.ruleset_remote_meta,
                        rs.sourceVersion.ifEmpty { "—" },
                        rs.sourceLicense.ifEmpty { "—" },
                    ),
                    style = PmType.CaptionSmall,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
            }
            if (hasRemoteSource) {
                Text(
                    text = stringResource(R.string.routes_set_update_hint),
                    style = PmType.CaptionSmall,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
            }
            FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
                verticalArrangement = Arrangement.spacedBy(PmSpace.s2),
            ) {
                PmGhostButton(
                    label = stringResource(R.string.ruleset_copy_for_edit),
                    onClick = onCopy,
                )
                PmGhostButton(
                    label = stringResource(if (isEditing) R.string.action_close else R.string.action_edit),
                    onClick = onToggleEdit,
                )
                if (!rs.builtIn) {
                    PmDestructiveButton(
                        label = stringResource(R.string.action_delete),
                        onClick = onDelete,
                    )
                }
            }

            if (isEditing) {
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
                    onValueChange = onEditLinesChange,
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
                    onClick = { onImportFile {} },
                    fillWidth = true,
                )
                Spacer(modifier = Modifier.height(PmSpace.s3))
                PmTextInput(
                    value = editRemoteUrl,
                    onValueChange = onEditRemoteUrlChange,
                    placeholder = stringResource(R.string.ruleset_remote_url_placeholder),
                    mono = true,
                    keyboardType = KeyboardType.Uri,
                )
                Spacer(modifier = Modifier.height(PmSpace.s2))
                PmSecondaryButton(
                    label = stringResource(R.string.ruleset_remote_check),
                    enabled = !loading && (
                        (editRemoteUrl.trim().lowercase(Locale.ROOT).startsWith("https://") &&
                            !editRemoteUrl.contains("[REDACTED]")) ||
                            (editRemoteUrl.isBlank() && hasRemoteSource)
                        ),
                    onClick = {
                        val cleanUrl = editRemoteUrl.trim().takeUnless { it.contains("[REDACTED]") }.orEmpty()
                        onPreviewRemote(cleanUrl)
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
                            enabled = !loading,
                            onClick = {
                                val cleanUrl = editRemoteUrl.trim().takeUnless { it.contains("[REDACTED]") }.orEmpty()
                                onApplyPreview(cleanUrl)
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
                            onSaveEdit(editReport.ruleSet.copy(remoteUrl = cleanUrl))
                        },
                    )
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
