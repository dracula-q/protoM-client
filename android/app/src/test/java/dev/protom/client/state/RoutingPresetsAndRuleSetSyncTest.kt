package dev.protom.client.state

import dev.protom.client.ui.RouteMatchKind
import dev.protom.client.ui.RouteRuleEditorLogic
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class RoutingPresetsAndRuleSetSyncTest {

    private class PresetsFakeGateway : ControllerGateway {
        var mirror = "direct"
        var failMirror = false
        var activePreset = "preset-global-proxy"
        var defaultAction = "proxy"
        var iranAttached = false
        var iranEnabled = false
        var lastRemotePreviewUrl: String? = null
        var lastRemoteApplyUrl: String? = null

        override fun listProfiles(): List<ProfileMetaUi> = listOf(
            ProfileMetaUi(
                id = "p1",
                name = "Home",
                serverCount = 1,
                serverNames = listOf("Warsaw"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = false,
                serverIds = listOf("s1"),
                ruleSetIds = buildList {
                    add("builtin-bypass-lan")
                    if (iranAttached) add("builtin-bypass-iran")
                },
                defaultRouteAction = defaultAction,
            )
        )

        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")

        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = true, profile = listProfiles().first())

        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi(
            sessionId = 42L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "Home",
        )
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 20L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "Warsaw", true, 20L, 60.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = SettingsUi(
            selectedProfileId = "p1",
            ruleSetMirror = mirror,
        )

        override fun getProfileDetail(profileId: String): ProfileDetailUi = ProfileDetailUi(
            id = "p1",
            name = "Home",
            revision = 3L,
            serverIds = listOf("s1"),
            serverNames = listOf("Warsaw"),
            balanceMode = "single",
            defaultRouteAction = defaultAction,
            activePresetId = activePreset,
            routing = RoutingConfigUi(defaultAction = defaultAction),
        )

        override fun listRoutingPresets(): List<RoutingPresetUi> = RouteRuleEditorLogic.DEFAULT_ROUTING_PRESETS

        override fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> {
            val status = when {
                iranAttached && iranEnabled -> "active"
                iranAttached && !iranEnabled -> "attached_disabled"
                else -> "not_attached"
            }
            return listOf(
                RuleSetUi(
                    id = "builtin-bypass-iran",
                    name = "Bypass Iran (GeoSite + GeoIP IR)",
                    builtIn = true,
                    enabled = iranEnabled,
                    defaultAction = "direct",
                    attachmentStatus = status,
                    domainSuffixes = listOf("ir"),
                    remoteUrls = listOf(
                        "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ir.json",
                        "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ir.json",
                    ),
                    coverageSummary = "Offline starter (.ir suffixes); 1-click update fetches full GeoIP+GeoSite.",
                    coverageSummaryEn = "Offline starter (.ir suffixes); 1-click update fetches full GeoIP+GeoSite.",
                    coverageSummaryRu = "Стартовый набор (.ir); обновление в 1 клик загрузит полную базу GeoIP+GeoSite.",
                )
            )
        }

        override fun applyRoutingPreset(profileId: String, presetId: String): ProfileSaveResult {
            activePreset = presetId
            defaultAction = RouteRuleEditorLogic.DEFAULT_ROUTING_PRESETS.single { it.id == presetId }.defaultRouteAction
            return ProfileSaveResult(
                ok = true,
                profile = listProfiles().first(),
                needsReconnect = true,
            )
        }

        override fun attachRuleSetToProfile(profileId: String, ruleSetId: String, attach: Boolean): RuleSetOpResult {
            iranAttached = attach
            if (attach) iranEnabled = true
            return RuleSetOpResult(ok = true, ruleSet = listRuleSetsForProfile(profileId).first())
        }

        override fun setRuleSetEnabled(ruleSetId: String, enabled: Boolean): RuleSetOpResult {
            iranEnabled = enabled
            return RuleSetOpResult(ok = true, ruleSet = listRuleSetsForProfile("p1").first())
        }

        override fun getRuleSetMirror(): String = mirror

        override fun setRuleSetMirror(mirror: String) {
            if (failMirror) {
                failMirror = false
                throw IllegalStateException("storage error")
            }
            this.mirror = MobileJsonParser.normalizeMirror(mirror)
        }

        override fun previewRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RemoteRuleSetPreviewUi {
            lastRemotePreviewUrl = remoteUrl
            return RemoteRuleSetPreviewUi(ok = true, ruleSetId = ruleSetId, addedCount = 1200, totalCount = 1210)
        }

        override fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RuleSetOpResult {
            lastRemoteApplyUrl = remoteUrl
            return RuleSetOpResult(ok = true, ruleSet = listRuleSetsForProfile("p1").first())
        }
    }

    @Test
    fun parsersDecodePresetsAttachmentStatusCoverageSummaryAndMirror() {
        val presets = MobileJsonParser.parseRoutingPresets(
            """[
                {"id":"preset-bypass-russia","name_en":"Bypass Russia","name_ru":"Без РФ","description_en":"RU direct","description_ru":"РФ напрямую","default_route_action":"proxy","rule_set_ids":["builtin-bypass-lan","builtin-bypass-ru"]},
                {"id":"preset-proxy-antizapret","name_en":"Proxy AntiZapret","name_ru":"Прокси AntiZapret","description_en":"Blocked via VPN","description_ru":"Заблокированные через VPN","default_route_action":"direct","rule_set_ids":["builtin-bypass-lan","builtin-proxy-antizapret"]}
            ]"""
        )
        assertEquals(2, presets.size)
        assertEquals("Bypass Russia", presets[0].localizedName(isRussian = false))
        assertEquals("Без РФ", presets[0].localizedName(isRussian = true))
        assertEquals("direct", presets[1].defaultRouteAction)

        val sets = MobileJsonParser.parseRuleSets(
            """[{
                "id":"builtin-bypass-ru",
                "name":"Bypass Russia",
                "built_in":true,
                "enabled":false,
                "default_action":"direct",
                "attachment_status":"attached_disabled",
                "domain_suffixes":["ru","xn--p1ai"],
                "remote_urls":["https://example.com/a.json","https://example.com/b.json"],
                "coverage_summary":"Offline starter",
                "coverage_summary_en":"Offline starter EN",
                "coverage_summary_ru":"Стартовый набор RU"
            }]"""
        )
        assertEquals(1, sets.size)
        val rs = sets.first()
        assertFalse(rs.enabled)
        assertEquals("attached_disabled", rs.attachmentStatus)
        assertEquals(2, rs.remoteUrls.size)
        assertEquals("Offline starter EN", rs.localizedCoverageSummary(isRussian = false))
        assertEquals("Стартовый набор RU", rs.localizedCoverageSummary(isRussian = true))

        val detail = MobileJsonParser.parseProfileDetail(
            """{"id":"p1","name":"Home","revision":4,"default_route_action":"direct","active_preset_id":"preset-proxy-antizapret","routing":{"rules":[],"default_action":"direct"}}"""
        )
        assertEquals("direct", detail?.defaultRouteAction)
        assertEquals("preset-proxy-antizapret", detail?.activePresetId)
        assertEquals("direct", detail?.routing?.defaultAction)

        val settings = MobileJsonParser.parseSettings("""{"rule_set_mirror":"jsdelivr_cf"}""")
        assertEquals("jsdelivr_cf", settings.ruleSetMirror)
        assertEquals("direct", MobileJsonParser.normalizeMirror("unknown"))
    }

    @Test
    fun controllerSynchronizesPresetsRuleSetAttachmentMirrorAndEmptyUrlMultiSourceUpdate() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = PresetsFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.refreshAll()
        runCurrent()

        assertEquals(8, ctrl.state.value.routingPresets.size)
        assertEquals("not_attached", ctrl.state.value.ruleSets.first().attachmentStatus)
        assertFalse(ctrl.state.value.ruleSets.first().enabled)

        // Applying a catalog preset must keep a VPN default even when no rule matches.
        ctrl.applyRoutingPreset("p1", "preset-proxy-antizapret")
        runCurrent()
        assertEquals("preset-proxy-antizapret", ctrl.state.value.editingProfileDetail?.activePresetId)
        assertEquals("proxy", ctrl.state.value.editingProfileDetail?.defaultRouteAction)
        assertTrue(ctrl.state.value.activeProfileNeedsReconnect)

        // Attach Bypass Iran -> atomically active & enabled.
        ctrl.attachRuleSetToProfile("p1", "builtin-bypass-iran", true)
        runCurrent()
        assertEquals("active", ctrl.state.value.ruleSets.first().attachmentStatus)
        assertTrue(ctrl.state.value.ruleSets.first().enabled)

        // Disable while attached -> attached_disabled.
        ctrl.setRuleSetEnabled("builtin-bypass-iran", false)
        runCurrent()
        assertEquals("attached_disabled", ctrl.state.value.ruleSets.first().attachmentStatus)
        assertFalse(ctrl.state.value.ruleSets.first().enabled)

        // Detach -> not_attached.
        ctrl.attachRuleSetToProfile("p1", "builtin-bypass-iran", false)
        runCurrent()
        assertEquals("not_attached", ctrl.state.value.ruleSets.first().attachmentStatus)

        // Mirror switch persists and rolls back cleanly on failure.
        ctrl.setRuleSetMirror("jsdelivr_fastly")
        runCurrent()
        assertEquals("jsdelivr_fastly", ctrl.state.value.settings.ruleSetMirror)
        assertEquals("jsdelivr_fastly", gw.mirror)

        gw.failMirror = true
        ctrl.setRuleSetMirror("jsdelivr_cf")
        runCurrent()
        assertEquals("jsdelivr_fastly", ctrl.state.value.settings.ruleSetMirror)

        // 1-click multi-URL built-in preview & apply allow empty override URL.
        ctrl.previewRemoteRuleSetUpdate("builtin-bypass-iran", "")
        runCurrent()
        assertEquals("", gw.lastRemotePreviewUrl)
        assertEquals(1200, ctrl.state.value.ruleSetRemotePreview?.addedCount)

        ctrl.applyRemoteRuleSetUpdate("builtin-bypass-iran", "")
        runCurrent()
        assertEquals("", gw.lastRemoteApplyUrl)
    }

    @Test
    fun quickDomainZonesAndDefaultPresetsCoverAllThroneTargets() {
        assertEquals(listOf(".ru", ".рф", ".ir", ".cn"), RouteRuleEditorLogic.QUICK_DOMAIN_ZONES)
        val rfRule = RouteRuleEditorLogic.buildRule(
            id = "rf-1",
            kind = RouteMatchKind.SUFFIX,
            value = ".рф",
            action = "direct",
        )
        assertEquals(listOf("рф"), rfRule.domainSuffixes)
        val presetIds = RouteRuleEditorLogic.DEFAULT_ROUTING_PRESETS.map { it.id }
        assertTrue("preset-global-proxy" in presetIds)
        assertTrue("preset-bypass-russia" in presetIds)
        assertTrue("preset-proxy-antizapret" in presetIds)
        assertTrue("preset-proxy-refilter" in presetIds)
        assertTrue("preset-proxy-ru-blocked" in presetIds)
        assertTrue("preset-bypass-iran" in presetIds)
        assertTrue("preset-bypass-china" in presetIds)
        assertTrue("preset-proxy-china-blocked" in presetIds)
        val presets = RouteRuleEditorLogic.DEFAULT_ROUTING_PRESETS
        assertTrue(presets.all { it.defaultRouteAction == "proxy" })
        val migrated = presets.filter { it.id in setOf("preset-proxy-antizapret", "preset-proxy-refilter", "preset-proxy-ru-blocked", "preset-proxy-china-blocked") }
        assertEquals(4, migrated.size)
        assertTrue(migrated.all {
            "other destinations use the VPN fallback unless another rule matches" in it.descriptionEn &&
                "остальное идёт через VPN, если нет другого правила" in it.descriptionRu
        })
    }

    @Test
    fun ruleSetValidatorStripsRedactedUrlsAndMatchesGoSuffixAndThroneSyntax() {
        val existingRedacted = RuleSetUi(
            id = "builtin-block-ads",
            name = "Block Ads",
            builtIn = true,
            remoteUrl = "https://raw.githubusercontent.com/[REDACTED]",
            remoteUrls = listOf("https://raw.githubusercontent.com/[REDACTED]"),
        )
        val report = RouteRuleEditorLogic.validateRuleSetLines(
            id = existingRedacted.id,
            name = existingRedacted.name,
            raw = "youtube.com\n+.sub.example\nexact:only.example\nip:198.51.100.7\n10.0.0.0/8\n",
            existing = existingRedacted,
        )
        assertTrue(report.invalidLines.isEmpty())
        assertEquals(listOf("youtube.com", "sub.example"), report.ruleSet.domainSuffixes)
        assertEquals(listOf("only.example"), report.ruleSet.domains)
        assertEquals(listOf("198.51.100.7", "10.0.0.0/8"), report.ruleSet.cidrs)
        // [REDACTED] placeholders MUST NEVER be echoed back into saved RuleSet payloads.
        assertEquals("", report.ruleSet.remoteUrl)
        assertTrue(report.ruleSet.remoteUrls.isEmpty())
    }
}
