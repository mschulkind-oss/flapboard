package dev.flapboard.android.data

import dev.flapboard.android.core.FlapboardApiClient
import dev.flapboard.android.core.PairingConfig
import dev.flapboard.android.core.SseEventDto
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.IOException
import java.util.concurrent.TimeUnit

/**
 * Lightweight foreground SSE client for `GET /v1/events`.
 * Automatically reconnects with backoff while the coroutine scope stays active.
 */
class ForegroundSseClient(
    private val client: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .build(),
) {
    private var lastSeq: Long = 0

    suspend fun stream(
        config: PairingConfig,
        onEvent: suspend (SseEventDto) -> Unit,
    ) = withContext(Dispatchers.IO) {
        var backoffMs = 2_000L
        while (currentCoroutineContext().isActive) {
            val url = "${config.baseUrl.trimEnd('/')}/v1/events?since=$lastSeq"
            val req = Request.Builder()
                .url(url)
                .header("Authorization", "Bearer ${config.token}")
                .header("Accept", "text/event-stream")
                .build()
            try {
                client.newCall(req).execute().use { resp ->
                    if (!resp.isSuccessful) {
                        delay(backoffMs)
                        backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
                        return@use
                    }
                    backoffMs = 2_000L
                    val source = resp.body?.source() ?: return@use
                    while (currentCoroutineContext().isActive && !source.exhausted()) {
                        val line = source.readUtf8Line() ?: break
                        if (line.startsWith("data:")) {
                            val ev = FlapboardApiClient.parseSseData(line.removePrefix("data:"))
                            if (ev != null) {
                                if (ev.seq > lastSeq) lastSeq = ev.seq
                                onEvent(ev)
                            }
                        }
                    }
                }
            } catch (_: IOException) {
                delay(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
            }
        }
    }
}
