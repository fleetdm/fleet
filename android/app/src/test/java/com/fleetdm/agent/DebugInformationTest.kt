package com.fleetdm.agent

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class DebugInformationTest {
    @Test
    fun `copied certificate states drop subject and issuer but keep key details`() {
        val states: CertificateStateMap = mapOf(
            1 to CertificateState(
                alias = "wifi-cert",
                status = CertificateStatus.INSTALLED,
                keyAlgorithm = "RSA",
                keySize = 4096,
                csrSignatureAlgorithm = "SHA256withRSA",
                signatureAlgorithm = "SHA256WITHRSA",
                subject = "CN=host-uuid-1234,O=Acme",
                issuer = "CN=Acme Issuing CA",
            ),
        )

        val copied = states.withoutDistinguishedNames()[1]!!

        assertNull(copied.subject)
        assertNull(copied.issuer)
        assertEquals(states[1]!!.copy(subject = null, issuer = null), copied)
    }
}
