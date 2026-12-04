package com.fleetdm.agent

import android.content.Context
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * The vitals the agent reports to PUT /api/fleetd/vitals, for what AMAPI doesn't expose.
 *
 * Every field is optional: a null field is left out of the request and the server keeps its previous value.
 * To add a vital, add a nullable field here and read it in [DeviceVitals.collect].
 */
@Serializable
data class DeviceVitals(
    @SerialName("is_roaming")
    val roaming: Boolean? = null,
    @SerialName("carrier")
    val carrier: String? = null,
    // Fleet stores this as the host's private IP rather than as a vital.
    @SerialName("private_ip")
    val privateIp: String? = null,
) {
    fun isEmpty(): Boolean = this == DeviceVitals()

    companion object {
        fun collect(context: Context): DeviceVitals = DeviceVitals(
            roaming = RoamingReader.read(context),
            carrier = CarrierReader.read(context),
            privateIp = PrivateIpReader.read(context),
        )
    }
}
