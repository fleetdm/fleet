package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/removednames"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	android "github.com/fleetdm/fleet/v4/server/mdm/android"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	nanodep_client "github.com/fleetdm/fleet/v4/server/mdm/nanodep/client"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	nanomdm_mdm "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nanomdm_push "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	mdmtesting "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	mdmmock "github.com/fleetdm/fleet/v4/server/mock/mdm"
	nanodep_mock "github.com/fleetdm/fleet/v4/server/mock/nanodep"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/config"
	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/x509util"
	"github.com/fleetdm/fleet/v4/server/mock"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestGetMDMApple(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierFree}
	cfg := config.TestConfig()
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	certPEM, err := os.ReadFile("testdata/server.pem")
	require.NoError(t, err)

	keyPEM, err := os.ReadFile("testdata/server.key")
	require.NoError(t, err)

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetAPNSCert: {Name: fleet.MDMAssetAPNSCert, Value: certPEM},
			fleet.MDMAssetAPNSKey:  {Name: fleet.MDMAssetAPNSKey, Value: keyPEM},
			fleet.MDMAssetCACert:   {Name: fleet.MDMAssetCACert, Value: certPEM},
			fleet.MDMAssetCAKey:    {Name: fleet.MDMAssetCAKey, Value: keyPEM},
		}, nil
	}

	ctx = test.UserContext(ctx, test.UserAdmin)
	got, err := svc.GetAppleMDM(ctx)
	require.NoError(t, err)

	// NOTE: to inspect the test certificate, you can use:
	// openssl x509 -in ./server/service/testdata/server.pem -text -noout
	require.Equal(t, &fleet.AppleMDM{
		CommonName:   "servq.groob.io",
		SerialNumber: "1",
		Issuer:       "groob-ca",
		RenewDate:    time.Date(2017, 10, 24, 13, 11, 44, 0, time.UTC),
	}, got)
}

func TestMDMAppleAuthorization(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}

	depStorage := new(nanodep_mock.Storage)
	depSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`{"auth_session_token": "xyz"}`))
		case "/account":
			_, _ = w.Write([]byte(`{"admin_id": "abc", "org_name": "test_org"}`))
		}
	}))
	t.Cleanup(depSrv.Close)

	depStorage.RetrieveConfigFunc = func(p0 context.Context, p1 string) (*nanodep_client.Config, error) {
		return &nanodep_client.Config{BaseURL: depSrv.URL}, nil
	}
	depStorage.RetrieveAuthTokensFunc = func(ctx context.Context, name string) (*nanodep_client.OAuth1Tokens, error) {
		return &nanodep_client.OAuth1Tokens{}, nil
	}
	depStorage.StoreAssignerProfileFunc = func(ctx context.Context, name string, profileUUID string) error {
		return nil
	}

	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true, DEPStorage: depStorage})
	ds.GetAllMDMConfigAssetsHashesFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName) (map[fleet.MDMAssetName]string, error) {
		return map[fleet.MDMAssetName]string{
			fleet.MDMAssetAPNSCert: "apnscert",
			fleet.MDMAssetAPNSKey:  "apnskey",
			fleet.MDMAssetCACert:   "scepcert",
			fleet.MDMAssetCAKey:    "scepkey",
		}, nil
	}

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{}, nil
	}

	ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, assets []fleet.MDMConfigAsset, _ sqlx.ExtContext) error { return nil }

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{OrgInfo: fleet.OrgInfo{OrgName: "Nurv"}}, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, info *fleet.AppConfig) error {
		return nil
	}

	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return nil, nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return nil, nil
	}
	ds.GetVPPTokenFunc = func(ctx context.Context, id uint) (*fleet.VPPTokenDB, error) {
		return nil, &notFoundErr{}
	}

	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName) error { return nil }

	ds.MarkAllPendingAppleVPPAndInHouseInstallsAsFailedFunc = func(ctx context.Context, jobName string) error { return nil }

	ds.CleanupAllHostMDMProfilesForPlatformFunc = func(ctx context.Context, platform string) error { return nil }

	// use a custom implementation of checkAuthErr as the service call will fail
	// with a not found error (given that MDM is not really configured) in case
	// of success, and the package-wide checkAuthErr requires no error.
	checkAuthErr := func(t *testing.T, shouldFail bool, err error) {
		if shouldFail {
			require.Error(t, err)
			require.Equal(t, (&authz.Forbidden{}).Error(), err.Error())
		} else if err != nil {
			require.NotEqual(t, (&authz.Forbidden{}).Error(), err.Error())
		}
	}
	testAuthdMethods := func(t *testing.T, user *fleet.User, shouldFailWithAuth bool) {
		ctx := test.UserContext(ctx, user)
		_, err := svc.GetAppleMDM(ctx)
		checkAuthErr(t, shouldFailWithAuth, err)

		_, err = svc.GetMDMAppleCSR(ctx)
		checkAuthErr(t, shouldFailWithAuth, err)

		err = svc.UploadMDMAppleAPNSCert(ctx, nil)
		require.Error(t, err)
		checkAuthErr(t, shouldFailWithAuth, err)

		err = svc.DeleteMDMAppleAPNSCert(ctx) // Don't expect anything other than an authz error here, since this is pretty much just a DB wrapper.
		checkAuthErr(t, shouldFailWithAuth, err)

		_, err = svc.UploadVPPToken(ctx, nil)
		checkAuthErr(t, shouldFailWithAuth, err)

		// GetVPPTokens is not admin-only (maintainers/technicians can read it to
		// use the App Store picker); its authorization is covered by TestVPPAuth.

		err = svc.DeleteVPPToken(ctx, 0)
		checkAuthErr(t, shouldFailWithAuth, err)
	}

	// Only global admins can access the endpoints.
	testAuthdMethods(t, test.UserAdmin, false)

	// All other users should not have access to the endpoints.
	for _, user := range []*fleet.User{
		test.UserNoRoles,
		test.UserMaintainer,
		test.UserObserver,
		test.UserObserverPlus,
		test.UserTeamAdminTeam1,
	} {
		testAuthdMethods(t, user, true)
	}
}

func TestVerifyMDMAppleConfigured(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	cfg := config.TestConfig()
	svc, baseCtx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	// mdm not configured
	authzCtx := &authz_ctx.AuthorizationContext{}
	ctx := authz_ctx.NewContext(baseCtx, authzCtx)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: false}}, nil
	}
	err := svc.VerifyMDMAppleConfigured(ctx)
	require.ErrorIs(t, err, fleet.ErrMDMNotConfigured)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.True(t, authzCtx.Checked())

	// error retrieving app config
	authzCtx = &authz_ctx.AuthorizationContext{}
	ctx = authz_ctx.NewContext(baseCtx, authzCtx)
	testErr := errors.New("test err")
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return nil, testErr
	}
	err = svc.VerifyMDMAppleConfigured(ctx)
	require.ErrorIs(t, err, testErr)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.True(t, authzCtx.Checked())

	// mdm configured
	authzCtx = &authz_ctx.AuthorizationContext{}
	ctx = authz_ctx.NewContext(baseCtx, authzCtx)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	err = svc.VerifyMDMAppleConfigured(ctx)
	require.NoError(t, err)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.False(t, authzCtx.Checked())
}

func TestVerifyMDMWindowsConfigured(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	cfg := config.TestConfig()
	svc, baseCtx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	// mdm not configured
	authzCtx := &authz_ctx.AuthorizationContext{}
	ctx := authz_ctx.NewContext(baseCtx, authzCtx)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: false}}, nil
	}

	err := svc.VerifyMDMWindowsConfigured(ctx)
	require.ErrorIs(t, err, fleet.ErrWindowsMDMNotConfigured)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.True(t, authzCtx.Checked())

	// error retrieving app config
	authzCtx = &authz_ctx.AuthorizationContext{}
	ctx = authz_ctx.NewContext(baseCtx, authzCtx)
	testErr := errors.New("test err")
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return nil, testErr
	}

	err = svc.VerifyMDMWindowsConfigured(ctx)
	require.ErrorIs(t, err, testErr)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.True(t, authzCtx.Checked())

	// mdm configured
	authzCtx = &authz_ctx.AuthorizationContext{}
	ctx = authz_ctx.NewContext(baseCtx, authzCtx)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: true}}, nil
	}

	err = svc.VerifyMDMWindowsConfigured(ctx)
	require.NoError(t, err)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.False(t, authzCtx.Checked())
}

// TestVerifyAnyMDMConfigured validates the service helper that powers the
// middleware and ensures each Apple/Windows/Android configuration path is covered.
func TestVerifyAnyMDMConfigured(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	cfg := config.TestConfig()
	svc, baseCtx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	// helper to create context per assertion
	newCtx := func() (context.Context, *authz_ctx.AuthorizationContext) {
		authzCtx := &authz_ctx.AuthorizationContext{}
		return authz_ctx.NewContext(baseCtx, authzCtx), authzCtx
	}

	// none configured
	ctx, authzCtx := newCtx()
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{}}, nil
	}
	err := svc.VerifyAnyMDMConfigured(ctx)
	require.ErrorIs(t, err, fleet.ErrMDMNotConfigured)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.True(t, authzCtx.Checked())

	// error retrieving config
	ctx, authzCtx = newCtx()
	testErr := errors.New("test err")
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return nil, testErr
	}
	err = svc.VerifyAnyMDMConfigured(ctx)
	require.ErrorIs(t, err, testErr)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.True(t, authzCtx.Checked())

	// apple only
	ctx, authzCtx = newCtx()
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	err = svc.VerifyAnyMDMConfigured(ctx)
	require.NoError(t, err)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.False(t, authzCtx.Checked())

	// windows only
	ctx, authzCtx = newCtx()
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: true}}, nil
	}
	err = svc.VerifyAnyMDMConfigured(ctx)
	require.NoError(t, err)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.False(t, authzCtx.Checked())

	// android only
	ctx, authzCtx = newCtx()
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}
	err = svc.VerifyAnyMDMConfigured(ctx)
	require.NoError(t, err)
	require.True(t, ds.AppConfigFuncInvoked)
	ds.AppConfigFuncInvoked = false
	require.False(t, authzCtx.Checked())

	// multiple configs
	ctx, authzCtx = newCtx()
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{
			EnabledAndConfigured:        true,
			WindowsEnabledAndConfigured: true,
			AndroidEnabledAndConfigured: true,
		}}, nil
	}
	err = svc.VerifyAnyMDMConfigured(ctx)
	require.NoError(t, err)
	require.True(t, ds.AppConfigFuncInvoked)
	require.False(t, authzCtx.Checked())
}

func TestMicrosoftWSTEPConfig(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierFree}

	ds.WSTEPNewSerialFunc = func(context.Context) (*big.Int, error) {
		return big.NewInt(1337), nil
	}
	ds.WSTEPStoreCertificateFunc = func(ctx context.Context, name string, crt *x509.Certificate) error {
		require.Equal(t, "test-client", name)
		require.Equal(t, "test-client", crt.Subject.CommonName)
		require.Equal(t, "Fleet", crt.Subject.OrganizationalUnit[0])
		return nil
	}

	certPath := "testdata/server.pem"
	keyPath := "testdata/server.key"

	// sanity check that the test data is valid
	wantCertPEM, err := os.ReadFile(certPath)
	require.NoError(t, err)
	wantKeyPEM, err := os.ReadFile(keyPath)
	require.NoError(t, err)

	// specify the test data in the server config
	cfg := config.TestConfig()
	cfg.MDM.WindowsWSTEPIdentityCert = certPath
	cfg.MDM.WindowsWSTEPIdentityKey = keyPath

	// check that config.MDM.MicrosoftWSTEP() returns the expected values
	_, cfgCertPEM, cfgKeyPEM, err := cfg.MDM.MicrosoftWSTEP()
	require.NoError(t, err)
	require.NotEmpty(t, cfgCertPEM)
	require.Equal(t, wantCertPEM, cfgCertPEM)
	require.NotEmpty(t, cfgKeyPEM)
	require.Equal(t, wantKeyPEM, cfgKeyPEM)

	// start the test service
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
	ctx = test.UserContext(ctx, test.UserAdmin)

	// test CSR signing
	clienPrivateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	csrTemplate := x509util.CertificateRequest{
		CertificateRequest: x509.CertificateRequest{
			Subject: pkix.Name{
				CommonName: "test-cient",
			},
			SignatureAlgorithm: x509.SHA256WithRSA,
		},
	}
	csrDerBytes, err := x509util.CreateCertificateRequest(rand.Reader, &csrTemplate, clienPrivateKey)
	require.NoError(t, err)
	csr, err := x509.ParseCertificateRequest(csrDerBytes)
	require.NoError(t, err)

	// test the service method
	rawDER, _, err := svc.SignMDMMicrosoftClientCSR(ctx, "test-client", csr)
	require.NoError(t, err)
	require.True(t, ds.WSTEPNewSerialFuncInvoked)
	require.True(t, ds.WSTEPStoreCertificateFuncInvoked)

	// TODO: additional assertions on the signed certificate
	parsedCert, err := x509.ParseCertificate(rawDER)
	require.NoError(t, err)
	require.Equal(t, "test-client", parsedCert.Subject.CommonName)
	require.Equal(t, "Fleet", parsedCert.Subject.OrganizationalUnit[0])
}

func TestRunMDMCommandAuthz(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	singleUnenrolledHost := []*fleet.Host{{ID: 1, TeamID: ptr.Uint(1), UUID: "a", Platform: "darwin"}}
	team1And2UnenrolledHosts := []*fleet.Host{{ID: 1, TeamID: ptr.Uint(1), UUID: "a"}, {ID: 2, TeamID: ptr.Uint(2), UUID: "b"}}
	team2And3UnenrolledHosts := []*fleet.Host{{ID: 2, TeamID: ptr.Uint(2), UUID: "b"}, {ID: 3, TeamID: ptr.Uint(3), UUID: "c"}}

	ds.AreHostsConnectedToFleetMDMFunc = func(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
		res := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			res[h.UUID] = true
		}
		return res, nil
	}

	userTeamMaintainerTeam1And2 := &fleet.User{
		ID: 100,
		Teams: []fleet.UserTeam{
			{
				Team: fleet.Team{ID: 1},
				Role: fleet.RoleMaintainer,
			},
			{
				Team: fleet.Team{ID: 2},
				Role: fleet.RoleMaintainer,
			},
		},
	}
	userTeamAdminTeam1And2 := &fleet.User{
		ID: 101,
		Teams: []fleet.UserTeam{
			{
				Team: fleet.Team{ID: 1},
				Role: fleet.RoleAdmin,
			},
			{
				Team: fleet.Team{ID: 2},
				Role: fleet.RoleAdmin,
			},
		},
	}
	userTeamAdminTeam1ObserverTeam2 := &fleet.User{
		ID: 102,
		Teams: []fleet.UserTeam{
			{
				Team: fleet.Team{ID: 1},
				Role: fleet.RoleAdmin,
			},
			{
				Team: fleet.Team{ID: 2},
				Role: fleet.RoleObserver,
			},
		},
	}

	checkAuthErr := func(t *testing.T, shouldFailWithAuth bool, err error) {
		t.Helper()

		var forbidden *authz.Forbidden
		if shouldFailWithAuth {
			require.ErrorAs(t, err, &forbidden)
		} else {
			// call always fails, but due to the host not being enrolled in MDM
			require.Error(t, err)
			require.NotErrorAs(t, err, &forbidden)
		}
	}

	enqueueCmdCases := []struct {
		desc               string
		user               *fleet.User
		hosts              []*fleet.Host
		shouldFailWithAuth bool
	}{
		{"no role", test.UserNoRoles, singleUnenrolledHost, true},
		{"maintainer", test.UserMaintainer, singleUnenrolledHost, false},
		{"admin", test.UserAdmin, singleUnenrolledHost, false},
		{"observer", test.UserObserver, singleUnenrolledHost, true},
		{"observer+", test.UserObserverPlus, singleUnenrolledHost, true},
		{"gitops", test.UserGitOps, singleUnenrolledHost, true},
		{"team 1 admin", test.UserTeamAdminTeam1, singleUnenrolledHost, false},
		{"team 2 admin", test.UserTeamAdminTeam2, singleUnenrolledHost, true},
		{"team 1 maintainer", test.UserTeamMaintainerTeam1, singleUnenrolledHost, false},
		{"team 2 maintainer", test.UserTeamMaintainerTeam2, singleUnenrolledHost, true},
		{"team 1 observer", test.UserTeamObserverTeam1, singleUnenrolledHost, true},
		{"team 2 observer", test.UserTeamObserverTeam2, singleUnenrolledHost, true},
		{"team 1 observer+", test.UserTeamObserverPlusTeam1, singleUnenrolledHost, true},
		{"team 2 observer+", test.UserTeamObserverPlusTeam2, singleUnenrolledHost, true},
		{"team 1 gitops", test.UserTeamGitOpsTeam1, singleUnenrolledHost, true},
		{"team 2 gitops", test.UserTeamGitOpsTeam2, singleUnenrolledHost, true},
		{"team 1 admin mix of teams", test.UserTeamAdminTeam1, team1And2UnenrolledHosts, true},
		{"team 1 maintainer mix of teams", test.UserTeamMaintainerTeam1, team1And2UnenrolledHosts, true},
		{"admin mix of teams", test.UserAdmin, team1And2UnenrolledHosts, false},
		{"team 1 admin 2 other teams", test.UserTeamAdminTeam1, team2And3UnenrolledHosts, true},
		{"team 1 maintainer 2 other teams", test.UserTeamMaintainerTeam1, team2And3UnenrolledHosts, true},
		{"admin mix of teams", test.UserAdmin, team1And2UnenrolledHosts, false},
		{"admin mix of 2 other teams", test.UserAdmin, team2And3UnenrolledHosts, false},
		{"team 1 and 2 admin on allowed teams", userTeamAdminTeam1And2, team1And2UnenrolledHosts, false},
		{"team 1 and 2 maintainer on allowed teams", userTeamMaintainerTeam1And2, team1And2UnenrolledHosts, false},
		{"team 1 and 2 admin on other teams", userTeamAdminTeam1And2, team2And3UnenrolledHosts, true},
		{"team 1 and 2 maintainer on other teams", userTeamMaintainerTeam1And2, team2And3UnenrolledHosts, true},
		{"team 1 admin and 2 observer on team 1", userTeamAdminTeam1ObserverTeam2, singleUnenrolledHost, false},
		{"team 1 admin and 2 observer on team 2 and 3", userTeamAdminTeam1ObserverTeam2, team2And3UnenrolledHosts, true},
		{"team 1 admin and 2 observer on team 1 and 2", userTeamAdminTeam1ObserverTeam2, team1And2UnenrolledHosts, true},
	}
	for _, c := range enqueueCmdCases {
		t.Run(c.desc, func(t *testing.T) {
			ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, filter fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
				return c.hosts, nil
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						EnabledAndConfigured:        true,
						WindowsEnabledAndConfigured: true,
					},
				}, nil
			}

			ctx = test.UserContext(ctx, c.user)
			_, err := svc.RunMDMCommand(ctx, "base64command", []string{"uuid"})
			checkAuthErr(t, c.shouldFailWithAuth, err)
		})
	}
}

func TestRunMDMCommandValidations(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	enrolledMDMInfo := &fleet.HostMDM{Enrolled: true, InstalledFromDep: false, Name: fleet.WellKnownMDMFleet, IsServer: false}
	singleUnenrolledHost := []*fleet.Host{{ID: 0xf1337, TeamID: ptr.Uint(1), UUID: "unenrolled"}}
	differentPlatformsHosts := []*fleet.Host{
		{ID: 1, UUID: "a", Platform: "darwin"},
		{ID: 2, UUID: "b", Platform: "windows"},
	}
	linuxSingleHost := []*fleet.Host{{ID: 1, TeamID: ptr.Uint(1), UUID: "a", Platform: "linux"}}
	windowsSingleHost := []*fleet.Host{{ID: 1, TeamID: ptr.Uint(1), UUID: "a", Platform: "windows"}}
	macosSingleHost := []*fleet.Host{{ID: 1, TeamID: ptr.Uint(1), UUID: "a", Platform: "darwin"}}
	macosHosts := func(n int) []*fleet.Host {
		hosts := make([]*fleet.Host, n)
		for i := range hosts {
			hosts[i] = &fleet.Host{ID: uint(i + 1), TeamID: new(uint(1)), UUID: fmt.Sprintf("h%d", i), Platform: "darwin"}
		}
		return hosts
	}

	ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
		if hostID == 0xf1337 {
			return nil, sql.ErrNoRows
		}
		return enrolledMDMInfo, nil
	}

	ds.AreHostsConnectedToFleetMDMFunc = func(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
		res := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			res[h.UUID] = h.ID != 0xf1337
		}
		return res, nil
	}

	cases := []struct {
		desc          string
		hosts         []*fleet.Host
		mdmConfigured bool
		wantErr       string
	}{
		{"no hosts", []*fleet.Host{}, false, "No hosts targeted."},
		{"unenrolled host", singleUnenrolledHost, false, "Can't run the MDM command because one or more hosts have MDM turned off."},
		{"different platforms", differentPlatformsHosts, false, "All hosts must be on the same platform."},
		{"invalid platform", linuxSingleHost, false, "Invalid platform."},
		{"mdm not configured (windows)", windowsSingleHost, false, "Windows MDM isn't turned on."},
		{"mdm not configured (macos)", macosSingleHost, false, "macOS MDM isn't turned on."},
		{"invalid base64 encoding", macosSingleHost, true, "unable to decode base64 command"},
		// Apple commands are capped at maxAppleMDMCommandHosts because larger batches can outlive
		// the load balancer timeout and return 502 although the command ran:
		// https://github.com/fleetdm/fleet/issues/57709
		{"apple host limit reached", macosHosts(maxAppleMDMCommandHosts), true, "unable to decode base64 command"},
		{"apple host limit exceeded", macosHosts(maxAppleMDMCommandHosts + 1), true, "Can't run an Apple MDM command on more than 2000 hosts at once."},
	}

	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, filter fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
				return c.hosts, nil
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						EnabledAndConfigured:        c.mdmConfigured,
						WindowsEnabledAndConfigured: c.mdmConfigured,
					},
				}, nil
			}
			ctx = test.UserContext(ctx, test.UserAdmin)
			_, err := svc.RunMDMCommand(ctx, "!@#", []string{"unused for this test"})
			require.Error(t, err)
			require.ErrorContains(t, err, c.wantErr)
		})
	}
}

func TestRunMDMCommandCreatesActivity(t *testing.T) {
	ds := new(mock.Store)
	opts := &TestServerOpts{SkipCreateTestUsers: true}
	svc, ctx := newTestService(t, ds, nil, nil, opts)
	ctx = test.UserContext(ctx, test.UserAdmin)

	windowsHost := &fleet.Host{
		ID:           42,
		UUID:         "win-uuid-1",
		Platform:     "windows",
		Hostname:     "DESKTOP-TEST",
		ComputerName: "DESKTOP-TEST",
	}

	ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
		return []*fleet.Host{windowsHost}, nil
	}
	ds.AreHostsConnectedToFleetMDMFunc = func(_ context.Context, _ []*fleet.Host) (map[string]bool, error) {
		return map[string]bool{windowsHost.UUID: true}, nil
	}
	ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{WindowsEnabledAndConfigured: true},
		}, nil
	}
	ds.MDMWindowsInsertCommandForHostsFunc = func(_ context.Context, _ []string, _ *fleet.MDMWindowsCommand) error {
		return nil
	}

	var capturedUser *activity_api.User
	var capturedActivity activity_api.ActivityDetails
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, u *activity_api.User, act activity_api.ActivityDetails) error {
		capturedUser = u
		capturedActivity = act
		return nil
	}

	rawCmd := `<Exec>
		<CmdID>1</CmdID>
		<Item>
			<Target>
				<LocURI>./FooBar</LocURI>
			</Target>
		</Item>
	</Exec>`
	encoded := base64.StdEncoding.EncodeToString([]byte(rawCmd))

	_, err := svc.RunMDMCommand(ctx, encoded, []string{windowsHost.UUID})
	require.NoError(t, err)

	require.True(t, opts.ActivityMock.NewActivityFuncInvoked)
	require.NotNil(t, capturedActivity)

	act, ok := capturedActivity.(*fleet.ActivityTypeRanCustomMDMCommand)
	require.True(t, ok, "expected *fleet.ActivityTypeRanCustomMDMCommand, got %T", capturedActivity)
	assert.Equal(t, windowsHost.ID, act.HostID)
	assert.Equal(t, windowsHost.DisplayName(), act.HostDisplayName)
	assert.Equal(t, windowsHost.UUID, act.HostUUID)
	assert.Equal(t, "./FooBar", act.RequestType)
	assert.Equal(t, "windows", act.Platform)
	assert.NotEmpty(t, act.CommandUUID)

	require.NotNil(t, capturedUser)
	assert.Equal(t, test.UserAdmin.ID, capturedUser.ID)
	assert.Equal(t, test.UserAdmin.Email, capturedUser.Email)
}

// mockAPNSPusher implements nanomdm_push.Pusher for unit tests, returning a
// push failure for any UUID in failUUIDs and success for all others.
type mockAPNSPusher struct {
	failUUIDs map[string]bool
}

func (m *mockAPNSPusher) Push(_ context.Context, ids []string) (map[string]*nanomdm_push.Response, error) {
	result := make(map[string]*nanomdm_push.Response, len(ids))
	for _, id := range ids {
		if m.failUUIDs[id] {
			result[id] = &nanomdm_push.Response{Err: errors.New("push failed")}
		} else {
			result[id] = &nanomdm_push.Response{}
		}
	}
	return result, nil
}

func TestRunMDMCommandSkipsActivityForFailedHosts(t *testing.T) {
	ds := new(mock.Store)

	mdmStorage := &mdmmock.MDMAppleStore{}
	mdmStorage.EnqueueCommandFunc = func(_ context.Context, _ []string, _ *nanomdm_mdm.CommandWithSubtype) (map[string]error, error) {
		return nil, nil
	}

	host1 := &fleet.Host{ID: 1, UUID: "apple-uuid-1", Platform: "darwin", Hostname: "mac1", ComputerName: "mac1"}
	host2 := &fleet.Host{ID: 2, UUID: "apple-uuid-2", Platform: "darwin", Hostname: "mac2", ComputerName: "mac2"}

	opts := &TestServerOpts{
		SkipCreateTestUsers: true,
		MDMStorage:          mdmStorage,
		MDMPusher:           &mockAPNSPusher{failUUIDs: map[string]bool{host2.UUID: true}},
	}
	svc, ctx := newTestService(t, ds, nil, nil, opts)
	ctx = test.UserContext(ctx, test.UserAdmin)

	ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
		return []*fleet.Host{host1, host2}, nil
	}
	ds.AreHostsConnectedToFleetMDMFunc = func(_ context.Context, _ []*fleet.Host) (map[string]bool, error) {
		return map[string]bool{host1.UUID: true, host2.UUID: true}, nil
	}
	ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}

	var capturedActivities []*fleet.ActivityTypeRanCustomMDMCommand
	var capturedUsers []*activity_api.User
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, u *activity_api.User, act activity_api.ActivityDetails) error {
		if a, ok := act.(*fleet.ActivityTypeRanCustomMDMCommand); ok {
			capturedActivities = append(capturedActivities, a)
			capturedUsers = append(capturedUsers, u)
		}
		return nil
	}

	rawCmd := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CommandUUID</key>
	<string>test-partial-fail-001</string>
	<key>Command</key>
	<dict>
		<key>RequestType</key>
		<string>ShutDownDevice</string>
	</dict>
</dict>
</plist>`
	encoded := base64.StdEncoding.EncodeToString([]byte(rawCmd))

	_, err := svc.RunMDMCommand(ctx, encoded, []string{host1.UUID, host2.UUID})
	require.NoError(t, err)

	require.Len(t, capturedActivities, 1, "expected activity for 1 successful host only")
	assert.Equal(t, host1.ID, capturedActivities[0].HostID)
	assert.Equal(t, host1.UUID, capturedActivities[0].HostUUID)
	assert.Equal(t, "ShutDownDevice", capturedActivities[0].RequestType)
	assert.Equal(t, "darwin", capturedActivities[0].Platform)

	require.NotNil(t, capturedUsers[0])
	assert.Equal(t, test.UserAdmin.ID, capturedUsers[0].ID)
	assert.Equal(t, test.UserAdmin.Email, capturedUsers[0].Email)
}

func TestRunMDMCommandSetRecoveryLockBlocked(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	macosSingleHost := []*fleet.Host{{ID: 1, TeamID: ptr.Uint(1), UUID: "a", Platform: "darwin"}}
	macosNoTeamHost := []*fleet.Host{{ID: 2, TeamID: nil, UUID: "b", Platform: "darwin"}}
	macosTeam2Host := []*fleet.Host{{ID: 3, TeamID: ptr.Uint(2), UUID: "c", Platform: "darwin"}}

	ds.AreHostsConnectedToFleetMDMFunc = func(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
		res := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			res[h.UUID] = true
		}
		return res, nil
	}

	// Create a SetRecoveryLock command payload
	setRecoveryLockCmd := base64.RawStdEncoding.EncodeToString([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Command</key>
    <dict>
        <key>RequestType</key>
        <string>SetRecoveryLock</string>
        <key>NewPassword</key>
        <string>MyCustomPassword</string>
    </dict>
    <key>CommandUUID</key>
    <string>test-uuid</string>
</dict>
</plist>`))

	// Test cases where the command should be blocked
	cases := []struct {
		desc                      string
		hosts                     []*fleet.Host
		teamMDMConfig             map[uint]*fleet.TeamMDM
		globalRecoveryLockEnabled bool
	}{
		{
			desc:  "SetRecoveryLock blocked when team has recovery lock enabled",
			hosts: macosSingleHost,
			teamMDMConfig: map[uint]*fleet.TeamMDM{
				1: {EnableRecoveryLockPassword: true},
			},
			globalRecoveryLockEnabled: false,
		},
		{
			desc:  "SetRecoveryLock blocked when any host's team has recovery lock enabled",
			hosts: []*fleet.Host{macosSingleHost[0], macosTeam2Host[0]},
			teamMDMConfig: map[uint]*fleet.TeamMDM{
				1: {EnableRecoveryLockPassword: false},
				2: {EnableRecoveryLockPassword: true},
			},
			globalRecoveryLockEnabled: false,
		},
		{
			desc:                      "SetRecoveryLock blocked for no-team host when global config has recovery lock enabled",
			hosts:                     macosNoTeamHost,
			teamMDMConfig:             map[uint]*fleet.TeamMDM{},
			globalRecoveryLockEnabled: true,
		},
		{
			desc:  "SetRecoveryLock blocked when no-team host in mixed group has global recovery lock enabled",
			hosts: []*fleet.Host{macosSingleHost[0], macosNoTeamHost[0]},
			teamMDMConfig: map[uint]*fleet.TeamMDM{
				1: {EnableRecoveryLockPassword: false},
			},
			globalRecoveryLockEnabled: true,
		},
	}

	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, filter fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
				return c.hosts, nil
			}

			ds.TeamMDMConfigFunc = func(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
				if cfg, ok := c.teamMDMConfig[teamID]; ok {
					return cfg, nil
				}
				return &fleet.TeamMDM{}, nil
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						EnabledAndConfigured:       true,
						EnableRecoveryLockPassword: optjson.SetBool(c.globalRecoveryLockEnabled),
					},
				}, nil
			}

			ctx = test.UserContext(ctx, test.UserAdmin)
			_, err := svc.RunMDMCommand(ctx, setRecoveryLockCmd, []string{"unused"})

			require.Error(t, err)
			require.ErrorContains(t, err, "Could not run command. Recovery Lock password is already set for one or more hosts.")
		})
	}
}

func TestMDMCommonAuthorization(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true, AndroidEnabledAndConfigured: true}}, nil
	}

	ds.GetMDMAppleFileVaultSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMAppleFileVaultSummary, error) {
		return &fleet.MDMAppleFileVaultSummary{}, nil
	}
	ds.GetMDMWindowsBitLockerSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMWindowsBitLockerSummary, error) {
		return &fleet.MDMWindowsBitLockerSummary{}, nil
	}
	ds.GetMDMWindowsProfilesSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMProfilesSummary, error) {
		return &fleet.MDMProfilesSummary{}, nil
	}
	ds.GetMDMAndroidProfilesSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMProfilesSummary, error) {
		return &fleet.MDMProfilesSummary{}, nil
	}

	ds.GetLinuxDiskEncryptionSummaryFunc = func(ctx context.Context, teamID *uint) (fleet.MDMLinuxDiskEncryptionSummary, error) {
		return fleet.MDMLinuxDiskEncryptionSummary{}, nil
	}
	ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
		return fleet.DiskEncryptionConfig{}, nil
	}

	ds.AreHostsConnectedToFleetMDMFunc = func(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
		res := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			res[h.UUID] = true
		}
		return res, nil
	}

	ds.GetMDMAppleConfigProfileFunc = func(ctx context.Context, pid string) (*fleet.MDMAppleConfigProfile, error) {
		var tid uint
		if pid == fleet.MDMAppleProfileUUIDPrefix+"-team-1-profile" {
			tid = 1
		}
		return &fleet.MDMAppleConfigProfile{
			ProfileUUID: pid,
			TeamID:      &tid,
		}, nil
	}
	ds.GetMDMAppleDeclarationFunc = func(ctx context.Context, did string) (*fleet.MDMAppleDeclaration, error) {
		var tid uint
		if did == fleet.MDMAppleDeclarationUUIDPrefix+"-team-1-declaration" {
			tid = 1
		}
		return &fleet.MDMAppleDeclaration{
			DeclarationUUID: did,
			TeamID:          &tid,
		}, nil
	}
	ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, pid string) (*fleet.MDMAndroidConfigProfile, error) {
		var tid uint
		if pid == fleet.MDMAndroidProfileUUIDPrefix+"-team-1-profile" {
			tid = 1
		}
		return &fleet.MDMAndroidConfigProfile{
			ProfileUUID: pid,
			TeamID:      &tid,
		}, nil
	}
	ds.GetMDMWindowsConfigProfileFunc = func(ctx context.Context, pid string) (*fleet.MDMWindowsConfigProfile, error) {
		var tid uint
		if pid == fleet.MDMWindowsProfileUUIDPrefix+"-team-1-profile" {
			tid = 1
		}
		return &fleet.MDMWindowsConfigProfile{
			ProfileUUID: pid,
			TeamID:      &tid,
		}, nil
	}
	ds.GetMDMConfigProfileStatusFunc = func(ctx context.Context, pid string) (fleet.MDMConfigProfileStatus, error) {
		return fleet.MDMConfigProfileStatus{}, nil
	}

	mockTeamFuncWithUser := func(u *fleet.User) mock.TeamWithExtrasFunc {
		return func(ctx context.Context, teamID uint) (*fleet.Team, error) {
			if len(u.Teams) > 0 {
				for _, t := range u.Teams {
					if t.ID == teamID {
						return &fleet.Team{ID: teamID, Users: []fleet.TeamUser{{User: *u, Role: t.Role}}}, nil
					}
				}
			}
			return &fleet.Team{}, nil
		}
	}

	testCases := []struct {
		name             string
		user             *fleet.User
		shouldFailGlobal bool
		shouldFailTeam   bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			false,
			false,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			true,
			true,
		},
		{
			"team admin, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			false,
		},
		{
			"team admin, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}},
			true,
			true,
		},
		{
			"team maintainer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			false,
		},
		{
			"team maintainer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}}},
			true,
			true,
		},
		{
			"team observer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			true,
		},
		{
			"team observer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}}},
			true,
			true,
		},
		{
			"user no roles",
			&fleet.User{ID: 1337},
			true,
			true,
		},
	}

	checkShouldFail := func(err error, shouldFail bool) {
		if !shouldFail {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
			require.Contains(t, err.Error(), authz.ForbiddenErrorMessage)
		}
	}

	for _, tt := range testCases {
		ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})
		ds.TeamWithExtrasFunc = mockTeamFuncWithUser(tt.user)

		t.Run(tt.name, func(t *testing.T) {
			// test authz for MDM summary endpoints (no team)
			_, err := svc.GetMDMDiskEncryptionSummary(ctx, nil)
			checkShouldFail(err, tt.shouldFailGlobal)
			_, err = svc.GetMDMWindowsProfilesSummary(ctx, nil)
			checkShouldFail(err, tt.shouldFailGlobal)
			_, err = svc.GetMDMAndroidProfilesSummary(ctx, nil)
			checkShouldFail(err, tt.shouldFailGlobal)
			// Apple profile summary tested in apple_mdm_test.go so not tested here
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMAppleProfileUUIDPrefix+"-no-team-profile")
			checkShouldFail(err, tt.shouldFailGlobal)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMAppleDeclarationUUIDPrefix+"-no-team-declaration")
			checkShouldFail(err, tt.shouldFailGlobal)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMAndroidProfileUUIDPrefix+"-no-team-profile")
			checkShouldFail(err, tt.shouldFailGlobal)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMWindowsProfileUUIDPrefix+"-no-team-profile")
			checkShouldFail(err, tt.shouldFailGlobal)

			// test authz for MDM summary endpoints (team 1)
			_, err = svc.GetMDMDiskEncryptionSummary(ctx, ptr.Uint(1))
			checkShouldFail(err, tt.shouldFailTeam)
			_, err = svc.GetMDMWindowsProfilesSummary(ctx, ptr.Uint(1))
			checkShouldFail(err, tt.shouldFailTeam)
			_, err = svc.GetMDMAndroidProfilesSummary(ctx, ptr.Uint(1))
			checkShouldFail(err, tt.shouldFailTeam)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMAppleProfileUUIDPrefix+"-team-1-profile")
			checkShouldFail(err, tt.shouldFailTeam)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMAppleDeclarationUUIDPrefix+"-team-1-declaration")
			checkShouldFail(err, tt.shouldFailTeam)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMAndroidProfileUUIDPrefix+"-team-1-profile")
			checkShouldFail(err, tt.shouldFailTeam)
			_, err = svc.GetMDMConfigProfileStatus(ctx, fleet.MDMWindowsProfileUUIDPrefix+"-team-1-profile")
			checkShouldFail(err, tt.shouldFailTeam)
		})
	}
}

func TestEnqueueWindowsMDMCommand(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)
	ds.MDMWindowsInsertCommandForHostsFunc = func(ctx context.Context, deviceIDs []string, cmd *fleet.MDMWindowsCommand) error {
		return nil
	}
	ds.AreHostsConnectedToFleetMDMFunc = func(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
		res := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			res[h.UUID] = true
		}
		return res, nil
	}

	cases := []struct {
		desc        string
		premium     bool
		xmlCmd      string
		wantErr     string
		wantReqType string
	}{
		{"invalid xml", false, `!!$$`, "The payload isn't valid XML", ""},
		{"empty xml", false, ``, "The payload isn't valid XML", ""},
		{"unrelated xml", false, `<Unrelated></Unrelated>`, "You can run only <Exec> command type", ""},
		{"no command Exec", false, `<Exec></Exec>`, "You can run only a single <Exec> command", ""},
		{"non-exec command", false, `
			<Get>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>./DevDetail/SwV</LocURI>
					</Target>
				</Item>
			</Get>`, "You can run only <Exec> command type", ""},
		{"multi-exec command", false, `
			<Exec>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>./DevDetail/SwV</LocURI>
					</Target>
				</Item>
				<Item>
					<Target>
						<LocURI>./DevDetail/SwV2</LocURI>
					</Target>
				</Item>
			</Exec>`, "You can run only a single <Exec> command", ""},
		{"premium command, non premium license", false, `
			<Exec>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>./Device/Vendor/MSFT/RemoteWipe/doWipe</LocURI>
					</Target>
				</Item>
			</Exec>`, "Requires Fleet Premium license", ""},
		{"premium command, premium license", true, `
			<Exec>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>./Device/Vendor/MSFT/RemoteWipe/doWipe</LocURI>
					</Target>
				</Item>
			</Exec>`, "", "./Device/Vendor/MSFT/RemoteWipe/doWipe"},
		// Regression for #48752: a scope-less wipe LocURI (which Windows still executes) must not bypass the premium gate.
		{"scope-less wipe, non premium license", false, `
			<Exec>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>Vendor/MSFT/RemoteWipe/doWipe</LocURI>
					</Target>
				</Item>
			</Exec>`, "Requires Fleet Premium license", ""},
		{"non-premium command", false, `
			<Exec>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>./FooBar</LocURI>
					</Target>
				</Item>
			</Exec>`, "", "./FooBar"},
		{"multi top-level Execs", false, `
			<Exec>
				<CmdID>1</CmdID>
				<Item>
					<Target>
						<LocURI>./FooBar</LocURI>
					</Target>
				</Item>
			</Exec>
			<Exec>
				<CmdID>2</CmdID>
				<Item>
					<Target>
						<LocURI>./FooBar2</LocURI>
					</Target>
				</Item>
			</Exec>`, "You can run only a single <Exec> command", ""},
		{"enroll secret placeholder", false, `<Exec><CmdID>1</CmdID><Item><Target><LocURI>./FooBar</LocURI></Target><Data>` +
			fleet.HostSecretPlaceholder(fleet.HostSecretEnrollSecret) + `</Data></Item></Exec>`, "is reserved for profiles managed by Fleet", ""},
		{"recovery lock password placeholder", false, `<Exec><CmdID>1</CmdID><Item><Target><LocURI>./FooBar</LocURI></Target><Data>` +
			fleet.HostSecretPlaceholder(fleet.HostSecretRecoveryLockPassword) + `</Data></Item></Exec>`, "is reserved for profiles managed by Fleet", ""},
		{"SCEP status probe CmdID", false, `<Exec><CmdID>` + fleet.WindowsSCEPStatusProbeCmdUUIDPrefix +
			`c0ffee-1</CmdID><Item><Target><LocURI>./FooBar</LocURI></Target></Item></Exec>`, "is reserved for commands Fleet sends", ""},
	}

	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			// Use a per-subtest context so a premium license added by one case does not leak into later cases via the
			// shared outer ctx (which would mask a missing premium gate).
			cmdCtx := test.UserContext(ctx, test.UserAdmin)
			if c.premium {
				cmdCtx = license.NewContext(cmdCtx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
			}

			var svcImpl *Service
			switch v := svc.(type) {
			case validationMiddleware:
				svcImpl = v.Service.(*Service)
			case *Service:
				svcImpl = v
			}
			res, err := svcImpl.enqueueMicrosoftMDMCommand(cmdCtx, []byte(c.xmlCmd), []string{"uuid"})

			if c.wantErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, c.wantErr)
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, res.CommandUUID)
				require.Equal(t, "windows", res.Platform)
				require.Equal(t, c.wantReqType, res.RequestType)
			}
		})
	}
}

func TestGetMDMDiskEncryptionSummary(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license})

	ctx = test.UserContext(ctx, test.UserAdmin)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.GetMDMAppleFileVaultSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMAppleFileVaultSummary, error) {
		require.Nil(t, teamID)
		return &fleet.MDMAppleFileVaultSummary{Verified: 1, Verifying: 2, ActionRequired: 3, Failed: 4, Enforcing: 5, RemovingEnforcement: 6}, nil
	}
	ds.GetMDMWindowsBitLockerSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMWindowsBitLockerSummary, error) {
		require.Nil(t, teamID)
		// Use default zeros verifying, action_required, or removing_enforcement
		return &fleet.MDMWindowsBitLockerSummary{Verified: 7, Failed: 8, Enforcing: 9}, nil
	}
	ds.AreHostsConnectedToFleetMDMFunc = func(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
		res := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			res[h.UUID] = true
		}
		return res, nil
	}

	ds.GetLinuxDiskEncryptionSummaryFunc = func(ctx context.Context, teamID *uint) (fleet.MDMLinuxDiskEncryptionSummary, error) {
		require.Nil(t, teamID)
		return fleet.MDMLinuxDiskEncryptionSummary{Verified: 1, ActionRequired: 2, Failed: 3}, nil
	}
	ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
		return fleet.DiskEncryptionConfig{
			MacOSEnabled:       true,
			MacOSEscrowEnabled: true,
			WindowsEnabled:     true,
			LinuxEscrowEnabled: true,
		}, nil
	}

	// Test that the summary properly combines the results of the two methods
	des, err := svc.GetMDMDiskEncryptionSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, des)
	require.Equal(t, *des, fleet.MDMDiskEncryptionSummary{
		Verified: fleet.MDMPlatformsCounts{
			MacOS:   1,
			Windows: 7,
			Linux:   1,
		},
		Verifying: fleet.MDMPlatformsCounts{
			MacOS:   2,
			Windows: 0,
		},
		ActionRequired: fleet.MDMPlatformsCounts{
			MacOS:   3,
			Windows: 0,
			Linux:   2,
		},
		Failed: fleet.MDMPlatformsCounts{
			MacOS:   4,
			Windows: 8,
			Linux:   3,
		},
		Enforcing: fleet.MDMPlatformsCounts{
			MacOS:   5,
			Windows: 9,
		},
		RemovingEnforcement: fleet.MDMPlatformsCounts{
			MacOS:   6,
			Windows: 0,
		},
	})
}

// TODO: Add tests for Apple DDM authz?

func TestMDMWindowsConfigProfileAuthz(t *testing.T) {
	ds := new(mock.Store)
	// while the config profiles are not premium-only, teams are and we want to test with teams.
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	testCases := []struct {
		name                  string
		user                  *fleet.User
		shouldFailGlobalRead  bool
		shouldFailTeamRead    bool
		shouldFailGlobalWrite bool
		shouldFailTeamWrite   bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			false,
			false,
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			false,
			false,
			false,
			false,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			true,
			true,
			true,
			true,
		},
		{
			"global observer+",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserverPlus)},
			true,
			true,
			true,
			true,
		},
		{
			// this is authorized because any logged-in user can read teams (the
			// first authorization check) and then gitops have write-access the the
			// profiles.
			"global gitops",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleGitOps)},
			false,
			false,
			false,
			false,
		},
		{
			"team admin, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			false,
			true,
			false,
		},
		{
			"team admin, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}},
			true,
			true,
			true,
			true,
		},
		{
			"team maintainer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			false,
			true,
			false,
		},
		{
			"team maintainer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}}},
			true,
			true,
			true,
			true,
		},
		{
			"team observer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			true,
			true,
			true,
		},
		{
			"team observer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}}},
			true,
			true,
			true,
			true,
		},
		{
			"team observer+, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserverPlus}}},
			true,
			true,
			true,
			true,
		},
		{
			"team observer+, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserverPlus}}},
			true,
			true,
			true,
			true,
		},
		{
			// this is authorized because any logged-in user can read teams (the
			// first authorization check) and then gitops have write-access the the
			// profiles.
			"team gitops, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleGitOps}}},
			true,
			false,
			true,
			false,
		},
		{
			"team gitops, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleGitOps}}},
			true,
			true,
			true,
			true,
		},
		{
			"user no roles",
			&fleet.User{ID: 1337},
			true,
			true,
			true,
			true,
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
			},
		}, nil
	}
	ds.GetMDMWindowsConfigProfileFunc = func(ctx context.Context, pid string) (*fleet.MDMWindowsConfigProfile, error) {
		var tid uint
		if pid == "team-1" {
			tid = 1
		}
		return &fleet.MDMWindowsConfigProfile{
			ProfileUUID: pid,
			TeamID:      &tid,
		}, nil
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		return &fleet.Team{ID: tid, Name: "team1"}, nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{ID: tid, Name: "team1"}, nil
	}
	ds.DeleteMDMWindowsConfigProfileFunc = func(ctx context.Context, profileUUID string) error {
		return nil
	}
	ds.NewMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMWindowsConfigProfile, error) {
		return &cp, nil
	}
	ds.ListMDMConfigProfilesFunc = func(ctx context.Context, teamID *uint, labelFilter fleet.MDMConfigProfileLabelFilter, opt fleet.ListOptions) ([]*fleet.MDMConfigProfilePayload, *fleet.PaginationMetadata, error) {
		return nil, nil, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string,
		hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}

	checkShouldFail := func(t *testing.T, err error, shouldFail bool) {
		if !shouldFail {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
			require.Contains(t, err.Error(), authz.ForbiddenErrorMessage)
		}
	}

	const winProfContent = `<Replace></Replace>`
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			// test authz get config profile (no team)
			_, err := svc.GetMDMWindowsConfigProfile(ctx, "global")
			checkShouldFail(t, err, tt.shouldFailGlobalRead)

			// test authz get config profile (team 1)
			_, err = svc.GetMDMWindowsConfigProfile(ctx, "team-1")
			checkShouldFail(t, err, tt.shouldFailTeamRead)

			// test authz list config profiles (no team)
			_, _, err = svc.ListMDMConfigProfiles(ctx, nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
			checkShouldFail(t, err, tt.shouldFailGlobalRead)

			// test authz list config profiles (team 1)
			_, _, err = svc.ListMDMConfigProfiles(ctx, new(uint(1)), fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
			checkShouldFail(t, err, tt.shouldFailTeamRead)

			// test authz create new profile (no team)
			_, err = svc.NewMDMWindowsConfigProfile(ctx, 0, "prof", []byte(winProfContent), nil, fleet.LabelsIncludeAll, nil, "", false, false)
			checkShouldFail(t, err, tt.shouldFailGlobalWrite)

			// test authz create new profile (team 1)
			_, err = svc.NewMDMWindowsConfigProfile(ctx, 1, "prof", []byte(winProfContent), nil, fleet.LabelsIncludeAll, nil, "", false, false)
			checkShouldFail(t, err, tt.shouldFailTeamWrite)

			// test authz delete config profile (no team)
			err = svc.DeleteMDMWindowsConfigProfile(ctx, "global")
			checkShouldFail(t, err, tt.shouldFailGlobalWrite)

			// test authz delete config profile (team 1)
			err = svc.DeleteMDMWindowsConfigProfile(ctx, "team-1")
			checkShouldFail(t, err, tt.shouldFailTeamWrite)
		})
	}
}

func TestUploadWindowsMDMConfigProfileValidations(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		if tid != 1 {
			return nil, &notFoundError{}
		}
		return &fleet.Team{ID: tid, Name: "team1"}, nil
	}
	ds.NewMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMWindowsConfigProfile, error) {
		if bytes.Contains(cp.SyncML, []byte("duplicate")) {
			return nil, &alreadyExistsError{}
		}
		cp.ProfileUUID = uuid.New().String()
		return &cp, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string,
		hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
		return document, nil
	}
	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
		return fleet.DiskEncryptionConfig{}, nil
	}

	cases := []struct {
		desc          string
		tmID          uint
		profile       string
		mdmConfigured bool
		wantErr       string
	}{
		{"empty profile", 0, "", true, "The file should include valid XML."},
		{"plist data", 0, string(mcBytesForTest("Foo", "Bar", "UUID")), true, "The file should include valid XML: processing instructions are not allowed."},
		{"random non-xml data", 0, "\x00\x01\x02", true, "The file should include valid XML:"},
		{"valid windows profile", 0, `<Replace></Replace>`, true, ""},
		{"mdm not enabled", 0, `<Replace></Replace>`, false, "Windows MDM isn't turned on."},
		{"duplicate profile name", 0, `<Replace>duplicate</Replace>`, true, "configuration profile with this name already exists"},
		{"multiple Replace", 0, `<Replace>a</Replace><Replace>b</Replace>`, true, ""},
		{"Replace and non-Replace", 0, `<Replace>a</Replace><Get>b</Get>`, true, "Windows configuration profiles can only have <Replace> or <Add> top level elements."},
		{
			"BitLocker profile", 0,
			`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/AllowStandardUserEncryption</LocURI></Target></Item></Replace>`, true,
			"",
		},
		{"unsupported Fleet variable", 0, `<Replace>$FLEET_VAR_BOZO</Replace>`, true, "Fleet variable"},

		{"team empty profile", 1, "", true, "The file should include valid XML."},
		{"team plist data", 1, string(mcBytesForTest("Foo", "Bar", "UUID")), true, "The file should include valid XML: processing instructions are not allowed."},
		{"team random non-xml data", 1, "\x00\x01\x02", true, "The file should include valid XML:"},
		{"team valid windows profile", 1, `<Replace></Replace>`, true, ""},
		{"team mdm not enabled", 1, `<Replace></Replace>`, false, "Windows MDM isn't turned on."},
		{"team duplicate profile name", 1, `<Replace>duplicate</Replace>`, true, "configuration profile with this name already exists"},
		{"team multiple Replace", 1, `<Replace>a</Replace><Replace>b</Replace>`, true, ""},
		{"team Replace and non-Replace", 1, `<Replace>a</Replace><Get>b</Get>`, true, "Windows configuration profiles can only have <Replace> or <Add> top level elements."},
		{
			"team BitLocker profile", 1,
			`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/AllowStandardUserEncryption</LocURI></Target></Item></Replace>`, true,
			"",
		},
		{"invalid team", 2, `<Replace></Replace>`, true, "not found"},
	}

	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						EnabledAndConfigured:        true,
						WindowsEnabledAndConfigured: c.mdmConfigured,
					},
				}, nil
			}
			ctx = test.UserContext(ctx, test.UserAdmin)
			_, err := svc.NewMDMWindowsConfigProfile(ctx, c.tmID, "foo", []byte(c.profile), nil, fleet.LabelsIncludeAll, nil, "", false, false)
			if c.wantErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, c.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// newUpdateMDMConfigProfileRequest builds a multipart/form-data request for
// the update endpoint. An empty profileUUID omits the mux URL var to
// exercise the "missing profile_uuid" case; fields supports repeated values
// per key (e.g. labels_include_any).
func newUpdateMDMConfigProfileRequest(t *testing.T, profileUUID string, fields map[string][]string, fileContents []byte) *http.Request {
	t.Helper()

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for key, values := range fields {
		for _, v := range values {
			require.NoError(t, w.WriteField(key, v))
		}
	}
	if fileContents != nil {
		fw, err := w.CreateFormFile("profile", "test.mobileconfig")
		require.NoError(t, err)
		_, err = fw.Write(fileContents)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/fleet/configuration_profiles/x", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())

	if profileUUID != "" {
		req.SetPathValue("profile_uuid", profileUUID)
	}
	return req
}

func TestDeleteMDMConfigProfileFreeLicenseTeam(t *testing.T) {
	// team profiles can survive a premium-to-free downgrade; deletes must
	// fail with a license error, not panic on the nil EnterpriseOverrides
	// that free servers never populate.
	svc, ctx, ds, _ := setupAppleMDMService(t, &fleet.LicenseInfo{Tier: fleet.TierFree})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	teamID := uint(5)

	ds.GetMDMWindowsConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMWindowsConfigProfile, error) {
		return &fleet.MDMWindowsConfigProfile{ProfileUUID: puid, Name: "Test Profile", TeamID: &teamID}, nil
	}
	err := svc.DeleteMDMWindowsConfigProfile(ctx, "w"+uuid.NewString())
	require.ErrorIs(t, err, fleet.ErrMissingLicense)

	ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
		return &fleet.MDMAndroidConfigProfile{ProfileUUID: puid, Name: "Test Profile", TeamID: &teamID}, nil
	}
	err = svc.DeleteMDMAndroidConfigProfile(ctx, "g"+uuid.NewString())
	require.ErrorIs(t, err, fleet.ErrMissingLicense)

	ds.GetMDMAppleConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAppleConfigProfile, error) {
		return &fleet.MDMAppleConfigProfile{ProfileUUID: puid, Identifier: "com.fleetdm.test", Name: "Test Profile", TeamID: &teamID}, nil
	}
	err = svc.DeleteMDMAppleConfigProfile(ctx, "a"+uuid.NewString())
	require.ErrorIs(t, err, fleet.ErrMissingLicense)

	ds.GetMDMAppleDeclarationFunc = func(ctx context.Context, duid string) (*fleet.MDMAppleDeclaration, error) {
		return &fleet.MDMAppleDeclaration{
			DeclarationUUID: duid,
			Identifier:      "com.fleet.configD1",
			Name:            "Test Declaration",
			TeamID:          &teamID,
			RawJSON:         declBytesForTest("D1", "d1content"),
		}, nil
	}
	err = svc.DeleteMDMAppleDeclaration(ctx, "d"+uuid.NewString())
	require.ErrorIs(t, err, fleet.ErrMissingLicense)
}

func TestUpdateMDMConfigProfileDecodeRequest(t *testing.T) {
	t.Parallel()

	smallFile := []byte("<plist></plist>")
	oversizedFile := bytes.Repeat([]byte("a"), int(fleet.MaxProfileSize)+1)

	tests := []struct {
		name        string
		profileUUID string
		fields      map[string][]string
		fileContent []byte
		wantErr     string
		check       func(t *testing.T, req *updateMDMConfigProfileRequest)
	}{
		{
			name:        "missing profile_uuid",
			profileUUID: "",
			wantErr:     "profile_uuid is required",
		},
		{
			name:        "no fields, no file",
			profileUUID: "abc-123",
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.Equal(t, "abc-123", req.ProfileUUID)
				assert.Nil(t, req.Profile)
				assert.Empty(t, req.LabelsIncludeAll)
				assert.Empty(t, req.LabelsIncludeAny)
				assert.Empty(t, req.LabelsExcludeAny)
			},
		},
		{
			name:        "labels_include_all with multiple values",
			profileUUID: "abc-123",
			fields: map[string][]string{
				"labels_include_all": {"Label A", "Label B"},
			},
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.Equal(t, []string{"Label A", "Label B"}, req.LabelsIncludeAll)
			},
		},
		{
			name:        "labels_include_any with multiple values",
			profileUUID: "abc-123",
			fields: map[string][]string{
				"labels_include_any": {"Label A", "Label B"},
			},
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.Equal(t, []string{"Label A", "Label B"}, req.LabelsIncludeAny)
			},
		},
		{
			name:        "labels_exclude_any alone is allowed",
			profileUUID: "abc-123",
			fields: map[string][]string{
				"labels_exclude_any": {"Label A"},
			},
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.Equal(t, []string{"Label A"}, req.LabelsExcludeAny)
			},
		},
		{
			name:        "labels_exclude_any combined with include_any is allowed",
			profileUUID: "abc-123",
			fields: map[string][]string{
				"labels_include_any": {"Label A"},
				"labels_exclude_any": {"Label B"},
			},
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.Equal(t, []string{"Label A"}, req.LabelsIncludeAny)
				assert.Equal(t, []string{"Label B"}, req.LabelsExcludeAny)
			},
		},
		{
			name:        "include_all and include_any together is rejected",
			profileUUID: "abc-123",
			fields: map[string][]string{
				"labels_include_all": {"Label A"},
				"labels_include_any": {"Label B"},
			},
			wantErr: `Only one of "labels_include_all" or "labels_include_any" can be included.`,
		},
		{
			name:        "label overlapping include and exclude is rejected",
			profileUUID: "abc-123",
			fields: map[string][]string{
				"labels_include_any": {"Label A"},
				"labels_exclude_any": {"Label A"},
			},
			wantErr: `Label "Label A" cannot appear in both include and exclude lists.`,
		},
		{
			name:        "profile file present",
			profileUUID: "abc-123",
			fileContent: smallFile,
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				require.NotNil(t, req.Profile)
				assert.Equal(t, int64(len(smallFile)), req.Profile.Size)
			},
		},
		{
			name:        "oversized profile file is rejected",
			profileUUID: "abc-123",
			fileContent: oversizedFile,
			wantErr:     "maximum configuration profile file size is 1 MB",
		},
		{
			// The only way to say "remove the activation": multipart has no null.
			name:        "empty activation value marks it for removal",
			profileUUID: "abc-123",
			fields:      map[string][]string{"activation": {""}},
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.True(t, req.ActivationSet)
				assert.Nil(t, req.Activation)
			},
		},
		{
			// More likely a malformed upload than a request to delete.
			name:        "nonempty activation value is rejected",
			profileUUID: "abc-123",
			fields:      map[string][]string{"activation": {"com.apple.activation.simple"}},
			wantErr:     ActivationEmptyFileErrorMsg,
		},
		{
			name:        "activation not mentioned leaves it untouched",
			profileUUID: "abc-123",
			fields:      map[string][]string{"labels_include_all": {"Label A"}},
			check: func(t *testing.T, req *updateMDMConfigProfileRequest) {
				assert.False(t, req.ActivationSet)
				assert.Nil(t, req.Activation)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := newUpdateMDMConfigProfileRequest(t, tt.profileUUID, tt.fields, tt.fileContent)
			result, err := updateMDMConfigProfileRequest{}.DecodeRequest(t.Context(), req)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}

			require.NoError(t, err)
			decoded, ok := result.(*updateMDMConfigProfileRequest)
			require.True(t, ok)
			if tt.check != nil {
				tt.check(t, decoded)
			}
		})
	}
}

// TestUploadWindowsMDMConfigProfileAllowsBitLockerWhenEnabled verifies that a custom BitLocker profile is rejected by
// default but accepted when custom disk encryption is enabled via server configuration
// (mdm.enable_custom_disk_encryption or its alias mdm.enable_custom_filevault).
func TestUploadWindowsMDMConfigProfileBitLockerLicense(t *testing.T) {
	bitLockerProfile := []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/BitLocker/AllowStandardUserEncryption</LocURI></Target></Item></Replace>`)
	var storedTargetsBitLocker bool

	newDS := func() *mock.Store {
		ds := new(mock.Store)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true},
			}, nil
		}
		ds.NewMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMWindowsConfigProfile, error) {
			cp.ProfileUUID = uuid.New().String()
			storedTargetsBitLocker = cp.TargetsBitLockerCSP
			return &cp, nil
		}
		ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
			return fleet.MDMProfilesUpdates{}, nil
		}
		ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error { return nil }
		ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
			return fleet.DiskEncryptionConfig{}, nil
		}
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		return ds
	}

	cases := []struct {
		name          string
		tier          string
		legacySetting bool // the server setting has no effect either way
		wantLicense   bool
	}{
		{name: "allowed on Premium", tier: fleet.TierPremium},
		{name: "license error on Free", tier: fleet.TierFree, wantLicense: true},
		{name: "license error on Free with the legacy setting on", tier: fleet.TierFree, legacySetting: true, wantLicense: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := newDS()
			cfg := config.TestConfig()
			cfg.MDM.EnableCustomDiskEncryption = c.legacySetting //nolint:staticcheck // proves the deprecated setting has no effect
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: c.tier}, SkipCreateTestUsers: true}
			svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
			ctx = test.UserContext(ctx, test.UserAdmin)

			_, err := svc.NewMDMWindowsConfigProfile(ctx, 0, "foo", bitLockerProfile, nil, fleet.LabelsIncludeAll, nil, "", false, false)
			if c.wantLicense {
				require.ErrorIs(t, err, fleet.ErrMissingLicense)
				require.False(t, ds.NewMDMWindowsConfigProfileFuncInvoked)
			} else {
				require.NoError(t, err)
				require.True(t, ds.NewMDMWindowsConfigProfileFuncInvoked)
				require.True(t, storedTargetsBitLocker)
			}
		})
	}

	t.Run("BitLocker target from a secret is flagged on Premium", func(t *testing.T) {
		ds := newDS()
		ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
			return strings.ReplaceAll(document, "$FLEET_SECRET_BL_NODE", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption"), nil
		}
		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true}
		svc, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		storedTargetsBitLocker = false
		_, err := svc.NewMDMWindowsConfigProfile(ctx, 0, "secret", []byte(`<Replace><Item><Target><LocURI>$FLEET_SECRET_BL_NODE</LocURI></Target></Item></Replace>`),
			nil, fleet.LabelsIncludeAll, nil, "", false, false)
		require.NoError(t, err)
		require.True(t, storedTargetsBitLocker)
	})

	t.Run("Free never runs the disk encryption conflict check", func(t *testing.T) {
		ds := newDS()
		ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
			return strings.ReplaceAll(document, "$FLEET_SECRET_BL_NODE", "./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption"), nil
		}
		ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
			return fleet.DiskEncryptionConfig{WindowsEnabled: true}, nil
		}
		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}, SkipCreateTestUsers: true}
		svc, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		// A secret-supplied target slips past Free's license check (#61979); either way it's never a conflict.
		_, err := svc.NewMDMWindowsConfigProfile(ctx, 0, "secret", []byte(`<Replace><Item><Target><LocURI>$FLEET_SECRET_BL_NODE</LocURI></Target></Item></Replace>`),
			nil, fleet.LabelsIncludeAll, nil, "", false, false)
		if err != nil {
			require.ErrorIs(t, err, fleet.ErrMissingLicense)
		}
		require.False(t, ds.GetConfigEnableDiskEncryptionFuncInvoked)
	})
}

func TestUpdateMDMConfigProfileDecodeActivationFile(t *testing.T) {
	build := func(t *testing.T, content []byte) *http.Request {
		t.Helper()
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fw, err := w.CreateFormFile("activation", "activation.json")
		require.NoError(t, err)
		_, err = fw.Write(content)
		require.NoError(t, err)
		require.NoError(t, w.Close())

		req := httptest.NewRequest(http.MethodPatch, "/api/v1/fleet/configuration_profiles/x", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.SetPathValue("profile_uuid", "abc-123")
		return req
	}

	t.Run("a file replaces the activation", func(t *testing.T) {
		result, err := updateMDMConfigProfileRequest{}.DecodeRequest(t.Context(),
			build(t, []byte(`{"Type":"com.apple.activation.simple"}`)))
		require.NoError(t, err)
		decoded, ok := result.(*updateMDMConfigProfileRequest)
		require.True(t, ok)
		assert.True(t, decoded.ActivationSet)
		require.NotNil(t, decoded.Activation)
	})

	t.Run("a file and a value together are rejected", func(t *testing.T) {
		// Contradictory: one says replace, the other says remove. Picking either
		// silently would be a guess.
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fw, err := w.CreateFormFile("activation", "activation.json")
		require.NoError(t, err)
		_, err = fw.Write([]byte(`{"Type":"com.apple.activation.simple"}`))
		require.NoError(t, err)
		require.NoError(t, w.WriteField("activation", ""))
		require.NoError(t, w.Close())

		req := httptest.NewRequest(http.MethodPatch, "/api/v1/fleet/configuration_profiles/x", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.SetPathValue("profile_uuid", "abc-123")

		_, err = updateMDMConfigProfileRequest{}.DecodeRequest(t.Context(), req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), ActivationConflictingPartsErrorMsg)
	})

	t.Run("a zero-byte file is rejected", func(t *testing.T) {
		// Otherwise a failed upload silently deletes the stored activation.
		// Removal has to go through the explicit empty field.
		_, err := updateMDMConfigProfileRequest{}.DecodeRequest(t.Context(), build(t, nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), ActivationEmptyFileErrorMsg)
	})
}

func TestUpdateMDMConfigProfileDispatch(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	// Apple declaration profile UUIDs now dispatch to updateMDMAppleDeclaration
	// -- see TestUpdateMDMAppleConfigProfile for the Apple .mobileconfig
	// branch, TestUpdateMDMWindowsConfigProfile for the Windows branch, and
	// TestUpdateMDMAndroidConfigProfile for the Android branch.
	declUUID := "d" + uuid.NewString()
	ds.GetMDMAppleDeclarationFunc = func(ctx context.Context, puid string) (*fleet.MDMAppleDeclaration, error) {
		require.Equal(t, declUUID, puid)
		return nil, errors.New("simulated declaration lookup error")
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}

	err := svc.UpdateMDMConfigProfile(ctx, declUUID, "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
	require.ErrorContains(t, err, "simulated declaration lookup error")
	require.True(t, ds.GetMDMAppleDeclarationFuncInvoked)

	// an unrecognized profile UUID prefix still falls through to "not supported".
	err = svc.UpdateMDMConfigProfile(ctx, "unrecognized-"+uuid.NewString(), "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "updating this profile type is not yet supported")

	// Clearing an activation is as meaningless as setting one on a profile that
	// can't have one, so both are rejected -- keyed on the field being present,
	// not on whether it carried content.
	for _, prefix := range []string{"a", "w", "g"} {
		for _, tc := range []struct {
			name       string
			activation []byte
		}{
			{"with content", []byte(`{"Type":"com.apple.activation.simple"}`)},
			{"explicitly emptied", nil},
		} {
			t.Run(prefix+" "+tc.name, func(t *testing.T) {
				err := svc.UpdateMDMConfigProfile(ctx, prefix+uuid.NewString(), "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.SetSlice(tc.activation), nil, nil, nil)
				require.Error(t, err)
				assert.ErrorContains(t, err, ActivationUnsupportedProfileErrorMsg)
			})
		}
	}
}

func TestMDMBatchSetProfiles(t *testing.T) {
	ds := new(mock.Store)
	mockDuplicateStringGroupsExactMatch(ds)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})

	origAppCfg := &fleet.AppConfig{
		OrgInfo: fleet.OrgInfo{
			OrgName: "Foo Inc.",
		},
		ServerSettings: fleet.ServerSettings{
			ServerURL: "https://foo.example.com",
		},
		MDM: fleet.MDM{
			EnabledAndConfigured:        true,
			WindowsEnabledAndConfigured: true,
			AndroidEnabledAndConfigured: true,
		},
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return origAppCfg, nil
	}

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		return &fleet.Team{ID: 1, Name: name}, nil
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, id uint) (*fleet.Team, error) {
		return &fleet.Team{ID: id, Name: "team"}, nil
	}
	ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile,
		winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string,
		hostUUIDs []string,
	) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
		return nil
	}
	ds.ListAppleDDMAssetsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) {
		return nil, nil
	}
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}

	testCases := []struct {
		name           string
		user           *fleet.User
		premium        bool
		teamID         *uint
		teamName       *string
		profiles       []fleet.MDMProfileBatchPayload
		wantErr        string
		dryRun         bool
		appCfgOverride *(func(*fleet.AppConfig))
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			nil,
			"",
			false,
			nil,
		},
		{
			"global admin, team",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			ptr.Uint(1),
			nil,
			nil,
			"",
			false,
			nil,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			false,
			nil,
			nil,
			nil,
			"",
			false,
			nil,
		},
		{
			"global maintainer, team",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			true,
			ptr.Uint(1),
			nil,
			nil,
			"",
			false,
			nil,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			false,
			nil,
			nil,
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"team admin, DOES belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			ptr.Uint(1),
			nil,
			nil,
			"",
			false,
			nil,
		},
		{
			"team admin, DOES belong to team by name",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			nil,
			ptr.String("team"),
			nil,
			"",
			false,
			nil,
		},
		{
			"team admin, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}},
			true,
			ptr.Uint(1),
			nil,
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"team admin, DOES NOT belong to team by name",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}},
			true,
			nil,
			ptr.String("team"),
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"team maintainer, DOES belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			ptr.Uint(1),
			nil,
			nil,
			"",
			false,
			nil,
		},
		{
			"team maintainer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}}},
			true,
			ptr.Uint(1),
			nil,
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"team observer, DOES belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			ptr.Uint(1),
			nil,
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"team observer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}}},
			true,
			ptr.Uint(1),
			nil,
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"user no roles",
			&fleet.User{ID: 1337},
			false,
			nil,
			nil,
			nil,
			authz.ForbiddenErrorMessage,
			false,
			nil,
		},
		{
			"team id with free license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			ptr.Uint(1),
			nil,
			nil,
			ErrMissingLicense.Error(),
			false,
			nil,
		},
		{
			"team name with free license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			ptr.String("team"),
			nil,
			ErrMissingLicense.Error(),
			false,
			nil,
		},
		{
			"self_service with free license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{{Name: "N1", Contents: mobileconfigForTest("N1", "I1"), SelfService: true}},
			ErrMissingLicense.Error(),
			false,
			nil,
		},
		{
			"hidden with free license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{{Name: "N1", Contents: syncMLForTest("./Foo/Bar"), Hidden: true}},
			ErrMissingLicense.Error(),
			false,
			nil,
		},
		{
			"team id and name specified",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			ptr.Uint(1),
			ptr.String("team"),
			nil,
			"cannot specify both fleet_id and fleet_name",
			false,
			nil,
		},
		{
			"duplicate macOS profile name",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			ptr.Uint(1),
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
				{Contents: mobileconfigForTest("N1", "I2")},
			},
			`More than one configuration profile have the same name (PayloadDisplayName): "N1"`,
			false,
			nil,
		},
		{
			"duplicate macOS profile identifier",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			ptr.Uint(1),
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
				{Name: "N2", Contents: mobileconfigForTest("N2", "I2")},
				{Name: "N3", Contents: mobileconfigForTest("N3", "I1")},
			},
			`More than one configuration profile have the same identifier (PayloadIdentifier): "I1"`,
			false,
			nil,
		},
		{
			"only macOS",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
				{Name: "N2", Contents: mobileconfigForTest("N2", "I2")},
				{Name: "N3", Contents: mobileconfigForTest("N3", "I3 $FLEET_VAR_HOST_END_USER_IDP_USERNAME")},
				{Name: "N4", Contents: declBytesForTest("D1", "d1content")},
			},
			``,
			false,
			nil,
		},
		{
			"macOS profile with a removed Fleet variable",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
				{Name: "N2", Contents: mobileconfigForTest("N2", "I2 ${FLEET_VAR_HOST_END_USER_EMAIL_IDP}")},
			},
			`The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore.`,
			false,
			nil,
		},
		{
			"dry run of profiles with a removed Fleet variable and a secret",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: androidConfigProfileForTest(t, "A1 $FLEET_SECRET_X $FLEET_VAR_HOST_END_USER_EMAIL_IDP", nil).RawJSON},
				{Name: "N2", Contents: []byte(strings.ReplaceAll(string(mobileconfigForTest("N2", "I2", "HOST_END_USER_EMAIL_IDP")),
					"$FLEET_VAR_HOST_END_USER_EMAIL_IDP", "$FLEET_SECRET_X ${FLEET_VAR_HOST_END_USER_EMAIL_IDP}"))},
			},
			`The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore.`,
			true,
			nil,
		},
		{
			"Android profile with a removed Fleet variable",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: androidConfigProfileForTest(t, "A1", nil).RawJSON},
				{Name: "N2", Contents: androidConfigProfileForTest(t, "A2 $FLEET_VAR_HOST_END_USER_EMAIL_IDP", nil).RawJSON},
			},
			`The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore.`,
			false,
			nil,
		},
		{
			"mixed profiles",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: syncMLForTest("./foo/bar")},
				{Name: "N2", Contents: syncMLForTest("./baz")},
				{Name: "N3", Contents: syncMLForTest("./zab")},
				{Name: "N4", Contents: mobileconfigForTest("N4", "I1")},
				{Name: "N5", Contents: mobileconfigForTest("N5", "I2")},
				{Name: "N6", Contents: mobileconfigForTest("N6", "I3")},
				{Name: "N7", Contents: androidConfigProfileForTest(t, "A1", nil).RawJSON},
				{Name: "N8", Contents: androidConfigProfileForTest(t, "A2", nil).RawJSON},
			},
			``,
			false,
			nil,
		},
		{
			"only windows",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: syncMLForTest("./foo/bar")},
				{Name: "N2", Contents: syncMLForTest("./baz")},
				{Name: "N3", Contents: syncMLForTest("./zab")},
			},
			``,
			false,
			nil,
		},
		{
			"FileVault payload requires Premium",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{
					Name: "foo", Contents: []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
			<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
			<plist version="1.0">
			<dict>
				<key>PayloadContent</key>
				<array>
					<dict>
						<key>Enable</key>
						<string>On</string>
						<key>PayloadDisplayName</key>
						<string>FileVault 2</string>
						<key>PayloadIdentifier</key>
						<string>com.apple.MCX.FileVault2.A5874654-D6BA-4649-84B5-43847953B369</string>
						<key>PayloadType</key>
						<string>%s</string>
						<key>PayloadUUID</key>
						<string>A5874654-D6BA-4649-84B5-43847953B369</string>
						<key>PayloadVersion</key>
						<integer>1</integer>
					</dict>
				</array>
				<key>PayloadDisplayName</key>
				<string>Config Profile Name</string>
				<key>PayloadIdentifier</key>
				<string>com.example.config.FE42D0A2-DBA9-4B72-BC67-9288665B8D59</string>
				<key>PayloadType</key>
				<string>Configuration</string>
				<key>PayloadUUID</key>
				<string>FE42D0A2-DBA9-4B72-BC67-9288665B8D59</string>
				<key>PayloadVersion</key>
				<integer>1</integer>
			</dict>
			</plist>`, mobileconfig.FleetFileVaultPayloadType)),
				},
			},
			`Profile "foo" requires Fleet Premium license`,
			false,
			nil,
		},
		{
			"FileVault payload allowed on Premium",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{
					Name: "foo", Contents: []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
			<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
			<plist version="1.0">
			<dict>
				<key>PayloadContent</key>
				<array>
					<dict>
						<key>Enable</key>
						<string>On</string>
						<key>PayloadDisplayName</key>
						<string>FileVault 2</string>
						<key>PayloadIdentifier</key>
						<string>com.apple.MCX.FileVault2.A5874654-D6BA-4649-84B5-43847953B369</string>
						<key>PayloadType</key>
						<string>%s</string>
						<key>PayloadUUID</key>
						<string>A5874654-D6BA-4649-84B5-43847953B369</string>
						<key>PayloadVersion</key>
						<integer>1</integer>
					</dict>
				</array>
				<key>PayloadDisplayName</key>
				<string>Config Profile Name</string>
				<key>PayloadIdentifier</key>
				<string>com.example.config.FE42D0A2-DBA9-4B72-BC67-9288665B8D59</string>
				<key>PayloadType</key>
				<string>Configuration</string>
				<key>PayloadUUID</key>
				<string>FE42D0A2-DBA9-4B72-BC67-9288665B8D59</string>
				<key>PayloadVersion</key>
				<integer>1</integer>
			</dict>
			</plist>`, mobileconfig.FleetFileVaultPayloadType)),
				},
			},
			"",
			false,
			nil,
		},
		{
			"unsupported Apple config profile Fleet variable",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N4", Contents: mobileconfigForTest("N4", "I${FLEET_VAR_BOZO}1")},
			},
			"Fleet variable",
			false,
			nil,
		},
		{
			"unsupported Apple declaration Fleet variable",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N4", Contents: declBytesForTest("D1", "d1content ${FLEET_VAR_BOZO}")},
			},
			"Fleet variable",
			false,
			nil,
		},
		{
			"unsupported Windows Fleet variable",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: syncMLForTest("./foo/$FLEET_VAR_BOZO/bar")},
			},
			"Fleet variable",
			false,
			nil,
		},
		{
			"unsupported fleet variable in android config is rejected",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: androidConfigProfileForTest(t, "$FLEET_VAR_BOZO", nil).RawJSON},
			},
			"Fleet variable",
			false,
			nil,
		},
		{
			"supported fleet variable in android config is accepted",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: androidConfigProfileForTest(t, "$FLEET_VAR_HOST_UUID", nil).RawJSON},
			},
			"",
			false,
			nil,
		},
		{
			"duplicate android config profile names",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: androidConfigProfileForTest(t, "A1", nil).RawJSON},
				{Name: "N1", Contents: androidConfigProfileForTest(t, "A2", nil).RawJSON},
			},
			"duplicate json by name",
			false,
			nil,
		},
		{
			"premium-only android profile without premium license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "systemUpdate", Contents: json.RawMessage([]byte(`{"systemUpdate": {"type": "AUTOMATIC"}}`))},
			},
			`Android OS updates ("systemUpdate") is Fleet Premium only.`,
			false,
			nil,
		},
		{
			"premium-only android profile with premium license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "systemUpdate", Contents: json.RawMessage([]byte(`{"systemUpdate": {"type": "AUTOMATIC"}}`))},
			},
			"",
			false,
			nil,
		},
		{
			"profiles have variable validation on dry-run",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I${FLEET_VAR_BOZO}1")},
			},
			"Fleet variable",
			true,
			nil,
		},
		{
			"profiles with include all labels fails on free license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1"), LabelsIncludeAll: []string{"a"}},
			},
			"Scoping configuration profiles with labels requires Fleet Premium license",
			true,
			nil,
		},
		{
			"profiles with include any labels fails on free license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1"), LabelsIncludeAny: []string{"a"}},
			},
			"Scoping configuration profiles with labels requires Fleet Premium license",
			true,
			nil,
		},
		{
			"profiles with exclude labels fails on free license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1"), LabelsExcludeAny: []string{"a"}},
			},
			"Scoping configuration profiles with labels requires Fleet Premium license",
			true,
			nil,
		},
		{
			"apple mdm off fails with profiles",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
			},
			fleet.AppleMDMNotConfiguredMessage,
			true,
			new(func(appCfg *fleet.AppConfig) {
				appCfg.MDM.EnabledAndConfigured = false
			}),
		},
		{
			"apple mdm off fails with declarations",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: declBytesForTest("N1", "I1")},
			},
			fleet.AppleMDMNotConfiguredMessage,
			true,
			new(func(appCfg *fleet.AppConfig) {
				appCfg.MDM.EnabledAndConfigured = false
			}),
		},
		{
			"apple mdm off fails with both profiles and declarations",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
				{Name: "N2", Contents: declBytesForTest("N2", "I2")},
			},
			fleet.AppleMDMNotConfiguredMessage,
			true,
			new(func(appCfg *fleet.AppConfig) {
				appCfg.MDM.EnabledAndConfigured = false
			}),
		},
		{
			"declaration with empty name fails",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			nil,
			nil,
			[]fleet.MDMProfileBatchPayload{
				{Name: "", Contents: declBytesForTest("N1", "I1")},
			},
			"Couldn't edit configuration_profiles. Profile name can't be empty.",
			false,
			nil,
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				ds.BatchSetMDMProfilesFuncInvoked = false
				ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
					return origAppCfg, nil
				}
			}()

			appCfg := *origAppCfg
			if tt.appCfgOverride != nil {
				(*tt.appCfgOverride)(&appCfg)
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &appCfg, nil
			}

			// prepare the context with the user and license
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})
			tier := fleet.TierFree
			if tt.premium {
				tier = fleet.TierPremium
			}
			ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: tier})

			err := svc.BatchSetMDMProfiles(ctx, tt.teamID, tt.teamName, tt.profiles, tt.dryRun, false, nil, nil, false, false)
			if tt.wantErr == "" {
				require.NoError(t, err)
				require.True(t, ds.BatchSetMDMProfilesFuncInvoked)
				return
			}
			require.Error(t, err)
			require.ErrorContains(t, err, tt.wantErr)
			require.False(t, ds.BatchSetMDMProfilesFuncInvoked)
		})
	}
}

func TestMDMBatchSetProfilesAppleConfigProfileScopeValidation(t *testing.T) {
	ds := new(mock.Store)
	mockDuplicateStringGroupsExactMatch(ds)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})

	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}

	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}

	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}

	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
		for _, cp := range cps {
			if cp.Name == "conflicting" {
				return errors.New("conflicting scopes")
			}
		}
		return nil
	}

	profiles := []fleet.MDMProfileBatchPayload{
		{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
		{Name: "conflicting", Contents: mobileconfigForTest("conflicting", "I2")},
	}

	// Test dry-run
	err := svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, true, false, nil, nil, false, false)
	require.Error(t, err)
	require.ErrorContains(t, err, "conflicting scopes")

	// Test actual run
	err = svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, false, false, nil, nil, false, false)
	require.Error(t, err)
	require.ErrorContains(t, err, "conflicting scopes")
}

func TestMDMBatchSetProfilesDiskEncryptionFree(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}, SkipCreateTestUsers: true})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true}}, nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}

	for _, c := range []struct {
		name    string
		profile fleet.MDMProfileBatchPayload
	}{
		{"FileVault", fleet.MDMProfileBatchPayload{Name: "Disk A", Contents: mobileconfigForTestWithContent("Disk A", "I2", "II2", mobileconfig.FleetFileVaultPayloadType, "")}},
		{"BitLocker", fleet.MDMProfileBatchPayload{Name: "Disk W", Contents: syncMLForTest("./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			profiles := []fleet.MDMProfileBatchPayload{{Name: "N1", Contents: mobileconfigForTest("N1", "I1")}, c.profile}
			err := svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, true, false, nil, nil, false, false)
			require.ErrorIs(t, err, fleet.ErrMissingLicense)
			require.ErrorContains(t, err, fmt.Sprintf("Profile %q requires Fleet Premium license", c.profile.Name))
		})
	}
}

func TestMDMBatchSetProfilesDiskEncryptionFlags(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	var enforced bool
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		ac := &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true}}
		ac.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(enforced)
		ac.MDM.WindowsSettings.EnableDiskEncryption = optjson.SetBool(enforced)
		return ac, nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
		return nil
	}
	ds.GetDuplicateStringGroupsUnderCollationFunc = func(ctx context.Context, values []string) ([]fleet.DuplicateStringGroup, error) {
		return nil, nil
	}
	stored := map[string]bool{}
	ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile,
		winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables,
	) (fleet.MDMProfilesUpdates, error) {
		for _, p := range macProfiles {
			stored[p.Name] = p.HasFileVaultPayload
			stored[p.Name+" escrow"] = p.HasFDERecoveryKeyEscrowPayload
		}
		for _, p := range winProfiles {
			stored[p.Name] = p.TargetsBitLockerCSP
		}
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.GetMDMProfileChecksumsFunc = func(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
		return &fleet.MDMProfileChecksums{}, nil
	}

	profiles := []fleet.MDMProfileBatchPayload{
		{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
		{Name: "Disk A", Contents: mobileconfigForTestWithContent("Disk A", "I2", "II2", mobileconfig.FleetRecoveryKeyEscrowPayloadType, "")},
		{Name: "Disk W", Contents: syncMLForTest("./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption")},
		{Name: "Other W", Contents: syncMLForTest("./Device/Vendor/MSFT/Policy/Config/Camera/AllowCamera")},
	}
	require.NoError(t, svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, false, false, nil, nil, false, false))
	require.Equal(t, map[string]bool{
		"N1": false, "N1 escrow": false,
		"Disk A": true, "Disk A escrow": true,
		"Disk W": true, "Other W": false,
	}, stored)

	// Free accepts dontAllowFDEEnable and never runs the conflict check, even with enforcement saved before a downgrade.
	freeSvc, freeCtx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}, SkipCreateTestUsers: true})
	freeCtx = viewer.NewContext(freeCtx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	enforced = true
	dontAllowFDEEnable := strings.Replace(string(mobileconfigForTestWithContent("MCX", "I5", "II5", mobileconfig.FleetCustomSettingsPayloadType, "")),
		"<key>ShowRecoveryKey</key>", "<key>dontAllowFDEEnable</key><true/><key>ShowRecoveryKey</key>", 1)
	require.NoError(t, freeSvc.BatchSetMDMProfiles(freeCtx, nil, nil, []fleet.MDMProfileBatchPayload{{Name: "MCX", Contents: []byte(dontAllowFDEEnable)}},
		false, false, nil, nil, false, false))
	require.True(t, stored["MCX"])
}

// TestMDMBatchSetProfilesWindowsAssumeEnabled is a regression test ensuring the assume_enabled flag is only honored on dry runs
func TestMDMBatchSetProfilesWindowsAssumeEnabled(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})

	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	var windowsEnabled bool
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: windowsEnabled,
			},
		}, nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
		return nil
	}
	ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile,
		winProfiles []*fleet.MDMWindowsConfigProfile, macDecls []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables,
	) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string,
		hostUUIDs []string,
	) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}

	windowsProfiles := []fleet.MDMProfileBatchPayload{
		{Name: "win-profile", Contents: []byte(`<Replace></Replace>`)},
	}

	testCases := []struct {
		name           string
		windowsEnabled bool
		assumeEnabled  *bool
		dryRun         bool
		wantErr        string
		wantDSInvoked  bool
	}{
		{
			name:           "assume_enabled true on real run is a no-op when Windows MDM is disabled",
			windowsEnabled: false,
			assumeEnabled:  new(true),
			dryRun:         false,
			wantErr:        fleet.ErrWindowsMDMNotConfigured.Error(),
			wantDSInvoked:  false,
		},
		{
			// The legitimate GitOps dry-run flow
			name:           "assume_enabled true on dry run validates when Windows MDM is disabled",
			windowsEnabled: false,
			assumeEnabled:  new(true),
			dryRun:         true,
			wantErr:        "",
			wantDSInvoked:  false, // dry run never persists
		},
		{
			// The legitimate real run
			name:           "real run succeeds without assume_enabled when Windows MDM is enabled",
			windowsEnabled: true,
			assumeEnabled:  nil,
			dryRun:         false,
			wantErr:        "",
			wantDSInvoked:  true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			windowsEnabled = tc.windowsEnabled
			ds.BatchSetMDMProfilesFuncInvoked = false

			err := svc.BatchSetMDMProfiles(ctx, nil, nil, windowsProfiles, tc.dryRun, false, tc.assumeEnabled, nil, false, false)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantDSInvoked, ds.BatchSetMDMProfilesFuncInvoked)
		})
	}
}

func TestValidateProfiles(t *testing.T) {
	tests := []struct {
		name     string
		profiles []fleet.MDMProfileBatchPayload
		wantErr  bool
		errMsg   string
	}{
		{
			name: "Valid Darwin Profile",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "darwinProfile", Contents: []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>")},
			},
			wantErr: false,
		},
		{
			name: "Valid Windows Profile",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "windowsProfile", Contents: []byte("<replace><Target><LocURI>Custom/URI</LocURI></Target></replace>")},
			},
			wantErr: false,
		},
		{
			name: "Valid Android Profile",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "androidProfile", Contents: androidConfigProfileForTest(t, "Profile1", nil).RawJSON},
			},
			wantErr: false,
		},
		{
			name: "Invalid Profile",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "invalidProfile", Contents: []byte("invalid data")},
			},
			wantErr: true,
		},
		{
			name: "Mixed Valid and Invalid Profiles",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "validProfile", Contents: []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>")},
				{Name: "invalidProfile", Contents: []byte("invalid data")},
			},
			wantErr: true,
		},
		{
			name: "Empty Profile",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "emptyProfile", Contents: []byte("")},
			},
			wantErr: true,
		},
		{
			name: "Windows Profile With Deprecated Labels",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "windowsProfile", Labels: []string{"a"}, Contents: []byte("<replace><Target><LocURI>Custom/URI</LocURI></Target></replace>")},
			},
			wantErr: false,
		},
		{
			name: "Windows Profile With Excluded Labels",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "windowsProfile", LabelsExcludeAny: []string{"a"}, Contents: []byte("<replace><Target><LocURI>Custom/URI</LocURI></Target></replace>")},
			},
			wantErr: false,
		},
		{
			name: "Windows Profile With Included Labels",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "windowsProfile", LabelsIncludeAll: []string{"a"}, Contents: []byte("<replace><Target><LocURI>Custom/URI</LocURI></Target></replace>")},
			},
			wantErr: false,
		},
		{
			name: "Windows Profile With Mixed Labels",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "windowsProfile", Labels: []string{"z"}, LabelsIncludeAll: []string{"a"}, Contents: []byte("<replace><Target><LocURI>Custom/URI</LocURI></Target></replace>")},
			},
			wantErr: true,
		},
		{
			name: "Too large profile",
			profiles: []fleet.MDMProfileBatchPayload{
				{Name: "hugeprofile", Contents: []byte(strings.Repeat("a", 1024*1024+1))},
			},
			wantErr: true,
			errMsg:  "validation failed: mdm maximum configuration profile file size is 1 MB",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Convert slice to a map
			profiles := make(map[int]fleet.MDMProfileBatchPayload, len(tt.profiles))
			for i, profile := range tt.profiles {
				profiles[i] = profile
			}
			err := validateProfiles(profiles)
			if tt.wantErr {
				require.Error(t, err)
				if tt.errMsg != "" {
					require.Equal(t, tt.errMsg, err.Error())
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestBackwardsCompatProfilesParamUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name        string
		input       []byte
		expect      backwardsCompatProfilesParam
		expectError bool
	}{
		{
			name:        "empty input",
			input:       []byte(""),
			expect:      nil,
			expectError: false,
		},
		{
			name:        "null",
			input:       []byte("null"),
			expect:      nil,
			expectError: false,
		},
		{
			name:        "empty old format",
			input:       []byte(`{}`),
			expect:      backwardsCompatProfilesParam{},
			expectError: false,
		},
		{
			name:  "new format",
			input: []byte(`[{"name": "profile1", "contents": "Zm9vCg=="}, {"name": "profile2", "contents": "YmFyCg=="}]`),
			expect: backwardsCompatProfilesParam{
				{Name: "profile1", Contents: []byte("foo\n")},
				{Name: "profile2", Contents: []byte("bar\n")},
			},
			expectError: false,
		},
		{
			name:  "new format with labels",
			input: []byte(`[{"name": "profile1", "contents": "Zm9vCg==", "labels": ["foo", "bar"]}, {"name": "profile2", "contents": "YmFyCg=="}]`),
			expect: backwardsCompatProfilesParam{
				{Name: "profile1", Contents: []byte("foo\n"), Labels: []string{"foo", "bar"}},
				{Name: "profile2", Contents: []byte("bar\n")},
			},
			expectError: false,
		},
		{
			name:  "old format",
			input: []byte(`{"profile1": "Zm9vCg==", "profile2": "YmFyCg=="}`),
			expect: backwardsCompatProfilesParam{
				{Name: "profile1", Contents: []byte("foo\n")},
				{Name: "profile2", Contents: []byte("bar\n")},
			},
			expectError: false,
		},
		{
			name:        "invalid json",
			input:       []byte(`{invalid json}`),
			expect:      nil,
			expectError: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var bcp backwardsCompatProfilesParam
			err := bcp.UnmarshalJSON(tc.input)
			if tc.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expect == nil, bcp == nil)
				require.ElementsMatch(t, tc.expect, bcp)
			}
		})
	}
}

func TestMDMResendConfigProfileAuthz(t *testing.T) {
	ds := new(mock.Store)
	// while the config profiles are not premium-only, teams are and we want to test with teams.
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	testCases := []struct {
		name                               string
		user                               *fleet.User
		shouldFailGlobalRead               bool
		shouldFailTeamRead                 bool
		shouldFailGlobalWrite              bool // this write action includes batch resend to multiple hosts
		shouldFailTeamWrite                bool // this write action includes batch resend to multiple hosts
		shouldFailGlobalResendToSingleHost bool
		shouldFailTeamResendToSingleHost   bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			false,
			false,
			false,
			false,
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			false,
			false,
			false,
			false,
			false,
			false,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"global observer+",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserverPlus)},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"global gitops",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleGitOps)},
			false,
			false,
			false,
			false,
			// GitOps doesn't really need permissions to resend to specific hosts,
			// but we will keep this as-is to not break any workflows that might be using a
			// GitOps token to do a resend.
			false,
			false,
		},
		{
			"team admin, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			false,
			true,
			false,
			true,
			false,
		},
		{
			"team admin, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"team maintainer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			false,
			true,
			false,
			true,
			false,
		},
		{
			"team maintainer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"team observer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"team observer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"team observer+, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserverPlus}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"team observer+, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserverPlus}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"team gitops, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleGitOps}}},
			true,
			false,
			true,
			false,
			true,
			// GitOps doesn't really need permissions to resend to specific hosts,
			// but we will keep this as-is to not break any workflows that might be using a
			// GitOps token to do a resend.
			false,
		},
		{
			"team gitops, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleGitOps}}},
			true,
			true,
			true,
			true,
			true,
			true,
		},
		{
			"user no roles",
			&fleet.User{ID: 1337},
			true,
			true,
			true,
			true,
			true,
			true,
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
			},
		}, nil
	}

	ds.HostLiteFunc = func(ctx context.Context, hid uint) (*fleet.Host, error) {
		if hid == 1 {
			return &fleet.Host{ID: hid, UUID: "host-uuid-1", Platform: "darwin", TeamID: ptr.Uint(1)}, nil
		} else if hid == 1337 {
			return &fleet.Host{ID: hid, UUID: "host-uuid-no-team", Platform: "darwin", TeamID: nil}, nil
		}
		return nil, &notFoundErr{}
	}
	ds.GetMDMAppleConfigProfileFunc = func(ctx context.Context, pid string) (*fleet.MDMAppleConfigProfile, error) {
		var tid uint
		if pid == "a-team-1-profile" {
			tid = 1
		}
		return &fleet.MDMAppleConfigProfile{
			ProfileUUID: pid,
			TeamID:      &tid,
		}, nil
	}
	ds.GetHostMDMProfileInstallStatusFunc = func(ctx context.Context, hostUUID string, profUUID string) (fleet.MDMDeliveryStatus, error) {
		return fleet.MDMDeliveryFailed, nil
	}
	ds.ResendHostMDMProfileFunc = func(ctx context.Context, hostUUID, profUUID string) error {
		return nil
	}
	ds.BatchResendMDMProfileToHostsFunc = func(ctx context.Context, profUUID string, filters fleet.BatchResendMDMProfileFilters) (int64, error) {
		return 0, nil
	}

	checkShouldFail := func(t *testing.T, err error, shouldFail bool) {
		if !shouldFail {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
			require.Contains(t, err.Error(), authz.ForbiddenErrorMessage)
		}
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})
			// ds.TeamWithExtrasFunc = mockTeamFuncWithUser(tt.user)

			// test authz resend config profile (no team)
			err := svc.ResendHostMDMProfile(ctx, 1337, "a-no-team-profile")
			checkShouldFail(t, err, tt.shouldFailGlobalResendToSingleHost)
			err = svc.BatchResendMDMProfileToHosts(ctx, "a-no-team-profile", fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
			checkShouldFail(t, err, tt.shouldFailGlobalWrite)

			// test authz resend config profile (team 1)
			err = svc.ResendHostMDMProfile(ctx, 1, "a-team-1-profile")
			checkShouldFail(t, err, tt.shouldFailTeamResendToSingleHost)
			err = svc.BatchResendMDMProfileToHosts(ctx, "a-team-1-profile", fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
			checkShouldFail(t, err, tt.shouldFailTeamWrite)
		})
	}
}

func TestResendHostNameTemplate(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.HostLiteFunc = func(ctx context.Context, hid uint) (*fleet.Host, error) {
		return &fleet.Host{ID: hid, UUID: "host-uuid-1", Platform: "darwin", TeamID: new(uint(1))}, nil
	}

	adminCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	t.Run("resets a failed row and returns no error", func(t *testing.T) {
		failed := fleet.MDMDeliveryFailed
		ds.GetHostDeviceNameEnforcementFunc = func(ctx context.Context, hostUUID string) (*fleet.HostDeviceNameEnforcement, error) {
			return &fleet.HostDeviceNameEnforcement{HostUUID: hostUUID, Status: &failed}, nil
		}
		ds.ResendHostDeviceNameFuncInvoked = false
		ds.ResendHostDeviceNameFunc = func(ctx context.Context, hostUUID string) error { return nil }

		require.NoError(t, svc.ResendHostNameTemplate(adminCtx, 1))
		require.True(t, ds.ResendHostDeviceNameFuncInvoked)
	})

	t.Run("resets a verified row", func(t *testing.T) {
		verified := fleet.MDMDeliveryVerified
		ds.GetHostDeviceNameEnforcementFunc = func(ctx context.Context, hostUUID string) (*fleet.HostDeviceNameEnforcement, error) {
			return &fleet.HostDeviceNameEnforcement{HostUUID: hostUUID, Status: &verified}, nil
		}
		ds.ResendHostDeviceNameFuncInvoked = false
		ds.ResendHostDeviceNameFunc = func(ctx context.Context, hostUUID string) error { return nil }

		require.NoError(t, svc.ResendHostNameTemplate(adminCtx, 1))
		require.True(t, ds.ResendHostDeviceNameFuncInvoked)
	})

	t.Run("409 for pending, verifying, and queued (NULL) rows", func(t *testing.T) {
		pending := fleet.MDMDeliveryPending
		verifying := fleet.MDMDeliveryVerifying
		for _, status := range []*fleet.MDMDeliveryStatus{&pending, &verifying, nil} {
			ds.GetHostDeviceNameEnforcementFunc = func(ctx context.Context, hostUUID string) (*fleet.HostDeviceNameEnforcement, error) {
				return &fleet.HostDeviceNameEnforcement{HostUUID: hostUUID, Status: status}, nil
			}
			ds.ResendHostDeviceNameFuncInvoked = false

			err := svc.ResendHostNameTemplate(adminCtx, 1)
			require.Error(t, err)
			require.Contains(t, err.Error(), "can't be resent")
			require.False(t, ds.ResendHostDeviceNameFuncInvoked)
		}
	})

	t.Run("404 when the host is not enforced", func(t *testing.T) {
		ds.GetHostDeviceNameEnforcementFunc = func(ctx context.Context, hostUUID string) (*fleet.HostDeviceNameEnforcement, error) {
			return nil, newNotFoundError()
		}
		ds.ResendHostDeviceNameFuncInvoked = false

		err := svc.ResendHostNameTemplate(adminCtx, 1)
		require.Error(t, err)
		// The error carries a 404 status.
		var statusErr interface{ Status() int }
		require.ErrorAs(t, err, &statusErr)
		require.Equal(t, http.StatusNotFound, statusErr.Status())
		require.False(t, ds.ResendHostDeviceNameFuncInvoked)
	})

	t.Run("authz matches profile resend", func(t *testing.T) {
		failed := fleet.MDMDeliveryFailed
		ds.GetHostDeviceNameEnforcementFunc = func(ctx context.Context, hostUUID string) (*fleet.HostDeviceNameEnforcement, error) {
			return &fleet.HostDeviceNameEnforcement{HostUUID: hostUUID, Status: &failed}, nil
		}
		ds.ResendHostDeviceNameFunc = func(ctx context.Context, hostUUID string) error { return nil }

		// team observer on the host's team is denied
		observerCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{
			Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}},
		}})
		require.Error(t, svc.ResendHostNameTemplate(observerCtx, 1))

		// maintainer of a different team is denied
		otherTeamCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{
			Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}},
		}})
		require.Error(t, svc.ResendHostNameTemplate(otherTeamCtx, 1))

		// maintainer of the host's team is allowed
		teamMaintainerCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{
			Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}},
		}})
		require.NoError(t, svc.ResendHostNameTemplate(teamMaintainerCtx, 1))

		// GitOps is allowed (parity with profile resend): GitOps manages host name
		// templates, so it can also resend.
		gitopsCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleGitOps)}})
		require.NoError(t, svc.ResendHostNameTemplate(gitopsCtx, 1))
	})

	t.Run("no-team host resend works for a global admin", func(t *testing.T) {
		ds.HostLiteFunc = func(ctx context.Context, hid uint) (*fleet.Host, error) {
			return &fleet.Host{ID: hid, UUID: "no-team-uuid", Platform: "darwin", TeamID: nil}, nil
		}
		failed := fleet.MDMDeliveryFailed
		ds.GetHostDeviceNameEnforcementFunc = func(ctx context.Context, hostUUID string) (*fleet.HostDeviceNameEnforcement, error) {
			return &fleet.HostDeviceNameEnforcement{HostUUID: hostUUID, Status: &failed}, nil
		}
		ds.ResendHostDeviceNameFuncInvoked = false
		ds.ResendHostDeviceNameFunc = func(ctx context.Context, hostUUID string) error { return nil }

		require.NoError(t, svc.ResendHostNameTemplate(adminCtx, 1))
		require.True(t, ds.ResendHostDeviceNameFuncInvoked)

		// A team-scoped user is still forbidden on a No-team host: its team-scoped
		// authz targets the global scope (host.TeamID == nil), which a team role
		// can't write, and the uniform forbidden error can't be used as an oracle
		// to distinguish No-team hosts from hosts in other teams.
		ds.GetHostDeviceNameEnforcementFuncInvoked = false
		teamMaintainerCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{
			Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}},
		}})
		err := svc.ResendHostNameTemplate(teamMaintainerCtx, 1)
		require.Error(t, err)
		require.Contains(t, err.Error(), authz.ForbiddenErrorMessage)
		require.False(t, ds.GetHostDeviceNameEnforcementFuncInvoked)
	})

	t.Run("free tier returns ErrMissingLicense before any authz or DB access", func(t *testing.T) {
		freeDS := new(mock.Store)
		freeSvc, freeCtx := newTestService(t, freeDS, nil, nil, &TestServerOpts{
			License: &fleet.LicenseInfo{Tier: fleet.TierFree}, SkipCreateTestUsers: true,
		})
		adminFreeCtx := viewer.NewContext(freeCtx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

		err := freeSvc.ResendHostNameTemplate(adminFreeCtx, 1)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
		// The license check short-circuits before loading the host or touching the row.
		require.False(t, freeDS.HostLiteFuncInvoked)
		require.False(t, freeDS.ResendHostDeviceNameFuncInvoked)
	})
}

func TestUpdateMDMHostNameTemplateValidatesCustomHostVitals(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
	adminCtx := viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	// Simulate the real datastore: only vital id 1 exists.
	ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
		var malformed []string
		var missing []uint
		for _, d := range documents {
			malformed = append(malformed, fleet.ContainsMalformedCustomHostVitalRefs(d)...)
			for _, id := range fleet.FindCustomHostVitalIDs(d) {
				if id != 1 {
					missing = append(missing, id)
				}
			}
		}
		if len(malformed) > 0 {
			return &fleet.InvalidCustomHostVitalRefError{Refs: malformed}
		}
		if len(missing) > 0 {
			return &fleet.MissingCustomHostVitalsError{MissingIDs: missing}
		}
		return nil
	}

	t.Run("unknown vital id is rejected", func(t *testing.T) {
		err := svc.UpdateMDMHostNameTemplate(adminCtx, nil, "WS-$FLEET_HOST_VITAL_999")
		require.Error(t, err)
		require.Contains(t, err.Error(), "FLEET_HOST_VITAL_999")
		require.Contains(t, err.Error(), "is not defined")
		require.True(t, ds.ValidateReferencedCustomHostVitalsFuncInvoked)
	})

	t.Run("malformed vital ref is rejected", func(t *testing.T) {
		ds.ValidateReferencedCustomHostVitalsFuncInvoked = false
		err := svc.UpdateMDMHostNameTemplate(adminCtx, nil, "WS-$FLEET_HOST_VITAL_asset_tag")
		require.Error(t, err)
		require.Contains(t, err.Error(), "must be a custom host vital ID")
		require.True(t, ds.ValidateReferencedCustomHostVitalsFuncInvoked)
	})

	t.Run("known vital id passes validation and is persisted", func(t *testing.T) {
		ds.ValidateReferencedCustomHostVitalsFuncInvoked = false
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		var savedTemplate string
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			savedTemplate = conf.MDM.HostNameTemplate.Value
			return nil
		}
		svc.SetEnterpriseOverrides(fleet.EnterpriseOverrides{
			ApplyHostNameTemplateChange: func(ctx context.Context, team *fleet.Team, nameTemplate string) error { return nil },
		})

		err := svc.UpdateMDMHostNameTemplate(adminCtx, nil, "WS-$FLEET_HOST_VITAL_1")
		require.NoError(t, err)
		require.True(t, ds.ValidateReferencedCustomHostVitalsFuncInvoked)
		require.Equal(t, "WS-$FLEET_HOST_VITAL_1", savedTemplate)
	})

	t.Run("infrastructure failure propagates instead of being reported as invalid input", func(t *testing.T) {
		ds.ValidateReferencedCustomHostVitalsFuncInvoked = false
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			return ctxerr.Wrap(ctx, errors.New("connection refused"), "validating custom host vitals")
		}

		err := svc.UpdateMDMHostNameTemplate(adminCtx, nil, "WS-$FLEET_HOST_VITAL_1")
		require.Error(t, err)
		require.True(t, ds.ValidateReferencedCustomHostVitalsFuncInvoked)
		require.Contains(t, err.Error(), "connection refused")
		var invalidArgErr *fleet.InvalidArgumentError
		require.NotErrorAs(t, err, &invalidArgErr, "an infrastructure failure must not be reported as invalid input (422)")
	})
}

func TestBatchSetMDMProfilesLabels(t *testing.T) {
	ds := new(mock.Store)
	mockDuplicateStringGroupsExactMatch(ds)
	// while the config profiles are not premium-only, teams are and we want to test with teams.
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
	_ = ctx

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
		return &fleet.Team{
			ID:   tid,
			Name: "team1",
		}, nil
	}
	ds.ListAppleDDMAssetsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) {
		return nil, nil
	}

	type ProfileLabels struct {
		IncludeAll bool
		IncludeAny bool
		ExcludeAny bool
	}

	profileLabels := map[string]*ProfileLabels{}

	ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile, macDeclarations []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables) (updates fleet.MDMProfilesUpdates, err error) {
		for _, profile := range macProfiles {
			profileLabels[profile.Name] = &ProfileLabels{}
			if len(profile.LabelsIncludeAll) > 0 {
				assert.True(t, profile.LabelsIncludeAll[0].RequireAll, "profile label missing RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAll[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAll = true
			}
			if len(profile.LabelsIncludeAny) > 0 {
				assert.False(t, profile.LabelsIncludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAny[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAny = true
			}
			if len(profile.LabelsExcludeAny) > 0 {
				assert.False(t, profile.LabelsExcludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.True(t, profile.LabelsExcludeAny[0].Exclude, "profile label should have Exclude: %s", profile.Name)
				profileLabels[profile.Name].ExcludeAny = true
			}
		}

		for _, profile := range winProfiles {
			profileLabels[profile.Name] = &ProfileLabels{}
			if len(profile.LabelsIncludeAll) > 0 {
				assert.True(t, profile.LabelsIncludeAll[0].RequireAll, "profile label missing RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAll[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAll = true
			}
			if len(profile.LabelsIncludeAny) > 0 {
				assert.False(t, profile.LabelsIncludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAny[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAny = true
			}
			if len(profile.LabelsExcludeAny) > 0 {
				assert.False(t, profile.LabelsExcludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.True(t, profile.LabelsExcludeAny[0].Exclude, "profile label should have Exclude: %s", profile.Name)
				profileLabels[profile.Name].ExcludeAny = true
			}
		}

		for _, profile := range macDeclarations {
			profileLabels[profile.Name] = &ProfileLabels{}
			if len(profile.LabelsIncludeAll) > 0 {
				assert.True(t, profile.LabelsIncludeAll[0].RequireAll, "profile label missing RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAll[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAll = true
			}
			if len(profile.LabelsIncludeAny) > 0 {
				assert.False(t, profile.LabelsIncludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAny[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAny = true
			}
			if len(profile.LabelsExcludeAny) > 0 {
				assert.False(t, profile.LabelsExcludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.True(t, profile.LabelsExcludeAny[0].Exclude, "profile label should have Exclude: %s", profile.Name)
				profileLabels[profile.Name].ExcludeAny = true
			}
		}

		for _, profile := range androidProfiles {
			profileLabels[profile.Name] = &ProfileLabels{}
			if len(profile.LabelsIncludeAll) > 0 {
				assert.True(t, profile.LabelsIncludeAll[0].RequireAll, "profile label missing RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAll[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAll = true
			}
			if len(profile.LabelsIncludeAny) > 0 {
				assert.False(t, profile.LabelsIncludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.False(t, profile.LabelsIncludeAny[0].Exclude, "profile label shouldn't have Exclude: %s", profile.Name)
				profileLabels[profile.Name].IncludeAny = true
			}
			if len(profile.LabelsExcludeAny) > 0 {
				assert.False(t, profile.LabelsExcludeAny[0].RequireAll, "profile label shouldn't have RequireAll: %s", profile.Name)
				assert.True(t, profile.LabelsExcludeAny[0].Exclude, "profile label should have Exclude: %s", profile.Name)
				profileLabels[profile.Name].ExcludeAny = true
			}
		}

		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	var labelID uint
	ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
		m := map[string]uint{}
		for _, label := range names {
			if label != "baddy" {
				labelID++
				m[label] = labelID
			}
		}
		return m, nil
	}
	ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
		m := map[string]*fleet.Label{}
		for _, name := range names {
			if name != "baddy" {
				labelID++
				m[name] = &fleet.Label{
					ID:   labelID,
					Name: name,
				}
			}
		}
		return m, nil
	}
	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
		return nil
	}

	profiles := []fleet.MDMProfileBatchPayload{
		// macOS
		{
			Name:             "MIncAll",
			Contents:         mobileconfigForTest("MIncAll", "1"),
			LabelsIncludeAll: []string{"a", "b"},
		},
		{
			Name:             "MIncAny",
			Contents:         mobileconfigForTest("MIncAny", "2"),
			LabelsIncludeAny: []string{"a", "b"},
		},
		{
			Name:             "MExclAny",
			Contents:         mobileconfigForTest("MExclAny", "3"),
			LabelsExcludeAny: []string{"a", "b"},
		},
		// Windows
		{
			Name:             "WIncAll",
			Contents:         syncMLForTest("./Foo/Bar"),
			LabelsIncludeAll: []string{"a", "b"},
		},
		{
			Name:             "WIncAny",
			Contents:         syncMLForTest("./Foo/Barz"),
			LabelsIncludeAny: []string{"a", "b"},
		},
		{
			Name:             "WExclAny",
			Contents:         syncMLForTest("./Foo/Barf"),
			LabelsExcludeAny: []string{"a", "b"},
		},
		// Declarative
		{
			Name:             "DIncAll",
			Contents:         declarationForTest("DIncAll"),
			LabelsIncludeAll: []string{"a", "b"},
		},
		{
			Name:             "DIncAny",
			Contents:         declarationForTest("DIncAny"),
			LabelsIncludeAny: []string{"a", "b"},
		},
		{
			Name:             "DExclAny",
			Contents:         declarationForTest("DExclAny"),
			LabelsExcludeAny: []string{"a", "b"},
		},
		// Android
		{
			Name:             "AIncAll",
			Contents:         androidConfigProfileForTest(t, "AIncAll", nil).RawJSON,
			LabelsIncludeAll: []string{"a", "b"},
		},
		{
			Name:             "AIncAny",
			Contents:         androidConfigProfileForTest(t, "AIncAny", nil).RawJSON,
			LabelsIncludeAny: []string{"a", "b"},
		},
		{
			Name:             "AExclAny",
			Contents:         androidConfigProfileForTest(t, "AExclAny", nil).RawJSON,
			LabelsExcludeAny: []string{"a", "b"},
		},
	}

	authCtx := test.UserContext(ctx, test.UserAdmin)

	err := svc.BatchSetMDMProfiles(authCtx, new(uint(1)), nil, profiles, false, false, new(true), nil, false, false)
	require.NoError(t, err)

	assert.Equal(t, ProfileLabels{IncludeAll: true}, *profileLabels["MIncAll"])
	assert.Equal(t, ProfileLabels{IncludeAny: true}, *profileLabels["MIncAny"])
	assert.Equal(t, ProfileLabels{ExcludeAny: true}, *profileLabels["MExclAny"])

	assert.Equal(t, ProfileLabels{IncludeAll: true}, *profileLabels["WIncAll"])
	assert.Equal(t, ProfileLabels{IncludeAny: true}, *profileLabels["WIncAny"])
	assert.Equal(t, ProfileLabels{ExcludeAny: true}, *profileLabels["WExclAny"])

	assert.Equal(t, ProfileLabels{IncludeAll: true}, *profileLabels["DIncAll"])
	assert.Equal(t, ProfileLabels{IncludeAny: true}, *profileLabels["DIncAny"])
	assert.Equal(t, ProfileLabels{ExcludeAny: true}, *profileLabels["DExclAny"])

	assert.Equal(t, ProfileLabels{IncludeAll: true}, *profileLabels["AIncAll"])
	assert.Equal(t, ProfileLabels{IncludeAny: true}, *profileLabels["AIncAny"])
	assert.Equal(t, ProfileLabels{ExcludeAny: true}, *profileLabels["AExclAny"])

	// Test that a bad label doesn't pass validation...
	err = svc.BatchSetMDMProfiles(authCtx, new(uint(1)), nil, []fleet.MDMProfileBatchPayload{{
		Name:             "Baddy",
		Contents:         declarationForTest("Baddy"),
		LabelsExcludeAny: []string{"baddy"},
	}}, false, false, new(true), nil, false, false)
	require.Error(t, err)
	require.ErrorContains(t, err, `Label "baddy" doesn't exist. Please remove the label from the configuration profile.`)

	// ...unless we're in dry run mode
	err = svc.BatchSetMDMProfiles(authCtx, new(uint(1)), nil, []fleet.MDMProfileBatchPayload{{
		Name:             "Baddy",
		Contents:         declarationForTest("Baddy"),
		LabelsExcludeAny: []string{"baddy"},
	}}, true, false, new(true), nil, false, false)
	require.NoError(t, err)
}

// TestBatchSetMDMProfilesOSUpdates exercises the OS-updates handling in
// BatchSetMDMProfiles for both platforms: rejecting more than one OS updates
// profile per team, rejecting when OS updates are already configured via Fleet
// settings, and recording the profile in the update-settings tracking table on a
// valid run.
func TestBatchSetMDMProfilesOSUpdates(t *testing.T) {
	var teamID *uint

	// appleOSUpdate is a DDM declaration of the software-update enforcement type;
	// windowsOSUpdate is a syncML profile under the Windows Update policy path.
	// Both are detected by the batch path as OS updates profiles.
	appleOSUpdate := func(name, ident string) fleet.MDMProfileBatchPayload {
		return fleet.MDMProfileBatchPayload{Name: name, Contents: declarationForTestWithType(ident, apple_mdm.DeclarationTypeSoftwareUpdate)}
	}
	windowsOSUpdate := func(name, leaf string) fleet.MDMProfileBatchPayload {
		return fleet.MDMProfileBatchPayload{Name: name, Contents: syncMLForTest("./Device" + syncml.FleetOSUpdateTargetLocURI + leaf)}
	}

	// Same type once JSON-decoded, but not a literal match for the type string.
	appleEscapedOSUpdate := fleet.MDMProfileBatchPayload{Name: "apple-os-escaped", Contents: []byte(`{
		"Type": "com.apple.configuration.softwareupdate.enforcement.specifi\u0063",
		"Identifier": "os-update-escaped",
		"Payload": {"TargetOSVersion": "15.4.1", "TargetLocalDateTime": "2025-07-01T19:00:00"}
	}`)}
	// A different declaration type that mentions the software-update type in its payload.
	appleDecoy := fleet.MDMProfileBatchPayload{Name: "apple-decoy", Contents: []byte(`{
		"Type": "com.apple.configuration.decoy",
		"Identifier": "decoy",
		"Payload": {"Echo": "` + apple_mdm.DeclarationTypeSoftwareUpdate + `"}
	}`)}
	// Same LocURI once XML-decoded ("&#101;" is "e").
	windowsEscapedOSUpdate := fleet.MDMProfileBatchPayload{
		Name: "win-os-escaped", Contents: syncMLForTest("./Device/Vendor/MSFT/Policy/Config/Updat&#101;/Install"),
	}

	appleConfigured := &fleet.TeamMDM{MacOSUpdates: fleet.AppleOSUpdateSettings{MinimumVersion: optjson.SetString("14.0"), Deadline: optjson.SetString("2025-01-01")}}
	windowsConfigured := &fleet.TeamMDM{WindowsUpdates: fleet.WindowsUpdates{DeadlineDays: optjson.SetInt(7), GracePeriodDays: optjson.SetInt(2)}}

	cases := []struct {
		name        string
		profiles    []fleet.MDMProfileBatchPayload
		teamConfig  *fleet.TeamMDM // OS updates already configured for the team; nil means none
		dryRun      bool
		wantErr     string
		wantApple   bool // Apple declaration recorded in the tracking table
		wantWindows bool // Windows profile recorded in the tracking table
		freeTier    bool // if false, OS update profile should fail
	}{
		{
			name:      "Allows more than one Apple OS update declaration",
			profiles:  []fleet.MDMProfileBatchPayload{appleOSUpdate("apple-os-1", "os-update-1"), appleOSUpdate("apple-os-2", "os-update-2")},
			wantApple: true,
		},
		{
			name:        "Allows more than one Windows OS update profile",
			profiles:    []fleet.MDMProfileBatchPayload{windowsOSUpdate("win-os-1", "/Install"), windowsOSUpdate("win-os-2", "/Pause")},
			wantWindows: true,
		},
		{
			name:       "rejects Apple OS update declaration when OS updates already configured",
			profiles:   []fleet.MDMProfileBatchPayload{appleOSUpdate("apple-os-1", "os-update-1")},
			teamConfig: appleConfigured,
			wantErr:    "OS updates are already configured",
		},
		{
			name:       "rejects Windows OS update profile when OS updates already configured",
			profiles:   []fleet.MDMProfileBatchPayload{windowsOSUpdate("win-os-1", "/Install")},
			teamConfig: windowsConfigured,
			wantErr:    "OS updates are already configured",
		},
		{
			name:      "valid run records the Apple OS update declaration",
			profiles:  []fleet.MDMProfileBatchPayload{appleOSUpdate("apple-os-1", "os-update-1")},
			wantApple: true,
		},
		{
			name:        "valid run records the Windows OS update profile",
			profiles:    []fleet.MDMProfileBatchPayload{windowsOSUpdate("win-os-1", "/Install")},
			wantWindows: true,
		},
		{
			name: "valid run records OS update profiles for both platforms",
			profiles: []fleet.MDMProfileBatchPayload{
				appleOSUpdate("apple-os-1", "os-update-1"),
				windowsOSUpdate("win-os-1", "/Install"),
				// An unrelated profile should not affect detection.
				{Name: "other-apple", Contents: declarationForTest("other-decl")},
			},
			wantApple:   true,
			wantWindows: true,
		},
		{
			name:     "dry run does not record OS update profiles",
			profiles: []fleet.MDMProfileBatchPayload{appleOSUpdate("apple-os-1", "os-update-1"), windowsOSUpdate("win-os-1", "/Install")},
			dryRun:   true,
		},
		{
			name:     "rejects Apple OS updates declaration in Fleet free",
			profiles: []fleet.MDMProfileBatchPayload{appleOSUpdate("apple-os-1", "os-update-1")},
			freeTier: true,
			dryRun:   true,
			wantErr:  "Requires Fleet Premium license",
		},
		{
			name:     "rejects Windows OS updates profile in Fleet free",
			profiles: []fleet.MDMProfileBatchPayload{windowsOSUpdate("win-os-1", "/Install")},
			freeTier: true,
			dryRun:   true,
			wantErr:  "Requires Fleet Premium license",
		},
		{
			name:       "rejects escaped Apple OS update declaration when OS updates already configured",
			profiles:   []fleet.MDMProfileBatchPayload{appleEscapedOSUpdate},
			teamConfig: appleConfigured,
			wantErr:    "OS updates are already configured",
		},
		{
			name:     "rejects escaped Apple OS update declaration in Fleet free",
			profiles: []fleet.MDMProfileBatchPayload{appleEscapedOSUpdate},
			freeTier: true,
			dryRun:   true,
			wantErr:  "Requires Fleet Premium license",
		},
		{
			name:       "rejects Apple OS update declaration alongside a decoy when OS updates already configured",
			profiles:   []fleet.MDMProfileBatchPayload{appleOSUpdate("apple-os-1", "os-update-1"), appleDecoy},
			teamConfig: appleConfigured,
			wantErr:    "OS updates are already configured",
		},
		{
			name:     "decoy declaration alone is not an OS update declaration",
			profiles: []fleet.MDMProfileBatchPayload{appleDecoy},
			freeTier: true,
			dryRun:   true,
		},
		{
			name:       "rejects escaped Windows OS update profile when OS updates already configured",
			profiles:   []fleet.MDMProfileBatchPayload{windowsEscapedOSUpdate},
			teamConfig: windowsConfigured,
			wantErr:    "OS updates are already configured",
		},
		{
			name:     "rejects escaped Windows OS update profile in Fleet free",
			profiles: []fleet.MDMProfileBatchPayload{windowsEscapedOSUpdate},
			freeTier: true,
			dryRun:   true,
			wantErr:  "Requires Fleet Premium license",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			mockDuplicateStringGroupsExactMatch(ds)
			license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
			teamID = new(uint(1))
			if c.freeTier {
				license.Tier = fleet.TierFree
				teamID = nil
			}
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true, AndroidEnabledAndConfigured: true}}, nil
			}
			ds.TeamWithExtrasFunc = func(ctx context.Context, tid uint) (*fleet.Team, error) {
				return &fleet.Team{ID: tid, Name: "team1"}, nil
			}
			ds.TeamMDMConfigFunc = func(ctx context.Context, tid uint) (*fleet.TeamMDM, error) {
				if c.teamConfig != nil {
					return c.teamConfig, nil
				}
				return &fleet.TeamMDM{}, nil
			}
			ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
				return document, nil, nil
			}
			ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error { return nil }
			ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
				return &fleet.GroupedCertificateAuthorities{}, nil
			}
			ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error { return nil }
			ds.ListAppleDDMAssetsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) { return nil, nil }
			// Tracking of OS update profiles now happens atomically inside
			// BatchSetMDMProfiles; the service only forwards the profiles.
			var gotAppleOSUpdate, gotWindowsOSUpdate bool
			ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile, macDeclarations []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables) (fleet.MDMProfilesUpdates, error) {
				for _, d := range macDeclarations {
					if d.Type == apple_mdm.DeclarationTypeSoftwareUpdate {
						gotAppleOSUpdate = true
					}
				}
				for _, p := range winProfiles {
					if fleet.ProfileTargetsReservedLocURI(p.SyncML, syncml.FleetOSUpdateTargetLocURI) {
						gotWindowsOSUpdate = true
					}
				}
				return fleet.MDMProfilesUpdates{}, nil
			}
			ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
				return fleet.MDMProfilesUpdates{}, nil
			}

			ctx = test.UserContext(ctx, test.UserAdmin)
			err := svc.BatchSetMDMProfiles(ctx, teamID, nil, c.profiles, c.dryRun, false, new(true), nil, false, false)

			if c.wantErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, c.wantErr)
				// Rejected before persisting anything.
				assert.False(t, ds.BatchSetMDMProfilesFuncInvoked)
				return
			}

			require.NoError(t, err)
			// The batch set itself only runs outside of dry run.
			assert.Equal(t, !c.dryRun, ds.BatchSetMDMProfilesFuncInvoked)
			if !c.dryRun {
				assert.Equal(t, c.wantApple, gotAppleOSUpdate)
				assert.Equal(t, c.wantWindows, gotWindowsOSUpdate)
			}
		})
	}
}

func TestBatchSetMDMProfilesCustomHostVitalsAndroid(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
	ctx = test.UserContext(ctx, test.UserAdmin)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true, AndroidEnabledAndConfigured: true},
		}, nil
	}
	ds.ListAppleDDMAssetsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) { return nil, nil }
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error { return nil }
	ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile, macDeclarations []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}

	androidProfile := androidConfigProfileForTest(t, "$FLEET_HOST_VITAL_9", nil)
	profiles := []fleet.MDMProfileBatchPayload{{Name: "android-vital", Contents: androidProfile.RawJSON}}

	t.Run("android profile content is included in the existence check", func(t *testing.T) {
		var gotDocs []string
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			gotDocs = documents
			return nil
		}
		err := svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, false, false, new(true), nil, false, false)
		require.NoError(t, err)
		found := false
		for _, doc := range gotDocs {
			if strings.Contains(doc, "$FLEET_HOST_VITAL_9") {
				found = true
			}
		}
		require.True(t, found, "android profile content should have been passed to ValidateReferencedCustomHostVitals")
	})

	t.Run("unknown vital ID referenced by an android profile is rejected", func(t *testing.T) {
		ds.BatchSetMDMProfilesFuncInvoked = false
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			return &fleet.MissingCustomHostVitalsError{MissingIDs: []uint{9}}
		}
		err := svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, false, false, new(true), nil, false, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "is not defined")
		var invalidArgErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalidArgErr)
		require.False(t, ds.BatchSetMDMProfilesFuncInvoked, "batch set should not run when vitals validation fails")
	})

	t.Run("infrastructure failure propagates instead of being reported as invalid input", func(t *testing.T) {
		ds.BatchSetMDMProfilesFuncInvoked = false
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			return ctxerr.Wrap(ctx, errors.New("connection refused"), "validating custom host vitals")
		}
		err := svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, false, false, new(true), nil, false, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "connection refused")
		var invalidArgErr *fleet.InvalidArgumentError
		require.NotErrorAs(t, err, &invalidArgErr, "an infrastructure failure must not be reported as invalid input (422)")
		require.False(t, ds.BatchSetMDMProfilesFuncInvoked, "batch set should not run when vitals validation fails")
	})
}

func TestBatchSetMDMProfilesAndroidPasscodeVariables(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
	ctx = test.UserContext(ctx, test.UserAdmin)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}
	ds.ListAppleDDMAssetsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) { return nil, nil }
	// Expand like the real datastore, so the check must run on the content before expansion.
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return strings.NewReplacer("$FLEET_SECRET_NAME", "expanded", "$FLEET_SECRET_PIN_LENGTH", "6").Replace(document), nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error { return nil }
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error { return nil }
	ds.BatchSetMDMProfilesFunc = func(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile, winProfiles []*fleet.MDMWindowsConfigProfile, macDeclarations []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profVars []fleet.MDMProfileIdentifierFleetVariables) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
		return fleet.MDMProfilesUpdates{}, nil
	}

	passcode := map[string]any{"passwordPolicies": []map[string]any{{"passwordScope": "SCOPE_DEVICE", "passwordMinimumLength": 6}}}
	// Invalid JSON until the secret is expanded.
	const unquotedSecret = `{"passwordPolicies": [{"passwordScope": "SCOPE_DEVICE", "passwordMinimumLength": $FLEET_SECRET_PIN_LENGTH}]}`

	cases := []struct {
		name      string
		value     string
		contents  string
		dryRun    bool
		errSubstr string
	}{
		{name: "no variables", value: "plain"},
		{name: "secret", value: "$FLEET_SECRET_NAME", errSubstr: "$FLEET_SECRET_NAME"},
		{name: "secret on dry run", value: "$FLEET_SECRET_NAME", dryRun: true, errSubstr: "$FLEET_SECRET_NAME"},
		{name: "fleet variable", value: "$FLEET_VAR_HOST_UUID", errSubstr: "$FLEET_VAR_HOST_UUID"},
		{name: "unquoted secret", contents: unquotedSecret, errSubstr: "$FLEET_SECRET_PIN_LENGTH"},
		{name: "unquoted secret on dry run", contents: unquotedSecret, dryRun: true, errSubstr: "$FLEET_SECRET_PIN_LENGTH"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds.BatchSetMDMProfilesFuncInvoked = false
			contents := []byte(c.contents)
			if c.contents == "" {
				contents = androidConfigProfileForTest(t, c.value, passcode).RawJSON
			}
			profiles := []fleet.MDMProfileBatchPayload{{Name: "passcode", Contents: contents}}
			err := svc.BatchSetMDMProfiles(ctx, nil, nil, profiles, c.dryRun, false, new(true), nil, false, false)
			if c.errSubstr == "" {
				require.NoError(t, err)
				require.True(t, ds.BatchSetMDMProfilesFuncInvoked)
				return
			}
			require.ErrorContains(t, err, c.errSubstr)
			var invalidArgErr *fleet.InvalidArgumentError
			require.ErrorAs(t, err, &invalidArgErr)
			require.False(t, ds.BatchSetMDMProfilesFuncInvoked)
		})
	}
}

func androidConfigProfileForTest(t *testing.T, name string, content map[string]any, labels ...*fleet.Label) *fleet.MDMAndroidConfigProfile {
	if content == nil {
		content = make(map[string]any)
	}
	content["name"] = name
	rawJSON, err := json.Marshal(content)
	require.NoError(t, err)

	prof := &fleet.MDMAndroidConfigProfile{
		Name:    name,
		RawJSON: rawJSON,
	}

	for _, lbl := range labels {
		switch {
		case strings.HasPrefix(lbl.Name, "exclude-"):
			prof.LabelsExcludeAny = append(prof.LabelsExcludeAny, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		case strings.HasPrefix(lbl.Name, "include-any-"):
			prof.LabelsIncludeAny = append(prof.LabelsIncludeAny, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		default:
			prof.LabelsIncludeAll = append(prof.LabelsIncludeAll, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		}
	}

	return prof
}

func TestUploadMDMAppleAPNSCertReplacesFileVaultProfile(t *testing.T) {
	// We want to verify here that the disk encryption profile get's deleted for apple.
	ds := new(mock.Store)
	lic := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	opts := &TestServerOpts{SkipCreateTestUsers: true, License: lic}
	svc, ctx := newTestService(t, ds, nil, nil, opts)
	ctx = test.UserContext(ctx, test.UserAdmin)
	ctx = license.NewContext(ctx, lic)

	apnsCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)

	crt, key, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	scepCert := tokenpki.PEMCertificate(crt.Raw)
	scepKey := tokenpki.PEMRSAPrivateKey(key)

	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
		_ sqlx.QueryerContext,
	) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetCACert:   {Value: scepCert},
			fleet.MDMAssetCAKey:    {Value: scepKey},
			fleet.MDMAssetAPNSKey:  {Value: apnsKey},
			fleet.MDMAssetAPNSCert: {Value: apnsCert},
		}, nil
	}

	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName) error {
		require.Contains(t, assetNames, fleet.MDMAssetAPNSCert)
		return nil
	}

	ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, assets []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
		return nil
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured: false,
				EnableDiskEncryption: optjson.SetBool(true),
				MacOSSettings: fleet.MacOSSettings{
					EnableDiskEncryption:          optjson.SetBool(true),
					EnableEscrowDiskEncryptionKey: optjson.SetBool(true),
				},
			},
		}, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, info *fleet.AppConfig) error {
		require.True(t, info.MDM.EnabledAndConfigured)
		return nil
	}

	newActivityCalls := 0
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
		newActivityCalls++
		return nil
	}

	ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
		return []*fleet.TeamSummary{
			{ID: 1, Name: "Team1"},
			{ID: 2, Name: "Team2"},
		}, nil
	}

	ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
		if *teamID == 1 {
			return fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, nil
		}

		return fleet.DiskEncryptionConfig{}, nil
	}

	// the reconciler reads each fleet's macOS settings back before writing
	ds.TeamMDMConfigFunc = func(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
		tm := &fleet.TeamMDM{}
		if teamID == 1 {
			tm.MacOSSettings.EnableDiskEncryption = optjson.SetBool(true)
			tm.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
		}
		return tm, nil
	}

	// the profile is upserted rather than deleted and re-inserted, so the
	// profile_uuid survives and hosts are only pushed to when the bytes differ
	deleteCalls := 0
	ds.DeleteMDMAppleConfigProfileByTeamAndIdentifierFunc = func(ctx context.Context, teamID *uint, profileIdentifier string) error {
		deleteCalls++
		return nil
	}

	upsertCalls := uint(0)
	ds.UpsertMDMAppleFleetConfigProfileFunc = func(ctx context.Context, p fleet.MDMAppleConfigProfile) error {
		require.Equal(t, mobileconfig.FleetFileVaultPayloadIdentifier, p.Identifier)
		if upsertCalls == 0 {
			// No Team
			require.Nil(t, p.TeamID)
		} else {
			require.NotNil(t, p.TeamID)
			require.Equal(t, upsertCalls, *p.TeamID)
		}
		upsertCalls++
		return nil
	}

	err = svc.UploadMDMAppleAPNSCert(ctx, bytes.NewReader(apnsCert))
	require.NoError(t, err)

	// no-team and team 1 have macOS disk encryption on; team 2 does not
	require.EqualValues(t, 2, upsertCalls)
	require.Equal(t, 0, deleteCalls, "the profile is replaced in place, never deleted first")
	// no activities: the settings didn't change, the FileVault profile is
	// (re)created as a side effect of turning on Apple MDM
	require.Equal(t, 0, newActivityCalls)
}

func TestUploadMDMAppleAPNSCertTopicCheck(t *testing.T) {
	newCert, apnsKey, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)

	sameTopicCert, _, err := mysqltest.GenerateTestCertBytes(mdmtesting.NewTestMDMAppleCertTemplate())
	require.NoError(t, err)

	otherTemplate := mdmtesting.NewTestMDMAppleCertTemplate()
	otherTemplate.Subject.ExtraNames[0].Value = "com.apple.mgmt.Other"
	otherTopicCert, _, err := mysqltest.GenerateTestCertBytes(otherTemplate)
	require.NoError(t, err)

	cases := []struct {
		name        string
		currentCert []byte
		currentErr  error
		wantErr     string
	}{
		{name: "different topic", currentCert: otherTopicCert, wantErr: "This certificate's common name (CN) doesn't match the current one."},
		{name: "same topic", currentCert: sameTopicCert},
		{name: "no current certificate", currentErr: newNotFoundError()},
		{name: "unreadable current certificate", currentCert: []byte("not a certificate")},
		{name: "error loading current certificate", currentErr: errors.New("connection refused"), wantErr: "connection refused"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
			ctx = test.UserContext(ctx, test.UserAdmin)

			ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
				_ sqlx.QueryerContext,
			) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				if slices.Contains(assetNames, fleet.MDMAssetAPNSKey) {
					return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetAPNSKey: {Value: apnsKey}}, nil
				}
				if c.currentErr != nil {
					return nil, c.currentErr
				}
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetAPNSCert: {Value: c.currentCert}}, nil
			}
			ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName) error {
				return nil
			}
			ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, assets []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
				return nil
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, info *fleet.AppConfig) error {
				return nil
			}

			err := svc.UploadMDMAppleAPNSCert(ctx, bytes.NewReader(newCert))
			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				require.False(t, ds.DeleteMDMConfigAssetsByNameFuncInvoked)
				require.False(t, ds.InsertMDMConfigAssetsFuncInvoked)
				return
			}
			require.NoError(t, err)
			require.True(t, ds.InsertMDMConfigAssetsFuncInvoked)
		})
	}
}

func TestNewMDMProfilePremiumOnlyAndroid(t *testing.T) {
	require.Len(t, fleet.AndroidPremiumOnlyJSONKeys, 1, "update this test with any new premium-only key for android profiles")
	require.Contains(t, fleet.AndroidPremiumOnlyJSONKeys, "systemUpdate", "update this test with any new premium-only key for android profiles")

	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			OrgInfo: fleet.OrgInfo{
				OrgName: "Foo Inc.",
			},
			ServerSettings: fleet.ServerSettings{
				ServerURL: "https://foo.example.com",
			},
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
				AndroidEnabledAndConfigured: true,
			},
		}, nil
	}
	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		return &fleet.Team{ID: 1, Name: name}, nil
	}
	ds.TeamWithExtrasFunc = func(ctx context.Context, id uint) (*fleet.Team, error) {
		return &fleet.Team{ID: id, Name: "team"}, nil
	}
	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.NewMDMAndroidConfigProfileFunc = func(ctx context.Context, cp fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
		require.Empty(t, usesFleetVars)
		return &fleet.MDMAndroidConfigProfile{}, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}

	testCases := []struct {
		name    string
		user    *fleet.User
		premium bool
		teamID  uint
		profile string
		wantErr string
	}{
		{
			"premium-only android profile without premium license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			0,
			`{"systemUpdate": {"type": "AUTOMATIC"}}`,
			`Couldn't add. Android OS updates ("systemUpdate") is Fleet Premium only.`,
		},
		{
			"premium-only android profile with premium license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			0,
			`{"systemUpdate": {"type": "AUTOMATIC"}}`,
			"",
		},
		{
			"android software setting without premium license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			false,
			0,
			`{"playStoreMode": "BLACKLIST"}`,
			`Couldn't add. Android configuration profile can't include "playStoreMode" setting. Android software management is Fleet Premium only.`,
		},
		{
			"android software setting with premium license",
			&fleet.User{GlobalRole: new(fleet.RoleAdmin)},
			true,
			0,
			`{"playStoreMode": "BLACKLIST"}`,
			`Couldn't add. Android configuration profile can't include "playStoreMode" setting. To manage Android software, add Play Store apps in Fleet. Learn more: https://fleetdm.com/learn-more-about/android-software`,
		},
		{
			"android profile with team and free license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			1,
			`{"screenCaptureDisabled": true}`,
			"Requires Fleet Premium license",
		},
		{
			"android profile with team and premium license",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			true,
			1,
			`{"screenCaptureDisabled": true}`,
			"",
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			defer func() { ds.NewMDMAndroidConfigProfileFuncInvoked = false }()

			// prepare the context with the user and license
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})
			tier := fleet.TierFree
			if tt.premium {
				tier = fleet.TierPremium
			}
			ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: tier})

			_, err := svc.NewMDMAndroidConfigProfile(ctx, tt.teamID, tt.name, []byte(tt.profile), nil, fleet.LabelsIncludeAll, nil, "", false, false)
			if tt.wantErr == "" {
				require.NoError(t, err)
				require.True(t, ds.NewMDMAndroidConfigProfileFuncInvoked)
				return
			}
			require.Error(t, err)
			require.ErrorContains(t, err, tt.wantErr)
			require.False(t, ds.NewMDMAndroidConfigProfileFuncInvoked)
		})
	}
}

func TestNewMDMAndroidConfigProfileRemovedFleetVariable(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}

	// A 422 with the Fleet 5 message, not the 400 "Couldn't add." of the other validation errors.
	_, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "removed", []byte(`{"name": "${FLEET_VAR_HOST_END_USER_EMAIL_IDP}"}`), nil,
		fleet.LabelsIncludeAll, nil, "", false, false)
	removedErr, ok := errors.AsType[*fleet.RemovedFleetVariableError](err)
	require.True(t, ok, err)
	require.Equal(t, `The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore. `+
		`What to use instead: `+removednames.GuideURL, removedErr.Error())
	require.False(t, ds.NewMDMAndroidConfigProfileFuncInvoked)
}

func TestNewMDMAndroidConfigProfileCustomHostVitals(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
		}, nil
	}
	ds.NewMDMAndroidConfigProfileFunc = func(ctx context.Context, cp fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
		return &cp, nil
	}
	ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (updates fleet.MDMProfilesUpdates, err error) {
		return fleet.MDMProfilesUpdates{}, nil
	}

	t.Run("valid custom host vital reference is accepted", func(t *testing.T) {
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			require.Len(t, documents, 1)
			require.Contains(t, documents[0], "$FLEET_HOST_VITAL_7")
			return nil
		}
		_, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"name": "$FLEET_HOST_VITAL_7"}`), nil, fleet.LabelsIncludeAll, nil, "", false, false)
		require.NoError(t, err)
	})

	t.Run("unknown custom host vital ID is rejected at upload", func(t *testing.T) {
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			return &fleet.MissingCustomHostVitalsError{MissingIDs: []uint{7}}
		}
		_, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"name": "$FLEET_HOST_VITAL_7"}`), nil, fleet.LabelsIncludeAll, nil, "", false, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "is not defined")
		var invalidArgErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalidArgErr)
	})

	t.Run("infrastructure failure propagates instead of being reported as invalid input", func(t *testing.T) {
		ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
			return ctxerr.Wrap(ctx, errors.New("connection refused"), "validating custom host vitals")
		}
		_, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"name": "$FLEET_HOST_VITAL_7"}`), nil, fleet.LabelsIncludeAll, nil, "", false, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "connection refused")
		var invalidArgErr *fleet.InvalidArgumentError
		require.NotErrorAs(t, err, &invalidArgErr, "an infrastructure failure must not be reported as invalid input (422)")
	})
}

func TestNewMDMAndroidConfigProfileLicense(t *testing.T) {
	setup := func(premium bool) (fleet.Service, *mock.Store, context.Context) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierFree}
		if premium {
			license.Tier = fleet.TierPremium
		}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
		ctx = test.UserContext(ctx, test.UserAdmin)

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				OrgInfo: fleet.OrgInfo{
					OrgName: "Foo Inc.",
				},
				ServerSettings: fleet.ServerSettings{
					ServerURL: "https://foo.example.com",
				},
				MDM: fleet.MDM{
					EnabledAndConfigured:        false,
					WindowsEnabledAndConfigured: false,
					AndroidEnabledAndConfigured: true,
				},
			}, nil
		}
		ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
			return &fleet.Team{ID: 1, Name: name}, nil
		}
		ds.TeamWithExtrasFunc = func(ctx context.Context, id uint) (*fleet.Team, error) {
			return &fleet.Team{ID: id, Name: "team"}, nil
		}
		ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
			return nil
		}
		ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
			return document, nil, nil
		}
		ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
			return &fleet.GroupedCertificateAuthorities{}, nil
		}
		ds.NewMDMAndroidConfigProfileFunc = func(ctx context.Context, cp fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			require.Empty(t, usesFleetVars)
			return &cp, nil
		}
		ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (updates fleet.MDMProfilesUpdates, err error) {
			return fleet.MDMProfilesUpdates{}, nil
		}
		ds.LabelIDsByNameFunc = func(ctx context.Context, labels []string, filter fleet.TeamFilter) (map[string]uint, error) {
			m := map[string]uint{}
			for _, label := range labels {
				m[label] = uint(len(label)) // dummy ID
			}
			return m, nil
		}
		ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
			m := map[string]*fleet.Label{}
			for _, name := range names {
				m[name] = &fleet.Label{
					ID:   uint(len(name)), // dummy ID
					Name: name,
				}
			}
			return m, nil
		}

		return svc, ds, ctx
	}

	t.Run("labels not allowed with free license", func(t *testing.T) {
		svc, _, ctx := setup(false)
		_, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"screenCaptureDisabled": true}`), nil, fleet.LabelsIncludeAll, []string{"label1"}, "", false, false)
		require.Error(t, err)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
		require.ErrorContains(t, err, "Scoping configuration profile")

		_, err = svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"screenCaptureDisabled": true}`), []string{"label1"}, fleet.LabelsIncludeAll, nil, "", false, false)
		require.Error(t, err)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
		require.ErrorContains(t, err, "Scoping configuration profile")
	})

	t.Run("profile without labels allowed with free license", func(t *testing.T) {
		svc, _, ctx := setup(false)
		profile, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"screenCaptureDisabled": true}`), nil, fleet.LabelsIncludeAll, nil, "", false, false)
		require.NoError(t, err)
		require.NotNil(t, profile)
	})

	t.Run("labels allowed with premium license", func(t *testing.T) {
		svc, _, ctx := setup(true)
		profile, err := svc.NewMDMAndroidConfigProfile(ctx, 0, "profile1", []byte(`{"screenCaptureDisabled": true}`), nil, fleet.LabelsIncludeAll, []string{"label1"}, "", false, false)
		require.NoError(t, err)
		require.NotNil(t, profile)
	})
}

func TestUpdateMDMAndroidConfigProfile(t *testing.T) {
	newExistingProfile := func(name string, teamID uint) *fleet.MDMAndroidConfigProfile {
		return &fleet.MDMAndroidConfigProfile{
			ProfileUUID: "g" + uuid.NewString(),
			Name:        name,
			TeamID:      ptr.UintOrNilIfZero(teamID),
		}
	}

	setup := func(t *testing.T, lic *fleet.LicenseInfo) (fleet.Service, context.Context, *mock.Store, *TestServerOpts) {
		// generic MDM service test scaffolding, used across platforms.
		svc, ctx, ds, opts := setupAppleMDMService(t, lic)
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			ac := &fleet.AppConfig{}
			ac.MDM.AndroidEnabledAndConfigured = true
			return ac, nil
		}
		ds.TeamWithExtrasFunc = func(ctx context.Context, teamID uint) (*fleet.Team, error) {
			return &fleet.Team{ID: teamID, Name: fmt.Sprintf("team-%d", teamID)}, nil
		}
		ds.LabelIDsByNameFunc = func(ctx context.Context, labels []string, filter fleet.TeamFilter) (map[string]uint, error) {
			m := make(map[string]uint)
			for i, label := range labels {
				m[label] = uint(i + 1) //nolint:gosec // dismiss G115
			}
			return m, nil
		}
		ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
			m := make(map[string]*fleet.Label)
			for i, name := range names {
				m[name] = &fleet.Label{ID: uint(i + 1), Name: name} //nolint:gosec // dismiss G115
			}
			return m, nil
		}
		ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint, profileUUIDs, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
			return fleet.MDMProfilesUpdates{}, nil
		}

		return svc, ctx, ds, opts
	}

	t.Run("labels-only update, happy path", func(t *testing.T) {
		svc, ctx, ds, opts := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 0)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			require.Equal(t, existing.ProfileUUID, puid)
			return existing, nil
		}
		var updated fleet.MDMAndroidConfigProfile
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			updated = p
			return &p, nil
		}
		var firedActivity activity_api.ActivityDetails
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			firedActivity = activity
			return nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", nil, []string{"label1"}, fleet.LabelsIncludeAny, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)

		assert.Empty(t, updated.RawJSON)
		assert.Equal(t, existing.Name, updated.Name)
		require.Len(t, updated.LabelsIncludeAny, 1)
		assert.Equal(t, "label1", updated.LabelsIncludeAny[0].LabelName)

		require.NotNil(t, firedActivity)
		act, ok := firedActivity.(*fleet.ActivityTypeEditedAndroidProfile)
		require.True(t, ok)
		assert.Equal(t, existing.Name, act.ProfileName)
	})

	t.Run("profile content update, matching name", func(t *testing.T) {
		svc, ctx, ds, opts := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 0)
		newContent := []byte(`{"screenCaptureDisabled": false}`)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		var updated fleet.MDMAndroidConfigProfile
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			updated = p
			return &p, nil
		}
		var firedActivity activity_api.ActivityDetails
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			firedActivity = activity
			return nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", newContent, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, newContent, updated.RawJSON)
		assert.Equal(t, existing.Name, updated.Name)

		require.NotNil(t, firedActivity)
		act, ok := firedActivity.(*fleet.ActivityTypeEditedAndroidProfile)
		require.True(t, ok)
		assert.Equal(t, existing.Name, act.ProfileName)
	})

	t.Run("profile content update for a team-scoped profile", func(t *testing.T) {
		svc, ctx, ds, opts := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 5)
		newContent := []byte(`{"screenCaptureDisabled": false}`)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		var updated fleet.MDMAndroidConfigProfile
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			updated = p
			return &p, nil
		}
		var firedActivity activity_api.ActivityDetails
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			firedActivity = activity
			return nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", newContent, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, newContent, updated.RawJSON)
		require.NotNil(t, updated.TeamID)
		assert.EqualValues(t, 5, *updated.TeamID)

		require.NotNil(t, firedActivity)
		act, ok := firedActivity.(*fleet.ActivityTypeEditedAndroidProfile)
		require.True(t, ok)
		require.NotNil(t, act.TeamID)
		assert.EqualValues(t, 5, *act.TeamID)
		require.NotNil(t, act.TeamName)
		assert.Equal(t, "team-5", *act.TeamName)
	})

	t.Run("profile content and labels update atomically in one call", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 0)
		newContent := []byte(`{"screenCaptureDisabled": false}`)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		var updated fleet.MDMAndroidConfigProfile
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			updated = p
			return &p, nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", newContent, []string{"label1"}, fleet.LabelsIncludeAny, []string{"label2"}, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, newContent, updated.RawJSON)
		require.Len(t, updated.LabelsIncludeAny, 1)
		assert.Equal(t, "label1", updated.LabelsIncludeAny[0].LabelName)
		require.Len(t, updated.LabelsExcludeAny, 1)
		assert.Equal(t, "label2", updated.LabelsExcludeAny[0].LabelName)
	})

	t.Run("invalid profile content is rejected", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 0)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			t.Fatal("should not reach the datastore update")
			return nil, nil
		}

		invalidContent := []byte(`{"notARealAndroidPolicyField": true}`)
		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", invalidContent, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.ErrorContains(t, err, "Couldn't edit. Invalid JSON payload")

		err = svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", []byte(`{"playStoreMode": "BLACKLIST"}`), nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.ErrorContains(t, err, `Couldn't edit. Android configuration profile can't include "playStoreMode" setting.`)
	})

	t.Run("label appearing in both include and exclude lists is rejected", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 0)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			t.Fatal("should not reach the datastore update")
			return nil, nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", nil, []string{"label1"}, fleet.LabelsIncludeAny, []string{"label1"}, optjson.Slice[byte]{}, nil, nil, nil)
		require.Error(t, err)
		assert.ErrorContains(t, err, `label "label1" cannot appear in both include and exclude lists`)
	})

	t.Run("editing a Fleet-managed profile is rejected", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile(mdm.FleetWindowsOSUpdatesProfileName, 0)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			t.Fatal("should not reach the datastore update")
			return nil, nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", nil, []string{"label1"}, fleet.LabelsIncludeAny, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.Error(t, err)
		assert.ErrorContains(t, err, "managed by Fleet")
	})

	t.Run("nonexistent profile propagates the not-found error", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		wantErr := errors.New("simulated profile lookup error")
		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return nil, wantErr
		}

		err := svc.UpdateMDMConfigProfile(ctx, "g"+uuid.NewString(), "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, wantErr)
	})

	t.Run("labels require a premium license, content-only edits do not", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierFree})
		existing := newExistingProfile("Test Profile", 0)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			t.Fatal("should not reach the datastore update")
			return nil, nil
		}

		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", nil, []string{"label1"}, fleet.LabelsIncludeAny, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
		require.ErrorContains(t, err, "Scoping configuration profiles with labels requires Fleet Premium license")

		// content-only edit (no labels) still succeeds on a free license
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			return &p, nil
		}
		newContent := []byte(`{"screenCaptureDisabled": false}`)
		err = svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", newContent, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)
	})

	t.Run("Fleet variables in the new content are threaded through to the datastore", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		existing := newExistingProfile("Test Profile", 0)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		var capturedVars []fleet.FleetVarName
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			capturedVars = usesFleetVars
			return &p, nil
		}
		ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hids, tids []uint, puuids, uuids []string) (fleet.MDMProfilesUpdates, error) {
			return fleet.MDMProfilesUpdates{}, nil
		}

		newContent := []byte(`{"name": "$FLEET_VAR_HOST_UUID"}`)
		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", newContent, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)
		assert.Contains(t, capturedVars, fleet.FleetVarHostUUID)

		// labels-only edit passes no variables -- the datastore leaves the
		// existing associations untouched when no content is provided
		capturedVars = []fleet.FleetVarName{fleet.FleetVarName("sentinel")}
		err = svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", nil, []string{"label1"}, fleet.LabelsIncludeAny, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.NoError(t, err)
		assert.Empty(t, capturedVars)
	})

	t.Run("team-scoped update on a free license returns a license error", func(t *testing.T) {
		// team profiles can survive a premium-to-free downgrade; the update
		// must fail with a license error, not panic on the nil
		// EnterpriseOverrides that free servers never populate.
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierFree})
		existing := newExistingProfile("Test Profile", 5)

		ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
			return existing, nil
		}
		ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
			t.Fatal("should not reach the datastore update")
			return nil, nil
		}

		newContent := []byte(`{"screenCaptureDisabled": false}`)
		err := svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", newContent, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)

		err = svc.UpdateMDMConfigProfile(ctx, existing.ProfileUUID, "", nil, []string{"label1"}, fleet.LabelsIncludeAny, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
	})

	t.Run("fails if Android MDM is not configured", func(t *testing.T) {
		svc, ctx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierFree})
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			ac := &fleet.AppConfig{}
			ac.MDM.AndroidEnabledAndConfigured = false
			return ac, nil
		}
		err := svc.UpdateMDMConfigProfile(ctx, "gsome-uuid", "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
		require.ErrorContains(t, err, "Android MDM isn't turned on.")
	})

	t.Run("authorization outcome matches user role and team membership", func(t *testing.T) {
		testCases := []struct {
			name             string
			user             *fleet.User
			shouldFailGlobal bool
			shouldFailTeam   bool
		}{
			{"global admin", &fleet.User{GlobalRole: new(fleet.RoleAdmin)}, false, false},
			{"global maintainer", &fleet.User{GlobalRole: new(fleet.RoleMaintainer)}, false, false},
			{"global observer", &fleet.User{GlobalRole: new(fleet.RoleObserver)}, true, true},
			{"team admin, belongs to team", &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}}, true, false},
			{"team admin, DOES NOT belong to team", &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}}, true, true},
			{"team maintainer, belongs to team", &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}}, true, false},
			{"team maintainer, DOES NOT belong to team", &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}}}, true, true},
			{"team observer, belongs to team", &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}}, true, true},
			{"team observer, DOES NOT belong to team", &fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}}}, true, true},
			{"user no roles", &fleet.User{ID: 1337}, true, true},
		}

		checkShouldFail := func(t *testing.T, err error, shouldFail bool) {
			t.Helper()
			if !shouldFail {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.Contains(t, err.Error(), authz.ForbiddenErrorMessage)
			}
		}

		for _, tt := range testCases {
			t.Run(tt.name, func(t *testing.T) {
				svc, baseCtx, ds, _ := setup(t, &fleet.LicenseInfo{Tier: fleet.TierPremium})
				ctx := viewer.NewContext(baseCtx, viewer.Viewer{User: tt.user})

				noTeamProfile := newExistingProfile("No Team Profile", 0)
				teamProfile := newExistingProfile("Team Profile", 1)

				ds.GetMDMAndroidConfigProfileFunc = func(ctx context.Context, puid string) (*fleet.MDMAndroidConfigProfile, error) {
					if puid == noTeamProfile.ProfileUUID {
						return noTeamProfile, nil
					}
					return teamProfile, nil
				}
				ds.UpdateMDMAndroidConfigProfileFunc = func(ctx context.Context, p fleet.MDMAndroidConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAndroidConfigProfile, error) {
					return &p, nil
				}

				// profile content and labels are deliberately nil/empty here --
				// this isolates the authz checks from content/label validation.
				err := svc.UpdateMDMConfigProfile(ctx, noTeamProfile.ProfileUUID, "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
				checkShouldFail(t, err, tt.shouldFailGlobal)

				err = svc.UpdateMDMConfigProfile(ctx, teamProfile.ProfileUUID, "", nil, nil, fleet.LabelsIncludeAll, nil, optjson.Slice[byte]{}, nil, nil, nil)
				checkShouldFail(t, err, tt.shouldFailTeam)
			})
		}
	})
}

func TestProcessIncomingMDMCmdsWipeFailedActivity(t *testing.T) {
	ds := new(mock.Store)
	opts := &TestServerOpts{}
	svc, ctx := newTestService(t, ds, nil, nil, opts)

	var svcImpl *Service
	switch v := svc.(type) {
	case validationMiddleware:
		svcImpl = v.Service.(*Service)
	case *Service:
		svcImpl = v
	}

	testHostUUID := "test-host-uuid"
	testHostID := uint(42)
	testDeviceID := "test-device-id"
	enrolledDevice := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID: testDeviceID,
		HostUUID:    testHostUUID,
		// Already announced, so the deferred mdm_enrolled path short-circuits and the activity assertions below are
		// about wipe_failed_host only.
		EnrolledActivityAt: new(time.Now()),
	}

	// MDMWindowsSaveResponse returns a WipeFailed result.
	ds.MDMWindowsSaveResponseFunc = func(ctx context.Context, _ *fleet.MDMWindowsEnrolledDevice, enrichedSyncML fleet.EnrichedSyncML, commandIDsBeingResent []string) (*fleet.MDMWindowsSaveResponseResult, error) {
		return &fleet.MDMWindowsSaveResponseResult{
			WipeFailed: &fleet.MDMWindowsWipeResult{
				HostUUID: testHostUUID,
			},
		}, nil
	}

	// Stub for the resending flow (no 418 commands in our test).
	ds.GetWindowsMDMCommandsForResendingFunc = func(ctx context.Context, enrollmentID uint, cmdUUIDs []string) ([]*fleet.MDMWindowsCommand, error) {
		return nil, nil
	}

	// HostByUUID returns a test host.
	ds.HostByUUIDFunc = func(ctx context.Context, identifier string) (*fleet.Host, error) {
		require.Equal(t, testHostUUID, identifier)
		return &fleet.Host{
			ID:           testHostID,
			ComputerName: "DESKTOP-TEST",
			UUID:         testHostUUID,
		}, nil
	}

	// Track activity creation.
	var createdActivity activity_api.ActivityDetails
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, user *activity_api.User, activity activity_api.ActivityDetails) error {
		assert.Nil(t, user, "wipe_failed_host activity should have nil user")
		createdActivity = activity
		return nil
	}

	// Build a minimal valid SyncML message with a <Status> entry so that
	// NewEnrichedSyncML produces a non-empty CmdRefUUIDs and HasCommands()
	// returns true, which is needed for saveResponse to call MDMWindowsSaveResponse.
	fakeCmdUUID := uuid.NewString()
	rawSyncML := fmt.Sprintf(`<SyncML xmlns="SYNCML:SYNCML1.2">
		<SyncHdr>
			<VerDTD>1.2</VerDTD>
			<VerProto>DM/1.2</VerProto>
			<SessionID>1</SessionID>
			<MsgID>1</MsgID>
			<Source><LocURI>%s</LocURI></Source>
		</SyncHdr>
		<SyncBody>
			<Status>
				<CmdID>1</CmdID>
				<MsgRef>1</MsgRef>
				<CmdRef>%s</CmdRef>
				<Cmd>Exec</Cmd>
				<Data>500</Data>
			</Status>
			<Final/>
		</SyncBody>
	</SyncML>`, testDeviceID, fakeCmdUUID)

	reqMsg := &fleet.SyncML{}
	require.NoError(t, xml.Unmarshal([]byte(rawSyncML), reqMsg))
	reqMsg.Raw = []byte(rawSyncML)

	_, err := svcImpl.processIncomingMDMCmds(ctx, enrolledDevice, reqMsg, RequestAuthStateTrusted)
	require.NoError(t, err)

	// Verify the activity was created.
	require.NotNil(t, createdActivity)
	wipeFailed, ok := createdActivity.(fleet.ActivityTypeWipeFailedHost)
	require.True(t, ok, "expected ActivityTypeWipeFailedHost, got %T", createdActivity)
	assert.Equal(t, testHostID, wipeFailed.HostID)
	assert.Equal(t, "DESKTOP-TEST", wipeFailed.HostDisplayName)
	assert.True(t, opts.ActivityMock.NewActivityFuncInvoked)

	t.Run("no activity when WipeFailed is nil", func(t *testing.T) {
		ds.MDMWindowsSaveResponseFunc = func(ctx context.Context, _ *fleet.MDMWindowsEnrolledDevice, enrichedSyncML fleet.EnrichedSyncML, commandIDsBeingResent []string) (*fleet.MDMWindowsSaveResponseResult, error) {
			return nil, nil
		}
		opts.ActivityMock.NewActivityFuncInvoked = false

		_, err := svcImpl.processIncomingMDMCmds(ctx, enrolledDevice, reqMsg, RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.False(t, opts.ActivityMock.NewActivityFuncInvoked)
	})

	t.Run("activity skipped when host lookup fails", func(t *testing.T) {
		ds.MDMWindowsSaveResponseFunc = func(ctx context.Context, _ *fleet.MDMWindowsEnrolledDevice, enrichedSyncML fleet.EnrichedSyncML, commandIDsBeingResent []string) (*fleet.MDMWindowsSaveResponseResult, error) {
			return &fleet.MDMWindowsSaveResponseResult{
				WipeFailed: &fleet.MDMWindowsWipeResult{
					HostUUID: testHostUUID,
				},
			}, nil
		}
		ds.HostByUUIDFunc = func(ctx context.Context, identifier string) (*fleet.Host, error) {
			return nil, errors.New("host not found")
		}
		opts.ActivityMock.NewActivityFuncInvoked = false

		_, err := svcImpl.processIncomingMDMCmds(ctx, enrolledDevice, reqMsg, RequestAuthStateTrusted)
		require.NoError(t, err)
		// Activity should NOT be created since host lookup failed.
		assert.False(t, opts.ActivityMock.NewActivityFuncInvoked)
	})
}

func TestGetDeviceSoftwareMDMCommandResultsVPPMetadata(t *testing.T) {
	ds := new(mock.Store)
	cfg := config.TestConfig()
	cfg.Server.VPPVerifyTimeout = 30 * time.Second // non-default to distinguish from frontend fallback of 600s
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})

	testHost := &fleet.Host{ID: 1, UUID: "host-uuid-1", Hostname: "test-host"}
	const testCommandUUID = "cmd-uuid-1"

	t.Run("populates metadata with timeout and install status", func(t *testing.T) {
		ds.GetVPPCommandResultsFunc = func(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
			return []*fleet.MDMCommandResult{
				{HostUUID: hostUUID, CommandUUID: commandUUID, RequestType: "InstallApplication"},
			}, nil
		}
		ds.GetVPPAppInstallStatusByCommandUUIDFunc = func(ctx context.Context, commandUUID string) (bool, error) {
			return true, nil
		}

		deviceCtx := test.HostContext(ctx, testHost)
		results, err := svc.GetMDMCommandResults(deviceCtx, testCommandUUID, "")
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.NotNil(t, results[0].ResultsMetadata)
		require.Equal(t, true, results[0].ResultsMetadata["software_installed"])
		require.Equal(t, 30, results[0].ResultsMetadata["vpp_verify_timeout_seconds"])
		require.Equal(t, testHost.Hostname, results[0].Hostname)
		require.True(t, ds.GetVPPCommandResultsFuncInvoked)
		require.True(t, ds.GetVPPAppInstallStatusByCommandUUIDFuncInvoked)
	})

	t.Run("returns results without metadata on install status error", func(t *testing.T) {
		ds.GetVPPCommandResultsFuncInvoked = false
		ds.GetVPPAppInstallStatusByCommandUUIDFuncInvoked = false

		ds.GetVPPCommandResultsFunc = func(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
			return []*fleet.MDMCommandResult{
				{HostUUID: hostUUID, CommandUUID: commandUUID, RequestType: "InstallApplication"},
			}, nil
		}
		ds.GetVPPAppInstallStatusByCommandUUIDFunc = func(ctx context.Context, commandUUID string) (bool, error) {
			return false, errors.New("db error")
		}

		deviceCtx := test.HostContext(ctx, testHost)
		results, err := svc.GetMDMCommandResults(deviceCtx, testCommandUUID, "")
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Nil(t, results[0].ResultsMetadata)
		require.True(t, ds.GetVPPCommandResultsFuncInvoked)
		require.True(t, ds.GetVPPAppInstallStatusByCommandUUIDFuncInvoked)
	})

	t.Run("skips install status check on empty results", func(t *testing.T) {
		ds.GetVPPCommandResultsFuncInvoked = false
		ds.GetVPPAppInstallStatusByCommandUUIDFuncInvoked = false

		ds.GetVPPCommandResultsFunc = func(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
			return []*fleet.MDMCommandResult{}, nil
		}

		deviceCtx := test.HostContext(ctx, testHost)
		results, err := svc.GetMDMCommandResults(deviceCtx, testCommandUUID, "")
		require.NoError(t, err)
		require.Empty(t, results)
		require.True(t, ds.GetVPPCommandResultsFuncInvoked)
		require.False(t, ds.GetVPPAppInstallStatusByCommandUUIDFuncInvoked)
	})
}

// TestGetMDMCommandResultsTeamScoping verifies that GetMDMCommandResults, called
// without a host identifier, returns results only for hosts the caller is
// authorized to see. A single command UUID can be enqueued to hosts on several
// teams, so a caller who shares only one team with the command must not receive
// the results of hosts on the other teams.
func TestGetMDMCommandResultsTeamScoping(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil,
		&TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})

	const commandUUID = "cmd-uuid-mixed-teams"
	hostUUIDToTeam := map[string]uint{
		"host-team1": 1,
		"host-team2": 2,
	}

	ds.GetMDMCommandPlatformFunc = func(ctx context.Context, commandUUID string) (string, error) {
		return "darwin", nil
	}

	// The datastore loads every row for the command UUID (no host filtering),
	// including the result and payload of hosts on teams the caller cannot see.
	ds.GetMDMAppleCommandResultsFunc = func(ctx context.Context, cmdUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
		return []*fleet.MDMCommandResult{
			{HostUUID: "host-team1", CommandUUID: cmdUUID, RequestType: "DeviceInformation", Payload: []byte("payload"), Result: []byte("result-team1")},
			{HostUUID: "host-team2", CommandUUID: cmdUUID, RequestType: "DeviceInformation", Payload: []byte("payload"), Result: []byte("result-team2")},
		}, nil
	}

	// Mimic the real datastore's team scoping: a non-global user only sees hosts
	// on the teams they belong to.
	ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, filter fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
		allowed := make(map[uint]struct{})
		for _, ut := range filter.User.Teams {
			allowed[ut.Team.ID] = struct{}{}
		}
		global := filter.User.GlobalRole != nil

		var hosts []*fleet.Host
		for _, u := range uuids {
			tmID := hostUUIDToTeam[u]
			if _, ok := allowed[tmID]; !global && !ok {
				continue
			}
			h := &fleet.Host{UUID: u, Hostname: u + "-name"}
			if tmID != 0 {
				id := tmID
				h.TeamID = &id
			}
			hosts = append(hosts, h)
		}
		return hosts, nil
	}

	// A team-1 observer (lowest privilege on the only team it shares with the
	// command) must receive its own host's result and nothing from team 2.
	teamCtx := test.UserContext(ctx, test.UserTeamObserverTeam1)
	results, err := svc.GetMDMCommandResults(teamCtx, commandUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "host-team1", results[0].HostUUID)
	require.Equal(t, []byte("result-team1"), results[0].Result)
	for _, res := range results {
		require.NotEqual(t, "host-team2", res.HostUUID)
	}

	// A global admin still sees every host's result.
	adminCtx := test.UserContext(ctx, test.UserAdmin)
	results, err = svc.GetMDMCommandResults(adminCtx, commandUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 2)
}

func TestGetMDMCommandResultsPayloadByRole(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil,
		&TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})

	const commandUUID = "cmd-uuid"
	hostUUIDs := []string{"host-no-team", "host-team1", "host-team2"}
	hostTeams := map[string]*uint{
		"host-no-team": nil,
		"host-team1":   new(uint(1)),
		"host-team2":   new(uint(2)),
	}
	isOnTeam := func(u *fleet.User, teamID *uint) bool {
		if teamID == nil {
			return false
		}
		for _, ut := range u.Teams {
			if ut.Team.ID == *teamID {
				return true
			}
		}
		return false
	}

	const androidOperation = `{"name":"op","done":true,"metadata":{"type":"CLEAR_APP_DATA",
		"clearAppsDataParams":{"packageNames":["com.example.app"]},
		"clearAppsDataStatus":{"results":{"com.example.app":{"clearingResult":"SUCCESS"}}}}}`
	const androidOperationOutcome = `{"name":"op","done":true,"metadata":{"type":"CLEAR_APP_DATA",
		"clearAppsDataStatus":{"results":{"com.example.app":{"clearingResult":"SUCCESS"}}}}}`

	var platform, result string
	ds.GetMDMCommandPlatformFunc = func(ctx context.Context, commandUUID string) (string, error) {
		return platform, nil
	}
	getResults := func(ctx context.Context, cmdUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
		var results []*fleet.MDMCommandResult
		for _, u := range hostUUIDs {
			if hostUUID != "" && u != hostUUID {
				continue
			}
			results = append(results, &fleet.MDMCommandResult{
				HostUUID: u, CommandUUID: cmdUUID, Payload: []byte("payload"), Result: []byte(result),
			})
		}
		return results, nil
	}
	ds.GetMDMAppleCommandResultsFunc = getResults
	ds.GetMDMWindowsCommandResultsFunc = getResults
	ds.GetMDMAndroidCommandResultsFunc = getResults
	ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, filter fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
		var hosts []*fleet.Host
		for _, u := range uuids {
			if filter.User.GlobalRole == nil && !isOnTeam(filter.User, hostTeams[u]) {
				continue
			}
			hosts = append(hosts, &fleet.Host{UUID: u, Hostname: u, TeamID: hostTeams[u]})
		}
		return hosts, nil
	}
	ds.GetHostMDMIdentifiersFunc = func(ctx context.Context, identifier string, filter fleet.TeamFilter) ([]*fleet.HostMDMIdentifiers, error) {
		return []*fleet.HostMDMIdentifiers{{UUID: identifier, Hostname: identifier, TeamID: hostTeams[identifier]}}, nil
	}

	requirePayloads := func(t *testing.T, results []*fleet.MDMCommandResult, wantPayloadByHost map[string]bool) {
		t.Helper()
		require.Len(t, results, len(wantPayloadByHost))
		for _, res := range results {
			wantPayload, ok := wantPayloadByHost[res.HostUUID]
			require.True(t, ok, res.HostUUID)
			switch {
			case wantPayload:
				require.Equal(t, []byte("payload"), res.Payload, res.HostUUID)
				require.Equal(t, result, string(res.Result), res.HostUUID)
			case platform == "android":
				require.Nil(t, res.Payload, res.HostUUID)
				require.JSONEq(t, androidOperationOutcome, string(res.Result), res.HostUUID)
			default:
				require.Nil(t, res.Payload, res.HostUUID)
				require.Equal(t, result, string(res.Result), res.HostUUID)
			}
		}
	}

	cases := []struct {
		name              string
		user              *fleet.User
		wantPayloadByHost map[string]bool
	}{
		{"global admin", test.UserAdmin, map[string]bool{"host-no-team": true, "host-team1": true, "host-team2": true}},
		{"global maintainer", test.UserMaintainer, map[string]bool{"host-no-team": true, "host-team1": true, "host-team2": true}},
		{"global observer", test.UserObserver, map[string]bool{"host-no-team": false, "host-team1": false, "host-team2": false}},
		{"global observer+", test.UserObserverPlus, map[string]bool{"host-no-team": false, "host-team1": false, "host-team2": false}},
		{"global technician", test.UserTechnician, map[string]bool{"host-no-team": false, "host-team1": false, "host-team2": false}},
		{"team admin", test.UserTeamAdminTeam1, map[string]bool{"host-team1": true}},
		{"team maintainer", test.UserTeamMaintainerTeam1, map[string]bool{"host-team1": true}},
		{"team observer", test.UserTeamObserverTeam1, map[string]bool{"host-team1": false}},
		{"team observer+", test.UserTeamObserverPlusTeam1, map[string]bool{"host-team1": false}},
		{"team technician", test.UserTeamTechnicianTeam1, map[string]bool{"host-team1": false}},
		{"observer on one team, admin on another", test.UserTeamObserverTeam1TeamAdminTeam2, map[string]bool{"host-team1": false, "host-team2": true}},
	}
	for p, r := range map[string]string{"darwin": "result", "windows": "result", "android": androidOperation} {
		platform, result = p, r
		for _, c := range cases {
			userCtx := test.UserContext(ctx, c.user)

			t.Run(p+"/"+c.name+"/by command", func(t *testing.T) {
				results, err := svc.GetMDMCommandResults(userCtx, commandUUID, "")
				require.NoError(t, err)
				requirePayloads(t, results, c.wantPayloadByHost)
			})

			for hostUUID, wantPayload := range c.wantPayloadByHost {
				t.Run(p+"/"+c.name+"/by host "+hostUUID, func(t *testing.T) {
					results, err := svc.GetMDMCommandResults(userCtx, commandUUID, hostUUID)
					require.NoError(t, err)
					requirePayloads(t, results, map[string]bool{hostUUID: wantPayload})
				})
			}
		}
	}
}

// TestProcessIncomingMDMCmdsDevDetailLinkage exercises the OMA-DM DevDetail-based linkage path that closes the race
// where mdm_windows_enrollments.host_uuid stays empty after a Windows BYOD enrollment (Settings > Access work or
// school > Connect). BYOD is an Azure/automatic enrollment under the hood: the WSTEP RST carries only
// a UPN, so the row is inserted unlinked and host_uuid is backfilled later. The same root cause (and this fix) also
// covers Entra-join and Autopilot/OOBE enrollments; BYOD is the headline because fleetd is already running, so the host
// row exists and linkage resolves in one round-trip instead of waiting for the osquery cycle.
//
// The primary linkage mechanism is implemented in processIncomingMDMCmds: when an enrollment row has empty host_uuid,
// the server (a) parses any incoming Results for ./DevDetail/Ext/Microsoft/SMBIOSSerialNumber and links the host, then
// (b) injects a Get for the same URI into the outgoing response so the device replies on the next round-trip.
func TestProcessIncomingMDMCmdsDevDetailLinkage(t *testing.T) {
	const (
		testDeviceID        = "test-device-id"
		testHardwareID      = "test-hardware-id"
		testSerial          = "ABC123XYZ"
		testHostUUID        = "host-uuid-from-osquery"
		testHostname        = "DESKTOP-0C89RC0"
		testHostID     uint = 99
		// CmdRef value is never asserted; a constant keeps the generated SyncML deterministic.
		resultsCmdRef = "results-cmdref"
	)

	// buildReqMsg builds a minimal valid SyncML request. extraBody (if non-empty) is inserted into <SyncBody>; use it to
	// inject a <Results> with the device's reply to our DevDetail Get.
	buildReqMsgWithID := func(t *testing.T, msgID, extraBody string) *fleet.SyncML {
		t.Helper()
		raw := fmt.Sprintf(`<SyncML xmlns="SYNCML:SYNCML1.2">
			<SyncHdr>
				<VerDTD>1.2</VerDTD>
				<VerProto>DM/1.2</VerProto>
				<SessionID>1</SessionID>
				<MsgID>%s</MsgID>
				<Source><LocURI>%s</LocURI></Source>
			</SyncHdr>
			<SyncBody>
				%s
				<Final/>
			</SyncBody>
		</SyncML>`, msgID, testDeviceID, extraBody)
		reqMsg := &fleet.SyncML{}
		require.NoError(t, xml.Unmarshal([]byte(raw), reqMsg))
		reqMsg.Raw = []byte(raw)
		return reqMsg
	}
	buildReqMsg := func(t *testing.T, extraBody string) *fleet.SyncML {
		t.Helper()
		return buildReqMsgWithID(t, "1", extraBody)
	}

	// newSvc builds a service with the stubs that processIncomingMDMCmds always touches; per-subtest stubs override.
	// The returned opts carries the activity mock, so subtests can assert on the deferred mdm_enrolled activity.
	newSvc := func(t *testing.T) (*Service, *mock.Store, *TestServerOpts, context.Context) {
		t.Helper()
		ds := new(mock.Store)
		opts := &TestServerOpts{}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		var svcImpl *Service
		switch v := svc.(type) {
		case validationMiddleware:
			svcImpl = v.Service.(*Service)
		case *Service:
			svcImpl = v
		}
		require.NotNil(t, svcImpl, "could not extract *Service from %T", svc)
		ds.MDMWindowsSaveResponseFunc = func(ctx context.Context, _ *fleet.MDMWindowsEnrolledDevice, _ fleet.EnrichedSyncML, _ []string) (*fleet.MDMWindowsSaveResponseResult, error) {
			return nil, nil
		}
		ds.GetWindowsMDMCommandsForResendingFunc = func(ctx context.Context, enrollmentID uint, cmdUUIDs []string) ([]*fleet.MDMWindowsCommand, error) {
			return nil, nil
		}
		// A linked enrollment whose mdm_enrolled activity has not been recorded yet resolves its host and claims the
		// activity; these are the defaults for the happy path, and subtests override them to exercise the rest.
		ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
			assert.Equal(t, []string{testHostUUID}, uuids)
			return []*fleet.Host{{ID: testHostID, UUID: testHostUUID, HardwareSerial: testSerial, Hostname: testHostname}}, nil
		}
		ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, mdmHardwareID string, _ time.Time) (bool, error) {
			assert.Equal(t, testHardwareID, mdmHardwareID)
			return true, nil
		}
		ds.GetWindowsZeroTouchHostFunc = func(_ context.Context, _ uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, newNotFoundError()
		}
		return svcImpl, ds, opts, ctx
	}

	// hasGetForDevDetailSerial reports whether responseCmds contains a Get for the SMBIOS serial number URI.
	hasGetForDevDetailSerial := func(cmds []*fleet.SyncMLCmd) bool {
		for _, c := range cmds {
			if c.XMLName.Local != fleet.CmdGet || len(c.Items) == 0 || c.Items[0].Target == nil {
				continue
			}
			if *c.Items[0].Target == devDetailSMBIOSSerialNumberURI {
				return true
			}
		}
		return false
	}

	// resultsBody builds a <Results> command (the device's reply to our DevDetail Get) with one <Item> per
	// (LocURI, Data) pair.
	resultsBody := func(items ...[2]string) string {
		var b strings.Builder
		b.WriteString("<Results><CmdID>r1</CmdID><MsgRef>1</MsgRef><CmdRef>" + resultsCmdRef + "</CmdRef>")
		for _, it := range items {
			b.WriteString(fmt.Sprintf("<Item><Source><LocURI>%s</LocURI></Source><Data>%s</Data></Item>", it[0], it[1]))
		}
		b.WriteString("</Results>")
		return b.String()
	}
	// serialResults is the common single-item reply carrying just the SMBIOS serial.
	serialResults := func(serial string) string {
		return resultsBody([2]string{devDetailSMBIOSSerialNumberURI, serial})
	}

	// stubLink wires the datastore funcs the linkage path calls when a host matches the reported serial. updated
	// controls UpdateMDMWindowsEnrollmentsHostUUID's return: true models the first link; false models the row already
	// holding this host_uuid (the WHERE host_uuid <> ? guard short-circuited). The enroll user is non-UPN so
	// LinkWindowsHostMDMEnrollment skips the post-link UPN/SCIM bookkeeping (and, when updated==false, returns before
	// MDMWindowsGetEnrolledDeviceWithDeviceID is consulted at all).
	stubLink := func(t *testing.T, ds *mock.Store, updated bool) {
		t.Helper()
		ds.WindowsHostLiteByHardwareSerialFunc = func(_ context.Context, serial string) (*fleet.HostLite, error) {
			assert.Equal(t, testSerial, serial)
			return &fleet.HostLite{ID: testHostID, UUID: testHostUUID}, nil
		}
		ds.MDMWindowsClearDeletedHostTeamFunc = func(ctx context.Context, mdmDeviceID string) error { return nil }
		ds.UpdateMDMWindowsEnrollmentsHostUUIDFunc = func(_ context.Context, _ uint, hostUUID, mdmDeviceID string) (bool, error) {
			assert.Equal(t, testHostUUID, hostUUID)
			assert.Equal(t, testDeviceID, mdmDeviceID)
			return updated, nil
		}
		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(_ context.Context, _ string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, MDMEnrollUserID: ""}, nil
		}
		// No incumbent holds the host, which is the ordinary case.
		ds.MDMWindowsConflictingEnrollmentHardwareIDFunc = func(_ context.Context, hostUUID, mdmHardwareID string) (bool, string, error) {
			assert.Equal(t, testHostUUID, hostUUID)
			assert.Equal(t, testHardwareID, mdmHardwareID)
			return false, "", nil
		}
		// No agent has enrolled as the host yet, as when the MDM session gets there before osquery's first report.
		ds.HostAgentEnrolledFunc = func(_ context.Context, hostID uint) (bool, error) {
			assert.Equal(t, testHostID, hostID)
			return false, nil
		}
		// The host was last linked to an enrollment from this hardware, as when its device enrolls again after a wipe.
		ds.GetWindowsMDMUUIDOwnerHardwareIDFunc = func(_ context.Context, hostID uint, hostUUID string) (string, error) {
			assert.Equal(t, testHostID, hostID)
			assert.Equal(t, testHostUUID, hostUUID)
			return testHardwareID, nil
		}
	}

	t.Run("unlinked enrollment: Get for DevDetail SMBIOSSerialNumber is injected", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
		reqMsg := buildReqMsg(t, "")

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, reqMsg, RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.True(t, hasGetForDevDetailSerial(cmds), "expected a Get for SMBIOSSerialNumber on an unlinked enrollment")
		assert.False(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked, "no Results present yet, so no host lookup expected")
		// The injected Get must use a stable fleet-internal CmdID so MDMWindowsSaveResponse can suppress the
		// "unmatched Windows MDM commands" warning when the device replies on the next session.
		var foundInternalCmdID bool
		for _, c := range cmds {
			if c.XMLName.Local == fleet.CmdGet && len(c.Items) > 0 && c.Items[0].Target != nil &&
				*c.Items[0].Target == devDetailSMBIOSSerialNumberURI {
				assert.True(t, fleet.IsFleetInternalCmdID(c.CmdID.Value),
					"CmdID %q must use the fleet-internal sentinel prefix", c.CmdID.Value)
				foundInternalCmdID = true
			}
		}
		assert.True(t, foundInternalCmdID, "expected to find the DevDetail Get among response commands")
	})

	t.Run("challenged session: Get goes out on the first trusted message", func(t *testing.T) {
		svc, _, _, ctx := newSvc(t)
		svc.keyValueStore = memoryKVStore()
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}

		// Real devices: MsgID 1 is challenged, MsgID 2 is the first trusted message, and MsgID 3 acks it.
		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsgWithID(t, "1", ""), RequestAuthStateChallenge)
		require.NoError(t, err)
		assert.False(t, hasGetForDevDetailSerial(cmds), "a challenge response carries only the auth status")

		cmds, err = svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsgWithID(t, "2", ""), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.True(t, hasGetForDevDetailSerial(cmds))

		cmds, err = svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsgWithID(t, "3", ""), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.False(t, hasGetForDevDetailSerial(cmds))
	})

	t.Run("already-linked enrollment: no Get and no host lookup", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: testHostUUID}
		reqMsg := buildReqMsg(t, "")

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, reqMsg, RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.False(t, hasGetForDevDetailSerial(cmds), "linked enrollment must not inject a DevDetail Get")
		assert.False(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked)
		assert.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
	})

	t.Run("Results with SMBIOS serial trigger linkage and skip the redundant Get", func(t *testing.T) {
		// Real devices answer the session-start Get mid-session (MsgID 3); linking is not gated to session start.
		for _, msgID := range []string{"1", "3"} {
			t.Run("MsgID "+msgID, func(t *testing.T) {
				svc, ds, _, ctx := newSvc(t)
				enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
				stubLink(t, ds, true)

				cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsgWithID(t, msgID, serialResults(testSerial)), RequestAuthStateTrusted)
				require.NoError(t, err)
				assert.True(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked)
				assert.True(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
				assert.Equal(t, testHostUUID, enrolledDevice.HostUUID, "linkage should update in-memory HostUUID")
				assert.False(t, hasGetForDevDetailSerial(cmds), "after successful linkage, no further Get should be injected")
			})
		}
	})

	t.Run("link guard by link source", func(t *testing.T) {
		const (
			testZTDID          = "ztd-registration-id"
			claimantHardwareID = "claimant-hardware-id"
		)
		cases := []struct {
			name                 string
			ztdID                string // empty links by the reported serial alone
			pendingAutopilotHost bool
			hardwareID           string
			conflicted           bool
			conflictErr          error
			agentEnrolled        bool
			agentErr             error
			staleEnrollment      bool // enrolled longer ago than the refetch window
			ownerUnknown         bool // no hardware ID is recorded for the host
			ownerErr             error
			wantConflictCheck    bool
			wantLinked           bool
		}{
			{
				name: "serial, host not held by other hardware: linked", hardwareID: testHardwareID,
				wantConflictCheck: true, wantLinked: true,
			},
			// Nothing corroborates a device-reported serial or ZTDID, so a device presenting the victim's must not take its host.
			{
				name: "serial, host already held by other hardware: refused", hardwareID: claimantHardwareID,
				conflicted: true, wantConflictCheck: true,
			},
			{
				name: "serial, conflict lookup fails: refused", hardwareID: testHardwareID,
				conflictErr: errors.New("db is down"), wantConflictCheck: true,
			},
			// A host with no Fleet MDM enrollment is held by its agent instead, which is what links it.
			{
				name: "serial, host an agent enrolled as: refused", hardwareID: testHardwareID,
				agentEnrolled: true, wantConflictCheck: true,
			},
			{
				name: "serial, host an agent enrolled as, stale enrollment: refused without a refetch", hardwareID: testHardwareID,
				agentEnrolled: true, staleEnrollment: true, wantConflictCheck: true,
			},
			{
				name: "serial, agent lookup fails: refused", hardwareID: testHardwareID,
				agentErr: errors.New("db is down"), wantConflictCheck: true,
			},
			{
				// An enrollment can carry an empty hardware ID, which must not match an empty recorded one.
				name: "serial, no hardware ID recorded for the host: refused", ownerUnknown: true, wantConflictCheck: true,
			},
			{
				name: "ZTDID, host not held by other hardware: linked", ztdID: testZTDID, hardwareID: testHardwareID,
				wantConflictCheck: true, wantLinked: true,
			},
			{
				name: "ZTDID, host already held by other hardware: refused", ztdID: testZTDID, hardwareID: claimantHardwareID,
				conflicted: true, wantConflictCheck: true,
			},
			{
				name: "ZTDID, conflict lookup fails: refused", ztdID: testZTDID, hardwareID: testHardwareID,
				conflictErr: errors.New("db is down"), wantConflictCheck: true,
			},
			{
				name: "ZTDID, host an agent enrolled as: refused", ztdID: testZTDID, hardwareID: testHardwareID,
				agentEnrolled: true, wantConflictCheck: true,
			},
			{
				name: "ZTDID, hardware ID lookup fails: refused", ztdID: testZTDID, hardwareID: testHardwareID,
				ownerErr: errors.New("db is down"), wantConflictCheck: true,
			},
			{
				name: "ZTDID, pending autopilot host without uuid: deferred before the conflict check", ztdID: testZTDID,
				pendingAutopilotHost: true, hardwareID: testHardwareID,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				svc, ds, _, ctx := newSvc(t)
				enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: tc.hardwareID, ZTDRegistrationID: tc.ztdID,
					CreatedAt: time.Now()}
				if tc.staleEnrollment {
					enrolledDevice.CreatedAt = time.Now().Add(-2 * windowsUnlinkedEnrollmentRefetchWindow)
				}
				svc.keyValueStore = memoryKVStore()
				stubLink(t, ds, true)
				var refetches int
				ds.UpdateHostRefetchRequestedFunc = func(_ context.Context, hostID uint, value bool) error {
					assert.Equal(t, testHostID, hostID)
					assert.True(t, value)
					refetches++
					return nil
				}
				ds.HostIDByAutopilotDeviceIDFunc = func(_ context.Context, autopilotDeviceID string) (uint, error) {
					assert.Equal(t, testZTDID, autopilotDeviceID)
					return testHostID, nil
				}
				ds.HostLiteFunc = func(_ context.Context, hostID uint) (*fleet.Host, error) {
					assert.Equal(t, testHostID, hostID)
					if tc.pendingAutopilotHost {
						return &fleet.Host{ID: testHostID}, nil
					}
					return &fleet.Host{ID: testHostID, UUID: testHostUUID}, nil
				}
				ds.MDMWindowsConflictingEnrollmentHardwareIDFunc = func(_ context.Context, hostUUID, mdmHardwareID string) (bool, string, error) {
					assert.Equal(t, testHostUUID, hostUUID)
					assert.Equal(t, tc.hardwareID, mdmHardwareID)
					if tc.conflicted {
						return true, testHardwareID, nil
					}
					return false, "", tc.conflictErr
				}
				ds.HostAgentEnrolledFunc = func(_ context.Context, hostID uint) (bool, error) {
					assert.Equal(t, testHostID, hostID)
					return tc.agentEnrolled, tc.agentErr
				}
				if tc.ownerUnknown || tc.ownerErr != nil {
					ds.GetWindowsMDMUUIDOwnerHardwareIDFunc = func(_ context.Context, _ uint, _ string) (string, error) {
						return "", tc.ownerErr
					}
				}

				// Every device reports a serial, so a refused or deferred ZTDID link must not fall through to the serial branch.
				cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, serialResults(testSerial)), RequestAuthStateTrusted)
				require.NoError(t, err, "the session must continue whether or not the link happens")
				if tc.ztdID != "" {
					assert.True(t, ds.HostIDByAutopilotDeviceIDFuncInvoked)
					assert.False(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked, "a ZTDID match decides the link on its own")
				} else {
					assert.True(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked)
				}
				assert.Equal(t, tc.wantConflictCheck, ds.MDMWindowsConflictingEnrollmentHardwareIDFuncInvoked)
				assert.Equal(t, tc.wantConflictCheck && !tc.conflicted && tc.conflictErr == nil, ds.HostAgentEnrolledFuncInvoked,
					"the agent check runs once the conflict check lets the link through")
				assert.Equal(t, tc.agentEnrolled && !tc.staleEnrollment, ds.UpdateHostRefetchRequestedFuncInvoked,
					"a refused link to a host an agent enrolled as asks that agent to report the MDM device ID now")
				assert.Equal(t, tc.wantLinked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
				if tc.wantLinked {
					assert.Equal(t, testHostUUID, enrolledDevice.HostUUID, "linkage should update in-memory HostUUID")
				} else {
					assert.Empty(t, enrolledDevice.HostUUID, "in-memory HostUUID must not be set without a link")
				}
				assert.False(t, ds.MDMWindowsSaveUnlinkedEnrollmentHardwareSerialFuncInvoked,
					"a matched host's serial is not persisted, so a one-time enroll secret minted later doesn't capture it")
				assert.Equal(t, !tc.wantLinked, hasGetForDevDetailSerial(cmds), "the Get is reinjected only while the enrollment is unlinked")

				if !tc.wantLinked {
					// The identifier is unverified, so further messages must not keep the named host refetching.
					_, err = svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsgWithID(t, "3", serialResults(testSerial)), RequestAuthStateTrusted)
					require.NoError(t, err)
					wantRefetches := 0
					if tc.agentEnrolled && !tc.staleEnrollment {
						wantRefetches = 1
					}
					assert.Equal(t, wantRefetches, refetches, "at most one refetch per enrollment")

					// The device keeps its MDM device ID when it enrolls again, but the new enrollment row gets its own refetch.
					reenrolled := *enrolledDevice
					reenrolled.ID++
					_, err = svc.processIncomingMDMCmds(ctx, &reenrolled, buildReqMsg(t, serialResults(testSerial)), RequestAuthStateTrusted)
					require.NoError(t, err)
					assert.Equal(t, 2*wantRefetches, refetches, "a re-enrollment of the same device requests its own refetch")
				}
			})
		}
	})

	t.Run("serial with no matching host (NotFound): Get is reinjected for retry", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
		// Production returns a fleet NotFound (not sql.ErrNoRows) when no Windows host matches the serial: the host
		// hasn't enrolled in osquery yet, or the serial is ambiguous. This is the common, non-error retry path.
		ds.WindowsHostLiteByHardwareSerialFunc = func(_ context.Context, _ string) (*fleet.HostLite, error) {
			return nil, &notFoundError{}
		}
		// On this branch the serial is persisted on the unlinked enrollment row, for a one-time enroll secret minted later.
		ds.MDMWindowsSaveUnlinkedEnrollmentHardwareSerialFunc = func(_ context.Context, mdmDeviceID string, hardwareSerial string) error {
			assert.Equal(t, testDeviceID, mdmDeviceID)
			assert.Equal(t, testSerial, hardwareSerial)
			return nil
		}

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, serialResults(testSerial)), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.True(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked)
		assert.True(t, ds.MDMWindowsSaveUnlinkedEnrollmentHardwareSerialFuncInvoked, "serial should be persisted on the unlinked enrollment")
		assert.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		assert.Empty(t, enrolledDevice.HostUUID, "no link means HostUUID stays empty")
		assert.True(t, hasGetForDevDetailSerial(cmds), "without a host match, the Get is reinjected for the next session")
	})

	t.Run("serial lookup fails with an unexpected error: non-fatal, Get reinjected", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
		// A non-NotFound error (e.g. a real DB failure) is logged and handled, but linkage stays non-fatal: the
		// management session must not fail and the Get must be reinjected so a later session retries.
		ds.WindowsHostLiteByHardwareSerialFunc = func(_ context.Context, _ string) (*fleet.HostLite, error) {
			return nil, errors.New("db unavailable")
		}

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, serialResults(testSerial)), RequestAuthStateTrusted)
		require.NoError(t, err, "a serial-lookup error must not fail the management session")
		assert.True(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked)
		assert.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		assert.Empty(t, enrolledDevice.HostUUID)
		assert.True(t, hasGetForDevDetailSerial(cmds), "after a lookup error, the Get is reinjected for the next session")
	})

	t.Run("Results carries the URI but an empty serial: no lookup, Get reinjected", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}

		// Whitespace-only Data trims to empty, so there is no usable serial and no host lookup should happen.
		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, serialResults("   ")), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.False(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked, "empty serial must not trigger a host lookup")
		assert.Empty(t, enrolledDevice.HostUUID)
		assert.True(t, hasGetForDevDetailSerial(cmds), "no usable serial means the Get is reinjected")
	})

	t.Run("placeholder serial: no lookup, no mislink, Get reinjected", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
		// Reproduce the staggered-mislink trap: an unrelated host already carries this junk placeholder serial, so a
		// naive lookup would return exactly one match and link THIS enrollment to the wrong host. The placeholder guard
		// must stop the lookup from ever running; these devices link via the osquery MDMDeviceID backstop instead.
		ds.WindowsHostLiteByHardwareSerialFunc = func(_ context.Context, _ string) (*fleet.HostLite, error) {
			return &fleet.HostLite{ID: 12345, UUID: "some-other-hosts-uuid"}, nil
		}

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, serialResults("To Be Filled By O.E.M.")), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.False(t, ds.WindowsHostLiteByHardwareSerialFuncInvoked, "placeholder serial must not trigger a host lookup")
		assert.Empty(t, enrolledDevice.HostUUID, "must not link to an unrelated host that shares a placeholder serial")
		assert.True(t, hasGetForDevDetailSerial(cmds), "placeholder serial defers linkage; the Get is reinjected")
	})

	t.Run("SMBIOSSerialNumber Item is not the first one: still found", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
		stubLink(t, ds, true)

		// The serial is the second Item in the Results command, not the first. A naive Items[0]-only scan misses it.
		body := resultsBody(
			[2]string{"./DevDetail/Ext/Microsoft/DeviceName", "DESKTOP-OTHER"},
			[2]string{devDetailSMBIOSSerialNumberURI, testSerial},
		)

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, body), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.Equal(t, testHostUUID, enrolledDevice.HostUUID)
		assert.False(t, hasGetForDevDetailSerial(cmds))
	})

	t.Run("link already applied by another path: HostUUID still refreshed in-memory", func(t *testing.T) {
		svc, ds, _, ctx := newSvc(t)
		enrolledDevice := &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMHardwareID: testHardwareID, HostUUID: ""}
		// updated=false simulates the row already holding host_uuid=testHostUUID (the WHERE host_uuid <> ? guard
		// short-circuited). In-memory state must still be refreshed so no redundant Get is sent.
		stubLink(t, ds, false)

		cmds, err := svc.processIncomingMDMCmds(ctx, enrolledDevice, buildReqMsg(t, serialResults(testSerial)), RequestAuthStateTrusted)
		require.NoError(t, err)
		assert.Equal(t, testHostUUID, enrolledDevice.HostUUID, "even updated=false must refresh in-memory HostUUID")
		assert.False(t, hasGetForDevDetailSerial(cmds), "in-memory HostUUID is now set; no redundant Get")
	})
}

// mockAndroidService is a minimal mock of android.Service for RunMDMCommand and WipeHost tests.
// Only IssueCustomCommand and WipeAndroidHost are implemented; all other methods panic if called.
type mockAndroidService struct {
	android.Service        // embed interface — unimplemented methods panic
	IssueCustomCommandFunc func(ctx context.Context, hostID uint, rawJSON []byte) (*android.MDMAndroidCommand, error)
	WipeAndroidHostFunc    func(ctx context.Context, hostID uint) error
}

func (m *mockAndroidService) IssueCustomCommand(ctx context.Context, hostID uint, rawJSON []byte) (*android.MDMAndroidCommand, error) {
	return m.IssueCustomCommandFunc(ctx, hostID, rawJSON)
}

func (m *mockAndroidService) WipeAndroidHost(ctx context.Context, hostID uint) error {
	return m.WipeAndroidHostFunc(ctx, hostID)
}

func TestRunMDMCommandAndroid(t *testing.T) {
	androidHost := &fleet.Host{
		ID:       100,
		UUID:     "android-uuid-1",
		Platform: "android",
		Hostname: "Pixel 7",
		TeamID:   new(uint(1)),
	}

	setupDS := func(t *testing.T) *mock.Store {
		ds := new(mock.Store)
		ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{androidHost}, nil
		}
		ds.AreHostsConnectedToFleetMDMFunc = func(_ context.Context, _ []*fleet.Host) (map[string]bool, error) {
			return map[string]bool{androidHost.UUID: true}, nil
		}
		ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}
		return ds
	}

	t.Run("success creates activity", func(t *testing.T) {
		ds := setupDS(t)
		androidMock := &mockAndroidService{
			IssueCustomCommandFunc: func(_ context.Context, hostID uint, rawJSON []byte) (*android.MDMAndroidCommand, error) {
				require.Equal(t, androidHost.ID, hostID)
				return &android.MDMAndroidCommand{
					CommandUUID: "cmd-uuid-1",
					CommandType: "REBOOT",
				}, nil
			},
		}
		opts := &TestServerOpts{
			SkipCreateTestUsers: true,
			AndroidModule:       androidMock,
		}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		var capturedActivity activity_api.ActivityDetails
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
			capturedActivity = act
			return nil
		}

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"REBOOT"}`))
		result, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.NoError(t, err)
		assert.Equal(t, "cmd-uuid-1", result.CommandUUID)
		assert.Equal(t, "REBOOT", result.RequestType)
		assert.Equal(t, "android", result.Platform)

		require.NotNil(t, capturedActivity)
		act, ok := capturedActivity.(*fleet.ActivityTypeRanCustomMDMCommand)
		require.True(t, ok)
		assert.Equal(t, androidHost.ID, act.HostID)
		assert.Equal(t, "android", act.Platform)
		assert.Equal(t, "REBOOT", act.RequestType)
	})

	t.Run("premium gating rejects LOCK without license", func(t *testing.T) {
		ds := setupDS(t)
		opts := &TestServerOpts{SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"LOCK"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.Error(t, err)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
	})

	t.Run("premium gating rejects RESET_PASSWORD without license", func(t *testing.T) {
		ds := setupDS(t)
		opts := &TestServerOpts{SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"RESET_PASSWORD"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.Error(t, err)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
	})

	t.Run("premium gating allows REBOOT without license", func(t *testing.T) {
		ds := setupDS(t)
		androidMock := &mockAndroidService{
			IssueCustomCommandFunc: func(_ context.Context, _ uint, _ []byte) (*android.MDMAndroidCommand, error) {
				return &android.MDMAndroidCommand{
					CommandUUID: "cmd-uuid-reboot",
					CommandType: "REBOOT",
				}, nil
			},
		}
		opts := &TestServerOpts{
			SkipCreateTestUsers: true,
			AndroidModule:       androidMock,
		}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			return nil
		}

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"REBOOT"}`))
		result, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.NoError(t, err)
		assert.Equal(t, "REBOOT", result.RequestType)
	})

	t.Run("premium gating allows LOCK with premium license", func(t *testing.T) {
		ds := setupDS(t)
		androidMock := &mockAndroidService{
			IssueCustomCommandFunc: func(_ context.Context, _ uint, _ []byte) (*android.MDMAndroidCommand, error) {
				return &android.MDMAndroidCommand{
					CommandUUID: "cmd-uuid-lock",
					CommandType: "LOCK",
				}, nil
			},
		}
		opts := &TestServerOpts{
			SkipCreateTestUsers: true,
			AndroidModule:       androidMock,
			License:             &fleet.LicenseInfo{Tier: fleet.TierPremium},
		}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			return nil
		}

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"LOCK"}`))
		result, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.NoError(t, err)
		assert.Equal(t, "LOCK", result.RequestType)
	})

	t.Run("rejects multiple Android hosts", func(t *testing.T) {
		ds := new(mock.Store)
		androidHost2 := &fleet.Host{ID: 101, UUID: "android-uuid-2", Platform: "android", TeamID: new(uint(1))}
		ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{androidHost, androidHost2}, nil
		}
		ds.AreHostsConnectedToFleetMDMFunc = func(_ context.Context, _ []*fleet.Host) (map[string]bool, error) {
			return map[string]bool{androidHost.UUID: true, androidHost2.UUID: true}, nil
		}
		ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: true},
			}, nil
		}

		opts := &TestServerOpts{SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"REBOOT"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID, androidHost2.UUID})
		require.Error(t, err)
		require.ErrorContains(t, err, "can only target a single host")
	})

	t.Run("android MDM not configured", func(t *testing.T) {
		ds := new(mock.Store)
		ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{androidHost}, nil
		}
		ds.AreHostsConnectedToFleetMDMFunc = func(_ context.Context, hosts []*fleet.Host) (map[string]bool, error) {
			return map[string]bool{androidHost.UUID: true}, nil
		}
		ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{AndroidEnabledAndConfigured: false},
			}, nil
		}

		opts := &TestServerOpts{SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"REBOOT"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.Error(t, err)
		require.ErrorContains(t, err, "Android MDM isn't turned on")
	})

	// The custom command path runs the same wipe validation as the dedicated wipe endpoint,
	// which allows wipe on both company-owned and personally-owned hosts on any tier.
	setupWipeDS := func(t *testing.T, enrollmentStatus string) *mock.Store {
		ds := setupDS(t)
		// ListHostsLiteByUUIDs does not populate host.MDM, so the host the wipe validation
		// sees must come from a separate load.
		hostWithMDM := *androidHost
		hostWithMDM.MDM = fleet.MDMHostData{EnrollmentStatus: new(enrollmentStatus)}
		ds.HostFunc = func(_ context.Context, id uint) (*fleet.Host, error) {
			require.Equal(t, androidHost.ID, id)
			return &hostWithMDM, nil
		}
		ds.GetHostLockWipeStatusFunc = func(_ context.Context, h *fleet.Host) (*fleet.HostLockWipeStatus, error) {
			require.Equal(t, androidHost.ID, h.ID)
			return &fleet.HostLockWipeStatus{HostFleetPlatform: "android"}, nil
		}
		return ds
	}

	t.Run("allows WIPE on company-owned and personally-owned hosts", func(t *testing.T) {
		payloads := []struct {
			name        string
			payload     string
			premiumOnly bool
		}{
			{name: "explicit type", payload: `{"type":"WIPE","wipeParams":{}}`},
			{name: "lowercase type", payload: `{"type":"wipe","wipeParams":{}}`},
			{name: "padded type", payload: `{"type":" Wipe ","wipeParams":{}}`},
			// AMAPI sets the type to WIPE itself when only wipeParams is given, so a payload
			// with no type at all still wipes the device. This is the shape the AMAPI docs
			// recommend, and wipeReason exists specifically for the BYOD work-profile case.
			{name: "inferred from wipeParams", payload: `{"wipeParams":{}}`},
			{name: "inferred with wipeReason", payload: `{"wipeParams":{"wipeReason":{"defaultMessage":"bye"}}}`},
			// A mismatched type must not skip the wipe validation. LOCK is premium gated, so
			// it only reaches the wipe check on Premium.
			{name: "wipeParams under another type", payload: `{"type":"LOCK","wipeParams":{}}`, premiumOnly: true},
		}
		ownerships := []struct {
			name             string
			enrollmentStatus string
		}{
			{"company-owned", fleet.MDMEnrollmentStatusAutomatic},
			{"personally-owned", fleet.MDMEnrollmentStatusPersonal},
		}
		tiers := []struct {
			name    string
			license *fleet.LicenseInfo
		}{
			// Android wipe is available on Fleet Free, matching the dedicated endpoint
			{"free", nil},
			{"premium", &fleet.LicenseInfo{Tier: fleet.TierPremium}},
		}

		for _, tier := range tiers {
			for _, ownership := range ownerships {
				for _, tc := range payloads {
					if tc.premiumOnly && tier.license == nil {
						continue
					}
					t.Run(tier.name+"/"+ownership.name+"/"+tc.name, func(t *testing.T) {
						ds := setupWipeDS(t, ownership.enrollmentStatus)
						var issuedJSON []byte
						androidMock := &mockAndroidService{
							IssueCustomCommandFunc: func(_ context.Context, hostID uint, rawJSON []byte) (*android.MDMAndroidCommand, error) {
								require.Equal(t, androidHost.ID, hostID)
								issuedJSON = rawJSON
								return &android.MDMAndroidCommand{
									CommandUUID: "cmd-uuid-wipe",
									CommandType: "WIPE",
								}, nil
							},
						}
						opts := &TestServerOpts{
							SkipCreateTestUsers: true,
							AndroidModule:       androidMock,
							License:             tier.license,
						}
						svc, ctx := newTestService(t, ds, nil, nil, opts)
						ctx = test.UserContext(ctx, test.UserAdmin)

						var capturedActivity activity_api.ActivityDetails
						opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
							capturedActivity = act
							return nil
						}

						encoded := base64.StdEncoding.EncodeToString([]byte(tc.payload))
						result, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
						require.NoError(t, err)
						assert.Equal(t, "WIPE", result.RequestType)
						assert.JSONEq(t, tc.payload, string(issuedJSON))
						assert.True(t, ds.HostFuncInvoked, "the wipe validation must load the host")
						assert.NotNil(t, capturedActivity)
					})
				}
			}
		}
	})

	t.Run("refuses WIPE while a lock or wipe is pending or the host is wiped", func(t *testing.T) {
		wipeCmd := &fleet.MDMCommand{CommandUUID: "wipe-uuid", RequestType: "WIPE"}
		lockCmd := &fleet.MDMCommand{CommandUUID: "lock-uuid", RequestType: "LOCK"}
		cases := []struct {
			name       string
			status     fleet.HostLockWipeStatus
			wantMsg    string
			wantStatus int
		}{
			{
				name:       "pending wipe",
				status:     fleet.HostLockWipeStatus{WipeMDMCommand: wipeCmd},
				wantMsg:    "Host has pending wipe request. The host will be wiped when it comes online.",
				wantStatus: http.StatusUnprocessableEntity,
			},
			{
				name:       "pending lock",
				status:     fleet.HostLockWipeStatus{LockMDMCommand: lockCmd},
				wantMsg:    "Host has pending lock request. Host cannot be wiped until lock is complete.",
				wantStatus: http.StatusUnprocessableEntity,
			},
			{
				name: "already wiped",
				status: fleet.HostLockWipeStatus{
					WipeMDMCommand:       wipeCmd,
					WipeMDMCommandResult: &fleet.MDMCommandResult{Status: string(android.MDMAndroidCommandStatusAcknowledged)},
				},
				wantMsg:    "Host is already wiped.",
				wantStatus: http.StatusConflict,
			},
		}
		payloads := []string{`{"type":"WIPE","wipeParams":{}}`, `{"wipeParams":{}}`}

		for _, tc := range cases {
			for _, payload := range payloads {
				t.Run(tc.name+"/"+payload, func(t *testing.T) {
					ds := setupWipeDS(t, fleet.MDMEnrollmentStatusPersonal)
					ds.GetHostLockWipeStatusFunc = func(_ context.Context, _ *fleet.Host) (*fleet.HostLockWipeStatus, error) {
						status := tc.status
						status.HostFleetPlatform = "android"
						return &status, nil
					}
					androidMock := &mockAndroidService{
						IssueCustomCommandFunc: func(_ context.Context, _ uint, _ []byte) (*android.MDMAndroidCommand, error) {
							t.Error("no command should be sent to AMAPI")
							return nil, errors.New("unexpected AMAPI call")
						},
					}
					opts := &TestServerOpts{
						SkipCreateTestUsers: true,
						AndroidModule:       androidMock,
					}
					svc, ctx := newTestService(t, ds, nil, nil, opts)
					ctx = test.UserContext(ctx, test.UserAdmin)
					opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
						t.Error("no activity should be created")
						return nil
					}

					encoded := base64.StdEncoding.EncodeToString([]byte(payload))
					_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
					require.Error(t, err)
					require.ErrorContains(t, err, tc.wantMsg)
					var clientErr interface{ IsClientError() bool }
					require.ErrorAs(t, err, &clientErr)
					require.True(t, clientErr.IsClientError())
					gotStatus := http.StatusUnprocessableEntity
					var statusErr interface{ Status() int }
					if errors.As(err, &statusErr) {
						gotStatus = statusErr.Status()
					}
					require.Equal(t, tc.wantStatus, gotStatus)
				})
			}
		}
	})

	t.Run("non-WIPE command skips the wipe validation", func(t *testing.T) {
		ds := setupWipeDS(t, fleet.MDMEnrollmentStatusPersonal)
		androidMock := &mockAndroidService{
			IssueCustomCommandFunc: func(_ context.Context, _ uint, _ []byte) (*android.MDMAndroidCommand, error) {
				return &android.MDMAndroidCommand{
					CommandUUID: "cmd-uuid-reboot",
					CommandType: "REBOOT",
				}, nil
			},
		}
		opts := &TestServerOpts{
			SkipCreateTestUsers: true,
			AndroidModule:       androidMock,
		}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			return nil
		}

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"REBOOT"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.NoError(t, err)
		assert.False(t, ds.HostFuncInvoked, "only WIPE should pay for the extra host load")
	})

	t.Run("lowercase command type is normalized to uppercase", func(t *testing.T) {
		ds := setupDS(t)
		var capturedJSON []byte
		androidMock := &mockAndroidService{
			IssueCustomCommandFunc: func(_ context.Context, _ uint, rawJSON []byte) (*android.MDMAndroidCommand, error) {
				capturedJSON = rawJSON
				return &android.MDMAndroidCommand{
					CommandUUID: "cmd-uuid-lower",
					CommandType: "REBOOT",
				}, nil
			},
		}
		opts := &TestServerOpts{
			SkipCreateTestUsers: true,
			AndroidModule:       androidMock,
		}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			return nil
		}

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"reboot"}`))
		result, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.NoError(t, err)
		assert.Equal(t, "REBOOT", result.RequestType)
		assert.Contains(t, string(capturedJSON), `"type":"reboot"`, "original JSON should be passed to IssueCustomCommand")
	})

	t.Run("lowercase lock is premium gated", func(t *testing.T) {
		ds := setupDS(t)
		opts := &TestServerOpts{SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"lock"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.Error(t, err)
		require.ErrorIs(t, err, fleet.ErrMissingLicense)
	})

	t.Run("AMAPI error surfaces as bad request not 500", func(t *testing.T) {
		ds := setupDS(t)
		androidMock := &mockAndroidService{
			IssueCustomCommandFunc: func(_ context.Context, _ uint, _ []byte) (*android.MDMAndroidCommand, error) {
				return nil, &fleet.BadRequestError{Message: "Android Management API rejected the command: Internal Server Error"}
			},
		}
		opts := &TestServerOpts{
			SkipCreateTestUsers: true,
			AndroidModule:       androidMock,
		}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = test.UserContext(ctx, test.UserAdmin)

		encoded := base64.StdEncoding.EncodeToString([]byte(`{"type":"NOT_A_REAL_COMMAND"}`))
		_, err := svc.RunMDMCommand(ctx, encoded, []string{androidHost.UUID})
		require.Error(t, err)
		var badReq *fleet.BadRequestError
		require.ErrorAs(t, err, &badReq)
		assert.Contains(t, badReq.Message, "rejected the command")
	})
}

func TestUpdateAppConfigMDMDiskEncryptionPINOnly(t *testing.T) {
	// enabling only the BitLocker PIN doesn't enable key escrow, so it must
	// not require the server private key
	ds := new(mock.Store)
	// construct the concrete Service directly to reach the unexported method;
	// it performs no authorization or license checks of its own
	svc := &Service{ds: ds} // no server private key configured
	svc.SetActivityService(&mock.MockActivityService{
		NewActivityFunc: func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			// the PIN is a Windows disk encryption setting, so its change is
			// recorded as a windows settings edit
			require.Equal(t, fleet.ActivityTypeEditedDiskEncryptionSettings{}.ActivityName(), activity.ActivityName())
			edited, ok := activity.(fleet.ActivityTypeEditedDiskEncryptionSettings)
			require.True(t, ok)
			require.Equal(t, "windows", edited.Platform)
			return nil
		},
	})
	ctx := test.UserContext(t.Context(), test.UserAdmin)

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				WindowsEnabledAndConfigured: true,
				WindowsSettings: fleet.WindowsSettings{
					EnableDiskEncryption: optjson.SetBool(true),
				},
			},
		}, nil
	}
	var savedConfig *fleet.AppConfig
	ds.SaveAppConfigFunc = func(ctx context.Context, info *fleet.AppConfig) error {
		savedConfig = info
		return nil
	}

	err := svc.updateAppConfigMDMDiskEncryption(ctx, fleet.DiskEncryptionSettingsChanges{}, new(true))
	require.NoError(t, err)
	require.NotNil(t, savedConfig)
	require.True(t, savedConfig.MDM.RequireBitLockerPIN.Value)
}

func TestResolvePerPlatformDiskEncryptionPayload(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload fleet.MDMDiskEncryptionSettingsPayload
		want    fleet.DiskEncryptionSettingsChanges
		wantErr bool
	}{
		{
			name:    "empty payload changes nothing",
			payload: fleet.MDMDiskEncryptionSettingsPayload{},
			want:    fleet.DiskEncryptionSettingsChanges{},
		},
		{
			name:    "flat toggle fans out to all four",
			payload: fleet.MDMDiskEncryptionSettingsPayload{EnableDiskEncryption: new(true)},
			want: fleet.DiskEncryptionSettingsChanges{
				MacOSEnable: new(true), MacOSEscrow: new(true), WindowsEnable: new(true), LinuxEscrow: new(true),
			},
		},
		{
			name: "per-platform values pass through",
			payload: fleet.MDMDiskEncryptionSettingsPayload{
				MacOSSettings:   &fleet.MacOSDiskEncryptionSettingsPayload{EnableDiskEncryption: new(true)},
				WindowsSettings: &fleet.WindowsDiskEncryptionSettingsPayload{EnableDiskEncryption: new(false)},
			},
			want: fleet.DiskEncryptionSettingsChanges{
				MacOSEnable: new(true), WindowsEnable: new(false),
			},
		},
		{
			name: "flat agreeing with per-platform fans out",
			payload: fleet.MDMDiskEncryptionSettingsPayload{
				EnableDiskEncryption: new(true),
				WindowsSettings:      &fleet.WindowsDiskEncryptionSettingsPayload{EnableDiskEncryption: new(true)},
			},
			want: fleet.DiskEncryptionSettingsChanges{
				MacOSEnable: new(true), MacOSEscrow: new(true), WindowsEnable: new(true), LinuxEscrow: new(true),
			},
		},
		{
			name: "flat conflicting with per-platform errors",
			payload: fleet.MDMDiskEncryptionSettingsPayload{
				EnableDiskEncryption: new(true),
				LinuxSettings:        &fleet.LinuxDiskEncryptionSettingsPayload{EnableEscrowDiskEncryptionKey: new(false)},
			},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.payload.ResolvePerPlatform()
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestResolveBitLockerPINPayload(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload fleet.MDMDiskEncryptionSettingsPayload
		want    *bool
		wantErr bool
	}{
		{"neither provided", fleet.MDMDiskEncryptionSettingsPayload{}, nil, false},
		{"deprecated only", fleet.MDMDiskEncryptionSettingsPayload{RequireBitLockerPIN: new(true)}, new(true), false},
		{
			"canonical only",
			fleet.MDMDiskEncryptionSettingsPayload{
				WindowsSettings: &fleet.WindowsDiskEncryptionSettingsPayload{RequireBitLockerPIN: new(true)},
			},
			new(true), false,
		},
		{
			"both agreeing",
			fleet.MDMDiskEncryptionSettingsPayload{
				RequireBitLockerPIN: new(false),
				WindowsSettings:     &fleet.WindowsDiskEncryptionSettingsPayload{RequireBitLockerPIN: new(false)},
			},
			new(false), false,
		},
		{
			"both disagreeing conflicts",
			fleet.MDMDiskEncryptionSettingsPayload{
				RequireBitLockerPIN: new(true),
				WindowsSettings:     &fleet.WindowsDiskEncryptionSettingsPayload{RequireBitLockerPIN: new(false)},
			},
			nil, true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.payload.ResolveBitLockerPIN()
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// windowsMDMEnrollmentInstalledFromDEP has to reproduce, from the stored row, the automatic-enrollment flag that
// storeWindowsMDMEnrolledDevice derives from the live request, so pin the whole truth table.
func TestWindowsMDMEnrollmentInstalledFromDEP(t *testing.T) {
	inOOBE := new(time.Now().UTC())
	for _, tc := range []struct {
		name                    string
		enrollUserID            string
		awaitingConfigurationAt *time.Time
		want                    bool
	}{
		{"Entra enrollment during OOBE is automatic", "fleetie@example.com", inOOBE, true},
		{"Autopilot enrollment whose token carried no UPN is still automatic", "", inOOBE, true},
		{"Entra enrollment outside OOBE is user-driven", "fleetie@example.com", nil, false},
		{"programmatic enrollment is not automatic", "host-uuid-from-osquery", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := windowsMDMEnrollmentInstalledFromDEP(&fleet.MDMWindowsEnrolledDevice{
				MDMEnrollUserID:         tc.enrollUserID,
				AwaitingConfigurationAt: tc.awaitingConfigurationAt,
			})
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestWindowsMDMDeferredEnrolledActivity covers the mdm_enrolled activity for Windows enrollments that had no host at
// enrollment time. Entra (automatic) enrollments carry neither a host UUID nor a serial in the WSTEP exchange, so their
// activity is recorded on the management session that first links the enrollment to a host, and only once.
func TestWindowsMDMDeferredEnrolledActivity(t *testing.T) {
	const (
		testDeviceID   = "test-device-id"
		testHardwareID = "test-hardware-id"
		testSerial     = "ABC123XYZ"
		testHostUUID   = "host-uuid-from-osquery"
		testHostname   = "DESKTOP-0C89RC0"
		testHostID     = uint(99)
	)

	// newSvc wires a service whose activity writes are captured in env.recorded. Setting env.activityErr makes the
	// activity service fail instead of recording.
	type env struct {
		svc         *Service
		ds          *mock.Store
		ctx         context.Context
		recorded    []fleet.ActivityDetails
		activityErr error
	}
	newSvc := func(t *testing.T) *env {
		t.Helper()
		ds := new(mock.Store)
		opts := &TestServerOpts{}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		svcImpl, ok := svc.(*Service)
		if !ok {
			svcImpl = svc.(validationMiddleware).Service.(*Service)
		}
		e := &env{svc: svcImpl, ds: ds, ctx: ctx}

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
			if e.activityErr != nil {
				return e.activityErr
			}
			e.recorded = append(e.recorded, act)
			return nil
		}
		ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
			assert.Equal(t, []string{testHostUUID}, uuids)
			return []*fleet.Host{{ID: testHostID, UUID: testHostUUID, HardwareSerial: testSerial, Hostname: testHostname}}, nil
		}
		ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, mdmHardwareID string, _ time.Time) (bool, error) {
			assert.Equal(t, testHardwareID, mdmHardwareID)
			return true, nil
		}
		ds.GetWindowsZeroTouchHostFunc = func(_ context.Context, _ uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, newNotFoundError()
		}
		return e
	}

	// entraEnrollment is a linked Entra enrollment whose activity has not been recorded yet. awaiting_configuration_at
	// is set, which is what the enrollment records for an automatic (OOBE/Autopilot) enrollment.
	entraEnrollment := func() *fleet.MDMWindowsEnrolledDevice {
		return &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:             testDeviceID,
			MDMHardwareID:           testHardwareID,
			HostUUID:                testHostUUID,
			MDMEnrollUserID:         "fleetie@example.com",
			AwaitingConfigurationAt: new(time.Now().UTC()),
		}
	}

	t.Run("linked enrollment without an activity yet: recorded with host id and serial", func(t *testing.T) {
		e := newSvc(t)

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		require.True(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		require.Len(t, e.recorded, 1)
		act, ok := e.recorded[0].(*fleet.ActivityTypeMDMEnrolled)
		require.True(t, ok, "expected an mdm_enrolled activity, got %T", e.recorded[0])
		assert.Equal(t, testHostID, act.HostID)
		require.NotNil(t, act.HostSerial)
		assert.Equal(t, testSerial, *act.HostSerial)
		assert.Equal(t, testHostname, act.HostDisplayName)
		assert.Equal(t, fleet.MDMPlatformMicrosoft, act.MDMPlatform)
		assert.Equal(t, "windows", act.Platform)
		assert.True(t, act.InstalledFromDEP, "Entra enrollment in OOBE is Windows' automatic enrollment")
		assert.Equal(t, []uint{testHostID}, act.HostIDs(), "the activity must land on the host's timeline")
	})

	t.Run("enrollment that already has an activity: no claim, no activity", func(t *testing.T) {
		e := newSvc(t)
		device := entraEnrollment()
		device.EnrolledActivityAt = new(time.Now())

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, device)

		assert.False(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked, "the in-memory check must short-circuit before any query")
		assert.False(t, e.ds.ListHostsLiteByUUIDsFuncInvoked)
		assert.Empty(t, e.recorded)
	})

	t.Run("still-unlinked enrollment: nothing recorded and the claim is left for later", func(t *testing.T) {
		e := newSvc(t)
		device := entraEnrollment()
		device.HostUUID = ""

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, device)

		assert.False(t, e.ds.ListHostsLiteByUUIDsFuncInvoked, "an unlinked enrollment must not reach the database")
		assert.False(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		assert.Empty(t, e.recorded)
	})

	t.Run("activity write fails: the claim is released so a later session retries", func(t *testing.T) {
		e := newSvc(t)
		var released bool
		var claimedAt, releasedAt time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, at time.Time) (bool, error) {
			claimedAt = at
			return true, nil
		}
		e.ds.MDMWindowsReleaseEnrolledActivityClaimFunc = func(_ context.Context, mdmHardwareID string, at time.Time) error {
			assert.Equal(t, testHardwareID, mdmHardwareID)
			released, releasedAt = true, at
			return nil
		}
		e.activityErr = errors.New("activity store unavailable")

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		assert.True(t, released, "a failed activity write must not leave the enrollment marked as announced")
		assert.Equal(t, claimedAt, releasedAt, "the release must be scoped to the timestamp that was claimed")
		assert.Empty(t, e.recorded)
	})

	t.Run("another path claimed it first: no duplicate activity", func(t *testing.T) {
		e := newSvc(t)
		// The claim is the exactly-once guard: two sessions (or a session racing orbit enroll) can both reach here, but
		// only the one whose UPDATE affects a row records the activity.
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, _ time.Time) (bool, error) { return false, nil }

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		assert.True(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		assert.Empty(t, e.recorded)
	})

	t.Run("host was deleted: the claim is spent so later sessions stop re-checking", func(t *testing.T) {
		e := newSvc(t)
		var lookups int
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			lookups++
			return nil, nil
		}
		var claimedWith time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, mdmHardwareID string, at time.Time) (bool, error) {
			assert.Equal(t, testHardwareID, mdmHardwareID)
			claimedWith = at
			return true, nil
		}

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		require.True(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		assert.Equal(t, 2, lookups, "the replica miss must be confirmed against the primary before suppressing")
		assert.Equal(t, common_mysql.GetDefaultNonZeroTime(), claimedWith,
			"an enrollment that can never be announced is marked with the zero-time value, not a real timestamp")
		assert.Empty(t, e.recorded, "nothing to attribute the activity to, so none is recorded")
	})

	t.Run("replica has not caught up: the primary confirm finds the host and the activity is recorded", func(t *testing.T) {
		e := newSvc(t)
		var calls int
		e.ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			calls++
			if calls == 1 {
				require.False(t, ctxdb.IsPrimaryRequired(ctx), "the first lookup should go to the replica")
				return nil, nil // replica lag: the orbit enroll that created this host has not replicated yet
			}
			require.True(t, ctxdb.IsPrimaryRequired(ctx), "the confirm must go to the primary")
			return []*fleet.Host{{ID: testHostID, UUID: testHostUUID, HardwareSerial: testSerial, Hostname: testHostname}}, nil
		}

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		assert.Equal(t, 2, calls)
		require.Len(t, e.recorded, 1, "a lagging replica must not cost the activity")
		act := e.recorded[0].(*fleet.ActivityTypeMDMEnrolled)
		assert.Equal(t, testHostID, act.HostID)
	})

	t.Run("dual-boot Linux host shares the UUID: the activity goes to the linked Windows host", func(t *testing.T) {
		e := newSvc(t)
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{
				{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"},
				{ID: testHostID, UUID: testHostUUID, Platform: "windows", HardwareSerial: testSerial, Hostname: testHostname},
			}, nil
		}
		e.ds.HostLiteFunc = func(_ context.Context, id uint) (*fleet.Host, error) {
			assert.Equal(t, testHostID, id)
			return &fleet.Host{ID: id, UUID: testHostUUID, Platform: "windows", HardwareSerial: testSerial, Hostname: testHostname}, nil
		}
		var claimedWith time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, at time.Time) (bool, error) {
			claimedWith = at
			return true, nil
		}
		device := entraEnrollment()
		device.LinkedHostID = new(testHostID)

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, device)

		require.Len(t, e.recorded, 1, "a Linux host sharing the UUID must not cost the Windows host its activity")
		act := e.recorded[0].(*fleet.ActivityTypeMDMEnrolled)
		assert.Equal(t, testHostID, act.HostID)
		assert.NotEqual(t, common_mysql.GetDefaultNonZeroTime(), claimedWith, "the claim must not be spent as if the host was deleted")
	})

	t.Run("dual-boot host linked earlier in the same request: the linked host is reloaded and the activity recorded", func(t *testing.T) {
		e := newSvc(t)
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{
				{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"},
				{ID: testHostID, UUID: testHostUUID, Platform: "windows", HardwareSerial: testSerial, Hostname: testHostname},
			}, nil
		}
		// The link paths only set HostUUID on the in-memory enrollment, so LinkedHostID is still nil here.
		e.ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			assert.Equal(t, testDeviceID, mdmDeviceID)
			require.True(t, ctxdb.IsPrimaryRequired(ctx), "the reload must go to the primary, the link was just written there")
			reloaded := entraEnrollment()
			reloaded.LinkedHostID = new(testHostID)
			return reloaded, nil
		}
		var claimedWith time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, at time.Time) (bool, error) {
			claimedWith = at
			return true, nil
		}

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		require.True(t, e.ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
		require.Len(t, e.recorded, 1, "an enrollment linked in this request must still get its activity on a shared UUID")
		act := e.recorded[0].(*fleet.ActivityTypeMDMEnrolled)
		assert.Equal(t, testHostID, act.HostID)
		assert.NotEqual(t, common_mysql.GetDefaultNonZeroTime(), claimedWith, "the claim must not be spent as if the host was deleted")
	})

	t.Run("dual-boot host: the linked host is taken from the primary list, not read again", func(t *testing.T) {
		e := newSvc(t)
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{
				{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"},
				{ID: testHostID, UUID: testHostUUID, Platform: "windows", HardwareSerial: testSerial, Hostname: testHostname},
			}, nil
		}
		// A replica read here could miss the Windows host and drop the activity.
		e.ds.HostLiteFunc = func(_ context.Context, _ uint) (*fleet.Host, error) {
			return nil, newNotFoundError()
		}
		device := entraEnrollment()
		device.LinkedHostID = new(testHostID)

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, device)

		assert.False(t, e.ds.HostLiteFuncInvoked, "the linked host should come from the list already loaded")
		assert.False(t, e.ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked, "LinkedHostID is already known, no reload needed")
		require.Len(t, e.recorded, 1)
		act := e.recorded[0].(*fleet.ActivityTypeMDMEnrolled)
		assert.Equal(t, testHostID, act.HostID)
	})

	t.Run("hosts share the UUID and the Windows host is gone: the claim is spent", func(t *testing.T) {
		e := newSvc(t)
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{
				{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"},
				{ID: testHostID + 2, UUID: testHostUUID, Platform: "ubuntu"},
			}, nil
		}
		e.ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(_ context.Context, _ string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return entraEnrollment(), nil // still no linked Windows host
		}
		var claimedWith time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, at time.Time) (bool, error) {
			claimedWith = at
			return true, nil
		}

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		assert.True(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		assert.Equal(t, common_mysql.GetDefaultNonZeroTime(), claimedWith)
		assert.Empty(t, e.recorded)
	})

	t.Run("replica returns only the Linux host: the linked Windows host is confirmed on the primary", func(t *testing.T) {
		e := newSvc(t)
		var calls int
		e.ds.ListHostsLiteByUUIDsFunc = func(ctx context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			calls++
			if !ctxdb.IsPrimaryRequired(ctx) {
				// replica lag: the Windows host has not replicated yet, only the Linux side sharing the UUID is there
				return []*fleet.Host{{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"}}, nil
			}
			return []*fleet.Host{
				{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"},
				{ID: testHostID, UUID: testHostUUID, Platform: "windows", HardwareSerial: testSerial, Hostname: testHostname},
			}, nil
		}
		var claimedWith time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, at time.Time) (bool, error) {
			claimedWith = at
			return true, nil
		}
		device := entraEnrollment()
		device.LinkedHostID = new(testHostID)

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, device)

		assert.Equal(t, 2, calls, "a linked enrollment must confirm the host list on the primary even when one host came back")
		require.Len(t, e.recorded, 1, "the Linux host must not get the Windows enrollment activity")
		act := e.recorded[0].(*fleet.ActivityTypeMDMEnrolled)
		assert.Equal(t, testHostID, act.HostID)
		assert.NotEqual(t, common_mysql.GetDefaultNonZeroTime(), claimedWith)
	})

	t.Run("only the Linux host is left and the enrollment is linked to the Windows host: the Linux host does not take it", func(t *testing.T) {
		e := newSvc(t)
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return []*fleet.Host{{ID: testHostID + 1, UUID: testHostUUID, Platform: "ubuntu"}}, nil
		}
		var claimedWith time.Time
		e.ds.MDMWindowsClaimEnrolledActivityFunc = func(_ context.Context, _ string, at time.Time) (bool, error) {
			claimedWith = at
			return true, nil
		}
		device := entraEnrollment()
		device.LinkedHostID = new(testHostID)

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, device)

		assert.Empty(t, e.recorded, "a single host that is not the linked one must not get the activity")
		require.True(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		assert.Equal(t, common_mysql.GetDefaultNonZeroTime(), claimedWith, "the linked Windows host is gone, so the claim is spent")
	})

	t.Run("host lookup fails: non-fatal, claim untouched", func(t *testing.T) {
		e := newSvc(t)
		e.ds.ListHostsLiteByUUIDsFunc = func(_ context.Context, _ fleet.TeamFilter, _ []string) ([]*fleet.Host, error) {
			return nil, errors.New("db unavailable")
		}

		e.svc.maybeCreateWindowsMDMEnrolledActivity(e.ctx, entraEnrollment())

		assert.False(t, e.ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		assert.Empty(t, e.recorded)
	})
}

func TestValidateProfileDeployFlags(t *testing.T) {
	free := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierFree})
	premium := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	require.NoError(t, validateProfileDeployFlags(free, false, false, true, ""), "false for hidden and self-service on an Apple profile should not fail on free")
	require.ErrorContains(t, validateProfileDeployFlags(free, false, true, false, ""), ErrMissingLicense.Error(), "hidden on free tier should fail")
	require.NoError(t, validateProfileDeployFlags(premium, true, false, true, ""), "self service on premium tier should succeed")
	require.NoError(t, validateProfileDeployFlags(premium, false, true, false, ""), "hidden on premium tier should succeed")
	require.ErrorContains(t, validateProfileDeployFlags(premium, true, false, false, ""), "only supported for .mobileconfig", "self service for non-apple profile should fail")
	require.ErrorContains(t, validateProfileDeployFlags(premium, true, true, true, "Couldn't edit. "), "Couldn't edit. hidden requires self_service to be false", "self service and hidden both true should fail")
}

func TestMDMBatchSetProfilesDryRunCertificateAuthorityNames(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.ExpandEmbeddedSecretsAndUpdatedAtFunc = func(ctx context.Context, document string) (string, *time.Time, error) {
		return document, nil, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.VerifyAppleConfigProfileScopesDoNotConflictFunc = func(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
		return nil
	}

	// fleetctl's endpoint, whose dry run leaves the CA names to fleetctl, and the public endpoint.
	fleetctlEndpoint := func(dryRun bool, contents []byte) (fleet.Errorer, error) {
		return batchSetMDMProfilesEndpoint(ctx, &batchSetMDMProfilesRequest{
			DryRun: dryRun, Profiles: backwardsCompatProfilesParam{{Name: "SCEP", Contents: contents}},
		}, svc)
	}
	publicEndpoint := func(dryRun bool, contents []byte) (fleet.Errorer, error) {
		return batchModifyMDMConfigProfilesEndpoint(ctx, &batchModifyMDMConfigProfilesRequest{
			DryRun: dryRun, ConfigurationProfiles: []fleet.BatchModifyMDMConfigProfilePayload{{Name: "SCEP", Profile: contents}},
		}, svc)
	}
	const notExist = "Fleet variable $FLEET_VAR_CUSTOM_SCEP_CHALLENGE_NEW_SCEP does not exist."

	testCases := []struct {
		name        string
		endpoint    func(dryRun bool, contents []byte) (fleet.Errorer, error)
		dryRun      bool
		challengeCA string
		urlCA       string
		wantErr     string
	}{
		{name: "fleetctl dry run accepts an unsaved CA", endpoint: fleetctlEndpoint, dryRun: true, challengeCA: "NEW_SCEP", urlCA: "NEW_SCEP"},
		{
			name: "fleetctl dry run still checks the variables name the same CA", endpoint: fleetctlEndpoint, dryRun: true,
			challengeCA: "NEW_SCEP", urlCA: "OTHER_SCEP", wantErr: "Missing $FLEET_VAR_CUSTOM_SCEP_PROXY_URL_NEW_SCEP in the profile",
		},
		{name: "fleetctl real run rejects an unsaved CA", endpoint: fleetctlEndpoint, challengeCA: "NEW_SCEP", urlCA: "NEW_SCEP", wantErr: notExist},
		{name: "public dry run rejects an unsaved CA", endpoint: publicEndpoint, dryRun: true, challengeCA: "NEW_SCEP", urlCA: "NEW_SCEP", wantErr: notExist},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			contents := fmt.Sprintf(customSCEPMobileconfig, tc.challengeCA, tc.urlCA, "SCEP", "com.example.scep", uuid.New().String())
			resp, err := tc.endpoint(tc.dryRun, []byte(contents))
			require.NoError(t, err)
			if tc.wantErr != "" {
				require.ErrorContains(t, resp.Error(), tc.wantErr)
			} else {
				require.NoError(t, resp.Error())
			}
		})
	}
}
