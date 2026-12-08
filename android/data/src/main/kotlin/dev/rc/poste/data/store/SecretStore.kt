package dev.rc.poste.data.store

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.nio.charset.StandardCharsets
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Hardware-backed Android Keystore AES-256-GCM secret storage for account passwords & OAuth tokens.
 * Secrets are never stored in Room or plain JSON.
 */
class SecretStore(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences("poste_secrets", Context.MODE_PRIVATE)
    private val inMemoryFallback = mutableMapOf<String, String>()

    fun putPassword(accountId: String, password: String) = put("imap:$accountId", password)
    fun getPassword(accountId: String): String? = get("imap:$accountId")

    fun putSmtpPassword(accountId: String, password: String) = put("smtp:$accountId", password)
    fun getSmtpPassword(accountId: String): String? = get("smtp:$accountId")

    fun putOAuthRefreshToken(accountId: String, token: String) = put("oauth_refresh:$accountId", token)
    fun getOAuthRefreshToken(accountId: String): String? = get("oauth_refresh:$accountId")

    fun putOAuthAccessToken(accountId: String, token: String) = put("oauth_access:$accountId", token)
    fun getOAuthAccessToken(accountId: String): String? = get("oauth_access:$accountId")

    fun putGoogleClientJson(json: String) = put("oauth_google_client", json)
    fun getGoogleClientJson(): String? = get("oauth_google_client")
    fun hasGoogleClient(): Boolean = !getGoogleClientJson().isNullOrBlank()
    fun clearGoogleClient() = removeKey("oauth_google_client")

    fun putGoogleTokenJson(accountId: String, json: String) = put("oauth_google_token:$accountId", json)
    fun getGoogleTokenJson(accountId: String): String? = get("oauth_google_token:$accountId")
    fun hasGoogleToken(accountId: String): Boolean = !getGoogleTokenJson(accountId).isNullOrBlank()
    fun clearPassword(accountId: String) {
        removeKey("imap:$accountId")
        removeKey("smtp:$accountId")
    }

    fun removeAllForAccount(accountId: String) {
        val keys = listOf(
            "imap:$accountId",
            "smtp:$accountId",
            "oauth_refresh:$accountId",
            "oauth_access:$accountId",
            "oauth_google_token:$accountId",
        )
        val edit = prefs.edit()
        keys.forEach {
            edit.remove(it)
            inMemoryFallback.remove(it)
        }
        edit.apply()
    }

    private fun removeKey(key: String) {
        prefs.edit().remove(key).apply()
        inMemoryFallback.remove(key)
    }

    private fun put(key: String, value: String) {
        val encrypted = runCatching { encrypt(value) }.getOrNull()
        if (encrypted != null) {
            prefs.edit().putString(key, encrypted).apply()
        } else {
            inMemoryFallback[key] = value
        }
    }

    private fun get(key: String): String? {
        val stored = prefs.getString(key, null)
        if (stored != null) {
            return runCatching { decrypt(stored) }.getOrNull()
        }
        return inMemoryFallback[key]
    }

    private fun encrypt(plain: String): String {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
        val iv = cipher.iv
        val ciphertext = cipher.doFinal(plain.toByteArray(StandardCharsets.UTF_8))
        val combined = ByteArray(1 + iv.size + ciphertext.size)
        combined[0] = iv.size.toByte()
        System.arraycopy(iv, 0, combined, 1, iv.size)
        System.arraycopy(ciphertext, 0, combined, 1 + iv.size, ciphertext.size)
        return Base64.encodeToString(combined, Base64.NO_WRAP)
    }

    private fun decrypt(encoded: String): String {
        val combined = Base64.decode(encoded, Base64.NO_WRAP)
        val ivLen = combined[0].toInt() and 0xFF
        val iv = combined.copyOfRange(1, 1 + ivLen)
        val ciphertext = combined.copyOfRange(1 + ivLen, combined.size)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(128, iv))
        return String(cipher.doFinal(ciphertext), StandardCharsets.UTF_8)
    }

    private fun getOrCreateKey(): SecretKey {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        (ks.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        gen.init(
            KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        return gen.generateKey()
    }

    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "poste_master_aes_v1"
    }
}
