package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// gitopsApply is a customer's CI applying their GitOps repo: each run makes a small real change (a few scripts,
// one macOS profile in a few fleets, agent options in a few fleets), then runs the repo's apply command. The repo
// and the command are the operator's (env vars in the spec), because a real repo holds private config.
//
// The edits are marker lines: scripts get a trailing "# fleet-driver edit <time>" line, profiles a
// "<!-- fleet-driver edit <time> -->" comment (it changes the profile's checksum, so Fleet re-delivers it), and agent
// options alternate one option between two values. Later runs put scripts and profiles back, so at most max_drift of
// each differ from the original repo (see gitopsMutations).
//
// With labels, the driver also owns a labels file the repo's default.yml includes (labels: - path: ...): manual
// labels whose host lists (UUIDs) it changes a little every run, the GitOps route to edited_label. The other manual
// labels in the repo should have no hosts key, so their membership stays with whoever sets it.
type gitopsApply struct {
	repo      string
	command   string
	pauseFile string
	busyFile  string
	timeout   time.Duration

	scripts      int
	scriptsGlob  string
	profiles     int
	profilesGlob string
	agentOptions int
	globalAOFile string
	fleetsGlob   string
	aoKey        string
	aoValues     [2]string
	labels       int
	labelsFile   string
	labelsPrefix string
	labelHosts   int
	labelChange  int
	probes       []string // UUIDs of the driver's probe hosts
	dynPrefix    string
	mut          gitopsMutations
}

type gitopsLabel struct {
	Name                string   `yaml:"name"`
	Description         string   `yaml:"description"`
	LabelMembershipType string   `yaml:"label_membership_type"`
	Query               string   `yaml:"query,omitempty"`
	Hosts               []string `yaml:"hosts,omitempty"`
}

func newGitopsApply(p *params) (verb, error) {
	v := &gitopsApply{}
	var err error
	str := func(key, def string) string {
		if err != nil {
			return ""
		}
		var s string
		s, err = p.str(key, def)
		return os.ExpandEnv(s)
	}
	num := func(key string, def int) int {
		if err != nil {
			return 0
		}
		var n int
		n, err = p.integer(key, def)
		return n
	}
	v.repo = str("repo", "")
	v.command = str("command", "")
	v.pauseFile = str("pause_file", "")
	v.busyFile = str("busy_file", "")
	v.scripts = num("scripts", 3)
	v.scriptsGlob = str("scripts_glob", "lib/*/scripts/*")
	v.profiles = num("profiles", 0)
	v.profilesGlob = str("profiles_glob", "lib/*/apple/*.mobileconfig")
	v.agentOptions = num("agent_options", 0)
	v.fleetsGlob = str("fleets_glob", "fleets/*.yml")
	v.globalAOFile = str("global_agent_options_file", "")
	v.aoKey = str("agent_option", "distributed_tls_max_attempts")
	vals := str("agent_option_values", "3,4")
	v.labels = num("labels", 0)
	v.labelsFile = str("labels_file", "labels/driver.yml")
	v.labelsPrefix = str("labels_prefix", "driver-gitops-label-")
	v.labelHosts = num("label_hosts", 200)
	v.labelChange = num("label_change", 2)
	v.dynPrefix = str("dynamic_labels_prefix", "driver-gitops-dyn-")
	v.mut = gitopsMutations{
		policySQL: num("policy_sql", 0), policyScope: num("policy_scope", 0), policyAutomation: num("policy_automation", 0),
		reportEdit: num("report_edit", 0), reportScope: num("report_scope", 0), softwareScope: num("software_scope", 0),
		policyPool: num("policy_pool", 0), reportPool: num("report_pool", 0), scriptPool: num("script_pool", 0),
		profilePool: num("profile_pool", 0), poolChurn: num("pool_churn", 1),
		dynLabels: num("dynamic_labels", 0), dynChurn: num("dynamic_label_churn", 1),
		maxDrift: num("max_drift", 20),
	}
	if err != nil {
		return nil, err
	}
	if v.timeout, err = p.duration("timeout", 45*time.Minute); err != nil {
		return nil, err
	}
	a, b, ok := strings.Cut(vals, ",")
	if !ok || a == b {
		return nil, fmt.Errorf("with.agent_option_values %q: want two different values, e.g. 3,4", vals)
	}
	v.aoValues = [2]string{strings.TrimSpace(a), strings.TrimSpace(b)}
	mc := v.mut
	for _, n := range []int{v.scripts, v.profiles, v.agentOptions, v.labels, mc.policySQL, mc.policyScope, mc.policyAutomation,
		mc.reportEdit, mc.reportScope, mc.softwareScope, mc.policyPool, mc.reportPool, mc.scriptPool, mc.profilePool,
		mc.poolChurn, mc.dynLabels, mc.dynChurn} {
		if n < 0 {
			return nil, errors.New("with: edit counts and pool sizes must be >= 0")
		}
	}
	if most := max(v.scripts, v.profiles, mc.policySQL, mc.policyScope, mc.policyAutomation, mc.reportEdit, mc.reportScope,
		mc.softwareScope); mc.maxDrift < most {
		return nil, fmt.Errorf("with.max_drift %d: must be at least the largest edit count (%d)", mc.maxDrift, most)
	}
	if v.labelHosts < 1 || v.labelChange < 1 {
		return nil, errors.New("with: label_hosts and label_change must be >= 1")
	}
	return v, nil
}

func (v *gitopsApply) setup(_ context.Context, e *env) error {
	v.probes = e.probes.uuids()
	if v.repo == "" || v.command == "" {
		return errors.New("with.repo and with.command are required (set the env vars the spec names)")
	}
	if st, err := os.Stat(v.repo); err != nil || !st.IsDir() {
		return fmt.Errorf("repo %s: not a directory", v.repo)
	}
	for _, g := range []string{v.scriptsGlob, v.profilesGlob, v.fleetsGlob} {
		if _, err := filepath.Glob(filepath.Join(v.repo, g)); err != nil {
			return fmt.Errorf("glob %q: %w", g, err)
		}
	}
	return nil
}

func (v *gitopsApply) run(ctx context.Context, e *env) result {
	if v.pauseFile != "" {
		if _, err := os.Stat(v.pauseFile); err == nil {
			return result{skip: "pause file " + filepath.Base(v.pauseFile) + " exists"}
		}
	}
	if v.busyFile != "" {
		// Claim the busy file atomically, so two applies never overlap (another driver, a person's run). A claim
		// older than the timeout is a crashed run's and is taken over.
		f, err := os.OpenFile(v.busyFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644) //nolint:gosec // an empty marker file
		if errors.Is(err, fs.ErrExist) {
			if st, serr := os.Stat(v.busyFile); serr == nil && time.Since(st.ModTime()) < v.timeout {
				return result{skip: "another apply is running (" + filepath.Base(v.busyFile) + ")"}
			}
			f, err = os.OpenFile(v.busyFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644) //nolint:gosec // an empty marker file
		}
		if err != nil {
			return result{err: err}
		}
		_ = f.Close()
		defer os.Remove(v.busyFile)
	}
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	edits, err := v.edit(stamp, e.hosts)
	detail := map[string]any{"edits": edits}
	if err != nil {
		return result{err: fmt.Errorf("edit repo: %w", err), detail: detail}
	}

	cctx, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "/bin/sh", "-c", v.command) //nolint:gosec // the operator's own apply command
	cmd.Dir = v.repo
	out, runErr := cmd.CombinedOutput()
	if e.stateDir != "" {
		_ = os.MkdirAll(e.stateDir, 0o700)
		_ = os.WriteFile(filepath.Join(e.stateDir, "gitops-last.log"), out, 0o600)
	}
	if runErr == nil {
		return result{status: 200, detail: detail}
	}
	// A gateway error is the server's; anything else (validation, a refused apply) is the repo's or the setup's,
	// and mustn't count toward the broken-actions trip.
	msg := applyErrors(string(out))
	status := 400
	if gatewayError.MatchString(msg) {
		status = 502
	}
	return result{status: status, err: fmt.Errorf("apply: %w: %s", runErr, msg), detail: detail}
}

const (
	applyErrorMax  = 600
	applyErrorsMax = 4
)

var (
	gatewayError = regexp.MustCompile(`(?i)bad gateway|gateway time-?out|service (temporarily )?unavailable|received status 50[234]`)
	htmlTag      = regexp.MustCompile(`<[^>]*>`)
	spaces       = regexp.MustCompile(`\s+`)
)

// applyErrors returns the errors in an apply's output, each with the last "--- <name>" header before it: a command that
// applies several fleets one by one goes on after a failure, so the output's end can be another fleet's success. An
// error ends at the next line that starts a step ("[+] ...", "--- ...", "FAILED: ..."). With no error line, it returns
// the output's end.
func applyErrors(out string) string {
	var errs []string
	header, in := "", false
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "--- "):
			header, in = strings.TrimPrefix(line, "--- "), false
		case strings.HasPrefix(line, "Error: "):
			if header != "" {
				line = "[" + header + "] " + line
			}
			errs, in = append(errs, line), true
		case strings.HasPrefix(line, "[") || strings.HasPrefix(line, "FAILED:"):
			in = false
		case in && len(errs) > 0:
			errs[len(errs)-1] += " " + line
		}
	}
	if len(errs) == 0 {
		tail := strings.TrimSpace(out)
		if len(tail) > 400 {
			tail = "…" + tail[len(tail)-400:]
		}
		return tail
	}
	more := ""
	if n := len(errs) - applyErrorsMax; n > 0 {
		errs, more = errs[:applyErrorsMax], fmt.Sprintf("; and %d more", n)
	}
	for i, e := range errs {
		e = strings.TrimSpace(spaces.ReplaceAllString(htmlTag.ReplaceAllString(e, " "), " "))
		if share := applyErrorMax / len(errs); len(e) > share {
			e = e[:share] + "…"
		}
		errs[i] = e
	}
	return strings.Join(errs, "; ") + more
}

var (
	scriptMarker  = regexp.MustCompile(`(?m)^# fleet-driver edit .*\n?`)
	profileMarker = regexp.MustCompile(`<!-- fleet-driver edit [^>]*-->\n?`)
	plistOpen     = regexp.MustCompile(`<plist[^>]*>\n?`)
)

// edit makes this run's changes and returns how many files (labels for the labels file) of each kind it touched.
func (v *gitopsApply) edit(stamp string, hosts *hostCache) (map[string]int, error) {
	edits := map[string]int{}

	st, err := v.loadState()
	if err != nil {
		return edits, err
	}
	if err := v.editFiles("scripts", v.scriptsGlob, v.scripts, nil, st, edits, func(s string) string {
		s = scriptMarker.ReplaceAllString(s, "")
		if !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		return s + "# fleet-driver edit " + stamp + "\n"
	}); err != nil {
		return edits, err
	}
	// One profile in each of `profiles` different directories: one fleet's profile set each.
	if err := v.editFiles("profiles", v.profilesGlob, v.profiles, filepath.Dir, st, edits, func(s string) string {
		s = profileMarker.ReplaceAllString(s, "")
		loc := plistOpen.FindStringIndex(s)
		if loc == nil {
			return s
		}
		return s[:loc[1]] + "<!-- fleet-driver edit " + stamp + " -->\n" + s[loc[1]:]
	}); err != nil {
		return edits, err
	}

	// Fleet files' agent options change config without an activity (only the fleet agent options API writes
	// edited_agent_options); the global file's change writes one.
	fleets, err := v.pick(v.fleetsGlob, v.agentOptions)
	if err != nil {
		return edits, err
	}
	if v.globalAOFile != "" {
		fleets = append(fleets, filepath.Join(v.repo, v.globalAOFile))
	}
	ao := regexp.MustCompile(`(?m)^(\s*` + regexp.QuoteMeta(v.aoKey) + `:\s*)(\S+)\s*$`)
	for _, f := range fleets {
		changed := false
		if err := rewrite(f, func(s string) string {
			loc := ao.FindStringSubmatchIndex(s)
			if loc == nil {
				return s
			}
			next := v.aoValues[0]
			if s[loc[4]:loc[5]] == v.aoValues[0] {
				next = v.aoValues[1]
			}
			changed = true
			return s[:loc[4]] + next + s[loc[5]:]
		}); err != nil {
			return edits, err
		}
		if changed {
			edits["agent_options"]++
		}
	}

	if v.labels > 0 && hosts != nil {
		n, dyn, err := v.editLabels(stamp, hosts)
		if err != nil {
			return edits, err
		}
		edits["labels"] = n
		if dyn != 0 {
			edits["dynamic_labels"] = dyn
		}
	}
	return edits, v.mutate(stamp, st, edits)
}

// editLabels keeps labels_file at `labels` manual labels of about label_hosts hosts each, and swaps label_change
// hosts out and in on each of them, so every one is edited. Hosts Fleet no longer has make room for new ones: the
// repo's own list goes stale when simulated hosts are replaced. Probe hosts start in half of the labels and join or
// leave label_change of them a run. It also keeps `dynamic_labels` dynamic labels there,
// creating dynamic_label_churn new ones each run and deleting the oldest past the pool: Fleet runs a new label's
// query on every host and deletes a removed label's membership rows.
func (v *gitopsApply) editLabels(stamp string, hosts *hostCache) (int, int, error) {
	path := filepath.Join(v.repo, v.labelsFile)
	var cur []gitopsLabel
	if b, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(b, &cur); err != nil {
			return 0, 0, fmt.Errorf("%s: %w", v.labelsFile, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, 0, err
	}
	byName := make(map[string]gitopsLabel, len(cur))
	for _, l := range cur {
		byName[l.Name] = l
	}
	known := hosts.uuids()
	// With fewer hosts than a label needs, the host list may be short rather than the hosts gone (a database reset, a
	// ramp still going): keep what the file has.
	drop := len(known) >= v.labelHosts
	// fill adds random hosts that aren't in members or out until members has n.
	fill := func(members, out map[string]struct{}, n int) {
		for _, h := range hosts.pick(n+len(members)+len(out), false) {
			if len(members) >= n {
				return
			}
			_, in := members[h.UUID]
			_, left := out[h.UUID]
			if h.UUID != "" && !in && !left {
				members[h.UUID] = struct{}{}
			}
		}
	}
	labels := make([]gitopsLabel, 0, v.labels)
	for i := 1; i <= v.labels; i++ {
		name := fmt.Sprintf("%s%02d", v.labelsPrefix, i)
		l, ok := byName[name]
		if !ok {
			l = gitopsLabel{
				Name:                name,
				Description:         "Manual label the load-test activity driver edits through GitOps host lists.",
				LabelMembershipType: "manual",
			}
		}
		members := make(map[string]struct{}, len(l.Hosts))
		for _, h := range l.Hosts {
			if _, ok := known[h]; (ok || !drop) && !slices.Contains(v.probes, h) {
				members[h] = struct{}{}
			}
		}
		size := max(v.labelHosts, len(members))
		out := make(map[string]struct{}, v.labelChange)
		current := slices.Sorted(maps.Keys(members))
		for _, j := range randPerm(len(current))[:min(v.labelChange, len(current))] {
			delete(members, current[j])
			out[current[j]] = struct{}{}
		}
		fill(members, out, size)
		l.Hosts = slices.Sorted(maps.Keys(members))
		labels = append(labels, l)
	}
	for i, p := range v.probes {
		in := make([]bool, len(labels))
		started := false
		for j, l := range labels {
			in[j] = slices.Contains(byName[l.Name].Hosts, p)
			started = started || in[j]
		}
		if started {
			for _, j := range randPerm(len(labels))[:min(v.labelChange, len(labels))] {
				in[j] = !in[j]
			}
		} else {
			for j := range in {
				in[j] = j%2 == i%2
			}
		}
		for j := range labels {
			if in[j] {
				labels[j].Hosts = append(labels[j].Hosts, p)
			}
		}
	}
	manual := len(labels)

	var dyn []gitopsLabel
	for _, l := range cur {
		if strings.HasPrefix(l.Name, v.dynPrefix) {
			dyn = append(dyn, l)
		}
	}
	slices.SortFunc(dyn, func(a, b gitopsLabel) int { return strings.Compare(a.Name, b.Name) })
	add := 0
	if v.mut.dynLabels > 0 {
		add = v.mut.dynChurn
	}
	changes := 0
	for len(dyn) > 0 && len(dyn)+add > v.mut.dynLabels {
		dyn = dyn[1:]
		changes++
	}
	for i := range add {
		dyn = append(dyn, gitopsLabel{
			Name:                fmt.Sprintf("%s%s-%d", v.dynPrefix, compactStamp(stamp), i+1),
			Description:         "Dynamic label the load-test activity driver creates and later deletes.",
			LabelMembershipType: "dynamic",
			Query:               fmt.Sprintf("SELECT 1 FROM system_info WHERE uuid LIKE '%%%x';", randIntN(16)),
		})
		changes++
	}
	labels = append(labels, dyn...)

	b, err := yaml.Marshal(labels)
	if err != nil {
		return 0, 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // a repo folder
		return 0, 0, err
	}
	return manual, changes, os.WriteFile(path, b, 0o644) //nolint:gosec // repo content, no secrets
}

// pick returns n random files matching glob under the repo.
func (v *gitopsApply) pick(glob string, n int) ([]string, error) {
	if n == 0 {
		return nil, nil
	}
	files, err := filepath.Glob(filepath.Join(v.repo, glob))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, n)
	for _, i := range randPerm(len(files))[:min(n, len(files))] {
		out = append(out, files[i])
	}
	return out, nil
}

// editFiles changes n random files matching glob with mark, or puts back files it changed before (see pickDrift). It
// saves the state at once, because the files are already written if a later edit of the run fails.
func (v *gitopsApply) editFiles(edit, glob string, n int, key func(string) string, st *mutateState, edits map[string]int, mark func(string) string) error {
	if n == 0 {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(v.repo, glob))
	if err != nil {
		return err
	}
	files = filter(files, func(f string) bool { return !strings.HasPrefix(filepath.Base(f), poolFile) })
	picked, undo := pickDrift(files, n, v.mut.maxDrift, func(f string) bool { return st.changed(edit, rel(v.repo, f)) }, key)
	for _, f := range picked {
		id := rel(v.repo, f)
		if err := rewrite(f, func(s string) string {
			if undo {
				return st.take(edit, id)
			}
			st.keep(edit, id, s)
			return mark(s)
		}); err != nil {
			return err
		}
		edits[edit]++
		if undo {
			edits["undone"]++
		}
	}
	return v.saveState(st)
}

func rewrite(path string, fn func(string) string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	s := fn(string(b))
	if s == string(b) {
		return nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(s), st.Mode().Perm())
}
