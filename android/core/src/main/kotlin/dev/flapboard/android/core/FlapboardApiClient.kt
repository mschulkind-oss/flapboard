package dev.flapboard.android.core

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException

@Serializable
data class TicketDto(
    val id: String,
    val slug: String = "",
    @SerialName("display_id") val displayId: String = "",
    val project: String = "",
    val kind: String = "",
    val title: String = "",
    val body: String = "",
    val status: String = "",
    val priority: String = "",
    val reporter: String = "",
    val provenance: String = "",
    val trust: String = "",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

@Serializable
data class CommentDto(
    val id: String,
    @SerialName("ticket_id") val ticketId: String = "",
    val author: String = "",
    @SerialName("parent_id") val parentId: String = "",
    val body: String = "",
    @SerialName("created_at") val createdAt: String = "",
)

@Serializable
data class TicketDetailDto(
    val id: String,
    @SerialName("display_id") val displayId: String = "",
    val project: String = "",
    val title: String = "",
    val body: String = "",
    val status: String = "",
    val priority: String = "",
    /** Prior canonical IDs after a `flapboard move`; used to keep SSE tracking across moves. */
    val aliases: List<String> = emptyList(),
    val comments: List<CommentDto> = emptyList(),
)

@Serializable
data class SseEventDto(
    val seq: Long = 0,
    val epoch: String = "",
    val type: String = "",
    val project: String = "",
    @SerialName("ticket_id") val ticketId: String = "",
    @SerialName("display_id") val displayId: String = "",
    val status: String = "",
    val actor: String = "",
)

/** Body of an SSE `event: resync_required` frame: the epoch and head sequence to resume from. */
@Serializable
data class SseResyncDto(
    val epoch: String = "",
    @SerialName("head_seq") val headSeq: Long = 0,
)

@Serializable
private data class CreateTicketBody(
    val project: String,
    val kind: String,
    val title: String,
    val body: String,
    val context: Map<String, String>,
)

@Serializable
private data class AddCommentBody(
    val body: String,
    @SerialName("parent_id") val parentId: String? = null,
)

sealed interface ApiResult<out T> {
    data class Ok<T>(val value: T, val statusCode: Int) : ApiResult<T>
    data class HttpError(val statusCode: Int, val message: String) : ApiResult<Nothing>
    data class NetworkError(val message: String) : ApiResult<Nothing>
}

/**
 * Hub REST client. Total: malformed URLs, invalid header values, transport failures, and
 * non-JSON 2xx bodies all surface as [ApiResult.NetworkError] instead of throwing.
 */
class FlapboardApiClient(
    private val client: OkHttpClient = FlapboardHttp.client,
    private val json: Json = Json {
        ignoreUnknownKeys = true
        encodeDefaults = false
    },
) {
    private val jsonMediaType = "application/json; charset=utf-8".toMediaType()

    fun checkConnection(baseUrl: String, token: String): ApiResult<Unit> =
        execute({
            Request.Builder()
                .url(normalizeBaseUrl(baseUrl) + "/v1/projects")
                .header("Authorization", "Bearer $token")
                .get()
                .build()
        }) { _, code -> ApiResult.Ok(Unit, code) }

    fun createTicket(
        baseUrl: String,
        token: String,
        actor: String,
        project: String,
        kind: String = "idea",
        title: String,
        body: String,
        idempotencyKey: String,
    ): ApiResult<TicketDto> {
        val payload = json.encodeToString(
            CreateTicketBody(
                project = project,
                kind = kind,
                title = title,
                body = body,
                context = mapOf("source" to "mobile-voice"),
            ),
        )
        return execute({
            Request.Builder()
                .url(normalizeBaseUrl(baseUrl) + "/v1/tickets")
                .header("Authorization", "Bearer $token")
                .header("X-Actor", actor)
                .header("Idempotency-Key", idempotencyKey)
                .post(payload.toRequestBody(jsonMediaType))
                .build()
        }) { raw, code -> ApiResult.Ok(json.decodeFromString<TicketDto>(raw), code) }
    }

    fun addComment(
        baseUrl: String,
        token: String,
        actor: String,
        ticketId: String,
        body: String,
        parentId: String? = null,
        idempotencyKey: String,
    ): ApiResult<CommentDto> {
        val payload = json.encodeToString(AddCommentBody(body = body, parentId = parentId))
        return execute({
            Request.Builder()
                .url(normalizeBaseUrl(baseUrl) + "/v1/tickets/$ticketId/comments")
                .header("Authorization", "Bearer $token")
                .header("X-Actor", actor)
                .header("Idempotency-Key", idempotencyKey)
                .post(payload.toRequestBody(jsonMediaType))
                .build()
        }) { raw, code -> ApiResult.Ok(json.decodeFromString<CommentDto>(raw), code) }
    }

    fun getTicket(
        baseUrl: String,
        token: String,
        ticketId: String,
    ): ApiResult<TicketDetailDto> =
        execute({
            Request.Builder()
                .url(normalizeBaseUrl(baseUrl) + "/v1/tickets/$ticketId")
                .header("Authorization", "Bearer $token")
                .get()
                .build()
        }) { raw, code -> ApiResult.Ok(json.decodeFromString<TicketDetailDto>(raw), code) }

    private fun <T> execute(
        buildRequest: () -> Request,
        decode: (String, Int) -> ApiResult<T>,
    ): ApiResult<T> {
        // Request.Builder throws IllegalArgumentException for malformed URLs or header values.
        val request = try {
            buildRequest()
        } catch (e: IllegalArgumentException) {
            return ApiResult.NetworkError("Invalid hub URL or header: ${e.message ?: "rejected"}")
        }
        return try {
            client.newCall(request).execute().use { resp ->
                val raw = resp.body?.string().orEmpty()
                if (resp.isSuccessful) {
                    try {
                        decode(raw, resp.code)
                    } catch (_: SerializationException) {
                        ApiResult.NetworkError("Malformed hub response (HTTP ${resp.code})")
                    } catch (_: IllegalArgumentException) {
                        ApiResult.NetworkError("Malformed hub response (HTTP ${resp.code})")
                    }
                } else {
                    ApiResult.HttpError(resp.code, extractErrorMessage(raw, resp.code))
                }
            }
        } catch (e: IOException) {
            ApiResult.NetworkError(e.message ?: "network error")
        }
    }

    private fun extractErrorMessage(raw: String, code: Int): String {
        val parsed = runCatching {
            json.decodeFromString<JsonObject>(raw)["error"]?.jsonPrimitive?.content
        }.getOrNull()
        return parsed?.takeIf { it.isNotBlank() } ?: "HTTP $code"
    }

    private fun normalizeBaseUrl(baseUrl: String): String = baseUrl.trim().trimEnd('/')

    companion object {
        private val sseJson = Json { ignoreUnknownKeys = true }

        /** Pure parser for an SSE `data:` JSON line from `GET /v1/events`. */
        fun parseSseData(data: String): SseEventDto? {
            val trimmed = data.trim()
            if (trimmed.isEmpty() || !trimmed.startsWith("{")) return null
            return runCatching { sseJson.decodeFromString<SseEventDto>(trimmed) }.getOrNull()
        }

        /** Pure parser for an SSE `event: resync_required` data payload. */
        fun parseResyncData(data: String): SseResyncDto? {
            val trimmed = data.trim()
            if (!trimmed.startsWith("{")) return null
            return runCatching { sseJson.decodeFromString<SseResyncDto>(trimmed) }.getOrNull()
        }
    }
}
