package dev.rc.poste.app.ui.settings

import android.Manifest
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import dev.rc.poste.app.ui.common.PosteSenderAvatar
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.core.model.AccountIdentity
import dev.rc.poste.core.model.AppPreferences
import dev.rc.poste.core.model.ReaderMode
import dev.rc.poste.core.model.RemoteImagePolicy
import dev.rc.poste.core.model.SwipeAction
import dev.rc.poste.design.CheckBadge
import dev.rc.poste.design.ConfirmDeleteSheet
import dev.rc.poste.design.Group
import dev.rc.poste.design.GroupHeader
import dev.rc.poste.design.Labelled
import dev.rc.poste.design.ListRow
import dev.rc.poste.design.NavigationBarSpacer
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PosteIcon
import dev.rc.poste.design.PosteIcons
import dev.rc.poste.design.PostePalette
import dev.rc.poste.design.PosteSheet
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.PosteTextField
import dev.rc.poste.design.PrimaryButton
import dev.rc.poste.design.RowDivider
import dev.rc.poste.design.SecondaryButton
import dev.rc.poste.design.Space
import dev.rc.poste.design.Stepper
import dev.rc.poste.design.SwitchRow
import dev.rc.poste.design.TopBar

class SettingsActions(
    val onBack: () -> Unit,
    val onAddAccount: () -> Unit,
    val onUpdateAccount: (AccountIdentity) -> Unit,
    val onRemoveAccount: (String) -> Unit,
    val onUpdatePreferences: ((AppPreferences) -> AppPreferences) -> Unit,
    val onClearCache: () -> Unit,
    val hasContactsPermission: () -> Boolean = { false },
    val onContactsPermissionChanged: () -> Unit = {},
    val hasCustomAvatar: (String) -> Boolean = { false },
    val onSetAccountAvatar: (String, ByteArray) -> Unit = { _, _ -> },
    val onClearAccountAvatar: (String) -> Unit = {},
)

@Composable
fun SettingsScreen(
    preferences: AppPreferences,
    accounts: List<AccountIdentity>,
    versionName: String,
    actions: SettingsActions,
) {
    val colors = Poste.colors
    val type = Poste.type

    var editingAccount by remember { mutableStateOf<AccountIdentity?>(null) }
    var removingAccount by remember { mutableStateOf<AccountIdentity?>(null) }
    var pickingReaderMode by remember { mutableStateOf(false) }
    var pickingRemoteImages by remember { mutableStateOf(false) }
    var pickingSwipeRight by remember { mutableStateOf(false) }
    var pickingSwipeLeft by remember { mutableStateOf(false) }
    var pickingSyncInterval by remember { mutableStateOf(false) }
    var confirmClearCache by remember { mutableStateOf(false) }
    var showLicenses by remember { mutableStateOf(false) }
    var contactsSynced by remember { mutableStateOf(actions.hasContactsPermission()) }
    val contactsPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        contactsSynced = granted || actions.hasContactsPermission()
        if (granted) actions.onContactsPermissionChanged()
    }

    Column(Modifier.fillMaxSize().background(colors.canvas)) {
        TopBar(actions.onBack, title = "Settings")

        LazyColumn(
            Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = Space.screen),
        ) {
            item(key = "appearance-hdr") { GroupHeader("Appearance") }
            item(key = "theme-picker") {
                ThemePicker(
                    selected = PostePalette.of(preferences.paletteId),
                    onSelect = { palette -> actions.onUpdatePreferences { it.copy(paletteId = palette.id) } },
                )
                Spacer(Modifier.height(Space.s12))
                Group {
                    SwitchRow(
                        label = "Compact rows",
                        supporting = "Hide message snippets to fit more mail on screen",
                        checked = preferences.compactRows,
                        onToggle = { actions.onUpdatePreferences { it.copy(compactRows = !it.compactRows) } },
                    )
                    RowDivider()
                    SwitchRow(
                        label = "Show unread counts",
                        supporting = "Display numeric totals beside mailboxes and accounts",
                        checked = preferences.showUnreadCounts,
                        onToggle = { actions.onUpdatePreferences { it.copy(showUnreadCounts = !it.showUnreadCounts) } },
                    )
                    RowDivider()
                    SwitchRow(
                        label = "Hide email addresses",
                        supporting = "Mask addresses for screen sharing and hide external graphics",
                        checked = preferences.hideEmailAddresses,
                        onToggle = { actions.onUpdatePreferences { it.copy(hideEmailAddresses = !it.hideEmailAddresses) } },
                    )
                }
            }

            item(key = "accounts-hdr") { GroupHeader("Accounts") }
            item(key = "accounts-grp") {
                Group {
                    accounts.forEachIndexed { idx, acc ->
                        if (idx > 0) RowDivider(inset = 64.dp)
                        val shown = if (preferences.hideEmailAddresses) MailFormat.maskAddress(acc.email) else acc.email
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .defaultMinSize(minHeight = 64.dp)
                                .clickable(role = Role.Button) { editingAccount = acc }
                                .padding(horizontal = Space.s16, vertical = Space.s12),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            PosteSenderAvatar(
                                name = acc.displayName,
                                address = acc.email,
                                size = 36.dp,
                            )
                            Spacer(Modifier.width(Space.s12))
                            Column(Modifier.weight(1f)) {
                                PosteText(acc.displayName.ifBlank { shown }, type.bodyStrong, maxLines = 1)
                                PosteText(
                                    "${acc.provider.displayName} · $shown",
                                    type.caption,
                                    Modifier.padding(top = 2.dp),
                                    colors.textSecondary,
                                    maxLines = 1,
                                )
                            }
                            if (acc.isDefault) {
                                PosteText(
                                    "Default",
                                    type.labelStrong,
                                    Modifier.padding(end = Space.s8),
                                    colors.accentText,
                                    maxLines = 1,
                                )
                            }
                            PosteIcon(PosteIcons.ChevronRight, null, tint = colors.textTertiary, size = 18.dp)
                        }
                    }
                    if (accounts.isNotEmpty()) RowDivider(inset = 64.dp)
                    ListRow(
                        label = "Add account",
                        leading = PosteIcons.Plus,
                        leadingTint = colors.accentText,
                        onClick = actions.onAddAccount,
                    )
                }
            }

            item(key = "reading-hdr") { GroupHeader("Reading") }
            item(key = "reading-grp") {
                Group {
                    ListRow(
                        label = "Default reader",
                        value = preferences.defaultReaderMode.label,
                        onClick = { pickingReaderMode = true },
                    )
                    RowDivider()
                    ListRow(
                        label = "Remote images",
                        value = preferences.remoteImagePolicy.label,
                        onClick = { pickingRemoteImages = true },
                    )
                    RowDivider()
                    ListRow(
                        label = "Google & contact photos",
                        supporting = "Show your Gmail profile photo and synced Google Contacts avatars",
                        value = if (contactsSynced) "On" else "Allow",
                        valueColor = if (contactsSynced) colors.accentText else colors.textSecondary,
                        chevron = !contactsSynced,
                        onClick = if (contactsSynced) null else ({
                            contactsPermissionLauncher.launch(Manifest.permission.READ_CONTACTS)
                        }),
                    )
                    RowDivider()
                    SwitchRow(
                        label = "Mark read on open",
                        checked = preferences.markReadOnOpen,
                        onToggle = { actions.onUpdatePreferences { it.copy(markReadOnOpen = !it.markReadOnOpen) } },
                    )
                    RowDivider()
                    SwitchRow(
                        label = "Collapse quoted history",
                        supporting = "Fold previous reply chains behind a quiet toggle",
                        checked = preferences.collapseQuotedHistory,
                        onToggle = { actions.onUpdatePreferences { it.copy(collapseQuotedHistory = !it.collapseQuotedHistory) } },
                    )
                }
            }

            item(key = "composing-hdr") { GroupHeader("Composing") }
            item(key = "composing-grp") {
                Group {
                    Column(Modifier.padding(horizontal = Space.s20, vertical = Space.s16)) {
                        PosteText("Undo-send delay", type.body)
                        Spacer(Modifier.height(Space.s12))
                        Stepper(
                            value = preferences.undoSendSeconds,
                            onValueChange = { v -> actions.onUpdatePreferences { it.copy(undoSendSeconds = v) } },
                            range = 0..30,
                            step = 5,
                            label = "undo send delay",
                            format = { if (it == 0) "Off" else "$it seconds" },
                            modifier = Modifier.fillMaxWidth(),
                        )
                        Spacer(Modifier.height(Space.s8))
                        PosteText(
                            "Gives you time to cancel a send before Poste transmits it.",
                            type.caption,
                            color = colors.textSecondary,
                        )
                    }
                }
            }

            item(key = "swipes-hdr") { GroupHeader("Swipe gestures") }
            item(key = "swipes-grp") {
                Group {
                    ListRow("Swipe right", value = preferences.swipeRightAction.label, onClick = { pickingSwipeRight = true })
                    RowDivider()
                    ListRow("Swipe left", value = preferences.swipeLeftAction.label, onClick = { pickingSwipeLeft = true })
                }
            }

            item(key = "sync-hdr") { GroupHeader("Sync & storage") }
            item(key = "sync-grp") {
                Group {
                    ListRow(
                        label = "Background refresh",
                        value = syncLabel(preferences.backgroundSyncMinutes),
                        leading = PosteIcons.Refresh,
                        onClick = { pickingSyncInterval = true },
                    )
                    RowDivider()
                    SwitchRow(
                        label = "Notifications",
                        checked = preferences.notificationsEnabled,
                        onToggle = { actions.onUpdatePreferences { it.copy(notificationsEnabled = !it.notificationsEnabled) } },
                    )
                    RowDivider()
                    SwitchRow(
                        label = "Private notifications",
                        supporting = "Hide sender and subject on the lock screen",
                        checked = preferences.notificationPrivacy,
                        onToggle = { actions.onUpdatePreferences { it.copy(notificationPrivacy = !it.notificationPrivacy) } },
                    )
                    RowDivider()
                    ListRow(
                        label = "Clear local body cache",
                        supporting = "Cached bodies and attachments will re-download on open",
                        onClick = { confirmClearCache = true },
                    )
                }
            }

            item(key = "about-hdr") { GroupHeader("About") }
            item(key = "about-grp") {
                Group {
                    ListRow("Version", value = versionName, chevron = false)
                    RowDivider()
                    ListRow("Open-source licenses", onClick = { showLicenses = true })
                }
                Spacer(Modifier.height(Space.s16))
                PosteText(
                    "Poste connects directly to your mail servers over TLS. No proxy, telemetry or analytics.",
                    type.caption,
                    Modifier.padding(horizontal = Space.s20),
                    colors.textSecondary,
                )
                NavigationBarSpacer(Space.s32)
            }
        }
    }

    if (pickingReaderMode) {
        OptionSheet(
            title = "Default reader",
            options = ReaderMode.entries.map { it to it.label },
            selected = preferences.defaultReaderMode,
            onSelect = { mode ->
                pickingReaderMode = false
                actions.onUpdatePreferences { it.copy(defaultReaderMode = mode) }
            },
            onDismiss = { pickingReaderMode = false },
        )
    }

    if (pickingRemoteImages) {
        OptionSheet(
            title = "Remote images",
            options = RemoteImagePolicy.entries.map { it to it.label },
            selected = preferences.remoteImagePolicy,
            onSelect = { policy ->
                pickingRemoteImages = false
                actions.onUpdatePreferences { it.copy(remoteImagePolicy = policy) }
            },
            onDismiss = { pickingRemoteImages = false },
        )
    }

    if (pickingSwipeRight) {
        OptionSheet(
            title = "Swipe right",
            options = SwipeAction.entries.map { it to it.label },
            selected = preferences.swipeRightAction,
            onSelect = { action ->
                pickingSwipeRight = false
                actions.onUpdatePreferences { it.copy(swipeRightAction = action) }
            },
            onDismiss = { pickingSwipeRight = false },
        )
    }

    if (pickingSwipeLeft) {
        OptionSheet(
            title = "Swipe left",
            options = SwipeAction.entries.map { it to it.label },
            selected = preferences.swipeLeftAction,
            onSelect = { action ->
                pickingSwipeLeft = false
                actions.onUpdatePreferences { it.copy(swipeLeftAction = action) }
            },
            onDismiss = { pickingSwipeLeft = false },
        )
    }

    if (pickingSyncInterval) {
        val intervals = listOf(0, 15, 30, 60)
        OptionSheet(
            title = "Background refresh",
            options = intervals.map { it to syncLabel(it) },
            selected = preferences.backgroundSyncMinutes,
            onSelect = { min ->
                pickingSyncInterval = false
                actions.onUpdatePreferences { it.copy(backgroundSyncMinutes = min) }
            },
            onDismiss = { pickingSyncInterval = false },
        )
    }

    editingAccount?.let { acc ->
        AccountEditSheet(
            account = acc,
            hasCustomAvatar = actions.hasCustomAvatar(acc.email),
            onSetAvatar = { bytes -> actions.onSetAccountAvatar(acc.email, bytes) },
            onClearAvatar = { actions.onClearAccountAvatar(acc.email) },
            onSave = { updated ->
                editingAccount = null
                actions.onUpdateAccount(updated)
            },
            onRequestRemove = {
                editingAccount = null
                removingAccount = acc
            },
            onDismiss = { editingAccount = null },
        )
    }

    removingAccount?.let { acc ->
        ConfirmDeleteSheet(
            title = "Remove ${acc.label}?",
            body = "Removes credentials and cached mail for this account from this device. Mail on the server stays untouched.",
            actionLabel = "Remove",
            onConfirm = {
                removingAccount = null
                actions.onRemoveAccount(acc.id)
            },
            onDismiss = { removingAccount = null },
        )
    }

    if (confirmClearCache) {
        ConfirmDeleteSheet(
            title = "Clear local cache?",
            body = "Cached message bodies and downloaded attachments will be removed until opened again.",
            actionLabel = "Clear",
            onConfirm = {
                confirmClearCache = false
                actions.onClearCache()
            },
            onDismiss = { confirmClearCache = false },
        )
    }

    if (showLicenses) {
        PosteSheet(onDismiss = { showLicenses = false }) {
            PosteText("Licenses & credits", type.title, Modifier.semantics { heading() })
            Spacer(Modifier.height(Space.s16))
            Group {
                ListRow("Google Sans Flex", supporting = "SIL Open Font License 1.1", chevron = false)
                RowDivider()
                ListRow("Color palettes", supporting = "Catppuccin Mocha · Tokyo Night · Dracula · Poste", chevron = false)
                RowDivider()
                ListRow("AndroidX & Jetpack Compose", supporting = "Apache License 2.0", chevron = false)
                RowDivider()
                ListRow("OkHttp & kotlinx.serialization", supporting = "Apache License 2.0", chevron = false)
            }
        }
    }
}

@Composable
private fun <T> OptionSheet(
    title: String,
    options: List<Pair<T, String>>,
    selected: T,
    onSelect: (T) -> Unit,
    onDismiss: () -> Unit,
) {
    PosteSheet(onDismiss) {
        PosteText(title, Poste.type.title, Modifier.semantics { heading() })
        Spacer(Modifier.height(Space.s16))
        Group {
            options.forEachIndexed { idx, (value, label) ->
                if (idx > 0) RowDivider()
                ListRow(
                    label = label,
                    chevron = false,
                    onClick = { onSelect(value) },
                    trailing = if (value == selected) {
                        { CheckBadge(size = 20.dp) }
                    } else null,
                )
            }
        }
    }
}

@Composable
private fun AccountEditSheet(
    account: AccountIdentity,
    hasCustomAvatar: Boolean,
    onSetAvatar: (ByteArray) -> Unit,
    onClearAvatar: () -> Unit,
    onSave: (AccountIdentity) -> Unit,
    onRequestRemove: () -> Unit,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    var name by remember(account.id) { mutableStateOf(account.displayName) }
    var signature by remember(account.id) { mutableStateOf(account.signature) }
    var isDefault by remember(account.id) { mutableStateOf(account.isDefault) }
    var customPhotoSet by remember(account.id, hasCustomAvatar) { mutableStateOf(hasCustomAvatar) }
    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        if (uri != null) {
            val bytes = runCatching { context.contentResolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull()
            if (bytes != null && bytes.isNotEmpty()) {
                onSetAvatar(bytes)
                customPhotoSet = true
            }
        }
    }

    PosteSheet(onDismiss) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            PosteSenderAvatar(name = account.displayName, address = account.email, size = 44.dp)
            Spacer(Modifier.width(Space.s12))
            Column(Modifier.weight(1f)) {
                PosteText(account.email, Poste.type.title, Modifier.semantics { heading() }, maxLines = 1)
                PosteText(account.provider.displayName, Poste.type.label, color = Poste.colors.textSecondary)
            }
        }
        Spacer(Modifier.height(Space.s20))
        Group {
            ListRow(
                label = "Profile photo",
                value = if (customPhotoSet) "Change" else "Choose",
                valueColor = Poste.colors.accentText,
                onClick = {
                    photoPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                },
            )
            if (customPhotoSet) {
                RowDivider()
                ListRow(
                    label = "Remove custom photo",
                    chevron = false,
                    onClick = {
                        onClearAvatar()
                        customPhotoSet = false
                    },
                )
            }
        }
        Spacer(Modifier.height(Space.s16))
        Labelled("Display name") {
            PosteTextField(name, { name = it }, placeholder = "Your name")
        }
        Spacer(Modifier.height(Space.s16))
        Labelled("Signature") {
            PosteTextField(signature, { signature = it }, placeholder = "Optional signature", singleLine = false, minLines = 2)
        }
        Spacer(Modifier.height(Space.s16))
        Group {
            SwitchRow("Default sender", checked = isDefault, onToggle = { isDefault = !isDefault })
        }
        Spacer(Modifier.height(Space.s24))
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s8, Alignment.End)) {
            SecondaryButton("Remove", onRequestRemove, textColor = Poste.colors.danger)
            PrimaryButton("Save", { onSave(account.copy(displayName = name.trim(), signature = signature.trim(), isDefault = isDefault)) })
        }
    }
}

private fun syncLabel(minutes: Int): String = when (minutes) {
    0 -> "Manual only"
    60 -> "Every hour"
    else -> "Every $minutes min"
}
