package dev.flapboard.android.core

import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class FlapboardApiClientTest {
    private lateinit var server: MockWebServer
    private val api = FlapboardApiClient()

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun createTicketSendsIdempotencyKeyAndSourceContext() {
        server.enqueue(
            MockResponse()
                .setResponseCode(201)
                .setBody("""{"id":"INBOX-7","display_id":"INBOX-7-walk-note","project":"inbox","title":"Walk note","status":"open"}"""),
        )
        val res = api.createTicket(
            baseUrl = server.url("/").toString(),
            token = "secret-tok",
            actor = "human:matt",
            project = "inbox",
            title = "Walk note",
            body = "Check router firmware",
            idempotencyKey = "uuid-123",
        )
        assertTrue(res is ApiResult.Ok)
        val ok = res as ApiResult.Ok<TicketDto>
        assertEquals(201, ok.statusCode)
        assertEquals("INBOX-7", ok.value.id)
        assertEquals("INBOX-7-walk-note", ok.value.displayId)

        val recorded = server.takeRequest()
        assertEquals("POST", recorded.method)
        assertEquals("/v1/tickets", recorded.path)
        assertEquals("Bearer secret-tok", recorded.getHeader("Authorization"))
        assertEquals("human:matt", recorded.getHeader("X-Actor"))
        assertEquals("uuid-123", recorded.getHeader("Idempotency-Key"))
        assertTrue(recorded.body.readUtf8().contains("mobile-voice"))
    }

    @Test
    fun createTicketReturnsHttpErrorOnUnauthorized() {
        server.enqueue(
            MockResponse()
                .setResponseCode(401)
                .setBody("""{"error":"missing or invalid bearer token"}"""),
        )
        val res = api.createTicket(
            baseUrl = server.url("/").toString(),
            token = "bad-tok",
            actor = "human:matt",
            project = "inbox",
            title = "Walk note",
            body = "Body",
            idempotencyKey = "uuid-456",
        )
        assertTrue(res is ApiResult.HttpError)
        val err = res as ApiResult.HttpError
        assertEquals(401, err.statusCode)
        assertEquals("missing or invalid bearer token", err.message)
    }

    @Test
    fun addCommentAndGetTicketWork() {
        server.enqueue(
            MockResponse()
                .setResponseCode(201)
                .setBody("""{"id":"c2","ticket_id":"INBOX-7","author":"human:matt","body":"Yes, backplane."}"""),
        )
        val commentRes = api.addComment(
            baseUrl = server.url("/").toString(),
            token = "tok",
            actor = "human:matt",
            ticketId = "INBOX-7",
            body = "Yes, backplane.",
            parentId = "c1",
            idempotencyKey = "c-uuid-1",
        )
        assertTrue(commentRes is ApiResult.Ok)
        assertEquals("c2", (commentRes as ApiResult.Ok<CommentDto>).value.id)

        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"id":"INBOX-7","display_id":"INBOX-7-walk-note","project":"inbox","title":"Walk note","body":"Check router","status":"open","comments":[{"id":"c1","author":"project:router/agent","body":"Which line?"}]}"""),
        )
        val detailRes = api.getTicket(server.url("/").toString(), "tok", "INBOX-7")
        assertTrue(detailRes is ApiResult.Ok)
        assertEquals(1, (detailRes as ApiResult.Ok<TicketDetailDto>).value.comments.size)
    }

    @Test
    fun parseSseDataHandlesValidAndBlankLines() {
        val ev = FlapboardApiClient.parseSseData(
            """{"seq":42,"epoch":"ep1","type":"comment.created","project":"inbox","ticket_id":"INBOX-7","status":"open"}""",
        )
        assertNotNull(ev)
        assertEquals(42L, ev!!.seq)
        assertEquals("comment.created", ev.type)
        assertEquals("INBOX-7", ev.ticketId)

        assertNull(FlapboardApiClient.parseSseData(""))
        assertNull(FlapboardApiClient.parseSseData(": heartbeat"))
        assertNull(FlapboardApiClient.parseSseData("not-json"))
    }
}
