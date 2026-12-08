package dev.rc.poste.app.ui.inbox

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExtendedFloatingActionButton
import androidx.compose.material3.ModalDrawerSheet
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.SwipeToDismissBox
import androidx.compose.material3.SwipeToDismissBoxValue
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.PullToRefreshDefaults
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.material3.rememberDrawerState
import androidx.compose.material3.rememberSwipeToDismissBoxState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import dev.rc.poste.app.InboxFilter
import dev.rc.poste.app.InboxUiState
import dev.rc.poste.app.ui.accounts.AccountSwitcherSheet
import dev.rc.poste.app.ui.common.PosteSenderAvatar
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.mime.MimeCodec
import dev.rc.poste.core.model.DraftRecord
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.ProviderId
import dev.rc.poste.core.model.QueuedSend
import dev.rc.poste.core.model.QueuedSendStatus
import dev.rc.poste.core.model.SwipeAction
import dev.rc.poste.design.ConfirmDeleteSheet
import dev.rc.poste.design.FocusBlock
import dev.rc.poste.design.Group
import dev.rc.poste.design.GroupHeader
import dev.rc.poste.design.ListRow
import dev.rc.poste.design.Motion
import dev.rc.poste.design.Notice
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PosteChip
import dev.rc.poste.design.PosteIcon
import dev.rc.poste.design.PosteIconButton
import dev.rc.poste.design.PosteIcons
import dev.rc.poste.design.PosteSheet
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.RollingText
import dev.rc.poste.design.RowDivider
import dev.rc.poste.design.SenderAvatar
import dev.rc.poste.design.Shapes
import dev.rc.poste.design.Space
import dev.rc.poste.design.Status
import dev.rc.poste.design.StatusPill
import dev.rc.poste.design.TextAction
import dev.rc.poste.design.TopBarButton
import dev.rc.poste.design.TopBarEdge
import dev.rc.poste.design.TopBarHeight
import dev.rc.poste.design.UndoPill
import dev.rc.poste.design.animateColor
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.time.DayOfWeek
import java.time.Instant
import java.time.ZoneId
import java.time.temporal.TemporalAdjusters

class InboxActions(
    val onSelectFolder: (MailFolder) -> Unit,
    val onSelectFilter: (InboxFilter) -> Unit,
    val onSwitchAccount: (String) -> Unit,
    val onOpenMessage: (MessageSummary) -> Unit,
    val onOpenDraft: (DraftRecord) -> Unit,
    val onDeleteDraft: (String) -> Unit,
    val onCompose: () -> Unit,
    val onSearch: () -> Unit,
    val onSearchQuery: (String) -> Unit = { onSearch() },
    val onAddAccount: () -> Unit,
    val onSettings: () -> Unit,
    val onRefresh: () -> Unit,
    val onLoadMore: () -> Unit = {},
    val onSetRead: (List<String>, Boolean) -> Unit,
    val onSetStarred: (List<String>, Boolean) -> Unit,
    val onArchive: (List<String>) -> Unit,
    val onTrash: (List<String>) -> Unit,
    val onMoveToFolder: (List<String>, FolderRole, String?, String?) -> Unit = { _, _, _, _ -> },
    val onSnooze: (List<String>, Long, String) -> Unit = { _, _, _ -> },
    val onUnsnooze: (List<String>) -> Unit = {},
    val onReply: (MessageSummary, Boolean) -> Unit = { _, _ -> },
    val onForward: (MessageSummary) -> Unit = {},
    val onCancelQueuedSend: (String) -> Unit,
    val onRetryQueuedSend: (String) -> Unit,
    val onUndo: () -> Unit,
    val onClearUndo: () -> Unit,
    val onDismissDemoBanner: () -> Unit,
    val hasContactsPermission: () -> Boolean = { true },
    val onContactsPermissionChanged: () -> Unit = {},
    val onSetAccountAvatar: (String, ByteArray) -> Unit = { _, _ -> },
    val isGoogleOAuthAccount: (String) -> Boolean = { false },
    val onUpgradeGoogleOAuth: (String) -> Unit = {},
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun InboxScreen(
    state: InboxUiState,
    actions: InboxActions,
    nowMs: Long = System.currentTimeMillis(),
) {
    val drawerState = rememberDrawerState(DrawerValue.Closed)
    val scope = rememberCoroutineScope()
    val listState = rememberLazyListState()
    var showAccountSwitcher by remember { mutableStateOf(false) }
    var selectedIds by rememberSaveable { mutableStateOf(setOf<String>()) }
    var confirmTrash by remember { mutableStateOf(false) }
    var showSelectionMore by remember { mutableStateOf(false) }
    var showMoveFolder by remember { mutableStateOf(false) }
    var showSnoozeSheet by remember { mutableStateOf(false) }
    var confirmDeleteDraft by remember { mutableStateOf<DraftRecord?>(null) }

    // Always start cleanly at the top when switching folders, accounts, or filter tabs.
    LaunchedEffect(state.activeAccountId, state.activeFolder.path, state.filter) {
        if (listState.firstVisibleItemIndex > 0 || listState.firstVisibleItemScrollOffset > 0) {
            listState.scrollToItem(0)
        }
    }

    // Prune selection when folder or visible messages change.
    val visibleIdSet = remember(state.visibleMessages) { state.visibleMessages.mapTo(mutableSetOf()) { it.id } }
    LaunchedEffect(visibleIdSet, state.activeFolder.path) {
        selectedIds = selectedIds.intersect(visibleIdSet)
    }

    val selectionActive = selectedIds.isNotEmpty()
    val selectedMsgs = remember(state.visibleMessages, selectedIds) {
        state.visibleMessages.filter { it.id in selectedIds }
    }
    BackHandler(enabled = selectionActive || drawerState.isOpen) {
        when {
            drawerState.isOpen -> scope.launch { drawerState.close() }
            selectionActive -> selectedIds = emptySet()
        }
    }

    // Track scroll direction for collapsing Extended Compose FAB (never jumps on idle).
    val fabExpanded by remember(listState) {
        derivedStateOf { listState.firstVisibleItemIndex == 0 && listState.firstVisibleItemScrollOffset < 80 }
    }

    ModalNavigationDrawer(
        drawerState = drawerState,
        gesturesEnabled = !selectionActive,
        drawerContent = {
            MailboxDrawer(
                state = state,
                onSelectFolder = { folder ->
                    scope.launch { drawerState.close() }
                    actions.onSelectFolder(folder)
                },
                onOpenAccountSwitcher = {
                    scope.launch { drawerState.close() }
                    showAccountSwitcher = true
                },
                onAddAccount = {
                    scope.launch { drawerState.close() }
                    actions.onAddAccount()
                },
                onSettings = {
                    scope.launch { drawerState.close() }
                    actions.onSettings()
                },
            )
        },
    ) {
        InboxScaffold(
            state = state,
            actions = actions,
            nowMs = nowMs,
            listState = listState,
            selectedIds = selectedIds,
            selectionActive = selectionActive,
            fabExpanded = fabExpanded,
            onOpenDrawer = { scope.launch { drawerState.open() } },
            onOpenAccountSwitcher = { showAccountSwitcher = true },
            onToggleSelect = { id ->
                selectedIds = if (id in selectedIds) selectedIds - id else selectedIds + id
            },
            onSelectAll = { selectedIds = visibleIdSet },
            onClearSelection = { selectedIds = emptySet() },
            onRequestTrashSelected = { confirmTrash = true },
            onOpenMoveFolder = { showMoveFolder = true },
            onOpenSelectionMore = { showSelectionMore = true },
            onRequestDeleteDraft = { confirmDeleteDraft = it },
        )
    }

    if (showAccountSwitcher) {
        AccountSwitcherSheet(
            accounts = state.accounts,
            activeAccountId = state.activeAccountId,
            hideAddresses = state.preferences.hideEmailAddresses,
            showUnreadCounts = state.preferences.showUnreadCounts,
            unreadByAccount = state.inboxUnreadByAccount,
            onSelectAccount = actions.onSwitchAccount,
            onAddAccount = actions.onAddAccount,
            onOpenSettings = actions.onSettings,
            onDismiss = { showAccountSwitcher = false },
            hasContactsPermission = actions.hasContactsPermission,
            onContactsPermissionChanged = actions.onContactsPermissionChanged,
            onSetAccountAvatar = actions.onSetAccountAvatar,
            isGoogleOAuthAccount = actions.isGoogleOAuthAccount,
            onUpgradeGoogleOAuth = actions.onUpgradeGoogleOAuth,
        )
    }

    if (showSelectionMore && selectedMsgs.isNotEmpty()) {
        val context = LocalContext.current
        SelectionActionsSheet(
            selectedMessages = selectedMsgs,
            visibleMessages = state.visibleMessages,
            activeFolder = state.activeFolder,
            hideAddresses = state.preferences.hideEmailAddresses,
            onDismiss = { showSelectionMore = false },
            onReply = { msg, replyAll ->
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onReply(msg, replyAll)
            },
            onForward = { msg ->
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onForward(msg)
            },
            onMoveToFolder = {
                showSelectionMore = false
                showMoveFolder = true
            },
            onSnooze = {
                showSelectionMore = false
                showSnoozeSheet = true
            },
            onUnsnooze = {
                val ids = selectedIds.toList()
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onUnsnooze(ids)
            },
            onSetRead = { unread ->
                val ids = selectedIds.toList()
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onSetRead(ids, unread)
            },
            onSetStarred = { starred ->
                val ids = selectedIds.toList()
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onSetStarred(ids, starred)
            },
            onArchive = {
                val ids = selectedIds.toList()
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onArchive(ids)
            },
            onMoveToInbox = {
                val ids = selectedIds.toList()
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onMoveToFolder(ids, FolderRole.Inbox, null, "Inbox")
            },
            onReportSpam = {
                val ids = selectedIds.toList()
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onMoveToFolder(ids, FolderRole.Spam, null, null)
            },
            onSelectAllFromSender = { senderAddr ->
                val matching = state.visibleMessages
                    .filter { it.fromAddress.equals(senderAddr, ignoreCase = true) }
                    .map { it.id }
                selectedIds = selectedIds + matching
                showSelectionMore = false
            },
            onSearchSender = { senderAddr ->
                showSelectionMore = false
                selectedIds = emptySet()
                actions.onSearchQuery("from:$senderAddr")
            },
            onShareMessage = { msg ->
                showSelectionMore = false
                val shareText = buildString {
                    append(msg.subject.ifBlank { "(No subject)" })
                    append("\nFrom: ").append(msg.senderDisplay)
                    if (msg.fromAddress.isNotBlank() && !state.preferences.hideEmailAddresses) {
                        append(" <").append(msg.fromAddress).append(">")
                    }
                    val snippet = MailFormat.cleanSnippet(msg.snippet)
                    if (snippet.isNotBlank()) append("\n\n").append(snippet)
                }
                val intent = Intent(Intent.ACTION_SEND).apply {
                    type = "text/plain"
                    putExtra(Intent.EXTRA_SUBJECT, msg.subject)
                    putExtra(Intent.EXTRA_TEXT, shareText)
                }
                runCatching { context.startActivity(Intent.createChooser(intent, "Share email")) }
            },
            onCopySender = { senderAddr ->
                showSelectionMore = false
                val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                cm?.setPrimaryClip(ClipData.newPlainText("Email address", senderAddr))
            },
            onToggleSelectAll = {
                showSelectionMore = false
                selectedIds = if (selectedIds.size == visibleIdSet.size) emptySet() else visibleIdSet
            },
            onRequestTrash = {
                showSelectionMore = false
                confirmTrash = true
            },
        )
    }

    if (showMoveFolder && selectedMsgs.isNotEmpty()) {
        MoveToFolderSheet(
            count = selectedMsgs.size,
            folders = state.folders,
            activeFolder = state.activeFolder,
            onPick = { targetRole, path, label ->
                val ids = selectedIds.toList()
                showMoveFolder = false
                selectedIds = emptySet()
                actions.onMoveToFolder(ids, targetRole, path, label)
            },
            onDismiss = { showMoveFolder = false },
        )
    }

    if (showSnoozeSheet && selectedMsgs.isNotEmpty()) {
        InboxSnoozeSheet(
            count = selectedMsgs.size,
            nowMs = nowMs,
            onPick = { untilMs, label ->
                val ids = selectedIds.toList()
                showSnoozeSheet = false
                selectedIds = emptySet()
                actions.onSnooze(ids, untilMs, label)
            },
            onDismiss = { showSnoozeSheet = false },
        )
    }

    if (confirmTrash && selectedIds.isNotEmpty()) {
        val inTrash = state.activeFolder.role == FolderRole.Trash
        val count = selectedIds.size
        ConfirmDeleteSheet(
            title = if (inTrash) {
                if (count == 1) "Delete message permanently?" else "Delete $count messages permanently?"
            } else {
                if (count == 1) "Move to Trash?" else "Move $count messages to Trash?"
            },
            body = if (inTrash) {
                "This removes the selected mail from Poste permanently."
            } else {
                "You can recover it from Trash or tap Undo right after."
            },
            actionLabel = if (inTrash) "Delete" else "Trash",
            onConfirm = {
                val ids = selectedIds.toList()
                selectedIds = emptySet()
                confirmTrash = false
                actions.onTrash(ids)
            },
            onDismiss = { confirmTrash = false },
        )
    }

    confirmDeleteDraft?.let { draft ->
        ConfirmDeleteSheet(
            title = "Delete draft?",
            body = "“${draft.subject.ifBlank { "(No subject)" }}” will be permanently removed from Drafts.",
            actionLabel = "Delete",
            onConfirm = {
                confirmDeleteDraft = null
                actions.onDeleteDraft(draft.id)
            },
            onDismiss = { confirmDeleteDraft = null },
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalFoundationApi::class)
@Composable
private fun InboxScaffold(
    state: InboxUiState,
    actions: InboxActions,
    nowMs: Long,
    listState: LazyListState,
    selectedIds: Set<String>,
    selectionActive: Boolean,
    fabExpanded: Boolean,
    onOpenDrawer: () -> Unit,
    onOpenAccountSwitcher: () -> Unit,
    onToggleSelect: (String) -> Unit,
    onSelectAll: () -> Unit,
    onClearSelection: () -> Unit,
    onRequestTrashSelected: () -> Unit,
    onOpenMoveFolder: () -> Unit,
    onOpenSelectionMore: () -> Unit,
    onRequestDeleteDraft: (DraftRecord) -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val scrolled by remember(listState) {
        derivedStateOf { listState.firstVisibleItemIndex > 0 || listState.firstVisibleItemScrollOffset > 12 }
    }
    val headerRuleAlpha by animateFloatAsState(
        if (scrolled) 1f else 0f,
        Motion.orInstant(Poste.reducedMotion, Motion.fade()),
        label = "inboxRule",
    )
    val pullState = rememberPullToRefreshState()

    // Automatically trigger next-page loading when scrolling near the end of the list.
    val nearBottom by remember(listState) {
        derivedStateOf {
            val layout = listState.layoutInfo
            val lastVisible = layout.visibleItemsInfo.lastOrNull()?.index ?: 0
            layout.totalItemsCount > 4 && lastVisible >= layout.totalItemsCount - 2
        }
    }
    LaunchedEffect(nearBottom, state.visibleMessages.size, state.activeFolder.path) {
        if (nearBottom && state.visibleMessages.size >= 15 && !state.syncState.loadingMore && !state.syncState.syncing) {
            actions.onLoadMore()
        }
    }

    Box(Modifier.fillMaxSize().background(colors.canvas)) {
        Column(Modifier.fillMaxSize()) {
            // Top bar: switches cleanly into a contextual selection header when messages are selected.
            Row(
                Modifier
                    .fillMaxWidth()
                    .statusBarsPadding()
                    .height(TopBarHeight)
                    .padding(horizontal = TopBarEdge),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (selectionActive) {
                    val allSelected = state.visibleMessages.isNotEmpty() && selectedIds.size == state.visibleMessages.size
                    TopBarButton(PosteIcons.Close, "Cancel selection", onClearSelection)
                    Spacer(Modifier.width(Space.s8))
                    PosteText(
                        "${selectedIds.size} selected",
                        type.title,
                        Modifier.weight(1f),
                        maxLines = 1,
                    )
                    TextAction(
                        text = if (allSelected) "Deselect" else "Select all",
                        onClick = if (allSelected) onClearSelection else onSelectAll,
                    )
                } else {
                    TopBarButton(PosteIcons.Menu, "Open mailboxes", onOpenDrawer)
                    Spacer(Modifier.weight(1f))
                    TopBarButton(PosteIcons.Search, "Search mail", actions.onSearch)
                    Spacer(Modifier.width(Space.s4))
                    val accountLabel = when {
                        state.isUnified -> "All"
                        state.activeAccount != null -> MailFormat.initials(state.activeAccount.displayName, state.activeAccount.email)
                        else -> "P"
                    }
                    val accountSeed = state.activeAccount?.email ?: "all"
                    Box(
                        Modifier
                            .size(Space.touchTarget)
                            .clickable(role = Role.Button, onClick = onOpenAccountSwitcher)
                            .semantics { contentDescription = "Switch account" },
                        contentAlignment = Alignment.Center,
                    ) {
                        if (state.isUnified || state.activeAccount == null) {
                            SenderAvatar(initials = accountLabel, seed = accountSeed, size = 38.dp)
                        } else {
                            PosteSenderAvatar(
                                name = state.activeAccount.displayName,
                                address = state.activeAccount.email,
                                size = 38.dp,
                            )
                        }
                    }
                }
            }

            // Hairline appears cleanly once content scrolls under top bar.
            Box(
                Modifier
                    .fillMaxWidth()
                    .height(1.dp)
                    .graphicsLayer { alpha = headerRuleAlpha }
                    .background(colors.separator),
            )

            PullToRefreshBox(
                isRefreshing = state.syncState.syncing,
                onRefresh = actions.onRefresh,
                state = pullState,
                modifier = Modifier.weight(1f),
                indicator = {
                    PullToRefreshDefaults.Indicator(
                        state = pullState,
                        isRefreshing = state.syncState.syncing,
                        modifier = Modifier.align(Alignment.TopCenter),
                        containerColor = colors.surfaceRaised,
                        color = colors.accent,
                    )
                },
            ) {
                val bottomClearance = if (selectionActive) 104.dp else 108.dp
                LazyColumn(
                    state = listState,
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(bottom = bottomClearance),
                ) {
                    // Folder large title + quiet account / sync subtitle
                    item(key = "title") {
                        Column(Modifier.padding(horizontal = Space.s20, vertical = Space.s8)) {
                            Row(verticalAlignment = Alignment.Bottom) {
                                PosteText(state.activeFolder.name, type.largeTitle, Modifier.semantics { heading() })
                                if (state.preferences.showUnreadCounts && state.activeFolder.unreadCount > 0) {
                                    Spacer(Modifier.width(Space.s12))
                                    PosteText(
                                        "${state.activeFolder.unreadCount}",
                                        type.title,
                                        Modifier.padding(bottom = 3.dp),
                                        colors.textSecondary,
                                    )
                                }
                            }
                            val subtitleText = buildHeaderSubtitle(state, nowMs)
                            if (subtitleText != null) {
                                PosteText(
                                    subtitleText,
                                    type.label,
                                    Modifier.padding(top = Space.s4),
                                    colors.textSecondary,
                                    maxLines = 1,
                                )
                            }
                        }
                    }

                    // Offline / sync error notice if any
                    state.syncState.offlineError?.let { err ->
                        item(key = "sync-error") {
                            Notice(
                                text = err,
                                modifier = Modifier.padding(horizontal = Space.trayMargin, vertical = Space.s8),
                                action = "Retry",
                                onAction = actions.onRefresh,
                            )
                        }
                    }

                    // Active Undo-Send countdown banner in approved Night Indigo
                    val activeCountdown = state.queuedSends.firstOrNull {
                        it.status == QueuedSendStatus.Countdown || it.status == QueuedSendStatus.Sending
                    }
                    if (activeCountdown != null) {
                        item(key = "send-countdown-${activeCountdown.id}") {
                            UndoSendBanner(
                                send = activeCountdown,
                                hideAddresses = state.preferences.hideEmailAddresses,
                                onCancel = { actions.onCancelQueuedSend(activeCountdown.id) },
                                modifier = Modifier.padding(horizontal = Space.trayMargin, vertical = Space.s8),
                            )
                        }
                    }

                    // Quiet Demo banner when only Demo account exists (demonstrates value first, easy path to real account)
                    val onlyDemo = state.accounts.size == 1 && state.accounts.first().provider == ProviderId.Demo
                    if (onlyDemo && !state.demoBannerDismissed && state.activeFolder.role == FolderRole.Inbox) {
                        item(key = "demo-notice") {
                            Notice(
                                text = "Exploring Demo mailbox. Connect Gmail, Outlook or IMAP anytime.",
                                modifier = Modifier.padding(horizontal = Space.trayMargin, vertical = Space.s8),
                                action = "Add",
                                onAction = actions.onAddAccount,
                            )
                        }
                    }

                    // Quiet horizontal filter strip (for mail folders, not Drafts/Outbox)
                    if (state.activeFolder.role != FolderRole.Drafts && state.activeFolder.role != FolderRole.Outbox) {
                        item(key = "filters") {
                            LazyRow(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(top = Space.s8, bottom = Space.s8)
                                    .selectableGroup(),
                                contentPadding = PaddingValues(horizontal = Space.s16),
                                horizontalArrangement = Arrangement.spacedBy(Space.s8),
                            ) {
                                items(InboxFilter.entries) { filter ->
                                    PosteChip(
                                        text = filter.label,
                                        selected = state.filter == filter,
                                        onClick = { actions.onSelectFilter(filter) },
                                    )
                                }
                            }
                        }
                    }

                    // Folder body: Drafts, Outbox, or Date-grouped Messages
                    when (state.activeFolder.role) {
                        FolderRole.Drafts -> {
                            if (state.drafts.isEmpty()) {
                                item(key = "empty-drafts") {
                                    EmptyMailbox(
                                        icon = PosteIcons.Draft,
                                        title = "No drafts",
                                        body = "Drafts you start save automatically here until you send or delete them.",
                                    )
                                }
                            } else {
                                item(key = "drafts-header") {
                                    GroupHeader("Saved drafts", trailing = "${state.drafts.size}")
                                }
                                item(key = "drafts-group") {
                                    Group(Modifier.padding(horizontal = Space.trayMargin)) {
                                        state.drafts.forEachIndexed { idx, draft ->
                                            if (idx > 0) RowDivider(inset = Space.s20)
                                            DraftRow(
                                                draft = draft,
                                                nowMs = nowMs,
                                                hideAddresses = state.preferences.hideEmailAddresses,
                                                onOpen = { actions.onOpenDraft(draft) },
                                                onDelete = { onRequestDeleteDraft(draft) },
                                            )
                                        }
                                    }
                                }
                            }
                        }

                        FolderRole.Outbox -> {
                            if (state.queuedSends.isEmpty()) {
                                item(key = "empty-outbox") {
                                    EmptyMailbox(
                                        icon = PosteIcons.Outbox,
                                        title = "Outbox is empty",
                                        body = "Pending sends and messages waiting for a connection appear here.",
                                    )
                                }
                            } else {
                                item(key = "outbox-header") {
                                    GroupHeader("Pending sends", trailing = "${state.queuedSends.size}")
                                }
                                item(key = "outbox-group") {
                                    Group(Modifier.padding(horizontal = Space.trayMargin)) {
                                        state.queuedSends.forEachIndexed { idx, item ->
                                            if (idx > 0) RowDivider(inset = Space.s20)
                                            OutboxRow(
                                                item = item,
                                                hideAddresses = state.preferences.hideEmailAddresses,
                                                onCancel = { actions.onCancelQueuedSend(item.id) },
                                                onRetry = { actions.onRetryQueuedSend(item.id) },
                                            )
                                        }
                                    }
                                }
                            }
                        }

                        else -> {
                            if (state.dateGroups.isEmpty() && state.syncState.syncing) {
                                item(key = "loading-folder") {
                                    InboxLoadingSkeleton(Modifier.padding(horizontal = Space.trayMargin, vertical = Space.s12))
                                }
                            } else if (state.dateGroups.isEmpty()) {
                                item(key = "empty-mail") {
                                    val (icon, title, body) = emptyCopyFor(state.activeFolder.role, state.filter)
                                    EmptyMailbox(icon = icon, title = title, body = body)
                                }
                            } else {
                                state.dateGroups.forEach { group ->
                                    item(key = "hdr-${group.bucket.name}") {
                                        GroupHeader(
                                            text = group.bucket.label,
                                            trailing = "${group.messages.size}",
                                        )
                                    }
                                    item(key = "grp-${group.bucket.name}") {
                                        Group(Modifier.padding(horizontal = Space.trayMargin)) {
                                            group.messages.forEachIndexed { idx, message ->
                                                key(message.id) {
                                                    if (idx > 0) RowDivider(inset = 68.dp)
                                                    SwipeableMessageRow(
                                                        message = message,
                                                        nowMs = nowMs,
                                                        compact = state.preferences.compactRows,
                                                        hideAddresses = state.preferences.hideEmailAddresses,
                                                        isSentFolder = state.activeFolder.role == FolderRole.Sent,
                                                        selectionMode = selectionActive,
                                                        selected = message.id in selectedIds,
                                                        swipeRight = if (selectionActive) SwipeAction.None else state.preferences.swipeRightAction,
                                                        swipeLeft = if (selectionActive) SwipeAction.None else state.preferences.swipeLeftAction,
                                                        onClick = {
                                                            if (selectionActive) onToggleSelect(message.id) else actions.onOpenMessage(message)
                                                        },
                                                        onLongClick = { onToggleSelect(message.id) },
                                                        onAvatarClick = { onToggleSelect(message.id) },
                                                        onToggleStar = { actions.onSetStarred(listOf(message.id), !message.starred) },
                                                        onSwipeAction = { swipe ->
                                                            when (swipe) {
                                                                SwipeAction.Archive -> actions.onArchive(listOf(message.id))
                                                                SwipeAction.ToggleRead -> actions.onSetRead(listOf(message.id), !message.unread)
                                                                SwipeAction.ToggleStar -> actions.onSetStarred(listOf(message.id), !message.starred)
                                                                SwipeAction.Trash -> actions.onTrash(listOf(message.id))
                                                                SwipeAction.None -> Unit
                                                            }
                                                        },
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }
                                if (state.syncState.loadingMore) {
                                    item(key = "loading-more") {
                                        Box(
                                            Modifier.fillMaxWidth().padding(vertical = Space.s16),
                                            contentAlignment = Alignment.Center,
                                        ) {
                                            PosteText("Loading older mail…", type.caption, color = colors.textSecondary)
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

        // Floating UndoPill clear above Compose FAB / Navigation bar
        UndoPill(
            visible = state.undoReceipt != null && !selectionActive,
            text = state.undoReceipt?.label.orEmpty(),
            onUndo = actions.onUndo,
            onTimeout = actions.onClearUndo,
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(bottom = 94.dp, start = Space.s16, end = Space.s16),
        )

        // Extended Compose FAB (bottom-right, collapses smoothly on scroll, hidden during selection)
        AnimatedVisibility(
            visible = !selectionActive,
            modifier = Modifier
                .align(Alignment.BottomEnd)
                .navigationBarsPadding()
                .padding(end = Space.s16, bottom = Space.s16),
            enter = fadeIn(Motion.orInstant(Poste.reducedMotion, tween(180))),
            exit = fadeOut(Motion.orInstant(Poste.reducedMotion, tween(140))),
        ) {
            ExtendedFloatingActionButton(
                onClick = actions.onCompose,
                expanded = fabExpanded,
                shape = Shapes.inset,
                containerColor = colors.accent,
                contentColor = colors.onAccent,
                icon = {
                    PosteIcon(PosteIcons.Compose, contentDescription = "Compose", tint = colors.onAccent, size = 22.dp)
                },
                text = {
                    PosteText("Compose", type.bodyStrong, color = colors.onAccent, maxLines = 1)
                },
            )
        }

        // Full-width thumb-reachable Multi-Selection Action Dock (6 instant actions + rich More sheet)
        AnimatedVisibility(
            visible = selectionActive,
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .navigationBarsPadding()
                .padding(horizontal = Space.s12, vertical = Space.s12),
            enter = slideInVertically(Motion.orInstant(Poste.reducedMotion, Motion.move())) { it } + fadeIn(),
            exit = slideOutVertically(Motion.orInstant(Poste.reducedMotion, Motion.move())) { it } + fadeOut(),
        ) {
            val selectedMsgs = state.visibleMessages.filter { it.id in selectedIds }
            val anyUnread = selectedMsgs.any { it.unread }
            val allStarred = selectedMsgs.isNotEmpty() && selectedMsgs.all { it.starred }
            val restoreToInbox = state.activeFolder.role in setOf(
                FolderRole.Archive,
                FolderRole.Trash,
                FolderRole.Spam,
                FolderRole.Snoozed,
            )
            Row(
                Modifier
                    .fillMaxWidth()
                    .clip(Shapes.card)
                    .background(colors.surfaceHigh)
                    .border(1.dp, colors.separator, Shapes.card)
                    .padding(horizontal = Space.s8, vertical = 6.dp),
                horizontalArrangement = Arrangement.SpaceEvenly,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PosteIconButton(
                    icon = if (restoreToInbox) PosteIcons.Inbox else PosteIcons.Archive,
                    contentDescription = if (restoreToInbox) "Move to Inbox" else "Archive selected",
                    onClick = {
                        val ids = selectedIds.toList()
                        onClearSelection()
                        if (restoreToInbox) {
                            actions.onMoveToFolder(ids, FolderRole.Inbox, null, "Inbox")
                        } else {
                            actions.onArchive(ids)
                        }
                    },
                )
                PosteIconButton(
                    icon = if (anyUnread) PosteIcons.MailOpen else PosteIcons.Mail,
                    contentDescription = if (anyUnread) "Mark read" else "Mark unread",
                    onClick = {
                        val ids = selectedIds.toList()
                        onClearSelection()
                        actions.onSetRead(ids, !anyUnread)
                    },
                )
                PosteIconButton(
                    icon = if (allStarred) PosteIcons.StarFilled else PosteIcons.StarOutline,
                    contentDescription = if (allStarred) "Remove star" else "Star selected",
                    onClick = {
                        val ids = selectedIds.toList()
                        onClearSelection()
                        actions.onSetStarred(ids, !allStarred)
                    },
                    tint = if (allStarred) colors.star else colors.textPrimary,
                )
                PosteIconButton(
                    icon = PosteIcons.Folder,
                    contentDescription = "Move to folder",
                    onClick = onOpenMoveFolder,
                )
                PosteIconButton(
                    icon = PosteIcons.Trash,
                    contentDescription = "Trash selected",
                    onClick = onRequestTrashSelected,
                    tint = colors.danger,
                )
                PosteIconButton(
                    icon = PosteIcons.More,
                    contentDescription = "More actions",
                    onClick = onOpenSelectionMore,
                )
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalFoundationApi::class)
@Composable
private fun SwipeableMessageRow(
    message: MessageSummary,
    nowMs: Long,
    compact: Boolean,
    hideAddresses: Boolean,
    isSentFolder: Boolean,
    selectionMode: Boolean,
    selected: Boolean,
    swipeRight: SwipeAction,
    swipeLeft: SwipeAction,
    onClick: () -> Unit,
    onLongClick: () -> Unit,
    onAvatarClick: () -> Unit,
    onToggleStar: () -> Unit,
    onSwipeAction: (SwipeAction) -> Unit,
) {
    val colors = Poste.colors
    val haptic = LocalHapticFeedback.current
    if (swipeRight == SwipeAction.None && swipeLeft == SwipeAction.None) {
        MessageRowContent(
            message = message,
            nowMs = nowMs,
            compact = compact,
            hideAddresses = hideAddresses,
            isSentFolder = isSentFolder,
            selectionMode = selectionMode,
            selected = selected,
            onClick = onClick,
            onLongClick = onLongClick,
            onAvatarClick = onAvatarClick,
            onToggleStar = onToggleStar,
        )
        return
    }

    val dismissState = rememberSwipeToDismissBoxState(
        positionalThreshold = { it * 0.30f },
    )
    LaunchedEffect(dismissState.currentValue) {
        when (dismissState.currentValue) {
            SwipeToDismissBoxValue.StartToEnd -> if (swipeRight != SwipeAction.None) {
                haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                onSwipeAction(swipeRight)
                dismissState.reset()
            }
            SwipeToDismissBoxValue.EndToStart -> if (swipeLeft != SwipeAction.None) {
                haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                onSwipeAction(swipeLeft)
                dismissState.reset()
            }
            SwipeToDismissBoxValue.Settled -> Unit
        }
    }

    SwipeToDismissBox(
        state = dismissState,
        enableDismissFromStartToEnd = swipeRight != SwipeAction.None,
        enableDismissFromEndToStart = swipeLeft != SwipeAction.None,
        backgroundContent = {
            val dir = dismissState.dismissDirection
            val action = when (dir) {
                SwipeToDismissBoxValue.StartToEnd -> swipeRight
                SwipeToDismissBoxValue.EndToStart -> swipeLeft
                else -> SwipeAction.None
            }
            val bg = when (action) {
                SwipeAction.Archive -> colors.positiveContainer
                SwipeAction.Trash -> colors.dangerContainer
                SwipeAction.ToggleStar -> colors.warningContainer
                SwipeAction.ToggleRead -> colors.accentContainer
                SwipeAction.None -> colors.surfaceRaised
            }
            val fg = when (action) {
                SwipeAction.Archive -> colors.positive
                SwipeAction.Trash -> colors.danger
                SwipeAction.ToggleStar -> colors.star
                SwipeAction.ToggleRead -> colors.accentText
                SwipeAction.None -> colors.textSecondary
            }
            val icon = when (action) {
                SwipeAction.Archive -> PosteIcons.Archive
                SwipeAction.Trash -> PosteIcons.Trash
                SwipeAction.ToggleStar -> PosteIcons.StarFilled
                SwipeAction.ToggleRead -> if (message.unread) PosteIcons.MailOpen else PosteIcons.Mail
                SwipeAction.None -> PosteIcons.Archive
            }
            val label = when (action) {
                SwipeAction.Archive -> "Archive"
                SwipeAction.Trash -> "Trash"
                SwipeAction.ToggleStar -> if (message.starred) "Unstar" else "Star"
                SwipeAction.ToggleRead -> if (message.unread) "Read" else "Unread"
                SwipeAction.None -> ""
            }
            val align = if (dir == SwipeToDismissBoxValue.EndToStart) Alignment.CenterEnd else Alignment.CenterStart
            Box(
                Modifier
                    .fillMaxSize()
                    .background(bg)
                    .padding(horizontal = Space.s20),
                contentAlignment = align,
            ) {
                if (action != SwipeAction.None) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        PosteIcon(icon, null, tint = fg, size = 20.dp)
                        Spacer(Modifier.width(Space.s8))
                        PosteText(label, Poste.type.labelStrong, color = fg)
                    }
                }
            }
        },
        content = {
            MessageRowContent(
                message = message,
                nowMs = nowMs,
                compact = compact,
                hideAddresses = hideAddresses,
                isSentFolder = isSentFolder,
                selectionMode = selectionMode,
                selected = selected,
                onClick = onClick,
                onLongClick = onLongClick,
                onAvatarClick = onAvatarClick,
                onToggleStar = onToggleStar,
            )
        },
    )
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun MessageRowContent(
    message: MessageSummary,
    nowMs: Long,
    compact: Boolean,
    hideAddresses: Boolean,
    isSentFolder: Boolean,
    selectionMode: Boolean,
    selected: Boolean,
    onClick: () -> Unit,
    onLongClick: () -> Unit,
    onAvatarClick: () -> Unit,
    onToggleStar: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = animateColor(
        when {
            selected -> colors.accentScale[4]
            pressed -> colors.surfaceHigh
            else -> colors.surfaceRaised
        },
    )
    val recipientParsed = remember(isSentFolder, message.to) {
        if (isSentFolder && message.to.isNotBlank()) {
            MimeCodec.parseMailboxAddress(message.to.substringBefore(',').trim())
        } else {
            null
        }
    }
    val avatarName = recipientParsed?.first?.ifBlank { recipientParsed.second.substringBefore('@') } ?: message.fromName
    val avatarAddress = recipientParsed?.second?.ifBlank { message.fromAddress } ?: message.fromAddress
    val senderName = if (recipientParsed != null) {
        val label = recipientParsed.first.ifBlank {
            if (hideAddresses) MailFormat.maskAddress(recipientParsed.second) else recipientParsed.second
        }
        "To: $label"
    } else if (message.fromName.isNotBlank()) {
        message.fromName
    } else if (hideAddresses) {
        MailFormat.maskAddress(message.fromAddress)
    } else {
        message.fromAddress
    }
    val cleanSnippet = remember(message.snippet, hideAddresses) {
        MailFormat.maskAddressesInText(MailFormat.cleanSnippet(message.snippet), hideAddresses)
    }

    Row(
        Modifier
            .fillMaxWidth()
            .background(bg)
            .combinedClickable(
                interactionSource = interaction,
                indication = null,
                onClick = onClick,
                onLongClick = onLongClick,
            )
            .padding(
                start = Space.s16,
                end = Space.s8,
                top = if (compact) 11.dp else 13.dp,
                bottom = if (compact) 11.dp else 13.dp,
            ),
        verticalAlignment = Alignment.Top,
    ) {
        PosteSenderAvatar(
            name = avatarName,
            address = avatarAddress,
            size = 40.dp,
            selectionMode = selectionMode,
            selected = selected,
            onClick = onAvatarClick,
            modifier = Modifier.padding(top = 2.dp),
        )
        Spacer(Modifier.width(Space.s12))
        Column(Modifier.weight(1f)) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Row(
                    Modifier.weight(1f),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    PosteText(
                        text = senderName,
                        style = if (message.unread) type.bodyStrong.copy(fontWeight = FontWeight(700)) else type.body,
                        color = if (message.unread) colors.textPrimary else colors.textSecondary,
                        maxLines = 1,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (message.threadCount > 1) {
                        Spacer(Modifier.width(6.dp))
                        Box(
                            Modifier
                                .clip(Shapes.pill)
                                .background(colors.surfaceHigh)
                                .padding(horizontal = 6.dp, vertical = 1.dp),
                        ) {
                            PosteText(
                                "${message.threadCount}",
                                type.caption.copy(fontWeight = FontWeight(600)),
                                color = colors.textSecondary,
                                maxLines = 1,
                            )
                        }
                    }
                }
                PosteText(
                    text = MailFormat.listTime(message.timestampMs, nowMs),
                    style = type.caption.copy(fontWeight = if (message.unread) FontWeight(650) else FontWeight(450)),
                    color = if (message.unread) colors.accentText else colors.textSecondary,
                    maxLines = 1,
                    modifier = Modifier.padding(start = Space.s8),
                )
            }
            Spacer(Modifier.height(2.dp))
            PosteText(
                text = message.subject.ifBlank { "(No subject)" },
                style = if (message.unread) {
                    type.bodyStrong.copy(fontWeight = FontWeight(650))
                } else {
                    type.body
                },
                color = if (message.unread) colors.textPrimary else colors.textPrimary.copy(alpha = 0.76f),
                maxLines = 1,
            )
            if (!compact && cleanSnippet.isNotBlank()) {
                Spacer(Modifier.height(2.dp))
                PosteText(
                    text = cleanSnippet,
                    style = type.label,
                    color = if (message.unread) colors.textSecondary else colors.textSecondary.copy(alpha = 0.74f),
                    maxLines = 1,
                )
            }
            if (message.hasAttachments || message.snoozedUntilMs != null) {
                Spacer(Modifier.height(6.dp))
                Row(
                    horizontalArrangement = Arrangement.spacedBy(Space.s8),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (message.hasAttachments) {
                        Row(
                            Modifier
                                .clip(Shapes.pill)
                                .background(colors.surface)
                                .padding(horizontal = 9.dp, vertical = 3.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            PosteIcon(PosteIcons.Attachment, null, tint = colors.textSecondary, size = 13.dp)
                            Spacer(Modifier.width(4.dp))
                            PosteText(
                                message.attachmentPreviewName ?: "${message.attachmentCount.coerceAtLeast(1)} file",
                                type.caption,
                                color = colors.textSecondary,
                                maxLines = 1,
                                modifier = Modifier.widthIn(max = 160.dp),
                            )
                        }
                    }
                    if (message.snoozedUntilMs != null) {
                        StatusPill("Snoozed", Status.Warning)
                    }
                }
            }
        }
        // Star button (48dp touch target, quiet outline when off, warm amber filled when on)
        PosteIconButton(
            icon = if (message.starred) PosteIcons.StarFilled else PosteIcons.StarOutline,
            contentDescription = if (message.starred) "Remove star" else "Star message",
            onClick = onToggleStar,
            tint = if (message.starred) colors.star else colors.textDisabled,
            iconSize = 20.dp,
        )
    }
}

@Composable
private fun DraftRow(
    draft: DraftRecord,
    nowMs: Long,
    hideAddresses: Boolean,
    onOpen: () -> Unit,
    onDelete: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val recipient = draft.to.ifBlank { "No recipient" }
    val shownRecipient = MailFormat.maskAddressesInText(recipient, hideAddresses)
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onOpen)
            .padding(start = Space.s20, end = Space.s8, top = 14.dp, bottom = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                StatusPill("Draft", Status.Warning)
                Spacer(Modifier.width(Space.s8))
                PosteText(shownRecipient, type.label, color = colors.textSecondary, maxLines = 1, modifier = Modifier.weight(1f))
                PosteText(MailFormat.listTime(draft.updatedAtMs, nowMs), type.caption, color = colors.textSecondary, maxLines = 1)
            }
            Spacer(Modifier.height(6.dp))
            PosteText(draft.subject.ifBlank { "(No subject)" }, type.bodyStrong, maxLines = 1)
            if (draft.body.isNotBlank()) {
                Spacer(Modifier.height(2.dp))
                PosteText(MailFormat.snippetFrom(draft.body), type.label, color = colors.textSecondary, maxLines = 1)
            }
        }
        PosteIconButton(
            icon = PosteIcons.Trash,
            contentDescription = "Delete draft",
            onClick = onDelete,
            tint = colors.danger,
            iconSize = 20.dp,
        )
    }
}

@Composable
private fun OutboxRow(
    item: QueuedSend,
    hideAddresses: Boolean,
    onCancel: () -> Unit,
    onRetry: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    Column(Modifier.fillMaxWidth().padding(Space.s16)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            PosteText(
                MailFormat.maskAddressesInText(item.to, hideAddresses),
                type.bodyStrong,
                Modifier.weight(1f),
                maxLines = 1,
            )
            val (label, status) = when (item.status) {
                QueuedSendStatus.Countdown -> "Sending soon" to Status.Warning
                QueuedSendStatus.Sending -> "Sending…" to Status.Positive
                QueuedSendStatus.WaitingOnline -> "Waiting" to Status.Neutral
                QueuedSendStatus.Uncertain -> "Check Sent" to Status.Warning
                QueuedSendStatus.Failed -> "Failed" to Status.Danger
            }
            StatusPill(label, status)
        }
        Spacer(Modifier.height(4.dp))
        PosteText(item.subject.ifBlank { "(No subject)" }, type.label, color = colors.textSecondary, maxLines = 1)
        if (!item.lastError.isNullOrBlank()) {
            Spacer(Modifier.height(4.dp))
            PosteText(item.lastError!!, type.caption, color = colors.danger, maxLines = 2)
        }
        Spacer(Modifier.height(8.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s8)) {
            if (item.status != QueuedSendStatus.Sending) {
                TextAction("Edit as draft", onCancel, color = colors.textSecondary)
                if (item.status == QueuedSendStatus.Failed || item.status == QueuedSendStatus.WaitingOnline) {
                    TextAction("Send now", onRetry)
                }
            }
        }
    }
}

/** Approved Night indigo focused banner for live Undo-Send countdown. */
@Composable
private fun UndoSendBanner(
    send: QueuedSend,
    hideAddresses: Boolean,
    onCancel: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = Poste.colors
    val type = Poste.type
    var remainingSec by remember(send.id, send.sendAfterMs) {
        mutableLongStateOf(((send.sendAfterMs - System.currentTimeMillis()) / 1000L).coerceAtLeast(0L))
    }
    LaunchedEffect(send.id, send.sendAfterMs, send.status) {
        while (send.status == QueuedSendStatus.Countdown) {
            remainingSec = ((send.sendAfterMs - System.currentTimeMillis() + 999L) / 1000L).coerceAtLeast(0L)
            if (remainingSec <= 0L) break
            delay(250)
        }
    }
    FocusBlock(modifier = modifier) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            PosteIcon(PosteIcons.Send, null, tint = colors.focusCardAccent, size = 20.dp)
            Spacer(Modifier.width(Space.s12))
            Column(Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PosteText(
                        if (send.status == QueuedSendStatus.Sending) "Sending now" else "Sending in ",
                        type.bodyStrong,
                        color = colors.textPrimary,
                    )
                    if (send.status == QueuedSendStatus.Countdown) {
                        RollingText("${remainingSec}s", type.bodyStrong, colors.focusCardAccent)
                    }
                }
                PosteText(
                    "To ${MailFormat.maskAddressesInText(send.to, hideAddresses)} · ${send.subject.ifBlank { "(No subject)" }}",
                    type.caption,
                    color = colors.textSecondary,
                    maxLines = 1,
                )
            }
            if (send.status == QueuedSendStatus.Countdown) {
                TextAction("Cancel", onCancel, color = colors.focusCardAccent)
            }
        }
    }
}

@Composable
private fun MailboxDrawer(
    state: InboxUiState,
    onSelectFolder: (MailFolder) -> Unit,
    onOpenAccountSwitcher: () -> Unit,
    onAddAccount: () -> Unit,
    onSettings: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    ModalDrawerSheet(
        drawerContainerColor = colors.surface,
        drawerContentColor = colors.textPrimary,
        drawerShape = RoundedCornerShape(topEnd = 28.dp, bottomEnd = 28.dp),
        windowInsets = WindowInsets.navigationBars,
        modifier = Modifier.widthIn(max = 312.dp),
    ) {
        Column(
            Modifier
                .fillMaxHeight()
                .statusBarsPadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = Space.s12, vertical = Space.s16),
        ) {
            // Wordmark & account anchor
            PosteText("Poste", type.title, Modifier.padding(horizontal = Space.s12, vertical = Space.s8))
            Spacer(Modifier.height(Space.s8))

            // Account switcher pill inside drawer
            val active = state.activeAccount
            val title = if (state.isUnified) "All accounts" else active?.label ?: "Demo mailbox"
            val subtitle = when {
                state.isUnified -> "${state.accounts.size} mailboxes"
                active != null -> {
                    val addr = if (state.preferences.hideEmailAddresses) MailFormat.maskAddress(active.email) else active.email
                    "$addr · ${active.provider.displayName}"
                }
                else -> ""
            }
            Row(
                Modifier
                    .fillMaxWidth()
                    .clip(Shapes.inset)
                    .background(colors.surfaceRaised)
                    .clickable(role = Role.Button, onClick = onOpenAccountSwitcher)
                    .padding(Space.s12),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (state.isUnified || active == null) {
                    SenderAvatar(
                        initials = if (state.isUnified) "ALL" else MailFormat.initials(active?.displayName.orEmpty(), active?.email.orEmpty()),
                        seed = active?.email ?: "all",
                        size = 38.dp,
                    )
                } else {
                    PosteSenderAvatar(
                        name = active.displayName,
                        address = active.email,
                        size = 38.dp,
                    )
                }
                Spacer(Modifier.width(Space.s12))
                Column(Modifier.weight(1f)) {
                    PosteText(title, type.labelStrong, maxLines = 1)
                    PosteText(subtitle, type.caption, color = colors.textSecondary, maxLines = 1)
                }
                PosteIcon(PosteIcons.ChevronDown, null, tint = colors.textSecondary, size = 18.dp)
            }

            Spacer(Modifier.height(Space.s20))
            PosteText("Mailboxes", type.caption, Modifier.padding(horizontal = Space.s12, vertical = Space.s4), colors.textSecondary)
            Spacer(Modifier.height(Space.s4))

            state.folders.forEach { folder ->
                val selected = folder.path == state.activeFolder.path && folder.role == state.activeFolder.role
                DrawerFolderRow(
                    folder = folder,
                    selected = selected,
                    showCount = state.preferences.showUnreadCounts || folder.role == FolderRole.Drafts || folder.role == FolderRole.Outbox,
                    onClick = { onSelectFolder(folder) },
                )
            }

            Spacer(Modifier.height(Space.s16))
            Box(Modifier.fillMaxWidth().padding(horizontal = Space.s12).height(1.dp).background(colors.separator))
            Spacer(Modifier.height(Space.s12))

            DrawerActionRow(PosteIcons.Plus, "Add account", tint = colors.accentText, onClick = onAddAccount)
            DrawerActionRow(PosteIcons.Settings, "Settings", onClick = onSettings)
            Spacer(Modifier.height(Space.s16))
        }
    }
}

@Composable
private fun DrawerFolderRow(
    folder: MailFolder,
    selected: Boolean,
    showCount: Boolean,
    onClick: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val bg = if (selected) colors.accentSelected else Color.Transparent
    val ink = if (selected) colors.accentScale[12] else colors.textPrimary
    val iconTint = if (selected) colors.accentScale[12] else colors.textSecondary
    Row(
        Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .clip(Shapes.pill)
            .background(bg)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = Space.s16, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PosteIcon(iconForRole(folder.role), null, tint = iconTint, size = 20.dp)
        Spacer(Modifier.width(Space.s16))
        PosteText(folder.name, if (selected) type.bodyStrong else type.body, Modifier.weight(1f), color = ink, maxLines = 1)
        val count = if (folder.role == FolderRole.Drafts || folder.role == FolderRole.Outbox) folder.totalCount else folder.unreadCount
        if (showCount && count > 0) {
            PosteText(
                count.toString(),
                type.labelStrong,
                color = if (selected) colors.accentScale[12] else colors.textSecondary,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun DrawerActionRow(
    icon: ImageVector,
    label: String,
    tint: Color = Poste.colors.textPrimary,
    onClick: () -> Unit,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .clip(Shapes.pill)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = Space.s16, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PosteIcon(icon, null, tint = tint, size = 20.dp)
        Spacer(Modifier.width(Space.s16))
        PosteText(label, Poste.type.body, color = tint, maxLines = 1)
    }
}

@Composable
private fun InboxLoadingSkeleton(modifier: Modifier = Modifier) {
    val colors = Poste.colors
    Group(modifier) {
        repeat(4) { idx ->
            if (idx > 0) RowDivider(inset = 68.dp)
            Row(
                Modifier.fillMaxWidth().padding(Space.s16),
                verticalAlignment = Alignment.Top,
            ) {
                Box(Modifier.size(40.dp).clip(CircleShape).background(colors.surfaceHigh))
                Spacer(Modifier.width(Space.s12))
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Box(Modifier.fillMaxWidth(0.42f).height(14.dp).clip(Shapes.pill).background(colors.surfaceHigh))
                        Spacer(Modifier.weight(1f))
                        Box(Modifier.width(36.dp).height(11.dp).clip(Shapes.pill).background(colors.surfaceHigh))
                    }
                    Box(Modifier.fillMaxWidth(0.74f).height(14.dp).clip(Shapes.pill).background(colors.surfaceHigh))
                    Box(Modifier.fillMaxWidth(0.92f).height(12.dp).clip(Shapes.pill).background(colors.surfaceHigh.copy(alpha = 0.65f)))
                }
            }
        }
    }
}

@Composable
private fun EmptyMailbox(icon: ImageVector, title: String, body: String) {
    val colors = Poste.colors
    val type = Poste.type
    Column(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = Space.s32, vertical = Space.s48),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Box(
            Modifier
                .size(56.dp)
                .clip(CircleShape)
                .background(colors.surfaceRaised),
            contentAlignment = Alignment.Center,
        ) {
            PosteIcon(icon, null, tint = colors.textSecondary, size = 26.dp)
        }
        Spacer(Modifier.height(Space.s16))
        PosteText(title, type.title)
        Spacer(Modifier.height(Space.s8))
        PosteText(
            body,
            type.body,
            color = colors.textSecondary,
            align = androidx.compose.ui.text.style.TextAlign.Center,
        )
    }
}

private fun buildHeaderSubtitle(state: InboxUiState, nowMs: Long): String? {
    val parts = mutableListOf<String>()
    if (state.isUnified) {
        parts += "All accounts"
    } else {
        state.activeAccount?.let { acc ->
            val addr = if (state.preferences.hideEmailAddresses) MailFormat.maskAddress(acc.email) else acc.email
            parts += if (acc.provider == ProviderId.Demo) "Demo · $addr" else addr
        }
    }
    if (state.syncState.offlineError != null) {
        val synced = state.syncState.lastSyncAtMs?.let { "Last synced ${MailFormat.relativeAge(nowMs - it)}" }
        parts += if (synced != null) "Offline · $synced" else "Offline"
    }
    return parts.joinToString(" · ").ifBlank { null }
}

private fun iconForRole(role: FolderRole): ImageVector = when (role) {
    FolderRole.Inbox -> PosteIcons.Inbox
    FolderRole.Starred -> PosteIcons.StarOutline
    FolderRole.Sent -> PosteIcons.Send
    FolderRole.Drafts -> PosteIcons.Draft
    FolderRole.Outbox -> PosteIcons.Outbox
    FolderRole.Snoozed -> PosteIcons.Clock
    FolderRole.Archive -> PosteIcons.Archive
    FolderRole.All -> PosteIcons.Mail
    FolderRole.Spam -> PosteIcons.Shield
    FolderRole.Trash -> PosteIcons.Trash
    FolderRole.Label -> PosteIcons.Label
    FolderRole.Regular -> PosteIcons.Folder
}

private fun emptyCopyFor(role: FolderRole, filter: InboxFilter): Triple<ImageVector, String, String> {
    if (filter != InboxFilter.All) {
        return Triple(
            PosteIcons.Inbox,
            "No ${filter.label.lowercase()} mail",
            "Everything matching “${filter.label}” in this mailbox has been cleared.",
        )
    }
    return when (role) {
        FolderRole.Inbox -> Triple(PosteIcons.Inbox, "Inbox zero", "Nothing waiting for your attention right now.")
        FolderRole.Starred -> Triple(PosteIcons.StarOutline, "No starred mail", "Star messages you want to come back to.")
        FolderRole.Sent -> Triple(PosteIcons.Send, "No sent messages", "Mail you send will appear here.")
        FolderRole.Snoozed -> Triple(PosteIcons.Clock, "Nothing snoozed", "Snoozed mail hides locally until its reminder arrives.")
        FolderRole.Archive -> Triple(PosteIcons.Archive, "Archive is empty", "Archived messages stay searchable out of your inbox.")
        FolderRole.Trash -> Triple(PosteIcons.Trash, "Trash is empty", "Deleted messages land here before permanent removal.")
        else -> Triple(PosteIcons.Folder, "No messages here", "This mailbox has no cached messages yet.")
    }
}

@Composable
private fun SelectionActionsSheet(
    selectedMessages: List<MessageSummary>,
    visibleMessages: List<MessageSummary>,
    activeFolder: MailFolder,
    hideAddresses: Boolean,
    onDismiss: () -> Unit,
    onReply: (MessageSummary, Boolean) -> Unit,
    onForward: (MessageSummary) -> Unit,
    onMoveToFolder: () -> Unit,
    onSnooze: () -> Unit,
    onUnsnooze: () -> Unit,
    onSetRead: (Boolean) -> Unit,
    onSetStarred: (Boolean) -> Unit,
    onArchive: () -> Unit,
    onMoveToInbox: () -> Unit,
    onReportSpam: () -> Unit,
    onSelectAllFromSender: (String) -> Unit,
    onSearchSender: (String) -> Unit,
    onShareMessage: (MessageSummary) -> Unit,
    onCopySender: (String) -> Unit,
    onToggleSelectAll: () -> Unit,
    onRequestTrash: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val count = selectedMessages.size
    val single = selectedMessages.singleOrNull()
    val anyUnread = selectedMessages.any { it.unread }
    val allStarred = selectedMessages.all { it.starred }
    val allSelected = visibleMessages.isNotEmpty() && count == visibleMessages.size
    val inTrash = activeFolder.role == FolderRole.Trash
    val inSpam = activeFolder.role == FolderRole.Spam
    val inSnoozed = activeFolder.role == FolderRole.Snoozed
    val restoreToInbox = activeFolder.role in setOf(
        FolderRole.Archive,
        FolderRole.Trash,
        FolderRole.Spam,
        FolderRole.Snoozed,
    )

    val uniqueSenders = remember(selectedMessages) {
        selectedMessages.mapNotNull { it.fromAddress.trim().lowercase().ifBlank { null } }.distinct()
    }
    val sharedSenderAddr = uniqueSenders.singleOrNull()
    val sharedSenderLabel = remember(selectedMessages, sharedSenderAddr, hideAddresses) {
        val sample = selectedMessages.firstOrNull()
        when {
            sample == null -> ""
            sample.fromName.isNotBlank() -> sample.fromName
            sharedSenderAddr != null -> if (hideAddresses) MailFormat.maskAddress(sharedSenderAddr) else sharedSenderAddr
            else -> ""
        }
    }
    val totalFromSharedSender = remember(visibleMessages, sharedSenderAddr) {
        if (sharedSenderAddr == null) 0
        else visibleMessages.count { it.fromAddress.equals(sharedSenderAddr, ignoreCase = true) }
    }

    val title = if (count == 1) "Message actions" else "$count messages selected"
    val subtitle = if (single != null) {
        single.subject.ifBlank { "(No subject)" }
    } else {
        selectedMessages.map { it.senderDisplay }.distinct().take(3).joinToString(", ")
    }

    PosteSheet(onDismiss) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
            PosteText(title, type.title, Modifier.semantics { heading() })
            if (subtitle.isNotBlank()) {
                PosteText(subtitle, type.label, Modifier.padding(top = Space.s4), colors.textSecondary, maxLines = 1)
            }
            Spacer(Modifier.height(Space.s16))

            // Quick compose strip when 1 message is selected (Reply / Reply all / Forward)
            if (single != null) {
                Row(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(Space.s8),
                ) {
                    QuickActionTile(
                        icon = PosteIcons.Reply,
                        label = "Reply",
                        onClick = { onReply(single, false) },
                        modifier = Modifier.weight(1f),
                    )
                    QuickActionTile(
                        icon = PosteIcons.ReplyAll,
                        label = "Reply all",
                        onClick = { onReply(single, true) },
                        modifier = Modifier.weight(1f),
                    )
                    QuickActionTile(
                        icon = PosteIcons.Forward,
                        label = "Forward",
                        onClick = { onForward(single) },
                        modifier = Modifier.weight(1f),
                    )
                }
                Spacer(Modifier.height(Space.s12))
            }

            // Organize & triage
            Group {
                ListRow(
                    label = "Move to folder…",
                    leading = PosteIcons.Folder,
                    onClick = onMoveToFolder,
                )
                RowDivider(inset = 52.dp)
                if (inSnoozed) {
                    ListRow(
                        label = "Unsnooze",
                        supporting = "Return immediately to Inbox",
                        leading = PosteIcons.Clock,
                        chevron = false,
                        onClick = onUnsnooze,
                    )
                } else {
                    ListRow(
                        label = "Snooze…",
                        supporting = "Hide on this device until later",
                        leading = PosteIcons.Clock,
                        onClick = onSnooze,
                    )
                }
                RowDivider(inset = 52.dp)
                ListRow(
                    label = if (anyUnread) "Mark as read" else "Mark as unread",
                    leading = if (anyUnread) PosteIcons.MailOpen else PosteIcons.Mail,
                    chevron = false,
                    onClick = { onSetRead(!anyUnread) },
                )
                RowDivider(inset = 52.dp)
                ListRow(
                    label = if (allStarred) "Remove star" else "Add star",
                    leading = if (allStarred) PosteIcons.StarFilled else PosteIcons.StarOutline,
                    leadingTint = if (allStarred) colors.star else colors.textSecondary,
                    chevron = false,
                    onClick = { onSetStarred(!allStarred) },
                )
                RowDivider(inset = 52.dp)
                if (restoreToInbox) {
                    ListRow(
                        label = if (inSpam) "Not spam · Move to Inbox" else "Move to Inbox",
                        leading = PosteIcons.Inbox,
                        chevron = false,
                        onClick = onMoveToInbox,
                    )
                } else {
                    ListRow(
                        label = "Archive",
                        leading = PosteIcons.Archive,
                        chevron = false,
                        onClick = onArchive,
                    )
                }
                if (!inSpam) {
                    RowDivider(inset = 52.dp)
                    ListRow(
                        label = "Report spam",
                        leading = PosteIcons.Shield,
                        chevron = false,
                        onClick = onReportSpam,
                    )
                }
            }

            Spacer(Modifier.height(Space.s12))

            // Smart bulk selection & utilities
            Group {
                var added = false
                if (sharedSenderAddr != null && totalFromSharedSender > count) {
                    ListRow(
                        label = "Select all from $sharedSenderLabel",
                        supporting = "Select all $totalFromSharedSender emails from this sender in view",
                        leading = PosteIcons.SelectAll,
                        chevron = false,
                        onClick = { onSelectAllFromSender(sharedSenderAddr) },
                    )
                    added = true
                }
                if (sharedSenderAddr != null) {
                    if (added) RowDivider(inset = 52.dp)
                    ListRow(
                        label = "Find all from $sharedSenderLabel",
                        leading = PosteIcons.Search,
                        onClick = { onSearchSender(sharedSenderAddr) },
                    )
                    added = true
                }
                if (single != null) {
                    if (added) RowDivider(inset = 52.dp)
                    ListRow(
                        label = "Share email",
                        leading = PosteIcons.Share,
                        chevron = false,
                        onClick = { onShareMessage(single) },
                    )
                    added = true
                    if (!hideAddresses && single.fromAddress.isNotBlank()) {
                        RowDivider(inset = 52.dp)
                        ListRow(
                            label = "Copy sender address",
                            supporting = single.fromAddress,
                            leading = PosteIcons.Person,
                            chevron = false,
                            onClick = { onCopySender(single.fromAddress) },
                        )
                    }
                }
                if (added) RowDivider(inset = 52.dp)
                ListRow(
                    label = if (allSelected) "Deselect all" else "Select all in mailbox (${visibleMessages.size})",
                    leading = PosteIcons.SelectAll,
                    chevron = false,
                    onClick = onToggleSelectAll,
                )
            }

            Spacer(Modifier.height(Space.s12))

            // Destructive
            Group {
                ListRow(
                    label = if (inTrash) "Delete permanently" else "Move to Trash",
                    leading = PosteIcons.Trash,
                    leadingTint = colors.danger,
                    chevron = false,
                    onClick = onRequestTrash,
                )
            }
        }
    }
}

@Composable
private fun QuickActionTile(
    icon: ImageVector,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = animateColor(if (pressed) colors.surfaceHigh else colors.surfaceRaised)
    Column(
        modifier
            .clip(Shapes.inset)
            .background(bg)
            .clickable(interaction, null, role = Role.Button, onClick = onClick)
            .padding(vertical = 12.dp, horizontal = Space.s8),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        PosteIcon(icon, null, tint = colors.accentText, size = 20.dp)
        PosteText(label, Poste.type.labelStrong, maxLines = 1)
    }
}

@Composable
private fun MoveToFolderSheet(
    count: Int,
    folders: List<MailFolder>,
    activeFolder: MailFolder,
    onPick: (FolderRole, String?, String) -> Unit,
    onDismiss: () -> Unit,
) {
    val destinations = remember(folders, activeFolder) {
        val real = folders.filter { f ->
            f.path != activeFolder.path &&
                f.role !in setOf(FolderRole.Drafts, FolderRole.Outbox, FolderRole.Snoozed, FolderRole.Starred, FolderRole.Sent)
        }
        if (real.isNotEmpty()) {
            real
        } else {
            listOf(
                MailFolder(activeFolder.accountId, "INBOX", "Inbox", FolderRole.Inbox),
                MailFolder(activeFolder.accountId, "Archive", "Archive", FolderRole.Archive),
                MailFolder(activeFolder.accountId, "Spam", "Spam", FolderRole.Spam),
                MailFolder(activeFolder.accountId, "Trash", "Trash", FolderRole.Trash),
            ).filter { it.role != activeFolder.role }
        }
    }

    PosteSheet(onDismiss) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
            PosteText("Move to folder", Poste.type.title, Modifier.semantics { heading() })
            PosteText(
                if (count == 1) "Choose destination for 1 message" else "Choose destination for $count messages",
                Poste.type.label,
                Modifier.padding(top = Space.s4),
                Poste.colors.textSecondary,
            )
            Spacer(Modifier.height(Space.s16))
            Group {
                destinations.forEachIndexed { idx, folder ->
                    if (idx > 0) RowDivider(inset = 52.dp)
                    val isExplicitCustom = folder.role == FolderRole.Label || folder.role == FolderRole.Regular
                    ListRow(
                        label = folder.name,
                        value = folder.unreadCount.takeIf { it > 0 }?.toString(),
                        leading = iconForRole(folder.role),
                        leadingTint = if (folder.role == FolderRole.Trash) Poste.colors.danger else Poste.colors.textSecondary,
                        chevron = false,
                        onClick = {
                            onPick(
                                folder.role,
                                if (isExplicitCustom) folder.path else null,
                                folder.name,
                            )
                        },
                    )
                }
            }
        }
    }
}

@Composable
private fun InboxSnoozeSheet(
    count: Int,
    nowMs: Long,
    onPick: (Long, String) -> Unit,
    onDismiss: () -> Unit,
) {
    val zone = remember { ZoneId.systemDefault() }
    val zdt = remember(nowMs) { Instant.ofEpochMilli(nowMs).atZone(zone) }
    val laterToday = zdt.plusHours(3).toInstant().toEpochMilli()
    val tomorrowMorning = zdt.plusDays(1).withHour(8).withMinute(0).withSecond(0).toInstant().toEpochMilli()
    val weekend = zdt.with(TemporalAdjusters.next(DayOfWeek.SATURDAY)).withHour(9).withMinute(0).withSecond(0).toInstant().toEpochMilli()
    val nextWeek = zdt.plusDays(7).withHour(8).withMinute(0).withSecond(0).toInstant().toEpochMilli()

    PosteSheet(onDismiss) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
            PosteText("Snooze on this device", Poste.type.title, Modifier.semantics { heading() })
            PosteText(
                if (count == 1) "Hides this message in Poste until the chosen time."
                else "Hides $count messages in Poste until the chosen time.",
                Poste.type.label,
                Modifier.padding(top = Space.s4),
                Poste.colors.textSecondary,
            )
            Spacer(Modifier.height(Space.s16))
            Group {
                ListRow("In 3 hours", value = MailFormat.listTime(laterToday, nowMs), leading = PosteIcons.Clock, chevron = false, onClick = {
                    onPick(laterToday, "in 3 hours")
                })
                RowDivider(inset = 52.dp)
                ListRow("Tomorrow morning", value = "08:00", leading = PosteIcons.Clock, chevron = false, onClick = {
                    onPick(tomorrowMorning, "tomorrow 08:00")
                })
                RowDivider(inset = 52.dp)
                ListRow("This weekend", value = "Sat 09:00", leading = PosteIcons.Clock, chevron = false, onClick = {
                    onPick(weekend, "this weekend")
                })
                RowDivider(inset = 52.dp)
                ListRow("Next week", value = "7 days", leading = PosteIcons.Clock, chevron = false, onClick = {
                    onPick(nextWeek, "next week")
                })
            }
        }
    }
}
