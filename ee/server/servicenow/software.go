package servicenow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
)

var softwareInstallFields = []string{
	"sys_id", "installed_on", "display_name", "version", "discovery_source", "active",
	"publisher", "last_used", "install_location", "install_date",
}

// softwareInstall is one software version on a host. ServiceNow keeps one record per
// computer, name, and version, so Fleet's rows for the same name and version
// (two install paths, or two sources) are sent as one.
type softwareInstall struct {
	name       string
	version    string
	publisher  string
	location   string
	lastOpened *time.Time
	installed  *time.Time
}

// ServiceNow matches names regardless of letter case.
func softwareInstallKey(name, version string) string {
	return strings.ToLower(strings.TrimSpace(name)) + "\x00" + strings.TrimSpace(version)
}

func mergeSoftwareInstalls(rows []*fleet.ServiceNowHostSoftware) map[uint]map[string]*softwareInstall {
	byHost := map[uint]map[string]*softwareInstall{}
	for _, row := range rows {
		name := displayName(row)
		if name == "" {
			continue
		}
		installs := byHost[row.HostID]
		if installs == nil {
			installs = map[string]*softwareInstall{}
			byHost[row.HostID] = installs
		}
		key := softwareInstallKey(name, row.Version)
		i := installs[key]
		if i == nil {
			i = &softwareInstall{name: name, version: row.Version}
			installs[key] = i
		}
		i.publisher = lesser(i.publisher, row.Vendor)
		i.location = lesser(i.location, ptr.ValOrZero(row.InstalledPath))
		if opened := row.LastOpenedAt; opened != nil && (i.lastOpened == nil || opened.After(*i.lastOpened)) {
			i.lastOpened = opened
		}
		if installed := row.LastInstalledAt; installed != nil && (i.installed == nil || installed.Before(*i.installed)) {
			i.installed = installed
		}
	}
	return byHost
}

// lesser picks between the values of two rows of one installation. The rows
// come in no set order, and a choice that changed between runs would look like
// changed software.
func lesser(current, value string) string {
	if value != "" && (current == "" || value < current) {
		return value
	}
	return current
}

// displayName replaces a name with nothing visible in it. macOS reports some
// system apps (MediaRemoteUI, MediaRemoteUIService) with a display name of one
// invisible character. Sent as is, different apps collide on that name and
// the record can't be opened from a ServiceNow list.
func displayName(row *fleet.ServiceNowHostSoftware) string {
	visible := func(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }
	if strings.ContainsFunc(row.Name, visible) {
		return row.Name
	}
	return row.BundleIdentifier
}

// values leaves out what Fleet doesn't have. Every installation is sent as
// active because ServiceNow creates one as inactive otherwise.
func (i *softwareInstall) values(scanned time.Time) map[string]string {
	values := map[string]string{
		"display_name": i.name,
		"active":       "true",
		"last_scanned": scanned.UTC().Format(syncDateFormat),
	}
	for field, value := range map[string]string{
		"version":          i.version,
		"publisher":        i.publisher,
		"install_location": i.location,
	} {
		if value != "" {
			values[field] = value
		}
	}
	if i.lastOpened != nil {
		// ServiceNow stores a date here. Sending a time makes it rewrite the record on every sync.
		values["last_used"] = i.lastOpened.UTC().Format(syncDateFormat)
	}
	if i.installed != nil {
		values["install_date"] = i.installed.UTC().Format(syncTimeFormat)
	}
	return values
}

// differs reports whether a ServiceNow record needs a write. A record another
// discovery source wrote last always does: Fleet only deletes its own records,
// so it has to take over the ones for software it sees installed.
func (i *softwareInstall) differs(record map[string]string, scanned time.Time) bool {
	if record["active"] != "true" || record["discovery_source"] != externalsvc.ServiceNowDiscoverySource {
		return true
	}
	for field, value := range i.values(scanned) {
		switch field {
		case "display_name", "version", "active", "last_scanned":
			continue
		}
		if got := record[field]; got != value && !truncated(got, value) {
			return true
		}
	}
	return false
}

// truncated reports whether ServiceNow stored a shortened copy of what Fleet
// sent. It cuts a value to the field's length (100 for an install location),
// and sending the record again wouldn't change that. A stored value under 40
// characters, the default length of a ServiceNow text field, is taken as a
// real difference: "App" for "Apple" is more likely an edit than a cut.
func truncated(stored, sent string) bool {
	return len(stored) >= 40 && len(stored) < len(sent) && strings.HasPrefix(sent, stored)
}

// softwareInstallsChecksum leaves out last opened times, so it only changes when a
// read of the host's ServiceNow records is needed to find what to delete. It
// covers the computer the software was sent to: a host linked to another
// computer has none of its software there.
func softwareInstallsChecksum(sysID string, installs map[string]*softwareInstall) []byte {
	sum := sha256.New()
	sum.Write([]byte(sysID + "\x00"))
	for _, key := range slices.Sorted(maps.Keys(installs)) {
		if i := installs[key]; i != nil {
			installed := ""
			if i.installed != nil {
				installed = i.installed.UTC().Format(syncTimeFormat)
			}
			for _, value := range []string{key, i.publisher, i.location, installed} {
				sum.Write([]byte(value + "\x00"))
			}
		}
	}
	return sum.Sum(nil)
}

type hostSoftwareInstalls struct {
	*computer
	installs map[string]*softwareInstall
	checksum []byte
	send     []*softwareInstall
	remove   []string
	failed   bool
}

func (r *run) softwareInstallsDue(h *fleet.ServiceNowHostVitals) bool {
	if !r.softwareInstalls || h.SoftwareUpdatedAt == nil {
		return false
	}
	return h.SoftwareSyncedAt == nil || h.SoftwareUpdatedAt.After(*h.SoftwareSyncedAt)
}

func (r *run) writeSoftwareInstalls(ctx context.Context, computers []*computer) error {
	var linked, unchecked []*computer
	for _, c := range computers {
		switch {
		case !r.softwareInstallsDue(c.host):
		case c.linked:
			linked = append(linked, c)
		case !c.due && c.host.ExternalID != nil:
			c.sysID = *c.host.ExternalID
			unchecked = append(unchecked, c)
		}
	}
	// A computer that wasn't written in this run is read for its class, which
	// a software write needs. One that isn't returned was deleted in ServiceNow,
	// or can't be read: its host waits for its next computer write.
	missing, err := r.setClasses(ctx, unchecked)
	if err != nil {
		return err
	}
	for _, c := range unchecked {
		if !slices.Contains(missing, c) {
			linked = append(linked, c)
		}
	}
	for group := range slices.Chunk(linked, softwareInstallsHostsPerRead) {
		if err := r.writeSoftwareInstallsGroup(ctx, group); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) writeSoftwareInstallsGroup(ctx context.Context, linked []*computer) error {
	hostIDs := make([]uint, len(linked))
	for i, c := range linked {
		hostIDs[i] = c.host.ID
	}
	rows, err := r.ds.ListServiceNowHostSoftware(ctx, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list host software for servicenow")
	}
	installs := mergeSoftwareInstalls(rows)

	hosts := make([]*hostSoftwareInstalls, len(linked))
	var changed []*hostSoftwareInstalls
	for i, c := range linked {
		h := c.host
		hs := &hostSoftwareInstalls{computer: c, installs: installs[h.ID], checksum: h.SoftwareChecksum}
		hosts[i] = hs
		checksum := softwareInstallsChecksum(c.sysID, hs.installs)
		switch {
		case len(hs.installs) == 0:
			// A host that just enrolled again reports no software at first. That isn't
			// "everything was uninstalled", so its ServiceNow records are left alone.
		case !bytes.Equal(checksum, h.SoftwareChecksum):
			hs.checksum = checksum
			changed = append(changed, hs)
		case h.SoftwareSyncedAt != nil:
			// Same software as last time: only a newer last used date can need a write,
			// and Fleet's own data shows which, without reading ServiceNow.
			since := h.SoftwareSyncedAt.Add(-softwareInstallsLastUsedMargin)
			for _, i := range hs.installs {
				if i.lastOpened != nil && i.lastOpened.After(since) {
					hs.send = append(hs.send, i)
				}
			}
		}
	}

	if err := r.diffSoftwareInstalls(ctx, changed); err != nil {
		return err
	}
	if err := r.sendSoftwareInstalls(ctx, hosts); err != nil {
		return err
	}
	for _, hs := range hosts {
		if hs.failed {
			continue
		}
		// After the writes, so an upgrade never leaves a host with no version of the software.
		switch err := r.deleteSoftwareInstalls(ctx, hs.remove); {
		case errors.Is(err, errSoftwareInstallDeletesRefused):
			// Not saved, so the host's records are read again once the user can delete.
			continue
		case err != nil:
			return err
		}
		// The time of the inventory that was read, not now: one stored during
		// these writes is newer and has to stay due.
		if err := r.ds.SaveServiceNowHostSoftware(ctx, hs.host.ID, hs.checksum, ptr.ValOrZero(hs.host.SoftwareUpdatedAt)); err != nil {
			return ctxerr.Wrap(ctx, err, "save servicenow host software")
		}
	}
	return nil
}

// diffSoftwareInstalls reads the hosts' installation records and sets what each host
// has to write and delete. Fleet keeps no copy of what it sent: ServiceNow's
// records are the only one, and at one row per installation a copy would be
// as large as Fleet's largest table.
func (r *run) diffSoftwareInstalls(ctx context.Context, hosts []*hostSoftwareInstalls) error {
	if len(hosts) == 0 {
		return nil
	}
	bySysID := make(map[string]*hostSoftwareInstalls, len(hosts))
	sysIDs := make([]string, len(hosts))
	for i, hs := range hosts {
		bySysID[hs.sysID] = hs
		sysIDs[i] = hs.sysID
	}

	existing := map[*hostSoftwareInstalls]map[string]struct{}{}
	unfiltered := false
	query := "installed_onIN" + strings.Join(sysIDs, ",")
	err := r.client.QueryPages(ctx, softwareInstallsTable, query, softwareInstallFields, func(page []map[string]string) bool {
		for _, record := range page {
			hs, ok := bySysID[record["installed_on"]]
			if !ok {
				unfiltered = true
				return false
			}
			key := softwareInstallKey(record["display_name"], record["version"])
			if existing[hs] == nil {
				existing[hs] = map[string]struct{}{}
			}
			_, seen := existing[hs][key]
			existing[hs][key] = struct{}{}

			i, installed := hs.installs[key]
			switch {
			case installed && !seen && i.differs(record, hs.host.DetailUpdatedAt):
				hs.send = append(hs.send, i)
			case !installed && record["discovery_source"] == externalsvc.ServiceNowDiscoverySource:
				// Only records Fleet wrote last are removed. One that another
				// discovery source also reports stays.
				hs.remove = append(hs.remove, record["sys_id"])
			}
		}
		return true
	})
	if err != nil {
		return err
	}
	if unfiltered {
		// ServiceNow drops a filter on a field the user can't read and returns
		// other computers' records. Nothing read this way can be trusted for deletes.
		return &externalsvc.ServiceNowError{Err: fmt.Errorf(
			"ServiceNow ignored a filter on the software installation table (%s). Check that the integration user can read its installed_on field", softwareInstallsTable)}
	}

	for _, hs := range hosts {
		for key, i := range hs.installs {
			if _, ok := existing[hs][key]; !ok {
				hs.send = append(hs.send, i)
			}
		}
	}
	return nil
}

// sendSoftwareInstalls writes installations as records related to their computer,
// the only way ServiceNow accepts them. A host with more than fit in one
// request is split over several.
func (r *run) sendSoftwareInstalls(ctx context.Context, hosts []*hostSoftwareInstalls) error {
	var (
		items  []externalsvc.ServiceNowIREItem
		owners []*hostSoftwareInstalls
		count  int
	)
	flush := func() error {
		if len(items) == 0 {
			return nil
		}
		computers := make([]*computer, len(owners))
		for i, hs := range owners {
			computers[i] = hs.computer
		}
		results, err := r.reconcileItems(ctx, computers, items, false)
		if err != nil {
			return err
		}
		for i, result := range results {
			if err := result.Err(); err != nil {
				// Sent again on the next run. It isn't counted with the rejected
				// computers: in a run with little to send, one bad installation
				// would be every record, and the sync would be recorded as failed.
				owners[i].failed = true
				r.logger.WarnContext(ctx, "servicenow rejected a host's software", "host_id", owners[i].host.ID, "err", err)
			}
		}
		items, owners, count = nil, nil, 0
		return nil
	}

	for _, hs := range hosts {
		for rest := hs.send; len(rest) > 0; {
			if count == softwareInstallsPerRequest {
				if err := flush(); err != nil {
					return err
				}
			}
			n := min(len(rest), softwareInstallsPerRequest-count)
			items, owners = append(items, hs.softwareInstallsItem(rest[:n])), append(owners, hs)
			count += n
			rest = rest[n:]
		}
	}
	return flush()
}

// softwareInstallsItem carries only what identifies the computer, plus its last seen
// time: ServiceNow sets Most recent discovery to the time of a write that
// doesn't send one.
func (hs *hostSoftwareInstalls) softwareInstallsItem(installs []*softwareInstall) externalsvc.ServiceNowIREItem {
	item := hs.item()
	item.Values = map[string]string{}
	for _, field := range []string{"name", "serial_number", "last_discovered"} {
		if value, ok := hs.values[field]; ok {
			item.Values[field] = value
		}
	}
	item.Related = make([]externalsvc.ServiceNowIRERelated, len(installs))
	for i, in := range installs {
		item.Related[i] = externalsvc.ServiceNowIRERelated{ClassName: softwareInstallsTable, Values: in.values(hs.host.DetailUpdatedAt)}
	}
	return item
}

// deleteSoftwareInstalls records the run as failed at the first delete
// ServiceNow refuses, and deletes nothing more in it.
func (r *run) deleteSoftwareInstalls(ctx context.Context, sysIDs []string) error {
	for _, sysID := range sysIDs {
		r.mu.Lock()
		allowed := r.softwareDeletes
		r.mu.Unlock()
		if !allowed {
			return errSoftwareInstallDeletesRefused
		}
		err := r.client.Delete(ctx, softwareInstallsTable, sysID)
		// The client returns a 404 only for a record that's still there, which is
		// how ServiceNow refuses a delete under some access rules.
		if status := serviceNowStatus(err); status == http.StatusForbidden || status == http.StatusNotFound {
			r.logger.WarnContext(ctx, "servicenow refused to delete a software record, the rest of the sync deletes none", "err", err)
			r.mu.Lock()
			r.softwareDeletes = false
			if r.failure == nil {
				r.failure = fmt.Errorf("couldn't delete an uninstalled software record (%s). The integration user needs the sam_developer role: %w", softwareInstallsTable, err)
			}
			r.mu.Unlock()
			// Its own error because this is the integration user's role and not an
			// outage, so the caller doesn't fail the batch: a few failed batches in
			// a row stop the run, and the hosts after them would never sync.
			return errSoftwareInstallDeletesRefused
		}
		if err != nil {
			return err
		}
	}
	return nil
}
