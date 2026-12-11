package com.fleetdm.agent

import okhttp3.mockwebserver.MockResponse
import com.fleetdm.agent.testutil.MockFleetServerRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.math.BigInteger
import kotlinx.coroutines.test.runTest

/**
 * Integration tests for ApiClient 401 re-enrollment logic using MockWebServer.
 * These tests verify the full flow: 401 -> clear key -> re-enroll -> retry with new key.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class ApiClientReenrollTest {

    @get:Rule
    val fleet = MockFleetServerRule()

    private fun enqueueEnrollmentSuccess(nodeKey: String) {
        fleet.server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"orbit_node_key": "$nodeKey"}"""),
        )
    }

    private fun enqueueConfigSuccess() {
        fleet.server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"notifications": {}}"""),
        )
    }

    private fun enqueue401() {
        fleet.server.enqueue(
            MockResponse()
                .setResponseCode(401)
                .setBody("""{"error": "invalid node key"}"""),
        )
    }

    @Test
    fun `getOrbitConfig sends orbit_node_key as the first JSON field`() = runTest {
        enqueueEnrollmentSuccess("node-key")
        enqueueConfigSuccess()

        assertTrue(ApiClient.getOrbitConfig().isSuccess)

        mockWebServer.takeRequest() // enroll
        val config = mockWebServer.takeRequest()
        assertEquals("/api/fleet/orbit/config", config.path)
        val body = config.body.readUtf8()
        // The server rejects orbit requests whose first field isn't the node key.
        assertTrue("Expected body to start with orbit_node_key, got: $body", body.startsWith("""{"orbit_node_key":"node-key""""))
    }

    @Test
    fun `getOrbitConfig re-enrolls on 401 and retries with new key`() = runTest {
        // First call: no key exists, so enrollment happens, then config succeeds
        enqueueEnrollmentSuccess("first-node-key")
        enqueueConfigSuccess()

        val firstResult = ApiClient.getOrbitConfig()
        assertTrue("First call should succeed", firstResult.isSuccess)
        assertEquals(2, fleet.server.requestCount) // enroll + config

        // Verify first enrollment used the enroll secret and sent platform="android" on the wire
        val firstEnroll = fleet.server.takeRequest()
        assertEquals("/api/fleet/orbit/enroll", firstEnroll.path)
        val firstEnrollBody = firstEnroll.body.readUtf8()
        assertTrue(firstEnrollBody.contains("test-enroll-secret"))
        assertTrue(
            "Expected platform=\"android\" in enroll body, got: $firstEnrollBody",
            firstEnrollBody.contains("\"platform\":\"android\""),
        )

        // Verify first config used first-node-key
        val firstConfig = fleet.server.takeRequest()
        assertEquals("/api/fleet/orbit/config", firstConfig.path)
        assertTrue(firstConfig.body.readUtf8().contains("first-node-key"))

        // Second call: server returns 401 (simulating host deletion), triggering re-enrollment
        enqueue401()
        enqueueEnrollmentSuccess("second-node-key")
        enqueueConfigSuccess()

        val secondResult = ApiClient.getOrbitConfig()
        assertTrue("Second call should succeed after re-enrollment", secondResult.isSuccess)
        assertEquals(5, fleet.server.requestCount) // +3: config(401) + enroll + config

        // Verify: config with old key returned 401
        val rejectedConfig = fleet.server.takeRequest()
        assertEquals("/api/fleet/orbit/config", rejectedConfig.path)
        assertTrue(rejectedConfig.body.readUtf8().contains("first-node-key"))

        // Verify: re-enrollment happened
        val reEnroll = fleet.server.takeRequest()
        assertEquals("/api/fleet/orbit/enroll", reEnroll.path)
        assertTrue(reEnroll.body.readUtf8().contains("test-enroll-secret"))

        // Verify: retry used new key
        val retryConfig = fleet.server.takeRequest()
        assertEquals("/api/fleet/orbit/config", retryConfig.path)
        assertTrue(retryConfig.body.readUtf8().contains("second-node-key"))
    }

    @Test
    fun `getCertificateTemplate re-enrolls on 401 and retries with new key`() = runTest {
        // First: establish initial enrollment
        enqueueEnrollmentSuccess("first-node-key")
        enqueueConfigSuccess()
        ApiClient.getOrbitConfig()
        fleet.server.takeRequest() // enroll
        fleet.server.takeRequest() // config

        // Now test getCertificateTemplate with 401
        enqueue401()
        enqueueEnrollmentSuccess("second-node-key")
        fleet.server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody(
                    """{
                    "certificate": {
                        "id": 123,
                        "name": "test-cert",
                        "certificate_authority_id": 1,
                        "certificate_authority_name": "TestCA",
                        "created_at": "2025-01-01T00:00:00Z",
                        "subject_name": "CN=test",
                        "certificate_authority_type": "custom_scep_proxy",
                        "status": "delivered"
                    }
                }""",
                ),
        )

        val result = ApiClient.getCertificateTemplate(123)

        assertTrue("Expected success but got: ${result.exceptionOrNull()}", result.isSuccess)

        // Verify the flow: cert request (401) -> enroll -> cert request (success)
        val rejectedRequest = fleet.server.takeRequest()
        assertEquals("/api/fleetd/certificates/123", rejectedRequest.path)
        // GET requests send node key in Authorization header, not body
        assertTrue(
            "Expected first-node-key in Authorization header",
            rejectedRequest.getHeader("Authorization")?.contains("first-node-key") == true,
        )

        val enrollRequest = fleet.server.takeRequest()
        assertEquals("/api/fleet/orbit/enroll", enrollRequest.path)

        val retryRequest = fleet.server.takeRequest()
        assertEquals("/api/fleetd/certificates/123", retryRequest.path)
        // Verify retry uses new key in Authorization header
        assertTrue(
            "Expected second-node-key in Authorization header",
            retryRequest.getHeader("Authorization")?.contains("second-node-key") == true,
        )

        // GET requests should not send Content-Type since they have no body.
        // A Content-Type header on a bodyless GET can cause intermediaries (proxies, CDNs)
        // to reject the request, which surfaces as misleading DNS errors on Android.
        assertNull(
            "GET request should not have Content-Type header",
            retryRequest.getHeader("Content-Type"),
        )
    }

    @Test
    fun `does not re-enroll on non-401 errors`() = runTest {
        // Establish initial enrollment
        enqueueEnrollmentSuccess("test-key")
        enqueueConfigSuccess()
        ApiClient.getOrbitConfig()
        val initialRequestCount = fleet.server.requestCount

        // Clear recorded requests
        repeat(initialRequestCount) { fleet.server.takeRequest() }

        // Return 500 error
        fleet.server.enqueue(
            MockResponse()
                .setResponseCode(500)
                .setBody("""{"error": "server error"}"""),
        )

        val result = ApiClient.getOrbitConfig()

        assertTrue(result.isFailure)
        assertTrue(result.exceptionOrNull()?.message?.contains("500") == true)

        // Only 1 request - no re-enrollment attempt
        assertEquals(1, fleet.server.requestCount - initialRequestCount)
    }

    @Test
    fun `updateCertificateStatus serializes serial as lowercase hex`() = runTest {
        enqueueEnrollmentSuccess("test-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        val serial = BigInteger("ff737b63e4516749aea89c59b26fae3d0dd8c48d", 16)
        val expectedHex = serial.toString(16)
        val decimalForm = serial.toString(10)

        val result = ApiClient.updateCertificateStatus(
            certificateId = 42,
            status = UpdateCertificateStatusStatus.VERIFIED,
            operationType = UpdateCertificateStatusOperation.INSTALL,
            serialNumber = serial,
        )

        assertTrue("updateCertificateStatus should succeed: ${result.exceptionOrNull()}", result.isSuccess)

        fleet.server.takeRequest() // enrollment
        val statusReq = fleet.server.takeRequest()
        val body = statusReq.body.readUtf8()

        assertTrue(
            "Expected status update at /api/fleetd/certificates/42/status, got: ${statusReq.path}",
            statusReq.path?.endsWith("/api/fleetd/certificates/42/status") == true,
        )
        assertTrue(
            "Expected serial as hex \"$expectedHex\" in body, got: $body",
            body.contains("\"serial\":\"$expectedHex\""),
        )
        assertTrue(
            "Body should not contain the decimal-format serial \"$decimalForm\", got: $body",
            !body.contains("\"serial\":\"$decimalForm\""),
        )
    }

    @Test
    fun `re-enrollment failure propagates error`() = runTest {
        // Establish initial enrollment
        enqueueEnrollmentSuccess("old-key")
        enqueueConfigSuccess()
        ApiClient.getOrbitConfig()
        val initialRequestCount = fleet.server.requestCount

        // Config returns 401, then re-enrollment fails
        enqueue401()
        fleet.server.enqueue(
            MockResponse()
                .setResponseCode(500)
                .setBody("""{"error": "enrollment failed"}"""),
        )

        val result = ApiClient.getOrbitConfig()

        assertTrue(result.isFailure)

        // 2 requests: config(401) + failed enrollment (no retry after failed enrollment)
        assertEquals(2, fleet.server.requestCount - initialRequestCount)
    }
}
