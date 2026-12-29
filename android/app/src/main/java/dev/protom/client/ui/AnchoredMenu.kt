package dev.protom.client.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupPositionProvider
import androidx.compose.ui.window.PopupProperties
import kotlin.math.min
import kotlin.math.roundToInt

/** Window-space rectangle used by [PmAnchoredMenuPosition] (unit-testable without Compose UI). */
data class PmMenuRect(
    val left: Int,
    val top: Int,
    val right: Int,
    val bottom: Int,
) {
    val centerX: Float get() = (left + right) / 2f
    val centerY: Float get() = (top + bottom) / 2f
}

/** Popup menus follow the trigger; dialog-style windows sit in the safe center. */
enum class PmMenuWindowKind {
    Anchored,
    Centered,
}

/**
 * Pure placement math for menus:
 *  - [PmMenuWindowKind.Anchored]: centered under the trigger, flipped above when needed,
 *  - [PmMenuWindowKind.Centered]: centered in the safe window,
 *  - both stay inside system insets and the window margin.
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
        insetLeft: Int = 0,
        insetTop: Int = 0,
        insetRight: Int = 0,
        insetBottom: Int = 0,
        kind: PmMenuWindowKind = PmMenuWindowKind.Anchored,
    ): Pair<Int, Int> {
        val margin = marginPx.coerceAtLeast(0)
        val minX = (insetLeft + margin).coerceAtMost((windowWidth - popupWidth).coerceAtLeast(0))
        val maxX = (windowWidth - insetRight - popupWidth - margin).coerceAtLeast(minX)
        val minY = (insetTop + margin).coerceAtMost((windowHeight - popupHeight).coerceAtLeast(0))
        val maxY = (windowHeight - insetBottom - popupHeight - margin).coerceAtLeast(minY)

        val desiredX: Int
        val desiredY: Int
        if (kind == PmMenuWindowKind.Centered) {
            val safeWidth = (windowWidth - insetLeft - insetRight).coerceAtLeast(0)
            val safeHeight = (windowHeight - insetTop - insetBottom).coerceAtLeast(0)
            desiredX = insetLeft + ((safeWidth - popupWidth) / 2f).roundToInt()
            desiredY = insetTop + ((safeHeight - popupHeight) / 2f).roundToInt()
        } else {
            desiredX = (anchor.centerX - popupWidth / 2f).roundToInt()
            val below = anchor.bottom + gapPx
            val above = anchor.top - gapPx - popupHeight
            val safeBottom = windowHeight - insetBottom - margin
            desiredY = when {
                below + popupHeight <= safeBottom -> below
                above >= insetTop + margin -> above
                else -> below
            }
        }
        return desiredX.coerceIn(minX, maxX) to desiredY.coerceIn(minY, maxY)
    }

    fun maxPopupHeightPx(
        windowHeight: Int,
        insetTop: Int,
        insetBottom: Int,
        marginPx: Int,
        capPx: Int,
    ): Int {
        val safe = (windowHeight - insetTop - insetBottom - marginPx * 2).coerceAtLeast(96)
        return min(capPx.coerceAtLeast(96), (safe * 0.55f).roundToInt().coerceAtLeast(96))
    }
}

private class PmAnchoredMenuPositionProvider(
    private val anchor: PmMenuRect,
    private val gapPx: Int,
    private val marginPx: Int,
    private val insetLeft: Int,
    private val insetTop: Int,
    private val insetRight: Int,
    private val insetBottom: Int,
    private val kind: PmMenuWindowKind,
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
            insetLeft = insetLeft,
            insetTop = insetTop,
            insetRight = insetRight,
            insetBottom = insetBottom,
            kind = kind,
        )
        return IntOffset(x, y)
    }
}

/**
 * Compact popup menu. Anchored windows sit on the trigger; centered windows use
 * the safe midpoint. Open/close uses a short fade + expand without delaying taps.
 */
@Composable
fun PmAnchoredPopupMenu(
    expanded: Boolean,
    onDismissRequest: () -> Unit,
    anchorRect: IntRect?,
    maxWidth: Dp,
    modifier: Modifier = Modifier,
    windowKind: PmMenuWindowKind = PmMenuWindowKind.Anchored,
    selectedIndex: Int = -1,
    content: LazyListScope.() -> Unit,
) {
    val visibleState = remember { MutableTransitionState(false) }
    visibleState.targetState = expanded && (windowKind == PmMenuWindowKind.Centered || anchorRect != null)
    if (!visibleState.currentState && !visibleState.targetState) return

    val density = LocalDensity.current
    val layoutDirection = LocalLayoutDirection.current
    val configuration = LocalConfiguration.current
    val reducedMotion = rememberReducedMotion()
    val gapPx = with(density) { PmSpace.s2.roundToPx() }
    val marginPx = with(density) { PmSpace.s4.roundToPx() }
    val insets = WindowInsets.safeDrawing
    val insetLeft = insets.getLeft(density, layoutDirection)
    val insetTop = insets.getTop(density)
    val insetRight = insets.getRight(density, layoutDirection)
    val insetBottom = insets.getBottom(density)
    val windowHeightPx = with(density) { configuration.screenHeightDp.dp.roundToPx() }
    val maxHeightDp = (
        PmAnchoredMenuPosition.maxPopupHeightPx(
            windowHeight = windowHeightPx,
            insetTop = insetTop,
            insetBottom = insetBottom,
            marginPx = marginPx,
            capPx = with(density) { 280.dp.roundToPx() },
        ) / density.density
        ).dp
    val fallbackAnchor = remember { PmMenuRect(0, 0, 0, 0) }
    val anchor = remember(anchorRect) {
        anchorRect?.let { PmMenuRect(it.left, it.top, it.right, it.bottom) } ?: fallbackAnchor
    }
    val provider = remember(
        anchor, gapPx, marginPx, insetLeft, insetTop, insetRight, insetBottom, windowKind,
    ) {
        PmAnchoredMenuPositionProvider(
            anchor = anchor,
            gapPx = gapPx,
            marginPx = marginPx,
            insetLeft = insetLeft,
            insetTop = insetTop,
            insetRight = insetRight,
            insetBottom = insetBottom,
            kind = windowKind,
        )
    }
    val enterMs = if (reducedMotion) 0 else PmMotion.DropdownMs
    val exitMs = if (reducedMotion) 0 else 120
    val listState = rememberLazyListState()
    LaunchedEffect(expanded, selectedIndex) {
        if (expanded && selectedIndex >= 0) {
            runCatching { listState.scrollToItem(selectedIndex) }
        }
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
        AnimatedVisibility(
            visibleState = visibleState,
            enter = fadeIn(tween(enterMs, easing = FastOutSlowInEasing)) +
                expandVertically(
                    animationSpec = tween(enterMs, easing = FastOutSlowInEasing),
                    expandFrom = Alignment.Top,
                ),
            exit = fadeOut(tween(exitMs, easing = FastOutSlowInEasing)) +
                shrinkVertically(
                    animationSpec = tween(exitMs, easing = FastOutSlowInEasing),
                    shrinkTowards = Alignment.Top,
                ),
        ) {
            Surface(
                modifier = modifier
                    .widthIn(min = minOf(148.dp, maxWidth), max = maxWidth)
                    .heightIn(max = maxHeightDp)
                    .testTag("pm_anchored_menu"),
                shape = RoundedCornerShape(PmRadius.Md),
                color = PmColor.SurfacePopover,
                tonalElevation = 0.dp,
                shadowElevation = 8.dp,
            ) {
                LazyColumn(
                    state = listState,
                    modifier = Modifier
                        .fillMaxWidth()
                        .testTag("pm_anchored_menu_list"),
                    contentPadding = PaddingValues(vertical = PmSpace.s1),
                    content = content,
                )
            }
        }
    }
}

/** Compact 48dp menu row used by the home profile picker. */
@Composable
fun PmCompactMenuItem(
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    val bg = if (selected) PmColor.SurfaceS3 else PmColor.SurfacePopover
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
            .clip(RoundedCornerShape(PmRadius.Sm))
            .background(bg)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .semantics { this.selected = selected }
            .padding(horizontal = PmSpace.s4, vertical = PmSpace.s2),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(PmSpace.s2),
    ) {
        Box(modifier = Modifier.weight(1f)) {
            Column(modifier = Modifier.fillMaxWidth()) {
                content()
            }
        }
    }
}
