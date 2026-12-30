package dev.protom.client.state

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class SavePersistAckRegressionTest {

    private class AckGateway : ControllerGateway {
        var storedMtu = MtuRules.DEFAULT
        var failMtu = false
        var failSplit = false
        var failProfile = false
        var failRouting = false
        var failRuleSet = false
        var split = SplitTunnelUi()
        var profile = ProfileDetailUi(id = "p1", name = "Home", revision = 1L)
        var failRoutingReadBack = false

        override fun listProfiles(): List<ProfileMetaUi> = emptyList()
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = false)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = false)
        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}
        override fun snapshot(): SnapshotUi = SnapshotUi()
        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "", false, 0L)
        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (step: Int, total: Int, label: String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "", false, 0L, 0.0, "")
        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"
        override fun getSettings(): SettingsUi = SettingsUi(mtu = storedMtu, splitTunnel = split)
        override fun updateSettingsPatch(patchJson: String) {
            if (failMtu) throw IllegalStateException("storage write failed")
            storedMtu = org.json.JSONObject(patchJson).getInt("mtu")
        }
        override fun setSplitTunnel(splitTunnel: SplitTunnelUi) {
            if (failSplit) throw IllegalStateException("split write failed")
            split = splitTunnel
        }
        override fun saveProfileDetail(detail: ProfileDetailUi): ProfileSaveResult =
            if (failProfile) ProfileSaveResult(ok = false, error = "profile write failed")
            else ProfileSaveResult(
                ok = true,
                profile = ProfileMetaUi(
                    id = detail.id,
                    name = detail.name,
                    serverCount = 0,
                    serverNames = emptyList(),
                    balanceMode = "single",
                    hasAuth = false,
                    allowExternalListen = false,
                ),
            )
        override fun getProfileDetail(profileId: String): ProfileDetailUi {
            if (failRoutingReadBack) error("routing detail unavailable")
            return profile.copy(id = profileId)
        }
        override fun setProfileRouting(profileId: String, routing: RoutingConfigUi, expectedRevision: Long) {
            if (failRouting) throw IllegalStateException("routing write failed")
            profile = profile.copy(
                revision = profile.revision + 1,
                routing = routing.copy(rules = routing.rules.map { it.copy(comment = it.comment.ifEmpty { it.name }) }),
            )
        }
        override fun saveRuleSet(ruleSet: RuleSetUi): RuleSetOpResult =
            if (failRuleSet) RuleSetOpResult(ok = false, error = "rule set write failed")
            else RuleSetOpResult(ok = true, ruleSet = ruleSet)
    }

    @Test
    fun successfulAndFailedWritesEmitPersistAck() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = AckGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        ctrl.setMtu(1400)
        runCurrent()
        val mtuOk = ctrl.state.value.persistAck
        assertNotNull(mtuOk)
        assertEquals("mtu", mtuOk!!.channel)
        assertTrue(mtuOk.ok)

        gw.failMtu = true
        ctrl.setMtu(1280)
        runCurrent()
        val mtuFail = ctrl.state.value.persistAck
        assertNotNull(mtuFail)
        assertEquals("mtu", mtuFail!!.channel)
        assertFalse(mtuFail.ok)
        assertTrue(mtuFail.seq > mtuOk.seq)

        gw.failMtu = false
        ctrl.saveSplitTunnel(SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, apps = listOf("org.example.app")))
        runCurrent()
        val splitOk = ctrl.state.value.persistAck
        assertEquals("split", splitOk!!.channel)
        assertTrue(splitOk.ok)

        gw.failSplit = true
        ctrl.saveSplitTunnel(SplitTunnelUi(mode = SplitTunnelMode.INCLUDE, apps = listOf("org.example.other")))
        runCurrent()
        val splitFail = ctrl.state.value.persistAck
        assertEquals("split", splitFail!!.channel)
        assertFalse(splitFail.ok)
        assertEquals(false, ctrl.state.value.persistAcks["split"]?.ok)
        assertEquals(mtuFail.seq, ctrl.state.value.persistAcks["mtu"]?.seq)
        assertEquals(false, ctrl.state.value.persistAcks["mtu"]?.ok)
    }

    @Test
    fun backToBackAppsAndDestinationsSavesMergeBothAndAckIndependently() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = AckGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        val old = SplitTunnelUi(mode = SplitTunnelMode.EXCLUDE, domains = listOf("old.test"))
        gw.split = old
        ctrl.refreshAll()
        runCurrent()
        // Both editors still show the same old snapshot when Save is pressed.
        ctrl.saveSplitEdit(SplitEditor.APPS, old, old.copy(apps = listOf("test.browser"), mode = SplitTunnelMode.INCLUDE))
        ctrl.saveSplitEdit(SplitEditor.DESTINATIONS, old, old.copy(domains = listOf("new.test"), domainMode = SplitTunnelMode.EXCLUDE))
        runCurrent()
        assertEquals(SplitTunnelUi(SplitTunnelMode.INCLUDE, listOf("new.test"), apps = listOf("test.browser"), domainMode = SplitTunnelMode.EXCLUDE), gw.split)
        assertEquals(gw.split, ctrl.state.value.settings.splitTunnel)
        val firstAck = ctrl.state.value.persistAckFor(SplitEditor.APPS.ackChannel)
        assertEquals(true, firstAck?.ok)
        assertEquals(true, ctrl.state.value.persistAckFor(SplitEditor.DESTINATIONS.ackChannel)?.ok)

        gw.failSplit = true
        ctrl.saveSplitEdit(SplitEditor.DESTINATIONS, gw.split, gw.split.copy(domains = emptyList()))
        runCurrent()
        assertEquals(false, ctrl.state.value.persistAckFor(SplitEditor.DESTINATIONS.ackChannel)?.ok)
        assertEquals(firstAck, ctrl.state.value.persistAckFor(SplitEditor.APPS.ackChannel))
        assertEquals(listOf("new.test"), gw.split.domains)
    }

    @Test
    fun profileRoutingAndRuleSetWritesKeepTheirOwnAcks() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = AckGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        ctrl.saveProfileDetail(ProfileDetailUi(id = "p1", name = "Home"))
        runCurrent()
        assertEquals("profile:p1", ctrl.state.value.persistAcks["profile:p1"]?.channel)
        assertEquals(true, ctrl.state.value.persistAcks["profile:p1"]?.ok)

        gw.failProfile = true
        ctrl.saveProfileDetail(ProfileDetailUi(id = "p1", name = "Home 2"))
        runCurrent()
        assertEquals(false, ctrl.state.value.persistAcks["profile:p1"]?.ok)

        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "direct"))
        runCurrent()
        assertEquals(true, ctrl.state.value.persistAcks["routes:p1"]?.ok)

        gw.failRouting = true
        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "proxy"))
        runCurrent()
        assertEquals(false, ctrl.state.value.persistAcks["routes:p1"]?.ok)

        ctrl.saveRuleSet(RuleSetUi(id = "rs1", name = "Mine"))
        runCurrent()
        assertEquals(true, ctrl.state.value.persistAcks["ruleset:rs1"]?.ok)

        gw.failRuleSet = true
        ctrl.saveRuleSet(RuleSetUi(id = "rs1", name = "Mine 2"))
        runCurrent()
        assertEquals(false, ctrl.state.value.persistAcks["ruleset:rs1"]?.ok)
        assertEquals(false, ctrl.state.value.persistAcks["profile:p1"]?.ok)
    }

    @Test
    fun routingAckCarriesTheCanonicalRevisionReadAfterWrite() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = AckGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.loadProfileDetail("p1")
        runCurrent()

        val rule = RouteRuleUi(name = "example.invalid", domainSuffixes = listOf("example.invalid"), action = "direct")
        ctrl.saveProfileRouting("p1", RoutingConfigUi(rules = listOf(rule)))
        runCurrent()

        val snapshot = ctrl.state.value
        val ack = checkNotNull(snapshot.persistAckFor("routes:p1"))
        val detail = checkNotNull(snapshot.editingProfileDetail)
        assertTrue(ack.ok)
        assertEquals(2L, ack.routingReadBackRevision)
        assertEquals(ack.routingReadBackRevision, detail.revision)
        assertEquals(rule.copy(comment = "example.invalid"), detail.routing.rules.single())

        gw.failRoutingReadBack = true
        ctrl.saveProfileRouting("p1", RoutingConfigUi(defaultAction = "block"))
        runCurrent()
        val writeWithoutReadback = checkNotNull(ctrl.state.value.persistAckFor("routes:p1"))
        assertTrue(writeWithoutReadback.ok)
        assertEquals(null, writeWithoutReadback.routingReadBackRevision)
    }
}
