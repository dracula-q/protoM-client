package dev.protom.client.ui

import dev.protom.client.state.ProfileRuleSetLinkUi
import dev.protom.client.state.RoutingApplyStatus
import dev.protom.client.state.RuleSetUi
import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** JVM regression tests for the Routes/Profiles UI routing rules. */
class RoutesScreenLogicTest {

    @Test
    fun unsavedDraftOverridesSavedActiveAndPendingBadges() {
        assertEquals(
            RoutesScreenLogic.StatusBadge.UNSAVED,
            RoutesScreenLogic.statusBadge(hasUnsaved = true, effectiveStatus = RoutingApplyStatus.SAVED),
        )
        assertEquals(
            RoutesScreenLogic.StatusBadge.UNSAVED,
            RoutesScreenLogic.statusBadge(hasUnsaved = true, effectiveStatus = RoutingApplyStatus.ACTIVE),
        )
        assertEquals(
            RoutesScreenLogic.StatusBadge.UNSAVED,
            RoutesScreenLogic.statusBadge(hasUnsaved = true, effectiveStatus = RoutingApplyStatus.PENDING_APPLY),
        )
        assertEquals(
            RoutesScreenLogic.StatusBadge.SAVED,
            RoutesScreenLogic.statusBadge(hasUnsaved = false, effectiveStatus = RoutingApplyStatus.SAVED),
        )
        assertEquals(
            RoutesScreenLogic.StatusBadge.ACTIVE,
            RoutesScreenLogic.statusBadge(hasUnsaved = false, effectiveStatus = RoutingApplyStatus.ACTIVE),
        )
        assertEquals(
            RoutesScreenLogic.StatusBadge.PENDING_APPLY,
            RoutesScreenLogic.statusBadge(hasUnsaved = false, effectiveStatus = RoutingApplyStatus.PENDING_APPLY),
        )
    }

    @Test
    fun singleServerHidesMeaninglessPerServerChoiceMultiServerKeepsIt() {
        val single = RoutesScreenLogic.outboundActions(listOf("Warsaw"))
        assertEquals(listOf("proxy", "direct", "block"), single)
        assertFalse(single.any { it.startsWith("server:") })
        assertEquals("Warsaw", RoutesScreenLogic.singleServerName(listOf(" Warsaw ", "")))

        val multi = RoutesScreenLogic.outboundActions(listOf("Warsaw", "Amsterdam", "Warsaw"))
        assertEquals(
            listOf("proxy", "direct", "block", "server:Warsaw", "server:Amsterdam"),
            multi,
        )
        assertEquals(null, RoutesScreenLogic.singleServerName(listOf("Warsaw", "Amsterdam")))
    }

    @Test
    fun catchAllOffersOnlyProfileServersAndOnlyWhenThereIsAChoice() {
        assertEquals(emptyList<String>(), RoutesScreenLogic.catchAllServerChoices(emptyList()))
        assertEquals(emptyList<String>(), RoutesScreenLogic.catchAllServerChoices(listOf(" Warsaw", "", "Warsaw ")))
        assertEquals(
            listOf("proxy", "server:Warsaw", "server:Amsterdam"),
            RoutesScreenLogic.catchAllServerChoices(listOf("Warsaw", "Amsterdam", "Warsaw")),
        )
        for (old in listOf(null, "", " direct ", "BLOCK")) {
            assertEquals("proxy", RoutesScreenLogic.profileFallback(old))
        }
        assertEquals("server:Warsaw", RoutesScreenLogic.profileFallback("server:Warsaw"))
        // Personal actions explicitly retain both exceptions.
        assertTrue(RoutesScreenLogic.outboundActions(emptyList()).containsAll(listOf("direct", "block")))
    }

    @Test
    fun ruleSetCheckboxReflectsProfileAttachmentInsteadOfGlobalEnabledFlag() {
        val rs = RuleSetUi(id = "set-1", name = "RU", enabled = true, attachmentStatus = "not_attached")
        // Globally enabled but not attached to the selected profile -> must stay unchecked.
        assertFalse(RoutesScreenLogic.ruleSetChecked(null, rs.attachmentStatus, rs.enabled))
        assertFalse(RoutesScreenLogic.isRuleSetAttached(null, rs.attachmentStatus))

        assertTrue(RoutesScreenLogic.ruleSetChecked(null, "active"))
        assertTrue(RoutesScreenLogic.isRuleSetAttached(null, "active"))
        assertFalse(RoutesScreenLogic.ruleSetChecked(null, "attached_disabled"))

        val enabledLink = ProfileRuleSetLinkUi(ruleSetId = "set-1", enabled = true, action = "proxy")
        val disabledLink = ProfileRuleSetLinkUi(ruleSetId = "set-1", enabled = false, action = "proxy")
        assertTrue(RoutesScreenLogic.ruleSetChecked(enabledLink, "not_attached"))
        assertFalse(RoutesScreenLogic.ruleSetChecked(disabledLink, "not_attached"))
        assertTrue(RoutesScreenLogic.isRuleSetAttached(disabledLink, "not_attached"))
        assertEquals("proxy", RoutesScreenLogic.ruleSetAction(disabledLink, rs))
        assertEquals("direct", RoutesScreenLogic.ruleSetAction(null, rs.copy(defaultAction = "")))
    }

    @Test
    fun updateActionIsShownOnlyForRuleSetsWithRemoteSources() {
        assertFalse(RoutesScreenLogic.ruleSetUpdateVisible(RuleSetUi(id = "local")))
        assertTrue(RoutesScreenLogic.ruleSetUpdateVisible(RuleSetUi(id = "url", remoteUrl = "https://example.org/a")))
        assertTrue(RoutesScreenLogic.ruleSetUpdateVisible(RuleSetUi(id = "multi", remoteUrls = listOf("https://example.org/a"))))
    }

    @Test
    fun untouchedModeFollowsItsOwnReadbackAndExplicitModeChoiceIsPreserved() {
        val a = SplitAppsDraft(SplitTunnelMode.EXCLUDE, listOf("test.browser"))
        assertEquals(SplitTunnelMode.INCLUDE, a.followMode(SplitTunnelMode.INCLUDE).mode)
        assertEquals(SplitTunnelMode.DISABLED, a.copy(mode = SplitTunnelMode.DISABLED).followMode(SplitTunnelMode.INCLUDE).mode)
        val d = SplitDomainsDraft(SplitTunnelMode.EXCLUDE, listOf("test.invalid"), emptyList())
        assertEquals(SplitTunnelMode.INCLUDE, d.followMode(SplitTunnelMode.INCLUDE).mode)
        assertEquals(SplitTunnelMode.DISABLED, d.copy(mode = SplitTunnelMode.DISABLED).followMode(SplitTunnelMode.INCLUDE).mode)
    }

    @Test
    fun draftHelpersDetectCleanAndDirtySplitLists() {
        val persisted = SplitTunnelUi(
            mode = SplitTunnelMode.EXCLUDE,
            domainMode = SplitTunnelMode.EXCLUDE,
            domains = listOf("example.com"),
            cidrs = listOf("10.0.0.0/8"),
            apps = listOf("com.example.app"),
        )
        assertTrue(SplitDomainsDraft(SplitTunnelMode.EXCLUDE, listOf("example.com"), listOf("10.0.0.0/8")).matches(persisted))
        assertFalse(SplitDomainsDraft(SplitTunnelMode.EXCLUDE, listOf("example.com", ".ru"), listOf("10.0.0.0/8")).matches(persisted))
        assertTrue(SplitAppsDraft(SplitTunnelMode.EXCLUDE, listOf("com.example.app")).matches(persisted))
        assertFalse(SplitAppsDraft(SplitTunnelMode.INCLUDE, listOf("com.example.app")).matches(persisted))
    }
}
