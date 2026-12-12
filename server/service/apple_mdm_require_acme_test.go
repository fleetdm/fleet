package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// requireACME is the configuration apple_require_acme is meant for: SCEP refused, but enrollment not restricted to Apple Business.
var requireACME = fleet.MDM{AppleRequireHardwareAttestation: true, AppleRequireACME: true}

func setRequireACMETestConfig(ds *mock.Store, mdmCfg fleet.MDM) {
	mdmCfg.EnabledAndConfigured = true
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Foo Inc."},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://foo.example.com"},
			MDM:            mdmCfg,
		}, nil
	}
}

func requireACMEOnlyError(t *testing.T, err error) {
	t.Helper()
	var acmeOnly *fleet.ACMEOnlyEnrollmentForbiddenError
	require.ErrorAs(t, err, &acmeOnly)
}

func requireNotACMEOnlyError(t *testing.T, err error) {
	t.Helper()
	var acmeOnly *fleet.ACMEOnlyEnrollmentForbiddenError
	require.NotErrorAs(t, err, &acmeOnly, "unexpected ACME-only refusal: %v", err)
	var abOnly *fleet.ABOnlyEnrollmentForbiddenError
	require.NotErrorAs(t, err, &abOnly, "unexpected Apple Business-only refusal: %v", err)
}

func TestGetMDMAppleEnrollmentProfileByTokenRequireACME(t *testing.T) {
	svc, ctx, ds, _ := setupAppleMDMService(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})

	apnsCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)
	crt, key, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetAPNSCert:      {Value: apnsCert},
			fleet.MDMAssetAPNSKey:       {Value: apnsKey},
			fleet.MDMAssetCACert:        {Value: tokenpki.PEMCertificate(crt.Raw)},
			fleet.MDMAssetCAKey:         {Value: tokenpki.PEMRSAPrivateKey(key)},
			fleet.MDMAssetSCEPChallenge: {Value: []byte("test-scep-challenge")},
		}, nil
	}
	ds.GetMDMAppleEnrollmentProfileByTokenFunc = func(ctx context.Context, token string) (*fleet.MDMAppleEnrollmentProfile, error) {
		return &fleet.MDMAppleEnrollmentProfile{ID: 1, Token: token, Type: fleet.MDMAppleEnrollmentTypeAutomatic}, nil
	}
	depAssigned := true
	ds.GetHostDEPAssignmentsBySerialFunc = func(ctx context.Context, serial string) ([]*fleet.HostDEPAssignment, error) {
		if depAssigned {
			return []*fleet.HostDEPAssignment{{HostID: 1}}, nil
		}
		return nil, nil
	}

	appleSilicon := fleet.MDMAppleMachineInfo{Product: "MacBookPro18,3", Serial: "ASSERIAL", UDID: "as-udid", OSVersion: "15.0"}
	// Apple silicon on macOS 13 can't attest, so it never gets an attested ACME profile.
	cantAttest := fleet.MDMAppleMachineInfo{Product: "MacBookPro18,3", Serial: "OLDSERIAL", UDID: "old-udid", OSVersion: "13.6.0"}

	t.Run("an Apple Business device that attests gets ACME", func(t *testing.T) {
		depAssigned = true
		setRequireACMETestConfig(ds, requireACME)
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &appleSilicon)
		require.NoError(t, err)
		assertACMEProfile(t, decodeSignedEnrollmentProfile(t, profile), appleSilicon.Serial)
	})

	t.Run("a device that would get SCEP is refused, without the Apple Business-only error", func(t *testing.T) {
		depAssigned = true
		setRequireACMETestConfig(ds, requireACME)
		_, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &cantAttest)
		requireACMEOnlyError(t, err)

		// No serial, as in account-driven User Enrollment, isn't an Apple Business refusal either.
		noSerial := appleSilicon
		noSerial.Serial = ""
		depAssigned = false
		_, err = svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &noSerial)
		requireACMEOnlyError(t, err)
	})

	t.Run("a device that can't attest gets ACME without attestation when that's allowed", func(t *testing.T) {
		depAssigned = true
		cfg := requireACME
		cfg.AppleAllowUnattestedACME = true
		setRequireACMETestConfig(ds, cfg)
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &cantAttest)
		require.NoError(t, err)
		assertACMEProfile(t, decodeSignedEnrollmentProfile(t, profile), cantAttest.Serial)
	})

	t.Run("with Apple Business only too, the refusal is still the Apple Business one", func(t *testing.T) {
		depAssigned = true
		cfg := requireACME
		cfg.OnlyAllowAppleBusinessEnrollment = true
		setRequireACMETestConfig(ds, cfg)
		_, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &cantAttest)
		var abOnly *fleet.ABOnlyEnrollmentForbiddenError
		require.ErrorAs(t, err, &abOnly)
	})

	t.Run("without hardware attestation the setting blocks nothing", func(t *testing.T) {
		depAssigned = true
		setRequireACMETestConfig(ds, fleet.MDM{AppleRequireACME: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &cantAttest)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, profile))
	})
}

func TestOTAEnrollmentRequireACME(t *testing.T) {
	svc, ctx, ds, _ := setupAppleMDMService(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	errVerify := errors.New("verify enroll secret reached")
	ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return nil, errVerify
	}

	t.Run("profile-based enrollment gets no SCEP identity", func(t *testing.T) {
		setRequireACMETestConfig(ds, requireACME)

		// The profile is handed out, since phase 1 hands out an ACME identity (TestMDMAppleProcessOTAEnrollmentACME).
		_, err := svc.GetOTAProfile(ctx, "secret", "", false)
		require.ErrorIs(t, err, errVerify)

		// Phase 2 needs the ACME identity phase 1 hands out, so without a signer it's refused before the secret is checked.
		ds.VerifyEnrollSecretFuncInvoked = false
		_, err = svc.MDMAppleProcessOTAEnrollment(ctx, nil, nil, "secret", "", false, fleet.MDMAppleMachineInfo{}, false)
		var statusErr interface{ StatusCode() int }
		require.ErrorAs(t, err, &statusErr)
		require.Equal(t, http.StatusForbidden, statusErr.StatusCode())
		require.False(t, ds.VerifyEnrollSecretFuncInvoked)
	})

	t.Run("hardware attestation alone leaves it alone", func(t *testing.T) {
		setRequireACMETestConfig(ds, fleet.MDM{AppleRequireHardwareAttestation: true})

		_, err := svc.GetOTAProfile(ctx, "secret", "", false)
		require.ErrorIs(t, err, errVerify)
		_, err = svc.MDMAppleProcessOTAEnrollment(ctx, nil, nil, "secret", "", false, fleet.MDMAppleMachineInfo{}, false)
		require.Error(t, err)
		requireNotACMEOnlyError(t, err)
	})

	t.Run("Apple Business only refuses it as before", func(t *testing.T) {
		cfg := requireACME
		cfg.OnlyAllowAppleBusinessEnrollment = true
		setRequireACMETestConfig(ds, cfg)

		_, err := svc.GetOTAProfile(ctx, "secret", "", false)
		var abOnly *fleet.ABOnlyEnrollmentForbiddenError
		require.ErrorAs(t, err, &abOnly)
	})
}

func TestAccountDrivenEnrollmentRequireACME(t *testing.T) {
	svc, ctx, ds, _ := setupAppleMDMService(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	ds.ConsumeADUEEnrollmentChallengeFunc = func(ctx context.Context, enrollRef string) (*fleet.ADUEEnrollmentChallenge, error) {
		return nil, nil
	}

	t.Run("a device that can't get an ACME identity is refused without using up the challenge", func(t *testing.T) {
		setRequireACMETestConfig(ds, requireACME)
		ds.ConsumeADUEEnrollmentChallengeFuncInvoked = false

		// The ACME identity is covered by TestAccountDrivenEnrollmentACME.
		_, err := svc.GetMDMAppleAccountEnrollmentProfile(ctx, "ref", false)
		requireACMEOnlyError(t, err)
		require.False(t, ds.ConsumeADUEEnrollmentChallengeFuncInvoked)
	})

	t.Run("the sign-in step isn't restricted to Apple Business", func(t *testing.T) {
		setRequireACMETestConfig(ds, requireACME)
		url, err := svc.GetMDMAccountDrivenEnrollmentSSOURL(ctx, "token")
		require.NoError(t, err)
		require.Equal(t, "https://foo.example.com/mdm/apple/account_driven_enroll/sso/token", url)
	})

	t.Run("hardware attestation alone leaves the profile alone", func(t *testing.T) {
		setRequireACMETestConfig(ds, fleet.MDM{AppleRequireHardwareAttestation: true})
		ds.ConsumeADUEEnrollmentChallengeFuncInvoked = false

		_, err := svc.GetMDMAppleAccountEnrollmentProfile(ctx, "ref", false)
		require.Error(t, err)
		requireNotACMEOnlyError(t, err)
		require.True(t, ds.ConsumeADUEEnrollmentChallengeFuncInvoked)
	})
}

func TestGetMDMManualEnrollmentProfileRequireACME(t *testing.T) {
	// The manual profile carries the static SCEP challenge, so Fleet serves it only with that on; apple_require_acme refuses it either way.
	svc, ctx, ds, _ := setupAppleMDMService(t, &fleet.LicenseInfo{Tier: fleet.TierPremium}, func(cfg *config.FleetConfig) {
		cfg.MDM.AppleSCEPStaticChallengeEnabled = true
	})
	adminCtx := test.UserContext(ctx, test.UserAdmin)

	setRequireACMETestConfig(ds, requireACME)
	_, err := svc.GetMDMManualEnrollmentProfile(adminCtx, false)
	var badRequest *fleet.BadRequestError
	require.ErrorAs(t, err, &badRequest)
	require.ErrorContains(t, err, fleet.ManualEnrollmentACMEOnlyErrMsg)

	setRequireACMETestConfig(ds, fleet.MDM{AppleRequireHardwareAttestation: true})
	profile, err := svc.GetMDMManualEnrollmentProfile(adminCtx, false)
	require.NoError(t, err)
	require.NotEmpty(t, profile)
}

// A device that isn't in Apple Business can still check in with apple_require_acme: only Apple Business-only enrollment restricts that.
func TestABOnlyEnrollmentCheckinRequireACME(t *testing.T) {
	ds := new(mock.Store)
	ds.GetHostDEPAssignmentsBySerialFunc = func(ctx context.Context, serial string) ([]*fleet.HostDEPAssignment, error) {
		return nil, nil
	}
	authenticate := func(t *testing.T, mdmCfg fleet.MDM) (*recordingCheckinService, error) {
		setRequireACMETestConfig(ds, mdmCfg)
		next := &recordingCheckinService{}
		svc := newABOnlyEnrollmentCheckinService(next, ds, slog.New(slog.DiscardHandler))
		auth := &mdm.Authenticate{SerialNumber: "NOTINAB"}
		return next, svc.Authenticate(&mdm.Request{Context: t.Context()}, auth)
	}

	next, err := authenticate(t, requireACME)
	require.NoError(t, err)
	require.True(t, next.authenticated)

	cfg := requireACME
	cfg.OnlyAllowAppleBusinessEnrollment = true
	next, err = authenticate(t, cfg)
	require.Error(t, err)
	require.False(t, next.authenticated)
}
