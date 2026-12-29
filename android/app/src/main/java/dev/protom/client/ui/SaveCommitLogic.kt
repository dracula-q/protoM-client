package dev.protom.client.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import dev.protom.client.R
import dev.protom.client.state.PersistAck

/**
 * Pure Save/Saved commit rules. A click never counts as success: the button stays
 * "Save" until this write is confirmed and the persisted snapshot matches the
 * current draft. A late or failed write cannot mark newer edits as saved.
 */
object SaveCommitLogic {
    const val CHANNEL_SPLIT = "split"
    const val CHANNEL_MTU = "mtu"
    const val CHANNEL_PROFILE_NEW = "profile:new"

    fun routesChannel(profileId: String): String = "routes:$profileId"
    fun profileChannel(profileId: String): String = "profile:$profileId"
    fun ruleSetChannel(ruleSetId: String): String = "ruleset:${ruleSetId.ifBlank { "new" }}"

    /**
     * An untouched MTU field follows the persisted value. A typed draft stays put
     * while a write is in flight and after a rejected write, so a rollback cannot
     * look like a successful save.
     */
    fun shouldAdoptPersistedMtu(edited: Boolean, saving: Boolean): Boolean = !edited && !saving

    fun mtuDraftMatchesPersisted(input: String, livePersisted: Int): Boolean =
        input == livePersisted.toString()

    enum class Phase { SAVE, SAVING, SAVED }

    data class Memory(
        val saving: Boolean = false,
        val submitted: Any? = null,
        val seenSeq: Long = 0L,
        val confirmed: Boolean = false,
    )

    fun phase(dirty: Boolean, saving: Boolean): Phase = when {
        saving -> Phase.SAVING
        !dirty -> Phase.SAVED
        else -> Phase.SAVE
    }

    fun showsSavedLabel(dirty: Boolean, saving: Boolean): Boolean = !dirty && !saving

    fun buttonEnabled(dirty: Boolean, saving: Boolean, canSubmit: Boolean): Boolean =
        dirty && canSubmit && !saving

    fun begin(memory: Memory, fingerprint: Any?): Memory? {
        if (memory.saving) return null
        return memory.copy(saving = true, submitted = fingerprint, confirmed = false)
    }

    fun reconcile(
        memory: Memory,
        dirty: Boolean,
        fingerprint: Any?,
        ack: PersistAck?,
        channel: String,
    ): Memory {
        var seen = memory.seenSeq
        if (!memory.saving) {
            if (ack != null && ack.seq > seen) seen = ack.seq
            return Memory(saving = false, submitted = null, seenSeq = seen)
        }
        if (fingerprint != memory.submitted) {
            if (ack != null && ack.seq > seen && ack.channel == channel) seen = ack.seq
            return Memory(saving = false, submitted = null, seenSeq = seen)
        }
        var confirmed = memory.confirmed
        if (ack != null && ack.seq > seen && ack.channel == channel) {
            seen = ack.seq
            if (!ack.ok) {
                return Memory(saving = false, submitted = null, seenSeq = seen)
            }
            confirmed = true
        }
        // A click or an optimistic local snapshot is not success. Saved appears only
        // after this session's write is confirmed and the persisted draft matches.
        if (confirmed && !dirty) {
            return Memory(saving = false, submitted = null, seenSeq = seen)
        }
        return memory.copy(seenSeq = seen, confirmed = confirmed)
    }
}

class SaveCommitSession(initial: SaveCommitLogic.Memory = SaveCommitLogic.Memory()) {
    var memory by mutableStateOf(initial)
        private set

    val saving: Boolean get() = memory.saving

    fun begin(fingerprint: Any?): Boolean {
        val next = SaveCommitLogic.begin(memory, fingerprint) ?: return false
        memory = next
        return true
    }

    fun reconcile(dirty: Boolean, fingerprint: Any?, ack: PersistAck?, channel: String) {
        memory = SaveCommitLogic.reconcile(memory, dirty, fingerprint, ack, channel)
    }
}

@Composable
fun rememberSaveCommitSession(
    key: Any?,
    dirty: Boolean,
    fingerprint: Any?,
    ack: PersistAck?,
    channel: String,
): SaveCommitSession {
    val session = remember(key) { SaveCommitSession() }
    LaunchedEffect(session, dirty, fingerprint, ack, channel) {
        session.reconcile(dirty, fingerprint, ack, channel)
    }
    return session
}

@Composable
fun SaveCommitPrimaryButton(
    dirty: Boolean,
    saving: Boolean,
    canSubmit: Boolean,
    onSave: () -> Unit,
    modifier: Modifier = Modifier,
    fillWidth: Boolean = false,
) {
    val saved = SaveCommitLogic.showsSavedLabel(dirty, saving)
    PmPrimaryButton(
        label = stringResource(if (saved) R.string.action_saved else R.string.action_save),
        enabled = SaveCommitLogic.buttonEnabled(dirty, saving, canSubmit),
        onClick = onSave,
        modifier = modifier,
        fillWidth = fillWidth,
    )
}

@Composable
fun SaveCommitSecondaryButton(
    dirty: Boolean,
    saving: Boolean,
    canSubmit: Boolean,
    onSave: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val saved = SaveCommitLogic.showsSavedLabel(dirty, saving)
    PmSecondaryButton(
        label = stringResource(if (saved) R.string.action_saved else R.string.action_save),
        enabled = SaveCommitLogic.buttonEnabled(dirty, saving, canSubmit),
        onClick = onSave,
        modifier = modifier,
    )
}
