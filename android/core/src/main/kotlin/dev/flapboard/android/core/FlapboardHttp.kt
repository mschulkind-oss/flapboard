package dev.flapboard.android.core

import okhttp3.OkHttpClient
import java.util.concurrent.TimeUnit

/**
 * App-scoped HTTP clients shared by [FlapboardApiClient] and the foreground SSE stream.
 * One connection pool and dispatcher per process; the streaming client only differs by read timeout.
 */
object FlapboardHttp {
    /** Request/response client: bounded read timeout so REST calls cannot hang forever. */
    val client: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(30, TimeUnit.SECONDS)
            .writeTimeout(30, TimeUnit.SECONDS)
            .build()
    }

    /** Long-lived SSE client: no read timeout (idle streams are expected); derived from [client]. */
    val streaming: OkHttpClient by lazy {
        client.newBuilder().readTimeout(0, TimeUnit.MILLISECONDS).build()
    }
}
