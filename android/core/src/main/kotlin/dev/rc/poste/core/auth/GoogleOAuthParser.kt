package dev.rc.poste.core.auth

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64

@Serializable
data class GoogleDesktopClient(
    @SerialName("client_id") val clientId: String,
    @SerialName("client_secret") val clientSecret: String,
)

@Serializable
private data class GoogleClientDocument(
    val installed: GoogleDesktopClient? = null,
    val web: JsonElement? = null,
)

/**
 * Pure parser, validator, and PKCE URL builder for Google Desktop OAuth clients.
 * Mirrors Poste Go TUI's `internal/account/google.go` rules exactly so the same downloaded
 * `client.json` works seamlessly on both desktop TUI and Android.
 */
object GoogleOAuthParser {
    const val AUTH_URL = "https://accounts.google.com/o/oauth2/v2/auth"
    const val TOKEN_URL = "https://oauth2.googleapis.com/token"
    const val USERINFO_URL = "https://openidconnect.googleapis.com/v1/userinfo"
    const val MAIL_SCOPE = "https://mail.google.com/"
    val SCOPES: List<String> = listOf("openid", "email", "profile", MAIL_SCOPE)

    private val json = Json { ignoreUnknownKeys = true }
    private val rng = SecureRandom()

    fun parseDesktopClientJson(raw: String): Result<GoogleDesktopClient> {
        if (raw.length > (1 shl 20)) {
            return Result.failure(IllegalArgumentException("Google client JSON file is too large."))
        }
        val doc = runCatching { json.decodeFromString(GoogleClientDocument.serializer(), raw) }
            .getOrElse {
                return Result.failure(
                    IllegalArgumentException("Choose the downloaded Google Desktop app client JSON, not a Web application client."),
                )
            }
        if (doc.installed == null || doc.web != null) {
            return Result.failure(
                IllegalArgumentException("Choose the downloaded Google Desktop app client JSON, not a Web application client."),
            )
        }
        return validateClient(doc.installed.clientId, doc.installed.clientSecret)
    }

    fun validateClient(rawClientId: String, rawClientSecret: String): Result<GoogleDesktopClient> {
        val clientId = rawClientId.trim()
        val clientSecret = rawClientSecret.trim()
        val suffix = ".apps.googleusercontent.com"
        if (!clientId.endsWith(suffix)) {
            return Result.failure(IllegalArgumentException("Google Desktop app client ID must end with $suffix."))
        }
        val prefix = clientId.removeSuffix(suffix)
        if (prefix.isEmpty() || clientId.length > 512 || clientSecret.isEmpty() || clientSecret.length > 8192) {
            return Result.failure(IllegalArgumentException("Google Desktop app client credentials are missing or invalid."))
        }
        for (ch in prefix) {
            val ok = (ch in 'a'..'z') || (ch in 'A'..'Z') || (ch in '0'..'9') || ch == '-' || ch == '_' || ch == '.'
            if (!ok) {
                return Result.failure(IllegalArgumentException("Google Desktop app client ID is invalid."))
            }
        }
        for (field in listOf(prefix, clientSecret)) {
            for (ch in field) {
                if (ch.code > 126 || ch.code < 33 || ch in "\"'<>\\") {
                    return Result.failure(IllegalArgumentException("Google Desktop app client credentials are invalid."))
                }
            }
        }
        return Result.success(GoogleDesktopClient(clientId = clientId, clientSecret = clientSecret))
    }

    fun generateVerifier(byteLength: Int = 32): String {
        val bytes = ByteArray(byteLength)
        rng.nextBytes(bytes)
        return Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)
    }

    fun s256Challenge(verifier: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(verifier.toByteArray(StandardCharsets.US_ASCII))
        return Base64.getUrlEncoder().withoutPadding().encodeToString(digest)
    }

    fun buildAuthorizationUrl(
        clientId: String,
        redirectUri: String,
        state: String,
        codeVerifier: String,
        loginHint: String? = null,
    ): String {
        val params = linkedMapOf(
            "client_id" to clientId,
            "redirect_uri" to redirectUri,
            "response_type" to "code",
            "scope" to SCOPES.joinToString(" "),
            "access_type" to "offline",
            "prompt" to "consent select_account",
            "state" to state,
            "code_challenge" to s256Challenge(codeVerifier),
            "code_challenge_method" to "S256",
        )
        if (!loginHint.isNullOrBlank()) {
            params["login_hint"] = loginHint.trim()
        }
        val query = params.entries.joinToString("&") { (k, v) ->
            "${urlEncode(k)}=${urlEncode(v)}"
        }
        return "$AUTH_URL?$query"
    }

    fun hasGoogleMailScope(scopeString: String?): Boolean {
        if (scopeString.isNullOrBlank()) return false
        return scopeString.trim().split(Regex("\\s+")).any { it == MAIL_SCOPE }
    }

    /** Upgrades a Google `lh3.googleusercontent.com` photo URL to crisp 384px square resolution. */
    fun upgradeGooglePictureUrl(rawUrl: String?): String? {
        val url = rawUrl?.trim().orEmpty()
        if (!url.startsWith("https://")) return null
        return if (url.contains("googleusercontent.com", ignoreCase = true)) {
            url.replace(Regex("=s\\d+(-c)?$"), "=s384-c")
        } else {
            url
        }
    }

    private fun urlEncode(value: String): String =
        URLEncoder.encode(value, StandardCharsets.UTF_8.name()).replace("+", "%20")
}
