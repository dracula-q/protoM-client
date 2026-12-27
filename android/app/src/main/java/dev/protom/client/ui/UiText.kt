package dev.protom.client.ui

import androidx.compose.runtime.Composable
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import dev.protom.client.R
import dev.protom.client.state.Formatters
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

/**
 * Localized copy helpers shared by the Compose screens. Everything user-visible
 * resolves through string resources; core/view-model text is only used as a
 * sanitized fallback when no localized mapping exists.
 */

/** Maps a sanitized session error code to localized copy, falling back to the sanitized text. */
@Composable
fun localizedErrorReason(code: String, fallback: String): String = when (code.uppercase(Locale.ROOT)) {
    "VPN_DENIED" -> stringResource(R.string.error_vpn_denied)
    "VPN_ESTABLISH" -> stringResource(R.string.error_vpn_establish)
    "DOMAIN_PIN" -> stringResource(R.string.error_domain_pin)
    "BUSY" -> stringResource(R.string.error_busy)
    "NOT_FOUND" -> stringResource(R.string.error_not_found)
    "PROTECT_FAILED" -> stringResource(R.string.error_protect_failed)
    "UNKNOWN" -> stringResource(R.string.error_unknown)
    else -> fallback.ifEmpty { stringResource(R.string.state_failed_fallback) }
}

/** Sanitizes and localizes diagnostic error text for safe display (no URLs/keys/links). */
@Composable
fun localizedDiagError(raw: String): String {
    val clean = Formatters.sanitizeText(raw).trim()
    return when {
        clean.isEmpty() -> ""
        clean.contains("Controller unavailable", ignoreCase = true) ||
            clean.contains("Service unavailable", ignoreCase = true) ||
            clean.contains("controller is nil", ignoreCase = true) ->
            stringResource(R.string.diag_service_unavailable)
        else -> UiFormat.redactUrls(clean)
    }
}

@Composable
fun serversLabel(count: Int): String = pluralStringResource(R.plurals.servers_count, count, count)

@Composable
fun profilesLabel(count: Int): String = pluralStringResource(R.plurals.profiles_count, count, count)

@Composable
fun linksLabel(count: Int): String = pluralStringResource(R.plurals.links_count, count, count)

@Composable
fun logEntriesLabel(count: Int): String = pluralStringResource(R.plurals.log_entries_count, count, count)

/** Localizes an SI unit returned by [Formatters.formatBytes] ("MB" → "МБ" in RU). */
@Composable
fun localizedUnit(unit: String): String = when (unit) {
    "B" -> stringResource(R.string.unit_b)
    "KB" -> stringResource(R.string.unit_kb)
    "MB" -> stringResource(R.string.unit_mb)
    "GB" -> stringResource(R.string.unit_gb)
    "TB" -> stringResource(R.string.unit_tb)
    else -> unit
}

/** "12.4 MB" with a localized unit and a thin space, for inline mono text. */
@Composable
fun localizedBytesInline(bytes: Long): String {
    val fb = Formatters.formatBytes(bytes)
    return "${fb.number}\u2009${localizedUnit(fb.unit)}"
}

/** Throughput readout: "1.2 MB/s" / "1.2 МБ/с". Negative or NaN rates read as 0. */
@Composable
fun localizedRate(bps: Double): String {
    val clamped = if (bps.isNaN() || bps < 0.0) 0L else (bps + 0.5).toLong()
    val fb = Formatters.formatBytes(clamped)
    return stringResource(R.string.rate_per_second, "${fb.number} ${localizedUnit(fb.unit)}")
}

internal object UiFormat {
    private val RE_URL = Regex("(?i)\\b(?:https?|protom)://\\S+")

    /** Defense in depth: never let a URL (which may carry a subscription token) reach a widget. */
    fun redactUrls(text: String): String = RE_URL.replace(text, "…")

    /** Unix seconds → `yyyy-MM-dd` (mono, locale-neutral). Empty for 0/negative. */
    fun unixDate(unixSeconds: Long): String {
        if (unixSeconds <= 0L) return ""
        val fmt = SimpleDateFormat("yyyy-MM-dd", Locale.US)
        return fmt.format(Date(unixSeconds * 1000L))
    }

    /**
     * Shortens an RFC 3339 / ISO timestamp to `yyyy-MM-dd HH:mm` in local time
     * when parseable; otherwise returns a trimmed copy of the input.
     */
    fun shortTimestamp(raw: String): String {
        val s = raw.trim()
        if (s.isEmpty()) return ""
        val patterns = listOf(
            "yyyy-MM-dd'T'HH:mm:ssXXX",
            "yyyy-MM-dd'T'HH:mm:ss.SSSXXX",
            "yyyy-MM-dd'T'HH:mm:ssX",
        )
        val normalized = s.replace(Regex("\\.(\\d{3})\\d+"), ".$1")
        for (p in patterns) {
            val parsed = runCatching {
                SimpleDateFormat(p, Locale.US).apply { isLenient = false }.parse(normalized)
            }.getOrNull()
            if (parsed != null) {
                val out = SimpleDateFormat("yyyy-MM-dd HH:mm", Locale.US)
                out.timeZone = TimeZone.getDefault()
                return out.format(parsed)
            }
        }
        val asLong = s.toLongOrNull()
        if (asLong != null && asLong > 0L) {
            val out = SimpleDateFormat("yyyy-MM-dd HH:mm", Locale.US)
            return out.format(Date(asLong * 1000L))
        }
        return s.replace('T', ' ').take(16)
    }

    /**
     * RFC 3339 log timestamp → local `HH:mm:ss` (mono, locale-neutral). Falls
     * back to the clock part of the raw string, or `--:--:--` when empty.
     */
    fun logClock(raw: String): String {
        val s = raw.trim()
        if (s.isEmpty()) return "--:--:--"
        val normalized = s.replace(Regex("\\.(\\d{3})\\d+"), ".$1")
        val patterns = listOf(
            "yyyy-MM-dd'T'HH:mm:ss.SSSXXX",
            "yyyy-MM-dd'T'HH:mm:ssXXX",
            "yyyy-MM-dd'T'HH:mm:ss.SSSX",
            "yyyy-MM-dd'T'HH:mm:ssX",
        )
        for (p in patterns) {
            val parsed = runCatching {
                SimpleDateFormat(p, Locale.US).apply { isLenient = false }.parse(normalized)
            }.getOrNull()
            if (parsed != null) {
                val out = SimpleDateFormat("HH:mm:ss", Locale.US)
                out.timeZone = TimeZone.getDefault()
                return out.format(parsed)
            }
        }
        val t = s.indexOf('T')
        return if (t >= 0 && s.length >= t + 9) s.substring(t + 1, t + 9) else s.take(8)
    }

    /** Normalized level key: "debug", "info", "warn" or "error" (unknown → info). */
    fun logLevel(raw: String): String = when (raw.trim().lowercase(Locale.ROOT)) {
        "debug", "dbg" -> "debug"
        "warn", "warning" -> "warn"
        "error", "err" -> "error"
        else -> "info"
    }

    /** Fixed technical level code, kept in English like the report columns. */
    fun logLevelTag(raw: String): String = logLevel(raw).uppercase(Locale.ROOT).padEnd(5)

    private val RE_HEX_16 = Regex("\\b[0-9a-fA-F]{16,}\\b")

    /** Defense in depth for log text: no URLs (tokens), no long hex keys/IDs. */
    fun redactLogText(text: String): String = RE_HEX_16.replace(redactUrls(text), "…")

    private val RE_DOMAIN = Regex("^(\\*\\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.)+[a-z0-9-]{2,63}$")

    /** Canonical lowercase domain (optional leading `*.`), or null when invalid. */
    fun normalizeDomain(input: String): String? {
        var s = input.trim().lowercase(Locale.ROOT)
        s = s.removePrefix("https://").removePrefix("http://").trimEnd('/', '.')
        if (s.startsWith(".")) s = "*$s"
        if (s.length > 253 || !RE_DOMAIN.matches(s)) return null
        return s
    }

    /** Canonical CIDR (bare IPs get /32 or /128), or null when invalid. */
    fun normalizeCidr(input: String): String? {
        val s = input.trim().lowercase(Locale.ROOT)
        if (s.isEmpty()) return null
        val parts = s.split('/')
        if (parts.size > 2) return null
        val ip = parts[0]
        val isV4 = ip.contains('.') && !ip.contains(':')
        val maxPrefix = if (isV4) 32 else 128
        val prefix = if (parts.size == 2) parts[1].toIntOrNull() ?: return null else maxPrefix
        if (prefix !in 0..maxPrefix) return null
        if (isV4) {
            val octets = ip.split('.')
            if (octets.size != 4) return null
            if (octets.any { o -> o.isEmpty() || o.length > 3 || o.any { !it.isDigit() } || o.toInt() > 255 }) return null
        } else {
            if (!ip.contains(':')) return null
            if (ip.any { !(it.isDigit() || it in 'a'..'f' || it == ':' || it == '.') }) return null
            if (ip.split("::").size > 2) return null
            val groups = ip.split(':').filter { it.isNotEmpty() }
            if (groups.size > 8 || groups.any { it.length > 4 && !it.contains('.') }) return null
        }
        return "$ip/$prefix"
    }
}
