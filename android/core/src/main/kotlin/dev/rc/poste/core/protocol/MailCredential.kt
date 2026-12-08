package dev.rc.poste.core.protocol

import java.nio.charset.StandardCharsets
import java.util.Base64

/** Authentication credential for direct TLS IMAP and SMTP sessions. */
sealed class MailCredential {
    data class Password(val password: String) : MailCredential()
    data class OAuth2Bearer(val accessToken: String) : MailCredential()
}

/**
 * RFC 7628 / Google XOAUTH2 SASL payload encoder with strict validation matching Poste's Go TUI:
 * - Rejects whitespace/control characters in the mailbox username.
 * - Enforces RFC 6750 b64token characters on the bearer access token (no SASL injection).
 */
object XOAuth2 {
    fun encodePayload(user: String, accessToken: String): String {
        require(user.isNotEmpty() && user.none { it <= ' ' || it.code == 127 }) {
            "Invalid mailbox username for XOAUTH2 authentication."
        }
        require(isValidBearerToken(accessToken)) {
            "Invalid OAuth2 access token; reconnect this account with Google."
        }
        val raw = "user=$user\u0001auth=Bearer $accessToken\u0001\u0001"
        return Base64.getEncoder().encodeToString(raw.toByteArray(StandardCharsets.UTF_8))
    }

    fun isValidBearerToken(token: String): Boolean {
        if (token.isEmpty()) return false
        for (ch in token) {
            val ok = (ch in 'a'..'z') ||
                (ch in 'A'..'Z') ||
                (ch in '0'..'9') ||
                ch in "-._~+/="
            if (!ok) return false
        }
        return true
    }
}
