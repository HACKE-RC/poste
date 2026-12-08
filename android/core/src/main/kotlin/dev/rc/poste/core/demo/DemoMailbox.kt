package dev.rc.poste.core.demo

import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.model.AccountIdentity
import dev.rc.poste.core.model.AttachmentMeta
import dev.rc.poste.core.model.DraftRecord
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.ProviderId
import java.io.ByteArrayOutputStream
import java.nio.charset.StandardCharsets
import java.util.zip.CRC32
import java.util.zip.Deflater

/**
 * Faithful port of Poste's Demo mailbox (from internal/mailbox/demo.go):
 * rich threads, styled HTML, embedded sunset-lake postcard PNG, attachments,
 * realistic multi-day timeline, and 3 sample drafts ready to explore immediately.
 */
object DemoSeed {
    const val ACCOUNT_ID = "demo"
    const val ACCOUNT_EMAIL = "you@poste.example"

    val account = AccountIdentity(
        id = ACCOUNT_ID,
        email = ACCOUNT_EMAIL,
        displayName = "Demo mailbox",
        provider = ProviderId.Demo,
        signature = "Sent from Poste",
        isDefault = true,
    )

    data class SeedAttachment(
        val meta: AttachmentMeta,
        val data: ByteArray,
    )

    data class SeedBundle(
        val folders: List<MailFolder>,
        val messages: List<MessageDetail>,
        val threadChildren: Map<String, List<MessageDetail>>,
        val attachmentBytes: Map<String, ByteArray>,
        val drafts: List<DraftRecord>,
    )

    fun build(nowMs: Long = System.currentTimeMillis()): SeedBundle {
        val minute = 60_000L
        val hour = 60 * minute
        val day = 24 * hour

        val postcardBytes = generateLakePostcardPng()
        val notesBytes = "Give the content room to breathe.\nMake the next action obvious.\nLet the details do the talking.\n".toByteArray(StandardCharsets.UTF_8)
        val packingBytes = ("A weekend by the lake\n\n" +
            "Bring a warm layer, walking shoes, and one good book.\n\n" +
            "Friday: arrive before sunset.\n" +
            "Saturday: take the trail beside the lake.\n" +
            "Sunday: coffee, then the train home.\n").toByteArray(StandardCharsets.UTF_8)
        val guideBytes = "%PDF-1.4\n% Poste Weekend Guide sample\n1 0 obj << /Type /Catalog >> endobj\n%%EOF\n".toByteArray(StandardCharsets.UTF_8)

        val attachmentBytes = mutableMapOf<String, ByteArray>()

        val miraAtts = listOf(
            AttachmentMeta("demo-att-postcard", "weekend-postcard.png", "image/png", postcardBytes.size.toLong(), contentId = "postcard", inline = true),
            AttachmentMeta("demo-att-guide", "weekend-guide.pdf", "application/pdf", guideBytes.size.toLong()),
            AttachmentMeta("demo-att-packing", "packing-list.txt", "text/plain", packingBytes.size.toLong()),
        )
        attachmentBytes["demo-att-postcard"] = postcardBytes
        attachmentBytes["demo-att-guide"] = guideBytes
        attachmentBytes["demo-att-packing"] = packingBytes

        val studioAtts = listOf(
            AttachmentMeta("demo-att-notes", "session-notes.txt", "text/plain", notesBytes.size.toLong()),
        )
        attachmentBytes["demo-att-notes"] = notesBytes

        val miraLatestBody = "Hey,\n\nFound our next weekend escape. What do you think?\n\nNo agenda. Just a walk, a good book, and time to catch up.\n\nMira\n\nOn Monday, You wrote:\n> That sounds lovely. Send me a photo when you get a chance!"
        val miraLatestHtml = """
            <html><body style="background:#f2efe7;color:#263a30;font:18px/1.6 sans-serif;padding:24px">
            <h1>A little time outside.</h1>
            <p>Hey,</p>
            <p>Found our next <strong>weekend escape</strong>. What do you think?</p>
            <img src="cid:postcard" alt="A quiet lake at sunset" style="width:100%">
            <p>No agenda. Just <em>a walk, a good book</em>, and time to catch up.</p>
            <p>Mira</p>
            <blockquote><p>That sounds lovely. Send me a photo when you get a chance!</p></blockquote>
            </body></html>
        """.trimIndent()

        val miraFirst = MessageDetail(
            summary = MessageSummary(
                id = "demo-1001",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 1001L,
                messageId = "<first@example.com>",
                threadId = "thread-900",
                fromName = "Mira Chen",
                fromAddress = "mira@example.com",
                replyTo = "mira@example.com",
                to = ACCOUNT_EMAIL,
                subject = "A small idea for Friday",
                snippet = "Found a quiet cabin by the lake. Would you be up for a weekend away?",
                timestampMs = nowMs - 3 * hour - 12 * minute,
                unread = false,
                starred = false,
                threadCount = 3,
            ),
            plainText = "Found a quiet cabin by the lake.\n\nWould you be up for a weekend away? There are trails nearby and a little cafe in the village.\n\nMira",
            html = "<p>Found a quiet cabin by the lake.</p><p>Would you be up for a weekend away? There are trails nearby and a little cafe in the village.</p><p>Mira</p>",
        )
        val miraSecond = MessageDetail(
            summary = MessageSummary(
                id = "demo-1002",
                accountId = ACCOUNT_ID,
                folderPath = "Sent",
                uid = 1002L,
                messageId = "<reply@example.com>",
                threadId = "thread-900",
                inReplyTo = "<first@example.com>",
                references = "<first@example.com>",
                fromName = "You",
                fromAddress = ACCOUNT_EMAIL,
                replyTo = ACCOUNT_EMAIL,
                to = "mira@example.com",
                subject = "Re: A small idea for Friday",
                snippet = "That sounds lovely. Send me a photo when you get a chance!",
                timestampMs = nowMs - 2 * hour - 12 * minute,
                unread = false,
                starred = false,
                threadCount = 3,
            ),
            plainText = "That sounds lovely. Send me a photo when you get a chance!\n\nOn Monday, Mira Chen wrote:\n> Found a quiet cabin by the lake.\n> Would you be up for a weekend away?",
            html = "<p>That sounds lovely. Send me a photo when you get a chance!</p><blockquote><p>Found a quiet cabin by the lake. Would you be up for a weekend away?</p></blockquote>",
        )
        val miraLatest = MessageDetail(
            summary = MessageSummary(
                id = "demo-9",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 9L,
                messageId = "<demo-9@example.com>",
                threadId = "thread-900",
                inReplyTo = "<reply@example.com>",
                references = "<first@example.com> <reply@example.com>",
                fromName = "Mira Chen",
                fromAddress = "mira@example.com",
                replyTo = "mira@example.com",
                to = ACCOUNT_EMAIL,
                subject = "A small idea for Friday",
                snippet = MailFormat.snippetFrom(miraLatestBody),
                timestampMs = nowMs - 14 * minute,
                unread = true,
                starred = true,
                hasAttachments = true,
                attachmentCount = 3,
                attachmentPreviewName = "weekend-guide.pdf",
                labels = listOf("Personal"),
                threadCount = 3,
                sizeBytes = 42_180L,
            ),
            plainText = miraLatestBody,
            html = miraLatestHtml,
            attachments = miraAtts,
        )

        val githubBody = "All checks have passed.\n\nThe review is complete and your changes are ready. Thanks for taking the time to get the details right.\n\nOpen the repository to review the final diff."
        val github = MessageDetail(
            summary = MessageSummary(
                id = "demo-8",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 8L,
                messageId = "<demo-8@example.com>",
                fromName = "GitHub",
                fromAddress = "noreply@gh-notify.example",
                to = ACCOUNT_EMAIL,
                subject = "Your pull request is ready to merge",
                snippet = MailFormat.snippetFrom(githubBody),
                timestampMs = nowMs - 1 * hour - 45 * minute,
                unread = true,
                starred = false,
                labels = listOf("Work"),
                sizeBytes = 6_420L,
            ),
            plainText = githubBody,
            html = """<html><body><p>All checks have passed.</p><p>The review is complete and your changes are ready. Thanks for taking the time to get the details right.</p><p><a href="https://github.example/repo/pull/42">Open the repository</a> to review the final diff.</p><hr><p>GitHub · <a href="https://github.example/settings/notifications">Email preferences</a></p></body></html>""",
        )

        val studioBody = "A few things worth keeping from today:\n\n• Clarity first. Make the next action obvious.\n• Give the content room to breathe.\n• Let good typography do the talking.\n\nI've attached the notes. Let's pick this up next week."
        val studioHtml = """
            <!doctype html><html><body>
            <h3>STUDIO NORTH / FIELD NOTES</h3>
            <h1>Make room for the details.</h1>
            <p>Thanks for a thoughtful session. Three things worth keeping:</p>
            <ul>
              <li><strong>Clarity first.</strong> Make the next action obvious.</li>
              <li>Give the content room to breathe.</li>
              <li>Let <em>good typography</em> do the talking.</li>
            </ul>
            <h2>Next week</h2>
            <table>
              <tr><th>Focus</th><th>Owner</th><th>When</th></tr>
              <tr><td>Reading pane</td><td>Design</td><td>Tuesday</td></tr>
              <tr><td>Attachment previews</td><td>Engineering</td><td>Thursday</td></tr>
            </table>
            <p><a href="https://example.com/design-notes">Read the session notes</a></p>
            <blockquote><p>“The details are not the details. They make the design.”</p></blockquote>
            <p>Studio North — Thoughtful work, at a human pace.</p>
            </body></html>
        """.trimIndent()
        val studio = MessageDetail(
            summary = MessageSummary(
                id = "demo-7",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 7L,
                messageId = "<demo-7@example.com>",
                fromName = "Studio North",
                fromAddress = "hello@studio.example",
                to = ACCOUNT_EMAIL,
                cc = "design@studio.example",
                subject = "Notes from our design session",
                snippet = MailFormat.snippetFrom(studioBody),
                timestampMs = nowMs - 4 * hour - 20 * minute,
                unread = true,
                starred = true,
                hasAttachments = true,
                attachmentCount = 1,
                attachmentPreviewName = "session-notes.txt",
                labels = listOf("Design"),
                sizeBytes = 12_890L,
            ),
            plainText = studioBody,
            html = studioHtml,
            attachments = studioAtts,
        )

        val arjunBody = "Found a place I think you'll like. Small menu, open kitchen, no loud music.\n\nSaturday at 8? Bring whoever you like.\n\nArjun"
        val arjun = MessageDetail(
            summary = MessageSummary(
                id = "demo-6",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 6L,
                messageId = "<demo-6@example.com>",
                fromName = "Arjun Patel",
                fromAddress = "arjun@example.com",
                to = ACCOUNT_EMAIL,
                subject = "Dinner on Saturday?",
                snippet = MailFormat.snippetFrom(arjunBody),
                timestampMs = nowMs - day - 2 * hour,
                unread = false,
                starred = false,
                labels = listOf("Personal"),
                sizeBytes = 3_120L,
            ),
            plainText = arjunBody,
            html = """<html><body><p>Found a place I think you'll like. <em>Small menu, open kitchen, no loud music.</em></p><p>Saturday at 8? Bring whoever you like.</p><p>Arjun</p></body></html>""",
        )

        val creativeBody = "This week: a conversation about patience, attention, and finding a rhythm that belongs to you.\n\nGood work takes the time it takes.\n\nRead more at https://example.com/interview"
        val creative = MessageDetail(
            summary = MessageSummary(
                id = "demo-5",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 5L,
                messageId = "<demo-5@example.com>",
                fromName = "The Creative Independent",
                fromAddress = "letters@example.com",
                to = ACCOUNT_EMAIL,
                subject = "On making things slowly",
                snippet = MailFormat.snippetFrom(creativeBody),
                timestampMs = nowMs - day - 7 * hour,
                unread = false,
                starred = false,
                labels = listOf("Reading"),
                sizeBytes = 8_940L,
            ),
            plainText = creativeBody,
            html = """<html><body><h2>On making things slowly</h2><p>This week: a conversation about <em>patience</em>, <em>attention</em>, and finding a rhythm that belongs to you.</p><blockquote><p>Good work takes the time it takes.</p></blockquote><p><a href="https://example.com/interview">Read more</a></p><p>The Creative Independent</p></body></html>""",
        )

        val linearBody = "A little progress, every day.\n\nCompleted this week\n  — Inbox interaction design\n  — Direct IMAP connection flow\n  — Offline cache & undo queue\n\nNext up: ship something people enjoy using."
        val linear = MessageDetail(
            summary = MessageSummary(
                id = "demo-4",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 4L,
                messageId = "<demo-4@example.com>",
                fromName = "Linear",
                fromAddress = "updates@linear.example",
                to = ACCOUNT_EMAIL,
                subject = "Your weekly project digest",
                snippet = MailFormat.snippetFrom(linearBody),
                timestampMs = nowMs - 3 * day,
                unread = false,
                starred = false,
                labels = listOf("Work"),
                sizeBytes = 5_340L,
            ),
            plainText = linearBody,
            html = """<html><body><p><strong>A little progress, every day.</strong></p><h3>Completed this week</h3><ul><li>Inbox interaction design</li><li>Direct IMAP connection flow</li><li>Offline cache &amp; undo queue</li></ul><h3>Next up</h3><p>Ship something people enjoy using.</p><hr><p>Linear · Your weekly project digest</p></body></html>""",
        )

        val leahBody = "These turned out so well! The light in the last one is lovely.\n\nThanks for sending them over.\n\nLeah"
        val leah = MessageDetail(
            summary = MessageSummary(
                id = "demo-3",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 3L,
                messageId = "<demo-3@example.com>",
                fromName = "Leah Wilson",
                fromAddress = "leah@example.com",
                to = ACCOUNT_EMAIL,
                subject = "Re: Weekend photos",
                snippet = MailFormat.snippetFrom(leahBody),
                timestampMs = nowMs - 4 * day - 3 * hour,
                unread = false,
                starred = false,
                sizeBytes = 2_890L,
            ),
            plainText = leahBody,
            html = """<html><body><p>These turned out <strong>so well</strong>! The light in the last one is lovely.</p><p>Thanks for sending them over.</p><p>Leah</p></body></html>""",
        )

        val railwayBody = "Your payment has been received.\n\nWorkspace: Personal\nPeriod: November\nAmount: $12.00\n\nThank you."
        val railway = MessageDetail(
            summary = MessageSummary(
                id = "demo-2",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 2L,
                messageId = "<demo-2@example.com>",
                fromName = "Cloud Railway",
                fromAddress = "billing@example.com",
                to = ACCOUNT_EMAIL,
                subject = "Your November receipt",
                snippet = MailFormat.snippetFrom(railwayBody),
                timestampMs = nowMs - 11 * day,
                unread = false,
                starred = false,
                labels = listOf("Receipts"),
                sizeBytes = 4_120L,
            ),
            plainText = railwayBody,
            html = """<html><body><h2>Your November receipt</h2><table><tr><th>Field</th><th>Details</th></tr><tr><td>Workspace</td><td>Personal</td></tr><tr><td>Period</td><td>November</td></tr><tr><td>Amount</td><td>$12.00</td></tr></table><p>Thank you.</p><p>Cloud Railway · <a href="https://example.com/billing">Billing</a></p></body></html>""",
        )

        val noahBody = "For the next long journey. Mostly instrumental, a little jazz, one or two surprises.\n\nHope you like it."
        val noah = MessageDetail(
            summary = MessageSummary(
                id = "demo-1",
                accountId = ACCOUNT_ID,
                folderPath = "INBOX",
                uid = 1L,
                messageId = "<demo-1@example.com>",
                fromName = "Noah",
                fromAddress = "noah@example.com",
                to = ACCOUNT_EMAIL,
                subject = "A playlist for the train",
                snippet = MailFormat.snippetFrom(noahBody),
                timestampMs = nowMs - 16 * day,
                unread = false,
                starred = false,
                sizeBytes = 2_100L,
            ),
            plainText = noahBody,
            html = """<html><body><p>For the next long journey. Mostly instrumental, a little jazz, one or two surprises.</p><p>Hope you like it.</p><p><a href="https://example.com/playlist">Open the playlist</a></p></body></html>""",
        )

        val sentSample = MessageDetail(
            summary = MessageSummary(
                id = "demo-sent-1",
                accountId = ACCOUNT_ID,
                folderPath = "Sent",
                uid = 201L,
                messageId = "<demo-sent-1@example.com>",
                fromName = "You",
                fromAddress = ACCOUNT_EMAIL,
                to = "leah@example.com",
                subject = "Weekend photos",
                snippet = "Here are the photos from the hike on Sunday afternoon.",
                timestampMs = nowMs - 5 * day,
                unread = false,
                starred = false,
            ),
            plainText = "Here are the photos from the hike on Sunday afternoon.\n\nLet me know which ones you want full resolution copies of.",
        )

        val drafts = listOf(
            DraftRecord(
                id = "demo-draft-1",
                accountId = ACCOUNT_ID,
                to = "arjun@example.com",
                subject = "Re: Dinner on Saturday?",
                inReplyTo = "<demo-6@example.com>",
                body = "Saturday at 8 sounds perfect.\n\nI'll bring dessert. Any requests?",
                updatedAtMs = nowMs - 35 * minute,
            ),
            DraftRecord(
                id = "demo-draft-2",
                accountId = ACCOUNT_ID,
                to = "mira@example.com",
                subject = "Friday plan",
                body = "Plan for Friday:\n\n- Leave the office at 4:15\n- Bookshop by the station\n- Coffee, then a walk by the river\n- Dinner somewhere quiet\n\nAnything you would add?",
                updatedAtMs = nowMs - 3 * hour,
            ),
            DraftRecord(
                id = "demo-draft-3",
                accountId = ACCOUNT_ID,
                to = "",
                subject = "Ideas for the newsletter",
                body = "Half-finished thoughts:\n\nWrite less, but better.\nOne photo per issue.\nEnd with a question readers can answer.",
                updatedAtMs = nowMs - day,
            ),
        )

        val inboxMessages = listOf(miraLatest, github, studio, arjun, creative, linear, leah, railway, noah)
        val allMessages = inboxMessages + listOf(sentSample)

        val folders = listOf(
            MailFolder(ACCOUNT_ID, "INBOX", "Inbox", FolderRole.Inbox, unreadCount = 3, totalCount = inboxMessages.size),
            MailFolder(ACCOUNT_ID, "Starred", "Starred", FolderRole.Starred, unreadCount = 2, totalCount = 2),
            MailFolder(ACCOUNT_ID, "Sent", "Sent", FolderRole.Sent, unreadCount = 0, totalCount = 1),
            MailFolder(ACCOUNT_ID, "Drafts", "Drafts", FolderRole.Drafts, unreadCount = 0, totalCount = drafts.size),
            MailFolder(ACCOUNT_ID, "Outbox", "Outbox", FolderRole.Outbox, unreadCount = 0, totalCount = 0),
            MailFolder(ACCOUNT_ID, "Snoozed", "Snoozed", FolderRole.Snoozed, unreadCount = 0, totalCount = 0),
            MailFolder(ACCOUNT_ID, "Archive", "Archive", FolderRole.Archive, unreadCount = 0, totalCount = 0),
            MailFolder(ACCOUNT_ID, "All", "All mail", FolderRole.All, unreadCount = 3, totalCount = allMessages.size),
            MailFolder(ACCOUNT_ID, "Trash", "Trash", FolderRole.Trash, unreadCount = 0, totalCount = 0),
        )

        return SeedBundle(
            folders = folders,
            messages = allMessages,
            threadChildren = mapOf("thread-900" to listOf(miraFirst, miraSecond, miraLatest)),
            attachmentBytes = attachmentBytes,
            drafts = drafts,
        )
    }

    /** Generates a smooth, crisp dusk-lake PNG postcard (no external asset needed). */
    private fun generateLakePostcardPng(width: Int = 640, height: Int = 320): ByteArray {
        val raw = ByteArrayOutputStream(height * (1 + width * 3))
        for (y in 0 until height) {
            raw.write(0) // filter type 0 (None)
            val yf = y.toFloat() / height
            for (x in 0 until width) {
                val xf = x.toFloat() / width
                val dx = xf - 0.64f
                val dy = (yf - 0.44f) * (height.toFloat() / width)
                val sunDist = kotlin.math.hypot(dx.toDouble(), dy.toDouble()).toFloat()
                val horizon = 0.56f
                val ridge = horizon - 0.14f * kotlin.math.sin(xf * 5.2 + 0.6).toFloat().coerceAtLeast(0f) -
                    0.07f * kotlin.math.sin(xf * 11.4).toFloat().coerceAtLeast(0f)

                val t = (yf / horizon).coerceIn(0f, 1f)
                val sunGlow = (1f - (sunDist / 0.28f)).coerceIn(0f, 1f)
                val skyR = (34 + 175 * t * t + 70 * sunGlow).coerceIn(0f, 255f)
                val skyG = (38 + 115 * t * t + 55 * sunGlow).coerceIn(0f, 255f)
                val skyB = (66 + 68 * t + 10 * sunGlow).coerceIn(0f, 255f)

                val (r, g, b) = when {
                    yf < horizon -> {
                        // Smooth 2px anti-aliased blend across the mountain ridge.
                        val mBlend = ((yf - ridge) / 0.008f).coerceIn(0f, 1f)
                        Triple(
                            (skyR * (1f - mBlend) + 32f * mBlend).toInt().coerceIn(0, 255),
                            (skyG * (1f - mBlend) + 34f * mBlend).toInt().coerceIn(0, 255),
                            (skyB * (1f - mBlend) + 54f * mBlend).toInt().coerceIn(0, 255),
                        )
                    }
                    else -> {
                        val wt = ((yf - horizon) / (1f - horizon)).coerceIn(0f, 1f)
                        val shimmer = kotlin.math.exp(-((xf - 0.64) * (xf - 0.64)) / 0.012).toFloat() * (1f - wt * 0.5f)
                        val ripple = 0.08f * kotlin.math.sin(y * 0.7).toFloat()
                        val lr = (28 + 30 * (1 - wt) + 165 * shimmer * (0.9f + ripple)).toInt().coerceIn(0, 255)
                        val lg = (34 + 28 * (1 - wt) + 110 * shimmer * (0.9f + ripple)).toInt().coerceIn(0, 255)
                        val lb = (58 + 32 * (1 - wt) + 45 * shimmer).toInt().coerceIn(0, 255)
                        Triple(lr, lg, lb)
                    }
                }
                raw.write(r); raw.write(g); raw.write(b)
            }
        }
        return encodePngRgb(width, height, raw.toByteArray())
    }

    private fun encodePngRgb(width: Int, height: Int, scanlines: ByteArray): ByteArray {
        val out = ByteArrayOutputStream()
        out.write(byteArrayOf(137.toByte(), 80, 78, 71, 13, 10, 26, 10))
        val ihdr = ByteArrayOutputStream().apply {
            writeInt(width); writeInt(height)
            write(8); write(2); write(0); write(0); write(0)
        }.toByteArray()
        writeChunk(out, "IHDR", ihdr)

        val deflater = Deflater()
        deflater.setInput(scanlines)
        deflater.finish()
        val compressed = ByteArrayOutputStream()
        val buf = ByteArray(4096)
        while (!deflater.finished()) {
            val n = deflater.deflate(buf)
            if (n > 0) compressed.write(buf, 0, n)
        }
        deflater.end()
        writeChunk(out, "IDAT", compressed.toByteArray())
        writeChunk(out, "IEND", ByteArray(0))
        return out.toByteArray()
    }

    private fun writeChunk(out: ByteArrayOutputStream, type: String, data: ByteArray) {
        val typeBytes = type.toByteArray(StandardCharsets.US_ASCII)
        out.writeInt(data.size)
        out.write(typeBytes)
        out.write(data)
        val crc = CRC32().apply { update(typeBytes); update(data) }.value
        out.writeInt(crc.toInt())
    }

    private fun ByteArrayOutputStream.writeInt(v: Int) {
        write((v ushr 24) and 0xFF)
        write((v ushr 16) and 0xFF)
        write((v ushr 8) and 0xFF)
        write(v and 0xFF)
    }
}
