package dev.protom.client.ui

import dev.protom.client.ui.RuleReorderGeometry.Move
import dev.protom.client.ui.RuleReorderGeometry.Slot
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class RuleReorderGeometryTest {
    private fun order(vararg keys: String) = keys.withIndex().associate { it.value to it.index }

    @Test fun unequalRowsMoveDownAndReverseUpWithoutChangingTheDraggedKey() {
        val before = listOf(Slot("header", 0, 40), Slot("a", 60, 54), Slot("b", 126, 164))
        assertNull(RuleReorderGeometry.moveFor(order("a", "b"), before, "a", 160f))
        assertEquals(Move(0, 1), RuleReorderGeometry.moveFor(order("a", "b"), before, "a", 185f))

        val swapped = listOf(Slot("header", 0, 40), Slot("b", 60, 164), Slot("a", 236, 54))
        val currentOrder = order("b", "a")
        assertNull(RuleReorderGeometry.moveFor(currentOrder, swapped, "a", 185f))
        assertEquals(Move(1, 0), RuleReorderGeometry.moveFor(currentOrder, swapped, "a", 106f))
    }

    @Test fun updateCannotRepeatAgainstAnOldLayout() {
        val oldLayout = listOf(Slot("a", 0, 60), Slot("b", 72, 60), Slot("c", 144, 60))
        assertNull(RuleReorderGeometry.moveFor(order("b", "a", "c"), oldLayout, "a", 156f))
    }

    @Test fun fastDragCanCrossMultipleRowsAndIgnoresNonRuleSlots() {
        val visible = listOf(
            Slot("heading", 0, 16), Slot("a", 20, 40), Slot("b", 72, 44),
            Slot("c", 128, 52), Slot("d", 192, 48), Slot("default", 252, 42),
        )
        val ruleOrder = order("a", "b", "c", "d")
        assertEquals(Move(0, 2), RuleReorderGeometry.moveFor(ruleOrder, visible, "a", 170f))
        assertEquals(Move(3, 0), RuleReorderGeometry.moveFor(ruleOrder, visible, "d", 4f))
        assertNull(RuleReorderGeometry.moveFor(ruleOrder, visible, "d", 290f))
    }
}
