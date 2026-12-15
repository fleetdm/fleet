package servicenow

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
)

const (
	fakeAPIKey      = "test-key"
	classLinux      = "cmdb_ci_linux_server"
	fakeChoiceTable = "sys_choice"
	// fakeWriteTime stands for the time of the write, which ServiceNow puts in
	// a CI's last discovered time when a record doesn't carry one.
	fakeWriteTime = "time of the write"
)

type fakeWrite struct {
	name    string
	class   string
	values  map[string]string
	related []map[string]string
}

// fakeServiceNow stands in for an instance. It reproduces the behaviors the
// sync depends on, each one observed on a real instance: records match on the
// sender's own key before the instance's rules, a filter on an unknown field
// is ignored, an update takes the class it's sent with, a software
// installation is created inactive unless it's sent as active, and a write
// without a last discovered time sets it to the time of the write.
type fakeServiceNow struct {
	*httptest.Server

	mu         sync.Mutex
	fields     map[string][]string
	rows       map[string][]map[string]string
	sourceKeys map[string]string
	nextID     int
	writes     []fakeWrite
	deletes    []string
	reads      map[string]int
	rejectName string
	denyDelete bool
}

var ciFields = []string{
	"sys_id", "sys_class_name", "name", "serial_number", "host_name", "fqdn", "os", "os_version", "ip_address",
	"mac_address", "cpu_type", "ram", "disk_space", "last_discovered", "discovery_source", "asset_tag",
	"assigned_to", "department", "manufacturer", "model_id", "u_fleet_host_id",
}

func newFakeServiceNow(t *testing.T) *fakeServiceNow {
	f := &fakeServiceNow{
		fields: map[string][]string{
			"cmdb_ci":       ciFields,
			classComputer:   ciFields,
			classLinux:      ciFields,
			fakeChoiceTable: {"name", "element", "value", "label"},
			tableUser:       {"sys_id", "email", fieldIdPUserID},
			tableCompany:    {"sys_id", "name"},
			tableDepartment: {"sys_id", "name"},
			tableModel:      {"sys_id", "name", "model_number"},
			tableSoftware: {
				"sys_id", "installed_on", "display_name", "version", "discovery_source", "active", "publisher",
				"last_used", "last_scanned", "install_location", "u_bundle_identifier", "u_apple_team_id",
			},
		},
		rows:       map[string][]map[string]string{},
		sourceKeys: map[string]string{},
		reads:      map[string]int{},
	}
	f.insert(fakeChoiceTable, map[string]string{
		"name": "cmdb_ci", "element": "discovery_source", "value": externalsvc.ServiceNowDiscoverySource, "label": "Fleet",
	})
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServiceNow) insert(table string, values map[string]string) string {
	f.nextID++
	row := map[string]string{"sys_id": fmt.Sprintf("%032x", f.nextID)}
	maps.Copy(row, values)
	if _, ok := row["sys_class_name"]; !ok && strings.HasPrefix(table, "cmdb_ci") {
		row["sys_class_name"] = table
	}
	f.rows[f.store(table)] = append(f.rows[f.store(table)], row)
	return row["sys_id"]
}

func (f *fakeServiceNow) create(table string, values map[string]string) map[string]string {
	sysID := f.insert(table, values)
	for _, row := range f.rows[f.store(table)] {
		if row["sys_id"] == sysID {
			return row
		}
	}
	return map[string]string{}
}

// store is where a table's rows live: every CI class shares one store, as
// they share ServiceNow's cmdb_ci table.
func (f *fakeServiceNow) store(table string) string {
	if strings.HasPrefix(table, "cmdb_ci") {
		return "cmdb_ci"
	}
	return table
}

func (f *fakeServiceNow) all(table string) []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []map[string]string
	for _, row := range f.rows[f.store(table)] {
		if table == f.store(table) || row["sys_class_name"] == table {
			rows = append(rows, row)
		}
	}
	return rows
}

func (f *fakeServiceNow) find(table, field, value string) map[string]string {
	for _, row := range f.all(table) {
		if row[field] == value {
			return row
		}
	}
	return nil
}

func (f *fakeServiceNow) resetLog() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes, f.deletes, f.reads = nil, nil, map[string]int{}
}

func (f *fakeServiceNow) fail(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}, "status": "failure"})
}

func (f *fakeServiceNow) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("x-sn-apikey") != fakeAPIKey {
		f.fail(w, http.StatusUnauthorized, "User is not authenticated")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/now/")
	switch {
	case strings.HasPrefix(path, "identifyreconcile"):
		f.identifyReconcile(w, r, strings.HasSuffix(path, "/query"))
	case strings.HasPrefix(path, "table/"):
		table, sysID, _ := strings.Cut(strings.TrimPrefix(path, "table/"), "/")
		if _, ok := f.fields[table]; !ok {
			f.fail(w, http.StatusBadRequest, "Invalid table "+table)
			return
		}
		if r.Method == http.MethodDelete {
			f.delete(w, table, sysID)
			return
		}
		f.query(w, r, table)
	default:
		f.fail(w, http.StatusNotFound, "no such API")
	}
}

func (f *fakeServiceNow) delete(w http.ResponseWriter, table, sysID string) {
	if f.denyDelete {
		f.fail(w, http.StatusForbidden, "Operation Failed")
		return
	}
	rows := f.rows[table]
	for i, row := range rows {
		if row["sys_id"] == sysID {
			f.rows[table] = append(rows[:i:i], rows[i+1:]...)
			f.deletes = append(f.deletes, row["display_name"]+" "+row["version"])
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	f.fail(w, http.StatusNotFound, "No Record found")
}

func (f *fakeServiceNow) query(w http.ResponseWriter, r *http.Request, table string) {
	f.reads[table]++
	fields := f.fields[table]
	known := func(field string) bool { return slices.Contains(fields, field) }

	// Conditions are ANDed, except one that starts with OR, which joins the one before it.
	var groups [][]func(map[string]string) bool
	for cond := range strings.SplitSeq(r.URL.Query().Get("sysparm_query"), "^") {
		or := strings.HasPrefix(cond, "OR") && !strings.HasPrefix(cond, "ORDERBY")
		cond = strings.TrimPrefix(cond, "OR")
		var match func(map[string]string) bool
		if field, value, ok := strings.Cut(cond, "="); ok {
			match = func(row map[string]string) bool { return strings.EqualFold(row[field], value) }
			if !known(field) {
				match = nil
			}
		} else if field, list, ok := strings.Cut(cond, "IN"); ok && known(field) {
			values := strings.Split(strings.ToLower(list), ",")
			match = func(row map[string]string) bool {
				for _, value := range values {
					if strings.ToLower(row[field]) == value {
						return true
					}
				}
				return false
			}
		}
		switch {
		case match == nil:
		case or && len(groups) > 0:
			groups[len(groups)-1] = append(groups[len(groups)-1], match)
		default:
			groups = append(groups, []func(map[string]string) bool{match})
		}
	}

	matched := []map[string]string{}
	for _, row := range f.rows[f.store(table)] {
		ok := table == f.store(table) || row["sys_class_name"] == table
		for _, group := range groups {
			any := false
			for _, match := range group {
				any = any || match(row)
			}
			ok = ok && any
		}
		if !ok {
			continue
		}
		out := map[string]string{}
		for field := range strings.SplitSeq(r.URL.Query().Get("sysparm_fields"), ",") {
			if known(field) {
				out[field] = row[field]
			}
		}
		matched = append(matched, out)
	}

	offset, _ := strconv.Atoi(r.URL.Query().Get("sysparm_offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("sysparm_limit"))
	offset = min(offset, len(matched))
	w.Header().Set("X-Total-Count", strconv.Itoa(len(matched)))
	_ = json.NewEncoder(w).Encode(map[string]any{"result": matched[min(offset, len(matched)):min(offset+limit, len(matched))]})
}

func (f *fakeServiceNow) identifyReconcile(w http.ResponseWriter, r *http.Request, dryRun bool) {
	var body struct {
		Items []externalsvc.ServiceNowIREItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.fail(w, http.StatusBadRequest, err.Error())
		return
	}
	source := r.URL.Query().Get("sysparm_data_source")
	sourceKnown := false
	for _, choice := range f.rows[fakeChoiceTable] {
		sourceKnown = sourceKnown || choice["value"] == source
	}

	type result struct {
		ClassName    string              `json:"className"`
		Operation    string              `json:"operation,omitempty"`
		SysID        string              `json:"sysId,omitempty"`
		Errors       []map[string]string `json:"errors,omitempty"`
		RelatedItems []map[string]any    `json:"relatedItems,omitempty"`
	}
	results := make([]result, len(body.Items))
	for i, item := range body.Items {
		res := result{ClassName: item.ClassName}
		reject := func(code, message string) {
			res.Errors = []map[string]string{{"error": code, "message": message}}
			results[i] = res
		}
		switch {
		case !dryRun && !sourceKnown:
			reject("INVALID_INPUT_DATA", "invalid data source ["+source+"]")
			continue
		case f.fields[item.ClassName] == nil:
			reject("IDENTIFICATION_RULE_MISSING", "Non-CMDB CI class is not allowed as top level item")
			continue
		case f.rejectName != "" && item.Values["name"] == f.rejectName:
			reject("ABANDONED", "the record was rejected")
			continue
		}

		ci := f.match(item)
		res.Operation = "INSERT"
		if ci != nil {
			res.Operation, res.SysID = "UPDATE", ci["sys_id"]
		}
		if dryRun {
			results[i] = res
			continue
		}

		if ci == nil {
			ci = f.create("cmdb_ci", map[string]string{})
			res.SysID = ci["sys_id"]
		}
		maps.Copy(ci, item.Values)
		if _, ok := item.Values["last_discovered"]; !ok {
			ci["last_discovered"] = fakeWriteTime
		}
		ci["sys_class_name"], ci["discovery_source"] = item.ClassName, source
		if item.Source != nil {
			f.sourceKeys[item.Source.Name+"\x00"+item.Source.NativeKey] = ci["sys_id"]
		}

		write := fakeWrite{name: ci["name"], class: item.ClassName, values: item.Values}
		for _, rel := range item.Related {
			if f.fields[rel.ClassName] == nil {
				reject("INVALID_INPUT_DATA", "invalid related class "+rel.ClassName)
				break
			}
			install := f.matchInstall(ci["sys_id"], rel.Values)
			if install == nil {
				install = f.create(tableSoftware, map[string]string{"installed_on": ci["sys_id"], "active": "false"})
			}
			maps.Copy(install, rel.Values)
			install["discovery_source"] = source
			write.related = append(write.related, rel.Values)
			res.RelatedItems = append(res.RelatedItems, map[string]any{"operation": "INSERT_OR_UPDATE"})
		}
		f.writes = append(f.writes, write)
		results[i] = res
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"items": results}})
}

// match follows the default hardware rule: the sender's key, then the serial
// number, then the name, which only matches when the serial numbers don't conflict.
func (f *fakeServiceNow) match(item externalsvc.ServiceNowIREItem) map[string]string {
	byID := func(sysID string) map[string]string {
		for _, ci := range f.rows["cmdb_ci"] {
			if ci["sys_id"] == sysID {
				return ci
			}
		}
		return nil
	}
	if item.Source != nil {
		if sysID, ok := f.sourceKeys[item.Source.Name+"\x00"+item.Source.NativeKey]; ok {
			if ci := byID(sysID); ci != nil {
				return ci
			}
		}
	}
	serial, name := item.Values["serial_number"], item.Values["name"]
	for _, ci := range f.rows["cmdb_ci"] {
		if serial != "" && ci["serial_number"] == serial {
			return ci
		}
	}
	for _, ci := range f.rows["cmdb_ci"] {
		if name != "" && strings.EqualFold(ci["name"], name) && (serial == "" || ci["serial_number"] == "") {
			return ci
		}
	}
	return nil
}

func (f *fakeServiceNow) matchInstall(ciID string, values map[string]string) map[string]string {
	for _, install := range f.rows[tableSoftware] {
		if install["installed_on"] == ciID && install["version"] == values["version"] &&
			strings.EqualFold(install["display_name"], values["display_name"]) {
			return install
		}
	}
	return nil
}
