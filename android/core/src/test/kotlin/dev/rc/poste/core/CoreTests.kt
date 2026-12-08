package dev.rc.poste.core

import dev.rc.poste.core.avatar.SenderAvatarResolver
import dev.rc.poste.core.demo.DemoSeed
import dev.rc.poste.core.format.DateBucket
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.html.HtmlEmailDocument
import dev.rc.poste.core.html.HtmlReaderParser
import dev.rc.poste.core.html.HtmlStyleKind
import dev.rc.poste.core.html.HtmlThemeColors
import dev.rc.poste.core.html.ReaderBlock
import dev.rc.poste.core.mime.MimeCodec
import dev.rc.poste.core.mime.OutgoingAttachment
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.normalizeAppPassword
import dev.rc.poste.core.model.parseServerHostPort
import dev.rc.poste.core.search.SearchEngine
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.charset.StandardCharsets
import java.time.ZoneId
import java.time.ZonedDateTime

class CoreTests {

    @Test
    fun bccNeverAppearsInEncodedHeaders() {
        val encoded = MimeCodec.encodeMessage(
            fromAddress = "me@example.com",
            fromName = "Me",
            to = "alice@example.com",
            cc = "bob@example.com",
            bcc = "secret@example.com",
            subject = "Quiet note",
            body = "Hello there.",
        )
        val raw = String(encoded.rawBytes, StandardCharsets.UTF_8)
        assertFalse("BCC must not appear in headers", raw.contains("secret@example.com", ignoreCase = true))
        assertFalse("Bcc header must not be emitted", raw.contains("Bcc:", ignoreCase = true))
        assertEquals(listOf("alice@example.com", "bob@example.com", "secret@example.com"), encoded.envelopeRecipients)
    }

    @Test
    fun mimeMultipartRoundTripWithAttachmentAndUnicodeSubject() {
        val payload = "Notes line 1\nNotes line 2".toByteArray(StandardCharsets.UTF_8)
        val encoded = MimeCodec.encodeMessage(
            fromAddress = "me@example.com",
            fromName = "Renée",
            to = "mira@example.com",
            subject = "Café Friday — notes",
            body = "See attached notes.",
            attachments = listOf(OutgoingAttachment("notes.txt", "text/plain", payload)),
        )
        val parsed = MimeCodec.parseMessage(encoded.rawBytes)
        assertEquals("Café Friday — notes", MimeCodec.decodeHeaderValue(parsed.headers["subject"].orEmpty()))
        assertTrue(parsed.plainText.contains("See attached notes."))
        assertEquals(1, parsed.attachments.size)
        assertEquals("notes.txt", parsed.attachments[0].name)
        assertEquals("Notes line 1\nNotes line 2", String(parsed.attachments[0].data, StandardCharsets.UTF_8))
    }

    @Test
    fun htmlReaderParserHandlesHeadingsListsTablesBlockquotesAndImages() {
        val html = """
            <html><head><style>body{color:red}</style><script>alert(1)</script></head>
            <body>
              <h1>Design Review</h1>
              <p>Hello <strong>team</strong>, see <a href="https://example.com/spec">the spec</a>.</p>
              <ul><li>First item</li><li>Second <em>italic</em> item</li></ul>
              <table><tr><th>Task</th><th>Owner</th></tr><tr><td>Reader</td><td>Design</td></tr></table>
              <blockquote><p>Keep it calm.</p></blockquote>
              <img src="cid:postcard" alt="Sunset lake">
              <img src="https://cdn.example.com/banner.png" alt="Banner">
            </body></html>
        """.trimIndent()
        val doc = HtmlReaderParser.parse(html)
        assertTrue(doc.blocks.any { it is ReaderBlock.Heading && it.level == 1 })
        assertTrue(doc.blocks.count { it is ReaderBlock.ListItem } == 2)
        assertTrue(doc.blocks.any { it is ReaderBlock.Table && it.headers == listOf("Task", "Owner") })
        assertTrue(doc.blocks.any { it is ReaderBlock.Quote })
        assertEquals(listOf("https://cdn.example.com/banner.png"), doc.remoteImageUrls)
        assertEquals(listOf("the spec" to "https://example.com/spec"), doc.links)
    }

    @Test
    fun htmlReaderUnwrapsLayoutTablesToPreserveRemoteImagesAndDefaultAlwaysPolicy() {
        val newsletter = """
            <html><body>
              <table><tr><td>
                <h1>Weekly Dispatch</h1>
                <a href="https://example.com/post"><img src="https://cdn.example.com/hero.jpg" alt="Hero photo"></a>
                <p>Read the full story.</p>
              </td></tr></table>
            </body></html>
        """.trimIndent()
        val doc = HtmlReaderParser.parse(newsletter)
        assertEquals(listOf("https://cdn.example.com/hero.jpg"), doc.remoteImageUrls)
        assertTrue(doc.blocks.any { it is ReaderBlock.Image && it.src == "https://cdn.example.com/hero.jpg" })
        assertTrue(doc.blocks.any { it is ReaderBlock.Heading })
        assertEquals(
            dev.rc.poste.core.model.RemoteImagePolicy.Always,
            dev.rc.poste.core.model.AppPreferences().remoteImagePolicy,
        )
    }

    @Test
    fun searchEngineSupportsOperatorsPhrasesNegationAndExcerpts() {
        val msg = MessageSummary(
            id = "m1",
            accountId = "demo",
            folderPath = "INBOX",
            uid = 1,
            fromName = "Mira Chen",
            fromAddress = "mira@example.com",
            subject = "Friday coffee",
            snippet = "There is a tiny bookshop near the station",
            timestampMs = 1000L,
            unread = true,
            starred = true,
            hasAttachments = true,
            attachmentPreviewName = "weekend-guide.pdf",
        )
        val body = "Hey, let's meet at the tiny bookshop near the station at 4:30."
        val q1 = SearchEngine.parse("""is:unread is:starred has:attachment from:mira "tiny bookshop" -cancelled""")
        val hit1 = SearchEngine.match(msg, body, q1)
        assertNotNull(hit1)
        assertEquals("body", hit1?.excerptSource)
        assertTrue(hit1?.excerpt?.contains("bookshop") == true)

        val q2 = SearchEngine.parse("is:read")
        assertNull(SearchEngine.match(msg, body, q2))

        val q3 = SearchEngine.parse("-station")
        assertNull(SearchEngine.match(msg, body, q3))
    }

    @Test
    fun formatMasksAddressesSplitsQuotesAndBucketsDates() {
        assertEquals("m•••@e•••.com", MailFormat.maskAddress("mira@example.com"))
        assertEquals("Mira Chen <m•••@e•••.com>", MailFormat.maskAddressesInText("Mira Chen <mira@example.com>", true))
        assertEquals("mira@example.com", MailFormat.maskAddressesInText("mira@example.com", false))

        val split = MailFormat.splitQuotedHistory(
            "Sounds great!\n\nOn Mon, Mira Chen wrote:\n> Shall we meet Friday?",
        )
        assertEquals("Sounds great!", split.main)
        assertTrue(split.quoted.startsWith("On Mon"))

        val zone = ZoneId.of("UTC")
        val now = ZonedDateTime.of(2026, 11, 30, 15, 0, 0, 0, zone).toInstant().toEpochMilli()
        assertEquals(DateBucket.Today, MailFormat.dateBucket(now - 3600_000L, now, zone))
        assertEquals(DateBucket.Yesterday, MailFormat.dateBucket(now - 24 * 3600_000L, now, zone))
        assertEquals(DateBucket.ThisWeek, MailFormat.dateBucket(now - 4 * 24 * 3600_000L, now, zone))
        assertEquals(DateBucket.Earlier, MailFormat.dateBucket(now - 12 * 24 * 3600_000L, now, zone))
    }

    @Test
    fun demoSeedProvidesThreadsAttachmentsAndDrafts() {
        val bundle = DemoSeed.build(1_760_000_000_000L)
        assertTrue(bundle.folders.size >= 8)
        assertTrue(bundle.messages.size >= 9)
        assertEquals(3, bundle.drafts.size)
        assertEquals(3, bundle.threadChildren["thread-900"]?.size)
        val png = bundle.attachmentBytes["demo-att-postcard"]
        assertNotNull(png)
        assertTrue("Valid PNG header", png!![0] == 137.toByte() && png[1] == 80.toByte())
    }

    @Test
    fun appPasswordAndServerParsing() {
        assertEquals("abcdabcdabcdabcd", normalizeAppPassword("abcd abcd abcd abcd"))
        assertEquals("imap.example.com" to 993, parseServerHostPort("imap.example.com", 993).getOrThrow())
        assertEquals("imap.example.com" to 1143, parseServerHostPort("imap.example.com:1143", 993).getOrThrow())
        assertTrue(parseServerHostPort("imap.example.com:99999", 993).isFailure)
        assertTrue(parseServerHostPort("", 993).isFailure)
    }

    @Test
    fun bodyStructureParserFindsTextHtmlAndAttachmentsWithoutDownloadingPayload() {
        val raw = """((("TEXT" "PLAIN" ("CHARSET" "UTF-8") NIL NIL "QUOTED-PRINTABLE" 312 10)("TEXT" "HTML" ("CHARSET" "UTF-8") NIL NIL "QUOTED-PRINTABLE" 1420 25) "ALTERNATIVE")("APPLICATION" "PDF" ("NAME" "report.pdf") NIL NIL "BASE64" 4200000 NIL ("ATTACHMENT" ("FILENAME" "report.pdf"))) "MIXED")"""
        val node = dev.rc.poste.core.protocol.BodyStructureParser.parse(raw)
        assertNotNull(node)
        val parts = dev.rc.poste.core.protocol.BodyStructureParser.collectParts(node!!)
        assertEquals(3, parts.size)
        assertEquals("1.1", parts[0].partId)
        assertEquals("text/plain", parts[0].mimeType)
        assertEquals("1.2", parts[1].partId)
        assertEquals("text/html", parts[1].mimeType)
        assertEquals("2", parts[2].partId)
        assertEquals("report.pdf", parts[2].filename)
        assertTrue(parts[2].isAttachment)
    }

    @Test
    fun htmlEmailDocumentSanitizesMakesResponsiveAndPreservesAvatarProportions() {
        val theme = HtmlThemeColors(
            surfaceHex = "#1E1E2E",
            codeBgHex = "#313244",
            textPrimaryHex = "#CDD6F4",
            textSecondaryHex = "#A6ADC8",
            accentHex = "#CBA6F7",
            linkHex = "#89B4FA",
            separatorHex = "#45475A",
        )
        val raw = """
            <!doctype html><html><head>
            <meta name="viewport" content="width=650">
            <script>alert('xss')</script>
            </head><body bgcolor="#ffffff">
            <!--[if mso]><table width="650"><tr><td>MSO ONLY</td></tr></table><![endif]-->
            <table width="640" style="min-width:640px;width:640px"><tr><td>
              <img src="https://avatars.githubusercontent.com/u/1?s=64&amp;v=4" width="36" height="36" style="border-radius:50%">
              <img src="https://cdn.example.com/hero.jpg" width="800" height="400">
              <img src="cid:logo1" width="120" height="32">
              <table width="180"><tr><td><a href="javascript:evil()" onclick="steal()">Button</a></td></tr></table>
            </td></tr></table>
            </body></html>
        """.trimIndent()

        val prepared = HtmlEmailDocument.prepare(
            rawHtml = raw,
            theme = theme,
            allowRemoteImages = true,
            forceLightCanvas = false,
            cidDataUris = mapOf("logo1" to "data:image/png;base64,iVBORw0KGgo="),
        )
        assertEquals(HtmlStyleKind.DesignedLight, prepared.kind)
        assertTrue(prepared.allowAlgorithmicDarkening)
        assertFalse(prepared.useLightPaperCanvas)
        // Security stripping
        assertFalse(prepared.html.contains("<script", ignoreCase = true))
        assertFalse(prepared.html.contains("onclick=", ignoreCase = true))
        assertFalse(prepared.html.contains("javascript:", ignoreCase = true))
        assertFalse(prepared.html.contains("MSO ONLY"))
        assertTrue(prepared.html.contains("script-src 'none'"))
        // Responsive viewport & fluid 640px wrapper while preserving 180px CTA button table
        assertTrue(prepared.html.contains("width=device-width, initial-scale=1.0"))
        assertFalse(prepared.html.contains("width=650"))
        assertTrue(prepared.html.contains("min-width:0"))
        assertTrue(prepared.html.contains("""<table width="180">"""))
        // Entity-decoded avatar URL with exact 36x36 kept, hero 800px height stripped, cid inlined
        assertTrue(prepared.remoteImageUrls.contains("https://avatars.githubusercontent.com/u/1?s=64&v=4"))
        assertTrue(prepared.html.contains("""width="36" height="36""""))
        assertFalse(prepared.html.contains("""height="400""""))
        assertTrue(prepared.html.contains("data:image/png;base64,iVBORw0KGgo="))

        // Prose email classifies as ProseDarkNative (seamless native card color)
        val prose = HtmlEmailDocument.prepare("<p>Hey! Let's grab coffee at 4.</p>", theme, allowRemoteImages = true)
        assertEquals(HtmlStyleKind.ProseDarkNative, prose.kind)
        assertFalse(prose.allowAlgorithmicDarkening)
        assertTrue(prose.html.contains("#1E1E2E"))

        // Light toggle disables algorithmic darkening & uses white paper canvas
        val light = HtmlEmailDocument.prepare(raw, theme, allowRemoteImages = true, forceLightCanvas = true)
        assertFalse(light.allowAlgorithmicDarkening)
        assertTrue(light.useLightPaperCanvas)
    }

    @Test
    fun htmlReaderParserDecodesImgEntitiesFiltersPreheadersTrackersAndKeepsDimensions() {
        val html = """
            <div style="display:none;max-height:0;overflow:hidden">Hidden preheader &zwnj;&nbsp;&zwnj;</div>
            <div><div><p>Hello world</p></div><div><p>Second nested block</p></div></div>
            <img src="https://track.example.com/open.gif" width="1" height="1">
            <img src="https://avatars.githubusercontent.com/u/42?s=72&amp;v=4" width="36" height="36" alt="Author">
        """.trimIndent()
        val parsed = HtmlReaderParser.parse(html)
        val allText = parsed.blocks.filterIsInstance<ReaderBlock.Paragraph>()
            .joinToString(" ") { p -> p.spans.joinToString("") { it.text } }
        assertFalse("Hidden preheader must be stripped", allText.contains("Hidden preheader"))
        assertTrue(allText.contains("Hello world"))
        assertTrue(allText.contains("Second nested block"))

        val imgs = parsed.blocks.filterIsInstance<ReaderBlock.Image>()
        assertEquals("1x1 tracker must be dropped, leaving only the 36x36 avatar", 1, imgs.size)
        assertEquals("https://avatars.githubusercontent.com/u/42?s=72&v=4", imgs.first().src)
        assertEquals(36, imgs.first().widthPx)
        assertEquals(36, imgs.first().heightPx)
    }

    @Test
    fun senderAvatarResolverDistinguishesFreemailBrandSubdomainsAndPersonalDomains() {
        // Personal freemail gets Gravatar only (never Google's/Yahoo's brand logo!)
        val gmail = SenderAvatarResolver.candidatesFor("alice@gmail.com")
        assertTrue(gmail.isNotEmpty() && gmail.none { it.isBrandIcon })
        assertTrue(gmail.first().url.startsWith("https://gravatar.com/avatar/"))
        val personalYahoo = SenderAvatarResolver.candidatesFor("alice@yahoo.com")
        assertTrue(personalYahoo.isNotEmpty() && personalYahoo.none { it.isBrandIcon })

        // Official automated or subdomain emails from freemail providers DO get the provider's brand logo!
        val yahooAlert = SenderAvatarResolver.candidatesFor("no-reply@yahoo.com")
        assertTrue(yahooAlert.isNotEmpty() && yahooAlert.all { it.isBrandIcon })
        assertTrue(yahooAlert.first().url.contains("domain=yahoo.com"))
        val yahooSub = SenderAvatarResolver.candidatesFor("alerts@communications.yahoo.com")
        assertTrue(yahooSub.isNotEmpty() && yahooSub.any { it.isBrandIcon && it.url.contains("domain=yahoo.com") })

        // Automated brand address skips Gravatar & extracts root domain
        val uber = SenderAvatarResolver.candidatesFor("receipts@email.uber.com")
        assertTrue(uber.all { it.isBrandIcon })
        assertTrue(uber.first().url.contains("domain=uber.com"))

        // Two-part TLD subdomain reduces accurately (including India's .bank.in)
        assertEquals("hdfcbank.co.in", SenderAvatarResolver.extractRootDomain("alerts.mail.hdfcbank.co.in"))
        assertEquals("axis.bank.in", SenderAvatarResolver.extractRootDomain("alerts.axis.bank.in"))
        assertEquals("axis.bank.in", SenderAvatarResolver.brandDomainFor("alerts@axis.bank.in"))

        // Personal custom domain tries Gravatar/Libravatar first, then company brand icon
        val custom = SenderAvatarResolver.candidatesFor("alex@stripe.com")
        assertTrue(custom.size >= 3)
        assertFalse(custom.first().isBrandIcon)
        assertTrue(custom.any { it.isBrandIcon && it.url.contains("domain=stripe.com") })

        // Demo domains stay monogram-only
        assertTrue(SenderAvatarResolver.candidatesFor("mira@studio.example").isEmpty())
    }

    @Test
    fun cleanSnippetAndPreheaderProduceGmailQualityPreviews() {
        assertEquals(
            "App password created to sign in to your account",
            MailFormat.cleanSnippet("[image: Google] App password created to sign in to your account"),
        )
        assertEquals(
            "Keep track of your Google Account data",
            MailFormat.cleanSnippet("Keep track of your Google Account data <!--[if !mso]><!--> <!-"),
        )
        assertEquals(
            "You have 2 new messages Dajana sent you a note",
            MailFormat.cleanSnippet("You have 2 new\nmessages ................................. Dajana sent you a note"),
        )
        assertEquals(
            "Your Readwise highlights for today.",
            MailFormat.cleanSnippet("View this email in your browser | Your Readwise highlights for today. https://readwise.io/review/abc123"),
        )
        // ASCII table borders like ASUS ROG plain-text emails must never leak into list snippets!
        assertEquals("", MailFormat.cleanSnippet("+ + | +--+ |||||| +--+ |||| + + ||| + + ||||"))
        assertEquals(
            "Welcome to ROG Elite Rewards!",
            HtmlReaderParser.extractBestSnippet(
                html = "<html><body><table><tr><td><h1>Welcome to ROG Elite Rewards!</h1></td></tr></table></body></html>",
                plainText = "+ + | +--+ |||||| +--+ |||| + + |||",
            ),
        )
        val newsletter = """
            <html><head><meta name="color-scheme" content="light only"><style>body{color-scheme:light;}</style></head>
            <body bgcolor="#ffffff">
            <div style="display:none;max-height:0;overflow:hidden">Fellowship applications close tonight at midnight.&zwnj;&nbsp;&zwnj;</div>
            <table><tr><td><a href="https://example.com">View in browser</a></td></tr></table>
            </body></html>
        """.trimIndent()
        assertEquals("Fellowship applications close tonight at midnight.", HtmlReaderParser.extractPreheader(newsletter))
        val theme = HtmlThemeColors("#1E1E2E", "#313244", "#CDD6F4", "#A6ADC8", "#CBA6F7", "#89B4FA", "#45475A")
        val darkPrepared = HtmlEmailDocument.prepare(newsletter, theme, allowRemoteImages = true, forceLightCanvas = false)
        assertTrue(darkPrepared.allowAlgorithmicDarkening)
        assertFalse("Author light-only color-scheme must be stripped in Dark mode", darkPrepared.html.contains("color-scheme:light", true))
        assertFalse(darkPrepared.html.contains("light only", true))
    }
}
