package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.toPixelMap
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performImeAction
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.filters.SdkSuppress
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.MorePage
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.PersistAck
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SettingsUi
import dev.protom.client.state.SubscriptionUi
import dev.protom.client.ui.MoreScreen
import dev.protom.client.ui.OverviewCallbacks
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomAppShell
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.ServersScreenCallbacks
import dev.protom.client.ui.THEME_DARK
import dev.protom.client.ui.THEME_LIGHT
import dev.protom.client.ui.protomColorsFor
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Integration checks for Overview split-layout reporting used by the battery
 * telemetry policy. Compact phones must report false; expanded split must
 * report true so hidden panels stay fresh only when they are actually visible.
 */
@RunWith(AndroidJUnit4::class)
class IntegrateAndroidRegressionTest {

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
        serverIds = listOf("s-p1"),
    )

    private fun overviewCallbacks() = OverviewCallbacks(
        onConnectClick = {},
        onSelectProfile = {},
        onConfirmProfileSwitch = {},
        onCancelProfileSwitch = {},
        onEditProfile = {},
        onOpenDiagnostics = {},
        onOpenUpdates = {},
        onRetryStorage = {},
        onDisengageKillSwitch = {},
        onSelectMonitorTab = {},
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

    private fun profilesCallbacks() = ProfilesScreenCallbacks(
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

    private fun serversCallbacks() = ServersScreenCallbacks(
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

    private fun routesCallbacks() = RoutesScreenCallbacks(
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

    private fun settingsActions(
        onAddSubscription: (String, String, Boolean, Int) -> Unit = { _, _, _, _ -> },
    ) = SettingsActions(
        onSelectTab = {},
        onSetLanguage = {},
        onSetStartOnBoot = {},
        onSetAutoConnect = {},
        onSetKillSwitch = {},
        onDisengageKillSwitch = {},
        onOpenSystemVpnSettings = {},
        onSaveSplitTunnel = {},
        onRefreshInstalledApps = {},
        onAddSubscription = onAddSubscription,
        onUpdateSubscription = {},
        onUpdateAllSubscriptions = {},
        onToggleSubscriptionAutoUpdate = { _, _ -> },
        onRemoveSubscription = { _, _ -> },
        onSetAutoUpdateCheck = {},
        onCheckForUpdate = {},
        onDownloadUpdate = {},
        onInstallDownloadedApk = {},
        onSkipUpdateVersion = {},
    )

    private fun diagnosticsActions() = DiagnosticsActions(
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

    private fun setShell(
        width: Int,
        height: Int,
        wideSplitPanels: Boolean,
        onSplit: (Boolean) -> Unit,
    ) {
        val state = ClientUiState(
            profiles = listOf(profile()),
            activeProfileId = "p1",
            activeSection = AppSection.OVERVIEW,
            settings = SettingsUi(
                selectedProfileId = "p1",
                theme = "dark",
                wideSplitPanels = wideSplitPanels,
            ),
        )
        composeRule.setContent {
            ProtomTheme(theme = state.settings.theme) {
                Box(
                    modifier = if (width >= 840) {
                        Modifier.testViewport(width.dp, height.dp)
                    } else {
                        Modifier.size(width = width.dp, height = height.dp)
                    },
                ) {
                    ProtomAppShell(
                        uiState = state,
                        overviewCallbacks = overviewCallbacks(),
                        profilesCallbacks = profilesCallbacks(),
                        serversCallbacks = serversCallbacks(),
                        routesCallbacks = routesCallbacks(),
                        settingsActions = settingsActions(),
                        diagnosticsActions = diagnosticsActions(),
                        onSelectSection = {},
                        onSelectMorePage = {},
                        onHandleBack = { false },
                        onOverviewSplitLayout = onSplit,
                    )
                }
            }
        }
        composeRule.waitForIdle()
    }

    @Test
    fun compactPhoneReportsOverviewSplitDisabled() {
        var reported: Boolean? = null
        setShell(width = 391, height = 851, wideSplitPanels = true) { reported = it }
        assertEquals(false, reported)
    }

    @Test
    fun expandedSplitReportsOverviewSplitEnabled() {
        var reported: Boolean? = null
        setShell(width = 920, height = 700, wideSplitPanels = true) { reported = it }
        assertEquals(true, reported)
    }

    @Test
    fun expandedWithoutWideSplitReportsOverviewSplitDisabled() {
        var reported: Boolean? = null
        setShell(width = 920, height = 700, wideSplitPanels = false) { reported = it }
        assertEquals(false, reported)
    }

    @Test
    fun subscriptionDoneLocksTheFormUntilItsOwnCompletionAndPermitsRetry() {
        var submissions = 0
        var state by mutableStateOf(
            ClientUiState(activeSection = AppSection.MORE, activeMorePage = MorePage.SUBSCRIPTIONS),
        )
        composeRule.setContent {
            TestLocale("en") {
                ProtomTheme(theme = THEME_LIGHT) {
                    MoreScreen(
                        state,
                        settingsActions(onAddSubscription = { _, _, _, _ -> submissions++ }),
                        diagnosticsActions(), onSelectPage = {}, isWide = false,
                    )
                }
            }
        }
        composeRule.onNodeWithTag("subscriptions_add_toggle").performClick()
        composeRule.onNodeWithTag("subscription_add_url").performTextInput("https://example.test/feed")
        val name = composeRule.onNodeWithTag("subscription_add_name")
        name.performTextInput("Example")
        name.performImeAction()

        // Fake controller has not published the pending flag; the UI's immediate
        // guard still excludes another tap/IME edit in the same submission.
        composeRule.onNodeWithTag("subscription_add_submit").performScrollTo().assertIsNotEnabled()
        name.assertIsNotEnabled()
        composeRule.runOnIdle {
            assertEquals(1, submissions)
            state = state.copy(persistAck = PersistAck(1L, "another:write", true))
        }
        composeRule.onNodeWithTag("subscription_add_submit").assertIsNotEnabled()
        composeRule.runOnIdle {
            // An unrelated list change must not masquerade as our failed registration.
            state = state.copy(
                persistAck = PersistAck(2L, "subscription:add", false),
                subscriptionsState = state.subscriptionsState.copy(
                    items = listOf(SubscriptionUi("other", "Other", "https://example.test/[REDACTED]")),
                ),
            )
        }
        composeRule.onNodeWithTag("subscription_add_submit").assertIsEnabled().performClick()
        composeRule.runOnIdle {
            assertEquals(2, submissions)
            // The controller can acknowledge persistence despite a failed first sync;
            // the list size stays unchanged, so the receipt alone closes the form.
            state = state.copy(persistAck = PersistAck(3L, "subscription:add", true))
        }
        composeRule.onNodeWithTag("subscriptions_add_toggle").assertTextEquals("Add subscription")
    }

    @Test
    @SdkSuppress(minSdkVersion = 26)
    fun addSubscriptionIsFilledAndReadableInLightTheme() = checkAddSubscriptionButton(THEME_LIGHT)

    @Test
    @SdkSuppress(minSdkVersion = 26)
    fun addSubscriptionIsFilledAndReadableInDarkTheme() = checkAddSubscriptionButton(THEME_DARK)

    private fun checkAddSubscriptionButton(theme: String) {
        val state = ClientUiState(
            activeSection = AppSection.MORE,
            activeMorePage = MorePage.SUBSCRIPTIONS,
            settings = SettingsUi(theme = theme),
        )
        composeRule.setContent {
            TestLocale("en") {
                ProtomTheme(theme = theme) {
                    MoreScreen(state, settingsActions(), diagnosticsActions(), onSelectPage = {}, isWide = false)
                }
            }
        }
        val toggle = composeRule.onNodeWithTag("subscriptions_add_toggle")
        toggle.assertIsDisplayed().assertHasClickAction().assertTextEquals("Add subscription")
        // Sample actual button chrome above the label, not a configured-but-unpainted color.
        val pixels = toggle.captureToImage().toPixelMap()
        val fill = pixels[pixels.width / 2, pixels.height / 5].luminance()
        val palette = protomColorsFor(theme)
        fun contrast(a: Float, b: Float): Float = (maxOf(a, b) + 0.05f) / (minOf(a, b) + 0.05f)
        assertTrue("button has a visible silhouette", contrast(fill, palette.bgBase.luminance()) >= 3f)
        assertTrue("button label is legible", contrast(fill, palette.textOnAccent.luminance()) >= 4.5f)
        toggle.performClick()
        toggle.assertTextEquals("Cancel").performClick()
        toggle.assertTextEquals("Add subscription")
    }
}
