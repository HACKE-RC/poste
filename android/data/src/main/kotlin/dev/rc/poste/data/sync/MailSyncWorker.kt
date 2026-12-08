package dev.rc.poste.data.sync

import android.content.Context
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import dev.rc.poste.core.model.ProviderId
import dev.rc.poste.data.PosteGraph
import kotlinx.coroutines.flow.first
import java.util.concurrent.TimeUnit

/** Periodic background mail sync worker respecting user sync interval preferences. */
class MailSyncWorker(
    appContext: Context,
    params: WorkerParameters,
) : CoroutineWorker(appContext, params) {

    override suspend fun doWork(): Result {
        PosteGraph.init(applicationContext)
        val repo = PosteGraph.repository
        repo.wakeDueSnoozes()
        val accounts = repo.accounts.first().filter { it.provider != ProviderId.Demo }
        for (account in accounts) {
            repo.syncAccount(account.id, "INBOX")
        }
        return Result.success()
    }

    companion object {
        private const val WORK_NAME = "poste_background_mail_sync"

        fun schedule(context: Context, intervalMinutes: Int) {
            val wm = WorkManager.getInstance(context)
            if (intervalMinutes <= 0) {
                wm.cancelUniqueWork(WORK_NAME)
                return
            }
            val clamped = intervalMinutes.coerceAtLeast(15).toLong()
            val req = PeriodicWorkRequestBuilder<MailSyncWorker>(clamped, TimeUnit.MINUTES)
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .build()
            wm.enqueueUniquePeriodicWork(WORK_NAME, ExistingPeriodicWorkPolicy.UPDATE, req)
        }
    }
}
