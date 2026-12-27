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
class AndroidIntegrationRegressionTest {

    private open class IntegrationGateway : ControllerGateway {
        val profile = ProfileMetaUi(
            id = "p1",
            name = "Home",
            serverCount = 1,
            serverNames = listOf("Warsaw"),
            balanceMode = "single",
            hasAuth = false,
            allowExternalListen = false,
            serverIds = listOf("s1"),
        )
        val ruleSetQueries = mutableListOf<String>()
        val catalogQueries = mutableListOf<String>()
        val detailQueries = mutableListOf<String>()
        var ruleSetError = ""
        var catalogItems: List<RoutingCatalogEntryUi> = emptyList()
        var applyResult: RuleSetOpResult = RuleSetOpResult(ok = true)
        var lastApplyArgs: Pair<String, String>? = null
        var diagnoseHandler: ((Int, (Int, Int, String) -> Unit) -> DiagnoseResultUi)? = null

        override fun listProfiles(): List<ProfileMetaUi> = listOf(profile)

        override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
            ValidationResultUi(valid = true, serverCount = 1, balanceMode = "single")

        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
            ImportCallResult(ok = true, profile = profile)

        override fun renameProfile(id: String, newName: String) {}
        override fun deleteProfile(id: String) {}

        override fun snapshot(): SnapshotUi = SnapshotUi(
            sessionId = 1L,
            state = SessionState.IDLE,
            profileId = "p1",
            profileName = "Home",
        )

        override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
            ProbeResultUi(serverIndex, "Warsaw", true, 12L)

        override fun diagnose(
            profileId: String,
            serverIndex: Int,
            onProgress: (step: Int, total: Int, label: String) -> Unit,
        ): DiagnoseResultUi = diagnoseHandler?.invoke(serverIndex, onProgress)
            ?: DiagnoseResultUi(serverIndex, "Warsaw", true, 12L, 1.0, "connect: ok")

        override fun cancelDiagnose() {}
        override fun inMemoryOnly(): Boolean = true
        override fun storageMode(): String = "memory"
        override fun retrySecureStorage(): Boolean = false
        override fun version(): String = "1.0.0"

        override fun getSettings(): SettingsUi = SettingsUi(selectedProfileId = "p1")

        override fun getProfileDetail(profileId: String): ProfileDetailUi {
            detailQueries.add(profileId)
            return ProfileDetailUi(
                id = profileId,
                name = "Profile $profileId",
                revision = 1L,
                serverIds = listOf("s1"),
                serverNames = listOf("Warsaw"),
                routing = RoutingConfigUi(defaultAction = "proxy"),
            )
        }

        override fun listRuleSets(): List<RuleSetUi> {
            ruleSetQueries.add("<all>")
            return sets("all")
        }

        override fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> {
            ruleSetQueries.add(profileId)
            return sets(profileId)
        }

        private fun sets(key: String): List<RuleSetUi> = listOf(
            RuleSetUi(
                id = "rs-$key",
                name = "Set $key",
                builtIn = true,
                enabled = true,
                attachmentStatus = "not_attached",
                remoteUrls = listOf("https://example.org/rules.txt"),
                lastError = if (key == "p1") ruleSetError else "",
            )
        )

        override fun searchRoutingCatalog(query: String): List<RoutingCatalogEntryUi> {
            catalogQueries.add(query)
            return catalogItems
        }

        override fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RuleSetOpResult {
            lastApplyArgs = ruleSetId to remoteUrl
            return applyResult
        }
    }

    @Test
    fun domainsTabAndRulesSectionLoadRuleSetsAndCatalog() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = IntegrationGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        assertEquals(0, gw.catalogQueries.size)
        assertTrue(ctrl.state.value.routingCatalog.isEmpty())
        val setsBefore = gw.ruleSetQueries.count { it == "p1" }

        ctrl.selectRulesTab(RulesTab.DOMAINS)
        runCurrent()
        assertTrue(gw.ruleSetQueries.count { it == "p1" } > setsBefore)
        assertEquals(listOf(""), gw.catalogQueries)

        // selectSection(RULES) with the combined tab active must also load the catalog.
        ctrl.selectSection(AppSection.RULES)
        runCurrent()
        assertEquals(listOf("", ""), gw.catalogQueries)
        assertTrue(gw.ruleSetQueries.count { it == "p1" } > setsBefore + 1)
        assertTrue(gw.detailQueries.contains("p1"))
    }

    @Test
    fun failedRemoteRuleSetUpdateRefreshesCardError() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val gw = IntegrationGateway()
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()
        assertEquals("", ctrl.state.value.ruleSets.single().lastError)

        gw.ruleSetError = "download failed: HTTP 500"
        gw.applyResult = RuleSetOpResult(ok = false, error = "download failed: HTTP 500")
        val queriesBefore = gw.ruleSetQueries.count { it == "p1" }

        ctrl.applyRemoteRuleSetUpdate("rs-p1", "")
        runCurrent()

        assertEquals("rs-p1" to "", gw.lastApplyArgs)
        assertTrue(gw.ruleSetQueries.count { it == "p1" } > queriesBefore)
        assertEquals("download failed: HTTP 500", ctrl.state.value.ruleSets.single().lastError)
        assertTrue(ctrl.state.value.toastMessage.orEmpty().contains("download failed"))
    }

    @Test
    fun staleProfileDetailAndRuleSetsDoNotOverrideNewerSelection() = runBlocking {
        val detailEntered = CountDownLatch(1)
        val detailRelease = CountDownLatch(1)
        val rulesEntered = CountDownLatch(1)
        val rulesRelease = CountDownLatch(1)
        val gw = object : IntegrationGateway() {
            override fun getProfileDetail(profileId: String): ProfileDetailUi {
                if (profileId == "p1") {
                    detailEntered.countDown()
                    detailRelease.await(5, TimeUnit.SECONDS)
                }
                return super.getProfileDetail(profileId)
            }

            override fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> {
                if (profileId == "p1") {
                    rulesEntered.countDown()
                    rulesRelease.await(5, TimeUnit.SECONDS)
                }
                return super.listRuleSetsForProfile(profileId)
            }
        }
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val ctrl = ClientStateController(gateway = gw, scope = scope, ioDispatcher = Dispatchers.IO)
        try {
            ctrl.loadProfileDetail("p1")
            assertTrue(detailEntered.await(4, TimeUnit.SECONDS))
            ctrl.loadProfileDetail("p2")
            waitUntil { ctrl.state.value.editingProfileDetail?.id == "p2" }
            detailRelease.countDown()
            Thread.sleep(150)
            assertEquals("p2", ctrl.state.value.editingProfileDetail?.id)

            ctrl.refreshRuleSets("p1")
            assertTrue(rulesEntered.await(4, TimeUnit.SECONDS))
            ctrl.refreshRuleSets("p2")
            waitUntil { ctrl.state.value.ruleSets.singleOrNull()?.id == "rs-p2" }
            rulesRelease.countDown()
            Thread.sleep(150)
            assertEquals("rs-p2", ctrl.state.value.ruleSets.single().id)
        } finally {
            detailRelease.countDown()
            rulesRelease.countDown()
            scope.cancel()
        }
    }

    @Test
    fun staleDiagnosticProgressFromPreviousRunIsIgnored() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        var run = 0
        var firstProgress: ((Int, Int, String) -> Unit)? = null
        val gw = IntegrationGateway()
        gw.diagnoseHandler = { serverIndex, onProgress ->
            run++
            if (run == 1) firstProgress = onProgress
            onProgress(1, 10, "run-$run start")
            DiagnoseResultUi(serverIndex, "Warsaw", true, 12L, 1.0, "run-$run ok")
        }
        val ctrl = ClientStateController(gateway = gw, scope = this, ioDispatcher = dispatcher)
        ctrl.refreshAll()
        runCurrent()

        ctrl.runOrCancelDiagnose()
        runCurrent()
        assertEquals(1, ctrl.state.value.diagnosticsState.diagnoseStages.size)

        ctrl.runOrCancelDiagnose()
        runCurrent()
        assertEquals(listOf("run-2 start"), ctrl.state.value.diagnosticsState.diagnoseStages)

        // A late callback from the superseded Go diagnostics must not leak in.
        firstProgress?.invoke(2, 10, "stale progress")
        runCurrent()
        assertFalse(ctrl.state.value.diagnosticsState.diagnoseStages.any { it.contains("stale") })
        assertEquals("run-2 ok", ctrl.state.value.diagnosticsState.diagnoseResult?.report)
    }
}

private fun waitUntil(timeoutMs: Long = 4_000L, condition: () -> Boolean) {
    val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
    while (!condition()) {
        if (System.nanoTime() > deadline) throw AssertionError("timed out waiting for condition")
        Thread.sleep(10L)
    }
}
