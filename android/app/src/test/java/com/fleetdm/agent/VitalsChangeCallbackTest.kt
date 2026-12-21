package com.fleetdm.agent

import okhttp3.mockwebserver.MockResponse
import android.content.Context
import android.telephony.ServiceState
import android.telephony.SubscriptionManager
import android.telephony.TelephonyManager
import androidx.work.WorkManager
import androidx.work.testing.WorkManagerTestInitHelper
import com.fleetdm.agent.testutil.MockFleetServerRule
import com.fleetdm.agent.testutil.setTelephony
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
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
import org.robolectric.shadows.ShadowLooper
import java.util.UUID
import java.util.concurrent.TimeUnit

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class VitalsChangeCallbackTest {

    @get:Rule
    val fleet = MockFleetServerRule()

    private lateinit var context: Context

    @Before
    fun setup() {
        context = RuntimeEnvironment.getApplication()
        WorkManagerTestInitHelper.initializeTestWorkManager(context)
        context.setTelephony(true)
    }

    private fun setSim(state: Int, carrier: String) {
        val telephony = shadowOf(context.getSystemService(TelephonyManager::class.java))
        telephony.setSimState(state)
        telephony.setSimOperatorName(carrier)
    }

    private fun setRoaming(roaming: Boolean, state: Int = ServiceState.STATE_IN_SERVICE) {
        val serviceState = ServiceState().apply {
            this.state = state
            this.roaming = roaming
        }
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setServiceState(serviceState)
        ShadowLooper.idleMainLooper()
    }

    // Robolectric notifies subscription listeners whenever the active subscriptions are set.
    private fun subscriptionsChanged() {
        shadowOf(context.getSystemService(SubscriptionManager::class.java)).setActiveSubscriptionInfos()
        ShadowLooper.idleMainLooper()
    }

    // Each enqueue replaces the pending report with a new one, under a new ID.
    private fun pendingReportId(): UUID? = WorkManager.getInstance(context)
        .getWorkInfosForUniqueWork(DeviceVitalsWorker.ON_CHANGE_WORK_NAME).get()
        .lastOrNull { !it.state.isFinished }?.id

    @Test
    fun `reports each time roaming changes`() {
        DeviceVitalsWorker.registerVitalsChangeCallback(context)
        setRoaming(false)
        val home = pendingReportId()

        setRoaming(true)
        val roaming = pendingReportId()
        assertNotNull(roaming)
        assertNotEquals(home, roaming)

        setRoaming(false)
        assertNotEquals(roaming, pendingReportId())
    }

    @Test
    fun `the report sends the roaming value the callback saw`() {
        DeviceVitalsWorker.registerVitalsChangeCallback(context, DeviceVitals(roaming = false))
        setRoaming(true)
        // The radio still reads as out of service when the report runs.
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setNetworkOperator("")
        fleet.enqueueEnrollment("callback-node-key")
        fleet.server.enqueue(MockResponse().setResponseCode(200).setBody("{}"))

        WorkManagerTestInitHelper.getTestDriver(context)!!.setAllConstraintsMet(pendingReportId()!!)

        fleet.server.takeRequest(5, TimeUnit.SECONDS)
        val report = fleet.server.takeRequest(5, TimeUnit.SECONDS)
        assertEquals(true, JSONObject(report!!.body.readUtf8()).getBoolean("is_roaming"))
    }

    @Test
    fun `does not report when the service state changes but roaming does not`() {
        DeviceVitalsWorker.registerVitalsChangeCallback(context)
        setRoaming(true)
        val before = pendingReportId()

        setRoaming(true)
        assertEquals(before, pendingReportId())
    }

    @Test
    fun `reports when the SIM's carrier changes`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context)
        setRoaming(false)
        val first = pendingReportId()

        setSim(TelephonyManager.SIM_STATE_READY, "Other Mobile")
        setRoaming(false)
        val switched = pendingReportId()
        assertNotEquals(first, switched)

        setSim(TelephonyManager.SIM_STATE_ABSENT, "")
        setRoaming(false)
        assertNotEquals(switched, pendingReportId())
    }

    @Test
    fun `does not report while a new SIM is still loading`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context)
        setRoaming(false)
        val before = pendingReportId()

        setSim(TelephonyManager.SIM_STATE_NOT_READY, "")
        setRoaming(false)
        assertEquals(before, pendingReportId())
    }

    @Test
    fun `reports on registration when nothing has been reported yet`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context, lastReported = null)

        setRoaming(false)
        assertNotNull(pendingReportId())
    }

    @Test
    fun `does not report on registration when nothing changed since the last report`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(
            context,
            lastReported = DeviceVitals(roaming = false, carrier = "Fleet Mobile", privateIp = "192.168.1.20"),
        )

        setRoaming(false)
        assertNull(pendingReportId())

        setRoaming(true)
        assertNotNull(pendingReportId())
    }

    @Test
    fun `reports on registration when roaming or the carrier changed since the last report`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context, DeviceVitals(roaming = true, carrier = "Fleet Mobile"))
        setRoaming(false)
        val roamingChanged = pendingReportId()
        assertNotNull(roamingChanged)

        WorkManager.getInstance(context).cancelUniqueWork(DeviceVitalsWorker.ON_CHANGE_WORK_NAME).result.get()
        DeviceVitalsWorker.registerVitalsChangeCallback(context, DeviceVitals(roaming = false, carrier = "Other Mobile"))
        setRoaming(false)
        assertNotNull(pendingReportId())
    }

    @Test
    fun `reports a SIM that finishes loading after the last service state change`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context, DeviceVitals(roaming = false, carrier = "Fleet Mobile"))
        setSim(TelephonyManager.SIM_STATE_NOT_READY, "")
        setRoaming(false)
        assertNull(pendingReportId())

        setSim(TelephonyManager.SIM_STATE_READY, "Other Mobile")
        subscriptionsChanged()
        assertNotNull(pendingReportId())
    }

    @Test
    fun `reports a SIM removed without a service state change`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context, DeviceVitals(roaming = false, carrier = "Fleet Mobile"))
        subscriptionsChanged()
        assertNull(pendingReportId())

        setSim(TelephonyManager.SIM_STATE_ABSENT, "")
        subscriptionsChanged()
        assertNotNull(pendingReportId())
    }

    @Test
    fun `does not report roaming as off while out of service`() {
        setSim(TelephonyManager.SIM_STATE_READY, "Fleet Mobile")
        DeviceVitalsWorker.registerVitalsChangeCallback(context, DeviceVitals(roaming = true, carrier = "Fleet Mobile"))

        setRoaming(false, state = ServiceState.STATE_OUT_OF_SERVICE)
        setRoaming(false, state = ServiceState.STATE_POWER_OFF)
        assertNull(pendingReportId())

        setRoaming(false)
        assertNotNull(pendingReportId())
    }

    @Test
    fun `does nothing on devices without telephony`() {
        context.setTelephony(false)
        DeviceVitalsWorker.registerVitalsChangeCallback(context)

        setRoaming(true)
        setRoaming(false)
        assertNull(pendingReportId())
    }
}
