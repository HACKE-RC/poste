package dev.rc.poste.data.cache

import android.content.Context
import android.util.LruCache
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import okhttp3.ConnectionPool
import okhttp3.Dispatcher
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.security.MessageDigest
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit

/**
 * Fast two-tier (memory LRU + disk) parallel remote image cache for Styled Reader and proactive prefetching.
 * Deduplicates simultaneous in-flight URL requests and fans out up to 16 parallel HTTP/2 fetches.
 */
class RemoteImageCache(context: Context) {
    private val cacheDir = File(context.applicationContext.cacheDir, "remote_images").apply { mkdirs() }
    private val memCache = object : LruCache<String, ByteArray>(16 * 1024 * 1024) {
        override fun sizeOf(key: String, value: ByteArray): Int = value.size
    }
    private val inFlight = ConcurrentHashMap<String, Deferred<ByteArray?>>()
    private val fetchScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val fetchSemaphore = Semaphore(16)
    private val http = OkHttpClient.Builder()
        .dispatcher(
            Dispatcher().apply {
                maxRequests = 48
                maxRequestsPerHost = 16
            },
        )
        .connectionPool(ConnectionPool(12, 5, TimeUnit.MINUTES))
        .connectTimeout(6, TimeUnit.SECONDS)
        .readTimeout(10, TimeUnit.SECONDS)
        .followRedirects(true)
        .followSslRedirects(true)
        .build()

    fun getMemoryCached(url: String): ByteArray? = memCache.get(url)

    /** Fast RAM + disk synchronous check safe to invoke from WebView's background IO `shouldInterceptRequest` thread. */
    fun getCachedSync(url: String): ByteArray? {
        if (!isSafeUrl(url)) return null
        memCache.get(url)?.let { return it }
        val diskFile = File(cacheDir, sha256(url))
        if (!diskFile.isFile || diskFile.length() <= 0L) return null
        val bytes = runCatching { diskFile.readBytes() }.getOrNull() ?: return null
        if (bytes.isEmpty()) return null
        memCache.put(url, bytes)
        return bytes
    }

    suspend fun load(url: String): ByteArray? {
        if (!isSafeUrl(url)) return null
        memCache.get(url)?.let { return it }

        val key = sha256(url)
        val diskFile = File(cacheDir, key)
        if (diskFile.isFile && diskFile.length() > 0L) {
            val bytes = withContext(Dispatchers.IO) { runCatching { diskFile.readBytes() }.getOrNull() }
            if (bytes != null) {
                memCache.put(url, bytes)
                return bytes
            }
        }

        val deferred = inFlight.computeIfAbsent(url) {
            fetchScope.async {
                try {
                    fetchSemaphore.withPermit {
                        memCache.get(url)?.let { return@withPermit it }
                        runCatching {
                            val req = Request.Builder()
                                .url(url)
                                .header("User-Agent", "Mozilla/5.0 (Linux; Android 15; Pixel 8 Pro) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36")
                                .header("Accept", "image/webp,image/png,image/jpeg,image/gif,*/*;q=0.8")
                                .build()
                            http.newCall(req).execute().use { resp ->
                                if (!resp.isSuccessful) return@use null
                                val body = resp.body
                                if (body.contentLength() > MAX_IMAGE_BYTES) return@use null
                                val bytes = body.bytes()
                                if (bytes.isEmpty() || bytes.size > MAX_IMAGE_BYTES) return@use null
                                memCache.put(url, bytes)
                                runCatching { diskFile.writeBytes(bytes) }
                                bytes
                            }
                        }.getOrNull()
                    }
                } finally {
                    inFlight.remove(url)
                }
            }
        }
        return deferred.await()
    }

    suspend fun prefetchUrls(urls: List<String>) {
        val targets = urls.distinct().take(16).filter { memCache.get(it) == null }
        if (targets.isEmpty()) return
        coroutineScope {
            for (url in targets) {
                launch { runCatching { load(url) } }
            }
        }
    }

    fun clear() {
        memCache.evictAll()
        runCatching { cacheDir.listFiles()?.forEach { it.delete() } }
    }

    private fun isSafeUrl(url: String): Boolean =
        url.startsWith("https://", ignoreCase = true) || url.startsWith("http://", ignoreCase = true)

    private fun sha256(input: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(input.toByteArray())
        return digest.joinToString("") { "%02x".format(it) }
    }

    companion object {
        private const val MAX_IMAGE_BYTES = 5 * 1024 * 1024
    }
}
