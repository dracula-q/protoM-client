package dev.protom.client

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.text.AnnotatedString
import androidx.test.ext.junit.runners.AndroidJUnit4
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.ProfileDetailUi
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.ServerLibraryItemUi
import dev.protom.client.ui.ProfilesScreen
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
    ): ProfilesScreenCallbacks = ProfilesScreenCallbacks(
        onSelectProfile = {},
        onLoadProfileDetail = {},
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
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(onSaveProfileDetail = { saved = it }),
                    isWide = false,
                )
            }
        }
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
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(),
                    isWide = false,
                )
            }
        }
        composeRule.waitForIdle()

        composeRule.onNodeWithContentDescription("More").performScrollTo().performClick()
        composeRule.waitForIdle()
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
            ProtomTheme(theme = THEME_DARK) {
                ProfilesScreen(
                    uiState = state,
                    callbacks = callbacks(onSaveProfileDetail = { saved = it }),
                    isWide = true,
                )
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
}
