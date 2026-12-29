package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.MorePage
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.SessionState
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SnapshotUi
import dev.protom.client.ui.MoreScreen
import dev.protom.client.ui.OverviewCallbacks
import dev.protom.client.ui.OverviewScreen
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreen
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.THEME_LIGHT
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Compose regressions for the compact profile picker, Other-traffic duplicate
 * removal, and settings disclosure. Fake profiles and callbacks only.
 */
@RunWith(AndroidJUnit4::class)
class AndroidUiMotionRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun profile(
        id: String,
        name: String,
        servers: List<String> = listOf("Warsaw"),
    ) = ProfileMetaUi(
        id = id,
        name = name,
        serverCount = servers.size,
        serverNames = servers,
        balanceMode = if (servers.size > 1) "balance" else "single",
        hasAuth = false,
        allowExternalListen = false,
        serverIds = servers.mapIndexed { idx, _ -> "s-$id-$idx" },
    )

    private fun overviewCallbacks(
        onSelectProfile: (String) -> Unit = {},
    ): OverviewCallbacks = OverviewCallbacks(
        onConnectClick = {},
        onSelectProfile = onSelectProfile,
        onConfirmProfileSwitch = {},
        onCancelProfileSwitch = {},
        onEditProfile = {},
        onOpenDiagnostics = {},
        onOpenUpdates = {},
        onRetryStorage = {},
        onDisengageKillSwitch = {},
        onSelectMonitorTab = {},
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

    private fun routesCallbacks(
        onSave: (String, RoutingConfigUi) -> Unit = { _, _ -> },
    ): RoutesScreenCallbacks = RoutesScreenCallbacks(
        onSelectTab = {},
        onSelectProfile = {},
        onSaveProfileRouting = onSave,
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

    private fun setOverview(
        width: Dp,
        height: Dp,
        profiles: List<ProfileMetaUi>,
        onSelectProfile: (String) -> Unit = {},
        wide: Boolean = false,
    ) {
        val state = ClientUiState(
            profiles = profiles,
            activeProfileId = profiles.firstOrNull()?.id,
            snapshot = SnapshotUi(state = SessionState.IDLE),
            settings = SettingsUi(language = "en", theme = THEME_LIGHT),
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(width, height)) {
                    OverviewScreen(
                        uiState = state,
                        callbacks = overviewCallbacks(onSelectProfile),
                        isMediumWidth = wide,
                        isExpandedWidth = false,
                    )
                }
            }
            }
        }
        composeRule.waitForIdle()
    }

    private fun routesState(
        servers: List<String>,
        defaultAction: String = "proxy",
    ): ClientUiState {
        val meta = profile("p1", "Home", servers)
        return ClientUiState(
            profiles = listOf(meta),
            serversLibrary = servers.mapIndexed { idx, name ->
                ServerLibraryItemUi(id = "s-p1-$idx", name = name, profileIds = listOf("p1"))
            },
            activeProfileId = "p1",
            editingRoutesProfileId = "p1",
            editingProfileDetail = ProfileDetailUi(
                id = "p1",
                name = "Home",
                revision = 1L,
                serverIds = meta.serverIds,
                serverNames = servers,
                routing = RoutingConfigUi(defaultAction = defaultAction),
            ),
            activeSection = AppSection.RULES,
            activeRulesTab = RulesTab.RULES,
            settings = SettingsUi(selectedProfileId = "p1", language = "en", theme = THEME_LIGHT),
        )
    }

    private fun setRoutes(
        width: Dp,
        height: Dp,
        state: ClientUiState,
        callbacks: RoutesScreenCallbacks,
    ) {
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(width, height)) {
                    RoutesScreen(uiState = state, callbacks = callbacks)
                }
            }
            }
        }
        composeRule.waitForIdle()
    }

    private fun expandCatchAll() {
        composeRule.onNodeWithTag("routes_rules_list")
            .performScrollToNode(hasTestTag("routes_catch_all_toggle"))
        composeRule.onNodeWithTag("routes_catch_all_toggle").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_rules_list")
            .performScrollToNode(hasTestTag("routes_catch_all_slider"))
    }

    @Test
    fun compactProfilePickerOpensSelectsAndTogglesClosed() {
        var selected: String? = null
        val longName = "Very Long Profile Name That Must Ellipsize On Narrow Screens"
        setOverview(
            width = 320.dp,
            height = 560.dp,
            profiles = listOf(
                profile("p1", "Home"),
                profile("p2", "Work"),
                profile("p3", longName),
            ),
            onSelectProfile = { selected = it },
        )

        composeRule.onNodeWithTag("overview_profile_picker").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("pm_anchored_menu").assertIsDisplayed()
        composeRule.onNodeWithTag("overview_profile_item_p2").assertIsDisplayed()
        composeRule.onNodeWithText(longName).assertIsDisplayed()

        composeRule.onNodeWithTag("overview_profile_picker").performClick()
        composeRule.waitForIdle()
        composeRule.onAllNodesWithTag("pm_anchored_menu").assertCountEquals(0)

        composeRule.onNodeWithTag("overview_profile_picker").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("overview_profile_item_p2").performClick()
        composeRule.waitForIdle()
        assertEquals("p2", selected)
        composeRule.onAllNodesWithTag("pm_anchored_menu").assertCountEquals(0)
    }

    @Test
    fun wideProfilePickerKeepsLongListScrollable() {
        val profiles = (1..18).map { idx ->
            profile("p$idx", if (idx == 1) "Home" else "Profile $idx with a fairly long label")
        }
        var selected: String? = null
        setOverview(
            width = 920.dp,
            height = 700.dp,
            profiles = profiles,
            onSelectProfile = { selected = it },
            wide = true,
        )
        composeRule.onNodeWithTag("overview_profile_picker").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("pm_anchored_menu").assertIsDisplayed()
        composeRule.onNodeWithTag("pm_anchored_menu_list")
            .performScrollToNode(hasTestTag("overview_profile_item_p18"))
        composeRule.onNodeWithTag("overview_profile_item_p18").assertIsDisplayed().performClick()
        composeRule.waitForIdle()
        assertEquals("p18", selected)
    }

    @Test
    fun compactCatchAllRemovesDuplicateActionListAndSavesSliderChoice() {
        val context = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "en",
        )
        var saved: RoutingConfigUi? = null
        setRoutes(
            width = 360.dp,
            height = 640.dp,
            state = routesState(servers = listOf("Warsaw")),
            callbacks = routesCallbacks(onSave = { _, routing -> saved = routing }),
        )
        expandCatchAll()
        composeRule.onNodeWithTag("routes_catch_all_slider").assertIsDisplayed()
        composeRule.onAllNodesWithText(context.getString(R.string.routes_catch_all_edit_hint)).assertCountEquals(0)
        composeRule.onAllNodesWithTag("routes_catch_all_server").assertCountEquals(0)
        composeRule.onNodeWithText(context.getString(R.string.route_direct)).performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_save_banner").performClick()
        composeRule.waitForIdle()
        assertNotNull(saved)
        assertEquals("direct", saved!!.defaultAction)
    }

    @Test
    fun wideCatchAllKeepsUniqueServerChoiceWithoutDuplicateActions() {
        val context = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "en",
        )
        var saved: RoutingConfigUi? = null
        setRoutes(
            width = 920.dp,
            height = 700.dp,
            state = routesState(servers = listOf("Warsaw", "Amsterdam")),
            callbacks = routesCallbacks(onSave = { _, routing -> saved = routing }),
        )
        expandCatchAll()
        composeRule.onNodeWithTag("routes_catch_all_slider").assertIsDisplayed()
        composeRule.onAllNodesWithText(context.getString(R.string.routes_catch_all_edit_hint)).assertCountEquals(0)
        composeRule.onNodeWithTag("routes_catch_all_server").assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.routes_catch_all_server_label)).assertIsDisplayed()
        composeRule.onNodeWithTag("routes_catch_all_server").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Amsterdam").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_save_banner").performClick()
        composeRule.waitForIdle()
        assertNotNull(saved)
        assertEquals("server:Amsterdam", saved!!.defaultAction)
    }

    @Test
    fun settingsSectionExpandsAndCollapsesWithoutLeavingHiddenControls() {
        val context = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "en",
        )
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.MORE,
                activeMorePage = MorePage.SETTINGS,
                settings = SettingsUi(language = "en", theme = THEME_LIGHT),
            )
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(360.dp, 640.dp)) {
                    MoreScreen(
                        uiState = state,
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectPage = { page -> state = state.copy(activeMorePage = page) },
                        isWide = false,
                    )
                }
            }
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("settings_section_general").assertIsDisplayed()
        composeRule.onAllNodesWithText(context.getString(R.string.settings_language)).assertCountEquals(0)
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_general)).performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.settings_language)).assertIsDisplayed()
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_general)).performClick()
        composeRule.waitForIdle()
        composeRule.onAllNodesWithText(context.getString(R.string.settings_language)).assertCountEquals(0)
    }

    @Test
    fun wideSettingsSectionStillRevealsControlsOnDemand() {
        val context = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "en",
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(920.dp, 700.dp)) {
                    MoreScreen(
                        uiState = ClientUiState(
                            activeSection = AppSection.MORE,
                            activeMorePage = MorePage.SETTINGS,
                            settings = SettingsUi(language = "en", theme = THEME_LIGHT),
                        ),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectPage = {},
                        isWide = true,
                    )
                }
            }
            }
        }
        composeRule.waitForIdle()
        composeRule.onAllNodesWithText(context.getString(R.string.settings_language)).assertCountEquals(0)
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_general)).performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.settings_language)).assertIsDisplayed()
    }
}
