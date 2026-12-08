package dev.rc.poste.app

import android.content.Context
import androidx.compose.runtime.Immutable
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dev.rc.poste.core.demo.DemoSeed
import dev.rc.poste.core.format.DateBucket
import dev.rc.poste.core.format.MailFormat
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
import dev.rc.poste.core.search.SearchHit
import dev.rc.poste.data.MailRepository
import dev.rc.poste.data.SyncState
import dev.rc.poste.data.UndoReceipt
import dev.rc.poste.data.db.RecentSearchEntity
import dev.rc.poste.data.sync.MailSyncWorker
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.flatMapLatest
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import java.io.File
import java.util.UUID

enum class InboxFilter(val label: String) {
    All("All"),
    Unread("Unread"),
    Starred("Starred"),
    Attachments("Attachments"),
}

@Immutable
data class MessageDateGroup(
    val bucket: DateBucket,
    val messages: List<MessageSummary>,
)

@Immutable
data class InboxUiState(
    val accounts: List<AccountIdentity> = emptyList(),
    val activeAccountId: String = DemoSeed.ACCOUNT_ID,
    val activeAccount: AccountIdentity? = null,
    val isUnified: Boolean = false,
    val folders: List<MailFolder> = emptyList(),
    val activeFolder: MailFolder = MailFolder(DemoSeed.ACCOUNT_ID, "INBOX", "Inbox", FolderRole.Inbox),
    val filter: InboxFilter = InboxFilter.All,
    val dateGroups: List<MessageDateGroup> = emptyList(),
    val visibleMessages: List<MessageSummary> = emptyList(),
    val drafts: List<DraftRecord> = emptyList(),
    val queuedSends: List<QueuedSend> = emptyList(),
    val preferences: AppPreferences = AppPreferences(),
    val syncState: SyncState = SyncState(),
    val undoReceipt: UndoReceipt? = null,
    val demoBannerDismissed: Boolean = false,
    val inboxUnreadByAccount: Map<String, Int> = emptyMap(),
)

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class PosteViewModel(
    private val repository: MailRepository,
    private val appContext: Context,
) : ViewModel() {

    val syncState: StateFlow<SyncState> = repository.syncState

    private val selectedFolderRole = MutableStateFlow(FolderRole.Inbox)
    private val selectedFolderPath = MutableStateFlow<String?>(null)
    private val selectedFilter = MutableStateFlow(InboxFilter.All)
    private val undoReceipt = MutableStateFlow<UndoReceipt?>(null)
    private val demoBannerDismissed = MutableStateFlow(false)

    val trustedSenders: StateFlow<Set<String>> = repository.trustedSenders
        .stateIn(viewModelScope, SharingStarted.WhileSubscribed(5_000), emptySet())

    val recentSearches: StateFlow<List<RecentSearchEntity>> = repository.preferences
        .flatMapLatest { prefs -> repository.observeRecentSearches(prefs.activeAccountId) }
        .stateIn(viewModelScope, SharingStarted.WhileSubscribed(5_000), emptyList())

    private val activeFolders = repository.preferences
        .flatMapLatest { prefs ->
            val target = if (prefs.activeAccountId == MailRepository.UNIFIED_ACCOUNT_ID) DemoSeed.ACCOUNT_ID else prefs.activeAccountId
            repository.observeFolders(target)
        }

    private data class CoreInputs(
        val accounts: List<AccountIdentity>,
        val messages: List<MessageSummary>,
        val drafts: List<DraftRecord>,
        val queuedSends: List<QueuedSend>,
        val prefs: AppPreferences,
    )

    private data class UiInputs(
        val folders: List<MailFolder>,
        val folderRole: FolderRole,
        val folderPath: String?,
        val filter: InboxFilter,
        val sync: SyncState,
    )

    private val coreInputs = combine(
        repository.accounts,
        repository.allMessages,
        repository.allDrafts,
        repository.queuedSends,
        repository.preferences,
        ::CoreInputs,
    )

    private val uiInputs = combine(
        activeFolders,
        selectedFolderRole,
        selectedFolderPath,
        selectedFilter,
        repository.syncState,
        ::UiInputs,
    )

    val uiState: StateFlow<InboxUiState> = combine(
        coreInputs,
        uiInputs,
        undoReceipt,
        demoBannerDismissed,
    ) { core, ui, undo, dismissedBanner ->
        val now = System.currentTimeMillis()
        val isUnified = core.prefs.activeAccountId == MailRepository.UNIFIED_ACCOUNT_ID && core.accounts.size > 1
        val activeAcc = if (isUnified) null else core.accounts.firstOrNull { it.id == core.prefs.activeAccountId } ?: core.accounts.firstOrNull()
        val effectiveAccountId = if (isUnified) MailRepository.UNIFIED_ACCOUNT_ID else activeAcc?.id ?: DemoSeed.ACCOUNT_ID

        val accountMessages = if (isUnified) core.messages else core.messages.filter { it.accountId == effectiveAccountId }
        val accountDrafts = if (isUnified) core.drafts else core.drafts.filter { it.accountId == effectiveAccountId }

        val unreadByAccount = core.accounts.associate { acc ->
            acc.id to core.messages.count { m ->
                val until = m.snoozedUntilMs
                m.accountId == acc.id &&
                    m.folderPath.equals("INBOX", ignoreCase = true) &&
                    m.unread &&
                    (until == null || until <= now)
            }
        }

        val computedFolders = buildDisplayFolders(
            effectiveAccountId = effectiveAccountId,
            rawFolders = if (isUnified) emptyList() else ui.folders,
            messages = accountMessages,
            drafts = accountDrafts,
            queuedSends = core.queuedSends.filter { isUnified || it.accountId == effectiveAccountId },
            now = now,
        )

        val currentFolder = when {
            ui.folderPath != null -> computedFolders.firstOrNull { it.path == ui.folderPath }
            else -> computedFolders.firstOrNull { it.role == ui.folderRole }
        } ?: computedFolders.firstOrNull() ?: MailFolder(effectiveAccountId, "INBOX", "Inbox", FolderRole.Inbox)

        val folderMessages = filterMessagesForFolder(accountMessages, currentFolder, now)
        val filtered = when (ui.filter) {
            InboxFilter.All -> folderMessages
            InboxFilter.Unread -> folderMessages.filter { it.unread }
            InboxFilter.Starred -> folderMessages.filter { it.starred }
            InboxFilter.Attachments -> folderMessages.filter { it.hasAttachments }
        }

        val groups = DateBucket.entries.mapNotNull { bucket ->
            val items = filtered.filter { MailFormat.dateBucket(it.timestampMs, now) == bucket }
            if (items.isEmpty()) null else MessageDateGroup(bucket, items)
        }

        InboxUiState(
            accounts = core.accounts,
            activeAccountId = effectiveAccountId,
            activeAccount = activeAcc,
            isUnified = isUnified,
            folders = computedFolders,
            activeFolder = currentFolder,
            filter = ui.filter,
            dateGroups = groups,
            visibleMessages = filtered,
            drafts = accountDrafts,
            queuedSends = core.queuedSends,
            preferences = core.prefs,
            syncState = ui.sync,
            undoReceipt = undo,
            demoBannerDismissed = dismissedBanner,
            inboxUnreadByAccount = unreadByAccount,
        )
    }.stateIn(viewModelScope, SharingStarted.WhileSubscribed(5_000), InboxUiState())

    init {
        viewModelScope.launch {
            repository.ensureInitialized()
        }
        viewModelScope.launch {
            repository.accounts.collect { list ->
                repository.senderAvatars.setOwnAccountEmails(
                    list.filter { it.provider != ProviderId.Demo }.map { it.email },
                )
            }
        }
    }

    fun selectFolder(folder: MailFolder) {
        selectedFolderRole.value = folder.role
        selectedFolderPath.value = folder.path
        selectedFilter.value = InboxFilter.All
        if (folder.role != FolderRole.Drafts && folder.role != FolderRole.Outbox && folder.role != FolderRole.Snoozed) {
            viewModelScope.launch {
                val state = uiState.value
                if (!state.isUnified) {
                    repository.syncAccount(state.activeAccountId, folder.path, forceFolders = false, minIntervalMs = 20_000L)
                }
            }
        }
    }

    fun selectFilter(filter: InboxFilter) {
        selectedFilter.value = filter
    }

    fun switchAccount(accountId: String) {
        viewModelScope.launch {
            repository.preferencesStore.update { it.copy(activeAccountId = accountId) }
            selectedFolderRole.value = FolderRole.Inbox
            selectedFolderPath.value = null
            selectedFilter.value = InboxFilter.All
            if (accountId != MailRepository.UNIFIED_ACCOUNT_ID) {
                repository.syncAccount(accountId, "INBOX", forceFolders = false, minIntervalMs = 15_000L)
            }
        }
    }

    fun dismissDemoBanner() {
        demoBannerDismissed.value = true
    }

    fun syncForeground() {
        viewModelScope.launch {
            val state = uiState.value
            if (state.isUnified) {
                state.accounts.filter { it.provider != ProviderId.Demo }.forEach {
                    repository.syncAccount(it.id, "INBOX", forceFolders = false, minIntervalMs = 15_000L)
                }
            } else {
                repository.syncAccount(state.activeAccountId, state.activeFolder.path, forceFolders = false, minIntervalMs = 15_000L)
            }
        }
    }

    fun refresh() {
        viewModelScope.launch {
            val state = uiState.value
            if (state.isUnified) {
                state.accounts.forEach { repository.syncAccount(it.id, "INBOX", forceFolders = true) }
            } else {
                repository.syncAccount(state.activeAccountId, state.activeFolder.path, forceFolders = true)
            }
        }
    }

    fun loadMore() {
        viewModelScope.launch {
            val state = uiState.value
            if (!state.isUnified && state.activeFolder.role != FolderRole.Drafts && state.activeFolder.role != FolderRole.Outbox) {
                repository.loadMoreMessages(state.activeAccountId, state.activeFolder.path)
            }
        }
    }

    fun peekCachedConversation(messageId: String): List<MessageDetail>? =
        repository.peekCachedConversation(messageId)

    fun peekSummary(messageId: String): MessageSummary? =
        repository.peekSummary(messageId)

    fun preloadConversation(messageId: String) =
        repository.preloadConversation(messageId)

    suspend fun downloadAttachments(messageId: String): Boolean =
        repository.downloadAttachments(messageId)

    suspend fun loadRemoteImage(url: String): ByteArray? = repository.remoteImages.load(url)

    fun peekRemoteImage(url: String): ByteArray? = repository.remoteImages.getCachedSync(url)

    suspend fun loadConversation(messageId: String): Result<List<MessageDetail>> =
        repository.loadConversation(messageId)

    suspend fun loadConversationProgressive(
        messageId: String,
        onPartial: (List<MessageDetail>) -> Unit,
    ): Result<List<MessageDetail>> = repository.loadConversationProgressive(messageId, onPartial)

    val avatarRevision: StateFlow<Int> = repository.senderAvatars.revision

    val avatarResolvedEvents = repository.senderAvatars.resolvedEvents

    fun peekSenderAvatar(email: String) = repository.senderAvatars.peek(email)

    suspend fun loadSenderAvatar(email: String) = repository.senderAvatars.load(email)

    fun hasContactsPermission(): Boolean = repository.senderAvatars.hasContactsPermission()

    fun refreshAvatarsAfterPermissionChange() = repository.senderAvatars.refreshAfterPermissionChange()

    fun hasCustomAvatar(email: String): Boolean = repository.senderAvatars.hasCustomAvatar(email)

    fun setAccountAvatar(email: String, bytes: ByteArray) {
        viewModelScope.launch { repository.senderAvatars.setCustomAvatar(email, bytes) }
    }

    fun clearAccountAvatar(email: String) {
        repository.senderAvatars.clearCustomAvatar(email)
    }

    fun hasGoogleClientConfigured(): Boolean = repository.hasGoogleClientConfigured()

    fun googleClientIdPreview(): String? = repository.googleClientIdPreview()

    fun isGoogleOAuthAccount(accountId: String): Boolean = repository.isGoogleOAuthAccount(accountId)

    fun configureGoogleClientJson(rawJson: String): Result<Unit> =
        repository.configureGoogleClientJson(rawJson).map { }

    fun configureGoogleClientManual(clientId: String, clientSecret: String): Result<Unit> =
        repository.configureGoogleClientManual(clientId, clientSecret).map { }

    fun beginGoogleOAuth(loginHint: String? = null) =
        repository.beginGoogleOAuth(loginHint)

    suspend fun completeGoogleOAuth(session: dev.rc.poste.data.auth.GoogleOAuthSession): Result<Unit> {
        val res = repository.completeGoogleOAuth(session)
        if (res.isSuccess) {
            selectedFolderPath.value = null
            selectedFolderRole.value = FolderRole.Inbox
        }
        return res.map { }
    }

    fun attachmentFile(attachmentId: String): File? = repository.attachmentFile(attachmentId)

    fun setRead(messageIds: List<String>, unread: Boolean, showUndo: Boolean = true) {
        viewModelScope.launch {
            val receipt = repository.setRead(messageIds, unread)
            if (showUndo) undoReceipt.value = receipt
        }
    }

    fun setStarred(messageIds: List<String>, starred: Boolean, showUndo: Boolean = false) {
        viewModelScope.launch {
            val receipt = repository.setStarred(messageIds, starred)
            if (showUndo) undoReceipt.value = receipt
        }
    }

    fun archive(messageIds: List<String>) {
        viewModelScope.launch {
            undoReceipt.value = repository.moveMessages(messageIds, FolderRole.Archive)
        }
    }

    fun trash(messageIds: List<String>) {
        viewModelScope.launch {
            val inTrash = uiState.value.activeFolder.role == FolderRole.Trash
            if (inTrash) {
                repository.deletePermanently(messageIds)
            } else {
                undoReceipt.value = repository.moveMessages(messageIds, FolderRole.Trash)
            }
        }
    }

    fun moveToFolder(
        messageIds: List<String>,
        role: FolderRole,
        explicitPath: String? = null,
        explicitLabel: String? = null,
    ) {
        viewModelScope.launch {
            undoReceipt.value = repository.moveMessages(messageIds, role, explicitPath, explicitLabel)
        }
    }

    fun snooze(messageId: String, untilMs: Long, label: String) {
        snooze(listOf(messageId), untilMs, label)
    }

    fun snooze(messageIds: List<String>, untilMs: Long, label: String) {
        viewModelScope.launch {
            undoReceipt.value = repository.snoozeMessages(messageIds, untilMs, label)
        }
    }

    fun unsnooze(messageId: String) {
        unsnooze(listOf(messageId))
    }

    fun unsnooze(messageIds: List<String>) {
        viewModelScope.launch {
            undoReceipt.value = repository.unsnoozeMessages(messageIds)
        }
    }

    fun undoLast() {
        val current = undoReceipt.value ?: return
        undoReceipt.value = null
        viewModelScope.launch { repository.applyUndo(current) }
    }

    fun clearUndo() {
        undoReceipt.value = null
    }

    suspend fun getDraftExact(draftId: String): DraftRecord? = repository.getDraftExact(draftId)

    suspend fun saveDraft(draft: DraftRecord): DraftRecord = repository.saveDraft(draft)

    fun deleteDraft(draftId: String) {
        viewModelScope.launch { repository.deleteDraft(draftId) }
    }

    fun queueSend(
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
    ) {
        viewModelScope.launch {
            val delaySec = uiState.value.preferences.undoSendSeconds
            repository.queueSend(
                accountId = accountId,
                draftId = draftId,
                to = to,
                cc = cc,
                bcc = bcc,
                subject = subject,
                body = body,
                inReplyTo = inReplyTo,
                references = references,
                attachments = attachments,
                delaySeconds = delaySec,
            )
        }
    }

    fun cancelQueuedSend(sendId: String, onRestored: (DraftRecord) -> Unit = {}) {
        viewModelScope.launch {
            val restored = repository.cancelQueuedSend(sendId)
            if (restored != null) onRestored(restored)
        }
    }

    fun retryQueuedSend(sendId: String) {
        viewModelScope.launch { repository.retryQueuedSend(sendId) }
    }

    suspend fun searchLocal(query: String, allFolders: Boolean): List<SearchHit> {
        val state = uiState.value
        val scopeFolder = if (allFolders) null else state.activeFolder.path
        return repository.searchLocal(state.activeAccountId, query, scopeFolder)
    }

    fun recordSearch(query: String, saved: Boolean = false) {
        viewModelScope.launch { repository.recordSearch(uiState.value.activeAccountId, query, saved) }
    }

    fun removeRecentSearch(query: String) {
        viewModelScope.launch { repository.removeRecentSearch(uiState.value.activeAccountId, query) }
    }

    suspend fun knownContacts(): List<Pair<String, String>> = repository.knownContacts(uiState.value.activeAccountId)

    fun trustSender(email: String) {
        viewModelScope.launch { repository.trustSender(email) }
    }

    suspend fun addImapAccount(
        email: String,
        displayName: String,
        provider: ProviderId,
        password: String,
        imapHost: String = "",
        imapPort: Int = 993,
        smtpHost: String = "",
        smtpPort: Int = 465,
        imapUser: String = "",
        smtpUser: String = "",
        smtpPassword: String? = null,
    ): Result<AccountIdentity> {
        val identity = AccountIdentity(
            id = "${provider.id}:${email.lowercase().trim()}:${UUID.randomUUID().toString().take(6)}",
            email = email.trim(),
            displayName = displayName.trim(),
            provider = provider,
            imapHost = imapHost.trim(),
            imapPort = imapPort,
            smtpHost = smtpHost.trim(),
            smtpPort = smtpPort,
            imapUser = imapUser.trim(),
            smtpUser = smtpUser.trim(),
            isDefault = uiState.value.accounts.none { it.provider != ProviderId.Demo },
        )
        return repository.addImapAccount(identity, password, smtpPassword)
    }

    fun updateAccount(account: AccountIdentity) {
        viewModelScope.launch { repository.updateAccount(account) }
    }

    fun removeAccount(accountId: String) {
        viewModelScope.launch { repository.removeAccount(accountId) }
    }

    fun updatePreferences(transform: (AppPreferences) -> AppPreferences) {
        viewModelScope.launch {
            repository.preferencesStore.update(transform)
            val updated = uiState.value.preferences.let(transform)
            MailSyncWorker.schedule(appContext, updated.backgroundSyncMinutes)
        }
    }

    fun clearCache() {
        viewModelScope.launch { repository.clearBodyCache() }
    }

    private fun buildDisplayFolders(
        effectiveAccountId: String,
        rawFolders: List<MailFolder>,
        messages: List<MessageSummary>,
        drafts: List<DraftRecord>,
        queuedSends: List<QueuedSend>,
        now: Long,
    ): List<MailFolder> {
        val standard = listOf(
            FolderRole.Inbox to "INBOX",
            FolderRole.Starred to "Starred",
            FolderRole.Sent to "Sent",
            FolderRole.Drafts to "Drafts",
            FolderRole.Outbox to "Outbox",
            FolderRole.Snoozed to "Snoozed",
            FolderRole.Archive to "Archive",
            FolderRole.All to "All",
            FolderRole.Spam to "Spam",
            FolderRole.Trash to "Trash",
        )
        val out = mutableListOf<MailFolder>()
        for ((role, defaultPath) in standard) {
            val matched = rawFolders.firstOrNull { it.role == role }
            val path = matched?.path ?: defaultPath
            val folderMsgs = filterMessagesForFolder(messages, MailFolder(effectiveAccountId, path, role.defaultLabel, role), now)
            val unread = when (role) {
                FolderRole.Drafts -> drafts.size
                FolderRole.Outbox -> queuedSends.size
                else -> folderMsgs.count { it.unread }
            }
            val total = when (role) {
                FolderRole.Drafts -> drafts.size
                FolderRole.Outbox -> queuedSends.size
                else -> folderMsgs.size
            }
            out += MailFolder(
                accountId = effectiveAccountId,
                path = path,
                name = matched?.name ?: role.defaultLabel,
                role = role,
                unreadCount = unread,
                totalCount = total,
            )
        }
        // Append custom labels/folders from server.
        val existingPaths = out.mapTo(mutableSetOf()) { it.path }
        rawFolders.filter { it.role == FolderRole.Label || it.role == FolderRole.Regular }.forEach { f ->
            if (f.path !in existingPaths) {
                val count = messages.count { it.folderPath == f.path || f.name in it.labels }
                val unread = messages.count { (it.folderPath == f.path || f.name in it.labels) && it.unread }
                out += f.copy(unreadCount = unread, totalCount = count)
            }
        }
        return out
    }

    private fun filterMessagesForFolder(
        messages: List<MessageSummary>,
        folder: MailFolder,
        now: Long,
    ): List<MessageSummary> {
        val raw = when (folder.role) {
            FolderRole.Inbox -> messages.filter {
                val until = it.snoozedUntilMs
                it.folderPath.equals(folder.path, ignoreCase = true) &&
                    (until == null || until <= now)
            }
            FolderRole.Starred -> messages.filter { it.starred && !isTrashOrSpamPath(it.folderPath) }
            FolderRole.Snoozed -> messages.filter {
                val until = it.snoozedUntilMs
                until != null && until > now
            }
            FolderRole.All -> messages.filter { !isTrashOrSpamPath(it.folderPath) }
            FolderRole.Drafts, FolderRole.Outbox -> emptyList()
            else -> messages.filter { it.folderPath.equals(folder.path, ignoreCase = true) || folder.name in it.labels }
        }
        val sorted = raw.sortedByDescending { it.timestampMs }
        val byThread = LinkedHashMap<String, MutableList<MessageSummary>>()
        val result = ArrayList<MessageSummary>(sorted.size)
        for (msg in sorted) {
            if (msg.threadId.isBlank()) {
                result += msg
            } else {
                val key = "${msg.accountId}:${msg.threadId}"
                val bucket = byThread.getOrPut(key) { mutableListOf() }
                bucket += msg
            }
        }
        // Reassemble in exact descending-timestamp order, merging thread count / unread / star / attachment flags cleanly.
        val emittedThreads = mutableSetOf<String>()
        val final = ArrayList<MessageSummary>(sorted.size)
        for (msg in sorted) {
            if (msg.threadId.isBlank()) {
                final += msg
            } else {
                val key = "${msg.accountId}:${msg.threadId}"
                if (emittedThreads.add(key)) {
                    val group = byThread[key].orEmpty()
                    if (group.size <= 1) {
                        final += msg
                    } else {
                        final += msg.copy(
                            threadCount = maxOf(msg.threadCount, group.size),
                            unread = group.any { it.unread },
                            starred = group.any { it.starred },
                            hasAttachments = group.any { it.hasAttachments },
                            attachmentCount = group.sumOf { it.attachmentCount }.coerceAtLeast(msg.attachmentCount),
                            attachmentPreviewName = msg.attachmentPreviewName ?: group.firstNotNullOfOrNull { it.attachmentPreviewName },
                        )
                    }
                }
            }
        }
        return final
    }

    private fun isTrashOrSpamPath(path: String): Boolean {
        val lower = path.lowercase()
        return lower == "trash" || lower.endsWith("/trash") || lower.endsWith("/bin") ||
            lower.endsWith("/deleted") || lower == "spam" || lower.endsWith("/spam") || lower == "junk"
    }
}
