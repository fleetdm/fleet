package service

// Microsoft Store apps in Windows software inventory: hosts report `application_id` (the package
// family name) with their `programs` rows and the rows match titles by it.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

const (
	invChatGPTPFN   = "OpenAI.Codex_2p2nqsd0c76g0"
	invWhatsAppPFN  = "5319275A.WhatsAppDesktop_cv1g1gvanyjgm"
	invWhatsAppID   = "9NKSQGP7F2NH"
	invTodoPFN      = "Microsoft.Todos_8wekyb3d8bbwe"
	invTodoStoreID  = "9NBLGGH5R558"
	invChatGPTStore = "9PLM9XGG6VKS"
)

var invStorePathRe = regexp.MustCompile(`^/v9\.0/(packageManifests|products)/([^/]+)$`)

// invFakeStore serves the ChatGPT fixtures rewritten for the requested Store ID, name, and package family
// name, so inventory tests can add any app without a fixture per app.
func invFakeStore(t *testing.T, apps map[string][2]string) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := invStorePathRe.FindStringSubmatch(r.URL.Path)
		if m == nil {
			http.NotFound(w, r)
			return
		}
		app, ok := apps[strings.ToUpper(m[2])]
		if !ok {
			http.NotFound(w, r)
			return
		}
		kind, market := "manifest", r.URL.Query().Get("Market")
		if m[1] == "products" {
			kind, market = "products", r.URL.Query().Get("market")
		}
		body, err := os.ReadFile(filepath.Join("testdata", "microsoft_store",
			fmt.Sprintf("%s-%s-%s.json", invChatGPTStore, kind, strings.ToUpper(market))))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		out := strings.NewReplacer(invChatGPTStore, strings.ToUpper(m[2]), invChatGPTPFN, app[1], "ChatGPT", app[0]).Replace(string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(out)) //nolint:gosec // test fixture served to the test client
	}))
	t.Cleanup(srv.Close)
	dev_mode.SetOverride("FLEET_DEV_MICROSOFT_STORE_URL", srv.URL, t)
}

type invEnv struct {
	s *withServer
	t *testing.T
}

func newInvEnv(t *testing.T, s *withServer) invEnv {
	appCfg, err := s.ds.AppConfig(t.Context())
	require.NoError(t, err)
	// t.Context() is already canceled when cleanups run.
	t.Cleanup(func() { require.NoError(t, s.ds.SaveAppConfig(context.Background(), appCfg)) })
	s.applyConfig([]byte(`
  features:
    enable_software_inventory: true
`))
	return invEnv{s: s, t: t}
}

func (e invEnv) host(suffix string) *fleet.Host {
	return createOrbitEnrolledHost(e.t, "windows", suffix, e.s.ds)
}

// row builds a Windows `programs` row. An empty pfn omits application_id, as a pre-upgrade agent does.
func invRow(name, version, pfn string) map[string]string {
	r := map[string]string{
		"name": name, "version": version, "type": "Program (Windows)", "source": "programs",
		"vendor": "Vendor", "installed_path": `C:\Program Files\WindowsApps\` + name, "upgrade_code": "",
	}
	if pfn != "" {
		r["application_id"] = pfn
	}
	return r
}

func (e invEnv) report(h *fleet.Host, rows ...map[string]string) {
	key := hostDetailQueryPrefix + "software_windows"
	b, err := json.Marshal(rows)
	require.NoError(e.t, err)
	e.s.DoJSON("POST", "/api/osquery/distributed/write", submitDistributedQueryResultsRequestShim{
		NodeKey:  *h.NodeKey,
		Results:  map[string]json.RawMessage{key: b},
		Statuses: map[string]any{key: 0},
		Messages: map[string]string{},
		Stats:    map[string]*fleet.Stats{},
	}, http.StatusOK, &submitDistributedQueryResultsResponse{})
}

func (e invEnv) sync() {
	require.NoError(e.t, e.s.ds.SyncHostsSoftware(e.t.Context(), time.Now()))
	require.NoError(e.t, e.s.ds.SyncHostsSoftwareTitles(e.t.Context(), time.Now()))
}

func (e invEnv) hostSoftware(h *fleet.Host) []*fleet.HostSoftwareWithInstaller {
	var resp getHostSoftwareResponse
	e.s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", h.ID), nil, http.StatusOK, &resp)
	return resp.Software
}

// titleIDsByName returns the title IDs the host lists for name, in list order.
func (e invEnv) titleIDsByName(h *fleet.Host, name string) []uint {
	var ids []uint
	for _, sw := range e.hostSoftware(h) {
		if sw.Name == name {
			ids = append(ids, sw.ID)
		}
	}
	return ids
}

func (e invEnv) hostsCount(titleID uint) int {
	var n int
	mysqltest.ExecAdhocSQL(e.t, e.s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(e.t.Context(), q, &n,
			`SELECT COALESCE(SUM(hosts_count), 0) FROM software_titles_host_counts WHERE software_title_id = ? AND team_id = 0 AND global_stats = 1`, titleID)
	})
	return n
}

func (e invEnv) seedTitle(name, pfn string) uint {
	var id uint
	mysqltest.ExecAdhocSQL(e.t, e.s.ds, func(q sqlx.ExtContext) error {
		var app *string
		if pfn != "" {
			app = &pfn
		}
		res, err := q.ExecContext(e.t.Context(),
			`INSERT INTO software_titles (name, source, application_id, extension_for) VALUES (?, 'programs', ?, '')`, name, app)
		if err != nil {
			return err
		}
		n, err := res.LastInsertId()
		id = uint(n) //nolint:gosec // test id
		return err
	})
	return id
}

func (e invEnv) titleCount(where string, args ...any) int {
	var n int
	mysqltest.ExecAdhocSQL(e.t, e.s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(e.t.Context(), q, &n, `SELECT COUNT(*) FROM software_titles WHERE `+where, args...)
	})
	return n
}

func (e invEnv) softwareRowCount() int {
	var n int
	mysqltest.ExecAdhocSQL(e.t, e.s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(e.t.Context(), q, &n, `SELECT COUNT(*) FROM software`)
	})
	return n
}

func testInvKeyedTitle(t *testing.T, s *withServer, titleName string, seed func(e invEnv) uint) {
	e := newInvEnv(t, s)
	titleID := seed(e)
	h1, h2 := e.host("en"), e.host("de")

	e.report(h1, invRow("ChatGPT", "1.2025.1", invChatGPTPFN))
	e.report(h2, invRow("ChatGPT Desktop DE", "1.2025.1", invChatGPTPFN))
	e.sync()

	require.Equal(t, []uint{titleID}, e.titleIDsByName(h1, titleName))
	require.Equal(t, []uint{titleID}, e.titleIDsByName(h2, titleName))
	require.Empty(t, e.titleIDsByName(h2, "ChatGPT Desktop DE"))
	require.Equal(t, 1, e.titleCount("application_id = ?", invChatGPTPFN))
	require.Equal(t, 2, e.hostsCount(titleID))

	// An identical report changes nothing.
	rowsBefore := e.softwareRowCount()
	before := e.hostSoftware(h1)
	e.report(h1, invRow("ChatGPT", "1.2025.1", invChatGPTPFN))
	require.Equal(t, rowsBefore, e.softwareRowCount())
	require.Equal(t, before, e.hostSoftware(h1))
	require.Equal(t, 1, e.titleCount("application_id = ?", invChatGPTPFN))
}

func (s *integrationTestSuite) TestInventoryStoreTitleFree() {
	testInvKeyedTitle(s.T(), &s.withServer, "ChatGPT", func(e invEnv) uint { return e.seedTitle("ChatGPT", invChatGPTPFN) })
}

func (s *integrationTestSuite) TestInventoryNameKeyedToStoreTitle() {
	t := s.T()
	e := newInvEnv(t, &s.withServer)
	h := e.host("a")

	e.report(h, invRow("ChatGPT", "1.2025.1", ""))
	e.sync()
	old := e.titleIDsByName(h, "ChatGPT")
	require.Len(t, old, 1)
	require.Equal(t, 1, e.hostsCount(old[0]))

	storeTitle := e.seedTitle("ChatGPT", invChatGPTPFN)
	e.report(h, invRow("ChatGPT", "1.2025.1", invChatGPTPFN))
	e.sync()
	require.Equal(t, []uint{storeTitle}, e.titleIDsByName(h, "ChatGPT"))
	require.Equal(t, 1, e.hostsCount(storeTitle))
	require.Equal(t, 0, e.hostsCount(old[0]))
}

func (s *integrationTestSuite) TestInventoryResourceReferenceName() {
	t := s.T()
	e := newInvEnv(t, &s.withServer)
	h := e.host("a")
	titleID := e.seedTitle("Microsoft To Do", invTodoPFN)

	e.report(h, invRow("Microsoft.Todos", "2.130.1", invTodoPFN))
	e.sync()
	require.Equal(t, []uint{titleID}, e.titleIDsByName(h, "Microsoft To Do"))
	require.Empty(t, e.titleIDsByName(h, "Microsoft.Todos"))
	require.Equal(t, 1, e.hostsCount(titleID))
}

func (s *integrationTestSuite) TestInventoryUninstall() {
	t := s.T()
	e := newInvEnv(t, &s.withServer)
	h := e.host("a")
	titleID := e.seedTitle("ChatGPT", invChatGPTPFN)

	e.report(h, invRow("ChatGPT", "1.2025.1", invChatGPTPFN), invRow("Other App", "1.0", ""))
	e.sync()
	require.Equal(t, []uint{titleID}, e.titleIDsByName(h, "ChatGPT"))
	require.Equal(t, 1, e.hostsCount(titleID))

	e.report(h, invRow("Other App", "1.0", ""))
	e.sync()
	require.Empty(t, e.titleIDsByName(h, "ChatGPT"))
	require.Equal(t, 0, e.hostsCount(titleID))
}

func (s *integrationTestSuite) TestInventoryMSIAndEXEUnchanged() {
	t := s.T()
	e := newInvEnv(t, &s.withServer)
	h1, h2, h3 := e.host("a"), e.host("b"), e.host("c")
	const upgradeCode = "{B7A3C6E1-5D2F-4F7E-9A1B-3C8D2E4F6A10}"
	msi := func(name, version string) map[string]string {
		r := invRow(name, version, "")
		r["upgrade_code"] = upgradeCode
		return r
	}

	e.report(h1, msi("Contoso Suite", "1.0"), invRow("Contoso Tool", "1.0", ""))
	msiIDs := e.titleIDsByName(h1, "Contoso Suite")
	exeIDs := e.titleIDsByName(h1, "Contoso Tool")
	require.Len(t, msiIDs, 1)
	require.Len(t, exeIDs, 1)
	require.Zero(t, e.titleCount("name IN ('Contoso Suite', 'Contoso Tool') AND application_id IS NOT NULL"))

	// The MSI keeps its title by upgrade code when its name changes.
	e.report(h2, msi("Contoso Suite 2", "2.0"), invRow("Contoso Tool", "2.0", ""))
	// The host lists it under the existing title's name, so look it up by title ID.
	var h2IDs []uint
	for _, sw := range e.hostSoftware(h2) {
		h2IDs = append(h2IDs, sw.ID)
	}
	require.Contains(t, h2IDs, msiIDs[0])
	require.Empty(t, e.titleIDsByName(h2, "Contoso Suite 2"))
	require.Equal(t, exeIDs, e.titleIDsByName(h2, "Contoso Tool"))

	// A Store title with the EXE's name doesn't capture rows without a package family name.
	e.seedTitle("Contoso Tool", "Contoso.Tool_abcdefghijklm")
	e.report(h3, invRow("Contoso Tool", "3.0", ""))
	require.Equal(t, exeIDs, e.titleIDsByName(h3, "Contoso Tool"))
}

func (s *integrationTestSuite) TestInventoryMalformedPackageFamilyName() {
	t := s.T()
	e := newInvEnv(t, &s.withServer)
	h := e.host("a")

	for i, bad := range []string{"OpenAI.Codex\u2019_2p2nqsd0c76g0", "Open*AI.Codex_2p2nqsd0c76g0"} {
		name := fmt.Sprintf("Malformed App %d", i)
		titleID := e.seedTitle(name, "")
		e.report(h, invRow(name, "1.0", bad))
		require.Equal(t, []uint{titleID}, e.titleIDsByName(h, name))
		var n int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &n, `SELECT COUNT(*) FROM software WHERE name = ? AND application_id IS NOT NULL`, name)
		})
		require.Zero(t, n)
	}
}

func (s *integrationEnterpriseTestSuite) TestInventoryStoreAddedTitle() {
	t := s.T()
	invFakeStore(t, map[string][2]string{invChatGPTStore: {"ChatGPT", invChatGPTPFN}})
	fleetID := s.invNewFleet(t)
	added, _ := s.msAdd(fleetID, invChatGPTStore, http.StatusOK)

	testInvKeyedTitle(t, &s.withServer, "ChatGPT", func(invEnv) uint { return added.TitleID })
}

func (s *integrationEnterpriseTestSuite) invNewFleet(t *testing.T) uint {
	var resp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new(t.Name())}, http.StatusOK, &resp)
	return resp.Team.ID
}

func (s *integrationEnterpriseTestSuite) TestInventoryAppInstalledBeforeStoreAdd() {
	t := s.T()
	invFakeStore(t, map[string][2]string{invWhatsAppID: {"WhatsApp", invWhatsAppPFN}})
	e := newInvEnv(t, &s.withServer)
	h := e.host("a")

	e.report(h, invRow("WhatsApp", "2.2584.1", invWhatsAppPFN))
	added, _ := s.msAdd(s.invNewFleet(t), invWhatsAppID, http.StatusOK)
	e.report(h, invRow("WhatsApp", "2.2584.1", invWhatsAppPFN))
	e.sync()

	require.Equal(t, []uint{added.TitleID}, e.titleIDsByName(h, "WhatsApp"))
	require.Equal(t, 1, e.hostsCount(added.TitleID))
}

func (s *integrationEnterpriseTestSuite) TestInventoryNameBeforeStoreAdd() {
	t := s.T()
	invFakeStore(t, map[string][2]string{invTodoStoreID: {"Microsoft To Do", invTodoPFN}})
	e := newInvEnv(t, &s.withServer)
	h := e.host("a")

	e.report(h, invRow("Microsoft.Todos", "2.130.1", invTodoPFN))
	fleetID := s.invNewFleet(t)
	added, _ := s.msAdd(fleetID, invTodoStoreID, http.StatusOK)
	e.report(h, invRow("Microsoft.Todos", "2.130.1", invTodoPFN))
	e.sync()

	require.Equal(t, "Microsoft To Do", s.msGetTitle(added.TitleID, fleetID).Name)
	require.Equal(t, []uint{added.TitleID}, e.titleIDsByName(h, "Microsoft To Do"))
	require.Empty(t, e.titleIDsByName(h, "Microsoft.Todos"))
}
