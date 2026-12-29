package dev.protom.client.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class AnchoredMenuPositionTest {

    @Test
    fun menuIsCenteredUnderAnchorLabel() {
        val anchor = PmMenuRect(left = 170, top = 100, right = 230, bottom = 130)
        val (x, y) = PmAnchoredMenuPosition.calculate(
            anchor = anchor,
            windowWidth = 400,
            windowHeight = 800,
            popupWidth = 200,
            popupHeight = 120,
            gapPx = 4,
            marginPx = 16,
        )
        assertEquals(100, x)
        assertEquals(134, y)
    }

    @Test
    fun menuClampsInsideNarrowWindowMargins() {
        // Long profile name label near the left edge: menu must not stick out.
        val leftAnchor = PmMenuRect(left = 4, top = 100, right = 60, bottom = 130)
        val left = PmAnchoredMenuPosition.calculate(
            anchor = leftAnchor,
            windowWidth = 240,
            windowHeight = 640,
            popupWidth = 200,
            popupHeight = 120,
            gapPx = 4,
            marginPx = 16,
        )
        assertEquals(16, left.first)
        assertEquals(134, left.second)

        // Label near the right edge on a narrow screen clamps to right margin.
        val rightAnchor = PmMenuRect(left = 180, top = 100, right = 236, bottom = 130)
        val right = PmAnchoredMenuPosition.calculate(
            anchor = rightAnchor,
            windowWidth = 240,
            windowHeight = 640,
            popupWidth = 200,
            popupHeight = 120,
            gapPx = 4,
            marginPx = 16,
        )
        assertEquals(24, right.first)
        assertEquals(134, right.second)
    }

    @Test
    fun tallMenuFlipsAboveWhenBelowDoesNotFitAndClampsToWindow() {
        val bottomAnchor = PmMenuRect(left = 100, top = 700, right = 200, bottom = 740)
        val (x, y) = PmAnchoredMenuPosition.calculate(
            anchor = bottomAnchor,
            windowWidth = 400,
            windowHeight = 800,
            popupWidth = 240,
            popupHeight = 120,
            gapPx = 4,
            marginPx = 16,
        )
        assertEquals(30, x)
        assertEquals(576, y)

        // Popup taller than available space clamps to top margin.
        val tinyWindow = PmAnchoredMenuPosition.calculate(
            anchor = PmMenuRect(left = 20, top = 20, right = 100, bottom = 50),
            windowWidth = 240,
            windowHeight = 200,
            popupWidth = 200,
            popupHeight = 180,
            gapPx = 4,
            marginPx = 16,
        )
        assertEquals(16, tinyWindow.first)
        assertEquals(16, tinyWindow.second)
    }

    @Test
    fun menuStaysInsideSystemInsetsOnSmallScreens() {
        val (x, y) = PmAnchoredMenuPosition.calculate(
            anchor = PmMenuRect(left = 8, top = 40, right = 120, bottom = 72),
            windowWidth = 320,
            windowHeight = 480,
            popupWidth = 200,
            popupHeight = 160,
            gapPx = 4,
            marginPx = 16,
            insetLeft = 0,
            insetTop = 48,
            insetRight = 0,
            insetBottom = 64,
        )
        assertEquals(16, x)
        assertEquals(76, y)
        assertTrue(y >= 48 + 16)
        assertTrue(y + 160 <= 480 - 64 - 16)
    }

    @Test
    fun centeredWindowSitsInSafeMidpoint() {
        val (x, y) = PmAnchoredMenuPosition.calculate(
            anchor = PmMenuRect(left = 10, top = 10, right = 40, bottom = 40),
            windowWidth = 400,
            windowHeight = 800,
            popupWidth = 200,
            popupHeight = 120,
            gapPx = 4,
            marginPx = 16,
            insetLeft = 20,
            insetTop = 40,
            insetRight = 20,
            insetBottom = 40,
            kind = PmMenuWindowKind.Centered,
        )
        assertEquals(100, x)
        assertEquals(340, y)
    }

    @Test
    fun popupHeightIsCappedAndFitsSafeWindow() {
        val height = PmAnchoredMenuPosition.maxPopupHeightPx(
            windowHeight = 480,
            insetTop = 48,
            insetBottom = 64,
            marginPx = 16,
            capPx = 280,
        )
        assertEquals(185, height)
        val tiny = PmAnchoredMenuPosition.maxPopupHeightPx(
            windowHeight = 120,
            insetTop = 20,
            insetBottom = 20,
            marginPx = 16,
            capPx = 280,
        )
        assertEquals(96, tiny)
    }
}
