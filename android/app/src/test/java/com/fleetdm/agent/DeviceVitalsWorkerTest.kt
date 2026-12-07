package com.fleetdm.agent

import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.LinkAddress
import android.net.LinkProperties
import android.telephony.TelephonyManager
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.work.ListenableWorker
import androidx.work.testing.TestListenableWorkerBuilder
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import org.robolectric.util.ReflectionHelpers.ClassParameter
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class DeviceVitalsWorkerTest {

    private lateinit var context: Context
    private lateinit var mockWebServer: MockWebServer

    @Before
    fun setup() = runTest {
        KeystoreManager.enableTestMode()

        context = RuntimeEnvironment.getApplication()
        mockWebServer = MockWebServer()
        mockWebServer.start()

        ApiClient.initialize(context)
        ApiClient.useActiveNetworkBinding = false
        context.prefDataStore.edit { it.clear() }
        context.prefDataStore.edit {
            it[stringPreferencesKey("server_url")] = mockWebServer.url("/").toString().trimEnd('/')
            it[stringPreferencesKey("enroll_secret")] = "test-enroll-secret"
            it[stringPreferencesKey("hardware_uuid")] = "test-hardware-uuid"
            it[stringPreferencesKey("computer_name")] = "test-device"
        }
        // Enroll once up front so each test only queues the vitals response.
        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("""{"orbit_node_key": "worker-node-key"}"""))
        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("{}"))
        ApiClient.reportVitals(DeviceVitals(roaming = false))
        mockWebServer.takeRequest()
        mockWebServer.takeRequest()

        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY, true)
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setIsNetworkRoaming(true)
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setNetworkOperator("310260")
    }

    @After
    fun tearDown() {
        mockWebServer.shutdown()
        KeystoreManager.disableTestMode()
    }

    private suspend fun runWorker(runAttemptCount: Int = 0): ListenableWorker.Result =
        TestListenableWorkerBuilder<DeviceVitalsWorker>(context)
            .setRunAttemptCount(runAttemptCount)
            .build()
            .doWork()

    @Test
    fun `reports roaming and succeeds`() = runTest {
        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        assertEquals(ListenableWorker.Result.success(), runWorker())
        val request = mockWebServer.takeRequest()
        assertEquals("/api/fleetd/vitals", request.path)
        assertEquals("""{"is_roaming":true}""", request.body.readUtf8())
    }

    @Test
    fun `skips the report when there's nothing to read`() = runTest {
        // No telephony, and Robolectric's default network has no addresses.
        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY, false)

        assertEquals(ListenableWorker.Result.success(), runWorker())
        assertEquals("only the setup enrollment and report reached the server", 2, mockWebServer.requestCount)
    }

    @Test
    fun `does not send not-roaming while the radio is out of service`() = runTest {
        val telephonyManager = shadowOf(context.getSystemService(TelephonyManager::class.java))
        telephonyManager.setIsNetworkRoaming(false)
        telephonyManager.setNetworkOperator("")

        assertEquals(ListenableWorker.Result.success(), runWorker())
        assertEquals("only the setup enrollment and report reached the server", 2, mockWebServer.requestCount)
    }

    @Test
    fun `reports only the private IP on a device without telephony`() = runTest {
        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY, false)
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
        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        assertEquals(ListenableWorker.Result.success(), runWorker())
        assertEquals("""{"private_ip":"192.168.1.20"}""", mockWebServer.takeRequest().body.readUtf8())
    }

    @Test
    fun `does not retry against a server without the vitals endpoint`() = runTest {
        mockWebServer.enqueue(MockResponse().setResponseCode(404).setBody("""{"message": "not found"}"""))

        assertEquals(ListenableWorker.Result.success(), runWorker())
    }

    @Test
    fun `retries a failed report`() = runTest {
        mockWebServer.enqueue(MockResponse().setResponseCode(500).setBody("""{"message": "boom"}"""))

        assertEquals(ListenableWorker.Result.retry(), runWorker())
    }

    @Test
    fun `retries a second failed attempt`() = runTest {
        mockWebServer.enqueue(MockResponse().setResponseCode(500).setBody("""{"message": "boom"}"""))

        assertEquals(ListenableWorker.Result.retry(), runWorker(runAttemptCount = 1))
    }

    @Test
    fun `stops retrying after the last attempt`() = runTest {
        mockWebServer.enqueue(MockResponse().setResponseCode(422).setBody("""{"message": "invalid"}"""))

        assertEquals(ListenableWorker.Result.success(), runWorker(runAttemptCount = 2))
    }

    @Test
    fun `records the vitals it sent for the debug screen`() = runTest {
        assertNull(VitalsReportStatus.flow(context).first().lastSent)
        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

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
        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("{}"))
        runWorker()
        val sentAt = VitalsReportStatus.flow(context).first().lastSentAt

        mockWebServer.enqueue(MockResponse().setResponseCode(500).setBody("""{"message": "boom"}"""))
        runWorker()

        val status = VitalsReportStatus.flow(context).first()
        assertEquals(DeviceVitals(roaming = true), status.lastSent)
        assertEquals(sentAt, status.lastSentAt)
        assertNotNull(status.lastFailedAt)
        assertNotNull(status.lastFailure)

        mockWebServer.enqueue(MockResponse().setResponseCode(200).setBody("{}"))
        runWorker()
        assertNull("a later successful report clears the failure", VitalsReportStatus.flow(context).first().lastFailure)
    }
}
