package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

// guard decides whether the workload runs. The stop marker pauses it (whoever wrote it: this driver, a watcher, a
// person), and the driver's own wires write it on a trip. Recovery is by hand: the workload resumes when someone
// removes the marker. Only Fleet's own symptoms trip; database load alone doesn't (it's watched elsewhere and at
// this population it's high through every vulnerabilities run). A wire that fires while someone else's marker is
// already there isn't a trip: whoever paused it (a redeploy, say) expects Fleet to look down.
type guard struct {
	stop      stopMarker // nil: no marker, trips pause until the driver restarts
	onTrip    string     // shell command run once per trip
	notifyURL string     // webhook (Slack incoming-webhook shape) told about each trip and the resume after it
	api       *api
	net       *netProbe
	events    *eventLog
	logger    *slog.Logger

	mu         sync.Mutex
	tripped    string
	isPaused   bool
	pausedAt   time.Time
	notified   string    // the trip reason the webhook was told about, so the resume is announced too
	suppressed bool      // a wire fired during this pause and was logged, not tripped
	markerErr  bool      // the last marker read failed (logged once)
	unmarked   bool      // a trip couldn't write the marker, so only a restart resumes
	recent     []outcome // the last actions' outcomes
	hzFails    int
	hz         []healthzReading // the last two hours, for the healthz.p99 check
}

// outcome is one action's result as the broken-actions wire sees it.
type outcome struct {
	broken bool // a 5xx or no response
	id     string
	err    string
}

type healthzReading struct {
	at   time.Time
	took time.Duration
	ok   bool
}

// healthzReadings returns the readings taken in [from, to).
func (g *guard) healthzReadings(from, to time.Time) []healthzReading {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []healthzReading
	for _, h := range g.hz {
		if !h.at.Before(from) && h.at.Before(to) {
			out = append(out, h)
		}
	}
	return out
}

const (
	brokenWindow = 20
	brokenTrip   = 10
	healthzEvery = time.Minute
	healthzSlow  = 2 * time.Second
	healthzTrip  = 3
)

// paused reports whether actions should be skipped now, and why. It writes pause and resume events on changes. A
// marker that can't be read keeps the last state.
func (g *guard) paused(ctx context.Context) (bool, string) {
	var line string
	var exists, readOK bool
	if g.stop != nil {
		var err error
		line, exists, err = g.stop.get(ctx)
		readOK = err == nil
		g.mu.Lock()
		if err != nil && !g.markerErr {
			g.logger.WarnContext(ctx, "can't read the stop marker, keeping the last state", "err", err)
		}
		g.markerErr = err != nil
		g.mu.Unlock()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	reason := ""
	switch {
	case g.stop != nil && !readOK && g.isPaused:
		return true, "stop marker unreadable, still paused"
	case exists:
		reason = "stop file: " + line
	case g.stop != nil && readOK && !g.unmarked:
		g.tripped = "" // the marker was removed: recovered by hand
	}
	if reason == "" && g.tripped != "" {
		reason = g.tripped
	}
	switch {
	case reason != "" && !g.isPaused:
		g.isPaused, g.pausedAt = true, time.Now()
		g.events.write(event{Kind: "pause", Error: reason})
	case reason == "" && g.isPaused:
		if g.notified != "" && g.notifyURL != "" {
			text := fmt.Sprintf("Load-test activity driver on %s resumed: %s was removed after a %s pause. It had tripped on: %s.",
				g.api.base, g.markerName(), time.Since(g.pausedAt).Round(time.Minute), g.notified)
			go g.notify(ctx, text)
		}
		g.isPaused, g.recent, g.hzFails, g.notified, g.suppressed = false, nil, 0, "", false
		g.events.write(event{Kind: "resume"})
	}
	return reason != "", reason
}

func (g *guard) markerName() string {
	if g.stop == nil {
		return "(none: restart the driver to resume)"
	}
	return g.stop.String()
}

// record counts an action's outcome toward the broken-actions wire.
func (g *guard) record(ctx context.Context, id string, r result) {
	if r.offline {
		return
	}
	o := outcome{broken: r.err != nil && (r.status == 0 || r.status >= 500) && ctx.Err() == nil, id: id}
	if o.broken {
		o.err = r.err.Error()
	}
	g.mu.Lock()
	g.recent = append(g.recent, o)
	if len(g.recent) > brokenWindow {
		g.recent = g.recent[1:]
	}
	n := 0
	for _, o := range g.recent {
		if o.broken {
			n++
		}
	}
	reason := fmt.Sprintf("%d of the last %d actions got a 5xx or no response (%s)", n, len(g.recent), brokenSummary(g.recent))
	g.mu.Unlock()
	if n >= brokenTrip {
		g.trip(ctx, reason)
	}
}

// brokenSummary names the specs behind the broken outcomes, most first, each with its last error, so a trip message
// says what failed without anyone opening the logs.
func brokenSummary(outcomes []outcome) string {
	type spec struct {
		id      string
		n       int
		lastErr string
	}
	var specs []*spec
	byID := map[string]*spec{}
	for _, o := range outcomes {
		if !o.broken {
			continue
		}
		s := byID[o.id]
		if s == nil {
			s = &spec{id: o.id}
			byID[o.id] = s
			specs = append(specs, s)
		}
		s.n++
		s.lastErr = o.err
	}
	slices.SortStableFunc(specs, func(a, b *spec) int { return b.n - a.n })
	parts := make([]string, 0, len(specs))
	for _, s := range specs {
		e := strings.Join(strings.Fields(s.lastErr), " ")
		if r := []rune(e); len(r) > 120 {
			e = string(r[:120]) + "…"
		}
		parts = append(parts, fmt.Sprintf("%s ×%d: %s", s.id, s.n, e))
	}
	return strings.Join(parts, "; ")
}

// watchHealthz trips after healthzTrip readings in a row that fail or take healthzSlow or longer. A reading that got
// no response while this machine has no network doesn't count, and neither does the streak from before a sleep.
func (g *guard) watchHealthz(ctx context.Context) {
	t := time.NewTicker(healthzEvery)
	defer t.Stop()
	last := time.Now()
	offline := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if gap := wallSince(last); gap > 3*healthzEvery {
			g.mu.Lock()
			g.hzFails = 0
			g.mu.Unlock()
			g.events.write(event{Kind: "warn", Error: fmt.Sprintf("driver was suspended for %s (the machine slept?)", gap.Round(time.Second))})
		}
		last = time.Now()
		hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		start := time.Now()
		status, err := g.api.doAs(hctx, "", http.MethodGet, "/healthz", nil, nil, nil)
		took := time.Since(start)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil && status == 0 && g.net.offline(ctx) {
			if !offline {
				g.events.write(event{Kind: "warn", Error: "driver offline: no network, healthz not counted: " + err.Error()})
			}
			offline = true
			continue
		}
		if offline {
			g.events.write(event{Kind: "warn", Error: "driver back online"})
			offline = false
		}
		g.mu.Lock()
		g.hz = append(g.hz, healthzReading{at: start, took: took, ok: err == nil && status == http.StatusOK})
		g.hz = slices.DeleteFunc(g.hz, func(h healthzReading) bool { return time.Since(h.at) > 2*time.Hour })
		if err != nil || status != http.StatusOK || took >= healthzSlow {
			g.hzFails++
		} else {
			g.hzFails = 0
		}
		fails := g.hzFails
		g.mu.Unlock()
		if fails >= healthzTrip {
			g.trip(ctx, fmt.Sprintf("healthz failing or >= %s %d times in a row (last: %d in %s)", healthzSlow, fails, status, took.Round(time.Millisecond)))
		}
	}
}

func (g *guard) trip(ctx context.Context, reason string) {
	paused, why := g.paused(ctx)
	g.mu.Lock()
	if g.tripped != "" {
		g.mu.Unlock()
		return
	}
	if paused {
		first := !g.suppressed
		g.suppressed = true
		g.mu.Unlock()
		if first {
			g.events.write(event{Kind: "warn", Error: fmt.Sprintf("not tripping, already paused (%s): %s", why, reason)})
		}
		return
	}
	g.tripped = reason
	g.mu.Unlock()

	g.events.write(event{Kind: "trip", Error: reason})
	if g.stop != nil {
		line := fmt.Sprintf("%s driver: %s", time.Now().UTC().Format("2006-01-02T15:04Z"), reason)
		if err := g.stop.create(ctx, line); err != nil {
			g.logger.ErrorContext(ctx, "write the stop marker; the workload stays paused until the driver restarts", "err", err)
			g.mu.Lock()
			g.unmarked = true
			g.mu.Unlock()
		}
	}
	g.paused(ctx) // record the pause now, so its length and the resume after it are measured from the trip
	where := g.markerName()
	g.logger.ErrorContext(ctx, "trip: workload paused until the stop marker is removed", "reason", reason, "stop_marker", where)
	if g.onTrip != "" {
		go g.runOnTrip(ctx, reason)
	}
	if g.notifyURL != "" {
		g.mu.Lock()
		g.notified = reason
		g.mu.Unlock()
		go g.notify(ctx, fmt.Sprintf("Load-test activity driver tripped on %s: %s. The workload is paused until %s is removed.",
			g.api.base, reason, where))
	}
}

// notify posts text to a webhook that takes {"text": ...} (a Slack incoming webhook).
func (g *guard) notify(ctx context.Context, text string) {
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(nctx, http.MethodPost, g.notifyURL, bytes.NewReader(mustJSON(map[string]string{"text": text})))
	if err != nil {
		g.logger.ErrorContext(ctx, "notification", "err", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := fleethttp.NewClient(fleethttp.WithTimeout(30 * time.Second)).Do(req) //nolint:gosec // the operator's own webhook
	if err != nil {
		g.logger.ErrorContext(ctx, "notification", "err", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		g.logger.ErrorContext(ctx, "notification", "status", resp.StatusCode)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// runOnTrip runs the operator's command once (evidence capture, a notification), with the reason in its env.
func (g *guard) runOnTrip(ctx context.Context, reason string) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, "/bin/sh", "-c", g.onTrip) //nolint:gosec // the operator's own --on_trip command
	cmd.Env = append(os.Environ(), "DRIVER_TRIP_REASON="+reason)
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.logger.ErrorContext(ctx, "on_trip command failed", "err", err, "output", strings.TrimSpace(string(out)))
		return
	}
	g.logger.InfoContext(ctx, "on_trip command done")
}
