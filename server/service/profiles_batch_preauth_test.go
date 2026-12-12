package service

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/service/middleware/auth"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var profilesBatchPreAuthRoutes = []uploadPreAuthRoute{
	{"POST", "/mdm/profiles/batch", "/api/latest/fleet/mdm/profiles/batch", "/api/v1/fleet/mdm/profiles/batch"},
	{"POST", "/configuration_profiles/batch", "/api/v1/fleet/configuration_profiles/batch", "/api/v1/fleet/configuration_profiles/batch"},
}

type profilesBatchRecorder struct {
	*httptest.ResponseRecorder
	readDeadlines, writeDeadlines []time.Time
}

func (w *profilesBatchRecorder) SetReadDeadline(deadline time.Time) error {
	w.readDeadlines = append(w.readDeadlines, deadline)
	return nil
}

func (w *profilesBatchRecorder) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadlines = append(w.writeDeadlines, deadline)
	return nil
}

type profilesBatchResult struct {
	w         *profilesBatchRecorder
	bytesRead int
	ran       bool
}

// serveProfilesBatchPreAuth serves one request through mw; next blocks on release when it is non-nil.
func serveProfilesBatchPreAuth(t *testing.T, mw func(http.Handler) http.Handler, route uploadPreAuthRoute, bearer string,
	header http.Header, release <-chan struct{},
) profilesBatchResult {
	t.Helper()
	body := &uploadPreAuthBody{Reader: strings.NewReader(strings.Repeat("x", 8192))}
	var res profilesBatchResult
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res.ran = true
		buf := make([]byte, 8192)
		for {
			if _, err := r.Body.Read(buf); err != nil {
				break
			}
		}
		if release != nil {
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	})
	router := endpointer.NewRouter()
	router.Handle(endpointer.Route{
		Methods:  []string{route.method},
		Path:     "/api/_version_/fleet" + route.template,
		Versions: []string{"v1", "2022-04", "latest"},
	}, mw(next))
	req := httptest.NewRequest(route.method, route.path, body)
	maps.Copy(req.Header, header)
	req.Header.Set("Authorization", "Bearer "+strings.ReplaceAll(bearer, " ", "_"))
	res.w = &profilesBatchRecorder{ResponseRecorder: httptest.NewRecorder()}
	router.ServeHTTP(res.w, req)
	res.bytesRead = body.bytesRead
	return res
}

func newProfilesBatchPreAuth(svc fleet.Service, slots int, slotWait time.Duration) func(http.Handler) http.Handler {
	return profilesBatchPreAuth(svc, slog.New(slog.DiscardHandler), make(chan struct{}, slots), slotWait)
}

func TestProfilesBatchPreAuthRoles(t *testing.T) {
	for _, route := range profilesBatchPreAuthRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			cases := []struct {
				name            string
				user            *fleet.User
				status          int
				message, reason string
			}{
				{"global observer", test.UserObserver, http.StatusForbidden, "forbidden", ""},
				{"global observer_plus", test.UserObserverPlus, http.StatusForbidden, "forbidden", ""},
				{"global technician", test.UserTechnician, http.StatusForbidden, "forbidden", ""},
				{"no roles", test.UserNoRoles, http.StatusForbidden, "forbidden", ""},
				{"team1 observer", test.UserTeamObserverTeam1, http.StatusForbidden, "forbidden", ""},
				{"team1 technician", test.UserTeamTechnicianTeam1, http.StatusForbidden, "forbidden", ""},
				{"forced-reset global admin", &fleet.User{GlobalRole: new(fleet.RoleAdmin), AdminForcedPasswordReset: true}, http.StatusUnauthorized, "password reset required", ""},
				{"restricted API-only global gitops", &fleet.User{GlobalRole: new(fleet.RoleGitOps), APIOnly: true,
					APIEndpoints: []fleet.APIEndpointRef{{Method: "GET", Path: "/api/v1/fleet/hosts"}}}, http.StatusForbidden, "Forbidden", auth.EndpointRestrictionDeniedMessage},
				{"global admin", test.UserAdmin, http.StatusNoContent, "", ""},
				{"global gitops", test.UserGitOps, http.StatusNoContent, "", ""},
				{"team1 maintainer", test.UserTeamMaintainerTeam1, http.StatusNoContent, "", ""},
				{"team1 observer and team2 admin", test.UserTeamObserverTeam1TeamAdminTeam2, http.StatusNoContent, "", ""},
				{"route API-only global gitops", &fleet.User{GlobalRole: new(fleet.RoleGitOps), APIOnly: true,
					APIEndpoints: []fleet.APIEndpointRef{{Method: route.method, Path: route.endpointPath}}}, http.StatusNoContent, "", ""},
			}
			users := make(map[string]*fleet.User, len(cases))
			for i, tc := range cases {
				u := *tc.user
				u.ID = uint(i + 1)
				users[tc.name] = &u
			}
			mw := newProfilesBatchPreAuth(newUploadPreAuthTestService(t, users), 1, time.Second)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					res := serveProfilesBatchPreAuth(t, mw, route, tc.name, nil, nil)
					assert.Equal(t, tc.status, res.w.Code)
					allowed := tc.status == http.StatusNoContent
					assert.Equal(t, allowed, res.ran)
					if allowed {
						assert.Equal(t, 8192, res.bytesRead)
						require.Len(t, res.w.readDeadlines, 1)
						require.Len(t, res.w.writeDeadlines, 1)
						assert.WithinDuration(t, time.Now().Add(profilesBatchDeadline), res.w.readDeadlines[0], time.Minute)
						assert.Equal(t, res.w.readDeadlines[0], res.w.writeDeadlines[0])
						return
					}
					assert.Zero(t, res.bytesRead)
					assert.Empty(t, res.w.readDeadlines)
					assert.Empty(t, res.w.writeDeadlines)
					var jsonErr endpointer.JsonError
					if assert.NoError(t, json.Unmarshal(res.w.Body.Bytes(), &jsonErr)) {
						assert.Equal(t, tc.message, jsonErr.Message)
						if tc.reason != "" {
							assert.Contains(t, res.w.Body.String(), tc.reason)
						}
					}
				})
			}
		})
	}
}

func TestProfilesBatchPreAuthUnauthenticated(t *testing.T) {
	mw := newProfilesBatchPreAuth(newUploadPreAuthTestService(t, nil), 1, time.Second)
	for _, route := range profilesBatchPreAuthRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			for name, bearer := range map[string]string{"no token": "", "unknown token": "nope"} {
				t.Run(name, func(t *testing.T) {
					// The report's payload is gzipped; it must be rejected before the gzip reader is set up too.
					res := serveProfilesBatchPreAuth(t, mw, route, bearer, http.Header{"Content-Encoding": {"gzip"}}, nil)
					assert.Equal(t, http.StatusUnauthorized, res.w.Code)
					assert.False(t, res.ran)
					assert.Zero(t, res.bytesRead)
					assert.Empty(t, res.w.readDeadlines)
				})
			}
		})
	}
}

func TestProfilesBatchPreAuthConcurrencyCap(t *testing.T) {
	users := map[string]*fleet.User{"gitops": {ID: 1, GlobalRole: new(fleet.RoleGitOps)}}
	svc := newUploadPreAuthTestService(t, users)
	route := profilesBatchPreAuthRoutes[0]

	t.Run("rejects with 429 once the wait runs out, without reading the body", func(t *testing.T) {
		slots := make(chan struct{}, 1)
		mw := profilesBatchPreAuth(svc, slog.New(slog.DiscardHandler), slots, 50*time.Millisecond)
		release := make(chan struct{})
		first := make(chan profilesBatchResult)
		go func() { first <- serveProfilesBatchPreAuth(t, mw, route, "gitops", nil, release) }()
		require.Eventually(t, func() bool { return len(slots) == 1 }, 5*time.Second, 10*time.Millisecond)

		res := serveProfilesBatchPreAuth(t, mw, route, "gitops", nil, nil)
		assert.Equal(t, http.StatusTooManyRequests, res.w.Code)
		assert.Equal(t, "30", res.w.Header().Get("Retry-After"))
		assert.False(t, res.ran)
		assert.Zero(t, res.bytesRead)
		assert.Empty(t, res.w.readDeadlines)
		assert.Contains(t, res.w.Body.String(), "Too many configuration profile batch requests")

		close(release)
		assert.Equal(t, http.StatusNoContent, (<-first).w.Code)

		// The slot is released once the first request finishes.
		res = serveProfilesBatchPreAuth(t, mw, route, "gitops", nil, nil)
		assert.Equal(t, http.StatusNoContent, res.w.Code)
	})

	t.Run("a waiting request proceeds when a slot frees", func(t *testing.T) {
		slots := make(chan struct{}, 1)
		mw := profilesBatchPreAuth(svc, slog.New(slog.DiscardHandler), slots, 5*time.Second)
		release := make(chan struct{})
		first := make(chan profilesBatchResult)
		go func() { first <- serveProfilesBatchPreAuth(t, mw, route, "gitops", nil, release) }()
		require.Eventually(t, func() bool { return len(slots) == 1 }, 5*time.Second, 10*time.Millisecond)
		second := make(chan profilesBatchResult)
		go func() { second <- serveProfilesBatchPreAuth(t, mw, route, "gitops", nil, nil) }()
		select {
		case <-second:
			t.Fatal("second request ran while the first held the only slot")
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		assert.Equal(t, http.StatusNoContent, (<-first).w.Code)
		res := <-second
		assert.Equal(t, http.StatusNoContent, res.w.Code)
		assert.Equal(t, 8192, res.bytesRead)
	})

	t.Run("rejected requests don't take a slot", func(t *testing.T) {
		users := map[string]*fleet.User{"gitops": {ID: 1, GlobalRole: new(fleet.RoleGitOps)}, "observer": {ID: 2, GlobalRole: new(fleet.RoleObserver)}}
		mw := newProfilesBatchPreAuth(newUploadPreAuthTestService(t, users), 1, 10*time.Millisecond)
		for range 3 {
			assert.Equal(t, http.StatusForbidden, serveProfilesBatchPreAuth(t, mw, route, "observer", nil, nil).w.Code)
			assert.Equal(t, http.StatusUnauthorized, serveProfilesBatchPreAuth(t, mw, route, "", nil, nil).w.Code)
		}
		assert.Equal(t, http.StatusNoContent, serveProfilesBatchPreAuth(t, mw, route, "gitops", nil, nil).w.Code)
	})
}

func TestProfilesBatchPreAuthMatchesAuthz(t *testing.T) {
	roles := []string{fleet.RoleAdmin, fleet.RoleMaintainer, fleet.RoleGitOps, fleet.RoleTechnician, fleet.RoleObserver, fleet.RoleObserverPlus}
	users := map[string]*fleet.User{"no roles": {}}
	for _, role := range roles {
		users["global "+role] = &fleet.User{GlobalRole: new(role)}
		users["team1 "+role] = &fleet.User{Teams: []fleet.UserTeam{{ID: 1, Role: role}}}
	}
	users["team1 observer and team2 admin"] = test.UserTeamObserverTeam1TeamAdminTeam2
	users["team1 maintainer and team2 observer"] = &fleet.User{Teams: []fleet.UserTeam{
		{ID: 1, Role: fleet.RoleMaintainer},
		{ID: 2, Role: fleet.RoleObserver},
	}}
	i := uint(1)
	for name, user := range users {
		u := *user
		u.ID = i
		i++
		users[name] = &u
	}
	mw := newProfilesBatchPreAuth(newUploadPreAuthTestService(t, users), 1, time.Second)
	authorizer := authz.Must()
	for name, user := range users {
		t.Run(name, func(t *testing.T) {
			ctx := viewer.NewContext(t.Context(), viewer.Viewer{User: user})
			want := false
			for _, teamID := range []*uint{nil, new(uint(1)), new(uint(2))} {
				if authorizer.Authorize(ctx, &fleet.MDMConfigProfileAuthz{TeamID: teamID}, fleet.ActionWrite) == nil {
					want = true
				}
			}
			for _, route := range profilesBatchPreAuthRoutes {
				assert.Equal(t, want, serveProfilesBatchPreAuth(t, mw, route, name, nil, nil).ran, route.path)
			}
		})
	}
}
