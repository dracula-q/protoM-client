package dev.protom.client.state

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.time.Instant

/**
 * Coroutine-based periodic subscription sync worker tied to the service/controller
 * lifecycle. Complements Go's internal subscription Scheduler by ensuring due
 * subscriptions are refreshed promptly after Android Doze wake-ups and reporting
 * refreshed state back to listeners.
 */
class SubscriptionSyncWorker(
    private val scope: CoroutineScope,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
    private val checkIntervalMs: Long = DEFAULT_CHECK_INTERVAL_MS,
    private val nowEpochSeconds: () -> Long = { Instant.now().epochSecond },
    private val listSubscriptions: () -> List<SubscriptionUi>,
    private val syncSubscription: (id: String) -> SubscriptionOpResult,
    private val onSynced: (id: String, result: SubscriptionOpResult) -> Unit = { _, _ -> },
) {
    private var loopJob: Job? = null

    fun start() {
        if (loopJob?.isActive == true) return
        loopJob = scope.launch(ioDispatcher) {
            while (isActive) {
                syncDueOnce()
                delay(checkIntervalMs)
            }
        }
    }

    fun stop() {
        loopJob?.cancel()
        loopJob = null
    }

    /**
     * Checks all auto-updating subscriptions and refreshes any whose interval
     * has elapsed since `lastUpdated`. Returns the IDs that were synced.
     */
    fun syncDueOnce(): List<String> {
        val subs = runCatching { listSubscriptions() }.getOrDefault(emptyList())
        val nowSec = nowEpochSeconds()
        val synced = ArrayList<String>()
        for (sub in subs) {
            if (!isDue(sub, nowSec)) continue
            val res = runCatching { syncSubscription(sub.id) }
                .getOrElse { SubscriptionOpResult(ok = false, error = Formatters.sanitizeText(it.message)) }
            synced.add(sub.id)
            onSynced(sub.id, res)
        }
        return synced
    }

    companion object {
        const val DEFAULT_CHECK_INTERVAL_MS = 15 * 60 * 1_000L // 15 minutes
        const val DEFAULT_INTERVAL_HOURS = 24
        const val MIN_INTERVAL_HOURS = 1

        fun isDue(sub: SubscriptionUi, nowEpochSec: Long): Boolean {
            if (!sub.autoUpdate || sub.id.isBlank()) return false
            val intervalHours = when {
                sub.intervalHours <= 0 -> DEFAULT_INTERVAL_HOURS
                sub.intervalHours < MIN_INTERVAL_HOURS -> MIN_INTERVAL_HOURS
                else -> sub.intervalHours
            }
            if (sub.lastUpdated.isBlank()) return true
            val lastSec = runCatching { Instant.parse(sub.lastUpdated).epochSecond }.getOrNull() ?: return true
            val elapsedSec = nowEpochSec - lastSec
            return elapsedSec >= intervalHours * 3_600L
        }
    }
}
