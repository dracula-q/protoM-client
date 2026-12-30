package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.InstalledAppInfo
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.MorePage
import dev.protom.client.state.PersistAck
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import dev.protom.client.state.SplitEditor
import dev.protom.client.ui.MoreScreen
import dev.protom.client.ui.ProfilesScreen
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreen
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.SaveCommitLogic
import dev.protom.client.ui.THEME_LIGHT
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class SaveCommitRegressionTest {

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
        serverIds = listOf("s1"),
    )

    private fun routesState(
        tab: RulesTab,
        split: SplitTunnelUi = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE),
        profiles: List<ProfileMetaUi> = listOf(profile("p1", "Home")),
        detail: ProfileDetailUi = ProfileDetailUi(
            id = "p1",
            name = "Home",
            revision = 1L,
            serverIds = listOf("s1"),
            serverNames = listOf("Warsaw"),
            routing = RoutingConfigUi(defaultAction = "proxy"),
        ),
        language: String = "en",
        ack: PersistAck? = null,
    ) = ClientUiState(
        profiles = profiles,
        serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw", profileIds = profiles.map { it.id })),
        activeProfileId = profiles.first().id,
        editingRoutesProfileId = detail.id,
        editingProfileDetail = detail,
        activeSection = AppSection.RULES,
        activeRulesTab = tab,
        settings = SettingsUi(selectedProfileId = profiles.first().id, language = language, splitTunnel = split),
        installedApps = listOf(InstalledAppInfo("org.example.browser", "Browser")),
        persistAck = ack,
    )

    private fun routesCallbacks(
        onSaveSplit: (SplitTunnelUi) -> Unit = {},
        onSaveRouting: (String, RoutingConfigUi) -> Unit = { _, _ -> },
        onSelectProfile: (String) -> Unit = {},
    ) = RoutesScreenCallbacks(
        onSelectTab = {},
        onSelectProfile = onSelectProfile,
        onSaveProfileRouting = onSaveRouting,
        onEvaluateRoute = { _, _ -> },
        onConsumePendingDraft = {},
        onSaveRuleSet = {},
        onDeleteRuleSet = {},
        onSaveSplitTunnel = onSaveSplit,
        onRefreshInstalledApps = {},
    )

    @Test
    fun appsSaveWaitsForSuccessfulWriteThenShowsSavedUntilNextEdit() {
        var saves = 0
        var state by mutableStateOf(routesState(RulesTab.APPS))
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(360.dp, 640.dp)) {
                    RoutesScreen(uiState = state, callbacks = routesCallbacks(onSaveSplit = { saves++ }))
                }
            }
            }
        }
        composeRule.waitForIdle()
        // Disabled save keeps a click semantics action; inactivity is the disabled state.
        composeRule.onNodeWithTag("apps_save").assertIsDisplayed().assertIsNotEnabled()
        composeRule.onNodeWithText("Saved").assertIsDisplayed()

        composeRule.onNodeWithText("Browser").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("apps_save").assertIsEnabled().assertHasClickAction()
        composeRule.onNodeWithText("Save").assertIsDisplayed()

        composeRule.onNodeWithTag("apps_save").performClick()
        composeRule.onNodeWithTag("apps_save").performClick()
        composeRule.waitForIdle()
        assertEquals(1, saves)
        composeRule.onNodeWithText("Save").assertIsDisplayed()
        composeRule.onNodeWithTag("apps_save").assertIsNotEnabled()

        state = state.copy(
            settings = state.settings.copy(
                splitTunnel = state.settings.splitTunnel.copy(apps = listOf("org.example.browser")),
            ),
            persistAck = PersistAck(seq = 1L, channel = SplitEditor.APPS.ackChannel, ok = true),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("apps_save").assertIsNotEnabled()
        composeRule.onNodeWithText("Saved").assertIsDisplayed()

        composeRule.onNodeWithText("Browser").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Save").assertIsDisplayed()
        composeRule.onNodeWithTag("apps_save").assertIsEnabled()
    }

    @Test
    fun appsSaveFailureAndLateAckDoNotShowFalseSaved() {
        var state by mutableStateOf(routesState(RulesTab.APPS))
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(360.dp, 640.dp)) {
                    RoutesScreen(uiState = state, callbacks = routesCallbacks())
                }
            }
            }
        }
        composeRule.onNodeWithText("Browser").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("apps_save").performClick()
        composeRule.waitForIdle()

        state = state.copy(persistAck = PersistAck(seq = 1L, channel = SplitEditor.APPS.ackChannel, ok = false))
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Save").assertIsDisplayed()
        composeRule.onNodeWithTag("apps_save").assertIsEnabled()

        composeRule.onNodeWithTag("apps_save").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Browser").performClick()
        composeRule.waitForIdle()
        state = state.copy(
            settings = state.settings.copy(
                splitTunnel = state.settings.splitTunnel.copy(apps = listOf("org.example.browser")),
            ),
            persistAck = PersistAck(seq = 2L, channel = SplitEditor.APPS.ackChannel, ok = true),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Save").assertIsDisplayed()
        composeRule.onNodeWithTag("apps_save").assertIsEnabled()
    }

    @Test
    fun domainsAndPersonalRulesUseTheSameSaveCommitRules() {
        var domainSaves = 0
        var routeSaves = 0
        var submittedRouting: RoutingConfigUi? = null
        var state by mutableStateOf(
            routesState(
                tab = RulesTab.DOMAINS,
                split = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, domains = listOf("old.example")),
            ),
        )
        composeRule.setContent {
            TestLocale("en") {
                ProtomTheme(theme = THEME_LIGHT) {
                    Box(modifier = Modifier.size(360.dp, 640.dp)) {
                        RoutesScreen(
                            uiState = state,
                            callbacks = routesCallbacks(
                                onSaveSplit = { domainSaves++ },
                                onSaveRouting = { _, routing ->
                                    routeSaves++
                                    submittedRouting = routing
                                },
                            ),
                        )
                    }
                }
            }
        }
        composeRule.onNodeWithTag("routes_domains_section_toggle").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("domains_save").scrollToIfScrollable().assertIsNotEnabled()
        composeRule.onNodeWithText("Saved").assertIsDisplayed()

        composeRule.onNodeWithTag("routes_domains_input").performScrollTo()
        composeRule.onNodeWithTag("routes_domains_input").performTextReplacement("new.example")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("routes_domains_add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("new.example").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithTag("domains_save").assertIsEnabled()
        composeRule.onNodeWithTag("domains_save").scrollToIfScrollable().performClick()
        composeRule.waitForIdle()
        assertEquals(1, domainSaves)
        composeRule.onNodeWithTag("domains_save").assertIsNotEnabled()

        state = state.copy(
            settings = state.settings.copy(
                splitTunnel = state.settings.splitTunnel.copy(domains = listOf("old.example", "new.example")),
            ),
            persistAck = PersistAck(seq = 1L, channel = SplitEditor.DESTINATIONS.ackChannel, ok = true),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("domains_save").assertIsNotEnabled()

        val loadedDetail = checkNotNull(state.editingProfileDetail)
        state = state.copy(
            activeRulesTab = RulesTab.RULES,
            editingProfileDetail = loadedDetail.copy(revision = 0L),
        )
        composeRule.onNodeWithTag("routes_profile_loading").assertIsDisplayed()
        composeRule.onNodeWithTag("routes_header_add").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_save_banner").assertDoesNotExist()

        state = state.copy(editingProfileDetail = loadedDetail)
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_save_banner").assertDoesNotExist()
        composeRule.onNodeWithText("Saved").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_header_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher").performScrollTo().performTextReplacement("Rules.EXAMPLE")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithText("Add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_save_banner").assertIsEnabled()
        val listBounds = composeRule.onNodeWithTag("routes_rules_list").fetchSemanticsNode().boundsInRoot
        val saveBounds = composeRule.onNodeWithTag("routes_save_banner").fetchSemanticsNode().boundsInRoot
        assertTrue("Save is below the scrollable editor", saveBounds.top >= listBounds.bottom - 1f)
        composeRule.onNodeWithTag("routes_save_banner").performClick()
        composeRule.waitForIdle()
        assertEquals(1, routeSaves)
        composeRule.onNodeWithTag("routes_save_banner").assertIsNotEnabled()
        composeRule.onNodeWithText("Save").assertIsDisplayed()

        val submitted = checkNotNull(submittedRouting)
        val readBack = submitted.copy(
            rules = submitted.rules.map { it.copy(comment = it.name, domainSuffixes = listOf("rules.example")) },
        )

        // An ACK on its own still does not clear a draft awaiting canonical read-back.
        state = state.copy(
            persistAck = PersistAck(
                seq = 2L,
                channel = SaveCommitLogic.routesChannel("p1"),
                ok = true,
                routingReadBackRevision = 2L,
            ),
        )
        composeRule.onNodeWithTag("routes_save_banner").assertIsNotEnabled()
        composeRule.onNodeWithText("Save").assertIsDisplayed()
        composeRule.onNodeWithText("Saved").assertDoesNotExist()

        // Once the matched revision is visible, the footer leaves without changing its label.
        state = state.copy(
            editingProfileDetail = checkNotNull(state.editingProfileDetail).copy(revision = 2L, routing = readBack),
        )
        composeRule.onNodeWithTag("routes_save_banner").assertDoesNotExist()
        composeRule.onNodeWithText("Saved").assertDoesNotExist()
    }

    @Test
    fun profileSaveCleanStateProfileSwitchAndReentry() {
        var saves = 0
        val p1 = profile("p1", "Home")
        val p2 = profile("p2", "Office")
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.PROFILES,
                profiles = listOf(p1, p2),
                serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw")),
                activeProfileId = "p1",
                editingProfileDetail = ProfileDetailUi(
                    id = "p1",
                    name = "Home",
                    revision = 1L,
                    serverIds = listOf("s1"),
                    serverNames = listOf("Warsaw"),
                ),
                settings = SettingsUi(language = "en"),
            ),
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = ProfilesScreenCallbacks(
                        onSelectProfile = {},
                        onLoadProfileDetail = {},
                        onSaveProfileDetail = { saves++ },
                        onRenameProfile = { _, _ -> },
                        onDuplicateProfile = { _, _ -> },
                        onDeleteProfile = {},
                        onOpenRulesForProfile = {},
                        onOpenAddServer = {},
                        onReconnectNow = {},
                    ),
                    isWide = true,
                )
            }
            }
        }
        composeRule.waitForIdle()
        composeRule.onProfileListRow("Home").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsNotEnabled()
        composeRule.onNodeWithText("Saved").assertIsDisplayed()

        composeRule.onNodeWithTag("profile_name_input").performTextReplacement("Home Draft")
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsEnabled()
        composeRule.onNodeWithText("Save").performScrollTo().performClick()
        composeRule.waitForIdle()
        assertEquals(1, saves)
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsNotEnabled()
        composeRule.onNodeWithText("Save").performScrollTo().assertIsDisplayed()

        state = state.copy(
            persistAck = PersistAck(seq = 1L, channel = "profile:p1", ok = false),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_save").assertIsEnabled()

        composeRule.onProfileListRow("Office").performClick()
        composeRule.waitForIdle()
        state = state.copy(
            editingProfileDetail = ProfileDetailUi(
                id = "p2",
                name = "Office",
                revision = 1L,
                serverIds = listOf("s1"),
                serverNames = listOf("Warsaw"),
            ),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsNotEnabled()
        composeRule.onNodeWithText("Saved").assertIsDisplayed()
    }

    @Test
    fun mtuSaveAndRussianLabelsStayAccessible() {
        val russian = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "ru",
        )
        var mtuWrites = 0
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.MORE,
                activeMorePage = MorePage.SETTINGS,
                settings = SettingsUi(language = "ru", mtu = 1500),
            ),
        )
        composeRule.setContent {
            CompositionLocalProvider(
                LocalContext provides russian,
                LocalConfiguration provides russian.resources.configuration,
            ) {
                ProtomTheme(theme = THEME_LIGHT) {
                    MoreScreen(
                        uiState = state,
                        settingsActions = dev.protom.client.state.SettingsActions(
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
                            onSetMtu = { mtuWrites++ },
                        ),
                        diagnosticsActions = dev.protom.client.state.DiagnosticsActions(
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
                        ),
                        onSelectPage = {},
                        isWide = true,
                    )
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("settings_section_network").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("mtu_save").performScrollTo().assertIsNotEnabled()
        composeRule.onNodeWithText("Сохранено").assertIsDisplayed()

        composeRule.onNodeWithText("1500").performTextReplacement("1400")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("mtu_save").performScrollTo().assertIsEnabled()
        composeRule.onNodeWithText("Сохранить").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithTag("mtu_save").performScrollTo().assertIsDisplayed().performClick()
        composeRule.onNodeWithTag("mtu_save").performClick()
        composeRule.waitForIdle()
        assertEquals(1, mtuWrites)
        composeRule.onNodeWithText("Сохранить").assertIsDisplayed()

        state = state.copy(
            settings = state.settings.copy(mtu = 1400),
            persistAck = PersistAck(seq = 1L, channel = SaveCommitLogic.CHANNEL_MTU, ok = true),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("mtu_save").assertIsNotEnabled()
        composeRule.onNodeWithText("Сохранено").assertIsDisplayed()
    }

    @Test
    fun mtuSaveFailureKeepsDraftAndDoesNotShowSaved() {
        val russian = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "ru",
        )
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.MORE,
                activeMorePage = MorePage.SETTINGS,
                settings = SettingsUi(language = "ru", mtu = 1500),
            ),
        )
        composeRule.setContent {
            CompositionLocalProvider(
                LocalContext provides russian,
                LocalConfiguration provides russian.resources.configuration,
            ) {
                ProtomTheme(theme = THEME_LIGHT) {
                    MoreScreen(
                        uiState = state,
                        settingsActions = dev.protom.client.state.SettingsActions(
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
                            onSetMtu = {},
                        ),
                        diagnosticsActions = dev.protom.client.state.DiagnosticsActions(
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
                        ),
                        onSelectPage = {},
                        isWide = true,
                    )
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("settings_section_network").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("1500").performTextReplacement("1400")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("mtu_save").performScrollTo().assertIsEnabled()
        composeRule.onNodeWithTag("mtu_save").performClick()
        composeRule.waitForIdle()

        // Optimistic local persist, then rollback and a failed ack.
        state = state.copy(settings = state.settings.copy(mtu = 1400))
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Сохранено").assertDoesNotExist()
        state = state.copy(
            settings = state.settings.copy(mtu = 1500),
            persistAck = PersistAck(seq = 1L, channel = SaveCommitLogic.CHANNEL_MTU, ok = false),
        )
        composeRule.waitForIdle()
        composeRule.onNodeWithText("1400").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithTag("mtu_save").performScrollTo().assertIsEnabled()
        composeRule.onNodeWithText("Сохранить").assertIsDisplayed()
        composeRule.onNodeWithText("Сохранено").assertDoesNotExist()
    }
}
