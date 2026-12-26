package dev.protom.client.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas as AndroidCanvas
import android.graphics.Color as AndroidColor
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Path
import android.os.PowerManager
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import dev.protom.client.R
import dev.protom.client.state.SessionState
import kotlinx.coroutines.isActive
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.math.sin

/**
 * Decodes `assets/mascot/rig.json` + `assets/mascot/atlas.png` ONCE per process outside frame draw,
 * pre-cropping premultiplied ARGB_8888 part bitmaps, light-theme `#856B52` warm-outlined bitmaps,
 * and straight-alpha hit-test masks.
 */
class MascotAtlasCache private constructor(
    val rig: MascotCompiledRig,
    val darkBitmaps: Array<Bitmap>,
    val lightBitmaps: Array<Bitmap>,
    val lightPads: IntArray,
    private val alphaMasks: Array<ByteArray>,
    val fromAtlas: Boolean,
) : MascotAlphaSampler {

    override fun alphaAt(partIndex: Int, px: Int, py: Int): Int {
        if (partIndex !in alphaMasks.indices) return 0
        val p = rig.sortedParts[partIndex]
        if (px < 0 || px >= p.rectW || py < 0 || py >= p.rectH) return 0
        return alphaMasks[partIndex][py * p.rectW + px].toInt() and 0xFF
    }

    companion object {
        @Volatile
        private var cached: MascotAtlasCache? = null

        fun loadOrCached(context: Context): MascotAtlasCache {
            cached?.let { return it }
            synchronized(this) {
                cached?.let { return it }
                val built = loadFromAssets(context.applicationContext) ?: buildFallback()
                cached = built
                return built
            }
        }

        private fun loadFromAssets(context: Context): MascotAtlasCache? = runCatching {
            val am = context.assets
            val rigText = am.open("mascot/rig.json").bufferedReader(Charsets.UTF_8).use { it.readText() }
            val spec = MascotRigSpec.parseJson(rigText)
            val rig = MascotCompiledRig(spec)
            val opts = BitmapFactory.Options().apply {
                inPreferredConfig = Bitmap.Config.ARGB_8888
                inPremultiplied = false // decode straight alpha for lossless hit-test & outline dilation
                inScaled = false
            }
            val atlasRaw = am.open("mascot/${spec.atlas}").use { BitmapFactory.decodeStream(it, null, opts) }
                ?: return null
            compileBitmaps(rig, atlasRaw, fromAtlas = true).also { atlasRaw.recycle() }
        }.getOrNull()

        private fun buildFallback(): MascotAtlasCache {
            val rig = MascotCompiledRig(MascotRigSpec.fallbackProcedural())
            val bmp = Bitmap.createBitmap(rig.spec.atlasWidth, rig.spec.atlasHeight, Bitmap.Config.ARGB_8888)
            val c = AndroidCanvas(bmp)
            val p = Paint(Paint.ANTI_ALIAS_FLAG)
            for (part in rig.sortedParts) {
                p.color = when {
                    part.id.contains("face") -> 0xFF161312.toInt()
                    part.id.contains("eye") -> 0xFFFFE6AE.toInt()
                    part.id.contains("scarf") -> 0xFFC85A22.toInt()
                    else -> 0xFFF5ECDC.toInt()
                }
                c.drawOval(
                    part.rectX.toFloat() + 4f,
                    part.rectY.toFloat() + 4f,
                    (part.rectX + part.rectW).toFloat() - 4f,
                    (part.rectY + part.rectH).toFloat() - 4f,
                    p,
                )
            }
            return compileBitmaps(rig, bmp, fromAtlas = false).also { bmp.recycle() }
        }

        private fun compileBitmaps(rig: MascotCompiledRig, atlasStraight: Bitmap, fromAtlas: Boolean): MascotAtlasCache {
            val outlineColor = parseHexColor(rig.spec.lightOutlineColor, 0xFF856B52.toInt())
            val count = rig.sortedParts.size
            val darkArr = ArrayList<Bitmap>(count)
            val lightArr = ArrayList<Bitmap>(count)
            val pads = IntArray(count)
            val masks = ArrayList<ByteArray>(count)

            for (idx in rig.sortedParts.indices) {
                val part = rig.sortedParts[idx]
                val w = part.rectW
                val h = part.rectH
                val pixels = IntArray(w * h)
                atlasStraight.getPixels(pixels, 0, w, part.rectX, part.rectY, w, h)

                val mask = ByteArray(w * h)
                val premulDark = IntArray(w * h)
                for (i in pixels.indices) {
                    val px = pixels[i]
                    val a = (px ushr 24) and 0xFF
                    mask[i] = a.toByte()
                    premulDark[i] = premultiplyArgb(px)
                }

                val darkBmp = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888).apply {
                    isPremultiplied = true
                    setPixels(premulDark, 0, w, 0, 0, w, h)
                }

                val lightBmp = if (part.outline) {
                    val maxSc = max(kotlin.math.abs(part.scaleX), kotlin.math.abs(part.scaleY)).coerceAtLeast(0.2f)
                    val rad = (2.0f / maxSc).roundToInt().coerceIn(2, 5)
                    pads[idx] = rad
                    val outlined = applyWarmOutlinePremulRadius(pixels, w, h, outlineColor, rad)
                    val dw = w + 2 * rad
                    val dh = h + 2 * rad
                    Bitmap.createBitmap(dw, dh, Bitmap.Config.ARGB_8888).apply {
                        isPremultiplied = true
                        setPixels(outlined, 0, dw, 0, 0, dw, dh)
                    }
                } else {
                    darkBmp
                }

                darkArr.add(darkBmp)
                lightArr.add(lightBmp)
                masks.add(mask)
            }

            return MascotAtlasCache(
                rig = rig,
                darkBitmaps = darkArr.toTypedArray(),
                lightBitmaps = lightArr.toTypedArray(),
                lightPads = pads,
                alphaMasks = masks.toTypedArray(),
                fromAtlas = fromAtlas,
            )
        }

        private fun premultiplyArgb(px: Int): Int {
            val a = (px ushr 24) and 0xFF
            if (a == 0) return 0
            if (a == 255) return px
            val r = (((px ushr 16) and 0xFF) * a + 127) / 255
            val g = (((px ushr 8) and 0xFF) * a + 127) / 255
            val b = ((px and 0xFF) * a + 127) / 255
            return (a shl 24) or (r shl 16) or (g shl 8) or b
        }

        private fun applyWarmOutlinePremulRadius(srcStraight: IntArray, w: Int, h: Int, outlineCol: Int, rad: Int): IntArray {
            val dw = w + 2 * rad
            val dh = h + 2 * rad
            val out = IntArray(dw * dh)
            val oR = (outlineCol ushr 16) and 0xFF
            val oG = (outlineCol ushr 8) and 0xFF
            val oB = outlineCol and 0xFF
            val oA = ((outlineCol ushr 24) and 0xFF) / 255f
            if (oA <= 0f) {
                for (y in 0 until h) {
                    for (x in 0 until w) out[(y + rad) * dw + (x + rad)] = premultiplyArgb(srcStraight[y * w + x])
                }
                return out
            }
            val tapDx = ArrayList<Int>()
            val tapDy = ArrayList<Int>()
            val tapW = ArrayList<Float>()
            val rf = rad + 0.35f
            for (dy in -rad..rad) {
                for (dx in -rad..rad) {
                    val d = hypot(dx.toFloat(), dy.toFloat())
                    if (d <= rf) {
                        tapDx.add(dx); tapDy.add(dy)
                        tapW.add(if (d > rad - 0.65f) max(0f, rf - d) else 1f)
                    }
                }
            }
            fun alphaAt(sx: Int, sy: Int): Int =
                if (sx < 0 || sx >= w || sy < 0 || sy >= h) 0 else (srcStraight[sy * w + sx] ushr 24) and 0xFF

            for (y in 0 until dh) {
                val sy = y - rad
                val dRow = y * dw
                for (x in 0 until dw) {
                    val sx = x - rad
                    val px = if (sx in 0 until w && sy in 0 until h) srcStraight[sy * w + sx] else 0
                    val sa = (px ushr 24) and 0xFF
                    if (sa == 255) {
                        out[dRow + x] = px
                        continue
                    }
                    var maxDil = sa.toFloat()
                    for (k in tapDx.indices) {
                        val a = alphaAt(sx + tapDx[k], sy + tapDy[k])
                        if (a > 0) {
                            val v = a * tapW[k]
                            if (v > maxDil) {
                                maxDil = v
                                if (maxDil >= 254.9f) break
                            }
                        }
                    }
                    val oa = (maxDil / 255f) * oA
                    if (oa <= 1e-4f && sa == 0) continue
                    if (sa == 0) {
                        val ia = (oa * 255f).roundToInt().coerceIn(0, 255)
                        out[dRow + x] = premultiplyArgb((ia shl 24) or (oR shl 16) or (oG shl 8) or oB)
                        continue
                    }
                    val fa = sa / 255f
                    val combA = fa + oa * (1f - fa)
                    if (combA <= 1e-5f) continue
                    val bg = oa * (1f - fa)
                    val sr = (px ushr 16) and 0xFF
                    val sg = (px ushr 8) and 0xFF
                    val sb = px and 0xFF
                    val r = ((sr * fa + oR * bg) / combA).roundToInt().coerceIn(0, 255)
                    val g = ((sg * fa + oG * bg) / combA).roundToInt().coerceIn(0, 255)
                    val b = ((sb * fa + oB * bg) / combA).roundToInt().coerceIn(0, 255)
                    val ia = (combA * 255f).roundToInt().coerceIn(0, 255)
                    out[dRow + x] = premultiplyArgb((ia shl 24) or (r shl 16) or (g shl 8) or b)
                }
            }
            return out
        }

        private fun parseHexColor(hex: String, fallback: Int): Int = runCatching {
            AndroidColor.parseColor(hex)
        }.getOrDefault(fallback)
    }
}

private fun SessionState.toMascotVpnState(killSwitchActive: Boolean): MascotVpnState = when {
    killSwitchActive -> MascotVpnState.FAILED
    this == SessionState.FAILED -> MascotVpnState.FAILED
    this == SessionState.STARTING -> MascotVpnState.CONNECTING
    this == SessionState.STOPPING -> MascotVpnState.DISCONNECTING
    this == SessionState.RUNNING -> MascotVpnState.CONNECTED
    else -> MascotVpnState.IDLE
}

@Composable
private fun rememberMascotResumedAndPowerSave(): Pair<Boolean, Boolean> {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    var isResumed by remember {
        mutableStateOf(lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED))
    }
    DisposableEffect(lifecycleOwner) {
        val obs = LifecycleEventObserver { _, _ ->
            isResumed = lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)
        }
        lifecycleOwner.lifecycle.addObserver(obs)
        onDispose { lifecycleOwner.lifecycle.removeObserver(obs) }
    }
    val powerSave = remember(context, isResumed) {
        runCatching {
            val pm = context.getSystemService(Context.POWER_SERVICE) as? PowerManager
            pm?.isPowerSaveMode == true
        }.getOrDefault(false)
    }
    return isResumed to powerSave
}

/**
 * Theme-aware topographic contour backdrop behind the Overview hero header.
 */
@Composable
fun MascotTopographyBackdrop(
    size: Dp = 132.dp,
    modifier: Modifier = Modifier,
) {
    val isLight = PmColor.IsLight
    val topoRes = if (isLight) R.drawable.bg_pm_topography_light else R.drawable.bg_pm_topography
    Image(
        painter = painterResource(id = topoRes),
        contentDescription = null,
        contentScale = ContentScale.FillBounds,
        modifier = modifier
            .size(width = size + 36.dp, height = size)
            .offset(y = 6.dp),
    )
}

/**
 * Full-workspace 2D skeletal mascot overlay for OverviewScreen (A2–A5):
 *  - Monotonic `withFrameNanos` animation clock (zero frame loop when stopped/hidden/disabled/reducedMotion)
 *  - Shared rig.json + atlas.png decoded ONCE outside frame draw
 *  - Hardware-accelerated Skia Canvas + `drawBitmapMesh` ribbon deformation for both scarf tails
 *  - Continuous eye/head/torso gaze across touch & hover without stealing transparent touches
 *  - Exact alpha silhouette hit-testing (excluding faint glow)
 *  - Long-press hood drag with pendulum inertia, cancel-restore, and IME/cutout safe area
 */
@Composable
fun MascotWorkspaceOverlay(
    state: SessionState,
    killSwitchActive: Boolean,
    hasProfile: Boolean,
    enabled: Boolean = true,
    userReducedMotion: Boolean = false,
    interactive: Boolean = true,
    roamOutsideHeader: Boolean = true,
    autonomousFreq: String = "sometimes",
    savedPosX: Float = 0f,
    savedPosY: Float = 0f,
    hasCustomPos: Boolean = false,
    resetSignal: Int = 0,
    onPositionChanged: (x: Float, y: Float, hasCustomPos: Boolean) -> Unit = { _, _, _ -> },
    size: Dp = 128.dp,
    topHeaderOffset: Dp = 56.dp,
    endGutter: Dp = 12.dp,
    serverSelectActive: Boolean = false,
    trafficRxBps: Long = 0L,
    trafficTxBps: Long = 0L,
    panelAnchorsPx: List<Rect> = emptyList(),
    avoidRectsPx: List<Rect> = emptyList(),
    pointerPosPx: Offset? = null,
    profileSelectedSignal: Int = 0,
    networkEvent: String? = null,
    networkEventSeq: Int = 0,
    safeAreaPx: Rect? = null,
    imeBottomPx: Float = 0f,
    debugTrigger: String? = null,
    onTriggerConsumed: () -> Unit = {},
    privacyMode: Boolean = false,
    serverSearchActive: Boolean = false,
    screenKnockSignal: Int = 0,
    screenWipeSignal: Int = 0,
    showHomePouf: Boolean = true,
    modifier: Modifier = Modifier,
) {
    if (!enabled) return

    val context = LocalContext.current
    val colors = LocalProtomColors.current
    val density = LocalDensity.current
    val systemReduced = rememberReducedMotion()
    val (isResumed, isPowerSave) = rememberMascotResumedAndPowerSave()
    val reducedMotion = systemReduced || userReducedMotion || isPowerSave

    val atlas = remember(context) { MascotAtlasCache.loadOrCached(context) }
    val engine = remember(atlas) { MascotEngine(atlas.rig) }
    val scratch = remember { MascotDrawScratch() }

    var frameTick by remember { mutableLongStateOf(0L) }
    var activeLoop by remember { mutableStateOf(true) }

    // Synchronize config & reactive signals into engine cleanly without resetting phase/velocity.
    LaunchedEffect(
        enabled, reducedMotion, interactive, roamOutsideHeader, autonomousFreq, hasProfile, isResumed
    ) {
        val nowSec = System.nanoTime() / 1_000_000_000.0
        engine.enabled = enabled
        engine.reducedMotion = reducedMotion
        engine.interactive = interactive
        engine.roamOutsideHeader = roamOutsideHeader
        engine.setAutonomousFrequency(autonomousFreq, nowSec)
        engine.hasProfile = hasProfile
        engine.setBackground(!isResumed)
        engine.triggerEntrance(nowSec)
        val snap = engine.step(nowSec)
        activeLoop = snap.animating
        frameTick++
    }

    LaunchedEffect(privacyMode) {
        val nowSec = System.nanoTime() / 1_000_000_000.0
        engine.setPrivacyMode(privacyMode, nowSec)
        activeLoop = !reducedMotion && isResumed
        frameTick++
    }

    LaunchedEffect(serverSearchActive) {
        val nowSec = System.nanoTime() / 1_000_000_000.0
        engine.setServerSearchActive(serverSearchActive, nowSec)
        activeLoop = !reducedMotion && isResumed
        frameTick++
    }

    LaunchedEffect(screenKnockSignal) {
        if (screenKnockSignal > 0) {
            val nowSec = System.nanoTime() / 1_000_000_000.0
            engine.triggerScreenKnock(nowSec)
            activeLoop = !reducedMotion && isResumed
            frameTick++
        }
    }

    LaunchedEffect(screenWipeSignal) {
        if (screenWipeSignal > 0) {
            val nowSec = System.nanoTime() / 1_000_000_000.0
            engine.triggerScreenWipe(nowSec)
            activeLoop = !reducedMotion && isResumed
            frameTick++
        }
    }

    LaunchedEffect(state, killSwitchActive) {
        val nowSec = System.nanoTime() / 1_000_000_000.0
        engine.setVpnState(state.toMascotVpnState(killSwitchActive), nowSec)
        activeLoop = !reducedMotion && isResumed
        frameTick++
    }

    LaunchedEffect(serverSelectActive) {
        val nowSec = System.nanoTime() / 1_000_000_000.0
        engine.setServerSelectActive(serverSelectActive, nowSec)
        activeLoop = !reducedMotion && isResumed
        frameTick++
    }

    LaunchedEffect(trafficRxBps, trafficTxBps) {
        engine.notifyTraffic(trafficRxBps, trafficTxBps)
    }

    LaunchedEffect(profileSelectedSignal) {
        if (profileSelectedSignal > 0) {
            val nowSec = System.nanoTime() / 1_000_000_000.0
            engine.onProfileSelected(nowSec)
            activeLoop = !reducedMotion && isResumed
            frameTick++
        }
    }

    LaunchedEffect(networkEventSeq) {
        if (networkEventSeq > 0 && !networkEvent.isNullOrBlank()) {
            val nowSec = System.nanoTime() / 1_000_000_000.0
            engine.onNetworkEvent(networkEvent, nowSec)
            activeLoop = !reducedMotion && isResumed
            frameTick++
        }
    }

    LaunchedEffect(pointerPosPx) {
        val nowSec = System.nanoTime() / 1_000_000_000.0
        if (pointerPosPx != null) {
            engine.onPointerMove(pointerPosPx.x, pointerPosPx.y, nowSec)
        } else {
            engine.onPointerLeave()
        }
    }

    LaunchedEffect(debugTrigger) {
        if (!debugTrigger.isNullOrBlank()) {
            val nowSec = System.nanoTime() / 1_000_000_000.0
            engine.triggerDebugState(debugTrigger, nowSec)
            activeLoop = !reducedMotion && isResumed
            frameTick++
            onTriggerConsumed()
        }
    }

    // Monotonic display frame loop: runs ONLY while enabled, resumed, non-reduced, and actively animating!
    LaunchedEffect(enabled, isResumed, reducedMotion, activeLoop) {
        if (!enabled || !isResumed || reducedMotion || !activeLoop) return@LaunchedEffect
        while (isActive) {
            val frameNs = withFrameNanos { it }
            val snap = engine.step(frameNs / 1_000_000_000.0)
            frameTick = frameNs
            if (!snap.animating) {
                activeLoop = false
                break
            }
        }
    }

    BoxWithConstraints(modifier = modifier.fillMaxSize()) {
        val areaW = with(density) { maxWidth.toPx() }
        val areaH = with(density) { maxHeight.toPx() }
        val baseSpritePx = with(density) { size.toPx() }
        val topPadPx = with(density) { topHeaderOffset.toPx() }
        val endPadPx = with(density) { endGutter.toPx() }

        // Adapt size gracefully on very compact screens or when IME keyboard reduces visible height.
        val effectiveSafe = remember(areaW, areaH, safeAreaPx, imeBottomPx) {
            val base = safeAreaPx ?: Rect(0f, 0f, areaW, areaH)
            val bot = max(base.top + 64f, min(base.bottom, areaH - max(0f, imeBottomPx)))
            MascotRect(
                minX = base.left.coerceIn(0f, areaW),
                minY = base.top.coerceIn(0f, areaH),
                maxX = base.right.coerceIn(0f, areaW),
                maxY = bot.coerceIn(0f, areaH),
            )
        }
        val spritePx = remember(baseSpritePx, effectiveSafe) {
            min(baseSpritePx, min(effectiveSafe.width, effectiveSafe.height) * 0.45f).coerceIn(64f, baseSpritePx)
        }
        val homeRect = remember(effectiveSafe, spritePx, topPadPx, endPadPx) {
            val hx = (effectiveSafe.maxX - spritePx - endPadPx).coerceIn(effectiveSafe.minX, max(effectiveSafe.minX, effectiveSafe.maxX - spritePx))
            val hy = (effectiveSafe.minY + topPadPx).coerceIn(effectiveSafe.minY, max(effectiveSafe.minY, effectiveSafe.maxY - spritePx))
            MascotRect(hx, hy, hx + spritePx, hy + spritePx)
        }

        LaunchedEffect(effectiveSafe, homeRect, spritePx, panelAnchorsPx, avoidRectsPx) {
            engine.setWorkspace(
                safe = effectiveSafe,
                home = homeRect,
                spriteSizePx = spritePx,
                panels = panelAnchorsPx.map { MascotRect(it.left, it.top, it.right, it.bottom) },
                avoid = avoidRectsPx.map { MascotRect(it.left, it.top, it.right, it.bottom) },
            )
            frameTick++
        }

        LaunchedEffect(hasCustomPos, savedPosX, savedPosY, resetSignal) {
            val nowSec = System.nanoTime() / 1_000_000_000.0
            if (resetSignal > 0) {
                engine.resetPosition(nowSec)
            } else {
                engine.setNormalizedCustomPosition(savedPosX, savedPosY, hasCustomPos)
            }
            activeLoop = !reducedMotion && isResumed
            frameTick++
        }

        val desc = stringResource(R.string.a11y_shoroh_mascot)

        // Transparent-passthrough pointer observer:
        //  1) Passive Initial-pass hover/touch gaze tracking across entire screen (NEVER consumes clicks!)
        //  2) Alpha-silhouette hit-test on down: ONLY consumes tap or long-press drag when user hits
        //     solid mascot pixels (excluding faint glow)! Transparent areas pass straight through!
        Box(
            modifier = Modifier
                .fillMaxSize()
                .semantics { contentDescription = desc }
                .then(
                    if (interactive) {
                        Modifier
                            .pointerInput(engine, atlas) {
                                awaitPointerEventScope {
                                    while (true) {
                                        val event = awaitPointerEvent(PointerEventPass.Initial)
                                        val nowSec = System.nanoTime() / 1_000_000_000.0
                                        when (event.type) {
                                            PointerEventType.Move, PointerEventType.Enter, PointerEventType.Press -> {
                                                val p = event.changes.firstOrNull()?.position
                                                if (p != null) {
                                                    engine.onPointerMove(p.x, p.y, nowSec)
                                                }
                                            }
                                            PointerEventType.Exit -> engine.onPointerLeave()
                                            else -> Unit
                                        }
                                    }
                                }
                            }
                            .pointerInput(engine, atlas, roamOutsideHeader, reducedMotion, isResumed, showHomePouf) {
                                awaitEachGesture {
                                    val down = awaitFirstDown(requireUnconsumed = false)
                                    val hitMascot = engine.hitTest(down.position.x, down.position.y, atlas)
                                    val hitPouf = !hitMascot && showHomePouf && engine.hitTestPouf(down.position.x, down.position.y)
                                    if (!hitMascot && !hitPouf) {
                                        // Transparent area: do NOT consume! Let buttons/scroll underneath work!
                                        return@awaitEachGesture
                                    }
                                    down.consume()
                                    val downTimeNs = System.nanoTime()
                                    val downPos = down.position
                                    var dragging = false
                                    val longPressNs = viewConfiguration.longPressTimeoutMillis * 1_000_000L
                                    val slop = viewConfiguration.touchSlop

                                    while (true) {
                                        val ev = awaitPointerEvent()
                                        val change = ev.changes.firstOrNull { it.id == down.id } ?: break
                                        val nowNs = System.nanoTime()
                                        val nowSec = nowNs / 1_000_000_000.0

                                        if (!change.pressed) {
                                            if (dragging) {
                                                engine.endDrag(nowSec)
                                                val (nx, ny) = engine.normalizedCustomPosition()
                                                onPositionChanged(nx, ny, engine.hasCustomPos)
                                            } else if (hitPouf) {
                                                engine.onPoufClick(nowSec)
                                            } else {
                                                engine.onClick(nowSec)
                                            }
                                            activeLoop = !reducedMotion && isResumed
                                            frameTick++
                                            break
                                        }

                                        if (change.isConsumed) {
                                            if (dragging) engine.cancelDrag(nowSec)
                                            break
                                        }

                                        val moved = hypot(
                                            change.position.x - downPos.x,
                                            change.position.y - downPos.y,
                                        )
                                        if (hitMascot && !dragging && roamOutsideHeader && (nowNs - downTimeNs >= longPressNs || moved > slop * 2.2f)) {
                                            if (engine.beginDrag(change.position.x, change.position.y, nowSec)) {
                                                dragging = true
                                                activeLoop = !reducedMotion && isResumed
                                            }
                                        }
                                        if (dragging) {
                                            change.consume()
                                            engine.updateDrag(change.position.x, change.position.y, nowSec)
                                            frameTick++
                                        }
                                    }
                                }
                            }
                    } else {
                        Modifier
                    }
                )
        ) {
            Canvas(modifier = Modifier.fillMaxSize()) {
                // Read frameTick so Compose redraws on monotonic frame updates.
                val unusedTick = frameTick
                if (unusedTick < 0L) return@Canvas
                drawIntoCanvas { canvas ->
                    if (showHomePouf) {
                        drawAndroidPouf(
                            canvas = canvas.nativeCanvas,
                            atlas = atlas,
                            boxX = homeRect.minX,
                            boxY = homeRect.minY,
                            boxSizePx = spritePx,
                            lightTheme = colors.isLight,
                            squish = engine.poufSquish,
                            scratch = scratch,
                        )
                    }
                    drawMascotToAndroidCanvas(
                        canvas = canvas.nativeCanvas,
                        engine = engine,
                        atlas = atlas,
                        boxX = engine.posX,
                        boxY = engine.posY,
                        boxSizePx = spritePx,
                        lightTheme = colors.isLight,
                        scratch = scratch,
                    )
                }
            }
        }
    }
}

/**
 * Compact preview composable (e.g. Settings -> Mascot card) using an isolated upright preview engine.
 */
@Composable
fun MascotHeaderPreview(
    state: SessionState,
    killSwitchActive: Boolean,
    hasProfile: Boolean,
    enabled: Boolean = true,
    userReducedMotion: Boolean = false,
    interactive: Boolean = true,
    size: Dp = 148.dp,
    modifier: Modifier = Modifier,
) {
    if (!enabled) return
    Box(modifier = modifier.size(width = size + 36.dp, height = size)) {
        MascotTopographyBackdrop(size = size, modifier = Modifier.fillMaxSize())
        MascotWorkspaceOverlay(
            state = state,
            killSwitchActive = killSwitchActive,
            hasProfile = hasProfile,
            enabled = enabled,
            userReducedMotion = userReducedMotion,
            interactive = interactive,
            roamOutsideHeader = false,
            autonomousFreq = "never",
            showHomePouf = true,
            size = size,
            topHeaderOffset = 0.dp,
            endGutter = 18.dp,
            modifier = Modifier.fillMaxSize(),
        )
    }
}

private class MascotDrawScratch {
    val paint = Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG)
    val glowPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        style = Paint.Style.FILL
    }
    val lidPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = 0xFF161312.toInt()
        style = Paint.Style.FILL
    }
    val matrix = Matrix()
    val matrixVals = FloatArray(9)
    val faceClipPath = Path()
    val lidPath = Path()
    val meshVerts = FloatArray(2 * 32 * 2) // up to 32 smooth Catmull-Rom spline points x 2 sides x (x, y)
    val splinePts = ArrayList<MascotVec2>(32)
    val frontGripIndices = ArrayList<Int>(4)
}

private fun drawAndroidPartBitmap(
    canvas: AndroidCanvas,
    atlas: MascotAtlasCache,
    partIdx: Int,
    screenMat: MascotMat2D,
    lightTheme: Boolean,
    alpha: Int,
    scratch: MascotDrawScratch,
) {
    val bitmaps = if (lightTheme) atlas.lightBitmaps else atlas.darkBitmaps
    val drawMat = if (lightTheme && atlas.lightPads[partIdx] > 0) {
        val pad = atlas.lightPads[partIdx].toFloat()
        screenMat.mul(MascotMat2D(a = 1f, d = 1f, tx = -pad, ty = -pad))
    } else {
        screenMat
    }
    scratch.paint.alpha = alpha.coerceIn(0, 255)
    setAndroidMatrix(scratch.matrix, scratch.matrixVals, drawMat)
    canvas.drawBitmap(bitmaps[partIdx], scratch.matrix, scratch.paint)
}

private fun drawAndroidPouf(
    canvas: AndroidCanvas,
    atlas: MascotAtlasCache,
    boxX: Float,
    boxY: Float,
    boxSizePx: Float,
    lightTheme: Boolean,
    squish: Float,
    scratch: MascotDrawScratch,
) {
    if (boxSizePx <= 1f) return
    val sq = squish.coerceIn(-0.18f, 0.35f)
    val scaleX = 1f + sq * 0.26f
    val scaleY = 1f - sq * 0.30f
    val cx = boxSizePx * 0.42f
    val baseY = boxSizePx * 0.88f
    val poufW = boxSizePx * 0.54f * scaleX
    val poufH = boxSizePx * 0.24f * scaleY

    canvas.save()
    canvas.translate(boxX, boxY)
    val pIdx = atlas.rig.partById["pouf"]
    if (pIdx != null && pIdx in atlas.rig.sortedParts.indices) {
        val part = atlas.rig.sortedParts[pIdx]
        if (part.rectW > 0 && part.rectH > 0) {
            val uni = min((poufW * 1.15f) / part.rectW.toFloat(), (poufH * 1.30f) / part.rectH.toFloat())
            val fx = uni * scaleX
            val fy = uni * scaleY
            val px = if (part.pivotX == 0f) 0.50f else part.pivotX
            val py = if (part.pivotY == 0f) 0.88f else part.pivotY
            val mat = MascotMat2D(
                a = fx,
                d = fy,
                tx = cx - part.rectW * px * fx,
                ty = baseY - part.rectH * py * fy,
            )
            drawAndroidPartBitmap(canvas, atlas, pIdx, mat, lightTheme, 255, scratch)
            canvas.restore()
            return
        }
    }

    // Cozy cream-and-terracotta cushion fallback.
    val rx = poufW * 0.50f
    val ry = poufH * 0.52f
    val cy = baseY - ry * 0.55f
    scratch.glowPaint.color = if (lightTheme) 0x265A4533 else 0x48000000
    canvas.drawOval(cx - rx * 1.02f, baseY - ry * 0.16f, cx + rx * 1.02f, baseY + ry * 0.52f, scratch.glowPaint)
    if (lightTheme) {
        scratch.glowPaint.color = 0xFF856B52.toInt()
        canvas.drawOval(cx - rx - 2f, cy - ry - 2f, cx + rx + 2f, cy + ry + 2f, scratch.glowPaint)
    }
    scratch.glowPaint.color = 0xFFC45F28.toInt()
    canvas.drawOval(cx - rx, cy - ry * 0.82f, cx + rx, cy + ry * 1.02f, scratch.glowPaint)
    scratch.glowPaint.color = 0xFFEFE2CE.toInt()
    canvas.drawOval(cx - rx * 0.93f, cy - ry * 0.86f, cx + rx * 0.93f, cy + ry * 0.78f, scratch.glowPaint)
    canvas.restore()
}

private fun drawMascotToAndroidCanvas(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    atlas: MascotAtlasCache,
    boxX: Float,
    boxY: Float,
    boxSizePx: Float,
    lightTheme: Boolean,
    scratch: MascotDrawScratch,
) {
    if (boxSizePx <= 1f) return
    val rig = atlas.rig
    val pose = engine.currPose
    val c2b = rig.computeCanvasToBox(boxSizePx)

    canvas.save()
    canvas.translate(boxX, boxY)
    val clipLeft: Float
    val clipRight: Float
    val mirror = rig.shouldMirrorX(engine.faceLeft)
    var effLeftX = pose.clipLeftX
    var effRightX = pose.clipRightX
    if (mirror) {
        val cw = rig.spec.canvasWidth
        val nL = if (effRightX > 0f) cw - effRightX else 0f
        val nR = if (effLeftX > 0f) cw - effLeftX else 0f
        effLeftX = nL; effRightX = nR
    }
    clipLeft = if (effLeftX > 0f && effLeftX < rig.spec.canvasWidth + 20f) c2b.apply(effLeftX, 0f).x.coerceIn(0f, boxSizePx) else 0f
    clipRight = if (effRightX > 0f && effRightX < rig.spec.canvasWidth + 20f) c2b.apply(effRightX, 0f).x.coerceIn(0f, boxSizePx) else boxSizePx
    val clipTop = if (pose.clipTopY > 0f && pose.clipTopY < rig.spec.canvasHeight + 20f) c2b.apply(0f, pose.clipTopY).y.coerceIn(0f, boxSizePx) else 0f
    val clipBottom = if (pose.clipBottomY > 0f && pose.clipBottomY < rig.spec.canvasHeight + 20f) c2b.apply(0f, pose.clipBottomY).y.coerceIn(0f, boxSizePx) else boxSizePx
    canvas.clipRect(clipLeft, clipTop, clipRight, clipBottom)

    fun poufScale(): Float {
        val poufIdx = rig.partById["pouf"]
        if (poufIdx != null && poufIdx in rig.sortedParts.indices && rig.sortedParts[poufIdx].rectW > 0) {
            val pp = rig.sortedParts[poufIdx]
            return min((boxSizePx * 0.54f * 1.15f) / pp.rectW.toFloat(), (boxSizePx * 0.24f * 1.30f) / pp.rectH.toFloat())
        }
        return boxSizePx * 0.621f / 210f
    }
    val poufCx = boxSizePx * 0.42f
    val poufBaseY = boxSizePx * 0.88f

    // Render dedicated 1:1 pouf-aligned belly-flop plop sprite with live squash-and-bounce!
    if (pose.plopPoseAlpha > 0.55f) {
        val plopIdx = rig.partById["pose_plop"]
        if (plopIdx != null && plopIdx in rig.sortedParts.indices) {
            val part = rig.sortedParts[plopIdx]
            if (part.rectW > 0 && part.rectH > 0) {
                val uni = poufScale()
                val sq = engine.poufSquish.coerceIn(-0.18f, 0.35f)
                val sx = uni * (1f + sq * 0.24f)
                val sy = uni * (1f - sq * 0.26f)
                val px = if (part.pivotX == 0f) 0.50f else part.pivotX
                val py = if (part.pivotY == 0f) 0.88f else part.pivotY
                val mat = MascotMat2D(a = sx, d = sy, tx = poufCx - part.rectW * px * sx, ty = poufBaseY - part.rectH * py * sy)
                drawAndroidPartBitmap(canvas, atlas, plopIdx, mat, lightTheme, 255, scratch)
                canvas.restore()
                return
            }
        }
    }

    // Render dedicated 1:1 pouf-aligned curled sleep part when packed in atlas!
    if (pose.curledSleepAlpha > 0.72f) {
        val sleepIdx = rig.partById["pose_curled_sleep"]
        if (sleepIdx != null && sleepIdx in rig.sortedParts.indices) {
            val part = rig.sortedParts[sleepIdx]
            if (part.rectW > 0 && part.rectH > 0) {
                val breath = sin(engine.phase * 1.1f) * 0.016f
                val uni = poufScale()
                val sx = uni * (1f + breath)
                val sy = uni * (1f - breath * 0.6f)
                val px = if (part.pivotX == 0f) 0.50f else part.pivotX
                val py = if (part.pivotY == 0f) 0.88f else part.pivotY
                val mat = MascotMat2D(a = sx, d = sy, tx = poufCx - part.rectW * px * sx, ty = poufBaseY - part.rectH * py * sy)
                drawAndroidPartBitmap(canvas, atlas, sleepIdx, mat, lightTheme, 255, scratch)
                drawAndroidSleepZzz(canvas, engine, atlas, c2b, poufCx + boxSizePx * 0.10f, poufBaseY - boxSizePx * 0.34f, pose.curledSleepAlpha, scratch)
                canvas.restore()
                return
            }
        }
    }

    var eyeGlowDrawn = false
    fun drawEyeGlowIfNeeded() {
        if (eyeGlowDrawn) return
        eyeGlowDrawn = true
        drawAndroidWarmEyeGlow(canvas, engine, c2b, scratch)
    }

    var eyelidsDrawn = false
    fun drawEyelidsIfNeeded() {
        if (eyelidsDrawn) return
        eyelidsDrawn = true
        if (pose.eyelidClose <= 0.02f && pose.eyeSquint <= 0.02f && pose.eyeHappy <= 0.02f) return
        drawAndroidProceduralEyelids(canvas, engine, c2b, scratch)
    }

    val bitmaps = if (lightTheme) atlas.lightBitmaps else atlas.darkBitmaps
    scratch.frontGripIndices.clear()
    val handsFront = pose.handsInFront || pose.handLVariant == "grip" || pose.handRVariant == "grip"

    for (i in rig.sortedParts.indices) {
        val part = rig.sortedParts[i]
        if (isStandaloneMascotPropPart(part.id)) continue
        if (!rig.isPartVariantActive(part, pose)) continue

        if (handsFront && (part.variantGroup == "hand_l" || part.variantGroup == "hand_r")) {
            scratch.frontGripIndices.add(i)
            continue
        }

        if (!eyeGlowDrawn && part.zOrder >= 60) {
            drawEyeGlowIfNeeded()
        }

        if (!eyelidsDrawn && part.zOrder >= 64) {
            drawEyelidsIfNeeded()
        }

        val isGlobe = part.id == "globe" || part.id == "globe_ring_1" || part.id == "globe_ring_2" || part.id == "globe_glow"
        val partAlpha = if (isGlobe) {
            if (engine.globeAlpha <= 0.01f) continue
            (engine.globeAlpha.coerceIn(0f, 1f) * 255f).roundToInt()
        } else {
            255
        }

        if (part.id == "eyelid_l" || part.id == "eyelid_r") {
            if (pose.eyelidClose <= 0.04f) continue
        }

        val rib = part.ribbon
        if (rib != null && (rib.chain == "scarf_l" || rib.chain == "scarf_r")) {
            val chain = if (rib.chain == "scarf_l") engine.scarfL else engine.scarfR
            drawAndroidRibbonMesh(canvas, bitmaps[i], chain.renderPos, rib, c2b, partAlpha, scratch)
            continue
        }

        val bIdx = rig.partBoneIndex[i]
        if (bIdx < 0 || bIdx >= engine.worldMats.size) continue

        val screenMat = c2b.mul(rig.partWorldMatrix(part, engine.worldMats[bIdx]))
        val needsFaceClip = part.mask == "face" ||
            part.variantGroup == "eye_l" || part.variantGroup == "eye_r" ||
            part.id == "eye_l" || part.id == "eye_r" ||
            part.id == "eyelid_l" || part.id == "eyelid_r"

        if (needsFaceClip && rig.idxHead >= 0) {
            canvas.save()
            buildFaceClipPath(rig, engine.worldMats[rig.idxHead], c2b, scratch.faceClipPath)
            canvas.clipPath(scratch.faceClipPath)
        }

        scratch.paint.alpha = partAlpha
        val drawMat = if (lightTheme && atlas.lightPads[i] > 0) {
            val pad = atlas.lightPads[i].toFloat()
            screenMat.mul(MascotMat2D(a = 1f, d = 1f, tx = -pad, ty = -pad))
        } else {
            screenMat
        }
        setAndroidMatrix(scratch.matrix, scratch.matrixVals, drawMat)
        canvas.drawBitmap(bitmaps[i], scratch.matrix, scratch.paint)

        if (needsFaceClip && rig.idxHead >= 0) {
            canvas.restore()
        }
    }

    drawEyelidsIfNeeded()
    // 1. Front hands (grip, mug cupping, screen knock, screen wipe, loupe hold).
    for (idx in scratch.frontGripIndices) {
        val part = rig.sortedParts[idx]
        val bIdx = rig.partBoneIndex[idx]
        if (bIdx < 0 || bIdx >= engine.worldMats.size) continue
        var screenMat = c2b.mul(rig.partWorldMatrix(part, engine.worldMats[bIdx]))
        if (pose.knockAlpha > 0.05f) {
            val s = 1f + pose.knockAlpha * 0.18f
            screenMat = screenMat.mul(MascotMat2D(a = s, d = s, tx = -part.rectW * 0.5f * (s - 1f), ty = -part.rectH * 0.5f * (s - 1f)))
        }
        drawAndroidPartBitmap(canvas, atlas, idx, screenMat, lightTheme, 255, scratch)
    }

    // 2. Warm steaming mug cupped cleanly between both hands!
    if (pose.mugAlpha > 0.02f) {
        drawAndroidWarmMug(canvas, engine, atlas, c2b, lightTheme, scratch)
    }
    // 3. Server-search brass magnifying loupe held by right hand.
    if (pose.loupeAlpha > 0.02f) {
        drawAndroidLoupe(canvas, engine, atlas, c2b, lightTheme, scratch)
    }
    // 4. Screen-knock concentric glass ripples.
    if (pose.knockAlpha > 0.02f) {
        drawAndroidKnockRipples(canvas, engine, c2b, lightTheme, scratch)
    }
    // 5. Screen-wipe cloth & sheen sparkle.
    if (pose.wipeAlpha > 0.02f) {
        drawAndroidScreenWipe(canvas, engine, atlas, c2b, lightTheme, scratch)
    }
    // 6. Headpat floating golden sparkles around hood.
    if (pose.sparkleAlpha > 0.02f) {
        drawAndroidHeadpatSparkles(canvas, engine, atlas, c2b, scratch)
    }
    // 7. Gentle floating sleep Zzz when curled asleep (skeletal fallback path).
    if (pose.curledSleepAlpha > 0.35f && rig.idxHead in engine.worldMats.indices) {
        val hPt = engine.worldMats[rig.idxHead].apply(26f, -56f)
        val sPt = c2b.apply(hPt.x, hPt.y)
        drawAndroidSleepZzz(canvas, engine, atlas, c2b, sPt.x, sPt.y, pose.curledSleepAlpha, scratch)
    }
    canvas.restore()
}

private fun drawAndroidWarmMug(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    atlas: MascotAtlasCache,
    c2b: MascotMat2D,
    lightTheme: Boolean,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    val alpha = engine.currPose.mugAlpha.coerceIn(0f, 1f)
    var cx = 256f; var cy = 286f
    if (rig.idxHandL in engine.worldMats.indices && rig.idxHandR in engine.worldMats.indices) {
        val l = engine.worldMats[rig.idxHandL].apply(0f, 0f)
        val r = engine.worldMats[rig.idxHandR].apply(0f, 0f)
        cx = (l.x + r.x) * 0.5f; cy = (l.y + r.y) * 0.5f
    }
    val sPt = c2b.apply(cx, cy)
    val sc = c2b.a
    val mugIdx = rig.partById["mug"]
    if (mugIdx != null && mugIdx in rig.sortedParts.indices && rig.sortedParts[mugIdx].rectW > 0) {
        val part = rig.sortedParts[mugIdx]
        val pSc = (56f * sc) / part.rectW.toFloat()
        val mat = MascotMat2D(a = pSc, d = pSc, tx = sPt.x - part.rectW * 0.5f * pSc, ty = sPt.y - part.rectH * 0.5f * pSc)
        drawAndroidPartBitmap(canvas, atlas, mugIdx, mat, lightTheme, (255f * alpha).roundToInt(), scratch)
    } else {
        val w = 24f * sc; val h = 26f * sc
        scratch.glowPaint.color = (((250f * alpha).roundToInt().coerceIn(0, 255)) shl 24) or 0xF5E9D6
        canvas.drawOval(sPt.x - w * 0.68f, sPt.y - h * 0.60f, sPt.x + w * 0.68f, sPt.y + h * 0.60f, scratch.glowPaint)
    }
    val s1 = rig.partById["steam_1"]
    val s2 = rig.partById["steam_2"]
    for (k in 0 until 3) {
        val cycle = ((engine.phase * 0.55f + k * 0.33f) % 1f + 1f) % 1f
        val env = sin(cycle * PI.toFloat()) * alpha
        if (env <= 0.05f) continue
        val wx = sPt.x + ((k - 1) * 9f + sin(cycle * 5f + k) * 5.5f) * sc
        val wy = sPt.y - (20f + cycle * 44f) * sc
        val spIdx = if (k % 2 == 0) s1 else s2
        if (spIdx != null && spIdx in rig.sortedParts.indices && rig.sortedParts[spIdx].rectW > 0) {
            val sp = rig.sortedParts[spIdx]
            val pSc = ((22f + cycle * 14f) * sc) / sp.rectW.toFloat()
            val mat = MascotMat2D(a = pSc, d = pSc, tx = wx - sp.rectW * 0.5f * pSc, ty = wy - sp.rectH * 0.9f * pSc)
            drawAndroidPartBitmap(canvas, atlas, spIdx, mat, false, (215f * env).roundToInt(), scratch)
        } else {
            val r = (4f + cycle * 4.5f) * sc
            val rgb = if (lightTheme) 0x9E846C else 0xFFF4E2
            scratch.glowPaint.color = (((110f * env).roundToInt().coerceIn(0, 255)) shl 24) or rgb
            canvas.drawOval(wx - r * 0.85f, wy - r * 1.35f, wx + r * 0.85f, wy + r * 1.35f, scratch.glowPaint)
        }
    }
}

private fun drawAndroidLoupe(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    atlas: MascotAtlasCache,
    c2b: MascotMat2D,
    lightTheme: Boolean,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    val alpha = engine.currPose.loupeAlpha.coerceIn(0f, 1f)
    if (rig.idxHandR !in engine.worldMats.indices) return
    val hPt = engine.worldMats[rig.idxHandR].apply(0f, -10f)
    val sPt = c2b.apply(hPt.x, hPt.y)
    val sc = c2b.a
    val idx = rig.partById["loupe"]
    if (idx != null && idx in rig.sortedParts.indices && rig.sortedParts[idx].rectW > 0) {
        val part = rig.sortedParts[idx]
        val pSc = (64f * sc) / part.rectW.toFloat()
        val px = if (part.pivotX == 0f && part.pivotY == 0f) 0.30f else part.pivotX
        val py = if (part.pivotX == 0f && part.pivotY == 0f) 0.80f else part.pivotY
        val mat = MascotMat2D(a = pSc, d = pSc, tx = sPt.x - part.rectW * px * pSc, ty = sPt.y - part.rectH * py * pSc)
        drawAndroidPartBitmap(canvas, atlas, idx, mat, lightTheme, (255f * alpha).roundToInt(), scratch)
        return
    }
    val r = 22f * sc
    scratch.glowPaint.color = (((240f * alpha).roundToInt().coerceIn(0, 255)) shl 24) or 0xB86A2E
    canvas.drawCircle(sPt.x, sPt.y, r + 3.5f * sc, scratch.glowPaint)
    scratch.glowPaint.color = (((85f * alpha).roundToInt().coerceIn(0, 255)) shl 24) or 0xFFE6B0
    canvas.drawCircle(sPt.x, sPt.y, r, scratch.glowPaint)
}

private fun drawAndroidKnockRipples(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    c2b: MascotMat2D,
    lightTheme: Boolean,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    val a = engine.currPose.knockAlpha.coerceIn(0f, 1f)
    val sc = c2b.a
    val rgb = if (lightTheme) 0xB86A2E else 0xFFDA9C
    scratch.glowPaint.color = (((95f * a).roundToInt().coerceIn(0, 255)) shl 24) or rgb
    for (hIdx in intArrayOf(rig.idxHandL, rig.idxHandR)) {
        if (hIdx !in engine.worldMats.indices) continue
        val sPt = c2b.apply(engine.worldMats[hIdx].tx, engine.worldMats[hIdx].ty)
        canvas.drawCircle(sPt.x, sPt.y, (14f + (1f - a) * 22f) * sc, scratch.glowPaint)
    }
}

private fun drawAndroidScreenWipe(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    atlas: MascotAtlasCache,
    c2b: MascotMat2D,
    lightTheme: Boolean,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    val a = engine.currPose.wipeAlpha.coerceIn(0f, 1f)
    if (rig.idxHandR !in engine.worldMats.indices) return
    val hPt = engine.worldMats[rig.idxHandR].apply(0f, 0f)
    val sPt = c2b.apply(hPt.x, hPt.y)
    val sc = c2b.a
    val idx = rig.partById["wipe_cloth"]
    if (idx != null && idx in rig.sortedParts.indices && rig.sortedParts[idx].rectW > 0) {
        val part = rig.sortedParts[idx]
        val pSc = (56f * sc) / part.rectW.toFloat()
        val px = if (part.pivotX == 0f && part.pivotY == 0f) 0.72f else part.pivotX
        val py = if (part.pivotX == 0f && part.pivotY == 0f) 0.45f else part.pivotY
        val mat = MascotMat2D(a = pSc, d = pSc, tx = sPt.x - part.rectW * px * pSc, ty = sPt.y - part.rectH * py * pSc)
        drawAndroidPartBitmap(canvas, atlas, idx, mat, lightTheme, (255f * a).roundToInt(), scratch)
    } else {
        scratch.glowPaint.color = (((225f * a).roundToInt().coerceIn(0, 255)) shl 24) or 0xFAF1E2
        canvas.drawOval(sPt.x - 20f * sc, sPt.y - 15f * sc, sPt.x + 20f * sc, sPt.y + 15f * sc, scratch.glowPaint)
    }
    scratch.glowPaint.color = (((200f * a).roundToInt().coerceIn(0, 255)) shl 24) or 0xFFF5D2
    canvas.drawCircle(sPt.x + 16f * sc, sPt.y - 14f * sc, 5f * sc, scratch.glowPaint)
}

private fun drawAndroidHeadpatSparkles(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    atlas: MascotAtlasCache,
    c2b: MascotMat2D,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    if (rig.idxHead !in engine.worldMats.indices) return
    val alpha = engine.currPose.sparkleAlpha.coerceIn(0f, 1f)
    val hPt = engine.worldMats[rig.idxHead].apply(0f, -68f)
    val sPt = c2b.apply(hPt.x, hPt.y)
    val sc = c2b.a
    val spIdx = rig.partById["sparkle"]
    val offsets = arrayOf(
        floatArrayOf(-72f, -26f, 0.0f),
        floatArrayOf(68f, -32f, 0.28f),
        floatArrayOf(-40f, -68f, 0.56f),
        floatArrayOf(42f, -64f, 0.78f),
        floatArrayOf(0f, -82f, 0.14f),
    )
    for (o in offsets) {
        val cycle = ((engine.phase * 0.85f + o[2]) % 1f + 1f) % 1f
        val env = sin(cycle * PI.toFloat()) * alpha
        if (env <= 0.08f) continue
        val x = sPt.x + (o[0] + sin(engine.phase * 2.2f + o[2] * 6f) * 6f) * sc
        val y = sPt.y + (o[1] - cycle * 28f) * sc
        if (spIdx != null && spIdx in rig.sortedParts.indices && rig.sortedParts[spIdx].rectW > 0) {
            val part = rig.sortedParts[spIdx]
            val pSc = ((30f + 14f * env) * sc) / part.rectW.toFloat()
            val mat = MascotMat2D(a = pSc, d = pSc, tx = x - part.rectW * 0.5f * pSc, ty = y - part.rectH * 0.5f * pSc)
            drawAndroidPartBitmap(canvas, atlas, spIdx, mat, false, (255f * env).roundToInt(), scratch)
        } else {
            val r = (8.5f + 3.5f * env) * sc
            scratch.glowPaint.color = (((235f * env).roundToInt().coerceIn(0, 255)) shl 24) or 0xFFF4C8
            canvas.drawCircle(x, y, r * 0.65f, scratch.glowPaint)
        }
    }
}

private fun drawAndroidSleepZzz(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    atlas: MascotAtlasCache,
    c2b: MascotMat2D,
    anchorX: Float,
    anchorY: Float,
    alpha: Float,
    scratch: MascotDrawScratch,
) {
    if (alpha <= 0.05f) return
    val rig = engine.rig
    val sc = c2b.a
    val zIdx = rig.partById["zzz"]
    for (k in 0 until 2) {
        val cycle = ((engine.phase * 0.42f + k * 0.5f) % 1f + 1f) % 1f
        val env = sin(cycle * PI.toFloat()) * alpha * 0.85f
        if (env <= 0.05f) continue
        val x = anchorX + (k * 12f + cycle * 16f) * sc
        val y = anchorY - cycle * 38f * sc
        if (zIdx != null && zIdx in rig.sortedParts.indices && rig.sortedParts[zIdx].rectW > 0) {
            val part = rig.sortedParts[zIdx]
            val pSc = ((18f + 10f * cycle) * sc) / part.rectW.toFloat()
            val mat = MascotMat2D(a = pSc, d = pSc, tx = x - part.rectW * 0.5f * pSc, ty = y - part.rectH * 0.5f * pSc)
            drawAndroidPartBitmap(canvas, atlas, zIdx, mat, false, (255f * env).roundToInt(), scratch)
        } else {
            scratch.glowPaint.color = (((150f * env).roundToInt().coerceIn(0, 255)) shl 24) or 0xFFE6A8
            canvas.drawCircle(x, y, (4f + 3f * cycle) * sc, scratch.glowPaint)
        }
    }
}

private fun drawAndroidWarmEyeGlow(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    c2b: MascotMat2D,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    if (rig.idxHead < 0) return
    val openFactor = (1f - engine.currPose.eyelidClose * 0.92f).coerceIn(0f, 1f)
    if (openFactor <= 0.05f) return
    canvas.save()
    buildFaceClipPath(rig, engine.worldMats[rig.idxHead], c2b, scratch.faceClipPath)
    canvas.clipPath(scratch.faceClipPath)
    fun drawFor(eyeIdx: Int) {
        if (eyeIdx < 0) return
        val m = c2b.mul(engine.worldMats[eyeIdx])
        val rings = arrayOf(
            Triple(17.5f, 10.0f, ((46f * openFactor).roundToInt().coerceIn(0, 255) shl 24) or 0xFFB24E),
            Triple(12.5f, 7.0f, ((96f * openFactor).roundToInt().coerceIn(0, 255) shl 24) or 0xFFDF90),
        )
        for ((rx, ry, argb) in rings) {
            scratch.glowPaint.color = argb
            scratch.lidPath.reset()
            for (k in 0 until 18) {
                val a = (k * 2.0 * PI / 18).toFloat()
                val pt = m.apply(cos(a) * rx, sin(a) * ry)
                if (k == 0) scratch.lidPath.moveTo(pt.x, pt.y) else scratch.lidPath.lineTo(pt.x, pt.y)
            }
            scratch.lidPath.close()
            canvas.drawPath(scratch.lidPath, scratch.glowPaint)
        }
    }
    drawFor(rig.idxEyeL)
    drawFor(rig.idxEyeR)
    canvas.restore()
}

private fun buildFaceClipPath(rig: MascotCompiledRig, headWorld: MascotMat2D, c2b: MascotMat2D, out: Path) {
    out.reset()
    val fm = rig.spec.faceMask
    val m = c2b.mul(headWorld)
    // Symmetric 0.54x face cavity ellipse prevents eye clipping asymmetry during head tilts!
    val rx = fm.width * 0.54f
    val ry = fm.height * 0.54f
    val segs = 24
    for (i in 0 until segs) {
        val ang = (i * 2.0 * PI / segs).toFloat()
        val pt = m.apply(fm.centerX + cos(ang) * rx, fm.centerY + sin(ang) * ry)
        if (i == 0) out.moveTo(pt.x, pt.y) else out.lineTo(pt.x, pt.y)
    }
    out.close()
}

private fun drawAndroidProceduralEyelids(
    canvas: AndroidCanvas,
    engine: MascotEngine,
    c2b: MascotMat2D,
    scratch: MascotDrawScratch,
) {
    val rig = engine.rig
    if (rig.idxHead < 0) return
    val pose = engine.currPose
    canvas.save()
    buildFaceClipPath(rig, engine.worldMats[rig.idxHead], c2b, scratch.faceClipPath)
    canvas.clipPath(scratch.faceClipPath)

    fun drawForEye(eyeIdx: Int) {
        if (eyeIdx < 0) return
        val m = c2b.mul(engine.worldMats[eyeIdx])
        val upperDrop = max(pose.eyelidClose, pose.eyeSquint * 0.48f).coerceIn(0f, 1f)
        if (upperDrop > 0.02f) {
            val botY = -16f + (18f - (-16f)) * upperDrop
            fillQuad(canvas, m, -28f, -26f, 28f, botY, scratch)
        }
        val lowerRise = max(pose.eyeHappy * 0.58f, pose.eyeSquint * 0.36f).coerceIn(0f, 1f)
        if (lowerRise > 0.02f) {
            val topY = 16f + (-2f - 16f) * lowerRise
            fillQuad(canvas, m, -28f, topY, 28f, 26f, scratch)
        }
    }
    drawForEye(rig.idxEyeL)
    drawForEye(rig.idxEyeR)
    canvas.restore()
}

private fun fillQuad(canvas: AndroidCanvas, m: MascotMat2D, x0: Float, y0: Float, x1: Float, y1: Float, scratch: MascotDrawScratch) {
    val p0 = m.apply(x0, y0)
    val p1 = m.apply(x1, y0)
    val p2 = m.apply(x1, y1)
    val p3 = m.apply(x0, y1)
    scratch.lidPath.apply {
        reset()
        moveTo(p0.x, p0.y); lineTo(p1.x, p1.y); lineTo(p2.x, p2.y); lineTo(p3.x, p3.y)
        close()
    }
    canvas.drawPath(scratch.lidPath, scratch.lidPaint)
}

/**
 * Hardware-accelerated GPU mesh deformation for scarf tails via Skia `drawBitmapMesh`
 * with 4x Catmull-Rom spline subdivision (24 smooth quads => zero angular polygon elbows!).
 */
private fun drawAndroidRibbonMesh(
    canvas: AndroidCanvas,
    bmp: Bitmap,
    nodes: Array<MascotVec2>,
    rib: MascotRibbonSpec,
    c2b: MascotMat2D,
    alpha: Int,
    scratch: MascotDrawScratch,
) {
    if (nodes.size < 2 || alpha <= 2) return
    subdivideCatmullRom(nodes, 4, scratch.splinePts)
    val smooth = scratch.splinePts
    val n = min(smooth.size, 32)
    if (n < 2) return
    val uvAlongY = rib.uvAxis == "y"
    val meshW = if (uvAlongY) 1 else (n - 1)
    val meshH = if (uvAlongY) (n - 1) else 1
    val verts = scratch.meshVerts

    for (i in 0 until n) {
        val tx: Float
        val ty: Float
        when (i) {
            0 -> { tx = smooth[1].x - smooth[0].x; ty = smooth[1].y - smooth[0].y }
            n - 1 -> { tx = smooth[n - 1].x - smooth[n - 2].x; ty = smooth[n - 1].y - smooth[n - 2].y }
            else -> { tx = smooth[i + 1].x - smooth[i - 1].x; ty = smooth[i + 1].y - smooth[i - 1].y }
        }
        val l = hypot(tx, ty).takeIf { it > 1e-4f } ?: 1f
        val nx = -ty / l
        val ny = tx / l
        val u = i.toFloat() / (n - 1).toFloat()
        val halfW = (rib.widthStart + (rib.widthEnd - rib.widthStart) * u) * 0.5f
        val pL = c2b.apply(smooth[i].x + nx * halfW, smooth[i].y + ny * halfW)
        val pR = c2b.apply(smooth[i].x - nx * halfW, smooth[i].y - ny * halfW)
        if (uvAlongY) {
            val base = i * 4
            verts[base + 0] = pL.x; verts[base + 1] = pL.y
            verts[base + 2] = pR.x; verts[base + 3] = pR.y
        } else {
            verts[i * 2 + 0] = pL.x; verts[i * 2 + 1] = pL.y
            verts[(n + i) * 2 + 0] = pR.x; verts[(n + i) * 2 + 1] = pR.y
        }
    }
    scratch.paint.alpha = alpha
    canvas.drawBitmapMesh(bmp, meshW, meshH, verts, 0, null, 0, scratch.paint)
}

private fun setAndroidMatrix(dst: Matrix, vals: FloatArray, m: MascotMat2D) {
    vals[0] = m.a; vals[1] = m.c; vals[2] = m.tx
    vals[3] = m.b; vals[4] = m.d; vals[5] = m.ty
    vals[6] = 0f; vals[7] = 0f; vals[8] = 1f
    dst.setValues(vals)
}
