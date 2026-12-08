package dev.rc.poste.core.html

/** Palette colors passed from the active Poste theme into the HTML email document builder. */
data class HtmlThemeColors(
    val surfaceHex: String,
    val codeBgHex: String,
    val textPrimaryHex: String,
    val textSecondaryHex: String,
    val accentHex: String,
    val linkHex: String,
    val separatorHex: String,
)

/** Classification of an email's HTML structure so we style each kind appropriately. */
enum class HtmlStyleKind {
    /** Clean personal/prose HTML: render natively on Poste's exact dark card surface. */
    ProseDarkNative,
    /** Author already ships `@media (prefers-color-scheme: dark)`: let their dark CSS run. */
    AuthorDarkAware,
    /** Branded/designed light-canvas email: Chromium Algorithmic Darkening (or 1-tap Light canvas). */
    DesignedLight,
}

data class PreparedEmailHtml(
    val html: String,
    val kind: HtmlStyleKind,
    val allowAlgorithmicDarkening: Boolean,
    val useLightPaperCanvas: Boolean,
    val remoteImageUrls: List<String>,
)

/**
 * Prepares untrusted email HTML for safe, responsive, crisp WebView rendering on Android phones.
 *
 * Key guarantees:
 * - Zero untrusted scripts, iframes, objects, forms, refresh redirects, or inline event handlers.
 * - Strict Content-Security-Policy (tightened when remote images are blocked).
 * - Proper mobile viewport + fluid outer containers (clamps desktop >=480px fixed widths to 100%)
 *   so 600px newsletters fit cleanly on 360-420dp phones without horizontal overflow or ant-text.
 * - Exact image proportions: small avatars/icons keep their declared dimensions & circular masks;
 *   large hero banners scale proportionally (`max-width: 100%`) without vertical distortion.
 * - Smart dark-mode integration: prose emails match Poste's exact card palette; author-dark emails
 *   run their own dark rules; branded light emails use Chromium Algorithmic Darkening with a 1-tap
 *   light paper toggle.
 */
object HtmlEmailDocument {
    private const val MAX_INPUT_CHARS = 2 * 1024 * 1024

    fun classify(rawHtml: String): HtmlStyleKind {
        val sample = if (rawHtml.length > 120_000) rawHtml.substring(0, 120_000) else rawHtml
        if (DARK_MEDIA_REGEX.containsMatchIn(sample) || META_COLOR_SCHEME_DARK_REGEX.containsMatchIn(sample)) {
            return HtmlStyleKind.AuthorDarkAware
        }
        val hasExplicitBg = BG_COLOR_ATTR_REGEX.containsMatchIn(sample) ||
            EXPLICIT_CSS_BG_REGEX.containsMatchIn(sample)
        val hasDesignedTable = STYLED_TABLE_REGEX.containsMatchIn(sample)
        val styleBlocks = STYLE_TAG_REGEX.findAll(sample).sumOf { it.groupValues[1].count { ch -> ch == '{' } }
        val hasCardStyling = CARD_STYLE_REGEX.containsMatchIn(sample)
        return if (hasExplicitBg || hasDesignedTable || styleBlocks >= 3 || hasCardStyling) {
            HtmlStyleKind.DesignedLight
        } else {
            HtmlStyleKind.ProseDarkNative
        }
    }

    fun prepare(
        rawHtml: String,
        theme: HtmlThemeColors,
        allowRemoteImages: Boolean,
        forceLightCanvas: Boolean = false,
        cidDataUris: Map<String, String> = emptyMap(),
    ): PreparedEmailHtml {
        val clipped = if (rawHtml.length > MAX_INPUT_CHARS) rawHtml.substring(0, MAX_INPUT_CHARS) else rawHtml
        val kind = classify(clipped)
        val useLightPaper = forceLightCanvas && kind != HtmlStyleKind.ProseDarkNative
        val allowDarkening = !forceLightCanvas && kind == HtmlStyleKind.DesignedLight

        val remoteUrls = LinkedHashSet<String>()
        var doc = clipped

        // 1. Strip Outlook MSO conditional blocks, unwrap non-MSO conditionals, strip HTML comments.
        doc = MSO_CONDITIONAL_REGEX.replace(doc, "")
        doc = NON_MSO_OPEN_REGEX.replace(doc, "")
        doc = NON_MSO_CLOSE_REGEX.replace(doc, "")

        // 2. Strip active / dangerous tags completely.
        doc = DANGEROUS_BLOCK_REGEX.replace(doc, "")
        doc = DANGEROUS_VOID_REGEX.replace(doc, "")
        doc = FORM_WRAPPER_REGEX.replace(doc, "")
        doc = META_UNSAFE_REGEX.replace(doc, "")
        // When Chromium Algorithmic Darkening should darken a light-only newsletter (e.g. Beehiiv/Substack/EWOR),
        // strip author `color-scheme: light` declarations that would otherwise force Chromium to keep a blinding white sheet.
        if (allowDarkening) {
            doc = META_COLOR_SCHEME_REGEX.replace(doc, "")
            doc = CSS_COLOR_SCHEME_REGEX.replace(doc, "")
        }
        // Neutralize only sticky/fixed overlays so untrusted mail can't cover Poste's bars,
        // while keeping relative/absolute layout intact inside cards (e.g. LinkedIn / badges).
        doc = FIXED_POSITION_CSS_REGEX.replace(doc, "position:static")

        // 3. Strip inline JS event handlers (onclick=..., onerror=...) and javascript: URLs.
        doc = INLINE_EVENT_REGEX.replace(doc, "")
        doc = JS_URI_REGEX.replace(doc, "$1=\"#\"")

        // 4. Normalize <img> tags: decode &amp; in src, inline cid:, record remote URLs,
        //    remove rigid height attribute on wide banners (>300px) so max-width:100% never squishes them,
        //    while keeping exact width/height on small avatars & icons so circular masks stay round.
        doc = IMG_TAG_REGEX.replace(doc) { match ->
            normalizeImgTag(match.value, cidDataUris, remoteUrls)
        }

        // 5. Make rigid desktop-only outer widths (>= 480px) fluid so 600px newsletters fit mobile cleanly.
        doc = WIDE_HTML_WIDTH_REGEX.replace(doc) { match ->
            val tag = match.groupValues[1]
            val attrs = match.groupValues[2]
            val fixedW = match.groupValues[3].toIntOrNull() ?: return@replace match.value
            if (fixedW < 480) return@replace match.value
            val updatedAttrs = attrs.replace(WIDTH_ATTR_REGEX, "width=\"100%\"")
            val hasStyle = STYLE_ATTR_PRESENT_REGEX.containsMatchIn(updatedAttrs)
            if (hasStyle) {
                "<$tag$updatedAttrs>".replaceFirst(
                    STYLE_ATTR_CAPTURE_REGEX,
                    "style=\"max-width:${fixedW}px;width:100%;$1\"",
                )
            } else {
                "<$tag$updatedAttrs style=\"max-width:${fixedW}px;width:100%\">"
            }
        }
        doc = LARGE_MIN_WIDTH_CSS_REGEX.replace(doc, "min-width:0")
        doc = LARGE_FIXED_WIDTH_CSS_REGEX.replace(doc) { m ->
            val px = m.groupValues[2].toIntOrNull() ?: return@replace m.value
            if (px >= 480) "${m.groupValues[1]}max-width:100%;width:100%" else m.value
        }

        // 6. Build CSP + viewport + theme-appropriate CSS injection.
        val csp = buildString {
            append("default-src 'none'; ")
            append("script-src 'none'; ")
            append("style-src 'unsafe-inline'; ")
            append(if (allowRemoteImages) "img-src https: http: data: cid:; " else "img-src data: cid:; ")
            append("font-src 'none'; connect-src 'none'; frame-src 'none'; ")
            append("object-src 'none'; base-uri 'none'; form-action 'none';")
        }
        val colorSchemeMeta = when {
            useLightPaper -> """<meta name="color-scheme" content="light">"""
            kind == HtmlStyleKind.ProseDarkNative -> """<meta name="color-scheme" content="dark">"""
            kind == HtmlStyleKind.AuthorDarkAware -> """<meta name="color-scheme" content="dark light">"""
            else -> "" // Leave unset for DesignedLight so Chromium Algorithmic Darkening activates cleanly
        }
        val headInjection = buildString {
            append("""<meta charset="utf-8">""")
            append("""<meta http-equiv="Content-Security-Policy" content="$csp">""")
            append("""<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=3.0, user-scalable=yes">""")
            append(colorSchemeMeta)
            append("<style id=\"poste-base\">")
            append(buildBaseCss(kind, theme, useLightPaper))
            append("</style>")
        }
        val tailCss = "<style id=\"poste-guard\">${buildGuardCss(kind, theme, useLightPaper)}</style>"

        val wrapped = wrapDocument(doc, headInjection, tailCss)
        return PreparedEmailHtml(
            html = wrapped,
            kind = kind,
            allowAlgorithmicDarkening = allowDarkening,
            useLightPaperCanvas = useLightPaper,
            remoteImageUrls = remoteUrls.toList(),
        )
    }

    private fun normalizeImgTag(
        tag: String,
        cidDataUris: Map<String, String>,
        remoteUrlsOut: MutableSet<String>,
    ): String {
        var result = tag
        val srcMatch = SRC_ATTR_REGEX.find(result)
        if (srcMatch != null) {
            val rawSrc = srcMatch.groupValues[1].ifEmpty { srcMatch.groupValues[2].ifEmpty { srcMatch.groupValues[3] } }
            val decoded = HtmlReaderParser.decodeEntities(rawSrc).trim()
            if (decoded.startsWith("cid:", ignoreCase = true)) {
                val cid = decoded.substring(4).trim().trim('<', '>')
                val dataUri = cidDataUris.entries.firstOrNull { it.key.equals(cid, ignoreCase = true) }?.value
                if (dataUri != null) {
                    result = result.replaceRange(srcMatch.range, "src=\"$dataUri\"")
                }
            } else if (decoded.startsWith("https://", true) || decoded.startsWith("http://", true)) {
                remoteUrlsOut += decoded
                if (decoded != rawSrc) {
                    val escaped = decoded.replace("\"", "&quot;")
                    result = result.replaceRange(srcMatch.range, "src=\"$escaped\"")
                }
            }
        }
        // Only strip rigid HTML height attribute on large banners (>300px wide) so max-width:100%
        // scales them cleanly without squishing, while preserving small square/round profile pictures.
        val wAttr = IMG_WIDTH_ATTR_REGEX.find(result)?.groupValues?.get(1)?.toIntOrNull()
        val hasCircularMask = result.contains("border-radius", ignoreCase = true) ||
            result.contains("object-fit", ignoreCase = true)
        if (wAttr != null && wAttr > 300 && !hasCircularMask) {
            result = IMG_HEIGHT_ATTR_REGEX.replace(result, "")
        }
        return result
    }

    private fun buildBaseCss(kind: HtmlStyleKind, theme: HtmlThemeColors, useLightPaper: Boolean): String = buildString {
        append("html{-webkit-text-size-adjust:100%;text-size-adjust:100%;}")
        append("*,*::before,*::after{box-sizing:border-box;}")
        append("html,body{margin:0;padding:0;max-width:100%;overflow-x:auto;}")
        when {
            kind == HtmlStyleKind.ProseDarkNative -> {
                append("html,body{background-color:${theme.surfaceHex};color:${theme.textPrimaryHex};")
                append("font-family:-apple-system,'Google Sans','Roboto',system-ui,sans-serif;")
                append("font-size:15.5px;line-height:1.58;padding:16px;overflow-wrap:break-word;word-wrap:break-word;}")
                append("p{margin:0 0 12px 0;}p:last-child{margin-bottom:0;}")
                append("a{color:${theme.linkHex};text-decoration:underline;text-underline-offset:2px;}")
                append("blockquote{margin:12px 0;padding:2px 0 2px 14px;border-left:3px solid ${theme.accentHex};color:${theme.textSecondaryHex};}")
                append("hr{border:0;border-top:1px solid ${theme.separatorHex};margin:16px 0;}")
                append("pre,code{background:${theme.codeBgHex};border-radius:8px;font-family:ui-monospace,'Roboto Mono',monospace;font-size:13.5px;}")
                append("pre{padding:12px;overflow-x:auto;white-space:pre-wrap;word-break:break-word;}")
                append("code{padding:2px 5px;}")
            }
            useLightPaper -> {
                append("html,body{background-color:#FFFFFF;color:#1A1C22;")
                append("font-family:-apple-system,'Google Sans','Roboto',system-ui,sans-serif;")
                append("font-size:15px;line-height:1.52;padding:12px;overflow-wrap:break-word;}")
            }
            kind == HtmlStyleKind.AuthorDarkAware -> {
                append("html,body{background-color:${theme.surfaceHex};color:${theme.textPrimaryHex};")
                append("font-family:-apple-system,'Google Sans','Roboto',system-ui,sans-serif;")
                append("font-size:15px;line-height:1.52;overflow-wrap:break-word;}")
            }
            else -> {
                // DesignedLight with Chromium Algorithmic Darkening: provide crisp defaults if sender left body transparent.
                append("html,body{background-color:#FFFFFF;color:#1A1C22;")
                append("font-family:-apple-system,'Google Sans','Roboto',system-ui,sans-serif;")
                append("font-size:15px;line-height:1.52;overflow-wrap:break-word;}")
            }
        }
        append("pre{white-space:pre-wrap;word-break:break-word;}")
    }

    private fun buildGuardCss(kind: HtmlStyleKind, theme: HtmlThemeColors, useLightPaper: Boolean): String = buildString {
        // Never allow any image or table to blow past viewport width.
        // Wide banners have rigid HTML height stripped in normalizeImgTag, so img:not([height])
        // scales them proportionally while small circular avatars & logos keep exact dimensions.
        append("img{max-width:100%!important;}")
        append("img:not([height]){height:auto!important;}")
        append("svg{max-width:100%!important;}")
        append("table{max-width:100%!important;}")
        if (kind == HtmlStyleKind.ProseDarkNative) {
            append("html,body{background-color:${theme.surfaceHex}!important;color:${theme.textPrimaryHex}!important;padding:16px!important;}")
            append("a{color:${theme.linkHex}!important;}")
        } else if (useLightPaper) {
            append("body{padding:12px;}")
        }
        append("*{animation:none!important;transition:none!important;}")
    }

    private fun wrapDocument(doc: String, headInjection: String, tailCss: String): String {
        val headMatch = HEAD_OPEN_REGEX.find(doc)
        val bodyClose = BODY_CLOSE_REGEX.find(doc)
        if (headMatch != null) {
            val withHead = doc.substring(0, headMatch.range.last + 1) + headInjection + doc.substring(headMatch.range.last + 1)
            val closeAfter = BODY_CLOSE_REGEX.find(withHead)
            return if (closeAfter != null) {
                withHead.substring(0, closeAfter.range.first) + tailCss + withHead.substring(closeAfter.range.first)
            } else {
                withHead + tailCss
            }
        }
        if (HTML_OPEN_REGEX.containsMatchIn(doc)) {
            val htmlOpen = HTML_OPEN_REGEX.find(doc)!!
            val withHead = doc.substring(0, htmlOpen.range.last + 1) +
                "<head>$headInjection</head>" +
                doc.substring(htmlOpen.range.last + 1)
            val closeAfter = BODY_CLOSE_REGEX.find(withHead)
            return if (closeAfter != null) {
                withHead.substring(0, closeAfter.range.first) + tailCss + withHead.substring(closeAfter.range.first)
            } else {
                withHead + tailCss
            }
        }
        return "<!doctype html><html><head>$headInjection</head><body>$doc$tailCss</body></html>"
    }

    private val DARK_MEDIA_REGEX = Regex("""prefers-color-scheme\s*:\s*dark""", RegexOption.IGNORE_CASE)
    private val META_COLOR_SCHEME_DARK_REGEX = Regex(
        """<meta\b[^>]*name\s*=\s*["']?color-scheme["']?[^>]*content\s*=\s*["'][^"']*dark""",
        RegexOption.IGNORE_CASE,
    )
    private val BG_COLOR_ATTR_REGEX = Regex("""\bbgcolor\s*=\s*["']?#?[a-zA-Z0-9]{3,}""", RegexOption.IGNORE_CASE)
    private val EXPLICIT_CSS_BG_REGEX = Regex(
        """background(?:-color)?\s*:\s*(?:#[0-9a-f]{3,8}|rgb\(|rgba\(|hsl\(|white\b|#[0-9a-f])""",
        RegexOption.IGNORE_CASE,
    )
    private val STYLED_TABLE_REGEX = Regex(
        """<table\b[^>]*(?:width\s*=|cellpadding\s*=|bgcolor\s*=|role\s*=\s*["']?presentation)""",
        RegexOption.IGNORE_CASE,
    )
    private val STYLE_TAG_REGEX = Regex("""(?is)<style\b[^>]*>([\s\S]*?)</style>""")
    private val CARD_STYLE_REGEX = Regex("""border-radius\s*:|box-shadow\s*:""", RegexOption.IGNORE_CASE)

    private val MSO_CONDITIONAL_REGEX = Regex("""(?is)<!--\[if\s+[^]]*mso[^]]*\]>[\s\S]*?<!\[endif\]-->""")
    private val NON_MSO_OPEN_REGEX = Regex("""(?is)<!--\[if\s+!mso\]><!-->""")
    private val NON_MSO_CLOSE_REGEX = Regex("""(?is)<!--<!\[endif\]-->""")
    private val DANGEROUS_BLOCK_REGEX = Regex("""(?is)<(script|iframe|object|applet|noscript)\b[^>]*>[\s\S]*?</\1>""")
    private val DANGEROUS_VOID_REGEX = Regex("""(?is)<(?:script|iframe|object|embed|applet|base)\b[^>]*/?>""")
    private val FORM_WRAPPER_REGEX = Regex("""(?is)</?form\b[^>]*>""")
    private val META_UNSAFE_REGEX = Regex(
        """(?is)<meta\b[^>]*(?:http-equiv\s*=\s*["']?(?:refresh|content-security-policy)["']?|name\s*=\s*["']?viewport["']?)[^>]*/?>""",
    )
    private val META_COLOR_SCHEME_REGEX = Regex(
        """(?is)<meta\b[^>]*name\s*=\s*["']?(?:color-scheme|supported-color-schemes)["']?[^>]*/?>""",
    )
    private val CSS_COLOR_SCHEME_REGEX = Regex("""(?i)\b(?:supported-)?color-scheme\s*:\s*[^;}"']+;?""")
    private val FIXED_POSITION_CSS_REGEX = Regex("""(?i)\bposition\s*:\s*(?:fixed|sticky)\b""")
    private val INLINE_EVENT_REGEX = Regex("""(?i)\s+on[a-z]+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)""")
    private val JS_URI_REGEX = Regex("""(?i)\b(href|src)\s*=\s*(?:"\s*(?:javascript|vbscript):[^"]*"|'\s*(?:javascript|vbscript):[^']*')""")

    private val IMG_TAG_REGEX = Regex("""(?is)<img\b[^>]*/?>""")
    private val SRC_ATTR_REGEX = Regex("""(?i)\bsrc\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))""")
    private val IMG_WIDTH_ATTR_REGEX = Regex("""(?i)\bwidth\s*=\s*["']?(\d+)(?:px)?["']?""")
    private val IMG_HEIGHT_ATTR_REGEX = Regex("""(?i)\s+\bheight\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'>]+)""")

    private val WIDE_HTML_WIDTH_REGEX = Regex("""(?is)<(table|td|div)\b([^>]*\bwidth\s*=\s*["']?(\d+)(?:px)?["']?[^>]*)>""")
    private val WIDTH_ATTR_REGEX = Regex("""(?i)\bwidth\s*=\s*["']?\d+(?:px)?["']?""")
    private val STYLE_ATTR_PRESENT_REGEX = Regex("""(?i)\bstyle\s*=\s*["']""")
    private val STYLE_ATTR_CAPTURE_REGEX = Regex("""(?i)\bstyle\s*=\s*["']([^"']*)["']""")
    private val LARGE_MIN_WIDTH_CSS_REGEX = Regex("""(?i)min-width\s*:\s*([4-9]\d{2}|[1-9]\d{3,})\s*px""")
    private val LARGE_FIXED_WIDTH_CSS_REGEX = Regex("""(?i)(^|[;{\s])width\s*:\s*(\d{3,4})\s*px""")

    private val HEAD_OPEN_REGEX = Regex("""(?is)<head\b[^>]*>""")
    private val HTML_OPEN_REGEX = Regex("""(?is)<html\b[^>]*>""")
    private val BODY_CLOSE_REGEX = Regex("""(?is)</body>""")
}
