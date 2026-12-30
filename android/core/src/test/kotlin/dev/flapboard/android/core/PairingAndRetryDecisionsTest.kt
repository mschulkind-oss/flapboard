package dev.flapboard.android.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class PairingAndRetryDecisionsTest {
    @Test
    fun pairingUriRejectsWrongSchemeHostAndMissingToken() {
        assertNull(OutboxEngine.parsePairingUri("https://pair?url=https%3A%2F%2Fh&token=t"))
        assertNull(OutboxEngine.parsePairingUri("flapboard://other?url=https%3A%2F%2Fh&token=t"))
        assertNull(OutboxEngine.parsePairingUri("flapboard://pair?url=https%3A%2F%2Fh"))
        assertNull(OutboxEngine.parsePairingUri("not a uri"))
    }

    @Test
    fun pairingUriParsesWellFormedInput() {
        val parsed = OutboxEngine.parsePairingUri(
            "flapboard://pair?url=https%3A%2F%2Fhub.example&token=secret&actor=human%3Amatt&project=inbox",
        )
        assertEquals("https://hub.example", parsed!!.baseUrl)
        assertEquals("secret", parsed.token)
        assertEquals("human:matt", parsed.actor)
    }

    @Test
    fun unauthorizedAndForbiddenPauseAuth() {
        assertTrue(OutboxEngine.classifyHttpOutcome(401, null) is OutboxOutcome.PauseAuth)
        assertTrue(OutboxEngine.classifyHttpOutcome(403, "nope") is OutboxOutcome.PauseAuth)
    }

    @Test
    fun backoffGrowsAndIsCapped() {
        val first = OutboxEngine.computeBackoffSeconds(1)
        val later = OutboxEngine.computeBackoffSeconds(3)
        val capped = OutboxEngine.computeBackoffSeconds(60)
        assertTrue(later > first)
        assertTrue(capped >= later)
        assertEquals(capped, OutboxEngine.computeBackoffSeconds(61))
    }
}
