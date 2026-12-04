package service

// Android host tests for the core (no-license) suite.
//
// Belongs here: Android-specific host behaviour visible without a license — UUID
// propagation, label membership, and storage reported through the API.
//
// Does not belong here: Android MDM enrollment and app management, which belong to
// the MDM suite and its own files.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationTestSuite) TestAndroidHostUUIDPropagation() {
	t := s.T()
	ctx := context.Background()

	// Create an Android host with a specific UUID
	const expectedUUID = "TEST-UUID-12345-ANDROID"
	host := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       "test-android-uuid",
			ComputerName:   "AndroidTestDevice",
			Platform:       "android",
			OSVersion:      "Android 15",
			Build:          "test-build-uuid",
			Memory:         2048,
			TeamID:         nil,
			HardwareSerial: "test-serial-uuid",
			HardwareModel:  "Pixel 8",
			HardwareVendor: "Google",
			UUID:           expectedUUID, // Set the UUID explicitly
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""),
			EnterpriseSpecificID: new(expectedUUID),
			AppliedPolicyID:      new("1"),
			LastPolicySyncTime:   new(time.Now()),
		},
	}
	host.SetNodeKey(expectedUUID)

	// Create Android host
	androidHost, err := s.ds.NewAndroidHost(ctx, host, false)
	require.NoError(t, err)
	require.NotZero(t, androidHost.Host.ID)

	// Test 1: Get the host, verify UUID is present
	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", androidHost.Host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host)
	require.Equal(t, expectedUUID, getHostResp.Host.UUID, "UUID should be returned in API response")
	require.Equal(t, "AndroidTestDevice", getHostResp.Host.ComputerName)

	// Test 2: Update the host, verify UUID is preserved
	updatedHost := androidHost
	updatedHost.Host.Hostname = "updated-android-hostname"
	updatedHost.Host.ComputerName = "UpdatedAndroidDevice"
	updatedHost.Host.OSVersion = "Android 16"
	updatedHost.Host.UUID = expectedUUID

	err = s.ds.UpdateAndroidHost(ctx, updatedHost, false, false)
	require.NoError(t, err)

	// Get the host again, verify UUID is still present
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", androidHost.Host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host)
	require.Equal(t, expectedUUID, getHostResp.Host.UUID, "UUID should be preserved after host update")
	require.Equal(t, "UpdatedAndroidDevice", getHostResp.Host.ComputerName)

	// Test 3: List hosts, verify Android host UUID is included
	var listHostsResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsResp)

	// Find our Android host in the list
	var foundHost *fleet.HostResponse
	for _, h := range listHostsResp.Hosts {
		if h.ID == androidHost.Host.ID {
			foundHost = &h
			break
		}
	}
	require.NotNil(t, foundHost, "Android host should be in list response")
	require.Equal(t, expectedUUID, foundHost.UUID, "UUID should be present in list hosts response")

	// Test 4: AndroidHostLite returns UUID
	androidHostLite, err := s.ds.AndroidHostLite(ctx, expectedUUID)
	require.NoError(t, err)
	require.Equal(t, expectedUUID, androidHostLite.Host.UUID, "AndroidHostLite should return UUID")
}

func (s *integrationTestSuite) TestListAndroidHostsInLabel() {
	t := s.T()
	ctx := context.Background()

	hostIDs := createAndroidHosts(t, s.ds, 3, nil)
	notAndroidHost := createOrbitEnrolledHost(t, "darwin", "-4", s.ds)

	// list labels, has the built-in ones, capture All and Android
	var listResp fleet.ListLabelsResponse
	s.DoJSON("GET", "/api/latest/fleet/labels", nil, http.StatusOK, &listResp)
	var allLblID, androidLblID uint
	for _, lbl := range listResp.Labels {
		switch lbl.Name {
		case fleet.BuiltinLabelNameAllHosts:
			allLblID = lbl.ID
		case fleet.BuiltinLabelNameAndroid:
			androidLblID = lbl.ID
		}
	}
	require.NotZero(t, allLblID)
	require.NotZero(t, androidLblID)

	err := s.ds.AddLabelsToHost(ctx, notAndroidHost.ID, []uint{allLblID})
	require.NoError(t, err)

	pluckHostIDs := func(hosts []fleet.HostResponse) []uint {
		ids := make([]uint, 0, len(hosts))
		for _, h := range hosts {
			ids = append(ids, h.ID)
		}
		return ids
	}

	// list hosts in all hosts
	var listHostsResp listHostsResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/labels/%d/hosts", allLblID), nil, http.StatusOK, &listHostsResp)
	require.Len(t, listHostsResp.Hosts, len(hostIDs)+1)
	wantIDs := append([]uint{notAndroidHost.ID}, hostIDs...)
	require.ElementsMatch(t, wantIDs, pluckHostIDs(listHostsResp.Hosts))

	// count hosts in label
	var countResp countHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "label_id", fmt.Sprint(allLblID))
	require.Equal(t, len(hostIDs)+1, countResp.Count)

	// list android hosts
	listHostsResp = listHostsResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/labels/%d/hosts", androidLblID), nil, http.StatusOK, &listHostsResp)
	require.Len(t, listHostsResp.Hosts, len(hostIDs))
	require.ElementsMatch(t, hostIDs, pluckHostIDs(listHostsResp.Hosts))

	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "label_id", fmt.Sprint(androidLblID))
	require.Equal(t, len(hostIDs), countResp.Count)
}

func (s *integrationTestSuite) TestAndroidHostStorageInAPI() {
	t := s.T()
	ctx := context.Background()

	// Android host with storage data
	hostID := createAndroidHostWithStorage(t, s.ds, nil)

	// individual host endpoint
	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hostID), nil, http.StatusOK, &hostResp)

	require.NotNil(t, hostResp.Host)
	require.Equal(t, "android", hostResp.Host.Platform)

	// storage data is present in API response
	assert.Equal(t, 128.0, hostResp.Host.GigsTotalDiskSpace, "API should return total disk space")
	assert.Equal(t, 35.0, hostResp.Host.GigsDiskSpaceAvailable, "API should return available disk space")
	assert.InDelta(t, 27.34, hostResp.Host.PercentDiskSpaceAvailable, 0.1, "API should return disk space percentage")

	// list endpoint includes storage data
	var listResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp)

	var androidHost *fleet.HostResponse
	for _, host := range listResp.Hosts {
		if host.ID == hostID {
			androidHost = &host
			break
		}
	}

	require.NotNil(t, androidHost, "Android host should be in hosts list")
	require.Equal(t, "android", androidHost.Platform)

	// storage data in list endpoint
	assert.Equal(t, 128.0, androidHost.GigsTotalDiskSpace, "Host list should include total disk space")
	assert.Equal(t, 35.0, androidHost.GigsDiskSpaceAvailable, "Host list should include available disk space")
	assert.InDelta(t, 27.34, androidHost.PercentDiskSpaceAvailable, 0.1, "Host list should include disk space percentage")

	// clean up
	err := s.ds.DeleteHost(ctx, hostID)
	require.NoError(t, err)
}

func createAndroidHosts(t *testing.T, ds *mysql.Datastore, count int, teamID *uint) []uint {
	ids := make([]uint, 0, count)
	for i := range count {
		host := &fleet.AndroidHost{
			Host: &fleet.Host{
				Hostname:       fmt.Sprintf("hostname%d", i),
				ComputerName:   fmt.Sprintf("computer_name%d", i),
				Platform:       "android",
				OSVersion:      "Android 14",
				Build:          fmt.Sprintf("build%d", i),
				Memory:         1024,
				TeamID:         teamID,
				HardwareSerial: uuid.NewString(),
			},
			Device: &android.Device{
				DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""), // Remove dashes to fit in VARCHAR(37)
				EnterpriseSpecificID: new(uuid.NewString()),
				AppliedPolicyID:      new("1"),
				LastPolicySyncTime:   new(time.Now().Add(-time.Hour)), // 1 hour ago
			},
		}
		host.SetNodeKey(*host.Device.EnterpriseSpecificID)
		ahost, err := ds.NewAndroidHost(context.Background(), host, false)
		require.NoError(t, err)
		ids = append(ids, ahost.Host.ID)
	}
	return ids
}

func createAndroidHostWithStorage(t *testing.T, ds *mysql.Datastore, teamID *uint) uint {
	return createAndroidHostForTest(t, ds, teamID, false)
}

func (s *integrationTestSuite) TestAndroidAgentVitals() {
	t := s.T()

	androidHost := createOrbitEnrolledHost(t, "android", "-roaming", s.ds)
	otherAndroidHost := createOrbitEnrolledHost(t, "android", "-not-reporting", s.ds)
	macHost := createOrbitEnrolledHost(t, "darwin", "-mac", s.ds)

	putVitals := func(orbitNodeKey string, body any, wantStatus int) {
		resp := s.DoRawWithHeaders("PUT", "/api/fleetd/vitals", jsonMustMarshal(t, body), wantStatus, map[string]string{
			"Authorization": "Node key " + orbitNodeKey,
		})
		require.NoError(t, resp.Body.Close())
	}
	getHost := func(hostID uint) *fleet.HostDetailResponse {
		var hostResp getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hostID), nil, http.StatusOK, &hostResp)
		require.NotNil(t, hostResp.Host)
		return hostResp.Host
	}

	t.Run("no value before the agent reports", func(t *testing.T) {
		host := getHost(androidHost.ID)
		require.Nil(t, host.IsRoaming)
		require.Nil(t, host.HostAndroidAgentVitals.ReportedAt)

		rawResp := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", androidHost.ID), nil, http.StatusOK)
		var raw map[string]map[string]any
		require.NoError(t, json.NewDecoder(rawResp.Body).Decode(&raw))
		require.NoError(t, rawResp.Body.Close())
		require.NotContains(t, raw["host"], "is_roaming", "roaming is omitted until reported")
		require.NotContains(t, raw["host"], "agent_vitals_reported_at")
	})

	t.Run("agent reports roaming", func(t *testing.T) {
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"is_roaming": true}, http.StatusOK)
		host := getHost(androidHost.ID)
		require.NotNil(t, host.IsRoaming)
		require.True(t, *host.IsRoaming)
		require.NotNil(t, host.HostAndroidAgentVitals.ReportedAt)

		var identifierResp getHostResponse
		s.DoJSON("GET", "/api/latest/fleet/hosts/"+androidHost.UUID, nil, http.StatusOK, &identifierResp)
		require.NotNil(t, identifierResp.Host.IsRoaming)
		require.True(t, *identifierResp.Host.IsRoaming)

		deviceToken := "android-roaming-device-token"
		require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), androidHost.ID, deviceToken))
		deviceRes := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+deviceToken, nil, http.StatusOK)
		var deviceResp getDeviceHostResponse
		require.NoError(t, json.NewDecoder(deviceRes.Body).Decode(&deviceResp))
		require.NoError(t, deviceRes.Body.Close())
		require.NotNil(t, deviceResp.Host.IsRoaming)
		require.True(t, *deviceResp.Host.IsRoaming)
	})

	t.Run("agent reports not roaming", func(t *testing.T) {
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"is_roaming": false}, http.StatusOK)
		host := getHost(androidHost.ID)
		require.NotNil(t, host.IsRoaming)
		require.False(t, *host.IsRoaming)

		require.Nil(t, getHost(otherAndroidHost.ID).IsRoaming, "another host's report doesn't leak")

		rawResp := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", androidHost.ID), nil, http.StatusOK)
		var raw map[string]map[string]any
		require.NoError(t, json.NewDecoder(rawResp.Body).Decode(&raw))
		require.NoError(t, rawResp.Body.Close())
		require.Equal(t, false, raw["host"]["is_roaming"], "false is returned, not omitted")
	})

	t.Run("roaming is shown for personally-owned hosts", func(t *testing.T) {
		personalHost := createOrbitEnrolledHost(t, "android", "-personal", s.ds)
		require.NoError(t, s.ds.SetOrUpdateMDMData(t.Context(), personalHost.ID, false, true, "https://fleetdm.com", false,
			fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeWorkProfile))
		putVitals(*personalHost.OrbitNodeKey, map[string]any{"is_roaming": true}, http.StatusOK)

		host := getHost(personalHost.ID)
		require.Equal(t, new(true), host.IsRoaming)
		require.NotNil(t, host.HostAndroidAgentVitals.ReportedAt)
	})

	t.Run("carrier is shown for personally-owned hosts", func(t *testing.T) {
		personalHost := createOrbitEnrolledHost(t, "android", "-personal-carrier", s.ds)
		require.NoError(t, s.ds.SetOrUpdateMDMData(t.Context(), personalHost.ID, false, true, "https://fleetdm.com", false,
			fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeWorkProfile))
		require.NoError(t, s.ds.SetOrUpdateHostMDMAndroidDeviceVitals(t.Context(), personalHost.UUID, fleet.MDMAndroidDeviceVitals{
			IMEI: new("A1000031212"),
			MEID: new("A00000292788E1"),
			TelephonyInfos: []fleet.MDMAndroidTelephonyInfo{
				{PhoneNumber: "+15555550100", CarrierName: "Fleet Mobile", ICCID: "8901410321111111111"},
			},
		}))
		putVitals(*personalHost.OrbitNodeKey, map[string]any{"is_roaming": true, "carrier": "Fleet Mobile"}, http.StatusOK)

		host := getHost(personalHost.ID)
		require.Equal(t, new("Fleet Mobile"), host.Carrier)
		require.Equal(t, new(true), host.IsRoaming)
		require.Nil(t, host.TelephonyInfos, "phone number and ICCID stay hidden")
		require.Nil(t, host.IMEI)
		require.Nil(t, host.MEID)

		deviceToken := "android-carrier-device-token"
		require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), personalHost.ID, deviceToken))
		deviceRes := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+deviceToken, nil, http.StatusOK)
		var deviceResp getDeviceHostResponse
		require.NoError(t, json.NewDecoder(deviceRes.Body).Decode(&deviceResp))
		require.NoError(t, deviceRes.Body.Close())
		require.Equal(t, new("Fleet Mobile"), deviceResp.Host.Carrier)
		require.Equal(t, new(true), deviceResp.Host.IsRoaming)
		require.Nil(t, deviceResp.Host.TelephonyInfos)
		require.Nil(t, deviceResp.Host.IMEI)
		require.Nil(t, deviceResp.Host.MEID)

		var identifierResp getHostResponse
		s.DoJSON("GET", "/api/latest/fleet/hosts/"+personalHost.UUID, nil, http.StatusOK, &identifierResp)
		require.Equal(t, new("Fleet Mobile"), identifierResp.Host.Carrier)
		require.Equal(t, new(true), identifierResp.Host.IsRoaming)
		require.Nil(t, identifierResp.Host.TelephonyInfos)
		require.Nil(t, identifierResp.Host.IMEI)
		require.Nil(t, identifierResp.Host.MEID)

		// Removing the SIM reports an empty carrier, which replaces the old one.
		putVitals(*personalHost.OrbitNodeKey, map[string]any{"carrier": ""}, http.StatusOK)
		rawResp := s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", personalHost.ID), nil, http.StatusOK)
		var raw map[string]map[string]any
		require.NoError(t, json.NewDecoder(rawResp.Body).Decode(&raw))
		require.NoError(t, rawResp.Body.Close())
		require.Contains(t, raw["host"], "carrier", "an empty carrier is returned, telling no SIM apart from unreported")
		require.Empty(t, raw["host"]["carrier"])
	})

	t.Run("agent reports set the public and private IP", func(t *testing.T) {
		ipHost := createOrbitEnrolledHost(t, "android", "-ips", s.ds)
		putFrom := func(publicIP string, body any, wantStatus int) {
			resp := s.DoRawWithHeaders("PUT", "/api/fleetd/vitals", jsonMustMarshal(t, body), wantStatus, map[string]string{
				"Authorization":   "Node key " + *ipHost.OrbitNodeKey,
				"X-Forwarded-For": publicIP,
			})
			require.NoError(t, resp.Body.Close())
		}

		putFrom("203.0.113.7", map[string]any{"is_roaming": false, "private_ip": "192.168.1.20"}, http.StatusOK)
		host := getHost(ipHost.ID)
		assert.Equal(t, "203.0.113.7", host.PublicIP)
		assert.Equal(t, "192.168.1.20", host.PrimaryIP)
		assert.Empty(t, getHost(otherAndroidHost.ID).PublicIP, "another host's report doesn't leak")

		// Moving networks updates both; a private IP alone is a valid report.
		putFrom("198.51.100.9", map[string]any{"private_ip": "10.0.0.5"}, http.StatusOK)
		host = getHost(ipHost.ID)
		assert.Equal(t, "198.51.100.9", host.PublicIP)
		assert.Equal(t, "10.0.0.5", host.PrimaryIP)

		// A private IP alone moves agent_vitals_reported_at.
		before := host.HostAndroidAgentVitals.ReportedAt
		putFrom("198.51.100.9", map[string]any{"private_ip": "10.0.0.5"}, http.StatusOK)
		host = getHost(ipHost.ID)
		require.NotNil(t, before)
		require.NotNil(t, host.HostAndroidAgentVitals.ReportedAt)
		assert.True(t, host.HostAndroidAgentVitals.ReportedAt.After(*before))

		// Loopback and unspecified addresses aren't the device's, so they keep the last one.
		for _, ip := range []string{"127.0.0.1", "0.0.0.0", "::", "::1"} {
			putFrom("198.51.100.9", map[string]any{"private_ip": ip}, http.StatusOK)
			assert.Equal(t, "10.0.0.5", getHost(ipHost.ID).PrimaryIP, ip)
		}

		// A report without a private IP keeps the last one.
		putFrom("198.51.100.10", map[string]any{"is_roaming": true}, http.StatusOK)
		host = getHost(ipHost.ID)
		assert.Equal(t, "198.51.100.10", host.PublicIP)
		assert.Equal(t, "10.0.0.5", host.PrimaryIP)

		// An invalid private IP rejects the whole report.
		putFrom("192.0.2.1", map[string]any{"is_roaming": false, "private_ip": "not-an-ip"}, http.StatusUnprocessableEntity)
		host = getHost(ipHost.ID)
		assert.Equal(t, "198.51.100.10", host.PublicIP)
		assert.Equal(t, "10.0.0.5", host.PrimaryIP)
		assert.True(t, *host.IsRoaming)
	})

	t.Run("an empty report is rejected", func(t *testing.T) {
		before := getHost(androidHost.ID).HostAndroidAgentVitals.ReportedAt
		putVitals(*androidHost.OrbitNodeKey, map[string]any{}, http.StatusUnprocessableEntity)
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"is_roaming": nil}, http.StatusUnprocessableEntity)
		host := getHost(androidHost.ID)
		require.False(t, *host.IsRoaming, "a rejected report leaves the last value")
		require.True(t, host.HostAndroidAgentVitals.ReportedAt.Equal(*before))
	})

	t.Run("vitals unknown to this server are ignored", func(t *testing.T) {
		// A newer agent may send vitals this server predates.
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"is_roaming": true, "vital_from_a_newer_agent": "x"}, http.StatusOK)
		require.True(t, *getHost(androidHost.ID).IsRoaming)

		// Without any vital this server knows, the report is empty.
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"vital_from_a_newer_agent": "x"}, http.StatusUnprocessableEntity)
		require.True(t, *getHost(androidHost.ID).IsRoaming)
	})

	t.Run("a wrongly typed vital is rejected", func(t *testing.T) {
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"is_roaming": "yes"}, http.StatusBadRequest)
		putVitals(*androidHost.OrbitNodeKey, map[string]any{"carrier": 42}, http.StatusBadRequest)
		require.True(t, *getHost(androidHost.ID).IsRoaming, "a rejected report leaves the last value")
	})

	t.Run("non-Android orbit host is rejected", func(t *testing.T) {
		putVitals(*macHost.OrbitNodeKey, map[string]any{"is_roaming": true}, http.StatusForbidden)
		require.Nil(t, getHost(macHost.ID).IsRoaming)
	})

	t.Run("invalid node key is rejected", func(t *testing.T) {
		putVitals("not-a-valid-node-key", map[string]any{"is_roaming": true}, http.StatusUnauthorized)
	})
}
