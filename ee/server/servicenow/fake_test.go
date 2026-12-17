package servicenow

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
)

const (
	fakeAPIKey      = "test-key"
	classLinux      = "cmdb_ci_linux_server"
	fakeChoiceTable = "sys_choice"
)

// fakeServiceNow stands in for an instance. It reproduces what was measured
// on a developer instance: matching by Fleet's key, then serial number, then
// name; duplicates in one request; and records abandoned after a rejection.
type fakeServiceNow struct {
	*httptest.Server
	requests atomic.Int32

	mu         sync.Mutex
	fields     map[string][]string
	rows       map[string][]map[string]string
	sourceKeys map[string]string
	nextID     int
	// writes holds the names sent in each write request, in order.
	writes     [][]string
	dryRuns    int
	rejectName string
	// rejectDryRunOnly limits rejectName to dry runs.
	rejectDryRunOnly bool
	// failWrites is how many write requests to answer with a 500, after skipWrites of them.
	skipWrites  int
	failWrites  int
	failAll     bool
	failMessage string
	// ignoreUserFilter answers a user query the way ServiceNow does when the
	// integration user can't read the filtered field.
	ignoreUserFilter bool
	onWrite          func()
	// afterWrite runs once a write was applied, before it's answered, without
	// the lock: the time a response is on its way back to Fleet.
	afterWrite func(names []string)
	// hidden holds the CIs the integration user can't read. They still match.
	hidden map[string]bool
}

var ciFields = []string{
	"sys_id", "sys_class_name", "name", "serial_number", "host_name", "fqdn", "os", "os_version", "ip_address",
	"mac_address", "cpu_type", "ram", "disk_space", "last_discovered", "discovery_source", "asset_tag", "assigned_to",
}

func newFakeServiceNow(t *testing.T) *fakeServiceNow {
	f := &fakeServiceNow{
		fields: map[string][]string{
			"cmdb_ci":       ciFields,
			classComputer:   ciFields,
			classLinux:      ciFields,
			fakeChoiceTable: {"name", "element", "value", "label"},
			tableUser:       {"sys_id", "email"},
		},
		rows:       map[string][]map[string]string{},
		sourceKeys: map[string]string{},
	}
	f.insert(fakeChoiceTable, map[string]string{
		"name": "cmdb_ci", "element": "discovery_source", "value": externalsvc.ServiceNowDiscoverySource, "label": "Fleet",
	})
	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func TestMain(m *testing.M) {
	// Fleet's HTTP clients are built on http.DefaultTransport, so that's where the
	// test certificate (shared by all httptest TLS servers) has to be trusted.
	// Once for the package: tests with a database run in parallel.
	srv := httptest.NewTLSServer(nil)
	http.DefaultTransport = srv.Client().Transport
	code := m.Run()
	srv.Close()
	os.Exit(code)
}

func (f *fakeServiceNow) insert(table string, values map[string]string) map[string]string {
	f.nextID++
	row := map[string]string{"sys_id": fmt.Sprintf("%032x", f.nextID)}
	maps.Copy(row, values)
	if _, ok := row["sys_class_name"]; !ok && strings.HasPrefix(table, "cmdb_ci") {
		row["sys_class_name"] = table
	}
	f.rows[f.store(table)] = append(f.rows[f.store(table)], row)
	return row
}

func (f *fakeServiceNow) store(table string) string {
	if strings.HasPrefix(table, "cmdb_ci") {
		return "cmdb_ci"
	}
	return table
}

func (f *fakeServiceNow) cis() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.rows["cmdb_ci"])
}

func (f *fakeServiceNow) ci(field, value string) map[string]string {
	for _, row := range f.cis() {
		if row[field] == value {
			return row
		}
	}
	return nil
}

func (f *fakeServiceNow) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeServiceNow) written() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.writes)
}

func (f *fakeServiceNow) resetLog() {
	f.set(func() { f.writes, f.dryRuns = nil, 0 })
}

func (f *fakeServiceNow) dryRunCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dryRuns
}

// delete removes a CI. The caller holds the lock.
func (f *fakeServiceNow) delete(sysID string) {
	f.rows["cmdb_ci"] = slices.DeleteFunc(f.rows["cmdb_ci"], func(row map[string]string) bool { return row["sys_id"] == sysID })
	maps.DeleteFunc(f.sourceKeys, func(_, id string) bool { return id == sysID })
}

func (f *fakeServiceNow) fail(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}, "status": "failure"})
}

func (f *fakeServiceNow) serve(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("x-sn-apikey") != fakeAPIKey {
		f.fail(w, http.StatusUnauthorized, "User is not authenticated")
		return
	}
	if f.failAll {
		f.fail(w, http.StatusInternalServerError, cmp.Or(f.failMessage, "instance is down"))
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/now/")
	switch {
	case strings.HasPrefix(path, "identifyreconcile"):
		f.identifyReconcile(w, r, strings.HasSuffix(path, "/query"))
	case strings.HasPrefix(path, "table/"):
		table := strings.TrimPrefix(path, "table/")
		if _, ok := f.fields[table]; !ok {
			f.fail(w, http.StatusBadRequest, "Invalid table "+table)
			return
		}
		f.query(w, r, table)
	default:
		f.fail(w, http.StatusNotFound, "no such API")
	}
}

func (f *fakeServiceNow) query(w http.ResponseWriter, r *http.Request, table string) {
	fields := f.fields[table]
	var matches []func(map[string]string) bool
	for cond := range strings.SplitSeq(r.URL.Query().Get("sysparm_query"), "^") {
		field, list, ok := strings.Cut(cond, "IN")
		if !ok || !slices.Contains(fields, field) || (table == tableUser && f.ignoreUserFilter) {
			continue
		}
		values := strings.Split(strings.ToLower(list), ",")
		matches = append(matches, func(row map[string]string) bool {
			return slices.Contains(values, strings.ToLower(row[field]))
		})
	}

	matched := []map[string]string{}
	for _, row := range f.rows[f.store(table)] {
		if f.hidden[row["sys_id"]] || slices.ContainsFunc(matches, func(match func(map[string]string) bool) bool { return !match(row) }) {
			continue
		}
		out := map[string]string{}
		for field := range strings.SplitSeq(r.URL.Query().Get("sysparm_fields"), ",") {
			if slices.Contains(fields, field) {
				out[field] = row[field]
			}
		}
		matched = append(matched, out)
	}

	offset, _ := strconv.Atoi(r.URL.Query().Get("sysparm_offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("sysparm_limit"))
	w.Header().Set("X-Total-Count", strconv.Itoa(len(matched)))
	_ = json.NewEncoder(w).Encode(map[string]any{"result": matched[min(offset, len(matched)):min(offset+limit, len(matched))]})
}

type fakeResult struct {
	ClassName string              `json:"className"`
	Operation string              `json:"operation,omitempty"`
	SysID     string              `json:"sysId,omitempty"`
	Errors    []map[string]string `json:"errors,omitempty"`
}

func (f *fakeServiceNow) identifyReconcile(w http.ResponseWriter, r *http.Request, dryRun bool) {
	var body struct {
		Items []externalsvc.ServiceNowIREItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var names []string
	if dryRun {
		f.dryRuns++
	} else {
		if f.onWrite != nil {
			f.onWrite()
		}
		if f.skipWrites > 0 {
			f.skipWrites--
		} else if f.failWrites > 0 {
			f.failWrites--
			f.fail(w, http.StatusInternalServerError, "write failed")
			return
		}
		names = make([]string, len(body.Items))
		for i, item := range body.Items {
			names[i] = item.Values["name"]
		}
		f.writes = append(f.writes, names)
	}

	source := r.URL.Query().Get("sysparm_data_source")
	sourceKnown := slices.ContainsFunc(f.rows[fakeChoiceTable], func(choice map[string]string) bool { return choice["value"] == source })

	results := make([]fakeResult, len(body.Items))
	rejected := false
	reject := func(i int, code, message string) {
		results[i] = fakeResult{ClassName: body.Items[i].ClassName, Errors: []map[string]string{{"error": code, "message": message}}}
		rejected = true
	}
	seen := map[string]int{}
	for i, item := range body.Items {
		for _, field := range []string{"serial_number", "name"} {
			value := strings.ToLower(item.Values[field])
			if value == "" {
				continue
			}
			if first, ok := seen[field+"\x00"+value]; ok {
				message := fmt.Sprintf("Found duplicate items in the payload (index %d and %d), using className [cmdb_ci_hardware] and fields [%s]", first, i, field)
				reject(first, "DUPLICATE_PAYLOAD_RECORDS", message)
				reject(i, "DUPLICATE_PAYLOAD_RECORDS", message)
			} else {
				seen[field+"\x00"+value] = i
			}
		}
		switch {
		case f.fields[item.ClassName] == nil:
			reject(i, "IDENTIFICATION_RULE_MISSING", "Non-CMDB CI class is not allowed as top level item")
		case f.rejectName != "" && strings.HasPrefix(item.Values["name"], f.rejectName) && (dryRun || !f.rejectDryRunOnly):
			reject(i, "IDENTIFICATION_RULE_MISSING", "the record was rejected")
		}
	}
	for i, item := range body.Items {
		switch {
		case len(results[i].Errors) > 0:
		case rejected:
			results[i] = fakeResult{ClassName: item.ClassName, Errors: []map[string]string{{"error": "ABANDONED", "message": "Abandoned due to too many errors"}}}
		case !dryRun && !sourceKnown:
			// Unlike the rejections above, this one doesn't abandon the other records.
			results[i] = fakeResult{ClassName: item.ClassName, Errors: []map[string]string{{"error": "INVALID_INPUT_DATA", "message": "invalid data source [" + source + "]"}}}
		default:
			results[i] = f.reconcile(item, source, dryRun)
		}
	}
	if hook := f.afterWrite; hook != nil && !dryRun {
		func() {
			f.mu.Unlock()
			defer f.mu.Lock()
			hook(names)
		}()
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"items": results}})
}

func (f *fakeServiceNow) reconcile(item externalsvc.ServiceNowIREItem, source string, dryRun bool) fakeResult {
	res := fakeResult{ClassName: item.ClassName, Operation: "INSERT"}
	ci := f.match(item)
	if ci != nil {
		res.Operation, res.SysID = "UPDATE", ci["sys_id"]
	}
	if dryRun {
		return res
	}
	if ci == nil {
		ci = f.insert("cmdb_ci", map[string]string{})
		res.SysID = ci["sys_id"]
	}
	maps.Copy(ci, item.Values)
	ci["sys_class_name"], ci["discovery_source"] = item.ClassName, source
	if item.Source != nil {
		f.sourceKeys[item.Source.Name+"\x00"+item.Source.NativeKey] = ci["sys_id"]
	}
	return res
}

func (f *fakeServiceNow) match(item externalsvc.ServiceNowIREItem) map[string]string {
	if item.Source != nil {
		if sysID, ok := f.sourceKeys[item.Source.Name+"\x00"+item.Source.NativeKey]; ok {
			for _, ci := range f.rows["cmdb_ci"] {
				if ci["sys_id"] == sysID {
					return ci
				}
			}
		}
	}
	serial, name := item.Values["serial_number"], item.Values["name"]
	for _, ci := range f.rows["cmdb_ci"] {
		if serial != "" && ci["serial_number"] == serial {
			return ci
		}
	}
	// A record with a serial number doesn't match another one's CI by name.
	for _, ci := range f.rows["cmdb_ci"] {
		if name != "" && strings.EqualFold(ci["name"], name) && (serial == "" || ci["serial_number"] == "") {
			return ci
		}
	}
	return nil
}
