package dev.protom.client.state

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

@OptIn(ExperimentalCoroutinesApi::class)
class RuleSetSelectionPreservationTest {

    private data class FakeRuleSet(
        val id: String,
        val name: String,
        val enabled: Boolean,
        var lastError: String = "",
        var suffixes: List<String> = listOf("known-good.example"),
    )

    private class SelectionGateway : ControllerGateway {
        val lock = Any()
        val profiles = listOf("p1", "p2")
        val ruleSets = linkedMapOf(
            "set-on" to FakeRuleSet("set-on", "Enabled Set", enabled = true),
            "set-off" to FakeRuleSet("set-off", "Disabled Set", enabled = false, lastError = ""),
        )
        val links = mutableMapOf(
            "p1" to mutableListOf(
                ProfileRuleSetLinkUi(ruleSetId = "set-on", enabled = true),
                ProfileRuleSetLinkUi(ruleSetId = "set-off", enabled = false),
            ),
            "p2" to mutableListOf<ProfileRuleSetLinkUi>(),
        )
        val ruleSetQueries = mutableListOf<String>()
        var updateSucceeds = true
        @Volatile var updateEntered: CountDownLatch? = null
        @Volatile var updateRelease: CountDownLatch? = null
        var mirror = "direct"

        private fun profileMeta(id: String) = ProfileMetaUi(
            id = id,
            name = "Profile $id",
            serverCount = 1,
            serverNames = listOf("Warsaw"),
            balanceMode = "single",
            hasAuth = false,
            allowExternalListen = false,
            serverIds = listOf("s1"),
            ruleSetIds = synchronized(lock) { links[id].orEmpty().filter { it.enabled }.map { it.ruleSetId } },
        )

        override fun listProfiles(): List<ProfileMetaUi> = profiles.map(::profileMeta)

        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")

        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = true, profile = profileMeta("p1"))

        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}

        override fun snapshot(): SnapshotUi = SnapshotUi(
            sessionId = 1L,
            state = SessionState.IDLE,
            profileId = "",
            profileName = "",
        )

        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 12L)

        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (Int, Int, String) -> Unit,
        ): DiagnoseResultUi = DiagnoseResultUi(serverIndex, "Warsaw", true, 12L, 1.0, "ok")

        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = false
        override fun storageMode(): String = "keystore"
        override fun retrySecureStorage(): Boolean = true
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = SettingsUi(selectedProfileId = "p1", ruleSetMirror = mirror)

        override fun getProfileDetail(profileId: String): ProfileDetailUi = synchronized(lock) {
            ProfileDetailUi(
                id = profileId,
                name = "Profile $profileId",
                revision = 1L,
                serverIds = listOf("s1"),
                serverNames = listOf("Warsaw"),
                ruleSetIds = links[profileId].orEmpty().filter { it.enabled }.map { it.ruleSetId },
                ruleSetLinks = links[profileId].orEmpty().map { it.copy() },
                routing = RoutingConfigUi(defaultAction = "proxy"),
            )
        }

        private fun setForProfile(profileId: String): List<RuleSetUi> = synchronized(lock) {
            val profileLinks = links[profileId].orEmpty().associateBy { it.ruleSetId }
            ruleSets.values.map { rs ->
                val link = profileLinks[rs.id]
                val status = when {
                    link == null -> "not_attached"
                    !link.enabled -> "attached_disabled"
                    !rs.enabled -> "attached_disabled"
                    else -> "active"
                }
                RuleSetUi(
                    id = rs.id,
                    name = rs.name,
                    builtIn = true,
                    enabled = rs.enabled,
                    attachmentStatus = status,
                    domainSuffixes = rs.suffixes,
                    lastError = rs.lastError,
                    remoteUrl = "https://example.org/${rs.id}.txt",
                )
            }
        }

        override fun listRuleSets(): List<RuleSetUi> = setForProfile("p1")

        override fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> {
            synchronized(lock) { ruleSetQueries.add(profileId) }
            return setForProfile(profileId)
        }

        override fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RuleSetOpResult {
            updateEntered?.countDown()
            updateRelease?.await(5, TimeUnit.SECONDS)
            return synchronized(lock) {
                val current = ruleSets[ruleSetId] ?: return RuleSetOpResult(ok = false, error = "missing")
                if (updateSucceeds) {
                    val updated = current.copy(
                        suffixes = listOf("fresh.example"),
                        lastError = "",
                    )
                    ruleSets[ruleSetId] = updated
                    RuleSetOpResult(ok = true, ruleSet = setForProfile("p1").first { it.id == ruleSetId })
                } else {
                    val updated = current.copy(lastError = "download failed: HTTP 500")
                    ruleSets[ruleSetId] = updated
                    RuleSetOpResult(ok = false, error = "download failed: HTTP 500")
                }
            }
        }

        override fun setProfileRuleSetLink(profileId: String, link: ProfileRuleSetLinkUi): ProfileSaveResult {
            synchronized(lock) {
                val existing = links.getOrPut(profileId) { mutableListOf() }
                val idx = existing.indexOfFirst { it.ruleSetId == link.ruleSetId }
                if (idx >= 0) existing[idx] = link.copy() else existing.add(link.copy())
            }
            return ProfileSaveResult(ok = true, profile = profileMeta(profileId))
        }

        override fun setRuleSetEnabled(ruleSetId: String, enabled: Boolean): RuleSetOpResult = synchronized(lock) {
            val current = ruleSets[ruleSetId] ?: return RuleSetOpResult(ok = false, error = "missing")
            ruleSets[ruleSetId] = current.copy(enabled = enabled)
            RuleSetOpResult(ok = true, ruleSet = setForProfile("p1").first { it.id == ruleSetId })
        }

        override fun setSelectedProfile(profileId: String) {}
        override fun setRuleSetMirror(mirror: String) { this.mirror = mirror }
    }

    private fun setOn(state: ClientUiState) = state.ruleSets.first { it.id == "set-on" }
    private fun setOff(state: ClientUiState) = state.ruleSets.first { it.id == "set-off" }

    @Test
    fun selectionPreservedAcrossSingleUpdateSuccessFailureCatalogAndReopen() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = SelectionGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()
        assertTrue(setOn(ctrl.state.value).enabled)
        assertEquals("active", setOn(ctrl.state.value).attachmentStatus)
        assertFalse(setOff(ctrl.state.value).enabled)
        assertEquals("attached_disabled", setOff(ctrl.state.value).attachmentStatus)

        // Single set update success.
        gw.updateSucceeds = true
        ctrl.applyRemoteRuleSetUpdate("set-on", "")
        runCurrent()
        assertTrue(setOn(ctrl.state.value).enabled)
        assertEquals("active", setOn(ctrl.state.value).attachmentStatus)
        assertEquals(listOf("fresh.example"), setOn(ctrl.state.value).domainSuffixes)
        assertEquals(
            true,
            ctrl.state.value.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-on" }?.enabled,
        )

        // Single set update failure.
        gw.updateSucceeds = false
        ctrl.applyRemoteRuleSetUpdate("set-on", "")
        runCurrent()
        assertTrue(setOn(ctrl.state.value).enabled)
        assertEquals("active", setOn(ctrl.state.value).attachmentStatus)
        assertTrue(setOn(ctrl.state.value).lastError.contains("download failed"))
        assertEquals(
            true,
            ctrl.state.value.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-on" }?.enabled,
        )

        // Disabled set update success must stay disabled.
        gw.updateSucceeds = true
        ctrl.applyRemoteRuleSetUpdate("set-off", "")
        runCurrent()
        assertFalse(setOff(ctrl.state.value).enabled)
        assertEquals("attached_disabled", setOff(ctrl.state.value).attachmentStatus)
        assertEquals(
            false,
            ctrl.state.value.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-off" }?.enabled,
        )

        // Catalog search refresh preserves choices (Android catalog sync UI removed).
        ctrl.searchRoutingCatalog("")
        runCurrent()
        assertTrue(setOn(ctrl.state.value).enabled)
        assertFalse(setOff(ctrl.state.value).enabled)

        // Reopen the app: a fresh controller reloads the persisted gateway state.
        val reopened = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        reopened.refreshAll()
        runCurrent()
        assertTrue(setOn(reopened.state.value).enabled)
        assertEquals("active", setOn(reopened.state.value).attachmentStatus)
        assertFalse(setOff(reopened.state.value).enabled)
        assertEquals("attached_disabled", setOff(reopened.state.value).attachmentStatus)
        assertEquals(
            true,
            reopened.state.value.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-on" }?.enabled,
        )
        assertEquals(
            false,
            reopened.state.value.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-off" }?.enabled,
        )
    }

    @Test
    fun toggleRacingWithInFlightUpdatePreservesLatestSelection() = runBlocking {
        val gw = SelectionGateway()
        gw.updateSucceeds = true
        gw.updateEntered = CountDownLatch(1)
        gw.updateRelease = CountDownLatch(1)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val ctrl = ClientStateController(gateway = gw, scope = scope, ioDispatcher = Dispatchers.IO)
        try {
            ctrl.refreshAll()
            waitUntil { ctrl.state.value.ruleSets.any { it.id == "set-on" && it.attachmentStatus == "active" } }

            ctrl.applyRemoteRuleSetUpdate("set-on", "")
            assertTrue(gw.updateEntered!!.await(4, TimeUnit.SECONDS))

            // User turns the ready set off while the content update is still downloading.
            ctrl.setProfileRuleSetLink("p1", ProfileRuleSetLinkUi(ruleSetId = "set-on", enabled = false))
            ctrl.setRuleSetEnabled("set-on", false)
            waitUntil {
                synchronized(gw.lock) {
                    gw.links["p1"]?.firstOrNull { it.ruleSetId == "set-on" }?.enabled == false &&
                        gw.ruleSets["set-on"]?.enabled == false
                }
            }

            gw.updateRelease!!.countDown()
            waitUntil {
                val state = ctrl.state.value
                val on = state.ruleSets.firstOrNull { it.id == "set-on" }
                val link = state.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-on" }
                on != null && !on.enabled && on.attachmentStatus == "attached_disabled" &&
                    on.domainSuffixes == listOf("fresh.example") && link?.enabled == false
            }
            val finalState = ctrl.state.value
            assertFalse(setOn(finalState).enabled)
            assertEquals("attached_disabled", setOn(finalState).attachmentStatus)
            assertEquals(listOf("fresh.example"), setOn(finalState).domainSuffixes)
            assertEquals(
                false,
                finalState.editingProfileDetail?.ruleSetLinks?.firstOrNull { it.ruleSetId == "set-on" }?.enabled,
            )
        } finally {
            gw.updateRelease?.countDown()
            scope.cancel()
        }
    }

    @Test
    fun toggleWhileEditingDifferentProfileRefreshesEditingProfileNotActive() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = SelectionGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()
        ctrl.selectEditingRoutesProfile("p2")
        runCurrent()
        assertEquals("p2", ctrl.state.value.editingRoutesProfile?.id)
        gw.ruleSetQueries.clear()

        ctrl.setRuleSetEnabled("set-on", false)
        runCurrent()

        assertTrue("expected profile-scoped refresh for editing profile", "p2" in gw.ruleSetQueries)
        assertFalse("must not refresh sets for active profile instead of edited one", "p1" in gw.ruleSetQueries)
        assertEquals("p2", ctrl.state.value.editingProfileDetail?.id)
    }
}

private fun waitUntil(timeoutMs: Long = 4_000L, condition: () -> Boolean) {
    val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
    while (!condition()) {
        if (System.nanoTime() > deadline) throw AssertionError("timed out waiting for condition")
        Thread.sleep(10L)
    }
}
