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

    @Query("SELECT * FROM outbox_items WHERE status IN ('QUEUED', 'SENDING') ORDER BY createdAtMs ASC, id ASC")
    suspend fun listPendingFifo(): List<OutboxEntity>

    @Query("UPDATE outbox_items SET status = 'QUEUED', lastError = NULL, updatedAtMs = :nowMs WHERE status = 'PAUSED_AUTH'")
    suspend fun resumeAuthPaused(nowMs: Long): Int

    @Query("UPDATE outbox_items SET status = 'QUEUED', lastError = NULL, updatedAtMs = :nowMs WHERE id = :id")
    suspend fun retryItem(id: Long, nowMs: Long)
}
