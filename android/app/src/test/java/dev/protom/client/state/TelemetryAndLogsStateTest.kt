package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class TelemetryAndLogsStateTest {

    private class TelemetryFakeGateway : ControllerGateway {
        var traffic = listOf(
            TrafficSampleUi(timestampMs = 1_000L, txBps = 512.0, rxBps = 2_048.0),
            TrafficSampleUi(timestampMs = 2_000L, txBps = 1_024.0, rxBps = 8_192.0),
        )
        val logEntries = mutableListOf(
            LogEntryUi(seq = 1, time = "2026-12-17T12:00:00Z", level = "info", component = "vpn", message = "tunnel started"),
            LogEntryUi(seq = 2, time = "2026-12-17T12:00:01Z", level = "warn", component = "killswitch", message = "Kill Switch engaged"),
            LogEntryUi(seq = 3, time = "2026-12-17T12:00:02Z", level = "error", component = "diag", message = "handshake timeout"),
        )
        var bundleToReturn = """{"schema_version":1,"meta":{"app":"protom-android"},"logs":[]}"""
        var lastLevelQuery = "" to ""
        var clearCalls = 0
        var lastBundleDiagText = ""

        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi(sessionId = 1L, state = SessionState.RUNNING)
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

        override fun getTrafficHistory(): List<TrafficSampleUi> = traffic
        override fun getLogs(level: String, query: String): List<LogEntryUi> {
            lastLevelQuery = level to query
            return logEntries.filter { e ->
                (level.isEmpty() || e.level.equals(level, ignoreCase = true)) &&
                    (query.isEmpty() || e.component.contains(query, ignoreCase = true) || e.message.contains(query, ignoreCase = true))
            }
        }
        override fun clearLogs() {
            clearCalls++
            logEntries.clear()
        }
        override fun exportDiagnosticBundle(diagText: String): String {
            lastBundleDiagText = diagText
            return bundleToReturn
        }
    }

    @Test
    fun parsersDecodeTrafficHistoryAndRedactLogs() {
        val samples = MobileJsonParser.parseTrafficHistory(
            """[{"timestamp_ms":1000,"tx_bps":256.5,"rx_bps":4096.0},{"timestamp_ms":2000,"tx_bps":-10,"rx_bps":0}]"""
        )
        assertEquals(2, samples.size)
        assertEquals(1000L, samples[0].timestampMs)
        assertEquals(256.5, samples[0].txBps, 0.001)
        assertEquals(4096.0, samples[0].rxBps, 0.001)
        assertEquals(0.0, samples[1].txBps, 0.001)

        val secretKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        val logs = MobileJsonParser.parseLogs(
            """[{"seq":7,"time":"2026-12-17T12:00:00Z","level":"error","component":"engine","message":"failed protom://0123456789abcdef:$secretKey@1.2.3.4:443"}]"""
        )
        assertEquals(1, logs.size)
        assertEquals(7L, logs[0].seq)
        assertEquals("error", logs[0].level)
        assertFalse(logs[0].message.contains(secretKey))
        assertFalse(logs[0].message.contains("1.2.3.4"))
    }

    @Test
    fun failedLogClearKeepsEntriesAndNeverSaysTheyWereCleared() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val fixture = TelemetryFakeGateway()
        val gateway = object : ControllerGateway by fixture {
            override fun clearLogs(): Unit = error("service unavailable")
        }
        val ctrl = ClientStateController(gateway, this, dispatcher)
        ctrl.refreshLogs()
        runCurrent()
        ctrl.clearLogs()
        runCurrent()
        assertEquals(fixture.logEntries, ctrl.state.value.logs)
        assertEquals("Could not clear logs", ctrl.state.value.toastMessage)
    }

    @Test
    fun stateControllerManagesSparklineLogsFiltersAndBundleExport() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = TelemetryFakeGateway()
        var copiedLogs = ""
        var sharedBundle = ""

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onCopyLogsText = { copiedLogs = it },
            onShareDiagnosticBundle = { sharedBundle = it },
        )

        ctrl.refreshSnapshot()
        runCurrent()
        assertEquals(2, ctrl.state.value.trafficHistory.size)
        assertEquals(8_192.0, ctrl.state.value.trafficHistory.last().rxBps, 0.001)

        val actions = ctrl.buildDiagnosticsActions(onCopyReport = {})
        actions.onSelectDiagnosticsTab(DiagnosticsTab.LOGS)
        runCurrent()
        assertEquals(DiagnosticsTab.LOGS, ctrl.state.value.activeDiagnosticsTab)
        assertEquals(3, ctrl.state.value.logs.size)

        actions.onSetLogLevelFilter("error")
        runCurrent()
        assertEquals("error", ctrl.state.value.logLevelFilter)
        assertEquals(1, ctrl.state.value.logs.size)
        assertEquals("diag", ctrl.state.value.logs.first().component)

        actions.onSetLogQuery("timeout")
        runCurrent()
        assertEquals("error" to "timeout", gw.lastLevelQuery)
        assertEquals(1, ctrl.state.value.logs.size)

        actions.onCopyLogs()
        assertTrue(copiedLogs.contains("handshake timeout"))
        assertTrue(copiedLogs.contains("[ERROR]"))

        actions.onExportDiagnosticBundle()
        runCurrent()
        assertTrue(sharedBundle.contains("\"schema_version\":1"))

        // Bundle failure shows toast instead of launching share intent.
        sharedBundle = ""
        gw.bundleToReturn = """{"error":"boom"}"""
        actions.onExportDiagnosticBundle()
        runCurrent()
        assertEquals("", sharedBundle)
        assertEquals("Could not export diagnostic bundle", ctrl.state.value.toastMessage)

        actions.onClearLogs()
        runCurrent()
        assertEquals(1, gw.clearCalls)
        assertTrue(ctrl.state.value.logs.isEmpty())
    }
}
