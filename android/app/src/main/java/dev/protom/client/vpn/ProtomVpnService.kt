package dev.protom.client.vpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import android.os.Binder
import android.os.Build
import android.os.IBinder
import android.os.ParcelFileDescriptor
import android.os.PowerManager
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import dev.protom.client.MainActivity
import dev.protom.client.R
import dev.protom.client.crypto.KeystoreSecretBridge
import dev.protom.client.state.BootPreferences
import dev.protom.client.state.Formatters
import dev.protom.client.state.LifecycleEventUi
import dev.protom.client.state.LocaleHelper
import dev.protom.client.state.MobileJsonParser
import dev.protom.client.state.MtuRules
import dev.protom.client.state.SessionState
import dev.protom.client.state.SplitTunnelUi
import dev.protom.client.state.SubscriptionSyncWorker
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import mobile.Controller
import mobile.EventListener
import mobile.Mobile
import mobile.PlatformBridge
import java.io.File
import java.net.Inet4Address
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference

/**
 * Android VpnService owning the Android TUN interface, per-app split tunneling,
 * fail-closed Kill Switch blocking interface, socket protection, physical-network
 * DNS resolution, foreground notification, network-change monitoring, and
 * Doze/sleep wake-up recovery for protoM.
 *
 * Go (`mobile.Controller`) owns the session state machine, gVisor netstack,
 * settings/subscriptions stores, and protocol transport.
 */
class ProtomVpnService : VpnService() {

    inner class LocalBinder : Binder() {
        fun service(): ProtomVpnService = this@ProtomVpnService
    }

    private val binder = LocalBinder()
    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    private val controllerLock = Any()
    @Volatile
    private var controller: Controller? = null
    private var secretBridge: KeystoreSecretBridge? = null

    private val activePhysicalNetwork = AtomicReference<Network?>(null)
    private val physicalNetworksLock = Any()
    private val availablePhysicalNetworks = LinkedHashSet<Network>()
    private val callbackRegistered = AtomicBoolean(false)
    private val powerReceiverRegistered = AtomicBoolean(false)
    private val screenOffAtElapsedMs = AtomicLong(0L)
    private val stopping = AtomicBoolean(false)
    private val stopGeneration = AtomicLong(0L)
    // True only while protoM owns an established normal VPN interface. Diagnostics
    // before connect (or after stop) must not call VpnService.protect(), which
    // returns false when no VPN interface exists.
    private val normalTunActive = AtomicBoolean(false)
    private val startCoordinator = VpnStartCoordinator()
    private val killSwitchManager = KillSwitchStateMachine()
    private val restartInProgress = AtomicBoolean(false)

    @Volatile
    private var lastStartedProfileId: String? = null

    private var notifTickerJob: Job? = null
    private var subscriptionSyncWorker: SubscriptionSyncWorker? = null
    private var connectivityManager: ConnectivityManager? = null
    private var powerManager: PowerManager? = null

    // A replacement service owns a new Go controller; its session IDs start over.
    internal val uiSessionSource = Any()
    private val _events = MutableSharedFlow<LifecycleEventUi>(
        extraBufferCapacity = 32,
        onBufferOverflow = kotlinx.coroutines.channels.BufferOverflow.DROP_OLDEST,
    )
    val events: SharedFlow<LifecycleEventUi> = _events.asSharedFlow()

    private val _startErrors = MutableSharedFlow<String>(extraBufferCapacity = 8)
    val startErrors: SharedFlow<String> = _startErrors.asSharedFlow()

    private val _killSwitchActive = MutableStateFlow(false)
    val killSwitchActive: StateFlow<Boolean> = _killSwitchActive.asStateFlow()

    private val platformBridge = object : PlatformBridge {
        override fun blockTraffic(): Boolean {
            val generation = stopGeneration.get()
            if (stopping.get()) return false
            val held = killSwitchManager.reengage {
                if (stopping.get() || generation != stopGeneration.get()) null
                else buildBlockingKillSwitchInterface()?.let { ParcelTunDescriptor(it) }
            }
            if (stopping.get() || generation != stopGeneration.get()) {
                killSwitchManager.disengage()
                return false
            }
            normalTunActive.set(false)
            _killSwitchActive.value = held
            return held
        }

        override fun protectFD(fd: Int): Boolean {
            val interfaceEstablished = normalTunActive.get() || killSwitchManager.hasBlockingTun
            return VpnSocketProtectionPolicy.evaluate(interfaceEstablished) { protect(fd) }
        }

        override fun resolveHost(host: String?): String {
            if (host.isNullOrBlank()) return ""
            val cm = connectivityManager
            val candidates = ArrayList<Network>()
            activePhysicalNetwork.get()?.let { candidates.add(it) }
            if (cm != null && candidates.isEmpty()) {
                val active = cm.activeNetwork
                if (active != null) {
                    val caps = cm.getNetworkCapabilities(active)
                    if (caps != null &&
                        caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) &&
                        caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                    ) {
                        candidates.add(active)
                    }
                }
            }
            for (net in candidates) {
                val addrs = runCatching { net.getAllByName(host) }.getOrNull() ?: continue
                if (addrs.isNotEmpty()) {
                    // Prefer IPv4 first, then IPv6, comma-separated.
                    val ordered = addrs.sortedByDescending { it is Inet4Address }
                    return ordered.mapNotNull { it.hostAddress }.joinToString(",")
                }
            }
            return ""
        }
    }

    private val eventListener = EventListener { eventJSON ->
        if (eventJSON.isNullOrEmpty()) return@EventListener
        val parsed = MobileJsonParser.parseEvent(eventJSON) ?: return@EventListener
        if (parsed.state == SessionState.FAILED && parsed.killSwitchActive) {
            // The synchronous bridge already established the blocking interface.
            // A delayed event must never re-establish it over a newer session.
            if (!killSwitchManager.isActive || stopping.get()) return@EventListener
            showBlockingNotification()
        }
        if ((parsed.state == SessionState.RUNNING && !parsed.killSwitchActive) || parsed.state == SessionState.IDLE) {
            _killSwitchActive.value = false
        }
        updateQuickSettingsTile(
            sessionState = parsed.state,
            killSwitchActive = killSwitchManager.isActive && _killSwitchActive.value,
        )
        _events.tryEmit(parsed)
    }

    private val networkCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            val prev: Network?
            synchronized(physicalNetworksLock) {
                availablePhysicalNetworks.remove(network)
                availablePhysicalNetworks.add(network)
                prev = activePhysicalNetwork.getAndSet(network)
            }
            updateUnderlyingNetwork(network)
            if (prev != null && prev != network) {
                controller?.notifyNetworkChanged()
            }
        }

        override fun onLost(network: Network) {
            val fallback: Network?
            val changed: Boolean
            synchronized(physicalNetworksLock) {
                availablePhysicalNetworks.remove(network)
                if (activePhysicalNetwork.get() == network) {
                    fallback = availablePhysicalNetworks.lastOrNull()
                    activePhysicalNetwork.set(fallback)
                    changed = true
                } else {
                    fallback = null
                    changed = false
                }
            }
            if (changed) {
                if (fallback != null) {
                    updateUnderlyingNetwork(fallback)
                } else {
                    runCatching { setUnderlyingNetworks(null) }
                }
                controller?.notifyNetworkChanged()
            }
        }
    }

    private val powerReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
            val action = intent?.action ?: return
            when (action) {
                PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED -> {
                    val idle = powerManager?.isDeviceIdleMode ?: false
                    if (!idle) {
                        serviceScope.launch {
                            runCatching { controller?.notifyPowerResume() }
                        }
                    }
                }
                Intent.ACTION_SCREEN_OFF -> {
                    screenOffAtElapsedMs.set(SystemClock.elapsedRealtime())
                    if (notifTickerJob?.isActive == true) {
                        startNotificationTicker()
                    }
                }
                Intent.ACTION_SCREEN_ON -> {
                    val idle = powerManager?.isDeviceIdleMode ?: false
                    if (VpnPowerResumePolicy.shouldNotifyPowerResumeOnScreenOn(
                            screenOffAtElapsedMs = screenOffAtElapsedMs.get(),
                            nowElapsedMs = SystemClock.elapsedRealtime(),
                            deviceIdle = idle,
                        )
                    ) {
                        serviceScope.launch {
                            runCatching { controller?.notifyPowerResume() }
                        }
                    }
                    if (notifTickerJob?.isActive == true) {
                        startNotificationTicker()
                    }
                }
            }
        }
    }

    override fun onCreate() {
        super.onCreate()
        connectivityManager = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
        powerManager = getSystemService(Context.POWER_SERVICE) as? PowerManager
        ensureNotificationChannel()
        ensureController()
        if (VpnBackgroundWorkPolicy.USE_ANDROID_SUBSCRIPTION_WORKER) {
            startSubscriptionSyncWorker()
        }
    }

    override fun onBind(intent: Intent?): IBinder? {
        if (intent?.action == SERVICE_INTERFACE) {
            return super.onBind(intent)
        }
        return binder
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopSession(userRequested = true)
            }
            ACTION_DISENGAGE_KILL_SWITCH -> {
                disengageKillSwitch()
            }
            ACTION_RECONNECT -> {
                promoteForegroundForStartCommand()
                startWithResolvedProfile(intent.getStringExtra(EXTRA_PROFILE_ID))
            }
            ACTION_START -> {
                promoteForegroundForStartCommand()
                val profileId = intent.getStringExtra(EXTRA_PROFILE_ID)
                if (!profileId.isNullOrBlank()) {
                    startVpnSession(profileId)
                } else {
                    startWithResolvedProfile(null)
                }
            }
            null, SERVICE_INTERFACE -> {
                // System Always-on VPN start intent (no custom action or SERVICE_INTERFACE).
                promoteForegroundForStartCommand()
                startWithResolvedProfile(null)
            }
        }
        // Explicitly forbid Android from auto-restarting after stop or revoke.
        return START_NOT_STICKY
    }

    /**
     * Satisfies Android's strict startForegroundService() 5-second foreground
     * contract synchronously inside onStartCommand before dispatching IO work.
     */
    private fun promoteForegroundForStartCommand() {
        val ctx = localizedContext()
        when {
            killSwitchManager.isActive -> {
                startForegroundWithNotification(
                    title = ctx.getString(R.string.notif_title_kill_switch),
                    text = ctx.getString(R.string.notif_text_kill_switch),
                    killSwitchMode = true,
                )
            }
            notifTickerJob?.isActive == true -> {
                startForegroundWithNotification(
                    title = ctx.getString(R.string.notif_title_connected),
                    text = ctx.getString(R.string.state_connected),
                    killSwitchMode = false,
                )
            }
            else -> {
                startForegroundWithNotification(
                    title = ctx.getString(R.string.notif_title_connecting),
                    text = ctx.getString(R.string.notif_text_starting),
                    killSwitchMode = false,
                )
            }
        }
    }

    override fun onRevoke() {
        super.onRevoke()
        stopSession(userRequested = true)
    }

    override fun onDestroy() {
        stopping.set(true)
        stopGeneration.incrementAndGet()
        notifTickerJob?.cancel()
        notifTickerJob = null
        subscriptionSyncWorker?.stop()
        subscriptionSyncWorker = null
        unregisterPowerReceiver()
        unregisterPhysicalNetworkCallback()
        killSwitchManager.disengage()
        _killSwitchActive.value = false
        VpnTileRuntimeState.update(null)
        ProtomTileService.requestRefresh(this)
        synchronized(controllerLock) {
            runCatching { controller?.stop() }
            runCatching { controller?.close() }
            controller = null
            secretBridge?.clearMemory()
        }
        normalTunActive.set(false)
        ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
        serviceScope.cancel()
        super.onDestroy()
    }

    fun getController(): Controller = ensureController()

    fun retrySecureStorage(): Boolean {
        synchronized(controllerLock) {
            val ctrl = ensureController()
            val freshBridge = KeystoreSecretBridge(File(filesDir, "secrets"))
            if (!freshBridge.persistent()) {
                freshBridge.clearMemory()
                return false
            }
            if (runCatching { ctrl.rebindSecrets(freshBridge) }.isFailure) {
                freshBridge.clearMemory()
                return false
            }
            val previous = secretBridge
            secretBridge = freshBridge
            previous?.clearMemory()
            return true
        }
    }

    private fun startWithResolvedProfile(explicitProfileId: String?) {
        serviceScope.launch {
            val expectedStopGen = stopGeneration.get()
            val ctrl = ensureController()
            val settings = runCatching { MobileJsonParser.parseSettings(ctrl.getSettingsJSON()) }.getOrNull()
            val profiles = runCatching { MobileJsonParser.parseProfiles(ctrl.listProfiles()) }.getOrDefault(emptyList())
            val availableIds = profiles.map { it.id }
            val resolved = BootAutoConnectDecider.resolveAlwaysOnProfileId(
                intentProfileId = explicitProfileId ?: lastStartedProfileId,
                persistedSelectedProfileId = settings?.selectedProfileId,
                bootPrefsProfileId = BootPreferences.getSelectedProfileId(this@ProtomVpnService),
                availableProfileIds = availableIds,
            )
            if (resolved != null) {
                startVpnSession(resolved)
            } else {
                val ctx = localizedContext()
                _startErrors.tryEmit(ctx.getString(R.string.notif_text_always_on_no_profile))
                val snap = runCatching { MobileJsonParser.parseSnapshot(ctrl.snapshotJSON()) }.getOrNull()
                if (!killSwitchManager.isActive && (snap == null || snap.state == SessionState.IDLE || snap.state == SessionState.FAILED)) {
                    runCatching {
                        ServiceCompat.stopForeground(this@ProtomVpnService, ServiceCompat.STOP_FOREGROUND_REMOVE)
                    }
                    stopSelf()
                }
            }
        }
    }

    fun startVpnSession(profileId: String, expectedStopGeneration: Long? = null) {
        serviceScope.launch {
            val gateGen = expectedStopGeneration
            val expectedStopGen = gateGen ?: stopGeneration.get()
            if (stopping.get() || (gateGen != null && stopGeneration.get() != gateGen)) {
                return@launch
            }
            val ctrl = ensureController()
            val startSettings = runCatching { MobileJsonParser.parseVpnStartSettings(ctrl.getSettingsJSON()) }.getOrNull()
            val settings = startSettings?.settings
            val effectiveMtu = MtuRules.sanitize(settings?.mtu ?: MtuRules.DEFAULT)
            // Written only by the successful establish() for this start attempt.
            lateinit var nativePackageFilterJSON: String
            lastStartedProfileId = profileId

            val outcome = startCoordinator.tryStart(
                isStopping = {
                    stopping.get() || (gateGen != null && stopGeneration.get() != gateGen)
                },
                currentState = {
                    val snapJson = runCatching { ctrl.snapshotJSON() }.getOrNull()
                    if (snapJson != null) {
                        MobileJsonParser.parseSnapshot(snapJson).state
                    } else {
                        SessionState.IDLE
                    }
                },
                onBeforeEstablish = {
                    val ksStillActive = killSwitchManager.isActive
                    updateQuickSettingsTile(
                        sessionState = SessionState.STARTING,
                        killSwitchActive = ksStillActive,
                        profileId = profileId,
                    )
                    val ctx = localizedContext()
                    startForegroundWithNotification(
                        title = ctx.getString(R.string.notif_title_connecting),
                        text = ctx.getString(R.string.notif_text_starting),
                        killSwitchMode = ksStillActive,
                    )
                    registerPhysicalNetworkCallback()
                    // Keep any held fail-closed Kill Switch blocking TUN open until the
                    // replacement VPN interface is established, preventing an
                    // unprotected gap if establish() fails or is slow.
                },
                establish = {
                    val split = checkNotNull(settings) { localizedContext().getString(R.string.vpn_start_settings_unavailable) }.splitTunnel
                    buildVpnInterface(split, effectiveMtu)?.let { established ->
                        nativePackageFilterJSON = established.nativePackageFilterJSON
                        // establish() replaced the previous interface. Only release
                        // its descriptor here, before Go can signal a new failure.
                        normalTunActive.set(true)
                        killSwitchManager.disengage()
                        _killSwitchActive.value = false
                        ParcelTunDescriptor(established.descriptor)
                    }
                },
                startWithDetachedFd = { fd ->
                    if (gateGen != null && (stopping.get() || stopGeneration.get() != gateGen)) {
                        // The FD was already detached; release it before cancelling.
                        runCatching { ParcelFileDescriptor.adoptFd(fd).close() }
                        throw VpnStartCancelledException()
                    }
                    ctrl.startVPNWithPackageFilter(
                        profileId,
                        fd,
                        effectiveMtu,
                        TUN_IPV4_CIDR,
                        TUN_DNS_ADDR,
                        IPV6_POLICY_BLOCK,
                        nativePackageFilterJSON,
                    )
                    if (gateGen != null && (stopping.get() || stopGeneration.get() != gateGen)) {
                        // Manual stop/revoke/profile change won while Go was starting;
                        // unwind the just-started session so the latest user action wins.
                        runCatching { ctrl.stop() }
                        throw VpnStartCancelledException()
                    }
                },
            )

            val superseded = gateGen != null && (stopping.get() || stopGeneration.get() != gateGen)
            if (superseded) {
                runCatching { ctrl.stop() }
                return@launch
            }
            when (outcome) {
                is VpnStartOutcome.Started -> {
                    if (killSwitchManager.isActive || stopping.get()) return@launch
                    registerPowerReceiver()
                    startNotificationTicker()
                    updateQuickSettingsTile(
                        sessionState = SessionState.RUNNING,
                        killSwitchActive = false,
                        profileId = profileId,
                    )
                }
                is VpnStartOutcome.Busy -> {
                    if (gateGen != null && (stopping.get() || stopGeneration.get() != gateGen)) return@launch
                    // Preserve any active session's TUN, foreground service, and state.
                    _startErrors.tryEmit(outcome.reason)
                }
                VpnStartOutcome.Cancelled -> Unit
                VpnStartOutcome.EstablishNull -> {
                    if (gateGen != null && (stopping.get() || stopGeneration.get() != gateGen)) return@launch
                    _startErrors.tryEmit("VPN establish returned null")
                    if (startSettings?.killSwitch == true || killSwitchManager.isActive) {
                        engageKillSwitchBlocking(forceReestablish = false, expectedStopGen = expectedStopGen)
                    } else {
                        stopSession(userRequested = false)
                    }
                }
                is VpnStartOutcome.Failed -> {
                    if (gateGen != null && (stopping.get() || stopGeneration.get() != gateGen)) return@launch
                    _startErrors.tryEmit(Formatters.sanitizeText(outcome.error.message ?: "Failed to start VPN"))
                    if (!outcome.isBusy) {
                        if (startSettings?.killSwitch == true || killSwitchManager.isActive) {
                            // A failed read never replaced the previous blocking descriptor.
                            engageKillSwitchBlocking(forceReestablish = settings != null, expectedStopGen = expectedStopGen)
                        } else {
                            stopSession(userRequested = false)
                        }
                    }
                }
            }
        }
    }

    /**
     * Safely restarts the currently running session in place after a saved settings
     * change that requires a rebuilt TUN interface (MTU, per-app filter, servers).
     * Refuses to run unless the session is RUNNING with the requested profile and
     * Kill Switch is not engaged; never calls stopSelf or requests VPN consent.
     */
    fun reconnectActiveSession(profileId: String): Boolean {
        val pid = profileId.trim()
        if (pid.isEmpty()) return false
        val ksActive = { killSwitchManager.isActive || _killSwitchActive.value }
        if (stopping.get() || ksActive() || startCoordinator.isStarting) return false
        if (!restartInProgress.compareAndSet(false, true)) return false
        val ctrl = ensureController()
        val before = runCatching {
            MobileJsonParser.parseSnapshot(ctrl.snapshotJSON())
        }.getOrNull()
        if (before == null || !VpnRestartPolicy.canRestart(
                state = before.state,
                profileId = before.profileId,
                requestedProfileId = pid,
                killSwitchActive = before.killSwitchActive || ksActive(),
                stopping = stopping.get(),
                startInProgress = startCoordinator.isStarting,
            )
        ) {
            restartInProgress.set(false)
            return false
        }
        val opGen = stopGeneration.incrementAndGet()
        notifTickerJob?.cancel()
        notifTickerJob = null
        unregisterPowerReceiver()
        serviceScope.launch {
            try {
                val stopRes = runCatching { ctrl.stop() }
                if (!VpnRestartPolicy.stillOwnsRestart(opGen, stopGeneration.get(), stopping.get(), ksActive())) {
                    return@launch
                }
                if (stopRes.isFailure) {
                    recoverAfterFailedRestart(
                        ctrl,
                        Formatters.sanitizeText(stopRes.exceptionOrNull()?.message ?: "Failed to restart VPN"),
                    )
                    return@launch
                }
                val after = runCatching {
                    MobileJsonParser.parseSnapshot(ctrl.snapshotJSON())
                }.getOrNull()
                if (!VpnRestartPolicy.stillOwnsRestart(opGen, stopGeneration.get(), stopping.get(), ksActive())) {
                    return@launch
                }
                if (after == null || !VpnRestartPolicy.stopIsClean(after.state)) {
                    recoverAfterFailedRestart(
                        ctrl,
                        if (after == null) {
                            "Failed to verify VPN state before restart"
                        } else {
                            "VPN session did not stop cleanly"
                        },
                    )
                    return@launch
                }
                normalTunActive.set(false)
                startVpnSession(pid, expectedStopGeneration = opGen)
            } finally {
                restartInProgress.set(false)
            }
        }
        return true
    }

    /**
     * On a failed/ambiguous automatic restart, report the error and restore honest
     * status/notification state from the real snapshot. Never disengages a Kill Switch.
     */
    private fun recoverAfterFailedRestart(ctrl: Controller, message: String) {
        _startErrors.tryEmit(message)
        val snap = runCatching {
            MobileJsonParser.parseSnapshot(ctrl.snapshotJSON())
        }.getOrNull()
        val ksActive = killSwitchManager.isActive || _killSwitchActive.value || snap?.killSwitchActive == true
        when {
            snap != null && snap.state == SessionState.RUNNING && snap.profileId.isNotBlank() -> {
                registerPowerReceiver()
                startNotificationTicker()
                updateQuickSettingsTile(
                    sessionState = SessionState.RUNNING,
                    killSwitchActive = ksActive,
                    profileId = snap.profileId,
                )
            }
            snap != null && snap.state == SessionState.FAILED && ksActive -> {
                showBlockingNotification()
            }
            else -> {
                updateQuickSettingsTile(
                    sessionState = snap?.state ?: SessionState.FAILED,
                    killSwitchActive = ksActive,
                )
            }
        }
    }

    fun disengageKillSwitch() {
        stopGeneration.incrementAndGet()
        serviceScope.launch {
            killSwitchManager.disengage()
            _killSwitchActive.value = false
            runCatching { controller?.disengageKillSwitch() }
            val snap = runCatching {
                controller?.snapshotJSON()?.let { MobileJsonParser.parseSnapshot(it) }
            }.getOrNull()
            if (snap == null || snap.state == SessionState.IDLE || snap.state == SessionState.FAILED) {
                normalTunActive.set(false)
                unregisterPowerReceiver()
                unregisterPhysicalNetworkCallback()
                runCatching {
                    ServiceCompat.stopForeground(this@ProtomVpnService, ServiceCompat.STOP_FOREGROUND_REMOVE)
                }
            }
            updateQuickSettingsTile(
                sessionState = snap?.state ?: SessionState.IDLE,
                killSwitchActive = false,
            )
        }
    }

    fun stopSession(userRequested: Boolean) {
        stopGeneration.incrementAndGet()
        if (!stopping.compareAndSet(false, true)) {
            return
        }
        notifTickerJob?.cancel()
        notifTickerJob = null
        unregisterPowerReceiver()
        unregisterPhysicalNetworkCallback()
        killSwitchManager.disengage()
        _killSwitchActive.value = false

        serviceScope.launch {
            try {
                runCatching { controller?.stop() }
                runCatching { controller?.disengageKillSwitch() }
                runCatching {
                    ServiceCompat.stopForeground(this@ProtomVpnService, ServiceCompat.STOP_FOREGROUND_REMOVE)
                }
                if (userRequested) {
                    stopSelf()
                }
            } finally {
                normalTunActive.set(false)
                stopping.set(false)
                updateQuickSettingsTile(
                    sessionState = SessionState.IDLE,
                    killSwitchActive = false,
                )
            }
        }
    }

    private fun showBlockingNotification() {
        notifTickerJob?.cancel()
        notifTickerJob = null
        unregisterPowerReceiver()
        updateQuickSettingsTile(sessionState = SessionState.FAILED, killSwitchActive = true)
        val ctx = localizedContext()
        startForegroundWithNotification(
            title = ctx.getString(R.string.notif_title_kill_switch),
            text = ctx.getString(R.string.notif_text_kill_switch),
            killSwitchMode = true,
        )
    }

    private fun engageKillSwitchBlocking(
        forceReestablish: Boolean = false,
        expectedStopGen: Long = stopGeneration.get(),
    ): Boolean {
        if (stopping.get() || stopGeneration.get() != expectedStopGen) {
            return false
        }
        notifTickerJob?.cancel()
        notifTickerJob = null
        unregisterPowerReceiver()
        val establishBlocking: () -> TunDescriptor? = {
            if (stopping.get() || stopGeneration.get() != expectedStopGen) {
                null
            } else {
                buildBlockingKillSwitchInterface()?.let { ParcelTunDescriptor(it) }
            }
        }
        val engaged = if (forceReestablish) {
            killSwitchManager.reengage(establishBlocking)
        } else {
            killSwitchManager.engage(establishBlocking)
        }
        if (stopping.get() || stopGeneration.get() != expectedStopGen) {
            killSwitchManager.disengage()
            _killSwitchActive.value = false
            return false
        }
        if (engaged) {
            // The blocking TUN replaced any previous session interface.
            normalTunActive.set(false)
            _killSwitchActive.value = true
            showBlockingNotification()
            return true
        }

        // Failed to establish a blocking VPN interface: never report active Kill Switch.
        _killSwitchActive.value = false
        normalTunActive.set(false)
        val errMsg = killSwitchManager.lastError ?: "Failed to establish blocking Kill Switch VPN"
        runCatching { controller?.reportKillSwitchFailure(errMsg) }
        runCatching {
            ServiceCompat.stopForeground(this@ProtomVpnService, ServiceCompat.STOP_FOREGROUND_REMOVE)
        }
        updateQuickSettingsTile(
            sessionState = SessionState.FAILED,
            killSwitchActive = false,
        )
        _startErrors.tryEmit(errMsg)
        return false
    }

    private fun updateQuickSettingsTile(
        sessionState: SessionState,
        killSwitchActive: Boolean,
        profileId: String? = null,
    ) {
        val snap = runCatching {
            controller?.snapshotJSON()?.let { MobileJsonParser.parseSnapshot(it) }
        }.getOrNull()
        val resolvedId = profileId?.takeIf { it.isNotBlank() }
            ?: snap?.profileId?.takeIf { it.isNotBlank() }
            ?: lastStartedProfileId?.takeIf { it.isNotBlank() }
            ?: BootPreferences.getSelectedProfileId(this)
        val resolvedName = snap?.profileName?.takeIf { it.isNotBlank() }
            ?: BootPreferences.getSelectedProfileName(this)
        VpnTileRuntimeState.update(
            QsTileSnapshot(
                sessionState = sessionState,
                killSwitchActive = killSwitchActive,
                profileId = resolvedId,
                profileName = resolvedName,
            )
        )
        ProtomTileService.requestRefresh(this)
    }

    private fun ensureController(): Controller {
        synchronized(controllerLock) {
            controller?.let { return it }
            val bridge = KeystoreSecretBridge(File(filesDir, "secrets"))
            secretBridge = bridge
            val dataDir = File(filesDir, "profiles").apply { mkdirs() }.absolutePath
            val created = Mobile.newController(dataDir, bridge, platformBridge, eventListener)
            controller = created
            return created
        }
    }

    private fun startSubscriptionSyncWorker() {
        subscriptionSyncWorker?.stop()
        val worker = SubscriptionSyncWorker(
            scope = serviceScope,
            listSubscriptions = {
                val raw = controller?.listSubscriptionsJSON() ?: "[]"
                MobileJsonParser.parseSubscriptions(raw)
            },
            syncSubscription = { id ->
                val raw = controller?.updateSubscriptionJSON(id) ?: """{"ok":false}"""
                MobileJsonParser.parseSubscriptionOpResult(raw)
            },
        )
        subscriptionSyncWorker = worker
        worker.start()
    }

    private data class EstablishedVpnInterface(
        val descriptor: ParcelFileDescriptor,
        val nativePackageFilterJSON: String,
    )

    private fun buildVpnInterface(splitTunnel: SplitTunnelUi, mtu: Int): EstablishedVpnInterface? {
        val builder = Builder()
            .setSession("protoM")
            .setMtu(mtu)
            .addAddress(TUN_IPV4_ADDR, TUN_IPV4_PREFIX)
            .addRoute("0.0.0.0", 0)
            // Capture IPv6 into TUN so gVisor netstack blocks it cleanly (zero silent IPv6 leak).
            .addRoute("::", 0)
            .addDnsServer(TUN_DNS_ADDR)

        val filterTarget = object : VpnAppFilterTarget {
            override fun addAllowedApplication(packageName: String): Boolean = try {
                builder.addAllowedApplication(packageName)
                true
            } catch (_: PackageManager.NameNotFoundException) {
                false
            }

            override fun addDisallowedApplication(packageName: String): Boolean = try {
                builder.addDisallowedApplication(packageName)
                true
            } catch (_: PackageManager.NameNotFoundException) {
                false
            }
        }
        val appFilter = SplitTunnelBuilderHelper.applyPerAppRules(
            target = filterTarget,
            ownPackageName = packageName,
            splitTunnel = splitTunnel,
        )
        if (!appFilter.canEstablish) {
            throw IllegalStateException(localizedContext().getString(R.string.vpn_start_no_selected_apps))
        }

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            builder.setMetered(false)
        }
        activePhysicalNetwork.get()?.let { net ->
            builder.setUnderlyingNetworks(arrayOf(net))
        }
        val filterJSON = appFilter.nativePackageFilterJSON(packageName)
        return builder.establish()?.let { descriptor ->
            EstablishedVpnInterface(descriptor, filterJSON)
        }
    }

    /**
     * Builds a fail-closed blocking TUN interface that routes all IPv4 and IPv6
     * traffic into an unread blackhole descriptor while disallowing protoM itself
     * so reconnect attempts can still reach remote servers.
     */
    private fun buildBlockingKillSwitchInterface(): ParcelFileDescriptor? {
        val builder = Builder()
            .setSession("protoM Kill Switch")
            .setMtu(DEFAULT_MTU)
            .addAddress(TUN_IPV4_ADDR, TUN_IPV4_PREFIX)
            .addRoute("0.0.0.0", 0)
            .addRoute("::", 0)
            .addDnsServer(TUN_DNS_ADDR)
            .setBlocking(false)
        runCatching { builder.addDisallowedApplication(packageName) }
        return runCatching { builder.establish() }.getOrNull()
    }

    private fun registerPhysicalNetworkCallback() {
        val cm = connectivityManager ?: return
        if (!callbackRegistered.compareAndSet(false, true)) return
        val req = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()
        runCatching {
            cm.registerNetworkCallback(req, networkCallback)
        }.onFailure {
            callbackRegistered.set(false)
        }
    }

    private fun unregisterPhysicalNetworkCallback() {
        val cm = connectivityManager ?: return
        if (!callbackRegistered.compareAndSet(true, false)) return
        runCatching { cm.unregisterNetworkCallback(networkCallback) }
        synchronized(physicalNetworksLock) {
            availablePhysicalNetworks.clear()
            activePhysicalNetwork.set(null)
        }
    }

    private fun registerPowerReceiver() {
        if (!powerReceiverRegistered.compareAndSet(false, true)) return
        val filter = IntentFilter().apply {
            addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED)
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_SCREEN_OFF)
        }
        runCatching {
            ContextCompat.registerReceiver(
                this,
                powerReceiver,
                filter,
                ContextCompat.RECEIVER_NOT_EXPORTED,
            )
            if (powerManager?.isInteractive == false) {
                screenOffAtElapsedMs.compareAndSet(0L, SystemClock.elapsedRealtime())
            }
        }.onFailure {
            powerReceiverRegistered.set(false)
        }
    }

    private fun unregisterPowerReceiver() {
        if (!powerReceiverRegistered.compareAndSet(true, false)) return
        runCatching { unregisterReceiver(powerReceiver) }
    }

    private fun updateUnderlyingNetwork(network: Network) {
        runCatching { setUnderlyingNetworks(arrayOf(network)) }
    }

    private fun startNotificationTicker() {
        notifTickerJob?.cancel()
        notifTickerJob = serviceScope.launch {
            val nm = getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return@launch
            var lastTitle = ""
            var lastText = ""
            while (isActive) {
                val interactive = powerManager?.isInteractive ?: true
                if (VpnNotificationPolicy.shouldRefreshTraffic(interactive)) {
                    val snapJson = runCatching { controller?.snapshotJSON() }.getOrNull()
                    if (snapJson != null) {
                        val snap = MobileJsonParser.parseSnapshot(snapJson)
                        if (snap.state == SessionState.IDLE || snap.state == SessionState.FAILED) {
                            break
                        }
                        val ctx = localizedContext()
                        val title = when (snap.state) {
                            SessionState.RUNNING -> ctx.getString(R.string.notif_title_connected)
                            SessionState.STARTING -> ctx.getString(R.string.notif_title_connecting)
                            SessionState.STOPPING -> ctx.getString(R.string.notif_title_disconnecting)
                            else -> ctx.getString(R.string.app_name)
                        }
                        // Never include hostnames, keys, or links in notification text.
                        val tx = Formatters.formatBytesInline(snap.counters.payloadTxBytes)
                        val rx = Formatters.formatBytesInline(snap.counters.payloadRxBytes)
                        val text = ctx.getString(R.string.notif_text_traffic, tx, rx)
                        if (!isActive || stopping.get() || killSwitchManager.isActive || _killSwitchActive.value) {
                            break
                        }
                        if (VpnNotificationPolicy.shouldPublish(title, text, lastTitle, lastText)) {
                            nm.notify(NOTIFICATION_ID, buildNotification(title, text, killSwitchMode = false))
                            lastTitle = title
                            lastText = text
                        }
                    }
                } else if (stopping.get() || killSwitchManager.isActive || _killSwitchActive.value) {
                    break
                }
                delay(VpnNotificationPolicy.intervalMs(interactive))
            }
        }
    }

    private fun startForegroundWithNotification(title: String, text: String, killSwitchMode: Boolean) {
        val notification = buildNotification(title, text, killSwitchMode)
        val serviceType = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
        } else {
            0
        }
        ServiceCompat.startForeground(this, NOTIFICATION_ID, notification, serviceType)
    }

    private fun buildNotification(title: String, text: String, killSwitchMode: Boolean): Notification {
        val ctx = localizedContext()
        val openIntent = Intent(this, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val contentPi = PendingIntent.getActivity(
            this,
            0,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val builder = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_stat_protom)
            .setContentTitle(title)
            .setContentText(text)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setColor(0xFF0A0A0A.toInt())
            .setContentIntent(contentPi)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setPriority(if (killSwitchMode) NotificationCompat.PRIORITY_HIGH else NotificationCompat.PRIORITY_LOW)

        if (killSwitchMode) {
            val disengageIntent = Intent(this, ProtomVpnService::class.java).apply {
                action = ACTION_DISENGAGE_KILL_SWITCH
            }
            val disengagePi = PendingIntent.getService(
                this,
                2,
                disengageIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            val reconnectIntent = Intent(this, ProtomVpnService::class.java).apply {
                action = ACTION_RECONNECT
                lastStartedProfileId?.let { putExtra(EXTRA_PROFILE_ID, it) }
            }
            val reconnectPi = PendingIntent.getService(
                this,
                3,
                reconnectIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            builder.addAction(0, ctx.getString(R.string.notif_action_reconnect), reconnectPi)
            builder.addAction(0, ctx.getString(R.string.notif_action_disengage), disengagePi)
        } else {
            val stopIntent = Intent(this, ProtomVpnService::class.java).apply {
                action = ACTION_STOP
            }
            val stopPi = PendingIntent.getService(
                this,
                1,
                stopIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
            )
            builder.addAction(0, ctx.getString(R.string.notif_action_disconnect), stopPi)
        }

        return builder.build()
    }

    private fun ensureNotificationChannel() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
        val existing = nm.getNotificationChannel(CHANNEL_ID)
        if (existing != null) return
        val ctx = localizedContext()
        val channel = NotificationChannel(
            CHANNEL_ID,
            ctx.getString(R.string.vpn_channel_name),
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            description = ctx.getString(R.string.vpn_channel_description)
            setShowBadge(false)
            enableLights(false)
            enableVibration(false)
        }
        nm.createNotificationChannel(channel)
    }

    private fun localizedContext(): Context =
        LocaleHelper.wrapContext(this, BootPreferences.getLanguage(this))

    companion object {
        const val ACTION_START = "dev.protom.client.action.START_VPN"
        const val ACTION_STOP = "dev.protom.client.action.STOP_VPN"
        const val ACTION_RECONNECT = "dev.protom.client.action.RECONNECT_VPN"
        const val ACTION_DISENGAGE_KILL_SWITCH = "dev.protom.client.action.DISENGAGE_KILL_SWITCH"
        const val EXTRA_PROFILE_ID = "profile_id"

        const val CHANNEL_ID = "protom_vpn"
        const val NOTIFICATION_ID = 1001

        const val DEFAULT_MTU = 1500
        const val TUN_IPV4_ADDR = "198.18.0.1"
        const val TUN_IPV4_PREFIX = 30
        const val TUN_IPV4_CIDR = "198.18.0.1/30"
        const val TUN_DNS_ADDR = "198.18.0.2"
        const val IPV6_POLICY_BLOCK = "block"
    }
}
