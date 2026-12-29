package dev.protom.client.ui

import dev.protom.client.state.RoutingApplyStatus
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Clean saved state is shown once, by the inactive commit button. */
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
}
