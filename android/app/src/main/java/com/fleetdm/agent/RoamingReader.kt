package com.fleetdm.agent

import android.content.Context
import android.content.pm.PackageManager
import android.telephony.TelephonyManager

/**
 * Reads whether the device's cellular radio is registered on a roaming network.
 *
 * AMAPI doesn't expose roaming, so the agent reports it to Fleet itself. TelephonyManager.isNetworkRoaming
 * needs no runtime permission and reflects registration on the default subscription even while data goes
 * over Wi-Fi, which is what an admin asking "is this device roaming?" wants.
 */
object RoamingReader {
    /**
     * Returns null on devices without telephony (Wi-Fi-only tablets), where roaming doesn't apply, and while the radio
     * is out of service, so Fleet keeps the last value.
     */
    fun read(context: Context): Boolean? {
        // The radio reads throw on a device without this feature, even one with FEATURE_TELEPHONY.
        if (!context.packageManager.hasSystemFeature(PackageManager.FEATURE_TELEPHONY_RADIO_ACCESS)) {
            return null
        }
        val telephonyManager = context.getSystemService(TelephonyManager::class.java) ?: return null
        // Out of service (airplane mode, no coverage) always reads as not roaming. The network operator is only set
        // while the radio is registered, and unlike getServiceState it needs no permission.
        if (telephonyManager.networkOperator.isNullOrEmpty()) return null
        return telephonyManager.isNetworkRoaming
    }
}
