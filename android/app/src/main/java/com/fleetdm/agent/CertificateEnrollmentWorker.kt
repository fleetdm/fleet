package com.fleetdm.agent

import android.app.admin.DevicePolicyManager
import android.content.Context
import android.util.Log
import androidx.work.CoroutineWorker
import androidx.work.WorkerParameters
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.sync.Mutex

/**
 * WorkManager worker that handles certificate enrollment operations in the background.
 *
 * This worker:
 * - Gets host certificates from managed configuration
 * - Calls CertificateOrchestrator to enroll all certificates in parallel
 * - Returns appropriate Result based on enrollment outcomes
 * - Supports automatic retry for transient failures
 */
class CertificateEnrollmentWorker(context: Context, workerParams: WorkerParameters) : CoroutineWorker(context, workerParams) {

    override suspend fun doWork(): Result {
        // Gate on CERT_INSTALL delegation before acquiring the mutex. After a fresh MDM enrollment, the delegated
        // scope may not be available immediately. Checking here (before any SCEP work) avoids consuming single-use
        // SCEP challenges. This is a read-only check that doesn't need mutual exclusion.
        val attempt = runAttemptCount + 1
        val dpm = applicationContext.getSystemService(DevicePolicyManager::class.java)
        val scopes = dpm?.getDelegatedScopes(null, applicationContext.packageName) ?: emptyList()
        if (!scopes.contains(DevicePolicyManager.DELEGATION_CERT_INSTALL)) {
            if (attempt >= MAX_DELEGATION_ATTEMPTS) {
                Log.w(TAG, "CERT_INSTALL delegation unavailable after $attempt attempts, deferring to next scheduled run. Scopes: $scopes")
                return Result.success()
            }
            Log.w(TAG, "CERT_INSTALL delegation not available yet (attempt $attempt/$MAX_DELEGATION_ATTEMPTS), will retry. Scopes: $scopes")
            return Result.retry()
        }

        // Skip if another enrollment is already running (periodic + one-time work are tracked separately)
        if (!enrollmentMutex.tryLock()) {
            Log.d(TAG, "Skipping enrollment, another run is already in progress")
            return Result.success()
        }
        return try {
            Log.d(TAG, "Starting certificate enrollment worker (attempt $attempt)")
            doEnrollment().also { backfillCertificateDetails() }
        } finally {
            enrollmentMutex.unlock()
        }
    }

    // Runs after installs and removals so it never delays or fails them; the details are informational only.
    private suspend fun backfillCertificateDetails() {
        try {
            val orchestrator = AgentApplication.getCertificateOrchestrator(applicationContext)
            val backfilled = orchestrator.backfillCertificateDetails(applicationContext)
            if (backfilled.isNotEmpty()) {
                Log.i(TAG, "Filled in certificate details from the keystore for certificates $backfilled")
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Log.w(TAG, "Certificate details backfill failed: ${e.message}")
        }
    }

    private suspend fun doEnrollment(): Result {
        return try {
            // Get orchestrator from Application
            val orchestrator = AgentApplication.getCertificateOrchestrator(applicationContext)

            // STEP 0: Retry any unreported statuses from previous runs
            val unreportedResults = orchestrator.retryUnreportedStatuses(applicationContext)
            unreportedResults.forEach { (certId, success) ->
                if (success) {
                    Log.i(TAG, "Successfully reported unreported status for certificate $certId")
                } else {
                    Log.w(TAG, "Failed to report unreported status for certificate $certId, will retry next run")
                }
            }

            val hostCertificates = orchestrator.getHostCertificates(applicationContext) ?: emptyList()

            // STEP 1: Cleanup certificates marked for removal and orphaned certificates
            val cleanupResults = orchestrator.cleanupRemovedCertificates(
                context = applicationContext,
                hostCertificates = hostCertificates,
            )

            // Log cleanup results
            cleanupResults.forEach { (certId, result) ->
                when (result) {
                    is CleanupResult.Success ->
                        Log.i(TAG, "Cleaned up certificate $certId (alias: ${result.alias})")
                    is CleanupResult.AlreadyRemoved ->
                        Log.d(TAG, "Certificate $certId already removed (alias: ${result.alias})")
                    is CleanupResult.Failure ->
                        FleetLog.e(TAG, "Failed to cleanup certificate $certId: ${result.reason}", result.exception)
                }
            }

            // STEP 2: Filter to only certificates marked for install
            val certificatesToInstall = hostCertificates.filter { it.shouldInstall() }

            // If no certificates to enroll, we're done
            if (certificatesToInstall.isEmpty()) {
                Log.d(TAG, "No certificates to enroll")
                return Result.success()
            }

            // STEP 3: Enroll new/updated certificates
            Log.i(TAG, "Enrolling ${certificatesToInstall.size} certificate(s): ${certificatesToInstall.map { it.id }}")

            val results = orchestrator.enrollCertificates(
                context = applicationContext,
                hostCertificates = certificatesToInstall,
            )

            // Analyze results to determine worker outcome
            var hasSuccess = false
            var hasTransientFailure = false
            var hasPermanentFailure = false

            results.forEach { (certificateId, result) ->
                when (result) {
                    is CertificateEnrollmentHandler.EnrollmentResult.Success -> {
                        Log.i(TAG, "Certificate $certificateId enrolled successfully: ${result.alias}")
                        hasSuccess = true
                    }
                    is CertificateEnrollmentHandler.EnrollmentResult.PermanentlyFailed -> {
                        Log.d(TAG, "Certificate $certificateId previously failed permanently: ${result.alias}")
                        // Treat as handled - no retry needed
                    }
                    is CertificateEnrollmentHandler.EnrollmentResult.Failure -> {
                        FleetLog.e(TAG, "Certificate $certificateId enrollment failed: ${result.reason}", result.exception)
                        if (result.isRetryable) {
                            hasTransientFailure = true
                        } else {
                            hasPermanentFailure = true
                        }
                    }
                }
            }

            // Return result based on outcomes
            when {
                hasTransientFailure -> {
                    if (runAttemptCount >= MAX_RETRY_ATTEMPTS - 1) {
                        // Exhausted retries, return success to reset and let periodic schedule take over
                        Log.w(
                            TAG,
                            "Some certificates had transient failures, exhausted $MAX_RETRY_ATTEMPTS retries, will retry in 15 minutes",
                        )
                        Result.success()
                    } else {
                        Log.w(
                            TAG,
                            "Some certificates had transient failures, will retry (attempt ${runAttemptCount + 1} of $MAX_RETRY_ATTEMPTS)",
                        )
                        Result.retry()
                    }
                }
                hasPermanentFailure -> {
                    if (hasSuccess) {
                        Log.w(TAG, "Some certificates succeeded, some failed permanently")
                    }
                    Result.failure()
                }
                else -> {
                    Log.i(TAG, "All ${results.size} certificate(s) enrolled successfully")
                    Result.success()
                }
            }
        } catch (e: Exception) {
            FleetLog.e(TAG, "Unexpected error in certificate enrollment", e)
            Result.failure()
        }
    }

    companion object {
        const val WORK_NAME = "certificate_enrollment"
        private const val TAG = "fleet-CertificateEnrollmentWorker"
        private const val MAX_RETRY_ATTEMPTS = 5

        // Higher limit for delegation gate since it's a lightweight check and delegation can take minutes to propagate.
        // With exponential backoff from 10s, 7 attempts covers ~5 minutes before the periodic 15-minute schedule takes over.
        private const val MAX_DELEGATION_ATTEMPTS = 7

        // Mutex to prevent concurrent enrollment runs across all worker instances
        private val enrollmentMutex = Mutex()
    }
}
