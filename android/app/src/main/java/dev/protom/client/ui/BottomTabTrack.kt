package dev.protom.client.ui

/** Tab hit-testing and indicator geometry share one set of weights with the actual Row. */
internal object BottomTabTrack {
    private val weights = floatArrayOf(1f, 1.5f, 1f)
    private val total = weights.sum()
    private val ends = FloatArray(weights.size) { i -> (0..i).sumOf { weights[it].toDouble() }.toFloat() / total }

    fun weight(index: Int): Float = weights[index]
    fun span(index: Int): Float = weights[index] / total
    fun center(index: Int): Float = ends[index] - weights[index] / (2f * total)
    fun tabAt(fraction: Float): Int = ends.indexOfFirst { fraction < it }.let { if (it < 0) weights.lastIndex else it }
    // A small deadband either side of a seam prevents repeated page swaps under finger jitter.
    fun scrubTabAt(fraction: Float, current: Int, margin: Float): Int = when {
        tabAt(fraction) > current -> maxOf(current, tabAt(fraction - margin))
        tabAt(fraction) < current -> minOf(current, tabAt(fraction + margin))
        else -> current
    }

    fun fractionAt(x: Float, width: Int, rtl: Boolean): Float {
        val extent = width.coerceAtLeast(1).toFloat()
        val logical = if (rtl) extent - x else x
        return (logical / extent).coerceIn(0f, 1f)
    }
    fun thumbAt(fraction: Float): Float = fraction.coerceIn(center(0), center(weights.lastIndex))
}
