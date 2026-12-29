package dev.protom.client.ui

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.unit.dp
import kotlin.math.abs

/** Physical direction of the finger; the owner maps it to logical navigation order. */
internal enum class HorizontalSwipe {
    Left, Right;

    fun forwardStep(rtl: Boolean): Int = if ((this == Left) != rtl) 1 else -1
}

internal class BlankPaneSwipeTracker(private val touchSlop: Float, private val minDistance: Float) {
    private var direction: HorizontalSwipe? = null
    private var peakTravel = 0f
    var cancelled = false
        private set

    fun move(dx: Float, dy: Float): Boolean {
        if (cancelled) return false
        val horizontal = abs(dx)
        val vertical = abs(dy)
        if (direction == null) {
            if (maxOf(horizontal, vertical) <= touchSlop) return false
            if (horizontal < vertical * HORIZONTAL_RATIO) {
                cancelled = true
                return false
            }
            direction = if (dx < 0f) HorizontalSwipe.Left else HorizontalSwipe.Right
        }
        val travel = if (direction == HorizontalSwipe.Left) -dx else dx
        // Let the user back out after starting a swipe; ignore small finger jitter.
        if (travel <= 0f || travel + 2f * touchSlop < peakTravel || travel < vertical * HORIZONTAL_RATIO) {
            cancelled = true
            return false
        }
        peakTravel = maxOf(peakTravel, travel)
        return true
    }

    fun finish(dx: Float, dy: Float): HorizontalSwipe? {
        if (direction == null || !move(dx, dy) || abs(dx) < minDistance) return null
        return direction
    }

    private companion object {
        const val HORIZONTAL_RATIO = 1.35f
    }
}

/**
 * Attach only to an empty sibling surface, never to a container of interactive content.
 * Vertical intent, taps, short drags and cancellations are not navigation.
 */
internal fun Modifier.blankPaneSwipe(
    enabled: Boolean = true,
    onSwipe: (HorizontalSwipe) -> Unit,
): Modifier = composed {
    if (!enabled) return@composed this
    val currentOnSwipe = rememberUpdatedState(onSwipe)
    pointerInput(Unit) {
        val slop = viewConfiguration.touchSlop
        val minDistance = maxOf(48.dp.toPx(), 2f * slop)
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = true)
            if (down.type != PointerType.Touch && down.type != PointerType.Stylus) return@awaitEachGesture
            val tracker = BlankPaneSwipeTracker(slop, minDistance)
            while (true) {
                val event = awaitPointerEvent()
                val change = event.changes.firstOrNull { it.id == down.id } ?: break
                if (change.isConsumed || event.changes.any { it.id != down.id && it.pressed }) break

                val delta = change.position - down.position
                if (!change.pressed) {
                    tracker.finish(delta.x, delta.y)?.let { direction ->
                        change.consume()
                        currentOnSwipe.value(direction)
                    }
                    break
                }
                if (tracker.move(delta.x, delta.y)) change.consume()
                if (tracker.cancelled) break
            }
        }
    }
}
