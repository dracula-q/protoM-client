package dev.protom.client.state

import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

data class FormattedBytes(
    val number: String,
    val unit: String,
)

data class ImportBufferSummary(
    val label: String,
    val sizeText: String,
    val count: Int,
    val format: String,
)

/**
 * Formatting and client-side defense-in-depth redaction helpers matching
 * docs/design-system.md §2.3 and §6.
 */
object Formatters {
    private const val THIN_SPACE = "\u2009"

    private val RE_PROTOM_LINK = Regex("(?i)protom://[^\\s\"'<>()\\[\\]{}]+")
    private val RE_KV_SECRET = Regex(
        "(?i)(\"?(?:password|passwd|psk|dialect_secret|secret|token|authorization|proxy-authorization)\"?\\s*[:=]\\s*)(?:\"(?:\\\\.|[^\"\\\\])*\"|'[^']*'|[^\\s,;}\\]]+)"
    )
    private val RE_HEX_64 = Regex("\\b[0-9a-fA-F]{64}\\b")
    private val RE_HEX_16 = Regex("\\b[0-9a-fA-F]{16}\\b")

    /**
     * SI 1000-step byte formatter: integers for B, 1 decimal place at >= 1 KB.
     */
    fun formatBytes(bytes: Long): FormattedBytes {
        val clamped = if (bytes < 0) 0L else bytes
        if (clamped < 1_000L) {
            return FormattedBytes(clamped.toString(), "B")
        }
        val units = arrayOf("KB", "MB", "GB", "TB")
        var value = clamped.toDouble() / 1_000.0
        var idx = 0
        while (value >= 1_000.0 && idx < units.lastIndex) {
            value /= 1_000.0
            idx++
        }
        return FormattedBytes(String.format(Locale.US, "%.1f", value), units[idx])
    }

    fun formatBytesInline(bytes: Long): String {
        val fb = formatBytes(bytes)
        return "${fb.number}$THIN_SPACE${fb.unit}"
    }

    /**
     * Latency formatter: "84 ms" below 1000 ms, "1.24 s" above, "timeout", or "—".
     */
    fun formatLatency(ms: Long?, timedOut: Boolean = false): String {
        if (timedOut) return "timeout"
        if (ms == null || ms <= 0L) return "—"
        return if (ms < 1_000L) {
            "$ms ms"
        } else {
            String.format(Locale.US, "%.2f s", ms.toDouble() / 1_000.0)
        }
    }

    /**
     * Uptime formatter: HH:MM:SS, and "Nd HH:MM:SS" beyond 24h.
     */
    fun formatUptime(totalSeconds: Long): String {
        val clamped = if (totalSeconds < 0) 0L else totalSeconds
        val days = clamped / 86_400L
        val hours = (clamped % 86_400L) / 3_600L
        val minutes = (clamped % 3_600L) / 60L
        val seconds = clamped % 60L
        val hms = String.format(Locale.US, "%02d:%02d:%02d", hours, minutes, seconds)
        return if (days > 0) "${days}d $hms" else hms
    }

    /**
     * Belt-and-suspenders client-side redaction so secrets never appear in UI
     * banners, state lines, toasts, notifications, or copied diagnostic reports.
     */
    fun sanitizeText(input: String?): String {
        if (input.isNullOrEmpty()) return ""
        var out = RE_PROTOM_LINK.replace(input, "protom://[REDACTED]")
        out = RE_KV_SECRET.replace(out, "$1\"[REDACTED]\"")
        out = RE_HEX_64.replace(out, "[REDACTED_KEY]")
        out = RE_HEX_16.replace(out, "[REDACTED_ID]")
        return out
    }

    /** True when a RuleSet update was rejected by the backend's bounded-size limits. */
    fun isRuleSetTooLarge(raw: String?): Boolean {
        val text = raw?.lowercase(Locale.US) ?: return false
        return text.contains("exceeds maximum allowed size") ||
            text.contains("rule set exceeds") ||
            text.contains("exceed limit of") ||
            text.contains("node cap") ||
            (text.contains("exceeds") && (text.contains("entries") || text.contains("bytes")))
    }

    /**
     * Maps a sanitized core/service error into a concise human reason + error code.
     */
    fun classifyError(raw: String?): Pair<String, String> {
        val clean = sanitizeText(raw).trim()
        val lower = clean.lowercase(Locale.US)
        return when {
            lower.isEmpty() -> "Unknown error" to "UNKNOWN"
            lower.contains("permission denied") -> "VPN permission denied" to "VPN_DENIED"
            lower.contains("establish") -> "VPN interface unavailable" to "VPN_ESTABLISH"
            lower.contains("domain") && lower.contains("pin") ->
                "Strict domain pin unsupported in VPN mode" to "DOMAIN_PIN"
            lower.contains("busy") -> "Already starting" to "BUSY"
            lower.contains("not found") -> "Profile not found" to "NOT_FOUND"
            lower.contains("protect") -> "Socket protection rejected" to "PROTECT_FAILED"
            else -> {
                val shortMsg = if (clean.length > 64) clean.take(64) else clean
                shortMsg to "SESSION_ERROR"
            }
        }
    }

    /**
     * Summarizes raw profile bytes for the write-only paste field WITHOUT
     * ever returning or echoing any part of the raw text.
     */
    fun summarizeImportBuffer(raw: ByteArray): ImportBufferSummary {
        val text = raw.toString(Charsets.UTF_8).trimStart('\uFEFF').trim()
        val sizeText = formatBytesInline(raw.size.toLong())
        if (text.startsWith("{")) {
            return ImportBufferSummary(
                label = "client JSON",
                sizeText = sizeText,
                count = 1,
                format = "json",
            )
        }
        val lines = text.lineSequence().map { it.trim() }.filter { it.isNotEmpty() }.count()
        val label = if (lines == 1) "1 link" else "$lines links"
        return ImportBufferSummary(
            label = label,
            sizeText = sizeText,
            count = lines,
            format = if (lines == 1) "link" else "links",
        )
    }

    /**
     * Generates the U4 suggested filename `protom-diag-YYYYMMDD-HHMMSS.json`.
     */
    fun diagnosticBundleFileName(
        epochMillis: Long = System.currentTimeMillis(),
        timeZone: TimeZone = TimeZone.getDefault(),
    ): String {
        val fmt = SimpleDateFormat("yyyyMMdd-HHmmss", Locale.US).apply {
            this.timeZone = timeZone
        }
        return "protom-diag-${fmt.format(Date(epochMillis))}.json"
    }

    /**
     * Classifies a document-write error without ever echoing a content:// URI or file path.
     */
    fun sanitizeExportError(err: Throwable?): String {
        if (err == null) return "Could not write report"
        if (err is SecurityException) return "Permission denied for selected folder"
        val raw = err.message.orEmpty().lowercase(Locale.US)
        return when {
            raw.contains("enospc") || raw.contains("no space") || raw.contains("disk full") ->
                "Not enough storage space"
            raw.contains("eacces") || raw.contains("permission") || raw.contains("read-only") || raw.contains("erofs") ->
                "Permission denied for selected folder"
            else -> "Could not write report to selected destination"
        }
    }
}
