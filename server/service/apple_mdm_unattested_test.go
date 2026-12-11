package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"log/slog"
	"regexp"
	"testing"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestACMEKey(t *testing.T) {
	cases := []struct {
		name          string
		model, os     string
		wantOK        bool
		hardwareBound bool
	}{
		{"T2 Mac on macOS 15", "Macmini8,1", "15.7", true, true},
		{"T2 Mac on macOS 13", "MacBookPro16,1", "13.6.1", true, false},
		{"Intel Mac without a T2", "iMac19,1", "15.7", true, false},
		{"2017 Mac on its last macOS", "MacBookPro14,1", "13.7.8", true, false},
		{"Intel Mac before ACME", "MacBookPro14,1", "13.0", false, false},
		{"Apple silicon Mac on macOS 13", "MacBookPro18,3", "13.6.0", true, false},
		{"virtual machine", "VirtualMac2,1", "15.0", true, false},
		{"virtual machine before ACME", "VirtualMac2,1", "13.0", false, false},
		{"A10X iPad Pro on iPadOS 17", "iPad7,1", "17.7", true, true},
		{"A9 iPad on iPadOS 16", "iPad6,11", "16.7", true, true},
		{"iPad before ACME", "iPad6,11", "15.8", false, false},
		{"Apple TV HD", "AppleTV5,3", "26.1", true, true},
		{"first Apple TV 4K", "AppleTV6,2", "18.0", true, true},
		{"Apple TV before ACME", "AppleTV5,3", "15.4", false, false},
		{"iPhone", "iPhone9,1", "15.8", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key, ok, err := acmeKey(t.Context(), slog.New(slog.DiscardHandler), c.model, c.os, true)
			require.NoError(t, err)
			require.Equal(t, c.wantOK, ok)
			if ok {
				require.False(t, key.Attest)
				require.Equal(t, c.hardwareBound, key.HardwareBound)
			}
			_, ok, err = acmeKey(t.Context(), slog.New(slog.DiscardHandler), c.model, c.os, false)
			require.NoError(t, err)
			require.False(t, ok, "only with unattested ACME allowed")
		})
	}

	for _, c := range []struct{ name, model, os string }{
		{"Apple silicon Mac on macOS 14", "MacBookPro18,3", "14.0"},
		{"iPhone with an A11 on iOS 16", "iPhone10,1", "16.0"},
		{"iPad with an A12Z on iPadOS 16.1", "iPad8,9", "16.1"},
	} {
		t.Run(c.name+" attests", func(t *testing.T) {
			for _, allow := range []bool{true, false} {
				key, ok, err := acmeKey(t.Context(), slog.New(slog.DiscardHandler), c.model, c.os, allow)
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, apple_mdm.ACMEKeyAttested, key)
			}
		})
	}
}

func TestGetMDMAppleEnrollmentProfileByTokenUnattested(t *testing.T) {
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
	setMDM := func(mdm fleet.MDM) {
		mdm.EnabledAndConfigured = true
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Foo Inc."},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://foo.example.com"},
				MDM:            mdm,
			}, nil
		}
	}
	keySetting := func(profile []byte, name string) string {
		m := regexp.MustCompile(`<key>` + name + `</key>\s*<(true|false)/>`).FindSubmatch(profile)
		require.NotNil(t, m, name)
		return string(m[1])
	}

	// With the setting on, every enrollment allows an unattested answer, and the profile asks for an attestation where the device can attest.
	var allowedUnattested []bool
	svc.SetACMEService(&mock.MockACMEService{NewACMEEnrollmentFunc: func(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error) {
		require.Equal(t, fleet.AppleMDMCertPurposeACME, purpose)
		allowedUnattested = append(allowedUnattested, allowUnattested)
		return "acme-ident", nil
	}})

	t2Mac := fleet.MDMAppleMachineInfo{Product: "Macmini8,1", Serial: "T2SERIAL", UDID: "t2-udid", OSVersion: "15.7"}
	oldIntel := fleet.MDMAppleMachineInfo{Product: "iMac19,1", Serial: "OLDSERIAL", UDID: "old-udid", OSVersion: "15.7"}
	appleSilicon := fleet.MDMAppleMachineInfo{Product: "MacBookPro18,3", Serial: "ASSERIAL", UDID: "as-udid", OSVersion: "15.0"}

	t.Run("a device that can't attest gets an unattested ACME profile", func(t *testing.T) {
		allowedUnattested = nil
		depAssigned = true
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, AppleAllowUnattestedACME: true})

		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &t2Mac)
		require.NoError(t, err)
		content := decodeSignedEnrollmentProfile(t, profile)
		assertACMEProfile(t, content, t2Mac.Serial)
		require.Equal(t, "false", keySetting(content, "Attest"))
		require.Equal(t, "true", keySetting(content, "HardwareBound"))

		profile, err = svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &oldIntel)
		require.NoError(t, err)
		content = decodeSignedEnrollmentProfile(t, profile)
		assertACMEProfile(t, content, oldIntel.Serial)
		require.Equal(t, "false", keySetting(content, "Attest"))
		require.Equal(t, "false", keySetting(content, "HardwareBound"))
		require.Equal(t, []bool{true, true}, allowedUnattested)
	})

	t.Run("a device that attests is asked to attest, and may answer without attestation", func(t *testing.T) {
		allowedUnattested = nil
		depAssigned = true
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, AppleAllowUnattestedACME: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &appleSilicon)
		require.NoError(t, err)
		content := decodeSignedEnrollmentProfile(t, profile)
		assertACMEProfile(t, content, appleSilicon.Serial)
		require.Equal(t, "true", keySetting(content, "Attest"))
		require.Equal(t, "true", keySetting(content, "HardwareBound"))
		require.Equal(t, []bool{true}, allowedUnattested)
	})

	t.Run("without the setting, a device that attests must attest", func(t *testing.T) {
		allowedUnattested = nil
		depAssigned = true
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &appleSilicon)
		require.NoError(t, err)
		content := decodeSignedEnrollmentProfile(t, profile)
		assertACMEProfile(t, content, appleSilicon.Serial)
		require.Equal(t, "true", keySetting(content, "Attest"))
		require.Equal(t, []bool{false}, allowedUnattested)
	})

	t.Run("without the setting, a device that can't attest gets SCEP", func(t *testing.T) {
		depAssigned = true
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &t2Mac)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, profile))
	})

	t.Run("without hardware attestation required, the setting does nothing", func(t *testing.T) {
		depAssigned = true
		setMDM(fleet.MDM{AppleAllowUnattestedACME: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &t2Mac)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, profile))
	})

	t.Run("a device that isn't assigned in Apple Business gets SCEP", func(t *testing.T) {
		depAssigned = false
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, AppleAllowUnattestedACME: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &t2Mac)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, profile))
	})

	t.Run("with SCEP blocked, a device that can't attest enrolls with ACME instead of being refused", func(t *testing.T) {
		allowedUnattested = nil
		depAssigned = true
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, OnlyAllowAppleBusinessEnrollment: true, AppleAllowUnattestedACME: true})
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &t2Mac)
		require.NoError(t, err)
		assertACMEProfile(t, decodeSignedEnrollmentProfile(t, profile), t2Mac.Serial)
		require.Equal(t, []bool{true}, allowedUnattested)

		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, OnlyAllowAppleBusinessEnrollment: true})
		_, err = svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &t2Mac)
		var forbidden *fleet.ABOnlyEnrollmentForbiddenError
		require.ErrorAs(t, err, &forbidden)
	})

	t.Run("without OS_VERSION, the version is read from the build, and a device without either is handled as before", func(t *testing.T) {
		allowedUnattested = nil
		depAssigned = true
		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, AppleAllowUnattestedACME: true})

		// macOS 14.5
		fromBuild := fleet.MDMAppleMachineInfo{Product: "Macmini8,1", Serial: "BUILDSERIAL", UDID: "build-udid", Version: "23F79"}
		profile, err := svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &fromBuild)
		require.NoError(t, err)
		content := decodeSignedEnrollmentProfile(t, profile)
		assertACMEProfile(t, content, fromBuild.Serial)
		require.Equal(t, "false", keySetting(content, "Attest"))
		require.Equal(t, "true", keySetting(content, "HardwareBound"))
		require.Equal(t, []bool{true}, allowedUnattested)

		noVersion := fleet.MDMAppleMachineInfo{Product: "Macmini8,1", Serial: "NOVERSERIAL", UDID: "nover-udid"}
		profile, err = svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &noVersion)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, profile))

		setMDM(fleet.MDM{AppleRequireHardwareAttestation: true, OnlyAllowAppleBusinessEnrollment: true, AppleAllowUnattestedACME: true})
		_, err = svc.GetMDMAppleEnrollmentProfileByToken(ctx, "valid-token", "", &noVersion)
		var forbidden *fleet.ABOnlyEnrollmentForbiddenError
		require.ErrorAs(t, err, &forbidden)
		require.Equal(t, []bool{true}, allowedUnattested)
	})
}

func TestIsMacWithT2(t *testing.T) {
	require.True(t, fleet.IsMacWithT2("MacBookPro16,1"))
	require.False(t, fleet.IsMacWithT2("iMac19,1"))
	require.False(t, fleet.IsMacWithT2("MacBookPro18,3"))
}

func TestRenewACMECertificatesUnattested(t *testing.T) {
	const (
		t2Mac        = "Macmini8,1"
		appleSilicon = "Mac13,1"
	)
	for _, c := range []struct {
		name  string
		allow bool
		model string
		// attested is whether the host's current identity is attested
		attested       bool
		wantUnattested bool
		wantAttest     string
		wantHWBound    string
		wantACMEUsed   bool
		wantSCEPRenew  bool
		// downgrade is apple_allow_acme_attestation_downgrade
		downgrade bool
	}{
		{"a T2 Mac renews without attestation", true, t2Mac, false, true, "false", "true", true, false, false},
		{"without the setting, a T2 Mac renews with SCEP", false, t2Mac, false, false, "", "", false, true, false},
		{"an Apple silicon Mac is asked to attest, and may answer without attestation", true, appleSilicon, false, true, "true", "true", true, false, false},
		{"without the setting, an Apple silicon Mac must attest", false, appleSilicon, false, false, "true", "true", true, false, false},
		{"an attested host must attest again, even if Fleet has a model that can't attest", true, t2Mac, true, false, "true", "true", true, false, false},
		{"without the setting, an attested host renews attested rather than with SCEP", false, t2Mac, true, false, "true", "true", true, false, false},
		{"with downgrade allowed, an attested host Fleet has a model for that can't attest renews without attestation", true, t2Mac, true, true, "false", "true", true, false, true},
		{"with downgrade allowed but not the setting, an attested host Fleet has a model for that can't attest renews with SCEP", false, t2Mac, true, false, "", "", false, true, true},
		{"with downgrade allowed, an attested Apple silicon Mac is asked to attest, and may answer without attestation", true, appleSilicon, true, true, "true", "true", true, false, true},
		{"with downgrade allowed but not the setting, an attested Apple silicon Mac must attest", false, appleSilicon, true, false, "true", "true", true, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, logger, ds, cfg, appleStorage, commander := setupTest(t)

			acmeSvc := &mock.MockACMEService{}
			acmeSvc.NewACMEEnrollmentFunc = func(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error) {
				require.Equal(t, "SERIAL001", hostIdentifier)
				require.Equal(t, fleet.AppleMDMCertPurposeACMERenewal, purpose)
				require.Equal(t, c.wantUnattested, allowUnattested)
				require.Equal(t, "hostUUID1", *enrollmentID)
				return "acme-ident", nil
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				appCfg := &fleet.AppConfig{}
				appCfg.OrgInfo.OrgName = "fl33t"
				appCfg.ServerSettings.ServerURL = "https://foo.example.com"
				appCfg.MDM.EnabledAndConfigured = true
				appCfg.MDM.AppleRequireHardwareAttestation = true
				appCfg.MDM.AppleAllowUnattestedACME = c.allow
				appCfg.MDM.AppleAllowACMEAttestationDowngrade = c.downgrade
				return appCfg, nil
			}
			ds.GetHostCertAssociationsToExpireFunc = func(ctx context.Context, expiryDays int, limit int) ([]fleet.SCEPIdentityAssociation, error) {
				return []fleet.SCEPIdentityAssociation{{HostUUID: "hostUUID1", DEPAssignedToFleet: true}}, nil
			}
			ds.GetDeviceInfoForACMERenewalFunc = func(ctx context.Context, hostUUIDs []string) ([]fleet.DeviceInfoForACMERenewal, error) {
				return []fleet.DeviceInfoForACMERenewal{{HostUUID: "hostUUID1", HardwareSerial: "SERIAL001", HardwareModel: c.model, OSVersion: "15.7", HardwareAttested: c.attested}}, nil
			}
			ds.GetHostMDMAppleEnrollmentPermissionsFunc = func(ctx context.Context, hostUUID string) (*fleet.HostMDMApplePermissions, error) {
				return nil, nil
			}
			ds.SetCommandForPendingSCEPRenewalFunc = func(ctx context.Context, assocs []fleet.SCEPIdentityAssociation, cmdUUID string) error {
				return nil
			}
			ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				apnsCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
				require.NoError(t, err)
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
					fleet.MDMAssetAPNSCert:      {Value: apnsCert},
					fleet.MDMAssetAPNSKey:       {Value: apnsKey},
					fleet.MDMAssetSCEPChallenge: {Value: []byte("test-scep-challenge")},
				}, nil
			}
			appleStorage.RetrievePushInfoFunc = func(ctx context.Context, targets []string) (map[string]*mdm.Push, error) {
				pushes := make(map[string]*mdm.Push, len(targets))
				for _, id := range targets {
					pushes[id] = &mdm.Push{PushMagic: "magic" + id, Token: []byte("token" + id), Topic: "topic" + id}
				}
				return pushes, nil
			}
			appleStorage.RetrievePushCertFunc = func(ctx context.Context, topic string) (*tls.Certificate, string, error) {
				apnsCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
				require.NoError(t, err)
				cert, err := tls.X509KeyPair(apnsCert, apnsKey)
				return &cert, "", err
			}
			var sentACME, sentSCEP bool
			appleStorage.EnqueueCommandFunc = func(ctx context.Context, id []string, cmd *mdm.CommandWithSubtype) (map[string]error, error) {
				if bytes.Contains(cmd.Raw, []byte("com.apple.security.acme")) {
					require.NotContains(t, string(cmd.Raw), "com.apple.security.scep")
					sentACME = true
					m := regexp.MustCompile(`<key>Attest</key>\s*<(true|false)/>`).FindSubmatch(cmd.Raw)
					require.NotNil(t, m)
					require.Equal(t, c.wantAttest, string(m[1]))
					m = regexp.MustCompile(`<key>HardwareBound</key>\s*<(true|false)/>`).FindSubmatch(cmd.Raw)
					require.NotNil(t, m)
					require.Equal(t, c.wantHWBound, string(m[1]))
				} else {
					require.Contains(t, string(cmd.Raw), "com.apple.security.scep", "a renewal is either ACME or SCEP")
					sentSCEP = true
				}
				return map[string]error{}, nil
			}

			require.NoError(t, RenewSCEPCertificates(ctx, logger, ds, cfg, commander, acmeSvc))
			require.Equal(t, c.wantACMEUsed, acmeSvc.NewACMEEnrollmentFuncInvoked)
			require.Equal(t, c.wantACMEUsed, sentACME)
			require.Equal(t, c.wantSCEPRenew, sentSCEP)
		})
	}
}
