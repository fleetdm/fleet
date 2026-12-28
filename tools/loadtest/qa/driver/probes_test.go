package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// fakeFleet has two fleets and serves agents a config that the test sets apart from what the API says.
type fakeFleet struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	config   string          // body for agents, without the etag key
	etag     string          // its ETag
	stuck    bool            // answer "unchanged" to any validator
	always   bool            // even to a host that holds no config
	keys     map[string]bool // valid node keys
	enrolls  []map[string]any
	reports  string
	options  string
	settings string
	broken   map[string]bool   // agent endpoints and API paths that answer 500
	labels   map[string]string // host UUID to its labels JSON
	fleetOf  map[string]uint   // by host UUID
	live     map[string]string
	written  []map[string]any
	calls    []string
	failMove int // host ID whose transfers fail
}

const (
	reportA = `{"name":"a","query":"SELECT 1","interval":60,"platform":"","min_osquery_version":"","automations_enabled":true,"logging":"snapshot","fleet_id":1}`
	packA   = `"a":{"query":"SELECT 1","interval":60,"platform":"","version":"","snapshot":true}`
)

func newFakeFleet(t *testing.T) *fakeFleet {
	f := &fakeFleet{
		t: t, settings: "{}", broken: map[string]bool{}, keys: map[string]bool{}, labels: map[string]string{}, fleetOf: map[string]uint{},
		etag: "e1", config: `"options":{"x":1},"packs":{"team-1":{"queries":{` + packA + `}}}`,
		reports: reportA, options: `{"config":{"options":{"x":1,"distributed_plugin":"tls"}}}`,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeFleet) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	write := func(s string) { _, _ = io.WriteString(w, s) } //nolint:gosec // G705: a test server only the driver reads
	path := strings.TrimPrefix(r.URL.Path, "/api/latest/fleet/")
	if r.Method != http.MethodGet && !strings.HasPrefix(path, "/api/osquery/") {
		f.calls = append(f.calls, r.Method+" "+path+" "+string(raw))
	}
	if f.broken[path] {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if agent, ok := strings.CutPrefix(path, "/api/osquery/"); ok {
		assert.Empty(f.t, r.Header.Get("Authorization"), "an agent has no API token")
		if agent == "enroll" {
			f.enrolls = append(f.enrolls, body)
			id := body["host_identifier"].(string)
			key := fmt.Sprintf("key%d", len(f.enrolls))
			f.keys[key] = true
			f.fleetOf[id] = map[string]uint{"secret-1": 1, "secret-2": 2}[body["enroll_secret"].(string)]
			write(`{"node_key":"` + key + `"}`)
			return
		}
		if !f.keys[body["node_key"].(string)] {
			w.WriteHeader(http.StatusUnauthorized)
			write(`{"error":"invalid node key","node_invalid":true}`)
			return
		}
		switch agent {
		case "config":
			if e := body["etag"].(string); f.always || (e != "" && (f.stuck || e == f.etag)) {
				write(`{"etag":"ok"}`)
				return
			}
			write(`{"etag":"` + f.etag + `",` + f.config + `}`)
		case "distributed/read":
			assert.NoError(f.t, json.NewEncoder(w).Encode(map[string]any{"queries": f.live}))
		case "distributed/write":
			f.written = append(f.written, body)
			write(`{}`)
		}
		return
	}
	assert.Equal(f.t, "Bearer tok", r.Header.Get("Authorization"))
	host, isHost := strings.CutPrefix(path, "hosts/")
	switch {
	case path == "fleets":
		write(`{"fleets":[{"id":1,"name":"One"},{"id":2,"name":"Two"}]}`)
	case path == "fleets/1/secrets", path == "fleets/2/secrets":
		write(`{"secrets":[{"secret":"secret-` + path[7:8] + `"}]}`)
	case path == "fleets/1":
		write(`{"fleet":{"agent_options":` + f.options + `}}`)
	case path == "fleets/2":
		write(`{"fleet":{"agent_options":null}}`)
	case path == "config":
		write(`{"agent_options":{"config":{"options":{"global":true}}},"server_settings":` + f.settings + `}`)
	case path == "reports":
		assert.Equal(f.t, "true", r.URL.Query().Get("merge_inherited"))
		write(`{"reports":[` + f.reports + `]}`)
	case path == "hosts/transfer":
		if int(body["hosts"].([]any)[0].(float64)) == f.failMove {
			w.WriteHeader(http.StatusInternalServerError)
		}
	case isHost && r.Method == http.MethodGet:
		labels := f.labels[host]
		if labels == "" {
			labels = "[]"
		}
		write(fmt.Sprintf(`{"host":{"id":%d,"fleet_id":%d,"platform":"ubuntu","labels":%s}}`, 100+f.fleetOf[host], f.fleetOf[host], labels))
	}
}

func (f *fakeFleet) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeFleet) probes(fleets ...string) *probeHosts {
	return newProbeHosts(newAPI(f.srv.URL, "tok", false, 5*time.Second), fleets, slog.New(slog.DiscardHandler))
}

func writeFile(t *testing.T, path, content string) {
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func readFile(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func readProbes(t *testing.T, ps *probeHosts) (reading, []probeReading) {
	rd, err := ps.read(t.Context(), time.Time{}, time.Time{})
	require.NoError(t, err)
	return rd, rd.detail["probes"].([]probeReading)
}

func TestProbeHoldsConfigLikeAnAgent(t *testing.T) {
	f := newFakeFleet(t)
	ps := f.probes("One")

	rd, prs := readProbes(t, ps)
	assert.Zero(t, rd.value)
	require.Len(t, prs, 1)
	assert.Equal(t, probeReading{Probe: "driver-probe-1", HostID: 101, FleetID: prs[0].FleetID, Items: 2, judged: true}, prs[0], "the whole config matches")
	require.Len(t, f.enrolls, 1)
	assert.Equal(t, "secret-1", f.enrolls[0]["enroll_secret"])

	_, prs = readProbes(t, ps)
	assert.True(t, prs[0].Unchanged)
	assert.Zero(t, prs[0].Stale, "an unchanged config is still held")

	// The report changes, but Fleet keeps saying that the config is current.
	f.set(func() { f.stuck, f.reports = true, strings.Replace(reportA, "SELECT 1", "SELECT 2", 1) })
	rd, prs = readProbes(t, ps)
	assert.Equal(t, 1, prs[0].Stale)
	assert.Equal(t, "report team-1/a", prs[0].Oldest)
	assert.Less(t, rd.value, 5.0, "the clock starts when the difference is first seen")
	p := ps.list[0]
	age := func(d time.Duration) {
		for k := range p.since {
			p.since[k] = p.since[k].Add(-d)
		}
	}
	age(5 * time.Minute)
	rd, prs = readProbes(t, ps)
	assert.InDelta(t, 300, rd.value, 5)
	assert.InDelta(t, 300, prs[0].AgeS, 5)

	// Fleet serves the right config: nothing is stale any more, and the clock is gone.
	f.set(func() { f.stuck, f.etag, f.config = false, "e2", strings.Replace(f.config, "SELECT 1", "SELECT 2", 1) })
	rd, prs = readProbes(t, ps)
	assert.Zero(t, rd.value)
	assert.False(t, prs[0].Unchanged)
	assert.Empty(t, p.since)

	// A new driver process takes over the same host.
	readProbes(t, f.probes("One"))
	assert.Equal(t, f.enrolls[0]["host_identifier"], f.enrolls[1]["host_identifier"])
}

func TestProbeStalenessPerItem(t *testing.T) {
	t0 := time.Now()
	p := &probe{served: map[string]string{"a": "1", "b": "1", "gone": "1"}}
	_, age, n, _ := p.staleness(map[string]string{"a": "2", "b": "1", "gone": "1"}, t0)
	assert.Zero(t, age)
	assert.Equal(t, 1, n)

	// a changes again: its clock starts over. b's difference is new, too.
	oldest, age, n, _ := p.staleness(map[string]string{"a": "3", "b": "2", "gone": "1"}, t0.Add(3*time.Minute))
	assert.Zero(t, age, oldest)
	assert.Equal(t, 2, n)

	// b is delivered, a isn't, and a report that Fleet deleted is still held.
	p.served["b"] = "2"
	oldest, age, n, _ = p.staleness(map[string]string{"a": "3", "b": "2"}, t0.Add(5*time.Minute))
	assert.Equal(t, "a", oldest)
	assert.Equal(t, 2*time.Minute, age)
	assert.Equal(t, 2, n)
	oldest, age, _, _ = p.staleness(map[string]string{"a": "1", "b": "2"}, t0.Add(9*time.Minute))
	assert.Equal(t, "gone", oldest)
	assert.Equal(t, 4*time.Minute, age)
}

func TestProbeNoticesARevertedConfig(t *testing.T) {
	p := &probe{served: map[string]string{"a": "1", "b": "1"}}
	reverted := func(want map[string]string) int {
		_, _, _, n := p.staleness(want, time.Now())
		return n
	}
	assert.Zero(t, reverted(map[string]string{"a": "1", "b": "1"}))
	assert.Zero(t, reverted(map[string]string{"a": "2", "b": "1"}), "an edit that hasn't arrived isn't a step back")
	p.served["a"] = "2"
	assert.Zero(t, reverted(map[string]string{"a": "2", "b": "1"}))
	p.served["a"] = "1" // the old config again
	assert.Equal(t, 1, reverted(map[string]string{"a": "2", "b": "1"}))
	assert.Zero(t, reverted(map[string]string{"a": "2", "b": "1"}), "counted once")
	p.served["a"] = "2"
	assert.Zero(t, reverted(map[string]string{"a": "2", "b": "1"}))
}

func TestProbeExpectedConfig(t *testing.T) {
	f := newFakeFleet(t)
	report := func(name, more string) string {
		return `{"name":"` + name + `","query":"q","interval":60,"logging":"snapshot","fleet_id":1` + more + `}`
	}
	f.reports = strings.Join([]string{
		report("plain", ""),
		`{"name":"global","query":"q","interval":60,"logging":"snapshot","fleet_id":null}`,
		`{"name":"never","query":"q","interval":0,"logging":"snapshot","automations_enabled":true,"fleet_id":1}`,
		report("discarded", `,"discard_data":true`),
		report("discarded but logged", `,"discard_data":true,"automations_enabled":true`),
		`{"name":"differential","query":"q","interval":60,"logging":"differential","fleet_id":1}`,
		report("any in", `,"labels_include_any":[{"id":8,"name":"no"},{"id":7,"name":"yes"}]`),
		report("any out", `,"labels_include_any":[{"id":8,"name":"no"}]`),
		report("all in", `,"labels_include_all":[{"id":7,"name":"yes"}]`),
		report("all out", `,"labels_include_all":[{"id":8,"name":"no"},{"id":7,"name":"yes"}]`),
	}, ",")
	ps := f.probes("One", "Two")
	f.fleetOf[ps.list[0].uuid], f.fleetOf[ps.list[1].uuid] = 1, 2
	f.labels[ps.list[0].uuid] = `[{"id":7,"name":"yes"}]`

	want, host, err := ps.expected(t.Context(), ps.list[0])
	require.NoError(t, err)
	assert.Equal(t, uint(101), host.ID)
	var names []string
	for item := range want {
		names = append(names, item)
	}
	slices.Sort(names)
	assert.Equal(t, []string{
		"agent options", "report Global/global", "report team-1/all in", "report team-1/any in",
		"report team-1/discarded but logged", "report team-1/plain",
	}, names)
	assert.JSONEq(t, `{"options":{"x":1}}`, want["agent options"])

	// With report data discarded everywhere, only the reports with automations are left.
	f.set(func() { f.settings = `{"discard_reports_data":true}` })
	discarded, _, err := ps.expected(t.Context(), ps.list[0])
	require.NoError(t, err)
	assert.Len(t, discarded, 2)
	assert.Contains(t, discarded, "report team-1/discarded but logged")

	// The host's platform has its own options, or none at all.
	for override, exp := range map[string]string{`{"options":{"x":2}}`: `{"options":{"x":2}}`, `null`: `{}`} {
		f.set(func() {
			f.options = `{"config":{"options":{"x":1}},"overrides":{"platforms":{"ubuntu":` + override + `}}}`
		})
		got, _, err := ps.expected(t.Context(), ps.list[0])
		require.NoError(t, err)
		assert.JSONEq(t, exp, got["agent options"])
	}

	// A fleet without agent options of its own gets the global ones.
	want, _, err = ps.expected(t.Context(), ps.list[1])
	require.NoError(t, err)
	assert.JSONEq(t, `{"options":{"global":true}}`, want["agent options"])
}

func TestProbeFailures(t *testing.T) {
	f := newFakeFleet(t)
	ps := f.probes("One", "Nope")

	// A host that can't be compared makes the reading fail, or a missing config would read as a good one.
	rd, err := ps.read(t.Context(), time.Time{}, time.Time{})
	require.ErrorContains(t, err, `driver-probe-2: enroll: no fleet "Nope"`)
	assert.Empty(t, rd.detail["probes"].([]probeReading)[0].Error)
	// But it doesn't hide what the other host shows.
	f.set(func() { f.stuck, f.reports = true, "" })
	_, prs := readProbes(t, ps)
	assert.Equal(t, 1, prs[0].Stale)
	f.set(func() { f.stuck, f.reports = false, reportA })

	// Fleet can't build the config any more: the host keeps the old one, which is right until something changes.
	ps = f.probes("One")
	readProbes(t, ps)
	f.set(func() { f.broken["/api/osquery/config"] = true })
	_, prs = readProbes(t, ps)
	assert.Contains(t, prs[0].Error, "config: ")
	assert.Zero(t, prs[0].Stale)
	f.set(func() { f.reports = "" })
	_, prs = readProbes(t, ps)
	assert.Equal(t, 1, prs[0].Stale)
	f.set(func() { f.broken, f.reports = map[string]bool{"config": true}, reportA })
	_, err = ps.read(t.Context(), time.Time{}, time.Time{})
	require.ErrorContains(t, err, "expected config: ", "without the API there's nothing to compare with")
	f.set(func() { f.broken = map[string]bool{} })

	// Fleet forgets the key. A fresh enrollment gets time to replicate, an old one is replaced.
	ps = f.probes("One")
	readProbes(t, ps)
	n := len(f.enrolls)
	f.set(func() { f.keys = map[string]bool{} })
	_, prs = readProbes(t, ps)
	assert.Contains(t, prs[0].Error, "invalid node key")
	assert.NotEmpty(t, ps.list[0].key())
	ps.list[0].enrolledAt = time.Now().Add(-2 * time.Minute)
	readProbes(t, ps)
	assert.Empty(t, ps.list[0].key())
	_, prs = readProbes(t, ps)
	assert.Empty(t, prs[0].Error)
	assert.False(t, prs[0].Unchanged, "a new enrollment starts without a validator")
	assert.Len(t, f.enrolls, n+1)

	// "Unchanged" for a host without a config is a Fleet bug, not a config to hold.
	ps.list[0].etag = ""
	f.set(func() { f.always = true })
	_, prs = readProbes(t, ps)
	assert.Contains(t, prs[0].Error, "holds no config")
}

func TestConfigItems(t *testing.T) {
	// What Fleet serves for "config": null matches what the API says.
	for _, raw := range []string{``, `null`, `{}`, `{"etag":"x"}`, `{"packs":null}`} {
		items, err := configItems(json.RawMessage(raw), nil)
		require.NoError(t, err, raw)
		assert.Equal(t, map[string]string{"agent options": "{}"}, items, raw)
	}
	// Agent options can carry packs. Fleet serves them only while no report is scheduled.
	own := json.RawMessage(`{"packs":{"p":{"queries":{"q":{"query":"SELECT 1","interval":5}}}}}`)
	items, err := configItems(own, nil)
	require.NoError(t, err)
	assert.Contains(t, items, "report p/q")
	items, err = configItems(own, map[string]fleet.PackContent{"team-1": {Queries: fleet.Queries{"a": {}}}})
	require.NoError(t, err)
	assert.Contains(t, items, "report team-1/a")
	assert.NotContains(t, items, "report p/q")
}

func TestProbeAnswersDuringASlowCheck(t *testing.T) {
	f := newFakeFleet(t)
	ps := f.probes("One")
	readProbes(t, ps)
	f.set(func() { f.live = map[string]string{"fleet_distributed_query_1": "SELECT 1"} })
	p := ps.list[0]
	p.mu.Lock() // a check waiting for Fleet
	defer p.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- ps.answer(t.Context(), p) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the live query waits for the check")
	}
	assert.Len(t, f.written, 1)
}

func TestProbeAnswersOnlyLiveQueries(t *testing.T) {
	f := newFakeFleet(t)
	ps := f.probes("One")
	require.NoError(t, ps.answer(t.Context(), ps.list[0]), "nothing to do before it enrolls")
	readProbes(t, ps)

	f.set(func() {
		f.live = map[string]string{"fleet_detail_query_os_version": "SELECT 1", "fleet_policy_query_3": "SELECT 1"}
	})
	require.NoError(t, ps.answer(t.Context(), ps.list[0]))
	assert.Empty(t, f.written, "empty details would overwrite the host's")

	f.set(func() { f.live["fleet_distributed_query_12"] = "SELECT 1" })
	require.NoError(t, ps.answer(t.Context(), ps.list[0]))
	require.Len(t, f.written, 1)
	assert.Equal(t, map[string]any{"fleet_distributed_query_12": []any{}}, f.written[0]["queries"])
	assert.Equal(t, map[string]any{"fleet_distributed_query_12": 0.0}, f.written[0]["statuses"])
}

func TestProbesChange(t *testing.T) {
	f := newFakeFleet(t)
	ps := f.probes("One", "Two")
	f.fleetOf[ps.list[0].uuid], f.fleetOf[ps.list[1].uuid] = 1, 2
	e := &env{api: ps.api, probes: ps}
	run := func(with map[string]any) result {
		v, err := newProbesChange(newParams(with))
		require.NoError(t, err)
		require.NoError(t, v.setup(t.Context(), e))
		f.set(func() { f.calls = nil })
		return v.run(t.Context(), e)
	}

	r := run(map[string]any{"change": "fleet"})
	require.NoError(t, r.err)
	assert.Equal(t, 200, r.status)
	assert.ElementsMatch(t, []string{
		`POST hosts/transfer {"fleet_id":2,"hosts":[101]}`, `POST hosts/transfer {"fleet_id":1,"hosts":[102]}`,
	}, f.calls)

	// Both in one fleet, after a failed move or a new enrollment: they go back to their own.
	f.failMove = 102
	require.Error(t, run(map[string]any{"change": "fleet"}).err)
	f.failMove = 0
	f.fleetOf[ps.list[0].uuid] = 2
	r = run(map[string]any{"change": "fleet"})
	require.NoError(t, r.err)
	assert.Equal(t, true, r.detail["restored"])
	assert.ElementsMatch(t, []string{
		`POST hosts/transfer {"fleet_id":1,"hosts":[102]}`, `POST hosts/transfer {"fleet_id":2,"hosts":[102]}`,
	}, f.calls, "the fake's host IDs follow the fleet, so both are 102 here")
	f.fleetOf[ps.list[0].uuid] = 1

	assert.NotEmpty(t, run(map[string]any{"change": "label"}).skip, "no label scopes a report")
	f.reports = strings.TrimSuffix(reportA, "}") + `,"labels_include_any":[{"id":7,"name":"driver-gitops-label-01"},{"id":9,"name":"theirs"}]}`
	for range 20 { // the pick is random
		r = run(map[string]any{"change": "label"})
		require.NoError(t, r.err)
		require.Regexp(t, `^POST hosts/10[12]/labels \{"labels":\["driver-gitops-label-01"\]\}$`, f.calls[0])
	}
	f.labels[ps.list[0].uuid], f.labels[ps.list[1].uuid] = `[{"id":7}]`, `[{"id":7}]`
	r = run(map[string]any{"change": "label"})
	require.NoError(t, r.err)
	assert.Regexp(t, `^DELETE hosts/10[12]/labels `, f.calls[0])

	_, err := newProbesChange(newParams(map[string]any{"change": "x"}))
	require.Error(t, err)
	v, err := newProbesChange(newParams(nil))
	require.NoError(t, err)
	require.ErrorContains(t, v.setup(t.Context(), &env{}), "-probe_fleets")
}

func TestHostCacheLeavesProbesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"hosts":[{"id":1,"uuid":"u1","hostname":"mac"},{"id":2,"uuid":"u2","hostname":"driver-probe-1"}]}`)
	}))
	t.Cleanup(srv.Close)
	c := &hostCache{api: newAPI(srv.URL, "tok", false, time.Second), logger: slog.New(slog.DiscardHandler)}
	require.NoError(t, c.refresh(t.Context()))
	assert.Len(t, c.pick(5, false), 1)
	assert.Equal(t, map[string]struct{}{"u1": {}}, c.uuids())
}

func TestGitopsLabelsReplaceUnknownHostsAndMoveProbes(t *testing.T) {
	repo := t.TempDir()
	hosts := &hostCache{}
	for i := range 40 {
		hosts.hosts = append(hosts.hosts, hostInfo{ID: uint(i + 1), UUID: fmt.Sprintf("uuid-%02d", i)}) //nolint:gosec // small test numbers
	}
	path := filepath.Join(repo, "labels/driver.yml")
	var b bytes.Buffer
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, "- name: driver-gitops-label-%02d\n  label_membership_type: manual\n  hosts: [uuid-01, replaced-1, replaced-2]\n", i)
	}
	writeFile(t, path, b.String())
	v, err := newGitopsApply(newParams(map[string]any{"repo": repo, "command": "true", "scripts": 0, "labels": 6, "label_hosts": 10, "label_change": 2}))
	require.NoError(t, err)
	g := v.(*gitopsApply)
	require.NoError(t, g.setup(t.Context(), &env{probes: newProbeHosts(nil, []string{"One", "Two"}, nil)}))
	require.Len(t, g.probes, 2)

	membership := func() (sizes []int, probes [2][]bool) {
		var ls []gitopsLabel
		require.NoError(t, yaml.Unmarshal([]byte(readFile(t, path)), &ls))
		require.Len(t, ls, 6)
		for _, l := range ls {
			n := 0
			for _, h := range l.Hosts {
				assert.NotContains(t, h, "replaced")
				if !slices.Contains(g.probes, h) {
					n++
				}
			}
			sizes = append(sizes, n)
			for i, p := range g.probes {
				probes[i] = append(probes[i], slices.Contains(l.Hosts, p))
			}
		}
		return sizes, probes
	}
	_, err = g.edit("t1", hosts)
	require.NoError(t, err)
	sizes, before := membership()
	assert.Equal(t, []int{10, 10, 10, 10, 10, 10}, sizes, "filled up again on the first run")
	assert.Equal(t, [2][]bool{{true, false, true, false, true, false}, {false, true, false, true, false, true}}, before)

	_, err = g.edit("t2", hosts)
	require.NoError(t, err)
	sizes, after := membership()
	assert.Equal(t, []int{10, 10, 10, 10, 10, 10}, sizes)
	for i := range after {
		changed := 0
		for j := range after[i] {
			if after[i][j] != before[i][j] {
				changed++
			}
		}
		assert.Equal(t, 2, changed, "label_change labels per probe host")
	}

	// A host list that came back short says nothing about the hosts it lacks.
	hosts.hosts = hosts.hosts[:3]
	_, err = g.edit("t3", hosts)
	require.NoError(t, err)
	sizes, _ = membership()
	for _, n := range sizes {
		assert.GreaterOrEqual(t, n, 8)
	}
}
