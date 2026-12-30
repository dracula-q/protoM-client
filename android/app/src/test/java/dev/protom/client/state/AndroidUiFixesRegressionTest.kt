package dev.protom.client.state

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import javax.xml.parsers.DocumentBuilderFactory

/**
 * Regressions for the save-time auto-apply flow, per-ID rule-set update
 * indicators/races, and removal of repeated reconnect hints.
 */
private fun profile(
    id: String,
    name: String = "Home",
    serverIds: List<String> = listOf("s1"),
    serverNames: List<String> = listOf("Warsaw"),
) = ProfileMetaUi(
    id = id,
    name = name,
    serverCount = serverNames.size,
    serverNames = serverNames,
    balanceMode = "single",
    hasAuth = false,
    allowExternalListen = false,
    serverIds = serverIds,
)

@OptIn(ExperimentalCoroutinesApi::class)
class AndroidUiFixesRegressionTest {

    private open class FakeGateway : ControllerGateway {
        val profiles = mutableListOf(
            profile("p1", "Home", listOf("s1"), listOf("Warsaw")),
            profile("p2", "Work", listOf("s2"), listOf("Amsterdam")),
        )
        var snap = SnapshotUi(
            sessionId = 1L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "Home",
            serverState = ServerHealth.OK,
        )
        var storedSettings = SettingsUi(selectedProfileId = "p1")
        var detail: ProfileDetailUi? = ProfileDetailUi(
            id = "p1",
            name = "Home",
            revision = 1L,
            serverIds = listOf("s1"),
            serverNames = listOf("Warsaw"),
            balanceMode = "single",
            activeCount = 0,
            failover = true,
            routing = RoutingConfigUi(defaultAction = "proxy"),
        )
        var reloadResult = RoutingReloadCallResult(
            ok = true,
            status = RoutingApplyStatus.ACTIVE,
            policyRevision = 2L,
        )
        var reloadCalls = 0
        var setRoutingCalls = 0
        var splitTunnelWrites = mutableListOf<SplitTunnelUi>()
        val recentPatchKeys = mutableListOf<String>()

        override fun listProfiles(): List<ProfileMetaUi> = profiles.toList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = snap
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 10L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "Warsaw", true, 10L, 1.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = storedSettings
        override fun getProfileDetail(profileId: String): ProfileDetailUi {
            val d = detail
            if (d != null && d.id == profileId) return d
            val p = profiles.firstOrNull { it.id == profileId } ?: return ProfileDetailUi(id = profileId)
            return ProfileDetailUi(
                id = p.id,
                name = p.name,
                revision = 1L,
                serverIds = p.serverIds,
                serverNames = p.serverNames,
                balanceMode = p.balanceMode,
                activeCount = p.activeCount,
                failover = p.failover,
                routing = RoutingConfigUi(defaultAction = "proxy"),
            )
        }
        override fun saveProfileDetail(detail: ProfileDetailUi): ProfileSaveResult {
            val savedId = detail.id.ifBlank { "p-new" }
            profiles.removeAll { it.id == savedId }
            profiles.add(
                profile(
                    id = savedId,
                    name = detail.name,
                    serverIds = detail.serverIds,
                    serverNames = detail.serverNames,
                )
            )
            this.detail = detail.copy(id = savedId)
            return ProfileSaveResult(
                ok = true,
                profile = profiles.first { it.id == savedId },
                needsReconnect = true,
                routingStatus = RoutingApplyStatus.PENDING_APPLY,
            )
        }
        override fun reloadActiveRouting(): RoutingReloadCallResult {
            reloadCalls++
            return reloadResult
        }
        override fun setProfileRouting(profileId: String, routing: RoutingConfigUi, expectedRevision: Long) {
            setRoutingCalls++
        }
        override fun setSplitTunnel(splitTunnel: SplitTunnelUi) {
            splitTunnelWrites.add(splitTunnel)
            storedSettings = storedSettings.copy(splitTunnel = splitTunnel)
        }
        override fun updateSettingsPatch(patchJson: String) {
            val obj = JSONObject(patchJson)
            val keys = obj.keys()
            while (keys.hasNext()) recentPatchKeys.add(keys.next())
            if (obj.has("mtu")) storedSettings = storedSettings.copy(mtu = obj.getInt("mtu"))
        }
    }

    private suspend fun waitUntil(timeoutMs: Long = 4_000L, condition: () -> Boolean) {
        val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        while (!condition()) {
            if (System.nanoTime() > deadline) throw AssertionError("timed out waiting for condition")
            delay(10L)
        }
    }

    @Test
    fun autoReconnectOnlyForAffectedRunningProfileCoalescesAndNeverLoops() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = FakeGateway()
        val reconnects = mutableListOf<String>()
        val starts = AtomicInteger(0)
        val stops = AtomicInteger(0)
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStartVpnRequested = { starts.incrementAndGet() },
            onStopVpnRequested = { stops.incrementAndGet() },
            onAutoReconnectVpnRequested = { pid ->
                reconnects.add(pid)
                true
            },
        )
        ctrl.refreshAll()
        runCurrent()
        ctrl.loadProfileDetail("p1")
        runCurrent()

        val old = ctrl.state.value.editingProfileDetail!!
        // Rename-only edit of the active profile does not interrupt the tunnel.
        ctrl.saveProfileDetail(old.copy(name = "Home renamed"))
        runCurrent()
        assertTrue("rename must not reconnect: $reconnects", reconnects.isEmpty())

        // Server change on active profile triggers exactly one controlled reconnect.
        ctrl.saveProfileDetail(old.copy(serverIds = listOf("s9"), serverNames = listOf("Berlin")))
        runCurrent()
        assertEquals(listOf("p1"), reconnects)
        assertTrue(ctrl.state.value.activeProfileNeedsReconnect)
        assertEquals(RoutingApplyStatus.PENDING_APPLY, ctrl.state.value.routingApplyStatus)

        // A second save while reconnect is in flight is coalesced: no immediate duplicate
        // reconnect, but the latest edit is queued and applied after the new session starts.
        ctrl.saveProfileDetail(old.copy(serverIds = listOf("s10"), serverNames = listOf("Prague")))
        runCurrent()
        assertEquals(1, reconnects.size)

        // Editing an inactive profile never reconnects the active p1 session.
        ctrl.saveProfileDetail(
            ProfileDetailUi(
                id = "p2",
                name = "Work",
                serverIds = listOf("s2", "s3"),
                serverNames = listOf("Amsterdam", "Paris"),
                routing = RoutingConfigUi(defaultAction = "proxy"),
            )
        )
        runCurrent()
        assertEquals(1, reconnects.size)

        // New RUNNING lifecycle event from the restarted session clears in-flight and
        // applies the queued latest edit exactly once (bounded follow-up reconnect).
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 2L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        assertEquals(listOf("p1", "p1"), reconnects)
        assertTrue(ctrl.state.value.activeProfileNeedsReconnect)

        // Completing the follow-up restart clears pending; no further reconnect loops.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 3L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        assertFalse(ctrl.state.value.activeProfileNeedsReconnect)

        // Subsequent lifecycle events never trigger reconnects by themselves.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 4L, SessionState.RUNNING, ServerHealth.OK, ""))
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 5L, SessionState.IDLE, ServerHealth.UNKNOWN, ""))
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 6L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        assertEquals(2, reconnects.size)
        assertEquals(0, starts.get())
        assertEquals(0, stops.get())
    }

    @Test
    fun changesDuringRestartApplyLatestOnceAndRespectKillSwitchAndManualStopPath() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = FakeGateway()
        val reconnects = mutableListOf<String>()
        val manualReconnects = mutableListOf<String>()
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onReconnectVpnRequested = { manualReconnects.add(it) },
            onAutoReconnectVpnRequested = { pid ->
                reconnects.add(pid)
                true
            },
        )
        ctrl.refreshAll()
        runCurrent()
        ctrl.loadProfileDetail("p1")
        runCurrent()

        // Start an automatic tunnel restart.
        ctrl.setMtu(1400)
        runCurrent()
        assertEquals(listOf("p1"), reconnects)

        // A routing save during the stop/start window live-reloads if possible; when
        // reload fails it is queued for replay after RUNNING instead of being lost.
        gw.reloadResult = RoutingReloadCallResult(ok = false, status = RoutingApplyStatus.PENDING_APPLY, error = "busy")
        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "direct"))
        runCurrent()
        assertEquals(1, reconnects.size)

        // Stop phase and STARTING event: another tunnel edit is queued, never starts VPN.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 2L, SessionState.IDLE, ServerHealth.UNKNOWN, ""))
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 3L, SessionState.STARTING, ServerHealth.UNKNOWN, ""))
        runCurrent()
        ctrl.setMtu(1300)
        runCurrent()
        assertEquals(1, reconnects.size)

        // New session RUNNING: queued tunnel edit wins; one follow-up guarded reconnect.
        gw.reloadResult = RoutingReloadCallResult(ok = true, status = RoutingApplyStatus.ACTIVE)
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 4L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        assertEquals(listOf("p1", "p1"), reconnects)
        assertTrue(ctrl.state.value.activeProfileNeedsReconnect)

        // Kill switch engaged on the restarted session blocks any replay/apply.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 5L, SessionState.IDLE, ServerHealth.UNKNOWN, ""))
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 6L, SessionState.RUNNING, ServerHealth.OK, "", killSwitchActive = true))
        runCurrent()
        ctrl.setMtu(1280)
        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "block"))
        runCurrent()
        assertEquals(2, reconnects.size)
        assertTrue(ctrl.state.value.killSwitchActive)
        assertTrue("automatic apply must never use manual reconnect callback", manualReconnects.isEmpty())
    }

    @Test
    fun autoApplyNeverFallsBackToManualReconnectWhenGuardedCallbackUnavailable() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = FakeGateway()
        val manualReconnects = mutableListOf<String>()
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onReconnectVpnRequested = { manualReconnects.add(it) },
            onAutoReconnectVpnRequested = null,
        )
        ctrl.refreshAll()
        runCurrent()
        ctrl.loadProfileDetail("p1")
        runCurrent()
        ctrl.setMtu(1400)
        ctrl.saveSplitTunnel(SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = listOf("com.example.app")))
        runCurrent()
        assertTrue("manual reconnect path must not restart VPN automatically", manualReconnects.isEmpty())
        assertTrue(ctrl.state.value.activeProfileNeedsReconnect)
    }

    @Test
    fun autoApplyNeverStartsStoppedSessionOrOverridesEngagedKillSwitch() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = FakeGateway()
        gw.snap = gw.snap.copy(state = SessionState.IDLE, sessionId = 1L, profileId = "")
        val reconnects = mutableListOf<String>()
        val starts = AtomicInteger(0)
        val stops = AtomicInteger(0)
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStartVpnRequested = { starts.incrementAndGet() },
            onStopVpnRequested = { stops.incrementAndGet() },
            onAutoReconnectVpnRequested = { pid ->
                reconnects.add(pid)
                true
            },
        )
        ctrl.refreshAll()
        runCurrent()

        ctrl.setMtu(1400)
        ctrl.saveSplitTunnel(SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = listOf("com.example.app")))
        ctrl.saveProfileDetail(
            ProfileDetailUi(
                id = "p1",
                name = "Home",
                serverIds = listOf("s9"),
                serverNames = listOf("Berlin"),
                routing = RoutingConfigUi(defaultAction = "proxy"),
            )
        )
        runCurrent()
        assertTrue("stopped session must not auto reconnect/start: $reconnects", reconnects.isEmpty())
        assertEquals(0, starts.get())
        assertEquals(0, stops.get())

        // Active session with engaged Kill Switch stays untouched until user acts.
        gw.snap = gw.snap.copy(
            sessionId = 2L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "Home",
            killSwitchActive = true,
        )
        ctrl.refreshSnapshot()
        runCurrent()
        val beforeReload = gw.reloadCalls
        ctrl.setMtu(1300)
        ctrl.saveSplitTunnel(SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = listOf("com.other.app")))
        runCurrent()
        assertTrue("kill switch active must block auto apply: $reconnects", reconnects.isEmpty())
        assertEquals(beforeReload, gw.reloadCalls)
        assertTrue(ctrl.state.value.killSwitchActive)
    }

    @Test
    fun routingSaveReloadsLiveThenFallsBackToReconnectOnlyForActiveProfile() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = FakeGateway()
        val reconnects = mutableListOf<String>()
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onAutoReconnectVpnRequested = { pid ->
                reconnects.add(pid)
                true
            },
        )
        ctrl.refreshAll()
        runCurrent()

        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "direct"))
        runCurrent()
        assertEquals(1, gw.reloadCalls)
        assertTrue(reconnects.isEmpty())
        assertEquals(RoutingApplyStatus.ACTIVE, ctrl.state.value.routingApplyStatus)
        assertFalse(ctrl.state.value.activeProfileNeedsReconnect)

        // Live reload failure falls back to one reconnect of the active session.
        gw.reloadResult = RoutingReloadCallResult(ok = false, status = RoutingApplyStatus.PENDING_APPLY, error = "unsupported")
        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "block"))
        runCurrent()
        assertEquals(2, gw.reloadCalls)
        assertEquals(listOf("p1"), reconnects)
        assertEquals(RoutingApplyStatus.PENDING_APPLY, ctrl.state.value.routingApplyStatus)

        // Editing another profile never reloads/reconnects the active session.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 2L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        ctrl.saveProfileRouting("p2", RoutingConfigUi(defaultAction = "direct"))
        runCurrent()
        assertEquals(2, gw.reloadCalls)
        assertEquals(1, reconnects.size)
    }

    @Test
    fun splitTunnelAndMtuChooseMinimalApplyPathAndKeepDisabledAppsSaved() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = FakeGateway()
        val reconnects = mutableListOf<String>()
        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onAutoReconnectVpnRequested = { pid ->
                reconnects.add(pid)
                true
            },
        )
        ctrl.refreshAll()
        runCurrent()

        // Domain-only split change live-reloads routing.
        ctrl.saveSplitTunnel(SplitTunnelUi(domainMode = SplitTunnelMode.EXCLUDE, domains = listOf("direct.example")))
        runCurrent()
        assertEquals(1, gw.reloadCalls)
        assertTrue(reconnects.isEmpty())

        // App-list change rebuilds TUN in one reconnect.
        ctrl.saveSplitTunnel(
            SplitTunnelUi(
                mode = SplitTunnelMode.EXCLUDE,
                domainMode = SplitTunnelMode.EXCLUDE,
                domains = listOf("direct.example"),
                apps = listOf("com.example.app"),
            )
        )
        runCurrent()
        assertEquals(listOf("p1"), reconnects)
        assertEquals(1, gw.reloadCalls)

        // Re-enable apply for MTU change after the new session event.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 2L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        ctrl.setMtu(1400)
        runCurrent()
        assertEquals(listOf("p1", "p1"), reconnects)
        assertTrue(gw.recentPatchKeys.contains("mtu"))

        // Saving DISABLED app routing preserves the remembered selection for return.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, 3L, SessionState.RUNNING, ServerHealth.OK, ""))
        runCurrent()
        ctrl.saveSplitTunnel(
            SplitTunnelUi(
                mode = SplitTunnelMode.DISABLED,
                domainMode = SplitTunnelMode.EXCLUDE,
                domains = listOf("direct.example"),
                apps = listOf("com.example.app"),
            )
        )
        runCurrent()
        val saved = gw.splitTunnelWrites.last()
        assertEquals(SplitTunnelMode.DISABLED, saved.mode)
        assertEquals(listOf("com.example.app"), saved.apps)
    }

    private class BlockingRuleGateway : FakeGateway() {
        val applyEntered = mutableMapOf<String, CountDownLatch>()
        val applyRelease = mutableMapOf<String, CountDownLatch>()
        val applyCalls = mutableMapOf<String, AtomicInteger>()
        val applyResults = mutableMapOf<String, RuleSetOpResult>()
        val previewEntered = mutableMapOf<String, CountDownLatch>()
        val previewRelease = mutableMapOf<String, CountDownLatch>()
        val previewResults = mutableMapOf<String, RemoteRuleSetPreviewUi>()

        override fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RuleSetOpResult {
            applyCalls.getOrPut(ruleSetId) { AtomicInteger(0) }.incrementAndGet()
            applyEntered[ruleSetId]?.countDown()
            applyRelease[ruleSetId]?.await(5, TimeUnit.SECONDS)
            return applyResults[ruleSetId]
                ?: RuleSetOpResult(ok = true, ruleSet = RuleSetUi(id = ruleSetId, name = "Remote $ruleSetId"))
        }

        override fun previewRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RemoteRuleSetPreviewUi {
            previewEntered[ruleSetId]?.countDown()
            previewRelease[ruleSetId]?.await(5, TimeUnit.SECONDS)
            return previewResults[ruleSetId]
                ?: RemoteRuleSetPreviewUi(ok = true, ruleSetId = ruleSetId, addedCount = 1, totalCount = 2)
        }

        override fun listRuleSets(): List<RuleSetUi> = listOf(
            RuleSetUi(id = "rs1", name = "One", remoteUrl = "https://example.org/1"),
            RuleSetUi(id = "rs2", name = "Two", remoteUrl = "https://example.org/2"),
        )
        override fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> = listRuleSets()
    }

    @Test
    fun ruleSetUpdateShowsOnlyItsOwnIdAndHandlesFailuresAndDuplicates() = runBlocking {
        val gw = BlockingRuleGateway()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val ctrl = ClientStateController(gateway = gw, scope = scope, ioDispatcher = Dispatchers.IO)
        try {
            ctrl.refreshAll()
            waitUntil { ctrl.state.value.ruleSets.size == 2 }

            gw.applyEntered["rs1"] = CountDownLatch(1)
            gw.applyRelease["rs1"] = CountDownLatch(1)
            gw.applyEntered["rs2"] = CountDownLatch(1)
            gw.applyRelease["rs2"] = CountDownLatch(1)
            gmApplyResult(gw, "rs1", RuleSetOpResult(ok = false, error = "HTTP 500"))

            ctrl.applyRemoteRuleSetUpdate("rs1", "")
            assertTrue(gw.applyEntered["rs1"]!!.await(4, TimeUnit.SECONDS))
            assertEquals(setOf("rs1"), ctrl.state.value.ruleSetUpdatingIds)
            assertFalse("rs2 must not be marked updating", "rs2" in ctrl.state.value.ruleSetUpdatingIds)

            // Duplicate click while rs1 is already updating is ignored.
            ctrl.applyRemoteRuleSetUpdate("rs1", "")
            assertEquals(1, gw.applyCalls["rs1"]!!.get())

            // A different ID updates independently.
            ctrl.applyRemoteRuleSetUpdate("rs2", "")
            assertTrue(gw.applyEntered["rs2"]!!.await(4, TimeUnit.SECONDS))
            assertEquals(setOf("rs1", "rs2"), ctrl.state.value.ruleSetUpdatingIds)

            // First completes with an error; only rs1 clears and the error is surfaced.
            gw.applyRelease["rs1"]!!.countDown()
            waitUntil { ctrl.state.value.ruleSetUpdatingIds == setOf("rs2") }
            waitUntil { ctrl.state.value.toastMessage?.contains("HTTP 500") == true }

            // Second completes successfully; state fully clears and success toast appears.
            gw.applyRelease["rs2"]!!.countDown()
            waitUntil { ctrl.state.value.ruleSetUpdatingIds.isEmpty() }
            waitUntil { ctrl.state.value.toastMessage == "Rule set updated" }
        } finally {
            scope.cancel()
        }
    }

    private fun gmApplyResult(gw: BlockingRuleGateway, id: String, result: RuleSetOpResult) {
        gw.applyResults[id] = result
    }

    @Test
    fun staleRuleSetPreviewNeverOverwritesNewerOne() = runBlocking {
        val gw = BlockingRuleGateway()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val ctrl = ClientStateController(gateway = gw, scope = scope, ioDispatcher = Dispatchers.IO)
        try {
            ctrl.refreshAll()
            waitUntil { ctrl.state.value.ruleSets.size == 2 }
            gw.previewEntered["rs1"] = CountDownLatch(1)
            gw.previewRelease["rs1"] = CountDownLatch(1)
            gw.previewEntered["rs2"] = CountDownLatch(1)
            gw.previewRelease["rs2"] = CountDownLatch(1)
            gw.previewResults["rs1"] = RemoteRuleSetPreviewUi(ok = true, ruleSetId = "rs1", addedCount = 1)
            gw.previewResults["rs2"] = RemoteRuleSetPreviewUi(ok = true, ruleSetId = "rs2", addedCount = 7)

            ctrl.previewRemoteRuleSetUpdate("rs1", "")
            assertTrue(gw.previewEntered["rs1"]!!.await(4, TimeUnit.SECONDS))
            assertEquals(setOf("rs1"), ctrl.state.value.ruleSetPreviewLoadingIds)

            ctrl.previewRemoteRuleSetUpdate("rs2", "")
            assertTrue(gw.previewEntered["rs2"]!!.await(4, TimeUnit.SECONDS))
            assertEquals(setOf("rs1", "rs2"), ctrl.state.value.ruleSetPreviewLoadingIds)

            // Newer rs2 completes first; then stale rs1 completes and must not overwrite it.
            gw.previewRelease["rs2"]!!.countDown()
            waitUntil { "rs2" !in ctrl.state.value.ruleSetPreviewLoadingIds }
            assertEquals("rs2", ctrl.state.value.ruleSetRemotePreview?.ruleSetId)

            gw.previewRelease["rs1"]!!.countDown()
            waitUntil { ctrl.state.value.ruleSetPreviewLoadingIds.isEmpty() }
            assertEquals("rs2", ctrl.state.value.ruleSetRemotePreview?.ruleSetId)
            assertEquals(7, ctrl.state.value.ruleSetRemotePreview?.addedCount)
        } finally {
            scope.cancel()
        }
    }

    @Test
    fun splitTunnelPolicyChoosesReloadOrReconnectConservatively() {
        val disabled = SplitTunnelUi(mode = SplitTunnelMode.DISABLED)
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.NONE,
            ActiveVpnApplyPolicy.splitTunnelAction(disabled, SplitTunnelUi(mode = SplitTunnelMode.DISABLED, domains = listOf("a.example"))),
        )
        // Enabling split tunnel with no active app list only changes routing rules.
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.RELOAD_ROUTING,
            ActiveVpnApplyPolicy.splitTunnelAction(disabled, SplitTunnelUi(domainMode = SplitTunnelMode.EXCLUDE, domains = listOf("a.example"))),
        )
        // Changing mode while app lists are active changes Android's TUN filter.
        val excludeApps = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = listOf("com.example.app"), domainMode = SplitTunnelMode.INCLUDE)
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.RECONNECT,
            ActiveVpnApplyPolicy.splitTunnelAction(excludeApps, excludeApps.copy(mode = SplitTunnelMode.INCLUDE)),
        )
        // Domain edit with unchanged app list can live-reload.
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.RELOAD_ROUTING,
            ActiveVpnApplyPolicy.splitTunnelAction(excludeApps, excludeApps.copy(domains = listOf("b.example"))),
        )
        // Empty destination INCLUDE is still a router-only decision. Empty APP
        // INCLUDE must instead rebuild the FD and invoke the native startup guard.
        val destinationsOnly = SplitTunnelUi(domainMode = SplitTunnelMode.INCLUDE, domains = listOf("private.invalid"))
        val emptyInclude = destinationsOnly.copy(domains = emptyList())
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.RELOAD_ROUTING,
            ActiveVpnApplyPolicy.splitTunnelAction(destinationsOnly, emptyInclude),
        )
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.RECONNECT,
            ActiveVpnApplyPolicy.splitTunnelAction(disabled, emptyInclude.copy(mode = SplitTunnelMode.INCLUDE)),
        )
        assertEquals(
            ActiveVpnApplyPolicy.TunnelAction.RELOAD_ROUTING,
            ActiveVpnApplyPolicy.splitTunnelAction(destinationsOnly, destinationsOnly.copy(domains = listOf("other.invalid"))),
        )
        // Non-running states or engaged Kill Switch are never auto-applied.
        assertEquals(
            null,
            ActiveVpnApplyPolicy.runningSessionProfile(SessionState.IDLE, "p1", false),
        )
        assertEquals(
            null,
            ActiveVpnApplyPolicy.runningSessionProfile(SessionState.RUNNING, "p1", true),
        )
        assertEquals(
            "p1",
            ActiveVpnApplyPolicy.runningSessionProfile(SessionState.RUNNING, " p1 ", false),
        )
    }

    @Test
    fun repeatedReconnectHintsRemovedInBothLocalesWhileUsefulCopyRemains() {
        val res = findResDir()
        val en = loadStrings(File(res, "values"))
        val ru = loadStrings(File(res, "values-ru"))
        assertEquals("EN/RU key sets must stay in sync", en.keys, ru.keys)
        val removed = listOf(
            "profile_after_reconnect",
            "routes_domains_apply_next",
            "toast_routing_pending_reconnect",
            "routes_catalog_title",
            "routes_catalog_country",
            "routes_catalog_update",
            "routes_catalog_updating",
            "routes_country_russia",
            "routes_country_iran",
            "routes_country_china",
            "ruleset_throne_index_title",
            "ruleset_throne_index_caption",
            "ruleset_throne_syncing",
            "toast_throne_index_updated",
        )
        for (key in removed) {
            assertFalse("EN still has $key", en.containsKey(key))
            assertFalse("RU still has $key", ru.containsKey(key))
        }
        for (key in listOf(
            "toast_routing_pending_apply",
            "apps_disabled_summary",
            "toast_split_tunnel_saved",
            "toast_mtu_saved",
        )) {
            assertTrue("EN missing $key", !en[key].isNullOrBlank())
            assertTrue("RU missing $key", !ru[key].isNullOrBlank())
        }
        val reconnectWord = Regex("reconnect|переподключ|next connect|следующ\\w* подключ", RegexOption.IGNORE_CASE)
        for (key in listOf(
            "toast_split_tunnel_saved",
            "toast_routing_pending_apply",
            "toast_mtu_saved",
            "setting_mtu_caption",
            "setting_mtu_active_caption",
            "settings_theme_caption",
        )) {
            assertFalse("EN $key still hints reconnect: ${en[key]}", reconnectWord.containsMatchIn(en[key].orEmpty()))
            assertFalse("RU $key still hints reconnect: ${ru[key]}", reconnectWord.containsMatchIn(ru[key].orEmpty()))
        }
        // Errors, kill switch guidance and explicit manual actions are preserved.
        for (key in listOf(
            "notif_action_reconnect",
            "profile_switch_prompt",
            "notif_text_kill_switch",
            "banner_kill_switch_active",
            "routes_quick_templates_title",
            "routes_mirror_title",
            "ruleset_mirror_github",
            "routes_catalog_results",
            "ruleset_update_loading",
        )) {
            assertTrue("EN missing preserved $key", !en[key].isNullOrBlank())
            assertTrue("RU missing preserved $key", !ru[key].isNullOrBlank())
        }
        val source = File(res.parentFile, "java/dev/protom/client/ui/RoutesListsPane.kt").readText()
        assertFalse(source.contains("routes_catalog_update_button"))
        assertFalse(source.contains("routes_catalog_country"))
        assertFalse(source.contains("onSyncThroneIndex"))
        assertTrue(source.contains("routes_quick_templates_title"))
        assertTrue(source.contains("routes_sources_section"))
    }

    @Test
    fun tooLargeRuleSetErrorIsRecognizedAndLocalizedOnAndroid() = runTest {
        val raw = "profiles: remote rule set exceeds maximum allowed size: " +
            "SRS domain labels length 8273663 exceeds 4194304 node cap"
        assertTrue(Formatters.isRuleSetTooLarge(raw))
        assertTrue(Formatters.isRuleSetTooLarge("SRS rule set exceeds 500000 entries"))
        assertFalse(Formatters.isRuleSetTooLarge("profiles: fetch ...: HTTP 404"))
        assertFalse(Formatters.isRuleSetTooLarge(""))

        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = BlockingRuleGateway()
        gw.applyResults["rs1"] = RuleSetOpResult(ok = false, error = raw)
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()
        ctrl.applyRemoteRuleSetUpdate("rs1", "")
        runCurrent()
        assertEquals(ToastStrings.Default.ruleSetTooLarge(), ctrl.state.value.toastMessage)
        assertTrue(ctrl.state.value.ruleSetUpdatingIds.isEmpty())

        val res = findResDir()
        val en = loadStrings(File(res, "values"))
        val ru = loadStrings(File(res, "values-ru"))
        for (key in listOf("toast_ruleset_too_large", "ruleset_too_large_error")) {
            assertTrue("EN missing $key", !en[key].isNullOrBlank())
            assertTrue("RU missing $key", !ru[key].isNullOrBlank())
        }
    }

    private fun findResDir(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").absoluteFile
        while (dir != null) {
            val candidates = listOf(
                File(dir, "src/main/res"),
                File(dir, "android/app/src/main/res"),
                File(dir, "clients/android/app/src/main/res"),
            )
            candidates.firstOrNull { it.isDirectory }?.let { return it }
            dir = dir.parentFile
        }
        error("Android res dir not found from user.dir=${System.getProperty("user.dir")}")
    }

    private fun loadStrings(directory: File): Map<String, String> {
        val out = LinkedHashMap<String, String>()
        val factory = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }
        directory.listFiles { file -> file.isFile && file.name.endsWith(".xml") }
            ?.sortedBy { it.name }
            ?.forEach { file ->
                val root = factory.newDocumentBuilder().parse(file).documentElement
                val children = root.childNodes
                for (i in 0 until children.length) {
                    val el = children.item(i) as? Element ?: continue
                    if (el.tagName == "string" && el.getAttribute("translatable") != "false") {
                        out[el.getAttribute("name")] = el.textContent ?: ""
                    }
                }
            }
        return out
    }
}
