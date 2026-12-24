package dev.flapboard.android.core

import kotlinx.serialization.Serializable

/** Payload kind stored in the local draft outbox. AUDIO is reserved for Phase 3. */
enum class DraftPayloadKind {
    TEXT,
    AUDIO,
}

enum class OutboxItemType {
    TICKET,
    COMMENT,
}

enum class OutboxStatus {
    QUEUED,
    SENDING,
    SYNCED,
    PAUSED_AUTH,
    FAILED_PERMANENT,
}

data class OutboxItem(
    val id: Long = 0,
    val idempotencyKey: String,
    val itemType: OutboxItemType,
    val payloadKind: DraftPayloadKind = DraftPayloadKind.TEXT,
    val targetProject: String,
    val ticketId: String? = null,
    val parentCommentId: String? = null,
    val title: String,
    val body: String,
    val status: OutboxStatus = OutboxStatus.QUEUED,
    val attemptCount: Int = 0,
    val lastError: String? = null,
    val remoteTicketId: String? = null,
    val remoteDisplayId: String? = null,
    val createdAtMs: Long,
    val updatedAtMs: Long,
)

sealed interface DraftValidation {
    data object Valid : DraftValidation
    data object Empty : DraftValidation
    data class TooLarge(val actualBytes: Int, val maxBytes: Int) : DraftValidation
}

sealed interface OutboxOutcome {
    data class Synced(val remoteId: String, val displayId: String? = null) : OutboxOutcome
    data class PauseAuth(val message: String) : OutboxOutcome
    data class FailPermanent(val message: String) : OutboxOutcome
    data class Retryable(val message: String) : OutboxOutcome
}

@Serializable
data class PairingConfig(
    val baseUrl: String,
    val token: String,
    val actor: String = "human:owner",
    val intakeProject: String = "inbox",
)
