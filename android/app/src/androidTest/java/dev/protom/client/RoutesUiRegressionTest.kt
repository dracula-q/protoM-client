package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isToggleable
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextReplacement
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
        content: @Composable () -> Unit = {},
    ) {
        composeRule.setContent {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(width.dp, height.dp)) {
                    RoutesScreen(uiState = state, callbacks = callbacks)
                    content()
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
                domains = listOf("old.example"),
                cidrs = listOf("10.0.0.0/8"),
                apps = listOf("org.example.video"),
            ),
        )
        setRoutes(state, routesCallbacks(onSaveSplit = { saved = it }))
        // First open stays compact: split-tunnel editor is behind an explicit disclosure.
        composeRule.onNodeWithTag("routes_domains_input").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_domains_section_toggle").performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Mode").assertIsDisplayed()
        composeRule.onNodeWithText("old.example").assertIsDisplayed()

        composeRule.onNodeWithTag("routes_domains_input").performTextInput("New.Example.com")
        composeRule.onNodeWithTag("routes_domains_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("new.example.com").assertIsDisplayed()

        composeRule.onNodeWithTag("routes_cidrs_input").performTextInput("192.0.2.9/24")
        composeRule.onNodeWithTag("routes_cidrs_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("192.0.2.0/24").assertIsDisplayed()

        composeRule.onNodeWithText("Save").performClick()
        composeRule.waitForIdle()

        val result = saved
        assertNotNull(result)
        assertEquals(SplitTunnelMode.EXCLUDE, result!!.mode)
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
        composeRule.onNodeWithTag("routes_domains_section_toggle").performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("routes_domains_input").performTextInput("bad domain")
        composeRule.onNodeWithTag("routes_domains_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Enter a valid domain, e.g. example.com, .ru or *.example.com")
            .assertIsDisplayed()

        composeRule.onNodeWithTag("routes_domains_input").performTextReplacement("Example.com")
        composeRule.onNodeWithTag("routes_domains_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("This entry is already in the list").assertIsDisplayed()
        assertEquals(null, saved)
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
        setRoutes(state, routesCallbacks(), width = 640, height = 300)

        composeRule.onNodeWithText("App 1").assertIsDisplayed()
        composeRule.onNodeWithText("App 2").assertIsDisplayed()
        composeRule.onNodeWithText("App 3").assertIsDisplayed()
    }

    @Test
    fun domainsTabRendersInLandscapeCompactHeight() {
        val state = routesState(
            tab = RulesTab.DOMAINS,
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, domains = listOf("example.com")),
        )
        setRoutes(state, routesCallbacks(), width = 640, height = 300)
        composeRule.onNodeWithTag("routes_domains_section_toggle").performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Mode").assertIsDisplayed()
        composeRule.onNodeWithText("Save").assertIsDisplayed()
    }
}
