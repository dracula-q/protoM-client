package dev.protom.client.state

import android.content.Context
import android.content.res.Configuration
import android.os.LocaleList
import java.util.Locale

/**
 * Lightweight SharedPreferences mirror for non-secret boot/locale settings
 * (startOnBoot, autoConnect, selectedProfileId, language).
 *
 * Security invariant: NEVER stores profile secrets, links, tokens, or keys.
 */
object BootPreferences {
    private const val PREFS_NAME = "protom_boot_prefs"
    private const val KEY_START_ON_BOOT = "start_on_boot"
    private const val KEY_AUTO_CONNECT = "auto_connect"
    private const val KEY_SELECTED_PROFILE_ID = "selected_profile_id"
    private const val KEY_SELECTED_PROFILE_NAME = "selected_profile_name"
    private const val KEY_LANGUAGE = "language"
    private const val KEY_THEME = "theme"

    fun syncFromSettings(
        context: Context,
        settings: SettingsUi,
        selectedProfileName: String = "",
        inMemoryOnly: Boolean = false,
    ) {
        if (inMemoryOnly) return
        val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        val cleanName = Formatters.sanitizeText(selectedProfileName).trim()
        val editor = prefs.edit()
            .putBoolean(KEY_START_ON_BOOT, settings.startOnBoot)
            .putBoolean(KEY_AUTO_CONNECT, settings.autoConnect)
            .putString(KEY_SELECTED_PROFILE_ID, settings.selectedProfileId.trim())
            .putString(KEY_LANGUAGE, normalizeLanguageCode(settings.language))
            .putString(KEY_THEME, normalizeTheme(settings.theme))
        if (settings.selectedProfileId.isBlank()) {
            editor.putString(KEY_SELECTED_PROFILE_NAME, "")
        } else if (cleanName.isNotEmpty()) {
            editor.putString(KEY_SELECTED_PROFILE_NAME, cleanName)
        }
        editor.apply()
    }

    fun getStartOnBoot(context: Context): Boolean =
        context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .getBoolean(KEY_START_ON_BOOT, false)

    fun getAutoConnect(context: Context): Boolean =
        context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .getBoolean(KEY_AUTO_CONNECT, false)

    fun getSelectedProfileId(context: Context): String =
        context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .getString(KEY_SELECTED_PROFILE_ID, "")?.trim() ?: ""

    fun getSelectedProfileName(context: Context): String =
        Formatters.sanitizeText(
            context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getString(KEY_SELECTED_PROFILE_NAME, "")?.trim() ?: ""
        )

    fun getLanguage(context: Context): String =
        normalizeLanguageCode(
            context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getString(KEY_LANGUAGE, "auto")
        )

    fun setLanguage(context: Context, language: String) {
        context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_LANGUAGE, normalizeLanguageCode(language))
            .apply()
    }

    fun getTheme(context: Context): String =
        normalizeTheme(
            context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .getString(KEY_THEME, "dark")
        )

    fun setTheme(context: Context, theme: String, inMemoryOnly: Boolean = false) {
        if (inMemoryOnly) return
        context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_THEME, normalizeTheme(theme))
            .apply()
    }

    fun normalizeTheme(raw: String?): String = when (raw?.trim()?.lowercase(Locale.US)) {
        "light" -> "light"
        else -> "dark"
    }

    fun normalizeLanguageCode(raw: String?): String = when (raw?.trim()?.lowercase(Locale.US)) {
        "en" -> "en"
        "ru" -> "ru"
        else -> "auto"
    }
}

/**
 * Pure locale resolution & Context wrapping helper without requiring AppCompat.
 */
object LocaleHelper {
    fun resolveLocale(languageCode: String?, systemDefault: Locale = Locale.getDefault()): Locale {
        return when (BootPreferences.normalizeLanguageCode(languageCode)) {
            "en" -> Locale.ENGLISH
            "ru" -> Locale("ru")
            else -> systemDefault
        }
    }

    fun wrapContext(base: Context, languageCode: String?): Context {
        val normalized = BootPreferences.normalizeLanguageCode(languageCode)
        if (normalized == "auto") {
            return base
        }
        val locale = resolveLocale(normalized)
        val config = Configuration(base.resources.configuration)
        config.setLocale(locale)
        config.setLocales(LocaleList(locale))
        return base.createConfigurationContext(config)
    }
}
