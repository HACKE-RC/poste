package dev.rc.poste.core.format

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Locale

enum class DateBucket(val label: String) {
    Today("Today"),
    Yesterday("Yesterday"),
    ThisWeek("This week"),
    Earlier("Earlier"),
}

data class SplitBody(
    val main: String,
    val quoted: String,
)

object MailFormat {
    private val time24 = DateTimeFormatter.ofPattern("HH:mm", Locale.getDefault())
    private val weekday = DateTimeFormatter.ofPattern("EEE", Locale.getDefault())
    private val dayMonth = DateTimeFormatter.ofPattern("d MMM", Locale.getDefault())
    private val dayMonthYear = DateTimeFormatter.ofPattern("d MMM yyyy", Locale.getDefault())
    private val fullDateTime = DateTimeFormatter.ofPattern("EEE, d MMM yyyy · HH:mm", Locale.getDefault())

    /** Compact list timestamp: 14:20 today, Yesterday, Mon (this week), 12 Oct, or 12 Oct 2025. */
    fun listTime(timestampMs: Long, nowMs: Long, zone: ZoneId = ZoneId.systemDefault()): String {
        val instant = Instant.ofEpochMilli(timestampMs).atZone(zone)
        val now = Instant.ofEpochMilli(nowMs).atZone(zone)
        val date = instant.toLocalDate()
        val today = now.toLocalDate()
        val days = ChronoUnit.DAYS.between(date, today)
        return when {
            days == 0L -> time24.format(instant)
            days == 1L -> "Yesterday"
            days in 2L..6L -> weekday.format(instant)
            date.year == today.year -> dayMonth.format(instant)
            else -> dayMonthYear.format(instant)
        }
    }

    /** Full unambiguous timestamp for message reader headers. */
    fun detailDateTime(timestampMs: Long, zone: ZoneId = ZoneId.systemDefault()): String =
        fullDateTime.format(Instant.ofEpochMilli(timestampMs).atZone(zone))

    /** Bucket a message date for grouped inbox blocks. */
    fun dateBucket(timestampMs: Long, nowMs: Long, zone: ZoneId = ZoneId.systemDefault()): DateBucket {
        val date: LocalDate = Instant.ofEpochMilli(timestampMs).atZone(zone).toLocalDate()
        val today: LocalDate = Instant.ofEpochMilli(nowMs).atZone(zone).toLocalDate()
        val days = ChronoUnit.DAYS.between(date, today)
        return when {
            days <= 0L -> DateBucket.Today
            days == 1L -> DateBucket.Yesterday
            days <= 6L -> DateBucket.ThisWeek
            else -> DateBucket.Earlier
        }
    }

    /** Relative sync freshness ("just now", "2 min ago", "1h ago"). */
    fun relativeAge(elapsedMs: Long): String {
        val seconds = (elapsedMs / 1000L).coerceAtLeast(0L)
        return when {
            seconds < 45 -> "just now"
            seconds < 3600 -> "${(seconds / 60).coerceAtLeast(1)} min ago"
            seconds < 86400 -> "${seconds / 3600}h ago"
            else -> "${seconds / 86400}d ago"
        }
    }

    /** Human-readable attachment sizes using tabular numbers. */
    fun fileSize(bytes: Long): String {
        if (bytes < 0) return "0 B"
        return when {
            bytes < 1024 -> "$bytes B"
            bytes < 1024 * 1024 -> "${(bytes / 1024.0).let { if (it < 10) "%.1f".format(Locale.US, it) else "${it.toLong()}" }} KB"
            else -> "%.1f MB".format(Locale.US, bytes / (1024.0 * 1024.0))
        }
    }

    /** Two-letter monogram for a sender avatar ("Mira Chen" -> "MC", "GitHub" -> "GH"). */
    fun initials(name: String, address: String = ""): String {
        val source = name.trim().ifEmpty { address.substringBefore('@').trim() }
        if (source.isEmpty()) return "?"
        val words = source.split(Regex("[\\s._-]+")).filter { it.isNotBlank() }
        return when {
            words.size >= 2 -> "${words.first().first()}${words.last().first()}".uppercase(Locale.getDefault())
            source.length >= 2 -> source.take(2).uppercase(Locale.getDefault())
            else -> source.uppercase(Locale.getDefault())
        }
    }

    /**
     * Masks an email address when Hide email addresses privacy mode is enabled,
     * preserving display names and structure without exposing the actual address.
     * Example: "mira@example.com" -> "m•••@e•••.com"
     */
    fun maskAddress(address: String): String {
        val trimmed = address.trim()
        val at = trimmed.indexOf('@')
        if (at <= 0 || at == trimmed.lastIndex) return trimmed
        val local = trimmed.substring(0, at)
        val domain = trimmed.substring(at + 1)
        val maskedLocal = if (local.length <= 1) "•" else "${local.first()}•••"
        val dot = domain.lastIndexOf('.')
        val maskedDomain = if (dot > 0 && dot < domain.lastIndex) {
            val host = domain.substring(0, dot)
            val tld = domain.substring(dot)
            "${host.first()}•••$tld"
        } else {
            "${domain.first()}•••"
        }
        return "$maskedLocal@$maskedDomain"
    }

    /** Masks all email addresses found inside a comma-separated recipient string or header line. */
    fun maskAddressesInText(text: String, hide: Boolean): String {
        if (!hide || !text.contains('@')) return text
        return EMAIL_REGEX.replace(text) { m -> maskAddress(m.value) }
    }

    /**
     * Splits an email body into main message text and trailing quoted history
     * ("On ..., X wrote:" or trailing ">" quote block) so the reader can collapse quotes cleanly.
     */
    fun splitQuotedHistory(body: String): SplitBody {
        val lines = body.replace("\r\n", "\n").lines()
        val cutIndex = findQuoteStart(lines)
        if (cutIndex < 0 || cutIndex >= lines.size) {
            return SplitBody(main = body.trimEnd(), quoted = "")
        }
        val main = lines.subList(0, cutIndex).joinToString("\n").trimEnd()
        val quoted = lines.subList(cutIndex, lines.size).joinToString("\n").trim()
        return if (main.isBlank()) SplitBody(body.trimEnd(), "") else SplitBody(main, quoted)
    }

    private fun findQuoteStart(lines: List<String>): Int {
        for (i in lines.indices) {
            val line = lines[i].trim()
            if (ON_WROTE_REGEX.matches(line)) {
                val hasFollowingQuote = (i + 1 until minOf(lines.size, i + 4)).any { lines[it].trimStart().startsWith(">") }
                if (hasFollowingQuote) return i
            }
            if (line == "-----Original Message-----" || line.startsWith("---------- Forwarded message")) {
                return i
            }
        }
        // Check for a trailing block of '>' quoted lines.
        var lastNonBlank = lines.lastIndex
        while (lastNonBlank >= 0 && lines[lastNonBlank].isBlank()) lastNonBlank--
        if (lastNonBlank >= 0 && lines[lastNonBlank].trimStart().startsWith(">")) {
            var start = lastNonBlank
            while (start > 0 && (lines[start - 1].trimStart().startsWith(">") || lines[start - 1].isBlank())) {
                start--
            }
            if (start > 0 && lines.subList(0, start).any { it.isNotBlank() }) {
                return start
            }
        }
        return -1
    }

    /** Build a clean Gmail-style preview snippet from plain text or raw snippet. */
    fun snippetFrom(body: String, maxChars: Int = 140): String {
        val main = splitQuotedHistory(body).main
        return cleanSnippet(main, maxChars)
    }

    /**
     * Strips raw HTML comments, MSO conditionals, `[image: ...]` placeholders, raw URLs,
     * zero-width preheader spacers, repeated ASCII dot-leaders/dividers, and "view in browser"
     * boilerplate so list previews read like clean prose (matching Gmail).
     */
    fun cleanSnippet(raw: String, maxChars: Int = 140): String {
        if (raw.isBlank()) return ""
        var s = raw
        // Strip zero-width & soft-hyphen preheader filler characters
        s = ZERO_WIDTH_REGEX.replace(s, "")
        // Strip HTML comments (including truncated unclosed comments at snippet tail) & MSO conditionals
        s = HTML_COMMENT_REGEX.replace(s, " ")
        s = UNCLOSED_COMMENT_REGEX.replace(s, " ")
        s = MSO_COND_MARKER_REGEX.replace(s, " ")
        // Strip stray inline HTML tags
        s = STRAY_TAG_REGEX.replace(s, " ")
        // Strip Gmail/plain-text image placeholders like `[image: Google]` or `[cid:...]`
        s = IMAGE_PLACEHOLDER_REGEX.replace(s, " ")
        // Strip raw URLs & bracketed/angle-bracketed links (`[https://...]`, `<https://...>`, `https://...`)
        s = RAW_URL_REGEX.replace(s, " ")
        // Strip repeated ASCII separator/dot-leader/table-box noise (`........`, `-------`, `+--+`, `+ + |`, `|||`)
        s = ASCII_BOX_REGEX.replace(s, " ")
        s = REPEATED_DECOR_REGEX.replace(s, " ")
        // Collapse all newlines and runs of spaces into single clean spaces
        s = s.replace(WHITESPACE_REGEX, " ").trim()
        // Strip common newsletter header boilerplate if substantive text follows
        val withoutBoilerplate = VIEW_IN_BROWSER_REGEX.replaceFirst(s, "").trim()
        if (withoutBoilerplate.length >= 20) s = withoutBoilerplate
        // Strip leading stray punctuation or empty brackets
        s = LEADING_PUNCT_REGEX.replaceFirst(s, "").trim()
        // Drop pure-punctuation remnants (e.g. leftover table borders with < 3 letters/digits)
        if (!isSubstantiveSnippet(s)) return ""
        return if (s.length <= maxChars) s else s.take(maxChars - 1).trimEnd() + "…"
    }

    /** True if [text] contains real prose (at least 3 letters/digits, not just ASCII box borders). */
    fun isSubstantiveSnippet(text: String): Boolean {
        var alnum = 0
        for (ch in text) {
            if (ch.isLetterOrDigit()) {
                alnum++
                if (alnum >= 3) return true
            }
        }
        return false
    }

    private val EMAIL_REGEX = Regex("[A-Za-z0-9._%+\\-]+@[A-Za-z0-9.\\-]+\\.[A-Za-z]{2,}")
    private val ON_WROTE_REGEX = Regex("^On .+wrote:$", RegexOption.IGNORE_CASE)
    private val ZERO_WIDTH_REGEX = Regex("[\\u200B-\\u200F\\u00AD\\u034F\\uFEFF\\u2060]+")
    private val HTML_COMMENT_REGEX = Regex("<!--[\\s\\S]*?-->")
    private val UNCLOSED_COMMENT_REGEX = Regex("<!-?.*$", RegexOption.DOT_MATCHES_ALL)
    private val MSO_COND_MARKER_REGEX = Regex("<!\\[[^\\]]*\\]>", RegexOption.IGNORE_CASE)
    private val STRAY_TAG_REGEX = Regex("</?[a-zA-Z][^>]{0,160}>")
    private val IMAGE_PLACEHOLDER_REGEX = Regex("\\[(?:image|cid|img):[^\\]]{0,80}\\]", RegexOption.IGNORE_CASE)
    private val RAW_URL_REGEX = Regex("[\\[<\\(]?https?://[^\\s\\]>\\)]+[\\]>\\)]?", RegexOption.IGNORE_CASE)
    private val ASCII_BOX_REGEX = Regex("(?:^|\\s)[+\\-|=]{2,}(?:\\s+[+\\-|=]+)*(?=\\s|$)|(?:^|\\s)[+|](?:\\s+[+|])+(?=\\s|$)")
    private val REPEATED_DECOR_REGEX = Regex("(?:[.\\-_=~•·|]{3,}|(?:^|\\s)\\*{3,}(?:\\s|$))")
    private val WHITESPACE_REGEX = Regex("\\s+")
    private val VIEW_IN_BROWSER_REGEX = Regex(
        "^(?:(?:can'?t see this email\\??\\s*)?(?:view|read|open)\\s+(?:this\\s+)?(?:email\\s+)?(?:in\\s+(?:your\\s+)?browser|online)[.!?|·•\\-\\s]*)+",
        RegexOption.IGNORE_CASE,
    )
    private val LEADING_PUNCT_REGEX = Regex("^[|+\\-–—•·:,;\\[\\]()\\s]+")
}
