package servicenow

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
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
	clock      *clock.MockClock
	activities []fleet.ActivityDetails
}

func setup(t *testing.T, ds *mysql.Datastore) *env {
	// A fixed time: a host is refreshed in its own hour of the day, so the wall clock would decide which hosts are sent.
	e := &env{t: t, ds: ds, sn: newFakeServiceNow(t), clock: clock.NewMockClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))}
	e.syncer = NewSyncer(ds, func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
		e.activities = append(e.activities, activity)
		return nil
	}, slog.New(slog.DiscardHandler))
	e.syncer.clock = e.clock
	e.connect(e.sn.URL, fakeAPIKey)
	t.Cleanup(func() { e.connect("", "") })
	return e
}

// connect saves the connection the way the API does: the URL in the app
// config and the key in its own row. An empty URL removes it.
func (e *env) connect(url, apiKey string) {
	ctx := context.Background()
	cfg, err := e.ds.AppConfig(ctx)
	require.NoError(e.t, err)
	if url == "" {
		cfg.Integrations.ServiceNow = nil
		require.NoError(e.t, e.ds.DeleteServiceNowIntegration(ctx))
	} else {
		cfg.Integrations.ServiceNow = &fleet.ServiceNowIntegration{URL: url}
		require.NoError(e.t, e.ds.SaveServiceNowAPIKey(ctx, apiKey))
	}
	require.NoError(e.t, e.ds.SaveAppConfig(ctx, cfg))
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
	return test.NewHost(e.t, e.ds, name, "10.0.0.5", uuid+"-key", uuid, e.clock.Now().Add(-time.Minute), func(h *fleet.Host) {
		h.ComputerName, h.HardwareSerial, h.Platform = name, serial, platform
	})
}

// hosts adds many hosts at once, named prefix-0, prefix-1, and so on.
func (e *env) hosts(prefix string, count int) {
	values, args := make([]string, count), make([]any, 0, count*3)
	for i := range count {
		name := fmt.Sprintf("%s-%d", prefix, i)
		values[i] = "(?, ?, ?, ?, ?, 'darwin')"
		args = append(args, name, name, "uuid-"+name, "SERIAL-"+name, name)
	}
	e.sql(`INSERT INTO hosts (osquery_host_id, node_key, uuid, hardware_serial, computer_name, platform) VALUES `+strings.Join(values, ","), args...)
}

func (e *env) idpUser(h *fleet.Host, username string) {
	e.sql(`INSERT INTO scim_users (user_name) VALUES (?)`, username)
	e.sql(`INSERT INTO host_scim_user (host_id, scim_user_id) SELECT ?, id FROM scim_users WHERE user_name = ?`, h.ID, username)
}

func (e *env) linked() map[uint]string {
	var rows []fleet.ServiceNowHost
	mysqltest.ExecAdhocSQL(e.t, e.ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(e.t.Context(), q, &rows, `SELECT host_id, external_id FROM servicenow_hosts`)
	})
	linked := make(map[uint]string, len(rows))
	for _, row := range rows {
		linked[row.HostID] = row.ExternalID
	}
	return linked
}

func (e *env) status() *fleet.ServiceNowSyncStatus {
	status, err := e.ds.ServiceNowSyncStatus(e.t.Context())
	require.NoError(e.t, err)
	return status
}

func (e *env) failure(i int) string {
	require.Greater(e.t, len(e.activities), i)
	return e.activities[i].(fleet.ActivityTypeFailedServiceNowSync).Error
}

func TestSync(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, e *env)
	}{
		{"Computers", testComputers},
		{"Matching", testMatching},
		{"ChangesOnly", testChangesOnly},
		{"SameName", testSameName},
		{"SameSerial", testSameSerial},
		{"SameNameAcrossBatches", testSameNameAcrossBatches},
		{"SameComputerAtWrite", testSameComputerAtWrite},
		{"UnreadableComputer", testUnreadableComputer},
		{"AssignedTo", testAssignedTo},
		{"FailureActivity", testFailureActivity},
		{"RejectedRecords", testRejectedRecords},
		{"RejectedOnFirstSync", testRejectedOnFirstSync},
		{"FailedBatch", testFailedBatch},
		{"StopsWhenDown", testStopsWhenDown},
		{"DeletedHost", testDeletedHost},
		{"ConnectionChange", testConnectionChange},
		{"ConnectionChangeMidRun", testConnectionChangeMidRun},
		{"ConnectionChangeLastBatch", testConnectionChangeLastBatch},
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
	e.host("db-1", "SERIAL-DB", "uuid-db", "ubuntu")
	for _, platform := range []string{"ios", "ipados", "android", "chrome"} {
		e.host("not-sent-"+platform, "SERIAL-"+platform, "uuid-"+platform, platform)
	}

	e.sync()

	require.Len(t, e.sn.cis(), 3, "one computer per macOS, Windows, and Linux host")
	ci := e.sn.ci("name", "Ana's MacBook Pro")
	require.NotNil(t, ci)
	assert.Equal(t, map[string]string{
		"sys_id":           ci["sys_id"],
		"sys_class_name":   classComputer,
		"discovery_source": externalsvc.ServiceNowDiscoverySource,
		"name":             "Ana's MacBook Pro",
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
		"last_discovered":  e.clock.Now().Add(-time.Minute).Format(timeFormat),
	}, ci, "the guide's field mapping, and nothing else")
	assert.Equal(t, ci["sys_id"], e.linked()[mac.ID])

	// A placeholder serial is shared by many machines, so it isn't sent as an identifier.
	vm := e.sn.ci("name", "build-vm")
	require.NotNil(t, vm)
	assert.NotContains(t, vm, "serial_number")
	// A field Fleet has no value for is left out, because an empty value would clear it.
	assert.NotContains(t, vm, "cpu_type")

	status := e.status()
	assert.Equal(t, fleet.ServiceNowStateSyncing, status.State)
	require.NotNil(t, status.LastSyncedAt)
	assert.Empty(t, e.activities)
}

func testMatching(t *testing.T, e *env) {
	e.sn.set(func() {
		e.sn.insert(classComputer, map[string]string{"name": "old-name", "serial_number": "SERIAL-1", "asset_tag": "P1000479"})
		e.sn.insert(classLinux, map[string]string{"name": "db-1", "serial_number": "SERIAL-2"})
	})
	laptop := e.host("laptop-1", "SERIAL-1", "uuid-1", "windows")
	e.host("db-1", "SERIAL-2", "uuid-2", "ubuntu")

	e.sync()

	// The first time, ServiceNow matches by serial number.
	require.Len(t, e.sn.cis(), 2)
	ci := e.sn.ci("serial_number", "SERIAL-1")
	assert.Equal(t, "laptop-1", ci["name"])
	assert.Equal(t, "P1000479", ci["asset_tag"])
	// Sent as a computer, the server would stop being a server.
	assert.Equal(t, classLinux, e.sn.ci("serial_number", "SERIAL-2")["sys_class_name"])

	// After that it matches by the host's UUID, whatever happens to the serial number and the name.
	e.sql(`UPDATE hosts SET computer_name = 'laptop-renamed', hardware_serial = 'SERIAL-NEW' WHERE id = ?`, laptop.ID)
	e.sync()
	require.Len(t, e.sn.cis(), 2)
	assert.Equal(t, ci["sys_id"], e.sn.ci("name", "laptop-renamed")["sys_id"])

	// The class is looked up again on later writes, so a reclassified CI keeps its new class.
	e.sn.set(func() { ci["sys_class_name"] = classLinux })
	e.sql(`UPDATE hosts SET computer_name = 'laptop-renamed-again' WHERE id = ?`, laptop.ID)
	e.sync()
	assert.Equal(t, classLinux, e.sn.ci("name", "laptop-renamed-again")["sys_class_name"])
}

func testChangesOnly(t *testing.T, e *env) {
	a := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	b := e.host("host-b", "SERIAL-B", "uuid-b", "darwin")
	e.sync()
	require.Equal(t, [][]string{{"host-a", "host-b"}}, e.sn.written())

	e.sn.resetLog()
	e.clock.AddTime(time.Hour)
	require.NoError(t, e.ds.MarkHostsSeen(t.Context(), []uint{a.ID, b.ID}, e.clock.Now()))
	e.sync()
	assert.Empty(t, e.sn.written(), "a check-in alone isn't a change")
	assert.Zero(t, e.sn.dryRuns)

	e.sql(`UPDATE hosts SET computer_name = 'host-a-renamed' WHERE id = ?`, a.ID)
	e.sync()
	require.Equal(t, [][]string{{"host-a-renamed"}}, e.sn.written())

	// A day later only the host that kept checking in is written, so its
	// "Most recent discovery" in ServiceNow doesn't go stale.
	e.sn.resetLog()
	e.clock.AddTime(26 * time.Hour)
	require.NoError(t, e.ds.MarkHostsSeen(t.Context(), []uint{b.ID}, e.clock.Now().Add(-time.Minute)))
	e.sync()
	require.Equal(t, [][]string{{"host-b"}}, e.sn.written())
	assert.Equal(t, e.clock.Now().Add(-time.Minute).Format(timeFormat), e.sn.ci("name", "host-b")["last_discovered"])
}

func testSameName(t *testing.T, e *env) {
	// Two machines with no serial number and the same name look the same to ServiceNow.
	first := e.host("localhost", "", "uuid-1", "ubuntu")
	second := e.host("localhost", "", "uuid-2", "ubuntu")
	e.sync()
	require.Len(t, e.sn.cis(), 1)
	assert.Contains(t, e.linked(), first.ID)
	assert.NotContains(t, e.linked(), second.ID)
	e.sync()
	assert.NotContains(t, e.linked(), second.ID, "the second host still doesn't overwrite the first one's computer")
	assert.Empty(t, e.activities)

	// With serial numbers they're different computers. ServiceNow rejects them
	// as duplicates in one request, so each goes in its own.
	e.sn.resetLog()
	e.host("MacBook Pro", "SERIAL-A", "uuid-a", "darwin")
	e.host("MacBook Pro", "SERIAL-B", "uuid-b", "darwin")
	e.host("other-mac", "SERIAL-C", "uuid-c", "darwin")
	e.sync()
	assert.Equal(t, [][]string{{"MacBook Pro", "other-mac"}, {"MacBook Pro"}}, e.sn.written())
	assert.Len(t, e.sn.cis(), 4)
	assert.Len(t, e.linked(), 4)
	assert.Empty(t, e.activities)

	// ServiceNow also matches by name when only one of the two has a serial number.
	withSerial := e.host("build-vm", "SERIAL-V", "uuid-v1", "ubuntu")
	without := e.host("build-vm", "", "uuid-v2", "ubuntu")
	e.sync()
	assert.Contains(t, e.linked(), withSerial.ID)
	assert.NotContains(t, e.linked(), without.ID)
	e.sync()
	assert.NotContains(t, e.linked(), without.ID)
	assert.Len(t, e.sn.cis(), 5)
	assert.Equal(t, "SERIAL-V", e.sn.ci("name", "build-vm")["serial_number"])

	// Cloned machines can share a hardware UUID, the first thing ServiceNow matches on.
	clone := e.host("clone-1", "SERIAL-1", "uuid-clone-1", "ubuntu")
	other := e.host("clone-2", "SERIAL-2", "uuid-clone-2", "ubuntu")
	e.sql(`UPDATE hosts SET uuid = 'uuid-clone-1' WHERE id = ?`, other.ID)
	e.sync()
	assert.Contains(t, e.linked(), clone.ID)
	assert.NotContains(t, e.linked(), other.ID)
	e.sync()
	assert.NotContains(t, e.linked(), other.ID)
	assert.Len(t, e.sn.cis(), 6)
}

func testSameNameAcrossBatches(t *testing.T, e *env) {
	first := e.host("localhost", "", "uuid-first", "ubuntu")
	e.hosts("filler", 2*batchSize-1)
	second := e.host("localhost", "", "uuid-second", "ubuntu")

	// The first batch's response is held back while ServiceNow already has
	// its computers. The last batch then finds the first host's computer
	// before Fleet has saved which host it belongs to.
	var once sync.Once
	e.sn.set(func() {
		e.sn.afterWrite = func(names []string) {
			if !slices.Contains(names, "localhost") {
				return
			}
			once.Do(func() {
				for deadline := time.Now().Add(5 * time.Second); e.sn.dryRunCount() < 3 && time.Now().Before(deadline); {
					time.Sleep(5 * time.Millisecond)
				}
				time.Sleep(200 * time.Millisecond)
			})
		}
	})
	e.sync()

	require.Equal(t, 3, e.sn.dryRunCount(), "the last batch asked ServiceNow about the second host while the first batch was held")
	assert.Contains(t, e.linked(), first.ID)
	assert.NotContains(t, e.linked(), second.ID)
	assert.Len(t, e.linked(), 2*batchSize)
}

func testSameComputerAtWrite(t *testing.T, e *env) {
	// ServiceNow decides the computer again when it writes. A record added
	// since Fleet asked can make it pick the same one for two hosts.
	e.sn.set(func() {
		e.sn.onWrite = func() {
			e.sn.insert(classComputer, map[string]string{"name": "beta", "serial_number": "SERIAL-A"})
			e.sn.onWrite = nil
		}
	})
	e.host("beta", "", "uuid-b", "ubuntu")
	e.host("alpha", "SERIAL-A", "uuid-a", "ubuntu")
	e.sync()
	require.Len(t, e.sn.cis(), 1)
	assert.Len(t, e.linked(), 1)
	e.sync()
	assert.Len(t, e.linked(), 1)

	// The same when the computer belongs to a host linked by an earlier run,
	// which this run has no reason to write.
	gamma := e.host("gamma", "SERIAL-G", "uuid-g", "ubuntu")
	e.sync()
	require.Contains(t, e.linked(), gamma.ID)
	ci := e.sn.ci("name", "gamma")
	e.sn.set(func() {
		e.sn.onWrite = func() {
			ci["name"], ci["serial_number"] = "delta", ""
			e.sn.onWrite = nil
		}
	})
	delta := e.host("delta", "SERIAL-D", "uuid-d", "ubuntu")
	e.sync()
	require.Len(t, e.sn.cis(), 2)
	assert.NotContains(t, e.linked(), delta.ID)
	assert.Equal(t, ci["sys_id"], e.linked()[gamma.ID])
}

func testUnreadableComputer(t *testing.T, e *env) {
	var server map[string]string
	hide := func(hidden bool) {
		e.sn.set(func() { e.sn.hidden = map[string]bool{server["sys_id"]: hidden} })
	}
	e.sn.set(func() {
		server = e.sn.insert(classLinux, map[string]string{"name": "db-1", "serial_number": "SERIAL-1"})
	})
	hide(true)
	h := e.host("db-1-renamed", "SERIAL-1", "uuid-1", "ubuntu")

	// The host matches a server the integration user can't read. Sent as a
	// computer, because its class is unknown, it would stop being a server.
	e.sync()
	assert.Empty(t, e.sn.written())
	assert.NotContains(t, e.linked(), h.ID)
	assert.Contains(t, e.failure(0), "class")

	hide(false)
	e.sync()
	require.Contains(t, e.linked(), h.ID)
	assert.Equal(t, classLinux, e.sn.ci("name", "db-1-renamed")["sys_class_name"])

	// Same for a host that's already linked.
	hide(true)
	e.sn.resetLog()
	e.sql(`UPDATE hosts SET computer_name = 'db-1-renamed-again' WHERE id = ?`, h.ID)
	e.sync()
	assert.Empty(t, e.sn.written())
	assert.Equal(t, classLinux, e.sn.ci("name", "db-1-renamed")["sys_class_name"])

	// A computer deleted in ServiceNow isn't returned either, and is created again.
	e.sn.set(func() {
		e.sn.hidden = nil
		e.sn.delete(server["sys_id"])
	})
	e.sync()
	require.Len(t, e.sn.cis(), 1)
	assert.NotEqual(t, server["sys_id"], e.linked()[h.ID])
	assert.Equal(t, e.sn.ci("name", "db-1-renamed-again")["sys_id"], e.linked()[h.ID])
}

func testSameSerial(t *testing.T, e *env) {
	// The same serial number on two hosts is one machine enrolled twice: the enrollment seen last gets the computer.
	old := e.host("mac-old-enrollment", "SERIAL-M", "uuid-1", "darwin")
	e.clock.AddTime(time.Hour)
	current := e.host("mac-new-enrollment", "SERIAL-M", "uuid-2", "darwin")
	e.sync()
	require.Equal(t, [][]string{{"mac-new-enrollment"}}, e.sn.written(), "both in one request would both be rejected")
	require.Len(t, e.sn.cis(), 1)
	assert.Contains(t, e.linked(), current.ID)
	assert.NotContains(t, e.linked(), old.ID)

	// A host that was already written gives the computer up to a newer enrollment.
	e.clock.AddTime(time.Hour)
	newest := e.host("mac-newest-enrollment", "SERIAL-M", "uuid-3", "darwin")
	e.sql(`UPDATE hosts SET computer_name = 'mac-new-enrollment-renamed' WHERE id = ?`, current.ID)
	e.sync()
	require.Len(t, e.sn.cis(), 1)
	assert.Equal(t, "mac-newest-enrollment", e.sn.ci("serial_number", "SERIAL-M")["name"])
	assert.Equal(t, e.linked()[current.ID], e.linked()[newest.ID])
	assert.Empty(t, e.activities)
}

func testAssignedTo(t *testing.T, e *env) {
	var ana, existing map[string]string
	e.sn.set(func() {
		ana = e.sn.insert(tableUser, map[string]string{"email": "Ana@Example.com"})
		e.sn.insert(tableUser, map[string]string{"email": "bo@example.com"})
		existing = e.sn.insert(tableUser, map[string]string{"email": "someone@example.com"})
		e.sn.insert(classComputer, map[string]string{"name": "old", "serial_number": "SERIAL-C", "assigned_to": existing["sys_id"]})
	})

	// The IdP username is the one Get host returns: the IdP user linked to the host...
	e.idpUser(e.host("anas-mac", "SERIAL-A", "uuid-a", "darwin"), "ana@example.com")
	// ...or, without one, the username added on the host details page.
	bo := e.host("bos-pc", "SERIAL-B", "uuid-b", "windows")
	e.sql(`INSERT INTO host_emails (host_id, email, source) VALUES (?, 'BO@example.com', ?)`, bo.ID, fleet.DeviceMappingIDP)
	e.idpUser(e.host("unknown-users-mac", "SERIAL-C", "uuid-c", "darwin"), "not-in-servicenow@example.com")
	other := e.host("chrome-profile-only", "SERIAL-D", "uuid-d", "darwin")
	e.sql(`INSERT INTO host_emails (host_id, email, source) VALUES (?, 'ana@example.com', ?)`, other.ID, fleet.DeviceMappingGoogleChromeProfiles)

	e.sync()

	assert.Equal(t, ana["sys_id"], e.sn.ci("name", "anas-mac")["assigned_to"], "matched ignoring capitalization")
	assert.NotEmpty(t, e.sn.ci("name", "bos-pc")["assigned_to"])
	assert.Equal(t, existing["sys_id"], e.sn.ci("name", "unknown-users-mac")["assigned_to"], "left alone without a match")
	assert.NotContains(t, e.sn.ci("name", "chrome-profile-only"), "assigned_to", "other emails aren't the IdP username")

	// A new IdP username is a change, so the host is sent again.
	e.sn.resetLog()
	e.sql(`UPDATE scim_users SET user_name = 'bo@example.com' WHERE user_name = 'not-in-servicenow@example.com'`)
	e.sync()
	require.Equal(t, [][]string{{"unknown-users-mac"}}, e.sn.written())
	assert.Equal(t, e.sn.ci("name", "bos-pc")["assigned_to"], e.sn.ci("name", "unknown-users-mac")["assigned_to"])

	// ServiceNow returns every user when it can't apply the filter. Fleet must not assign from that.
	e.sn.set(func() { e.sn.ignoreUserFilter = true })
	e.sql(`UPDATE hosts SET computer_name = 'anas-mac-renamed' WHERE hardware_serial = 'SERIAL-A'`)
	e.sync()
	assert.Contains(t, e.failure(0), "ignored the email filter")
	assert.Nil(t, e.sn.ci("name", "anas-mac-renamed"))
}

func testFailureActivity(t *testing.T, e *env) {
	e.host("host-a", "SERIAL-A", "uuid-a", "darwin")

	e.connect(e.sn.URL, "revoked")
	e.sync()
	e.sync()
	require.Len(t, e.activities, 1, "one activity per streak of failures")
	assert.Contains(t, e.failure(0), "401")
	status := e.status()
	assert.Equal(t, fleet.ServiceNowStateFailing, status.State)
	require.NotNil(t, status.ErrorMessage)
	assert.Equal(t, e.failure(0), *status.ErrorMessage)
	assert.Nil(t, status.LastSyncedAt)

	e.connect(e.sn.URL, fakeAPIKey)
	e.sync()
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	assert.Nil(t, e.status().ErrorMessage)
	require.Len(t, e.sn.cis(), 1, "the sync after a failure catches up")

	e.connect(e.sn.URL, "revoked")
	e.sql(`UPDATE hosts SET computer_name = 'host-a-renamed'`)
	e.sync()
	require.Len(t, e.activities, 2)

	// An error too long to store is cut, so the failure is still recorded.
	e.connect(e.sn.URL, fakeAPIKey)
	e.sync()
	e.sn.set(func() { e.sn.failAll, e.sn.failMessage = true, strings.Repeat("é", 100_000) })
	e.sql(`UPDATE hosts SET computer_name = 'host-a-renamed-again'`)
	e.sync()
	require.Len(t, e.activities, 3)
	stored := *e.status().ErrorMessage
	assert.Equal(t, e.failure(2), stored)
	assert.LessOrEqual(t, len(stored), maxErrorBytes)
	assert.True(t, strings.HasSuffix(stored, "é [truncated]"), "cut between characters")
}

func testRejectedRecords(t *testing.T, e *env) {
	e.host("good-host", "SERIAL-A", "uuid-a", "darwin")
	bad := e.host("bad-host", "SERIAL-B", "uuid-b", "darwin")
	e.host("another-good-host", "SERIAL-C", "uuid-c", "darwin")
	e.sn.set(func() { e.sn.rejectName = "bad-host" })

	e.sync()
	// ServiceNow abandons the rest of a request when it rejects one record, so the rest is sent again.
	assert.Empty(t, e.activities, "one rejected host isn't a failed sync")
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	assert.Len(t, e.sn.cis(), 2)
	assert.Len(t, e.linked(), 2)
	assert.NotContains(t, e.linked(), bad.ID)

	// A record rejected when Fleet asks which computer it matches isn't written:
	// sent under the wrong class, it could change an existing computer's class.
	e.sn.resetLog()
	e.sn.set(func() { e.sn.rejectDryRunOnly = true })
	e.sync()
	assert.Empty(t, e.sn.written())
	assert.NotContains(t, e.linked(), bad.ID)
	assert.Empty(t, e.activities, "a run that only sent the bad host again isn't a failed sync either")

	e.sn.set(func() { e.sn.rejectName = "" })
	e.sync()
	assert.Contains(t, e.linked(), bad.ID, "a rejected host is retried")

	// Many bad hosts don't stop the run before it reaches the hosts after them.
	e.sn.set(func() { e.sn.rejectName, e.sn.rejectDryRunOnly = "bad-host", false })
	// Enough of them that the batches which would stop the run all finish before the last host's batch starts.
	e.hosts("bad-host", (maxFailedBatches+parallelRequests)*batchSize)
	late := e.host("late-good-host", "SERIAL-LATE", "uuid-late", "darwin")
	e.sync()
	assert.Contains(t, e.linked(), late.ID)
	assert.Empty(t, e.activities)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	e.sql(`DELETE FROM hosts WHERE computer_name LIKE 'bad-host-%'`)
	e.sn.set(func() { e.sn.rejectName = "" })

	// Without the Fleet discovery source ServiceNow rejects every record, inside a 200 response.
	e.sn.set(func() { e.sn.rows[fakeChoiceTable] = nil })
	e.host("new-host", "SERIAL-D", "uuid-d", "darwin")
	e.sync()
	assert.Empty(t, e.activities, "a new host alone could be one more bad record")
	e.sql(`UPDATE hosts SET computer_name = 'good-host-renamed' WHERE hardware_serial = 'SERIAL-A'`)
	e.sync()
	require.Len(t, e.activities, 1)
	assert.Equal(t, "ServiceNow rejected every record: INVALID_INPUT_DATA: invalid data source [Fleet]", e.failure(0))
}

func testRejectedOnFirstSync(t *testing.T, e *env) {
	// ServiceNow never accepted a host and rejects every record: a failed sync.
	e.hosts("bad-host", 2)
	e.sn.set(func() { e.sn.rejectName = "bad-host" })
	e.sync()
	require.Len(t, e.activities, 1)
	assert.Contains(t, e.failure(0), "ServiceNow rejected every record")

	// However many rejected hosts come first, the run reaches the ones after them.
	e.hosts("bad-host-more", (maxFailedBatches+parallelRequests)*batchSize)
	late := e.host("late-good-host", "SERIAL-LATE", "uuid-late", "darwin")
	e.sync()
	assert.Contains(t, e.linked(), late.ID)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	assert.Len(t, e.activities, 1)
}

func testFailedBatch(t *testing.T, e *env) {
	e.hosts("host", 3*batchSize)
	e.sn.set(func() { e.sn.skipWrites, e.sn.failWrites = 1, 1 })

	e.sync()
	// The run goes on past the batch that failed, but it wasn't a full pass.
	assert.Len(t, e.linked(), 2*batchSize)
	assert.Equal(t, fleet.ServiceNowStateFailing, e.status().State)
	assert.Contains(t, e.failure(0), "write failed")

	// The next run sends only the hosts of the batch that failed.
	e.sn.resetLog()
	e.sync()
	writes := e.sn.written()
	require.Len(t, writes, 1)
	assert.Len(t, writes[0], batchSize)
	assert.Len(t, e.linked(), 3*batchSize)
	assert.Len(t, e.sn.cis(), 3*batchSize)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
	assert.Len(t, e.activities, 1)
}

func testStopsWhenDown(t *testing.T, e *env) {
	e.hosts("host", 8*batchSize)
	e.sn.set(func() { e.sn.failAll = true })

	e.sync()
	// Each batch stops at its first request, and one more can be in flight when the third fails.
	assert.LessOrEqual(t, int(e.sn.requests.Load()), maxFailedBatches+parallelRequests-1)
	assert.Contains(t, e.failure(0), "instance is down")
	assert.Empty(t, e.linked())

	e.sn.set(func() { e.sn.failAll = false })
	e.sync()
	assert.Len(t, e.linked(), 8*batchSize)
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func testDeletedHost(t *testing.T, e *env) {
	h := e.host("host-a", "", "uuid-a", "darwin")
	e.sync()
	ci := e.linked()[h.ID]
	require.NotEmpty(t, ci)

	require.NoError(t, e.ds.DeleteHost(t.Context(), h.ID))
	e.sn.resetLog()
	e.sync()
	assert.Empty(t, e.sn.written())
	require.Len(t, e.sn.cis(), 1, "a deleted host's computer is left alone")

	// The same hardware enrolling again has the same UUID, which is the key
	// ServiceNow matches on, even after its name changed.
	again := e.host("host-a-reinstalled", "", "uuid-a", "darwin")
	e.sync()
	require.Len(t, e.sn.cis(), 1)
	assert.Equal(t, ci, e.linked()[again.ID])
}

func testConnectionChange(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	e.sync()
	first := e.linked()[h.ID]
	require.NotEmpty(t, first)
	require.NotNil(t, e.status().LastSyncedAt)

	// The IDs Fleet stored belong to the first instance, so a new URL sends everything again.
	other := newFakeServiceNow(t)
	other.set(func() { other.nextID = 100 })
	e.connect(other.URL, fakeAPIKey)
	e.sync()
	require.Len(t, other.cis(), 1)
	assert.Equal(t, other.cis()[0]["sys_id"], e.linked()[h.ID])
	assert.NotEqual(t, first, e.linked()[h.ID])
	assert.Equal(t, other.URL, e.status().URL)

	e.connect("", "")
	e.sync()
	assert.Empty(t, e.linked(), "removing the connection forgets what was sent")

	// Connecting the same instance again sends everything again too.
	other.resetLog()
	e.connect(other.URL, fakeAPIKey)
	e.sync()
	assert.Equal(t, [][]string{{"host-a"}}, other.written())
	require.Len(t, other.cis(), 1)

	// Removed and connected again before a run: the stored URL is empty, but
	// what was sent before is still there.
	other.resetLog()
	e.connect("", "")
	e.connect(other.URL, fakeAPIKey)
	require.Len(t, e.linked(), 1)
	e.sync()
	assert.Equal(t, [][]string{{"host-a"}}, other.written())
	require.Len(t, other.cis(), 1)
}

func testConnectionChangeMidRun(t *testing.T, e *env) {
	e.hosts("host", 4*batchSize)
	other := newFakeServiceNow(t)
	changed := false
	e.sn.set(func() {
		e.sn.onWrite = func() {
			if !changed {
				changed = true
				e.connect(other.URL, fakeAPIKey)
			}
		}
	})

	e.sync()
	// The batches already in flight finish. No other batch is sent to the old instance.
	assert.LessOrEqual(t, len(e.sn.cis()), parallelRequests*batchSize)
	assert.Empty(t, other.cis())
	assert.Empty(t, e.activities)
	assert.Nil(t, e.status().LastSyncedAt)

	e.sync()
	assert.Len(t, other.cis(), 4*batchSize)
	assert.Len(t, e.linked(), 4*batchSize)
	assert.NotNil(t, e.status().LastSyncedAt)
}

func testConnectionChangeLastBatch(t *testing.T, e *env) {
	h := e.host("host-a", "SERIAL-A", "uuid-a", "darwin")
	other := newFakeServiceNow(t)
	changeDuringWrite := func() {
		e.sn.set(func() {
			e.sn.onWrite = func() {
				e.sn.onWrite = nil
				e.connect(other.URL, fakeAPIKey)
			}
		})
	}

	// The only batch checked the connection before it changed, so nothing
	// stops the run. Its result isn't the new connection's.
	changeDuringWrite()
	e.sync()
	require.Contains(t, e.linked(), h.ID)
	assert.Nil(t, e.status().LastSyncedAt)

	e.connect(e.sn.URL, fakeAPIKey)
	e.sql(`UPDATE hosts SET computer_name = 'host-a-renamed' WHERE id = ?`, h.ID)
	changeDuringWrite()
	e.sn.set(func() { e.sn.failWrites = 1 })
	e.sync()
	assert.Empty(t, e.activities, "nor is its failure")
	assert.Equal(t, fleet.ServiceNowStateSyncing, e.status().State)
}

func TestNeedsUpdate(t *testing.T) {
	start := time.Date(2026, 12, 9, 5, 30, 0, 0, time.UTC)
	r := &run{start: start}
	host := func(id uint, syncedAgo, seenAgo time.Duration) *computer {
		c := newComputer(&fleet.ServiceNowHostVitals{ID: id, ComputerName: "host", SeenTime: start.Add(-seenAgo)})
		c.host.ExternalID, c.host.Checksum, c.host.SyncedAt = new("ci"), c.checksum, new(start.Add(-syncedAgo))
		return c
	}

	assert.True(t, r.needsUpdate(newComputer(&fleet.ServiceNowHostVitals{ID: 1})), "never sent")
	changed := host(1, time.Hour, time.Minute)
	changed.host.Checksum = []byte("something else")
	assert.True(t, r.needsUpdate(changed), "changed")

	assert.False(t, r.needsUpdate(host(1, 2*time.Hour, 3*time.Hour)), "not seen since the last write")
	assert.False(t, r.needsUpdate(host(1, 2*time.Hour, time.Minute)), "seen, but it isn't this host's hour")
	assert.True(t, r.needsUpdate(host(5, 2*time.Hour, time.Minute)), "seen, in this host's hour")
	assert.False(t, r.needsUpdate(host(5, 30*time.Minute, time.Minute)), "already written in this host's hour")
	assert.True(t, r.needsUpdate(host(1, 25*time.Hour, time.Minute)), "missed its hour")
}

func TestClaims(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name   string
		a, b   claim
		yields bool
	}{
		{"same serial, the other seen last", claim{1, "S1", now, true}, claim{2, "s1", now.Add(time.Minute), false}, true},
		{"same serial, this one seen last", claim{1, "S1", now.Add(time.Minute), false}, claim{2, "S1", now, true}, false},
		{"no serial, the other already linked", claim{1, "", now.Add(time.Minute), false}, claim{2, "", now, true}, true},
		{"no serial, this one already linked", claim{2, "", now, true}, claim{1, "", now.Add(time.Minute), false}, false},
		{"no serial, neither linked, lower ID wins", claim{2, "", now, false}, claim{1, "", now, false}, true},
		{"different serials, the other already linked", claim{1, "S1", now.Add(time.Minute), false}, claim{2, "S2", now, true}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.yields, c.a.yieldsTo(c.b))
		})
	}
}

func TestUsableSerial(t *testing.T) {
	for serial, want := range map[string]string{
		"C02XK1ABCDEF":           "C02XK1ABCDEF",
		" C02XK1ABCDEF ":         "C02XK1ABCDEF",
		"":                       "",
		"To Be Filled By O.E.M.": "",
		"default string":         "",
		"0":                      "",
		"-1":                     "",
		" -1 ":                   "",
	} {
		assert.Equal(t, want, usableSerial(serial), serial)
	}
}
