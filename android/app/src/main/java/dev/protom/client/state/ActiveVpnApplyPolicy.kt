package dev.protom.client.state

/**
 * Pure decisions for automatically applying saved changes to the currently
 * running VPN session. Never starts a stopped session, never touches inactive
 * profiles, and never overrides an engaged Kill Switch.
 */
object ActiveVpnApplyPolicy {

    enum class TunnelAction { NONE, RELOAD_ROUTING, RECONNECT }

    /** Profile ID of the currently running VPN session, or null when it must not be auto-applied. */
    fun runningSessionProfile(
        state: SessionState,
        profileId: String,
        killSwitchActive: Boolean,
    ): String? {
        if (state != SessionState.RUNNING) return null
        if (killSwitchActive) return null
        return profileId.trim().ifEmpty { null }
    }

    fun shouldApplyToProfile(
        state: SessionState,
        profileId: String,
        killSwitchActive: Boolean,
        targetProfileId: String?,
    ): Boolean {
        val running = runningSessionProfile(state, profileId, killSwitchActive) ?: return false
        return targetProfileId == null || targetProfileId.trim() == running
    }

    fun splitTunnelAction(previous: SplitTunnelUi, next: SplitTunnelUi): TunnelAction {
        if (previous == next) return TunnelAction.NONE
        // Both disabled: only persisted settings change; nothing is active yet.
        if (previous.mode == SplitTunnelMode.DISABLED && next.mode == SplitTunnelMode.DISABLED) {
            return TunnelAction.NONE
        }
        val modeChanged = previous.mode != next.mode
        // Removing the final destination from destination-only INCLUDE must not
        // live-reload an unrestricted interface. Re-enter native start validation.
        if (next.mode == SplitTunnelMode.INCLUDE &&
            next.apps.none { it.isNotBlank() } && next.domains.none { it.isNotBlank() } &&
            next.cidrs.none { it.isNotBlank() }
        ) {
            return TunnelAction.RECONNECT
        }
        val effectiveAppsChanged = previous.apps != next.apps ||
            (modeChanged && (previous.apps.isNotEmpty() || next.apps.isNotEmpty()))
        // Per-app allow/disallow needs a rebuilt Android TUN interface.
        if (effectiveAppsChanged) return TunnelAction.RECONNECT
        // Domain/CIDR/mode changes without active app lists live-reload the router.
        return TunnelAction.RELOAD_ROUTING
    }

    /**
     * Connection-level profile fields require rebuilding the tunnel. Routing fields
     * can be live-reloaded, and a rename-only edit needs no interruption at all.
     */
    fun profileDetailNeedsTunnelRestart(
        previous: ProfileDetailUi?,
        previousMeta: ProfileMetaUi?,
        next: ProfileDetailUi,
    ): Boolean {
        if (previous != null && previous.id == next.id) {
            return previous.serverIds != next.serverIds ||
                previous.serverNames != next.serverNames ||
                previous.balanceMode != next.balanceMode ||
                previous.activeCount != next.activeCount ||
                previous.failover != next.failover ||
                previous.allowExternalListen != next.allowExternalListen
        }
        if (previousMeta != null && previousMeta.id == next.id) {
            return previousMeta.serverIds != next.serverIds ||
                previousMeta.serverNames != next.serverNames ||
                previousMeta.balanceMode != next.balanceMode ||
                previousMeta.activeCount != next.activeCount ||
                previousMeta.failover != next.failover ||
                previousMeta.allowExternalListen != next.allowExternalListen
        }
        // Existing profile saved without any loaded snapshot: be conservative.
        return next.id.isNotBlank()
    }

    fun profileDetailChangesRouting(previous: ProfileDetailUi?, next: ProfileDetailUi): Boolean {
        if (next.id.isBlank()) return false
        if (previous == null || previous.id != next.id) {
            return next.routing.rules.isNotEmpty() ||
                next.routing.defaultAction != "proxy" ||
                next.defaultRouteAction.isNotBlank() ||
                next.ruleSetIds.isNotEmpty() ||
                next.ruleSetLinks.isNotEmpty() ||
                next.routingLayers.isNotEmpty()
        }
        return previous.routing != next.routing ||
            previous.defaultRouteAction != next.defaultRouteAction ||
            previous.ruleSetIds != next.ruleSetIds ||
            previous.ruleSetLinks != next.ruleSetLinks ||
            previous.routingLayers != next.routingLayers ||
            previous.catchAllSource != next.catchAllSource ||
            previous.activePresetId != next.activePresetId
    }
}
