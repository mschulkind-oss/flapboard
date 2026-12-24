package dev.flapboard.android.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import dev.flapboard.android.core.ApiResult
import dev.flapboard.android.core.FlapboardApiClient
import dev.flapboard.android.core.OutboxEngine
import dev.flapboard.android.core.PairingConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PairingScreen(
    initial: PairingConfig?,
    onSave: suspend (PairingConfig) -> Unit,
    onBack: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val api = remember { FlapboardApiClient() }
    var baseUrl by remember { mutableStateOf(initial?.baseUrl.orEmpty()) }
    var token by remember { mutableStateOf(initial?.token.orEmpty()) }
    var actor by remember { mutableStateOf(initial?.actor ?: "human:owner") }
    var project by remember { mutableStateOf(initial?.intakeProject ?: "inbox") }
    var pairingUri by remember { mutableStateOf("") }
    var statusMessage by remember { mutableStateOf<String?>(null) }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("Pair with Hub") },
                navigationIcon = {
                    IconButton(onClick = onBack) {
                        Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "Back")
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
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            OutlinedTextField(
                value = pairingUri,
                onValueChange = { raw ->
                    pairingUri = raw
                    OutboxEngine.parsePairingUri(raw)?.let { parsed ->
                        baseUrl = parsed.baseUrl
                        token = parsed.token
                        actor = parsed.actor
                        project = parsed.intakeProject
                        statusMessage = "Parsed pairing URI."
                    }
                },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("Optional: paste flapboard://pair?… URI") },
                singleLine = true,
            )

            OutlinedTextField(
                value = baseUrl,
                onValueChange = { baseUrl = it },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("Hub base URL (Tailscale / DDNS / LAN)") },
                singleLine = true,
            )
            OutlinedTextField(
                value = token,
                onValueChange = { token = it },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("Bearer token") },
                visualTransformation = PasswordVisualTransformation(),
                singleLine = true,
            )
            OutlinedTextField(
                value = actor,
                onValueChange = { actor = it },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("Actor (e.g. human:matt)") },
                singleLine = true,
            )
            OutlinedTextField(
                value = project,
                onValueChange = { project = it },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("Intake line (default: inbox)") },
                singleLine = true,
            )

            statusMessage?.let {
                Text(it, style = MaterialTheme.typography.bodySmall)
            }

            Spacer(modifier = Modifier.height(4.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                OutlinedButton(
                    onClick = {
                        scope.launch {
                            statusMessage = "Checking connection…"
                            val res = withContext(Dispatchers.IO) {
                                api.checkConnection(baseUrl, token)
                            }
                            statusMessage = when (res) {
                                is ApiResult.Ok -> "Connected (HTTP ${res.statusCode})."
                                is ApiResult.HttpError -> "Hub returned ${res.statusCode}: ${res.message}"
                                is ApiResult.NetworkError -> "Network error: ${res.message}"
                            }
                        }
                    },
                    modifier = Modifier.weight(1f),
                    enabled = baseUrl.isNotBlank() && token.isNotBlank(),
                ) {
                    Text("Test")
                }
                Button(
                    onClick = {
                        scope.launch {
                            onSave(
                                PairingConfig(
                                    baseUrl = baseUrl.trim().trimEnd('/'),
                                    token = token.trim(),
                                    actor = actor.trim().ifEmpty { "human:owner" },
                                    intakeProject = project.trim().ifEmpty { "inbox" },
                                ),
                            )
                            onBack()
                        }
                    },
                    modifier = Modifier.weight(1f),
                    enabled = baseUrl.isNotBlank() && token.isNotBlank(),
                ) {
                    Text("Save & Resume")
                }
            }
        }
    }
}
