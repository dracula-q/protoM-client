package dev.protom.client.vpn

import dev.protom.client.state.SessionState
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class VpnHelpersTest {

    private class RecordingAppFilter(
        private val missingPackages: Set<String> = emptySet(),
    ) : VpnAppFilterTarget {
        val allowed = mutableListOf<String>()
        val disallowed = mutableListOf<String>()

        override fun addAllowedApplication(packageName: String): Boolean =
            packageName !in missingPackages && allowed.add(packageName)

        override fun addDisallowedApplication(packageName: String): Boolean =
            packageName !in missingPackages && disallowed.add(packageName)
    }

    private class CountingTunDescriptor : TunDescriptor {
        var closeCalls = 0
        override fun detachFd(): Int = 10
        override fun close() {
            closeCalls++
        }
    }

    @Test
    fun nativeFilterEvidenceBelongsToTheAppliedInterfaceNotTheSavedPackageList() {
        val own = "dev.protom.client"
        val allowed = "test.example.browser"
        val missing = "test.example.gone"
        fun apply(mode: SplitTunnelMode, apps: List<String>, domains: List<String> = emptyList()) =
            SplitTunnelBuilderHelper.applyPerAppRules(
                RecordingAppFilter(setOf(missing)), own,
                SplitTunnelUi(mode = mode, apps = apps, domains = domains, domainMode = SplitTunnelMode.INCLUDE),
            )
        fun assertFilter(result: SplitTunnelApplyResult, mode: String, packages: List<String>, requested: List<String> = emptyList()) {
            val json = JSONObject(result.nativePackageFilterJSON(own))
            val arr = json.getJSONArray("apps")
            assertEquals(mode, json.getString("mode"))
            assertEquals(packages, (0 until arr.length()).map { arr.getString(it) })
            val wanted = json.getJSONArray("requested_apps")
            assertEquals(requested, (0 until wanted.length()).map { wanted.getString(it) })
        }
        assertFilter(apply(SplitTunnelMode.INCLUDE, listOf(own, missing, allowed)), "include", listOf(allowed), listOf(missing, allowed))
        assertFilter(apply(SplitTunnelMode.EXCLUDE, listOf(own, missing, allowed)), "exclude", listOf(allowed), listOf(missing, allowed))
        assertFilter(apply(SplitTunnelMode.DISABLED, listOf(allowed)), "disabled", emptyList())
        assertFilter(apply(SplitTunnelMode.DISABLED, emptyList(), listOf("test.invalid")), "disabled", emptyList())
        assertFalse(apply(SplitTunnelMode.INCLUDE, emptyList(), listOf("test.invalid")).canEstablish)
        assertTrue(runCatching { apply(SplitTunnelMode.INCLUDE, listOf(missing)).nativePackageFilterJSON(own) }.isFailure)
    }

    @Test
    fun allDestinationModesKeepExactlyTheSameNativePackagesForEachAppMode() {
        val own = "dev.protom.client"
        val apps = listOf("test.browser", "test.chat")
        for (appMode in SplitTunnelMode.entries) for (domainMode in SplitTunnelMode.entries) {
            for (destinations in listOf(emptyList(), listOf("test.invalid"))) {
                val target = RecordingAppFilter()
                val split = SplitTunnelUi(mode = appMode, apps = apps, domains = destinations, domainMode = domainMode)
                val applied = SplitTunnelBuilderHelper.applyPerAppRules(target, own, split)
                assertTrue(applied.canEstablish)
                assertEquals(if (appMode == SplitTunnelMode.INCLUDE) apps else emptyList<String>(), target.allowed)
                assertEquals(when (appMode) {
                    SplitTunnelMode.EXCLUDE -> listOf(own) + apps
                    SplitTunnelMode.DISABLED -> listOf(own)
                    SplitTunnelMode.INCLUDE -> emptyList<String>()
                }, target.disallowed)
            }
        }
    }

    @Test
    fun unexpectedOsErrorIsNotReportedAsAnUninstalledApp() {
        val own = "dev.protom.client"
        val target = object : VpnAppFilterTarget {
            override fun addAllowedApplication(packageName: String): Boolean = throw SecurityException()
            override fun addDisallowedApplication(packageName: String): Boolean =
                if (packageName == own) true else throw SecurityException()
        }
        for (mode in listOf(SplitTunnelMode.EXCLUDE, SplitTunnelMode.INCLUDE)) {
            val settings = SplitTunnelUi(mode = mode, apps = listOf("test.example.browser"))
            assertTrue(runCatching { SplitTunnelBuilderHelper.applyPerAppRules(target, own, settings) }
                .exceptionOrNull() is SecurityException)
        }
    }

    @Test
    fun splitTunnelDisabledAlwaysDisallowsOwnPackage() {
        val target = RecordingAppFilter()
        val res = SplitTunnelBuilderHelper.applyPerAppRules(
            target = target,
            ownPackageName = "dev.protom.client",
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.DISABLED, apps = listOf("com.example.app")),
        )
        assertEquals(SplitTunnelMode.DISABLED, res.mode)
        assertTrue(target.allowed.isEmpty())
        assertEquals(listOf("dev.protom.client"), target.disallowed)
    }

    @Test
    fun splitTunnelExcludeDisallowsSelfAndSelectedAppsIgnoringMissing() {
        val target = RecordingAppFilter(missingPackages = setOf("com.gone.app"))
        val res = SplitTunnelBuilderHelper.applyPerAppRules(
            target = target,
            ownPackageName = "dev.protom.client",
            splitTunnel = SplitTunnelUi(
                mode = SplitTunnelMode.EXCLUDE,
                apps = listOf("com.bank.app", "com.gone.app", "com.bank.app", "dev.protom.client", " "),
            ),
        )
        assertEquals(SplitTunnelMode.EXCLUDE, res.mode)
        assertTrue(target.allowed.isEmpty())
        assertEquals(listOf("dev.protom.client", "com.bank.app"), target.disallowed)
        assertEquals(listOf("com.gone.app"), res.skippedPackages)
        assertTrue(res.canEstablish)
        assertFalse(res.hasNativeAppAllowlist)
    }

    @Test
    fun splitTunnelIncludeAllowsOnlySelectedAppsAndNeverIncludesSelf() {
        val target = RecordingAppFilter(missingPackages = setOf("com.missing.app"))
        val res = SplitTunnelBuilderHelper.applyPerAppRules(
            target = target,
            ownPackageName = "dev.protom.client",
            splitTunnel = SplitTunnelUi(
                mode = SplitTunnelMode.INCLUDE,
                apps = listOf("com.browser.app", "dev.protom.client", "com.missing.app", "com.chat.app"),
            ),
        )
        assertEquals(SplitTunnelMode.INCLUDE, res.mode)
        assertEquals(listOf("com.browser.app", "com.chat.app"), target.allowed)
        assertTrue(target.disallowed.isEmpty())
        assertEquals(listOf("dev.protom.client", "com.missing.app"), res.skippedPackages)
        assertTrue(res.canEstablish)
        assertTrue(res.hasNativeAppAllowlist)
    }

    @Test
    fun splitTunnelIncludeRefusesToEstablishWhenNoSelectedAppsApply() {
        val target = RecordingAppFilter(missingPackages = setOf("com.uninstalled.app"))
        val res = SplitTunnelBuilderHelper.applyPerAppRules(
            target = target,
            ownPackageName = "dev.protom.client",
            splitTunnel = SplitTunnelUi(
                mode = SplitTunnelMode.INCLUDE,
                domains = listOf("private.invalid"),
                apps = listOf("dev.protom.client", "com.uninstalled.app"),
            ),
        )
        assertTrue(target.allowed.isEmpty())
        assertTrue(target.disallowed.isEmpty())
        assertFalse(res.canEstablish)
        assertFalse(res.hasNativeAppAllowlist)
    }

    @Test
    fun splitTunnelEmptyAppOnlyIncludeCannotEstablishAnUnrestrictedInterface() {
        val target = RecordingAppFilter()
        val res = SplitTunnelBuilderHelper.applyPerAppRules(
            target = target,
            ownPackageName = "dev.protom.client",
            splitTunnel = SplitTunnelUi(mode = SplitTunnelMode.INCLUDE),
        )
        assertFalse(res.canEstablish)
        assertFalse(res.hasNativeAppAllowlist)
        assertTrue(target.allowed.isEmpty())
        assertTrue(target.disallowed.isEmpty())
    }

    @Test
    fun splitTunnelExplicitDestinationOnlyIncludeRemainsSupportedWithoutASelectedApp() {
        val target = RecordingAppFilter()
        val res = SplitTunnelBuilderHelper.applyPerAppRules(
            target = target,
            ownPackageName = "dev.protom.client",
            splitTunnel = SplitTunnelUi(domainMode = SplitTunnelMode.INCLUDE, cidrs = listOf("192.0.2.0/24")),
        )
        assertTrue(res.canEstablish)
        assertFalse(res.hasNativeAppAllowlist)
        assertTrue(target.allowed.isEmpty())
        assertEquals(listOf("dev.protom.client"), target.disallowed)
    }

    @Test
    fun killSwitchStateMachineHoldsSingleBlockingTunAndClosesOnceOnDisengage() {
        val ks = KillSwitchStateMachine()
        assertFalse(ks.isActive)
        assertFalse(ks.hasBlockingTun)

        val firstDesc = CountingTunDescriptor()
        var establishCalls = 0
        assertTrue(
            ks.engage {
                establishCalls++
                firstDesc
            }
        )
        assertTrue(ks.isActive)
        assertTrue(ks.hasBlockingTun)
        assertEquals(1, establishCalls)

        // Second engage while active must preserve existing descriptor without duplicating.
        assertTrue(
            ks.engage {
                establishCalls++
                CountingTunDescriptor()
            }
        )
        assertEquals(1, establishCalls)
        assertEquals(0, firstDesc.closeCalls)

        // Disengage closes once and is idempotent.
        ks.disengage()
        assertFalse(ks.isActive)
        assertFalse(ks.hasBlockingTun)
        assertEquals(1, firstDesc.closeCalls)

        ks.disengage()
        assertEquals(1, firstDesc.closeCalls)
    }

    @Test
    fun killSwitchStateMachineDoesNotReportActiveWhenEstablishFailsOrThrows() {
        val ksNull = KillSwitchStateMachine()
        assertFalse(ksNull.engage { null })
        assertFalse(ksNull.isActive)
        assertFalse(ksNull.hasBlockingTun)
        assertEquals(KillSwitchStatus.FAILED, ksNull.status)
        assertTrue(!ksNull.lastError.isNullOrBlank())

        val ksErr = KillSwitchStateMachine()
        assertFalse(ksErr.engage { throw IllegalStateException("revoked") })
        assertFalse(ksErr.isActive)
        assertFalse(ksErr.hasBlockingTun)
        assertEquals(KillSwitchStatus.FAILED, ksErr.status)
        assertEquals("revoked", ksErr.lastError)

        // Reengage replaces old blocking TUN only after establishing the new one.
        val first = CountingTunDescriptor()
        val second = CountingTunDescriptor()
        assertTrue(ksNull.engage { first })
        assertTrue(ksNull.reengage { second })
        assertEquals(1, first.closeCalls)
        assertEquals(0, second.closeCalls)
        assertTrue(ksNull.isActive)
        assertTrue(ksNull.hasBlockingTun)
        ksNull.disengage()
        assertEquals(1, second.closeCalls)
    }

    @Test
    fun bootAutoConnectDeciderEnforcesAllPreconditions() {
        assertEquals(
            "prof-1",
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = true,
                autoConnect = true,
                selectedProfileId = " prof-1 ",
                vpnPermissionGranted = true,
            ),
        )
        assertNull(
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = false,
                autoConnect = true,
                selectedProfileId = "prof-1",
                vpnPermissionGranted = true,
            ),
        )
        assertNull(
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = true,
                autoConnect = false,
                selectedProfileId = "prof-1",
                vpnPermissionGranted = true,
            ),
        )
        assertNull(
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = true,
                autoConnect = true,
                selectedProfileId = "   ",
                vpnPermissionGranted = true,
            ),
        )
        assertNull(
            BootAutoConnectDecider.shouldAutoStartOnBoot(
                startOnBoot = true,
                autoConnect = true,
                selectedProfileId = "prof-1",
                vpnPermissionGranted = false,
            ),
        )
    }

    @Test
    fun alwaysOnResolverFollowsPriorityAndSkipsDeletedProfiles() {
        assertEquals(
            "p2",
            BootAutoConnectDecider.resolveAlwaysOnProfileId(
                intentProfileId = "deleted-id",
                persistedSelectedProfileId = "p2",
                bootPrefsProfileId = "p1",
                availableProfileIds = listOf("p1", "p2"),
            ),
        )
        assertEquals(
            "p1",
            BootAutoConnectDecider.resolveAlwaysOnProfileId(
                intentProfileId = null,
                persistedSelectedProfileId = "deleted-id",
                bootPrefsProfileId = "p1",
                availableProfileIds = listOf("p1", "p2"),
            ),
        )
        assertEquals(
            "p1",
            BootAutoConnectDecider.resolveAlwaysOnProfileId(
                intentProfileId = null,
                persistedSelectedProfileId = null,
                bootPrefsProfileId = null,
                availableProfileIds = listOf("p1", "p2"),
            ),
        )
        assertNull(
            BootAutoConnectDecider.resolveAlwaysOnProfileId(
                intentProfileId = null,
                persistedSelectedProfileId = null,
                bootPrefsProfileId = null,
                availableProfileIds = emptyList(),
            ),
        )
    }

    @Test
    fun restartPolicyOnlyAllowsRunningMatchingProfileWithoutKillSwitchAndRejectsStaleGeneration() {
        assertTrue(
            VpnRestartPolicy.canRestart(
                state = SessionState.RUNNING,
                profileId = "p1",
                requestedProfileId = " p1 ",
                killSwitchActive = false,
                stopping = false,
                startInProgress = false,
            )
        )
        for (state in listOf(SessionState.IDLE, SessionState.STARTING, SessionState.STOPPING, SessionState.FAILED, null)) {
            assertFalse(
                "must not restart from $state",
                VpnRestartPolicy.canRestart(
                    state = state,
                    profileId = "p1",
                    requestedProfileId = "p1",
                    killSwitchActive = false,
                    stopping = false,
                    startInProgress = false,
                ),
            )
        }
        assertFalse(
            VpnRestartPolicy.canRestart(
                state = SessionState.RUNNING, profileId = "p2", requestedProfileId = "p1",
                killSwitchActive = false, stopping = false, startInProgress = false,
            )
        )
        assertFalse(
            VpnRestartPolicy.canRestart(
                state = SessionState.RUNNING, profileId = "p1", requestedProfileId = "p1",
                killSwitchActive = true, stopping = false, startInProgress = false,
            )
        )
        assertFalse(
            VpnRestartPolicy.canRestart(
                state = SessionState.RUNNING, profileId = "p1", requestedProfileId = "p1",
                killSwitchActive = false, stopping = true, startInProgress = false,
            )
        )
        assertFalse(
            VpnRestartPolicy.canRestart(
                state = SessionState.RUNNING, profileId = "p1", requestedProfileId = "p1",
                killSwitchActive = false, stopping = false, startInProgress = true,
            )
        )

        // Manual stop/revoke increments the generation; the pending restart must abort.
        assertTrue(VpnRestartPolicy.stillOwnsRestart(7L, 7L, stopping = false, killSwitchActive = false))
        assertFalse(VpnRestartPolicy.stillOwnsRestart(7L, 8L, stopping = false, killSwitchActive = false))
        assertFalse(VpnRestartPolicy.stillOwnsRestart(7L, 7L, stopping = true, killSwitchActive = false))
        assertFalse(VpnRestartPolicy.stillOwnsRestart(7L, 7L, stopping = false, killSwitchActive = true))

        // Ambiguous/failed stop snapshots are never treated as safely stopped.
        assertTrue(VpnRestartPolicy.stopIsClean(SessionState.IDLE))
        for (state in listOf(SessionState.RUNNING, SessionState.STARTING, SessionState.STOPPING, SessionState.FAILED, null)) {
            assertFalse("unclean stop state $state", VpnRestartPolicy.stopIsClean(state))
        }
    }

    @Test
    fun socketProtectionPolicyAllowsWithoutInterfaceAndFailsClosedWithInterface() {
        var called = 0
        // Before VPN connect / after stop: no interface -> allow, never call protect().
        assertTrue(
            VpnSocketProtectionPolicy.evaluate(interfaceEstablished = false) {
                called++
                false
            }
        )
        assertEquals(0, called)

        // Active VPN: protect must run and its result is authoritative.
        assertTrue(
            VpnSocketProtectionPolicy.evaluate(interfaceEstablished = true) {
                called++
                true
            }
        )
        assertEquals(1, called)
        assertFalse(
            VpnSocketProtectionPolicy.evaluate(interfaceEstablished = true) {
                called++
                false
            }
        )
        assertEquals(2, called)

        // Active VPN: exceptions are fail-closed, never treated as allowed.
        assertFalse(
            VpnSocketProtectionPolicy.evaluate(interfaceEstablished = true) {
                throw IllegalStateException("protect failed")
            }
        )
    }
}
