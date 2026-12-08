package dev.rc.poste.data

import android.content.Context
import dev.rc.poste.data.cache.RemoteImageCache
import dev.rc.poste.data.db.PosteDatabase
import dev.rc.poste.data.store.PreferencesStore
import dev.rc.poste.data.store.SecretStore

/** Process-wide dependency graph for Poste. */
object PosteGraph {
    @Volatile
    private var initialized = false

    lateinit var database: PosteDatabase
        private set
    lateinit var secrets: SecretStore
        private set
    lateinit var preferences: PreferencesStore
        private set
    lateinit var remoteImages: RemoteImageCache
        private set
    lateinit var repository: MailRepository
        private set

    fun init(context: Context) {
        if (initialized) return
        synchronized(this) {
            if (initialized) return
            val app = context.applicationContext
            database = PosteDatabase.build(app)
            secrets = SecretStore(app)
            preferences = PreferencesStore(app)
            remoteImages = RemoteImageCache(app)
            repository = MailRepository(app, database, secrets, preferences, remoteImages)
            initialized = true
        }
    }
}
