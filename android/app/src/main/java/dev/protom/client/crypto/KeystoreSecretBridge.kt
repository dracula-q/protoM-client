package dev.protom.client.crypto

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import mobile.SecretBridge
import java.io.File
import java.io.FileOutputStream
import java.security.KeyStore
import java.util.Arrays
import java.util.concurrent.ConcurrentHashMap
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Abstraction over AES-256-GCM encryption backed by Android Keystore so
 * KeystoreSecretBridge can be verified in pure JVM unit tests as well as on device.
 */
interface SecretKeyCipher {
    fun ensureReady()
    fun encrypt(plaintext: ByteArray, aad: ByteArray): ByteArray
    fun decrypt(blob: ByteArray, aad: ByteArray): ByteArray
}

/**
 * Production Android Keystore AES/GCM/NoPadding cipher.
 * Never exports key material outside the hardware/TEE-backed AndroidKeyStore.
 */
class AndroidKeystoreCipher(
    private val alias: String = DEFAULT_KEY_ALIAS,
) : SecretKeyCipher {

    override fun ensureReady() {
        getOrCreateKey()
    }

    override fun encrypt(plaintext: ByteArray, aad: ByteArray): ByteArray {
        val key = getOrCreateKey()
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key)
        cipher.updateAAD(aad)
        val iv = cipher.iv
        require(iv != null && iv.size == GCM_IV_LEN) { "Unexpected GCM IV length" }
        val ciphertext = cipher.doFinal(plaintext)
        val out = ByteArray(1 + iv.size + ciphertext.size)
        out[0] = BLOB_VERSION
        System.arraycopy(iv, 0, out, 1, iv.size)
        System.arraycopy(ciphertext, 0, out, 1 + iv.size, ciphertext.size)
        return out
    }

    override fun decrypt(blob: ByteArray, aad: ByteArray): ByteArray {
        require(blob.size > 1 + GCM_IV_LEN + GCM_TAG_BYTES) { "Encrypted secret blob truncated" }
        require(blob[0] == BLOB_VERSION) { "Unsupported secret blob version" }
        val iv = blob.copyOfRange(1, 1 + GCM_IV_LEN)
        val ciphertext = blob.copyOfRange(1 + GCM_IV_LEN, blob.size)
        val key = getOrCreateKey()
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(GCM_TAG_BITS, iv))
        cipher.updateAAD(aad)
        return cipher.doFinal(ciphertext)
    }

    private fun getOrCreateKey(): SecretKey {
        val ks = KeyStore.getInstance(KEYSTORE_PROVIDER)
        ks.load(null)
        val existing = ks.getKey(alias, null) as? SecretKey
        if (existing != null) {
            return existing
        }
        val keyGen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE_PROVIDER)
        val spec = KeyGenParameterSpec.Builder(
            alias,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .setRandomizedEncryptionRequired(true)
            .build()
        keyGen.init(spec)
        return keyGen.generateKey()
    }

    companion object {
        const val KEYSTORE_PROVIDER = "AndroidKeyStore"
        const val DEFAULT_KEY_ALIAS = "protom_profile_master_v1"
        const val TRANSFORMATION = "AES/GCM/NoPadding"
        const val BLOB_VERSION: Byte = 1
        const val GCM_IV_LEN = 12
        const val GCM_TAG_BITS = 128
        const val GCM_TAG_BYTES = 16
    }
}

/**
 * Implements Go's mobile.SecretBridge using Android Keystore AES/GCM/NoPadding
 * and atomic temp+rename encrypted files in `context.filesDir/secrets/`.
 *
 * Security guarantee: if Android Keystore is unavailable or throws during
 * initialization, this bridge explicitly switches to volatile memory-only mode
 * (`persistent() == false`) and NEVER writes plaintext secrets to disk.
 */
class KeystoreSecretBridge(
    private val secretsDir: File,
    private val cipher: SecretKeyCipher = AndroidKeystoreCipher(),
) : SecretBridge {

    private val memoryFallback = ConcurrentHashMap<String, ByteArray>()
    private val isPersistent: Boolean
    val unavailableReason: String?

    init {
        var ready = false
        var reason: String? = null
        try {
            cipher.ensureReady()
            if (!secretsDir.exists()) {
                secretsDir.mkdirs()
            }
            if (!secretsDir.isDirectory || !secretsDir.canWrite()) {
                reason = "Secrets directory is not writable"
            } else {
                ready = true
            }
        } catch (t: Throwable) {
            reason = t.javaClass.simpleName
        }
        isPersistent = ready
        unavailableReason = reason
    }

    override fun persistent(): Boolean = isPersistent

    override fun get(ref: String?): ByteArray {
        val safeRef = requireValidRef(ref)
        if (!isPersistent) {
            val data = memoryFallback[safeRef] ?: throw IllegalStateException("Secret not found")
            return data.copyOf()
        }
        val file = secretFile(safeRef)
        if (!file.isFile) {
            throw IllegalStateException("Secret not found")
        }
        val encrypted = file.readBytes()
        return cipher.decrypt(encrypted, safeRef.toByteArray(Charsets.UTF_8))
    }

    override fun set(ref: String?, data: ByteArray?) {
        val safeRef = requireValidRef(ref)
        require(data != null && data.isNotEmpty()) { "Secret payload cannot be empty" }
        if (!isPersistent) {
            val copy = data.copyOf()
            val prev = memoryFallback.put(safeRef, copy)
            if (prev != null) {
                Arrays.fill(prev, 0)
            }
            return
        }
        val encrypted = cipher.encrypt(data, safeRef.toByteArray(Charsets.UTF_8))
        writeFileAtomic(secretFile(safeRef), encrypted)
    }

    override fun delete(ref: String?) {
        val safeRef = requireValidRef(ref)
        if (!isPersistent) {
            val prev = memoryFallback.remove(safeRef)
            if (prev != null) {
                Arrays.fill(prev, 0)
            }
            return
        }
        val file = secretFile(safeRef)
        if (file.exists()) {
            file.delete()
        }
    }

    fun clearMemory() {
        val keys = memoryFallback.keys.toList()
        for (k in keys) {
            memoryFallback.remove(k)?.let { Arrays.fill(it, 0) }
        }
    }

    private fun secretFile(safeRef: String): File = File(secretsDir, "$safeRef.ksec")

    private fun writeFileAtomic(target: File, content: ByteArray) {
        if (!secretsDir.exists()) {
            secretsDir.mkdirs()
        }
        val tmp = File.createTempFile(".protom-sec-", ".tmp", secretsDir)
        var committed = false
        try {
            FileOutputStream(tmp).use { fos ->
                fos.write(content)
                fos.fd.sync()
            }
            if (!tmp.renameTo(target)) {
                if (target.exists() && target.delete() && tmp.renameTo(target)) {
                    committed = true
                } else {
                    throw IllegalStateException("Atomic rename failed for secret blob")
                }
            } else {
                committed = true
            }
        } finally {
            if (!committed && tmp.exists()) {
                tmp.delete()
            }
        }
    }

    companion object {
        private val REF_PATTERN = Regex("^[A-Za-z0-9_-]{1,128}$")

        fun requireValidRef(ref: String?): String {
            require(!ref.isNullOrEmpty() && REF_PATTERN.matches(ref)) {
                "Invalid secret reference"
            }
            return ref
        }
    }
}
