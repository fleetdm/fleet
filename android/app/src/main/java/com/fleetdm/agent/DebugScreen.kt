package com.fleetdm.agent

import android.app.admin.DevicePolicyManager
import android.content.ClipData
import android.content.ClipboardManager
import android.content.RestrictionsManager
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.util.Log
import android.widget.Toast
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.ContentCopy
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.tooling.preview.Preview
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.work.WorkInfo
import androidx.work.WorkManager
import androidx.work.WorkQuery
import com.fleetdm.agent.ui.theme.MyApplicationTheme
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

private val jsonPretty = Json { prettyPrint = true }
private val jsonCompact = Json

@Serializable
data class LastError(
    @SerialName("timestamp")
    val timestamp: String,
    @SerialName("tag")
    val tag: String,
    @SerialName("message")
    val message: String,
)

fun readLastError(): LastError? {
    val text = FleetLog.readErrors()
    if (text.isBlank()) return null

    // FleetLog line format: "2026-02-18T12:34:56Z E fleet-tag message"
    val lineRegex = Regex("""^(\S+)\s+E\s+(\S+)\s+(.*)$""")
    return text.lines()
        .lastOrNull { lineRegex.matches(it) }
        ?.let { line ->
            val match = lineRegex.find(line) ?: return null
            val (timestamp, tag, message) = match.destructured
            LastError(timestamp = timestamp, tag = tag, message = message)
        }
}

@Composable
fun DebugScreen(onNavigateBack: () -> Unit, onNavigateToLogs: () -> Unit) {
    val context = LocalContext.current

    val restrictionsManager = context.getSystemService(RestrictionsManager::class.java)
    val dpm = context.getSystemService(DevicePolicyManager::class.java)

    if (restrictionsManager == null || dpm == null) {
        Text("Debug information unavailable: system services not available")
        return
    }

    val appRestrictions = restrictionsManager.applicationRestrictions

    val orchestrator = remember { AgentApplication.getCertificateOrchestrator(context) }
    val delegatedScopes = remember { dpm.getDelegatedScopes(null, context.packageName).toList() }
    val enrollmentSpecificID = remember { appRestrictions.getString("host_uuid")?.let { "****" + it.takeLast(4) } }
    val permissionsList = remember {
        val packageInfo = context.packageManager.getPackageInfo(context.packageName, PackageManager.GET_PERMISSIONS)
        val permissions = packageInfo.requestedPermissions ?: return@remember emptyList()
        val flags = packageInfo.requestedPermissionsFlags ?: return@remember emptyList()

        permissions.zip(flags.toList())
            .filter { (_, flag) -> flag and PackageInfo.REQUESTED_PERMISSION_GRANTED != 0 }
            .map { (permission, _) -> permission }
    }
    val baseUrl by ApiClient.baseUrlFlow.collectAsStateWithLifecycle(initialValue = null)
    val installedCerts by orchestrator.installedCertsFlow(context).collectAsStateWithLifecycle(initialValue = emptyMap())
    val vitalsStatus by remember { VitalsReportStatus.flow(context) }.collectAsStateWithLifecycle(initialValue = VitalsReportStatus())
    val pendingVitalsReport by remember {
        WorkManager.getInstance(context)
            .getWorkInfosFlow(
                WorkQuery.fromUniqueWorkNames(DeviceVitalsWorker.ON_CHANGE_WORK_NAME, DeviceVitalsWorker.NETWORK_CHANGE_WORK_NAME),
            )
            .map { infos -> infos.lastOrNull { !it.state.isFinished }?.describePending() }
    }.collectAsStateWithLifecycle(initialValue = null)
    // Read again whenever a report finishes, so the screen shows what the device reads now next to what was sent.
    val currentVitals = remember(vitalsStatus) { DeviceVitals.collect(context) }

    var lastError by remember { mutableStateOf<LastError?>(null) }

    LaunchedEffect(Unit) {
        lastError = withContext(Dispatchers.IO) {
            runCatching { readLastError() }.getOrNull()
        }
    }

    val margin = Modifier.padding(horizontal = 20.dp)

    Scaffold(
        modifier = Modifier.fillMaxSize(),
        topBar = {
            TopAppBar(
                title = { Text("Debug information") },
                navigationIcon = {
                    IconButton(onClick = onNavigateBack) {
                        Icon(
                            imageVector = Icons.AutoMirrored.Filled.ArrowBack,
                            contentDescription = "Back",
                        )
                    }
                },
                actions = {
                    IconButton(onClick = onNavigateToLogs) {
                        Icon(Icons.AutoMirrored.Filled.List, contentDescription = "view logs")
                    }
                    IconButton(onClick = {
                        val clipboard = context.getSystemService(ClipboardManager::class.java)
                        if (clipboard == null) {
                            Toast.makeText(context, "Clipboard not available", Toast.LENGTH_SHORT).show()
                            return@IconButton
                        }
                        val info = DebugInformation(
                            packageName = context.packageName,
                            versionName = BuildConfig.VERSION_NAME,
                            longVersionCode = BuildConfig.VERSION_CODE.toLong(),
                            delegatedScopes = delegatedScopes,
                            serverUrl = baseUrl,
                            hostUuidMasked = enrollmentSpecificID,
                            certificateStatus = installedCerts.withoutDistinguishedNames(),
                            permissionList = permissionsList,
                            lastError = lastError,
                            vitalsReport = vitalsStatus,
                        )
                        val infoJson = jsonPretty.encodeToString(info)
                        clipboard.setPrimaryClip(ClipData.newPlainText("fleet debug information", infoJson))
                        Toast.makeText(context, "Debug info copied", Toast.LENGTH_SHORT).show()
                    }) {
                        Icon(Icons.Filled.ContentCopy, contentDescription = "copy debug information")
                    }
                },
            )
        },
        content = { paddingValues ->
            Column(
                Modifier
                    .padding(paddingValues = paddingValues)
                    .verticalScroll(rememberScrollState()),
            ) {
                KeyValue(modifier = margin, key = "Package name", value = context.packageName)
                KeyValue(modifier = margin, key = "Version name", value = BuildConfig.VERSION_NAME)
                KeyValue(modifier = margin, key = "Long version code", value = BuildConfig.VERSION_CODE.toString())
                KeyValue(modifier = margin, key = "Delegated scopes", value = delegatedScopes.toString())
                KeyValue(modifier = margin, key = "Host UUID", value = enrollmentSpecificID)
                KeyValue(modifier = margin, key = "Server URL", value = baseUrl)
                DebugCertificateList(modifier = margin, certificates = installedCerts)
                PermissionList(
                    modifier = margin,
                    permissionsList = permissionsList,
                )
                VitalsSection(
                    modifier = margin,
                    current = currentVitals,
                    status = vitalsStatus,
                    pending = pendingVitalsReport,
                    onSend = { DeviceVitalsWorker.enqueueReport(context) },
                )
                LastErrorSection(modifier = margin, lastError = lastError)
            }
        },
    )
}

@Composable
fun VitalsSection(modifier: Modifier = Modifier, current: DeviceVitals, status: VitalsReportStatus, pending: String?, onSend: () -> Unit) {
    Column(modifier = modifier) {
        Text("Vitals:", fontWeight = FontWeight.Bold)
        Column(modifier = Modifier.padding(start = 20.dp)) {
            Text("on device now: " + current.describe())
            Text("last sent: " + (status.lastSent?.describe() ?: "never"))
            status.lastSentAt?.let { Text("sent at: $it") }
            status.lastFailure?.let {
                Text("last failure at: ${status.lastFailedAt}")
                Text("failure: $it")
            }
            pending?.let { Text("pending: $it") }
            OutlinedButton(onClick = onSend) {
                Text("Send vitals now")
            }
        }
    }
    HorizontalDivider()
}

private fun WorkInfo.describePending(): String = when {
    state == WorkInfo.State.RUNNING -> "sending"
    // A failed attempt waits out WorkManager's backoff before the next one.
    runAttemptCount == 1 -> "retrying after a failed attempt"
    runAttemptCount > 1 -> "retrying after $runAttemptCount failed attempts"
    initialDelayMillis > 0 -> "waiting for the network change to settle"
    else -> "waiting for a network connection"
}

private fun DeviceVitals.describe(): String = if (isEmpty()) "nothing to report" else jsonCompact.encodeToString(this)

@Composable
fun LastErrorSection(modifier: Modifier = Modifier, lastError: LastError?) {
    Column(modifier = modifier) {
        Text("Last error:", fontWeight = FontWeight.Bold)
        Column(modifier = Modifier.padding(start = 20.dp)) {
            if (lastError == null) {
                Text("None")
            } else {
                Text("time: " + lastError.timestamp)
                Text("tag: " + lastError.tag)
                Text("message: " + lastError.message)
            }
        }
    }
}

// Copied debug info gets pasted into tickets and chat. Subject and issuer names often carry the host UUID
// (masked above) or the end user's email, so they stay on screen only.
internal fun CertificateStateMap.withoutDistinguishedNames(): CertificateStateMap =
    mapValues { (_, state) -> state.copy(subject = null, issuer = null) }

@Composable
fun DebugCertificateList(modifier: Modifier = Modifier, certificates: CertificateStateMap) {
    Column(modifier = modifier) {
        Text("Certificate states:", fontWeight = FontWeight.Bold)
        certificates.forEach { (key, value) ->
            Row(modifier = Modifier.padding(bottom = 5.dp, start = 10.dp)) {
                Text(
                    text = key.toString(),
                    fontWeight = FontWeight.Bold,
                    modifier = Modifier.padding(end = 5.dp),
                )
                Column {
                    Text(text = "alias: ${value.alias}")
                    Text(text = "status: ${value.status}")
                    Text(text = "retries: ${value.retries}")
                    Text(text = "uuid: ${value.uuid}")
                    Text(text = "notBefore: ${value.notBefore}")
                    Text(text = "notAfter: ${value.notAfter}")
                    Text(text = "serial: ${value.serialNumber}")
                    Text(text = "keyAlgorithm: ${value.keyAlgorithm}")
                    Text(text = "keySize: ${value.keySize}")
                    Text(text = "csrSignatureAlgorithm: ${value.csrSignatureAlgorithm}")
                    Text(text = "signatureAlgorithm: ${value.signatureAlgorithm}")
                    Text(text = "subject: ${value.subject}")
                    Text(text = "issuer: ${value.issuer}")
                }
            }
        }
    }
    HorizontalDivider()
}

@Composable
fun PermissionList(modifier: Modifier = Modifier, permissionsList: List<String>) {
    Column(modifier = modifier) {
        Text(text = "Permission list:", fontWeight = FontWeight.Bold)
        permissionsList.forEach {
            Row {
                Text(text = "- ", modifier = Modifier.padding(end = 8.dp))
                Text(text = it)
            }
        }
    }
    HorizontalDivider()
}

@Composable
fun KeyValue(modifier: Modifier = Modifier, key: String, value: String?) {
    Text(
        modifier = modifier,
        text = buildAnnotatedString {
            withStyle(style = SpanStyle(fontWeight = FontWeight.Bold)) {
                append(key)
            }
            append(": $value")
        },
    )
    HorizontalDivider()
}

@Preview(showBackground = true)
@Composable
fun DebugCertificateListPreview() {
    MyApplicationTheme {
        DebugCertificateList(
            certificates = mapOf(
                1 to CertificateState(
                    alias = "WIFI-1",
                    status = CertificateStatus.INSTALLED,
                    keyAlgorithm = "RSA",
                    keySize = 4096,
                    csrSignatureAlgorithm = "SHA256withRSA",
                    signatureAlgorithm = "SHA256WITHRSA",
                    subject = "CN=host-123,O=Acme",
                    issuer = "CN=Acme Issuing CA",
                ),
                2 to CertificateState(alias = "VPN-3", status = CertificateStatus.FAILED),
            ),
        )
    }
}

@Serializable
data class DebugInformation(
    @SerialName("package_name")
    val packageName: String,
    @SerialName("version_name")
    val versionName: String,
    @SerialName("long_version_code")
    val longVersionCode: Long,
    @SerialName("delegated_scopes")
    val delegatedScopes: List<String>,
    @SerialName("server_url")
    val serverUrl: String?,
    @SerialName("host_uuid_masked")
    val hostUuidMasked: String?,
    @SerialName("certificate_status")
    val certificateStatus: CertificateStateMap,
    @SerialName("permission_list")
    val permissionList: List<String>,
    @SerialName("last_error")
    val lastError: LastError?,
    @SerialName("vitals_report")
    val vitalsReport: VitalsReportStatus,
)
