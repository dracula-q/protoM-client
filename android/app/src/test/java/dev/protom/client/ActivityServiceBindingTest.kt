package dev.protom.client

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test

class ActivityServiceBindingTest {
    @Test
    fun stoppedBeforeBinderDeliveryStillUnbindsExactlyOnce() {
        val owner = ActivityServiceBinding<Any>()
        val connection = Any()
        val unbound = mutableListOf<Any>()
        assertTrue(owner.bind(connection) { true })

        // No onServiceConnected callback occurred before onStop.
        owner.unbind {
            assertFalse(owner.accepts(it))
            unbound.add(it)
        }
        owner.unbind { unbound.add(it) } // onDestroy after onStop
        assertEquals(1, unbound.size)
        assertSame(connection, unbound.single())
        assertFalse(owner.accepts(connection))
    }

    @Test
    fun disconnectedRegistrationRemainsOwnedUntilStopAndOldCallbacksAreIgnored() {
        val owner = ActivityServiceBinding<Any>()
        val first = Any()
        val second = Any()
        val unbound = mutableListOf<Any>()
        var attached: Any? = null

        // Model the Activity callbacks independently of a real service.
        fun connected(connection: Any) {
            if (owner.accepts(connection)) attached = connection
        }
        fun disconnected(connection: Any) {
            if (owner.accepts(connection)) attached = null
        }

        assertTrue(owner.bind(first) { true })
        connected(first)
        assertSame(first, attached)
        disconnected(first)
        assertNull(attached)
        assertTrue(owner.accepts(first)) // Android can reconnect this registration.
        connected(first)
        assertSame(first, attached)
        disconnected(first)
        owner.unbind { unbound.add(it) }
        assertEquals(listOf(first), unbound)

        connected(first) // callback posted before onStop
        assertNull(attached)
        assertTrue(owner.bind(second) { true })
        assertFalse(owner.bind(first) { error("duplicate registration") })
        connected(second)
        assertSame(second, attached)
        disconnected(first) // stale callback from the previous registration
        connected(first)
        assertSame(second, attached)
        owner.unbind { unbound.add(it) }
        assertEquals(listOf(first, second), unbound)
    }

    @Test
    fun rejectedBindDoesNotOwnCallbacksOrAttemptUnbind() {
        val owner = ActivityServiceBinding<Any>()
        val rejected = Any()
        assertFalse(owner.bind(rejected) { false })
        assertFalse(owner.accepts(rejected))
        owner.unbind { error("no accepted registration") }
        val accepted = Any()
        assertTrue(owner.bind(accepted) { true })
        assertTrue(owner.accepts(accepted))
    }
}
