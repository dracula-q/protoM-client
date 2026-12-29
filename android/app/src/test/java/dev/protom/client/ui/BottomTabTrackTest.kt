package dev.protom.client.ui

import org.junit.Assert.assertEquals
import org.junit.Test

class BottomTabTrackTest {
    @Test fun unequalHitAreasMatchTheThreeVisualCells() {
        val w = 700
        for ((x, expected) in listOf(0 to 0, 199 to 0, 200 to 1, 350 to 1, 499 to 1, 500 to 2, 700 to 2)) {
            assertEquals(expected, BottomTabTrack.tabAt(BottomTabTrack.fractionAt(x.toFloat(), w, false)))
            assertEquals(expected, BottomTabTrack.tabAt(BottomTabTrack.fractionAt((w - x).toFloat(), w, true)))
        }
    }

    @Test fun smallMovementsAroundASeamDoNotFlipTheActiveTab() {
        val margin = 0.025f
        assertEquals(0, BottomTabTrack.scrubTabAt(0.295f, 0, margin))
        assertEquals(1, BottomTabTrack.scrubTabAt(0.315f, 0, margin))
        assertEquals(1, BottomTabTrack.scrubTabAt(0.275f, 1, margin))
        assertEquals(0, BottomTabTrack.scrubTabAt(0.25f, 1, margin))
        assertEquals(2, BottomTabTrack.scrubTabAt(0.76f, 1, margin))
    }

    @Test fun directManipulationClampsAtOutsideEdgesAndParksAtTheIconCenters() {
        assertEquals(1f, (0..2).sumOf { BottomTabTrack.span(it).toDouble() }.toFloat(), 0.00001f)
        for ((i, x) in listOf(100f, 350f, 600f).withIndex()) {
            assertEquals(x / 700f, BottomTabTrack.center(i), 0.00001f)
            assertEquals(i, BottomTabTrack.tabAt(BottomTabTrack.center(i)))
        }
        assertEquals(BottomTabTrack.center(0), BottomTabTrack.thumbAt(-1f), 0f)
        assertEquals(BottomTabTrack.center(2), BottomTabTrack.thumbAt(2f), 0f)
        assertEquals(0.65f, BottomTabTrack.thumbAt(0.65f), 0f)
    }
}
