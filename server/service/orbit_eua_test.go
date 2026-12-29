package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	hostidentity_types "github.com/fleetdm/fleet/v4/ee/pkg/hostidentity/types"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mock"
	mysql_errors "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/require"
)

// euaTestingKey replaces "TESTING KEY" with "PRIVATE KEY" to prevent secret
// scanners from flagging test keys embedded in source files.
func euaTestingKey(s string) string { return strings.ReplaceAll(s, "TESTING KEY", "PRIVATE KEY") }

// testWSTEPCert and testWSTEPKey are the same certs used in wstep_test.go.
var (
	testWSTEPCert = []byte(`-----BEGIN CERTIFICATE-----
MIIDGzCCAgOgAwIBAgIBATANBgkqhkiG9w0BAQsFADAvMQkwBwYD
VQQGEwAxEDAOBgNVBAoTB3NjZXAtY2ExEDAOBgNVBAsTB1NDRVAg
Q0EwHhcNMjIxMjIyMTM0NDMzWhcNMzIxMjIyMTM0NDMzWjAvMQkw
BwYDVQQGEwAxEDAOBgNVBAoTB3NjZXAtY2ExEDAOBgNVBAsTB1ND
RVAgQ0EwggEiMA0GCSqGSIb3DQEBAQUAA4IBDwAwggEKAoIBAQDV
u9YVfl7gu0UgUkOJoES/XrN0WZdIjgvS2upKfvP4LSJOq1Mnp3bH
wWOA2NkHem/kjOVeotOk1aEYIzxbic6VlvNOz9huOhbJyoV4TO5v
tp/GFFcJ4IXh+f1Q4vm/NeH/XxEWn9S20B9OkSMOUievYsAu6iSi
oWaa74q1mnfpzM29p3dNM82mCKutYdkW0EusixU/CQxcVhdcxC+R
RyM4jzBFIipa7H20UtqdkZ03/9BoowJb/h/r4X7TN4tKg2vcwpZK
uJo7VcTBNPxhBowzg3JUmzjCnxPbuU/Ow5kPGOLJtbf4766ToNTM
/J63i3UPshKUBqAE8mIZO3qb7s25AgMBAAGjQjBAMA4GA1UdDwEB
/wQEAwIBBjAPBgNVHRMBAf8EBTADAQH/MB0GA1UdDgQWBBTxPEY4
WvsLCt+HDQfnEPOKrHu0gTANBgkqhkiG9w0BAQsFAAOCAQEAGNf5
R60vRxIfvSOUyV3X7lUk+fVvi1CKC43DsP5OsQ6g5YVGcVXN40U4
2o7JUeb9K1jvqnzWB/3k+lSCkEb0a5KabjZE5Vpdt9xctmgrfNnQ
PBCfDdyb0Upjm61CJeB2SW9+ibT2L+OtL/nZjjlugL7ir9ramQBh
0IY6oB9Yc3TyZyPjnXwbi0jv5cildzIYaYPvPkPPTjezOUqUDgUH
JtdWRBQeJ/6WxAAm9il0KVXOsRPgAsdiDJTF6FdW4lsY8V/R6y0H
hTN1ZSyqklKAuvEZZznfmJsrNYRII2Fv2zOk0Uv/+E+EKTOHbgcC
PQAARDBzDlWvlMGWcbdrdypdeA==
-----END CERTIFICATE-----
`)

	testWSTEPKey = []byte(euaTestingKey(`-----BEGIN RSA TESTING KEY-----
MIIEowIBAAKCAQEA1bvWFX5e4LtFIFJDiaBEv16zdFmXSI4L0trqSn7z+C0iTqtT
J6d2x8FjgNjZB3pv5IzlXqLTpNWhGCM8W4nOlZbzTs/YbjoWycqFeEzub7afxhRX
CeCF4fn9UOL5vzXh/18RFp/UttAfTpEjDlInr2LALuokoqFmmu+KtZp36czNvad3
TTPNpgirrWHZFtBLrIsVPwkMXFYXXMQvkUcjOI8wRSIqWux9tFLanZGdN//QaKMC
W/4f6+F+0zeLSoNr3MKWSriaO1XEwTT8YQaMM4NyVJs4wp8T27lPzsOZDxjiybW3
+O+uk6DUzPyet4t1D7ISlAagBPJiGTt6m+7NuQIDAQABAoIBAE6LXL1BV3SW3Wxn
TtKAx0Lcdm5HjkTnjojKUldWGCoXzAfFBiYIcKov83UiO394Cy6eaJxCkix9JVpN
eJzbI8PtWTSZRRwc1MsLVclD3EvJfSW5y9KhZBILYIAdKVKPZqIGOa1qxyz3hsnE
pHFa16KoU5/qA9SQI7jEVuEuBusv4D/dRlEWvva7QOhnLrBPrSnTSZ5LxCFKRviS
XrEQ9AuRJeXCKx4WzXd4IZPpgldYHMJSSGMr0TeVcURbsfveI2IWvOLag0ofTHhx
tolBT2sKzInItLTwt/irZEp5lV08mMGxHuxoCdzhxjFQP8eGOZzPW65c6/D9hEXd
DzWnjdECgYEA9QtTQosOTtAyU1i4Fm76ltT6nywHy23KAMhBaoKgTMccNtjaOCg/
5FCCRD+qoo7TF4jdliP2NrMIbAIhr4jEfHSMKaD/rae1xqInseDCrGi9gzvm8UxG
84VG30Id8s70ZQWZjR/PFFDeNZjNhlk8COO0XoLaqJSZr+A30aSyeUsCgYEA30ok
3EvO1+/gjZv28J9vApdbiEwtO9xoteghElFzdtuEuzA+wL83w8xvKvdb4Rk5xigE
6mV69dBPj8zSyGp0lFTYLFvry5N4S8L6QPzt2nk+Lc3cDKSA5CkAkQ5Dmt5JwhxF
qIPDNZGXmoldIWJ0p/ZSu98/1yXBMQ9gCje/losCgYBwuk4KLbheT27nYsgFIfbL
zpyg/vty/UXRiE53tjISQALdxHLXJMUHvnW++d8Au12m1QLDIDYTQdddALoIa42g
h2k3eWZFuAJqp4xFS1WjROfx6Gu8k8+MFcLd0CfA3K4XjzTtdDWqbe1bkLjz1jdF
C6OdWutGZF4zR53GJtMn8wKBgCfA95cRGB5x4rTTk797YzQ+5lj51wPVVf8s+NZe
EgSTSKpbCJEgejkt6IzpxT3qU9LnxRhGQQIKuF+Nw+lSqrbN9D7RjsWL19sFN7Di
VyaSd3OINyk5EImOkz9AHuEvukoI5o3+B38+EJO+6QnMkaBlxo0UTjVrz12As0Se
cEnJAoGBAOUXjez9oUSzLzqG/WJFrIfHyjDA1vBS1j39XuhDuJGqMdNLlCE8Yr7h
d3gpZeuV3ZC33QAuwAXfRBNnKIDtDGpcrozM1NndcBVDs9GYvobaTiUaODGjsH44
oHwpyQbv9Qs+3bjPOQ7DkwekT+w1cptEKudBCC3WQKui1P0NNL0R
-----END RSA TESTING KEY-----
`))
)

// newTestServiceWithWSTEP returns a Service with a real wstepCertManager built
// from the inline test cert/key, backed by a mock datastore.
func newTestServiceWithWSTEP(t *testing.T, ds *mock.Store) *Service {
	t.Helper()
	certManager, err := microsoft_mdm.NewCertManager(nil, testWSTEPCert, testWSTEPKey)
	require.NoError(t, err)

	return &Service{
		ds:               ds,
		wstepCertManager: certManager,
		logger:           slog.New(slog.DiscardHandler),
	}
}

func TestProcessWindowsEUAToken(t *testing.T) {
	const (
		testUPN      = "user@example.com"
		testDeviceID = "device-abc-123"
		testHostUUID = "host-uuid-xyz"
		testAcctUUID = "acct-uuid-456"
	)

	// Helper to generate a valid token for test cases.
	makeToken := func(t *testing.T, svc *Service, upn, deviceID string) string {
		t.Helper()
		tok, err := svc.wstepCertManager.NewEUAToken(upn, deviceID)
		require.NoError(t, err)
		return tok
	}

	t.Run("valid token, new enrollment, account not yet in db", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)
		token := makeToken(t, svc, testUPN, testDeviceID)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			require.Equal(t, testDeviceID, mdmDeviceID)
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, HostUUID: ""}, nil
		}
		// First call returns not-found; second call (after insert) returns the account.
		getByEmailCalls := 0
		ds.GetMDMIdPAccountByEmailFunc = func(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
			require.Equal(t, testUPN, email)
			getByEmailCalls++
			if getByEmailCalls == 1 {
				return nil, mysql_errors.NotFound("MDMIdPAccount")
			}
			return &fleet.MDMIdPAccount{UUID: testAcctUUID, Email: testUPN, Username: testUPN}, nil
		}
		ds.InsertMDMIdPAccountFunc = func(ctx context.Context, account *fleet.MDMIdPAccount) error {
			require.Equal(t, testUPN, account.Email)
			return nil
		}

		upn, deviceID, idpAcctUUID, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, token)
		require.NoError(t, err)
		require.Equal(t, testUPN, upn)
		require.Equal(t, testDeviceID, deviceID)
		require.Equal(t, testAcctUUID, idpAcctUUID, "must return idp account uuid so caller can associate after EnrollOrbit creates the host row")
		require.False(t, ds.AssociateHostMDMIdPAccountFuncInvoked, "association is deferred until after EnrollOrbit (issue #45066)")
	})

	t.Run("valid token, account already exists in db", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)
		token := makeToken(t, svc, testUPN, testDeviceID)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, HostUUID: ""}, nil
		}
		// Account exists — Insert should NOT be called.
		ds.GetMDMIdPAccountByEmailFunc = func(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{UUID: testAcctUUID, Email: testUPN, Username: "existing-username", Fullname: "Existing Name"}, nil
		}

		_, _, idpAcctUUID, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, token)
		require.NoError(t, err)
		require.False(t, ds.InsertMDMIdPAccountFuncInvoked, "should not insert when account already exists")
		require.Equal(t, testAcctUUID, idpAcctUUID)
	})

	t.Run("valid token, enrollment already has host_uuid — still returns idp account uuid", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)
		token := makeToken(t, svc, testUPN, testDeviceID)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			// HostUUID already set — device was previously enrolled.
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, HostUUID: "existing-host-uuid"}, nil
		}
		// Account already exists — re-enrollment after host deletion may
		// have left the enrollment row populated but the mapping missing.
		ds.GetMDMIdPAccountByEmailFunc = func(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{UUID: testAcctUUID, Email: testUPN, Username: testUPN}, nil
		}

		upn, deviceID, idpAcctUUID, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, token)
		require.NoError(t, err)
		require.Equal(t, testUPN, upn)
		require.Equal(t, testDeviceID, deviceID)
		require.Equal(t, testAcctUUID, idpAcctUUID)
		require.True(t, ds.GetMDMIdPAccountByEmailFuncInvoked, "should still fetch idp account even when enrollment has host_uuid")
	})

	t.Run("a datastore failure returns a generic OrbitError without the underlying detail", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)
		token := makeToken(t, svc, testUPN, testDeviceID)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return nil, fmt.Errorf("idp_accounts read failed: %w", context.DeadlineExceeded)
		}

		_, _, _, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, token)
		require.Error(t, err)
		// same OrbitError shape as every other EnrollOrbit failure, with a generic
		// message; the underlying error stays on the log line, not in the response
		var orbitErr fleet.OrbitError
		require.ErrorAs(t, err, &orbitErr)
		require.Equal(t, "getting windows mdm enrollment for EUA token", orbitErr.Message)
		require.NotContains(t, orbitErr.Message, "idp_accounts")
		require.NotEqual(t, "END_USER_AUTH_REQUIRED", orbitErr.Message)
	})

	t.Run("invalid token falls back to END_USER_AUTH_REQUIRED", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)

		_, _, _, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, "this.is.not.a.valid.token")
		require.Error(t, err)
		var orbitErr *fleet.OrbitError
		require.ErrorAs(t, err, &orbitErr)
		require.Equal(t, "END_USER_AUTH_REQUIRED", orbitErr.Message)
		require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
	})

	t.Run("nil wstepCertManager falls back to END_USER_AUTH_REQUIRED without panic", func(t *testing.T) {
		ds := new(mock.Store)
		svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler)}

		_, _, _, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, "any.token.value")
		require.Error(t, err)
		var orbitErr *fleet.OrbitError
		require.ErrorAs(t, err, &orbitErr)
		require.Equal(t, "END_USER_AUTH_REQUIRED", orbitErr.Message)
		require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
	})

	t.Run("device not found falls back to END_USER_AUTH_REQUIRED", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)
		token := makeToken(t, svc, testUPN, testDeviceID)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return nil, mysql_errors.NotFound("MDMWindowsEnrolledDevice")
		}

		_, _, _, err := svc.processWindowsEUAToken(context.Background(), testHostUUID, token)
		require.Error(t, err)
		var orbitErr *fleet.OrbitError
		require.ErrorAs(t, err, &orbitErr)
		require.Equal(t, "END_USER_AUTH_REQUIRED", orbitErr.Message)
	})
}

func TestGenerateWindowsEUAToken(t *testing.T) {
	const (
		testUPN      = "user@example.com"
		testDeviceID = "device-abc-123"
	)

	t.Run("returns token for device with valid UPN", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMEnrollUserID: testUPN}, nil
		}

		token := svc.generateWindowsEUAToken(context.Background(), testDeviceID)
		require.NotEmpty(t, token)

		// Token should be valid and contain expected claims.
		claims, err := svc.wstepCertManager.GetEUATokenClaims(token)
		require.NoError(t, err)
		require.Equal(t, testUPN, claims.UPN)
		require.Equal(t, testDeviceID, claims.DeviceID)
	})

	t.Run("returns empty string when device has no UPN", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMEnrollUserID: ""}, nil
		}

		require.Empty(t, svc.generateWindowsEUAToken(context.Background(), testDeviceID))
	})

	t.Run("returns empty string when device not found", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return nil, mysql_errors.NotFound("MDMWindowsEnrolledDevice")
		}

		require.Empty(t, svc.generateWindowsEUAToken(context.Background(), testDeviceID))
	})

	t.Run("returns empty string when datastore returns error", func(t *testing.T) {
		ds := new(mock.Store)
		svc := newTestServiceWithWSTEP(t, ds)

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return nil, sql.ErrConnDone
		}

		require.Empty(t, svc.generateWindowsEUAToken(context.Background(), testDeviceID))
	})

	t.Run("returns empty string when wstepCertManager is nil", func(t *testing.T) {
		ds := new(mock.Store)
		svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler)}

		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return &fleet.MDMWindowsEnrolledDevice{MDMDeviceID: testDeviceID, MDMEnrollUserID: testUPN}, nil
		}

		require.Empty(t, svc.generateWindowsEUAToken(context.Background(), testDeviceID))
		require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked, "should not query db when cert manager is nil")
	})
}

// enrollOrbitStore wraps mock.Store to make EnrollOrbit mockable
type enrollOrbitStore struct {
	*mock.Store
	enrollOrbitFunc    func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error)
	enrollOrbitInvoked bool
}

func (s *enrollOrbitStore) EnrollOrbit(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
	s.enrollOrbitInvoked = true
	return s.enrollOrbitFunc(ctx, opts...)
}

// TestEnrollOrbitWindowsEUATokenLink covers the EUA token branch of EnrollOrbit: the still-unlinked user-driven Windows MDM enrollment
// whose fleetd install command carried the token gets linked (and the Windows enrollment default fleet applied) before the enroll
// response returns. No failure on that path fails the enrollment.
func TestEnrollOrbitWindowsEUATokenLink(t *testing.T) {
	const (
		testSerial = "SER-123"
		deviceID   = "device-1"
	)
	defaultTeamID := uint(7)

	hostInfo := fleet.OrbitHostInfo{
		HardwareUUID:   "hw-uuid-1",
		HardwareSerial: testSerial,
		Hostname:       "DESKTOP-1",
		Platform:       "windows",
	}

	// Signs with the key the service under test validates with.
	certPEM, err := os.ReadFile("testdata/server.pem")
	require.NoError(t, err)
	keyPEM, err := os.ReadFile("testdata/server.key")
	require.NoError(t, err)
	signer, err := microsoft_mdm.NewCertManager(nil, certPEM, keyPEM)
	require.NoError(t, err)
	token, err := signer.NewEUAToken("user@example.com", deviceID)
	require.NoError(t, err)

	newSvc := func(t *testing.T, withWSTEP bool, configure ...func(*config.FleetConfig)) (fleet.Service, *enrollOrbitStore, *TestServerOpts) {
		inner := new(mock.Store)
		ds := &enrollOrbitStore{
			Store: inner,
			enrollOrbitFunc: func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
				return &fleet.Host{ID: 42, UUID: "host-uuid-1", Platform: "windows"}, nil
			},
		}
		cfg := config.TestConfig()
		if withWSTEP {
			cfg.MDM.WindowsWSTEPIdentityCert = "testdata/server.pem"
			cfg.MDM.WindowsWSTEPIdentityKey = "testdata/server.key"
		}
		for _, c := range configure {
			c(&cfg)
		}
		serverOpts := &TestServerOpts{}
		svc, _ := newTestServiceWithConfig(t, ds, cfg, nil, nil, serverOpts)
		inner.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return &fleet.EnrollSecret{Secret: secret}, nil
		}
		inner.GetHostIdentityCertByNameFunc = func(ctx context.Context, name string) (*hostidentity_types.HostIdentityCertificate, error) {
			return nil, newNotFoundError()
		}
		inner.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			cfg := &fleet.AppConfig{}
			cfg.MDM.WindowsEnabledAndConfigured = true
			return cfg, nil
		}
		inner.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error { return nil }
		inner.ClearEndUserAfterWindowsResetFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (bool, error) {
			return false, nil
		}
		// The link is the moment an Entra enrollment first has a host, so it is also when its deferred mdm_enrolled activity gets
		// recorded.
		inner.ListHostsLiteByUUIDsFunc = func(ctx context.Context, _ fleet.TeamFilter, uuids []string) ([]*fleet.Host, error) {
			require.Equal(t, []string{"host-uuid-1"}, uuids)
			return []*fleet.Host{{ID: 42, UUID: "host-uuid-1", HardwareSerial: testSerial, Hostname: "DESKTOP-1"}}, nil
		}
		inner.MDMWindowsClaimEnrolledActivityFunc = func(ctx context.Context, mdmHardwareID string, claimedAt time.Time) (bool, error) {
			return true, nil
		}
		inner.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, newNotFoundError()
		}
		// No incumbent holds the host by default; the conflict subtest overrides this.
		inner.MDMWindowsConflictingEnrollmentHardwareIDFunc = func(ctx context.Context, hostUUID, mdmHardwareID string) (bool, string, error) {
			return false, "", nil
		}
		return svc, ds, serverOpts
	}

	// expectLink sets up a successful link of the enrollment for deviceID with the given host_uuid.
	expectLink := func(t *testing.T, ds *enrollOrbitStore, enrollmentHostUUID string) *fleet.MDMWindowsEnrolledDevice {
		device := &fleet.MDMWindowsEnrolledDevice{
			ID:              1,
			MDMDeviceID:     deviceID,
			MDMHardwareID:   "hardware-1",
			MDMEnrollUserID: "user@example.com", // valid UPN: user-driven enrollment
			HostUUID:        enrollmentHostUUID,
			CreatedAt:       time.Now().UTC().Add(-2 * time.Minute),
		}
		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, id string) (*fleet.MDMWindowsEnrolledDevice, error) {
			require.Equal(t, deviceID, id)
			return device, nil
		}
		ds.MDMWindowsClearDeletedHostTeamFunc = func(ctx context.Context, mdmDeviceID string) error { return nil }
		ds.UpdateMDMWindowsEnrollmentsHostUUIDFunc = func(ctx context.Context, _ uint, hostUUID string, id string) (bool, error) {
			require.Equal(t, "host-uuid-1", hostUUID)
			require.Equal(t, deviceID, id)
			return true, nil
		}
		ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
			return &defaultTeamID, "Workstations", nil
		}
		ds.HostLiteByIDFunc = func(ctx context.Context, id uint) (*fleet.HostLite, error) {
			return &fleet.HostLite{ID: id, CreatedAt: time.Now().UTC()}, nil
		}
		ds.AddHostsToTeamFunc = func(ctx context.Context, params *fleet.AddHostsToTeamParams) error {
			require.Equal(t, []uint{42}, params.HostIDs)
			require.Equal(t, defaultTeamID, *params.TeamID)
			return nil
		}
		ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string) (fleet.MDMProfilesUpdates, error) {
			return fleet.MDMProfilesUpdates{}, nil
		}
		ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, hostID uint, mappings []*fleet.HostDeviceMapping, source string) error {
			return nil
		}
		ds.ScimUserByUserNameOrEmailFunc = func(ctx context.Context, name string, email string) (*fleet.ScimUser, error) {
			return nil, newNotFoundError()
		}
		ds.DeleteHostSCIMUserMappingFunc = func(ctx context.Context, hostID uint) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFunc = func(ctx context.Context, enrollmentID uint) error {
			require.EqualValues(t, 1, enrollmentID)
			return nil
		}
		return device
	}

	// agentEnrolledBefore makes the enrolling host one that orbit or osquery had already enrolled as.
	agentEnrolledBefore := func(ds *enrollOrbitStore) {
		ds.enrollOrbitFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
			var cfg fleet.DatastoreEnrollOrbitConfig
			for _, opt := range opts {
				opt(&cfg)
			}
			*cfg.AgentEnrolledBefore = true
			return &fleet.Host{ID: 42, UUID: "host-uuid-1", Platform: "windows"}, nil
		}
	}

	t.Run("unlinked enrollment named by the token: linked and default fleet assigned before returning", func(t *testing.T) {
		svc, ds, serverOpts := newSvc(t, true)
		expectLink(t, ds, "")
		var enrolledActivity *fleet.ActivityTypeMDMEnrolled
		serverOpts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
			if a, ok := act.(*fleet.ActivityTypeMDMEnrolled); ok {
				enrolledActivity = a
			}
			return nil
		}

		nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.True(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		require.True(t, ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFuncInvoked, "orbit enrolling proves fleetd runs on the device")
		require.True(t, ds.AddHostsToTeamFuncInvoked, "default fleet must be assigned before EnrollOrbit returns")

		// The enrollment had no host when it was created, so this is where its mdm_enrolled activity is recorded, now carrying the
		// host id and serial the Entra enrollment could not know.
		require.True(t, ds.MDMWindowsClaimEnrolledActivityFuncInvoked)
		require.NotNil(t, enrolledActivity, "expected the deferred mdm_enrolled activity")
		require.Equal(t, uint(42), enrolledActivity.HostID)
		require.NotNil(t, enrolledActivity.HostSerial)
		require.Equal(t, testSerial, *enrolledActivity.HostSerial)
		require.Equal(t, fleet.MDMPlatformMicrosoft, enrolledActivity.MDMPlatform)
	})

	t.Run("enrollment already on this host's UUID in another case: linked", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true)
		expectLink(t, ds, "HOST-UUID-1")
		agentEnrolledBefore(ds) // a re-enrollment of the same host

		_, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.True(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
	})

	expiredToken := func(t *testing.T) string {
		claims := jwt.MapClaims{"upn": "user@example.com", "device_id": deviceID, "sub": "EUAToken",
			"exp": time.Now().Add(-time.Minute).Unix(), "iat": time.Now().Add(-61 * time.Minute).Unix()}
		key, err := jwt.ParseRSAPrivateKeyFromPEM(keyPEM)
		require.NoError(t, err)
		signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		require.NoError(t, err)
		return signed
	}
	otherSigner := newTestServiceWithWSTEP(t, new(mock.Store)).wstepCertManager
	otherKeyToken, err := otherSigner.NewEUAToken("user@example.com", deviceID)
	require.NoError(t, err)

	// fleetd keeps the token it was installed with and sends it on every enrollment, so an expired token or one from another server
	// is routine.
	for _, tc := range []struct {
		name      string
		token     string
		withWSTEP bool
	}{
		{"no token", "", true},
		{"expired token", expiredToken(t), true},
		{"token signed by another key", otherKeyToken, true},
		{"malformed token", "not-a-jwt", true},
		{"no WSTEP identity to validate with", token, false},
	} {
		t.Run(tc.name+": enrollment succeeds without linking", func(t *testing.T) {
			svc, ds, _ := newSvc(t, tc.withWSTEP)
			expectLink(t, ds, "")

			nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", tc.token)
			require.NoError(t, err)
			require.NotEmpty(t, nodeKey)
			require.True(t, ds.enrollOrbitInvoked)
			require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
			require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		})
	}

	t.Run("windows mdm not configured: no link attempted", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}

		nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
	})

	t.Run("non-Windows host with a token: no link attempted", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true)
		expectLink(t, ds, "")
		ds.enrollOrbitFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
			return &fleet.Host{ID: 42, UUID: "host-uuid-1", Platform: "ubuntu"}, nil
		}

		nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
		require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
	})

	for _, tc := range []struct {
		name      string
		lookupErr error
	}{
		{"enrollment gone", newNotFoundError()},
		{"lookup error", errors.New("db unavailable")},
	} {
		t.Run(tc.name+": enrollment succeeds without linking", func(t *testing.T) {
			svc, ds, _ := newSvc(t, true)
			ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, id string) (*fleet.MDMWindowsEnrolledDevice, error) {
				return nil, tc.lookupErr
			}

			nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
			require.NoError(t, err)
			require.NotEmpty(t, nodeKey)
			require.True(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
			require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		})
	}

	t.Run("enrollment linked to another host: not moved", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true)
		expectLink(t, ds, "other-host-uuid")

		_, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.True(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
		require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		require.False(t, ds.AddHostsToTeamFuncInvoked)
	})

	t.Run("unlinked enrollment and a host an agent already enrolled as: not linked", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true)
		expectLink(t, ds, "")
		agentEnrolledBefore(ds)

		nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.True(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
		require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
	})

	for _, tc := range []struct {
		name       string
		reported   string
		hostSerial string
		wantLinked bool
	}{
		{"device reported another serial over MDM: not linked", "SER-OTHER", testSerial, false},
		{"device reported the same serial in another case: linked", strings.ToLower(testSerial), testSerial, true},
		{"host reports a placeholder serial: not linked", "SER-REAL", "Default string", false},
		{"host reports no serial: not linked", "SER-REAL", "", false},
		{"device reported no serial over MDM and the host reports a placeholder: linked", "", "Default string", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, ds, _ := newSvc(t, true)
			device := expectLink(t, ds, "")
			device.HardwareSerial = &tc.reported

			enrolling := hostInfo
			enrolling.HardwareSerial = tc.hostSerial
			_, err := svc.EnrollOrbit(t.Context(), enrolling, "secret", token)
			require.NoError(t, err)
			require.Equal(t, tc.wantLinked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		})
	}

	t.Run("one-time enroll secrets on: a shared secret with the token doesn't link", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true, func(c *config.FleetConfig) { c.MDM.WindowsOneTimeEnrollSecrets = true })
		expectLink(t, ds, "")
		ds.GetHostOneTimeEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.HostOneTimeEnrollSecret, error) {
			return nil, newNotFoundError()
		}

		nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
		require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
	})

	for _, tc := range []struct {
		name       string
		enrollUser string
		wantLinked bool
	}{
		{"newest enrollment with the token's device ID belongs to another user: not linked", "someone-else@example.com", false},
		{"enrollment's user is the token's in another case: linked", "User@Example.COM", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, ds, _ := newSvc(t, true)
			device := expectLink(t, ds, "")
			device.MDMEnrollUserID = tc.enrollUser

			_, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
			require.NoError(t, err)
			require.True(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
			require.Equal(t, tc.wantLinked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		})
	}

	enrollmentSecret := &fleet.HostOneTimeEnrollSecret{ID: 9, Platform: "windows", MDMWindowsEnrollmentID: new(uint(1))}
	for _, tc := range []struct {
		name                string
		idpStored           bool
		agentEnrolledBefore bool
		oneTimeSecrets      bool
		oneTimeSecret       *fleet.HostOneTimeEnrollSecret
		enrollUser          string
		withoutPlatform     bool
		wantEndUser         string
		wantLinked          bool
	}{
		{name: "an IdP account already stored: linked from the token", idpStored: true, wantLinked: true},
		{name: "the token signing in the end user of a new host: linked", wantEndUser: "user@example.com", wantLinked: true},
		{
			name: "the token signing in the end user of a host an agent already enrolled as: not linked", agentEnrolledBefore: true,
			wantEndUser: "user@example.com",
		},
		{name: "one-time enroll secrets on, a shared secret and the token: end user not signed in", oneTimeSecrets: true},
		{
			name: "one-time enroll secrets on and the enrollment's secret: end user of the enrollment signed in and linked", oneTimeSecrets: true,
			oneTimeSecret: enrollmentSecret, enrollUser: "enrollee@example.com", wantEndUser: "enrollee@example.com", wantLinked: true,
		},
		{
			name: "one-time enroll secrets on and the secret of an enrollment without a user: end user not signed in", oneTimeSecrets: true,
			oneTimeSecret: enrollmentSecret, enrollUser: "",
		},
		{
			// The captured platform is only compared when the host reports one, so the secret alone doesn't make the host Windows.
			name:           "one-time enroll secrets on and the enrollment's secret from a host reporting no platform: end user not signed in",
			oneTimeSecrets: true, oneTimeSecret: enrollmentSecret, enrollUser: "enrollee@example.com", withoutPlatform: true,
		},
	} {
		t.Run("end user authentication required with "+tc.name, func(t *testing.T) {
			svc, ds, _ := newSvc(t, true, func(c *config.FleetConfig) {
				c.MDM.WindowsOneTimeEnrollSecrets = tc.oneTimeSecrets
				c.MDM.AllowOrbitEndUserAuthBypass = false
			})
			device := expectLink(t, ds, "")
			if tc.oneTimeSecret != nil {
				device.MDMEnrollUserID = tc.enrollUser
				ds.MDMWindowsGetEnrolledDeviceByIDFunc = func(ctx context.Context, id uint) (*fleet.MDMWindowsEnrolledDevice, error) {
					require.EqualValues(t, 1, id)
					return device, nil
				}
			}
			ds.HostPreviouslyOrbitEnrolledFunc = func(ctx context.Context, hostInfo fleet.OrbitHostInfo, isMDMEnabled bool) (bool, error) {
				return false, nil
			}
			if tc.agentEnrolledBefore {
				agentEnrolledBefore(ds)
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.MDM.WindowsEnabledAndConfigured = true
				cfg.MDM.MacOSSetup.EnableEndUserAuthentication = true
				return cfg, nil
			}
			// With the account stored by the setup experience sign-in, the end user authentication branch does not read the
			// token.
			ds.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
				if tc.idpStored {
					return &fleet.MDMIdPAccount{UUID: "idp-account-1", Email: "user@example.com"}, nil
				}
				return nil, nil
			}
			var endUser string
			ds.GetMDMIdPAccountByEmailFunc = func(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
				endUser = email
				return &fleet.MDMIdPAccount{UUID: "idp-account-1", Email: email}, nil
			}
			ds.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, acctUUID string) (string, error) {
				return acctUUID, nil
			}
			ds.GetHostOneTimeEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.HostOneTimeEnrollSecret, error) {
				if tc.oneTimeSecret != nil {
					return tc.oneTimeSecret, nil
				}
				return nil, newNotFoundError()
			}

			enrolling := hostInfo
			if tc.withoutPlatform {
				enrolling.Platform = ""
			}
			_, err := svc.EnrollOrbit(t.Context(), enrolling, "secret", token)
			if !tc.idpStored && tc.wantEndUser == "" {
				require.True(t, fleet.IsOrbitIDPAuthRequired(err), "got %v", err)
				require.False(t, ds.GetMDMIdPAccountByEmailFuncInvoked)
				require.False(t, ds.AssociateHostMDMIdPAccountFuncInvoked)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantEndUser, endUser)
			require.Equal(t, tc.wantLinked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		})
	}

	t.Run("host held by an enrollment from other hardware: refused", func(t *testing.T) {
		svc, ds, _ := newSvc(t, true)
		expectLink(t, ds, "")
		ds.MDMWindowsConflictingEnrollmentHardwareIDFunc = func(ctx context.Context, hostUUID, mdmHardwareID string) (bool, string, error) {
			require.Equal(t, "host-uuid-1", hostUUID)
			require.Equal(t, "hardware-1", mdmHardwareID)
			return true, "incumbent-hardware-id", nil
		}

		nodeKey, err := svc.EnrollOrbit(t.Context(), hostInfo, "secret", token)
		require.NoError(t, err, "orbit enrollment itself must still succeed; only the link is refused")
		require.NotEmpty(t, nodeKey)
		require.False(t, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
		require.False(t, ds.AddHostsToTeamFuncInvoked, "a refused link must not carry the default fleet with it")
	})

	// A usable Autopilot device ID reaches the datastore normalized; anything else is dropped without failing the enrollment.
	const autopilotDeviceID = "efdb13f9-44d6-4f99-a93f-08833fccef82"
	for _, tc := range []struct {
		name     string
		platform string
		reported string
		want     string
	}{
		{"a braced GUID is normalized", "windows", "{EFDB13F9-44D6-4F99-A93F-08833FCCEF82}", autopilotDeviceID},
		{"not a GUID is dropped", "windows", "Default string", ""},
		{"a non-windows platform is dropped", "darwin", autopilotDeviceID, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, ds, _ := newSvc(t, true)
			// Without Windows MDM there is no link, so only the matching input is under test.
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }
			var received fleet.DatastoreEnrollOrbitConfig
			ds.enrollOrbitFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
				for _, opt := range opts {
					opt(&received)
				}
				return &fleet.Host{ID: 42, UUID: "host-uuid-1", Platform: tc.platform}, nil
			}

			reported := hostInfo
			reported.Platform, reported.AutopilotDeviceID = tc.platform, tc.reported
			_, err := svc.EnrollOrbit(t.Context(), reported, "secret", "")
			require.NoError(t, err)
			require.Equal(t, tc.want, received.HostInfo.AutopilotDeviceID)
		})
	}
}

func TestProcessLinuxEntraIDToken(t *testing.T) {
	const (
		tenantID = "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b"
		clientID = "d6f479f6-9b7c-459d-baa4-9146b15e93bb"
		deviceID = "c57f684e-4a62-4eb7-9429-a055431e44f4"
		upn      = "user@example.onmicrosoft.com"
		secret   = "proxy-secret"
		hostUUID = "5080d39e-d146-58c3-bd4f-1acaa9546c59"
		acctUUID = "acct-uuid-456"
	)
	signer := newTestEntraSigner(t)
	now := time.Now()
	nonce := entraEUANonce(secret, hostUUID)
	premium := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	newSvc := func(integration *fleet.ConditionalAccessMicrosoftIntegration) (*Service, *mock.Store) {
		ds := new(mock.Store)
		ds.ConditionalAccessMicrosoftGetFunc = func(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
			if integration == nil {
				return nil, mysql_errors.NotFound("ConditionalAccessMicrosoftIntegration")
			}
			return integration, nil
		}
		ds.GetMDMIdPAccountByEmailFunc = func(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{UUID: acctUUID, Email: email, Username: email}, nil
		}
		return &Service{
			ds:     ds,
			logger: slog.New(slog.DiscardHandler),
			clock:  clock.NewMockClock(),
			config: config.FleetConfig{MicrosoftCompliancePartner: config.MicrosoftCompliancePartnerConfig{ClientID: clientID}},
		}, ds
	}
	setUp := &fleet.ConditionalAccessMicrosoftIntegration{TenantID: tenantID, ProxyServerSecret: secret, SetupDone: true}
	validClaims := func() jwt.MapClaims {
		c := testEntraDeviceTokenClaims(tenantID, clientID, deviceID, upn, nonce, now)
		c["oid"] = "0b0c9d3e-6a3f-4f5e-9d2b-7c1a2b3c4d5e"
		return c
	}

	t.Run("valid token", func(t *testing.T) {
		svc, ds := newSvc(setUp)
		svc.clock = clock.NewMockClock(now)
		got, err := svc.processLinuxEntraIDToken(premium, hostUUID, signer.sign(t, validClaims()))
		require.NoError(t, err)
		require.Equal(t, acctUUID, got)
		require.False(t, ds.AssociateHostMDMIdPAccountFuncInvoked, "association is deferred until after EnrollOrbit")
	})

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		mutate func(c jwt.MapClaims)
		token  func(c jwt.MapClaims) string
	}{
		"conditional access nonce": {mutate: func(c jwt.MapClaims) { c["nonce"] = entraDeviceNonce(secret, hostUUID) }},
		"nonce for another host": {mutate: func(c jwt.MapClaims) {
			c["nonce"] = entraEUANonce(secret, "11111111-2222-3333-4444-555555555555")
		}},
		"wrong tenant":             {mutate: func(c jwt.MapClaims) { c["tid"] = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d" }},
		"wrong audience":           {mutate: func(c jwt.MapClaims) { c["aud"] = "00000003-0000-0000-c000-000000000000" }},
		"older than an hour":       {mutate: func(c jwt.MapClaims) { c["iat"] = now.Add(-2 * time.Hour).Unix() }},
		"no deviceid":              {mutate: func(c jwt.MapClaims) { delete(c, "deviceid") }},
		"empty preferred_username": {mutate: func(c jwt.MapClaims) { c["preferred_username"] = "" }},
		"not a UPN":                {mutate: func(c jwt.MapClaims) { c["preferred_username"] = "someone" }},
		"signed by another key": {token: func(c jwt.MapClaims) string {
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
			tok.Header["kid"] = signer.kid
			s, err := tok.SignedString(otherKey)
			require.NoError(t, err)
			return s
		}},
		"not a JWT": {token: func(jwt.MapClaims) string { return "not-a-token" }},
		"oversized": {token: func(jwt.MapClaims) string { return strings.Repeat("a", entraEUATokenMaxSize+1) }},
	} {
		t.Run(name, func(t *testing.T) {
			svc, ds := newSvc(setUp)
			svc.clock = clock.NewMockClock(now)
			c := validClaims()
			if tc.mutate != nil {
				tc.mutate(c)
			}
			token := signer.sign(t, c)
			if tc.token != nil {
				token = tc.token(c)
			}
			_, err := svc.processLinuxEntraIDToken(premium, hostUUID, token)
			require.True(t, fleet.IsOrbitIDPAuthRequired(err), "got %v", err)
			// The request comes back so fleetd can try again before it opens the browser.
			orbitErr, ok := errors.AsType[*fleet.OrbitError](err)
			require.True(t, ok)
			require.Equal(t, &fleet.OrbitEntraDeviceTokenRequest{TenantID: tenantID, ClientID: clientID, Nonce: nonce}, orbitErr.EntraTokenRequest)
			require.False(t, ds.GetMDMIdPAccountByEmailFuncInvoked)
			require.False(t, ds.InsertMDMIdPAccountFuncInvoked)
		})
	}

	t.Run("malformed tokens don't reach the signing keys", func(t *testing.T) {
		for _, token := range []string{
			"", "a.b", "a.b.c",
			strings.Repeat("a", entraEUATokenMaxSize+1),
			base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","kid":"k"}`)) + ".e30.sig",
			base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`)) + ".e30.sig",
			base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"k"}`)) + ".e30.",
		} {
			require.False(t, entraTokenLooksValid(token), token)
		}
		require.True(t, entraTokenLooksValid(signer.sign(t, validClaims())))
	})

	for name, tc := range map[string]struct {
		ctx         context.Context
		integration *fleet.ConditionalAccessMicrosoftIntegration
		clientID    string
	}{
		"integration missing":      {ctx: premium, clientID: clientID},
		"integration not set up":   {ctx: premium, clientID: clientID, integration: &fleet.ConditionalAccessMicrosoftIntegration{TenantID: tenantID, ProxyServerSecret: secret}},
		"Fleet Free":               {ctx: license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierFree}), clientID: clientID, integration: setUp},
		"client ID not configured": {ctx: premium, integration: setUp},
	} {
		t.Run(name, func(t *testing.T) {
			svc, ds := newSvc(tc.integration)
			svc.clock = clock.NewMockClock(now)
			svc.config.MicrosoftCompliancePartner.ClientID = tc.clientID
			require.Nil(t, svc.entraEUATokenRequest(tc.ctx, "linux", hostUUID))
			_, err := svc.processLinuxEntraIDToken(tc.ctx, hostUUID, signer.sign(t, validClaims()))
			require.True(t, fleet.IsOrbitIDPAuthRequired(err), "got %v", err)
			orbitErr, ok := errors.AsType[*fleet.OrbitError](err)
			require.True(t, ok)
			require.Nil(t, orbitErr.EntraTokenRequest)
			require.False(t, ds.GetMDMIdPAccountByEmailFuncInvoked)
		})
	}

	t.Run("token request is for Linux hosts with a usable UUID", func(t *testing.T) {
		svc, _ := newSvc(setUp)
		require.Equal(t, &fleet.OrbitEntraDeviceTokenRequest{TenantID: tenantID, ClientID: clientID, Nonce: nonce},
			svc.entraEUATokenRequest(premium, "linux", hostUUID))
		require.Nil(t, svc.entraEUATokenRequest(premium, "windows", hostUUID))
		require.Nil(t, svc.entraEUATokenRequest(premium, "darwin", hostUUID))
		require.Nil(t, svc.entraEUATokenRequest(premium, "linux", ""))
		require.Nil(t, svc.entraEUATokenRequest(premium, "linux", "not a uuid|x"))
	})

	t.Run("a failed integration lookup leaves the token request out", func(t *testing.T) {
		svc, ds := newSvc(setUp)
		ds.ConditionalAccessMicrosoftGetFunc = func(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
			return nil, errors.New("decrypt proxy server secret")
		}
		require.Nil(t, svc.entraEUATokenRequest(premium, "linux", hostUUID))
	})
}

func TestOrbitIDPAuthRequiredErrorEncoding(t *testing.T) {
	encode := func(err error) (int, string) {
		rec := httptest.NewRecorder()
		encodeError(t.Context(), err, rec)
		return rec.Code, rec.Body.String()
	}

	// Without a token request the response must stay what fleetd has always received.
	code, body := encode(fleet.NewOrbitIDPAuthRequiredError())
	require.Equal(t, http.StatusUnauthorized, code)
	require.JSONEq(t, `{
  "message": "END_USER_AUTH_REQUIRED",
  "errors": [
    {
      "name": "base",
      "reason": "END_USER_AUTH_REQUIRED"
    }
  ]
}
`, body)

	authErr := fleet.NewOrbitIDPAuthRequiredError()
	authErr.EntraTokenRequest = &fleet.OrbitEntraDeviceTokenRequest{TenantID: "tenant", ClientID: "client", Nonce: "uuid.mac"}
	code, body = encode(authErr)
	require.Equal(t, http.StatusUnauthorized, code)
	require.JSONEq(t, `{
  "message": "END_USER_AUTH_REQUIRED",
  "errors": [
    {
      "name": "base",
      "reason": "END_USER_AUTH_REQUIRED"
    }
  ],
  "entra_token_request": {
    "tenant_id": "tenant",
    "client_id": "client",
    "nonce": "uuid.mac"
  }
}
`, body)
}
