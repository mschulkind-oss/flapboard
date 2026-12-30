package dev.flapboard.android.data

import android.content.Context
import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import androidx.work.ListenableWorker
import androidx.work.testing.TestListenableWorkerBuilder
import dev.flapboard.android.core.FlapboardApiClient
import dev.flapboard.android.core.PairingConfig
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class OutboxSyncWorkerTest {
    private lateinit var server: MockWebServer
    private lateinit var context: Context
    private lateinit var db: OutboxDatabase

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        context = ApplicationProvider.getApplicationContext()
        db = Room.inMemoryDatabaseBuilder(context, OutboxDatabase::class.java)
            .allowMainThreadQueries()
            .build()
        // The worker resolves the database through the singleton, so point it at this one.
        OutboxDatabase.overrideForTest(db)
        val config = PairingConfig(baseUrl = server.url("/").toString(), token = "tok")
        OutboxSyncWorker.credentialsLoader = { config }
        OutboxSyncWorker.apiFactory = { FlapboardApiClient(OkHttpClient.Builder().build()) }
    }

    @After
    fun tearDown() {
        OutboxSyncWorker.credentialsLoader = { CredentialStore(it).load() }
        OutboxSyncWorker.apiFactory = { FlapboardApiClient() }
        OutboxDatabase.overrideForTest(null)
        db.close()
        server.shutdown()
    }

    private fun queue(key: String, createdAtMs: Long) = runBlocking { db.outboxDao().insert(
        OutboxEntity(
            idempotencyKey = key,
            itemType = "TICKET",
            payloadKind = "TEXT",
            targetProject = "inbox",
            ticketId = null,
            parentCommentId = null,
            title = "t-$key",
            body = "b-$key",
            status = "QUEUED",
            attemptCount = 0,
            lastError = null,
            remoteTicketId = null,
            remoteDisplayId = null,
            createdAtMs = createdAtMs,
            updatedAtMs = createdAtMs,
        ),
    ) }

    private fun statusOf(id: Long): String? = runBlocking { db.outboxDao().getById(id)?.status }

    private fun runWorker(): ListenableWorker.Result =
        TestListenableWorkerBuilder<OutboxSyncWorker>(context).build().startWork().get(20, TimeUnit.SECONDS)

    @Test
    fun unauthorizedPausesWholeQueueAfterOneRequest() {
        val ids = listOf(queue("a", 1L), queue("b", 2L), queue("c", 3L))
        server.enqueue(MockResponse().setResponseCode(401).setBody("{\"error\":\"unauthorized\"}"))

        assertEquals(ListenableWorker.Result.success(), runWorker())

        // Only the first row was sent; the 401 paused the rest in one batch without further requests.
        assertEquals(1, server.requestCount)
        ids.forEach { assertEquals("PAUSED_AUTH", statusOf(it)) }
    }

    @Test
    fun concurrentWorkersSendEachRowExactlyOnce() {
        val ids = (1..4).map { queue("k$it", it.toLong()) }
        repeat(ids.size) { i ->
            server.enqueue(
                MockResponse().setResponseCode(201).setBody(
                    "{\"id\":\"TILLR-$i\",\"display_id\":\"TILLR-$i\",\"project\":\"inbox\"}",
                ),
            )
        }
        val pool = Executors.newFixedThreadPool(2)
        val futures = (1..2).map { pool.submit<ListenableWorker.Result> { runWorker() } }
        futures.forEach { it.get(30, TimeUnit.SECONDS) }
        pool.shutdown()

        // Two workers race over the same queue; each row is claimed once, so four requests total.
        assertEquals(ids.size, server.requestCount)
        ids.forEach { assertEquals("SYNCED", statusOf(it)) }
    }
}
