package com.fleetdm.agent.testutil

import android.content.Context
import android.content.pm.PackageManager
import org.robolectric.Shadows.shadowOf

/** Sets the telephony features a phone has, or a Wi-Fi-only tablet lacks. */
fun Context.setTelephony(available: Boolean) {
    val packageManager = shadowOf(packageManager)
    packageManager.setSystemFeature(PackageManager.FEATURE_TELEPHONY, available)
    packageManager.setSystemFeature(PackageManager.FEATURE_TELEPHONY_SUBSCRIPTION, available)
    packageManager.setSystemFeature(PackageManager.FEATURE_TELEPHONY_RADIO_ACCESS, available)
}
