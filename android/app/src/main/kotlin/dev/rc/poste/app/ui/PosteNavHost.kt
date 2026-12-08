package dev.rc.poste.app.ui

import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument
import dev.rc.poste.app.BuildConfig
import dev.rc.poste.app.MailtoTarget
import dev.rc.poste.app.PosteViewModel
import dev.rc.poste.app.ui.accounts.AccountSetupScreen
import dev.rc.poste.app.ui.common.LocalSenderAvatars
import dev.rc.poste.app.ui.common.SenderAvatarLoader
import dev.rc.poste.app.ui.compose.ComposeInitial
import dev.rc.poste.app.ui.compose.ComposeScreen
import dev.rc.poste.app.ui.inbox.InboxActions
import dev.rc.poste.app.ui.inbox.InboxScreen
import dev.rc.poste.app.ui.reader.ReaderActions
import dev.rc.poste.app.ui.reader.ReaderScreen
import dev.rc.poste.app.ui.search.SearchScreen
import dev.rc.poste.app.ui.settings.SettingsActions
import dev.rc.poste.app.ui.settings.SettingsScreen
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.RemoteImagePolicy
import dev.rc.poste.design.Motion
import dev.rc.poste.design.Poste
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import java.net.URLDecoder
import java.net.URLEncoder
import java.nio.charset.StandardCharsets

private object Routes {
    const val INBOX = "inbox"
    const val READER = "reader/{messageId}"
    const val COMPOSE = "compose"
    const val SEARCH = "search"
    const val ADD_ACCOUNT = "add_account"
    const val SETTINGS = "settings"

    fun reader(messageId: String) = "reader/${URLEncoder.encode(messageId, StandardCharsets.UTF_8.name())}"
}

@Composable
fun PosteNavHost(
    viewModel: PosteViewModel,
    mailtoTarget: MutableStateFlow<MailtoTarget?>,
) {
    val navController = rememberNavController()
    val state by viewModel.uiState.collectAsState()
    val trustedSenders by viewModel.trustedSenders.collectAsState()
    val recentSearches by viewModel.recentSearches.collectAsState()
    val avatarRevision by viewModel.avatarRevision.collectAsState()
    val pendingMailto by mailtoTarget.collectAsState()
    val scope = rememberCoroutineScope()
    val reduced = Poste.reducedMotion

    var composeInitial by remember {
        mutableStateOf(ComposeInitial(accountId = state.activeAccount?.id ?: state.accounts.firstOrNull()?.id ?: "demo"))
    }
    var searchInitialQuery by remember { mutableStateOf("") }
    var setupInitialProvider by remember { mutableStateOf<dev.rc.poste.core.model.ProviderId?>(null) }
    var setupInitialEmailHint by remember { mutableStateOf<String?>(null) }
    var contacts by remember { mutableStateOf<List<Pair<String, String>>>(emptyList()) }

    fun openCompose(initial: ComposeInitial) {
        composeInitial = initial
        scope.launch { contacts = viewModel.knownContacts() }
        navController.navigate(Routes.COMPOSE)
    }

    fun openSearch(initialQuery: String = "") {
        searchInitialQuery = initialQuery
        navController.navigate(Routes.SEARCH)
    }

    fun openReplyCompose(msg: dev.rc.poste.core.model.MessageSummary, plainBody: String, replyAll: Boolean) {
        val replyTo = msg.replyTo.ifBlank { msg.fromAddress }
        val ccLine = if (replyAll) {
            listOf(msg.to, msg.cc).filter { it.isNotBlank() }.joinToString(", ")
        } else ""
        val subj = if (msg.subject.startsWith("Re:", ignoreCase = true)) msg.subject else "Re: ${msg.subject}"
        val refs = listOf(msg.references, msg.messageId).filter { it.isNotBlank() }.joinToString(" ")
        val quoted = buildString {
            append("On ${MailFormat.detailDateTime(msg.timestampMs)}, ${msg.senderDisplay} wrote:\n")
            plainBody.lines().forEach { append("> ").append(it).append('\n') }
        }.trimEnd()
        openCompose(
            ComposeInitial(
                accountId = msg.accountId,
                title = if (replyAll) "Reply all" else "Reply",
                to = replyTo,
                cc = ccLine,
                subject = subj,
                inReplyTo = msg.messageId,
                references = refs,
                quotedText = quoted,
            ),
        )
    }

    fun openForwardCompose(msg: dev.rc.poste.core.model.MessageSummary, plainBody: String) {
        val subj = if (msg.subject.startsWith("Fwd:", ignoreCase = true)) msg.subject else "Fwd: ${msg.subject}"
        val quoted = buildString {
            append("---------- Forwarded message ---------\n")
            append("From: ${msg.senderDisplay} <${msg.fromAddress}>\n")
            append("Date: ${MailFormat.detailDateTime(msg.timestampMs)}\n")
            append("Subject: ${msg.subject}\n\n")
            append(plainBody)
        }
        openCompose(
            ComposeInitial(
                accountId = msg.accountId,
                title = "Forward",
                subject = subj,
                quotedText = quoted,
            ),
        )
    }

    LaunchedEffect(pendingMailto) {
        val target = pendingMailto ?: return@LaunchedEffect
        mailtoTarget.value = null
        val accId = state.accounts.firstOrNull { it.isDefault }?.id ?: state.activeAccount?.id ?: "demo"
        openCompose(
            ComposeInitial(
                accountId = accId,
                title = "New message",
                to = target.to,
                subject = target.subject,
                body = target.body,
            ),
        )
    }

    // Match Flysha's navigation grammar: full-size, opaque horizontal slide on Back (both button
    // Back and Android predictive Back gesture) with the underlying screen staying completely
    // stationary — never shrinking or fading into the center.
    // Navigation 2.10's predictive defaults are independent of popExitTransition, so both must be set.
    val enterAnim = if (reduced) EnterTransition.None else fadeIn(tween(180, easing = Motion.EmphasizedDecelerate)) +
        slideInHorizontally(tween(Motion.NAV, easing = Motion.EmphasizedDecelerate)) { it / 6 }
    val slideBackAnim = if (reduced) ExitTransition.None else slideOutHorizontally(
        tween(Motion.NAV, easing = Motion.Standard),
    ) { width -> width }

    val avatarsEnabled = !state.preferences.hideEmailAddresses &&
        state.preferences.remoteImagePolicy != RemoteImagePolicy.Never
    val avatarLoader = remember(avatarsEnabled, avatarRevision, viewModel) {
        SenderAvatarLoader(
            enabled = avatarsEnabled,
            revision = avatarRevision,
            peek = viewModel::peekSenderAvatar,
            load = viewModel::loadSenderAvatar,
        )
    }

    LaunchedEffect(avatarLoader) {
        if (!avatarLoader.enabled) return@LaunchedEffect
        viewModel.avatarResolvedEvents.collect { (email, resolved) ->
            launch { avatarLoader.publishResolved(email, resolved) }
        }
    }

    CompositionLocalProvider(LocalSenderAvatars provides avatarLoader) {
    NavHost(
        navController = navController,
        startDestination = Routes.INBOX,
        enterTransition = { enterAnim },
        exitTransition = { ExitTransition.KeepUntilTransitionsFinished },
        popEnterTransition = { EnterTransition.None },
        popExitTransition = { slideBackAnim },
        predictivePopEnterTransition = { EnterTransition.None },
        predictivePopExitTransition = { slideBackAnim },
    ) {
        composable(Routes.INBOX) {
            InboxScreen(
                state = state,
                actions = InboxActions(
                    onSelectFolder = viewModel::selectFolder,
                    onSelectFilter = viewModel::selectFilter,
                    onSwitchAccount = viewModel::switchAccount,
                    onOpenMessage = { msg ->
                        // Start loading the message body immediately on tap (during nav transition),
                        // BEFORE marking read (which runs on the separate Sync lane).
                        viewModel.preloadConversation(msg.id)
                        if (msg.unread && state.preferences.markReadOnOpen) {
                            viewModel.setRead(listOf(msg.id), unread = false, showUndo = false)
                        }
                        navController.navigate(Routes.reader(msg.id))
                    },
                    onOpenDraft = { draft ->
                        // Strictly open ONLY the draft identified by this exact row's ID.
                        scope.launch {
                            val exact = viewModel.getDraftExact(draft.id) ?: return@launch
                            openCompose(
                                ComposeInitial(
                                    draftId = exact.id,
                                    accountId = exact.accountId,
                                    title = "Edit draft",
                                    to = exact.to,
                                    cc = exact.cc,
                                    bcc = exact.bcc,
                                    subject = exact.subject,
                                    body = exact.body,
                                    inReplyTo = exact.inReplyTo,
                                    references = exact.references,
                                    quotedText = exact.quotedText,
                                    attachments = exact.attachments,
                                ),
                            )
                        }
                    },
                    onDeleteDraft = viewModel::deleteDraft,
                    onCompose = {
                        val accId = state.accounts.firstOrNull { it.isDefault }?.id
                            ?: state.activeAccount?.id
                            ?: state.accounts.firstOrNull()?.id
                            ?: "demo"
                        openCompose(ComposeInitial(accountId = accId, title = "New message"))
                    },
                    onSearch = { openSearch("") },
                    onSearchQuery = { q -> openSearch(q) },
                    onAddAccount = {
                        setupInitialProvider = null
                        setupInitialEmailHint = null
                        navController.navigate(Routes.ADD_ACCOUNT)
                    },
                    onSettings = { navController.navigate(Routes.SETTINGS) },
                    onRefresh = viewModel::refresh,
                    onLoadMore = viewModel::loadMore,
                    onSetRead = { ids, unread -> viewModel.setRead(ids, unread, showUndo = true) },
                    onSetStarred = { ids, starred -> viewModel.setStarred(ids, starred, showUndo = ids.size > 1) },
                    onArchive = viewModel::archive,
                    onTrash = viewModel::trash,
                    onMoveToFolder = viewModel::moveToFolder,
                    onSnooze = viewModel::snooze,
                    onUnsnooze = viewModel::unsnooze,
                    onReply = { summary, replyAll ->
                        val cached = viewModel.peekCachedConversation(summary.id)
                            ?.lastOrNull { it.summary.id == summary.id }
                            ?: viewModel.peekCachedConversation(summary.id)?.lastOrNull()
                        if (cached != null) {
                            openReplyCompose(cached.summary, cached.plainText, replyAll)
                        } else {
                            scope.launch {
                                val loaded = viewModel.loadConversation(summary.id).getOrNull()?.lastOrNull()
                                openReplyCompose(loaded?.summary ?: summary, loaded?.plainText ?: MailFormat.cleanSnippet(summary.snippet), replyAll)
                            }
                        }
                    },
                    onForward = { summary ->
                        val cached = viewModel.peekCachedConversation(summary.id)
                            ?.lastOrNull { it.summary.id == summary.id }
                            ?: viewModel.peekCachedConversation(summary.id)?.lastOrNull()
                        if (cached != null) {
                            openForwardCompose(cached.summary, cached.plainText)
                        } else {
                            scope.launch {
                                val loaded = viewModel.loadConversation(summary.id).getOrNull()?.lastOrNull()
                                openForwardCompose(loaded?.summary ?: summary, loaded?.plainText ?: MailFormat.cleanSnippet(summary.snippet))
                            }
                        }
                    },
                    onCancelQueuedSend = { sendId ->
                        viewModel.cancelQueuedSend(sendId) { restored ->
                            openCompose(
                                ComposeInitial(
                                    draftId = restored.id,
                                    accountId = restored.accountId,
                                    title = "Edit draft",
                                    to = restored.to,
                                    cc = restored.cc,
                                    bcc = restored.bcc,
                                    subject = restored.subject,
                                    body = restored.body,
                                    inReplyTo = restored.inReplyTo,
                                    references = restored.references,
                                    attachments = restored.attachments,
                                ),
                            )
                        }
                    },
                    onRetryQueuedSend = viewModel::retryQueuedSend,
                    onUndo = viewModel::undoLast,
                    onClearUndo = viewModel::clearUndo,
                    onDismissDemoBanner = viewModel::dismissDemoBanner,
                    hasContactsPermission = viewModel::hasContactsPermission,
                    onContactsPermissionChanged = viewModel::refreshAvatarsAfterPermissionChange,
                    onSetAccountAvatar = viewModel::setAccountAvatar,
                    isGoogleOAuthAccount = viewModel::isGoogleOAuthAccount,
                    onUpgradeGoogleOAuth = { email ->
                        setupInitialProvider = dev.rc.poste.core.model.ProviderId.Gmail
                        setupInitialEmailHint = email
                        navController.navigate(Routes.ADD_ACCOUNT)
                    },
                ),
            )
        }

        composable(
            route = Routes.READER,
            arguments = listOf(navArgument("messageId") { type = NavType.StringType }),
        ) { backStack ->
            val rawId = backStack.arguments?.getString("messageId").orEmpty()
            val messageId = remember(rawId) { URLDecoder.decode(rawId, StandardCharsets.UTF_8.name()) }
            val previewSummary = remember(messageId, state.visibleMessages) {
                state.visibleMessages.firstOrNull { it.id == messageId } ?: viewModel.peekSummary(messageId)
            }
            val initialCached = remember(messageId) { viewModel.peekCachedConversation(messageId).orEmpty() }
            var messages by remember(messageId) { mutableStateOf(initialCached) }
            var loading by remember(messageId) { mutableStateOf(initialCached.isEmpty()) }
            var error by remember(messageId) { mutableStateOf<String?>(null) }

            LaunchedEffect(messageId) {
                if (messages.isEmpty()) loading = true
                error = null
                val res = viewModel.loadConversationProgressive(messageId) { partial ->
                    if (partial.isNotEmpty()) {
                        messages = partial
                        loading = false
                    }
                }
                loading = false
                if (res.isSuccess) messages = res.getOrThrow() else if (messages.isEmpty()) error = res.exceptionOrNull()?.message
            }

            ReaderScreen(
                messages = messages,
                loading = loading,
                error = error,
                preferences = state.preferences,
                trustedSenders = trustedSenders,
                folders = state.folders,
                activeFolder = state.activeFolder,
                previewSummary = previewSummary,
                actions = ReaderActions(
                    onBack = { navController.popBackStack() },
                    onArchive = { id -> viewModel.archive(listOf(id)) },
                    onTrash = { id -> viewModel.trash(listOf(id)) },
                    onReportSpam = { id -> viewModel.moveToFolder(listOf(id), dev.rc.poste.core.model.FolderRole.Spam) },
                    onMoveToFolder = { id, role, path, label -> viewModel.moveToFolder(listOf(id), role, path, label) },
                    onSearchSender = { addr -> openSearch("from:$addr") },
                    onToggleRead = { id, unread -> viewModel.setRead(listOf(id), unread, showUndo = false) },
                    onToggleStar = { id, starred -> viewModel.setStarred(listOf(id), starred, showUndo = false) },
                    onSnooze = viewModel::snooze,
                    onReply = { detail, replyAll ->
                        openReplyCompose(detail.summary, detail.plainText, replyAll)
                    },
                    onForward = { detail ->
                        openForwardCompose(detail.summary, detail.plainText)
                    },
                    onTrustSender = viewModel::trustSender,
                    attachmentFile = viewModel::attachmentFile,
                    downloadAttachments = viewModel::downloadAttachments,
                    loadRemoteImage = viewModel::loadRemoteImage,
                    peekRemoteImage = viewModel::peekRemoteImage,
                ),
            )
        }

        composable(Routes.COMPOSE) {
            ComposeScreen(
                initial = composeInitial,
                accounts = state.accounts,
                contacts = contacts,
                hideAddresses = state.preferences.hideEmailAddresses,
                onSaveDraft = viewModel::saveDraft,
                onDeleteDraft = viewModel::deleteDraft,
                onSend = viewModel::queueSend,
                onClose = { navController.popBackStack() },
            )
        }

        composable(Routes.SEARCH) {
            SearchScreen(
                folderName = state.activeFolder.name,
                hideAddresses = state.preferences.hideEmailAddresses,
                recentSearches = recentSearches,
                onSearch = viewModel::searchLocal,
                onRecordSearch = viewModel::recordSearch,
                onRemoveRecent = viewModel::removeRecentSearch,
                onOpenMessage = { msg ->
                    viewModel.preloadConversation(msg.id)
                    navController.navigate(Routes.reader(msg.id))
                },
                onBack = { navController.popBackStack() },
                initialQuery = searchInitialQuery,
            )
        }

        composable(Routes.ADD_ACCOUNT) {
            AccountSetupScreen(
                onConnectImap = { email, displayName, provider, password, imapHost, imapPort, smtpHost, smtpPort ->
                    viewModel.addImapAccount(
                        email = email,
                        displayName = displayName,
                        provider = provider,
                        password = password,
                        imapHost = imapHost,
                        imapPort = imapPort,
                        smtpHost = smtpHost,
                        smtpPort = smtpPort,
                    ).map { }
                },
                onBack = { navController.popBackStack() },
                initialProvider = setupInitialProvider,
                initialEmailHint = setupInitialEmailHint,
                hasGoogleClientConfigured = viewModel::hasGoogleClientConfigured,
                googleClientIdPreview = viewModel::googleClientIdPreview,
                onConfigureGoogleClientJson = viewModel::configureGoogleClientJson,
                onConfigureGoogleClientManual = viewModel::configureGoogleClientManual,
                onBeginGoogleOAuth = viewModel::beginGoogleOAuth,
                onCompleteGoogleOAuth = viewModel::completeGoogleOAuth,
            )
        }

        composable(Routes.SETTINGS) {
            SettingsScreen(
                preferences = state.preferences,
                accounts = state.accounts,
                versionName = "${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})",
                actions = SettingsActions(
                    onBack = { navController.popBackStack() },
                    onAddAccount = {
                        setupInitialProvider = null
                        setupInitialEmailHint = null
                        navController.navigate(Routes.ADD_ACCOUNT)
                    },
                    onUpdateAccount = viewModel::updateAccount,
                    onRemoveAccount = viewModel::removeAccount,
                    onUpdatePreferences = viewModel::updatePreferences,
                    onClearCache = viewModel::clearCache,
                    hasContactsPermission = viewModel::hasContactsPermission,
                    onContactsPermissionChanged = viewModel::refreshAvatarsAfterPermissionChange,
                    hasCustomAvatar = viewModel::hasCustomAvatar,
                    onSetAccountAvatar = viewModel::setAccountAvatar,
                    onClearAccountAvatar = viewModel::clearAccountAvatar,
                ),
            )
        }
    }
    }
}
