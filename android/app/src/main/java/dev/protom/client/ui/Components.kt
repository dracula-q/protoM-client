package dev.protom.client.ui

import android.database.ContentObserver
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import androidx.annotation.DrawableRes
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.Crossfade
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.absolutePadding
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.AbsoluteAlignment
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.PathMeasure
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import dev.protom.client.R
import dev.protom.client.state.BannerTone
import dev.protom.client.state.BannerUi
import dev.protom.client.state.SessionState
import dev.protom.client.state.TrafficSampleUi
import java.util.Locale
import kotlin.math.ceil
import kotlin.math.max
import kotlin.math.roundToInt

enum class DotKind {
    OK,
    WARNING,
    DANGER,
    UNKNOWN,
    DIM_CREAM,
}

/**
 * Returns a free "Name (2)", "Name (3)"… copy name, avoiding collisions
 * (case-insensitive) with existing profile/server names.
 */
internal fun uniqueDuplicateName(name: String, existingNames: Iterable<String>): String {
    val base = name.trim().ifEmpty { name }
    val taken = existingNames.map { it.trim().lowercase(Locale.ROOT) }.toHashSet()
    var index = 2
    while (true) {
        val candidate = "$base ($index)"
        if (candidate.lowercase(Locale.ROOT) !in taken) return candidate
        index++
    }
}

@Composable
private fun primaryButtonBrush(): Brush {
    val c = LocalProtomColors.current
    return Brush.verticalGradient(colors = listOf(c.accentHover, c.accentBase))
}

@Composable
private fun secondaryButtonBrush(): Brush {
    val c = LocalProtomColors.current
    return Brush.verticalGradient(colors = listOf(c.controlTop, c.controlBottom))
}

@Composable
private fun activeSegmentBrush(): Brush {
    val c = LocalProtomColors.current
    return Brush.verticalGradient(colors = listOf(c.activeControlTop, c.activeControlBottom))
}

@Composable
fun PmIcon(
    @DrawableRes resId: Int,
    contentDescription: String?,
    tint: Color = PmColor.AccentBase,
    size: Dp = PmSize.IconSize,
    modifier: Modifier = Modifier,
) {
    Icon(
        painter = painterResource(id = resId),
        contentDescription = contentDescription,
        tint = tint,
        modifier = modifier.size(size),
    )
}

@Composable
fun PmStatusDot(
    kind: DotKind,
    size: Dp = 8.dp,
    modifier: Modifier = Modifier,
) {
    val colors = LocalProtomColors.current
    Canvas(modifier = modifier.size(size)) {
        val radius = this.size.minDimension / 2f
        when (kind) {
            DotKind.OK -> drawCircle(color = colors.statusOk, radius = radius)
            DotKind.DIM_CREAM -> drawCircle(color = colors.statusOk.copy(alpha = 0.45f), radius = radius)
            DotKind.WARNING -> drawCircle(color = colors.statusWarning, radius = radius)
            DotKind.DANGER -> drawCircle(color = colors.statusDanger, radius = radius)
            DotKind.UNKNOWN -> {
                val strokePx = 1.25.dp.toPx()
                drawCircle(
                    color = colors.statusUnknown,
                    radius = radius - strokePx / 2f,
                    style = Stroke(width = strokePx),
                )
            }
        }
    }
}

@Composable
fun PmHairlineDivider(
    modifier: Modifier = Modifier,
    color: Color = PmColor.LineDefault,
) {
    Box(
        modifier = modifier
            .fillMaxWidth()
            .height(PmSize.DividerHeight)
            .background(color),
    )
}

@Composable
fun PmPanelCard(
    modifier: Modifier = Modifier,
    padding: Dp = PmSpace.s5,
    backgroundColor: Color = PmColor.SurfaceS1,
    borderColor: Color = PmColor.LineDefault,
    content: @Composable ColumnScope.() -> Unit,
) {
    val shape = RoundedCornerShape(PmRadius.Card)
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(backgroundColor)
            .border(1.dp, borderColor, shape)
            .padding(padding),
        content = content,
    )
}

/**
 * 16dp/12dp chevron-down glyph.
 */
@Composable
fun ChevronDownGlyph(
    tint: Color = PmColor.AccentBase,
    modifier: Modifier = Modifier,
) {
    PmIcon(
        resId = R.drawable.ic_pm_down,
        contentDescription = null,
        tint = tint,
        size = 18.dp,
        modifier = modifier,
    )
}

/**
 * Horizontal overflow-dots glyph (···).
 */
@Composable
fun OverflowDotsGlyph(
    tint: Color = PmColor.AccentBase,
    modifier: Modifier = Modifier,
) {
    PmIcon(
        resId = R.drawable.ic_pm_more,
        contentDescription = null,
        tint = tint,
        size = 20.dp,
        modifier = modifier,
    )
}

/**
 * 20dp checkbox inside a 48x48dp touch target matching android-import.png & android-apps.png.
 */
@Composable
fun PmCheckbox(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val shape = RoundedCornerShape(PmRadius.Sm)
    Box(
        modifier = modifier
            .defaultMinSize(minWidth = PmSize.TouchTargetMin, minHeight = PmSize.TouchTargetMin)
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Checkbox,
                onClick = { onCheckedChange(!checked) },
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(20.dp)
                .alpha(if (enabled) 1f else 0.45f)
                .clip(shape)
                .background(if (checked) PmColor.AccentBase else Color.Transparent)
                .border(1.dp, if (checked) PmColor.AccentEdge else PmColor.LineStrong, shape),
            contentAlignment = Alignment.Center,
        ) {
            if (checked) {
                PmIcon(
                    resId = R.drawable.ic_pm_check,
                    contentDescription = null,
                    tint = PmColor.TextOnAccent,
                    size = 14.dp,
                )
            }
        }
    }
}

/**
 * Primary 48dp cream button matching reference/buttons-01.png and android-home/profile/import/apps.png:
 * vertical cream gradient #F1EBDD -> #EAE3D2, 1dp edge #C2B89F, radius 14dp.
 */
@Composable
fun PmPrimaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    @DrawableRes iconRes: Int? = null,
    fillWidth: Boolean = false,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val reducedMotion = rememberReducedMotion()
    val pressOffset by animateDpAsState(
        targetValue = if (enabled && pressed) 1.dp else 0.dp,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.PressMs),
        label = "primaryBtnOffset",
    )
    val shape = RoundedCornerShape(PmRadius.Button)
    val fg = if (enabled) PmColor.TextOnAccent else PmColor.TextDisabled
    val borderColor = if (enabled) PmColor.AccentEdge else PmColor.LineDefault
    val primaryBrush = primaryButtonBrush()

    Box(
        modifier = modifier
            .then(if (fillWidth) Modifier.fillMaxWidth() else Modifier)
            .defaultMinSize(minHeight = PmSize.PrimaryButtonHeight)
            .clip(shape)
            .then(
                when {
                    !enabled -> Modifier.background(PmColor.SurfaceS2)
                    pressed -> Modifier.background(PmColor.AccentPressed)
                    else -> Modifier.background(primaryBrush)
                }
            )
            .border(1.dp, borderColor, shape)
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = PmSpace.s5, vertical = PmSpace.s3),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.Center,
            modifier = Modifier.offset { IntOffset(0, pressOffset.roundToPx()) },
        ) {
            if (iconRes != null) {
                PmIcon(
                    resId = iconRes,
                    contentDescription = null,
                    tint = fg,
                    size = PmSize.IconSize,
                )
                Spacer(modifier = Modifier.width(PmSpace.s3))
            }
            Text(
                text = label,
                style = PmType.ButtonPrimary.copy(color = fg),
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/**
 * Secondary 48dp dark-gradient button (#222222 -> #151515, edge #3A3A3A, radius 14dp),
 * matching "Из файла", "Вставить", and "Импорт набора" in the Android mockups.
 */
@Composable
fun PmSecondaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    @DrawableRes iconRes: Int? = null,
    tint: Color = PmColor.AccentBase,
    fillWidth: Boolean = false,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val shape = RoundedCornerShape(PmRadius.Button)
    val fg = if (enabled) tint else PmColor.TextDisabled
    val borderColor = if (enabled) PmColor.LineStrong else PmColor.LineDefault
    val secBrush = secondaryButtonBrush()

    Box(
        modifier = modifier
            .then(if (fillWidth) Modifier.fillMaxWidth() else Modifier)
            .defaultMinSize(minHeight = PmSize.PrimaryButtonHeight)
            .clip(shape)
            .then(
                when {
                    !enabled -> Modifier.background(PmColor.SurfaceS2)
                    pressed -> Modifier.background(PmColor.SurfaceS4)
                    else -> Modifier.background(secBrush)
                }
            )
            .border(1.dp, borderColor, shape)
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = PmSpace.s5, vertical = PmSpace.s3),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.Center,
        ) {
            if (iconRes != null) {
                PmIcon(
                    resId = iconRes,
                    contentDescription = null,
                    tint = fg,
                    size = PmSize.IconSize,
                )
                Spacer(modifier = Modifier.width(PmSpace.s3))
            }
            Text(
                text = label,
                style = PmType.ButtonSecondary.copy(color = fg),
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/**
 * 48x48dp touch target icon button with optional 32x32dp dark tool cap.
 */
@Composable
fun PmIconButton(
    @DrawableRes iconRes: Int,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    bordered: Boolean = false,
    active: Boolean = false,
    tint: Color = PmColor.AccentBase,
    iconSize: Dp = 20.dp,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val shape = RoundedCornerShape(PmRadius.Tool)
    val fg = if (enabled) tint else PmColor.TextDisabled
    val secBrush = secondaryButtonBrush()

    Box(
        modifier = modifier
            .defaultMinSize(minWidth = PmSize.TouchTargetMin, minHeight = PmSize.TouchTargetMin)
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .semantics { this.contentDescription = contentDescription },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(if (bordered) 36.dp else 32.dp)
                .clip(shape)
                .then(
                    when {
                        bordered && (pressed || active) -> Modifier
                            .background(PmColor.SurfaceS4)
                            .border(1.dp, PmColor.LineHover, shape)
                        bordered -> Modifier
                            .background(secBrush)
                            .border(1.dp, PmColor.LineStrong, shape)
                        pressed || active -> Modifier.background(PmColor.SurfaceS3)
                        else -> Modifier
                    }
                ),
            contentAlignment = Alignment.Center,
        ) {
            PmIcon(
                resId = iconRes,
                contentDescription = null,
                tint = fg,
                size = iconSize,
            )
        }
    }
}

/**
 * Primary Connect / Disconnect action button matching android-home.png:
 * Stable action surface with a signal that follows confirmed session transitions.
 * Neither the glyph nor the label moves when starting, connected, or disconnecting.
 */
@Composable
fun PmConnectKey(
    state: SessionState,
    hasProfile: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val enabled = state != SessionState.STOPPING

    val label = when {
        !hasProfile -> stringResource(R.string.connect_import_profile)
        state == SessionState.STARTING -> stringResource(R.string.connect_cancel)
        state == SessionState.RUNNING -> stringResource(R.string.connect_disconnect)
        state == SessionState.STOPPING -> stringResource(R.string.connect_disconnecting)
        else -> stringResource(R.string.connect_connect)
    }

    val stateDesc = when {
        !hasProfile -> stringResource(R.string.state_no_profile)
        state == SessionState.STARTING -> stringResource(R.string.state_connecting)
        state == SessionState.RUNNING -> stringResource(R.string.state_connected)
        state == SessionState.STOPPING -> stringResource(R.string.state_disconnecting)
        state == SessionState.FAILED -> stringResource(R.string.state_failed)
        else -> stringResource(R.string.state_idle)
    }
    val a11yLabel = stringResource(R.string.a11y_connect_key, label, stateDesc)

    val reducedMotion = rememberReducedMotion()
    val animationsActive = rememberUiAnimationsActive()
    val colors = LocalProtomColors.current
    val colorMs = if (reducedMotion) 0 else 170
    val fg by animateColorAsState(
        if (enabled) colors.textOnAccent else colors.textSecondary, tween(colorMs), label = "connectInk",
    )
    val edge by animateColorAsState(
        if (enabled) colors.accentEdge else colors.lineDefault, tween(colorMs), label = "connectEdge",
    )
    val top by animateColorAsState(
        when { !enabled -> colors.surfaceS2; pressed -> colors.accentPressed; else -> colors.accentHover },
        tween(colorMs), label = "connectTop",
    )
    val bottom by animateColorAsState(
        when { !enabled -> colors.surfaceS2; pressed -> colors.accentPressed; else -> colors.accentBase },
        tween(colorMs), label = "connectBottom",
    )
    // Only confirmed session changes can launch a cue. No repeating timer keeps
    // drawing the button while the backend is taking longer to start or stop.
    val motionAllowed = hasProfile && !reducedMotion && animationsActive
    val phase = remember { Animatable(1f) }
    var previousState by remember { mutableStateOf(state) }
    var signal by remember { mutableStateOf<ConnectKeySignal?>(null) }
    LaunchedEffect(state, motionAllowed) {
        val from = previousState
        previousState = state
        val next = if (!motionAllowed || from == state) null else when (state) {
            SessionState.STARTING -> ConnectKeySignal.SEND
            SessionState.RUNNING -> ConnectKeySignal.ACK
            SessionState.STOPPING -> ConnectKeySignal.RETRACT
            SessionState.IDLE -> when (from) {
                SessionState.STARTING, SessionState.RUNNING -> ConnectKeySignal.RETRACT
                SessionState.STOPPING -> signal // Continue only if the retract hasn't finished.
                SessionState.IDLE, SessionState.FAILED -> null
            }
            SessionState.FAILED -> null
        }
        if (next != null) {
            // A fast STOPPING -> IDLE confirms the disconnect without restarting its visual cue.
            val carry = next == ConnectKeySignal.RETRACT &&
                from == SessionState.STOPPING && signal == next
            if (!carry) {
                signal = null
                phase.snapTo(0f)
                signal = next
            }
            phase.animateTo(
                1f,
                tween((next.durationMs * (1f - phase.value)).roundToInt(), easing = LinearEasing),
            )
        }
        signal = null
    }

    val shape = RoundedCornerShape(PmRadius.Button)
    Box(
        modifier = modifier
            // Stable footprint across all labels; the power icon stays anchored.
            .width(236.dp)
            .heightIn(min = PmSize.ConnectKeyHeight)
            .clip(shape)
            .background(Brush.verticalGradient(listOf(top, bottom)))
            .border(1.dp, edge, shape)
            .drawWithCache {
                val middleY = size.height * 0.5f
                val originX = (PmSpace.s5 + PmSize.IconSize * 0.5f).toPx()
                val isRtl = layoutDirection == LayoutDirection.Rtl
                val origin = Offset(if (isRtl) size.width - originX else originX, middleY)
                val inset = 2.dp.toPx()
                val radius = (PmRadius.Button.toPx() - inset)
                    .coerceIn(0f, (size.minDimension * 0.5f - inset).coerceAtLeast(0f))
                val segments = if (size.minDimension > 2f * inset) {
                    val startX = if (isRtl) size.width - inset else inset
                    val endX = if (isRtl) inset else size.width - inset
                    listOf(
                        connectSignalTrack(startX, endX, middleY, inset, radius),
                        connectSignalTrack(startX, endX, middleY, size.height - inset, radius),
                    )
                } else emptyList()
                val scratch = Path()
                val railStroke = Stroke(width = 1.dp.toPx(), cap = StrokeCap.Round)
                val railHalo = Stroke(width = 2.5.dp.toPx(), cap = StrokeCap.Round)
                val ringStroke = Stroke(width = 1.dp.toPx())
                val ringMin = (PmSize.IconSize * 0.55f).toPx()
                val ringRange = 9.dp.toPx()
                val recessRadius = 14.dp.toPx()
                val well = Brush.verticalGradient(
                    listOf(Color.Black.copy(alpha = if (colors.isLight) 0.24f else 0.14f),
                        Color.Black.copy(alpha = 0.04f)),
                    startY = middleY - recessRadius,
                    endY = middleY + recessRadius,
                )
                val lip = Brush.verticalGradient(
                    listOf(Color.Black.copy(alpha = 0.11f), Color.White.copy(alpha = 0.25f)),
                    startY = middleY - recessRadius,
                    endY = middleY + recessRadius,
                )
                val bevelStart = minOf(18.dp.toPx(), size.width * 0.2f)
                val bevelEnd = size.width - bevelStart
                val highlight = Color.White.copy(alpha = if (!enabled) 0.18f else if (colors.isLight) 0.28f else 0.64f)
                val bevel = Brush.horizontalGradient(
                    0f to Color.Transparent, 0.24f to highlight,
                    0.76f to highlight.copy(alpha = highlight.alpha * 0.55f), 1f to Color.Transparent,
                    startX = bevelStart, endX = bevelEnd,
                )
                val dotInset = 10.dp.toPx()
                val dotCenter = origin + Offset(if (isRtl) -dotInset else dotInset, dotInset)
                onDrawWithContent {
                    // Light along the top edge and a small recessed well; no layout changes.
                    drawLine(bevel, Offset(bevelStart, inset), Offset(bevelEnd, inset), strokeWidth = 1.dp.toPx())
                    drawCircle(well, recessRadius, origin)
                    drawCircle(lip, recessRadius, origin, style = ringStroke)
                    if (state == SessionState.RUNNING && hasProfile) {
                        drawCircle(bottom, 3.7.dp.toPx(), dotCenter)
                        drawCircle(fg.copy(alpha = 0.88f), 2.45.dp.toPx(), dotCenter)
                    }
                    val cue = if (motionAllowed) signal else null
                    if (cue != null) {
                        val t = phase.value
                        val ink = fg
                        val inward = cue == ConnectKeySignal.RETRACT

                        // Two packets along the inside edge. This is directional feedback,
                        // not a percentage or an indication that the session is connected.
                        if (cue != ConnectKeySignal.ACK) {
                            val fade = minOf(t * 7f, (1f - t) * 6f, 1f)
                            val position = (if (inward) 1f - t else t) * 1.20f
                            for (track in segments) {
                                val start = (position - 0.20f).coerceIn(0f, 1f) * track.length
                                val end = position.coerceIn(0f, 1f) * track.length
                                scratch.reset()
                                if (track.getSegment(start, end, scratch, true)) {
                                    drawPath(scratch, ink.copy(alpha = 0.12f * fade), style = railHalo)
                                    drawPath(scratch, ink.copy(alpha = 0.48f * fade), style = railStroke)
                                }
                            }
                        }

                        val ripple = when (cue) {
                            ConnectKeySignal.SEND -> t / 0.56f
                            ConnectKeySignal.ACK -> t
                            ConnectKeySignal.RETRACT -> (t - 0.32f) / 0.68f
                        }
                        if (ripple > 0f && ripple < 1f) {
                            val envelope = minOf(ripple * 6f, 1f - ripple)
                            val travel = FastOutSlowInEasing.transform(ripple)
                            drawCircle(
                                color = ink.copy(alpha = 0.39f * envelope),
                                radius = ringMin + ringRange * (if (inward) 1f - travel else travel),
                                center = origin, style = ringStroke,
                            )
                        }
                        val echo = (t - 0.22f) / 0.78f
                        if (cue == ConnectKeySignal.ACK && echo > 0f && echo < 1f) {
                            drawCircle(
                                color = ink.copy(alpha = 0.23f * minOf(echo * 5f, 1f - echo)),
                                radius = ringMin + ringRange * FastOutSlowInEasing.transform(echo),
                                center = origin, style = ringStroke,
                            )
                        }
                    }
                    drawContent()
                }
            }
            .semantics {
                this.stateDescription = stateDesc
                this.contentDescription = a11yLabel
            }
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = PmSpace.s5, vertical = PmSpace.s3),
        contentAlignment = Alignment.Center,
    ) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            PmIcon(R.drawable.ic_pm_power, contentDescription = null, tint = fg, size = PmSize.IconSize)
            Spacer(Modifier.width(PmSpace.s3))
            Crossfade(
                targetState = label,
                modifier = Modifier.weight(1f),
                animationSpec = tween(if (reducedMotion) 0 else 150),
                label = "connectLabel",
            ) { visibleLabel ->
                Text(
                    text = visibleLabel, modifier = Modifier.fillMaxWidth(),
                    style = PmType.ButtonPrimary.copy(color = fg),
                    textAlign = TextAlign.Center, maxLines = 2, overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

private enum class ConnectKeySignal(val durationMs: Int) {
    SEND(1050), ACK(570), RETRACT(650),
}

/** Rounded half of the button's contour, measured from the power glyph end. */
private fun connectSignalTrack(
    start: Float,
    end: Float,
    middleY: Float,
    edgeY: Float,
    radius: Float,
): PathMeasure {
    val dx = if (end > start) 1f else -1f
    val dy = if (edgeY < middleY) 1f else -1f
    val x = radius * dx
    val y = radius * dy
    val corner = 0.44771525f // Cubic control point, measured from the outer corner.
    val track = Path().apply {
        moveTo(start, middleY)
        lineTo(start, edgeY + y)
        cubicTo(start, edgeY + y * corner, start + x * corner, edgeY, start + x, edgeY)
        lineTo(end - x, edgeY)
        cubicTo(end - x * corner, edgeY, end, edgeY + y * corner, end, edgeY + y)
        lineTo(end, middleY)
    }
    return PathMeasure().apply { setPath(track, false) }
}

/**
 * Android VPN status badge matching android-home.png: lock icon + "Android VPN".
 */
@Composable
fun PmAndroidVpnBadge(
    active: Boolean,
    killSwitchActive: Boolean = false,
    modifier: Modifier = Modifier,
) {
    val tint = when {
        killSwitchActive -> PmColor.LevelError
        active -> PmColor.TextSecondary
        else -> PmColor.TextDisabled
    }
    Row(
        modifier = modifier,
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(PmSpace.s3),
    ) {
        PmIcon(
            resId = R.drawable.ic_pm_lock,
            contentDescription = null,
            tint = tint,
            size = PmSize.IconSize,
        )
        Text(
            text = stringResource(R.string.android_vpn_badge),
            style = PmType.BodyLarge.copy(color = tint),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Backward-compatible alias kept for any legacy callers.
 */
@Composable
fun PmStaticVpnModeCell(
    locked: Boolean,
    modifier: Modifier = Modifier,
) {
    PmAndroidVpnBadge(active = !locked, modifier = modifier)
}

@Composable
fun PmSmallPrimaryButton(
    label: String,
    enabled: Boolean = true,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    PmPrimaryButton(
        label = label,
        enabled = enabled,
        onClick = onClick,
        modifier = modifier,
    )
}

@Composable
fun PmOutlineButton(
    label: String,
    enabled: Boolean = true,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    PmSecondaryButton(
        label = label,
        enabled = enabled,
        onClick = onClick,
        modifier = modifier,
    )
}

@Composable
fun PmGhostButton(
    label: String,
    enabled: Boolean = true,
    active: Boolean = false,
    tint: Color? = null,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val shape = RoundedCornerShape(PmRadius.Tool)
    val bg = when {
        !enabled -> Color.Transparent
        pressed || active -> PmColor.SurfaceS3
        else -> Color.Transparent
    }
    val fg = when {
        !enabled -> PmColor.TextDisabled
        tint != null -> tint
        pressed || active -> PmColor.AccentBase
        else -> PmColor.TextSecondary
    }

    Box(
        modifier = modifier
            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .defaultMinSize(minHeight = PmSize.GhostHeight)
                .clip(shape)
                .background(bg)
                .padding(horizontal = PmSpace.s4, vertical = PmSpace.s2),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = label,
                style = PmType.LabelSmall.copy(color = fg),
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
fun PmDestructiveButton(
    label: String,
    enabled: Boolean = true,
    height: Dp = PmSize.GhostHeight,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val shape = RoundedCornerShape(PmRadius.Tool)
    val bg = if (enabled && pressed) PmColor.StatusDangerPressed else Color.Transparent
    val border = if (enabled) PmColor.StatusDangerLine else PmColor.LineSubtle
    val fg = if (enabled) PmColor.StatusDanger else PmColor.TextDisabled

    Box(
        modifier = modifier
            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
            .clickable(
                enabled = enabled,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .defaultMinSize(minHeight = height)
                .clip(shape)
                .background(bg)
                .border(1.dp, border, shape)
                .padding(horizontal = PmSpace.s4, vertical = PmSpace.s2),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = label,
                style = PmType.LabelSmall.copy(color = fg),
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/**
 * Underline tab bar matching android-home.png ("Графики | Соединения | Логи"),
 * android-import.png ("Библиотека | Добавить"), and android-routes.png ("Правила | Наборы | Приложения").
 */
@Composable
fun PmUnderlineTabs(
    tabs: List<String>,
    selectedIndex: Int,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
) {
    val fontScale = LocalDensity.current.fontScale
    val reducedMotion = rememberReducedMotion()
    val safeSelected = if (tabs.isEmpty()) 0 else selectedIndex.coerceIn(0, tabs.lastIndex)
    BoxWithConstraints(modifier = modifier.fillMaxWidth()) {
        // Estimate required width for equal-width tabs vs scrollable unclipped tabs (U1/U3/U5).
        val approxLabelDp = tabs.sumOf { (it.length * 8.5 * fontScale + 24.0).toInt() }.dp
        val useScrollable = tabs.size > 1 && approxLabelDp > maxWidth
        val tabSlotWidth = if (!useScrollable && tabs.isNotEmpty()) maxWidth / tabs.size else 0.dp
        val indicatorOffset by animateDpAsState(
            targetValue = if (!useScrollable && tabs.isNotEmpty()) tabSlotWidth * safeSelected else 0.dp,
            animationSpec = tween(
                durationMillis = if (reducedMotion) 0 else 130,
                easing = FastOutSlowInEasing,
            ),
            label = "tabUnderlineOffset",
        )

        Column(modifier = Modifier.fillMaxWidth()) {
            val rowModifier = if (useScrollable) {
                Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .selectableGroup()
            } else {
                Modifier
                    .fillMaxWidth()
                    .selectableGroup()
            }
            Box(modifier = Modifier.fillMaxWidth()) {
                Row(
                    modifier = rowModifier,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    tabs.forEachIndexed { idx, label ->
                        val isSelected = idx == safeSelected
                        val labelColor by animateColorAsState(
                            targetValue = if (isSelected) PmColor.AccentBase else PmColor.TextSecondary,
                            animationSpec = tween(
                                durationMillis = if (reducedMotion) 0 else 130,
                                easing = FastOutSlowInEasing,
                            ),
                            label = "tabLabelColor",
                        )
                        val tabModifier = (if (useScrollable) Modifier else Modifier.weight(1f))
                            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                            .selectable(
                                selected = isSelected,
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                role = Role.Tab,
                                onClick = { onSelect(idx) },
                            )
                            .semantics { this.selected = isSelected }
                        Box(
                            modifier = tabModifier,
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = label,
                                style = PmType.Label.copy(color = labelColor),
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.padding(horizontal = PmSpace.s3, vertical = PmSpace.s3),
                            )
                            if (useScrollable && isSelected) {
                                Box(
                                    modifier = Modifier
                                        .align(Alignment.BottomCenter)
                                        .matchParentSize()
                                        .height(3.dp),
                                    contentAlignment = Alignment.BottomCenter,
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .fillMaxWidth(0.85f)
                                            .height(3.dp)
                                            .clip(RoundedCornerShape(1.dp))
                                            .background(PmColor.AccentBase),
                                    )
                                }
                            }
                        }
                    }
                }
                if (!useScrollable && tabs.isNotEmpty()) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomStart)
                            .offset { IntOffset(indicatorOffset.roundToPx(), 0) }
                            .width(tabSlotWidth)
                            .height(3.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth(0.9f)
                                .height(3.dp)
                                .clip(RoundedCornerShape(1.dp))
                                .background(PmColor.AccentBase),
                        )
                    }
                }
            }
            PmHairlineDivider(color = PmColor.LineDefault)
        }
    }
}

/**
 * Dropdown menus are composed in a popup window. That window otherwise resolves
 * strings from the activity context, which can disagree with the screen locale.
 * Capture the screen locale here and restore it inside the menu.
 */
@Composable
fun PmDropdownMenu(
    expanded: Boolean,
    onDismissRequest: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    val menuContext = LocalContext.current
    val menuConfiguration = LocalConfiguration.current
    DropdownMenu(
        expanded = expanded,
        onDismissRequest = onDismissRequest,
        modifier = modifier,
        containerColor = PmColor.SurfacePopover,
        shape = RoundedCornerShape(PmRadius.Md),
    ) {
        val menuScope = this
        CompositionLocalProvider(
            LocalContext provides menuContext,
            LocalConfiguration provides menuConfiguration,
        ) {
            menuScope.content()
        }
    }
}

/**
 * Select/Dropdown field matching android-profile.png, android-routes.png, android-apps.png:
 * 44dp sunken input (#060606, border #3A3A3A, radius 12dp) with cream chevron down.
 */
@Composable
fun PmDropdownField(
    label: String?,
    selectedText: String,
    options: List<String>,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    var expanded by remember { mutableStateOf(false) }
    val reducedMotion = rememberReducedMotion()
    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 180f else 0f,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs, easing = FastOutSlowInEasing),
        label = "dropdownChevron",
    )
    val borderColor by animateColorAsState(
        targetValue = if (expanded) PmColor.Focus else PmColor.LineStrong,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs),
        label = "dropdownBorder",
    )
    val shape = RoundedCornerShape(PmRadius.Md)
    Column(modifier = modifier.fillMaxWidth()) {
        if (!label.isNullOrEmpty()) {
            Text(
                text = label,
                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
        }
        Box(modifier = Modifier.fillMaxWidth()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                    .clip(shape)
                    .background(PmColor.BgSunken)
                    .border(
                        1.dp,
                        borderColor,
                        shape,
                    )
                    .clickable(
                        enabled = enabled && options.isNotEmpty(),
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        role = Role.DropdownList,
                        onClick = { expanded = !expanded },
                    )
                    .padding(horizontal = 14.dp, vertical = PmSpace.s3),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = selectedText,
                    style = PmType.Body.copy(
                        color = if (enabled) PmColor.TextPrimary else PmColor.TextDisabled,
                    ),
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Spacer(modifier = Modifier.width(PmSpace.s3))
                PmIcon(
                    resId = R.drawable.ic_pm_down,
                    contentDescription = null,
                    tint = if (enabled) PmColor.AccentBase else PmColor.TextDisabled,
                    size = 20.dp,
                    modifier = Modifier.rotate(chevronRotation),
                )
            }

            PmDropdownMenu(
                expanded = expanded,
                onDismissRequest = { expanded = false },
            ) {
                options.forEachIndexed { idx, opt ->
                    DropdownMenuItem(
                        text = {
                            Text(
                                text = opt,
                                style = PmType.Body.copy(
                                    color = if (opt == selectedText) PmColor.AccentBase else PmColor.TextPrimary,
                                ),
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                        },
                        onClick = {
                            expanded = false
                            onSelect(idx)
                        },
                    )
                }
            }
        }
    }
}

/**
 * Searchable dropdown selector for long outbound/server/ruleset lists (F03):
 * keeps the exact same 44dp input appearance as PmDropdownField, with an inline filter
 * box inside the popover menu when options exceed [searchThreshold].
 */
@Composable
fun PmSearchableDropdownField(
    label: String?,
    selectedText: String,
    options: List<String>,
    onSelect: (Int) -> Unit,
    searchPlaceholder: String,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    searchThreshold: Int = 4,
) {
    var expanded by remember { mutableStateOf(false) }
    var filterQuery by remember { mutableStateOf("") }
    val reducedMotion = rememberReducedMotion()
    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 180f else 0f,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs, easing = FastOutSlowInEasing),
        label = "searchDropdownChevron",
    )
    val borderColor by animateColorAsState(
        targetValue = if (expanded) PmColor.Focus else PmColor.LineStrong,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs),
        label = "searchDropdownBorder",
    )
    val shape = RoundedCornerShape(PmRadius.Md)
    val indexed = remember(options, filterQuery) {
        val q = filterQuery.trim().lowercase(java.util.Locale.ROOT)
        options.mapIndexedNotNull { idx, opt ->
            if (q.isEmpty() || opt.lowercase(java.util.Locale.ROOT).contains(q)) idx to opt else null
        }
    }
    Column(modifier = modifier.fillMaxWidth()) {
        if (!label.isNullOrEmpty()) {
            Text(
                text = label,
                style = PmType.BodySmall.copy(color = PmColor.TextSecondary),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Spacer(modifier = Modifier.height(PmSpace.s3))
        }
        Box(modifier = Modifier.fillMaxWidth()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                    .clip(shape)
                    .background(PmColor.BgSunken)
                    .border(
                        1.dp,
                        borderColor,
                        shape,
                    )
                    .clickable(
                        enabled = enabled && options.isNotEmpty(),
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        role = Role.DropdownList,
                        onClick = {
                            filterQuery = ""
                            expanded = !expanded
                        },
                    )
                    .padding(horizontal = 14.dp, vertical = PmSpace.s3),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = selectedText,
                    style = PmType.Body.copy(
                        color = if (enabled) PmColor.TextPrimary else PmColor.TextDisabled,
                    ),
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Spacer(modifier = Modifier.width(PmSpace.s3))
                PmIcon(
                    resId = R.drawable.ic_pm_down,
                    contentDescription = null,
                    tint = if (enabled) PmColor.AccentBase else PmColor.TextDisabled,
                    size = 20.dp,
                    modifier = Modifier.rotate(chevronRotation),
                )
            }

            PmDropdownMenu(
                expanded = expanded,
                onDismissRequest = {
                    expanded = false
                    filterQuery = ""
                },
            ) {
                if (options.size >= searchThreshold) {
                    Box(
                        modifier = Modifier
                            .width(240.dp)
                            .padding(horizontal = PmSpace.s3, vertical = PmSpace.s2),
                    ) {
                        PmTextInput(
                            value = filterQuery,
                            onValueChange = { filterQuery = it },
                            placeholder = searchPlaceholder,
                            leadingIcon = R.drawable.ic_pm_search,
                            imeAction = ImeAction.Search,
                        )
                    }
                }
                indexed.forEach { (origIdx, opt) ->
                    DropdownMenuItem(
                        text = {
                            Text(
                                text = opt,
                                style = PmType.Body.copy(
                                    color = if (opt == selectedText) PmColor.AccentBase else PmColor.TextPrimary,
                                ),
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                        },
                        onClick = {
                            expanded = false
                            filterQuery = ""
                            onSelect(origIdx)
                        },
                    )
                }
            }
        }
    }
}

/**
 * Compact dark gradient dropdown pill (e.g. period selector "1 мин v" on Charts card).
 */
@Composable
fun PmCompactDropdown(
    selectedText: String,
    options: List<String>,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    var expanded by remember { mutableStateOf(false) }
    val reducedMotion = rememberReducedMotion()
    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 180f else 0f,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs, easing = FastOutSlowInEasing),
        label = "compactDropdownChevron",
    )
    val borderColor by animateColorAsState(
        targetValue = if (expanded) PmColor.Focus else PmColor.LineStrong,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs),
        label = "compactDropdownBorder",
    )
    val shape = RoundedCornerShape(PmRadius.Tool)
    val secBrush = secondaryButtonBrush()
    Box(modifier = modifier) {
        Box(
            modifier = Modifier
                .defaultMinSize(minHeight = PmSize.TouchTargetMin)
                .clickable(
                    enabled = enabled && options.isNotEmpty(),
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    role = Role.DropdownList,
                    onClick = { expanded = !expanded },
                ),
            contentAlignment = Alignment.Center,
        ) {
            Row(
                modifier = Modifier
                    .defaultMinSize(minHeight = PmSize.ToolButtonSize)
                    .widthIn(min = 64.dp)
                    .clip(shape)
                    .background(secBrush)
                    .border(1.dp, borderColor, shape)
                    .padding(horizontal = PmSpace.s4, vertical = PmSpace.s2),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = selectedText,
                    style = PmType.BodySmall.copy(color = PmColor.TextPrimary),
                    maxLines = 1,
                    softWrap = false,
                    overflow = TextOverflow.Clip,
                )
                Spacer(modifier = Modifier.width(PmSpace.s2))
                PmIcon(
                    resId = R.drawable.ic_pm_down,
                    contentDescription = null,
                    tint = PmColor.AccentBase,
                    size = 16.dp,
                    modifier = Modifier.rotate(chevronRotation),
                )
            }
        }
        PmDropdownMenu(
            expanded = expanded,
            onDismissRequest = { expanded = false },
        ) {
            options.forEachIndexed { idx, opt ->
                DropdownMenuItem(
                    text = {
                        Text(
                            text = opt,
                            style = PmType.BodySmall.copy(
                                color = if (opt == selectedText) PmColor.AccentBase else PmColor.TextPrimary,
                            ),
                        )
                    },
                    onClick = {
                        expanded = false
                        onSelect(idx)
                    },
                )
            }
        }
    }
}

@Composable
fun PmBanner(
    banner: BannerUi,
    onAction: () -> Unit,
    modifier: Modifier = Modifier,
) {
    PmBannerRow(
        message = banner.message,
        tone = banner.tone,
        actionLabel = banner.actionLabel,
        onAction = onAction,
        modifier = modifier,
    )
}

@Composable
fun PmBannerRow(
    message: String,
    tone: BannerTone,
    actionLabel: String?,
    onAction: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val barColor = if (tone == BannerTone.WARNING) PmColor.StatusWarning else PmColor.StatusDanger
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.BannerMinHeight)
            .height(IntrinsicSize.Min)
            .background(PmColor.SurfaceS1),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .width(3.dp)
                .fillMaxHeight()
                .background(barColor),
        )
        Text(
            text = message,
            style = PmType.Caption.copy(color = PmColor.TextPrimary),
            modifier = Modifier
                .weight(1f)
                .padding(horizontal = PmSpace.s5, vertical = PmSpace.s3),
        )
        if (!actionLabel.isNullOrEmpty()) {
            PmGhostButton(
                label = actionLabel,
                tint = barColor,
                onClick = onAction,
                modifier = Modifier.padding(end = PmSpace.s2),
            )
        }
    }
    PmHairlineDivider()
}

@Composable
fun PmToast(
    message: String,
    modifier: Modifier = Modifier,
) {
    val shape = RoundedCornerShape(PmRadius.Md)
    Box(
        modifier = modifier
            .clip(shape)
            .background(PmColor.SurfaceS2)
            .border(1.dp, PmColor.LineStrong, shape)
            .padding(horizontal = PmSpace.s5, vertical = PmSpace.s4),
    ) {
        Text(
            text = message,
            style = PmType.Caption.copy(color = PmColor.TextPrimary),
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
fun PmSheetDragHandle(modifier: Modifier = Modifier) {
    Box(
        modifier = modifier
            .fillMaxWidth()
            .padding(top = PmSpace.s3, bottom = PmSpace.s2),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .width(36.dp)
                .height(4.dp)
                .clip(RoundedCornerShape(PmRadius.Xs))
                .background(PmColor.LineStrong),
        )
    }
}

@Composable
fun PmSheetHeader(
    title: String,
    count: Int? = null,
    gutter: Dp,
    onClose: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(PmSize.SheetHeaderHeight)
            .padding(start = gutter, end = (gutter - 8.dp).coerceAtLeast(8.dp)),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = title,
            style = PmType.Section,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (count != null) {
            Spacer(modifier = Modifier.width(PmSpace.s3))
            Text(
                text = count.toString(),
                style = PmType.MonoSmall,
                maxLines = 1,
            )
        }
        Spacer(modifier = Modifier.weight(1f))
        PmGhostButton(label = stringResource(R.string.action_close), onClick = onClose)
    }
    PmHairlineDivider()
}

@Composable
fun PmProgressBar(
    progress: Float,
    modifier: Modifier = Modifier,
    fillColor: Color = PmColor.AccentBase,
) {
    val clamped = progress.coerceIn(0f, 1f)
    val trackColor = PmColor.LineDefault
    Canvas(
        modifier = modifier
            .fillMaxWidth()
            .height(4.dp),
    ) {
        val r = CornerRadius(2.dp.toPx(), 2.dp.toPx())
        drawRoundRect(
            color = trackColor,
            cornerRadius = r,
            size = size,
        )
        if (clamped > 0f) {
            drawRoundRect(
                color = fillColor,
                cornerRadius = r,
                size = Size(size.width * clamped, size.height),
            )
        }
    }
}

private fun readAnimatorDurationScale(context: android.content.Context): Float =
    runCatching {
        Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f)
    }.getOrDefault(1f)

/** True when the system animator scale is 0 (reduced motion). Observes live scale changes. */
@Composable
fun rememberReducedMotion(): Boolean = LocalPmReducedMotion.current ?: observeSystemReducedMotion()

@Composable
internal fun observeSystemReducedMotion(): Boolean {
    val context = LocalContext.current
    var reduced by remember(context) { mutableStateOf(readAnimatorDurationScale(context) == 0f) }
    DisposableEffect(context) {
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) {
                reduced = readAnimatorDurationScale(context) == 0f
            }
        }
        runCatching {
            context.contentResolver.registerContentObserver(
                Settings.Global.getUriFor(Settings.Global.ANIMATOR_DURATION_SCALE),
                false,
                observer,
            )
        }
        onDispose {
            runCatching { context.contentResolver.unregisterContentObserver(observer) }
        }
    }
    return reduced
}

/** False while the host lifecycle is below RESUMED, so cyclic UI motion can pause in background. */
@Composable
fun rememberUiAnimationsActive(): Boolean {
    val lifecycleOwner = LocalLifecycleOwner.current
    var active by remember(lifecycleOwner) {
        mutableStateOf(lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED))
    }
    DisposableEffect(lifecycleOwner) {
        val observer = LifecycleEventObserver { _, _ ->
            active = lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose { lifecycleOwner.lifecycle.removeObserver(observer) }
    }
    return active
}

/** Short fade + expand/shrink used by settings and routing disclosure rows. */
@Composable
fun PmAnimatedExpand(
    visible: Boolean,
    content: @Composable () -> Unit,
) {
    val reducedMotion = rememberReducedMotion()
    if (reducedMotion) {
        if (visible) content()
        return
    }
    val enterMs = 240
    val exitMs = 180
    AnimatedVisibility(
        visible = visible,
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
        content()
    }
}

/** Disclosure bodies keep their original vertical layout during the clipped reveal. */
@Composable
internal fun PmDisclosure(visible: Boolean, content: @Composable ColumnScope.() -> Unit) {
    PmAnimatedExpand(visible) { Column(Modifier.fillMaxWidth(), content = content) }
}

/** Chevron that rotates between the collapsed and expanded directions without swapping icons. */
@Composable
fun PmExpandChevron(
    expanded: Boolean,
    tint: Color,
    size: Dp = 18.dp,
    contentDescription: String? = null,
) {
    val reducedMotion = rememberReducedMotion()
    val layoutDirection = LocalLayoutDirection.current
    val collapsedDeg = if (layoutDirection == LayoutDirection.Rtl) 90f else -90f
    val rotation by animateFloatAsState(
        targetValue = if (expanded) 0f else collapsedDeg,
        animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.DropdownMs, easing = FastOutSlowInEasing),
        label = "expandChevron",
    )
    PmIcon(
        resId = R.drawable.ic_pm_down,
        contentDescription = contentDescription,
        tint = tint,
        size = size,
        modifier = Modifier.rotate(rotation),
    )
}

/** Section overline header. */
@Composable
fun PmOverline(
    text: String,
    modifier: Modifier = Modifier,
    trailing: (@Composable () -> Unit)? = null,
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(top = PmSpace.s6, bottom = PmSpace.s3),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = text,
            style = PmType.Overline,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (trailing != null) {
            Spacer(modifier = Modifier.weight(1f))
            trailing()
        }
    }
}

/**
 * Switch visual matching design-handoff/ui/catalog.png (switch-on / switch-off):
 * 44x24 rounded pill, cream track + dark circle knob when on, dark track + muted knob when off.
 */
@Composable
fun PmToggleVisual(
    checked: Boolean,
    pressed: Boolean = false,
    enabled: Boolean = true,
    modifier: Modifier = Modifier,
) {
    val reducedMotion = rememberReducedMotion()
    val durationMs = if (reducedMotion) 0 else 150
    val knobOffset by animateDpAsState(
        targetValue = if (checked) 23.dp else 3.dp,
        animationSpec = tween(durationMillis = durationMs, easing = FastOutSlowInEasing),
        label = "toggleKnob",
    )
    val trackFill by animateColorAsState(
        targetValue = when {
            checked && pressed -> PmColor.AccentPressed
            checked -> PmColor.AccentBase
            pressed -> PmColor.SurfaceS4
            else -> PmColor.SwitchOffTrack
        },
        animationSpec = tween(durationMillis = durationMs, easing = FastOutSlowInEasing),
        label = "toggleTrack",
    )
    val border by animateColorAsState(
        targetValue = if (checked) PmColor.AccentEdge else PmColor.LineStrong,
        animationSpec = tween(durationMillis = durationMs, easing = FastOutSlowInEasing),
        label = "toggleBorder",
    )
    val knob by animateColorAsState(
        targetValue = if (checked) PmColor.TextOnAccent else PmColor.SwitchOffKnob,
        animationSpec = tween(durationMillis = durationMs, easing = FastOutSlowInEasing),
        label = "toggleKnobColor",
    )
    Box(
        modifier = modifier
            .alpha(if (enabled) 1f else 0.4f)
            .size(width = 44.dp, height = 24.dp)
            .clip(CircleShape)
            .background(trackFill)
            .border(1.dp, border, CircleShape),
    ) {
        Box(
            modifier = Modifier
                .align(Alignment.CenterStart)
                .offset { IntOffset(knobOffset.roundToPx(), 0) }
                .size(18.dp)
                .clip(CircleShape)
                .background(knob),
        )
    }
}

@Composable
fun PmToggle(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    enabled: Boolean = true,
    modifier: Modifier = Modifier,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    Box(
        modifier = modifier
            .defaultMinSize(minWidth = PmSize.TouchTargetMin, minHeight = PmSize.TouchTargetMin)
            .toggleable(
                value = checked,
                interactionSource = interactionSource,
                indication = null,
                enabled = enabled,
                role = Role.Switch,
                onValueChange = onCheckedChange,
            ),
        contentAlignment = Alignment.Center,
    ) {
        PmToggleVisual(checked = checked, pressed = pressed, enabled = enabled)
    }
}

@Composable
fun PmToggleRow(
    title: String,
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    caption: String? = null,
    enabled: Boolean = true,
    modifier: Modifier = Modifier,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.ProfileRowHeight)
            .toggleable(
                value = checked,
                interactionSource = interactionSource,
                indication = null,
                enabled = enabled,
                role = Role.Switch,
                onValueChange = onCheckedChange,
            )
            .padding(vertical = PmSpace.s3),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = title,
                style = PmType.Body.copy(color = if (enabled) PmColor.TextPrimary else PmColor.TextDisabled),
            )
            if (!caption.isNullOrEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s1))
                Text(text = caption, style = PmType.Caption)
            }
        }
        Spacer(modifier = Modifier.width(PmSpace.s5))
        PmToggleVisual(checked = checked, pressed = pressed, enabled = enabled)
    }
}

@Composable
fun PmActionRow(
    title: String,
    actionLabel: String,
    onClick: () -> Unit,
    caption: String? = null,
    enabled: Boolean = true,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.ProfileRowHeight)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                enabled = enabled,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(vertical = PmSpace.s3),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(text = title, style = PmType.Body)
            if (!caption.isNullOrEmpty()) {
                Spacer(modifier = Modifier.height(PmSpace.s1))
                Text(text = caption, style = PmType.Caption)
            }
        }
        Spacer(modifier = Modifier.width(PmSpace.s3))
        PmGhostButton(label = actionLabel, enabled = enabled, onClick = onClick)
    }
}

/**
 * 44dp segmented track matching 02-design.md: radius 14dp, 4dp inset, 36dp sliding selected
 * indicator (<=200ms, instant on reduced motion) with active gradient and edge border.
 */
@Composable
fun PmSegmentedTrack(
    options: List<String>,
    selectedIndex: Int,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    weights: List<Float>? = null,
) {
    val trackShape = RoundedCornerShape(PmRadius.Button)
    val cellShape = RoundedCornerShape(PmRadius.Segment)
    val reducedMotion = rememberReducedMotion()
    val segBrush = activeSegmentBrush()
    val count = options.size.coerceAtLeast(1)
    val safeSelected = selectedIndex.coerceIn(0, count - 1)
    val resolvedWeights = List(count) { idx -> (weights?.getOrNull(idx) ?: 1f).coerceAtLeast(0.1f) }
    val totalWeight = resolvedWeights.sum()

    val fontScale = LocalDensity.current.fontScale
    val trackHeight = (PmSize.SegmentedHeight * fontScale.coerceIn(1f, 1.45f))
    BoxWithConstraints(
        modifier = modifier
            .fillMaxWidth()
            .heightIn(min = trackHeight)
            .height(trackHeight)
            .alpha(if (enabled) 1f else 0.45f)
            .clip(trackShape)
            .background(PmColor.BgSunken)
            .border(1.dp, PmColor.LineStrong, trackShape)
            .padding(PmSpace.s2)
            .selectableGroup(),
    ) {
        val innerWidth = maxWidth
        val prefixWeight = resolvedWeights.take(safeSelected).sum()
        val targetOffset = innerWidth * (prefixWeight / totalWeight)
        val targetWidth = innerWidth * (resolvedWeights[safeSelected] / totalWeight)
        val indicatorOffset by animateDpAsState(
            targetValue = targetOffset,
            animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.SliderMs),
            label = "segmentIndicatorX",
        )
        val indicatorWidth by animateDpAsState(
            targetValue = targetWidth,
            animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.SliderMs),
            label = "segmentIndicatorW",
        )

        Box(
            modifier = Modifier
                .offset { IntOffset(indicatorOffset.roundToPx(), 0) }
                .width(indicatorWidth)
                .fillMaxHeight()
                .clip(cellShape)
                .background(segBrush)
                .border(1.dp, PmColor.LineHover, cellShape),
        )

        Row(
            modifier = Modifier.fillMaxSize(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            options.forEachIndexed { index, label ->
                val isSelected = index == safeSelected
                val interactionSource = remember { MutableInteractionSource() }
                val pressed by interactionSource.collectIsPressedAsState()
                val textColor by animateColorAsState(
                    targetValue = if (isSelected) PmColor.TextPrimary else PmColor.TextSecondary,
                    animationSpec = tween(durationMillis = if (reducedMotion) 0 else PmMotion.SliderMs),
                    label = "segmentText",
                )
                val w = resolvedWeights[index]
                Box(
                    modifier = Modifier
                        .weight(w)
                        .fillMaxHeight()
                        .clip(cellShape)
                        .then(if (!isSelected && pressed) Modifier.background(PmColor.SurfaceS3) else Modifier)
                        .selectable(
                            selected = isSelected,
                            interactionSource = interactionSource,
                            indication = null,
                            enabled = enabled,
                            role = Role.Tab,
                            onClick = { if (!isSelected) onSelect(index) },
                        )
                        .semantics { this.selected = isSelected }
                        .padding(horizontal = PmSpace.s2),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = label,
                        style = PmType.LabelSmall.copy(color = textColor),
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}

/**
 * 44dp single-line text input matching 02-design.md: #060606 fill, radius 12dp,
 * border #3A3A3A, focused #EAE3D2, error #FF8278, optional leading icon.
 */
@Composable
fun PmTextInput(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    isError: Boolean = false,
    enabled: Boolean = true,
    secret: Boolean = false,
    mono: Boolean = false,
    @DrawableRes leadingIcon: Int? = null,
    keyboardType: KeyboardType = KeyboardType.Text,
    imeAction: ImeAction = ImeAction.Done,
    onImeAction: () -> Unit = {},
) {
    val interactionSource = remember { MutableInteractionSource() }
    val focused by interactionSource.collectIsFocusedAsState()
    val shape = RoundedCornerShape(PmRadius.Md)
    val borderColor = when {
        isError -> PmColor.LevelError
        focused -> PmColor.Focus
        else -> PmColor.LineStrong
    }
    val textStyle = if (mono) PmType.MonoInput else PmType.Body
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        enabled = enabled,
        singleLine = true,
        textStyle = textStyle.copy(color = if (enabled) PmColor.TextPrimary else PmColor.TextDisabled),
        cursorBrush = SolidColor(PmColor.Focus),
        visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions = KeyboardOptions(
            keyboardType = if (secret) KeyboardType.Password else keyboardType,
            autoCorrectEnabled = false,
            imeAction = imeAction,
        ),
        keyboardActions = KeyboardActions(onAny = { onImeAction() }),
        interactionSource = interactionSource,
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = PmSize.InputHeight),
        decorationBox = { inner ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = PmSize.InputHeight)
                    .clip(shape)
                    .background(PmColor.BgSunken)
                    .border(1.dp, borderColor, shape)
                    .padding(horizontal = 14.dp, vertical = PmSpace.s3),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (leadingIcon != null) {
                    PmIcon(
                        resId = leadingIcon,
                        contentDescription = null,
                        tint = PmColor.TextSecondary,
                        size = 18.dp,
                    )
                    Spacer(modifier = Modifier.width(PmSpace.s3))
                }
                Box(modifier = Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                    if (value.isEmpty()) {
                        Text(
                            text = placeholder,
                            style = PmType.Body.copy(color = PmColor.TextDisabled),
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    inner()
                }
            }
        },
    )
}

/**
 * Real multi-line editor matching android-import.png (fixes B2):
 * full keyboard/IME editing, cursor, selection, scroll, monospace 15sp, radius 14dp.
 */
@Composable
fun PmMultiLineEditor(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    isError: Boolean = false,
    enabled: Boolean = true,
    minHeight: Dp = 184.dp,
    maxHeight: Dp = 320.dp,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val focused by interactionSource.collectIsFocusedAsState()
    val shape = RoundedCornerShape(PmRadius.Button)
    val borderColor = when {
        isError -> PmColor.LevelError
        focused -> PmColor.Focus
        else -> PmColor.LineStrong
    }
    val scrollState = rememberScrollState()
    // Bound the height BEFORE verticalScroll: an unbounded maxHeight inherited
    // from an outer verticalScroll form triggers Compose's infinity-constraints
    // crash ("Vertically scrollable component was measured with an infinity...").
    val resolvedMaxHeight = if (maxHeight < minHeight) minHeight else maxHeight

    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        enabled = enabled,
        singleLine = false,
        textStyle = PmType.MonoInput.copy(
            color = if (enabled) PmColor.TextPrimary else PmColor.TextDisabled,
        ),
        cursorBrush = SolidColor(PmColor.Focus),
        keyboardOptions = KeyboardOptions(
            keyboardType = KeyboardType.Text,
            autoCorrectEnabled = false,
            imeAction = ImeAction.Default,
        ),
        interactionSource = interactionSource,
        modifier = modifier
            .fillMaxWidth()
            .heightIn(min = minHeight, max = resolvedMaxHeight)
            .clip(shape)
            .background(PmColor.MultilineBg)
            .border(1.dp, borderColor, shape)
            .verticalScroll(scrollState)
            .padding(PmSpace.s5),
        decorationBox = { inner ->
            Box(modifier = Modifier.fillMaxWidth()) {
                if (value.isEmpty()) {
                    Text(
                        text = placeholder,
                        style = PmType.MonoInput.copy(color = PmColor.TextDisabled),
                    )
                }
                inner()
            }
        },
    )
}

@Composable
fun PmListEditor(
    items: List<String>,
    placeholder: String,
    emptyText: String,
    invalidText: String,
    duplicateText: String,
    normalize: (String) -> String?,
    onAdd: (String) -> Unit,
    onRemove: (String) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    keyboardType: KeyboardType = KeyboardType.Uri,
) {
    var draft by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    val submit: () -> Unit = {
        val raw = draft.trim()
        if (raw.isNotEmpty()) {
            val normalized = normalize(raw)
            when {
                normalized == null -> error = invalidText
                items.any { it.equals(normalized, ignoreCase = true) } -> error = duplicateText
                else -> {
                    onAdd(normalized)
                    draft = ""
                    error = null
                }
            }
        }
    }
    Column(modifier = modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmTextInput(
                value = draft,
                onValueChange = {
                    draft = it
                    error = null
                },
                placeholder = placeholder,
                isError = error != null,
                enabled = enabled,
                mono = true,
                keyboardType = keyboardType,
                onImeAction = submit,
                modifier = Modifier.weight(1f),
            )
            Spacer(modifier = Modifier.width(PmSpace.s2))
            PmGhostButton(
                label = stringResource(R.string.action_add),
                enabled = enabled && draft.isNotBlank(),
                onClick = submit,
            )
        }
        if (error != null) {
            Spacer(modifier = Modifier.height(PmSpace.s2))
            Text(text = error.orEmpty(), style = PmType.Caption.copy(color = PmColor.StatusDanger))
        }
        Spacer(modifier = Modifier.height(PmSpace.s2))
        if (items.isEmpty()) {
            Text(
                text = emptyText,
                style = PmType.Caption.copy(color = PmColor.TextDisabled),
                modifier = Modifier.padding(vertical = PmSpace.s3),
            )
        } else {
            items.forEachIndexed { idx, item ->
                val removeDesc = stringResource(R.string.a11y_remove_item, item)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = PmSize.TouchTargetMin),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = item,
                        style = PmType.MonoBody,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    PmGhostButton(
                        label = stringResource(R.string.action_remove),
                        enabled = enabled,
                        onClick = { onRemove(item) },
                        modifier = Modifier.semantics { contentDescription = removeDesc },
                    )
                }
                if (idx < items.lastIndex) PmHairlineDivider()
            }
        }
    }
}

@Composable
fun PmMonoBadge(
    text: String,
    modifier: Modifier = Modifier,
    color: Color = PmColor.TextPrimary,
) {
    val shape = RoundedCornerShape(PmRadius.Sm)
    Box(
        modifier = modifier
            .clip(shape)
            .border(1.dp, PmColor.LineStrong, shape)
            .padding(horizontal = PmSpace.s3, vertical = PmSpace.s1),
        contentAlignment = Alignment.Center,
    ) {
        Text(text = text, style = PmType.MonoSmall.copy(color = color), maxLines = 1)
    }
}

@Composable
fun PmStatusWord(
    kind: DotKind,
    text: String,
    modifier: Modifier = Modifier,
) {
    val color = when (kind) {
        DotKind.OK -> PmColor.StatusOk
        DotKind.WARNING -> PmColor.StatusWarning
        DotKind.DANGER -> PmColor.StatusDanger
        else -> PmColor.TextSecondary
    }
    Row(modifier = modifier, verticalAlignment = Alignment.CenterVertically) {
        PmStatusDot(kind = kind, size = 6.dp)
        Spacer(modifier = Modifier.width(PmSpace.s2))
        Text(text = text, style = PmType.Caption.copy(color = color), maxLines = 1)
    }
}

@Composable
fun PmUpdateChip(
    version: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val interactionSource = remember { MutableInteractionSource() }
    val pressed by interactionSource.collectIsPressedAsState()
    val shape = RoundedCornerShape(PmRadius.Tool)
    val a11y = stringResource(R.string.a11y_update_chip, version)
    Row(
        modifier = modifier
            .defaultMinSize(minHeight = PmSize.TouchTargetMin)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClick = onClick,
            )
            .semantics { contentDescription = a11y },
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            modifier = Modifier
                .clip(shape)
                .background(if (pressed) PmColor.SurfaceS3 else PmColor.SurfaceS2)
                .border(1.dp, PmColor.LineStrong, shape)
                .padding(horizontal = PmSpace.s3, vertical = PmSpace.s2),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PmStatusDot(kind = DotKind.OK, size = 6.dp)
            Spacer(modifier = Modifier.width(PmSpace.s2))
            Text(
                text = stringResource(R.string.update_chip, version),
                style = PmType.LabelSmall.copy(color = PmColor.AccentBase),
                maxLines = 1,
            )
        }
    }
}

// ---------------------------------------------------------------------------
// Live traffic / active streams chart matching android-home.png & 02-design.md
// ---------------------------------------------------------------------------

internal object PmSparklineMath {
    const val SCALE_FLOOR_BPS = 8_000.0
    const val SLOTS = 60

    fun scale(rx: List<Double>, tx: List<Double>): Double {
        var peak = 0.0
        for (v in rx) if (v > peak) peak = v
        for (v in tx) if (v > peak) peak = v
        return maxOf(SCALE_FLOOR_BPS, peak * 1.15)
    }

    fun niceMax(peak: Double, floor: Double): Double {
        val raw = max(peak * 1.15, floor)
        val exp = kotlin.math.floor(kotlin.math.log10(raw))
        val base = Math.pow(10.0, exp)
        val norm = raw / base
        val nice = when {
            norm <= 1.2 -> 1.2
            norm <= 2.0 -> 2.0
            norm <= 4.0 -> 4.0
            norm <= 6.0 -> 6.0
            norm <= 8.0 -> 8.0
            else -> 10.0
        }
        return nice * base
    }

    /** Samples occupy the rightmost slots; this fraction has no plotted history. */
    fun leadingEmptyFraction(samples: Int, slots: Int): Float {
        if (samples <= 0) return 1f
        val slotCount = maxOf(slots, samples)
        return if (slotCount <= 1) 1f else (slotCount - samples).toFloat() / (slotCount - 1)
    }

    /** Invert [points] so a tap on a displayed sample selects that sample even with sparse history. */
    fun sampleIndexAt(x: Float, plotWidth: Float, samples: Int, slots: Int): Int? {
        if (samples <= 0 || plotWidth <= 0f) return null
        val slotCount = maxOf(slots, samples)
        val slot = ((x / plotWidth).coerceIn(0f, 1f) * (slotCount - 1)).roundToInt()
        return (slot - slotCount + samples).coerceIn(0, samples - 1)
    }

    fun points(series: List<Double>, slots: Int, width: Float, topY: Float, bottomY: Float, scale: Double): List<Offset> {
        val n = series.size
        if (n == 0) return emptyList()
        val s = maxOf(slots, n)
        val span = bottomY - topY
        return series.mapIndexed { i, raw ->
            val x = if (s <= 1) width else (s - n + i).toFloat() / (s - 1).toFloat() * width
            val v = if (raw.isNaN() || raw < 0.0) 0.0 else raw
            val frac = (v / scale).toFloat().coerceIn(0f, 1f)
            Offset(x, bottomY - frac * span)
        }
    }
}

/**
 * Full dual-series Traffic / Active Streams chart matching android-home.png:
 * - Dashed 1dp gridlines (#3A3A3A, 2/5 dash) with 5 horizontal ticks
 * - 1.65dp RX line (#EAE3D2) and TX line (#E89B72) with 6dp end dots
 * - Interactive tap/drag scrubber inspecting historical sample index
 * - Shows a clear empty gap when history has no points
 */
@Composable
fun PmTrafficChart(
    samples: List<TrafficSampleUi>,
    periodSec: Int,
    showStreams: Boolean,
    serverFilter: String,
    a11yLabel: String,
    modifier: Modifier = Modifier,
    chartHeight: Dp = 156.dp,
    onInspectIndex: ((Int?) -> Unit)? = null,
    allowMainSwipeOnPassiveAreas: Boolean = false,
) {
    val primarySeries = remember(samples, showStreams, serverFilter) {
        samples.map { sample ->
            when {
                showStreams -> sample.activeStreams.toDouble()
                serverFilter.isNotEmpty() -> sample.perServerRxBps[serverFilter] ?: 0.0
                else -> sample.rxBps
            }
        }
    }
    val secondarySeries = remember(samples, showStreams, serverFilter) {
        if (showStreams) emptyList()
        else samples.map { sample ->
            if (serverFilter.isNotEmpty()) sample.perServerTxBps[serverFilter] ?: 0.0
            else sample.txBps
        }
    }

    // Scale in Mbps for throughput or count for streams.
    val toUnit: (Double) -> Double = if (showStreams) {
        { it }
    } else {
        { (it * 8.0) / 1_000_000.0 } // bytes/s -> Mbit/s
    }

    val pUnits = remember(primarySeries, showStreams) { primarySeries.map(toUnit) }
    val sUnits = remember(secondarySeries, showStreams) { secondarySeries.map(toUnit) }
    val peak = remember(pUnits, sUnits) {
        max(pUnits.maxOrNull() ?: 0.0, sUnits.maxOrNull() ?: 0.0)
    }
    val yMax = remember(peak, showStreams) {
        if (showStreams) max(4.0, ceil(peak * 1.25 / 4.0) * 4.0)
        else PmSparklineMath.niceMax(peak, 4.0)
    }
    val slots = remember(periodSec) { periodSec.coerceAtLeast(15) }
    var inspectedIdx by remember { mutableStateOf<Int?>(null) }

    val yLabels = remember(yMax, showStreams) {
        (0..4).map { step ->
            val v = yMax * (4 - step) / 4.0
            when {
                showStreams -> v.roundToInt().toString()
                yMax >= 20.0 -> v.roundToInt().toString()
                else -> String.format(java.util.Locale.US, "%.1f", v)
            }
        }
    }
    val xLabels = remember(periodSec) {
        val quarter = periodSec / 4
        if (periodSec >= 3600) {
            listOf("-60m", "-45m", "-30m", "-15m", "")
        } else if (periodSec >= 300) {
            val mins = periodSec / 60
            listOf("-${mins}m", "-${mins * 3 / 4}m", "-${mins / 2}m", "-${mins / 4}m", "")
        } else {
            listOf("-${periodSec}s", "-${quarter * 3}s", "-${quarter * 2}s", "-${quarter}s", "")
        }
    }
    val nowLabel = stringResource(R.string.chart_now)

    // U5: Clean empty-chart layout without gridlines crossing "Нет данных" / "No data".
    if (pUnits.isEmpty()) {
        val emptyShape = RoundedCornerShape(PmRadius.Md)
        val compactHeight = chartHeight.coerceAtMost(112.dp)
        Box(
            modifier = modifier
                .then(if (allowMainSwipeOnPassiveAreas) Modifier.mainSectionSwipeSpace("main_swipe_chart_empty") else Modifier)
                .fillMaxWidth()
                .heightIn(min = compactHeight)
                .clip(emptyShape)
                .background(PmColor.BgSunken)
                .border(1.dp, PmColor.LineSubtle, emptyShape)
                .semantics { contentDescription = a11yLabel }
                .padding(horizontal = PmSpace.s5, vertical = PmSpace.s4),
            contentAlignment = Alignment.Center,
        ) {
            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(PmSpace.s1),
            ) {
                Text(
                    text = stringResource(R.string.chart_no_data),
                    style = PmType.Label.copy(color = PmColor.TextSecondary),
                    textAlign = TextAlign.Center,
                )
                Text(
                    text = stringResource(R.string.chart_no_data_hint),
                    style = PmType.Caption,
                    textAlign = TextAlign.Center,
                )
            }
        }
        return
    }

    Column(modifier = modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(chartHeight),
        ) {
            // Left Y-axis mono labels.
            Column(
                modifier = Modifier
                    .width(34.dp)
                    .fillMaxHeight()
                    .padding(end = 6.dp)
                    .then(if (allowMainSwipeOnPassiveAreas) Modifier.mainSectionSwipeSpace("main_swipe_chart_value_axis") else Modifier),
                verticalArrangement = Arrangement.SpaceBetween,
                horizontalAlignment = Alignment.End,
            ) {
                yLabels.forEach { label ->
                    Text(text = label, style = PmType.MonoAxis, maxLines = 1)
                }
            }

            // Plot canvas.
            val chartColors = LocalProtomColors.current
            Box(Modifier.weight(1f).fillMaxHeight()) {
                Canvas(
                    modifier = Modifier
                        .fillMaxSize()
                        .testTag("overview_traffic_chart_plot")
                        .semantics { contentDescription = a11yLabel }
                        .pointerInput(pUnits.size, slots) {
                            detectTapGestures { offset ->
                                val idx = PmSparklineMath.sampleIndexAt(offset.x, size.width - 3.dp.toPx(), pUnits.size, slots)
                                inspectedIdx = if (idx == inspectedIdx) null else idx
                                onInspectIndex?.invoke(inspectedIdx)
                            }
                        }
                        .pointerInput(pUnits.size, slots) {
                            detectHorizontalDragGestures(
                                onHorizontalDrag = { change, _ ->
                                    PmSparklineMath.sampleIndexAt(change.position.x, size.width - 3.dp.toPx(), pUnits.size, slots)?.let { idx ->
                                        inspectedIdx = idx
                                        onInspectIndex?.invoke(idx)
                                    }
                                },
                            )
                        },
                ) {
                    val padV = 6.dp.toPx()
                    val topY = padV
                    val bottomY = size.height - padV
                    val span = bottomY - topY
                    val dash = PathEffect.dashPathEffect(floatArrayOf(2.dp.toPx(), 5.dp.toPx()), 0f)
                    val gridStroke = 1.dp.toPx()

                    for (i in 0..4) {
                        val y = topY + span * (i / 4f)
                        drawLine(
                            color = chartColors.grid,
                            start = Offset(0f, y),
                            end = Offset(size.width, y),
                            strokeWidth = gridStroke,
                            pathEffect = dash,
                        )
                    }

                    if (pUnits.isEmpty()) return@Canvas

                    val lineW = 1.65.dp.toPx()
                    val dotRadius = 3.dp.toPx()
                    val pPts = PmSparklineMath.points(pUnits, slots, size.width - dotRadius, topY, bottomY, yMax)
                    val sPts = PmSparklineMath.points(sUnits, slots, size.width - dotRadius, topY, bottomY, yMax)

                    fun drawSeries(pts: List<Offset>, color: Color) {
                        if (pts.isEmpty()) return
                        if (pts.size >= 2) {
                            val path = Path().apply {
                                moveTo(pts.first().x, pts.first().y)
                                for (i in 1 until pts.size) lineTo(pts[i].x, pts[i].y)
                            }
                            drawPath(
                                path = path,
                                color = color,
                                style = Stroke(width = lineW, cap = StrokeCap.Round, join = StrokeJoin.Round),
                            )
                        }
                        val last = pts.last()
                        drawCircle(color = color, radius = dotRadius, center = last)
                    }

                    if (sPts.isNotEmpty()) {
                        drawSeries(sPts, chartColors.txSeries)
                    }
                    drawSeries(pPts, chartColors.rxSeries)

                    val idx = inspectedIdx
                    if (idx != null && idx in pPts.indices) {
                        val x = pPts[idx].x
                        drawLine(
                            color = chartColors.accentBase.copy(alpha = 0.5f),
                            start = Offset(x, topY),
                            end = Offset(x, bottomY),
                            strokeWidth = 1.dp.toPx(),
                        )
                        drawCircle(color = chartColors.rxSeries, radius = 4.dp.toPx(), center = pPts[idx])
                        if (idx in sPts.indices) {
                            drawCircle(color = chartColors.txSeries, radius = 4.dp.toPx(), center = sPts[idx])
                        }
                    }
                }

                if (allowMainSwipeOnPassiveAreas) {
                    val emptyFraction = PmSparklineMath.leadingEmptyFraction(pUnits.size, slots)
                    if (emptyFraction >= 0.25f) {
                        // This transparent sibling is left of the first plotted point, not over data.
                        // Leave a margin so touching close to the oldest point still selects it.
                        Spacer(
                            Modifier.align(AbsoluteAlignment.TopLeft)
                                .fillMaxWidth(emptyFraction)
                                .fillMaxHeight()
                                .absolutePadding(right = 16.dp)
                                .mainSectionSwipeSpace("main_swipe_chart_history_gap"),
                        )
                    }
                }
            }
        }

        Spacer(modifier = Modifier.height(6.dp))
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 34.dp)
                .then(if (allowMainSwipeOnPassiveAreas) Modifier.mainSectionSwipeSpace("main_swipe_chart_time_axis") else Modifier),
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            xLabels.forEachIndexed { i, text ->
                Text(
                    text = if (i == xLabels.lastIndex) nowLabel else text,
                    style = PmType.MonoAxis,
                    maxLines = 1,
                )
            }
        }
    }
}

/**
 * Legacy sparkline retained for backward compatibility.
 */
@Composable
fun PmThroughputSparkline(
    samples: List<TrafficSampleUi>,
    live: Boolean,
    a11yLabel: String,
    modifier: Modifier = Modifier,
) {
    PmTrafficChart(
        samples = samples,
        periodSec = 60,
        showStreams = false,
        serverFilter = "",
        a11yLabel = a11yLabel,
        modifier = modifier,
        chartHeight = 120.dp,
    )
}
