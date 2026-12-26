package dev.protom.client.state

import dev.protom.client.ui.RouteMatchKind
import dev.protom.client.ui.RouteRuleEditorLogic
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException
import java.util.TimeZone

/**
 * JVM unit tests for U2 (non-blocking import, debounce, cancel, single-flight),
 * U3 (synchronous first-frame tab sync), U4 (CreateDocument export, cancel, error+retry,
 * single-flight, separate Share, no private URI leaks), and R1-R4 (decoupled editing vs active
 * profile, layered routes, per-profile links, conflict preview, Saved/PendingApply/Active status,
 * Throne catalog & two-level updater, and mascot settings migration).
 */
@OptIn(ExperimentalCoroutinesApi::class)
class ParityAndRoutingU1ToU5R1ToR4Test {

    private class ParityFakeGateway : ControllerGateway {
        val profiles = mutableListOf(
            ProfileMetaUi(
                id = "p1",
                name = "ActiveProfileA",
                serverCount = 2,
                serverNames = listOf("Warsaw", "Amsterdam"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = false,
                serverIds = listOf("s1", "s2"),
            ),
            ProfileMetaUi(
                id = "p2",
                name = "EditedProfileB",
                serverCount = 1,
                serverNames = listOf("Helsinki"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = false,
                serverIds = listOf("s3"),
            ),
        )
        var snap = SnapshotUi(
            sessionId = 100L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "ActiveProfileA",
            serverState = ServerHealth.OK,
        )
        var selectedProfileCalls = mutableListOf<String>()
        var importCalls = 0
        var syntaxPreviewCalls = 0
        var fullPreviewCalls = 0
        var failImport = false
        var bundleToReturn = """{"schema_version":1,"meta":{"app":"protom-android"},"logs":[]}"""
        var reloadResult = RoutingReloadCallResult(ok = true, status = RoutingApplyStatus.ACTIVE, policyRevision = 5L)
        var lastLayerCall: Triple<String, String, Boolean>? = null
        var lastLinkCall: Pair<String, ProfileRuleSetLinkUi>? = null
        var lastSyncedCountry: String? = null
        var lastMigratedTarget: String? = null
        var lastDuplicatedRuleSet: Pair<String, String>? = null
        var blockImportLatch: CompletableDeferred<Unit>? = null

        override fun listProfiles(): List<ProfileMetaUi> = profiles.toList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")

        override fun previewImportSyntax(raw: ByteArray, allowExternal: Boolean): ImportPreviewUi {
            syntaxPreviewCalls++
            return ImportPreviewUi(
                ok = true,
                format = "link",
                serverCount = 1,
                items = listOf(ImportPreviewLineUi(line = 1, name = "FastSyntaxNode")),
            )
        }

        override fun previewImport(raw: ByteArray, allowExternal: Boolean): ImportPreviewUi {
            fullPreviewCalls++
            return ImportPreviewUi(
                ok = true,
                format = "link",
                serverCount = 1,
                items = listOf(ImportPreviewLineUi(line = 1, name = "FastSyntaxNode", duplicate = true)),
            )
        }

        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult {
            importCalls++
            if (failImport) {
                return ImportCallResult(ok = false, code = "storage_err", error = "Disk unavailable")
            }
            val added = ProfileMetaUi(
                id = "p-new-$importCalls",
                name = "Imported-$importCalls",
                serverCount = 1,
                serverNames = listOf("Imported-$importCalls"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = allowExternal,
            )
            profiles.add(added)
            return ImportCallResult(ok = true, profile = added)
        }

        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = snap
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 25L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "Warsaw", true, 25L, 50.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = snap.inMemoryOnly
        override fun storageMode(): String = if (snap.inMemoryOnly) "memory" else "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun setSelectedProfile(profileId: String) {
            selectedProfileCalls.add(profileId)
        }

        override fun exportDiagnosticBundle(diagText: String): String = bundleToReturn

        override fun getProfileDetail(profileId: String): ProfileDetailUi = ProfileDetailUi(
            id = profileId,
            name = profiles.firstOrNull { it.id == profileId }?.name ?: profileId,
            revision = 4L,
            serverIds = profiles.firstOrNull { it.id == profileId }?.serverIds ?: emptyList(),
            serverNames = profiles.firstOrNull { it.id == profileId }?.serverNames ?: emptyList(),
            balanceMode = "single",
            routingStatus = if (profileId == snap.profileId) RoutingApplyStatus.ACTIVE else RoutingApplyStatus.SAVED,
            isActiveSessionProfile = profileId == snap.profileId,
            routing = RoutingConfigUi(defaultAction = "proxy"),
        )

        override fun applyRoutingLayer(
            profileId: String,
            presetId: String,
            matchesOnly: Boolean,
            catchAllChoice: String,
            keepExistingLayers: Boolean,
            expectedRevision: Long,
        ): ProfileSaveResult {
            lastLayerCall = Triple(profileId, presetId, matchesOnly)
            val affectsActive = profileId == snap.profileId
            return ProfileSaveResult(
                ok = true,
                profile = profiles.firstOrNull { it.id == profileId },
                needsReconnect = affectsActive,
                routingStatus = if (affectsActive) RoutingApplyStatus.PENDING_APPLY else RoutingApplyStatus.SAVED,
            )
        }

        override fun setProfileRuleSetLink(profileId: String, link: ProfileRuleSetLinkUi): ProfileSaveResult {
            lastLinkCall = profileId to link
            return ProfileSaveResult(ok = true, routingStatus = RoutingApplyStatus.SAVED)
        }

        override fun reloadActiveRouting(): RoutingReloadCallResult = reloadResult

        override fun searchRoutingCatalog(query: String): List<RoutingCatalogEntryUi> = listOf(
            RoutingCatalogEntryUi(
                id = "geosite-youtube",
                kind = "service",
                nameEn = "YouTube (GeoSite)",
                nameRu = "YouTube (GeoSite)",
                service = "youtube",
                defaultAction = "proxy",
                dependencies = listOf("geosite-youtube.srs"),
            )
        ).filter { query.isEmpty() || it.service.contains(query, ignoreCase = true) }

        override fun syncThroneProfileIndex(country: String): ThroneSyncCallResult {
            lastSyncedCountry = country
            return ThroneSyncCallResult(ok = true, country = country, updatedCount = 4, sourceVersion = "2026.12")
        }

        override fun migrateLegacyAntiZapret(target: String): RuleSetOpResult {
            lastMigratedTarget = target
            return RuleSetOpResult(ok = true)
        }

        override fun duplicateRuleSetForEdit(ruleSetId: String, newName: String): RuleSetOpResult {
            lastDuplicatedRuleSet = ruleSetId to newName
            return RuleSetOpResult(ok = true)
        }

        override fun evaluateActiveRoute(network: String, host: String, app: String): RouteDecisionUi =
            RouteDecisionUi(
                action = "direct",
                outbound = "direct",
                rule = "active-rule",
                matched = true,
                policySource = "active",
                explanationEn = "Matched active policy",
                explanationRu = "Совпало с активной политикой",
            )
    }

    // --- U2: Debounce, fast syntax preview, single-flight, error recovery & cancel-on-exit ---

    @Test
    fun u2DebouncedTypingCancelsStalePreviewsAndRunsFastSyntaxPreview() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ParityFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.stageImportBytes("protom://a".toByteArray(), fromClipboard = false, debounceMs = 150L)
        assertTrue(ctrl.state.value.importState.hasBuffer)
        assertTrue(ctrl.state.value.importState.previewLoading)
        advanceTimeBy(50L)
        runCurrent()
        // Not yet fired during debounce window.
        assertEquals(0, gw.syntaxPreviewCalls)

        // Second keystroke cancels the first pending debounce.
        ctrl.stageImportBytes("protom://ab".toByteArray(), fromClipboard = false, debounceMs = 150L)
        advanceTimeBy(160L)
        runCurrent()

        assertEquals(1, gw.syntaxPreviewCalls)
        assertEquals(1, gw.fullPreviewCalls)
        assertFalse(ctrl.state.value.importState.previewLoading)
        assertTrue(ctrl.state.value.importState.canImport)
        assertTrue(ctrl.state.value.importState.preview?.items?.firstOrNull()?.duplicate == true)

        // Leaving Add Server clears buffer and cancels any pending work.
        ctrl.clearImport()
        assertFalse(ctrl.state.value.importState.hasBuffer)
        assertNull(ctrl.state.value.importState.preview)
    }

    @Test
    fun u2SingleFlightCommitAndErrorRestoresEditing() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ParityFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.stageImportBytes("protom://node-1".toByteArray(), fromClipboard = false)
        runCurrent()
        assertTrue(ctrl.state.value.importState.canImport)

        // Double click commitImport before IO completes -> only 1 gateway import call!
        gw.failImport = true
        ctrl.commitImport()
        assertTrue(ctrl.state.value.importState.importing)
        ctrl.commitImport() // must be ignored by single-flight guard
        runCurrent()

        assertEquals(1, gw.importCalls)
        // Error restores editing without wiping the staged buffer.
        assertFalse(ctrl.state.value.importState.importing)
        assertTrue(ctrl.state.value.importState.hasBuffer)
        assertEquals("Disk unavailable", ctrl.state.value.importState.validation?.message)
    }

    // --- U3: Synchronous first-frame tab synchronization ---

    @Test
    fun u3TabSelectionUpdatesStateSynchronouslyInSameFrame() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ParityFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        // Without running any coroutines (same frame!), active tabs must already reflect the click.
        ctrl.selectSection(AppSection.RULES)
        assertEquals(AppSection.RULES, ctrl.state.value.activeSection)

        ctrl.selectRulesTab(RulesTab.SETS)
        assertEquals(RulesTab.SETS, ctrl.state.value.activeRulesTab)

        ctrl.selectRulesTab(RulesTab.APPS)
        assertEquals(RulesTab.APPS, ctrl.state.value.activeRulesTab)

        ctrl.selectSection(AppSection.SERVERS)
        ctrl.selectServersTab(ServersTab.ADD)
        assertEquals(AppSection.SERVERS, ctrl.state.value.activeSection)
        assertEquals(ServersTab.ADD, ctrl.state.value.activeServersTab)

        ctrl.selectSection(AppSection.OVERVIEW)
        ctrl.selectOverviewTab(OverviewMonitorTab.CONNECTIONS)
        assertEquals(OverviewMonitorTab.CONNECTIONS, ctrl.state.value.activeOverviewTab)

        ctrl.selectSettingsTab(SettingsTab.APPEARANCE)
        assertEquals(SettingsTab.APPEARANCE, ctrl.state.value.activeSettingsTab)
    }

    // --- U4: System CreateDocument export, cancel, error+retry, single-flight & separate Share ---

    @Test
    fun u4DiagnosticBundleCreateDocumentFlowCancelErrorRetryAndSeparateShare() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ParityFakeGateway()
        val requestedFileNames = mutableListOf<String>()
        val sharedPayloads = mutableListOf<String>()

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onShareDiagnosticBundle = { sharedPayloads.add(it) },
            onRequestSaveDiagnosticBundle = { requestedFileNames.add(it) },
        )

        // Suggested filename matches protom-diag-YYYYMMDD-HHMMSS.json.
        val sampleName = Formatters.diagnosticBundleFileName(1_735_689_600_000L, TimeZone.getTimeZone("UTC"))
        assertEquals("protom-diag-20250101-000000.json", sampleName)

        // Export error sanitizer NEVER leaks content:// URI or filesystem path.
        val secErr = Formatters.sanitizeExportError(SecurityException("denied content://com.android.providers/secret/doc"))
        assertFalse(secErr.contains("content://"))
        val spaceErr = Formatters.sanitizeExportError(IOException("write failed: ENOSPC /storage/emulated/0/private"))
        assertFalse(spaceErr.contains("/storage"))
        assertTrue(spaceErr.contains("space", ignoreCase = true))

        // 1. Trigger Save-As + verify single-flight guard ignores rapid second click.
        ctrl.exportDiagnosticBundle()
        assertTrue(ctrl.state.value.exportingBundle)
        ctrl.exportDiagnosticBundle()
        runCurrent()
        assertEquals(1, requestedFileNames.size)
        assertTrue(requestedFileNames.first().matches(Regex("protom-diag-\\d{8}-\\d{6}\\.json")))

        // 2. Cancel from system picker: not an error, no toast, payload cleared.
        ctrl.onDiagnosticBundleSaveCancelled()
        assertFalse(ctrl.state.value.exportingBundle)
        assertNull(ctrl.state.value.exportBundleError)
        assertNull(ctrl.state.value.toastMessage)
        assertNull(ctrl.takePendingExportBundleJson())

        // 3. Export again and simulate write failure -> error surfaced for Retry, no URI leaked.
        ctrl.exportDiagnosticBundle()
        runCurrent()
        assertNotNull(ctrl.takePendingExportBundleJson())
        ctrl.onDiagnosticBundleSaveFailed("Not enough storage space")
        assertFalse(ctrl.state.value.exportingBundle)
        assertEquals("Not enough storage space", ctrl.state.value.exportBundleError)

        // 4. Retry succeeds cleanly.
        ctrl.exportDiagnosticBundle()
        runCurrent()
        assertTrue(ctrl.takePendingExportBundleJson()!!.contains("\"schema_version\":1"))
        ctrl.onDiagnosticBundleSaved()
        assertFalse(ctrl.state.value.exportingBundle)
        assertNull(ctrl.state.value.exportBundleError)
        assertEquals("Diagnostic report saved", ctrl.state.value.toastMessage)

        // 5. Separate Share action works independently and never collides with Save-As.
        ctrl.shareDiagnosticBundle()
        runCurrent()
        assertEquals(1, sharedPayloads.size)
        assertTrue(sharedPayloads.first().contains("\"schema_version\":1"))
    }

    // --- R1-R4: Decoupled edited vs active profile, layers, status, conflicts, catalog & updater ---

    @Test
    fun r1ToR3DecoupledEditingProfileLayersStatusReloadCatalogAndThroneUpdater() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ParityFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)

        ctrl.refreshAll()
        runCurrent()
        assertEquals("p1", ctrl.state.value.activeProfileId)
        assertEquals("p1", ctrl.state.value.activeSessionProfile?.id)

        // Select profile B for editing in Routes while session A ("p1") is running.
        gw.selectedProfileCalls.clear()
        ctrl.selectEditingRoutesProfile("p2")
        runCurrent()

        assertEquals("p2", ctrl.state.value.editingRoutesProfile?.id)
        // Active profile A MUST NOT be mutated or switched!
        assertEquals("p1", ctrl.state.value.activeProfileId)
        assertTrue(gw.selectedProfileCalls.isEmpty())

        // Apply matches-only layer to edited profile B -> status is SAVED, active profile A unaffected.
        ctrl.applyRoutingLayer("p2", "preset-proxy-refilter", matchesOnly = true)
        runCurrent()
        assertEquals(Triple("p2", "preset-proxy-refilter", true), gw.lastLayerCall)
        assertEquals(RoutingApplyStatus.SAVED, ctrl.state.value.routingApplyStatus)
        assertFalse(ctrl.state.value.activeProfileNeedsReconnect)

        // Apply layer to active profile A -> status is PENDING_APPLY until core reload confirms ACTIVE.
        ctrl.applyRoutingLayer("p1", "preset-proxy-antizapret", matchesOnly = true)
        runCurrent()
        assertEquals(RoutingApplyStatus.PENDING_APPLY, ctrl.state.value.routingApplyStatus)
        assertTrue(ctrl.state.value.activeProfileNeedsReconnect)

        // Live reload confirms ACTIVE!
        ctrl.reloadActiveRouting()
        runCurrent()
        assertEquals(RoutingApplyStatus.ACTIVE, ctrl.state.value.routingApplyStatus)
        assertFalse(ctrl.state.value.activeProfileNeedsReconnect)

        // Per-profile rule-set link toggle.
        val link = ProfileRuleSetLinkUi(ruleSetId = "builtin-bypass-ru", enabled = false, action = "direct")
        ctrl.setProfileRuleSetLink("p2", link)
        runCurrent()
        assertEquals("p2" to link, gw.lastLinkCall)

        // Searchable catalog + Throne Level-1 index sync + legacy AntiZapret migration + copy-to-edit.
        ctrl.searchRoutingCatalog("youtube")
        runCurrent()
        assertEquals(1, ctrl.state.value.routingCatalog.size)
        assertEquals("geosite-youtube", ctrl.state.value.routingCatalog.first().id)

        ctrl.syncThroneProfileIndex("Russia")
        runCurrent()
        assertEquals("Russia", gw.lastSyncedCountry)

        ctrl.migrateLegacyAntiZapret("antizapret")
        runCurrent()
        assertEquals("antizapret", gw.lastMigratedTarget)

        ctrl.duplicateRuleSetForEdit("builtin-bypass-ru", "My RU copy")
        runCurrent()
        assertEquals("builtin-bypass-ru" to "My RU copy", gw.lastDuplicatedRuleSet)

        // Draft vs Active evaluation both populate distinctly.
        ctrl.evaluateDraftRoute("p1", RoutingConfigUi(defaultAction = "proxy"), "example.org")
        runCurrent()
        assertEquals("draft", ctrl.state.value.lastRouteEval?.policySource)
        assertEquals("active", ctrl.state.value.lastActiveRouteEval?.policySource)
    }

    @Test
    fun r1PreSaveConflictDetectionAndJsonParsersForLayersAndMascotMigration() {
        val rules = listOf(
            RouteRuleEditorLogic.buildRule(
                id = "r1",
                kind = RouteMatchKind.SUFFIX,
                value = "example.org",
                action = "server:Amsterdam",
            ),
            RouteRuleEditorLogic.buildRule(
                id = "r2",
                kind = RouteMatchKind.SUFFIX,
                value = "local.test",
                action = "direct",
            ),
        )
        val conflicts = RouteRuleEditorLogic.detectLocalConflicts(
            rules = rules,
            defaultAction = "proxy",
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = listOf("com.example.excluded")),
            killSwitchEnabled = true,
        )
        assertTrue(conflicts.any { it.code == "os_excluded_vs_server_pin" })
        assertTrue(conflicts.any { it.code == "kill_switch_vs_direct" })

        // Parse extended ProfileDetail JSON with routing_layers, rule_set_links, and status.
        val detail = MobileJsonParser.parseProfileDetail(
            """{
                "id":"p2","name":"Work","revision":7,
                "routing_status":"pending_apply","policy_revision":3,"is_active_session_profile":false,
                "catch_all_source":"layer:ly1",
                "rule_set_links":[{"rule_set_id":"rs1","enabled":false,"action":"direct"}],
                "routing_layers":[{"id":"ly1","preset_id":"preset-proxy-refilter","name":"Proxy Re:filter","enabled":true,"catch_all_mode":"override","default_route_action":"direct"}],
                "routing":{"rules":[],"default_action":"proxy"}
            }"""
        )
        assertNotNull(detail)
        assertEquals(RoutingApplyStatus.PENDING_APPLY, detail!!.routingStatus)
        assertEquals(1, detail.ruleSetLinks.size)
        assertFalse(detail.ruleSetLinks.first().enabled)
        assertEquals(1, detail.routingLayers.size)
        assertEquals("preset-proxy-refilter", detail.routingLayers.first().presetId)

        // Lossless mascot settings migration from legacy "shoroh" AND new "mascot" keys.
        val fromLegacy = MobileJsonParser.parseSettings("""{"shoroh":{"enabled":false,"reduced_motion":true,"autonomous_freq":"rarely"}}""")
        assertFalse(fromLegacy.shoroh.enabled)
        assertTrue(fromLegacy.shoroh.reducedMotion)
        assertEquals("rarely", fromLegacy.shoroh.autonomousFreq)

        val fromNew = MobileJsonParser.parseSettings("""{"mascot":{"enabled":true,"reduced_motion":false,"autonomous_freq":"often"}}""")
        assertTrue(fromNew.shoroh.enabled)
        assertEquals("often", fromNew.shoroh.autonomousFreq)
    }

    @Test
    fun mascotInteractionSignalsFireOnErrorUpdateAndDiagnosticsClear() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = ParityFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        val knock0 = ctrl.state.value.mascotScreenKnockSignal
        val wipe0 = ctrl.state.value.mascotScreenWipeSignal

        // Connection error edge triggers screen knock signal.
        val nextSession = ctrl.state.value.snapshot.sessionId + 1L
        ctrl.onLifecycleEvent(
            LifecycleEventUi(
                version = 1,
                session = nextSession,
                state = SessionState.FAILED,
                server = ServerHealth.FAILED,
                error = "network dropped",
            ),
        )
        assertEquals(knock0 + 1, ctrl.state.value.mascotScreenKnockSignal)

        // Clearing logs and running diagnostics trigger screen wipe signal.
        ctrl.clearLogs()
        runCurrent()
        assertEquals(wipe0 + 1, ctrl.state.value.mascotScreenWipeSignal)

        ctrl.probeServer(0)
        runCurrent()
        assertEquals(wipe0 + 2, ctrl.state.value.mascotScreenWipeSignal)
    }
}
