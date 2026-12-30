package com.fleetdm.agent

import okhttp3.mockwebserver.MockResponse
import com.fleetdm.agent.testutil.MockFleetServerRule
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import kotlinx.coroutines.test.runTest

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class ApiClientReportVitalsTest {

    @get:Rule
    val fleet = MockFleetServerRule()

    @Test
    fun `reportVitals sends the vitals with the orbit node key`() = runTest {
        fleet.enqueueEnrollment("vitals-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        val result = ApiClient.reportVitals(DeviceVitals(roaming = true))
        assertTrue("report should succeed: ${result.exceptionOrNull()}", result.isSuccess)

        assertEquals("/api/fleet/orbit/enroll", fleet.server.takeRequest().path)
        val vitalsRequest = fleet.server.takeRequest()
        assertEquals("PUT", vitalsRequest.method)
        assertEquals("/api/fleetd/vitals", vitalsRequest.path)
        assertEquals("Node key vitals-node-key", vitalsRequest.getHeader("Authorization"))
        assertEquals(true, JSONObject(vitalsRequest.body.readUtf8()).getBoolean("is_roaming"))
    }

    @Test
    fun `reportVitals sends false rather than omitting it`() = runTest {
        fleet.enqueueEnrollment("vitals-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        assertTrue(ApiClient.reportVitals(DeviceVitals(roaming = false)).isSuccess)

        fleet.server.takeRequest()
        val body = JSONObject(fleet.server.takeRequest().body.readUtf8())
        assertTrue("is_roaming must be present so the server can tell false from unreported", body.has("is_roaming"))
        assertEquals(false, body.getBoolean("is_roaming"))
    }

    @Test
    fun `reportVitals sends an empty carrier for a device with no SIM`() = runTest {
        fleet.enqueueEnrollment("vitals-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        assertTrue(ApiClient.reportVitals(DeviceVitals(carrier = CarrierReader.NO_SIM)).isSuccess)

        fleet.server.takeRequest()
        val body = JSONObject(fleet.server.takeRequest().body.readUtf8())
        assertTrue("an empty carrier must be sent so the server clears the last one", body.has("carrier"))
        assertEquals("", body.getString("carrier"))
    }

    @Test
    fun `reportVitals leaves out vitals the device couldn't read`() = runTest {
        fleet.enqueueEnrollment("vitals-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        ApiClient.reportVitals(DeviceVitals(roaming = null, carrier = null))

        fleet.server.takeRequest()
        assertEquals("a missing vital must be omitted, not sent as null", "{}", fleet.server.takeRequest().body.readUtf8())
    }

    @Test
    fun `reportVitals fails when the server rejects the report`() = runTest {
        fleet.enqueueEnrollment("vitals-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(403).setBody("""{"message": "forbidden"}"""))

        assertTrue(ApiClient.reportVitals(DeviceVitals(roaming = true)).isFailure)
    }
}
