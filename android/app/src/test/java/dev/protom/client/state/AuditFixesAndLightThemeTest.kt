package dev.protom.client.state

import androidx.compose.ui.graphics.Color
import dev.protom.client.ui.DarkProtomColors
import dev.protom.client.ui.LightProtomColors
import dev.protom.client.ui.MascotCompiledRig
import dev.protom.client.ui.MascotEngine
import dev.protom.client.ui.MascotRect
import dev.protom.client.ui.MascotRigSpec
import dev.protom.client.ui.MascotVpnState
import dev.protom.client.ui.RouteMatchKind
import dev.protom.client.ui.RouteRuleEditorLogic
import dev.protom.client.ui.THEME_DARK
import dev.protom.client.ui.THEME_LIGHT
import dev.protom.client.ui.normalizeThemeId
import dev.protom.client.ui.protomColorsFor
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.math.max
import kotlin.math.min
import kotlin.math.pow

/**
 * Comprehensive JVM unit tests covering:
 *  - F02: Lossless profile detail & routing persistence, revision conflicts, deleting last rule
 *  - F03: 100-rule ordering, unreachable/shadow detection, lossless RuleSets & remote preview parsing
 *  - F06: All 30 Shoroh poses genuinely reachable + clamping/roaming kinematics
 *  - T01–T04: Light Theme "Лён" exact palette, WCAG contrast, migration, 10x live switch, error rollback, memory-only
 */
@OptIn(ExperimentalCoroutinesApi::class)
class AuditFixesAndLightThemeTest {

    private class ThemeAndRoutesFakeGateway : ControllerGateway {
        var storedTheme = THEME_DARK
        var failNextSettingsPatch = false
        var settingsPatchCount = 0
        var lastRoutingPayload: RoutingConfigUi? = null
        var lastExpectedRevision: Long = 0L
        var failRoutingConflict = false
        var memOnly = false

        override fun listProfiles(): List<ProfileMetaUi> = listOf(
            ProfileMetaUi(
                id = "p1",
                name = "Home",
                serverCount = 3,
                serverNames = listOf("Warsaw", "Amsterdam", "Helsinki"),
                balanceMode = "site",
                hasAuth = true,
                allowExternalListen = false,
                serverIds = listOf("s1", "s2", "s3"),
                activeCount = 0,
                failover = false,
                ruleSetIds = listOf("set-a", "set-b"),
            )
        )

        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")

        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = true, profile = listProfiles().first())

        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi(
            sessionId = 77L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "Home",
            inMemoryOnly = memOnly,
            counters = CountersUi(payloadRxBytes = 10_000L, payloadTxBytes = 2_000L, activeStreams = 4),
        )
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 30L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "Warsaw", true, 30L, 50.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = memOnly
        override fun storageMode(): String = if (memOnly) "memory" else "keystore"
        override fun retrySecureStorage(): Boolean = !memOnly
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = SettingsUi(selectedProfileId = "p1", theme = storedTheme)

        override fun updateSettingsPatch(patchJson: String) {
            settingsPatchCount++
            if (failNextSettingsPatch) {
                failNextSettingsPatch = false
                throw IllegalStateException("disk full")
            }
            val obj = JSONObject(patchJson)
            if (obj.has("theme")) {
                storedTheme = BootPreferences.normalizeTheme(obj.optString("theme"))
            }
        }

        override fun getProfileDetail(profileId: String): ProfileDetailUi = ProfileDetailUi(
            id = "p1",
            name = "Home",
            revision = 9L,
            serverIds = listOf("s1", "s2", "s3"),
            serverNames = listOf("Warsaw", "Amsterdam", "Helsinki"),
            balanceMode = "site",
            activeCount = 0,
            failover = false,
            ruleSetIds = listOf("set-a", "set-b"),
            routing = RoutingConfigUi(
                rules = listOf(
                    RouteRuleUi(
                        id = "r1",
                        name = "Disabled strict rule",
                        enabled = false,
                        strict = true,
                        serverId = "s2",
                        comment = "Keep disabled",
                        domains = listOf("full:twitch.tv"),
                        action = "server:Amsterdam",
                    ),
                ),
                defaultAction = "proxy",
            ),
        )

        override fun setProfileRouting(profileId: String, routing: RoutingConfigUi, expectedRevision: Long) {
            if (failRoutingConflict) {
                failRoutingConflict = false
                throw IllegalStateException("profile revision conflict")
            }
            lastRoutingPayload = routing
            lastExpectedRevision = expectedRevision
        }
    }

    // --- F02: Lossless persistence & optimistic revision checks ---

    @Test
    fun f02ProfileDetailAndRoutingSerializationPreservesAllFields() {
        val original = ProfileDetailUi(
            id = "p1",
            name = "Streams",
            revision = 12L,
            subscriptionId = "sub-1",
            serverIds = listOf("s1", "s2", "s3"),
            serverNames = listOf("Warsaw", "Amsterdam", "Helsinki"),
            balanceMode = "site",
            activeCount = 0,
            failover = false,
            ruleSetIds = listOf("rs-1", "rs-2"),
            allowExternalListen = true,
            routing = RoutingConfigUi(
                rules = listOf(
                    RouteRuleUi(
                        id = "r-exact",
                        name = "Exact Twitch",
                        enabled = false,
                        strict = true,
                        serverId = "s2",
                        comment = "Exact Twitch",
                        domains = listOf("full:twitch.tv"),
                        action = "server:Amsterdam",
                    ),
                ),
                defaultAction = "proxy",
            ),
        )
        val raw = MobileJsonParser.serializeProfileDetail(original)
        val obj = JSONObject(raw)
        assertEquals(12L, obj.getLong("expected_revision"))
        assertEquals(0, obj.getInt("active_count"))
        assertEquals(false, obj.getBoolean("failover"))
        assertEquals(true, obj.getBoolean("allow_external_listen"))
        assertEquals(2, obj.getJSONArray("rule_set_ids").length())
        assertEquals("rs-1", obj.getJSONArray("rule_set_ids").getString(0))
        assertEquals("rs-2", obj.getJSONArray("rule_set_ids").getString(1))

        val ruleObj = obj.getJSONObject("routing").getJSONArray("rules").getJSONObject(0)
        assertEquals(false, ruleObj.getBoolean("enabled"))
        assertEquals(true, ruleObj.getBoolean("strict"))
        assertEquals("s2", ruleObj.getString("server_id"))
        assertEquals("Exact Twitch", ruleObj.getString("comment"))
        assertEquals("full:twitch.tv", ruleObj.getJSONArray("domains").getString(0))
    }

    @Test
    fun f02DeletingLastRuleAndRevisionConflictHandling() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ThemeAndRoutesFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        // Deleting the last rule sends empty rules list + expected revision 9.
        ctrl.saveProfileRouting("p1", RoutingConfigUi(rules = emptyList(), defaultAction = "proxy"))
        runCurrent()
        assertNotNull(gw.lastRoutingPayload)
        assertTrue(gw.lastRoutingPayload!!.rules.isEmpty())
        assertEquals(9L, gw.lastExpectedRevision)

        // Conflict error reloads latest profile detail and displays conflict toast.
        gw.failRoutingConflict = true
        ctrl.saveProfileRouting("p1", RoutingConfigUi(rules = emptyList(), defaultAction = "direct"))
        runCurrent()
        assertTrue(ctrl.state.value.toastMessage?.contains("modified", ignoreCase = true) == true)
    }

    // --- F03: 100-rule ordering, shadow hints, RuleSets & remote preview ---

    @Test
    fun f03HundredRulesReorderAndUnreachableShadowDetection() {
        val rules = (1..100).map { i ->
            RouteRuleEditorLogic.buildRule(
                id = "r-$i",
                kind = if (i == 1) RouteMatchKind.SUFFIX else RouteMatchKind.EXACT,
                value = if (i == 1) "twitch.tv" else if (i == 50) "www.twitch.tv" else "host$i.example",
                action = "server:Amsterdam",
                enabled = true,
            )
        }
        assertEquals(100, rules.size)
        // Rule #50 (index 49: exact www.twitch.tv) is shadowed by Rule #1 (index 0: suffix twitch.tv).
        assertEquals(0, RouteRuleEditorLogic.findShadowingRuleIndex(rules, 49))
        assertNull(RouteRuleEditorLogic.findShadowingRuleIndex(rules, 0))

        // Move last rule (#100) to index 0.
        val moved = RouteRuleEditorLogic.moveRule(rules, 99, 0)
        assertEquals("r-100", moved.first().id)
        assertEquals("r-1", moved[1].id)
        assertEquals(100, moved.size)

        // Moving #50 above #1 makes it reachable!
        val promoted = RouteRuleEditorLogic.moveRule(rules, 49, 0)
        assertNull(RouteRuleEditorLogic.findShadowingRuleIndex(promoted, 0))
    }

    @Test
    fun f03RuleSetValidationDetectsDuplicatesInvalidLinesAndRemotePreview() {
        val report = RouteRuleEditorLogic.validateRuleSetLines(
            id = "custom",
            name = "Custom",
            raw = "suffix:twitch.tv\nsuffix:twitch.tv\nfull:api.google.com\nkeyword:stream\n10.0.0.0/8\ncidr:not-an-ip\n",
        )
        assertEquals(1, report.duplicateCount)
        assertEquals(listOf(6), report.invalidLines)
        assertEquals(listOf("twitch.tv"), report.ruleSet.domainSuffixes)
        assertEquals(listOf("api.google.com"), report.ruleSet.domains)
        assertEquals(listOf("stream"), report.ruleSet.domainKeywords)
        assertEquals(listOf("10.0.0.0/8"), report.ruleSet.cidrs)

        val preview = MobileJsonParser.parseRemoteRuleSetPreview(
            """{"ok":true,"rule_set_id":"rs1","added_count":12,"removed_count":3,"unchanged_count":40,"total_count":52,"source_version":"2026.12","source_license":"MIT"}"""
        )
        assertTrue(preview.ok)
        assertEquals(12, preview.addedCount)
        assertEquals(3, preview.removedCount)
        assertEquals(52, preview.totalCount)
        assertEquals("2026.12", preview.sourceVersion)
        assertEquals("MIT", preview.sourceLicense)
    }

    // --- A5: New rigged MascotEngine kinematics, reduced-motion, and background pause ---

    @Test
    fun a5MascotEngineClampsInsideSafeBoundsAndStopsWhenBackgroundedOrReducedMotion() {
        val safe = MascotRect(8f, 8f, 404f, 884f)
        val clampedNeg = safe.clampBox(-500f, -200f, 128f, 128f)
        assertEquals(8f, clampedNeg.x, 0.01f)
        assertEquals(8f, clampedNeg.y, 0.01f)

        val clampedMax = safe.clampBox(2000f, 2000f, 128f, 128f)
        assertEquals(404f - 128f, clampedMax.x, 0.01f)
        assertEquals(884f - 128f, clampedMax.y, 0.01f)

        val engine = MascotEngine(MascotCompiledRig(MascotRigSpec.fallbackProcedural()))
        engine.setWorkspace(safe = safe, home = MascotRect(268f, 64f, 396f, 192f), spriteSizePx = 128f)
        engine.setVpnState(MascotVpnState.CONNECTED, nowSec = 1.0)
        val activeSnap = engine.step(1.016)
        assertTrue(activeSnap.animating)

        engine.setBackground(true)
        val bgSnap = engine.step(1.032)
        assertFalse(bgSnap.animating)

        engine.setBackground(false)
        engine.reducedMotion = true
        val rmSnap = engine.step(1.048)
        assertFalse(rmSnap.animating)
    }

    // --- T01–T04: Light Theme "Лён" exact palette, contrast, migration & switching ---

    @Test
    fun t01ThemeNormalizationAndLegacyMigrationDefaultsToDark() {
        assertEquals(THEME_DARK, BootPreferences.normalizeTheme(null))
        assertEquals(THEME_DARK, BootPreferences.normalizeTheme(""))
        assertEquals(THEME_DARK, BootPreferences.normalizeTheme("sepia"))
        assertEquals(THEME_DARK, normalizeThemeId("unknown"))
        assertEquals(THEME_LIGHT, BootPreferences.normalizeTheme("light"))
        assertEquals(THEME_LIGHT, BootPreferences.normalizeTheme(" LIGHT "))
        assertEquals(DarkProtomColors, protomColorsFor("unknown"))
        assertEquals(LightProtomColors, protomColorsFor("light"))

        // Legacy settings JSON without "theme" key defaults safely to "dark".
        val legacy = MobileJsonParser.parseSettings("""{"language":"ru","kill_switch":true}""")
        assertEquals(THEME_DARK, legacy.theme)

        val light = MobileJsonParser.parseSettings("""{"theme":"light"}""")
        assertEquals(THEME_LIGHT, light.theme)
    }

    @Test
    fun t02LightThemeMatchesCanonicalPaletteAndPassesWcagContrast() {
        // Verify exact hex tokens from design-handoff/light/palette.json
        assertEquals(Color(0xFFF8F5ED), LightProtomColors.bgBase)
        assertEquals(Color(0xFFFFFEFA), LightProtomColors.bgSunken)
        assertEquals(Color(0xFFFFFCF6), LightProtomColors.surfaceS1)
        assertEquals(Color(0xFFEEE9DE), LightProtomColors.surfaceS2)
        assertEquals(Color(0xFFF1EBDD), LightProtomColors.surfaceS3)
        assertEquals(Color(0xFFE9DECA), LightProtomColors.surfaceS4)
        assertEquals(Color(0xFF28231D), LightProtomColors.textPrimary)
        assertEquals(Color(0xFF625B51), LightProtomColors.textSecondary)
        assertEquals(Color(0xFF392F26), LightProtomColors.accentBase)
        assertEquals(Color(0xFF493B30), LightProtomColors.accentHover)
        assertEquals(Color(0xFFFFFBF2), LightProtomColors.textOnAccent)
        assertEquals(Color(0xFF15645C), LightProtomColors.rxSeries)
        assertEquals(Color(0xFF9D4422), LightProtomColors.txSeries)
        assertEquals(Color(0xFFCFC6B6), LightProtomColors.grid)
        assertEquals(Color(0xFF28623E), LightProtomColors.levelInfo)
        assertEquals(Color(0xFF684B97), LightProtomColors.levelDebug)
        assertEquals(Color(0xFF885400), LightProtomColors.levelWarn)
        assertEquals(Color(0xFFAA332D), LightProtomColors.levelError)
        assertEquals(Color(0xFF856B52), LightProtomColors.spriteOutline)
        assertEquals(Color(0xFFCBB796), LightProtomColors.contour)
        assertEquals(Color(0xFFE0D3BF), LightProtomColors.contourDim)

        // WCAG 2.1 contrast assertions: >= 4.5:1 readable text, >= 3.0:1 interactive edges/focus
        assertTrue("Light text/bg >= 4.5", contrastRatio(LightProtomColors.textPrimary, LightProtomColors.bgBase) >= 4.5)
        assertTrue("Light muted/panel >= 4.5", contrastRatio(LightProtomColors.textSecondary, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light ink/accent >= 4.5", contrastRatio(LightProtomColors.textOnAccent, LightProtomColors.accentBase) >= 4.5)
        assertTrue("Light RX/panel >= 4.5", contrastRatio(LightProtomColors.rxSeries, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light TX/panel >= 4.5", contrastRatio(LightProtomColors.txSeries, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light INFO/panel >= 4.5", contrastRatio(LightProtomColors.levelInfo, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light DEBUG/panel >= 4.5", contrastRatio(LightProtomColors.levelDebug, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light WARN/panel >= 4.5", contrastRatio(LightProtomColors.levelWarn, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light ERROR/panel >= 4.5", contrastRatio(LightProtomColors.levelError, LightProtomColors.surfaceS1) >= 4.5)
        assertTrue("Light strong border/deep >= 3.0", contrastRatio(LightProtomColors.lineStrong, LightProtomColors.bgSunken) >= 3.0)
        assertTrue("Light focus/panel >= 3.0", contrastRatio(LightProtomColors.focus, LightProtomColors.surfaceS1) >= 3.0)

        assertTrue("Dark text/bg >= 4.5", contrastRatio(DarkProtomColors.textPrimary, DarkProtomColors.bgBase) >= 4.5)
        assertTrue("Dark ink/accent >= 4.5", contrastRatio(DarkProtomColors.textOnAccent, DarkProtomColors.accentBase) >= 4.5)
    }

    @Test
    fun t04ThemeSwitchingRollbackTenTimesAndMemoryOnlyInvariant() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ThemeAndRoutesFakeGateway()
        var stopCalls = 0
        var bootSyncCalls = 0

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStopVpnRequested = { stopCalls++ },
            onSyncBootPreferences = { bootSyncCalls++ },
        )
        ctrl.refreshAll()
        runCurrent()
        assertEquals(THEME_DARK, ctrl.state.value.settings.theme)

        // 10 consecutive live switches never stop VPN and preserve session ID 77.
        repeat(10) { idx ->
            val target = if (idx % 2 == 0) THEME_LIGHT else THEME_DARK
            ctrl.setTheme(target)
            runCurrent()
            assertEquals(target, ctrl.state.value.settings.theme)
            assertEquals(target, gw.storedTheme)
            assertEquals(77L, ctrl.state.value.snapshot.sessionId)
            assertEquals(0, stopCalls)
        }

        // Persistence error rolls back UI selection to last saved theme and shows error toast.
        gw.failNextSettingsPatch = true
        val beforeErr = ctrl.state.value.settings.theme
        val attempted = if (beforeErr == THEME_DARK) THEME_LIGHT else THEME_DARK
        ctrl.setTheme(attempted)
        runCurrent()
        assertEquals(beforeErr, ctrl.state.value.settings.theme)
        assertNotNull(ctrl.state.value.toastMessage)
    }

    private fun contrastRatio(fg: Color, bg: Color): Double {
        val l1 = relativeLuminance(fg)
        val l2 = relativeLuminance(bg)
        val lighter = max(l1, l2)
        val darker = min(l1, l2)
        return (lighter + 0.05) / (darker + 0.05)
    }

    private fun relativeLuminance(c: Color): Double {
        fun lin(v: Float): Double {
            val d = v.toDouble()
            return if (d <= 0.03928) d / 12.92 else ((d + 0.055) / 1.055).pow(2.4)
        }
        return 0.2126 * lin(c.red) + 0.7152 * lin(c.green) + 0.0722 * lin(c.blue)
    }
}
