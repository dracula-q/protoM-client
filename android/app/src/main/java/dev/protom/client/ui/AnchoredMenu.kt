package dev.protom.client.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupPositionProvider
import androidx.compose.ui.window.PopupProperties
import kotlin.math.roundToInt

/** Window-space rectangle used by [PmAnchoredMenuPosition] (unit-testable without Compose UI). */
data class PmMenuRect(
    val left: Int,
    val top: Int,
    val right: Int,
    val bottom: Int,
) {
    val centerX: Float get() = (left + right) / 2f
}

/**
 * Pure placement math for menus anchored under a label:
 *  - horizontally centered under the anchor,
 *  - clamped inside the window margin on narrow screens,
 *  - opened below when it fits, otherwise above/clamped.
 */
object PmAnchoredMenuPosition {
    fun calculate(
        anchor: PmMenuRect,
        windowWidth: Int,
        windowHeight: Int,
        popupWidth: Int,
        popupHeight: Int,
        gapPx: Int,
        marginPx: Int,
    ): Pair<Int, Int> {
        val margin = marginPx.coerceAtLeast(0)
        val minX = margin.coerceAtMost((windowWidth - popupWidth).coerceAtLeast(0))
        val maxX = (windowWidth - popupWidth - margin).coerceAtLeast(minX)
        val desiredX = (anchor.centerX - popupWidth / 2f).roundToInt()
        val x = desiredX.coerceIn(minX, maxX)

        val minY = margin.coerceAtMost((windowHeight - popupHeight).coerceAtLeast(0))
        val maxY = (windowHeight - popupHeight - margin).coerceAtLeast(minY)
        val below = anchor.bottom + gapPx
        val above = anchor.top - gapPx - popupHeight
        val desiredY = when {
            below + popupHeight <= windowHeight - margin -> below
            above >= margin -> above
            else -> below
        }
        val y = desiredY.coerceIn(minY, maxY)
        return x to y
    }
}

private class PmAnchoredMenuPositionProvider(
    private val anchor: PmMenuRect,
    private val gapPx: Int,
    private val marginPx: Int,
) : PopupPositionProvider {
    override fun calculatePosition(
        anchorBounds: IntRect,
        windowSize: IntSize,
        layoutDirection: LayoutDirection,
        popupContentSize: IntSize,
    ): IntOffset {
        val (x, y) = PmAnchoredMenuPosition.calculate(
            anchor = anchor,
            windowWidth = windowSize.width,
            windowHeight = windowSize.height,
            popupWidth = popupContentSize.width,
            popupHeight = popupContentSize.height,
            gapPx = gapPx,
            marginPx = marginPx,
        )
        return IntOffset(x, y)
    }
}

/**
 * Popup menu positioned relative to an explicit anchor rectangle (for example the
 * profile name text) instead of a full-width parent layout. Focusable for Back
 * handling and outside-click dismissal.
 */
@Composable
fun PmAnchoredPopupMenu(
    expanded: Boolean,
    onDismissRequest: () -> Unit,
    anchorRect: IntRect?,
    maxWidth: Dp,
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    if (!expanded || anchorRect == null) return
    val density = LocalDensity.current
    val gapPx = with(density) { PmSpace.s2.roundToPx() }
    val marginPx = with(density) { PmSpace.s4.roundToPx() }
    val anchor = remember(anchorRect) {
        PmMenuRect(anchorRect.left, anchorRect.top, anchorRect.right, anchorRect.bottom)
    }
    val provider = remember(anchor, gapPx, marginPx) {
        PmAnchoredMenuPositionProvider(anchor, gapPx, marginPx)
    }
    Popup(
        popupPositionProvider = provider,
        onDismissRequest = onDismissRequest,
        properties = PopupProperties(
            focusable = true,
            dismissOnBackPress = true,
            dismissOnClickOutside = true,
        ),
    ) {
        Surface(
            modifier = modifier
                .widthIn(min = minOf(200.dp, maxWidth), max = maxWidth)
                .heightIn(max = 360.dp),
            shape = RoundedCornerShape(PmRadius.Md),
            color = PmColor.SurfacePopover,
            tonalElevation = 0.dp,
            shadowElevation = 8.dp,
        ) {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                content = content,
            )
        }
    }
}
