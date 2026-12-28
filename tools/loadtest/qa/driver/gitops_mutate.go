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
// small pools of the driver's own policies, reports, scripts and profiles turning over. Every change is a toggle the
// next pick of the same object undoes, or an object a later run deletes, so the repo stays near where it started.
// Toggles that need the old value (a detached automation) keep it in stateFile in the repo, which a restarted task
// loses along with the edits themselves: its first apply puts the original repo back.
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

func (v *gitopsApply) mutate(stamp string, edits map[string]int) error {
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
	st, err := v.loadState()
	if err != nil {
		return err
	}
	scope := v.scopeLabels()
	marker := sqlMarkerText + stamp + " */ "

	policies := listItems(docs, "policies")
	notPatch := func(it item) bool { return mapValue(it.node, "type") == nil && mapValue(it.node, "query") != nil }
	hasAuto := func(it item) bool {
		return mapValue(it.node, "install_software") != nil || mapValue(it.node, "run_script") != nil
	}
	detached := func(it item) bool { _, ok := st.Detached[rel(v.repo, it.doc.path)][it.name()]; return ok }

	// Policy queries: a new leading comment each time.
	for _, it := range pickItems(policies, m.policySQL, notPatch) {
		q := mapValue(it.node, "query")
		if q == nil {
			continue
		}
		q.Value = marker + sqlMarker.ReplaceAllString(q.Value, "")
		it.doc.changed = true
		edits["policy_sql"]++
	}
	// Policy scope: include ↔ exclude, only where no automation can fire on the new hosts.
	for _, it := range pickItems(policies, m.policyScope, func(it item) bool {
		return notPatch(it) && !hasAuto(it) && !detached(it) &&
			(mapValue(it.node, "labels_include_any") != nil || mapValue(it.node, "labels_exclude_any") != nil)
	}) {
		if !renameKey(it.node, "labels_include_any", "labels_exclude_any") {
			renameKey(it.node, "labels_exclude_any", "labels_include_any")
		}
		it.doc.changed = true
		edits["policy_scope"]++
	}
	// Policy automations: detach and keep, or attach what was kept.
	for _, it := range pickItems(policies, m.policyAutomation, func(it item) bool { return notPatch(it) && (hasAuto(it) || detached(it)) }) {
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
		it.doc.changed = true
	}

	reports := listItems(docs, "reports")
	isPool := func(prefix string) func(item) bool {
		return func(it item) bool { return strings.HasPrefix(it.name(), prefix) }
	}
	for _, it := range pickItems(reports, m.reportEdit, func(it item) bool { return mapValue(it.node, "query") != nil }) {
		switch randIntN(3) {
		case 0:
			q := mapValue(it.node, "query")
			if q == nil {
				continue
			}
			q.Value = marker + sqlMarker.ReplaceAllString(q.Value, "")
			edits["report_query"]++
		case 1:
			n := mapValue(it.node, "interval")
			i, err := strconv.Atoi(scalarValue(n))
			if err != nil || n == nil {
				continue
			}
			if i%2 == 1 {
				i--
			} else {
				i++
			}
			n.Value, n.Tag = strconv.Itoa(i), "!!int"
			edits["report_interval"]++
		default:
			n := mapValue(it.node, "discard_data")
			if n == nil {
				mapSet(it.node, "discard_data", boolNode(true))
			} else {
				n.Value, n.Tag = strconv.FormatBool(scalarValue(n) != "true"), "!!bool"
			}
			edits["report_discard_data"]++
		}
		it.doc.changed = true
	}
	if len(scope) > 0 {
		toggleScope := func(items []item, n int, key, edit string, skip func(item) bool) {
			for _, it := range pickItems(items, n, func(it item) bool {
				if skip != nil && skip(it) {
					return false
				}
				return ownScope(it.node, key, scope) || !hasLabels(it.node)
			}) {
				if ownScope(it.node, key, scope) {
					mapDelete(it.node, key)
				} else {
					mapSet(it.node, key, strSeq(scope[randIntN(len(scope))]))
				}
				it.doc.changed = true
				edits[edit]++
			}
		}
		toggleScope(reports, m.reportScope, "labels_include_any", "report_scope", isPool(poolReport))
		sw := append(listItems(docs, "software", "packages"), listItems(docs, "software", "fleet_maintained_apps")...)
		toggleScope(sw, m.softwareScope, "labels_exclude_any", "software_scope", nil)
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

// pickItems returns up to n random items that ok accepts.
func pickItems(items []item, n int, ok func(item) bool) []item {
	if n <= 0 || len(items) == 0 {
		return nil
	}
	var out []item
	for _, i := range randPerm(len(items)) {
		if ok(items[i]) {
			out = append(out, items[i])
			if len(out) == n {
				break
			}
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

// ownScope reports whether m's key holds exactly one of the driver's labels: a scope edit the driver made.
func ownScope(m *yaml.Node, key string, labels []string) bool {
	n := mapValue(m, key)
	return n != nil && n.Kind == yaml.SequenceNode && len(n.Content) == 1 && slices.Contains(labels, n.Content[0].Value)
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
