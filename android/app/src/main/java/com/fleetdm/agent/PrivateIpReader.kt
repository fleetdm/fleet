package com.fleetdm.agent

import android.content.Context
import android.net.ConnectivityManager
import java.net.Inet4Address
import java.net.Inet6Address

/**
 * Reads the device's IP address on its default network, which Fleet shows as the host's private IP.
 *
 * AMAPI doesn't report IP addresses. Fleet takes the public IP from the agent's request instead, so only the
 * private one is read here.
 */
object PrivateIpReader {
    /** Prefers IPv4, as other platforms' private IPs are; falls back to a global IPv6 address. Null when offline. */
    fun read(context: Context): String? {
        val connectivityManager = context.getSystemService(ConnectivityManager::class.java) ?: return null
        val network = connectivityManager.activeNetwork ?: return null
        val addresses = connectivityManager.getLinkProperties(network)?.linkAddresses?.map { it.address } ?: return null
        val usable = addresses.filterNot { it.isLoopbackAddress || it.isLinkLocalAddress }
        val address = usable.firstOrNull { it is Inet4Address } ?: usable.firstOrNull { it is Inet6Address }
        return address?.hostAddress
    }
}
