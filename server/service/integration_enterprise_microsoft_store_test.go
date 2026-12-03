package service

// Microsoft Store apps (App Store apps with platform "windows") against a fake Microsoft Store.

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
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	msChatGPTID = "9PLM9XGG6VKS"
	msZDFID     = "9WZDNCRFJ2QK"
)

var msStorePathRe = regexp.MustCompile(`^/v9\.0/(packageManifests|products)/([^/]+)$`)

// fakeMicrosoftStore serves testdata/microsoft_store/<ID>-<manifest|products>-<MARKET>.json. A missing
// fixture or an error-body fixture is a 404.
type fakeMicrosoftStore struct {
	*httptest.Server
	mu         sync.Mutex
	requests   []string
	forcedCode int
}

func newFakeMicrosoftStore(t *testing.T) *fakeMicrosoftStore {
	f := &fakeMicrosoftStore{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.RequestURI())
		code := f.forcedCode
		f.mu.Unlock()
		if code != 0 {
			w.WriteHeader(code)
			return
		}
		m := msStorePathRe.FindStringSubmatch(r.URL.Path)
		if m == nil {
			http.NotFound(w, r)
			return
		}
		kind, market := "manifest", r.URL.Query().Get("Market")
		if m[1] == "products" {
			kind, market = "products", r.URL.Query().Get("market")
		}
		body, err := os.ReadFile(filepath.Join("testdata", "microsoft_store",
			fmt.Sprintf("%s-%s-%s.json", strings.ToUpper(m[2]), kind, strings.ToUpper(market))))
		if err != nil || strings.Contains(string(body), `"code"`) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"DataNotFound"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body) //nolint:gosec // test fixture served to the test client
	}))
	t.Cleanup(f.Close)
	dev_mode.SetOverride("FLEET_DEV_MICROSOFT_STORE_URL", f.URL, t)
	return f
}

func (f *fakeMicrosoftStore) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeMicrosoftStore) setForcedCode(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forcedCode = code
}

type msStoreEnv struct {
	store          *fakeMicrosoftStore
	fleetA, fleetB *fleet.Team
}

func (s *integrationEnterpriseTestSuite) msStoreSetup(t *testing.T) msStoreEnv {
	env := msStoreEnv{store: newFakeMicrosoftStore(t)}
	for i, dst := range []**fleet.Team{&env.fleetA, &env.fleetB} {
		var resp teamResponse
		s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new(fmt.Sprintf("%s-%d", t.Name(), i))}, http.StatusOK, &resp)
		*dst = resp.Team
	}
	return env
}

// msAdd posts to the add endpoint and returns the decoded success body or the error text.
func (s *integrationEnterpriseTestSuite) msAdd(fleetID uint, storeID string, status int, mutate ...func(*addAppStoreAppRequest)) (addAppStoreAppResponse, string) {
	req := &addAppStoreAppRequest{TeamID: &fleetID, AppStoreID: storeID, Platform: fleet.WindowsPlatform}
	for _, m := range mutate {
		m(req)
	}
	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps", req, status)
	defer res.Body.Close()
	if status == http.StatusOK {
		var out addAppStoreAppResponse
		s.Require().NoError(json.NewDecoder(res.Body).Decode(&out))
		return out, ""
	}
	return addAppStoreAppResponse{}, extractServerErrorText(res.Body)
}

func (s *integrationEnterpriseTestSuite) msGetTitle(titleID, fleetID uint) *fleet.SoftwareTitle {
	var resp getSoftwareTitleResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &resp, "fleet_id", fmt.Sprint(fleetID))
	s.Require().NotNil(resp.SoftwareTitle)
	return resp.SoftwareTitle
}

func (s *integrationEnterpriseTestSuite) msVPPAppCount(fleetID uint) int {
	var n int
	mysqltest.ExecAdhocSQL(s.T(), s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &n, `SELECT COUNT(*) FROM vpp_apps_teams WHERE global_or_team_id = ?`, fleetID)
	})
	return n
}

func (s *integrationEnterpriseTestSuite) msUser(t *testing.T, name string, globalRole *string, teams []fleet.UserTeam) *fleet.User {
	u := &fleet.User{Name: name, Email: strings.ToLower(name) + "@example.com", GlobalRole: globalRole, Teams: teams}
	require.NoError(t, u.SetPassword(test.GoodPassword, 10, 10))
	u, err := s.ds.NewUser(t.Context(), u)
	require.NoError(t, err)
	return u
}

var msScriptKeys = []string{"install_script", "uninstall_script", "pre_install_query", "post_install_script"}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsAdd() {
	t := s.T()
	env := s.msStoreSetup(t)

	// A1: add ChatGPT.
	added, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK)
	title := s.msGetTitle(added.TitleID, env.fleetA.ID)
	assert.Equal(t, "ChatGPT", title.Name)
	require.NotNil(t, title.IconUrl)
	assert.True(t, strings.HasPrefix(*title.IconUrl, "https://store-images.s-microsoft.com/"), *title.IconUrl)
	require.Len(t, title.AppStoreApps, 1)
	app := title.AppStoreApps[0]
	assert.Equal(t, msChatGPTID, app.AdamID)
	assert.Equal(t, fleet.WindowsPlatform, app.Platform)
	assert.Empty(t, app.LatestVersion)
	require.NotNil(t, app.InstallScript)
	require.NotNil(t, app.UninstallScript)
	assert.Contains(t, *app.InstallScript, "$MICROSOFT_STORE_ID")
	assert.Contains(t, *app.InstallScript, "$PACKAGE_ID")
	assert.Contains(t, *app.UninstallScript, "$PACKAGE_ID")

	// A19: the JSON shape matches the documented example.
	var raw struct {
		SoftwareTitle struct {
			AppStoreApps []map[string]any `json:"app_store_apps"`
		} `json:"software_title"`
	}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", added.TitleID), nil, http.StatusOK, &raw, "fleet_id", fmt.Sprint(env.fleetA.ID))
	require.Len(t, raw.SoftwareTitle.AppStoreApps, 1)
	for _, k := range append([]string{
		"id", "name", "app_store_id", "platform", "version", "status", "self_service", "automatic_install_policies",
		"labels_include_any", "labels_exclude_any", "labels_include_all", "created_at", "categories", "display_name",
	}, msScriptKeys...) {
		assert.Contains(t, raw.SoftwareTitle.AppStoreApps[0], k)
	}
	assert.Equal(t, "windows", raw.SoftwareTitle.AppStoreApps[0]["platform"])
	assert.Empty(t, raw.SoftwareTitle.AppStoreApps[0]["version"])

	// A3: a lowercase ID is stored uppercase.
	_, _ = s.msAdd(env.fleetB.ID, strings.ToLower(msChatGPTID), http.StatusOK)
	var stored string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &stored,
			`SELECT va.adam_id FROM vpp_apps va JOIN vpp_apps_teams vat ON vat.adam_id = va.adam_id AND vat.platform = va.platform WHERE vat.global_or_team_id = ? AND va.platform = 'windows'`,
			env.fleetB.ID)
	})
	assert.Equal(t, msChatGPTID, stored)

	// A2: ZDF 404s in US and resolves through a later market.
	zdf, _ := s.msAdd(env.fleetA.ID, msZDFID, http.StatusOK)
	assert.Equal(t, "ZDF - Streaming und Live-TV", s.msGetTitle(zdf.TitleID, env.fleetA.ID).Name)
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsAddRejected() {
	t := s.T()
	env := s.msStoreSetup(t)

	// A4: platform is required for a Microsoft Store ID.
	_, msg := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusUnprocessableEntity, func(r *addAppStoreAppRequest) { r.Platform = "" })
	assert.Contains(t, msg, fleet.MicrosoftStorePlatformRequiredMessage)

	// A14: a VPP token doesn't apply to Windows.
	_, msg = s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusUnprocessableEntity, func(r *addAppStoreAppRequest) { r.VPPTokenID = new(uint(1)) })
	assert.Contains(t, msg, "vpp_token_id")

	// A5 to A7.
	for _, c := range []struct{ id, msg string }{
		{"XP99J3KP4XZ4VV", fmt.Sprintf(fleet.MicrosoftStoreClassicAppMessage, "Zoom Workplace")},
		{"9ZZZZZZZZZZZ", fleet.MicrosoftStoreNoListingMessage},
		{"9WZDNCRFHWD2", fleet.MicrosoftStoreNoPackageMessage},
		{"9NBLGGH2JHXJ", fleet.MicrosoftStoreNoPackageMessage},
	} {
		_, msg = s.msAdd(env.fleetA.ID, c.id, http.StatusUnprocessableEntity)
		assert.Contains(t, msg, c.msg, c.id)
	}

	// A8: malformed IDs never reach the Store.
	before := env.store.requestCount()
	for _, id := range []string{" " + msChatGPTID, "https://apps.microsoft.com/detail/" + msChatGPTID} {
		_, msg = s.msAdd(env.fleetA.ID, id, http.StatusUnprocessableEntity)
		assert.Contains(t, msg, fleet.MicrosoftStoreNoListingMessage, id)
	}
	assert.Equal(t, before, env.store.requestCount())

	// A9: a Store failure is a 502.
	env.store.setForcedCode(http.StatusInternalServerError)
	_, msg = s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusBadGateway)
	assert.Contains(t, msg, fleet.MicrosoftStoreUnreachableMessage)
	assert.NotContains(t, msg, "microsoft store:", "the internal cause stays out of the response")

	assert.Zero(t, s.msVPPAppCount(env.fleetA.ID))
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsVersions() {
	t := s.T()
	env := s.msStoreSetup(t)

	first, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK)

	// A10: the same app twice with the default name.
	_, msg := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusConflict)
	assert.Contains(t, msg, fmt.Sprintf(fleet.AppStoreAppAlreadyAddedMessage, "ChatGPT", "a Microsoft Store app", env.fleetA.Name))

	// A20: a named version lands under the same title.
	second, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, func(r *addAppStoreAppRequest) { r.Name = "v2" })
	assert.Equal(t, first.TitleID, second.TitleID)
	assert.NotEqual(t, first.VersionID, second.VersionID)
	assert.Len(t, s.msGetTitle(first.TitleID, env.fleetA.ID).AppStoreApps, 2)

	// A duplicate version name.
	_, msg = s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusConflict, func(r *addAppStoreAppRequest) { r.Name = "v2" })
	assert.Contains(t, msg, "A version named")

	// The 11th version is rejected.
	for i := 3; i <= 10; i++ {
		s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, func(r *addAppStoreAppRequest) { r.Name = fmt.Sprintf("v%d", i) })
	}
	assert.Len(t, s.msGetTitle(first.TitleID, env.fleetA.ID).AppStoreApps, 10)
	s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusBadRequest, func(r *addAppStoreAppRequest) { r.Name = "v11" })
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsScriptVisibility() {
	t := s.T()
	env := s.msStoreSetup(t)
	added, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK)
	host := createOrbitEnrolledHost(t, "windows", "ms-vis", s.ds)
	require.NoError(t, s.ds.AddHostsToTeam(t.Context(), fleet.NewAddHostsToTeamParams(&env.fleetA.ID, []uint{host.ID})))

	// A11: only admin, maintainer, and technician see the scripts and query.
	for _, c := range []struct {
		role string
		sees bool
	}{
		{fleet.RoleObserver, false},
		{fleet.RoleObserverPlus, false},
		{fleet.RoleTechnician, true},
		{fleet.RoleMaintainer, true},
		{fleet.RoleAdmin, true},
	} {
		u := s.msUser(t, "msvis-"+strings.ReplaceAll(c.role, "_", "-"), &c.role, nil)
		s.setTokenForTest(t, u.Email, test.GoodPassword)

		var titleResp struct {
			SoftwareTitle struct {
				AppStoreApps []map[string]any `json:"app_store_apps"`
			} `json:"software_title"`
		}
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", added.TitleID), nil, http.StatusOK, &titleResp, "fleet_id", fmt.Sprint(env.fleetA.ID))
		require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 1, c.role)

		var hostsResp struct {
			SoftwareTitle struct {
				AppStoreApps []map[string]any `json:"app_store_apps"`
			} `json:"software_title"`
		}
		s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &hostsResp,
			"software_title_id", fmt.Sprint(added.TitleID), "fleet_id", fmt.Sprint(env.fleetA.ID))

		for _, apps := range [][]map[string]any{titleResp.SoftwareTitle.AppStoreApps, hostsResp.SoftwareTitle.AppStoreApps} {
			if len(apps) == 0 {
				continue
			}
			for _, k := range msScriptKeys {
				if c.sees {
					assert.Contains(t, apps[0], k, "%s %s", c.role, k)
				} else {
					assert.NotContains(t, apps[0], k, "%s %s", c.role, k)
				}
			}
		}
		if c.sees {
			assert.NotEmpty(t, hostsResp.SoftwareTitle.AppStoreApps, c.role)
		}
	}
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsFleetAuthz() {
	t := s.T()
	env := s.msStoreSetup(t)
	addedB, _ := s.msAdd(env.fleetB.ID, msChatGPTID, http.StatusOK)

	// A13: a maintainer on fleet A can't touch fleet B.
	u := s.msUser(t, "msauthz-maintainer", nil, []fleet.UserTeam{{Team: *env.fleetA, Role: fleet.RoleMaintainer}})
	s.setTokenForTest(t, u.Email, test.GoodPassword)

	s.msAdd(env.fleetB.ID, msZDFID, http.StatusForbidden)
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", addedB.TitleID, addedB.VersionID),
		map[string]any{"fleet_id": env.fleetB.ID, "install_script": "echo hi"}, http.StatusForbidden)

	s.msAdd(env.fleetA.ID, msZDFID, http.StatusOK)
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsConflicts() {
	t := s.T()
	ctx := t.Context()
	env := s.msStoreSetup(t)
	user := s.users["admin1@example.com"]

	// A15: a package titled "ChatGPT" blocks the Store app on the same fleet.
	tfr, err := fleet.NewTempFileReader(strings.NewReader("pkg"), t.TempDir)
	require.NoError(t, err)
	_, _, err = s.ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "install",
		UninstallScript: "uninstall",
		InstallerFile:   tfr,
		StorageID:       "ms-conflict-storage",
		Filename:        "chatgpt.msi",
		Title:           "ChatGPT",
		Version:         "1.0",
		Source:          "programs",
		Extension:       "msi",
		Platform:        "windows",
		UserID:          user.ID,
		TeamID:          &env.fleetA.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	_, msg := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusConflict)
	assert.Contains(t, msg, fmt.Sprintf(fleet.CantAddSoftwareConflictMessage, "ChatGPT", env.fleetA.Name))

	// Another fleet has no conflict.
	s.msAdd(env.fleetB.ID, msChatGPTID, http.StatusOK)

	// A package with a title that already has a Store app is rejected on that fleet.
	tfr, err = fleet.NewTempFileReader(strings.NewReader("pkg"), t.TempDir)
	require.NoError(t, err)
	_, _, err = s.ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "install",
		UninstallScript: "uninstall",
		InstallerFile:   tfr,
		StorageID:       "ms-conflict-storage-b",
		Filename:        "chatgpt.msi",
		Title:           "ChatGPT",
		Version:         "1.0",
		Source:          "programs",
		Extension:       "msi",
		Platform:        "windows",
		UserID:          user.ID,
		TeamID:          &env.fleetB.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.ErrorContains(t, err, fmt.Sprintf(fleet.SoftwareAlreadyHasMicrosoftStoreAppMessage, "ChatGPT", env.fleetB.Name))
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsEditScripts() {
	t := s.T()
	env := s.msStoreSetup(t)

	custom := func(r *addAppStoreAppRequest) {
		r.InstallScript = new("custom install")
		r.UninstallScript = new("custom uninstall")
		r.PreInstallQuery = new("SELECT 1")
		r.PostInstallScript = new("custom post")
	}
	addedA, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, custom)
	addedB, _ := s.msAdd(env.fleetB.ID, msChatGPTID, http.StatusOK, custom)

	version := func(titleID, fleetID uint) *fleet.VPPAppStoreApp {
		apps := s.msGetTitle(titleID, fleetID).AppStoreApps
		require.Len(t, apps, 1)
		return apps[0]
	}
	a := version(addedA.TitleID, env.fleetA.ID)
	assert.Equal(t, "custom install", *a.InstallScript)
	assert.Equal(t, "custom uninstall", *a.UninstallScript)
	assert.Equal(t, "SELECT 1", *a.PreInstallQuery)
	assert.Equal(t, "custom post", *a.PostInstallScript)

	patch := func(body map[string]any, status int) string {
		res := s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", addedA.TitleID, addedA.VersionID), body, status)
		defer res.Body.Close()
		return extractServerErrorText(res.Body)
	}

	// A17: an edit on fleet A leaves fleet B alone.
	patch(map[string]any{"fleet_id": env.fleetA.ID, "install_script": "edited install"}, http.StatusOK)
	assert.Equal(t, "edited install", *version(addedA.TitleID, env.fleetA.ID).InstallScript)
	assert.Equal(t, "custom install", *version(addedB.TitleID, env.fleetB.ID).InstallScript)

	// An empty string clears pre_install_query and post_install_script.
	patch(map[string]any{"fleet_id": env.fleetA.ID, "pre_install_query": "", "post_install_script": ""}, http.StatusOK)
	assert.Empty(t, version(addedA.TitleID, env.fleetA.ID).PreInstallQuery)
	assert.Empty(t, version(addedA.TitleID, env.fleetA.ID).PostInstallScript)
	assert.Equal(t, "SELECT 1", *version(addedB.TitleID, env.fleetB.ID).PreInstallQuery)

	// An empty install_script is invalid.
	patch(map[string]any{"fleet_id": env.fleetA.ID, "install_script": ""}, http.StatusUnprocessableEntity)
	assert.Equal(t, "edited install", *version(addedA.TitleID, env.fleetA.ID).InstallScript)

	// A pre_install_query too long for its column is rejected by name.
	msg := patch(map[string]any{"fleet_id": env.fleetA.ID, "pre_install_query": strings.Repeat("x", 65536)}, http.StatusBadRequest)
	assert.Contains(t, msg, "pre_install_query can't be longer than 65535 bytes")

	// The deprecated route takes the fields too.
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addedA.TitleID),
		map[string]any{"fleet_id": env.fleetA.ID, "version_id": addedA.VersionID, "post_install_script": "deprecated post"}, http.StatusOK)
	assert.Equal(t, "deprecated post", *version(addedA.TitleID, env.fleetA.ID).PostInstallScript)
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsScriptFieldsOtherPlatforms() {
	t := s.T()
	ctx := t.Context()
	env := s.msStoreSetup(t)
	test.CreateInsertGlobalVPPToken(t, s.ds)

	// A18: the four fields are Windows only. Seed one app per platform, then add and edit with each field.
	displayName := map[fleet.InstallableDevicePlatform]string{
		fleet.IOSPlatform: "iOS", fleet.IPadOSPlatform: "iPadOS", fleet.MacOSPlatform: "macOS", fleet.AndroidPlatform: "Android",
	}
	for _, p := range []fleet.InstallableDevicePlatform{fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.MacOSPlatform, fleet.AndroidPlatform} {
		adamID := "ms_other_" + string(p)
		if p == fleet.AndroidPlatform {
			adamID = "com.example.msother"
		}
		app, err := s.ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "Other " + string(p),
			BundleIdentifier: "bid." + string(p),
			AdamID:           adamID,
			Platform:         p,
		}, &env.fleetA.ID, nil)
		require.NoError(t, err)

		for _, field := range msScriptKeys {
			res := s.Do("POST", "/api/latest/fleet/software/app_store_apps",
				map[string]any{"fleet_id": env.fleetA.ID, "app_store_id": adamID, "platform": p, "name": "extra-" + field, field: "x"}, http.StatusBadRequest)
			text := extractServerErrorText(res.Body)
			res.Body.Close()
			assert.Contains(t, text, field, "add %s %s", p, field)
			assert.Contains(t, text, displayName[p], "add %s %s", p, field)

			res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", app.TitleID, s.msGetTitle(app.TitleID, env.fleetA.ID).AppStoreApps[0].VPPAppsTeamsID),
				map[string]any{"fleet_id": env.fleetA.ID, field: "x"}, http.StatusBadRequest)
			text = extractServerErrorText(res.Body)
			res.Body.Close()
			assert.Contains(t, text, field, "edit %s %s", p, field)
			assert.Contains(t, text, displayName[p], "edit %s %s", p, field)
		}

		// A10, A22: the duplicate copy for an Apple or Android app says "an App Store app". Android needs no Apple MDM.
		if p == fleet.AndroidPlatform {
			_, msg := s.msAdd(env.fleetA.ID, adamID, http.StatusConflict, func(r *addAppStoreAppRequest) { r.Platform = p })
			assert.Contains(t, msg, fmt.Sprintf(fleet.AppStoreAppAlreadyAddedMessage, "Other android", "an App Store app", env.fleetA.Name))
		}
	}

	// A22: the package conflict copy says "package".
	assert.Contains(t, fleet.CantAddSoftwareConflictMessage, "already has a package available")
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsActivities() {
	t := s.T()
	env := s.msStoreSetup(t)

	assertActivity := func(typ string) {
		var list listActivitiesResponse
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &list, "order_key", "id", "order_direction", "desc", "per_page", "1")
		require.Len(t, list.Activities, 1)
		require.Equal(t, typ, list.Activities[0].Type)
		var details map[string]any
		require.NoError(t, json.Unmarshal(*list.Activities[0].Details, &details))
		assert.Equal(t, "windows", details["platform"])
		assert.Equal(t, msChatGPTID, details["app_store_id"])
		for _, k := range msScriptKeys {
			assert.NotContains(t, details, k)
		}
	}

	// A21: no script or query content in the activities.
	added, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, func(r *addAppStoreAppRequest) {
		r.InstallScript = new("secret install")
		r.PreInstallQuery = new("SELECT 1")
	})
	assertActivity(fleet.ActivityAddedAppStoreApp{}.ActivityName())

	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", added.TitleID, added.VersionID),
		map[string]any{"fleet_id": env.fleetA.ID, "install_script": "secret edit"}, http.StatusOK)
	assertActivity(fleet.ActivityEditedAppStoreApp{}.ActivityName())

	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", added.TitleID, added.VersionID), nil, http.StatusNoContent,
		"fleet_id", fmt.Sprint(env.fleetA.ID))
	assertActivity(fleet.ActivityDeletedAppStoreApp{}.ActivityName())
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsNotInstallable() {
	t := s.T()
	ctx := t.Context()
	env := s.msStoreSetup(t)

	added, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, func(r *addAppStoreAppRequest) { r.SelfService = true })
	host := createOrbitEnrolledHost(t, "windows", "ms-inst", s.ds)
	require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&env.fleetA.ID, []uint{host.ID})))

	// A23: not in the host's available software.
	var sw getHostSoftwareResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software?include_available_for_install=true", host.ID), nil, http.StatusOK, &sw)
	for _, it := range sw.Software {
		assert.NotEqual(t, "ChatGPT", it.Name)
	}

	// Install requests are rejected and queue nothing.
	res := s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, added.TitleID), &installSoftwareRequest{}, http.StatusBadRequest)
	res.Body.Close()
	var queued int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &queued, `SELECT (SELECT COUNT(*) FROM host_software_installs WHERE host_id = ?) + (SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ?)`, host.ID, host.ID)
	})
	assert.Zero(t, queued)

	// Setup experience and policies reject the title.
	var setupList getSetupExperienceSoftwareResponse
	s.DoJSON("GET", "/api/latest/fleet/setup_experience/software", nil, http.StatusOK, &setupList,
		"platform", "windows", "fleet_id", fmt.Sprint(env.fleetA.ID))
	for _, title := range setupList.SoftwareTitles {
		assert.NotEqual(t, added.TitleID, title.ID, "setup experience lists the Store app")
	}
	res = s.Do("PUT", "/api/latest/fleet/setup_experience/software",
		&putSetupExperienceSoftwareRequest{Platform: "windows", TeamID: env.fleetA.ID, TitleIDs: []uint{added.TitleID}}, http.StatusBadRequest)
	res.Body.Close()
	res = s.Do("POST", "/api/latest/fleet/policies",
		map[string]any{"fleet_id": env.fleetA.ID, "name": t.Name() + " policy", "query": "SELECT 1", "software_title_id": added.TitleID}, http.StatusBadRequest)
	res.Body.Close()

	// The self-service flag stays off for the Windows host.
	const deviceToken = "ms-store-device-token" //nolint:gosec // test device token
	createDeviceTokenForHost(t, s.ds, host.ID, deviceToken)
	var dev struct {
		SelfService bool `json:"self_service"`
	}
	dres := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+deviceToken, nil, http.StatusOK)
	defer dres.Body.Close()
	require.NoError(t, json.NewDecoder(dres.Body).Decode(&dev))
	assert.False(t, dev.SelfService)

	// A25: GitOps batch rejects a windows entry.
	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
		map[string]any{"fleet_name": env.fleetA.Name, "app_store_apps": []map[string]any{{"app_store_id": msChatGPTID, "platform": "windows"}}}, http.StatusUnprocessableEntity)
	res.Body.Close()
}
