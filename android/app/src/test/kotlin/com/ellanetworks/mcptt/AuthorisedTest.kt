package com.ellanetworks.mcptt

import com.ellanetworks.mcptt.session.Event
import org.junit.Assert.assertEquals
import org.junit.Test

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
}
