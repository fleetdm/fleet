package service

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// With apple_require_acme, the account-driven User Enrollment profile carries an attested ACME identity instead of a
// SCEP one. The attestation has no serial, so the ACME enrollment is for a one-time client identifier and bound to
// the IdP account of the session that signed in, like the SCEP identity it replaces.
func TestAccountDrivenEnrollmentACME(t *testing.T) {
	const idpAccountUUID = "idp-account-uuid"

	type acmeCall struct {
		hostIdentifier string
		purpose        fleet.AppleMDMCertPurpose
		enrollmentID   *string
	}
	setup := func(t *testing.T, mdmCfg fleet.MDM) (fleet.Service, context.Context, *mock.Store, *mock.MockACMEService, *[]acmeCall) {
		svc, ctx, ds, _ := setupAppleMDMService(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		setRequireACMETestConfig(ds, mdmCfg)
		apnsCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
		require.NoError(t, err)
		crt, key, err := apple_mdm.NewSCEPCACertKey()
		require.NoError(t, err)
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
				fleet.MDMAssetAPNSCert: {Value: apnsCert},
				fleet.MDMAssetAPNSKey:  {Value: apnsKey},
				fleet.MDMAssetCACert:   {Value: tokenpki.PEMCertificate(crt.Raw)},
				fleet.MDMAssetCAKey:    {Value: tokenpki.PEMRSAPrivateKey(key)},
			}, nil
		}
		// a challenge is used up once, like the real one
		consumed := map[string]struct{}{}
		ds.ConsumeADUEEnrollmentChallengeFunc = func(ctx context.Context, enrollRef string) (*fleet.ADUEEnrollmentChallenge, error) {
			require.NotContains(t, consumed, enrollRef, "enroll reference used twice")
			consumed[enrollRef] = struct{}{}
			return &fleet.ADUEEnrollmentChallenge{ID: 1, IdPAccountUUID: idpAccountUUID}, nil
		}
		ds.GetMDMIdPAccountByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
			require.Equal(t, idpAccountUUID, uuid)
			return &fleet.MDMIdPAccount{UUID: uuid, Email: "user@example.com"}, nil
		}
		ds.NewAppleSCEPChallengeFunc = func(ctx context.Context, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
			return "scep-challenge", nil
		}
		calls := &[]acmeCall{}
		acmeSvc := &mock.MockACMEService{NewACMEEnrollmentFunc: func(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error) {
			require.False(t, allowUnattested)
			*calls = append(*calls, acmeCall{hostIdentifier, purpose, enrollmentID})
			return "acme-path-identifier", nil
		}}
		svc.SetACMEService(acmeSvc)
		return svc, ctx, ds, acmeSvc, calls
	}

	// The endpoint checks whether the device can attest; the service hands out the profile.
	enroll := func(ctx context.Context, svc fleet.Service, ref string, info fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo) ([]byte, error) {
		resp, err := mdmAppleAccountEnrollEndpoint(ctx, &mdmAppleAccountEnrollRequest{EnrollReference: new(ref), DeviceInfo: info}, svc)
		require.NoError(t, err)
		r := resp.(mdmAppleEnrollResponse)
		return r.Profile, r.Err
	}

	attesting := []struct {
		name string
		info fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo
	}{
		// as in Fleet's captured account-driven enrollment request (testdata/deviceinfo/machineinfo-account-driven-iphone.der)
		{"an iPhone on iOS 26", fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo{Product: "iPhone14,5", OSVersion: "26.5", Version: "23F77"}},
		{"an iPad that only reports its build", fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo{Product: "iPad13,18", Version: "23F77"}},
		{"an iPhone with an A11 on iOS 16", fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo{Product: "iPhone10,1", OSVersion: "16.7.10"}},
	}
	clientIDRe := regexp.MustCompile(`<key>ClientIdentifier</key>\s*<string>(fleet-[0-9a-f]{32})</string>`)
	for _, c := range attesting {
		t.Run(c.name+" gets an attested ACME identity bound to the IdP account", func(t *testing.T) {
			svc, ctx, ds, _, calls := setup(t, requireACME)
			resp, err := enroll(ctx, svc, "ref", c.info)
			require.NoError(t, err)
			profile := string(decodeSignedEnrollmentProfile(t, resp))
			require.Contains(t, profile, "com.apple.security.acme")
			require.NotContains(t, profile, "com.apple.security.scep")
			require.Contains(t, profile, "/api/mdm/acme/acme-path-identifier/directory")
			require.Regexp(t, `<key>EnrollmentMode</key>\s*<string>BYOD</string>`, profile)
			require.Regexp(t, `<key>AssignedManagedAppleID</key>\s*<string>user@example.com</string>`, profile)
			require.Regexp(t, `<key>Attest</key>\s*<true/>`, profile)
			require.Regexp(t, `<key>HardwareBound</key>\s*<true/>`, profile)
			m := clientIDRe.FindStringSubmatch(profile)
			require.NotNil(t, m, "the client identifier is an opaque one-time value")

			require.Equal(t, []acmeCall{{m[1], fleet.AppleMDMCertPurposeACMEADUE, new(idpAccountUUID)}}, *calls)
			require.True(t, ds.ConsumeADUEEnrollmentChallengeFuncInvoked)
			require.False(t, ds.NewAppleSCEPChallengeFuncInvoked, "no SCEP challenge is minted")
		})
	}

	t.Run("each profile gets its own client identifier", func(t *testing.T) {
		svc, ctx, _, _, calls := setup(t, requireACME)
		for _, ref := range []string{"ref-1", "ref-2"} {
			_, err := enroll(ctx, svc, ref, attesting[0].info)
			require.NoError(t, err)
		}
		require.Len(t, *calls, 2)
		require.NotEqual(t, (*calls)[0].hostIdentifier, (*calls)[1].hostIdentifier)
	})

	for _, c := range []struct {
		name string
		info fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo
	}{
		{"an iPhone on iOS 15", fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo{Product: "iPhone10,1", OSVersion: "15.8", Version: "19H12"}},
		{"an iPad with an A10X", fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo{Product: "iPad7,1", OSVersion: "17.7"}},
		{"a device that reports no version", fleet.MDMAppleAccountDrivenUserEnrollDeviceInfo{Product: "iPhone14,5"}},
	} {
		t.Run(c.name+" is refused without using up the challenge", func(t *testing.T) {
			svc, ctx, ds, acmeSvc, _ := setup(t, requireACME)
			_, err := enroll(ctx, svc, "ref", c.info)
			requireACMEOnlyError(t, err)
			require.False(t, ds.ConsumeADUEEnrollmentChallengeFuncInvoked)
			require.False(t, acmeSvc.NewACMEEnrollmentFuncInvoked)
		})
	}

	t.Run("without apple_require_acme the profile carries SCEP as before", func(t *testing.T) {
		svc, ctx, ds, acmeSvc, _ := setup(t, fleet.MDM{AppleRequireHardwareAttestation: true})
		resp, err := enroll(ctx, svc, "ref", attesting[0].info)
		require.NoError(t, err)
		profile := string(decodeSignedEnrollmentProfile(t, resp))
		require.Contains(t, profile, "com.apple.security.scep")
		require.NotContains(t, profile, "com.apple.security.acme")
		require.True(t, ds.NewAppleSCEPChallengeFuncInvoked)
		require.False(t, acmeSvc.NewACMEEnrollmentFuncInvoked)
	})
}
