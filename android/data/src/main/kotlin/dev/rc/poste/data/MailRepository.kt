package dev.rc.poste.data

import android.content.Context
import android.net.Uri
import android.util.LruCache
import dev.rc.poste.core.auth.GoogleDesktopClient
import dev.rc.poste.core.demo.DemoSeed
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.html.HtmlReaderParser
import dev.rc.poste.core.mime.MimeCodec
import dev.rc.poste.core.mime.OutgoingAttachment
import dev.rc.poste.core.model.AccountIdentity
import dev.rc.poste.core.model.AppPreferences
import dev.rc.poste.core.model.DraftAttachment
import dev.rc.poste.core.model.DraftRecord
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.ProviderId
import dev.rc.poste.core.model.QueuedSend
import dev.rc.poste.core.model.QueuedSendStatus
import dev.rc.poste.core.model.RemoteImagePolicy
import dev.rc.poste.core.protocol.MailCredential
import dev.rc.poste.core.protocol.SmtpClient
import dev.rc.poste.core.search.SearchEngine
import dev.rc.poste.core.search.SearchHit
import dev.rc.poste.data.auth.GoogleOAuthManager
import dev.rc.poste.data.auth.GoogleOAuthSession
import dev.rc.poste.data.cache.RemoteImageCache
import dev.rc.poste.data.cache.SenderAvatarCache
import dev.rc.poste.data.db.AccountEntity
import dev.rc.poste.data.db.DraftEntity
import dev.rc.poste.data.db.FolderEntity
import dev.rc.poste.data.db.MailDao
import dev.rc.poste.data.db.MessageBodyEntity
import dev.rc.poste.data.db.MessageEntity
import dev.rc.poste.data.db.PosteDatabase
import dev.rc.poste.data.db.QueuedSendEntity
import dev.rc.poste.data.db.RecentSearchEntity
import dev.rc.poste.data.db.TrustedSenderEntity
import dev.rc.poste.data.store.PreferencesStore
import dev.rc.poste.data.store.SecretStore
import dev.rc.poste.data.sync.ImapLane
import dev.rc.poste.data.sync.ImapSessionPool
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

data class SyncState(
    val syncing: Boolean = false,
    val loadingMore: Boolean = false,
    val lastSyncAtMs: Long? = null,
    val offlineError: String? = null,
    val initialized: Boolean = false,
)

/** Reversible receipt for an optimistic mail action so UndoPill can revert it cleanly. */
sealed interface UndoReceipt {
    val label: String

    data class FolderMove(
        override val label: String,
        val moves: List<Triple<String, String, String>>,
    ) : UndoReceipt

    data class ReadToggle(
        override val label: String,
        val previous: List<Pair<String, Boolean>>,
    ) : UndoReceipt

    data class StarToggle(
        override val label: String,
        val previous: List<Pair<String, Boolean>>,
    ) : UndoReceipt

    data class SnoozeAction(
        override val label: String,
        val previous: List<Pair<String, Long?>>,
    ) : UndoReceipt
}

class MailRepository(
    private val context: Context,
    private val db: PosteDatabase,
    private val secrets: SecretStore,
    val preferencesStore: PreferencesStore,
    val remoteImages: RemoteImageCache = RemoteImageCache(context),
    val senderAvatars: SenderAvatarCache = SenderAvatarCache(context, remoteImages),
    val googleOAuth: GoogleOAuthManager = GoogleOAuthManager(secrets),
) {
    private val dao: MailDao = db.mailDao()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val attachmentDir = File(context.cacheDir, "attachments").apply { mkdirs() }
    private val sessionPool = ImapSessionPool()
    private val sendTimers = mutableMapOf<String, Job>()
    private val prefetchJobs = ConcurrentHashMap<String, Job>()
    private val nextPageCursors = ConcurrentHashMap<String, Long>()
    private val lastSyncByKey = ConcurrentHashMap<String, Long>()
    private val inFlightConversations = ConcurrentHashMap<String, Deferred<Result<List<MessageDetail>>>>()

    /** Hot in-memory conversation cache for instant 0ms message opens without any loading flash. */
    private val conversationCache = LruCache<String, List<MessageDetail>>(128)
    private val summaryCache = ConcurrentHashMap<String, MessageSummary>()

    private val _syncState = MutableStateFlow(SyncState())
    val syncState: StateFlow<SyncState> = _syncState.asStateFlow()

    val preferences: Flow<AppPreferences> = preferencesStore.preferences
    val accounts: Flow<List<AccountIdentity>> = dao.observeAccounts().map { list -> list.map { it.toModel() } }
    val allMessages: Flow<List<MessageSummary>> = dao.observeAllMessages().map { list ->
        list.map { entity ->
            entity.toModel().also { summaryCache[it.id] = it }
        }
    }
    val allDrafts: Flow<List<DraftRecord>> = dao.observeAllDrafts().map { list -> list.map { it.toModel() } }
    val queuedSends: Flow<List<QueuedSend>> = dao.observeQueuedSends().map { list -> list.map { it.toModel() } }
    val trustedSenders: Flow<Set<String>> = dao.observeTrustedSenders().map { it.map(String::lowercase).toSet() }

    fun observeFolders(accountId: String): Flow<List<MailFolder>> =
        dao.observeFolders(accountId).map { list -> list.map { it.toModel() } }

    fun observeRecentSearches(accountId: String): Flow<List<RecentSearchEntity>> =
        dao.observeRecentSearches(accountId)

    /** Returns an already-cached conversation synchronously if hot in memory (0ms first frame). */
    fun peekCachedConversation(messageId: String): List<MessageDetail>? = conversationCache.get(messageId)

    /** Returns the cached header summary synchronously for Frame-0 loading shells (including Search opens). */
    fun peekSummary(messageId: String): MessageSummary? = summaryCache[messageId]

    /**
     * Kicks off conversation loading immediately (e.g. on row tap, before Compose navigation settles)
     * and shares the in-flight [Deferred] with [loadConversation] so work is never duplicated.
     */
    fun preloadConversation(messageId: String) {
        if (conversationCache.get(messageId) != null) return
        if (inFlightConversations.containsKey(messageId)) return
        scope.launch { loadConversation(messageId) }
    }

    /** Seeds Demo on first launch, wakes snoozes, warms memory cache, and starts proactive background sync. */
    suspend fun ensureInitialized() = withContext(Dispatchers.IO) {
        if (dao.getAccounts().isEmpty()) {
            seedDemoMailbox()
        }
        // Self-heal duplicate "Default" flags (e.g. if both a real account and Demo were marked Default).
        val allAccounts = dao.getAccounts()
        val defaults = allAccounts.filter { it.isDefault }
        if (defaults.size > 1) {
            val winner = defaults.firstOrNull { it.toModel().provider != ProviderId.Demo } ?: defaults.first()
            allAccounts.forEach { acc ->
                if (acc.id != winner.id && acc.isDefault) {
                    dao.upsertAccount(acc.copy(isDefault = false))
                }
            }
        }
        senderAvatars.setOwnAccountEmails(allAccounts.map { it.toModel() }.filter { it.provider != ProviderId.Demo }.map { it.email })
        wakeDueSnoozes()
        val sends = dao.observeQueuedSends().first()
        for (s in sends) {
            if (s.status == QueuedSendStatus.Countdown.name || s.status == QueuedSendStatus.Sending.name) {
                dao.upsertQueuedSend(
                    s.copy(
                        status = if (s.status == QueuedSendStatus.Sending.name) {
                            QueuedSendStatus.Uncertain.name
                        } else {
                            QueuedSendStatus.WaitingOnline.name
                        },
                    ),
                )
            }
        }
        // Pre-warm memory cache (bodies + disk avatars in parallel) so Frame 0 and first tap are instant.
        coroutineScope {
            launch { warmMemoryCacheFromDisk() }
            launch {
                val prefs = preferencesStore.preferences.first()
                if (!prefs.hideEmailAddresses && prefs.remoteImagePolicy != RemoteImagePolicy.Never) {
                    val liveEmails = dao.getAccounts().map { it.toModel() }.filter { it.provider != ProviderId.Demo }.map { it.email }
                    val cachedMsgs = dao.getAllMessages().sortedByDescending { it.timestampMs }.take(120)
                    val seeds = buildList {
                        addAll(liveEmails)
                        cachedMsgs.forEach { add(it.fromAddress) }
                    }
                    senderAvatars.warmFromDisk(seeds)
                }
            }
        }

        _syncState.value = _syncState.value.copy(
            initialized = true,
            lastSyncAtMs = _syncState.value.lastSyncAtMs ?: System.currentTimeMillis(),
        )

        // Upgrade any legacy cached snippets (stripping HTML comments, [image: ...], raw URLs, dot-leaders)
        // and proactively warm avatars + refresh active live account(s) in background.
        scope.launch {
            runCatching {
                val prefs = preferencesStore.preferences.first()
                val liveAccounts = dao.getAccounts().map { it.toModel() }.filter { it.provider != ProviderId.Demo }
                senderAvatars.setOwnAccountEmails(liveAccounts.map { it.email })

                // Immediately fan out 40-way parallel HTTP/2 avatar prefetch for all visible cached senders.
                if (!prefs.hideEmailAddresses && prefs.remoteImagePolicy != RemoteImagePolicy.Never) {
                    val cachedMsgs = dao.getAllMessages().sortedByDescending { it.timestampMs }.take(120)
                    val seeds = buildList {
                        liveAccounts.forEach { add(it.email) }
                        cachedMsgs.forEach { add(it.fromAddress) }
                    }
                    scope.launch { senderAvatars.prefetchSenders(seeds) }
                }

                upgradeCachedSnippets()
                val activeLive = liveAccounts.firstOrNull { it.id == prefs.activeAccountId } ?: liveAccounts.firstOrNull()
                if (activeLive != null) {
                    // Pre-connect + SELECT INBOX on the Interactive lane in parallel with Sync so
                    // even an immediate tap on an uncached email skips TCP/TLS/LOGIN/SELECT!
                    scope.launch {
                        if (!hasCredentials(activeLive.id)) return@launch
                        sessionPool.prewarm(activeLive, { requireImapCredential(activeLive) }, ImapLane.Interactive, selectFolder = "INBOX")
                    }
                    // If this is a Google OAuth account without a cached local avatar yet, fetch its Google photo!
                    scope.launch {
                        if (googleOAuth.hasToken(activeLive.id) && !senderAvatars.hasCustomAvatar(activeLive.email)) {
                            val picUrl = googleOAuth.loadToken(activeLive.id)?.pictureUrl.orEmpty()
                            if (picUrl.isNotBlank()) {
                                val bytes = googleOAuth.downloadPictureBytes(picUrl)
                                if (bytes != null) senderAvatars.setCustomAvatar(activeLive.email, bytes)
                            }
                        }
                    }
                    syncAccount(activeLive.id, "INBOX", forceFolders = false)
                }
            }
        }
    }

    fun close() {
        googleOAuth.close()
        senderAvatars.close()
        scope.cancel()
    }

    /** Re-cleans cached snippets (stripping ASCII tables, comments, URLs) and backfills missing RFC threadIds. */
    private suspend fun upgradeCachedSnippets() {
        val msgs = dao.getAllMessages()
        val toUpdate = mutableListOf<MessageEntity>()
        for (m in msgs) {
            val body = dao.getBody(m.id)
            val betterSnippet = when {
                body != null -> HtmlReaderParser.extractBestSnippet(body.html, body.plainText, m.snippet)
                m.snippet.isNotBlank() -> MailFormat.cleanSnippet(m.snippet)
                else -> ""
            }
            val betterThread = m.threadId.ifBlank {
                deriveFallbackThreadId(m.messageId, m.inReplyTo, m.references)
            }
            if (betterSnippet != m.snippet || betterThread != m.threadId) {
                toUpdate += m.copy(snippet = betterSnippet, threadId = betterThread)
            }
        }
        if (toUpdate.isNotEmpty()) {
            dao.upsertMessages(toUpdate)
        }
    }

    private fun deriveFallbackThreadId(messageId: String, inReplyTo: String, references: String): String {
        val firstRef = MSG_ID_TOKEN_REGEX.find(references)?.value
        if (!firstRef.isNullOrBlank()) return "ref:${firstRef.lowercase()}"
        val replyTok = MSG_ID_TOKEN_REGEX.find(inReplyTo)?.value
        if (!replyTok.isNullOrBlank()) return "ref:${replyTok.lowercase()}"
        val selfTok = MSG_ID_TOKEN_REGEX.find(messageId)?.value
        return if (!selfTok.isNullOrBlank()) "ref:${selfTok.lowercase()}" else ""
    }

    private suspend fun warmMemoryCacheFromDisk() {
        val recent = dao.getAllMessages().sortedByDescending { it.timestampMs }.take(80)
        val detailsById = LinkedHashMap<String, MessageDetail>(recent.size)
        val byThread = LinkedHashMap<String, MutableList<MessageDetail>>()
        for (row in recent) {
            val body = dao.getBody(row.id) ?: continue
            val detail = MessageDetail(
                summary = row.toModel(),
                plainText = body.plainText,
                html = body.html,
                attachments = body.attachments(),
            )
            detailsById[row.id] = detail
            if (row.threadId.isNotBlank()) {
                val key = "${row.accountId}:${row.threadId}"
                byThread.getOrPut(key) { mutableListOf() }.add(detail)
            }
        }
        // Populate conversationCache for BOTH single-message AND multi-message threads (sorted oldest -> newest)
        // so tapping ANY recent email hits RAM on Frame 0 (0ms data wait!).
        for ((id, detail) in detailsById) {
            val threadId = detail.summary.threadId
            val list = if (threadId.isBlank()) {
                listOf(detail)
            } else {
                val key = "${detail.summary.accountId}:$threadId"
                byThread[key]?.sortedBy { it.summary.timestampMs } ?: listOf(detail)
            }
            conversationCache.put(id, list)
        }
    }

    suspend fun seedDemoMailbox(nowMs: Long = System.currentTimeMillis()) = withContext(Dispatchers.IO) {
        val bundle = DemoSeed.build(nowMs)
        dao.upsertAccount(AccountEntity.from(DemoSeed.account))
        dao.upsertFolders(bundle.folders.map { FolderEntity.from(it) })
        val threadMessages = bundle.threadChildren.values.flatten()
        val allDetails = (bundle.messages + threadMessages).distinctBy { it.summary.id }
        dao.upsertMessages(allDetails.map { MessageEntity.from(it.summary) })
        dao.upsertBodies(allDetails.map { MessageBodyEntity.from(it, nowMs) })
        dao.upsertDrafts(bundle.drafts.map { DraftEntity.from(it) })
        bundle.attachmentBytes.forEach { (id, bytes) ->
            File(attachmentDir, id).writeBytes(bytes)
        }
        preferencesStore.update { it.copy(activeAccountId = DemoSeed.ACCOUNT_ID) }
    }

    suspend fun wakeDueSnoozes(nowMs: Long = System.currentTimeMillis()) = withContext(Dispatchers.IO) {
        val all = dao.getAllMessages()
        for (msg in all) {
            val until = msg.snoozedUntilMs
            if (until != null && until <= nowMs) {
                dao.updateSnooze(msg.id, null)
                dao.updateUnread(msg.id, true)
            }
        }
    }

    fun hasGoogleClientConfigured(): Boolean = googleOAuth.hasConfiguredClient()
    fun googleClientIdPreview(): String? = googleOAuth.loadClient()?.clientId
    fun isGoogleOAuthAccount(accountId: String): Boolean = googleOAuth.hasToken(accountId)

    fun configureGoogleClientJson(rawJson: String): Result<GoogleDesktopClient> =
        googleOAuth.configureClientJson(rawJson)

    fun configureGoogleClientManual(clientId: String, clientSecret: String): Result<GoogleDesktopClient> =
        googleOAuth.configureClientManual(clientId, clientSecret)

    fun beginGoogleOAuth(loginHint: String? = null): Result<GoogleOAuthSession> =
        googleOAuth.beginLogin(loginHint)

    /**
     * Completes a Google Desktop OAuth PKCE flow, verifies both IMAP XOAUTH2 and SMTP XOAUTH2
     * (read-only), upgrades an existing App-Password Gmail account in-place (preserving IDs,
     * drafts, and cache), and automatically saves the user's real Google Account profile picture.
     */
    suspend fun completeGoogleOAuth(session: GoogleOAuthSession): Result<AccountIdentity> = withContext(Dispatchers.IO) {
        val login = googleOAuth.completeLogin(session).getOrElse { return@withContext Result.failure(it) }
        val existingAccounts = dao.getAccounts().map { it.toModel() }
        val existingMatch = existingAccounts.firstOrNull { it.email.equals(login.email, ignoreCase = true) }
        if (existingMatch != null && existingMatch.provider != ProviderId.Gmail) {
            return@withContext Result.failure(
                IllegalStateException("This address belongs to a different saved provider (${existingMatch.provider.displayName}); remove that account first."),
            )
        }

        val targetId = existingMatch?.id ?: "acc-${UUID.randomUUID()}"
        var finalToken = login.token
        if (finalToken.refreshToken.isBlank() && existingMatch != null) {
            val prev = googleOAuth.loadToken(existingMatch.id)
            if (prev != null && prev.remoteId == finalToken.remoteId && prev.clientId == finalToken.clientId) {
                finalToken = finalToken.copy(refreshToken = prev.refreshToken)
            }
        }
        if (finalToken.refreshToken.isBlank()) {
            return@withContext Result.failure(
                IllegalStateException("Google did not provide offline access; sign in again and allow access."),
            )
        }

        val identity = if (existingMatch != null) {
            existingMatch.copy(
                displayName = existingMatch.displayName.ifBlank { login.displayName },
                isDefault = true,
            )
        } else {
            AccountIdentity(
                id = targetId,
                email = login.email,
                displayName = login.displayName,
                provider = ProviderId.Gmail,
                isDefault = true,
            )
        }

        val server = identity.resolvedServer()
            ?: return@withContext Result.failure(IllegalStateException("Gmail server preset unavailable."))
        val bearer = MailCredential.OAuth2Bearer(finalToken.accessToken)

        try {
            // Verify BOTH IMAP XOAUTH2 (read-only LIST/FETCH) and SMTP XOAUTH2 (read-only AUTH).
            val (folders, inboxPath, page) = sessionPool.withClient(identity, { bearer }, ImapLane.Sync) { imap ->
                val f = imap.listFolders(identity.id)
                val inbox = f.firstOrNull { it.role == FolderRole.Inbox }?.path ?: "INBOX"
                val p = imap.listMessages(identity.id, inbox, limit = PAGE_SIZE)
                Triple(f, inbox, p)
            }
            SmtpClient(server).verifyAuth(identity.email, bearer)

            // Save encrypted OAuth token and clear obsolete password for upgraded accounts.
            googleOAuth.saveToken(identity.id, finalToken)
            secrets.clearPassword(identity.id)
            // Drop any legacy password-authenticated IMAP sockets on other lanes.
            if (existingMatch != null) {
                sessionPool.closeAccount(identity.id)
            }

            existingAccounts.forEach { acc ->
                if (acc.id != identity.id && acc.isDefault) {
                    dao.upsertAccount(AccountEntity.from(acc.copy(isDefault = false)))
                }
            }
            dao.upsertAccount(AccountEntity.from(identity))
            senderAvatars.setOwnAccountEmails(
                dao.getAccounts().map { it.toModel() }.filter { it.provider != ProviderId.Demo }.map { it.email },
            )
            // Apply the user's real Google Account profile picture immediately everywhere!
            if (login.avatarBytes != null && login.avatarBytes.isNotEmpty()) {
                senderAvatars.setCustomAvatar(identity.email, login.avatarBytes)
            }

            dao.upsertFolders(folders.map { FolderEntity.from(it) })
            mergeFetchedHeaders(identity.id, page.messages)
            if (page.nextBeforeUid > 0L) {
                nextPageCursors[cursorKey(identity.id, inboxPath)] = page.nextBeforeUid
            }
            preferencesStore.update { it.copy(activeAccountId = identity.id) }
            _syncState.value = _syncState.value.copy(lastSyncAtMs = System.currentTimeMillis(), offlineError = null)
            scheduleProactivePrefetch(identity.id, inboxPath, prefetchNextPage = true)
            Result.success(identity)
        } catch (e: Exception) {
            if (existingMatch == null) {
                sessionPool.closeAccount(identity.id)
            }
            Result.failure(e)
        }
    }

    private fun hasCredentials(accountId: String): Boolean =
        googleOAuth.hasToken(accountId) || !secrets.getPassword(accountId).isNullOrBlank()

    private suspend fun requireImapCredential(account: AccountIdentity): MailCredential {
        if (googleOAuth.hasToken(account.id)) {
            return googleOAuth.validCredential(account.id)
        }
        val pw = secrets.getPassword(account.id)
            ?: throw IllegalStateException("Credentials missing for ${account.email}. Sign in again in Settings.")
        return MailCredential.Password(pw)
    }

    private suspend fun requireSmtpCredential(account: AccountIdentity): MailCredential {
        if (googleOAuth.hasToken(account.id)) {
            return googleOAuth.validCredential(account.id)
        }
        val pw = secrets.getSmtpPassword(account.id) ?: secrets.getPassword(account.id)
            ?: throw IllegalStateException("Credentials missing for ${account.email}. Sign in again in Settings.")
        return MailCredential.Password(pw)
    }

    /** Connects and verifies a real IMAP/SMTP account, saves encrypted credentials, fetches page 1, and immediately prefetches bodies. */
    suspend fun addImapAccount(
        identity: AccountIdentity,
        password: String,
        smtpPassword: String? = null,
    ): Result<AccountIdentity> = withContext(Dispatchers.IO) {
        if (identity.resolvedServer() == null) {
            return@withContext Result.failure(IllegalArgumentException("Enter valid IMAP and SMTP server settings."))
        }
        try {
            val cred = MailCredential.Password(password)
            val (folders, inboxPath, page) = sessionPool.withClient(identity, { cred }, ImapLane.Sync) { imap ->
                val f = imap.listFolders(identity.id)
                val inbox = f.firstOrNull { it.role == FolderRole.Inbox }?.path ?: "INBOX"
                val p = imap.listMessages(identity.id, inbox, limit = PAGE_SIZE)
                Triple(f, inbox, p)
            }
            secrets.putPassword(identity.id, password)
            if (!smtpPassword.isNullOrBlank()) secrets.putSmtpPassword(identity.id, smtpPassword)

            if (identity.isDefault) {
                dao.getAccounts().forEach { existing ->
                    if (existing.id != identity.id && existing.isDefault) {
                        dao.upsertAccount(existing.copy(isDefault = false))
                    }
                }
            }
            dao.upsertAccount(AccountEntity.from(identity))
            senderAvatars.setOwnAccountEmails(
                dao.getAccounts().map { it.toModel() }.filter { it.provider != ProviderId.Demo }.map { it.email },
            )
            dao.upsertFolders(folders.map { FolderEntity.from(it) })
            dao.upsertMessages(page.messages.map { MessageEntity.from(it) })
            if (page.nextBeforeUid > 0L) {
                nextPageCursors[cursorKey(identity.id, inboxPath)] = page.nextBeforeUid
            }
            preferencesStore.update { it.copy(activeAccountId = identity.id) }
            _syncState.value = _syncState.value.copy(lastSyncAtMs = System.currentTimeMillis(), offlineError = null)

            // Immediately start proactive body + next-page prefetching in background!
            scheduleProactivePrefetch(identity.id, inboxPath, prefetchNextPage = true)
            Result.success(identity)
        } catch (e: Exception) {
            sessionPool.closeAccount(identity.id)
            Result.failure(e)
        }
    }

    suspend fun updateAccount(identity: AccountIdentity) = withContext(Dispatchers.IO) {
        if (identity.isDefault) {
            dao.getAccounts().forEach {
                if (it.id != identity.id && it.isDefault) {
                    dao.upsertAccount(it.copy(isDefault = false))
                }
            }
        }
        dao.upsertAccount(AccountEntity.from(identity))
    }

    suspend fun removeAccount(accountId: String) = withContext(Dispatchers.IO) {
        prefetchJobs.remove(accountId)?.cancel()
        sessionPool.closeAccount(accountId)
        secrets.removeAllForAccount(accountId)
        dao.deleteBodiesForAccount(accountId)
        dao.deleteMessagesForAccount(accountId)
        dao.deleteFoldersForAccount(accountId)
        dao.deleteDraftsForAccount(accountId)
        dao.deleteAccount(accountId)
        conversationCache.evictAll()
        val remaining = dao.getAccounts()
        if (remaining.isEmpty()) {
            seedDemoMailbox()
        } else {
            preferencesStore.update { prefs ->
                if (prefs.activeAccountId == accountId) prefs.copy(activeAccountId = remaining.first().id) else prefs
            }
        }
    }

    /**
     * Syncs a folder quickly over the persistent interactive IMAP session, then launches
     * proactive background body prefetch + next-page prefetch.
     */
    suspend fun syncAccount(
        accountId: String,
        folderPath: String = "INBOX",
        forceFolders: Boolean = true,
        minIntervalMs: Long = 0L,
    ): String? = withContext(Dispatchers.IO) {
        val account = dao.getAccount(accountId)?.toModel() ?: return@withContext null
        val syncKey = "$accountId:$folderPath"
        val now = System.currentTimeMillis()
        if (minIntervalMs > 0L) {
            val prev = lastSyncByKey[syncKey] ?: 0L
            if (now - prev < minIntervalMs) {
                // Still ensure any uncached bodies get prefetched!
                scheduleProactivePrefetch(accountId, folderPath, prefetchNextPage = false)
                return@withContext null
            }
        }
        _syncState.value = _syncState.value.copy(syncing = true)
        try {
            wakeDueSnoozes()
            if (account.provider == ProviderId.Demo) {
                delay(180)
                lastSyncByKey[syncKey] = System.currentTimeMillis()
                _syncState.value = _syncState.value.copy(syncing = false, lastSyncAtMs = System.currentTimeMillis(), offlineError = null)
                return@withContext null
            }
            if (!hasCredentials(account.id)) {
                return@withContext "Sign-in missing for ${account.email}. Reconnect in Settings."
            }

            val cachedFolders = dao.getFolders(account.id).map { it.toModel() }
            val needFolders = forceFolders || cachedFolders.isEmpty()

            val (freshFolders, targetFolder, page) = sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Sync) { imap ->
                val folders = if (needFolders) imap.listFolders(account.id) else cachedFolders
                val target = folders.firstOrNull { it.path == folderPath }?.path
                    ?: folders.firstOrNull { it.role == FolderRole.Inbox }?.path
                    ?: "INBOX"
                Triple(if (needFolders) folders else null, target, imap.listMessages(account.id, target, limit = PAGE_SIZE))
            }
            if (freshFolders != null) {
                dao.upsertFolders(freshFolders.map { FolderEntity.from(it) })
            }

            mergeFetchedHeaders(account.id, page.messages)
            if (page.nextBeforeUid > 0L) {
                nextPageCursors[cursorKey(account.id, targetFolder)] = page.nextBeforeUid
            } else {
                nextPageCursors.remove(cursorKey(account.id, targetFolder))
            }
            lastSyncByKey[syncKey] = System.currentTimeMillis()
            _syncState.value = _syncState.value.copy(syncing = false, lastSyncAtMs = System.currentTimeMillis(), offlineError = null)

            // Proactively fetch uncached bodies + pre-warm next page in background lane!
            scheduleProactivePrefetch(account.id, targetFolder, prefetchNextPage = true)
            null
        } catch (e: Exception) {
            val msg = e.message?.ifBlank { null } ?: "Couldn't reach ${account.provider.displayName}. Cached mail stays available."
            _syncState.value = _syncState.value.copy(syncing = false, offlineError = msg)
            msg
        }
    }

    /** Loads the next page of older messages in [folderPath] seamlessly when scrolling near the bottom. */
    suspend fun loadMoreMessages(accountId: String, folderPath: String): Boolean = withContext(Dispatchers.IO) {
        val account = dao.getAccount(accountId)?.toModel() ?: return@withContext false
        if (account.provider == ProviderId.Demo) return@withContext false
        val key = cursorKey(accountId, folderPath)
        val cursor = nextPageCursors[key] ?: run {
            val existing = dao.getMessagesForAccount(accountId).filter { it.folderPath == folderPath }
            existing.minOfOrNull { it.uid } ?: return@withContext false
        }
        if (cursor <= 1L || _syncState.value.loadingMore) return@withContext false
        if (!hasCredentials(accountId)) return@withContext false

        _syncState.value = _syncState.value.copy(loadingMore = true)
        return@withContext try {
            val page = sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Sync) { imap ->
                imap.listMessages(accountId, folderPath, limit = PAGE_SIZE, beforeUid = cursor)
            }
            mergeFetchedHeaders(accountId, page.messages)
            if (page.nextBeforeUid > 0L) {
                nextPageCursors[key] = page.nextBeforeUid
            } else {
                nextPageCursors.remove(key)
            }
            _syncState.value = _syncState.value.copy(loadingMore = false)
            scheduleProactivePrefetch(accountId, folderPath, prefetchNextPage = false)
            page.messages.isNotEmpty()
        } catch (_: Exception) {
            _syncState.value = _syncState.value.copy(loadingMore = false)
            false
        }
    }

    /**
     * Proactively prefetches message bodies in batches on the dedicated Background IMAP lane
     * (never blocking user taps!) and pre-warms remote images for the top emails.
     */
    fun scheduleProactivePrefetch(accountId: String, folderPath: String, prefetchNextPage: Boolean) {
        prefetchJobs[accountId]?.cancel()
        prefetchJobs[accountId] = scope.launch {
            try {
                val account = dao.getAccount(accountId)?.toModel() ?: return@launch
                if (account.provider == ProviderId.Demo) return@launch
                if (!hasCredentials(account.id)) return@launch
                val credProvider: suspend () -> MailCredential = { requireImapCredential(account) }
                val prefs = preferencesStore.preferences.first()
                val prefetchImages = !prefs.hideEmailAddresses && prefs.remoteImagePolicy == RemoteImagePolicy.Always

                // Pre-warm + pre-SELECT the Interactive lane in parallel so tapping ANY uncached email costs 1 RTT (~120ms)!
                scope.launch { sessionPool.prewarm(account, credProvider, ImapLane.Interactive, selectFolder = folderPath) }

                val allAccountMsgs = dao.getMessagesForAccount(accountId)
                val sortedFolderMsgs = allAccountMsgs
                    .filter { it.folderPath == folderPath }
                    .sortedByDescending { it.timestampMs }
                val folderMsgs = sortedFolderMsgs
                    .take(PREFETCH_BODY_LIMIT)
                    .map { it.toModel() }

                // Pre-warm sender (and Sent recipient) profile pictures / brand logos in parallel for top 120 rows.
                if (!prefs.hideEmailAddresses && prefs.remoteImagePolicy != RemoteImagePolicy.Never) {
                    val isSent = folderPath.contains("sent", ignoreCase = true)
                    val avatarEmails = sortedFolderMsgs.take(120).mapNotNull { m ->
                        if (isSent && m.to.isNotBlank()) {
                            MimeCodec.parseMailboxAddress(m.to.substringBefore(',').trim()).second
                        } else {
                            m.fromAddress
                        }
                    }
                    scope.launch { senderAvatars.prefetchSenders(avatarEmails) }
                }

                // Also ensure already-downloaded bodies in this folder are warm in RAM conversationCache.
                val cachedInFolder = folderMsgs.filter { dao.getBody(it.id) != null }
                for (msg in cachedInFolder) {
                    if (conversationCache.get(msg.id) == null) {
                        val b = dao.getBody(msg.id) ?: continue
                        val d = MessageDetail(msg, b.plainText, b.html, b.attachments())
                        cacheDetailInMemory(d)
                    }
                }

                val uncached = folderMsgs.filter { msg -> dao.getBody(msg.id) == null }
                val fastUncached = uncached.filter { it.sizeBytes <= FAST_PREFETCH_BYTES }
                val largeUncached = uncached.filter { it.sizeBytes > FAST_PREFETCH_BYTES }.take(MAX_LARGE_PREFETCH)

                // Split fast uncached batches across 2 parallel background IMAP lanes for 2x prefetch speed!
                val batches = buildList {
                    if (fastUncached.isNotEmpty()) add(fastUncached.take(FIRST_BATCH_SIZE))
                    if (fastUncached.size > FIRST_BATCH_SIZE) {
                        addAll(fastUncached.drop(FIRST_BATCH_SIZE).chunked(NEXT_BATCH_SIZE))
                    }
                }

                suspend fun runBatchOnLane(lane: ImapLane, indexedBatches: List<Pair<Int, List<MessageSummary>>>) {
                    for ((batchIndex, batch) in indexedBatches) {
                        val urlsToWarm = mutableListOf<String>()
                        sessionPool.withClient(account, credProvider, lane) { imap ->
                            imap.fetchFullMessagesBatch(batch) { detail, attBytes ->
                                val now = System.currentTimeMillis()
                                attBytes.forEach { (id, bytes) -> File(attachmentDir, id).writeBytes(bytes) }
                                cacheDetailInMemory(detail)
                                if (prefetchImages && batchIndex < 2 && detail.html.isNotBlank()) {
                                    urlsToWarm += HtmlReaderParser.parse(detail.html).remoteImageUrls.take(4)
                                }
                                scope.launch {
                                    dao.upsertMessage(MessageEntity.from(detail.summary))
                                    dao.upsertBody(MessageBodyEntity.from(detail, now))
                                }
                            }
                        }
                        if (urlsToWarm.isNotEmpty()) {
                            scope.launch { remoteImages.prefetchUrls(urlsToWarm) }
                        }
                    }
                }

                if (batches.size <= 1) {
                    runBatchOnLane(ImapLane.Background, batches.mapIndexed { i, b -> i to b })
                } else {
                    val indexed = batches.mapIndexed { i, b -> i to b }
                    val even = indexed.filter { it.first % 2 == 0 }
                    val odd = indexed.filter { it.first % 2 == 1 }
                    coroutineScope {
                        launch { runBatchOnLane(ImapLane.Background, even) }
                        launch { runBatchOnLane(ImapLane.Background2, odd) }
                    }
                }

                // Step 1b: Text-first prefetch for large emails (> 384 KB) via BODYSTRUCTURE so even
                // emails with huge PDF attachments open in 0ms without downloading megabytes up front!
                if (largeUncached.isNotEmpty()) {
                    val urlsToWarm = mutableListOf<String>()
                    sessionPool.withClient(account, credProvider, ImapLane.Background) { imap ->
                        for (msg in largeUncached) {
                            val pair = runCatching { imap.fetchFullMessage(msg) }.getOrNull() ?: continue
                            val (detail, attBytes) = pair
                            val now = System.currentTimeMillis()
                            attBytes.forEach { (id, bytes) -> File(attachmentDir, id).writeBytes(bytes) }
                            cacheDetailInMemory(detail)
                            if (prefetchImages && detail.html.isNotBlank()) {
                                urlsToWarm += HtmlReaderParser.parse(detail.html).remoteImageUrls.take(2)
                            }
                            scope.launch {
                                dao.upsertMessage(MessageEntity.from(detail.summary))
                                dao.upsertBody(MessageBodyEntity.from(detail, now))
                            }
                        }
                    }
                    if (urlsToWarm.isNotEmpty()) {
                        scope.launch { remoteImages.prefetchUrls(urlsToWarm) }
                    }
                }

                // Step 2: Proactively prefetch page 2 headers in background so scrolling past 20 emails feels instant!
                if (prefetchNextPage) {
                    val key = cursorKey(accountId, folderPath)
                    val cursor = nextPageCursors[key]
                    if (cursor != null && cursor > 1L) {
                        val existingCount = dao.getMessagesForAccount(accountId).count { it.folderPath == folderPath }
                        if (existingCount < PAGE_SIZE * 2) {
                            val page2 = sessionPool.withClient(account, credProvider, ImapLane.Background) { imap ->
                                imap.listMessages(accountId, folderPath, limit = PAGE_SIZE, beforeUid = cursor)
                            }
                            mergeFetchedHeaders(accountId, page2.messages)
                            if (page2.nextBeforeUid > 0L) {
                                nextPageCursors[key] = page2.nextBeforeUid
                            } else {
                                nextPageCursors.remove(key)
                            }
                        }
                    }
                }
            } catch (c: CancellationException) {
                throw c
            } catch (_: Exception) {
                // Background prefetch failures are silent; on-demand open still works cleanly.
            }
        }
    }

    private suspend fun mergeFetchedHeaders(accountId: String, incoming: List<MessageSummary>) {
        if (incoming.isEmpty()) return
        val existingById = dao.getMessagesForAccount(accountId).associateBy { it.id }
        val merged = incoming.map { msg ->
            val old = existingById[msg.id]
            if (old != null) {
                msg.copy(
                    threadId = msg.threadId.ifBlank { old.threadId },
                    snippet = msg.snippet.ifBlank { old.snippet },
                    hasAttachments = msg.hasAttachments || old.hasAttachments,
                    attachmentCount = maxOf(msg.attachmentCount, old.attachmentCount),
                    attachmentPreviewName = msg.attachmentPreviewName ?: old.attachmentPreviewName,
                    snoozedUntilMs = old.snoozedUntilMs,
                )
            } else {
                msg
            }
        }
        dao.upsertMessages(merged.map { MessageEntity.from(it) })
    }

    /** Inserts/merges [detail] into hot RAM conversationCache so immediate taps never show a loading shell. */
    private fun cacheDetailInMemory(detail: MessageDetail) {
        val id = detail.summary.id
        val existing = conversationCache.get(id)
        if (existing == null || detail.summary.threadId.isBlank()) {
            conversationCache.put(id, listOf(detail))
            return
        }
        val merged = (existing.filterNot { it.summary.id == id } + detail).sortedBy { it.summary.timestampMs }
        for (m in merged) {
            conversationCache.put(m.summary.id, merged)
        }
    }

    /** Loads a message and its conversation thread from memory -> SQLite -> interactive IMAP session. */
    suspend fun loadConversation(messageId: String): Result<List<MessageDetail>> =
        loadConversationProgressive(messageId) {}

    /**
     * Progressive conversation loader:
     * 1. Immediately invokes [onPartial] with whatever messages in the thread are already cached in SQLite
     *    (`< 4ms`, ZERO loading wait when the tapped message is cached!).
     * 2. Fetches ONLY missing messages (if any) over the pre-warmed Interactive IMAP session and returns
     *    the complete thread.
     */
    suspend fun loadConversationProgressive(
        messageId: String,
        onPartial: (List<MessageDetail>) -> Unit,
    ): Result<List<MessageDetail>> {
        // Fast synchronous check for cached partial while awaiting any shared in-flight network load.
        val existing = inFlightConversations[messageId]
        if (existing != null) {
            conversationCache.get(messageId)?.takeIf { it.isNotEmpty() }?.let(onPartial)
            return existing.await()
        }

        val deferred = scope.async {
            loadConversationInternal(messageId, onPartial)
        }
        val raced = inFlightConversations.putIfAbsent(messageId, deferred)
        if (raced != null) {
            deferred.cancel()
            conversationCache.get(messageId)?.takeIf { it.isNotEmpty() }?.let(onPartial)
            return raced.await()
        }
        return try {
            deferred.await()
        } finally {
            inFlightConversations.remove(messageId, deferred)
        }
    }

    private suspend fun loadConversationInternal(
        messageId: String,
        onPartial: (List<MessageDetail>) -> Unit,
    ): Result<List<MessageDetail>> = withContext(Dispatchers.IO) {
        val anchor = dao.getMessage(messageId)?.toModel()
            ?: return@withContext Result.failure(IllegalStateException("Message no longer available."))
        val threadRows = if (anchor.threadId.isNotBlank()) {
            dao.getThreadMessages(anchor.accountId, anchor.threadId).map { it.toModel() }.ifEmpty { listOf(anchor) }
        } else {
            listOf(anchor)
        }
        val missing = mutableListOf<MessageSummary>()
        val cachedMap = LinkedHashMap<String, MessageDetail>()

        for (row in threadRows) {
            val cachedBody = dao.getBody(row.id)
            if (cachedBody != null) {
                cachedMap[row.id] = MessageDetail(
                    summary = row,
                    plainText = cachedBody.plainText,
                    html = cachedBody.html,
                    attachments = cachedBody.attachments(),
                )
            } else {
                missing += row
            }
        }

        // Emit cached messages IMMEDIATELY (< 4ms!) so Reader renders on Frame 0 without waiting for
        // any uncached older/Sent thread siblings over IMAP!
        if (cachedMap.isNotEmpty() && missing.isNotEmpty()) {
            val partial = threadRows.mapNotNull { cachedMap[it.id] }
            if (partial.isNotEmpty()) {
                conversationCache.put(messageId, partial)
                onPartial(partial)
            }
        }

        if (missing.isNotEmpty()) {
            // Prioritize fetching the tapped anchor first if it's missing, then siblings.
            val orderedMissing = missing.sortedByDescending { it.id == anchor.id }
            val fetched = fetchBodiesInteractive(orderedMissing) { batchFetched ->
                cachedMap.putAll(batchFetched)
                val partial = threadRows.mapNotNull { cachedMap[it.id] }
                if (partial.isNotEmpty()) {
                    conversationCache.put(messageId, partial)
                    onPartial(partial)
                }
            }
            cachedMap.putAll(fetched)
        }

        val details = threadRows.map { row ->
            cachedMap[row.id] ?: MessageDetail(
                summary = row,
                plainText = row.snippet.ifBlank { "Connect to download this message." },
            )
        }
        for (row in threadRows) {
            conversationCache.put(row.id, details)
        }
        Result.success(details)
    }

    private suspend fun fetchBodiesInteractive(
        summaries: List<MessageSummary>,
        onFolderBatchFetched: ((Map<String, MessageDetail>) -> Unit)? = null,
    ): Map<String, MessageDetail> {
        val first = summaries.firstOrNull() ?: return emptyMap()
        val account = dao.getAccount(first.accountId)?.toModel() ?: return emptyMap()
        if (account.provider == ProviderId.Demo) return emptyMap()
        if (!hasCredentials(account.id)) return emptyMap()
        val out = LinkedHashMap<String, MessageDetail>()
        val groups = summaries.groupBy { it.folderPath }.values.toList()
        for ((index, group) in groups.withIndex()) {
            val small = group.filter { it.sizeBytes <= LARGE_INTERACTIVE_BYTES }
            val large = group.filter { it.sizeBytes > LARGE_INTERACTIVE_BYTES }
            val fetched = runCatching {
                sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Interactive) { imap ->
                    val combined = LinkedHashMap<String, Pair<MessageDetail, Map<String, ByteArray>>>()
                    if (small.size == 1) {
                        val s = small.first()
                        combined[s.id] = imap.fetchFullMessage(s)
                    } else if (small.size > 1) {
                        combined.putAll(imap.fetchFullMessagesBatch(small))
                    }
                    for (big in large) {
                        combined[big.id] = imap.fetchFullMessage(big)
                    }
                    combined
                }
            }.getOrNull() ?: continue
            val now = System.currentTimeMillis()
            val batchDetails = LinkedHashMap<String, MessageDetail>(fetched.size)
            for ((id, pair) in fetched) {
                val (detail, attBytes) = pair
                dao.upsertMessage(MessageEntity.from(detail.summary))
                dao.upsertBody(MessageBodyEntity.from(detail, now))
                attBytes.forEach { (attId, bytes) -> File(attachmentDir, attId).writeBytes(bytes) }
                out[id] = detail
                batchDetails[id] = detail
            }
            if (batchDetails.isNotEmpty() && index < groups.lastIndex) {
                onFolderBatchFetched?.invoke(batchDetails)
            }
        }
        return out
    }

    /** Downloads full attachments on demand for a message originally fetched via text-first BODYSTRUCTURE. */
    suspend fun downloadAttachments(messageId: String): Boolean = withContext(Dispatchers.IO) {
        val msg = dao.getMessage(messageId)?.toModel() ?: return@withContext false
        val account = dao.getAccount(msg.accountId)?.toModel() ?: return@withContext false
        if (account.provider == ProviderId.Demo) return@withContext false
        if (!hasCredentials(account.id)) return@withContext false
        val pair = runCatching {
            sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Interactive) { imap ->
                imap.fetchFullMessageWithAttachments(msg)
            }
        }.getOrNull() ?: return@withContext false
        val (detail, attBytes) = pair
        attBytes.forEach { (attId, bytes) -> File(attachmentDir, attId).writeBytes(bytes) }
        dao.upsertMessage(MessageEntity.from(detail.summary))
        dao.upsertBody(MessageBodyEntity.from(detail, System.currentTimeMillis()))
        conversationCache.remove(messageId)
        true
    }

    fun attachmentFile(attachmentId: String): File? =
        File(attachmentDir, attachmentId).takeIf { it.isFile }

    suspend fun setRead(messageIds: List<String>, unread: Boolean): UndoReceipt.ReadToggle = withContext(Dispatchers.IO) {
        val prev = mutableListOf<Pair<String, Boolean>>()
        val entities = messageIds.mapNotNull { dao.getMessage(it) }
        for (e in entities) {
            prev += e.id to e.unread
            dao.updateUnread(e.id, unread)
            updateCachedSummary(e.id) { it.copy(unread = unread) }
        }
        scope.launch {
            for (e in entities) {
                syncFlagRemote(e.toModel(), "\\Seen", enabled = !unread)
            }
        }
        val label = when {
            entities.size == 1 -> if (unread) "Marked unread" else "Marked read"
            else -> if (unread) "Marked ${entities.size} unread" else "Marked ${entities.size} read"
        }
        UndoReceipt.ReadToggle(label, prev)
    }

    suspend fun setStarred(messageIds: List<String>, starred: Boolean): UndoReceipt.StarToggle = withContext(Dispatchers.IO) {
        val prev = mutableListOf<Pair<String, Boolean>>()
        val entities = messageIds.mapNotNull { dao.getMessage(it) }
        for (e in entities) {
            prev += e.id to e.starred
            dao.updateStarred(e.id, starred)
            updateCachedSummary(e.id) { it.copy(starred = starred) }
        }
        scope.launch {
            for (e in entities) {
                syncFlagRemote(e.toModel(), "\\Flagged", enabled = starred)
            }
        }
        val label = if (starred) "Starred" else "Removed star"
        UndoReceipt.StarToggle(label, prev)
    }

    /** Updates cached conversation summaries in-place so marking read on tap never evicts the 0ms cache! */
    private fun updateCachedSummary(messageId: String, transform: (MessageSummary) -> MessageSummary) {
        summaryCache[messageId]?.let { summaryCache[messageId] = transform(it) }
        val cached = conversationCache.get(messageId) ?: return
        conversationCache.put(
            messageId,
            cached.map { d -> if (d.summary.id == messageId) d.copy(summary = transform(d.summary)) else d },
        )
    }

    suspend fun moveMessages(
        messageIds: List<String>,
        targetRole: FolderRole,
        explicitFolderPath: String? = null,
        explicitFolderLabel: String? = null,
    ): UndoReceipt.FolderMove =
        withContext(Dispatchers.IO) {
            val moves = mutableListOf<Triple<String, String, String>>()
            val entities = messageIds.mapNotNull { dao.getMessage(it) }
            for (e in entities) {
                val folders = dao.getFolders(e.accountId).map { it.toModel() }
                val dest = explicitFolderPath
                    ?: folders.firstOrNull { it.role == targetRole }?.path
                    ?: when (targetRole) {
                        FolderRole.Archive -> folders.firstOrNull { it.role == FolderRole.All }?.path ?: "Archive"
                        FolderRole.Trash -> "Trash"
                        FolderRole.Spam -> "Spam"
                        FolderRole.Inbox -> "INBOX"
                        else -> targetRole.defaultLabel
                    }
                if (e.folderPath != dest) {
                    moves += Triple(e.id, e.folderPath, dest)
                    dao.updateFolder(e.id, dest)
                    if (targetRole == FolderRole.Inbox && e.snoozedUntilMs != null) {
                        dao.updateSnooze(e.id, null)
                    }
                    conversationCache.remove(e.id)
                }
            }
            scope.launch {
                for ((id, from, to) in moves) {
                    val entity = dao.getMessage(id) ?: continue
                    syncMoveRemote(entity.toModel().copy(folderPath = from), to)
                }
            }
            val verb = when {
                !explicitFolderLabel.isNullOrBlank() -> "Moved to $explicitFolderLabel"
                targetRole == FolderRole.Archive -> "Archived"
                targetRole == FolderRole.Trash -> "Moved to Trash"
                targetRole == FolderRole.Spam -> "Reported spam"
                targetRole == FolderRole.Inbox -> "Moved to Inbox"
                else -> "Moved"
            }
            val label = if (moves.size <= 1) verb else "$verb (${moves.size})"
            UndoReceipt.FolderMove(label, moves)
        }

    suspend fun deletePermanently(messageIds: List<String>) = withContext(Dispatchers.IO) {
        messageIds.forEach {
            dao.deleteMessage(it)
            conversationCache.remove(it)
        }
    }

    suspend fun snoozeMessage(messageId: String, untilMs: Long, label: String): UndoReceipt.SnoozeAction =
        snoozeMessages(listOf(messageId), untilMs, label)

    suspend fun snoozeMessages(messageIds: List<String>, untilMs: Long, label: String): UndoReceipt.SnoozeAction =
        withContext(Dispatchers.IO) {
            val prev = messageIds.map { id -> id to dao.getMessage(id)?.snoozedUntilMs }
            messageIds.forEach { dao.updateSnooze(it, untilMs) }
            val text = if (messageIds.size <= 1) "Snoozed until $label" else "Snoozed ${messageIds.size} until $label"
            UndoReceipt.SnoozeAction(text, prev)
        }

    suspend fun unsnoozeMessage(messageId: String) = unsnoozeMessages(listOf(messageId))

    suspend fun unsnoozeMessages(messageIds: List<String>): UndoReceipt.SnoozeAction = withContext(Dispatchers.IO) {
        val prev = messageIds.map { id -> id to dao.getMessage(id)?.snoozedUntilMs }
        messageIds.forEach { dao.updateSnooze(it, null) }
        val text = if (messageIds.size <= 1) "Unsnoozed" else "Unsnoozed (${messageIds.size})"
        UndoReceipt.SnoozeAction(text, prev)
    }

    suspend fun applyUndo(receipt: UndoReceipt) = withContext(Dispatchers.IO) {
        when (receipt) {
            is UndoReceipt.FolderMove -> {
                for ((id, from, to) in receipt.moves) {
                    dao.updateFolder(id, from)
                    conversationCache.remove(id)
                    val entity = dao.getMessage(id)
                    if (entity != null) {
                        scope.launch { syncMoveRemote(entity.toModel().copy(folderPath = to), from) }
                    }
                }
            }
            is UndoReceipt.ReadToggle -> {
                for ((id, wasUnread) in receipt.previous) {
                    dao.updateUnread(id, wasUnread)
                    conversationCache.remove(id)
                    val entity = dao.getMessage(id)
                    if (entity != null) {
                        scope.launch { syncFlagRemote(entity.toModel(), "\\Seen", !wasUnread) }
                    }
                }
            }
            is UndoReceipt.StarToggle -> {
                for ((id, wasStarred) in receipt.previous) {
                    dao.updateStarred(id, wasStarred)
                    conversationCache.remove(id)
                    val entity = dao.getMessage(id)
                    if (entity != null) {
                        scope.launch { syncFlagRemote(entity.toModel(), "\\Flagged", wasStarred) }
                    }
                }
            }
            is UndoReceipt.SnoozeAction -> {
                for ((id, prevMs) in receipt.previous) {
                    dao.updateSnooze(id, prevMs)
                }
            }
        }
    }

    suspend fun getDraftExact(draftId: String): DraftRecord? = withContext(Dispatchers.IO) {
        dao.getDraft(draftId)?.toModel()
    }

    suspend fun saveDraft(draft: DraftRecord): DraftRecord = withContext(Dispatchers.IO) {
        val stamped = draft.copy(updatedAtMs = System.currentTimeMillis())
        dao.upsertDraft(DraftEntity.from(stamped))
        stamped
    }

    suspend fun deleteDraft(draftId: String) = withContext(Dispatchers.IO) {
        dao.deleteDraft(draftId)
    }

    suspend fun queueSend(
        accountId: String,
        draftId: String?,
        to: String,
        cc: String,
        bcc: String,
        subject: String,
        body: String,
        inReplyTo: String = "",
        references: String = "",
        attachments: List<DraftAttachment> = emptyList(),
        delaySeconds: Int,
    ): QueuedSend = withContext(Dispatchers.IO) {
        val now = System.currentTimeMillis()
        val sendId = "send-${UUID.randomUUID()}"
        val item = QueuedSend(
            id = sendId,
            accountId = accountId,
            draftId = draftId,
            to = to.trim(),
            cc = cc.trim(),
            bcc = bcc.trim(),
            subject = subject.trim(),
            body = body,
            inReplyTo = inReplyTo,
            references = references,
            attachments = attachments,
            sendAfterMs = now + delaySeconds * 1000L,
            createdAtMs = now,
            status = if (delaySeconds > 0) QueuedSendStatus.Countdown else QueuedSendStatus.Sending,
        )
        dao.upsertQueuedSend(QueuedSendEntity.from(item))
        if (draftId != null) dao.deleteDraft(draftId)

        val job = scope.launch {
            if (delaySeconds > 0) {
                delay(delaySeconds * 1000L)
            }
            transmitQueuedSend(sendId)
        }
        sendTimers[sendId] = job
        item
    }

    suspend fun cancelQueuedSend(sendId: String): DraftRecord? = withContext(Dispatchers.IO) {
        sendTimers.remove(sendId)?.cancel()
        val item = dao.getQueuedSend(sendId)?.toModel() ?: return@withContext null
        if (item.status == QueuedSendStatus.Sending) return@withContext null
        dao.deleteQueuedSend(sendId)
        val restored = DraftRecord(
            id = item.draftId ?: "draft-${UUID.randomUUID()}",
            accountId = item.accountId,
            to = item.to,
            cc = item.cc,
            bcc = item.bcc,
            subject = item.subject,
            body = item.body,
            inReplyTo = item.inReplyTo,
            references = item.references,
            attachments = item.attachments,
            updatedAtMs = System.currentTimeMillis(),
        )
        dao.upsertDraft(DraftEntity.from(restored))
        restored
    }

    suspend fun retryQueuedSend(sendId: String) {
        scope.launch { transmitQueuedSend(sendId) }
    }

    private suspend fun transmitQueuedSend(sendId: String) = withContext(Dispatchers.IO) {
        val entity = dao.getQueuedSend(sendId) ?: return@withContext
        val item = entity.toModel()
        dao.upsertQueuedSend(entity.copy(status = QueuedSendStatus.Sending.name, lastError = null))
        val account = dao.getAccount(item.accountId)?.toModel()
        if (account == null) {
            dao.upsertQueuedSend(entity.copy(status = QueuedSendStatus.Failed.name, lastError = "Account no longer exists."))
            return@withContext
        }
        try {
            val outgoingAtts = item.attachments.mapNotNull { att ->
                val bytes = readUriBytes(att.localUri) ?: return@mapNotNull null
                OutgoingAttachment(att.name, att.contentType, bytes)
            }
            val encoded = MimeCodec.encodeMessage(
                fromAddress = account.email,
                fromName = account.displayName,
                to = item.to,
                cc = item.cc,
                bcc = item.bcc,
                subject = item.subject,
                body = item.body,
                inReplyTo = item.inReplyTo,
                references = item.references,
                attachments = outgoingAtts,
            )
            if (account.provider == ProviderId.Demo) {
                val now = System.currentTimeMillis()
                val sentMsg = MessageSummary(
                    id = "demo-sent-$now",
                    accountId = account.id,
                    folderPath = "Sent",
                    uid = now / 1000L,
                    messageId = encoded.messageId,
                    inReplyTo = item.inReplyTo,
                    references = item.references,
                    fromName = "You",
                    fromAddress = account.email,
                    to = item.to,
                    cc = item.cc,
                    subject = item.subject.ifBlank { "(No subject)" },
                    snippet = MailFormat.snippetFrom(item.body),
                    timestampMs = now,
                    unread = false,
                )
                dao.upsertMessage(MessageEntity.from(sentMsg))
                dao.upsertBody(MessageBodyEntity.from(MessageDetail(sentMsg, item.body), now))
                dao.deleteQueuedSend(sendId)
                sendTimers.remove(sendId)
                return@withContext
            }

            val server = account.resolvedServer()
                ?: throw IllegalStateException("No SMTP server configured for ${account.email}")
            val smtpCred = requireSmtpCredential(account)
            val smtpUser = account.smtpUser.ifBlank { account.imapUser.ifBlank { account.email } }
            SmtpClient(server).send(smtpUser, smtpCred, account.email, encoded)

            if (!server.savesSent) {
                runCatching {
                    val sentFolder = dao.getFolders(account.id).firstOrNull { it.role == FolderRole.Sent.name }?.path ?: "Sent"
                    sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Background) { imap ->
                        imap.appendMessage(sentFolder, "\\Seen", encoded.rawBytes)
                    }
                }
            }
            dao.deleteQueuedSend(sendId)
            sendTimers.remove(sendId)
        } catch (e: Exception) {
            dao.upsertQueuedSend(
                entity.copy(
                    status = QueuedSendStatus.Failed.name,
                    lastError = e.message ?: "Could not send message. Check your connection.",
                ),
            )
            sendTimers.remove(sendId)
        }
    }

    private fun readUriBytes(uriString: String): ByteArray? = runCatching {
        val uri = Uri.parse(uriString)
        if (uri.scheme == "file" || uri.scheme == null) {
            File(uri.path ?: uriString).takeIf { it.isFile }?.readBytes()
        } else {
            context.contentResolver.openInputStream(uri)?.use { it.readBytes() }
        }
    }.getOrNull()

    suspend fun searchLocal(accountId: String?, rawQuery: String, folderPath: String? = null): List<SearchHit> =
        withContext(Dispatchers.Default) {
            val parsed = SearchEngine.parse(rawQuery)
            val messages = if (accountId == null || accountId == UNIFIED_ACCOUNT_ID) {
                dao.getAllMessages()
            } else {
                dao.getMessagesForAccount(accountId)
            }.map { it.toModel() }
            val bodies = (if (accountId == null || accountId == UNIFIED_ACCOUNT_ID) {
                dao.getAllBodies()
            } else {
                dao.getBodiesForAccount(accountId)
            }).associate { it.messageId to it.plainText }

            val folderRank: (String) -> Int = { path ->
                when {
                    path.equals("INBOX", ignoreCase = true) -> 0
                    path.contains("Sent", ignoreCase = true) -> 1
                    path.contains("Archive", ignoreCase = true) || path.contains("All Mail", ignoreCase = true) -> 2
                    else -> 3
                }
            }
            val seenMessageIds = HashSet<String>()
            messages
                .asSequence()
                .filter { msg ->
                    if (folderPath == null || folderPath == "All") {
                        !msg.folderPath.equals("Trash", ignoreCase = true)
                    } else {
                        msg.folderPath == folderPath
                    }
                }
                .sortedWith(compareBy<MessageSummary> { folderRank(it.folderPath) }.thenByDescending { it.timestampMs })
                .filter { msg ->
                    val key = msg.messageId.trim().lowercase()
                    key.isEmpty() || seenMessageIds.add("${msg.accountId}:$key")
                }
                .sortedByDescending { it.timestampMs }
                .mapNotNull { msg -> SearchEngine.match(msg, bodies[msg.id], parsed) }
                .take(100)
                .toList()
        }

    suspend fun recordSearch(accountId: String, query: String, saved: Boolean = false) = withContext(Dispatchers.IO) {
        val clean = query.trim()
        if (clean.isBlank()) return@withContext
        dao.upsertRecentSearch(RecentSearchEntity(accountId, clean, saved, System.currentTimeMillis()))
    }

    suspend fun removeRecentSearch(accountId: String, query: String) = withContext(Dispatchers.IO) {
        dao.deleteRecentSearch(accountId, query)
    }

    suspend fun trustSender(email: String) = withContext(Dispatchers.IO) {
        dao.trustSender(TrustedSenderEntity(email.lowercase().trim(), System.currentTimeMillis()))
    }

    suspend fun untrustSender(email: String) = withContext(Dispatchers.IO) {
        dao.untrustSender(email.lowercase().trim())
    }

    suspend fun knownContacts(accountId: String?): List<Pair<String, String>> = withContext(Dispatchers.Default) {
        val msgs = if (accountId == null || accountId == UNIFIED_ACCOUNT_ID) dao.getAllMessages() else dao.getMessagesForAccount(accountId)
        val seen = LinkedHashMap<String, String>()
        for (m in msgs) {
            val addr = m.fromAddress.trim().lowercase()
            if (addr.contains('@') && !addr.startsWith("noreply") && addr !in seen) {
                seen[addr] = m.fromName.ifBlank { addr.substringBefore('@') }
            }
        }
        seen.entries.map { (addr, name) -> name to addr }
    }

    suspend fun clearBodyCache() = withContext(Dispatchers.IO) {
        conversationCache.evictAll()
        senderAvatars.clear()
        remoteImages.clear()
        dao.clearAllBodies()
        attachmentDir.listFiles()?.forEach { it.delete() }
        if (dao.getAccount(DemoSeed.ACCOUNT_ID) != null) {
            val bundle = DemoSeed.build()
            val all = (bundle.messages + bundle.threadChildren.values.flatten()).distinctBy { it.summary.id }
            dao.upsertBodies(all.map { MessageBodyEntity.from(it) })
            bundle.attachmentBytes.forEach { (id, bytes) -> File(attachmentDir, id).writeBytes(bytes) }
        }
    }

    private suspend fun syncFlagRemote(msg: MessageSummary, flag: String, enabled: Boolean) {
        runCatching {
            val account = dao.getAccount(msg.accountId)?.toModel() ?: return
            if (account.provider == ProviderId.Demo) return
            if (!hasCredentials(account.id)) return
            // Use the Sync lane (already connected & selected on current folder) so marking read on open
            // NEVER contends with the Interactive lane dedicated to downloading the message body!
            sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Sync) { imap ->
                imap.setFlag(msg.folderPath, msg.uid, flag, enabled)
            }
        }
    }

    private suspend fun syncMoveRemote(msg: MessageSummary, destFolder: String) {
        runCatching {
            val account = dao.getAccount(msg.accountId)?.toModel() ?: return
            if (account.provider == ProviderId.Demo) return
            if (!hasCredentials(account.id)) return
            sessionPool.withClient(account, { requireImapCredential(account) }, ImapLane.Sync) { imap ->
                imap.moveMessage(msg.folderPath, msg.uid, destFolder)
            }
        }
    }

    private fun cursorKey(accountId: String, folderPath: String) = "$accountId:$folderPath"

    companion object {
        const val UNIFIED_ACCOUNT_ID = "__all__"
        private const val PAGE_SIZE = 25
        private const val PREFETCH_BODY_LIMIT = 70
        private const val FIRST_BATCH_SIZE = 8
        private const val NEXT_BATCH_SIZE = 10
        private const val FAST_PREFETCH_BYTES = 384L * 1024L
        private const val LARGE_INTERACTIVE_BYTES = 128L * 1024L
        private const val MAX_LARGE_PREFETCH = 12
        private val MSG_ID_TOKEN_REGEX = Regex("""<[^<>\s]+@[^<>\s]+>""")
    }
}
