package com.fleetdm.agent

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkAddress
import android.net.LinkProperties
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import org.robolectric.util.ReflectionHelpers.ClassParameter
import java.net.InetAddress

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class PrivateIpReaderTest {

    private lateinit var context: Context
    private lateinit var connectivityManager: ConnectivityManager

    @Before
    fun setup() {
        context = RuntimeEnvironment.getApplication()
        connectivityManager = context.getSystemService(ConnectivityManager::class.java)
    }

    // LinkAddress's string constructor and addLinkAddress are hidden APIs.
    private fun setAddresses(vararg addresses: String) {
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
        shadowOf(connectivityManager).setLinkProperties(connectivityManager.activeNetwork, linkProperties)
    }

    @Test
    fun `reports the IPv4 address on the default network`() {
        setAddresses("fe80::1/64", "2001:db8::20/64", "192.168.1.20/24")
        assertEquals("192.168.1.20", PrivateIpReader.read(context))
    }

    @Test
    fun `falls back to a global IPv6 address on an IPv6-only network`() {
        setAddresses("fe80::1/64", "2001:db8::20/64")
        // The JVM under Robolectric doesn't compress IPv6 addresses as Android does; Fleet parses either.
        assertEquals(InetAddress.getByName("2001:db8::20"), InetAddress.getByName(PrivateIpReader.read(context)))
    }

    @Test
    fun `returns null when only link-local addresses are up`() {
        setAddresses("fe80::1/64")
        assertNull(PrivateIpReader.read(context))
    }

    @Test
    fun `returns null when offline`() {
        shadowOf(connectivityManager).setDefaultNetworkActive(false)
        shadowOf(connectivityManager).setActiveNetworkInfo(null)
        assertNull(PrivateIpReader.read(context))
    }
}
