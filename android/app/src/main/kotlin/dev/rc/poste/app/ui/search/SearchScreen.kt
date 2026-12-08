package dev.rc.poste.app.ui.search

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import dev.rc.poste.app.ui.common.PosteSenderAvatar
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.model.MessageSummary
import dev.rc.poste.core.search.SearchEngine
import dev.rc.poste.core.search.SearchHit
import dev.rc.poste.data.db.RecentSearchEntity
import dev.rc.poste.design.Group
import dev.rc.poste.design.GroupHeader
import dev.rc.poste.design.Motion
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PosteAnnotatedText
import dev.rc.poste.design.PosteIcon
import dev.rc.poste.design.PosteIcons
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.RowDivider
import dev.rc.poste.design.Shapes
import dev.rc.poste.design.Space
import dev.rc.poste.design.TopBarButton
import dev.rc.poste.design.TopBarEdge
import dev.rc.poste.design.TopBarHeight
import dev.rc.poste.design.animateColor

@Composable
fun SearchScreen(
    folderName: String,
    hideAddresses: Boolean,
    recentSearches: List<RecentSearchEntity>,
    onSearch: suspend (query: String, allFolders: Boolean) -> List<SearchHit>,
    onRecordSearch: (query: String, saved: Boolean) -> Unit,
    onRemoveRecent: (String) -> Unit,
    onOpenMessage: (MessageSummary) -> Unit,
    onBack: () -> Unit,
    initialQuery: String = "",
    nowMs: Long = System.currentTimeMillis(),
) {
    val colors = Poste.colors
    val type = Poste.type
    val focusRequester = remember { FocusRequester() }

    var queryField by rememberSaveable(initialQuery, stateSaver = TextFieldValue.Saver) {
        mutableStateOf(TextFieldValue(initialQuery, selection = TextRange(initialQuery.length)))
    }
    val query = queryField.text
    fun setQueryAtEnd(text: String) {
        queryField = TextFieldValue(text, selection = TextRange(text.length))
    }
    var unreadOnly by rememberSaveable { mutableStateOf(false) }
    var starredOnly by rememberSaveable { mutableStateOf(false) }
    var hasAttachment by rememberSaveable { mutableStateOf(false) }
    var searchAllFolders by rememberSaveable { mutableStateOf(true) }
    var results by remember { mutableStateOf<List<SearchHit>>(emptyList()) }
    var searched by remember { mutableStateOf(false) }

    val effectiveQuery = remember(query, unreadOnly, starredOnly, hasAttachment) {
        buildList {
            if (query.isNotBlank()) add(query.trim())
            if (unreadOnly) add("is:unread")
            if (starredOnly) add("is:starred")
            if (hasAttachment) add("has:attachment")
        }.joinToString(" ")
    }
    val highlightTerms = remember(effectiveQuery) { SearchEngine.parse(effectiveQuery).highlightTerms }

    LaunchedEffect(initialQuery) {
        if (initialQuery.isBlank()) {
            runCatching { focusRequester.requestFocus() }
        }
    }

    // Live instant local search while typing — late completions cannot overwrite newer queries because LaunchedEffect cancels.
    LaunchedEffect(effectiveQuery, searchAllFolders) {
        if (effectiveQuery.isBlank()) {
            results = emptyList()
            searched = false
        } else {
            results = onSearch(effectiveQuery, searchAllFolders)
            searched = true
        }
    }

    Column(
        Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .navigationBarsPadding(),
    ) {
        // Top search bar row — locked to TopBarHeight (64dp) with a sleek 44dp search pill
        // matching the exact 44dp height of the Back disc beside it.
        Row(
            Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .height(TopBarHeight)
                .padding(horizontal = TopBarEdge),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TopBarButton(PosteIcons.Back, "Back", onBack)
            Spacer(Modifier.width(Space.s4))
            SearchInputPill(
                value = queryField,
                onValueChange = { queryField = it },
                onClear = { setQueryAtEnd("") },
                onSubmit = {
                    if (effectiveQuery.isNotBlank()) onRecordSearch(effectiveQuery, false)
                },
                modifier = Modifier.weight(1f).focusRequester(focusRequester),
            )
            Spacer(Modifier.width(Space.s4))
        }

        // Compact 34dp filter & scope chips — visibly lighter than the 44dp search pill above.
        LazyRow(
            modifier = Modifier.fillMaxWidth().padding(bottom = Space.s8),
            contentPadding = PaddingValues(horizontal = Space.trayMargin),
            horizontalArrangement = Arrangement.spacedBy(Space.s8),
        ) {
            item {
                SearchFilterChip(
                    text = if (searchAllFolders) "All mail" else folderName,
                    selected = !searchAllFolders,
                    onClick = { searchAllFolders = !searchAllFolders },
                    icon = PosteIcons.Folder,
                )
            }
            item {
                SearchFilterChip("Unread", unreadOnly, { unreadOnly = !unreadOnly })
            }
            item {
                SearchFilterChip("Starred", starredOnly, { starredOnly = !starredOnly })
            }
            item {
                SearchFilterChip("Has file", hasAttachment, { hasAttachment = !hasAttachment })
            }
        }

        LazyColumn(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentPadding = PaddingValues(bottom = Space.s32),
        ) {
            if (!searched) {
                if (recentSearches.isNotEmpty()) {
                    item(key = "recent-header") {
                        GroupHeader("Recent searches")
                    }
                    item(key = "recent-list") {
                        Group(Modifier.padding(horizontal = Space.trayMargin)) {
                            recentSearches.forEachIndexed { idx, entry ->
                                if (idx > 0) RowDivider(inset = 46.dp)
                                Row(
                                    Modifier
                                        .fillMaxWidth()
                                        .defaultMinSize(minHeight = 46.dp)
                                        .clickable(role = Role.Button) { setQueryAtEnd(entry.query) }
                                        .padding(start = Space.s16, end = Space.s8, top = 6.dp, bottom = 6.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    PosteIcon(
                                        if (entry.saved) PosteIcons.StarFilled else PosteIcons.Clock,
                                        null,
                                        tint = if (entry.saved) colors.star else colors.textSecondary,
                                        size = 16.dp,
                                    )
                                    Spacer(Modifier.width(Space.s12))
                                    PosteText(
                                        entry.query,
                                        type.body,
                                        Modifier.weight(1f),
                                        maxLines = 1,
                                    )
                                    Box(
                                        Modifier
                                            .size(34.dp)
                                            .clip(Shapes.pill)
                                            .clickable(role = Role.Button) { onRemoveRecent(entry.query) }
                                            .semantics { contentDescription = "Remove search" },
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        PosteIcon(PosteIcons.Close, null, tint = colors.textSecondary, size = 15.dp)
                                    }
                                }
                            }
                        }
                    }
                }
                item(key = "syntax-tips") {
                    GroupHeader("Search operators")
                    Group(Modifier.padding(horizontal = Space.trayMargin)) {
                        val tips = listOf(
                            Triple("from:", "from:", "Filter by sender"),
                            Triple("to:", "to:", "Filter by recipient"),
                            Triple("subject:", "subject:", "Match subject line"),
                            Triple("-word", "-", "Exclude a term"),
                        )
                        tips.forEachIndexed { idx, (label, insert, desc) ->
                            if (idx > 0) RowDivider()
                            Row(
                                Modifier
                                    .fillMaxWidth()
                                    .defaultMinSize(minHeight = 46.dp)
                                    .clickable(role = Role.Button) {
                                        val base = query.trimEnd()
                                        setQueryAtEnd(if (base.isBlank()) insert else "$base $insert")
                                        runCatching { focusRequester.requestFocus() }
                                    }
                                    .padding(horizontal = Space.s16, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Box(Modifier.width(76.dp), contentAlignment = Alignment.CenterStart) {
                                    Box(
                                        Modifier
                                            .clip(Shapes.small)
                                            .background(colors.surfaceHigh)
                                            .padding(horizontal = 8.dp, vertical = 3.dp),
                                    ) {
                                        PosteText(label, type.labelStrong, color = colors.accentText, maxLines = 1)
                                    }
                                }
                                Spacer(Modifier.width(Space.s12))
                                PosteText(desc, type.label, Modifier.weight(1f), colors.textSecondary, maxLines = 1)
                            }
                        }
                    }
                }
            } else {
                item(key = "result-status") {
                    val scopeLabel = if (searchAllFolders) "All mail" else folderName
                    val countWord = if (results.size == 1) "1 match" else "${results.size} matches"
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(horizontal = Space.s20, vertical = Space.s8),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        PosteText(
                            "$countWord in $scopeLabel · Cached mail",
                            type.caption,
                            Modifier.weight(1f),
                            colors.textSecondary,
                        )
                        if (effectiveQuery.isNotBlank() && results.isNotEmpty()) {
                            PosteText(
                                "Save",
                                type.labelStrong,
                                Modifier
                                    .clickable(role = Role.Button) { onRecordSearch(effectiveQuery, true) }
                                    .padding(horizontal = Space.s8, vertical = 4.dp),
                                colors.accentText,
                            )
                        }
                    }
                }

                if (results.isEmpty()) {
                    item(key = "no-results") {
                        Column(
                            Modifier
                                .fillMaxWidth()
                                .padding(horizontal = Space.s32, vertical = Space.s48),
                            horizontalAlignment = Alignment.CenterHorizontally,
                        ) {
                            PosteText("No matching mail", type.title)
                            Spacer(Modifier.height(Space.s8))
                            PosteText(
                                "Try a different keyword or broaden the scope to All mail.",
                                type.body,
                                color = colors.textSecondary,
                            )
                        }
                    }
                } else {
                    item(key = "results-group") {
                        Group(Modifier.padding(horizontal = Space.trayMargin)) {
                            results.forEachIndexed { idx, hit ->
                                key(hit.message.id) {
                                    if (idx > 0) RowDivider(inset = 68.dp)
                                    SearchResultRow(
                                        hit = hit,
                                        highlightTerms = highlightTerms,
                                        hideAddresses = hideAddresses,
                                        nowMs = nowMs,
                                        onClick = {
                                            onRecordSearch(effectiveQuery, false)
                                            onOpenMessage(hit.message)
                                        },
                                    )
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
private fun SearchResultRow(
    hit: SearchHit,
    highlightTerms: List<String>,
    hideAddresses: Boolean,
    nowMs: Long,
    onClick: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    val msg = hit.message
    val sender = if (msg.fromName.isNotBlank()) msg.fromName else if (hideAddresses) MailFormat.maskAddress(msg.fromAddress) else msg.fromAddress
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onClick)
            .padding(Space.s16),
        verticalAlignment = Alignment.Top,
    ) {
        PosteSenderAvatar(
            name = msg.fromName,
            address = msg.fromAddress,
            size = 40.dp,
        )
        Spacer(Modifier.width(Space.s12))
        Column(Modifier.weight(1f)) {
            val matchFg = colors.accentText
            val matchBg = colors.accentSelected.copy(alpha = 0.34f)
            Row(verticalAlignment = Alignment.CenterVertically) {
                PosteAnnotatedText(
                    highlightText(sender, highlightTerms, matchFg, matchBg),
                    if (msg.unread) type.bodyStrong else type.body,
                    Modifier.weight(1f),
                    color = if (msg.unread) colors.textPrimary else colors.textSecondary,
                    maxLines = 1,
                )
                PosteText(
                    MailFormat.listTime(msg.timestampMs, nowMs),
                    type.caption,
                    Modifier.padding(start = Space.s8),
                    colors.textSecondary,
                )
            }
            Spacer(Modifier.height(2.dp))
            PosteAnnotatedText(
                highlightText(msg.subject.ifBlank { "(No subject)" }, highlightTerms, matchFg, matchBg),
                type.bodyStrong,
                maxLines = 1,
            )
            val excerptLine = hit.excerpt ?: MailFormat.cleanSnippet(msg.snippet)
            if (excerptLine.isNotBlank()) {
                Spacer(Modifier.height(2.dp))
                val prefix = when (hit.excerptSource) {
                    "attachment" -> "Attachment: "
                    else -> ""
                }
                val masked = MailFormat.maskAddressesInText(prefix + excerptLine, hideAddresses)
                PosteAnnotatedText(
                    highlightText(masked, highlightTerms, matchFg, matchBg),
                    type.label,
                    color = colors.textSecondary,
                    maxLines = 1,
                )
            }
        }
    }
}

/** Compact 44dp search pill matching TopBarButton's exact disc height — balanced text-to-chrome ratio. */
@Composable
private fun SearchInputPill(
    value: TextFieldValue,
    onValueChange: (TextFieldValue) -> Unit,
    onClear: () -> Unit,
    onSubmit: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = Poste.colors
    val type = Poste.type
    val interaction = remember { MutableInteractionSource() }
    val focused by interaction.collectIsFocusedAsState()
    val fill = animateColor(if (focused) colors.surfaceHigh else colors.surfaceRaised)
    val stroke = animateColor(if (focused) colors.accent.copy(alpha = 0.45f) else colors.separator.copy(alpha = 0.7f))
    val hasText = value.text.isNotEmpty()

    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        modifier = modifier,
        textStyle = type.body.copy(color = colors.textPrimary),
        singleLine = true,
        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
        keyboardActions = KeyboardActions(onSearch = { onSubmit() }),
        interactionSource = interaction,
        cursorBrush = SolidColor(colors.accent),
        decorationBox = { inner ->
            Row(
                Modifier
                    .fillMaxWidth()
                    .height(44.dp)
                    .clip(Shapes.pill)
                    .background(fill)
                    .border(1.dp, stroke, Shapes.pill)
                    .padding(start = 14.dp, end = if (hasText) 5.dp else 14.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                PosteIcon(
                    PosteIcons.Search,
                    null,
                    tint = if (focused) colors.accentText else colors.textSecondary,
                    size = 17.dp,
                )
                Spacer(Modifier.width(10.dp))
                Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                    if (!hasText) {
                        PosteText("Search mail", type.body, color = colors.textSecondary, maxLines = 1)
                    }
                    inner()
                }
                if (hasText) {
                    Box(
                        Modifier
                            .size(34.dp)
                            .clip(Shapes.pill)
                            .clickable(role = Role.Button, onClick = onClear)
                            .semantics { contentDescription = "Clear query" },
                        contentAlignment = Alignment.Center,
                    ) {
                        PosteIcon(PosteIcons.Close, null, tint = colors.textSecondary, size = 16.dp)
                    }
                }
            }
        },
    )
}

/** Slim 34dp filter pill that reads as clearly secondary beneath the 44dp search input pill. */
@Composable
private fun SearchFilterChip(
    text: String,
    selected: Boolean,
    onClick: () -> Unit,
    icon: ImageVector? = null,
) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = animateColor(
        when {
            selected -> colors.accentSelected
            pressed -> colors.surfaceRaised
            else -> colors.surface
        },
    )
    val stroke = animateColor(
        if (selected) colors.accent.copy(alpha = 0.4f) else colors.separator.copy(alpha = 0.8f),
    )
    val ink = animateColor(if (selected) colors.accentScale[12] else colors.textSecondary)
    val leading = if (selected) PosteIcons.Check else icon
    Row(
        Modifier
            .height(34.dp)
            .clip(Shapes.pill)
            .background(bg)
            .border(1.dp, stroke, Shapes.pill)
            .selectable(selected, interaction, indication = null, role = Role.RadioButton, onClick = onClick)
            .semantics { stateDescription = if (selected) "Selected" else "Not selected" }
            .animateContentSize(Motion.orInstant(Poste.reducedMotion, Motion.move()))
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (leading != null) {
            PosteIcon(leading, null, tint = ink, size = 14.dp)
            Spacer(Modifier.width(6.dp))
        }
        PosteText(
            text,
            if (selected) Poste.type.labelStrong else Poste.type.label,
            color = ink,
            maxLines = 1,
        )
    }
}

private fun highlightText(
    text: String,
    terms: List<String>,
    highlightFg: Color,
    highlightBg: Color,
): AnnotatedString = buildAnnotatedString {
    append(text)
    if (terms.isEmpty()) return@buildAnnotatedString
    val lower = text.lowercase()
    for (term in terms) {
        val needle = term.lowercase()
        if (needle.isEmpty()) continue
        var start = 0
        while (start < lower.length) {
            val idx = lower.indexOf(needle, start)
            if (idx < 0) break
            addStyle(
                SpanStyle(
                    color = highlightFg,
                    background = highlightBg,
                    fontWeight = FontWeight(650),
                ),
                idx,
                idx + needle.length,
            )
            start = idx + needle.length
        }
    }
}
