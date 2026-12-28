package service

import (
	"testing"
	"time"

	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/publicip"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/datastore/mysqlredis"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The agent's requests authenticate through the host cache, so the host the
// service sees can be older than the last report's IP write.
func TestSetAndroidAgentVitalsThroughHostCache(t *testing.T) {
	mysqlDS := mysqltest.CreateMySQLDS(t)
	pool := redistest.SetupRedis(t, "fleet:hostcache:*", false, false, false)
	ds := mysqlredis.New(mysqlDS, pool, mysqlredis.WithHostCache(time.Hour))
	svc, ctx := newTestService(t, ds, nil, nil)

	newAndroidHost := func(name string) string {
		host := test.NewHost(t, mysqlDS, name, "", name+"-key", name+"-uuid", time.Now(), test.WithPlatform("android"))
		orbitNodeKey := name + "-orbit-key"
		mysqltest.ExecAdhocSQL(t, mysqlDS, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(), `UPDATE hosts SET orbit_node_key = ? WHERE id = ?`, orbitNodeKey, host.ID)
			return err
		})
		return orbitNodeKey
	}

	// report sends a report the way the endpoint does: the host comes from
	// the orbit node key lookup, which is served from the cache when it can be.
	report := func(t *testing.T, orbitNodeKey, publicIP, privateIP string) {
		host, err := ds.LoadHostByOrbitNodeKey(t.Context(), orbitNodeKey)
		require.NoError(t, err)
		reportCtx := publicip.NewContext(hostctx.NewContext(ctx, host), publicIP)
		require.NoError(t, svc.SetAndroidAgentVitals(reportCtx, fleet.AndroidAgentVitals{IsRoaming: new(false)}, privateIP))
	}

	assertIPs := func(t *testing.T, orbitNodeKey, wantPublicIP, wantPrimaryIP string) {
		// Through the cache, as the next request would see the host.
		host, err := ds.LoadHostByOrbitNodeKey(t.Context(), orbitNodeKey)
		require.NoError(t, err)
		assert.Equal(t, wantPublicIP, host.PublicIP, "cached public_ip")
		assert.Equal(t, wantPrimaryIP, host.PrimaryIP, "cached primary_ip")

		stored, err := mysqlDS.Host(t.Context(), host.ID)
		require.NoError(t, err)
		assert.Equal(t, wantPublicIP, stored.PublicIP, "stored public_ip")
		assert.Equal(t, wantPrimaryIP, stored.PrimaryIP, "stored primary_ip")
	}

	hostKey := newAndroidHost("android-cache")
	otherHostKey := newAndroidHost("android-cache-other")

	report(t, otherHostKey, "198.51.100.9", "10.9.9.9")

	steps := []struct {
		name                        string
		publicIP, privateIP         string
		wantPublicIP, wantPrimaryIP string
	}{
		{"first report", "203.0.113.1", "10.0.0.1", "203.0.113.1", "10.0.0.1"},
		{"network change", "203.0.113.2", "10.0.0.2", "203.0.113.2", "10.0.0.2"},
		{"report without a private IP keeps the last one", "203.0.113.3", "", "203.0.113.3", "10.0.0.2"},
		{"back to the first network", "203.0.113.1", "10.0.0.1", "203.0.113.1", "10.0.0.1"},
		{"unparseable public IP keeps the last one", "not-an-ip", "10.0.0.3", "203.0.113.1", "10.0.0.3"},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			report(t, hostKey, step.publicIP, step.privateIP)
			assertIPs(t, hostKey, step.wantPublicIP, step.wantPrimaryIP)
		})
	}

	assertIPs(t, otherHostKey, "198.51.100.9", "10.9.9.9")

	// A cache miss is what reloads the host from MySQL, so a hostname changed
	// behind the cache tells whether a report cleared the entry.
	t.Run("unchanged report keeps the cache entry", func(t *testing.T) {
		host, err := ds.LoadHostByOrbitNodeKey(t.Context(), hostKey)
		require.NoError(t, err)
		cachedHostname := host.Hostname
		mysqltest.ExecAdhocSQL(t, mysqlDS, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(), `UPDATE hosts SET hostname = 'renamed-behind-cache' WHERE id = ?`, host.ID)
			return err
		})

		report(t, hostKey, "203.0.113.1", "10.0.0.3")
		host, err = ds.LoadHostByOrbitNodeKey(t.Context(), hostKey)
		require.NoError(t, err)
		assert.Equal(t, cachedHostname, host.Hostname, "served from the cache")

		report(t, hostKey, "203.0.113.4", "10.0.0.3")
		host, err = ds.LoadHostByOrbitNodeKey(t.Context(), hostKey)
		require.NoError(t, err)
		assert.Equal(t, "renamed-behind-cache", host.Hostname, "reloaded after an IP change")
		assert.Equal(t, "203.0.113.4", host.PublicIP)
	})
}
