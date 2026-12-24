package dev.flapboard.android.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class OutboxEngineTest {
    private fun sampleItem(status: OutboxStatus = OutboxStatus.QUEUED) = OutboxItem(
        id = 1,
        idempotencyKey = "idem-1",
        itemType = OutboxItemType.TICKET,
        targetProject = "inbox",
        title = "Walk note",
        body = "Check NAS backups.",
        status = status,
        createdAtMs = 1000L,
        updatedAtMs = 1000L,
    )

    @Test
    fun validateDraftRejectsEmptyAndOversized() {
        assertEquals(DraftValidation.Empty, OutboxEngine.validateDraft(""))
        assertEquals(DraftValidation.Empty, OutboxEngine.validateDraft("   \n\t  "))
        assertEquals(DraftValidation.Valid, OutboxEngine.validateDraft("Hello world"))

        val exact = "a".repeat(OutboxEngine.MAX_BODY_BYTES)
        assertEquals(DraftValidation.Valid, OutboxEngine.validateDraft(exact))

        val tooBig = "a".repeat(OutboxEngine.MAX_BODY_BYTES + 1)
        val res = OutboxEngine.validateDraft(tooBig)
        assertTrue(res is DraftValidation.TooLarge)
        assertEquals(OutboxEngine.MAX_BODY_BYTES + 1, (res as DraftValidation.TooLarge).actualBytes)
    }

    @Test
    fun deriveTitleUsesFirstNonEmptyLineAndTruncates() {
        assertEquals("First thought", OutboxEngine.deriveTitle("\n  First thought  \nSecond line"))
        assertEquals("Voice note", OutboxEngine.deriveTitle("   \n  "))
        val long = "word ".repeat(30)
        val derived = OutboxEngine.deriveTitle(long, maxChars = 40)
        assertTrue(derived.length <= 40)
        assertTrue(derived.endsWith("…"))
    }

    @Test
    fun classifyHttpOutcomeMapsStatusCodes() {
        assertTrue(OutboxEngine.classifyHttpOutcome(401, "unauthorized") is OutboxOutcome.PauseAuth)
        assertTrue(OutboxEngine.classifyHttpOutcome(403, "forbidden") is OutboxOutcome.PauseAuth)
        assertTrue(OutboxEngine.classifyHttpOutcome(400, "bad") is OutboxOutcome.FailPermanent)
        assertTrue(OutboxEngine.classifyHttpOutcome(404, "missing") is OutboxOutcome.FailPermanent)
        assertTrue(OutboxEngine.classifyHttpOutcome(413, "too large") is OutboxOutcome.FailPermanent)
        assertTrue(OutboxEngine.classifyHttpOutcome(500, "boom") is OutboxOutcome.Retryable)
        assertTrue(OutboxEngine.classifyHttpOutcome(503, "down") is OutboxOutcome.Retryable)
        assertTrue(OutboxEngine.classifyHttpOutcome(429, "slow down") is OutboxOutcome.Retryable)
    }

    @Test
    fun decideNextStatePreservesDraftOnAuthPause() {
        val paused = OutboxEngine.decideNextState(sampleItem(), OutboxOutcome.PauseAuth("revoked"), 2000L)
        assertEquals(OutboxStatus.PAUSED_AUTH, paused.status)
        assertEquals("Check NAS backups.", paused.body)
        assertEquals("idem-1", paused.idempotencyKey)
        assertEquals("revoked", paused.lastError)
        assertEquals(1, paused.attemptCount)

        val synced = OutboxEngine.decideNextState(paused, OutboxOutcome.Synced("INBOX-4", "INBOX-4-walk-note"), 3000L)
        assertEquals(OutboxStatus.SYNCED, synced.status)
        assertEquals("INBOX-4", synced.remoteTicketId)
        assertEquals("INBOX-4-walk-note", synced.remoteDisplayId)
        assertNull(synced.lastError)
        assertEquals(2, synced.attemptCount)
    }

    @Test
    fun backoffIsExponentialAndCappedAtFifteenMinutes() {
        assertEquals(10L, OutboxEngine.computeBackoffSeconds(0))
        assertEquals(10L, OutboxEngine.computeBackoffSeconds(1))
        assertEquals(20L, OutboxEngine.computeBackoffSeconds(2))
        assertEquals(40L, OutboxEngine.computeBackoffSeconds(3))
        assertEquals(900L, OutboxEngine.computeBackoffSeconds(10))
        assertEquals(900L, OutboxEngine.computeBackoffSeconds(50))
    }

    @Test
    fun parsePairingUriParsesValidAndRejectsInvalid() {
        val parsed = OutboxEngine.parsePairingUri(
            "flapboard://pair?url=https%3A%2F%2Fhub.tailnet.ts.net%2F&token=abc123&actor=human%3Amatt&project=intake",
        )
        assertNotNull(parsed)
        assertEquals("https://hub.tailnet.ts.net", parsed!!.baseUrl)
        assertEquals("abc123", parsed.token)
        assertEquals("human:matt", parsed.actor)
        assertEquals("intake", parsed.intakeProject)

        assertNull(OutboxEngine.parsePairingUri("https://example.com"))
        assertNull(OutboxEngine.parsePairingUri("flapboard://pair?url=https://hub.example"))
        assertNull(OutboxEngine.parsePairingUri("flapboard://pair?url=ftp://hub.example&token=abc"))
    }
}
