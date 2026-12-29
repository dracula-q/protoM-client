package dev.protom.client.ui

import dev.protom.client.state.RulesTab
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class RoutingTabMotionTest {
    @Test
    fun subtabsKeepTheirOrderAndBothListAliasesShareOnePane() {
        assertEquals(0, RoutingTabs.index(RulesTab.RULES))
        assertEquals(1, RoutingTabs.index(RulesTab.SETS))
        assertEquals(1, RoutingTabs.index(RulesTab.DOMAINS))
        assertEquals(2, RoutingTabs.index(RulesTab.APPS))
        assertEquals(RulesTab.RULES, RoutingTabs.at(0))
        assertEquals(RulesTab.SETS, RoutingTabs.at(1))
        assertEquals(RulesTab.APPS, RoutingTabs.at(2))
        assertNull(RoutingTabs.at(-1))
        assertNull(RoutingTabs.at(3))
    }

    @Test
    fun deliberateSwipeRequiresSlopAndEnoughDistanceOnRelease() {
        val left = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertFalse(left.move(-6f, 4f))
        assertTrue(left.move(-36f, 10f))
        assertEquals(HorizontalSwipe.Left, left.finish(-63f, 14f))

        val right = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertTrue(right.move(12f, 1f))
        assertEquals(HorizontalSwipe.Right, right.finish(60f, 5f))

        val short = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertTrue(short.move(20f, 2f))
        assertNull(short.finish(36f, 3f))
    }

    @Test
    fun tapsVerticalStartsDiagonalsAndReversalDoNotChangePanes() {
        val tap = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertFalse(tap.move(2f, -3f))
        assertNull(tap.finish(2f, -3f))

        val vertical = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertFalse(vertical.move(4f, -14f))
        assertTrue(vertical.cancelled)
        assertNull(vertical.finish(65f, -18f))

        val diagonal = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertFalse(diagonal.move(14f, 12f))
        assertTrue(diagonal.cancelled)
        assertNull(diagonal.finish(76f, 70f))

        val reversed = BlankPaneSwipeTracker(touchSlop = 8f, minDistance = 48f)
        assertTrue(reversed.move(-84f, 4f))
        assertFalse(reversed.move(-64f, 4f))
        assertNull(reversed.finish(-61f, 5f))
    }
}
