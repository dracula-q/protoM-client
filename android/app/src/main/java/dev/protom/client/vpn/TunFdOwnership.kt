package dev.protom.client.vpn

import android.os.ParcelFileDescriptor
import dev.protom.client.state.Formatters
import dev.protom.client.state.SessionState
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Minimal abstraction over ParcelFileDescriptor for strict single-owner FD
 * handoff between Kotlin (VpnService.Builder.establish) and Go (mobile.Controller.startVPN).
 */
interface TunDescriptor {
    fun detachFd(): Int
    fun close()
}

class ParcelTunDescriptor(private val pfd: ParcelFileDescriptor) : TunDescriptor {
    override fun detachFd(): Int = pfd.detachFd()
    override fun close() = pfd.close()
}

sealed class TunHandoffResult {
    data object EstablishNull : TunHandoffResult()
    data class Started(val fd: Int) : TunHandoffResult()
}

/**
 * Enforces the exact single-owner FD contract:
 *  - If establish() returns null, returns EstablishNull cleanly.
 *  - If any error occurs BEFORE detachFd(), finally closes the descriptor once.
 *  - Once detachFd() returns, Kotlin NEVER closes the descriptor; Go immediately
 *    adopts ownership inside StartVPN and guarantees closing it exactly once on
 *    any error or on Stop().
 */
object TunFdOwnership {
    fun handoffAndStart(
        establish: () -> TunDescriptor?,
        beforeDetach: () -> Unit = {},
        startWithDetachedFd: (fd: Int) -> Unit,
    ): TunHandoffResult {
        val descriptor = establish() ?: return TunHandoffResult.EstablishNull
        var detached = false
        try {
            beforeDetach()
            val fd = descriptor.detachFd()
            detached = true
            startWithDetachedFd(fd)
            return TunHandoffResult.Started(fd)
        } finally {
            if (!detached) {
                runCatching { descriptor.close() }
            }
        }
    }
}

sealed class VpnStartOutcome {
    data class Started(val fd: Int) : VpnStartOutcome()
    data class Busy(val reason: String) : VpnStartOutcome()
    data object Cancelled : VpnStartOutcome()
    data object EstablishNull : VpnStartOutcome()
    data class Failed(val error: Throwable, val isBusy: Boolean) : VpnStartOutcome()
}

internal class VpnStartCancelledException : RuntimeException("VPN stop requested")

/**
 * Serializes VPN start attempts BEFORE VpnService.Builder.establish() so
 * concurrent or overlapping start commands cannot race to create a second TUN
 * interface or clobber an active session's state.
 */
class VpnStartCoordinator {
    private val startInProgress = AtomicBoolean(false)

    val isStarting: Boolean
        get() = startInProgress.get()

    fun tryStart(
        isStopping: () -> Boolean,
        currentState: () -> SessionState,
        onBeforeEstablish: () -> Unit = {},
        establish: () -> TunDescriptor?,
        startWithDetachedFd: (fd: Int) -> Unit,
    ): VpnStartOutcome {
        if (!startInProgress.compareAndSet(false, true)) {
            return VpnStartOutcome.Busy("busy: VPN start already in progress")
        }
        try {
            if (isStopping()) {
                return VpnStartOutcome.Busy("busy: VPN session is stopping")
            }
            val state = currentState()
            if (state == SessionState.STARTING || state == SessionState.RUNNING || state == SessionState.STOPPING) {
                return VpnStartOutcome.Busy("busy: VPN session is already active")
            }

            onBeforeEstablish()

            if (isStopping()) {
                return VpnStartOutcome.Cancelled
            }

            val handoff = TunFdOwnership.handoffAndStart(
                establish = establish,
                beforeDetach = {
                    if (isStopping()) {
                        throw VpnStartCancelledException()
                    }
                },
                startWithDetachedFd = startWithDetachedFd,
            )
            return when (handoff) {
                TunHandoffResult.EstablishNull -> VpnStartOutcome.EstablishNull
                is TunHandoffResult.Started -> VpnStartOutcome.Started(handoff.fd)
            }
        } catch (_: VpnStartCancelledException) {
            return VpnStartOutcome.Cancelled
        } catch (err: Throwable) {
            val (_, code) = Formatters.classifyError(err.message)
            return VpnStartOutcome.Failed(error = err, isBusy = code == "BUSY")
        } finally {
            startInProgress.set(false)
        }
    }
}
