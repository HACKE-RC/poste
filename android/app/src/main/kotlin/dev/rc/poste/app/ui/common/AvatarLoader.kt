package dev.rc.poste.app.ui.common

import android.graphics.BitmapFactory
import android.util.LruCache
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import dev.rc.poste.core.format.MailFormat
import dev.rc.poste.data.cache.ResolvedAvatar
import dev.rc.poste.design.SenderAvatar
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.util.ArrayDeque
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

data class DecodedAvatar(
    val bitmap: ImageBitmap,
    val hasTransparency: Boolean,
    val needsLightBacking: Boolean,
    val contentHash: Int = 0,
)

class SenderAvatarLoader(
    val enabled: Boolean = false,
    val revision: Int = 0,
    val peek: (String) -> ResolvedAvatar? = { null },
    val load: suspend (String) -> ResolvedAvatar? = { null },
) {
    private val decodedCache = LruCache<String, DecodedAvatar>(240)
    /** Compose snapshot map keyed by normalized email so all rows for a sender snap in on the exact same frame. */
    private val liveAvatars = mutableStateMapOf<String, DecodedAvatar>()
    private val keyOrder = ArrayDeque<String>()
    private val pendingLoads = ConcurrentHashMap.newKeySet<String>()

    /** Fine-grained Compose read for [normalizedEmail]; returns null synchronously on key miss (zero icon mixing). */
    fun observeDecoded(normalizedEmail: String): DecodedAvatar? {
        if (!enabled || normalizedEmail.isEmpty()) return null
        return liveAvatars[normalizedEmail]
    }

    /** Synchronous 0ms RAM peek (safe to call inside remember without mutating snapshot state). */
    fun peekDecodedSync(normalizedEmail: String): DecodedAvatar? {
        if (!enabled || normalizedEmail.isEmpty()) return null
        decodedCache.get(normalizedEmail)?.let { return it }
        val raw = peek(normalizedEmail) ?: return null
        return decodeAndCache(normalizedEmail, raw)
    }

    /**
     * Triggers deduplicated background load for [normalizedEmail] and publishes the decoded bitmap
     * to [liveAvatars] on Main so EVERY visible row for this sender updates simultaneously.
     */
    suspend fun loadAndPublish(normalizedEmail: String) {
        if (!enabled || normalizedEmail.isEmpty()) return
        if (liveAvatars.containsKey(normalizedEmail)) return
        decodedCache.get(normalizedEmail)?.let { cached ->
            publishOnMain(normalizedEmail, cached)
            return
        }
        if (!pendingLoads.add(normalizedEmail)) return
        try {
            val raw = load(normalizedEmail) ?: return
            publishResolved(normalizedEmail, raw)
        } finally {
            pendingLoads.remove(normalizedEmail)
        }
    }

    /** Decodes [resolved] once on Dispatchers.Default and publishes it to every observer of [email]. */
    suspend fun publishResolved(email: String, resolved: ResolvedAvatar) {
        if (!enabled) return
        val key = email.trim().lowercase(Locale.US)
        if (key.isEmpty()) return
        val hash = resolved.bytes.contentHashCode()
        val existing = decodedCache.get(key)
        val decoded = if (existing != null && existing.contentHash == hash) {
            existing
        } else {
            withContext(Dispatchers.Default) { decodeAndCache(key, resolved) } ?: return
        }
        publishOnMain(key, decoded)
    }

    private suspend fun publishOnMain(key: String, decoded: DecodedAvatar) {
        withContext(Dispatchers.Main.immediate) {
            if (liveAvatars[key]?.contentHash == decoded.contentHash) return@withContext
            if (!liveAvatars.containsKey(key)) {
                keyOrder.addLast(key)
                while (keyOrder.size > MAX_LIVE_ENTRIES) {
                    val oldest = keyOrder.pollFirst() ?: break
                    liveAvatars.remove(oldest)
                }
            }
            liveAvatars[key] = decoded
        }
    }

    private fun decodeAndCache(key: String, resolved: ResolvedAvatar): DecodedAvatar? {
        val bmp = runCatching {
            BitmapFactory.decodeByteArray(resolved.bytes, 0, resolved.bytes.size)?.asImageBitmap()
        }.getOrNull() ?: return null
        return DecodedAvatar(
            bitmap = bmp,
            hasTransparency = resolved.hasTransparency,
            needsLightBacking = resolved.needsLightBacking,
            contentHash = resolved.bytes.contentHashCode(),
        ).also { decodedCache.put(key, it) }
    }

    companion object {
        private const val MAX_LIVE_ENTRIES = 240
    }
}

val LocalSenderAvatars = staticCompositionLocalOf { SenderAvatarLoader() }

/**
 * Renders a sender avatar backed by [LocalSenderAvatars] with:
 * - 0 ms synchronous RAM peek on scroll
 * - Fine-grained reactive updates via `SnapshotStateMap[normalizedAddress]` so resolving ANY row
 *   (or background prefetch) immediately updates EVERY email from the same sender on the same frame
 * - Strict key-scoped lookup so recycled or reordered slots can NEVER display another sender's icon.
 */
@Composable
fun PosteSenderAvatar(
    name: String,
    address: String,
    modifier: Modifier = Modifier,
    size: Dp = 40.dp,
    selectionMode: Boolean = false,
    selected: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    val loader = LocalSenderAvatars.current
    val normalizedAddress = remember(address) { address.trim().lowercase(Locale.US) }
    val live = loader.observeDecoded(normalizedAddress)
    val decoded = live ?: remember(normalizedAddress, loader, loader.revision) {
        loader.peekDecodedSync(normalizedAddress)
    }
    LaunchedEffect(normalizedAddress, loader, loader.revision) {
        if (decoded == null && loader.enabled && normalizedAddress.contains('@')) {
            loader.loadAndPublish(normalizedAddress)
        }
    }
    SenderAvatar(
        initials = MailFormat.initials(name, address),
        seed = normalizedAddress.ifEmpty { name },
        modifier = modifier,
        size = size,
        selectionMode = selectionMode,
        selected = selected,
        avatarBitmap = decoded?.bitmap,
        hasTransparency = decoded?.hasTransparency == true,
        needsLightBacking = decoded?.needsLightBacking == true,
        onClick = onClick,
    )
}
