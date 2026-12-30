package dev.flapboard.android

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import dev.flapboard.android.core.PairingConfig
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.junit.Assert.assertEquals

@RunWith(RobolectricTestRunner::class)
class PairingConfirmDialogTest {
    @get:Rule
    val compose = createComposeRule()

    private val candidate = PairingConfig(baseUrl = "https://hub.example", token = "t", actor = "human:me")

    @Test
    fun showsHubDetailsAndConfirmsOnlyWhenTapped() {
        var confirmed = 0
        var dismissed = 0
        compose.setContent {
            PairingConfirmDialog(
                candidate = candidate,
                onConfirm = { confirmed++ },
                onDismiss = { dismissed++ },
            )
        }
        compose.onNodeWithText("Pair with this hub?").assertExists()
        compose.onNodeWithText("Hub: https://hub.example", substring = true).assertExists()
        assertEquals(0, confirmed)

        compose.onNodeWithText("Pair").performClick()
        assertEquals(1, confirmed)
        assertEquals(0, dismissed)
    }
}
