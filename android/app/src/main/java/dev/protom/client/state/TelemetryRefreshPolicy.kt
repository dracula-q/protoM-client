package dev.protom.client.state

/**
 * Decides which live telemetry payloads the 1 Hz foreground snapshot tick
 * actually needs. Hidden monitor panels must not pull JNI JSON every second.
 *
 * Freshness on return is preserved by [ClientStateController.selectSection],
 * [ClientStateController.selectOverviewTab], [ClientStateController.setChartPeriod],
 * [ClientStateController.setOverviewSplitLayout] and fullscreen tab changes,
 * which request an immediate snapshot refresh.
 */
object TelemetryRefreshPolicy {
    const val FULL_HISTORY_SECONDS = 3600

    fun shouldLoadTraffic(state: ClientUiState): Boolean {
        if (state.chartsPaused) return false
        if (state.fullscreenMonitorTab == OverviewMonitorTab.CHARTS) return true
        if (state.activeSection != AppSection.OVERVIEW) return false
        // Split layout keeps charts visible on every Overview tab.
        if (state.overviewSplitLayout) return true
        return state.activeOverviewTab == OverviewMonitorTab.CHARTS
    }

    fun shouldLoadConnections(state: ClientUiState): Boolean {
        if (state.connectionsPaused) return false
        if (state.fullscreenMonitorTab == OverviewMonitorTab.CONNECTIONS) return true
        if (state.activeSection != AppSection.OVERVIEW) return false
        // Logs tab hides the connections panel on both phone tabs and tablet split.
        if (state.activeOverviewTab == OverviewMonitorTab.LOGS) return false
        // Compact phone Charts tab hides the connections list.
        if (!state.overviewSplitLayout && state.activeOverviewTab == OverviewMonitorTab.CHARTS) {
            return false
        }
        return true
    }

    fun shouldLoadLogs(state: ClientUiState): Boolean {
        if (state.logsPaused) return false
        return (state.activeSection == AppSection.OVERVIEW && state.activeOverviewTab == OverviewMonitorTab.LOGS) ||
            (state.activeSheet == ActiveSheet.DIAGNOSTICS && state.activeDiagnosticsTab == DiagnosticsTab.LOGS) ||
            (state.activeSection == AppSection.MORE &&
                state.activeMorePage == MorePage.DIAGNOSTICS &&
                state.activeDiagnosticsTab == DiagnosticsTab.LOGS) ||
            state.fullscreenMonitorTab == OverviewMonitorTab.LOGS
    }

    fun trafficWindowSeconds(state: ClientUiState): Int =
        state.chartPeriod.seconds.coerceIn(1, FULL_HISTORY_SECONDS)
}
