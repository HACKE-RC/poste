package dev.rc.poste.core.search

import dev.rc.poste.core.model.MessageSummary

data class ParsedQuery(
    val raw: String,
    val terms: List<String> = emptyList(),
    val excludedTerms: List<String> = emptyList(),
    val from: List<String> = emptyList(),
    val to: List<String> = emptyList(),
    val subject: List<String> = emptyList(),
    val body: List<String> = emptyList(),
    val unreadOnly: Boolean? = null,
    val starredOnly: Boolean = false,
    val hasAttachment: Boolean = false,
) {
    val isEmpty: Boolean
        get() = terms.isEmpty() && excludedTerms.isEmpty() && from.isEmpty() && to.isEmpty() &&
            subject.isEmpty() && body.isEmpty() && unreadOnly == null && !starredOnly && !hasAttachment

    /** Positive terms to highlight in subject, sender, and excerpts. */
    val highlightTerms: List<String>
        get() = (terms + from + subject + body).filter { it.isNotBlank() }.distinctBy { it.lowercase() }
}

data class SearchHit(
    val message: MessageSummary,
    val excerpt: String? = null,
    val excerptSource: String? = null,
)

object SearchEngine {
    /** Parses Poste search syntax including quoted phrases, negation, and operators. */
    fun parse(raw: String): ParsedQuery {
        val tokens = tokenize(raw)
        val terms = mutableListOf<String>()
        val excluded = mutableListOf<String>()
        val from = mutableListOf<String>()
        val to = mutableListOf<String>()
        val subject = mutableListOf<String>()
        val body = mutableListOf<String>()
        var unreadOnly: Boolean? = null
        var starredOnly = false
        var hasAttachment = false

        for (token in tokens) {
            if (token.isBlank()) continue
            val negated = token.startsWith("-") && token.length > 1
            val clean = if (negated) token.substring(1) else token
            val colon = clean.indexOf(':')
            if (colon > 0 && colon < clean.lastIndex) {
                val key = clean.substring(0, colon).lowercase()
                val value = stripQuotes(clean.substring(colon + 1))
                when (key) {
                    "from" -> if (value.isNotBlank()) from += value
                    "to" -> if (value.isNotBlank()) to += value
                    "subject" -> if (value.isNotBlank()) subject += value
                    "body" -> if (value.isNotBlank()) body += value
                    "is" -> when (value.lowercase()) {
                        "unread" -> unreadOnly = !negated
                        "read" -> unreadOnly = negated
                        "starred" -> starredOnly = !negated
                    }
                    "has" -> if (value.equals("attachment", ignoreCase = true) || value.equals("attachments", ignoreCase = true)) {
                        hasAttachment = !negated
                    }
                    else -> {
                        val literal = stripQuotes(clean)
                        if (negated) excluded += literal else terms += literal
                    }
                }
            } else {
                val literal = stripQuotes(clean)
                if (literal.isNotBlank()) {
                    if (negated) excluded += literal else terms += literal
                }
            }
        }
        return ParsedQuery(
            raw = raw.trim(),
            terms = terms,
            excludedTerms = excluded,
            from = from,
            to = to,
            subject = subject,
            body = body,
            unreadOnly = unreadOnly,
            starredOnly = starredOnly,
            hasAttachment = hasAttachment,
        )
    }

    /** Matches a cached message + optional body text against [query], returning an excerpt when matched in body. */
    fun match(message: MessageSummary, bodyText: String?, query: ParsedQuery): SearchHit? {
        if (query.isEmpty) return SearchHit(message)
        if (query.unreadOnly != null && message.unread != query.unreadOnly) return null
        if (query.starredOnly && !message.starred) return null
        if (query.hasAttachment && !message.hasAttachments) return null

        val fromHay = "${message.fromName} ${message.fromAddress}".lowercase()
        val toHay = "${message.to} ${message.cc}".lowercase()
        val subjHay = message.subject.lowercase()
        val bodyHay = (bodyText ?: message.snippet).lowercase()
        val attachHay = (message.attachmentPreviewName ?: "").lowercase()
        val allHay = "$fromHay\n$toHay\n$subjHay\n$bodyHay\n$attachHay"

        if (query.from.any { !fromHay.contains(it.lowercase()) }) return null
        if (query.to.any { !toHay.contains(it.lowercase()) }) return null
        if (query.subject.any { !subjHay.contains(it.lowercase()) }) return null
        if (query.body.any { !bodyHay.contains(it.lowercase()) }) return null
        if (query.excludedTerms.any { allHay.contains(it.lowercase()) }) return null
        if (query.terms.any { !allHay.contains(it.lowercase()) }) return null

        // Build excerpt only when a term matched in body or attachment rather than already visible in sender/subject.
        val bodyNeedles = (query.body + query.terms).filter { it.isNotBlank() }
        val alreadyExplained = bodyNeedles.isNotEmpty() && bodyNeedles.all { n ->
            val low = n.lowercase()
            subjHay.contains(low) || fromHay.contains(low)
        }
        if (!alreadyExplained && bodyNeedles.isNotEmpty()) {
            val cleanedBody = dev.rc.poste.core.format.MailFormat.cleanSnippet(bodyText ?: message.snippet, maxChars = 8_000)
            for (needle in bodyNeedles) {
                val idx = cleanedBody.indexOf(needle, ignoreCase = true)
                if (idx >= 0) {
                    return SearchHit(message, excerpt = buildExcerpt(cleanedBody, idx, needle.length), excerptSource = "body")
                }
                if (attachHay.contains(needle.lowercase())) {
                    return SearchHit(message, excerpt = message.attachmentPreviewName, excerptSource = "attachment")
                }
            }
        }
        return SearchHit(message)
    }

    private fun buildExcerpt(cleaned: String, matchStart: Int, matchLen: Int): String {
        val start = (matchStart - 36).coerceAtLeast(0)
        val end = (matchStart + matchLen + 72).coerceAtMost(cleaned.length)
        val prefix = if (start > 0) "…" else ""
        val suffix = if (end < cleaned.length) "…" else ""
        return prefix + cleaned.substring(start.coerceAtMost(cleaned.length), end.coerceAtMost(cleaned.length)).trim() + suffix
    }

    private fun tokenize(input: String): List<String> {
        val out = mutableListOf<String>()
        val cur = StringBuilder()
        var inQuotes = false
        for (ch in input) {
            when {
                ch == '"' -> {
                    inQuotes = !inQuotes
                    cur.append(ch)
                }
                ch.isWhitespace() && !inQuotes -> {
                    if (cur.isNotEmpty()) {
                        out += cur.toString()
                        cur.clear()
                    }
                }
                else -> cur.append(ch)
            }
        }
        if (cur.isNotEmpty()) out += cur.toString()
        return out
    }

    private fun stripQuotes(s: String): String =
        if (s.length >= 2 && s.startsWith("\"") && s.endsWith("\"")) s.substring(1, s.length - 1) else s
}
