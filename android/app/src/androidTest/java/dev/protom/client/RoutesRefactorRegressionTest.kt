package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RouteDraftUi
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.RuleSetUi
import dev.protom.client.state.RulesTab
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.SettingsUi
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreen
import dev.protom.client.ui.RoutesScreenState
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.THEME_LIGHT
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class RoutesRefactorRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun baseState(
        tab: RulesTab = RulesTab.RULES,
        ruleSets: List<RuleSetUi> = emptyList(),
        pendingDraft: RouteDraftUi? = null,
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
        ruleSets = ruleSets,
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
        pendingRouteDraft = pendingDraft,
        settings = SettingsUi(selectedProfileId = "p1", language = "en"),
    )

    private fun callbacks(
        onSaveProfileRouting: (String, RoutingConfigUi) -> Unit = { _, _ -> },
        onConsumePendingDraft: () -> Unit = {},
        onApplyRemoteRuleSet: (String, String) -> Unit = { _, _ -> },
        onAttachRuleSet: (String, String, Boolean) -> Unit = { _, _, _ -> },
    ): RoutesScreenCallbacks = RoutesScreenCallbacks(
        onSelectTab = {},
        onSelectProfile = {},
        onSaveProfileRouting = onSaveProfileRouting,
        onEvaluateRoute = { _, _ -> },
        onConsumePendingDraft = onConsumePendingDraft,
        onSaveRuleSet = {},
        onDeleteRuleSet = {},
        onSaveSplitTunnel = {},
        onRefreshInstalledApps = {},
        onApplyRemoteRuleSet = onApplyRemoteRuleSet,
        onAttachRuleSet = onAttachRuleSet,
    )

    private fun setRoutes(
        state: ClientUiState,
        cb: RoutesScreenCallbacks,
        content: @Composable () -> Unit = {},
    ) {
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(360.dp, 640.dp)) {
                    RoutesScreen(uiState = state, callbacks = cb)
                    content()
                }
            }
            }
        }
    }

    @Test
    fun sameGripReordersUpThenDownAndWritesOnlyOnExplicitSave() {
        val state = baseState()
        val rules = listOf(
            RouteRuleUi(id = "a", name = "Alpha", domainSuffixes = listOf("alpha.example")),
            RouteRuleUi(id = "b", name = "Beta", domainSuffixes = listOf("beta.example")),
        )
        val saved = mutableListOf<RoutingConfigUi>()
        setRoutes(
            state.copy(
                editingProfileDetail = state.editingProfileDetail!!.copy(
                    routing = RoutingConfigUi(rules = rules, defaultAction = "proxy"),
                ),
            ),
            callbacks(onSaveProfileRouting = { _, routing -> saved.add(routing) }),
        )
        val list = composeRule.onNodeWithTag("routes_rules_list", useUnmergedTree = true)
        val a = composeRule.onNodeWithTag("routes_rule_grip_a", useUnmergedTree = true)
        val b = composeRule.onNodeWithTag("routes_rule_grip_b", useUnmergedTree = true)
        list.performScrollToNode(hasTestTag("routes_rule_grip_b"))
        a.assertIsDisplayed()
        b.assertIsDisplayed()

        fun dragBOverA() {
            val viewport = list.fetchSemanticsNode().boundsInRoot
            val start = b.fetchSemanticsNode().boundsInRoot.center - viewport.topLeft
            val aY = a.fetchSemanticsNode().boundsInRoot.center.y - viewport.top
            val extra = with(composeRule.density) { 22.dp.toPx() }
            val endY = (aY + if (aY > start.y) extra else -extra).coerceIn(1f, viewport.height - 1f)
            list.performTouchInput {
                down(start)
                repeat(16) { step -> moveTo(Offset(start.x, start.y + (endY - start.y) * (step + 1) / 16f)) }
                up()
            }
            composeRule.waitForIdle()
        }

        dragBOverA()
        assertTrue(b.fetchSemanticsNode().boundsInRoot.center.y < a.fetchSemanticsNode().boundsInRoot.center.y)
        dragBOverA()
        assertTrue(a.fetchSemanticsNode().boundsInRoot.center.y < b.fetchSemanticsNode().boundsInRoot.center.y)
        dragBOverA()
        assertTrue(b.fetchSemanticsNode().boundsInRoot.center.y < a.fetchSemanticsNode().boundsInRoot.center.y)
        composeRule.runOnIdle { assertTrue(saved.isEmpty()) }
        composeRule.onNodeWithTag("routes_save_banner").performClick()
        composeRule.runOnIdle { assertEquals(listOf("b", "a"), saved.single().rules.map { it.id }) }
    }

    @Test
    fun rulesHeaderAddOpensFocusedEditorAndSavesPersonalRule() {
        var savedRouting: RoutingConfigUi? = null
        var savedProfileId: String? = null
        setRoutes(
            baseState(tab = RulesTab.RULES),
            callbacks(onSaveProfileRouting = { pid, routing ->
                savedProfileId = pid
                savedRouting = routing
            }),
        )
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("routes_header_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher").assertIsDisplayed().assertIsFocused()
        composeRule.onNodeWithTag("routes_new_rule_matcher").performTextInput("example.org")
        composeRule.waitForIdle()
        composeRule.closeKeyboardForAction()

        composeRule.onNodeWithText("Add").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher").assertDoesNotExist()
        composeRule.onNodeWithText("example.org").performScrollTo().assertIsDisplayed()

        // Draft is now unsaved: badge must switch away from "Saved".
        composeRule.onNodeWithText("Unsaved").assertIsDisplayed()
        composeRule.onNodeWithText("Saved").assertDoesNotExist()
        composeRule.onNodeWithTag("routes_save_banner").performClick()
        composeRule.waitForIdle()

        assertEquals("p1", savedProfileId)
        val routing = savedRouting
        assertNotNull(routing)
        assertEquals(1, routing!!.rules.size)
        assertEquals(listOf("example.org"), routing.rules.first().domainSuffixes)
        assertEquals("proxy", routing.defaultAction)
    }

    @Test
    fun pendingRouteDraftOpensEditorWithPrefilledMatcher() {
        setRoutes(
            baseState(
                tab = RulesTab.RULES,
                pendingDraft = RouteDraftUi(domain = "blocked.example", suggestedAction = "proxy"),
            ),
            callbacks(),
        )
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("routes_new_rule_matcher").assertIsDisplayed()
            .assert(
                SemanticsMatcher.expectValue(
                    SemanticsProperties.EditableText,
                    androidx.compose.ui.text.AnnotatedString("blocked.example"),
                ),
            )
    }

    @Test
    fun combinedListsTabShowsCatalogAndDataUpdatesSeparatelyWithRuleSetCheckbox() {
        val remoteSet = RuleSetUi(
            id = "rs-remote",
            name = "Remote set",
            description = "Remote",
            enabled = true,
            attachmentStatus = "not_attached",
            remoteUrl = "https://example.org/rules.txt",
            domains = listOf("example.org"),
        )
        val localSet = RuleSetUi(
            id = "rs-local",
            name = "Local set",
            enabled = true,
            attachmentStatus = "not_attached",
        )
        var appliedId: String? = null
        var appliedUrl: String? = null
        var attachCall: Triple<String, String, Boolean>? = null
        setRoutes(
            baseState(tab = RulesTab.SETS, ruleSets = listOf(remoteSet, localSet)),
            callbacks(
                onApplyRemoteRuleSet = { id, url ->
                    appliedId = id
                    appliedUrl = url
                },
                onAttachRuleSet = { pid, rsId, attach -> attachCall = Triple(pid, rsId, attach) },
            ),
        )
        composeRule.waitForIdle()

        // Domains and sets are merged into one top-level tab.
        composeRule.onNodeWithText("Personal rules").assertExists()
        composeRule.onNodeWithText("Domains & sets").assertExists()
        composeRule.onNodeWithText("Apps").assertExists()
        composeRule.onNodeWithText("Sets").assertDoesNotExist()

        // The useless country/catalog updater block is gone from Android.
        composeRule.onNodeWithTag("routes_catalog_update_button").assertDoesNotExist()
        composeRule.onNodeWithText("Update catalog").assertDoesNotExist()
        composeRule.onNodeWithText("Country").assertDoesNotExist()

        // Working templates and download-mirror sources remain available.
        composeRule.onNodeWithTag("routes_lists_scroll")
            .performScrollToNode(hasTestTag("routes_templates_section_toggle"))
        composeRule.onNodeWithTag("routes_templates_section_toggle").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_lists_scroll")
            .performScrollToNode(hasTestTag("routes_sources_section"))
        composeRule.onNodeWithTag("routes_sources_section").assertIsDisplayed()

        // Explicit Update on a remote set downloads its data; local set has no Update.
        composeRule.onNodeWithTag("routes_lists_scroll")
            .performScrollToNode(hasTestTag("routes_ruleset_update_rs-remote"))
        composeRule.onNodeWithTag("routes_ruleset_update_rs-remote").assertIsDisplayed().performClick()
        composeRule.waitForIdle()
        assertEquals("rs-remote", appliedId)
        assertEquals("", appliedUrl)
        composeRule.onNodeWithTag("routes_ruleset_update_rs-local").assertDoesNotExist()

        // Simple checkbox attaches the ready set to the selected profile.
        composeRule.onNodeWithTag("routes_lists_scroll")
            .performScrollToNode(hasTestTag("routes_ruleset_check_rs-remote"))
        composeRule.onNodeWithTag("routes_ruleset_check_rs-remote").assertIsDisplayed().performClick()
        composeRule.waitForIdle()
        assertEquals(Triple("p1", "rs-remote", true), attachCall)
    }

    @Test
    fun newSetEditorOpensFromHeaderAddAndFocusesName() {
        setRoutes(baseState(tab = RulesTab.SETS), callbacks())
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("routes_header_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_set_name").assertIsDisplayed().assertIsFocused()
        // Save is disabled until a set name is entered.
        composeRule.onNodeWithText("Save").assertIsNotEnabled()
    }

    @Test
    fun routeDraftAndOpenEditorSurviveScreenDisposal() {
        val draftState = RoutesScreenState()
        var visible by mutableStateOf(true)
        val state = baseState(tab = RulesTab.RULES)
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_LIGHT) {
                Box(modifier = Modifier.size(360.dp, 640.dp)) {
                    if (visible) {
                        RoutesScreen(
                            uiState = state,
                            callbacks = callbacks(),
                            state = draftState,
                        )
                    } else {
                        androidx.compose.material3.Text("elsewhere")
                    }
                }
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("routes_header_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher")
            .assertIsDisplayed()
            .performTextInput("persist.example")
        composeRule.waitForIdle()

        visible = false
        composeRule.waitForIdle()
        composeRule.onNodeWithText("elsewhere").assertIsDisplayed()

        visible = true
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("routes_new_rule_matcher")
            .assertIsDisplayed()
            .assert(
                SemanticsMatcher.expectValue(
                    SemanticsProperties.EditableText,
                    AnnotatedString("persist.example"),
                ),
            )
    }
}
