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
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.InstalledAppInfo
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RoutingApplyStatus
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.SessionState
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SnapshotUi
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreen
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.THEME_LIGHT
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class SaveStatusDedupRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun profile() = ProfileMetaUi(
        id = "p1",
        name = "Home",
        serverCount = 1,
        serverNames = listOf("Warsaw"),
        balanceMode = "single",
        hasAuth = false,
        allowExternalListen = false,
        serverIds = listOf("s1"),
    )

    private fun routesState(
        tab: RulesTab,
        language: String = "ru",
        routingStatus: RoutingApplyStatus = RoutingApplyStatus.SAVED,
        snapshot: SnapshotUi = SnapshotUi(),
        routingApplyStatus: RoutingApplyStatus = RoutingApplyStatus.SAVED,
    ) = ClientUiState(
        profiles = listOf(profile()),
        serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw", profileIds = listOf("p1"))),
        activeProfileId = "p1",
        editingRoutesProfileId = "p1",
        editingProfileDetail = ProfileDetailUi(
            id = "p1",
            name = "Home",
            revision = 1L,
            serverIds = listOf("s1"),
            serverNames = listOf("Warsaw"),
            routing = RoutingConfigUi(defaultAction = "proxy"),
            routingStatus = routingStatus,
        ),
        activeSection = AppSection.RULES,
        activeRulesTab = tab,
        settings = SettingsUi(
            selectedProfileId = "p1",
            language = language,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE),
        ),
        installedApps = listOf(InstalledAppInfo("org.example.browser", "Browser")),
        snapshot = snapshot,
        routingApplyStatus = routingApplyStatus,
    )

    private fun callbacks() = RoutesScreenCallbacks(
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

    private fun setRussianRoutes(state: ClientUiState, width: Int = 360, height: Int = 720) {
        val russian = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "ru",
        )
        composeRule.setContent {
            CompositionLocalProvider(
                LocalContext provides russian,
                LocalConfiguration provides russian.resources.configuration,
            ) {
                ProtomTheme(theme = THEME_LIGHT) {
                    Box(
                        modifier = if (width >= 840) {
                            Modifier.testViewport(width.dp, height.dp)
                        } else {
                            Modifier.size(width.dp, height.dp)
                        },
                    ) {
                        RoutesScreen(uiState = state, callbacks = callbacks())
                    }
                }
            }
        }
        composeRule.waitForIdle()
    }

    private fun assertSingleSavedLabel() {
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(1)
        composeRule.onNodeWithText("Сохранено").assertIsDisplayed()
    }

    @Test
    fun personalRulesCleanStateHasNoSaveBarAndKeepsProfile() {
        setRussianRoutes(routesState(RulesTab.RULES))

        composeRule.onNodeWithTag("routes_save_banner").assertDoesNotExist()
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(0)
        composeRule.onNodeWithTag("routes_status_badge").assertDoesNotExist()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
        composeRule.onNodeWithText("Есть несохранённые изменения").assertDoesNotExist()

        composeRule.onNodeWithTag("routes_rules_list").performScrollToNode(hasTestTag("routes_check_toggle"))
        composeRule.onNodeWithTag("routes_catch_all_toggle").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_catch_all_slider").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_catch_all_server").assertDoesNotExist()
    }

    @Test
    fun personalRulesEditShowsSaveAndUnsavedWithoutSavedRepeat() {
        var state by mutableStateOf(routesState(RulesTab.RULES))
        val russian = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "ru",
        )
        composeRule.setContent {
            CompositionLocalProvider(
                LocalContext provides russian,
                LocalConfiguration provides russian.resources.configuration,
            ) {
                ProtomTheme(theme = THEME_LIGHT) {
                    Box(modifier = Modifier.size(360.dp, 720.dp)) {
                        RoutesScreen(uiState = state, callbacks = callbacks())
                    }
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(0)

        composeRule.onNodeWithTag("routes_header_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher").performScrollTo().performTextInput("news.example")
        composeRule.waitForIdle()
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithText("Добавить").performScrollTo().assertIsEnabled().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher").assertDoesNotExist()
        composeRule.onNodeWithText("news.example").performScrollTo().assertIsDisplayed()

        composeRule.onNodeWithTag("routes_save_banner").assertIsEnabled()
        composeRule.onNodeWithText("Сохранить").assertIsDisplayed()
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(0)
        composeRule.onNodeWithText("Есть несохранённые изменения").assertIsDisplayed()
        composeRule.onNodeWithTag("routes_status_badge").assertIsDisplayed()
        composeRule.onNodeWithText("Не сохранено").assertIsDisplayed()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
    }

    @Test
    fun personalRulesKeepsActiveAndPendingBadges() {
        var state by mutableStateOf(
            routesState(
                tab = RulesTab.RULES,
                routingStatus = RoutingApplyStatus.ACTIVE,
                snapshot = SnapshotUi(state = SessionState.RUNNING, profileId = "p1", profileName = "Home"),
                routingApplyStatus = RoutingApplyStatus.ACTIVE,
            ),
        )
        val russian = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "ru",
        )
        composeRule.setContent {
            CompositionLocalProvider(
                LocalContext provides russian,
                LocalConfiguration provides russian.resources.configuration,
            ) {
                ProtomTheme(theme = THEME_LIGHT) {
                    Box(modifier = Modifier.size(360.dp, 720.dp)) {
                        RoutesScreen(uiState = state, callbacks = callbacks())
                    }
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(0)
        composeRule.onNodeWithTag("routes_status_badge").assertIsDisplayed()
        composeRule.onNodeWithText("Действует").assertIsDisplayed()

        state = state.copy(
            routingApplyStatus = RoutingApplyStatus.PENDING_APPLY,
            editingProfileDetail = state.editingProfileDetail?.copy(
                routingStatus = RoutingApplyStatus.PENDING_APPLY,
            ),
        )
        composeRule.waitForIdle()
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(0)
        composeRule.onNodeWithText("Ожидает применения").assertIsDisplayed()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
    }

    @Test
    fun domainsAndAppsTabsShowSavedOnce() {
        var state by mutableStateOf(routesState(RulesTab.DOMAINS))
        val russian = LocaleHelper.wrapContext(
            InstrumentationRegistry.getInstrumentation().targetContext,
            "ru",
        )
        composeRule.setContent {
            CompositionLocalProvider(
                LocalContext provides russian,
                LocalConfiguration provides russian.resources.configuration,
            ) {
                ProtomTheme(theme = THEME_LIGHT) {
                    Box(modifier = Modifier.size(360.dp, 720.dp)) {
                        RoutesScreen(uiState = state, callbacks = callbacks())
                    }
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_domains_section_toggle").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("domains_save").scrollToIfScrollable().assertIsDisplayed().assertIsNotEnabled()
        assertSingleSavedLabel()

        state = state.copy(activeRulesTab = RulesTab.APPS)
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("apps_save").assertIsDisplayed().assertIsNotEnabled()
        assertSingleSavedLabel()
    }

    @Test
    fun personalRulesWideCleanStateHasNoSaveBar() {
        setRussianRoutes(routesState(RulesTab.RULES), width = 840, height = 720)
        composeRule.onNodeWithTag("routes_save_banner").assertDoesNotExist()
        composeRule.onAllNodesWithText("Сохранено").assertCountEquals(0)
        composeRule.onNodeWithText("Home").assertLaidOut()
        composeRule.onNodeWithTag("routes_status_badge").assertDoesNotExist()
    }
}
