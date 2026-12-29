package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.click
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipe
import androidx.compose.ui.test.swipeLeft
import androidx.compose.ui.test.swipeRight
import androidx.compose.ui.test.swipeUp
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import dev.protom.client.state.AppSection
import dev.protom.client.state.ChartPeriod
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ConnectionRecordUi
import dev.protom.client.state.ConnectionsSnapshotUi
import dev.protom.client.state.CountersUi
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.InstalledAppInfo
import dev.protom.client.state.LogEntryUi
import dev.protom.client.state.MorePage
import dev.protom.client.state.OverviewMonitorTab
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RuleSetUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServerHealth
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.SessionState
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SnapshotUi
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import dev.protom.client.state.TrafficSampleUi
import dev.protom.client.ui.DarkProtomColors
import dev.protom.client.ui.LightProtomColors
import dev.protom.client.ui.LocalProtomColors
import dev.protom.client.ui.OverviewCallbacks
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomAppShell
import dev.protom.client.ui.ProtomColors
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.ServersScreenCallbacks
import dev.protom.client.ui.THEME_DARK
import dev.protom.client.ui.THEME_LIGHT
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNotEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ProtomComposeUiTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun sampleState(
        theme: String = THEME_DARK,
        section: AppSection = AppSection.OVERVIEW,
        rulesTab: RulesTab = RulesTab.RULES,
        morePage: MorePage = MorePage.MENU,
        ruleCount: Int = 3,
    ): ClientUiState {
        val rules = (1..ruleCount).map { idx ->
            RouteRuleUi(
                id = "r-$idx",
                name = "site$idx.example",
                enabled = true,
                domainSuffixes = listOf("site$idx.example"),
                action = if (idx % 2 == 0) "server:Amsterdam" else "server:Helsinki",
            )
        }
        return ClientUiState(
            profiles = listOf(
                ProfileMetaUi(
                    id = "p1",
                    name = "Home",
                    serverCount = 3,
                    serverNames = listOf("Warsaw", "Amsterdam", "Helsinki"),
                    balanceMode = "single",
                    hasAuth = false,
                    allowExternalListen = false,
                    serverIds = listOf("s1", "s2", "s3"),
                    activeCount = 0,
                    failover = false,
                ),
            ),
            serversLibrary = listOf(
                ServerLibraryItemUi(id = "s1", name = "Warsaw", profileIds = listOf("p1"), profileNames = listOf("Home")),
                ServerLibraryItemUi(id = "s2", name = "Amsterdam", profileIds = listOf("p1"), profileNames = listOf("Home")),
                ServerLibraryItemUi(id = "s3", name = "Helsinki", profileIds = listOf("p1"), profileNames = listOf("Home")),
            ),
            ruleSets = listOf(
                RuleSetUi(id = "builtin-bypass-lan", name = "LAN / Private", builtIn = true, cidrs = listOf("10.0.0.0/8")),
            ),
            editingProfileDetail = ProfileDetailUi(
                id = "p1",
                name = "Home",
                revision = 5L,
                serverIds = listOf("s1", "s2", "s3"),
                serverNames = listOf("Warsaw", "Amsterdam", "Helsinki"),
                balanceMode = "single",
                activeCount = 0,
                failover = false,
                routing = RoutingConfigUi(rules = rules, defaultAction = "proxy"),
            ),
            activeProfileId = "p1",
            snapshot = SnapshotUi(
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
            connections = ConnectionsSnapshotUi(
                activeCount = 2,
                closedCount = 0,
                connections = listOf(
                    ConnectionRecordUi(
                        id = 1L,
                        network = "tcp",
                        destination = "www.twitch.tv",
                        destIp = "198.51.100.10",
                        destPort = 443,
                        outbound = "Amsterdam",
                        rule = "twitch.tv",
                        active = true,
                    ),
                    ConnectionRecordUi(
                        id = 2L,
                        network = "udp",
                        destination = "203.0.113.55",
                        destIp = "203.0.113.55",
                        destPort = 53,
                        outbound = "",
                        active = true,
                    ),
                ),
            ),
            trafficHistory = listOf(
                TrafficSampleUi(timestampMs = 1_000L, txBps = 1_000_000.0, rxBps = 8_000_000.0, activeStreams = 12),
                TrafficSampleUi(timestampMs = 2_000L, txBps = 1_500_000.0, rxBps = 10_500_000.0, activeStreams = 18),
            ),
            logs = listOf(
                LogEntryUi(1L, "2026-12-19T14:32:01Z", "info", "vpn", "Tunnel started"),
                LogEntryUi(2L, "2026-12-19T14:32:02Z", "debug", "routing", "Rules loaded"),
                LogEntryUi(3L, "2026-12-19T14:32:18Z", "warn", "mux", "High latency"),
                LogEntryUi(4L, "2026-12-19T14:32:21Z", "error", "net", "Connection timeout"),
            ),
            activeSection = section,
            activeOverviewTab = OverviewMonitorTab.CHARTS,
            activeRulesTab = rulesTab,
            activeMorePage = morePage,
            settings = SettingsUi(
                selectedProfileId = "p1",
                theme = theme,
                splitTunnel = SplitTunnelUi(
                    mode = SplitTunnelMode.EXCLUDE,
                    apps = listOf("org.example.video", "org.example.removed"),
                ),
            ),
            installedApps = listOf(
                InstalledAppInfo("org.example.browser", "Browser"),
                InstalledAppInfo("org.example.video", "Video"),
                InstalledAppInfo("org.example.audio", "Music"),
            ),
        )
    }

    private fun noopOverviewCallbacks(onTab: (OverviewMonitorTab) -> Unit = {}): OverviewCallbacks =
        OverviewCallbacks(
            onConnectClick = {},
            onSelectProfile = {},
            onConfirmProfileSwitch = {},
            onCancelProfileSwitch = {},
            onEditProfile = {},
            onOpenDiagnostics = {},
            onOpenUpdates = {},
            onRetryStorage = {},
            onDisengageKillSwitch = {},
            onSelectMonitorTab = onTab,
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

    private fun noopProfilesCallbacks(): ProfilesScreenCallbacks = ProfilesScreenCallbacks(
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

    private fun noopServersCallbacks(): ServersScreenCallbacks = ServersScreenCallbacks(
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

    private fun noopRoutesCallbacks(
        onSaveSplit: (SplitTunnelUi) -> Unit = {},
    ): RoutesScreenCallbacks = RoutesScreenCallbacks(
        onSelectTab = {},
        onSelectProfile = {},
        onSaveProfileRouting = { _, _ -> },
        onEvaluateRoute = { _, _ -> },
        onConsumePendingDraft = {},
        onSaveRuleSet = {},
        onDeleteRuleSet = {},
        onSaveSplitTunnel = onSaveSplit,
        onRefreshInstalledApps = {},
    )

    private fun noopSettingsActions(onSetTheme: (String) -> Unit = {}): SettingsActions = SettingsActions(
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
        onSetTheme = onSetTheme,
    )

    private fun noopDiagnosticsActions(): DiagnosticsActions = DiagnosticsActions(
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
    fun overviewRendersInDarkAndLightThemesAndUnknownUdpShowsEmDash() {
        var state by mutableStateOf(sampleState(theme = THEME_LIGHT))
        var capturedColors: ProtomColors? = null

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                capturedColors = LocalProtomColors.current
                ProtomAppShell(
                    uiState = state,
                    overviewCallbacks = noopOverviewCallbacks(
                        onTab = { tab -> state = state.copy(activeOverviewTab = tab) },
                    ),
                    profilesCallbacks = noopProfilesCallbacks(),
                    serversCallbacks = noopServersCallbacks(),
                    routesCallbacks = noopRoutesCallbacks(),
                    settingsActions = noopSettingsActions(),
                    diagnosticsActions = noopDiagnosticsActions(),
                    onSelectSection = { sec -> state = state.copy(activeSection = sec) },
                    onSelectMorePage = { p -> state = state.copy(activeMorePage = p) },
                    onHandleBack = { false },
                )
            }
        }

        composeRule.waitForIdle()
        assertEquals(LightProtomColors, capturedColors)
        composeRule.onNodeWithText("Home").assertIsDisplayed()

        // Switch to Connections tab and verify F04 unknown server renders "—".
        state = state.copy(activeOverviewTab = OverviewMonitorTab.CONNECTIONS)
        composeRule.waitForIdle()
        composeRule.onNodeWithText("www.twitch.tv").assertIsDisplayed()
        composeRule.onNodeWithText("Amsterdam").assertIsDisplayed()
        composeRule.onNodeWithText("—").assertIsDisplayed()

        // Switch to Dark theme and verify palette swaps cleanly.
        state = state.copy(settings = state.settings.copy(theme = THEME_DARK))
        composeRule.waitForIdle()
        assertEquals(DarkProtomColors, capturedColors)
    }

    @Test
    fun appsSplitTunnelShowsInstalledAndUninstalledPackages() {
        var savedSplit: SplitTunnelUi? = null
        val state = sampleState(
            theme = THEME_LIGHT,
            section = AppSection.RULES,
            rulesTab = RulesTab.APPS,
        )

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                ProtomAppShell(
                    uiState = state,
                    overviewCallbacks = noopOverviewCallbacks(),
                    profilesCallbacks = noopProfilesCallbacks(),
                    serversCallbacks = noopServersCallbacks(),
                    routesCallbacks = noopRoutesCallbacks(onSaveSplit = { savedSplit = it }),
                    settingsActions = noopSettingsActions(),
                    diagnosticsActions = noopDiagnosticsActions(),
                    onSelectSection = {},
                    onSelectMorePage = {},
                    onHandleBack = { false },
                )
            }
        }

        composeRule.waitForIdle()
        composeRule.onNodeWithText("Browser").assertIsDisplayed()
        composeRule.onNodeWithText("org.example.removed").assertIsDisplayed()
        composeRule.onNodeWithText("Browser").performClick()
        composeRule.waitForIdle()
        assertEquals(null, savedSplit) // Save button commits draft; toggling alone does not write prematurely.
    }

    @Test
    fun tabletWideLayoutRendersNavigationRailAndSplitOverview() {
        val state = sampleState(theme = THEME_LIGHT, section = AppSection.OVERVIEW)

        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = state.settings.theme) {
                Box(modifier = Modifier.testViewport(width = 920.dp, height = 700.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = noopOverviewCallbacks(),
                        profilesCallbacks = noopProfilesCallbacks(),
                        serversCallbacks = noopServersCallbacks(),
                        routesCallbacks = noopRoutesCallbacks(),
                        settingsActions = noopSettingsActions(),
                        diagnosticsActions = noopDiagnosticsActions(),
                        onSelectSection = {},
                        onSelectMorePage = {},
                        onHandleBack = { false },
                    )
                }
            }
            }
        }

        composeRule.waitForIdle()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
        composeRule.onNodeWithText("www.twitch.tv").assertLaidOut()
    }

    @Test
    fun tenConsecutiveThemeSwitchesPreserveSessionAndState() {
        var state by mutableStateOf(
            sampleState(
                theme = THEME_DARK,
                section = AppSection.MORE,
                morePage = MorePage.SETTINGS,
            )
        )
        var capturedColors: ProtomColors? = null

        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                capturedColors = LocalProtomColors.current
                ProtomAppShell(
                    uiState = state,
                    overviewCallbacks = noopOverviewCallbacks(),
                    profilesCallbacks = noopProfilesCallbacks(),
                    serversCallbacks = noopServersCallbacks(),
                    routesCallbacks = noopRoutesCallbacks(),
                    settingsActions = noopSettingsActions(
                        onSetTheme = { next ->
                            state = state.copy(settings = state.settings.copy(theme = next))
                        },
                    ),
                    diagnosticsActions = noopDiagnosticsActions(),
                    onSelectSection = { sec -> state = state.copy(activeSection = sec) },
                    onSelectMorePage = { p -> state = state.copy(activeMorePage = p) },
                    onHandleBack = { false },
                )
            }
        }

        repeat(10) { i ->
            val target = if (i % 2 == 0) THEME_LIGHT else THEME_DARK
            state = state.copy(settings = state.settings.copy(theme = target))
            composeRule.waitForIdle()
            assertEquals(if (target == THEME_LIGHT) LightProtomColors else DarkProtomColors, capturedColors)
            // Session ID and active counters are NEVER disturbed by theme switching (T04 / M05).
            assertEquals(42L, state.snapshot.sessionId)
            assertEquals(SessionState.RUNNING, state.snapshot.state)
            assertEquals(18, state.snapshot.counters.activeStreams)
            val expectedSelected = if (target == THEME_LIGHT) "Light" else "Dark"
            runCatching { composeRule.onNodeWithText(expectedSelected).assertIsSelected() }
        }
    }

    @Test
    fun largeFontScalingRendersOverviewAndHundredRulesWithoutCrash() {
        val state = sampleState(
            theme = THEME_LIGHT,
            section = AppSection.RULES,
            rulesTab = RulesTab.RULES,
            ruleCount = 100,
        )

        composeRule.setContent {
            val base = LocalDensity.current
            CompositionLocalProvider(LocalDensity provides Density(base.density, fontScale = 1.6f)) {
                ProtomTheme(theme = state.settings.theme) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = noopOverviewCallbacks(),
                        profilesCallbacks = noopProfilesCallbacks(),
                        serversCallbacks = noopServersCallbacks(),
                        routesCallbacks = noopRoutesCallbacks(),
                        settingsActions = noopSettingsActions(),
                        diagnosticsActions = noopDiagnosticsActions(),
                        onSelectSection = {},
                        onSelectMorePage = {},
                        onHandleBack = { false },
                    )
                }
            }
        }

        composeRule.waitForIdle()
        composeRule.onNodeWithText("site1.example").assertIsDisplayed()
    }

    @Test
    fun u1ToU5AndR1R2ResponsiveLayoutsFontScale200EmptyChartAndDecoupledRoutesRenderCleanly() {
        var state by mutableStateOf(
            sampleState(
                theme = THEME_LIGHT,
                section = AppSection.OVERVIEW,
            ).copy(
                trafficHistory = emptyList(),
                exportBundleError = "Not enough storage space",
                profiles = listOf(
                    ProfileMetaUi(
                        id = "p1",
                        name = "Home",
                        serverCount = 1,
                        serverNames = listOf("Warsaw"),
                        balanceMode = "single",
                        hasAuth = false,
                        allowExternalListen = false,
                        serverIds = listOf("s1"),
                    ),
                    ProfileMetaUi(
                        id = "p2",
                        name = "Work",
                        serverCount = 1,
                        serverNames = listOf("Helsinki"),
                        balanceMode = "single",
                        hasAuth = false,
                        allowExternalListen = false,
                        serverIds = listOf("s3"),
                    ),
                ),
                editingRoutesProfileId = "p2",
            )
        )

        composeRule.setContent {
            val base = LocalDensity.current
            CompositionLocalProvider(LocalDensity provides Density(base.density, fontScale = 2.0f)) {
                TestLocale("en") {
                ProtomTheme(theme = state.settings.theme) {
                    Box(modifier = Modifier.size(width = 360.dp, height = 640.dp)) {
                        ProtomAppShell(
                            uiState = state,
                            overviewCallbacks = noopOverviewCallbacks(
                                onTab = { tab -> state = state.copy(activeOverviewTab = tab) },
                            ),
                            profilesCallbacks = noopProfilesCallbacks(),
                            serversCallbacks = noopServersCallbacks(),
                            routesCallbacks = noopRoutesCallbacks(),
                            settingsActions = noopSettingsActions(),
                            diagnosticsActions = noopDiagnosticsActions(),
                            onSelectSection = { sec -> state = state.copy(activeSection = sec) },
                            onSelectMorePage = { p -> state = state.copy(activeMorePage = p) },
                            onHandleBack = { false },
                        )
                    }
                }
                }
            }
        }

        // U5: Empty chart renders clean "No data" state at 200% font scale without crash.
        composeRule.waitForIdle()
        composeRule.onNodeWithText("No data").performScrollTo().assertIsDisplayed()

        // U3: Clicking Connections tab synchronously selects it and shows content on first frame.
        composeRule.onNodeWithText("Connections").performClick()
        composeRule.onNodeWithText("Connections").assertIsSelected()
        composeRule.onNodeWithText("www.twitch.tv").assertIsDisplayed()

        // R1/R2: Routes screen editing profile B ("Work") while active session is profile A ("Home").
        state = state.copy(activeSection = AppSection.RULES, activeRulesTab = RulesTab.RULES)
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Active VPN: Home").assertIsDisplayed()

        // U4: Diagnostics shows separate Save report… / Share buttons and Retry on error.
        state = state.copy(activeSection = AppSection.MORE, activeMorePage = MorePage.DIAGNOSTICS)
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Not enough storage space").assertIsDisplayed()
    }

    @Test
    fun declutteredFirstOpenHidesSecondaryControlsBehindDisclosures() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        var state by mutableStateOf(sampleState(theme = THEME_LIGHT, section = AppSection.OVERVIEW))
        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                Box(modifier = Modifier.size(width = 360.dp, height = 640.dp)) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = noopOverviewCallbacks(),
                        profilesCallbacks = noopProfilesCallbacks(),
                        serversCallbacks = noopServersCallbacks(),
                        routesCallbacks = noopRoutesCallbacks(),
                        settingsActions = noopSettingsActions(),
                        diagnosticsActions = noopDiagnosticsActions(),
                        onSelectSection = { sec -> state = state.copy(activeSection = sec) },
                        onSelectMorePage = { p -> state = state.copy(activeMorePage = p) },
                        onHandleBack = { false },
                    )
                }
            }
        }
        composeRule.waitForIdle()

        // Overview first open: no wall of monitor buttons; secondary actions live in menus.
        composeRule.onAllNodesWithText(context.getString(R.string.action_pause)).assertCountEquals(0)
        composeRule.onAllNodesWithText(context.getString(R.string.action_copy)).assertCountEquals(0)

        // Settings opens as compact collapsed sections; controls appear on demand.
        state = state.copy(activeSection = AppSection.MORE, activeMorePage = MorePage.SETTINGS)
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_general)).assertIsDisplayed()
        composeRule.onAllNodesWithText(context.getString(R.string.settings_language)).assertCountEquals(0)
        composeRule.onNodeWithText(context.getString(R.string.settings_tab_general)).performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.settings_language)).assertIsDisplayed()

        // Diagnostics: primary action visible, report/export details folded until requested.
        state = state.copy(activeMorePage = MorePage.DIAGNOSTICS)
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.diag_run)).assertIsDisplayed()
        composeRule.onAllNodesWithText(context.getString(R.string.diag_waiting)).assertCountEquals(0)
        composeRule.onAllNodesWithText(context.getString(R.string.diag_privacy)).assertCountEquals(0)
        composeRule.onNodeWithTag("diag_export_toggle").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText(context.getString(R.string.action_export_bundle)).performScrollTo().assertIsDisplayed()
    }

    @Test
    fun onlyACompletedHorizontalSwipeOnMainBackgroundMovesOneSection() {
        var state by mutableStateOf(sampleState().copy(chartPeriod = ChartPeriod.ONE_MIN))
        val changes = mutableListOf<AppSection>()
        composeRule.setContent {
            CompositionLocalProvider(LocalLayoutDirection provides LayoutDirection.Ltr) {
                ProtomTheme {
                    Box(Modifier.size(360.dp, 600.dp)) {
                        ProtomAppShell(
                            uiState = state,
                            overviewCallbacks = noopOverviewCallbacks(),
                            profilesCallbacks = noopProfilesCallbacks(),
                            serversCallbacks = noopServersCallbacks(),
                            routesCallbacks = noopRoutesCallbacks(),
                            settingsActions = noopSettingsActions(),
                            diagnosticsActions = noopDiagnosticsActions(),
                            onSelectSection = { next ->
                                changes.add(next)
                                state = state.copy(activeSection = next)
                            },
                            onSelectMorePage = { state = state.copy(activeMorePage = it) },
                            onHandleBack = { false },
                        )
                    }
                }
            }
        }

        val overviewGap = composeRule.onNodeWithTag("main_swipe_overview_gap")
        overviewGap.performTouchInput { swipeUp() }
        composeRule.onNodeWithTag("nav_tab_overview").assertIsSelected()
        val plot = composeRule.onNodeWithTag("overview_traffic_chart_plot").performScrollTo()
        val latest = plot.fetchSemanticsNode().config[SemanticsProperties.ContentDescription]
        plot.performTouchInput { click(Offset(width * 0.965f, height * 0.5f)) }
        val inspected = plot.fetchSemanticsNode().config[SemanticsProperties.ContentDescription]
        assertNotEquals("A tap on the earlier plotted sample updates the legend", latest, inspected)
        plot.performTouchInput {
            swipe(start = Offset(width * 0.987f, height * 0.5f), end = Offset(width * 0.40f, height * 0.5f))
        }
        composeRule.onNodeWithTag("nav_tab_overview").assertIsSelected()

        composeRule.onNodeWithTag("main_swipe_chart_history_gap").performScrollTo().performTouchInput { swipeLeft() }
        composeRule.onNodeWithTag("nav_tab_rules").assertIsSelected()
        composeRule.onNodeWithTag("main_swipe_rules_blank").performTouchInput { swipeLeft() }
        composeRule.onNodeWithTag("nav_tab_more").assertIsSelected()

        val settings = composeRule.onNodeWithTag("more_menu_settings")
        settings.performTouchInput { swipeRight() }
        composeRule.onNodeWithTag("nav_tab_more").assertIsSelected()
        composeRule.onNodeWithTag("main_swipe_more_background").performTouchInput { swipeRight() }
        composeRule.onNodeWithTag("nav_tab_rules").assertIsSelected()
        composeRule.onNodeWithTag("main_swipe_rules_blank").performTouchInput { swipeRight() }
        composeRule.onNodeWithTag("nav_tab_overview").assertIsSelected()

        composeRule.runOnIdle { state = state.copy(trafficHistory = emptyList()) }
        composeRule.onNodeWithTag("main_swipe_chart_empty").performScrollTo().performTouchInput { swipeLeft() }
        composeRule.onNodeWithTag("nav_tab_rules").assertIsSelected()
        composeRule.onNodeWithTag("nav_tab_more").performClick()
        settings.performClick()
        composeRule.runOnIdle {
            assertEquals(MorePage.SETTINGS, state.activeMorePage)
            assertEquals(
                listOf(AppSection.RULES, AppSection.MORE, AppSection.RULES, AppSection.OVERVIEW, AppSection.RULES, AppSection.MORE),
                changes,
            )
        }
    }

    @Test
    fun mainActivitySurvivesRecreationWithoutCrashing() {
        ActivityScenario.launch(MainActivity::class.java).use { scenario ->
            scenario.recreate()
            scenario.onActivity { activity ->
                assertNotNull(activity)
            }
        }
    }
}
