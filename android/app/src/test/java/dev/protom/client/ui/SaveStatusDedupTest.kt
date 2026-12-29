package dev.protom.client.ui

import dev.protom.client.state.PersistAck
import dev.protom.client.state.RouteRuleUi
import dev.protom.client.state.RoutingApplyStatus
import org.junit.Assert.assertNull
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** A clean rules page has no unsaved caption or redundant saved profile status. */
class SaveStatusDedupTest {

    @Test
    fun cleanSavedStateHidesDuplicateBannerAndProfileBadge() {
        assertFalse(RoutesScreenLogic.showsUnsavedBannerCaption(hasUnsaved = false))
        assertFalse(
            RoutesScreenLogic.showsProfileStatusBadge(
                RoutesScreenLogic.statusBadge(hasUnsaved = false, effectiveStatus = RoutingApplyStatus.SAVED),
            ),
        )
    }

    @Test
    fun unsavedActiveAndPendingBadgesStayVisible() {
        assertTrue(RoutesScreenLogic.showsUnsavedBannerCaption(hasUnsaved = true))
        assertTrue(
            RoutesScreenLogic.showsProfileStatusBadge(
                RoutesScreenLogic.statusBadge(hasUnsaved = true, effectiveStatus = RoutingApplyStatus.SAVED),
            ),
        )
        assertTrue(
            RoutesScreenLogic.showsProfileStatusBadge(
                RoutesScreenLogic.statusBadge(hasUnsaved = false, effectiveStatus = RoutingApplyStatus.ACTIVE),
            ),
        )
        assertTrue(
            RoutesScreenLogic.showsProfileStatusBadge(
                RoutesScreenLogic.statusBadge(hasUnsaved = false, effectiveStatus = RoutingApplyStatus.PENDING_APPLY),
            ),
        )
    }

    private val raw = RouteRulesDraft(rules = listOf(RouteRuleUi(name = "Rules.EXAMPLE", domainSuffixes = listOf("Rules.EXAMPLE"))))
    private val canonical = RouteRulesDraft(
        rules = raw.rules.map { it.copy(comment = it.name, domainSuffixes = listOf("rules.example")) },
    )
    private val submission = RouteRulesSubmission(raw, previousAckSeq = 10L)
    private val receipt = PersistAck(11L, SaveCommitLogic.routesChannel("p1"), true, routingReadBackRevision = 2L)

    @Test
    fun routingCommitRequiresItsOwnNewReceiptAndPersistedRevision() {
        assertNull(submission.resolve("p1", raw, canonical, 2L, receipt.copy(seq = 10L)))
        assertNull(submission.resolve("p2", raw, canonical, 2L, receipt))
        assertNull(submission.resolve("p1", raw, raw, 1L, null))
        assertNull(submission.resolve("p1", raw, RouteRulesDraft(), 1L, receipt))
        val confirmed = checkNotNull(submission.resolve("p1", raw, canonical, 2L, receipt))
        assertTrue(confirmed.clearDraft)
    }

    @Test
    fun routingCommitDoesNotDropNewerEditsOrClaimAReplacedSnapshot() {
        val edited = raw.copy(defaultAction = "block")
        val preserve = checkNotNull(submission.resolve("p1", edited, canonical, 2L, receipt))
        assertFalse(preserve.clearDraft)

        val superseded = canonical.copy(defaultAction = "direct")
        val later = checkNotNull(submission.resolve("p1", raw, superseded, 3L, receipt))
        assertFalse(later.clearDraft)
    }

    @Test
    fun failedOrUnverifiedRouteSaveLetsUserRetryWithTheSameDraft() {
        listOf(receipt.copy(ok = false), receipt.copy(routingReadBackRevision = null)).forEach { ack ->
            val result = checkNotNull(submission.resolve("p1", raw, RouteRulesDraft(), 1L, ack))
            assertFalse(result.clearDraft)
        }
    }
}
