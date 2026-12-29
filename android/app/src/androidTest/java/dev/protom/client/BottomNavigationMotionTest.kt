package dev.protom.client

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import dev.protom.client.state.AppSection
import dev.protom.client.state.ClientUiState
import dev.protom.client.state.SessionState
import dev.protom.client.ui.LocalPmReducedMotion
import dev.protom.client.ui.PmBottomNavigationBar
import dev.protom.client.ui.PmConnectKey
import dev.protom.client.ui.PmDisclosure
import dev.protom.client.ui.PmPrimaryScene
import dev.protom.client.ui.ProtomTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class BottomNavigationMotionTest {
    @get:Rule val compose = createComposeRule()

    @Test fun oneHeldFingerChangesPagesBeforeReleaseAndCanReverseDirection() {
        val changes = mutableListOf<AppSection>()
        var section by mutableStateOf(AppSection.OVERVIEW)
        compose.setContent {
            ProtomTheme {
                CompositionLocalProvider(LocalLayoutDirection provides LayoutDirection.Ltr) {
                    Box(Modifier.width(330.dp)) {
                        PmBottomNavigationBar(section) { section = it; changes.add(it) }
                    }
                }
            }
        }
        val track = compose.onNodeWithTag("nav_tab_track")
        track.performTouchInput {
            down(Offset(width * 0.14f, height * 0.35f))
            moveTo(Offset(width * 0.23f, height * 0.35f))
            moveTo(Offset(width * 0.50f, height * 0.35f))
        }
        compose.onNodeWithTag("nav_tab_rules").assertIsSelected()
        track.performTouchInput { moveTo(Offset(width * 0.86f, height * 0.35f)) }
        compose.onNodeWithTag("nav_tab_more").assertIsSelected()
        track.performTouchInput {
            moveTo(Offset(width * 0.76f, height * 0.35f))
            moveTo(Offset(width * 0.50f, height * 0.35f))
            up()
        }
        compose.onNodeWithTag("nav_tab_rules").assertIsSelected()
        compose.runOnIdle { assertEquals(listOf(AppSection.RULES, AppSection.MORE, AppSection.RULES), changes) }
        compose.onNodeWithTag("nav_tab_overview").assertHasClickAction().performClick().assertIsSelected()
    }

    @Test fun quickScrubReversalKeepsOneSceneAndDoesNotMountTheAbandonedDestination() {
        var section by mutableStateOf(AppSection.OVERVIEW)
        val mounts = mutableListOf<AppSection>()
        compose.setContent {
            ProtomTheme {
                CompositionLocalProvider(LocalPmReducedMotion provides false) {
                    PmPrimaryScene(ClientUiState(activeSection = section), scrubbing = true) { scene ->
                        DisposableEffect(scene.activeSection) {
                            mounts.add(scene.activeSection)
                            onDispose { }
                        }
                        Box(Modifier.size(40.dp).testTag("primary_${scene.activeSection.name}"))
                    }
                }
            }
        }
        compose.mainClock.autoAdvance = false
        compose.runOnIdle { section = AppSection.RULES }
        compose.mainClock.advanceTimeByFrame()
        compose.onNodeWithTag("primary_OVERVIEW").assertExists()
        compose.onNodeWithTag("primary_RULES").assertDoesNotExist()
        compose.runOnIdle { section = AppSection.OVERVIEW }
        compose.mainClock.advanceTimeBy(250)
        compose.runOnIdle { assertEquals(listOf(AppSection.OVERVIEW), mounts) }

        compose.runOnIdle { section = AppSection.MORE }
        compose.mainClock.advanceTimeBy(125)
        compose.onNodeWithTag("primary_MORE").assertExists()
        compose.onNodeWithTag("primary_OVERVIEW").assertDoesNotExist()
        compose.runOnIdle { assertEquals(listOf(AppSection.OVERVIEW, AppSection.MORE), mounts) }
    }

    @Test fun stationaryFingerStillTapsAndNestedScreensSelectMoreInRtl() {
        var section by mutableStateOf(AppSection.PROFILES)
        compose.setContent {
            ProtomTheme {
                CompositionLocalProvider(LocalLayoutDirection provides LayoutDirection.Rtl) {
                    Box(Modifier.width(330.dp)) { PmBottomNavigationBar(section) { section = it } }
                }
            }
        }
        compose.onNodeWithTag("nav_tab_more").assertIsSelected()
        compose.onNodeWithTag("nav_tab_track").performTouchInput {
            val p = Offset(width * 0.86f, height * 0.35f)
            down(p); up()
        }
        compose.onNodeWithTag("nav_tab_overview").assertIsSelected()
    }

    @Test fun connectFootprintIsStableAndStoppingCannotBeActivated() {
        var state by mutableStateOf(SessionState.IDLE)
        var calls = 0
        compose.setContent {
            ProtomTheme {
                PmConnectKey(state, hasProfile = true, onClick = { calls++ }, modifier = Modifier.testTag("connect"))
            }
        }
        val key = compose.onNodeWithTag("connect")
        val initial = key.fetchSemanticsNode().boundsInRoot
        for (next in listOf(SessionState.STARTING, SessionState.RUNNING, SessionState.STOPPING, SessionState.IDLE)) {
            compose.runOnIdle { state = next }
            compose.waitForIdle()
            assertEquals(initial, key.fetchSemanticsNode().boundsInRoot)
            if (next == SessionState.STOPPING) key.assertIsNotEnabled() else key.performClick()
        }
        compose.runOnIdle { assertEquals(3, calls) }
    }

    @Test fun reducedMotionImmediatelyAddsAndDisposesLargeBody() {
        var expanded by mutableStateOf(false)
        compose.setContent {
            ProtomTheme {
                CompositionLocalProvider(LocalPmReducedMotion provides true) {
                    PmDisclosure(expanded) { Box(Modifier.height(240.dp).testTag("detail")) }
                }
            }
        }
        compose.onAllNodesWithTag("detail").assertCountEquals(0)
        compose.runOnIdle { expanded = true }
        compose.onAllNodesWithTag("detail").assertCountEquals(1)
        compose.runOnIdle { expanded = false }
        compose.onAllNodesWithTag("detail").assertCountEquals(0)
    }
}
