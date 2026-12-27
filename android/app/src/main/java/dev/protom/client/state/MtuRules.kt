package dev.protom.client.state

/**
 * Validation and parsing rules for the user-configurable tunnel MTU.
 * The same 576..65535 bounds are enforced by the Go settings store and the
 * Android VpnService builder / packet stack.
 */
object MtuRules {
    const val DEFAULT = 1500
    const val MIN = 576
    const val MAX = 65535

    fun isValid(value: Int): Boolean = value in MIN..MAX

    fun sanitize(value: Int): Int = if (isValid(value)) value else DEFAULT

    /** Parses decimal digits only (no sign, spaces or decimals); null when not a number. */
    fun parseInput(raw: String): Int? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty() || trimmed.length > 5) return null
        if (!trimmed.all { it in '0'..'9' }) return null
        return trimmed.toIntOrNull()
    }

    /** Parses and validates a user-entered MTU; null means invalid. */
    fun validateInput(raw: String): Int? = parseInput(raw)?.takeIf { isValid(it) }
}
