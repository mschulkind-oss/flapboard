package dev.flapboard.android.data

import android.content.Context
import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class OutboxDaoTest {
    private lateinit var db: OutboxDatabase
    private lateinit var dao: OutboxDao

    @Before
    fun setUp() {
        val context = ApplicationProvider.getApplicationContext<Context>()
        db = Room.inMemoryDatabaseBuilder(context, OutboxDatabase::class.java)
            .allowMainThreadQueries()
            .build()
        dao = db.outboxDao()
    }

    @After
    fun tearDown() {
        db.close()
    }

    private fun row(key: String, createdAtMs: Long, status: String = "QUEUED") = OutboxEntity(
        idempotencyKey = key,
        itemType = "TICKET",
        payloadKind = "TEXT",
        targetProject = "inbox",
        ticketId = null,
        parentCommentId = null,
        title = "t-$key",
        body = "b-$key",
        status = status,
        attemptCount = 0,
        lastError = null,
        remoteTicketId = null,
        remoteDisplayId = null,
        createdAtMs = createdAtMs,
        updatedAtMs = createdAtMs,
    )

    @Test
    fun claimIsExclusiveSoARowIsSentOnce() = runBlocking {
        val id = dao.insert(row("k1", 1L))
        assertEquals(1, dao.claim(id, 2L))
        // A second worker racing on the same row loses the conditional update.
        assertEquals(0, dao.claim(id, 3L))
        assertEquals("SENDING", dao.getById(id)!!.status)
    }

    @Test
    fun recoveryOnlyRequeuesStaleSendingRows() = runBlocking {
        val stale = dao.insert(row("stale", 1L))
        val live = dao.insert(row("live", 2L))
        dao.claim(stale, 100L)
        dao.claim(live, 900L)
        // Only the claim older than the lease cutoff (500) is abandoned; the live claim is untouched.
        assertEquals(1, dao.recoverInterruptedSending(nowMs = 1_000L, staleBeforeMs = 500L))
        assertEquals("QUEUED", dao.getById(stale)!!.status)
        assertEquals("SENDING", dao.getById(live)!!.status)
    }

    @Test
    fun nextQueuedIdIsFifoAndSkipsClaimedRows() = runBlocking {
        val first = dao.insert(row("old", 1L))
        dao.insert(row("new", 5L))
        assertEquals(first, dao.nextQueuedId())
        dao.claim(first, 2L)
        assertEquals(false, dao.nextQueuedId() == first)
    }

    @Test
    fun authPauseOnlyTouchesQueuedRows() = runBlocking {
        val queued = dao.insert(row("q", 1L))
        val sending = dao.insert(row("s", 2L, status = "SENDING"))
        val synced = dao.insert(row("y", 3L, status = "SYNCED"))
        assertEquals(1, dao.pauseAllQueued("auth", 4L))
        assertEquals("PAUSED_AUTH", dao.getById(queued)!!.status)
        assertEquals("SENDING", dao.getById(sending)!!.status)
        assertEquals("SYNCED", dao.getById(synced)!!.status)
    }

    @Test
    fun staleSendingRowIsRecoveredOnStartupRunAfterLease() = runBlocking {
        val inFlight = dao.insert(row("f", 1L))
        dao.claim(inFlight, 1L)
        // A worker that died long ago leaves its claim behind; the next run reclaims it.
        assertEquals(1, dao.recoverInterruptedSending(nowMs = 10_000L, staleBeforeMs = 5_000L))
        assertEquals("QUEUED", dao.getById(inFlight)!!.status)
    }
}
