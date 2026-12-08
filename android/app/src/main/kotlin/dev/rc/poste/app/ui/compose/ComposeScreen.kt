package dev.rc.poste.app.ui.compose

import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.rc.poste.app.ui.common.PosteSenderAvatar
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.mime.MimeCodec
import dev.rc.poste.core.model.AccountIdentity
import dev.rc.poste.core.model.DraftAttachment
import dev.rc.poste.core.model.DraftRecord
import dev.rc.poste.design.Notice
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PosteActionSheet
import dev.rc.poste.design.PosteIcon
import dev.rc.poste.design.PosteIcons
import dev.rc.poste.design.PosteSheet
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.PrimaryButton
import dev.rc.poste.design.RowDivider
import dev.rc.poste.design.SecondaryButton
import dev.rc.poste.design.Shapes
import dev.rc.poste.design.SheetAction
import dev.rc.poste.design.Space
import dev.rc.poste.design.TopBarButton
import dev.rc.poste.design.animateColor
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.util.Locale
import java.util.UUID

data class ComposeInitial(
    val draftId: String? = null,
    val accountId: String,
    val title: String = "New message",
    val to: String = "",
    val cc: String = "",
    val bcc: String = "",
    val subject: String = "",
    val body: String = "",
    val inReplyTo: String = "",
    val references: String = "",
    val quotedText: String = "",
    val attachments: List<DraftAttachment> = emptyList(),
)

private enum class RecipientField { To, Cc, Bcc }

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ComposeScreen(
    initial: ComposeInitial,
    accounts: List<AccountIdentity>,
    contacts: List<Pair<String, String>>,
    hideAddresses: Boolean,
    onSaveDraft: suspend (DraftRecord) -> DraftRecord,
    onDeleteDraft: (String) -> Unit,
    onSend: (
        accountId: String,
        draftId: String?,
        to: String,
        cc: String,
        bcc: String,
        subject: String,
        body: String,
        inReplyTo: String,
        references: String,
        attachments: List<DraftAttachment>,
    ) -> Unit,
    onClose: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val scrollState = rememberScrollState()
    val toFocusRequester = remember { FocusRequester() }
    val subjectFocusRequester = remember { FocusRequester() }
    val bodyFocusRequester = remember { FocusRequester() }

    val isExistingDraft = initial.draftId != null
    val draftId = remember(initial.draftId) { initial.draftId ?: "draft-${UUID.randomUUID()}" }
    var fromAccountId by remember(initial.accountId) { mutableStateOf(initial.accountId) }

    var toChips by remember(initial.to) { mutableStateOf(splitRecipientTokens(initial.to)) }
    var toDraft by remember(initial.to) { mutableStateOf("") }
    var ccChips by remember(initial.cc) { mutableStateOf(splitRecipientTokens(initial.cc)) }
    var ccDraft by remember(initial.cc) { mutableStateOf("") }
    var bccChips by remember(initial.bcc) { mutableStateOf(splitRecipientTokens(initial.bcc)) }
    var bccDraft by remember(initial.bcc) { mutableStateOf("") }
    var activeRecipientField by remember { mutableStateOf(RecipientField.To) }

    var showCcBcc by remember(initial.cc, initial.bcc) { mutableStateOf(initial.cc.isNotBlank() || initial.bcc.isNotBlank()) }
    var subject by remember(initial.subject) { mutableStateOf(initial.subject) }
    var body by remember(initial.body) { mutableStateOf(initial.body) }
    var includeQuote by remember(initial.quotedText) { mutableStateOf(initial.quotedText.isNotBlank()) }
    var quoteExpanded by remember(initial.quotedText) { mutableStateOf(false) }
    var attachments by remember(initial.attachments) { mutableStateOf(initial.attachments) }

    var savedStatus by remember { mutableStateOf<String?>(null) }
    var validationError by remember { mutableStateOf<String?>(null) }
    var showAccountPicker by remember { mutableStateOf(false) }
    var showCloseSheet by remember { mutableStateOf(false) }

    val to = combineRecipients(toChips, toDraft)
    val cc = combineRecipients(ccChips, ccDraft)
    val bcc = combineRecipients(bccChips, bccDraft)

    val fromAccount = accounts.firstOrNull { it.id == fromAccountId } ?: accounts.firstOrNull()
    val initialToNormalized = remember(initial.to) { splitRecipientTokens(initial.to).joinToString(", ") }
    val initialCcNormalized = remember(initial.cc) { splitRecipientTokens(initial.cc).joinToString(", ") }
    val initialBccNormalized = remember(initial.bcc) { splitRecipientTokens(initial.bcc).joinToString(", ") }

    val hasChanges = to != initialToNormalized ||
        cc != initialCcNormalized ||
        bcc != initialBccNormalized ||
        subject != initial.subject ||
        body != initial.body ||
        attachments != initial.attachments

    val contactNameByEmail = remember(contacts) {
        contacts.associate { (name, email) -> email.lowercase(Locale.US) to name }
    }

    // Debounced local autosave so writing survives rotation, backgrounding, or interruption.
    LaunchedEffect(to, cc, bcc, subject, body, attachments, fromAccountId, includeQuote) {
        if (!hasChanges) return@LaunchedEffect
        val record = DraftRecord(
            id = draftId,
            accountId = fromAccountId,
            to = to,
            cc = cc,
            bcc = bcc,
            subject = subject,
            body = body,
            inReplyTo = initial.inReplyTo,
            references = initial.references,
            quotedText = initial.quotedText,
            includeQuote = includeQuote,
            attachments = attachments,
        )
        if (record.isEmpty) return@LaunchedEffect
        delay(1_200)
        onSaveDraft(record)
        savedStatus = "Saved"
    }

    fun addAttachmentUris(uris: List<Uri>) {
        if (uris.isEmpty()) return
        val added = uris.mapNotNull { uri ->
            runCatching {
                val cr = context.contentResolver
                var name = "attachment"
                var size = 0L
                cr.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { c ->
                    if (c.moveToFirst()) {
                        name = c.getString(0) ?: name
                        size = c.getLong(1)
                    }
                }
                val mime = cr.getType(uri) ?: "application/octet-stream"
                DraftAttachment(name, mime, size, uri.toString())
            }.getOrNull()
        }
        if (added.isNotEmpty()) {
            attachments = attachments + added
            validationError = null
        }
    }

    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        addAttachmentUris(uris)
    }
    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        addAttachmentUris(uris)
    }

    fun requestClose() {
        if (hasChanges && (to.isNotBlank() || cc.isNotBlank() || bcc.isNotBlank() || subject.isNotBlank() || body.isNotBlank() || attachments.isNotEmpty())) {
            showCloseSheet = true
        } else {
            onClose()
        }
    }

    fun submitSend() {
        val recipients = MimeCodec.extractEmailAddresses("$to, $cc, $bcc")
        if (recipients.isEmpty()) {
            validationError = "Add at least one valid email address in To, Cc or Bcc."
            return
        }
        val totalBytes = attachments.sumOf { it.sizeBytes }
        if (totalBytes > 18L * 1024 * 1024) {
            validationError = "Combined attachments exceed the 18 MB limit."
            return
        }
        validationError = null
        val fullBody = buildString {
            append(body.trimEnd())
            val sig = fromAccount?.signature?.trim().orEmpty()
            if (sig.isNotBlank() && !body.contains(sig)) {
                append("\n\n-- \n").append(sig)
            }
            if (includeQuote && initial.quotedText.isNotBlank()) {
                append("\n\n").append(initial.quotedText)
            }
        }
        onSend(
            fromAccountId,
            draftId,
            to,
            cc,
            bcc,
            subject,
            fullBody,
            initial.inReplyTo,
            initial.references,
            attachments,
        )
        onClose()
    }

    BackHandler { requestClose() }

    LaunchedEffect(Unit) {
        if (initial.to.isBlank()) {
            runCatching { toFocusRequester.requestFocus() }
        } else if (initial.body.isBlank()) {
            runCatching { bodyFocusRequester.requestFocus() }
        }
    }

    val canSend = to.isNotBlank() || cc.isNotBlank() || bcc.isNotBlank()
    val sendBg = animateColor(if (canSend) colors.accent else colors.surfaceRaised)
    val sendInk = animateColor(if (canSend) colors.onAccent else colors.textSecondary)

    // Autocomplete from cached contacts for whichever recipient row (To / Cc / Bcc) is being typed.
    val activeDraftToken = when (activeRecipientField) {
        RecipientField.To -> toDraft.trim()
        RecipientField.Cc -> ccDraft.trim()
        RecipientField.Bcc -> bccDraft.trim()
    }
    val existingEmails = remember(toChips, ccChips, bccChips) {
        (toChips + ccChips + bccChips).map { extractAddressOnly(it).lowercase(Locale.US) }.toSet()
    }
    val suggestions = remember(activeDraftToken, contacts, existingEmails) {
        if (activeDraftToken.length < 2 || activeDraftToken.contains(' ')) {
            emptyList()
        } else {
            contacts.filter { (name, email) ->
                email.lowercase(Locale.US) !in existingEmails &&
                    (name.contains(activeDraftToken, ignoreCase = true) || email.contains(activeDraftToken, ignoreCase = true))
            }.take(4)
        }
    }

    val scrolled by remember { derivedStateOf { scrollState.value > 8 } }

    Column(
        Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .imePadding()
            .navigationBarsPadding(),
    ) {
        // Clean editorial TopBar: Back arrow (matches Reader/Search/Settings), title, and Send pill
        Row(
            Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = Space.s12, vertical = Space.s8),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TopBarButton(PosteIcons.Back, "Back", { requestClose() })
            Spacer(Modifier.width(Space.s12))
            Column(Modifier.weight(1f)) {
                PosteText(initial.title, type.subtitle, maxLines = 1)
                if (savedStatus != null) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        Box(Modifier.size(5.dp).clip(CircleShape).background(colors.positive))
                        PosteText("Draft saved", type.caption, color = colors.textSecondary, maxLines = 1)
                    }
                }
            }
            Row(
                Modifier
                    .defaultMinSize(minHeight = 40.dp)
                    .clip(Shapes.pill)
                    .background(sendBg)
                    .then(
                        if (!canSend) Modifier.border(1.dp, colors.separator, Shapes.pill) else Modifier,
                    )
                    .clickable(role = Role.Button, onClick = { submitSend() })
                    .padding(horizontal = Space.s16, vertical = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PosteText("Send", type.labelStrong, color = sendInk)
                Spacer(Modifier.width(6.dp))
                PosteIcon(PosteIcons.Send, null, tint = sendInk, size = 15.dp)
            }
        }

        if (scrolled) {
            Box(Modifier.fillMaxWidth().height(1.dp).background(colors.separator.copy(alpha = 0.6f)))
        }

        // Scrollable stationery sheet: Compact Envelope Card + Seamless Borderless Writing Canvas
        Column(
            Modifier
                .weight(1f)
                .verticalScroll(scrollState),
        ) {
            validationError?.let { err ->
                Notice(
                    text = err,
                    modifier = Modifier.padding(horizontal = Space.trayMargin, vertical = Space.s8),
                    action = "Dismiss",
                    onAction = { validationError = null },
                )
            }

            // 1. Unified Compact Envelope Card (From / To / Cc / Bcc with whisper hairlines — zero boxy clutter!)
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(horizontal = Space.trayMargin, vertical = Space.s4)
                    .clip(Shapes.card)
                    .background(colors.surface)
                    .border(1.dp, colors.separator.copy(alpha = 0.55f), Shapes.card),
            ) {
                // From row
                fromAccount?.let { acc ->
                    val shownAddr = if (hideAddresses) MailFormat.maskAddress(acc.email) else acc.email
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = 44.dp)
                            .then(
                                if (accounts.size > 1) Modifier.clickable(role = Role.Button) { showAccountPicker = true } else Modifier,
                            )
                            .padding(horizontal = Space.s16, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        PosteText("From", type.caption, Modifier.width(38.dp), colors.textTertiary)
                        PosteSenderAvatar(
                            name = acc.displayName,
                            address = acc.email,
                            size = 22.dp,
                        )
                        Spacer(Modifier.width(Space.s8))
                        Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically) {
                            if (acc.displayName.isNotBlank()) {
                                PosteText(acc.displayName, type.label, maxLines = 1)
                                PosteText(
                                    "  ·  $shownAddr",
                                    type.caption,
                                    Modifier.weight(1f, fill = false),
                                    colors.textSecondary,
                                    maxLines = 1,
                                )
                            } else {
                                PosteText(shownAddr, type.label, maxLines = 1)
                            }
                        }
                        if (accounts.size > 1) {
                            Spacer(Modifier.width(Space.s4))
                            PosteIcon(PosteIcons.ChevronDown, "Switch sender", tint = colors.textTertiary, size = 16.dp)
                        }
                    }
                    EnvelopeDivider()
                }

                // To row (tactile recipient chips + inline typing)
                RecipientChipRow(
                    label = "To",
                    chips = toChips,
                    draft = toDraft,
                    placeholder = "Add recipient",
                    contactNameByEmail = contactNameByEmail,
                    hideAddresses = hideAddresses,
                    focusRequester = toFocusRequester,
                    onFocus = { activeRecipientField = RecipientField.To },
                    onDraftChange = { input ->
                        validationError = null
                        val (added, rest) = extractCommittedTokens(input)
                        if (added.isNotEmpty()) toChips = appendUniqueTokens(toChips, added)
                        toDraft = rest
                    },
                    onCommitDraft = {
                        val trimmed = toDraft.trim().trimEnd(',', ';')
                        if (trimmed.isNotEmpty()) {
                            toChips = appendUniqueTokens(toChips, listOf(trimmed))
                            toDraft = ""
                        }
                    },
                    onRemoveChip = { idx -> toChips = toChips.filterIndexed { i, _ -> i != idx } },
                    onNext = { runCatching { subjectFocusRequester.requestFocus() } },
                )

                // Collapsible Cc & Bcc inside the same unified envelope
                AnimatedVisibility(
                    visible = showCcBcc,
                    enter = expandVertically() + fadeIn(),
                    exit = shrinkVertically() + fadeOut(),
                ) {
                    Column {
                        EnvelopeDivider()
                        RecipientChipRow(
                            label = "Cc",
                            chips = ccChips,
                            draft = ccDraft,
                            placeholder = "Add Cc",
                            contactNameByEmail = contactNameByEmail,
                            hideAddresses = hideAddresses,
                            onFocus = { activeRecipientField = RecipientField.Cc },
                            onDraftChange = { input ->
                                val (added, rest) = extractCommittedTokens(input)
                                if (added.isNotEmpty()) ccChips = appendUniqueTokens(ccChips, added)
                                ccDraft = rest
                            },
                            onCommitDraft = {
                                val trimmed = ccDraft.trim().trimEnd(',', ';')
                                if (trimmed.isNotEmpty()) {
                                    ccChips = appendUniqueTokens(ccChips, listOf(trimmed))
                                    ccDraft = ""
                                }
                            },
                            onRemoveChip = { idx -> ccChips = ccChips.filterIndexed { i, _ -> i != idx } },
                            onNext = { runCatching { subjectFocusRequester.requestFocus() } },
                        )
                        EnvelopeDivider()
                        RecipientChipRow(
                            label = "Bcc",
                            chips = bccChips,
                            draft = bccDraft,
                            placeholder = "Private copy",
                            contactNameByEmail = contactNameByEmail,
                            hideAddresses = hideAddresses,
                            onFocus = { activeRecipientField = RecipientField.Bcc },
                            onDraftChange = { input ->
                                val (added, rest) = extractCommittedTokens(input)
                                if (added.isNotEmpty()) bccChips = appendUniqueTokens(bccChips, added)
                                bccDraft = rest
                            },
                            onCommitDraft = {
                                val trimmed = bccDraft.trim().trimEnd(',', ';')
                                if (trimmed.isNotEmpty()) {
                                    bccChips = appendUniqueTokens(bccChips, listOf(trimmed))
                                    bccDraft = ""
                                }
                            },
                            onRemoveChip = { idx -> bccChips = bccChips.filterIndexed { i, _ -> i != idx } },
                            onNext = { runCatching { subjectFocusRequester.requestFocus() } },
                        )
                    }
                }
            }

            // Elevated contact autocomplete dropdown card (with live avatars)
            AnimatedVisibility(
                visible = suggestions.isNotEmpty(),
                enter = expandVertically() + fadeIn(),
                exit = shrinkVertically() + fadeOut(),
            ) {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .padding(horizontal = Space.trayMargin, vertical = Space.s4)
                        .clip(Shapes.inset)
                        .background(colors.surfaceHigh)
                        .border(1.dp, colors.separator, Shapes.inset),
                ) {
                    suggestions.forEachIndexed { idx, (name, email) ->
                        if (idx > 0) RowDivider(inset = 56.dp)
                        val displayEmail = if (hideAddresses) MailFormat.maskAddress(email) else email
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .clickable(role = Role.Button) {
                                    when (activeRecipientField) {
                                        RecipientField.To -> {
                                            toChips = appendUniqueTokens(toChips, listOf(email))
                                            toDraft = ""
                                        }
                                        RecipientField.Cc -> {
                                            ccChips = appendUniqueTokens(ccChips, listOf(email))
                                            ccDraft = ""
                                        }
                                        RecipientField.Bcc -> {
                                            bccChips = appendUniqueTokens(bccChips, listOf(email))
                                            bccDraft = ""
                                        }
                                    }
                                    validationError = null
                                }
                                .padding(horizontal = Space.s16, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            PosteSenderAvatar(name = name, address = email, size = 32.dp)
                            Spacer(Modifier.width(Space.s12))
                            Column(Modifier.weight(1f)) {
                                PosteText(name.ifBlank { displayEmail }, type.labelStrong, maxLines = 1)
                                if (name.isNotBlank()) {
                                    PosteText(displayEmail, type.caption, color = colors.textSecondary, maxLines = 1)
                                }
                            }
                        }
                    }
                }
            }

            // 2. Seamless Open Editorial Writing Canvas — Subject headline directly on canvas (no form box!)
            BasicTextField(
                value = subject,
                onValueChange = { subject = it },
                modifier = Modifier
                    .fillMaxWidth()
                    .focusRequester(subjectFocusRequester)
                    .padding(horizontal = Space.s20, vertical = Space.s16),
                textStyle = type.title.copy(color = colors.textPrimary),
                singleLine = false,
                maxLines = 3,
                cursorBrush = SolidColor(colors.accent),
                keyboardOptions = KeyboardOptions(
                    capitalization = KeyboardCapitalization.Sentences,
                    imeAction = ImeAction.Next,
                ),
                keyboardActions = KeyboardActions(
                    onNext = { runCatching { bodyFocusRequester.requestFocus() } },
                ),
                decorationBox = { inner ->
                    Box {
                        if (subject.isEmpty()) {
                            PosteText("Subject", type.title, color = colors.textTertiary)
                        }
                        inner()
                    }
                },
            )

            Box(
                Modifier
                    .fillMaxWidth()
                    .padding(horizontal = Space.s20)
                    .height(1.dp)
                    .background(colors.separator.copy(alpha = 0.55f)),
            )

            // 3. Tactile horizontal attachment cards (file-type badge + name + size + remove)
            if (attachments.isNotEmpty()) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState())
                        .padding(horizontal = Space.s20, vertical = Space.s12),
                    horizontalArrangement = Arrangement.spacedBy(Space.s8),
                ) {
                    attachments.forEachIndexed { idx, att ->
                        ComposeAttachmentCard(
                            attachment = att,
                            onRemove = { attachments = attachments.filterIndexed { i, _ -> i != idx } },
                        )
                    }
                }
            }

            // 4. Open, uninterrupted writing canvas (tapping empty area below focuses the cursor!)
            val emptySpaceInteraction = remember { MutableInteractionSource() }
            Column(
                Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 280.dp)
                    .clickable(interactionSource = emptySpaceInteraction, indication = null) {
                        runCatching { bodyFocusRequester.requestFocus() }
                    }
                    .padding(horizontal = Space.s20, vertical = Space.s16),
            ) {
                BasicTextField(
                    value = body,
                    onValueChange = { body = it },
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = 88.dp)
                        .focusRequester(bodyFocusRequester),
                    textStyle = type.reading.copy(color = colors.textPrimary),
                    singleLine = false,
                    cursorBrush = SolidColor(colors.accent),
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                    decorationBox = { inner ->
                        Box {
                            if (body.isEmpty()) {
                                PosteText("Write your message…", type.reading, color = colors.textTertiary)
                            }
                            inner()
                        }
                    },
                )

                // Quiet automatic signature preview if account defines one
                val sig = fromAccount?.signature?.trim().orEmpty()
                if (sig.isNotBlank()) {
                    Spacer(Modifier.height(Space.s16))
                    PosteText("--", type.caption, color = colors.textTertiary)
                    PosteText(sig, type.caption, color = colors.textTertiary)
                }

                // 5. Refined editorial quoted-thread block (replaces clunky bottom card)
                if (initial.quotedText.isNotBlank()) {
                    Spacer(Modifier.height(Space.s20))
                    ComposeQuotedBlock(
                        quotedText = initial.quotedText,
                        included = includeQuote,
                        expanded = quoteExpanded,
                        onToggleExpand = { quoteExpanded = !quoteExpanded },
                        onToggleInclude = { includeQuote = !includeQuote },
                    )
                }
            }

            Spacer(Modifier.height(Space.s24))
        }

        // 6. Thumb-Zone Keyboard Accessory Bar (pinned right above IME — Attach, Photo, Cc/Bcc, Discard)
        Box(Modifier.fillMaxWidth().height(1.dp).background(colors.separator.copy(alpha = 0.65f)))
        Row(
            Modifier
                .fillMaxWidth()
                .background(colors.surface)
                .padding(horizontal = Space.s12, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            AccessoryIconButton(
                icon = PosteIcons.Attachment,
                description = "Attach file",
                badgeCount = attachments.size,
                onClick = { filePicker.launch(arrayOf("*/*")) },
            )
            Spacer(Modifier.width(Space.s4))
            AccessoryIconButton(
                icon = PosteIcons.Image,
                description = "Attach photo",
                onClick = { photoPicker.launch(arrayOf("image/*")) },
            )
            Spacer(Modifier.width(Space.s8))
            val ccBccActive = showCcBcc || cc.isNotBlank() || bcc.isNotBlank()
            Row(
                Modifier
                    .clip(Shapes.pill)
                    .background(if (ccBccActive) colors.accentSelected else colors.surfaceRaised)
                    .clickable(role = Role.Button) { showCcBcc = !showCcBcc }
                    .padding(horizontal = 12.dp, vertical = 7.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PosteText(
                    "Cc/Bcc",
                    type.caption.copy(fontWeight = FontWeight(600)),
                    color = if (ccBccActive) colors.accentText else colors.textSecondary,
                )
            }
            Spacer(Modifier.weight(1f))
            if (attachments.isNotEmpty()) {
                val totalBytes = attachments.sumOf { it.sizeBytes }
                val overLimit = totalBytes > 18L * 1024 * 1024
                PosteText(
                    MailFormat.fileSize(totalBytes),
                    type.caption,
                    Modifier.padding(end = Space.s8),
                    color = if (overLimit) colors.danger else colors.textTertiary,
                )
            }
            AccessoryIconButton(
                icon = PosteIcons.Trash,
                description = "Discard draft",
                tint = colors.textSecondary,
                onClick = {
                    if (hasChanges || isExistingDraft) {
                        showCloseSheet = true
                    } else {
                        onClose()
                    }
                },
            )
        }
    }

    if (showAccountPicker) {
        PosteActionSheet(
            title = "Send from",
            onDismiss = { showAccountPicker = false },
            actions = accounts.map { acc ->
                val shown = if (hideAddresses) MailFormat.maskAddress(acc.email) else acc.email
                SheetAction(
                    label = acc.displayName.ifBlank { shown },
                    supporting = "$shown · ${acc.provider.displayName}",
                    icon = if (acc.id == fromAccountId) PosteIcons.Check else PosteIcons.Mail,
                    onClick = { fromAccountId = acc.id },
                )
            },
        )
    }

    if (showCloseSheet) {
        PosteSheet(onDismiss = { showCloseSheet = false }) {
            PosteText(if (isExistingDraft) "Keep changes to draft?" else "Save this draft?", type.title)
            PosteText(
                if (isExistingDraft) {
                    "Discarding changes leaves the previously saved draft intact."
                } else {
                    "You can pick up right where you left off in Drafts."
                },
                type.label,
                Modifier.padding(top = Space.s8),
                colors.textSecondary,
            )
            Spacer(Modifier.height(Space.s24))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s8, Alignment.End)) {
                SecondaryButton(
                    text = if (isExistingDraft) "Discard changes" else "Discard",
                    onClick = {
                        showCloseSheet = false
                        if (!isExistingDraft) onDeleteDraft(draftId)
                        onClose()
                    },
                    textColor = colors.danger,
                )
                PrimaryButton(
                    text = "Save draft",
                    onClick = {
                        showCloseSheet = false
                        scope.launch {
                            onSaveDraft(
                                DraftRecord(
                                    id = draftId,
                                    accountId = fromAccountId,
                                    to = to,
                                    cc = cc,
                                    bcc = bcc,
                                    subject = subject,
                                    body = body,
                                    inReplyTo = initial.inReplyTo,
                                    references = initial.references,
                                    quotedText = initial.quotedText,
                                    includeQuote = includeQuote,
                                    attachments = attachments,
                                ),
                            )
                            onClose()
                        }
                    },
                )
            }
        }
    }
}

@Composable
private fun EnvelopeDivider() {
    Box(
        Modifier
            .fillMaxWidth()
            .padding(start = Space.s16)
            .height(1.dp)
            .background(Poste.colors.separator.copy(alpha = 0.5f)),
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RecipientChipRow(
    label: String,
    chips: List<String>,
    draft: String,
    placeholder: String,
    contactNameByEmail: Map<String, String>,
    hideAddresses: Boolean,
    focusRequester: FocusRequester? = null,
    onFocus: () -> Unit,
    onDraftChange: (String) -> Unit,
    onCommitDraft: () -> Unit,
    onRemoveChip: (Int) -> Unit,
    onNext: () -> Unit,
    trailing: (@Composable () -> Unit)? = null,
) {
    val colors = Poste.colors
    val type = Poste.type
    Row(
        Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 46.dp)
            .padding(start = Space.s16, end = Space.s8, top = 7.dp, bottom = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PosteText(label, type.caption, Modifier.width(38.dp), colors.textTertiary)
        FlowRow(
            Modifier.weight(1f),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            chips.forEachIndexed { idx, token ->
                val email = extractAddressOnly(token)
                val matchedName = contactNameByEmail[email.lowercase(Locale.US)]
                    ?: extractDisplayName(token)
                val shownLabel = when {
                    !matchedName.isNullOrBlank() -> matchedName
                    hideAddresses -> MailFormat.maskAddress(email)
                    else -> email
                }
                val valid = isPlausibleEmail(email)
                Row(
                    Modifier
                        .clip(Shapes.pill)
                        .background(if (valid) colors.surfaceRaised else colors.dangerContainer)
                        .border(
                            1.dp,
                            if (valid) colors.separator.copy(alpha = 0.7f) else colors.danger.copy(alpha = 0.6f),
                            Shapes.pill,
                        )
                        .padding(start = 4.dp, end = 6.dp, top = 3.dp, bottom = 3.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    PosteSenderAvatar(
                        name = matchedName.orEmpty(),
                        address = email,
                        size = 20.dp,
                    )
                    Spacer(Modifier.width(6.dp))
                    PosteText(
                        shownLabel,
                        type.caption.copy(fontWeight = FontWeight(550)),
                        Modifier.widthIn(max = 190.dp),
                        color = if (valid) colors.textPrimary else colors.danger,
                        maxLines = 1,
                    )
                    Spacer(Modifier.width(4.dp))
                    Box(
                        Modifier
                            .size(18.dp)
                            .clip(Shapes.pill)
                            .clickable(role = Role.Button) { onRemoveChip(idx) }
                            .semantics { contentDescription = "Remove $shownLabel" },
                        contentAlignment = Alignment.Center,
                    ) {
                        PosteIcon(
                            PosteIcons.Close,
                            null,
                            tint = if (valid) colors.textTertiary else colors.danger,
                            size = 11.dp,
                        )
                    }
                }
            }

            BasicTextField(
                value = draft,
                onValueChange = onDraftChange,
                modifier = Modifier
                    .widthIn(min = 84.dp)
                    .defaultMinSize(minHeight = 28.dp)
                    .then(if (focusRequester != null) Modifier.focusRequester(focusRequester) else Modifier)
                    .onFocusChanged { state ->
                        if (state.isFocused) {
                            onFocus()
                        } else if (draft.isNotBlank()) {
                            onCommitDraft()
                        }
                    }
                    .onPreviewKeyEvent { ev ->
                        if (ev.type == KeyEventType.KeyDown && ev.key == Key.Backspace && draft.isEmpty() && chips.isNotEmpty()) {
                            onRemoveChip(chips.lastIndex)
                            true
                        } else {
                            false
                        }
                    },
                textStyle = type.label.copy(color = colors.textPrimary),
                singleLine = true,
                cursorBrush = SolidColor(colors.accent),
                keyboardOptions = KeyboardOptions(
                    keyboardType = KeyboardType.Email,
                    imeAction = ImeAction.Next,
                ),
                keyboardActions = KeyboardActions(
                    onNext = {
                        if (draft.isNotBlank()) onCommitDraft() else onNext()
                    },
                ),
                decorationBox = { inner ->
                    Box(Modifier.padding(vertical = 4.dp), contentAlignment = Alignment.CenterStart) {
                        if (draft.isEmpty() && chips.isEmpty()) {
                            PosteText(placeholder, type.label, color = colors.textTertiary, maxLines = 1)
                        }
                        inner()
                    }
                },
            )
        }
        trailing?.invoke()
    }
}

@Composable
private fun ComposeAttachmentCard(
    attachment: DraftAttachment,
    onRemove: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val ext = attachment.name.substringAfterLast('.', "").uppercase(Locale.US)
    val (badgeLabel, badgeBg, badgeInk) = when {
        ext == "PDF" || attachment.contentType.contains("pdf", ignoreCase = true) ->
            Triple("PDF", colors.dangerContainer, colors.danger)
        attachment.contentType.startsWith("image/", ignoreCase = true) || ext in setOf("PNG", "JPG", "JPEG", "WEBP", "GIF", "HEIC") ->
            Triple("IMG", colors.accentContainer, colors.accentText)
        ext in setOf("CSV", "XLS", "XLSX") ->
            Triple("XLS", colors.positiveContainer, colors.positive)
        ext in setOf("ZIP", "TAR", "GZ", "RAR", "7Z") ->
            Triple("ZIP", colors.warningContainer, colors.warning)
        ext.length in 2..4 ->
            Triple(ext, colors.surfaceHigh, colors.textSecondary)
        else ->
            Triple("FILE", colors.surfaceHigh, colors.textSecondary)
    }

    Row(
        Modifier
            .clip(Shapes.small)
            .background(colors.surfaceRaised)
            .border(1.dp, colors.separator.copy(alpha = 0.65f), Shapes.small)
            .padding(start = 8.dp, end = 6.dp, top = 7.dp, bottom = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            Modifier
                .clip(RoundedCornerShape(7.dp))
                .background(badgeBg)
                .padding(horizontal = 7.dp, vertical = 4.dp),
            contentAlignment = Alignment.Center,
        ) {
            PosteText(
                badgeLabel,
                type.caption.copy(fontSize = 11.sp, fontWeight = FontWeight(700)),
                color = badgeInk,
                maxLines = 1,
            )
        }
        Spacer(Modifier.width(Space.s8))
        Column(Modifier.widthIn(max = 172.dp)) {
            PosteText(attachment.name, type.caption.copy(fontWeight = FontWeight(600)), maxLines = 1)
            PosteText(MailFormat.fileSize(attachment.sizeBytes), type.caption, color = colors.textSecondary, maxLines = 1)
        }
        Spacer(Modifier.width(Space.s8))
        Box(
            Modifier
                .size(26.dp)
                .clip(Shapes.pill)
                .background(colors.surfaceHigh)
                .clickable(role = Role.Button, onClick = onRemove)
                .semantics { contentDescription = "Remove ${attachment.name}" },
            contentAlignment = Alignment.Center,
        ) {
            PosteIcon(PosteIcons.Close, null, tint = colors.textSecondary, size = 13.dp)
        }
    }
}

@Composable
private fun ComposeQuotedBlock(
    quotedText: String,
    included: Boolean,
    expanded: Boolean,
    onToggleExpand: () -> Unit,
    onToggleInclude: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    if (!included) {
        Row(
            Modifier
                .clip(Shapes.pill)
                .background(colors.surface)
                .border(1.dp, colors.separator.copy(alpha = 0.55f), Shapes.pill)
                .clickable(role = Role.Button, onClick = onToggleInclude)
                .padding(horizontal = 12.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PosteText("Quoted message omitted", type.caption, color = colors.textTertiary)
            PosteText("  ·  Restore", type.caption.copy(fontWeight = FontWeight(600)), color = colors.accentText)
        }
        return
    }

    Column {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s8)) {
            Row(
                Modifier
                    .clip(Shapes.pill)
                    .background(colors.surfaceRaised)
                    .border(1.dp, colors.separator.copy(alpha = 0.6f), Shapes.pill)
                    .clickable(role = Role.Button, onClick = onToggleExpand)
                    .padding(horizontal = 11.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PosteText("···", type.labelStrong, color = colors.textSecondary)
                Spacer(Modifier.width(6.dp))
                PosteText(
                    if (expanded) "Hide quoted" else "Quoted message",
                    type.caption.copy(fontWeight = FontWeight(600)),
                    color = colors.textSecondary,
                )
            }
            Box(
                Modifier
                    .size(28.dp)
                    .clip(Shapes.pill)
                    .background(colors.surface)
                    .border(1.dp, colors.separator.copy(alpha = 0.55f), Shapes.pill)
                    .clickable(role = Role.Button, onClick = onToggleInclude)
                    .semantics { contentDescription = "Remove quoted message" },
                contentAlignment = Alignment.Center,
            ) {
                PosteIcon(PosteIcons.Close, null, tint = colors.textTertiary, size = 13.dp)
            }
        }

        AnimatedVisibility(
            visible = expanded,
            enter = expandVertically() + fadeIn(),
            exit = shrinkVertically() + fadeOut(),
        ) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(top = Space.s12),
            ) {
                Box(
                    Modifier
                        .width(2.dp)
                        .height(64.dp)
                        .clip(Shapes.pill)
                        .background(colors.separator),
                )
                Spacer(Modifier.width(Space.s12))
                PosteText(
                    quotedText,
                    type.caption,
                    Modifier.weight(1f),
                    color = colors.textSecondary,
                    maxLines = 12,
                )
            }
        }
    }
}

@Composable
private fun AccessoryIconButton(
    icon: ImageVector,
    description: String,
    tint: Color = Poste.colors.textPrimary,
    badgeCount: Int = 0,
    onClick: () -> Unit,
) {
    val colors = Poste.colors
    Box(
        Modifier
            .size(40.dp)
            .clip(Shapes.pill)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        PosteIcon(icon, null, tint = tint, size = 20.dp)
        if (badgeCount > 0) {
            Box(
                Modifier
                    .align(Alignment.TopEnd)
                    .padding(top = 3.dp, end = 3.dp)
                    .size(17.dp)
                    .clip(CircleShape)
                    .background(colors.accent)
                    .border(1.5.dp, colors.surface, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                PosteText(
                    badgeCount.coerceAtMost(9).toString(),
                    Poste.type.caption.copy(fontSize = 10.sp, fontWeight = FontWeight(700)),
                    color = colors.onAccent,
                )
            }
        }
    }
}

private fun splitRecipientTokens(raw: String): List<String> =
    raw.split(',', ';', '\n')
        .map { it.trim() }
        .filter { it.isNotEmpty() }

private fun combineRecipients(chips: List<String>, draft: String): String =
    (chips + listOfNotNull(draft.trim().takeIf { it.isNotBlank() })).joinToString(", ")

private fun appendUniqueTokens(existing: List<String>, incoming: List<String>): List<String> {
    val seen = existing.map { extractAddressOnly(it).lowercase(Locale.US) }.toMutableSet()
    val out = existing.toMutableList()
    for (raw in incoming) {
        val clean = raw.trim()
        if (clean.isEmpty()) continue
        val key = extractAddressOnly(clean).lowercase(Locale.US)
        if (seen.add(key)) out += clean
    }
    return out
}

private fun extractCommittedTokens(input: String): Pair<List<String>, String> {
    // Commit immediately on comma, semicolon, newline, or trailing space after a valid email.
    if (input.any { it == ',' || it == ';' || it == '\n' }) {
        val parts = input.split(',', ';', '\n')
        val committed = parts.dropLast(1).map { it.trim() }.filter { it.isNotEmpty() }
        val remainder = parts.last().trimStart()
        return committed to remainder
    }
    if (input.endsWith(' ') && isPlausibleEmail(input.trim())) {
        return listOf(input.trim()) to ""
    }
    return emptyList<String>() to input
}

private fun extractAddressOnly(token: String): String {
    val lt = token.indexOf('<')
    val gt = token.indexOf('>', startIndex = if (lt >= 0) lt else 0)
    return if (lt >= 0 && gt > lt) token.substring(lt + 1, gt).trim() else token.trim()
}

private fun extractDisplayName(token: String): String? {
    val lt = token.indexOf('<')
    if (lt <= 0) return null
    return token.substring(0, lt).trim().trim('"').takeIf { it.isNotBlank() }
}

private fun isPlausibleEmail(email: String): Boolean {
    val at = email.indexOf('@')
    if (at <= 0 || at == email.lastIndex) return false
    val domain = email.substring(at + 1)
    return domain.contains('.') && !domain.startsWith('.') && !domain.endsWith('.') && !email.contains(' ')
}
