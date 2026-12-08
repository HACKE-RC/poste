package dev.rc.poste.data.db

import android.content.Context
import androidx.room.Dao
import androidx.room.Database
import androidx.room.Entity
import androidx.room.Index
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.PrimaryKey
import androidx.room.Query
import androidx.room.Room
import androidx.room.RoomDatabase
import dev.rc.poste.core.model.AccountIdentity
import dev.rc.poste.core.model.AttachmentMeta
import dev.rc.poste.core.model.DraftAttachment
import dev.rc.poste.core.model.DraftRecord
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.ProviderId
import dev.rc.poste.core.model.QueuedSend
import dev.rc.poste.core.model.QueuedSendStatus
import dev.rc.poste.core.model.TransportSecurity
import kotlinx.coroutines.flow.Flow
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json

private val dbJson = Json { ignoreUnknownKeys = true }

@Entity(tableName = "accounts")
data class AccountEntity(
    @PrimaryKey val id: String,
    val email: String,
    val displayName: String,
    val providerId: String,
    val signature: String,
    val isDefault: Boolean,
    val imapHost: String,
    val imapPort: Int,
    val imapSecurity: String,
    val imapUser: String,
    val smtpHost: String,
    val smtpPort: Int,
    val smtpSecurity: String,
    val smtpUser: String,
    val muted: Boolean,
) {
    fun toModel() = AccountIdentity(
        id = id,
        email = email,
        displayName = displayName,
        provider = ProviderId.of(providerId),
        signature = signature,
        isDefault = isDefault,
        imapHost = imapHost,
        imapPort = imapPort,
        imapSecurity = runCatching { TransportSecurity.valueOf(imapSecurity) }.getOrDefault(TransportSecurity.Auto),
        imapUser = imapUser,
        smtpHost = smtpHost,
        smtpPort = smtpPort,
        smtpSecurity = runCatching { TransportSecurity.valueOf(smtpSecurity) }.getOrDefault(TransportSecurity.Auto),
        smtpUser = smtpUser,
        muted = muted,
    )

    companion object {
        fun from(m: AccountIdentity) = AccountEntity(
            id = m.id,
            email = m.email,
            displayName = m.displayName,
            providerId = m.provider.id,
            signature = m.signature,
            isDefault = m.isDefault,
            imapHost = m.imapHost,
            imapPort = m.imapPort,
            imapSecurity = m.imapSecurity.name,
            imapUser = m.imapUser,
            smtpHost = m.smtpHost,
            smtpPort = m.smtpPort,
            smtpSecurity = m.smtpSecurity.name,
            smtpUser = m.smtpUser,
            muted = m.muted,
        )
    }
}

@Entity(
    tableName = "folders",
    primaryKeys = ["accountId", "path"],
)
data class FolderEntity(
    val accountId: String,
    val path: String,
    val name: String,
    val role: String,
    val unreadCount: Int,
    val totalCount: Int,
    val uidValidity: Long,
) {
    fun toModel() = MailFolder(
        accountId = accountId,
        path = path,
        name = name,
        role = runCatching { FolderRole.valueOf(role) }.getOrDefault(FolderRole.Regular),
        unreadCount = unreadCount,
        totalCount = totalCount,
        uidValidity = uidValidity,
    )

    companion object {
        fun from(m: MailFolder) = FolderEntity(
            accountId = m.accountId,
            path = m.path,
            name = m.name,
            role = m.role.name,
            unreadCount = m.unreadCount,
            totalCount = m.totalCount,
            uidValidity = m.uidValidity,
        )
    }
}

@Entity(
    tableName = "messages",
    indices = [
        Index(value = ["accountId", "folderPath", "timestampMs"]),
        Index(value = ["accountId", "threadId"]),
    ],
)
data class MessageEntity(
    @PrimaryKey val id: String,
    val accountId: String,
    val folderPath: String,
    val uid: Long,
    val uidValidity: Long,
    val messageId: String,
    val threadId: String,
    val inReplyTo: String,
    val references: String,
    val fromName: String,
    val fromAddress: String,
    val replyTo: String,
    val to: String,
    val cc: String,
    val subject: String,
    val snippet: String,
    val timestampMs: Long,
    val unread: Boolean,
    val starred: Boolean,
    val isDraft: Boolean,
    val hasAttachments: Boolean,
    val attachmentCount: Int,
    val attachmentPreviewName: String?,
    val labelsJson: String,
    val threadCount: Int,
    val sizeBytes: Long,
    val snoozedUntilMs: Long?,
) {
    fun toModel() = MessageSummary(
        id = id,
        accountId = accountId,
        folderPath = folderPath,
        uid = uid,
        uidValidity = uidValidity,
        messageId = messageId,
        threadId = threadId,
        inReplyTo = inReplyTo,
        references = references,
        fromName = fromName,
        fromAddress = fromAddress,
        replyTo = replyTo,
        to = to,
        cc = cc,
        subject = subject,
        snippet = snippet,
        timestampMs = timestampMs,
        unread = unread,
        starred = starred,
        isDraft = isDraft,
        hasAttachments = hasAttachments,
        attachmentCount = attachmentCount,
        attachmentPreviewName = attachmentPreviewName,
        labels = runCatching { dbJson.decodeFromString<List<String>>(labelsJson) }.getOrDefault(emptyList()),
        threadCount = threadCount,
        sizeBytes = sizeBytes,
        snoozedUntilMs = snoozedUntilMs,
    )

    companion object {
        fun from(m: MessageSummary) = MessageEntity(
            id = m.id,
            accountId = m.accountId,
            folderPath = m.folderPath,
            uid = m.uid,
            uidValidity = m.uidValidity,
            messageId = m.messageId,
            threadId = m.threadId,
            inReplyTo = m.inReplyTo,
            references = m.references,
            fromName = m.fromName,
            fromAddress = m.fromAddress,
            replyTo = m.replyTo,
            to = m.to,
            cc = m.cc,
            subject = m.subject,
            snippet = m.snippet,
            timestampMs = m.timestampMs,
            unread = m.unread,
            starred = m.starred,
            isDraft = m.isDraft,
            hasAttachments = m.hasAttachments,
            attachmentCount = m.attachmentCount,
            attachmentPreviewName = m.attachmentPreviewName,
            labelsJson = dbJson.encodeToString(m.labels),
            threadCount = m.threadCount,
            sizeBytes = m.sizeBytes,
            snoozedUntilMs = m.snoozedUntilMs,
        )
    }
}

@Entity(tableName = "message_bodies")
data class MessageBodyEntity(
    @PrimaryKey val messageId: String,
    val accountId: String,
    val plainText: String,
    val html: String,
    val attachmentsJson: String,
    val savedAtMs: Long,
) {
    fun attachments(): List<AttachmentMeta> =
        runCatching { dbJson.decodeFromString<List<AttachmentMeta>>(attachmentsJson) }.getOrDefault(emptyList())

    companion object {
        fun from(detail: MessageDetail, nowMs: Long = System.currentTimeMillis()) = MessageBodyEntity(
            messageId = detail.summary.id,
            accountId = detail.summary.accountId,
            plainText = detail.plainText,
            html = detail.html,
            attachmentsJson = dbJson.encodeToString(detail.attachments),
            savedAtMs = nowMs,
        )
    }
}

@Entity(tableName = "drafts", indices = [Index(value = ["accountId", "updatedAtMs"])])
data class DraftEntity(
    @PrimaryKey val id: String,
    val accountId: String,
    val remoteId: String?,
    val to: String,
    val cc: String,
    val bcc: String,
    val subject: String,
    val body: String,
    val inReplyTo: String,
    val references: String,
    val quotedText: String,
    val includeQuote: Boolean,
    val attachmentsJson: String,
    val updatedAtMs: Long,
    val synced: Boolean,
) {
    fun toModel() = DraftRecord(
        id = id,
        accountId = accountId,
        remoteId = remoteId,
        to = to,
        cc = cc,
        bcc = bcc,
        subject = subject,
        body = body,
        inReplyTo = inReplyTo,
        references = references,
        quotedText = quotedText,
        includeQuote = includeQuote,
        attachments = runCatching { dbJson.decodeFromString<List<DraftAttachment>>(attachmentsJson) }.getOrDefault(emptyList()),
        updatedAtMs = updatedAtMs,
        synced = synced,
    )

    companion object {
        fun from(d: DraftRecord) = DraftEntity(
            id = d.id,
            accountId = d.accountId,
            remoteId = d.remoteId,
            to = d.to,
            cc = d.cc,
            bcc = d.bcc,
            subject = d.subject,
            body = d.body,
            inReplyTo = d.inReplyTo,
            references = d.references,
            quotedText = d.quotedText,
            includeQuote = d.includeQuote,
            attachmentsJson = dbJson.encodeToString(d.attachments),
            updatedAtMs = d.updatedAtMs,
            synced = d.synced,
        )
    }
}

@Entity(tableName = "queued_sends")
data class QueuedSendEntity(
    @PrimaryKey val id: String,
    val accountId: String,
    val draftId: String?,
    val to: String,
    val cc: String,
    val bcc: String,
    val subject: String,
    val body: String,
    val inReplyTo: String,
    val references: String,
    val attachmentsJson: String,
    val sendAfterMs: Long,
    val createdAtMs: Long,
    val status: String,
    val lastError: String?,
) {
    fun toModel() = QueuedSend(
        id = id,
        accountId = accountId,
        draftId = draftId,
        to = to,
        cc = cc,
        bcc = bcc,
        subject = subject,
        body = body,
        inReplyTo = inReplyTo,
        references = references,
        attachments = runCatching { dbJson.decodeFromString<List<DraftAttachment>>(attachmentsJson) }.getOrDefault(emptyList()),
        sendAfterMs = sendAfterMs,
        createdAtMs = createdAtMs,
        status = runCatching { QueuedSendStatus.valueOf(status) }.getOrDefault(QueuedSendStatus.WaitingOnline),
        lastError = lastError,
    )

    companion object {
        fun from(q: QueuedSend) = QueuedSendEntity(
            id = q.id,
            accountId = q.accountId,
            draftId = q.draftId,
            to = q.to,
            cc = q.cc,
            bcc = q.bcc,
            subject = q.subject,
            body = q.body,
            inReplyTo = q.inReplyTo,
            references = q.references,
            attachmentsJson = dbJson.encodeToString(q.attachments),
            sendAfterMs = q.sendAfterMs,
            createdAtMs = q.createdAtMs,
            status = q.status.name,
            lastError = q.lastError,
        )
    }
}

@Entity(tableName = "recent_searches", primaryKeys = ["accountId", "query"])
data class RecentSearchEntity(
    val accountId: String,
    val query: String,
    val saved: Boolean,
    val usedAtMs: Long,
)

@Entity(tableName = "trusted_senders")
data class TrustedSenderEntity(
    @PrimaryKey val email: String,
    val trustedAtMs: Long,
)

@Dao
interface MailDao {
    @Query("SELECT * FROM accounts ORDER BY isDefault DESC, email ASC")
    fun observeAccounts(): Flow<List<AccountEntity>>

    @Query("SELECT * FROM accounts")
    suspend fun getAccounts(): List<AccountEntity>

    @Query("SELECT * FROM accounts WHERE id = :id")
    suspend fun getAccount(id: String): AccountEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertAccount(account: AccountEntity)

    @Query("DELETE FROM accounts WHERE id = :id")
    suspend fun deleteAccount(id: String)

    @Query("SELECT * FROM folders WHERE accountId = :accountId")
    fun observeFolders(accountId: String): Flow<List<FolderEntity>>

    @Query("SELECT * FROM folders WHERE accountId = :accountId")
    suspend fun getFolders(accountId: String): List<FolderEntity>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertFolders(folders: List<FolderEntity>)

    @Query("DELETE FROM folders WHERE accountId = :accountId")
    suspend fun deleteFoldersForAccount(accountId: String)

    @Query("SELECT * FROM messages WHERE accountId = :accountId ORDER BY timestampMs DESC")
    fun observeMessagesForAccount(accountId: String): Flow<List<MessageEntity>>

    @Query("SELECT * FROM messages ORDER BY timestampMs DESC")
    fun observeAllMessages(): Flow<List<MessageEntity>>

    @Query("SELECT * FROM messages WHERE id = :id")
    suspend fun getMessage(id: String): MessageEntity?

    @Query("SELECT * FROM messages WHERE accountId = :accountId AND threadId = :threadId AND threadId != '' ORDER BY timestampMs ASC")
    suspend fun getThreadMessages(accountId: String, threadId: String): List<MessageEntity>

    @Query("SELECT * FROM messages WHERE accountId = :accountId ORDER BY timestampMs DESC")
    suspend fun getMessagesForAccount(accountId: String): List<MessageEntity>

    @Query("SELECT * FROM messages ORDER BY timestampMs DESC")
    suspend fun getAllMessages(): List<MessageEntity>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertMessages(messages: List<MessageEntity>)

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertMessage(message: MessageEntity)

    @Query("UPDATE messages SET unread = :unread WHERE id = :id")
    suspend fun updateUnread(id: String, unread: Boolean)

    @Query("UPDATE messages SET starred = :starred WHERE id = :id")
    suspend fun updateStarred(id: String, starred: Boolean)

    @Query("UPDATE messages SET folderPath = :folderPath, snoozedUntilMs = NULL WHERE id = :id")
    suspend fun updateFolder(id: String, folderPath: String)

    @Query("UPDATE messages SET snoozedUntilMs = :untilMs WHERE id = :id")
    suspend fun updateSnooze(id: String, untilMs: Long?)

    @Query("DELETE FROM messages WHERE id = :id")
    suspend fun deleteMessage(id: String)

    @Query("DELETE FROM messages WHERE accountId = :accountId")
    suspend fun deleteMessagesForAccount(accountId: String)

    @Query("SELECT * FROM message_bodies WHERE messageId = :messageId")
    suspend fun getBody(messageId: String): MessageBodyEntity?

    @Query("SELECT * FROM message_bodies WHERE accountId = :accountId")
    suspend fun getBodiesForAccount(accountId: String): List<MessageBodyEntity>

    @Query("SELECT * FROM message_bodies")
    suspend fun getAllBodies(): List<MessageBodyEntity>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertBody(body: MessageBodyEntity)

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertBodies(bodies: List<MessageBodyEntity>)

    @Query("DELETE FROM message_bodies WHERE accountId = :accountId")
    suspend fun deleteBodiesForAccount(accountId: String)

    @Query("DELETE FROM message_bodies")
    suspend fun clearAllBodies()

    @Query("SELECT * FROM drafts WHERE accountId = :accountId ORDER BY updatedAtMs DESC")
    fun observeDrafts(accountId: String): Flow<List<DraftEntity>>

    @Query("SELECT * FROM drafts ORDER BY updatedAtMs DESC")
    fun observeAllDrafts(): Flow<List<DraftEntity>>

    @Query("SELECT * FROM drafts WHERE id = :id")
    suspend fun getDraft(id: String): DraftEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertDraft(draft: DraftEntity)

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertDrafts(drafts: List<DraftEntity>)

    @Query("DELETE FROM drafts WHERE id = :id")
    suspend fun deleteDraft(id: String)

    @Query("DELETE FROM drafts WHERE accountId = :accountId")
    suspend fun deleteDraftsForAccount(accountId: String)

    @Query("SELECT * FROM queued_sends ORDER BY createdAtMs DESC")
    fun observeQueuedSends(): Flow<List<QueuedSendEntity>>

    @Query("SELECT * FROM queued_sends WHERE id = :id")
    suspend fun getQueuedSend(id: String): QueuedSendEntity?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertQueuedSend(item: QueuedSendEntity)

    @Query("DELETE FROM queued_sends WHERE id = :id")
    suspend fun deleteQueuedSend(id: String)

    @Query("SELECT * FROM recent_searches WHERE accountId = :accountId ORDER BY saved DESC, usedAtMs DESC LIMIT 12")
    fun observeRecentSearches(accountId: String): Flow<List<RecentSearchEntity>>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsertRecentSearch(entry: RecentSearchEntity)

    @Query("DELETE FROM recent_searches WHERE accountId = :accountId AND query = :query")
    suspend fun deleteRecentSearch(accountId: String, query: String)

    @Query("SELECT email FROM trusted_senders")
    fun observeTrustedSenders(): Flow<List<String>>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun trustSender(entry: TrustedSenderEntity)

    @Query("DELETE FROM trusted_senders WHERE email = :email")
    suspend fun untrustSender(email: String)
}

@Database(
    entities = [
        AccountEntity::class,
        FolderEntity::class,
        MessageEntity::class,
        MessageBodyEntity::class,
        DraftEntity::class,
        QueuedSendEntity::class,
        RecentSearchEntity::class,
        TrustedSenderEntity::class,
    ],
    version = 1,
    exportSchema = true,
)
abstract class PosteDatabase : RoomDatabase() {
    abstract fun mailDao(): MailDao

    companion object {
        fun build(context: Context): PosteDatabase =
            Room.databaseBuilder(context.applicationContext, PosteDatabase::class.java, "poste.db")
                .fallbackToDestructiveMigration(dropAllTables = true)
                .build()
    }
}
