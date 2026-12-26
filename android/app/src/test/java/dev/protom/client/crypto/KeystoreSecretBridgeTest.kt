package dev.protom.client.crypto

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.security.KeyStoreException
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

class KeystoreSecretBridgeTest {

    @get:Rule
    val tempFolder = TemporaryFolder()

    /**
     * Pure JVM AES-256-GCM cipher mirroring AndroidKeystoreCipher wire format.
     */
    private class JvmAesGcmCipher : SecretKeyCipher {
        private val key: SecretKey = KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()
        private val rng = SecureRandom()

        override fun ensureReady() = Unit

        override fun encrypt(plaintext: ByteArray, aad: ByteArray): ByteArray {
            val iv = ByteArray(12).also { rng.nextBytes(it) }
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.ENCRYPT_MODE, key, GCMParameterSpec(128, iv))
            c.updateAAD(aad)
            val ct = c.doFinal(plaintext)
            return ByteArray(1 + iv.size + ct.size).apply {
                this[0] = 1
                System.arraycopy(iv, 0, this, 1, iv.size)
                System.arraycopy(ct, 0, this, 1 + iv.size, ct.size)
            }
        }

        override fun decrypt(blob: ByteArray, aad: ByteArray): ByteArray {
            val iv = blob.copyOfRange(1, 13)
            val ct = blob.copyOfRange(13, blob.size)
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, iv))
            c.updateAAD(aad)
            return c.doFinal(ct)
        }
    }

    private class FailingKeystoreCipher : SecretKeyCipher {
        override fun ensureReady() {
            throw KeyStoreException("TEE unavailable")
        }

        override fun encrypt(plaintext: ByteArray, aad: ByteArray): ByteArray = error("unused")
        override fun decrypt(blob: ByteArray, aad: ByteArray): ByteArray = error("unused")
    }

    @Test
    fun persistentModeEncryptsAtRestAndNeverStoresPlaintext() {
        val dir = tempFolder.newFolder("secrets")
        val bridge = KeystoreSecretBridge(dir, JvmAesGcmCipher())
        assertTrue(bridge.persistent())

        val secret = "SUPER_SECRET_32_BYTE_KEY_CANARY!".toByteArray(Charsets.UTF_8)
        bridge.set("protom_test_v1", secret)

        val storedFile = File(dir, "protom_test_v1.ksec")
        assertTrue(storedFile.isFile)
        val rawOnDisk = storedFile.readBytes().toString(Charsets.ISO_8859_1)
        assertFalse("Plaintext secret leaked to disk!", rawOnDisk.contains("SUPER_SECRET"))

        assertArrayEquals(secret, bridge.get("protom_test_v1"))

        bridge.delete("protom_test_v1")
        assertFalse(storedFile.exists())
    }

    @Test
    fun unavailableKeystoreFallsBackToMemoryOnlyWithZeroDiskWrites() {
        val dir = tempFolder.newFolder("secrets-fallback")
        val bridge = KeystoreSecretBridge(dir, FailingKeystoreCipher())

        assertFalse(bridge.persistent())
        assertNotNull(bridge.unavailableReason)

        val secret = "MEMORY_ONLY_SECRET_CANARY_998877".toByteArray(Charsets.UTF_8)
        bridge.set("protom_mem_v1", secret)

        // Verify NOTHING was written to disk (never silent plaintext fallback).
        assertEquals(0, dir.listFiles()?.size ?: 0)
        assertArrayEquals(secret, bridge.get("protom_mem_v1"))

        bridge.delete("protom_mem_v1")
        try {
            bridge.get("protom_mem_v1")
            fail("Expected deleted secret to throw")
        } catch (_: IllegalStateException) {
            // Expected
        }
    }

    @Test
    fun clearMemoryWipesFallbackSecretsAndKeepsBridgeUsable() {
        val dir = tempFolder.newFolder("secrets-clear")
        val bridge = KeystoreSecretBridge(dir, FailingKeystoreCipher())
        val secret = "MEMORY_CLEAR_CANARY_123456".toByteArray(Charsets.UTF_8)
        bridge.set("protom_clear_v1", secret)
        assertArrayEquals(secret, bridge.get("protom_clear_v1"))

        bridge.clearMemory()
        try {
            bridge.get("protom_clear_v1")
            fail("Expected cleared secret to be unavailable")
        } catch (_: IllegalStateException) {
            // Expected
        }
        bridge.set("protom_clear_v1", secret)
        assertArrayEquals(secret, bridge.get("protom_clear_v1"))
    }

    @Test
    fun rejectsTraversalSecretRefs() {
        val dir = tempFolder.newFolder("secrets-ref")
        val bridge = KeystoreSecretBridge(dir, JvmAesGcmCipher())
        for (bad in listOf("", "../escape", "a/b", "has space")) {
            try {
                bridge.set(bad, byteArrayOf(1, 2, 3))
                fail("Expected rejection for ref: $bad")
            } catch (_: IllegalArgumentException) {
                // Expected
            }
        }
    }
}
