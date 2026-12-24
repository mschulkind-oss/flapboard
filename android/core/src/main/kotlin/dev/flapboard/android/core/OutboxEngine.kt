package dev.flapboard.android.core

import java.net.URI
import java.net.URLDecoder
import java.nio.charset.StandardCharsets
import java.util.UUID
import kotlin.math.min

/**
 * Pure outbox planning, validation, retry classification, and pairing URI parsing.
 * Zero Android framework dependencies.
 */
object OutboxEngine {
    const val MAX_BODY_BYTES: Int = 256 * 1024
    const val MIN_BACKOFF_SECONDS: Long = 10L
    const val MAX_BACKOFF_SECONDS: Long = 900L // 15 minutes

    fun validateDraft(body: String, maxBytes: Int = MAX_BODY_BYTES): DraftValidation {
        if (body.isBlank()) {
            return DraftValidation.Empty
        }
        val actual = body.toByteArray(StandardCharsets.UTF_8).size
        if (actual > maxBytes) {
            return DraftValidation.TooLarge(actualBytes = actual, maxBytes = maxBytes)
        }
        return DraftValidation.Valid
    }

    fun deriveTitle(body: String, maxChars: Int = 80): String {
        val firstLine = body
            .lineSequence()
            .map { it.trim() }
            .firstOrNull { it.isNotEmpty() }
            ?: return "Voice note"
        if (firstLine.length <= maxChars) {
            return firstLine
        }
        val cut = firstLine.take(maxChars - 1).trimEnd()
        return "$cut…"
    }

    fun classifyHttpOutcome(statusCode: Int, errorMessage: String?): OutboxOutcome {
        val msg = errorMessage?.takeIf { it.isNotBlank() } ?: "HTTP $statusCode"
        return when (statusCode) {
            401, 403 -> OutboxOutcome.PauseAuth(msg)
            400, 404, 413, 422 -> OutboxOutcome.FailPermanent(msg)
            408, 429, in 500..599 -> OutboxOutcome.Retryable(msg)
            else -> OutboxOutcome.FailPermanent(msg)
        }
    }

    fun decideNextState(item: OutboxItem, outcome: OutboxOutcome, nowEpochMs: Long): OutboxItem =
        when (outcome) {
            is OutboxOutcome.Synced -> item.copy(
                status = OutboxStatus.SYNCED,
                attemptCount = item.attemptCount + 1,
                lastError = null,
                remoteTicketId = outcome.remoteId,
                remoteDisplayId = outcome.displayId ?: item.remoteDisplayId,
                updatedAtMs = nowEpochMs,
            )
            is OutboxOutcome.PauseAuth -> item.copy(
                status = OutboxStatus.PAUSED_AUTH,
                attemptCount = item.attemptCount + 1,
                lastError = outcome.message,
                updatedAtMs = nowEpochMs,
            )
            is OutboxOutcome.FailPermanent -> item.copy(
                status = OutboxStatus.FAILED_PERMANENT,
                attemptCount = item.attemptCount + 1,
                lastError = outcome.message,
                updatedAtMs = nowEpochMs,
            )
            is OutboxOutcome.Retryable -> item.copy(
                status = OutboxStatus.QUEUED,
                attemptCount = item.attemptCount + 1,
                lastError = outcome.message,
                updatedAtMs = nowEpochMs,
            )
        }

    fun computeBackoffSeconds(attempt: Int): Long {
        if (attempt <= 1) return MIN_BACKOFF_SECONDS
        val shift = min(attempt - 1, 10)
        val raw = MIN_BACKOFF_SECONDS * (1L shl shift)
        return min(raw, MAX_BACKOFF_SECONDS)
    }

    fun newIdempotencyKey(): String = UUID.randomUUID().toString()

    /**
     * Parses a pairing URI of the form:
     * flapboard://pair?url=https%3A%2F%2Fhub.example&token=secret&actor=human%3Amatt&project=inbox
     */
    fun parsePairingUri(raw: String): PairingConfig? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return null
        val uri = runCatching { URI(trimmed) }.getOrNull() ?: return null
        if (!uri.scheme.equals("flapboard", ignoreCase = true) || !uri.host.equals("pair", ignoreCase = true)) {
            return null
        }
        val query = uri.rawQuery ?: return null
        val params = query
            .split('&')
            .mapNotNull { pair ->
                val idx = pair.indexOf('=')
                if (idx <= 0) return@mapNotNull null
                val k = URLDecoder.decode(pair.substring(0, idx), StandardCharsets.UTF_8.name())
                val v = URLDecoder.decode(pair.substring(idx + 1), StandardCharsets.UTF_8.name())
                k to v
            }
            .toMap()
        val baseUrl = params["url"]?.trim()?.trimEnd('/').orEmpty()
        val token = params["token"]?.trim().orEmpty()
        if (baseUrl.isEmpty() || token.isEmpty()) return null
        if (!baseUrl.startsWith("http://") && !baseUrl.startsWith("https://")) return null
        val actor = params["actor"]?.trim()?.takeIf { it.isNotEmpty() } ?: "human:owner"
        val project = params["project"]?.trim()?.takeIf { it.isNotEmpty() } ?: "inbox"
        return PairingConfig(baseUrl = baseUrl, token = token, actor = actor, intakeProject = project)
    }
}
