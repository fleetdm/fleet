package googleworkspace

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDirectoryListsByCustomer checks what users.list and groups.list are asked for: the domain alone, stock, or with a customer ID only the customer, every domain of the Workspace, on every page.
func TestDirectoryListsByCustomer(t *testing.T) {
	cases := []struct {
		name, domain, customerID string
		want                     url.Values
	}{
		{"domain only", "example.com", "", url.Values{"domain": {"example.com"}}},
		{"customer ID only", "", "C0123abcd", url.Values{"customer": {"C0123abcd"}}},
		{"domain and customer ID", "example.com", "C0123abcd", url.Values{"customer": {"C0123abcd"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			queries := map[string][]url.Values{}
			// Each listing has two pages, so the scope must be on the follow-up request too.
			page := func(w http.ResponseWriter, r *http.Request, resource, key string) {
				q := r.URL.Query()
				mu.Lock()
				queries[resource] = append(queries[resource], url.Values{"domain": q["domain"], "customer": q["customer"]})
				mu.Unlock()
				n, _ := strconv.Atoi(q.Get("pageToken"))
				// A user in a secondary domain, which only a listing by customer returns from Google.
				item := map[string]any{"id": fmt.Sprintf("%s%d", key, n), "primaryEmail": fmt.Sprintf("u%d@contractors.example.com", n)}
				if key == "groups" {
					item = map[string]any{"id": fmt.Sprintf("g%d", n), "name": "G"}
				}
				body := map[string]any{key: []map[string]any{item}}
				if n == 0 {
					body["nextPageToken"] = "1"
				}
				_ = json.NewEncoder(w).Encode(body)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "x", "token_type": "Bearer", "expires_in": 3600})
			})
			mux.HandleFunc("GET /admin/directory/v1/users", func(w http.ResponseWriter, r *http.Request) { page(w, r, "users", "users") })
			mux.HandleFunc("GET /admin/directory/v1/groups", func(w http.ResponseWriter, r *http.Request) { page(w, r, "groups", "groups") })
			mux.HandleFunc("GET /admin/directory/v1/groups/{k}/members", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"members": []map[string]any{{"id": "users0", "type": "USER"}}})
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			t.Setenv(endpointOverrideEnv, srv.URL)

			dir, err := NewDirectory(t.Context(), &fleet.GoogleWorkspaceIntegration{
				Domain:                c.domain,
				CustomerID:            c.customerID,
				ImpersonatedUserEmail: "admin@example.com",
				ApiKey: fleet.GoogleCalendarApiKey{Values: map[string]string{
					fleet.GoogleCalendarEmail:      "sa@example.com",
					fleet.GoogleCalendarPrivateKey: string(testServiceAccountKey(t)),
					tokenURIKey:                    srv.URL + "/token",
				}},
			}, slog.New(slog.DiscardHandler), Limits{})
			require.NoError(t, err)

			users, err := dir.ListUsers(t.Context())
			require.NoError(t, err)
			assert.Len(t, users, 2)
			groups, err := dir.ListGroups(t.Context())
			require.NoError(t, err)
			assert.Len(t, groups, 2)

			want := c.want
			for _, k := range []string{"domain", "customer"} {
				if _, ok := want[k]; !ok {
					want[k] = nil
				}
			}
			assert.Equal(t, []url.Values{want, want}, queries["users"])
			assert.Equal(t, []url.Values{want, want}, queries["groups"])
		})
	}
}
