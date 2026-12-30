package dev.flapboard.android.data

import dev.flapboard.android.core.PairingConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.concurrent.TimeUnit

class ForegroundSseClientTest {
    private lateinit var server: MockWebServer

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun resyncFrameReplacesCursorAndResumesFromEpochSeq() = runBlocking {
        // First connection: resync_required then clean EOF. Second: one real event then EOF.
        server.enqueue(
            MockResponse()
                .setHeader("Content-Type", "text/event-stream")
                .setBody("event: resync_required\ndata: {\"epoch\":\"e2\",\"head_seq\":40}\n\n"),
        )
        server.enqueue(
            MockResponse()
                .setHeader("Content-Type", "text/event-stream")
                .setBody("data: {\"seq\":41,\"epoch\":\"e2\",\"type\":\"ticket.updated\",\"ticket_id\":\"TILLR-1\"}\n\n"),
        )

        val client = ForegroundSseClient(OkHttpClient.Builder().build(), ForegroundSseClient.MemoryCursorStore())
        val config = PairingConfig(baseUrl = server.url("/").toString(), token = "tok")
        val events = mutableListOf<String>()
        val resyncs = mutableListOf<String>()

        val job = launch(Dispatchers.Default) {
            client.stream(
                config = config,
                onEvent = { events.add(it.ticketId) },
                onResync = { resyncs.add("${it.epoch}:${it.headSeq}") },
            )
        }
        withTimeout(15_000) {
            while (events.isEmpty()) delay(20)
        }
        job.cancel()

        assertEquals(listOf("e2:40"), resyncs)
        assertEquals(listOf("TILLR-1"), events)
        assertEquals("e2:41", client.cursor)

        // The initial connect has no cursor; the reconnect resumes from the resync cursor.
        val first = server.takeRequest(1, TimeUnit.SECONDS)!!
        assertTrue(first.path!!.endsWith("/v1/events"))
        val second = server.takeRequest(5, TimeUnit.SECONDS)!!
        assertTrue("reconnect should resume from epoch:seq, was ${second.path}", second.path!!.contains("since=e2:40"))
    }

    @Test
    fun cancellingABlockedStreamReturnsPromptly() = runBlocking {
        // Headers arrive, then the body stalls: the read blocks until the call is cancelled.
        server.enqueue(
            MockResponse()
                .setHeader("Content-Type", "text/event-stream")
                .setBody("data: {\"seq\":1,\"epoch\":\"e1\",\"ticket_id\":\"TILLR-9\"}\n\n")
                .throttleBody(1, 1, TimeUnit.SECONDS),
        )
        val client = ForegroundSseClient(OkHttpClient.Builder().build(), ForegroundSseClient.MemoryCursorStore())
        val config = PairingConfig(baseUrl = server.url("/").toString(), token = "tok")
        val job = launch(Dispatchers.Default) { client.stream(config, onEvent = {}) }
        delay(300)
        job.cancel()
        withTimeout(3_000) { job.join() }
        assertTrue(job.isCancelled)
    }

    @Test
    fun cleanEofBacksOffInsteadOfSpinning() = runBlocking {
        // Each connection is accepted and closed without any frame (a clean EOF).
        repeat(5) {
            server.enqueue(MockResponse().setHeader("Content-Type", "text/event-stream").setBody(""))
        }
        val client = ForegroundSseClient(OkHttpClient.Builder().build(), ForegroundSseClient.MemoryCursorStore())
        val config = PairingConfig(baseUrl = server.url("/").toString(), token = "tok")
        val job = launch(Dispatchers.Default) { client.stream(config, onEvent = {}) }
        delay(1_500)
        job.cancel()
        // With 2s initial backoff, a 1.5s window yields the first connection and no reconnect.
        assertEquals(1, server.requestCount)
    }
}
