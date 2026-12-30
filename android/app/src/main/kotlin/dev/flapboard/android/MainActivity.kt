package dev.flapboard.android

import android.content.Context
import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.lifecycle.lifecycleScope
import dev.flapboard.android.core.OutboxEngine
import dev.flapboard.android.core.PairingConfig
import dev.flapboard.android.data.CredentialStore
import dev.flapboard.android.data.OutboxDatabase
import dev.flapboard.android.data.OutboxRepository
import dev.flapboard.android.ui.CaptureScreen
import dev.flapboard.android.ui.PairingScreen
import dev.flapboard.android.ui.ThreadScreen
import kotlinx.coroutines.launch

@Composable
internal fun PairingConfirmDialog(
    candidate: PairingConfig,
    onConfirm: () -> Unit,
    onDismiss: () -> Unit,
) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Pair with this hub?") },
        text = {
            Text(
                "Hub: ${candidate.baseUrl}\n" +
                    "Actor: ${candidate.actor}\n" +
                    "Intake line: ${candidate.intakeProject}\n\n" +
                    "Only pair with a hub you control. Pairing replaces the current credentials.",
            )
        },
        confirmButton = { TextButton(onClick = onConfirm) { Text("Pair") } },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

private sealed interface Screen {
    data object Capture : Screen
    data object Pairing : Screen
    data class Thread(val ticketId: String) : Screen
}

class MainActivity : ComponentActivity() {
    private lateinit var credentials: CredentialStore
    private lateinit var repository: OutboxRepository
    private val autoDictateState = mutableStateOf(false)
    private val configState = mutableStateOf<PairingConfig?>(null)
    /** A parsed flapboard://pair URI waiting for explicit user confirmation before it is saved. */
    private val pendingPairingState = mutableStateOf<PairingConfig?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        credentials = credentialStoreFactory(applicationContext)
        repository = OutboxRepository(
            applicationContext,
            OutboxDatabase.getInstance(applicationContext).outboxDao(),
        )
        configState.value = credentials.load()
        handleIntent(intent)

        setContent {
            MaterialTheme(colorScheme = darkColorScheme()) {
                val items by repository.observeAll().collectAsState(initial = emptyList())
                var screen by remember { mutableStateOf<Screen>(Screen.Capture) }
                val currentConfig by configState
                val startDictation by autoDictateState
                val pendingPairing by pendingPairingState

                when (val s = screen) {
                    Screen.Capture -> CaptureScreen(
                        config = currentConfig,
                        items = items,
                        autoStartDictation = startDictation,
                        onDictationStarted = { autoDictateState.value = false },
                        onEnqueue = { body ->
                            repository.enqueueTicketDraft(
                                targetProject = currentConfig?.intakeProject ?: "inbox",
                                body = body,
                            )
                        },
                        onRetryItem = { id -> repository.retryItem(id) },
                        onOpenThread = { id -> screen = Screen.Thread(id) },
                        onOpenPairing = { screen = Screen.Pairing },
                    )
                    Screen.Pairing -> PairingScreen(
                        initial = currentConfig,
                        onSave = { updated ->
                            credentials.save(updated)
                            configState.value = updated
                            repository.resumeAuthPausedAndSync()
                        },
                        onBack = { screen = Screen.Capture },
                    )
                    is Screen.Thread -> ThreadScreen(
                        ticketId = s.ticketId,
                        config = currentConfig,
                        onEnqueueReply = { id, body ->
                            repository.enqueueCommentDraft(ticketId = id, body = body)
                        },
                        onBack = { screen = Screen.Capture },
                    )
                }
                pendingPairing?.let { candidate ->
                    PairingConfirmDialog(
                        candidate = candidate,
                        onConfirm = {
                            pendingPairingState.value = null
                            credentials.save(candidate)
                            configState.value = candidate
                            lifecycleScope.launch { repository.resumeAuthPausedAndSync() }
                        },
                        onDismiss = { pendingPairingState.value = null },
                    )
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleIntent(intent)
    }

    /** Test seam: exercises the singleTop onNewIntent path without exposing it publicly. */
    internal fun deliverNewIntentForTest(intent: Intent) = onNewIntent(intent)

    private fun handleIntent(intent: Intent?) {
        if (intent == null) return
        if (intent.action == ACTION_QUICK_CAPTURE || intent.getBooleanExtra(EXTRA_START_DICTATION, false)) {
            autoDictateState.value = true
        }
        intent.data?.toString()?.let { raw ->
            // Never persist a pairing URI from an external caller without explicit confirmation.
            OutboxEngine.parsePairingUri(raw)?.let { parsed -> pendingPairingState.value = parsed }
        }
    }

    companion object {
        /** Test seam: lets instrumented/Robolectric tests back credentials with plain prefs. */
        internal var credentialStoreFactory: (Context) -> CredentialStore = { CredentialStore(it) }
        const val ACTION_QUICK_CAPTURE = "dev.flapboard.android.ACTION_QUICK_CAPTURE"
        const val EXTRA_START_DICTATION = "start_dictation"
    }
}
