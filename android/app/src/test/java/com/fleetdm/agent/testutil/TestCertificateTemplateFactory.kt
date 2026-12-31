package com.fleetdm.agent.testutil

import com.fleetdm.agent.GetCertificateTemplateResponse

/**
 * Factory for creating GetCertificateTemplateResponse instances in tests.
 * Provides sensible defaults for all fields to reduce boilerplate.
 */
object TestCertificateTemplateFactory {

    const val DEFAULT_SCEP_URL = "https://scep.example.com/test"

    fun create(
        id: Int = 1,
        name: String = "test-cert",
        certificateAuthorityId: Int = 123,
        certificateAuthorityName: String = "Test CA",
        createdAt: String = "2024-01-01T00:00:00Z",
        subjectName: String = "CN=Test,O=FleetDM",
        subjectAlternativeName: String? = null,
        certificateAuthorityType: String = "SCEP",
        status: String = "active",
        scepChallenge: String = "test-challenge",
        fleetChallenge: String = "fleet-secret",
        // null keeps the production default from GetCertificateTemplateResponse.
        keyLength: Int? = null,
        signatureAlgorithm: String? = null,
    ): GetCertificateTemplateResponse = GetCertificateTemplateResponse(
        id = id,
        name = name,
        certificateAuthorityId = certificateAuthorityId,
        certificateAuthorityName = certificateAuthorityName,
        createdAt = createdAt,
        subjectName = subjectName,
        subjectAlternativeName = subjectAlternativeName,
        certificateAuthorityType = certificateAuthorityType,
        status = status,
        scepChallenge = scepChallenge,
        fleetChallenge = fleetChallenge,
    ).let { template ->
        template.copy(
            keyLength = keyLength ?: template.keyLength,
            signatureAlgorithm = signatureAlgorithm ?: template.signatureAlgorithm,
        )
    }
}
