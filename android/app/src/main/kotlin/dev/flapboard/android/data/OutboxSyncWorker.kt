package dev.flapboard.android.data

import android.content.Context
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import dev.flapboard.android.core.ApiResult
import dev.flapboard.android.core.FlapboardApiClient
import dev.flapboard.android.core.OutboxEngine
import dev.flapboard.android.core.OutboxItem
import dev.flapboard.android.core.OutboxItemType
import dev.flapboard.android.core.OutboxOutcome
import dev.flapboard.android.core.PairingConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.util.concurrent.TimeUnit

/**
 * Drains the local Room outbox in FIFO order.
 *
 * Concurrency model:
 * - Each row is claimed with one conditional UPDATE (QUEUED -> SENDING); a losing claim is skipped.
 * - Rows left SENDING by a killed process are reset to QUEUED at the start of every run.
 * - Unique work uses [ExistingWorkPolicy.KEEP]; the drain loop re-reads the table, so rows enqueued
 *   while a run is active are still sent by that run.
 * - A 401/403 pauses the whole QUEUED batch (PAUSED_AUTH) in one statement and ends the run.
 * - Retryable failures schedule a delayed run using [OutboxEngine.computeBackoffSeconds].
 */
class OutboxSyncWorker(
    appContext: Context,
    params: WorkerParameters,
) : CoroutineWorker(appContext, params) {
    private val api: FlapboardApiClient = apiFactory()

    override suspend fun doWork(): Result = withContext(Dispatchers.IO) { drainQueue() }

    private suspend fun drainQueue(): Result {
        val dao = OutboxDatabase.getInstance(applicationContext).outboxDao()
        val now = System.currentTimeMillis()
        dao.recoverInterruptedSending(now, staleBeforeMs = now - SENDING_LEASE_MS)
        val creds = credentialsLoader(applicationContext)
        var outcomeResult: Result? = null
        while (outcomeResult == null) {
            val id = dao.nextQueuedId()
            if (id == null) {
                outcomeResult = Result.success()
            } else if (dao.claim(id, System.currentTimeMillis()) == 0) {
                Unit // lost the race for this row; re-read the queue
            } else {
                outcomeResult = processClaimed(dao, id, creds)
            }
        }
        return outcomeResult
    }

    /** Sends one claimed row. Returns a terminal result when the run must stop, or null to keep draining. */
    private suspend fun processClaimed(dao: OutboxDao, id: Long, creds: PairingConfig?): Result? {
        val entity = dao.getById(id) ?: return null
        val model = entity.toModel()
        if (creds == null) {
            dao.pauseAllQueued("Hub not paired yet", System.currentTimeMillis())
            return Result.success()
        }
        val outcome = send(model, creds)
        val now = System.currentTimeMillis()
        dao.update(OutboxEntity.fromModel(OutboxEngine.decideNextState(model, outcome, now)))
        return when (outcome) {
            is OutboxOutcome.PauseAuth -> {
                dao.pauseAllQueued(outcome.message, now)
                Result.success()
            }
            is OutboxOutcome.Retryable -> {
                enqueueRetry(
                    applicationContext,
                    OutboxEngine.computeBackoffSeconds(model.attemptCount + 1),
                )
                Result.success()
            }
            is OutboxOutcome.Synced, is OutboxOutcome.FailPermanent -> null
        }
    }

    private fun send(model: OutboxItem, creds: PairingConfig): OutboxOutcome =
        when (model.itemType) {
            OutboxItemType.TICKET -> when (
                val res = api.createTicket(
                    baseUrl = creds.baseUrl,
                    token = creds.token,
                    actor = creds.actor,
                    project = model.targetProject,
                    title = model.title,
                    body = model.body,
                    idempotencyKey = model.idempotencyKey,
                )
            ) {
                is ApiResult.Ok -> OutboxOutcome.Synced(res.value.id, res.value.displayId)
                is ApiResult.HttpError -> OutboxEngine.classifyHttpOutcome(res.statusCode, res.message)
                is ApiResult.NetworkError -> OutboxOutcome.Retryable(res.message)
            }
            OutboxItemType.COMMENT -> {
                val ticketId = model.ticketId
                if (ticketId.isNullOrBlank()) {
                    OutboxOutcome.FailPermanent("Missing ticket ID for comment")
                } else {
                    when (
                        val res = api.addComment(
                            baseUrl = creds.baseUrl,
                            token = creds.token,
                            actor = creds.actor,
                            ticketId = ticketId,
                            body = model.body,
                            parentId = model.parentCommentId,
                            idempotencyKey = model.idempotencyKey,
                        )
                    ) {
                        is ApiResult.Ok -> OutboxOutcome.Synced(ticketId, model.remoteDisplayId)
                        is ApiResult.HttpError -> OutboxEngine.classifyHttpOutcome(res.statusCode, res.message)
                        is ApiResult.NetworkError -> OutboxOutcome.Retryable(res.message)
                    }
                }
            }
        }

    companion object {
        private const val UNIQUE_WORK_NAME = "flapboard_outbox_sync"
        private const val UNIQUE_RETRY_WORK_NAME = "flapboard_outbox_sync_retry"

        /** Test seams: production defaults read the encrypted store and a real HTTP client. */
        internal var credentialsLoader: (Context) -> PairingConfig? = { CredentialStore(it).load() }
        internal var apiFactory: () -> FlapboardApiClient = { FlapboardApiClient() }

        /** A SENDING claim older than this is treated as abandoned by a killed worker. */
        internal const val SENDING_LEASE_MS = 10 * 60 * 1000L

        private fun connectedConstraints(): Constraints =
            Constraints.Builder()
                .setRequiredNetworkType(NetworkType.CONNECTED)
                .build()

        /** Immediate drain. KEEP: a run already queued or running absorbs the trigger. */
        fun enqueueImmediate(context: Context) {
            val req = OneTimeWorkRequestBuilder<OutboxSyncWorker>()
                .setConstraints(connectedConstraints())
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(
                UNIQUE_WORK_NAME,
                ExistingWorkPolicy.KEEP,
                req,
            )
        }

        /**
         * Delayed retry after a retryable failure. Uses its own unique name because the running
         * worker still holds [UNIQUE_WORK_NAME], which KEEP would otherwise discard.
         */
        fun enqueueRetry(context: Context, delaySeconds: Long) {
            val req = OneTimeWorkRequestBuilder<OutboxSyncWorker>()
                .setConstraints(connectedConstraints())
                .setInitialDelay(delaySeconds, TimeUnit.SECONDS)
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(
                UNIQUE_RETRY_WORK_NAME,
                ExistingWorkPolicy.REPLACE,
                req,
            )
        }
    }
}
