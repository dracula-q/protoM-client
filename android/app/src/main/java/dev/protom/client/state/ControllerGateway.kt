package dev.protom.client.state

import mobile.Controller
import mobile.ProgressListener
import org.json.JSONArray
import org.json.JSONObject

/**
 * Clean Kotlin boundary over Go's mobile.Controller so ClientStateController
 * and JSON parsers are fully unit-testable without native JNI libraries.
 */
interface ControllerGateway {
    fun listProfiles(): List<ProfileMetaUi>
    fun validateProfile(raw: ByteArray, allowExternal: Boolean = false): ValidationResultUi
    fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean = false): ImportCallResult
    fun renameProfile(id: String, newName: String)
    fun deleteProfile(id: String)
    fun snapshot(): SnapshotUi
    fun probe(profileId: String, serverIndex: Int): ProbeResultUi
    fun diagnose(
        profileId: String,
        serverIndex: Int,
        onProgress: (step: Int, total: Int, label: String) -> Unit,
    ): DiagnoseResultUi
    fun cancelDiagnose()
    fun inMemoryOnly(): Boolean
    fun storageMode(): String
    fun retrySecureStorage(): Boolean
    fun version(): String

    // Settings, Split Tunneling & Kill Switch
    fun getSettings(): SettingsUi = SettingsUi()
    fun readSplitTunnelForEdit(): SplitTunnelUi = getSettings().splitTunnel
    fun updateSettingsPatch(patchJson: String) {}
    fun setSelectedProfile(profileId: String) {}
    fun setSplitTunnel(splitTunnel: SplitTunnelUi) {}
    fun setKillSwitch(enabled: Boolean) {}
    fun disengageKillSwitch() {}

    // Subscriptions
    fun listSubscriptions(): List<SubscriptionUi> = emptyList()
    fun addSubscription(
        name: String,
        rawUrl: String,
        autoUpdate: Boolean,
        intervalHours: Int,
    ): SubscriptionOpResult = SubscriptionOpResult(ok = false, error = "Unsupported")
    fun updateSubscription(id: String): SubscriptionOpResult =
        SubscriptionOpResult(ok = false, error = "Unsupported")
    fun updateAllSubscriptions(): SubscriptionOpResult =
        SubscriptionOpResult(ok = false, error = "Unsupported")
    fun setSubscriptionAutoUpdate(id: String, enabled: Boolean) {}
    fun removeSubscription(id: String, deleteProfiles: Boolean) {}

    // Updater
    fun checkForUpdate(currentVersion: String): UpdateCheckCallResult =
        UpdateCheckCallResult(ok = false, error = "Unsupported")
    fun downloadUpdate(releaseJson: String, destDir: String): UpdateDownloadCallResult =
        UpdateDownloadCallResult(ok = false, error = "Unsupported")

    // Power / Wake
    fun notifyPowerResume() {}

    // Live throughput history, connections, redacted logs, and diagnostic bundle export
    fun getTrafficHistory(): List<TrafficSampleUi> = emptyList()
    fun getTrafficHistoryWindow(windowSeconds: Int): List<TrafficSampleUi> = getTrafficHistory()
    fun getTrafficHistoryForServer(serverName: String): List<TrafficSampleUi> = getTrafficHistory()
    fun getConnections(): ConnectionsSnapshotUi = ConnectionsSnapshotUi()
    fun clearClosedConnections() {}
    fun getLogs(level: String = "", query: String = ""): List<LogEntryUi> = emptyList()
    fun clearLogs() {}
    fun exportDiagnosticBundle(diagText: String): String = ""

    // Shared Server Library CRUD
    fun listServers(): List<ServerLibraryItemUi> = emptyList()
    fun renameServer(serverId: String, newName: String) {}
    fun duplicateServer(serverId: String, newName: String): ServerOpResult =
        ServerOpResult(ok = false, error = "Unsupported")
    fun deleteServer(serverId: String, replacementServerId: String = "", forceUnlink: Boolean = false): ServerDeleteResult =
        ServerDeleteResult(ok = false, error = "Unsupported")
    fun probeServer(serverId: String): ProbeResultUi =
        ProbeResultUi(0, "", false, 0L, "Unsupported")

    // Profile Detail Editor & Duplication
    fun getProfileDetail(profileId: String): ProfileDetailUi? = null
    fun saveProfileDetail(detail: ProfileDetailUi): ProfileSaveResult =
        ProfileSaveResult(ok = false, error = "Unsupported")
    fun duplicateProfile(profileId: String, newName: String): ProfileSaveResult =
        ProfileSaveResult(ok = false, error = "Unsupported")

    // Route Rules, Rule Sets, Routing Presets & Dry-Run Evaluation
    fun listRuleSets(): List<RuleSetUi> = emptyList()
    fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> = listRuleSets()
    fun listRoutingPresets(): List<RoutingPresetUi> = emptyList()
    fun applyRoutingPreset(profileId: String, presetId: String): ProfileSaveResult =
        ProfileSaveResult(ok = false, error = "Unsupported")
    fun attachRuleSetToProfile(profileId: String, ruleSetId: String, attach: Boolean): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")
    fun setRuleSetEnabled(ruleSetId: String, enabled: Boolean): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")
    fun getRuleSetMirror(): String = "direct"
    fun setRuleSetMirror(mirror: String) {}
    fun parseRuleSetPayload(raw: ByteArray): String = raw.toString(Charsets.UTF_8)
    fun saveRuleSet(ruleSet: RuleSetUi): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")
    fun deleteRuleSet(id: String): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")
    fun previewRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RemoteRuleSetPreviewUi =
        RemoteRuleSetPreviewUi(ok = false, ruleSetId = ruleSetId, error = "Unsupported")
    fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")
    fun setProfileRouting(profileId: String, routing: RoutingConfigUi, expectedRevision: Long = 0L) {}
    fun evaluateRoute(profileId: String, network: String, host: String, app: String = ""): RouteDecisionUi =
        RouteDecisionUi()
    fun evaluateDraftRoute(
        profileId: String,
        routing: RoutingConfigUi,
        network: String,
        host: String,
        app: String = "",
    ): RouteDecisionUi = evaluateRoute(profileId, network, host, app)

    // R1-R3 Decoupled Routing Layers, Per-Profile Links, Catalog, Conflict Preview, Live Reload & Throne Updater
    fun searchRoutingCatalog(query: String): List<RoutingCatalogEntryUi> = emptyList()
    fun applyRoutingLayer(
        profileId: String,
        presetId: String,
        matchesOnly: Boolean = false,
        catchAllChoice: String = "",
        keepExistingLayers: Boolean = true,
        expectedRevision: Long = 0L,
    ): ProfileSaveResult = applyRoutingPreset(profileId, presetId)
    fun setRoutingLayerEnabled(profileId: String, layerId: String, enabled: Boolean): ProfileSaveResult =
        ProfileSaveResult(ok = false, error = "Unsupported")
    fun removeRoutingLayer(profileId: String, layerId: String): ProfileSaveResult =
        ProfileSaveResult(ok = false, error = "Unsupported")
    fun setProfileRuleSetLink(profileId: String, link: ProfileRuleSetLinkUi): ProfileSaveResult =
        ProfileSaveResult(ok = false, error = "Unsupported")
    fun previewProfileRoutingChanges(profileId: String, routing: RoutingConfigUi): RoutingPolicyPreviewUi =
        RoutingPolicyPreviewUi(effectiveCatchAll = routing.defaultAction.ifEmpty { "proxy" })
    fun evaluateActiveRoute(network: String, host: String, app: String = ""): RouteDecisionUi? = null
    fun reloadActiveRouting(): RoutingReloadCallResult =
        RoutingReloadCallResult(ok = false, status = RoutingApplyStatus.PENDING_APPLY, error = "Unsupported")
    fun migrateLegacyAntiZapret(target: String): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")
    fun duplicateRuleSetForEdit(ruleSetId: String, newName: String): RuleSetOpResult =
        RuleSetOpResult(ok = false, error = "Unsupported")

    // Multi-mode Import Preview & Execution
    fun previewImportSyntax(raw: ByteArray, allowExternal: Boolean = false): ImportPreviewUi =
        previewImport(raw, allowExternal)

    fun previewImport(raw: ByteArray, allowExternal: Boolean = false): ImportPreviewUi {
        val v = validateProfile(raw, allowExternal)
        return ImportPreviewUi(
            ok = v.valid,
            format = if (raw.toString(Charsets.UTF_8).trimStart().startsWith("{")) "json" else "links",
            serverCount = v.serverCount,
            balanceMode = v.balanceMode,
            requiresExternalAck = v.code == "external_listen",
            externalListenAddress = v.socks5.ifEmpty { v.http },
            externalWithoutAuth = !v.hasAuth,
            errors = if (v.valid) emptyList() else listOf(
                ImportPreviewLineUi(line = 1, error = v.message.ifEmpty { v.code })
            ),
        )
    }

    fun importWithMode(
        name: String,
        raw: ByteArray,
        mode: ImportModeChoice,
        allowExternal: Boolean = false,
    ): MultiImportCallResult {
        val single = importProfile(name, raw, allowExternal)
        return MultiImportCallResult(
            ok = single.ok,
            profiles = listOfNotNull(single.profile),
            addedServers = single.profile?.serverCount ?: 0,
            code = single.code,
            field = single.field,
            error = single.error,
        )
    }
}

data class ImportCallResult(
    val ok: Boolean,
    val profile: ProfileMetaUi? = null,
    val code: String = "",
    val field: String = "",
    val error: String = "",
)

data class MultiImportCallResult(
    val ok: Boolean,
    val profiles: List<ProfileMetaUi> = emptyList(),
    val addedServers: Int = 0,
    val skippedDuplicates: Int = 0,
    val code: String = "",
    val field: String = "",
    val error: String = "",
)

data class ServerOpResult(
    val ok: Boolean,
    val server: ServerLibraryItemUi? = null,
    val error: String = "",
)

data class ServerDeleteResult(
    val ok: Boolean,
    val affectedProfiles: List<String> = emptyList(),
    val error: String = "",
)

data class ProfileSaveResult(
    val ok: Boolean,
    val profile: ProfileMetaUi? = null,
    val needsReconnect: Boolean = false,
    val routingStatus: RoutingApplyStatus = RoutingApplyStatus.SAVED,
    val needsCatchAllChoice: Boolean = false,
    val error: String = "",
)

data class RoutingReloadCallResult(
    val ok: Boolean,
    val status: RoutingApplyStatus = RoutingApplyStatus.PENDING_APPLY,
    val policyRevision: Long = 0L,
    val error: String = "",
)

data class RuleSetOpResult(
    val ok: Boolean,
    val ruleSet: RuleSetUi? = null,
    val affectedProfiles: List<String> = emptyList(),
    val error: String = "",
)

data class SubscriptionSyncSummary(
    val added: Int = 0,
    val updated: Int = 0,
    val changed: Int = 0,
    val removed: Int = 0,
    val total: Int = 0,
    val profileIds: List<String> = emptyList(),
    val addedNames: List<String> = emptyList(),
    val updatedNames: List<String> = emptyList(),
    val removedNames: List<String> = emptyList(),
)

data class SubscriptionOpResult(
    val ok: Boolean,
    val subscription: SubscriptionUi? = null,
    val sync: SubscriptionSyncSummary? = null,
    val error: String = "",
)

data class UpdateCheckCallResult(
    val ok: Boolean,
    val release: ReleaseInfoUi? = null,
    val error: String = "",
)

data class UpdateDownloadCallResult(
    val ok: Boolean,
    val path: String = "",
    val error: String = "",
)

object MobileJsonParser {

    fun parseProfiles(jsonText: String): List<ProfileMetaUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<ProfileMetaUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            parseProfileObject(obj)?.let { out.add(it) }
        }
        return out
    }

    private fun parseProfileObject(obj: JSONObject): ProfileMetaUi? {
        val id = obj.optString("id")
        if (id.isEmpty()) return null
        val namesArr = obj.optJSONArray("server_names")
        val names = buildList {
            if (namesArr != null) {
                for (j in 0 until namesArr.length()) {
                    add(Formatters.sanitizeText(namesArr.optString(j)))
                }
            }
        }
        return ProfileMetaUi(
            id = id,
            name = Formatters.sanitizeText(obj.optString("name")),
            serverCount = obj.optInt("server_count", names.size),
            serverNames = names,
            balanceMode = obj.optString("balance_mode", "site").ifEmpty { "site" },
            hasAuth = obj.optBoolean("has_auth", false),
            allowExternalListen = obj.optBoolean("allow_external_listen", false),
            subscriptionId = obj.optString("subscription_id"),
            serverIds = readStringList(obj.optJSONArray("server_ids")),
            activeCount = obj.optInt("active_count", 0),
            failover = obj.optBoolean("failover", true),
            ruleSetIds = readStringList(obj.optJSONArray("rule_set_ids")),
            defaultRouteAction = obj.optString("default_route_action"),
        )
    }

    fun parseValidation(jsonText: String): ValidationResultUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ValidationResultUi(valid = false, code = "invalid_json", message = "Invalid response")
        val summary = obj.optJSONObject("summary")
        return ValidationResultUi(
            valid = obj.optBoolean("valid", false),
            code = obj.optString("code"),
            field = obj.optString("field"),
            message = Formatters.sanitizeText(obj.optString("message")),
            serverCount = summary?.optInt("server_count", 0) ?: 0,
            balanceMode = summary?.optString("balance_mode", "site") ?: "",
            socks5 = summary?.optString("socks5") ?: "",
            http = summary?.optString("http") ?: "",
            hasAuth = summary?.optBoolean("has_auth", false) ?: false,
        )
    }

    fun parseImportPreview(jsonText: String): ImportPreviewUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ImportPreviewUi(ok = false)
        val itemsArr = obj.optJSONArray("items")
        val items = buildList {
            if (itemsArr != null) {
                for (i in 0 until itemsArr.length()) {
                    val it = itemsArr.optJSONObject(i) ?: continue
                    add(
                        ImportPreviewLineUi(
                            line = it.optInt("line", i + 1),
                            name = Formatters.sanitizeText(it.optString("name")),
                            duplicate = it.optBoolean("duplicate", false),
                            duplicateOf = Formatters.sanitizeText(it.optString("duplicate_of")),
                            error = Formatters.sanitizeText(it.optString("error")),
                        )
                    )
                }
            }
        }
        val errArr = obj.optJSONArray("errors")
        val errors = buildList {
            if (errArr != null) {
                for (i in 0 until errArr.length()) {
                    val it = errArr.optJSONObject(i) ?: continue
                    add(
                        ImportPreviewLineUi(
                            line = it.optInt("line", i + 1),
                            error = Formatters.sanitizeText(it.optString("message").ifEmpty { it.optString("error") }),
                        )
                    )
                }
            }
        }
        return ImportPreviewUi(
            ok = obj.optBoolean("ok", false),
            format = obj.optString("format"),
            serverCount = obj.optInt("server_count", items.count { it.error.isEmpty() }),
            balanceMode = obj.optString("balance_mode", "site"),
            requiresExternalAck = obj.optBoolean("requires_external_ack", false),
            externalListenAddress = Formatters.sanitizeText(
                obj.optString("socks5").ifEmpty { obj.optString("http") }
            ),
            externalWithoutAuth = !obj.optBoolean("has_auth", false),
            items = items,
            errors = errors,
        )
    }

    fun parseImportResult(jsonText: String): ImportCallResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ImportCallResult(ok = false, code = "invalid_json", error = "Invalid import response")
        val ok = obj.optBoolean("ok", false)
        val profObj = obj.optJSONObject("profile")
        val profile = if (profObj != null) parseProfileObject(profObj) else null
        return ImportCallResult(
            ok = ok,
            profile = profile,
            code = obj.optString("code"),
            field = obj.optString("field"),
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseMultiImportResult(jsonText: String): MultiImportCallResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return MultiImportCallResult(ok = false, code = "invalid_json", error = "Invalid import response")
        val profArr = obj.optJSONArray("profiles")
        val profiles = buildList {
            if (profArr != null) {
                for (i in 0 until profArr.length()) {
                    profArr.optJSONObject(i)?.let { parseProfileObject(it) }?.let { add(it) }
                }
            }
            obj.optJSONObject("profile")?.let { parseProfileObject(it) }?.let { p ->
                if (none { it.id == p.id }) add(p)
            }
        }
        return MultiImportCallResult(
            ok = obj.optBoolean("ok", false),
            profiles = profiles,
            addedServers = obj.optInt("added_servers", 0),
            skippedDuplicates = obj.optInt("skipped_duplicates", 0),
            code = obj.optString("code"),
            field = obj.optString("field"),
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseSnapshot(jsonText: String): SnapshotUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return SnapshotUi()
        val countersObj = obj.optJSONObject("counters")
        val counters = if (countersObj != null) {
            CountersUi(
                payloadTxBytes = countersObj.optLong("payload_tx_bytes", 0L),
                payloadRxBytes = countersObj.optLong("payload_rx_bytes", 0L),
                transportTxBytes = countersObj.optLong("transport_tx_bytes", 0L),
                transportRxBytes = countersObj.optLong("transport_rx_bytes", 0L),
                directUdpTxBytes = countersObj.optLong("direct_udp_tx_bytes", 0L),
                directUdpRxBytes = countersObj.optLong("direct_udp_rx_bytes", 0L),
                poolConns = countersObj.optInt("pool_conns", 0),
                activeStreams = countersObj.optInt("active_streams", 0),
                cutoffLimit = countersObj.optInt("cutoff_limit", 0),
                failures = countersObj.optInt("failures", 0),
                cooling = countersObj.optInt("cooling", 0),
            )
        } else {
            CountersUi()
        }

        val serversArr = obj.optJSONArray("servers")
        val servers = buildList {
            if (serversArr != null) {
                for (i in 0 until serversArr.length()) {
                    val s = serversArr.optJSONObject(i) ?: continue
                    add(
                        ServerSnapshotUi(
                            index = s.optInt("index", i),
                            name = Formatters.sanitizeText(s.optString("name")),
                            state = ServerHealth.fromWire(s.optString("state")),
                            latencyMs = s.optLong("latency_ms", 0L),
                            poolConns = s.optInt("pool_conns", 0),
                            activeStreams = s.optInt("active_streams", 0),
                            cutoffLimit = s.optInt("cutoff_limit", 0),
                            failures = s.optInt("failures", 0),
                            cooling = s.optBoolean("cooling", false),
                            transportTxBytes = s.optLong("transport_tx_bytes", 0L),
                            transportRxBytes = s.optLong("transport_rx_bytes", 0L),
                        )
                    )
                }
            }
        }

        val rawErr = Formatters.sanitizeText(obj.optString("last_error"))
        val (errMsg, errCode) = if (rawErr.isNotEmpty()) Formatters.classifyError(rawErr) else ("" to "")

        return SnapshotUi(
            version = obj.optInt("version", 1),
            sessionId = obj.optLong("session_id", 0L),
            state = SessionState.fromWire(obj.optString("state")),
            profileId = obj.optString("profile_id"),
            profileName = Formatters.sanitizeText(obj.optString("profile_name")),
            serverState = ServerHealth.fromWire(obj.optString("server_state")),
            lastError = errMsg,
            lastErrorCode = errCode,
            uptimeSec = obj.optLong("uptime_sec", 0L),
            mtu = obj.optInt("mtu", 1500),
            dnsAddr = obj.optString("dns_addr", "198.18.0.2"),
            ipv6Policy = obj.optString("ipv6_policy", "block"),
            storageMode = obj.optString("storage_mode", "keystore"),
            inMemoryOnly = obj.optBoolean("in_memory_only", false),
            killSwitchActive = obj.optBoolean("kill_switch_active", false),
            policyRevision = obj.optLong("policy_revision", 0L),
            routingStatus = RoutingApplyStatus.fromWire(obj.optString("routing_status", "active")),
            counters = counters,
            servers = servers,
        )
    }

    fun parseConnections(jsonText: String): ConnectionsSnapshotUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return ConnectionsSnapshotUi()
        val arr = obj.optJSONArray("connections")
        val list = buildList {
            if (arr != null) {
                for (i in 0 until arr.length()) {
                    val c = arr.optJSONObject(i) ?: continue
                    add(
                        ConnectionRecordUi(
                            id = c.optLong("id", 0L),
                            network = c.optString("network", "tcp"),
                            destination = Formatters.sanitizeText(c.optString("destination")),
                            destIp = Formatters.sanitizeText(c.optString("dest_ip")),
                            destPort = c.optInt("dest_port", 0),
                            outbound = Formatters.sanitizeText(c.optString("outbound")),
                            rule = Formatters.sanitizeText(c.optString("rule")),
                            reason = Formatters.sanitizeText(c.optString("reason")),
                            app = Formatters.sanitizeText(c.optString("app")),
                            startedAt = c.optString("started_at"),
                            closedAt = c.optString("closed_at"),
                            txBytes = c.optLong("tx_bytes", 0L).coerceAtLeast(0L),
                            rxBytes = c.optLong("rx_bytes", 0L).coerceAtLeast(0L),
                            active = c.optBoolean("active", false),
                        )
                    )
                }
            }
        }
        return ConnectionsSnapshotUi(
            activeCount = obj.optInt("active_count", list.count { it.active }),
            closedCount = obj.optInt("closed_count", list.count { !it.active }),
            connections = list,
        )
    }

    fun parseServersLibrary(jsonText: String): List<ServerLibraryItemUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<ServerLibraryItemUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            parseServerObject(obj)?.let { out.add(it) }
        }
        return out
    }

    private fun parseServerObject(obj: JSONObject): ServerLibraryItemUi? {
        val id = obj.optString("id")
        if (id.isEmpty()) return null
        return ServerLibraryItemUi(
            id = id,
            name = Formatters.sanitizeText(obj.optString("name")),
            subscriptionId = obj.optString("subscription_id"),
            tags = readStringList(obj.optJSONArray("tags")),
            profileIds = readStringList(obj.optJSONArray("profile_ids")),
            profileNames = readStringList(obj.optJSONArray("profile_names")).map { Formatters.sanitizeText(it) },
            latencyMs = obj.optLong("latency_ms", 0L),
            reachable = if (obj.has("reachable")) obj.optBoolean("reachable") else null,
        )
    }

    fun parseServerOpResult(jsonText: String): ServerOpResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ServerOpResult(ok = false, error = "Invalid server response")
        val srv = obj.optJSONObject("server")?.let { parseServerObject(it) }
        return ServerOpResult(
            ok = obj.optBoolean("ok", false),
            server = srv,
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseServerDeleteResult(jsonText: String): ServerDeleteResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ServerDeleteResult(ok = false, error = "Invalid delete response")
        return ServerDeleteResult(
            ok = obj.optBoolean("ok", false),
            affectedProfiles = readStringList(obj.optJSONArray("affected_profiles")).map { Formatters.sanitizeText(it) },
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseProfileDetail(jsonText: String): ProfileDetailUi? {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return null
        val id = obj.optString("id")
        if (id.isEmpty()) return null
        val routingObj = obj.optJSONObject("routing")
        val routing = if (routingObj != null) parseRoutingConfig(routingObj) else RoutingConfigUi()
        val linksArr = obj.optJSONArray("rule_set_links")
        val links = buildList {
            if (linksArr != null) {
                for (i in 0 until linksArr.length()) {
                    val l = linksArr.optJSONObject(i) ?: continue
                    val rsId = l.optString("rule_set_id")
                    if (rsId.isNotEmpty()) {
                        add(
                            ProfileRuleSetLinkUi(
                                ruleSetId = rsId,
                                enabled = l.optBoolean("enabled", true),
                                action = l.optString("action"),
                                serverId = l.optString("server_id"),
                                serverName = Formatters.sanitizeText(l.optString("server_name")),
                            )
                        )
                    }
                }
            }
        }
        val layersArr = obj.optJSONArray("routing_layers")
        val layers = buildList {
            if (layersArr != null) {
                for (i in 0 until layersArr.length()) {
                    val ly = layersArr.optJSONObject(i) ?: continue
                    val lyId = ly.optString("id")
                    if (lyId.isNotEmpty()) {
                        add(
                            RoutingLayerUi(
                                id = lyId,
                                presetId = ly.optString("preset_id"),
                                name = Formatters.sanitizeText(ly.optString("name")),
                                enabled = ly.optBoolean("enabled", true),
                                ruleSetIds = readStringList(ly.optJSONArray("rule_set_ids")),
                                catchAllMode = ly.optString("catch_all_mode", "inherit").ifEmpty { "inherit" },
                                defaultRouteAction = ly.optString("default_route_action"),
                                bypassLan = ly.optBoolean("bypass_lan", false),
                                dnsMode = ly.optString("dns_mode"),
                                privateIpMode = ly.optString("private_ip_mode"),
                                sourceVersion = Formatters.sanitizeText(ly.optString("source_version")),
                            )
                        )
                    }
                }
            }
        }
        return ProfileDetailUi(
            id = id,
            name = Formatters.sanitizeText(obj.optString("name")),
            revision = obj.optLong("revision", 0L),
            subscriptionId = obj.optString("subscription_id"),
            serverIds = readStringList(obj.optJSONArray("server_ids")),
            serverNames = readStringList(obj.optJSONArray("server_names")).map { Formatters.sanitizeText(it) },
            balanceMode = obj.optString("balance_mode", "single").ifEmpty { "single" },
            activeCount = obj.optInt("active_count", 0),
            failover = obj.optBoolean("failover", true),
            ruleSetIds = readStringList(obj.optJSONArray("rule_set_ids")),
            ruleSetLinks = links,
            routingLayers = layers,
            catchAllSource = obj.optString("catch_all_source"),
            routingStatus = RoutingApplyStatus.fromWire(obj.optString("routing_status", "saved")),
            policyRevision = obj.optLong("policy_revision", 0L),
            isActiveSessionProfile = obj.optBoolean("is_active_session_profile", false),
            defaultRouteAction = obj.optString("default_route_action"),
            activePresetId = obj.optString("active_preset_id"),
            routing = routing,
            allowExternalListen = obj.optBoolean("allow_external_listen", false),
            hasAuth = obj.optBoolean("has_auth", false),
        )
    }

    fun serializeProfileDetail(detail: ProfileDetailUi): String {
        return JSONObject().apply {
            put("id", detail.id)
            put("name", detail.name.trim())
            if (detail.revision > 0L) put("expected_revision", detail.revision)
            put("server_ids", JSONArray(detail.serverIds))
            put("server_names", JSONArray(detail.serverNames))
            put("balance_mode", detail.balanceMode)
            put("active_count", detail.activeCount)
            put("failover", detail.failover)
            put("rule_set_ids", JSONArray(detail.ruleSetIds))
            if (detail.defaultRouteAction.isNotBlank()) {
                put("default_route_action", detail.defaultRouteAction)
            }
            if (detail.catchAllSource.isNotBlank()) {
                put("catch_all_source", detail.catchAllSource)
            }
            put("routing", serializeRoutingConfigObject(detail.routing))
            put("allow_external_listen", detail.allowExternalListen)
        }.toString()
    }

    fun parseProfileSaveResult(jsonText: String): ProfileSaveResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ProfileSaveResult(ok = false, error = "Invalid profile save response")
        val prof = obj.optJSONObject("profile")?.let { parseProfileObject(it) }
        val needsReconnect = obj.optBoolean("needs_reconnect", false)
        val rawStatus = obj.optString("routing_status")
        val status = if (rawStatus.isNotBlank()) {
            RoutingApplyStatus.fromWire(rawStatus)
        } else if (needsReconnect) {
            RoutingApplyStatus.PENDING_APPLY
        } else {
            RoutingApplyStatus.SAVED
        }
        return ProfileSaveResult(
            ok = obj.optBoolean("ok", false),
            profile = prof,
            needsReconnect = needsReconnect,
            routingStatus = status,
            needsCatchAllChoice = obj.optBoolean("needs_catch_all_choice", false),
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseRoutingCatalog(jsonText: String): List<RoutingCatalogEntryUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<RoutingCatalogEntryUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            val id = obj.optString("id")
            if (id.isEmpty()) continue
            val depsArr = obj.optJSONArray("dependencies")
            val deps = buildList {
                if (depsArr != null) {
                    for (j in 0 until depsArr.length()) {
                        val depObj = depsArr.optJSONObject(j)
                        if (depObj != null) {
                            val tag = depObj.optString("tag").ifEmpty { depObj.optString("kind") }
                            if (tag.isNotBlank()) add(Formatters.sanitizeText(tag))
                        } else {
                            val s = depsArr.optString(j).trim()
                            if (s.isNotEmpty()) add(Formatters.sanitizeText(s))
                        }
                    }
                }
            }
            out.add(
                RoutingCatalogEntryUi(
                    id = id,
                    kind = obj.optString("kind", "ruleset").ifEmpty { "ruleset" },
                    nameEn = Formatters.sanitizeText(obj.optString("name_en").ifEmpty { obj.optString("name") }),
                    nameRu = Formatters.sanitizeText(obj.optString("name_ru")),
                    descriptionEn = Formatters.sanitizeText(obj.optString("description_en").ifEmpty { obj.optString("description") }),
                    descriptionRu = Formatters.sanitizeText(obj.optString("description_ru")),
                    country = obj.optString("country"),
                    zone = obj.optString("zone"),
                    service = obj.optString("service"),
                    tags = readStringList(obj.optJSONArray("tags")),
                    defaultAction = obj.optString("default_action"),
                    domainCount = obj.optInt("domain_count", 0),
                    cidrCount = obj.optInt("cidr_count", 0),
                    dependencies = deps,
                    installed = obj.optBoolean("installed", false),
                    enabled = obj.optBoolean("enabled", false),
                    freshness = Formatters.sanitizeText(obj.optString("freshness").ifEmpty { obj.optString("last_fetched_at") }),
                    lastError = Formatters.sanitizeText(obj.optString("last_error")),
                    migrationHint = obj.optString("migration_hint"),
                )
            )
        }
        return out
    }

    fun parseRoutingPolicyPreview(jsonText: String): RoutingPolicyPreviewUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return RoutingPolicyPreviewUi()
        val confArr = obj.optJSONArray("conflicts")
        val conflicts = buildList {
            if (confArr != null) {
                for (i in 0 until confArr.length()) {
                    val c = confArr.optJSONObject(i) ?: continue
                    add(
                        RoutingConflictUi(
                            code = c.optString("code"),
                            severity = c.optString("severity", "warning").ifEmpty { "warning" },
                            message = Formatters.sanitizeText(c.optString("message")),
                            messageEn = Formatters.sanitizeText(c.optString("message_en")),
                            messageRu = Formatters.sanitizeText(c.optString("message_ru")),
                            ruleIndex = c.optInt("rule_index", -1),
                        )
                    )
                }
            }
        }
        val shadowedArr = obj.optJSONArray("shadowed_rule_indices")
        val shadowed = buildList {
            if (shadowedArr != null) {
                for (i in 0 until shadowedArr.length()) add(shadowedArr.optInt(i))
            }
        }
        return RoutingPolicyPreviewUi(
            effectiveCatchAll = obj.optString("effective_catch_all", "proxy").ifEmpty { "proxy" },
            conflicts = conflicts,
            shadowedRuleIndices = shadowed,
            needsCatchAllChoice = obj.optBoolean("needs_catch_all_choice", false),
            conflictingLayerIds = readStringList(
                obj.optJSONArray("catch_all_candidates") ?: obj.optJSONArray("conflicting_layer_ids")
            ),
            summary = Formatters.sanitizeText(obj.optString("summary")),
        )
    }

    fun parseRoutingReloadResult(jsonText: String): RoutingReloadCallResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return RoutingReloadCallResult(ok = false, error = "Invalid reload response")
        val ok = obj.optBoolean("ok", false)
        val rawStatus = obj.optString("status").ifEmpty { obj.optString("routing_status") }
        return RoutingReloadCallResult(
            ok = ok,
            status = if (rawStatus.isNotBlank()) RoutingApplyStatus.fromWire(rawStatus)
            else if (ok) RoutingApplyStatus.ACTIVE else RoutingApplyStatus.PENDING_APPLY,
            policyRevision = obj.optLong("policy_revision", 0L),
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseActiveRouteDecision(jsonText: String): RouteDecisionUi? {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return null
        if (obj.has("active") && !obj.optBoolean("active", false)) return null
        val decObj = obj.optJSONObject("decision") ?: obj
        if (!decObj.has("action") && !decObj.has("outbound")) return null
        return parseRouteDecision(decObj.toString()).copy(policySource = "active")
    }

    fun serializeRoutingPreviewDraft(cfg: RoutingConfigUi): String {
        val base = serializeRoutingConfigObject(cfg)
        return JSONObject().apply {
            put("routing_rules", base.optJSONArray("rules") ?: JSONArray())
            put("default_route_action", cfg.defaultAction.ifEmpty { "proxy" })
        }.toString()
    }

    fun serializeProfileRuleSetLink(link: ProfileRuleSetLinkUi): String = JSONObject().apply {
        put("rule_set_id", link.ruleSetId)
        put("enabled", link.enabled)
        if (link.action.isNotBlank()) put("action", link.action)
        if (link.serverId.isNotBlank()) put("server_id", link.serverId)
        if (link.serverName.isNotBlank()) put("server_name", link.serverName)
    }.toString()

    fun parseRuleSets(jsonText: String): List<RuleSetUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<RuleSetUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            parseRuleSetObject(obj)?.let { out.add(it) }
        }
        return out
    }

    fun parseRoutingPresets(jsonText: String): List<RoutingPresetUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<RoutingPresetUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            val id = obj.optString("id")
            if (id.isEmpty()) continue
            out.add(
                RoutingPresetUi(
                    id = id,
                    nameEn = Formatters.sanitizeText(obj.optString("name_en")),
                    nameRu = Formatters.sanitizeText(obj.optString("name_ru")),
                    descriptionEn = Formatters.sanitizeText(obj.optString("description_en")),
                    descriptionRu = Formatters.sanitizeText(obj.optString("description_ru")),
                    defaultRouteAction = obj.optString("default_route_action", "proxy").ifEmpty { "proxy" },
                    ruleSetIds = readStringList(obj.optJSONArray("rule_set_ids")),
                )
            )
        }
        return out
    }

    private fun parseRuleSetObject(obj: JSONObject): RuleSetUi? {
        val id = obj.optString("id")
        val name = Formatters.sanitizeText(obj.optString("name"))
        if (id.isEmpty() && name.isEmpty()) return null
        val remoteUrls = readStringList(obj.optJSONArray("remote_urls")).map { Formatters.sanitizeText(it) }
        val primaryUrl = Formatters.sanitizeText(obj.optString("remote_url")).ifEmpty {
            remoteUrls.firstOrNull().orEmpty()
        }
        return RuleSetUi(
            id = id,
            name = name,
            description = Formatters.sanitizeText(obj.optString("description")),
            builtIn = obj.optBoolean("built_in", false),
            enabled = if (obj.has("enabled")) obj.optBoolean("enabled", true) else true,
            defaultAction = obj.optString("default_action"),
            attachmentStatus = obj.optString("attachment_status", "not_attached").ifEmpty { "not_attached" },
            domains = readStringList(obj.optJSONArray("domains")),
            domainSuffixes = readStringList(obj.optJSONArray("domain_suffixes")),
            domainKeywords = readStringList(obj.optJSONArray("domain_keywords")),
            cidrs = readStringList(obj.optJSONArray("cidrs")),
            apps = readStringList(obj.optJSONArray("apps")),
            usedByProfiles = readStringList(obj.optJSONArray("used_by_profiles")).map { Formatters.sanitizeText(it) },
            remoteUrl = primaryUrl,
            remoteUrls = remoteUrls,
            coverageSummary = Formatters.sanitizeText(obj.optString("coverage_summary")),
            coverageSummaryEn = Formatters.sanitizeText(obj.optString("coverage_summary_en")),
            coverageSummaryRu = Formatters.sanitizeText(obj.optString("coverage_summary_ru")),
            sourceVersion = Formatters.sanitizeText(obj.optString("source_version")),
            sourceLicense = Formatters.sanitizeText(obj.optString("source_license")),
            lastFetchedAt = obj.optString("last_fetched_at"),
            lastError = Formatters.sanitizeText(obj.optString("last_error")),
            sizeBytes = obj.optLong("size_bytes", 0L),
            migrationHint = obj.optString("migration_hint"),
        )
    }

    fun serializeRuleSet(rs: RuleSetUi): String {
        return JSONObject().apply {
            put("id", rs.id)
            put("name", rs.name.trim())
            put("description", rs.description.trim())
            put("enabled", rs.enabled)
            if (rs.defaultAction.isNotBlank()) put("default_action", rs.defaultAction)
            put("domains", JSONArray(rs.domains))
            put("domain_suffixes", JSONArray(rs.domainSuffixes))
            put("domain_keywords", JSONArray(rs.domainKeywords))
            put("cidrs", JSONArray(rs.cidrs))
            put("apps", JSONArray(rs.apps))
            if (rs.remoteUrl.isNotBlank()) put("remote_url", rs.remoteUrl.trim())
            if (rs.remoteUrls.isNotEmpty()) put("remote_urls", JSONArray(rs.remoteUrls))
            if (rs.sourceVersion.isNotBlank()) put("source_version", rs.sourceVersion.trim())
            if (rs.sourceLicense.isNotBlank()) put("source_license", rs.sourceLicense.trim())
        }.toString()
    }

    fun parseRemoteRuleSetPreview(jsonText: String): RemoteRuleSetPreviewUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return RemoteRuleSetPreviewUi(ok = false, error = "Invalid remote rule set preview")
        val rs = obj.optJSONObject("rule_set")?.let { parseRuleSetObject(it) }
        return RemoteRuleSetPreviewUi(
            ok = obj.optBoolean("ok", false),
            ruleSetId = obj.optString("rule_set_id"),
            addedCount = obj.optInt("added_count", 0),
            removedCount = obj.optInt("removed_count", 0),
            unchangedCount = obj.optInt("unchanged_count", 0),
            totalCount = obj.optInt("total_count", 0),
            sourceVersion = Formatters.sanitizeText(obj.optString("source_version")),
            sourceLicense = Formatters.sanitizeText(obj.optString("source_license")),
            previewRuleSet = rs,
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseRuleSetOpResult(jsonText: String): RuleSetOpResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return RuleSetOpResult(ok = false, error = "Invalid rule set response")
        val rs = obj.optJSONObject("rule_set")?.let { parseRuleSetObject(it) }
        return RuleSetOpResult(
            ok = obj.optBoolean("ok", false),
            ruleSet = rs,
            affectedProfiles = readStringList(obj.optJSONArray("affected_profiles")).map { Formatters.sanitizeText(it) },
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseRoutingConfig(obj: JSONObject): RoutingConfigUi {
        val rulesArr = obj.optJSONArray("rules")
        val rules = buildList {
            if (rulesArr != null) {
                for (i in 0 until rulesArr.length()) {
                    val r = rulesArr.optJSONObject(i) ?: continue
                    add(
                        RouteRuleUi(
                            id = r.optString("id"),
                            name = Formatters.sanitizeText(r.optString("name")),
                            enabled = if (r.has("enabled")) r.optBoolean("enabled", true) else true,
                            strict = r.optBoolean("strict", false),
                            serverId = r.optString("server_id"),
                            comment = Formatters.sanitizeText(r.optString("comment").ifEmpty { r.optString("name") }),
                            network = r.optString("network"),
                            domains = readStringList(r.optJSONArray("domains")),
                            domainSuffixes = readStringList(r.optJSONArray("domain_suffixes")),
                            domainKeywords = readStringList(r.optJSONArray("domain_keywords")),
                            cidrs = readStringList(r.optJSONArray("cidrs")),
                            ruleSets = readStringList(r.optJSONArray("rule_sets")),
                            apps = readStringList(r.optJSONArray("apps")),
                            action = r.optString("action", "proxy").ifEmpty { "proxy" },
                        )
                    )
                }
            }
        }
        val setsArr = obj.optJSONArray("rule_sets")
        val sets = buildList {
            if (setsArr != null) {
                for (i in 0 until setsArr.length()) {
                    setsArr.optJSONObject(i)?.let { parseRuleSetObject(it) }?.let { add(it) }
                }
            }
        }
        return RoutingConfigUi(
            rules = rules,
            ruleSets = sets,
            defaultAction = obj.optString("default_action", "proxy").ifEmpty { "proxy" },
        )
    }

    fun serializeRoutingConfig(cfg: RoutingConfigUi, expectedRevision: Long = 0L): String =
        serializeRoutingConfigObject(cfg, expectedRevision).toString()

    private fun serializeRoutingConfigObject(cfg: RoutingConfigUi, expectedRevision: Long = 0L): JSONObject {
        val rulesArr = JSONArray()
        for (r in cfg.rules) {
            rulesArr.put(
                JSONObject().apply {
                    if (r.id.isNotEmpty()) put("id", r.id)
                    if (r.name.isNotEmpty()) put("name", r.name)
                    put("enabled", r.enabled)
                    if (r.strict) put("strict", true)
                    if (r.serverId.isNotEmpty()) put("server_id", r.serverId)
                    if (r.comment.isNotEmpty()) put("comment", r.comment)
                    if (r.network.isNotEmpty()) put("network", r.network)
                    if (r.domains.isNotEmpty()) put("domains", JSONArray(r.domains))
                    if (r.domainSuffixes.isNotEmpty()) put("domain_suffixes", JSONArray(r.domainSuffixes))
                    if (r.domainKeywords.isNotEmpty()) put("domain_keywords", JSONArray(r.domainKeywords))
                    if (r.cidrs.isNotEmpty()) put("cidrs", JSONArray(r.cidrs))
                    if (r.ruleSets.isNotEmpty()) put("rule_sets", JSONArray(r.ruleSets))
                    if (r.apps.isNotEmpty()) put("apps", JSONArray(r.apps))
                    put("action", r.action.ifEmpty { "proxy" })
                }
            )
        }
        return JSONObject().apply {
            put("rules", rulesArr)
            put("default_action", cfg.defaultAction.ifEmpty { "proxy" })
            if (expectedRevision > 0L) put("expected_revision", expectedRevision)
        }
    }

    fun parseRouteDecision(jsonText: String): RouteDecisionUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return RouteDecisionUi()
        return RouteDecisionUi(
            action = obj.optString("action", "proxy"),
            outbound = Formatters.sanitizeText(obj.optString("outbound", "proxy")),
            ruleId = obj.optString("rule_id"),
            rule = Formatters.sanitizeText(obj.optString("rule")),
            ruleSet = Formatters.sanitizeText(obj.optString("rule_set")),
            reason = Formatters.sanitizeText(obj.optString("reason")),
            matched = obj.optBoolean("matched", false),
            policySource = obj.optString("policy_source", "draft").ifEmpty { "draft" },
            insufficientData = obj.optBoolean("insufficient_data", false),
            explanationEn = Formatters.sanitizeText(obj.optString("explanation_en")),
            explanationRu = Formatters.sanitizeText(obj.optString("explanation_ru")),
        )
    }

    fun parseEvent(jsonText: String): LifecycleEventUi? {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return null
        val version = obj.optInt("version", 0)
        if (version != 1) return null
        return LifecycleEventUi(
            version = version,
            session = obj.optLong("session", 0L),
            state = SessionState.fromWire(obj.optString("state")),
            server = ServerHealth.fromWire(obj.optString("server")),
            error = Formatters.sanitizeText(obj.optString("error")),
            killSwitchActive = obj.optBoolean("kill_switch_active", false),
            notice = Formatters.sanitizeText(obj.optString("notice")),
        )
    }

    fun parseProbe(jsonText: String): ProbeResultUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return ProbeResultUi(0, "", false, 0L, "Invalid probe response")
        return ProbeResultUi(
            serverIndex = obj.optInt("server_index", 0),
            serverName = Formatters.sanitizeText(obj.optString("server_name")),
            reachable = obj.optBoolean("reachable", false),
            latencyMs = obj.optLong("latency_ms", 0L),
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseDiagnose(jsonText: String): DiagnoseResultUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return DiagnoseResultUi(0, "", false, 0L, 0.0, "", "Invalid diagnose response")
        val err = Formatters.sanitizeText(obj.optString("error"))
        val cancelled = err.lowercase().contains("cancel")
        val throughput = obj.optDouble("throughput_mib_s", 0.0)
            .takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
        return DiagnoseResultUi(
            serverIndex = obj.optInt("server_index", 0),
            serverName = Formatters.sanitizeText(obj.optString("server_name")),
            connected = obj.optBoolean("connected", false),
            handshakeMs = obj.optLong("handshake_ms", 0L).coerceAtLeast(0L),
            throughputMibS = throughput,
            report = Formatters.sanitizeText(obj.optString("report")),
            error = err,
            cancelled = cancelled,
            cut = obj.optBoolean("cut", false),
            cutDownload = obj.optLong("cut_download", 0L).coerceAtLeast(0L),
            cutUpload = obj.optLong("cut_upload", 0L).coerceAtLeast(0L),
            udpDirect = obj.optBoolean("udp_direct", false),
            udpAnswered = obj.optInt("udp_answered", 0).coerceAtLeast(0),
            udpSent = obj.optInt("udp_sent", 0).coerceAtLeast(0),
            udpRttMs = (obj.optLong("udp_rtt_ns", 0L) / 1_000_000L).coerceAtLeast(0L),
        )
    }

    fun parseSettings(jsonText: String): SettingsUi {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull() ?: return SettingsUi()
        return parseSettingsObject(obj)
    }

    /**
     * The UI can use placeholders on a failed read. A new VpnService.Builder must
     * not silently turn an unreadable saved allow/exclude list into "all apps".
     * The local bridge migrates the former shared mode, then serializes both modes.
     * Keep an independently readable Kill Switch preference even if the scope is bad.
     */
    internal data class VpnStartSettings(val settings: SettingsUi?, val killSwitch: Boolean?)

    internal fun parseVpnStartSettings(jsonText: String): VpnStartSettings {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
        val killSwitch = obj?.opt("kill_switch") as? Boolean
        val split = obj?.optJSONObject("split_tunnel")
        val mode = (split?.opt("mode") as? String)?.trim()?.lowercase()
        val domainMode = (split?.opt("domain_mode") as? String)?.trim()?.lowercase()
        if (obj == null || killSwitch == null || split == null ||
            mode !in setOf("disabled", "off", "include", "only", "exclude", "bypass") ||
            domainMode !in setOf("disabled", "include", "exclude")
        ) return VpnStartSettings(null, killSwitch)
        // Lists are omitted when empty. Wrong types and empty entries are not
        // evidence of an empty installed list, particularly in EXCLUDE mode.
        for (key in listOf("apps", "domains", "cidrs")) {
            if (!split.has(key)) continue
            val entries = split.optJSONArray(key) ?: return VpnStartSettings(null, killSwitch)
            if ((0 until entries.length()).any { (entries.opt(it) as? String).isNullOrBlank() }) {
                return VpnStartSettings(null, killSwitch)
            }
        }
        return VpnStartSettings(parseSettingsObject(obj), killSwitch)
    }

    private fun parseSettingsObject(obj: JSONObject): SettingsUi {
        val splitObj = obj.optJSONObject("split_tunnel")
        val split = if (splitObj != null) {
            SplitTunnelUi(
                mode = SplitTunnelMode.fromWire(splitObj.optString("mode")),
                domainMode = SplitTunnelMode.fromWire(splitObj.optString("domain_mode")),
                domains = readStringList(splitObj.optJSONArray("domains")),
                cidrs = readStringList(splitObj.optJSONArray("cidrs")),
                apps = readStringList(splitObj.optJSONArray("apps")),
            )
        } else {
            SplitTunnelUi()
        }
        val workspaceObj = obj.optJSONObject("workspace")
        val wideSplit = when {
            obj.has("wide_split_panels") -> obj.optBoolean("wide_split_panels", true)
            workspaceObj != null && workspaceObj.has("compact_sidebar") -> !workspaceObj.optBoolean("compact_sidebar", false)
            else -> true
        }
        return SettingsUi(
            selectedProfileId = obj.optString("selected_profile_id"),
            startOnBoot = obj.optBoolean("autostart", false),
            autoConnect = obj.optBoolean("auto_connect", false),
            killSwitch = obj.optBoolean("kill_switch", false),
            mtu = MtuRules.sanitize(obj.optInt("mtu", MtuRules.DEFAULT)),
            language = BootPreferences.normalizeLanguageCode(obj.optString("language", "auto")),
            theme = BootPreferences.normalizeTheme(obj.optString("theme", "dark")),
            splitTunnel = split,
            autoUpdateCheck = obj.optBoolean("auto_update_check", true),
            updateRepo = obj.optString("update_repo", "dracula-q/protoM-client").ifEmpty { "dracula-q/protoM-client" },
            updateEndpoint = obj.optString("update_endpoint"),
            skippedVersion = obj.optString("skipped_version"),
            wideSplitPanels = wideSplit,
            ruleSetMirror = normalizeMirror(obj.optString("rule_set_mirror", "direct")),
        )
    }

    fun normalizeMirror(raw: String?): String = when (raw?.trim()?.lowercase()) {
        "jsdelivr_fastly", "fastly" -> "jsdelivr_fastly"
        "jsdelivr_cf", "cf", "cloudflare" -> "jsdelivr_cf"
        else -> "direct"
    }

    fun serializeSplitTunnel(splitTunnel: SplitTunnelUi): String {
        return JSONObject().apply {
            put("mode", splitTunnel.mode.wireValue)
            put("domain_mode", splitTunnel.domainMode.wireValue)
            put("domains", JSONArray(splitTunnel.domains.map { it.trim() }.filter { it.isNotEmpty() }))
            put("cidrs", JSONArray(splitTunnel.cidrs.map { it.trim() }.filter { it.isNotEmpty() }))
            put("apps", JSONArray(splitTunnel.apps.map { it.trim() }.filter { it.isNotEmpty() }))
        }.toString()
    }

    fun parseSubscriptions(jsonText: String): List<SubscriptionUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<SubscriptionUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            parseSubscriptionObject(obj)?.let { out.add(it) }
        }
        return out
    }

    fun parseSubscriptionOpResult(jsonText: String): SubscriptionOpResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return SubscriptionOpResult(ok = false, error = "Invalid subscription response")
        val sub = obj.optJSONObject("subscription")?.let { parseSubscriptionObject(it) }
        val syncObj = obj.optJSONObject("sync")
        val sync = if (syncObj != null) {
            SubscriptionSyncSummary(
                added = syncObj.optInt("added", 0),
                updated = syncObj.optInt("updated", 0),
                changed = syncObj.optInt("changed", 0),
                removed = syncObj.optInt("removed", 0),
                total = syncObj.optInt("total", 0),
                profileIds = readStringList(syncObj.optJSONArray("profile_ids")),
                addedNames = readStringList(syncObj.optJSONArray("added_names")).map { Formatters.sanitizeText(it) },
                updatedNames = readStringList(syncObj.optJSONArray("updated_names")).map { Formatters.sanitizeText(it) },
                removedNames = readStringList(syncObj.optJSONArray("removed_names")).map { Formatters.sanitizeText(it) },
            )
        } else {
            null
        }
        return SubscriptionOpResult(
            ok = obj.optBoolean("ok", false),
            subscription = sub,
            sync = sync,
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseUpdateCheckResult(jsonText: String): UpdateCheckCallResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return UpdateCheckCallResult(ok = false, error = "Invalid update response")
        val relObj = obj.optJSONObject("release")
        val release = if (relObj != null) {
            ReleaseInfoUi(
                updateAvailable = relObj.optBoolean("update_available", false),
                currentVersion = relObj.optString("current_version"),
                version = relObj.optString("version"),
                releaseNotes = relObj.optString("release_notes"),
                publishedAt = relObj.optString("published_at"),
                assetName = relObj.optString("asset_name"),
                assetUrl = relObj.optString("asset_url"),
                assetSize = relObj.optLong("asset_size", 0L),
                checksumsUrl = relObj.optString("checksums_url"),
                htmlUrl = relObj.optString("html_url"),
                rawJson = relObj.toString(),
            )
        } else {
            null
        }
        return UpdateCheckCallResult(
            ok = obj.optBoolean("ok", false),
            release = release,
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseUpdateDownloadResult(jsonText: String): UpdateDownloadCallResult {
        val obj = runCatching { JSONObject(jsonText) }.getOrNull()
            ?: return UpdateDownloadCallResult(ok = false, error = "Invalid download response")
        return UpdateDownloadCallResult(
            ok = obj.optBoolean("ok", false),
            path = obj.optString("path"),
            error = Formatters.sanitizeText(obj.optString("error")),
        )
    }

    fun parseTrafficHistory(jsonText: String): List<TrafficSampleUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<TrafficSampleUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            val ts = obj.optLong("timestamp_ms", 0L)
            val tx = obj.optDouble("tx_bps", 0.0).takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
            val rx = obj.optDouble("rx_bps", 0.0).takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
            val streams = obj.optInt("active_streams", 0).coerceAtLeast(0)
            val srvObj = obj.optJSONObject("servers")
            val perRx = LinkedHashMap<String, Double>()
            val perTx = LinkedHashMap<String, Double>()
            if (srvObj != null) {
                val keys = srvObj.keys()
                while (keys.hasNext()) {
                    val k = keys.next()
                    val s = srvObj.optJSONObject(k) ?: continue
                    val cleanName = Formatters.sanitizeText(k)
                    if (cleanName.isNotEmpty()) {
                        perRx[cleanName] = s.optDouble("rx_bps", 0.0).takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
                        perTx[cleanName] = s.optDouble("tx_bps", 0.0).takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
                    }
                }
            }
            out.add(
                TrafficSampleUi(
                    timestampMs = ts,
                    txBps = tx,
                    rxBps = rx,
                    activeStreams = streams,
                    perServerRxBps = perRx,
                    perServerTxBps = perTx,
                )
            )
        }
        return out
    }

    fun parseLogs(jsonText: String): List<LogEntryUi> {
        val arr = runCatching { JSONArray(jsonText) }.getOrNull() ?: return emptyList()
        val out = ArrayList<LogEntryUi>(arr.length())
        for (i in 0 until arr.length()) {
            val obj = arr.optJSONObject(i) ?: continue
            out.add(
                LogEntryUi(
                    seq = obj.optLong("seq", 0L),
                    time = obj.optString("time"),
                    level = obj.optString("level", "info").ifEmpty { "info" },
                    component = Formatters.sanitizeText(obj.optString("component")),
                    message = Formatters.sanitizeText(obj.optString("message")),
                )
            )
        }
        return out
    }

    private fun parseSubscriptionObject(obj: JSONObject): SubscriptionUi? {
        val id = obj.optString("id")
        if (id.isEmpty()) return null
        val rawLastUpdated = obj.optString("last_updated")
        val cleanLastUpdated = if (rawLastUpdated.startsWith("0001-01-01")) "" else rawLastUpdated
        return SubscriptionUi(
            id = id,
            name = Formatters.sanitizeText(obj.optString("name")),
            url = Formatters.sanitizeText(obj.optString("url")),
            autoUpdate = obj.optBoolean("auto_update", true),
            intervalHours = obj.optInt("interval_hours", 24),
            lastUpdated = cleanLastUpdated,
            lastError = Formatters.sanitizeText(obj.optString("last_error")),
            uploadBytes = obj.optLong("upload", 0L),
            downloadBytes = obj.optLong("download", 0L),
            totalBytes = obj.optLong("total", 0L),
            expireUnix = obj.optLong("expire", 0L),
        )
    }

    private fun readStringList(arr: JSONArray?): List<String> {
        if (arr == null) return emptyList()
        val out = ArrayList<String>(arr.length())
        for (i in 0 until arr.length()) {
            val s = arr.optString(i).trim()
            if (s.isNotEmpty()) out.add(s)
        }
        return out
    }
}

class MobileControllerGateway(
    private val controllerProvider: () -> Controller?,
    private val retryStorageFn: () -> Boolean,
) : ControllerGateway {

    private fun ctrl(): Controller =
        controllerProvider() ?: throw IllegalStateException("Controller unavailable")

    override fun listProfiles(): List<ProfileMetaUi> =
        MobileJsonParser.parseProfiles(ctrl().listProfiles())

    override fun validateProfile(raw: ByteArray, allowExternal: Boolean): ValidationResultUi =
        MobileJsonParser.parseValidation(ctrl().validateProfileWithOptions(raw, allowExternal))

    override fun importProfile(name: String, raw: ByteArray, allowExternal: Boolean): ImportCallResult =
        MobileJsonParser.parseImportResult(ctrl().importProfileWithOptions(name, raw, allowExternal))

    override fun renameProfile(id: String, newName: String) {
        ctrl().renameProfile(id, newName)
    }

    override fun deleteProfile(id: String) {
        ctrl().deleteProfile(id)
    }

    override fun snapshot(): SnapshotUi =
        MobileJsonParser.parseSnapshot(ctrl().snapshotJSON())

    override fun probe(profileId: String, serverIndex: Int): ProbeResultUi =
        MobileJsonParser.parseProbe(ctrl().probe(profileId, serverIndex))

    override fun diagnose(
        profileId: String,
        serverIndex: Int,
        onProgress: (step: Int, total: Int, label: String) -> Unit,
    ): DiagnoseResultUi {
        val listener = ProgressListener { step, total, label ->
            onProgress(step, total, Formatters.sanitizeText(label))
        }
        return MobileJsonParser.parseDiagnose(ctrl().diagnoseWithProgress(profileId, serverIndex, listener))
    }

    override fun cancelDiagnose() {
        controllerProvider()?.cancelDiagnose()
    }

    override fun inMemoryOnly(): Boolean = controllerProvider()?.inMemoryOnly() ?: true

    override fun storageMode(): String = controllerProvider()?.storageMode() ?: "memory"

    override fun retrySecureStorage(): Boolean = retryStorageFn()

    override fun version(): String = runCatching { mobile.Mobile.version() }.getOrDefault("1.0.0")

    override fun getSettings(): SettingsUi =
        MobileJsonParser.parseSettings(ctrl().getSettingsJSON())

    override fun readSplitTunnelForEdit(): SplitTunnelUi = checkNotNull(
        MobileJsonParser.parseVpnStartSettings(ctrl().getSettingsJSON()).settings,
    ) { "Cannot read the saved split tunnel settings" }.splitTunnel

    override fun updateSettingsPatch(patchJson: String) {
        ctrl().updateSettingsJSON(patchJson)
    }

    override fun setSelectedProfile(profileId: String) {
        ctrl().setSelectedProfile(profileId)
    }

    override fun setSplitTunnel(splitTunnel: SplitTunnelUi) {
        ctrl().setSplitTunnelJSON(MobileJsonParser.serializeSplitTunnel(splitTunnel))
    }

    override fun setKillSwitch(enabled: Boolean) {
        ctrl().setKillSwitch(enabled)
    }

    override fun disengageKillSwitch() {
        ctrl().disengageKillSwitch()
    }

    override fun listSubscriptions(): List<SubscriptionUi> =
        MobileJsonParser.parseSubscriptions(ctrl().listSubscriptionsJSON())

    override fun addSubscription(
        name: String,
        rawUrl: String,
        autoUpdate: Boolean,
        intervalHours: Int,
    ): SubscriptionOpResult =
        MobileJsonParser.parseSubscriptionOpResult(
            ctrl().addSubscriptionJSON(name, rawUrl, autoUpdate, intervalHours.toLong())
        )

    override fun updateSubscription(id: String): SubscriptionOpResult =
        MobileJsonParser.parseSubscriptionOpResult(ctrl().updateSubscriptionJSON(id))

    override fun updateAllSubscriptions(): SubscriptionOpResult =
        MobileJsonParser.parseSubscriptionOpResult(ctrl().updateAllSubscriptionsJSON())

    override fun setSubscriptionAutoUpdate(id: String, enabled: Boolean) {
        ctrl().setSubscriptionAutoUpdate(id, enabled)
    }

    override fun removeSubscription(id: String, deleteProfiles: Boolean) {
        ctrl().removeSubscription(id, deleteProfiles)
    }

    override fun checkForUpdate(currentVersion: String): UpdateCheckCallResult =
        MobileJsonParser.parseUpdateCheckResult(ctrl().checkForUpdateJSON(currentVersion))

    override fun downloadUpdate(releaseJson: String, destDir: String): UpdateDownloadCallResult =
        MobileJsonParser.parseUpdateDownloadResult(ctrl().downloadUpdateJSON(releaseJson, destDir))

    override fun notifyPowerResume() {
        controllerProvider()?.notifyPowerResume()
    }

    override fun getTrafficHistory(): List<TrafficSampleUi> =
        MobileJsonParser.parseTrafficHistory(ctrl().getTrafficHistoryJSON())

    override fun getTrafficHistoryWindow(windowSeconds: Int): List<TrafficSampleUi> {
        if (windowSeconds <= 0 || windowSeconds >= TelemetryRefreshPolicy.FULL_HISTORY_SECONDS) {
            return getTrafficHistory()
        }
        return MobileJsonParser.parseTrafficHistory(ctrl().getTrafficHistoryWindowJSON(windowSeconds))
    }

    override fun getTrafficHistoryForServer(serverName: String): List<TrafficSampleUi> =
        MobileJsonParser.parseTrafficHistory(ctrl().getTrafficHistoryForServerJSON(serverName))

    override fun getConnections(): ConnectionsSnapshotUi =
        MobileJsonParser.parseConnections(ctrl().connectionsJSON())

    override fun clearClosedConnections() {
        controllerProvider()?.clearClosedConnections()
    }

    override fun getLogs(level: String, query: String): List<LogEntryUi> =
        MobileJsonParser.parseLogs(ctrl().getLogsJSON(level, query))

    override fun clearLogs() {
        ctrl().clearLogs()
    }

    override fun exportDiagnosticBundle(diagText: String): String =
        ctrl().exportDiagnosticBundleJSON(diagText)

    override fun listServers(): List<ServerLibraryItemUi> =
        MobileJsonParser.parseServersLibrary(ctrl().listServersJSON())

    override fun renameServer(serverId: String, newName: String) {
        ctrl().renameServer(serverId, newName)
    }

    override fun duplicateServer(serverId: String, newName: String): ServerOpResult =
        MobileJsonParser.parseServerOpResult(ctrl().duplicateServerJSON(serverId, newName))

    override fun deleteServer(serverId: String, replacementServerId: String, forceUnlink: Boolean): ServerDeleteResult =
        MobileJsonParser.parseServerDeleteResult(ctrl().deleteServerJSON(serverId, replacementServerId, forceUnlink))

    override fun probeServer(serverId: String): ProbeResultUi =
        MobileJsonParser.parseProbe(ctrl().probeServerJSON(serverId))

    override fun getProfileDetail(profileId: String): ProfileDetailUi? =
        MobileJsonParser.parseProfileDetail(ctrl().getProfileDetailJSON(profileId))

    override fun saveProfileDetail(detail: ProfileDetailUi): ProfileSaveResult =
        MobileJsonParser.parseProfileSaveResult(
            ctrl().saveProfileDetailJSON(MobileJsonParser.serializeProfileDetail(detail))
        )

    override fun duplicateProfile(profileId: String, newName: String): ProfileSaveResult =
        MobileJsonParser.parseProfileSaveResult(ctrl().duplicateProfileJSON(profileId, newName))

    override fun listRuleSets(): List<RuleSetUi> =
        MobileJsonParser.parseRuleSets(ctrl().listRuleSetsJSON())

    override fun listRuleSetsForProfile(profileId: String): List<RuleSetUi> =
        MobileJsonParser.parseRuleSets(ctrl().listRuleSetsForProfileJSON(profileId))

    override fun listRoutingPresets(): List<RoutingPresetUi> =
        MobileJsonParser.parseRoutingPresets(ctrl().listRoutingPresetsJSON())

    override fun applyRoutingPreset(profileId: String, presetId: String): ProfileSaveResult =
        MobileJsonParser.parseProfileSaveResult(ctrl().applyRoutingPreset(profileId, presetId))

    override fun attachRuleSetToProfile(profileId: String, ruleSetId: String, attach: Boolean): RuleSetOpResult =
        MobileJsonParser.parseRuleSetOpResult(ctrl().attachRuleSetToProfile(profileId, ruleSetId, attach))

    override fun setRuleSetEnabled(ruleSetId: String, enabled: Boolean): RuleSetOpResult =
        MobileJsonParser.parseRuleSetOpResult(ctrl().setRuleSetEnabled(ruleSetId, enabled))

    override fun getRuleSetMirror(): String =
        MobileJsonParser.normalizeMirror(ctrl().getRuleSetMirror())

    override fun setRuleSetMirror(mirror: String) {
        ctrl().setRuleSetMirror(mirror)
    }

    override fun parseRuleSetPayload(raw: ByteArray): String =
        ctrl().parseRuleSetPayloadText(raw)

    override fun saveRuleSet(ruleSet: RuleSetUi): RuleSetOpResult =
        MobileJsonParser.parseRuleSetOpResult(ctrl().saveRuleSetJSON(MobileJsonParser.serializeRuleSet(ruleSet)))

    override fun deleteRuleSet(id: String): RuleSetOpResult =
        MobileJsonParser.parseRuleSetOpResult(ctrl().deleteRuleSetJSON(id))

    override fun previewRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RemoteRuleSetPreviewUi =
        MobileJsonParser.parseRemoteRuleSetPreview(ctrl().previewRemoteRuleSetUpdateJSON(ruleSetId, remoteUrl))

    override fun applyRemoteRuleSetUpdate(ruleSetId: String, remoteUrl: String): RuleSetOpResult =
        MobileJsonParser.parseRuleSetOpResult(ctrl().applyRemoteRuleSetUpdateJSON(ruleSetId, remoteUrl))

    override fun setProfileRouting(profileId: String, routing: RoutingConfigUi, expectedRevision: Long) {
        ctrl().setProfileRoutingJSON(profileId, MobileJsonParser.serializeRoutingConfig(routing, expectedRevision))
    }

    override fun evaluateRoute(profileId: String, network: String, host: String, app: String): RouteDecisionUi =
        MobileJsonParser.parseRouteDecision(ctrl().evaluateRouteJSON(profileId, network, host, app))

    override fun evaluateDraftRoute(
        profileId: String,
        routing: RoutingConfigUi,
        network: String,
        host: String,
        app: String,
    ): RouteDecisionUi =
        MobileJsonParser.parseRouteDecision(
            ctrl().evaluateDraftRouteJSON(profileId, MobileJsonParser.serializeRoutingConfig(routing), network, host, app)
        )

    override fun searchRoutingCatalog(query: String): List<RoutingCatalogEntryUi> {
        val raw = invokeOptionalMobileString(
            "searchRoutingCatalogJSON",
            arrayOf(String::class.java),
            arrayOf(query),
        ) ?: return emptyList()
        return MobileJsonParser.parseRoutingCatalog(raw)
    }

    override fun applyRoutingLayer(
        profileId: String,
        presetId: String,
        matchesOnly: Boolean,
        catchAllChoice: String,
        keepExistingLayers: Boolean,
        expectedRevision: Long,
    ): ProfileSaveResult {
        val opts = JSONObject().apply {
            put("matches_only", matchesOnly)
            if (catchAllChoice.isNotBlank()) put("catch_all_choice", catchAllChoice)
            put("keep_existing_layers", keepExistingLayers)
            if (expectedRevision > 0L) put("expected_revision", expectedRevision)
        }.toString()
        val raw = invokeOptionalMobileString(
            "applyRoutingLayerJSON",
            arrayOf(String::class.java, String::class.java, String::class.java),
            arrayOf(profileId, presetId, opts),
        )
        return if (raw != null) MobileJsonParser.parseProfileSaveResult(raw)
        else applyRoutingPreset(profileId, presetId)
    }

    override fun setRoutingLayerEnabled(profileId: String, layerId: String, enabled: Boolean): ProfileSaveResult {
        val raw = invokeOptionalMobileString(
            "setRoutingLayerEnabledJSON",
            arrayOf(String::class.java, String::class.java, Boolean::class.javaPrimitiveType!!),
            arrayOf(profileId, layerId, enabled),
        ) ?: return ProfileSaveResult(ok = false, error = "Unsupported")
        return MobileJsonParser.parseProfileSaveResult(raw)
    }

    override fun removeRoutingLayer(profileId: String, layerId: String): ProfileSaveResult {
        val raw = invokeOptionalMobileString(
            "removeRoutingLayerJSON",
            arrayOf(String::class.java, String::class.java),
            arrayOf(profileId, layerId),
        ) ?: return ProfileSaveResult(ok = false, error = "Unsupported")
        return MobileJsonParser.parseProfileSaveResult(raw)
    }

    override fun setProfileRuleSetLink(profileId: String, link: ProfileRuleSetLinkUi): ProfileSaveResult {
        val raw = invokeOptionalMobileString(
            "setProfileRuleSetLinkJSON",
            arrayOf(String::class.java, String::class.java),
            arrayOf(profileId, MobileJsonParser.serializeProfileRuleSetLink(link)),
        )
        if (raw != null) return MobileJsonParser.parseProfileSaveResult(raw)
        val fallback = attachRuleSetToProfile(profileId, link.ruleSetId, link.enabled)
        return ProfileSaveResult(ok = fallback.ok, error = fallback.error)
    }

    override fun previewProfileRoutingChanges(profileId: String, routing: RoutingConfigUi): RoutingPolicyPreviewUi {
        val raw = invokeOptionalMobileString(
            "previewProfileRoutingChangesJSON",
            arrayOf(String::class.java, String::class.java),
            arrayOf(profileId, MobileJsonParser.serializeRoutingPreviewDraft(routing)),
        ) ?: return RoutingPolicyPreviewUi(effectiveCatchAll = routing.defaultAction.ifEmpty { "proxy" })
        return MobileJsonParser.parseRoutingPolicyPreview(raw)
    }

    override fun evaluateActiveRoute(network: String, host: String, app: String): RouteDecisionUi? {
        val raw = invokeOptionalMobileString(
            "evaluateActiveRouteJSON",
            arrayOf(String::class.java, String::class.java, String::class.java),
            arrayOf(network, host, app),
        ) ?: return null
        return MobileJsonParser.parseActiveRouteDecision(raw)
    }

    override fun reloadActiveRouting(): RoutingReloadCallResult {
        val raw = invokeOptionalMobileString("reloadActiveRoutingJSON", emptyArray(), emptyArray())
            ?: return RoutingReloadCallResult(ok = false, status = RoutingApplyStatus.PENDING_APPLY)
        return MobileJsonParser.parseRoutingReloadResult(raw)
    }

    override fun migrateLegacyAntiZapret(target: String): RuleSetOpResult {
        val raw = invokeOptionalMobileString(
            "migrateLegacyAntiZapretJSON",
            arrayOf(String::class.java),
            arrayOf(target),
        ) ?: return RuleSetOpResult(ok = false, error = "Unsupported")
        return MobileJsonParser.parseRuleSetOpResult(raw)
    }

    override fun duplicateRuleSetForEdit(ruleSetId: String, newName: String): RuleSetOpResult {
        val raw = invokeOptionalMobileString(
            "duplicateRuleSetJSON",
            arrayOf(String::class.java, String::class.java),
            arrayOf(ruleSetId, newName),
        ) ?: return RuleSetOpResult(ok = false, error = "Unsupported")
        return MobileJsonParser.parseRuleSetOpResult(raw)
    }

    private fun invokeOptionalMobileString(
        methodName: String,
        paramTypes: Array<Class<*>>,
        args: Array<Any?>,
    ): String? {
        val c = ctrl()
        val m = runCatching { c.javaClass.getMethod(methodName, *paramTypes) }.getOrNull() ?: return null
        return try {
            m.invoke(c, *args) as? String
        } catch (ite: java.lang.reflect.InvocationTargetException) {
            throw (ite.targetException ?: ite)
        }
    }

    override fun previewImportSyntax(raw: ByteArray, allowExternal: Boolean): ImportPreviewUi {
        val fast = invokeOptionalMobileString(
            "previewImportSyntaxJSON",
            arrayOf(ByteArray::class.java, Boolean::class.javaPrimitiveType!!),
            arrayOf(raw, allowExternal),
        )
        return if (fast != null) {
            MobileJsonParser.parseImportPreview(fast)
        } else {
            previewImport(raw, allowExternal)
        }
    }

    override fun previewImport(raw: ByteArray, allowExternal: Boolean): ImportPreviewUi =
        MobileJsonParser.parseImportPreview(ctrl().previewImportJSON(raw, allowExternal))

    override fun importWithMode(
        name: String,
        raw: ByteArray,
        mode: ImportModeChoice,
        allowExternal: Boolean,
    ): MultiImportCallResult =
        MobileJsonParser.parseMultiImportResult(
            ctrl().importWithModeJSON(name, raw, mode.wireValue, allowExternal)
        )
}
