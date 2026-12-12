package com.ellanetworks.mcptt.auth

import android.net.Uri
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.net.URLDecoder
import java.util.Base64

private const val ISSUER = "https://idp.example.com/realms/mcx"
private const val CLIENT = "ella-mcptt"
private const val ALICE = "sip:alice@mcptt.example.com"

private fun jwt(claims: String): String {
    val enc = Base64.getUrlEncoder().withoutPadding()
    return enc.encodeToString("""{"alg":"none"}""".toByteArray()) + "." + enc.encodeToString(claims.toByteArray()) + ".c2ln"
}

private fun idToken(nonce: String, iss: String = ISSUER, aud: String = CLIENT, mcpttId: String = ALICE, exp: Long = 2_000) =
    jwt("""{"iss":"$iss","aud":["$aud"],"nonce":"$nonce","exp":$exp,"mcptt_id":"$mcpttId"}""")

private fun fields(body: String): Map<String, String> = body.split("&").associate {
    val (k, v) = it.split("=", limit = 2)
    URLDecoder.decode(k, "UTF-8") to URLDecoder.decode(v, "UTF-8")
}

@RunWith(RobolectricTestRunner::class)
class SignInTest {
    @get:Rule
    val dir = TemporaryFolder()

    private var now = 1_000L
    private var nonce = ""
    private val posts = mutableListOf<Map<String, String>>()
    private var tokenAnswer: (Map<String, String>) -> String = { f ->
        if (f["grant_type"] == "refresh_token") {
            """{"access_token":"access-2","expires_in":300}"""
        } else {
            """{"access_token":"access-1","refresh_token":"refresh-1","expires_in":300,"id_token":"${idToken(nonce)}"}"""
        }
    }

    private var discoveryAnswer: () -> String = {
        """{"issuer":"$ISSUER","authorization_endpoint":"$ISSUER/auth","token_endpoint":"$ISSUER/token"}"""
    }

    private fun fetch(url: String, body: String?): String = when {
        url == "$ISSUER/.well-known/openid-configuration" -> discoveryAnswer()

        url == "$ISSUER/token" && body != null -> fields(body).let { f ->
            posts += f
            tokenAnswer(f)
        }

        else -> throw HttpException(404, "")
    }

    private fun signIn() = SignIn(dir.root, ::fetch) { now }

    private fun SignIn.through(): Uri {
        val auth = runBlocking { begin("$ISSUER/", CLIENT) }.data!!
        nonce = auth.getQueryParameter("nonce")!!
        return auth
    }

    // RFC 7636 section 4.3
    // TS 33.180 clause B.4.2.2
    @Test
    fun signsIn() {
        val s = signIn()
        val auth = s.through()

        assertEquals("$ISSUER/auth", auth.buildUpon().clearQuery().build().toString())
        assertEquals("code", auth.getQueryParameter("response_type"))
        assertEquals(CLIENT, auth.getQueryParameter("client_id"))
        assertEquals(REDIRECT_URI, auth.getQueryParameter("redirect_uri"))
        assertEquals("openid offline_access 3gpp:mc:ptt_service", auth.getQueryParameter("scope"))
        assertEquals("3gpp:acr:password", auth.getQueryParameter("acr_values"))
        assertEquals("S256", auth.getQueryParameter("code_challenge_method"))

        runBlocking { s.complete(Uri.parse("$REDIRECT_URI?code=c1&state=${auth.getQueryParameter("state")}")) }

        val post = posts.single()
        assertEquals("authorization_code", post["grant_type"])
        assertEquals("c1", post["code"])
        assertEquals(auth.getQueryParameter("code_challenge"), challengeOf(post.getValue("code_verifier")))

        val t = runBlocking { s.current.first() }
        assertTrue(t.of(ISSUER, CLIENT))
        assertEquals(ALICE, t.mcpttId)
        assertEquals("access-1", t.accessToken)
        assertEquals(1_300L, t.expiresAt)
        assertNull(s.error.value)
    }

    @Test
    fun refusesAnotherSignInsAnswer() {
        val s = signIn()
        s.through()

        runBlocking { s.complete(Uri.parse("$REDIRECT_URI?code=c1&state=forged")) }

        assertTrue(posts.isEmpty())
        assertFalse(runBlocking { s.current.first() }.signedIn)
        assertEquals(Problem.UNEXPECTED, s.error.value)
    }

    @Test
    fun reportsTheProvidersRefusal() {
        val s = signIn()
        val state = s.through().getQueryParameter("state")

        runBlocking { s.complete(Uri.parse("$REDIRECT_URI?error=access_denied&error_description=Denied&state=$state")) }

        assertFalse(runBlocking { s.current.first() }.signedIn)
        assertEquals(Problem.REFUSED, s.error.value)
    }

    // TS 33.180 clause B.5
    @Test
    fun refreshesBeforeExpiry() {
        val s = signIn()
        val state = s.through().getQueryParameter("state")
        runBlocking { s.complete(Uri.parse("$REDIRECT_URI?code=c1&state=$state")) }

        assertEquals("access-1", runBlocking { s.fresh(ISSUER, CLIENT) }?.accessToken)
        assertEquals(1, posts.size)

        now = 1_250
        val t = runBlocking { s.fresh(ISSUER, CLIENT) }
        assertEquals("access-2", t?.accessToken)
        assertEquals("refresh-1", t?.refreshToken)
        assertEquals(ALICE, t?.mcpttId)
        assertEquals("refresh-1", posts.last()["refresh_token"])

        assertNull(runBlocking { s.fresh("https://other.example.com", CLIENT) })
    }

    @Test
    fun signsOutWhenTheRefreshIsRefused() {
        val s = signIn()
        val state = s.through().getQueryParameter("state")
        runBlocking { s.complete(Uri.parse("$REDIRECT_URI?code=c1&state=$state")) }

        tokenAnswer = { throw HttpException(400, """{"error":"invalid_grant"}""") }
        now = 1_250

        assertNull(runBlocking { s.fresh(ISSUER, CLIENT) })
        assertFalse(runBlocking { s.current.first() }.signedIn)
        assertEquals(Problem.EXPIRED, s.error.value)
    }

    // OpenID Connect Core 1.0 section 3.1.3.7
    @Test
    fun checksTheIdToken() {
        assertEquals(ALICE, mcpttIdOf(idToken("n"), ISSUER, CLIENT, "n", 1_000))
        for (bad in listOf(
            idToken("n", iss = "https://evil.example.com"),
            idToken("n", aud = "other"),
            idToken("other"),
            idToken("n", exp = 999),
            idToken("n", mcpttId = ""),
            "not.a.jwt",
        )) {
            assertThrows(SignInException::class.java) { mcpttIdOf(bad, ISSUER, CLIENT, "n", 1_000) }
        }
    }

    // OpenID Connect Discovery 1.0 section 4.3
    @Test
    fun checksTheDiscovery() {
        assertThrows(SignInException::class.java) {
            discovery(ISSUER, """{"issuer":"https://evil.example.com","authorization_endpoint":"$ISSUER/a","token_endpoint":"$ISSUER/t"}""")
        }
        assertThrows(SignInException::class.java) {
            discovery(ISSUER, """{"issuer":"$ISSUER","authorization_endpoint":"http://idp/a","token_endpoint":"$ISSUER/t"}""")
        }
    }

    @Test
    fun signsInAfterAFinishedSignIn() {
        java.io.File(dir.root, "sign-in.json").writeText("")
        val s = signIn()
        val state = s.through().getQueryParameter("state")
        runBlocking { s.complete(Uri.parse("$REDIRECT_URI?code=c1&state=$state")) }

        assertNull(s.error.value)
        assertTrue(runBlocking { s.current.first() }.signedIn)
    }

    @Test
    fun namesWhatIsWrongWithTheProvider() {
        fun problem(issuer: String): Problem? {
            val s = signIn()
            runCatching { runBlocking { s.begin(issuer, CLIENT) } }
            return s.error.value
        }

        assertEquals(Problem.NOT_HTTPS, problem("http://idp.example.com"))
        assertEquals(Problem.NOT_HTTPS, problem("idp.example.com"))
        assertEquals(Problem.NOT_A_PROVIDER, problem("https://idp.example.com/realms/other"))
        discoveryAnswer = { "<html>" }
        assertEquals(Problem.NOT_A_PROVIDER, problem(ISSUER))
        discoveryAnswer = { """{"issuer":"https://idp.example.com/realms/other"}""" }
        assertEquals(Problem.WRONG_ISSUER, problem(ISSUER))
        discoveryAnswer = { throw java.net.UnknownHostException("idp.example.com") }
        assertEquals(Problem.UNREACHABLE, problem(ISSUER))
        discoveryAnswer = { throw javax.net.ssl.SSLHandshakeException("untrusted") }
        assertEquals(Problem.UNTRUSTED, problem(ISSUER))
    }
}
