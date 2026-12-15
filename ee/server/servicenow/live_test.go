package servicenow

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSyncLive runs the sync against a real instance, to catch what the
// stand-in can't: ServiceNow's own matching, access controls, and field types.
//
//	SERVICENOW_TEST=1 SERVICENOW_URL=... SERVICENOW_API_KEY=... MYSQL_TEST=1 go test -run TestSyncLive ./ee/server/servicenow/
//
// It writes two computers named fleet-test-live-* and leaves them behind,
// because an integration user can't delete CIs. Use a developer instance.
func TestSyncLive(t *testing.T) {
	if os.Getenv("SERVICENOW_TEST") == "" {
		t.Skip("set SERVICENOW_TEST=1, SERVICENOW_URL, and SERVICENOW_API_KEY to run")
	}
	conn := &fleet.ServiceNowIntegration{URL: os.Getenv("SERVICENOW_URL"), APIKey: os.Getenv("SERVICENOW_API_KEY")}
	client, err := externalsvc.NewServiceNowClient(conn.URL, conn.APIKey)
	require.NoError(t, err)
	require.NoError(t, client.TestConnection(t.Context()))

	ds := mysqltest.CreateMySQLDS(t)
	defer mysqltest.TruncateTables(t, ds)
	e := newEnv(t, ds, conn)
	sync := func() {
		e.sync()
		status := e.status()
		if status.ErrorMessage != nil {
			require.FailNow(t, "sync failed", *status.ErrorMessage)
		}
	}

	seen := e.now.Add(-time.Minute)
	mac := e.host("fleet-test-live-mac", "FLEETTESTLIVE01", "fleet-test-live-uuid-01", "darwin")
	e.sql(`UPDATE hosts SET hardware_vendor = 'Apple Inc.', hardware_model = 'MacBookPro18,1', os_version = 'macOS 15.1',
		primary_ip = '10.0.0.5', memory = 17179869184 WHERE id = ?`, mac.ID)
	phone := e.host("fleet-test-live-phone", "", "fleet-test-live-uuid-02", "ios")
	opened := e.now.Add(-48 * time.Hour)
	zoom := fleet.Software{Name: "fleet-test-live zoom", Version: "6.2.0", Source: "apps", BundleIdentifier: "us.zoom.xos", LastOpenedAt: &opened}
	chrome := fleet.Software{Name: "fleet-test-live chrome", Version: "131.0", Source: "apps", Vendor: "Google LLC"}
	e.software(mac, zoom, chrome)

	sync()

	ci := e.linkedCI(mac)
	require.NotEmpty(t, ci)
	require.NotEmpty(t, e.linkedCI(phone))
	rows, err := client.Query(t.Context(), classComputer, eq("sys_id", ci),
		"name", "serial_number", "sys_class_name", "discovery_source", "os_version", "ram", "last_discovered")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "fleet-test-live-mac", rows[0]["name"])
	assert.Equal(t, "FLEETTESTLIVE01", rows[0]["serial_number"])
	assert.Equal(t, classComputer, rows[0]["sys_class_name"])
	assert.Equal(t, externalsvc.ServiceNowDiscoverySource, rows[0]["discovery_source"])
	assert.Equal(t, "macOS 15.1", rows[0]["os_version"])
	assert.Equal(t, "16384", rows[0]["ram"])
	assert.Equal(t, seen.Format(timeFormat), rows[0]["last_discovered"])

	hasSoftware, err := client.TableExists(t.Context(), tableSoftware)
	require.NoError(t, err)
	if !hasSoftware {
		t.Log("the instance has no software installation table, so software wasn't checked")
		return
	}
	installs := func() map[string]map[string]string {
		records, err := client.Query(t.Context(), tableSoftware, eq("installed_on", ci), softwareFields...)
		require.NoError(t, err)
		byKey := map[string]map[string]string{}
		for _, record := range records {
			byKey[record["display_name"]+" "+record["version"]] = record
		}
		return byKey
	}
	t.Cleanup(func() {
		// t.Context is already canceled when cleanups run.
		ctx := context.WithoutCancel(t.Context())
		records, err := client.Query(ctx, tableSoftware, eq("installed_on", ci), "sys_id")
		require.NoError(t, err)
		for _, record := range records {
			assert.NoError(t, client.Delete(ctx, tableSoftware, record["sys_id"]))
		}
	})

	got := installs()
	require.Len(t, got, 2)
	for _, record := range got {
		assert.Equal(t, "true", record["active"])
		assert.Equal(t, externalsvc.ServiceNowDiscoverySource, record["discovery_source"])
	}
	assert.Equal(t, opened.Format(dateFormat), got["fleet-test-live zoom 6.2.0"]["last_used"])
	assert.Equal(t, "Google LLC", got["fleet-test-live chrome 131.0"]["publisher"])

	// An upgrade and an uninstall.
	zoom.Version = "6.3.0"
	e.software(mac, zoom)
	sync()
	got = installs()
	require.Len(t, got, 1)
	assert.Contains(t, got, "fleet-test-live zoom 6.3.0")
}
