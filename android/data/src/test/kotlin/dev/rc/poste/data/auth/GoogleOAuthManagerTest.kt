package dev.rc.poste.data.auth

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import dev.rc.poste.data.store.SecretStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import mockwebserver3.Dispatcher
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import mockwebserver3.RecordedRequest
import okhttp3.OkHttpClient
import okhttp3.Request
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.net.URI

@RunWith(RobolectricTestRunner::class)
class GoogleOAuthManagerTest {
    private lateinit var server: MockWebServer
    private lateinit var secrets: SecretStore
    private lateinit var manager: GoogleOAuthManager

    @Before
    fun setUp() {
        val ctx = ApplicationProvider.getApplicationContext<Context>()
        secrets = SecretStore(ctx)
        server = MockWebServer()
        server.start()
        manager = GoogleOAuthManager(
            secrets = secrets,
            tokenUrl = server.url("/token").toString(),
            userInfoUrl = server.url("/userinfo").toString(),
        )
    }

    @After
    fun tearDown() {
        manager.close()
        server.close()
    }

    @Test
    fun loopbackPkceFlowExchangesCodeFetchesUserInfoAndRefreshesPreservingGrant() = runTest {
        val clientJson = """
            {
              "installed": {
                "client_id": "999888-test.apps.googleusercontent.com",
                "client_secret": "GOCSPX-test-secret"
              }
            }
        """.trimIndent()
        assertTrue(manager.configureClientJson(clientJson).isSuccess)
        assertTrue(manager.hasConfiguredClient())

        val tokenRequests = mutableListOf<String>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                return when (request.target) {
                    "/token" -> {
                        val body = request.body?.utf8().orEmpty()
                        tokenRequests += body
                        if (body.contains("grant_type=authorization_code")) {
                            MockResponse(
                                code = 200,
                                body = """{"access_token":"ya29.initial_tok","refresh_token":"1//offline-grant","expires_in":3600,"scope":"openid email profile https://mail.google.com/"}""",
                            )
                        } else {
                            // Omit refresh_token on refresh just like Google does!
                            MockResponse(
                                code = 200,
                                body = """{"access_token":"ya29.refreshed_tok","expires_in":3600,"scope":"openid email profile https://mail.google.com/"}""",
                            )
                        }
                    }
                    "/userinfo" -> MockResponse(
                        code = 200,
                        body = """{"sub":"sub-42","email":"alice@gmail.com","email_verified":true,"name":"Alice Example","picture":"https://lh3.googleusercontent.com/a/fake=s96-c"}""",
                    )
                    else -> MockResponse(code = 404)
                }
            }
        }

        val session = manager.beginLogin("alice@gmail.com").getOrThrow()
        val state = URI(session.authUrl).rawQuery.split('&').first { it.startsWith("state=") }.substringAfter('=')

        val completion = async(Dispatchers.IO) { manager.completeLogin(session) }
        val http = OkHttpClient()

        // Bad state must be rejected with 400 and leave session open.
        withContext(Dispatchers.IO) {
            http.newCall(Request.Builder().url("${session.redirectUri}?state=wrong&code=abc").get().build()).execute().use { resp ->
                assertEquals(400, resp.code)
            }
            // Valid callback succeeds and returns HTML redirecting back to poste://oauth/done.
            http.newCall(Request.Builder().url("${session.redirectUri}?state=$state&code=auth-code-123").get().build()).execute().use { resp ->
                assertEquals(200, resp.code)
                assertTrue(resp.body.string().contains("poste://oauth/done"))
            }
        }

        val login = completion.await().getOrThrow()
        assertEquals("alice@gmail.com", login.email)
        assertEquals("Alice Example", login.displayName)
        assertEquals("sub-42", login.remoteId)
        assertEquals("ya29.initial_tok", login.token.accessToken)
        assertEquals("1//offline-grant", login.token.refreshToken)
        assertEquals("https://lh3.googleusercontent.com/a/fake=s384-c", login.token.pictureUrl)
        assertTrue(tokenRequests.first().contains("code_verifier="))

        // Persist expired token and verify automatic refresh preserves the original refresh_token.
        manager.saveToken("acc-test", login.token.copy(expiresAtMs = System.currentTimeMillis() - 5_000L))
        val refreshedCred = manager.validCredential("acc-test")
        assertEquals("ya29.refreshed_tok", refreshedCred.accessToken)
        val savedAfter = manager.loadToken("acc-test")
        assertNotNull(savedAfter)
        assertEquals("1//offline-grant", savedAfter!!.refreshToken)
    }
}
