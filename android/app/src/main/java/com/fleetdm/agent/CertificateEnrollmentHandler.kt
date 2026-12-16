package com.fleetdm.agent

import javax.security.auth.x500.X500Principal
import com.fleetdm.agent.scep.ScepCertificateException
import com.fleetdm.agent.scep.ScepClient
import com.fleetdm.agent.scep.ScepCsrException
import com.fleetdm.agent.scep.ScepEnrollmentException
import com.fleetdm.agent.scep.ScepKeyGenerationException
import com.fleetdm.agent.scep.ScepNetworkException
import org.bouncycastle.asn1.x500.X500Name
import java.math.BigInteger
import java.security.PrivateKey
import java.security.PublicKey
import java.security.cert.Certificate
import java.security.cert.X509Certificate
import java.security.interfaces.ECPublicKey
import java.security.interfaces.RSAPublicKey
import java.util.Date

/**
 * Handles certificate enrollment business logic without Android framework dependencies.
 * Can be easily tested without Robolectric.
 */
class CertificateEnrollmentHandler(private val scepClient: ScepClient, private val certificateInstaller: CertificateInstaller) {

    /**
     * Interface for certificate installation - allows different implementations
     * (production uses DevicePolicyManager, tests use mocks).
     */
    interface CertificateInstaller {
        fun installCertificate(alias: String, privateKey: PrivateKey, certificateChain: Array<Certificate>): Boolean
    }

    /**
     * Result of enrollment operation.
     */
    sealed class EnrollmentResult {
        data class Success(
            val alias: String,
            val notAfter: Date?,
            val notBefore: Date?,
            val serialNumber: BigInteger?,
            val details: IssuedCertificateDetails? = null,
        ) : EnrollmentResult()
        data class Failure(val reason: String, val exception: Exception? = null, val isRetryable: Boolean = false) : EnrollmentResult()
        data class PermanentlyFailed(val alias: String) : EnrollmentResult()
    }

    /**
     * Main enrollment flow: parse config, enroll via SCEP, install certificate.
     */
    suspend fun handleEnrollment(config: GetCertificateTemplateResponse, scepUrl: String): EnrollmentResult = try {
        // Perform SCEP enrollment
        val result = scepClient.enroll(config, scepUrl)

        // Install certificate
        val installed = certificateInstaller.installCertificate(
            config.name,
            result.privateKey,
            result.certificateChain.toTypedArray(),
        )

        if (installed) {
            EnrollmentResult.Success(
                alias = config.name,
                notAfter = result.notAfter,
                notBefore = result.notBefore,
                serialNumber = result.serialNumber,
                details = IssuedCertificateDetails.from(
                    result.certificateChain.firstOrNull() as? X509Certificate,
                    config.signatureAlgorithm,
                ),
            )
        } else {
            EnrollmentResult.Failure("Couldn't install the \"${config.name}\" certificate on the host.")
        }
    } catch (e: ScepEnrollmentException) {
        // SCEP server rejected enrollment (e.g., PENDING status, invalid challenge)
        EnrollmentResult.Failure(
            "The certificate authority didn't issue the certificate. Check your certificate authority configuration. ${e.message}",
            e,
            isRetryable = false,
        )
    } catch (e: ScepNetworkException) {
        // Network communication failure - likely transient, can retry
        EnrollmentResult.Failure("Couldn't reach the certificate authority. ${e.message}", e, isRetryable = true)
    } catch (e: ScepCertificateException) {
        // Certificate validation or processing failed
        EnrollmentResult.Failure("Couldn't process the certificate. ${e.message}", e, isRetryable = false)
    } catch (e: ScepKeyGenerationException) {
        // Key generation failed - device cryptography issue
        EnrollmentResult.Failure("Couldn't generate a private key for the certificate on the host. ${e.message}", e, isRetryable = false)
    } catch (e: ScepCsrException) {
        // CSR creation failed - likely configuration issue
        EnrollmentResult.Failure("Couldn't create the certificate signing request (CSR). ${e.message}", e, isRetryable = false)
    } catch (e: IllegalArgumentException) {
        // Configuration validation failed
        EnrollmentResult.Failure("The certificate's configuration isn't valid. ${e.message}", e, isRetryable = false)
    } catch (e: IllegalStateException) {
        // Delegation or system state issue (e.g. CERT_INSTALL not granted)
        EnrollmentResult.Failure("Couldn't install the \"${config.name}\" certificate on the host. ${e.message}", e, isRetryable = false)
    } catch (e: Exception) {
        // Unexpected errors
        EnrollmentResult.Failure("Something went wrong while getting the certificate. ${e.message}", e, isRetryable = false)
    }
}

/**
 * Key and signature details of an issued certificate. Key details come from the certificate the CA
 * returned rather than the template, so they show what actually landed on the host. Each field is
 * best-effort: these details are informational and must never fail an install that succeeded.
 */
data class IssuedCertificateDetails(
    val keyAlgorithm: String?,
    val keySize: Int?,
    // Null when read back from the keystore, where the CSR is no longer available.
    val csrSignatureAlgorithm: String?,
    val signatureAlgorithm: String?,
    val subject: String?,
    val issuer: String?,
) {
    companion object {
        fun from(leaf: X509Certificate?, csrSignatureAlgorithm: String?) = IssuedCertificateDetails(
            keyAlgorithm = runCatching { leaf?.publicKey?.algorithm }.getOrNull(),
            keySize = runCatching { leaf?.publicKey?.sizeInBits() }.getOrNull(),
            csrSignatureAlgorithm = csrSignatureAlgorithm,
            signatureAlgorithm = runCatching { leaf?.sigAlgName }.getOrNull(),
            subject = runCatching { leaf?.subjectX500Principal?.toTemplateOrder() }.getOrNull(),
            issuer = runCatching { leaf?.issuerX500Principal?.toTemplateOrder() }.getOrNull(),
        )

        // X500Principal.getName() prints RFC 2253 order (last RDN first), the reverse of how admins write
        // the subject name in Fleet. BouncyCastle keeps the encoded order.
        private fun X500Principal.toTemplateOrder(): String = X500Name.getInstance(encoded).toString()

        private fun PublicKey.sizeInBits(): Int? = when (this) {
            is RSAPublicKey -> modulus.bitLength()
            is ECPublicKey -> params.curve.field.fieldSize
            else -> null
        }
    }
}
