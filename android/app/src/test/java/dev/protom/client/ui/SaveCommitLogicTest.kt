package dev.protom.client.ui

import dev.protom.client.state.PersistAck
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory

class SaveCommitLogicTest {

    @Test
    fun cleanStartIsSavedAndClickDoesNotCountAsSuccess() {
        assertEquals(SaveCommitLogic.Phase.SAVED, SaveCommitLogic.phase(dirty = false, saving = false))
        assertTrue(SaveCommitLogic.showsSavedLabel(dirty = false, saving = false))
        assertFalse(SaveCommitLogic.buttonEnabled(dirty = false, saving = false, canSubmit = true))

        val started = SaveCommitLogic.begin(SaveCommitLogic.Memory(), fingerprint = "draft-a")
        assertTrue(started!!.saving)
        assertEquals(SaveCommitLogic.Phase.SAVING, SaveCommitLogic.phase(dirty = true, saving = true))
        assertFalse(SaveCommitLogic.showsSavedLabel(dirty = true, saving = true))
        assertFalse(SaveCommitLogic.buttonEnabled(dirty = true, saving = true, canSubmit = true))
        assertNull(SaveCommitLogic.begin(started, fingerprint = "draft-a"))
    }

    @Test
    fun successRequiresPersistedMatchAndFailureRestoresSave() {
        val saving = SaveCommitLogic.Memory(saving = true, submitted = "draft-a", seenSeq = 0L)
        val stillWaiting = SaveCommitLogic.reconcile(
            memory = saving,
            dirty = true,
            fingerprint = "draft-a",
            ack = PersistAck(seq = 1L, channel = SaveCommitLogic.CHANNEL_SPLIT, ok = true),
            channel = SaveCommitLogic.CHANNEL_SPLIT,
        )
        assertTrue(stillWaiting.saving)

        val saved = SaveCommitLogic.reconcile(
            memory = stillWaiting,
            dirty = false,
            fingerprint = "draft-a",
            ack = PersistAck(seq = 1L, channel = SaveCommitLogic.CHANNEL_SPLIT, ok = true),
            channel = SaveCommitLogic.CHANNEL_SPLIT,
        )
        assertFalse(saved.saving)
        assertEquals(SaveCommitLogic.Phase.SAVED, SaveCommitLogic.phase(dirty = false, saving = saved.saving))

        val failed = SaveCommitLogic.reconcile(
            memory = saving,
            dirty = true,
            fingerprint = "draft-a",
            ack = PersistAck(seq = 2L, channel = SaveCommitLogic.CHANNEL_SPLIT, ok = false),
            channel = SaveCommitLogic.CHANNEL_SPLIT,
        )
        assertFalse(failed.saving)
        assertEquals(SaveCommitLogic.Phase.SAVE, SaveCommitLogic.phase(dirty = true, saving = failed.saving))
        assertTrue(SaveCommitLogic.buttonEnabled(dirty = true, saving = false, canSubmit = true))
    }

    @Test
    fun lateAckAfterNewerEditsDoesNotMarkSaved() {
        val saving = SaveCommitLogic.Memory(saving = true, submitted = "draft-a", seenSeq = 0L)
        val afterEdit = SaveCommitLogic.reconcile(
            memory = saving,
            dirty = true,
            fingerprint = "draft-b",
            ack = null,
            channel = SaveCommitLogic.CHANNEL_SPLIT,
        )
        assertFalse(afterEdit.saving)

        val late = SaveCommitLogic.reconcile(
            memory = afterEdit,
            dirty = true,
            fingerprint = "draft-b",
            ack = PersistAck(seq = 3L, channel = SaveCommitLogic.CHANNEL_SPLIT, ok = true),
            channel = SaveCommitLogic.CHANNEL_SPLIT,
        )
        assertFalse(late.saving)
        assertEquals(SaveCommitLogic.Phase.SAVE, SaveCommitLogic.phase(dirty = true, saving = late.saving))
        assertFalse(SaveCommitLogic.showsSavedLabel(dirty = true, saving = late.saving))
    }

    @Test
    fun optimisticSnapshotWithoutAckDoesNotShowSaved() {
        val saving = SaveCommitLogic.Memory(saving = true, submitted = "1400", seenSeq = 0L)
        val optimistic = SaveCommitLogic.reconcile(
            memory = saving,
            dirty = false,
            fingerprint = "1400",
            ack = null,
            channel = SaveCommitLogic.CHANNEL_MTU,
        )
        assertTrue(optimistic.saving)
        assertFalse(optimistic.confirmed)
        assertEquals(SaveCommitLogic.Phase.SAVING, SaveCommitLogic.phase(dirty = false, saving = optimistic.saving))
        assertFalse(SaveCommitLogic.showsSavedLabel(dirty = false, saving = optimistic.saving))

        val confirmed = SaveCommitLogic.reconcile(
            memory = optimistic,
            dirty = false,
            fingerprint = "1400",
            ack = PersistAck(seq = 1L, channel = SaveCommitLogic.CHANNEL_MTU, ok = true),
            channel = SaveCommitLogic.CHANNEL_MTU,
        )
        assertFalse(confirmed.saving)
        assertTrue(SaveCommitLogic.showsSavedLabel(dirty = false, saving = confirmed.saving))
    }

    @Test
    fun foreignChannelAckDoesNotFinishCurrentSave() {
        val saving = SaveCommitLogic.Memory(saving = true, submitted = "mtu-1400", seenSeq = 0L)
        val next = SaveCommitLogic.reconcile(
            memory = saving,
            dirty = true,
            fingerprint = "mtu-1400",
            ack = PersistAck(seq = 4L, channel = SaveCommitLogic.CHANNEL_SPLIT, ok = true),
            channel = SaveCommitLogic.CHANNEL_MTU,
        )
        assertTrue(next.saving)
    }

    @Test
    fun failedMtuWriteKeepsTypedDraftInsteadOfResettingToPersisted() {
        assertFalse(SaveCommitLogic.shouldAdoptPersistedMtu(edited = true, saving = true))
        assertFalse(SaveCommitLogic.shouldAdoptPersistedMtu(edited = true, saving = false))
        assertFalse(SaveCommitLogic.mtuDraftMatchesPersisted("1400", 1500))
        assertFalse(SaveCommitLogic.showsSavedLabel(dirty = true, saving = false))
        assertTrue(SaveCommitLogic.buttonEnabled(dirty = true, saving = false, canSubmit = true))
    }

    @Test
    fun untouchedMtuFieldFollowsExternalPersistedChange() {
        assertTrue(SaveCommitLogic.shouldAdoptPersistedMtu(edited = false, saving = false))
        assertFalse(SaveCommitLogic.shouldAdoptPersistedMtu(edited = false, saving = true))
        assertTrue(SaveCommitLogic.mtuDraftMatchesPersisted("1500", 1500))
    }

    @Test
    fun savedActionStringsExistInEnglishAndRussian() {
        val res = findResDir()
        val en = loadStrings(File(res, "values/strings.xml"))
        val ru = loadStrings(File(res, "values-ru/strings.xml"))
        assertEquals("Save", en["action_save"])
        assertEquals("Saved", en["action_saved"])
        assertEquals("Сохранить", ru["action_save"])
        assertEquals("Сохранено", ru["action_saved"])
    }

    private fun findResDir(): File {
        var dir: File? = File(System.getProperty("user.dir") ?: ".").absoluteFile
        while (dir != null) {
            val candidates = listOf(
                File(dir, "src/main/res"),
                File(dir, "android/app/src/main/res"),
                File(dir, "clients/android/app/src/main/res"),
            )
            candidates.firstOrNull { it.isDirectory }?.let { return it }
            dir = dir.parentFile
        }
        error("Android res dir not found from user.dir=${System.getProperty("user.dir")}")
    }

    private fun loadStrings(file: File): Map<String, String> {
        val factory = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }
        val root = factory.newDocumentBuilder().parse(file).documentElement
        val out = LinkedHashMap<String, String>()
        val children = root.childNodes
        for (i in 0 until children.length) {
            val el = children.item(i) as? Element ?: continue
            if (el.tagName == "string") {
                out[el.getAttribute("name")] = el.textContent ?: ""
            }
        }
        return out
    }
}
