package dev.rc.poste.core.protocol

import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.html.HtmlReaderParser
import dev.rc.poste.core.html.ReaderBlock
import dev.rc.poste.core.mime.MimeCodec
import dev.rc.poste.core.model.AttachmentMeta
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.ServerConfig
import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Socket
import java.nio.charset.StandardCharsets
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Locale
import javax.net.ssl.SSLParameters
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

data class ImapPage(
    val messages: List<MessageSummary>,
    val total: Int,
    val uidValidity: Long,
    val nextBeforeUid: Long = 0L,
)

/**
 * High-performance RFC 3501 IMAP4rev1 client with:
 * - Strict TLS / STARTTLS enforcement (never transmits credentials in plaintext)
 * - Persistent folder selection tracking (skips redundant SELECT round-trips)
 * - Inline [CAPABILITY ...] parsing from greeting/LOGIN (cuts 2 RTTs per connect)
 * - O(1) sequence-range FETCH for Inbox/folder listings (avoids multi-MB `UID SEARCH ALL` on large mailboxes)
 * - Batch `UID FETCH uid1,uid2,... (UID BODY.PEEK[])` for fast proactive body prefetching
 * - Strict BODY.PEEK usage so prefetching and caching never mark unread mail read
 */
class ImapClient(
    private val server: ServerConfig,
    private val connectTimeoutMs: Int = 12_000,
    private val readTimeoutMs: Int = 30_000,
) : Closeable {
    private var socket: Socket? = null
    private var input: BufferedInputStream? = null
    private var output: BufferedOutputStream? = null
    private var tagCounter = 0
    private var capabilities: Set<String> = emptySet()

    private var selectedFolder: String? = null
    private var selectedUidValidity: Long = 1L
    private var selectedExists: Int = 0

    val isConnected: Boolean
        get() = socket?.let { !it.isClosed && it.isConnected } == true

    fun connectAndLogin(username: String, password: String) =
        connectAndLogin(username, MailCredential.Password(password))

    fun connectAndLogin(username: String, credential: MailCredential) {
        val rawSocket = if (server.useImapImplicitTls()) {
            openTlsSocket(server.imapHost, server.imapPort)
        } else {
            Socket().apply {
                tcpNoDelay = true
                connect(InetSocketAddress(server.imapHost, server.imapPort), connectTimeoutMs)
                soTimeout = readTimeoutMs
            }
        }
        socket = rawSocket
        input = BufferedInputStream(rawSocket.getInputStream(), 32 * 1024)
        output = BufferedOutputStream(rawSocket.getOutputStream(), 8 * 1024)

        val greeting = readLineRaw() ?: throw IOException("Server closed connection before greeting")
        if (!greeting.startsWith("* OK", ignoreCase = true) && !greeting.startsWith("* PREAUTH", ignoreCase = true)) {
            throw IOException("Unexpected IMAP greeting: $greeting")
        }
        parseInlineCapabilities(greeting)?.let { capabilities = it }

        if (!server.useImapImplicitTls()) {
            if (capabilities.isEmpty()) capabilities = fetchCapabilities()
            if ("STARTTLS" !in capabilities) {
                close()
                throw IOException("${server.name} does not offer STARTTLS on port ${server.imapPort}; Poste will not send your credentials unencrypted.")
            }
            command("STARTTLS")
            val tlsFactory = SSLSocketFactory.getDefault() as SSLSocketFactory
            val upgraded = (tlsFactory.createSocket(rawSocket, server.imapHost, server.imapPort, true) as SSLSocket).apply {
                tcpNoDelay = true
                soTimeout = readTimeoutMs
                sslParameters = SSLParameters().apply { endpointIdentificationAlgorithm = "HTTPS" }
                startHandshake()
            }
            socket = upgraded
            input = BufferedInputStream(upgraded.getInputStream(), 32 * 1024)
            output = BufferedOutputStream(upgraded.getOutputStream(), 8 * 1024)
            capabilities = emptySet()
        }

        val loginResp = when (credential) {
            is MailCredential.Password -> try {
                commandWithTaggedLine("LOGIN ${imapQuote(username)} ${imapQuote(credential.password)}")
            } catch (e: Exception) {
                throw IOException("Sign-in rejected by ${server.name}. Check your email and app password. (${e.message.orEmpty()})")
            }
            is MailCredential.OAuth2Bearer -> authenticateXOAuth2(username, credential.accessToken)
        }
        // Gmail, Fastmail, Dovecot, iCloud all return [CAPABILITY ...] inside the LOGIN/AUTHENTICATE OK line.
        val inlineCaps = parseInlineCapabilities(loginResp.second)
            ?: loginResp.first.firstNotNullOfOrNull { parseInlineCapabilities(it) }
        if (inlineCaps != null) {
            capabilities = inlineCaps
        } else if (capabilities.isEmpty()) {
            capabilities = fetchCapabilities()
        }
    }

    private fun authenticateXOAuth2(username: String, accessToken: String): Pair<List<String>, String> {
        if (socket !is SSLSocket) {
            throw IOException("Refusing OAuth2 sign-in without TLS.")
        }
        val b64Payload = XOAuth2.encodePayload(username, accessToken)
        val tag = nextTag()
        sendLine("$tag AUTHENTICATE XOAUTH2")
        val untagged = mutableListOf<String>()
        var sentInitial = false
        var sentErrorAck = false
        while (true) {
            val line = readLineRaw() ?: throw IOException("Connection closed during XOAUTH2 sign-in.")
            when {
                line.startsWith("+") -> {
                    if (!sentInitial) {
                        sentInitial = true
                        sendLine(b64Payload)
                    } else if (!sentErrorAck) {
                        // Server sent a JSON error challenge; acknowledge with empty line per XOAUTH2 spec.
                        sentErrorAck = true
                        sendLine("")
                    } else {
                        throw IOException("Unexpected XOAUTH2 authentication challenge.")
                    }
                }
                line.startsWith("$tag ") -> {
                    if (!line.startsWith("$tag OK", ignoreCase = true) || sentErrorAck) {
                        throw IOException("Google sign-in expired or rejected; reconnect this account with Google.")
                    }
                    return untagged to line
                }
                else -> {
                    val literalSize = LITERAL_SUFFIX.find(line)?.groupValues?.get(1)?.toIntOrNull()
                    if (literalSize != null) readExactBytes(literalSize)
                    untagged += line
                }
            }
        }
    }

    /** Lightweight keepalive probe to verify a pooled session is still responsive. */
    fun noop(): Boolean {
        if (!isConnected) return false
        return runCatching {
            val prevTimeout = socket?.soTimeout ?: readTimeoutMs
            socket?.soTimeout = 5_000
            try {
                command("NOOP")
                true
            } finally {
                runCatching { socket?.soTimeout = prevTimeout }
            }
        }.getOrDefault(false)
    }

    fun listFolders(accountId: String): List<MailFolder> {
        val lines = command("LIST \"\" \"*\"")
        val parsed = mutableListOf<MailFolder>()
        val seenPaths = mutableSetOf<String>()
        for (line in lines) {
            if (!line.startsWith("* LIST ", ignoreCase = true)) continue
            val m = LIST_REGEX.matchEntire(line) ?: continue
            val flags = m.groupValues[1].lowercase(Locale.US)
            if ("\\noselect" in flags) continue
            val rawPath = m.groupValues[3].trim().trim('"')
            val path = unescapeImapString(rawPath)
            if (path.isBlank() || !seenPaths.add(path)) continue
            val role = roleFromFlagsAndName(flags, path)
            val display = displayNameForFolder(path, role)
            parsed += MailFolder(accountId = accountId, path = path, name = display, role = role)
        }
        if (parsed.none { it.role == FolderRole.Inbox }) {
            parsed.add(0, MailFolder(accountId, "INBOX", "Inbox", FolderRole.Inbox))
        }
        return parsed.sortedBy { folderSortOrder(it.role) }
    }

    /**
     * Lists a page of message headers.
     * Fast path (empty query, first page): uses `FETCH <max(1, exists-limit+1)>:<exists>` directly
     * without running `UID SEARCH ALL`, cutting latency by 5–20× on large Gmail/IMAP mailboxes.
     */
    fun listMessages(
        accountId: String,
        folderPath: String,
        limit: Int = 20,
        beforeUid: Long = 0L,
        searchQuery: String = "",
    ): ImapPage {
        // Always SELECT on listMessages to get fresh EXISTS & UIDVALIDITY.
        selectFolder(folderPath, force = true)
        val uidValidity = selectedUidValidity
        val exists = selectedExists
        if (exists <= 0) {
            return ImapPage(messages = emptyList(), total = 0, uidValidity = uidValidity, nextBeforeUid = 0L)
        }

        val trimmedQuery = searchQuery.trim()
        // Fast path: newest `limit` messages by sequence range (1 RTT, no UID SEARCH ALL!).
        if (trimmedQuery.isEmpty() && beforeUid <= 0L) {
            val startSeq = (exists - limit + 1).coerceAtLeast(1)
            val messages = fetchHeaderSummaries(
                accountId = accountId,
                folderPath = folderPath,
                uidValidity = uidValidity,
                useUid = false,
                range = "$startSeq:$exists",
            ).sortedByDescending { it.uid }
            val nextBefore = if (startSeq > 1 && messages.isNotEmpty()) messages.last().uid else 0L
            return ImapPage(messages = messages, total = exists, uidValidity = uidValidity, nextBeforeUid = nextBefore)
        }

        // Paginating older messages without search query: find UIDs below `beforeUid`.
        if (trimmedQuery.isEmpty() && beforeUid > 1L) {
            // Try bounded UID window first (avoids scanning tens of thousands of ancient UIDs), fallback to 1:(beforeUid-1).
            val windowLow = (beforeUid - limit * 12L).coerceAtLeast(1L)
            var uids = searchUids("UID $windowLow:${beforeUid - 1}")
            if (uids.size < limit && windowLow > 1L) {
                uids = searchUids("UID 1:${beforeUid - 1}")
            }
            val pageUids = uids.take(limit)
            if (pageUids.isEmpty()) {
                return ImapPage(messages = emptyList(), total = exists, uidValidity = uidValidity, nextBeforeUid = 0L)
            }
            val messages = fetchHeaderSummaries(
                accountId = accountId,
                folderPath = folderPath,
                uidValidity = uidValidity,
                useUid = true,
                range = pageUids.joinToString(","),
            ).sortedByDescending { it.uid }
            val hasMore = uids.size > limit || windowLow > 1L
            val nextBefore = if (hasMore && messages.isNotEmpty()) messages.last().uid else 0L
            return ImapPage(messages = messages, total = exists, uidValidity = uidValidity, nextBeforeUid = nextBefore)
        }

        // Filtered / query search path.
        val criteria = buildSearchCriteria(trimmedQuery)
        val allUids = searchUids(criteria)
        val filtered = if (beforeUid > 0L) allUids.filter { it < beforeUid } else allUids
        val pageUids = filtered.take(limit)
        if (pageUids.isEmpty()) {
            return ImapPage(messages = emptyList(), total = allUids.size, uidValidity = uidValidity)
        }
        val messages = fetchHeaderSummaries(
            accountId = accountId,
            folderPath = folderPath,
            uidValidity = uidValidity,
            useUid = true,
            range = pageUids.joinToString(","),
        ).sortedByDescending { it.uid }
        val nextBefore = if (filtered.size > limit && messages.isNotEmpty()) messages.last().uid else 0L
        return ImapPage(messages = messages, total = allUids.size, uidValidity = uidValidity, nextBeforeUid = nextBefore)
    }

    fun fetchFullMessage(summary: MessageSummary): Pair<MessageDetail, Map<String, ByteArray>> {
        // Fast path for large emails (> 128 KB): inspect BODYSTRUCTURE so we download ONLY the
        // small text/HTML parts immediately instead of blocking on multi-megabyte attachments.
        if (summary.sizeBytes > LARGE_MESSAGE_THRESHOLD) {
            val fast = runCatching { fetchLargeMessageTextFirst(summary) }.getOrNull()
            if (fast != null) return fast
        }
        return fetchFullMessageWithAttachments(summary)
    }

    /** Downloads the complete RFC822 message including all attachment payloads. */
    fun fetchFullMessageWithAttachments(summary: MessageSummary): Pair<MessageDetail, Map<String, ByteArray>> {
        val batch = fetchFullMessagesBatch(listOf(summary))
        return batch[summary.id]
            ?: throw IOException("Message ${summary.uid} could not be fetched from ${summary.folderPath}")
    }

    /**
     * Fetches up to N message bodies in ONE single `UID FETCH uid1,uid2,... (UID BODY.PEEK[])` round trip.
     * Invokes [onMessage] immediately as each message finishes streaming over TCP so the UI updates progressively.
     */
    fun fetchFullMessagesBatch(
        summaries: List<MessageSummary>,
        onMessage: ((MessageDetail, Map<String, ByteArray>) -> Unit)? = null,
    ): Map<String, Pair<MessageDetail, Map<String, ByteArray>>> {
        if (summaries.isEmpty()) return emptyMap()
        val folderPath = summaries.first().folderPath
        selectFolder(folderPath, force = false)

        val byUid = summaries.associateBy { it.uid }
        val uidSet = byUid.keys.joinToString(",")
        val out = LinkedHashMap<String, Pair<MessageDetail, Map<String, ByteArray>>>(summaries.size)
        streamMultipleLiterals("UID FETCH $uidSet (UID BODY.PEEK[])") { uid, rawBody ->
            val summary = byUid[uid] ?: return@streamMultipleLiterals
            val parsed = parseBodyPayload(summary, rawBody)
            out[summary.id] = parsed
            onMessage?.invoke(parsed.first, parsed.second)
        }
        return out
    }

    /**
     * Downloads only the text/plain and text/html MIME parts of a large message via BODYSTRUCTURE,
     * listing attachment names/sizes without transferring megabytes of attachment bytes up front.
     */
    private fun fetchLargeMessageTextFirst(summary: MessageSummary): Pair<MessageDetail, Map<String, ByteArray>>? {
        selectFolder(summary.folderPath, force = false)
        val lines = command("UID FETCH ${summary.uid} (BODYSTRUCTURE)")
        val structLine = lines.firstOrNull { it.contains("BODYSTRUCTURE", ignoreCase = true) } ?: return null
        val start = structLine.indexOf("BODYSTRUCTURE", ignoreCase = true)
        if (start < 0) return null
        val after = structLine.substring(start + "BODYSTRUCTURE".length).trimStart()
        val root = BodyStructureParser.parse(after) ?: return null
        val parts = BodyStructureParser.collectParts(root)
        val textPart = parts.firstOrNull { it.mimeType == "text/plain" && !it.isAttachment }
        val htmlPart = parts.firstOrNull { it.mimeType == "text/html" && !it.isAttachment }
        if (textPart == null && htmlPart == null) return null

        val fetchTokens = buildList {
            textPart?.let { add("BODY.PEEK[${it.partId}]") }
            htmlPart?.let { add("BODY.PEEK[${it.partId}]") }
        }.joinToString(" ")

        val literals = fetchPartLiterals("UID FETCH ${summary.uid} ($fetchTokens)")
        val plainText = textPart?.let { decodePartBytes(literals[it.partId], it.encoding, it.charset) }.orEmpty()
        val htmlText = htmlPart?.let { decodePartBytes(literals[it.partId], it.encoding, it.charset) }.orEmpty()
        if (plainText.isBlank() && htmlText.isBlank()) return null

        val resolvedPlain = plainText.ifBlank {
            HtmlReaderParser.parse(htmlText).blocks.joinToString("\n\n") { block ->
                when (block) {
                    is ReaderBlock.Heading -> block.spans.joinToString("") { it.text }
                    is ReaderBlock.Paragraph -> block.spans.joinToString("") { it.text }
                    is ReaderBlock.Quote -> block.spans.joinToString("") { it.text }
                    is ReaderBlock.ListItem -> "${block.bullet} ${block.spans.joinToString("") { it.text }}"
                    else -> ""
                }
            }.trim()
        }

        val attMetas = parts.filter { it.isAttachment }.mapIndexed { idx, p ->
            AttachmentMeta(
                id = "${summary.id}-att-$idx",
                name = p.filename ?: "attachment",
                contentType = p.mimeType,
                sizeBytes = p.sizeBytes,
                contentId = p.contentId,
                inline = p.inline,
            )
        }
        val nonInline = attMetas.filter { !it.inline }
        val cleanSnippet = HtmlReaderParser.extractBestSnippet(htmlText, resolvedPlain, summary.snippet)
        val updated = summary.copy(
            snippet = cleanSnippet,
            hasAttachments = nonInline.isNotEmpty(),
            attachmentCount = nonInline.size,
            attachmentPreviewName = nonInline.firstOrNull()?.name,
        )
        return MessageDetail(
            summary = updated,
            plainText = resolvedPlain,
            html = htmlText,
            attachments = attMetas,
        ) to emptyMap()
    }

    private fun decodePartBytes(bytes: ByteArray?, encoding: String, charsetName: String): String {
        if (bytes == null || bytes.isEmpty()) return ""
        val decoded = when (encoding.lowercase(Locale.US)) {
            "base64" -> runCatching { java.util.Base64.getMimeDecoder().decode(bytes) }.getOrDefault(bytes)
            "quoted-printable" -> MimeCodec.decodeQuotedPrintable(bytes)
            else -> bytes
        }
        val cs = runCatching { java.nio.charset.Charset.forName(charsetName) }.getOrDefault(StandardCharsets.UTF_8)
        return String(decoded, cs)
    }

    private fun fetchPartLiterals(cmd: String): Map<String, ByteArray> {
        val tag = nextTag()
        sendLine("$tag $cmd")
        val results = LinkedHashMap<String, ByteArray>()
        while (true) {
            val line = readLineRaw() ?: throw IOException("Connection closed during part FETCH")
            if (line.startsWith("$tag ")) {
                if (!line.startsWith("$tag OK", ignoreCase = true)) throw IOException("IMAP part FETCH failed: $line")
                break
            }
            var cur = line
            while (true) {
                val litSize = LITERAL_SUFFIX.find(cur)?.groupValues?.get(1)?.toIntOrNull() ?: break
                val partId = BODY_SECTION_REGEX.findAll(cur).lastOrNull()?.groupValues?.get(1)
                val bytes = readExactBytes(litSize)
                if (partId != null) results[partId] = bytes
                cur = readLineRaw().orEmpty()
                if (cur.startsWith("$tag ")) {
                    if (!cur.startsWith("$tag OK", ignoreCase = true)) throw IOException("IMAP part FETCH failed: $cur")
                    return results
                }
            }
        }
        return results
    }

    private fun parseBodyPayload(
        summary: MessageSummary,
        rawBody: ByteArray,
    ): Pair<MessageDetail, Map<String, ByteArray>> {
        val parsed = MimeCodec.parseMessage(rawBody)
        val bytesMap = LinkedHashMap<String, ByteArray>()
        val metas = parsed.attachments.mapIndexed { idx, att ->
            val attId = "${summary.id}-att-$idx"
            bytesMap[attId] = att.data
            AttachmentMeta(
                id = attId,
                name = att.name,
                contentType = att.contentType,
                sizeBytes = att.data.size.toLong(),
                contentId = att.contentId,
                inline = att.inline,
            )
        }
        val plain = parsed.plainText.ifBlank {
            if (parsed.html.isNotBlank()) {
                HtmlReaderParser.parse(parsed.html).blocks.joinToString("\n\n") { block ->
                    when (block) {
                        is ReaderBlock.Heading -> block.spans.joinToString("") { it.text }
                        is ReaderBlock.Paragraph -> block.spans.joinToString("") { it.text }
                        is ReaderBlock.Quote -> block.spans.joinToString("") { it.text }
                        is ReaderBlock.ListItem -> "${block.bullet} ${block.spans.joinToString("") { it.text }}"
                        else -> ""
                    }
                }.trim()
            } else ""
        }
        val nonInline = metas.filter { !it.inline }
        val cleanSnippet = HtmlReaderParser.extractBestSnippet(parsed.html, plain, summary.snippet)
        val updatedSummary = summary.copy(
            snippet = cleanSnippet,
            hasAttachments = nonInline.isNotEmpty(),
            attachmentCount = nonInline.size,
            attachmentPreviewName = nonInline.firstOrNull()?.name,
        )
        return MessageDetail(
            summary = updatedSummary,
            plainText = plain,
            html = parsed.html,
            attachments = metas,
        ) to bytesMap
    }

    fun setFlag(folderPath: String, uid: Long, imapFlag: String, enabled: Boolean) {
        selectFolder(folderPath, force = false)
        val op = if (enabled) "+FLAGS.SILENT" else "-FLAGS.SILENT"
        command("UID STORE $uid $op ($imapFlag)")
    }

    fun moveMessage(folderPath: String, uid: Long, destinationFolder: String) {
        selectFolder(folderPath, force = false)
        if ("MOVE" in capabilities) {
            command("UID MOVE $uid ${imapQuote(destinationFolder)}")
        } else {
            command("UID COPY $uid ${imapQuote(destinationFolder)}")
            command("UID STORE $uid +FLAGS.SILENT (\\Deleted)")
            command("EXPUNGE")
        }
    }

    fun appendMessage(folderPath: String, flags: String, rawBytes: ByteArray) {
        val tag = nextTag()
        val cmd = "$tag APPEND ${imapQuote(folderPath)} ($flags) {${rawBytes.size}}\r\n"
        val out = output ?: throw IOException("Not connected")
        out.write(cmd.toByteArray(StandardCharsets.US_ASCII))
        out.flush()
        val cont = readLineRaw() ?: throw IOException("Connection closed awaiting APPEND literal")
        if (!cont.startsWith("+")) throw IOException("Server refused APPEND: $cont")
        out.write(rawBytes)
        out.write("\r\n".toByteArray(StandardCharsets.US_ASCII))
        out.flush()
        readUntilTagged(tag)
    }

    override fun close() {
        runCatching {
            if (output != null && socket?.isClosed == false) {
                val tag = nextTag()
                output?.write("$tag LOGOUT\r\n".toByteArray(StandardCharsets.US_ASCII))
                output?.flush()
            }
        }
        runCatching { socket?.close() }
        socket = null
        input = null
        output = null
        selectedFolder = null
    }

    /** Ensures [folderPath] is selected on this pooled session so the next interactive FETCH costs only 1 RTT. */
    fun preselectFolder(folderPath: String) {
        selectFolder(folderPath, force = false)
    }

    private fun selectFolder(folderPath: String, force: Boolean) {
        if (!force && selectedFolder == folderPath) return
        val lines = command("SELECT ${imapQuote(folderPath)}")
        selectedFolder = folderPath
        selectedUidValidity = lines.firstNotNullOfOrNull { line ->
            UIDVALIDITY_REGEX.find(line)?.groupValues?.get(1)?.toLongOrNull()
        } ?: 1L
        selectedExists = lines.firstNotNullOfOrNull { line ->
            EXISTS_REGEX.find(line)?.groupValues?.get(1)?.toIntOrNull()
        } ?: 0
    }

    private fun searchUids(criteria: String): List<Long> {
        val lines = command("UID SEARCH $criteria")
        return lines
            .filter { it.startsWith("* SEARCH", ignoreCase = true) }
            .flatMap { line ->
                line.substringAfter("SEARCH", "").trim().split(Regex("\\s+")).mapNotNull { it.toLongOrNull() }
            }
            .sortedDescending()
    }

    private fun fetchCapabilities(): Set<String> {
        val lines = command("CAPABILITY")
        return lines
            .filter { it.startsWith("* CAPABILITY ", ignoreCase = true) }
            .flatMap { it.substringAfter("CAPABILITY ", "").trim().split(' ') }
            .map { it.uppercase(Locale.US) }
            .toSet()
    }

    private fun parseInlineCapabilities(line: String): Set<String>? {
        val m = INLINE_CAP_REGEX.find(line) ?: return null
        return m.groupValues[1].trim().split(' ').filter { it.isNotBlank() }.map { it.uppercase(Locale.US) }.toSet()
    }

    private fun fetchHeaderSummaries(
        accountId: String,
        folderPath: String,
        uidValidity: Long,
        useUid: Boolean,
        range: String,
    ): List<MessageSummary> {
        val tag = nextTag()
        val prefix = if (useUid) "UID FETCH" else "FETCH"
        val items = if ("X-GM-EXT-1" in capabilities) "$HEADER_FETCH_ITEMS X-GM-THRID" else HEADER_FETCH_ITEMS
        sendLine("$tag $prefix $range ($items)")
        val summaries = mutableListOf<MessageSummary>()
        while (true) {
            val line = readLineRaw() ?: throw IOException("Connection closed during FETCH")
            if (line.startsWith("$tag ")) {
                if (!line.startsWith("$tag OK", ignoreCase = true)) {
                    throw IOException("IMAP FETCH failed: $line")
                }
                break
            }
            if (line.startsWith("* ") && line.contains("FETCH", ignoreCase = true)) {
                val literalSize = LITERAL_SUFFIX.find(line)?.groupValues?.get(1)?.toIntOrNull()
                val headerBytes = if (literalSize != null) readExactBytes(literalSize) else ByteArray(0)
                val trailing = if (literalSize != null) readLineRaw().orEmpty() else ""
                val fullMeta = "$line $trailing"
                val uid = UID_REGEX.find(fullMeta)?.groupValues?.get(1)?.toLongOrNull() ?: continue
                val flagsRaw = FLAGS_REGEX.find(fullMeta)?.groupValues?.get(1).orEmpty()
                val size = SIZE_REGEX.find(fullMeta)?.groupValues?.get(1)?.toLongOrNull() ?: 0L
                val internalDate = INTERNALDATE_REGEX.find(fullMeta)?.groupValues?.get(1)
                val gmThreadId = GM_THRID_REGEX.find(fullMeta)?.groupValues?.get(1)
                val headers = MimeCodec.splitHeadersAndBody(headerBytes + "\r\n\r\n".toByteArray()).first
                val (fromName, fromAddr) = MimeCodec.parseMailboxAddress(headers["from"].orEmpty())
                val subject = MimeCodec.decodeHeaderValue(headers["subject"].orEmpty()).ifBlank { "(No subject)" }
                val dateMs = parseEmailDateMs(headers["date"]) ?: parseInternalDateMs(internalDate) ?: System.currentTimeMillis()
                val ct = headers["content-type"].orEmpty().lowercase(Locale.US)
                val maybeAttachments = ct.contains("multipart/mixed")
                val msgId = headers["message-id"].orEmpty().trim()
                val inReplyTo = headers["in-reply-to"].orEmpty().trim()
                val refs = headers["references"].orEmpty().trim()
                val resolvedThreadId = deriveThreadId(gmThreadId, msgId, inReplyTo, refs)
                summaries += MessageSummary(
                    id = "$accountId:$folderPath:$uidValidity:$uid",
                    accountId = accountId,
                    folderPath = folderPath,
                    uid = uid,
                    uidValidity = uidValidity,
                    messageId = msgId,
                    threadId = resolvedThreadId,
                    inReplyTo = inReplyTo,
                    references = refs,
                    fromName = fromName,
                    fromAddress = fromAddr.ifBlank { "unknown" },
                    replyTo = MimeCodec.parseMailboxAddress(headers["reply-to"].orEmpty()).second,
                    to = MimeCodec.decodeHeaderValue(headers["to"].orEmpty()),
                    cc = MimeCodec.decodeHeaderValue(headers["cc"].orEmpty()),
                    subject = subject,
                    snippet = "",
                    timestampMs = dateMs,
                    unread = !flagsRaw.contains("\\Seen", ignoreCase = true),
                    starred = flagsRaw.contains("\\Flagged", ignoreCase = true),
                    isDraft = flagsRaw.contains("\\Draft", ignoreCase = true),
                    hasAttachments = maybeAttachments,
                    sizeBytes = size,
                )
            }
        }
        return summaries
    }

    private fun deriveThreadId(gmThreadId: String?, messageId: String, inReplyTo: String, references: String): String {
        if (!gmThreadId.isNullOrBlank()) return "gm:$gmThreadId"
        val firstRef = MSG_ID_TOKEN_REGEX.find(references)?.value
        if (!firstRef.isNullOrBlank()) return "ref:${firstRef.lowercase(Locale.US)}"
        val replyTok = MSG_ID_TOKEN_REGEX.find(inReplyTo)?.value
        if (!replyTok.isNullOrBlank()) return "ref:${replyTok.lowercase(Locale.US)}"
        val selfTok = MSG_ID_TOKEN_REGEX.find(messageId)?.value
        return if (!selfTok.isNullOrBlank()) "ref:${selfTok.lowercase(Locale.US)}" else ""
    }

    /** Streams each `(UID <n> BODY[] {<size>}\r\n<bytes>)` untagged response immediately via [onLiteral]. */
    private fun streamMultipleLiterals(cmd: String, onLiteral: (Long, ByteArray) -> Unit) {
        val tag = nextTag()
        sendLine("$tag $cmd")
        while (true) {
            val line = readLineRaw() ?: throw IOException("Connection closed during FETCH")
            if (line.startsWith("$tag ")) {
                if (!line.startsWith("$tag OK", ignoreCase = true)) {
                    throw IOException("IMAP FETCH failed: $line")
                }
                break
            }
            val literalSize = LITERAL_SUFFIX.find(line)?.groupValues?.get(1)?.toIntOrNull()
            if (literalSize != null) {
                val bytes = readExactBytes(literalSize)
                val trailing = readLineRaw().orEmpty()
                val uid = UID_REGEX.find("$line $trailing")?.groupValues?.get(1)?.toLongOrNull()
                if (uid != null) {
                    onLiteral(uid, bytes)
                }
            }
        }
    }

    private fun command(cmd: String): List<String> = commandWithTaggedLine(cmd).first

    private fun commandWithTaggedLine(cmd: String): Pair<List<String>, String> {
        val tag = nextTag()
        sendLine("$tag $cmd")
        return readUntilTagged(tag)
    }

    private fun readUntilTagged(tag: String): Pair<List<String>, String> {
        val lines = mutableListOf<String>()
        while (true) {
            val line = readLineRaw() ?: throw IOException("Connection closed while waiting for $tag")
            if (line.startsWith("$tag ")) {
                if (!line.startsWith("$tag OK", ignoreCase = true)) {
                    throw IOException(line.removePrefix("$tag ").trim())
                }
                return lines to line
            }
            val literalSize = LITERAL_SUFFIX.find(line)?.groupValues?.get(1)?.toIntOrNull()
            if (literalSize != null) {
                readExactBytes(literalSize)
            }
            lines += line
        }
    }

    private fun sendLine(line: String) {
        val out = output ?: throw IOException("IMAP not connected")
        out.write(line.toByteArray(StandardCharsets.UTF_8))
        out.write("\r\n".toByteArray(StandardCharsets.US_ASCII))
        out.flush()
    }

    private fun readLineRaw(): String? {
        val inp = input ?: return null
        val buf = ByteArrayOutputStream(128)
        while (true) {
            val b = inp.read()
            if (b < 0) return if (buf.size() == 0) null else buf.toString(StandardCharsets.ISO_8859_1.name())
            if (b == '\n'.code) break
            if (b != '\r'.code) buf.write(b)
        }
        return String(buf.toByteArray(), StandardCharsets.UTF_8)
    }

    private fun readExactBytes(count: Int): ByteArray {
        val inp = input ?: throw IOException("IMAP stream closed")
        val data = ByteArray(count)
        var offset = 0
        while (offset < count) {
            val read = inp.read(data, offset, count - offset)
            if (read < 0) throw IOException("Unexpected EOF reading $count literal bytes")
            offset += read
        }
        return data
    }

    private fun nextTag(): String = "A${++tagCounter}"

    private fun openTlsSocket(host: String, port: Int): SSLSocket {
        val factory = SSLSocketFactory.getDefault() as SSLSocketFactory
        val raw = Socket().apply {
            tcpNoDelay = true
            connect(InetSocketAddress(host, port), connectTimeoutMs)
            soTimeout = readTimeoutMs
        }
        return (factory.createSocket(raw, host, port, true) as SSLSocket).apply {
            tcpNoDelay = true
            soTimeout = readTimeoutMs
            sslParameters = SSLParameters().apply { endpointIdentificationAlgorithm = "HTTPS" }
            startHandshake()
        }
    }

    private fun buildSearchCriteria(query: String): String {
        val trimmed = query.trim()
        if (trimmed.isEmpty()) return "ALL"
        val parsed = dev.rc.poste.core.search.SearchEngine.parse(trimmed)
        val parts = mutableListOf<String>()
        when (parsed.unreadOnly) {
            true -> parts += "UNSEEN"
            false -> parts += "SEEN"
            null -> Unit
        }
        if (parsed.starredOnly) parts += "FLAGGED"
        parsed.from.forEach { parts += "FROM ${imapQuote(it)}" }
        parsed.to.forEach { parts += "TO ${imapQuote(it)}" }
        parsed.subject.forEach { parts += "SUBJECT ${imapQuote(it)}" }
        parsed.body.forEach { parts += "BODY ${imapQuote(it)}" }
        parsed.terms.forEach { parts += "TEXT ${imapQuote(it)}" }
        return if (parts.isEmpty()) "ALL" else parts.joinToString(" ")
    }

    private fun parseEmailDateMs(raw: String?): Long? {
        if (raw.isNullOrBlank()) return null
        val cleaned = raw.trim().replace(Regex("\\s*\\([^)]*\\)\\s*$"), "")
        return runCatching {
            ZonedDateTime.parse(cleaned, DateTimeFormatter.RFC_1123_DATE_TIME).toInstant().toEpochMilli()
        }.getOrNull()
    }

    private fun parseInternalDateMs(raw: String?): Long? {
        if (raw.isNullOrBlank()) return null
        return runCatching {
            ZonedDateTime.parse(raw.trim(), INTERNAL_DATE_FMT).toInstant().toEpochMilli()
        }.getOrNull()
    }

    private fun imapQuote(value: String): String =
        "\"" + value.replace("\\", "\\\\").replace("\"", "\\\"").replace("\r", "").replace("\n", "") + "\""

    private fun unescapeImapString(value: String): String =
        value.replace("\\\"", "\"").replace("\\\\", "\\")

    private fun roleFromFlagsAndName(flags: String, path: String): FolderRole {
        val lower = path.lowercase(Locale.US)
        return when {
            lower == "inbox" -> FolderRole.Inbox
            "\\flagged" in flags || lower.endsWith("/starred") -> FolderRole.Starred
            "\\sent" in flags || lower == "sent" || lower.endsWith("/sent mail") || lower.endsWith("/sent") -> FolderRole.Sent
            "\\drafts" in flags || lower == "drafts" || lower.endsWith("/drafts") -> FolderRole.Drafts
            "\\all" in flags || lower.endsWith("/all mail") -> FolderRole.All
            "\\archive" in flags || lower == "archive" -> FolderRole.Archive
            "\\junk" in flags || lower.endsWith("/spam") || lower == "junk" -> FolderRole.Spam
            "\\trash" in flags || lower.endsWith("/trash") || lower.endsWith("/deleted") -> FolderRole.Trash
            else -> FolderRole.Label
        }
    }

    private fun displayNameForFolder(path: String, role: FolderRole): String = when (role) {
        FolderRole.Inbox -> "Inbox"
        FolderRole.Starred -> "Starred"
        FolderRole.Sent -> "Sent"
        FolderRole.Drafts -> "Drafts"
        FolderRole.All -> "All mail"
        FolderRole.Archive -> "Archive"
        FolderRole.Spam -> "Spam"
        FolderRole.Trash -> "Trash"
        else -> path.substringAfterLast('/').substringAfterLast('.').ifBlank { path }
    }

    private fun folderSortOrder(role: FolderRole): Int = when (role) {
        FolderRole.Inbox -> 0
        FolderRole.Starred -> 1
        FolderRole.Sent -> 2
        FolderRole.Drafts -> 3
        FolderRole.Outbox -> 4
        FolderRole.Snoozed -> 5
        FolderRole.Archive -> 6
        FolderRole.All -> 7
        FolderRole.Spam -> 8
        FolderRole.Trash -> 9
        FolderRole.Label -> 10
        FolderRole.Regular -> 11
    }

    companion object {
        private const val LARGE_MESSAGE_THRESHOLD = 128L * 1024L
        private const val HEADER_FETCH_ITEMS =
            "UID FLAGS RFC822.SIZE INTERNALDATE BODY.PEEK[HEADER.FIELDS (FROM TO CC REPLY-TO SUBJECT DATE MESSAGE-ID IN-REPLY-TO REFERENCES CONTENT-TYPE)]"
        private val LIST_REGEX = Regex("""^\* LIST \(([^)]*)\) (?:"([^"]*)"|NIL) (.+)$""", RegexOption.IGNORE_CASE)
        private val UIDVALIDITY_REGEX = Regex("""UIDVALIDITY\s+(\d+)""", RegexOption.IGNORE_CASE)
        private val EXISTS_REGEX = Regex("""^\*\s+(\d+)\s+EXISTS\b""", RegexOption.IGNORE_CASE)
        private val INLINE_CAP_REGEX = Regex("""\[CAPABILITY\s+([^\]]+)\]""", RegexOption.IGNORE_CASE)
        private val LITERAL_SUFFIX = Regex("""\{(\d+)\}\s*$""")
        private val BODY_SECTION_REGEX = Regex("""BODY\[([0-9.]+)\]""", RegexOption.IGNORE_CASE)
        private val UID_REGEX = Regex("""\bUID\s+(\d+)""", RegexOption.IGNORE_CASE)
        private val GM_THRID_REGEX = Regex("""\bX-GM-THRID\s+(\d+)""", RegexOption.IGNORE_CASE)
        private val MSG_ID_TOKEN_REGEX = Regex("""<[^<>\s]+@[^<>\s]+>""")
        private val FLAGS_REGEX = Regex("""FLAGS\s+\(([^)]*)\)""", RegexOption.IGNORE_CASE)
        private val SIZE_REGEX = Regex("""RFC822\.SIZE\s+(\d+)""", RegexOption.IGNORE_CASE)
        private val INTERNALDATE_REGEX = Regex("""INTERNALDATE\s+"([^"]+)"""", RegexOption.IGNORE_CASE)
        private val INTERNAL_DATE_FMT = DateTimeFormatter.ofPattern("d-MMM-yyyy HH:mm:ss Z", Locale.US)
    }
}
