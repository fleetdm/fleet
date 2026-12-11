package com.fleetdm.agent

import android.content.Context
import android.content.pm.PackageManager
import android.telephony.TelephonyManager

/**
 * Reads the name of the carrier that issued the default SIM.
 *
 * AMAPI only reports the carrier for fully managed devices, so the agent reports it itself. None of these
 * TelephonyManager calls need a runtime permission. The SIM's carrier, not the registered network's
 * (getNetworkOperatorName), is what "Carrier" means: the two differ while roaming.
 */
object CarrierReader {
    /** The value reported for a device with telephony but no SIM, so Fleet clears a carrier it showed before. */
    const val NO_SIM = ""

    /**
     * Returns null when there's nothing reliable to report: no SIM support at all (Wi-Fi-only tablets), or a SIM
     * that isn't ready yet (locked, still loading), where reporting would clear the carrier Fleet last saw.
     */
    fun read(context: Context): String? {
        // The SIM reads throw on a device without this feature, even one with FEATURE_TELEPHONY.
        if (!context.packageManager.hasSystemFeature(PackageManager.FEATURE_TELEPHONY_SUBSCRIPTION)) {
            return null
        }
        val telephonyManager = context.getSystemService(TelephonyManager::class.java) ?: return null
        return when (telephonyManager.simState) {
            TelephonyManager.SIM_STATE_ABSENT -> NO_SIM
            TelephonyManager.SIM_STATE_READY ->
                // The service provider name is what the carrier brands itself as, but some MVNO SIMs leave it
                // empty; Android's carrier ID list names every carrier it recognizes.
                telephonyManager.simOperatorName.takeUnless { it.isNullOrBlank() }
                    ?: telephonyManager.simCarrierIdName?.toString()?.takeUnless { it.isBlank() }
            else -> null
        }
    }
}
