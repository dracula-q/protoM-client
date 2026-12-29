package dev.protom.client.ui

/** Untranslated LazyColumn geometry, in pixels. Non-rule rows do not participate. */
internal object RuleReorderGeometry {
    data class Slot(val key: String, val top: Int, val height: Int) {
        val center: Float get() = top + height * 0.5f
    }

    data class Move(val fromIndex: Int, val toIndex: Int)

    fun moveFor(
        indexByKey: Map<String, Int>,
        visible: List<Slot>,
        draggedKey: String,
        floatingTop: Float,
    ): Move? {
        val from = indexByKey[draggedKey] ?: return null
        val dragged = visible.firstOrNull { it.key == draggedKey } ?: return null
        val center = floatingTop + dragged.height * 0.5f

        // Data can reflect a swap before LazyColumn has measured that new order.
        // Don't issue another swap from old positions during that interval.
        var lastIndex = -1
        var target = from
        for (slot in visible) {
            val index = indexByKey[slot.key] ?: continue
            if (index <= lastIndex) return null
            lastIndex = index
            if (center < dragged.center && index < target && center <= slot.center) target = index
            if (center > dragged.center && index > target && center >= slot.center) target = index
        }
        return if (target == from) null else Move(from, target)
    }
}
