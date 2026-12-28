package com.fleetdm.agent

import android.content.Context
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import java.time.Instant
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.map
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

/** The outcome of the agent's latest vitals reports, shown on the debug screen. */
@Serializable
data class VitalsReportStatus(
    @SerialName("last_sent")
    val lastSent: DeviceVitals? = null,
    @SerialName("last_sent_at")
    val lastSentAt: String? = null,
    @SerialName("last_failed_at")
    val lastFailedAt: String? = null,
    @SerialName("last_failure")
    val lastFailure: String? = null,
) {
    companion object {
        private val KEY = stringPreferencesKey("vitals_report_status")
        private val json = Json { ignoreUnknownKeys = true }

        fun flow(context: Context): Flow<VitalsReportStatus> = context.prefDataStore.data.map { decode(it[KEY]) }

        /** A vital left out of [vitals] keeps its last sent value, as Fleet keeps it. */
        suspend fun recordSent(context: Context, vitals: DeviceVitals, at: Instant = Instant.now()) = update(context) {
            val previous = it.lastSent ?: DeviceVitals()
            val sent = DeviceVitals(
                roaming = vitals.roaming ?: previous.roaming,
                carrier = vitals.carrier ?: previous.carrier,
                privateIp = vitals.privateIp ?: previous.privateIp,
            )
            it.copy(lastSent = sent, lastSentAt = at.toString(), lastFailedAt = null, lastFailure = null)
        }

        suspend fun recordFailed(context: Context, failure: String, at: Instant = Instant.now()) =
            update(context) { it.copy(lastFailedAt = at.toString(), lastFailure = failure.redactSecrets()) }

        private suspend fun update(context: Context, change: (VitalsReportStatus) -> VitalsReportStatus) {
            context.prefDataStore.edit { preferences ->
                preferences[KEY] = json.encodeToString(change(decode(preferences[KEY])))
            }
        }

        private fun decode(stored: String?): VitalsReportStatus =
            stored?.let { runCatching { json.decodeFromString<VitalsReportStatus>(it) }.getOrNull() } ?: VitalsReportStatus()
    }
}
