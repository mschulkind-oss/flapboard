package dev.flapboard.android.data

import android.content.Context
import androidx.work.BackoffPolicy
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
import dev.flapboard.android.core.OutboxItemType
import dev.flapboard.android.core.OutboxOutcome
import java.util.concurrent.TimeUnit

/**
 * Drains the local Room outbox in FIFO order.
 * Also serves as the clean background sync seam for Phase 2's UnifiedPush wake-only receiver.
 */
class OutboxSyncWorker(
    appContext: Context,
    params: WorkerParameters,
) : CoroutineWorker(appContext, params) {
    private val api = FlapboardApiClient()

    override suspend fun doWork(): Result {
        val creds = CredentialStore(applicationContext).load()
        val dao = OutboxDatabase.getInstance(applicationContext).outboxDao()
        val pending = dao.listPendingFifo()
        if (pending.isEmpty()) return Result.success()

        if (creds == null) {
            val now = System.currentTimeMillis()
            pending.forEach { entity ->
                val paused = OutboxEngine.decideNextState(
                    entity.toModel(),
                    OutboxOutcome.PauseAuth("Hub not paired yet"),
                    now,
                )
                dao.update(OutboxEntity.fromModel(paused))
            }
            return Result.success()
        }

        var shouldRetry = false
        for (entity in pending) {
            val model = entity.toModel()
            val outcome = when (model.itemType) {
                OutboxItemType.TICKET -> {
                    when (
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

            val updated = OutboxEngine.decideNextState(model, outcome, System.currentTimeMillis())
            dao.update(OutboxEntity.fromModel(updated))

            when (outcome) {
                is OutboxOutcome.PauseAuth -> {
                    // Stop draining remaining items without losing drafts until operator re-pairs.
                    return Result.success()
                }
                is OutboxOutcome.Retryable -> {
                    shouldRetry = true
                    break
                }
                is OutboxOutcome.Synced, is OutboxOutcome.FailPermanent -> Unit
            }
        }

        return if (shouldRetry) Result.retry() else Result.success()
    }

    companion object {
        private const val UNIQUE_WORK_NAME = "flapboard_outbox_sync"

        fun enqueueImmediate(context: Context) {
            val constraints = Constraints.Builder()
                .setRequiredNetworkType(NetworkType.CONNECTED)
                .build()
            val req = OneTimeWorkRequestBuilder<OutboxSyncWorker>()
                .setConstraints(constraints)
                .setBackoffCriteria(
                    BackoffPolicy.EXPONENTIAL,
                    OutboxEngine.MIN_BACKOFF_SECONDS,
                    TimeUnit.SECONDS,
                )
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(
                UNIQUE_WORK_NAME,
                ExistingWorkPolicy.APPEND_OR_REPLACE,
                req,
            )
        }
    }
}
