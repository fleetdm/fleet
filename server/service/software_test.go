package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestService_ListSoftware(t *testing.T) {
	ds := new(mock.Store)

	var calledWithTeamID *uint
	var calledWithOpt fleet.SoftwareListOptions
	ds.ListSoftwareFunc = func(ctx context.Context, opt fleet.SoftwareListOptions) ([]fleet.Software, *fleet.PaginationMetadata, error) {
		calledWithTeamID = opt.TeamID
		calledWithOpt = opt
		return []fleet.Software{}, &fleet.PaginationMetadata{}, nil
	}

	user := &fleet.User{
		ID:         3,
		Email:      "foo@bar.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	}

	svc, ctx := newTestService(t, ds, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})

	_, _, err := svc.ListSoftware(ctx, fleet.SoftwareListOptions{TeamID: ptr.Uint(42), ListOptions: fleet.ListOptions{PerPage: 77, Page: 4}})
	require.NoError(t, err)

	assert.True(t, ds.ListSoftwareFuncInvoked)
	assert.Equal(t, ptr.Uint(42), calledWithTeamID)
	// sort order defaults to hosts_count descending, automatically, if not explicitly provided
	assert.Equal(t, fleet.ListOptions{PerPage: 77, Page: 4, OrderKey: "hosts_count", OrderDirection: fleet.OrderDescending}, calledWithOpt.ListOptions)
	assert.True(t, calledWithOpt.WithHostCounts)

	// call again, this time with an explicit sort
	ds.ListSoftwareFuncInvoked = false
	_, _, err = svc.ListSoftware(ctx, fleet.SoftwareListOptions{TeamID: nil, ListOptions: fleet.ListOptions{PerPage: 11, Page: 2, OrderKey: "id", OrderDirection: fleet.OrderAscending}})
	require.NoError(t, err)

	assert.True(t, ds.ListSoftwareFuncInvoked)
	assert.Nil(t, calledWithTeamID)
	assert.Equal(t, fleet.ListOptions{PerPage: 11, Page: 2, OrderKey: "id", OrderDirection: fleet.OrderAscending}, calledWithOpt.ListOptions)
	assert.True(t, calledWithOpt.WithHostCounts)
}

func TestServiceSoftwareInventoryAuth(t *testing.T) {
	ds := new(mock.Store)

	ds.ListSoftwareFunc = func(ctx context.Context, opt fleet.SoftwareListOptions) ([]fleet.Software, *fleet.PaginationMetadata, error) {
		return []fleet.Software{}, &fleet.PaginationMetadata{}, nil
	}
	ds.CountSoftwareFunc = func(ctx context.Context, opt fleet.SoftwareListOptions) (int, error) {
		return 0, nil
	}
	ds.SoftwareByIDFunc = func(ctx context.Context, id uint, teamID *uint, includeCVEScores bool, tmFilter *fleet.TeamFilter) (*fleet.Software, error) {
		return &fleet.Software{}, nil
	}
	ds.TeamExistsFunc = func(ctx context.Context, teamID uint) (bool, error) { return true, nil }
	svc, ctx := newTestService(t, ds, nil, nil)

	for _, tc := range []struct {
		name                 string
		user                 *fleet.User
		shouldFailGlobalRead bool
		shouldFailTeamRead   bool
		shouldFailGetByID    bool
	}{
		{
			name: "global-admin",
			user: &fleet.User{
				ID:         1,
				GlobalRole: ptr.String(fleet.RoleAdmin),
			},
			shouldFailGlobalRead: false,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    false,
		},
		{
			name: "global-maintainer",
			user: &fleet.User{
				ID:         1,
				GlobalRole: ptr.String(fleet.RoleMaintainer),
			},
			shouldFailGlobalRead: false,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    false,
		},
		{
			name: "global-observer",
			user: &fleet.User{
				ID:         1,
				GlobalRole: ptr.String(fleet.RoleObserver),
			},
			shouldFailGlobalRead: false,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    false,
		},
		{
			name: "team-admin-belongs-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 1},
					Role: fleet.RoleAdmin,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    false,
		},
		{
			name: "team-maintainer-belongs-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 1},
					Role: fleet.RoleMaintainer,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    false,
		},
		{
			name: "team-observer-belongs-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 1},
					Role: fleet.RoleObserver,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    false,
		},
		{
			name: "team-admin-does-not-belong-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 2},
					Role: fleet.RoleAdmin,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   true,
			shouldFailGetByID:    true,
		},
		{
			name: "team-maintainer-does-not-belong-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 2},
					Role: fleet.RoleMaintainer,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   true,
			shouldFailGetByID:    true,
		},
		{
			name: "team-observer-does-not-belong-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 2},
					Role: fleet.RoleObserver,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   true,
			shouldFailGetByID:    true,
		},
		{
			// GitOps can list/count software but cannot fetch a single version
			// because SoftwareByID also requires Host:list permission.
			name: "global-gitops",
			user: &fleet.User{
				ID:         1,
				GlobalRole: ptr.String(fleet.RoleGitOps),
			},
			shouldFailGlobalRead: false,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    true,
		},
		{
			name: "team-gitops-belongs-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 1},
					Role: fleet.RoleGitOps,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   false,
			shouldFailGetByID:    true,
		},
		{
			name: "team-gitops-does-not-belong-to-team",
			user: &fleet.User{
				ID: 1,
				Teams: []fleet.UserTeam{{
					Team: fleet.Team{ID: 2},
					Role: fleet.RoleGitOps,
				}},
			},
			shouldFailGlobalRead: true,
			shouldFailTeamRead:   true,
			shouldFailGetByID:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tc.user})

			// List all software.
			_, _, err := svc.ListSoftware(ctx, fleet.SoftwareListOptions{})
			checkAuthErr(t, tc.shouldFailGlobalRead, err)

			// Count all software.
			_, err = svc.CountSoftware(ctx, fleet.SoftwareListOptions{})
			checkAuthErr(t, tc.shouldFailGlobalRead, err)

			// List software for a team.
			_, _, err = svc.ListSoftware(ctx, fleet.SoftwareListOptions{
				TeamID: ptr.Uint(1),
			})
			checkAuthErr(t, tc.shouldFailTeamRead, err)

			// Count software for a team.
			_, err = svc.CountSoftware(ctx, fleet.SoftwareListOptions{
				TeamID: ptr.Uint(1),
			})
			checkAuthErr(t, tc.shouldFailTeamRead, err)

			_, err = svc.SoftwareByID(ctx, 1, ptr.Uint(1), false)
			checkAuthErr(t, tc.shouldFailGetByID, err)
		})
	}
}

func TestStreamSoftwareVersionsResponse(t *testing.T) {
	updatedAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	lastOpened := time.Date(2026, 9, 30, 8, 0, 0, 0, time.UTC)
	software := []fleet.Software{
		{
			ID: 1, Name: "Google Chrome", Version: "120.0", Source: "apps", LastOpenedAt: &lastOpened,
			Vulnerabilities: fleet.Vulnerabilities{
				{
					CVE:               "CVE-2026-0001",
					DetailsLink:       "https://nvd.nist.gov/vuln/detail/CVE-2026-0001",
					CVSSScore:         new(new(7.5)),
					Description:       new(new("a \"quoted\" description")),
					ResolvedInVersion: new(new("121.0")),
				},
				{CVE: "CVE-2026-0002", DetailsLink: "https://nvd.nist.gov/vuln/detail/CVE-2026-0002"},
			},
		},
		// MarshalJSON fills browser from extension_for, so it must still be used.
		{ID: 2, Name: "ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "edge", ExtensionID: "abc"},
	}

	for _, tc := range []struct {
		name string
		resp listSoftwareVersionsResponse
	}{
		{"software with CVEs", listSoftwareVersionsResponse{
			Count: 12345, CountsUpdatedAt: &updatedAt, Software: software,
			Meta: &fleet.PaginationMetadata{HasNextResults: true},
		}},
		{"no software", listSoftwareVersionsResponse{Meta: &fleet.PaginationMetadata{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := json.Marshal(tc.resp)
			require.NoError(t, err)

			rr := httptest.NewRecorder()
			streamSoftwareVersionsResponse{listSoftwareVersionsResponse: tc.resp}.HijackRender(t.Context(), rr)

			require.Equal(t, http.StatusOK, rr.Code)
			require.Equal(t, "application/json", rr.Header().Get("Content-Type"))
			require.JSONEq(t, string(want), rr.Body.String())
		})
	}

	t.Run("stops writing once the client is gone", func(t *testing.T) {
		many := make([]fleet.Software, 1000)
		for i := range many {
			many[i] = software[0]
		}
		w := &failingResponseWriter{header: http.Header{}}
		streamSoftwareVersionsResponse{Count: len(many), Software: many}.HijackRender(t.Context(), w)
		require.Equal(t, 1, w.writes)
	})
}

// failingResponseWriter fails every write, like a connection the client has closed.
type failingResponseWriter struct {
	header http.Header
	writes int
}

func (w *failingResponseWriter) Header() http.Header { return w.header }
func (w *failingResponseWriter) WriteHeader(int)     {}
func (w *failingResponseWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, errors.New("connection closed")
}

func TestGetSoftwareResponseJSON(t *testing.T) {
	t.Run("includes software_title_id and preserves custom Software marshaling", func(t *testing.T) {
		resp := getSoftwareResponse{
			Software: &fleet.Software{
				ID:          10,
				TitleID:     new(uint(42)),
				Name:        "air",
				Version:     "v1.48.0",
				Source:      "go_binaries",
				ExtensionID: "github.com/air-verse/air",
			},
		}

		data, err := json.Marshal(resp)
		require.NoError(t, err)

		var raw struct {
			Software map[string]json.RawMessage `json:"software"`
		}
		require.NoError(t, json.Unmarshal(data, &raw))
		require.Equal(t, "42", string(raw.Software["software_title_id"]))
		require.NotContains(t, raw.Software, "extension_id")

		var decoded getSoftwareResponse
		require.NoError(t, json.Unmarshal(data, &decoded))
		require.NotNil(t, decoded.Software)
		require.Equal(t, new(uint(42)), decoded.Software.TitleID)
	})

	t.Run("omits software_title_id when nil", func(t *testing.T) {
		resp := getSoftwareResponse{
			Software: &fleet.Software{
				ID:   10,
				Name: "Firefox.app",
			},
		}

		data, err := json.Marshal(resp)
		require.NoError(t, err)

		var raw struct {
			Software map[string]any `json:"software"`
		}
		require.NoError(t, json.Unmarshal(data, &raw))
		require.NotContains(t, raw.Software, "software_title_id")
	})

	t.Run("does not expose software_title_id on listSoftwareVersionsResponse", func(t *testing.T) {
		resp := listSoftwareVersionsResponse{
			Count: 1,
			Software: []fleet.Software{
				{ID: 10, TitleID: new(uint(42)), Name: "Firefox.app"},
			},
		}

		data, err := json.Marshal(resp)
		require.NoError(t, err)

		var raw struct {
			Software []map[string]any `json:"software"`
		}
		require.NoError(t, json.Unmarshal(data, &raw))
		require.Len(t, raw.Software, 1)
		require.NotContains(t, raw.Software[0], "software_title_id")
	})

	t.Run("returns error on invalid JSON or invalid software_title_id", func(t *testing.T) {
		var decoded getSoftwareResponse
		require.Error(t, json.Unmarshal([]byte(`{"software":"not-an-object"}`), &decoded))
		require.Error(t, json.Unmarshal([]byte(`{"software":{"id":1,"software_title_id":"not-a-number"}}`), &decoded))
	})
}
