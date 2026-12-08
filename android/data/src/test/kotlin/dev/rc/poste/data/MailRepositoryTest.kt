package dev.rc.poste.data

import android.content.Context
import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import dev.rc.poste.core.demo.DemoSeed
import dev.rc.poste.core.model.DraftRecord
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.RemoteImagePolicy
import dev.rc.poste.data.db.MessageBodyEntity
import dev.rc.poste.data.db.MessageEntity
import dev.rc.poste.data.db.PosteDatabase
import dev.rc.poste.data.store.PreferencesStore
import dev.rc.poste.data.store.SecretStore
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class MailRepositoryTest {
    private lateinit var db: PosteDatabase
    private lateinit var repo: MailRepository

    @Before
    fun setUp() {
        val ctx = ApplicationProvider.getApplicationContext<Context>()
        db = Room.inMemoryDatabaseBuilder(ctx, PosteDatabase::class.java)
            .allowMainThreadQueries()
            .build()
        repo = MailRepository(ctx, db, SecretStore(ctx), PreferencesStore(ctx))
    }

    @After
    fun tearDown() {
        repo.close()
        db.close()
    }

    @Test
    fun seedsDemoMailboxAndSupportsArchiveUndoAndConversation() = runTest {
        repo.ensureInitialized()
        val accounts = repo.accounts.first()
        assertEquals(1, accounts.size)
        assertEquals(DemoSeed.ACCOUNT_ID, accounts.first().id)

        val msgs = repo.allMessages.first()
        assertTrue(msgs.any { it.id == "demo-9" })

        val receipt = repo.moveMessages(listOf("demo-9"), FolderRole.Archive)
        assertEquals("Archive", repo.allMessages.first().first { it.id == "demo-9" }.folderPath)

        repo.applyUndo(receipt)
        assertEquals("INBOX", repo.allMessages.first().first { it.id == "demo-9" }.folderPath)

        val thread = repo.loadConversation("demo-9").getOrThrow()
        assertEquals(3, thread.size)
    }

    @Test
    fun draftIdentityNeverFallsBackToAnotherDraft() = runTest {
        repo.ensureInitialized()
        val d1 = repo.saveDraft(DraftRecord(id = "d-1", accountId = DemoSeed.ACCOUNT_ID, to = "a@example.com", subject = "One"))
        val d2 = repo.saveDraft(DraftRecord(id = "d-2", accountId = DemoSeed.ACCOUNT_ID, to = "a@example.com", subject = "Two"))
        assertEquals("One", repo.getDraftExact(d1.id)?.subject)
        assertEquals("Two", repo.getDraftExact(d2.id)?.subject)
        assertNull(repo.getDraftExact("nonexistent-id"))
    }

    @Test
    fun cancelQueuedSendRestoresMessageToDrafts() = runTest {
        repo.ensureInitialized()
        val queued = repo.queueSend(
            accountId = DemoSeed.ACCOUNT_ID,
            draftId = "demo-draft-1",
            to = "arjun@example.com",
            cc = "",
            bcc = "",
            subject = "Dinner",
            body = "See you at 8!",
            delaySeconds = 15,
        )
        assertNull(repo.getDraftExact("demo-draft-1"))
        val restored = repo.cancelQueuedSend(queued.id)
        assertNotNull(restored)
        assertEquals("See you at 8!", restored?.body)
        assertEquals("Dinner", repo.getDraftExact("demo-draft-1")?.subject)
        assertFalse(repo.queuedSends.first().any { it.id == queued.id })
    }

    @Test
    fun markingReadPreservesHotConversationCacheAndDefaultsRemoteImagesAlways() = runTest {
        repo.ensureInitialized()
        assertEquals(RemoteImagePolicy.Always, repo.preferences.first().remoteImagePolicy)
        // Warm cache via loadConversation, then mark read — must stay cached in memory with updated flag.
        val loaded = repo.loadConversation("demo-1").getOrThrow()
        assertTrue(loaded.isNotEmpty())
        assertNotNull(repo.peekCachedConversation("demo-1"))

        repo.setRead(listOf("demo-1"), unread = false)
        val after = repo.peekCachedConversation("demo-1")
        assertNotNull(after)
        assertFalse(after!!.first().summary.unread)
    }

    @Test
    fun bulkSnoozeAndSpamMoveSupportUndo() = runTest {
        repo.ensureInitialized()
        val ids = listOf("demo-1", "demo-2")
        val snoozeUntil = System.currentTimeMillis() + 3_600_000L
        val snoozeReceipt = repo.snoozeMessages(ids, snoozeUntil, "in 3 hours")
        assertTrue(snoozeReceipt.label.contains("2"))
        val snoozed = repo.allMessages.first().filter { it.id in ids }
        assertTrue(snoozed.all { it.snoozedUntilMs == snoozeUntil })

        repo.applyUndo(snoozeReceipt)
        val unsnoozed = repo.allMessages.first().filter { it.id in ids }
        assertTrue(unsnoozed.all { it.snoozedUntilMs == null })

        val spamReceipt = repo.moveMessages(ids, FolderRole.Spam)
        assertEquals("Reported spam (2)", spamReceipt.label)
        repo.applyUndo(spamReceipt)
        assertTrue(repo.allMessages.first().filter { it.id in ids }.all { it.folderPath == "INBOX" })
    }

    @Test
    fun startupDiskWarmupCachesThreadedAndSingleMessagesInRam() = runTest {
        repo.ensureInitialized()
        // Simulate a cold app restart against the same populated Room DB.
        val ctx = ApplicationProvider.getApplicationContext<Context>()
        val coldRepo = MailRepository(ctx, db, SecretStore(ctx), PreferencesStore(ctx))
        try {
            coldRepo.ensureInitialized()
            val threaded = coldRepo.peekCachedConversation("demo-9")
            assertNotNull("Threaded conversation must warm into RAM on startup", threaded)
            assertEquals(3, threaded!!.size)
            val single = coldRepo.peekCachedConversation("demo-1")
            assertNotNull("Single message must warm into RAM on startup", single)
        } finally {
            coldRepo.close()
        }
    }

    @Test
    fun progressiveConversationLoaderEmitsCachedAnchorWhenSiblingUncached() = runTest {
        repo.ensureInitialized()
        val now = System.currentTimeMillis()
        val dao = db.mailDao()
        val oldMsg = MessageSummary(
            id = "t-old",
            accountId = DemoSeed.ACCOUNT_ID,
            folderPath = "Sent",
            uid = 9901L,
            messageId = "<t-old@example.com>",
            threadId = "gm:prog-1",
            fromName = "Me",
            fromAddress = "me@example.com",
            to = "alex@example.com",
            subject = "Progressive check",
            snippet = "Old uncached message",
            timestampMs = now - 60_000L,
            unread = false,
            sizeBytes = 512L,
        )
        val newMsg = MessageSummary(
            id = "t-new",
            accountId = DemoSeed.ACCOUNT_ID,
            folderPath = "INBOX",
            uid = 9902L,
            messageId = "<t-new@example.com>",
            inReplyTo = "<t-old@example.com>",
            references = "<t-old@example.com>",
            threadId = "gm:prog-1",
            fromName = "Alex",
            fromAddress = "alex@example.com",
            to = "me@example.com",
            subject = "Re: Progressive check",
            snippet = "Latest reply cached locally",
            timestampMs = now,
            unread = false,
            sizeBytes = 512L,
        )
        dao.upsertMessage(MessageEntity.from(oldMsg))
        dao.upsertMessage(MessageEntity.from(newMsg))
        // Only t-new has a cached body; t-old is intentionally missing from message_bodies.
        dao.upsertBody(
            MessageBodyEntity.from(
                MessageDetail(summary = newMsg, plainText = "Instant body from SQLite!"),
                now,
            ),
        )

        var emittedPartial: List<String> = emptyList()
        val full = repo.loadConversationProgressive("t-new") { partial ->
            emittedPartial = partial.map { it.summary.id }
        }.getOrThrow()

        assertEquals(listOf("t-new"), emittedPartial)
        assertEquals(listOf("t-old", "t-new"), full.map { it.summary.id })
        assertEquals("Instant body from SQLite!", full.last().plainText)
    }
}
