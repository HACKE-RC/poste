package dev.rc.poste.data.auth

import android.os.Build
import dev.rc.poste.core.auth.GoogleDesktopClient
import dev.rc.poste.core.auth.GoogleOAuthParser
import dev.rc.poste.core.protocol.MailCredential
import dev.rc.poste.data.store.SecretStore
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import okhttp3.FormBody
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.BufferedReader
import java.io.Closeable
import java.io.IOException
import java.io.InputStreamReader
import java.net.ConnectException
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import java.net.URLDecoder
import java.net.UnknownHostException
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

@Serializable
data class GoogleOAuthTokenRecord(
    val accessToken: String,
    val refreshToken: String,
    val expiresAtMs: Long,
    val clientId: String,
    val remoteId: String,
    val pictureUrl: String = "",
    val scope: String = "",
)

data class GoogleOAuthLoginResult(
    val email: String,
    val displayName: String,
    val remoteId: String,
    val clientId: String,
    val token: GoogleOAuthTokenRecord,
    val avatarBytes: ByteArray?,
)

@Serializable
private data class GoogleTokenResponse(
    @SerialName("access_token") val accessToken: String = "",
    @SerialName("refresh_token") val refreshToken: String = "",
    @SerialName("expires_in") val expiresIn: Long = 3600L,
    val scope: String = "",
    val error: String = "",
    @SerialName("error_description") val errorDescription: String = "",
)

@Serializable
private data class GoogleUserInfoResponse(
    val sub: String = "",
    val email: String = "",
    @SerialName("email_verified") val emailVerified: Boolean = false,
    val name: String = "",
    val picture: String = "",
)

/** Active loopback OAuth2 authorization session awaiting Google's redirect callback. */
class GoogleOAuthSession internal constructor(
    val authUrl: String,
    internal val redirectUri: String,
    internal val client: GoogleDesktopClient,
    internal val verifier: String,
    private val serverSocket: ServerSocket,
    private val acceptJob: Job,
    internal val codeDeferred: CompletableDeferred<Result<String>>,
) : Closeable {
    private val closed = AtomicBoolean(false)

    override fun close() {
        if (!closed.compareAndSet(false, true)) return
        acceptJob.cancel()
        runCatching { serverSocket.close() }
        if (!codeDeferred.isCompleted) {
            codeDeferred.complete(Result.failure(IOException("Google sign-in cancelled.")))
        }
    }
}

/**
 * Direct-to-Google PKCE OAuth2 + automatic token refresh manager matching Poste's Go TUI
 * (`internal/account/google.go` & `google_tokens.go`), extended with `profile` scope to fetch
 * the user's real Google Account profile picture on sign-in.
 */
class GoogleOAuthManager(
    private val secrets: SecretStore,
    private val tokenUrl: String = GoogleOAuthParser.TOKEN_URL,
    private val userInfoUrl: String = GoogleOAuthParser.USERINFO_URL,
    private val http: OkHttpClient = defaultOAuthHttpClient(),
) {
    private val json = Json { ignoreUnknownKeys = true }
    private val refreshLocks = ConcurrentHashMap<String, Mutex>()
    private val sessionScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val appInForeground = MutableStateFlow(true)

    /** Called by MainActivity onResume/onStop so OAuth token exchange waits until Android restores foreground DNS access. */
    fun setAppForeground(inForeground: Boolean) {
        appInForeground.value = inForeground
    }

    fun hasConfiguredClient(): Boolean = loadClient() != null

    fun loadClient(): GoogleDesktopClient? {
        val raw = secrets.getGoogleClientJson() ?: return null
        return runCatching { json.decodeFromString(GoogleDesktopClient.serializer(), raw) }.getOrNull()
    }

    fun configureClientJson(rawJson: String): Result<GoogleDesktopClient> {
        val parsed = GoogleOAuthParser.parseDesktopClientJson(rawJson)
        parsed.onSuccess { client ->
            secrets.putGoogleClientJson(json.encodeToString(GoogleDesktopClient.serializer(), client))
        }
        return parsed
    }

    fun configureClientManual(clientId: String, clientSecret: String): Result<GoogleDesktopClient> {
        val parsed = GoogleOAuthParser.validateClient(clientId, clientSecret)
        parsed.onSuccess { client ->
            secrets.putGoogleClientJson(json.encodeToString(GoogleDesktopClient.serializer(), client))
        }
        return parsed
    }

    fun clearClient() {
        secrets.clearGoogleClient()
    }

    fun hasToken(accountId: String): Boolean = secrets.hasGoogleToken(accountId)

    fun loadToken(accountId: String): GoogleOAuthTokenRecord? {
        val raw = secrets.getGoogleTokenJson(accountId) ?: return null
        return runCatching { json.decodeFromString(GoogleOAuthTokenRecord.serializer(), raw) }.getOrNull()
    }

    fun saveToken(accountId: String, record: GoogleOAuthTokenRecord) {
        secrets.putGoogleTokenJson(accountId, json.encodeToString(GoogleOAuthTokenRecord.serializer(), record))
    }

    /** Starts an ephemeral loopback HTTP callback listener and builds the PKCE Google Auth URL. */
    fun beginLogin(loginHint: String? = null): Result<GoogleOAuthSession> {
        val client = loadClient()
            ?: return Result.failure(
                IllegalStateException("Import your Google Desktop client.json (or paste Client ID & Secret) first."),
            )
        val server = runCatching {
            ServerSocket(0, 4, InetAddress.getByName("127.0.0.1"))
        }.getOrElse {
            return Result.failure(IOException("Could not open local Google sign-in callback listener."))
        }
        val port = server.localPort
        val hostAuthority = "127.0.0.1:$port"
        val redirectUri = "http://$hostAuthority/oauth2/callback"
        val state = GoogleOAuthParser.generateVerifier(32)
        val verifier = GoogleOAuthParser.generateVerifier(32)
        val authUrl = GoogleOAuthParser.buildAuthorizationUrl(
            clientId = client.clientId,
            redirectUri = redirectUri,
            state = state,
            codeVerifier = verifier,
            loginHint = loginHint,
        )
        val codeDeferred = CompletableDeferred<Result<String>>()
        val accepted = AtomicBoolean(false)

        val acceptJob = sessionScope.launch {
            try {
                while (!server.isClosed && !accepted.get()) {
                    val sock = runCatching { server.accept() }.getOrNull() ?: break
                    handleCallbackSocket(sock, hostAuthority, state, accepted, codeDeferred)
                }
            } finally {
                runCatching { server.close() }
            }
        }
        return Result.success(
            GoogleOAuthSession(
                authUrl = authUrl,
                redirectUri = redirectUri,
                client = client,
                verifier = verifier,
                serverSocket = server,
                acceptJob = acceptJob,
                codeDeferred = codeDeferred,
            ),
        )
    }

    /** Completes the PKCE exchange, verifies `userinfo`, and downloads the user's Google profile photo. */
    suspend fun completeLogin(session: GoogleOAuthSession): Result<GoogleOAuthLoginResult> = withContext(Dispatchers.IO) {
        try {
            val codeResult = withTimeout(10L * 60_000L) { session.codeDeferred.await() }
            val code = codeResult.getOrElse { return@withContext Result.failure(it) }

            // Android 14-16 / VPN background network restriction can block DNS for ~200-500ms while
            // Chrome Custom Tabs is still handing focus back to Poste via `poste://oauth/done`.
            // Wait briefly for MainActivity to resume in foreground before calling Google's token endpoint.
            if (!Build.FINGERPRINT.equals("robolectric", ignoreCase = true)) {
                withTimeoutOrNull(4_000L) {
                    appInForeground.first { it }
                }
                delay(120L)
            }

            val form = FormBody.Builder()
                .add("code", code)
                .add("client_id", session.client.clientId)
                .add("client_secret", session.client.clientSecret)
                .add("redirect_uri", session.redirectUri)
                .add("grant_type", "authorization_code")
                .add("code_verifier", session.verifier)
                .build()
            val tokenResp = executeTokenRequestWithRetry(form).getOrElse { return@withContext Result.failure(it) }
            if (tokenResp.accessToken.isBlank() || !GoogleOAuthParser.hasGoogleMailScope(tokenResp.scope)) {
                return@withContext Result.failure(
                    IOException("Allow full Gmail access when signing in with Google."),
                )
            }

            val profile = fetchUserInfoWithRetry(tokenResp.accessToken).getOrElse { return@withContext Result.failure(it) }
            if (!profile.emailVerified || profile.sub.isBlank() || !profile.email.contains('@')) {
                return@withContext Result.failure(
                    IOException("Google did not return a verified usable mailbox address."),
                )
            }

            val pictureUrl = GoogleOAuthParser.upgradeGooglePictureUrl(profile.picture).orEmpty()
            val avatarBytes = if (pictureUrl.isNotEmpty()) downloadPictureBytes(pictureUrl) else null
            val expiresAtMs = System.currentTimeMillis() + (tokenResp.expiresIn.coerceAtLeast(60L) * 1000L)
            val record = GoogleOAuthTokenRecord(
                accessToken = tokenResp.accessToken,
                refreshToken = tokenResp.refreshToken,
                expiresAtMs = expiresAtMs,
                clientId = session.client.clientId,
                remoteId = profile.sub,
                pictureUrl = pictureUrl,
                scope = tokenResp.scope,
            )
            Result.success(
                GoogleOAuthLoginResult(
                    email = profile.email.trim(),
                    displayName = profile.name.trim(),
                    remoteId = profile.sub,
                    clientId = session.client.clientId,
                    token = record,
                    avatarBytes = avatarBytes,
                ),
            )
        } catch (e: Exception) {
            Result.failure(IOException(e.message ?: "Google sign-in timed out or failed; try again."))
        } finally {
            session.close()
        }
    }

    /**
     * Returns a fresh, valid [MailCredential.OAuth2Bearer] for [accountId], refreshing atomically
     * under a per-account mutex whenever the access token is within 60s of expiry.
     */
    suspend fun validCredential(accountId: String): MailCredential.OAuth2Bearer = withContext(Dispatchers.IO) {
        val lock = refreshLocks.computeIfAbsent(accountId) { Mutex() }
        lock.withLock {
            val current = loadToken(accountId)
                ?: throw IOException("Google sign-in missing; reconnect this account with Google.")
            val now = System.currentTimeMillis()
            if (current.accessToken.isNotBlank() && current.expiresAtMs - now > EXPIRY_SAFETY_MS) {
                return@withLock MailCredential.OAuth2Bearer(current.accessToken)
            }
            if (current.refreshToken.isBlank()) {
                throw IOException("Google offline session missing; sign in with Google again.")
            }
            val client = loadClient()
            if (client == null || client.clientId != current.clientId) {
                throw IOException("Import the original Google Desktop client.json or sign in with Google again.")
            }
            val form = FormBody.Builder()
                .add("client_id", client.clientId)
                .add("client_secret", client.clientSecret)
                .add("refresh_token", current.refreshToken)
                .add("grant_type", "refresh_token")
                .build()
            val refreshed = executeTokenRequestWithRetry(form).getOrElse { throw it }
            if (refreshed.accessToken.isBlank()) {
                throw IOException("Google sign-in expired; reconnect this account with Google.")
            }
            if (refreshed.scope.isNotBlank() && !GoogleOAuthParser.hasGoogleMailScope(refreshed.scope)) {
                throw IOException("Gmail permission was revoked; sign in with Google again.")
            }
            // Google often omits refresh_token on refresh — never discard the existing offline grant.
            val nextRefresh = refreshed.refreshToken.ifBlank { current.refreshToken }
            val updated = current.copy(
                accessToken = refreshed.accessToken,
                refreshToken = nextRefresh,
                expiresAtMs = System.currentTimeMillis() + (refreshed.expiresIn.coerceAtLeast(60L) * 1000L),
                scope = refreshed.scope.ifBlank { current.scope },
            )
            saveToken(accountId, updated)
            MailCredential.OAuth2Bearer(updated.accessToken)
        }
    }

    /** Downloads a Google profile avatar bytes from [pictureUrl] (strict HTTPS only). */
    suspend fun downloadPictureBytes(pictureUrl: String): ByteArray? = withContext(Dispatchers.IO) {
        if (!pictureUrl.startsWith("https://")) return@withContext null
        runCatching {
            val req = Request.Builder().url(pictureUrl).get().build()
            http.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) return@use null
                val bytes = resp.body.bytes()
                bytes.takeIf { it.isNotEmpty() && it.size <= 2 * 1024 * 1024 }
            }
        }.getOrNull()
    }

    fun close() {
        sessionScope.cancel()
    }

    private suspend fun executeTokenRequestWithRetry(form: FormBody): Result<GoogleTokenResponse> =
        retryOnTransientDns { executeTokenRequest(form) }

    private suspend fun fetchUserInfoWithRetry(accessToken: String): Result<GoogleUserInfoResponse> =
        retryOnTransientDns { fetchUserInfo(accessToken) }

    private suspend fun <T> retryOnTransientDns(block: () -> Result<T>): Result<T> {
        val backoffs = longArrayOf(350L, 650L, 1_100L, 1_600L)
        var last = block()
        for (waitMs in backoffs) {
            if (last.isSuccess) return last
            val err = last.exceptionOrNull()
            val isTransient = err is UnknownHostException || err is ConnectException || err is SocketTimeoutException
            if (!isTransient) return last
            delay(waitMs)
            last = block()
        }
        return last
    }

    private fun executeTokenRequest(form: FormBody): Result<GoogleTokenResponse> {
        val req = Request.Builder()
            .url(tokenUrl)
            .post(form)
            .header("Accept", "application/json")
            .build()
        return runCatching {
            http.newCall(req).execute().use { resp ->
                val raw = resp.body.string()
                val parsed = runCatching { json.decodeFromString(GoogleTokenResponse.serializer(), raw) }.getOrNull()
                if (!resp.isSuccessful || parsed == null) {
                    val code = parsed?.error.orEmpty()
                    if (code == "invalid_grant") {
                        throw IOException("Google sign-in expired or was revoked; sign in again (Testing apps expire after 7 days).")
                    }
                    throw IOException("Google sign-in failed; check your connection and Desktop app client configuration, then try again.")
                }
                parsed
            }
        }
    }

    private fun fetchUserInfo(accessToken: String): Result<GoogleUserInfoResponse> {
        val req = Request.Builder()
            .url(userInfoUrl)
            .get()
            .header("Authorization", "Bearer $accessToken")
            .header("Accept", "application/json")
            .build()
        return runCatching {
            http.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) {
                    throw IOException("Could not verify your Google mailbox identity.")
                }
                json.decodeFromString(GoogleUserInfoResponse.serializer(), resp.body.string())
            }
        }
    }

    private fun handleCallbackSocket(
        sock: Socket,
        expectedHost: String,
        expectedState: String,
        accepted: AtomicBoolean,
        deferred: CompletableDeferred<Result<String>>,
    ) {
        sock.use { s ->
            s.soTimeout = 10_000
            val reader = BufferedReader(InputStreamReader(s.getInputStream(), StandardCharsets.US_ASCII))
            val requestLine = reader.readLine() ?: return
            val parts = requestLine.split(' ')
            if (parts.size < 2) {
                writeHttp(s, 400, "text/plain; charset=utf-8", "Invalid sign-in callback.")
                return
            }
            val method = parts[0]
            val target = parts[1]
            var hostHeader = ""
            var headerLines = 0
            while (headerLines < 64) {
                val h = reader.readLine() ?: break
                if (h.isEmpty()) break
                headerLines++
                if (h.startsWith("Host:", ignoreCase = true)) {
                    hostHeader = h.substringAfter(':').trim()
                }
            }
            val path = target.substringBefore('?')
            val rawQuery = target.substringAfter('?', "")
            if (path == "/favicon.ico") {
                writeHttp(s, 404, "text/plain; charset=utf-8", "Not found")
                return
            }
            if (method != "GET" || path != "/oauth2/callback" || hostHeader != expectedHost || rawQuery.length > 8192) {
                writeHttp(s, 400, "text/plain; charset=utf-8", "Invalid sign-in callback.")
                return
            }
            val query = parseQueryParams(rawQuery)
            val stateValues = query["state"].orEmpty()
            val validState = stateValues.size == 1 && MessageDigest.isEqual(
                stateValues.first().toByteArray(StandardCharsets.UTF_8),
                expectedState.toByteArray(StandardCharsets.UTF_8),
            )
            if (!validState) {
                writeHttp(s, 400, "text/plain; charset=utf-8", "Invalid sign-in state. Return to Poste to try again.")
                return
            }
            if (!accepted.compareAndSet(false, true)) {
                writeHttp(s, 409, "text/plain; charset=utf-8", "This sign-in callback was already received.")
                return
            }

            val errors = query["error"].orEmpty()
            val codes = query["code"].orEmpty()
            val outcome: Result<String> = when {
                errors.size == 1 && errors.first() == "access_denied" && codes.isEmpty() ->
                    Result.failure(IOException("Google sign-in was cancelled or permission was declined."))
                errors.isNotEmpty() || codes.size != 1 || codes.first().isBlank() ->
                    Result.failure(IOException("Google returned an invalid sign-in callback; try again."))
                else -> Result.success(codes.first())
            }
            writeHttp(s, 200, "text/html; charset=utf-8", RETURN_TO_POSTE_HTML)
            deferred.complete(outcome)
        }
    }

    private fun parseQueryParams(rawQuery: String): Map<String, List<String>> {
        if (rawQuery.isEmpty()) return emptyMap()
        val out = LinkedHashMap<String, MutableList<String>>()
        for (pair in rawQuery.split('&')) {
            if (pair.isEmpty()) continue
            val eq = pair.indexOf('=')
            val k = URLDecoder.decode(if (eq >= 0) pair.substring(0, eq) else pair, StandardCharsets.UTF_8.name())
            val v = URLDecoder.decode(if (eq >= 0) pair.substring(eq + 1) else "", StandardCharsets.UTF_8.name())
            out.getOrPut(k) { mutableListOf() }.add(v)
        }
        return out
    }

    private fun writeHttp(sock: Socket, status: Int, contentType: String, body: String) {
        val reason = when (status) {
            200 -> "OK"
            400 -> "Bad Request"
            404 -> "Not Found"
            409 -> "Conflict"
            else -> "Error"
        }
        val payload = body.toByteArray(StandardCharsets.UTF_8)
        val headers = buildString {
            append("HTTP/1.1 $status $reason\r\n")
            append("Cache-Control: no-store\r\n")
            append("X-Content-Type-Options: nosniff\r\n")
            append("Content-Type: $contentType\r\n")
            append("Content-Length: ${payload.size}\r\n")
            append("Connection: close\r\n\r\n")
        }.toByteArray(StandardCharsets.US_ASCII)
        runCatching {
            val out = sock.getOutputStream()
            out.write(headers)
            out.write(payload)
            out.flush()
        }
    }

    companion object {
        private const val EXPIRY_SAFETY_MS = 60_000L

        private const val RETURN_TO_POSTE_HTML = """<!doctype html>
<html><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="0;url=poste://oauth/done">
<title>Returning to Poste</title>
<style>
body{background:#11111B;color:#CDD6F4;font-family:system-ui,-apple-system,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:24px;text-align:center}
.card{max-width:340px;background:#1A1B26;border:1px solid #2E3247;border-radius:20px;padding:28px 24px}
a{display:inline-block;margin-top:18px;padding:12px 22px;border-radius:999px;background:#89B4FA;color:#11111B;text-decoration:none;font-weight:600}
</style>
<script>setTimeout(function(){window.location.replace("poste://oauth/done");},10);</script>
</head><body>
<div class="card">
<h2 style="margin:0 0 8px">Google sign-in received</h2>
<p style="margin:0;color:#A6ADC8">Returning to Poste to finish connecting your mailbox…</p>
<a href="poste://oauth/done">Return to Poste</a>
</div>
</body></html>"""

        private fun defaultOAuthHttpClient(): OkHttpClient = OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(25, TimeUnit.SECONDS)
            .callTimeout(30, TimeUnit.SECONDS)
            .followRedirects(false)
            .followSslRedirects(false)
            .build()
    }
}
