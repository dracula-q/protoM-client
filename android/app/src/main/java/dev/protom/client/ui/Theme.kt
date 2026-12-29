package dev.protom.client.ui

import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.LocalRippleConfiguration
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.protom.client.R
import java.util.Locale

// One settings observer per themed window, not per visible card/disclosure.
internal val LocalPmReducedMotion = staticCompositionLocalOf<Boolean?> { null }

const val THEME_DARK = "dark"
const val THEME_LIGHT = "light"

fun normalizeThemeId(raw: String?): String = when (raw?.trim()?.lowercase(Locale.US)) {
    THEME_LIGHT -> THEME_LIGHT
    else -> THEME_DARK
}

/**
 * Immutable semantic color palette shared 1:1 with Desktop:
 *  - Dark theme: design-handoff/ui/tokens.json
 *  - Light theme "Лён": design-handoff/light/palette.json
 */
@Immutable
data class ProtomColors(
    val id: String,
    val isLight: Boolean,
    val bgBase: Color,
    val bgSunken: Color,
    val surfaceS1: Color,
    val surfaceS2: Color,
    val surfaceS3: Color,
    val surfaceS4: Color,
    val surfacePopover: Color,
    val multilineBg: Color,
    val controlTop: Color,
    val controlBottom: Color,
    val activeControlTop: Color,
    val activeControlBottom: Color,
    val lineSubtle: Color,
    val lineDefault: Color,
    val lineHighlight: Color,
    val lineStrong: Color,
    val lineHover: Color,
    val textPrimary: Color,
    val textSecondary: Color,
    val textAxis: Color,
    val textTertiary: Color,
    val textDisabled: Color,
    val textOnAccent: Color,
    val accentBase: Color,
    val accentHover: Color,
    val accentPressed: Color,
    val accentHighlight: Color,
    val accentEdge: Color,
    val focus: Color,
    val selection: Color,
    val grid: Color,
    val rxSeries: Color,
    val txSeries: Color,
    val scarf: Color,
    val contour: Color,
    val contourDim: Color,
    val spriteOutline: Color,
    val levelInfo: Color,
    val levelDebug: Color,
    val levelWarn: Color,
    val levelError: Color,
    val statusOk: Color,
    val statusWarning: Color,
    val statusDanger: Color,
    val statusDangerLine: Color,
    val statusDangerHover: Color,
    val statusDangerPressed: Color,
    val statusUnknown: Color,
    val switchOffTrack: Color,
    val switchOffKnob: Color,
    val scrim: Color,
)

val DarkProtomColors = ProtomColors(
    id = THEME_DARK,
    isLight = false,
    bgBase = Color(0xFF0A0A0A),
    bgSunken = Color(0xFF060606),
    surfaceS1 = Color(0xFF111111),
    surfaceS2 = Color(0xFF161616),
    surfaceS3 = Color(0xFF1C1C1C),
    surfaceS4 = Color(0xFF232323),
    surfacePopover = Color(0xFF161616),
    multilineBg = Color(0xFF111111),
    controlTop = Color(0xFF222222),
    controlBottom = Color(0xFF151515),
    activeControlTop = Color(0xFF30302F),
    activeControlBottom = Color(0xFF212120),
    lineSubtle = Color(0xFF1F1F1F),
    lineDefault = Color(0xFF2A2A2A),
    lineHighlight = Color(0xFF2E2E2E),
    lineStrong = Color(0xFF3A3A3A),
    lineHover = Color(0xFF4A4A4A),
    textPrimary = Color(0xFFF2F0EB),
    textSecondary = Color(0xFFA8A49C),
    textAxis = Color(0xFF99958E),
    textTertiary = Color(0xFF99958E),
    textDisabled = Color(0xFF77736C),
    textOnAccent = Color(0xFF0A0A0A),
    accentBase = Color(0xFFEAE3D2),
    accentHover = Color(0xFFF1EBDD),
    accentPressed = Color(0xFFDDD3BE),
    accentHighlight = Color(0xFFF7F3EA),
    accentEdge = Color(0xFFC2B89F),
    focus = Color(0xFFEAE3D2),
    selection = Color(0x47EAE3D2),
    grid = Color(0xFF3A3A3A),
    rxSeries = Color(0xFFEAE3D2),
    txSeries = Color(0xFFE89B72),
    scarf = Color(0xFFB94C19),
    contour = Color(0xFF4D3D2D),
    contourDim = Color(0xFF30271F),
    spriteOutline = Color(0x00000000),
    levelInfo = Color(0xFF8BD69A),
    levelDebug = Color(0xFFC6AFE8),
    levelWarn = Color(0xFFF2CE68),
    levelError = Color(0xFFFF8278),
    statusOk = Color(0xFFEAE3D2),
    statusWarning = Color(0xFFF2CE68),
    statusDanger = Color(0xFFFF8278),
    statusDangerLine = Color(0xFF4D2421),
    statusDangerHover = Color(0xFF241312),
    statusDangerPressed = Color(0xFF2F1816),
    statusUnknown = Color(0xFF77736C),
    switchOffTrack = Color(0xFF2A2A2A),
    switchOffKnob = Color(0xFFA8A49C),
    scrim = Color(0xB8000000),
)

/**
 * Exact Light Theme "Лён" tokens from design-handoff/light/palette.json.
 */
val LightProtomColors = ProtomColors(
    id = THEME_LIGHT,
    isLight = true,
    bgBase = Color(0xFFF8F5ED),
    bgSunken = Color(0xFFFFFEFA),
    surfaceS1 = Color(0xFFFFFCF6),
    surfaceS2 = Color(0xFFEEE9DE),
    surfaceS3 = Color(0xFFF1EBDD),
    surfaceS4 = Color(0xFFE9DECA),
    surfacePopover = Color(0xFFFFFCF6),
    multilineBg = Color(0xFFFFFEFA),
    controlTop = Color(0xFFFFFEFB),
    controlBottom = Color(0xFFF4EFE5),
    activeControlTop = Color(0xFFF1E8D8),
    activeControlBottom = Color(0xFFE8DDC9),
    lineSubtle = Color(0xFFE9E3D7),
    lineDefault = Color(0xFFDED7C8),
    lineHighlight = Color(0xFFDED7C8),
    lineStrong = Color(0xFF827969),
    lineHover = Color(0xFF716650),
    textPrimary = Color(0xFF28231D),
    textSecondary = Color(0xFF625B51),
    textAxis = Color(0xFF686155),
    textTertiary = Color(0xFF686155),
    textDisabled = Color(0xFF82796C),
    textOnAccent = Color(0xFFFFFBF2),
    accentBase = Color(0xFF392F26),
    accentHover = Color(0xFF493B30),
    accentPressed = Color(0xFF2C241E),
    accentHighlight = Color(0xFF594739),
    accentEdge = Color(0xFF30271E),
    focus = Color(0xFF80512F),
    selection = Color(0xFFEBD3B3),
    grid = Color(0xFFCFC6B6),
    rxSeries = Color(0xFF15645C),
    txSeries = Color(0xFF9D4422),
    scarf = Color(0xFFB94C19),
    contour = Color(0xFFCBB796),
    contourDim = Color(0xFFE0D3BF),
    spriteOutline = Color(0xFF856B52),
    levelInfo = Color(0xFF28623E),
    levelDebug = Color(0xFF684B97),
    levelWarn = Color(0xFF885400),
    levelError = Color(0xFFAA332D),
    statusOk = Color(0xFF392F26),
    statusWarning = Color(0xFF885400),
    statusDanger = Color(0xFFAA332D),
    statusDangerLine = Color(0xFFD6A39E),
    statusDangerHover = Color(0xFFFAF0EE),
    statusDangerPressed = Color(0xFFF3DFDC),
    statusUnknown = Color(0xFF82796C),
    switchOffTrack = Color(0xFF827969),
    switchOffKnob = Color(0xFFFFFEFA),
    scrim = Color(0x6628231D),
)

fun protomColorsFor(themeId: String?): ProtomColors =
    if (normalizeThemeId(themeId) == THEME_LIGHT) LightProtomColors else DarkProtomColors

val LocalProtomColors = staticCompositionLocalOf { DarkProtomColors }

/**
 * Theme-aware semantic color accessors backed by LocalProtomColors so every
 * screen and widget updates immediately on live theme switches without restart.
 */
object PmColor {
    val IsLight: Boolean @Composable @ReadOnlyComposable get() = LocalProtomColors.current.isLight

    val BgBase: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.bgBase
    val BgSunken: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.bgSunken

    val SurfaceS1: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.surfaceS1
    val SurfaceS2: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.surfaceS2
    val SurfaceS3: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.surfaceS3
    val SurfaceS4: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.surfaceS4
    val SurfacePopover: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.surfacePopover
    val MultilineBg: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.multilineBg

    val ControlTop: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.controlTop
    val ControlBottom: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.controlBottom
    val ActiveControlTop: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.activeControlTop
    val ActiveControlBottom: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.activeControlBottom

    val LineSubtle: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.lineSubtle
    val LineDefault: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.lineDefault
    val LineHighlight: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.lineHighlight
    val LineStrong: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.lineStrong
    val LineHover: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.lineHover

    val TextPrimary: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.textPrimary
    val TextSecondary: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.textSecondary
    val TextAxis: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.textAxis
    val TextTertiary: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.textTertiary
    val TextDisabled: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.textDisabled
    val TextOnAccent: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.textOnAccent

    val AccentBase: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.accentBase
    val AccentHover: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.accentHover
    val AccentPressed: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.accentPressed
    val AccentHighlight: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.accentHighlight
    val AccentEdge: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.accentEdge

    val Focus: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.focus
    val Selection: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.selection
    val Grid: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.grid

    val RxSeries: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.rxSeries
    val TxSeries: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.txSeries
    val Scarf: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.scarf
    val Contour: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.contour
    val ContourDim: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.contourDim
    val SpriteOutline: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.spriteOutline

    val LevelInfo: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.levelInfo
    val LevelDebug: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.levelDebug
    val LevelWarn: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.levelWarn
    val LevelError: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.levelError

    val StatusOk: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusOk
    val StatusWarning: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusWarning
    val StatusDanger: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusDanger
    val StatusDangerLine: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusDangerLine
    val StatusDangerHover: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusDangerHover
    val StatusDangerPressed: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusDangerPressed
    val StatusUnknown: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.statusUnknown

    val SwitchOffTrack: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.switchOffTrack
    val SwitchOffKnob: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.switchOffKnob
    val Scrim: Color @Composable @ReadOnlyComposable get() = LocalProtomColors.current.scrim
}

object PmFont {
    val Sans = FontFamily(
        Font(R.font.inter_regular, FontWeight.Normal),
        Font(R.font.inter_medium, FontWeight.Medium),
        Font(R.font.inter_semibold, FontWeight.SemiBold),
    )
    val Mono = FontFamily(
        Font(R.font.jetbrains_mono_regular, FontWeight.Normal),
        Font(R.font.jetbrains_mono_medium, FontWeight.Medium),
    )
}

private val PmPlatformTextStyle = PlatformTextStyle(includeFontPadding = false)
private val PmLineHeightStyle = LineHeightStyle(
    alignment = LineHeightStyle.Alignment.Center,
    trim = LineHeightStyle.Trim.None,
)

private fun pmStyle(
    family: FontFamily,
    weight: FontWeight,
    sizeSp: Float,
    lineHeightSp: Float,
    trackingSp: Float = 0f,
    color: Color,
    tabular: Boolean = false,
): TextStyle = TextStyle(
    fontFamily = family,
    fontWeight = weight,
    fontSize = sizeSp.sp,
    lineHeight = lineHeightSp.sp,
    letterSpacing = trackingSp.sp,
    color = color,
    fontFeatureSettings = if (tabular) "tnum" else null,
    platformStyle = PmPlatformTextStyle,
    lineHeightStyle = PmLineHeightStyle,
)

/**
 * Android typography scale per 02-design.md:
 * Heading 26/32, Profile 30/36, Section 16-18/24, Body 14-16/20-24, Caption 12-13/16-18.
 * All sizes use sp so system font scaling is respected cleanly, and colors resolve
 * live from LocalProtomColors.
 */
object PmType {
    val Wordmark: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 26f, 32f, -0.3f, LocalProtomColors.current.accentBase)
    val PageTitle: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 26f, 32f, -0.3f, LocalProtomColors.current.accentBase)
    val ProfileName: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 30f, 36f, -0.4f, LocalProtomColors.current.textPrimary)
    val StatValue: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 20f, 26f, -0.2f, LocalProtomColors.current.textPrimary, tabular = true)
    val Section: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 17f, 24f, -0.1f, LocalProtomColors.current.textPrimary)
    val SectionSmall: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 16f, 22f, -0.05f, LocalProtomColors.current.textPrimary)
    val Title: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 20f, 26f, -0.2f, LocalProtomColors.current.textPrimary)
    val Heading: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 16f, 24f, -0.05f, LocalProtomColors.current.textPrimary)
    val State: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 14f, 20f, 0f, LocalProtomColors.current.accentBase)
    val ButtonPrimary: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 15f, 20f, 0f, LocalProtomColors.current.textOnAccent)
    val ButtonSecondary: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.SemiBold, 15f, 20f, 0f, LocalProtomColors.current.accentBase)
    val BodyLarge: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Normal, 16f, 24f, 0f, LocalProtomColors.current.textPrimary)
    val Body: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Normal, 15f, 22f, 0f, LocalProtomColors.current.textPrimary)
    val BodySmall: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Normal, 14f, 20f, 0f, LocalProtomColors.current.textPrimary)
    val Label: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Medium, 14f, 20f, 0f, LocalProtomColors.current.textPrimary)
    val LabelSmall: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Medium, 13f, 18f, 0f, LocalProtomColors.current.textSecondary)
    val NavLabel: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Medium, 12f, 16f, 0f, LocalProtomColors.current.textSecondary)
    val Caption: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Normal, 13f, 18f, 0f, LocalProtomColors.current.textSecondary)
    val CaptionSmall: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Normal, 12f, 16f, 0f, LocalProtomColors.current.textSecondary)
    val Overline: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Sans, FontWeight.Medium, 12f, 16f, 0.72f, LocalProtomColors.current.textSecondary)

    val MonoDisplay: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 20f, 26f, 0f, LocalProtomColors.current.textPrimary, tabular = true)
    val MonoState: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 12f, 18f, 0f, LocalProtomColors.current.textSecondary, tabular = true)
    val MonoInput: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 15f, 22f, 0f, LocalProtomColors.current.textPrimary)
    val MonoBody: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 13f, 18f, 0f, LocalProtomColors.current.textPrimary, tabular = true)
    val MonoReport: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 12f, 18f, 0f, LocalProtomColors.current.textPrimary, tabular = true)
    val MonoSmall: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 12f, 16f, 0f, LocalProtomColors.current.textSecondary, tabular = true)
    val MonoAxis: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 11f, 16f, 0f, LocalProtomColors.current.textAxis, tabular = true)
    val MonoUnit: TextStyle @Composable @ReadOnlyComposable get() =
        pmStyle(PmFont.Mono, FontWeight.Normal, 13f, 18f, 0f, LocalProtomColors.current.textSecondary)
}

object PmSpace {
    val s0 = 0.dp
    val s1 = 2.dp
    val s2 = 4.dp
    val s3 = 8.dp
    val s4 = 12.dp
    val s5 = 16.dp
    val s6 = 20.dp
    val s7 = 24.dp
    val s8 = 32.dp
    val s9 = 40.dp
    val s10 = 48.dp
    val s11 = 64.dp
}

object PmRadius {
    val Xs = 2.dp
    val Sm = 6.dp
    val Segment = 10.dp
    val Tool = 10.dp
    val Md = 12.dp
    val Button = 14.dp
    val Lg = 16.dp
    val Card = 16.dp
}

object PmSize {
    val TopBarHeight = 56.dp
    val DividerHeight = 1.dp
    val BannerMinHeight = 48.dp
    val ConnectKeyHeight = 48.dp
    val PrimaryButtonHeight = 48.dp
    val ButtonHeight = 48.dp
    val ToolButtonSize = 32.dp
    val InputHeight = 44.dp
    val SegmentedHeight = 44.dp
    val TelemetryRowHeight = 40.dp
    val SheetHeaderHeight = 56.dp
    val ProfileRowHeight = 58.dp
    val ServerRowHeight = 56.dp
    val GhostHeight = 36.dp
    val TouchTargetMin = 48.dp
    val BottomBarHeight = 68.dp
    val NavRailWidth = 96.dp
    val IconSize = 20.dp
    val NavIconSize = 22.dp
    val ContentMaxWidth = 1200.dp
}

object PmMotion {
    const val PressMs = 80
    const val HoverMs = 120
    const val SliderMs = 200
    const val DropdownMs = 160
    const val RouteMs = 260
    const val DropMs = 180
    const val ChartMs = 240
    const val BlinkMs = 120
}

private val ProtomDarkScheme = darkColorScheme(
    background = DarkProtomColors.bgBase,
    onBackground = DarkProtomColors.textPrimary,
    surface = DarkProtomColors.surfaceS1,
    onSurface = DarkProtomColors.textPrimary,
    surfaceVariant = DarkProtomColors.surfaceS2,
    onSurfaceVariant = DarkProtomColors.textSecondary,
    primary = DarkProtomColors.accentBase,
    onPrimary = DarkProtomColors.textOnAccent,
    outline = DarkProtomColors.lineStrong,
    outlineVariant = DarkProtomColors.lineDefault,
    error = DarkProtomColors.statusDanger,
    onError = DarkProtomColors.textOnAccent,
)

private val ProtomLightScheme = lightColorScheme(
    background = LightProtomColors.bgBase,
    onBackground = LightProtomColors.textPrimary,
    surface = LightProtomColors.surfaceS1,
    onSurface = LightProtomColors.textPrimary,
    surfaceVariant = LightProtomColors.surfaceS2,
    onSurfaceVariant = LightProtomColors.textSecondary,
    primary = LightProtomColors.accentBase,
    onPrimary = LightProtomColors.textOnAccent,
    outline = LightProtomColors.lineStrong,
    outlineVariant = LightProtomColors.lineDefault,
    error = LightProtomColors.statusDanger,
    onError = LightProtomColors.textOnAccent,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProtomTheme(
    theme: String = THEME_DARK,
    content: @Composable () -> Unit,
) {
    val colors = protomColorsFor(theme)
    val colorScheme = if (colors.isLight) ProtomLightScheme else ProtomDarkScheme
    val selectionColors = TextSelectionColors(
        handleColor = colors.focus,
        backgroundColor = colors.selection,
    )
    MaterialTheme(colorScheme = colorScheme) {
        CompositionLocalProvider(
            LocalProtomColors provides colors,
            LocalPmReducedMotion provides observeSystemReducedMotion(),
            LocalRippleConfiguration provides null,
            LocalContentColor provides colors.textPrimary,
            LocalTextSelectionColors provides selectionColors,
            content = content,
        )
    }
}
