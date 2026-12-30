package dev.flapboard.android.data

import androidx.room.Dao
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.Query
import androidx.room.Update
import kotlinx.coroutines.flow.Flow

@Dao
interface OutboxDao {
    @Insert(onConflict = OnConflictStrategy.IGNORE)
    suspend fun insert(entity: OutboxEntity): Long

    @Update
    suspend fun update(entity: OutboxEntity)

    @Query("SELECT * FROM outbox_items ORDER BY createdAtMs DESC, id DESC")
    fun observeAll(): Flow<List<OutboxEntity>>

    @Query("SELECT * FROM outbox_items WHERE id = :id")
    suspend fun getById(id: Long): OutboxEntity?

    /** Oldest QUEUED row id, FIFO. Used by the worker drain loop. */
    @Query("SELECT id FROM outbox_items WHERE status = 'QUEUED' ORDER BY createdAtMs ASC, id ASC LIMIT 1")
    suspend fun nextQueuedId(): Long?

    /**
     * Atomic claim: moves one row QUEUED -> SENDING. Returns 1 when this caller won the claim,
     * 0 when the row was already claimed or changed state. Never read-then-write.
     */
    @Query("UPDATE outbox_items SET status = 'SENDING', updatedAtMs = :nowMs WHERE id = :id AND status = 'QUEUED'")
    suspend fun claim(id: Long, nowMs: Long): Int

    /**
     * Startup recovery: only rows whose claim is older than [staleBeforeMs] go back to QUEUED.
     * A SENDING row claimed by a live worker is left untouched, so overlapping runs never
     * re-send a row another worker is still delivering. `updatedAtMs` is the claim time.
     */
    @Query(
        "UPDATE outbox_items SET status = 'QUEUED', updatedAtMs = :nowMs " +
            "WHERE status = 'SENDING' AND updatedAtMs < :staleBeforeMs",
    )
    suspend fun recoverInterruptedSending(nowMs: Long, staleBeforeMs: Long): Int

    /** Batch auth pause: every still-QUEUED row becomes PAUSED_AUTH in one statement. */
    @Query(
        "UPDATE outbox_items SET status = 'PAUSED_AUTH', lastError = :message, updatedAtMs = :nowMs " +
            "WHERE status = 'QUEUED'",
    )
    suspend fun pauseAllQueued(message: String, nowMs: Long): Int

    @Query("UPDATE outbox_items SET status = 'QUEUED', lastError = NULL, updatedAtMs = :nowMs WHERE status = 'PAUSED_AUTH'")
    suspend fun resumeAuthPaused(nowMs: Long): Int

    @Query("UPDATE outbox_items SET status = 'QUEUED', lastError = NULL, updatedAtMs = :nowMs WHERE id = :id")
    suspend fun retryItem(id: Long, nowMs: Long)
}
