package fleetmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mark3labs/mcp-go/mcp"
)

func newTestClient(serverURL string) *FleetClient {
	return &FleetClient{
		baseURL:      serverURL,
		apiKey:       "test",
		httpClient:   http.DefaultClient,
		campaignWait: 5 * time.Second,
		logger:       slog.New(slog.DiscardHandler),
	}
}

func TestEndpointMatchesHostname(t *testing.T) {
	cases := []struct {
		name string
		ep   Endpoint
		in   string
		want bool
	}{
		{
			name: "matches Name exactly",
			ep:   Endpoint{Name: "alpha.local"},
			in:   "alpha.local",
			want: true,
		},
		{
			name: "matches ComputerName case-insensitively",
			ep:   Endpoint{ComputerName: "MyMac"},
			in:   "mymac",
			want: true,
		},
		{
			name: "matches DisplayName",
			ep:   Endpoint{DisplayName: "USS Protostar"},
			in:   "USS Protostar",
			want: true,
		},
		{
			name: "no match — substring on serial only",
			ep:   Endpoint{Name: "host123.local", HardwareSerial: "trex-serial"},
			in:   "trex",
			want: false,
		},
		{
			name: "no match — substring on IP only",
			ep:   Endpoint{Name: "host.local", PrimaryIP: "192.168.1.42"},
			in:   "192.168",
			want: false,
		},
		{
			name: "different hostname does not match",
			ep:   Endpoint{Name: "alpha.local", ComputerName: "alpha", DisplayName: "Alpha"},
			in:   "beta.local",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := endpointMatchesHostname(tc.ep, tc.in); got != tc.want {
				t.Errorf("endpointMatchesHostname(%+v, %q) = %v, want %v", tc.ep, tc.in, got, tc.want)
			}
		})
	}
}

func TestFetchHostsFromPathBounded_PaginatesUntilShortPage(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		page := r.URL.Query().Get("page")
		var n int
		switch page {
		case "0":
			n = 500
		case "1":
			n = 200
		default:
			t.Errorf("unexpected page %q", page)
			http.Error(w, "unexpected page", http.StatusBadRequest)
			return
		}
		hosts := make([]Endpoint, n)
		for i := range hosts {
			hosts[i] = Endpoint{ID: uint(i + 1)}
		}
		_ = json.NewEncoder(w).Encode(struct {
			Hosts []Endpoint `json:"hosts"`
		}{Hosts: hosts})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	out, truncated, err := fc.fetchHostsFromPathBounded(context.Background(), "/api/v1/fleet/hosts", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truncated {
		t.Errorf("expected truncated=false")
	}
	if got, want := len(out), 700; got != want {
		t.Errorf("len(out) = %d, want %d", got, want)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("expected 2 page calls, got %d", got)
	}
}

func TestFetchHostsFromPathBounded_HardCapTruncates(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		hosts := make([]Endpoint, 500)
		for i := range hosts {
			hosts[i] = Endpoint{ID: uint(n)*1000 + uint(i+1)}
		}
		_ = json.NewEncoder(w).Encode(struct {
			Hosts []Endpoint `json:"hosts"`
		}{Hosts: hosts})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	out, truncated, err := fc.fetchHostsFromPathBounded(context.Background(), "/api/v1/fleet/hosts", 600)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !truncated {
		t.Errorf("expected truncated=true")
	}
	if got, want := len(out), 600; got != want {
		t.Errorf("len(out) = %d, want %d (cap)", got, want)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("expected 2 page calls before cap kicks in, got %d", got)
	}
}

func TestGetVulnerabilityImpact_PropagatesTruncated(t *testing.T) {
	// Lower the cap so a small mock host set trips truncation.
	orig := fetchHostsHardCap
	fetchHostsHardCap = 5
	t.Cleanup(func() { fetchHostsHardCap = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/fleet/hosts":
			// Step 3: return more hosts than the cap (set to 5 above) so the
			// page-truncate branch fires and sets truncated=true.
			hosts := make([]Endpoint, 10)
			for i := range hosts {
				hosts[i] = Endpoint{ID: uint(i + 1)}
			}
			_ = json.NewEncoder(w).Encode(struct {
				Hosts []Endpoint `json:"hosts"`
			}{Hosts: hosts})
		case strings.HasPrefix(r.URL.Path, "/api/v1/fleet/software/titles/"):
			// Step 2: one version per title.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"software_title": map[string]any{
					"versions": []map[string]any{{"id": 99}},
				},
			})
		case r.URL.Path == "/api/v1/fleet/software/titles":
			// Step 1: one title, short page → stop.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"software_titles": []map[string]any{{"id": 1}},
			})
		case r.URL.Path == "/api/v1/fleet/hosts/count":
			_ = json.NewEncoder(w).Encode(map[string]any{"count": 1000})
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	impact, err := fc.GetVulnerabilityImpact(context.Background(), "CVE-2026-12345")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !impact.Truncated {
		t.Errorf("expected Truncated=true to propagate from per-version-id fetch")
	}
	if impact.ImpactedSystems == 0 {
		t.Errorf("expected ImpactedSystems > 0, got %d", impact.ImpactedSystems)
	}
}

func TestBearerAuthMiddleware(t *testing.T) {
	const token = "secret-token"
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	h := bearerAuthMiddleware(token, next)

	cases := []struct {
		name       string
		header     string
		wantStatus int
		wantCalled bool
	}{
		{"missing header", "", http.StatusUnauthorized, false},
		{"wrong scheme", "Basic " + token, http.StatusUnauthorized, false},
		{"wrong token", "Bearer wrong", http.StatusUnauthorized, false},
		{"correct token", "Bearer " + token, http.StatusOK, true},
		{"trailing junk", "Bearer " + token + "x", http.StatusUnauthorized, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			req := httptest.NewRequest("GET", "/", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if called != tc.wantCalled {
				t.Errorf("next called = %v, want %v", called, tc.wantCalled)
			}
		})
	}
}

func TestValidateCVEID(t *testing.T) {
	cases := []struct {
		in      string
		wantErr bool
	}{
		{"CVE-2026-12345", false},
		{"CVE-1999-0001", false},      // 4-digit minimum
		{"  CVE-2026-12345  ", false}, // trims
		{"", true},
		{"   ", true},
		{"cve-2026-12345", true},  // case-sensitive
		{"CVE-26-12345", true},    // year too short
		{"CVE-2026-123", true},    // suffix too short
		{"CVE-2026-12345x", true}, // trailing junk
		{"CVE-2026", true},        // missing suffix
		{"<script>", true},        // injection-shaped junk
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			err := validateCVEID(tc.in)
			if (err != nil) != tc.wantErr {
				t.Errorf("validateCVEID(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			}
		})
	}
}

func TestParsePositiveUintString(t *testing.T) {
	cases := []struct {
		in      string
		wantN   uint
		wantErr bool
	}{
		{"1", 1, false},
		{"42", 42, false},
		{"  42  ", 42, false},
		{"4294967295", 4294967295, false},
		{"4294967296", 0, true},
		{"0", 0, true},
		{"", 0, true},
		{"   ", 0, true},
		{"-1", 0, true},
		{"abc", 0, true},
		{"1.5", 0, true},
		{"1e2", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			n, err := parsePositiveUintString("policy_id", tc.in)
			if (err != nil) != tc.wantErr {
				t.Errorf("err=%v, wantErr=%v", err, tc.wantErr)
			}
			if n != tc.wantN {
				t.Errorf("n=%d, want %d", n, tc.wantN)
			}
		})
	}
}

func TestGetHostsForCVE_PaginatesTitles(t *testing.T) {
	var titlesCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/fleet/software/titles/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"software_title": map[string]any{"versions": []any{}},
			})
		case r.URL.Path == "/api/v1/fleet/software/titles":
			titlesCalls.Add(1)
			page := r.URL.Query().Get("page")
			n, _ := strconv.Atoi(page)
			var count int
			switch n {
			case 0:
				count = 100
			case 1:
				count = 30
			default:
				t.Errorf("unexpected titles page %d", n)
				http.Error(w, "unexpected page", http.StatusBadRequest)
				return
			}
			type title struct {
				ID uint `json:"id"`
			}
			titles := make([]title, count)
			for i := range titles {
				titles[i].ID = uint(n*1000 + i + 1)
			}
			_ = json.NewEncoder(w).Encode(struct {
				SoftwareTitles []title `json:"software_titles"`
			}{SoftwareTitles: titles})
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	hosts, truncated, err := fc.GetHostsForCVE(context.Background(), "CVE-2026-12345", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truncated {
		t.Errorf("expected truncated=false (no per-version-id fan-out hit cap)")
	}
	if len(hosts) != 0 {
		t.Errorf("expected 0 hosts (titles had no versions), got %d", len(hosts))
	}
	if got := titlesCalls.Load(); got != 2 {
		t.Errorf("expected 2 titles pages (100 + 30 short page), got %d", got)
	}
}

// campaignTestServer stands up an httptest server that answers the campaign
// create POST and upgrades the results websocket, then hands the connection to
// drive() (after consuming the auth + select_campaign handshake) so each test
// can script the frames the server sends back.
func campaignTestServer(t *testing.T, campaignID uint, drive func(conn *websocket.Conn)) *httptest.Server {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/fleet/reports/run":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"campaign": map[string]interface{}{"id": campaignID},
			})
		case r.URL.Path == "/api/v1/fleet/results/websocket":
			conn, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("websocket upgrade: %v", err)
				return
			}
			defer conn.Close()
			// Validate the client speaks the handshake protocol the real server
			// enforces: an auth frame carrying a token, then a select_campaign
			// frame naming this campaign.
			var msg map[string]interface{}
			if err := conn.ReadJSON(&msg); err != nil {
				t.Errorf("read auth frame: %v", err)
				return
			}
			if msg["type"] != "auth" {
				t.Errorf("first frame type = %v, want auth", msg["type"])
			}
			if data, _ := msg["data"].(map[string]interface{}); data["token"] == "" || data["token"] == nil {
				t.Errorf("auth frame missing token, got %v", msg["data"])
			}
			if err := conn.ReadJSON(&msg); err != nil {
				t.Errorf("read select_campaign frame: %v", err)
				return
			}
			if msg["type"] != "select_campaign" {
				t.Errorf("second frame type = %v, want select_campaign", msg["type"])
			}
			// JSON numbers decode to float64 in an interface{} map.
			if data, _ := msg["data"].(map[string]interface{}); data["campaign_id"] != float64(campaignID) {
				t.Errorf("select_campaign campaign_id = %v, want %d", data["campaign_id"], campaignID)
			}
			drive(conn)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func writeWSFrame(t *testing.T, conn *websocket.Conn, typ string, data interface{}) {
	if err := conn.WriteJSON(map[string]interface{}{"type": typ, "data": data}); err != nil {
		t.Errorf("server write %s frame: %v", typ, err)
	}
}

// runMultiHostCampaign creates an ad-hoc campaign and streams results over the
// websocket, aggregating each host's rows into one result.
func TestRunMultiHostCampaign_AggregatesResults(t *testing.T) {
	srv := campaignTestServer(t, 42, func(conn *websocket.Conn) {
		writeWSFrame(t, conn, "totals", map[string]interface{}{"count": 2, "online": 2})
		writeWSFrame(t, conn, "result", map[string]interface{}{
			"host": map[string]interface{}{"id": 10, "hostname": "h10", "display_name": "Host 10"},
			"rows": []map[string]string{{"answer": "42"}},
		})
		writeWSFrame(t, conn, "result", map[string]interface{}{
			"host": map[string]interface{}{"id": 20, "hostname": "h20", "display_name": "Host 20"},
			"rows": []map[string]string{{"answer": "43"}},
		})
		writeWSFrame(t, conn, "status", map[string]interface{}{"expected_results": 2, "actual_results": 2, "status": "finished"})
	})
	defer srv.Close()

	fc := newTestClient(srv.URL)
	nameByID := map[uint]Endpoint{10: {ID: 10, Name: "host-10"}, 20: {ID: 20, Name: "host-20"}}
	res, err := fc.runMultiHostCampaign(t.Context(), []uint{10, 20}, "SELECT 1;", nameByID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.TargetedHostCount != 2 {
		t.Errorf("TargetedHostCount = %d, want 2 (from totals)", res.TargetedHostCount)
	}
	if res.RespondedHostCount != 2 {
		t.Errorf("RespondedHostCount = %d, want 2 (from status.actual_results)", res.RespondedHostCount)
	}
	if len(res.Results) != 2 {
		t.Fatalf("len(Results) = %d, want 2", len(res.Results))
	}
	// The locally-resolved host name wins over the server-reported one.
	for _, row := range res.Results {
		if row["host_id"] == uint(10) && row["host_name"] != "host-10" {
			t.Errorf("host 10 name = %v, want host-10", row["host_name"])
		}
	}
}

// Offline hosts never report, so the stream stops once every online host has
// responded rather than waiting out the deadline.
func TestRunMultiHostCampaign_StopsWhenOnlineHostsRespond(t *testing.T) {
	srv := campaignTestServer(t, 7, func(conn *websocket.Conn) {
		// 3 targeted, only 2 online; host 30 is offline and silent.
		writeWSFrame(t, conn, "totals", map[string]interface{}{"count": 3, "online": 2})
		writeWSFrame(t, conn, "result", map[string]interface{}{
			"host": map[string]interface{}{"id": 10}, "rows": []map[string]string{{"k": "v"}},
		})
		writeWSFrame(t, conn, "result", map[string]interface{}{
			"host": map[string]interface{}{"id": 20}, "rows": []map[string]string{{"k": "v"}},
		})
		writeWSFrame(t, conn, "status", map[string]interface{}{"expected_results": 2, "actual_results": 2, "status": "finished"})
	})
	defer srv.Close()

	fc := newTestClient(srv.URL)
	nameByID := map[uint]Endpoint{10: {ID: 10}, 20: {ID: 20}, 30: {ID: 30}}
	start := time.Now()
	res, err := fc.runMultiHostCampaign(t.Context(), []uint{10, 20, 30}, "SELECT 1;", nameByID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("expected prompt return once online hosts responded, took %s", elapsed)
	}
	if res.TargetedHostCount != 3 {
		t.Errorf("TargetedHostCount = %d, want 3", res.TargetedHostCount)
	}
	if res.RespondedHostCount != 2 {
		t.Errorf("RespondedHostCount = %d, want 2", res.RespondedHostCount)
	}
	if len(res.Results) != 2 {
		t.Errorf("len(Results) = %d, want 2 (offline host produced no row)", len(res.Results))
	}
}

// A per-host osquery error in a result frame surfaces as an error on that host's
// row without failing the whole query.
func TestRunMultiHostCampaign_HostErrorRow(t *testing.T) {
	srv := campaignTestServer(t, 1, func(conn *websocket.Conn) {
		writeWSFrame(t, conn, "totals", map[string]interface{}{"count": 1, "online": 1})
		writeWSFrame(t, conn, "result", map[string]interface{}{
			"host":  map[string]interface{}{"id": 10},
			"rows":  []map[string]string{},
			"error": "no such table: bogus",
		})
		writeWSFrame(t, conn, "status", map[string]interface{}{"expected_results": 1, "actual_results": 1, "status": "finished"})
	})
	defer srv.Close()

	fc := newTestClient(srv.URL)
	res, err := fc.runMultiHostCampaign(t.Context(), []uint{10}, "SELECT * FROM bogus;", map[uint]Endpoint{10: {ID: 10}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Results) != 1 {
		t.Fatalf("len(Results) = %d, want 1", len(res.Results))
	}
	if res.Results[0]["error"] != "no such table: bogus" {
		t.Errorf("expected host error row, got %+v", res.Results[0])
	}
}

// A failed campaign creation surfaces as an error (no websocket is opened).
func TestRunMultiHostCampaign_CreateFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/fleet/results/websocket" {
			t.Errorf("websocket must not be dialed when campaign creation fails")
		}
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	_, err := fc.runMultiHostCampaign(t.Context(), []uint{10, 20}, "SELECT 1;", map[uint]Endpoint{})
	if err == nil {
		t.Fatal("expected error on failed campaign creation, got nil")
	}
}

// An "error" frame from the server (campaign not found, unauthorized, pubsub
// failure) must surface as an error, not a silent empty result.
func TestRunMultiHostCampaign_ServerErrorFrame(t *testing.T) {
	srv := campaignTestServer(t, 99, func(conn *websocket.Conn) {
		writeWSFrame(t, conn, "error", "cannot find campaign for ID 99")
	})
	defer srv.Close()

	fc := newTestClient(srv.URL)
	_, err := fc.runMultiHostCampaign(t.Context(), []uint{10, 20}, "SELECT 1;", map[uint]Endpoint{})
	if err == nil {
		t.Fatal("expected error from server error frame, got nil")
	}
	if !strings.Contains(err.Error(), "cannot find campaign") {
		t.Errorf("error %q should include the server's message", err)
	}
}

// A mid-stream read failure (connection dropped before a terminal status) must
// surface as an error rather than masquerading as an empty successful result.
func TestRunMultiHostCampaign_StreamReadError(t *testing.T) {
	srv := campaignTestServer(t, 5, func(conn *websocket.Conn) {
		// Two hosts online but only one responds, then the connection drops
		// abruptly (no "finished" status, no clean close handshake).
		writeWSFrame(t, conn, "totals", map[string]interface{}{"count": 2, "online": 2})
		writeWSFrame(t, conn, "result", map[string]interface{}{
			"host": map[string]interface{}{"id": 10}, "rows": []map[string]string{{"k": "v"}},
		})
		conn.Close()
	})
	defer srv.Close()

	fc := newTestClient(srv.URL)
	_, err := fc.runMultiHostCampaign(t.Context(), []uint{10, 20}, "SELECT 1;", map[uint]Endpoint{10: {ID: 10}, 20: {ID: 20}})
	if err == nil {
		t.Fatal("expected error on abrupt stream drop, got nil")
	}
}

func TestCampaignWebsocketURL(t *testing.T) {
	cases := []struct {
		base string
		want string
	}{
		{"http://localhost:8080", "ws://localhost:8080/api/v1/fleet/results/websocket"},
		{"https://fleet.example.com", "wss://fleet.example.com/api/v1/fleet/results/websocket"},
		{"https://fleet.example.com/", "wss://fleet.example.com/api/v1/fleet/results/websocket"},
	}
	for _, tc := range cases {
		fc := newTestClient(tc.base)
		got, err := fc.campaignWebsocketURL()
		if err != nil {
			t.Errorf("campaignWebsocketURL(%q) error: %v", tc.base, err)
			continue
		}
		if got != tc.want {
			t.Errorf("campaignWebsocketURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestListSoftwareTitles_PaginatesUntilShortPage(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/fleet/software/titles" {
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var titles []SoftwareTitle
		switch page {
		case 0:
			titles = make([]SoftwareTitle, 100)
			for i := range titles {
				titles[i] = SoftwareTitle{ID: uint(i + 1), Name: fmt.Sprintf("pkg%d", i), Source: "apps"}
			}
		case 1:
			titles = make([]SoftwareTitle, 25)
			for i := range titles {
				titles[i] = SoftwareTitle{ID: uint(100 + i + 1), Name: fmt.Sprintf("pkg%d", 100+i), Source: "apps"}
			}
		default:
			t.Errorf("unexpected page %d", page)
			http.Error(w, "unexpected page", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(struct {
			SoftwareTitles []SoftwareTitle `json:"software_titles"`
		}{SoftwareTitles: titles})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	// perPage 0 means "no client-side cap" — paginate until the short page.
	out, truncated, err := fc.ListSoftwareTitles(context.Background(), "", "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truncated {
		t.Errorf("expected truncated=false")
	}
	if got, want := len(out), 125; got != want {
		t.Errorf("len(out) = %d, want %d", got, want)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("expected 2 page calls, got %d", got)
	}
}

func TestListSoftwareTitles_PassesSourceToServer(t *testing.T) {
	var gotSources []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/fleet/software/titles" {
			http.NotFound(w, r)
			return
		}
		source := r.URL.Query().Get("source")
		gotSources = append(gotSources, source)
		titles := []SoftwareTitle{
			{ID: 1, Name: "left-pad", Source: "npm_packages"},
			{ID: 2, Name: "lodash", Source: "npm_packages"},
		}
		if source == "" {
			titles = append(titles, SoftwareTitle{ID: 3, Name: "Slack.app", Source: "apps"})
		}
		_ = json.NewEncoder(w).Encode(struct {
			SoftwareTitles []SoftwareTitle `json:"software_titles"`
		}{SoftwareTitles: titles})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	for _, source := range []string{"npm_packages", "NPM_Packages"} {
		gotSources = nil
		out, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", source, "", 0)
		if err != nil {
			t.Fatalf("source %q: unexpected error: %v", source, err)
		}
		if len(gotSources) != 1 || gotSources[0] != "npm_packages" {
			t.Fatalf("source %q: server got source params %q, want [\"npm_packages\"]", source, gotSources)
		}
		if len(out) != 2 {
			t.Fatalf("source %q: len(out) = %d, want 2", source, len(out))
		}
	}

	gotSources = nil
	out, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(gotSources) != 1 || gotSources[0] != "" {
		t.Fatalf("server got source params %q, want none", gotSources)
	}
	if len(out) != 3 {
		t.Fatalf("len(out) = %d, want 3", len(out))
	}
}

func TestListSoftwareTitles_PassesExtensionForToServer(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		_ = json.NewEncoder(w).Encode(struct {
			SoftwareTitles []SoftwareTitle `json:"software_titles"`
		}{})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	// Both args are lowercased so they match case-insensitively, like the per-host filter.
	if _, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "JetBrains_Plugins", " GoLand ", 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Get("source") != "jetbrains_plugins" || got.Get("extension_for") != "goland" {
		t.Fatalf("server got source=%q extension_for=%q, want jetbrains_plugins/goland", got.Get("source"), got.Get("extension_for"))
	}

	if _, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "chrome_extensions", "", 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Has("extension_for") {
		t.Fatalf("server got extension_for=%q, want it omitted", got.Get("extension_for"))
	}
}

func TestListSoftwareTitles_ReturnsFleetValidationReason(t *testing.T) {
	const reason = `"cursor" is a "vscode_extensions" value, but source doesn't include "vscode_extensions".`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": "Validation Failed",
			"errors":  []map[string]string{{"name": "extension_for", "reason": reason}},
		})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	_, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "apps", "cursor", 0)
	if err == nil {
		t.Fatal("expected an error for a 422 response")
	}
	if !strings.Contains(err.Error(), "422") || !strings.Contains(err.Error(), reason) {
		t.Fatalf("error %q should include the status and Fleet's reason %q", err, reason)
	}
}

// Fleet servers without the source and extension_for params ignore them and return every title.
func TestListSoftwareTitles_FiltersWhenServerIgnoresSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		titles := []SoftwareTitle{
			{ID: 1, Name: "Copilot", Source: "vscode_extensions", ExtensionFor: "cursor"},
			{ID: 2, Name: "Copilot", Source: "vscode_extensions", ExtensionFor: "vscode"},
			{ID: 3, Name: "Slack.app", Source: "apps"},
			{ID: 4, Name: "Go", Source: "vscode_extensions", ExtensionFor: "cursor"},
		}
		_ = json.NewEncoder(w).Encode(struct {
			SoftwareTitles []SoftwareTitle `json:"software_titles"`
		}{SoftwareTitles: titles})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	out, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "vscode_extensions", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("source only: got %+v, want rows 1, 2 and 4", out)
	}

	out, _, err = fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "vscode_extensions", "cursor", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 2 || out[0].ID != 1 || out[1].ID != 4 {
		t.Fatalf("source + extension_for: got %+v, want rows 1 and 4", out)
	}
}

func TestGetHostSoftware_ExtensionForFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := []HostSoftware{
			{ID: 1, Name: "uBlock", Source: "chrome_extensions", ExtensionFor: "brave"},
			{ID: 2, Name: "uBlock", Source: "chrome_extensions", ExtensionFor: "chrome"},
			{ID: 3, Name: "Slack.app", Source: "apps"},
			{ID: 4, Name: "Dark Reader", Source: "chrome_extensions", ExtensionFor: "brave"},
		}
		_ = json.NewEncoder(w).Encode(struct {
			Software []HostSoftware `json:"software"`
		}{Software: rows})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	out, _, err := fc.GetHostSoftware(t.Context(), 42, "", "", "", "chrome_extensions", "brave", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 2 || out[0].ID != 1 || out[1].ID != 4 {
		t.Fatalf("got %+v, want rows 1 and 4", out)
	}
}

func TestListSoftwareTitles_AIToolFilter(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		// Ignores ai_tool like a Fleet server that predates it.
		_, _ = w.Write([]byte(`{"software_titles": [
			{"id": 1, "name": "Claude", "source": "apps", "ai_tool": true},
			{"id": 2, "name": "Slack", "source": "apps", "ai_tool": false},
			{"id": 3, "name": "github", "source": "mcp_servers", "ai_tool": true}
		]}`))
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	out, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "true", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Get("ai_tool") != "true" {
		t.Fatalf("server got ai_tool=%q, want true", got.Get("ai_tool"))
	}
	if len(out) != 2 || out[0].ID != 1 || out[1].ID != 3 || !isAITool(out[0].AITool) || !isAITool(out[1].AITool) {
		t.Fatalf("ai_tool=true: got %+v, want rows 1 and 3 flagged", out)
	}

	for _, aiTool := range []string{"", "false"} {
		out, _, err = fc.ListSoftwareTitles(t.Context(), "", "", "", "", aiTool, "", "", 0)
		if err != nil {
			t.Fatalf("ai_tool=%q: unexpected error: %v", aiTool, err)
		}
		if got.Get("ai_tool") != aiTool {
			t.Fatalf("ai_tool=%q: server got ai_tool=%q", aiTool, got.Get("ai_tool"))
		}
		if len(out) != 3 || isAITool(out[1].AITool) {
			t.Fatalf("ai_tool=%q: got %+v, want all 3 rows with Slack unflagged", aiTool, out)
		}
	}
}

func TestGetHostSoftware_AIToolFilter(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		// Ignores ai_tool like a Fleet server that predates it.
		_, _ = w.Write([]byte(`{"software": [
			{"id": 1, "name": "Claude", "source": "apps", "ai_tool": true},
			{"id": 2, "name": "Slack", "source": "apps", "ai_tool": false},
			{"id": 3, "name": "codex", "source": "ai_clis", "ai_tool": true}
		]}`))
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	out, _, err := fc.GetHostSoftware(t.Context(), 42, "", "", "true", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Get("ai_tool") != "true" {
		t.Fatalf("server got ai_tool=%q, want true", got.Get("ai_tool"))
	}
	if len(out) != 2 || out[0].ID != 1 || out[1].ID != 3 || !isAITool(out[0].AITool) || !isAITool(out[1].AITool) {
		t.Fatalf("ai_tool=true: got %+v, want rows 1 and 3 flagged", out)
	}

	out, _, err = fc.GetHostSoftware(t.Context(), 42, "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Has("ai_tool") {
		t.Fatalf("server got ai_tool=%q, want it omitted", got.Get("ai_tool"))
	}
	if len(out) != 3 {
		t.Fatalf("got %+v, want all 3 rows", out)
	}
}

func isAITool(aiTool *bool) bool {
	return aiTool != nil && *aiTool
}

// Fleet Free omits ai_tool; the tool output must omit it too rather than report false.
func TestSoftware_AIToolOmittedWhenServerOmitsIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/fleet/hosts/") {
			_, _ = w.Write([]byte(`{"software": [{"id": 1, "name": "Slack", "source": "apps"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"software_titles": [{"id": 1, "name": "Slack", "source": "apps"}]}`))
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	titles, _, err := fc.ListSoftwareTitles(t.Context(), "", "", "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	hostSoftware, _, err := fc.GetHostSoftware(t.Context(), 42, "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for name, v := range map[string]any{"titles": titles, "host software": hostSoftware} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: marshal: %v", name, err)
		}
		if strings.Contains(string(b), "ai_tool") {
			t.Errorf("%s: got %s, want ai_tool omitted", name, b)
		}
	}
}

func TestGetHostSoftware_PropagatesTruncated(t *testing.T) {
	// Lower the cap so a small fixture trips truncation deterministically.
	orig := fetchSoftwareHardCap
	fetchSoftwareHardCap = 4
	t.Cleanup(func() { fetchSoftwareHardCap = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/fleet/hosts/") || !strings.HasSuffix(r.URL.Path, "/software") {
			http.NotFound(w, r)
			return
		}
		// Single page with 10 matching rows — hard cap of 4 should fire
		// before the page is fully consumed.
		rows := make([]HostSoftware, 10)
		for i := range rows {
			rows[i] = HostSoftware{ID: uint(i + 1), Name: fmt.Sprintf("pkg%d", i), Source: "apps"}
		}
		_ = json.NewEncoder(w).Encode(struct {
			Software []HostSoftware `json:"software"`
		}{Software: rows})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	// perPage 0 — don't short-circuit on client-side cap. Force the hard-cap
	// path to fire instead. source="" matches everything.
	out, truncated, err := fc.GetHostSoftware(context.Background(), 42, "", "", "", "", "", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !truncated {
		t.Errorf("expected truncated=true when hard cap fires")
	}
	if got, want := len(out), 4; got != want {
		t.Errorf("len(out) = %d, want %d (hard cap)", got, want)
	}
}

func TestResolveHostWithUsers_AmbiguousCandidates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/fleet/hosts":
			// Substring search returns multiple collisions.
			hosts := []Endpoint{
				{ID: 1, Name: "mac-1.local"},
				{ID: 2, Name: "mac-2.local"},
				{ID: 3, Name: "mac-3.local"},
			}
			_ = json.NewEncoder(w).Encode(struct {
				Hosts []Endpoint `json:"hosts"`
			}{Hosts: hosts})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	host, ambiguous, candidates, err := resolveHostWithUsers(context.Background(), fc, 0, "mac")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ambiguous {
		t.Errorf("expected ambiguous=true for multi-match identifier")
	}
	if host != nil {
		t.Errorf("expected host=nil when ambiguous, got %+v", host)
	}
	if got, want := len(candidates), 3; got != want {
		t.Errorf("len(candidates) = %d, want %d", got, want)
	}
}

func TestGetHostByIDWithUsers_DecodesUsers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/fleet/hosts/42" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"host": map[string]any{
				"id":       42,
				"hostname": "test.local",
				"users": []map[string]any{
					{"uid": 501, "username": "alice", "type": "regular", "groupname": "staff", "shell": "/bin/zsh"},
					{"uid": 502, "username": "bob", "type": "regular", "groupname": "staff", "shell": "/bin/bash"},
				},
			},
		})
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	host, err := fc.GetHostByIDWithUsers(context.Background(), 42)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if host == nil {
		t.Fatalf("nil host")
	}
	if got, want := host.ID, uint(42); got != want {
		t.Errorf("host.ID = %d, want %d", got, want)
	}
	if got, want := len(host.Users), 2; got != want {
		t.Errorf("len(users) = %d, want %d", got, want)
	}
	if host.Users[0].Username != "alice" || host.Users[1].Shell != "/bin/bash" {
		t.Errorf("user decode mismatch: %+v", host.Users)
	}
}

func TestFilterHostUsers_CaseInsensitiveAcrossFields(t *testing.T) {
	users := []HostUser{
		{UID: 501, Username: "alice", GroupName: "staff", Shell: "/bin/zsh"},
		{UID: 502, Username: "bob", GroupName: "wheel", Shell: "/bin/bash"},
		{UID: 0, Username: "root", GroupName: "wheel", Shell: "/bin/sh"},
	}
	cases := []struct {
		query string
		want  int
	}{
		{"alice", 1}, // username exact
		{"ALICE", 1}, // case-insensitive
		{"wheel", 2}, // groupname
		{"bash", 1},  // shell
		{"50", 2},    // uid prefix (matches 501, 502)
		{"nomatch", 0},
	}
	for _, tc := range cases {
		got := filterHostUsers(users, tc.query)
		if len(got) != tc.want {
			t.Errorf("filterHostUsers(%q) returned %d, want %d", tc.query, len(got), tc.want)
		}
	}
}

func TestValidateGetSoftwareArgs(t *testing.T) {
	cases := []struct {
		name                        string
		perHost                     bool
		fleet, platform, vulnerable string
		aiTool                      string
		source, extensionFor        string
		wantErr                     bool
	}{
		{"per-host alone ok", true, "", "", "", "", "", "", false},
		{"per-host + fleet rejected", true, "Workstations", "", "", "", "", "", true},
		{"per-host + platform rejected", true, "", "macos", "", "", "", "", true},
		{"cross-host none ok (full inventory)", false, "", "", "", "", "", "", false},
		{"cross-host fleet alone ok", false, "Workstations", "", "", "", "", "", false},
		{"cross-host platform alone rejected", false, "", "macos", "", "", "", "", true},
		{"cross-host platform + fleet ok", false, "Workstations", "macos", "", "", "", "", false},
		{"vulnerable=true ok", false, "", "", "true", "", "", "", false},
		{"vulnerable=false ok", false, "", "", "false", "", "", "", false},
		{"vulnerable bad value rejected", false, "", "", "maybe", "", "", "", true},
		{"cross-host extension_for + source ok", false, "", "", "", "", "chrome_extensions", "brave", false},
		{"per-host extension_for + source ok", true, "", "", "", "", "chrome_extensions", "brave", false},
		{"cross-host extension_for without source rejected", false, "", "", "", "", "", "brave", true},
		{"per-host extension_for without source rejected", true, "", "", "", "", "", "brave", true},
		{"ai_tool=true ok", false, "", "", "", "true", "", "", false},
		{"ai_tool=false ok", false, "", "", "", "false", "", "", false},
		{"per-host ai_tool=true ok", true, "", "", "", "true", "", "", false},
		{"ai_tool bad value rejected", false, "", "", "", "yes", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateGetSoftwareArgs(tc.perHost, tc.fleet, tc.platform, tc.vulnerable, tc.aiTool, tc.source, tc.extensionFor)
			if tc.wantErr && err == nil {
				t.Errorf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestMatchesSoftwareSource(t *testing.T) {
	cases := []struct {
		row, want string
		expect    bool
	}{
		{"apps", "", true},                     // empty want matches anything
		{"apps", "apps", true},                 // exact
		{"NPM_Packages", "npm_packages", true}, // case-insensitive
		{"deb_packages", "apps", false},        // mismatch
	}
	for _, tc := range cases {
		if got := matchesSoftwareSource(tc.row, tc.want); got != tc.expect {
			t.Errorf("matchesSoftwareSource(%q,%q) = %v, want %v", tc.row, tc.want, got, tc.expect)
		}
	}
}

func TestResolveHost_NumericFetchesByID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/fleet/hosts/42" {
			_ = json.NewEncoder(w).Encode(struct {
				Host Endpoint `json:"host"`
			}{Host: Endpoint{ID: 42, Name: "h42.local"}})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	// numeric host_id is verified via GetHostByID (confirms it exists, gets the name)
	host, _, ambiguous, err := resolveHost(context.Background(), fc, 42, "")
	if err != nil || ambiguous || host == nil || host.ID != 42 || host.Name != "h42.local" {
		t.Fatalf("numeric: host=%+v ambiguous=%v err=%v, want id=42 with name", host, ambiguous, err)
	}
}

func TestParseHostIDArg(t *testing.T) {
	cases := []struct {
		in      string
		want    uint
		wantErr bool
	}{
		{"", 0, false},
		{"42", 42, false},
		{"abc", 0, true},
		{"0", 0, true},
		{"-1", 0, true},
	}
	for _, tc := range cases {
		got, err := parseHostIDArg(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseHostIDArg(%q): expected error, got nil", tc.in)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("parseHostIDArg(%q) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestResolveHost_IdentifierSingleAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/fleet/hosts":
			hosts := []Endpoint{}
			if r.URL.Query().Get("query") == "solo" { // single unambiguous match
				hosts = []Endpoint{{ID: 7, Name: "solo.local"}}
			}
			_ = json.NewEncoder(w).Encode(struct {
				Hosts []Endpoint `json:"hosts"`
			}{Hosts: hosts})
		case r.URL.Path == "/api/v1/fleet/hosts/ghost":
			_ = json.NewEncoder(w).Encode(struct {
				Host Endpoint `json:"host"`
			}{Host: Endpoint{ID: 9, Name: "ghost.local"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	// single substring match -> that host, not ambiguous
	host, _, ambiguous, err := resolveHost(context.Background(), fc, 0, "solo")
	if err != nil || ambiguous || host == nil || host.ID != 7 {
		t.Fatalf("single match: host=%+v ambiguous=%v err=%v, want id=7", host, ambiguous, err)
	}
	// zero substring matches -> identifier-endpoint fallback
	host, _, ambiguous, err = resolveHost(context.Background(), fc, 0, "ghost")
	if err != nil || ambiguous || host == nil || host.ID != 9 {
		t.Fatalf("fallback: host=%+v ambiguous=%v err=%v, want id=9", host, ambiguous, err)
	}
}

func TestResolveHostWithUsers_SingleMatchAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/fleet/hosts":
			hosts := []Endpoint{}
			if r.URL.Query().Get("query") == "solo" {
				hosts = []Endpoint{{ID: 5, Name: "solo.local"}}
			}
			_ = json.NewEncoder(w).Encode(struct {
				Hosts []Endpoint `json:"hosts"`
			}{Hosts: hosts})
		case "/api/v1/fleet/hosts/5":
			_ = json.NewEncoder(w).Encode(struct {
				Host HostWithUsers `json:"host"`
			}{Host: HostWithUsers{Endpoint: Endpoint{ID: 5, Name: "solo.local"}, Users: []HostUser{{UID: 501, Username: "alice"}}}})
		case "/api/v1/fleet/hosts/ghost":
			// the identifier lookup resolves the host but carries NO users
			_ = json.NewEncoder(w).Encode(struct {
				Host Endpoint `json:"host"`
			}{Host: Endpoint{ID: 9, Name: "ghost.local"}})
		case "/api/v1/fleet/hosts/9":
			// users come from the by-id refetch
			_ = json.NewEncoder(w).Encode(struct {
				Host HostWithUsers `json:"host"`
			}{Host: HostWithUsers{Endpoint: Endpoint{ID: 9, Name: "ghost.local"}, Users: []HostUser{{UID: 0, Username: "root"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	// single match -> fetched by id, users populated
	host, ambiguous, _, err := resolveHostWithUsers(context.Background(), fc, 0, "solo")
	if err != nil || ambiguous || host == nil || host.ID != 5 || len(host.Users) != 1 {
		t.Fatalf("single match: host=%+v ambiguous=%v err=%v", host, ambiguous, err)
	}
	// zero matches -> identifier endpoint (no users) then by-id refetch (users)
	host, ambiguous, _, err = resolveHostWithUsers(context.Background(), fc, 0, "ghost")
	if err != nil || ambiguous || host == nil || host.ID != 9 || len(host.Users) != 1 || host.Users[0].Username != "root" {
		t.Fatalf("fallback: host=%+v ambiguous=%v err=%v", host, ambiguous, err)
	}
}

func TestGetHostSoftware_DecodesNestedInstalledVersions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/software") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"software":[{"id":1,"name":"curl","source":"deb_packages","installed_versions":[{"version":"7.88.1","vulnerabilities":["CVE-2026-1111"],"installed_paths":["/usr/bin/curl"]}]}]}`))
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	out, _, err := fc.GetHostSoftware(context.Background(), 1, "", "", "", "", "", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 1 || len(out[0].InstalledVersions) != 1 {
		t.Fatalf("decoded = %+v, want 1 row with 1 installed version", out)
	}
	v := out[0].InstalledVersions[0]
	if v.Version != "7.88.1" || len(v.Vulnerabilities) != 1 || v.Vulnerabilities[0] != "CVE-2026-1111" || len(v.InstalledPaths) != 1 {
		t.Errorf("nested installed_version not decoded: %+v", v)
	}
}

func TestGetHostSoftware_SourceFilterAndPerPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/software") {
			http.NotFound(w, r)
			return
		}
		rows := []HostSoftware{
			{ID: 1, Name: "a", Source: "apps"},
			{ID: 2, Name: "b", Source: "deb_packages"},
			{ID: 3, Name: "c", Source: "apps"},
			{ID: 4, Name: "d", Source: "npm_packages"},
			{ID: 5, Name: "e", Source: "apps"},
		}
		_ = json.NewEncoder(w).Encode(struct {
			Software []HostSoftware `json:"software"`
		}{Software: rows})
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	// source=apps keeps only apps rows; perPage=2 caps the merged result early
	out, truncated, err := fc.GetHostSoftware(context.Background(), 42, "", "", "", "apps", "", 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truncated {
		t.Errorf("expected truncated=false when perPage is reached")
	}
	if len(out) != 2 {
		t.Fatalf("len(out) = %d, want 2 (perPage cap on matching rows)", len(out))
	}
	for _, sw := range out {
		if sw.Source != "apps" {
			t.Errorf("source filter leaked non-apps row: %+v", sw)
		}
	}
}

func TestGetPolicies_IncludesQueryField(t *testing.T) {
	const wantSQL = "SELECT 1;"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/fleet/policies" && !r.URL.Query().Has("fleet_id"):
			_, _ = w.Write([]byte(`{"policies":[
				{"id":1,"name":"with sql","query":"` + wantSQL + `"},
				{"id":2,"name":"empty sql","query":""}
			]}`))
		case r.URL.Path == "/api/v1/fleet/fleets":
			_, _ = w.Write([]byte(`{"fleets":[]}`))
		default:
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fc := newTestClient(srv.URL)
	policies, err := fc.GetPolicies(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(policies) != 2 {
		t.Fatalf("expected 2 policies, got %d", len(policies))
	}
	if policies[0].Query != wantSQL {
		t.Errorf("policy 1 Query = %q, want %q", policies[0].Query, wantSQL)
	}
	if policies[1].Query != "" {
		t.Errorf("policy 2 Query = %q, want empty string", policies[1].Query)
	}
}

func TestGetPolicies_FleetPoliciesUseFleetID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/fleet/fleets" {
			_, _ = w.Write([]byte(`{"fleets":[{"id":1,"name":"Workstations"},{"id":2,"name":"Servers"}]}`))
			return
		}
		if r.URL.Path != "/api/v1/fleet/policies" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		switch r.URL.Query().Get("fleet_id") {
		case "":
			_, _ = w.Write([]byte(`{"policies":[{"id":1,"name":"global"}]}`))
		case "1":
			_, _ = w.Write([]byte(`{"policies":[{"id":2,"name":"disk"}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"policies":[{"id":3,"name":"firewall"}]}`))
		default:
			http.Error(w, "unexpected fleet_id", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	policies, err := newTestClient(srv.URL).GetPolicies(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var names []string
	for _, p := range policies {
		names = append(names, p.Name)
	}
	want := []string{"global", "[Workstations] disk", "[Servers] firewall"}
	if !slices.Equal(names, want) {
		t.Errorf("policy names = %v, want %v", names, want)
	}
}

func TestGetTeamPolicyCompliance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/fleet/policies/3":
			_, _ = w.Write([]byte(`{"policy":{"id":3,"name":"disk","fleet_id":1,"passing_host_count":4,"failing_host_count":1}}`))
		case "/api/v1/fleet/policies/4":
			_, _ = w.Write([]byte(`{"policy":{"id":4,"name":"global","fleet_id":null,"passing_host_count":9,"failing_host_count":9}}`))
		default:
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	got, err := fc.GetTeamPolicyCompliance(context.Background(), 1, 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.PolicyID != "3" || got.Total != 5 || got.Compliant != 4 || got.NonCompliant != 1 {
		t.Errorf("compliance = %+v, want id 3, 5 total, 4 compliant, 1 non-compliant", got)
	}

	for _, tc := range []struct{ teamID, policyID uint }{{2, 3}, {1, 4}} {
		if _, err := fc.GetTeamPolicyCompliance(context.Background(), tc.teamID, tc.policyID); err == nil {
			t.Errorf("fleet %d, policy %d: expected an error for a policy outside the fleet", tc.teamID, tc.policyID)
		}
	}
}

func TestLinuxPlatformNormalization(t *testing.T) {
	for _, p := range []string{"flatcar", "coreos", "nixos", "arch", "opensuse-leap", "alpine", "Fedora", "amzn"} {
		if got := normalizePlatform(p); got != "linux" {
			t.Errorf("normalizePlatform(%q) = %q, want linux", p, got)
		}
		if !matchesPlatform(p, "linux") {
			t.Errorf("matchesPlatform(%q, linux) = false, want true", p)
		}
	}
	for _, p := range []string{"windwos", "darwin", "chrome", ""} {
		if got := normalizePlatform(p); got == "linux" {
			t.Errorf("normalizePlatform(%q) = linux, want unchanged", p)
		}
		if matchesPlatform(p, "linux") {
			t.Errorf("matchesPlatform(%q, linux) = true, want false", p)
		}
	}
	if err := ValidateSQLForPlatforms("SELECT * FROM docker_containers", []string{"flatcar"}); err != nil {
		t.Errorf("ValidateSQLForPlatforms(flatcar) = %v, want nil", err)
	}
	if err := ValidateSQLForPlatforms("SELECT * FROM docker_containers", []string{"windwos"}); err == nil {
		t.Error("ValidateSQLForPlatforms(windwos) = nil, want error")
	}
	if got := inferPlatformFromTargets([]Endpoint{{Platform: "flatcar"}, {Platform: "nixos"}}); got != "linux" {
		t.Errorf("inferPlatformFromTargets = %q, want linux", got)
	}
}

func TestRunAdHocSingleHostFallsBackToDefaultClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/fleet/hosts/7/query" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(AdHocQueryResponse{
			HostID: 7, Status: "online", Rows: []map[string]interface{}{{"a": "1"}},
		})
	}))
	defer srv.Close()

	// newTestClient leaves liveQueryClient nil; the single-host path must
	// still work rather than panic on a nil client.
	fc := newTestClient(srv.URL)
	res, err := fc.runAdHocSingleHost(t.Context(), 7, "SELECT 1", nil)
	if err != nil {
		t.Fatalf("runAdHocSingleHost: %v", err)
	}
	if res.RespondedHostCount != 1 || len(res.Results) != 1 {
		t.Fatalf("unexpected result %+v", res)
	}
}

func TestGetHostByIdentifierRejectsHostIDOnlyMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"host": map[string]any{"id": 42, "uuid": "1234567"}})
	}))
	defer srv.Close()
	fc := newTestClient(srv.URL)

	for identifier, wantFound := range map[string]bool{"42": false, "1234567": true} {
		_, err := fc.GetHostByIdentifier(t.Context(), identifier)
		_, policiesErr := fc.GetHostByIdentifierWithPolicies(t.Context(), identifier)
		if (err == nil) != wantFound || (policiesErr == nil) != wantFound {
			t.Errorf("identifier %q: errors %v, %v, want found=%v", identifier, err, policiesErr, wantFound)
		}
	}
}

func osVersionsTestServer(t *testing.T, total int, wantPlatform string, calls *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/fleet/fleets":
			_ = json.NewEncoder(w).Encode(map[string]any{"fleets": []Team{{ID: 275, Name: "💻 Workstations"}}})
		case "/api/v1/fleet/os_versions":
			calls.Add(1)
			q := r.URL.Query()
			if q.Get("fleet_id") != "275" || q.Get("platform") != wantPlatform || q.Get("max_vulnerabilities") != "0" || q.Get("page") != "0" {
				t.Errorf("unexpected query %q", r.URL.RawQuery)
			}
			perPage, _ := strconv.Atoi(q.Get("per_page"))
			// Equal host counts, returned in reverse version order, to exercise the client-side tiebreaker.
			versions := make([]OSVersion, min(total, perPage))
			for i := range versions {
				versions[i] = OSVersion{OSName: "macOS", OSVersion: fmt.Sprintf("27.0.%03d", len(versions)-i), Platform: "darwin", HostsCount: 2}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"count": total, "counts_updated_at": "2026-10-06T14:00:00Z", "os_versions": versions})
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func TestListOSVersions_SinglePageAtCap(t *testing.T) {
	orig := fetchOSVersionsHardCap
	fetchOSVersionsHardCap = 5
	defer func() { fetchOSVersionsHardCap = orig }()

	var calls atomic.Int32
	srv := osVersionsTestServer(t, 5, "darwin", &calls)
	defer srv.Close()

	res, err := newTestClient(srv.URL).ListOSVersions(t.Context(), "💻 workstations", "macos")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, want := len(res.OSVersions), 5; got != want {
		t.Fatalf("len(OSVersions) = %d, want %d", got, want)
	}
	if res.Truncated {
		t.Errorf("a complete result exactly at the cap must not be marked truncated")
	}
	if first := res.OSVersions[0]; first.OSName != "macOS" || first.OSVersion != "27.0.001" {
		t.Errorf("expected ties ordered by name then version, got first %q %q", first.OSName, first.OSVersion)
	}
	if res.CountsUpdatedAt != "2026-10-06T14:00:00Z" {
		t.Errorf("CountsUpdatedAt = %q", res.CountsUpdatedAt)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("expected 1 request, got %d", got)
	}
}

func TestListOSVersions_TruncatedAboveCap(t *testing.T) {
	orig := fetchOSVersionsHardCap
	fetchOSVersionsHardCap = 5
	defer func() { fetchOSVersionsHardCap = orig }()

	var calls atomic.Int32
	srv := osVersionsTestServer(t, 6, "ubuntu", &calls)
	defer srv.Close()

	// A Linux distribution's platform is passed through, not folded into "linux".
	res, err := newTestClient(srv.URL).ListOSVersions(t.Context(), "💻 Workstations", "Ubuntu")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.OSVersions) != 5 || !res.Truncated {
		t.Errorf("got %d rows truncated=%v, want 5 rows truncated=true", len(res.OSVersions), res.Truncated)
	}
}

func TestGetOSVersionsTool_PerPageTrimsRowsNotTotals(t *testing.T) {
	var calls atomic.Int32
	srv := osVersionsTestServer(t, 5, "darwin", &calls)
	defer srv.Close()

	c := newInProcessMCPClient(t, NewEmbeddedMCPServer(newTestClient(srv.URL)))
	listToolNames(t, c) // initializes the client
	res := callTool(t, t.Context(), c, "get_os_versions", map[string]any{"fleet": "💻 Workstations", "platform": "macos", "per_page": "2"})
	if res.IsError {
		t.Fatalf("unexpected tool error: %v", res.Content)
	}
	var out struct {
		Total              int         `json:"total"`
		Returned           int         `json:"returned"`
		Truncated          bool        `json:"truncated"`
		HostsWithOSVersion *int        `json:"hosts_with_os_version"`
		OSVersions         []OSVersion `json:"os_versions"`
	}
	text, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("unexpected content type %T", res.Content[0])
	}
	if err := json.Unmarshal([]byte(text.Text), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Total != 5 || out.Returned != 2 || len(out.OSVersions) != 2 || out.Truncated {
		t.Errorf("got total=%d returned=%d rows=%d truncated=%v, want 5, 2, 2, false", out.Total, out.Returned, len(out.OSVersions), out.Truncated)
	}
	// The sum covers all 5 versions (2 hosts each), not just the 2 returned.
	if out.HostsWithOSVersion == nil || *out.HostsWithOSVersion != 10 {
		t.Errorf("hosts_with_os_version = %v, want 10", out.HostsWithOSVersion)
	}
}

func TestListOSVersions_UnassignedFleet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Unassigned isn't a real fleet, so it must not be looked up in GET /fleets.
		if r.URL.Path != "/api/v1/fleet/os_versions" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("fleet_id"); got != "0" {
			t.Errorf("fleet_id = %q, want 0", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"count": 0, "os_versions": []OSVersion{}})
	}))
	defer srv.Close()

	if _, err := newTestClient(srv.URL).ListOSVersions(t.Context(), " unassigned ", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestListOSVersions_RejectsPlatformsFleetDoesNotStore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %q", r.URL.Path)
	}))
	defer srv.Close()

	for _, platform := range []string{"fedora", "Alpine"} {
		_, err := newTestClient(srv.URL).ListOSVersions(t.Context(), "", platform)
		if err == nil || !strings.Contains(err.Error(), `use "linux"`) {
			t.Errorf("platform %q: got error %v, want one pointing to linux", platform, err)
		}
	}
}

func TestListOSVersions_Fleet4ResponseKeys(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"count": 2, "os_versions": [
			{"name": "macOS 15.1", "name_only": "macOS", "version": "15.1", "platform": "darwin", "hosts_count": 3},
			{"os_name": "macOS", "os_version": "26.0", "platform": "darwin", "hosts_count": 5}
		]}`))
	}))
	defer srv.Close()

	res, err := newTestClient(srv.URL).ListOSVersions(t.Context(), "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []OSVersion{
		{OSName: "macOS", OSVersion: "26.0", Platform: "darwin", HostsCount: 5},
		{OSName: "macOS", OSVersion: "15.1", Platform: "darwin", HostsCount: 3},
	}
	if !slices.Equal(res.OSVersions, want) {
		t.Errorf("got %+v, want %+v", res.OSVersions, want)
	}
}

func TestGetOSVersionsTool_Page(t *testing.T) {
	var calls atomic.Int32
	srv := osVersionsTestServer(t, 5, "darwin", &calls)
	defer srv.Close()

	c := newInProcessMCPClient(t, NewEmbeddedMCPServer(newTestClient(srv.URL)))
	listToolNames(t, c) // initializes the client

	for _, tc := range []struct {
		page string
		want []string
	}{
		{"0", []string{"27.0.001", "27.0.002"}},
		{"2", []string{"27.0.005"}},
		{"3", []string{}},
		{"9223372036854775807", []string{}},
		{"-1", []string{"27.0.001", "27.0.002"}},
	} {
		res := callTool(t, t.Context(), c, "get_os_versions", map[string]any{"fleet": "💻 Workstations", "platform": "macos", "per_page": "2", "page": tc.page})
		if res.IsError {
			t.Fatalf("page %s: unexpected tool error: %v", tc.page, res.Content)
		}
		text, ok := res.Content[0].(mcp.TextContent)
		if !ok {
			t.Fatalf("page %s: unexpected content type %T", tc.page, res.Content[0])
		}
		var out struct {
			Total      int         `json:"total"`
			Returned   int         `json:"returned"`
			OSVersions []OSVersion `json:"os_versions"`
		}
		if err := json.Unmarshal([]byte(text.Text), &out); err != nil {
			t.Fatalf("page %s: decode: %v", tc.page, err)
		}
		got := make([]string, 0, len(out.OSVersions))
		for _, v := range out.OSVersions {
			got = append(got, v.OSVersion)
		}
		if !slices.Equal(got, tc.want) || out.Returned != len(tc.want) || out.Total != 5 {
			t.Errorf("page %s: got %v returned=%d total=%d, want %v returned=%d total=5", tc.page, got, out.Returned, out.Total, tc.want, len(tc.want))
		}
	}
}
