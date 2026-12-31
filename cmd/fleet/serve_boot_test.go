package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/pkg/certificate"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	testing_utils "github.com/fleetdm/fleet/v4/server/platform/mysql/testing_utils"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func freeLocalAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

// fatalRecorder swaps the package-level initFatal var to collect calls instead
// of terminating the test binary, restoring the original on cleanup. This is
// safe because the boot test does not run in parallel.
type fatalRecorder struct{ calls []string }

func installFatalRecorder(t *testing.T) *fatalRecorder {
	r := &fatalRecorder{}
	orig := initFatal
	initFatal = func(err error, msg string) {
		r.calls = append(r.calls, msg+": "+err.Error())
	}
	t.Cleanup(func() { initFatal = orig })
	return r
}

func (r *fatalRecorder) contains(substr string) bool {
	for _, c := range r.calls {
		if strings.Contains(c, substr) {
			return true
		}
	}
	return false
}

// configureBootEnv points the server's config at the given migrated test
// database and the test Redis (on the given Redis logical database), on a free
// local port, with TLS off. It returns the server's address.
func configureBootEnv(t *testing.T, dbName string, redisDB int) string {
	serverAddr := freeLocalAddr(t)
	redisAddr := os.Getenv("REDIS_TEST_ADDRESS")
	if redisAddr == "" {
		redisAddr = "localhost:6379"
	}

	t.Setenv("FLEET_MYSQL_ADDRESS", testing_utils.TestAddress)
	t.Setenv("FLEET_MYSQL_USERNAME", testing_utils.TestUsername)
	t.Setenv("FLEET_MYSQL_PASSWORD", testing_utils.TestPassword)
	t.Setenv("FLEET_MYSQL_DATABASE", dbName)
	t.Setenv("FLEET_REDIS_ADDRESS", redisAddr)
	t.Setenv("FLEET_REDIS_DATABASE", strconv.Itoa(redisDB))
	t.Setenv("FLEET_SERVER_ADDRESS", serverAddr)
	t.Setenv("FLEET_SERVER_TLS", "false")

	return serverAddr
}

// runServe runs the serve command with a cancelable context and any extra
// command-line flags, returning a channel that receives the command's exit
// error when runServeCmd returns.
func runServe(ctx context.Context, extraArgs ...string) <-chan error {
	rootCmd := createRootCmd()
	configManager := config.NewManager(rootCmd)
	rootCmd.AddCommand(createServeCmd(configManager))
	rootCmd.SetArgs(append([]string{"serve", "--dev_license"}, extraArgs...))

	done := make(chan error, 1)
	go func() { done <- rootCmd.ExecuteContext(ctx) }()
	return done
}

func waitHealthy(t *testing.T, serverAddr string) bool {
	// runServeCmd sets the process-global outbound network-blocking mode
	// (BlockingFull in the non-dev path), which blocks connections to loopback.
	// This probe acts as an external client hitting /healthz (like a load
	// balancer), so it must not go through Fleet's outbound SSRF dialer -- use a
	// plain stdlib client, which uses http.DefaultTransport with no IP blocking.
	client := &http.Client{Timeout: 2 * time.Second} //nolint:gocritic // we want to use http.Client instead of fleethttp.NewClient.
	return assert.Eventually(t, func() bool {
		resp, err := client.Get("http://" + serverAddr + "/healthz") //nolint:gosec
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 60*time.Second, 250*time.Millisecond)
}

func waitShutdown(t *testing.T, done <-chan error) {
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(60 * time.Second):
		t.Fatal("server did not shut down within 60s of context cancellation")
	}
}

func newPrimaryDatastore(t *testing.T, dbName, privateKey string) *mysql.Datastore {
	fleetCfg := config.TestConfig()
	fleetCfg.Server.PrivateKey = privateKey
	ds, err := mysql.New(config.MysqlConfig{
		Address:      testing_utils.TestAddress,
		Username:     testing_utils.TestUsername,
		Password:     testing_utils.TestPassword,
		Database:     dbName,
		MaxOpenConns: 5,
		MaxIdleConns: 5,
	}, clock.C, mysql.LimitAttempts(1), mysql.WithFleetConfig(&fleetCfg))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close() })
	return ds
}

func insertAppleMDMAssets(t *testing.T, ds *mysql.Datastore) {
	cert, key, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	certPEM := certificate.EncodeCertPEM(cert)
	keyPEM := certificate.EncodePrivateKeyPEM(key)
	require.NoError(t, ds.InsertMDMConfigAssets(t.Context(), []fleet.MDMConfigAsset{
		{Name: fleet.MDMAssetCACert, Value: certPEM},
		{Name: fleet.MDMAssetCAKey, Value: keyPEM},
		{Name: fleet.MDMAssetAPNSCert, Value: certPEM},
		{Name: fleet.MDMAssetAPNSKey, Value: keyPEM},
		{Name: fleet.MDMAssetABMCert, Value: certPEM},
		{Name: fleet.MDMAssetABMKey, Value: keyPEM},
	}, nil))
	_, err = ds.InsertABMToken(t.Context(), &fleet.ABMToken{
		OrganizationName: "Primary Org",
		EncryptedToken:   []byte("token"),
		RenewAt:          time.Now().Add(24 * time.Hour),
	})
	require.NoError(t, err)
}

// catchUpReplica replaces the dummy replica's tables with views of the primary's,
// so that a server that is already running stops reading stale data.
func catchUpReplica(t *testing.T, db *sqlx.DB, dbName string) {
	// A single connection, because the foreign key setting is per session.
	conn, err := db.Connx(t.Context())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	var tables []string
	require.NoError(t, conn.SelectContext(t.Context(), &tables,
		`SELECT table_name FROM information_schema.tables WHERE table_schema = ? AND table_type = 'BASE TABLE'`, dbName))
	require.NotEmpty(t, tables)
	_, err = conn.ExecContext(t.Context(), `SET FOREIGN_KEY_CHECKS = 0`)
	require.NoError(t, err)
	for _, table := range tables {
		replicaTable := fmt.Sprintf("`%s`.`%s`", dbName+testing_utils.TestReplicaDatabaseSuffix, table)
		_, err = conn.ExecContext(t.Context(), `DROP TABLE `+replicaTable)
		require.NoError(t, err)
		_, err = conn.ExecContext(t.Context(), fmt.Sprintf("CREATE VIEW %s AS SELECT * FROM `%s`.`%s`", replicaTable, dbName, table))
		require.NoError(t, err)
	}
}

// TestRunServeCmd boots the full server via runServeCmd against a real (migrated)
// test MySQL and Redis and exercises the entire startup path end to end.
//
// The test does not run in parallel: it swaps the package-global initFatal and
// sets process-wide config env, and the scenarios share one database via serial
// subtests.
func TestRunServeCmd(t *testing.T) {
	if os.Getenv("MYSQL_TEST") == "" || os.Getenv("REDIS_TEST") == "" {
		t.Skip("requires MYSQL_TEST=1 and REDIS_TEST=1")
	}

	// runServeCmd sets the process-global network blocking mode (to BlockingFull
	// in the non-dev default path). That global is shared across the whole test
	// binary, so restore the BlockingDisabled default on cleanup -- otherwise
	// subsequent cmd/fleet tests that hit loopback httptest servers would be
	// blocked.
	t.Cleanup(func() { fleethttp.SetNetworkBlockingMode(fleethttp.BlockingDisabled) })

	const dbName = "fleet_serve_boot_test"
	// Load the schema directly (rather than via CreateMySQLDS) so this test is
	// not marked parallel — it mutates process-global state (config env and the
	// initFatal var) that must not race with other package tests.
	testing_utils.LoadDefaultSchema(t, dbName, &testing_utils.DatastoreTestOptions{DummyReplica: true})

	// Boots the full server and shuts it down gracefully on context
	// cancellation. A server private key is set so the boot also brings up the
	// Apple MDM protocol services and the host-identity / conditional-access
	// SCEP setup, exercising the MDM-enabled startup path. The read replica is
	// stale during the boot, so the boot must not save what it reads there.
	//
	// NOTE: runServeCmd registers metrics collectors with the process-global
	// Prometheus registry, which can only happen once per process, so this is
	// the single full boot in this package. Error-path scenarios below must fail
	// before that registration.
	t.Run("boots with Apple MDM enabled and shuts down gracefully", func(t *testing.T) {
		rec := installFatalRecorder(t)
		serverAddr := configureBootEnv(t, dbName, 12)
		privateKey := strings.Repeat("a", 32)
		t.Setenv("FLEET_SERVER_PRIVATE_KEY", privateKey)
		// Without this, a request to the loopback listener below would be blocked before reaching it.
		t.Setenv("FLEET_SERVER_BYPASS_NETWORK_BLOCKING", "true")
		t.Setenv("FLEET_SERVER_URL_PREFIX", "/fleet")
		serverAddr += "/fleet"
		t.Setenv("FLEET_MYSQL_READ_REPLICA_ADDRESS", testing_utils.TestAddress)
		t.Setenv("FLEET_MYSQL_READ_REPLICA_USERNAME", testing_utils.TestUsername)
		t.Setenv("FLEET_MYSQL_READ_REPLICA_PASSWORD", testing_utils.TestPassword)
		t.Setenv("FLEET_MYSQL_READ_REPLICA_DATABASE", dbName+testing_utils.TestReplicaDatabaseSuffix)

		primary := newPrimaryDatastore(t, dbName, privateKey)
		appCfg, err := primary.AppConfig(t.Context())
		require.NoError(t, err)
		appCfg.OrgInfo.OrgName = "Primary Org"
		appCfg.ServerSettings.ServerURL = "https://primary.example.com"
		require.NoError(t, primary.SaveAppConfig(t.Context(), appCfg))
		insertAppleMDMAssets(t, primary)

		ctx, cancel := context.WithCancel(context.Background())
		done := runServe(ctx)
		// Always tear the server down, even if an assertion below aborts.
		defer func() {
			cancel()
			waitShutdown(t, done)
		}()

		healthy := waitHealthy(t, serverAddr)
		require.Emptyf(t, rec.calls, "initFatal was called during boot: %v", rec.calls)
		require.True(t, healthy, "server did not become healthy")

		appCfg, err = primary.AppConfig(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "Primary Org", appCfg.OrgInfo.OrgName)
		assert.Equal(t, "https://primary.example.com", appCfg.ServerSettings.ServerURL)
		assert.True(t, appCfg.MDM.EnabledAndConfigured)
		assert.True(t, appCfg.MDM.AppleBMEnabledAndConfigured)

		db, err := sqlx.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s", testing_utils.TestUsername, testing_utils.TestPassword, testing_utils.TestAddress, dbName))
		require.NoError(t, err)
		defer db.Close()
		// Setup authenticates with the session it just created, which is read from the replica.
		catchUpReplica(t, db, dbName)

		var serverURLRequests atomic.Int32
		serverURLListener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serverURLRequests.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer serverURLListener.Close()

		body, err := json.Marshal(map[string]any{
			"admin":      map[string]any{"name": "Admin", "email": "admin@example.com", "password": "p4ssw0rd.123456"},
			"org_info":   map[string]any{"org_name": "Boot Org"},
			"server_url": serverURLListener.URL,
		})
		require.NoError(t, err)
		resp, err := http.Post("http://"+serverAddr+"/api/v1/setup", "application/json", bytes.NewReader(body)) //nolint:gosec
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		assert.Zero(t, serverURLRequests.Load(), "setup must not call server_url")

		var fleets, labels int
		require.NoError(t, db.Get(&fleets, `SELECT COUNT(*) FROM teams WHERE name = '💻 Workstations'`))
		require.NoError(t, db.Get(&labels, `SELECT COUNT(*) FROM labels WHERE name = 'Apple Silicon macOS hosts'`))
		assert.Equal(t, 1, fleets)
		assert.Equal(t, 1, labels)
		var serverURL, orgName string
		require.NoError(t, db.QueryRow(`SELECT json_value->>'$.server_settings.server_url', json_value->>'$.org_info.org_name' FROM app_config_json`).Scan(&serverURL, &orgName))
		assert.Equal(t, serverURLListener.URL, serverURL)
		assert.Equal(t, "Boot Org", orgName)
	})

	// An invalid Redis host-cache configuration (enabled with a non-positive
	// TTL) must make the server fail fast through initFatal and return rather
	// than start serving, exercising the Redis-init error path and the nil-pool
	// guard in runServeCmd.
	t.Run("refuses to boot on invalid host-cache config", func(t *testing.T) {
		rec := installFatalRecorder(t)
		configureBootEnv(t, dbName, 13)
		t.Setenv("FLEET_REDIS_HOST_CACHE_ENABLED", "true")
		t.Setenv("FLEET_REDIS_HOST_CACHE_TTL", "0")

		// The server fails fast on the invalid config and returns on its own, so
		// no manual cancellation is needed; t.Context() is canceled at cleanup.
		done := runServe(t.Context())

		select {
		case <-done:
		case <-time.After(60 * time.Second):
			t.Fatal("server did not return after invalid host-cache config")
		}

		require.NotEmpty(t, rec.calls, "expected initFatal for invalid host-cache config")
		assert.Truef(t, rec.contains("host_cache_ttl must be > 0"),
			"expected a host-cache validation failure, got: %v", rec.calls)
	})
}
