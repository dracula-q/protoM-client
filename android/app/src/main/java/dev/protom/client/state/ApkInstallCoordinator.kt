package dev.protom.client.state

sealed interface ApkInstallAction {
    data class Install(val path: String) : ApkInstallAction
    data class RequestPermission(val path: String) : ApkInstallAction
    data class MissingApk(val path: String) : ApkInstallAction
    data object None : ApkInstallAction
}

/**
 * Pure state machine for the Android "install unknown apps" permission handoff.
 *
 * Installs remain strictly user-initiated: a denied/revoked permission opens
 * system settings and remembers the pending APK path, then a return to the app
 * resumes the installer at most once when permission is granted. Re-entering
 * while permission is still denied never re-opens settings in a loop.
 */
class ApkInstallCoordinator {
    var pendingPath: String? = null
        private set

    fun restorePending(path: String?) {
        pendingPath = path?.trim()?.takeIf { it.isNotEmpty() }
    }

    fun onInstallRequested(
        path: String,
        fileExists: Boolean,
        canInstall: Boolean,
    ): ApkInstallAction {
        if (path.isBlank() || !fileExists) {
            pendingPath = null
            return ApkInstallAction.MissingApk(path)
        }
        if (!canInstall) {
            pendingPath = path
            return ApkInstallAction.RequestPermission(path)
        }
        pendingPath = null
        return ApkInstallAction.Install(path)
    }

    fun onResume(
        canInstall: Boolean,
        fileExists: (String) -> Boolean,
    ): ApkInstallAction {
        val path = pendingPath ?: return ApkInstallAction.None
        if (!fileExists(path)) {
            pendingPath = null
            return ApkInstallAction.MissingApk(path)
        }
        if (!canInstall) return ApkInstallAction.None
        pendingPath = null
        return ApkInstallAction.Install(path)
    }
}
