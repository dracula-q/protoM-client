package dev.protom.client.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.sin

class MascotEngineTest {

    private fun loadRigOrFallback(): MascotCompiledRig {
        val candidates = listOf(
            File("src/main/assets/mascot/rig.json"),
            File("app/src/main/assets/mascot/rig.json"),
            File("android/app/src/main/assets/mascot/rig.json"),
        )
        val rigFile = candidates.firstOrNull { it.isFile }
        val spec = if (rigFile != null) {
            MascotRigSpec.parseJson(rigFile.readText(Charsets.UTF_8))
        } else {
            MascotRigSpec.fallbackProcedural()
        }
        return MascotCompiledRig(spec)
    }

    @Test
    fun rigHierarchyJointLimitsAndZOrderValid() {
        val rig = loadRigOrFallback()
        val required = listOf(
            "root", "pelvis", "torso", "neck", "head",
            "hood", "face", "eye_l", "eye_r", "bangs", "hair_l", "hair_r",
            "collar", "cloak_back", "cloak_body", "cloak_hem",
            "shoulder_l", "elbow_l", "hand_l", "shoulder_r", "elbow_r", "hand_r",
            "hip_l", "knee_l", "foot_l", "hip_r", "knee_r", "foot_r",
            "globe", "globe_ring_1", "globe_ring_2",
        )
        for (id in required) {
            assertTrue("Missing bone $id", rig.boneIndex.containsKey(id))
        }
        assertTrue("ScarfL nodes ${rig.scarfLIndices.size} must be 5..8", rig.scarfLIndices.size in 5..8)
        assertTrue("ScarfR nodes ${rig.scarfRIndices.size} must be 5..8", rig.scarfRIndices.size in 5..8)

        val engine = MascotEngine(rig)
        var t = 10.0
        for (dbg in listOf(
            "intro", "globe", "connecting", "brake", "happy", "lag", "error",
            "yawn", "sit", "rest", "sleep", "curled_sleep", "wake", "hang", "peek",
            "peek_bottom", "peek_side", "peek_top", "drag",
            "pouf_sit", "plop", "mug", "headpat", "poke", "hide_hood", "knock", "wipe", "search",
        )) {
            assertTrue(engine.triggerDebugState(dbg, t))
            repeat(25) {
                t += 0.016
                engine.step(t)
                for (i in rig.spec.bones.indices) {
                    val bs = rig.spec.bones[i]
                    val deg = bs.rotationDeg + engine.currPose.bones[i].rotRad * (180.0 / Math.PI).toFloat()
                    assertTrue(
                        "Bone ${bs.id} in $dbg angle $deg outside [${bs.minAngleDeg}, ${bs.maxAngleDeg}]",
                        deg >= bs.minAngleDeg - 0.5f && deg <= bs.maxAngleDeg + 0.5f,
                    )
                }
            }
        }
    }

    @Test
    fun continuousEyeGazeLayeredLagEllipticalClampAndRelease() {
        val engine = MascotEngine(loadRigOrFallback())
        engine.setWorkspace(MascotRect(0f, 0f, 1080f, 2200f), MascotRect(880f, 80f, 1040f, 240f), 160f)
        var t = 1.0
        engine.step(t)

        // Far pointer -> layered follow lag: |eye| > |head| > |torso| at ~48ms.
        engine.onPointerMove(120f, 1800f, t)
        var snap = engine.step(t)
        repeat(3) {
            t += 0.016
            snap = engine.step(t)
        }
        val eyeM = hypot(snap.eyeGazeX, snap.eyeGazeY)
        val headM = hypot(snap.headGazeX, snap.headGazeY)
        val torsoM = hypot(snap.torsoGazeX, snap.torsoGazeY)
        assertTrue("Expected |eye| > |head| > |torso|, got $eyeM / $headM / $torsoM", eyeM > headM && headM > torsoM && eyeM > 0.15f)

        // Figure-8 continuous sweep: zero sector snapping and strict elliptical clamp.
        var prevX = 0f; var prevY = 0f; var hasPrev = false
        for (i in 0 until 120) {
            val a = i * 2.0 * Math.PI / 60.0
            t += 0.016
            engine.onPointerMove((540 + 440 * cos(a)).toFloat(), (1100 + 700 * sin(a * 2.0)).toFloat(), t)
            val s = engine.step(t)
            assertTrue("Eye escaped ellipse", hypot(s.eyeGazeX, s.eyeGazeY) <= 1.005f)
            if (hasPrev) {
                assertTrue("Sector snap detected", hypot(s.eyeGazeX - prevX, s.eyeGazeY - prevY) < 0.25f)
            }
            prevX = s.eyeGazeX; prevY = s.eyeGazeY; hasPrev = true
        }

        // Release outside window -> smooth return to neutral.
        engine.autonomousFreq = "never"
        engine.onPointerLeave()
        repeat(45) { t += 0.016; snap = engine.step(t) }
        assertTrue("Gaze did not release smoothly", hypot(snap.eyeGazeX, snap.eyeGazeY) < 0.08f)
    }

    @Test
    fun fpsIndependence30_60_120AndIntermediateFramesAndPauseClamp() {
        fun simAt(fps: Int): Pair<MascotSnapshot, MascotVec2> {
            val e = MascotEngine(loadRigOrFallback())
            e.setWorkspace(MascotRect(0f, 0f, 1080f, 2000f), MascotRect(880f, 80f, 1040f, 240f), 160f)
            var t = 10.0
            e.step(t)
            e.setVpnState(MascotVpnState.CONNECTING, t)
            e.onPointerMove(180f, 1200f, t)
            val dt = 1.0 / fps
            var s = e.step(t)
            repeat(fps) {
                t += dt
                s = e.step(t)
            }
            return s to e.scarfL.renderPos.last()
        }

        val (s30, tip30) = simAt(30)
        val (s60, tip60) = simAt(60)
        val (s120, tip120) = simAt(120)
        assertTrue("Eye gaze FPS drift", abs(s30.eyeGazeX - s120.eyeGazeX) < 0.03f && abs(s60.eyeGazeX - s120.eyeGazeX) < 0.02f)
        assertTrue("Scarf FPS drift", hypot(tip30.x - tip120.x, tip30.y - tip120.y) < 6f && hypot(tip60.x - tip120.x, tip60.y - tip120.y) < 4f)

        // Intermediate frames at 16/50/100/200ms + pause catch-up clamp (+30s single jump).
        val e = MascotEngine(loadRigOrFallback())
        var t = 5.0
        e.step(t)
        e.setVpnState(MascotVpnState.CONNECTING, t)
        val torsoIdx = e.rig.idxTorso
        val rotAt = ArrayList<Float>()
        for (ms in listOf(16, 50, 100, 200)) {
            val target = 5.0 + ms / 1000.0
            while (t < target) {
                t = minOf(target, t + 0.016)
                e.step(t)
            }
            rotAt.add(e.currPose.bones[torsoIdx].rotRad)
        }
        assertTrue("Intermediate bone pose must progress smoothly", rotAt[0] != rotAt[3])

        val beforeSteps = e.physicsSteps
        e.step(t + 30.0)
        assertTrue("Pause catch-up must cap substeps", (e.physicsSteps - beforeSteps) <= MASCOT_MAX_SUBSTEPS)
    }

    @Test
    fun ikPanelMoveAndVanishReleaseAlphaHitTestAndZeroTimers() {
        val e = MascotEngine(loadRigOrFallback())
        val safe = MascotRect(0f, 0f, 1080f, 2000f)
        val home = MascotRect(880f, 80f, 1040f, 240f)
        val panel = MascotRect(120f, 600f, 960f, 1050f)
        e.setWorkspace(safe, home, 160f, panels = listOf(panel))
        var t = 1.0
        e.step(t)

        assertTrue(e.triggerDebugState("hang", t))
        repeat(110) { t += 0.016; e.step(t) }
        assertEquals(MascotBehavior.WALK_HANG_PULL_UP, e.currBehavior)
        val yBefore = e.posY

        // Move panel down +80px -> mascot follows!
        e.setWorkspace(safe, home, 160f, panels = listOf(MascotRect(120f, 680f, 960f, 1130f)))
        repeat(4) { t += 0.016; e.step(t) }
        assertTrue("Mascot must track moving panel", e.posY > yBefore + 50f)

        // Remove panel -> smooth release into return flight!
        e.setWorkspace(safe, home, 160f, panels = emptyList())
        var released = false
        repeat(25) {
            t += 0.016; e.step(t)
            if (e.currBehavior == MascotBehavior.WALK_FLY) released = true
        }
        assertTrue("Expected smooth release when panel anchor vanishes", released)

        // Alpha silhouette hit-test: solid center hits, transparent corner & outside miss!
        e.resetPosition(t)
        repeat(30) { t += 0.016; e.step(t) }
        assertTrue("Solid center must hit", e.hitTest(home.minX + 80f, home.minY + 80f))
        assertFalse("Transparent corner must pass through", e.hitTest(home.minX + 1f, home.minY + 1f))
        assertFalse("Outside box must pass through", e.hitTest(10f, 10f))

        // Zero frame loop guarantees: Background, ReducedMotion, Disabled!
        e.setBackground(true)
        assertFalse(e.step(t + 0.016).animating)
        e.setBackground(false)

        e.reducedMotion = true
        assertFalse(e.step(t + 0.032).animating)
        e.reducedMotion = false

        e.enabled = false
        assertFalse(e.step(t + 0.048).animating)
    }

    @Test
    fun straightLegsSeatedHeadNoArmWaveAndCatmullRomSmoothness() {
        val rig = loadRigOrFallback()
        val e = MascotEngine(rig)
        e.setWorkspace(MascotRect(0f, 0f, 1080f, 2000f), MascotRect(880f, 80f, 1040f, 240f), 160f)
        var t = 2.0
        e.step(t)

        // Move pointer right next to mascot: shoulders must stay calm (< 14 deg), head must NOT slide off neck, legs straight!
        repeat(80) { i ->
            t += 0.016
            e.onPointerMove(840f + (i % 15), 160f, t)
            e.step(t)
        }
        val shL = abs(e.currPose.bones[rig.idxShoulderL].rotRad) * (180.0 / Math.PI).toFloat()
        val shR = abs(e.currPose.bones[rig.idxShoulderR].rotRad) * (180.0 / Math.PI).toFloat()
        assertTrue("Arms waved near cursor! shL=$shL shR=$shR", shL <= 14f && shR <= 14f)
        assertTrue("Head slid off neck socket!", abs(e.currPose.bones[rig.idxHead].dx) < 0.1f && abs(e.currPose.bones[rig.idxHead].dy) <= 3f)
        val hipL = abs(rig.spec.bones[rig.idxHipL].rotationDeg + e.currPose.bones[rig.idxHipL].rotRad * (180.0 / Math.PI).toFloat())
        val kneeL = abs(rig.spec.bones[rig.idxKneeL].rotationDeg + e.currPose.bones[rig.idxKneeL].rotRad * (180.0 / Math.PI).toFloat())
        val hipR = abs(rig.spec.bones[rig.idxHipR].rotationDeg + e.currPose.bones[rig.idxHipR].rotRad * (180.0 / Math.PI).toFloat())
        val kneeR = abs(rig.spec.bones[rig.idxKneeR].rotationDeg + e.currPose.bones[rig.idxKneeR].rotRad * (180.0 / Math.PI).toFloat())
        assertTrue("Standing legs crooked: $hipL/$kneeL/$hipR/$kneeR", hipL <= 4f && kneeL <= 4f && hipR <= 4f && kneeR <= 4f)

        // Verify Catmull-Rom scarf spline subdivision produces 25 smooth points from 7 nodes.
        val out = ArrayList<MascotVec2>(32)
        subdivideCatmullRom(e.scarfL.renderPos, 4, out)
        assertEquals((e.scarfL.nodeCount - 1) * 4 + 1, out.size)
    }

    @Test
    fun poufClickFreeDragAutonomousOftenAndElevenBehaviors() {
        val e = MascotEngine(loadRigOrFallback())
        val safe = MascotRect(0f, 0f, 1080f, 2000f)
        val home = MascotRect(880f, 80f, 1040f, 240f)
        val avoid = MascotRect(200f, 300f, 600f, 480f)
        e.setWorkspace(safe, home, 160f, panels = listOf(MascotRect(100f, 700f, 980f, 1200f)), avoid = listOf(avoid))
        var t = 1.0
        e.step(t)

        // 1. Pouf click -> plop -> pouf_sit; drag lifts cleanly off pouf and CAN enter avoid rect freely!
        val pb = e.poufBox()
        assertTrue("Pouf center must hit", e.hitTestPouf((pb.minX + pb.maxX) * 0.5f, (pb.minY + pb.maxY) * 0.5f))
        assertTrue("onPoufClick should succeed in header", e.onPoufClick(t))
        assertEquals(MascotBehavior.PLOP_POUF, e.currBehavior)
        repeat(100) { t += 0.016; e.step(t) }
        assertEquals(MascotBehavior.POUF_SIT, e.currBehavior)

        assertTrue(e.beginDrag(home.minX + 80f, home.minY + 80f, t))
        val dragged = e.updateDrag(350f, 360f, t + 0.032)
        val dragRect = MascotRect(dragged.x, dragged.y, dragged.x + 160f, dragged.y + 160f)
        assertTrue("Free drag must be allowed over avoid rect inside safeBounds", dragRect.intersects(avoid))
        e.cancelDrag(t + 0.064)
        repeat(30) { t += 0.016; e.step(t) }

        // 2. Headpat back-and-forth hood stroking -> HEADPAT + sparkleAlpha > 0.3!
        val strokeXs = floatArrayOf(home.minX + 35f, home.minX + 125f, home.minX + 40f, home.minX + 120f, home.minX + 45f, home.minX + 115f)
        for (x in strokeXs) {
            t += 0.07
            e.onPointerMove(x, home.minY + 40f, t)
            e.step(t)
        }
        assertEquals(MascotBehavior.HEADPAT, e.currBehavior)
        repeat(20) { t += 0.016; e.step(t) }
        assertTrue("Expected headpat sparkles > 0.3", e.currPose.sparkleAlpha > 0.3f)

        // 3. Privacy mode -> HIDE_HOOD + inward scarf wrap!
        e.setPrivacyMode(true, t)
        repeat(25) { t += 0.016; e.step(t) }
        assertEquals(MascotBehavior.HIDE_HOOD, e.currBehavior)
        assertTrue("Expected wrapScarfInward >= 0.5", e.currPose.wrapScarfInward >= 0.5f)
        e.setPrivacyMode(false, t)

        // 4. Server search -> SERVER_SEARCH + loupeAlpha!
        e.setServerSearchActive(true, t)
        repeat(25) { t += 0.016; e.step(t) }
        assertEquals(MascotBehavior.SERVER_SEARCH, e.currBehavior)
        assertTrue("Expected loupeAlpha >= 0.5", e.currPose.loupeAlpha >= 0.5f)
        e.setServerSearchActive(false, t)

        // 5. Screen knock & wipe!
        e.triggerScreenKnock(t)
        var maxKnock = 0f
        repeat(55) { t += 0.016; e.step(t); if (e.currPose.knockAlpha > maxKnock) maxKnock = e.currPose.knockAlpha }
        assertEquals(MascotBehavior.SCREEN_KNOCK, e.currBehavior)
        assertTrue("Expected knockAlpha > 0.3", maxKnock > 0.3f)

        e.triggerScreenWipe(t)
        repeat(25) { t += 0.016; e.step(t) }
        assertEquals(MascotBehavior.SCREEN_WIPE, e.currBehavior)
        assertTrue("Expected wipeAlpha >= 0.5", e.currPose.wipeAlpha >= 0.5f)

        // 6. Switching autonomousFreq never -> often triggers within 21s even while pointer moves!
        val e2 = MascotEngine(loadRigOrFallback())
        e2.setWorkspace(safe, home, 160f, panels = listOf(MascotRect(100f, 700f, 980f, 1200f)))
        var t2 = 1.0
        e2.setAutonomousFrequency("never", t2)
        e2.step(t2)
        e2.setAutonomousFrequency("often", t2)
        var triggered = false
        repeat(420) { step ->
            t2 += 0.05
            if (step % 10 == 0) e2.onPointerMove(300f + (step % 60), 900f, t2)
            e2.step(t2)
            if (e2.currBehavior != MascotBehavior.IDLE) triggered = true
        }
        assertTrue("Autonomous 'often' failed to trigger within 21s while pointer moved", triggered)
    }
}
