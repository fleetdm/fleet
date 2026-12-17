package servicenow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
)

// Many machines share a placeholder serial, so ServiceNow would match them
// all to one computer. "-1" is osquery's default serial, which Fleet's list
// doesn't have.
func usableSerial(serial string) string {
	serial = strings.TrimSpace(serial)
	if serial == "-1" || fleet.IsPlaceholderHardwareSerial(serial) {
		return ""
	}
	return serial
}

type computer struct {
	host     *fleet.ServiceNowHostVitals
	values   map[string]string
	checksum []byte
	sysID    string
	class    string
}

func newComputer(h *fleet.ServiceNowHostVitals) *computer {
	// A field Fleet has no value for is left out: an empty value would clear it in ServiceNow.
	values := map[string]string{}
	set := func(field, value string) {
		if value != "" {
			values[field] = value
		}
	}
	set("name", fleet.HostDisplayName(h.ComputerName, h.Hostname, h.HardwareModel, h.HardwareSerial))
	set("serial_number", usableSerial(h.HardwareSerial))
	// Only server classes have host_name. ServiceNow ignores it on the others.
	set("host_name", h.Hostname)
	if strings.Contains(h.Hostname, ".") {
		set("fqdn", h.Hostname)
	}
	set("os", h.Platform)
	set("os_version", h.OSVersion)
	set("ip_address", h.PrimaryIP)
	set("mac_address", h.PrimaryMac)
	set("cpu_type", h.CPUBrand)
	if h.Memory > 0 {
		set("ram", strconv.FormatInt(h.Memory/(1024*1024), 10))
	}
	if h.GigsTotalDiskSpace > 0 {
		set("disk_space", strconv.FormatFloat(h.GigsTotalDiskSpace, 'f', 2, 64))
	}

	// The checksum covers what Fleet knows, not the ServiceNow user it
	// resolves to, so users are only looked up for hosts that are written. It
	// leaves out the last seen time, which moves on every check-in.
	sum := sha256.New()
	for _, field := range slices.Sorted(maps.Keys(values)) {
		sum.Write([]byte(field + "\x00" + values[field] + "\x00"))
	}
	sum.Write([]byte(ptr.ValOrZero(h.IdPUsername)))

	values["last_discovered"] = h.SeenTime.UTC().Format(timeFormat)
	return &computer{host: h, values: values, checksum: sum.Sum(nil), class: classComputer}
}

func (c *computer) serial() string {
	return usableSerial(c.host.HardwareSerial)
}

// item is the computer's IRE record. Fleet sends the host's UUID as its own
// key, which ServiceNow matches before any identification rule, so matching
// doesn't depend on the instance's rules after the first write.
func (c *computer) item() externalsvc.ServiceNowIREItem {
	item := externalsvc.ServiceNowIREItem{ClassName: c.class, Values: c.values}
	if c.host.UUID != "" {
		item.Source = &externalsvc.ServiceNowIRESource{Name: externalsvc.ServiceNowDiscoverySource, NativeKey: c.host.UUID}
	}
	if serial := c.serial(); serial != "" {
		// The default hardware rule matches a serial number together with its type.
		item.Lookup = []externalsvc.ServiceNowIRERelated{{
			ClassName: "cmdb_serial_number",
			Values:    map[string]string{"serial_number": serial, "serial_number_type": "system", "valid": "true"},
		}}
	}
	return item
}

func (r *run) needsUpdate(c *computer) bool {
	h := c.host
	if h.ExternalID == nil || h.SyncedAt == nil || !bytes.Equal(h.Checksum, c.checksum) {
		return true
	}
	if !h.SeenTime.After(*h.SyncedAt) {
		return false
	}
	// Each host refreshes in its own hour of the day, so the hosts written by
	// one large first sync aren't all refreshed together a day later.
	age := r.start.Sub(*h.SyncedAt)
	return age >= refreshAfter || (age >= time.Hour && int(h.ID%24) == r.start.UTC().Hour())
}

func (r *run) write(ctx context.Context, computers []*computer) error {
	computers, err := r.findCIs(ctx, computers)
	if err != nil {
		return err
	}
	if computers, err = r.owners(ctx, computers); err != nil || len(computers) == 0 {
		return err
	}
	if err := r.assign(ctx, computers); err != nil {
		return err
	}

	results, err := r.reconcile(ctx, computers, false)
	if err != nil {
		return err
	}
	// ServiceNow picks the CI again when it writes, and it can pick one the
	// dry run didn't find: a record added or renamed in between. That CI can
	// be another host's, linked by an earlier run or written in this one.
	var unexpected []string
	for i, result := range results {
		if result.Matched() && result.SysID != computers[i].sysID {
			unexpected = append(unexpected, result.SysID)
		}
	}
	linked, err := r.ds.ListServiceNowLinkedHosts(ctx, unexpected)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list servicenow linked hosts")
	}

	now := r.clock.Now()
	for i, result := range results {
		c := computers[i]
		err := result.Err()
		if err == nil && len(result.SysID) != 32 {
			err = fmt.Errorf("ServiceNow returned no CI for the record (operation %q)", result.Operation)
		}
		if err != nil {
			r.reject(ctx, c.host, err)
			continue
		}
		r.accept()
		taken := slices.ContainsFunc(linked, func(l *fleet.ServiceNowLinkedHost) bool {
			return l.ExternalID == result.SysID && l.HostID != c.host.ID
		})
		// The write can't be taken back: the CI has this host's values until
		// its own host is written again. Without a link, this host is looked
		// at again by the next run, which sees the other host's.
		if taken || !r.keep(c.host.ID, result.SysID) {
			r.logger.WarnContext(ctx, "not linking host to servicenow computer: it belongs to another host",
				"host_id", c.host.ID, "sys_id", result.SysID)
			continue
		}
		if err := r.ds.SaveServiceNowHost(ctx, c.host.ID, result.SysID, c.checksum, now); err != nil {
			return ctxerr.Wrap(ctx, err, "save servicenow host")
		}
	}
	return nil
}

// reconcile sends the computers through the IRE and returns one result for
// each. It takes more than one request when:
//   - two computers share a name or a serial number. ServiceNow rejects both
//     as duplicates, even when it would match them to different CIs.
//   - ServiceNow rejects a record. It then abandons the others in the request
//     without looking at them, so they're sent again without it.
func (r *run) reconcile(ctx context.Context, computers []*computer, dryRun bool) ([]externalsvc.ServiceNowIREResultItem, error) {
	results := make([]externalsvc.ServiceNowIREResultItem, len(computers))
	pending := make([]int, len(computers))
	for i := range pending {
		pending[i] = i
	}
	for len(pending) > 0 {
		var send, wait []int
		taken := map[string]struct{}{}
		for _, i := range pending {
			keys := computers[i].duplicateKeys()
			if slices.ContainsFunc(keys, func(key string) bool { _, ok := taken[key]; return ok }) {
				wait = append(wait, i)
				continue
			}
			for _, key := range keys {
				taken[key] = struct{}{}
			}
			send = append(send, i)
		}

		items := make([]externalsvc.ServiceNowIREItem, len(send))
		for j, i := range send {
			items[j] = computers[i].item()
		}
		out, err := r.client.IdentifyReconcile(ctx, items, dryRun)
		if err != nil {
			return nil, err
		}

		var abandoned []int
		for j, i := range send {
			results[i] = out[j]
			if isAbandoned(out[j]) {
				abandoned = append(abandoned, i)
			}
		}
		// When no record was rejected there's nothing to leave out, so the
		// abandoned ones keep their result instead of being sent forever.
		if len(abandoned) == len(send) {
			abandoned = nil
		}
		pending = slices.Concat(abandoned, wait)
	}
	return results, nil
}

func (c *computer) duplicateKeys() []string {
	keys := []string{c.nameKey()}
	if serial := c.serial(); serial != "" {
		keys = append(keys, "serial:"+strings.ToLower(serial))
	}
	return keys
}

func isAbandoned(result externalsvc.ServiceNowIREResultItem) bool {
	if len(result.Errors) == 0 {
		return false
	}
	return !slices.ContainsFunc(result.Errors, func(e externalsvc.ServiceNowIREError) bool { return e.Code != "ABANDONED" })
}

// findCIs sets the CI and class of each computer before it's written, and
// returns the ones that can be. Sending an existing CI under a parent class
// changes its class (a Linux server sent as a computer becomes a computer), so
// Fleet sends the class the CI already has, and doesn't write to a CI whose
// class it can't read.
func (r *run) findCIs(ctx context.Context, computers []*computer) ([]*computer, error) {
	var linked, unseen []*computer
	for _, c := range computers {
		if c.host.ExternalID != nil {
			c.sysID = *c.host.ExternalID
			linked = append(linked, c)
		} else {
			unseen = append(unseen, c)
		}
	}
	// A linked CI that isn't returned was deleted in ServiceNow, or the
	// integration user can't read it. Asking ServiceNow again tells which.
	missing, err := r.setClasses(ctx, linked)
	if err != nil {
		return nil, err
	}
	for _, c := range missing {
		c.sysID = ""
	}
	unseen = append(unseen, missing...)
	if len(unseen) == 0 {
		return computers, nil
	}

	results, err := r.reconcile(ctx, unseen, true)
	if err != nil {
		return nil, err
	}
	rejected := map[*computer]struct{}{}
	var matched []*computer
	for i, result := range results {
		switch err := result.Err(); {
		case err != nil:
			// Without knowing which CI it matches, a write could change that CI's class.
			r.reject(ctx, unseen[i].host, err)
			rejected[unseen[i]] = struct{}{}
		case result.Matched():
			unseen[i].sysID = result.SysID
			matched = append(matched, unseen[i])
		}
	}
	unreadable, err := r.setClasses(ctx, matched)
	if err != nil {
		return nil, err
	}
	for _, c := range unreadable {
		r.reject(ctx, c.host, errUnreadableClass)
		rejected[c] = struct{}{}
	}
	return slices.DeleteFunc(computers, func(c *computer) bool {
		_, ok := rejected[c]
		return ok
	}), nil
}

var errUnreadableClass = errors.New("the host matches a ServiceNow computer whose class the integration user can't read, so it wasn't written")

// setClasses gives each computer the class of its CI, and returns the
// computers whose CI ServiceNow didn't return.
func (r *run) setClasses(ctx context.Context, computers []*computer) ([]*computer, error) {
	if len(computers) == 0 {
		return nil, nil
	}
	sysIDs := make([]string, len(computers))
	for i, c := range computers {
		sysIDs[i] = c.sysID
	}
	rows, err := r.client.Query(ctx, "cmdb_ci", "sys_idIN"+strings.Join(sysIDs, ","), "sys_id", "sys_class_name")
	if err != nil {
		return nil, err
	}
	classes := make(map[string]string, len(rows))
	for _, row := range rows {
		classes[row["sys_id"]] = row["sys_class_name"]
	}
	var missing []*computer
	for _, c := range computers {
		if class := classes[c.sysID]; class != "" {
			c.class = class
		} else {
			missing = append(missing, c)
		}
	}
	return missing, nil
}

type claim struct {
	hostID uint
	serial string
	seen   time.Time
	linked bool
}

func (c *computer) claim() claim {
	h := c.host
	return claim{
		hostID: h.ID,
		serial: c.serial(),
		seen:   h.SeenTime,
		linked: c.sysID != "" && h.ExternalID != nil && *h.ExternalID == c.sysID,
	}
}

// Hosts that would write the same CI share a key: the CI itself, or for hosts
// about to be created, what ServiceNow would match them on.
func (c *computer) claimKey() string {
	if c.sysID != "" {
		return c.sysID
	}
	return c.identityKey()
}

func (c *computer) identityKey() string {
	if serial := c.serial(); serial != "" {
		return "serial:" + strings.ToLower(serial)
	}
	return c.nameKey()
}

func (c *computer) nameKey() string {
	return "name:" + strings.ToLower(c.values["name"])
}

// matchKeys are what ServiceNow matches a host without a CI on: Fleet's key
// for it, then its serial number, or its name when it has none.
func (c *computer) matchKeys() []string {
	keys := []string{c.identityKey()}
	if c.host.UUID != "" {
		keys = append(keys, "uuid:"+strings.ToLower(c.host.UUID))
	}
	return keys
}

// yieldsTo decides which of two hosts writes a CI both match. The same serial
// means one machine enrolled twice, so the enrollment seen last wins. Anything
// else is two machines ServiceNow can't tell apart (no serial and the same
// name), so the host already on the CI keeps it.
func (a claim) yieldsTo(b claim) bool {
	if a.serial != "" && strings.EqualFold(a.serial, b.serial) && !a.seen.Equal(b.seen) {
		return b.seen.After(a.seen)
	}
	if a.linked != b.linked {
		return b.linked
	}
	return b.hostID < a.hostID
}

// owners returns the computers this batch may write. It leaves out a host
// that would overwrite another Fleet host's record, which happens when two
// hosts match the same ServiceNow computer: one machine enrolled twice (same
// serial number), or two machines ServiceNow can't tell apart (no serial
// number and the same name).
//
// The other host can be in this batch, in another batch of this run, or
// linked to the record by an earlier run, so all three are checked. A host
// that's left out isn't written, and it's looked at again on the next run.
//
// ServiceNow matches a record by Fleet's key for the host (its UUID), then by
// serial number, then by name unless both records have a serial number.
func (r *run) owners(ctx context.Context, computers []*computer) ([]*computer, error) {
	claims := map[string][]claim{}
	inBatch := map[uint]struct{}{}
	var sysIDs []string
	for _, c := range computers {
		claims[c.claimKey()] = append(claims[c.claimKey()], c.claim())
		inBatch[c.host.ID] = struct{}{}
		if c.sysID != "" {
			sysIDs = append(sysIDs, c.sysID)
		}
	}
	linked, err := r.ds.ListServiceNowLinkedHosts(ctx, sysIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list hosts linked to servicenow computers")
	}
	for _, l := range linked {
		if _, ok := inBatch[l.HostID]; !ok {
			claims[l.ExternalID] = append(claims[l.ExternalID],
				claim{hostID: l.HostID, serial: usableSerial(l.HardwareSerial), seen: l.SeenTime, linked: true})
		}
	}

	owners := computers[:0]
	for _, c := range computers {
		mine, yields := c.claim(), false
		for _, other := range claims[c.claimKey()] {
			if other.hostID != mine.hostID && mine.yieldsTo(other) {
				r.logger.WarnContext(ctx, "not sending host to servicenow: it matches the same computer as another host",
					"host_id", mine.hostID, "other_host_id", other.hostID, "sys_id", c.sysID)
				yields = true
				break
			}
		}
		if !yields && r.reserve(c) {
			owners = append(owners, c)
		}
	}
	return owners, nil
}

const tableUser = "sys_user"

// Without a matching user the field is left out, which leaves Assigned to in
// ServiceNow as it is.
func (r *run) assign(ctx context.Context, computers []*computer) error {
	wanted := map[string]struct{}{}
	for _, c := range computers {
		// A comma or a caret would split the list of values in the query.
		if username := c.username(); username != "" && !strings.ContainsAny(username, ",^") {
			wanted[username] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	users := map[string]string{}
	unfiltered := false
	query := "emailIN" + strings.Join(slices.Sorted(maps.Keys(wanted)), ",")
	err := r.client.QueryPages(ctx, tableUser, query, []string{"sys_id", "email"}, func(page []map[string]string) bool {
		for _, row := range page {
			email := strings.ToLower(row["email"])
			if _, ok := wanted[email]; !ok {
				unfiltered = true
				return false
			}
			if _, ok := users[email]; !ok {
				users[email] = row["sys_id"]
			}
		}
		return true
	})
	if err != nil {
		return err
	}
	if unfiltered {
		// ServiceNow drops a filter on a field the user can't read and returns every user.
		return &externalsvc.ServiceNowError{Err: errors.New(
			"ServiceNow ignored the email filter on the user table (sys_user). Check that the integration user can read user emails")}
	}
	for _, c := range computers {
		if id := users[c.username()]; id != "" {
			c.values["assigned_to"] = id
		}
	}
	return nil
}

func (c *computer) username() string {
	return strings.ToLower(strings.TrimSpace(ptr.ValOrZero(c.host.IdPUsername)))
}
