package dev.rc.poste.core.mime

import java.io.ByteArrayOutputStream
import java.nio.charset.Charset
import java.nio.charset.StandardCharsets
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.Base64
import java.util.Locale
import java.util.UUID

data class ParsedAttachment(
    val name: String,
    val contentType: String,
    val data: ByteArray,
    val contentId: String? = null,
    val inline: Boolean = false,
)

data class ParsedMessage(
    val headers: Map<String, String>,
    val plainText: String,
    val html: String,
    val attachments: List<ParsedAttachment>,
)

data class OutgoingAttachment(
    val name: String,
    val contentType: String,
    val data: ByteArray,
)

data class EncodedMessage(
    val envelopeRecipients: List<String>,
    val rawBytes: ByteArray,
    val messageId: String,
)

object MimeCodec {
    /** Decodes RFC 2047 encoded words (=?charset?B?...?= and =?charset?Q?...?=). */
    fun decodeHeaderValue(raw: String): String {
        if (!raw.contains("=?")) return raw.trim()
        // Collapse linear whitespace between adjacent encoded words per RFC 2047 §6.2.
        val collapsed = ADJACENT_ENCODED_WORDS.replace(raw, "$1$2")
        return ENCODED_WORD.replace(collapsed) { match ->
            val charsetName = match.groupValues[1]
            val encoding = match.groupValues[2].uppercase(Locale.US)
            val payload = match.groupValues[3]
            val charset = runCatching { Charset.forName(charsetName) }.getOrDefault(StandardCharsets.UTF_8)
            val bytes = when (encoding) {
                "B" -> runCatching { Base64.getMimeDecoder().decode(payload) }.getOrNull()
                "Q" -> decodeQuotedPrintable(payload.replace('_', ' ').toByteArray(StandardCharsets.ISO_8859_1))
                else -> null
            }
            if (bytes != null) String(bytes, charset) else match.value
        }.trim()
    }

    /** Extracts display name and email address from a header like `"Mira Chen" <mira@example.com>`. */
    fun parseMailboxAddress(raw: String): Pair<String, String> {
        val decoded = decodeHeaderValue(raw).trim()
        val lt = decoded.lastIndexOf('<')
        val gt = decoded.lastIndexOf('>')
        if (lt >= 0 && gt > lt) {
            val addr = decoded.substring(lt + 1, gt).trim()
            val name = decoded.substring(0, lt).trim().trim('"', '\'')
            return name to addr
        }
        return "" to decoded.trim('"', '<', '>')
    }

    /** Splits comma-separated addresses into individual bare email strings. */
    fun extractEmailAddresses(raw: String): List<String> {
        if (raw.isBlank()) return emptyList()
        val parts = mutableListOf<String>()
        val cur = StringBuilder()
        var inQuotes = false
        for (ch in raw) {
            when {
                ch == '"' -> {
                    inQuotes = !inQuotes
                    cur.append(ch)
                }
                (ch == ',' || ch == ';') && !inQuotes -> {
                    if (cur.isNotEmpty()) {
                        parts += cur.toString()
                        cur.clear()
                    }
                }
                else -> cur.append(ch)
            }
        }
        if (cur.isNotEmpty()) parts += cur.toString()
        return parts.map { parseMailboxAddress(it).second.trim() }.filter { it.contains('@') && !it.any { c -> c == '\r' || c == '\n' } }
    }

    /** Parses a full RFC 5322 / MIME byte payload into plain text, HTML, and attachments. */
    fun parseMessage(raw: ByteArray): ParsedMessage {
        val (headers, bodyBytes) = splitHeadersAndBody(raw)
        val plainParts = mutableListOf<String>()
        val htmlParts = mutableListOf<String>()
        val attachments = mutableListOf<ParsedAttachment>()
        collectPart(headers, bodyBytes, plainParts, htmlParts, attachments, depth = 0)
        val plain = plainParts.joinToString("\n\n").trim()
        val html = htmlParts.joinToString("\n").trim()
        return ParsedMessage(headers = headers, plainText = plain, html = html, attachments = attachments)
    }

    private fun collectPart(
        headers: Map<String, String>,
        bodyBytes: ByteArray,
        plainParts: MutableList<String>,
        htmlParts: MutableList<String>,
        attachments: MutableList<ParsedAttachment>,
        depth: Int,
    ) {
        if (depth > 12) return
        val ctHeader = headers["content-type"] ?: "text/plain; charset=utf-8"
        val mimeType = ctHeader.substringBefore(';').trim().lowercase(Locale.US)
        val disposition = headers["content-disposition"].orEmpty().lowercase(Locale.US)
        val transferEncoding = headers["content-transfer-encoding"].orEmpty().trim().lowercase(Locale.US)

        if (mimeType.startsWith("multipart/")) {
            val boundary = extractParam(ctHeader, "boundary")
            if (!boundary.isNullOrBlank()) {
                for (partBytes in splitMultipart(bodyBytes, boundary)) {
                    val (subHeaders, subBody) = splitHeadersAndBody(partBytes)
                    collectPart(subHeaders, subBody, plainParts, htmlParts, attachments, depth + 1)
                }
                return
            }
        }

        val decodedBytes = when (transferEncoding) {
            "base64" -> runCatching { Base64.getMimeDecoder().decode(bodyBytes) }.getOrDefault(bodyBytes)
            "quoted-printable" -> decodeQuotedPrintable(bodyBytes)
            else -> bodyBytes
        }

        val filename = extractParam(headers["content-disposition"].orEmpty(), "filename")
            ?: extractParam(ctHeader, "name")
        val contentId = headers["content-id"]?.trim()?.trim('<', '>')?.ifBlank { null }
        val isAttachment = disposition.startsWith("attachment") ||
            (!mimeType.startsWith("text/") && (filename != null || contentId != null || mimeType != "application/pgp-signature"))

        if (isAttachment) {
            val cleanName = filename?.let { decodeHeaderValue(it) }?.ifBlank { null }
                ?: contentId?.let { "$it.${extensionFor(mimeType)}" }
                ?: "attachment.${extensionFor(mimeType)}"
            attachments += ParsedAttachment(
                name = cleanName,
                contentType = mimeType,
                data = decodedBytes,
                contentId = contentId,
                inline = disposition.startsWith("inline") || contentId != null,
            )
            return
        }

        val charsetName = extractParam(ctHeader, "charset") ?: "utf-8"
        val charset = runCatching { Charset.forName(charsetName) }.getOrDefault(StandardCharsets.UTF_8)
        val text = String(decodedBytes, charset)
        when (mimeType) {
            "text/html" -> htmlParts += text
            "text/plain" -> plainParts += text
            else -> if (mimeType.startsWith("text/")) plainParts += text
        }
    }

    /**
     * Encodes an outgoing email into RFC 5322 / MIME bytes.
     * BCC recipients are NEVER included in message headers — only in [EncodedMessage.envelopeRecipients].
     */
    fun encodeMessage(
        fromAddress: String,
        fromName: String = "",
        to: String,
        cc: String = "",
        bcc: String = "",
        subject: String,
        body: String,
        inReplyTo: String = "",
        references: String = "",
        attachments: List<OutgoingAttachment> = emptyList(),
        maxRawAttachmentBytes: Long = 18L * 1024 * 1024,
        maxEncodedBytes: Long = 25L * 1024 * 1024,
    ): EncodedMessage {
        val toList = extractEmailAddresses(to)
        val ccList = extractEmailAddresses(cc)
        val bccList = extractEmailAddresses(bcc)
        val envelope = (toList + ccList + bccList).distinctBy { it.lowercase(Locale.US) }
        require(envelope.isNotEmpty()) { "Add at least one recipient" }

        val rawAttachTotal = attachments.sumOf { it.data.size.toLong() }
        require(rawAttachTotal <= maxRawAttachmentBytes) {
            "Attachments exceed the ${maxRawAttachmentBytes / (1024 * 1024)} MB limit"
        }

        val domain = fromAddress.substringAfter('@', "poste.local").ifBlank { "poste.local" }
        val messageId = "<${UUID.randomUUID()}@$domain>"
        val fromHeader = if (fromName.isNotBlank()) "${encodeHeaderWord(fromName)} <$fromAddress>" else fromAddress
        val sb = StringBuilder()
        sb.append("From: ").append(sanitizeHeader(fromHeader)).append("\r\n")
        if (to.isNotBlank()) sb.append("To: ").append(sanitizeHeader(to)).append("\r\n")
        if (cc.isNotBlank()) sb.append("Cc: ").append(sanitizeHeader(cc)).append("\r\n")
        // Intentionally NO Bcc header!
        sb.append("Subject: ").append(encodeHeaderWord(subject)).append("\r\n")
        sb.append("Date: ").append(DateTimeFormatter.RFC_1123_DATE_TIME.format(ZonedDateTime.now())).append("\r\n")
        sb.append("Message-ID: ").append(messageId).append("\r\n")
        if (inReplyTo.isNotBlank()) sb.append("In-Reply-To: ").append(sanitizeHeader(inReplyTo)).append("\r\n")
        if (references.isNotBlank()) sb.append("References: ").append(sanitizeHeader(references)).append("\r\n")
        sb.append("MIME-Version: 1.0\r\n")

        val normalizedBody = body.replace("\r\n", "\n").replace("\n", "\r\n")
        if (attachments.isEmpty()) {
            sb.append("Content-Type: text/plain; charset=\"utf-8\"\r\n")
            sb.append("Content-Transfer-Encoding: quoted-printable\r\n")
            sb.append("\r\n")
            sb.append(encodeQuotedPrintable(normalizedBody))
        } else {
            val boundary = "poste_${UUID.randomUUID().toString().replace("-", "")}"
            sb.append("Content-Type: multipart/mixed; boundary=\"").append(boundary).append("\"\r\n")
            sb.append("\r\n")
            sb.append("--").append(boundary).append("\r\n")
            sb.append("Content-Type: text/plain; charset=\"utf-8\"\r\n")
            sb.append("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
            sb.append(encodeQuotedPrintable(normalizedBody)).append("\r\n")
            val b64 = Base64.getMimeEncoder(76, "\r\n".toByteArray(StandardCharsets.US_ASCII))
            for (att in attachments) {
                val safeName = att.name.replace("\"", "'").replace("\r", "").replace("\n", "")
                sb.append("--").append(boundary).append("\r\n")
                sb.append("Content-Type: ").append(att.contentType.ifBlank { "application/octet-stream" })
                    .append("; name=\"").append(safeName).append("\"\r\n")
                sb.append("Content-Disposition: attachment; filename=\"").append(safeName).append("\"\r\n")
                sb.append("Content-Transfer-Encoding: base64\r\n\r\n")
                sb.append(b64.encodeToString(att.data)).append("\r\n")
            }
            sb.append("--").append(boundary).append("--\r\n")
        }

        val bytes = sb.toString().toByteArray(StandardCharsets.UTF_8)
        require(bytes.size <= maxEncodedBytes) {
            "Encoded message exceeds the ${maxEncodedBytes / (1024 * 1024)} MB limit"
        }
        return EncodedMessage(envelopeRecipients = envelope, rawBytes = bytes, messageId = messageId)
    }

    internal fun splitHeadersAndBody(raw: ByteArray): Pair<Map<String, String>, ByteArray> {
        var split = -1
        var sepLen = 0
        for (i in 0 until raw.size) {
            if (i + 3 < raw.size && raw[i] == 13.toByte() && raw[i + 1] == 10.toByte() && raw[i + 2] == 13.toByte() && raw[i + 3] == 10.toByte()) {
                split = i; sepLen = 4; break
            }
            if (i + 1 < raw.size && raw[i] == 10.toByte() && raw[i + 1] == 10.toByte()) {
                split = i; sepLen = 2; break
            }
        }
        if (split < 0) return emptyMap<String, String>() to raw
        val headerText = String(raw, 0, split, StandardCharsets.ISO_8859_1)
        val body = raw.copyOfRange(split + sepLen, raw.size)
        val headers = LinkedHashMap<String, String>()
        var lastKey: String? = null
        for (line in headerText.replace("\r\n", "\n").split('\n')) {
            if ((line.startsWith(" ") || line.startsWith("\t")) && lastKey != null) {
                headers[lastKey] = headers[lastKey].orEmpty() + " " + line.trim()
            } else {
                val colon = line.indexOf(':')
                if (colon > 0) {
                    val key = line.substring(0, colon).trim().lowercase(Locale.US)
                    val value = line.substring(colon + 1).trim()
                    headers[key] = value
                    lastKey = key
                }
            }
        }
        return headers to body
    }

    private fun splitMultipart(body: ByteArray, boundary: String): List<ByteArray> {
        val text = String(body, StandardCharsets.ISO_8859_1)
        val delimiter = "--$boundary"
        val parts = text.split(delimiter)
        if (parts.size <= 1) return emptyList()
        val out = mutableListOf<ByteArray>()
        for (i in 1 until parts.size) {
            val part = parts[i]
            if (part.startsWith("--")) break
            val cleaned = part.removePrefix("\r\n").removePrefix("\n").removeSuffix("\r\n").removeSuffix("\n")
            if (cleaned.isNotEmpty()) out += cleaned.toByteArray(StandardCharsets.ISO_8859_1)
        }
        return out
    }

    internal fun extractParam(header: String, name: String): String? {
        val pattern = Regex("(?i)(?:^|;)\\s*${Regex.escape(name)}\\s*=\\s*(?:\"([^\"]*)\"|([^;\\s]+))")
        val m = pattern.find(header) ?: return null
        return m.groupValues[1].ifEmpty { m.groupValues[2] }.trim()
    }

    fun decodeQuotedPrintable(input: ByteArray): ByteArray {
        val out = ByteArrayOutputStream(input.size)
        var i = 0
        while (i < input.size) {
            val b = input[i].toInt() and 0xFF
            if (b == '='.code) {
                if (i + 2 < input.size && input[i + 1] == '\r'.code.toByte() && input[i + 2] == '\n'.code.toByte()) {
                    i += 3; continue
                }
                if (i + 1 < input.size && input[i + 1] == '\n'.code.toByte()) {
                    i += 2; continue
                }
                if (i + 2 < input.size) {
                    val hi = hexDigit(input[i + 1].toInt() and 0xFF)
                    val lo = hexDigit(input[i + 2].toInt() and 0xFF)
                    if (hi >= 0 && lo >= 0) {
                        out.write((hi shl 4) or lo)
                        i += 3; continue
                    }
                }
            }
            out.write(b)
            i++
        }
        return out.toByteArray()
    }

    private fun encodeQuotedPrintable(text: String): String {
        val bytes = text.toByteArray(StandardCharsets.UTF_8)
        val sb = StringBuilder(bytes.size + 32)
        var lineLen = 0
        var i = 0
        while (i < bytes.size) {
            val b = bytes[i].toInt() and 0xFF
            if (b == '\r'.code && i + 1 < bytes.size && (bytes[i + 1].toInt() and 0xFF) == '\n'.code) {
                sb.append("\r\n")
                lineLen = 0
                i += 2
                continue
            }
            val token = if ((b in 33..60) || (b in 62..126) || b == 32 || b == 9) {
                b.toChar().toString()
            } else {
                "=%02X".format(Locale.US, b)
            }
            if (lineLen + token.length > 75) {
                sb.append("=\r\n")
                lineLen = 0
            }
            sb.append(token)
            lineLen += token.length
            i++
        }
        return sb.toString()
    }

    private fun encodeHeaderWord(value: String): String {
        val clean = sanitizeHeader(value)
        if (clean.all { it.code in 32..126 }) return clean
        val b64 = Base64.getEncoder().encodeToString(clean.toByteArray(StandardCharsets.UTF_8))
        return "=?UTF-8?B?$b64?="
    }

    private fun sanitizeHeader(value: String): String = value.replace("\r", " ").replace("\n", " ").trim()

    private fun hexDigit(c: Int): Int = when (c) {
        in '0'.code..'9'.code -> c - '0'.code
        in 'A'.code..'F'.code -> c - 'A'.code + 10
        in 'a'.code..'f'.code -> c - 'a'.code + 10
        else -> -1
    }

    private fun extensionFor(mime: String): String = when (mime) {
        "image/png" -> "png"
        "image/jpeg" -> "jpg"
        "image/webp" -> "webp"
        "application/pdf" -> "pdf"
        "text/plain" -> "txt"
        else -> "bin"
    }

    private val ENCODED_WORD = Regex("=\\?([^?]+)\\?([BbQq])\\?([^?]*)\\?=")
    private val ADJACENT_ENCODED_WORDS = Regex("(=\\?[^?]+\\?[BbQq]\\?[^?]*\\?=)\\s+(=\\?[^?]+\\?[BbQq]\\?[^?]*\\?=)")
}
