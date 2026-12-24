package dev.flapboard.android

import dev.flapboard.android.core.DraftValidation
import dev.flapboard.android.core.OutboxEngine
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Test

class CaptureViewModelLogicTest {
    @Test
    fun pairingUriAndDraftValidationComposeCleanly() {
        val cfg = OutboxEngine.parsePairingUri(
            "flapboard://pair?url=http%3A%2F%2F100.64.0.10%3A8311&token=t1&actor=human%3Amatt&project=inbox",
        )
        assertNotNull(cfg)
        assertEquals("inbox", cfg!!.intakeProject)
        assertEquals(DraftValidation.Valid, OutboxEngine.validateDraft("Buy replacement SSD"))
        assertEquals("Buy replacement SSD", OutboxEngine.deriveTitle("Buy replacement SSD"))
    }
}
