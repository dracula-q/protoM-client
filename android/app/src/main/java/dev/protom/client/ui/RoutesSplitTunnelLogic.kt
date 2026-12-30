package dev.protom.client.ui

import dev.protom.client.state.SplitTunnelMode
import dev.protom.client.state.SplitTunnelUi
import java.util.Locale

/**
 * Pure, JVM-testable split-tunnel domain/CIDR editing rules shared by the Android
 * Domains tab. Mirrors desktop GUI validation (normalizeDomainEntry/normalizeCIDREntry)
 * and applies the same draft-merge semantics as the Apps tab so saving one tab never
 * wipes the other tab's settings.
 */
object RoutesSplitTunnelLogic {

    /**
     * Validates a split-tunnel domain ("example.com", ".example.com", "*.example.com",
     * unicode zones like ".рф") and returns the canonical lowercase entry, or null.
     * Mirrors desktop normalizeDomainEntry.
     */
    fun normalizeDomainEntry(raw: String): String? {
        var d = raw.trim().lowercase(Locale.ROOT)
        if (d.endsWith(".")) d = d.dropLast(1)
        if (d.isEmpty() || d.length > 253) return null
        if (d.any { ch -> ch.isWhitespace() || ch == '/' || ch == ':' || ch == '@' }) return null
        val body = when {
            d.startsWith("*.") -> d.substring(2)
            d.startsWith(".") -> d.substring(1)
            else -> d
        }
        if (body.isEmpty()) return null
        for (label in body.split('.')) {
            if (label.isEmpty() || label.length > 63) return null
            if (label.startsWith("-") || label.endsWith("-")) return null
            for (ch in label) {
                val ok = ch in 'a'..'z' || ch in '0'..'9' || ch == '-' || ch.code > 127
                if (!ok) return null
            }
        }
        return d
    }

    /**
     * Validates an IP/CIDR ("10.0.0.0/8", "2001:db8::/32", bare IPv4/IPv6) and returns
     * the masked canonical prefix, or null. Mirrors desktop normalizeCIDREntry/netip.
     */
    fun normalizeCidrEntry(raw: String): String? {
        val s = raw.trim()
        if (s.isEmpty()) return null
        val slash = s.indexOf('/')
        if (slash >= 0 && slash != s.lastIndexOf('/')) return null
        val ipPart = if (slash >= 0) s.substring(0, slash) else s
        val prefixPart = if (slash >= 0) s.substring(slash + 1) else null
        if (ipPart.isEmpty()) return null
        if (prefixPart != null && (prefixPart.isEmpty() || prefixPart.any { !it.isDigit() })) return null

        if (ipPart.contains(':')) {
            val groups = parseIPv6(ipPart) ?: return null
            val prefix = if (prefixPart == null) 128 else prefixPart.toIntOrNull() ?: return null
            if (prefix !in 0..128) return null
            return "${formatIPv6(maskIPv6(groups, prefix))}/$prefix"
        }
        if (ipPart.contains('.')) {
            val v4 = parseIPv4(ipPart) ?: return null
            val prefix = if (prefixPart == null) 32 else prefixPart.toIntOrNull() ?: return null
            if (prefix !in 0..32) return null
            val mask = when (prefix) {
                0 -> 0L
                32 -> 0xFFFFFFFFL
                else -> ((1L shl prefix) - 1L) shl (32 - prefix)
            }
            val masked = v4 and mask
            return "${formatIPv4(masked)}/$prefix"
        }
        return null
    }

    fun domainDuplicateKey(raw: String): String =
        normalizeDomainEntry(raw) ?: raw.trim().lowercase(Locale.ROOT).removeSuffix(".")

    fun cidrDuplicateKey(raw: String): String =
        normalizeCidrEntry(raw) ?: raw.trim()

    /** Saves destinations and their mode; the OS app filter is independent. */
    fun mergeDomainsDraft(
        persisted: SplitTunnelUi,
        mode: SplitTunnelMode,
        domains: List<String>,
        cidrs: List<String>,
    ): SplitTunnelUi = persisted.copy(domainMode = mode, domains = domains, cidrs = cidrs)

    /** Saves selected apps and their mode; destination policy is unchanged. */
    fun mergeAppsDraft(
        persisted: SplitTunnelUi,
        mode: SplitTunnelMode,
        apps: List<String>,
    ): SplitTunnelUi = persisted.copy(mode = mode, apps = apps)

    /**
     * App selection is active only when app routing is enabled. In DISABLED mode
     * the saved selection is preserved for returning to EXCLUDE/INCLUDE, but it
     * must not show checkmarks, sorting, counter or cleanup actions.
     */
    fun appSelectionEnabled(mode: SplitTunnelMode): Boolean = mode != SplitTunnelMode.DISABLED

    fun visibleSelectedApps(mode: SplitTunnelMode, apps: List<String>): Set<String> =
        if (appSelectionEnabled(mode)) apps.toSet() else emptySet()

    fun missingSavedApps(catalogKnown: Boolean, saved: List<String>, installed: Set<String>, query: String): List<String> {
        if (!catalogKnown) return emptyList()
        val q = query.trim()
        return saved.filter { pkg -> pkg !in installed && pkg.contains(q, ignoreCase = true) }
    }

    fun visibleUninstalledSelected(mode: SplitTunnelMode, apps: List<String>): List<String> =
        if (appSelectionEnabled(mode)) apps else emptyList()

    fun effectiveSelectedFirst(mode: SplitTunnelMode, selectedFirst: Boolean): Boolean =
        appSelectionEnabled(mode) && selectedFirst

    fun appFooterCountVisible(mode: SplitTunnelMode): Boolean = appSelectionEnabled(mode)

    private fun parseIPv4(input: String): Long? {
        val octets = input.split('.')
        if (octets.size != 4) return null
        var value = 0L
        for (oct in octets) {
            if (oct.isEmpty() || oct.length > 3 || oct.any { it !in '0'..'9' }) return null
            if (oct.length > 1 && oct[0] == '0') return null
            val n = oct.toInt()
            if (n !in 0..255) return null
            value = (value shl 8) or n.toLong()
        }
        return value
    }

    private fun formatIPv4(value: Long): String =
        "${(value ushr 24) and 0xFF}.${(value ushr 16) and 0xFF}.${(value ushr 8) and 0xFF}.${value and 0xFF}"

    private fun parseIPv6Token(token: String): List<Int>? {
        if (token.isEmpty()) return null
        if (token.contains('.')) {
            val v4 = parseIPv4(token) ?: return null
            return listOf(((v4 ushr 16) and 0xFFFF).toInt(), (v4 and 0xFFFF).toInt())
        }
        if (token.length > 4) return null
        if (token.any { it !in '0'..'9' && it !in 'a'..'f' && it !in 'A'..'F' }) return null
        return listOf(token.toInt(16))
    }

    private fun parseIPv6(input: String): IntArray? {
        if (input.isEmpty()) return null
        val doubleColon = input.indexOf("::")
        if (doubleColon >= 0 && doubleColon != input.lastIndexOf("::")) return null
        val parts: List<Int>
        if (doubleColon >= 0) {
            val leftText = input.substring(0, doubleColon)
            val rightText = input.substring(doubleColon + 2)
            val left = if (leftText.isEmpty()) emptyList() else leftText.split(':').flatMap { parseIPv6Token(it) ?: return null }
            val right = if (rightText.isEmpty()) emptyList() else rightText.split(':').flatMap { parseIPv6Token(it) ?: return null }
            val total = left.size + right.size
            if (total >= 8) return null
            parts = left + List(8 - total) { 0 } + right
        } else {
            parts = input.split(':').flatMap { parseIPv6Token(it) ?: return null }
            if (parts.size != 8) return null
        }
        return parts.toIntArray()
    }

    private fun maskIPv6(groups: IntArray, prefix: Int): IntArray {
        val out = IntArray(8)
        for (g in 0 until 8) {
            val bits = (prefix - g * 16).coerceIn(0, 16)
            out[g] = when (bits) {
                0 -> 0
                16 -> groups[g]
                else -> groups[g] and ((0xFFFF shl (16 - bits)) and 0xFFFF)
            }
        }
        return out
    }

    private fun formatIPv6(groups: IntArray): String {
        if (groups[0] == 0 && groups[1] == 0 && groups[2] == 0 && groups[3] == 0 && groups[4] == 0 && groups[5] == 0xFFFF) {
            val v4 = ((groups[6].toLong() shl 16) or groups[7].toLong()) and 0xFFFFFFFFL
            return "::ffff:${formatIPv4(v4)}"
        }
        var bestStart = -1
        var bestLen = 0
        var i = 0
        while (i < 8) {
            if (groups[i] == 0) {
                var j = i
                while (j < 8 && groups[j] == 0) j++
                val len = j - i
                if (len >= 2 && len > bestLen) {
                    bestStart = i
                    bestLen = len
                }
                i = j
            } else {
                i++
            }
        }
        val sb = StringBuilder()
        i = 0
        while (i < 8) {
            if (i == bestStart) {
                sb.append("::")
                i += bestLen
            } else {
                if (sb.isNotEmpty() && !sb.endsWith(":")) sb.append(':')
                sb.append(Integer.toHexString(groups[i]))
                i++
            }
        }
        return sb.toString()
    }
}
