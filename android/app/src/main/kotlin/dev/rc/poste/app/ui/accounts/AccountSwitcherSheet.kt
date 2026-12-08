package dev.rc.poste.app.ui.accounts

import android.Manifest
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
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
import dev.rc.poste.core.model.ProviderId
import dev.rc.poste.data.MailRepository
import dev.rc.poste.design.CheckBadge
import dev.rc.poste.design.Group
import dev.rc.poste.design.ListRow
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PosteIcons
import dev.rc.poste.design.PosteSheet
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.RowDivider
import dev.rc.poste.design.SenderAvatar
import dev.rc.poste.design.Space

@Composable
fun AccountSwitcherSheet(
    accounts: List<AccountIdentity>,
    activeAccountId: String,
    hideAddresses: Boolean,
    showUnreadCounts: Boolean,
    unreadByAccount: Map<String, Int>,
    onSelectAccount: (String) -> Unit,
    onAddAccount: () -> Unit,
    onOpenSettings: () -> Unit,
    onDismiss: () -> Unit,
    hasContactsPermission: () -> Boolean = { true },
    onContactsPermissionChanged: () -> Unit = {},
    onSetAccountAvatar: (String, ByteArray) -> Unit = { _, _ -> },
    isGoogleOAuthAccount: (String) -> Boolean = { false },
    onUpgradeGoogleOAuth: (String) -> Unit = {},
) {
    val colors = Poste.colors
    val type = Poste.type
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var contactsSynced by remember { mutableStateOf(hasContactsPermission()) }

    val activeLiveAccount = remember(accounts, activeAccountId) {
        accounts.firstOrNull { it.id == activeAccountId && it.provider != ProviderId.Demo }
            ?: accounts.firstOrNull { it.provider != ProviderId.Demo }
    }

    val contactsPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        contactsSynced = granted || hasContactsPermission()
        if (contactsSynced) {
            onContactsPermissionChanged()
        }
    }

    val photoPickerLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        val email = activeLiveAccount?.email ?: return@rememberLauncherForActivityResult
        if (uri != null) {
            scope.launch {
                val bytes = withContext(Dispatchers.IO) {
                    runCatching { context.contentResolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull()
                }
                if (bytes != null && bytes.isNotEmpty()) {
                    onSetAccountAvatar(email, bytes)
                }
            }
        }
    }

    PosteSheet(onDismiss = onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState())) {
            PosteText("Accounts", type.title, Modifier.semantics { heading() })
            Spacer(Modifier.height(Space.s16))

            Group {
                if (accounts.size > 1) {
                    val unifiedSelected = activeAccountId == MailRepository.UNIFIED_ACCOUNT_ID
                    val totalUnread = unreadByAccount.values.sum()
                    AccountRow(
                        title = "All accounts",
                        subtitle = "${accounts.size} mailboxes · Unified inbox",
                        initials = "ALL",
                        seed = "all",
                        selected = unifiedSelected,
                        unread = if (showUnreadCounts && totalUnread > 0) totalUnread else null,
                        onClick = {
                            onDismiss()
                            onSelectAccount(MailRepository.UNIFIED_ACCOUNT_ID)
                        },
                    )
                    RowDivider(inset = 68.dp)
                }
                accounts.forEachIndexed { idx, acc ->
                    if (idx > 0) RowDivider(inset = 68.dp)
                    val shownEmail = if (hideAddresses) MailFormat.maskAddress(acc.email) else acc.email
                    val unread = unreadByAccount[acc.id] ?: 0
                    val providerTag = if (acc.provider == ProviderId.Gmail && isGoogleOAuthAccount(acc.id)) {
                        "Google OAuth"
                    } else {
                        acc.provider.displayName
                    }
                    AccountRow(
                        title = acc.displayName.ifBlank { shownEmail },
                        subtitle = if (acc.displayName.isNotBlank()) "$shownEmail · $providerTag" else providerTag,
                        initials = MailFormat.initials(acc.displayName, acc.email),
                        seed = acc.email,
                        selected = acc.id == activeAccountId,
                        unread = if (showUnreadCounts && unread > 0) unread else null,
                        onClick = {
                            onDismiss()
                            onSelectAccount(acc.id)
                        },
                    )
                }
            }

            if (activeLiveAccount != null) {
                Spacer(Modifier.height(Space.s12))
                Group {
                    val needsGoogleOAuth = activeLiveAccount.provider == ProviderId.Gmail && !isGoogleOAuthAccount(activeLiveAccount.id)
                    if (needsGoogleOAuth) {
                        ListRow(
                            label = "Sign in with Google OAuth",
                            supporting = "Upgrade to XOAUTH2 & load your Google profile picture",
                            leading = PosteIcons.Shield,
                            leadingTint = colors.accentText,
                            onClick = {
                                onDismiss()
                                onUpgradeGoogleOAuth(activeLiveAccount.email)
                            },
                        )
                        RowDivider(inset = 52.dp)
                    }
                    if (!contactsSynced) {
                        ListRow(
                            label = "Sync Google & contact photos",
                            supporting = "Load your Google profile photo and contact avatars",
                            leading = PosteIcons.Person,
                            leadingTint = colors.accentText,
                            onClick = { contactsPermissionLauncher.launch(Manifest.permission.READ_CONTACTS) },
                        )
                        RowDivider(inset = 52.dp)
                    }
                    ListRow(
                        label = "Set account photo",
                        supporting = "Pick a profile picture for ${activeLiveAccount.displayName.ifBlank { activeLiveAccount.email }}",
                        leading = PosteIcons.Image,
                        leadingTint = colors.accentText,
                        onClick = {
                            photoPickerLauncher.launch(
                                PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                            )
                        },
                    )
                }
            }

            Spacer(Modifier.height(Space.s12))
            Group {
                ListRow(
                    label = "Add account",
                    supporting = "Gmail, Outlook, iCloud, Fastmail, Yahoo or IMAP",
                    leading = PosteIcons.Plus,
                    leadingTint = colors.accentText,
                    onClick = {
                        onDismiss()
                        onAddAccount()
                    },
                )
                RowDivider(inset = 52.dp)
                ListRow(
                    label = "Settings",
                    leading = PosteIcons.Settings,
                    onClick = {
                        onDismiss()
                        onOpenSettings()
                    },
                )
            }
        }
    }
}

@Composable
private fun AccountRow(
    title: String,
    subtitle: String,
    initials: String,
    seed: String,
    selected: Boolean,
    unread: Int?,
    onClick: () -> Unit,
) {
    val colors = Poste.colors
    val type = Poste.type
    Row(
        Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 64.dp)
            .clickable(role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = Space.s16, vertical = Space.s12),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (seed.contains('@')) {
            PosteSenderAvatar(name = title, address = seed, size = 40.dp)
        } else {
            SenderAvatar(initials = initials, seed = seed, size = 40.dp)
        }
        Spacer(Modifier.width(Space.s12))
        Column(Modifier.weight(1f)) {
            PosteText(title, type.bodyStrong, maxLines = 1)
            PosteText(subtitle, type.caption, Modifier.padding(top = 2.dp), colors.textSecondary, maxLines = 1)
        }
        if (unread != null) {
            PosteText(
                unread.toString(),
                type.labelStrong,
                Modifier.padding(end = Space.s12),
                colors.accentText,
                maxLines = 1,
            )
        }
        if (selected) {
            CheckBadge(size = 20.dp)
        }
    }
}
