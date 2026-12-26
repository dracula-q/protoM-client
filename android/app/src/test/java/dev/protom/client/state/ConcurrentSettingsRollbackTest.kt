package dev.protom.client.state

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

class ConcurrentSettingsRollbackTest {

    private class BlockingMirrorGateway : ControllerGateway {
        val fastlyEntered = CountDownLatch(1)
        val releaseFastly = CountDownLatch(1)

        @Volatile
        var storedMirror = "direct"

        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = false)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi()
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "", false, 0L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (step: Int, total: Int, label: String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "", false, 0L, 0.0, "")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun setRuleSetMirror(mirror: String) {
            if (mirror == "jsdelivr_fastly") {
                fastlyEntered.countDown()
                if (!releaseFastly.await(5, TimeUnit.SECONDS)) {
                    throw IllegalStateException("timed out waiting to release failed mirror write")
                }
                throw IllegalStateException("simulated storage failure")
            }
            storedMirror = MobileJsonParser.normalizeMirror(mirror)
        }
    }

    private suspend fun waitUntil(timeoutMs: Long = 4_000L, condition: () -> Boolean) {
        val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        while (!condition()) {
            if (System.nanoTime() > deadline) {
                throw AssertionError("timed out waiting for condition")
            }
            delay(10L)
        }
    }

    @Test
    fun staleFailureRollbackDoesNotClobberNewerMirrorSelection() = runBlocking {
        val gw = BlockingMirrorGateway()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val ctrl = ClientStateController(
            gateway = gw,
            scope = scope,
            ioDispatcher = Dispatchers.IO,
        )
        try {
            // First write binds to jsdelivr_fastly and blocks in the gateway.
            ctrl.setRuleSetMirror("jsdelivr_fastly")
            assertTrue(gw.fastlyEntered.await(4, TimeUnit.SECONDS))

            // A newer selection succeeds while the older write is still in flight.
            ctrl.setRuleSetMirror("jsdelivr_cf")
            waitUntil { gw.storedMirror == "jsdelivr_cf" }

            // The older write now fails; its rollback must not overwrite the newer choice.
            gw.releaseFastly.countDown()
            waitUntil { ctrl.state.value.toastMessage != null }
            delay(50L)

            assertEquals("jsdelivr_cf", ctrl.state.value.settings.ruleSetMirror)
            assertEquals("jsdelivr_cf", gw.storedMirror)
        } finally {
            gw.releaseFastly.countDown()
            scope.cancel()
        }
    }
}
