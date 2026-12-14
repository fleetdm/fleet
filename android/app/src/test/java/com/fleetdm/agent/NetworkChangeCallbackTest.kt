package com.fleetdm.agent

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkAddress
import android.net.LinkProperties
import androidx.work.WorkInfo
import androidx.work.WorkManager
import androidx.work.testing.WorkManagerTestInitHelper
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import org.robolectric.util.ReflectionHelpers.ClassParameter

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class NetworkChangeCallbackTest {

    private lateinit var context: Context
    private lateinit var connectivityManager: ConnectivityManager

    @Before
    fun setup() {
        context = RuntimeEnvironment.getApplication()
        WorkManagerTestInitHelper.initializeTestWorkManager(context)
        connectivityManager = context.getSystemService(ConnectivityManager::class.java)
    }

    // LinkAddress's string constructor and addLinkAddress are hidden APIs.
    private fun linkProperties(vararg addresses: String): LinkProperties {
        val linkProperties = LinkProperties()
        for (address in addresses) {
            val linkAddress = ReflectionHelpers.callConstructor(
                LinkAddress::class.java,
                ClassParameter.from(String::class.java, address),
            )
            ReflectionHelpers.callInstanceMethod<Boolean>(
                linkProperties,
                "addLinkAddress",
                ClassParameter.from(LinkAddress::class.java, linkAddress),
            )
        }
        return linkProperties
    }

    private fun register(lastReportedIp: String? = null): ConnectivityManager.NetworkCallback {
        DeviceVitalsWorker.registerNetworkChangeCallback(context, lastReportedIp)
        return shadowOf(connectivityManager).networkCallbacks.single()
    }

    private fun ConnectivityManager.NetworkCallback.linkChanged(vararg addresses: String) =
        onLinkPropertiesChanged(connectivityManager.activeNetwork!!, linkProperties(*addresses))

    private fun pendingReports(workName: String = DeviceVitalsWorker.NETWORK_CHANGE_WORK_NAME): List<WorkInfo> =
        WorkManager.getInstance(context).getWorkInfosForUniqueWork(workName).get().filterNot { it.state.isFinished }

    @Test
    fun `reports once after the private IP changes`() {
        val callback = register(lastReportedIp = "192.168.1.20")

        callback.linkChanged("10.0.0.5/8")

        val pending = pendingReports().single()
        assertEquals(DeviceVitalsWorker.NETWORK_CHANGE_DEBOUNCE.toMillis(), pending.initialDelayMillis)
    }

    @Test
    fun `repeated callbacks within the debounce leave one pending report`() {
        val callback = register(lastReportedIp = "192.168.1.20")

        callback.linkChanged("10.0.0.5/8")
        val first = pendingReports().single().id
        // Same address again, as Android sends while the rest of the link comes up.
        callback.linkChanged("fe80::1/64", "10.0.0.5/8")
        assertEquals(first, pendingReports().single().id)

        // A further change restarts the delay rather than adding a second report.
        callback.linkChanged("172.16.0.9/12")
        assertNotEquals(first, pendingReports().single().id)
    }

    @Test
    fun `does not report when the private IP is unchanged`() {
        val callback = register(lastReportedIp = "192.168.1.20")

        // Android calls the callback with the current network as soon as it's registered.
        callback.linkChanged("fe80::1/64", "192.168.1.20/24")

        assertEquals(emptyList<WorkInfo>(), pendingReports())
    }

    @Test
    fun `does not report a network without a usable address`() {
        val callback = register(lastReportedIp = "192.168.1.20")

        callback.linkChanged("fe80::1/64")
        callback.linkChanged()

        assertEquals(emptyList<WorkInfo>(), pendingReports())
    }

    @Test
    fun `reports on registration when nothing has been reported yet`() {
        val callback = register(lastReportedIp = null)

        callback.linkChanged("192.168.1.20/24")

        assertEquals(1, pendingReports().size)
    }

    @Test
    fun `reports again when the device moves back to the earlier network`() {
        val callback = register(lastReportedIp = "192.168.1.20")
        callback.linkChanged("10.0.0.5/8")
        WorkManager.getInstance(context).cancelUniqueWork(DeviceVitalsWorker.NETWORK_CHANGE_WORK_NAME).result.get()

        callback.linkChanged("192.168.1.20/24")

        assertEquals(1, pendingReports().size)
    }

    @Test
    fun `the debug screen's send button reports without waiting`() {
        DeviceVitalsWorker.enqueueReport(context)

        assertEquals(0L, pendingReports(DeviceVitalsWorker.ON_CHANGE_WORK_NAME).single().initialDelayMillis)
    }

    @Test
    fun `a network change does not postpone a pending roaming or SIM report`() {
        DeviceVitalsWorker.enqueueReport(context)
        val immediate = pendingReports(DeviceVitalsWorker.ON_CHANGE_WORK_NAME).single().id

        register(lastReportedIp = "192.168.1.20").linkChanged("10.0.0.5/8")

        assertEquals(immediate, pendingReports(DeviceVitalsWorker.ON_CHANGE_WORK_NAME).single().id)
        assertEquals(1, pendingReports().size)
    }
}
