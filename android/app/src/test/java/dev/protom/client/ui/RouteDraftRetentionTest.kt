package dev.protom.client.ui

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class RouteDraftRetentionTest {

    @Test
    fun matchingDraftIsDroppedOnlyWhenNoWriteIsOutstanding() {
        assertFalse(shouldKeepExplicitDraft(matchesPersisted = true, submittedOutstanding = false))
        assertTrue(shouldKeepExplicitDraft(matchesPersisted = false, submittedOutstanding = false))
    }

    @Test
    fun revertDuringOutstandingWriteKeepsTheLatestDraft() {
        assertTrue(shouldKeepExplicitDraft(matchesPersisted = true, submittedOutstanding = true))
        assertTrue(shouldKeepExplicitDraft(matchesPersisted = false, submittedOutstanding = true))
    }
}
