package com.fleetdm.agent

import android.content.Context
import android.content.pm.PackageManager
import android.telephony.ServiceState
import android.telephony.TelephonyManager
import androidx.work.WorkManager
import androidx.work.testing.WorkManagerTestInitHelper
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowLooper
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class VitalsChangeCallbackTest {

    private lateinit var context: Context

    @Before
    fun setup() {
        context = RuntimeEnvironment.getApplication()
        WorkManagerTestInitHelper.initializeTestWorkManager(context)
        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY, true)
    }

    private fun setSim(state: Int, carrier: String) {
        val telephony = shadowOf(context.getSystemService(TelephonyManager::class.java))
        telephony.setSimState(state)
        telephony.setSimOperatorName(carrier)
    }

    private fun setRoaming(roaming: Boolean) {
        val state = ServiceState().apply { this.roaming = roaming }
        shadowOf(context.getSystemService(TelephonyManager::class.java)).setServiceState(state)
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
    fun `does nothing on devices without telephony`() {
        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY, false)
        DeviceVitalsWorker.registerVitalsChangeCallback(context)

        setRoaming(true)
        setRoaming(false)
        assertNull(pendingReportId())
    }
}
