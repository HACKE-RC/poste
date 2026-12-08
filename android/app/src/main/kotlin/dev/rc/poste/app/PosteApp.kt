package dev.rc.poste.app

import android.app.Application
import dev.rc.poste.data.PosteGraph
import dev.rc.poste.data.sync.MailSyncWorker
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

class PosteApp : Application() {
    private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onCreate() {
        super.onCreate()
        PosteGraph.init(this)
        appScope.launch {
            PosteGraph.repository.ensureInitialized()
            val prefs = PosteGraph.preferences.preferences.first()
            MailSyncWorker.schedule(this@PosteApp, prefs.backgroundSyncMinutes)
        }
    }
}
