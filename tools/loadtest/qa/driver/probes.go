package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// probePrefix starts the hostnames of the driver's own hosts. The other verbs leave them alone.
const probePrefix = "driver-probe-"

const liveQueryPrefix = "fleet_distributed_query_"

// probeHosts are a few osquery hosts the driver enrolls to see what Fleet serves an agent. They ask for their config
// the way osquery does: they send back the ETag of the config they hold, and keep that config when Fleet answers that
// it's unchanged. The simulated hosts can't be used for this, their node keys stay in osquery-perf.
//
// They answer live queries, because enrolling makes them online members of "All Hosts", and nothing else.
type probeHosts struct {
	api    *api
	logger *slog.Logger
	list   []*probe
}

type probe struct {
	name  string
	uuid  string
	fleet string // the fleet it enrolls into

	// nodeKey has its own lock, because live queries need it while a slow check holds mu.
	keyMu   sync.Mutex
	nodeKey string

	mu         sync.Mutex
	enrolledAt time.Time
	etag       string
	served     map[string]string    // the config it holds, by item
	since      map[string]time.Time // when a missing item value was first noticed
	right      map[string]string    // the item values that matched the API at the last comparison
}

func newProbeHosts(a *api, fleets []string, logger *slog.Logger) *probeHosts {
	ps := &probeHosts{api: a, logger: logger}
	for i, f := range fleets {
		name := fmt.Sprintf("%s%d", probePrefix, i+1)
		// The same UUID on every start, so a restarted driver takes over its hosts instead of adding more.
		id := uuid.NewSHA1(uuid.NameSpaceDNS, []byte(name)).String()
		ps.list = append(ps.list, &probe{name: name, uuid: id, fleet: f})
	}
	return ps
}

func (p *probe) key() string {
	p.keyMu.Lock()
	defer p.keyMu.Unlock()
	return p.nodeKey
}

func (p *probe) setKey(key string) {
	p.keyMu.Lock()
	defer p.keyMu.Unlock()
	p.nodeKey = key
}

func (ps *probeHosts) uuids() []string {
	if ps == nil {
		return nil
	}
	out := make([]string, 0, len(ps.list))
	for _, p := range ps.list {
		out = append(out, p.uuid)
	}
	return out
}

// osquery calls an agent endpoint, which authenticates by the node key or the enroll secret in the body.
func (ps *probeHosts) osquery(ctx context.Context, path string, body, out any) (int, error) {
	return ps.api.doAs(ctx, "", http.MethodPost, "/api/osquery/"+path, nil, body, out)
}

func (ps *probeHosts) fleetIDs(ctx context.Context) (map[string]uint, error) {
	var fleets struct {
		Fleets []struct {
			ID   uint   `json:"id"`
			Name string `json:"name"`
		} `json:"fleets"`
	}
	if _, err := ps.api.do(ctx, http.MethodGet, "/api/latest/fleet/fleets", nil, nil, &fleets); err != nil {
		return nil, err
	}
	ids := make(map[string]uint, len(fleets.Fleets))
	for _, f := range fleets.Fleets {
		ids[f.Name] = f.ID
	}
	return ids, nil
}

func (ps *probeHosts) enroll(ctx context.Context, p *probe) error {
	ids, err := ps.fleetIDs(ctx)
	if err != nil {
		return err
	}
	id := ids[p.fleet]
	if id == 0 {
		return fmt.Errorf("no fleet %q", p.fleet)
	}
	var secrets struct {
		Secrets []struct {
			Secret string `json:"secret"`
		} `json:"secrets"`
	}
	if _, err := ps.api.do(ctx, http.MethodGet, fmt.Sprintf("/api/latest/fleet/fleets/%d/secrets", id), nil, nil, &secrets); err != nil {
		return err
	}
	if len(secrets.Secrets) == 0 {
		return fmt.Errorf("fleet %q has no enroll secret", p.fleet)
	}
	var resp struct {
		NodeKey string `json:"node_key"`
	}
	// Linux: with MDM on, Fleet can refuse a shared secret from Apple, Windows and Android hosts.
	body := map[string]any{
		"enroll_secret": secrets.Secrets[0].Secret, "host_identifier": p.uuid,
		"host_details": map[string]any{
			"os_version": map[string]string{
				"name": "Ubuntu", "version": "24.04.1 LTS", "major": "24", "minor": "4", "patch": "0", "build": "",
				"platform": "ubuntu", "platform_like": "debian", "codename": "noble",
			},
			"osquery_info": map[string]string{"version": "5.19.0", "uuid": p.uuid, "instance_id": p.uuid},
			"system_info": map[string]string{
				"hostname": p.name, "computer_name": p.name, "uuid": p.uuid, "hardware_serial": strings.ToUpper(p.name),
				"hardware_vendor": "Fleet", "hardware_model": "activity driver", "hardware_version": "1", "cpu_type": "x86_64",
				"cpu_subtype": "", "cpu_brand": "driver", "cpu_physical_cores": "1", "cpu_logical_cores": "1", "physical_memory": "1073741824",
			},
		},
	}
	if _, err := ps.osquery(ctx, "enroll", body, &resp); err != nil {
		return err
	}
	if resp.NodeKey == "" {
		return errors.New("enroll: no node key in the response")
	}
	p.setKey(resp.NodeKey)
	p.enrolledAt, p.etag = time.Now(), "" // like osquery, it keeps the config it holds until it gets the next one
	ps.logger.InfoContext(ctx, "probe host enrolled", "host", p.name, "fleet", p.fleet)
	return nil
}

// poll asks for the config as osquery does and reports whether Fleet answered that it's unchanged.
func (ps *probeHosts) poll(ctx context.Context, p *probe) (unchanged bool, err error) {
	var cfg map[string]json.RawMessage
	status, err := ps.osquery(ctx, "config", map[string]string{"node_key": p.key(), "etag": p.etag}, &cfg)
	if err != nil {
		// A replica can lag behind an enrollment, so a new key gets a while before the host enrolls again.
		if status == http.StatusUnauthorized && time.Since(p.enrolledAt) > 90*time.Second {
			p.setKey("")
		}
		return false, err
	}
	var etag string
	if raw, ok := cfg["etag"]; ok {
		if err := json.Unmarshal(raw, &etag); err != nil {
			return false, fmt.Errorf("config etag: %w", err)
		}
	}
	if etag == "ok" && len(cfg) == 1 {
		if p.etag == "" {
			return false, errors.New(`config: "unchanged" for a host that holds no config`)
		}
		return true, nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return false, err
	}
	served, err := configItems(raw, nil)
	if err != nil {
		return false, err
	}
	p.etag, p.served = etag, served
	return false, nil
}

// configItems splits a config into what can go stale on its own: the agent options, and each scheduled report. packs
// replace the config's own packs unless there are none, as when Fleet builds a config.
func configItems(config json.RawMessage, packs map[string]fleet.PackContent) (map[string]string, error) {
	var opts map[string]any
	if len(config) > 0 {
		if err := json.Unmarshal(config, &opts); err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
		if len(packs) == 0 && opts["packs"] != nil {
			var own struct {
				Packs map[string]fleet.PackContent `json:"packs"`
			}
			if err := json.Unmarshal(config, &own); err != nil {
				return nil, fmt.Errorf("config packs: %w", err)
			}
			packs = own.Packs
		}
	}
	if opts == nil { // Fleet serves "config": null as an empty config
		opts = map[string]any{}
	}
	delete(opts, "packs")
	delete(opts, "etag")
	if o, ok := opts["options"].(map[string]any); ok {
		delete(o, "distributed_plugin") // Fleet strips it when the WebSocket transport is on
	}
	b, err := json.Marshal(opts)
	if err != nil {
		return nil, err
	}
	items := map[string]string{"agent options": string(b)}
	for pack, content := range packs {
		for name, q := range content.Queries {
			b, err := json.Marshal(q)
			if err != nil {
				return nil, err
			}
			items["report "+pack+"/"+name] = string(b)
		}
	}
	return items, nil
}

// probeState is a probe host as the API shows it.
type probeState struct {
	ID       uint   `json:"id"`
	FleetID  *uint  `json:"fleet_id"`
	Platform string `json:"platform"`
	Labels   []struct {
		ID   uint   `json:"id"`
		Name string `json:"name"`
	} `json:"labels"`
}

func (s *probeState) in(l fleet.LabelIdent) bool {
	for _, have := range s.Labels {
		if have.ID == l.LabelID {
			return true
		}
	}
	return false
}

func (ps *probeHosts) state(ctx context.Context, p *probe) (*probeState, error) {
	var resp struct {
		Host *probeState `json:"host"`
	}
	q := url.Values{"exclude_software": {"true"}}
	if _, err := ps.api.do(ctx, http.MethodGet, "/api/latest/fleet/hosts/"+p.uuid, q, nil, &resp); err != nil {
		return nil, err
	}
	if resp.Host == nil {
		return nil, errors.New("no host in the response")
	}
	return resp.Host, nil
}

func (ps *probeHosts) reports(ctx context.Context, fleetID *uint) ([]fleet.Query, error) {
	const perPage = 1000
	var out []fleet.Query
	for page := 0; ; page++ {
		var resp struct {
			Reports []fleet.Query `json:"reports"`
		}
		q := url.Values{"per_page": {fmt.Sprint(perPage)}, "page": {fmt.Sprint(page)}, "order_key": {"id"}}
		if fleetID != nil {
			q.Set("fleet_id", fmt.Sprint(*fleetID))
			q.Set("merge_inherited", "true")
		}
		if _, err := ps.api.do(ctx, http.MethodGet, "/api/latest/fleet/reports", q, nil, &resp); err != nil {
			return nil, err
		}
		out = append(out, resp.Reports...)
		if len(resp.Reports) < perPage {
			return out, nil
		}
	}
}

// expected is the config the probe should hold, worked out from what the admin API says about its fleet, its labels
// and the reports, by the rules Fleet's own query for agents applies (ListScheduledQueriesForAgents).
func (ps *probeHosts) expected(ctx context.Context, p *probe) (map[string]string, *probeState, error) {
	host, err := ps.state(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	var app struct {
		AgentOptions   json.RawMessage `json:"agent_options"`
		ServerSettings struct {
			DiscardReportsData bool `json:"discard_reports_data"`
		} `json:"server_settings"`
	}
	if _, err := ps.api.do(ctx, http.MethodGet, "/api/latest/fleet/config", nil, nil, &app); err != nil {
		return nil, nil, err
	}
	rawOptions := app.AgentOptions
	if host.FleetID != nil {
		var f struct {
			Fleet struct {
				AgentOptions json.RawMessage `json:"agent_options"`
			} `json:"fleet"`
		}
		if _, err := ps.api.do(ctx, http.MethodGet, fmt.Sprintf("/api/latest/fleet/fleets/%d", *host.FleetID), nil, nil, &f); err != nil {
			return nil, nil, err
		}
		if o := f.Fleet.AgentOptions; len(o) > 0 && string(o) != "null" {
			rawOptions = o
		}
	}
	var options fleet.AgentOptions
	if len(rawOptions) > 0 {
		if err := json.Unmarshal(rawOptions, &options); err != nil {
			return nil, nil, fmt.Errorf("agent options: %w", err)
		}
	}
	reports, err := ps.reports(ctx, host.FleetID)
	if err != nil {
		return nil, nil, err
	}
	packs := map[string]fleet.PackContent{}
	for _, r := range reports {
		scheduled := r.Interval > 0 &&
			(r.AutomationsEnabled || (!r.DiscardData && !app.ServerSettings.DiscardReportsData && r.Logging == fleet.LoggingSnapshot))
		inScope := (len(r.LabelsIncludeAny) == 0 || slices.ContainsFunc(r.LabelsIncludeAny, host.in)) &&
			!slices.ContainsFunc(r.LabelsIncludeAll, func(l fleet.LabelIdent) bool { return !host.in(l) })
		if !scheduled || !inScope {
			continue
		}
		pack := "Global"
		if r.TeamID != nil {
			pack = fmt.Sprintf("team-%d", *r.TeamID)
		}
		if packs[pack].Queries == nil {
			packs[pack] = fleet.PackContent{Queries: fleet.Queries{}}
		}
		packs[pack].Queries[r.Name] = r.ToQueryContent()
	}
	items, err := configItems(options.ForPlatform(host.Platform), packs)
	return items, host, err
}

// staleness compares the config the probe holds with want and returns the item that has been wrong the longest. An
// item's clock starts when a value is first missed and starts over when the API's value changes again, so a steady
// stream of edits doesn't add up to one long delay. reverted counts the items that were right and now aren't, though the
// API's value is the same: Fleet served the new config and then the old one again, as servers whose caches expire at
// different times can for a minute after an edit.
func (p *probe) staleness(want map[string]string, now time.Time) (oldest string, age time.Duration, stale, reverted int) {
	missed := map[string]time.Time{}
	miss := func(item, value string) {
		key := item + "\x00" + value
		at, ok := p.since[key]
		if !ok {
			at = now
		}
		missed[key] = at
		if d := now.Sub(at); oldest == "" || d > age {
			oldest, age = item, d
		}
	}
	right := make(map[string]string, len(want))
	for item, value := range want {
		if got, ok := p.served[item]; ok && got == value {
			right[item] = value
			continue
		}
		miss(item, value)
		if was, ok := p.right[item]; ok && was == value {
			reverted++
		}
	}
	for item := range p.served {
		if _, ok := want[item]; !ok {
			miss(item, "gone")
		}
	}
	p.since, p.right = missed, right
	return oldest, age, len(missed), reverted
}

type probeReading struct {
	Probe     string `json:"probe"`
	HostID    uint   `json:"host_id,omitempty"`
	FleetID   *uint  `json:"fleet_id,omitempty"`
	Unchanged bool   `json:"unchanged"` // Fleet answered that the held config is current
	Items     int    `json:"items"`
	Stale     int    `json:"stale"`
	Reverted  int    `json:"reverted,omitempty"` // served right before, wrong again now
	Oldest    string `json:"oldest,omitempty"`
	AgeS      int    `json:"age_s,omitempty"`
	Error     string `json:"error,omitempty"`

	age    time.Duration
	judged bool // its config was compared; with an error too, the one it held from before
}

func (ps *probeHosts) check(ctx context.Context, p *probe) probeReading {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := probeReading{Probe: p.name}
	var err error
	if p.key() == "" {
		if err = ps.enroll(ctx, p); err != nil {
			r.Error = fmt.Sprintf("enroll: %v", err)
		}
	}
	if err == nil {
		if r.Unchanged, err = ps.poll(ctx, p); err != nil {
			r.Error = fmt.Sprintf("config: %v", err)
		}
	}
	if p.served == nil {
		return r
	}
	// A host that can't get a config still runs the one it holds, and that can be out of date.
	want, host, err := ps.expected(ctx, p)
	if err != nil {
		r.Error = strings.TrimPrefix(r.Error+"; expected config: "+err.Error(), "; ")
		return r
	}
	r.judged = true
	r.HostID, r.FleetID, r.Items = host.ID, host.FleetID, len(want)
	r.Oldest, r.age, r.Stale, r.Reverted = p.staleness(want, time.Now())
	r.AgeS = int(r.age.Seconds())
	return r
}

func (ps *probeHosts) lag() time.Duration { return 0 }

// read is the config.staleness metric: how long the worst probe host has held something the API says it shouldn't. It
// fails when a host's config couldn't be compared, unless another host's is already out of date.
func (ps *probeHosts) read(ctx context.Context, _, _ time.Time) (reading, error) {
	out := make([]probeReading, len(ps.list))
	var wg sync.WaitGroup
	for i, p := range ps.list {
		wg.Go(func() { out[i] = ps.check(ctx, p) })
	}
	wg.Wait()
	rd := reading{detail: map[string]any{"probes": out}}
	stale := false
	var errs []error
	for _, r := range out {
		if !r.judged {
			errs = append(errs, fmt.Errorf("%s: %s", r.Probe, r.Error))
		}
		stale = stale || r.Stale > 0
		rd.value = max(rd.value, r.age.Seconds())
	}
	if stale {
		return rd, nil
	}
	return rd, errors.Join(errs...)
}

// answerLiveQueries keeps the probe hosts answering live queries until ctx ends, so a query on all hosts doesn't wait
// for them until its timeout.
func (ps *probeHosts) answerLiveQueries(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var wg sync.WaitGroup
		for _, p := range ps.list {
			wg.Go(func() {
				actx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				if err := ps.answer(actx, p); err != nil && ctx.Err() == nil {
					ps.logger.WarnContext(ctx, "probe host can't answer live queries", "host", p.name, "err", err)
				}
			})
		}
		wg.Wait()
	}
}

func (ps *probeHosts) answer(ctx context.Context, p *probe) error {
	key := p.key()
	if key == "" {
		return nil
	}
	var resp struct {
		Queries map[string]string `json:"queries"`
	}
	if _, err := ps.osquery(ctx, "distributed/read", map[string]string{"node_key": key}, &resp); err != nil {
		return err
	}
	rows, statuses := map[string]any{}, map[string]any{}
	for name := range resp.Queries {
		if strings.HasPrefix(name, liveQueryPrefix) {
			rows[name], statuses[name] = []any{}, 0
		}
	}
	if len(rows) == 0 {
		return nil
	}
	_, err := ps.osquery(ctx, "distributed/write", map[string]any{"node_key": key, "queries": rows, "statuses": statuses}, nil)
	return err
}
