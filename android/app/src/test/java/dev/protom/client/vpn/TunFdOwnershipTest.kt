package dev.protom.client.vpn

import dev.protom.client.state.SessionState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

class TunFdOwnershipTest {

    private class FakeTunDescriptor(private val fd: Int) : TunDescriptor {
        var detachCalls = 0
        var closeCalls = 0

        override fun detachFd(): Int {
            detachCalls++
            return fd
        }

        override fun close() {
            closeCalls++
        }
    }

    @Test
    fun establishNullReturnsCleanlyWithoutStarting() {
        var startCalled = false
        val result = TunFdOwnership.handoffAndStart(
            establish = { null },
            startWithDetachedFd = { startCalled = true },
        )
        assertEquals(TunHandoffResult.EstablishNull, result)
        assertEquals(false, startCalled)
    }

    @Test
    fun preDetachExceptionClosesDescriptorOnceAndNeverCallsGo() {
        val desc = FakeTunDescriptor(42)
        var startCalled = false
        try {
            TunFdOwnership.handoffAndStart(
                establish = { desc },
                beforeDetach = { throw IllegalStateException("pre-transfer failure") },
                startWithDetachedFd = { startCalled = true },
            )
            fail("Expected exception")
        } catch (e: IllegalStateException) {
            assertEquals("pre-transfer failure", e.message)
        }
        assertEquals(0, desc.detachCalls)
        assertEquals(1, desc.closeCalls)
        assertEquals(false, startCalled)
    }

    @Test
    fun postDetachGoErrorNeverDoubleClosesInKotlin() {
        val desc = FakeTunDescriptor(77)
        var receivedFd = -1
        try {
            TunFdOwnership.handoffAndStart(
                establish = { desc },
                startWithDetachedFd = { fd ->
                    receivedFd = fd
                    throw RuntimeException("Go rejected config after adopting fd")
                },
            )
            fail("Expected exception")
        } catch (e: RuntimeException) {
            assertTrue(e.message!!.contains("Go rejected"))
        }
        assertEquals(77, receivedFd)
        assertEquals(1, desc.detachCalls)
        // Kotlin MUST NOT close after detachFd(); Go owns closing fd once.
        assertEquals(0, desc.closeCalls)
    }

    @Test
    fun successfulHandoffTransfersSingleOwnerToGo() {
        val desc = FakeTunDescriptor(99)
        var receivedFd = -1
        val result = TunFdOwnership.handoffAndStart(
            establish = { desc },
            startWithDetachedFd = { fd -> receivedFd = fd },
        )
        assertEquals(TunHandoffResult.Started(99), result)
        assertEquals(99, receivedFd)
        assertEquals(1, desc.detachCalls)
        assertEquals(0, desc.closeCalls)
    }

    @Test
    fun concurrentStartAttemptsAreSerializedBeforeEstablish() {
        val coordinator = VpnStartCoordinator()
        val establishEntered = CountDownLatch(1)
        val allowFinish = CountDownLatch(1)
        val establishCalls = AtomicInteger(0)
        val beforeEstablishCalls = AtomicInteger(0)
        val firstDesc = FakeTunDescriptor(101)
        val executor = Executors.newSingleThreadExecutor()

        try {
            val firstFuture = executor.submit<VpnStartOutcome> {
                coordinator.tryStart(
                    isStopping = { false },
                    currentState = { SessionState.IDLE },
                    onBeforeEstablish = { beforeEstablishCalls.incrementAndGet() },
                    establish = {
                        establishCalls.incrementAndGet()
                        establishEntered.countDown()
                        assertTrue(allowFinish.await(5, TimeUnit.SECONDS))
                        firstDesc
                    },
                    startWithDetachedFd = {},
                )
            }

            assertTrue(establishEntered.await(5, TimeUnit.SECONDS))
            assertTrue(coordinator.isStarting)

            val secondOutcome = coordinator.tryStart(
                isStopping = { false },
                currentState = { SessionState.IDLE },
                onBeforeEstablish = { beforeEstablishCalls.incrementAndGet() },
                establish = {
                    establishCalls.incrementAndGet()
                    FakeTunDescriptor(202)
                },
                startWithDetachedFd = { fail("second start must not reach Go") },
            )
            assertTrue("expected Busy outcome, got $secondOutcome", secondOutcome is VpnStartOutcome.Busy)
            assertEquals(1, establishCalls.get())
            assertEquals(1, beforeEstablishCalls.get())

            allowFinish.countDown()
            val firstOutcome = firstFuture.get(5, TimeUnit.SECONDS)
            assertEquals(VpnStartOutcome.Started(101), firstOutcome)
            assertEquals(1, firstDesc.detachCalls)
            assertEquals(0, firstDesc.closeCalls)
            assertFalse(coordinator.isStarting)
        } finally {
            executor.shutdownNow()
        }
    }

    @Test
    fun startRejectedBeforeEstablishWhenSessionAlreadyActive() {
        val coordinator = VpnStartCoordinator()
        for (activeState in listOf(SessionState.STARTING, SessionState.RUNNING, SessionState.STOPPING)) {
            var establishCalled = false
            var beforeCalled = false
            val outcome = coordinator.tryStart(
                isStopping = { false },
                currentState = { activeState },
                onBeforeEstablish = { beforeCalled = true },
                establish = {
                    establishCalled = true
                    FakeTunDescriptor(55)
                },
                startWithDetachedFd = { fail("must not start when $activeState") },
            )
            assertTrue("expected Busy for $activeState, got $outcome", outcome is VpnStartOutcome.Busy)
            assertFalse("establish must not run for $activeState", establishCalled)
            assertFalse("onBeforeEstablish must not run for $activeState", beforeCalled)
        }
    }

    @Test
    fun goBusyFailureIsFlaggedAsBusyWithoutClosingActiveSession() {
        val coordinator = VpnStartCoordinator()
        val desc = FakeTunDescriptor(88)
        val outcome = coordinator.tryStart(
            isStopping = { false },
            currentState = { SessionState.IDLE },
            establish = { desc },
            startWithDetachedFd = {
                throw RuntimeException("busy: engine is already starting, running, or stopping")
            },
        )
        assertTrue(outcome is VpnStartOutcome.Failed)
        val failed = outcome as VpnStartOutcome.Failed
        assertTrue("expected isBusy=true for Go busy error", failed.isBusy)
        // Detached fd was handed to Go; Kotlin must not double-close it.
        assertEquals(1, desc.detachCalls)
        assertEquals(0, desc.closeCalls)
    }

    @Test
    fun stopDuringEstablishClosesDescriptorAndCancelsBeforeDetach() {
        val coordinator = VpnStartCoordinator()
        var stopping = false
        val desc = FakeTunDescriptor(66)
        var startCalled = false

        val outcome = coordinator.tryStart(
            isStopping = { stopping },
            currentState = { SessionState.IDLE },
            establish = {
                stopping = true
                desc
            },
            startWithDetachedFd = { startCalled = true },
        )

        assertEquals(VpnStartOutcome.Cancelled, outcome)
        assertFalse(startCalled)
        assertEquals(0, desc.detachCalls)
        assertEquals(1, desc.closeCalls)
        assertFalse(coordinator.isStarting)
    }
}
