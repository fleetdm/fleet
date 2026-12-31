package mysql

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

const (
	msStoreInvChatGPTPFN = "OpenAI.Codex_2p2nqsd0c76g0"
	msStoreInvTodosPFN   = "Microsoft.Todos_8wekyb3d8bbwe"
)

func TestSoftwareMicrosoftStoreInventory(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"KeyedRowLinksToStoreTitle", testMSStoreInvKeyedRowLinksToStoreTitle},
		{"KeyedTitleBeatsNameTitle", testMSStoreInvKeyedTitleBeatsNameTitle},
		{"KeyedRowAdoptsNameTitle", testMSStoreInvKeyedRowAdoptsNameTitle},
		{"InstallerTitleKeepsNameMatching", testMSStoreInvInstallerTitleKeepsNameMatching},
		{"LegacyTitleRekeyedThenStoreAdd", testMSStoreInvLegacyTitleRekeyedThenStoreAdd},
		{"TwoFamiliesSplitNameTitle", testMSStoreInvTwoFamiliesSplitNameTitle},
		{"FMAMergeSkipsKeyedTitle", testMSStoreInvFMAMergeSkipsKeyedTitle},
		{"OneKeyTwoNamesInOneBatch", testMSStoreInvOneKeyTwoNamesInOneBatch},
		{"StoreAddRenameGuard", testMSStoreInvStoreAddRenameGuard},
		{"UpgradeTransition", testMSStoreInvUpgradeTransition},
		{"IdenticalIngestNoWrites", testMSStoreInvIdenticalIngestNoWrites},
		{"InventoryFirstThenStoreAdd", testMSStoreInvInventoryFirstThenStoreAdd},
		{"CaseOnlyPackageFamilyNames", testMSStoreInvCaseOnlyPackageFamilyNames},
		{"MSIAndMSIXSameName", testMSStoreInvMSIAndMSIXSameName},
		{"SameNameDifferentPackageFamilyNames", testMSStoreInvSameNameDifferentPFNs},
		{"MSIAndEXEKeepTitles", testMSStoreInvMSIAndEXEKeepTitles},
		{"PackagesNextToStoreTitle", testMSStoreInvPackagesNextToStoreTitle},
		{"UninstallRemovesLink", testMSStoreInvUninstallRemovesLink},
		{"RekeyMovesRowsWithoutPackageFamilyName", testMSStoreInvRekeyMovesRowsWithoutPFN},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

type msStoreInvTitle struct {
	ID               uint    `db:"id"`
	Name             string  `db:"name"`
	ApplicationID    *string `db:"application_id"`
	UpgradeCode      *string `db:"upgrade_code"`
	UniqueIdentifier string  `db:"unique_identifier"`
}

// msStoreInvProgram builds a programs row the way Windows ingestion does: the upgrade code is
// always set, and the package family name only for MSIX packages.
func msStoreInvProgram(name, pfn, upgradeCode string) fleet.Software {
	sw := fleet.Software{Name: name, Version: "1.0", Source: "programs", UpgradeCode: new(upgradeCode)}
	if pfn != "" {
		sw.ApplicationID = new(pfn)
	}
	return sw
}

func msStoreInvInsertTitle(t *testing.T, ds *Datastore, stmt string, args ...any) uint {
	res, err := ds.writer(t.Context()).ExecContext(t.Context(), stmt, args...)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return uint(id) //nolint:gosec // dismiss G115
}

// msStoreInvSeedStoreTitle writes a title the way a Microsoft Store add does.
func msStoreInvSeedStoreTitle(t *testing.T, ds *Datastore, name, pfn string) uint {
	return msStoreInvInsertTitle(t, ds,
		`INSERT INTO software_titles (name, source, application_id, extension_for) VALUES (?, 'programs', ?, '')`, name, pfn)
}

// msStoreInvSeedNameTitle writes a name-keyed title the way inventory does for a program without keys.
func msStoreInvSeedNameTitle(t *testing.T, ds *Datastore, name string) uint {
	return msStoreInvInsertTitle(t, ds,
		`INSERT INTO software_titles (name, source, extension_for, upgrade_code) VALUES (?, 'programs', '', '')`, name)
}

func msStoreInvNewHost(t *testing.T, ds *Datastore, name string) *fleet.Host {
	return test.NewHost(t, ds, name, "", name+"key", name+"uuid", time.Now(), test.WithPlatform("windows"))
}

func msStoreInvIngest(t *testing.T, ds *Datastore, hostID uint, software ...fleet.Software) *fleet.UpdateHostSoftwareDBResult {
	res, err := ds.UpdateHostSoftware(t.Context(), hostID, software)
	require.NoError(t, err)
	return res
}

// msStoreInvHostTitleIDs returns the title of each software row on the host, keyed by name and
// package family name.
func msStoreInvHostTitleIDs(t *testing.T, ds *Datastore, hostID uint) map[string]uint {
	var rows []struct {
		Name          string  `db:"name"`
		ApplicationID *string `db:"application_id"`
		TitleID       *uint   `db:"title_id"`
	}
	require.NoError(t, sqlx.SelectContext(t.Context(), ds.reader(t.Context()), &rows, `
		SELECT s.name, s.application_id, s.title_id
		FROM host_software hs JOIN software s ON s.id = hs.software_id
		WHERE hs.host_id = ?`, hostID))
	titles := make(map[string]uint, len(rows))
	for _, r := range rows {
		require.NotNil(t, r.TitleID, "software %q has no title", r.Name)
		key := r.Name + "|"
		if r.ApplicationID != nil {
			key += *r.ApplicationID
		}
		titles[key] = *r.TitleID
	}
	return titles
}

func msStoreInvGetTitle(t *testing.T, ds *Datastore, id uint) msStoreInvTitle {
	var title msStoreInvTitle
	require.NoError(t, sqlx.GetContext(t.Context(), ds.reader(t.Context()), &title,
		`SELECT id, name, application_id, upgrade_code, unique_identifier FROM software_titles WHERE id = ?`, id))
	return title
}

func msStoreInvTitlesByName(t *testing.T, ds *Datastore, name string) []msStoreInvTitle {
	var titles []msStoreInvTitle
	require.NoError(t, sqlx.SelectContext(t.Context(), ds.reader(t.Context()), &titles,
		`SELECT id, name, application_id, upgrade_code, unique_identifier FROM software_titles WHERE name = ? AND source = 'programs' ORDER BY id`, name))
	return titles
}

func msStoreInvSyncCounts(t *testing.T, ds *Datastore) {
	require.NoError(t, ds.SyncHostsSoftware(t.Context(), time.Now()))
	require.NoError(t, ds.SyncHostsSoftwareTitles(t.Context(), time.Now()))
}

func msStoreInvTitleHostsCount(t *testing.T, ds *Datastore, titleID uint) uint {
	var count uint
	require.NoError(t, sqlx.GetContext(t.Context(), ds.reader(t.Context()), &count,
		`SELECT COALESCE(MAX(hosts_count), 0) FROM software_titles_host_counts WHERE software_title_id = ? AND global_stats = 1`, titleID))
	return count
}

func testMSStoreInvKeyedRowLinksToStoreTitle(t *testing.T, ds *Datastore) {
	storeTitle := msStoreInvSeedStoreTitle(t, ds, "ChatGPT", msStoreInvChatGPTPFN)

	// A second-language host reports a localized name for the same package.
	for i, name := range []string{"ChatGPT", "ChatGPT – Deutsch"} {
		host := msStoreInvNewHost(t, ds, name)
		msStoreInvIngest(t, ds, host.ID, msStoreInvProgram(name, msStoreInvChatGPTPFN, ""))
		require.Equal(t, map[string]uint{name + "|" + msStoreInvChatGPTPFN: storeTitle}, msStoreInvHostTitleIDs(t, ds, host.ID))

		msStoreInvSyncCounts(t, ds)
		require.EqualValues(t, i+1, msStoreInvTitleHostsCount(t, ds, storeTitle))
	}
}

func testMSStoreInvKeyedTitleBeatsNameTitle(t *testing.T, ds *Datastore) {
	storeTitle := msStoreInvSeedStoreTitle(t, ds, "ChatGPT", msStoreInvChatGPTPFN)
	nameTitle := msStoreInvSeedNameTitle(t, ds, "ChatGPT")

	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID,
		msStoreInvProgram("ChatGPT", msStoreInvChatGPTPFN, ""),
		msStoreInvProgram("ChatGPT", "", ""),
	)
	require.Equal(t, map[string]uint{
		"ChatGPT|" + msStoreInvChatGPTPFN: storeTitle,
		"ChatGPT|":                        nameTitle,
	}, msStoreInvHostTitleIDs(t, ds, host.ID))
}

func testMSStoreInvKeyedRowAdoptsNameTitle(t *testing.T, ds *Datastore) {
	nameTitle := msStoreInvSeedNameTitle(t, ds, "ChatGPT")

	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("ChatGPT", msStoreInvChatGPTPFN, ""))
	require.Equal(t, map[string]uint{"ChatGPT|" + msStoreInvChatGPTPFN: nameTitle}, msStoreInvHostTitleIDs(t, ds, host.ID))
	require.Equal(t, []msStoreInvTitle{
		{ID: nameTitle, Name: "ChatGPT", ApplicationID: new(msStoreInvChatGPTPFN), UpgradeCode: new(""), UniqueIdentifier: msStoreInvChatGPTPFN},
	}, msStoreInvTitlesByName(t, ds, "ChatGPT"))
}

func testMSStoreInvInstallerTitleKeepsNameMatching(t *testing.T, ds *Datastore) {
	const slackPFN = "91750D7E.Slack_8she8kybcnzg4"
	installerTitle := msStoreInvSeedNameTitle(t, ds, "Slack")
	scriptID := msStoreInvInsertTitle(t, ds, `INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(MD5('echo')), 'echo')`)
	msStoreInvInsertTitle(t, ds, `INSERT INTO software_installers
		(global_or_team_id, title_id, storage_id, filename, extension, version, platform, package_ids,
		 install_script_content_id, uninstall_script_content_id, patch_query)
		VALUES (0, ?, 'sid', 'slack.exe', 'exe', '4.0', 'windows', '', ?, ?, '')`, installerTitle, scriptID, scriptID)

	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("Slack", slackPFN, ""), msStoreInvProgram("Slack", "", ""))
	require.Equal(t, map[string]uint{"Slack|" + slackPFN: installerTitle, "Slack|": installerTitle}, msStoreInvHostTitleIDs(t, ds, host.ID))
	require.Equal(t, []msStoreInvTitle{
		{ID: installerTitle, Name: "Slack", UpgradeCode: new(""), UniqueIdentifier: "Slack"},
	}, msStoreInvTitlesByName(t, ds, "Slack"))
}

func testMSStoreInvLegacyTitleRekeyedThenStoreAdd(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	legacy := msStoreInvSeedNameTitle(t, ds, "Microsoft.Todos")

	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("Microsoft.Todos", msStoreInvTodosPFN, ""))
	require.Equal(t, map[string]uint{"Microsoft.Todos|" + msStoreInvTodosPFN: legacy}, msStoreInvHostTitleIDs(t, ds, host.ID))
	require.Equal(t, msStoreInvTodosPFN, msStoreInvGetTitle(t, ds, legacy).UniqueIdentifier)

	var added uint
	require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		added, err = ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, &fleet.VPPApp{
			Name: "Microsoft To Do", BundleIdentifier: msStoreInvTodosPFN, AdamID: "9NBLGGH5R558", Platform: fleet.WindowsPlatform,
		})
		return err
	}))
	require.Equal(t, legacy, added)
	require.Equal(t, msStoreInvTitle{
		ID: legacy, Name: "Microsoft To Do", ApplicationID: new(msStoreInvTodosPFN), UpgradeCode: new(""), UniqueIdentifier: msStoreInvTodosPFN,
	}, msStoreInvGetTitle(t, ds, legacy))
}

func testMSStoreInvTwoFamiliesSplitNameTitle(t *testing.T, ds *Datastore) {
	const (
		pfnA = "Contoso.Notes_8wekyb3d8bbwe"
		pfnB = "Fabrikam.Notes_1234567890abc"
	)
	legacy := msStoreInvSeedNameTitle(t, ds, "Notes")

	// One batch: both families and an EXE all match the name-keyed title by name.
	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID,
		msStoreInvProgram("Notes", pfnA, ""), msStoreInvProgram("Notes", pfnB, ""), msStoreInvProgram("Notes", "", ""))
	titles := msStoreInvHostTitleIDs(t, ds, host.ID)
	require.Len(t, titles, 3)
	titleA, titleB, exeTitle := titles["Notes|"+pfnA], titles["Notes|"+pfnB], titles["Notes|"]
	require.Len(t, map[uint]struct{}{titleA: {}, titleB: {}, exeTitle: {}}, 3)

	// One family takes the name-keyed title, whichever came first.
	require.Contains(t, []uint{titleA, titleB}, legacy)
	require.Equal(t, new(pfnA), msStoreInvGetTitle(t, ds, titleA).ApplicationID)
	require.Equal(t, new(pfnB), msStoreInvGetTitle(t, ds, titleB).ApplicationID)
	require.Equal(t, msStoreInvTitle{ID: exeTitle, Name: "Notes", UpgradeCode: new(""), UniqueIdentifier: "Notes"}, msStoreInvGetTitle(t, ds, exeTitle))
}

func testMSStoreInvFMAMergeSkipsKeyedTitle(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const pfn = "Granola.Granola_1234567890abc"
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Inventory first, so both versioned titles exist before the installer's title.
	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("Granola 7.373.2", pfn, ""), msStoreInvProgram("Granola 7.373.1", "", ""))
	titles := msStoreInvHostTitleIDs(t, ds, host.ID)
	keyed := titles["Granola 7.373.2|"+pfn]

	destination := addWindowsFMAWithInstaller(t, ds, user.ID, "Granola", "Granola", "granola/windows")
	require.NoError(t, ds.ReconcileWindowsMaintainedAppSoftwareTitles(ctx))

	titles = msStoreInvHostTitleIDs(t, ds, host.ID)
	require.Equal(t, keyed, titles["Granola 7.373.2|"+pfn])
	require.Equal(t, new(pfn), msStoreInvGetTitle(t, ds, keyed).ApplicationID)
	require.Equal(t, destination, titles["Granola 7.373.1|"], "control: the unkeyed versioned title merges")
}

func testMSStoreInvOneKeyTwoNamesInOneBatch(t *testing.T, ds *Datastore) {
	english := msStoreInvProgram("ChatGPT", msStoreInvChatGPTPFN, "")
	german := msStoreInvProgram("ChatGPT – Deutsch", msStoreInvChatGPTPFN, "")
	german.Version = "2.0"

	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, english, german)
	titles := msStoreInvHostTitleIDs(t, ds, host.ID)
	require.Len(t, titles, 2)
	titleID := titles["ChatGPT|"+msStoreInvChatGPTPFN]
	require.Equal(t, titleID, titles["ChatGPT – Deutsch|"+msStoreInvChatGPTPFN])

	var keyed []msStoreInvTitle
	require.NoError(t, sqlx.SelectContext(t.Context(), ds.reader(t.Context()), &keyed,
		`SELECT id, name, application_id, upgrade_code, unique_identifier FROM software_titles WHERE application_id = ?`, msStoreInvChatGPTPFN))
	require.Len(t, keyed, 1)
	require.Equal(t, titleID, keyed[0].ID)
	require.Contains(t, []string{"ChatGPT", "ChatGPT – Deutsch"}, keyed[0].Name)
}

func testMSStoreInvStoreAddRenameGuard(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	storeAdd := func(name, pfn string) uint {
		var id uint
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			var err error
			id, err = ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, &fleet.VPPApp{
				Name: name, BundleIdentifier: pfn, AdamID: "9MSPC6MP8FM4", Platform: fleet.WindowsPlatform,
			})
			return err
		}))
		return id
	}

	// Adoption keys the name-keyed title, and the rename gives it the Store app's casing.
	const notepadPFN = "NotepadPlusPlus_7njy0v32s6xk6"
	adopted := msStoreInvSeedNameTitle(t, ds, "notepad++")
	require.Equal(t, adopted, storeAdd("Notepad++", notepadPFN))
	require.Equal(t, msStoreInvTitle{
		ID: adopted, Name: "Notepad++", ApplicationID: new(notepadPFN), UpgradeCode: new(""), UniqueIdentifier: notepadPFN,
	}, msStoreInvGetTitle(t, ds, adopted))

	// A title whose name is the package family name is keyed by its name, so the add finds it but doesn't rename it.
	nameIsKey := msStoreInvSeedNameTitle(t, ds, msStoreInvChatGPTPFN)
	require.Equal(t, nameIsKey, storeAdd("ChatGPT", msStoreInvChatGPTPFN))
	require.Equal(t, msStoreInvTitle{
		ID: nameIsKey, Name: msStoreInvChatGPTPFN, UpgradeCode: new(""), UniqueIdentifier: msStoreInvChatGPTPFN,
	}, msStoreInvGetTitle(t, ds, nameIsKey))
}

func testMSStoreInvUpgradeTransition(t *testing.T, ds *Datastore) {
	storeTitle := msStoreInvSeedStoreTitle(t, ds, "ChatGPT", msStoreInvChatGPTPFN)
	nameTitle := msStoreInvSeedNameTitle(t, ds, "ChatGPT")
	host := msStoreInvNewHost(t, ds, "host")

	// Before the upgrade, ingestion doesn't report package family names.
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("ChatGPT", "", ""))
	require.Equal(t, map[string]uint{"ChatGPT|": nameTitle}, msStoreInvHostTitleIDs(t, ds, host.ID))
	msStoreInvSyncCounts(t, ds)
	require.EqualValues(t, 1, msStoreInvTitleHostsCount(t, ds, nameTitle))

	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("ChatGPT", msStoreInvChatGPTPFN, ""))
	require.Equal(t, map[string]uint{"ChatGPT|" + msStoreInvChatGPTPFN: storeTitle}, msStoreInvHostTitleIDs(t, ds, host.ID))
	msStoreInvSyncCounts(t, ds)
	require.EqualValues(t, 1, msStoreInvTitleHostsCount(t, ds, storeTitle))
	require.Zero(t, msStoreInvTitleHostsCount(t, ds, nameTitle))
}

func testMSStoreInvIdenticalIngestNoWrites(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	msStoreInvSeedStoreTitle(t, ds, "ChatGPT", msStoreInvChatGPTPFN)
	host := msStoreInvNewHost(t, ds, "host")
	report := func() []fleet.Software {
		return []fleet.Software{
			msStoreInvProgram("ChatGPT", msStoreInvChatGPTPFN, ""),
			msStoreInvProgram("Microsoft.Todos", msStoreInvTodosPFN, ""),
			msStoreInvProgram("Notepad++", "", ""),
		}
	}

	res := msStoreInvIngest(t, ds, host.ID, report()...)
	require.Len(t, res.Inserted, 3)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_updates SET software_updated_at = '2020-01-01 00:00:00' WHERE host_id = ?`, host.ID)
		return err
	})

	res = msStoreInvIngest(t, ds, host.ID, report()...)
	require.Empty(t, res.Inserted)
	require.Empty(t, res.Deleted)
	var untouched bool
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &untouched,
		`SELECT software_updated_at = '2020-01-01 00:00:00' FROM host_updates WHERE host_id = ?`, host.ID))
	require.True(t, untouched)
}

func testMSStoreInvInventoryFirstThenStoreAdd(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// With a Store title, the package name osquery reports links to it.
	todo := msStoreInvSeedStoreTitle(t, ds, "Microsoft To Do", msStoreInvTodosPFN)
	host1 := msStoreInvNewHost(t, ds, "host1")
	msStoreInvIngest(t, ds, host1.ID, msStoreInvProgram("Microsoft.Todos", msStoreInvTodosPFN, ""))
	require.Equal(t, map[string]uint{"Microsoft.Todos|" + msStoreInvTodosPFN: todo}, msStoreInvHostTitleIDs(t, ds, host1.ID))

	// Without one, inventory creates a keyed title that a later Store add takes and renames.
	const pfn = "SpotifyAB.SpotifyMusic_zpdnekdrzrea0"
	host2 := msStoreInvNewHost(t, ds, "host2")
	msStoreInvIngest(t, ds, host2.ID, msStoreInvProgram("SpotifyAB.SpotifyMusic", pfn, ""))
	spotify := msStoreInvHostTitleIDs(t, ds, host2.ID)["SpotifyAB.SpotifyMusic|"+pfn]
	require.Equal(t, msStoreInvTitle{
		ID: spotify, Name: "SpotifyAB.SpotifyMusic", ApplicationID: new(pfn), UpgradeCode: new(""), UniqueIdentifier: pfn,
	}, msStoreInvGetTitle(t, ds, spotify))

	var added uint
	require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		added, err = ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, &fleet.VPPApp{
			Name: "Spotify - Music and Podcasts", BundleIdentifier: pfn, AdamID: "9NCBCSZSJRSB", Platform: fleet.WindowsPlatform,
		})
		return err
	}))
	require.Equal(t, spotify, added)
	require.Equal(t, "Spotify - Music and Podcasts", msStoreInvGetTitle(t, ds, spotify).Name)

	// Ingestion doesn't rename it back.
	host3 := msStoreInvNewHost(t, ds, "host3")
	msStoreInvIngest(t, ds, host3.ID, msStoreInvProgram("SpotifyAB.SpotifyMusic", pfn, ""))
	require.Equal(t, map[string]uint{"SpotifyAB.SpotifyMusic|" + pfn: spotify}, msStoreInvHostTitleIDs(t, ds, host3.ID))
	require.Equal(t, "Spotify - Music and Podcasts", msStoreInvGetTitle(t, ds, spotify).Name)
}

func testMSStoreInvCaseOnlyPackageFamilyNames(t *testing.T, ds *Datastore) {
	const (
		name  = "Microsoft.Windows.Apprep.ChxApp"
		lower = "Microsoft.Windows.Apprep.ChxApp_cw5n1h2txyewy"
		upper = "Microsoft.Windows.AppRep.ChxApp_cw5n1h2txyewy"
	)

	// The first host creates the title. The second reports another version, so its new rows find it.
	var titleID uint
	for _, version := range []string{"1.0", "2.0"} {
		host := msStoreInvNewHost(t, ds, "host"+version)
		lowerRow, upperRow := msStoreInvProgram(name, lower, ""), msStoreInvProgram(name, upper, "")
		lowerRow.Version, upperRow.Version = version, version
		msStoreInvIngest(t, ds, host.ID, lowerRow, upperRow)
		titles := msStoreInvHostTitleIDs(t, ds, host.ID)
		require.Len(t, titles, 2)
		if titleID == 0 {
			titleID = titles[name+"|"+lower]
		}
		require.Equal(t, map[string]uint{name + "|" + lower: titleID, name + "|" + upper: titleID}, titles)
	}
	require.Len(t, msStoreInvTitlesByName(t, ds, name), 1)
}

func testMSStoreInvMSIAndMSIXSameName(t *testing.T, ds *Datastore) {
	const (
		pfn         = "91750D7E.Slack_8she8kybcnzg4"
		upgradeCode = "{F5A9DA5C-6E1E-4B5F-9B0D-6E0E2F6E7D11}"
	)
	msi := msStoreInvProgram("Slack", "", upgradeCode)
	msix := msStoreInvProgram("Slack", pfn, "")

	// Both on one host, first seen together.
	host1 := msStoreInvNewHost(t, ds, "host1")
	msStoreInvIngest(t, ds, host1.ID, msi, msix)
	titles := msStoreInvHostTitleIDs(t, ds, host1.ID)
	msiTitle, msixTitle := titles["Slack|"], titles["Slack|"+pfn]
	require.NotEqual(t, msiTitle, msixTitle)
	require.ElementsMatch(t, []msStoreInvTitle{
		{ID: msiTitle, Name: "Slack", UpgradeCode: new(upgradeCode), UniqueIdentifier: upgradeCode},
		{ID: msixTitle, Name: "Slack", ApplicationID: new(pfn), UpgradeCode: new(""), UniqueIdentifier: pfn},
	}, msStoreInvTitlesByName(t, ds, "Slack"))

	// An MSIX first seen where only the MSI title exists gets its own title too.
	const zoomPFN = "Zoom.ZoomRooms_1234567890abc"
	host2 := msStoreInvNewHost(t, ds, "host2")
	msStoreInvIngest(t, ds, host2.ID, msStoreInvProgram("Zoom", "", "{11111111-2222-3333-4444-555555555555}"))
	zoomMSI := msStoreInvHostTitleIDs(t, ds, host2.ID)["Zoom|"]
	host3 := msStoreInvNewHost(t, ds, "host3")
	msStoreInvIngest(t, ds, host3.ID, msStoreInvProgram("Zoom", zoomPFN, ""))
	zoomMSIX := msStoreInvHostTitleIDs(t, ds, host3.ID)["Zoom|"+zoomPFN]
	require.NotEqual(t, zoomMSI, zoomMSIX)
	require.Equal(t, new(zoomPFN), msStoreInvGetTitle(t, ds, zoomMSIX).ApplicationID)
}

func testMSStoreInvSameNameDifferentPFNs(t *testing.T, ds *Datastore) {
	const (
		pfnA = "Contoso.Notes_8wekyb3d8bbwe"
		pfnB = "Fabrikam.Notes_1234567890abc"
	)
	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("Notes", pfnA, ""), msStoreInvProgram("Notes", pfnB, ""))
	titles := msStoreInvHostTitleIDs(t, ds, host.ID)
	require.Len(t, titles, 2)
	for _, pfn := range []string{pfnA, pfnB} {
		require.Equal(t, new(pfn), msStoreInvGetTitle(t, ds, titles["Notes|"+pfn]).ApplicationID)
	}
}

func testMSStoreInvMSIAndEXEKeepTitles(t *testing.T, ds *Datastore) {
	const upgradeCode = "{23170F69-40C1-2702-2408-000001000000}"
	// Same-named Store titles must not take rows without a package family name.
	msStoreInvSeedStoreTitle(t, ds, "7-Zip", "7zip.7zip_5ry6n0jpk2hqm")
	msStoreInvSeedStoreTitle(t, ds, "Notepad++", "NotepadPlusPlus_7njy0v32s6xk6")

	host := msStoreInvNewHost(t, ds, "host")
	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("7-Zip", "", upgradeCode), msStoreInvProgram("Notepad++", "", ""))
	titles := msStoreInvHostTitleIDs(t, ds, host.ID)

	cases := []struct {
		name string
		want msStoreInvTitle
	}{
		{"7-Zip", msStoreInvTitle{Name: "7-Zip", UpgradeCode: new(upgradeCode), UniqueIdentifier: upgradeCode}},
		{"Notepad++", msStoreInvTitle{Name: "Notepad++", UpgradeCode: new(""), UniqueIdentifier: "Notepad++"}},
	}
	for _, c := range cases {
		c.want.ID = titles[c.name+"|"]
		require.Equal(t, c.want, msStoreInvGetTitle(t, ds, c.want.ID))
	}
}

func testMSStoreInvUninstallRemovesLink(t *testing.T, ds *Datastore) {
	storeTitle := msStoreInvSeedStoreTitle(t, ds, "ChatGPT", msStoreInvChatGPTPFN)
	host := msStoreInvNewHost(t, ds, "host")
	other := msStoreInvProgram("Notepad++", "", "")

	msStoreInvIngest(t, ds, host.ID, msStoreInvProgram("ChatGPT", msStoreInvChatGPTPFN, ""), other)
	msStoreInvSyncCounts(t, ds)
	require.EqualValues(t, 1, msStoreInvTitleHostsCount(t, ds, storeTitle))

	msStoreInvIngest(t, ds, host.ID, other)
	titles := msStoreInvHostTitleIDs(t, ds, host.ID)
	require.Len(t, titles, 1)
	require.NotContains(t, titles, "ChatGPT|"+msStoreInvChatGPTPFN)
	msStoreInvSyncCounts(t, ds)
	require.Zero(t, msStoreInvTitleHostsCount(t, ds, storeTitle))
}

// An MSI's upgrade code and a Store app's package family name each key their own title, so an MSI never
// lands on, or conflicts with, a same-named Store title. A package without an upgrade code matches it by name.
func testMSStoreInvPackagesNextToStoreTitle(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "admin", "admin@example.com", true)
	newFleet := func(name string) uint {
		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: name})
		require.NoError(t, err)
		return tm.ID
	}
	storeFleet, otherFleet, msiFirstFleet := newFleet("store"), newFleet("other"), newFleet("msi first")
	addStore := func(fleetID uint) (uint, error) {
		app, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name: "ChatGPT", BundleIdentifier: msStoreInvChatGPTPFN, AdamID: "9PLM9XGG6VKS", Platform: fleet.WindowsPlatform,
			InstallScript: new("install"), UninstallScript: new("uninstall"),
		}, &fleetID, nil)
		if err != nil {
			return 0, err
		}
		return app.TitleID, nil
	}
	addPackage := func(fleetID uint, ext, upgradeCode string) (uint, error) {
		tfr, err := fleet.NewTempFileReader(strings.NewReader(ext+upgradeCode), t.TempDir)
		require.NoError(t, err)
		_, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript: "install", UninstallScript: "uninstall", InstallerFile: tfr,
			StorageID: fmt.Sprintf("%d-%s-%s", fleetID, ext, upgradeCode), Filename: "chatgpt." + ext,
			Title: "ChatGPT", Version: "1.0", Source: "programs", Extension: ext, Platform: "windows",
			UpgradeCode: upgradeCode, UserID: user.ID, TeamID: &fleetID, ValidatedLabels: &fleet.LabelIdentsWithScope{},
		})
		return titleID, err
	}
	const upgradeCodeA, upgradeCodeB = "{3F2504E0-4F89-11D3-9A0C-0305E82C3301}", "{3F2504E0-4F89-11D3-9A0C-0305E82C3302}"

	storeTitle, err := addStore(storeFleet)
	require.NoError(t, err)

	// An MSI gets its own title on the Store app's fleet and on another one.
	msiTitle, err := addPackage(storeFleet, "msi", upgradeCodeA)
	require.NoError(t, err)
	require.NotEqual(t, storeTitle, msiTitle)
	require.Equal(t, msStoreInvTitle{ID: msiTitle, Name: "ChatGPT", UpgradeCode: new(upgradeCodeA), UniqueIdentifier: upgradeCodeA},
		msStoreInvGetTitle(t, ds, msiTitle))
	otherMSITitle, err := addPackage(otherFleet, "msi", upgradeCodeA)
	require.NoError(t, err)
	require.Equal(t, msiTitle, otherMSITitle)

	// A package without an upgrade code matches the Store title by name.
	_, err = addPackage(storeFleet, "exe", "")
	require.ErrorContains(t, err, fmt.Sprintf(fleet.SoftwareAlreadyHasMicrosoftStoreAppMessage, "ChatGPT", "store"))
	exeTitle, err := addPackage(otherFleet, "exe", "")
	require.NoError(t, err)
	require.Equal(t, storeTitle, exeTitle)

	// A Store app added after an MSI on the same fleet doesn't take the MSI's title.
	msiFirstTitle, err := addPackage(msiFirstFleet, "msi", upgradeCodeB)
	require.NoError(t, err)
	storeAfterMSI, err := addStore(msiFirstFleet)
	require.NoError(t, err)
	require.Equal(t, storeTitle, storeAfterMSI)
	require.NotEqual(t, msiFirstTitle, storeAfterMSI)
}

func testMSStoreInvRekeyMovesRowsWithoutPFN(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const pfn = "Contoso.Widget_8wekyb3d8bbwe"
	// A different program with the same name, reported without a package family name.
	classic := msStoreInvProgram("Widget", "", "")
	classic.Version = "3.1"
	msix := msStoreInvProgram("Widget", pfn, "")

	hostA := msStoreInvNewHost(t, ds, "hostA")
	hostB := msStoreInvNewHost(t, ds, "hostB")
	hostC := msStoreInvNewHost(t, ds, "hostC")

	msStoreInvIngest(t, ds, hostA.ID, classic)
	keyedTitle := msStoreInvHostTitleIDs(t, ds, hostA.ID)["Widget|"]

	// Host B's package re-keys the title in place and keeps its id. Host A's row moves to a name-keyed title.
	msStoreInvIngest(t, ds, hostB.ID, msix)
	require.Equal(t, map[string]uint{"Widget|" + pfn: keyedTitle}, msStoreInvHostTitleIDs(t, ds, hostB.ID))
	nameTitle := msStoreInvHostTitleIDs(t, ds, hostA.ID)["Widget|"]
	require.NotEqual(t, keyedTitle, nameTitle)
	require.Equal(t, []msStoreInvTitle{
		{ID: keyedTitle, Name: "Widget", ApplicationID: new(pfn), UpgradeCode: new(""), UniqueIdentifier: pfn},
		{ID: nameTitle, Name: "Widget", UpgradeCode: new(""), UniqueIdentifier: "Widget"},
	}, msStoreInvTitlesByName(t, ds, "Widget"))

	// A host first seen after the re-key matches host A's software row and follows it.
	msStoreInvIngest(t, ds, hostC.ID, classic)
	require.Equal(t, map[string]uint{"Widget|": nameTitle}, msStoreInvHostTitleIDs(t, ds, hostC.ID))

	hostnames := func(titleID uint) []string {
		hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{SoftwareTitleIDFilter: &titleID})
		require.NoError(t, err)
		names := make([]string, 0, len(hosts))
		for _, h := range hosts {
			names = append(names, h.Hostname)
		}
		return names
	}
	msStoreInvSyncCounts(t, ds)
	require.EqualValues(t, 1, msStoreInvTitleHostsCount(t, ds, keyedTitle))
	require.EqualValues(t, 2, msStoreInvTitleHostsCount(t, ds, nameTitle))
	require.ElementsMatch(t, []string{"hostB"}, hostnames(keyedTitle))
	require.ElementsMatch(t, []string{"hostA", "hostC"}, hostnames(nameTitle))

	// Host A's agent starts reporting the package family name.
	msStoreInvIngest(t, ds, hostA.ID, msix)
	require.Equal(t, map[string]uint{"Widget|" + pfn: keyedTitle}, msStoreInvHostTitleIDs(t, ds, hostA.ID))
	msStoreInvSyncCounts(t, ds)
	require.EqualValues(t, 2, msStoreInvTitleHostsCount(t, ds, keyedTitle))
	require.EqualValues(t, 1, msStoreInvTitleHostsCount(t, ds, nameTitle))
	require.ElementsMatch(t, []string{"hostA", "hostB"}, hostnames(keyedTitle))
	require.ElementsMatch(t, []string{"hostC"}, hostnames(nameTitle))
}
