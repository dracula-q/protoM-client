package dev.protom.client.ui

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import dev.protom.client.state.RulesTab

internal object RoutingTabs {
    private val order = listOf(RulesTab.RULES, RulesTab.SETS, RulesTab.APPS)

    fun index(tab: RulesTab): Int =
        order.indexOf(if (tab == RulesTab.DOMAINS) RulesTab.SETS else tab)

    fun at(index: Int): RulesTab? = order.getOrNull(index)
}

/**
 * Move the newly active pane in from its logical side. Only one editor is composed,
 * so the outgoing list cannot receive a tap, keep keyboard focus or start a preview.
 */
@Composable
internal fun RoutingTabPane(
    index: Int,
    animate: Boolean,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    var previousIndex by remember { mutableIntStateOf(index) }
    val logicalDirection = remember(index) { index.compareTo(previousIndex) }
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    val reducedMotion = rememberReducedMotion()
    val allowMotion = animate && !reducedMotion
    SideEffect { previousIndex = index }

    Box(modifier = modifier.clipToBounds()) {
        key(index) {
            val progress = remember { Animatable(if (allowMotion && logicalDirection != 0) 0f else 1f) }
            LaunchedEffect(allowMotion) {
                if (!allowMotion) {
                    progress.snapTo(1f)
                } else if (progress.value < 1f) {
                    progress.animateTo(1f, tween(PmMotion.SliderMs, easing = FastOutSlowInEasing))
                }
            }
            val physicalDirection = if (rtl) -logicalDirection else logicalDirection
            Box(
                modifier = Modifier.fillMaxSize().graphicsLayer {
                    val remaining = if (allowMotion) 1f - progress.value else 0f
                    translationX = 20.dp.toPx() * physicalDirection * remaining
                    alpha = 1f - 0.34f * remaining
                },
            ) {
                content()
            }
        }
    }
}
