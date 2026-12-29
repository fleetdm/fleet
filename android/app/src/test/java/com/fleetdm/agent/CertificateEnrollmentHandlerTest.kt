package com.fleetdm.agent

import com.fleetdm.agent.scep.MockScepClient
import com.fleetdm.agent.testutil.MockCertificateInstaller
import com.fleetdm.agent.testutil.TestCertificateTemplateFactory
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import kotlinx.coroutines.test.runTest

/**
 * Unit tests for CertificateEnrollmentHandler.
 *
 * Tests the business logic without Android framework dependencies.
 */
class CertificateEnrollmentHandlerTest {

    private lateinit var handler: CertificateEnrollmentHandler
    private lateinit var mockScepClient: MockScepClient
    private lateinit var mockInstaller: MockCertificateInstaller

    @Before
    fun setup() {
        mockScepClient = MockScepClient()
        mockInstaller = MockCertificateInstaller()
        handler = CertificateEnrollmentHandler(
            scepClient = mockScepClient,
            certificateInstaller = mockInstaller,
        )
    }

    @After
    fun tearDown() {
        mockScepClient.reset()
        mockInstaller.reset()
    }

    @Test
    fun `handler enrolls with valid certificate template`() = runTest {
        val template = TestCertificateTemplateFactory.create(
            name = "device-cert",
            scepChallenge = "secret123",
            subjectName = "CN=Device123,O=FleetDM",
        )

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify SCEP client was called with correct config and URL
        assertNotNull(mockScepClient.capturedConfig)
        assertEquals(TestCertificateTemplateFactory.DEFAULT_SCEP_URL, mockScepClient.capturedScepUrl)
        assertEquals("secret123", mockScepClient.capturedConfig?.scepChallenge)
        assertEquals("device-cert", mockScepClient.capturedConfig?.name)
        assertEquals("CN=Device123,O=FleetDM", mockScepClient.capturedConfig?.subjectName)

        // Verify success
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Success)
    }

    @Test
    fun `handler installs certificate after successful enrollment`() = runTest {
        val template = TestCertificateTemplateFactory.create(name = "device-cert")

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify certificate installer was called
        assertTrue(mockInstaller.wasInstallCalled)
        assertEquals("device-cert", mockInstaller.capturedAlias)
        assertNotNull(mockInstaller.capturedPrivateKey)
        assertNotNull(mockInstaller.capturedCertificateChain)

        // Verify success
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Success)
        assertEquals("device-cert", (result as CertificateEnrollmentHandler.EnrollmentResult.Success).alias)
    }

    @Test
    fun `handler handles enrollment failure gracefully`() = runTest {
        mockScepClient.shouldThrowEnrollmentException = true

        val template = TestCertificateTemplateFactory.create()

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify certificate installer was NOT called since enrollment failed
        assertFalse(mockInstaller.wasInstallCalled)

        // Verify failure result - enrollment failures are not retryable
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Failure)
        val failure = result as CertificateEnrollmentHandler.EnrollmentResult.Failure
        assertFalse(failure.isRetryable)
        assertEquals(
            "The certificate authority didn't issue the certificate. Check your certificate authority configuration. Mock enrollment failed",
            failure.reason,
        )
    }

    @Test
    fun `handler handles network exception gracefully`() = runTest {
        mockScepClient.shouldThrowNetworkException = true

        val template = TestCertificateTemplateFactory.create()

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify certificate installer was NOT called
        assertFalse(mockInstaller.wasInstallCalled)

        // Verify failure result - network failures are retryable
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Failure)
        val failure = result as CertificateEnrollmentHandler.EnrollmentResult.Failure
        assertTrue(failure.isRetryable)
        assertEquals("Couldn't reach the certificate authority. Mock network error", failure.reason)
    }

    @Test
    fun `handler handles unexpected SCEP exception`() = runTest {
        mockScepClient.shouldSucceed = false

        val template = TestCertificateTemplateFactory.create()

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        assertFalse(mockInstaller.wasInstallCalled)
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Failure)
        val failure = result as CertificateEnrollmentHandler.EnrollmentResult.Failure
        assertFalse(failure.isRetryable)
        assertEquals("Something went wrong while getting the certificate. Mock general error", failure.reason)
    }

    @Test
    fun `handler handles installation failure`() = runTest {
        mockInstaller.shouldSucceed = false

        val template = TestCertificateTemplateFactory.create(name = "device-cert")

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify enrollment succeeded but installation failed - installation failures are not retryable
        assertTrue(mockInstaller.wasInstallCalled)
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Failure)
        val failure = result as CertificateEnrollmentHandler.EnrollmentResult.Failure
        assertFalse(failure.isRetryable)
        assertEquals("Couldn't install the \"device-cert\" certificate on the host.", failure.reason)
    }

    @Test
    fun `handler uses custom key length and signature algorithm`() = runTest {
        val template = TestCertificateTemplateFactory.create(
            keyLength = 3072,
            signatureAlgorithm = "SHA512withRSA",
        )

        handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify config was used correctly
        assertEquals(3072, mockScepClient.capturedConfig?.keyLength)
        assertEquals("SHA512withRSA", mockScepClient.capturedConfig?.signatureAlgorithm)
    }

    @Test
    fun `handler handles IllegalStateException from installer as non-retryable failure`() = runTest {
        mockInstaller.exceptionToThrow = IllegalStateException(
            "CERT_INSTALL delegation not granted to com.fleetdm.agent, current scopes: []",
        )

        val template = TestCertificateTemplateFactory.create(name = "device-cert")

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        assertTrue(mockInstaller.wasInstallCalled)
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Failure)
        val failure = result as CertificateEnrollmentHandler.EnrollmentResult.Failure
        assertFalse(failure.isRetryable)
        assertTrue(failure.reason.contains("CERT_INSTALL delegation not granted"))
        assertTrue(failure.reason.startsWith("Couldn't install the \"device-cert\" certificate on the host."))
    }

    @Test
    fun `handler uses default values for optional parameters`() = runTest {
        val template = TestCertificateTemplateFactory.create()

        handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Verify defaults were used
        assertEquals(4096, mockScepClient.capturedConfig?.keyLength)
        assertEquals("SHA256withRSA", mockScepClient.capturedConfig?.signatureAlgorithm)
    }

    @Test
    fun `handler returns details of the issued certificate`() = runTest {
        mockScepClient.issuerName = "CN=Acme Issuing CA,O=Acme"
        val template = TestCertificateTemplateFactory.create(subjectName = "CN=device-42,O=FleetDM")

        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Success)
        val details = (result as CertificateEnrollmentHandler.EnrollmentResult.Success).details
        assertNotNull(details)
        // The template asks for 4096 bits, but MockScepClient issues a 2048-bit certificate:
        // the key size must come from the issued certificate.
        assertEquals("RSA", details!!.keyAlgorithm)
        assertEquals(2048, details.keySize)
        assertEquals("SHA256withRSA", details.csrSignatureAlgorithm)
        assertTrue(
            "signatureAlgorithm was ${details.signatureAlgorithm}",
            "SHA256withRSA".equals(details.signatureAlgorithm, ignoreCase = true),
        )
        assertEquals("CN=device-42,O=FleetDM", details.subject)
        assertEquals("CN=Acme Issuing CA,O=Acme", details.issuer)
    }

    @Test
    fun `issued certificate details without a certificate keep only the CSR algorithm`() {
        val details = IssuedCertificateDetails.from(null, "SHA256withRSA")

        assertEquals("SHA256withRSA", details.csrSignatureAlgorithm)
        assertNull(details.keyAlgorithm)
        assertNull(details.keySize)
        assertNull(details.signatureAlgorithm)
        assertNull(details.subject)
        assertNull(details.issuer)
    }

    @Test
    fun `handler forwards subjectAlternativeName to SCEP client`() = runTest {
        val san = "DNS=host.example.com, UPN=marko@corp.example.com"
        val template = TestCertificateTemplateFactory.create(subjectAlternativeName = san)
        handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)
        assertEquals(san, mockScepClient.capturedConfig?.subjectAlternativeName)
    }

    @Test
    fun `handler forwards null subjectAlternativeName when absent`() = runTest {
        val template = TestCertificateTemplateFactory.create()
        handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)
        assertNotNull(mockScepClient.capturedConfig)
        assertNull(mockScepClient.capturedConfig?.subjectAlternativeName)
    }
}
