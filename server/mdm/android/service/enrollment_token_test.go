package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	android_mock "github.com/fleetdm/fleet/v4/server/mdm/android/mock"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
	"google.golang.org/api/googleapi"
)

// An unauthenticated caller with an invalid enroll secret must get the same
// error whether or not Android MDM is configured, so the endpoint can't be
// used to probe configuration state.
func TestCreateEnrollmentTokenUniformInvalidSecretError(t *testing.T) {
	androidAPIClient := android_mock.Client{}
	androidAPIClient.InitCommonMocks()
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	fleetDS := InitCommonDSMocks()
	fleetDS.Store.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return nil, &notFoundError{}
	}
	svc, err := NewServiceWithClient(logger, fleetDS, &androidAPIClient, "test-private-key", &fleetDS.DataStore, noopNewActivity, config.AndroidAgentConfig{})
	require.NoError(t, err)

	badSecretErr := func(configured bool, idpSessionID string) error {
		fleetDS.Store.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
			appCfg := &fleet.AppConfig{}
			appCfg.MDM.AndroidEnabledAndConfigured = configured
			return appCfg, nil
		}
		_, err := svc.CreateEnrollmentToken(t.Context(), "bogus-secret", idpSessionID, false)
		require.Error(t, err)
		return err
	}
	errNotConfigured := badSecretErr(false, "")
	errConfigured := badSecretErr(true, "")
	// The service has no idP session store, so this only returns the uniform
	// auth error if the secret is verified before idP session validation.
	errIdPSession := badSecretErr(true, "bogus-session")

	var authFailed *fleet.AuthFailedError
	require.ErrorAs(t, errNotConfigured, &authFailed)
	require.ErrorAs(t, errConfigured, &authFailed)
	require.ErrorAs(t, errIdPSession, &authFailed)
	require.Equal(t, errConfigured.Error(), errNotConfigured.Error())
	require.Equal(t, errConfigured.Error(), errIdPSession.Error())
}

// Enrollment tokens point at the enrolling fleet's default policy, so its passcode is set during setup.
func TestCreateEnrollmentTokenUsesFleetDefaultPolicy(t *testing.T) {
	const enterpriseName = "enterprises/LC00test"
	teamID := uint(4)

	cases := []struct {
		name           string
		secretTeamID   *uint
		checksums      map[uint][]byte
		patchErr       error
		rejectPasscode bool
		wantPatched    []string
		wantPolicyName string
	}{
		{
			name:           "unassigned",
			wantPatched:    []string{enterpriseName + "/policies/fleet0"},
			wantPolicyName: enterpriseName + "/policies/fleet0",
		},
		{
			name:           "fleet",
			secretTeamID:   &teamID,
			wantPatched:    []string{enterpriseName + "/policies/fleet4"},
			wantPolicyName: enterpriseName + "/policies/fleet4",
		},
		{
			name:           "fleet policy already sent",
			secretTeamID:   &teamID,
			checksums:      map[uint][]byte{teamID: []byte("checksum")},
			wantPolicyName: enterpriseName + "/policies/fleet4",
		},
		{
			name:           "rejected passcode settings fall back to the base settings in the fleet policy",
			secretTeamID:   &teamID,
			rejectPasscode: true,
			wantPatched:    []string{enterpriseName + "/policies/fleet4", enterpriseName + "/policies/fleet4"},
			wantPolicyName: enterpriseName + "/policies/fleet4",
		},
		{
			name:           "falls back to the global policy when the patch fails",
			secretTeamID:   &teamID,
			patchErr:       errors.New("quota"),
			wantPatched:    []string{enterpriseName + "/policies/fleet4"},
			wantPolicyName: enterpriseName + "/policies/1",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			androidAPIClient := android_mock.Client{}
			androidAPIClient.InitCommonMocks()
			var patched []string
			androidAPIClient.EnterprisesPoliciesPatchFunc = func(_ context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
				patched = append(patched, policyName)
				require.True(t, opts.ExcludeApps)
				require.NotNil(t, policy.StatusReportingSettings)
				if c.rejectPasscode && policy.PasswordPolicies != nil {
					return nil, &googleapi.Error{Code: http.StatusBadRequest}
				}
				return policy, c.patchErr
			}
			var tokenPolicyName string
			androidAPIClient.EnterprisesEnrollmentTokensCreateFunc = func(_ context.Context, _ string, token *androidmanagement.EnrollmentToken) (*androidmanagement.EnrollmentToken, error) {
				tokenPolicyName = token.PolicyName
				return &androidmanagement.EnrollmentToken{Value: "token"}, nil
			}

			fleetDS := InitCommonDSMocks()
			fleetDS.Store.VerifyEnrollSecretFunc = func(_ context.Context, _ string) (*fleet.EnrollSecret, error) {
				return &fleet.EnrollSecret{Secret: "secret", TeamID: c.secretTeamID}, nil
			}
			fleetDS.Store.TeamLiteFunc = func(_ context.Context, id uint) (*fleet.TeamLite, error) {
				return &fleet.TeamLite{ID: id}, nil
			}
			fleetDS.Store.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
				appCfg := &fleet.AppConfig{}
				appCfg.MDM.AndroidEnabledAndConfigured = true
				return appCfg, nil
			}
			fleetDS.Store.GetEnterpriseFunc = func(_ context.Context) (*android.Enterprise, error) {
				return &android.Enterprise{EnterpriseID: "LC00test"}, nil
			}
			fleetDS.Store.GetAllMDMConfigAssetsByNameFunc = func(_ context.Context, _ []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetAndroidFleetServerSecret: {Value: []byte("secret")}}, nil
			}
			fleetDS.Store.GetAndroidFleetDefaultPolicyChecksumsFunc = func(_ context.Context) (map[uint][]byte, error) {
				return c.checksums, nil
			}
			fleetDS.Store.ListAndroidFleetDefaultPolicyProfilesFunc = func(_ context.Context, gotTeamID *uint) ([]*fleet.MDMAndroidConfigProfile, error) {
				require.NotNil(t, gotTeamID)
				return []*fleet.MDMAndroidConfigProfile{{Name: "passcode", TeamID: gotTeamID, RawJSON: []byte(`{"passwordPolicies": [{"passwordMinimumLength": 6}]}`)}}, nil
			}
			var savedTeamIDs []uint
			fleetDS.Store.MarkAndroidFleetDefaultPolicyUnverifiedFunc = func(_ context.Context, gotTeamID uint) error {
				savedTeamIDs = append(savedTeamIDs, gotTeamID)
				return nil
			}
			svc, err := NewServiceWithClient(slog.New(slog.DiscardHandler), fleetDS, &androidAPIClient, "test-private-key", &fleetDS.DataStore, noopNewActivity, config.AndroidAgentConfig{})
			require.NoError(t, err)

			_, err = svc.CreateEnrollmentToken(t.Context(), "secret", "", true)
			require.NoError(t, err)
			require.Equal(t, c.wantPolicyName, tokenPolicyName)
			require.Equal(t, c.wantPatched, patched)
			if len(c.wantPatched) > 0 && c.patchErr == nil {
				var wantTeamID uint
				if c.secretTeamID != nil {
					wantTeamID = *c.secretTeamID
				}
				require.Equal(t, []uint{wantTeamID}, savedTeamIDs)
			} else {
				require.Empty(t, savedTeamIDs)
			}
		})
	}
}

// With only zero-touch enrollment allowed, QR code and work profile tokens are refused before any AMAPI call,
// while a bad secret and an unconfigured server keep their earlier errors.
func TestCreateEnrollmentTokenZeroTouchOnly(t *testing.T) {
	cases := []struct {
		name              string
		validSecret       bool
		androidConfigured bool
		zeroTouchOnly     bool
		fullyManaged      bool
		free              bool
		wantStatus        int
	}{
		{name: "fully managed blocked", validSecret: true, androidConfigured: true, zeroTouchOnly: true, fullyManaged: true, wantStatus: http.StatusForbidden},
		{name: "work profile blocked", validSecret: true, androidConfigured: true, zeroTouchOnly: true, wantStatus: http.StatusForbidden},
		{name: "invalid secret keeps auth error", androidConfigured: true, zeroTouchOnly: true, wantStatus: http.StatusUnauthorized},
		{name: "android not configured keeps conflict", validSecret: true, zeroTouchOnly: true, wantStatus: http.StatusConflict},
		{name: "fully managed allowed when off", validSecret: true, androidConfigured: true, fullyManaged: true, wantStatus: http.StatusOK},
		{name: "work profile allowed when off", validSecret: true, androidConfigured: true, wantStatus: http.StatusOK},
		{name: "fully managed allowed on free when left on", validSecret: true, androidConfigured: true, zeroTouchOnly: true, fullyManaged: true, free: true, wantStatus: http.StatusOK},
		{name: "work profile allowed on free when left on", validSecret: true, androidConfigured: true, zeroTouchOnly: true, free: true, wantStatus: http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			androidAPIClient := android_mock.Client{}
			androidAPIClient.InitCommonMocks()
			androidAPIClient.EnterprisesEnrollmentTokensCreateFunc = func(_ context.Context, _ string, _ *androidmanagement.EnrollmentToken) (*androidmanagement.EnrollmentToken, error) {
				return &androidmanagement.EnrollmentToken{Value: "token"}, nil
			}

			fleetDS := InitCommonDSMocks()
			fleetDS.Store.VerifyEnrollSecretFunc = func(_ context.Context, _ string) (*fleet.EnrollSecret, error) {
				if !c.validSecret {
					return nil, &notFoundError{}
				}
				return &fleet.EnrollSecret{Secret: "secret"}, nil
			}
			fleetDS.Store.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
				appCfg := &fleet.AppConfig{}
				appCfg.MDM.AndroidEnabledAndConfigured = c.androidConfigured
				appCfg.MDM.OnlyAllowAndroidZeroTouchEnrollment = c.zeroTouchOnly
				return appCfg, nil
			}
			fleetDS.Store.GetEnterpriseFunc = func(_ context.Context) (*android.Enterprise, error) {
				return &android.Enterprise{EnterpriseID: "LC00test"}, nil
			}
			fleetDS.Store.GetAllMDMConfigAssetsByNameFunc = func(_ context.Context, _ []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetAndroidFleetServerSecret: {Value: []byte("secret")}}, nil
			}
			fleetDS.Store.GetAndroidFleetDefaultPolicyChecksumsFunc = func(_ context.Context) (map[uint][]byte, error) {
				return map[uint][]byte{0: []byte("checksum")}, nil
			}
			svc, err := NewServiceWithClient(slog.New(slog.DiscardHandler), fleetDS, &androidAPIClient, "test-private-key", &fleetDS.DataStore, noopNewActivity, config.AndroidAgentConfig{})
			require.NoError(t, err)

			tier := fleet.TierPremium
			if c.free {
				tier = fleet.TierFree
			}
			ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: tier})
			token, err := svc.CreateEnrollmentToken(ctx, "secret", "", c.fullyManaged)
			if c.wantStatus == http.StatusOK {
				require.NoError(t, err)
				require.NotNil(t, token)
				require.True(t, androidAPIClient.EnterprisesEnrollmentTokensCreateFuncInvoked)
				return
			}

			require.Error(t, err)
			require.False(t, androidAPIClient.EnterprisesEnrollmentTokensCreateFuncInvoked)
			switch c.wantStatus {
			case http.StatusForbidden:
				var zeroTouchErr *fleet.ZeroTouchOnlyEnrollmentForbiddenError
				require.ErrorAs(t, err, &zeroTouchErr)
				require.Equal(t, http.StatusForbidden, zeroTouchErr.StatusCode())
				require.Equal(t, "Android devices can only enroll via Android zero-touch. To enroll your device to Fleet, reach out to your IT admin.", err.Error())
			case http.StatusUnauthorized:
				var authFailed *fleet.AuthFailedError
				require.ErrorAs(t, err, &authFailed)
			case http.StatusConflict:
				var statusErr interface{ Status() int }
				require.ErrorAs(t, err, &statusErr)
				require.Equal(t, http.StatusConflict, statusErr.Status())
			}
		})
	}
}

// A blocked token request is the caller's doing, so it must not be logged as a server error.
func TestZeroTouchOnlyEnrollmentForbiddenErrorIsClientError(t *testing.T) {
	require.True(t, (&fleet.ZeroTouchOnlyEnrollmentForbiddenError{}).IsClientError())
}
