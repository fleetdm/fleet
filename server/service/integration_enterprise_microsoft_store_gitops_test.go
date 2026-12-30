package service

// Microsoft Store apps (platform "windows") through the GitOps batch endpoint, against the fake Microsoft Store.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/msstore"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const msZoomClassicID = "XP99J3KP4XZ4VV"

// msBatch posts to the batch endpoint. It returns the decoded body on 200 and the error text otherwise.
func (s *integrationEnterpriseTestSuite) msBatch(fleetName string, apps []fleet.VPPBatchPayload, dryRun bool, status int) (batchAssociateAppStoreAppsResponse, string) {
	params := []string{"fleet_name", fleetName}
	if dryRun {
		params = append(params, "dry_run", "true")
	}
	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
		batchAssociateAppStoreAppsRequest{Apps: apps}, status, params...)
	defer res.Body.Close()
	if status == http.StatusOK {
		var out batchAssociateAppStoreAppsResponse
		s.Require().NoError(json.NewDecoder(res.Body).Decode(&out))
		return out, ""
	}
	return batchAssociateAppStoreAppsResponse{}, extractServerErrorText(res.Body)
}

type msRowCounts struct {
	VPPApps        int
	VPPAppsTeams   int
	ScriptContents int
	SoftwareTitles int
	Activities     int
}

func (s *integrationEnterpriseTestSuite) msRowCounts() msRowCounts {
	var c msRowCounts
	mysqltest.ExecAdhocSQL(s.T(), s.ds, func(q sqlx.ExtContext) error {
		ctx := context.Background()
		for table, dst := range map[string]*int{
			"vpp_apps": &c.VPPApps, "vpp_apps_teams": &c.VPPAppsTeams, "script_contents": &c.ScriptContents,
			"software_titles": &c.SoftwareTitles, "activity_past": &c.Activities,
		} {
			if err := sqlx.GetContext(ctx, q, dst, "SELECT COUNT(*) FROM "+table); err != nil {
				return err
			}
		}
		return nil
	})
	return c
}

// msVersions returns the Store app versions of a title on a fleet.
func (s *integrationEnterpriseTestSuite) msVersions(titleID, fleetID uint) []*fleet.VPPAppStoreApp {
	return s.msGetTitle(titleID, fleetID).AppStoreApps
}

func msNoAddPrefix(msg string) string { return strings.TrimPrefix(msg, "Couldn't add. ") }

func msWindows(id string, mutate ...func(*fleet.VPPBatchPayload)) fleet.VPPBatchPayload {
	p := fleet.VPPBatchPayload{AppStoreID: id, Platform: fleet.WindowsPlatform}
	for _, m := range mutate {
		m(&p)
	}
	return p
}

// Scripts from the batch payload are stored as given, omitted or empty install and uninstall scripts get the defaults.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchScripts() {
	t := s.T()
	env := s.msStoreSetup(t)

	resp, _ := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{
		msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
			p.VersionName = "full"
			p.InstallScript = new("custom install $MICROSOFT_STORE_ID $PACKAGE_ID")
			p.UninstallScript = new("custom uninstall $PACKAGE_ID")
			p.PreInstallQuery = new("SELECT 1")
			p.PostInstallScript = new("custom post")
		}),
		msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
			p.VersionName = "post only"
			p.PostInstallScript = new("custom post only")
		}),
		msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
			p.VersionName = "empty"
			p.InstallScript = new("")
			p.UninstallScript = new("")
		}),
		msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
			p.VersionName = "install only"
			p.InstallScript = new("only install")
		}),
	}, false, http.StatusOK)
	require.Len(t, resp.Apps, 4)
	for _, a := range resp.Apps {
		assert.Equal(t, fleet.WindowsPlatform, a.Platform)
		assert.Equal(t, msChatGPTID, a.AppStoreID)
	}
	titleID := *resp.Apps[0].TitleID

	versions := s.msVersions(titleID, env.fleetA.ID)
	require.Len(t, versions, 4)
	byName := map[string]*fleet.VPPAppStoreApp{}
	for _, v := range versions {
		byName[v.VersionName] = v
	}

	full := byName["full"]
	require.NotNil(t, full)
	assert.Equal(t, "custom install $MICROSOFT_STORE_ID $PACKAGE_ID", *full.InstallScript)
	assert.Equal(t, "custom uninstall $PACKAGE_ID", *full.UninstallScript)
	assert.Equal(t, "SELECT 1", *full.PreInstallQuery)
	assert.Equal(t, "custom post", *full.PostInstallScript)

	postOnly := byName["post only"]
	require.NotNil(t, postOnly)
	assert.Equal(t, msstore.DefaultInstallScript, *postOnly.InstallScript)
	assert.Equal(t, msstore.DefaultUninstallScript, *postOnly.UninstallScript)
	assert.Equal(t, "custom post only", *postOnly.PostInstallScript)
	require.NotNil(t, postOnly.PreInstallQuery)
	assert.Empty(t, *postOnly.PreInstallQuery)
	// The placeholders stay in the stored defaults.
	assert.Contains(t, *postOnly.InstallScript, "$MICROSOFT_STORE_ID")
	assert.Contains(t, *postOnly.InstallScript, "$PACKAGE_ID")
	assert.Contains(t, *postOnly.UninstallScript, "$PACKAGE_ID")

	empty := byName["empty"]
	require.NotNil(t, empty)
	assert.Equal(t, msstore.DefaultInstallScript, *empty.InstallScript)
	assert.Equal(t, msstore.DefaultUninstallScript, *empty.UninstallScript)
	require.NotNil(t, empty.PostInstallScript)
	assert.Empty(t, *empty.PostInstallScript)

	installOnly := byName["install only"]
	require.NotNil(t, installOnly)
	assert.Equal(t, "only install", *installOnly.InstallScript)
	assert.Equal(t, msstore.DefaultUninstallScript, *installOnly.UninstallScript)
}

// Re-applying identical input changes nothing, and a change to one version's script touches only that version.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchIdempotent() {
	t := s.T()
	env := s.msStoreSetup(t)

	apps := func(secondPost string) []fleet.VPPBatchPayload {
		return []fleet.VPPBatchPayload{
			msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
				p.VersionName = "one"
				p.InstallScript = new("install one")
				p.PostInstallScript = new("post one")
			}),
			msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
				p.VersionName = "two"
				p.PostInstallScript = new(secondPost)
			}),
		}
	}

	resp, _ := s.msBatch(env.fleetA.Name, apps("post two"), false, http.StatusOK)
	titleID := *resp.Apps[0].TitleID
	before := s.msVersions(titleID, env.fleetA.ID)
	require.Len(t, before, 2)
	counts := s.msRowCounts()

	s.msBatch(env.fleetA.Name, apps("post two"), false, http.StatusOK)
	after := s.msVersions(titleID, env.fleetA.ID)
	require.Len(t, after, 2)
	for i := range before {
		assert.Equal(t, before[i].VPPAppsTeamsID, after[i].VPPAppsTeamsID)
		assert.Equal(t, before[i].InstallScript, after[i].InstallScript)
		assert.Equal(t, before[i].PostInstallScript, after[i].PostInstallScript)
	}
	assert.Equal(t, counts, s.msRowCounts(), "no new rows or activities on an identical apply")

	s.msBatch(env.fleetA.Name, apps("post two edited"), false, http.StatusOK)
	changed := s.msVersions(titleID, env.fleetA.ID)
	require.Len(t, changed, 2)
	byName := map[string]*fleet.VPPAppStoreApp{}
	for _, v := range changed {
		byName[v.VersionName] = v
	}
	one, two := byName["one"], byName["two"]
	require.NotNil(t, one)
	require.NotNil(t, two)
	assert.Equal(t, "post two edited", *two.PostInstallScript)
	assert.Equal(t, "post one", *one.PostInstallScript)
	assert.Equal(t, "install one", *one.InstallScript)
	for _, v := range before {
		if v.VersionName == "one" {
			assert.Equal(t, v.VPPAppsTeamsID, one.VPPAppsTeamsID)
		}
	}
	assert.Equal(t, counts.VPPApps, s.msRowCounts().VPPApps)
	assert.Equal(t, counts.VPPAppsTeams, s.msRowCounts().VPPAppsTeams)
}

// A classic app fails a dry run naming the ID and creates nothing, for an existing and a missing fleet.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchDryRunClassicApp() {
	t := s.T()
	env := s.msStoreSetup(t)

	for _, fleetName := range []string{env.fleetA.Name, "ms-dry-run-missing-fleet"} {
		before := s.msRowCounts()
		_, msg := s.msBatch(fleetName, []fleet.VPPBatchPayload{msWindows(msZoomClassicID)}, true, http.StatusUnprocessableEntity)
		assert.Contains(t, msg, fmt.Sprintf("(app_store_id %q)", msZoomClassicID), fleetName)
		assert.Contains(t, msg, fmt.Sprintf(msNoAddPrefix(fleet.MicrosoftStoreClassicAppMessage), "Zoom Workplace"), fleetName)
		assert.Equal(t, before, s.msRowCounts(), "a failed dry run creates nothing: %s", fleetName)
	}
}

// A Store ID with no platform fails in dry run and apply, for an existing and a missing fleet.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchPlatformRequired() {
	t := s.T()
	env := s.msStoreSetup(t)

	noPlatform := []fleet.VPPBatchPayload{{AppStoreID: msChatGPTID}}
	want := fleet.GitOpsAppStoreAppError(msChatGPTID, "platform is required for Microsoft Store apps.")
	for _, c := range []struct {
		fleetName string
		dryRun    bool
	}{
		{env.fleetA.Name, true},
		{env.fleetA.Name, false},
		{"ms-platform-missing-fleet", true},
	} {
		before := s.msRowCounts()
		_, msg := s.msBatch(c.fleetName, noPlatform, c.dryRun, http.StatusUnprocessableEntity)
		assert.Contains(t, msg, want, "%s dry_run=%v", c.fleetName, c.dryRun)
		assert.Equal(t, before, s.msRowCounts(), "%s dry_run=%v", c.fleetName, c.dryRun)
	}
}

// An unavailable ID fails naming the ID, a Store outage is a 502.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchStoreErrors() {
	t := s.T()
	env := s.msStoreSetup(t)

	for _, dryRun := range []bool{true, false} {
		_, msg := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows("9ZZZZZZZZZZZ")}, dryRun, http.StatusUnprocessableEntity)
		assert.Contains(t, msg, `(app_store_id "9ZZZZZZZZZZZ")`, "dry_run=%v", dryRun)
		assert.Contains(t, msg, msNoAddPrefix(fleet.MicrosoftStoreNoListingMessage), "dry_run=%v", dryRun)
	}

	_, msg := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows("9WZDNCRFHWD2")}, false, http.StatusUnprocessableEntity)
	assert.Contains(t, msg, `(app_store_id "9WZDNCRFHWD2")`)
	assert.Contains(t, msg, msNoAddPrefix(fleet.MicrosoftStoreNoPackageMessage))

	env.store.setForcedCode(http.StatusInternalServerError)
	_, msg = s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows(msChatGPTID)}, false, http.StatusBadGateway)
	assert.Contains(t, msg, fmt.Sprintf("(app_store_id %q)", msChatGPTID))
	assert.Contains(t, msg, msNoAddPrefix(fleet.MicrosoftStoreUnreachableMessage))
	assert.Zero(t, s.msVPPAppCount(env.fleetA.ID))
}

// An app already added skips the Store lookup, so a Store outage doesn't fail the apply. A new app still needs the Store.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchExistingSkipsStore() {
	t := s.T()
	env := s.msStoreSetup(t)

	resp, _ := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows(msChatGPTID)}, false, http.StatusOK)
	titleID := *resp.Apps[0].TitleID
	before := s.msRowCounts()
	app, err := s.ds.GetVPPAppByAdamIDPlatform(t.Context(), msChatGPTID, fleet.WindowsPlatform)
	require.NoError(t, err)

	env.store.setForcedCode(http.StatusInternalServerError)
	for _, dryRun := range []bool{true, false} {
		resp, _ = s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows(msChatGPTID)}, dryRun, http.StatusOK)
		assert.Equal(t, before, s.msRowCounts(), "dry_run=%v", dryRun)
	}
	got, err := s.ds.GetVPPAppByAdamIDPlatform(t.Context(), msChatGPTID, fleet.WindowsPlatform)
	require.NoError(t, err)
	assert.Equal(t, app.TitleID, got.TitleID)
	assert.Equal(t, app.Name, got.Name)
	assert.Equal(t, app.IconURL, got.IconURL)
	assert.Equal(t, app.LatestVersion, got.LatestVersion)
	require.Len(t, resp.Apps, 1)
	assert.Equal(t, titleID, *resp.Apps[0].TitleID)

	// Changed fields are saved, in the same fleet and in another one that doesn't have the app yet.
	for _, f := range []*fleet.Team{env.fleetA, env.fleetB} {
		_, _ = s.msBatch(f.Name, []fleet.VPPBatchPayload{
			msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
				p.SelfService = true
				p.InstallScript = new("changed install")
			}),
		}, false, http.StatusOK)
		versions := s.msVersions(titleID, f.ID)
		require.Len(t, versions, 1)
		assert.True(t, versions[0].SelfService)
		assert.Equal(t, "changed install", *versions[0].InstallScript)
	}

	// A version with no scripts gets the defaults and the Store's uppercase ID, whatever case the ID is written in.
	lower := strings.ToLower(msChatGPTID)
	resp, _ = s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{
		msWindows(lower, func(p *fleet.VPPBatchPayload) { p.VersionName = "defaults" }),
	}, false, http.StatusOK)
	require.Len(t, resp.Apps, 1)
	assert.Equal(t, msChatGPTID, resp.Apps[0].AppStoreID)
	versions := s.msVersions(titleID, env.fleetA.ID)
	require.Len(t, versions, 1)
	assert.Equal(t, "defaults", versions[0].VersionName)
	assert.Equal(t, msChatGPTID, versions[0].AdamID)
	assert.Equal(t, msstore.DefaultInstallScript, *versions[0].InstallScript)
	assert.Equal(t, msstore.DefaultUninstallScript, *versions[0].UninstallScript)

	// A dry run for a fleet that doesn't exist yet.
	before = s.msRowCounts()
	_, _ = s.msBatch("ms-no-such-fleet-"+t.Name(), []fleet.VPPBatchPayload{msWindows(lower)}, true, http.StatusOK)
	assert.Equal(t, before, s.msRowCounts())

	// A new app still needs the Store.
	_, msg := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows(msChatGPTID), msWindows("9NBLGGH4NNS1")}, false, http.StatusBadGateway)
	assert.Contains(t, msg, msNoAddPrefix(fleet.MicrosoftStoreUnreachableMessage))
}

// The four fields on an Apple or Android App Store app fail with the GitOps copy, naming the app.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchScriptFieldsOtherPlatforms() {
	t := s.T()
	ctx := t.Context()
	env := s.msStoreSetup(t)

	// Apple apps need Apple MDM to be on, as in the VPP batch tests.
	appCfg, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	wasEnabled := appCfg.MDM.EnabledAndConfigured
	appCfg.MDM.EnabledAndConfigured = true
	require.NoError(t, s.ds.SaveAppConfig(ctx, appCfg))
	t.Cleanup(func() {
		cfg, err := s.ds.AppConfig(context.Background())
		require.NoError(t, err)
		cfg.MDM.EnabledAndConfigured = wasEnabled
		require.NoError(t, s.ds.SaveAppConfig(context.Background(), cfg))
	})
	test.CreateInsertGlobalVPPToken(t, s.ds)

	for _, c := range []struct {
		platform fleet.InstallableDevicePlatform
		adamID   string
	}{
		{fleet.IOSPlatform, "1091189122"},
		{fleet.IPadOSPlatform, "1091189123"},
		{fleet.MacOSPlatform, "1091189124"},
		{fleet.AndroidPlatform, "com.example.msbatchother"},
	} {
		_, err := s.ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
			Name:             "Other " + string(c.platform),
			BundleIdentifier: "bid." + string(c.platform),
			AdamID:           c.adamID,
			Platform:         c.platform,
		}, &env.fleetA.ID, nil)
		require.NoError(t, err)

		for field, set := range map[string]func(*fleet.VPPBatchPayload){
			"install_script":      func(p *fleet.VPPBatchPayload) { p.InstallScript = new("x") },
			"uninstall_script":    func(p *fleet.VPPBatchPayload) { p.UninstallScript = new("x") },
			"pre_install_query":   func(p *fleet.VPPBatchPayload) { p.PreInstallQuery = new("x") },
			"post_install_script": func(p *fleet.VPPBatchPayload) { p.PostInstallScript = new("x") },
		} {
			payload := fleet.VPPBatchPayload{AppStoreID: c.adamID, Platform: c.platform}
			set(&payload)
			want := fleet.GitOpsAppStoreAppError(c.adamID, fleet.AppStoreAppScriptFieldUnsupportedMessage(field, c.platform, true))
			for _, dryRun := range []bool{true, false} {
				_, msg := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{payload}, dryRun, http.StatusBadRequest)
				assert.Contains(t, msg, want, "%s %s dry_run=%v", c.platform, field, dryRun)
			}
		}
	}

	assert.Equal(t,
		`Couldn't apply (app_store_id "1091189122"). install_script isn't supported for iOS apps, because scripts aren't supported on mobile.`,
		fleet.GitOpsAppStoreAppError("1091189122", fleet.AppStoreAppScriptFieldUnsupportedMessage("install_script", fleet.IOSPlatform, true)))
}

// Removing the app from the batch removes its version and cancels a pending install.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchRemoveCancelsInstall() {
	t := s.T()
	env := s.msStoreSetup(t)
	host := s.msiHost(t, "batch-remove", env.fleetA.ID)

	resp, _ := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{msWindows(msChatGPTID)}, false, http.StatusOK)
	titleID := *resp.Apps[0].TitleID
	require.Len(t, s.msVersions(titleID, env.fleetA.ID), 1)

	s.msiInstall(host, titleID)
	require.Len(t, s.msiUpcomingByType(host.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()), 1)

	s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{}, false, http.StatusOK)
	assert.Zero(t, s.msVPPAppCount(env.fleetA.ID))
	assert.Empty(t, s.msiUpcomingByType(host.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()), "the pending install is canceled")
}

// self_service, labels, categories, and setup_experience on a Store app through the batch.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreAppsBatchOptions() {
	t := s.T()
	ctx := t.Context()
	env := s.msStoreSetup(t)

	label, err := s.ds.NewLabel(ctx, &fleet.Label{Name: "ms-batch-label-" + t.Name(), Query: "SELECT 1"})
	require.NoError(t, err)

	resp, _ := s.msBatch(env.fleetA.Name, []fleet.VPPBatchPayload{
		msWindows(msChatGPTID, func(p *fleet.VPPBatchPayload) {
			p.SelfService = true
			p.LabelsIncludeAny = []string{label.Name}
			p.Categories = []string{"Productivity"}
			p.InstallDuringSetup = new(true)
		}),
	}, false, http.StatusOK)
	titleID := *resp.Apps[0].TitleID

	versions := s.msVersions(titleID, env.fleetA.ID)
	require.Len(t, versions, 1)
	v := versions[0]
	assert.True(t, v.SelfService)
	require.Len(t, v.LabelsIncludeAny, 1)
	assert.Equal(t, label.Name, v.LabelsIncludeAny[0].LabelName)
	require.Len(t, v.Categories, 1)
	assert.Contains(t, v.Categories[0], "Productivity") // stored with its emoji prefix

	var list getSetupExperienceSoftwareResponse
	s.DoJSON("GET", "/api/latest/fleet/setup_experience/software", nil, http.StatusOK, &list, "platform", "windows", "fleet_id", fmt.Sprint(env.fleetA.ID))
	require.Len(t, list.SoftwareTitles, 1)
	assert.Equal(t, titleID, list.SoftwareTitles[0].ID)
}
