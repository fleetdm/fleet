package com.fleetdm.agent

import android.content.Context
import android.content.pm.PackageManager
import android.telephony.TelephonyManager
import com.fleetdm.agent.testutil.setTelephony
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class RoamingReaderTest {

    private lateinit var context: Context

    @Before
    fun setup() {
        context = RuntimeEnvironment.getApplication()
    }

    private fun setNetworkRoaming(roaming: Boolean, inService: Boolean = true) {
        val telephonyManager = shadowOf(context.getSystemService(TelephonyManager::class.java))
        telephonyManager.setIsNetworkRoaming(roaming)
        telephonyManager.setNetworkOperator(if (inService) "310260" else "")
    }

    @Test
    fun `reports roaming when the radio is on a roaming network`() {
        context.setTelephony(true)
        setNetworkRoaming(true)
        assertEquals(true, RoamingReader.read(context))
    }

    @Test
    fun `reports not roaming on the home network`() {
        context.setTelephony(true)
        setNetworkRoaming(false)
        assertEquals(false, RoamingReader.read(context))
    }

    @Test
    fun `leaves roaming out while the radio is out of service`() {
        context.setTelephony(true)
        setNetworkRoaming(false, inService = false)
        assertNull(RoamingReader.read(context))
    }

    @Test
    fun `returns null on a device without a cellular radio`() {
        context.setTelephony(true)
        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY_RADIO_ACCESS, false)
        setNetworkRoaming(true)
        assertNull(RoamingReader.read(context))
    }

    @Test
    fun `returns null on devices without telephony`() {
        context.setTelephony(false)
        setNetworkRoaming(true)
        assertNull(RoamingReader.read(context))
    }
}
