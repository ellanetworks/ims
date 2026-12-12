package com.ellanetworks.mcptt.auth

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.core.net.toUri
import androidx.datastore.core.DataStore
import androidx.datastore.core.DataStoreFactory
import androidx.datastore.core.Serializer
import androidx.datastore.core.handlers.ReplaceFileCorruptionHandler
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File
import java.io.InputStream
import java.io.OutputStream

private const val REFRESH_MARGIN_S = 60L

private class JsonSerializer<T>(override val defaultValue: T, private val decode: (String) -> T, private val encode: (T) -> String) : Serializer<T> {
    override suspend fun readFrom(input: InputStream): T = decode(input.readBytes().decodeToString())

    override suspend fun writeTo(t: T, output: OutputStream) = output.write(encode(t).encodeToByteArray())
}

private fun <T> store(file: File, default: T, decode: (String) -> T, encode: (T) -> String): DataStore<T> = DataStoreFactory.create(
    serializer = JsonSerializer(default, decode, encode),
    produceFile = { file },
    corruptionHandler = ReplaceFileCorruptionHandler { default },
)

class SignIn internal constructor(
    dir: File,
    private val fetch: (String, String?) -> String = ::http,
    private val clock: () -> Long = { System.currentTimeMillis() / 1000 },
) {
    constructor(context: Context) : this(File(context.filesDir, "datastore"))

    private val tokens: DataStore<Tokens> = store(
        File(dir, "tokens.json"),
        Tokens(),
        { oidcJson.decodeFromString(Tokens.serializer(), it) },
        { oidcJson.encodeToString(Tokens.serializer(), it) },
    )
    private val pending: DataStore<Pending?> = store(
        File(dir, "sign-in.json"),
        null,
        { it.takeIf(String::isNotBlank)?.let { p -> oidcJson.decodeFromString(Pending.serializer(), p) } },
        { it?.let { p -> oidcJson.encodeToString(Pending.serializer(), p) }.orEmpty() },
    )

    private val lock = Mutex()
    private val failure = MutableStateFlow<Problem?>(null)

    val current: Flow<Tokens> = tokens.data
    val error: StateFlow<Problem?> = failure.asStateFlow()

    suspend fun begin(issuer: String, clientId: String): Intent = try {
        failure.value = null
        val iss = requireHttps(issuer.trim().trimEnd('/'), Problem.NOT_HTTPS)
        val endpoints = withContext(Dispatchers.IO) { discover(iss) }
        val p = pending(iss, clientId.trim(), endpoints)
        pending.updateData { p }
        Intent(Intent.ACTION_VIEW, authorizationUrl(p).toUri()).addCategory(Intent.CATEGORY_BROWSABLE).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    } catch (e: Exception) {
        failure.value = problemOf(e)
        throw e
    }

    // RFC 6749 section 4.1.2
    // RFC 6749 section 4.1.3
    suspend fun complete(redirect: Uri) {
        val p = pending.data.first()
        pending.updateData { null }
        try {
            if (p == null || redirect.getQueryParameter("state") != p.state) throw SignInException(Problem.UNEXPECTED, "state")
            redirect.getQueryParameter("error")?.let { throw SignInException(Problem.REFUSED, it) }
            val code = redirect.getQueryParameter("code") ?: throw SignInException(Problem.UNEXPECTED, "code")
            val body = withContext(Dispatchers.IO) {
                fetch(
                    p.endpoints.token,
                    form(
                        "grant_type" to "authorization_code",
                        "code" to code,
                        "redirect_uri" to REDIRECT_URI,
                        "client_id" to p.clientId,
                        "code_verifier" to p.verifier,
                    ),
                )
            }
            val t = tokensOf(p, body, clock())
            tokens.updateData { t }
            failure.value = null
        } catch (e: HttpException) {
            failure.value = if (e.code == 400 || e.code == 401) Problem.REFUSED else Problem.UNEXPECTED
        } catch (e: Exception) {
            failure.value = problemOf(e)
        }
    }

    // TS 33.180 clause B.5
    suspend fun fresh(issuer: String, clientId: String, force: Boolean = false): Tokens? = lock.withLock {
        val t = tokens.data.first()
        if (!t.of(issuer, clientId)) return null
        if (!force && (t.expiresAt == 0L || clock() < t.expiresAt - REFRESH_MARGIN_S)) return t
        if (t.refreshToken.isEmpty()) return signedOut()
        val endpoints = try {
            withContext(Dispatchers.IO) { discover(issuer) }
        } catch (e: Exception) {
            failure.value = problemOf(e)
            return t.takeIf { clock() < it.expiresAt }
        }
        val body = try {
            withContext(Dispatchers.IO) {
                fetch(endpoints.token, form("grant_type" to "refresh_token", "refresh_token" to t.refreshToken, "client_id" to clientId))
            }
        } catch (e: HttpException) {
            if (e.code == 400 || e.code == 401) return signedOut()
            failure.value = Problem.UNEXPECTED
            return t.takeIf { clock() < it.expiresAt }
        } catch (e: Exception) {
            failure.value = problemOf(e)
            return t.takeIf { clock() < it.expiresAt }
        }
        val p = Pending(issuer, clientId, endpoints, verifier = "", state = "", nonce = "")
        val next = try {
            tokensOf(p, body, clock(), previous = t)
        } catch (_: SignInException) {
            return signedOut()
        }
        tokens.updateData { next }
        next
    }

    private fun discover(issuer: String): Endpoints {
        val body = try {
            fetch("$issuer/.well-known/openid-configuration", null)
        } catch (_: HttpException) {
            throw SignInException(Problem.NOT_A_PROVIDER)
        }
        return discovery(issuer, body)
    }

    private suspend fun signedOut(): Tokens? {
        failure.value = Problem.EXPIRED
        tokens.updateData { Tokens() }
        return null
    }

    fun report(problem: Problem) {
        failure.value = problem
    }

    suspend fun signOut(problem: Problem? = null) {
        failure.value = problem
        tokens.updateData { Tokens() }
    }
}
