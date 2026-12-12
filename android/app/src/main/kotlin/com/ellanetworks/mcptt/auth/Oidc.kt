package com.ellanetworks.mcptt.auth

import androidx.core.net.toUri
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64

const val REDIRECT_URI = "com.ellanetworks.mcptt:/oauth2redirect"

// TS 33.180 clause B.4.2.2
const val SCOPE = "openid offline_access 3gpp:mc:ptt_service"

// TS 33.180 clause B.4.2.2
const val ACR = "3gpp:acr:password"

private const val TIMEOUT_MS = 10_000
private const val MAX_BODY = 1 shl 20

internal val oidcJson = Json { ignoreUnknownKeys = true }

enum class Problem {
    NOT_HTTPS,
    UNREACHABLE,
    UNTRUSTED,
    NOT_A_PROVIDER,
    WRONG_ISSUER,
    REFUSED,
    NO_MCPTT_ID,
    EXPIRED,
    NO_BROWSER,
    UNEXPECTED,
    NOT_AUTHORISED,
}

class HttpException(val code: Int, val body: String) : Exception("HTTP $code")

class SignInException(val problem: Problem, message: String = problem.name) : Exception(message)

fun problemOf(e: Throwable): Problem = when (e) {
    is SignInException -> e.problem
    is javax.net.ssl.SSLException, is java.security.cert.CertificateException -> Problem.UNTRUSTED
    is IOException -> Problem.UNREACHABLE
    else -> Problem.UNEXPECTED
}

@Serializable
data class Endpoints(val authorization: String, val token: String)

@Serializable
data class Pending(val issuer: String, val clientId: String, val endpoints: Endpoints, val verifier: String, val state: String, val nonce: String)

@Serializable
data class Tokens(
    val issuer: String = "",
    val clientId: String = "",
    val accessToken: String = "",
    val refreshToken: String = "",
    val expiresAt: Long = 0,
    val mcpttId: String = "",
) {
    val signedIn: Boolean
        get() = accessToken.isNotEmpty() && mcpttId.isNotEmpty()

    fun of(issuer: String, clientId: String): Boolean = signedIn && this.issuer == issuer && this.clientId == clientId
}

private val random = SecureRandom()

private fun randomText(bytes: Int): String = ByteArray(bytes).also(random::nextBytes).let { Base64.getUrlEncoder().withoutPadding().encodeToString(it) }

// RFC 7636 section 4.2
fun challengeOf(verifier: String): String =
    Base64.getUrlEncoder().withoutPadding().encodeToString(MessageDigest.getInstance("SHA-256").digest(verifier.toByteArray(Charsets.US_ASCII)))

fun pending(issuer: String, clientId: String, endpoints: Endpoints): Pending =
    Pending(issuer, clientId, endpoints, verifier = randomText(32), state = randomText(16), nonce = randomText(16))

// RFC 6749 section 4.1.1
// RFC 7636 section 4.3
// TS 33.180 clause B.4.2.2
fun authorizationUrl(p: Pending): String = p.endpoints.authorization.toUri().buildUpon()
    .appendQueryParameter("response_type", "code")
    .appendQueryParameter("client_id", p.clientId)
    .appendQueryParameter("redirect_uri", REDIRECT_URI)
    .appendQueryParameter("scope", SCOPE)
    .appendQueryParameter("state", p.state)
    .appendQueryParameter("nonce", p.nonce)
    .appendQueryParameter("acr_values", ACR)
    .appendQueryParameter("code_challenge", challengeOf(p.verifier))
    .appendQueryParameter("code_challenge_method", "S256")
    .build().toString()

fun isHttps(url: String): Boolean = runCatching { URL(url) }.getOrNull()?.let { it.protocol == "https" && !it.host.isNullOrEmpty() } == true

fun requireHttps(url: String, problem: Problem = Problem.UNEXPECTED): String {
    if (!isHttps(url)) throw SignInException(problem)
    return url
}

// OpenID Connect Discovery 1.0 section 4.3
fun discovery(issuer: String, body: String): Endpoints {
    val doc = runCatching { oidcJson.parseToJsonElement(body).jsonObject }.getOrElse { throw SignInException(Problem.NOT_A_PROVIDER) }
    if (doc.text("issuer").isEmpty()) throw SignInException(Problem.NOT_A_PROVIDER)
    if (doc.text("issuer") != issuer) throw SignInException(Problem.WRONG_ISSUER)
    return Endpoints(
        authorization = requireHttps(doc.text("authorization_endpoint")),
        token = requireHttps(doc.text("token_endpoint")),
    )
}

// RFC 6749 section 5.1
// OpenID Connect Core 1.0 section 3.1.3.7
// TS 33.180 clause B.2.1.3
fun tokensOf(p: Pending, body: String, now: Long, previous: Tokens? = null): Tokens {
    val res = runCatching { oidcJson.parseToJsonElement(body).jsonObject }.getOrElse { throw SignInException(Problem.UNEXPECTED) }
    val access = res.text("access_token").ifEmpty { throw SignInException(Problem.UNEXPECTED) }
    val expiresIn = (res["expires_in"] as? JsonPrimitive)?.longOrNull ?: 0
    val refresh = res.text("refresh_token").ifEmpty { previous?.refreshToken.orEmpty() }
    val id = res.text("id_token")
    val mcpttId = if (id.isEmpty()) {
        previous?.mcpttId ?: throw SignInException(Problem.UNEXPECTED)
    } else {
        mcpttIdOf(id, p.issuer, p.clientId, if (previous == null) p.nonce else null, now)
    }
    return Tokens(p.issuer, p.clientId, access, refresh, if (expiresIn > 0) now + expiresIn else 0, mcpttId)
}

fun claims(jwt: String): JsonObject {
    val parts = jwt.split('.')
    if (parts.size != 3) throw SignInException(Problem.UNEXPECTED)
    val payload = runCatching { Base64.getUrlDecoder().decode(parts[1]) }.getOrElse { throw SignInException(Problem.UNEXPECTED) }
    return runCatching { oidcJson.parseToJsonElement(payload.decodeToString()).jsonObject }.getOrElse { throw SignInException(Problem.UNEXPECTED) }
}

// OpenID Connect Core 1.0 section 3.1.3.7
// TS 33.180 clause B.2.1.3
fun mcpttIdOf(idToken: String, issuer: String, clientId: String, nonce: String?, now: Long): String {
    val c = claims(idToken)
    val aud = when (val a = c["aud"]) {
        is JsonArray -> a.map { it.jsonPrimitive.content }
        is JsonPrimitive -> listOf(a.content)
        else -> emptyList()
    }
    val exp = (c["exp"] as? JsonPrimitive)?.longOrNull ?: 0
    return when {
        c.text("iss") != issuer -> throw SignInException(Problem.UNEXPECTED, "ID token issuer")
        clientId !in aud -> throw SignInException(Problem.UNEXPECTED, "ID token audience")
        nonce != null && c.text("nonce") != nonce -> throw SignInException(Problem.UNEXPECTED, "ID token nonce")
        exp < now -> throw SignInException(Problem.UNEXPECTED, "ID token expired")
        else -> c.text("mcptt_id").ifEmpty { throw SignInException(Problem.NO_MCPTT_ID) }
    }
}

private fun JsonObject.text(name: String): String = (this[name] as? JsonPrimitive)?.takeIf { it.isString }?.content.orEmpty()

fun form(vararg fields: Pair<String, String>): String =
    fields.joinToString("&") { (k, v) -> "${URLEncoder.encode(k, "UTF-8")}=${URLEncoder.encode(v, "UTF-8")}" }

internal fun http(url: String, body: String? = null): String {
    val c = URL(requireHttps(url)).openConnection() as HttpURLConnection
    try {
        c.connectTimeout = TIMEOUT_MS
        c.readTimeout = TIMEOUT_MS
        c.instanceFollowRedirects = false
        c.setRequestProperty("Accept", "application/json")
        if (body != null) {
            c.requestMethod = "POST"
            c.doOutput = true
            c.setRequestProperty("Content-Type", "application/x-www-form-urlencoded")
            c.outputStream.use { it.write(body.toByteArray()) }
        }
        val code = c.responseCode
        if (code !in 200..299) throw HttpException(code, c.errorStream?.use { s -> String(s.readNBytes(MAX_BODY)) }.orEmpty())
        return c.inputStream.use { s -> String(s.readNBytes(MAX_BODY)) }
    } finally {
        c.disconnect()
    }
}
