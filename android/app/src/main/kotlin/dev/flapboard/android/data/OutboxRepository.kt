package dev.flapboard.android.data

import android.content.Context
import dev.flapboard.android.core.DraftPayloadKind
import dev.flapboard.android.core.DraftValidation
import dev.flapboard.android.core.OutboxEngine
import dev.flapboard.android.core.OutboxItem
import dev.flapboard.android.core.OutboxItemType
import dev.flapboard.android.core.OutboxStatus
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.map

/**
 * Single writer for the local Room offline outbox.
 * Enqueues WorkManager sync immediately after persisting each draft.
 */
class OutboxRepository(
    private val context: Context,
    private val dao: OutboxDao,
) {
    fun observeAll(): Flow<List<OutboxItem>> =
        dao.observeAll().map { rows -> rows.map(OutboxEntity::toModel) }

    suspend fun enqueueTicketDraft(
        targetProject: String,
        body: String,
        payloadKind: DraftPayloadKind = DraftPayloadKind.TEXT,
    ): DraftValidation {
        val validation = OutboxEngine.validateDraft(body)
        if (validation !is DraftValidation.Valid) return validation
        val now = System.currentTimeMillis()
        val item = OutboxItem(
            idempotencyKey = OutboxEngine.newIdempotencyKey(),
            itemType = OutboxItemType.TICKET,
            payloadKind = payloadKind,
            targetProject = targetProject.ifBlank { "inbox" },
            title = OutboxEngine.deriveTitle(body),
            body = body.trim(),
            status = OutboxStatus.QUEUED,
            createdAtMs = now,
            updatedAtMs = now,
        )
        dao.insert(OutboxEntity.fromModel(item))
        OutboxSyncWorker.enqueueImmediate(context)
        return DraftValidation.Valid
    }

    suspend fun enqueueCommentDraft(
        ticketId: String,
        body: String,
        parentCommentId: String? = null,
    ): DraftValidation {
        val validation = OutboxEngine.validateDraft(body)
        if (validation !is DraftValidation.Valid) return validation
        val now = System.currentTimeMillis()
        val item = OutboxItem(
            idempotencyKey = OutboxEngine.newIdempotencyKey(),
            itemType = OutboxItemType.COMMENT,
            payloadKind = DraftPayloadKind.TEXT,
            targetProject = "",
            ticketId = ticketId,
            parentCommentId = parentCommentId,
            title = OutboxEngine.deriveTitle(body),
            body = body.trim(),
            status = OutboxStatus.QUEUED,
            createdAtMs = now,
            updatedAtMs = now,
        )
        dao.insert(OutboxEntity.fromModel(item))
        OutboxSyncWorker.enqueueImmediate(context)
        return DraftValidation.Valid
    }

    suspend fun resumeAuthPausedAndSync() {
        val resumed = dao.resumeAuthPaused(System.currentTimeMillis())
        if (resumed > 0) {
            OutboxSyncWorker.enqueueImmediate(context)
        }
    }

    suspend fun retryItem(id: Long) {
        dao.retryItem(id, System.currentTimeMillis())
        OutboxSyncWorker.enqueueImmediate(context)
    }
}
