package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.InstalledAppInfo
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreen
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.THEME_LIGHT
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Regression coverage for the Apps split-tunnel pane:
 *  - clearing the search resets the lazy list to the top (App 1 visible again);
 *  - in landscape side layout, search/IME collapses controls and clearing restores them.
 */
@RunWith(AndroidJUnit4::class)
class AppsSearchResetAndSideLayoutRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun routesState(installedApps: List<InstalledAppInfo>): ClientUiState = ClientUiState(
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
            )
        ),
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
        ),
        activeSection = AppSection.RULES,
        activeRulesTab = RulesTab.APPS,
        settings = SettingsUi(
            selectedProfileId = "p1",
            language = "en",
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = emptyList()),
        ),
        installedApps = installedApps,
    )

    private fun routesCallbacks(): RoutesScreenCallbacks = RoutesScreenCallbacks(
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

    private fun setRoutes(
        state: ClientUiState,
        width: Int,
        height: Int,
        forceViewport: Boolean = false,
        content: @Composable () -> Unit = {},
    ) {
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(
                    modifier = if (forceViewport) {
                        Modifier.testViewport(width.dp, height.dp)
                    } else {
                        Modifier.size(width.dp, height.dp)
                    },
                ) {
                    RoutesScreen(uiState = state, callbacks = routesCallbacks())
                    content()
                }
            }
            }
        }
    }

    private fun sampleApps(): List<InstalledAppInfo> =
        (1..12).map { idx -> InstalledAppInfo("org.example.app$idx", "App $idx") } +
            InstalledAppInfo("org.example.audio", "Audio Player")

    @Test
    fun clearingSearchResetsAppListToTopInPortrait() {
        setRoutes(routesState(sampleApps()), width = 360, height = 640)
        composeRule.waitForIdle()

        composeRule.onNodeWithText("App 1").assertIsDisplayed()
        composeRule.onNodeWithTag("apps_search").performTextInput("Audio")
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Audio Player").assertIsDisplayed()

        composeRule.onNodeWithContentDescription("Clear").performClick()
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("apps_search").assert(
            SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("")),
        )
        composeRule.onNodeWithText("App 1").assertIsDisplayed()
        composeRule.onNodeWithText("Exclude from VPN").assertIsDisplayed()
    }

    @Test
    fun sideLayoutCollapsesControlsWhileSearchingAndRestoresAfterClear() {
        setRoutes(routesState(sampleApps()), width = 780, height = 360, forceViewport = true)
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Exclude from VPN").assertLaidOut()
        composeRule.onNodeWithText("App 1").assertLaidOut()

        composeRule.onNodeWithTag("apps_search").performTextInput("Audio")
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Audio Player").assertLaidOut()
        composeRule.onNodeWithText("Exclude from VPN").assertDoesNotExist()
        composeRule.onNodeWithTag("apps_save").assertLaidOut()
        composeRule.onNodeWithText("Saved").assertLaidOut()

        composeRule.onNodeWithContentDescription("Clear").performClick()
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithText("Exclude from VPN").assertLaidOut()
        composeRule.onNodeWithText("App 1").assertLaidOut()
    }
}
