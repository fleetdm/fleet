package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// The wider GitOps diff: each run also changes a few policies, reports and software in the fleet files, and keeps
// small pools of the driver's own policies, reports, scripts and profiles turning over. Every change can be undone, and
// pickDrift undoes some once maxDrift objects of a kind differ from the original repo: left alone, random toggles settle
// at half of everything changed (reports that keep no results, automations detached), a lighter load than the repo
// describes. It also bounds what a restarted task undoes at once, when its first apply puts the original repo back.
// The original values are in stateFile in the repo: the repo can come with markers of its own, from an earlier driver.
type gitopsMutations struct {
	policySQL        int // policies whose query gets a new leading comment: Fleet clears their results
	policyScope      int // label-scoped policies without automations whose include list becomes an exclude list, or back
	policyAutomation int // policies whose install or script automation is detached, or attached again
	reportEdit       int // reports whose query, interval or discard_data changes
	reportScope      int // reports scoped to one of the driver's labels, or unscoped again
	softwareScope    int // packages and Fleet-maintained apps that exclude one of the driver's labels, or stop
	policyPool       int // the driver's own policies kept across the fleet files
	reportPool       int // the driver's own reports kept across the fleet files
	scriptPool       int // the driver's own scripts kept in the scripts folders
	profilePool      int // the driver's own macOS profiles kept in the profile folders
	poolChurn        int // objects each pool adds (and deletes past its size) per run
	dynLabels        int // the driver's own dynamic labels kept in the labels file
	dynChurn         int // dynamic labels created (and the oldest deleted) per run
	maxDrift         int // objects of each kind that may differ from the original repo
}

const (
	stateFile     = ".fleet-driver-state.json"
	poolPolicy    = "driver-gitops-policy-"
	poolReport    = "driver-gitops-report-"
	poolFile      = "fleet-driver-pool-"
	sqlMarkerText = "/* fleet-driver edit "
)

var sqlMarker = regexp.MustCompile(`^/\* fleet-driver edit [^*]*\*/\s*`)

type mutateState struct {
	// Detached automations: fleet file → policy name → key → the key's YAML.
	Detached map[string]map[string]map[string]string `json:"detached"`
	// Original values of the other changed objects: edit → "<file>: <object>" → value.
	Originals map[string]map[string]string `json:"originals"`
}

func (st *mutateState) changed(edit, key string) bool { _, ok := st.Originals[edit][key]; return ok }

func (st *mutateState) keep(edit, key, original string) {
	if st.Originals == nil {
		st.Originals = map[string]map[string]string{}
	}
	if st.Originals[edit] == nil {
		st.Originals[edit] = map[string]string{}
	}
	st.Originals[edit][key] = original
}

// take returns the original value kept for key and forgets it: the caller puts it back.
func (st *mutateState) take(edit, key string) string {
	original := st.Originals[edit][key]
	delete(st.Originals[edit], key)
	return original
}

type fleetDoc struct {
	path    string
	root    *yaml.Node // the top-level mapping
	doc     *yaml.Node
	changed bool
}

// item is one entry of a list in a fleet file.
type item struct {
	doc  *fleetDoc
	list *yaml.Node
	node *yaml.Node
}

func (it item) name() string { return scalarValue(mapValue(it.node, "name")) }

// id names the item across runs. Software has no name.
func (it item) id() string {
	for _, k := range []string{"name", "hash_sha256", "slug", "path", "url"} {
		if s := scalarValue(mapValue(it.node, k)); s != "" {
			return s
		}
	}
	return ""
}

func (v *gitopsApply) mutate(stamp string, st *mutateState, edits map[string]int) error {
	m := v.mut
	files, err := filepath.Glob(filepath.Join(v.repo, v.fleetsGlob))
	if err != nil {
		return err
	}
	docs := make([]*fleetDoc, 0, len(files))
	for _, f := range files {
		d, err := loadFleetDoc(f)
		if err != nil {
			return err
		}
		docs = append(docs, d)
	}
	scope := v.scopeLabels()
	marker := sqlMarkerText + stamp + " */ "

	policies := listItems(docs, "policies")
	reports := listItems(docs, "reports")
	key := func(it item) string { return rel(v.repo, it.doc.path) + ": " + it.id() }
	changed := func(edit string) func(item) bool {
		return func(it item) bool { return st.changed(edit, key(it)) }
	}
	// The pools' own objects come and go by themselves.
	editable := func(it item) bool {
		return mapValue(it.node, "query") != nil && !strings.HasPrefix(it.name(), poolPolicy) && !strings.HasPrefix(it.name(), poolReport)
	}
	notPatch := func(it item) bool { return mapValue(it.node, "type") == nil && editable(it) }
	hasAuto := func(it item) bool {
		return mapValue(it.node, "install_software") != nil || mapValue(it.node, "run_script") != nil
	}
	detached := func(it item) bool { _, ok := st.Detached[rel(v.repo, it.doc.path)][it.name()]; return ok }
	// choose picks this run's objects for one edit and counts them.
	choose := func(edit string, items []item, n int, ok, changed func(item) bool) ([]item, bool) {
		picked, undo := pickDrift(filter(items, ok), n, m.maxDrift, changed, nil)
		for _, it := range picked {
			it.doc.changed = true
		}
		if len(picked) > 0 && edit != "" {
			edits[edit] += len(picked)
		}
		if undo && len(picked) > 0 {
			edits["undone"] += len(picked)
		}
		return picked, undo
	}
	editQueries := func(edit string, items []item, n int, ok func(item) bool) {
		picked, undo := choose(edit, items, n, ok, changed(edit))
		for _, it := range picked {
			q := mapValue(it.node, "query")
			if undo {
				q.Value = st.take(edit, key(it))
				continue
			}
			st.keep(edit, key(it), q.Value)
			q.Value = marker + sqlMarker.ReplaceAllString(q.Value, "")
		}
	}

	// Policy queries: a new leading comment, or the original query again.
	editQueries("policy_sql", policies, m.policySQL, notPatch)
	// Policy scope: include ↔ exclude, only where no automation can fire on the new hosts.
	scoped, undo := choose("policy_scope", policies, m.policyScope, func(it item) bool {
		return notPatch(it) && !hasAuto(it) && !detached(it) &&
			(mapValue(it.node, "labels_include_any") != nil || mapValue(it.node, "labels_exclude_any") != nil)
	}, changed("policy_scope"))
	for _, it := range scoped {
		from, to := "labels_include_any", "labels_exclude_any"
		if mapValue(it.node, from) == nil {
			from, to = to, from
		}
		renameKey(it.node, from, to)
		if undo {
			st.take("policy_scope", key(it))
		} else {
			st.keep("policy_scope", key(it), from)
		}
	}
	// Policy automations: detach and keep, or attach what was kept.
	autos, _ := choose("", policies, m.policyAutomation, func(it item) bool { return notPatch(it) && (hasAuto(it) || detached(it)) }, detached)
	for _, it := range autos {
		file, name := rel(v.repo, it.doc.path), it.name()
		if kept, ok := st.Detached[file][name]; ok {
			for _, k := range slices.Sorted(maps.Keys(kept)) {
				var n yaml.Node
				if err := yaml.Unmarshal([]byte(kept[k]), &n); err != nil || len(n.Content) == 0 {
					return fmt.Errorf("state: %s %s %s: bad YAML", file, name, k)
				}
				mapSet(it.node, k, n.Content[0])
			}
			delete(st.Detached[file], name)
			edits["policy_automation_attached"]++
		} else {
			kept := map[string]string{}
			for _, k := range []string{"install_software", "run_script"} {
				if n := mapDelete(it.node, k); n != nil {
					b, err := yaml.Marshal(n)
					if err != nil {
						return err
					}
					kept[k] = string(b)
				}
			}
			if st.Detached == nil {
				st.Detached = map[string]map[string]map[string]string{}
			}
			if st.Detached[file] == nil {
				st.Detached[file] = map[string]map[string]string{}
			}
			st.Detached[file][name] = kept
			edits["policy_automation_detached"]++
		}
	}

	for range m.reportEdit {
		switch randIntN(3) {
		case 0:
			editQueries("report_query", reports, 1, editable)
		case 1:
			const edit = "report_interval"
			picked, undo := choose(edit, reports, 1, func(it item) bool {
				_, err := strconv.Atoi(scalarValue(mapValue(it.node, "interval")))
				return err == nil && editable(it)
			}, changed(edit))
			for _, it := range picked {
				n := mapValue(it.node, "interval")
				if n == nil {
					continue
				}
				if undo {
					n.Value = st.take(edit, key(it))
					continue
				}
				i, err := strconv.Atoi(n.Value)
				if err != nil {
					return err
				}
				st.keep(edit, key(it), n.Value)
				n.Value, n.Tag = strconv.Itoa(i+1), "!!int"
			}
		default:
			const edit = "report_discard_data"
			picked, undo := choose(edit, reports, 1, editable, changed(edit))
			for _, it := range picked {
				was := scalarValue(mapValue(it.node, "discard_data")) // empty: false by default
				if undo {
					was = st.take(edit, key(it))
					mapSet(it.node, "discard_data", boolNode(was == "true"))
					continue
				}
				st.keep(edit, key(it), was)
				mapSet(it.node, "discard_data", boolNode(was != "true"))
			}
		}
	}
	if len(scope) > 0 {
		toggleScope := func(items []item, n int, labelKey, edit string) {
			picked, undo := choose(edit, items, n, func(it item) bool { return st.changed(edit, key(it)) || !hasLabels(it.node) }, changed(edit))
			for _, it := range picked {
				if undo {
					st.take(edit, key(it))
					mapDelete(it.node, labelKey)
				} else {
					st.keep(edit, key(it), "")
					mapSet(it.node, labelKey, strSeq(scope[randIntN(len(scope))]))
				}
			}
		}
		toggleScope(filter(reports, editable), m.reportScope, "labels_include_any", "report_scope")
		sw := append(listItems(docs, "software", "packages"), listItems(docs, "software", "fleet_maintained_apps")...)
		toggleScope(sw, m.softwareScope, "labels_exclude_any", "software_scope")
	}

	// Pools run even with no churn, so a pool turned off deletes what it made.
	if n := v.churnItems(docs, policies, "policies", poolPolicy, m.policyPool, stamp, func(name string) *yaml.Node {
		return mapping("name", name,
			"query", fmt.Sprintf("SELECT 1 FROM os_version WHERE CAST(major AS INTEGER) >= %d;", 10+randIntN(6)),
			"description", "A policy the load-test activity driver adds and later deletes.",
			"resolution", "None.", "critical", false)
	}); n != 0 {
		edits["pool_policies"] = n
	}
	if n := v.churnItems(docs, reports, "reports", poolReport, m.reportPool, stamp, func(name string) *yaml.Node {
		return mapping("name", name, "query", "SELECT * FROM os_version;", "interval", 3600,
			"logging", "snapshot", "automations_enabled", false, "discard_data", false, "observer_can_run", false)
	}); n != 0 {
		edits["pool_reports"] = n
	}
	n, err := v.churnFiles(v.scriptsGlob, m.scriptPool, stamp, ".sh", func(string) string {
		return "#!/bin/sh\n# A script the load-test activity driver adds and later deletes.\necho fleet-driver\n"
	})
	if err != nil {
		return err
	}
	if n != 0 {
		edits["pool_scripts"] = n
	}
	n, err = v.churnFiles(v.profilesGlob, m.profilePool, stamp, ".mobileconfig", poolProfile)
	if err != nil {
		return err
	}
	if n != 0 {
		edits["pool_profiles"] = n
	}

	for _, d := range docs {
		if d.changed {
			if err := d.save(); err != nil {
				return err
			}
		}
	}
	return v.saveState(st)
}

// churnItems adds poolChurn of the driver's objects to random fleet files and deletes the oldest past size. It
// returns the number added plus the number deleted, negative when the pool is off and only deletes happened.
func (v *gitopsApply) churnItems(docs []*fleetDoc, all []item, key, prefix string, size int, stamp string, mk func(string) *yaml.Node) int {
	var own []item
	for _, it := range all {
		if strings.HasPrefix(it.name(), prefix) {
			own = append(own, it)
		}
	}
	sort.Slice(own, func(i, j int) bool { return own[i].name() < own[j].name() })
	changes := 0
	add := 0
	if size > 0 {
		add = v.mut.poolChurn
	}
	for drop := len(own) + add - size; drop > 0 && len(own) > 0; drop-- {
		it := own[0]
		own = own[1:]
		it.list.Content = slices.DeleteFunc(it.list.Content, func(n *yaml.Node) bool { return n == it.node })
		it.doc.changed = true
		changes++
	}
	if len(docs) == 0 {
		return changes
	}
	for i := range add {
		d := docs[randIntN(len(docs))]
		list := mapValue(d.root, key)
		if list == nil {
			list = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			mapSet(d.root, key, list)
		}
		list.Content = append(list.Content, mk(fmt.Sprintf("%s%s-%d", prefix, compactStamp(stamp), i+1)))
		d.changed = true
		changes++
	}
	return changes
}

// churnFiles keeps size of the driver's files in the folders glob matches, one folder per new file.
func (v *gitopsApply) churnFiles(glob string, size int, stamp, ext string, content func(name string) string) (int, error) {
	matches, err := filepath.Glob(filepath.Join(v.repo, glob))
	if err != nil {
		return 0, err
	}
	dirSet := map[string]struct{}{}
	var own []string
	for _, f := range matches {
		dirSet[filepath.Dir(f)] = struct{}{}
		if strings.HasPrefix(filepath.Base(f), poolFile) {
			own = append(own, f)
		}
	}
	// Sort by the stamp in the name, not the folder, so the oldest go first.
	sort.Slice(own, func(i, j int) bool { return filepath.Base(own[i]) < filepath.Base(own[j]) })
	add := 0
	if size > 0 {
		add = v.mut.poolChurn
	}
	changes := 0
	for drop := len(own) + add - size; drop > 0 && len(own) > 0; drop-- {
		if err := os.Remove(own[0]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return changes, err
		}
		own = own[1:]
		changes++
	}
	dirs := slices.Sorted(maps.Keys(dirSet))
	if len(dirs) == 0 {
		return changes, nil
	}
	for i := range add {
		name := fmt.Sprintf("%s%s-%d", poolFile, compactStamp(stamp), i+1)
		f := filepath.Join(dirs[randIntN(len(dirs))], name+ext)
		if err := os.WriteFile(f, []byte(content(name)), 0o644); err != nil { //nolint:gosec // repo content, no secrets
			return changes, err
		}
		changes++
	}
	return changes, nil
}

func poolProfile(name string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>com.apple.screensaver</string>
			<key>PayloadIdentifier</key>
			<string>com.fleetdm.loadtest.driver.` + name + `.screensaver</string>
			<key>PayloadUUID</key>
			<string>` + strings.ToUpper(uuid.NewString()) + `</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>idleTime</key>
			<integer>` + strconv.Itoa(600+60*randIntN(10)) + `</integer>
		</dict>
	</array>
	<key>PayloadDisplayName</key>
	<string>` + name + `</string>
	<key>PayloadIdentifier</key>
	<string>com.fleetdm.loadtest.driver.` + name + `</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>` + strings.ToUpper(uuid.NewString()) + `</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`
}

// scopeLabels are the labels scope edits use: the driver's GitOps manual labels, which exist once the labels edit
// has run.
func (v *gitopsApply) scopeLabels() []string {
	out := make([]string, 0, v.labels)
	for i := 1; i <= v.labels; i++ {
		out = append(out, fmt.Sprintf("%s%02d", v.labelsPrefix, i))
	}
	return out
}

func (v *gitopsApply) loadState() (*mutateState, error) {
	st := &mutateState{}
	b, err := os.ReadFile(filepath.Join(v.repo, stateFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return st, nil
	case err != nil:
		return nil, err
	}
	return st, json.Unmarshal(b, st)
}

func (v *gitopsApply) saveState(st *mutateState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(v.repo, stateFile), b, 0o600)
}

func loadFleetDoc(path string) (*fleetDoc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: not a YAML mapping", path)
	}
	return &fleetDoc{path: path, doc: &doc, root: doc.Content[0]}, nil
}

func (d *fleetDoc) save() error {
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(d.doc); err != nil {
		return fmt.Errorf("%s: %w", d.path, err)
	}
	if err := enc.Close(); err != nil {
		return err
	}
	st, err := os.Stat(d.path)
	if err != nil {
		return err
	}
	return os.WriteFile(d.path, []byte(b.String()), st.Mode().Perm())
}

// listItems returns the mapping entries of the list at keys in every doc.
func listItems(docs []*fleetDoc, keys ...string) []item {
	var out []item
	for _, d := range docs {
		n := d.root
		for _, k := range keys {
			n = mapValue(n, k)
		}
		if n == nil || n.Kind != yaml.SequenceNode {
			continue
		}
		for _, c := range n.Content {
			if c.Kind == yaml.MappingNode {
				out = append(out, item{doc: d, list: n, node: c})
			}
		}
	}
	return out
}

// pickDrift picks this run's n random objects of one kind from all: ones that are as in the original repo, for the
// caller to change, or, when that would put more than limit of them away from it, ones changed before, for the caller to
// undo. With key, it picks at most one object per key.
func pickDrift[T any](all []T, n, limit int, changed func(T) bool, key func(T) string) (picked []T, undo bool) {
	var fresh, old []T
	for _, i := range randPerm(len(all)) {
		if changed(all[i]) {
			old = append(old, all[i])
		} else {
			fresh = append(fresh, all[i])
		}
	}
	from := fresh
	if undo = len(old)+n > limit || len(fresh) == 0; undo {
		from = old
	}
	seen := map[string]struct{}{}
	for _, x := range from {
		if len(picked) == n {
			break
		}
		if key != nil {
			if _, ok := seen[key(x)]; ok {
				continue
			}
			seen[key(x)] = struct{}{}
		}
		picked = append(picked, x)
	}
	return picked, undo
}

func filter[T any](all []T, ok func(T) bool) []T {
	out := make([]T, 0, len(all))
	for _, x := range all {
		if ok(x) {
			out = append(out, x)
		}
	}
	return out
}

func hasLabels(m *yaml.Node) bool {
	for _, k := range []string{"labels_include_any", "labels_include_all", "labels_exclude_any"} {
		if mapValue(m, k) != nil {
			return true
		}
	}
	return false
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapSet(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

func mapDelete(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			v := m.Content[i+1]
			m.Content = slices.Delete(m.Content, i, i+2)
			return v
		}
	}
	return nil
}

func renameKey(m *yaml.Node, from, to string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == from {
			m.Content[i].Value = to
			return true
		}
	}
	return false
}

func scalarValue(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	return n.Value
}

func strSeq(vals ...string) *yaml.Node {
	s := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range vals {
		s.Content = append(s.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
	}
	return s
}

func boolNode(b bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
}

// mapping builds a mapping from key, value pairs (strings, ints and bools).
func mapping(kv ...any) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(kv); i += 2 {
		var v *yaml.Node
		switch x := kv[i+1].(type) {
		case string:
			v = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: x}
		case int:
			v = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(x)}
		case bool:
			v = boolNode(x)
		default:
			continue
		}
		mapSet(m, kv[i].(string), v)
	}
	return m
}

func rel(base, path string) string {
	r, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return r
}

// compactStamp turns 2006-01-02T15:04:05Z into 20060102T150405Z for names that sort by age.
func compactStamp(stamp string) string {
	return strings.NewReplacer("-", "", ":", "").Replace(stamp)
}
