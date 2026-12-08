package dev.rc.poste.data.cache

import android.Manifest
import android.content.ContentUris
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Color
import android.graphics.ImageDecoder
import android.net.Uri
import android.os.Build
import android.provider.ContactsContract
import java.nio.ByteBuffer
import android.util.LruCache
import dev.rc.poste.core.avatar.SenderAvatarResolver
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import okhttp3.ConnectionPool
import okhttp3.Dispatcher
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.ByteArrayOutputStream
import java.io.File
import java.security.MessageDigest
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit

/** Decoded sender profile picture or brand icon ready for rendering in SenderAvatar. */
data class ResolvedAvatar(
    val bytes: ByteArray,
    val isBrandIcon: Boolean,
    val hasTransparency: Boolean,
    val needsLightBacking: Boolean,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is ResolvedAvatar) return false
        return isBrandIcon == other.isBrandIcon &&
            hasTransparency == other.hasTransparency &&
            needsLightBacking == other.needsLightBacking &&
            bytes.contentEquals(other.bytes)
    }

    override fun hashCode(): Int {
        var result = bytes.contentHashCode()
        result = 31 * result + isBrandIcon.hashCode()
        result = 31 * result + hasTransparency.hashCode()
        result = 31 * result + needsLightBacking.hashCode()
        return result
    }
}

/**
 * Ultra-fast sender profile-picture & brand-logo cache:
 * - Dedicated HTTP/2 OkHttp pool (`maxRequestsPerHost = 16`, 3s/4s/5s timeouts) completely isolated
 *   from large email body images in [RemoteImageCache].
 * - In-flight request deduplication per email AND per root brand domain so multiple emails from the
 *   same sender or company trigger only ONE network request and resolve together.
 * - Parallel candidate racing (Gravatar + root-domain brand logo simultaneously for personal
 *   company addresses, dropping slow Libravatar lookups).
 * - Persistent disk cache for resolved avatars (including transparency/backing flags so restarts
 *   skip pixel re-inspection) AND 24h persistent disk negative-miss markers so freemail senders
 *   without Gravatar never re-hit the network on launch.
 * - Reactive [resolvedEvents] stream so every visible row for a sender updates on the exact same frame.
 */
class SenderAvatarCache(
    private val context: Context,
    @Suppress("UNUSED_PARAMETER") private val imageCache: RemoteImageCache? = null,
) {
    private val customAvatarDir = File(context.applicationContext.filesDir, "account_avatars").apply { mkdirs() }
    private val diskCacheDir = File(context.applicationContext.cacheDir, "avatars_v3").apply { mkdirs() }

    private val resolvedCache = LruCache<String, ResolvedAvatar>(320)
    private val domainCache = LruCache<String, ResolvedAvatar>(256)
    private val missCache = ConcurrentHashMap<String, Long>()
    private val domainMissCache = ConcurrentHashMap<String, Long>()
    private val ownAccountEmails = ConcurrentHashMap.newKeySet<String>()

    private val inFlightEmail = ConcurrentHashMap<String, Deferred<ResolvedAvatar?>>()
    private val inFlightDomain = ConcurrentHashMap<String, Deferred<ResolvedAvatar?>>()

    private val avatarScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val fetchSemaphore = Semaphore(40)
    private val http: OkHttpClient = OkHttpClient.Builder()
        .dispatcher(
            Dispatcher().apply {
                maxRequests = 96
                maxRequestsPerHost = 48
            },
        )
        .connectionPool(ConnectionPool(16, 5, TimeUnit.MINUTES))
        .connectTimeout(2500, TimeUnit.MILLISECONDS)
        .readTimeout(3500, TimeUnit.MILLISECONDS)
        .callTimeout(4500, TimeUnit.MILLISECONDS)
        .followRedirects(true)
        .followSslRedirects(true)
        .build()

    /** Bumped when custom photos, cache clears, or Contacts permission changes so Compose avatars re-query cleanly. */
    private val _revision = MutableStateFlow(0)
    val revision: StateFlow<Int> = _revision.asStateFlow()

    /** Emits `(normalizedEmail, resolvedAvatar)` the instant ANY load/prefetch succeeds so all rows snap in together. */
    private val _resolvedEvents = MutableSharedFlow<Pair<String, ResolvedAvatar>>(extraBufferCapacity = 512)
    val resolvedEvents: SharedFlow<Pair<String, ResolvedAvatar>> = _resolvedEvents.asSharedFlow()

    fun setOwnAccountEmails(emails: Collection<String>) {
        var addedNew = false
        val next = HashSet<String>()
        emails.forEach { email ->
            val clean = email.trim().lowercase(Locale.US)
            if (clean.contains('@')) {
                next.add(clean)
                if (clean !in ownAccountEmails) {
                    addedNew = true
                    missCache.remove(clean)
                    runCatching { emailMissFile(clean).delete() }
                }
            }
        }
        ownAccountEmails.clear()
        ownAccountEmails.addAll(next)
        if (addedNew && hasContactsPermission()) {
            _revision.value += 1
        }
    }

    fun hasContactsPermission(): Boolean =
        context.checkSelfPermission(Manifest.permission.READ_CONTACTS) == PackageManager.PERMISSION_GRANTED

    /** Saves a user-picked profile photo (EXIF-corrected, compressed JPEG, max 384px) for an account email. */
    suspend fun setCustomAvatar(email: String, rawBytes: ByteArray): Boolean = withContext(Dispatchers.IO) {
        val key = email.trim().lowercase(Locale.US)
        if (key.isEmpty()) return@withContext false
        val encoded = runCatching {
            val bmp = decodeOrientedAvatar(rawBytes) ?: return@runCatching null
            try {
                val out = ByteArrayOutputStream()
                bmp.compress(Bitmap.CompressFormat.JPEG, 90, out)
                out.toByteArray()
            } finally {
                bmp.recycle()
            }
        }.getOrNull() ?: return@withContext false

        val file = customAvatarFile(key)
        file.writeBytes(encoded)
        val resolved = ResolvedAvatar(
            bytes = encoded,
            isBrandIcon = false,
            hasTransparency = false,
            needsLightBacking = false,
        )
        resolvedCache.put(key, resolved)
        missCache.remove(key)
        runCatching { emailMissFile(key).delete() }
        _resolvedEvents.tryEmit(key to resolved)
        _revision.value += 1
        true
    }

    fun clearCustomAvatar(email: String) {
        val key = email.trim().lowercase(Locale.US)
        if (key.isEmpty()) return
        customAvatarFile(key).delete()
        resolvedCache.remove(key)
        missCache.remove(key)
        runCatching { emailDiskFile(key).delete(); emailMissFile(key).delete() }
        _revision.value += 1
    }

    fun hasCustomAvatar(email: String): Boolean {
        val key = email.trim().lowercase(Locale.US)
        return key.isNotEmpty() && customAvatarFile(key).isFile
    }

    /** Clears negative misses and bumps revision (e.g. right after user grants READ_CONTACTS). */
    fun refreshAfterPermissionChange() {
        missCache.clear()
        domainMissCache.clear()
        resolvedCache.evictAll()
        runCatching {
            diskCacheDir.listFiles()?.forEach { f ->
                if (f.name.startsWith("m_") || f.name.startsWith("e_")) f.delete()
            }
        }
        _revision.value += 1
    }

    /**
     * Synchronous 0ms RAM peek. Also checks shared root-domain brand cache for automated senders so
     * different local-parts at the same company (`billing@stripe.com`, `support@stripe.com`) hit immediately.
     */
    fun peek(email: String): ResolvedAvatar? {
        val key = email.trim().lowercase(Locale.US)
        if (key.isEmpty()) return null
        resolvedCache.get(key)?.let { return it }
        val candidates = SenderAvatarResolver.candidatesFor(key)
        if (candidates.isNotEmpty() && candidates.all { it.isBrandIcon }) {
            val root = SenderAvatarResolver.brandDomainFor(key) ?: return null
            domainCache.get(root)?.let { brand ->
                resolvedCache.put(key, brand)
                return brand
            }
        }
        return null
    }

    fun isKnownMiss(email: String): Boolean {
        val key = email.trim().lowercase(Locale.US)
        val ts = missCache[key] ?: return false
        if (System.currentTimeMillis() - ts > MISS_TTL_MS) {
            missCache.remove(key)
            return false
        }
        return true
    }

    /**
     * Deduplicated, non-cancellable-by-single-row-scroll avatar loader.
     * Multiple simultaneous callers for the same sender await the exact same [Deferred] and receive
     * the result together on the same tick.
     */
    suspend fun load(email: String): ResolvedAvatar? {
        val key = email.trim().lowercase(Locale.US)
        if (key.isEmpty() || !key.contains('@')) return null
        peek(key)?.let { return it }
        if (isKnownMiss(key)) return null

        val deferred = inFlightEmail.computeIfAbsent(key) {
            avatarScope.async {
                try {
                    loadInternal(key)
                } finally {
                    inFlightEmail.remove(key)
                }
            }
        }
        return deferred.await()
    }

    /** Fast parallel disk-only RAM warmup on cold launch (~5-10ms, zero network) so cached rows draw on Frame 0. */
    suspend fun warmFromDisk(emails: List<String>) = withContext(Dispatchers.IO) {
        val distinct = emails
            .map { it.trim().lowercase(Locale.US) }
            .filter { it.contains('@') }
            .distinct()
            .take(120)
        if (distinct.isEmpty()) return@withContext
        coroutineScope {
            for (key in distinct) {
                if (resolvedCache.get(key) != null) continue
                launch {
                    val custom = customAvatarFile(key)
                    if (custom.isFile && custom.length() > 0L) {
                        val bytes = runCatching { custom.readBytes() }.getOrNull()
                        if (bytes != null && bytes.isNotEmpty()) {
                            resolvedCache.put(key, ResolvedAvatar(bytes, false, false, false))
                            return@launch
                        }
                    }
                    readCachedAvatar(emailDiskFile(key))?.let { cached ->
                        resolvedCache.put(key, cached)
                        return@launch
                    }
                    val root = SenderAvatarResolver.brandDomainFor(key) ?: return@launch
                    if (domainCache.get(root) == null) {
                        readCachedAvatar(domainDiskFile(root))?.let { brand ->
                            domainCache.put(root, brand)
                        }
                    }
                }
            }
        }
    }

    /** Fans out up to 120 distinct senders IN PARALLEL over the 40-way HTTP/2 pool. */
    suspend fun prefetchSenders(emails: List<String>) {
        val distinct = emails
            .map { it.trim().lowercase(Locale.US) }
            .filter { it.contains('@') }
            .distinct()
            .take(120)
        if (distinct.isEmpty()) return
        coroutineScope {
            for (email in distinct) {
                if (peek(email) != null || isKnownMiss(email)) continue
                launch { runCatching { load(email) } }
            }
        }
    }

    fun clear() {
        resolvedCache.evictAll()
        domainCache.evictAll()
        missCache.clear()
        domainMissCache.clear()
        runCatching { diskCacheDir.listFiles()?.forEach { it.delete() } }
        _revision.value += 1
    }

    fun close() {
        avatarScope.cancel()
    }

    private suspend fun loadInternal(key: String): ResolvedAvatar? {
        peek(key)?.let { return it }

        // 1. User-selected custom profile photo for this account (zero permissions)
        val customFile = customAvatarFile(key)
        if (customFile.isFile && customFile.length() > 0L) {
            val bytes = runCatching { customFile.readBytes() }.getOrNull()
            if (bytes != null && bytes.isNotEmpty()) {
                val res = ResolvedAvatar(bytes, isBrandIcon = false, hasTransparency = false, needsLightBacking = false)
                publishEmail(key, res, writeDisk = false)
                return res
            }
        }

        // 2. Local Android Contacts / Google Contacts & "Me" Profile photo (when READ_CONTACTS granted)
        if (hasContactsPermission()) {
            val contactBytes = queryContactPhotoBytes(key)
            if (contactBytes != null && contactBytes.isNotEmpty()) {
                val res = ResolvedAvatar(contactBytes, isBrandIcon = false, hasTransparency = false, needsLightBacking = false)
                publishEmail(key, res, writeDisk = false)
                return res
            }
        }

        // 3. Persistent per-email disk cache (instant <2ms on cold app launch, skips pixel re-inspection!)
        readCachedAvatar(emailDiskFile(key))?.let { cached ->
            publishEmail(key, cached, writeDisk = false)
            return cached
        }

        // Check persistent disk negative miss (24h TTL) so freemail 404s never re-hit the network on launch.
        val missFile = emailMissFile(key)
        if (missFile.isFile && (System.currentTimeMillis() - missFile.lastModified()) < DISK_MISS_TTL_MS) {
            missCache[key] = System.currentTimeMillis()
            return null
        }

        val candidates = SenderAvatarResolver.candidatesFor(key)
        if (candidates.isEmpty()) {
            recordEmailMiss(key)
            return null
        }

        val personalCandidate = candidates.firstOrNull { !it.isBrandIcon }
        val rootDomain = SenderAvatarResolver.brandDomainFor(key)
        val hasBrand = candidates.any { it.isBrandIcon } && rootDomain != null

        val resolved: ResolvedAvatar? = when {
            // Automated brand sender (e.g. noreply@github.com, receipts@uber.com): shared domain cache directly!
            personalCandidate == null && hasBrand -> resolveBrandIcon(rootDomain)

            // Freemail personal sender (e.g. alice@gmail.com): fast single Gravatar lookup (no Libravatar stall)
            personalCandidate != null && !hasBrand -> fetchAndInspect(personalCandidate.url, isBrandIcon = false)

            // Personal company-domain sender (e.g. alex@boardy.ai): race Gravatar AND root brand icon IN PARALLEL!
            // As soon as the fast ~45ms brand icon arrives, publish it IMMEDIATELY (zero wait on Gravatar 404!),
            // then seamlessly upgrade in-place if Gravatar returns a real personal photo.
            personalCandidate != null && hasBrand -> coroutineScope {
                val gravatarJob = async { fetchAndInspect(personalCandidate.url, isBrandIcon = false) }
                val brandJob = async { resolveBrandIcon(rootDomain) }
                val brand = brandJob.await()
                if (brand != null && !gravatarJob.isCompleted) {
                    publishEmail(key, brand, writeDisk = false)
                }
                gravatarJob.await() ?: brand
            }

            else -> null
        }

        if (resolved != null) {
            publishEmail(key, resolved, writeDisk = true)
            return resolved
        }
        recordEmailMiss(key)
        return null
    }

    /**
     * Resolves a root domain's brand logo with RAM + disk + in-flight deduplication.
     * Multiple senders at the same domain (`team@stripe.com`, `billing@stripe.com`) share ONE fetch.
     */
    private suspend fun resolveBrandIcon(rootDomain: String): ResolvedAvatar? {
        domainCache.get(rootDomain)?.let { return it }
        val missTs = domainMissCache[rootDomain]
        if (missTs != null && System.currentTimeMillis() - missTs < MISS_TTL_MS) return null

        val deferred = inFlightDomain.computeIfAbsent(rootDomain) {
            avatarScope.async {
                try {
                    domainCache.get(rootDomain)?.let { return@async it }
                    readCachedAvatar(domainDiskFile(rootDomain))?.let { cached ->
                        domainCache.put(rootDomain, cached)
                        return@async cached
                    }
                    val dMiss = domainMissFile(rootDomain)
                    if (dMiss.isFile && (System.currentTimeMillis() - dMiss.lastModified()) < DISK_MISS_TTL_MS) {
                        domainMissCache[rootDomain] = System.currentTimeMillis()
                        return@async null
                    }
                    for (candidate in SenderAvatarResolver.brandCandidatesForRoot(rootDomain)) {
                        val inspected = fetchAndInspect(candidate.url, isBrandIcon = true)
                        if (inspected != null) {
                            domainCache.put(rootDomain, inspected)
                            domainMissCache.remove(rootDomain)
                            writeCachedAvatar(domainDiskFile(rootDomain), inspected)
                            runCatching { dMiss.delete() }
                            return@async inspected
                        }
                    }
                    domainMissCache[rootDomain] = System.currentTimeMillis()
                    runCatching { dMiss.writeBytes(ByteArray(0)) }
                    null
                } finally {
                    inFlightDomain.remove(rootDomain)
                }
            }
        }
        return deferred.await()
    }

    private suspend fun fetchAndInspect(url: String, isBrandIcon: Boolean): ResolvedAvatar? {
        val bytes = fetchSemaphore.withPermit {
            withContext(Dispatchers.IO) {
                runCatching {
                    val req = Request.Builder()
                        .url(url)
                        .header("User-Agent", USER_AGENT)
                        .header("Accept", "image/webp,image/png,image/jpeg,image/gif,*/*;q=0.8")
                        .build()
                    http.newCall(req).execute().use { resp ->
                        if (!resp.isSuccessful) return@use null
                        val body = resp.body
                        if (body.contentLength() > MAX_AVATAR_BYTES) return@use null
                        val raw = body.bytes()
                        if (raw.isEmpty() || raw.size > MAX_AVATAR_BYTES) return@use null
                        raw
                    }
                }.getOrNull()
            }
        } ?: return null

        return withContext(Dispatchers.Default) { inspectAvatar(bytes, isBrandIcon) }
    }

    private fun publishEmail(key: String, resolved: ResolvedAvatar, writeDisk: Boolean) {
        resolvedCache.put(key, resolved)
        missCache.remove(key)
        if (writeDisk) {
            writeCachedAvatar(emailDiskFile(key), resolved)
            runCatching { emailMissFile(key).delete() }
        }
        _resolvedEvents.tryEmit(key to resolved)
    }

    private fun recordEmailMiss(key: String) {
        missCache[key] = System.currentTimeMillis()
        runCatching { emailMissFile(key).writeBytes(ByteArray(0)) }
    }

    private fun readCachedAvatar(file: File): ResolvedAvatar? {
        if (!file.isFile || file.length() <= 1L) return null
        val raw = runCatching { file.readBytes() }.getOrNull() ?: return null
        if (raw.size <= 1) return null
        val flags = raw[0].toInt()
        val payload = raw.copyOfRange(1, raw.size)
        return ResolvedAvatar(
            bytes = payload,
            isBrandIcon = (flags and FLAG_BRAND) != 0,
            hasTransparency = (flags and FLAG_TRANSPARENT) != 0,
            needsLightBacking = (flags and FLAG_LIGHT_BACKING) != 0,
        )
    }

    private fun writeCachedAvatar(file: File, avatar: ResolvedAvatar) {
        runCatching {
            val flags = (if (avatar.isBrandIcon) FLAG_BRAND else 0) or
                (if (avatar.hasTransparency) FLAG_TRANSPARENT else 0) or
                (if (avatar.needsLightBacking) FLAG_LIGHT_BACKING else 0)
            val out = ByteArray(1 + avatar.bytes.size)
            out[0] = flags.toByte()
            System.arraycopy(avatar.bytes, 0, out, 1, avatar.bytes.size)
            val tmp = File(file.parentFile, "${file.name}.tmp")
            tmp.writeBytes(out)
            if (!tmp.renameTo(file)) {
                file.writeBytes(out)
                tmp.delete()
            }
        }
    }

    private fun queryContactPhotoBytes(email: String): ByteArray? = runCatching {
        val cr = context.contentResolver
        val lookupUri = Uri.withAppendedPath(
            ContactsContract.CommonDataKinds.Email.CONTENT_FILTER_URI,
            Uri.encode(email),
        )
        cr.query(
            lookupUri,
            arrayOf(
                ContactsContract.CommonDataKinds.Email.CONTACT_ID,
                ContactsContract.CommonDataKinds.Email.ADDRESS,
            ),
            null,
            null,
            null,
        )?.use { cursor ->
            while (cursor.moveToNext()) {
                val addr = cursor.getString(1)?.trim()?.lowercase(Locale.US)
                if (addr != email) continue
                val contactId = cursor.getLong(0)
                val contactUri = ContentUris.withAppendedId(ContactsContract.Contacts.CONTENT_URI, contactId)
                readContactStream(cr, contactUri)?.let { return@runCatching it }
            }
        }

        if (email in ownAccountEmails) {
            readContactStream(cr, ContactsContract.Profile.CONTENT_URI)?.let { return@runCatching it }
            // Android 13-15 fallback: read PHOTO_URI / PHOTO_THUMBNAIL_URI directly from the "Me" profile row.
            cr.query(
                ContactsContract.Profile.CONTENT_URI,
                arrayOf(
                    ContactsContract.Profile.PHOTO_URI,
                    ContactsContract.Profile.PHOTO_THUMBNAIL_URI,
                ),
                null,
                null,
                null,
            )?.use { c ->
                while (c.moveToNext()) {
                    for (col in 0..1) {
                        val uriStr = c.getString(col) ?: continue
                        runCatching {
                            cr.openInputStream(Uri.parse(uriStr))?.use { it.readBytes() }
                        }.getOrNull()?.takeIf { it.isNotEmpty() }?.let { return@runCatching it }
                    }
                }
            }
        }
        null
    }.getOrNull()

    private fun readContactStream(cr: android.content.ContentResolver, uri: Uri): ByteArray? {
        for (highRes in listOf(true, false)) {
            val bytes = runCatching {
                ContactsContract.Contacts.openContactPhotoInputStream(cr, uri, highRes)?.use { it.readBytes() }
            }.getOrNull()
            if (bytes != null && bytes.isNotEmpty()) return bytes
        }
        return null
    }

    private fun decodeOrientedAvatar(rawBytes: ByteArray): Bitmap? {
        if (!Build.FINGERPRINT.equals("robolectric", ignoreCase = true)) {
            val decoded = runCatching {
                val source = ImageDecoder.createSource(ByteBuffer.wrap(rawBytes))
                ImageDecoder.decodeBitmap(source) { decoder, info, _ ->
                    decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                    val maxDim = maxOf(info.size.width, info.size.height)
                    if (maxDim > 384) {
                        val scale = 384f / maxDim.toFloat()
                        decoder.setTargetSize(
                            (info.size.width * scale).toInt().coerceAtLeast(1),
                            (info.size.height * scale).toInt().coerceAtLeast(1),
                        )
                    }
                }
            }.getOrNull()
            if (decoded != null) return decoded
        }
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(rawBytes, 0, rawBytes.size, bounds)
        var sample = 1
        while (maxOf(bounds.outWidth, bounds.outHeight) / sample > 384) sample *= 2
        return BitmapFactory.decodeByteArray(rawBytes, 0, rawBytes.size, BitmapFactory.Options().apply {
            inSampleSize = sample
        })
    }

    private fun hashKey(value: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(value.toByteArray(Charsets.UTF_8))
        return digest.joinToString("") { "%02x".format(it) }.take(24)
    }

    private fun customAvatarFile(emailKey: String): File = File(customAvatarDir, "${hashKey(emailKey)}.jpg")
    private fun emailDiskFile(emailKey: String): File = File(diskCacheDir, "e_${hashKey(emailKey)}.bin")
    private fun emailMissFile(emailKey: String): File = File(diskCacheDir, "m_${hashKey(emailKey)}.miss")
    private fun domainDiskFile(rootDomain: String): File = File(diskCacheDir, "d_${hashKey(rootDomain)}.bin")
    private fun domainMissFile(rootDomain: String): File = File(diskCacheDir, "dm_${hashKey(rootDomain)}.miss")

    private fun inspectAvatar(bytes: ByteArray, isBrandIcon: Boolean): ResolvedAvatar? {
        if (isBrandIcon && bytes.size == DDG_FALLBACK_GLOBE_BYTES && sha256Hex(bytes) == DDG_FALLBACK_GLOBE_SHA256) {
            return null
        }
        val opts = BitmapFactory.Options().apply { inPreferredConfig = Bitmap.Config.ARGB_8888 }
        val bmp = runCatching { BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts) }.getOrNull() ?: return null
        try {
            // Reject tiny default favicons / Google S2's 16x16 generic gray globe fallback.
            if (bmp.width <= MIN_AVATAR_PX || bmp.height <= MIN_AVATAR_PX) return null

            if (!isBrandIcon) {
                return ResolvedAvatar(
                    bytes = bytes,
                    isBrandIcon = false,
                    hasTransparency = false,
                    needsLightBacking = false,
                )
            }

            // Sample an 8x8 grid to detect transparent-background dark marks (e.g. GitHub, Apple, X, Notion)
            // so they get a clean light circular backing instead of disappearing into dark themes.
            var transparentCount = 0
            var opaqueCount = 0
            var lumSum = 0.0
            val grid = 8
            for (gy in 0 until grid) {
                val y = ((gy + 0.5f) * bmp.height / grid).toInt().coerceIn(0, bmp.height - 1)
                for (gx in 0 until grid) {
                    val x = ((gx + 0.5f) * bmp.width / grid).toInt().coerceIn(0, bmp.width - 1)
                    val px = bmp.getPixel(x, y)
                    val a = Color.alpha(px)
                    if (a < 180) {
                        transparentCount++
                    } else {
                        opaqueCount++
                        val r = Color.red(px) / 255.0
                        val g = Color.green(px) / 255.0
                        val b = Color.blue(px) / 255.0
                        lumSum += 0.2126 * r + 0.7152 * g + 0.0722 * b
                    }
                }
            }
            val total = grid * grid
            val hasTransparency = transparentCount > total / 10
            val meanLum = if (opaqueCount > 0) lumSum / opaqueCount else 1.0
            val needsLightBacking = hasTransparency && meanLum < 0.42
            return ResolvedAvatar(
                bytes = bytes,
                isBrandIcon = true,
                hasTransparency = hasTransparency,
                needsLightBacking = needsLightBacking,
            )
        } finally {
            bmp.recycle()
        }
    }

    private fun sha256Hex(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    companion object {
        private const val MIN_AVATAR_PX = 20
        private const val MAX_AVATAR_BYTES = 2 * 1024 * 1024
        private const val MISS_TTL_MS = 30L * 60L * 1000L
        private const val DISK_MISS_TTL_MS = 24L * 60L * 60L * 1000L
        private const val FLAG_BRAND = 1
        private const val FLAG_TRANSPARENT = 2
        private const val FLAG_LIGHT_BACKING = 4
        private const val DDG_FALLBACK_GLOBE_BYTES = 1478
        private const val DDG_FALLBACK_GLOBE_SHA256 =
            "e5db88ea2322863ca17817b99d60006c625a31cff0dad49cf05d3c6d16a75c17"
        private const val USER_AGENT =
            "Mozilla/5.0 (Linux; Android 15; Pixel 8 Pro) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
    }
}
