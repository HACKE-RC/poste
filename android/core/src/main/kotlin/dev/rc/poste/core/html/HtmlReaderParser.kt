package dev.rc.poste.core.html

/**
 * Structured representation of an HTML email for Poste's native Compose Clean Reader
 * and snippet extraction.
 *
 * Handles real-world HTML email quirks cleanly:
 * - Decodes HTML entities (`&amp;`, numeric entities) in `<img src>` URLs
 * - Preserves declared `width`/`height` hints so small avatars/icons are NEVER stretched full-width
 * - Filters hidden preheaders (`display:none`, `visibility:hidden`, `opacity:0`, `font-size:0`, MSO blocks)
 * - Strips zero-width preheader filler (`&zwnj;`, `&shy;`, `\u200B-\u200F`, `\u034F`)
 * - Drops 1x1 tracking pixels and supports `cid:` + `data:image/` + `http(s):` images
 */
sealed interface ReaderBlock {
    data class Heading(val level: Int, val spans: List<InlineSpan>) : ReaderBlock
    data class Paragraph(val spans: List<InlineSpan>) : ReaderBlock
    data class Quote(val spans: List<InlineSpan>) : ReaderBlock
    data class ListItem(val bullet: String, val spans: List<InlineSpan>) : ReaderBlock
    data class Table(val headers: List<String>, val rows: List<List<String>>) : ReaderBlock
    data class Image(
        val src: String,
        val alt: String,
        val isCid: Boolean,
        val isDataUri: Boolean = false,
        val widthPx: Int? = null,
        val heightPx: Int? = null,
    ) : ReaderBlock
    data object Divider : ReaderBlock
}

data class InlineSpan(
    val text: String,
    val bold: Boolean = false,
    val italic: Boolean = false,
    val code: Boolean = false,
    val linkUrl: String? = null,
)

data class ParsedHtmlDocument(
    val blocks: List<ReaderBlock>,
    val remoteImageUrls: List<String>,
    val links: List<Pair<String, String>>,
)

object HtmlReaderParser {
    /**
     * Extracts the hidden email preheader (`display:none` / `max-height:0` preview block near the
     * top of an HTML email) when it contains clean prose — matching Gmail's clean list excerpts.
     */
    fun extractPreheader(html: String): String? {
        if (html.isBlank()) return null
        val head = if (html.length > 16_000) html.substring(0, 16_000) else html
        val bodyIdx = head.indexOf("<body", ignoreCase = true)
        val searchArea = if (bodyIdx >= 0) head.substring(bodyIdx) else head
        var i = 0
        var scanned = 0
        while (i < searchArea.length && scanned < 6_000) {
            val lt = searchArea.indexOf('<', i)
            if (lt < 0) break
            val gt = searchArea.indexOf('>', lt + 1)
            if (gt < 0) break
            scanned = gt
            val inside = searchArea.substring(lt + 1, gt)
            if (!inside.startsWith("/") && !inside.startsWith("!")) {
                val tagName = inside.trimStart().substringBefore(' ').substringBefore('/').substringBefore('\n').lowercase()
                if (tagName in PREHEADER_TAGS && isHiddenTag(inside)) {
                    val end = findMatchingClose(searchArea, tagName, gt + 1)
                    if (end > gt + 1) {
                        val rawInner = searchArea.substring(gt + 1, end.coerceAtMost(searchArea.length))
                        val cleaned = dev.rc.poste.core.format.MailFormat.cleanSnippet(stripTags(rawInner))
                        if (cleaned.length >= 16) return cleaned
                    }
                    i = end
                    continue
                }
            }
            i = gt + 1
        }
        return null
    }

    /**
     * Produces the cleanest Gmail-grade 1-line inbox excerpt from HTML + plain text:
     * 1. Hidden HTML preheader (when substantive prose)
     * 2. Clean plain text (when substantive — rejects ASCII table borders like `+ + | +--+`)
     * 3. Visible body text parsed from HTML (handles ASCII-table plain-text emails cleanly!)
     * 4. Cleaned fallback string.
     */
    fun extractBestSnippet(html: String, plainText: String, fallback: String = ""): String {
        extractPreheader(html)?.let { if (dev.rc.poste.core.format.MailFormat.isSubstantiveSnippet(it)) return it }
        val fromPlain = dev.rc.poste.core.format.MailFormat.snippetFrom(plainText)
        if (dev.rc.poste.core.format.MailFormat.isSubstantiveSnippet(fromPlain)) return fromPlain
        if (html.isNotBlank()) {
            val parsed = parse(html)
            val joined = buildString {
                for (block in parsed.blocks) {
                    val piece = when (block) {
                        is ReaderBlock.Heading -> block.spans.joinToString("") { it.text }
                        is ReaderBlock.Paragraph -> block.spans.joinToString("") { it.text }
                        is ReaderBlock.ListItem -> block.spans.joinToString("") { it.text }
                        is ReaderBlock.Quote -> block.spans.joinToString("") { it.text }
                        else -> ""
                    }.trim()
                    if (piece.isNotBlank()) {
                        if (isNotEmpty()) append(' ')
                        append(piece)
                        if (length >= 220) break
                    }
                }
            }
            val fromHtml = dev.rc.poste.core.format.MailFormat.cleanSnippet(joined)
            if (dev.rc.poste.core.format.MailFormat.isSubstantiveSnippet(fromHtml)) return fromHtml
        }
        return dev.rc.poste.core.format.MailFormat.cleanSnippet(fallback)
    }

    fun parse(html: String): ParsedHtmlDocument {
        if (html.isBlank()) return ParsedHtmlDocument(emptyList(), emptyList(), emptyList())
        // 1. Strip MSO conditionals, HTML comments, scripts, styles, head, noscript, hidden preheader nodes.
        var cleaned = MSO_CONDITIONAL_REGEX.replace(html, "")
        cleaned = COMMENT_REGEX.replace(cleaned, "")
        cleaned = STRIP_TAGS_REGEX.replace(cleaned, "")
        cleaned = stripHiddenElements(cleaned)

        val blocks = mutableListOf<ReaderBlock>()
        val remoteImages = mutableListOf<String>()
        val links = mutableListOf<Pair<String, String>>()

        // 2. Preserve true data tables as atomic blocks; unwrap HTML email layout tables so their
        //    headings, links, paragraphs, and images remain cleanly structured.
        val tables = mutableListOf<ReaderBlock.Table>()
        cleaned = unwrapOrExtractTables(cleaned, tables)

        // 3. Unwrap generic layout containers (<div>, <section>, <article>, <center>, <main>, <header>, <footer>)
        //    into explicit block boundaries so deeply nested <div>s never corrupt non-greedy matching!
        cleaned = CONTAINER_OPEN_REGEX.replace(cleaned, "\n<poste-break/>\n")
        cleaned = CONTAINER_CLOSE_REGEX.replace(cleaned, "\n<poste-break/>\n")

        // 4. Tokenize leaf block elements cleanly.
        val blockMatcher = BLOCK_REGEX.findAll(cleaned).toList()
        if (blockMatcher.isEmpty()) {
            emitParagraphWithImages(cleaned, blocks, remoteImages, links)
        } else {
            var cursor = 0
            for (m in blockMatcher) {
                if (m.range.first > cursor) {
                    emitParagraphWithImages(cleaned.substring(cursor, m.range.first), blocks, remoteImages, links)
                }
                val tag = (m.groupValues[1].ifEmpty { m.groupValues[4] }).lowercase()
                val attrs = if (m.groupValues[1].isNotEmpty()) m.groupValues[2] else m.groupValues[5]
                val inner = m.groupValues[3]
                when (tag) {
                    "poste-break" -> Unit // boundary separator only
                    "poste-table" -> {
                        val idx = attr(attrs, "data-idx")?.toIntOrNull()
                        if (idx != null && idx in tables.indices) blocks += tables[idx]
                    }
                    "h1", "h2", "h3", "h4" -> {
                        val spans = parseInline(inner, links)
                        if (spans.any { it.text.isNotBlank() }) {
                            blocks += ReaderBlock.Heading(tag.removePrefix("h").toInt(), spans)
                        }
                    }
                    "blockquote" -> {
                        val spans = parseInline(inner, links)
                        if (spans.any { it.text.isNotBlank() }) blocks += ReaderBlock.Quote(spans)
                    }
                    "ul", "ol" -> {
                        val ordered = tag == "ol"
                        var n = 1
                        LI_REGEX.findAll(inner).forEach { li ->
                            val spans = parseInline(li.groupValues[1], links)
                            if (spans.any { it.text.isNotBlank() }) {
                                blocks += ReaderBlock.ListItem(if (ordered) "${n++}." else "•", spans)
                            }
                        }
                    }
                    "hr" -> blocks += ReaderBlock.Divider
                    "img" -> emitImageBlock(attrs, blocks, remoteImages)
                    else -> emitParagraphWithImages(inner, blocks, remoteImages, links)
                }
                cursor = m.range.last + 1
            }
            if (cursor < cleaned.length) {
                emitParagraphWithImages(cleaned.substring(cursor), blocks, remoteImages, links)
            }
        }
        return ParsedHtmlDocument(blocks = blocks, remoteImageUrls = remoteImages.distinct(), links = links.distinct())
    }

    private fun emitParagraphWithImages(
        fragment: String,
        blocks: MutableList<ReaderBlock>,
        remoteImages: MutableList<String>,
        links: MutableList<Pair<String, String>>,
    ) {
        if (fragment.isBlank()) return
        var subCursor = 0
        IMG_REGEX.findAll(fragment).forEach { img ->
            val pre = fragment.substring(subCursor, img.range.first)
            val preSpans = parseInline(pre, links)
            if (preSpans.any { it.text.isNotBlank() }) blocks += ReaderBlock.Paragraph(preSpans)
            emitImageBlock(img.groupValues[1], blocks, remoteImages)
            subCursor = img.range.last + 1
        }
        val tail = fragment.substring(subCursor)
        val spans = parseInline(tail, links)
        if (spans.any { it.text.isNotBlank() }) blocks += ReaderBlock.Paragraph(spans)
    }

    private fun emitImageBlock(
        attrs: String,
        blocks: MutableList<ReaderBlock>,
        remoteImages: MutableList<String>,
    ) {
        val rawSrc = attr(attrs, "src").orEmpty().trim()
        val src = decodeEntities(rawSrc).trim()
        if (src.isEmpty()) return
        val alt = cleanZeroWidth(decodeEntities(attr(attrs, "alt").orEmpty())).trim()
        val style = attr(attrs, "style").orEmpty()
        val widthPx = parsePxDimension(attr(attrs, "width")) ?: parseCssPx(style, "width")
        val heightPx = parsePxDimension(attr(attrs, "height")) ?: parseCssPx(style, "height")

        // Skip 1x1-3x3 tracking pixels & hidden spacers.
        if ((widthPx != null && widthPx in 0..3) || (heightPx != null && heightPx in 0..3)) return
        if (isHiddenStyle(style)) return

        val isCid = src.startsWith("cid:", ignoreCase = true)
        val isData = src.startsWith("data:image/", ignoreCase = true)
        if (!isCid && !isData && (src.startsWith("http://", true) || src.startsWith("https://", true))) {
            remoteImages += src
        }
        if (isCid || isData || src.startsWith("http://", true) || src.startsWith("https://", true)) {
            blocks += ReaderBlock.Image(
                src = src,
                alt = alt,
                isCid = isCid,
                isDataUri = isData,
                widthPx = widthPx,
                heightPx = heightPx,
            )
        }
    }

    /** Removes elements styled with display:none, visibility:hidden, opacity:0, font-size:0, or hidden/aria-hidden. */
    private fun stripHiddenElements(html: String): String {
        val out = StringBuilder(html.length)
        var i = 0
        while (i < html.length) {
            if (html[i] == '<') {
                val close = html.indexOf('>', i + 1)
                if (close > i) {
                    val inside = html.substring(i + 1, close)
                    if (!inside.startsWith("/") && !inside.startsWith("!")) {
                        val tagName = inside.trimStart().substringBefore(' ').substringBefore('/').substringBefore('\n').lowercase()
                        val isSelfClosing = inside.trimEnd().endsWith("/") || tagName in VOID_TAGS
                        if (tagName.isNotEmpty() && isHiddenTag(inside)) {
                            if (isSelfClosing) {
                                i = close + 1
                                continue
                            }
                            val end = findMatchingClose(html, tagName, close + 1)
                            i = end
                            continue
                        }
                    }
                }
            }
            out.append(html[i])
            i++
        }
        return out.toString()
    }

    private fun findMatchingClose(html: String, tagName: String, startIndex: Int): Int {
        var depth = 1
        var i = startIndex
        val openPat = "<$tagName"
        val closePat = "</$tagName"
        while (i < html.length && depth > 0) {
            val lt = html.indexOf('<', i)
            if (lt < 0) return html.length
            val gt = html.indexOf('>', lt + 1)
            if (gt < 0) return html.length
            if (html.regionMatches(lt, closePat, 0, closePat.length, ignoreCase = true)) {
                val after = html.getOrNull(lt + closePat.length)
                if (after == '>' || after == ' ' || after == '\t' || after == '\n') {
                    depth--
                    if (depth == 0) return gt + 1
                }
            } else if (html.regionMatches(lt, openPat, 0, openPat.length, ignoreCase = true)) {
                val after = html.getOrNull(lt + openPat.length)
                if (after == '>' || after == ' ' || after == '\t' || after == '\n' || after == '/') {
                    if (!html.substring(lt, gt).trimEnd().endsWith("/")) depth++
                }
            }
            i = gt + 1
        }
        return i
    }

    private fun isHiddenTag(tagInside: String): Boolean {
        val lower = tagInside.lowercase()
        if (Regex("""\bhidden(?:\s*=|\s|$)""").containsMatchIn(lower)) return true
        if (Regex("""aria-hidden\s*=\s*["']?true""").containsMatchIn(lower)) return true
        val style = attr(tagInside, "style") ?: return false
        return isHiddenStyle(style)
    }

    private fun isHiddenStyle(style: String): Boolean {
        if (style.isBlank()) return false
        val compact = style.lowercase().replace(" ", "").replace("\t", "")
        return compact.contains("display:none") ||
            compact.contains("visibility:hidden") ||
            compact.contains("mso-hide:all") ||
            compact.contains("opacity:0;") || compact.endsWith("opacity:0") ||
            compact.contains("max-height:0") ||
            compact.contains("font-size:0px") || compact.contains("font-size:0;")
    }

    private fun parsePxDimension(raw: String?): Int? {
        if (raw.isNullOrBlank()) return null
        val cleaned = raw.trim().lowercase()
        if (cleaned.endsWith("%")) return null
        return cleaned.removeSuffix("px").trim().toFloatOrNull()?.toInt()
    }

    private fun parseCssPx(style: String, prop: String): Int? {
        if (style.isBlank()) return null
        val regex = Regex("""(?i)(?:^|[;\s])$prop\s*:\s*(\d+(?:\.\d+)?)\s*px""")
        return regex.find(style)?.groupValues?.get(1)?.toFloatOrNull()?.toInt()
    }

    private fun unwrapOrExtractTables(html: String, tablesOut: MutableList<ReaderBlock.Table>): String {
        var current = html
        // Iteratively handle innermost <table>...</table> blocks first.
        repeat(10) {
            var changed = false
            current = INNERMOST_TABLE_REGEX.replace(current) { match ->
                changed = true
                val tableHtml = match.value
                val isLayoutTable = tableHtml.contains("<img", ignoreCase = true) ||
                    tableHtml.contains("<h1", ignoreCase = true) ||
                    tableHtml.contains("<h2", ignoreCase = true) ||
                    tableHtml.contains("<p", ignoreCase = true) ||
                    tableHtml.contains("<div", ignoreCase = true) ||
                    tableHtml.contains("presentation", ignoreCase = true)
                val parsed = if (!isLayoutTable) parseTable(tableHtml) else null
                val looksLikeDataTable = parsed != null &&
                    (parsed.headers.size >= 2 || (parsed.rows.size >= 2 && parsed.rows.all { it.size in 2..5 && it.all { c -> c.length <= 80 } }))
                if (looksLikeDataTable) {
                    val idx = tablesOut.size
                    tablesOut += parsed
                    "\n<poste-table data-idx=\"$idx\"></poste-table>\n"
                } else {
                    tableHtml
                        .replace(Regex("(?is)</?table\\b[^>]*>"), "\n<poste-break/>\n")
                        .replace(Regex("(?is)</?(?:tbody|thead|tfoot|colgroup|col)\\b[^>]*>"), "")
                        .replace(Regex("(?is)</?tr\\b[^>]*>"), "\n<poste-break/>\n")
                        .replace(Regex("(?is)</?t[dh]\\b[^>]*>"), " ")
                }
            }
            if (!changed) return current
        }
        return current
    }

    private fun parseTable(tableHtml: String): ReaderBlock.Table? {
        val headers = mutableListOf<String>()
        val rows = mutableListOf<List<String>>()
        TR_REGEX.findAll(tableHtml).forEach { tr ->
            val rowHtml = tr.groupValues[1]
            val thCells = TH_REGEX.findAll(rowHtml).map { stripTags(it.groupValues[1]).trim() }.toList()
            val tdCells = TD_REGEX.findAll(rowHtml).map { stripTags(it.groupValues[1]).trim() }.toList()
            when {
                thCells.isNotEmpty() && headers.isEmpty() -> headers += thCells
                tdCells.isNotEmpty() -> rows += tdCells
            }
        }
        if (headers.isEmpty() && rows.isEmpty()) return null
        return ReaderBlock.Table(headers, rows)
    }

    private fun parseInline(fragment: String, linksOut: MutableList<Pair<String, String>>): List<InlineSpan> {
        val normalized = BR_REGEX.replace(fragment, "\n")
        val out = mutableListOf<InlineSpan>()
        var bold = 0
        var italic = 0
        var code = 0
        val linkStack = ArrayDeque<String>()
        val linkTextBuf = StringBuilder()

        var i = 0
        val textBuf = StringBuilder()
        fun flush() {
            if (textBuf.isEmpty()) return
            val decoded = collapseSpaces(cleanZeroWidth(decodeEntities(textBuf.toString())))
            textBuf.clear()
            if (decoded.isEmpty()) return
            val activeLink = linkStack.lastOrNull()
            if (activeLink != null) linkTextBuf.append(decoded)
            out += InlineSpan(
                text = decoded,
                bold = bold > 0,
                italic = italic > 0,
                code = code > 0,
                linkUrl = activeLink,
            )
        }

        while (i < normalized.length) {
            if (normalized[i] == '<') {
                val close = normalized.indexOf('>', i + 1)
                if (close > i) {
                    flush()
                    val rawTag = normalized.substring(i + 1, close).trim()
                    val closing = rawTag.startsWith("/")
                    val tagName = rawTag.removePrefix("/").substringBefore(' ').substringBefore('/').lowercase()
                    when (tagName) {
                        "strong", "b" -> bold = if (closing) (bold - 1).coerceAtLeast(0) else bold + 1
                        "em", "i" -> italic = if (closing) (italic - 1).coerceAtLeast(0) else italic + 1
                        "code", "tt" -> code = if (closing) (code - 1).coerceAtLeast(0) else code + 1
                        "a" -> if (closing) {
                            val href = linkStack.removeLastOrNull()
                            val label = linkTextBuf.toString().trim()
                            linkTextBuf.clear()
                            if (!href.isNullOrBlank()) linksOut += (label.ifBlank { href } to href)
                        } else {
                            val href = attr(rawTag, "href")?.let { decodeEntities(it) }?.trim()
                            if (!href.isNullOrBlank() && !href.startsWith("javascript:", true)) {
                                linkStack.addLast(href)
                                linkTextBuf.clear()
                            }
                        }
                    }
                    i = close + 1
                    continue
                }
            }
            textBuf.append(normalized[i])
            i++
        }
        flush()
        if (out.isNotEmpty()) {
            out[0] = out[0].copy(text = out[0].text.trimStart())
            out[out.lastIndex] = out[out.lastIndex].copy(text = out[out.lastIndex].text.trimEnd())
        }
        return out.filter { it.text.isNotEmpty() }
    }

    private fun stripTags(s: String): String =
        collapseSpaces(cleanZeroWidth(decodeEntities(ANY_TAG.replace(BR_REGEX.replace(s, " "), ""))))

    private fun cleanZeroWidth(s: String): String {
        val sb = StringBuilder(s.length)
        for (ch in s) {
            when (ch) {
                '\u200B', '\u200C', '\u200D', '\u200E', '\u200F',
                '\u00AD', '\u034F', '\uFEFF', '\u2060' -> Unit
                '\u00A0' -> sb.append(' ')
                else -> sb.append(ch)
            }
        }
        return sb.toString()
    }

    private fun collapseSpaces(s: String): String {
        val sb = StringBuilder(s.length)
        var lastWasSpace = false
        var consecutiveNewlines = 0
        for (ch in s) {
            when {
                ch == '\n' -> {
                    if (consecutiveNewlines < 2) sb.append('\n')
                    consecutiveNewlines++
                    lastWasSpace = true
                }
                ch == ' ' || ch == '\t' || ch == '\r' -> {
                    if (!lastWasSpace) sb.append(' ')
                    lastWasSpace = true
                }
                else -> {
                    sb.append(ch)
                    lastWasSpace = false
                    consecutiveNewlines = 0
                }
            }
        }
        return sb.toString()
    }

    private fun attr(attrs: String, name: String): String? {
        val regex = Regex("(?i)\\b${Regex.escape(name)}\\s*=\\s*(?:\"([^\"]*)\"|'([^']*)'|([^\\s\"'>]+))")
        val m = regex.find(attrs) ?: return null
        return m.groupValues[1].ifEmpty { m.groupValues[2].ifEmpty { m.groupValues[3] } }
    }

    fun decodeEntities(text: String): String {
        if (!text.contains('&')) return text
        return ENTITY_REGEX.replace(text) { m ->
            val body = m.groupValues[1]
            when {
                body.startsWith("#x", true) -> body.substring(2).toIntOrNull(16)?.let { String(Character.toChars(it)) } ?: m.value
                body.startsWith("#") -> body.substring(1).toIntOrNull()?.let { String(Character.toChars(it)) } ?: m.value
                else -> when (body.lowercase()) {
                    "amp" -> "&"
                    "lt" -> "<"
                    "gt" -> ">"
                    "quot" -> "\""
                    "apos", "#39" -> "'"
                    "nbsp" -> " "
                    "zwnj", "zwj", "shy" -> ""
                    "mdash" -> "—"
                    "ndash" -> "–"
                    "rsquo" -> "’"
                    "lsquo" -> "‘"
                    "rdquo" -> "”"
                    "ldquo" -> "“"
                    "hellip" -> "…"
                    "middot" -> "·"
                    "bull" -> "•"
                    "copy" -> "©"
                    "reg" -> "®"
                    "trade" -> "™"
                    else -> m.value
                }
            }
        }
    }

    private val PREHEADER_TAGS = setOf("div", "span", "p", "td")
    private val VOID_TAGS = setOf("img", "br", "hr", "meta", "link", "input", "col", "area", "base", "embed", "source", "wbr")
    private val MSO_CONDITIONAL_REGEX = Regex("""(?is)<!--\[if\s+[^]]*mso[^]]*\]>[\s\S]*?<!\[endif\]-->""")
    private val COMMENT_REGEX = Regex("<!--[\\s\\S]*?-->")
    private val STRIP_TAGS_REGEX = Regex("(?is)<(script|style|head|noscript|title)\\b[^>]*>[\\s\\S]*?</\\1>")
    private val INNERMOST_TABLE_REGEX = Regex("(?is)<table\\b[^>]*>(?:(?!</?table\\b)[\\s\\S])*?</table>")
    private val CONTAINER_OPEN_REGEX = Regex("(?is)<(?:div|section|article|main|header|footer|center|nav|aside)\\b[^>]*>")
    private val CONTAINER_CLOSE_REGEX = Regex("(?is)</(?:div|section|article|main|header|footer|center|nav|aside)>")
    private val TR_REGEX = Regex("(?is)<tr\\b[^>]*>([\\s\\S]*?)</tr>")
    private val TH_REGEX = Regex("(?is)<th\\b[^>]*>([\\s\\S]*?)</th>")
    private val TD_REGEX = Regex("(?is)<td\\b[^>]*>([\\s\\S]*?)</td>")
    private val LI_REGEX = Regex("(?is)<li\\b[^>]*>([\\s\\S]*?)</li>")
    private val IMG_REGEX = Regex("(?is)<img\\b([^>]*)/?>")
    private val BR_REGEX = Regex("(?is)<br\\s*/?>")
    private val ANY_TAG = Regex("<[^>]+>")
    private val ENTITY_REGEX = Regex("&([#A-Za-z0-9]+);")
    private val BLOCK_REGEX = Regex(
        "(?is)<(poste-table|h1|h2|h3|h4|blockquote|ul|ol|p)\\b([^>]*)>([\\s\\S]*?)</\\1>|<(hr|img|poste-break)\\b([^>]*)/?>",
    )
}
