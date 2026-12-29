package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class AndroidBatteryTelemetryRegressionTest {

    private class CountingGateway : ControllerGateway {
        var snapshotCalls = 0
        var trafficCalls = 0
        var trafficWindowCalls = 0
        var lastWindowSeconds = 0
        var connectionsCalls = 0
        var logsCalls = 0
        var traffic = listOf(
            TrafficSampleUi(timestampMs = 1_000L, txBps = 100.0, rxBps = 200.0),
            TrafficSampleUi(timestampMs = 2_000L, txBps = 300.0, rxBps = 400.0),
        )

        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi {
            snapshotCalls++
            return SnapshotUi(sessionId = 1L, state = SessionState.RUNNING)
        }
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "edge-1", true, 30L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "edge-1", true, 30L, 12.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"
        override fun getTrafficHistory(): List<TrafficSampleUi> {
            trafficCalls++
            return traffic
        }
        override fun getTrafficHistoryWindow(windowSeconds: Int): List<TrafficSampleUi> {
            trafficWindowCalls++
            lastWindowSeconds = windowSeconds
            return traffic
        }
        override fun getConnections(): ConnectionsSnapshotUi {
            connectionsCalls++
            return ConnectionsSnapshotUi(activeCount = 1)
        }
        override fun getLogs(level: String, query: String): List<LogEntryUi> {
            logsCalls++
            return emptyList()
        }
    }

    @Test
    fun overviewHomeTickLoadsWindowedTrafficAndConnections() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.refreshSnapshot()
        runCurrent()

        assertEquals(1, gw.snapshotCalls)
        assertEquals(0, gw.trafficCalls)
        assertEquals(1, gw.trafficWindowCalls)
        assertEquals(ChartPeriod.ONE_MIN.seconds, gw.lastWindowSeconds)
        assertEquals(1, gw.connectionsCalls)
        assertEquals(0, gw.logsCalls)
        assertEquals(2, ctrl.state.value.trafficHistory.size)
        assertEquals(1, ctrl.state.value.connections.activeCount)
    }

    @Test
    fun hiddenSectionsSkipTrafficConnectionsAndLogs() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.selectSection(AppSection.RULES)
        runCurrent()
        gw.snapshotCalls = 0
        gw.trafficCalls = 0
        gw.trafficWindowCalls = 0
        gw.connectionsCalls = 0
        gw.logsCalls = 0

        ctrl.refreshSnapshot()
        runCurrent()

        assertEquals(1, gw.snapshotCalls)
        assertEquals(0, gw.trafficCalls)
        assertEquals(0, gw.trafficWindowCalls)
        assertEquals(0, gw.connectionsCalls)
        assertEquals(0, gw.logsCalls)
    }

    @Test
    fun logsTabLoadsLogsAndSkipsConnections() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.selectOverviewTab(OverviewMonitorTab.LOGS)
        runCurrent()
        gw.connectionsCalls = 0
        gw.logsCalls = 0
        gw.trafficWindowCalls = 0

        ctrl.refreshSnapshot()
        runCurrent()

        assertEquals(0, gw.connectionsCalls)
        assertTrue(gw.logsCalls >= 1)
        assertEquals(1, gw.trafficWindowCalls)
    }

    @Test
    fun returningToOverviewRefreshesTelemetryImmediately() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.selectSection(AppSection.MORE)
        runCurrent()
        gw.trafficWindowCalls = 0
        gw.connectionsCalls = 0

        ctrl.selectSection(AppSection.OVERVIEW)
        advanceUntilIdle()

        assertTrue(gw.trafficWindowCalls >= 1)
        assertTrue(gw.connectionsCalls >= 1)
        assertEquals(2, ctrl.state.value.trafficHistory.size)
    }

    @Test
    fun chartPeriodChangeRequestsMatchingWindow() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.setChartPeriod(ChartPeriod.FIFTEEN_MIN)
        advanceUntilIdle()

        assertEquals(ChartPeriod.FIFTEEN_MIN.seconds, gw.lastWindowSeconds)
        assertTrue(gw.trafficWindowCalls >= 1)
    }

    @Test
    fun overlappingSnapshotTicksAreCoalesced() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.refreshSnapshot()
        ctrl.refreshSnapshot()
        ctrl.refreshSnapshot()
        advanceUntilIdle()

        assertTrue(gw.snapshotCalls in 1..2)
        assertEquals(SessionState.RUNNING, ctrl.state.value.snapshot.state)
    }

    @Test
    fun policyKeepsKillSwitchAndPausedChartsUntouched() {
        val paused = ClientUiState(chartsPaused = true, connectionsPaused = true, logsPaused = true)
        assertFalse(TelemetryRefreshPolicy.shouldLoadTraffic(paused))
        assertFalse(TelemetryRefreshPolicy.shouldLoadConnections(paused))
        assertFalse(TelemetryRefreshPolicy.shouldLoadLogs(paused))
        assertEquals(60, TelemetryRefreshPolicy.trafficWindowSeconds(ClientUiState()))
        assertEquals(3600, TelemetryRefreshPolicy.trafficWindowSeconds(ClientUiState(chartPeriod = ChartPeriod.ONE_HOUR)))
        assertTrue(ClientUiState().overviewSplitLayout)
    }

    @Test
    fun compactOverviewChartsSkipHiddenConnectionsAndLogs() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.setOverviewSplitLayout(false)
        advanceUntilIdle()
        gw.snapshotCalls = 0
        gw.trafficWindowCalls = 0
        gw.connectionsCalls = 0
        gw.logsCalls = 0

        ctrl.refreshSnapshot()
        runCurrent()

        assertEquals(1, gw.snapshotCalls)
        assertEquals(1, gw.trafficWindowCalls)
        assertEquals(0, gw.connectionsCalls)
        assertEquals(0, gw.logsCalls)
    }

    @Test
    fun compactOverviewConnectionsSkipTrafficUntilChartsReturn() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.setOverviewSplitLayout(false)
        ctrl.selectOverviewTab(OverviewMonitorTab.CONNECTIONS)
        advanceUntilIdle()
        gw.trafficWindowCalls = 0
        gw.connectionsCalls = 0
        gw.logsCalls = 0

        ctrl.refreshSnapshot()
        runCurrent()

        assertEquals(0, gw.trafficWindowCalls)
        assertEquals(1, gw.connectionsCalls)
        assertEquals(0, gw.logsCalls)

        gw.trafficWindowCalls = 0
        ctrl.selectOverviewTab(OverviewMonitorTab.CHARTS)
        advanceUntilIdle()
        assertTrue(gw.trafficWindowCalls >= 1)
        assertEquals(2, ctrl.state.value.trafficHistory.size)
    }

    @Test
    fun compactOverviewLogsSkipTrafficAndConnections() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = CountingGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.setOverviewSplitLayout(false)
        ctrl.selectOverviewTab(OverviewMonitorTab.LOGS)
        advanceUntilIdle()
        gw.trafficWindowCalls = 0
        gw.connectionsCalls = 0
        gw.logsCalls = 0

        ctrl.refreshSnapshot()
        runCurrent()

        assertEquals(0, gw.trafficWindowCalls)
        assertEquals(0, gw.connectionsCalls)
        assertTrue(gw.logsCalls >= 1)
    }

    @Test
    fun splitOverviewKeepsTrafficFreshOnLogsTab() {
        val splitLogs = ClientUiState(
            overviewSplitLayout = true,
            activeOverviewTab = OverviewMonitorTab.LOGS,
        )
        assertTrue(TelemetryRefreshPolicy.shouldLoadTraffic(splitLogs))
        assertFalse(TelemetryRefreshPolicy.shouldLoadConnections(splitLogs))
        assertTrue(TelemetryRefreshPolicy.shouldLoadLogs(splitLogs))
    }
}
