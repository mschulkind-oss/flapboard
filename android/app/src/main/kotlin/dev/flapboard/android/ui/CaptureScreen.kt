package dev.flapboard.android.ui

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Bundle
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Mic
import androidx.compose.material.icons.automirrored.filled.Send
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.Stop
import androidx.compose.material3.AssistChip
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import dev.flapboard.android.core.DraftValidation
import dev.flapboard.android.core.OutboxItem
import dev.flapboard.android.core.OutboxItemType
import dev.flapboard.android.core.OutboxStatus
import dev.flapboard.android.core.PairingConfig
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CaptureScreen(
    config: PairingConfig?,
    items: List<OutboxItem>,
    autoStartDictation: Boolean,
    onDictationStarted: () -> Unit,
    onEnqueue: suspend (String) -> DraftValidation,
    onRetryItem: suspend (Long) -> Unit,
    onOpenThread: (String) -> Unit,
    onOpenPairing: () -> Unit,
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var draft by remember { mutableStateOf("") }
    var isSending by remember { mutableStateOf(false) }
    var isListening by remember { mutableStateOf(false) }
    var statusMessage by remember { mutableStateOf<String?>(null) }

    val recognizer = remember {
        if (SpeechRecognizer.isRecognitionAvailable(context)) {
            SpeechRecognizer.createSpeechRecognizer(context)
        } else {
            null
        }
    }

    fun startListening() {
        val sr = recognizer ?: run {
            statusMessage = "On-device speech recognition unavailable; use keyboard dictation."
            return
        }
        val intent = Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
        }
        isListening = true
        statusMessage = "Listening…"
        sr.startListening(intent)
    }

    val micPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        if (granted) startListening() else statusMessage = "Microphone permission denied."
    }

    fun toggleMic() {
        if (isListening) {
            recognizer?.stopListening()
            isListening = false
            return
        }
        val granted = ContextCompat.checkSelfPermission(
            context,
            Manifest.permission.RECORD_AUDIO,
        ) == PackageManager.PERMISSION_GRANTED
        if (granted) startListening() else micPermissionLauncher.launch(Manifest.permission.RECORD_AUDIO)
    }

    DisposableEffect(recognizer) {
        recognizer?.setRecognitionListener(
            object : RecognitionListener {
                override fun onReadyForSpeech(params: Bundle?) {}
                override fun onBeginningOfSpeech() {}
                override fun onRmsChanged(rmsdB: Float) {}
                override fun onBufferReceived(buffer: ByteArray?) {}
                override fun onEndOfSpeech() { isListening = false }
                override fun onError(error: Int) {
                    isListening = false
                    statusMessage = "Dictation stopped (code $error)."
                }
                override fun onResults(results: Bundle?) {
                    isListening = false
                    val spoken = results
                        ?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
                        ?.firstOrNull()
                        .orEmpty()
                    if (spoken.isNotBlank()) {
                        draft = if (draft.isBlank()) spoken else "${draft.trimEnd()} $spoken"
                    }
                    statusMessage = null
                }
                override fun onPartialResults(partialResults: Bundle?) {
                    val partial = partialResults
                        ?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
                        ?.firstOrNull()
                        .orEmpty()
                    if (partial.isNotBlank()) {
                        statusMessage = "Hearing: $partial"
                    }
                }
                override fun onEvent(eventType: Int, params: Bundle?) {}
            },
        )
        onDispose { recognizer?.destroy() }
    }

    LaunchedEffect(autoStartDictation) {
        if (autoStartDictation) {
            onDictationStarted()
            if (ContextCompat.checkSelfPermission(context, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                startListening()
            }
        }
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("Flapboard Intake") },
                actions = {
                    IconButton(onClick = onOpenPairing) {
                        Icon(Icons.Default.Settings, contentDescription = "Hub pairing")
                    }
                },
            )
        },
    ) { padding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(padding)
                .padding(16.dp),
        ) {
            if (config == null) {
                Card(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(bottom = 12.dp),
                ) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(12.dp),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text("Not paired yet — drafts queue offline.")
                        TextButton(onClick = onOpenPairing) { Text("Pair") }
                    }
                }
            }

            OutlinedTextField(
                value = draft,
                onValueChange = { draft = it },
                modifier = Modifier
                    .fillMaxWidth()
                    .height(140.dp),
                label = { Text("Dictate or type a note (${config?.intakeProject ?: "inbox"})") },
            )

            statusMessage?.let { msg ->
                Spacer(modifier = Modifier.height(4.dp))
                Text(msg, style = MaterialTheme.typography.bodySmall)
            }

            Spacer(modifier = Modifier.height(8.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Button(
                    onClick = { toggleMic() },
                    modifier = Modifier.weight(1f),
                ) {
                    Icon(
                        if (isListening) Icons.Default.Stop else Icons.Default.Mic,
                        contentDescription = null,
                    )
                    Text(if (isListening) " Stop" else " Dictate")
                }
                Button(
                    onClick = {
                        if (isSending) return@Button
                        isSending = true
                        scope.launch {
                            when (val res = onEnqueue(draft)) {
                                DraftValidation.Valid -> {
                                    draft = ""
                                    statusMessage = "Queued for upload."
                                }
                                DraftValidation.Empty -> statusMessage = "Note is empty."
                                is DraftValidation.TooLarge ->
                                    statusMessage = "Note too large (${res.actualBytes} / ${res.maxBytes} bytes)."
                            }
                            isSending = false
                        }
                    },
                    enabled = !isSending && draft.isNotBlank(),
                    modifier = Modifier.weight(1f),
                ) {
                    Icon(Icons.AutoMirrored.Filled.Send, contentDescription = null)
                    Text(" Queue")
                }
            }

            Spacer(modifier = Modifier.height(16.dp))
            Text("Recent captures", style = MaterialTheme.typography.titleMedium)
            Spacer(modifier = Modifier.height(8.dp))

            val tickets = items.filter { it.itemType == OutboxItemType.TICKET }
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                items(tickets, key = { it.id }) { item ->
                    Card(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable(enabled = !item.remoteTicketId.isNullOrBlank()) {
                                item.remoteTicketId?.let(onOpenThread)
                            },
                    ) {
                        Column(modifier = Modifier.padding(12.dp)) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(
                                    item.remoteDisplayId ?: item.title,
                                    style = MaterialTheme.typography.titleSmall,
                                    modifier = Modifier.weight(1f),
                                )
                                AssistChip(
                                    onClick = {},
                                    label = { Text(statusLabel(item.status)) },
                                )
                            }
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(
                                item.body,
                                style = MaterialTheme.typography.bodySmall,
                                maxLines = 2,
                            )
                            item.lastError?.let { err ->
                                Spacer(modifier = Modifier.height(4.dp))
                                Text(err, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                            }
                            if (item.status == OutboxStatus.PAUSED_AUTH || item.status == OutboxStatus.FAILED_PERMANENT) {
                                TextButton(
                                    onClick = {
                                        if (item.status == OutboxStatus.PAUSED_AUTH) {
                                            onOpenPairing()
                                        } else {
                                            scope.launch { onRetryItem(item.id) }
                                        }
                                    },
                                ) {
                                    Text(if (item.status == OutboxStatus.PAUSED_AUTH) "Re-pair" else "Retry")
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun statusLabel(status: OutboxStatus): String = when (status) {
    OutboxStatus.QUEUED -> "Queued"
    OutboxStatus.SENDING -> "Sending"
    OutboxStatus.SYNCED -> "Synced"
    OutboxStatus.PAUSED_AUTH -> "Auth Paused"
    OutboxStatus.FAILED_PERMANENT -> "Failed"
}
