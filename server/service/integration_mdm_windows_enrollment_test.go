package service

// Windows MDM tests for the MDM suite.
//
// Belongs here: enabling Windows MDM, the MS-MDE2 enrollment protocol (discovery, policy, security
// token, terms of use), automatic, Autopilot, Azure/Entra-initiated, and settings-app enrollment,
// re-enrollment and rekeying, unenrollment, enrollment-to-host mapping, and Windows MDM migration.
//
// Does not belong here: BitLocker (integration_mdm_disk_encryption_test.go), Windows MDM command
// results (integration_mdm_commands_queue_test.go), Windows profiles
// (integration_mdm_profiles_test.go), and user-scoped Windows profiles
// (integration_mdm_windows_userscope_test.go).

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/bindata"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Simulates a host being orbit enrolled first then an MDM enrollment coming via the settings app
func (s *integrationMDMTestSuite) createWindowsHostThenEnrollMDMViaSettingsApp(fleetServerURL, email, tenantID string) (*fleet.Host, *mdmtest.TestWindowsMDMClient) {
	host := createOrbitEnrolledHost(s.T(), "windows", uuid.NewString(), s.ds)
	mdmDevice := s.enrollWindowsMDMViaSettingsApp(fleetServerURL, email, tenantID)
	return host, mdmDevice
}

// Simulates a host fetching queries then reporting the queries required for an Azure-initiated Windows host to
// link up to its MDM enrollment.
func (s *integrationMDMTestSuite) simulateMDMWindowsQueries(t *testing.T, host *fleet.Host, mdmDevice *mdmtest.TestWindowsMDMClient) {
	s.lq.On("QueriesForHost", host.ID).Return(map[string]string{fmt.Sprintf("%d", host.ID): "select 1 from osquery;"}, nil)
	req := getDistributedQueriesRequest{NodeKey: *host.NodeKey}
	var dqResp getDistributedQueriesResponse

	// Ensure we can read distributed queries for the host.
	err := s.ds.UpdateHostRefetchRequested(context.Background(), host.ID, true)
	require.NoError(t, err)

	s.DoJSON("POST", "/api/osquery/distributed/read", req, http.StatusOK, &dqResp)
	require.Contains(t, dqResp.Queries, "fleet_detail_query_mdm_device_id_windows")
	require.Contains(t, dqResp.Queries, "fleet_detail_query_mdm_windows")

	distributedReq := SubmitDistributedQueryResultsRequest{
		NodeKey: *host.NodeKey,
		Results: map[string][]map[string]string{
			"fleet_detail_query_mdm_windows": {
				{"aad_resource_id": s.server.URL, "discovery_service_url": s.server.URL + "/api/mdm/microsoft/discovery", "provider_id": "Fleet", "installation_type": "Client"},
			},
			"fleet_detail_query_mdm_device_id_windows": {
				{"name": "DeviceClientId", "data": mdmDevice.DeviceID},
			},
		},
		Statuses: map[string]fleet.OsqueryStatus{
			"fleet_detail_query_mdm_device_id_windows": 0,
			"fleet_detail_query_mdm_windows":           0,
		},
	}
	distributedResp := submitDistributedQueryResultsResponse{}
	s.DoJSON("POST", "/api/osquery/distributed/write", distributedReq, http.StatusOK, &distributedResp)
}

func (s *integrationMDMTestSuite) TestAppConfigWindowsMDM() {
	ctx := context.Background()
	t := s.T()

	appConf, err := s.ds.AppConfig(context.Background())
	s.Require().NoError(err)
	appConf.MDM.WindowsEnabledAndConfigured = false
	err = s.ds.SaveAppConfig(context.Background(), appConf)
	s.Require().NoError(err)

	var acResp appConfigResponse
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	assert.False(t, acResp.MDM.WindowsEnabledAndConfigured)

	// create a couple teams
	tm1, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "1"})
	require.NoError(t, err)
	tm2, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "2"})
	require.NoError(t, err)

	// enable Windows MDM
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_mdm_enabled": true }
  }`), http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	assert.False(t, acResp.MDM.WindowsMigrationEnabled)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledWindowsMDM{}.ActivityName(), `{}`, 0)

	// create some hosts - a Windows workstation in each team and no-team,
	// Windows server in no team, Windows workstation enrolled in a 3rd-party in
	// team 2, Windows workstation already enrolled in Fleet in no team, and a
	// macOS host in no team.
	metadataHosts := []struct {
		os            string
		suffix        string
		isServer      bool
		teamID        *uint
		enrolledName  string
		shouldEnroll  bool
		shouldMigrate bool
	}{
		{"windows", "win-no-team", false, nil, "", true, false},
		{"windows", "win-team-1", false, &tm1.ID, "", true, false},
		{"windows", "win-team-2", false, &tm2.ID, "", true, false},
		{"windows", "win-server", true, nil, "", false, false},                                      // is a server
		{"windows", "win-third-party", false, &tm2.ID, fleet.WellKnownMDMSimpleMDM, false, true},    // is enrolled in 3rd-party
		{"windows", "win-fleet", false, nil, fleet.WellKnownMDMFleet, false, false},                 // is already Fleet-enrolled
		{"darwin", "macos-no-team", false, nil, "", false, false},                                   // is not Windows
		{"windows", "win-server-third-party", true, nil, fleet.WellKnownMDMSimpleMDM, false, false}, // is enrolled in 3rd-party, but is a server
	}
	hostsBySuffix := make(map[string]*fleet.Host, len(metadataHosts))
	for _, meta := range metadataHosts {
		var host *fleet.Host
		if meta.os == "windows" && meta.enrolledName == fleet.WellKnownMDMFleet {
			// special-case to create a properly MDM-enrolled into Fleet host
			host = createOrbitEnrolledHost(t, meta.os, meta.suffix, s.ds)
			mdmDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *host.OrbitNodeKey)
			err := mdmDevice.Enroll()
			require.NoError(t, err)
			updated, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, mdmDevice.DeviceID)
			require.NoError(t, err)
			// No update should have been made because the orbit enrolled path results in an immediately linked hostUUID->windows enrollment
			require.False(t, updated)
			err = s.ds.SetOrUpdateMDMData(ctx, host.ID, meta.isServer, true, s.server.URL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)
		} else {
			host = createOrbitEnrolledHost(t, meta.os, meta.suffix, s.ds)
			createDeviceTokenForHost(t, s.ds, host.ID, meta.suffix)

			serverURL := "https://example.com"
			err := s.ds.SetOrUpdateMDMData(ctx, host.ID, meta.isServer, meta.enrolledName != "", serverURL, false, meta.enrolledName, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)
		}

		if meta.teamID != nil {
			err = s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(meta.teamID, []uint{host.ID}))
			require.NoError(t, err)
		}
		hostsBySuffix[meta.suffix] = host
	}

	// get the orbit config for each host, verify that only the expected ones
	// receive the "needs enrollment to Windows MDM" notification.
	for _, meta := range metadataHosts {
		host := hostsBySuffix[meta.suffix]
		require.NotNil(t, host)
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config",
			json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *host.OrbitNodeKey)),
			http.StatusOK, &resp)
		require.Equal(t, meta.shouldEnroll, resp.Notifications.NeedsProgrammaticWindowsMDMEnrollment)
		require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMUnenrollment)
		require.False(t, resp.Notifications.NeedsMDMMigration)
		if meta.shouldEnroll {
			require.Contains(t, resp.Notifications.WindowsMDMDiscoveryEndpoint, microsoft_mdm.MDE2DiscoveryPath)
		} else {
			require.Empty(t, resp.Notifications.WindowsMDMDiscoveryEndpoint)
		}
	}

	// Set an Entra tenant ID
	acResp = appConfigResponse{}
	// Should fail with invalid value
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_entra_tenant_ids": ["tenant-id-1234"] }
  }`), http.StatusUnprocessableEntity, &acResp)

	// Should pass and create activity with valid value
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_entra_tenant_ids": ["1a86b496-e2a4-43ef-ba00-20004e29b13b"] }
  }`), http.StatusOK, &acResp)
	s.lastActivityMatches(fleet.ActivityTypeAddedMicrosoftEntraTenant{}.ActivityName(), `{"tenant_id": "1a86b496-e2a4-43ef-ba00-20004e29b13b"}`, 0)

	// Should pass and create activity with multiple valid values
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_entra_tenant_ids": ["1a86b496-e2a4-43ef-ba00-20004e29b13b", "6dca58c4-c817-4730-831b-f3348931df05"] }
  }`), http.StatusOK, &acResp)
	s.lastActivityMatches(fleet.ActivityTypeAddedMicrosoftEntraTenant{}.ActivityName(), `{"tenant_id": "6dca58c4-c817-4730-831b-f3348931df05"}`, 0)

	// Should fail and not create a new activity with multiple valid values and one new invalid one
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_entra_tenant_ids": ["1a86b496-e2a4-43ef-ba00-20004e29b13b", "6dca58c4-c817-4730-831b-f3348931df05", "fleetie-was-here"] }
  }`), http.StatusUnprocessableEntity, &acResp)
	// Same activity as before
	s.lastActivityMatches(fleet.ActivityTypeAddedMicrosoftEntraTenant{}.ActivityName(), `{"tenant_id": "6dca58c4-c817-4730-831b-f3348931df05"}`, 0)

	// Should pass and create a deleted activity with less valid values than before
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_entra_tenant_ids": ["6dca58c4-c817-4730-831b-f3348931df05"] }
  }`), http.StatusOK, &acResp)
	s.lastActivityMatches(fleet.ActivityTypeDeletedMicrosoftEntraTenant{}.ActivityName(), `{"tenant_id": "1a86b496-e2a4-43ef-ba00-20004e29b13b"}`, 0)

	// enable Windows MDM manual enrollment
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "enable_turn_on_windows_mdm_manually": true }
  }`), http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	assert.True(t, acResp.MDM.EnableTurnOnWindowsMDMManually)
	// No hosts should be told to enroll or unenroll because (un)enrollment is all done by the end-user
	for _, meta := range metadataHosts {
		host := hostsBySuffix[meta.suffix]
		require.NotNil(t, host)
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config",
			json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *host.OrbitNodeKey)),
			http.StatusOK, &resp)
		require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMEnrollment)
		require.False(t, resp.Notifications.NeedsMDMMigration)
		require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMUnenrollment)
		require.Empty(t, resp.Notifications.WindowsMDMDiscoveryEndpoint)
	}

	// enable Windows MDM migration
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_mdm_migration_enabled": true, "enable_turn_on_windows_mdm_manually": false }
  }`), http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	assert.True(t, acResp.MDM.WindowsMigrationEnabled)
	s.lastActivityMatches(fleet.ActivityTypeEnabledWindowsMDMMigration{}.ActivityName(), `{}`, 0)

	// get the orbit config for each host, verify that only the expected ones
	// receive the "needs enrollment to Windows MDM" and "needs migration" notifications.
	// They still get enrollment notifications as we have not proceeded with enrollment.
	for _, meta := range metadataHosts {
		host := hostsBySuffix[meta.suffix]
		require.NotNil(t, host)
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config",
			json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *host.OrbitNodeKey)),
			http.StatusOK, &resp)
		require.Equal(t, meta.shouldEnroll, resp.Notifications.NeedsProgrammaticWindowsMDMEnrollment)
		require.Equal(t, meta.shouldMigrate, resp.Notifications.NeedsMDMMigration)
		require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMUnenrollment)
		if meta.shouldEnroll {
			require.Contains(t, resp.Notifications.WindowsMDMDiscoveryEndpoint, microsoft_mdm.MDE2DiscoveryPath)
		} else {
			require.Empty(t, resp.Notifications.WindowsMDMDiscoveryEndpoint)
		}
	}

	// turn on MDM for another host
	orbitHost, _ := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	// disable Microsoft MDM
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "windows_mdm_enabled": false }
  }`), http.StatusOK, &acResp)
	assert.False(t, acResp.MDM.WindowsEnabledAndConfigured)
	assert.False(t, acResp.MDM.WindowsMigrationEnabled)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeDisabledWindowsMDM{}.ActivityName(), `{}`, 0)

	// get the orbit config for that MDM-enrolled host returns true for the
	// unenrollment notification
	var resp fleet.OrbitGetConfigResponse
	s.DoJSON("POST", "/api/fleet/orbit/config",
		json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *orbitHost.OrbitNodeKey)),
		http.StatusOK, &resp)
	require.True(t, resp.Notifications.NeedsProgrammaticWindowsMDMUnenrollment)
	require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMEnrollment)
	require.False(t, resp.Notifications.NeedsMDMMigration)
	require.Empty(t, resp.Notifications.WindowsMDMDiscoveryEndpoint)

	// get the orbit config for each host, only the fleet-enrolled ones get the unenrollment,
	// and none get enrollment/migration (because MDM is now off).
	for _, meta := range metadataHosts {
		host := hostsBySuffix[meta.suffix]
		require.NotNil(t, host)
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config",
			json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *host.OrbitNodeKey)),
			http.StatusOK, &resp)
		require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMEnrollment)
		require.False(t, resp.Notifications.NeedsMDMMigration)
		if meta.enrolledName == fleet.WellKnownMDMFleet {
			require.True(t, resp.Notifications.NeedsProgrammaticWindowsMDMUnenrollment)
		} else {
			require.False(t, resp.Notifications.NeedsProgrammaticWindowsMDMUnenrollment)
		}
		require.Empty(t, resp.Notifications.WindowsMDMDiscoveryEndpoint)
	}

	// with Windows MDM off, migration is refused under its new name
	res := s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"mdm": {"windows_mdm_migration_enabled": true}}`),
		http.StatusUnprocessableEntity)
	name, reason := extractServerErrorNameReason(res.Body)
	assert.Equal(t, "mdm.windows_mdm_migration_enabled", name)
	assert.Contains(t, reason, "Windows MDM is not enabled")
}

func (s *integrationMDMTestSuite) TestValidDiscoveryRequest() {
	t := s.T()
	// Preparing the Discovery Request message. We test the historically-supported versions plus
	// newer ones (e.g. Windows 11 25H2 advertises "9.0") to confirm any version >= the minimum is
	// accepted.
	for _, requestVersion := range []string{"4.0", "5.0", "6.0", "7.0", "8.0", "9.0", "10.0"} {
		requestBytes := []byte(`
		 <s:Envelope xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:s="http://www.w3.org/2003/05/soap-envelope">
		   <s:Header>
		     <a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/management/2012/01/enrollment/IDiscoveryService/Discover</a:Action>
		     <a:MessageID>urn:uuid:148132ec-a575-4322-b01b-6172a9cf8478</a:MessageID>
		     <a:ReplyTo>
		       <a:Address>http://www.w3.org/2005/08/addressing/anonymous</a:Address>
		     </a:ReplyTo>
		     <a:To s:mustUnderstand="1">https://mdmwindows.com:443/EnrollmentServer/Discovery.svc</a:To>
		   </s:Header>
		   <s:Body>
		     <Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment">
		       <request xmlns:i="http://www.w3.org/2001/XMLSchema-instance">
		         <EmailAddress>demo@mdmwindows.com</EmailAddress>
		         <RequestVersion>` + requestVersion + `</RequestVersion>
		         <DeviceType>CIMClient_Windows</DeviceType>
		         <ApplicationVersion>6.2.9200.2965</ApplicationVersion>
		         <OSEdition>48</OSEdition>
		         <AuthPolicies>
		           <AuthPolicy>OnPremise</AuthPolicy>
		           <AuthPolicy>Federated</AuthPolicy>
		         </AuthPolicies>
		       </request>
		     </Discover>
		   </s:Body>
		 </s:Envelope>`)

		resp := s.DoRaw("POST", microsoft_mdm.MDE2DiscoveryPath, requestBytes, http.StatusOK)

		resBytes, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

		// Checking if SOAP response can be unmarshalled to an golang type
		var xmlType any
		err = xml.Unmarshal(resBytes, &xmlType)
		require.NoError(t, err)

		// Checking if SOAP response contains a valid DiscoveryResponse message
		resSoapMsg := string(resBytes)
		require.True(t, s.isXMLTagPresent("DiscoverResult", resSoapMsg))
		require.True(t, s.isXMLTagContentPresent("AuthPolicy", resSoapMsg))
		require.True(t, s.isXMLTagContentPresent("EnrollmentVersion", resSoapMsg))
		require.True(t, s.isXMLTagContentPresent("EnrollmentPolicyServiceUrl", resSoapMsg))
		require.True(t, s.isXMLTagContentPresent("EnrollmentServiceUrl", resSoapMsg))
	}
}

func (s *integrationMDMTestSuite) TestInvalidDiscoveryRequest() {
	t := s.T()

	// Preparing the Discovery Request message
	requestBytes := []byte(`
		 <s:Envelope xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:s="http://www.w3.org/2003/05/soap-envelope">
		   <s:Header>
		     <a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/management/2012/01/enrollment/IDiscoveryService/Discover</a:Action>
		     <a:ReplyTo>
		       <a:Address>http://www.w3.org/2005/08/addressing/anonymous</a:Address>
		     </a:ReplyTo>
		     <a:To s:mustUnderstand="1">https://mdmwindows.com:443/EnrollmentServer/Discovery.svc</a:To>
		   </s:Header>
		   <s:Body>
		     <Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment">
		       <request xmlns:i="http://www.w3.org/2001/XMLSchema-instance">
		         <EmailAddress>demo@mdmwindows.com</EmailAddress>
		         <RequestVersion>5.0</RequestVersion>
		         <DeviceType>CIMClient_Windows</DeviceType>
		         <ApplicationVersion>6.2.9200.2965</ApplicationVersion>
		         <OSEdition>48</OSEdition>
		         <AuthPolicies>
		           <AuthPolicy>OnPremise</AuthPolicy>
		           <AuthPolicy>Federated</AuthPolicy>
		         </AuthPolicies>
		       </request>
		     </Discover>
		   </s:Body>
		 </s:Envelope>`)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2DiscoveryPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid SoapFault message
	resSoapMsg := string(resBytes)

	require.True(t, s.isXMLTagPresent("s:fault", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:value", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:text", resSoapMsg))
	require.True(t, s.checkIfXMLTagContains("s:text", "invalid SOAP header: Header.MessageID", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestNoEmailDiscoveryRequest() {
	t := s.T()

	// Preparing the Discovery Request message
	requestBytes := []byte(`
		 <s:Envelope xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:s="http://www.w3.org/2003/05/soap-envelope">
		   <s:Header>
		     <a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/management/2012/01/enrollment/IDiscoveryService/Discover</a:Action>
		     <a:MessageID>urn:uuid:148132ec-a575-4322-b01b-6172a9cf8478</a:MessageID>
		     <a:ReplyTo>
		       <a:Address>http://www.w3.org/2005/08/addressing/anonymous</a:Address>
		     </a:ReplyTo>
		     <a:To s:mustUnderstand="1">https://mdmwindows.com:443/EnrollmentServer/Discovery.svc</a:To>
		   </s:Header>
		   <s:Body>
		     <Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment">
		       <request xmlns:i="http://www.w3.org/2001/XMLSchema-instance">
		         <EmailAddress></EmailAddress>
		         <RequestVersion>5.0</RequestVersion>
		         <DeviceType>CIMClient_Windows</DeviceType>
		         <ApplicationVersion>6.2.9200.2965</ApplicationVersion>
		         <OSEdition>48</OSEdition>
		         <AuthPolicies>
		           <AuthPolicy>OnPremise</AuthPolicy>
		           <AuthPolicy>Federated</AuthPolicy>
		         </AuthPolicies>
		       </request>
		     </Discover>
		   </s:Body>
		 </s:Envelope>`)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2DiscoveryPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid DiscoveryResponse message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("DiscoverResult", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("AuthPolicy", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("EnrollmentVersion", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("EnrollmentPolicyServiceUrl", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("EnrollmentServiceUrl", resSoapMsg))
	require.False(t, s.isXMLTagContentPresent("AuthenticationServiceUrl", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestValidGetPoliciesRequestWithDeviceToken() {
	t := s.T()

	// create a new Host to get the UUID on the DB
	windowsHost := createOrbitEnrolledHost(t, "windows", "h1", s.ds)

	// Preparing the GetPolicies Request message
	encodedBinToken, err := fleet.GetEncodedBinarySecurityToken(fleet.WindowsMDMProgrammaticEnrollmentType, *windowsHost.OrbitNodeKey)
	require.NoError(t, err)

	requestBytes, err := s.newGetPoliciesMsg(true, encodedBinToken)
	require.NoError(t, err)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2PolicyPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid GetPoliciesResponse message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("GetPoliciesResponse", resSoapMsg))
	require.True(t, s.isXMLTagPresent("policyOIDReference", resSoapMsg))
	require.True(t, s.isXMLTagPresent("oIDReferenceID", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("validityPeriodSeconds", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("renewalPeriodSeconds", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("minimalKeyLength", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestValidGetPoliciesRequestWithAzureToken() {
	t := s.T()

	tenantID := uuid.New().String()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

	// Preparing the GetPolicies Request message with Azure JWT token
	// Preparing the SecurityToken Request message with Azure JWT token
	claims := &jwt.MapClaims{
		"upn":         "fleetie@example.com",
		"tid":         tenantID,
		"iss":         "https://sts.windows.net/" + tenantID + "/",
		"unique_name": "foo_bar",
		"scp":         "mdm_delegation",
		"aud":         s.server.URL + microsoft_mdm.MDE2PolicyPath,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = defaultFakeJWTKeyID
	tokenString, err := token.SignedString(s.jwtSigningKey)
	require.NoError(t, err)

	azureADTok := base64.URLEncoding.EncodeToString([]byte(tokenString))
	requestBytes, err := s.newGetPoliciesMsg(false, azureADTok)
	require.NoError(t, err)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2PolicyPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid GetPoliciesResponse message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("GetPoliciesResponse", resSoapMsg))
	require.True(t, s.isXMLTagPresent("policyOIDReference", resSoapMsg))
	require.True(t, s.isXMLTagPresent("oIDReferenceID", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("validityPeriodSeconds", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("renewalPeriodSeconds", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("minimalKeyLength", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestGetPoliciesRequestWithInvalidUUID() {
	t := s.T()

	// create a new Host to get the UUID on the DB
	_, err := s.ds.NewHost(context.Background(), &fleet.Host{
		ID:            1,
		OsqueryHostID: new("Desktop-ABCQWE"),
		NodeKey:       new("Desktop-ABCQWE"),
		UUID:          uuid.New().String(),
		Hostname:      fmt.Sprintf("%sfoo.local.not.enrolled", s.T().Name()),
		Platform:      "windows",
	})
	require.NoError(t, err)

	// Preparing the GetPolicies Request message
	encodedBinToken, err := fleet.GetEncodedBinarySecurityToken(fleet.WindowsMDMProgrammaticEnrollmentType, "not_exists")
	require.NoError(t, err)

	requestBytes, err := s.newGetPoliciesMsg(true, encodedBinToken)
	require.NoError(t, err)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2PolicyPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid SoapFault message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("s:fault", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:value", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:text", resSoapMsg))
	require.True(t, s.checkIfXMLTagContains("s:text", "host data cannot be found", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestGetPoliciesRequestWithNotElegibleHost() {
	t := s.T()

	// create a new Host to get the UUID on the DB
	linuxHost := createOrbitEnrolledHost(t, "linux", "h1", s.ds)

	// Preparing the GetPolicies Request message
	encodedBinToken, err := fleet.GetEncodedBinarySecurityToken(fleet.WindowsMDMProgrammaticEnrollmentType, *linuxHost.OrbitNodeKey)
	require.NoError(t, err)

	requestBytes, err := s.newGetPoliciesMsg(true, encodedBinToken)
	require.NoError(t, err)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2PolicyPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid SoapFault message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("s:fault", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:value", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:text", resSoapMsg))
	require.True(t, s.checkIfXMLTagContains("s:text", "host is not elegible for Windows MDM enrollment", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestValidRequestSecurityTokenRequestWithDeviceToken() {
	t := s.T()
	windowsHost := createOrbitEnrolledHost(t, "windows", "h1", s.ds)

	// Delete the host from the list of MDM enrolled devices if present
	_, _ = s.ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(t.Context(), enrollRequestHWDevID)

	// Preparing the RequestSecurityToken Request message
	encodedBinToken, err := fleet.GetEncodedBinarySecurityToken(fleet.WindowsMDMProgrammaticEnrollmentType, *windowsHost.OrbitNodeKey)
	require.NoError(t, err)

	requestBytes, err := s.newSecurityTokenMsg(encodedBinToken, true, false)
	require.NoError(t, err)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2EnrollPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid RequestSecurityTokenResponseCollection message
	resSoapMsg := string(resBytes)

	require.True(t, s.isXMLTagPresent("RequestSecurityTokenResponseCollection", resSoapMsg))
	require.True(t, s.isXMLTagPresent("DispositionMessage", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("TokenType", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("RequestID", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("BinarySecurityToken", resSoapMsg))

	// Checking if an activity was created for the enrollment
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeMDMEnrolled{}.ActivityName(),
		fmt.Sprintf(`{
			"mdm_platform": "microsoft",
			"host_id": %d,
			"host_serial": "%s",
			"installed_from_dep": false,
			"host_display_name": "%s",
			"enrollment_id": null,
			"platform": "windows"
		 }`, windowsHost.ID, windowsHost.HardwareSerial, windowsHost.DisplayName()),
		0,
	)

	expectedDeviceID := "AB157C3A18778F4FB21E2739066C1F27" // TODO: make the hard-coded deviceID in `s.newSecurityTokenMsg` configurable

	// Checking if the host uuid was set on mdm windows enrollments
	d, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(context.Background(), expectedDeviceID)
	require.NoError(t, err)
	require.NotEmpty(t, d.HostUUID)
	require.Equal(t, windowsHost.UUID, d.HostUUID)
}

func (s *integrationMDMTestSuite) TestValidRequestSecurityTokenRequestWithAzureToken() {
	t := s.T()

	tenantID := uuid.New().String()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

	// Preparing the SecurityToken Request message with Azure JWT token
	claims := &jwt.MapClaims{
		"upn":         "fleetie@example.com",
		"tid":         tenantID,
		"iss":         "https://sts.windows.net/" + tenantID + "/",
		"unique_name": "foo_bar",
		"scp":         "mdm_delegation",
		"aud":         s.server.URL,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = defaultFakeJWTKeyID
	tokenString, err := token.SignedString(s.jwtSigningKey)
	require.NoError(t, err)

	azureADTok := base64.URLEncoding.EncodeToString([]byte(tokenString))
	requestBytes, err := s.newSecurityTokenMsg(azureADTok, false, false)
	require.NoError(t, err)

	mdmEnrolledCountBefore := s.countActivitiesOfType(fleet.ActivityTypeMDMEnrolled{}.ActivityName())

	resp := s.DoRaw("POST", microsoft_mdm.MDE2EnrollPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid RequestSecurityTokenResponseCollection message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("RequestSecurityTokenResponseCollection", resSoapMsg))
	require.True(t, s.isXMLTagPresent("DispositionMessage", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("TokenType", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("RequestID", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("BinarySecurityToken", resSoapMsg))

	// No activity yet: an Entra enrollment carries neither a host UUID nor a serial. It is deferred to the first time
	// the enrollment is linked to a host (see the deferred-activity tests, and the enrollment is left unclaimed below).
	require.Equal(t, mdmEnrolledCountBefore, s.countActivitiesOfType(fleet.ActivityTypeMDMEnrolled{}.ActivityName()))

	expectedDeviceID := "AB157C3A18778F4FB21E2739066C1F27" // TODO: make the hard-coded deviceID in `s.newSecurityTokenMsg` configurable

	// Checking the host uuid was not set on mdm windows enrollments
	d, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(context.Background(), expectedDeviceID)
	require.NoError(t, err)
	require.Empty(t, d.HostUUID)
	require.Nil(t, d.EnrolledActivityAt, "an unlinked enrollment must leave the activity claim for the linking path")
}

func (s *integrationMDMTestSuite) TestInvalidRequestSecurityTokenRequestWithMissingAdditionalContext() {
	t := s.T()

	// create a new Host to get the UUID on the DB
	windowsHost := createOrbitEnrolledHost(t, "windows", "h1", s.ds)

	// Preparing the RequestSecurityToken Request message
	encodedBinToken, err := fleet.GetEncodedBinarySecurityToken(fleet.WindowsMDMProgrammaticEnrollmentType, *windowsHost.OrbitNodeKey)
	require.NoError(t, err)

	requestBytes, err := s.newSecurityTokenMsg(encodedBinToken, true, true)
	require.NoError(t, err)

	resp := s.DoRaw("POST", microsoft_mdm.MDE2EnrollPath, requestBytes, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)

	// Checking if SOAP response can be unmarshalled to an golang type
	var xmlType any
	err = xml.Unmarshal(resBytes, &xmlType)
	require.NoError(t, err)

	// Checking if SOAP response contains a valid SoapFault message
	resSoapMsg := string(resBytes)
	require.True(t, s.isXMLTagPresent("s:fault", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:value", resSoapMsg))
	require.True(t, s.isXMLTagContentPresent("s:text", resSoapMsg))
	require.True(t, s.checkIfXMLTagContains("s:text", "ContextItem item DeviceType is not present", resSoapMsg))
}

func (s *integrationMDMTestSuite) TestValidGetTOC() {
	t := s.T()

	// hacky check to make sure the assets were built (they require `-tags full`
	// when building the tests otherwise this test will always fail due to a
	// panic in server/bindata package)
	defer func() {
		if panicVal := recover(); panicVal != nil {
			s, ok := panicVal.(string)
			if ok && strings.Contains(s, "Assets may not be used when running Fleet as a library") {
				t.Skip("skipping, test will fail due to assets not built (requires '-tags full')")
			}
		}
	}()
	_, _ = bindata.Asset("check if assets are build")

	tosPath := microsoft_mdm.MDE2TOSPath + "?api-version=1.0&redirect_uri=ms-appx-web%3a%2f%2fMicrosoft.AAD.BrokerPlugin&client-request-id=f2cf3127-1e80-4d73-965d-42a3b84bdb40"
	resp := s.DoRaw("GET", tosPath, nil, http.StatusOK)

	resBytes, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Contains(t, resp.Header["Content-Type"], syncml.WebContainerContentType)

	resTOCcontent := string(resBytes)
	require.Contains(t, resTOCcontent,
		`href="ms-appx-web://Microsoft.AAD.BrokerPlugin?IsAccepted=true&amp;OpaqueBlob=f2cf3127-1e80-4d73-965d-42a3b84bdb40"`)
	// CSP blocks inline scripts and event handlers, so accepting must not rely on them.
	require.NotContains(t, resTOCcontent, "<script")
	require.NotContains(t, strings.ToLower(resTOCcontent), "onclick")

	// With CSP enabled, the inline <style> must carry the nonce the response's CSP header allows.
	rec := httptest.NewRecorder()
	endpointer.BrowserSecurityHeadersHandler(true, s.server.Config.Handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tosPath, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	nonce := regexp.MustCompile(`style-src 'self' 'nonce-([^']+)'`).FindStringSubmatch(rec.Header().Get("Content-Security-Policy"))
	require.Len(t, nonce, 2)
	require.Contains(t, rec.Body.String(), `<style nonce="`+nonce[1]+`">`)
}

func (s *integrationMDMTestSuite) TestGetTOCRejectsUnsafeRedirectURI() {
	t := s.T()

	// The TOS page reflects redirect_uri into its accept link, so a javascript:/data:/vbscript:
	// redirect_uri must be rejected rather than rendered, otherwise it enables reflected XSS (issue #16880).
	unsafeRedirectURIs := map[string]string{
		"javascript": "javascript:console.log(424281957)//",
		"data":       "data:text/html,<script>alert(1)</script>",
		"vbscript":   "vbscript:msgbox(1)",
	}

	for name, redirectURI := range unsafeRedirectURIs {
		t.Run(name, func(t *testing.T) {
			resp := s.DoRaw("GET", microsoft_mdm.MDE2TOSPath+"?api-version=1.0&redirect_uri="+url.QueryEscape(redirectURI)+
				"&client-request-id=f2cf3127-1e80-4d73-965d-42a3b84bdb40", nil, http.StatusOK)

			resBytes, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			resContent := string(resBytes)

			// The response must be a SOAP fault rather than the rendered TOS page, and must not reflect the payload.
			require.Contains(t, resp.Header["Content-Type"], syncml.SoapContentType)
			require.True(t, s.isXMLTagPresent("s:fault", resContent))
			require.NotContains(t, resContent, redirectURI)
			require.NotContains(t, resContent, "Agree and continue")
			require.NotContains(t, resContent, "IsAccepted=true")
		})
	}
}

func (s *integrationMDMTestSuite) TestWindowsMDM() {
	t := s.T()
	orbitHost, d := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	cmdOneUUID := uuid.New().String()
	commandOne := &fleet.MDMWindowsCommand{
		CommandUUID: cmdOneUUID,
		RawCommand: []byte(fmt.Sprintf(`
                     <Exec>
                       <CmdID>%s</CmdID>
                       <Item>
                         <Target>
                           <LocURI>./Device/Vendor/MSFT/Reboot/RebootNow</LocURI>
                         </Target>
                         <Meta>
                           <Format xmlns="syncml:metinf">null</Format>
                           <Type>text/plain</Type>
                         </Meta>
                         <Data></Data>
                       </Item>
                     </Exec>
		`, cmdOneUUID)),
		TargetLocURI: "./Device/Vendor/MSFT/Reboot/RebootNow",
	}
	err := s.ds.MDMWindowsInsertCommandForHosts(context.Background(), []string{orbitHost.UUID}, commandOne)
	require.NoError(t, err)

	cmds, err := d.StartManagementSession()
	require.NoError(t, err)
	// 2 Status + 1 Exec
	require.Len(t, cmds, 3)
	receivedCmd := cmds[cmdOneUUID]
	require.NotNil(t, receivedCmd)
	require.Equal(t, fleet.CmdExec, receivedCmd.Verb)
	require.Len(t, receivedCmd.Cmd.Items, 1)
	require.Equal(t, "./Device/Vendor/MSFT/Reboot/RebootNow", *receivedCmd.Cmd.Items[0].Target)

	msgID, err := d.GetCurrentMsgID()
	require.NoError(t, err)

	d.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		MsgRef:  &msgID,
		CmdRef:  &cmdOneUUID,
		Cmd:     new("Exec"),
		Data:    new("200"),
		Items:   nil,
		CmdID:   fleet.CmdID{Value: uuid.NewString()},
	})
	cmds, err = d.SendResponse()
	require.NoError(t, err)
	// the ack of the message should be the only returned command
	require.Len(t, cmds, 1)

	cmdTwoUUID := uuid.New().String()
	commandTwo := &fleet.MDMWindowsCommand{
		CommandUUID: cmdTwoUUID,
		RawCommand: []byte(fmt.Sprintf(`
                    <Get>
                      <CmdID>%s</CmdID>
                      <Item>
                        <Target>
                          <LocURI>./Device/Vendor/MSFT/DMClient/Provider/DEMO%%20MDM/SignedEntDMID</LocURI>
                        </Target>
                      </Item>
                    </Get>
		`, cmdTwoUUID)),
		TargetLocURI: "./Device/Vendor/MSFT/DMClient/Provider/DEMO%%20MDM/SignedEntDMID",
	}
	err = s.ds.MDMWindowsInsertCommandForHosts(context.Background(), []string{orbitHost.UUID}, commandTwo)
	require.NoError(t, err)

	cmdThreeUUID := uuid.New().String()
	commandThree := &fleet.MDMWindowsCommand{
		CommandUUID: cmdThreeUUID,
		RawCommand: []byte(fmt.Sprintf(`
                    <Replace>
                       <CmdID>%s</CmdID>
                       <Item>
                         <Target>
                           <LocURI>./Device/Vendor/MSFT/DMClient/Provider/DEMO%%20MDM/SignedEntDMID</LocURI>
                         </Target>
                         <Meta>
                           <Type xmlns="syncml:metinf">text/plain</Type>
                           <Format xmlns="syncml:metinf">chr</Format>
                         </Meta>
                         <Data>1</Data>
                       </Item>
                    </Replace>
		`, cmdThreeUUID)),
		TargetLocURI: "./Device/Vendor/MSFT/DMClient/Provider/DEMO%%20MDM/SignedEntDMID",
	}
	err = s.ds.MDMWindowsInsertCommandForHosts(context.Background(), []string{orbitHost.UUID}, commandThree)
	require.NoError(t, err)

	cmdFourUUID := uuid.New().String()
	commandFour := &fleet.MDMWindowsCommand{
		CommandUUID: cmdFourUUID,
		RawCommand: []byte(fmt.Sprintf(`
                    <Add>
                       <CmdID>%s</CmdID>
                       <Item>
                         <Target>
                           <LocURI>./Vendor/MSFT/WiFi/Profile/MyNetwork/WlanXml</LocURI>
                         </Target>
                         <Meta>
                           <Type xmlns="syncml:metinf">text/plain</Type>
                           <Format xmlns="syncml:metinf">chr</Format>
                         </Meta>
                         <Data>
						   &lt;?xml version=&quot;1.0&quot;?&gt;&lt;WLANProfile
						   xmlns=&quot;http://contoso.com/provisioning/EapHostConfig&quot;&gt;&lt;EapMethod&gt;&lt;Type
						 </Data>
                       </Item>
                    </Add>
		`, cmdFourUUID)),
		TargetLocURI: "./Vendor/MSFT/WiFi/Profile/MyNetwork/WlanXml",
	}
	err = s.ds.MDMWindowsInsertCommandForHosts(context.Background(), []string{orbitHost.UUID}, commandFour)
	require.NoError(t, err)

	cmds, err = d.StartManagementSession()
	require.NoError(t, err)
	// two status + the three commands we enqueued
	require.Len(t, cmds, 5)
	receivedCmdTwo := cmds[cmdTwoUUID]
	require.NotNil(t, receivedCmdTwo)
	require.Equal(t, fleet.CmdGet, receivedCmdTwo.Verb)
	require.Len(t, receivedCmdTwo.Cmd.Items, 1)
	require.Equal(t, "./Device/Vendor/MSFT/DMClient/Provider/DEMO%20MDM/SignedEntDMID", *receivedCmdTwo.Cmd.Items[0].Target)

	receivedCmdThree := cmds[cmdThreeUUID]
	require.NotNil(t, receivedCmdThree)
	require.Equal(t, fleet.CmdReplace, receivedCmdThree.Verb)
	require.Len(t, receivedCmdThree.Cmd.Items, 1)
	require.Equal(t, "./Device/Vendor/MSFT/DMClient/Provider/DEMO%20MDM/SignedEntDMID", *receivedCmdThree.Cmd.Items[0].Target)

	receivedCmdFour := cmds[cmdFourUUID]
	require.NotNil(t, receivedCmdFour)
	require.Equal(t, fleet.CmdAdd, receivedCmdFour.Verb)
	require.Len(t, receivedCmdFour.Cmd.Items, 1)
	require.Equal(t, "./Vendor/MSFT/WiFi/Profile/MyNetwork/WlanXml", *receivedCmdFour.Cmd.Items[0].Target)

	// status 200 for command Two  (Get)
	d.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		MsgRef:  &msgID,
		CmdRef:  &cmdTwoUUID,
		Cmd:     new("Get"),
		Data:    new("200"),
		Items:   nil,
		CmdID:   fleet.CmdID{Value: uuid.NewString()},
	})
	// results for command two (Get)
	cmdTwoRespUUID := uuid.NewString()
	d.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdResults},
		MsgRef:  &msgID,
		CmdRef:  &cmdTwoUUID,
		Cmd:     new("Replace"),
		Data:    new("200"),
		Items: []fleet.CmdItem{
			{
				Source: new("./Device/Vendor/MSFT/DMClient/Provider/DEMO%20MDM/SignedEntDMID"),
				Data:   &fleet.RawXmlData{Content: "0"},
			},
		},
		CmdID: fleet.CmdID{Value: cmdTwoRespUUID},
	})
	// status 200 for command Three (Replace)
	d.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		MsgRef:  &msgID,
		CmdRef:  &cmdThreeUUID,
		Cmd:     new("Replace"),
		Data:    new("200"),
		Items:   nil,
		CmdID:   fleet.CmdID{Value: uuid.NewString()},
	})
	// status 200 for command Four (Add)
	d.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		MsgRef:  &msgID,
		CmdRef:  &cmdFourUUID,
		Cmd:     new("Add"),
		Data:    new("200"),
		Items:   nil,
		CmdID:   fleet.CmdID{Value: uuid.NewString()},
	})
	cmds, err = d.SendResponse()
	require.NoError(t, err)

	// the ack of the message should be the only returned command
	require.Len(t, cmds, 1)

	// check command results

	getCommandFullResult := func(cmdUUID string) []byte {
		var fullResult []byte
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(context.Background(), q, &fullResult, `
			SELECT raw_response_gz
			FROM windows_mdm_responses wmr
			JOIN windows_mdm_command_results wmcr ON wmcr.response_id = wmr.id
			WHERE command_uuid = ?
			`, cmdUUID)
		})
		if len(fullResult) == 0 {
			return fullResult
		}
		gr, err := gzip.NewReader(bytes.NewReader(fullResult))
		require.NoError(t, err)
		defer gr.Close()
		out, err := io.ReadAll(gr)
		require.NoError(t, err)
		return out
	}

	var getMDMCmdResp getMDMCommandResultsResponse
	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &getMDMCmdResp, "command_uuid", cmdOneUUID)
	require.Len(t, getMDMCmdResp.Results, 1)
	require.NotZero(t, getMDMCmdResp.Results[0].UpdatedAt)
	getMDMCmdResp.Results[0].UpdatedAt = time.Time{}
	require.Equal(t, &fleet.MDMCommandResult{
		HostUUID:    orbitHost.UUID,
		CommandUUID: cmdOneUUID,
		Status:      "200",
		RequestType: "./Device/Vendor/MSFT/Reboot/RebootNow",
		Result:      getCommandFullResult(cmdOneUUID),
		Payload:     commandOne.RawCommand,
		Hostname:    orbitHost.Hostname,
	}, getMDMCmdResp.Results[0])

	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &getMDMCmdResp, "command_uuid", cmdTwoUUID)
	require.Len(t, getMDMCmdResp.Results, 1)
	require.NotZero(t, getMDMCmdResp.Results[0].UpdatedAt)
	getMDMCmdResp.Results[0].UpdatedAt = time.Time{}
	require.Equal(t, &fleet.MDMCommandResult{
		HostUUID:    orbitHost.UUID,
		CommandUUID: cmdTwoUUID,
		Status:      "200",
		RequestType: "./Device/Vendor/MSFT/DMClient/Provider/DEMO%%20MDM/SignedEntDMID",
		Result:      getCommandFullResult(cmdTwoUUID),
		Payload:     commandTwo.RawCommand,
		Hostname:    orbitHost.Hostname,
	}, getMDMCmdResp.Results[0])

	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &getMDMCmdResp, "command_uuid", cmdThreeUUID)
	require.Len(t, getMDMCmdResp.Results, 1)
	require.NotZero(t, getMDMCmdResp.Results[0].UpdatedAt)
	getMDMCmdResp.Results[0].UpdatedAt = time.Time{}
	require.Equal(t, &fleet.MDMCommandResult{
		HostUUID:    orbitHost.UUID,
		CommandUUID: cmdThreeUUID,
		Status:      "200",
		RequestType: "./Device/Vendor/MSFT/DMClient/Provider/DEMO%%20MDM/SignedEntDMID",
		Result:      getCommandFullResult(cmdThreeUUID),
		Hostname:    orbitHost.Hostname,
		Payload:     commandThree.RawCommand,
	}, getMDMCmdResp.Results[0])

	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &getMDMCmdResp, "command_uuid", cmdFourUUID)
	require.Len(t, getMDMCmdResp.Results, 1)
	require.NotZero(t, getMDMCmdResp.Results[0].UpdatedAt)
	getMDMCmdResp.Results[0].UpdatedAt = time.Time{}
	require.Equal(t, &fleet.MDMCommandResult{
		HostUUID:    orbitHost.UUID,
		CommandUUID: cmdFourUUID,
		Status:      "200",
		RequestType: "./Vendor/MSFT/WiFi/Profile/MyNetwork/WlanXml",
		Result:      getCommandFullResult(cmdFourUUID),
		Hostname:    orbitHost.Hostname,
		Payload:     commandFour.RawCommand,
	}, getMDMCmdResp.Results[0])
}

func (s *integrationMDMTestSuite) TestWindowsMDMCommandWithSecret() {
	t := s.T()
	orbitHost, d := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	secretValue := "abcd1234"
	req := fleet.CreateSecretVariablesRequest{
		SecretVariables: []fleet.SecretVariable{
			{
				Name:  "FLEET_SECRET_DATA",
				Value: secretValue,
			},
		},
	}
	secretResp := fleet.CreateSecretVariablesResponse{}
	s.DoJSON("PUT", "/api/latest/fleet/spec/secret_variables", req, http.StatusOK, &secretResp)

	cmdOneUUID := uuid.New().String()
	commandOne := &fleet.MDMWindowsCommand{
		CommandUUID: cmdOneUUID,
		RawCommand: []byte(fmt.Sprintf(`
                     <Exec>
                       <CmdID>%s</CmdID>
                       <Item>
                         <Target>
                           <LocURI>./Device/Vendor/MSFT/Reboot/RebootNow</LocURI>
                         </Target>
                         <Meta>
                           <Format xmlns="syncml:metinf">null</Format>
                           <Type>text/plain</Type>
                         </Meta>
                         <Data>$FLEET_SECRET_DATA</Data>
                       </Item>
                     </Exec>
		`, cmdOneUUID)),
		TargetLocURI: "./Device/Vendor/MSFT/Reboot/RebootNow",
	}
	err := s.ds.MDMWindowsInsertCommandForHosts(context.Background(), []string{orbitHost.UUID}, commandOne)
	require.NoError(t, err)

	cmds, err := d.StartManagementSession()
	require.NoError(t, err)
	// 2 Status + 1 Exec
	require.Len(t, cmds, 3)
	receivedCmd := cmds[cmdOneUUID]
	require.NotNil(t, receivedCmd)
	require.Equal(t, fleet.CmdExec, receivedCmd.Verb)
	require.Len(t, receivedCmd.Cmd.Items, 1)
	require.Equal(t, "./Device/Vendor/MSFT/Reboot/RebootNow", *receivedCmd.Cmd.Items[0].Target)
	assert.Equal(t, secretValue, receivedCmd.Cmd.Items[0].Data.Content)

	msgID, err := d.GetCurrentMsgID()
	require.NoError(t, err)

	d.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		MsgRef:  &msgID,
		CmdRef:  &cmdOneUUID,
		Cmd:     new("Exec"),
		Data:    new("200"),
		Items:   nil,
		CmdID:   fleet.CmdID{Value: uuid.NewString()},
	})
	cmds, err = d.SendResponse()
	require.NoError(t, err)
	// the ack of the message should be the only returned command
	require.Len(t, cmds, 1)

	var getMDMCmdResp getMDMCommandResultsResponse
	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &getMDMCmdResp, "command_uuid", cmdOneUUID)
	require.Len(t, getMDMCmdResp.Results, 1)
	// The secret value should not be exposed via the regular API.
	assert.NotContains(t, string(getMDMCmdResp.Results[0].Payload), secretValue)
	assert.Contains(t, string(getMDMCmdResp.Results[0].Payload), "$FLEET_SECRET_DATA")
}

// ageWindowsFleetdInstalls makes the device's earlier fleetd installs old enough for the next session to retry.
func (s *integrationMDMTestSuite) ageWindowsFleetdInstalls(mdmDeviceID string) {
	t := s.T()
	enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(t.Context(), mdmDeviceID)
	require.NoError(t, err)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `
			UPDATE windows_mdm_commands c JOIN windows_mdm_command_results r ON r.command_uuid = c.command_uuid
			SET c.created_at = c.created_at - INTERVAL 2 DAY, r.created_at = r.created_at - INTERVAL 2 DAY
			WHERE r.enrollment_id = ? AND c.target_loc_uri = ?`, enrollment.ID, syncml.FleetdWindowsInstallerGUID)
		return err
	})
}

func (s *integrationMDMTestSuite) TestWindowsAutomaticEnrollmentCommands() {
	t := s.T()
	ctx := context.Background()

	// define a global enroll secret
	err := s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: t.Name()}})
	require.NoError(t, err)

	tenantID := uuid.New().String()
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

	azureMail := "foo.bar.baz@example.com"
	d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, azureMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
	require.NoError(t, d.Enroll())

	checkinAndAck := func(expectFleetdCmds bool) {
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)

		// Find fleetd install commands by GUID. Autopilot devices also
		// receive ESP hold commands (Replace/Add on CSP nodes) which we
		// ignore here.
		var fleetdAddCmd, fleetdExecCmd fleet.ProtoCmdOperation
		for _, c := range cmds {
			if c.Cmd.GetTargetURI() == syncml.FleetdWindowsInstallerGUID {
				switch c.Verb {
				case "Add":
					fleetdAddCmd = c
				case "Exec":
					fleetdExecCmd = c
				}
			}
		}

		if !expectFleetdCmds {
			require.Empty(t, fleetdAddCmd.Cmd.CmdID.Value, "should not have fleetd Add command")
			require.Empty(t, fleetdExecCmd.Cmd.CmdID.Value, "should not have fleetd Exec command")
			return
		}

		require.NotEmpty(t, fleetdAddCmd.Cmd.CmdID.Value, "should have fleetd Add command")
		require.NotEmpty(t, fleetdExecCmd.Cmd.CmdID.Value, "should have fleetd Exec command")
		require.Len(t, fleetdExecCmd.Cmd.Items, 1)

		var installJob struct {
			Product struct {
				ContentURL  string `xml:"Download>ContentURLList>ContentURL"`
				FileHash    string `xml:"Validation>FileHash"`
				CommandLine string `xml:"Enforcement>CommandLine"`
			} `xml:"Product"`
		}
		err = xml.Unmarshal([]byte(fleetdExecCmd.Cmd.Items[0].Data.Content), &installJob)
		require.NoError(t, err)
		require.Equal(t, s.mockedDownloadFleetdmMeta.MSIURL, installJob.Product.ContentURL)
		require.Equal(t, s.mockedDownloadFleetdmMeta.MSISha256, installJob.Product.FileHash)

		// The device enrolled with a valid UPN (azureMail), so the command line
		// should include an EUA_TOKEN argument.
		require.Contains(t, installJob.Product.CommandLine, `EUA_TOKEN="`)
		require.Contains(t, installJob.Product.CommandLine, `FLEET_URL="`)
		require.Contains(t, installJob.Product.CommandLine, `FLEET_SECRET="`)

		// reply with success for both commands
		msgID, err := d.GetCurrentMsgID()
		require.NoError(t, err)

		d.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus},
			MsgRef:  &msgID,
			CmdRef:  &fleetdAddCmd.Cmd.CmdID.Value,
			Cmd:     &fleetdAddCmd.Verb,
			Data:    new("200"),
			Items:   nil,
			CmdID:   fleet.CmdID{Value: uuid.NewString()},
		})
		d.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus},
			MsgRef:  &msgID,
			CmdRef:  &fleetdExecCmd.Cmd.CmdID.Value,
			Cmd:     &fleetdExecCmd.Verb,
			Data:    new("200"),
			Items:   nil,
			CmdID:   fleet.CmdID{Value: uuid.NewString()},
		})
		cmds, err = d.SendResponse()
		require.NoError(t, err)

		// The ack response includes at least a Status command. Autopilot
		// devices also receive ESP hold commands (Replace/Add).
		var hasStatus bool
		for _, c := range cmds {
			if c.Verb == "Status" {
				hasStatus = true
				break
			}
		}
		require.True(t, hasStatus, "ack response should include a Status command")
	}

	// start a management session, will receive the install fleetd commands
	checkinAndAck(true)

	// Fleetd is still not reported as installed, but the install was just sent.
	checkinAndAck(false)

	// Once the install had time to work, it's retried.
	s.ageWindowsFleetdInstalls(d.DeviceID)
	checkinAndAck(true)
	checkinAndAck(false)
	s.ageWindowsFleetdInstalls(d.DeviceID)

	// simulate fleetd installed and enrolled
	host := createOrbitEnrolledHost(t, "windows", "h1", s.ds)
	updated, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, d.DeviceID)
	require.NoError(t, err)
	require.True(t, updated)
	err = s.ds.SetOrUpdateHostOrbitInfo(ctx, host.ID, "1.23", sql.NullString{}, sql.NullBool{})
	require.NoError(t, err)

	// start a new management session again, Fleetd is reported as installed so
	// it does not receive the commands
	checkinAndAck(false)
}

func (s *integrationMDMTestSuite) TestWindowsAutopilotESPCommands() {
	t := s.T()
	ctx := context.Background()

	// Shared setup: enroll secret, Entra tenant, and a team with no profiles or setup-experience items, so every release
	// gate passes at the first Active checkin. The scenarios verify the state transitions (Pending -> Active -> None)
	// without needing profile delivery.
	err := s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: t.Name()}})
	require.NoError(t, err)
	tenantID := uuid.New().String()
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)
	tm, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	// findUserRelease returns the user-scope ServerHasFinishedProvisioning Replace from a command batch, nil when absent.
	findUserRelease := func(cmds map[string]fleet.ProtoCmdOperation) *fleet.ProtoCmdOperation {
		for _, c := range cmds {
			uri := c.Cmd.GetTargetURI()
			if c.Verb == fleet.CmdReplace && strings.Contains(uri, "./User/") && strings.Contains(uri, "ServerHasFinishedProvisioning") {
				return &c
			}
		}
		return nil
	}
	// ackAll acks every non-Status command in the batch with 200, except the command with statusOverrideUUID
	// which is acked with the given status. Returns the server's response to the ack message.
	ackAll := func(t *testing.T, d *mdmtest.TestWindowsMDMClient, cmds map[string]fleet.ProtoCmdOperation, statusOverrideUUID, overrideStatus string) map[string]fleet.ProtoCmdOperation {
		ackMsgID, err := d.GetCurrentMsgID()
		require.NoError(t, err)
		for _, c := range cmds {
			if c.Verb == "Status" {
				continue
			}
			status := "200"
			if c.Cmd.CmdID.Value == statusOverrideUUID {
				status = overrideStatus
			}
			d.AppendResponse(fleet.SyncMLCmd{
				XMLName: xml.Name{Local: fleet.CmdStatus},
				MsgRef:  &ackMsgID, CmdRef: &c.Cmd.CmdID.Value,
				Cmd: &c.Verb, Data: &status,
				CmdID: fleet.CmdID{Value: uuid.NewString()},
			})
		}
		resp, err := d.SendResponse()
		require.NoError(t, err)
		return resp
	}
	// awaiting returns the device's current awaiting_configuration state.
	awaiting := func(t *testing.T, d *mdmtest.TestWindowsMDMClient) fleet.WindowsMDMAwaitingConfiguration {
		enrolledDevice, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.DeviceID)
		require.NoError(t, err)
		return enrolledDevice.AwaitingConfiguration
	}
	// enrollToActive enrolls a device via Autopilot (Automatic + InOOBE -> awaiting_configuration=Pending), acks the
	// first checkin (fleetd install and ESP hold commands), simulates fleetd on the team (orbit host + host_uuid link),
	// and advances the enrollment to Active. Returns a client ready to receive the release.
	enrollToActive := func(t *testing.T, azureMail, hostName string) *mdmtest.TestWindowsMDMClient {
		d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, azureMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
		require.NoError(t, d.Enroll())

		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		ackAll(t, d, cmds, "", "")

		host := createOrbitEnrolledHost(t, "windows", hostName, s.ds)
		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
			TeamID:  &tm.ID,
			HostIDs: []uint{host.ID},
		}, http.StatusOK, &addHostsToTeamResponse{})
		updated, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, d.DeviceID)
		require.NoError(t, err)
		require.True(t, updated)
		err = s.ds.SetOrUpdateHostOrbitInfo(ctx, host.ID, "1.23", sql.NullString{}, sql.NullBool{})
		require.NoError(t, err)

		// First management checkin after orbit links: device transitions to Active.
		_, err = d.StartManagementSession()
		require.NoError(t, err)
		require.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, awaiting(t, d))
		return d
	}

	// countSessionStartCmds counts the ESP hold bundles (by a command only the hold bundle carries) and the
	// DevDetail serial Gets in a response.
	countSessionStartCmds := func(cmds map[string]fleet.ProtoCmdOperation) (holds, devDetailGets int) {
		for _, c := range cmds {
			uri := c.Cmd.GetTargetURI()
			switch {
			case strings.HasSuffix(uri, "/FirstSyncStatus/SkipDeviceStatusPage"):
				holds++
			case c.Verb == fleet.CmdGet && uri == devDetailSMBIOSSerialNumberURI:
				devDetailGets++
			}
		}
		return holds, devDetailGets
	}
	// requireStatusOnly asserts a reply that lets the device end the session: the SyncHdr ack and no protocol
	// commands.
	requireStatusOnly := func(t *testing.T, cmds map[string]fleet.ProtoCmdOperation) {
		require.NotEmpty(t, cmds, "the SyncHdr Status ack is always sent")
		for _, c := range cmds {
			assert.Equal(t, fleet.CmdStatus, c.Verb, "unexpected %s %s mid-session", c.Verb, c.Cmd.GetTargetURI())
		}
	}

	t.Run("pending hold commands are only sent at session start", func(t *testing.T) {
		d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, "esp-pending@example.com", mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
		require.NoError(t, d.Enroll())

		// The test client retries a challenged request under the same MsgID, so both MsgID 1 and the MsgID 2
		// ack are session start.
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		holds, gets := countSessionStartCmds(cmds)
		require.Equal(t, 1, holds)
		require.Equal(t, 1, gets)
		cmds = ackAll(t, d, cmds, "", "")
		holds, gets = countSessionStartCmds(cmds)
		require.Equal(t, 1, holds)
		require.Equal(t, 1, gets)

		// MsgID 3 gets only Status acks.
		cmds = ackAll(t, d, cmds, "", "")
		requireStatusOnly(t, cmds)
		assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationPending, awaiting(t, d))

		// The next session re-sends them while still unlinked.
		cmds, err = d.StartManagementSession()
		require.NoError(t, err)
		holds, gets = countSessionStartCmds(cmds)
		require.Equal(t, 1, holds)
		require.Equal(t, 1, gets)
	})

	t.Run("serial reply links and transitions mid-session", func(t *testing.T) {
		// The shape real devices follow: the DevDetail Get sent at session start is answered on MsgID 3, which
		// links the host and moves the enrollment to Active in that same message.
		for _, tc := range []struct {
			name          string
			suffix        string
			agentEnrolled bool
		}{
			// As when the device comes back from a reset, which forgets the host's agent, and enrolls again from the hardware the host
			// was linked to.
			{name: "host no agent has enrolled as", suffix: "esp-link"},
			// The serial is only the device's claim, so the host's own agent has to link it instead.
			{name: "host an agent enrolled as", suffix: "esp-link-agent", agentEnrolled: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				host := createOrbitEnrolledHost(t, "windows", tc.suffix, s.ds)
				if !tc.agentEnrolled {
					mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
						_, err := q.ExecContext(ctx, `UPDATE hosts SET orbit_node_key = NULL, node_key = NULL WHERE id = ?`, host.ID)
						return err
					})
				}
				d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, tc.suffix+"@example.com", mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
				require.NoError(t, d.Enroll())
				if !tc.agentEnrolled {
					mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
						_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by, mdm_hardware_id)
							VALUES (?, 'windows', ?, 'windows_link', ?)`, host.UUID, host.ID, d.HardwareID)
						return err
					})
				}

				cmds, err := d.StartManagementSession()
				require.NoError(t, err)
				cmds = ackAll(t, d, cmds, "", "")
				holds, gets := countSessionStartCmds(cmds)
				require.Equal(t, 1, holds)
				require.Equal(t, 1, gets)

				// MsgID 3: ack the batch and answer the Get with the serial.
				msgID, err := d.GetCurrentMsgID()
				require.NoError(t, err)
				d.AppendResponse(fleet.SyncMLCmd{
					XMLName: xml.Name{Local: fleet.CmdResults},
					CmdID:   fleet.CmdID{Value: uuid.NewString()},
					MsgRef:  &msgID, CmdRef: new(fleet.FleetInternalCmdIDPrefix + "devdetail-smbios-serial"),
					Cmd:   new(fleet.CmdGet),
					Items: []fleet.CmdItem{{Source: new(devDetailSMBIOSSerialNumberURI), Data: &fleet.RawXmlData{Content: host.HardwareSerial}}},
				})
				cmds = ackAll(t, d, cmds, "", "")

				holds, gets = countSessionStartCmds(cmds)
				assert.Zero(t, holds, "no hold bundle mid-session")
				assert.Zero(t, gets, "no Get mid-session")
				var transition *fleet.ProtoCmdOperation
				for _, c := range cmds {
					if c.Verb == fleet.CmdReplace && strings.HasSuffix(c.Cmd.GetTargetURI(), "/DevicePreparation/PolicyProviders/"+syncml.DocProvisioningAppProviderID+"/InstallationState") {
						transition = &c
					}
				}
				enrolledDevice, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.DeviceID)
				require.NoError(t, err)
				if tc.agentEnrolled {
					assert.Nil(t, transition, "no transition without a link")
					assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationPending, awaiting(t, d))
					assert.Empty(t, enrolledDevice.HostUUID)
					refetched, err := s.ds.Host(ctx, host.ID)
					require.NoError(t, err)
					assert.True(t, refetched.RefetchRequested, "the host's agent is asked to report the MDM device ID that links it")
					return
				}
				require.NotNil(t, transition, "the reply must carry the DevicePreparation InstallationState=3")
				assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, awaiting(t, d))
				assert.Equal(t, host.UUID, enrolledDevice.HostUUID)
			})
		}
	})

	t.Run("user-scope release rejected with 405 then retried until acked", func(t *testing.T) {
		d := enrollToActive(t, "esp-retry@example.com", "esp-h1")

		// All release gates pass: the release commands are sent, including the user-scope ServerHasFinishedProvisioning Replace.
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		userRelease := findUserRelease(cmds)
		require.NotNil(t, userRelease, "should release device with the user-scope ServerHasFinishedProvisioning")

		// Sending the release must NOT complete the ESP on Fleet's side: during OOBE the device rejects
		// user-scope writes with SyncML 405 until its user MDM context initializes.
		assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, awaiting(t, d),
			"enrollment must stay Active until the user-scope release is acked 200")

		// The device 405s the user-scope Replace (user MDM context not ready) and acks everything else 200.
		afterNack := ackAll(t, d, cmds, userRelease.Cmd.CmdID.Value, "405")
		assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, awaiting(t, d),
			"a 405 on the user-scope release must NOT complete the ESP")

		// The server re-sends the user-scope Replace in its reply to the ack: the test client retries a
		// challenged request under the same MsgID, so its ack carries MsgID 2, within the session-start retry
		// gate (isOMADMSessionStart). Real devices ack on MsgID 3+ and get the retry at the next session
		// instead; that shape is covered by the "acked 405 mid-session" unit subtest.
		retry := findUserRelease(afterNack)
		require.NotNil(t, retry, "the user-scope release must be re-sent after a 405")

		// The user MDM context is now up: the device accepts the retried Replace. The 200 ack completes the ESP
		// within the same message exchange (results are recorded before the ESP handler runs).
		ackAll(t, d, map[string]fleet.ProtoCmdOperation{retry.Cmd.CmdID.Value: *retry}, "", "")
		assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, awaiting(t, d),
			"the 200 ack of the user-scope release completes the ESP")
	})

	t.Run("user-scope release acked immediately", func(t *testing.T) {
		// The zero-retry happy path: the device accepts the release on the first send.
		d := enrollToActive(t, "esp-happy@example.com", "esp-h2")

		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		require.NotNil(t, findUserRelease(cmds), "should release device with the user-scope ServerHasFinishedProvisioning")
		assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, awaiting(t, d),
			"enrollment must stay Active until the user-scope release is acked 200")

		// The device acks everything 200. Completion commits within the same message exchange, and the server
		// must not send another release attempt in its reply.
		afterAck := ackAll(t, d, cmds, "", "")
		assert.Nil(t, findUserRelease(afterAck), "no retry may follow a successful ack")
		assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, awaiting(t, d),
			"the 200 ack of the user-scope release completes the ESP")
	})
}

func (s *integrationMDMTestSuite) TestWindowsAzureInitiatedBadKeys() {
	t := s.T()
	ctx := context.Background()

	// define a global enroll secret
	err := s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: t.Name()}})
	require.NoError(t, err)

	// We could generate the key differently, this just ensures it's generated the same as the "happy path" tests
	_, badKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)

	tenantID := uuid.New().String()
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

	autopilotUserMail := "swan@example.com"

	// Bad key
	mdmDevice := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, autopilotUserMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(badKey, defaultFakeJWTKeyID, tenantID))
	err = mdmDevice.Enroll()
	s.Require().Error(err)

	// Good key but wrong ID
	mdmDevice = mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, autopilotUserMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, "bad-key-id", tenantID))
	err = mdmDevice.Enroll()
	s.Require().Error(err)

	// Happy path to ensure the setup is correct
	mdmDevice = mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, autopilotUserMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
	err = mdmDevice.Enroll()
	s.Require().NoError(err)
}

func (s *integrationMDMTestSuite) TestWindowsAzureInitiatedTenantIDs() {
	t := s.T()
	ctx := context.Background()

	// define a global enroll secret
	err := s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: t.Name()}})
	require.NoError(t, err)

	tenantID := uuid.New().String()
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

	autopilotUserMail := "swan@example.com"

	// Bad entra tenant ID
	mdmDevice := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, autopilotUserMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, uuid.New().String()))
	err = mdmDevice.Enroll()
	s.Require().Error(err)

	// Happy path to ensure the setup is correct
	mdmDevice = mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, autopilotUserMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
	err = mdmDevice.Enroll()
	s.Require().NoError(err)
}

func (s *integrationMDMTestSuite) TestWindowsAzureInitiatedEnrollmentAndMapping() {
	t := s.T()
	ctx := context.Background()

	// define a global enroll secret, with characters the fleetd install command's XML has to escape
	enrollSecret := t.Name() + "&<b>'c]]>"
	err := s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: enrollSecret}})
	require.NoError(t, err)

	tenantID := uuid.New().String()
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

	team, err := s.ds.NewTeam(context.Background(), &fleet.Team{
		Name:        "team1_" + t.Name(),
		Description: "desc team1_" + t.Name(),
	})
	require.NoError(t, err)

	// Enroll another host to ensure the wires don't get crossed somehow
	autopilotUserMail := "swan@example.com"
	autopilotDevice := s.enrollWindowsHostInMDMViaAutopilot(s.server.URL, autopilotUserMail, tenantID)
	require.NoError(t, autopilotDevice.Enroll())

	settingsAppUserMail := "fleetie@example.com"
	settingsAppHost, settingsAppDevice := s.createWindowsHostThenEnrollMDMViaSettingsApp(s.server.URL, settingsAppUserMail, tenantID)
	require.NoError(t, settingsAppDevice.Enroll())

	// Transfer the host to the team. Ensure it doesn't wind up in "No team" at the end
	s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{TeamID: &team.ID, HostIDs: []uint{settingsAppHost.ID}}, http.StatusOK, &addHostsToTeamResponse{})

	checkinAndAck := func(device *mdmtest.TestWindowsMDMClient, expectFleetdCmds bool) {
		cmds, err := device.StartManagementSession()
		require.NoError(t, err)

		// Find fleetd install commands by GUID. Autopilot devices also
		// receive ESP hold commands (Replace/Add on CSP nodes) which we
		// ignore here.
		var fleetdAddCmd, fleetdExecCmd fleet.ProtoCmdOperation
		for _, c := range cmds {
			if c.Cmd.GetTargetURI() == syncml.FleetdWindowsInstallerGUID {
				switch c.Verb {
				case "Add":
					fleetdAddCmd = c
				case "Exec":
					fleetdExecCmd = c
				}
			}
		}

		if !expectFleetdCmds {
			require.Empty(t, fleetdAddCmd.Cmd.CmdID.Value, "should not have fleetd Add command")
			require.Empty(t, fleetdExecCmd.Cmd.CmdID.Value, "should not have fleetd Exec command")
			return
		}

		// Enrollment via settings app or autopilot always results in a fleetd install command, even if already installed,
		// as there's no way to tell at point of MDM enrollment if fleetd is already installed.
		require.NotEmpty(t, fleetdAddCmd.Cmd.CmdID.Value, "should have fleetd Add command")
		require.NotEmpty(t, fleetdExecCmd.Cmd.CmdID.Value, "should have fleetd Exec command")
		require.Len(t, fleetdExecCmd.Cmd.Items, 1)

		var installJob struct {
			Product struct {
				ContentURL  string `xml:"Download>ContentURLList>ContentURL"`
				FileHash    string `xml:"Validation>FileHash"`
				CommandLine string `xml:"Enforcement>CommandLine"`
			} `xml:"Product"`
		}
		err = xml.Unmarshal([]byte(fleetdExecCmd.Cmd.Items[0].Data.Content), &installJob)
		require.NoError(t, err)
		require.Equal(t, s.mockedDownloadFleetdmMeta.MSIURL, installJob.Product.ContentURL)
		require.Equal(t, s.mockedDownloadFleetdmMeta.MSISha256, installJob.Product.FileHash)
		require.Contains(t, installJob.Product.CommandLine, "FLEET_SECRET=\""+enrollSecret+"\"")

		// reply with success for both commands
		msgID, err := device.GetCurrentMsgID()
		require.NoError(t, err)

		device.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus},
			MsgRef:  &msgID,
			CmdRef:  &fleetdAddCmd.Cmd.CmdID.Value,
			Cmd:     &fleetdAddCmd.Verb,
			Data:    new("200"),
			Items:   nil,
			CmdID:   fleet.CmdID{Value: uuid.NewString()},
		})
		device.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus},
			MsgRef:  &msgID,
			CmdRef:  &fleetdExecCmd.Cmd.CmdID.Value,
			Cmd:     &fleetdExecCmd.Verb,
			Data:    new("200"),
			Items:   nil,
			CmdID:   fleet.CmdID{Value: uuid.NewString()},
		})
		cmds, err = device.SendResponse()
		require.NoError(t, err)

		// The ack response includes at least a Status command. Autopilot
		// devices also receive ESP hold commands (Replace/Add).
		var hasStatus bool
		for _, c := range cmds {
			if c.Verb == "Status" {
				hasStatus = true
				break
			}
		}
		require.True(t, hasStatus, "ack response should include a Status command")
	}

	// windowsEnrolledDetails is the mdm_enrolled payload expected for a linked Windows host.
	windowsEnrolledDetails := func(host *fleet.Host, installedFromDEP bool) string {
		return fmt.Sprintf(`{
			"mdm_platform": "microsoft",
			"host_id": %d,
			"host_serial": "%s",
			"installed_from_dep": %t,
			"host_display_name": "%s",
			"enrollment_id": null,
			"platform": "windows"
		 }`, host.ID, host.HardwareSerial, installedFromDEP, host.DisplayName())
	}

	// Neither Entra enrollment has an mdm_enrolled activity yet: the WSTEP exchange carries no serial and no host UUID,
	// so the activity waits for the enrollment to be linked to a host rather than being recorded without either.
	mdmEnrolledName := fleet.ActivityTypeMDMEnrolled{}.ActivityName()
	require.Zero(t, s.countHostActivitiesOfType(settingsAppHost.ID, mdmEnrolledName))

	// start a management session, will receive the install fleetd commands
	checkinAndAck(settingsAppDevice, true)

	// Fleetd is not reported as installed, but the install isn't sent again until the last one had time to work.
	// Note: A retry doesn't mean on a real host the actual install will run twice, review
	// Microsoft MDM code to see how this is done so that it only installs once
	checkinAndAck(settingsAppDevice, false)
	s.ageWindowsFleetdInstalls(settingsAppDevice.DeviceID)
	checkinAndAck(settingsAppDevice, true)
	s.ageWindowsFleetdInstalls(settingsAppDevice.DeviceID)

	// Start a management session for the autopilot device then create the host
	checkinAndAck(autopilotDevice, true)

	autopilotHost := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)

	// The host isn't linked yet, so a retry that is due is still sent
	checkinAndAck(autopilotDevice, false)
	s.ageWindowsFleetdInstalls(autopilotDevice.DeviceID)
	checkinAndAck(autopilotDevice, true)

	// A secret the fleetd installer can't take goes to the registry ahead of the install. A device that already ingested the
	// ADMX, or has the installer's node, answers its Add with 418, and that must not make Fleet resend the install.
	s.ageWindowsFleetdInstalls(autopilotDevice.DeviceID)
	routedSecret := `a"b&<c>ñ\` //nolint:gosec // G101: test value, not a real credential
	require.NoError(t, s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: routedSecret}}))
	cmds, err := autopilotDevice.StartManagementSession()
	require.NoError(t, err)
	// The test client groups commands by verb, so the order the device sees is checked in TestEnqueueInstallFleetdMintsOnlyWhenInstalling.
	installCmds := map[string]fleet.ProtoCmdOperation{}
	var keys []string
	for _, c := range cmds {
		switch c.Cmd.GetTargetURI() {
		case windowsEnrollSecretADMXInstallURI, windowsEnrollSecretPolicyURI, syncml.FleetdWindowsInstallerGUID:
			installCmds[c.Verb+" "+c.Cmd.GetTargetURI()] = c
			keys = append(keys, c.Verb+" "+c.Cmd.GetTargetURI())
		}
	}
	admxAdd := "Add " + windowsEnrollSecretADMXInstallURI
	policyReplace := "Replace " + windowsEnrollSecretPolicyURI
	installExec := "Exec " + syncml.FleetdWindowsInstallerGUID
	require.ElementsMatch(t, []string{admxAdd, policyReplace, "Add " + syncml.FleetdWindowsInstallerGUID, installExec}, keys)
	var policy struct {
		Data struct {
			Value string `xml:"value,attr"`
		} `xml:"data"`
	}
	require.NoError(t, xml.Unmarshal([]byte("<p>"+html.UnescapeString(installCmds[policyReplace].Cmd.Items[0].Data.Content)+"</p>"), &policy))
	require.Equal(t, routedSecret, policy.Data.Value)
	require.NotContains(t, installCmds[installExec].Cmd.Items[0].Data.Content, "FLEET_SECRET=")

	msgID, err := autopilotDevice.GetCurrentMsgID()
	require.NoError(t, err)
	for key, c := range installCmds {
		status := "200"
		if key == admxAdd || key == "Add "+syncml.FleetdWindowsInstallerGUID {
			status = "418"
		}
		autopilotDevice.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus},
			MsgRef:  &msgID,
			CmdRef:  &c.Cmd.CmdID.Value,
			Cmd:     &c.Verb,
			Data:    new(status),
			CmdID:   fleet.CmdID{Value: uuid.NewString()},
		})
	}
	cmds, err = autopilotDevice.SendResponse()
	require.NoError(t, err)
	for _, c := range cmds {
		require.NotEqual(t, syncml.FleetdWindowsInstallerGUID, c.Cmd.GetTargetURI(), "the install must not be resent")
	}
	require.NoError(t, s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: enrollSecret}}))

	// Simulate fleetd fetching queries and reporting back the device ID via MDM queries
	// for the "settings app" device
	s.simulateMDMWindowsQueries(t, settingsAppHost, settingsAppDevice)

	// The MDM Enrollment should now be linked to the host
	mdmEnrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, settingsAppHost.UUID)
	require.NoError(t, err)
	require.Equal(t, settingsAppDevice.DeviceID, mdmEnrollment.MDMDeviceID)

	// Linking happened through osquery's direct-ingest backstop, which cannot record an activity itself, so the
	// enrollment is still unannounced until the device's next management session.
	require.Zero(t, s.countHostActivitiesOfType(settingsAppHost.ID, mdmEnrolledName))

	// start a new management session again, Fleetd is reported as installed so
	// it does not receive the commands
	checkinAndAck(settingsAppDevice, false)

	// That session recorded the deferred activity, now carrying the host id and serial the Entra enrollment could not
	// know. This host enrolled from the settings app (not in OOBE), so it is a manual enrollment.
	// Asserted against the host's own timeline, which also proves the activity is linked to the host and not just in
	// the global feed.
	s.lastHostActivityMatches(settingsAppHost.ID, mdmEnrolledName, windowsEnrolledDetails(settingsAppHost, false), 0)
	require.Equal(t, 1, s.countHostActivitiesOfType(settingsAppHost.ID, mdmEnrolledName))

	// A further session must not record a second one. Assert the count, not just the payload: a duplicate would be
	// byte-identical and would slip past a details-only comparison.
	checkinAndAck(settingsAppDevice, false)
	require.Equal(t, 1, s.countHostActivitiesOfType(settingsAppHost.ID, mdmEnrolledName))

	// But the autopilot device still receives commands...
	s.ageWindowsFleetdInstalls(autopilotDevice.DeviceID)
	checkinAndAck(autopilotDevice, true)

	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", settingsAppHost.ID), nil, http.StatusOK, &hostResp)
	// Host was not transferred
	require.NotNil(t, hostResp.Host.TeamID)
	require.Equal(t, team.ID, *hostResp.Host.TeamID)

	// Host enrolled via settings app and is marked as enrolled manually
	require.NotNil(t, hostResp.Host.MDM.EnrollmentStatus)
	require.Equal(t, "On (manual)", *hostResp.Host.MDM.EnrollmentStatus)

	// Host has the end user mapped correctly
	require.Len(t, hostResp.Host.EndUsers, 1)
	require.Equal(t, settingsAppUserMail, hostResp.Host.EndUsers[0].IdpUserName)

	// Autopilot host checks in, gets queries, reports back
	s.simulateMDMWindowsQueries(t, autopilotHost, autopilotDevice)

	mdmEnrollment, err = s.ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, autopilotHost.UUID)
	require.NoError(t, err)
	require.Equal(t, autopilotDevice.DeviceID, mdmEnrollment.MDMDeviceID)

	// Same for the Autopilot device, except this one enrolled during OOBE, so it is an automatic enrollment.
	checkinAndAck(autopilotDevice, false)
	s.lastHostActivityMatches(autopilotHost.ID, mdmEnrolledName, windowsEnrolledDetails(autopilotHost, true), 0)
	require.Equal(t, 1, s.countHostActivitiesOfType(autopilotHost.ID, mdmEnrolledName))

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", autopilotHost.ID), nil, http.StatusOK, &hostResp)

	// Host enrolled via Autopilot and is marked as enrolled automatically
	require.NotNil(t, hostResp.Host.MDM.EnrollmentStatus)
	require.Equal(t, "On (automatic)", *hostResp.Host.MDM.EnrollmentStatus)

	// Host has the end user mapped correctly
	require.Len(t, hostResp.Host.EndUsers, 1)
	require.Equal(t, autopilotUserMail, hostResp.Host.EndUsers[0].IdpUserName)

	// Re-run the queries
	s.simulateMDMWindowsQueries(t, autopilotHost, autopilotDevice)
	s.simulateMDMWindowsQueries(t, settingsAppHost, settingsAppDevice)

	// Just as a final sanity check the autopilot host is still marked as enrolled automatically
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", autopilotHost.ID), nil, http.StatusOK, &hostResp)

	// Host enrolled via Autopilot and is marked as enrolled automatically
	require.NotNil(t, hostResp.Host.MDM.EnrollmentStatus)
	require.Equal(t, "On (automatic)", *hostResp.Host.MDM.EnrollmentStatus)

	// And the Settings app host manually
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", settingsAppHost.ID), nil, http.StatusOK, &hostResp)

	// Host enrolled via settings app and is marked as enrolled manually
	require.NotNil(t, hostResp.Host.MDM.EnrollmentStatus)
	require.Equal(t, "On (manual)", *hostResp.Host.MDM.EnrollmentStatus)
}

func (s *integrationMDMTestSuite) TestValidManagementUnenrollRequest() {
	t := s.T()
	ctx := t.Context()

	// Target DeviceID to use
	_, mdmHost := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
	deviceID := mdmHost.DeviceID

	// Checking if device was enrolled
	_, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
	require.NoError(t, err)

	_, err = mdmHost.StartManagementSession()
	require.NoError(t, err)
	err = mdmHost.Unenroll()
	require.NoError(t, err)

	// Checking if device was unenrolled
	_, err = s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(context.Background(), deviceID)
	require.True(t, fleet.IsNotFound(err))
}

func (s *integrationMDMTestSuite) TestUpdateMDMWindowsEnrollmentsHostUUID() {
	ctx := context.Background()
	t := s.T()

	// simulate device that is MDM enrolled before fleetd is installed
	d := fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            "test-device-id",
		MDMHardwareID:          "test-hardware-id",
		MDMDeviceState:         "ds",
		MDMDeviceType:          "dt",
		MDMDeviceName:          "dn",
		MDMEnrollType:          "et",
		MDMEnrollUserID:        "euid",
		MDMEnrollProtoVersion:  "epv",
		MDMEnrollClientVersion: "ecv",
		MDMNotInOOBE:           false,
		HostUUID:               "", // empty host uuid when created
	}
	require.NoError(t, s.ds.MDMWindowsInsertEnrolledDevice(ctx, &d))

	gotDevice, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.MDMDeviceID)
	require.NoError(t, err)
	require.Empty(t, gotDevice.HostUUID)

	// create an enroll secret
	secret := uuid.New().String()
	var applyResp applyEnrollSecretSpecResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
		Spec: &fleet.EnrollSecretSpec{
			Secrets: []*fleet.EnrollSecret{{Secret: secret}},
		},
	}, http.StatusOK, &applyResp)

	// simulate fleetd installed and enrolled
	var resp enrollOrbitResponse
	hostUUID := uuid.New().String()
	hostSerial := "test-host-serial"
	s.DoJSON("POST", "/api/fleet/orbit/enroll", fleet.EnrollOrbitRequest{
		EnrollSecret:   secret,
		HardwareUUID:   hostUUID,
		HardwareSerial: hostSerial,
		Platform:       "windows",
	}, http.StatusOK, &resp)
	require.NotEmpty(t, resp.OrbitNodeKey)

	gotDevice, err = s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.MDMDeviceID)
	require.NoError(t, err)
	require.Empty(t, gotDevice.HostUUID)

	orbitHost, err := s.ds.LoadHostByOrbitNodeKey(ctx, resp.OrbitNodeKey)
	require.NoError(t, err)

	// simulate first report osquery host details
	updated, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, orbitHost.ID, hostUUID, d.MDMDeviceID)
	require.NoError(t, err)
	require.True(t, updated)

	// check that the host uuid was updated
	gotDevice, err = s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.MDMDeviceID)
	require.NoError(t, err)
	require.NotEmpty(t, gotDevice.HostUUID)
	require.Equal(t, hostUUID, gotDevice.HostUUID)
}

func (s *integrationMDMTestSuite) isXMLTagPresent(xmlTag string, payload string) bool {
	regex := fmt.Sprintf("<%s.*>", xmlTag)
	matched, err := regexp.MatchString(regex, payload)
	if err != nil {
		return false
	}

	return matched
}

func (s *integrationMDMTestSuite) isXMLTagContentPresent(xmlTag string, payload string) bool {
	regex := fmt.Sprintf("<%s.*>(.+)</%s.*>", xmlTag, xmlTag)
	matched, err := regexp.MatchString(regex, payload)
	if err != nil {
		return false
	}

	return matched
}

func (s *integrationMDMTestSuite) checkIfXMLTagContains(xmlTag string, xmlContent string, payload string) bool {
	regex := fmt.Sprintf("<%s.*>.*%s.*</%s.*>", xmlTag, xmlContent, xmlTag)

	matched, err := regexp.MatchString(regex, payload)
	if err != nil || !matched {
		return false
	}

	return true
}

func (s *integrationMDMTestSuite) newGetPoliciesMsg(deviceToken bool, encodedBinToken string) ([]byte, error) {
	if len(encodedBinToken) == 0 {
		return nil, errors.New("encodedBinToken is empty")
	}

	// JWT token by default
	tokType := syncml.BinarySecurityAzureEnroll
	if deviceToken {
		tokType = syncml.BinarySecurityDeviceEnroll
	}

	return []byte(`
			<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:u="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd" xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:wst="http://docs.oasis-open.org/ws-sx/ws-trust/200512" xmlns:ac="http://schemas.xmlsoap.org/ws/2006/12/authorization">
			<s:Header>
				<a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/pki/2009/01/enrollmentpolicy/IPolicy/GetPolicies</a:Action>
				<a:MessageID>urn:uuid:148132ec-a575-4322-b01b-6172a9cf8478</a:MessageID>
				<a:ReplyTo>
				<a:Address>http://www.w3.org/2005/08/addressing/anonymous</a:Address>
				</a:ReplyTo>
				<a:To s:mustUnderstand="1">https://mdmwindows.com/EnrollmentServer/Policy.svc</a:To>
				<wsse:Security s:mustUnderstand="1">
				<wsse:BinarySecurityToken ValueType="` + tokType + `" EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd#base64binary">` + encodedBinToken + `</wsse:BinarySecurityToken>
				</wsse:Security>
			</s:Header>
			<s:Body xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">
				<GetPolicies xmlns="http://schemas.microsoft.com/windows/pki/2009/01/enrollmentpolicy">
				<client>
					<lastUpdate xsi:nil="true"/>
					<preferredLanguage xsi:nil="true"/>
				</client>
				<requestFilter xsi:nil="true"/>
				</GetPolicies>
			</s:Body>
			</s:Envelope>`), nil
}

func (s *integrationMDMTestSuite) TestWindowsFreshEnrollEmptyQuery() {
	t := s.T()
	host, _ := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	// make sure we don't have any profiles
	s.Do(
		"POST",
		"/api/v1/fleet/mdm/profiles/batch",
		batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{}},
		http.StatusNoContent,
	)

	// Ensure we can read distributed queries for the host.
	err := s.ds.UpdateHostRefetchRequested(context.Background(), host.ID, true)
	require.NoError(t, err)

	s.lq.On("QueriesForHost", host.ID).Return(map[string]string{fmt.Sprintf("%d", host.ID): "SELECT 1 FROM osquery;"}, nil)

	req := getDistributedQueriesRequest{NodeKey: *host.NodeKey}
	var dqResp getDistributedQueriesResponse
	s.DoJSON("POST", "/api/osquery/distributed/read", req, http.StatusOK, &dqResp)
	// We no longer read profiles via osquery
	require.NotContains(t, dqResp.Queries, "fleet_detail_query_mdm_config_profiles_windows")
	require.Contains(t, dqResp.Queries, "fleet_detail_query_mdm_device_id_windows")
	require.NotEmpty(t, dqResp.Queries, "fleet_detail_query_mdm_device_id_windows")
}

// TestWindowsMDMXMLDecodeLimits checks that the MS-MDE2 routes reject a body packed with empty elements, which would take far
// more memory to decode than its size, and still take a large message from an enrolled device.
func (s *integrationMDMTestSuite) TestWindowsMDMXMLDecodeLimits() {
	t := s.T()

	// The discovery, policy and enroll routes share one decoder.
	authPolicies := `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` +
		`<Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment"><request><AuthPolicies>` +
		strings.Repeat(`<AuthPolicy/>`, 160_000) + `</AuthPolicies></request></Discover></s:Body></s:Envelope>`
	statuses := `<SyncML xmlns="SYNCML:SYNCML1.2"><SyncBody>` + strings.Repeat(`<Status/>`, 232_222) + `</SyncBody></SyncML>`
	for _, c := range []struct{ path, contentType, body string }{
		{microsoft_mdm.MDE2DiscoveryPath, syncml.SoapContentType, authPolicies},
		{microsoft_mdm.MDE2ManagementPath, syncml.SyncMLContentType, statuses},
	} {
		require.Less(t, len(c.body), int(fleet.MaxMicrosoftMDMSize))
		res := s.DoRawWithHeaders("POST", c.path, []byte(c.body), http.StatusBadRequest, map[string]string{"Content-Type": c.contentType})
		assert.Contains(t, extractServerErrorText(res.Body), "too many elements", c.path)
	}

	// An enrolled device answers a session with many commands in one message.
	host, d := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
	cmdUUIDs := make([]string, 500)
	for i := range cmdUUIDs {
		cmdUUIDs[i] = uuid.NewString()
		require.NoError(t, s.ds.MDMWindowsInsertCommandForHosts(t.Context(), []string{host.UUID}, &fleet.MDMWindowsCommand{
			CommandUUID: cmdUUIDs[i],
			RawCommand: fmt.Appendf(nil, `<Get><CmdID>%s</CmdID><Item><Target><LocURI>./DevDetail/SwV</LocURI></Target></Item></Get>`,
				cmdUUIDs[i]),
			TargetLocURI: "./DevDetail/SwV",
		}))
	}
	cmds, err := d.StartManagementSession()
	require.NoError(t, err)
	msgID, err := d.GetCurrentMsgID()
	require.NoError(t, err)
	for _, cmdUUID := range cmdUUIDs {
		require.Contains(t, cmds, cmdUUID)
		d.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus}, CmdID: fleet.CmdID{Value: uuid.NewString()}, MsgRef: &msgID, CmdRef: &cmdUUID,
			Cmd: new(fleet.CmdGet), Data: new("200"),
		})
		d.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdResults}, CmdID: fleet.CmdID{Value: uuid.NewString()}, MsgRef: &msgID, CmdRef: &cmdUUID,
			Cmd: new(fleet.CmdGet), Items: []fleet.CmdItem{{
				Source: new("./DevDetail/SwV"),
				Meta:   &fleet.Meta{Format: &fleet.MetaAttr{XMLNS: "syncml:metinf", Content: new("chr")}},
				Data:   &fleet.RawXmlData{Content: "10.0.26100.1"},
			}},
		})
	}
	_, err = d.SendResponse()
	require.NoError(t, err)

	for _, cmdUUID := range []string{cmdUUIDs[0], cmdUUIDs[len(cmdUUIDs)-1]} {
		results, err := s.ds.GetMDMWindowsCommandResults(t.Context(), cmdUUID, host.UUID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "200", results[0].Status)
	}
}

func (s *integrationMDMTestSuite) TestWindowsMigrationEnabled() {
	t := s.T()

	var acResp appConfigResponse
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.False(t, acResp.MDM.WindowsMigrationEnabled)

	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_migration_enabled": true
		}
	}`), http.StatusOK, &acResp)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.True(t, acResp.MDM.WindowsMigrationEnabled)
	s.lastActivityMatches(fleet.ActivityTypeEnabledWindowsMDMMigration{}.ActivityName(), "", 0)

	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_migration_enabled": false
		}
	}`), http.StatusOK, &acResp)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.False(t, acResp.MDM.WindowsMigrationEnabled)
	s.lastActivityMatches(fleet.ActivityTypeDisabledWindowsMDMMigration{}.ActivityName(), "", 0)

	// set migrations back to true to see if they turn false when turning MDM off
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_migration_enabled": true
		}
	}`), http.StatusOK, &acResp)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.True(t, acResp.MDM.WindowsMigrationEnabled)
	lastEnabledID := s.lastActivityMatches(fleet.ActivityTypeEnabledWindowsMDMMigration{}.ActivityName(), "", 0)

	// not providing any mdm update should leave the current values
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {}
	}`), http.StatusOK, &acResp)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.True(t, acResp.MDM.WindowsMigrationEnabled)
	// no new activity was created
	s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledWindowsMDMMigration{}.ActivityName(), "", lastEnabledID)

	// set to true again does not generate a new activity, was already true
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_migration_enabled": true
		}
	}`), http.StatusOK, &acResp)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.True(t, acResp.MDM.WindowsMigrationEnabled)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledWindowsMDMMigration{}.ActivityName(), "", lastEnabledID)

	res := s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_enabled": false,
			"windows_mdm_migration_enabled": true
		}
	}`), http.StatusUnprocessableEntity)
	errMsg := extractServerErrorText(res.Body)
	require.Contains(t, errMsg, "Windows MDM is not enabled")

	// turn off Windows MDM and try to enable migrations in a distinct call
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_enabled": false
		}
	}`), http.StatusOK, &acResp)
	require.False(t, acResp.MDM.WindowsEnabledAndConfigured)
	require.False(t, acResp.MDM.WindowsMigrationEnabled)

	res = s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": {
			"windows_mdm_migration_enabled": true
		}
	}`), http.StatusUnprocessableEntity)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, "Windows MDM is not enabled")
}

// for https://github.com/fleetdm/fleet/issues/29086
func (s *integrationMDMTestSuite) TestWipeWindowsReenrollAsNewHost() {
	t := s.T()
	ctx := context.Background()

	// create an MDM-enrolled Windows host
	host, winMDMClient := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	// update its serial number to empty, to simulate the DreamQuest device (and
	// others) where this can happen
	host.HardwareSerial = ""
	err := s.ds.UpdateHost(ctx, host)
	require.NoError(t, err)

	// get the host's information
	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.DeviceStatus)
	require.Equal(t, "unlocked", *getHostResp.Host.MDM.DeviceStatus)
	require.NotNil(t, getHostResp.Host.MDM.PendingAction)
	require.Empty(t, *getHostResp.Host.MDM.PendingAction)

	// wipe the host
	var wipeResp fleet.WipeHostResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", host.ID), nil, http.StatusOK, &wipeResp)
	require.Equal(t, fleet.PendingActionWipe, wipeResp.PendingAction)
	require.Equal(t, fleet.DeviceStatusUnlocked, wipeResp.DeviceStatus)

	// refresh the host's status, it is unlocked, pending wipe
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.DeviceStatus)
	require.Equal(t, string(fleet.DeviceStatusUnlocked), *getHostResp.Host.MDM.DeviceStatus)
	require.NotNil(t, getHostResp.Host.MDM.PendingAction)
	require.Equal(t, string(fleet.PendingActionWipe), *getHostResp.Host.MDM.PendingAction)

	status, err := s.ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	// simulate a successful wipe from the Windows device's MDM response
	cmds, err := winMDMClient.StartManagementSession()
	require.NoError(t, err)

	// two status + the wipe command we enqueued
	require.Len(t, cmds, 3)
	wipeCmd := cmds[status.WipeMDMCommand.CommandUUID]
	require.NotNil(t, wipeCmd)
	require.Equal(t, fleet.CmdExec, wipeCmd.Verb)
	require.Len(t, wipeCmd.Cmd.Items, 1)
	require.Equal(t, "./Device/Vendor/MSFT/RemoteWipe/doWipeProtected", *wipeCmd.Cmd.Items[0].Target)

	msgID, err := winMDMClient.GetCurrentMsgID()
	require.NoError(t, err)

	winMDMClient.AppendResponse(fleet.SyncMLCmd{
		XMLName: xml.Name{Local: fleet.CmdStatus},
		MsgRef:  &msgID,
		CmdRef:  &status.WipeMDMCommand.CommandUUID,
		Cmd:     new("Exec"),
		Data:    new("200"),
		Items:   nil,
		CmdID:   fleet.CmdID{Value: uuid.NewString()},
	})
	cmds, err = winMDMClient.SendResponse()
	require.NoError(t, err)
	// the ack of the message should be the only returned command
	require.Len(t, cmds, 1)

	// refresh the host's status, it is wiped
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.DeviceStatus)
	require.Equal(t, string(fleet.DeviceStatusWiped), *getHostResp.Host.MDM.DeviceStatus)
	require.NotNil(t, getHostResp.Host.MDM.PendingAction)
	require.Equal(t, string(fleet.PendingActionNone), *getHostResp.Host.MDM.PendingAction)

	// enroll a new host that will re-enroll as the same host for Windows MDM
	// (via the same hardware device ID).
	newHost := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)
	require.NotEqual(t, host.ID, newHost.ID)

	// now re-enroll in MDM for the new host but with the same hardware device ID
	newHostDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *newHost.OrbitNodeKey)
	newHostDevice.HardwareID = winMDMClient.HardwareID
	err = newHostDevice.Enroll()
	require.NoError(t, err)
	updated, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, newHost.ID, newHost.UUID, newHostDevice.DeviceID)
	require.NoError(t, err)
	// The MDM Enrollment should have linked the host UUID to the Windows enrollment so there should have been no update
	require.False(t, updated)
	err = s.ds.SetOrUpdateMDMData(ctx, newHost.ID, false, true, s.server.URL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// refresh the (old) host's status, it should not 500
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.DeviceStatus)
	require.Equal(t, string(fleet.DeviceStatusUnlocked), *getHostResp.Host.MDM.DeviceStatus)
	require.NotNil(t, getHostResp.Host.MDM.PendingAction)
	require.Equal(t, string(fleet.PendingActionNone), *getHostResp.Host.MDM.PendingAction)

	// attempting to wipe the old host entry should fail, as it is not reported
	// as enrolled in Fleet MDM anymore
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", host.ID), nil, http.StatusUnprocessableEntity, &wipeResp)

	// attempting to wipe the new host entry works
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", newHost.ID), nil, http.StatusOK, &wipeResp)
	require.Equal(t, fleet.PendingActionWipe, wipeResp.PendingAction)
	require.Equal(t, fleet.DeviceStatusUnlocked, wipeResp.DeviceStatus)
}

// TestWindowsMDMEnrollDoesNotReplaceAnotherHostsEnrollment covers fleetd enrollments that present the hardware ID of an
// existing enrollment they may not replace, because replacing it would delete that host's enrollment and its pending wipe.
func (s *integrationMDMTestSuite) TestWindowsMDMEnrollDoesNotReplaceAnotherHostsEnrollment() {
	t := s.T()
	ctx := t.Context()

	host, hostDevice := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	var wipeResp fleet.WipeHostResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", host.ID), nil, http.StatusOK, &wipeResp)
	require.Equal(t, fleet.PendingActionWipe, wipeResp.PendingAction)

	requireEnrollmentIntact := func(t *testing.T) {
		t.Helper()
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithHardwareID(ctx, hostDevice.HardwareID)
		require.NoError(t, err)
		require.Equal(t, hostDevice.DeviceID, enrollment.MDMDeviceID)
		require.Equal(t, host.UUID, enrollment.HostUUID)
	}

	t.Run("another fleetd host presenting the hardware ID is refused", func(t *testing.T) {
		otherHost := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)
		otherDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *otherHost.OrbitNodeKey)
		otherDevice.HardwareID = hostDevice.HardwareID
		require.ErrorContains(t, otherDevice.Enroll(), "SOAP fault")
		requireEnrollmentIntact(t)
	})

	t.Run("another fleetd host presenting the device ID is refused", func(t *testing.T) {
		// Management sessions load the newest enrollment holding the device ID, so a second one would take over the host.
		otherHost := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)
		otherDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *otherHost.OrbitNodeKey)
		otherDevice.DeviceID = hostDevice.DeviceID
		require.ErrorContains(t, otherDevice.Enroll(), "SOAP fault")
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, hostDevice.DeviceID)
		require.NoError(t, err)
		require.Equal(t, hostDevice.HardwareID, enrollment.MDMHardwareID)
		require.Equal(t, host.UUID, enrollment.HostUUID)
	})

	t.Run("a re-enrollment that fails provisioning leaves the enrollment in place", func(t *testing.T) {
		// fleetd only enrolls a host whose osquery reports MDM off.
		require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, host.ID, false, false, s.server.URL, false, fleet.WellKnownMDMFleet, "",
			fleet.PersonalEnrollmentTypeNone))
		badCSRDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *host.OrbitNodeKey,
			mdmtest.TestWindowsMDMClientWithMalformedCSR())
		badCSRDevice.HardwareID = hostDevice.HardwareID
		require.ErrorContains(t, badCSRDevice.Enroll(), "SOAP fault")
		requireEnrollmentIntact(t)
	})

	// The wipe is still pending and is delivered on the host's next management session.
	status, err := s.ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	require.True(t, status.IsPendingWipe())
	cmds, err := hostDevice.StartManagementSession()
	require.NoError(t, err)
	require.Contains(t, cmds, status.WipeMDMCommand.CommandUUID)
}

// TestWindowsMDMHostsSharingUUID covers a host whose hardware UUID another host's Windows MDM state belongs to: fleetd isn't asked to
// enroll it, its enrollment is refused, its osquery reporting the device's enrollment doesn't take the device over, and deleting it
// leaves the device's enrollment alone.
func (s *integrationMDMTestSuite) TestWindowsMDMHostsSharingUUID() {
	t := s.T()
	ctx := t.Context()

	owner, ownerDevice := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
	requireOwner := func(t *testing.T) {
		t.Helper()
		ownerID, err := s.ds.GetWindowsMDMUUIDOwner(ctx, owner.UUID)
		require.NoError(t, err)
		require.Equal(t, owner.ID, ownerID)
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, ownerDevice.DeviceID)
		require.NoError(t, err)
		require.Equal(t, owner.UUID, enrollment.HostUUID)
		require.Nil(t, enrollment.DeletedHostTeamID)
	}
	requireOwner(t)

	// Fleet rejects such a host at enrollment since 4.95, so it predates that or won a race.
	duplicate := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET uuid = ? WHERE id = ?`, owner.UUID, duplicate.ID)
		return err
	})
	duplicate.UUID = owner.UUID
	unrelated := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)

	notifications := func(h *fleet.Host) fleet.OrbitConfigNotifications {
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *h.OrbitNodeKey)),
			http.StatusOK, &resp)
		return resp.Notifications
	}
	require.True(t, notifications(unrelated).NeedsProgrammaticWindowsMDMEnrollment)
	require.False(t, notifications(duplicate).NeedsProgrammaticWindowsMDMEnrollment)

	duplicateDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *duplicate.OrbitNodeKey)
	require.ErrorContains(t, duplicateDevice.Enroll(), fmt.Sprintf("belongs to host %d", owner.ID))
	_, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, duplicateDevice.DeviceID)
	require.True(t, fleet.IsNotFound(err))
	requireOwner(t)

	// Nor is the duplicate asked to migrate, which would unenroll it from its current MDM before Fleet refuses it.
	setMigration := func(enabled bool) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{"mdm": {"windows_mdm_migration_enabled": %t}}`, enabled)),
			http.StatusOK, &appConfigResponse{})
	}
	setMigration(true)
	for _, h := range []*fleet.Host{unrelated, duplicate} {
		require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMSimpleMDM, "",
			fleet.PersonalEnrollmentTypeNone))
	}
	require.True(t, notifications(unrelated).NeedsMDMMigration)
	require.False(t, notifications(duplicate).NeedsMDMMigration)
	setMigration(false)

	s.simulateMDMWindowsQueries(t, duplicate, ownerDevice)
	requireOwner(t)
	profile, err := s.ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name: "uuid-owner-" + uuid.NewString(), SyncML: []byte("<Replace></Replace>"),
	}, nil)
	require.NoError(t, err)
	require.NoError(t, s.ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{{
		ProfileUUID: profile.ProfileUUID, ProfileName: profile.Name, HostUUID: owner.UUID, CommandUUID: uuid.NewString(),
		OperationType: fleet.MDMOperationTypeInstall, Status: new(fleet.MDMDeliveryVerified), Checksum: []byte("checksum"),
	}}))
	requireHostMDM := func(h *fleet.Host, connected bool, profiles int) {
		var resp getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK, &resp)
		require.Equal(t, new(connected), resp.Host.MDM.ConnectedToFleet, "host %d", h.ID)
		require.Len(t, ptr.ValOrZero(resp.Host.MDM.Profiles), profiles, "host %d", h.ID)
	}
	requireHostMDM(owner, true, 1)
	requireHostMDM(duplicate, false, 0)

	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", duplicate.ID), nil, http.StatusOK)
	requireOwner(t)
	requireHostMDM(owner, true, 1)
}

// TestWindowsMDMEntraEnrollmentBoundToEntraDevice covers Entra enrollments, which name their device only by a device-reported
// hardware ID: the Entra device ID signed into the access token decides whether an enrollment may replace the one holding that
// hardware ID, and nothing replaces a host's enrollment that is bound to no Entra device.
func (s *integrationMDMTestSuite) TestWindowsMDMEntraEnrollmentBoundToEntraDevice() {
	t := s.T()
	ctx := t.Context()

	tenantID := uuid.NewString()
	s.DoJSON("PATCH", "/api/latest/fleet/config",
		json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &appConfigResponse{})
	newEntraHost := func(hardwareID, entraDeviceID string) *mdmtest.TestWindowsMDMClient {
		d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, "user@example.com", mdmtest.TestWindowsMDMClientNotInOOBE(),
			mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
		if hardwareID != "" {
			d.HardwareID = hardwareID
		}
		d.EntraDeviceID = entraDeviceID
		return d
	}

	requireEnrollment := func(t *testing.T, hardwareID, mdmDeviceID, entraDeviceID string) {
		t.Helper()
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithHardwareID(ctx, hardwareID)
		require.NoError(t, err)
		require.Equal(t, mdmDeviceID, enrollment.MDMDeviceID)
		require.Equal(t, entraDeviceID, enrollment.EntraDeviceID)
	}

	victim := newEntraHost("", uuid.NewString())
	require.NoError(t, victim.Enroll())
	requireEnrollment(t, victim.HardwareID, victim.DeviceID, victim.EntraDeviceID)
	host := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)
	_, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, victim.DeviceID)
	require.NoError(t, err)

	t.Run("another host enrolling through Entra with the hardware ID is refused", func(t *testing.T) {
		require.ErrorContains(t, newEntraHost(victim.HardwareID, uuid.NewString()).Enroll(), "SOAP fault")
		requireEnrollment(t, victim.HardwareID, victim.DeviceID, victim.EntraDeviceID)
	})

	t.Run("a token without a deviceid claim cannot replace a bound enrollment", func(t *testing.T) {
		require.ErrorContains(t, newEntraHost(victim.HardwareID, "").Enroll(), "SOAP fault")
		requireEnrollment(t, victim.HardwareID, victim.DeviceID, victim.EntraDeviceID)

		// It still enrolls a hardware ID that no enrollment holds, unbound.
		unbound := newEntraHost("", "")
		require.NoError(t, unbound.Enroll())
		requireEnrollment(t, unbound.HardwareID, unbound.DeviceID, "")
	})

	t.Run("a fleetd enrollment of an Autopilot host is bound to its Autopilot Entra device ID", func(t *testing.T) {
		autopilotHost, fleetdDevice := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
		autopilotEntraDeviceID := uuid.NewString()
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_autopilot_devices (host_id, autopilot_device_id, entra_device_id, tenant_id)
				VALUES (?, ?, ?, ?)`, autopilotHost.ID, uuid.NewString(), autopilotEntraDeviceID, tenantID)
			return err
		})

		require.ErrorContains(t, newEntraHost(fleetdDevice.HardwareID, uuid.NewString()).Enroll(), "SOAP fault")
		requireEnrollment(t, fleetdDevice.HardwareID, fleetdDevice.DeviceID, "")

		sameDevice := newEntraHost(fleetdDevice.HardwareID, autopilotEntraDeviceID)
		require.NoError(t, sameDevice.Enroll())
		requireEnrollment(t, fleetdDevice.HardwareID, sameDevice.DeviceID, autopilotEntraDeviceID)
	})

	t.Run("a fleetd enrollment of a host without an Autopilot record is not replaced through Entra", func(t *testing.T) {
		fleetdHost, fleetdDevice := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
		var wipeResp fleet.WipeHostResponse
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", fleetdHost.ID), nil, http.StatusOK, &wipeResp)

		for _, entraDeviceID := range []string{uuid.NewString(), ""} {
			require.ErrorContains(t, newEntraHost(fleetdDevice.HardwareID, entraDeviceID).Enroll(), "SOAP fault")
			requireEnrollment(t, fleetdDevice.HardwareID, fleetdDevice.DeviceID, "")

			// Management sessions load the newest enrollment holding the device ID.
			sameDeviceID := newEntraHost("", entraDeviceID)
			sameDeviceID.DeviceID = fleetdDevice.DeviceID
			require.ErrorContains(t, sameDeviceID.Enroll(), "SOAP fault")
			enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, fleetdDevice.DeviceID)
			require.NoError(t, err)
			require.Equal(t, fleetdDevice.HardwareID, enrollment.MDMHardwareID)
		}
		status, err := s.ds.GetHostLockWipeStatus(ctx, fleetdHost)
		require.NoError(t, err)
		require.True(t, status.IsPendingWipe())

		// Deleting the host releases its hardware ID.
		s.DoJSON("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", fleetdHost.ID), nil, http.StatusOK, &deleteHostResponse{})
		reenrolled := newEntraHost(fleetdDevice.HardwareID, uuid.NewString())
		require.NoError(t, reenrolled.Enroll())
		requireEnrollment(t, fleetdDevice.HardwareID, reenrolled.DeviceID, reenrolled.EntraDeviceID)
	})

	t.Run("the same host re-enrolls through Entra", func(t *testing.T) {
		reenrolled := newEntraHost(victim.HardwareID, victim.EntraDeviceID)
		require.NoError(t, reenrolled.Enroll())
		requireEnrollment(t, victim.HardwareID, reenrolled.DeviceID, victim.EntraDeviceID)

		// a fleetd re-enrollment of its host keeps the Entra binding
		_, err := s.ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, reenrolled.DeviceID)
		require.NoError(t, err)
		// fleetd only enrolls a host whose osquery reports MDM off.
		require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, host.ID, false, false, s.server.URL, false, fleet.WellKnownMDMFleet, "",
			fleet.PersonalEnrollmentTypeNone))
		fleetdDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *host.OrbitNodeKey)
		fleetdDevice.HardwareID = victim.HardwareID
		require.NoError(t, fleetdDevice.Enroll())
		requireEnrollment(t, victim.HardwareID, fleetdDevice.DeviceID, victim.EntraDeviceID)

		require.ErrorContains(t, newEntraHost(victim.HardwareID, uuid.NewString()).Enroll(), "SOAP fault")
		requireEnrollment(t, victim.HardwareID, fleetdDevice.DeviceID, victim.EntraDeviceID)
	})
}

// TestWindowsMDMLinkByDeviceReportedIDAfterWipe covers an Entra enrollment reporting the serial or Autopilot device ID of a host whose
// wipe its device acknowledged, which forgets the host's agent: it links only when it is from the hardware the host was linked to.
func (s *integrationMDMTestSuite) TestWindowsMDMLinkByDeviceReportedIDAfterWipe() {
	t := s.T()
	ctx := t.Context()

	tenantID := uuid.NewString()
	s.DoJSON("PATCH", "/api/latest/fleet/config",
		json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &appConfigResponse{})
	entraEnroll := func(t *testing.T, hardwareID string) *mdmtest.TestWindowsMDMClient {
		d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, "user-"+uuid.NewString()+"@example.com",
			mdmtest.TestWindowsMDMClientNotInOOBE(), mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
		if hardwareID != "" {
			d.HardwareID = hardwareID
		}
		require.NoError(t, d.Enroll())
		return d
	}
	// linkedHostUUID runs a management session that answers the DevDetail serial Get with serial, and returns the host UUID the
	// enrollment is linked to after it.
	linkedHostUUID := func(t *testing.T, d *mdmtest.TestWindowsMDMClient, serial string) string {
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		msgID, err := d.GetCurrentMsgID()
		require.NoError(t, err)
		for _, c := range cmds {
			if c.Verb == fleet.CmdGet && c.Cmd.GetTargetURI() == devDetailSMBIOSSerialNumberURI {
				d.AppendResponse(fleet.SyncMLCmd{
					XMLName: xml.Name{Local: fleet.CmdResults}, MsgRef: &msgID, CmdRef: &c.Cmd.CmdID.Value, Cmd: new(fleet.CmdGet),
					Items: []fleet.CmdItem{{Source: new(devDetailSMBIOSSerialNumberURI), Data: &fleet.RawXmlData{Content: serial}}},
					CmdID: fleet.CmdID{Value: uuid.NewString()},
				})
			}
		}
		_, err = d.SendResponse()
		require.NoError(t, err)
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.DeviceID)
		require.NoError(t, err)
		return enrollment.HostUUID
	}

	for _, tc := range []struct {
		name          string
		sameDevice    bool
		byAutopilotID bool
		mdmTurnedOff  bool
	}{
		{name: "the wiped device links again by serial", sameDevice: true},
		{name: "the wiped device links again after turning MDM off", sameDevice: true, mdmTurnedOff: true},
		{name: "another device does not link by serial"},
		{name: "the wiped device links again by Autopilot device ID", sameDevice: true, byAutopilotID: true},
		{name: "another device does not link by Autopilot device ID", byAutopilotID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, device := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
			autopilotDeviceID := uuid.NewString()
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `INSERT INTO host_autopilot_devices (host_id, autopilot_device_id, entra_device_id, tenant_id)
					VALUES (?, ?, ?, ?)`, host.ID, autopilotDeviceID, uuid.NewString(), tenantID)
				return err
			})

			s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", host.ID), nil, http.StatusOK)
			status, err := s.ds.GetHostLockWipeStatus(ctx, host)
			require.NoError(t, err)
			_, err = device.StartManagementSession()
			require.NoError(t, err)
			msgID, err := device.GetCurrentMsgID()
			require.NoError(t, err)
			device.AppendResponse(fleet.SyncMLCmd{
				XMLName: xml.Name{Local: fleet.CmdStatus}, MsgRef: &msgID, CmdRef: &status.WipeMDMCommand.CommandUUID, Cmd: new(fleet.CmdExec),
				Data: new("200"), CmdID: fleet.CmdID{Value: uuid.NewString()},
			})
			_, err = device.SendResponse()
			require.NoError(t, err)
			// The wiped device enrolls again, without linking.
			reenrolled := entraEnroll(t, device.HardwareID)
			agentEnrolled, err := s.ds.HostAgentEnrolled(ctx, host.ID)
			require.NoError(t, err)
			require.False(t, agentEnrolled, "the acknowledged wipe forgets the host's agent")
			if tc.mdmTurnedOff {
				require.NoError(t, reenrolled.Unenroll())
				reenrolled = entraEnroll(t, device.HardwareID)
			}

			d := reenrolled
			if !tc.sameDevice {
				d = entraEnroll(t, "")
			}
			serial := host.HardwareSerial
			if tc.byAutopilotID {
				// The device sends its Autopilot device ID at enrollment, which the test client can't, so it's set directly.
				mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET ztd_registration_id = ? WHERE mdm_device_id = ?`,
						autopilotDeviceID, d.DeviceID)
					return err
				})
				serial = "OTHER-" + uuid.NewString()[:8]
			}
			if tc.sameDevice {
				assert.Equal(t, host.UUID, linkedHostUUID(t, d, serial))
			} else {
				assert.Empty(t, linkedHostUUID(t, d, serial))
			}
		})
	}
}

// TestWindowsMDMLinkAtFleetdEnrollment covers the link of an automatic enrollment made before fleetd is installed: fleetd's
// enrollment links it only through the EUA token in Fleet's fleetd install command, not by the serial or Autopilot device ID the
// device reported.
func (s *integrationMDMTestSuite) TestWindowsMDMLinkAtFleetdEnrollment() {
	t := s.T()
	ctx := t.Context()

	globalSecret := uuid.NewString()
	s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
		Spec: &fleet.EnrollSecretSpec{Secrets: []*fleet.EnrollSecret{{Secret: globalSecret}}},
	}, http.StatusOK, &applyEnrollSecretSpecResponse{})
	tenantID := uuid.NewString()
	s.DoJSON("PATCH", "/api/latest/fleet/config",
		json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &appConfigResponse{})
	teamSecret := uuid.NewString()
	tm, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name(), Secrets: []*fleet.EnrollSecret{{Secret: teamSecret}}})
	require.NoError(t, err)
	require.NoError(t, s.ds.SetWindowsEnrollmentDefaultFleet(ctx, &tm.ID))
	t.Cleanup(func() { require.NoError(t, s.ds.SetWindowsEnrollmentDefaultFleet(context.Background(), nil)) })

	// enroll makes an Entra enrollment, acks its first session and answers the DevDetail serial Get with serial, and returns the
	// EUA token from the fleetd install command Fleet sent it.
	euaTokenRe := regexp.MustCompile(`EUA_TOKEN="([^"]*)"`)
	enroll := func(t *testing.T, serial string) (*mdmtest.TestWindowsMDMClient, string) {
		d := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, "link-"+uuid.NewString()+"@example.com",
			mdmtest.TestWindowsMDMClientNotInOOBE(),
			mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
		require.NoError(t, d.Enroll())

		var euaToken string
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		for len(cmds) > 0 {
			msgID, err := d.GetCurrentMsgID()
			require.NoError(t, err)
			pending := false
			for _, c := range cmds {
				if c.Verb == fleet.CmdStatus {
					continue
				}
				pending = true
				if c.Verb == fleet.CmdExec && c.Cmd.GetTargetURI() == syncml.FleetdWindowsInstallerGUID {
					if m := euaTokenRe.FindStringSubmatch(c.Cmd.Items[0].Data.Content); m != nil {
						euaToken = m[1]
					}
				}
				d.AppendResponse(fleet.SyncMLCmd{
					XMLName: xml.Name{Local: fleet.CmdStatus}, MsgRef: &msgID, CmdRef: &c.Cmd.CmdID.Value, Cmd: new(c.Verb),
					Data: new("200"), CmdID: fleet.CmdID{Value: uuid.NewString()},
				})
				if c.Verb == fleet.CmdGet && c.Cmd.GetTargetURI() == devDetailSMBIOSSerialNumberURI {
					d.AppendResponse(fleet.SyncMLCmd{
						XMLName: xml.Name{Local: fleet.CmdResults}, MsgRef: &msgID, CmdRef: &c.Cmd.CmdID.Value, Cmd: new(fleet.CmdGet),
						Items: []fleet.CmdItem{{Source: new(devDetailSMBIOSSerialNumberURI), Data: &fleet.RawXmlData{Content: serial}}},
						CmdID: fleet.CmdID{Value: uuid.NewString()},
					})
				}
			}
			if !pending {
				break
			}
			cmds, err = d.SendResponse()
			require.NoError(t, err)
		}
		require.NotEmpty(t, euaToken, "the fleetd install command carries an EUA token")
		return d, euaToken
	}
	enrollFleetd := func(t *testing.T, req fleet.EnrollOrbitRequest) *fleet.Host {
		var resp enrollOrbitResponse
		s.DoJSON("POST", "/api/fleet/orbit/enroll", req, http.StatusOK, &resp)
		host, err := s.ds.LoadHostByOrbitNodeKey(ctx, resp.OrbitNodeKey)
		require.NoError(t, err)
		return host
	}
	linkedHostUUID := func(t *testing.T, d *mdmtest.TestWindowsMDMClient) string {
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.DeviceID)
		require.NoError(t, err)
		return enrollment.HostUUID
	}

	// requireEndUserAuth turns on end user authentication for hosts that enroll with the global secret.
	requireEndUserAuth := func(t *testing.T) {
		setEndUserAuth := func(ctx context.Context, on bool) {
			appConfig, err := s.ds.AppConfig(ctx)
			require.NoError(t, err)
			appConfig.MDM.MacOSSetup.EnableEndUserAuthentication = on
			require.NoError(t, s.ds.SaveAppConfig(ctx, appConfig))
		}
		setEndUserAuth(t.Context(), true)
		t.Cleanup(func() { setEndUserAuth(context.Background(), false) })
	}

	for _, tc := range []struct {
		serial      string
		endUserAuth bool
	}{
		{"LINK-" + uuid.NewString()[:8], false},
		{"Default string", false},
		{"LINK-" + uuid.NewString()[:8], true},
	} {
		name := "fleetd from the install command links the enrollment and gets the default fleet, serial " + tc.serial
		if tc.endUserAuth {
			name += " with end user authentication required"
		}
		t.Run(name, func(t *testing.T) {
			if tc.endUserAuth {
				requireEndUserAuth(t)
			}
			d, euaToken := enroll(t, tc.serial)
			host := enrollFleetd(t, fleet.EnrollOrbitRequest{
				EnrollSecret: globalSecret, HardwareUUID: uuid.NewString(), HardwareSerial: tc.serial, Platform: "windows", EUAToken: euaToken,
			})

			require.Equal(t, host.UUID, linkedHostUUID(t, d))
			require.NotNil(t, host.TeamID, "the default fleet applies before fleetd fetches its config")
			require.Equal(t, tm.ID, *host.TeamID)
		})
	}

	t.Run("fleetd without the install command's token does not link by serial", func(t *testing.T) {
		// The host's fleet has a Windows profile with a secret, so it would go to whichever enrollment is linked to the host.
		hostSecret := uuid.NewString()
		hostTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name(), Secrets: []*fleet.EnrollSecret{{Secret: hostSecret}}})
		require.NoError(t, err)
		secretValue := uuid.NewString()
		s.DoJSON("PUT", "/api/latest/fleet/spec/secret_variables", fleet.CreateSecretVariablesRequest{
			SecretVariables: []fleet.SecretVariable{{Name: "FLEET_SECRET_LINK_AT_FLEETD_ENROLLMENT", Value: secretValue}},
		}, http.StatusOK, &fleet.CreateSecretVariablesResponse{})
		profile := `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Browser/HomePages</LocURI></Target>` +
			`<Meta><Format xmlns="syncml:metinf">chr</Format></Meta><Data>$FLEET_SECRET_LINK_AT_FLEETD_ENROLLMENT</Data></Item></Replace>`
		s.Do("POST", "/api/latest/fleet/configuration_profiles/batch", batchModifyMDMConfigProfilesRequest{
			ConfigurationProfiles: []fleet.BatchModifyMDMConfigProfilePayload{{DisplayName: t.Name(), Profile: []byte(profile)}},
		}, http.StatusNoContent, "fleet_id", fmt.Sprint(hostTeam.ID))

		serial := "LINK-" + uuid.NewString()[:8]
		d, _ := enroll(t, serial)
		host := enrollFleetd(t, fleet.EnrollOrbitRequest{
			EnrollSecret: hostSecret, HardwareUUID: uuid.NewString(), HardwareSerial: serial, Platform: "windows",
		})
		// Another MDM manages the host, as its osquery would report.
		require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://manage.microsoft.com", false,
			fleet.WellKnownMDMIntune, "", fleet.PersonalEnrollmentTypeNone))
		s.awaitTriggerProfileSchedule(t)

		assert.Empty(t, linkedHostUUID(t, d))
		emails, err := s.ds.GetHostEmails(ctx, host.UUID, fleet.DeviceMappingMDMIdpAccounts)
		require.NoError(t, err)
		assert.Empty(t, emails)
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		for _, c := range cmds {
			for _, item := range c.Cmd.Items {
				assert.False(t, item.Data != nil && strings.Contains(item.Data.Content, secretValue), "the host's profile reached the enrollment")
			}
			for _, sub := range c.Cmd.ReplaceCommands {
				for _, item := range sub.Items {
					assert.False(t, item.Data != nil && strings.Contains(item.Data.Content, secretValue), "the host's profile reached the enrollment")
				}
			}
		}
	})

	for _, endUserAuth := range []bool{false, true} {
		name := "fleetd enrolling as a host an agent already enrolled as does not link the token's enrollment"
		if endUserAuth {
			name += " with end user authentication required"
		}
		t.Run(name, func(t *testing.T) {
			existing := enrollFleetd(t, fleet.EnrollOrbitRequest{
				EnrollSecret: teamSecret, HardwareUUID: uuid.NewString(), HardwareSerial: "LINK-" + uuid.NewString()[:8], Platform: "windows",
			})
			if endUserAuth {
				requireEndUserAuth(t)
			}
			serial := "LINK-" + uuid.NewString()[:8]
			d, euaToken := enroll(t, serial)
			host := enrollFleetd(t, fleet.EnrollOrbitRequest{
				EnrollSecret: globalSecret, HardwareUUID: existing.UUID, HardwareSerial: serial, Platform: "windows", EUAToken: euaToken,
			})
			require.Equal(t, existing.ID, host.ID)

			require.Empty(t, linkedHostUUID(t, d))
		})
	}

	for _, withToken := range []bool{true, false} {
		name := "fleetd from the install command links the enrollment to its pending Autopilot host"
		if !withToken {
			name = "fleetd without the install command's token does not link by Autopilot device ID"
		}
		t.Run(name, func(t *testing.T) {
			serial := "LINK-" + uuid.NewString()[:8]
			autopilotDeviceID := uuid.NewString()
			require.NoError(t, s.ds.IngestWindowsAutopilotDevices(ctx, []*fleet.HostAutopilotDevice{{
				AutopilotDeviceID: autopilotDeviceID, EntraDeviceID: uuid.NewString(), HardwareSerial: serial, TenantID: tenantID,
			}}))
			d, euaToken := enroll(t, "")
			// The device sends its Autopilot device ID at enrollment, which the test client can't, so it's set directly.
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET ztd_registration_id = ? WHERE mdm_device_id = ?`,
					autopilotDeviceID, d.DeviceID)
				return err
			})
			req := fleet.EnrollOrbitRequest{
				EnrollSecret: teamSecret, HardwareUUID: uuid.NewString(), HardwareSerial: serial, Platform: "windows",
				AutopilotDeviceID: autopilotDeviceID,
			}
			if withToken {
				req.EUAToken = euaToken
			}
			host := enrollFleetd(t, req)
			pendingHostID, err := s.ds.HostIDByAutopilotDeviceID(ctx, autopilotDeviceID)
			require.NoError(t, err)
			require.Equal(t, pendingHostID, host.ID, "fleetd enrolls as the pending Autopilot host")

			if withToken {
				require.Equal(t, host.UUID, linkedHostUUID(t, d))
			} else {
				require.Empty(t, linkedHostUUID(t, d))
			}
		})
	}
}

func (s *integrationMDMTestSuite) TestWindowsRekeyFlow() {
	t := s.T()
	ctx := t.Context()

	host, mdmHost := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)

	// Now we remove the credentials_hash and ack to simulate an existing enrollment to force rekeying
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "UPDATE mdm_windows_enrollments SET credentials_hash = NULL, credentials_acknowledged = FALSE WHERE mdm_device_id = ?", mdmHost.DeviceID)
		return err
	})

	_, err := mdmHost.StartManagementSession()
	require.NoError(t, err)

	var updatedValues struct {
		CredentialsHash         *[]byte `db:"credentials_hash"`
		CredentialsAcknowledged bool    `db:"credentials_acknowledged"`
	}
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		err := sqlx.GetContext(ctx, q, &updatedValues, "SELECT credentials_hash, credentials_acknowledged FROM mdm_windows_enrollments WHERE mdm_device_id = ?", mdmHost.DeviceID)
		return err
	})

	require.NotNil(t, updatedValues.CredentialsHash)
	require.True(t, updatedValues.CredentialsAcknowledged)

	// A legacy enrollment whose host was last seen more than 180 days ago is not rekeyed.
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, "UPDATE mdm_windows_enrollments SET credentials_hash = NULL, credentials_acknowledged = FALSE WHERE mdm_device_id = ?",
			mdmHost.DeviceID); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, "INSERT INTO host_seen_times (host_id, seen_time) VALUES (?, ?) ON DUPLICATE KEY UPDATE seen_time = VALUES(seen_time)",
			host.ID, time.Now().Add(-181*24*time.Hour))
		return err
	})
	_, err = mdmHost.StartManagementSession()
	require.Error(t, err)
	enrolled, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, mdmHost.DeviceID)
	require.NoError(t, err)
	require.Nil(t, enrolled.CredentialsHash)
}

// TestWindowsESPHostRowsSharingUUID drives an Autopilot ESP for a device whose hardware UUID is on two hosts rows in different
// fleets, and checks that the profile reconciler and the ESP release check both read the fleet of the row that linked the
// enrollment, which owns the UUID's Windows MDM state. Fleet A has a setup-experience installer and no profiles, so a release check
// reading fleet A waits for setup results (none are written here); fleet B has a profile and no setup software, so a release check
// reading fleet B releases.
func (s *integrationMDMTestSuite) TestWindowsESPHostRowsSharingUUID() {
	t := s.T()
	ctx := t.Context()

	require.NoError(t, s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: t.Name()}}))
	tenantID := uuid.New().String()
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`),
		http.StatusOK, &appConfigResponse{})
	const profileLocURI = "./Device/Vendor/MSFT/Policy/Config/Experience/AllowManualMDMUnenrollment"

	newRow := func(t *testing.T, name, hwUUID, osqueryID, serial string, teamID uint) *fleet.Host {
		h, err := s.ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Minute),
			OsqueryHostID:   new(osqueryID),
			NodeKey:         new(name + "-nk"),
			UUID:            hwUUID,
			Hostname:        name + ".local",
			ComputerName:    name,
			HardwareSerial:  serial,
			Platform:        "windows",
		})
		require.NoError(t, err)
		orbitKey := setOrbitEnrollment(t, h, s.ds)
		h.OrbitNodeKey = &orbitKey
		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{TeamID: &teamID, HostIDs: []uint{h.ID}},
			http.StatusOK, &addHostsToTeamResponse{})
		return h
	}

	for i, tc := range []struct {
		name       string
		olderIsUID bool // which row has osquery_host_id equal to the hardware UUID, as fleetd's default host identifier sets it
	}{
		{"older row has the fleetd host identifier", true},
		{"newer row has the fleetd host identifier", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hwUUID := strings.ToUpper(uuid.NewString())
			serial := "SER-" + strings.ToUpper(uuid.NewString()[:8])

			teamA, err := s.ds.NewTeam(ctx, &fleet.Team{Name: fmt.Sprintf("%s-A-%d", t.Name(), i)})
			require.NoError(t, err)
			teamB, err := s.ds.NewTeam(ctx, &fleet.Team{Name: fmt.Sprintf("%s-B-%d", t.Name(), i)})
			require.NoError(t, err)

			tfr, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
			require.NoError(t, err)
			installerID, _, err := s.ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
				TeamID: &teamA.ID, UserID: s.users["admin1@example.com"].ID,
				InstallScript: "echo install", InstallerFile: tfr, StorageID: uuid.NewString(),
				Filename: fmt.Sprintf("esp-rows-%d.msi", i), Title: fmt.Sprintf("esp-rows-%d", i), Version: "1.0",
				Source: "programs", Platform: "windows", ValidatedLabels: &fleet.LabelIdentsWithScope{},
			})
			require.NoError(t, err)
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE software_installers SET install_during_setup = 1 WHERE id = ?`, installerID)
				return err
			})
			s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
				{Name: fmt.Sprintf("esp-rows-B-%d", i), Contents: syncml.ForTestWithData([]syncml.TestCommand{
					{Verb: fleet.CmdReplace, LocURI: profileLocURI, Data: "0"},
				})},
			}}, http.StatusNoContent, "fleet_id", fmt.Sprint(teamB.ID))

			olderOsq, newerOsq := hwUUID, "instance-"+uuid.NewString()
			if !tc.olderIsUID {
				olderOsq, newerOsq = newerOsq, olderOsq
			}
			older := newRow(t, fmt.Sprintf("esp-rows-older-%d", i), hwUUID, olderOsq, serial, teamA.ID)
			require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, older.ID, false, true, s.server.URL, false, fleet.WellKnownMDMFleet, "",
				fleet.PersonalEnrollmentTypeNone))

			d := s.enrollWindowsHostInMDMViaAutopilot(s.server.URL, fmt.Sprintf("esp-rows-%d@example.com", i), tenantID)
			cmds, err := d.StartManagementSession()
			require.NoError(t, err)
			ackWindowsCmds(t, d, cmds)

			// fleetd comes up during the ESP as a newer row with the same hardware UUID and links the enrollment.
			newer := newRow(t, fmt.Sprintf("esp-rows-newer-%d", i), hwUUID, newerOsq, serial, teamB.ID)
			require.NoError(t, s.ds.SetOrUpdateHostOrbitInfo(ctx, newer.ID, "1.23", sql.NullString{}, sql.NullBool{}))
			linkWindowsHostToMDMEnrollment(t, s.ds, s.server.URL, newer, d)
			require.Less(t, older.ID, newer.ID)

			var gotProfileB, released bool
			for range 4 {
				cmds, err := d.StartManagementSession()
				require.NoError(t, err)
				gotProfileB = gotProfileB || findWindowsCmdForURI(cmds, fleet.CmdReplace, profileLocURI) != nil
				released = released || findWindowsUserReleaseCmd(cmds) != nil
				ackWindowsCmds(t, d, cmds)
			}

			// The newer row linked the enrollment, whichever row has the fleetd host identifier.
			assert.True(t, gotProfileB, "the profile reconciler should use the row that owns the UUID")
			assert.True(t, released, "the ESP release check should use the same row as the profile reconciler")
		})
	}
}

// An unlinked Windows enrollment has an empty host_uuid, so a host that reported a blank hardware UUID must not match it.
func (s *integrationMDMTestSuite) TestWindowsEmptyHostUUIDDoesNotMatchUnlinkedEnrollment() {
	t := s.T()
	ctx := t.Context()

	emptyUUIDHost, err := s.ds.NewHost(ctx, &fleet.Host{
		Hostname:      "empty-uuid-" + uuid.NewString(),
		OsqueryHostID: new(uuid.NewString()),
		NodeKey:       new(uuid.NewString()),
		Platform:      "windows",
	})
	require.NoError(t, err)
	require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, emptyUUIDHost.ID, false, true, s.server.URL, false, fleet.WellKnownMDMFleet, "",
		fleet.PersonalEnrollmentTypeNone))
	unlinkedDevice := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:    uuid.NewString(),
		MDMHardwareID:  uuid.NewString(),
		MDMDeviceState: microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:  "CIMClient_Windows",
		MDMEnrollType:  "ProgrammaticEnrollment",
	}
	require.NoError(t, s.ds.MDMWindowsInsertEnrolledDevice(ctx, unlinkedDevice))

	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", emptyUUIDHost.ID), nil, http.StatusUnprocessableEntity)
	wipeCmd := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`<Exec><CmdID>%s</CmdID><Item><Target>
		<LocURI>./Device/Vendor/MSFT/RemoteWipe/doWipeProtected</LocURI></Target><Data>1</Data></Item></Exec>`, uuid.NewString())))
	for _, hostUUID := range []string{"", "   "} {
		s.Do("POST", "/api/latest/fleet/commands/run", runMDMCommandRequest{Command: wipeCmd, HostUUIDs: []string{hostUUID}},
			http.StatusUnprocessableEntity)
	}

	// Queued for the enrollment, as a management session does before the enrollment is linked.
	unlinkedEnrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, unlinkedDevice.MDMDeviceID)
	require.NoError(t, err)
	deviceCmd := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte(`<Get><CmdID>1</CmdID><Item><Target><LocURI>./DevDetail/SwV</LocURI></Target></Item></Get>`),
		TargetLocURI: "./DevDetail/SwV",
	}
	require.NoError(t, s.ds.MDMWindowsInsertCommandsForEnrollment(ctx, unlinkedEnrollment.ID, []*fleet.MDMWindowsCommand{deviceCmd}))
	var listResp listMDMCommandsResponse
	s.DoJSON("GET", "/api/latest/fleet/commands", nil, http.StatusOK, &listResp, "host_identifier", emptyUUIDHost.Hostname)
	assert.Empty(t, listResp.Results)
	var resultsResp getMDMCommandResultsResponse
	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &resultsResp, "command_uuid", deviceCmd.CommandUUID)
	assert.Empty(t, resultsResp.Results)
}

func (s *integrationMDMTestSuite) TestWindowsMDMDeviceIDMatchingAnotherHostUUID() {
	t := s.T()
	ctx := t.Context()

	victim, victimDevice := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
	// The enrolling client chooses its DeviceID, so another enrollment can carry the victim's host UUID as its device ID.
	otherHost := createOrbitEnrolledHost(t, "windows", uuid.NewString(), s.ds)
	otherDevice := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, *otherHost.OrbitNodeKey)
	otherDevice.DeviceID = victim.UUID
	require.NoError(t, otherDevice.Enroll())

	customCmdUUID := uuid.NewString()
	customCmd := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(
		`<Exec><CmdID>%s</CmdID><Item><Target><LocURI>./Device/Vendor/MSFT/Reboot/RebootNow</LocURI></Target></Item></Exec>`,
		customCmdUUID)))
	s.Do("POST", "/api/latest/fleet/commands/run", runMDMCommandRequest{Command: customCmd, HostUUIDs: []string{victim.UUID}},
		http.StatusOK)
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", victim.ID), nil, http.StatusOK)
	wipeStatus, err := s.ds.GetHostLockWipeStatus(ctx, victim)
	require.NoError(t, err)
	require.NotNil(t, wipeStatus.WipeMDMCommand)

	victimCmds, err := victimDevice.StartManagementSession()
	require.NoError(t, err)
	otherCmds, err := otherDevice.StartManagementSession()
	require.NoError(t, err)
	for _, cmdUUID := range []string{customCmdUUID, wipeStatus.WipeMDMCommand.CommandUUID} {
		assert.Contains(t, victimCmds, cmdUUID)
		assert.NotContains(t, otherCmds, cmdUUID)
	}
}
