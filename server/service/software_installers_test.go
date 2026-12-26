package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	eeservice "github.com/fleetdm/fleet/v4/ee/server/service"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/installersize"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/datastore/filesystem"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/klauspost/compress/gzhttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadSoftwareInstallerDecodeTitleID(t *testing.T) {
	testCases := []struct {
		name      string
		value     *string
		want      *uint
		wantError string
	}{
		{name: "omitted"},
		{name: "valid", value: new("42"), want: new(uint(42))},
		{name: "invalid", value: new("invalid"), wantError: "Invalid software_title_id: invalid"},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			file, err := writer.CreateFormFile("software", "test.sh")
			require.NoError(t, err)
			_, err = file.Write([]byte("#!/bin/sh\n"))
			require.NoError(t, err)
			if tt.value != nil {
				require.NoError(t, writer.WriteField("software_title_id", *tt.value))
			}
			require.NoError(t, writer.Close())

			request := httptest.NewRequest(http.MethodPost, "/api/latest/fleet/software/package", &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			ctx := installersize.NewContext(t.Context(), int64(body.Len()))
			decoded, err := (uploadSoftwareInstallerRequest{}).DecodeRequest(ctx, request)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, decoded.(*uploadSoftwareInstallerRequest).TitleID)
		})
	}
}

func TestUpdateSoftwareInstallerDecodeDisplayNameLength(t *testing.T) {
	testCases := []struct {
		name        string
		displayName string
		wantError   bool
	}{
		{name: "255 ASCII characters", displayName: strings.Repeat("a", 255)},
		{name: "256 ASCII characters", displayName: strings.Repeat("a", 256), wantError: true},
		// 3 bytes per character in UTF-8: 765 bytes, still 255 characters.
		{name: "255 Japanese characters", displayName: strings.Repeat("企", 255)},
		{name: "256 Japanese characters", displayName: strings.Repeat("企", 256), wantError: true},
		{name: "255 accented characters", displayName: strings.Repeat("ü", 255)},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("display_name", tt.displayName))
			require.NoError(t, writer.Close())

			request := httptest.NewRequest(http.MethodPatch, "/api/latest/fleet/software/titles/1/package", &body)
			request.Header.Set("Content-Type", writer.FormDataContentType())
			request.SetPathValue("id", "1")
			ctx := installersize.NewContext(t.Context(), int64(body.Len()))
			decoded, err := (updateSoftwareInstallerRequest{}).DecodeRequest(ctx, request)
			if tt.wantError {
				require.ErrorContains(t, err, "The maximum display name length is 255 characters.")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.displayName, *decoded.(*updateSoftwareInstallerRequest).DisplayName)
		})
	}
}

func TestSoftwareInstallersAuth(t *testing.T) {
	ds := new(mock.Store)

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license})

	testCases := []struct {
		name            string
		user            *fleet.User
		teamID          *uint
		shouldFailRead  bool
		shouldFailWrite bool
	}{
		{"no role no team", test.UserNoRoles, nil, true, true},
		{"no role team 0", test.UserNoRoles, ptr.Uint(0), true, true},
		{"no role team", test.UserNoRoles, ptr.Uint(1), true, true},
		{"global admin no team", test.UserAdmin, nil, false, false},
		{"global admin team 0", test.UserAdmin, ptr.Uint(0), false, false},
		{"global admin team", test.UserAdmin, ptr.Uint(1), false, false},
		{"global maintainer no team", test.UserMaintainer, nil, false, false},
		{"global mainteiner team 0", test.UserMaintainer, ptr.Uint(0), false, false},
		{"global maintainer team", test.UserMaintainer, ptr.Uint(1), false, false},
		{"global observer no team", test.UserObserver, nil, true, true},
		{"global observer team 0", test.UserObserver, ptr.Uint(0), true, true},
		{"global observer team", test.UserObserver, ptr.Uint(1), true, true},
		{"global observer+ no team", test.UserObserverPlus, nil, true, true},
		{"global observer+ team 0", test.UserObserverPlus, ptr.Uint(0), true, true},
		{"global observer+ team", test.UserObserverPlus, ptr.Uint(1), true, true},
		{"global gitops no team", test.UserGitOps, nil, true, false},
		{"global gitops team 0", test.UserGitOps, ptr.Uint(0), false, false},
		{"global gitops team", test.UserGitOps, ptr.Uint(1), false, false},
		{"global technician no team", test.UserTechnician, nil, false, true},
		{"global technician team 0", test.UserTechnician, new(uint(0)), false, true},
		{"global technician team", test.UserTechnician, new(uint(1)), false, true},
		{"team admin no team", test.UserTeamAdminTeam1, nil, true, true},
		{"team admin team 0", test.UserTeamAdminTeam1, ptr.Uint(0), true, true},
		{"team admin team", test.UserTeamAdminTeam1, ptr.Uint(1), false, false},
		{"team admin other team", test.UserTeamAdminTeam2, ptr.Uint(1), true, true},
		{"team maintainer no team", test.UserTeamMaintainerTeam1, nil, true, true},
		{"team maintainer team 0", test.UserTeamMaintainerTeam1, ptr.Uint(0), true, true},
		{"team maintainer team", test.UserTeamMaintainerTeam1, ptr.Uint(1), false, false},
		{"team maintainer other team", test.UserTeamMaintainerTeam2, ptr.Uint(1), true, true},
		{"team observer no team", test.UserTeamObserverTeam1, nil, true, true},
		{"team observer team 0", test.UserTeamObserverTeam1, ptr.Uint(0), true, true},
		{"team observer team", test.UserTeamObserverTeam1, ptr.Uint(1), true, true},
		{"team observer other team", test.UserTeamObserverTeam2, ptr.Uint(1), true, true},
		{"team observer+ no team", test.UserTeamObserverPlusTeam1, nil, true, true},
		{"team observer+ team 0", test.UserTeamObserverPlusTeam1, ptr.Uint(0), true, true},
		{"team observer+ team", test.UserTeamObserverPlusTeam1, ptr.Uint(1), true, true},
		{"team observer+ other team", test.UserTeamObserverPlusTeam2, ptr.Uint(1), true, true},
		{"team gitops no team", test.UserTeamGitOpsTeam1, nil, true, true},
		{"team gitops team 0", test.UserTeamGitOpsTeam1, ptr.Uint(0), true, true},
		{"team gitops team", test.UserTeamGitOpsTeam1, ptr.Uint(1), false, false},
		{"team gitops other team", test.UserTeamGitOpsTeam2, ptr.Uint(1), true, true},
		{"team technician no team", test.UserTeamTechnicianTeam1, nil, true, true},
		{"team technician team 0", test.UserTeamTechnicianTeam1, new(uint(0)), true, true},
		{"team technician team", test.UserTeamTechnicianTeam1, new(uint(1)), false, true},
		{"team technician other team", test.UserTeamTechnicianTeam2, new(uint(1)), true, true},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			ds.GetSoftwareInstallerMetadataByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint, withScripts bool) (*fleet.SoftwareInstaller, error) {
				return &fleet.SoftwareInstaller{TeamID: tt.teamID}, nil
			}
			ds.GetVPPAppMetadataByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint) (*fleet.VPPAppStoreApp, error) {
				if tt.teamID == nil {
					return &fleet.VPPAppStoreApp{VPPAppsTeamsID: 0}, nil
				}
				return &fleet.VPPAppStoreApp{VPPAppsTeamsID: *tt.teamID}, nil
			}
			ds.GetAppStoreAppVersionsByTeamAndTitleIDFunc = func(ctx context.Context, teamID uint, titleID uint) ([]*fleet.VPPAppStoreApp, error) {
				return []*fleet.VPPAppStoreApp{{VPPAppsTeamsID: teamID}}, nil
			}
			ds.GetInHouseAppMetadataByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint) (*fleet.SoftwareInstaller, error) {
				return &fleet.SoftwareInstaller{TeamID: tt.teamID}, nil
			}
			ds.GetSoftwarePackagesByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint) ([]*fleet.SoftwareInstaller, error) {
				return []*fleet.SoftwareInstaller{{TeamID: tt.teamID, InstallerID: 1}}, nil
			}

			ds.DeleteSoftwareInstallerFunc = func(ctx context.Context, installerID uint) error {
				return nil
			}

			tokenExpiration := time.Now().Add(24 * time.Hour)
			token, err := test.CreateVPPTokenEncoded(tokenExpiration, "fleet", "ca")
			require.NoError(t, err)
			ds.GetVPPTokenByTeamIDFunc = func(ctx context.Context, teamID *uint) (*fleet.VPPTokenDB, error) {
				return &fleet.VPPTokenDB{
					ID:        1,
					OrgName:   "Fleet",
					Location:  "Earth",
					RenewDate: tokenExpiration,
					Token:     string(token),
					Teams:     nil,
				}, nil
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{}, nil
			}
			ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
				if tt.teamID != nil {
					return &fleet.TeamLite{ID: *tt.teamID}, nil
				}

				return nil, nil
			}

			ds.TeamExistsFunc = func(ctx context.Context, teamID uint) (bool, error) {
				return false, nil
			}

			ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, assetNames []fleet.MDMAssetName,
				_ sqlx.QueryerContext,
			) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
				return map[fleet.MDMAssetName]fleet.MDMConfigAsset{}, nil
			}

			_, err = svc.DownloadSoftwareInstaller(ctx, false, "media", 1, tt.teamID, nil)
			if tt.teamID == nil {
				require.Error(t, err)
			} else {
				checkAuthErr(t, tt.shouldFailRead, err)
			}

			// Download and request a token for a package id that doesn't exist, users without read access
			// should get a permission error and the others a not found error.
			_, err = svc.DownloadSoftwareInstaller(ctx, false, "media", 1, tt.teamID, new(uint(2)))
			switch {
			case tt.teamID == nil:
				require.Error(t, err)
			case tt.shouldFailRead:
				checkAuthErr(t, true, err)
			default:
				require.True(t, fleet.IsNotFound(err))
			}
			_, err = svc.GenerateSoftwareInstallerToken(ctx, "media", 1, tt.teamID, new(uint(2)))
			switch {
			case tt.teamID == nil:
				require.Error(t, err)
			case tt.shouldFailRead:
				checkAuthErr(t, true, err)
			default:
				require.True(t, fleet.IsNotFound(err))
			}

			err = svc.DeleteSoftwareInstaller(ctx, 1, tt.teamID, nil, nil)
			if tt.teamID == nil {
				require.Error(t, err)
			} else {
				checkAuthErr(t, tt.shouldFailWrite, err)
			}

			// Note: these calls always return an error because they're attempting to unmarshal a
			// non-existent VPP token.
			_, err = svc.GetAppStoreApps(ctx, tt.teamID, nil)
			if tt.teamID == nil {
				require.Error(t, err)
			} else if tt.shouldFailRead {
				checkAuthErr(t, true, err)
			}

			_, err = svc.AddAppStoreApp(ctx, tt.teamID, fleet.VPPAppTeam{AdamID: "123", Platform: fleet.IOSPlatform})
			if tt.teamID == nil {
				require.Error(t, err)
			} else if tt.shouldFailWrite {
				checkAuthErr(t, true, err)
			}

			// TODO: configure test with mock software installer store and add tests to check upload auth
		})
	}
}

func TestUpgradeCodeMigration(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	_, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license})

	dir := t.TempDir()
	softwareInstallStore, err := filesystem.NewSoftwareInstallerStore(dir)
	require.NoError(t, err)
	tfr, err := fleet.NewKeepFileReader(filepath.Join("testdata", "software-installers", "fleet-osquery.msi"))
	require.NoError(t, err)
	defer tfr.Close()
	require.NoError(t, softwareInstallStore.Put(ctx, "deadbeef", tfr))

	ds.GetMSIInstallersWithoutUpgradeCodeFunc = func(ctx context.Context) (map[uint]string, error) {
		return map[uint]string{uint(1): "deadbeef", uint(2): "deadbeef", uint(3): "noexist", uint(4): "noexist"}, nil
	}

	updatedInstallerIDs := map[uint]struct{}{}
	ds.UpdateInstallerUpgradeCodeFunc = func(ctx context.Context, installerID uint, upgradeCode string) error {
		updatedInstallerIDs[installerID] = struct{}{}
		require.Equal(t, "{B681CB20-107E-428A-9B14-2D3C1AFED244}", upgradeCode)
		return nil
	}

	require.NoError(t, eeservice.UpgradeCodeMigration(ctx, ds, softwareInstallStore, slog.New(slog.DiscardHandler)))
	require.True(t, ds.UpdateInstallerUpgradeCodeFuncInvoked)
	require.Len(t, updatedInstallerIDs, 2)
}

// TestValidateSoftwareLabels tests logic for validating labels associated with software (VPP apps,
// FMAs, and custom packages)
func TestValidateSoftwareLabels(t *testing.T) {
	ds := new(mock.Store)

	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license})

	t.Run("validate no update", func(t *testing.T) {
		t.Run("no auth context", func(t *testing.T) {
			_, err := eeservice.ValidateSoftwareLabels(context.Background(), svc, nil, nil, nil, nil)
			require.ErrorContains(t, err, "Authentication required")
		})

		authCtx := authz_ctx.AuthorizationContext{}
		ctx = authz_ctx.NewContext(ctx, &authCtx)

		t.Run("no auth checked", func(t *testing.T) {
			_, err := eeservice.ValidateSoftwareLabels(ctx, svc, nil, nil, nil, nil)
			require.ErrorContains(t, err, "Authentication required")
		})

		// validator requires that an authz check has been performed upstream so we'll set it now for
		// the rest of the tests
		authCtx.SetChecked()
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}})

		mockLabels := map[string]uint{
			"foo": 1,
			"bar": 2,
			"baz": 3,
		}

		ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
			res := make(map[string]uint)
			if names == nil {
				return res, nil
			}
			for _, name := range names {
				if id, ok := mockLabels[name]; ok {
					res[name] = id
				}
			}
			return res, nil
		}
		ds.LabelsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]*fleet.Label, error) {
			res := make(map[string]*fleet.Label)
			if names == nil {
				return res, nil
			}
			for _, name := range names {
				if id, ok := mockLabels[name]; ok {
					res[name] = &fleet.Label{
						ID:   id,
						Name: name,
					}
				}
			}
			return res, nil
		}

		testCases := []struct {
			name              string
			payloadIncludeAny []string
			payloadExcludeAny []string
			payloadIncludeAll []string
			expectLabels      map[string]fleet.LabelIdent
			expectScope       fleet.LabelScope
			expectError       string
		}{
			{
				"no labels",
				nil,
				nil,
				nil,
				nil,
				"",
				"",
			},
			{
				"include labels",
				[]string{"foo", "bar"},
				nil,
				nil,
				map[string]fleet.LabelIdent{
					"foo": {LabelID: 1, LabelName: "foo"},
					"bar": {LabelID: 2, LabelName: "bar"},
				},
				fleet.LabelScopeIncludeAny,
				"",
			},
			{
				"exclude labels",
				nil,
				[]string{"bar", "baz"},
				nil,
				map[string]fleet.LabelIdent{
					"bar": {LabelID: 2, LabelName: "bar"},
					"baz": {LabelID: 3, LabelName: "baz"},
				},
				fleet.LabelScopeExcludeAny,
				"",
			},
			{
				"include and exclude labels",
				[]string{"foo"},
				[]string{"bar"},
				nil,
				nil,
				"",
				`Only one of "labels_include_all", "labels_include_any" or "labels_exclude_any" can be included.`,
			},
			{
				"non-existent label",
				[]string{"foo", "qux"},
				nil,
				nil,
				nil,
				"",
				`Couldn't update. Label "qux" doesn't exist. Please remove the label from the software`,
			},
			{
				"duplicate label",
				[]string{"foo", "foo"},
				nil,
				nil,
				map[string]fleet.LabelIdent{
					"foo": {LabelID: 1, LabelName: "foo"},
				},
				fleet.LabelScopeIncludeAny,
				"",
			},
			{
				"empty slice",
				nil,
				[]string{},
				nil,
				nil,
				"",
				"",
			},
			{
				"empty string",
				nil,
				[]string{""},
				nil,
				nil,
				"",
				`Couldn't update. Label "" doesn't exist. Please remove the label from the software`,
			},
		}
		for _, tt := range testCases {
			t.Run(tt.name, func(t *testing.T) {
				got, err := eeservice.ValidateSoftwareLabels(ctx, svc, nil, tt.payloadIncludeAny, tt.payloadExcludeAny, tt.payloadIncludeAll)
				if tt.expectError != "" {
					require.Error(t, err)
					require.Contains(t, err.Error(), tt.expectError)
				} else {
					require.NoError(t, err)
					require.NotNil(t, got)
					require.Equal(t, tt.expectScope, got.LabelScope)
					require.Equal(t, tt.expectLabels, got.ByName)
				}
			})
		}
	})

	t.Run("validate update", func(t *testing.T) {
		t.Run("no auth context", func(t *testing.T) {
			_, _, err := eeservice.ValidateSoftwareLabelsForUpdate(context.Background(), svc, nil, nil, nil, nil)
			require.ErrorContains(t, err, "Authentication required")
		})

		authCtx := authz_ctx.AuthorizationContext{}
		ctx = authz_ctx.NewContext(ctx, &authCtx)

		t.Run("no auth checked", func(t *testing.T) {
			_, _, err := eeservice.ValidateSoftwareLabelsForUpdate(ctx, svc, nil, nil, nil, nil)
			require.ErrorContains(t, err, "Authentication required")
		})

		// validator requires that an authz check has been performed upstream so we'll set it now for
		// the rest of the tests
		authCtx.SetChecked()

		mockLabels := map[string]uint{
			"foo": 1,
			"bar": 2,
			"baz": 3,
		}

		ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, filter fleet.TeamFilter) (map[string]uint, error) {
			res := make(map[string]uint)
			if names == nil {
				return res, nil
			}
			for _, name := range names {
				if id, ok := mockLabels[name]; ok {
					res[name] = id
				}
			}
			return res, nil
		}

		testCases := []struct {
			name              string
			existingInstaller *fleet.SoftwareInstaller
			payloadIncludeAny []string
			payloadExcludeAny []string
			payloadIncludeAll []string
			shouldUpdate      bool
			expectLabels      map[string]fleet.LabelIdent
			expectScope       fleet.LabelScope
			expectError       string
		}{
			{
				"no installer",
				nil,
				nil,
				[]string{"foo"},
				nil,
				false,
				nil,
				"",
				"existing installer must be provided",
			},
			{
				"no labels",
				&fleet.SoftwareInstaller{},
				nil,
				nil,
				nil,
				false,
				nil,
				"",
				"",
			},
			{
				"add label",
				&fleet.SoftwareInstaller{
					LabelsIncludeAny: []fleet.SoftwareScopeLabel{{LabelID: 1, LabelName: "foo"}},
					LabelsExcludeAny: []fleet.SoftwareScopeLabel{},
				},
				[]string{"foo", "bar"},
				nil,
				nil,
				true,
				map[string]fleet.LabelIdent{
					"foo": {LabelID: 1, LabelName: "foo"},
					"bar": {LabelID: 2, LabelName: "bar"},
				},
				fleet.LabelScopeIncludeAny,
				"",
			},
			{
				"change scope",
				&fleet.SoftwareInstaller{
					LabelsIncludeAny: []fleet.SoftwareScopeLabel{{LabelID: 1, LabelName: "foo"}},
					LabelsExcludeAny: []fleet.SoftwareScopeLabel{},
				},
				nil,
				[]string{"foo"},
				nil,
				true,
				map[string]fleet.LabelIdent{
					"foo": {LabelID: 1, LabelName: "foo"},
				},
				fleet.LabelScopeExcludeAny,
				"",
			},
			{
				"remove label",
				&fleet.SoftwareInstaller{
					LabelsIncludeAny: []fleet.SoftwareScopeLabel{{LabelID: 1, LabelName: "foo"}},
					LabelsExcludeAny: []fleet.SoftwareScopeLabel{},
				},
				[]string{},
				nil,
				nil,
				true,
				nil,
				"",
				"",
			},
			{
				"no change",
				&fleet.SoftwareInstaller{
					LabelsIncludeAny: []fleet.SoftwareScopeLabel{{LabelID: 1, LabelName: "foo"}},
					LabelsExcludeAny: []fleet.SoftwareScopeLabel{},
				},
				[]string{"foo"},
				nil,
				nil,
				false,
				nil,
				"",
				"",
			},
		}

		for _, tt := range testCases {
			t.Run(tt.name, func(t *testing.T) {
				shouldUpate, got, err := eeservice.ValidateSoftwareLabelsForUpdate(ctx, svc, tt.existingInstaller, tt.payloadIncludeAny, tt.payloadExcludeAny, tt.payloadIncludeAll)
				if tt.expectError != "" {
					require.Error(t, err)
					require.Contains(t, err.Error(), tt.expectError)
				} else {
					require.NoError(t, err)
					if tt.shouldUpdate {
						require.True(t, shouldUpate)
						require.NotNil(t, got)
						require.Equal(t, tt.expectScope, got.LabelScope)
						require.Equal(t, tt.expectLabels, got.ByName)
					} else {
						require.False(t, shouldUpate)
						require.Nil(t, got)
					}
				}
			})
		}
	})
}

func getPathRelative(relativePath string) string {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		panic("failed to get runtime caller info")
	}
	sourceDir := filepath.Dir(currentFile)
	return filepath.Join(sourceDir, relativePath)
}

type mockInstallerStore struct {
	putCount atomic.Int32
	onPut    func()
}

func (m *mockInstallerStore) Get(ctx context.Context, iconID string) (io.ReadCloser, int64, error) {
	return nil, 0, errors.New("mock installer store get")
}

func (m *mockInstallerStore) Put(ctx context.Context, iconID string, content io.ReadSeeker) error {
	m.putCount.Add(1)
	if m.putCount.Load() == fleet.BatchUploadMaxRetries {
		m.onPut()
	}

	return errors.New("mock store put")
}

func (m *mockInstallerStore) Exists(ctx context.Context, iconID string) (bool, error) {
	return false, nil
}

func (m *mockInstallerStore) Cleanup(ctx context.Context, usedIconIDs []string, removeCreatedBefore time.Time) (int, error) {
	return 0, nil
}

func (m *mockInstallerStore) Sign(_ context.Context, _ string, _ time.Duration) (string, error) {
	return "", errors.New("mock store sign")
}

func TestSoftwareInstallerUploadRetries(t *testing.T) {
	dev_mode.SetOverride("FLEET_DEV_BATCH_RETRY_INTERVAL", "1s")
	defer dev_mode.ClearOverride("FLEET_DEV_BATCH_RETRY_INTERVAL")

	ds := new(mock.Store)
	lic := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	kvStore := &mock.KVStore{}
	kvStore.SetFunc = func(ctx context.Context, key string, value string, expireTime time.Duration) error {
		return nil
	}
	var statusMu sync.Mutex
	status := fleet.BatchSetSoftwareInstallersStatusProcessing
	kvStore.GetFunc = func(ctx context.Context, key string) (*string, error) {
		statusMu.Lock()
		defer statusMu.Unlock()
		// Only the batch status key holds a value here. The sibling keys for deleted
		// packages, categories and download progress are all empty.
		if strings.Contains(key, ":") {
			return nil, nil
		}
		return ptr.String(status), nil
	}

	installerStore := new(mockInstallerStore)
	installerStore.onPut = func() {
		statusMu.Lock()
		defer statusMu.Unlock()
		status = fleet.BatchSetSoftwareInstallersStatusFailed + ":"
	}

	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: lic, SoftwareInstallStore: installerStore, KeyValueStore: kvStore})

	authCtx := authz_ctx.AuthorizationContext{}
	ctx = authz_ctx.NewContext(ctx, &authCtx)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})

	actx, _ := authz_ctx.FromContext(ctx)
	actx.SetChecked()

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		return &fleet.Team{ID: 1, Name: "foo"}, nil
	}

	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}

	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{ID: 1, Name: "foo"}, nil
	}

	ds.BatchSetSoftwareInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) ([]uint, error) {
		return nil, nil
	}

	ds.BatchSetInHouseAppsInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) error {
		return nil
	}

	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}

	ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256 string, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
		return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
	}

	ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
		return nil, nil
	}

	ds.GetSoftwareInstallersFunc = func(ctx context.Context, tmID uint) ([]fleet.SoftwarePackageResponse, error) {
		return []fleet.SoftwarePackageResponse{}, nil
	}

	ds.GetSoftwareInstallersPendingDeletionFunc = func(ctx context.Context, tmID *uint, incoming []fleet.SoftwareTitleIdentifier) ([]fleet.DeletedSoftwarePackage, error) {
		return nil, nil
	}

	baseDir := getPathRelative("./testdata/software-installers/")

	// start the web server that will serve the installer
	srv := httptest.NewServer(
		http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				http.ServeFile(w, r, filepath.Join(baseDir, filepath.Base(r.URL.Path)))

			},
		),
	)
	t.Cleanup(srv.Close)

	_, err := svc.BatchSetSoftwareInstallers(ctx, "foo", []*fleet.SoftwareInstallerPayload{{
		URL:             srv.URL + "/dummy_installer.pkg",
		InstallScript:   "install",
		UninstallScript: "uninstall",
		SelfService:     false,
		FleetMaintained: false,
		Filename:        "foo",
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
		Categories:      optjson.SetSlice([]string{}),
		DisplayName:     "foo",
	}}, false)
	require.NoError(t, err)

	timeout := time.After(30 * time.Second)
	for {
		result, err := svc.GetBatchSetSoftwareInstallersResult(ctx, "foo", "requestuuid", false)
		require.NoError(t, err)
		// The status will be failed IFF
		// the mock installer store's Put method was called fleet.BatchUploadMaxRetries times.
		if result.Status == fleet.BatchSetSoftwareInstallersStatusFailed {
			require.Empty(t, result.Packages)
			break
		}
		select {
		case <-timeout:
			// If the max number of retries isn't hit, then the test will timeout.
			t.Fatalf("get batch set software installers result timeout")
		case <-time.After(500 * time.Millisecond):
			// OK, continue
		}
	}

}

func TestGetBatchSetSoftwareInstallersResultAuth(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	kvStore := &mock.KVStore{}
	kvStore.GetFunc = func(ctx context.Context, key string) (*string, error) {
		// Completed is the only status that authorizes against the fleet.
		if strings.Contains(key, ":") {
			return nil, nil
		}
		return new(fleet.BatchSetSoftwareInstallersStatusCompleted), nil
	}

	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, KeyValueStore: kvStore})

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		return &fleet.Team{ID: 1, Name: name}, nil
	}
	ds.GetSoftwareInstallersFunc = func(ctx context.Context, teamID uint) ([]fleet.SoftwarePackageResponse, error) {
		return nil, nil
	}

	// Reading a batch result takes the same read as the fleet's installers, so observers are
	// out even though they can read the fleet's software titles.
	testCases := []struct {
		name       string
		user       *fleet.User
		teamName   string
		shouldFail bool
	}{
		{"global admin", test.UserAdmin, "team1", false},
		{"global maintainer", test.UserMaintainer, "team1", false},
		{"global technician", test.UserTechnician, "team1", false},
		{"global gitops", test.UserGitOps, "team1", false},
		{"global observer", test.UserObserver, "team1", true},
		{"global observer+", test.UserObserverPlus, "team1", true},
		{"no role", test.UserNoRoles, "team1", true},
		{"team admin", test.UserTeamAdminTeam1, "team1", false},
		{"team technician", test.UserTeamTechnicianTeam1, "team1", false},
		{"team gitops", test.UserTeamGitOpsTeam1, "team1", false},
		{"team observer", test.UserTeamObserverTeam1, "team1", true},
		{"team observer+", test.UserTeamObserverPlusTeam1, "team1", true},
		{"team admin other fleet", test.UserTeamAdminTeam2, "team1", true},
		{"team technician other fleet", test.UserTeamTechnicianTeam2, "team1", true},
		{"global admin unassigned", test.UserAdmin, "", false},
		{"global observer unassigned", test.UserObserver, "", true},
		{"team admin unassigned", test.UserTeamAdminTeam1, "", true},
		{"no role unassigned", test.UserNoRoles, "", true},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			_, err := svc.GetBatchSetSoftwareInstallersResult(ctx, tt.teamName, "request-uuid", false)
			checkAuthErr(t, tt.shouldFail, err)
		})
	}

	// A running batch reports only progress, so anyone logged in can poll it.
	t.Run("polling a running batch only takes a logged in user", func(t *testing.T) {
		processingKVStore := &mock.KVStore{}
		processingKVStore.GetFunc = func(ctx context.Context, key string) (*string, error) {
			if strings.Contains(key, ":") {
				return nil, nil
			}
			return new(fleet.BatchSetSoftwareInstallersStatusProcessing), nil
		}
		processingSvc, processingCtx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, KeyValueStore: processingKVStore})

		ctx := viewer.NewContext(processingCtx, viewer.Viewer{User: test.UserTeamObserverTeam1})
		result, err := processingSvc.GetBatchSetSoftwareInstallersResult(ctx, "team1", "request-uuid", false)
		require.NoError(t, err)
		require.Equal(t, fleet.BatchSetSoftwareInstallersStatusProcessing, result.Status)
	})
}

func TestSoftwareBatchProgressWriteFailure(t *testing.T) {
	// Progress is only ever printed for the user, so losing it must not turn a batch that
	// would have succeeded into a failed one.
	ds := new(mock.Store)
	lic := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}

	var kvMu sync.Mutex
	batchStatus := fleet.BatchSetSoftwareInstallersStatusProcessing

	kvStore := &mock.KVStore{}
	kvStore.SetFunc = func(ctx context.Context, key string, value string, expireTime time.Duration) error {
		kvMu.Lock()
		defer kvMu.Unlock()
		switch {
		case strings.HasSuffix(key, ":downloaded"):
			return errors.New("progress write failed")
		case !strings.Contains(key, ":"):
			batchStatus = value
		}
		return nil
	}
	kvStore.GetFunc = func(ctx context.Context, key string) (*string, error) {
		kvMu.Lock()
		defer kvMu.Unlock()
		if strings.Contains(key, ":") {
			return nil, nil
		}
		return new(batchStatus), nil
	}

	softwareInstallStore, err := filesystem.NewSoftwareInstallerStore(t.TempDir())
	require.NoError(t, err)

	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{
		License:              lic,
		SoftwareInstallStore: softwareInstallStore,
		KeyValueStore:        kvStore,
	})

	authCtx := authz_ctx.AuthorizationContext{}
	ctx = authz_ctx.NewContext(ctx, &authCtx)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})
	actx, _ := authz_ctx.FromContext(ctx)
	actx.SetChecked()

	ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
		return &fleet.Team{ID: 1, Name: "foo"}, nil
	}
	ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
		return &fleet.TeamLite{ID: 1, Name: "foo"}, nil
	}
	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
		return nil
	}
	ds.GetSoftwareCategoryNameToIDMapFunc = func(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
		return map[string]uint{}, nil
	}
	ds.GetTeamsWithInstallerByHashFunc = func(ctx context.Context, sha256 string, url string) (map[uint][]*fleet.ExistingSoftwareInstaller, error) {
		return map[uint][]*fleet.ExistingSoftwareInstaller{}, nil
	}
	ds.GetInstallerByTeamAndURLFunc = func(ctx context.Context, teamID *uint, url string) (*fleet.ExistingSoftwareInstaller, error) {
		return nil, nil
	}
	ds.BatchSetSoftwareInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) ([]uint, error) {
		return nil, nil
	}
	ds.BatchSetInHouseAppsInstallersFunc = func(ctx context.Context, tmID *uint, installers []*fleet.UploadSoftwareInstallerPayload) error {
		return nil
	}
	ds.GetSoftwareInstallersPendingDeletionFunc = func(ctx context.Context, tmID *uint, incoming []fleet.SoftwareTitleIdentifier) ([]fleet.DeletedSoftwarePackage, error) {
		return nil, nil
	}
	ds.GetSoftwareInstallersFunc = func(ctx context.Context, tmID uint) ([]fleet.SoftwarePackageResponse, error) {
		return []fleet.SoftwarePackageResponse{}, nil
	}

	baseDir := getPathRelative("./testdata/software-installers/")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(baseDir, filepath.Base(r.URL.Path)))
	}))
	t.Cleanup(srv.Close)

	requestUUID, err := svc.BatchSetSoftwareInstallers(ctx, "foo", []*fleet.SoftwareInstallerPayload{{
		URL:             srv.URL + "/dummy_installer.pkg",
		InstallScript:   "install",
		UninstallScript: "uninstall",
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
		Categories:      optjson.SetSlice([]string{}),
	}}, false)
	require.NoError(t, err)

	timeout := time.After(10 * time.Second)
	for {
		result, err := svc.GetBatchSetSoftwareInstallersResult(ctx, "foo", requestUUID, false)
		require.NoError(t, err)
		if result.Status == fleet.BatchSetSoftwareInstallersStatusCompleted {
			break
		}
		require.NotEqual(t, fleet.BatchSetSoftwareInstallersStatusFailed, result.Status, result.Message)
		select {
		case <-timeout:
			t.Fatal("batch never completed")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// softwareItemService records the item selector that the software item endpoints pass to the service.
type softwareItemService struct {
	fleet.Service
	installerID, versionID *uint
}

var errSoftwareItemRecorded = errors.New("recorded")

func (s *softwareItemService) UpdateSoftwareInstaller(_ context.Context, p *fleet.UpdateSoftwareInstallerPayload) (*fleet.SoftwareInstaller, error) {
	s.installerID = &p.InstallerID
	return nil, errSoftwareItemRecorded
}

func (s *softwareItemService) UpdateAppStoreApp(_ context.Context, _ uint, _ *uint, p fleet.AppStoreAppUpdatePayload) (*fleet.VPPAppStoreApp, *fleet.ActivityEditedAppStoreApp, error) {
	s.versionID = p.VersionID
	return nil, nil, errSoftwareItemRecorded
}

func (s *softwareItemService) DeleteSoftwareInstaller(_ context.Context, _ uint, _ *uint, installerID, versionID *uint) error {
	s.installerID, s.versionID = installerID, versionID
	return errSoftwareItemRecorded
}

func (s *softwareItemService) DownloadSoftwareInstaller(_ context.Context, _ bool, _ string, _ uint, _ *uint,
	installerID *uint) (*fleet.DownloadSoftwareInstallerPayload, error) {
	s.installerID = installerID
	return nil, errSoftwareItemRecorded
}

func (s *softwareItemService) GenerateSoftwareInstallerToken(_ context.Context, _ string, _ uint, _ *uint, installerID *uint) (string, error) {
	s.installerID = installerID
	return "", errSoftwareItemRecorded
}

func TestSoftwareItemEndpointsSelectorAndDeprecationLog(t *testing.T) {
	warning := func(deprecated, path string) []any {
		return []any{
			"deprecated_path", deprecated,
			"deprecation_warning", `The "` + deprecated + `" endpoint is deprecated. Use "` + path + `" instead.`,
		}
	}
	const (
		oldPatchPackage    = "PATCH /software/titles/:id/package"
		newPatchPackage    = "PATCH /software/titles/:software_title_id/packages/:package_id"
		oldPatchAppStore   = "PATCH /software/titles/:title_id/app_store_app"
		newPatchAppStore   = "PATCH /software/titles/:software_title_id/app_store_apps/:version_id"
		oldDelete          = "DELETE /software/titles/:software_title_id/available_for_install"
		newDeleteVersion   = "DELETE /software/titles/:software_title_id/app_store_apps/:version_id"
		oldDownloadPackage = "GET /software/titles/:id/package"
		newDownloadPackage = "GET /software/titles/:software_title_id/packages/:package_id"
		oldPackageToken    = "POST /software/titles/:software_title_id/package/token"              //nolint:gosec // G101: endpoint path, not a credential
		newPackageToken    = "POST /software/titles/:software_title_id/packages/:package_id/token" //nolint:gosec // G101: endpoint path, not a credential
	)

	for _, tc := range []struct {
		name            string
		call            func(context.Context, fleet.Service) (fleet.Errorer, error)
		wantInstallerID *uint
		wantVersionID   *uint
		wantExtras      []any
	}{
		{
			name: "package URL wins over installer_id",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return updateSoftwareInstallerEndpoint(ctx, &updateSoftwareInstallerRequest{PackageID: new(uint(2)), InstallerID: new(uint(3))}, svc)
			},
			wantInstallerID: new(uint(2)),
		},
		{
			name: "deprecated package PATCH uses installer_id and logs",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return updateSoftwareInstallerEndpoint(ctx, &updateSoftwareInstallerRequest{InstallerID: new(uint(3))}, svc)
			},
			wantInstallerID: new(uint(3)),
			wantExtras:      warning(oldPatchPackage, newPatchPackage),
		},
		{
			name: "App Store URL wins over version_id",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return updateAppStoreAppEndpoint(ctx, &updateAppStoreAppRequest{PathVersionID: new(uint(4)), VersionID: new(uint(5))}, svc)
			},
			wantVersionID: new(uint(4)),
		},
		{
			name: "deprecated App Store PATCH uses version_id and logs",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return updateAppStoreAppEndpoint(ctx, &updateAppStoreAppRequest{VersionID: new(uint(5))}, svc)
			},
			wantVersionID: new(uint(5)),
			wantExtras:    warning(oldPatchAppStore, newPatchAppStore),
		},
		{
			name: "package DELETE URL ignores query selectors",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return deleteSoftwareInstallerEndpoint(ctx, &deleteSoftwareInstallerRequest{PackageID: new(uint(6)), InstallerID: new(uint(7)), VersionID: new(uint(8))}, svc)
			},
			wantInstallerID: new(uint(6)),
		},
		{
			name: "App Store DELETE URL ignores query selectors",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return deleteSoftwareInstallerEndpoint(ctx, &deleteSoftwareInstallerRequest{AppStoreAppVersionID: new(uint(9)), InstallerID: new(uint(7)), VersionID: new(uint(8))}, svc)
			},
			wantVersionID: new(uint(9)),
		},
		{
			name: "deprecated DELETE with version_id names the App Store URL",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return deleteSoftwareInstallerEndpoint(ctx, &deleteSoftwareInstallerRequest{VersionID: new(uint(8))}, svc)
			},
			wantVersionID: new(uint(8)),
			wantExtras:    warning(oldDelete, newDeleteVersion),
		},
		{
			name: "deprecated DELETE without a selector deletes all and names the package and App Store URLs",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return deleteSoftwareInstallerEndpoint(ctx, &deleteSoftwareInstallerRequest{}, svc)
			},
			wantExtras: []any{
				"deprecated_path", oldDelete,
				"deprecation_warning", `The "DELETE /software/titles/:software_title_id/available_for_install" endpoint is deprecated. ` +
					`Use "DELETE /software/titles/:software_title_id/packages/:package_id" for Fleet-maintained apps, custom packages, and in-house apps, ` +
					`or "DELETE /software/titles/:software_title_id/app_store_apps/:version_id" for App Store apps.`,
			},
		},
		{
			name: "package download URL",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return getSoftwarePackageEndpoint(ctx, &getSoftwarePackageRequest{PackageID: 10}, svc)
			},
			wantInstallerID: new(uint(10)),
		},
		{
			name: "deprecated package download with package_id",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return getSoftwareInstallerEndpoint(ctx, &getSoftwareInstallerRequest{PackageID: new(uint(12))}, svc)
			},
			wantInstallerID: new(uint(12)),
			wantExtras:      warning(oldDownloadPackage, newDownloadPackage),
		},
		{
			name: "package token URL",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return getSoftwarePackageTokenEndpoint(ctx, &getSoftwarePackageRequest{PackageID: 10}, svc)
			},
			wantInstallerID: new(uint(10)),
		},
		{
			name: "deprecated package token with package_id",
			call: func(ctx context.Context, svc fleet.Service) (fleet.Errorer, error) {
				return getSoftwareInstallerTokenEndpoint(ctx, &getSoftwareInstallerRequest{PackageID: new(uint(12))}, svc)
			},
			wantInstallerID: new(uint(12)),
			wantExtras:      warning(oldPackageToken, newPackageToken),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &softwareItemService{}
			lc := &logging.LoggingContext{}
			resp, err := tc.call(logging.NewContext(t.Context(), lc), svc)
			require.NoError(t, err)
			require.ErrorIs(t, resp.Error(), errSoftwareItemRecorded)
			require.Equal(t, tc.wantInstallerID, svc.installerID)
			require.Equal(t, tc.wantVersionID, svc.versionID)
			require.Equal(t, tc.wantExtras, lc.Extras)
			if tc.wantExtras != nil {
				require.NotNil(t, lc.ForceLevel)
				require.Equal(t, slog.LevelWarn, *lc.ForceLevel)
			}
		})
	}
}

func TestGetSoftwareInstallerRequestResolvePackageID(t *testing.T) {
	warning := []any{
		"deprecated_parameter", "installer_id",
		"deprecation_warning", `The "installer_id" parameter is deprecated. Use "package_id" instead.`,
	}

	cases := []struct {
		name       string
		req        getSoftwareInstallerRequest
		wantID     *uint
		wantErr    string
		wantExtras []any
	}{
		{
			name:   "neither set",
			req:    getSoftwareInstallerRequest{},
			wantID: nil,
		},
		{
			name:   "package_id alone",
			req:    getSoftwareInstallerRequest{PackageID: new(uint(5))},
			wantID: new(uint(5)),
		},
		{
			name:       "installer_id alone logs deprecation",
			req:        getSoftwareInstallerRequest{InstallerID: new(uint(7))},
			wantID:     new(uint(7)),
			wantExtras: warning,
		},
		{
			name:    "both set returns 400",
			req:     getSoftwareInstallerRequest{PackageID: new(uint(5)), InstallerID: new(uint(7))},
			wantErr: "Conflicting parameters: cannot specify both `installer_id` (deprecated) and `package_id`",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lc := &logging.LoggingContext{}
			id, err := c.req.resolvePackageID(logging.NewContext(t.Context(), lc))
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.wantID, id)
			require.Equal(t, c.wantExtras, lc.Extras)
			if c.wantExtras != nil {
				require.NotNil(t, lc.ForceLevel)
				require.Equal(t, slog.LevelWarn, *lc.ForceLevel)
			}
		})
	}
}

type slowInstaller struct {
	chunks int
	delay  time.Duration
}

func (s *slowInstaller) Read(p []byte) (int, error) {
	if s.chunks == 0 {
		return 0, io.EOF
	}
	s.chunks--
	time.Sleep(s.delay)
	p[0] = 'x'
	return 1, nil
}

func (s *slowInstaller) Close() error { return nil }

type writeDeadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadlineSet bool
}

func (w *writeDeadlineRecorder) SetWriteDeadline(time.Time) error {
	w.writeDeadlineSet = true
	return nil
}

func TestSoftwareInstallerDownloadWriteDeadline(t *testing.T) {
	t.Run("download outlives the server write timeout", func(t *testing.T) {
		const chunks = 5
		// Wrapped like a production route, so the response writer must unwrap to the connection.
		handler := gzhttp.GzipHandler(PrometheusMetricsHandler("test_installer_download", http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				payload := &fleet.DownloadSoftwareInstallerPayload{
					Filename:  "installer.pkg",
					Installer: &slowInstaller{chunks: chunks, delay: 100 * time.Millisecond},
					Size:      chunks,
				}
				assert.NoError(t, encodeResponse(r.Context(), w, orbitDownloadSoftwareInstallerResponse{payload: payload}))
			})))
		srv := httptest.NewUnstartedServer(handler)
		srv.Config.WriteTimeout = 200 * time.Millisecond
		srv.Start()
		t.Cleanup(srv.Close)

		resp, err := srv.Client().Get(srv.URL)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, strings.Repeat("x", chunks), string(body))
	})

	t.Run("error response keeps the server write timeout", func(t *testing.T) {
		rec := &writeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		resp := orbitDownloadSoftwareInstallerResponse{Err: fleet.NewPermissionError("invalid token")}
		require.NoError(t, encodeResponse(t.Context(), rec, resp))
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.False(t, rec.writeDeadlineSet)
	})
}
