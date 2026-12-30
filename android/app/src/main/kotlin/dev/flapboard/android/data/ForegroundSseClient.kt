package dev.flapboard.android.data

import dev.flapboard.android.core.FlapboardApiClient
import dev.flapboard.android.core.FlapboardHttp
import dev.flapboard.android.core.PairingConfig
import dev.flapboard.android.core.SseEventDto
import dev.flapboard.android.core.SseResyncDto
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import okhttp3.Call
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import java.io.IOException
import kotlin.coroutines.coroutineContext

/**
 * Foreground SSE client for `GET /v1/events`.
 *
 * Cursor: the hub issues `<epoch>:<seq>` cursors and the client resumes with `since=<epoch>:<seq>`.
 * A `resync_required` frame replaces the cursor with the frame's epoch and head sequence and is
 * reported through [onResync] so callers can refetch state. A clean EOF or error waits with
 * exponential backoff (2s doubling to 30s) before reconnecting, so a server that closes
 * immediately cannot make the client spin. Cancelling the coroutine cancels the in-flight call.
 */
class ForegroundSseClient(
    private val client: OkHttpClient = FlapboardHttp.streaming,
    private val store: CursorStore = MemoryCursorStore(),
) {
    /**
     * Last acknowledged cursor, `<epoch>:<seq>`, or null before the first event. Persisted through
     * [store] so a recreated screen resumes from the same position instead of replaying history.
     */
    var cursor: String?
        get() = store.read()
        private set(value) = store.write(value)

    /** Persistence seam for the SSE cursor. */
    interface CursorStore {
        fun read(): String?
        fun write(value: String?)
    }

    /** In-memory store; the app passes one shared instance so the cursor survives screen recreation. */
    class MemoryCursorStore : CursorStore {
        @Volatile private var value: String? = null
        override fun read(): String? = value
        override fun write(value: String?) {
            this.value = value
        }
    }

    suspend fun stream(
        config: PairingConfig,
        onEvent: suspend (SseEventDto) -> Unit,
        onResync: suspend (SseResyncDto) -> Unit = {},
    ) = withContext(Dispatchers.IO) {
        var backoffMs = INITIAL_BACKOFF_MS
        while (true) {
            coroutineContext.ensureActive()
            val outcome = consume(buildRequest(config), onEvent, onResync)
            coroutineContext.ensureActive()
            if (outcome.healthy) backoffMs = INITIAL_BACKOFF_MS
            delay(backoffMs)
            backoffMs = (backoffMs * 2).coerceAtMost(MAX_BACKOFF_MS)
        }
    }

    private fun buildRequest(config: PairingConfig): Request {
        val base = config.baseUrl.trim().trimEnd('/')
        val since = cursor?.let { "?since=$it" }.orEmpty()
        return Request.Builder()
            .url("$base/v1/events$since")
            .header("Authorization", "Bearer ${config.token}")
            .header("Accept", "text/event-stream")
            .build()
    }

    private suspend fun consume(
        req: Request,
        onEvent: suspend (SseEventDto) -> Unit,
        onResync: suspend (SseResyncDto) -> Unit,
    ): Session {
        val call = client.newCall(req)
        // A watcher child runs on its own thread: when the stream is cancelled it cancels the OkHttp
        // call, which unblocks an execute() or socket read that the stream thread is stuck in.
        return coroutineScope {
            val watcher = launch {
                try {
                    awaitCancellation()
                } finally {
                    call.cancel()
                }
            }
            try {
                readSession(call, onEvent, onResync)
            } catch (_: IOException) {
                Session(healthy = false)
            } finally {
                watcher.cancel()
                call.cancel()
            }
        }
    }

    private suspend fun readSession(
        call: Call,
        onEvent: suspend (SseEventDto) -> Unit,
        onResync: suspend (SseResyncDto) -> Unit,
    ): Session {
        val resp: Response = call.execute()
        return resp.use { r ->
            if (!r.isSuccessful) Session(healthy = false) else readFrames(r, onEvent, onResync)
        }
    }

    private suspend fun readFrames(
        resp: Response,
        onEvent: suspend (SseEventDto) -> Unit,
        onResync: suspend (SseResyncDto) -> Unit,
    ): Session {
        val source = resp.body?.source() ?: return Session(healthy = false)
        var eventName = ""
        val data = StringBuilder()
        while (true) {
            coroutineContext.ensureActive()
            val line = source.readUtf8Line() ?: return Session(healthy = false)
            when {
                line.isEmpty() -> {
                    dispatchFrame(eventName, data.toString(), onEvent, onResync)
                    eventName = ""
                    data.setLength(0)
                }
                line.startsWith("event:") -> eventName = line.removePrefix("event:").trim()
                line.startsWith("data:") -> {
                    if (data.isNotEmpty()) data.append('\n')
                    data.append(line.removePrefix("data:").trimStart())
                }
            }
        }
    }

    private suspend fun dispatchFrame(
        eventName: String,
        data: String,
        onEvent: suspend (SseEventDto) -> Unit,
        onResync: suspend (SseResyncDto) -> Unit,
    ) {
        if (data.isEmpty()) return
        if (eventName == "resync_required") {
            val frame = FlapboardApiClient.parseResyncData(data) ?: return
            cursor = "${frame.epoch}:${frame.headSeq}"
            onResync(frame)
            return
        }
        val ev = FlapboardApiClient.parseSseData(data) ?: return
        if (ev.epoch.isNotEmpty()) cursor = "${ev.epoch}:${ev.seq}"
        onEvent(ev)
    }

    /** [healthy] is true when the server accepted the stream, so the next reconnect starts fresh. */
    private data class Session(val healthy: Boolean)

    companion object {
        private const val INITIAL_BACKOFF_MS = 2_000L
        private const val MAX_BACKOFF_MS = 30_000L
    }
}

/** Process-wide SSE cursor shared by every foreground stream, so a recreated screen resumes in place. */
object AppSseCursor : ForegroundSseClient.CursorStore {
    @Volatile private var value: String? = null
    override fun read(): String? = value
    override fun write(value: String?) {
        this.value = value
    }
}
