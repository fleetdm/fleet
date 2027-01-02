package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"time"
)

// sameFleet returns up to n online hosts in first's fleet, first included, that ok accepts.
func sameFleet(e *env, first hostInfo, n int, ok func(hostInfo) bool) []hostInfo {
	out := []hostInfo{first}
	for _, h := range e.hosts.pick(10*n+50, true) {
		if len(out) >= n {
			break
		}
		if h.ID != first.ID && fleetOf(h) == fleetOf(first) && ok(h) {
			out = append(out, h)
		}
	}
	return out
}

func fleetOf(h hostInfo) uint {
	if h.FleetID == nil {
		return 0
	}
	return *h.FleetID
}

// softwareInstall is an admin pushing a package to a few hosts from their host pages
// (POST /hosts/{id}/software/{title_id}/install, one per host): a title that's available to the first host and not
// installed there, then the same title on other online hosts of its fleet and platform. A host that refuses it (out
// of scope, already pending) is counted, not an error.
type softwareInstall struct {
	min, max int
	tries    int
}

func newSoftwareInstall(p *params) (verb, error) {
	lo, hi, err := p.intRange("hosts", 1, 20)
	if err != nil {
		return nil, err
	}
	n, err := p.integer("tries", 10)
	if err != nil {
		return nil, err
	}
	if n < 1 {
		return nil, fmt.Errorf("with.tries %d", n)
	}
	return &softwareInstall{min: lo, max: hi, tries: n}, nil
}

func (v *softwareInstall) setup(context.Context, *env) error { return nil }

func (v *softwareInstall) run(ctx context.Context, e *env) result {
	var look lookups
	for _, h := range e.hosts.pick(v.tries, true) {
		var resp struct {
			Software []struct {
				ID              uint      `json:"id"`
				Status          *string   `json:"status"`
				SoftwarePackage *struct{} `json:"software_package"`
			} `json:"software"`
		}
		q := url.Values{"available_for_install": {"true"}, "per_page": {"100"}}
		status, err := look.do(ctx, e, http.MethodGet, fmt.Sprintf("/api/latest/fleet/hosts/%d/software", h.ID), q, &resp)
		if err != nil {
			return look.failed(status, err, map[string]any{"host_id": h.ID})
		}
		var missing []uint
		for _, s := range resp.Software {
			if s.SoftwarePackage != nil && (s.Status == nil || *s.Status == "failed_install" || *s.Status == "failed_uninstall") {
				missing = append(missing, s.ID)
			}
		}
		if len(missing) == 0 {
			continue
		}
		title := missing[randIntN(len(missing))]
		targets := sameFleet(e, h, v.min+randIntN(v.max-v.min+1), func(t hostInfo) bool { return t.Platform == h.Platform })
		var worst int
		var worstErr error
		var slowest time.Duration
		accepted, refused := 0, 0
		for _, t := range targets {
			start := time.Now()
			st, err := e.api.do(ctx, http.MethodPost, fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", t.ID, title), nil, nil, nil)
			slowest = max(slowest, time.Since(start))
			switch {
			case err == nil:
				accepted++
			case st >= 400 && st < 500:
				refused++
			default:
				worst, worstErr = st, err
			}
			if ctx.Err() != nil {
				break
			}
		}
		detail := map[string]any{"title_id": title, "fleet_id": fleetOf(h), "hosts": len(targets), "accepted": accepted, "refused": refused}
		if worstErr != nil {
			return look.result(worst, worstErr, slowest, detail)
		}
		if accepted == 0 {
			r := look.skipped(fmt.Sprintf("every target refused title %d", title))
			r.detail = detail
			return r
		}
		return look.result(http.StatusAccepted, nil, slowest, detail)
	}
	return look.skipped(fmt.Sprintf("no missing package on %d online hosts", v.tries))
}

// scriptsRun is an admin running one of a fleet's saved scripts in a batch (POST /scripts/run/batch): on a few
// selected hosts, or on every host of the fleet in the platform's built-in label (macOS for .sh, MS Windows for
// .ps1), as the hosts page's "run script" does. A label batch stays off fleets with more such hosts than Fleet takes.
type scriptsRun struct {
	target   string // hosts or label
	min, max int
}

func newScriptsRun(p *params) (verb, error) {
	target, err := p.str("target", "hosts")
	if err != nil {
		return nil, err
	}
	if target != "hosts" && target != "label" {
		return nil, fmt.Errorf("with.target %q: hosts or label", target)
	}
	lo, hi, err := p.intRange("hosts", 1, 20)
	if err != nil {
		return nil, err
	}
	return &scriptsRun{target: target, min: lo, max: hi}, nil
}

func (v *scriptsRun) setup(context.Context, *env) error { return nil }

// maxBatchHosts is Fleet's limit for one script batch: more hosts get a 422 too_many_hosts.
const maxBatchHosts = 5000

// batchHost returns h, or an online host of the same platform in another fleet when h's fleet has more than limit
// hosts of that platform.
func batchHost(e *env, h hostInfo, limit int) (hostInfo, bool) {
	all := e.hosts.pick(math.MaxInt, false)
	count := map[uint]int{}
	for _, x := range all {
		if x.Platform == h.Platform {
			count[fleetOf(x)]++
		}
	}
	if count[fleetOf(h)] <= limit {
		return h, true
	}
	for _, x := range all {
		if x.Platform == h.Platform && x.Status == "online" && count[fleetOf(x)] <= limit {
			return x, true
		}
	}
	return h, false
}

// scriptPlatform says which hosts can run a script, from its extension.
func scriptPlatform(name string) (ok func(hostInfo) bool, label string) {
	if path.Ext(name) == ".ps1" {
		return func(h hostInfo) bool { return h.Platform == "windows" }, "MS Windows"
	}
	return func(h hostInfo) bool { return h.Platform == "darwin" }, "macOS"
}

func (v *scriptsRun) run(ctx context.Context, e *env) result {
	var look lookups
	hs := e.hosts.pick(1, true)
	if len(hs) == 0 {
		return look.skipped("no online hosts")
	}
	h := hs[0]
	if v.target == "label" {
		var ok bool
		if h, ok = batchHost(e, h, maxBatchHosts); !ok {
			return look.skipped(fmt.Sprintf("no fleet with online %s hosts has at most %d of them", h.Platform, maxBatchHosts))
		}
	}
	var scripts struct {
		Scripts []struct {
			ID   uint   `json:"id"`
			Name string `json:"name"`
		} `json:"scripts"`
	}
	q := url.Values{"fleet_id": {strconv.FormatUint(uint64(fleetOf(h)), 10)}, "per_page": {"100"}}
	status, err := look.do(ctx, e, http.MethodGet, "/api/latest/fleet/scripts", q, &scripts)
	if err != nil {
		return look.failed(status, err, map[string]any{"fleet_id": fleetOf(h)})
	}
	var usable []int
	for i, s := range scripts.Scripts {
		if ok, _ := scriptPlatform(s.Name); ok(h) {
			usable = append(usable, i)
		}
	}
	if len(usable) == 0 {
		return look.skipped(fmt.Sprintf("no %s script in fleet %d", h.Platform, fleetOf(h)))
	}
	s := scripts.Scripts[usable[randIntN(len(usable))]]
	ok, labelName := scriptPlatform(s.Name)
	body := map[string]any{"script_id": s.ID}
	detail := map[string]any{"script_id": s.ID, "fleet_id": fleetOf(h), "target": v.target}
	if v.target == "hosts" {
		var ids []uint
		for _, t := range sameFleet(e, h, v.min+randIntN(v.max-v.min+1), ok) {
			ids = append(ids, t.ID)
		}
		body["host_ids"], detail["hosts"] = ids, len(ids)
	} else {
		id, st, err := labelID(ctx, e, &look, labelName)
		if err != nil {
			return look.failed(st, err, detail)
		}
		body["filters"] = map[string]any{"fleet_id": fleetOf(h), "label_id": id}
		detail["label"] = labelName
	}
	var resp struct {
		BatchExecutionID string `json:"batch_execution_id"`
	}
	start := time.Now()
	status, err = e.api.do(ctx, http.MethodPost, "/api/latest/fleet/scripts/run/batch", nil, body, &resp)
	detail["batch"] = resp.BatchExecutionID
	return look.result(status, err, time.Since(start), detail)
}

// labelID finds a label's ID by name (GET /labels/id?name= isn't in every version, so it reads the summary).
func labelID(ctx context.Context, e *env, look *lookups, name string) (uint, int, error) {
	var resp struct {
		Labels []struct {
			ID   uint   `json:"id"`
			Name string `json:"name"`
		} `json:"labels"`
	}
	status, err := look.do(ctx, e, http.MethodGet, "/api/latest/fleet/labels/summary", nil, &resp)
	if err != nil {
		return 0, status, err
	}
	for _, l := range resp.Labels {
		if l.Name == name {
			return l.ID, status, nil
		}
	}
	return 0, status, errors.New("no label named " + name)
}

// hostsRefetch asks one online host to refetch its vitals (POST /hosts/{id}/refetch), the host page's Refetch.
type hostsRefetch struct{}

func newHostsRefetch(*params) (verb, error) { return &hostsRefetch{}, nil }

func (v *hostsRefetch) setup(context.Context, *env) error { return nil }

func (v *hostsRefetch) run(ctx context.Context, e *env) result {
	hs := e.hosts.pick(1, true)
	if len(hs) == 0 {
		return result{skip: "no online hosts"}
	}
	status, err := e.api.do(ctx, http.MethodPost, fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", hs[0].ID), nil, nil, nil)
	return result{status: status, err: err, detail: map[string]any{"host_id": hs[0].ID}}
}
