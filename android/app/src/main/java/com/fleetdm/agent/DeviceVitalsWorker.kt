package com.fleetdm.agent

import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.telephony.ServiceState
import android.telephony.SubscriptionManager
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
import androidx.work.workDataOf
import java.time.Duration

/**
 * Reports the vitals Fleet can't get from AMAPI ([DeviceVitals]) to PUT /api/fleetd/vitals.
 */
class DeviceVitalsWorker(context: Context, workerParams: WorkerParameters) : CoroutineWorker(context, workerParams) {

    override suspend fun doWork(): Result {
        val collected = DeviceVitals.collect(applicationContext)
        // A roaming change's report can run before the radio reads as registered again; send what the callback saw.
        val vitals = if (collected.roaming == null && inputData.hasKeyWithValueOfType(KEY_ROAMING, Boolean::class.javaObjectType)) {
            collected.copy(roaming = inputData.getBoolean(KEY_ROAMING, false))
        } else {
            collected
        }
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
        internal const val NETWORK_CHANGE_WORK_NAME = "fleet_device_vitals_on_network_change"
        private const val TAG = "fleet-DeviceVitalsWorker"
        private const val MAX_RETRY_ATTEMPTS = 3
        internal const val KEY_ROAMING = "roaming"
        internal val NETWORK_CHANGE_DEBOUNCE: Duration = Duration.ofSeconds(5)

        // TelephonyManager only keeps a weak reference to a registered callback, so the process must hold it.
        private var serviceStateCallback: TelephonyCallback? = null

        /**
         * Reports as soon as roaming or the SIM's carrier changes, rather than waiting for the next periodic run.
         * Watching the phone's service state rather than the cellular data network catches changes while data goes
         * over Wi-Fi too. The SIM can finish loading or be removed after the last service state change, so
         * subscription changes are watched as well. Both only live as long as the process does; the periodic work
         * is the backstop.
         *
         * [lastReported] is the last report Fleet accepted. Android calls the callbacks as soon as they're
         * registered, so without it every process start would send a report.
         */
        fun registerVitalsChangeCallback(context: Context, lastReported: DeviceVitals? = null) {
            val appContext = context.applicationContext
            if (!appContext.packageManager.hasSystemFeature(PackageManager.FEATURE_TELEPHONY)) return
            val telephonyManager = appContext.getSystemService(TelephonyManager::class.java) ?: return
            // Both listeners run on the main executor, so they never check at the same time.
            val tracker = object {
                private var lastRoaming: Boolean? = lastReported?.roaming
                private var lastCarrier: String? = lastReported?.carrier

                /** A null [roaming] keeps the last value. */
                fun check(roaming: Boolean?) {
                    val newRoaming = roaming ?: lastRoaming
                    // A SIM that isn't ready yet reads as null; the change is reported once it is.
                    val carrier = CarrierReader.read(appContext) ?: lastCarrier
                    if (newRoaming == lastRoaming && carrier == lastCarrier) return
                    lastRoaming = newRoaming
                    lastCarrier = carrier
                    enqueueReport(appContext, ON_CHANGE_WORK_NAME, Duration.ZERO, roaming = newRoaming)
                }
            }
            val callback = object : TelephonyCallback(), TelephonyCallback.ServiceStateListener {
                override fun onServiceStateChanged(serviceState: ServiceState) {
                    // Out of service (airplane mode, no coverage, still registering after a boot) always reads as not
                    // roaming, which would flip Fleet to "No" and back.
                    tracker.check(serviceState.roaming.takeIf { serviceState.state == ServiceState.STATE_IN_SERVICE })
                }
            }
            val subscriptionsListener = object : SubscriptionManager.OnSubscriptionsChangedListener() {
                override fun onSubscriptionsChanged() = tracker.check(roaming = null)
            }
            // This runs while the app starts, so a failure here would stop the agent's other work too; the
            // periodic report still covers these vitals.
            try {
                telephonyManager.registerTelephonyCallback(appContext.mainExecutor, callback)
                serviceStateCallback = callback
                appContext.getSystemService(SubscriptionManager::class.java)
                    ?.addOnSubscriptionsChangedListener(appContext.mainExecutor, subscriptionsListener)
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
                    // so the burst ends in one report. It has its own work name so a burst can't cancel or keep
                    // postponing a roaming or SIM report.
                    enqueueReport(appContext, NETWORK_CHANGE_WORK_NAME, NETWORK_CHANGE_DEBOUNCE)
                }
            }
            try {
                connectivityManager.registerDefaultNetworkCallback(callback)
            } catch (e: Exception) {
                FleetLog.e(TAG, "couldn't watch for network changes", e)
            }
        }

        /** Reports now, replacing a pending change-triggered report. Used by the debug screen's send button. */
        fun enqueueReport(context: Context) = enqueueReport(context, ON_CHANGE_WORK_NAME, Duration.ZERO)

        private fun enqueueReport(context: Context, workName: String, delay: Duration, roaming: Boolean? = null) {
            val workRequest = OneTimeWorkRequestBuilder<DeviceVitalsWorker>()
                .setInitialDelay(delay)
                .apply { roaming?.let { setInputData(workDataOf(KEY_ROAMING to it)) } }
                .setConstraints(
                    Constraints.Builder()
                        .setRequiredNetworkType(NetworkType.CONNECTED)
                        .build(),
                ).build()
            WorkManager.getInstance(context)
                .enqueueUniqueWork(workName, ExistingWorkPolicy.REPLACE, workRequest)
        }
    }
}
