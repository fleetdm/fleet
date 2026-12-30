package com.fleetdm.agent.testutil

import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import com.fleetdm.agent.ApiClient
import com.fleetdm.agent.KeystoreManager
import com.fleetdm.agent.prefDataStore
import org.junit.rules.ExternalResource
import org.robolectric.RuntimeEnvironment
import kotlinx.coroutines.runBlocking

/** A MockWebServer standing in for Fleet, with the agent's enrollment credentials pointing at it. */
class MockFleetServerRule : ExternalResource() {
    lateinit var server: MockWebServer
        private set

    override fun before() {
        // Avoids the Android Keystore, which Robolectric doesn't have.
        KeystoreManager.enableTestMode()
        val context = RuntimeEnvironment.getApplication()
        server = MockWebServer().apply { start() }

        ApiClient.initialize(context)
        ApiClient.useActiveNetworkBinding = false
        runBlocking {
            context.prefDataStore.edit {
                it.clear()
                it[stringPreferencesKey("server_url")] = server.url("/").toString().trimEnd('/')
                it[stringPreferencesKey("enroll_secret")] = "test-enroll-secret"
                it[stringPreferencesKey("hardware_uuid")] = "test-hardware-uuid"
                it[stringPreferencesKey("computer_name")] = "test-device"
            }
        }
    }

    override fun after() {
        server.shutdown()
        KeystoreManager.disableTestMode()
    }

    fun enqueueEnrollment(nodeKey: String) =
        server.enqueue(MockResponse().setResponseCode(200).setBody("""{"orbit_node_key": "$nodeKey"}"""))
}
