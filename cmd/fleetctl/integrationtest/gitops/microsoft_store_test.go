package gitops

// Microsoft Store apps (platform "windows") through fleetctl gitops and generate-gitops, against a fake Microsoft Store.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/fleetctltest"
	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/testing_utils"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	msChatGPTID     = "9PLM9XGG6VKS"
	msZoomClassicID = "XP99J3KP4XZ4VV"
	msUnavailableID = "9ZZZZZZZZZZZ"
)

var msStorePathRe = regexp.MustCompile(`^/v9\.0/(packageManifests|products)/([^/]+)$`)

// startFakeMicrosoftStore serves the fixtures of the service integration tests as the Microsoft Store.
func startFakeMicrosoftStore(t *testing.T) {
	// Absolute, because tests change the working directory.
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "server", "service", "testdata", "microsoft_store"))
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := msStorePathRe.FindStringSubmatch(r.URL.Path)
		if m == nil {
			http.NotFound(w, r)
			return
		}
		kind, market := "manifest", r.URL.Query().Get("Market")
		if m[1] == "products" {
			kind, market = "products", r.URL.Query().Get("market")
		}
		body, err := os.ReadFile(filepath.Join(fixtures,
			fmt.Sprintf("%s-%s-%s.json", strings.ToUpper(m[2]), kind, strings.ToUpper(market))))
		if err != nil || strings.Contains(string(body), `"code"`) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"DataNotFound"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body) //nolint:gosec // test fixture served to the test client
	}))
	t.Cleanup(srv.Close)
	dev_mode.SetOverride("FLEET_DEV_MICROSOFT_STORE_URL", srv.URL, t)
}

type msGitOps struct {
	s           *enterpriseIntegrationGitopsTestSuite
	t           *testing.T
	gitopsCfg   string
	adminCfg    string
	dir         string
	scriptsPath string
}

func (s *enterpriseIntegrationGitopsTestSuite) msGitOpsSetup(t *testing.T) *msGitOps {
	startFakeMicrosoftStore(t)
	user := s.createGitOpsUser(t)
	admin := fleet.User{
		Name:       "Admin " + uuid.NewString(),
		Email:      uuid.NewString() + "@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	}
	require.NoError(t, admin.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.DS.NewUser(t.Context(), &admin)
	require.NoError(t, err)
	dir := t.TempDir()
	scripts := filepath.Join(dir, "scripts")
	require.NoError(t, os.CopyFS(scripts, os.DirFS(filepath.Join("testdata", "microsoft_store"))))
	return &msGitOps{
		s: s, t: t,
		gitopsCfg:   s.createFleetctlConfig(t, user).Name(),
		adminCfg:    s.createFleetctlConfig(t, admin).Name(),
		dir:         dir,
		scriptsPath: scripts,
	}
}

// teamFile writes a fleet YAML with the given app_store_apps entries (indented under software) and policies.
func (g *msGitOps) teamFile(fleetName, apps, policies string) string {
	software := "software:"
	if apps != "" {
		software += "\n  app_store_apps:\n" + apps
	}
	if policies == "" {
		policies = "policies:"
	}
	path := filepath.Join(g.dir, "team-"+uuid.NewString()+".yml")
	require.NoError(g.t, os.WriteFile(path, fmt.Appendf(nil, `
name: %s
settings:
  secrets: [{"secret":"%s"}]
agent_options:
controls:
%s
%s
reports:
`, fleetName, uuid.NewString(), software, policies), 0o644))
	return path
}

func (g *msGitOps) script(name string) string { return filepath.Join(g.scriptsPath, name) }

func (g *msGitOps) run(file string, dryRun bool) (string, error) {
	args := []string{"gitops", "--config", g.gitopsCfg, "-f", file}
	if dryRun {
		args = append(args, "--dry-run")
	}
	buf, err := fleetctltest.RunAppNoChecks(args)
	out := buf.String()
	if err != nil {
		out += err.Error()
	}
	return out, err
}

func (g *msGitOps) apply(file string) {
	g.t.Helper()
	out, err := g.run(file, false)
	require.NoError(g.t, err, out)
}

type msCounts struct{ VPPApps, VPPAppsTeams, ScriptContents, SoftwareTitles, Fleets int }

func (g *msGitOps) counts() msCounts {
	var c msCounts
	mysqltest.ExecAdhocSQL(g.t, g.s.DS, func(q sqlx.ExtContext) error {
		for table, dst := range map[string]*int{
			"vpp_apps": &c.VPPApps, "vpp_apps_teams": &c.VPPAppsTeams, "script_contents": &c.ScriptContents,
			"software_titles": &c.SoftwareTitles, "teams": &c.Fleets,
		} {
			if err := sqlx.GetContext(context.Background(), q, dst, "SELECT COUNT(*) FROM "+table); err != nil {
				return err
			}
		}
		return nil
	})
	return c
}

// versions returns the Store app versions of the fleet, by version name, and the title they share.
func (g *msGitOps) versions(fleetName string) (map[string]*fleet.VPPAppStoreApp, uint) {
	ctx := g.t.Context()
	tm, err := g.s.DS.TeamByName(ctx, fleetName)
	require.NoError(g.t, err)
	titles, _, _, err := g.s.DS.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{TeamID: &tm.ID}, fleet.TeamFilter{User: test.UserAdmin})
	require.NoError(g.t, err)
	out := map[string]*fleet.VPPAppStoreApp{}
	var titleID uint
	for _, title := range titles {
		vs, err := g.s.DS.GetAppStoreAppVersionsByTeamAndTitleID(ctx, tm.ID, title.ID)
		require.NoError(g.t, err)
		for _, v := range vs {
			if v.Platform == fleet.WindowsPlatform {
				out[v.VersionName] = v
				titleID = title.ID
			}
		}
	}
	return out, titleID
}

func msApp(id string, extra string) string {
	return fmt.Sprintf("    - app_store_id: %q\n      platform: windows\n%s", id, extra)
}

// Scripts apply to an existing fleet and to one created in the same run, re-apply changes nothing, and a policy
// resolves to the app.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGitOpsApplyScripts() {
	t := s.T()
	ctx := t.Context()
	g := s.msGitOpsSetup(t)

	existing := uuid.NewString()
	_, err := s.DS.NewTeam(ctx, &fleet.Team{Name: existing})
	require.NoError(t, err)
	brandNew := uuid.NewString()

	policy := fmt.Sprintf(`policies:
  - name: ms-store-install-%s
    query: SELECT 1 WHERE 0;
    platform: windows
    install_software:
      app_store_id: %q
`, uuid.NewString(), msChatGPTID)

	for _, fleetName := range []string{existing, brandNew} {
		postPath := filepath.Join(g.dir, "post-"+fleetName+".ps1")
		require.NoError(t, os.WriteFile(postPath, []byte("Write-Host \"post\"\n"), 0o644))
		apps := msApp(msChatGPTID, fmt.Sprintf(`      install_script:
        path: %s
      post_install_script:
        path: %s
      pre_install_query:
        path: %s
`, g.script("install.ps1"), postPath, g.script("pre-install.yml")))
		file := g.teamFile(fleetName, apps, policy)

		g.apply(file)
		versions, _ := g.versions(fleetName)
		require.Len(t, versions, 1, fleetName)
		v := versions[fleet.DefaultAppStoreAppVersionName]
		require.NotNil(t, v, fleetName)
		installBytes, err := os.ReadFile(g.script("install.ps1"))
		require.NoError(t, err)
		assert.Equal(t, string(installBytes), *v.InstallScript)
		assert.Equal(t, "Write-Host \"post\"\n", *v.PostInstallScript)
		assert.Equal(t, "SELECT 1 FROM osquery_info", strings.TrimSpace(*v.PreInstallQuery))
		assert.Contains(t, *v.UninstallScript, "$PACKAGE_ID")
		assert.NotEmpty(t, *v.UninstallScript)

		tm, err := s.DS.TeamByName(ctx, fleetName)
		require.NoError(t, err)
		pols, _, err := s.DS.ListTeamPolicies(ctx, tm.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
		require.NoError(t, err)
		require.Len(t, pols, 1, fleetName)
		require.NotNil(t, pols[0].VPPAppsTeamsID, fleetName)
		assert.Equal(t, v.VPPAppsTeamsID, *pols[0].VPPAppsTeamsID)

		before := g.counts()
		g.apply(file)
		again, _ := g.versions(fleetName)
		againV := again[fleet.DefaultAppStoreAppVersionName]
		require.NotNil(t, againV)
		assert.Equal(t, v.VPPAppsTeamsID, againV.VPPAppsTeamsID)
		assert.Equal(t, v.InstallScript, againV.InstallScript)
		assert.Equal(t, before, g.counts())

		require.NoError(t, os.WriteFile(postPath, []byte("Write-Host \"post edited\"\n"), 0o644))
		g.apply(file)
		edited, _ := g.versions(fleetName)
		editedV := edited[fleet.DefaultAppStoreAppVersionName]
		require.NotNil(t, editedV)
		assert.Equal(t, "Write-Host \"post edited\"\n", *editedV.PostInstallScript)
		assert.Equal(t, string(installBytes), *editedV.InstallScript)

		g.apply(g.teamFile(fleetName, "", ""))
		gone, _ := g.versions(fleetName)
		assert.Empty(t, gone, fleetName)
	}
}

// Editing one version's script on one fleet leaves its other version and a second fleet with the same app unchanged.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGitOpsVersionScripts() {
	t := s.T()
	g := s.msGitOpsSetup(t)
	fleetName, otherFleet := uuid.NewString(), uuid.NewString()

	editablePost := filepath.Join(g.dir, "post-install-two.ps1")
	postBytes, err := os.ReadFile(g.script("post-install-two.ps1"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(editablePost, postBytes, 0o644))

	versions := func(secondPost string) string {
		return msApp(msChatGPTID, fmt.Sprintf(`      versions:
        - name: first
          install_script:
            path: %s
          post_install_script:
            path: %s
        - name: second
          install_script:
            path: %s
          post_install_script:
            path: %s
`, g.script("install.ps1"), g.script("post-install.ps1"), g.script("install-two.ps1"), secondPost))
	}
	file := g.teamFile(fleetName, versions(editablePost), "")
	g.apply(file)
	g.apply(g.teamFile(otherFleet, versions(g.script("post-install-two.ps1")), ""))

	first, _ := g.versions(fleetName)
	other, _ := g.versions(otherFleet)
	require.Len(t, first, 2)
	require.Len(t, other, 2)
	require.NotNil(t, first["first"])
	require.NotNil(t, first["second"])
	assert.Contains(t, *first["first"].InstallScript, "# custom install")
	assert.Contains(t, *first["second"].InstallScript, "# second install")
	assert.Contains(t, *first["second"].PostInstallScript, "post install two")

	before := g.counts()
	g.apply(file)
	assert.Equal(t, before, g.counts())

	require.NoError(t, os.WriteFile(editablePost, []byte("Write-Host \"post two edited\"\n"), 0o644))
	g.apply(file)

	after, _ := g.versions(fleetName)
	otherAfter, _ := g.versions(otherFleet)
	require.Len(t, after, 2)
	require.NotNil(t, after["first"])
	require.NotNil(t, after["second"])
	assert.Equal(t, "Write-Host \"post two edited\"\n", *after["second"].PostInstallScript)
	assert.Equal(t, first["second"].VPPAppsTeamsID, after["second"].VPPAppsTeamsID)
	assert.Equal(t, first["first"].VPPAppsTeamsID, after["first"].VPPAppsTeamsID)
	assert.Equal(t, first["first"].PostInstallScript, after["first"].PostInstallScript)
	assert.Equal(t, first["first"].InstallScript, after["first"].InstallScript)
	require.Len(t, otherAfter, 2)
	for name, v := range other {
		require.NotNil(t, otherAfter[name])
		assert.Equal(t, v.VPPAppsTeamsID, otherAfter[name].VPPAppsTeamsID, name)
		assert.Equal(t, v.PostInstallScript, otherAfter[name].PostInstallScript, name)
		assert.Equal(t, v.InstallScript, otherAfter[name].InstallScript, name)
	}
}

// A secret reference in a Store script is stored as written, and a missing secret fails naming the app.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGitOpsScriptSecret() {
	t := s.T()
	g := s.msGitOpsSetup(t)
	fleetName := uuid.NewString()

	const secretName, secretValue = "FLEET_SECRET_MS_STORE_TOKEN", "s3cr3t-value-for-test" //nolint:gosec // test value
	script := "Write-Host $" + secretName + "\n"
	scriptPath := filepath.Join(g.dir, "install-secret.ps1")
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o644))
	file := g.teamFile(fleetName, msApp(msChatGPTID, fmt.Sprintf("      install_script:\n        path: %s\n", scriptPath)), "")

	for _, dryRun := range []bool{true, false} {
		out, err := g.run(file, dryRun)
		require.Error(t, err, "dry_run=%v", dryRun)
		assert.Contains(t, out, fmt.Sprintf("(app_store_id %q)", msChatGPTID))
		assert.Contains(t, out, secretName)
	}

	t.Setenv(secretName, secretValue)
	out, err := g.run(file, false)
	require.NoError(t, err, out)
	assert.NotContains(t, out, secretValue)

	versions, _ := g.versions(fleetName)
	v := versions[fleet.DefaultAppStoreAppVersionName]
	require.NotNil(t, v)
	assert.Equal(t, script, *v.InstallScript)
}

// generate-gitops exports a Store app with its scripts as files, and the output re-applies with no changes.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGenerateGitOpsRoundTrip() {
	t := s.T()
	g := s.msGitOpsSetup(t)

	oneVersion := uuid.NewString()
	twoVersions := uuid.NewString()
	g.apply(g.teamFile(oneVersion, msApp(msChatGPTID, fmt.Sprintf(`      install_script:
        path: %s
      uninstall_script:
        path: %s
      post_install_script:
        path: %s
`, g.script("install.ps1"), g.script("uninstall.ps1"), g.script("post-install.ps1"))), ""))
	g.apply(g.teamFile(twoVersions, msApp(msChatGPTID, fmt.Sprintf(`      versions:
        - name: first
          install_script:
            path: %s
        - name: second
          install_script:
            path: %s
          post_install_script:
            path: %s
`, g.script("install.ps1"), g.script("install-two.ps1"), g.script("post-install-two.ps1"))), ""))

	for _, c := range []struct {
		fleetName string
		contents  []string
	}{
		{oneVersion, []string{"# custom install", "# custom uninstall", "post install"}},
		{twoVersions, []string{"# custom install", "# second install", "post install two"}},
	} {
		before, titleID := g.versions(c.fleetName)
		counts := g.counts()

		genDir := t.TempDir()
		_, err := fleetctltest.RunAppNoChecks([]string{"generate-gitops", "--config", g.adminCfg, "--fleet", c.fleetName, "--dir", genDir, "--insecure"})
		require.NoError(t, err)
		files, err := filepath.Glob(filepath.Join(genDir, "fleets", "*.yml"))
		require.NoError(t, err)
		require.Len(t, files, 1)
		raw, err := os.ReadFile(files[0]) //nolint:gosec // reading a generated file under t.TempDir()
		require.NoError(t, err)
		assert.Contains(t, string(raw), msChatGPTID)
		assert.Contains(t, string(raw), "platform: windows")
		assert.Contains(t, string(raw), "install_script:")

		generated := map[string]string{}
		require.NoError(t, filepath.Walk(genDir, func(p string, info os.FileInfo, err error) error {
			require.NoError(t, err)
			if !info.IsDir() {
				b, err := os.ReadFile(p) //nolint:gosec // reading generated files under t.TempDir()
				require.NoError(t, err)
				rel, err := filepath.Rel(genDir, p)
				require.NoError(t, err)
				generated[rel] = string(b)
			}
			return nil
		}))
		for _, want := range c.contents {
			found := false
			for rel, body := range generated {
				if rel != filepath.Join("fleets", filepath.Base(files[0])) && strings.Contains(body, want) {
					found = true
				}
			}
			assert.True(t, found, "%s: a generated script file contains %q", c.fleetName, want)
		}

		t.Chdir(genDir)
		out, err := g.run(files[0], true)
		require.NoError(t, err, out)
		g.apply(files[0])
		after, afterTitle := g.versions(c.fleetName)
		assert.Equal(t, titleID, afterTitle)
		require.Len(t, after, len(before))
		for name, v := range before {
			require.NotNil(t, after[name], "%s %s", c.fleetName, name)
			assert.Equal(t, v.VPPAppsTeamsID, after[name].VPPAppsTeamsID, "%s %s", c.fleetName, name)
			assert.Equal(t, v.InstallScript, after[name].InstallScript, "%s %s", c.fleetName, name)
			assert.Equal(t, v.UninstallScript, after[name].UninstallScript, "%s %s", c.fleetName, name)
			assert.Equal(t, v.PostInstallScript, after[name].PostInstallScript, "%s %s", c.fleetName, name)
		}
		assert.Equal(t, counts, g.counts(), c.fleetName)
	}
}

// A classic app, a missing platform, and an unavailable ID fail naming the ID and create nothing.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGitOpsFailures() {
	t := s.T()
	g := s.msGitOpsSetup(t)

	existing := uuid.NewString()
	_, err := s.DS.NewTeam(t.Context(), &fleet.Team{Name: existing})
	require.NoError(t, err)

	cases := []struct {
		name string
		apps string
		want string
	}{
		{"classic app", msApp(msZoomClassicID, ""), fleet.GitOpsAppStoreAppError(msZoomClassicID, fmt.Sprintf(strings.TrimPrefix(fleet.MicrosoftStoreClassicAppMessage, "Couldn't add. "), "Zoom Workplace"))},
		{"no platform", fmt.Sprintf("    - app_store_id: %q\n", msChatGPTID), fleet.GitOpsAppStoreAppError(msChatGPTID, "platform is required for Microsoft Store apps.")},
		{"unavailable", msApp(msUnavailableID, ""), fleet.GitOpsAppStoreAppError(msUnavailableID, strings.TrimPrefix(fleet.MicrosoftStoreNoListingMessage, "Couldn't add. "))},
	}
	for _, c := range cases {
		for _, fleetName := range []string{existing, uuid.NewString()} {
			for _, dryRun := range []bool{true, false} {
				before := g.counts()
				out, err := g.run(g.teamFile(fleetName, c.apps, ""), dryRun)
				require.Error(t, err, "%s %s dry_run=%v", c.name, fleetName, dryRun)
				assert.Contains(t, out, c.want, "%s dry_run=%v", c.name, dryRun)
				after := g.counts()
				if dryRun {
					assert.Equal(t, before, after, "%s: a failed dry run creates nothing", c.name)
				} else {
					after.Fleets, before.Fleets = 0, 0 // an apply may have created the fleet before the app failed
					assert.Equal(t, before, after, "%s: no app rows after a failed apply", c.name)
				}
			}
		}
	}
}

// install_script and pre_install_query on an iOS or macOS App Store app fails with the GitOps copy.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGitOpsScriptKeysOnAppleApps() {
	t := s.T()
	ctx := t.Context()
	g := s.msGitOpsSetup(t)
	testing_utils.StartAndServeVPPServer(t)

	fleetName := uuid.NewString()
	tm, err := s.DS.NewTeam(ctx, &fleet.Team{Name: fleetName})
	require.NoError(t, err)
	test.CreateInsertGlobalVPPToken(t, s.DS)
	tokens, err := s.DS.ListVPPTokens(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, tokens)
	_, err = s.DS.UpdateVPPTokenTeams(ctx, tokens[0].ID, []uint{tm.ID})
	require.NoError(t, err)

	for _, c := range []struct {
		yamlPlatform string
		platform     fleet.InstallableDevicePlatform
	}{
		{"ios", fleet.IOSPlatform},
		{"darwin", fleet.MacOSPlatform},
	} {
		for _, key := range []string{"install_script", "pre_install_query"} {
			apps := fmt.Sprintf("    - app_store_id: \"1\"\n      platform: %s\n      %s:\n        path: %s\n", c.yamlPlatform, key, g.script("script-for-ios.sh"))
			want := fleet.GitOpsAppStoreAppError("1", fleet.AppStoreAppScriptFieldUnsupportedMessage(key, c.platform, true))
			for _, dryRun := range []bool{true, false} {
				out, err := g.run(g.teamFile(fleetName, apps, ""), dryRun)
				require.Error(t, err, "%s %s dry_run=%v", c.platform, key, dryRun)
				assert.Contains(t, out, want, "%s %s dry_run=%v", c.platform, key, dryRun)
			}
		}
	}
}

// A missing script file fails naming the app and the path.
func (s *enterpriseIntegrationGitopsTestSuite) TestMicrosoftStoreGitOpsMissingScriptFile() {
	t := s.T()
	g := s.msGitOpsSetup(t)

	for _, field := range []string{"install_script", "uninstall_script", "pre_install_query", "post_install_script"} {
		missing := filepath.Join(g.dir, "missing-"+field+".ps1")
		file := g.teamFile(uuid.NewString(), msApp(msChatGPTID, fmt.Sprintf("      %s:\n        path: %s\n", field, missing)), "")
		for _, dryRun := range []bool{true, false} {
			out, err := g.run(file, dryRun)
			require.Error(t, err, "%s dry_run=%v", field, dryRun)
			assert.Contains(t, out, fleet.GitOpsAppStoreAppError(msChatGPTID, fmt.Sprintf("Unable to read %s file %s.", field, missing)), "%s dry_run=%v", field, dryRun)
		}
	}
}

// Existing Apple and Android YAML is covered by TestGitOpsAppStoreAppLocation, TestGitOpsTeamLabelAndSoftwareSameApply,
// TestGitOpsTeamVPPAndApp, and the iOS and Android apps in TestGitOpsTeamSoftwareInstallers.
