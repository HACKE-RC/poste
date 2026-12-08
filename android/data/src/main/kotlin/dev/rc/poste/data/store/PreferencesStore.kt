package dev.rc.poste.data.store

import android.content.Context
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.intPreferencesKey
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import dev.rc.poste.core.model.AppPreferences
import dev.rc.poste.core.model.ReaderMode
import dev.rc.poste.core.model.RemoteImagePolicy
import dev.rc.poste.core.model.SwipeAction
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.map

private val Context.postePrefs by preferencesDataStore(name = "poste_prefs")

class PreferencesStore(context: Context) {
    private val dataStore = context.applicationContext.postePrefs

    val preferences: Flow<AppPreferences> = dataStore.data.map { p ->
        AppPreferences(
            paletteId = p[PALETTE] ?: "catppuccin-mocha",
            compactRows = p[COMPACT_ROWS] ?: false,
            showUnreadCounts = p[SHOW_UNREAD_COUNTS] ?: false,
            hideEmailAddresses = p[HIDE_EMAIL_ADDRESSES] ?: false,
            markReadOnOpen = p[MARK_READ_ON_OPEN] ?: true,
            collapseQuotedHistory = p[COLLAPSE_QUOTES] ?: true,
            defaultReaderMode = p[READER_MODE_V2]?.let { runCatching { ReaderMode.valueOf(it) }.getOrNull() } ?: ReaderMode.OriginalHtml,
            remoteImagePolicy = p[REMOTE_IMAGES_V2]?.let { runCatching { RemoteImagePolicy.valueOf(it) }.getOrNull() } ?: RemoteImagePolicy.Always,
            undoSendSeconds = p[UNDO_SEND_SECONDS] ?: 10,
            swipeRightAction = p[SWIPE_RIGHT]?.let { runCatching { SwipeAction.valueOf(it) }.getOrNull() } ?: SwipeAction.Archive,
            swipeLeftAction = p[SWIPE_LEFT]?.let { runCatching { SwipeAction.valueOf(it) }.getOrNull() } ?: SwipeAction.ToggleRead,
            backgroundSyncMinutes = p[SYNC_MINUTES] ?: 15,
            notificationsEnabled = p[NOTIFICATIONS] ?: true,
            notificationPrivacy = p[NOTIFICATION_PRIVACY] ?: false,
            activeAccountId = p[ACTIVE_ACCOUNT] ?: "demo",
        )
    }

    suspend fun update(transform: (AppPreferences) -> AppPreferences) {
        dataStore.edit { p ->
            val current = AppPreferences(
                paletteId = p[PALETTE] ?: "catppuccin-mocha",
                compactRows = p[COMPACT_ROWS] ?: false,
                showUnreadCounts = p[SHOW_UNREAD_COUNTS] ?: false,
                hideEmailAddresses = p[HIDE_EMAIL_ADDRESSES] ?: false,
                markReadOnOpen = p[MARK_READ_ON_OPEN] ?: true,
                collapseQuotedHistory = p[COLLAPSE_QUOTES] ?: true,
                defaultReaderMode = p[READER_MODE_V2]?.let { runCatching { ReaderMode.valueOf(it) }.getOrNull() } ?: ReaderMode.OriginalHtml,
                remoteImagePolicy = p[REMOTE_IMAGES_V2]?.let { runCatching { RemoteImagePolicy.valueOf(it) }.getOrNull() } ?: RemoteImagePolicy.Always,
                undoSendSeconds = p[UNDO_SEND_SECONDS] ?: 10,
                swipeRightAction = p[SWIPE_RIGHT]?.let { runCatching { SwipeAction.valueOf(it) }.getOrNull() } ?: SwipeAction.Archive,
                swipeLeftAction = p[SWIPE_LEFT]?.let { runCatching { SwipeAction.valueOf(it) }.getOrNull() } ?: SwipeAction.ToggleRead,
                backgroundSyncMinutes = p[SYNC_MINUTES] ?: 15,
                notificationsEnabled = p[NOTIFICATIONS] ?: true,
                notificationPrivacy = p[NOTIFICATION_PRIVACY] ?: false,
                activeAccountId = p[ACTIVE_ACCOUNT] ?: "demo",
            )
            val next = transform(current)
            p[PALETTE] = next.paletteId
            p[COMPACT_ROWS] = next.compactRows
            p[SHOW_UNREAD_COUNTS] = next.showUnreadCounts
            p[HIDE_EMAIL_ADDRESSES] = next.hideEmailAddresses
            p[MARK_READ_ON_OPEN] = next.markReadOnOpen
            p[COLLAPSE_QUOTES] = next.collapseQuotedHistory
            p[READER_MODE_V2] = next.defaultReaderMode.name
            p[REMOTE_IMAGES_V2] = next.remoteImagePolicy.name
            p[UNDO_SEND_SECONDS] = next.undoSendSeconds.coerceIn(0, 30)
            p[SWIPE_RIGHT] = next.swipeRightAction.name
            p[SWIPE_LEFT] = next.swipeLeftAction.name
            p[SYNC_MINUTES] = next.backgroundSyncMinutes
            p[NOTIFICATIONS] = next.notificationsEnabled
            p[NOTIFICATION_PRIVACY] = next.notificationPrivacy
            p[ACTIVE_ACCOUNT] = next.activeAccountId
        }
    }

    companion object {
        private val PALETTE: Preferences.Key<String> = stringPreferencesKey("palette_id")
        private val COMPACT_ROWS = booleanPreferencesKey("compact_rows")
        private val SHOW_UNREAD_COUNTS = booleanPreferencesKey("show_unread_counts")
        private val HIDE_EMAIL_ADDRESSES = booleanPreferencesKey("hide_email_addresses")
        private val MARK_READ_ON_OPEN = booleanPreferencesKey("mark_read_on_open")
        private val COLLAPSE_QUOTES = booleanPreferencesKey("collapse_quotes")
        private val READER_MODE_V2 = stringPreferencesKey("reader_mode_v2")
        private val REMOTE_IMAGES_V2 = stringPreferencesKey("remote_images_v2")
        private val UNDO_SEND_SECONDS = intPreferencesKey("undo_send_seconds")
        private val SWIPE_RIGHT = stringPreferencesKey("swipe_right")
        private val SWIPE_LEFT = stringPreferencesKey("swipe_left")
        private val SYNC_MINUTES = intPreferencesKey("sync_minutes")
        private val NOTIFICATIONS = booleanPreferencesKey("notifications")
        private val NOTIFICATION_PRIVACY = booleanPreferencesKey("notification_privacy")
        private val ACTIVE_ACCOUNT = stringPreferencesKey("active_account_id")
    }
}
