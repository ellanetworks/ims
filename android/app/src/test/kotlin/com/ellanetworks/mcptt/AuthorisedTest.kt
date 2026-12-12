package com.ellanetworks.mcptt

import com.ellanetworks.mcptt.session.Event
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import kotlin.time.Duration.Companion.seconds

class AuthorisedTest {
    private val impu = "sip:mcptt-15551230001@ims.mnc001.mcc001.3gppnetwork.org"
    private val out = Status.SignedOut(impu)

    @Test
    fun signInAffiliates() {
        assertEquals(Status.Registering, authorised(out, impu, Event.Authorisation(true, 200, null, null), affiliating = true))
        assertEquals(Status.Registered(impu), authorised(out, impu, Event.Authorisation(true, 200, null, null), affiliating = false))
    }

    @Test
    fun refreshKeepsTheStatus() {
        assertEquals(Status.Registered(impu), authorised(Status.Registered(impu), impu, Event.Authorisation(true, 200, null, null), true))
    }

    @Test
    fun signOffAndRefusalSignOut() {
        assertEquals(out, authorised(Status.Registered(impu), impu, Event.Authorisation(false, 200, null, null), true))
        assertEquals(out, authorised(Status.Registered(impu), impu, Event.Authorisation(false, 403, "101 service authorisation failed", null), true))
    }

    @Test
    fun otherFailuresFail() {
        assertEquals(Status.Failed("sign-in: 500"), authorised(out, impu, Event.Authorisation(false, 500, null, null), true))
        assertEquals(Status.Failed("sign-in: timeout"), authorised(out, impu, Event.Authorisation(false, 0, null, "timeout"), true))
    }

    @Test
    fun signInAfterAFailure() {
        val failed = Status.Failed("sign-in: 500")
        assertEquals(Status.Registering, authorised(failed, impu, Event.Authorisation(true, 200, null, null), affiliating = true))
        assertEquals(Status.Registered(impu), authorised(failed, impu, Event.Authorisation(true, 200, null, null), affiliating = false))
    }

    @Test
    fun retriesAfterTheServerAsks() {
        val busy = Event.Authorisation(false, 500, null, null, 5.seconds)
        assertEquals(5.seconds, authorisationRetry(busy, 0))
        assertEquals(60.seconds, authorisationRetry(busy.copy(retryAfter = 3600.seconds), 0))
        assertEquals(5.seconds, authorisationRetry(busy.copy(status = 503), 4))
        assertNull(authorisationRetry(busy, 5))
        assertNull(authorisationRetry(busy.copy(retryAfter = 0.seconds), 0))
        assertNull(authorisationRetry(busy.copy(status = 403), 0))
        assertNull(authorisationRetry(Event.Authorisation(true, 200, null, null, 5.seconds), 0))
    }
}
