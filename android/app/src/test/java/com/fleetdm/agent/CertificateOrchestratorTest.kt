package com.fleetdm.agent

import android.content.Context
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import com.fleetdm.agent.scep.MockScepClient
import com.fleetdm.agent.testutil.FakeCertificateApiClient
import com.fleetdm.agent.testutil.FakeDeviceKeystoreManager
import com.fleetdm.agent.testutil.MockCertificateInstaller
import com.fleetdm.agent.testutil.TestCertificateTemplateFactory
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.math.BigInteger
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json

/**
 * Unit tests for CertificateOrchestrator with DataStore-based certificate tracking.
 *
 * Tests:
 * - DataStore certificate tracking (JSON storage)
 * - Mutex protection for concurrent operations
 * - Optimized API call avoidance
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33]) // Target SDK 33 for testing
class CertificateOrchestratorTest {

    private lateinit var context: Context
    private lateinit var mockScepClient: MockScepClient
    private lateinit var mockInstaller: MockCertificateInstaller
    private lateinit var fakeApiClient: FakeCertificateApiClient
    private lateinit var fakeDeviceKeystoreManager: FakeDeviceKeystoreManager
    private lateinit var orchestrator: CertificateOrchestrator

    private val json = Json {
        ignoreUnknownKeys = true
        encodeDefaults = true
    }

    @Before
    fun setup() = runTest {
        context = RuntimeEnvironment.getApplication()
        mockScepClient = MockScepClient()
        mockInstaller = MockCertificateInstaller()
        fakeApiClient = FakeCertificateApiClient()
        fakeDeviceKeystoreManager = FakeDeviceKeystoreManager()
        orchestrator = CertificateOrchestrator(
            apiClient = fakeApiClient,
            scepClient = mockScepClient,
            deviceKeystoreManager = fakeDeviceKeystoreManager,
        )

        // Clear DataStore before each test
        clearDataStore()
    }

    @After
    fun tearDown() = runTest {
        clearDataStore()
        mockScepClient.reset()
        mockInstaller.reset()
        fakeApiClient.reset()
        fakeDeviceKeystoreManager.reset()
    }

    // ========== Helper Functions ==========

    private suspend fun clearDataStore() {
        context.prefDataStore.edit { preferences ->
            preferences.clear()
        }
    }

    private suspend fun getStoredCertificates(): CertificateStateMap {
        val prefs = context.prefDataStore.data.first()
        val jsonString = prefs[stringPreferencesKey("installed_certificates")] ?: return emptyMap()
        return json.decodeFromString<CertificateStateMap>(jsonString)
    }

    private suspend fun storeTestCertificateInDataStore(
        certificateId: Int,
        alias: String,
        status: CertificateStatus = CertificateStatus.INSTALLED,
        retries: Int = 0,
        statusReportRetries: Int = 0,
        uuid: String = "uuid-1",
        serialNumber: String? = null,
    ) {
        context.prefDataStore.edit { preferences ->
            val existing = preferences[stringPreferencesKey("installed_certificates")]?.let {
                json.decodeFromString<CertificateStateMap>(it)
            } ?: emptyMap()

            val certInfo = CertificateState(
                alias = alias,
                status = status,
                retries = retries,
                statusReportRetries = statusReportRetries,
                uuid = uuid,
                serialNumber = serialNumber,
            )
            val updated = existing.toMutableMap().apply {
                put(certificateId, certInfo)
            }

            val jsonString = json.encodeToString(updated)
            preferences[stringPreferencesKey("installed_certificates")] = jsonString
        }
    }

    // ========== Test category: DataStore certificate tracking ==========

    @Test
    fun `storeCertificateInstallation stores certificate in DataStore`() = runTest {
        // Act
        orchestrator.markCertificateInstalled(context, 123, "test-cert-1", uuid = "uuid-1")

        // Assert
        val stored = getStoredCertificates()
        assertEquals(1, stored.size)
        assertEquals("test-cert-1", stored[123]?.alias)
    }

    @Test
    fun `storeCertificateInstallation handles multiple certificates`() = runTest {
        // Act
        orchestrator.markCertificateInstalled(context, 123, "cert-1", uuid = "uuid-1")
        orchestrator.markCertificateInstalled(context, 456, "cert-2", uuid = "uuid-1")
        orchestrator.markCertificateInstalled(context, 789, "cert-3", uuid = "uuid-1")

        // Assert
        val stored = getStoredCertificates()
        assertEquals(3, stored.size)
        assertEquals("cert-1", stored[123]?.alias)
        assertEquals("cert-2", stored[456]?.alias)
        assertEquals("cert-3", stored[789]?.alias)
    }

    @Test
    fun `storeCertificateInstallation updates existing certificate`() = runTest {
        // Arrange
        orchestrator.markCertificateInstalled(context, 123, "old-alias", uuid = "uuid-1")

        // Act - Update the same certificate ID
        orchestrator.markCertificateInstalled(context, 123, "new-alias", uuid = "uuid-1")

        // Assert
        val stored = getStoredCertificates()
        assertEquals(1, stored.size) // Should not duplicate
        assertEquals("new-alias", stored[123]?.alias) // Should be updated
    }

    @Test
    fun `getCertificateAlias returns null for non-existent certificate`() = runTest {
        // Act
        val alias = orchestrator.getCertificateAlias(context, 999)

        // Assert
        assertNull(alias)
    }

    @Test
    fun `getCertificateAlias retrieves stored certificate`() = runTest {
        // Arrange
        orchestrator.markCertificateInstalled(context, 456, "my-cert", uuid = "uuid-1")

        // Act
        val alias = orchestrator.getCertificateAlias(context, 456)

        // Assert
        assertEquals("my-cert", alias)
    }

    @Test
    fun `getInstalledCertificates returns empty map when DataStore is empty`() = runTest {
        // Act
        val certificates = orchestrator.getCertificateStates(context)

        // Assert
        assertTrue(certificates.isEmpty())
    }

    @Test
    fun `getInstalledCertificates recovers from malformed JSON`() = runTest {
        // Arrange: Manually corrupt DataStore with invalid JSON
        context.prefDataStore.edit { preferences ->
            preferences[stringPreferencesKey("installed_certificates")] = "{ invalid json }"
        }

        // Act: Should not throw, returns empty map
        val certificates = orchestrator.getCertificateStates(context)

        // Assert
        assertTrue(certificates.isEmpty())

        // Verify we can still store new certificates after recovery
        orchestrator.markCertificateInstalled(context, 111, "recovered-cert", uuid = "uuid-1")
        val stored = getStoredCertificates()
        assertEquals(1, stored.size)
        assertEquals("recovered-cert", stored[111]?.alias)
    }

    // ========== Test category: Optimized API call avoidance ==========

    @Test
    fun `isCertificateIdInstalled returns true when certificate tracked and in keystore`() = runTest {
        // Arrange
        val certificateId = 123
        val alias = "device-cert"

        storeTestCertificateInDataStore(certificateId, alias)
        fakeDeviceKeystoreManager.installCert(alias)

        // Act
        val result = orchestrator.isCertificateIdInstalled(context, certificateId)

        // Assert
        assertTrue(result)
    }

    @Test
    fun `isCertificateIdInstalled returns false when certificate not in DataStore`() = runTest {
        // Act
        val result = orchestrator.isCertificateIdInstalled(context, 999)

        // Assert
        assertFalse(result)
    }

    @Test
    fun `isCertificateIdInstalled returns false when certificate tracked but missing from keystore`() = runTest {
        // Arrange: Store in DataStore but not in keystore
        val certificateId = 456
        val alias = "missing-cert"

        storeTestCertificateInDataStore(certificateId, alias)
        // Note: Certificate is in DataStore but not installed in keystore

        // Note: isCertificateInstalled() uses real DevicePolicyManager, not mockInstaller
        // So this test verifies DataStore logic only. The keystore check will return false
        // because the certificate doesn't actually exist in Robolectric's shadow DPM.

        // Act
        val result = orchestrator.isCertificateIdInstalled(context, certificateId)

        // Assert
        assertFalse(result)
    }

    // ========== Test category: UUID-based reinstallation ==========

    @Test
    fun `enrollCertificate handles uuid-based reinstallation correctly`() = runTest {
        data class TestCase(
            val name: String,
            val initialStatus: CertificateStatus,
            val inKeystore: Boolean,
            val storedUuid: String,
            val requestedUuid: String,
            val expectApiCall: Boolean,
            val expectPermanentlyFailed: Boolean = false,
        )

        val testCases = listOf(
            TestCase(
                name = "skips installed cert when uuid matches",
                initialStatus = CertificateStatus.INSTALLED,
                inKeystore = true,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-1",
                expectApiCall = false,
            ),
            TestCase(
                name = "skips installed_unreported cert when uuid matches",
                initialStatus = CertificateStatus.INSTALLED_UNREPORTED,
                inKeystore = true,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-1",
                expectApiCall = false,
            ),
            TestCase(
                name = "installs over when uuid changes",
                initialStatus = CertificateStatus.INSTALLED,
                inKeystore = true,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-2",
                expectApiCall = true,
            ),
            TestCase(
                name = "retries failed cert when uuid changes",
                initialStatus = CertificateStatus.FAILED,
                inKeystore = false,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-2",
                expectApiCall = true,
            ),
            TestCase(
                name = "skips failed cert when uuid is same",
                initialStatus = CertificateStatus.FAILED,
                inKeystore = false,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-1",
                expectApiCall = false,
                expectPermanentlyFailed = true,
            ),
        )

        for (case in testCases) {
            // Reset state between test cases
            clearDataStore()
            fakeApiClient.reset()
            fakeDeviceKeystoreManager.reset()

            // Arrange
            val state = CertificateState(
                alias = "test-cert",
                status = case.initialStatus,
                retries = if (case.initialStatus == CertificateStatus.FAILED) 3 else 0,
                uuid = case.storedUuid,
            )
            orchestrator.storeCertificateState(context, 123, state)

            if (case.inKeystore) {
                fakeDeviceKeystoreManager.installCert("test-cert")
            }

            // Act
            val hostCert = HostCertificate(
                id = 123,
                status = "delivered",
                operation = "install",
                uuid = case.requestedUuid,
            )
            val results = orchestrator.enrollCertificates(context, listOf(hostCert))

            // Assert
            assertEquals("${case.name}: should have 1 result", 1, results.size)

            if (case.expectApiCall) {
                assertEquals(
                    "${case.name}: should call API",
                    1,
                    fakeApiClient.getCertificateTemplateCalls.size,
                )
            } else {
                assertTrue(
                    "${case.name}: should skip API call",
                    fakeApiClient.getCertificateTemplateCalls.isEmpty(),
                )
                if (case.expectPermanentlyFailed) {
                    assertTrue(
                        "${case.name}: should return permanently failed",
                        results[123] is CertificateEnrollmentHandler.EnrollmentResult.PermanentlyFailed,
                    )
                } else {
                    assertTrue(
                        "${case.name}: should return success",
                        results[123] is CertificateEnrollmentHandler.EnrollmentResult.Success,
                    )
                }
            }
        }
    }

    // ========== Test category: Mutex protection (concurrency) ==========

    @Test
    fun `concurrent certificate storage does not lose data`() = runTest {
        // Arrange: 10 different certificate IDs
        val certificateIds = (1..10).toList()

        // Act: Store all in parallel
        val jobs = certificateIds.map { certId ->
            launch {
                orchestrator.markCertificateInstalled(
                    context,
                    certId,
                    "cert-$certId",
                    uuid = "uuid-1",
                )
            }
        }
        jobs.forEach { it.join() }

        // Assert: All 10 certificates should be stored
        val stored = getStoredCertificates()
        assertEquals("All 10 certificates should be stored", 10, stored.size)

        // Verify each certificate is present
        certificateIds.forEach { certId ->
            assertEquals("cert-$certId", stored[certId]?.alias)
        }
    }

    @Test
    fun `rapid sequential certificate storage preserves all data`() = runTest {
        // Act: Store 5 certificates rapidly in sequence
        repeat(5) { index ->
            orchestrator.markCertificateInstalled(context, index * 100, "cert-$index", uuid = "uuid-1")
        }

        // Assert: All 5 should be stored
        val stored = getStoredCertificates()
        assertEquals(5, stored.size)

        repeat(5) { index ->
            assertEquals("cert-$index", stored[index * 100]?.alias)
        }
    }

    @Test
    fun `concurrent reads during writes see consistent data`() = runTest {
        // Arrange: Pre-populate with some certificates
        orchestrator.markCertificateInstalled(context, 1, "cert-1", uuid = "uuid-1")
        orchestrator.markCertificateInstalled(context, 2, "cert-2", uuid = "uuid-1")

        // Act: Concurrent write and read
        val writeJob = launch {
            orchestrator.markCertificateInstalled(context, 3, "cert-3", uuid = "uuid-1")
        }

        val readJob = launch {
            val certificates = orchestrator.getCertificateStates(context)
            // Should see either 2 or 3 certificates (before or after write), but data should be consistent
            assertTrue(certificates.size >= 2)
        }

        writeJob.join()
        readJob.join()

        // Assert: Final state should have all 3
        val stored = getStoredCertificates()
        assertEquals(3, stored.size)
    }

    // ========== Test category: Integration tests ==========

    @Test
    fun `full enrollment flow stores certificate in DataStore after success`() = runTest {
        // Note: This test is limited because we can't easily mock ApiClient (it's an object)
        // Instead, we verify that if enrollment succeeds, DataStore storage happens

        // We'll test this by verifying the storeCertificateInstallation call happens
        // after a successful mock enrollment via the handler directly

        val template = TestCertificateTemplateFactory.create(id = 123, name = "test-cert")

        // Create handler with mock client and installer
        val handler = CertificateEnrollmentHandler(
            scepClient = mockScepClient,
            certificateInstaller = mockInstaller,
        )

        // Act: Perform enrollment
        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Assert: Enrollment succeeded
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Success)

        // Manually verify the pattern - orchestrator would call storeCertificateInstallation
        val alias = (result as CertificateEnrollmentHandler.EnrollmentResult.Success).alias
        orchestrator.markCertificateInstalled(context, 123, alias, uuid = "uuid-1")

        // Verify it was stored
        val storedAlias = orchestrator.getCertificateAlias(context, 123)
        assertNotNull(storedAlias)
        assertEquals(alias, storedAlias)
    }

    @Test
    fun `failed enrollment does not store in DataStore`() = runTest {
        // Arrange: Make SCEP enrollment fail
        mockScepClient.shouldThrowEnrollmentException = true

        val template = TestCertificateTemplateFactory.create(id = 456, name = "failing-cert")

        val handler = CertificateEnrollmentHandler(
            scepClient = mockScepClient,
            certificateInstaller = mockInstaller,
        )

        // Act
        val result = handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Assert: Enrollment failed
        assertTrue(result is CertificateEnrollmentHandler.EnrollmentResult.Failure)

        // Verify nothing was stored (orchestrator wouldn't call store on failure)
        val stored = getStoredCertificates()
        assertTrue(stored.isEmpty())
    }

    @Test
    fun `enrollment with custom installer uses provided installer`() = runTest {
        // This test verifies the dependency injection pattern works
        val customInstaller = MockCertificateInstaller()
        val template = TestCertificateTemplateFactory.create(id = 789, name = "custom-cert")

        val handler = CertificateEnrollmentHandler(
            scepClient = mockScepClient,
            certificateInstaller = customInstaller,
        )

        // Act
        handler.handleEnrollment(template, TestCertificateTemplateFactory.DEFAULT_SCEP_URL)

        // Assert: Custom installer was used
        assertTrue(customInstaller.wasInstallCalled)
        assertEquals("custom-cert", customInstaller.capturedAlias)

        // Original installer was not used
        assertFalse(mockInstaller.wasInstallCalled)
    }

    // ========== Test category: Certificate cleanup ==========

    // --- removeCertificateState tests ---

    @Test
    fun `removeCertificateState removes certificate from DataStore`() = runTest {
        // Arrange: Store 3 certificates
        storeTestCertificateInDataStore(1, "cert-1")
        storeTestCertificateInDataStore(2, "cert-2")
        storeTestCertificateInDataStore(3, "cert-3")

        // Act: Remove certificate 2
        orchestrator.removeCertificateState(context, 2)

        // Assert: Only 1 and 3 remain
        val stored = getStoredCertificates()
        assertEquals(2, stored.size)
        assertTrue(stored.containsKey(1))
        assertFalse(stored.containsKey(2))
        assertTrue(stored.containsKey(3))
        assertEquals("cert-1", stored[1]?.alias)
        assertEquals("cert-3", stored[3]?.alias)
    }

    @Test
    fun `removeCertificateState handles non-existent certificate gracefully`() = runTest {
        // Arrange: Store 2 certificates
        storeTestCertificateInDataStore(1, "cert-1")
        storeTestCertificateInDataStore(2, "cert-2")

        // Act: Try to remove non-existent certificate
        orchestrator.removeCertificateState(context, 999)

        // Assert: No exception thrown, DataStore unchanged
        val stored = getStoredCertificates()
        assertEquals(2, stored.size)
        assertTrue(stored.containsKey(1))
        assertTrue(stored.containsKey(2))
    }

    @Test
    fun `removeCertificateState handles corrupted DataStore gracefully`() = runTest {
        // Arrange: Corrupt DataStore with invalid JSON
        context.prefDataStore.edit { preferences ->
            preferences[stringPreferencesKey("installed_certificates")] = "{ invalid json }"
        }

        // Act: Try to remove certificate (should not throw)
        orchestrator.removeCertificateState(context, 123)

        // Assert: No exception, operation succeeds
        // DataStore should be cleared/reset
        val stored = getStoredCertificates()
        assertTrue(stored.isEmpty())
    }

    @Test
    fun `concurrent removeCertificateState operations are thread-safe`() = runTest {
        // Arrange: Store 10 certificates
        repeat(10) { id ->
            storeTestCertificateInDataStore(id + 1, "cert-${id + 1}")
        }

        // Act: Remove certificates 2, 4, 6, 8, 10 in parallel
        val jobs = listOf(2, 4, 6, 8, 10).map { certId ->
            launch {
                orchestrator.removeCertificateState(context, certId)
            }
        }
        jobs.forEach { it.join() }

        // Assert: Only odd-numbered certificates remain (1, 3, 5, 7, 9)
        val stored = getStoredCertificates()
        assertEquals(5, stored.size)
        listOf(1, 3, 5, 7, 9).forEach { id ->
            assertTrue("Certificate $id should exist", stored.containsKey(id))
        }
        listOf(2, 4, 6, 8, 10).forEach { id ->
            assertFalse("Certificate $id should not exist", stored.containsKey(id))
        }
    }

    @Test
    fun `cleanupRemovedCertificates reports failure when keystore removal fails`() = runTest {
        // Arrange: Store a cert in DataStore and keystore
        val certificateId = 123
        val alias = "test-cert"
        storeTestCertificateInDataStore(certificateId, alias, CertificateStatus.INSTALLED)
        fakeDeviceKeystoreManager.installCert(alias)

        // Configure keystore removal to fail
        fakeDeviceKeystoreManager.removeKeyPairShouldSucceed = false

        val hostCertificates = listOf(
            HostCertificate(id = certificateId, status = "verified", operation = "remove", uuid = "uuid-1"),
        )

        // Act
        val results = orchestrator.cleanupRemovedCertificates(context, hostCertificates)

        // Assert: Result should indicate failure
        assertEquals(1, results.size)
        assertTrue("Should return failure", results[certificateId] is CleanupResult.Failure)
        val failure = results[certificateId] as CleanupResult.Failure
        assertFalse("Should not retry", failure.shouldRetry)

        // Assert: API was called to report failure
        assertEquals(1, fakeApiClient.updateStatusCalls.size)
        assertEquals(UpdateCertificateStatusStatus.FAILED, fakeApiClient.updateStatusCalls[0].status)
        assertEquals(UpdateCertificateStatusOperation.REMOVE, fakeApiClient.updateStatusCalls[0].operationType)

        // Assert: Certificate should still be in keystore (removal failed)
        assertTrue("Cert should still be in keystore", fakeDeviceKeystoreManager.hasKeyPair(alias))

        // Assert: DataStore state should remain INSTALLED (not changed to REMOVED)
        val stored = getStoredCertificates()
        assertEquals(CertificateStatus.INSTALLED, stored[certificateId]?.status)
    }

    @Test
    fun `cleanupRemovedCertificates handles removal flow correctly`() = runTest {
        data class StoredCert(val id: Int, val status: CertificateStatus = CertificateStatus.INSTALLED)
        data class ExpectedCert(val id: Int, val status: CertificateStatus?, val deleted: Boolean = false)
        data class TestCase(
            val name: String,
            val stored: List<StoredCert>,
            val hostCertificates: List<HostCertificate>,
            val expectedResultIds: Set<Int>,
            val expectedState: List<ExpectedCert>,
        )

        fun hostCert(id: Int, op: String) = HostCertificate(id, "verified", op, uuid = "uuid-1")

        // With FakeCertificateApiClient returning success, removals transition to REMOVED status.
        val testCases = listOf(
            TestCase(
                name = "marks INSTALLED cert as REMOVED when operation=remove",
                stored = listOf(StoredCert(1), StoredCert(2), StoredCert(3)),
                hostCertificates = listOf(hostCert(1, "install"), hostCert(2, "remove"), hostCert(3, "install")),
                expectedResultIds = setOf(2),
                expectedState = listOf(
                    ExpectedCert(1, CertificateStatus.INSTALLED),
                    ExpectedCert(2, CertificateStatus.REMOVED),
                    ExpectedCert(3, CertificateStatus.INSTALLED),
                ),
            ),
            TestCase(
                name = "skips already REMOVED cert",
                stored = listOf(StoredCert(1), StoredCert(2, CertificateStatus.REMOVED)),
                hostCertificates = listOf(hostCert(1, "install"), hostCert(2, "remove")),
                expectedResultIds = setOf(2),
                expectedState = listOf(
                    ExpectedCert(1, CertificateStatus.INSTALLED),
                    ExpectedCert(2, CertificateStatus.REMOVED),
                ),
            ),
            TestCase(
                name = "saves non-existent cert as REMOVED to prevent re-notification",
                stored = listOf(StoredCert(1)),
                hostCertificates = listOf(hostCert(1, "install"), hostCert(2, "remove")),
                expectedResultIds = setOf(2),
                expectedState = listOf(
                    ExpectedCert(1, CertificateStatus.INSTALLED),
                    ExpectedCert(2, CertificateStatus.REMOVED), // Direct REMOVED for certs not in DataStore
                ),
            ),
            TestCase(
                name = "deletes orphaned REMOVED cert from DataStore",
                stored = listOf(StoredCert(1), StoredCert(2), StoredCert(3, CertificateStatus.REMOVED)),
                hostCertificates = listOf(hostCert(1, "install"), hostCert(2, "install")),
                expectedResultIds = setOf(3),
                expectedState = listOf(
                    ExpectedCert(1, CertificateStatus.INSTALLED),
                    ExpectedCert(2, CertificateStatus.INSTALLED),
                    ExpectedCert(3, null, deleted = true),
                ),
            ),
            TestCase(
                name = "marks orphaned INSTALLED cert as REMOVED",
                stored = listOf(StoredCert(1), StoredCert(2), StoredCert(3)),
                hostCertificates = listOf(hostCert(1, "install"), hostCert(2, "install")),
                expectedResultIds = setOf(3),
                expectedState = listOf(
                    ExpectedCert(1, CertificateStatus.INSTALLED),
                    ExpectedCert(2, CertificateStatus.INSTALLED),
                    ExpectedCert(3, CertificateStatus.REMOVED),
                ),
            ),
            TestCase(
                name = "returns empty when all are install operations",
                stored = listOf(StoredCert(1), StoredCert(2)),
                hostCertificates = listOf(hostCert(1, "install"), hostCert(2, "install")),
                expectedResultIds = emptySet(),
                expectedState = listOf(
                    ExpectedCert(1, CertificateStatus.INSTALLED),
                    ExpectedCert(2, CertificateStatus.INSTALLED),
                ),
            ),
        )

        for (case in testCases) {
            clearDataStore()
            case.stored.forEach { storeTestCertificateInDataStore(it.id, "cert-${it.id}", it.status) }

            val results = orchestrator.cleanupRemovedCertificates(context, case.hostCertificates)
            val stored = getStoredCertificates()

            assertEquals("Result IDs - ${case.name}", case.expectedResultIds, results.keys)
            for (expected in case.expectedState) {
                if (expected.deleted) {
                    assertFalse("Cert ${expected.id} should be deleted - ${case.name}", stored.containsKey(expected.id))
                } else {
                    assertEquals("Cert ${expected.id} status - ${case.name}", expected.status, stored[expected.id]?.status)
                }
            }
        }
    }

    @Test
    fun `cleanupRemovedCertificates stores correct uuid during removal`() = runTest {
        // This test verifies uuid handling during certificate removal for various scenarios.
        data class TestCase(
            val name: String,
            val storedStatus: CertificateStatus,
            val storedUuid: String,
            val requestedUuid: String,
            val inKeystore: Boolean = false,
            val apiShouldFail: Boolean = false,
            val expectApiCall: Boolean,
            val expectedUuid: String,
            val expectedStatus: CertificateStatus,
        )

        // Note: "skips already REMOVED cert when uuid matches" is tested in
        // `cleanupRemovedCertificates handles removal flow correctly`
        val testCases = listOf(
            TestCase(
                name = "reports to server when REMOVED cert has uuid change",
                storedStatus = CertificateStatus.REMOVED,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-2",
                expectApiCall = true,
                expectedUuid = "uuid-2",
                expectedStatus = CertificateStatus.REMOVED,
            ),
            TestCase(
                name = "marks as unreported when REMOVED cert has uuid change and API fails",
                storedStatus = CertificateStatus.REMOVED,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-2",
                apiShouldFail = true,
                expectApiCall = true,
                expectedUuid = "uuid-2",
                expectedStatus = CertificateStatus.REMOVED_UNREPORTED, // API failed, so mark for retry
            ),
            TestCase(
                name = "skips REMOVED_UNREPORTED cert when uuid matches",
                storedStatus = CertificateStatus.REMOVED_UNREPORTED,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-1",
                expectApiCall = false,
                expectedUuid = "uuid-1",
                expectedStatus = CertificateStatus.REMOVED_UNREPORTED, // Stays unreported, retry logic will handle it
            ),
            TestCase(
                name = "reports to server when REMOVED_UNREPORTED cert has uuid change",
                storedStatus = CertificateStatus.REMOVED_UNREPORTED,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-2",
                expectApiCall = true,
                expectedUuid = "uuid-2",
                expectedStatus = CertificateStatus.REMOVED, // Successfully reported, transitions to REMOVED
            ),
            TestCase(
                name = "stays unreported when REMOVED_UNREPORTED cert has uuid change and API fails",
                storedStatus = CertificateStatus.REMOVED_UNREPORTED,
                storedUuid = "uuid-1",
                requestedUuid = "uuid-2",
                apiShouldFail = true,
                expectApiCall = true,
                expectedUuid = "uuid-2",
                expectedStatus = CertificateStatus.REMOVED_UNREPORTED, // API failed, stays unreported for retry
            ),
        )

        for (case in testCases) {
            // Reset state between test cases
            clearDataStore()
            fakeApiClient.reset()
            fakeDeviceKeystoreManager.reset()

            // Arrange: Store a cert with the specified status and uuid
            storeTestCertificateInDataStore(
                certificateId = 123,
                alias = "test-cert",
                status = case.storedStatus,
                uuid = case.storedUuid,
            )

            if (case.inKeystore) {
                fakeDeviceKeystoreManager.installCert("test-cert")
            }

            if (case.apiShouldFail) {
                fakeApiClient.updateCertificateStatusHandler = { Result.failure(Exception("network error")) }
            }

            // Act: Request removal with the specified uuid
            val hostCert = HostCertificate(id = 123, status = "verified", operation = "remove", uuid = case.requestedUuid)
            orchestrator.cleanupRemovedCertificates(context, listOf(hostCert))

            // Assert: Check if API was called
            if (case.expectApiCall) {
                assertEquals(
                    "${case.name}: should call updateCertificateStatus",
                    1,
                    fakeApiClient.updateStatusCalls.size,
                )
                assertEquals(
                    "${case.name}: should report VERIFIED status",
                    UpdateCertificateStatusStatus.VERIFIED,
                    fakeApiClient.updateStatusCalls[0].status,
                )
            } else {
                assertTrue(
                    "${case.name}: should not call API",
                    fakeApiClient.updateStatusCalls.isEmpty(),
                )
            }

            // Assert: Check stored uuid is updated
            val stored = getStoredCertificates()
            assertEquals(
                "${case.name}: stored uuid should be ${case.expectedUuid}",
                case.expectedUuid,
                stored[123]?.uuid,
            )

            // Assert: Check status
            assertEquals(
                "${case.name}: status should be ${case.expectedStatus}",
                case.expectedStatus,
                stored[123]?.status,
            )
        }
    }

    // ========== Test category: Team change (same alias, different cert IDs) ==========

    @Test
    fun `team change - old cert removed and new cert installed with same alias`() = runTest {
        // Scenario: Host moves between teams. Old team's cert (ID 14) is removed,
        // new team's cert (ID 20) is installed. Both use the same alias "cert-1".

        // Arrange: Old cert is installed
        storeTestCertificateInDataStore(
            certificateId = 14,
            alias = "cert-1",
            status = CertificateStatus.INSTALLED,
            uuid = "old-uuid",
        )
        fakeDeviceKeystoreManager.installCert("cert-1")

        // Configure API to return template for new cert
        fakeApiClient.getCertificateTemplateHandler = { certId ->
            if (certId == 20) {
                Result.success(
                    CertificateTemplateResult(
                        template = GetCertificateTemplateResponse(
                            id = 20,
                            name = "cert-1",
                            certificateAuthorityId = 1,
                            certificateAuthorityName = "TestCA",
                            createdAt = "2025-01-01T00:00:00Z",
                            subjectName = "CN=test",
                            certificateAuthorityType = "custom_scep_proxy",
                            status = "delivered",
                        ),
                        scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
                    ),
                )
            } else {
                Result.failure(Exception("Unexpected cert ID: $certId"))
            }
        }
        mockInstaller.shouldSucceed = true

        val hostCertificates = listOf(
            HostCertificate(id = 14, status = "verified", operation = "remove", uuid = "old-uuid"),
            HostCertificate(id = 20, status = "delivered", operation = "install", uuid = "new-uuid"),
        )

        // Act: Cleanup removes old cert
        val cleanupResults = orchestrator.cleanupRemovedCertificates(context, hostCertificates)

        // Assert: Cleanup
        // Note: Cleanup now processes only certificate 14 (operation="remove")
        // Certificate 20 is NOT processed (no longer marked for removal due to null UUID check removed)
        assertEquals(1, cleanupResults.size)
        assertTrue(cleanupResults[14] is CleanupResult.Success)
        assertNull("Certificate 20 should not be in cleanup results", cleanupResults[20])
        assertFalse("Old cert should be removed from keystore", fakeDeviceKeystoreManager.hasKeyPair("cert-1"))

        // Act: Enrollment installs new cert
        val installCerts = hostCertificates.filter { it.shouldInstall() }
        val enrollResults = orchestrator.enrollCertificates(context, installCerts, mockInstaller)

        // Assert: Enrollment
        assertEquals(1, enrollResults.size)
        assertTrue(
            "Expected enrollment success but got: ${enrollResults[20]}",
            enrollResults[20] is CertificateEnrollmentHandler.EnrollmentResult.Success,
        )
        assertTrue("Installer should have been called", mockInstaller.wasInstallCalled)
        assertEquals("cert-1", mockInstaller.capturedAlias)

        // Assert: Both certs tracked independently by ID with correct UUIDs
        val stored = getStoredCertificates()
        assertEquals(2, stored.size)
        assertEquals(CertificateStatus.REMOVED, stored[14]?.status)
        assertEquals("cert-1", stored[14]?.alias)
        assertEquals("old-uuid", stored[14]?.uuid)
        assertEquals(CertificateStatus.INSTALLED, stored[20]?.status)
        assertEquals("cert-1", stored[20]?.alias)
        assertEquals("new-uuid", stored[20]?.uuid)
    }

    @Test
    fun `uuid change - same certificate installed over when uuid changes`() = runTest {
        // Scenario: Server changes UUID for same certificate ID (e.g., certificate renewal).
        // Certificate ID 123 is already installed with old-uuid.
        // Server sends certificate ID 123 with new-uuid.
        // Expected: Certificate installed directly over existing (no removal step).

        // Arrange: Certificate installed with old UUID
        val certificateId = 123
        val alias = "cert-1"
        val oldUuid = "old-uuid"
        val newUuid = "new-uuid"

        storeTestCertificateInDataStore(
            certificateId = certificateId,
            alias = alias,
            status = CertificateStatus.INSTALLED,
            uuid = oldUuid,
        )
        fakeDeviceKeystoreManager.installCert(alias)

        // Configure API to return certificate template
        fakeApiClient.getCertificateTemplateHandler = { certId ->
            if (certId == certificateId) {
                Result.success(
                    CertificateTemplateResult(
                        template = GetCertificateTemplateResponse(
                            id = certificateId,
                            name = alias,
                            certificateAuthorityId = 1,
                            certificateAuthorityName = "TestCA",
                            createdAt = "2025-01-01T00:00:00Z",
                            subjectName = "CN=test",
                            certificateAuthorityType = "custom_scep_proxy",
                            status = "delivered",
                        ),
                        scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
                    ),
                )
            } else {
                Result.failure(Exception("Unexpected cert ID: $certId"))
            }
        }
        mockInstaller.shouldSucceed = true

        // Host certificate with new UUID and install operation
        val hostCertificates = listOf(
            HostCertificate(
                id = certificateId,
                status = "delivered",
                operation = "install",
                uuid = newUuid,
            ),
        )

        // Act: Cleanup should NOT process certificate with UUID mismatch (only operation="remove")
        val cleanupResults = orchestrator.cleanupRemovedCertificates(context, hostCertificates)

        // Assert: Cleanup should be empty (certificate not marked for removal)
        assertEquals(0, cleanupResults.size)
        assertTrue("Certificate should still exist in keystore", fakeDeviceKeystoreManager.hasKeyPair(alias))

        // Assert: State unchanged after cleanup (still INSTALLED with old UUID)
        val afterCleanup = getStoredCertificates()
        assertEquals(1, afterCleanup.size)
        assertEquals(CertificateStatus.INSTALLED, afterCleanup[certificateId]?.status)
        assertEquals(alias, afterCleanup[certificateId]?.alias)
        assertEquals(oldUuid, afterCleanup[certificateId]?.uuid) // UUID not updated during cleanup

        // Act: Enrollment detects UUID change and installs over existing
        val installCerts = hostCertificates.filter { it.shouldInstall() }
        val enrollResults = orchestrator.enrollCertificates(context, installCerts, mockInstaller)

        // Assert: Certificate successfully installed (overwrote old one)
        assertEquals(1, enrollResults.size)
        assertTrue(
            "Expected enrollment success but got: ${enrollResults[certificateId]}",
            enrollResults[certificateId] is CertificateEnrollmentHandler.EnrollmentResult.Success,
        )
        assertTrue("Installer should have been called", mockInstaller.wasInstallCalled)
        assertEquals(alias, mockInstaller.capturedAlias)

        // Assert: Final state is INSTALLED with new UUID (no REMOVED intermediate state)
        val afterEnrollment = getStoredCertificates()
        assertEquals(1, afterEnrollment.size)
        assertEquals(CertificateStatus.INSTALLED, afterEnrollment[certificateId]?.status)
        assertEquals(alias, afterEnrollment[certificateId]?.alias)
        assertEquals(newUuid, afterEnrollment[certificateId]?.uuid) // UUID updated via install-over

        // Assert: API calls made correctly
        val updateCalls = fakeApiClient.updateStatusCalls

        // 1. NO removal status should be reported (UUID mismatch doesn't trigger removal)
        val removalCall = updateCalls.find {
            it.certificateId == certificateId && it.operationType == UpdateCertificateStatusOperation.REMOVE
        }
        assertNull("No removal status should be reported", removalCall)

        // 2. Certificate template fetched during enrollment
        assertTrue("Certificate template should be fetched", fakeApiClient.getCertificateTemplateCalls.contains(certificateId))

        // 3. Installation status reported during enrollment
        val installCall = updateCalls.find {
            it.certificateId == certificateId && it.operationType == UpdateCertificateStatusOperation.INSTALL
        }
        assertNotNull("Installation status should be reported to server", installCall)
        assertEquals(UpdateCertificateStatusStatus.VERIFIED, installCall?.status)
    }

    // ========== Test category: Issued certificate details ==========

    @Test
    fun `enrollment stores issued certificate details`() = runTest {
        data class TestCase(val name: String, val reportSucceeds: Boolean, val expectedStatus: CertificateStatus)

        val testCases = listOf(
            TestCase("status reported", reportSucceeds = true, CertificateStatus.INSTALLED),
            TestCase("status report failed", reportSucceeds = false, CertificateStatus.INSTALLED_UNREPORTED),
        )

        mockScepClient.issuerName = "CN=Acme Issuing CA"
        for (case in testCases) {
            clearDataStore()
            fakeApiClient.getCertificateTemplateHandler = { certId ->
                Result.success(
                    CertificateTemplateResult(
                        template = TestCertificateTemplateFactory.create(
                            id = certId,
                            name = "wifi-cert",
                            subjectName = "CN=host-123,O=Acme",
                            status = "delivered",
                            signatureAlgorithm = "SHA384withRSA",
                        ),
                        scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
                    ),
                )
            }
            fakeApiClient.updateCertificateStatusHandler = {
                if (case.reportSucceeds) Result.success(Unit) else Result.failure(Exception("network down"))
            }

            val results = orchestrator.enrollCertificates(
                context,
                listOf(HostCertificate(id = 7, status = "delivered", operation = "install", uuid = "uuid-7")),
                mockInstaller,
            )

            assertTrue("${case.name}: result", results[7] is CertificateEnrollmentHandler.EnrollmentResult.Success)
            val stored = getStoredCertificates()[7]
            assertNotNull("${case.name}: stored", stored)
            assertEquals("${case.name}: status", case.expectedStatus, stored!!.status)
            // MockScepClient issues a 2048-bit RSA certificate signed with SHA256withRSA, whatever the template says.
            assertEquals("${case.name}: keyAlgorithm", "RSA", stored.keyAlgorithm)
            assertEquals("${case.name}: keySize", 2048, stored.keySize)
            assertEquals("${case.name}: csrSignatureAlgorithm", "SHA384withRSA", stored.csrSignatureAlgorithm)
            assertTrue(
                "${case.name}: signatureAlgorithm was ${stored.signatureAlgorithm}",
                "SHA256withRSA".equals(stored.signatureAlgorithm, ignoreCase = true),
            )
            assertEquals("${case.name}: subject", "CN=host-123,O=Acme", stored.subject)
            assertEquals("${case.name}: issuer", "CN=Acme Issuing CA", stored.issuer)
        }
    }

    @Test
    fun `stored state without issued certificate details still loads`() = runTest {
        val savedBeforeUpgrade = """{"5":{"alias":"vpn-cert","status":"installed","retries":0,""" +
            """"status_report_retries":0,"uuid":"uuid-5","not_after":"2027-01-01T00:00:00Z",""" +
            """"not_before":"2026-01-01T00:00:00Z","serial_number":"1a2b"}}"""
        context.prefDataStore.edit { it[stringPreferencesKey("installed_certificates")] = savedBeforeUpgrade }

        val state = orchestrator.getCertificateStates(context)[5]

        assertNotNull(state)
        assertEquals("vpn-cert", state!!.alias)
        assertEquals(CertificateStatus.INSTALLED, state.status)
        assertEquals("1a2b", state.serialNumber)
        assertNull(state.keyAlgorithm)
        assertNull(state.keySize)
        assertNull(state.csrSignatureAlgorithm)
        assertNull(state.signatureAlgorithm)
        assertNull(state.subject)
        assertNull(state.issuer)
    }

    @Test
    fun `backfill fills in details for installed certificates read from the keystore`() = runTest {
        storeTestCertificateInDataStore(1, "wifi-cert", CertificateStatus.INSTALLED, uuid = "uuid-1")
        storeTestCertificateInDataStore(2, "vpn-cert", CertificateStatus.INSTALLED_UNREPORTED, uuid = "uuid-2")
        fakeDeviceKeystoreManager.certificateChains["wifi-cert"] =
            listOf(MockScepClient.issueCertificate("CN=host-1,O=Acme", "CN=Acme Issuing CA"))
        fakeDeviceKeystoreManager.certificateChains["vpn-cert"] =
            listOf(MockScepClient.issueCertificate("CN=host-2,O=Acme", "CN=Acme VPN CA"))

        val filled = orchestrator.backfillCertificateDetails(context)

        assertEquals(listOf(1, 2), filled.sorted())
        val stored = getStoredCertificates()
        for ((id, subject, issuer) in listOf(
            Triple(1, "CN=host-1,O=Acme", "CN=Acme Issuing CA"),
            Triple(2, "CN=host-2,O=Acme", "CN=Acme VPN CA"),
        )) {
            val state = stored[id]!!
            assertEquals("$id: keyAlgorithm", "RSA", state.keyAlgorithm)
            assertEquals("$id: keySize", 2048, state.keySize)
            assertTrue("$id: signatureAlgorithm", "SHA256withRSA".equals(state.signatureAlgorithm, ignoreCase = true))
            assertEquals("$id: subject", subject, state.subject)
            assertEquals("$id: issuer", issuer, state.issuer)
            assertNull("$id: csrSignatureAlgorithm isn't knowable from the keystore", state.csrSignatureAlgorithm)
        }
        assertEquals(CertificateStatus.INSTALLED, stored[1]!!.status)
        assertEquals(CertificateStatus.INSTALLED_UNREPORTED, stored[2]!!.status)
        assertEquals("uuid-2", stored[2]!!.uuid)

        // A second run has nothing left to read.
        val callsAfterFirstRun = fakeDeviceKeystoreManager.getCertificateChainCalls
        assertTrue(orchestrator.backfillCertificateDetails(context).isEmpty())
        assertEquals(callsAfterFirstRun, fakeDeviceKeystoreManager.getCertificateChainCalls)
    }

    @Test
    fun `backfill skips certificates it should not or cannot read`() = runTest {
        val leaf = MockScepClient.issueCertificate("CN=host,O=Acme", "CN=Acme Issuing CA")
        val skippedStatuses = listOf(
            CertificateStatus.FAILED,
            CertificateStatus.RETRY,
            CertificateStatus.REMOVED,
            CertificateStatus.REMOVED_UNREPORTED,
        )
        skippedStatuses.forEachIndexed { index, status ->
            storeTestCertificateInDataStore(index + 1, "cert-$status", status)
            fakeDeviceKeystoreManager.certificateChains["cert-$status"] = listOf(leaf)
        }
        // Installed but the keystore won't return its chain (access revoked or credentials cleared).
        storeTestCertificateInDataStore(10, "unreadable-cert", CertificateStatus.INSTALLED)

        val filled = orchestrator.backfillCertificateDetails(context)

        assertTrue(filled.isEmpty())
        assertEquals("only the installed certificate is read", 1, fakeDeviceKeystoreManager.getCertificateChainCalls)
        getStoredCertificates().values.forEach { assertFalse("${it.alias} unchanged", it.hasIssuedDetails()) }
    }

    @Test
    fun `backfill skips an alias held by two installed certificates`() = runTest {
        storeTestCertificateInDataStore(14, "cert-1", CertificateStatus.INSTALLED, uuid = "old-uuid")
        storeTestCertificateInDataStore(20, "cert-1", CertificateStatus.INSTALLED, uuid = "new-uuid")
        fakeDeviceKeystoreManager.certificateChains["cert-1"] =
            listOf(MockScepClient.issueCertificate("CN=host,O=Acme", "CN=Acme Issuing CA"))

        assertTrue(orchestrator.backfillCertificateDetails(context).isEmpty())
        assertEquals(0, fakeDeviceKeystoreManager.getCertificateChainCalls)
        getStoredCertificates().values.forEach { assertFalse("${it.uuid} unchanged", it.hasIssuedDetails()) }
    }

    @Test
    fun `backfill does not write over a state that changed while reading`() = runTest {
        data class TestCase(val name: String, val change: (CertificateState) -> CertificateState)

        val testCases = listOf(
            TestCase("reinstalled with new uuid") { it.copy(uuid = "uuid-new") },
            TestCase("removed") { it.copy(status = CertificateStatus.REMOVED) },
            TestCase("details recorded by enrollment") { it.copy(keyAlgorithm = "EC", keySize = 256) },
        )

        for (case in testCases) {
            clearDataStore()
            fakeDeviceKeystoreManager.reset()
            storeTestCertificateInDataStore(1, "wifi-cert", CertificateStatus.INSTALLED, uuid = "uuid-1")
            fakeDeviceKeystoreManager.certificateChains["wifi-cert"] =
                listOf(MockScepClient.issueCertificate("CN=host,O=Acme", "CN=Acme Issuing CA"))
            lateinit var changed: CertificateState
            fakeDeviceKeystoreManager.onGetCertificateChain = {
                kotlinx.coroutines.runBlocking {
                    changed = case.change(orchestrator.getCertificateState(context, 1)!!)
                    orchestrator.storeCertificateState(context, 1, changed)
                }
            }

            val filled = orchestrator.backfillCertificateDetails(context)

            assertTrue("${case.name}: nothing filled", filled.isEmpty())
            assertEquals("${case.name}: state kept", changed, getStoredCertificates()[1])
        }
    }

    @Test
    fun `backfill gives up on a keystore read that blocks`() = runTest {
        val impatientOrchestrator = CertificateOrchestrator(
            apiClient = fakeApiClient,
            scepClient = mockScepClient,
            deviceKeystoreManager = fakeDeviceKeystoreManager,
            keystoreReadTimeoutMs = 100L,
        )
        storeTestCertificateInDataStore(1, "stuck-cert", CertificateStatus.INSTALLED)
        storeTestCertificateInDataStore(2, "wifi-cert", CertificateStatus.INSTALLED, uuid = "uuid-2")
        fakeDeviceKeystoreManager.certificateChains["wifi-cert"] =
            listOf(MockScepClient.issueCertificate("CN=host,O=Acme", "CN=Acme Issuing CA"))
        fakeDeviceKeystoreManager.onGetCertificateChain = { alias ->
            if (alias == "stuck-cert") Thread.sleep(60_000)
        }

        val started = System.nanoTime()
        val filled = impatientOrchestrator.backfillCertificateDetails(context)
        val elapsedMs = (System.nanoTime() - started) / 1_000_000

        assertEquals("the readable certificate is still filled in", listOf(2), filled)
        assertTrue("took ${elapsedMs}ms", elapsedMs < 10_000)
        assertFalse(getStoredCertificates()[1]!!.hasIssuedDetails())
    }

    @Test
    fun `backfill leaves certificates that already have details alone`() = runTest {
        val existing = CertificateState(
            alias = "wifi-cert",
            status = CertificateStatus.INSTALLED,
            uuid = "uuid-1",
            keyAlgorithm = "RSA",
            keySize = 4096,
            csrSignatureAlgorithm = "SHA256withRSA",
            signatureAlgorithm = "SHA256WITHRSA",
            subject = "CN=host-1",
            issuer = "CN=Acme Issuing CA",
        )
        orchestrator.storeCertificateState(context, 1, existing)
        fakeDeviceKeystoreManager.certificateChains["wifi-cert"] =
            listOf(MockScepClient.issueCertificate("CN=other", "CN=Other CA"))

        assertTrue(orchestrator.backfillCertificateDetails(context).isEmpty())
        assertEquals(0, fakeDeviceKeystoreManager.getCertificateChainCalls)
        assertEquals(existing, getStoredCertificates()[1])
    }

    // ========== Test category: Status report retry logic ==========

    @Test
    fun `markCertificateUnreported sets correct status based on operation type`() = runTest {
        data class TestCase(val name: String, val isInstall: Boolean, val expectedStatus: CertificateStatus)

        val testCases = listOf(
            TestCase("install", isInstall = true, CertificateStatus.INSTALLED_UNREPORTED),
            TestCase("remove", isInstall = false, CertificateStatus.REMOVED_UNREPORTED),
        )

        for ((index, case) in testCases.withIndex()) {
            clearDataStore()
            val certId = index + 1

            orchestrator.markCertificateUnreported(context, certId, "test-cert", uuid = "uuid-1", isInstall = case.isInstall)

            val stored = getStoredCertificates()
            assertEquals("${case.name}: size", 1, stored.size)
            assertEquals("${case.name}: alias", "test-cert", stored[certId]?.alias)
            assertEquals("${case.name}: status", case.expectedStatus, stored[certId]?.status)
            assertEquals("${case.name}: statusReportRetries", 0, stored[certId]?.statusReportRetries)
        }
    }

    @Test
    fun `incrementStatusReportRetries increments counter`() = runTest {
        storeTestCertificateInDataStore(123, "test-cert", CertificateStatus.INSTALLED_UNREPORTED, statusReportRetries = 3)

        val result = orchestrator.incrementStatusReportRetries(context, 123)

        assertNotNull(result)
        assertEquals(4, result!!.statusReportRetries)
        assertEquals(CertificateStatus.INSTALLED_UNREPORTED, result.status)
        assertEquals(4, getStoredCertificates()[123]?.statusReportRetries)
    }

    @Test
    fun `incrementStatusReportRetries transitions to final status at max retries`() = runTest {
        data class TestCase(val name: String, val initialStatus: CertificateStatus, val expectedFinalStatus: CertificateStatus)

        val testCases = listOf(
            TestCase("install", CertificateStatus.INSTALLED_UNREPORTED, CertificateStatus.INSTALLED),
            TestCase("remove", CertificateStatus.REMOVED_UNREPORTED, CertificateStatus.REMOVED),
        )

        for ((index, case) in testCases.withIndex()) {
            clearDataStore()
            val certId = index + 1
            storeTestCertificateInDataStore(
                certId,
                "test-cert",
                case.initialStatus,
                statusReportRetries = MAX_STATUS_REPORT_RETRIES - 1,
            )

            val result = orchestrator.incrementStatusReportRetries(context, certId)

            assertNotNull("${case.name}: result not null", result)
            assertEquals("${case.name}: retries", MAX_STATUS_REPORT_RETRIES, result!!.statusReportRetries)
            assertEquals("${case.name}: status", case.expectedFinalStatus, result.status)
            assertEquals("${case.name}: stored status", case.expectedFinalStatus, getStoredCertificates()[certId]?.status)
        }
    }

    @Test
    fun `incrementStatusReportRetries returns null for non-existent certificate`() = runTest {
        assertNull(orchestrator.incrementStatusReportRetries(context, 999))
    }

    @Test
    fun `shouldRetryStatusReport respects max retry limit`() {
        data class TestCase(val retries: Int, val expected: Boolean)

        val testCases = listOf(
            TestCase(0, true),
            TestCase(5, true),
            TestCase(MAX_STATUS_REPORT_RETRIES - 1, true),
            TestCase(MAX_STATUS_REPORT_RETRIES, false),
            TestCase(MAX_STATUS_REPORT_RETRIES + 1, false),
        )

        for (case in testCases) {
            val state = CertificateState("test", CertificateStatus.INSTALLED_UNREPORTED, statusReportRetries = case.retries)
            assertEquals("retries=${case.retries}", case.expected, state.shouldRetryStatusReport())
        }
    }

    // ========== Test category: retryUnreportedStatuses ==========

    @Test
    fun `retryUnreportedStatuses returns empty map when no certificates exist`() = runTest {
        val results = orchestrator.retryUnreportedStatuses(context)

        assertTrue(results.isEmpty())
        assertTrue(fakeApiClient.updateStatusCalls.isEmpty())
    }

    @Test
    fun `retryUnreportedStatuses skips certificates that are not unreported`() = runTest {
        // Store certificates with various non-unreported statuses
        storeTestCertificateInDataStore(1, "cert-1", CertificateStatus.INSTALLED)
        storeTestCertificateInDataStore(2, "cert-2", CertificateStatus.REMOVED)
        storeTestCertificateInDataStore(3, "cert-3", CertificateStatus.FAILED)
        storeTestCertificateInDataStore(4, "cert-4", CertificateStatus.RETRY)

        val results = orchestrator.retryUnreportedStatuses(context)

        assertTrue(results.isEmpty())
        assertTrue(fakeApiClient.updateStatusCalls.isEmpty())
    }

    @Test
    fun `retryUnreportedStatuses on success transitions to final status`() = runTest {
        data class TestCase(
            val name: String,
            val initialStatus: CertificateStatus,
            val expectedFinalStatus: CertificateStatus,
            val expectedOperation: UpdateCertificateStatusOperation,
        )

        val testCases = listOf(
            TestCase(
                "install",
                CertificateStatus.INSTALLED_UNREPORTED,
                CertificateStatus.INSTALLED,
                UpdateCertificateStatusOperation.INSTALL,
            ),
            TestCase(
                "remove",
                CertificateStatus.REMOVED_UNREPORTED,
                CertificateStatus.REMOVED,
                UpdateCertificateStatusOperation.REMOVE,
            ),
        )

        for ((index, case) in testCases.withIndex()) {
            clearDataStore()
            fakeApiClient.reset()
            val certId = index + 1

            storeTestCertificateInDataStore(certId, "test-cert", case.initialStatus)

            val results = orchestrator.retryUnreportedStatuses(context)

            assertEquals("${case.name}: result", mapOf(certId to true), results)
            assertEquals("${case.name}: status", case.expectedFinalStatus, getStoredCertificates()[certId]?.status)

            // Verify correct API call
            assertEquals("${case.name}: call count", 1, fakeApiClient.updateStatusCalls.size)
            val call = fakeApiClient.updateStatusCalls[0]
            assertEquals("${case.name}: certId", certId, call.certificateId)
            assertEquals("${case.name}: status", UpdateCertificateStatusStatus.VERIFIED, call.status)
            assertEquals("${case.name}: operation", case.expectedOperation, call.operationType)
        }
    }

    @Test
    fun `retryUnreportedStatuses on failure increments retry count and remains unreported`() = runTest {
        storeTestCertificateInDataStore(123, "test-cert", CertificateStatus.INSTALLED_UNREPORTED, statusReportRetries = 2)
        fakeApiClient.updateCertificateStatusHandler = { Result.failure(Exception("network error")) }

        val results = orchestrator.retryUnreportedStatuses(context)

        assertEquals(mapOf(123 to false), results)
        val stored = getStoredCertificates()[123]
        assertEquals(CertificateStatus.INSTALLED_UNREPORTED, stored?.status)
        assertEquals(3, stored?.statusReportRetries)
    }

    @Test
    fun `retryUnreportedStatuses on failure at max retries transitions to final status`() = runTest {
        data class TestCase(val name: String, val initialStatus: CertificateStatus, val expectedFinalStatus: CertificateStatus)

        val testCases = listOf(
            TestCase("install", CertificateStatus.INSTALLED_UNREPORTED, CertificateStatus.INSTALLED),
            TestCase("remove", CertificateStatus.REMOVED_UNREPORTED, CertificateStatus.REMOVED),
        )

        for ((index, case) in testCases.withIndex()) {
            clearDataStore()
            fakeApiClient.reset()
            val certId = index + 1

            storeTestCertificateInDataStore(
                certId,
                "test-cert",
                case.initialStatus,
                statusReportRetries = MAX_STATUS_REPORT_RETRIES - 1,
            )
            fakeApiClient.updateCertificateStatusHandler = { Result.failure(Exception("network error")) }

            val results = orchestrator.retryUnreportedStatuses(context)

            assertEquals("${case.name}: result", mapOf(certId to false), results)
            val stored = getStoredCertificates()[certId]
            assertEquals("${case.name}: status", case.expectedFinalStatus, stored?.status)
            assertEquals("${case.name}: retries", MAX_STATUS_REPORT_RETRIES, stored?.statusReportRetries)
        }
    }

    @Test
    fun `retryUnreportedStatuses handles multiple unreported certificates`() = runTest {
        storeTestCertificateInDataStore(1, "cert-1", CertificateStatus.INSTALLED_UNREPORTED)
        storeTestCertificateInDataStore(2, "cert-2", CertificateStatus.REMOVED_UNREPORTED)
        storeTestCertificateInDataStore(3, "cert-3", CertificateStatus.INSTALLED) // Should be skipped

        val results = orchestrator.retryUnreportedStatuses(context)

        assertEquals(2, results.size)
        assertTrue(results[1] == true)
        assertTrue(results[2] == true)

        assertEquals(CertificateStatus.INSTALLED, getStoredCertificates()[1]?.status)
        assertEquals(CertificateStatus.REMOVED, getStoredCertificates()[2]?.status)
        assertEquals(CertificateStatus.INSTALLED, getStoredCertificates()[3]?.status) // Unchanged

        assertEquals(2, fakeApiClient.updateStatusCalls.size)
    }

    @Test
    fun `retryUnreportedStatuses parses stored serial as hex when reporting to server`() = runTest {
        storeTestCertificateInDataStore(
            certificateId = 1,
            alias = "test-cert",
            status = CertificateStatus.INSTALLED_UNREPORTED,
            serialNumber = "a1b2c3",
        )

        val results = orchestrator.retryUnreportedStatuses(context)

        assertEquals(mapOf(1 to true), results)
        assertEquals(1, fakeApiClient.updateStatusCalls.size)
        assertEquals(
            "Stored hex serial 'a1b2c3' should parse to BigInteger 0xa1b2c3",
            BigInteger.valueOf(0xa1b2c3L),
            fakeApiClient.updateStatusCalls[0].serialNumber,
        )
    }

    @Test
    fun `retryUnreportedStatuses handles mixed success and failure`() = runTest {
        storeTestCertificateInDataStore(1, "cert-1", CertificateStatus.INSTALLED_UNREPORTED)
        storeTestCertificateInDataStore(2, "cert-2", CertificateStatus.REMOVED_UNREPORTED)

        // First call succeeds, second fails
        fakeApiClient.updateCertificateStatusHandler = { call ->
            if (call.certificateId == 1) Result.success(Unit) else Result.failure(Exception("error"))
        }

        val results = orchestrator.retryUnreportedStatuses(context)

        assertEquals(true, results[1])
        assertEquals(false, results[2])

        assertEquals(CertificateStatus.INSTALLED, getStoredCertificates()[1]?.status)
        assertEquals(CertificateStatus.REMOVED_UNREPORTED, getStoredCertificates()[2]?.status)
    }

    @Test
    fun `enrollCertificate marks locally failed when server template status is failed`() = runTest {
        val certificateId = 42
        val uuid = "test-uuid"

        // Arrange: configure API to return a template with status "failed"
        fakeApiClient.getCertificateTemplateHandler = { certId ->
            Result.success(
                CertificateTemplateResult(
                    template = TestCertificateTemplateFactory.create(
                        id = certId,
                        name = "cert-failed",
                        status = "failed",
                    ),
                    scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
                ),
            )
        }

        // Act
        val result = orchestrator.enrollCertificate(context, certificateId, uuid, mockInstaller)

        // Assert: returns PermanentlyFailed
        assertTrue(
            "Expected PermanentlyFailed but got: $result",
            result is CertificateEnrollmentHandler.EnrollmentResult.PermanentlyFailed,
        )

        // Assert: local state is FAILED so future runs skip this certificate
        val stored = getStoredCertificates()
        assertEquals(CertificateStatus.FAILED, stored[certificateId]?.status)
        assertEquals(uuid, stored[certificateId]?.uuid)

        // Assert: no SCEP enrollment was attempted
        assertNull("SCEP client should not have been called", mockScepClient.capturedConfig)

        // Assert: no status update sent to server (server already knows it failed)
        assertTrue("No status update should be sent", fakeApiClient.updateStatusCalls.isEmpty())
    }

    @Test
    fun `non-retryable SCEP failure immediately marks FAILED and reports to server`() = runTest {
        val certificateId = 50
        val uuid = "test-uuid"

        // Arrange: SCEP enrollment will throw ScepEnrollmentException (non-retryable)
        mockScepClient.shouldThrowEnrollmentException = true
        fakeApiClient.getCertificateTemplateHandler = { certId ->
            Result.success(
                CertificateTemplateResult(
                    template = TestCertificateTemplateFactory.create(id = certId, name = "cert-nonretry", status = "delivered"),
                    scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
                ),
            )
        }

        // Act
        val result = orchestrator.enrollCertificate(context, certificateId, uuid, mockInstaller)

        // Assert: returns Failure (non-retryable)
        assertTrue("Expected Failure but got: $result", result is CertificateEnrollmentHandler.EnrollmentResult.Failure)
        assertFalse((result as CertificateEnrollmentHandler.EnrollmentResult.Failure).isRetryable)

        // Assert: immediately marked FAILED locally (no retry attempts)
        val stored = getStoredCertificates()
        assertEquals(CertificateStatus.FAILED, stored[certificateId]?.status)
        assertEquals(uuid, stored[certificateId]?.uuid)
        assertEquals(0, stored[certificateId]?.retries)

        // Assert: reported FAILED to server exactly once
        assertEquals(1, fakeApiClient.updateStatusCalls.size)
        assertEquals(UpdateCertificateStatusStatus.FAILED, fakeApiClient.updateStatusCalls[0].status)
    }

    @Test
    fun `retryable SCEP failure increments retries and does not report until max retries`() = runTest {
        val certificateId = 51
        val uuid = "test-uuid"

        // Arrange: SCEP enrollment will throw ScepNetworkException (retryable)
        mockScepClient.shouldThrowNetworkException = true
        fakeApiClient.getCertificateTemplateHandler = { certId ->
            Result.success(
                CertificateTemplateResult(
                    template = TestCertificateTemplateFactory.create(id = certId, name = "cert-retry", status = "delivered"),
                    scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
                ),
            )
        }

        // Act: first attempt
        orchestrator.enrollCertificate(context, certificateId, uuid, mockInstaller)

        // Assert: status is RETRY, not FAILED
        var stored = getStoredCertificates()
        assertEquals(CertificateStatus.RETRY, stored[certificateId]?.status)
        assertEquals(1, stored[certificateId]?.retries)
        assertEquals(uuid, stored[certificateId]?.uuid)
        assertTrue("Should not report FAILED yet", fakeApiClient.updateStatusCalls.isEmpty())

        // Act: exhaust remaining retries
        repeat(MAX_CERT_INSTALL_RETRIES - 1) {
            orchestrator.enrollCertificate(context, certificateId, uuid, mockInstaller)
        }

        // Assert: now FAILED and reported to server exactly once
        stored = getStoredCertificates()
        assertEquals(CertificateStatus.FAILED, stored[certificateId]?.status)
        assertEquals(1, fakeApiClient.updateStatusCalls.size)
        assertEquals(UpdateCertificateStatusStatus.FAILED, fakeApiClient.updateStatusCalls[0].status)
    }

    @Test
    fun `enrollCertificates aborts batch on DNS failure`() = runTest {
        // Scenario: DNS failure during enrollment of cert 1. Since DNS is a network-level issue
        // (not cert-specific), we should abort the batch and defer remaining certs rather than
        // burning the DNS retry window on each subsequent cert.
        //
        // Covers two cases:
        //  - Direct UnknownHostException from the Fleet API template fetch.
        //  - UnknownHostException wrapped in ScepNetworkException during SCEP enrollment (the
        //    orchestrator must walk the cause chain to detect it).

        data class Case(val name: String, val configure: () -> Unit, val assertException: (Throwable?) -> Unit)

        val cases = listOf(
            Case(
                name = "direct UnknownHostException from API",
                configure = {
                    fakeApiClient.getCertificateTemplateHandler = { certId ->
                        if (certId == 1) {
                            Result.failure(java.net.UnknownHostException("Unable to resolve host"))
                        } else {
                            Result.success(successfulTemplateResult(certId))
                        }
                    }
                },
                assertException = { exception ->
                    assertTrue(
                        "Expected UnknownHostException but got ${exception?.javaClass?.name}",
                        exception is java.net.UnknownHostException,
                    )
                },
            ),
            Case(
                name = "UnknownHostException wrapped in ScepNetworkException",
                configure = {
                    fakeApiClient.getCertificateTemplateHandler = { certId ->
                        Result.success(successfulTemplateResult(certId))
                    }
                    mockScepClient.shouldThrowNetworkException = true
                    mockScepClient.networkExceptionCause = java.net.UnknownHostException("Unable to resolve host")
                },
                assertException = { exception ->
                    assertTrue(
                        "Expected ScepNetworkException but got ${exception?.javaClass?.name}",
                        exception is com.fleetdm.agent.scep.ScepNetworkException,
                    )
                    assertTrue(
                        "Expected UnknownHostException in cause chain",
                        exception?.cause is java.net.UnknownHostException,
                    )
                },
            ),
        )

        for (case in cases) {
            // Reset state between cases
            clearDataStore()
            fakeApiClient.reset()
            mockScepClient.reset()

            case.configure()

            val hostCertificates = listOf(
                HostCertificate(id = 1, status = "delivered", operation = "install", uuid = "uuid-1"),
                HostCertificate(id = 2, status = "delivered", operation = "install", uuid = "uuid-2"),
                HostCertificate(id = 3, status = "delivered", operation = "install", uuid = "uuid-3"),
            )

            val results = orchestrator.enrollCertificates(context, hostCertificates, mockInstaller)

            // Only cert 1 is in results; certs 2 and 3 were skipped
            assertEquals("${case.name}: only cert 1 processed", 1, results.size)
            val failure = results[1] as CertificateEnrollmentHandler.EnrollmentResult.Failure
            assertTrue("${case.name}: failure is retryable", failure.isRetryable)
            case.assertException(failure.exception)
            // API was only called for cert 1 - certs 2 and 3 never attempted
            assertEquals("${case.name}: only cert 1 fetched", listOf(1), fakeApiClient.getCertificateTemplateCalls)
        }
    }

    private fun successfulTemplateResult(certId: Int) = CertificateTemplateResult(
        template = GetCertificateTemplateResponse(
            id = certId,
            name = "cert-$certId",
            certificateAuthorityId = 1,
            certificateAuthorityName = "TestCA",
            createdAt = "2025-01-01T00:00:00Z",
            subjectName = "CN=test",
            certificateAuthorityType = "custom_scep_proxy",
            status = "delivered",
        ),
        scepUrl = TestCertificateTemplateFactory.DEFAULT_SCEP_URL,
    )
}
