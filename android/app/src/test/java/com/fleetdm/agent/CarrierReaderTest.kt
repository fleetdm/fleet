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
import org.robolectric.shadows.ShadowTelephonyManager

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class CarrierReaderTest {

    private lateinit var context: Context
    private lateinit var telephony: ShadowTelephonyManager

    @Before
    fun setup() {
        context = RuntimeEnvironment.getApplication()
        context.setTelephony(true)
        telephony = shadowOf(context.getSystemService(TelephonyManager::class.java))
    }

    @Test
    fun `reports the SIM's carrier`() {
        telephony.setSimState(TelephonyManager.SIM_STATE_READY)
        telephony.setSimOperatorName("Fleet Mobile")
        telephony.setSimCarrierIdName("Fleet Mobile Carrier ID")
        assertEquals("Fleet Mobile", CarrierReader.read(context))
    }

    @Test
    fun `falls back to the carrier ID name when the SIM has no service provider name`() {
        telephony.setSimState(TelephonyManager.SIM_STATE_READY)
        telephony.setSimOperatorName("")
        telephony.setSimCarrierIdName("Fleet Mobile Carrier ID")
        assertEquals("Fleet Mobile Carrier ID", CarrierReader.read(context))
    }

    @Test
    fun `returns null when a ready SIM names no carrier`() {
        telephony.setSimState(TelephonyManager.SIM_STATE_READY)
        telephony.setSimOperatorName("")
        telephony.setSimCarrierIdName(null)
        assertNull(CarrierReader.read(context))
    }

    @Test
    fun `reports no SIM so Fleet clears the carrier`() {
        telephony.setSimState(TelephonyManager.SIM_STATE_ABSENT)
        telephony.setSimOperatorName("Fleet Mobile")
        assertEquals(CarrierReader.NO_SIM, CarrierReader.read(context))
    }

    @Test
    fun `returns null while the SIM isn't ready`() {
        for (state in listOf(TelephonyManager.SIM_STATE_PIN_REQUIRED, TelephonyManager.SIM_STATE_NOT_READY)) {
            telephony.setSimState(state)
            telephony.setSimOperatorName("Fleet Mobile")
            assertNull("SIM state $state", CarrierReader.read(context))
        }
    }

    @Test
    fun `returns null on a device without SIM support`() {
        shadowOf(context.packageManager).setSystemFeature(PackageManager.FEATURE_TELEPHONY_SUBSCRIPTION, false)
        telephony.setSimState(TelephonyManager.SIM_STATE_READY)
        telephony.setSimOperatorName("Fleet Mobile")
        assertNull(CarrierReader.read(context))
    }

    @Test
    fun `returns null on devices without telephony`() {
        context.setTelephony(false)
        telephony.setSimState(TelephonyManager.SIM_STATE_READY)
        telephony.setSimOperatorName("Fleet Mobile")
        assertNull(CarrierReader.read(context))
    }
}
