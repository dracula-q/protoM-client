package dev.protom.client.ui

import dev.protom.client.state.AppSection

/**
 * Primary Android navigation: strictly three destinations.
 * Profiles and Servers are nested under More, so they keep the More indicator
 * active and return to the More list with system Back.
 */
internal object AndroidNavigation {
    val bottomTabs: List<AppSection> = listOf(
        AppSection.OVERVIEW,
        AppSection.RULES,
        AppSection.MORE,
    )

    fun selectedTab(activeSection: AppSection): AppSection = when (activeSection) {
        AppSection.OVERVIEW -> AppSection.OVERVIEW
        AppSection.RULES -> AppSection.RULES
        AppSection.PROFILES, AppSection.SERVERS, AppSection.MORE -> AppSection.MORE
    }

    /** The main canvas changes one tab at a time; nested forms stay in their own navigation. */
    fun swipeDestination(section: AppSection, direction: HorizontalSwipe, rtl: Boolean): AppSection? {
        val current = bottomTabs.indexOf(section)
        if (current < 0) return null
        return bottomTabs.getOrNull(current + direction.forwardStep(rtl))
    }

    fun isNestedUnderMore(activeSection: AppSection): Boolean =
        activeSection == AppSection.PROFILES ||
            activeSection == AppSection.SERVERS ||
            activeSection == AppSection.MORE
}
