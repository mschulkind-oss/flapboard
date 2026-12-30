package dev.flapboard.android

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import dev.flapboard.android.core.PairingConfig
import dev.flapboard.android.data.CredentialStore
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.rules.ExternalResource
import org.junit.rules.RuleChain
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/**
 * App-level pairing boundary: a flapboard://pair deep link delivered to a running MainActivity
 * (singleTop -> onNewIntent) must not overwrite stored credentials until the user confirms.
 */
@RunWith(RobolectricTestRunner::class)
class PairingDeepLinkTest {
    private val context = ApplicationProvider.getApplicationContext<Context>()
    private val existing = PairingConfig(baseUrl = "https://old.example", token = "old-token", actor = "human:old")
    private val deepLink = "flapboard://pair?url=https%3A%2F%2Fnew.example&token=new-token&actor=human%3Anew"

    private fun prefs() = context.getSharedPreferences("deeplink_test", Context.MODE_PRIVATE)

    private fun stored(): PairingConfig? = CredentialStore(context) { prefs() }.load()

    private val seed = object : ExternalResource() {
        override fun before() {
            MainActivity.credentialStoreFactory = { CredentialStore(it) { prefs() } }
            CredentialStore(context) { prefs() }.apply { clear() }.save(existing)
        }

        override fun after() {
            MainActivity.credentialStoreFactory = { CredentialStore(it) }
            prefs().edit().clear().commit()
        }
    }

    private val compose = createAndroidComposeRule<MainActivity>()

    @get:Rule
    val chain: RuleChain = RuleChain.outerRule(seed).around(compose)

    private fun deliverDeepLink() {
        val intent = Intent(Intent.ACTION_VIEW, Uri.parse(deepLink))
        compose.runOnUiThread { compose.activity.deliverNewIntentForTest(intent) }
        compose.waitForIdle()
    }

    @Test
    fun deepLinkShowsConfirmationAndCancelKeepsExistingCredentials() {
        deliverDeepLink()
        compose.onNodeWithText("Pair with this hub?").assertExists()
        assertEquals(existing.baseUrl, stored()?.baseUrl)

        compose.onNodeWithText("Cancel").performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Pair with this hub?").assertDoesNotExist()
        assertEquals(existing.baseUrl, stored()?.baseUrl)
        assertEquals(existing.token, stored()?.token)
    }

    @Test
    fun confirmingDeepLinkSavesReplacementCredentials() {
        deliverDeepLink()
        compose.onNodeWithText("Pair with this hub?").assertExists()
        assertEquals(existing.token, stored()?.token)

        compose.onNodeWithText("Pair").performClick()
        compose.waitForIdle()
        val saved = stored()!!
        assertEquals("https://new.example", saved.baseUrl)
        assertEquals("new-token", saved.token)
        assertEquals("human:new", saved.actor)
    }
}
