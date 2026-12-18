package tables

import (
	"crypto/md5" //nolint:gosec // software checksums are a lookup key, not a security control
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// oldSoftwareChecksum20261201175537 is the checksum of releases that put the name first, with the
// epoch added to it the way a later migration added it to every stored checksum.
func oldSoftwareChecksum20261201175537(sw fleet.Software) []byte {
	sum := md5.Sum([]byte(strings.Join([]string{ //nolint:gosec // see import
		sw.Name, sw.Version, sw.Source, sw.BundleIdentifier, sw.Release, sw.Arch, sw.Vendor, sw.ExtensionFor, sw.ExtensionID,
	}, "\x00")))
	if sw.Epoch != nil && *sw.Epoch > 0 {
		sum = md5.Sum([]byte(hex.EncodeToString(sum[:]) + "epoch:" + strconv.FormatUint(uint64(*sw.Epoch), 10))) //nolint:gosec // see import
	}
	return sum[:]
}

func currentSoftwareChecksum20261201175537(t *testing.T, sw fleet.Software) []byte {
	sum, err := sw.ComputeRawChecksum()
	require.NoError(t, err)
	return sum
}

func TestUp_20261201175537(t *testing.T) {
	db := applyUpToPrev(t)

	for _, size := range []*int{
		&oldChecksumScanBatchSize20261201175537,
		&oldChecksumLookupBatchSize20261201175537,
		&oldChecksumMergeBatchSize20261201175537,
		&oldChecksumUpdateBatchSize20261201175537,
	} {
		prev := *size
		*size = 2
		t.Cleanup(func() { *size = prev })
	}

	oldChecksum := oldSoftwareChecksum20261201175537
	currentChecksum := func(sw fleet.Software) []byte { return currentSoftwareChecksum20261201175537(t, sw) }
	insertSoftware := func(sw fleet.Software, checksum []byte) int64 {
		id := execNoErrLastID(t, db,
			"INSERT INTO software (name, version, source, `release`, vendor, arch, extension_for, extension_id, upgrade_code, checksum) "+
				"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			sw.Name, sw.Version, sw.Source, sw.Release, sw.Vendor, sw.Arch, sw.ExtensionFor, sw.ExtensionID, sw.UpgradeCode, checksum)
		if sw.Epoch != nil {
			execNoErr(t, db, `INSERT INTO software_metadata (software_id, epoch) VALUES (?, ?)`, id, *sw.Epoch)
		}
		return id
	}
	linkHosts := func(softwareID int64, hostIDs ...int) {
		for _, hostID := range hostIDs {
			execNoErr(t, db, `INSERT INTO host_software (host_id, software_id) VALUES (?, ?)`, hostID, softwareID)
			execNoErr(t, db,
				`INSERT INTO host_software_installed_paths (host_id, software_id, installed_path) VALUES (?, ?, '/opt/x')`,
				hostID, softwareID)
		}
		execNoErr(t, db,
			`INSERT INTO software_host_counts (software_id, hosts_count, team_id, global_stats) VALUES (?, ?, 0, 1), (?, ?, 1, 0)`,
			softwareID, len(hostIDs), softwareID, len(hostIDs))
	}
	insertCVE := func(softwareID int64, cve string, createdAt time.Time) {
		execNoErr(t, db, `INSERT INTO software_cve (software_id, cve, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			softwareID, cve, createdAt, createdAt)
	}
	brew := func(name string) fleet.Software {
		return fleet.Software{Name: name, Version: "1.3", Source: "homebrew_packages"}
	}
	early := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	late := time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC)

	// Most hosts are on the old row: it survives and takes the hosts of the newer one.
	zlib := brew("zlib")
	zlibOld := insertSoftware(zlib, oldChecksum(zlib))
	zlibNew := insertSoftware(zlib, currentChecksum(zlib))
	linkHosts(zlibOld, 1, 2, 3)
	linkHosts(zlibNew, 4)
	execNoErr(t, db, `UPDATE host_software SET last_opened_at = ? WHERE host_id = 4 AND software_id = ?`, late, zlibNew)
	insertCVE(zlibOld, "CVE-2025-0001", early)
	insertCVE(zlibNew, "CVE-2025-0001", late)
	execNoErr(t, db,
		`INSERT INTO kernel_host_counts (software_id, os_version_id, hosts_count, team_id) VALUES (?, 1, 1, 0), (?, 1, 3, 0)`,
		zlibNew, zlibOld)

	// Most hosts are on the newer row: it survives, and takes the dates and the vulnerabilities
	// the old row had.
	curl := brew("curl")
	curlOld := insertSoftware(curl, oldChecksum(curl))
	curlNew := insertSoftware(curl, currentChecksum(curl))
	linkHosts(curlOld, 1, 2)
	linkHosts(curlNew, 2, 3, 4, 5) // host 2 is on both rows
	insertCVE(curlOld, "CVE-2025-0002", early)
	insertCVE(curlNew, "CVE-2025-0002", late)
	insertCVE(curlOld, "CVE-2025-0003", late)
	insertCVE(curlNew, "CVE-2025-0003", early)
	// Only on the row that goes away.
	execNoErr(t, db,
		`INSERT INTO software_cve (software_id, cve, source, resolved_in_version, created_at, updated_at) VALUES (?, 'CVE-2025-0004', 1, '8.5.0', ?, ?)`,
		curlOld, early, early)

	// An epoch is part of both checksums.
	tomcat := fleet.Software{
		Name: "tomcat", Version: "9.0", Release: "1.el9", Arch: "noarch", Vendor: "Rocky", Source: "rpm_packages",
		Epoch: new(uint32(1)),
	}
	tomcatOld := insertSoftware(tomcat, oldChecksum(tomcat))
	tomcatNew := insertSoftware(tomcat, currentChecksum(tomcat))
	linkHosts(tomcatOld, 1, 2)
	linkHosts(tomcatNew, 3)

	// Old rows with no duplicate yet only get the checksum hosts report now.
	var unpaired []int64
	unpairedSoftware := []fleet.Software{
		brew("jq"),
		brew("wget"),
		brew("git"),
		{Name: "bash", Version: "5.1", Release: "2.el9", Arch: "x86_64", Vendor: "Rocky", Source: "rpm_packages", Epoch: new(uint32(0))},
		{Name: "7-Zip", Version: "24.08", Vendor: "Igor Pavlov", Source: "programs", UpgradeCode: new("{23170F69-40C1-2702-0000-000004000000}")},
		{Name: "uBlock", Version: "1.60", Source: "chrome_extensions", ExtensionFor: "chrome", ExtensionID: "cjpalhdlnbpafiamejdnhcphjbkeiagm"},
	}
	for _, sw := range unpairedSoftware {
		id := insertSoftware(sw, oldChecksum(sw))
		linkHosts(id, 1)
		unpaired = append(unpaired, id)
	}

	// Rows that must stay as they are.
	untouched := make(map[int64][]byte)
	for _, row := range []struct {
		sw       fleet.Software
		checksum []byte
	}{
		{brew("openssl"), currentChecksum(brew("openssl"))},
		// Renamed after it was reported: hosts still report the name the checksum was computed from.
		{brew("Renamed"), currentChecksum(brew("reported-name"))},
		{brew("Renamed old"), oldChecksum(brew("reported-old-name"))},
		// Apps never had the name first.
		{fleet.Software{Name: "Notes.app", Version: "4.9", Source: "apps"}, oldChecksum(fleet.Software{Name: "Notes.app", Version: "4.9", Source: "apps"})},
	} {
		id := insertSoftware(row.sw, row.checksum)
		linkHosts(id, 1)
		untouched[id] = row.checksum
	}

	applyNext(t, db)

	softwareIDs := func(sw fleet.Software) []int64 {
		var ids []int64
		require.NoError(t, db.Select(&ids,
			`SELECT id FROM software WHERE name = ? AND version = ? AND source = ? ORDER BY id`, sw.Name, sw.Version, sw.Source))
		return ids
	}
	storedChecksum := func(id int64) []byte {
		var sum []byte
		require.NoError(t, db.Get(&sum, `SELECT checksum FROM software WHERE id = ?`, id))
		return sum
	}
	hostsOf := func(softwareID int64) []int {
		var hostIDs []int
		require.NoError(t, db.Select(&hostIDs, `SELECT host_id FROM host_software WHERE software_id = ? ORDER BY host_id`, softwareID))
		return hostIDs
	}
	count := func(query string, args ...any) int {
		var n int
		require.NoError(t, db.Get(&n, query, args...))
		return n
	}
	cveDates := func(softwareID int64) map[string]time.Time {
		var rows []struct {
			CVE       string    `db:"cve"`
			CreatedAt time.Time `db:"created_at"`
			UpdatedAt time.Time `db:"updated_at"`
		}
		require.NoError(t, db.Select(&rows, `SELECT cve, created_at, updated_at FROM software_cve WHERE software_id = ?`, softwareID))
		dates := make(map[string]time.Time, len(rows))
		for _, r := range rows {
			dates[r.CVE] = r.CreatedAt.UTC()
			// Moving the date doesn't make the vulnerability look freshly scanned.
			require.False(t, r.UpdatedAt.After(late), r.CVE)
		}
		return dates
	}
	requireGone := func(softwareID int64) {
		for _, table := range []string{"host_software", "software_cve", "software_host_counts", "kernel_host_counts", "software_metadata"} {
			require.Zero(t, count(`SELECT COUNT(*) FROM `+table+` WHERE software_id = ?`, softwareID), table)
		}
	}

	require.Equal(t, []int64{zlibOld}, softwareIDs(zlib))
	require.Equal(t, currentChecksum(zlib), storedChecksum(zlibOld))
	require.Equal(t, []int{1, 2, 3, 4}, hostsOf(zlibOld))
	var lastOpenedAt time.Time
	require.NoError(t, db.Get(&lastOpenedAt, `SELECT last_opened_at FROM host_software WHERE host_id = 4 AND software_id = ?`, zlibOld))
	require.Equal(t, late, lastOpenedAt.UTC())
	require.Equal(t, map[string]time.Time{"CVE-2025-0001": early}, cveDates(zlibOld))
	requireGone(zlibNew)
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM kernel_host_counts WHERE software_id = ?`, zlibOld))

	require.Equal(t, []int64{curlNew}, softwareIDs(curl))
	require.Equal(t, currentChecksum(curl), storedChecksum(curlNew))
	require.Equal(t, []int{1, 2, 3, 4, 5}, hostsOf(curlNew))
	require.Equal(t,
		map[string]time.Time{"CVE-2025-0002": early, "CVE-2025-0003": early, "CVE-2025-0004": early}, cveDates(curlNew))
	require.Equal(t, 1, count(
		`SELECT COUNT(*) FROM software_cve WHERE software_id = ? AND cve = 'CVE-2025-0004' AND source = 1 AND resolved_in_version = '8.5.0'`,
		curlNew))
	requireGone(curlOld)

	require.Equal(t, []int64{tomcatOld}, softwareIDs(tomcat))
	require.Equal(t, currentChecksum(tomcat), storedChecksum(tomcatOld))
	require.Equal(t, []int{1, 2, 3}, hostsOf(tomcatOld))
	requireGone(tomcatNew)

	for i, id := range unpaired {
		require.Equal(t, currentChecksum(unpairedSoftware[i]), storedChecksum(id), unpairedSoftware[i].Name)
		require.Equal(t, []int{1}, hostsOf(id), unpairedSoftware[i].Name)
	}
	for id, checksum := range untouched {
		require.Equal(t, checksum, storedChecksum(id))
		require.Equal(t, []int{1}, hostsOf(id))
	}

	// Installed paths are left for each host's next software report to move.
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM host_software_installed_paths WHERE software_id = ?`, zlibNew))
	require.Equal(t, 2, count(`SELECT COUNT(*) FROM host_software_installed_paths WHERE software_id = ?`, curlOld))
}

// A server that is still running can insert software with the checksum an old row is about to
// get, after the migration looked for duplicates.
func TestUp_20261201175537_SoftwareInsertedMeanwhile(t *testing.T) {
	db := applyUpToPrev(t)

	const insert = `INSERT INTO software (name, version, source, checksum) VALUES (?, ?, ?, ?)`
	jq := fleet.Software{Name: "jq", Version: "1.7", Source: "homebrew_packages"}
	wget := fleet.Software{Name: "wget", Version: "1.24", Source: "homebrew_packages"}
	jqOld := execNoErrLastID(t, db, insert, jq.Name, jq.Version, jq.Source, oldSoftwareChecksum20261201175537(jq))
	wgetOld := execNoErrLastID(t, db, insert, wget.Name, wget.Version, wget.Source, oldSoftwareChecksum20261201175537(wget))

	var dbName string
	require.NoError(t, db.Get(&dbName, `SELECT DATABASE()`))
	server, err := sqlx.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s", testUsername, testPassword, testAddress, dbName))
	require.NoError(t, err)
	t.Cleanup(func() { server.Close() })

	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	// From its first read on, the migration doesn't see what other connections commit.
	var rows int
	require.NoError(t, tx.QueryRow(`SELECT COUNT(*) FROM software`).Scan(&rows))

	jqNew := execNoErrLastID(t, server, insert, jq.Name, jq.Version, jq.Source, currentSoftwareChecksum20261201175537(t, jq))

	require.NoError(t, Up_20261201175537(tx))
	require.NoError(t, tx.Commit())

	storedChecksum := func(id int64) []byte {
		var sum []byte
		require.NoError(t, db.Get(&sum, `SELECT checksum FROM software WHERE id = ?`, id))
		return sum
	}
	// The row that would collide stays as it was, and the rest of its batch is still updated.
	require.Equal(t, oldSoftwareChecksum20261201175537(jq), storedChecksum(jqOld))
	require.Equal(t, currentSoftwareChecksum20261201175537(t, jq), storedChecksum(jqNew))
	require.Equal(t, currentSoftwareChecksum20261201175537(t, wget), storedChecksum(wgetOld))
}
