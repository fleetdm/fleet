package servicenow

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type env struct {
	t          *testing.T
	ds         *mysql.Datastore
	sn         *fakeServiceNow
	syncer     *Syncer
	now        time.Time
	activities []fleet.ActivityDetails
}

func setup(t *testing.T, ds *mysql.Datastore) *env {
	sn := newFakeServiceNow(t)
	e := newEnv(t, ds, &fleet.ServiceNowIntegration{URL: sn.URL, APIKey: fakeAPIKey})
	e.sn = sn
	return e
}

func newEnv(t *testing.T, ds *mysql.Datastore, conn *fleet.ServiceNowIntegration) *env {
	e := &env{t: t, ds: ds, now: time.Now().UTC().Truncate(time.Second)}
	e.syncer = NewSyncer(ds, func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
		e.activities = append(e.activities, activity)
		return nil
	}, slog.New(slog.DiscardHandler))
	e.syncer.now = func() time.Time { return e.now }
	e.connect(conn)
	return e
}

func (e *env) connect(conn *fleet.ServiceNowIntegration) {
	cfg, err := e.ds.AppConfig(e.t.Context())
	require.NoError(e.t, err)
	cfg.Integrations.ServiceNow = conn
	require.NoError(e.t, e.ds.SaveAppConfig(e.t.Context(), cfg))
}

func (e *env) sync() {
	require.NoError(e.t, e.syncer.Sync(e.t.Context()))
}

func (e *env) sql(query string, args ...any) {
	mysqltest.ExecAdhocSQL(e.t, e.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(e.t.Context(), query, args...)
		return err
	})
}

func (e *env) host(name, serial, uuid, platform string) *fleet.Host {
	return test.NewHost(e.t, e.ds, name, "10.0.0.5", uuid+"-key", uuid, e.now.Add(-time.Minute), func(h *fleet.Host) {
		h.ComputerName, h.HardwareSerial, h.Platform = name, serial, platform
	})
}

// software replaces the host's inventory. Fleet stamps each report to the
// second, so the stamp is moved forward here to tell reports apart.
func (e *env) software(h *fleet.Host, software ...fleet.Software) {
	_, err := e.ds.UpdateHostSoftware(e.t.Context(), h.ID, software)
	require.NoError(e.t, err)
	e.now = e.now.Add(time.Minute)
	e.sql(`UPDATE host_updates SET software_updated_at = ? WHERE host_id = ?`, e.now, h.ID)
}

func (e *env) linkedCI(h *fleet.Host) string {
	hosts, err := e.ds.ListServiceNowHosts(e.t.Context(), 0, 1000)
	require.NoError(e.t, err)
	for _, sh := range hosts {
		if sh.ID == h.ID && sh.ExternalID != nil {
			return *sh.ExternalID
		}
	}
	return ""
}

func (e *env) status() *fleet.ServiceNowSyncStatus {
	status, err := e.ds.ServiceNowSyncStatus(e.t.Context())
	require.NoError(e.t, err)
	return status
}

func (e *env) installs(ciID string) map[string]map[string]string {
	installs := map[string]map[string]string{}
	for _, row := range e.sn.all(tableSoftware) {
		if row["installed_on"] == ciID {
			installs[row["display_name"]+" "+row["version"]] = row
		}
	}
	return installs
}

func TestSync(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, e *env)
	}{
		{"Computers", testComputers},
		{"HandheldClass", testHandheldClass},
		{"ExistingCIs", testExistingCIs},
		{"ChangesOnly", testChangesOnly},
		{"FailureActivity", testFailureActivity},
		{"RejectedRecords", testRejectedRecords},
		{"DeletedHost", testDeletedHost},
		{"SharedCI", testSharedCI},
		{"References", testReferences},
		{"Software", testSoftware},
		{"SoftwareNames", testSoftwareNames},
		{"SoftwareLastUsed", testSoftwareLastUsed},
		{"NoSoftwareTable", testNoSoftwareTable},
		{"DeleteRefused", testDeleteRefused},
		{"ConnectionChange", testConnectionChange},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer mysqltest.TruncateTables(t, ds)
			c.fn(t, setup(t, ds))
		})
	}
}

func testComputers(t *testing.T, e *env) {
	mac := e.host("Ana's MacBook Pro", "C02XK1ABCDEF", "uuid-mac", "darwin")
	e.sql(`UPDATE hosts SET hostname = 'anas-mbp.example.com', hardware_vendor = 'Apple Inc.', hardware_model = 'MacBookPro18,1',
		os_version = 'macOS 15.1', primary_ip = '10.0.0.5', primary_mac = 'aa:bb:cc:dd:ee:ff', cpu_brand = 'Apple M1 Pro', memory = 17179869184 WHERE id = ?`, mac.ID)
	require.NoError(t, e.ds.SetOrUpdateHostDisksSpace(t.Context(), mac.ID, 100, 20, 494.38, nil))
	e.host("build-vm", "To Be Filled By O.E.M.", "uuid-vm", "windows")
	e.host("Ana's iPhone", "F2LXK1ABCDEF", "uuid-phone", "ios")

	e.sync()

	require.Len(t, e.sn.all("cmdb_ci"), 3)
	ci := e.sn.find("cmdb_ci", "name", "Ana's MacBook Pro")
	require.NotNil(t, ci)
	for field, want := range map[string]string{
		"sys_class_name":   classComputer,
		"discovery_source": externalsvc.ServiceNowDiscoverySource,
		"serial_number":    "C02XK1ABCDEF",
		"host_name":        "anas-mbp.example.com",
		"fqdn":             "anas-mbp.example.com",
		"os":               "darwin",
		"os_version":       "macOS 15.1",
		"ip_address":       "10.0.0.5",
		"mac_address":      "aa:bb:cc:dd:ee:ff",
		"cpu_type":         "Apple M1 Pro",
		"ram":              "16384",
		"disk_space":       "494.38",
		"last_discovered":  e.now.Add(-time.Minute).Format(timeFormat),
	} {
		assert.Equal(t, want, ci[field], field)
	}
	assert.Equal(t, ci["sys_id"], e.linkedCI(mac))

	// A placeholder serial is shared by many machines, so it isn't sent as an identifier.
	assert.Empty(t, e.sn.find("cmdb_ci", "name", "build-vm")["serial_number"])
	// Without the handheld class on the instance, mobile hosts are computers.
	assert.Equal(t, classComputer, e.sn.find("cmdb_ci", "name", "Ana's iPhone")["sys_class_name"])

	status := e.status()
	assert.Equal(t, fleet.ServiceNowStateSyncing, status.State)
	require.NotNil(t, status.LastSyncedAt)
	assert.Empty(t, e.activities)
}

func testHandheldClass(t *testing.T, e *env) {
	e.sn.fields[classHandheld] = ciFields
	e.host("Ana's iPhone", "F2LXK1ABCDEF", "uuid-phone", "ios")
	e.host("Ana's Mac", "C02XK1ABCDEF", "uuid-mac", "darwin")

	e.sync()

	assert.Equal(t, classHandheld, e.sn.find("cmdb_ci", "name", "Ana's iPhone")["sys_class_name"])
	assert.Equal(t, classComputer, e.sn.find("cmdb_ci", "name", "Ana's Mac")["sys_class_name"])
}

func testExistingCIs(t *testing.T, e *env) {
	e.sn.insert(classComputer, map[string]string{"name": "old-name", "serial_number": "SERIAL-1", "asset_tag": "P1000479"})
	e.sn.insert(classLinux, map[string]string{"name": "db-1", "serial_number": "SERIAL-2"})
	e.host("laptop-1", "SERIAL-1", "uuid-1", "windows")
	e.host("db-1", "SERIAL-2", "uuid-2", "ubuntu")

	e.sync()

	require.Len(t, e.sn.all("cmdb_ci"), 2)
	laptop := e.sn.find("cmdb_ci", "serial_number", "SERIAL-1")
	assert.Equal(t, "laptop-1", laptop["name"])
	assert.Equal(t, "P1000479", laptop["asset_tag"])
	// Sent as a computer, the server would stop being a server.
	assert.Equal(t, classLinux, e.sn.find("cmdb_ci", "serial_number", "SERIAL-2")["sys_class_name"])

	// The class is looked up again on later writes, so a reclassified CI keeps its new class.
	require.NotNil(t, laptop)
	laptop["sys_class_name"] = classLinux
	e.sql(`UPDATE hosts SET computer_name = 'laptop-renamed' WHERE hardware_serial = 'SERIAL-1'`)
	e.sync()
	laptop = e.sn.find("cmdb_ci", "serial_number", "SERIAL-1")
	assert.Equal(t, "laptop-renamed", laptop["name"])
	assert.Equal(t, classLinux, laptop["sys_class_name"])
}

func testChangesOnly(t *testing.T, e *env) {
	a := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	b := e.host("host-b", "SERIAL-B", "uuid-b", "darwin")
	e.sync()
	require.Len(t, e.sn.writes, 2)

	e.sn.resetLog()
	e.now = e.now.Add(time.Hour)
	require.NoError(t, e.ds.MarkHostsSeen(t.Context(), []uint{a.ID, b.ID}, e.now))
	e.sync()
	assert.Empty(t, e.sn.writes, "a check-in alone isn't a change")

	e.sql(`UPDATE hosts SET computer_name = 'host-a-renamed' WHERE id = ?`, a.ID)
	e.sync()
	require.Len(t, e.sn.writes, 1)
	assert.Equal(t, "host-a-renamed", e.sn.writes[0].name)

	// A day later only the host that kept checking in is written, so its
	// "Most recent discovery" in ServiceNow doesn't go stale.
	e.sn.resetLog()
	e.now = e.now.Add(26 * time.Hour)
	require.NoError(t, e.ds.MarkHostsSeen(t.Context(), []uint{b.ID}, e.now.Add(-time.Minute)))
	e.sync()
	require.Len(t, e.sn.writes, 1)
	assert.Equal(t, "host-b", e.sn.writes[0].name)
	assert.Equal(t, e.now.Add(-time.Minute).Format(timeFormat), e.sn.find("cmdb_ci", "name", "host-b")["last_discovered"])
}

func testFailureActivity(t *testing.T, e *env) {
	e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	good := &fleet.ServiceNowIntegration{URL: e.sn.URL, APIKey: fakeAPIKey}
	revoked := &fleet.ServiceNowIntegration{URL: e.sn.URL, APIKey: "revoked"}

	e.connect(revoked)
	e.sync()
	e.sync()
	require.Len(t, e.activities, 1, "one activity per streak of failures")
	activity := e.activities[0].(fleet.ActivityTypeFailedServiceNowSync)
	assert.Contains(t, activity.Error, "401")
	status := e.status()
	assert.Equal(t, fleet.ServiceNowStateFailing, status.State)
	require.NotNil(t, status.ErrorMessage)
	assert.Equal(t, activity.Error, *status.ErrorMessage)

	e.connect(good)
	e.sync()
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	assert.Nil(t, e.status().ErrorMessage)
	require.Len(t, e.sn.all("cmdb_ci"), 1, "the sync after a failure catches up")

	e.connect(revoked)
	e.sync()
	require.Len(t, e.activities, 2)
}

func testRejectedRecords(t *testing.T, e *env) {
	e.host("good-host", "SERIAL-A", "uuid-a", "darwin")
	bad := e.host("bad-host", "SERIAL-B", "uuid-b", "darwin")
	e.sn.rejectName = "bad-host"

	e.sync()
	assert.Empty(t, e.activities, "one rejected host isn't a failed sync")
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	require.Len(t, e.sn.all("cmdb_ci"), 1)
	assert.Empty(t, e.linkedCI(bad))

	e.sn.rejectName = ""
	e.sync()
	assert.NotEmpty(t, e.linkedCI(bad), "a rejected host is retried")

	// Without the Fleet discovery source ServiceNow rejects every record, inside a 200 response.
	e.sn.rows[fakeChoiceTable] = nil
	e.host("new-host", "SERIAL-C", "uuid-c", "darwin")
	e.sync()
	require.Len(t, e.activities, 1)
	assert.Contains(t, e.activities[0].(fleet.ActivityTypeFailedServiceNowSync).Error, "invalid data source [Fleet]")
}

func testDeletedHost(t *testing.T, e *env) {
	h := e.host("host-a", "", "uuid-a", "darwin")
	e.sync()
	ci := e.linkedCI(h)
	require.NotEmpty(t, ci)

	require.NoError(t, e.ds.DeleteHost(t.Context(), h.ID))
	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.writes)
	require.Len(t, e.sn.all("cmdb_ci"), 1, "a deleted host's CI is left alone")

	// The same hardware enrolling again has the same UUID, which is the key
	// ServiceNow matches on, even after its name changed.
	again := e.host("host-a-reinstalled", "", "uuid-a", "darwin")
	e.sync()
	require.Len(t, e.sn.all("cmdb_ci"), 1)
	assert.Equal(t, ci, e.linkedCI(again))
}

func testSharedCI(t *testing.T, e *env) {
	// Two machines with no serial number and the same name look the same to ServiceNow.
	first := e.host("localhost", "", "uuid-1", "ubuntu")
	second := e.host("localhost", "", "uuid-2", "ubuntu")
	e.sync()
	require.Len(t, e.sn.all("cmdb_ci"), 1)
	assert.NotEmpty(t, e.linkedCI(first))
	assert.Empty(t, e.linkedCI(second))
	e.sync()
	assert.Empty(t, e.linkedCI(second), "the second host still doesn't overwrite the first one's CI")

	// The same serial number on two hosts is one machine enrolled twice: the enrollment seen last gets the CI.
	old := e.host("mac-old-enrollment", "SERIAL-M", "uuid-3", "darwin")
	e.sync()
	ci := e.linkedCI(old)
	require.NotEmpty(t, ci)
	e.now = e.now.Add(time.Hour)
	current := e.host("mac-new-enrollment", "SERIAL-M", "uuid-4", "darwin")
	e.sql(`UPDATE hosts SET computer_name = 'mac-old-enrollment-renamed' WHERE id = ?`, old.ID)
	e.sync()
	require.Len(t, e.sn.all("cmdb_ci"), 2)
	assert.Equal(t, ci, e.linkedCI(current))
	assert.Equal(t, "mac-new-enrollment", e.sn.find("cmdb_ci", "serial_number", "SERIAL-M")["name"])
}

func testReferences(t *testing.T, e *env) {
	marketingName := fleet.AppleHardwareModelsToMarketingNames["MacBookPro18,1"]
	require.NotEmpty(t, marketingName)

	e.sn.fields[tableModelAlias] = []string{"sys_id", "u_manufacturer", "u_fleet_model", "u_model"}
	idpUser := e.sn.insert(tableUser, map[string]string{fieldIdPUserID: "00u1abcd2EFGH3ijk4x5", "email": "ana@example.com"})
	emailUser := e.sn.insert(tableUser, map[string]string{"email": "Bo@example.com"})
	engineering := e.sn.insert(tableDepartment, map[string]string{"name": "Engineering"})
	apple := e.sn.insert(tableCompany, map[string]string{"name": "Apple"})
	dell := e.sn.insert(tableCompany, map[string]string{"name": "Dell Inc."})
	aliased := e.sn.insert(tableModel, map[string]string{"name": "Dell Latitude 7420"})
	exact := e.sn.insert(tableModel, map[string]string{"name": marketingName})
	unmapped := e.sn.insert(tableModel, map[string]string{"name": unmappedModel})
	e.sn.insert(tableModelAlias, map[string]string{"u_manufacturer": "Dell Inc.", "u_fleet_model": "Latitude 7420", "u_model": aliased})
	e.sn.insert(classComputer, map[string]string{"name": "kept", "serial_number": "SERIAL-C", "assigned_to": "someone-else"})
	modelsBefore := len(e.sn.all(tableModel))

	mac := e.host("ana-mac", "SERIAL-A", "uuid-a", "darwin")
	e.sql(`UPDATE hosts SET hardware_vendor = 'Apple Inc.', hardware_model = 'MacBookPro18,1' WHERE id = ?`, mac.ID)
	scimUser, err := e.ds.CreateScimUser(t.Context(), &fleet.ScimUser{
		UserName: "ana@example.com", ExternalID: new("00u1abcd2EFGH3ijk4x5"), Department: new("Engineering"),
	})
	require.NoError(t, err)
	_, err = e.ds.SetOrUpdateHostSCIMUserMapping(t.Context(), mac.ID, scimUser)
	require.NoError(t, err)

	dellHost := e.host("bo-dell", "SERIAL-B", "uuid-b", "windows")
	e.sql(`UPDATE hosts SET hardware_vendor = 'Dell Inc.', hardware_model = 'Latitude 7420' WHERE id = ?`, dellHost.ID)
	_, err = e.ds.SetOrUpdateCustomHostDeviceMapping(t.Context(), dellHost.ID, "bo@example.com", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)

	unknown := e.host("kept", "SERIAL-C", "uuid-c", "windows")
	e.sql(`UPDATE hosts SET hardware_vendor = 'Acme', hardware_model = 'Model X' WHERE id = ?`, unknown.ID)

	e.sync()

	macCI := e.sn.find("cmdb_ci", "name", "ana-mac")
	assert.Equal(t, idpUser, macCI["assigned_to"])
	assert.Equal(t, engineering, macCI["department"])
	assert.Equal(t, apple, macCI["manufacturer"])
	assert.Equal(t, exact, macCI["model_id"])

	dellCI := e.sn.find("cmdb_ci", "name", "bo-dell")
	assert.Equal(t, emailUser, dellCI["assigned_to"])
	assert.Equal(t, dell, dellCI["manufacturer"])
	assert.Equal(t, aliased, dellCI["model_id"])

	// With no match, a reference is left out of the write. Fleet never clears
	// Assigned to, and never sends a name ServiceNow can't resolve.
	keptCI := e.sn.find("cmdb_ci", "name", "kept")
	assert.Equal(t, "someone-else", keptCI["assigned_to"])
	assert.Empty(t, keptCI["manufacturer"])
	assert.Equal(t, unmapped, keptCI["model_id"])
	assert.Len(t, e.sn.all(tableModel), modelsBefore, "Fleet never creates models")
}

func testSoftwareNames(t *testing.T, e *env) {
	// macOS reports these two system apps with a display name of one left-to-right mark.
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h,
		fleet.Software{Name: "\u200e", Version: "1.0", Source: "apps", BundleIdentifier: "com.apple.MediaRemoteUI"},
		fleet.Software{Name: "\u200e", Version: "1.0", Source: "apps", BundleIdentifier: "com.apple.MediaRemoteUIService"},
		fleet.Software{Name: "\u200e", Version: "2.0", Source: "programs"},
		fleet.Software{Name: "Zoom", Version: "6.2.0", Source: "apps", BundleIdentifier: "us.zoom.xos"})

	e.sync()

	installs := e.installs(e.linkedCI(h))
	require.Len(t, installs, 3, "an entry with no visible name and no bundle identifier can't be named, so it isn't sent")
	assert.Contains(t, installs, "com.apple.MediaRemoteUI 1.0")
	assert.Contains(t, installs, "com.apple.MediaRemoteUIService 1.0")
	assert.Contains(t, installs, "Zoom 6.2.0")
}

func testSoftware(t *testing.T, e *env) {
	opened := e.now.Add(-48 * time.Hour)
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps", BundleIdentifier: "us.zoom.xos", LastOpenedAt: &opened}
	chrome := fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps", Vendor: "Google LLC"}
	e.software(h, zoom, chrome,
		// The same name and version from another source is the same installation to ServiceNow.
		fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "programs"},
		fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})

	e.sync()

	ci := e.linkedCI(h)
	installs := e.installs(ci)
	require.Len(t, installs, 3)
	for _, install := range installs {
		assert.Equal(t, "true", install["active"])
		assert.Equal(t, externalsvc.ServiceNowDiscoverySource, install["discovery_source"])
		assert.NotEmpty(t, install["last_scanned"])
	}
	assert.Equal(t, opened.Format(dateFormat), installs["zoom.us 6.2.0"]["last_used"])
	assert.Equal(t, "us.zoom.xos", installs["zoom.us 6.2.0"]["u_bundle_identifier"])
	assert.Equal(t, "Google LLC", installs["Google Chrome 131.0"]["publisher"])
	assert.Empty(t, installs["jq 1.7"]["publisher"])
	assert.Empty(t, installs["jq 1.7"]["last_used"])

	assert.NotEqual(t, fakeWriteTime, e.sn.find("cmdb_ci", "sys_id", ci)["last_discovered"],
		"writing software keeps the computer's last discovered time at when Fleet last saw the host")

	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.writes, "unchanged software isn't sent again")

	// An upgrade and an uninstall: the new version is added and the records
	// for what's gone are deleted. Records another source wrote are kept.
	e.sn.insert(tableSoftware, map[string]string{
		"installed_on": ci, "display_name": "Legacy Agent", "version": "1.0", "active": "true", "discovery_source": "SCCM",
	})
	zoom.Version = "6.3.0"
	e.software(h, zoom, chrome)
	e.sync()

	installs = e.installs(ci)
	require.Len(t, installs, 3)
	assert.Contains(t, installs, "zoom.us 6.3.0")
	assert.Contains(t, installs, "Google Chrome 131.0")
	assert.Contains(t, installs, "Legacy Agent 1.0")
	assert.ElementsMatch(t, []string{"zoom.us 6.2.0", "jq 1.7"}, e.sn.deletes)
	require.Len(t, e.sn.writes, 1)
	require.Len(t, e.sn.writes[0].related, 1, "only the new version is written")
	assert.Equal(t, "6.3.0", e.sn.writes[0].related[0]["version"])

	// A host that reports no software (it just enrolled again) isn't taken to have uninstalled everything.
	e.sn.resetLog()
	e.software(h)
	e.sync()
	assert.Empty(t, e.sn.deletes)
	assert.Len(t, e.installs(ci), 3)
}

func testSoftwareLastUsed(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	opened := e.now.Add(-72 * time.Hour)
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps", LastOpenedAt: &opened}
	chrome := fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps", LastOpenedAt: &opened}
	e.software(h, zoom, chrome)
	e.sync()

	e.sn.resetLog()
	e.now = e.now.Add(24 * time.Hour)
	reopened := e.now.Add(-time.Minute)
	zoom.LastOpenedAt = &reopened
	e.software(h, zoom, chrome)
	e.sync()

	require.Len(t, e.sn.writes, 1)
	require.Len(t, e.sn.writes[0].related, 1)
	assert.Equal(t, "zoom.us", e.sn.writes[0].related[0]["display_name"])
	assert.Equal(t, reopened.Format(dateFormat), e.installs(e.linkedCI(h))["zoom.us 6.2.0"]["last_used"])
	assert.Equal(t, 1, e.sn.reads[tableSoftware], "only the check that the table exists: last used comes from Fleet's own data")
}

func testNoSoftwareTable(t *testing.T, e *env) {
	delete(e.sn.fields, tableSoftware)
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h, fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"})

	e.sync()

	require.Len(t, e.sn.all("cmdb_ci"), 1)
	assert.Empty(t, e.activities)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testDeleteRefused(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	e.software(h, zoom, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.sync()

	e.sn.denyDelete = true
	e.software(h, zoom)
	e.sync()
	require.Len(t, e.activities, 1)
	assert.Contains(t, e.activities[0].(fleet.ActivityTypeFailedServiceNowSync).Error, "sam_developer")

	e.sn.denyDelete = false
	e.sync()
	assert.Equal(t, []string{"jq 1.7"}, e.sn.deletes, "the delete is retried once the role is granted")
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testConnectionChange(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.sync()
	first := e.linkedCI(h)
	require.NotEmpty(t, first)

	// CI IDs belong to the instance they came from, so a new URL starts over.
	other := newFakeServiceNow(t)
	e.connect(&fleet.ServiceNowIntegration{URL: other.URL, APIKey: fakeAPIKey})
	e.sync()
	require.Len(t, other.all("cmdb_ci"), 1)
	assert.Equal(t, other.all("cmdb_ci")[0]["sys_id"], e.linkedCI(h))
	assert.Equal(t, other.URL, e.status().URL)

	e.connect(nil)
	e.sync()
	assert.Empty(t, e.linkedCI(h))
	_, err := e.ds.ServiceNowSyncStatus(t.Context())
	assert.True(t, fleet.IsNotFound(err))
}

func TestDue(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	r := &run{start: start}
	host := func(id uint, syncedAgo, seenAgo time.Duration) *computer {
		c := newComputer(&fleet.ServiceNowHost{ID: id, SeenTime: start.Add(-seenAgo)})
		c.host.ExternalID, c.host.Checksum, c.host.SyncedAt = new("ci"), c.checksum, new(start.Add(-syncedAgo))
		return c
	}

	assert.True(t, r.due(newComputer(&fleet.ServiceNowHost{ID: 1})), "never sent")
	changed := host(1, time.Hour, time.Minute)
	changed.host.Checksum = []byte("other")
	assert.True(t, r.due(changed))

	assert.False(t, r.due(host(1, 2*time.Hour, time.Minute)), "checked in, but it isn't this host's hour")
	assert.True(t, r.due(host(10, 2*time.Hour, time.Minute)), "checked in, and 10:00 UTC is host 10's hour")
	assert.False(t, r.due(host(10, 30*time.Minute, time.Minute)), "already written this hour")
	assert.False(t, r.due(host(10, 30*time.Hour, 31*time.Hour)), "hasn't checked in since the last write")
	assert.True(t, r.due(host(1, 26*time.Hour, time.Minute)), "missed its hour, so it's caught up")
}

func TestClaims(t *testing.T) {
	now := time.Now()
	linked := claim{hostID: 1, seen: now.Add(-time.Hour), linked: true}
	unseen := claim{hostID: 2, seen: now}
	assert.True(t, unseen.yieldsTo(linked), "the host already on the CI keeps it")
	assert.False(t, linked.yieldsTo(unseen))

	linked.serial, unseen.serial = "SERIAL", "serial"
	assert.True(t, linked.yieldsTo(unseen), "one machine enrolled twice: the enrollment seen last gets the CI")
	assert.False(t, unseen.yieldsTo(linked))

	first, second := claim{hostID: 1, seen: now}, claim{hostID: 2, seen: now}
	assert.True(t, second.yieldsTo(first))
	assert.False(t, first.yieldsTo(second))

	// Hosts in pages that run at the same time can't both write one CI.
	r := &run{claimed: map[string]uint{}}
	assert.True(t, r.reserve(1, "ci"))
	assert.True(t, r.reserve(1, "ci"), "the software pass claims it again for the same host")
	assert.False(t, r.reserve(2, "ci"))
	assert.True(t, r.reserve(2, "other-ci"))
}

func TestInstallDiffers(t *testing.T) {
	long := "/System/Library/PrivateFrameworks/UniversalAccess.framework/Versions/A/Resources/AXVisualSupportAgent.app"
	i := &install{name: "AXVisualSupportAgent", version: "1.0", publisher: "Apple", location: long}
	stored := func(location, publisher string) map[string]string {
		return map[string]string{"active": "true", "install_location": location, "publisher": publisher}
	}
	assert.False(t, i.differs(stored(long, "Apple"), time.Now()))
	assert.False(t, i.differs(stored(long[:100], "Apple"), time.Now()), "ServiceNow cut the location to the field's length")
	assert.True(t, i.differs(stored("/Applications/AXVisualSupportAgent.app", "Apple"), time.Now()))
	assert.True(t, i.differs(stored(long, "App"), time.Now()), "too short to be a cut value")
	assert.True(t, i.differs(map[string]string{"active": "false", "install_location": long, "publisher": "Apple"}, time.Now()))
}

func TestUsableSerial(t *testing.T) {
	for _, placeholder := range []string{"", " ", "0", "Default string", "To Be Filled By O.E.M.", "System Serial Number", "none"} {
		assert.Empty(t, usableSerial(placeholder), placeholder)
	}
	assert.Equal(t, "C02XK1ABCDEF", usableSerial(" C02XK1ABCDEF "))
}
