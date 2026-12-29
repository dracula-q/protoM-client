package dev.protom.client

import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.ComposeContentTestRule
import androidx.compose.ui.unit.Dp
import androidx.compose.foundation.layout.requiredSize
import androidx.test.espresso.Espresso
import dev.protom.client.state.LocaleHelper

/**
 * Pins Compose string resources to [language] so instrumented checks do not
 * follow the device locale. "auto" leaves the activity locale unchanged.
 */
@Composable
fun TestLocale(
    language: String = "en",
    content: @Composable () -> Unit,
) {
    val base = LocalContext.current
    val wrapped = remember(base, language) { LocaleHelper.wrapContext(base, language) }
    CompositionLocalProvider(
        LocalContext provides wrapped,
        LocalConfiguration provides wrapped.resources.configuration,
        content = content,
    )
}

/**
 * Forces the requested viewport even when the physical window is smaller.
 * Layout breakpoints then see the same width and height the test asked for.
 */
fun Modifier.testViewport(width: Dp, height: Dp): Modifier = requiredSize(width, height)

/**
 * Confirms the node was composed with a non-zero size. Wide layouts forced
 * onto a narrower phone can sit partly outside the physical window, where
 * [assertIsDisplayed] would reject a correctly laid-out panel.
 */
fun SemanticsNodeInteraction.assertLaidOut(): SemanticsNodeInteraction {
    val bounds = fetchSemanticsNode().boundsInRoot
    if (bounds.width <= 0f || bounds.height <= 0f) {
        throw AssertionError("Node is not laid out: $bounds")
    }
    return this
}

/**
 * Wide profile editors show the same name in the list row and in the name
 * field. The list row is the clickable node that is not the text field.
 */
fun ComposeContentTestRule.onProfileListRow(name: String): SemanticsNodeInteraction =
    onNode(hasText(name) and hasClickAction() and !hasSetTextAction())

/**
 * Footer save buttons sit outside the lazy list. Scroll only when a parent
 * actually exposes a scroll action, then keep the same visibility check.
 */
fun SemanticsNodeInteraction.scrollToIfScrollable(): SemanticsNodeInteraction {
    val scrollable = fetchSemanticsNode().config.contains(SemanticsActions.ScrollBy) ||
        generateSequence(fetchSemanticsNode().parent) { it.parent }.any {
            it.config.contains(SemanticsActions.ScrollBy)
        }
    return if (scrollable) performScrollTo() else this
}

/**
 * The IME can cover the next action after text input. Closing it does not
 * change the assertion that follows; it only makes the control reachable.
 */
fun ComposeContentTestRule.closeKeyboardForAction() {
    Espresso.closeSoftKeyboard()
    waitForIdle()
}
