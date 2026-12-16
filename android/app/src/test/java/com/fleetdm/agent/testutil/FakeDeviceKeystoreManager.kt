package com.fleetdm.agent.testutil

import com.fleetdm.agent.DeviceKeystoreManager
import java.security.cert.X509Certificate

/**
 * Fake implementation of DeviceKeystoreManager for testing.
 * Provides configurable behavior for simulating keystore operations.
 */
class FakeDeviceKeystoreManager : DeviceKeystoreManager {
    val installedCerts = mutableSetOf<String>()
    var removeKeyPairShouldSucceed = true
    val certificateChains = mutableMapOf<String, List<X509Certificate>>()
    var getCertificateChainCalls = 0
    var onGetCertificateChain: (String) -> Unit = {}

    override fun hasKeyPair(alias: String): Boolean = alias in installedCerts

    override fun removeKeyPair(alias: String): Boolean {
        if (!removeKeyPairShouldSucceed) return false
        installedCerts.remove(alias)
        return true
    }

    override fun getCertificateChain(alias: String): List<X509Certificate>? {
        getCertificateChainCalls++
        onGetCertificateChain(alias)
        return certificateChains[alias]
    }

    fun installCert(alias: String) {
        installedCerts.add(alias)
    }

    fun reset() {
        installedCerts.clear()
        removeKeyPairShouldSucceed = true
        certificateChains.clear()
        getCertificateChainCalls = 0
        onGetCertificateChain = {}
    }
}
