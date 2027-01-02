package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/mdm/android/mock"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	"github.com/fleetdm/fleet/v4/server/mdm/profiles"
	ds_mock "github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
	"google.golang.org/api/googleapi"
)

// TODO: there may be a better package to put this test in, as it required some
// copying of helper functions but I tried moving them around (e.g. in
// android/tests) and it caused import cycles, same when I tried putting this
// whole test in the general service package, so I left it here for now with
// copies of some helpers.

// TestReconcileProfiles uses a real mysql datastore to test Android profile
// reconciliation scenarios, in a similar pattern to the datastore tests.
func TestReconcileProfiles(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	mysqltest.TruncateTables(t, ds)

	setupEnterprise := func(t *testing.T, ds fleet.Datastore) {
		u := *test.UserAdmin
		err := u.SetPassword(test.GoodPassword, 10, 10)
		require.NoError(t, err)
		admin, err := ds.NewUser(t.Context(), &u)
		require.NoError(t, err)
		enterpriseID, err := ds.CreateEnterprise(t.Context(), admin.ID)
		require.NoError(t, err)

		// signupToken is used to authenticate the signup callback URL -- to ensure
		// that the callback came from our Android enterprise signup flow
		signupToken, err := server.GenerateRandomURLSafeText(32)
		require.NoError(t, err)

		signupDetails := android.SignupDetails{
			Name: "test",
		}

		err = ds.UpdateEnterprise(t.Context(), &android.EnterpriseDetails{
			Enterprise: android.Enterprise{
				ID:           enterpriseID,
				EnterpriseID: "test",
			},
			SignupName:  signupDetails.Name,
			SignupToken: signupToken,
		})
		require.NoError(t, err)
	}

	cases := []struct {
		name string
		fn   func(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler)
	}{
		{"NoHost", testNoHost},
		{"HostsWithoutProfile", testHostsWithoutProfile},
		{"HostsWithProfile", testHostsWithProfile},
		{"HostsWithConflictProfile", testHostsWithConflictProfile},
		{"HostsWithMultiOverrideProfile", testHostsWithMultiOverrideProfile},
		{"StoredProfileWithRemovedSystemUpdateField", testStoredProfileWithRemovedSystemUpdateField},
		{"NestedPolicyFieldsAreDelivered", testNestedPolicyFieldsAreDelivered},
		{"HostsWithAPIFailures", testHostsWithAPIFailures},
		{"PolicyPatchQuotaErrorsAreRetried", testPolicyPatchQuotaErrorsAreRetried},
		{"DevicePatchQuotaErrorsAreRetried", testDevicePatchQuotaErrorsAreRetried},
		{"QuotaErrorKeepsReconcileCursor", testQuotaErrorKeepsReconcileCursor},
		{"QuotaErrorResumesAfterSentHosts", testQuotaErrorResumesAfterSentHosts},
		{"HostsWithAddRemoveUpdateProfiles", testHostsWithAddRemoveUpdateProfiles},
		{"HostsWithLabelProfiles", testHostsWithLabelProfiles},
		{"CertificateTemplates", testCertificateTemplates},
		{"BuildAndSendFleetAgentConfigForEnrollment", testBuildAndSendFleetAgentConfigForEnrollment},
		{"BuildAndSendFleetAgentConfigSavesTheAgentInstall", testBuildAndSendFleetAgentConfigSavesTheAgentInstall},
		{"BuildFleetAgentConfigWithOneTimeEnrollSecrets", testBuildFleetAgentConfigWithOneTimeEnrollSecrets},
		{"ReconcilerSendsOneTimeEnrollSecrets", testReconcilerSendsOneTimeEnrollSecrets},
		{"SendFleetAgentConfigReportsFailures", testSendFleetAgentConfigReportsFailures},
		{"CertificateTemplatesIncludesExistingVerified", testCertificateTemplatesIncludesExistingVerified},
		{"CertificateTemplatesHeldUntilHostPolicyApplied", testCertificateTemplatesHeldUntilHostPolicyApplied},
		{"ONCWithheldUntilCertVerified", testONCWithheldUntilCertVerified},
		{"UnresolvableFleetVarMarksProfileFailed", testUnresolvableFleetVarMarksProfileFailed},
		{"MissingCustomHostVitalValueMarksProfileFailed", testMissingCustomHostVitalValueMarksProfileFailed},
		{"ReconcileProfilesWithClientDisablesRetry", testReconcileProfilesWithClientDisablesRetry},
		{"RejectedProfileRedeliveredAfterFixAndPolicyReset", testRejectedProfileRedeliveredAfterFixAndPolicyReset},
		{"PolicyResetDuringBatchIsNotOverwritten", testPolicyResetDuringBatchIsNotOverwritten},
		{"PolicyResetDuringFirstDeliveryIsNotOverwritten", testPolicyResetDuringFirstDeliveryIsNotOverwritten},
		{"FleetDefaultPolicies", testFleetDefaultPolicies},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer mysqltest.TruncateTables(t, ds)
			setupEnterprise(t, ds)

			client := &mock.Client{}
			client.InitCommonMocks()
			enterprise, err := ds.GetEnterprise(t.Context())
			require.NoError(t, err)

			reconciler := &profileReconciler{
				DS:         ds,
				Enterprise: enterprise,
				Client:     client,
				AndroidAgentConfig: config.AndroidAgentConfig{
					Package:       "com.fleetdm.agent",
					SigningSHA256: "abc123def456",
				},
				Logger: slog.New(slog.DiscardHandler),
			}

			c.fn(t, ds, client, reconciler)
		})
	}
}

func testNoHost(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.InitCommonMocks()
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// no host, so no calls to the Android API
	_, err := reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// run again, still nothing
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testHostsWithoutProfile(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// create a couple hosts
	createAndroidHost(t, ds, 1)
	createAndroidHost(t, ds, 2)

	// nothing to process, no profiles missing nor extraneous
	_, err := reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// run again, still nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testHostsWithProfile(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// create a couple hosts and a non-android one to ensure no unwanted side-effects
	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	createNonAndroidHost(t, ds, 3)

	// add an android profile
	p1 := androidProfileForTest("p1")
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)

	// profile gets delivered to both hosts
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// run again, nothing to process as everything is pending
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testReconcileProfilesWithClientDisablesRetry(t *testing.T, ds fleet.Datastore, client *mock.Client, _ *profileReconciler) {
	ctx := t.Context()

	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	origAndroidEnabled := appConfig.MDM.AndroidEnabledAndConfigured
	appConfig.MDM.AndroidEnabledAndConfigured = true
	require.NoError(t, ds.SaveAppConfig(ctx, appConfig))
	t.Cleanup(func() {
		appConfig.MDM.AndroidEnabledAndConfigured = origAndroidEnabled
		require.NoError(t, ds.SaveAppConfig(context.WithoutCancel(ctx), appConfig))
	})

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, _ string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		assert.True(t, androidmgmt.RetryDisabled(ctx), "profile reconcile must not wait out AMAPI quota errors")
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, _ string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		assert.True(t, androidmgmt.RetryDisabled(ctx), "profile reconcile must not wait out AMAPI quota errors")
		return device, nil
	}

	createAndroidHost(t, ds, 1)
	_, err = ds.NewMDMAndroidConfigProfile(ctx, *androidProfileForTest("p1"), nil)
	require.NoError(t, err)

	err = ReconcileProfilesWithClient(ctx, ds, slog.New(slog.DiscardHandler), "", client, config.AndroidAgentConfig{
		Package:       "com.fleetdm.agent",
		SigningSHA256: "abc123def456",
	}, 0, nil)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testHostsWithConflictProfile(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// create a couple hosts and a non-android one to ensure no unwanted side-effects
	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	createNonAndroidHost(t, ds, 3)

	// add an android profile
	p1 := androidProfileWithPayloadForTest("p1", `{"key1": "a"}`)
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)
	// add another one that overrides the first one
	p2 := androidProfileWithPayloadForTest("p2", `{"key1": "b", "key2": "c"}`)
	p2, err = ds.NewMDMAndroidConfigProfile(ctx, *p2, nil)
	require.NoError(t, err)

	// profiles get delivered to both hosts, but p1 is failed
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"key1" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"key1" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// run again, nothing to process as everything is pending/failed
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testStoredProfileWithRemovedSystemUpdateField(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	var sent *androidmanagement.Policy
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		sent = policy
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}
	var logs bytes.Buffer
	reconciler.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	h1 := createAndroidHost(t, ds, 1)
	// Upload validation rejects this key now, but profiles saved before it did are still in the database.
	p1 := androidProfileWithPayloadForTest("p1", `{"systemUpdate": {"type": "WINDOWED", "startMinutes": 60, "endMinutes": 120, "allowedDaysWithoutUpdate": 5}}`)
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	// The rest of systemUpdate is still delivered.
	require.NotNil(t, sent)
	require.NotNil(t, sent.SystemUpdate)
	assert.Equal(t, "WINDOWED", sent.SystemUpdate.Type)
	assert.EqualValues(t, 60, sent.SystemUpdate.StartMinutes)
	assert.EqualValues(t, 120, sent.SystemUpdate.EndMinutes)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), RequestFailCount: 0, PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
	})

	assert.Contains(t, logs.String(), "systemUpdate.allowedDaysWithoutUpdate")
	assert.Contains(t, logs.String(), "profile_uuid="+p1.ProfileUUID)
	assert.Contains(t, logs.String(), "host_uuid="+h1.UUID)
}

func testNestedPolicyFieldsAreDelivered(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	var sent androidmanagement.Policy
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		sent = *policy
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	createAndroidHost(t, ds, 1)
	payload := `{
		"unifiedUpdatePolicy": {"rules": [{
			"id": "defer-os",
			"targets": [{"targetType": "OS_UPDATE_WITHOUT_API_LEVEL_CHANGE"}],
			"stages": ["STAGE_APPLY"],
			"predicate": {"updateAgeUpperBound": "86400s"},
			"outcome": {"outcomeType": "BLOCK"}
		}]},
		"deviceWidePolicies": {"deviceRadioState": {"nfc": "NFC_DISABLED"}},
		"deviceRadioState": {"nfc": "NFC_DISABLED"},
		"deviceConnectivityManagement": {"privateDnsSettings": {"privateDnsMode": "PRIVATE_DNS_SPECIFIED_HOST", "privateDnsHost": "dns.example.com"}}
	}`
	_, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileWithPayloadForTest("p1", payload), nil)
	require.NoError(t, err)

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)

	// Ignore the settings Fleet adds to every policy.
	sent.StatusReportingSettings = nil
	got, err := json.Marshal(&sent)
	require.NoError(t, err)
	assert.JSONEq(t, payload, string(got))
}

func testHostsWithMultiOverrideProfile(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// create h2 in a team, to validate that it isn't impacted by the non-team profiles
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "t1"})
	require.NoError(t, err)

	// create a couple hosts and a non-android one to ensure no unwanted side-effects
	h1 := createAndroidHost(t, ds, 1)
	createAndroidHostInTeam(t, ds, 2, &tm.ID)
	createNonAndroidHost(t, ds, 3)

	// add android profiles with multiple keys and multiple profiles overridden,
	// and insert in different order than the names to verify that name ordering
	// is applied.
	p3 := androidProfileWithPayloadForTest("p3", `{"key1": "c", "key2": "c", "key3": "c", "key4": "c"}`)
	p3, err = ds.NewMDMAndroidConfigProfile(ctx, *p3, nil)
	require.NoError(t, err)
	p1 := androidProfileWithPayloadForTest("p1", `{"key1": "a", "key2": "a"}`)
	p1, err = ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)
	p2 := androidProfileWithPayloadForTest("p2", `{"key1": "b", "key2": "b", "key3": "b"}`)
	p2, err = ds.NewMDMAndroidConfigProfile(ctx, *p2, nil)
	require.NoError(t, err)

	// profiles get delivered to h1 only
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"key1", and "key2" aren't applied. They are overridden by other configuration profiles.`},
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"key1", "key2", and "key3" aren't applied. They are overridden by other configuration profiles.`},
		{HostUUID: h1.UUID, ProfileUUID: p3.ProfileUUID, ProfileName: p3.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// run again, nothing to process as everything is pending/failed
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testHostsWithAPIFailures(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		return nil, errors.New("nope")
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// create a couple hosts and a non-android one to ensure no unwanted side-effects
	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	createNonAndroidHost(t, ds, 3)

	// add an android profile
	p1 := androidProfileForTest("p1")
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)

	for i := range 3 {
		_, err = reconciler.ReconcileProfiles(ctx, "", 0)
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
		client.EnterprisesPoliciesPatchFuncInvoked = false
		require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

		// status remains null, failure count is incremented
		assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
			{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: nil, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: nil, RequestFailCount: i + 1, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: nil},
			{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: nil, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: nil, RequestFailCount: i + 1, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: nil},
		})
	}

	// next run marks as failed
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: nil, RequestFailCount: 0, PolicyRequestUUID: nil, DeviceRequestUUID: nil, Detail: `Couldn't apply profile. Google returned error: nope. Please re-add the profile and try again.`},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: nil, RequestFailCount: 0, PolicyRequestUUID: nil, DeviceRequestUUID: nil, Detail: `Couldn't apply profile. Google returned error: nope. Please re-add the profile and try again.`},
	})

	// next run has nothing to do
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// add a new profile that "resets" the set of profiles to send, so will retry
	p2 := androidProfileWithPayloadForTest("p2", `{"key1": "b"}`)
	p2, err = ds.NewMDMAndroidConfigProfile(ctx, *p2, nil)
	require.NoError(t, err)

	// and this time make it succeed
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = 1
		return policy, nil
	}

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), RequestFailCount: 0, PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})
}

func testPolicyPatchQuotaErrorsAreRetried(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	var policyPatchCalls int
	quotaExceeded := false
	policyVersion := int64(1)
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, _ string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policyPatchCalls++
		if quotaExceeded {
			return nil, &googleapi.Error{Code: http.StatusTooManyRequests, Message: "Quota exceeded"}
		}
		policy.Version = policyVersion
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, _ string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)

	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileForTest("p1"), nil)
	require.NoError(t, err)
	p1Checksum := getAndroidProfileChecksum(t, ds, p1.ProfileUUID)

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, 2, policyPatchCalls)
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), Checksum: p1Checksum},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), Checksum: p1Checksum},
	})
	require.NoError(t, err)
	verifiedRows := []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1)},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1)},
	}
	assertHostProfiles(t, ds, verifiedRows)

	// a new profile is added while AMAPI returns quota errors
	p2, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileWithPayloadForTest("p2", `{"key1": "b"}`), nil)
	require.NoError(t, err)
	quotaExceeded = true

	// more runs than maxRequestFailures: each run stops at its first 429 and
	// leaves every row as it was
	for range 5 {
		policyPatchCalls = 0
		_, err = reconciler.ReconcileProfiles(ctx, "", 0)
		require.NoError(t, err)
		require.Equal(t, 1, policyPatchCalls)
		assertHostProfiles(t, ds, verifiedRows)
	}

	// once the quota recovers, both hosts get both profiles
	quotaExceeded = false
	policyVersion = 2
	policyPatchCalls = 0
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, 2, policyPatchCalls)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
	})
}

func testDevicePatchQuotaErrorsAreRetried(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	var policyPatchCalls, devicePatchCalls int
	quotaExceeded := true
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, _ string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policyPatchCalls++
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, _ string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		devicePatchCalls++
		if quotaExceeded {
			return nil, &googleapi.Error{Code: http.StatusTooManyRequests, Message: "Quota exceeded"}
		}
		return device, nil
	}

	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileForTest("p1"), nil)
	require.NoError(t, err)

	for range 5 {
		policyPatchCalls, devicePatchCalls = 0, 0
		_, err = reconciler.ReconcileProfiles(ctx, "", 0)
		require.NoError(t, err)
		require.Equal(t, 1, policyPatchCalls)
		require.Equal(t, 1, devicePatchCalls)
		assertHostProfiles(t, ds, nil)
	}

	quotaExceeded = false
	policyPatchCalls, devicePatchCalls = 0, 0
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, 2, policyPatchCalls)
	require.Equal(t, 2, devicePatchCalls)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
	})
}

func testQuotaErrorKeepsReconcileCursor(t *testing.T, ds fleet.Datastore, client *mock.Client, _ *profileReconciler) {
	ctx := t.Context()

	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	origAndroidEnabled := appConfig.MDM.AndroidEnabledAndConfigured
	appConfig.MDM.AndroidEnabledAndConfigured = true
	require.NoError(t, ds.SaveAppConfig(ctx, appConfig))
	t.Cleanup(func() {
		appConfig.MDM.AndroidEnabledAndConfigured = origAndroidEnabled
		require.NoError(t, ds.SaveAppConfig(context.WithoutCancel(ctx), appConfig))
	})

	quotaExceeded := true
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, _ string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		if quotaExceeded {
			return nil, &googleapi.Error{Code: http.StatusTooManyRequests, Message: "Quota exceeded"}
		}
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, _ string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	_, err = ds.NewMDMAndroidConfigProfile(ctx, *androidProfileForTest("p1"), nil)
	require.NoError(t, err)

	cursorDS := &reconcileCursorDatastore{Datastore: ds}
	reconcile := func() {
		err := ReconcileProfilesWithClient(ctx, cursorDS, slog.New(slog.DiscardHandler), "", client, config.AndroidAgentConfig{
			Package:       "com.fleetdm.agent",
			SigningSHA256: "abc123def456",
		}, 1, nil)
		require.NoError(t, err)
	}

	// the stopped batch is retried from the same cursor
	reconcile()
	require.Empty(t, cursorDS.cursor)

	// once sent, the cursor moves past the batch
	quotaExceeded = false
	reconcile()
	require.Equal(t, min(h1.UUID, h2.UUID), cursorDS.cursor)
}

func testQuotaErrorResumesAfterSentHosts(t *testing.T, ds fleet.Datastore, client *mock.Client, _ *profileReconciler) {
	ctx := t.Context()

	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	origAndroidEnabled := appConfig.MDM.AndroidEnabledAndConfigured
	appConfig.MDM.AndroidEnabledAndConfigured = true
	require.NoError(t, ds.SaveAppConfig(ctx, appConfig))
	t.Cleanup(func() {
		appConfig.MDM.AndroidEnabledAndConfigured = origAndroidEnabled
		require.NoError(t, ds.SaveAppConfig(context.WithoutCancel(ctx), appConfig))
	})

	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	firstHost, secondHost := h1, h2
	if secondHost.UUID < firstHost.UUID {
		firstHost, secondHost = secondHost, firstHost
	}

	// only the second host in cursor order hits the quota
	quotaExceeded := true
	var patchedPolicyNames []string
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		patchedPolicyNames = append(patchedPolicyNames, policyName)
		if quotaExceeded && strings.HasSuffix(policyName, secondHost.UUID) {
			return nil, &googleapi.Error{Code: http.StatusTooManyRequests, Message: "Quota exceeded"}
		}
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, _ string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileForTest("p1"), nil)
	require.NoError(t, err)

	cursorDS := &reconcileCursorDatastore{Datastore: ds}
	reconcile := func() {
		err := ReconcileProfilesWithClient(ctx, cursorDS, slog.New(slog.DiscardHandler), "", client, config.AndroidAgentConfig{
			Package:       "com.fleetdm.agent",
			SigningSHA256: "abc123def456",
		}, 0, nil)
		require.NoError(t, err)
	}

	// the first host is sent and saved, the second is left as it was, and the
	// next run resumes after the first host
	reconcile()
	require.Len(t, patchedPolicyNames, 2)
	require.Equal(t, firstHost.UUID, cursorDS.cursor)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: firstHost.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
	})

	quotaExceeded = false
	patchedPolicyNames = nil
	reconcile()
	require.Len(t, patchedPolicyNames, 1)
	require.True(t, strings.HasSuffix(patchedPolicyNames[0], secondHost.UUID))
	require.Empty(t, cursorDS.cursor)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: firstHost.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: secondHost.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
	})
}

// reconcileCursorDatastore keeps the reconcile cursor in memory, since the
// MySQL datastore leaves it to the Redis wrapper.
type reconcileCursorDatastore struct {
	fleet.Datastore
	cursor string
}

func (d *reconcileCursorDatastore) GetMDMAndroidReconcileCursor(context.Context) (string, error) {
	return d.cursor, nil
}

func (d *reconcileCursorDatastore) SetMDMAndroidReconcileCursor(_ context.Context, cursor string) error {
	d.cursor = cursor
	return nil
}

func testRejectedProfileRedeliveredAfterFixAndPolicyReset(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	rejectPatches := true
	var patchedPolicyNames []string
	var lastMaxTimeToLock int64
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		if rejectPatches {
			return nil, &googleapi.Error{Code: http.StatusBadRequest, Message: "policyEnforcementRules[0] must have a block action and a wipe action."}
		}
		patchedPolicyNames = append(patchedPolicyNames, policyName)
		lastMaxTimeToLock = policy.MaximumTimeToLock
		policy.Version = policy.MaximumTimeToLock
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	h1PolicyName := fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), h1.UUID)
	h2PolicyName := fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), h2.UUID)

	p1 := androidProfileWithPayloadForTest("p1", `{"maximumTimeToLock": "1"}`)
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)

	// Google rejects the policy until the profile is marked failed.
	for range 4 {
		_, err = reconciler.ReconcileProfiles(ctx, "", 0)
		require.NoError(t, err)
	}
	for _, h := range []*fleet.AndroidHost{h1, h2} {
		profs, err := ds.GetHostMDMAndroidProfiles(ctx, h.UUID)
		require.NoError(t, err)
		require.Len(t, profs, 1)
		require.NotNil(t, profs[0].Status)
		require.Equal(t, fleet.MDMDeliveryFailed, *profs[0].Status)
	}
	require.Empty(t, patchedPolicyNames)

	// The admin fixes the profile through a batch set (GitOps); the fixed content is
	// re-delivered without any other change.
	rejectPatches = false
	_, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil, nil, []*fleet.MDMAndroidConfigProfile{
		{ProfileUUID: p1.ProfileUUID, Name: p1.Name, RawJSON: []byte(`{"maximumTimeToLock": "2"}`)},
	}, nil)
	require.NoError(t, err)
	p1Checksum := getAndroidProfileChecksum(t, ds, p1.ProfileUUID)

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{h1PolicyName, h2PolicyName}, patchedPolicyNames)
	require.EqualValues(t, 2, lastMaxTimeToLock)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
	})

	// Both hosts verify the policy.
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), Checksum: p1Checksum},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), Checksum: p1Checksum},
	})
	require.NoError(t, err)
	patchedPolicyNames = nil
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Empty(t, patchedPolicyNames)

	// h1 re-enrolls and the setup experience replaces its policy, so its profiles are sent
	// again even though their content did not change; h2 is left alone.
	err = ds.ResetMDMAndroidHostProfilesForRedelivery(ctx, h1.UUID)
	require.NoError(t, err)
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, []string{h1PolicyName}, patchedPolicyNames)
	require.EqualValues(t, 2, lastMaxTimeToLock)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2), PolicyRequestUUID: new(""), DeviceRequestUUID: new("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(2)},
	})
}

// The setup experience can replace a host's policy and reset its profile rows while the
// reconciler is still sending the batch the host is part of. The reconciler must not overwrite
// that reset with the state it sent before the policy was replaced.
func testPolicyResetDuringBatchIsNotOverwritten(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	h1PolicyName := fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), h1.UUID)

	var version int64
	var patchedPolicyNames []string
	resetDuringPatch := true
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		patchedPolicyNames = append(patchedPolicyNames, policyName)
		version++
		policy.Version = version
		if resetDuringPatch && policyName == h1PolicyName {
			// the setup experience replaces h1's policy right after this patch
			version++
			require.NoError(t, ds.ResetMDMAndroidHostProfilesForRedelivery(ctx, h1.UUID))
		}
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileWithPayloadForTest("p1", `{"maximumTimeToLock": "1"}`), nil)
	require.NoError(t, err)
	// the hosts already had the profile; a status NULL row is what brings them into the batch
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, OperationType: fleet.MDMOperationTypeInstall},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, OperationType: fleet.MDMOperationTypeInstall},
	})
	require.NoError(t, err)
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm_android_profiles SET updated_at = NOW(6) - INTERVAL 1 HOUR`)
		return err
	})

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Len(t, patchedPolicyNames, 2)

	// h1 keeps its reset, h2 is written normally
	rowFor := func(hostUUID string) (status *fleet.MDMDeliveryStatus, includedInPolicyVersion *int) {
		mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
			return q.QueryRowxContext(ctx, `SELECT status, included_in_policy_version FROM host_mdm_android_profiles
				WHERE host_uuid = ? AND profile_uuid = ?`, hostUUID, p1.ProfileUUID).Scan(&status, &includedInPolicyVersion)
		})
		return status, includedInPolicyVersion
	}
	status, included := rowFor(h1.UUID)
	assert.Nil(t, status)
	assert.Nil(t, included)
	status, included = rowFor(h2.UUID)
	require.NotNil(t, status)
	assert.Equal(t, fleet.MDMDeliveryPending, *status)
	assert.NotNil(t, included)

	// the next run sends h1's profiles again, into the replaced policy
	resetDuringPatch = false
	patchedPolicyNames = nil
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, []string{h1PolicyName}, patchedPolicyNames)
	profs, err := ds.GetHostMDMAndroidProfiles(ctx, h1.UUID)
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.NotNil(t, profs[0].Status)
	require.Equal(t, fleet.MDMDeliveryPending, *profs[0].Status)
}

// Same as testPolicyResetDuringBatchIsNotOverwritten, for a newly enrolled host that has no
// profile rows yet when its policy is replaced.
func testPolicyResetDuringFirstDeliveryIsNotOverwritten(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	h1 := createAndroidHost(t, ds, 1)
	h1PolicyName := fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), h1.UUID)

	var version int64
	var patchedPolicyNames []string
	resetDuringPatch := true
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		patchedPolicyNames = append(patchedPolicyNames, policyName)
		version++
		policy.Version = version
		if resetDuringPatch {
			version++
			require.NoError(t, ds.ResetMDMAndroidHostProfilesForRedelivery(ctx, h1.UUID))
		}
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}
	_, err := ds.NewMDMAndroidConfigProfile(ctx, *androidProfileWithPayloadForTest("p1", `{"maximumTimeToLock": "1"}`), nil)
	require.NoError(t, err)

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, []string{h1PolicyName}, patchedPolicyNames)

	// nothing a status report for the replaced policy could verify
	profs, err := ds.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersion(ctx, h1.UUID, version)
	require.NoError(t, err)
	require.Empty(t, profs)

	// the next run sends the profiles into the replaced policy
	resetDuringPatch = false
	patchedPolicyNames = nil
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, []string{h1PolicyName}, patchedPolicyNames)
	profs, err = ds.ListHostMDMAndroidProfilesPendingOrFailedInstallWithVersion(ctx, h1.UUID, version)
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.EqualValues(t, version, *profs[0].IncludedInPolicyVersion)
}

func testHostsWithAddRemoveUpdateProfiles(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		// use the received maximumTimeToLock value as the version to simplify testing
		policy.Version = policy.MaximumTimeToLock
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// create a couple hosts and a non-android one to ensure no unwanted side-effects
	h1 := createAndroidHost(t, ds, 1)
	h2 := createAndroidHost(t, ds, 2)
	createNonAndroidHost(t, ds, 3)

	// add a first android profile
	p1 := androidProfileWithPayloadForTest("p1", `{"maximumTimeToLock": "1"}`)
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)
	p1Checksum := getAndroidProfileChecksum(t, ds, p1.ProfileUUID)

	// profiles get delivered
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(1), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// mark as verified (it will clear the request uuids, but that's not critical
	// for this test)
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), Checksum: p1Checksum},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(1), Checksum: p1Checksum},
	})
	require.NoError(t, err)

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// Update p1, will now have version 3
	p1.RawJSON = []byte(`{"maximumTimeToLock": "3"}`)
	_, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil, nil, []*fleet.MDMAndroidConfigProfile{
		{ProfileUUID: p1.ProfileUUID, Name: p1.Name, RawJSON: p1.RawJSON},
	}, nil)
	require.NoError(t, err)

	// that batch-set operation, at the service level, also nulls the status and included version
	// of the affected hosts.
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: nil, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: nil},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: nil, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: nil},
	})
	require.NoError(t, err)

	// profile gets re-delivered
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(3), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(3), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// add a second android profile
	p2 := androidProfileWithPayloadForTest("p2", `{"maximumTimeToLock": "4"}`)
	p2, err = ds.NewMDMAndroidConfigProfile(ctx, *p2, nil)
	require.NoError(t, err)
	p2Checksum := getAndroidProfileChecksum(t, ds, p2.ProfileUUID)

	// profiles get re-delivered
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(4), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(4), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(4), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(4), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// mark as verified the ones not failed (it will clear the request uuids, but
	// that's not critical for this test)
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(4), Checksum: p2Checksum},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(4), Checksum: p2Checksum},
	})
	require.NoError(t, err)

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// delete profile p1
	err = ds.DeleteMDMAndroidConfigProfile(ctx, p1.ProfileUUID)
	require.NoError(t, err)

	// update the patch policy mock to return a higher version
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = 5
		return policy, nil
	}

	// profiles get re-delivered
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	// p1 marked as pending removal
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeRemove, IncludedInPolicyVersion: ptr.Int(5), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(5), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p1.ProfileUUID, ProfileName: p1.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeRemove, IncludedInPolicyVersion: ptr.Int(5), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(5), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)

	// mark as verified (it will clear the request uuids, but that's not critical
	// for this test)
	err = ds.BulkUpsertMDMAndroidHostProfiles(ctx, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(5), Checksum: p2Checksum},
		{HostUUID: h2.UUID, ProfileUUID: p2.ProfileUUID, ProfileName: p2.Name, Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: new(5), Checksum: p2Checksum},
	})
	require.NoError(t, err)

	// manually delete the p1 removal entries, simulating the verification
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_android_profiles WHERE profile_uuid = ?`, p1.ProfileUUID)
		return err
	})

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func testHostsWithLabelProfiles(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	// create some labels
	linclAny, err := ds.NewLabel(ctx, &fleet.Label{Name: "inclany-1", Query: "select 1"})
	require.NoError(t, err)
	linclAll, err := ds.NewLabel(ctx, &fleet.Label{Name: "inclall-1", Query: "select 1"})
	require.NoError(t, err)
	lexclAny, err := ds.NewLabel(ctx, &fleet.Label{Name: "exclude-1", Query: "select 1"})
	require.NoError(t, err)

	// make this test in a team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "t1"})
	require.NoError(t, err)

	// create a couple hosts and a non-android one to ensure no unwanted side-effects
	h1 := createAndroidHostInTeam(t, ds, 1, &tm.ID)
	h2 := createAndroidHostInTeam(t, ds, 2, &tm.ID)
	createNonAndroidHost(t, ds, 3)

	// create profiles based on each label, and one with no label
	pNoLabel := androidProfileWithPayloadForTest("pNoLabel", `{"maximumTimeToLock": "1"}`)
	pNoLabel.TeamID = &tm.ID
	pNoLabel, err = ds.NewMDMAndroidConfigProfile(ctx, *pNoLabel, nil)
	require.NoError(t, err)
	pInclAny := androidProfileWithPayloadForTest("pInclAny", `{"maximumTimeToLock": "2"}`, linclAny)
	pInclAny.TeamID = &tm.ID
	pInclAny, err = ds.NewMDMAndroidConfigProfile(ctx, *pInclAny, nil)
	require.NoError(t, err)
	pInclAll := androidProfileWithPayloadForTest("pInclAll", `{"maximumTimeToLock": "3"}`, linclAll)
	pInclAll.TeamID = &tm.ID
	pInclAll, err = ds.NewMDMAndroidConfigProfile(ctx, *pInclAll, nil)
	require.NoError(t, err)
	pExclAny := androidProfileWithPayloadForTest("pExclAny", `{"maximumTimeToLock": "4"}`, lexclAny)
	pExclAny.TeamID = &tm.ID
	pExclAny, err = ds.NewMDMAndroidConfigProfile(ctx, *pExclAny, nil)
	require.NoError(t, err)

	// mock and control the version number, and validate the expected MaximumTimeToLock value
	expectedMaxTimeToLock := int64(1) // will always be this due to pNoLabel always winning the setting
	version := int64(1)
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = version
		require.Equal(t, expectedMaxTimeToLock, policy.MaximumTimeToLock)
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// currently only the no-label profile is applied
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
	})

	// update the last label membership time, so that exclude any can start applying
	h1.LabelUpdatedAt, h1.PolicyUpdatedAt = time.Now().UTC(), time.Now().UTC()
	h2.LabelUpdatedAt, h2.PolicyUpdatedAt = time.Now().UTC(), time.Now().UTC()
	err = ds.UpdateHost(ctx, h1.Host)
	require.NoError(t, err)
	err = ds.UpdateHost(ctx, h2.Host)
	require.NoError(t, err)

	// no-label and exclude any are applied
	version++
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h1.UUID, ProfileUUID: pExclAny.ProfileUUID, ProfileName: pExclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h2.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: pExclAny.ProfileUUID, ProfileName: pExclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
	})

	// make h1 member of inclany and h2 of inclall
	_, _, err = ds.SaveLabel(ctx, linclAny, []uint{h1.Host.ID}, fleet.TeamFilter{})
	require.NoError(t, err)
	_, _, err = ds.SaveLabel(ctx, linclAll, []uint{h2.Host.ID}, fleet.TeamFilter{})
	require.NoError(t, err)

	// no-label, exclude any and the respective include profiles are applied
	version++
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h1.UUID, ProfileUUID: pInclAny.ProfileUUID, ProfileName: pInclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h1.UUID, ProfileUUID: pExclAny.ProfileUUID, ProfileName: pExclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h2.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: pInclAll.ProfileUUID, ProfileName: pInclAll.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h2.UUID, ProfileUUID: pExclAny.ProfileUUID, ProfileName: pExclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
	})

	// make h1 member of exclAny so it stops receiving this profile
	_, _, err = ds.SaveLabel(ctx, lexclAny, []uint{h1.Host.ID}, fleet.TeamFilter{})
	require.NoError(t, err)

	// this only affects h1, h2 version is unchanged
	h2Version := version
	version++
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
	client.EnterprisesPoliciesPatchFuncInvoked = false
	require.True(t, client.EnterprisesDevicesPatchFuncInvoked)
	client.EnterprisesDevicesPatchFuncInvoked = false

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{HostUUID: h1.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h1.UUID, ProfileUUID: pInclAny.ProfileUUID, ProfileName: pInclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h1.UUID, ProfileUUID: pExclAny.ProfileUUID, ProfileName: pExclAny.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeRemove, IncludedInPolicyVersion: ptr.Int(int(version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},

		{HostUUID: h2.UUID, ProfileUUID: pNoLabel.ProfileUUID, ProfileName: pNoLabel.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(h2Version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String("")},
		{HostUUID: h2.UUID, ProfileUUID: pInclAll.ProfileUUID, ProfileName: pInclAll.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(h2Version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
		{HostUUID: h2.UUID, ProfileUUID: pExclAny.ProfileUUID, ProfileName: pExclAny.Name, Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, IncludedInPolicyVersion: ptr.Int(int(h2Version)), PolicyRequestUUID: ptr.String(""), DeviceRequestUUID: ptr.String(""), Detail: `"maximumTimeToLock" isn't applied. It's overridden by another configuration profile.`},
	})

	// run again, nothing to process
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func getAndroidProfileChecksum(t *testing.T, ds fleet.Datastore, profileUUID string) []byte {
	mds := ds.(*mysql.Datastore)
	var checksum []byte
	mysqltest.ExecAdhocSQL(t, mds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &checksum,
			`SELECT checksum FROM mdm_android_configuration_profiles WHERE profile_uuid = ?`, profileUUID)
	})
	return checksum
}

func assertHostProfiles(t *testing.T, ds fleet.Datastore, hostProfiles []*fleet.MDMAndroidProfilePayload) {
	ctx := t.Context()
	mds := ds.(*mysql.Datastore)
	var got []*fleet.MDMAndroidProfilePayload
	mysqltest.ExecAdhocSQL(t, mds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &got, `SELECT host_uuid, status, operation_type, detail, profile_uuid, profile_name,
			policy_request_uuid, device_request_uuid, request_fail_count, included_in_policy_version
		FROM host_mdm_android_profiles`)
	})

	// for policy and device request UUIDs, we just check NULL vs non-NULL
	for _, hp := range got {
		if hp.PolicyRequestUUID != nil {
			hp.PolicyRequestUUID = ptr.String("")
		}
		if hp.DeviceRequestUUID != nil {
			hp.DeviceRequestUUID = ptr.String("")
		}
	}
	for _, hp := range hostProfiles {
		if hp.PolicyRequestUUID != nil {
			hp.PolicyRequestUUID = ptr.String("")
		}
		if hp.DeviceRequestUUID != nil {
			hp.DeviceRequestUUID = ptr.String("")
		}
	}
	require.ElementsMatch(t, hostProfiles, got)
}

func createAndroidHost(t *testing.T, ds fleet.Datastore, suffixID int) *fleet.AndroidHost {
	return createAndroidHostInTeam(t, ds, suffixID, nil)
}

func createAndroidHostInTeam(t *testing.T, ds fleet.Datastore, suffixID int, teamID *uint) *fleet.AndroidHost {
	hostUUID := uuid.NewString()
	host := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       fmt.Sprintf("hostname%d", suffixID),
			ComputerName:   fmt.Sprintf("computer_name%d", suffixID),
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          fmt.Sprintf("build%d", suffixID),
			Memory:         1024,
			HardwareSerial: uuid.NewString(),
			UUID:           hostUUID,
			TeamID:         teamID,
		},
		Device: &android.Device{
			DeviceID:             strings.ReplaceAll(uuid.NewString(), "-", ""), // Remove dashes to fit in VARCHAR(37)
			EnterpriseSpecificID: ptr.String(hostUUID),
			AppliedPolicyID:      ptr.String("1"),
			LastPolicySyncTime:   ptr.Time(time.Now().Add(-time.Hour)), // 1 hour ago
		},
	}
	host.SetNodeKey(*host.Device.EnterpriseSpecificID)
	_, err := ds.NewAndroidHost(context.Background(), host, false)
	require.NoError(t, err)

	return host
}

// applyHostSpecificPolicy records that the host's device applied its host-specific policy.
func applyHostSpecificPolicy(t *testing.T, ds fleet.Datastore, host *fleet.AndroidHost) {
	host.Device.AppliedPolicyID = &host.Host.UUID
	require.NoError(t, ds.UpdateAndroidHost(t.Context(), host, false, false))
}

func createNonAndroidHost(t *testing.T, ds fleet.Datastore, suffixID int) *fleet.Host {
	hostUUID := uuid.NewString()
	host := &fleet.Host{
		Hostname:       fmt.Sprintf("hostname%d", suffixID),
		ComputerName:   fmt.Sprintf("computer_name%d", suffixID),
		Platform:       "darwin",
		OSVersion:      "macOS 14",
		Build:          fmt.Sprintf("build%d", suffixID),
		Memory:         1024,
		HardwareSerial: uuid.NewString(),
		UUID:           hostUUID,
	}
	host, err := ds.NewHost(context.Background(), host)
	require.NoError(t, err)

	return host
}

func androidProfileForTest(name string, labels ...*fleet.Label) *fleet.MDMAndroidConfigProfile {
	payload := `{
		"maximumTimeToLock": "1234"
	}`
	return androidProfileWithPayloadForTest(name, payload, labels...)
}

func androidProfileWithPayloadForTest(name, payload string, labels ...*fleet.Label) *fleet.MDMAndroidConfigProfile {
	profile := &fleet.MDMAndroidConfigProfile{
		RawJSON: []byte(payload),
		Name:    name,
	}

	for _, l := range labels {
		switch {
		case strings.HasPrefix(l.Name, "exclude-"):
			profile.LabelsExcludeAny = append(profile.LabelsExcludeAny, fleet.ConfigurationProfileLabel{LabelName: l.Name, LabelID: l.ID})
		case strings.HasPrefix(l.Name, "inclany-"):
			profile.LabelsIncludeAny = append(profile.LabelsIncludeAny, fleet.ConfigurationProfileLabel{LabelName: l.Name, LabelID: l.ID})
		default:
			profile.LabelsIncludeAll = append(profile.LabelsIncludeAll, fleet.ConfigurationProfileLabel{LabelName: l.Name, LabelID: l.ID})
		}
	}

	return profile
}

func testCertificateTemplates(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test-team"})
	require.NoError(t, err)

	// insert enroll secret for team
	err = ds.ApplyEnrollSecrets(ctx, &team.ID,
		[]*fleet.EnrollSecret{
			{Secret: "secret", TeamID: &team.ID},
		},
	)
	require.NoError(t, err)

	// Create a test certificate authority
	var caID uint
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)
	caID = ca.ID

	// Create certificate templates
	template1 := &fleet.CertificateTemplate{
		Name:                   "cert-template-1",
		TeamID:                 team.ID,
		CertificateAuthorityID: caID,
		SubjectName:            "CN=Test Certificate 1",
	}
	_, err = ds.CreateCertificateTemplate(ctx, template1)
	require.NoError(t, err)

	template2 := &fleet.CertificateTemplate{
		Name:                   "cert-template-2",
		TeamID:                 team.ID,
		CertificateAuthorityID: caID,
		SubjectName:            "CN=Test Certificate 2",
	}
	_, err = ds.CreateCertificateTemplate(ctx, template2)
	require.NoError(t, err)

	// Create Android hosts in the team
	host1 := createAndroidHostInTeam(t, ds, 1, &team.ID)
	applyHostSpecificPolicy(t, ds, host1)
	host2 := createAndroidHostInTeam(t, ds, 2, &team.ID)
	applyHostSpecificPolicy(t, ds, host2)
	// still on the default policy, so its host-specific policy may not exist in AMAPI yet
	defaultPolicyHost := createAndroidHostInTeam(t, ds, 3, &team.ID)

	// Add host certificate templates for host 2 with 'delivered' status to exclude it from processing
	// (only 'pending' status templates are picked up by reconcileCertificateTemplates)
	var certificateTemplateIDs []uint
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		query := `
			SELECT id
			FROM certificate_templates
			WHERE team_id = ?
			ORDER BY id
		`
		err := sqlx.SelectContext(ctx, q, &certificateTemplateIDs, query, team.ID)
		require.NoError(t, err)

		for _, certTemplateID := range certificateTemplateIDs {
			_, err = q.ExecContext(ctx,
				"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge_encrypted, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
				host2.UUID,
				certTemplateID,
				mustEncryptChallenge(t, "challenge"),
				fleet.CertificateTemplateDelivered,
				fleet.MDMOperationTypeInstall,
				fmt.Sprintf("Cert Template %d", certTemplateID),
			)
			require.NoError(t, err)
		}

		return nil
	})

	// Create pending certificate templates for host1 (this is what triggers processing)
	for _, certTemplateID := range certificateTemplateIDs {
		_, err = ds.CreatePendingCertificateTemplatesForExistingHosts(ctx, certTemplateID, team.ID)
		require.NoError(t, err)
	}

	// Get app config for server URL
	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	appConfig.ServerSettings.ServerURL = "https://fleet.example.com"
	err = ds.SaveAppConfig(ctx, appConfig)
	require.NoError(t, err)

	// addFleetAgentToAndroidPolicy calls EnterprisesPoliciesModifyPolicyApplications
	// easier to mock that than the addFleetAgentToAndroidPolicy
	var capturedPolicyName string
	var capturedPolicies []*androidmanagement.ApplicationPolicy
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		capturedPolicyName = policyName
		capturedPolicies = policies
		return &androidmanagement.Policy{}, nil
	}

	err = reconciler.reconcileCertificateTemplates(ctx)
	require.NoError(t, err)

	// verify host1 is targetted by the api call
	require.True(t, client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked)
	require.Equal(t, fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), host1.Host.UUID), capturedPolicyName)

	// the host still on the default policy is left pending for the setup experience to deliver
	var defaultPolicyHostStatuses []string
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &defaultPolicyHostStatuses,
			`SELECT status FROM host_certificate_templates WHERE host_uuid = ?`, defaultPolicyHost.Host.UUID)
	})
	require.Equal(t, []string{string(fleet.CertificateTemplatePending), string(fleet.CertificateTemplatePending)}, defaultPolicyHostStatuses)
	require.Len(t, capturedPolicies, 1)

	// Verify the managed configuration contains certificate template IDs with status and operation
	var managedConfig android.AgentManagedConfiguration
	err = json.Unmarshal(capturedPolicies[0].ManagedConfiguration, &managedConfig)
	require.NoError(t, err)
	require.Len(t, managedConfig.CertificateTemplateIDs, 2)
	for _, certTemplate := range managedConfig.CertificateTemplateIDs {
		require.Contains(t, certificateTemplateIDs, certTemplate.ID)
		// When sent to API, templates are in "delivering" status (transition to "delivered" happens after API success)
		require.EqualValues(t, fleet.CertificateTemplateDelivering, certTemplate.Status)
		require.EqualValues(t, fleet.MDMOperationTypeInstall, certTemplate.Operation)
	}

	// Verify that host_certificate_template records were created with delivered status
	var host1CertTemplates []struct {
		HostUUID              string `db:"host_uuid"`
		CertificateTemplateID uint   `db:"certificate_template_id"`
		FleetChallenge        []byte `db:"fleet_challenge_encrypted"`
		Status                string `db:"status"`
	}
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		query := `
			SELECT host_uuid, certificate_template_id, fleet_challenge_encrypted, status
			FROM host_certificate_templates
			WHERE host_uuid = ?
			ORDER BY certificate_template_id
		`
		return sqlx.SelectContext(ctx, q, &host1CertTemplates, query, host1.Host.UUID)
	})
	require.Len(t, host1CertTemplates, 2)

	for _, hct := range host1CertTemplates {
		require.Equal(t, host1.Host.UUID, hct.HostUUID)
		// Challenge is created on-demand when device fetches the certificate, so it's nil here
		require.Nil(t, hct.FleetChallenge)
		require.EqualValues(t, fleet.CertificateTemplateDelivered, hct.Status)
	}

	client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked = false

	// Run reconciliation again - should not create duplicate records or make API calls
	err = reconciler.reconcileCertificateTemplates(ctx)
	require.NoError(t, err)

	// Verify the API was NOT called again
	require.False(t, client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked)

	// no duplicate records were created
	var countHost1 int
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		query := `SELECT COUNT(*) FROM host_certificate_templates WHERE host_uuid = ?`
		return sqlx.GetContext(ctx, q, &countHost1, query, host1.Host.UUID)
	})
	require.Equal(t, 2, countHost1)
}

// testCertificateTemplatesHeldUntilHostPolicyApplied verifies that a newly enrolled host, whose
// device is still on the default policy, gets its profiles but not its certificates: its
// host-specific policy may not exist in AMAPI yet, and the setup experience delivers them.
func testCertificateTemplatesHeldUntilHostPolicyApplied(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test-team"})
	require.NoError(t, err)
	err = ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: "secret", TeamID: &team.ID}})
	require.NoError(t, err)
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      new("Test SCEP CA"),
		URL:       new("http://localhost:8080/scep"),
		Challenge: new("test-challenge"),
	})
	require.NoError(t, err)
	certTemplate, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "cert-template",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Test Certificate",
	})
	require.NoError(t, err)

	host := createAndroidHostInTeam(t, ds, 1, &team.ID)

	profile := androidProfileForTest("p1")
	profile.TeamID = &team.ID
	_, err = ds.NewMDMAndroidConfigProfile(ctx, *profile, nil)
	require.NoError(t, err)

	_, err = ds.CreatePendingCertificateTemplatesForExistingHosts(ctx, certTemplate.ID, team.ID)
	require.NoError(t, err)

	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	appConfig.ServerSettings.ServerURL = "https://fleet.example.com"
	err = ds.SaveAppConfig(ctx, appConfig)
	require.NoError(t, err)

	hostPolicyName := fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), host.Host.UUID)
	var calls []string
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		calls = append(calls, "patch "+policyName)
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		calls = append(calls, "modify applications "+policyName)
		return &androidmanagement.Policy{}, nil
	}

	certStatuses := func() []string {
		var statuses []string
		mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &statuses, `SELECT status FROM host_certificate_templates WHERE host_uuid = ?`, host.Host.UUID)
		})
		return statuses
	}

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, []string{"patch " + hostPolicyName}, calls)
	require.Equal(t, []string{string(fleet.CertificateTemplatePending)}, certStatuses())

	// once the device reports its host-specific policy, the next pass delivers the certificate
	applyHostSpecificPolicy(t, ds, host)
	calls = nil
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)
	require.Equal(t, []string{"modify applications " + hostPolicyName}, calls)
	require.Equal(t, []string{string(fleet.CertificateTemplateDelivered)}, certStatuses())
}

// testBuildAndSendFleetAgentConfigForEnrollment tests the enrollment flow where we send
// the Fleet agent config to hosts even if they don't have certificate templates to install.
// This is needed when new hosts are enrolling to receive the Fleet app.
func testBuildAndSendFleetAgentConfigForEnrollment(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "enrollment-test-team"})
	require.NoError(t, err)

	// Insert enroll secret for team
	err = ds.ApplyEnrollSecrets(ctx, &team.ID,
		[]*fleet.EnrollSecret{
			{Secret: "enroll-secret", TeamID: &team.ID},
		},
	)
	require.NoError(t, err)

	// Get app config for server URL
	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	appConfig.ServerSettings.ServerURL = "https://fleet.example.com"
	err = ds.SaveAppConfig(ctx, appConfig)
	require.NoError(t, err)

	// Create Android host in the team (no certificate templates)
	host := createAndroidHostInTeam(t, ds, 100, &team.ID)

	// Track API calls
	var capturedPolicyName string
	var capturedPolicies []*androidmanagement.ApplicationPolicy
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		capturedPolicyName = policyName
		capturedPolicies = policies
		return &androidmanagement.Policy{}, nil
	}

	// Create service and call BuildAndSendFleetAgentConfig with skipHostsWithoutNewCerts=false
	// This simulates the enrollment flow from software_worker.go
	svc := &Service{
		logger:           slog.New(slog.DiscardHandler),
		fleetDS:          ds,
		ds:               ds.(fleet.AndroidDatastore),
		androidAPIClient: client,
		androidAgentConfig: config.AndroidAgentConfig{
			Package:       "com.fleetdm.agent",
			SigningSHA256: "abc123def456",
		},
	}

	// Call with skipHostsWithoutNewCerts=false (enrollment scenario)
	err = svc.BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, false)
	require.NoError(t, err)

	// Verify the API was called for the host even without certificate templates
	require.True(t, client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked)
	require.Equal(t, fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), host.Host.UUID), capturedPolicyName)
	require.Len(t, capturedPolicies, 1)

	// Verify the managed configuration was sent without certificate template IDs
	var managedConfig android.AgentManagedConfiguration
	err = json.Unmarshal(capturedPolicies[0].ManagedConfiguration, &managedConfig)
	require.NoError(t, err)
	require.Empty(t, managedConfig.CertificateTemplateIDs)
	require.Equal(t, "https://fleet.example.com", managedConfig.ServerURL)
	require.Equal(t, host.Host.UUID, managedConfig.HostUUID)
	require.Equal(t, "enroll-secret", managedConfig.EnrollSecret)

	// Reset the invocation flag
	client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked = false

	// Now test with skipHostsWithoutNewCerts=true (reconciliation scenario)
	// The host should be skipped since it has no pending certificate templates
	err = svc.BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, true)
	require.NoError(t, err)

	// Verify the API was NOT called since we're skipping hosts without new certs
	require.False(t, client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked)
}

func testBuildAndSendFleetAgentConfigSavesTheAgentInstall(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "agent-install-team"})
	require.NoError(t, err)
	err = ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: "agent-install-secret", TeamID: &team.ID}})
	require.NoError(t, err)
	host := createAndroidHostInTeam(t, ds, 400, &team.ID)
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		return &androidmanagement.Policy{Version: 7}, nil
	}
	svc := &Service{
		logger:           slog.New(slog.DiscardHandler),
		fleetDS:          ds,
		ds:               ds.(fleet.AndroidDatastore),
		androidAPIClient: client,
		androidAgentConfig: config.AndroidAgentConfig{
			Package:       "com.fleetdm.agent",
			SigningSHA256: "abc123def456",
		},
	}

	// send the host's Fleet agent configuration, the agent's install should be saved as pending in policy version 7
	err = svc.BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, false)
	require.NoError(t, err)
	installsByHostID, err := ds.ListHostAndroidSoftwareInstalls(ctx, []uint{host.Host.ID})
	require.NoError(t, err)
	agentInstall := installsByHostID[host.Host.ID]["com.fleetdm.agent"]
	require.NotNil(t, agentInstall)
	require.Equal(t, android.AppStatusForceInstalled, agentInstall.InstallType)
	require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, agentInstall.Status)
	require.Equal(t, new(int64(7)), agentInstall.InPolicyVersion)
}

func testBuildFleetAgentConfigWithOneTimeEnrollSecrets(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "one-time-secret-team"})
	require.NoError(t, err)
	require.NoError(t, ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: "shared-team-secret", TeamID: &team.ID}})) // nolint:gosec // test value
	host := createAndroidHostInTeam(t, ds, 500, &team.ID)

	var sentSecrets []string
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		require.Len(t, policies, 1)
		var managedConfig android.AgentManagedConfiguration
		require.NoError(t, json.Unmarshal(policies[0].ManagedConfiguration, &managedConfig))
		sentSecrets = append(sentSecrets, managedConfig.EnrollSecret)
		return &androidmanagement.Policy{}, nil
	}
	newSvc := func(oneTimeEnrollSecrets bool) *Service {
		return &Service{
			logger:           slog.New(slog.DiscardHandler),
			fleetDS:          ds,
			ds:               ds.(fleet.AndroidDatastore),
			androidAPIClient: client,
			androidAgentConfig: config.AndroidAgentConfig{
				Package:       "com.fleetdm.agent",
				SigningSHA256: "abc123def456",
			},
			oneTimeEnrollSecrets: oneTimeEnrollSecrets,
		}
	}
	policySecret := func(svc *Service) string {
		policy, err := svc.BuildFleetAgentApplicationPolicy(ctx, host.Host.UUID)
		require.NoError(t, err)
		require.NotNil(t, policy)
		var managedConfig android.AgentManagedConfiguration
		require.NoError(t, json.Unmarshal(policy.ManagedConfiguration, &managedConfig))
		return managedConfig.EnrollSecret
	}

	svc := newSvc(true)
	require.NoError(t, svc.BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, false))
	require.Len(t, sentSecrets, 1)
	secret := sentSecrets[0]
	require.NotEqual(t, "shared-team-secret", secret)
	row, err := ds.GetHostOneTimeEnrollSecret(ctx, secret)
	require.NoError(t, err)
	require.Equal(t, host.Host.ID, *row.HostID)
	require.Equal(t, "android", row.Platform)

	// Every path that builds the configuration carries the same secret until the agent uses it.
	require.Equal(t, secret, policySecret(svc))

	_, err = ds.EnrollOrbit(ctx,
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: host.Host.UUID, HardwareSerial: host.Host.UUID, Platform: "android"}),
		fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		fleet.WithEnrollOrbitOneTimeEnrollSecret(row.ID),
	)
	require.NoError(t, err)
	fresh := policySecret(svc)
	require.NotEqual(t, secret, fresh)
	require.NotEqual(t, "shared-team-secret", fresh)

	// Switch off: the fleet's shared secret, as before.
	require.Equal(t, "shared-team-secret", policySecret(newSvc(false)))
}

func testSendFleetAgentConfigReportsFailures(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "send-failure-team"})
	require.NoError(t, err)
	require.NoError(t, ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: "send-failure-secret", TeamID: &team.ID}})) // nolint:gosec // test value
	host := createAndroidHostInTeam(t, ds, 700, &team.ID)
	amapiErr := errors.New("amapi unavailable")
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		return nil, amapiErr
	}
	svc := reconciler.agentService()

	// The enrollment path tolerates the failure; the resend path reports it so its job is retried.
	require.NoError(t, svc.BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, false))
	require.ErrorIs(t, svc.SendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), host.Host.UUID), amapiErr)

	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type: string(fleet.CATypeCustomSCEPProxy), Name: new("Send failure CA"),
		URL: new("http://localhost:8080/scep"), Challenge: new("test-challenge"),
	})
	require.NoError(t, err)
	template, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name: "send-failure-template", TeamID: team.ID, CertificateAuthorityID: ca.ID, SubjectName: "CN=Test",
	})
	require.NoError(t, err)
	_, err = ds.CreatePendingCertificateTemplatesForExistingHosts(ctx, template.ID, team.ID)
	require.NoError(t, err)
	templateStatuses := func(t *testing.T) []string {
		var statuses []string
		mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &statuses, `SELECT status FROM host_certificate_templates WHERE host_uuid = ?`, host.Host.UUID)
		})
		return statuses
	}

	t.Run("a failed send with certificate templates is reported and the templates go back to pending", func(t *testing.T) {
		require.NoError(t, svc.BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, true))
		require.Equal(t, []string{string(fleet.CertificateTemplatePending)}, templateStatuses(t))
		require.ErrorIs(t, svc.SendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), host.Host.UUID), amapiErr)
		require.Equal(t, []string{string(fleet.CertificateTemplatePending)}, templateStatuses(t))
	})

	t.Run("templates go back to pending when the configuration can't be built", func(t *testing.T) {
		// With one-time secrets on, building the configuration mints a secret, which fails for a host that isn't Android.
		reconciler.OneTimeEnrollSecrets = true
		mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET platform = 'darwin' WHERE id = ?`, host.Host.ID)
			return err
		})
		require.Error(t, reconciler.agentService().BuildAndSendFleetAgentConfig(ctx, reconciler.Enterprise.Name(), []string{host.Host.UUID}, true))
		require.Equal(t, []string{string(fleet.CertificateTemplatePending)}, templateStatuses(t))
	})
}

// testReconcilerSendsOneTimeEnrollSecrets covers the reconciler's own paths that build the Fleet agent configuration, which
// must not put the fleet's shared secret back after the Android service sent a one-time one.
func testReconcilerSendsOneTimeEnrollSecrets(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "reconciler-one-time-team"})
	require.NoError(t, err)
	require.NoError(t, ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: "shared-team-secret", TeamID: &team.ID}})) // nolint:gosec // test value
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      new("Test SCEP CA"),
		URL:       new("http://localhost:8080/scep"),
		Challenge: new("test-challenge"),
	})
	require.NoError(t, err)
	template, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name: "cert-template", TeamID: team.ID, CertificateAuthorityID: ca.ID, SubjectName: "CN=Test",
	})
	require.NoError(t, err)
	host := createAndroidHostInTeam(t, ds, 600, &team.ID)
	applyHostSpecificPolicy(t, ds, host)
	_, err = ds.CreatePendingCertificateTemplatesForExistingHosts(ctx, template.ID, team.ID)
	require.NoError(t, err)

	var sentSecret string
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		require.Len(t, policies, 1)
		var managedConfig android.AgentManagedConfiguration
		require.NoError(t, json.Unmarshal(policies[0].ManagedConfiguration, &managedConfig))
		sentSecret = managedConfig.EnrollSecret
		return &androidmanagement.Policy{}, nil
	}

	WithReconcileOneTimeEnrollSecrets(true)(reconciler)
	require.NoError(t, reconciler.reconcileCertificateTemplates(ctx))
	require.True(t, client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked)
	require.NotEmpty(t, sentSecret)
	require.NotEqual(t, "shared-team-secret", sentSecret)
	row, err := ds.GetHostOneTimeEnrollSecret(ctx, sentSecret)
	require.NoError(t, err)
	require.Equal(t, host.Host.ID, *row.HostID)

	// The app list the reconciler sends includes the agent built the same way, with the same secret.
	applications, err := reconciler.buildApplicationsWithAgent(ctx, &androidAppList{host: host.Host})
	require.NoError(t, err)
	require.Len(t, applications, 1)
	var managedConfig android.AgentManagedConfiguration
	require.NoError(t, json.Unmarshal(applications[0].ManagedConfiguration, &managedConfig))
	require.Equal(t, sentSecret, managedConfig.EnrollSecret)
}

// testCertificateTemplatesIncludesExistingVerified tests that when a host has existing
// certificates in various statuses AND a new pending certificate, the agent config sent
// to AMAPI includes ALL certificate templates, not just the new pending one.
func testCertificateTemplatesIncludesExistingVerified(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "existing-cert-test-team"})
	require.NoError(t, err)

	// Insert enroll secret for team
	err = ds.ApplyEnrollSecrets(ctx, &team.ID,
		[]*fleet.EnrollSecret{
			{Secret: "secret", TeamID: &team.ID},
		},
	)
	require.NoError(t, err)

	// Create a test certificate authority
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)

	// Create certificate templates for each status we want to test
	templateVerified := &fleet.CertificateTemplate{
		Name:                   "verified-cert-template",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Verified Certificate",
	}
	verifiedCert, err := ds.CreateCertificateTemplate(ctx, templateVerified)
	require.NoError(t, err)

	templateDelivered := &fleet.CertificateTemplate{
		Name:                   "delivered-cert-template",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Delivered Certificate",
	}
	deliveredCert, err := ds.CreateCertificateTemplate(ctx, templateDelivered)
	require.NoError(t, err)

	templateDelivering := &fleet.CertificateTemplate{
		Name:                   "delivering-cert-template",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Delivering Certificate",
	}
	deliveringCert, err := ds.CreateCertificateTemplate(ctx, templateDelivering)
	require.NoError(t, err)

	templateFailed := &fleet.CertificateTemplate{
		Name:                   "failed-cert-template",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Failed Certificate",
	}
	failedCert, err := ds.CreateCertificateTemplate(ctx, templateFailed)
	require.NoError(t, err)

	templatePending := &fleet.CertificateTemplate{
		Name:                   "pending-cert-template",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=Pending Certificate",
	}
	pendingCert, err := ds.CreateCertificateTemplate(ctx, templatePending)
	require.NoError(t, err)

	// Create an Android host in the team
	host := createAndroidHostInTeam(t, ds, 300, &team.ID)
	applyHostSpecificPolicy(t, ds, host)

	// Insert certificate templates with various statuses
	mysqltest.ExecAdhocSQL(t, ds.(*mysql.Datastore), func(q sqlx.ExtContext) error {
		// Verified status
		_, err := q.ExecContext(ctx,
			"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge_encrypted, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
			host.Host.UUID, verifiedCert.ID, mustEncryptChallenge(t, "verified-challenge"), fleet.CertificateTemplateVerified, fleet.MDMOperationTypeInstall, verifiedCert.Name,
		)
		if err != nil {
			return err
		}

		// Delivered status
		_, err = q.ExecContext(ctx,
			"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge_encrypted, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
			host.Host.UUID, deliveredCert.ID, mustEncryptChallenge(t, "delivered-challenge"), fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeInstall, deliveredCert.Name,
		)
		if err != nil {
			return err
		}

		// Delivering status (from a previous failed run)
		_, err = q.ExecContext(ctx,
			"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge_encrypted, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
			host.Host.UUID, deliveringCert.ID, mustEncryptChallenge(t, "delivering-challenge"), fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeInstall, deliveringCert.Name,
		)
		if err != nil {
			return err
		}

		// Failed status
		_, err = q.ExecContext(ctx,
			"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge_encrypted, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
			host.Host.UUID, failedCert.ID, mustEncryptChallenge(t, "failed-challenge"), fleet.CertificateTemplateFailed, fleet.MDMOperationTypeInstall, failedCert.Name,
		)
		if err != nil {
			return err
		}

		// Pending status (new certificate to be processed)
		_, err = q.ExecContext(ctx,
			"INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, fleet_challenge_encrypted, status, operation_type, name) VALUES (?, ?, ?, ?, ?, ?)",
			host.Host.UUID, pendingCert.ID, nil, fleet.CertificateTemplatePending, fleet.MDMOperationTypeInstall, pendingCert.Name,
		)
		return err
	})

	// Get app config for server URL
	appConfig, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	appConfig.ServerSettings.ServerURL = "https://fleet.example.com"
	err = ds.SaveAppConfig(ctx, appConfig)
	require.NoError(t, err)

	// Track API calls
	var capturedPolicies []*androidmanagement.ApplicationPolicy
	client.EnterprisesPoliciesModifyPolicyApplicationsFunc = func(ctx context.Context, policyName string, policies []*androidmanagement.ApplicationPolicy) (*androidmanagement.Policy, error) {
		capturedPolicies = policies
		return &androidmanagement.Policy{}, nil
	}

	// Run reconciliation
	err = reconciler.reconcileCertificateTemplates(ctx)
	require.NoError(t, err)

	// Verify the API was called
	require.True(t, client.EnterprisesPoliciesModifyPolicyApplicationsFuncInvoked)
	require.Len(t, capturedPolicies, 1)

	// Parse the managed configuration
	var managedConfig android.AgentManagedConfiguration
	err = json.Unmarshal(capturedPolicies[0].ManagedConfiguration, &managedConfig)
	require.NoError(t, err)

	// Agent config should include ALL 5 certificate templates regardless of status
	require.Len(t, managedConfig.CertificateTemplateIDs, 5,
		"Agent config should include all certificate templates (verified, delivered, delivering, failed, and pending)")

	// Verify all certificate template IDs are present with correct status and operation
	templatesByID := make(map[uint]android.AgentCertificateTemplate)
	for _, tmpl := range managedConfig.CertificateTemplateIDs {
		templatesByID[tmpl.ID] = tmpl
	}

	assertCertTemplate := func(certID uint, expectedStatus fleet.CertificateTemplateStatus, expectedOp fleet.MDMOperationType) {
		require.Contains(t, templatesByID, certID)
		require.EqualValues(t, expectedStatus, templatesByID[certID].Status)
		require.EqualValues(t, expectedOp, templatesByID[certID].Operation)
	}

	assertCertTemplate(verifiedCert.ID, fleet.CertificateTemplateVerified, fleet.MDMOperationTypeInstall)
	assertCertTemplate(deliveredCert.ID, fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeInstall)
	assertCertTemplate(deliveringCert.ID, fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeInstall)
	assertCertTemplate(failedCert.ID, fleet.CertificateTemplateFailed, fleet.MDMOperationTypeInstall)
	// Pending certificate transitions to delivering before the API call
	assertCertTemplate(pendingCert.ID, fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeInstall)
}

func testONCWithheldUntilCertVerified(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		policy.Version = 1
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// Create a team with enroll secret
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "onc-test-team"})
	require.NoError(t, err)
	err = ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: "secret", TeamID: &team.ID}})
	require.NoError(t, err)

	// Create a certificate authority and certificate template
	ca, err := ds.NewCertificateAuthority(ctx, &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      new("Test CA"),
		URL:       new("http://localhost:8080/scep"),
		Challenge: new("test-challenge"),
	})
	require.NoError(t, err)

	certTemplate, err := ds.CreateCertificateTemplate(ctx, &fleet.CertificateTemplate{
		Name:                   "wifi-cert",
		TeamID:                 team.ID,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=WiFi Cert",
	})
	require.NoError(t, err)

	// Create an Android host in the team
	host := createAndroidHostInTeam(t, ds, 100, &team.ID)

	// Create a host_certificate_template record in "delivered" status (agent has received it
	// but hasn't completed SCEP enrollment yet). We use "delivered" instead of "pending" to
	// avoid triggering cert template reconciliation (which would try to call AMAPI).
	err = ds.BulkInsertHostCertificateTemplates(ctx, []fleet.HostCertificateTemplate{{
		HostUUID:              host.UUID,
		CertificateTemplateID: certTemplate.ID,
		Status:                fleet.CertificateTemplateDelivered,
		OperationType:         fleet.MDMOperationTypeInstall,
		Name:                  certTemplate.Name,
	}})
	require.NoError(t, err)
	mds := ds.(*mysql.Datastore)

	// Create an ONC profile referencing the certificate by alias (= template name)
	oncProfile := androidProfileWithPayloadForTest("onc-wifi", fmt.Sprintf(`{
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
	}`, certTemplate.Name))
	oncProfile.TeamID = &team.ID
	oncProfile, err = ds.NewMDMAndroidConfigProfile(ctx, *oncProfile, nil)
	require.NoError(t, err)

	// Create a non-ONC profile (should always be applied)
	nonONCProfile := androidProfileForTest("camera-policy")
	nonONCProfile.TeamID = &team.ID
	nonONCProfile, err = ds.NewMDMAndroidConfigProfile(ctx, *nonONCProfile, nil)
	require.NoError(t, err)

	// --- Phase 1: cert is pending, ONC should be withheld, non-ONC applied ---
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		// Non-ONC profile is applied normally
		{
			HostUUID: host.UUID, ProfileUUID: nonONCProfile.ProfileUUID, ProfileName: nonONCProfile.Name,
			Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: new(1), RequestFailCount: 0,
			PolicyRequestUUID: new(""), DeviceRequestUUID: new(""),
		},
		// ONC profile is withheld (pending with detail, no policy/device request)
		{
			HostUUID: host.UUID, ProfileUUID: oncProfile.ProfileUUID, ProfileName: oncProfile.Name,
			Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall,
			Detail:           fmt.Sprintf("Waiting for certificate %q to be installed on the host before applying this profile.", certTemplate.Name),
			RequestFailCount: 0,
		},
	})

	// --- Phase 2: transition cert to "verified", ONC should now be applied ---
	mysqltest.ExecAdhocSQL(t, mds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE host_certificate_templates SET status = ? WHERE host_uuid = ? AND certificate_template_id = ?",
			fleet.CertificateTemplateVerified, host.UUID, certTemplate.ID,
		)
		return err
	})

	client.EnterprisesPoliciesPatchFuncInvoked = false
	client.EnterprisesDevicesPatchFuncInvoked = false

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	// Both profiles should now be applied (included in policy, with request UUIDs)
	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{
			HostUUID: host.UUID, ProfileUUID: nonONCProfile.ProfileUUID, ProfileName: nonONCProfile.Name,
			Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: new(1), RequestFailCount: 0,
			PolicyRequestUUID: new(""), DeviceRequestUUID: new(""),
		},
		{
			HostUUID: host.UUID, ProfileUUID: oncProfile.ProfileUUID, ProfileName: oncProfile.Name,
			Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall,
			IncludedInPolicyVersion: new(1), RequestFailCount: 0,
			PolicyRequestUUID: new(""), DeviceRequestUUID: new(""),
		},
	})

	// --- Phase 3: test that ONC is also released on terminal failure ---
	// Reset cert to pending and profile to need re-delivery
	mysqltest.ExecAdhocSQL(t, mds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE host_certificate_templates SET status = ? WHERE host_uuid = ? AND certificate_template_id = ?",
			fleet.CertificateTemplateDelivered, host.UUID, certTemplate.ID,
		)
		return err
	})
	mysqltest.ExecAdhocSQL(t, mds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE host_mdm_android_profiles SET status = NULL WHERE host_uuid = ?",
			host.UUID,
		)
		return err
	})

	// cert is "delivered" (not terminal), ONC should be withheld
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	phase3Profiles, err := ds.GetHostMDMAndroidProfiles(ctx, host.UUID)
	require.NoError(t, err)
	for _, p := range phase3Profiles {
		if p.ProfileUUID == oncProfile.ProfileUUID {
			require.Equal(t, &fleet.MDMDeliveryPending, p.Status)
			require.Contains(t, p.Detail, "Waiting for certificate")
		}
	}

	// Now set cert to "failed" (terminal) and re-reconcile
	mysqltest.ExecAdhocSQL(t, mds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			"UPDATE host_certificate_templates SET status = ? WHERE host_uuid = ? AND certificate_template_id = ?",
			fleet.CertificateTemplateFailed, host.UUID, certTemplate.ID,
		)
		return err
	})
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	// Both profiles applied (cert is terminally failed, ONC released)
	finalProfiles, err := ds.GetHostMDMAndroidProfiles(ctx, host.UUID)
	require.NoError(t, err)
	for _, p := range finalProfiles {
		if p.ProfileUUID == oncProfile.ProfileUUID {
			require.NotContains(t, p.Detail, "Waiting for certificate")
		}
	}
}

// testUnresolvableFleetVarMarksProfileFailed verifies that when a profile
// contains a $FLEET_VAR_HOST_* variable that can't be resolved for a host
// (e.g., missing IDP linkage), the profile is marked as MDMDeliveryFailed
// with an appropriate detail message visible on the host's OS settings page.
func testUnresolvableFleetVarMarksProfileFailed(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// Create a host with no IDP user linked.
	h1 := createAndroidHost(t, ds, 1)

	// Create a profile that references an IDP variable the host can't resolve.
	p1 := androidProfileWithPayloadForTest("wifi-eap", `{"name": "$FLEET_VAR_HOST_END_USER_IDP_USERNAME"}`)
	p1, err := ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)

	// Reconcile — should NOT call AMAPI (no policy to patch) but should
	// persist the profile as failed.
	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{
			HostUUID:      h1.UUID,
			ProfileUUID:   p1.ProfileUUID,
			ProfileName:   p1.Name,
			Status:        &fleet.MDMDeliveryFailed,
			OperationType: fleet.MDMOperationTypeInstall,
			Detail:        fmt.Sprintf("There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_%s.", fleet.FleetVarHostEndUserIDPUsername),
		},
	})

	// AMAPI should NOT have been called — the substitution failure prevents
	// the policy patch.
	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

// Failed-profile mechanism exercised above for an unresolvable $FLEET_VAR_*,
// but taking the $FLEET_HOST_VITAL_ branch of androidVarSubstitutionFailureDetail.
func testMissingCustomHostVitalValueMarksProfileFailed(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()

	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, enterpriseID string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		return policy, nil
	}
	client.EnterprisesDevicesPatchFunc = func(ctx context.Context, name string, device *androidmanagement.Device) (*androidmanagement.Device, error) {
		return device, nil
	}

	// Create a host with no value set for the vital.
	h1 := createAndroidHost(t, ds, 1)

	vital, err := ds.CreateCustomHostVital(ctx, "Asset tag")
	require.NoError(t, err)

	// Create a profile that references the vital.
	p1 := androidProfileWithPayloadForTest("asset-tag-profile", fmt.Sprintf(`{"name": "$%s%d"}`, fleet.CustomHostVitalPrefix, vital.ID))
	p1, err = ds.NewMDMAndroidConfigProfile(ctx, *p1, nil)
	require.NoError(t, err)

	_, err = reconciler.ReconcileProfiles(ctx, "", 0)
	require.NoError(t, err)

	assertHostProfiles(t, ds, []*fleet.MDMAndroidProfilePayload{
		{
			HostUUID:      h1.UUID,
			ProfileUUID:   p1.ProfileUUID,
			ProfileName:   p1.Name,
			Status:        &fleet.MDMDeliveryFailed,
			OperationType: fleet.MDMOperationTypeInstall,
			Detail:        (&fleet.MissingCustomHostVitalValueError{MissingIDs: []uint{vital.ID}, MissingNames: []string{vital.Name}}).Error(),
		},
	})

	require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
	require.False(t, client.EnterprisesDevicesPatchFuncInvoked)
}

func TestAndroidVarSubstitutionFailureDetail(t *testing.T) {
	t.Run("missing custom host vital value", func(t *testing.T) {
		detail, ok := androidVarSubstitutionFailureDetail(&fleet.MissingCustomHostVitalValueError{MissingIDs: []uint{7}})
		require.True(t, ok)
		require.Contains(t, detail, "no value set for this host")
	})

	t.Run("unresolvable Fleet variable with detail", func(t *testing.T) {
		err := &profiles.UnresolvableAndroidAppConfigVarError{FleetVar: "HOST_HARDWARE_SERIAL", Detail: "no serial for this host"}
		detail, ok := androidVarSubstitutionFailureDetail(err)
		require.True(t, ok)
		require.Equal(t, "no serial for this host", detail)
	})

	t.Run("unresolvable Fleet variable without detail falls back to error message", func(t *testing.T) {
		err := &profiles.UnresolvableAndroidAppConfigVarError{FleetVar: "SOME_VAR"}
		detail, ok := androidVarSubstitutionFailureDetail(err)
		require.True(t, ok)
		require.Equal(t, err.Error(), detail)
	})

	t.Run("unrelated error is not handled here", func(t *testing.T) {
		_, ok := androidVarSubstitutionFailureDetail(errors.New("some other error"))
		require.False(t, ok)
	})
}

func TestSubstituteProfileVarsForHostCustomHostVitals(t *testing.T) {
	ctx := t.Context()

	t.Run("skips datastore lookup when no vars or vitals present", func(t *testing.T) {
		ds := new(ds_mock.DataStore)
		profilesContents := map[string]json.RawMessage{
			"prof-1": json.RawMessage(`{"name": "plain"}`),
		}
		got, err := substituteProfileVarsForHost(ctx, ds, "host-uuid-1", profilesContents)
		require.NoError(t, err)
		require.Equal(t, profilesContents, got)
		require.False(t, ds.AndroidHostLiteByHostUUIDFuncInvoked)
	})

	t.Run("expands a custom host vital using the host's numeric ID", func(t *testing.T) {
		ds := new(ds_mock.DataStore)
		ds.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{Host: &fleet.Host{ID: 42, UUID: hostUUID}}, nil
		}
		ds.ExpandCustomHostVitalsFunc = func(ctx context.Context, hostID uint, document string) (string, error) {
			require.EqualValues(t, 42, hostID)
			return `{"name": "asset-123"}`, nil
		}
		profilesContents := map[string]json.RawMessage{
			"prof-1": json.RawMessage(`{"name": "$FLEET_HOST_VITAL_7"}`),
		}
		got, err := substituteProfileVarsForHost(ctx, ds, "host-uuid-1", profilesContents)
		require.NoError(t, err)
		require.JSONEq(t, `{"name": "asset-123"}`, string(got["prof-1"]))
	})

	t.Run("no value set for host surfaces MissingCustomHostVitalValueError", func(t *testing.T) {
		ds := new(ds_mock.DataStore)
		ds.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
			return &fleet.AndroidHost{Host: &fleet.Host{ID: 42, UUID: hostUUID}}, nil
		}
		ds.ExpandCustomHostVitalsFunc = func(ctx context.Context, hostID uint, document string) (string, error) {
			return "", &fleet.MissingCustomHostVitalValueError{MissingIDs: []uint{7}}
		}
		profilesContents := map[string]json.RawMessage{
			"prof-1": json.RawMessage(`{"name": "$FLEET_HOST_VITAL_7"}`),
		}
		_, err := substituteProfileVarsForHost(ctx, ds, "host-uuid-1", profilesContents)
		var missing *fleet.MissingCustomHostVitalValueError
		require.ErrorAs(t, err, &missing)

		detail, ok := androidVarSubstitutionFailureDetail(err)
		require.True(t, ok)
		require.Contains(t, detail, "no value set for this host")
	})
}

// testFleetDefaultPolicies runs the default policy sync against the database: only label-less passcode
// profiles count, a labels-only edit takes the passcode out, and a re-created enterprise gets the policies again.
func testFleetDefaultPolicies(t *testing.T, ds fleet.Datastore, client *mock.Client, reconciler *profileReconciler) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "default-policy-team"})
	require.NoError(t, err)
	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "default-policy-other-team"})
	require.NoError(t, err)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "default-policy-label", Query: "select 1"})
	require.NoError(t, err)
	labels := []fleet.ConfigurationProfileLabel{{LabelID: label.ID, LabelName: label.Name, RequireAll: true}}

	newProfile := func(teamID uint, name string, minLength int, labels []fleet.ConfigurationProfileLabel) *fleet.MDMAndroidConfigProfile {
		p := androidProfileWithPayloadForTest(name, fmt.Sprintf(`{"passwordPolicies": [{"passwordMinimumLength": %d}]}`, minLength))
		p.TeamID = &teamID
		p.LabelsIncludeAll = labels
		created, err := ds.NewMDMAndroidConfigProfile(ctx, *p, nil)
		require.NoError(t, err)
		return created
	}
	pin := newProfile(team.ID, "a pin", 6, nil)
	// Sorts last, so it would win if labeled profiles counted.
	newProfile(team.ID, "z labeled pin", 12, labels)
	newProfile(otherTeam.ID, "other pin", 8, nil)
	unassignedPin := newProfile(0, "unassigned pin", 4, nil)

	var patched map[string]*androidmanagement.Policy
	client.EnterprisesPoliciesPatchFunc = func(_ context.Context, policyName string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		patched[policyName] = policy
		return policy, nil
	}
	// Through the whole reconcile, so the sync being wired into it is tested too.
	run := func() {
		patched = map[string]*androidmanagement.Policy{}
		_, err := reconciler.ReconcileProfiles(ctx, "", 0)
		require.NoError(t, err)
	}
	sent := func(teamID uint) *androidmanagement.Policy {
		policyName := fmt.Sprintf("%s/policies/%s", reconciler.Enterprise.Name(), android.FleetDefaultPolicyID(teamID))
		policy := patched[policyName]
		if policy == nil {
			t.Fatalf("%s wasn't sent", policyName)
		}
		return policy
	}
	minLength := func(teamID uint) int64 {
		policy := sent(teamID)
		require.Len(t, policy.PasswordPolicies, 1)
		return policy.PasswordPolicies[0].PasswordMinimumLength
	}

	run()
	require.Len(t, patched, 3)
	assert.Equal(t, int64(6), minLength(team.ID))
	assert.Equal(t, int64(8), minLength(otherTeam.ID))
	assert.Equal(t, int64(4), minLength(0))

	run()
	require.Empty(t, patched, "nothing changed")

	// Turning Android MDM off and on creates a new enterprise without the policies, so they're sent again.
	require.NoError(t, ds.DeleteAllEnterprises(ctx))
	run()
	require.Len(t, patched, 3)
	assert.Equal(t, int64(6), minLength(team.ID))
	assert.Equal(t, int64(8), minLength(otherTeam.ID))
	assert.Equal(t, int64(4), minLength(0))

	// A labels-only edit makes the profile apply after setup only, and doesn't touch the other policies.
	_, err = ds.UpdateMDMAndroidConfigProfile(ctx, fleet.MDMAndroidConfigProfile{
		ProfileUUID: pin.ProfileUUID, Name: pin.Name, TeamID: &team.ID, LabelsIncludeAll: labels,
	}, nil)
	require.NoError(t, err)
	run()
	require.Len(t, patched, 1)
	require.Empty(t, sent(team.ID).PasswordPolicies)
	require.NotNil(t, sent(team.ID).StatusReportingSettings)

	// A deleted fleet's zero-touch token enrolls hosts into Unassigned, so its policy takes Unassigned's
	// passcode, and follows it.
	require.NoError(t, ds.DeleteTeam(ctx, team.ID))
	run()
	require.Len(t, patched, 1)
	assert.Equal(t, int64(4), minLength(team.ID))

	require.NoError(t, ds.DeleteMDMAndroidConfigProfile(ctx, unassignedPin.ProfileUUID))
	run()
	require.Len(t, patched, 2)
	assert.Empty(t, sent(0).PasswordPolicies)
	assert.Empty(t, sent(team.ID).PasswordPolicies)
}

func mustEncryptChallenge(t *testing.T, challenge string) []byte {
	t.Helper()
	encrypted, err := fleetcrypto.Encrypt([]byte(challenge), config.TestConfig().Server.PrivateKey)
	require.NoError(t, err)
	return encrypted
}
