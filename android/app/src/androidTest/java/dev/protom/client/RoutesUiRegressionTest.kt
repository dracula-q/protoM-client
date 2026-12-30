package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isToggleable
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeLeft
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
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class RoutesUiRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    @Test
    fun routingSubtabsSwitchByTapAndIgnoreBodySwipes() {
        var state by mutableStateOf(routesState(RulesTab.RULES))
        composeRule.setContent {
            TestLocale("en") {
                ProtomTheme(theme = THEME_LIGHT) {
                    Box(Modifier.size(360.dp, 640.dp)) {
                        RoutesScreen(
                            uiState = state,
                            callbacks = routesCallbacks().copy(onSelectTab = { tab ->
                                state = state.copy(activeRulesTab = tab)
                            }),
                        )
                    }
                }
            }
        }

        composeRule.onNodeWithTag("routes_rules_list").performTouchInput { swipeLeft() }
        composeRule.onNodeWithTag("routes_rules_list").assertIsDisplayed()

        composeRule.onNodeWithText("Domains & sets").performClick()
        composeRule.onNodeWithTag("routes_lists_scroll").assertIsDisplayed()
        composeRule.onNodeWithTag("routes_rules_list").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_lists_scroll").performTouchInput { swipeLeft() }
        composeRule.onNodeWithTag("routes_lists_scroll").assertIsDisplayed()

        composeRule.onNodeWithText("Apps").performClick()
        composeRule.onNodeWithTag("apps_search").assertIsDisplayed().performTextInput("example")
        assertEquals(RulesTab.APPS, state.activeRulesTab)
    }

    private fun routesState(
        tab: RulesTab,
        splitTunnel: SplitTunnelUi = SplitTunnelUi(),
        installedApps: List<InstalledAppInfo> = emptyList(),
    ): ClientUiState = ClientUiState(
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
        activeRulesTab = tab,
        settings = SettingsUi(selectedProfileId = "p1", language = "en", splitTunnel = splitTunnel),
        installedApps = installedApps,
    )

    private fun routesCallbacks(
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

    private fun setRoutes(
        state: ClientUiState,
        callbacks: RoutesScreenCallbacks,
        width: Int = 360,
        height: Int = 640,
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
                    RoutesScreen(uiState = state, callbacks = callbacks)
                    content()
                }
            }
            }
        }
    }

    @Test
    fun domainsTabAddsValidatesAndSavesDomainsCidrsPreservingApps() {
        var saved: SplitTunnelUi? = null
        val state = routesState(
            tab = RulesTab.DOMAINS,
            splitTunnel = SplitTunnelUi(
                mode = SplitTunnelMode.EXCLUDE,
                domainMode = SplitTunnelMode.INCLUDE,
                domains = listOf("old.example"),
                cidrs = listOf("10.0.0.0/8"),
                apps = listOf("org.example.video"),
            ),
        )
        setRoutes(state, routesCallbacks(onSaveSplit = { saved = it }))
        // First open stays compact: split-tunnel editor is behind an explicit disclosure.
        composeRule.onNodeWithTag("routes_domains_input").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_domains_section_toggle").performScrollTo().performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Mode").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithText("old.example").performScrollTo().assertIsDisplayed()

        composeRule.onNodeWithTag("routes_domains_input").performScrollTo().performTextInput("New.Example.com")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("routes_domains_add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("new.example.com").performScrollTo().assertIsDisplayed()

        composeRule.onNodeWithTag("routes_cidrs_input").performScrollTo().performTextInput("192.0.2.9/24")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("routes_cidrs_add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("192.0.2.0/24").performScrollTo().assertIsDisplayed()

        composeRule.onNodeWithTag("domains_save").scrollToIfScrollable().performClick()
        composeRule.waitForIdle()

        val result = saved
        assertNotNull(result)
        assertEquals(SplitTunnelMode.EXCLUDE, result!!.mode)
        assertEquals(SplitTunnelMode.INCLUDE, result.domainMode)
        assertEquals(listOf("old.example", "new.example.com"), result.domains)
        assertEquals(listOf("10.0.0.0/8", "192.0.2.0/24"), result.cidrs)
        assertEquals(listOf("org.example.video"), result.apps)
    }

    @Test
    fun domainsEditorRejectsInvalidAndDuplicateEntries() {
        var saved: SplitTunnelUi? = null
        val state = routesState(
            tab = RulesTab.DOMAINS,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, domains = listOf("example.com")),
        )
        setRoutes(state, routesCallbacks(onSaveSplit = { saved = it }))
        composeRule.onNodeWithTag("routes_domains_section_toggle").performScrollTo().performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("routes_domains_input").performScrollTo().performTextInput("bad domain")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("routes_domains_add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Enter a valid domain, e.g. example.com, .ru or *.example.com")
            .performScrollTo()
            .assertIsDisplayed()

        composeRule.onNodeWithTag("routes_domains_input").performScrollTo().performTextReplacement("Example.com")
        composeRule.closeKeyboardForAction()
        composeRule.onNodeWithTag("routes_domains_add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("This entry is already in the list").performScrollTo().assertIsDisplayed()
        assertEquals(null, saved)
    }

    @Test
    fun firstAppsFrameDoesNotReportEverySavedPackageAsMissing() {
        val state = routesState(
            tab = RulesTab.APPS,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.INCLUDE, apps = listOf("org.example.installed")),
        )
        setRoutes(state, routesCallbacks(), width = 640, height = 300, forceViewport = true)
        composeRule.onNodeWithText("Loading apps…").assertLaidOut()
        composeRule.onNodeWithText("Saved apps not found in the app list").assertDoesNotExist()
        composeRule.onNodeWithText("not listed").assertDoesNotExist()
    }

    @Test
    fun appsTabShowsMultipleRowsAndFiltersImmediatelyInPortrait() {
        val apps = (1..8).map { idx ->
            InstalledAppInfo("org.example.app$idx", "App $idx")
        } + InstalledAppInfo("org.example.audio", "Audio")
        val state = routesState(
            tab = RulesTab.APPS,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = emptyList()),
            installedApps = apps,
        )
        setRoutes(state, routesCallbacks(), width = 360, height = 640)

        // Regression: old fixed header left room for only two app rows.
        composeRule.onNodeWithText("App 1").assertIsDisplayed()
        composeRule.onNodeWithText("App 2").assertIsDisplayed()
        composeRule.onNodeWithText("App 3").assertIsDisplayed()
        composeRule.onNodeWithText("App 4").assertIsDisplayed()

        composeRule.onNodeWithTag("apps_search").performTextInput("Audio")
        composeRule.waitForIdle()
        // Match the result row, not the search field whose EditableText is also "Audio".
        composeRule.onNode(hasText("Audio") and isToggleable()).assertIsDisplayed()
        // While searching, explanatory controls collapse so results stay visible.
        composeRule.onNodeWithText("Selected apps connect directly outside the VPN.").assertDoesNotExist()
    }

    @Test
    fun appsTabUsesFullHeightListInLandscape() {
        val apps = (1..8).map { idx ->
            InstalledAppInfo("org.example.app$idx", "App $idx")
        }
        val state = routesState(
            tab = RulesTab.APPS,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = emptyList()),
            installedApps = apps,
        )
        setRoutes(state, routesCallbacks(), width = 640, height = 300, forceViewport = true)

        composeRule.onNodeWithText("App 1").assertLaidOut()
        composeRule.onNodeWithText("App 2").assertLaidOut()
        composeRule.onNodeWithText("App 3").assertLaidOut()
    }

    @Test
    fun domainsTabRendersInLandscapeCompactHeight() {
        val state = routesState(
            tab = RulesTab.DOMAINS,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, domains = listOf("example.com")),
        )
        setRoutes(state, routesCallbacks(), width = 640, height = 300, forceViewport = true)
        composeRule.onNodeWithTag("routes_domains_section_toggle").performScrollTo().performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Mode").performScrollTo().assertLaidOut()
        composeRule.onNodeWithTag("domains_save").scrollToIfScrollable().assertLaidOut()
        composeRule.onNodeWithText("Saved").assertLaidOut()
    }
}
