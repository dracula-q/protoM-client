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

    fun isNestedUnderMore(activeSection: AppSection): Boolean =
        activeSection == AppSection.PROFILES ||
            activeSection == AppSection.SERVERS ||
            activeSection == AppSection.MORE
}
