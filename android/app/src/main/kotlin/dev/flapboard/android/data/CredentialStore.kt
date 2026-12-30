package dev.flapboard.android.data

import android.content.Context
import android.content.SharedPreferences
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKey
import dev.flapboard.android.core.PairingConfig
import java.io.IOException
import java.security.GeneralSecurityException

/**
 * Android Keystore-backed storage for the Flapboard hub URL and scoped bearer token.
 * Credentials are never logged.
 */
class CredentialStore(
    private val context: Context,
    private val openPrefs: (Context) -> SharedPreferences = ::encryptedPrefs,
) {
    private val prefs: SharedPreferences = openOrRecover()

    /**
     * Opens the encrypted prefs. If the Keystore master key or the ciphertext is unreadable
     * (for example after a device restore or a Keystore wipe), the stored credentials are
     * discarded and the store is recreated so the app can re-pair instead of crashing.
     */
    private fun openOrRecover(): SharedPreferences =
        try {
            openPrefs(context)
        } catch (_: GeneralSecurityException) {
            recover()
        } catch (_: IOException) {
            recover()
        } catch (_: RuntimeException) {
            recover()
        }

    private fun recover(): SharedPreferences {
        context.deleteSharedPreferences(PREFS_NAME)
        return openPrefs(context)
    }

    fun load(): PairingConfig? {
        val url = prefs.getString(KEY_BASE_URL, null)?.trim().orEmpty()
        val token = prefs.getString(KEY_TOKEN, null)?.trim().orEmpty()
        if (url.isEmpty() || token.isEmpty()) return null
        val actor = prefs.getString(KEY_ACTOR, null)?.takeIf { it.isNotBlank() } ?: "human:owner"
        val project = prefs.getString(KEY_PROJECT, null)?.takeIf { it.isNotBlank() } ?: "inbox"
        return PairingConfig(baseUrl = url, token = token, actor = actor, intakeProject = project)
    }

    fun save(config: PairingConfig) {
        prefs.edit()
            .putString(KEY_BASE_URL, config.baseUrl.trim().trimEnd('/'))
            .putString(KEY_TOKEN, config.token.trim())
            .putString(KEY_ACTOR, config.actor.trim().ifEmpty { "human:owner" })
            .putString(KEY_PROJECT, config.intakeProject.trim().ifEmpty { "inbox" })
            .apply()
    }

    fun clear() {
        prefs.edit().clear().apply()
    }

    companion object {
        /** Production store: AES256-GCM values under a Keystore-backed master key. */
        fun encryptedPrefs(context: Context): SharedPreferences = EncryptedSharedPreferences.create(
            context,
            PREFS_NAME,
            MasterKey.Builder(context)
                .setKeyScheme(MasterKey.KeyScheme.AES256_GCM)
                .build(),
            EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
            EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM,
        )

        private const val PREFS_NAME = "flapboard_credentials"
        private const val KEY_BASE_URL = "base_url"
        private const val KEY_TOKEN = "token"
        private const val KEY_ACTOR = "actor"
        private const val KEY_PROJECT = "intake_project"
    }
}
