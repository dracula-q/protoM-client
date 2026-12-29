package dev.protom.client.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TrafficChartTouchTest {
    @Test
    fun sparseChartHitTestMatchesEveryPlottedPoint() {
        val width = 300f
        val samples = listOf(10.0, 20.0, 30.0)
        val slots = 60
        val points = PmSparklineMath.points(samples, slots, width, topY = 0f, bottomY = 80f, scale = 40.0)
        assertTrue(PmSparklineMath.leadingEmptyFraction(samples.size, slots) > 0.9f)
        assertEquals(points.first().x / width, PmSparklineMath.leadingEmptyFraction(samples.size, slots), 0.0001f)
        points.forEachIndexed { index, point ->
            assertEquals(index, PmSparklineMath.sampleIndexAt(point.x, width, samples.size, slots))
        }
    }

    @Test
    fun filledChartHasNoBlankHistoryAndEmptyChartCannotInspect() {
        assertEquals(0f, PmSparklineMath.leadingEmptyFraction(samples = 60, slots = 60), 0f)
        assertEquals(1f, PmSparklineMath.leadingEmptyFraction(samples = 0, slots = 60), 0f)
        assertNull(PmSparklineMath.sampleIndexAt(x = 40f, plotWidth = 100f, samples = 0, slots = 60))
    }
}
