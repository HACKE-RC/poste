package dev.rc.poste.app.screenshots

import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.isPopup
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.test.core.app.ApplicationProvider
import com.github.takahirom.roborazzi.captureRoboImage
import dev.rc.poste.app.InboxFilter
import dev.rc.poste.app.InboxUiState
import dev.rc.poste.app.MessageDateGroup
import dev.rc.poste.app.ui.accounts.AccountSetupScreen
import dev.rc.poste.app.ui.compose.ComposeInitial
import dev.rc.poste.app.ui.compose.ComposeScreen
import dev.rc.poste.app.ui.inbox.InboxActions
import dev.rc.poste.app.ui.inbox.InboxScreen
import dev.rc.poste.app.ui.reader.ReaderActions
import dev.rc.poste.app.ui.reader.ReaderScreen
import dev.rc.poste.app.ui.search.SearchScreen
import dev.rc.poste.app.ui.settings.SettingsActions
import dev.rc.poste.app.ui.settings.SettingsScreen
import dev.rc.poste.core.demo.DemoSeed
import dev.rc.poste.core.format.DateBucket
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.model.AppPreferences
import dev.rc.poste.core.model.DraftAttachment
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.QueuedSend
import dev.rc.poste.core.model.QueuedSendStatus
import dev.rc.poste.core.model.ReaderMode
import dev.rc.poste.core.search.SearchEngine
import dev.rc.poste.data.SyncState
import dev.rc.poste.data.UndoReceipt
import dev.rc.poste.data.db.RecentSearchEntity
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PostePalette
import dev.rc.poste.design.PosteTheme
import org.junit.After
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.time.ZoneId
import java.time.ZonedDateTime
import java.util.TimeZone

private const val PHONE_QUALIFIERS = "w412dp-h915dp-normal-long-notround-420dpi-keyshidden-nonav"
private const val NARROW_QUALIFIERS = "w360dp-h800dp-normal-long-notround-420dpi-keyshidden-nonav"

@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = PHONE_QUALIFIERS, application = android.app.Application::class)
class PosteScreenshotsTest {
    @get:Rule
    val compose = createComposeRule()

    private val frozenNowMs: Long = ZonedDateTime.of(2026, 11, 30, 16, 15, 0, 0, ZoneId.of("UTC")).toInstant().toEpochMilli()
    private val bundle by lazy { DemoSeed.build(frozenNowMs) }
    private var savedZone: TimeZone? = null
    private var savedFontScale: Float = 1f
    private lateinit var attDir: File

    @Before
    fun setUp() {
        savedZone = TimeZone.getDefault()
        TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
        savedFontScale = RuntimeEnvironment.getFontScale()
        val ctx = ApplicationProvider.getApplicationContext<Context>()
        attDir = File(ctx.cacheDir, "test_attachments").apply { mkdirs() }
        bundle.attachmentBytes.forEach { (id, bytes) -> File(attDir, id).writeBytes(bytes) }
    }

    @After
    fun tearDown() {
        savedZone?.let(TimeZone::setDefault)
        RuntimeEnvironment.setFontScale(savedFontScale)
    }

    private fun sampleInboxState(
        palette: PostePalette = PostePalette.CatppuccinMocha,
        folder: MailFolder = bundle.folders.first(),
        queuedSends: List<QueuedSend> = emptyList(),
        undoReceipt: UndoReceipt? = null,
        empty: Boolean = false,
        demoBannerDismissed: Boolean = true,
    ): InboxUiState {
        val inboxMsgs = if (empty) emptyList() else bundle.messages.filter { it.summary.folderPath == "INBOX" }.map { it.summary }
        val groups = DateBucket.entries.mapNotNull { b ->
            val items = inboxMsgs.filter { MailFormat.dateBucket(it.timestampMs, frozenNowMs) == b }
            if (items.isEmpty()) null else MessageDateGroup(b, items)
        }
        return InboxUiState(
            accounts = listOf(DemoSeed.account),
            activeAccountId = DemoSeed.ACCOUNT_ID,
            activeAccount = DemoSeed.account,
            folders = bundle.folders,
            activeFolder = folder,
            filter = InboxFilter.All,
            dateGroups = groups,
            visibleMessages = inboxMsgs,
            drafts = bundle.drafts,
            queuedSends = queuedSends,
            preferences = AppPreferences(paletteId = palette.id),
            syncState = SyncState(initialized = true, lastSyncAtMs = frozenNowMs - 60_000L),
            undoReceipt = undoReceipt,
            demoBannerDismissed = demoBannerDismissed,
        )
    }

    private val noopInboxActions = InboxActions(
        onSelectFolder = {}, onSelectFilter = {}, onSwitchAccount = {}, onOpenMessage = {}, onOpenDraft = {},
        onDeleteDraft = {}, onCompose = {}, onSearch = {}, onAddAccount = {}, onSettings = {}, onRefresh = {},
        onSetRead = { _, _ -> }, onSetStarred = { _, _ -> }, onArchive = {}, onTrash = {},
        onCancelQueuedSend = {}, onRetryQueuedSend = {}, onUndo = {}, onClearUndo = {}, onDismissDemoBanner = {},
    )

    private fun render(palette: PostePalette = PostePalette.CatppuccinMocha, content: @Composable () -> Unit) {
        compose.setContent {
            PosteTheme(palette = palette, reducedMotion = true) {
                Box(Modifier.fillMaxSize().background(Poste.colors.canvas).testTag("root")) {
                    content()
                }
            }
        }
    }

    private fun capture(name: String) {
        compose.waitForIdle()
        compose.onNodeWithTag("root").captureRoboImage("src/test/screenshots/$name.png")
    }

    @Test fun inboxCatppuccin() {
        render(PostePalette.CatppuccinMocha) {
            InboxScreen(sampleInboxState(PostePalette.CatppuccinMocha), noopInboxActions, frozenNowMs)
        }
        capture("inbox_catppuccin")
    }

    @Test fun inboxPosteTheme() {
        render(PostePalette.Poste) {
            InboxScreen(sampleInboxState(PostePalette.Poste), noopInboxActions, frozenNowMs)
        }
        capture("inbox_poste_theme")
    }

    @Test fun inboxTokyoNight() {
        render(PostePalette.TokyoNight) {
            InboxScreen(sampleInboxState(PostePalette.TokyoNight), noopInboxActions, frozenNowMs)
        }
        capture("inbox_tokyo_night")
    }

    @Test fun inboxDracula() {
        render(PostePalette.Dracula) {
            InboxScreen(sampleInboxState(PostePalette.Dracula), noopInboxActions, frozenNowMs)
        }
        capture("inbox_dracula")
    }

    @Test fun inboxUndoSendAndPill() {
        val send = QueuedSend(
            id = "q1",
            accountId = DemoSeed.ACCOUNT_ID,
            draftId = null,
            to = "arjun@example.com",
            cc = "",
            bcc = "",
            subject = "Re: Dinner on Saturday?",
            body = "See you at 8!",
            sendAfterMs = System.currentTimeMillis() + 8_000L,
            createdAtMs = System.currentTimeMillis(),
            status = QueuedSendStatus.Countdown,
        )
        render {
            InboxScreen(
                sampleInboxState(
                    queuedSends = listOf(send),
                    undoReceipt = UndoReceipt.FolderMove("Archived", emptyList()),
                ),
                noopInboxActions,
                frozenNowMs,
            )
        }
        capture("inbox_undo_send_and_pill")
    }

    @Test fun inboxMultiSelection() {
        render {
            InboxScreen(sampleInboxState(), noopInboxActions, frozenNowMs)
        }
        compose.onNodeWithText("Mira Chen").performTouchInput { longClick() }
        compose.onNodeWithText("GitHub").performClick()
        capture("inbox_multi_selection")
    }

    @Test fun inboxEmptyZero() {
        render {
            InboxScreen(sampleInboxState(empty = true), noopInboxActions, frozenNowMs)
        }
        capture("inbox_empty_zero")
    }

    @Test fun inboxDrafts() {
        val draftsFolder = bundle.folders.first { it.role == FolderRole.Drafts }
        render {
            InboxScreen(sampleInboxState(folder = draftsFolder), noopInboxActions, frozenNowMs)
        }
        capture("inbox_drafts")
    }

    @Test
    @Config(qualifiers = NARROW_QUALIFIERS)
    fun inboxNarrow360dp() {
        render {
            InboxScreen(sampleInboxState(), noopInboxActions, frozenNowMs)
        }
        capture("inbox_narrow_360dp")
    }

    @Test fun inboxLargeText() {
        RuntimeEnvironment.setFontScale(1.35f)
        render {
            InboxScreen(sampleInboxState(), noopInboxActions, frozenNowMs)
        }
        capture("inbox_large_text")
    }

    @Test fun readerThread() {
        val thread = bundle.threadChildren["thread-900"].orEmpty()
        render {
            ReaderScreen(
                messages = thread,
                loading = false,
                error = null,
                preferences = AppPreferences(defaultReaderMode = ReaderMode.Styled),
                trustedSenders = emptySet(),
                actions = ReaderActions(
                    onBack = {}, onArchive = {}, onTrash = {}, onToggleRead = { _, _ -> }, onToggleStar = { _, _ -> },
                    onSnooze = { _, _, _ -> }, onReply = { _, _ -> }, onForward = {}, onTrustSender = {},
                    attachmentFile = { id -> File(attDir, id).takeIf { it.isFile } },
                ),
                nowMs = frozenNowMs,
            )
        }
        capture("reader_thread")
    }

    @Test fun readerLoading() {
        val studio = bundle.messages.first { it.summary.id == "demo-7" }.summary
        render {
            ReaderScreen(
                messages = emptyList(),
                loading = true,
                error = null,
                preferences = AppPreferences(),
                trustedSenders = emptySet(),
                previewSummary = studio,
                actions = ReaderActions(
                    onBack = {}, onArchive = {}, onTrash = {}, onToggleRead = { _, _ -> }, onToggleStar = { _, _ -> },
                    onSnooze = { _, _, _ -> }, onReply = { _, _ -> }, onForward = {}, onTrustSender = {},
                    attachmentFile = { null },
                ),
                nowMs = frozenNowMs,
            )
        }
        capture("reader_loading")
    }

    @Test fun readerStudioNorth() {
        val studio = listOf(bundle.messages.first { it.summary.id == "demo-7" })
        render {
            ReaderScreen(
                messages = studio,
                loading = false,
                error = null,
                preferences = AppPreferences(defaultReaderMode = ReaderMode.Styled),
                trustedSenders = emptySet(),
                actions = ReaderActions(
                    onBack = {}, onArchive = {}, onTrash = {}, onToggleRead = { _, _ -> }, onToggleStar = { _, _ -> },
                    onSnooze = { _, _, _ -> }, onReply = { _, _ -> }, onForward = {}, onTrustSender = {},
                    attachmentFile = { id -> File(attDir, id).takeIf { it.isFile } },
                ),
                nowMs = frozenNowMs,
            )
        }
        capture("reader_studio_north")
    }

    @Test fun readerMoreMenu() {
        val studio = listOf(bundle.messages.first { it.summary.id == "demo-7" })
        render(PostePalette.TokyoNight) {
            ReaderScreen(
                messages = studio,
                loading = false,
                error = null,
                preferences = AppPreferences(
                    paletteId = PostePalette.TokyoNight.id,
                    defaultReaderMode = ReaderMode.Styled,
                ),
                trustedSenders = emptySet(),
                folders = bundle.folders,
                activeFolder = bundle.folders.first(),
                actions = ReaderActions(
                    onBack = {}, onArchive = {}, onTrash = {}, onToggleRead = { _, _ -> }, onToggleStar = { _, _ -> },
                    onSnooze = { _, _, _ -> }, onReply = { _, _ -> }, onForward = {}, onTrustSender = {},
                    attachmentFile = { id -> File(attDir, id).takeIf { it.isFile } },
                ),
                nowMs = frozenNowMs,
            )
        }
        compose.onNodeWithContentDescription("More actions").performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Unread").assertIsDisplayed()
        compose.onNodeWithText("Snooze").assertIsDisplayed()
        compose.onNodeWithText("Move").assertIsDisplayed()
        compose.onNodeWithText("Share").assertIsDisplayed()
        compose.onNodeWithText("Report spam").assertIsDisplayed()
        compose.onNode(isPopup()).captureRoboImage("src/test/screenshots/reader_more_menu.png")
    }

    @Test fun composeScreen() {
        render {
            ComposeScreen(
                initial = ComposeInitial(
                    accountId = DemoSeed.ACCOUNT_ID,
                    title = "Reply",
                    to = "mira@example.com",
                    cc = "arjun@example.com",
                    subject = "Re: A small idea for Friday",
                    body = "Count me in for 4:30. That bookshop near the station sounds ideal.",
                    quotedText = "On Mon, Mira Chen wrote:\n> Found our next weekend escape. What do you think?",
                    attachments = listOf(DraftAttachment("itinerary.pdf", "application/pdf", 184_320L, "")),
                ),
                accounts = listOf(DemoSeed.account),
                contacts = listOf("Mira Chen" to "mira@example.com", "Arjun Patel" to "arjun@example.com"),
                hideAddresses = false,
                onSaveDraft = { it },
                onDeleteDraft = {},
                onSend = { _, _, _, _, _, _, _, _, _, _ -> },
                onClose = {},
            )
        }
        capture("compose_screen")
    }

    @Test fun composeScreenNewMessage() {
        render(PostePalette.TokyoNight) {
            ComposeScreen(
                initial = ComposeInitial(
                    accountId = DemoSeed.ACCOUNT_ID,
                    title = "New message",
                ),
                accounts = listOf(DemoSeed.account),
                contacts = listOf("Mira Chen" to "mira@example.com", "Arjun Patel" to "arjun@example.com"),
                hideAddresses = false,
                onSaveDraft = { it },
                onDeleteDraft = {},
                onSend = { _, _, _, _, _, _, _, _, _, _ -> },
                onClose = {},
            )
        }
        capture("compose_new_message")
    }

    @Test fun searchScreenIdle() {
        val msgs = bundle.messages
        render {
            SearchScreen(
                folderName = "Inbox",
                hideAddresses = false,
                recentSearches = listOf(
                    RecentSearchEntity(DemoSeed.ACCOUNT_ID, "from:mira", saved = true, usedAtMs = frozenNowMs),
                    RecentSearchEntity(DemoSeed.ACCOUNT_ID, "design session", saved = false, usedAtMs = frozenNowMs - 1000L),
                ),
                onSearch = { q, _ ->
                    val parsed = SearchEngine.parse(q)
                    msgs.mapNotNull { SearchEngine.match(it.summary, it.plainText, parsed) }
                },
                onRecordSearch = { _, _ -> },
                onRemoveRecent = {},
                onOpenMessage = {},
                onBack = {},
                nowMs = frozenNowMs,
            )
        }
        capture("search_idle")
    }

    @Test fun searchScreenResults() {
        val msgs = bundle.messages
        render {
            SearchScreen(
                folderName = "Inbox",
                hideAddresses = false,
                recentSearches = listOf(
                    RecentSearchEntity(DemoSeed.ACCOUNT_ID, "from:mira", saved = true, usedAtMs = frozenNowMs),
                    RecentSearchEntity(DemoSeed.ACCOUNT_ID, "design session", saved = false, usedAtMs = frozenNowMs - 1000L),
                ),
                onSearch = { q, _ ->
                    val parsed = SearchEngine.parse(q)
                    msgs.mapNotNull { SearchEngine.match(it.summary, it.plainText, parsed) }
                },
                onRecordSearch = { _, _ -> },
                onRemoveRecent = {},
                onOpenMessage = {},
                onBack = {},
                nowMs = frozenNowMs,
            )
        }
        compose.onNodeWithText("Search mail").performTextInput("weekend")
        capture("search_results")
    }

    @Test fun settingsCatppuccin() {
        render(PostePalette.CatppuccinMocha) {
            SettingsScreen(
                preferences = AppPreferences(paletteId = PostePalette.CatppuccinMocha.id),
                accounts = listOf(DemoSeed.account),
                versionName = "0.1.0 (1)",
                actions = SettingsActions(
                    onBack = {}, onAddAccount = {}, onUpdateAccount = {}, onRemoveAccount = {},
                    onUpdatePreferences = {}, onClearCache = {},
                ),
            )
        }
        capture("settings_catppuccin")
    }

    @Test fun settingsPosteTheme() {
        render(PostePalette.Poste) {
            SettingsScreen(
                preferences = AppPreferences(paletteId = PostePalette.Poste.id),
                accounts = listOf(DemoSeed.account),
                versionName = "0.1.0 (1)",
                actions = SettingsActions(
                    onBack = {}, onAddAccount = {}, onUpdateAccount = {}, onRemoveAccount = {},
                    onUpdatePreferences = {}, onClearCache = {},
                ),
            )
        }
        capture("settings_poste_theme")
    }

    @Test fun accountSetupProviders() {
        render {
            AccountSetupScreen(
                onConnectImap = { _, _, _, _, _, _, _, _ -> Result.success(Unit) },
                onBack = {},
            )
        }
        capture("account_setup")
    }

    @Test fun accountSetupGmail() {
        render {
            AccountSetupScreen(
                onConnectImap = { _, _, _, _, _, _, _, _ -> Result.success(Unit) },
                onBack = {},
            )
        }
        compose.onNodeWithText("Gmail").performClick()
        capture("account_setup_gmail")
    }
}
