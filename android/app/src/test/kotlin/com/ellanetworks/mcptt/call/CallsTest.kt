package com.ellanetworks.mcptt.call

import android.Manifest
import android.app.Application
import android.os.ParcelUuid
import android.telecom.DisconnectCause
import androidx.core.telecom.CallAttributesCompat
import androidx.core.telecom.CallControlResult
import androidx.core.telecom.CallControlScope
import androidx.core.telecom.CallEndpointCompat
import com.ellanetworks.mcptt.media.Audio
import com.ellanetworks.mcptt.media.Cues
import com.ellanetworks.mcptt.media.SpeechIn
import com.ellanetworks.mcptt.media.SpeechOut
import com.ellanetworks.mcptt.session.Event
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.util.Collections
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlin.coroutines.CoroutineContext

private const val GROUP = "sip:fire@mcptt.example"

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class CallsTest {
    private val ops = FakeOps()
    private val telecom = FakeTelecom()
    private val cues = FakeCues()
    private val audio = FakeAudio()
    private val ends: MutableList<Ended> = Collections.synchronizedList(mutableListOf())
    private val unrecordable = AtomicInteger()
    private val collector = CoroutineScope(Dispatchers.Default)
    private lateinit var calls: Calls

    @Volatile
    private var recordable = true

    @Before
    fun setUp() {
        val app = RuntimeEnvironment.getApplication()
        shadowOf(app).grantPermissions(Manifest.permission.RECORD_AUDIO)
        calls = Calls(app, ops, self = { "sip:me@mcptt.example" }, recordable = { recordable }, telecom, cues, audio)
        collector.launch(start = CoroutineStart.UNDISPATCHED) { calls.ended.collect { ends += it } }
        collector.launch(start = CoroutineStart.UNDISPATCHED) { calls.unrecordable.collect { unrecordable.incrementAndGet() } }
    }

    @After
    fun tearDown() {
        calls.clear()
        collector.cancel()
    }

    @Test
    fun answeredByTelecom() {
        calls.event(Event.Incoming("in-1", GROUP, "sip:alice@mcptt.example", manual = true))
        val added = telecom.await()
        runBlocking { added.onAnswer(CallAttributesCompat.CALL_TYPE_AUDIO_CALL) }
        eventually { "accept in-1" in ops.log }
        calls.event(Event.Established("in-1"))
        eventually { calls.current.value.single().state == CallInfo.State.ACTIVE }
        eventually { audio.playing.get() == 1 }

        assertEquals("in-1", calls.talk(GROUP))
        eventually { "press in-1" in ops.log }
        assertFalse("denied" in cues.log)
    }

    @Test
    fun placesOffTheCallersThread() {
        val placing = CountDownLatch(1)
        ops.placing = placing
        val id = calls.talk(GROUP)
        assertNotNull(id)
        calls.release(id!!)
        assertEquals(CallInfo.State.CALLING, calls.current.value.single().state)
        placing.countDown()
        eventually { ops.log.size == 2 }
        assertEquals(listOf("place $id $GROUP", "release $id"), ops.log.toList())
    }

    @Test
    fun placeFailed() {
        ops.fail = true
        val id = calls.talk(GROUP)
        eventually { ends.isNotEmpty() }
        val e = ends.single()
        assertEquals(id, e.call.id)
        assertEquals(Event.Cause.ERROR, e.cause)
        assertTrue(e.setupFailed)
        assertEquals(listOf("denied"), cues.log.toList())
        assertIdle()
    }

    @Test
    fun rejectedWhileCalling() {
        val id = requireNotNull(calls.talk(GROUP))
        eventually { "place $id $GROUP" in ops.log }
        calls.event(Event.Ended(id, Event.Cause.REJECTED, 480, "client: INVITE rejected"))
        eventually { ends.isNotEmpty() }
        val e = ends.single()
        assertTrue(e.setupFailed)
        assertEquals(480, e.status)
        assertEquals(listOf("denied"), cues.log.toList())
        assertIdle()
    }

    @Test
    fun leftWhileCalling() {
        val id = requireNotNull(calls.talk(GROUP))
        calls.event(Event.Ended(id, Event.Cause.LOCAL, 0, null))
        eventually { ends.isNotEmpty() }
        assertFalse(ends.single().setupFailed)
        assertTrue(cues.log.isEmpty())
    }

    @Test
    fun mandatoryCues() {
        calls.tones = false
        calls.event(Event.Incoming("in-1", GROUP, "sip:alice@mcptt.example", manual = false))
        calls.event(Event.Established("in-1"))
        calls.event(Event.Floor("in-1", Event.Notice.TAKEN, "sip:bob@mcptt.example"))
        calls.event(Event.Floor("in-1", Event.Notice.IDLE, null))
        calls.event(Event.Floor("in-1", Event.Notice.GRANTED, null))
        eventually { "grant" in cues.log }
        calls.event(Event.Floor("in-1", Event.Notice.REVOKED, null))
        calls.event(Event.Floor("in-1", Event.Notice.TIMEOUT, null))
        eventually { cues.log.size == 3 }
        assertEquals(listOf("grant", "revoked", "revoked"), cues.log.toList())
    }

    @Test
    fun permitWaitsForMicrophone() {
        audio.slow = true
        val id = requireNotNull(calls.talk(GROUP))
        calls.event(Event.Established(id))
        calls.event(Event.Floor(id, Event.Notice.GRANTED, null))
        eventually { calls.current.value.single().floor == Event.Notice.GRANTED }
        Thread.sleep(100)
        assertTrue(cues.log.isEmpty())
        audio.record()
        eventually { "grant" in cues.log }
    }

    @Test
    fun noMicrophone() {
        audio.slow = true
        val id = requireNotNull(calls.talk(GROUP))
        calls.event(Event.Established(id))
        calls.event(Event.Floor(id, Event.Notice.GRANTED, null))
        eventually { "release $id" in ops.log }
        assertEquals(listOf("denied"), cues.log.toList())
    }

    @Test
    fun unrecordableNotPlaced() {
        recordable = false
        assertEquals(null, calls.talk(GROUP))
        assertEquals(listOf("denied"), cues.log.toList())
        eventually { unrecordable.get() == 1 }
        Thread.sleep(100)
        assertTrue(ops.log.isEmpty())
        assertTrue(calls.current.value.isEmpty())
        assertEquals(0, audio.capturing.get())
    }

    @Test
    fun unrecordableInACall() {
        recordable = false
        calls.event(Event.Incoming("in-1", GROUP, "sip:alice@mcptt.example", manual = false))
        calls.event(Event.Established("in-1"))
        eventually { audio.playing.get() == 1 }
        calls.event(Event.Floor("in-1", Event.Notice.TAKEN, "sip:alice@mcptt.example"))
        calls.event(Event.Floor("in-1", Event.Notice.IDLE, null))
        eventually { calls.current.value.single().floor == Event.Notice.IDLE }
        assertEquals(0, audio.capturing.get())
        assertEquals(0, unrecordable.get())

        assertEquals(null, calls.talk(GROUP))
        assertEquals("denied", cues.log.last())
        eventually { unrecordable.get() == 1 }
        assertFalse("press in-1" in ops.log)

        recordable = true
        assertEquals("in-1", calls.talk(GROUP))
        eventually { "press in-1" in ops.log }
        assertEquals(1, unrecordable.get())
    }

    @Test
    fun notAllowed() {
        shadowOf(RuntimeEnvironment.getApplication()).denyPermissions(Manifest.permission.RECORD_AUDIO)
        assertEquals(null, calls.talk(GROUP))
        assertEquals(listOf("denied"), cues.log.toList())
        Thread.sleep(100)
        assertEquals(0, unrecordable.get())
        assertTrue(ops.log.isEmpty())
    }

    @Test
    fun endedStopsAudio() {
        val id = requireNotNull(calls.talk(GROUP))
        calls.event(Event.Established(id))
        eventually { audio.capturing.get() == 1 }
        calls.event(Event.Ended(id, Event.Cause.LOCAL, 0, null))
        eventually { calls.current.value.isEmpty() }
        Thread.sleep(100)
        assertEquals(0, audio.capturing.get())
        assertEquals(0, audio.playing.get())
    }

    @Test
    fun endedRemotely() {
        val id = active()
        calls.event(Event.Ended(id, Event.Cause.REMOTE, 0, null))
        assertIdle()
    }

    @Test
    fun endedWhileHeld() {
        val id = active()
        runBlocking { telecom.last.onSetInactive() }
        eventually { audio.capturing.get() == 0 }
        calls.event(Event.Ended(id, Event.Cause.REMOTE, 0, null))
        assertIdle()
    }

    @Test
    fun disconnectedByTelecom() {
        val id = active()
        runBlocking { telecom.last.onDisconnect(DisconnectCause(DisconnectCause.LOCAL)) }
        eventually { "leave $id" in ops.log }
        calls.event(Event.Ended(id, Event.Cause.LOCAL, 0, null))
        assertIdle()
    }

    @Test
    fun endedBeforeTheWarning() {
        val id = active()
        calls.event(Event.Floor(id, Event.Notice.GRANTED, null, duration = 6))
        calls.event(Event.Ended(id, Event.Cause.REMOTE, 0, null))
        assertIdle()
        Thread.sleep(1_500)
        assertFalse("warning" in cues.log)
    }

    @Test
    fun endedBeforeTheMicrophone() {
        audio.slow = true
        val id = requireNotNull(calls.talk(GROUP))
        calls.event(Event.Established(id))
        calls.event(Event.Floor(id, Event.Notice.GRANTED, null))
        calls.event(Event.Ended(id, Event.Cause.REMOTE, 0, null))
        assertIdle()
        Thread.sleep(3_500)
        assertTrue(cues.log.isEmpty())
        assertFalse("release $id" in ops.log)
    }

    @Test
    fun manyCalls() {
        repeat(10) {
            val id = active()
            calls.event(Event.Ended(id, if (it % 2 == 0) Event.Cause.LOCAL else Event.Cause.REMOTE, 0, null))
            assertIdle()
        }
    }

    @Test
    fun emergencyPlacesAnEmergencyCall() {
        val id = requireNotNull(calls.startEmergency(GROUP))
        eventually { ops.log.size == 2 }
        assertEquals(listOf("emergency $id $GROUP", "release $id"), ops.log.toList())
        assertTrue(calls.current.value.single().emergency)
        calls.event(Event.Ended(id, Event.Cause.REJECTED, 403, null))
        eventually { ends.isNotEmpty() }
        val e = ends.single()
        assertTrue(e.setupFailed && e.call.emergency)
        assertEquals(403, e.status)
    }

    @Test
    fun emergencyUpgradesTheCall() {
        val refused = Collections.synchronizedList(mutableListOf<EmergencyRefusal>())
        collector.launch(start = CoroutineStart.UNDISPATCHED) { calls.emergencyRefused.collect { refused += it } }
        val id = active()
        assertEquals(id, calls.startEmergency(GROUP))
        eventually { "upgrade $id" in ops.log }
        calls.emergency(Event.Emergency(id, GROUP, emergency = true, initiator = null, userEmergency = true))
        calls.emergency(Event.Emergency(id, GROUP, emergency = false, initiator = null, userEmergency = false, status = 403))
        eventually { refused.isNotEmpty() }
        assertEquals(EmergencyRefusal(GROUP, cancel = false, status = 403, error = null), refused.single())
        assertEquals("denied", cues.log.last())

        calls.startEmergency(GROUP)
        calls.emergency(Event.Emergency(id, GROUP, emergency = true, initiator = "sip:me@mcptt.example", userEmergency = true, status = 200))
        eventually { calls.emergencies.value.of(GROUP)?.initiator == "sip:me@mcptt.example" }
        assertTrue(calls.emergencies.value.user)
        assertTrue(calls.current.value.single().emergency)

        calls.cancelEmergency(GROUP)
        eventually { "cancel $id" in ops.log }
        calls.emergency(Event.Emergency(id, GROUP, emergency = true, initiator = "sip:me@mcptt.example", userEmergency = false, status = 403))
        eventually { refused.size == 2 }
        assertTrue(refused.last().cancel)
    }

    @Test
    fun emergencyOfTheGroup() {
        val notices = Collections.synchronizedList(mutableListOf<Event.Emergency>())
        collector.launch(start = CoroutineStart.UNDISPATCHED) { calls.emergencyNotices.collect { notices += it } }
        val on = Event.Emergency(null, GROUP, emergency = true, initiator = "sip:alice@mcptt.example", userEmergency = false)
        calls.emergency(on)
        calls.emergency(on)
        eventually { calls.emergencies.value.of(GROUP) != null }
        assertEquals("sip:alice@mcptt.example", calls.emergencies.value.of(GROUP)?.initiator)
        assertFalse(calls.emergencies.value.user)

        calls.cancelEmergency(GROUP)
        eventually { "clear" in ops.log }

        calls.emergency(Event.Emergency(null, GROUP, emergency = false, initiator = null, userEmergency = false))
        eventually { calls.emergencies.value.of(GROUP) == null }
        eventually { notices.size == 2 }
        assertEquals(listOf(true, false), notices.map { it.emergency })
        assertTrue(cues.log.isEmpty())
    }

    @Test
    fun emergencyIncoming() {
        calls.event(Event.Incoming("in-1", GROUP, "sip:alice@mcptt.example", manual = true, emergency = true, initiator = "sip:alice@mcptt.example"))
        eventually { calls.current.value.singleOrNull()?.emergency == true }
        assertEquals("sip:alice@mcptt.example", calls.current.value.single().initiator)
    }

    private fun active(): String {
        val id = requireNotNull(calls.talk(GROUP))
        telecom.await()
        calls.event(Event.Established(id))
        eventually { audio.capturing.get() == 1 && audio.playing.get() == 1 }
        return id
    }

    private fun assertIdle() {
        eventually { calls.current.value.isEmpty() }
        Thread.sleep(100)
        assertEquals("capturing", 0, audio.capturing.get())
        assertEquals("playing", 0, audio.playing.get())
    }

    @Test
    fun newestLast() {
        val ids = (1..20).map { "in-$it" }
        for (id in ids) calls.event(Event.Incoming(id, "sip:g$id@mcptt.example", "sip:alice@mcptt.example", manual = true))
        eventually { calls.current.value.size == ids.size }
        assertEquals(ids, calls.current.value.map { it.id })
    }

    private fun eventually(cond: () -> Boolean) {
        val until = System.nanoTime() + TimeUnit.SECONDS.toNanos(5)
        while (!cond()) {
            check(System.nanoTime() < until) { "timed out" }
            Thread.sleep(5)
        }
    }

    private class FakeOps : CallOps {
        val log: MutableList<String> = Collections.synchronizedList(mutableListOf())

        @Volatile
        var fail = false

        @Volatile
        var placing: CountDownLatch? = null

        override fun place(id: String, group: String) {
            placing?.await(5, TimeUnit.SECONDS)
            if (fail) error("no session")
            log += "place $id $group"
        }

        override fun accept(id: String) {
            log += "accept $id"
        }

        override fun decline(id: String) {
            log += "decline $id"
        }

        override fun leave(id: String) {
            log += "leave $id"
        }

        override fun press(id: String) {
            log += "press $id"
        }

        override fun release(id: String) {
            log += "release $id"
        }

        override fun emergency(id: String, group: String) {
            log += "emergency $id $group"
        }

        override fun setEmergency(id: String, on: Boolean) {
            log += if (on) "upgrade $id" else "cancel $id"
        }

        override fun clearEmergency() {
            log += "clear"
        }

        override fun nextSpeech(id: String) = ByteArray(1)

        override fun sendSpeech(id: String, frame: ByteArray) = Unit
    }

    private class FakeCues : Cues {
        val log: MutableList<String> = Collections.synchronizedList(mutableListOf())

        override fun grant() {
            log += "grant"
        }

        override fun denied() {
            log += "denied"
        }

        override fun free() {
            log += "free"
        }

        override fun warning() {
            log += "warning"
        }

        override fun revoked() {
            log += "revoked"
        }

        override fun lost() {
            log += "lost"
        }
    }

    private class FakeAudio : Audio {
        val playing = AtomicInteger()
        val capturing = AtomicInteger()

        @Volatile
        var slow = false
        private val pending = LinkedBlockingQueue<() -> Unit>()

        fun record() = requireNotNull(pending.poll(5, TimeUnit.SECONDS)) { "no capture started" }()

        override fun playout(next: () -> ByteArray, failed: (String) -> Unit): SpeechOut = object : SpeechOut {
            private var on = false

            override fun start() {
                if (!on) playing.incrementAndGet()
                on = true
            }

            override fun stop() {
                if (on) playing.decrementAndGet()
                on = false
            }
        }

        override fun capture(send: (ByteArray) -> Unit, failed: (String) -> Unit, ready: () -> Unit): SpeechIn = object : SpeechIn {
            override var ready = false

            private var on = false

            override fun start(mode: Int) {
                if (!on) capturing.incrementAndGet()
                on = true
                if (this.ready) return
                val recording = {
                    this.ready = true
                    ready()
                }
                if (slow) pending += recording else recording()
            }

            override fun stop() {
                if (on) capturing.decrementAndGet()
                on = false
                this.ready = false
            }

            override fun send(on: Boolean) = Unit

            override fun mode(mode: Int) = Unit
        }
    }

    class Added(
        val attributes: CallAttributesCompat,
        val onAnswer: suspend (Int) -> Unit,
        val onDisconnect: suspend (DisconnectCause) -> Unit,
        val onSetInactive: suspend () -> Unit,
        val control: FakeControl,
    )

    private class FakeTelecom : Telecom {
        val added = LinkedBlockingQueue<Added>()

        @Volatile
        lateinit var last: Added

        fun await(): Added = requireNotNull(added.poll(5, TimeUnit.SECONDS)) { "no call added" }.also { last = it }

        override suspend fun addCall(
            attributes: CallAttributesCompat,
            onAnswer: suspend (callType: Int) -> Unit,
            onDisconnect: suspend (cause: DisconnectCause) -> Unit,
            onSetActive: suspend () -> Unit,
            onSetInactive: suspend () -> Unit,
            block: CallControlScope.() -> Unit,
        ) = coroutineScope {
            val control = FakeControl(coroutineContext)
            added += Added(attributes, onAnswer, onDisconnect, onSetInactive, control)
            control.block()
        }
    }

    class FakeControl(override val coroutineContext: CoroutineContext) : CallControlScope {
        private val id = ParcelUuid(UUID.randomUUID())

        override fun getCallId() = id

        override suspend fun setActive(): CallControlResult = CallControlResult.Success()

        override suspend fun setInactive(): CallControlResult = CallControlResult.Success()

        override suspend fun answer(callType: Int): CallControlResult = CallControlResult.Success()

        override suspend fun disconnect(disconnectCause: DisconnectCause): CallControlResult = CallControlResult.Success()

        override suspend fun requestEndpointChange(endpoint: CallEndpointCompat): CallControlResult = CallControlResult.Success()

        override val currentCallEndpoint: Flow<CallEndpointCompat> = MutableSharedFlow()
        override val availableEndpoints: Flow<List<CallEndpointCompat>> = MutableStateFlow(emptyList())
        override val isMuted: Flow<Boolean> = MutableStateFlow(false)
    }
}
