package dev.flapboard.android.data

import androidx.room.Entity
import androidx.room.Index
import androidx.room.PrimaryKey
import dev.flapboard.android.core.DraftPayloadKind
import dev.flapboard.android.core.OutboxItem
import dev.flapboard.android.core.OutboxItemType
import dev.flapboard.android.core.OutboxStatus

@Entity(
    tableName = "outbox_items",
    indices = [Index(value = ["idempotencyKey"], unique = true), Index(value = ["status"])],
)
data class OutboxEntity(
    @PrimaryKey(autoGenerate = true) val id: Long = 0,
    val idempotencyKey: String,
    val itemType: String,
    val payloadKind: String,
    val targetProject: String,
    val ticketId: String?,
    val parentCommentId: String?,
    val title: String,
    val body: String,
    val status: String,
    val attemptCount: Int,
    val lastError: String?,
    val remoteTicketId: String?,
    val remoteDisplayId: String?,
    val createdAtMs: Long,
    val updatedAtMs: Long,
) {
    fun toModel(): OutboxItem = OutboxItem(
        id = id,
        idempotencyKey = idempotencyKey,
        itemType = OutboxItemType.valueOf(itemType),
        payloadKind = DraftPayloadKind.valueOf(payloadKind),
        targetProject = targetProject,
        ticketId = ticketId,
        parentCommentId = parentCommentId,
        title = title,
        body = body,
        status = OutboxStatus.valueOf(status),
        attemptCount = attemptCount,
        lastError = lastError,
        remoteTicketId = remoteTicketId,
        remoteDisplayId = remoteDisplayId,
        createdAtMs = createdAtMs,
        updatedAtMs = updatedAtMs,
    )

    companion object {
        fun fromModel(item: OutboxItem): OutboxEntity = OutboxEntity(
            id = item.id,
            idempotencyKey = item.idempotencyKey,
            itemType = item.itemType.name,
            payloadKind = item.payloadKind.name,
            targetProject = item.targetProject,
            ticketId = item.ticketId,
            parentCommentId = item.parentCommentId,
            title = item.title,
            body = item.body,
            status = item.status.name,
            attemptCount = item.attemptCount,
            lastError = item.lastError,
            remoteTicketId = item.remoteTicketId,
            remoteDisplayId = item.remoteDisplayId,
            createdAtMs = item.createdAtMs,
            updatedAtMs = item.updatedAtMs,
        )
    }
}
