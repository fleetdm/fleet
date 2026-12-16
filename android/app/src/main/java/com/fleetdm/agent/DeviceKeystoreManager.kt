package com.fleetdm.agent

import android.app.admin.DevicePolicyManager
import android.content.Context
import android.security.KeyChain
import android.util.Log
import java.security.cert.X509Certificate

/**
 * Interface for device keystore operations (certificate management via DevicePolicyManager).
 * Abstracted to allow mocking in tests.
 */
interface DeviceKeystoreManager {
    /**
     * Check if a keypair with the given alias exists in the keystore.
     */
    fun hasKeyPair(alias: String): Boolean

    /**
     * Remove a keypair with the given alias from the keystore.
     * @return True if removal was successful or keypair doesn't exist
     */
    fun removeKeyPair(alias: String): Boolean

    /**
     * Reads the installed certificate chain for the alias, or null if it isn't readable. Blocking: call off the main thread.
     */
    fun getCertificateChain(alias: String): List<X509Certificate>?
}

/**
 * Real implementation of DeviceKeystoreManager using DevicePolicyManager.
 */
class AndroidDeviceKeystoreManager(private val context: Context) : DeviceKeystoreManager {
    companion object {
        private const val TAG = "fleet-DeviceKeystoreManager"
    }

    private val dpm: DevicePolicyManager by lazy {
        context.getSystemService(DevicePolicyManager::class.java)
            ?: error("DevicePolicyManager not available")
    }

    override fun hasKeyPair(alias: String): Boolean = try {
        dpm.hasKeyPair(alias)
    } catch (e: Exception) {
        FleetLog.e(TAG, "Error checking if certificate '$alias' exists: ${e.message}", e)
        false
    }

    // Works because installKeyPair is called with requestAccess = true, which grants this app access to the alias.
    override fun getCertificateChain(alias: String): List<X509Certificate>? = try {
        KeyChain.getCertificateChain(context, alias)?.toList()
    } catch (e: InterruptedException) {
        throw e
    } catch (e: Exception) {
        Log.d(TAG, "Couldn't read certificate chain for '$alias': ${e.message}")
        null
    }

    override fun removeKeyPair(alias: String): Boolean = try {
        if (!dpm.hasKeyPair(alias)) {
            Log.i(TAG, "Certificate '$alias' doesn't exist in keystore, considering removal successful")
            true
        } else {
            val removed = dpm.removeKeyPair(null, alias)
            if (removed) {
                Log.i(TAG, "Successfully removed certificate keypair with alias: $alias")
            } else {
                FleetLog.e(TAG, "Failed to remove certificate keypair '$alias'. Check MDM policy and delegation status.")
            }
            removed
        }
    } catch (e: SecurityException) {
        FleetLog.e(TAG, "Security exception removing certificate '$alias': ${e.message}", e)
        false
    } catch (e: Exception) {
        FleetLog.e(TAG, "Error removing certificate '$alias': ${e.message}", e)
        false
    }
}
