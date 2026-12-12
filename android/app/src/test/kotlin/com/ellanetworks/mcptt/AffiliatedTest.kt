package com.ellanetworks.mcptt

import org.junit.Assert.assertEquals
import org.junit.Test

class AffiliatedTest {
    private val impu = "sip:mcptt-15551230001@ims.mnc001.mcc001.3gppnetwork.org"
    private val id = "sip:alice@ims.mnc001.mcc001.3gppnetwork.org"
    private val refused = Status.Failed("the MCPTT server refused $id: check the MCPTT ID")

    @Test
    fun acceptedRegisters() {
        assertEquals(Status.Registered(impu), affiliated(Status.Registering, impu, 200, id))
        assertEquals(Status.Registered(impu), affiliated(refused, impu, 200, id))
    }

    @Test
    fun unknownOrOtherUserIsRefused() {
        assertEquals(refused, affiliated(Status.Registering, impu, 404, id))
        assertEquals(refused, affiliated(Status.Registering, impu, 403, id))
        assertEquals(refused, affiliated(Status.Registered(impu), impu, 404, id))
    }

    @Test
    fun transientFailureKeepsTheStatus() {
        assertEquals(Status.Registered(impu), affiliated(Status.Registering, impu, 0, id))
        assertEquals(Status.Registered(impu), affiliated(Status.Registering, impu, 408, id))
        assertEquals(refused, affiliated(refused, impu, 0, id))
        assertEquals(refused, affiliated(refused, impu, 503, id))
    }
}
