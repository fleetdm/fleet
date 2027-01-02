package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestParseRate(t *testing.T) {
	for in, perDay := range map[string]float64{"40/day": 40, "3/h": 72, "0.5/min": 720, "7/week": 1, "0/day": 0} {
		r, err := parseRate(in)
		require.NoError(t, err, in)
		assert.InDelta(t, perDay, r.perDay(), 1e-9, in)
	}
	for _, in := range []string{"40", "x/day", "-1/day", "3/fortnight"} {
		_, err := parseRate(in)
		assert.Error(t, err, in)
	}
}

func TestCurvesAverageOne(t *testing.T) {
	cs, err := curves(defaultCurveConfig())
	require.NoError(t, err)
	for name, c := range cs {
		var sum float64
		n := 0
		peak := 0.0
		// A week other than the reference one, to check the shape doesn't depend on it.
		start := time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC) // no DST switch: the nightly curve loses an hour on that night
		for ts := start; ts.Before(start.Add(7 * 24 * time.Hour)); ts = ts.Add(time.Minute) {
			f := c.factor(ts)
			sum += f
			n++
			peak = math.Max(peak, f)
		}
		assert.InDelta(t, 1, sum/float64(n), 0.03, name)
		assert.LessOrEqual(t, peak, c.max()+1e-9, name)
	}
}

func TestBusyHours(t *testing.T) {
	cfg := defaultCurveConfig()
	cs, err := curves(cfg)
	require.NoError(t, err)
	c, ok := cs["business_hours"]
	require.True(t, ok)
	ny, err := time.LoadLocation(cfg.Zones[0])
	require.NoError(t, err)
	wed := func(h int) time.Time { return time.Date(2026, 1, 7, h, 30, 0, 0, ny) }
	assert.Greater(t, c.factor(wed(10)), c.factor(wed(12)), "a busy hour runs hotter than a normal business hour")
	assert.Greater(t, c.factor(wed(12)), c.factor(wed(3)), "business hours run hotter than the night")
	sat := time.Date(2026, 1, 10, 10, 30, 0, 0, ny)
	assert.Less(t, c.factor(sat), c.factor(wed(12)), "weekends are quiet")
}

func TestRegionsSum(t *testing.T) {
	regions := []regionConfig{
		{Zones: []string{"America/New_York", "America/Los_Angeles"}},
		{Zones: []string{"Europe/Berlin"}},
		{Zones: []string{"Asia/Singapore"}, Weight: 0.5},
	}
	cfg := defaultCurveConfig()
	cfg.Regions = regions
	cs, err := curves(cfg)
	require.NoError(t, err)
	global, ok := cs["business_hours"]
	require.True(t, ok)

	single := make([]curve, len(regions))
	for i, r := range regions {
		one := defaultCurveConfig()
		one.Zones = r.Zones
		c, err := curves(one)
		require.NoError(t, err)
		b, ok := c["business_hours"]
		require.True(t, ok)
		single[i] = b
	}
	var sum float64
	n := 0
	start := time.Date(2026, 7, 6, 0, 0, 0, 0, time.UTC) // summer: the regions' clocks change on different dates
	for ts := start; ts.Before(start.Add(7 * 24 * time.Hour)); ts = ts.Add(time.Minute) {
		f := global.factor(ts)
		want := single[0].factor(ts) + single[1].factor(ts) + 0.5*single[2].factor(ts)
		require.InDelta(t, want, f, 1e-9, ts)
		require.LessOrEqual(t, f, global.max()+1e-9, ts)
		sum += f
		n++
	}
	assert.InDelta(t, 2.5, sum/float64(n), 0.05, "each region adds its weight to the weekly mean")

	// Nobody's business day is over: the quietest weekday hour stays well above a single region's night.
	wedNight := time.Date(2026, 7, 8, 3, 30, 0, 0, time.UTC) // 11:30 in Singapore, 05:30 in Berlin, 23:30 in New York
	assert.Greater(t, global.factor(wedNight), 2*single[0].factor(wedNight))

	cfg.Regions = []regionConfig{{}}
	_, err = curves(cfg)
	assert.Error(t, err, "a region needs zones")
}

func TestProfileLoads(t *testing.T) {
	prof, err := loadProfile("../profiles/large-fleet.yaml")
	require.NoError(t, err)
	cs, err := curves(prof.curveConfig())
	require.NoError(t, err)
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	r, err := parseRate("1/day")
	require.NoError(t, err)
	c, ok := cs["business_hours"]
	require.True(t, ok)
	perWeek := expected(r, c, start, start.Add(7*24*time.Hour))
	assert.InDelta(t, 7*float64(len(prof.Curve.Regions)), perWeek, 0.2,
		"the load tests' profile runs every rate in full in each region")
}

func TestNextArrivalMatchesExpected(t *testing.T) {
	cs, err := curves(defaultCurveConfig())
	require.NoError(t, err)
	r, err := parseRate("400/day")
	require.NoError(t, err)
	rng := newSeeded(1)
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	end := start.Add(28 * 24 * time.Hour)
	for _, name := range []string{"flat", "business_hours"} {
		c, ok := cs[name]
		require.True(t, ok)
		n := 0
		for ts := nextArrival(rng, start, r, c); ts.Before(end); ts = nextArrival(rng, ts, r, c) {
			n++
		}
		want := expected(r, c, start, end) // ~11,200; Poisson sd ~106
		assert.InDelta(t, want, float64(n), 4*math.Sqrt(want), name)
	}
	zero, err := parseRate("0/day")
	require.NoError(t, err)
	assert.True(t, nextArrival(rng, start, zero, flatCurve{}).After(end))
}

func TestLoadAndResolveScenarios(t *testing.T) {
	specs, checks, other, err := loadSpecs("../scenarios")
	require.NoError(t, err)
	assert.Empty(t, other)
	require.NotEmpty(t, specs)
	cs, err := curves(defaultCurveConfig())
	require.NoError(t, err)
	prof, err := loadProfile("")
	require.NoError(t, err)
	require.NoError(t, resolve(specs, prof, cs))
	for _, s := range specs {
		assert.Equal(t, "start", s.rateFrom, s.ID)
		assert.Positive(t, float64(s.rate), s.ID)
		assert.NotNil(t, s.verb, s.ID)
	}

	require.NotEmpty(t, checks)
	mcs, dropped, err := resolveChecks(checks, &metricSources{guard: &guard{}, aws: &awsSources{lt: "fleet-test"}, probes: &probeHosts{}})
	require.NoError(t, err)
	assert.Empty(t, dropped)
	assert.NotEmpty(t, mcs)
	// Without AWS, only the driver's own metrics stay.
	mcs, dropped, err = resolveChecks(checks, &metricSources{guard: &guard{}})
	require.NoError(t, err)
	assert.NotEmpty(t, dropped)
	for _, mc := range mcs {
		assert.Contains(t, []string{"healthz.p99", "hosts.online_drop"}, mc.metric)
	}
}

func TestBudgets(t *testing.T) {
	for _, c := range []struct {
		in     string
		unit   unit
		v      float64
		within bool
	}{
		{"<= 2s", unitSeconds, 2, true},
		{"<= 2s", unitSeconds, 2.01, false},
		{"< 500ms", unitSeconds, 0.4, true},
		{"< 60%", unitPercent, 60, false},
		{"== 0", unitCount, 0, true},
		{"== 0", unitCount, 1, false},
		{">= 10", unitCount, 12, true},
	} {
		b, err := parseBudget(c.in)
		require.NoError(t, err, c.in)
		assert.Equal(t, c.unit, b.unit, c.in)
		assert.Equal(t, c.within, b.within(c.v), "%s with %v", c.in, c.v)
	}
	for _, bad := range []string{"", "2s", "<= trailing_7d_p50 × 1.5", "< 2 parsecs"} {
		_, err := parseBudget(bad)
		require.Error(t, err, bad)
	}

	n, err := parseBreach("3 windows in a row")
	require.NoError(t, err)
	assert.Equal(t, 3, n)
}

type fakeSource struct{ vals []float64 }

func (s *fakeSource) lag() time.Duration { return 0 }

func (s *fakeSource) read(context.Context, time.Time, time.Time) (reading, error) {
	v := s.vals[0]
	s.vals = s.vals[1:]
	return reading{value: v}, nil
}

func TestCheckBreachTrips(t *testing.T) {
	var buf bytes.Buffer
	events := newEventLog("test", &buf)
	stop := filepath.Join(t.TempDir(), "STOP")
	g := &guard{stop: &fileMarker{path: stop}, events: events, logger: slog.New(slog.DiscardHandler), api: &api{}}
	b, err := parseBudget("< 60%")
	require.NoError(t, err)
	mc := &metricCheck{checkID: "C-X", metric: "fleet.memory.max", window: 5 * time.Minute, budget: b, breachN: 2, trip: true,
		src: &fakeSource{vals: []float64{70, 50, 70, 70}}}
	r := &checkRunner{checks: []*metricCheck{mc}, guard: g, events: events, logger: g.logger}
	now := time.Now()
	r.evaluate(t.Context(), mc, now) // breach 1
	r.evaluate(t.Context(), mc, now) // ok: the streak resets
	r.evaluate(t.Context(), mc, now) // breach 1
	assert.NoFileExists(t, stop)
	r.evaluate(t.Context(), mc, now) // breach 2: held, trips
	assert.FileExists(t, stop)

	var verdicts []string
	for line := range bytes.SplitSeq(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var e event
		require.NoError(t, json.Unmarshal(line, &e))
		if e.Kind == "check" {
			verdicts = append(verdicts, e.Verdict)
		}
	}
	assert.Equal(t, []string{"breach", "ok", "breach", "breach"}, verdicts)
}

func TestProfileRates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.yaml")
	require.NoError(t, os.WriteFile(path, []byte("growth: 1.5\nrates:\n  activity.live_query: 100/day\ncurve:\n  busy_x: 2\n"), 0o600))
	prof, err := loadProfile(path)
	require.NoError(t, err)
	r, ok, err := prof.rateFor("activity.live_query")
	require.NoError(t, err)
	require.True(t, ok)
	assert.InDelta(t, 150, r.perDay(), 1e-9)
	_, ok, err = prof.rateFor("activity.unknown")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.InDelta(t, 2.0, prof.curveConfig().BusyX, 1e-9)
	assert.Equal(t, defaultCurveConfig().Zones, prof.curveConfig().Zones)

	require.NoError(t, os.WriteFile(path, []byte("rates:\n  a: 1/day\nbogus: 1\n"), 0o600))
	_, err = loadProfile(path)
	assert.Error(t, err, "unknown keys are rejected")
}

func TestResolveErrors(t *testing.T) {
	cs, err := curves(defaultCurveConfig())
	require.NoError(t, err)
	prof, err := loadProfile("")
	require.NoError(t, err)
	base := func() *spec {
		return &spec{ID: "X", Kind: "action", Verb: "hosts.idp", Rate: rateSpec{Start: "1/day"}, Curve: "flat"}
	}
	cases := map[string]func(s *spec){
		"unknown verb":     func(s *spec) { s.Verb = "nope" },
		"unknown with key": func(s *spec) { s.With = map[string]any{"userz": 3} },
		"bad with type":    func(s *spec) { s.With = map[string]any{"users": "many"} },
		"unknown curve":    func(s *spec) { s.Curve = "weekends" },
		"no rate":          func(s *spec) { s.Rate = rateSpec{Profile: "activity.x"} },
		"bad share":        func(s *spec) { s.Rate.Share = 2 },
		"bad budget":       func(s *spec) { s.Check.Request.Took = "<= soon" },
	}
	for name, mod := range cases {
		s := base()
		mod(s)
		require.Error(t, resolve([]*spec{s}, prof, cs), name)
	}
	s := base()
	require.NoError(t, resolve([]*spec{s}, prof, cs))
}

func TestIntRange(t *testing.T) {
	p := newParams(map[string]any{"a": "1-50", "b": 7, "c": "50-1"})
	lo, hi, err := p.intRange("a", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, [2]int{1, 50}, [2]int{lo, hi})
	lo, hi, err = p.intRange("b", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, [2]int{7, 7}, [2]int{lo, hi})
	_, _, err = p.intRange("c", 0, 0)
	require.Error(t, err)
	lo, hi, err = p.intRange("missing", 2, 3)
	require.NoError(t, err)
	assert.Equal(t, [2]int{2, 3}, [2]int{lo, hi})
}

func TestGitopsEdits(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, s string) {
		p := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(s), 0o644))
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(repo, rel))
		require.NoError(t, err)
		return string(b)
	}
	write("lib/a/scripts/one.sh", "#!/bin/sh\necho hi")
	write("lib/a/apple/p.mobileconfig", "<?xml version=\"1.0\"?>\n<plist version=\"1.0\">\n<dict/>\n</plist>\n")
	write("fleets/a.yml", "name: A\nagent_options:\n  config:\n    options:\n      distributed_tls_max_attempts: 3\n")

	v, err := newGitopsApply(newParams(map[string]any{"repo": repo, "command": "true", "scripts": 1, "profiles": 1, "agent_options": 1}))
	require.NoError(t, err)
	g := v.(*gitopsApply)
	edits, err := g.edit("2026-01-01T00:00:00Z", nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"scripts": 1, "profiles": 1, "agent_options": 1}, edits)
	assert.Equal(t, "#!/bin/sh\necho hi\n# fleet-driver edit 2026-01-01T00:00:00Z\n", read("lib/a/scripts/one.sh"))
	assert.Contains(t, read("lib/a/apple/p.mobileconfig"), "<plist version=\"1.0\">\n<!-- fleet-driver edit 2026-01-01T00:00:00Z -->\n<dict/>")
	assert.Contains(t, read("fleets/a.yml"), "distributed_tls_max_attempts: 4\n")

	_, err = g.edit("2026-01-02T00:00:00Z", nil)
	require.NoError(t, err)
	assert.Equal(t, "#!/bin/sh\necho hi", read("lib/a/scripts/one.sh"), "with nothing left to change, the edit is undone")
	assert.NotContains(t, read("lib/a/apple/p.mobileconfig"), "fleet-driver edit")
	assert.Contains(t, read("fleets/a.yml"), "distributed_tls_max_attempts: 3\n", "the option alternates")

	require.NoError(t, v.setup(t.Context(), &env{}))
	r := v.run(t.Context(), &env{stateDir: t.TempDir()})
	require.NoError(t, r.err)
	assert.Equal(t, 200, r.status)
}

func TestGitopsLabels(t *testing.T) {
	repo := t.TempDir()
	hosts := &hostCache{}
	for i := range 50 {
		hosts.hosts = append(hosts.hosts, hostInfo{ID: uint(i + 1), UUID: fmt.Sprintf("uuid-%02d", i)}) //nolint:gosec // small test numbers
	}
	v, err := newGitopsApply(newParams(map[string]any{"repo": repo, "command": "true", "scripts": 0, "labels": 3, "label_hosts": 10, "label_change": 2}))
	require.NoError(t, err)
	g := v.(*gitopsApply)

	edits, err := g.edit("t1", hosts)
	require.NoError(t, err)
	assert.Equal(t, 3, edits["labels"])
	read := func() []gitopsLabel {
		b, err := os.ReadFile(filepath.Join(repo, "labels/driver.yml"))
		require.NoError(t, err)
		var ls []gitopsLabel
		require.NoError(t, yaml.Unmarshal(b, &ls))
		return ls
	}
	first := read()
	require.Len(t, first, 3)
	assert.Equal(t, "driver-gitops-label-01", first[0].Name)
	assert.Equal(t, "manual", first[0].LabelMembershipType)
	assert.Len(t, first[0].Hosts, 10)

	_, err = g.edit("t2", hosts)
	require.NoError(t, err)
	second := read()
	for i := range second {
		assert.Len(t, second[i].Hosts, 10, "two out, two in")
		assert.NotEqual(t, first[i].Hosts, second[i].Hosts)
	}
}

type fixedVerb struct {
	sleep time.Duration
	r     result
}

func (v fixedVerb) setup(context.Context, *env) error { return nil }

func (v fixedVerb) run(context.Context, *env) result {
	time.Sleep(v.sleep)
	return v.r
}

func TestRunOneBudgetUsesActionTime(t *testing.T) {
	var buf bytes.Buffer
	events := newEventLog("test", &buf)
	s := &spec{ID: "X", Verb: "x", budget: 50 * time.Millisecond}

	// Slow lookups, fast action: ok, and took_ms is the action's.
	s.verb = fixedVerb{sleep: 80 * time.Millisecond, r: result{status: 200, took: 10 * time.Millisecond}}
	runOne(t.Context(), s, &env{}, events)
	// No action time reported: the whole run counts.
	s.verb = fixedVerb{sleep: 80 * time.Millisecond, r: result{status: 200}}
	runOne(t.Context(), s, &env{}, events)

	var evs []event
	for line := range bytes.SplitSeq(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var e event
		require.NoError(t, json.Unmarshal(line, &e))
		evs = append(evs, e)
	}
	require.Len(t, evs, 2)
	assert.Equal(t, "ok", evs[0].Verdict)
	assert.EqualValues(t, 10, evs[0].TookMS)
	assert.GreaterOrEqual(t, evs[0].Detail["total_ms"], float64(80))
	assert.Equal(t, "slow", evs[1].Verdict)
	assert.GreaterOrEqual(t, evs[1].TookMS, int64(80))
}

func TestDerivePassword(t *testing.T) {
	a := derivePassword("0123456789abcdef", "driver-user-001@example.com")
	assert.Equal(t, a, derivePassword("0123456789abcdef", "driver-user-001@example.com"))
	assert.NotEqual(t, a, derivePassword("0123456789abcdef", "driver-user-002@example.com"))
	assert.NotEqual(t, a, derivePassword("0123456789abcdeX", "driver-user-001@example.com"))
	assert.GreaterOrEqual(t, len(a), 12)
	assert.LessOrEqual(t, len(a), 48)
}

func TestFileMarker(t *testing.T) {
	m := &fileMarker{path: filepath.Join(t.TempDir(), "STOP")}
	_, ok, err := m.get(t.Context())
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, m.create(t.Context(), "first"))
	require.NoError(t, m.create(t.Context(), "second")) // an existing marker keeps its reason
	line, ok, err := m.get(t.Context())
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "first", line)
}

func TestNetProbeAndOfflineActions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer srv.Close()
	assert.False(t, newNetProbe(srv.URL).offline(t.Context()), "any HTTP answer means online")
	dead := newNetProbe("http://127.0.0.1:1/")
	assert.True(t, dead.offline(t.Context()))
	assert.False(t, (*netProbe)(nil).offline(t.Context()))

	var buf bytes.Buffer
	events := newEventLog("test", &buf)
	g := &guard{events: events, logger: slog.New(slog.DiscardHandler), api: &api{}}
	s := &spec{ID: "X", Verb: "x", verb: fixedVerb{r: result{err: errors.New("dial tcp: no route to host")}}}
	for range brokenTrip {
		g.record(t.Context(), s.ID, runOne(t.Context(), s, &env{net: dead}, events))
	}
	assert.Empty(t, g.tripped, "no-response failures while offline don't trip")
	var e event
	require.NoError(t, json.Unmarshal(bytes.SplitN(buf.Bytes(), []byte("\n"), 2)[0], &e))
	assert.Equal(t, "skipped", e.Verdict)
	assert.Contains(t, e.Error, "driver offline")
}

func TestALB5xxPct(t *testing.T) {
	pct, ok := alb5xxPct(1000, 5, 5, 0)
	assert.True(t, ok)
	assert.InDelta(t, 1.0, pct, 1e-9)

	// No task registered: the ALB's 503s aren't in RequestCount (2026-11-30 deploy read 5561%).
	pct, ok = alb5xxPct(20, 0, 1112, 1100)
	assert.True(t, ok)
	assert.InDelta(t, 100*1112.0/1120, pct, 1e-9)

	pct, ok = alb5xxPct(0, 0, 300, 300)
	assert.True(t, ok, "a full outage reads 100%, not no data")
	assert.InDelta(t, 100.0, pct, 1e-9)

	_, ok = alb5xxPct(0, 0, 0, 0)
	assert.False(t, ok)
}

func TestCanLogInWaitsOutRateLimit(t *testing.T) {
	old := loginRateLimitWait
	loginRateLimitWait = time.Millisecond
	t.Cleanup(func() { loginRateLimitWait = old })

	var logins int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/latest/fleet/login" {
			return
		}
		logins++
		if logins <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	e := &env{api: newAPI(srv.URL, "", false, 5*time.Second)}
	ok, err := canLogIn(t.Context(), e, poolUser{Email: "driver-user-001@example.com", Password: "x"})
	require.NoError(t, err)
	assert.False(t, ok, "a 401 after the 429s means the password is wrong")
	assert.Equal(t, 3, logins)
}

func TestTripReasonNamesBrokenSpecs(t *testing.T) {
	var buf bytes.Buffer
	g := &guard{events: newEventLog("test", &buf), logger: slog.New(slog.DiscardHandler), api: &api{}}
	ok := result{status: 200}
	lq := result{err: errors.New("address must start with https://\nfor remote connections")}
	gw := result{status: 502, err: errors.New("POST /api/latest/fleet/spec/labels: 502")}
	for i := range brokenWindow {
		switch {
		case i < 2:
			g.record(t.Context(), "W-LABEL-01", gw)
		case i%2 == 0:
			g.record(t.Context(), "W-LIVEQ-01", lq)
		default:
			g.record(t.Context(), "W-IDP-01", ok)
		}
	}
	assert.Equal(t, "10 of the last 17 actions got a 5xx or no response "+
		"(W-LIVEQ-01 ×8: address must start with https:// for remote connections; "+
		"W-LABEL-01 ×2: POST /api/latest/fleet/spec/labels: 502)", g.tripped)
}

func TestTripWhilePausedAndResumeNotice(t *testing.T) {
	posts := make(chan string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		posts <- body["text"]
	}))
	defer srv.Close()
	next := func() string {
		select {
		case p := <-posts:
			return p
		case <-time.After(5 * time.Second):
			return ""
		}
	}

	var buf bytes.Buffer
	stop := filepath.Join(t.TempDir(), "STOP")
	g := &guard{stop: &fileMarker{path: stop}, notifyURL: srv.URL, events: newEventLog("test", &buf),
		logger: slog.New(slog.DiscardHandler), api: &api{base: "https://lt.example.com"}}

	// Someone pauses it for a redeploy, and healthz fails through it: no trip, no post, one warn.
	require.NoError(t, os.WriteFile(stop, []byte("redeploy\n"), 0o600))
	g.trip(t.Context(), "healthz failing")
	g.trip(t.Context(), "healthz failing")
	assert.Empty(t, g.tripped)
	require.NoError(t, os.Remove(stop))
	p, _ := g.paused(t.Context())
	assert.False(t, p)

	// A real trip posts, and the resume after it posts too.
	g.trip(t.Context(), "10 of the last 20 actions got a 5xx")
	assert.FileExists(t, stop)
	assert.Contains(t, next(), "tripped on https://lt.example.com: 10 of the last 20 actions got a 5xx")
	require.NoError(t, os.Remove(stop))
	p, _ = g.paused(t.Context())
	assert.False(t, p)
	assert.Contains(t, next(), "resumed: "+stop+" was removed")

	// A manual pause after that resumes without a post.
	require.NoError(t, os.WriteFile(stop, []byte("person\n"), 0o600))
	p, _ = g.paused(t.Context())
	assert.True(t, p)
	require.NoError(t, os.Remove(stop))
	p, _ = g.paused(t.Context())
	assert.False(t, p)
	select {
	case extra := <-posts:
		t.Fatalf("unexpected post: %s", extra)
	case <-time.After(300 * time.Millisecond):
	}

	var kinds []string
	for line := range bytes.SplitSeq(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var e event
		require.NoError(t, json.Unmarshal(line, &e))
		kinds = append(kinds, e.Kind)
	}
	assert.Equal(t, []string{"pause", "warn", "resume", "trip", "pause", "resume", "pause", "resume"}, kinds)
}

func TestAutoResumeAfterRecovery(t *testing.T) {
	posts := make(chan string, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		posts <- body["text"]
	}))
	defer srv.Close()
	next := func() string {
		select {
		case p := <-posts:
			return p
		case <-time.After(5 * time.Second):
			return ""
		}
	}

	var buf bytes.Buffer
	stop := filepath.Join(t.TempDir(), "STOP")
	g := &guard{stop: &fileMarker{path: stop}, notifyURL: srv.URL, events: newEventLog("test", &buf),
		logger: slog.New(slog.DiscardHandler), api: &api{base: "https://lt.example.com"},
		recoverAfter: 30 * time.Minute, maxTrips: 2}
	ctx := t.Context()
	healthyFor := func(d time.Duration) {
		g.mu.Lock()
		g.healthy = time.Now().Add(-d)
		g.mu.Unlock()
	}
	paused := func() bool { p, _ := g.paused(ctx); return p }

	// A trip says it will resume by itself, and does once Fleet has been healthy long enough.
	g.trip(ctx, "healthz failing")
	assert.Contains(t, next(), "resumes by itself once Fleet has been healthy for 30m0s (trip 1 of 2 allowed in 24 h)")
	g.maybeResume(ctx)
	assert.True(t, paused(), "not healthy since the trip")
	healthyFor(10 * time.Minute)
	g.maybeResume(ctx)
	assert.True(t, paused(), "not healthy long enough")
	healthyFor(time.Hour)
	g.unhealthy() // a tripping check over budget starts the healthy period again
	g.maybeResume(ctx)
	assert.True(t, paused())
	healthyFor(31 * time.Minute)
	g.maybeResume(ctx)
	assert.NoFileExists(t, stop)
	assert.False(t, paused())
	assert.Contains(t, next(), "resumed by itself: Fleet has been healthy for 30m0s")

	// Someone takes over the marker during a trip: it's theirs to remove.
	g.trip(ctx, "memory over budget")
	assert.Contains(t, next(), "trip 2 of 2")
	require.NoError(t, os.WriteFile(stop, []byte("andrey: looking into it\n"), 0o600))
	healthyFor(time.Hour)
	g.maybeResume(ctx)
	assert.FileExists(t, stop)
	assert.True(t, paused())
	require.NoError(t, os.Remove(stop))
	assert.False(t, paused())
	assert.Contains(t, next(), "resumed: "+stop+" was removed")

	// The person's resume starts the count over; one trip past the limit waits for a person.
	for i := 1; i <= 2; i++ {
		g.trip(ctx, "healthz failing")
		assert.Contains(t, next(), fmt.Sprintf("trip %d of 2", i))
		healthyFor(time.Hour)
		g.maybeResume(ctx)
		assert.False(t, paused())
		assert.Contains(t, next(), "resumed by itself")
	}
	g.trip(ctx, "healthz failing")
	assert.Contains(t, next(), "That's 3 trips in 24 h, so it stays paused until someone removes "+stop)
	healthyFor(time.Hour)
	g.maybeResume(ctx)
	assert.FileExists(t, stop)
	assert.True(t, paused())

	var auto int
	for line := range bytes.SplitSeq(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var e event
		require.NoError(t, json.Unmarshal(line, &e))
		if e.Kind == "resume" && e.Detail["auto"] == true {
			auto++
		}
	}
	assert.Equal(t, 3, auto)
}

// fakeECS answers the driver's ListTasks and DescribeTasks calls with tasks, one per page.
func fakeECS(t *testing.T, tasks []map[string]any) *awsSources {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DesiredStatus, NextToken, ServiceName string
			Tasks                                 []string
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out := map[string]any{}
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".ListTasks") {
			var arns []string
			for _, task := range tasks {
				if task["desiredStatus"] == in.DesiredStatus && (in.ServiceName == "" || task["group"] == "service:"+in.ServiceName) {
					arns = append(arns, task["taskArn"].(string))
				}
			}
			page, _ := strconv.Atoi(in.NextToken)
			if page < len(arns) {
				out["taskArns"] = arns[page : page+1]
			}
			if page+1 < len(arns) {
				out["nextToken"] = strconv.Itoa(page + 1)
			}
		} else {
			var found []map[string]any
			for _, task := range tasks {
				if slices.Contains(in.Tasks, task["taskArn"].(string)) {
					found = append(found, task)
				}
			}
			out["tasks"] = found
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return &awsSources{lt: "fleet-lt", ecs: ecs.New(ecs.Options{
		Region: "us-east-2", BaseEndpoint: aws.String(srv.URL), Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	})}
}

func TestOnlineDropExplained(t *testing.T) {
	now := time.Date(2026, 12, 24, 22, 38, 0, 0, time.UTC)
	const maintenance = "ECS is performing maintenance on the underlying infrastructure hosting the task"
	n := 0
	task := func(service, desired string, more map[string]any) map[string]any {
		n++
		out := map[string]any{"taskArn": fmt.Sprintf("arn:%d", n), "group": "service:" + service, "desiredStatus": desired}
		maps.Copy(out, more)
		return out
	}
	stopped := func(service, field string, ago time.Duration) map[string]any {
		return task(service, "STOPPED", map[string]any{
			field: now.Add(-ago).Unix(), "stoppedReason": "Service " + service + ": " + maintenance + ".\n",
		})
	}
	running := []map[string]any{task("fleet", "RUNNING", nil), task("fleet", "RUNNING", nil)}
	for i := range 5 {
		running = append(running, task(fmt.Sprintf("osquery_perf_%d", i), "RUNNING", nil))
	}
	explain := func(drop float64, tasks ...map[string]any) (string, float64) {
		s := &onlineDropSource{aws: fakeECS(t, slices.Concat(running, tasks))}
		b, err := parseBudget("< 5%")
		require.NoError(t, err)
		cause, upTo, err := s.explain(t.Context(), reading{value: drop}, b, now.Add(-time.Hour), now)
		require.NoError(t, err)
		return cause, upTo
	}

	// AWS replaced one of the five tasks: 2,000 of 10,000 hosts, and the count wobbles.
	cause, upTo := explain(21.294, stopped("osquery_perf_1", "stoppedAt", 9*time.Minute))
	assert.Equal(t, "1 of the 5 tasks that run the simulated hosts stopped: osquery_perf_1 9 min ago ("+maintenance+".)", cause)
	assert.InDelta(t, 25, upTo, 1e-9)
	cause, _ = explain(20, stopped("osquery_perf_1", "stoppingAt", 9*time.Minute))
	assert.Contains(t, cause, "osquery_perf_1 9 min ago", "a task still stopping counts")
	cause, upTo = explain(40, stopped("osquery_perf_2", "stoppedAt", 9*time.Minute), stopped("osquery_perf_1", "stoppedAt", 40*time.Minute))
	assert.Contains(t, cause, "2 of the 5 tasks")
	assert.InDelta(t, 45, upTo, 1e-9)

	// A crash loop is one task's hosts, however often it stopped, and the message stays short.
	loop := make([]map[string]any, 0, 50)
	for i := range 50 {
		loop = append(loop, stopped("osquery_perf_1", "stoppedAt", time.Duration(i+1)*time.Minute))
	}
	cause, _ = explain(20, loop...)
	assert.Contains(t, cause, "1 of the 5 tasks that run the simulated hosts stopped: osquery_perf_1 50 times, last 1 min ago")
	assert.Less(t, len(cause), 300)
	cause, _ = explain(40, loop...)
	assert.Empty(t, cause)

	// Fleet's own trouble stays Fleet's.
	cause, _ = explain(26, stopped("osquery_perf_1", "stoppedAt", 9*time.Minute))
	assert.Empty(t, cause, "more hosts are gone than the task runs")
	cause, _ = explain(20)
	assert.Empty(t, cause, "nothing stopped")
	cause, _ = explain(20, stopped("fleet", "stoppedAt", 9*time.Minute))
	assert.Empty(t, cause, "a Fleet task isn't a simulated-host task")
	cause, _ = explain(20, stopped("osquery_perf_1", "stoppedAt", 61*time.Minute))
	assert.Empty(t, cause, "stopped before the window")

	// Without -lt there's nothing to look at.
	cause, _, err := (&onlineDropSource{}).explain(t.Context(), reading{value: 20}, &budget{value: 5}, now.Add(-time.Hour), now)
	require.NoError(t, err)
	assert.Empty(t, cause)
}

// explainedSource is a fakeSource whose breaches the load test explains up to a value.
type explainedSource struct {
	fakeSource
	cause string
	upTo  float64
	err   error
}

func (s *explainedSource) explain(_ context.Context, rd reading, _ *budget, _, _ time.Time) (string, float64, error) {
	if s.err != nil || rd.value > s.upTo {
		return "", 0, s.err
	}
	return s.cause, s.upTo, nil
}

func TestTripsTheLoadTestCaused(t *testing.T) {
	const cause = "1 of the 5 tasks that run the simulated hosts stopped: osquery_perf_1 9 min ago"
	type rig struct {
		g      *guard
		r      *checkRunner
		stop   string
		next   func() string
		silent func()
	}
	setup := func(t *testing.T) *rig {
		posts := make(chan string, 20)
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			posts <- body["text"]
		}))
		t.Cleanup(srv.Close)
		stop := filepath.Join(t.TempDir(), "STOP")
		events := newEventLog("test", io.Discard)
		g := &guard{stop: &fileMarker{path: stop}, notifyURL: srv.URL, events: events, logger: slog.New(slog.DiscardHandler),
			api: &api{base: "https://lt.example.com"}, recoverAfter: 30 * time.Minute, maxTrips: 1}
		return &rig{g: g, r: &checkRunner{guard: g, events: events, logger: g.logger}, stop: stop,
			next: func() string {
				select {
				case p := <-posts:
					return p
				case <-time.After(5 * time.Second):
					return ""
				}
			},
			silent: func() {
				select {
				case p := <-posts:
					t.Errorf("unexpected post: %s", p)
				case <-time.After(100 * time.Millisecond):
				}
			},
		}
	}
	b, err := parseBudget("< 5%")
	require.NoError(t, err)
	check := func(src *explainedSource) *metricCheck {
		return &metricCheck{checkID: "C-HOST-04", metric: "hosts.online_drop", window: time.Hour, budget: b, breachN: 1, trip: true, src: src}
	}
	resume := func(t *testing.T, x *rig) {
		x.g.mu.Lock()
		x.g.healthy = time.Now().Add(-time.Hour)
		x.g.mu.Unlock()
		x.g.maybeResume(t.Context())
		assert.NoFileExists(t, x.stop)
		assert.Contains(t, x.next(), "resumed by itself")
	}

	t.Run("never counted", func(t *testing.T) {
		x := setup(t)
		for range 3 {
			x.r.evaluate(t.Context(), check(&explainedSource{fakeSource{vals: []float64{20.271}}, cause, 25, nil}), time.Now())
			text := x.next()
			assert.Contains(t, text, "This is the load test, not Fleet: "+cause)
			assert.Contains(t, text, "resumes by itself once Fleet has been healthy for 30m0s (it doesn't count toward the limit of 1 trips in 24 h)")
			assert.FileExists(t, x.stop)
			resume(t, x)
		}
		// They used up none of the limit. A cause that can't be read counts as Fleet's.
		x.g.trip(t.Context(), "healthz failing")
		text := x.next()
		assert.Contains(t, text, "trip 1 of 1 allowed in 24 h")
		assert.NotContains(t, text, "not Fleet")
		resume(t, x)
		x.r.evaluate(t.Context(), check(&explainedSource{fakeSource{vals: []float64{20.271}}, cause, 25, errors.New("access denied")}), time.Now())
		assert.Contains(t, x.next(), "That's 2 trips in 24 h, so it stays paused until someone removes "+x.stop)
	})

	t.Run("Fleet trips during the pause", func(t *testing.T) {
		x := setup(t)
		x.g.tripWithCause(t.Context(), "online drop", cause)
		assert.Contains(t, x.next(), "not Fleet")
		x.g.tripWithCause(t.Context(), "online drop", cause)
		x.silent()
		x.g.trip(t.Context(), "healthz failing")
		text := x.next()
		assert.Contains(t, text, "tripped on https://lt.example.com: healthz failing.")
		assert.Contains(t, text, "trip 1 of 1 allowed in 24 h")
		x.g.trip(t.Context(), "healthz failing")
		x.silent()
		resume(t, x)
		x.g.trip(t.Context(), "healthz failing")
		assert.Contains(t, x.next(), "That's 2 trips in 24 h", "the trip during the pause was counted")
	})

	t.Run("the drop outgrows the cause", func(t *testing.T) {
		x := setup(t)
		src := &explainedSource{fakeSource{vals: []float64{20, 23, 60, 61}}, cause, 25, nil}
		mc := check(src)
		x.r.evaluate(t.Context(), mc, time.Now())
		assert.Contains(t, x.next(), "not Fleet")
		src.upTo = 0 // ECS forgets a stopped task after an hour; what it explained stays explained
		x.r.evaluate(t.Context(), mc, time.Now())
		x.silent()
		x.r.evaluate(t.Context(), mc, time.Now())
		text := x.next()
		assert.Contains(t, text, "hosts.online_drop = 60")
		assert.Contains(t, text, "trip 1 of 1 allowed in 24 h")
		x.r.evaluate(t.Context(), mc, time.Now())
		x.silent()
	})

	t.Run("someone took over the marker", func(t *testing.T) {
		x := setup(t)
		x.g.tripWithCause(t.Context(), "online drop", cause)
		assert.Contains(t, x.next(), "not Fleet")
		require.NoError(t, os.WriteFile(x.stop, []byte("redeploy\n"), 0o600))
		x.g.trip(t.Context(), "healthz failing")
		x.silent()
		assert.Empty(t, x.g.trips)
	})
}

func TestGitopsMutations(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	write("fleets/a.yml", `name: A
policies:
  - name: scoped
    query: SELECT 1;
    labels_include_any: [Some label]
  - name: automated
    query: SELECT 2;
    run_script:
      path: ../lib/big/scripts/fix.sh
    install_software:
      hash_sha256: abc
  - name: patch
    type: patch
    fleet_maintained_app_slug: some/app
  - name: plain
    query: |
      SELECT 3
      FROM os_version;
reports:
  - name: r1
    query: SELECT * FROM osquery_info;
    interval: 3600
    logging: snapshot
software:
  packages:
    - hash_sha256: abc
      self_service: true
  fleet_maintained_apps:
    - slug: some/app
`)
	write("lib/big/scripts/fix.sh", "#!/bin/sh\necho fix\n")
	write("lib/big/apple/p.mobileconfig", "<plist version=\"1.0\">\n</plist>\n")
	hosts := &hostCache{}
	for i := range 20 {
		hosts.hosts = append(hosts.hosts, hostInfo{ID: uint(i + 1), UUID: fmt.Sprintf("uuid-%02d", i)}) //nolint:gosec // small test numbers
	}
	v, err := newGitopsApply(newParams(map[string]any{
		"repo": repo, "command": "true", "scripts": 0, "labels": 2, "label_hosts": 5,
		"policy_sql": 2, "policy_scope": 1, "policy_automation": 1, "report_edit": 1, "report_scope": 1, "software_scope": 1,
		"policy_pool": 3, "report_pool": 2, "script_pool": 2, "profile_pool": 1, "dynamic_labels": 2,
	}))
	require.NoError(t, err)
	g := v.(*gitopsApply)

	policy := func(d *fleetDoc, name string) *yaml.Node {
		for _, it := range listItems([]*fleetDoc{d}, "policies") {
			if it.name() == name {
				return it.node
			}
		}
		return nil
	}
	ownFiles := func(glob string) int {
		m, err := filepath.Glob(filepath.Join(repo, glob))
		require.NoError(t, err)
		n := 0
		for _, f := range m {
			if strings.HasPrefix(filepath.Base(f), poolFile) {
				n++
			}
		}
		return n
	}
	for i := range 40 {
		edits, err := g.edit(fmt.Sprintf("2026-12-07T21:%02d:00Z", i), hosts)
		require.NoError(t, err, i)
		d, err := loadFleetDoc(filepath.Join(repo, "fleets/a.yml"))
		require.NoError(t, err, "the fleet file stays valid YAML")

		patch := policy(d, "patch")
		require.NotNil(t, patch)
		assert.Nil(t, mapValue(patch, "query"), "patch policies are left alone")

		scoped := policy(d, "scoped")
		inc, exc := mapValue(scoped, "labels_include_any"), mapValue(scoped, "labels_exclude_any")
		assert.NotEqual(t, inc == nil, exc == nil, "the scope is flipped, never doubled or lost")

		st, err := g.loadState()
		require.NoError(t, err)
		auto := policy(d, "automated")
		_, kept := st.Detached["fleets/a.yml"]["automated"]
		assert.NotEqual(t, kept, mapValue(auto, "run_script") != nil, "the automation is either on the policy or kept")
		assert.Equal(t, mapValue(auto, "run_script") != nil, mapValue(auto, "install_software") != nil)
		assert.NotContains(t, scalarValue(mapValue(policy(d, "plain"), "query")), sqlMarkerText+sqlMarkerText, "one marker at most")

		own := 0
		for _, it := range listItems([]*fleetDoc{d}, "policies") {
			if strings.HasPrefix(it.name(), poolPolicy) {
				own++
			}
		}
		assert.LessOrEqual(t, own, 3, "policy pool")
		assert.LessOrEqual(t, ownFiles("lib/*/scripts/*"), 2, "script pool")
		assert.LessOrEqual(t, ownFiles("lib/*/apple/*"), 1, "profile pool")
		assert.Positive(t, edits["policy_sql"])
	}

	b, err := os.ReadFile(filepath.Join(repo, "labels/driver.yml"))
	require.NoError(t, err)
	var ls []gitopsLabel
	require.NoError(t, yaml.Unmarshal(b, &ls))
	dyn := 0
	for _, l := range ls {
		if l.LabelMembershipType == "dynamic" {
			dyn++
			assert.Contains(t, l.Query, "SELECT 1 FROM system_info")
			assert.Empty(t, l.Hosts)
		}
	}
	assert.Equal(t, 2, dyn, "dynamic label pool")
	assert.Equal(t, 2, ownFiles("lib/*/scripts/*"))

	// Turning the pools off deletes what they made.
	g.mut = gitopsMutations{}
	_, err = g.edit("2026-12-07T23:00:00Z", hosts)
	require.NoError(t, err)
	assert.Zero(t, ownFiles("lib/*/scripts/*"))
	assert.Zero(t, ownFiles("lib/*/apple/*"))
	d, err := loadFleetDoc(filepath.Join(repo, "fleets/a.yml"))
	require.NoError(t, err)
	for _, it := range listItems([]*fleetDoc{d}, "policies") {
		assert.False(t, strings.HasPrefix(it.name(), poolPolicy), it.name())
	}
}

// The repo must stay near the original however many runs it gets, or the load drifts away from what it describes.
func TestGitopsDriftLimit(t *testing.T) {
	const n, limit = 60, 6
	repo := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	var f strings.Builder
	f.WriteString("name: A\npolicies:\n")
	for i := range n {
		fmt.Fprintf(&f, "  - name: scoped %d\n    query: SELECT 1;\n    labels_%s_any: [Some label]\n", i, []string{"include", "exclude"}[i%2])
		fmt.Fprintf(&f, "  - name: automated %d\n    query: SELECT 1;\n    run_script:\n      path: fix.sh\n", i)
	}
	f.WriteString("reports:\n")
	for i := range n {
		fmt.Fprintf(&f, "  - name: report %d\n    query: SELECT 1;\n    interval: %d\n    discard_data: %t\n", i, 3600+i%2, i%3 == 0)
	}
	f.WriteString("software:\n  packages:\n")
	for i := range n {
		fmt.Fprintf(&f, "    - hash_sha256: h%d\n", i)
		// Half of the files come with a marker from an earlier driver: that's how they are in the original repo.
		script, profile := "", ""
		if i%2 == 0 {
			script, profile = "# fleet-driver edit 2026-11-01T00:00:00Z\n", "<!-- fleet-driver edit 2026-11-01T00:00:00Z -->\n"
		}
		write(fmt.Sprintf("lib/s%d/scripts/%d.sh", i%4, i), "#!/bin/sh\n"+script)
		write(fmt.Sprintf("lib/s%d/apple/%d.mobileconfig", i%4, i), "<plist version=\"1.0\">\n"+profile+"</plist>\n")
	}
	write("fleets/a.yml", f.String())
	v, err := newGitopsApply(newParams(map[string]any{
		"repo": repo, "command": "true", "scripts": 2, "profiles": 2, "labels": 2, "label_hosts": 1, "label_change": 1, "max_drift": limit,
		"policy_sql": 3, "policy_scope": 2, "policy_automation": 2, "report_edit": 3, "report_scope": 2, "software_scope": 2,
		"policy_pool": 3, "report_pool": 2,
	}))
	require.NoError(t, err)
	g := v.(*gitopsApply)
	hosts := &hostCache{hosts: []hostInfo{{ID: 1, UUID: "u1"}, {ID: 2, UUID: "u2"}}}

	// read returns every object's fields, so drift is measured on the files and not on the driver's own bookkeeping.
	read := func() map[string]map[string]string {
		out := map[string]map[string]string{}
		d, err := loadFleetDoc(filepath.Join(repo, "fleets/a.yml"))
		require.NoError(t, err)
		lists := append(listItems([]*fleetDoc{d}, "policies"), listItems([]*fleetDoc{d}, "reports")...)
		for _, it := range append(lists, listItems([]*fleetDoc{d}, "software", "packages")...) {
			name := it.name() + scalarValue(mapValue(it.node, "hash_sha256"))
			if strings.HasPrefix(name, poolPolicy) || strings.HasPrefix(name, poolReport) {
				assert.NotContains(t, scalarValue(mapValue(it.node, "query")), sqlMarkerText, "the pools' own objects aren't edited")
				continue
			}
			out[name] = map[string]string{}
			for i := 0; i+1 < len(it.node.Content); i += 2 {
				b, err := yaml.Marshal(it.node.Content[i+1])
				require.NoError(t, err)
				out[name][it.node.Content[i].Value] = string(b)
			}
		}
		files, err := filepath.Glob(filepath.Join(repo, "lib/*/*/*"))
		require.NoError(t, err)
		for _, p := range files {
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			out[filepath.Base(p)] = map[string]string{filepath.Ext(p): string(b)}
		}
		return out
	}
	orig := read()
	total, undone := map[string]int{}, 0
	for run := range 150 {
		edits, err := g.edit(fmt.Sprintf("2026-12-07T%02d:%02d:00Z", run/60, run%60), hosts)
		require.NoError(t, err)
		undone += edits["undone"]
		now, changed := read(), map[string]map[string]bool{}
		require.Len(t, now, len(orig))
		for name, was := range orig {
			kind, _, _ := strings.Cut(name, " ")
			for _, fields := range []map[string]string{was, now[name]} {
				for k := range fields {
					if was[k] != now[name][k] {
						what := kind + " " + strings.NewReplacer("include", "x", "exclude", "x").Replace(k)
						if strings.HasPrefix(k, ".") {
							what = k
						} else if strings.HasPrefix(kind, "h") {
							what = "software labels_x_any"
							require.Equal(t, "labels_exclude_any", k)
						}
						if changed[what] == nil {
							changed[what] = map[string]bool{}
						}
						changed[what][name] = true
					}
				}
			}
		}
		for what, names := range changed {
			require.LessOrEqual(t, len(names), limit, "%s after run %d", what, run)
			total[what] = max(total[what], len(names))
		}
	}
	assert.Positive(t, undone)
	for _, what := range []string{
		"scoped query", "scoped labels_x_any", "automated query", "automated run_script", "report query", "report interval",
		"report discard_data", "report labels_x_any", "software labels_x_any", ".sh", ".mobileconfig",
	} {
		assert.GreaterOrEqual(t, total[what], 2, "%s is still edited", what)
	}

	_, err = newGitopsApply(newParams(map[string]any{"repo": repo, "command": "true", "scripts": 7, "max_drift": 6}))
	require.ErrorContains(t, err, "max_drift 6: must be at least the largest edit count (7)")
}

func TestGitopsApplyErrors(t *testing.T) {
	const bad = `--- Ducks
[+] applied 200 policies
Error: error applying policies: server returned HTML instead of JSON response, body: <html>
<head><title>502 Bad Gateway</title></head>
<body>
<center><h1>502 Bad Gateway</h1></center>
</body>
</html>
 (API time: 1m43.544s)
`
	ok := "--- Pigeons\n[+] applying 502 policies\n" + strings.Repeat("[+] applied 100 policies\n", 50) + "[!] gitops succeeded\n"
	run := func(out string) result {
		repo := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(repo, "out"), []byte(out), 0o600))
		v, err := newGitopsApply(newParams(map[string]any{"repo": repo, "command": "cat out; exit 1", "scripts": 0}))
		require.NoError(t, err)
		return v.run(t.Context(), &env{})
	}

	r := run(bad + ok + "FAILED: [Ducks]\n")
	assert.Equal(t, 502, r.status, "the failure is found though another fleet's success ends the output")
	require.EqualError(t, r.err, "apply: exit status 1: [Ducks] Error: error applying policies: server returned HTML instead of JSON "+
		"response, body: 502 Bad Gateway 502 Bad Gateway (API time: 1m43.544s)")

	r = run("--- Geese\n[+] applied 1 fleet\nError: Couldn't edit \"x\": name is required\n" + ok + "FAILED: [Geese]\n")
	assert.Equal(t, 400, r.status, "502 in a count is not a gateway error")
	require.EqualError(t, r.err, "apply: exit status 1: [Geese] Error: Couldn't edit \"x\": name is required")

	r = run(bad + strings.ReplaceAll(bad, "Ducks", "Geese") + ok)
	assert.Contains(t, r.err.Error(), "[Ducks] Error: ")
	assert.Contains(t, r.err.Error(), "; [Geese] Error: ")

	r = run("--- Ducks\n" + strings.Repeat("Error: a long one\nmore of it\n", 200))
	assert.Less(t, len(r.err.Error()), 2*applyErrorMax)
	assert.Contains(t, r.err.Error(), "and 196 more")

	r = run("refusing to apply: secrets\n")
	assert.Equal(t, 400, r.status)
	require.EqualError(t, r.err, "apply: exit status 1: refusing to apply: secrets")
}

func TestBatchHostStaysUnderTheLimit(t *testing.T) {
	big, small := uint(1), uint(2)
	hosts := &hostCache{}
	add := func(n int, fleet *uint, platform, status string) {
		for range n {
			hosts.hosts = append(hosts.hosts, hostInfo{ID: uint(len(hosts.hosts) + 1), FleetID: fleet, Platform: platform, Status: status}) //nolint:gosec // small test numbers
		}
	}
	add(11, &big, "darwin", "online")
	add(10, &big, "windows", "online")
	add(3, &small, "darwin", "offline")
	add(1, &small, "darwin", "online")
	e := &env{hosts: hosts}

	h, ok := batchHost(e, hosts.hosts[0], 10)
	require.True(t, ok)
	assert.Equal(t, small, fleetOf(h), "another fleet's Mac")
	assert.Equal(t, "darwin", h.Platform)
	assert.Equal(t, "online", h.Status)

	win := hosts.hosts[11]
	h, ok = batchHost(e, win, 10)
	require.True(t, ok)
	assert.Equal(t, win.ID, h.ID, "at the limit, the host is kept")

	hosts.hosts = hosts.hosts[:21]
	_, ok = batchHost(e, hosts.hosts[0], 10)
	assert.False(t, ok)
}

func TestAPIReadPagesAndWholeList(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Path+"?"+r.URL.RawQuery)
		n := 3
		if r.URL.Query().Get("page") == "1" {
			n = 1
		}
		if r.URL.Query().Get("per_page") == "" {
			n = 7
		}
		rows := make([]map[string]any, n)
		for i := range rows {
			rows[i] = map[string]any{"cve": fmt.Sprintf("CVE-2026-%04d", i), "nested": []int{1, 2}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"count": n, "vulnerabilities": rows, "meta": map[string]any{"has_next_results": false}})
	}))
	defer srv.Close()
	e := &env{api: newAPI(srv.URL, "", false, 5*time.Second)}

	paged, err := newAPIRead(newParams(map[string]any{
		"paths": map[string]any{"/api/latest/fleet/vulnerabilities": "vulnerabilities"}, "per_page": 3,
	}))
	require.NoError(t, err)
	for _, want := range []struct{ page, rows int }{{0, 3}, {1, 1}, {0, 3}} {
		r := paged.run(t.Context(), e)
		require.NoError(t, r.err)
		assert.Equal(t, want.page, r.detail["page"])
		assert.Equal(t, want.rows, r.detail["rows"])
		assert.Positive(t, r.detail["bytes"])
	}
	require.Len(t, queries, 3)
	assert.Equal(t, "/api/latest/fleet/vulnerabilities?page=0&per_page=3", queries[0])

	busy := filepath.Join(t.TempDir(), "gitops.busy")
	t.Setenv("TEST_BUSY_FILE", busy)
	whole, err := newAPIRead(newParams(map[string]any{
		"paths":    map[string]any{"/api/latest/fleet/vulnerabilities": "vulnerabilities"},
		"per_page": 0, "skip_while": "${TEST_BUSY_FILE}",
	}))
	require.NoError(t, err)
	r := whole.run(t.Context(), e)
	require.NoError(t, r.err)
	assert.Equal(t, 7, r.detail["rows"])
	assert.NotContains(t, r.detail, "page")
	assert.Equal(t, "/api/latest/fleet/vulnerabilities?", queries[len(queries)-1])

	require.NoError(t, os.WriteFile(busy, nil, 0o600))
	assert.Equal(t, "gitops.busy is there (skip_while)", whole.run(t.Context(), e).skip)
}

func TestCountArray(t *testing.T) {
	for in, want := range map[string]int{
		`{"a":{"x":[1]},"rows":[{"b":[1,2]},{},"s",null],"z":1}`: 4,
		`{"rows":null}`: 0,
		`{"rows":[]}`:   0,
	} {
		n, err := countArray(json.NewDecoder(strings.NewReader(in)), "rows")
		require.NoError(t, err, in)
		assert.Equal(t, want, n, in)
	}
	for _, bad := range []string{`{"other":[1]}`, `[1]`, `{"rows":{}}`, `{"rows":[1,`} {
		_, err := countArray(json.NewDecoder(strings.NewReader(bad)), "rows")
		assert.Error(t, err, bad)
	}
}
