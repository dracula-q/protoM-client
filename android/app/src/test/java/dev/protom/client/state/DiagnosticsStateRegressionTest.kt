package dev.protom.client.state

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

@OptIn(ExperimentalCoroutinesApi::class)
class DiagnosticsStateRegressionTest {

    private val profile = ProfileMetaUi(
        id = "p1",
        name = "Home",
        serverCount = 1,
        serverNames = listOf("edge-1"),
        balanceMode = "single",
        hasAuth = false,
        allowExternalListen = false,
    )

    private open class BaseDiagGateway : ControllerGateway {
        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = false)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi()
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "edge-1", false, 0L, "probe failed")
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (step: Int, total: Int, label: String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "edge-1", true, 30L, 5.0, "connect: ok in 30ms")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"
    }

    private fun waitUntil(timeoutMs: Long = 4_000L, condition: () -> Boolean) {
        val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        while (!condition()) {
            if (System.nanoTime() > deadline) throw AssertionError("timed out waiting for condition")
            Thread.sleep(10L)
        }
    }

    @Test
    fun parseDiagnoseDecodesDetailedResultsAndSanitizesErrors() {
        val key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        val res = MobileJsonParser.parseDiagnose(
            """{"server_index":1,"server_name":"edge-1","connected":true,"handshake_ms":84,"throughput_mib_s":12.5,"cut":true,"cut_download":1024,"cut_upload":2048,"udp_direct":true,"udp_answered":19,"udp_sent":20,"udp_rtt_ns":12000000,"report":"connect: ok","error":"failed protom://user:$key@1.2.3.4:443"}"""
        )
        assertEquals("edge-1", res.serverName)
        assertTrue(res.connected)
        assertEquals(84L, res.handshakeMs)
        assertEquals(12.5, res.throughputMibS, 0.001)
        assertTrue(res.cut)
        assertEquals(1024L, res.cutDownload)
        assertEquals(2048L, res.cutUpload)
        assertTrue(res.udpDirect)
        assertEquals(19, res.udpAnswered)
        assertEquals(20, res.udpSent)
        assertEquals(12L, res.udpRttMs)
        assertFalse(res.cancelled)
        assertFalse(res.error.contains(key))
        assertFalse(res.error.contains("1.2.3.4"))

        val cancelled = MobileJsonParser.parseDiagnose("""{"error":"context canceled"}""")
        assertTrue(cancelled.cancelled)
    }

    @Test
    fun successfulRunResetsOldStagesAndStoresSafeResult() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gateway = object : BaseDiagGateway() {
            var calls = 0
            override fun listProfiles(): List<ProfileMetaUi> = listOf(profile)
            override fun diagnose(
                profileId: String,
                serverIndex: Int,
                onProgress: (step: Int, total: Int, label: String) -> Unit,
            ): DiagnoseResultUi {
                calls++
                onProgress(1, 10, "connect: ok in ${calls * 10}ms")
                onProgress(2, 10, "download 16 KiB: ok, 1.0 MiB/s")
                return DiagnoseResultUi(
                    serverIndex = serverIndex,
                    serverName = "edge-1",
                    connected = true,
                    handshakeMs = 84L,
                    throughputMibS = 9.4,
                    report = "connect: ok in 84ms\ndownload 16 KiB: ok, 1.0 MiB/s",
                    udpDirect = true,
                    udpAnswered = 20,
                    udpSent = 20,
                    udpRttMs = 12L,
                )
            }
        }
        val ctrl = ClientStateController(gateway = gateway, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        ctrl.runOrCancelDiagnose()
        runCurrent()
        assertEquals(2, ctrl.state.value.diagnosticsState.diagnoseStages.size)
        assertTrue(ctrl.state.value.diagnosticsState.diagnosePassed == true)
        assertEquals(10, ctrl.state.value.diagnosticsState.diagnoseStep)
        assertTrue(ctrl.state.value.diagnosticsState.diagnoseReport.contains("result     PASS"))
        assertNotNull(ctrl.state.value.diagnosticsState.diagnoseResult)

        // A second run must not keep stages from the previous run.
        ctrl.runOrCancelDiagnose()
        runCurrent()
        assertEquals(2, ctrl.state.value.diagnosticsState.diagnoseStages.size)
        assertEquals("connect: ok in 20ms", ctrl.state.value.diagnosticsState.diagnoseStages.first())
        assertEquals(2, gateway.calls)
    }

    @Test
    fun missingServiceProducesSafeFailureInsteadOfCrashing() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gateway = object : BaseDiagGateway() {
            override fun listProfiles(): List<ProfileMetaUi> = listOf(profile)
            override fun diagnose(
                profileId: String,
                serverIndex: Int,
                onProgress: (step: Int, total: Int, label: String) -> Unit,
            ): DiagnoseResultUi = throw IllegalStateException("Controller unavailable")
        }
        val ctrl = ClientStateController(gateway = gateway, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()
        ctrl.runOrCancelDiagnose()
        runCurrent()
        val diag = ctrl.state.value.diagnosticsState
        assertFalse(diag.diagnoseRunning)
        assertFalse(diag.diagnoseCancelled)
        assertEquals(false, diag.diagnosePassed)
        assertEquals("Controller unavailable", diag.diagnoseResult?.error)
        assertTrue(diag.diagnoseReport.contains("Controller unavailable"))
        assertTrue(diag.diagnoseReport.contains("result     FAIL"))
    }

    @Test
    fun cancelSetsCancellingStateMarksResultCancelledAndKeepsStages() = runBlocking {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val cancelCalled = CountDownLatch(1)
        val gateway = object : BaseDiagGateway() {
            override fun listProfiles(): List<ProfileMetaUi> = listOf(profile)
            override fun diagnose(
                profileId: String,
                serverIndex: Int,
                onProgress: (step: Int, total: Int, label: String) -> Unit,
            ): DiagnoseResultUi {
                onProgress(1, 10, "connect: ok in 40ms")
                entered.countDown()
                release.await(5, TimeUnit.SECONDS)
                return DiagnoseResultUi(
                    serverIndex = serverIndex,
                    serverName = "edge-1",
                    connected = false,
                    handshakeMs = 40L,
                    throughputMibS = 0.0,
                    report = "connect: ok in 40ms",
                    error = "context canceled",
                    cancelled = true,
                )
            }
            override fun cancelDiagnose() {
                // Signal receipt only; the test releases the blocked diagnose call after
                // observing the intermediate cancelling state (avoids a timing race).
                cancelCalled.countDown()
            }
        }
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val ctrl = ClientStateController(gateway = gateway, scope = scope, ioDispatcher = Dispatchers.IO)
        try {
            ctrl.refreshAll()
            waitUntil { ctrl.state.value.profiles.isNotEmpty() }
            ctrl.runOrCancelDiagnose()
            assertTrue(entered.await(4, TimeUnit.SECONDS))
            waitUntil { ctrl.state.value.diagnosticsState.diagnoseStages.isNotEmpty() }
            assertTrue(ctrl.state.value.diagnosticsState.diagnoseRunning)
            assertEquals(listOf("connect: ok in 40ms"), ctrl.state.value.diagnosticsState.diagnoseStages)

            ctrl.cancelDiagnose()
            waitUntil { ctrl.state.value.diagnosticsState.diagnoseCancelling }
            assertTrue(cancelCalled.await(4, TimeUnit.SECONDS))
            release.countDown()
            waitUntil { !ctrl.state.value.diagnosticsState.diagnoseRunning }
            val diag = ctrl.state.value.diagnosticsState
            assertTrue(diag.diagnoseCancelled)
            assertFalse(diag.diagnoseCancelling)
            assertNull(diag.diagnosePassed)
            assertEquals(true, diag.diagnoseResult?.cancelled)
            assertTrue(diag.diagnoseReport.contains("result     CANCELLED"))
            assertEquals(listOf("connect: ok in 40ms"), diag.diagnoseStages)
        } finally {
            release.countDown()
            scope.cancel()
        }
    }
}
