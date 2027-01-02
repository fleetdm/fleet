package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// probesChange changes what a probe host's config should be, through the two host-level routes no other verb is sure
// to take on a probe: its fleet, and its membership in a label that reports are scoped to. config.staleness then shows
// how long the host waits for the right config.
type probesChange struct {
	change string
	prefix string
}

func newProbesChange(p *params) (verb, error) {
	v := &probesChange{}
	var err error
	if v.change, err = p.str("change", "fleet"); err != nil {
		return nil, err
	}
	if v.change != "fleet" && v.change != "label" {
		return nil, fmt.Errorf("with.change %q: fleet or label", v.change)
	}
	if v.prefix, err = p.str("prefix", "driver-gitops-label-"); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *probesChange) setup(_ context.Context, e *env) error {
	if e.probes == nil {
		return errors.New("no probe hosts: set -probe_fleets")
	}
	return nil
}

func (v *probesChange) run(ctx context.Context, e *env) result {
	if v.change == "label" {
		return v.toggleLabel(ctx, e)
	}
	return v.swapFleets(ctx, e)
}

// swapFleets swaps the fleets of two probe hosts, so every fleet that had a probe keeps one. Two that ended up in one
// fleet (one enrolled again, or a move failed) go back to the fleets they enroll into.
func (v *probesChange) swapFleets(ctx context.Context, e *env) result {
	if len(e.probes.list) < 2 {
		return result{skip: "swapping fleets needs two probe hosts"}
	}
	i := randPerm(len(e.probes.list))
	a, b := e.probes.list[i[0]], e.probes.list[i[1]]
	detail := map[string]any{"probes": []string{a.name, b.name}}
	start := time.Now()
	ha, err := e.probes.state(ctx, a)
	if err != nil {
		return result{err: fmt.Errorf("lookup: %w", err), detail: detail}
	}
	hb, err := e.probes.state(ctx, b)
	if err != nil {
		return result{err: fmt.Errorf("lookup: %w", err), detail: detail}
	}
	var toA, toB uint
	if ha.FleetID != nil && hb.FleetID != nil && *ha.FleetID != *hb.FleetID {
		toA, toB = *hb.FleetID, *ha.FleetID
	} else {
		ids, err := e.probes.fleetIDs(ctx)
		if err != nil {
			return result{err: fmt.Errorf("lookup: %w", err), detail: detail}
		}
		toA, toB = ids[a.fleet], ids[b.fleet]
		detail["restored"] = true
	}
	detail["lookup_ms"] = time.Since(start).Milliseconds()
	if toA == toB || toA == 0 || toB == 0 {
		return result{skip: "the probe hosts don't have two fleets", detail: detail}
	}
	detail["fleets"] = []uint{toA, toB}
	start = time.Now()
	status, err := transferHost(ctx, e, ha.ID, toA)
	if err == nil {
		status, err = transferHost(ctx, e, hb.ID, toB)
	}
	return result{status: status, err: err, took: time.Since(start), detail: detail}
}

func transferHost(ctx context.Context, e *env, hostID, fleetID uint) (int, error) {
	return e.api.do(ctx, http.MethodPost, "/api/latest/fleet/hosts/transfer", nil,
		map[string]any{"fleet_id": fleetID, "hosts": []uint{hostID}}, nil)
}

// toggleLabel adds a probe host to, or removes it from, a driver label that scopes a report of its fleet. The next
// GitOps run puts the membership back to what its labels file says, which is one more change.
func (v *probesChange) toggleLabel(ctx context.Context, e *env) result {
	p := e.probes.list[randIntN(len(e.probes.list))]
	detail := map[string]any{"probe": p.name}
	start := time.Now()
	h, err := e.probes.state(ctx, p)
	if err != nil {
		return result{err: fmt.Errorf("lookup: %w", err), detail: detail}
	}
	reports, err := e.probes.reports(ctx, h.FleetID)
	if err != nil {
		return result{err: fmt.Errorf("lookup: %w", err), detail: detail}
	}
	detail["lookup_ms"] = time.Since(start).Milliseconds()
	var labels []fleet.LabelIdent
	for _, r := range reports {
		for _, l := range slices.Concat(r.LabelsIncludeAny, r.LabelsIncludeAll) {
			if strings.HasPrefix(l.LabelName, v.prefix) {
				labels = append(labels, l)
			}
		}
	}
	if len(labels) == 0 {
		return result{skip: "no report of the probe host's fleet is scoped to a driver label", detail: detail}
	}
	l := labels[randIntN(len(labels))]
	method, op := http.MethodPost, "add"
	if h.in(l) {
		method, op = http.MethodDelete, "remove"
	}
	detail["label"], detail["op"], detail["host_id"] = l.LabelName, op, h.ID
	start = time.Now()
	status, err := e.api.do(ctx, method, fmt.Sprintf("/api/latest/fleet/hosts/%d/labels", h.ID), nil,
		map[string][]string{"labels": {l.LabelName}}, nil)
	return result{status: status, err: err, took: time.Since(start), detail: detail}
}
