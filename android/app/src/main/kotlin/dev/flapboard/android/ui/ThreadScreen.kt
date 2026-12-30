package dev.flapboard.android.ui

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
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.automirrored.filled.Send
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import androidx.compose.ui.unit.dp
import dev.flapboard.android.core.ApiResult
import dev.flapboard.android.core.DraftValidation
import dev.flapboard.android.core.FlapboardApiClient
import dev.flapboard.android.core.PairingConfig
import dev.flapboard.android.core.TicketDetailDto
import dev.flapboard.android.data.AppSseCursor
import dev.flapboard.android.data.ForegroundSseClient
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ThreadScreen(
    ticketId: String,
    config: PairingConfig?,
    onEnqueueReply: suspend (String, String) -> DraftValidation,
    onBack: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val api = remember { FlapboardApiClient() }
    val sse = remember { ForegroundSseClient(store = AppSseCursor) }
    var detail by remember { mutableStateOf<TicketDetailDto?>(null) }
    var reply by remember { mutableStateOf("") }
    var statusMessage by remember { mutableStateOf<String?>(null) }
    var isSending by remember { mutableStateOf(false) }

    suspend fun refresh() {
        val c = config ?: return
        val res = withContext(Dispatchers.IO) { api.getTicket(c.baseUrl, c.token, ticketId) }
        when (res) {
            is ApiResult.Ok -> {
                detail = res.value
                statusMessage = null
            }
            is ApiResult.HttpError -> statusMessage = "Refresh failed: ${res.message}"
            is ApiResult.NetworkError -> statusMessage = "Offline: ${res.message}"
        }
    }

    val lifecycleOwner = LocalLifecycleOwner.current
    LaunchedEffect(ticketId, config) {
        refresh()
        val c = config ?: return@LaunchedEffect
        // Stream only while the screen is STARTED; the SSE cursor survives a background/foreground cycle.
        lifecycleOwner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            sse.stream(
                config = c,
                onEvent = { ev ->
                    // Match the route ID, the fetched canonical ID, and any prior IDs after a move.
                    val known = setOfNotNull(ticketId, detail?.id) + detail?.aliases.orEmpty()
                    if (known.any { it.equals(ev.ticketId, ignoreCase = true) }) refresh()
                },
                onResync = { refresh() },
            )
        }
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(detail?.displayId ?: ticketId) },
                navigationIcon = {
                    IconButton(onClick = onBack) {
                        Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "Back")
                    }
                },
                actions = {
                    IconButton(onClick = { scope.launch { refresh() } }) {
                        Icon(Icons.Default.Refresh, contentDescription = "Refresh")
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
            detail?.let { tk ->
                Text(tk.title, style = MaterialTheme.typography.titleMedium)
                Spacer(modifier = Modifier.height(4.dp))
                Text("${tk.project} · ${tk.status}", style = MaterialTheme.typography.labelMedium)
                Spacer(modifier = Modifier.height(8.dp))
                Text(tk.body, style = MaterialTheme.typography.bodyMedium)
            } ?: Text("Loading $ticketId…")

            statusMessage?.let {
                Spacer(modifier = Modifier.height(6.dp))
                Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            }

            Spacer(modifier = Modifier.height(12.dp))
            LazyColumn(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                items(detail?.comments.orEmpty(), key = { it.id }) { comment ->
                    Card(modifier = Modifier.fillMaxWidth()) {
                        Column(modifier = Modifier.padding(12.dp)) {
                            Text(comment.author, style = MaterialTheme.typography.labelSmall)
                            Spacer(modifier = Modifier.height(4.dp))
                            Text(comment.body, style = MaterialTheme.typography.bodyMedium)
                        }
                    }
                }
            }

            Spacer(modifier = Modifier.height(8.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                OutlinedTextField(
                    value = reply,
                    onValueChange = { reply = it },
                    modifier = Modifier.weight(1f),
                    label = { Text("Reply") },
                    maxLines = 4,
                )
                Button(
                    onClick = {
                        if (isSending) return@Button
                        isSending = true
                        scope.launch {
                            when (val res = onEnqueueReply(ticketId, reply)) {
                                DraftValidation.Valid -> {
                                    reply = ""
                                    statusMessage = "Reply queued."
                                }
                                DraftValidation.Empty -> statusMessage = "Reply is empty."
                                is DraftValidation.TooLarge ->
                                    statusMessage = "Reply too large (${res.actualBytes} / ${res.maxBytes} bytes)."
                            }
                            isSending = false
                        }
                    },
                    enabled = !isSending && reply.isNotBlank(),
                ) {
                    Icon(Icons.AutoMirrored.Filled.Send, contentDescription = "Send reply")
                }
            }
        }
    }
}
