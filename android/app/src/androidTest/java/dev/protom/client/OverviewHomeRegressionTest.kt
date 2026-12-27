package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ConnectionRecordUi
import dev.protom.client.state.ConnectionsSnapshotUi
import dev.protom.client.state.CountersUi
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.LogEntryUi
import dev.protom.client.state.MorePage
import dev.protom.client.state.OverviewMonitorTab
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.ServerHealth
import dev.protom.client.state.SessionState
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SnapshotUi
import dev.protom.client.state.TrafficSampleUi
import dev.protom.client.ui.OverviewCallbacks
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomAppShell
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreenCallbacks as UiRoutesScreenCallbacks
import dev.protom.client.ui.ServersScreenCallbacks as UiServersScreenCallbacks
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Regressions for the Android 1.0.4 home/Overview defects:
 * the full-screen mascot overlay stole every Overview pointer gesture, the
 * mascot settings/preview and duplicate gear cluttered the home screen, and
 * short landscape windows clipped the vertical navigation tabs.
 */
@RunWith(AndroidJUnit4::class)
class OverviewHomeRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun profile(id: String, name: String) = ProfileMetaUi(
        id = id,
        name = name,
        serverCount = 1,
        serverNames = listOf("Warsaw"),
        balanceMode = "single",
        hasAuth = false,
        allowExternalListen = false,
        serverIds = listOf("s-$id"),
    )

    private fun sampleState(
        profiles: List<ProfileMetaUi> = listOf(profile("p1", "Home"), profile("p2", "Work")),
        activeProfileId: String? = "p1",
        snapshot: SnapshotUi = SnapshotUi(
            sessionId = 42L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "Home",
            serverState = ServerHealth.OK,
            uptimeSec = 3661L,
            counters = CountersUi(
                payloadRxBytes = 3_420_000_000L,
                payloadTxBytes = 518_000_000L,
                activeStreams = 18,
            ),
        ),
        section: AppSection = AppSection.OVERVIEW,
        morePage: MorePage = MorePage.MENU,
    ): ClientUiState = ClientUiState(
        profiles = profiles,
        activeProfileId = activeProfileId,
        snapshot = snapshot,
        connections = ConnectionsSnapshotUi(
            activeCount = 1,
            connections = listOf(
                ConnectionRecordUi(
                    id = 1L,
                    network = "tcp",
                    destination = "www.twitch.tv",
                    destIp = "198.51.100.10",
                    destPort = 443,
                    outbound = "Warsaw",
                    rule = "twitch.tv",
                    active = true,
                ),
            ),
        ),
        trafficHistory = listOf(
            TrafficSampleUi(timestampMs = 1_000L, txBps = 1_000_000.0, rxBps = 8_000_000.0, activeStreams = 12),
        ),
        logs = listOf(
            LogEntryUi(1L, "2026-12-19T14:32:01Z", "info", "vpn", "Tunnel started"),
        ),
        activeSection = section,
        activeOverviewTab = OverviewMonitorTab.CHARTS,
        activeMorePage = morePage,
        settings = SettingsUi(selectedProfileId = activeProfileId ?: "", theme = "dark", wideSplitPanels = false),
    )

    private fun overviewCallbacks(
        onConnect: () -> Unit = {},
        onSelectProfile: (String) -> Unit = {},
        onSelectTab: (OverviewMonitorTab) -> Unit = {},
    ): OverviewCallbacks = OverviewCallbacks(
        onConnectClick = onConnect,
        onSelectProfile = onSelectProfile,
        onConfirmProfileSwitch = {},
        onCancelProfileSwitch = {},
        onEditProfile = {},
        onOpenDiagnostics = {},
        onOpenUpdates = {},
        onRetryStorage = {},
        onDisengageKillSwitch = {},
        onSelectMonitorTab = onSelectTab,
        onSwapMonitorTabs = { _, _ -> },
        onSetFullscreenTab = {},
        onToggleChartsPaused = {},
        onSetChartPeriod = {},
        onSetChartShowStreams = {},
        onSetChartServerFilter = {},
        onToggleConnectionsPaused = {},
        onClearClosedConnections = {},
        onCreateRuleDraft = {},
        onCopyText = {},
        onToggleLogsPaused = {},
        onSetLogLevel = {},
        onSetLogQuery = {},
        onClearLogs = {},
        onCopyLogs = {},
        onExportBundle = {},
    )

    private fun profilesCallbacks(): ProfilesScreenCallbacks = ProfilesScreenCallbacks(
        onSelectProfile = {},
        onLoadProfileDetail = {},
        onSaveProfileDetail = {},
        onRenameProfile = { _, _ -> },
        onDuplicateProfile = { _, _ -> },
        onDeleteProfile = {},
        onOpenRulesForProfile = {},
        onOpenAddServer = {},
        onReconnectNow = {},
    )

    private fun serversCallbacks(): UiServersScreenCallbacks = UiServersScreenCallbacks(
        onSelectTab = {},
        onRenameServer = { _, _ -> },
        onDuplicateServer = { _, _ -> },
        onDeleteServer = { _, _, _ -> },
        onProbeServer = {},
        onImportTextChanged = {},
        onPasteFromClipboard = { null },
        onOpenFile = {},
        onClearImport = {},
        onSetCreateProfileForSingle = {},
        onSetMultiImportMode = {},
        onExternalAckChange = {},
        onConfirmMemoryOnlyImport = {},
        onCommitImport = {},
    )

    private fun routesCallbacks(): UiRoutesScreenCallbacks = UiRoutesScreenCallbacks(
        onSelectTab = {},
        onSelectProfile = {},
        onSaveProfileRouting = { _, _ -> },
        onEvaluateRoute = { _, _ -> },
        onConsumePendingDraft = {},
        onSaveRuleSet = {},
        onDeleteRuleSet = {},
        onSaveSplitTunnel = {},
        onRefreshInstalledApps = {},
    )

    private fun settingsActions(): SettingsActions = SettingsActions(
        onSelectTab = {},
        onSetLanguage = {},
        onSetStartOnBoot = {},
        onSetAutoConnect = {},
        onSetKillSwitch = {},
        onDisengageKillSwitch = {},
        onOpenSystemVpnSettings = {},
        onSaveSplitTunnel = {},
        onRefreshInstalledApps = {},
        onAddSubscription = { _, _, _, _ -> },
        onUpdateSubscription = {},
        onUpdateAllSubscriptions = {},
        onToggleSubscriptionAutoUpdate = { _, _ -> },
        onRemoveSubscription = { _, _ -> },
        onSetAutoUpdateCheck = {},
        onCheckForUpdate = {},
        onDownloadUpdate = {},
        onInstallDownloadedApk = {},
        onSkipUpdateVersion = {},
    )

    private fun diagnosticsActions(): DiagnosticsActions = DiagnosticsActions(
        onSelectServer = {},
        onProbeServer = {},
        onRunOrCancelDiagnose = {},
        onCopyReport = {},
        onSelectDiagnosticsTab = {},
        onSetLogLevelFilter = {},
        onSetLogQuery = {},
        onClearLogs = {},
        onCopyLogs = {},
        onExportDiagnosticBundle = {},
    )

    @Test
    fun overviewClicksPassThroughAndMascotAndGearAreAbsent() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        var state by mutableStateOf(sampleState())
        var connectClicks = 0
        var selectedProfile: String? = null

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                Box(modifier = Modifier.size(width = 391.dp, height = 851.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = overviewCallbacks(
                            onConnect = { connectClicks++ },
                            onSelectProfile = { selectedProfile = it },
                            onSelectTab = { tab -> state = state.copy(activeOverviewTab = tab) },
                        ),
                        profilesCallbacks = profilesCallbacks(),
                        serversCallbacks = serversCallbacks(),
                        routesCallbacks = routesCallbacks(),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectSection = { section -> state = state.copy(activeSection = section) },
                        onSelectMorePage = { page -> state = state.copy(activeMorePage = page) },
                        onHandleBack = { false },
                    )
                }
            }
        }
        composeRule.waitForIdle()

        // The mascot overlay/settings strings are gone even though legacy state defaults may still carry them.
        composeRule.onAllNodesWithContentDescription("Mascot").assertCountEquals(0)
        composeRule.onAllNodesWithContentDescription("Маскот").assertCountEquals(0)
        composeRule.onAllNodesWithText("Mascot").assertCountEquals(0)
        composeRule.onAllNodesWithText("Маскот").assertCountEquals(0)
        // Duplicate Settings gear is removed from Overview; Settings stays reachable via More.
        composeRule.onAllNodesWithContentDescription(context.getString(R.string.top_settings)).assertCountEquals(0)

        // Monitor tabs receive clicks on the first tap (regression: overlay used to swallow all gestures).
        val connectionsLabel = context.getString(R.string.overview_tab_connections)
        composeRule.onNodeWithText(connectionsLabel).performClick()
        composeRule.onNodeWithText(connectionsLabel).assertIsSelected()
        assertEquals(OverviewMonitorTab.CONNECTIONS, state.activeOverviewTab)

        // Profile selector opens and selects a profile.
        composeRule.onNodeWithText("Home").performClick()
        composeRule.onNodeWithText("Work").performClick()
        assertEquals("p2", selectedProfile)

        // Main connect/disconnect key is clickable too.
        composeRule.onNodeWithText(context.getString(R.string.connect_disconnect)).performClick()
        assertEquals(1, connectClicks)
    }

    @Test
    fun emptyProfileImportButtonAndMonitorTabsAreClickable() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        var state by mutableStateOf(
            sampleState(
                profiles = emptyList(),
                activeProfileId = null,
                snapshot = SnapshotUi(state = SessionState.IDLE),
            )
        )
        var importClicks = 0

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                Box(modifier = Modifier.size(width = 391.dp, height = 851.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = overviewCallbacks(
                            onConnect = { importClicks++ },
                            onSelectTab = { tab -> state = state.copy(activeOverviewTab = tab) },
                        ),
                        profilesCallbacks = profilesCallbacks(),
                        serversCallbacks = serversCallbacks(),
                        routesCallbacks = routesCallbacks(),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectSection = { section -> state = state.copy(activeSection = section) },
                        onSelectMorePage = { page -> state = state.copy(activeMorePage = page) },
                        onHandleBack = { false },
                    )
                }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText(context.getString(R.string.hero_no_profile)).assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.connect_import_profile)).performClick()
        assertEquals(1, importClicks)

        val connectionsLabel = context.getString(R.string.overview_tab_connections)
        composeRule.onNodeWithText(connectionsLabel).performClick()
        composeRule.onNodeWithText(connectionsLabel).assertIsSelected()
        assertEquals(OverviewMonitorTab.CONNECTIONS, state.activeOverviewTab)
    }

    @Test
    fun moreHubRetainsSettingsAccessAndMascotSectionIsRemoved() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        var state by mutableStateOf(sampleState(section = AppSection.OVERVIEW))

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                Box(modifier = Modifier.size(width = 391.dp, height = 851.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = overviewCallbacks(),
                        profilesCallbacks = profilesCallbacks(),
                        serversCallbacks = serversCallbacks(),
                        routesCallbacks = routesCallbacks(),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectSection = { section -> state = state.copy(activeSection = section) },
                        onSelectMorePage = { page -> state = state.copy(activeMorePage = page) },
                        onHandleBack = { false },
                    )
                }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText(context.getString(R.string.nav_more)).performClick()
        assertEquals(AppSection.MORE, state.activeSection)
        composeRule.waitForIdle()

        // More is a compact list of all remaining sections, including Profiles and Servers.
        composeRule.onNodeWithText(context.getString(R.string.nav_profiles)).assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.nav_servers)).assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_subscriptions)).assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.diag_title)).assertIsDisplayed()

        composeRule.onNodeWithText(context.getString(R.string.settings_title)).performClick()
        assertEquals(MorePage.SETTINGS, state.activeMorePage)
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_general)).assertIsDisplayed()

        listOf(
            "Show mascot",
            "Показывать маскота",
            "Mascot",
            "Маскот",
            "Reduced motion",
            "Сокращённое движение",
        ).forEach { label ->
            composeRule.onAllNodesWithText(label).assertCountEquals(0)
        }
    }

    @Test
    fun shortLandscapePhoneUsesBottomTabsWithoutClipping() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        var state by mutableStateOf(sampleState(section = AppSection.OVERVIEW))

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                // 1280x591 px phone screenshot rotated to landscape is ~851x393dp.
                Box(modifier = Modifier.size(width = 851.dp, height = 393.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = overviewCallbacks(
                            onSelectTab = { tab -> state = state.copy(activeOverviewTab = tab) },
                        ),
                        profilesCallbacks = profilesCallbacks(),
                        serversCallbacks = serversCallbacks(),
                        routesCallbacks = routesCallbacks(),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectSection = { section -> state = state.copy(activeSection = section) },
                        onSelectMorePage = { page -> state = state.copy(activeMorePage = page) },
                        onHandleBack = { false },
                    )
                }
            }
        }
        composeRule.waitForIdle()

        val rootBounds = composeRule.onRoot().fetchSemanticsNode().boundsInRoot
        val labels = listOf(
            R.string.nav_overview,
            R.string.nav_rules,
            R.string.nav_more,
        ).map { context.getString(it) }
        val labelBounds = labels.map { label ->
            val node = composeRule.onNodeWithText(label)
            node.assertIsDisplayed()
            val bounds = node.fetchSemanticsNode().boundsInRoot
            assertTrue("$label clipped left: $bounds", bounds.left >= 0f)
            assertTrue("$label clipped top: $bounds", bounds.top >= 0f)
            assertTrue("$label clipped right: $bounds in $rootBounds", bounds.right <= rootBounds.right + 0.5f)
            assertTrue("$label clipped bottom: $bounds in $rootBounds", bounds.bottom <= rootBounds.bottom + 0.5f)
            label to bounds
        }
        // Horizontal bottom bar (not the vertical rail): labels increase left-to-right
        // and share the same vertical band.
        labelBounds.zipWithNext { (firstLabel, first), (secondLabel, second) ->
            assertTrue(
                "Expected horizontal bottom tabs, $firstLabel=$first must be left of $secondLabel=$second",
                first.center.x < second.center.x,
            )
        }
        val centersY = labelBounds.map { it.second.center.y }
        val maxLabelHeight = labelBounds.maxOf { it.second.height }
        assertTrue(
            "Bottom tab labels are not aligned in one row: ${labelBounds.map { it.first to it.second }}",
            centersY.maxOrNull()!! - centersY.minOrNull()!! <= maxLabelHeight,
        )

        composeRule.onNodeWithText(context.getString(R.string.nav_more)).performClick()
        assertEquals(AppSection.MORE, state.activeSection)
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_subscriptions)).assertIsDisplayed()

        composeRule.onNodeWithText(context.getString(R.string.nav_overview)).performClick()
        assertEquals(AppSection.OVERVIEW, state.activeSection)
        composeRule.waitForIdle()

        val logsLabel = context.getString(R.string.overview_tab_logs)
        composeRule.onNodeWithText(logsLabel).performScrollTo().performClick()
        composeRule.onNodeWithText(logsLabel).assertIsSelected()
        assertEquals(OverviewMonitorTab.LOGS, state.activeOverviewTab)
    }

    @Test
    fun narrowPhoneBottomNavShowsThreeTabsAndTwoLineRoutingRulesLabel() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        var state by mutableStateOf(sampleState(section = AppSection.OVERVIEW))

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                Box(modifier = Modifier.size(width = 320.dp, height = 640.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = overviewCallbacks(),
                        profilesCallbacks = profilesCallbacks(),
                        serversCallbacks = serversCallbacks(),
                        routesCallbacks = routesCallbacks(),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectSection = { section -> state = state.copy(activeSection = section) },
                        onSelectMorePage = { page -> state = state.copy(activeMorePage = page) },
                        onHandleBack = { false },
                    )
                }
            }
        }
        composeRule.waitForIdle()

        val rootBounds = composeRule.onRoot().fetchSemanticsNode().boundsInRoot
        val overviewLabel = context.getString(R.string.nav_overview)
        val rulesLabel = context.getString(R.string.nav_rules)
        val moreLabel = context.getString(R.string.nav_more)
        listOf(overviewLabel, rulesLabel, moreLabel).forEach { label ->
            val node = composeRule.onNodeWithText(label)
            node.assertIsDisplayed()
            val bounds = node.fetchSemanticsNode().boundsInRoot
            assertTrue("$label clipped: $bounds", bounds.left >= 0f && bounds.right <= rootBounds.right + 0.5f)
            assertTrue("$label clipped: $bounds", bounds.top >= 0f && bounds.bottom <= rootBounds.bottom + 0.5f)
        }
        // Only three tabs; Profiles/Servers are not duplicated in the bottom bar.
        composeRule.onAllNodesWithText(context.getString(R.string.nav_profiles)).assertCountEquals(0)
        composeRule.onAllNodesWithText(context.getString(R.string.nav_servers)).assertCountEquals(0)

        // More contains Profiles/Servers; opening one keeps the More indicator active,
        // and the on-screen Back arrow returns to the More list.
        composeRule.onNodeWithText(moreLabel).performClick()
        composeRule.onNodeWithText(context.getString(R.string.nav_profiles)).assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.nav_profiles)).performClick()
        assertEquals(AppSection.PROFILES, state.activeSection)
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("nav_tab_more").assertIsSelected()
        composeRule.onNodeWithTag("profile_list_back").performClick()
        assertEquals(AppSection.MORE, state.activeSection)
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("nav_tab_more").assertIsSelected()
        composeRule.onNodeWithText(context.getString(R.string.nav_rules)).performClick()
        assertEquals(AppSection.RULES, state.activeSection)
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("nav_tab_rules").assertIsSelected()
    }
}
