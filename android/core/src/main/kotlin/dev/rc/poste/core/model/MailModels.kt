package dev.rc.poste.core.model

import kotlinx.serialization.Serializable

/** Standard mailbox roles matching Poste's Go model. */
@Serializable
enum class FolderRole(val defaultLabel: String) {
    Inbox("Inbox"),
    Starred("Starred"),
    Sent("Sent"),
    Drafts("Drafts"),
    Outbox("Outbox"),
    All("All mail"),
    Archive("Archive"),
    Snoozed("Snoozed"),
    Spam("Spam"),
    Trash("Trash"),
    Label("Label"),
    Regular("Folder"),
}

@Serializable
enum class TransportSecurity {
    Auto,
    Tls,
    StartTls,
}

@Serializable
enum class ProviderId(val id: String, val displayName: String) {
    Demo("demo", "Demo"),
    Gmail("gmail", "Gmail"),
    Outlook("microsoft", "Outlook"),
    ICloud("icloud", "iCloud Mail"),
    Fastmail("fastmail", "Fastmail"),
    Yahoo("yahoo", "Yahoo Mail"),
    CustomImap("imap", "IMAP");

    companion object {
        fun of(id: String?): ProviderId = entries.firstOrNull { it.id.equals(id, ignoreCase = true) } ?: Gmail
    }
}

@Serializable
data class ServerConfig(
    val name: String,
    val imapHost: String,
    val imapPort: Int = 993,
    val imapSecurity: TransportSecurity = TransportSecurity.Auto,
    val smtpHost: String,
    val smtpPort: Int = 465,
    val smtpSecurity: TransportSecurity = TransportSecurity.Auto,
    val savesSent: Boolean = true,
) {
    fun useImapImplicitTls(): Boolean = when (imapSecurity) {
        TransportSecurity.Tls -> true
        TransportSecurity.StartTls -> false
        TransportSecurity.Auto -> imapPort == 993
    }

    fun useSmtpImplicitTls(): Boolean = when (smtpSecurity) {
        TransportSecurity.Tls -> true
        TransportSecurity.StartTls -> false
        TransportSecurity.Auto -> smtpPort == 465
    }
}

data class ProviderPreset(
    val provider: ProviderId,
    val title: String,
    val subtitle: String,
    val passwordLabel: String,
    val passwordHelp: String,
    val passwordUrl: String? = null,
    val appPasswordLength: Int = 0,
    val placeholderEmail: String,
    val server: ServerConfig? = null,
    val usesOAuth: Boolean = false,
)

object ProviderPresets {
    val all: List<ProviderPreset> = listOf(
        ProviderPreset(
            provider = ProviderId.Gmail,
            title = "Gmail",
            subtitle = "Sign in with Google OAuth or app password",
            passwordLabel = "App password",
            passwordHelp = "Create a 16-letter app password at myaccount.google.com/apppasswords",
            passwordUrl = "https://myaccount.google.com/apppasswords",
            appPasswordLength = 16,
            placeholderEmail = "you@gmail.com",
            server = ServerConfig(
                name = "Gmail",
                imapHost = "imap.gmail.com",
                imapPort = 993,
                smtpHost = "smtp.gmail.com",
                smtpPort = 465,
                savesSent = true,
            ),
        ),
        ProviderPreset(
            provider = ProviderId.Outlook,
            title = "Outlook",
            subtitle = "Outlook, Hotmail & Microsoft 365",
            passwordLabel = "Sign in with Microsoft",
            passwordHelp = "Approve Poste in your browser with a one-time code at microsoft.com/devicelogin",
            passwordUrl = "https://microsoft.com/devicelogin",
            placeholderEmail = "you@outlook.com",
            usesOAuth = true,
        ),
        ProviderPreset(
            provider = ProviderId.ICloud,
            title = "iCloud Mail",
            subtitle = "Apple iCloud with an app-specific password",
            passwordLabel = "App-specific password",
            passwordHelp = "Create one at account.apple.com › Sign-In and Security",
            passwordUrl = "https://account.apple.com",
            placeholderEmail = "you@icloud.com",
            server = ServerConfig(
                name = "iCloud",
                imapHost = "imap.mail.me.com",
                imapPort = 993,
                smtpHost = "smtp.mail.me.com",
                smtpPort = 587,
                smtpSecurity = TransportSecurity.StartTls,
                savesSent = true,
            ),
        ),
        ProviderPreset(
            provider = ProviderId.Fastmail,
            title = "Fastmail",
            subtitle = "Fastmail IMAP & SMTP app password",
            passwordLabel = "App password",
            passwordHelp = "Create one for IMAP and SMTP in Settings › Privacy & Security",
            passwordUrl = "https://app.fastmail.com/settings/security/apps",
            placeholderEmail = "you@fastmail.com",
            server = ServerConfig(
                name = "Fastmail",
                imapHost = "imap.fastmail.com",
                imapPort = 993,
                smtpHost = "smtp.fastmail.com",
                smtpPort = 465,
                savesSent = false,
            ),
        ),
        ProviderPreset(
            provider = ProviderId.Yahoo,
            title = "Yahoo Mail",
            subtitle = "Yahoo with a 16-letter app password",
            passwordLabel = "App password",
            passwordHelp = "Generate one at login.yahoo.com/account/security",
            passwordUrl = "https://login.yahoo.com/account/security",
            appPasswordLength = 16,
            placeholderEmail = "you@yahoo.com",
            server = ServerConfig(
                name = "Yahoo",
                imapHost = "imap.mail.yahoo.com",
                imapPort = 993,
                smtpHost = "smtp.mail.yahoo.com",
                smtpPort = 465,
                savesSent = true,
            ),
        ),
        ProviderPreset(
            provider = ProviderId.CustomImap,
            title = "IMAP / SMTP",
            subtitle = "Any standard mail server",
            passwordLabel = "Password",
            passwordHelp = "Enter your IMAP and SMTP hosts with TLS or STARTTLS",
            placeholderEmail = "you@example.com",
        ),
    )

    fun of(provider: ProviderId): ProviderPreset? = all.firstOrNull { it.provider == provider }
}

@Serializable
data class AccountIdentity(
    val id: String,
    val email: String,
    val displayName: String = "",
    val provider: ProviderId = ProviderId.Gmail,
    val signature: String = "",
    val isDefault: Boolean = false,
    val imapHost: String = "",
    val imapPort: Int = 993,
    val imapSecurity: TransportSecurity = TransportSecurity.Auto,
    val imapUser: String = "",
    val smtpHost: String = "",
    val smtpPort: Int = 465,
    val smtpSecurity: TransportSecurity = TransportSecurity.Auto,
    val smtpUser: String = "",
    val muted: Boolean = false,
) {
    val label: String get() = displayName.ifBlank { email }

    fun resolvedServer(): ServerConfig? {
        if (provider == ProviderId.Demo || provider == ProviderId.Outlook) return null
        if (provider == ProviderId.CustomImap) {
            if (imapHost.isBlank()) return null
            return ServerConfig(
                name = imapHost,
                imapHost = imapHost,
                imapPort = imapPort,
                imapSecurity = imapSecurity,
                smtpHost = smtpHost.ifBlank { imapHost },
                smtpPort = smtpPort,
                smtpSecurity = smtpSecurity,
                savesSent = false,
            )
        }
        return ProviderPresets.of(provider)?.server
    }
}

@Serializable
data class MailFolder(
    val accountId: String,
    val path: String,
    val name: String,
    val role: FolderRole,
    val unreadCount: Int = 0,
    val totalCount: Int = 0,
    val uidValidity: Long = 0L,
)

@Serializable
data class AttachmentMeta(
    val id: String,
    val name: String,
    val contentType: String,
    val sizeBytes: Long,
    val contentId: String? = null,
    val inline: Boolean = false,
)

@Serializable
data class MessageSummary(
    val id: String,
    val accountId: String,
    val folderPath: String,
    val uid: Long,
    val uidValidity: Long = 1L,
    val messageId: String = "",
    val threadId: String = "",
    val inReplyTo: String = "",
    val references: String = "",
    val fromName: String,
    val fromAddress: String,
    val replyTo: String = "",
    val to: String = "",
    val cc: String = "",
    val subject: String,
    val snippet: String = "",
    val timestampMs: Long,
    val unread: Boolean = false,
    val starred: Boolean = false,
    val isDraft: Boolean = false,
    val hasAttachments: Boolean = false,
    val attachmentCount: Int = 0,
    val attachmentPreviewName: String? = null,
    val labels: List<String> = emptyList(),
    val threadCount: Int = 1,
    val sizeBytes: Long = 0L,
    val snoozedUntilMs: Long? = null,
) {
    val senderDisplay: String get() = fromName.ifBlank { fromAddress.substringBefore('@') }
}

@Serializable
data class MessageDetail(
    val summary: MessageSummary,
    val plainText: String,
    val html: String = "",
    val attachments: List<AttachmentMeta> = emptyList(),
)

@Serializable
data class DraftRecord(
    val id: String,
    val accountId: String,
    val remoteId: String? = null,
    val to: String = "",
    val cc: String = "",
    val bcc: String = "",
    val subject: String = "",
    val body: String = "",
    val inReplyTo: String = "",
    val references: String = "",
    val quotedText: String = "",
    val includeQuote: Boolean = true,
    val attachments: List<DraftAttachment> = emptyList(),
    val updatedAtMs: Long = 0L,
    val synced: Boolean = false,
) {
    val isEmpty: Boolean
        get() = to.isBlank() && cc.isBlank() && bcc.isBlank() && subject.isBlank() && body.isBlank() && attachments.isEmpty()
}

@Serializable
data class DraftAttachment(
    val name: String,
    val contentType: String,
    val sizeBytes: Long,
    val localUri: String,
)

@Serializable
data class QueuedSend(
    val id: String,
    val accountId: String,
    val draftId: String?,
    val to: String,
    val cc: String,
    val bcc: String,
    val subject: String,
    val body: String,
    val inReplyTo: String = "",
    val references: String = "",
    val attachments: List<DraftAttachment> = emptyList(),
    val sendAfterMs: Long,
    val createdAtMs: Long,
    val status: QueuedSendStatus = QueuedSendStatus.Countdown,
    val lastError: String? = null,
)

@Serializable
enum class QueuedSendStatus {
    Countdown,
    WaitingOnline,
    Sending,
    Uncertain,
    Failed,
}

@Serializable
enum class SwipeAction(val label: String) {
    Archive("Archive"),
    ToggleRead("Mark read / unread"),
    ToggleStar("Star / unstar"),
    Trash("Move to Trash"),
    None("Off"),
}

@Serializable
enum class ReaderMode(val label: String) {
    OriginalHtml("Full HTML"),
    Styled("Clean reader"),
}

@Serializable
enum class RemoteImagePolicy(val label: String) {
    Always("Always load"),
    TrustedSenders("Trusted senders only"),
    Ask("Ask per message"),
    Never("Never load"),
}

@Serializable
data class AppPreferences(
    val paletteId: String = "catppuccin-mocha",
    val compactRows: Boolean = false,
    val showUnreadCounts: Boolean = false,
    val hideEmailAddresses: Boolean = false,
    val markReadOnOpen: Boolean = true,
    val collapseQuotedHistory: Boolean = true,
    val defaultReaderMode: ReaderMode = ReaderMode.OriginalHtml,
    val remoteImagePolicy: RemoteImagePolicy = RemoteImagePolicy.Always,
    val undoSendSeconds: Int = 10,
    val swipeRightAction: SwipeAction = SwipeAction.Archive,
    val swipeLeftAction: SwipeAction = SwipeAction.ToggleRead,
    val backgroundSyncMinutes: Int = 15,
    val notificationsEnabled: Boolean = true,
    val notificationPrivacy: Boolean = false,
    val activeAccountId: String = "demo",
)

/** Normalize 16-letter app passwords by stripping whitespace (Gmail, Yahoo). */
fun normalizeAppPassword(raw: String, stripSpaces: Boolean = true): String =
    if (stripSpaces) raw.filterNot { it.isWhitespace() } else raw.trim()

/** Parse host[:port] with validation matching Poste's account.ParseServer. */
fun parseServerHostPort(input: String, defaultPort: Int): Result<Pair<String, Int>> {
    val trimmed = input.trim()
    if (trimmed.isEmpty()) return Result.failure(IllegalArgumentException("Enter a server address"))
    if (trimmed.any { it == '\r' || it == '\n' || it == '\u0000' || it.isWhitespace() }) {
        return Result.failure(IllegalArgumentException("Server address contains invalid characters"))
    }
    val colon = trimmed.lastIndexOf(':')
    return if (colon > 0 && !trimmed.endsWith(']')) {
        val host = trimmed.substring(0, colon)
        val port = trimmed.substring(colon + 1).toIntOrNull()
            ?: return Result.failure(IllegalArgumentException("Port must be a number between 1 and 65535"))
        if (port !in 1..65535) {
            return Result.failure(IllegalArgumentException("Port must be between 1 and 65535"))
        }
        if (host.isBlank() || host.length > 253) {
            return Result.failure(IllegalArgumentException("Enter a valid host name"))
        }
        Result.success(host to port)
    } else {
        if (trimmed.length > 253) return Result.failure(IllegalArgumentException("Host name is too long"))
        Result.success(trimmed to defaultPort)
    }
}
