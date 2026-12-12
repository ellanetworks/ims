package com.ellanetworks.mcptt

import android.content.Context
import android.telephony.SubscriptionManager
import android.telephony.TelephonyManager
import android.util.Log
import androidx.datastore.core.DataStore
import com.ellanetworks.mcptt.auth.Problem
import com.ellanetworks.mcptt.auth.SignIn
import com.ellanetworks.mcptt.call.CallOps
import com.ellanetworks.mcptt.call.Calls
import com.ellanetworks.mcptt.call.PttController
import com.ellanetworks.mcptt.go.mobile.Mobile
import com.ellanetworks.mcptt.go.mobile.Session
import com.ellanetworks.mcptt.media.AmrWb
import com.ellanetworks.mcptt.platform.AccessNetwork
import com.ellanetworks.mcptt.platform.Alarms
import com.ellanetworks.mcptt.platform.AndroidPlatform
import com.ellanetworks.mcptt.platform.Cellular
import com.ellanetworks.mcptt.platform.CellularNetwork
import com.ellanetworks.mcptt.platform.Identities
import com.ellanetworks.mcptt.platform.Ipsec
import com.ellanetworks.mcptt.platform.Isim
import com.ellanetworks.mcptt.session.Event
import com.ellanetworks.mcptt.session.Settings
import com.ellanetworks.mcptt.settings.UserSettings
import com.ellanetworks.mcptt.settings.withClientId
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineExceptionHandler
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.catch
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerializationException
import java.net.Inet6Address
import java.net.InetAddress
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

sealed interface Status {
    data object Stopped : Status

    data class Unconfigured(val missing: List<String>) : Status

    data object NoNetwork : Status

    data object Registering : Status

    data class Registered(val impu: String) : Status

    data class SignedOut(val impu: String) : Status

    data class Failed(val error: String) : Status

    data object Rejected : Status
}

data class LogLine(val level: Int, val text: String)

class Sessions(private val context: Context, private val store: DataStore<UserSettings>, private val signIn: SignIn) {
    private val scope = CoroutineScope(
        SupervisorJob() + Dispatchers.Default + CoroutineExceptionHandler { _, e -> fail(e) },
    )
    private val tm = context.getSystemService(TelephonyManager::class.java)
        .createForSubscriptionId(SubscriptionManager.getDefaultDataSubscriptionId())
    private val network = CellularNetwork(context)
    private val accessNetwork = AccessNetwork(context, tm)
    private val ipsec = Ipsec(context)
    private val alarms = Alarms(context)

    private val state = MutableStateFlow<Status>(Status.Stopped)
    private val lines = MutableStateFlow<List<LogLine>>(emptyList())

    val status: StateFlow<Status> = state.asStateFlow()
    val log: StateFlow<List<LogLine>> = lines.asStateFlow()

    val debug = MutableStateFlow(false)

    fun setDebug(on: Boolean) {
        debug.value = on
        session?.setLogLevel(if (on) "debug" else "info")
    }

    fun clearLog() {
        lines.value = emptyList()
    }

    val microphone = MutableStateFlow(false)

    val visible = MutableStateFlow(false)

    @Volatile
    private var session: Session? = null

    @Volatile
    private var generation = 0L

    @Volatile
    private var registration: Status = Status.Registering

    @Volatile
    private var online = false

    @Volatile
    private var told: Triple<String, String?, String>? = null

    @Volatile
    private var mcpttId: String? = null

    @Volatile
    private var signingIn = false

    @Volatile
    private var signedIn: Pair<String, String>? = null

    @Volatile
    private var affiliating = false

    @Volatile
    private var refused = false

    @Volatile
    private var authorisationRetries = 0

    private val lock = Mutex()

    @Volatile
    private var impu: String? = null

    private val runs = Runs(scope, ::running)

    val calls = Calls(context, Ops(), self = { mcpttId }, recordable = { microphone.value || visible.value })

    val ptt = PttController(calls::talk, calls::release) { id -> calls.current.value.any { it.id == id } }

    init {
        scope.launch {
            store.data.catch { onLog(LEVEL_ERROR, "settings: $it") }.collect { calls.tones = it.tones }
        }
    }

    private inner class Ops : CallOps {
        private fun s() = session ?: error("no session")

        override fun place(id: String, group: String) = s().call(id, group)
        override fun accept(id: String) = quietly { it.accept(id) }
        override fun decline(id: String) = quietly { it.decline(id) }
        override fun leave(id: String) = quietly { it.leave(id) }
        override fun press(id: String) = quietly { it.pressPTT(id) }
        override fun release(id: String) = quietly { it.releasePTT(id) }
        override fun nextSpeech(id: String): ByteArray = session?.nextSpeech(id) ?: AmrWb.NO_DATA
        override fun sendSpeech(id: String, frame: ByteArray) = quietly { it.sendSpeech(id, frame) }

        private fun quietly(f: (Session) -> Unit) {
            val s = session ?: return
            try {
                f(s)
            } catch (_: Exception) {
            }
        }
    }

    fun start() = runs.start()

    fun stop() = runs.stop()

    fun hasCarrierPrivileges(): Boolean = tm.hasCarrierPrivileges()

    fun woken(id: Long) {
        session?.woken(id)
    }

    private suspend fun running() {
        try {
            network.start()
            accessNetwork.start()
            run()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            fail(e)
            awaitCancellation()
        } finally {
            withContext(NonCancellable + Dispatchers.IO) {
                close()
                network.stop()
                accessNetwork.stop()
                state.value = Status.Stopped
            }
        }
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    private suspend fun run() {
        store.withClientId()
        store.data.map { it.session() }
            .distinctUntilChanged()
            .collectLatest { configured -> coroutineScope { session(configured) } }
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    private suspend fun CoroutineScope.session(configured: UserSettings) {
        withContext(Dispatchers.IO) { lock.withLock { close() } }
        var user = configured
        signingIn = user.signIn
        signedIn = null
        refused = false
        authorisationRetries = 0
        if (user.signIn) {
            val t = signIn.fresh(user.issuer, user.identityProviderClientId)
            signedIn = t?.let { it.mcpttId to it.accessToken }
            user = user.copy(mcpttId = t?.mcpttId.orEmpty())
            launch { refresh(user) }
            launch { follow(user) }
        }
        if (user.missing.isNotEmpty()) {
            state.value = Status.Unconfigured(user.missing)
            return
        }
        if (!tm.hasCarrierPrivileges()) {
            state.value = Status.Failed(NO_CARRIER_PRIVILEGES)
            return
        }
        val isim = Isim(tm)
        val (ids, imei) = try {
            withContext(Dispatchers.IO) { isim.identities() to isim.imei() }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            fail(e)
            return
        }
        val impu = ids.mcpttImpu ?: run {
            state.value = Status.Failed(noMcpttIdentity(ids))
            return
        }
        combine(network.current, accessNetwork.current) { n, ani -> n to ani }
            .distinctUntilChanged()
            .collectLatest { (n, ani) ->
                try {
                    withContext(Dispatchers.IO) { lock.withLock { onNetwork(user, ids, impu, imei, n, ani) } }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    fail(e)
                }
            }
    }

    // TS 33.180 clause B.5
    @OptIn(ExperimentalCoroutinesApi::class)
    private suspend fun refresh(user: UserSettings) {
        signIn.current.collectLatest { t ->
            if (!t.of(user.issuer, user.identityProviderClientId) || t.expiresAt == 0L) return@collectLatest
            while (true) {
                val wait = (t.expiresAt - REFRESH_MARGIN_S) * 1000 - System.currentTimeMillis()
                delay(wait.coerceAtLeast(REFRESH_RETRY_MS))
                signIn.fresh(user.issuer, user.identityProviderClientId)
            }
        }
    }

    // TS 24.379 clause 7.2.2
    // TS 33.180 clause 5.1.3.2.1
    private suspend fun follow(user: UserSettings) {
        signIn.current
            .map { t -> if (t.of(user.issuer, user.identityProviderClientId)) t.mcpttId to t.accessToken else null }
            .distinctUntilChanged()
            .collect { who ->
                withContext(Dispatchers.IO) {
                    lock.withLock {
                        val before = signedIn
                        if (who == before) return@withLock
                        signedIn = who
                        mcpttId = who?.first
                        authorisationRetries = 0
                        val s = session ?: return@withLock
                        when {
                            who == null -> s.signOut()

                            !refused && before?.first == who.first -> s.setToken(who.second)

                            else -> {
                                refused = false
                                s.signIn(who.first, who.second)
                            }
                        }
                    }
                }
            }
    }

    private fun fail(e: Throwable) {
        onLog(LEVEL_ERROR, "session: $e")
        val privileges = e is SecurityException && !runCatching { tm.hasCarrierPrivileges() }.getOrDefault(false)
        state.value = Status.Failed(if (privileges) NO_CARRIER_PRIVILEGES else e.message ?: e.toString())
    }

    @Synchronized
    private fun publish(registration: Status = this.registration, online: Boolean = this.online) {
        this.registration = registration
        this.online = online
        state.value = shown(registration, online)
    }

    private fun onNetwork(user: UserSettings, ids: Identities, impu: String, imei: String, n: Cellular?, ani: String) {
        if (n == null) {
            if (session == null) state.value = Status.NoNetwork else publish(online = false)
            return
        }
        val pcscf = pcscf(user, ids, n) ?: run {
            state.value = Status.Failed("no P-CSCF: set one, or provision the ISIM's")
            return
        }
        val local = n.local(pcscf.address) ?: run {
            state.value = Status.Failed("no address of the P-CSCF's family on the cellular network")
            return
        }
        val handle = n.network.networkHandle.toString()
        val s = session
        if (s != null) {
            if (registration == Status.Rejected) return
            val now = Triple(handle, local.hostAddress, pcscf.text)
            try {
                s.setNetwork(handle, local.hostAddress, pcscf.text, ani)
                publish(if (now != told) Status.Registering else registration, online = true)
                told = now
                return
            } catch (e: Exception) {
                onLog(LEVEL_ERROR, "set network: $e")
                close()
            }
        }
        val settings = Settings(
            impi = ids.impi, impu = impu, homeDomain = ids.homeDomain,
            imei = imei,
            pcscf = pcscf.text, network = handle, local = requireNotNull(local.hostAddress), accessNetworkInfo = ani,
            mcpttId = signedIn?.first ?: user.mcpttId, clientId = user.clientId, participatingPsi = user.participatingPsi,
            groups = user.groups, accessToken = signedIn?.second.orEmpty(), signIn = user.signIn,
            logLevel = if (debug.value) Settings.LogLevel.DEBUG else Settings.LogLevel.INFO,
        )
        val gen = ++generation
        val platform = AndroidPlatform(
            network = { network.current.value },
            isim = Isim(tm),
            hasIsim = ids.isim,
            ipsec = ipsec,
            alarms = alarms,
            onEvent = { onEvent(gen, it) },
            onLog = ::onLog,
        )
        publish(Status.Registering, online = true)
        told = Triple(handle, local.hostAddress, pcscf.text)
        mcpttId = signedIn?.first ?: user.mcpttId
        affiliating = user.groups.isNotEmpty()
        try {
            session = Mobile.newSession(platform, settings.toJson()).also { it.start() }
        } catch (e: Exception) {
            state.value = Status.Failed(e.message ?: e.toString())
        }
    }

    // TS 24.229 clause 9.2.1
    private fun pcscf(user: UserSettings, ids: Identities, n: Cellular): Pcscf? {
        val configured = user.pcscf.ifBlank { ids.pcscfs.firstOrNull() } ?: return null
        val (host, port) = hostPort(configured) ?: return null
        val addr = runCatching { n.network.getAllByName(host).first() }.getOrNull() ?: return null
        return Pcscf(addr, port)
    }

    private data class Pcscf(val address: InetAddress, val port: Int) {
        val text: String
            get() = if (address is Inet6Address) "[${address.hostAddress}]:$port" else "${address.hostAddress}:$port"
    }

    private fun close() {
        val s = session ?: return
        session = null
        generation++
        told = null
        impu = null
        registration = Status.Registering
        calls.clear()
        s.stop()
    }

    private fun onEvent(gen: Long, text: String) {
        val e = try {
            Event.decode(text)
        } catch (e: SerializationException) {
            onLog(LEVEL_ERROR, "event $text: ${e.message}")
            return
        }
        onLog(LEVEL_INFO, "event $e")
        if (gen != generation) return
        when (e) {
            is Event.Registered -> {
                impu = e.impu
                publish(
                    when {
                        signingIn && signedIn == null -> Status.SignedOut(e.impu)
                        affiliating -> Status.Registering
                        else -> Status.Registered(e.impu)
                    },
                )
            }

            is Event.Authorisation -> {
                if (e.status == 403) scope.launch { signIn.signOut(Problem.NOT_AUTHORISED) }
                refused = !e.signedIn && e.status !in 200..299
                retryAuthorisation(gen, e)
                impu?.let { publish(authorised(registration, it, e, affiliating)) }
            }

            is Event.RegistrationFailed -> publish(Status.Failed(e.error))

            is Event.Deregistered -> {
                impu = null
                publish(Status.Registering)
            }

            is Event.Stopped -> if (e.reason == Event.StopReason.REJECTED) publish(Status.Rejected)

            is Event.OfCall -> calls.event(e)

            is Event.Affiliation -> impu?.let { publish(affiliated(registration, it, e.status, mcpttId.orEmpty())) }
        }
    }

    // RFC 3261 section 20.33
    private fun retryAuthorisation(gen: Long, e: Event.Authorisation) {
        if (e.signedIn || e.status in 200..299) {
            authorisationRetries = 0
            return
        }
        val wait = authorisationRetry(e, authorisationRetries) ?: return
        val who = signedIn?.first ?: return
        authorisationRetries++
        scope.launch {
            delay(wait)
            withContext(Dispatchers.IO) {
                lock.withLock {
                    val current = signedIn ?: return@withLock
                    if (gen != generation || current.first != who || !refused) return@withLock
                    refused = false
                    session?.signIn(current.first, current.second)
                }
            }
        }
    }

    private fun onLog(level: Int, text: String) {
        val priority = when {
            level >= LEVEL_ERROR -> Log.ERROR
            level >= LEVEL_WARN -> Log.WARN
            level >= LEVEL_INFO -> Log.INFO
            else -> Log.DEBUG
        }
        Log.println(priority, TAG, text)
        lines.update { (it + LogLine(level, text)).takeLast(MAX_LINES) }
    }

    private companion object {
        const val TAG = "EllaMcptt"
        const val MAX_LINES = 500
        const val REFRESH_MARGIN_S = 60L
        const val REFRESH_RETRY_MS = 30_000L
        const val LEVEL_INFO = 0
        const val LEVEL_WARN = 4
        const val LEVEL_ERROR = 8
        const val NO_CARRIER_PRIVILEGES = "no carrier privileges: the SIM's rules (ARA-M) lack the app's certificate"
    }
}

internal fun noMcpttIdentity(ids: Identities): String = when (val missing = ids.isimMissing) {
    null -> "no MCPTT identity: the ISIM's EF_IMPU lacks sip:mcptt-<MSISDN>@<domain>"
    Identities.NO_ISIM -> "no MCPTT identity: the SIM has no ISIM"
    else -> "no MCPTT identity: the ISIM's $missing is empty"
}

// TS 24.379 clause 9.2.1.2
internal fun affiliated(registration: Status, impu: String, status: Int, mcpttId: String): Status = when {
    status == 403 || status == 404 -> Status.Failed("the MCPTT server refused $mcpttId: check the MCPTT ID")
    status in 200..299 -> Status.Registered(impu)
    registration == Status.Registering -> Status.Registered(impu)
    else -> registration
}

// TS 24.379 clause 7.2.2
internal fun authorised(registration: Status, impu: String, e: Event.Authorisation, affiliating: Boolean): Status = when {
    e.signedIn && (registration is Status.SignedOut || registration is Status.Failed) ->
        if (affiliating) Status.Registering else Status.Registered(impu)

    e.signedIn -> registration

    e.status in 200..299 || e.status == 403 -> Status.SignedOut(impu)

    else -> Status.Failed("sign-in: ${e.error ?: e.status.toString()}")
}

private const val MAX_AUTHORISATION_RETRIES = 5

private val MAX_AUTHORISATION_RETRY_AFTER = 60.seconds

// TS 24.379 clause 7.2.2
// RFC 3261 section 20.33
internal fun authorisationRetry(e: Event.Authorisation, attempts: Int): Duration? = when {
    e.signedIn || (e.status != 500 && e.status != 503) -> null
    e.retryAfter <= Duration.ZERO || attempts >= MAX_AUTHORISATION_RETRIES -> null
    else -> e.retryAfter.coerceAtMost(MAX_AUTHORISATION_RETRY_AFTER)
}

internal fun shown(registration: Status, online: Boolean): Status = if (online || registration == Status.Rejected) registration else Status.NoNetwork

internal class Runs(private val scope: CoroutineScope, private val body: suspend () -> Unit) {
    private var job: Job? = null
    private var last: Job? = null

    @Synchronized
    fun start() {
        if (job != null) return
        val previous = last
        val done = Job()
        last = done
        job = scope.launch {
            withContext(NonCancellable) { previous?.join() }
            ensureActive()
            body()
        }.apply {
            invokeOnCompletion { if (previous == null) done.complete() else previous.invokeOnCompletion { done.complete() } }
        }
    }

    @Synchronized
    fun stop() {
        job?.cancel()
        job = null
    }
}

private const val SIP_PORT = 5060

// RFC 3261 section 19.1.2
internal fun hostPort(s: String): Pair<String, Int>? {
    val t = s.trim()
    Regex("""\[([^\]]+)](?::(\d{1,5}))?""").matchEntire(t)?.let {
        return it.groupValues[1] to (it.groupValues[2].toIntOrNull() ?: SIP_PORT)
    }
    if (t.count { it == ':' } > 1) return t to SIP_PORT
    val parts = t.split(":")
    val port = if (parts.size == 2) parts[1].toIntOrNull()?.takeIf { it in 1..65535 } ?: return null else SIP_PORT
    return parts[0].takeIf(String::isNotEmpty)?.let { it to port }
}
