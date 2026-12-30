package dev.protom.client.ui

import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Regression tests for the Android Domains tab validation and draft merging. */
class RoutesSplitTunnelLogicTest {

    @Test
    fun domainsNormalizeLikeDesktopAndKeepUnicodeZones() {
        assertEquals("example.com", RoutesSplitTunnelLogic.normalizeDomainEntry(" Example.COM. "))
        assertEquals(".ru", RoutesSplitTunnelLogic.normalizeDomainEntry(".RU."))
        assertEquals("*.sub.example.com", RoutesSplitTunnelLogic.normalizeDomainEntry("*.Sub.Example.com"))
        assertEquals(".рф", RoutesSplitTunnelLogic.normalizeDomainEntry(".РФ"))
        assertEquals("localhost", RoutesSplitTunnelLogic.normalizeDomainEntry("localhost"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry(""))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("."))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("*."))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("https://example.com"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("exa mple.com"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("-bad.example"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("bad-.example"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("a..b.example"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("+.example.com"))
        assertNull(RoutesSplitTunnelLogic.normalizeDomainEntry("sub_under.example"))
    }

    @Test
    fun domainDuplicateKeysIgnoreCaseAndTrailingDotButKeepWildcardSemantics() {
        assertEquals(".ru", RoutesSplitTunnelLogic.domainDuplicateKey(".RU."))
        assertEquals(RoutesSplitTunnelLogic.domainDuplicateKey(".ru"), RoutesSplitTunnelLogic.domainDuplicateKey(".ru"))
        assertNotEquals(
            RoutesSplitTunnelLogic.domainDuplicateKey(".ru"),
            RoutesSplitTunnelLogic.domainDuplicateKey("*.ru"),
        )
    }

    @Test
    fun cidrsNormalizeAndMaskLikeDesktopNetip() {
        assertEquals("10.0.0.0/8", RoutesSplitTunnelLogic.normalizeCidrEntry(" 10.1.2.3/8 "))
        assertEquals("192.168.1.10/32", RoutesSplitTunnelLogic.normalizeCidrEntry("192.168.1.10"))
        assertEquals("0.0.0.0/0", RoutesSplitTunnelLogic.normalizeCidrEntry("0.0.0.0/0"))
        assertEquals("2001:db8::/32", RoutesSplitTunnelLogic.normalizeCidrEntry("2001:0db8:0000:0000:0000:0000:0000:0001/32"))
        assertEquals("2001:db8::1/128", RoutesSplitTunnelLogic.normalizeCidrEntry("2001:0DB8::1"))
        assertEquals("::1/128", RoutesSplitTunnelLogic.normalizeCidrEntry("::1"))
        assertEquals("::/0", RoutesSplitTunnelLogic.normalizeCidrEntry("::/0"))
        assertEquals("2001:db8::/128", RoutesSplitTunnelLogic.normalizeCidrEntry("2001:db8::"))
        assertEquals("::ffff:192.0.2.1/128", RoutesSplitTunnelLogic.normalizeCidrEntry("::ffff:192.0.2.1"))
        assertEquals("::ffff:0.0.0.0/96", RoutesSplitTunnelLogic.normalizeCidrEntry("::ffff:192.0.2.1/96"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry(""))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("10.0.0.0/33"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("10.0.0.256/24"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("010.0.0.1"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("10.0.0.0/-1"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("2001:db8:::1"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("2001:db8::1/129"))
        assertNull(RoutesSplitTunnelLogic.normalizeCidrEntry("example.com"))
    }

    @Test
    fun cidrDuplicateKeysUseMaskedCanonicalForm() {
        assertEquals(
            RoutesSplitTunnelLogic.cidrDuplicateKey("10.1.2.3/8"),
            RoutesSplitTunnelLogic.cidrDuplicateKey("10.0.0.0/8"),
        )
        assertEquals(
            RoutesSplitTunnelLogic.cidrDuplicateKey("2001:db8::1"),
            RoutesSplitTunnelLogic.cidrDuplicateKey("2001:0db8:0:0:0:0:0:1/128"),
        )
    }

    @Test
    fun draftMergesPreserveTheOtherTabSettings() {
        val persisted = SplitTunnelUi(
            mode = SplitTunnelMode.DISABLED,
            domains = listOf("old.example"),
            cidrs = listOf("10.0.0.0/8"),
            apps = listOf("com.example.app"),
        )
        val domains = RoutesSplitTunnelLogic.mergeDomainsDraft(
            persisted = persisted,
            mode = SplitTunnelMode.EXCLUDE,
            domains = listOf("example.com", ".ru"),
            cidrs = listOf("192.0.2.0/24"),
        )
        assertEquals(SplitTunnelMode.DISABLED, domains.mode)
        assertEquals(SplitTunnelMode.EXCLUDE, domains.domainMode)
        assertEquals(listOf("example.com", ".ru"), domains.domains)
        assertEquals(listOf("192.0.2.0/24"), domains.cidrs)
        assertEquals(listOf("com.example.app"), domains.apps)

        val apps = RoutesSplitTunnelLogic.mergeAppsDraft(
            persisted = domains,
            mode = SplitTunnelMode.INCLUDE,
            apps = listOf("org.example.browser"),
        )
        assertEquals(SplitTunnelMode.INCLUDE, apps.mode)
        assertEquals(SplitTunnelMode.EXCLUDE, apps.domainMode)
        assertEquals(listOf("example.com", ".ru"), apps.domains)
        assertEquals(listOf("192.0.2.0/24"), apps.cidrs)
        assertEquals(listOf("org.example.browser"), apps.apps)
    }

    @Test
    fun disabledAppsModeHidesSelectionIndicatorsButPreservesSelectionForReturn() {
        val persisted = SplitTunnelUi(
            mode = SplitTunnelMode.EXCLUDE,
            domains = listOf("example.com"),
            cidrs = listOf("10.0.0.0/8"),
            apps = listOf("com.example.app", "org.example.browser"),
        )
        assertFalse(RoutesSplitTunnelLogic.appSelectionEnabled(SplitTunnelMode.DISABLED))
        assertTrue(RoutesSplitTunnelLogic.appSelectionEnabled(SplitTunnelMode.EXCLUDE))
        assertTrue(RoutesSplitTunnelLogic.appSelectionEnabled(SplitTunnelMode.INCLUDE))

        // Disabled mode shows no active checkmarks/counter/sorting/saved-package cleanup.
        assertEquals(
            emptySet<String>(),
            RoutesSplitTunnelLogic.visibleSelectedApps(SplitTunnelMode.DISABLED, persisted.apps),
        )
        assertEquals(
            emptyList<String>(),
            RoutesSplitTunnelLogic.visibleUninstalledSelected(SplitTunnelMode.DISABLED, persisted.apps),
        )
        assertFalse(RoutesSplitTunnelLogic.effectiveSelectedFirst(SplitTunnelMode.DISABLED, true))
        assertFalse(RoutesSplitTunnelLogic.appFooterCountVisible(SplitTunnelMode.DISABLED))

        // Returning to an enabled mode restores the remembered selection and controls.
        assertEquals(
            setOf("com.example.app", "org.example.browser"),
            RoutesSplitTunnelLogic.visibleSelectedApps(SplitTunnelMode.EXCLUDE, persisted.apps),
        )
        assertEquals(
            listOf("com.example.app", "org.example.browser"),
            RoutesSplitTunnelLogic.visibleUninstalledSelected(SplitTunnelMode.EXCLUDE, persisted.apps),
        )
        assertTrue(RoutesSplitTunnelLogic.effectiveSelectedFirst(SplitTunnelMode.EXCLUDE, true))
        assertTrue(RoutesSplitTunnelLogic.appFooterCountVisible(SplitTunnelMode.EXCLUDE))

        // Saving the switch to DISABLED keeps apps, domains and cidrs intact.
        val saved = RoutesSplitTunnelLogic.mergeAppsDraft(
            persisted = persisted,
            mode = SplitTunnelMode.DISABLED,
            apps = persisted.apps,
        )
        assertEquals(SplitTunnelMode.DISABLED, saved.mode)
        assertEquals(persisted.apps, saved.apps)
        assertEquals(persisted.domains, saved.domains)
        assertEquals(persisted.cidrs, saved.cidrs)

        // Reopening in DISABLED mode hides selections; switching back restores the
        // remembered choice without losing the saved app list.
        val reopened = SplitAppsDraft(saved.mode, saved.apps)
        assertEquals(emptySet<String>(), RoutesSplitTunnelLogic.visibleSelectedApps(reopened.mode, reopened.apps))
        val restored = RoutesSplitTunnelLogic.mergeAppsDraft(
            persisted = saved,
            mode = SplitTunnelMode.EXCLUDE,
            apps = reopened.apps,
        )
        assertEquals(SplitTunnelMode.EXCLUDE, restored.mode)
        assertEquals(persisted.apps, restored.apps)
        assertEquals(
            setOf("com.example.app", "org.example.browser"),
            RoutesSplitTunnelLogic.visibleSelectedApps(restored.mode, restored.apps),
        )
    }
}
