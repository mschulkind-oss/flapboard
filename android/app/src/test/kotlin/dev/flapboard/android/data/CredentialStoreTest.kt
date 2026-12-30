package dev.flapboard.android.data

import android.content.Context
import android.content.SharedPreferences
import androidx.test.core.app.ApplicationProvider
import dev.flapboard.android.core.PairingConfig
import java.security.GeneralSecurityException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/** Uses plain prefs through the store's seam; the Keystore-backed factory needs a device. */
@RunWith(RobolectricTestRunner::class)
class CredentialStoreTest {
    private val context = ApplicationProvider.getApplicationContext<Context>()

    private fun plainPrefs(name: String): SharedPreferences =
        context.getSharedPreferences(name, Context.MODE_PRIVATE)

    @Test
    fun saveThenLoadRoundTripsAndTrimsTrailingSlash() {
        val store = CredentialStore(context) { plainPrefs("rt") }
        store.save(PairingConfig(baseUrl = "https://hub.example/", token = " tok ", actor = "human:me"))
        val loaded = CredentialStore(context) { plainPrefs("rt") }.load()!!
        assertEquals("https://hub.example", loaded.baseUrl)
        assertEquals("tok", loaded.token)
        assertEquals("human:me", loaded.actor)
    }

    @Test
    fun clearRemovesCredentials() {
        val store = CredentialStore(context) { plainPrefs("clr") }
        store.save(PairingConfig(baseUrl = "https://hub.example", token = "tok"))
        store.clear()
        assertNull(CredentialStore(context) { plainPrefs("clr") }.load())
    }

    @Test
    fun keystoreFailureDiscardsStoreAndRecoversUsable() {
        var calls = 0
        val store = CredentialStore(context) {
            calls++
            // First open fails like a lost Keystore key; the recreated store must work.
            if (calls == 1) throw GeneralSecurityException("keystore lost")
            plainPrefs("recover")
        }
        assertNull(store.load())
        store.save(PairingConfig(baseUrl = "https://hub.example", token = "new"))
        assertEquals("new", store.load()!!.token)
        assertEquals(2, calls)
    }
}
