package dev.protom.client.ui

import org.junit.Assert.assertEquals
import org.junit.Test

class AddFlowsLogicTest {
    @Test
    fun duplicateNameStartsAtTwoWhenFree() {
        assertEquals("Work (2)", uniqueDuplicateName("Work", emptyList()))
        assertEquals("Home (2)", uniqueDuplicateName("Home", listOf("Home")))
    }

    @Test
    fun duplicateNameSkipsTakenSuffixesCaseInsensitively() {
        assertEquals(
            "Home (3)",
            uniqueDuplicateName("Home", listOf("Home", "home (2)")),
        )
        assertEquals(
            "Scratch (4)",
            uniqueDuplicateName("Scratch", listOf("Scratch (2)", "Scratch (3)")),
        )
    }

    @Test
    fun duplicateNamePreservesLocalizedBaseAndTrimsEdges() {
        assertEquals(
            "Домашний (2)",
            uniqueDuplicateName("  Домашний  ", listOf("Домашний", "Работа")),
        )
    }
}
