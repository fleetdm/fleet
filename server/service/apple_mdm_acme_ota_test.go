package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/mock"
	akvmock "github.com/fleetdm/fleet/v4/server/mock/redis_advanced"
	"github.com/jmoiron/sqlx"
	"github.com/micromdm/plist"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/require"
)

// otaACMETestDSWithCA returns a datastore for OTA enrollment with everything a profile needs (the enroll secret, the APNs topic and the CA that signs the profile), and the CA stored in the database, which issues OTA phase 1 identities.
func otaACMETestDSWithCA(t *testing.T, mdmCfg fleet.MDM) (*mock.Store, *x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	ds := new(mock.Store)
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
	ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return &fleet.EnrollSecret{Secret: secret, TeamID: nil}, nil
	}
	ds.IngestMDMAppleDeviceFromOTAEnrollmentFunc = func(ctx context.Context, teamID *uint, idpUUID string, deviceInfo fleet.MDMAppleMachineInfo, personalType fleet.PersonalEnrollmentType, opts ...fleet.MDMAppleIngestOption) (string, error) {
		return "", nil
	}
	ds.InsertAppleSoftwareUpdateDeviceIDFunc = func(ctx context.Context, hostUUID string, updateDeviceID string) error {
		return nil
	}
	ds.NewAppleSCEPChallengeFunc = func(ctx context.Context, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
		return "scep-challenge", nil
	}
	return ds, crt, key
}

type otaACMECall struct {
	serial          string
	purpose         fleet.AppleMDMCertPurpose
	enrollmentID    *string
	allowUnattested bool
}

// otaACMETest is an OTA enrollment service with a mock ACME service, which records the enrollments it's asked for and knows the purpose of the enrollment that issued each certificate in issued.
type otaACMETest struct {
	svc     fleet.Service
	ctx     context.Context
	ds      *mock.Store
	acmeSvc *mock.MockACMEService
	calls   *[]otaACMECall
	kv      *akvmock.AdvancedKeyValueStore
	ca      *x509.Certificate
	caKey   *rsa.PrivateKey
	issued  map[string]fleet.AppleMDMCertPurpose
}

func setupOTAACMETest(t *testing.T, mdmCfg fleet.MDM) *otaACMETest {
	t.Helper()
	ds, ca, caKey := otaACMETestDSWithCA(t, mdmCfg)
	ds.GetMDMIdPAccountByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
		return &fleet.MDMIdPAccount{UUID: uuid}, nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{ID: tid}, nil
	}
	kv := memoryKVStore()
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{KeyValueStore: kv})
	f := &otaACMETest{svc: svc, ctx: ctx, ds: ds, calls: &[]otaACMECall{}, kv: kv, ca: ca, caKey: caKey, issued: map[string]fleet.AppleMDMCertPurpose{}}
	f.acmeSvc = &mock.MockACMEService{
		NewACMEEnrollmentFunc: func(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error) {
			*f.calls = append(*f.calls, otaACMECall{hostIdentifier, purpose, enrollmentID, allowUnattested})
			return "acme-path-identifier-" + strconv.Itoa(len(*f.calls)), nil
		},
		GetIssuedCertificatePurposeFunc: func(ctx context.Context, cert *x509.Certificate) (fleet.AppleMDMCertPurpose, error) {
			return f.issued[string(cert.Raw)], nil
		},
	}
	svc.SetACMEService(f.acmeSvc)
	return f
}

// phaseOne sends an OTA phase 1 request, signed by what the service takes for an Apple device identity.
func (f *otaACMETest) phaseOne(t *testing.T, info fleet.MDMAppleMachineInfo, verified bool) ([]byte, error) {
	t.Helper()
	return f.phaseOneAs(t, info, verified, false)
}

// phaseOneAs is phaseOne for a personal (byod=1) or company-owned enrollment.
func (f *otaACMETest) phaseOneAs(t *testing.T, info fleet.MDMAppleMachineInfo, verified, personal bool) ([]byte, error) {
	t.Helper()
	signer := newOTATestSigner(t, f.ca, f.caKey, nil)
	dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_DISABLE_DEVICE_INFO_CERT_VERIFY", "1", t)
	defer dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_DISABLE_DEVICE_INFO_CERT_VERIFY", "", t)
	return f.svc.MDMAppleProcessOTAEnrollment(f.ctx, []*x509.Certificate{signer}, signer, "enroll-secret", "", personal, info, verified)
}

// phaseOneIdentity returns a phase 1 certificate bound to serial and udid, issued by an ACME enrollment with purpose, or by none (as a SCEP one is) for an empty purpose.
func (f *otaACMETest) phaseOneIdentity(t *testing.T, purpose fleet.AppleMDMCertPurpose, serial, udid string) *x509.Certificate {
	t.Helper()
	cert := newOTATestSigner(t, f.ca, f.caKey, &apple_mdm.AppleMDMCertificateBindingExtension{Purpose: fleet.AppleMDMCertPurposeOTAPhaseOne, Serial: new(serial), UDID: new(udid)})
	if purpose != "" {
		f.issued[string(cert.Raw)] = purpose
	}
	return cert
}

// phaseTwo sends an OTA phase 2 request signed by an ACME phase 1 identity for info, claiming info.
func (f *otaACMETest) phaseTwo(t *testing.T, info fleet.MDMAppleMachineInfo, idpSessionID string, personal bool) ([]byte, error) {
	t.Helper()
	return f.phaseTwoSignedBy(t, f.phaseOneIdentity(t, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, info.Serial, info.UDID), info, idpSessionID, personal)
}

func (f *otaACMETest) phaseTwoSignedBy(t *testing.T, signer *x509.Certificate, info fleet.MDMAppleMachineInfo, idpSessionID string, personal bool) ([]byte, error) {
	t.Helper()
	return f.svc.MDMAppleProcessOTAEnrollment(f.ctx, []*x509.Certificate{signer}, signer, "enroll-secret", idpSessionID, personal, info, false)
}

func (f *otaACMETest) requireNothingRecorded(t *testing.T) {
	t.Helper()
	require.False(t, f.acmeSvc.NewACMEEnrollmentFuncInvoked)
	require.False(t, f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)
	require.False(t, f.ds.NewAppleSCEPChallengeFuncInvoked)
}

// requireOTAProfile checks that resp is a signed profile with an ACME identity for serial from the ACME enrollment ident, with the key settings key, and the MDM payload only if final.
func requireOTAProfile(t *testing.T, resp []byte, serial, ident string, key apple_mdm.ACMEKeyOptions, final bool) string {
	t.Helper()
	profile := decodeSignedEnrollmentProfile(t, resp)
	assertACMEProfile(t, profile, serial)
	require.Equal(t, final, bytes.Contains(profile, []byte("com.apple.mdm")))
	require.Contains(t, string(profile), "/api/mdm/acme/"+ident+"/directory")
	require.Regexp(t, `<key>ClientIdentifier</key>\s*<string>`+serial+`</string>`, string(profile))
	require.Regexp(t, `<key>Attest</key>\s*<`+strconv.FormatBool(key.Attest)+`/>`, string(profile))
	require.Regexp(t, `<key>HardwareBound</key>\s*<`+strconv.FormatBool(key.HardwareBound)+`/>`, string(profile))
	return string(profile)
}

func requireForbidden(t *testing.T, err error) {
	t.Helper()
	var statusErr interface{ StatusCode() int }
	require.ErrorAs(t, err, &statusErr)
	require.NotNil(t, statusErr)
	require.Equal(t, http.StatusForbidden, statusErr.StatusCode())
}

// With apple_require_acme, OTA enrollment gets ACME identities in stock's two phases. Phase 1, whose device attributes are signed by the device's Apple identity, answers with only an acme_ota_phase1 identity. Phase 2, signed with it, records the host and answers with the enrollment profile: an acme_ota identity and the MDM payload.
func TestMDMAppleProcessOTAEnrollmentACME(t *testing.T) {
	attesting := []struct {
		name string
		info fleet.MDMAppleMachineInfo
	}{
		{"an Apple silicon Mac on macOS 26", fleet.MDMAppleMachineInfo{Product: "Mac16,12", Serial: "GLW52N4XJF", UDID: "mac-udid", Version: "25B78"}},
		{"an Apple silicon Mac on macOS 14.0", fleet.MDMAppleMachineInfo{Product: "MacBookPro18,3", Serial: "MACSERIAL1", UDID: "mac-udid-2", Version: "23A344"}},
		{"an iPhone on iOS 26", fleet.MDMAppleMachineInfo{Product: "iPhone14,5", Serial: "M9FF664YJC", UDID: "00008110-0012083A1190201E", Version: "23F77"}},
		{"an iPad on iPadOS 26", fleet.MDMAppleMachineInfo{Product: "iPad13,18", Serial: "G4NQM9HHK0", UDID: "00008101-001938611EE9001E", Version: "23F77"}},
	}
	mac := attesting[0].info
	for _, c := range attesting {
		t.Run(c.name+" gets a phase 1 identity, then the host is recorded and gets an attested identity in phase 2", func(t *testing.T) {
			f := setupOTAACMETest(t, requireACME)
			f.ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
				return &fleet.EnrollSecret{Secret: secret, TeamID: new(uint(7))}, nil
			}

			resp, err := f.phaseOne(t, c.info, true)
			require.NoError(t, err)
			requireOTAProfile(t, resp, c.info.Serial, "acme-path-identifier-1", apple_mdm.ACMEKeyOptions{}, false)
			require.Equal(t, []otaACMECall{{c.info.Serial, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, new(c.info.UDID), true}}, *f.calls)
			require.False(t, f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)

			f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFunc = func(ctx context.Context, teamID *uint, idpUUID string, deviceInfo fleet.MDMAppleMachineInfo, personalType fleet.PersonalEnrollmentType, opts ...fleet.MDMAppleIngestOption) (string, error) {
				require.Equal(t, new(uint(7)), teamID)
				require.Equal(t, c.info, deviceInfo)
				var cfg fleet.MDMAppleIngestConfig
				for _, opt := range opts {
					opt(&cfg)
				}
				require.True(t, cfg.SerialAttested, "phase 1 verified the device attributes against Apple's device CA")
				return "", nil
			}
			resp, err = f.phaseTwo(t, c.info, "", false)
			require.NoError(t, err)
			profile := requireOTAProfile(t, resp, c.info.Serial, "acme-path-identifier-2", apple_mdm.ACMEKeyAttested, true)
			require.NotContains(t, profile, "byod=1")
			require.Equal(t, otaACMECall{c.info.Serial, fleet.AppleMDMCertPurposeACMEOTA, new(c.info.UDID), false}, (*f.calls)[1])
			require.True(t, f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)
			require.True(t, f.ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked)
			require.False(t, f.ds.NewAppleSCEPChallengeFuncInvoked)
		})
	}

	t.Run("each phase 2 gets a new enrollment, as each stock phase 2 gets a new SCEP challenge", func(t *testing.T) {
		f := setupOTAACMETest(t, requireACME)
		for i := range 2 {
			resp, err := f.phaseTwo(t, mac, "", false)
			require.NoError(t, err)
			requireOTAProfile(t, resp, mac.Serial, "acme-path-identifier-"+strconv.Itoa(i+1), apple_mdm.ACMEKeyAttested, true)
		}
	})

	t.Run("a personal enrollment keeps the personal access rights and URL", func(t *testing.T) {
		f := setupOTAACMETest(t, requireACME)
		f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFunc = func(ctx context.Context, teamID *uint, idpUUID string, deviceInfo fleet.MDMAppleMachineInfo, personalType fleet.PersonalEnrollmentType, opts ...fleet.MDMAppleIngestOption) (string, error) {
			require.Equal(t, fleet.PersonalEnrollmentTypeManualProfile, personalType, "the host is recorded as personal until its Authenticate arrives")
			return "", nil
		}
		resp, err := f.phaseTwo(t, mac, "", true)
		require.NoError(t, err)
		require.True(t, f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFuncInvoked)
		profile := requireOTAProfile(t, resp, mac.Serial, "acme-path-identifier-1", apple_mdm.ACMEKeyAttested, true)
		require.Contains(t, profile, "byod=1")
		require.Regexp(t, `<key>AccessRights</key>\s*<integer>`+strconv.Itoa(apple_mdm.AppleEnrollmentAccessRights(true))+`</integer>`, profile)
	})

	t.Run("a personal phase 1 from a company-owned device is refused before it gets an identity, as stock's SCEP phase 1 is", func(t *testing.T) {
		f := setupOTAACMETest(t, requireACME)
		f.ds.GetHostMDMCheckinInfoFunc = func(ctx context.Context, hostUUID string) (*fleet.HostMDMCheckinInfo, error) {
			return nil, newNotFoundError()
		}
		assigned := true
		f.ds.GetHostDEPAssignmentsBySerialFunc = func(ctx context.Context, serial string) ([]*fleet.HostDEPAssignment, error) {
			require.Equal(t, mac.Serial, serial)
			if assigned {
				return []*fleet.HostDEPAssignment{{HostID: 1}}, nil
			}
			return nil, nil
		}
		_, err := f.phaseOneAs(t, mac, true, true)
		var forbidden *fleet.PersonalEnrollmentForbiddenError
		require.ErrorAs(t, err, &forbidden)
		f.requireNothingRecorded(t)

		assigned = false
		resp, err := f.phaseOneAs(t, mac, true, true)
		require.NoError(t, err)
		requireOTAProfile(t, resp, mac.Serial, "acme-path-identifier-1", apple_mdm.ACMEKeyOptions{}, false)
	})

	t.Run("end user authentication is required in phase 2, which uses the IdP session up", func(t *testing.T) {
		cfg := requireACME
		cfg.MacOSSetup.EnableEndUserAuthentication = true
		f := setupOTAACMETest(t, cfg)
		_, err := f.phaseTwo(t, mac, "", false)
		require.ErrorContains(t, err, "missing required idp uuid")
		f.requireNothingRecorded(t)

		session, err := shared_mdm.CreateBYODIdPSession(t.Context(), f.kv, clock.C, "idp-account")
		require.NoError(t, err)
		f.ds.IngestMDMAppleDeviceFromOTAEnrollmentFunc = func(ctx context.Context, teamID *uint, idpUUID string, deviceInfo fleet.MDMAppleMachineInfo, personalType fleet.PersonalEnrollmentType, opts ...fleet.MDMAppleIngestOption) (string, error) {
			require.Equal(t, "idp-account", idpUUID)
			return "", nil
		}
		_, err = f.phaseTwo(t, mac, session, false)
		require.NoError(t, err)
		_, err = shared_mdm.ValidateBYODIdPSession(t.Context(), f.kv, clock.C, session)
		require.Error(t, err, "phase 2 uses the session up")
	})

	cantAttest := []struct {
		name string
		info fleet.MDMAppleMachineInfo
	}{
		{"an Intel Mac", fleet.MDMAppleMachineInfo{Product: "Macmini8,1", Serial: "C07C70EQJYW0", UDID: "intel-udid", Version: "24G84"}},
		{"an Apple silicon Mac on macOS 13", fleet.MDMAppleMachineInfo{Product: "MacBookPro18,3", Serial: "OLDMAC0001", UDID: "old-udid", Version: "22G90"}},
		{"a virtual machine", fleet.MDMAppleMachineInfo{Product: "VirtualMac2,1", Serial: "ZVM0000001", UDID: "vm-udid", Version: "25B78"}},
		{"an iPhone on iOS 15", fleet.MDMAppleMachineInfo{Product: "iPhone10,1", Serial: "OLDPHONE01", UDID: "phone-udid", Version: "19H12"}},
		{"an iPad with an A10X", fleet.MDMAppleMachineInfo{Product: "iPad7,1", Serial: "OLDIPAD001", UDID: "ipad-udid", Version: "21H16"}},
		{"a device whose build can't be read", fleet.MDMAppleMachineInfo{Product: "Mac16,12", Serial: "NOBUILD001", UDID: "nobuild-udid"}},
	}
	for _, c := range cantAttest {
		t.Run(c.name+" is refused in either phase before anything is recorded", func(t *testing.T) {
			f := setupOTAACMETest(t, requireACME)
			_, err := f.phaseOne(t, c.info, true)
			requireACMEOnlyError(t, err)
			_, err = f.phaseTwo(t, c.info, "", false)
			requireACMEOnlyError(t, err)
			f.requireNothingRecorded(t)
		})
	}

	t.Run("device attributes whose signature didn't verify are refused", func(t *testing.T) {
		// as with mdm.apple_machineinfo_verify off, where a failed signature is only logged by the decoder
		f := setupOTAACMETest(t, requireACME)
		_, err := f.phaseOne(t, mac, false)
		var badRequest *fleet.BadRequestError
		require.ErrorAs(t, err, &badRequest)
		require.Contains(t, badRequest.Message, "deviceinfo signature")
		f.requireNothingRecorded(t)
	})

	t.Run("an invalid enroll secret is refused in either phase", func(t *testing.T) {
		f := setupOTAACMETest(t, requireACME)
		f.ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return nil, newNotFoundError()
		}
		var otaForbidden *fleet.OTAForbiddenError
		_, err := f.phaseOne(t, mac, true)
		require.ErrorAs(t, err, &otaForbidden)
		_, err = f.phaseTwo(t, mac, "", false)
		require.ErrorAs(t, err, &otaForbidden)
		f.requireNothingRecorded(t)
	})

	t.Run("phase 2 refuses a phase 1 identity from SCEP, which predates SCEP being blocked", func(t *testing.T) {
		f := setupOTAACMETest(t, requireACME)
		_, err := f.phaseTwoSignedBy(t, f.phaseOneIdentity(t, "", mac.Serial, mac.UDID), mac, "", false)
		requireACMEOnlyError(t, err)
		f.requireNothingRecorded(t)
	})

	// Phase 2's other checks are stock's: the signer must be from the Apple MDM CA and bound for phase 1 to the device's serial and UDID.
	for name, signer := range map[string]func(f *otaACMETest) *x509.Certificate{
		"a final OTA identity": func(f *otaACMETest) *x509.Certificate {
			cert := newOTATestSigner(t, f.ca, f.caKey, &apple_mdm.AppleMDMCertificateBindingExtension{Purpose: fleet.AppleMDMCertPurposeOTAPhaseTwo, Serial: new(mac.Serial), UDID: new(mac.UDID)})
			f.issued[string(cert.Raw)] = fleet.AppleMDMCertPurposeACMEOTA
			return cert
		},
		"a phase 1 identity for another UDID": func(f *otaACMETest) *x509.Certificate {
			return f.phaseOneIdentity(t, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, mac.Serial, "other-udid")
		},
		"a phase 1 identity for another serial": func(f *otaACMETest) *x509.Certificate {
			return f.phaseOneIdentity(t, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, "OTHERSERIAL", mac.UDID)
		},
		"a certificate without a binding": func(f *otaACMETest) *x509.Certificate {
			return newOTATestSigner(t, f.ca, f.caKey, nil)
		},
	} {
		t.Run("phase 2 refuses "+name, func(t *testing.T) {
			f := setupOTAACMETest(t, requireACME)
			_, err := f.phaseTwoSignedBy(t, signer(f), mac, "", false)
			requireForbidden(t, err)
			f.requireNothingRecorded(t)
		})
	}

	t.Run("without apple_require_acme, both phases hand out SCEP, whatever issued phase 2's signer", func(t *testing.T) {
		f := setupOTAACMETest(t, fleet.MDM{AppleRequireHardwareAttestation: true})
		resp, err := f.phaseOne(t, mac, true)
		require.NoError(t, err)
		require.Contains(t, string(resp), "com.apple.security.scep")
		resp, err = f.phaseTwo(t, mac, "", false)
		require.NoError(t, err)
		assertSCEPProfile(t, decodeSignedEnrollmentProfile(t, resp))
		require.False(t, f.acmeSvc.NewACMEEnrollmentFuncInvoked)
		require.False(t, f.acmeSvc.GetIssuedCertificatePurposeFuncInvoked)
	})
}

/*
TestMDMAppleOTAPhaseOneDeviceSignature runs OTA phase 1 requests through the decoder and the endpoint, as a device sends them. With apple_require_acme, the device attributes must be signed by an Apple device identity: the CMS signature has to verify and its signer has to chain to Apple's device CA, even when mdm.apple_machineinfo_verify only logs failures.
*/
func TestMDMAppleOTAPhaseOneDeviceSignature(t *testing.T) {
	const secret = "enroll-secret"
	mac := fleet.MDMAppleMachineInfo{Product: "Mac16,12", Serial: "GLW52N4XJF", UDID: "mac-udid", Version: "25B78"}
	content, err := plist.Marshal(mac)
	require.NoError(t, err)

	// newDeviceIdentity returns an RSA identity issued by ca, like a device identity under Apple's device CA.
	newDeviceIdentity := func(t *testing.T, ca *x509.Certificate, caKey *rsa.PrivateKey) (*x509.Certificate, *rsa.PrivateKey) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(time.Now().UnixNano()),
			Subject:      pkix.Name{CommonName: "95CC7CA1-D6D1-4F01-ACD1-C97F81E78A3E"},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert, key
	}
	sign := func(t *testing.T, body []byte, cert *x509.Certificate, key *rsa.PrivateKey) []byte {
		sd, err := pkcs7.NewSignedData(body)
		require.NoError(t, err)
		require.NoError(t, sd.AddSigner(cert, key, pkcs7.SignerInfoConfig{}))
		out, err := sd.Finish()
		require.NoError(t, err)
		return out
	}
	post := func(t *testing.T, f *otaACMETest, body []byte) error {
		r, err := http.NewRequestWithContext(f.ctx, http.MethodPost, "/api/v1/fleet/ota_enrollment?enroll_secret="+secret, bytes.NewReader(body))
		require.NoError(t, err)
		req, err := mdmAppleOTARequest{}.DecodeRequest(f.ctx, r)
		if err != nil {
			return err
		}
		resp, err := mdmAppleOTAEndpoint(f.ctx, req, f.svc)
		require.NoError(t, err)
		return resp.Error()
	}

	t.Run("a genuine iPad's signed request gets a phase 1 identity", func(t *testing.T) {
		f := setupOTAACMETest(t, requireACME)
		// The real iPad's signer is under Apple's device CA, so the issuer check needs no override.
		body, err := os.ReadFile("../mdm/apple/testdata/deviceinfo/machineinfo-ipados.der")
		require.NoError(t, err)
		require.NoError(t, post(t, f, body))
		require.Equal(t, []otaACMECall{{"G4NQM9HHK0", fleet.AppleMDMCertPurposeACMEOTAPhaseOne, new("00008101-001938611EE9001E"), true}}, *f.calls)
	})

	for _, verify := range []bool{true, false} {
		mode := "with mdm.apple_machineinfo_verify on"
		if !verify {
			mode = "with mdm.apple_machineinfo_verify off"
		}
		t.Run(mode, func(t *testing.T) {
			apple_mdm.SetMachineInfoVerificationForTest(t, verify)

			t.Run("a request signed by a device identity under the device CA is accepted", func(t *testing.T) {
				f := setupOTAACMETest(t, requireACME)
				dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_DISABLE_DEVICE_INFO_CERT_VERIFY", "1", t)
				deviceCA, deviceCAKey, err := apple_mdm.NewSCEPCACertKey()
				require.NoError(t, err)
				apple_mdm.SetAppleDeviceIdentityCAsForTest(t, deviceCA)
				cert, key := newDeviceIdentity(t, deviceCA, deviceCAKey)

				require.NoError(t, post(t, f, sign(t, content, cert, key)))
				require.Equal(t, []otaACMECall{{mac.Serial, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, new(mac.UDID), true}}, *f.calls)
			})

			t.Run("a request signed by an identity that doesn't chain to the device CA is refused", func(t *testing.T) {
				f := setupOTAACMETest(t, requireACME)
				dev_mode.SetOverride("FLEET_DEV_MDM_APPLE_DISABLE_DEVICE_INFO_CERT_VERIFY", "1", t)
				deviceCA, _, err := apple_mdm.NewSCEPCACertKey()
				require.NoError(t, err)
				apple_mdm.SetAppleDeviceIdentityCAsForTest(t, deviceCA)
				otherCA, otherCAKey, err := apple_mdm.NewSCEPCACertKey()
				require.NoError(t, err)
				cert, key := newDeviceIdentity(t, otherCA, otherCAKey)

				var badRequest *fleet.BadRequestError
				require.ErrorAs(t, post(t, f, sign(t, content, cert, key)), &badRequest)
				f.requireNothingRecorded(t)
			})

			t.Run("a request whose signed attributes were changed is refused", func(t *testing.T) {
				f := setupOTAACMETest(t, requireACME)
				body, err := os.ReadFile("../mdm/apple/testdata/deviceinfo/machineinfo-ipados.der")
				require.NoError(t, err)
				// another serial of the same length, so the CMS structure still parses
				tampered := bytes.Replace(body, []byte("G4NQM9HHK0"), []byte("G4NQM9HHK1"), 1)
				require.NotEqual(t, body, tampered)

				var badRequest *fleet.BadRequestError
				require.ErrorAs(t, post(t, f, tampered), &badRequest)
				f.requireNothingRecorded(t)
			})

			t.Run("an unsigned request is refused", func(t *testing.T) {
				f := setupOTAACMETest(t, requireACME)
				sd, err := pkcs7.NewSignedData(content)
				require.NoError(t, err)
				unsigned, err := sd.Finish()
				require.NoError(t, err)

				require.Error(t, post(t, f, unsigned))
				f.requireNothingRecorded(t)
			})
		})
	}
}

// With apple_allow_unattested_acme, OTA devices that can't attest but run the ACME payload get an unattested final identity instead of being refused. Phase 1 is as for any device.
func TestMDMAppleProcessOTAEnrollmentACMEUnattested(t *testing.T) {
	cfg := requireACME
	cfg.AppleAllowUnattestedACME = true
	for _, c := range []struct {
		name string
		info fleet.MDMAppleMachineInfo
		key  apple_mdm.ACMEKeyOptions
	}{
		{"a virtual machine", fleet.MDMAppleMachineInfo{Product: "VirtualMac2,1", Serial: "ZVM0000001", UDID: "vm-udid", Version: "25B78"}, apple_mdm.ACMEKeyOptions{}},
		{"an Intel Mac with a T2", fleet.MDMAppleMachineInfo{Product: "Macmini8,1", Serial: "C07C70EQJYW0", UDID: "intel-udid", Version: "24G84"}, apple_mdm.ACMEKeyOptions{HardwareBound: true}},
		{"an Intel Mac without a T2", fleet.MDMAppleMachineInfo{Product: "iMac19,1", Serial: "C02XG0FDH7JY", UDID: "imac-udid", Version: "24G84"}, apple_mdm.ACMEKeyOptions{}},
		{"an iPad with an A10X", fleet.MDMAppleMachineInfo{Product: "iPad7,1", Serial: "OLDIPAD001", UDID: "ipad-udid", Version: "21H16"}, apple_mdm.ACMEKeyOptions{HardwareBound: true}},
	} {
		t.Run(c.name+" gets an unattested identity in phase 2", func(t *testing.T) {
			f := setupOTAACMETest(t, cfg)
			resp, err := f.phaseOne(t, c.info, true)
			require.NoError(t, err)
			requireOTAProfile(t, resp, c.info.Serial, "acme-path-identifier-1", apple_mdm.ACMEKeyOptions{}, false)
			resp, err = f.phaseTwo(t, c.info, "", false)
			require.NoError(t, err)
			requireOTAProfile(t, resp, c.info.Serial, "acme-path-identifier-2", c.key, true)
			require.Equal(t, []otaACMECall{
				{c.info.Serial, fleet.AppleMDMCertPurposeACMEOTAPhaseOne, new(c.info.UDID), true},
				{c.info.Serial, fleet.AppleMDMCertPurposeACMEOTA, new(c.info.UDID), true},
			}, *f.calls)
		})
	}

	t.Run("a device that attests is asked to attest, and may answer without attestation", func(t *testing.T) {
		mac := fleet.MDMAppleMachineInfo{Product: "Mac16,12", Serial: "GLW52N4XJF", UDID: "mac-udid", Version: "25B78"}
		f := setupOTAACMETest(t, cfg)
		resp, err := f.phaseTwo(t, mac, "", false)
		require.NoError(t, err)
		requireOTAProfile(t, resp, mac.Serial, "acme-path-identifier-1", apple_mdm.ACMEKeyAttested, true)
		require.True(t, (*f.calls)[0].allowUnattested)
	})

	for _, c := range []struct {
		name string
		info fleet.MDMAppleMachineInfo
	}{
		{"an iPhone on iOS 15", fleet.MDMAppleMachineInfo{Product: "iPhone10,1", Serial: "OLDPHONE01", UDID: "phone-udid", Version: "19H12"}},
		{"a Mac on macOS 13.0", fleet.MDMAppleMachineInfo{Product: "iMac19,1", Serial: "C02XG0FDH7JZ", UDID: "imac-udid-2", Version: "22A380"}},
		{"a device whose build can't be read", fleet.MDMAppleMachineInfo{Product: "VirtualMac2,1", Serial: "NOBUILD001", UDID: "nobuild-udid"}},
	} {
		t.Run(c.name+", which can't run the ACME payload, is refused", func(t *testing.T) {
			f := setupOTAACMETest(t, cfg)
			_, err := f.phaseOne(t, c.info, true)
			requireACMEOnlyError(t, err)
			f.requireNothingRecorded(t)
		})
	}
}
