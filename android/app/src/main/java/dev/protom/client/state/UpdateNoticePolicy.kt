package dev.protom.client.state

/**
 * Pure policy for the transient top update notice: eligibility, display text,
 * and motion durations. Keeping it Android-free makes the non-spam and
 * reduced-motion rules unit-testable on the JVM.
 */
object UpdateNoticePolicy {
    /** Auto-dismiss delay for the notice. Requirement: ~7-9 seconds. */
    const val HoldMillis: Long = 8_000L
    const val EnterMillis: Int = 220
    const val ExitMillis: Int = 220

    /**
     * Returns the normalized version to notify once, or null when no notice
     * should appear. Automatic notifications respect auto_update_check, an
     * already skipped version, an already notified version, missing update
     * metadata, and releases without an installable Android asset.
     */
    fun eligibleVersion(
        release: ReleaseInfoUi?,
        skippedVersion: String,
        autoUpdateCheck: Boolean,
        notifiedVersions: Set<String>,
    ): String? {
        if (!autoUpdateCheck) return null
        if (release == null || !release.updateAvailable) return null
        val version = release.version.trim()
        if (version.isEmpty()) return null
        if (release.assetUrl.isBlank() || release.checksumsUrl.isBlank()) return null
        if (sameVersion(version, skippedVersion)) return null
        if (notifiedVersions.any { sameVersion(it, version) }) return null
        return version
    }

    /** Compares release tags ignoring surrounding spaces, an optional v/V prefix and case. */
    fun sameVersion(a: String, b: String): Boolean {
        val na = normalizeVersion(a)
        val nb = normalizeVersion(b)
        return na.isNotEmpty() && na == nb
    }

    private fun normalizeVersion(raw: String): String {
        val clean = raw.trim()
        return if (clean.startsWith("v", ignoreCase = true)) {
            clean.substring(1).lowercase()
        } else {
            clean.lowercase()
        }
    }

    fun displayVersion(version: String): String {
        val clean = Formatters.sanitizeText(version.trim()).trim()
        if (clean.isEmpty()) return ""
        return if (clean.startsWith("v", ignoreCase = true)) "v${clean.substring(1)}" else "v$clean"
    }

    fun enterMillis(reducedMotion: Boolean): Int = if (reducedMotion) 0 else EnterMillis

    fun exitMillis(reducedMotion: Boolean): Int = if (reducedMotion) 0 else ExitMillis
}
