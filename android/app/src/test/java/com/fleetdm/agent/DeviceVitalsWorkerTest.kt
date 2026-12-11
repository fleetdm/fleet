package com.fleetdm.agent

import okhttp3.mockwebserver.MockResponse
import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkAddress
import android.net.LinkProperties
import android.telephony.TelephonyManager
import androidx.work.ListenableWorker
import androidx.work.testing.TestListenableWorkerBuilder
import androidx.work.workDataOf
import com.fleetdm.agent.testutil.MockFleetServerRule
import com.fleetdm.agent.testutil.setTelephony
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import org.robolectric.util.ReflectionHelpers.ClassParameter
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class DeviceVitalsWorkerTest {

    @get:Rule
    val fleet = MockFleetServerRule()

    private val context: Context = RuntimeEnvironment.getApplication()

    @Before
    fun setup() = runTest {
        // Enroll once up front so each test only queues the vitals response.
        fleet.enqueueEnrollment("worker-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))
        ApiClient.reportVitals(DeviceVitals(roaming = false))
        fleet.server.takeRequest()
        fleet.server.takeRequest()

        context.setTelephony(true)
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setIsNetworkRoaming(true)
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setNetworkOperator("310260")
    }

    private suspend fun runWorker(runAttemptCount: Int = 0): ListenableWorker.Result =
        TestListenableWorkerBuilder<DeviceVitalsWorker>(context)
            .setRunAttemptCount(runAttemptCount)
            .build()
            .doWork()

    @Test
    fun `reports roaming and succeeds`() = runTest {
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        assertEquals(ListenableWorker.Result.success(), runWorker())
        val request = fleet.server.takeRequest()
        assertEquals("/api/fleetd/vitals", request.path)
        assertEquals("""{"is_roaming":true}""", request.body.readUtf8())
    }

    @Test
    fun `skips the report when there's nothing to read`() = runTest {
        // No telephony, and Robolectric's default network has no addresses.
        context.setTelephony(false)

        assertEquals(ListenableWorker.Result.success(), runWorker())
        assertEquals("only the setup enrollment and report reached the server", 2, fleet.server.requestCount)
    }

    @Test
    fun `does not send not-roaming while the radio is out of service`() = runTest {
        val telephonyManager = shadowOf(context.getSystemService(TelephonyManager::class.java))
        telephonyManager.setIsNetworkRoaming(false)
        telephonyManager.setNetworkOperator("")

        assertEquals(ListenableWorker.Result.success(), runWorker())
        assertEquals("only the setup enrollment and report reached the server", 2, fleet.server.requestCount)
    }

    @Test
    fun `sends the roaming value a change report carries while the radio reads as out of service`() = runTest {
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setNetworkOperator("")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        val worker = TestListenableWorkerBuilder<DeviceVitalsWorker>(context)
            .setInputData(workDataOf(DeviceVitalsWorker.KEY_ROAMING to true))
            .build()

        assertEquals(ListenableWorker.Result.success(), worker.doWork())
        assertEquals("""{"is_roaming":true}""", fleet.server.takeRequest(5, TimeUnit.SECONDS)?.body?.readUtf8())
    }

    @Test
    fun `reports only the private IP on a device without telephony`() = runTest {
        context.setTelephony(false)
        // LinkAddress's string constructor and addLinkAddress are hidden APIs.
        val linkProperties = LinkProperties()
        ReflectionHelpers.callInstanceMethod<Boolean>(
            linkProperties,
            "addLinkAddress",
            ClassParameter.from(
                LinkAddress::class.java,
                ReflectionHelpers.callConstructor(LinkAddress::class.java, ClassParameter.from(String::class.java, "192.168.1.20/24")),
            ),
        )
        val connectivityManager = context.getSystemService(ConnectivityManager::class.java)
        shadowOf(connectivityManager).setLinkProperties(connectivityManager.activeNetwork, linkProperties)
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        assertEquals(ListenableWorker.Result.success(), runWorker())
        assertEquals("""{"private_ip":"192.168.1.20"}""", fleet.server.takeRequest().body.readUtf8())
    }

    @Test
    fun `does not retry against a server without the vitals endpoint`() = runTest {
        fleet.server.enqueue(MockResponse().setResponseCode(404).setBody("""{"message": "not found"}"""))

        assertEquals(ListenableWorker.Result.success(), runWorker())
    }

    @Test
    fun `retries a failed report`() = runTest {
        fleet.server.enqueue(MockResponse().setResponseCode(500).setBody("""{"message": "boom"}"""))

        assertEquals(ListenableWorker.Result.retry(), runWorker())
    }

    @Test
    fun `retries a second failed attempt`() = runTest {
        fleet.server.enqueue(MockResponse().setResponseCode(500).setBody("""{"message": "boom"}"""))

        assertEquals(ListenableWorker.Result.retry(), runWorker(runAttemptCount = 1))
    }

    @Test
    fun `stops retrying after the last attempt`() = runTest {
        fleet.server.enqueue(MockResponse().setResponseCode(422).setBody("""{"message": "invalid"}"""))

        assertEquals(ListenableWorker.Result.success(), runWorker(runAttemptCount = 2))
    }

    @Test
    fun `records the vitals it sent for the debug screen`() = runTest {
        assertNull(VitalsReportStatus.flow(context).first().lastSent)
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        runWorker()

        val status = VitalsReportStatus.flow(context).first()
        assertEquals(DeviceVitals(roaming = true), status.lastSent)
        assertNotNull(status.lastSentAt)
        assertNull(status.lastFailure)
    }

    @Test
    fun `keeps a vital's last sent value when a report leaves it out`() = runTest {
        VitalsReportStatus.recordSent(context, DeviceVitals(roaming = true, carrier = "Fleet Mobile", privateIp = "192.168.1.20"))

        VitalsReportStatus.recordSent(context, DeviceVitals(roaming = false))

        assertEquals(
            DeviceVitals(roaming = false, carrier = "Fleet Mobile", privateIp = "192.168.1.20"),
            VitalsReportStatus.flow(context).first().lastSent,
        )
    }

    @Test
    fun `records a failed report and keeps the last vitals sent`() = runTest {
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))
        runWorker()
        val sentAt = VitalsReportStatus.flow(context).first().lastSentAt

        fleet.server.enqueue(MockResponse().setResponseCode(500).setBody("""{"message": "boom"}"""))
        runWorker()

        val status = VitalsReportStatus.flow(context).first()
        assertEquals(DeviceVitals(roaming = true), status.lastSent)
        assertEquals(sentAt, status.lastSentAt)
        assertNotNull(status.lastFailedAt)
        assertNotNull(status.lastFailure)

        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))
        runWorker()
        assertNull("a later successful report clears the failure", VitalsReportStatus.flow(context).first().lastFailure)
    }
}
