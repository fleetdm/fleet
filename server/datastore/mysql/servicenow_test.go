package mysql

import (
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestServiceNow(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"APIKey", testServiceNowAPIKey},
		{"SaveHost", testServiceNowSaveHost},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testServiceNowAPIKey(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, err := ds.ServiceNowAPIKey(ctx)
	require.True(t, fleet.IsNotFound(err), "got %v", err)

	require.NoError(t, ds.SaveServiceNowAPIKey(ctx, "first-key"))
	apiKey, err := ds.ServiceNowAPIKey(ctx)
	require.NoError(t, err)
	require.Equal(t, "first-key", apiKey)

	var stored []byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &stored, `SELECT api_key FROM servicenow_integrations WHERE id = 1`)
	})
	require.NotEmpty(t, stored)
	require.NotContains(t, string(stored), "first-key")

	// A new key leaves what the sync recorded on the row alone.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE servicenow_integrations SET url = 'https://example.service-now.com', state = 'failing'`)
		return err
	})
	require.NoError(t, ds.SaveServiceNowAPIKey(ctx, "second-key"))
	apiKey, err = ds.ServiceNowAPIKey(ctx)
	require.NoError(t, err)
	require.Equal(t, "second-key", apiKey)
	var row struct {
		Count int    `db:"count"`
		URL   string `db:"url"`
		State string `db:"state"`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &row, `SELECT COUNT(*) AS count, MAX(url) AS url, MAX(state) AS state FROM servicenow_integrations`)
	})
	require.Equal(t, 1, row.Count)
	require.Equal(t, "https://example.service-now.com", row.URL)
	require.Equal(t, "failing", row.State)

	privateKey := ds.serverPrivateKey
	ds.serverPrivateKey = ""
	err = ds.SaveServiceNowAPIKey(ctx, "third-key")
	ds.serverPrivateKey = privateKey
	require.ErrorContains(t, err, "server private key is required")
	apiKey, err = ds.ServiceNowAPIKey(ctx)
	require.NoError(t, err)
	require.Equal(t, "second-key", apiKey)

	require.NoError(t, ds.DeleteServiceNowIntegration(ctx))
	_, err = ds.ServiceNowAPIKey(ctx)
	require.True(t, fleet.IsNotFound(err), "got %v", err)
	require.NoError(t, ds.DeleteServiceNowIntegration(ctx))
}

func testServiceNowSaveHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	ci, otherCI := strings.Repeat("a", 32), strings.Repeat("b", 32)
	checksum, newChecksum := []byte(strings.Repeat("1", 32)), []byte(strings.Repeat("2", 32))

	stored := func() []fleet.ServiceNowHost {
		var hosts []fleet.ServiceNowHost
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &hosts, `
				SELECT host_id, external_id, checksum, software_checksum, synced_at, software_reported_at
				FROM servicenow_hosts
				ORDER BY host_id`)
		})
		return hosts
	}

	host := test.NewHost(t, ds, "host1", "10.0.0.1", "key1", "uuid1", now)
	other := test.NewHost(t, ds, "host2", "10.0.0.2", "key2", "uuid2", now)
	require.Less(t, host.ID, other.ID)

	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, ci, checksum, now))
	require.NoError(t, ds.SaveServiceNowHost(ctx, other.ID, otherCI, nil, now))
	require.Equal(t, []fleet.ServiceNowHost{
		{HostID: host.ID, ExternalID: ci, Checksum: checksum, SyncedAt: &now},
		{HostID: other.ID, ExternalID: otherCI, SyncedAt: &now},
	}, stored())

	later := now.Add(time.Hour)
	movedCI := strings.Repeat("c", 32)
	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, movedCI, newChecksum, later))
	require.Equal(t, []fleet.ServiceNowHost{
		{HostID: host.ID, ExternalID: movedCI, Checksum: newChecksum, SyncedAt: &later},
		{HostID: other.ID, ExternalID: otherCI, SyncedAt: &now},
	}, stored())

	require.NoError(t, ds.DeleteHost(ctx, host.ID))
	require.Equal(t, []fleet.ServiceNowHost{
		{HostID: other.ID, ExternalID: otherCI, SyncedAt: &now},
	}, stored())
}
