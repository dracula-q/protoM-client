package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.DiagnosticsActions
import dev.protom.client.state.ProfileMetaUi
import dev.protom.client.state.SettingsActions
import dev.protom.client.state.SettingsUi
import dev.protom.client.ui.OverviewCallbacks
import dev.protom.client.ui.ProfilesScreenCallbacks
import dev.protom.client.ui.ProtomAppShell
import dev.protom.client.ui.ProtomTheme
import dev.protom.client.ui.RoutesScreenCallbacks
import dev.protom.client.ui.ServersScreenCallbacks
import org.junit.Assert.assertEquals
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

    private fun settingsActions() = SettingsActions(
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
}
