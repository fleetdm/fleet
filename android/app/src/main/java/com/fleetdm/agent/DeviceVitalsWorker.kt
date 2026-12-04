package com.fleetdm.agent

import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.telephony.ServiceState
import android.telephony.TelephonyCallback
import android.telephony.TelephonyManager
import android.util.Log
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import java.time.Duration

/**
 * Reports the vitals Fleet can't get from AMAPI ([DeviceVitals]) to PUT /api/fleetd/vitals.
 */
class DeviceVitalsWorker(context: Context, workerParams: WorkerParameters) : CoroutineWorker(context, workerParams) {

    override suspend fun doWork(): Result {
        val vitals = DeviceVitals.collect(applicationContext)
        if (vitals.isEmpty()) {
            Log.d(TAG, "no vitals to report on this device")
            return Result.success()
        }

        return ApiClient.reportVitals(vitals).fold(
            onSuccess = {
                VitalsReportStatus.recordSent(applicationContext, vitals)
                Result.success()
            },
            onFailure = { error ->
                VitalsReportStatus.recordFailed(applicationContext, error.message ?: error.javaClass.simpleName)
                when {
                    // A Fleet server older than this agent has no vitals endpoint; retrying won't help.
                    error is ApiClient.NotFoundException -> Result.success()
                    runAttemptCount >= MAX_RETRY_ATTEMPTS - 1 -> {
                        Log.w(TAG, "vitals report failed after $MAX_RETRY_ATTEMPTS attempts, waiting for the next periodic run")
                        Result.success()
                    }
                    else -> Result.retry()
                }
            },
        )
    }

    companion object {
        const val WORK_NAME = "fleet_device_vitals"
        internal const val ON_CHANGE_WORK_NAME = "fleet_device_vitals_on_change"
        private const val TAG = "fleet-DeviceVitalsWorker"
        private const val MAX_RETRY_ATTEMPTS = 3
        internal val NETWORK_CHANGE_DEBOUNCE: Duration = Duration.ofSeconds(5)

        /**
         * Reports as soon as roaming or the SIM's carrier changes, rather than waiting for the next periodic run.
         * Watching the phone's service state rather than the cellular data network catches changes while data goes
         * over Wi-Fi too, and a SIM being inserted, removed or switched changes the service state. It only lives as
         * long as the process does; the periodic work is the backstop.
         *
         * [lastReported] is the last report Fleet accepted. Android calls the callback as soon as it's registered,
         * so without it every process start would send a report.
         */
        fun registerVitalsChangeCallback(context: Context, lastReported: DeviceVitals? = null) {
            val appContext = context.applicationContext
            if (!appContext.packageManager.hasSystemFeature(PackageManager.FEATURE_TELEPHONY)) return
            val telephonyManager = appContext.getSystemService(TelephonyManager::class.java) ?: return
            val callback = object : TelephonyCallback(), TelephonyCallback.ServiceStateListener {
                private var lastRoaming: Boolean? = lastReported?.roaming
                private var lastCarrier: String? = lastReported?.carrier

                override fun onServiceStateChanged(serviceState: ServiceState) {
                    val roaming = serviceState.roaming
                    // A SIM that isn't ready yet reads as null; the change is reported once it is.
                    val carrier = CarrierReader.read(appContext) ?: lastCarrier
                    if (roaming == lastRoaming && carrier == lastCarrier) return
                    lastRoaming = roaming
                    lastCarrier = carrier
                    enqueueReport(appContext)
                }
            }
            // This runs while the app starts, so a failure here would stop the agent's other work too; the
            // periodic report still covers these vitals.
            try {
                telephonyManager.registerTelephonyCallback(appContext.mainExecutor, callback)
            } catch (e: Exception) {
                FleetLog.e(TAG, "couldn't watch for roaming and carrier changes", e)
            }
        }

        /**
         * Reports shortly after the private IP on the default network changes, for example when the device moves
         * between Wi-Fi and cellular, so Fleet's IPs and location don't lag by up to the periodic interval. A public
         * IP change without a private one (a carrier's NAT) waits for the periodic report. Like the telephony
         * callback, it only lives as long as the process does.
         *
         * [lastReportedIp] is the private IP in the last report Fleet accepted. Android calls the callback as soon as
         * it's registered, so without it every process start would send a report.
         */
        fun registerNetworkChangeCallback(context: Context, lastReportedIp: String? = null) {
            val appContext = context.applicationContext
            val connectivityManager = appContext.getSystemService(ConnectivityManager::class.java) ?: return
            val callback = object : ConnectivityManager.NetworkCallback() {
                // Android delivers this callback's events one at a time on its own thread.
                private var lastIp: String? = lastReportedIp

                override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
                    val ip = PrivateIpReader.fromLinkProperties(linkProperties) ?: return
                    if (ip == lastIp) return
                    lastIp = ip
                    // A network switch fires several callbacks as addresses come up; each one restarts the delay,
                    // so the burst ends in one report.
                    enqueueReport(appContext, NETWORK_CHANGE_DEBOUNCE)
                }
            }
            try {
                connectivityManager.registerDefaultNetworkCallback(callback)
            } catch (e: Exception) {
                FleetLog.e(TAG, "couldn't watch for network changes", e)
            }
        }

        /**
         * Reports after [delay], replacing a pending change-triggered report. A zero delay reports now, as the debug
         * screen's send button does.
         */
        fun enqueueReport(context: Context, delay: Duration = Duration.ZERO) {
            val workRequest = OneTimeWorkRequestBuilder<DeviceVitalsWorker>()
                .setInitialDelay(delay)
                .setConstraints(
                    Constraints.Builder()
                        .setRequiredNetworkType(NetworkType.CONNECTED)
                        .build(),
                ).build()
            WorkManager.getInstance(context)
                .enqueueUniqueWork(ON_CHANGE_WORK_NAME, ExistingWorkPolicy.REPLACE, workRequest)
        }
    }
}
