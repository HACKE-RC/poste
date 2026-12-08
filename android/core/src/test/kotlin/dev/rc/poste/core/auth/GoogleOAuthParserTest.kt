package dev.rc.poste.core.auth

import dev.rc.poste.core.protocol.XOAuth2
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.charset.StandardCharsets
import java.util.Base64

class GoogleOAuthParserTest {
    @Test
    fun parsesValidDesktopClientJsonAndRejectsWebClient() {
        val valid = """
            {
              "installed": {
                "client_id": "123456789-abcdef.apps.googleusercontent.com",
                "client_secret": "GOCSPX-exampleSecret_123",
                "auth_uri": "https://accounts.google.com/o/oauth2/auth"
              }
            }
        """.trimIndent()
        val parsed = GoogleOAuthParser.parseDesktopClientJson(valid).getOrThrow()
        assertEquals("123456789-abcdef.apps.googleusercontent.com", parsed.clientId)
        assertEquals("GOCSPX-exampleSecret_123", parsed.clientSecret)

        val webJson = """
            {
              "web": {
                "client_id": "123456789-abcdef.apps.googleusercontent.com",
                "client_secret": "GOCSPX-exampleSecret_123"
              }
            }
        """.trimIndent()
        assertTrue(GoogleOAuthParser.parseDesktopClientJson(webJson).isFailure)

        val badSuffix = GoogleOAuthParser.validateClient("not-a-google-id", "GOCSPX-secret")
        assertTrue(badSuffix.isFailure)
    }

    @Test
    fun buildsPkceAuthorizationUrlWithProfileAndMailScopes() {
        val url = GoogleOAuthParser.buildAuthorizationUrl(
            clientId = "123-abc.apps.googleusercontent.com",
            redirectUri = "http://127.0.0.1:43210/oauth2/callback",
            state = "state-token",
            codeVerifier = "verifier-token",
            loginHint = "alice@gmail.com",
        )
        assertTrue(url.startsWith(GoogleOAuthParser.AUTH_URL))
        assertTrue(url.contains("code_challenge_method=S256"))
        assertTrue(url.contains("access_type=offline"))
        assertTrue(url.contains("profile"))
        assertTrue(url.contains("mail.google.com"))
        assertTrue(url.contains("login_hint=alice%40gmail.com"))
        assertTrue(GoogleOAuthParser.hasGoogleMailScope("openid email profile https://mail.google.com/"))
        assertFalse(GoogleOAuthParser.hasGoogleMailScope("openid email profile"))
    }

    @Test
    fun encodesRfcXOAuth2PayloadAndRejectsControlCharacters() {
        val b64 = XOAuth2.encodePayload("alice@gmail.com", "ya29.a0AbCdEf_123-456")
        val decoded = String(Base64.getDecoder().decode(b64), StandardCharsets.UTF_8)
        assertEquals("user=alice@gmail.com\u0001auth=Bearer ya29.a0AbCdEf_123-456\u0001\u0001", decoded)

        assertFalse(XOAuth2.isValidBearerToken("bad token with space"))
        assertFalse(XOAuth2.isValidBearerToken("bad\r\ninjection"))
        assertTrue(XOAuth2.isValidBearerToken("ya29.valid-token_~+/="))
    }

    @Test
    fun upgradesGoogleUserContentAvatarResolution() {
        assertEquals(
            "https://lh3.googleusercontent.com/a/ACg8oc=s384-c",
            GoogleOAuthParser.upgradeGooglePictureUrl("https://lh3.googleusercontent.com/a/ACg8oc=s96-c"),
        )
        assertEquals(null, GoogleOAuthParser.upgradeGooglePictureUrl("http://insecure.example/a.png"))
    }
}
