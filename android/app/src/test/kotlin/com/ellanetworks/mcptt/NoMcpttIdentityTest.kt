package com.ellanetworks.mcptt

import com.ellanetworks.mcptt.platform.Identities
import org.junit.Assert.assertEquals
import org.junit.Test

class NoMcpttIdentityTest {
    private val domain = "ims.mnc001.mcc001.3gppnetwork.org"
    private val fallback = Identities.fromImsi("001010000000005", 2)

    @Test
    fun namesTheEmptyIsimFile() {
        assertEquals("no MCPTT identity: the ISIM's EF_IMPI is empty", noMcpttIdentity(fallback.copy(isimMissing = "EF_IMPI")))
        assertEquals("no MCPTT identity: the ISIM's EF_DOMAIN is empty", noMcpttIdentity(fallback.copy(isimMissing = "EF_DOMAIN")))
        assertEquals("no MCPTT identity: the ISIM's EF_IMPU is empty", noMcpttIdentity(fallback.copy(isimMissing = "EF_IMPU")))
    }

    @Test
    fun noIsim() {
        assertEquals("no MCPTT identity: the SIM has no ISIM", noMcpttIdentity(fallback.copy(isimMissing = Identities.NO_ISIM)))
    }

    @Test
    fun isimWithoutMcpttImpu() {
        val ids = Identities("001010000000005@$domain", listOf("sip:+15551230001@$domain"), domain, isim = true)
        assertEquals("no MCPTT identity: the ISIM's EF_IMPU lacks sip:mcptt-<MSISDN>@<domain>", noMcpttIdentity(ids))
    }
}
