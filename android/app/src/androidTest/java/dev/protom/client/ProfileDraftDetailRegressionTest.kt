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
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertContentDescriptionEquals
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileEditorReadUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingConfigUi
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.ui.PmSize
import dev.protom.client.ui.PmSpace
import dev.protom.client.ui.ProfilesScreen
import dev.protom.client.ui.ProfilesScreenState
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.THEME_DARK
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Regression coverage for the profile editor draft lifecycle:
 *  - metadata servers are visible before async detail arrives;
 *  - manual server/name edits and an explicit empty server list survive detail loading;
 *  - selected profile identity and unedited drafts are preserved across metadata refreshes.
 */
@RunWith(AndroidJUnit4::class)
class ProfileDraftDetailRegressionTest {

    @get:Rule
    val composeRule = createComposeRule()

    private fun callbacks(
        onSaveProfileDetail: (ProfileDetailUi) -> Unit = {},
        onLoadProfileDetail: (String) -> Unit = {},
    ): ProfilesScreenCallbacks = ProfilesScreenCallbacks(
        onSelectProfile = {},
        onLoadProfileDetail = onLoadProfileDetail,
        onSaveProfileDetail = onSaveProfileDetail,
        onRenameProfile = { _, _ -> },
        onDuplicateProfile = { _, _ -> },
        onDeleteProfile = {},
        onOpenRulesForProfile = {},
        onOpenAddServer = {},
        onReconnectNow = {},
    )

    private fun meta(
        id: String,
        name: String,
        serverId: String,
        serverName: String,
    ): ProfileMetaUi = ProfileMetaUi(
        id = id,
        name = name,
        serverCount = 1,
        serverNames = listOf(serverName),
        balanceMode = "single",
        hasAuth = false,
        allowExternalListen = false,
        serverIds = listOf(serverId),
    )

    @Test
    fun profileDraftKeepsMetadataServersAndManualEditsWhenDetailArrives() {
        var saved: ProfileDetailUi? = null
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.PROFILES,
                profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
                serversLibrary = listOf(
                    ServerLibraryItemUi(id = "s1", name = "Warsaw"),
                    ServerLibraryItemUi(id = "s2", name = "Amsterdam"),
                ),
                activeProfileId = "p1",
            )
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(onSaveProfileDetail = { saved = it }),
                    isWide = false,
                )
            }
            }
        }
        composeRule.waitForIdle()

        // Phone list opens the editor on click.
        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()

        // Without editingProfileDetail the metadata fallback shows assigned servers.
        composeRule.onNodeWithText("Warsaw").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithContentDescription("Add server").performScrollTo().performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Amsterdam").assertExists().performClick()
        composeRule.waitForIdle()

        // Async detail for the same profile arrives without the just-added server.
        state = state.copy(
            editingProfileDetail = ProfileDetailUi(
                id = "p1",
                name = "Home",
                revision = 1L,
                serverIds = listOf("s1"),
                serverNames = listOf("Warsaw"),
            )
        )
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Warsaw").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithText("Amsterdam").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithText("Save").performScrollTo().performClick()
        composeRule.waitForIdle()
        assertEquals(listOf("s1", "s2"), saved?.serverIds)
        assertEquals(listOf("Warsaw", "Amsterdam"), saved?.serverNames)
    }

    @Test
    fun existingProfileCannotSaveWithoutItsRevisionAndCanRetryWithoutLosingEdits() {
        val loads = mutableListOf<String>()
        val saved = mutableListOf<ProfileDetailUi>()
        val routing = RoutingConfigUi(
            rules = listOf(RouteRuleUi(id = "keep", domainSuffixes = listOf("example.test"), action = "direct")),
            defaultAction = "direct",
        )
        val canonical = ProfileDetailUi(
            id = "p1", name = "Home", revision = 8L,
            serverIds = listOf("s1"), serverNames = listOf("Warsaw"), routing = routing,
        )
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.PROFILES,
                profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
                activeProfileId = "p1",
                editingProfileDetail = canonical.copy(id = "other", revision = 25L),
                profileEditorRead = ProfileEditorReadUi("p1", loading = true),
            ),
        )
        composeRule.setContent {
            TestLocale("en") {
                ProtomTheme(theme = THEME_DARK) {
                    ProfilesScreen(
                        uiState = state,
                        callbacks = callbacks(
                            onSaveProfileDetail = { saved.add(it) },
                            onLoadProfileDetail = { loads.add(it) },
                        ),
                        isWide = false,
                    )
                }
            }
        }
        composeRule.onNodeWithText("Home").performClick()
        composeRule.onNodeWithTag("profile_name_input").performTextReplacement("Home Draft")
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsNotEnabled()

        composeRule.runOnIdle {
            state = state.copy(profileEditorRead = ProfileEditorReadUi("p1", loading = false))
        }
        val beforeRetry = composeRule.runOnIdle { loads.size }
        composeRule.onNodeWithTag("profile_detail_retry").performScrollTo().performClick()
        composeRule.runOnIdle { assertEquals(listOf("p1"), loads.drop(beforeRetry)) }

        // Even a same-ID response without a revision isn't canonical.
        composeRule.runOnIdle {
            state = state.copy(profileEditorRead = ProfileEditorReadUi("p1", false, canonical.copy(revision = 0L)))
        }
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsNotEnabled()
        composeRule.runOnIdle {
            assertTrue(saved.isEmpty())
            state = state.copy(profileEditorRead = ProfileEditorReadUi("p1", false, canonical))
        }

        composeRule.onNodeWithTag("profile_save").performScrollTo().performClick()
        composeRule.runOnIdle {
            val submitted = saved.single()
            assertEquals("p1", submitted.id)
            assertEquals(8L, submitted.revision)
            assertEquals("Home Draft", submitted.name)
            assertEquals(routing, submitted.routing)
        }
    }

    @Test
    fun profileExplicitEmptyServerDraftSurvivesDetailArrival() {
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.PROFILES,
                profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
                serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw")),
                activeProfileId = "p1",
            )
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(),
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
        composeRule.waitUntil(timeoutMillis = 5_000) {
            composeRule.onAllNodesWithText("Remove").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithText("Remove").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("No servers assigned yet.").assertExists()
        composeRule.onNodeWithText("Save").performScrollTo().assertIsNotEnabled()

        state = state.copy(
            editingProfileDetail = ProfileDetailUi(
                id = "p1",
                name = "Home",
                revision = 1L,
                serverIds = listOf("s1"),
                serverNames = listOf("Warsaw"),
            )
        )
        composeRule.waitForIdle()

        composeRule.onNodeWithText("No servers assigned yet.").assertExists()
        assertTrue(composeRule.onAllNodesWithText("Warsaw").fetchSemanticsNodes().isEmpty())
        composeRule.onNodeWithText("Save").performScrollTo().assertIsNotEnabled()
    }

    @Test
    fun profileKeepsSelectedIdentityAndFieldLevelDraftAcrossUpdates() {
        var saved: ProfileDetailUi? = null
        val p1 = meta("p1", "Home", "s1", "Warsaw")
        val p2 = meta("p2", "Office", "s2", "Amsterdam")
        var state by mutableStateOf(
            ClientUiState(
                activeSection = AppSection.PROFILES,
                profiles = listOf(p1, p2),
                serversLibrary = listOf(
                    ServerLibraryItemUi(id = "s1", name = "Warsaw"),
                    ServerLibraryItemUi(id = "s2", name = "Amsterdam"),
                    ServerLibraryItemUi(id = "s3", name = "Berlin"),
                ),
                activeProfileId = "p1",
            )
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(onSaveProfileDetail = { saved = it }),
                    isWide = true,
                )
            }
            }
        }
        composeRule.waitForIdle()

        // Explicitly select the second profile in the wide list pane.
        composeRule.onNodeWithText("Office").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Amsterdam").assertExists()

        composeRule.onNode(hasSetTextAction()).performTextReplacement("Office Draft")
        composeRule.waitForIdle()

        // A metadata refresh adds another profile; selection and manual rename must stay.
        val p3 = meta("p3", "Backup", "s3", "Berlin")
        state = state.copy(profiles = listOf(p1, p2, p3))
        composeRule.waitForIdle()
        composeRule.onNode(hasSetTextAction()).assert(
            SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("Office Draft")),
        )

        // Detail arrives for the still-selected profile: manual name survives while
        // the untouched server list is refreshed from the detail.
        state = state.copy(
            editingProfileDetail = ProfileDetailUi(
                id = "p2",
                name = "Office",
                revision = 2L,
                serverIds = listOf("s2", "s3"),
                serverNames = listOf("Amsterdam", "Berlin"),
            )
        )
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Berlin").assertExists()
        composeRule.onNodeWithText("Save").performScrollTo().performClick()
        composeRule.waitForIdle()
        assertEquals("p2", saved?.id)
        assertEquals("Office Draft", saved?.name)
        assertEquals(listOf("s2", "s3"), saved?.serverIds)
        assertEquals(listOf("Amsterdam", "Berlin"), saved?.serverNames)
    }

    @Test
    fun phoneProfileListOpensEditorBackReturnsToListAndPreservesDraft() {
        var saved: ProfileDetailUi? = null
        val state = ClientUiState(
            activeSection = AppSection.PROFILES,
            profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
            serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw")),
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
                    callbacks = callbacks(onSaveProfileDetail = { saved = it }),
                    isWide = false,
                )
            }
            }
        }
        composeRule.waitForIdle()

        // Only needed information in the list: name, server count and Active badge.
        composeRule.onNodeWithText("Home").assertIsDisplayed()
        composeRule.onNodeWithText("Active").assertIsDisplayed()
        composeRule.onNodeWithTag("profile_name_input").assertDoesNotExist()

        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_name_input").assertIsDisplayed()
        composeRule.onNode(hasSetTextAction()).performTextReplacement("Home Draft")
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_unsaved_marker").performScrollTo().assertIsDisplayed()

        // Back returns to the list and keeps the unsaved draft.
        composeRule.onNodeWithTag("profile_editor_back").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_name_input").assertDoesNotExist()
        composeRule.onNodeWithText("Home").assertIsDisplayed()

        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()
        composeRule.onNode(hasSetTextAction()).assert(
            SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("Home Draft")),
        )
        composeRule.onNodeWithTag("profile_save").performScrollTo().performClick()
        composeRule.waitForIdle()
        assertEquals("Home Draft", saved?.name)
        assertEquals(listOf("s1"), saved?.serverIds)
    }

    @Test
    fun profileDraftSurvivesScreenDisposal() {
        val draftState = ProfilesScreenState()
        var visible by mutableStateOf(true)
        val state = ClientUiState(
            activeSection = AppSection.PROFILES,
            profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
            serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw")),
            activeProfileId = "p1",
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                if (visible) {
                    ProfilesScreen(
                        uiState = state,
                        callbacks = callbacks(),
                        isWide = false,
                        state = draftState,
                    )
                } else {
                    androidx.compose.material3.Text("elsewhere")
                }
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()
        composeRule.onNode(hasSetTextAction()).performTextReplacement("Home Persisted")
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_unsaved_marker").performScrollTo().assertIsDisplayed()

        visible = false
        composeRule.waitForIdle()
        composeRule.onNodeWithText("elsewhere").assertIsDisplayed()

        visible = true
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_name_input").assertIsDisplayed()
        composeRule.onNode(hasSetTextAction()).assert(
            SemanticsMatcher.expectValue(
                SemanticsProperties.EditableText,
                AnnotatedString("Home Persisted"),
            ),
        )
        composeRule.onNodeWithTag("profile_unsaved_marker").performScrollTo().assertIsDisplayed()
    }

    @Test
    fun phoneCreateProfileOpensEditorAndBackReturnsToList() {
        val state = ClientUiState(
            activeSection = AppSection.PROFILES,
            profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
            serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw")),
            activeProfileId = "p1",
        )
        composeRule.setContent {
            TestLocale("en") {
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(),
                    isWide = false,
                )
            }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("profile_add").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithText("New profile name").assertIsDisplayed()
        composeRule.onNodeWithTag("profile_editor_back").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_name_input").assertDoesNotExist()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
    }

    private fun assertPhoneEditorHeaderGeometry(title: SemanticsNodeInteraction) {
        val header = composeRule.onNodeWithTag("profile_editor_header").getUnclippedBoundsInRoot()
        val titleBounds = title.getUnclippedBoundsInRoot()
        val back = composeRule.onNodeWithTag("profile_editor_back").getUnclippedBoundsInRoot()
        val field = composeRule.onNodeWithTag("profile_name_input").getUnclippedBoundsInRoot()
        val container = composeRule.onNodeWithTag("profile_phone_container").getUnclippedBoundsInRoot()
        val tolerance = 0.5.dp
        val minVerticalPadding = PmSpace.s2
        val headerHeight = header.bottom - header.top
        assertTrue(
            "Header must keep at least TopBarHeight: header=$header",
            headerHeight >= PmSize.TopBarHeight - tolerance,
        )
        assertTrue(
            "Title is not padded from the header top: title=$titleBounds header=$header",
            titleBounds.top >= header.top + minVerticalPadding - tolerance,
        )
        assertTrue(
            "Title is not padded from the header bottom: title=$titleBounds header=$header",
            titleBounds.bottom <= header.bottom - minVerticalPadding + tolerance,
        )
        assertTrue(
            "Title height exceeds padded header: title=$titleBounds header=$header",
            titleBounds.bottom - titleBounds.top <=
                headerHeight - minVerticalPadding - minVerticalPadding + tolerance,
        )
        assertTrue(
            "Title overlaps the back button: title=$titleBounds back=$back",
            titleBounds.left >= back.right - tolerance,
        )
        assertTrue(
            "Title is clipped horizontally by the screen: title=$titleBounds container=$container",
            titleBounds.left >= container.left - tolerance &&
                titleBounds.right <= container.right + tolerance,
        )
        assertTrue(
            "Title is clipped vertically by the screen: title=$titleBounds container=$container",
            titleBounds.top >= container.top - tolerance &&
                titleBounds.bottom <= container.bottom + tolerance,
        )
        assertTrue(
            "Title overlaps the profile name field: title=$titleBounds field=$field",
            titleBounds.bottom <= field.top + tolerance,
        )
    }

    @Test
    fun phoneEditorHeaderExpandsForRussianWrapAndLargeFontWithoutClippingOrOverlap() {
        val baseContext = InstrumentationRegistry.getInstrumentation().targetContext
        val russianContext = LocaleHelper.wrapContext(baseContext, "ru")
        var fontScale by mutableStateOf(1f)
        val state = ClientUiState(
            activeSection = AppSection.PROFILES,
            profiles = listOf(meta("p1", "Home", "s1", "Warsaw")),
            serversLibrary = listOf(ServerLibraryItemUi(id = "s1", name = "Warsaw")),
            activeProfileId = "p1",
        )
        composeRule.setContent {
            val baseDensity = LocalDensity.current
            CompositionLocalProvider(
                LocalContext provides russianContext,
                LocalConfiguration provides russianContext.resources.configuration,
                LocalDensity provides Density(baseDensity.density, fontScale = fontScale),
            ) {
                ProtomTheme(theme = THEME_DARK) {
                    Box(
                        modifier = Modifier
                            .size(width = 360.dp, height = 640.dp)
                            .testTag("profile_phone_container"),
                    ) {
                        ProfilesScreen(
                            uiState = state,
                            callbacks = callbacks(),
                            isWide = false,
                        )
                    }
                }
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithText("Home").performClick()
        composeRule.waitForIdle()

        val editTitle = composeRule.onNodeWithText("Редактировать профиль")
        editTitle.assertIsDisplayed()
        editTitle.assert(SemanticsMatcher.keyIsDefined(SemanticsProperties.Heading))
        composeRule.onNodeWithTag("profile_editor_back")
            .assertIsDisplayed()
            .assertHasClickAction()
            .assertContentDescriptionEquals(russianContext.getString(R.string.action_back))
        composeRule.onNodeWithTag("profile_name_input").assertIsDisplayed()
        assertPhoneEditorHeaderGeometry(editTitle)

        fontScale = 2f
        composeRule.waitForIdle()
        editTitle.assertIsDisplayed()
        val largeHeader = composeRule.onNodeWithTag("profile_editor_header").getUnclippedBoundsInRoot()
        assertTrue(
            "Wrapped large-font title must make the header taller than $PmSize.TopBarHeight: $largeHeader",
            largeHeader.bottom - largeHeader.top > PmSize.TopBarHeight,
        )
        assertPhoneEditorHeaderGeometry(editTitle)
        composeRule.onNodeWithTag("profile_name_input").assertIsDisplayed()

        // The scrollable editor keeps its content reachable while the header stays fixed and intact.
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsDisplayed().assertIsNotEnabled()
        composeRule.onNodeWithText("Сохранено").assertIsDisplayed()
        composeRule.onNodeWithTag("profile_editor_back").assertIsDisplayed()
        composeRule.onNodeWithTag("profile_editor_back").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_name_input").assertDoesNotExist()
        composeRule.onNodeWithText("Home").assertIsDisplayed()

        // Creation uses the same natural-height header and remains usable at the largest font scale.
        composeRule.onNodeWithTag("profile_add").performClick()
        composeRule.waitForIdle()
        val createTitle = composeRule.onNodeWithText("Новый профиль")
        createTitle.assertIsDisplayed()
        createTitle.assert(SemanticsMatcher.keyIsDefined(SemanticsProperties.Heading))
        composeRule.onNodeWithTag("profile_name_input").assertIsDisplayed()
        assertPhoneEditorHeaderGeometry(createTitle)
        composeRule.onNodeWithTag("profile_save").performScrollTo().assertIsDisplayed()
        composeRule.onNodeWithTag("profile_editor_back").assertIsDisplayed()
        composeRule.onNodeWithTag("profile_editor_back").performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("profile_name_input").assertDoesNotExist()
        composeRule.onNodeWithText("Home").assertIsDisplayed()
    }

}
