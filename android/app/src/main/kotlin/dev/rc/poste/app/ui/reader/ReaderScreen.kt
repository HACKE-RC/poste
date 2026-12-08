package dev.rc.poste.app.ui.reader

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.MutableContextWrapper
import android.graphics.BitmapFactory
import android.net.Uri
import android.os.Build
import android.os.Looper
import android.util.Base64
import android.view.MotionEvent
import android.view.ViewGroup
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.browser.customtabs.CustomTabsIntent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.FileProvider
import dev.rc.poste.app.ui.common.PosteSenderAvatar
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.html.HtmlEmailDocument
import dev.rc.poste.core.html.HtmlReaderParser
import dev.rc.poste.core.html.HtmlStyleKind
import dev.rc.poste.core.html.HtmlThemeColors
import dev.rc.poste.core.html.InlineSpan
import dev.rc.poste.core.html.PreparedEmailHtml
import dev.rc.poste.core.html.ReaderBlock
import dev.rc.poste.core.model.AppPreferences
import dev.rc.poste.core.model.AttachmentMeta
import dev.rc.poste.core.model.FolderRole
import dev.rc.poste.core.model.MailFolder
import dev.rc.poste.core.model.MessageDetail
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.model.ReaderMode
import dev.rc.poste.core.model.RemoteImagePolicy
import dev.rc.poste.design.ConfirmDeleteSheet
import dev.rc.poste.design.Group
import dev.rc.poste.design.GroupHeader
import dev.rc.poste.design.ListRow
import dev.rc.poste.design.Notice
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PosteAnnotatedText
import dev.rc.poste.design.PosteIcon
import dev.rc.poste.design.PosteIconButton
import dev.rc.poste.design.PosteIcons
import dev.rc.poste.design.PosteSheet
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.PrimaryButton
import dev.rc.poste.design.RowDivider
import dev.rc.poste.design.SecondaryButton
import dev.rc.poste.design.SenderAvatar
import dev.rc.poste.design.Shapes
import dev.rc.poste.design.Space
import dev.rc.poste.design.Status
import dev.rc.poste.design.StatusPill
import dev.rc.poste.design.TextAction
import dev.rc.poste.design.TopBar
import dev.rc.poste.design.TopBarButton
import java.io.ByteArrayInputStream
import java.io.File
import java.nio.charset.StandardCharsets
import java.time.Instant
import java.time.ZoneId
import kotlin.math.abs

class ReaderActions(
    val onBack: () -> Unit,
    val onArchive: (String) -> Unit,
    val onTrash: (String) -> Unit,
    val onReportSpam: (String) -> Unit = {},
    val onMoveToFolder: (String, FolderRole, String?, String?) -> Unit = { _, _, _, _ -> },
    val onSearchSender: (String) -> Unit = {},
    val onToggleRead: (String, Boolean) -> Unit,
    val onToggleStar: (String, Boolean) -> Unit,
    val onSnooze: (String, Long, String) -> Unit,
    val onReply: (MessageDetail, Boolean) -> Unit,
    val onForward: (MessageDetail) -> Unit,
    val onTrustSender: (String) -> Unit,
    val attachmentFile: (String) -> File?,
    val downloadAttachments: suspend (String) -> Boolean = { false },
    val loadRemoteImage: suspend (String) -> ByteArray? = { null },
    val peekRemoteImage: (String) -> ByteArray? = { null },
)

@Composable
fun ReaderScreen(
    messages: List<MessageDetail>,
    loading: Boolean,
    error: String?,
    preferences: AppPreferences,
    trustedSenders: Set<String>,
    actions: ReaderActions,
    folders: List<MailFolder> = emptyList(),
    activeFolder: MailFolder? = null,
    previewSummary: MessageSummary? = null,
    nowMs: Long = System.currentTimeMillis(),
) {
    val colors = Poste.colors
    val type = Poste.type
    val context = LocalContext.current
    val scrollState = rememberScrollState()

    val latest = messages.lastOrNull()
    val headerSummary = latest?.summary ?: previewSummary
    var readerMode by remember(preferences.defaultReaderMode, headerSummary?.id) {
        mutableStateOf(preferences.defaultReaderMode)
    }
    var forceLightCanvas by remember(headerSummary?.id) { mutableStateOf(false) }
    var loadRemoteOnce by remember(headerSummary?.id) { mutableStateOf(false) }
    var showMoreMenu by remember { mutableStateOf(false) }
    var showMoveFolderSheet by remember { mutableStateOf(false) }
    var showSnoozeSheet by remember { mutableStateOf(false) }
    var showTrashConfirm by remember { mutableStateOf(false) }
    var previewAttachment by remember { mutableStateOf<Pair<String, AttachmentMeta>?>(null) }
    var starred by remember(headerSummary?.id, headerSummary?.starred) {
        mutableStateOf(headerSummary?.starred ?: false)
    }
    var expandedIds by remember(messages.map { it.summary.id }) {
        mutableStateOf(setOfNotNull(messages.lastOrNull()?.summary?.id))
    }

    val scrollProgress by remember {
        derivedStateOf {
            if (scrollState.maxValue <= 0) 0f else (scrollState.value.toFloat() / scrollState.maxValue).coerceIn(0f, 1f)
        }
    }

    Column(Modifier.fillMaxSize().background(colors.canvas)) {
        TopBar(
            onBack = actions.onBack,
            actions = {
                if (headerSummary != null) {
                    TopBarButton(PosteIcons.Archive, "Archive", {
                        actions.onArchive(headerSummary.id)
                        actions.onBack()
                    })
                    Spacer(Modifier.width(Space.s4))
                    TopBarButton(PosteIcons.Trash, "Move to Trash", { showTrashConfirm = true })
                    Spacer(Modifier.width(Space.s4))
                    Box {
                        TopBarButton(PosteIcons.More, "More actions", { showMoreMenu = true })
                        ReaderMoreMenu(
                            expanded = showMoreMenu,
                            onDismiss = { showMoreMenu = false },
                            headerSummary = headerSummary,
                            latest = latest,
                            readerMode = readerMode,
                            hideAddresses = preferences.hideEmailAddresses,
                            onMarkUnread = {
                                showMoreMenu = false
                                actions.onToggleRead(headerSummary.id, true)
                                actions.onBack()
                            },
                            onSnooze = {
                                showMoreMenu = false
                                showSnoozeSheet = true
                            },
                            onMoveToFolder = {
                                showMoreMenu = false
                                showMoveFolderSheet = true
                            },
                            onShare = {
                                showMoreMenu = false
                                val shareTarget = latest?.summary ?: headerSummary
                                val shareBody = latest?.plainText?.ifBlank { null } ?: MailFormat.cleanSnippet(shareTarget.snippet)
                                val text = buildString {
                                    append(shareTarget.subject.ifBlank { "(No subject)" })
                                    append("\nFrom: ").append(shareTarget.senderDisplay)
                                    if (!preferences.hideEmailAddresses && shareTarget.fromAddress.isNotBlank()) {
                                        append(" <").append(shareTarget.fromAddress).append(">")
                                    }
                                    if (shareBody.isNotBlank()) append("\n\n").append(shareBody)
                                }
                                val intent = Intent(Intent.ACTION_SEND).apply {
                                    setType("text/plain")
                                    putExtra(Intent.EXTRA_SUBJECT, shareTarget.subject)
                                    putExtra(Intent.EXTRA_TEXT, text)
                                }
                                runCatching { context.startActivity(Intent.createChooser(intent, "Share email")) }
                            },
                            onToggleReaderMode = {
                                showMoreMenu = false
                                readerMode = if (readerMode == ReaderMode.OriginalHtml) ReaderMode.Styled else ReaderMode.OriginalHtml
                            },
                            onFindFromSender = {
                                showMoreMenu = false
                                actions.onSearchSender(headerSummary.fromAddress)
                            },
                            onCopyText = {
                                showMoreMenu = false
                                val bodyText = latest?.plainText?.ifBlank { null } ?: MailFormat.cleanSnippet(headerSummary.snippet)
                                val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                                cm?.setPrimaryClip(ClipData.newPlainText("Message", bodyText))
                            },
                            onCopySender = {
                                showMoreMenu = false
                                val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
                                cm?.setPrimaryClip(ClipData.newPlainText("Email address", headerSummary.fromAddress))
                            },
                            onReportSpam = {
                                showMoreMenu = false
                                actions.onReportSpam(headerSummary.id)
                                actions.onBack()
                            },
                        )
                    }
                }
            },
        )

        // Signature Poste scroll-progress divider: clean 1dp hairline at rest, 2dp accent fill while scrolling.
        if (loading && messages.isEmpty()) {
            ReaderLoadingBar()
        } else if (scrollProgress > 0f) {
            Box(Modifier.fillMaxWidth().height(2.dp).background(colors.separator.copy(alpha = 0.5f))) {
                Box(
                    Modifier
                        .fillMaxWidth(scrollProgress)
                        .height(2.dp)
                        .background(colors.accent),
                )
            }
        } else {
            Box(Modifier.fillMaxWidth().height(1.dp).background(colors.separator.copy(alpha = 0.5f)))
        }

        when {
            loading && messages.isEmpty() -> {
                ReaderLoadingView(
                    summary = previewSummary,
                    preferences = preferences,
                    starred = starred,
                    nowMs = nowMs,
                    onToggleStar = {
                        previewSummary?.let { s ->
                            starred = !starred
                            actions.onToggleStar(s.id, starred)
                        }
                    },
                    modifier = Modifier.weight(1f),
                )
            }
            error != null && messages.isEmpty() -> {
                Column(Modifier.weight(1f).fillMaxWidth().padding(Space.s20)) {
                    Notice(text = error, action = "Back", onAction = actions.onBack)
                }
            }
            latest != null -> {
                Column(
                    Modifier
                        .weight(1f)
                        .verticalScroll(scrollState)
                        .padding(bottom = Space.s32),
                ) {
                    // Subject header row
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(start = Space.s20, end = Space.s8, top = Space.s16, bottom = Space.s8),
                        verticalAlignment = Alignment.Top,
                    ) {
                        Column(Modifier.weight(1f)) {
                            PosteText(
                                latest.summary.subject.ifBlank { "(No subject)" },
                                type.title,
                                Modifier.semantics { heading() },
                            )
                            val metaBadges = buildList {
                                if (messages.size > 1) add("${messages.size} messages")
                                addAll(latest.summary.labels)
                            }
                            if (metaBadges.isNotEmpty() || latest.html.isNotBlank()) {
                                Spacer(Modifier.height(Space.s8))
                                Row(
                                    horizontalArrangement = Arrangement.spacedBy(Space.s8),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    metaBadges.forEach { badge ->
                                        StatusPill(badge, Status.Neutral)
                                    }
                                    if (latest.html.isNotBlank()) {
                                        val isHtml = readerMode == ReaderMode.OriginalHtml
                                        val htmlKind = remember(latest.html) { HtmlEmailDocument.classify(latest.html) }
                                        Row(
                                            Modifier
                                                .clip(Shapes.pill)
                                                .background(if (isHtml) colors.accentSelected else colors.surfaceRaised)
                                                .clickable(role = Role.Button) {
                                                    readerMode = if (isHtml) ReaderMode.Styled else ReaderMode.OriginalHtml
                                                }
                                                .padding(horizontal = 10.dp, vertical = 4.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            PosteIcon(
                                                PosteIcons.Code,
                                                null,
                                                tint = if (isHtml) colors.accentScale[12] else colors.textSecondary,
                                                size = 14.dp,
                                            )
                                            Spacer(Modifier.width(4.dp))
                                            PosteText(
                                                if (isHtml) "HTML" else "Reader",
                                                type.caption.copy(fontWeight = FontWeight(600)),
                                                color = if (isHtml) colors.accentScale[12] else colors.textSecondary,
                                            )
                                        }
                                        if (isHtml && htmlKind == HtmlStyleKind.DesignedLight && !preferences.hideEmailAddresses) {
                                            Row(
                                                Modifier
                                                    .clip(Shapes.pill)
                                                    .background(if (forceLightCanvas) colors.accentSelected else colors.surfaceRaised)
                                                    .clickable(role = Role.Button) { forceLightCanvas = !forceLightCanvas }
                                                    .padding(horizontal = 10.dp, vertical = 4.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                            ) {
                                                PosteText(
                                                    if (forceLightCanvas) "Light" else "Dark",
                                                    type.caption.copy(fontWeight = FontWeight(600)),
                                                    color = if (forceLightCanvas) colors.accentScale[12] else colors.textSecondary,
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                        }
                        PosteIconButton(
                            icon = if (starred) PosteIcons.StarFilled else PosteIcons.StarOutline,
                            contentDescription = if (starred) "Remove star" else "Star",
                            onClick = {
                                starred = !starred
                                actions.onToggleStar(latest.summary.id, starred)
                            },
                            tint = if (starred) colors.star else colors.textSecondary,
                        )
                    }

                    // Render each message in the conversation
                    messages.forEachIndexed { index, msg ->
                        val expanded = msg.summary.id in expandedIds
                        val isLast = index == messages.lastIndex
                        Spacer(Modifier.height(Space.s12))
                        ConversationMessageCard(
                            detail = msg,
                            expanded = expanded,
                            isLatest = isLast,
                            nowMs = nowMs,
                            readerMode = readerMode,
                            forceLightCanvas = forceLightCanvas,
                            preferences = preferences,
                            allowRemoteImages = !preferences.hideEmailAddresses && when (preferences.remoteImagePolicy) {
                                RemoteImagePolicy.Always -> true
                                RemoteImagePolicy.Never -> false
                                RemoteImagePolicy.TrustedSenders -> loadRemoteOnce || msg.summary.fromAddress.lowercase() in trustedSenders
                                RemoteImagePolicy.Ask -> loadRemoteOnce
                            },
                            onToggleExpand = {
                                expandedIds = if (expanded) expandedIds - msg.summary.id else expandedIds + msg.summary.id
                            },
                            onLoadRemoteOnce = { loadRemoteOnce = true },
                            onTrustSender = {
                                loadRemoteOnce = true
                                actions.onTrustSender(msg.summary.fromAddress)
                            },
                            onOpenAttachment = { previewAttachment = msg.summary.id to it },
                            attachmentFile = actions.attachmentFile,
                            loadRemoteImage = actions.loadRemoteImage,
                            peekRemoteImage = actions.peekRemoteImage,
                            onOpenUrl = { url -> openSafeUrl(context, url) },
                        )
                    }
                }

                // Sticky thumb-zone bottom action bar: Reply / Reply all / Forward (zero truncation at 360dp+)
                Column(
                    Modifier
                        .fillMaxWidth()
                        .background(colors.surface)
                        .navigationBarsPadding(),
                ) {
                    Box(Modifier.fillMaxWidth().height(1.dp).background(colors.separator))
                    val hasReplyAll = latest.summary.cc.isNotBlank() ||
                        dev.rc.poste.core.mime.MimeCodec.extractEmailAddresses(latest.summary.to).size > 1
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(horizontal = Space.s12, vertical = Space.s12),
                        horizontalArrangement = Arrangement.spacedBy(Space.s8),
                    ) {
                        if (hasReplyAll) {
                            ReaderActionPill(
                                text = "Reply",
                                container = colors.accent,
                                content = colors.onAccent,
                                icon = PosteIcons.Reply,
                                onClick = { actions.onReply(latest, false) },
                                modifier = Modifier.weight(1f),
                            )
                            ReaderActionPill(
                                text = "Reply all",
                                container = colors.surfaceRaised,
                                content = colors.textPrimary,
                                icon = null,
                                onClick = { actions.onReply(latest, true) },
                                modifier = Modifier.weight(1f),
                            )
                            ReaderActionPill(
                                text = "Forward",
                                container = colors.surfaceRaised,
                                content = colors.textPrimary,
                                icon = null,
                                onClick = { actions.onForward(latest) },
                                modifier = Modifier.weight(1f),
                            )
                        } else {
                            PrimaryButton(
                                text = "Reply",
                                onClick = { actions.onReply(latest, false) },
                                modifier = Modifier.weight(1f),
                                leading = { PosteIcon(PosteIcons.Reply, null, tint = colors.onAccent, size = 18.dp) },
                            )
                            SecondaryButton(
                                text = "Forward",
                                onClick = { actions.onForward(latest) },
                                modifier = Modifier.weight(1f),
                                leading = { PosteIcon(PosteIcons.Forward, null, tint = colors.textPrimary, size = 18.dp) },
                            )
                        }
                    }
                }
            }
        }
    }

    if (showMoveFolderSheet && headerSummary != null) {
        ReaderMoveFolderSheet(
            folders = folders,
            activeFolder = activeFolder,
            onPick = { role, customPath, label ->
                showMoveFolderSheet = false
                actions.onMoveToFolder(headerSummary.id, role, customPath, label)
                actions.onBack()
            },
            onDismiss = { showMoveFolderSheet = false },
        )
    }

    if (showSnoozeSheet && headerSummary != null) {
        SnoozeSheet(
            nowMs = nowMs,
            onPick = { untilMs, label ->
                showSnoozeSheet = false
                actions.onSnooze(headerSummary.id, untilMs, label)
                actions.onBack()
            },
            onDismiss = { showSnoozeSheet = false },
        )
    }

    if (showTrashConfirm && headerSummary != null) {
        ConfirmDeleteSheet(
            title = "Move to Trash?",
            body = "You can restore it from Trash or tap Undo right after.",
            actionLabel = "Trash",
            onConfirm = {
                showTrashConfirm = false
                actions.onTrash(headerSummary.id)
                actions.onBack()
            },
            onDismiss = { showTrashConfirm = false },
        )
    }

    previewAttachment?.let { (msgId, att) ->
        AttachmentPreviewSheet(
            messageId = msgId,
            attachment = att,
            attachmentFile = actions.attachmentFile,
            onDownloadAttachments = actions.downloadAttachments,
            onDismiss = { previewAttachment = null },
        )
    }
}

@Composable
private fun ConversationMessageCard(
    detail: MessageDetail,
    expanded: Boolean,
    isLatest: Boolean,
    nowMs: Long,
    readerMode: ReaderMode,
    forceLightCanvas: Boolean,
    preferences: AppPreferences,
    allowRemoteImages: Boolean,
    onToggleExpand: () -> Unit,
    onLoadRemoteOnce: () -> Unit,
    onTrustSender: () -> Unit,
    onOpenAttachment: (AttachmentMeta) -> Unit,
    attachmentFile: (String) -> File?,
    loadRemoteImage: suspend (String) -> ByteArray?,
    peekRemoteImage: (String) -> ByteArray?,
    onOpenUrl: (String) -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val msg = detail.summary
    var showHeaders by remember { mutableStateOf(false) }
    var showQuotes by remember(preferences.collapseQuotedHistory) { mutableStateOf(!preferences.collapseQuotedHistory) }

    val displayAddress = if (preferences.hideEmailAddresses) MailFormat.maskAddress(msg.fromAddress) else msg.fromAddress

    Group(Modifier.padding(horizontal = Space.trayMargin)) {
        // Sender header row (always visible; tap to collapse/expand earlier messages in thread)
        Row(
            Modifier
                .fillMaxWidth()
                .clickable(role = Role.Button, onClick = if (isLatest) ({ showHeaders = !showHeaders }) else onToggleExpand)
                .padding(Space.cardPadding),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PosteSenderAvatar(
                name = msg.fromName,
                address = msg.fromAddress,
                size = 40.dp,
            )
            Spacer(Modifier.width(Space.s12))
            Column(Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    PosteText(
                        msg.senderDisplay,
                        type.bodyStrong,
                        Modifier.weight(1f),
                        maxLines = 1,
                    )
                    PosteText(
                        MailFormat.listTime(msg.timestampMs, nowMs),
                        type.caption,
                        color = colors.textSecondary,
                        maxLines = 1,
                    )
                }
                if (expanded) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        PosteText(
                            displayAddress,
                            type.caption,
                            Modifier.weight(1f, fill = false),
                            colors.textSecondary,
                            maxLines = 1,
                        )
                        if (isLatest) {
                            Spacer(Modifier.width(4.dp))
                            PosteIcon(
                                if (showHeaders) PosteIcons.ChevronDown else PosteIcons.ChevronRight,
                                null,
                                tint = colors.textTertiary,
                                size = 13.dp,
                            )
                        }
                    }
                } else {
                    PosteText(
                        MailFormat.maskAddressesInText(msg.snippet.ifBlank { detail.plainText }, preferences.hideEmailAddresses),
                        type.label,
                        color = colors.textSecondary,
                        maxLines = 1,
                    )
                }
            }
            if (!isLatest) {
                Spacer(Modifier.width(Space.s8))
                PosteIcon(
                    if (expanded) PosteIcons.ChevronDown else PosteIcons.ChevronRight,
                    null,
                    tint = colors.textSecondary,
                    size = 18.dp,
                )
            }
        }

        AnimatedVisibility(visible = expanded && showHeaders) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .background(colors.surface)
                    .padding(horizontal = Space.cardPadding, vertical = Space.s12),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                HeaderDetailLine("From", "${msg.senderDisplay} <$displayAddress>")
                if (msg.to.isNotBlank()) HeaderDetailLine("To", MailFormat.maskAddressesInText(msg.to, preferences.hideEmailAddresses))
                if (msg.cc.isNotBlank()) HeaderDetailLine("Cc", MailFormat.maskAddressesInText(msg.cc, preferences.hideEmailAddresses))
                HeaderDetailLine("Date", MailFormat.detailDateTime(msg.timestampMs))
            }
        }

        if (expanded) {
            RowDivider(inset = Space.cardPadding)
            val isHtmlWebView = readerMode == ReaderMode.OriginalHtml &&
                detail.html.isNotBlank() &&
                !preferences.hideEmailAddresses
            val parsedHtml = remember(detail.html, isHtmlWebView) {
                if (detail.html.isNotBlank() && !isHtmlWebView) HtmlReaderParser.parse(detail.html) else null
            }
            val themeColors = remember(colors) {
                HtmlThemeColors(
                    surfaceHex = colors.surfaceRaised.toCssHex(),
                    codeBgHex = colors.surfaceHigh.toCssHex(),
                    textPrimaryHex = colors.textPrimary.toCssHex(),
                    textSecondaryHex = colors.textSecondary.toCssHex(),
                    accentHex = colors.accent.toCssHex(),
                    linkHex = colors.link.toCssHex(),
                    separatorHex = colors.separator.toCssHex(),
                )
            }
            val preparedHtml = remember(detail.html, detail.attachments, themeColors, allowRemoteImages, forceLightCanvas, isHtmlWebView) {
                if (isHtmlWebView) {
                    val cids = buildCidDataUriMap(detail.html, detail.attachments, attachmentFile)
                    HtmlEmailDocument.prepare(
                        rawHtml = detail.html,
                        theme = themeColors,
                        allowRemoteImages = allowRemoteImages,
                        forceLightCanvas = forceLightCanvas,
                        cidDataUris = cids,
                    )
                } else {
                    null
                }
            }

            Column(Modifier.fillMaxWidth()) {
                // Remote images notice (never loads automatically when policy is Never or Hide addresses is on)
                val hasRemoteImages = (preparedHtml?.remoteImageUrls?.isNotEmpty() == true) ||
                    (parsedHtml?.remoteImageUrls?.isNotEmpty() == true)
                if (hasRemoteImages && !allowRemoteImages && preferences.remoteImagePolicy != RemoteImagePolicy.Never && !preferences.hideEmailAddresses) {
                    Notice(
                        text = "Remote images hidden for privacy.",
                        modifier = Modifier.padding(horizontal = Space.cardPadding, vertical = Space.s12),
                        action = "Load",
                        onAction = onLoadRemoteOnce,
                    )
                }

                if (preparedHtml != null) {
                    AutoHeightEmailWebView(
                        messageId = detail.summary.id,
                        prepared = preparedHtml,
                        surfaceColorArgb = colors.surfaceRaised.toArgb(),
                        allowRemoteImages = allowRemoteImages,
                        peekRemoteImage = peekRemoteImage,
                        onOpenUrl = onOpenUrl,
                        modifier = if (preparedHtml.useLightPaperCanvas) {
                            Modifier.fillMaxWidth().padding(Space.s8).clip(Shapes.small)
                        } else {
                            Modifier.fillMaxWidth()
                        },
                    )
                } else if (parsedHtml != null && parsedHtml.blocks.isNotEmpty()) {
                    SelectionContainer {
                        Column(
                            Modifier.fillMaxWidth().padding(Space.cardPadding),
                            verticalArrangement = Arrangement.spacedBy(Space.s12),
                        ) {
                            parsedHtml.blocks.forEach { block ->
                                StyledReaderBlock(
                                    block = block,
                                    attachments = detail.attachments,
                                    hideAddresses = preferences.hideEmailAddresses,
                                    allowRemoteImages = allowRemoteImages,
                                    attachmentFile = attachmentFile,
                                    loadRemoteImage = loadRemoteImage,
                                    peekRemoteImage = peekRemoteImage,
                                    onOpenUrl = onOpenUrl,
                                )
                            }
                        }
                    }
                } else {
                    Column(Modifier.fillMaxWidth().padding(Space.cardPadding)) {
                    val split = remember(detail.plainText) { MailFormat.splitQuotedHistory(detail.plainText) }
                    SelectionContainer {
                        PosteText(
                            MailFormat.maskAddressesInText(split.main, preferences.hideEmailAddresses),
                            type.reading,
                        )
                    }
                    if (split.quoted.isNotBlank()) {
                        Spacer(Modifier.height(Space.s12))
                        Row(
                            Modifier
                                .clip(Shapes.pill)
                                .background(colors.surfaceHigh)
                                .clickable(role = Role.Button) { showQuotes = !showQuotes }
                                .padding(horizontal = Space.s12, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            PosteText(
                                if (showQuotes) "Hide quoted text" else "Show quoted text",
                                type.caption.copy(fontWeight = FontWeight(600)),
                                color = colors.textSecondary,
                            )
                        }
                        AnimatedVisibility(visible = showQuotes) {
                            Row(
                                Modifier
                                    .fillMaxWidth()
                                    .padding(top = Space.s12),
                            ) {
                                Box(Modifier.width(2.dp).heightIn(min = 24.dp).background(colors.separator))
                                Spacer(Modifier.width(Space.s12))
                                PosteText(
                                    MailFormat.maskAddressesInText(split.quoted, preferences.hideEmailAddresses),
                                    type.label,
                                    color = colors.textSecondary,
                                )
                            }
                        }
                    }
                    }
                }

                // Trust sender option when loaded once
                if (hasRemoteImages && allowRemoteImages && preferences.remoteImagePolicy == RemoteImagePolicy.Ask) {
                    Box(Modifier.padding(horizontal = Space.cardPadding, vertical = Space.s8)) {
                        TextAction(
                            text = "Always load images from ${msg.senderDisplay}",
                            onClick = onTrustSender,
                            color = colors.textSecondary,
                        )
                    }
                }

                // Non-inline attachments list
                val visibleAtts = detail.attachments.filter { !it.inline }
                if (visibleAtts.isNotEmpty()) {
                    Column(Modifier.fillMaxWidth().padding(Space.cardPadding)) {
                        PosteText(
                            if (visibleAtts.size == 1) "Attachment" else "Attachments (${visibleAtts.size})",
                            type.labelStrong,
                            color = colors.textSecondary,
                        )
                        Spacer(Modifier.height(Space.s8))
                        Column(
                            Modifier
                                .fillMaxWidth()
                                .clip(Shapes.small)
                                .background(colors.surface),
                        ) {
                            visibleAtts.forEachIndexed { idx, att ->
                                if (idx > 0) RowDivider(inset = Space.s16)
                                Row(
                                    Modifier
                                        .fillMaxWidth()
                                        .defaultMinSize(minHeight = 52.dp)
                                        .clickable(role = Role.Button) { onOpenAttachment(att) }
                                        .padding(horizontal = Space.s16, vertical = Space.s12),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    PosteIcon(
                                        if (att.contentType.startsWith("image/")) PosteIcons.Image else PosteIcons.Attachment,
                                        null,
                                        tint = colors.accentText,
                                        size = 20.dp,
                                    )
                                    Spacer(Modifier.width(Space.s12))
                                    Column(Modifier.weight(1f)) {
                                        PosteText(att.name, type.labelStrong, maxLines = 1)
                                        PosteText(MailFormat.fileSize(att.sizeBytes), type.caption, color = colors.textSecondary)
                                    }
                                    PosteIcon(PosteIcons.ChevronRight, null, tint = colors.textSecondary, size = 18.dp)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun StyledReaderBlock(
    block: ReaderBlock,
    attachments: List<AttachmentMeta>,
    hideAddresses: Boolean,
    allowRemoteImages: Boolean,
    attachmentFile: (String) -> File?,
    loadRemoteImage: suspend (String) -> ByteArray?,
    peekRemoteImage: (String) -> ByteArray?,
    onOpenUrl: (String) -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    when (block) {
        is ReaderBlock.Heading -> {
            val style = when (block.level) {
                1 -> type.title
                2 -> type.subtitle
                else -> type.bodyStrong
            }
            PosteAnnotatedText(spansToAnnotated(block.spans, colors.link, colors.surface, hideAddresses, onOpenUrl), style)
        }
        is ReaderBlock.Paragraph -> {
            PosteAnnotatedText(spansToAnnotated(block.spans, colors.link, colors.surface, hideAddresses, onOpenUrl), type.reading)
        }
        is ReaderBlock.Quote -> {
            Row(Modifier.fillMaxWidth().padding(vertical = Space.s4)) {
                Box(
                    Modifier
                        .width(3.dp)
                        .heightIn(min = 24.dp)
                        .clip(Shapes.pill)
                        .background(colors.accent.copy(alpha = 0.7f)),
                )
                Spacer(Modifier.width(Space.s12))
                PosteAnnotatedText(
                    spansToAnnotated(block.spans, colors.link, colors.surface, hideAddresses, onOpenUrl),
                    type.body.copy(fontStyle = FontStyle.Italic),
                    color = colors.textSecondary,
                )
            }
        }
        is ReaderBlock.ListItem -> {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Top) {
                PosteText(block.bullet, type.reading, Modifier.width(22.dp), color = colors.accentText)
                PosteAnnotatedText(
                    spansToAnnotated(block.spans, colors.link, colors.surface, hideAddresses, onOpenUrl),
                    type.reading,
                    Modifier.weight(1f),
                )
            }
        }
        is ReaderBlock.Table -> {
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(Shapes.small)
                    .border(1.dp, colors.separator, Shapes.small)
                    .background(colors.surface),
            ) {
                if (block.headers.isNotEmpty()) {
                    Row(Modifier.fillMaxWidth().background(colors.surfaceHigh).padding(Space.s12)) {
                        block.headers.forEach { h ->
                            PosteText(h, type.labelStrong, Modifier.weight(1f), maxLines = 2)
                        }
                    }
                }
                block.rows.forEachIndexed { idx, row ->
                    if (idx > 0 || block.headers.isNotEmpty()) {
                        Box(Modifier.fillMaxWidth().height(1.dp).background(colors.separator))
                    }
                    Row(Modifier.fillMaxWidth().padding(Space.s12)) {
                        row.forEach { cell ->
                            PosteText(cell, type.label, Modifier.weight(1f), colors.textSecondary, maxLines = 3)
                        }
                    }
                }
            }
        }
        is ReaderBlock.Image -> {
            if (hideAddresses) return
            val bitmap: androidx.compose.ui.graphics.ImageBitmap? = when {
                block.isCid -> {
                    val cid = block.src.removePrefix("cid:").trim()
                    val att = attachments.firstOrNull { it.contentId.equals(cid, ignoreCase = true) }
                    val file = att?.let { attachmentFile(it.id) }
                    remember(file?.absolutePath) {
                        file?.takeIf { it.isFile }?.let { decodeSampledBitmap(it.readBytes()) }
                    }
                }
                block.isDataUri -> remember(block.src) { decodeDataUriBitmap(block.src) }
                allowRemoteImages && (block.src.startsWith("https://", true) || block.src.startsWith("http://", true)) -> {
                    val remoteState = remember(block.src, allowRemoteImages) {
                        mutableStateOf(peekRemoteImage(block.src)?.let { decodeSampledBitmap(it) })
                    }
                    LaunchedEffect(block.src, allowRemoteImages) {
                        if (remoteState.value == null) {
                            val bytes = loadRemoteImage(block.src)
                            if (bytes != null) {
                                remoteState.value = withContext(Dispatchers.Default) { decodeSampledBitmap(bytes) }
                            }
                        }
                    }
                    remoteState.value
                }
                else -> null
            }
            if (bitmap != null && bitmap.width > 3 && bitmap.height > 3) {
                // Respect small declared widths (avatars, icons, logos <= 220px) and small raw
                // bitmaps (< 320px wide) so profile pictures NEVER stretch full-width, while
                // full photos/banners (>= 320px or wide width attr) fill the reading column cleanly.
                BoxWithConstraints(Modifier.fillMaxWidth()) {
                    val declaredSmall = block.widthPx != null && block.widthPx!! in 4..220
                    val intrinsicSmall = block.widthPx == null && bitmap.width < 320
                    val isSmallGraphic = declaredSmall || intrinsicSmall
                    val targetWidth = when {
                        declaredSmall -> minOf(block.widthPx!!.dp, maxWidth)
                        intrinsicSmall -> minOf((bitmap.width / 2f).coerceAtLeast(24f).dp, maxWidth)
                        else -> maxWidth
                    }
                    Column(Modifier.fillMaxWidth()) {
                        Image(
                            bitmap = bitmap,
                            contentDescription = block.alt.ifBlank { "Image" },
                            contentScale = ContentScale.FillWidth,
                            modifier = (if (isSmallGraphic) Modifier.width(targetWidth) else Modifier.fillMaxWidth())
                                .clip(if (isSmallGraphic) RoundedCornerShape(8.dp) else Shapes.small),
                        )
                        if (block.alt.isNotBlank() && !isSmallGraphic) {
                            PosteText(block.alt, type.caption, Modifier.padding(top = Space.s4), colors.textSecondary)
                        }
                    }
                }
            }
        }
        ReaderBlock.Divider -> {
            Box(Modifier.fillMaxWidth().padding(vertical = Space.s4).height(1.dp).background(colors.separator))
        }
    }
}

private fun spansToAnnotated(
    spans: List<InlineSpan>,
    linkColor: Color,
    codeBg: Color,
    hideAddresses: Boolean,
    onOpenUrl: (String) -> Unit,
): AnnotatedString = buildAnnotatedString {
    for (span in spans) {
        val text = MailFormat.maskAddressesInText(span.text, hideAddresses)
        val style = SpanStyle(
            fontWeight = if (span.bold) FontWeight(650) else null,
            fontStyle = if (span.italic) FontStyle.Italic else null,
            fontFamily = if (span.code) FontFamily.Monospace else null,
            background = if (span.code) codeBg else Color.Unspecified,
        )
        if (!span.linkUrl.isNullOrBlank()) {
            withLink(
                LinkAnnotation.Clickable(
                    tag = span.linkUrl!!,
                    styles = TextLinkStyles(
                        style = style.copy(color = linkColor, textDecoration = TextDecoration.Underline),
                    ),
                ) { onOpenUrl(span.linkUrl!!) },
            ) {
                append(text)
            }
        } else {
            withStyle(style) { append(text) }
        }
    }
}

/**
 * 1-slot pre-warmed WebView pool backed by [MutableContextWrapper] so opening an HTML email skips
 * the 350–700ms cold Chromium constructor stall and subsequent opens take ~15ms with zero Activity leaks.
 */
object EmailWebViewPool {
    private var appContextRef: Context? = null
    private var pooled: AutoHeightWebView? = null

    private fun isRobolectric(): Boolean =
        Build.FINGERPRINT.equals("robolectric", ignoreCase = true)

    fun prewarm(context: Context) {
        if (isRobolectric()) return
        if (Looper.myLooper() != Looper.getMainLooper()) return
        val appCtx = context.applicationContext
        appContextRef = appCtx
        if (pooled != null) return
        runCatching {
            pooled = createConfigured(appCtx).apply {
                loadDataWithBaseURL("https://poste.local/", "", "text/html", "UTF-8", null)
            }
        }
    }

    internal fun acquire(context: Context): AutoHeightWebView {
        val appCtx = context.applicationContext
        appContextRef = appCtx
        if (!isRobolectric()) {
            val recycled = pooled
            if (recycled != null) {
                pooled = null
                (recycled.context as? MutableContextWrapper)?.baseContext = context
                (recycled.parent as? ViewGroup)?.removeView(recycled)
                return recycled
            }
        }
        return createConfigured(context)
    }

    internal fun release(web: AutoHeightWebView) {
        web.peekImageCallback = null
        web.openUrlCallback = null
        (web.parent as? ViewGroup)?.removeView(web)
        web.resetForPool()
        val appCtx = appContextRef ?: web.context.applicationContext
        (web.context as? MutableContextWrapper)?.baseContext = appCtx
        if (!isRobolectric() && pooled == null) {
            pooled = web
        } else {
            runCatching { web.destroy() }
        }
    }

    private fun createConfigured(context: Context): AutoHeightWebView =
        AutoHeightWebView(MutableContextWrapper(context)).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
            )
            isVerticalScrollBarEnabled = false
            isHorizontalScrollBarEnabled = true
            overScrollMode = android.view.View.OVER_SCROLL_NEVER
            settings.javaScriptEnabled = false
            settings.domStorageEnabled = false
            settings.allowFileAccess = false
            settings.allowContentAccess = false
            settings.mixedContentMode = WebSettings.MIXED_CONTENT_COMPATIBILITY_MODE
            settings.useWideViewPort = true
            settings.loadWithOverviewMode = false
            settings.textZoom = 100
            settings.setSupportZoom(false)
            settings.builtInZoomControls = false
            settings.displayZoomControls = false
        }
}

/**
 * Full-height responsive HTML email WebView inside ReaderScreen's unified scroll container.
 *
 * - Reuses a pre-warmed [EmailWebViewPool] instance so opening emails paints almost immediately.
 * - No 640dp scroll trap: [AutoHeightWebView] dynamically re-measures as HTML & remote images load.
 * - Matches Poste's card surface (or crisp white paper on 1-tap Light toggle) with zero white flash.
 * - Serves prefetched images straight from RAM or disk ([peekRemoteImage]) with MIME sniffing while
 *   letting Chromium decode SVG/WebP/AVIF/GIF natively over HTTP/2.
 * - Horizontal touch arbitration allows smooth horizontal panning on wide multi-column tables
 *   while vertical drags always scroll the parent ReaderScreen cleanly.
 */
@Composable
private fun AutoHeightEmailWebView(
    messageId: String,
    prepared: PreparedEmailHtml,
    surfaceColorArgb: Int,
    allowRemoteImages: Boolean,
    peekRemoteImage: (String) -> ByteArray?,
    onOpenUrl: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val bgArgb = if (prepared.useLightPaperCanvas) android.graphics.Color.WHITE else surfaceColorArgb
    val renderKey = remember(messageId, prepared.html.length, prepared.html.hashCode(), allowRemoteImages, prepared.allowAlgorithmicDarkening, bgArgb) {
        "$messageId:${prepared.html.length}:${prepared.html.hashCode()}:$allowRemoteImages:${prepared.allowAlgorithmicDarkening}:$bgArgb"
    }

    AndroidView(
        modifier = modifier.heightIn(min = 120.dp),
        factory = { ctx ->
            EmailWebViewPool.acquire(ctx).apply {
                peekImageCallback = peekRemoteImage
                openUrlCallback = onOpenUrl
                applyDarkModeSetting(settings, prepared.allowAlgorithmicDarkening)
                settings.loadsImagesAutomatically = allowRemoteImages
                settings.blockNetworkLoads = !allowRemoteImages
                allowRemoteImagesFlag = allowRemoteImages
                setBackgroundColor(bgArgb)
                attachEmailClient()
                tag = renderKey
                loadEmailDocument(prepared.html)
            }
        },
        update = { web ->
            web.peekImageCallback = peekRemoteImage
            web.openUrlCallback = onOpenUrl
            web.setBackgroundColor(bgArgb)
            applyDarkModeSetting(web.settings, prepared.allowAlgorithmicDarkening)
            web.allowRemoteImagesFlag = allowRemoteImages
            web.settings.loadsImagesAutomatically = allowRemoteImages
            web.settings.blockNetworkLoads = !allowRemoteImages
            if (web.tag != renderKey) {
                web.tag = renderKey
                web.loadEmailDocument(prepared.html)
            }
        },
        onRelease = { web ->
            EmailWebViewPool.release(web)
        },
    )
}

/** WebView subclass that tracks dynamic contentHeight reflows (e.g. after remote images decode) cleanly. */
internal class AutoHeightWebView(context: Context) : WebView(context) {
    @Volatile var allowRemoteImagesFlag: Boolean = true
    @Volatile var peekImageCallback: ((String) -> ByteArray?)? = null
    @Volatile var openUrlCallback: ((String) -> Unit)? = null
    private var lastContentHeight = 0
    private var downX = 0f
    private var downY = 0f
    private val recheckRunnable = Runnable {
        val current = contentHeight
        if (current > 0 && abs(current - lastContentHeight) > 2) {
            lastContentHeight = current
            requestLayout()
        }
    }

    fun attachEmailClient() {
        webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView?, request: WebResourceRequest?): Boolean {
                val url = request?.url?.toString() ?: return false
                if (url.startsWith("http://", true) || url.startsWith("https://", true) || url.startsWith("mailto:", true)) {
                    openUrlCallback?.invoke(url)
                    return true
                }
                return false
            }

            override fun shouldInterceptRequest(view: WebView?, request: WebResourceRequest?): WebResourceResponse? {
                if (!allowRemoteImagesFlag) return null
                val url = request?.url?.toString() ?: return null
                if (!url.startsWith("http://", true) && !url.startsWith("https://", true)) return null
                val cached = peekImageCallback?.invoke(url) ?: return null
                val mime = sniffImageMime(cached, url)
                return WebResourceResponse(mime, null, ByteArrayInputStream(cached))
            }

            override fun onPageCommitVisible(view: WebView?, url: String?) {
                (view as? AutoHeightWebView)?.scheduleHeightRecheck()
            }

            override fun onPageFinished(view: WebView?, url: String?) {
                (view as? AutoHeightWebView)?.scheduleHeightRecheck()
            }
        }
    }

    fun loadEmailDocument(html: String) {
        lastContentHeight = 0
        scrollTo(0, 0)
        removeCallbacks(recheckRunnable)
        loadDataWithBaseURL("https://poste.local/", html, "text/html", "UTF-8", null)
    }

    fun resetForPool() {
        removeCallbacks(recheckRunnable)
        lastContentHeight = 0
        tag = null
        scrollTo(0, 0)
        stopLoading()
        webViewClient = WebViewClient()
        loadDataWithBaseURL("https://poste.local/", "", "text/html", "UTF-8", null)
        clearHistory()
    }

    fun scheduleHeightRecheck() {
        removeCallbacks(recheckRunnable)
        post(recheckRunnable)
        postDelayed(recheckRunnable, 50L)
        postDelayed(recheckRunnable, 180L)
        postDelayed(recheckRunnable, 500L)
    }

    override fun invalidate() {
        super.invalidate()
        val current = contentHeight
        if (current > 0 && abs(current - lastContentHeight) > 2) {
            lastContentHeight = current
            removeCallbacks(recheckRunnable)
            postDelayed({ requestLayout() }, 32L)
        }
    }

    override fun onTouchEvent(event: MotionEvent): Boolean {
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                downX = event.x
                downY = event.y
            }
            MotionEvent.ACTION_MOVE -> {
                val dx = event.x - downX
                val dy = event.y - downY
                val horizontalDrag = abs(dx) > abs(dy) * 1.25f && abs(dx) > 12f
                val canPanHorizontally = canScrollHorizontally(if (dx > 0f) -1 else 1)
                parent?.requestDisallowInterceptTouchEvent(horizontalDrag && canPanHorizontally)
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                parent?.requestDisallowInterceptTouchEvent(false)
            }
        }
        return super.onTouchEvent(event)
    }
}

private fun applyDarkModeSetting(settings: WebSettings, allowDarkening: Boolean) {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
        settings.isAlgorithmicDarkeningAllowed = allowDarkening
    } else {
        @Suppress("DEPRECATION")
        settings.forceDark = if (allowDarkening) WebSettings.FORCE_DARK_ON else WebSettings.FORCE_DARK_OFF
    }
}

private fun Color.toCssHex(): String {
    val rgb = toArgb() and 0xFFFFFF
    return "#%06X".format(rgb)
}

private fun sniffImageMime(bytes: ByteArray, url: String): String {
    if (bytes.size >= 8 && bytes[0] == 0x89.toByte() && bytes[1] == 0x50.toByte() && bytes[2] == 0x4E.toByte() && bytes[3] == 0x47.toByte()) {
        return "image/png"
    }
    if (bytes.size >= 3 && bytes[0] == 0xFF.toByte() && bytes[1] == 0xD8.toByte() && bytes[2] == 0xFF.toByte()) {
        return "image/jpeg"
    }
    if (bytes.size >= 4 && bytes[0] == 'G'.code.toByte() && bytes[1] == 'I'.code.toByte() && bytes[2] == 'F'.code.toByte()) {
        return "image/gif"
    }
    if (bytes.size >= 12 && bytes[0] == 'R'.code.toByte() && bytes[8] == 'W'.code.toByte() && bytes[9] == 'E'.code.toByte()) {
        return "image/webp"
    }
    val head = bytes.take(64).toByteArray().toString(StandardCharsets.UTF_8).trimStart()
    if (head.startsWith("<svg", ignoreCase = true) || head.contains("<svg", ignoreCase = true)) {
        return "image/svg+xml"
    }
    return when {
        url.contains(".png", true) -> "image/png"
        url.contains(".jpg", true) || url.contains(".jpeg", true) -> "image/jpeg"
        url.contains(".webp", true) -> "image/webp"
        url.contains(".gif", true) -> "image/gif"
        url.contains(".svg", true) -> "image/svg+xml"
        else -> "image/png"
    }
}

private fun buildCidDataUriMap(
    html: String,
    attachments: List<AttachmentMeta>,
    attachmentFile: (String) -> File?,
): Map<String, String> {
    if (!html.contains("cid:", ignoreCase = true)) return emptyMap()
    val out = LinkedHashMap<String, String>()
    for (att in attachments) {
        val cid = att.contentId?.trim()?.trim('<', '>') ?: continue
        if (cid.isEmpty()) continue
        val file = attachmentFile(att.id) ?: continue
        if (!file.isFile || file.length() > 3L * 1024 * 1024) continue
        val b64 = runCatching { Base64.encodeToString(file.readBytes(), Base64.NO_WRAP) }.getOrNull() ?: continue
        out[cid] = "data:${att.contentType.ifBlank { "image/png" }};base64,$b64"
    }
    return out
}

private fun decodeDataUriBitmap(uri: String): androidx.compose.ui.graphics.ImageBitmap? {
    val comma = uri.indexOf(',')
    if (comma < 0 || !uri.substring(0, comma).contains(";base64", ignoreCase = true)) return null
    val bytes = runCatching { Base64.decode(uri.substring(comma + 1), Base64.DEFAULT) }.getOrNull() ?: return null
    return decodeSampledBitmap(bytes)
}

private fun decodeSampledBitmap(bytes: ByteArray, maxWidthPx: Int = 1440): androidx.compose.ui.graphics.ImageBitmap? {
    return runCatching {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        var sample = 1
        while (bounds.outWidth / sample > maxWidthPx) sample *= 2
        val opts = BitmapFactory.Options().apply { inSampleSize = sample }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)?.asImageBitmap()
    }.getOrNull()
}

@Composable
private fun HeaderDetailLine(label: String, value: String) {
    Row(Modifier.fillMaxWidth()) {
        PosteText(label, Poste.type.caption, Modifier.width(48.dp), Poste.colors.textSecondary)
        PosteText(value, Poste.type.caption, Modifier.weight(1f), Poste.colors.textPrimary)
    }
}

@Composable
private fun SnoozeSheet(
    nowMs: Long,
    onPick: (Long, String) -> Unit,
    onDismiss: () -> Unit,
) {
    val zone = remember { ZoneId.systemDefault() }
    val zdt = remember(nowMs) { Instant.ofEpochMilli(nowMs).atZone(zone) }
    val laterToday = zdt.plusHours(3).toInstant().toEpochMilli()
    val tomorrowMorning = zdt.plusDays(1).withHour(8).withMinute(0).withSecond(0).toInstant().toEpochMilli()
    val nextWeek = zdt.plusDays(7).withHour(8).withMinute(0).withSecond(0).toInstant().toEpochMilli()

    PosteSheet(onDismiss) {
        PosteText("Snooze on this device", Poste.type.title, Modifier.semantics { heading() })
        PosteText(
            "Hides this message in Poste until the chosen time. Other email clients stay unchanged.",
            Poste.type.label,
            Modifier.padding(top = Space.s4),
            Poste.colors.textSecondary,
        )
        Spacer(Modifier.height(Space.s20))
        Group {
            ListRow("In 3 hours", value = MailFormat.listTime(laterToday, nowMs), leading = PosteIcons.Clock, onClick = {
                onPick(laterToday, "in 3 hours")
            })
            RowDivider()
            ListRow("Tomorrow morning", value = "08:00", leading = PosteIcons.Clock, onClick = {
                onPick(tomorrowMorning, "tomorrow 08:00")
            })
            RowDivider()
            ListRow("Next week", value = "7 days", leading = PosteIcons.Clock, onClick = {
                onPick(nextWeek, "next week")
            })
        }
    }
}

@Composable
private fun AttachmentPreviewSheet(
    messageId: String,
    attachment: AttachmentMeta,
    attachmentFile: (String) -> File?,
    onDownloadAttachments: suspend (String) -> Boolean,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    val colors = Poste.colors
    val type = Poste.type
    var file by remember(attachment.id) { mutableStateOf(attachmentFile(attachment.id)) }
    var downloading by remember(attachment.id) { mutableStateOf(file == null || !file!!.isFile) }
    var failed by remember(attachment.id) { mutableStateOf(false) }

    LaunchedEffect(attachment.id, messageId) {
        val current = attachmentFile(attachment.id)
        if (current != null && current.isFile) {
            file = current
            downloading = false
        } else {
            downloading = true
            failed = false
            val ok = onDownloadAttachments(messageId)
            val refreshed = attachmentFile(attachment.id)
            file = refreshed
            downloading = false
            failed = !ok || refreshed == null || !refreshed.isFile
        }
    }

    val resolvedFile = file
    PosteSheet(onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState())) {
            PosteText(attachment.name, type.title, Modifier.semantics { heading() })
            PosteText(
                "${attachment.contentType} · ${MailFormat.fileSize(attachment.sizeBytes)}",
                type.caption,
                Modifier.padding(top = Space.s4),
                colors.textSecondary,
            )
            Spacer(Modifier.height(Space.s16))
            when {
                downloading -> {
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .clip(Shapes.inset)
                            .background(colors.surfaceRaised)
                            .padding(Space.s16),
                        verticalArrangement = Arrangement.spacedBy(Space.s12),
                    ) {
                        PosteText("Downloading attachment…", type.label, color = colors.textSecondary)
                        ReaderLoadingBar()
                    }
                }
                resolvedFile == null || !resolvedFile.isFile -> {
                    Notice(
                        if (failed) "Couldn't download this attachment right now. Check your connection and try again."
                        else "This attachment has not been downloaded yet.",
                    )
                }
                attachment.contentType.startsWith("image/") -> {
                    val bmp = remember(resolvedFile.absolutePath) { BitmapFactory.decodeFile(resolvedFile.absolutePath)?.asImageBitmap() }
                    if (bmp != null) {
                        Image(
                            bitmap = bmp,
                            contentDescription = attachment.name,
                            contentScale = ContentScale.FillWidth,
                            modifier = Modifier.fillMaxWidth().clip(Shapes.inset),
                        )
                    }
                }
                attachment.contentType.startsWith("text/") -> {
                    val text = remember(resolvedFile.absolutePath) {
                        runCatching { resolvedFile.readText(StandardCharsets.UTF_8).take(4_000) }.getOrDefault("")
                    }
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .clip(Shapes.inset)
                            .background(colors.surfaceRaised)
                            .padding(Space.s16),
                    ) {
                        PosteText(text, type.label.copy(fontFamily = FontFamily.Monospace))
                    }
                }
                else -> {
                    Notice("Open or share this file using another app on your device.")
                }
            }
            if (resolvedFile != null && resolvedFile.isFile) {
                Spacer(Modifier.height(Space.s20))
                PrimaryButton(
                    text = "Share or open",
                    onClick = {
                        runCatching {
                            val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", resolvedFile)
                            val share = Intent(Intent.ACTION_SEND).apply {
                                this.type = attachment.contentType.ifBlank { "*/*" }
                                putExtra(Intent.EXTRA_STREAM, uri)
                                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                            }
                            context.startActivity(Intent.createChooser(share, attachment.name))
                        }
                    },
                    modifier = Modifier.fillMaxWidth(),
                    leading = { PosteIcon(PosteIcons.Share, null, tint = colors.onAccent, size = 18.dp) },
                )
            }
        }
    }
}

/** Sleek 2dp accent sheen gliding along the hairline divider — visibly active from Frame 0. */
@Composable
private fun ReaderLoadingBar(modifier: Modifier = Modifier) {
    val colors = Poste.colors
    val progress = if (Poste.reducedMotion) {
        0.18f
    } else {
        val transition = rememberInfiniteTransition(label = "readerProgress")
        transition.animateFloat(
            initialValue = 0.08f,
            targetValue = 0.68f,
            animationSpec = infiniteRepeatable(
                animation = tween(900, easing = FastOutSlowInEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "progressPos",
        ).value
    }
    BoxWithConstraints(
        modifier
            .fillMaxWidth()
            .height(2.dp)
            .background(colors.separator.copy(alpha = 0.5f)),
    ) {
        val segWidth = maxWidth * 0.32f
        val maxOffset = (maxWidth - segWidth).coerceAtLeast(0.dp)
        Box(
            Modifier
                .offset(x = maxOffset * progress)
                .width(segWidth)
                .height(2.dp)
                .clip(Shapes.pill)
                .background(colors.accent),
        )
    }
}

/**
 * Instant Frame-0 reader shell while an uncached body downloads: shows the real Subject, Labels,
 * Star button, and Sender card immediately with calm directional shimmer reading lines.
 */
@Composable
private fun ReaderLoadingView(
    summary: MessageSummary?,
    preferences: AppPreferences,
    starred: Boolean,
    nowMs: Long,
    onToggleStar: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = Poste.colors
    val type = Poste.type
    val shimmerOffset = if (Poste.reducedMotion) {
        0.5f
    } else {
        val transition = rememberInfiniteTransition(label = "readerShimmer")
        transition.animateFloat(
            initialValue = -0.4f,
            targetValue = 1.4f,
            animationSpec = infiniteRepeatable(tween(1100, easing = LinearEasing), RepeatMode.Restart),
            label = "shimmerX",
        ).value
    }
    val base = colors.surfaceHigh.copy(alpha = 0.65f)
    val highlight = colors.gray[5].copy(alpha = 0.90f)
    val shimmerBrush = Brush.linearGradient(
        colors = listOf(base, highlight, base),
        start = Offset(x = shimmerOffset * 680f - 240f, y = 0f),
        end = Offset(x = shimmerOffset * 680f + 240f, y = 0f),
    )

    Column(
        modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(bottom = Space.s32),
    ) {
        // Real subject header on frame 0 — exact pixel match with loaded ReaderScreen
        Row(
            Modifier
                .fillMaxWidth()
                .padding(start = Space.s20, end = Space.s8, top = Space.s16, bottom = Space.s8),
            verticalAlignment = Alignment.Top,
        ) {
            Column(Modifier.weight(1f)) {
                if (summary != null) {
                    PosteText(summary.subject.ifBlank { "(No subject)" }, type.title)
                    if (summary.labels.isNotEmpty()) {
                        Spacer(Modifier.height(Space.s8))
                        Row(horizontalArrangement = Arrangement.spacedBy(Space.s8)) {
                            summary.labels.forEach { StatusPill(it, Status.Neutral) }
                        }
                    }
                } else {
                    Box(Modifier.fillMaxWidth(0.75f).height(24.dp).clip(Shapes.small).background(shimmerBrush))
                }
            }
            if (summary != null) {
                PosteIconButton(
                    icon = if (starred) PosteIcons.StarFilled else PosteIcons.StarOutline,
                    contentDescription = if (starred) "Remove star" else "Star",
                    onClick = onToggleStar,
                    tint = if (starred) colors.star else colors.textSecondary,
                )
            }
        }

        Spacer(Modifier.height(Space.s12))

        // Real sender card + calm directional shimmer editorial lines
        Group(Modifier.padding(horizontal = Space.trayMargin)) {
            Row(
                Modifier.fillMaxWidth().padding(Space.cardPadding),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (summary != null) {
                    val displayAddress = if (preferences.hideEmailAddresses) {
                        MailFormat.maskAddress(summary.fromAddress)
                    } else {
                        summary.fromAddress
                    }
                    PosteSenderAvatar(
                        name = summary.fromName,
                        address = summary.fromAddress,
                        size = 40.dp,
                    )
                    Spacer(Modifier.width(Space.s12))
                    Column(Modifier.weight(1f)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            PosteText(summary.senderDisplay, type.bodyStrong, Modifier.weight(1f), maxLines = 1)
                            PosteText(
                                MailFormat.listTime(summary.timestampMs, nowMs),
                                type.caption,
                                color = colors.textSecondary,
                                maxLines = 1,
                            )
                        }
                        PosteText(displayAddress, type.caption, color = colors.textSecondary, maxLines = 1)
                    }
                } else {
                    Box(Modifier.size(40.dp).clip(Shapes.pill).background(shimmerBrush))
                    Spacer(Modifier.width(Space.s12))
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Box(Modifier.fillMaxWidth(0.45f).height(15.dp).clip(Shapes.pill).background(shimmerBrush))
                        Box(Modifier.fillMaxWidth(0.6f).height(12.dp).clip(Shapes.pill).background(shimmerBrush))
                    }
                }
            }

            RowDivider(inset = Space.cardPadding)

            Column(
                Modifier.fillMaxWidth().padding(Space.cardPadding),
                verticalArrangement = Arrangement.spacedBy(Space.s12),
            ) {
                if (summary != null && summary.snippet.isNotBlank()) {
                    PosteText(
                        MailFormat.maskAddressesInText(summary.snippet, preferences.hideEmailAddresses),
                        type.reading,
                        color = colors.textSecondary,
                    )
                    Spacer(Modifier.height(Space.s4))
                } else {
                    // Lead heading line when snippet isn't cached yet
                    Box(Modifier.fillMaxWidth(0.62f).height(18.dp).clip(Shapes.pill).background(shimmerBrush))
                    Spacer(Modifier.height(Space.s4))
                }
                Box(Modifier.fillMaxWidth(0.95f).height(13.dp).clip(Shapes.pill).background(shimmerBrush))
                Box(Modifier.fillMaxWidth(1.0f).height(13.dp).clip(Shapes.pill).background(shimmerBrush))
                Box(Modifier.fillMaxWidth(0.78f).height(13.dp).clip(Shapes.pill).background(shimmerBrush))
                Spacer(Modifier.height(Space.s8))
                Box(Modifier.fillMaxWidth(0.90f).height(13.dp).clip(Shapes.pill).background(shimmerBrush))
                Box(Modifier.fillMaxWidth(0.64f).height(13.dp).clip(Shapes.pill).background(shimmerBrush))
            }
        }
    }
}

@Composable
private fun ReaderActionPill(
    text: String,
    container: Color,
    content: Color,
    icon: androidx.compose.ui.graphics.vector.ImageVector?,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier
            .defaultMinSize(minHeight = 48.dp)
            .clip(Shapes.pill)
            .background(container)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 12.dp),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (icon != null) {
            PosteIcon(icon, null, tint = content, size = 16.dp)
            Spacer(Modifier.width(6.dp))
        }
        PosteText(text, Poste.type.labelStrong, color = content, maxLines = 1)
    }
}

/**
 * Anchored floating popover under the Reader's top-right `⋯` button.
 * Keeps the email in sight instead of slamming up a full-screen bottom sheet, puts the 4 highest-
 * frequency secondary actions in a compact tactile tile strip at the top, and avoids duplicating
 * Archive / Trash (already present directly in the TopBar).
 */
@Composable
private fun ReaderMoreMenu(
    expanded: Boolean,
    onDismiss: () -> Unit,
    headerSummary: MessageSummary,
    latest: MessageDetail?,
    readerMode: ReaderMode,
    hideAddresses: Boolean,
    onMarkUnread: () -> Unit,
    onSnooze: () -> Unit,
    onMoveToFolder: () -> Unit,
    onShare: () -> Unit,
    onToggleReaderMode: () -> Unit,
    onFindFromSender: () -> Unit,
    onCopyText: () -> Unit,
    onCopySender: () -> Unit,
    onReportSpam: () -> Unit,
) {
    val colors = Poste.colors
    DropdownMenu(
        expanded = expanded,
        onDismissRequest = onDismiss,
        offset = DpOffset(x = 0.dp, y = 6.dp),
        shape = Shapes.inset,
        containerColor = colors.surfaceRaised,
        tonalElevation = 0.dp,
        shadowElevation = 16.dp,
        border = BorderStroke(1.dp, colors.separator),
        modifier = Modifier.width(284.dp),
    ) {
        // Top 4-tile tactile quick strip: Unread | Snooze | Move | Share
        Row(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Space.s8, vertical = Space.s4),
            horizontalArrangement = Arrangement.spacedBy(Space.s4),
        ) {
            MoreQuickTile(
                icon = PosteIcons.Mail,
                label = "Unread",
                onClick = onMarkUnread,
                modifier = Modifier.weight(1f),
            )
            MoreQuickTile(
                icon = PosteIcons.Clock,
                label = "Snooze",
                onClick = onSnooze,
                modifier = Modifier.weight(1f),
            )
            MoreQuickTile(
                icon = PosteIcons.Folder,
                label = "Move",
                onClick = onMoveToFolder,
                modifier = Modifier.weight(1f),
            )
            MoreQuickTile(
                icon = PosteIcons.Share,
                label = "Share",
                onClick = onShare,
                modifier = Modifier.weight(1f),
            )
        }

        Box(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Space.s12, vertical = Space.s8)
                .height(1.dp)
                .background(colors.separator),
        )

        if (latest != null && latest.html.isNotBlank()) {
            val toHtml = readerMode != ReaderMode.OriginalHtml
            MoreMenuRow(
                icon = PosteIcons.Code,
                label = if (toHtml) "View full HTML" else "Switch to clean reader",
                onClick = onToggleReaderMode,
            )
        }

        if (headerSummary.fromAddress.isNotBlank()) {
            val senderLabel = headerSummary.senderDisplay.ifBlank { headerSummary.fromAddress }
            MoreMenuRow(
                icon = PosteIcons.Search,
                label = "More from $senderLabel",
                onClick = onFindFromSender,
            )
        }

        MoreMenuRow(
            icon = PosteIcons.Draft,
            label = "Copy message text",
            onClick = onCopyText,
        )

        if (!hideAddresses && headerSummary.fromAddress.isNotBlank()) {
            MoreMenuRow(
                icon = PosteIcons.Person,
                label = "Copy sender address",
                onClick = onCopySender,
            )
        }

        Box(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Space.s12, vertical = Space.s4)
                .height(1.dp)
                .background(colors.separator),
        )

        MoreMenuRow(
            icon = PosteIcons.Shield,
            label = "Report spam",
            destructive = true,
            onClick = onReportSpam,
        )
    }
}

@Composable
private fun MoreQuickTile(
    icon: ImageVector,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = Poste.colors
    Column(
        modifier
            .clip(Shapes.small)
            .background(colors.surfaceHigh)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(vertical = 10.dp, horizontal = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        PosteIcon(icon, null, tint = colors.textPrimary, size = 18.dp)
        PosteText(
            label,
            Poste.type.caption.copy(fontWeight = FontWeight(550)),
            color = colors.textPrimary,
            maxLines = 1,
        )
    }
}

@Composable
private fun MoreMenuRow(
    icon: ImageVector,
    label: String,
    destructive: Boolean = false,
    onClick: () -> Unit,
) {
    val colors = Poste.colors
    val ink = if (destructive) colors.danger else colors.textPrimary
    val iconTint = if (destructive) colors.danger else colors.textSecondary
    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = Space.s8)
            .defaultMinSize(minHeight = 44.dp)
            .clip(Shapes.small)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = Space.s12, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PosteIcon(icon, null, tint = iconTint, size = 18.dp)
        Spacer(Modifier.width(Space.s12))
        PosteText(label, Poste.type.label, Modifier.weight(1f), color = ink, maxLines = 1)
    }
}

@Composable
private fun ReaderMoveFolderSheet(
    folders: List<MailFolder>,
    activeFolder: MailFolder?,
    onPick: (FolderRole, String?, String) -> Unit,
    onDismiss: () -> Unit,
) {
    val destinations = remember(folders, activeFolder) {
        val currentPath = activeFolder?.path
        val currentRole = activeFolder?.role
        val real = folders.filter { f ->
            f.path != currentPath &&
                f.role !in setOf(FolderRole.Drafts, FolderRole.Outbox, FolderRole.Snoozed, FolderRole.Starred, FolderRole.Sent)
        }
        if (real.isNotEmpty()) {
            real
        } else {
            val accId = activeFolder?.accountId.orEmpty()
            listOf(
                MailFolder(accId, "INBOX", "Inbox", FolderRole.Inbox),
                MailFolder(accId, "Archive", "Archive", FolderRole.Archive),
                MailFolder(accId, "Spam", "Spam", FolderRole.Spam),
                MailFolder(accId, "Trash", "Trash", FolderRole.Trash),
            ).filter { it.role != currentRole }
        }
    }

    PosteSheet(onDismiss) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
            PosteText("Move to folder", Poste.type.title, Modifier.semantics { heading() })
            PosteText(
                "Choose a destination folder",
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
                        leading = readerFolderIcon(folder.role),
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

private fun readerFolderIcon(role: FolderRole): ImageVector = when (role) {
    FolderRole.Inbox -> PosteIcons.Inbox
    FolderRole.Archive -> PosteIcons.Archive
    FolderRole.Spam -> PosteIcons.Shield
    FolderRole.Trash -> PosteIcons.Trash
    FolderRole.Label -> PosteIcons.Label
    else -> PosteIcons.Folder
}

private fun openSafeUrl(context: android.content.Context, url: String) {
    if (url.startsWith("mailto:", ignoreCase = true)) {
        runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
        return
    }
    runCatching {
        CustomTabsIntent.Builder().build().launchUrl(context, Uri.parse(url))
    }.onFailure {
        runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
    }
}
