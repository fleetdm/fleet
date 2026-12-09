package servicenow

import (
	"bytes"
	"context"
	"crypto/sha256"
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

// placeholderSerials are values firmware reports when no serial was set.
// Many machines share them, so they can't identify one.
var placeholderSerials = map[string]struct{}{
	"0":                      {},
	"-1":                     {},
	"DEFAULT STRING":         {},
	"N/A":                    {},
	"NONE":                   {},
	"NOT APPLICABLE":         {},
	"NOT SPECIFIED":          {},
	"SYSTEM SERIAL NUMBER":   {},
	"TO BE FILLED BY O.E.M.": {},
	"UNKNOWN":                {},
}

func usableSerial(serial string) string {
	serial = strings.TrimSpace(serial)
	if _, ok := placeholderSerials[strings.ToUpper(serial)]; ok {
		return ""
	}
	return serial
}

type computer struct {
	host     *fleet.ServiceNowHost
	values   map[string]string
	checksum []byte
	// sysID is the CI the host is expected to match, if any.
	sysID string
	class string
}

func newComputer(h *fleet.ServiceNowHost) *computer {
	// A field Fleet has no value for is left out: an empty value would clear it in ServiceNow.
	values := map[string]string{}
	set := func(field, value string) {
		if value != "" {
			values[field] = value
		}
	}
	set("name", fleet.HostDisplayName(h.ComputerName, h.Hostname, h.HardwareModel, h.HardwareSerial))
	set("serial_number", usableSerial(h.HardwareSerial))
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
	set("u_fleet_host_id", strconv.FormatUint(uint64(h.ID), 10))

	// The checksum covers what Fleet knows, not the ServiceNow records it
	// resolves to, so users and models are only looked up for hosts that are
	// written. It leaves out the last seen time, which moves on every check-in.
	sum := sha256.New()
	for _, field := range slices.Sorted(maps.Keys(values)) {
		sum.Write([]byte(field + "\x00" + values[field] + "\x00"))
	}
	for _, input := range []string{
		ptr.ValOrZero(h.IdPUserID), ptr.ValOrZero(h.CustomEmail), ptr.ValOrZero(h.ChromeEmail), ptr.ValOrZero(h.Department),
		h.HardwareVendor, h.HardwareModel,
	} {
		sum.Write([]byte(input + "\x00"))
	}

	values["last_discovered"] = h.SeenTime.UTC().Format(timeFormat)
	return &computer{host: h, values: values, checksum: sum.Sum(nil)}
}

func (c *computer) serial() string {
	return usableSerial(c.host.HardwareSerial)
}

// item is the computer's IRE record. Fleet sends the host's UUID as its own
// key, which ServiceNow matches before any identification rule, so matching
// doesn't depend on the instance's rules after the first write.
func (c *computer) item(values map[string]string) externalsvc.ServiceNowIREItem {
	item := externalsvc.ServiceNowIREItem{ClassName: c.class, Values: values}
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

// identity is all the software pass sends for the computer: enough to match
// it without changing it, and the last seen time, which ServiceNow replaces
// with the time of the write when it's left out.
func (c *computer) identity() map[string]string {
	values := map[string]string{}
	for _, field := range []string{"name", "serial_number", "last_discovered"} {
		if value, ok := c.values[field]; ok {
			values[field] = value
		}
	}
	return values
}

func (r *run) defaultClass(h *fleet.ServiceNowHost) string {
	if r.handheld && fleet.IsMobilePlatform(h.Platform) {
		return classHandheld
	}
	return classComputer
}

func (r *run) due(c *computer) bool {
	h := c.host
	if h.ExternalID == nil || h.SyncedAt == nil || !bytes.Equal(h.Checksum, c.checksum) {
		return true
	}
	if !h.SeenTime.After(*h.SyncedAt) {
		return false
	}
	// Each host refreshes in its own hour of the day, so the hosts written by
	// one large first sync don't all come due together a day later.
	age := r.start.Sub(*h.SyncedAt)
	return age >= refreshAfter || (age >= time.Hour && int(h.ID%24) == r.start.UTC().Hour())
}

func (r *run) writeComputers(ctx context.Context, hosts []*fleet.ServiceNowHost) error {
	var due []*computer
	for _, h := range hosts {
		if c := newComputer(h); r.due(c) {
			due = append(due, c)
		}
	}
	if len(due) == 0 {
		return nil
	}

	if err := r.findCIs(ctx, due); err != nil {
		return err
	}
	due, err := r.owners(ctx, due)
	if err != nil || len(due) == 0 {
		return err
	}
	if err := r.refs.resolve(ctx, due); err != nil {
		return err
	}

	items := make([]externalsvc.ServiceNowIREItem, len(due))
	for i, c := range due {
		items[i] = c.item(c.values)
	}
	results, err := r.client.IdentifyReconcile(ctx, items, false)
	if err != nil {
		return err
	}
	now := r.now()
	for i, result := range results {
		c := due[i]
		err := result.Err()
		if err == nil && len(result.SysID) != 32 {
			err = fmt.Errorf("ServiceNow returned no CI for the record (operation %q)", result.Operation)
		}
		if err != nil {
			r.reject(ctx, c.host.ID, err)
			continue
		}
		r.accepted()
		if err := r.ds.SaveServiceNowHost(ctx, c.host.ID, result.SysID, c.checksum, now); err != nil {
			return ctxerr.Wrap(ctx, err, "save servicenow host")
		}
		r.linked(c.host.ID, result.SysID)
	}
	return nil
}

// findCIs sets each computer's CI and class before it's written. Sending an
// existing CI under a parent class changes its class (a Linux server sent as
// a computer becomes a computer), so Fleet sends the class the CI already has.
func (r *run) findCIs(ctx context.Context, computers []*computer) error {
	var unseen []*computer
	for _, c := range computers {
		c.class = r.defaultClass(c.host)
		if c.host.ExternalID != nil {
			c.sysID = *c.host.ExternalID
		} else {
			unseen = append(unseen, c)
		}
	}

	if len(unseen) > 0 {
		items := make([]externalsvc.ServiceNowIREItem, len(unseen))
		for i, c := range unseen {
			items[i] = c.item(c.values)
		}
		results, err := r.client.IdentifyReconcile(ctx, items, true)
		if err != nil {
			return err
		}
		for i, result := range results {
			if result.Matched() {
				unseen[i].sysID = result.SysID
			}
		}
	}

	var sysIDs []string
	for _, c := range computers {
		if c.sysID != "" {
			sysIDs = append(sysIDs, c.sysID)
		}
	}
	classes, err := r.classes(ctx, sysIDs)
	if err != nil {
		return err
	}
	for _, c := range computers {
		if class, ok := classes[c.sysID]; ok {
			c.class = class
		}
	}
	return nil
}

type claim struct {
	hostID uint
	serial string
	seen   time.Time
	// linked means Fleet already wrote this host to the CI.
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

// claimKey groups the hosts that would write the same CI: the CI itself, or
// for hosts about to be created, what ServiceNow would match them on.
func (c *computer) claimKey() string {
	switch serial := c.serial(); {
	case c.sysID != "":
		return c.sysID
	case serial != "":
		return "serial:" + strings.ToLower(serial)
	default:
		return "name:" + strings.ToLower(c.values["name"])
	}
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

// owners drops the hosts that would overwrite another Fleet host's CI.
func (r *run) owners(ctx context.Context, computers []*computer) ([]*computer, error) {
	claims := map[string][]claim{}
	inPage := map[uint]struct{}{}
	var sysIDs []string
	for _, c := range computers {
		claims[c.claimKey()] = append(claims[c.claimKey()], c.claim())
		inPage[c.host.ID] = struct{}{}
		if c.sysID != "" {
			sysIDs = append(sysIDs, c.sysID)
		}
	}
	linked, err := r.ds.ListServiceNowLinkedHosts(ctx, sysIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list hosts linked to servicenow computers")
	}
	for _, l := range linked {
		if _, ok := inPage[l.HostID]; !ok {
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
		if !yields && r.reserve(mine.hostID, c.claimKey()) {
			owners = append(owners, c)
		}
	}
	return owners, nil
}
