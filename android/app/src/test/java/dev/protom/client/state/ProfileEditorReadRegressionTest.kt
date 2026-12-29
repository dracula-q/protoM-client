package dev.protom.client.state

import java.util.ArrayDeque
import kotlin.coroutines.CoroutineContext
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class ProfileEditorReadRegressionTest {
    private class Gateway : ControllerGateway {
        var detail: (String) -> ProfileDetailUi? = { ProfileDetailUi(id = it, revision = 1L) }
        var profiles = emptyList<ProfileMetaUi>()
        var snap = SnapshotUi()
        var reloads = 0
        var failCreates = false
        val profileWrites = mutableListOf<ProfileDetailUi>()
        var failSubscription = false
        var subscriptionAdds = 0
        var subscriptionReceipt: SubscriptionUi? = null
        var listedSubscriptions = emptyList<SubscriptionUi>()
        var failSubscriptionList = false

        override fun version() = "1.0.0"
        override fun inMemoryOnly() = false
        override fun storageMode() = "keystore"
        override fun retrySecureStorage() = true
        override fun listProfiles() = profiles
        override fun snapshot() = snap
        override fun cancelDiagnose() = Unit
        override fun deleteProfile(id: String) = Unit
        override fun renameProfile(id: String, newName: String) = Unit
        override fun validateProfile(raw: ByteArray, allowExternal: Boolean) = ValidationResultUi(valid = false)
        override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean) = ImportCallResult(ok = false)
        override fun probe(profileId: String, serverIndex: Int) = ProbeResultUi(serverIndex, "", false, 0L)
        override fun diagnose(
            profileId: String, serverIndex: Int, onProgress: (Int, Int, String) -> Unit,
        ) = DiagnoseResultUi(serverIndex, "", false, 0L, 0.0, "")

        override fun getProfileDetail(profileId: String) = detail(profileId)
        override fun saveProfileDetail(detail: ProfileDetailUi): ProfileSaveResult {
            profileWrites.add(detail)
            return ProfileSaveResult(ok = !failCreates)
        }
        override fun addSubscription(name: String, rawUrl: String, autoUpdate: Boolean, intervalHours: Int): SubscriptionOpResult {
            subscriptionAdds++
            return SubscriptionOpResult(
                ok = !failSubscription,
                subscription = subscriptionReceipt,
                error = if (failSubscription) "Fake failure" else "",
            )
        }
        override fun listSubscriptions(): List<SubscriptionUi> {
            if (failSubscriptionList) error("Fake list refresh failure")
            return listedSubscriptions
        }
        override fun reloadActiveRouting(): RoutingReloadCallResult {
            reloads++
            return RoutingReloadCallResult(ok = true, status = RoutingApplyStatus.ACTIVE)
        }
    }

    @Test
    fun failedProfileCreationReleasesSingleFlightForExplicitRetry() = runTest {
        val gateway = Gateway().apply { failCreates = true }
        val controller = ClientStateController(gateway = gateway, scope = this, ioDispatcher = StandardTestDispatcher(testScheduler))
        val draft = ProfileDetailUi(name = "Fresh", serverIds = listOf("s1"))
        controller.saveProfileDetail(draft)
        controller.saveProfileDetail(draft)
        assertEquals(true, controller.state.value.creatingProfile)
        runCurrent()
        assertEquals(listOf(draft), gateway.profileWrites)
        assertEquals(false, controller.state.value.creatingProfile)
        assertEquals(false, controller.state.value.persistAckFor("profile:new")?.ok)

        gateway.failCreates = false
        controller.saveProfileDetail(draft)
        runCurrent()
        assertEquals(listOf(draft, draft), gateway.profileWrites)
        assertEquals(true, controller.state.value.persistAckFor("profile:new")?.ok)
    }

    @Test
    fun concurrentSubscriptionAddRequestsAreSingleFlightAndFailureAllowsRetry() = runTest {
        val gateway = Gateway().apply { failSubscription = true }
        val controller = ClientStateController(gateway = gateway, scope = this, ioDispatcher = StandardTestDispatcher(testScheduler))
        controller.addSubscription("Synthetic", "https://example.test/source", true, 24)
        controller.addSubscription("Synthetic", "https://example.test/source", true, 24)
        assertEquals(true, controller.state.value.subscriptionsState.adding)
        runCurrent()
        assertEquals(1, gateway.subscriptionAdds)
        assertEquals(false, controller.state.value.subscriptionsState.adding)
        assertEquals(false, controller.state.value.persistAckFor("subscription:add")?.ok)

        gateway.failSubscription = false
        controller.addSubscription("Synthetic", "https://example.test/source", true, 24)
        runCurrent()
        assertEquals(2, gateway.subscriptionAdds)
        assertEquals(true, controller.state.value.persistAckFor("subscription:add")?.ok)
    }

    @Test
    fun persistedSubscriptionWithFailedSyncAcknowledgesRegistrationEvenWhenListRefreshFails() = runTest {
        val receipt = SubscriptionUi("new-source", "Synthetic", "https://example.test/[REDACTED]", lastError = "Fake failure")
        val existing = SubscriptionUi("old-source", "Old", "https://old.example.test/[REDACTED]")
        val gateway = Gateway().apply {
            listedSubscriptions = listOf(existing)
            failSubscription = true
            subscriptionReceipt = receipt
        }
        val controller = ClientStateController(gateway = gateway, scope = this, ioDispatcher = StandardTestDispatcher(testScheduler))
        controller.refreshAll()
        runCurrent()
        assertEquals(listOf(existing), controller.state.value.subscriptionsState.items)
        gateway.failSubscriptionList = true
        controller.addSubscription("Synthetic", "https://example.test/source", true, 24)
        controller.addSubscription("Synthetic", "https://example.test/source", true, 24)
        runCurrent()
        assertEquals(1, gateway.subscriptionAdds)
        assertEquals(false, controller.state.value.subscriptionsState.adding)
        assertEquals(true, controller.state.value.persistAckFor("subscription:add")?.ok)
        assertEquals(listOf(existing, receipt), controller.state.value.subscriptionsState.items)
        assertEquals("Fake failure", controller.state.value.subscriptionsState.error)
    }

    @Test
    fun failedInitialSyncIsNotMistakenForFailedRegistrationWithSameSizeList() = runTest {
        val receipt = SubscriptionUi("new-source", "Synthetic", "https://example.test/[REDACTED]")
        val existing = SubscriptionUi("old-source", "Old", "https://old.example.test/[REDACTED]")
        val gateway = Gateway().apply {
            listedSubscriptions = listOf(existing)
            failSubscription = true
            subscriptionReceipt = receipt
        }
        val controller = ClientStateController(gateway = gateway, scope = this, ioDispatcher = StandardTestDispatcher(testScheduler))
        controller.refreshAll()
        runCurrent()
        gateway.listedSubscriptions = listOf(receipt) // a concurrent removal kept the total count unchanged
        controller.addSubscription("Synthetic", "https://example.test/source", true, 24)
        runCurrent()
        assertEquals(true, controller.state.value.persistAckFor("subscription:add")?.ok)
        assertEquals(listOf(receipt), controller.state.value.subscriptionsState.items)
        assertEquals("Fake failure", controller.state.value.subscriptionsState.error)
    }

    @Test
    fun lateEditorReadAndSharedBackgroundRefreshCannotReplaceCurrentProfile() = runTest {
        val queued = ArrayDeque<Runnable>()
        val io = object : CoroutineDispatcher() {
            override fun dispatch(context: CoroutineContext, block: Runnable) { queued.addLast(block) }
        }
        val controller = ClientStateController(gateway = Gateway(), scope = this, ioDispatcher = io)
        controller.loadProfileEditorDetail("a")
        controller.loadProfileEditorDetail("b")
        runCurrent()
        assertEquals(2, queued.size)
        queued.removeLast().run()
        runCurrent()
        assertEquals("b", controller.state.value.profileEditorRead?.detail?.id)

        queued.removeFirst().run()
        runCurrent()
        assertEquals("b", controller.state.value.profileEditorRead?.detail?.id)

        controller.loadProfileDetail("a")
        runCurrent()
        queued.removeFirst().run()
        runCurrent()
        assertEquals("a", controller.state.value.editingProfileDetail?.id)
        assertEquals("b", controller.state.value.profileEditorRead?.detail?.id)
    }

    @Test
    fun editorRenameDoesNotReloadAnUnchangedPolicyWhenSharedDetailHasAnotherId() = runTest {
        val existing = ProfileDetailUi(
            id = "a", name = "Home", revision = 4L,
            serverIds = listOf("s1"), serverNames = listOf("Local"),
            routing = RoutingConfigUi(defaultAction = "direct"),
        )
        val gateway = Gateway().apply {
            profiles = listOf(
                ProfileMetaUi(
                    id = "a", name = "Home", serverCount = 1, serverNames = listOf("Local"),
                    balanceMode = "single", hasAuth = false, allowExternalListen = false,
                    serverIds = listOf("s1"),
                ),
            )
            snap = SnapshotUi(state = SessionState.RUNNING, profileId = "a", sessionId = 1L)
            detail = { if (it == "a") existing else ProfileDetailUi(id = it, revision = 1L) }
        }
        var reconnects = 0
        val io = StandardTestDispatcher(testScheduler)
        val controller = ClientStateController(
            gateway = gateway, scope = this, ioDispatcher = io,
            onAutoReconnectVpnRequested = { reconnects++; true },
        )
        controller.refreshAll()
        runCurrent()
        controller.loadProfileEditorDetail("a")
        controller.loadProfileDetail("b")
        runCurrent()
        assertEquals("a", controller.state.value.profileEditorRead?.detail?.id)
        assertEquals("b", controller.state.value.editingProfileDetail?.id)

        controller.saveProfileDetail(existing.copy(name = "Renamed"))
        runCurrent()

        assertEquals(true, controller.state.value.persistAcks["profile:a"]?.ok)
        assertEquals(0, gateway.reloads)
        assertEquals(0, reconnects)
    }


    @Test
    fun wrongIdentityAndMissingRevisionAreReportedAsLoadFailureUntilRetrySucceeds() = runTest {
        val gateway = Gateway()
        val io = StandardTestDispatcher(testScheduler)
        val controller = ClientStateController(gateway = gateway, scope = this, ioDispatcher = io)
        gateway.detail = { ProfileDetailUi(id = "wrong", revision = 2L) }
        controller.loadProfileEditorDetail("a")
        runCurrent()
        assertEquals(ProfileEditorReadUi("a", loading = false), controller.state.value.profileEditorRead)
        gateway.detail = { ProfileDetailUi(id = it, revision = 0L) }
        controller.loadProfileEditorDetail("a")
        runCurrent()
        assertNull(controller.state.value.profileEditorRead?.detail)
        gateway.detail = { ProfileDetailUi(id = it, revision = 3L) }
        controller.loadProfileEditorDetail("a")
        runCurrent()
        assertEquals(3L, controller.state.value.profileEditorRead?.detail?.revision)
    }
}
