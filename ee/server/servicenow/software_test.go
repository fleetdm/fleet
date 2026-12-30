package servicenow

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testSoftwareInstalls(t *testing.T, ds *mysql.Datastore) {
	runCase(t, ds, "FieldMapping", testSoftwareInstallsFieldMapping)
	runCase(t, ds, "UnchangedNotSentAgain", testSoftwareInstallsUnchanged)
	runCase(t, ds, "OldVersionsAndUninstalledDeleted", testSoftwareInstallsDeleted)
	runCase(t, ds, "EmptyInventoryDeletesNothing", testSoftwareInstallsEmptyInventory)
	runCase(t, ds, "InvisibleNamesUseBundleID", testSoftwareInstallsInvisibleNames)
	runCase(t, ds, "LastUsedSentWithoutReadingServiceNow", testSoftwareInstallsLastUsed)
	runCase(t, ds, "LastUsedReportedLateStillSent", testSoftwareInstallsLateLastUsed)
	runCase(t, ds, "InventoryDuringSyncSentNextRun", testSoftwareInstallsInventoryDuringSync)
	runCase(t, ds, "OtherSourceTakenOverNeverDeleted", testSoftwareInstallsOtherSource)
	runCase(t, ds, "SkippedWithoutSoftwareTable", testSoftwareInstallsWithoutTable)
	runCase(t, ds, "WaitsForDeletedComputerThenSendsAll", testSoftwareInstallsDeletedComputer)
	runCase(t, ds, "RecreatedComputerGetsSoftwareAgain", testSoftwareInstallsRecreatedComputer)
	runCase(t, ds, "SameNameHostsInSeparateRequests", testSoftwareInstallsSameNameHosts)
	runCase(t, ds, "LargeHostSplitAcrossRequests", testSoftwareInstallsSplit)
	runCase(t, ds, "HostsReadInGroups", testSoftwareInstallsHostGroups)

	t.Run("Rejections", func(t *testing.T) {
		runCase(t, ds, "UnreadableTableFailsSyncNamingRole", testSoftwareInstallsUnreadableTable)
		runCase(t, ds, "RefusedDeleteFailsSyncAndIsRetried", testSoftwareInstallsRefusedDelete)
		runCase(t, ds, "RefusedDeleteDoesNotSkipOtherHosts", testSoftwareInstallsRefusedDeleteOtherHosts)
		runCase(t, ds, "RejectedInstallRetriedWithoutFailingSync", testSoftwareInstallsRejected)
		runCase(t, ds, "IgnoredFilterFailsSyncDeletesNothing", testSoftwareInstallsIgnoredFilter)
	})
}

// software replaces the host's software inventory. Fleet stamps an inventory
// to the second, so the clock moves forward to tell it from the sync before it.
func (e *env) software(h *fleet.Host, software ...fleet.Software) {
	_, err := e.ds.UpdateHostSoftware(e.t.Context(), h.ID, software)
	require.NoError(e.t, err)
	e.clock.AddTime(time.Minute)
	e.sql(`INSERT INTO host_updates (host_id, software_updated_at) VALUES (?, ?)
		ON DUPLICATE KEY UPDATE software_updated_at = VALUES(software_updated_at)`, h.ID, e.clock.Now())
}

func (e *env) installedPath(h *fleet.Host, name, path string) {
	e.sql(`INSERT INTO host_software_installed_paths (host_id, software_id, installed_path)
		SELECT hs.host_id, hs.software_id, ?
		FROM host_software hs
		JOIN software s ON s.id = hs.software_id
		WHERE hs.host_id = ? AND s.name = ?`, path, h.ID, name)
}

// Fleet stamps software it first sees with the database's time, so tests set it.
func (e *env) installedAt(h *fleet.Host, name, source string, at *time.Time) {
	e.sql(`UPDATE host_software hs JOIN software s ON s.id = hs.software_id
		SET hs.last_installed_at = ?
		WHERE hs.host_id = ? AND s.name = ? AND s.source = ?`, at, h.ID, name, source)
}

func testSoftwareInstallsFieldMapping(t *testing.T, e *env) {
	opened := e.clock.Now().Add(-48 * time.Hour)
	installed := e.clock.Now().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	later := installed.Add(24 * time.Hour)
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h,
		fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps", BundleIdentifier: "us.zoom.xos", LastOpenedAt: &opened},
		fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps", Vendor: "Google LLC"},
		// The same name and version from another source is the same installation to ServiceNow.
		fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "programs"},
		fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.installedPath(h, "zoom.us", "/Users/ana/Applications/zoom.us.app")
	e.installedPath(h, "zoom.us", "/Applications/zoom.us.app")
	e.installedAt(h, "zoom.us", "apps", &installed)
	e.installedAt(h, "Google Chrome", "apps", &later)
	e.installedAt(h, "Google Chrome", "programs", &installed)
	// Software that was in Fleet before it recorded when it first saw it.
	e.installedAt(h, "jq", "homebrew_packages", nil)

	e.sync()

	ci := e.linked()[h.ID]
	require.NotEmpty(t, ci)
	installs := e.sn.softwareInstalls(ci)
	require.Len(t, installs, 3, "one record per name and version")
	assert.Equal(t, map[string]string{
		"sys_id":           installs["zoom.us 6.2.0"]["sys_id"],
		"installed_on":     ci,
		"display_name":     "zoom.us",
		"version":          "6.2.0",
		"active":           "true",
		"discovery_source": externalsvc.ServiceNowDiscoverySource,
		"last_used":        opened.Format(syncDateFormat),
		"last_scanned":     e.clock.Now().Add(-2 * time.Minute).Format(syncDateFormat),
		"install_location": "/Applications/zoom.us.app",
		"install_date":     installed.Format(syncTimeFormat),
	}, installs["zoom.us 6.2.0"], "the guide's field mapping, and nothing else")
	assert.Equal(t, "Google LLC", installs["Google Chrome 131.0"]["publisher"])
	assert.Equal(t, installed.Format(syncTimeFormat), installs["Google Chrome 131.0"]["install_date"],
		"the earliest of the rows that are one installation")
	// A field Fleet has no value for is left out.
	assert.NotContains(t, installs["jq 1.7"], "publisher")
	assert.NotContains(t, installs["jq 1.7"], "last_used")
	assert.NotContains(t, installs["jq 1.7"], "install_date")
	assert.Equal(t, "true", installs["jq 1.7"]["active"])
	assert.NotEqual(t, fakeWriteTime, e.sn.ci("sys_id", ci)["last_discovered"],
		"a software write carries the time Fleet last saw the host")
	assert.Empty(t, e.activities)
}

func testSoftwareInstallsUnchanged(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	jq := fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"}
	e.software(h, zoom, jq)
	e.installedPath(h, "zoom.us", "/Applications/zoom.us.app")
	e.sync()

	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.sentSoftwareInstalls())
	assert.Empty(t, e.sn.written())

	// The host sends the same software inventory again. It's compared in Fleet, without reading ServiceNow.
	e.sn.resetLog()
	e.software(h, zoom, jq)
	e.installedPath(h, "zoom.us", "/Applications/zoom.us.app")
	e.sync()
	assert.Empty(t, e.sn.sentSoftwareInstalls())
	assert.Equal(t, 1, e.sn.readCount(softwareInstallsTable), "only the check that the table exists")
}

func testSoftwareInstallsDeleted(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	chrome := fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps"}
	e.software(h, zoom, chrome, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.sync()
	ci := e.linked()[h.ID]

	e.sn.resetLog()
	zoom.Version = "6.3.0"
	e.software(h, zoom, chrome)
	e.sync()

	installs := e.sn.softwareInstalls(ci)
	require.Len(t, installs, 2)
	assert.Contains(t, installs, "zoom.us 6.3.0")
	assert.Contains(t, installs, "Google Chrome 131.0")
	assert.ElementsMatch(t, []string{"zoom.us 6.2.0", "jq 1.7"}, e.sn.deleted())
	assert.Equal(t, [][]string{{"zoom.us 6.3.0"}}, e.sn.sentSoftwareInstalls(), "only the new version is written")
	assert.Empty(t, e.sn.written(), "the computer isn't written again for a software change")
}

func testSoftwareInstallsEmptyInventory(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h,
		fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"},
		fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.sync()
	ci := e.linked()[h.ID]

	// A host that just enrolled again has no software in Fleet until its first
	// inventory arrives. That isn't taken as everything being uninstalled.
	e.sn.resetLog()
	e.software(h)
	e.sync()
	assert.Empty(t, e.sn.deleted())
	assert.Len(t, e.sn.softwareInstalls(ci), 2)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testSoftwareInstallsInvisibleNames(t *testing.T, e *env) {
	// macOS reports these two system apps with a display name of one left-to-right mark.
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h,
		fleet.Software{Name: "\u200e", Version: "1.0", Source: "apps", BundleIdentifier: "com.apple.MediaRemoteUI"},
		fleet.Software{Name: "\u200e", Version: "1.0", Source: "apps", BundleIdentifier: "com.apple.MediaRemoteUIService"},
		fleet.Software{Name: "\u200e", Version: "2.0", Source: "programs"},
		fleet.Software{Name: "Zoom", Version: "6.2.0", Source: "apps", BundleIdentifier: "us.zoom.xos"})

	e.sync()

	installs := e.sn.softwareInstalls(e.linked()[h.ID])
	require.Len(t, installs, 3, "an entry with no visible name and no bundle identifier can't be named, so it isn't sent")
	assert.Contains(t, installs, "com.apple.MediaRemoteUI 1.0")
	assert.Contains(t, installs, "com.apple.MediaRemoteUIService 1.0")
	assert.Contains(t, installs, "Zoom 6.2.0")
}

func testSoftwareInstallsLastUsed(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	opened := e.clock.Now().Add(-72 * time.Hour)
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps", LastOpenedAt: &opened}
	chrome := fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps", LastOpenedAt: &opened}
	e.software(h, zoom, chrome)
	e.sync()

	e.sn.resetLog()
	e.clock.AddTime(24 * time.Hour)
	reopened := e.clock.Now().Add(-time.Minute)
	zoom.LastOpenedAt = &reopened
	e.software(h, zoom, chrome)
	e.sync()

	assert.Equal(t, [][]string{{"zoom.us 6.2.0"}}, e.sn.sentSoftwareInstalls())
	assert.Equal(t, reopened.Format(syncDateFormat), e.sn.softwareInstalls(e.linked()[h.ID])["zoom.us 6.2.0"]["last_used"])
	assert.Equal(t, 1, e.sn.readCount(softwareInstallsTable), "only the check that the table exists: last used comes from Fleet's own data")

	// Fleet looks at a host's software again only after the host sends a new
	// software inventory, so an app opened a minute ago waits for the next one.
	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.sentSoftwareInstalls())
}

func testSoftwareInstallsLateLastUsed(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	opened := e.clock.Now().Add(-72 * time.Hour)
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps", LastOpenedAt: &opened}
	e.software(h, zoom)

	// The host is offline for two days. Its last inventory is synced on the
	// second day, after the app was opened again on the first.
	e.clock.AddTime(24 * time.Hour)
	reopened := e.clock.Now()
	e.clock.AddTime(24 * time.Hour)
	e.sync()

	zoom.LastOpenedAt = &reopened
	e.software(h, zoom)
	e.sync()
	assert.Equal(t, reopened.Format(syncDateFormat), e.sn.softwareInstalls(e.linked()[h.ID])["zoom.us 6.2.0"]["last_used"])
}

func testSoftwareInstallsInventoryDuringSync(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	jq := fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"}
	e.software(h, zoom)
	e.sync()

	// The host sends another inventory while the one before it is being written.
	e.software(h, zoom, jq)
	e.sn.set(func() {
		e.sn.onWrite = func() {
			e.sn.onWrite = nil
			e.software(h, zoom, jq, fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps"})
		}
	})
	e.sync()
	ci := e.linked()[h.ID]
	require.Len(t, e.sn.softwareInstalls(ci), 2)

	e.sync()
	assert.Len(t, e.sn.softwareInstalls(ci), 3)
}

func testSoftwareInstallsOtherSource(t *testing.T, e *env) {
	var ci string
	e.sn.set(func() {
		ci = e.sn.insert(hostComputerClass, map[string]string{"name": "host-a", "serial_number": "SERIAL-A"})["sys_id"]
		for _, install := range []map[string]string{
			{"display_name": "Zoom.us", "version": "6.2.0", "active": "true"},
			{"display_name": "jq", "version": "1.7", "active": "false"},
			{"display_name": "Legacy Agent", "version": "1.0", "active": "true"},
		} {
			install["installed_on"], install["discovery_source"] = ci, "SCCM"
			e.sn.insert(softwareInstallsTable, install)
		}
	})
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	e.software(h, zoom, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})

	e.sync()

	require.Equal(t, ci, e.linked()[h.ID])
	installs := e.sn.softwareInstalls(ci)
	require.Len(t, installs, 3, "existing records are updated, not duplicated")
	// Fleet takes over a record for software it sees installed, even one with
	// nothing to change. Names match regardless of letter case.
	assert.Equal(t, externalsvc.ServiceNowDiscoverySource, installs["zoom.us 6.2.0"]["discovery_source"])
	assert.Equal(t, externalsvc.ServiceNowDiscoverySource, installs["jq 1.7"]["discovery_source"])
	assert.Equal(t, "true", installs["jq 1.7"]["active"])
	assert.Equal(t, "SCCM", installs["Legacy Agent 1.0"]["discovery_source"])

	e.software(h, zoom)
	e.sync()
	assert.Equal(t, []string{"jq 1.7"}, e.sn.deleted())
	installs = e.sn.softwareInstalls(ci)
	assert.Contains(t, installs, "zoom.us 6.2.0")
	assert.Contains(t, installs, "Legacy Agent 1.0", "a record another source wrote last is never deleted")
}

func testSoftwareInstallsWithoutTable(t *testing.T, e *env) {
	// An instance without Software Asset Management has no software installation table.
	e.sn.set(func() { delete(e.sn.fields, softwareInstallsTable) })
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h, fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"})

	e.sync()

	require.Len(t, e.sn.cis(), 1)
	assert.Contains(t, e.linked(), h.ID)
	assert.Empty(t, e.sn.sentSoftwareInstalls())
	assert.Empty(t, e.activities)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testSoftwareInstallsUnreadableTable(t *testing.T, e *env) {
	e.sn.set(func() { e.sn.unreadable[softwareInstallsTable] = true })
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h,
		fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"},
		fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})

	e.sync()
	ci := e.linked()[h.ID]
	require.NotEmpty(t, ci, "computers don't need the software table")
	assert.Empty(t, e.sn.softwareInstalls(ci))
	require.Len(t, e.activities, 1)
	assert.Contains(t, e.failure(0), "sam_developer")
	assert.Contains(t, e.failure(0), softwareInstallsTable)

	e.sn.set(func() { e.sn.unreadable[softwareInstallsTable] = false })
	e.sync()
	assert.Len(t, e.sn.softwareInstalls(ci), 2)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testSoftwareInstallsRefusedDelete(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	e.software(h, zoom, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.sync()
	ci := e.linked()[h.ID]

	e.sn.set(func() { e.sn.denyDelete = true })
	e.software(h, zoom)
	e.sync()
	require.Len(t, e.activities, 1)
	assert.Contains(t, e.failure(0), "sam_developer")
	assert.Len(t, e.sn.softwareInstalls(ci), 2)

	e.sn.set(func() { e.sn.denyDelete = false })
	e.sync()
	assert.Equal(t, []string{"jq 1.7"}, e.sn.deleted(), "the delete is retried once the role is granted")
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testSoftwareInstallsDeletedComputer(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	e.software(h, zoom)
	e.sync()
	first := e.linked()[h.ID]
	require.Len(t, e.sn.softwareInstalls(first), 1)

	// The host's computer record is deleted in ServiceNow. Sending its software
	// now would create the record again with only a name and a serial number,
	// so the software waits for the host's next computer write.
	e.sn.set(func() { e.sn.delete(first) })
	e.sn.resetLog()
	e.software(h, zoom, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.sync()
	assert.Empty(t, e.sn.sentSoftwareInstalls())
	assert.Empty(t, e.sn.cis())
	assert.Empty(t, e.activities)

	// That write creates a new record, and the software that waited is sent to it in the same run.
	e.sql(`UPDATE hosts SET os_version = 'macOS 15.2' WHERE id = ?`, h.ID)
	e.sync()
	second := e.linked()[h.ID]
	require.NotEqual(t, first, second)
	assert.Len(t, e.sn.softwareInstalls(second), 2)

	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.sentSoftwareInstalls())
}

func testSoftwareInstallsRecreatedComputer(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.software(h, fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"})
	e.sync()
	first := e.linked()[h.ID]
	require.Len(t, e.sn.softwareInstalls(first), 1)

	// The host's software doesn't change, so its inventory never makes it due:
	// only its link to a new record does, from the run after the computer
	// write. That run's attempt is refused.
	e.sn.set(func() {
		e.sn.delete(first)
		e.sn.rejectSoftwareInstall = "zoom.us"
	})
	e.sql(`UPDATE hosts SET os_version = 'macOS 15.2' WHERE id = ?`, h.ID)
	e.sync()
	second := e.linked()[h.ID]
	require.NotEqual(t, first, second)
	e.sync()
	assert.Empty(t, e.sn.softwareInstalls(second))

	e.sn.set(func() { e.sn.rejectSoftwareInstall = "" })
	e.sync()
	assert.Len(t, e.sn.softwareInstalls(second), 1, "retried until the new computer has the host's software")
}

func testSoftwareInstallsSameNameHosts(t *testing.T, e *env) {
	// Two hosts with the same computer name. ServiceNow rejects two computers
	// with one name in the same request, and a software write names the computer.
	a := e.host("shared-name", "SERIAL-A", "uuid-a", "darwin")
	b := e.host("shared-name", "SERIAL-B", "uuid-b", "darwin")
	e.software(a, fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"})
	e.software(b, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})

	e.sync()

	linked := e.linked()
	require.NotEqual(t, linked[a.ID], linked[b.ID])
	assert.Contains(t, e.sn.softwareInstalls(linked[a.ID]), "zoom.us 6.2.0")
	assert.Contains(t, e.sn.softwareInstalls(linked[b.ID]), "jq 1.7")
	assert.Len(t, e.sn.sentSoftwareInstalls(), 2, "each host's software goes in its own request")
	assert.Empty(t, e.activities)

	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.sentSoftwareInstalls(), "both hosts' software was saved as sent")
}

func testSoftwareInstallsSplit(t *testing.T, e *env) {
	big := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	small := e.host("host-b", "SERIAL-B", "uuid-b", "darwin")
	software := make([]fleet.Software, softwareInstallsPerRequest+20)
	for i := range software {
		software[i] = fleet.Software{Name: fmt.Sprintf("app-%d", i), Version: "1.0", Source: "apps"}
	}
	e.software(big, software...)
	e.software(small, software[:10]...)

	e.sync()

	sent := e.sn.sentSoftwareInstalls()
	require.Len(t, sent, 2)
	assert.Len(t, sent[0], softwareInstallsPerRequest)
	assert.Len(t, sent[1], 30, "the rest of the first host and the second host share a request")
	assert.Len(t, e.sn.softwareInstalls(e.linked()[big.ID]), softwareInstallsPerRequest+20)
	assert.Len(t, e.sn.softwareInstalls(e.linked()[small.ID]), 10)
}

func testSoftwareInstallsRejected(t *testing.T, e *env) {
	bad := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	good := e.host("host-b", "SERIAL-B", "uuid-b", "darwin")
	e.software(bad, fleet.Software{Name: "broken", Version: "1.0", Source: "apps"})
	e.software(good, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.sn.set(func() { e.sn.rejectSoftwareInstall = "broken" })

	e.sync()
	linked := e.linked()
	assert.Len(t, e.sn.softwareInstalls(linked[good.ID]), 1, "one host's rejected software doesn't hold back another's")
	assert.Empty(t, e.sn.softwareInstalls(linked[bad.ID]))
	assert.Empty(t, e.activities)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)

	// It's sent again on the next run, without a new software inventory from the
	// host. It's then the only record of the run, which still isn't a failed sync.
	e.sn.resetLog()
	e.sync()
	assert.Equal(t, [][]string{{"broken 1.0"}}, e.sn.sentSoftwareInstalls())
	assert.Empty(t, e.activities)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)

	e.sn.set(func() { e.sn.rejectSoftwareInstall = "" })
	e.sync()
	assert.Len(t, e.sn.softwareInstalls(linked[bad.ID]), 1)
}

func testSoftwareInstallsIgnoredFilter(t *testing.T, e *env) {
	a := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	b := e.host("host-b", "SERIAL-B", "uuid-b", "darwin")
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	e.software(a, zoom, fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"})
	e.software(b, fleet.Software{Name: "Google Chrome", Version: "131.0", Source: "apps"})
	e.sync()

	// With the filter dropped, another computer's records come back, and they look uninstalled.
	e.sn.set(func() { e.sn.ignoreFilter[softwareInstallsTable] = true })
	e.software(a, zoom)
	e.sync()

	assert.Contains(t, e.failure(0), "ignored a filter")
	assert.Empty(t, e.sn.deleted())
	assert.Len(t, e.sn.softwareInstalls(e.linked()[b.ID]), 1)
}

func testSoftwareInstallsRefusedDeleteOtherHosts(t *testing.T, e *env) {
	zoom := fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"}
	jq := fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"}
	// More hosts than are read from Fleet at once, so the last one's software
	// is written after the first one's delete is refused.
	hosts := make([]*fleet.Host, softwareInstallsHostsPerRead+1)
	for i := range hosts {
		hosts[i] = e.host(fmt.Sprintf("host-%d", i), fmt.Sprintf("SERIAL-%d", i), fmt.Sprintf("uuid-%d", i), "darwin")
		e.software(hosts[i], zoom, jq)
	}
	e.sync()
	first, last := hosts[0], hosts[len(hosts)-1]

	e.sn.set(func() { e.sn.denyDelete = true })
	for _, h := range hosts[:len(hosts)-1] {
		e.software(h, zoom)
	}
	slack := fleet.Software{Name: "Slack", Version: "4.41", Source: "apps"}
	e.software(last, zoom, jq, slack)
	e.sync()

	require.Len(t, e.activities, 1)
	assert.Contains(t, e.failure(0), "sam_developer")
	assert.Contains(t, e.sn.softwareInstalls(e.linked()[last.ID]), "Slack 4.41", "a refused delete doesn't skip the hosts after it")
	assert.Len(t, e.sn.softwareInstalls(e.linked()[first.ID]), 2)
	e.sn.set(func() { assert.Equal(t, 1, e.sn.refused, "the run stops deleting at the first refusal") })

	e.sn.set(func() { e.sn.denyDelete = false })
	e.sync()
	assert.Len(t, e.sn.deleted(), len(hosts)-1, "every delete is retried once the role is granted")
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testSoftwareInstallsHostGroups(t *testing.T, e *env) {
	const count = softwareInstallsHostsPerRead + 5
	for i := range count {
		h := e.host(fmt.Sprintf("host-%d", i), fmt.Sprintf("SERIAL-%d", i), fmt.Sprintf("uuid-%d", i), "darwin")
		e.software(h, fleet.Software{Name: "zoom.us", Version: "6.2.0", Source: "apps"})
	}

	e.sync()

	sent := e.sn.sentSoftwareInstalls()
	require.Len(t, sent, 2, "a batch's software is read from Fleet a few hosts at a time, to bound memory")
	assert.Len(t, sent[0], softwareInstallsHostsPerRead)
	assert.Len(t, sent[1], 5)
}

func TestMergeSoftwareInstalls(t *testing.T) {
	opened, reopened := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	rows := []*fleet.ServiceNowHostSoftware{
		{HostID: 1, Name: "Tool", Version: "1.0", Vendor: "Tool Inc", InstalledPath: new("/opt/tool"), LastOpenedAt: &opened},
		{HostID: 1, Name: "tool", Version: "1.0", Vendor: "Acme", InstalledPath: new("/Applications/Tool.app"), LastOpenedAt: &reopened},
		{HostID: 1, Name: "tool", Version: "2.0"},
		{HostID: 2, Name: "tool", Version: "1.0"},
	}
	merged := mergeSoftwareInstalls(rows)
	require.Len(t, merged[1], 2, "one installation per name and version, whatever the letter case")
	require.Len(t, merged[2], 1)
	got := merged[1][softwareInstallKey("tool", "1.0")]
	assert.Equal(t, softwareInstall{
		name: "Tool", version: "1.0", publisher: "Acme", location: "/Applications/Tool.app", lastOpened: &reopened,
	}, *got)

	// Fleet's rows come in no set order, and the fingerprint can't depend on it.
	slices.Reverse(rows)
	assert.Equal(t, softwareInstallsChecksum("ci", merged[1]), softwareInstallsChecksum("ci", mergeSoftwareInstalls(rows)[1]))
	assert.NotEqual(t, softwareInstallsChecksum("ci", merged[1]), softwareInstallsChecksum("other-ci", merged[1]),
		"the same software on another computer has to be sent again")
}

func TestSoftwareInstallDiffers(t *testing.T) {
	long := "/System/Library/PrivateFrameworks/UniversalAccess.framework/Versions/A/Resources/AXVisualSupportAgent.app"
	opened := time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC)
	i := &softwareInstall{name: "AXVisualSupportAgent", version: "1.0", publisher: "Apple", location: long, lastOpened: &opened}
	stored := func(change func(map[string]string)) map[string]string {
		record := map[string]string{
			"active": "true", "discovery_source": externalsvc.ServiceNowDiscoverySource,
			"install_location": long, "publisher": "Apple", "last_used": "2026-12-09",
		}
		change(record)
		return record
	}
	differs := func(change func(map[string]string)) bool { return i.differs(stored(change), time.Now()) }

	assert.False(t, differs(func(map[string]string) {}))
	assert.False(t, differs(func(r map[string]string) { r["install_location"] = long[:100] }), "ServiceNow cut the location to the field's length")
	assert.True(t, differs(func(r map[string]string) { r["install_location"] = "/Applications/AXVisualSupportAgent.app" }))
	assert.True(t, differs(func(r map[string]string) { r["publisher"] = "App" }), "too short to be a cut value")
	assert.True(t, differs(func(r map[string]string) { r["active"] = "false" }))
	assert.True(t, differs(func(r map[string]string) { r["discovery_source"] = "SCCM" }))
	assert.True(t, differs(func(r map[string]string) { r["last_used"] = "2026-12-08" }), "last used is compared by day")
}
