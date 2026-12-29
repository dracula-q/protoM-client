package dev.protom.client

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.text.AnnotatedString
import androidx.test.ext.junit.runners.AndroidJUnit4
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.Formatters
import dev.protom.client.state.ImportModeChoice
import dev.protom.client.state.ImportUiState
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.PersistAck
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.state.ServersTab
import dev.protom.client.state.ValidationResultUi
import dev.protom.client.ui.ProfilesScreen
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.ServersScreen
import dev.protom.client.ui.ServersScreenCallbacks
import dev.protom.client.ui.THEME_DARK
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Regression coverage for the Android "Add" flows:
 *  - Servers empty library -> Add tab must render the multiline editor without
 *    Compose's nested infinite-height verticalScroll crash.
 *  - Profiles empty import / new-profile controls must open cleanly.
 *  - Profile form can add free library servers, import a new server, remove the
 *    last server, and duplicate with a collision-free name.
 *  - Import editor clears stale text when a file picker replaces the buffer and
 *    exposes an explicit Clear action.
 */
@RunWith(AndroidJUnit4::class)
class AddFlowsComposeUiTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun profilesCallbacks(
        onSaveProfileDetail: (ProfileDetailUi) -> Unit = {},
        onDuplicateProfile: (String, String) -> Unit = { _, _ -> },
        onOpenAddServer: () -> Unit = {},
    ): ProfilesScreenCallbacks = ProfilesScreenCallbacks(
        onSelectProfile = {},
        onLoadProfileDetail = {},
        onSaveProfileDetail = onSaveProfileDetail,
        onRenameProfile = { _, _ -> },
        onDuplicateProfile = onDuplicateProfile,
        onDeleteProfile = {},
        onOpenRulesForProfile = {},
        onOpenAddServer = onOpenAddServer,
        onReconnectNow = {},
    )

    private fun serversCallbacks(
        onSelectTab: (ServersTab) -> Unit = {},
        onRenameServer: (String, String) -> Unit = { _, _ -> },
        onDuplicateServer: (String, String) -> Unit = { _, _ -> },
        onImportTextChanged: (String) -> Unit = {},
        onClearImport: () -> Unit = {},
    ): ServersScreenCallbacks = ServersScreenCallbacks(
        onSelectTab = onSelectTab,
        onRenameServer = onRenameServer,
        onDuplicateServer = onDuplicateServer,
        onDeleteServer = { _, _, _ -> },
        onProbeServer = {},
        onImportTextChanged = onImportTextChanged,
        onPasteFromClipboard = { null },
        onOpenFile = {},
        onClearImport = onClearImport,
        onSetCreateProfileForSingle = {},
        onSetMultiImportMode = { _: ImportModeChoice -> },
        onExternalAckChange = {},
        onConfirmMemoryOnlyImport = {},
        onCommitImport = {},
    )

    @Test
    fun serversEmptyLibraryAddTabRendersEditorAndClearWorks() {
        var state by mutableStateOf(ClientUiState(activeSection = AppSection.SERVERS))
        var typed = ""
        var cleared = 0
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ServersScreen(
                    uiState = state,
                    callbacks = serversCallbacks(
                        onSelectTab = { tab -> state = state.copy(activeServersTab = tab) },
                        onImportTextChanged = { text ->
                            typed = text
                            state = state.copy(
                                importState = if (text.isBlank()) {
                                    ImportUiState()
                                } else {
                                    state.importState.copy(
                                        hasBuffer = true,
                                        summary = Formatters.summarizeImportBuffer(text.toByteArray(Charsets.UTF_8)),
                                    )
                                },
                            )
                        },
                        onClearImport = {
                            cleared++
                            state = state.copy(importState = ImportUiState())
                        },
                    ),
                )
            }
            }
        }
        composeRule.waitForIdle()

        // Both the empty-card button and the tab are labelled "Add"; pick the tab.
        composeRule.onNode(
            hasText("Add") and SemanticsMatcher.expectValue(SemanticsProperties.Role, Role.Tab),
        ).performClick()
        composeRule.waitForIdle()
        assertEquals(ServersTab.ADD, state.activeServersTab)
        composeRule.onNodeWithText("Link or JSON").assertIsDisplayed()

        composeRule.onNode(hasSetTextAction()).performTextInput("protom://example")
        composeRule.waitForIdle()
        assertEquals("protom://example", typed)
        composeRule.onNodeWithText("Clear").performClick()
        composeRule.waitForIdle()
        assertEquals(1, cleared)
        composeRule.onNode(hasSetTextAction()).assert(
            SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("")),
        )
        assertTrue(composeRule.onAllNodesWithText("Clear").fetchSemanticsNodes().isEmpty())
    }

    @Test
    fun profilesEmptyImportAndNewProfileControlsWork() {
        val state = ClientUiState(activeSection = AppSection.PROFILES)
        var importClicks = 0
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = profilesCallbacks(onOpenAddServer = { importClicks++ }),
                    isWide = false,
                )
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Import profile").performClick()
        assertEquals(1, importClicks)

        composeRule.onNodeWithContentDescription("New profile").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("New profile name").assertIsDisplayed()
        composeRule.onNodeWithText("Save").performScrollTo().assertIsNotEnabled()

        // Phone create uses Back; the wide editor keeps an explicit Cancel.
        val cancel = composeRule.onAllNodesWithText("Cancel")
        if (cancel.fetchSemanticsNodes().isNotEmpty()) {
            cancel[0].performScrollTo().performClick()
        } else {
            composeRule.onNodeWithTag("profile_editor_back").performClick()
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("No profiles yet").assertIsDisplayed()
    }

    @Test
    fun newProfileIsIndependentAndFailedCreateKeepsTheDraftForRetry() {
        val existing = ProfileDetailUi(
            id = "p1", name = "Home", revision = 6L,
            serverIds = listOf("s1"), serverNames = listOf("Warsaw"),
            ruleSetIds = listOf("private-set"),
            routing = RoutingConfigUi(
                rules = listOf(RouteRuleUi(id = "prior", domainSuffixes = listOf("example.test"), action = "direct")),
                defaultAction = "direct",
            ),
        )
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.PROFILES,
                profiles = listOf(
                    ProfileMetaUi(
                        id = "p1", name = "Home", serverCount = 1, serverNames = listOf("Warsaw"),
                        balanceMode = "single", hasAuth = false, allowExternalListen = false,
                        serverIds = listOf("s1"), ruleSetIds = listOf("private-set"),
                    ),
                ),
                serversLibrary = listOf(
                    ServerLibraryItemUi(id = "s1", name = "Warsaw"),
                    ServerLibraryItemUi(id = "s2", name = "Amsterdam"),
                ),
                activeProfileId = "p1",
                editingProfileDetail = existing,
            ),
        )
        val submitted = mutableListOf<ProfileDetailUi>()
        composeRule.setContent {
            TestLocale("en") {
                ProtomTheme(theme = THEME_DARK) {
                    ProfilesScreen(
                        uiState = state,
                        callbacks = profilesCallbacks(onSaveProfileDetail = { submitted.add(it) }),
                        isWide = false,
                    )
                }
            }
        }
        composeRule.onNodeWithTag("profile_add").performClick()
        composeRule.onNodeWithTag("profile_name_input").performTextInput("Fresh")
        composeRule.onNodeWithContentDescription("Add server").performScrollTo().performClick()
        composeRule.onNodeWithText("Amsterdam").performClick()
        val save = composeRule.onNodeWithTag("profile_save")
        save.performScrollTo().performClick()
        composeRule.runOnIdle {
            assertEquals(1, submitted.size)
            val payload = submitted.single()
            assertEquals("", payload.id)
            assertEquals(listOf("s2"), payload.serverIds)
            assertEquals(emptyList<String>(), payload.ruleSetIds)
            assertEquals(RoutingConfigUi(), payload.routing)
        }
        save.performScrollTo().assertIsNotEnabled()
        composeRule.onNodeWithTag("profile_editor_back").performClick()
        save.assertExists()

        composeRule.runOnIdle {
            state = state.copy(persistAck = PersistAck(1L, "profile:new", false))
        }
        composeRule.onNodeWithTag("profile_create_error").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithTag("profile_name_input").assert(
            SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("Fresh")),
        )
        composeRule.onNodeWithText("Amsterdam").performScrollTo().assertIsDisplayed()
        save.performScrollTo().performClick()
        composeRule.runOnIdle { assertEquals(listOf(submitted.first(), submitted.first()), submitted) }

        composeRule.runOnIdle {
            state = state.copy(persistAck = PersistAck(2L, "profile:new", true))
        }
        composeRule.onNodeWithTag("profile_name_input").assertDoesNotExist()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
    }

    @Test
    fun profileFormFiltersExistingServersOffersImportAndSavesSelection() {
        var saved: ProfileDetailUi? = null
        var importClicks = 0
        val state = ClientUiState(
            activeSection = AppSection.PROFILES,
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
            ),
            serversLibrary = listOf(
                ServerLibraryItemUi(id = "s1", name = "Warsaw"),
                ServerLibraryItemUi(id = "s2", name = "Amsterdam"),
            ),
            activeProfileId = "p1",
            editingProfileDetail = ProfileDetailUi(
                id = "p1", name = "Home", revision = 1L,
                serverIds = listOf("s1"), serverNames = listOf("Warsaw"),
            ),
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = profilesCallbacks(
                        onSaveProfileDetail = { saved = it },
                        onOpenAddServer = { importClicks++ },
                    ),
                    isWide = false,
                )
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithContentDescription("Add server").performScrollTo().performClick()
        composeRule.waitForIdle()
        // Already-attached Warsaw must not be offered again; Amsterdam is free.
        assertEquals(1, composeRule.onAllNodesWithText("Warsaw").fetchSemanticsNodes().size)
        composeRule.onNodeWithText("Amsterdam").assertExists().performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Save").performScrollTo().performClick()
        composeRule.waitForIdle()
        assertEquals(listOf("s1", "s2"), saved?.serverIds)
        assertEquals(listOf("Warsaw", "Amsterdam"), saved?.serverNames)

        // Once all library servers are attached, the same menu still lets the
        // user import a brand-new server.
        composeRule.onNodeWithContentDescription("Add server").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Add server").performClick()
        composeRule.waitForIdle()
        assertEquals(1, importClicks)
    }

    @Test
    fun profileAllowsRemovingLastServerAndUsesUniqueDuplicateName() {
        var duplicatedId = ""
        var duplicatedName = ""
        val state = ClientUiState(
            activeSection = AppSection.PROFILES,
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
                    name = "Home (2)",
                    serverCount = 1,
                    serverNames = listOf("Amsterdam"),
                    balanceMode = "single",
                    hasAuth = false,
                    allowExternalListen = false,
                    serverIds = listOf("s2"),
                ),
            ),
            serversLibrary = listOf(
                ServerLibraryItemUi(id = "s1", name = "Warsaw"),
                ServerLibraryItemUi(id = "s2", name = "Amsterdam"),
            ),
            activeProfileId = "p1",
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = profilesCallbacks(
                        onDuplicateProfile = { id, name ->
                            duplicatedId = id
                            duplicatedName = name
                        },
                    ),
                    isWide = false,
                )
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithContentDescription("More").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Remove").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("No servers assigned yet.").assertExists()
        composeRule.onNodeWithText("Save").performScrollTo().assertIsNotEnabled()

        composeRule.onNodeWithText("Duplicate").performScrollTo().performClick()
        composeRule.waitForIdle()
        assertEquals("p1", duplicatedId)
        assertEquals("Home (3)", duplicatedName)
    }

    @Test
    fun importEditorClearsStaleTextWhenFileBufferArrivesAndShowsLocalizedPreview() {
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.SERVERS,
                activeServersTab = ServersTab.ADD,
            ),
        )
        var cleared = 0
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ServersScreen(
                    uiState = state,
                    callbacks = serversCallbacks(
                        onImportTextChanged = { text ->
                            if (text.isBlank()) {
                                state = state.copy(importState = ImportUiState())
                            } else {
                                state = state.copy(
                                    importState = state.importState.copy(
                                        hasBuffer = true,
                                        summary = Formatters.summarizeImportBuffer(text.toByteArray(Charsets.UTF_8)),
                                    ),
                                )
                            }
                        },
                        onClearImport = {
                            cleared++
                            state = state.copy(importState = ImportUiState())
                        },
                    ),
                )
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNode(hasSetTextAction()).performTextInput("protom://old")
        composeRule.waitForIdle()
        assertEquals(1, state.importState.summary?.count)

        // Simulate MainActivity importing a file through SAF (state buffer only).
        state = state.copy(
            importState = ImportUiState(
                hasBuffer = true,
                summary = Formatters.summarizeImportBuffer(
                    "protom://file-one\nprotom://file-two".toByteArray(Charsets.UTF_8),
                ),
                validation = ValidationResultUi(
                    valid = true,
                    serverCount = 2,
                    balanceMode = "random",
                ),
            ),
        )
        composeRule.waitForIdle()
        composeRule.onNode(hasSetTextAction()).assert(
            SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("")),
        )
        composeRule.onNodeWithText("Valid · 2 servers · Random").assertExists()

        composeRule.onNodeWithText("Clear").performClick()
        composeRule.waitForIdle()
        assertEquals(1, cleared)
    }
}
