package dev.protom.client.state

import dev.protom.client.ui.MascotCompiledRig
import dev.protom.client.ui.MascotEngine
import dev.protom.client.ui.MascotRigSpec
import dev.protom.client.ui.MascotVpnState
import dev.protom.client.ui.formatRuleSetLines
import dev.protom.client.ui.parseRuleLinesToSet
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class RedesignStateAndNavigationTest {

    private class RedesignFakeGateway : ControllerGateway {
        val profiles = mutableListOf(
            ProfileMetaUi(
                id = "p1",
                name = "Home",
                serverCount = 2,
                serverNames = listOf("Warsaw", "Amsterdam"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = false,
                serverIds = listOf("s1", "s2"),
            ),
            ProfileMetaUi(
                id = "p2",
                name = "Work",
                serverCount = 1,
                serverNames = listOf("Helsinki"),
                balanceMode = "single",
                hasAuth = false,
                allowExternalListen = false,
                serverIds = listOf("s3"),
            ),
        )
        val servers = mutableListOf(
            ServerLibraryItemUi(id = "s1", name = "Warsaw", profileIds = listOf("p1"), profileNames = listOf("Home")),
            ServerLibraryItemUi(id = "s2", name = "Amsterdam", profileIds = listOf("p1"), profileNames = listOf("Home")),
        )
        val ruleSets = mutableListOf(
            RuleSetUi(id = "builtin-bypass-lan", name = "LAN / Private", builtIn = true, cidrs = listOf("10.0.0.0/8")),
        )
        var snap = SnapshotUi(
            sessionId = 10L,
            state = SessionState.RUNNING,
            profileId = "p1",
            profileName = "Home",
            serverState = ServerHealth.OK,
        )
        var conns = ConnectionsSnapshotUi(
            activeCount = 1,
            closedCount = 1,
            connections = listOf(
                ConnectionRecordUi(
                    id = 1L,
                    network = "tcp",
                    destination = "www.twitch.tv",
                    destIp = "151.101.66.167",
                    destPort = 443,
                    outbound = "Amsterdam",
                    rule = "twitch.tv",
                    reason = "rule:server",
                    active = true,
                ),
                ConnectionRecordUi(
                    id = 2L,
                    network = "udp",
                    destination = "10.0.0.1",
                    destPort = 53,
                    outbound = "direct",
                    active = false,
                ),
            ),
        )
        val logsList = listOf(
            LogEntryUi(1L, "2026-12-18T14:32:01Z", "info", "vpn", "tunnel up"),
            LogEntryUi(2L, "2026-12-18T14:32:02Z", "debug", "routing", "rules loaded"),
        )
        var clearedClosed = false
        var lastSettingsPatch = ""

        override fun listProfiles(): List<ProfileMetaUi> = profiles.toList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = true, profile = profiles.first())
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = snap
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 42L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "Warsaw", true, 42L, 84.0, "ok")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun listServers(): List<ServerLibraryItemUi> = servers.toList()
        override fun listRuleSets(): List<RuleSetUi> = ruleSets.toList()
        override fun getConnections(): ConnectionsSnapshotUi = conns
        override fun clearClosedConnections() {
            clearedClosed = true
            conns = conns.copy(closedCount = 0, connections = conns.connections.filter { it.active })
        }
        override fun getLogs(level: String, query: String): List<LogEntryUi> =
            logsList.filter { level.isEmpty() || it.level == level }
        override fun updateSettingsPatch(patchJson: String) {
            lastSettingsPatch = patchJson
        }
        override fun evaluateRoute(profileId: String, network: String, host: String, app: String): RouteDecisionUi =
            RouteDecisionUi(action = "server:Amsterdam", outbound = "Amsterdam", rule = "twitch.tv", matched = true)
    }

    @Test
    fun parsersDecodeConnectionsRuleSetsPreviewEnhancedTrafficAndShorohSettings() {
        val conns = MobileJsonParser.parseConnections(
            """{"active_count":1,"closed_count":0,"connections":[{"id":9,"network":"tcp","destination":"www.twitch.tv","dest_ip":"1.1.1.1","dest_port":443,"outbound":"Amsterdam","rule":"twitch.tv","reason":"rule:server","tx_bytes":500,"rx_bytes":1500,"active":true}]}"""
        )
        assertEquals(1, conns.activeCount)
        assertEquals("www.twitch.tv", conns.connections[0].destination)
        assertEquals("Amsterdam", conns.connections[0].outbound)

        val traffic = MobileJsonParser.parseTrafficHistory(
            """[{"timestamp_ms":1000,"tx_bps":100,"rx_bps":500,"active_streams":7,"servers":{"Amsterdam":{"tx_bps":40,"rx_bps":300,"active_streams":4}}}]"""
        )
        assertEquals(1, traffic.size)
        assertEquals(7, traffic[0].activeStreams)
        assertEquals(300.0, traffic[0].perServerRxBps["Amsterdam"]!!, 0.01)

        val settings = MobileJsonParser.parseSettings(
            """{"language":"ru","shoroh":{"enabled":false,"reduced_motion":true,"cursor_reaction":false},"workspace":{"compact_sidebar":true}}"""
        )
        assertFalse(settings.shoroh.enabled)
        assertTrue(settings.shoroh.reducedMotion)
        assertFalse(settings.shoroh.interactive)
        assertFalse(settings.wideSplitPanels)

        val preview = MobileJsonParser.parseImportPreview(
            """{"ok":false,"format":"links","server_count":1,"items":[{"line":1,"name":"Warsaw","duplicate":true}],"errors":[{"line":2,"message":"invalid link"}]}"""
        )
        assertFalse(preview.ok)
        assertEquals(1, preview.items.size)
        assertTrue(preview.items[0].duplicate)
        assertEquals(2, preview.errors[0].line)

        val subOp = MobileJsonParser.parseSubscriptionOpResult(
            """{"ok":true,"sync":{"added":1,"updated":1,"removed":1,"total":2,"added_names":["NewSrv"],"updated_names":["OldSrv"],"removed_names":["GoneSrv"]}}"""
        )
        assertEquals(listOf("NewSrv"), subOp.sync?.addedNames)
        assertEquals(listOf("OldSrv"), subOp.sync?.updatedNames)
        assertEquals(listOf("GoneSrv"), subOp.sync?.removedNames)
    }

    @Test
    fun navigationBackStackProfileSwitchPromptAndCreateRuleDraftNeverDisconnectVpn() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = RedesignFakeGateway()
        var stopCalls = 0
        var reconnectProfileId = ""

        val ctrl = ClientStateController(
            gateway = gw,
            scope = this,
            ioDispatcher = dispatcher,
            onStopVpnRequested = { stopCalls++ },
            onReconnectVpnRequested = { reconnectProfileId = it },
        )
        ctrl.refreshAll()
        runCurrent()

        // Navigating across all 5 tabs and pressing Back NEVER disconnects VPN.
        ctrl.selectSection(AppSection.MORE)
        ctrl.selectMorePage(MorePage.DIAGNOSTICS)
        assertTrue(ctrl.handleSystemBack())
        assertEquals(MorePage.MENU, ctrl.state.value.activeMorePage)
        assertTrue(ctrl.handleSystemBack())
        assertEquals(AppSection.OVERVIEW, ctrl.state.value.activeSection)
        assertEquals(0, stopCalls)

        // Switching to a different profile while running asks for explicit confirmation.
        ctrl.requestProfileSwitch("p2")
        assertEquals("p2", ctrl.state.value.pendingSwitchProfileId)
        assertEquals("p1", ctrl.state.value.activeProfileId)

        ctrl.confirmSwitchAndReconnect()
        runCurrent()
        assertNull(ctrl.state.value.pendingSwitchProfileId)
        assertEquals("p2", ctrl.state.value.activeProfileId)
        assertEquals("p2", reconnectProfileId)

        // Creating a rule draft from a Connection jumps cleanly to Rules with prefilled target.
        ctrl.createRuleDraftFromConnection(gw.conns.connections.first())
        runCurrent()
        assertEquals(AppSection.RULES, ctrl.state.value.activeSection)
        assertEquals(RulesTab.RULES, ctrl.state.value.activeRulesTab)
        assertEquals("www.twitch.tv", ctrl.state.value.pendingRouteDraft?.domain)
        assertEquals("direct", ctrl.state.value.pendingRouteDraft?.suggestedAction)

        // DEBUG log level filtering works end-to-end.
        ctrl.setLogLevelFilter("debug")
        runCurrent()
        assertEquals("debug", ctrl.state.value.logLevelFilter)
        assertEquals(1, ctrl.state.value.logs.size)
        assertEquals("debug", ctrl.state.value.logs.first().level)

        // Leaving Servers/Add tab clears staged secrets immediately.
        ctrl.selectSection(AppSection.SERVERS)
        ctrl.selectServersTab(ServersTab.ADD)
        ctrl.stageImportBytes("protom://secret".toByteArray(), fromClipboard = false)
        runCurrent()
        assertTrue(ctrl.state.value.importState.hasBuffer)
        ctrl.selectSection(AppSection.OVERVIEW)
        assertFalse(ctrl.state.value.importState.hasBuffer)

        // Route evaluation populates lastRouteEval.
        ctrl.evaluateRoute("p1", "www.twitch.tv")
        runCurrent()
        assertNotNull(ctrl.state.value.lastRouteEval)
        assertEquals("Amsterdam", ctrl.state.value.lastRouteEval?.outbound)
    }

    @Test
    fun mascotEngineTransitionsDeterministicallyAcrossVpnStates() {
        val engine = MascotEngine(MascotCompiledRig(MascotRigSpec.fallbackProcedural()))
        engine.setVpnState(MascotVpnState.CONNECTING, nowSec = 1.0)
        val snapConnecting = engine.step(1.016)
        assertTrue(snapConnecting.animating)

        engine.setVpnState(MascotVpnState.CONNECTED, nowSec = 2.0)
        val snapConnected = engine.step(2.016)
        assertTrue(snapConnected.animating)

        engine.setVpnState(MascotVpnState.FAILED, nowSec = 3.0)
        val snapFailed = engine.step(3.016)
        assertTrue(snapFailed.animating)
    }

    @Test
    fun ruleSetLineFormattingAndParsingRoundTripsAllMatcherKinds() {
        val original = RuleSetUi(
            id = "custom-1",
            name = "Regional Bypass",
            description = "Custom set",
            builtIn = false,
            domains = listOf("exact.example.com"),
            domainSuffixes = listOf("ir", "bank.local"),
            domainKeywords = listOf("intranet", "corp"),
            cidrs = listOf("10.0.0.0/8", "192.168.0.0/16"),
            apps = listOf("com.example.bank"),
            usedByProfiles = listOf("Home"),
        )
        val formatted = formatRuleSetLines(original)
        val reparsed = parseRuleLinesToSet(original.id, original.name, formatted, existing = original)

        assertEquals(original.domains, reparsed.domains)
        assertEquals(original.domainSuffixes, reparsed.domainSuffixes)
        assertEquals(original.domainKeywords, reparsed.domainKeywords)
        assertEquals(original.cidrs, reparsed.cidrs)
        assertEquals(original.description, reparsed.description)
        assertEquals(original.apps, reparsed.apps)
        assertEquals(original.usedByProfiles, reparsed.usedByProfiles)

        // Leading dot syntax also parses cleanly into domainSuffixes.
        val withLeadingDot = parseRuleLinesToSet(
            id = "custom-2",
            name = "Dot Suffix",
            raw = "# comment\n.example.org\nexact:api.test\nkeyword:stream\n172.16.0.0/12\n",
        )
        assertEquals(listOf("example.org"), withLeadingDot.domainSuffixes)
        assertEquals(listOf("api.test"), withLeadingDot.domains)
        assertEquals(listOf("stream"), withLeadingDot.domainKeywords)
        assertEquals(listOf("172.16.0.0/12"), withLeadingDot.cidrs)
    }

    @Test
    fun overviewMonitorTabOrderCanBeSwappedSafely() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = RedesignFakeGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        assertEquals(
            listOf(OverviewMonitorTab.CHARTS, OverviewMonitorTab.CONNECTIONS, OverviewMonitorTab.LOGS),
            ctrl.state.value.overviewTabOrder,
        )
        ctrl.swapOverviewTabs(0, 1)
        assertEquals(
            listOf(OverviewMonitorTab.CONNECTIONS, OverviewMonitorTab.CHARTS, OverviewMonitorTab.LOGS),
            ctrl.state.value.overviewTabOrder,
        )
        // Out-of-bounds swaps are safely ignored.
        ctrl.swapOverviewTabs(-1, 5)
        assertEquals(
            listOf(OverviewMonitorTab.CONNECTIONS, OverviewMonitorTab.CHARTS, OverviewMonitorTab.LOGS),
            ctrl.state.value.overviewTabOrder,
        )
    }
}
