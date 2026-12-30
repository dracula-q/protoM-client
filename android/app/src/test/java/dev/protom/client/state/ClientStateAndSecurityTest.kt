package dev.protom.client.state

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

@OptIn(ExperimentalCoroutinesApi::class)
class ClientStateAndSecurityTest {

    private class FakeGateway(
        var inMem: Boolean = false,
    ) : ControllerGateway {
        val stored = mutableListOf<ProfileMetaUi>()
        var currentSnap = SnapshotUi(inMemoryOnly = inMem, storageMode = if (inMem) "memory" else "keystore")
        var lastAllowExternal = false

        override fun listProfiles(): List<ProfileMetaUi> = stored.toList()

        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi {
            val text = raw.toString(Charsets.UTF_8)
            if (text.contains("0.0.0.0:1080") && !allowExternal) {
                return ValidationResultUi(
                    valid = false,
                    code = "external_listen",
                    field = "socks5",
                    message = "socks5 listen address is not loopback",
                )
            }
            if (text.contains("bad-link")) {
                return ValidationResultUi(
                    valid = false,
                    code = "invalid_link",
                    field = "links[0]",
                    message = "invalid link key length",
                )
            }
            return ValidationResultUi(
                valid = true,
                serverCount = 2,
                balanceMode = "site",
                socks5 = if (text.contains("0.0.0.0:1080")) "0.0.0.0:1080" else "127.0.0.1:1080",
                hasAuth = text.contains("socks5_auth"),
            )
        }

        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult {
            lastAllowExternal = allowExternal
            val meta = ProfileMetaUi(
                id = "prof-${stored.size + 1}",
                name = name.ifEmpty { "Amsterdam" },
                serverCount = 2,
                serverNames = listOf("ams-1", "fra-2"),
                balanceMode = "site",
                hasAuth = false,
                allowExternalListen = allowExternal,
            )
            stored.add(meta)
            return ImportCallResult(ok = true, profile = meta)
        }

        override fun renameProfile(id: String, newName: String) {
            val idx = stored.indexOfFirst { it.id == id }
            if (idx >= 0) stored[idx] = stored[idx].copy(name = newName)
        }

        override fun deleteProfile(id: String) {
            stored.removeAll { it.id == id }
        }

        override fun snapshot(): SnapshotUi = currentSnap.copy(
            inMemoryOnly = inMem,
            storageMode = if (inMem) "memory" else "keystore",
        )

        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "ams-1", true, 84L)

        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi {
            onProgress(3, 6, "handshake")
            return DiagnoseResultUi(
                serverIndex = serverIndex,
                serverName = "ams-1",
                connected = true,
                handshakeMs = 84L,
                throughputMibS = 9.4,
                report = "handshake  ok  84 ms",
            )
        }

        override fun cancelDiagnose() = Unit
        override fun inMemoryOnly(): Boolean = inMem
        override fun storageMode(): String = if (inMem) "memory" else "keystore"
        override fun retrySecureStorage(): Boolean = false
        override fun version(): String = "1.0.0"
    }

    @Test
    fun slowSettingsRefreshCannotRestoreSupersededButtonStateInEitherDirection() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        for ((before, after) in listOf(
            SessionState.RUNNING to SessionState.IDLE, SessionState.IDLE to SessionState.RUNNING,
        )) {
            val fake = FakeGateway()
            fake.currentSnap = SnapshotUi(sessionId = 7L, state = before)
            lateinit var ctrl: ClientStateController
            var eventDelivered = false
            val gw = object : ControllerGateway by fake {
                override fun snapshot(): SnapshotUi {
                    // Simulate transient read failure after an authoritative event.
                    check(!eventDelivered)
                    return fake.snapshot()
                }
                override fun getSettings(): SettingsUi {
                    eventDelivered = true
                    ctrl.onLifecycleEvent(LifecycleEventUi(1, 7L, after, ServerHealth.UNKNOWN, ""))
                    return SettingsUi()
                }
            }
            ctrl = ClientStateController(gw, this, dispatcher)
            ctrl.refreshAll()
            runCurrent()
            assertTrue(eventDelivered)
            assertEquals(after, ctrl.state.value.snapshot.state)
        }
    }

    @Test
    fun dispatchedCommandsReconcileEvenWithoutLifecycleEventsOrActivityResume() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val fake = FakeGateway()
        val ctrl = ClientStateController(fake, this, dispatcher)
        fake.currentSnap = SnapshotUi(sessionId = 3, state = SessionState.IDLE)
        ctrl.refreshSnapshot()
        runCurrent()
        ctrl.onManualCommandDispatched(connected = true)
        advanceTimeBy(250)
        assertEquals(SessionState.IDLE, ctrl.state.value.snapshot.state)
        fake.currentSnap = SnapshotUi(sessionId = 4, state = SessionState.RUNNING)
        advanceTimeBy(500)
        runCurrent()
        assertEquals(SessionState.RUNNING, ctrl.state.value.snapshot.state)
        ctrl.onManualCommandDispatched(connected = false)
        fake.currentSnap = fake.currentSnap.copy(state = SessionState.IDLE)
        advanceTimeBy(250)
        runCurrent()
        assertEquals(SessionState.IDLE, ctrl.state.value.snapshot.state)
    }

    @Test
    fun delayedSnapshotCannotOverwriteAnEventEvenWithinOneSession() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val fake = FakeGateway()
        lateinit var ctrl: ClientStateController
        var reads = 0
        val gw = object : ControllerGateway by fake {
            override fun snapshot(): SnapshotUi {
                check(reads++ == 0)  // no compensating poll to mask a regression
                val inFlight = SnapshotUi(sessionId = 9L, state = SessionState.RUNNING)
                ctrl.onLifecycleEvent(LifecycleEventUi(1, 9L, SessionState.IDLE, ServerHealth.UNKNOWN, ""))
                return inFlight
            }
        }
        ctrl = ClientStateController(gw, this, dispatcher)
        ctrl.refreshSnapshot()
        runCurrent()
        assertTrue(reads >= 1)
        assertEquals(9L, ctrl.state.value.snapshot.sessionId)
        assertEquals(SessionState.IDLE, ctrl.state.value.snapshot.state)
    }

    @Test
    fun replacementControllerCanStartAtASmallerSessionIdButSameSourceCannot() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val fake = FakeGateway()
        val ctrl = ClientStateController(fake, this, dispatcher)
        val firstService = Any()
        ctrl.onSessionSourceAttached(firstService)
        fake.currentSnap = SnapshotUi(sessionId = 13L, state = SessionState.RUNNING)
        ctrl.refreshSnapshot()
        runCurrent()
        fake.currentSnap = SnapshotUi(sessionId = 1L, state = SessionState.IDLE)
        ctrl.onSessionSourceAttached(firstService)
        ctrl.refreshSnapshot()
        runCurrent()
        assertEquals(13L, ctrl.state.value.snapshot.sessionId)
        ctrl.onSessionSourceAttached(Any())
        ctrl.refreshSnapshot()
        runCurrent()
        assertEquals(1L, ctrl.state.value.snapshot.sessionId)
        assertEquals(SessionState.IDLE, ctrl.state.value.snapshot.state)
    }

    @Test
    fun selectedPackagesAreNotReportedMissingUntilInventorySucceeded() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        var attempt = 0
        val release = kotlinx.coroutines.CompletableDeferred<Unit>()
        val app = InstalledAppInfo("org.example.installed", "Installed")
        val missing = "org.example.other"
        val ctrl = ClientStateController(FakeGateway(), this, dispatcher, onLoadInstalledApps = {
            when (++attempt) {
                1 -> error("unavailable")
                2 -> { release.await(); listOf(app) }
                else -> error("temporary failure")
            }
        })
        fun missingApps(): List<String> {
            val ui = ctrl.state.value
            return dev.protom.client.ui.RoutesSplitTunnelLogic.missingSavedApps(
                ui.installedAppsCatalogKnown, listOf(app.packageName, missing), ui.installedApps.map { it.packageName }.toSet(), "",
            )
        }
        assertEquals(emptyList<String>(), missingApps())
        ctrl.refreshInstalledApps()
        runCurrent()
        assertTrue(ctrl.state.value.installedAppsLoadFailed)
        assertEquals(emptyList<String>(), missingApps())
        ctrl.refreshInstalledApps()
        runCurrent()
        assertTrue(ctrl.state.value.loadingInstalledApps)
        assertEquals(emptyList<String>(), missingApps())
        release.complete(Unit)
        runCurrent()
        assertEquals(listOf(missing), missingApps())
        ctrl.refreshInstalledApps()
        runCurrent()
        assertEquals(listOf(app), ctrl.state.value.installedApps)
        assertEquals(listOf(missing), missingApps())
    }

    @Test
    fun formattersMatchDesignSystemSpec() {
        assertEquals(FormattedBytes("0", "B"), Formatters.formatBytes(0))
        assertEquals(FormattedBytes("999", "B"), Formatters.formatBytes(999))
        assertEquals(FormattedBytes("1.0", "KB"), Formatters.formatBytes(1_000))
        assertEquals(FormattedBytes("12.4", "MB"), Formatters.formatBytes(12_400_000))
        assertEquals("84 ms", Formatters.formatLatency(84))
        assertEquals("1.24 s", Formatters.formatLatency(1240))
        assertEquals("timeout", Formatters.formatLatency(null, timedOut = true))
        assertEquals("—", Formatters.formatLatency(null))
        assertEquals("01:24:07", Formatters.formatUptime(5047))
        assertEquals("2d 00:00:05", Formatters.formatUptime(2 * 86400 + 5))
    }

    @Test
    fun secretRedactionScrubsCanaryLinkKeysAndPasswords() {
        val canaryUid = "deadbeefcafebabe"
        val canaryPsk = "a".repeat(64)
        val canarySecret = "b".repeat(64)
        val raw = "failed dialing protom://$canaryUid:$canaryPsk@1.2.3.4:443?secret=$canarySecret password=\"TopSecret99\""
        val clean = Formatters.sanitizeText(raw)
        assertFalse(clean.contains(canaryUid))
        assertFalse(clean.contains(canaryPsk))
        assertFalse(clean.contains(canarySecret))
        assertFalse(clean.contains("TopSecret99"))
        assertTrue(clean.contains("[REDACTED]"))
    }

    @Test
    fun writeOnlyImportSummaryNeverLeaksRawSecretsAndClearsClipboard() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gateway = FakeGateway(inMem = false)
        var clipboardCleared = false
        val ctrl = ClientStateController(
            gateway = gateway,
            scope = this,
            ioDispatcher = dispatcher,
            onClearClipboard = { clipboardCleared = true },
        )

        val canaryPsk = "0123456789abcdef".repeat(4)
        val canaryLink = "protom://abcdef0123456789:$canaryPsk@198.51.100.9:443?secret=$canaryPsk#ams-1"
        ctrl.stageImportBytes(canaryLink.toByteArray(Charsets.UTF_8), fromClipboard = true)
        runCurrent()

        val stagedState = ctrl.state.value
        assertTrue(stagedState.importState.hasBuffer)
        assertEquals("1 link", stagedState.importState.summary?.label)
        assertTrue(stagedState.importState.canImport)

        // Verify UI state contains ZERO secret material anywhere.
        val dumped = stagedState.toString()
        assertFalse(dumped.contains(canaryPsk))
        assertFalse(dumped.contains("protom://"))
        assertFalse(dumped.contains("198.51.100.9"))

        ctrl.commitImport()
        runCurrent()

        assertTrue("Clipboard must be cleared after clipboard import", clipboardCleared)
        assertFalse(ctrl.state.value.importState.hasBuffer)
        assertEquals(1, ctrl.state.value.profiles.size)
        assertTrue(ctrl.state.value.toastMessage!!.contains("clipboard cleared"))

        // Verify toast auto-dismisses after 3.2 s.
        advanceTimeBy(3_201L)
        runCurrent()
        assertNull(ctrl.state.value.toastMessage)
    }

    @Test
    fun externalListenRequiresExplicitCheckboxAck() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gateway = FakeGateway(inMem = false)
        val ctrl = ClientStateController(gateway = gateway, scope = this, ioDispatcher = dispatcher)

        val json = """{"socks5":"0.0.0.0:1080","links":["protom://x"]}"""
        ctrl.stageImportBytes(json.toByteArray(Charsets.UTF_8), fromClipboard = false)
        runCurrent()

        assertTrue(ctrl.state.value.importState.requiresExternalAck)
        assertTrue(ctrl.state.value.importState.externalWithoutAuth)
        assertFalse(ctrl.state.value.importState.canImport)

        ctrl.setExternalAckChecked(true)
        assertTrue(ctrl.state.value.importState.canImport)

        ctrl.commitImport()
        runCurrent()
        assertTrue(gateway.lastAllowExternal)
        assertEquals(1, ctrl.state.value.profiles.size)
    }

    @Test
    fun memoryOnlyFallbackShowsBannerAndRequiresExplicitConfirm() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gateway = FakeGateway(inMem = true)
        val ctrl = ClientStateController(gateway = gateway, scope = this, ioDispatcher = dispatcher)

        ctrl.refreshAll()
        runCurrent()

        assertNotNull(ctrl.state.value.banner)
        assertEquals(BannerTone.WARNING, ctrl.state.value.banner?.tone)
        assertTrue(ctrl.state.value.banner!!.message.contains("memory"))

        ctrl.stageImportBytes("protom://x".toByteArray(Charsets.UTF_8), fromClipboard = false)
        runCurrent()
        assertTrue(ctrl.state.value.importState.pendingMemoryOnlyConfirm)

        // Commit blocked until user confirms memory-only storage.
        ctrl.commitImport()
        runCurrent()
        assertEquals(0, ctrl.state.value.profiles.size)

        ctrl.confirmMemoryOnlyImport()
        ctrl.commitImport()
        runCurrent()
        assertEquals(1, ctrl.state.value.profiles.size)
    }

    @Test
    fun lifecycleTransitionsDropStaleSessionEventsAndHandleVpnDenied() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gateway = FakeGateway()
        val ctrl = ClientStateController(gateway = gateway, scope = this, ioDispatcher = dispatcher)

        ctrl.onLifecycleEvent(LifecycleEventUi(1, session = 5, state = SessionState.STARTING, server = ServerHealth.UNKNOWN, error = ""))
        assertEquals(SessionState.STARTING, ctrl.state.value.snapshot.state)
        assertEquals(5L, ctrl.state.value.snapshot.sessionId)

        ctrl.onLifecycleEvent(LifecycleEventUi(1, session = 5, state = SessionState.RUNNING, server = ServerHealth.OK, error = ""))
        assertEquals(SessionState.RUNNING, ctrl.state.value.snapshot.state)

        // Late event from older session 4 MUST be ignored.
        ctrl.onLifecycleEvent(LifecycleEventUi(1, session = 4, state = SessionState.FAILED, server = ServerHealth.FAILED, error = "stale"))
        assertEquals(SessionState.RUNNING, ctrl.state.value.snapshot.state)
        assertEquals(5L, ctrl.state.value.snapshot.sessionId)

        // VPN permission denied sets clean FAILED state.
        ctrl.onVpnPermissionDenied()
        assertEquals(SessionState.FAILED, ctrl.state.value.snapshot.state)
        assertEquals("VPN permission denied", ctrl.state.value.snapshot.lastError)
        assertEquals("VPN_DENIED", ctrl.state.value.snapshot.lastErrorCode)
    }

    @Test
    fun parsesVersionedEventAndSnapshotJsonCleanly() {
        val ev = MobileJsonParser.parseEvent("""{"version":1,"session":42,"state":"running","server":"ok","error":""}""")
        assertNotNull(ev)
        assertEquals(1, ev!!.version)
        assertEquals(42L, ev.session)
        assertEquals(SessionState.RUNNING, ev.state)
        assertEquals(ServerHealth.OK, ev.server)

        // Unsupported schema version is rejected cleanly.
        assertNull(MobileJsonParser.parseEvent("""{"version":99,"session":1,"state":"running","server":"ok","error":""}"""))

        val snap = MobileJsonParser.parseSnapshot(
            """{"version":1,"session_id":42,"state":"running","server_state":"ok","uptime_sec":95,"mtu":1500,"storage_mode":"keystore","in_memory_only":false,"counters":{"payload_tx_bytes":1000,"payload_rx_bytes":2500,"transport_tx_bytes":1200,"transport_rx_bytes":2800,"direct_udp_tx_bytes":100,"direct_udp_rx_bytes":200,"active_streams":3,"pool_conns":2,"cutoff_limit":8}}"""
        )
        assertEquals(42L, snap.sessionId)
        assertEquals(1000L, snap.counters.payloadTxBytes)
        assertEquals(1300L, snap.counters.totalWireTxBytes)
        assertEquals(3000L, snap.counters.totalWireRxBytes)
    }
}
