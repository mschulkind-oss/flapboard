package dev.flapboard.android.data

import android.content.Context
import android.content.SharedPreferences
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKey
import dev.flapboard.android.core.PairingConfig

/**
 * Android Keystore-backed storage for the Flapboard hub URL and scoped bearer token.
 * Credentials are never logged.
 */
class CredentialStore(context: Context) {
    private val prefs: SharedPreferences = EncryptedSharedPreferences.create(
        context,
        PREFS_NAME,
        MasterKey.Builder(context)
            .setKeyScheme(MasterKey.KeyScheme.AES256_GCM)
            .build(),
        EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
        EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM,
    )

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
        private const val PREFS_NAME = "flapboard_credentials"
        private const val KEY_BASE_URL = "base_url"
        private const val KEY_TOKEN = "token"
        private const val KEY_ACTOR = "actor"
        private const val KEY_PROJECT = "intake_project"
    }
}
