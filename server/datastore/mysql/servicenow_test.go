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
		{"SyncStatus", testServiceNowSyncStatus},
		{"ListHostVitals", testServiceNowListHostVitals},
		{"ListLinkedHosts", testServiceNowListLinkedHosts},
		{"ListHostSoftware", testServiceNowListHostSoftware},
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
				SELECT host_id, external_id, host_data_checksum, host_software_checksum, host_data_synced_at, host_software_synced_at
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
		{HostID: host.ID, ExternalID: ci, DataChecksum: checksum, DataSyncedAt: &now},
		{HostID: other.ID, ExternalID: otherCI, DataSyncedAt: &now},
	}, stored())

	softwareChecksum := []byte(strings.Repeat("3", 32))
	require.NoError(t, ds.SaveServiceNowHostSoftware(ctx, host.ID, softwareChecksum, now))

	later := now.Add(time.Hour)
	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, ci, newChecksum, later))
	require.Equal(t, []fleet.ServiceNowHost{
		{
			HostID: host.ID, ExternalID: ci, DataChecksum: newChecksum, DataSyncedAt: &later,
			SoftwareChecksum: softwareChecksum, SoftwareSyncedAt: &now,
		},
		{HostID: other.ID, ExternalID: otherCI, DataSyncedAt: &now},
	}, stored())

	// Linked to another computer, the host's software has to be sent again.
	movedCI := strings.Repeat("c", 32)
	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, movedCI, newChecksum, later))
	require.Equal(t, []fleet.ServiceNowHost{
		{HostID: host.ID, ExternalID: movedCI, DataChecksum: newChecksum, DataSyncedAt: &later, SoftwareChecksum: softwareChecksum},
		{HostID: other.ID, ExternalID: otherCI, DataSyncedAt: &now},
	}, stored())

	require.NoError(t, ds.DeleteHost(ctx, host.ID))
	require.Equal(t, []fleet.ServiceNowHost{
		{HostID: other.ID, ExternalID: otherCI, DataSyncedAt: &now},
	}, stored())
}

func testServiceNowSyncStatus(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	host := test.NewHost(t, ds, "host1", "10.0.0.1", "key1", "uuid1", now)
	linked := func() int {
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM servicenow_hosts`)
		})
		return count
	}

	_, err := ds.ServiceNowSyncStatus(ctx)
	require.True(t, fleet.IsNotFound(err), "got %v", err)

	// Saving the connection creates the row. The sync hasn't run against any instance yet.
	require.NoError(t, ds.SaveServiceNowAPIKey(ctx, "key"))
	status, err := ds.ServiceNowSyncStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.ServiceNowSyncStatus{State: fleet.ServiceNowStateSyncing}, status)

	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, strings.Repeat("a", 32), nil, now))
	status, err = ds.ServiceNowSyncStatus(ctx)
	require.NoError(t, err)
	require.True(t, status.HasSyncedHosts)
	require.NoError(t, ds.DeleteServiceNowHosts(ctx))
	require.Zero(t, linked())
	require.NoError(t, ds.SetServiceNowSyncURL(ctx, "https://one.example.com"))
	status, err = ds.ServiceNowSyncStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.ServiceNowSyncStatus{URL: "https://one.example.com", State: fleet.ServiceNowStateSyncing}, status)

	require.NoError(t, ds.SetServiceNowSyncResult(ctx, fleet.ServiceNowStateSyncing, "", now))
	status, err = ds.ServiceNowSyncStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.ServiceNowSyncStatus{URL: "https://one.example.com", State: fleet.ServiceNowStateSyncing, LastSyncedAt: &now}, status)

	// A failure keeps the time of the last successful sync.
	require.NoError(t, ds.SetServiceNowSyncResult(ctx, fleet.ServiceNowStateFailing, "instance is down", now.Add(time.Hour)))
	status, err = ds.ServiceNowSyncStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.ServiceNowSyncStatus{
		URL: "https://one.example.com", State: fleet.ServiceNowStateFailing, ErrorMessage: new("instance is down"), LastSyncedAt: &now,
	}, status)

	// Another instance's URL clears the last result. The stored key is kept.
	require.NoError(t, ds.SetServiceNowSyncURL(ctx, "https://two.example.com"))
	status, err = ds.ServiceNowSyncStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.ServiceNowSyncStatus{URL: "https://two.example.com", State: fleet.ServiceNowStateSyncing}, status)
	apiKey, err := ds.ServiceNowAPIKey(ctx)
	require.NoError(t, err)
	require.Equal(t, "key", apiKey)

	// Removing the connection leaves the hosts for the next sync to delete.
	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, strings.Repeat("a", 32), nil, now))
	require.NoError(t, ds.DeleteServiceNowIntegration(ctx))
	require.Equal(t, 1, linked())
	require.NoError(t, ds.DeleteServiceNowHosts(ctx))
	require.Zero(t, linked())
	_, err = ds.ServiceNowSyncStatus(ctx)
	require.True(t, fleet.IsNotFound(err), "got %v", err)
}

func testServiceNowListHostVitals(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	newHost := func(name, platform string) *fleet.Host {
		return test.NewHost(t, ds, name, "10.0.0.1", name+"-key", name+"-uuid", now, func(h *fleet.Host) {
			h.ComputerName, h.HardwareSerial, h.Platform = name, name+"-serial", platform
		})
	}
	exec := func(query string, args ...any) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, query, args...)
			return err
		})
	}

	mac := newHost("mac", "darwin")
	exec(`UPDATE hosts SET hostname = 'mac.example.com', hardware_model = 'MacBookPro18,1', os_version = 'macOS 15.1',
		primary_ip = '10.0.0.5', primary_mac = 'aa:bb:cc:dd:ee:ff', cpu_brand = 'Apple M1 Pro', memory = 17179869184 WHERE id = ?`, mac.ID)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(ctx, mac.ID, 100, 20, 494.38, nil))
	windows := newHost("windows", "windows")
	linux := newHost("linux", "rhel")
	for _, platform := range []string{"ios", "ipados", "android", "chrome", ""} {
		newHost("not-listed-"+platform, platform)
	}

	// The IdP username is the linked IdP user's, or without one, the username added to the host.
	exec(`INSERT INTO scim_users (user_name) VALUES ('ana@example.com')`)
	exec(`INSERT INTO host_scim_user (host_id, scim_user_id) SELECT ?, id FROM scim_users`, mac.ID)
	exec(`INSERT INTO host_emails (host_id, email, source) VALUES (?, 'ignored@example.com', ?), (?, 'bo@example.com', ?), (?, 'chrome@example.com', ?), (?, 'chrome@example.com', ?)`,
		mac.ID, fleet.DeviceMappingMDMIdpAccounts, windows.ID, fleet.DeviceMappingIDP,
		windows.ID, fleet.DeviceMappingGoogleChromeProfiles, linux.ID, fleet.DeviceMappingGoogleChromeProfiles)

	ci, checksum := strings.Repeat("a", 32), []byte(strings.Repeat("1", 32))
	require.NoError(t, ds.SaveServiceNowHost(ctx, mac.ID, ci, checksum, now))
	softwareChecksum, reported := []byte(strings.Repeat("2", 32)), now.Add(-time.Hour)
	require.NoError(t, ds.SaveServiceNowHostSoftware(ctx, mac.ID, softwareChecksum, now))
	exec(`INSERT INTO host_updates (host_id, software_updated_at) VALUES (?, ?)`, mac.ID, reported)

	hosts, err := ds.ListServiceNowHostVitals(ctx, 0, 2)
	require.NoError(t, err)
	require.Len(t, hosts, 2)
	require.Equal(t, &fleet.ServiceNowHostVitals{
		ID: mac.ID, UUID: "mac-uuid", Hostname: "mac.example.com", ComputerName: "mac", HardwareSerial: "mac-serial",
		HardwareModel: "MacBookPro18,1", Platform: "darwin", OSVersion: "macOS 15.1", PrimaryIP: "10.0.0.5",
		PrimaryMac: "aa:bb:cc:dd:ee:ff", CPUBrand: "Apple M1 Pro", Memory: 17179869184, GigsTotalDiskSpace: 494.38,
		SeenTime: now, IdPUsername: new("ana@example.com"), DetailUpdatedAt: now, SoftwareUpdatedAt: &reported,
		ExternalID: &ci, Checksum: checksum, SyncedAt: &now, SoftwareChecksum: softwareChecksum, SoftwareSyncedAt: &now,
	}, hosts[0])
	require.Equal(t, windows.ID, hosts[1].ID)
	require.Equal(t, new("bo@example.com"), hosts[1].IdPUsername)
	require.Nil(t, hosts[1].ExternalID)
	require.Nil(t, hosts[1].SoftwareUpdatedAt)

	hosts, err = ds.ListServiceNowHostVitals(ctx, windows.ID, 2)
	require.NoError(t, err)
	require.Len(t, hosts, 1, "only macOS, Windows, and Linux hosts")
	require.Equal(t, linux.ID, hosts[0].ID)
	require.Nil(t, hosts[0].IdPUsername)
}

func testServiceNowListLinkedHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	host := test.NewHost(t, ds, "host1", "10.0.0.1", "key1", "uuid1", now, func(h *fleet.Host) { h.HardwareSerial = "serial1" })
	other := test.NewHost(t, ds, "host2", "10.0.0.2", "key2", "uuid2", now)
	ci, otherCI := strings.Repeat("a", 32), strings.Repeat("b", 32)
	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, ci, nil, now))
	require.NoError(t, ds.SaveServiceNowHost(ctx, other.ID, otherCI, nil, now))

	linked, err := ds.ListServiceNowLinkedHosts(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, linked)

	linked, err = ds.ListServiceNowLinkedHosts(ctx, []string{ci, strings.Repeat("c", 32)})
	require.NoError(t, err)
	require.Equal(t, []*fleet.ServiceNowLinkedHost{{HostID: host.ID, ExternalID: ci}}, linked)

	// A write that finishes after its host was deleted saves the row again.
	require.NoError(t, ds.DeleteHost(ctx, host.ID))
	require.NoError(t, ds.SaveServiceNowHost(ctx, host.ID, ci, nil, now))
	linked, err = ds.ListServiceNowLinkedHosts(ctx, []string{ci})
	require.NoError(t, err)
	require.Empty(t, linked)
}

func testServiceNowListHostSoftware(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	host := test.NewHost(t, ds, "host1", "10.0.0.1", "key1", "uuid1", now)
	other := test.NewHost(t, ds, "host2", "10.0.0.2", "key2", "uuid2", now)
	empty := test.NewHost(t, ds, "host3", "10.0.0.3", "key3", "uuid3", now)

	opened, installed := now.Add(-time.Hour), now.Add(-24*time.Hour)
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps", Vendor: "Zoom", BundleIdentifier: "us.zoom.xos", LastOpenedAt: &opened}
	jq := fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"}
	_, err := ds.UpdateHostSoftware(ctx, host.ID, []fleet.Software{zoom, jq})
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(ctx, other.ID, []fleet.Software{jq})
	require.NoError(t, err)

	// One software entry can be installed in two places, which is two rows.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_software_installed_paths (host_id, software_id, installed_path)
			SELECT hs.host_id, hs.software_id, p.path
			FROM host_software hs
			JOIN software s ON s.id = hs.software_id
			JOIN (SELECT '/Applications/zoom.us.app' AS path UNION ALL SELECT '/Users/ana/Applications/zoom.us.app') p
			WHERE hs.host_id = ? AND s.name = 'zoom.us'`, host.ID)
		if err != nil {
			return err
		}
		// Fleet stamps software it first sees with the database's time. Rows
		// from before it recorded that have none.
		_, err = q.ExecContext(ctx, `
			UPDATE host_software hs JOIN software s ON s.id = hs.software_id
			SET hs.last_installed_at = IF(s.name = 'zoom.us', ?, NULL)`, installed)
		return err
	})

	type row = fleet.ServiceNowHostSoftware
	list := func(hostIDs ...uint) []row {
		software, err := ds.ListServiceNowHostSoftware(ctx, hostIDs)
		require.NoError(t, err)
		rows := make([]row, len(software))
		for i, sw := range software {
			rows[i] = *sw
		}
		return rows
	}

	zoomRow := row{HostID: host.ID, Name: "zoom.us", Version: "6.2.0", Vendor: "Zoom", BundleIdentifier: "us.zoom.xos", LastOpenedAt: &opened, LastInstalledAt: &installed}
	inApplications, inHome := zoomRow, zoomRow
	inApplications.InstalledPath, inHome.InstalledPath = new("/Applications/zoom.us.app"), new("/Users/ana/Applications/zoom.us.app")
	require.ElementsMatch(t, []row{
		inApplications, inHome,
		{HostID: host.ID, Name: "jq", Version: "1.7"},
		{HostID: other.ID, Name: "jq", Version: "1.7"},
	}, list(host.ID, other.ID, empty.ID))
	require.ElementsMatch(t, []row{{HostID: other.ID, Name: "jq", Version: "1.7"}}, list(other.ID))
	require.Empty(t, list(empty.ID))
	require.Empty(t, list())
}
