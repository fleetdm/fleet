package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fleetdm/fleet/v4/server/config"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	android_service "github.com/fleetdm/fleet/v4/server/mdm/android/service"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	scepserver "github.com/fleetdm/fleet/v4/server/mdm/scep/server"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/fleetdm/fleet/v4/server/ptr"
	scep_server "github.com/fleetdm/fleet/v4/server/service/integrationtest/scep_server"
	"github.com/fleetdm/fleet/v4/server/worker"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
)

// verifyCertificateStatus is a helper function that verifies the certificate template status
// via both the host API and the fleetd certificate API.
func (s *integrationMDMTestSuite) verifyCertificateStatus(
	t *testing.T,
	host *fleet.Host,
	orbitNodeKey string,
	certificateTemplateID uint,
	certTemplateName string,
	caID uint,
	expectedStatus fleet.CertificateTemplateStatus,
	expectedDetail string,
) {
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, expectedStatus, expectedDetail, fmt.Sprintf("CN=%s", host.HardwareSerial))
}

// verifyCertificateStatusWithSubject is like verifyCertificateStatus but allows specifying the expected subject name.
func (s *integrationMDMTestSuite) verifyCertificateStatusWithSubject(
	t *testing.T,
	host *fleet.Host,
	orbitNodeKey string,
	certificateTemplateID uint,
	certTemplateName string,
	caID uint,
	expectedStatus fleet.CertificateTemplateStatus,
	expectedDetail string,
	expectedSubjectName string,
) {
	// Verify via host API
	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.Profiles)
	require.NotEmpty(t, *getHostResp.Host.MDM.Profiles)
	// Find the profile by name
	var profile *fleet.HostMDMProfile
	for _, p := range *getHostResp.Host.MDM.Profiles {
		if p.Name == certTemplateName {
			profile = &p
			break
		}
	}
	require.NotNil(t, profile, "Profile %s not found in host MDM profiles", certTemplateName)
	require.NotNil(t, profile.Status)
	require.Equal(t, string(expectedStatus), *profile.Status)
	require.NotNil(t, profile.CertificateTemplateID, "certificate_template_id should not be nil for Android certificate profiles")
	require.Equal(t, certificateTemplateID, *profile.CertificateTemplateID, "certificate_template_id should match")
	if expectedDetail != "" {
		require.Equal(t, expectedDetail, profile.Detail)
	}

	// Verify via fleetd certificate API
	resp := s.DoRawWithHeaders("GET", fmt.Sprintf("/api/fleetd/certificates/%d", certificateTemplateID), nil, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	var getCertResp getDeviceCertificateTemplateResponse
	err := json.NewDecoder(resp.Body).Decode(&getCertResp)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.NotNil(t, getCertResp.Certificate)
	// Verify all fields in the response
	require.Equal(t, certificateTemplateID, getCertResp.Certificate.ID)
	require.Equal(t, certTemplateName, getCertResp.Certificate.Name)
	require.Equal(t, caID, getCertResp.Certificate.CertificateAuthorityId)
	require.NotEmpty(t, getCertResp.Certificate.CertificateAuthorityName)
	require.NotEmpty(t, getCertResp.Certificate.CreatedAt)
	// SubjectName has Fleet variables replaced with host-specific values
	require.Equal(t, expectedSubjectName, getCertResp.Certificate.SubjectName)
	require.Equal(t, string(fleet.CATypeCustomSCEPProxy), getCertResp.Certificate.CertificateAuthorityType)
	require.Equal(t, expectedStatus, getCertResp.Certificate.Status)

	// Verify challenges based on status
	if expectedStatus == fleet.CertificateTemplateDelivered {
		// Challenges should be returned when status is 'delivered'
		require.NotNil(t, getCertResp.Certificate.SCEPChallenge)
		require.NotEmpty(t, *getCertResp.Certificate.SCEPChallenge)
		require.NotNil(t, getCertResp.Certificate.FleetChallenge)
		require.NotEmpty(t, *getCertResp.Certificate.FleetChallenge)
	} else {
		// Challenges should be nil for other statuses
		require.Nil(t, getCertResp.Certificate.SCEPChallenge)
		require.Nil(t, getCertResp.Certificate.FleetChallenge)
	}
}

// createTestCertificateAuthority creates a test certificate authority for use in tests.
func (s *integrationMDMTestSuite) createTestCertificateAuthority(t *testing.T, ctx context.Context) (uint, *fleet.CertificateAuthority) {
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(t.Name() + "-CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	return ca.ID, ca
}

// createEnrolledAndroidHost creates an enrolled Android host in a team and returns the host and orbit node key.
// createEnrolledAndroidHost creates an enrolled Android host whose device is on its host-specific
// policy if hostPolicyApplied, or else still on the default policy it enrolled with, waiting for
// the setup experience.
func (s *integrationMDMTestSuite) createEnrolledAndroidHost(t *testing.T, ctx context.Context, enterpriseID string, teamID *uint, suffix string, hostPolicyApplied bool) (*fleet.Host, string) {
	hostUUID := uuid.NewString()
	appliedPolicyID := "1"
	if hostPolicyApplied {
		appliedPolicyID = hostUUID
	}
	androidHostInput := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       t.Name() + "-host-" + suffix,
			ComputerName:   t.Name() + "-device-" + suffix,
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          "build1",
			Memory:         1024,
			TeamID:         teamID,
			HardwareSerial: uuid.NewString(),
			UUID:           hostUUID,
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""),
			EnterpriseSpecificID: ptr.String(enterpriseID),
			AppliedPolicyID:      &appliedPolicyID,
		},
	}
	androidHostInput.SetNodeKey("android/" + hostUUID)
	createdAndroidHost, err := s.ds.NewAndroidHost(ctx, androidHostInput, false)
	require.NoError(t, err)

	host := createdAndroidHost.Host
	orbitNodeKey := *host.NodeKey
	host.OrbitNodeKey = &orbitNodeKey
	require.NoError(t, s.ds.UpdateHost(ctx, host))

	// Mark host as enrolled in host_mdm
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_mdm (host_id, enrolled, server_url, installed_from_dep, is_server)
			VALUES (?, 1, 'https://example.com', 0, 0)
			ON DUPLICATE KEY UPDATE enrolled = 1
		`, host.ID)
		return err
	})

	return host, orbitNodeKey
}

// applyHostSpecificPolicy records that the host's device applied the host-specific policy the
// setup experience assigned it. Until then, the profile cron leaves certificate delivery to the
// setup experience.
func (s *integrationMDMTestSuite) applyHostSpecificPolicy(t *testing.T, host *fleet.AndroidHost) {
	host.Device.AppliedPolicyID = &host.Host.UUID
	require.NoError(t, s.ds.UpdateAndroidHost(t.Context(), host, false, false))
}

// TestCertificateTemplateLifecycle tests the full Android certificate template lifecycle.
func (s *integrationMDMTestSuite) TestCertificateTemplateLifecycle() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	// Create a test team
	teamName := t.Name() + "-team"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamName),
		},
	}, http.StatusOK, &createTeamResp)
	teamID := createTeamResp.Team.ID

	// Create a test certificate authority (using Datastore directly to bypass SCEP URL validation)
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(t.Name() + "-CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID := ca.ID

	// Create an enrolled Android host in the team
	hostUUID := uuid.NewString()
	androidHostInput := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       t.Name() + "-host",
			ComputerName:   t.Name() + "-device",
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          "build1",
			Memory:         1024,
			TeamID:         &teamID,
			HardwareSerial: uuid.NewString(),
			UUID:           hostUUID,
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""), // Remove dashes to fit in VARCHAR(37)
			EnterpriseSpecificID: ptr.String(enterpriseID),
			AppliedPolicyID:      new(hostUUID),
		},
	}
	androidHostInput.SetNodeKey(enterpriseID)
	createdAndroidHost, err := s.ds.NewAndroidHost(ctx, androidHostInput, false)
	require.NoError(t, err)

	host := createdAndroidHost.Host

	// Set OrbitNodeKey for API authentication (same as NodeKey for Android hosts)
	orbitNodeKey := *host.NodeKey
	host.OrbitNodeKey = &orbitNodeKey
	require.NoError(t, s.ds.UpdateHost(ctx, host))

	// Mark host as enrolled in host_mdm
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_mdm (host_id, enrolled, server_url, installed_from_dep, is_server)
			VALUES (?, 1, 'https://example.com', 0, 0)
			ON DUPLICATE KEY UPDATE enrolled = 1
		`, host.ID)
		return err
	})

	// Step: Create a certificate template
	certTemplateName := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate"
	var createResp createCertificateTemplateResponse
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateName,
		TeamID:                 teamID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
	}, http.StatusOK, &createResp)
	require.NotZero(t, createResp.ID)
	certificateTemplateID := createResp.ID

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeAddedCertificate{}.ActivityName(),
		fmt.Sprintf(
			`{"fleet_id": %d, "fleet_name": %q, "name": %q}`,
			teamID,
			teamName,
			certTemplateName,
		),
		0,
	)

	// Step: Verify status is 'pending'
	s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplatePending, "")

	// Step: Set up AMAPI mock to verify 'delivering' status during the call
	deliveringStatusVerified := false
	s.androidAPIClient.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(_ context.Context, _ string, _ []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateDelivering, "")
		deliveringStatusVerified = true
		return &androidmanagement.Policy{}, nil
	}

	// Step: Trigger the Android profile reconciliation job and wait for completion
	// This transitions: pending → delivering → delivered (with fleet_challenge)
	s.awaitTriggerAndroidProfileSchedule(t)

	// Step: Verify the AMAPI callback was invoked and 'delivering' status was verified
	require.True(t, deliveringStatusVerified, "AMAPI callback should have been invoked")

	// Step: Verify status is now 'delivered'
	s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateDelivered, "")

	// Step: Host updates the certificate status to 'verified' via fleetd API
	successDetail := "Certificate installed successfully"
	updateReq, err := json.Marshal(updateCertificateStatusRequest{
		Status: string(fleet.CertificateTemplateVerified),
		Detail: ptr.String(successDetail),
	})
	require.NoError(t, err)

	resp := s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certificateTemplateID), updateReq, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	_ = resp.Body.Close()

	// Step: Verify the status is 'verified'
	s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateVerified, successDetail)

	// Step: Host attempts to update the certificate status to 'failed' via fleetd API
	// This should be ignored since the current status is not 'delivered'
	failedDetail := "Certificate installation failed: invalid challenge"
	updateReq, err = json.Marshal(updateCertificateStatusRequest{
		Status: string(fleet.CertificateTemplateFailed),
		Detail: ptr.String(failedDetail),
	})
	require.NoError(t, err)

	resp = s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certificateTemplateID), updateReq, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	_ = resp.Body.Close()

	// Step: Verify the status is still 'verified' with details
	s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateVerified, successDetail)

	// Delete the cert
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/certificates/%d", certificateTemplateID), nil, http.StatusOK)

	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeDeletedCertificate{}.ActivityName(),
		fmt.Sprintf(
			`{"fleet_id": %d, "fleet_name": %q, "name": %q}`,
			teamID,
			teamName,
			certTemplateName,
		),
		0,
	)

	// Deleting a certificate template that doesn't exist returns 404 for a user authorized to manage certificate templates,
	// not a 500 from the authorization check being skipped ahead of the not found error.
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/certificates/%d", certificateTemplateID), nil, http.StatusNotFound)
}

// TestCertificateTemplateSpecEndpointAndAMAPIFailure tests:
// 1. Creating a certificate template via spec/certificates endpoint with $FLEET_VAR_HOST_UUID
// 2. Enrolling a new host to a team that already has certificate templates (pending records created automatically)
// 3. AMAPI failure reverts status from 'delivering' back to 'pending'
func (s *integrationMDMTestSuite) TestCertificateTemplateSpecEndpointAndAMAPIFailure() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	// Step: Create a test team
	teamName := t.Name() + "-team"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamName),
		},
	}, http.StatusOK, &createTeamResp)
	teamID := createTeamResp.Team.ID

	// Step: Create a test certificate authority
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(t.Name() + "-CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID := ca.ID

	// Step: Create certificate template via spec/certificates endpoint with $FLEET_VAR_HOST_UUID
	certTemplateName := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate"
	var applyResp applyCertificateTemplateSpecsResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/certificates", applyCertificateTemplateSpecsRequest{
		Specs: []*fleet.CertificateRequestSpec{
			{
				Name:                   certTemplateName,
				Team:                   teamName,
				CertificateAuthorityId: caID,
				SubjectName:            "CN=$FLEET_VAR_HOST_UUID",
			},
		},
	}, http.StatusOK, &applyResp)

	// Step: Get the certificate template ID
	var listResp listCertificateTemplatesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/certificates?fleet_id=%d", teamID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Certificates, 1)
	certificateTemplateID := listResp.Certificates[0].ID

	// Step: Enroll a new Android host to the team (should automatically get pending certificate template)
	hostUUID := uuid.NewString()
	androidHostInput := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       t.Name() + "-host",
			ComputerName:   t.Name() + "-device",
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          "build1",
			Memory:         1024,
			TeamID:         &teamID,
			HardwareSerial: uuid.NewString(),
			UUID:           hostUUID,
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""),
			EnterpriseSpecificID: ptr.String(enterpriseID),
			AppliedPolicyID:      ptr.String("1"),
		},
	}
	androidHostInput.SetNodeKey(enterpriseID)
	createdAndroidHost, err := s.ds.NewAndroidHost(ctx, androidHostInput, false)
	require.NoError(t, err)

	host := createdAndroidHost.Host

	// Set OrbitNodeKey for API authentication
	orbitNodeKey := *host.NodeKey
	host.OrbitNodeKey = &orbitNodeKey
	require.NoError(t, s.ds.UpdateHost(ctx, host))

	// Mark host as enrolled in host_mdm
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_mdm (host_id, enrolled, server_url, installed_from_dep, is_server)
			VALUES (?, 1, 'https://example.com', 0, 0)
			ON DUPLICATE KEY UPDATE enrolled = 1
		`, host.ID)
		return err
	})

	// Create pending certificate templates for this host (simulating what pubsub handlers do during enrollment)
	_, err = s.ds.CreatePendingCertificateTemplatesForNewHost(ctx, host.UUID, teamID)
	require.NoError(t, err)

	// SubjectName should use HOST_UUID
	expectedSubjectName := fmt.Sprintf("CN=%s", host.UUID)

	// Step: Set up AMAPI mock to fail on first call, succeed on second
	// This must be set up BEFORE running the worker since the worker also calls BuildAndSendFleetAgentConfig
	amapiCallCount := 0
	s.androidAPIClient.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(_ context.Context, _ string, _ []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		amapiCallCount++
		if amapiCallCount == 1 {
			// First call: verify status is 'delivering', then return error to simulate AMAPI failure
			s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateDelivering, "", expectedSubjectName)
			return nil, errors.New("simulated AMAPI failure")
		}
		// Second call: succeed
		return &androidmanagement.Policy{}, nil
	}

	// Step: Queue and run the Android setup experience worker job
	// Note: Pending certificate templates were created above (simulating pubsub). The worker will deliver them.
	enterpriseName := "enterprises/" + enterpriseID
	err = worker.QueueRunAndroidSetupExperience(ctx, s.ds, slog.New(slog.DiscardHandler), host.UUID, &teamID, enterpriseName)
	require.NoError(t, err)
	s.runWorker()

	// Step: Verify AMAPI was called once (during worker) and status reverted to 'pending' after failure
	require.Equal(t, 1, amapiCallCount, "AMAPI should have been called once by worker")
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplatePending, "", expectedSubjectName)

	// Step: Until the device reports its host-specific policy, the cron leaves the certificate pending
	s.awaitTriggerAndroidProfileSchedule(t)
	require.Equal(t, 1, amapiCallCount, "AMAPI should not be called before the device applies its host policy")
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplatePending, "", expectedSubjectName)

	// Step: The worker assigned the host-specific policy, which the device reports applying
	s.applyHostSpecificPolicy(t, createdAndroidHost)

	// Step: Trigger reconciliation again (second attempt - should succeed)
	s.awaitTriggerAndroidProfileSchedule(t)

	// Step: Verify AMAPI was called again and status is now 'delivered'
	require.Equal(t, 2, amapiCallCount, "AMAPI should have been called twice")
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateDelivered, "", expectedSubjectName)
}

// TestCertificateTemplateNoTeamWithIDPVariable tests:
// 1. Creating a certificate template for "no team" (team_id = 0)
// 2. Using $FLEET_VAR_HOST_END_USER_IDP_USERNAME which fails when host has no IDP user
// 3. Verifying status becomes 'failed' when fetching the certificate via fleetd API
func (s *integrationMDMTestSuite) TestCertificateTemplateNoTeamWithIDPVariable() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	// Step: Create a test certificate authority
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(t.Name() + "-CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID := ca.ID

	// Step: Create certificate template for "no team" (team_id = 0) with IDP_USERNAME variable
	certTemplateName := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate"
	var createResp createCertificateTemplateResponse
	subjectName := "CN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME"
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateName,
		TeamID:                 0, // No team
		CertificateAuthorityId: caID,
		SubjectName:            subjectName,
	}, http.StatusOK, &createResp)
	require.NotZero(t, createResp.ID)
	certificateTemplateID := createResp.ID

	// Step: Create an enrolled Android host with NO team (team_id = NULL)
	hostUUID := uuid.NewString()
	androidHostInput := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       t.Name() + "-host",
			ComputerName:   t.Name() + "-device",
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          "build1",
			Memory:         1024,
			TeamID:         nil, // No team - this maps to team_id = 0 in certificate_templates
			HardwareSerial: uuid.NewString(),
			UUID:           hostUUID,
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""),
			EnterpriseSpecificID: ptr.String(enterpriseID),
			AppliedPolicyID:      ptr.String("1"),
		},
	}
	androidHostInput.SetNodeKey(enterpriseID)
	createdAndroidHost, err := s.ds.NewAndroidHost(ctx, androidHostInput, false)
	require.NoError(t, err)

	host := createdAndroidHost.Host

	// Set OrbitNodeKey for API authentication
	orbitNodeKey := *host.NodeKey
	host.OrbitNodeKey = &orbitNodeKey
	require.NoError(t, s.ds.UpdateHost(ctx, host))

	// Mark host as enrolled in host_mdm
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_mdm (host_id, enrolled, server_url, installed_from_dep, is_server)
			VALUES (?, 1, 'https://example.com', 0, 0)
			ON DUPLICATE KEY UPDATE enrolled = 1
		`, host.ID)
		return err
	})

	// Create pending certificate templates for this host (simulating what pubsub handlers do during enrollment)
	// Use teamID = 0 for "no team" hosts
	_, err = s.ds.CreatePendingCertificateTemplatesForNewHost(ctx, host.UUID, 0)
	require.NoError(t, err)

	// Step: Set up AMAPI mock to succeed
	s.androidAPIClient.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(_ context.Context, _ string, _ []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		return &androidmanagement.Policy{}, nil
	}

	// Step: Queue and run the Android setup experience worker job
	// Note: Pending certificate templates were created above (simulating pubsub). The worker will deliver them.
	enterpriseName := "enterprises/" + enterpriseID
	err = worker.QueueRunAndroidSetupExperience(ctx, s.ds, slog.New(slog.DiscardHandler), host.UUID, nil, enterpriseName)
	require.NoError(t, err)
	s.runWorker()

	// Step: Verify status is 'delivered' via host API (after worker runs)
	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.Profiles)
	require.Len(t, *getHostResp.Host.MDM.Profiles, 1)
	require.Equal(t, string(fleet.CertificateTemplateDelivered), *(*getHostResp.Host.MDM.Profiles)[0].Status)

	// Step: Fetch certificate via fleetd API - this should trigger failure due to missing IDP username
	// The host has no IDP user associated, so $FLEET_VAR_HOST_END_USER_IDP_USERNAME cannot be replaced
	resp := s.DoRawWithHeaders("GET", fmt.Sprintf("/api/fleetd/certificates/%d", certificateTemplateID), nil, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	var getCertResp getDeviceCertificateTemplateResponse
	err = json.NewDecoder(resp.Body).Decode(&getCertResp)
	require.NoError(t, err)
	_ = resp.Body.Close()

	// Step: Verify the response shows 'failed' status due to missing IDP username
	require.NotNil(t, getCertResp.Certificate)
	require.Equal(t, fleet.CertificateTemplateFailed, getCertResp.Certificate.Status)

	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateFailed, "", subjectName)
}

// TestCertificateTemplateWithSANIDPVariable tests that subject_alternative_name supports the
// same $FLEET_VAR_HOST_* expansion as subject_name, end to end:
//  1. Premium tenant creates a cert template with subject_alternative_name containing
//     $FLEET_VAR_HOST_END_USER_IDP_USERNAME.
//  2. Android host with no team is enrolled and associated with an IdP account.
//  3. The fleetd certificate API returns the rendered SAN with the IdP username substituted.
func (s *integrationMDMTestSuite) TestCertificateTemplateWithSANIDPVariable() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	caID, _ := s.createTestCertificateAuthority(t, ctx)

	// Insert an IdP account that the Android host will be associated with so the
	// $FLEET_VAR_HOST_END_USER_IDP_USERNAME variable resolves at delivery time. The '+', ','
	// and '=' are escaped differently in a subject name, inside its quotes, and in a SAN.
	idpUsername := fmt.Sprintf("san+idp.%s@example.com,DNS=vpn.example.com", strings.ReplaceAll(uuid.NewString(), "-", ""))
	require.NoError(t, s.ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		Username: idpUsername,
		Fullname: "SAN Test User",
		Email:    idpUsername,
	}))
	insertedIdP, err := s.ds.GetMDMIdPAccountByEmail(ctx, idpUsername)
	require.NoError(t, err)
	require.NotNil(t, insertedIdP)

	// Create the cert template with both subject_name and subject_alternative_name using the
	// IdP-username variable. Both should expand at delivery time.
	certTemplateName := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate"
	subjectName := `O="A\=B $FLEET_VAR_HOST_END_USER_IDP_USERNAME",CN=\"$FLEET_VAR_HOST_END_USER_IDP_USERNAME`
	subjectAlternativeName := "DNS=wifi.example.com, UPN=$FLEET_VAR_HOST_END_USER_IDP_USERNAME, EMAIL=$FLEET_VAR_HOST_END_USER_IDP_USERNAME"

	var createResp createCertificateTemplateResponse
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateName,
		TeamID:                 0,
		CertificateAuthorityId: caID,
		SubjectName:            subjectName,
		SubjectAlternativeName: subjectAlternativeName,
	}, http.StatusOK, &createResp)
	require.NotZero(t, createResp.ID)
	require.Equal(t, subjectAlternativeName, createResp.SubjectAlternativeName)
	certificateTemplateID := createResp.ID

	// Enroll an Android host with no team and link it to the IdP account.
	host, orbitNodeKey := s.createEnrolledAndroidHost(t, ctx, enterpriseID, nil, "san", false)
	_, err = s.ds.AssociateHostMDMIdPAccount(ctx, host.UUID, insertedIdP.UUID)
	require.NoError(t, err)

	// Create pending certificate templates for the host (simulating what the pubsub handler does
	// during enrollment).
	_, err = s.ds.CreatePendingCertificateTemplatesForNewHost(ctx, host.UUID, 0)
	require.NoError(t, err)

	// AMAPI mock succeeds.
	s.androidAPIClient.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(_ context.Context, _ string, _ []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		return &androidmanagement.Policy{}, nil
	}

	// Run the Android setup-experience worker so the template moves to delivered.
	enterpriseName := "enterprises/" + enterpriseID
	require.NoError(t, worker.QueueRunAndroidSetupExperience(ctx, s.ds, slog.New(slog.DiscardHandler), host.UUID, nil, enterpriseName))
	s.runWorker()

	// Fetch the certificate via the fleetd API. Both SN and SAN should have the IdP username
	// substituted.
	resp := s.DoRawWithHeaders(
		"GET",
		fmt.Sprintf("/api/fleetd/certificates/%d", certificateTemplateID),
		nil,
		http.StatusOK,
		map[string]string{"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey)},
	)
	var getCertResp getDeviceCertificateTemplateResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&getCertResp))
	_ = resp.Body.Close()

	require.NotNil(t, getCertResp.Certificate)
	require.Equal(t, fleet.CertificateTemplateDelivered, getCertResp.Certificate.Status)
	quotedUsername := strings.NewReplacer("+", `\+`, ",", `\,`).Replace(idpUsername)
	unquotedUsername := strings.ReplaceAll(quotedUsername, "=", `\=`)
	sanUsername := strings.ReplaceAll(idpUsername, ",", "%2C")
	require.Equal(t, fmt.Sprintf(`O="A\=B %s",CN=\"%s`, quotedUsername, unquotedUsername), getCertResp.Certificate.SubjectName)
	require.Equal(t,
		fmt.Sprintf("DNS=wifi.example.com, UPN=%s, EMAIL=%s", sanUsername, sanUsername),
		getCertResp.Certificate.SubjectAlternativeName)
}

// TestCertificateTemplateUnenrollReenroll tests:
// 1. Host with existing certificate templates is unenrolled
// 2. A new certificate template is added while host is unenrolled (should NOT be marked for this host)
// 3. Host re-enrolls and should automatically get pending records for all certificate templates
func (s *integrationMDMTestSuite) TestCertificateTemplateUnenrollReenroll() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	// Step: Create a test team
	teamName := t.Name() + "-team"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamName),
		},
	}, http.StatusOK, &createTeamResp)
	teamID := createTeamResp.Team.ID

	// Step: Create a test certificate authority
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(t.Name() + "-CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID := ca.ID

	// Step: Create an enrolled Android host in the team
	hostUUID := uuid.NewString()
	androidHostInput := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       t.Name() + "-host",
			ComputerName:   t.Name() + "-device",
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          "build1",
			Memory:         1024,
			TeamID:         &teamID,
			HardwareSerial: uuid.NewString(),
			UUID:           hostUUID,
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""),
			EnterpriseSpecificID: ptr.String(enterpriseID),
			AppliedPolicyID:      ptr.String("1"),
		},
	}
	androidHostInput.SetNodeKey(enterpriseID)
	createdAndroidHost, err := s.ds.NewAndroidHost(ctx, androidHostInput, false)
	require.NoError(t, err)

	host := createdAndroidHost.Host

	// Set OrbitNodeKey for API authentication
	orbitNodeKey := *host.NodeKey
	host.OrbitNodeKey = &orbitNodeKey
	require.NoError(t, s.ds.UpdateHost(ctx, host))

	// Step: Create the first certificate template (while host is enrolled)
	certTemplateName := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate1"
	var createResp createCertificateTemplateResponse
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateName,
		TeamID:                 teamID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
	}, http.StatusOK, &createResp)
	require.NotZero(t, createResp.ID)
	certTemplateID := createResp.ID

	// Step: Verify host has pending certificate template record
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplatePending, "", "CN="+host.HardwareSerial)

	// Step: Simulate the certificate being successfully installed on the device (status = verified).
	// This is critical for testing that verified records are cleared on unenroll (issue #42600).
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE host_certificate_templates SET status = ?, uuid = UUID_TO_BIN(UUID(), true) WHERE host_uuid = ? AND certificate_template_id = ?",
			fleet.CertificateTemplateVerified, host.UUID, certTemplateID)
		return err
	})
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplateVerified, "", "CN="+host.HardwareSerial)

	// Step: Unenroll the host (simulates pubsub DELETED message)
	unenrolled, err := s.ds.SetAndroidHostUnenrolled(ctx, host.ID)
	require.NoError(t, err)
	require.True(t, unenrolled)

	// Verify host is actually unenrolled
	var enrolledStatus int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &enrolledStatus, `SELECT enrolled FROM host_mdm WHERE host_id = ?`, host.ID)
	})
	require.Equal(t, 0, enrolledStatus, "Host should be marked as unenrolled in host_mdm")

	// Step: Create a second certificate template while host is unenrolled
	certTemplateName2 := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate2"
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateName2,
		TeamID:                 teamID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_UUID",
	}, http.StatusOK, &createResp)
	require.NotZero(t, createResp.ID)
	certTemplateID2 := createResp.ID

	// Step: Verify that unenrolling cleared all certificate template records for this host.
	// Neither the previously verified first template nor the newly created second template should appear.
	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
	require.Nil(t, getHostResp.Host.MDM.Profiles, "All certificate template records should be cleared on unenroll")

	// Step: Re-enroll the host (simulates pubsub status report triggering UpdateAndroidHost with fromEnroll=true).
	// The full re-enrollment sequence in Service.updateHost is: UpdateAndroidHost, then delete stale certificate
	// templates (no-op here since SetAndroidHostUnenrolled already removed them), then create fresh pending ones.
	err = s.ds.UpdateAndroidHost(ctx, createdAndroidHost, true, false)
	require.NoError(t, err)
	err = s.ds.DeleteAllHostCertificateTemplates(ctx, host.UUID)
	require.NoError(t, err)
	teamIDForCerts := uint(0)
	if createdAndroidHost.Host.TeamID != nil {
		teamIDForCerts = *createdAndroidHost.Host.TeamID
	}
	_, err = s.ds.CreatePendingCertificateTemplatesForNewHost(ctx, host.UUID, teamIDForCerts)
	require.NoError(t, err)

	// Verify host is re-enrolled
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &enrolledStatus, `SELECT enrolled FROM host_mdm WHERE host_id = ?`, host.ID)
	})
	require.Equal(t, 1, enrolledStatus, "Host should be marked as enrolled in host_mdm after re-enrollment")

	// Step: Verify that the re-enrolled host now has BOTH certificate templates via the host API.
	// The helper verifies both via the host API (MDM.Profiles) and the fleetd certificate API.
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplatePending, "", "CN="+host.HardwareSerial)
	s.verifyCertificateStatusWithSubject(t, host, orbitNodeKey, certTemplateID2, certTemplateName2, caID,
		fleet.CertificateTemplatePending, "", "CN="+host.UUID)
}

// TestCertificateTemplateTeamTransfer tests certificate template behavior when Android hosts transfer between teams:
// 1. Host with certs in various statuses (pending, delivering, delivered, verified, failed, remove) transfers teams -> all certs marked for removal
// 2. Host without any certs transfers to a team with certs -> gets new pending certs
// 3. Host with certs transfers to another team with different certs -> old certs removed, new certs added
func (s *integrationMDMTestSuite) TestCertificateTemplateTeamTransfer() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	// Create two teams with different certificate templates
	teamAName := t.Name() + "-teamA"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamAName),
		},
	}, http.StatusOK, &createTeamResp)
	teamAID := createTeamResp.Team.ID

	teamBName := t.Name() + "-teamB"
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamBName),
		},
	}, http.StatusOK, &createTeamResp)
	teamBID := createTeamResp.Team.ID

	// Create enroll secrets for both teams
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d/secrets", teamAID), modifyTeamEnrollSecretsRequest{
		Secrets: []fleet.EnrollSecret{{Secret: "teamA-secret"}},
	}, http.StatusOK, &teamEnrollSecretsResponse{})
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d/secrets", teamBID), modifyTeamEnrollSecretsRequest{
		Secrets: []fleet.EnrollSecret{{Secret: "teamB-secret"}},
	}, http.StatusOK, &teamEnrollSecretsResponse{})

	// Create a test certificate authority
	caID, _ := s.createTestCertificateAuthority(t, ctx)

	// Create certificate templates for Team A
	certTemplateA1Name := strings.ReplaceAll(t.Name(), "/", "-") + "-TeamA-Cert1"
	var createCertResp createCertificateTemplateResponse
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateA1Name,
		TeamID:                 teamAID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
	}, http.StatusOK, &createCertResp)
	certTemplateA1ID := createCertResp.ID

	certTemplateA2Name := strings.ReplaceAll(t.Name(), "/", "-") + "-TeamA-Cert2"
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateA2Name,
		TeamID:                 teamAID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_UUID",
	}, http.StatusOK, &createCertResp)
	certTemplateA2ID := createCertResp.ID

	// Create certificate templates for Team B
	certTemplateB1Name := strings.ReplaceAll(t.Name(), "/", "-") + "-TeamB-Cert1"
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateB1Name,
		TeamID:                 teamBID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
	}, http.StatusOK, &createCertResp)
	certTemplateB1ID := createCertResp.ID

	// Helper to get certificate template statuses for a host from the database
	getCertTemplateStatuses := func(hostUUID string) map[uint]struct {
		Status        fleet.CertificateTemplateStatus
		OperationType fleet.MDMOperationType
	} {
		result := make(map[uint]struct {
			Status        fleet.CertificateTemplateStatus
			OperationType fleet.MDMOperationType
		})
		var rows []struct {
			CertificateTemplateID uint                            `db:"certificate_template_id"`
			Status                fleet.CertificateTemplateStatus `db:"status"`
			OperationType         fleet.MDMOperationType          `db:"operation_type"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &rows, `
				SELECT certificate_template_id, status, operation_type
				FROM host_certificate_templates
				WHERE host_uuid = ?
			`, hostUUID)
		})
		for _, r := range rows {
			result[r.CertificateTemplateID] = struct {
				Status        fleet.CertificateTemplateStatus
				OperationType fleet.MDMOperationType
			}{r.Status, r.OperationType}
		}
		return result
	}

	// Set up AMAPI mock to succeed
	s.androidAPIClient.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(_ context.Context, _ string, _ []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		return &androidmanagement.Policy{}, nil
	}

	t.Run("host with certs in all status/operation combinations transfers to team without certs", func(t *testing.T) {
		// Create a team with 9 certificate templates to test all status/operation combinations
		teamEName := t.Name() + "-teamE"
		s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
			TeamPayload: fleet.TeamPayload{
				Name: ptr.String(teamEName),
			},
		}, http.StatusOK, &createTeamResp)
		teamEID := createTeamResp.Team.ID

		// Create enroll secret for team E
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d/secrets", teamEID), modifyTeamEnrollSecretsRequest{
			Secrets: []fleet.EnrollSecret{{Secret: "teamE-secret"}},
		}, http.StatusOK, &teamEnrollSecretsResponse{})

		// Create a team without certificate templates for transfer target
		teamFName := t.Name() + "-teamF"
		s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
			TeamPayload: fleet.TeamPayload{
				Name: ptr.String(teamFName),
			},
		}, http.StatusOK, &createTeamResp)
		teamFID := createTeamResp.Team.ID

		// Create enroll secret for team F
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d/secrets", teamFID), modifyTeamEnrollSecretsRequest{
			Secrets: []fleet.EnrollSecret{{Secret: "teamF-secret"}},
		}, http.StatusOK, &teamEnrollSecretsResponse{})

		// Define all status/operation combinations to test
		type certTestCase struct {
			status         fleet.CertificateTemplateStatus
			operation      fleet.MDMOperationType
			shouldDelete   bool                            // true if record should be deleted during transfer
			expectedStatus fleet.CertificateTemplateStatus // expected status after transfer (if not deleted)
			expectedOp     fleet.MDMOperationType          // expected operation after transfer (if not deleted)
			templateID     uint
			templateName   string
		}

		testCases := []certTestCase{
			// Install operations: pending/failed are deleted, others are marked for removal
			{fleet.CertificateTemplatePending, fleet.MDMOperationTypeInstall, true, "", "", 0, ""},
			{fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeInstall, false, fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, 0, ""},
			{fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeInstall, false, fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, 0, ""},
			{fleet.CertificateTemplateVerified, fleet.MDMOperationTypeInstall, false, fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, 0, ""},
			{fleet.CertificateTemplateFailed, fleet.MDMOperationTypeInstall, true, "", "", 0, ""},
			// Remove operations: all stay unchanged (removal already in progress)
			{fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, false, fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, 0, ""},
			{fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeRemove, false, fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeRemove, 0, ""},
			{fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeRemove, false, fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeRemove, 0, ""},
			{fleet.CertificateTemplateFailed, fleet.MDMOperationTypeRemove, false, fleet.CertificateTemplateFailed, fleet.MDMOperationTypeRemove, 0, ""},
		}

		// Create certificate templates for team E
		for i := range testCases {
			name := fmt.Sprintf("%s-Cert-%s-%s", strings.ReplaceAll(t.Name(), "/", "-"), testCases[i].status, testCases[i].operation)
			s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
				Name:                   name,
				TeamID:                 teamEID,
				CertificateAuthorityId: caID,
				SubjectName:            fmt.Sprintf("CN=Test-%d", i),
			}, http.StatusOK, &createCertResp)
			testCases[i].templateID = createCertResp.ID
			testCases[i].templateName = name
		}

		// Create host in Team E
		host, _ := s.createEnrolledAndroidHost(t, ctx, enterpriseID, &teamEID, "all-statuses", false)

		// Insert certificate template records with all status/operation combinations
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			for _, tc := range testCases {
				var challenge []byte
				if tc.status != fleet.CertificateTemplatePending && tc.status != fleet.CertificateTemplateFailed {
					challenge = mustEncryptFleetChallenge(t, s.ds, "challenge")
				}
				_, err := q.ExecContext(ctx, `
					INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, status, operation_type, fleet_challenge_encrypted, name)
					VALUES (?, ?, ?, ?, ?, ?)
				`, host.UUID, tc.templateID, tc.status, tc.operation, challenge, tc.templateName)
				if err != nil {
					return err
				}
			}
			return nil
		})

		// Verify initial state - should have 9 certificate template records
		statuses := getCertTemplateStatuses(host.UUID)
		require.Len(t, statuses, 9, "Should have 9 certificate template records")

		// Transfer host to Team F (no certs)
		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
			TeamID:  &teamFID,
			HostIDs: []uint{host.ID},
		}, http.StatusOK, &addHostsToTeamResponse{})

		// Run the worker to process the transfer
		s.runWorker()

		// Verify results
		statuses = getCertTemplateStatuses(host.UUID)

		// Count expected remaining records (those not deleted)
		expectedRemaining := 0
		for _, tc := range testCases {
			if !tc.shouldDelete {
				expectedRemaining++
			}
		}
		require.Len(t, statuses, expectedRemaining, "Should have %d certificate template records after transfer", expectedRemaining)

		// Verify each test case
		for _, tc := range testCases {
			status, exists := statuses[tc.templateID]
			if tc.shouldDelete {
				require.False(t, exists, "Record for %s/%s should be deleted", tc.status, tc.operation)
			} else {
				require.True(t, exists, "Record for %s/%s should exist", tc.status, tc.operation)
				require.Equal(t, tc.expectedStatus, status.Status,
					"Record for %s/%s should have status=%s", tc.status, tc.operation, tc.expectedStatus)
				require.Equal(t, tc.expectedOp, status.OperationType,
					"Record for %s/%s should have operation_type=%s", tc.status, tc.operation, tc.expectedOp)
			}
		}
	})

	t.Run("host without certs transfers to team with certs", func(t *testing.T) {
		// Create a team without certificate templates
		teamDName := t.Name() + "-teamD"
		s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
			TeamPayload: fleet.TeamPayload{
				Name: ptr.String(teamDName),
			},
		}, http.StatusOK, &createTeamResp)
		teamDID := createTeamResp.Team.ID

		// Create enroll secret for team D
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d/secrets", teamDID), modifyTeamEnrollSecretsRequest{
			Secrets: []fleet.EnrollSecret{{Secret: "teamD-secret"}},
		}, http.StatusOK, &teamEnrollSecretsResponse{})

		// Create host in Team D (no certs)
		host, _ := s.createEnrolledAndroidHost(t, ctx, enterpriseID, &teamDID, "no-certs", false)

		// Verify no certificate templates for this host
		statuses := getCertTemplateStatuses(host.UUID)
		require.Empty(t, statuses, "Host should have no certificate templates initially")

		// Transfer host to Team B (has certs)
		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
			TeamID:  &teamBID,
			HostIDs: []uint{host.ID},
		}, http.StatusOK, &addHostsToTeamResponse{})

		// Run the worker to process the transfer
		s.runWorker()

		// Verify host now has Team B's certificate template as pending install
		statuses = getCertTemplateStatuses(host.UUID)
		require.Len(t, statuses, 1, "Host should have Team B's certificate template")
		require.Equal(t, fleet.CertificateTemplatePending, statuses[certTemplateB1ID].Status)
		require.Equal(t, fleet.MDMOperationTypeInstall, statuses[certTemplateB1ID].OperationType)
	})

	t.Run("host with certs transfers to team with different certs", func(t *testing.T) {
		// Create host in Team A
		host, orbitNodeKey := s.createEnrolledAndroidHost(t, ctx, enterpriseID, &teamAID, "transfer-certs", false)

		// Create pending certificate templates for this host (Team A certs)
		_, err := s.ds.CreatePendingCertificateTemplatesForNewHost(ctx, host.UUID, teamAID)
		require.NoError(t, err)

		// Set both certs to verified status (simulating they were both installed on device)
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				UPDATE host_certificate_templates
				SET status = ?, fleet_challenge_encrypted = ?
				WHERE host_uuid = ?
			`, fleet.CertificateTemplateVerified, mustEncryptFleetChallenge(t, s.ds, "challenge"), host.UUID)
			return err
		})

		// Verify initial state - host has Team A's certs (both verified)
		statuses := getCertTemplateStatuses(host.UUID)
		require.Len(t, statuses, 2)
		require.Contains(t, statuses, certTemplateA1ID)
		require.Contains(t, statuses, certTemplateA2ID)
		require.Equal(t, fleet.CertificateTemplateVerified, statuses[certTemplateA1ID].Status)
		require.Equal(t, fleet.CertificateTemplateVerified, statuses[certTemplateA2ID].Status)

		// Transfer host to Team B
		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{
			TeamID:  &teamBID,
			HostIDs: []uint{host.ID},
		}, http.StatusOK, &addHostsToTeamResponse{})

		// Run the worker to process the transfer
		s.runWorker()

		// Verify:
		// - Team A's certs (both verified/installed) are marked as pending remove
		// - Team B's cert is added as pending install
		statuses = getCertTemplateStatuses(host.UUID)
		require.Len(t, statuses, 3, "Should have 2 old certs (pending remove) + 1 new cert (pending install)")

		// Team A certs should be pending remove
		require.Equal(t, fleet.CertificateTemplatePending, statuses[certTemplateA1ID].Status)
		require.Equal(t, fleet.MDMOperationTypeRemove, statuses[certTemplateA1ID].OperationType)
		require.Equal(t, fleet.CertificateTemplatePending, statuses[certTemplateA2ID].Status)
		require.Equal(t, fleet.MDMOperationTypeRemove, statuses[certTemplateA2ID].OperationType)

		// Team B cert should be pending install
		require.Equal(t, fleet.CertificateTemplatePending, statuses[certTemplateB1ID].Status)
		require.Equal(t, fleet.MDMOperationTypeInstall, statuses[certTemplateB1ID].OperationType)

		// Test that device can report "verified" for a pending removal and the record gets deleted.
		// This handles race conditions where the device processes the removal before the server
		// transitions the status through the full state machine.
		updateReq, err := json.Marshal(updateCertificateStatusRequest{
			Status:        string(fleet.CertificateTemplateVerified),
			OperationType: ptr.String(string(fleet.MDMOperationTypeRemove)),
		})
		require.NoError(t, err)

		resp := s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certTemplateA1ID), updateReq, http.StatusOK, map[string]string{
			"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
		})
		_ = resp.Body.Close()

		// Verify the record was deleted
		statuses = getCertTemplateStatuses(host.UUID)
		require.Len(t, statuses, 2, "Should have 1 pending remove + 1 pending install after removal confirmed")
		_, exists := statuses[certTemplateA1ID]
		require.False(t, exists, "certTemplateA1 should be deleted after verified removal")
	})
}

// TestCertificateTemplateRenewal tests the certificate renewal flow with different validity periods.
// The renewal logic uses different thresholds based on certificate validity:
// - Long-lived certs (validity > 30 days): renew when expiring within 30 days
// - Short-lived certs (validity <= 30 days): renew when expiring within half the validity period
func (s *integrationMDMTestSuite) TestCertificateTemplateRenewal() {
	t := s.T()
	ctx := t.Context()

	enterpriseID := s.enableAndroidMDM(t)

	// Create a test team
	teamName := t.Name() + "-team"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamName),
		},
	}, http.StatusOK, &createTeamResp)
	teamID := createTeamResp.Team.ID

	// Create a test certificate authority
	caID, _ := s.createTestCertificateAuthority(t, ctx)

	// Set up AMAPI mock
	s.androidAPIClient.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(_ context.Context, _ string, _ []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		return &androidmanagement.Policy{}, nil
	}

	// Test cases for different validity periods
	// The renewal logic:
	// - validity > 30 days: renew if not_valid_after < NOW() + 30 days
	// - validity <= 30 days: renew if not_valid_after < NOW() + (validity/2) days
	testCases := []struct {
		name          string
		validityDays  int // Total certificate validity period in days
		expiresInDays int // Days until certificate expires
		shouldRenew   bool
		description   string
	}{
		// Long-lived certificates (validity > 30 days) - 30-day renewal threshold
		{
			name:          "long_lived_90d_expires_29d",
			validityDays:  90,
			expiresInDays: 29,
			shouldRenew:   true,
			description:   "90-day cert expiring in 29 days should renew (within 30-day threshold)",
		},
		{
			name:          "long_lived_90d_expires_31d",
			validityDays:  90,
			expiresInDays: 31,
			shouldRenew:   false,
			description:   "90-day cert expiring in 31 days should NOT renew (outside 30-day threshold)",
		},
		{
			name:          "long_lived_365d_expires_7d",
			validityDays:  365,
			expiresInDays: 7,
			shouldRenew:   true,
			description:   "1-year cert expiring in 7 days should renew (within 30-day threshold)",
		},
		// Short-lived certificates (validity <= 30 days) - half-validity renewal threshold
		{
			name:          "short_lived_10d_expires_4d",
			validityDays:  10,
			expiresInDays: 4,
			shouldRenew:   true,
			description:   "10-day cert expiring in 4 days should renew (within 5-day threshold)",
		},
		{
			name:          "short_lived_10d_expires_6d",
			validityDays:  10,
			expiresInDays: 6,
			shouldRenew:   false,
			description:   "10-day cert expiring in 6 days should NOT renew (outside 5-day threshold)",
		},
		{
			name:          "short_lived_30d_expires_14d",
			validityDays:  30,
			expiresInDays: 14,
			shouldRenew:   true,
			description:   "30-day cert expiring in 14 days should renew (within 15-day threshold)",
		},
		{
			name:          "short_lived_30d_expires_16d",
			validityDays:  30,
			expiresInDays: 16,
			shouldRenew:   false,
			description:   "30-day cert expiring in 16 days should NOT renew (outside 15-day threshold)",
		},
		// Edge case: validity = 31 days (> 30), so uses 30-day threshold.
		// Exact boundary (expiresInDays == 30) is tested in the unit test where we can pass a fixed
		// reference time. Here we use 31 days to avoid flakiness from clock skew between test setup
		// and the renewal job execution.
		{
			name:          "boundary_31d_expires_31d",
			validityDays:  31,
			expiresInDays: 31,
			shouldRenew:   false,
			description:   "31-day cert expiring in 31 days should NOT renew (outside 30-day threshold)",
		},
	}

	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Create an enrolled Android host for this test case
			host, orbitNodeKey := s.createEnrolledAndroidHost(t, ctx, enterpriseID, &teamID, fmt.Sprintf("renewal-%d", i), true)

			// Create a certificate template
			certTemplateName := strings.ReplaceAll(t.Name(), "/", "_") + "_CertTemplate"
			var createResp createCertificateTemplateResponse
			s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
				Name:                   certTemplateName,
				TeamID:                 teamID,
				CertificateAuthorityId: caID,
				SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
			}, http.StatusOK, &createResp)
			require.NotZero(t, createResp.ID)
			certificateTemplateID := createResp.ID

			// Trigger the Android profile reconciliation job to deliver the certificate
			s.awaitTriggerAndroidProfileSchedule(t)

			// Verify status is now 'delivered'
			s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateDelivered, "")

			// Get the original UUID before renewal
			var originalUUID string
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &originalUUID,
					`SELECT COALESCE(BIN_TO_UUID(uuid, true), '') FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?`,
					host.UUID, certificateTemplateID)
			})
			require.NotEmpty(t, originalUUID)

			// Device updates certificate status to 'verified' WITH validity data
			now := time.Now().UTC()
			notValidBefore := now.Add(-time.Duration(tc.validityDays-tc.expiresInDays) * 24 * time.Hour)
			notValidAfter := now.Add(time.Duration(tc.expiresInDays) * 24 * time.Hour)
			serial := fmt.Sprintf("SERIAL-%s", tc.name)

			updateReq, err := json.Marshal(updateCertificateStatusRequest{
				Status:         string(fleet.CertificateTemplateVerified),
				Detail:         ptr.String("Certificate installed successfully"),
				NotValidBefore: &notValidBefore,
				NotValidAfter:  &notValidAfter,
				Serial:         &serial,
			})
			require.NoError(t, err)

			resp := s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certificateTemplateID), updateReq, http.StatusOK, map[string]string{
				"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
			})
			_ = resp.Body.Close()

			// Verify the status is 'verified'
			s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateVerified, "Certificate installed successfully")

			// Trigger the cleanups cron schedule which includes the renewal job
			s.awaitRunCleanupSchedule()

			// Check the certificate state after renewal job
			var newRecord struct {
				Status         string  `db:"status"`
				UUID           string  `db:"uuid"`
				NotValidBefore *string `db:"not_valid_before"`
				NotValidAfter  *string `db:"not_valid_after"`
				Serial         *string `db:"serial"`
			}
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &newRecord,
					`SELECT status, COALESCE(BIN_TO_UUID(uuid, true), '') AS uuid, not_valid_before, not_valid_after, serial
					 FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?`,
					host.UUID, certificateTemplateID)
			})

			if tc.shouldRenew {
				// Status should be 'pending'
				require.Equal(t, string(fleet.CertificateTemplatePending), newRecord.Status, "%s: Status should be pending after renewal", tc.description)

				// UUID should be different (signals renewal to device)
				require.NotEmpty(t, newRecord.UUID)
				require.NotEqual(t, originalUUID, newRecord.UUID, "%s: UUID should change to signal renewal", tc.description)

				// Validity fields should be cleared (will be re-populated after re-enrollment)
				require.Nil(t, newRecord.NotValidBefore, "%s: not_valid_before should be cleared", tc.description)
				require.Nil(t, newRecord.NotValidAfter, "%s: not_valid_after should be cleared", tc.description)
				require.Nil(t, newRecord.Serial, "%s: serial should be cleared", tc.description)

				// Trigger profile reconciliation again - certificate should be delivered
				s.awaitTriggerAndroidProfileSchedule(t)
				s.verifyCertificateStatus(t, host, orbitNodeKey, certificateTemplateID, certTemplateName, caID, fleet.CertificateTemplateDelivered, "")
			} else {
				// Status should still be 'verified' (not renewed)
				require.Equal(t, string(fleet.CertificateTemplateVerified), newRecord.Status, "%s: Status should remain verified", tc.description)

				// UUID should be the same (no renewal triggered)
				require.Equal(t, originalUUID, newRecord.UUID, "%s: UUID should not change", tc.description)

				// Validity fields should still be present
				require.NotNil(t, newRecord.NotValidAfter, "%s: not_valid_after should still be present", tc.description)
				require.NotNil(t, newRecord.Serial, "%s: serial should still be present", tc.description)
			}
		})
	}
}

// TestCertificateTemplateAuthorizationForTeamUsers tests authorization for certificate templates with team-level users.
// This test covers the bug fix where team admins/maintainers/gitops can read certificate templates for their own teams.
// The bug was that CertificateTemplate struct was missing JSON tags, causing TeamID to serialize as "TeamID"
// instead of "fleet_id", which prevented the OPA policy from matching correctly.
func (s *integrationMDMTestSuite) TestCertificateTemplateAuthorizationForTeamUsers() {
	t := s.T()
	ctx := context.Background()

	// Create a team
	teamName := t.Name() + "-team"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamName),
		},
	}, http.StatusOK, &createTeamResp)
	teamID := createTeamResp.Team.ID

	// Create a team admin user
	teamAdminEmail := "team-admin@example.com"
	teamAdminPassword := "password123#"
	var createUserResp createUserResponse
	s.DoJSON("POST", "/api/latest/fleet/users/admin", createUserRequest{
		UserPayload: fleet.UserPayload{
			Name:                     ptr.String("Team Admin"),
			Email:                    &teamAdminEmail,
			Password:                 &teamAdminPassword,
			GlobalRole:               nil,
			AdminForcedPasswordReset: ptr.Bool(false),
			Teams: &[]fleet.UserTeam{
				{
					Team: fleet.Team{ID: teamID},
					Role: fleet.RoleAdmin,
				},
			},
		},
	}, http.StatusOK, &createUserResp)
	require.NotZero(t, createUserResp.User.ID)

	// Create a certificate authority
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(t.Name() + "-CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID := ca.ID

	// Login as team admin
	var loginResp fleet.LoginResponse
	s.DoJSON("POST", "/api/latest/fleet/login", fleet.LoginRequest{
		Email:    teamAdminEmail,
		Password: teamAdminPassword,
	}, http.StatusOK, &loginResp)
	teamAdminToken := loginResp.Token

	// Store original token
	originalToken := s.token
	defer func() { s.token = originalToken }()

	// Switch to team admin token
	s.token = teamAdminToken

	// Team admin should be able to list certificate templates for their own team
	t.Run("team admin can list own team certificates", func(t *testing.T) {
		// Create a certificate template for the team using global admin
		s.token = originalToken
		certTemplateTeamName := strings.ReplaceAll(t.Name(), "/", "-") + "-Team-Cert"
		var createResp createCertificateTemplateResponse
		s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
			Name:                   certTemplateTeamName,
			TeamID:                 teamID,
			CertificateAuthorityId: caID,
			SubjectName:            "CN=$FLEET_VAR_HOST_UUID",
		}, http.StatusOK, &createResp)
		require.NotZero(t, createResp.ID)
		teamCertID := createResp.ID

		// Switch back to team admin
		s.token = teamAdminToken

		var listResp listCertificateTemplatesResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/certificates?fleet_id=%d", teamID), nil, http.StatusOK, &listResp)
		require.Len(t, listResp.Certificates, 1)
		require.Equal(t, teamCertID, listResp.Certificates[0].ID)
		require.Equal(t, certTemplateTeamName, listResp.Certificates[0].Name)
	})

	// Team admin should not be able to list certificates for a different team
	t.Run("team admin cannot list other team certificates", func(t *testing.T) {
		// Create another team
		s.token = originalToken
		otherTeamName := t.Name() + "-other-team"
		var createTeamResp teamResponse
		s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
			TeamPayload: fleet.TeamPayload{
				Name: ptr.String(otherTeamName),
			},
		}, http.StatusOK, &createTeamResp)
		otherTeamID := createTeamResp.Team.ID

		// Create a certificate template for the other team
		certTemplateOtherTeamName := strings.ReplaceAll(t.Name(), "/", "-") + "-OtherTeam-Cert"
		var createResp createCertificateTemplateResponse
		s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
			Name:                   certTemplateOtherTeamName,
			TeamID:                 otherTeamID,
			CertificateAuthorityId: caID,
			SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
		}, http.StatusOK, &createResp)
		require.NotZero(t, createResp.ID)

		// Switch back to team admin
		s.token = teamAdminToken

		// Team admin should get 403 forbidden when trying to list other team's certificates
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/certificates?fleet_id=%d", otherTeamID), nil, http.StatusForbidden, &listCertificateTemplatesResponse{})
	})

	// Reading and deleting hide the existence of templates the team admin can't reach.
	// A template on another team and a template that doesn't exist must both come back as 404,
	// so the response can't be used to probe which IDs exist.
	t.Run("team admin cannot read or delete other team certificates", func(t *testing.T) {
		s.token = originalToken
		deleteOtherTeamName := t.Name() + "-other-team"
		var createTeamResp teamResponse
		s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
			TeamPayload: fleet.TeamPayload{
				Name: &deleteOtherTeamName,
			},
		}, http.StatusOK, &createTeamResp)
		otherTeamID := createTeamResp.Team.ID

		var createResp createCertificateTemplateResponse
		s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
			Name:                   strings.ReplaceAll(t.Name(), "/", "-") + "-Cert",
			TeamID:                 otherTeamID,
			CertificateAuthorityId: caID,
			SubjectName:            "CN=$FLEET_VAR_HOST_UUID",
		}, http.StatusOK, &createResp)
		require.NotZero(t, createResp.ID)

		s.token = teamAdminToken

		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/certificates/%d", createResp.ID), nil, http.StatusNotFound)
		s.Do("DELETE", "/api/latest/fleet/certificates/9999999", nil, http.StatusNotFound)

		// Reading a single template hides existence the same way deleting does.
		s.Do("GET", fmt.Sprintf("/api/latest/fleet/certificates/%d", createResp.ID), nil, http.StatusNotFound)
		s.Do("GET", "/api/latest/fleet/certificates/9999999", nil, http.StatusNotFound)

		// The other team's template is still there.
		s.token = originalToken
		var listResp listCertificateTemplatesResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/certificates?fleet_id=%d", otherTeamID), nil, http.StatusOK, &listResp)
		require.Len(t, listResp.Certificates, 1)
		require.Equal(t, createResp.ID, listResp.Certificates[0].ID)
	})
}

// TestCertificateTemplateResend tests the resend endpoint for Android certificate templates:
// 1. After a certificate reaches 'verified' status, calling resend resets it to 'pending'
// 2. The UUID changes after resend (signals the device to re-fetch)
// 3. The fleet_challenge is cleared after resend and regenerated on next delivery
// 4. The reconcile cron picks up the pending template and re-delivers it
// 5. The SCEP proxy accepts the refreshed fleet challenge
func (s *integrationMDMTestSuite) TestCertificateTemplateResend() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)

	// Start a test SCEP server so the SCEP proxy can forward requests
	testSCEPServer := scep_server.StartTestSCEPServer(t)

	// Create a test team
	teamName := t.Name() + "-team"
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", createTeamRequest{
		TeamPayload: fleet.TeamPayload{
			Name: ptr.String(teamName),
		},
	}, http.StatusOK, &createTeamResp)
	teamID := createTeamResp.Team.ID

	// Create a certificate authority pointing to the real test SCEP server.
	// Use a name without slashes since it appears in the SCEP proxy URL path.
	ca, err := s.ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String(strings.ReplaceAll(t.Name(), "/", "-") + "-CA"),
		URL:       ptr.String(testSCEPServer.URL + "/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID := ca.ID

	// Create an enrolled Android host in the team
	host, orbitNodeKey := s.createEnrolledAndroidHost(t, ctx, enterpriseID, &teamID, "1", true)

	// Create a certificate template for the team
	certTemplateName := strings.ReplaceAll(t.Name(), "/", "-") + "-CertTemplate"
	var createResp createCertificateTemplateResponse
	s.DoJSON("POST", "/api/latest/fleet/certificates", createCertificateTemplateRequest{
		Name:                   certTemplateName,
		TeamID:                 teamID,
		CertificateAuthorityId: caID,
		SubjectName:            "CN=$FLEET_VAR_HOST_HARDWARE_SERIAL",
	}, http.StatusOK, &createResp)
	require.NotZero(t, createResp.ID)
	certTemplateID := createResp.ID

	// Verify initial pending status
	s.verifyCertificateStatus(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplatePending, "")

	// Trigger reconciliation to deliver the certificate template
	s.awaitTriggerAndroidProfileSchedule(t)

	// Verify status is now 'delivered'
	s.verifyCertificateStatus(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplateDelivered, "")

	// Fetch via fleetd API to trigger on-demand fleet_challenge creation
	// (challenge is created lazily on first fetch in delivered status)
	resp := s.DoRawWithHeaders("GET", fmt.Sprintf("/api/fleetd/certificates/%d", certTemplateID), nil, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	var preResendCertResp getDeviceCertificateTemplateResponse
	err = json.NewDecoder(resp.Body).Decode(&preResendCertResp)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.NotNil(t, preResendCertResp.Certificate.FleetChallenge, "fleet_challenge should be created on-demand")
	originalFleetChallenge := *preResendCertResp.Certificate.FleetChallenge

	// Simulate device reporting certificate enrollment as verified, with validity info
	certNotBefore := time.Now().UTC().Truncate(time.Second)
	certNotAfter := certNotBefore.Add(365 * 24 * time.Hour)
	certSerial := "AB:CD:EF:01:23:45"
	certDetail := "enrollment succeeded"
	updateReq, err := json.Marshal(updateCertificateStatusRequest{
		Status:         string(fleet.CertificateTemplateVerified),
		NotValidBefore: &certNotBefore,
		NotValidAfter:  &certNotAfter,
		Serial:         &certSerial,
		Detail:         &certDetail,
	})
	require.NoError(t, err)
	resp = s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certTemplateID), updateReq, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	_ = resp.Body.Close()

	// Verify status is 'verified' and validity fields are populated
	s.verifyCertificateStatus(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplateVerified, "")
	verifiedRecord, err := s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
	require.NoError(t, err)
	require.NotNil(t, verifiedRecord.NotValidBefore, "not_valid_before should be set after verified")
	require.NotNil(t, verifiedRecord.NotValidAfter, "not_valid_after should be set after verified")
	require.NotNil(t, verifiedRecord.Serial, "serial should be set after verified")
	require.NotNil(t, verifiedRecord.Detail, "detail should be set after verified")

	// Record UUID before resend
	originalUUID := verifiedRecord.UUID

	// A stored challenge that won't decrypt must not block the resend that replaces it.
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_certificate_templates SET fleet_challenge_encrypted = 'not-ciphertext'
			WHERE host_uuid = ? AND certificate_template_id = ?`, host.UUID, certTemplateID)
		return err
	})

	// Call the resend endpoint
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/certificates/%d/resend", host.ID, certTemplateID),
		nil, http.StatusOK, &struct{}{})

	// Verify activity was created for the resend
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeResentCertificate{}.ActivityName(),
		fmt.Sprintf(
			`{"host_id": %d, "host_display_name": %q, "certificate_template_id": %d, "certificate_name": %q}`,
			host.ID,
			host.DisplayName(),
			certTemplateID,
			certTemplateName,
		),
		0,
	)

	// Verify status is reset to 'pending', UUID changed, and all certificate fields cleared
	updatedRecord, err := s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
	require.NoError(t, err)
	require.Equal(t, fleet.CertificateTemplatePending, updatedRecord.Status)
	require.NotEqual(t, originalUUID, updatedRecord.UUID, "UUID should change after resend")
	var clearedChallenge []byte
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &clearedChallenge,
			`SELECT fleet_challenge_encrypted FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?`, host.UUID, certTemplateID)
	})
	require.Nil(t, clearedChallenge, "fleet_challenge should be cleared after resend")
	require.Nil(t, updatedRecord.NotValidBefore, "not_valid_before should be cleared after resend")
	require.Nil(t, updatedRecord.NotValidAfter, "not_valid_after should be cleared after resend")
	require.Nil(t, updatedRecord.Serial, "serial should be cleared after resend")
	require.Nil(t, updatedRecord.Detail, "detail should be cleared after resend")

	// Verify the host API reflects pending status
	s.verifyCertificateStatus(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplatePending, "")

	// Trigger reconciliation again - should re-deliver with new UUID
	s.awaitTriggerAndroidProfileSchedule(t)

	// Verify status is 'delivered' again after reconciliation
	s.verifyCertificateStatus(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
		fleet.CertificateTemplateDelivered, "")

	// Fetch via fleetd API again to trigger new fleet_challenge creation
	resp = s.DoRawWithHeaders("GET", fmt.Sprintf("/api/fleetd/certificates/%d", certTemplateID), nil, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	var postResendCertResp getDeviceCertificateTemplateResponse
	err = json.NewDecoder(resp.Body).Decode(&postResendCertResp)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.NotNil(t, postResendCertResp.Certificate.FleetChallenge, "fleet_challenge should be regenerated after resend and re-delivery")
	require.NotEqual(t, originalFleetChallenge, *postResendCertResp.Certificate.FleetChallenge, "fleet_challenge should differ from the original after resend")

	// Use the SCEP proxy with the refreshed fleet_challenge to fetch CA capabilities.
	// Android identifier format: {hostUUID},g{certificateTemplateID},{caName},{fleetChallenge}
	newFleetChallenge := *postResendCertResp.Certificate.FleetChallenge
	caName := *ca.Name
	identifier := url.PathEscape(fmt.Sprintf("%s,g%d,%s,%s", host.UUID, certTemplateID, caName, newFleetChallenge))
	scepRes := s.DoRawWithHeaders("GET", apple_mdm.SCEPProxyPath+identifier, nil, http.StatusOK, nil, "operation", "GetCACaps")
	body, err := io.ReadAll(scepRes.Body)
	require.NoError(t, err)
	_ = scepRes.Body.Close()
	require.Equal(t, scepserver.DefaultCACaps, string(body))

	// Verify the new fleet_challenge exists in the challenges table (GetCACaps doesn't consume it)
	checkChallengeExists := func(challenge string, expectFound bool) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			var found []byte
			err := sqlx.GetContext(ctx, q, &found, "SELECT challenge_hash FROM challenges WHERE challenge_hash = ?", fleetcrypto.HashToken(challenge))
			if errors.Is(err, sql.ErrNoRows) {
				require.False(t, expectFound, "expected challenge to exist in DB but it was not found")
				return nil
			}
			require.NoError(t, err)
			require.True(t, expectFound, "found challenge in DB but expected it to be absent")
			return nil
		})
	}
	checkChallengeExists(newFleetChallenge, true)

	pkcsReq, err := os.ReadFile("./testdata/PKCSReq.der")
	require.NoError(t, err)
	message := base64.StdEncoding.EncodeToString(pkcsReq)

	// PKIOperation without the challenge is rejected and leaves the host's challenge in place.
	noChallengeIdentifier := url.PathEscape(fmt.Sprintf("%s,g%d,%s,", host.UUID, certTemplateID, caName))
	_ = s.DoRawWithHeaders("GET", apple_mdm.SCEPProxyPath+noChallengeIdentifier, nil, http.StatusBadRequest, nil, "operation",
		"PKIOperation", "message", message)
	checkChallengeExists(newFleetChallenge, true)

	// PKIOperation with the challenge consumes it, so it only works once.
	_ = s.DoRawWithHeaders("GET", apple_mdm.SCEPProxyPath+identifier, nil, http.StatusOK, nil, "operation",
		"PKIOperation", "message", message)
	checkChallengeExists(newFleetChallenge, false)
	_ = s.DoRawWithHeaders("GET", apple_mdm.SCEPProxyPath+identifier, nil, http.StatusBadRequest, nil, "operation",
		"PKIOperation", "message", message)

	// Resend for a non-existent host should return 404
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/certificates/%d/resend", 99999, certTemplateID),
		nil, http.StatusNotFound, &struct{}{})

	// Resend for a non-existent template returns 404
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/certificates/%d/resend", host.ID, 99999),
		nil, http.StatusNotFound, &struct{}{})

	// ---- Automatic retry tests (reusing same host/cert/CA setup) ----
	t.Run("automatic retry", func(t *testing.T) {
		// Reset the certificate to pending with retry_count=0 for a fresh retry test
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE host_certificate_templates SET status = ?, retry_count = 0 WHERE host_uuid = ? AND certificate_template_id = ?`,
				fleet.CertificateTemplatePending, host.UUID, certTemplateID)
			return err
		})

		// Helper: report a certificate status from the device
		reportCertStatus := func(status string, detail *string) {
			req, err := json.Marshal(updateCertificateStatusRequest{Status: status, Detail: detail})
			require.NoError(t, err)
			resp := s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certTemplateID), req, http.StatusOK, map[string]string{
				"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
			})
			_ = resp.Body.Close()
		}

		// Helper: deliver (pending -> delivered) via cron and verify
		deliverCert := func() {
			s.awaitTriggerAndroidProfileSchedule(t)
			s.verifyCertificateStatus(t, host, orbitNodeKey, certTemplateID, certTemplateName, caID,
				fleet.CertificateTemplateDelivered, "")
		}

		// backdateRetry sets updated_at far enough in the past for the exponential backoff
		// in ListAndroidHostUUIDsWithPendingCertificateTemplates to consider the row eligible.
		backdateRetry := func() {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx,
					`UPDATE host_certificate_templates SET updated_at = DATE_SUB(NOW(), INTERVAL 1 HOUR) WHERE host_uuid = ? AND certificate_template_id = ?`,
					host.UUID, certTemplateID)
				return err
			})
		}

		// Helper: read the certificate's profile off the host details endpoint. The admin UI
		// distinguishes an automatic retry from a first delivery using the retry count and detail
		// reported here, so they have to survive the trip through the API.
		getCertProfile := func() fleet.HostMDMProfile {
			var getHostResp getHostResponse
			s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &getHostResp)
			require.NotNil(t, getHostResp.Host.MDM.Profiles)
			for _, p := range *getHostResp.Host.MDM.Profiles {
				if p.CertificateTemplateID != nil && *p.CertificateTemplateID == certTemplateID {
					return p
				}
			}
			t.Fatalf("no profile found for certificate template %d", certTemplateID)
			return fleet.HostMDMProfile{}
		}

		// A first delivery reports no retries yet, alongside the allowance the UI counts against.
		deliverCert()
		profile := getCertProfile()
		require.NotNil(t, profile.RetryCount)
		require.EqualValues(t, 0, *profile.RetryCount)
		require.NotNil(t, profile.MaxRetries)
		require.Equal(t, fleet.MaxCertificateInstallRetries, *profile.MaxRetries)
		require.Empty(t, profile.Detail)
		require.NotNil(t, profile.Retrying)
		require.False(t, *profile.Retrying, "a first delivery is not a retry")

		// Fail MaxCertificateInstallRetries times -- each should auto-retry (status resets to pending)
		var previousDetail string
		for i := range fleet.MaxCertificateInstallRetries {
			if i > 0 {
				// The first delivery already happened above.
				deliverCert()

				// This is the state reported in #50739: the retry has been re-delivered, so the
				// profile reads as an ordinary in-flight install again, and only the retry count
				// and the detail carried over from the previous attempt mark it as a retry. The
				// delivery transitions must leave both alone.
				profile = getCertProfile()
				require.Equal(t, string(fleet.CertificateTemplateDelivered), *profile.Status)
				require.Equal(t, previousDetail, profile.Detail,
					"re-delivering a retry must preserve the previous failure detail")
				require.NotNil(t, profile.RetryCount)
				require.Equal(t, i, *profile.RetryCount)
				require.NotNil(t, profile.Retrying)
				require.True(t, *profile.Retrying, "a re-delivered retry must still report as retrying")
			}
			detail := fmt.Sprintf("SCEP failure %d", i+1)
			previousDetail = detail
			reportCertStatus(string(fleet.MDMDeliveryFailed), &detail)

			record, err := s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
			require.NoError(t, err)
			require.Equal(t, fleet.CertificateTemplatePending, record.Status, "retry %d should auto-retry", i+1)
			require.Equal(t, i+1, record.RetryCount)

			// While retrying, the profile still reports an in-progress status, so the retry count
			// and the preserved detail are all the UI has to go on.
			profile = getCertProfile()
			require.Equal(t, string(fleet.CertificateTemplatePending), *profile.Status)
			require.Equal(t, detail, profile.Detail)
			require.NotNil(t, profile.Retrying)
			require.True(t, *profile.Retrying)
			require.NotNil(t, profile.RetryCount)
			require.Equal(t, i+1, *profile.RetryCount)
			require.NotNil(t, profile.MaxRetries)
			require.Equal(t, fleet.MaxCertificateInstallRetries, *profile.MaxRetries)
			// Backdate updated_at so the cron picks up the retried row despite exponential backoff.
			backdateRetry()
		}

		// One more failure with retry_count at max -- should be terminal
		deliverCert()
		terminalDetail := "final failure"
		reportCertStatus(string(fleet.MDMDeliveryFailed), &terminalDetail)

		record, err := s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
		require.NoError(t, err)
		require.Equal(t, fleet.CertificateTemplateFailed, record.Status, "should be terminal after max retries")

		// Terminal failure reports the exhausted allowance, which is how the UI knows to stop
		// showing it as a retry.
		profile = getCertProfile()
		require.Equal(t, string(fleet.CertificateTemplateFailed), *profile.Status)
		require.Equal(t, terminalDetail, profile.Detail)
		require.NotNil(t, profile.RetryCount)
		require.Equal(t, fleet.MaxCertificateInstallRetries, *profile.RetryCount)
		require.NotNil(t, profile.Retrying)
		require.False(t, *profile.Retrying, "a terminal failure is not a retry")

		// Verify terminal failure activity was logged on the host with correct details
		var hostActivitiesResp listActivitiesResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", host.ID), nil, http.StatusOK,
			&hostActivitiesResp, "per_page", "10")
		foundTerminalFailActivity := false
		for _, act := range hostActivitiesResp.Activities {
			if act.Type == (fleet.ActivityTypeInstalledCertificate{}).ActivityName() && act.Details != nil {
				var details map[string]any
				err = json.Unmarshal(*act.Details, &details)
				require.NoError(t, err)
				if details["status"] == "failed_install" && details["detail"] == terminalDetail {
					foundTerminalFailActivity = true
					break
				}
			}
		}
		require.True(t, foundTerminalFailActivity, "expected installed_certificate activity with status=failed_install and terminal detail")

		// Resend after terminal failure -- gets exactly one attempt (retry_count set to max)
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/certificates/%d/resend", host.ID, certTemplateID),
			nil, http.StatusOK, &struct{}{})
		record, err = s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
		require.NoError(t, err)
		require.Equal(t, fleet.MaxCertificateInstallRetries+1, record.RetryCount, "resend should set retry_count above max to bypass backoff")

		// A resend also leaves an exhausted retry count on an in-progress profile, so the cleared
		// detail is what keeps the UI from reading it as an automatic retry.
		profile = getCertProfile()
		require.Empty(t, profile.Detail, "resend should clear the detail from the previous failure")
		require.NotNil(t, profile.RetryCount)
		require.Equal(t, fleet.MaxCertificateInstallRetries+1, *profile.RetryCount)
		// The resend cannot be told apart from a final automatic retry by retry count and detail
		// alone -- both are spent with no detail -- so this flag is the only separator.
		require.NotNil(t, profile.Retrying)
		require.False(t, *profile.Retrying, "a manual resend must not report as an automatic retry")

		// Deliver and fail once more -- terminal immediately (no auto-retry after resend)
		deliverCert()
		reportCertStatus(string(fleet.MDMDeliveryFailed), ptr.String("post-resend failure"))
		record, err = s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
		require.NoError(t, err)
		require.Equal(t, fleet.CertificateTemplateFailed, record.Status, "should be terminal after resend failure")

		// Success on retry: reset to fresh, fail once, then succeed
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE host_certificate_templates SET status = ?, retry_count = 0 WHERE host_uuid = ? AND certificate_template_id = ?`,
				fleet.CertificateTemplatePending, host.UUID, certTemplateID)
			return err
		})
		deliverCert()
		reportCertStatus(string(fleet.MDMDeliveryFailed), ptr.String("transient error"))
		record, err = s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
		require.NoError(t, err)
		require.Equal(t, fleet.CertificateTemplatePending, record.Status)

		// Backdate so the cron picks up the retried row despite exponential backoff.
		backdateRetry()
		// A failure reported without a detail still has to leave a retry count behind, since that
		// is then the only thing marking the profile as a retry rather than a first delivery.
		deliverCert()
		reportCertStatus(string(fleet.MDMDeliveryFailed), nil)
		profile = getCertProfile()
		require.Empty(t, profile.Detail)
		require.NotNil(t, profile.RetryCount)
		require.EqualValues(t, 2, *profile.RetryCount)
		require.NotNil(t, profile.Retrying)
		require.True(t, *profile.Retrying, "a failure reported without a detail is still a retry")

		// Backdate so the cron picks up the retried row despite exponential backoff.
		backdateRetry()
		deliverCert()
		reportCertStatus(string(fleet.MDMDeliveryVerified), nil)
		record, err = s.ds.GetHostCertificateTemplateRecord(ctx, host.UUID, certTemplateID)
		require.NoError(t, err)
		require.Equal(t, fleet.CertificateTemplateVerified, record.Status, "should succeed on retry")

		// A verified certificate clears the detail and stops being a retry in the UI.
		profile = getCertProfile()
		require.Equal(t, string(fleet.CertificateTemplateVerified), *profile.Status)
		require.Empty(t, profile.Detail)
	}) // end "automatic retry" subtest
}

// TestONCProfileWithheldUntilCertReady tests the end-to-end flow where an
// Android ONC profile referencing a certificate via ClientCertKeyPairAlias is
// withheld during profile reconciliation until the certificate reaches a
// terminal state (verified or failed). It uses the real PubSub enrollment path
// to verify that cert template records are created automatically during enrollment,
// ensuring the ONC withholding logic works for newly enrolled devices.
func (s *integrationMDMTestSuite) TestONCProfileWithheldUntilCertReady() {
	t := s.T()
	ctx := t.Context()
	enterpriseID := s.enableAndroidMDM(t)
	s.setSkipWorkerJobs(t)

	// Create team with enroll secret
	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name(), Secrets: []*fleet.EnrollSecret{
		{Secret: "secret-" + t.Name()},
	}})
	require.NoError(t, err)

	// Create certificate authority and certificate template BEFORE enrolling the host.
	// This ensures CreatePendingCertificateTemplatesForNewHost finds it during enrollment.
	caID, _ := s.createTestCertificateAuthority(t, ctx)
	var certTemplateResp applyCertificateTemplateSpecsResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/certificates", applyCertificateTemplateSpecsRequest{
		Specs: []*fleet.CertificateRequestSpec{{
			Name:                   "wifi-cert",
			Team:                   team.Name,
			CertificateAuthorityId: caID,
			SubjectName:            "CN=WiFi Cert",
		}},
	}, http.StatusOK, &certTemplateResp)

	// Get the certificate template ID
	var certTemplateID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &certTemplateID,
			"SELECT id FROM certificate_templates WHERE name = ? AND team_id = ?", "wifi-cert", team.ID)
	})
	require.NotZero(t, certTemplateID)

	// Enroll the Android host through the real PubSub enrollment path.
	// This exercises CreatePendingCertificateTemplatesForNewHost automatically.
	host, deviceInfo, pubSubToken := s.createAndEnrollAndroidDevice(t, "onc-test", &team.ID, true)

	// The device reports the host-specific policy the setup experience assigned it, after which
	// the profile cron delivers its certificate.
	reportMsg := statusReportMessageWithSerialNumber(t, androidmanagement.Device{
		Name:                 deviceInfo.Name,
		EnrollmentTokenData:  deviceInfo.EnrollmentTokenData,
		AppliedPolicyName:    fmt.Sprintf("enterprises/%s/policies/%s", enterpriseID, host.UUID),
		AppliedPolicyVersion: 1,
		LastPolicySyncTime:   time.Now().Format(time.RFC3339Nano),
	}, host.HardwareSerial)
	s.Do("POST", "/api/v1/fleet/android_enterprise/pubsub", &android_service.PubSubPushRequest{PubSubMessage: *reportMsg},
		http.StatusOK, "token", string(pubSubToken.Value))

	// Set orbit_node_key so the host can authenticate to the cert status API.
	// In production, Orbit enrollment sets this; PubSub enrollment only sets node_key.
	orbitNodeKey := "android/" + host.UUID
	host.OrbitNodeKey = &orbitNodeKey
	require.NoError(t, s.ds.UpdateHost(ctx, host))

	// Verify that enrollment created the cert template record for this host.
	var certStatus string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &certStatus,
			"SELECT status FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?",
			host.UUID, certTemplateID)
	})
	require.Equal(t, string(fleet.CertificateTemplatePending), certStatus,
		"enrollment should have created a pending cert template record")

	// Create ONC profile referencing the certificate + a non-ONC profile
	oncProfileJSON, cameraProfileJSON := s.oncWithholdingProfiles()
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
		{Name: "onc-wifi", Contents: oncProfileJSON},
		{Name: "camera-policy", Contents: cameraProfileJSON},
	}}, http.StatusNoContent, "fleet_id", fmt.Sprint(team.ID))

	// Trigger profile reconciliation
	s.awaitTriggerAndroidProfileSchedule(t)

	// Verify: ONC profile withheld (pending with detail), camera profile applied
	s.assertONCProfileWithheld(t, host.UUID)

	// Report certificate as verified through the real API endpoint.
	// After the first reconciliation, reconcileCertificateTemplates transitioned the cert
	// to "delivered", so the status API will accept the update.
	updateReq, err := json.Marshal(updateCertificateStatusRequest{
		Status: string(fleet.CertificateTemplateVerified),
		Detail: new("Certificate installed successfully"),
	})
	require.NoError(t, err)
	resp := s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/fleetd/certificates/%d/status", certTemplateID), updateReq, http.StatusOK, map[string]string{
		"Authorization": fmt.Sprintf("Node key %s", orbitNodeKey),
	})
	resp.Body.Close()

	s.awaitTriggerAndroidProfileSchedule(t)

	// Both profiles should now be applied (included in policy)
	s.assertONCProfilesReleased(t, host.UUID, "cert verified")
}

// TestONCProfileReleasedAfterCertTemplateDeleted tests that when a certificate
// template is deleted, any ONC profiles that were withheld waiting for that
// certificate are released by the reconciler on the next run. The reconciler's
// filterProfilesWithPendingCerts treats a missing cert status as "no cert
// template assigned" and considers the profile ready.
func (s *integrationMDMTestSuite) TestONCProfileReleasedAfterCertTemplateDeleted() {
	t := s.T()
	ctx := t.Context()
	s.enableAndroidMDM(t)
	s.setSkipWorkerJobs(t)

	// Create team with enroll secret
	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name(), Secrets: []*fleet.EnrollSecret{
		{Secret: "secret-" + t.Name()},
	}})
	require.NoError(t, err)

	caID, _ := s.createTestCertificateAuthority(t, ctx)
	var certTemplateResp applyCertificateTemplateSpecsResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/certificates", applyCertificateTemplateSpecsRequest{
		Specs: []*fleet.CertificateRequestSpec{{
			Name:                   "wifi-cert",
			Team:                   team.Name,
			CertificateAuthorityId: caID,
			SubjectName:            "CN=WiFi Cert",
		}},
	}, http.StatusOK, &certTemplateResp)

	var certTemplateID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &certTemplateID,
			"SELECT id FROM certificate_templates WHERE name = ? AND team_id = ?", "wifi-cert", team.ID)
	})
	require.NotZero(t, certTemplateID)

	host, _, _ := s.createAndEnrollAndroidDevice(t, "onc-delete-test", &team.ID, true)

	oncProfileJSON, cameraProfileJSON := s.oncWithholdingProfiles()
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
		{Name: "onc-wifi", Contents: oncProfileJSON},
		{Name: "camera-policy", Contents: cameraProfileJSON},
	}}, http.StatusNoContent, "fleet_id", fmt.Sprint(team.ID))

	s.awaitTriggerAndroidProfileSchedule(t)
	s.assertONCProfileWithheld(t, host.UUID)

	// Delete the certificate template via API
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/certificates/%d", certTemplateID), nil, http.StatusOK)

	// Trigger reconciliation -- ONC should now be released since the cert template
	// no longer exists and filterProfilesWithPendingCerts treats missing statuses
	// as "no cert template assigned to host".
	s.awaitTriggerAndroidProfileSchedule(t)

	s.assertONCProfilesReleased(t, host.UUID, "cert template deleted")
}

// TestONCProfileDetailPreservedWhenAddingAnotherProfile guards against this
// regression: once an ONC profile is withheld pending a cert install
// ("Waiting for certificate ..."), adding any other Android configuration
// profile to the same team must NOT wipe the withheld profile's `detail`.
func (s *integrationMDMTestSuite) TestONCProfileDetailPreservedWhenAddingAnotherProfile() {
	t := s.T()
	ctx := t.Context()
	s.enableAndroidMDM(t)
	s.setSkipWorkerJobs(t)

	const (
		oncProfileName    = "onc-wifi"
		cameraProfileName = "camera-policy"
		certTemplateName  = "wifi-cert"
	)
	expectedDetailSubstr := fmt.Sprintf(`Waiting for certificate %q`, certTemplateName)

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name(), Secrets: []*fleet.EnrollSecret{
		{Secret: "secret-" + t.Name()},
	}})
	require.NoError(t, err)

	caID, _ := s.createTestCertificateAuthority(t, ctx)
	var certTemplateResp applyCertificateTemplateSpecsResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/certificates", applyCertificateTemplateSpecsRequest{
		Specs: []*fleet.CertificateRequestSpec{{
			Name:                   certTemplateName,
			Team:                   team.Name,
			CertificateAuthorityId: caID,
			SubjectName:            "CN=WiFi Cert",
		}},
	}, http.StatusOK, &certTemplateResp)

	host, _, _ := s.createAndEnrollAndroidDevice(t, "onc-detail-test", &team.ID, true)

	// Apply the initial profile set and reconcile once so the ONC profile is
	// in the withheld state we want to defend.
	oncProfileJSON, cameraProfileJSON := s.oncWithholdingProfiles()
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
		{Name: oncProfileName, Contents: oncProfileJSON},
		{Name: cameraProfileName, Contents: cameraProfileJSON},
	}}, http.StatusNoContent, "fleet_id", fmt.Sprint(team.ID))
	s.awaitTriggerAndroidProfileSchedule(t)
	s.assertONCProfileWithheld(t, host.UUID)

	fetchONCProfileRow := func(t *testing.T) (status, detail *string) {
		t.Helper()
		var row struct {
			Status *string `db:"status"`
			Detail *string `db:"detail"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &row,
				"SELECT status, detail FROM host_mdm_android_profiles WHERE host_uuid = ? AND profile_name = ?",
				host.UUID, oncProfileName)
		})
		return row.Status, row.Detail
	}

	requireDetailPreservedAndStatusReset := func(t *testing.T, trigger string) {
		t.Helper()
		status, detail := fetchONCProfileRow(t)
		require.Nil(t, status, "%s: status should be reset to NULL", trigger)
		require.NotNil(t, detail, "%s: detail must not be nil", trigger)
		require.Contains(t, *detail, expectedDetailSubstr, "%s: detail must not be wiped", trigger)
	}

	t.Run("single-profile upload", func(t *testing.T) {
		// POST /configuration_profiles
		body, headers := generateNewProfileMultipartRequest(
			t,
			"extra-single.json",
			[]byte(`{"cameraDisabled": false}`),
			s.token,
			map[string][]string{"fleet_id": {fmt.Sprint(team.ID)}},
		)
		res := s.DoRawWithHeaders("POST", "/api/latest/fleet/configuration_profiles", body.Bytes(), http.StatusOK, headers)
		defer res.Body.Close()

		requireDetailPreservedAndStatusReset(t, "POST /configuration_profiles")
	})

	t.Run("batch profile set", func(t *testing.T) {
		// POST /mdm/profiles/batch
		s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
			{Name: oncProfileName, Contents: oncProfileJSON},
			{Name: cameraProfileName, Contents: cameraProfileJSON},
			{Name: "extra-batch", Contents: []byte(`{"cameraDisabled": false}`)},
		}}, http.StatusNoContent, "fleet_id", fmt.Sprint(team.ID))

		requireDetailPreservedAndStatusReset(t, "POST /mdm/profiles/batch")
	})
}

// oncWithholdingProfiles returns ONC and camera profile JSON payloads for ONC
// withholding tests. The ONC profile references a "wifi-cert" certificate alias.
func (s *integrationMDMTestSuite) oncWithholdingProfiles() (oncJSON, cameraJSON []byte) {
	oncJSON = fmt.Appendf(nil, `{
		"openNetworkConfiguration": {
			"NetworkConfigurations": [{
				"GUID": "corp-wifi",
				"Name": "Corporate WiFi",
				"Type": "WiFi",
				"WiFi": {
					"SSID": "CorpNet",
					"Security": "WPA-EAP",
					"EAP": {
						"Outer": "EAP-TLS",
						"ClientCertType": "KeyPairAlias",
						"ClientCertKeyPairAlias": %q
					}
				}
			}]
		}
	}`, "wifi-cert")
	cameraJSON = []byte(`{"cameraDisabled": true}`)
	return oncJSON, cameraJSON
}

// assertONCProfileWithheld verifies that the ONC profile is withheld and the
// camera profile is applied for the given host.
func (s *integrationMDMTestSuite) assertONCProfileWithheld(t *testing.T, hostUUID string) {
	t.Helper()
	ctx := t.Context()
	var profileStatuses []struct {
		ProfileName string  `db:"profile_name"`
		Status      string  `db:"status"`
		Detail      *string `db:"detail"`
	}
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &profileStatuses,
			"SELECT profile_name, status, detail FROM host_mdm_android_profiles WHERE host_uuid = ? ORDER BY profile_name",
			hostUUID)
	})
	require.Len(t, profileStatuses, 2)

	require.Equal(t, "camera-policy", profileStatuses[0].ProfileName)
	require.Equal(t, "pending", profileStatuses[0].Status)
	if profileStatuses[0].Detail != nil {
		require.NotContains(t, *profileStatuses[0].Detail, "Waiting for certificate")
	}

	require.Equal(t, "onc-wifi", profileStatuses[1].ProfileName)
	require.Equal(t, "pending", profileStatuses[1].Status)
	require.NotNil(t, profileStatuses[1].Detail)
	require.Contains(t, *profileStatuses[1].Detail, `Waiting for certificate "wifi-cert"`)
}

// assertONCProfilesReleased verifies that all profiles for the host are pending
// without any "Waiting for certificate" detail, meaning the ONC profile has
// been released from withholding.
func (s *integrationMDMTestSuite) assertONCProfilesReleased(t *testing.T, hostUUID, context string) {
	t.Helper()
	ctx := t.Context()
	var profileStatuses []struct {
		ProfileName string  `db:"profile_name"`
		Status      string  `db:"status"`
		Detail      *string `db:"detail"`
	}
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &profileStatuses,
			"SELECT profile_name, status, detail FROM host_mdm_android_profiles WHERE host_uuid = ? ORDER BY profile_name",
			hostUUID)
	})
	require.Len(t, profileStatuses, 2)
	for _, ps := range profileStatuses {
		require.Equal(t, "pending", ps.Status, "profile %s should be pending (delivered to AMAPI)", ps.ProfileName)
		if ps.Detail != nil {
			require.NotContains(t, *ps.Detail, "Waiting for certificate",
				"profile %s should not have waiting detail after %s", ps.ProfileName, context)
		}
	}
}

func mustEncryptFleetChallenge(t *testing.T, _ *mysql.Datastore, challenge string) []byte {
	t.Helper()
	encrypted, err := fleetcrypto.Encrypt([]byte(challenge), config.TestConfig().Server.PrivateKey)
	require.NoError(t, err)
	return encrypted
}
