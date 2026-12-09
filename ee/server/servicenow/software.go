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
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
)

const (
	tableSoftware = "cmdb_sam_sw_install"
	// softwareRecordsPerRequest keeps a request of new records under
	// ServiceNow's 60 second transaction limit at the slowest write speed
	// measured, about 50 records a second.
	softwareRecordsPerRequest = 1000
	// softwareReadHosts bounds one read of existing installations, which
	// returns a few hundred records per host.
	softwareReadHosts = 20
	// lastUsedMargin covers a device clock that's behind the server's.
	lastUsedMargin = time.Hour
)

var softwareFields = []string{
	"sys_id", "installed_on", "display_name", "version", "discovery_source", "active",
	"publisher", "last_used", "install_location", "u_bundle_identifier", "u_apple_team_id",
}

// install is one software version on a host. ServiceNow keeps one record per
// computer, name, and version, so Fleet's rows for the same name and version
// (two install paths, or two sources) are sent as one.
type install struct {
	name       string
	version    string
	publisher  string
	bundleID   string
	teamID     string
	location   string
	lastOpened *time.Time
}

func installKey(name, version string) string {
	return strings.ToLower(strings.TrimSpace(name)) + "\x00" + strings.TrimSpace(version)
}

func mergeInstalls(rows []*fleet.ServiceNowHostSoftware) map[uint]map[string]*install {
	byHost := map[uint]map[string]*install{}
	for _, row := range rows {
		installs := byHost[row.HostID]
		if installs == nil {
			installs = map[string]*install{}
			byHost[row.HostID] = installs
		}
		name := displayName(row)
		if name == "" {
			continue
		}
		key := installKey(name, row.Version)
		i := installs[key]
		if i == nil {
			i = &install{name: name, version: row.Version}
			installs[key] = i
		}
		if i.publisher == "" {
			i.publisher = row.Vendor
		}
		if i.bundleID == "" {
			i.bundleID = row.BundleIdentifier
		}
		if row.TeamIdentifier != nil && i.teamID == "" {
			i.teamID = *row.TeamIdentifier
		}
		if path := row.InstalledPath; path != nil && *path != "" && (i.location == "" || *path < i.location) {
			i.location = *path
		}
		if opened := row.LastOpenedAt; opened != nil && (i.lastOpened == nil || opened.After(*i.lastOpened)) {
			i.lastOpened = opened
		}
	}
	return byHost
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
func (i *install) values(scanned time.Time) map[string]string {
	values := map[string]string{
		"display_name": i.name,
		"active":       "true",
		"last_scanned": scanned.UTC().Format(dateFormat),
	}
	for field, value := range map[string]string{
		"version":             i.version,
		"publisher":           i.publisher,
		"install_location":    i.location,
		"u_bundle_identifier": i.bundleID,
		"u_apple_team_id":     i.teamID,
	} {
		if value != "" {
			values[field] = value
		}
	}
	if i.lastOpened != nil {
		// ServiceNow stores dates here. Sending a time makes it rewrite the record on every sync.
		values["last_used"] = i.lastOpened.UTC().Format(dateFormat)
	}
	return values
}

// differs reports whether a ServiceNow record needs a write. A field the
// instance doesn't have (a custom field the admin hasn't created) isn't in
// the record and can't differ.
func (i *install) differs(record map[string]string, scanned time.Time) bool {
	if record["active"] != "true" {
		return true
	}
	for field, value := range i.values(scanned) {
		switch field {
		case "display_name", "version", "active", "last_scanned":
			continue
		}
		if got, ok := record[field]; ok && got != value && !truncated(got, value) {
			return true
		}
	}
	return false
}

// truncated reports whether ServiceNow stored a shortened copy of what Fleet
// sent. It cuts a value to the field's length (100 for an install location),
// and sending the record again wouldn't change that. No string field is
// shorter than 40, so a shorter value wasn't cut.
func truncated(stored, sent string) bool {
	return len(stored) >= 40 && len(stored) < len(sent) && strings.HasPrefix(sent, stored)
}

// softwareChecksum leaves out last opened times, so it only changes when a
// read of the host's ServiceNow records is needed to find what to delete.
func softwareChecksum(installs map[string]*install) []byte {
	sum := sha256.New()
	for _, key := range slices.Sorted(maps.Keys(installs)) {
		if i := installs[key]; i != nil {
			for _, value := range []string{key, i.publisher, i.bundleID, i.teamID, i.location} {
				sum.Write([]byte(value + "\x00"))
			}
		}
	}
	return sum.Sum(nil)
}

type hostSoftware struct {
	*computer
	installs map[string]*install
	checksum []byte
	send     []*install
	remove   []string
	failed   bool
}

func (r *run) writeSoftware(ctx context.Context, hosts []*fleet.ServiceNowHost) error {
	var computers []*computer
	var hostIDs []uint
	for _, h := range hosts {
		sysID := r.sysID(h)
		if sysID == "" || h.SoftwareUpdatedAt == nil || (h.SoftwareAsOf != nil && !h.SoftwareUpdatedAt.After(*h.SoftwareAsOf)) {
			continue
		}
		if h.ExternalID == nil || *h.ExternalID != sysID {
			// The host moved to this CI in this run and the listing predates it,
			// so what it says was sent went to the old CI.
			h.SoftwareChecksum, h.SoftwareAsOf = nil, nil
		}
		c := newComputer(h)
		c.sysID = sysID
		computers = append(computers, c)
	}
	computers, err := r.owners(ctx, computers)
	if err != nil || len(computers) == 0 {
		return err
	}

	sysIDs := make([]string, len(computers))
	for i, c := range computers {
		hostIDs = append(hostIDs, c.host.ID)
		sysIDs[i] = c.sysID
	}
	rows, err := r.ds.ListServiceNowHostSoftware(ctx, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list host software for servicenow")
	}
	installs := mergeInstalls(rows)
	classes, err := r.classes(ctx, sysIDs)
	if err != nil {
		return err
	}

	var due, changed []*hostSoftware
	for _, c := range computers {
		h := c.host
		hs := &hostSoftware{computer: c, installs: installs[h.ID], checksum: h.SoftwareChecksum}
		class, ok := classes[c.sysID]
		switch {
		case !ok:
			// The CI was deleted in ServiceNow. The host's next computer write links it to a new one.
			continue
		case len(hs.installs) == 0:
			// A host that just enrolled again reports no software at first. That isn't
			// "everything was uninstalled", so its ServiceNow records are left alone.
		case !bytes.Equal(softwareChecksum(hs.installs), h.SoftwareChecksum):
			hs.checksum = softwareChecksum(hs.installs)
			changed = append(changed, hs)
		case h.SoftwareAsOf != nil:
			// Same software as last time: only a newer last used date can need a write,
			// and Fleet's own data shows which, without reading ServiceNow.
			since := h.SoftwareAsOf.Add(-lastUsedMargin)
			for _, i := range hs.installs {
				if i.lastOpened != nil && i.lastOpened.After(since) {
					hs.send = append(hs.send, i)
				}
			}
		}
		c.class = class
		due = append(due, hs)
	}

	for start := 0; start < len(changed); start += softwareReadHosts {
		if err := r.diffSoftware(ctx, changed[start:min(start+softwareReadHosts, len(changed))]); err != nil {
			return err
		}
	}
	if err := r.sendSoftware(ctx, due); err != nil {
		return err
	}

	for _, hs := range due {
		// Deletes come after the writes, so an upgrade never leaves a host with no version of the software.
		for _, sysID := range hs.remove {
			if hs.failed {
				break
			}
			if err := r.deleteInstall(ctx, hs, sysID); err != nil {
				return err
			}
		}
		if hs.failed {
			continue
		}
		if err := r.ds.SaveServiceNowHostSoftware(ctx, hs.host.ID, hs.checksum, *hs.host.SoftwareUpdatedAt); err != nil {
			return ctxerr.Wrap(ctx, err, "save servicenow host software")
		}
	}
	return nil
}

// diffSoftware reads the hosts' installation records and sets what each host
// has to write and delete. Fleet keeps no copy of what it sent: ServiceNow's
// records are the only one, and at one row per installation a copy would be
// as large as Fleet's largest table.
func (r *run) diffSoftware(ctx context.Context, hosts []*hostSoftware) error {
	bySysID := make(map[string]*hostSoftware, len(hosts))
	sysIDs := make([]string, len(hosts))
	for i, hs := range hosts {
		bySysID[hs.sysID] = hs
		sysIDs[i] = hs.sysID
	}

	existing := map[string]map[string]struct{}{}
	sending := map[*install]struct{}{}
	unfiltered := false
	err := r.client.QueryPages(ctx, tableSoftware, in("installed_on", sysIDs), softwareFields, func(page []map[string]string) bool {
		for _, record := range page {
			hs, ok := bySysID[record["installed_on"]]
			if !ok {
				// ServiceNow dropped the filter and is returning other computers'
				// records. Nothing read this way can be trusted for deletes.
				unfiltered = true
				return false
			}
			key := installKey(record["display_name"], record["version"])
			if existing[hs.sysID] == nil {
				existing[hs.sysID] = map[string]struct{}{}
			}
			existing[hs.sysID][key] = struct{}{}

			i, installed := hs.installs[key]
			_, queued := sending[i]
			switch {
			case installed && !queued && i.differs(record, hs.host.DetailUpdatedAt):
				sending[i] = struct{}{}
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
		return fmt.Errorf("couldn't read software installations (%s): %w", tableSoftware, err)
	}
	if unfiltered {
		return &externalsvc.ServiceNowError{Err: fmt.Errorf(
			"ServiceNow ignored a filter on the software installation table (%s). Check that the integration user can read its installed_on field", tableSoftware)}
	}

	for _, hs := range hosts {
		for key, i := range hs.installs {
			if _, ok := existing[hs.sysID][key]; !ok {
				hs.send = append(hs.send, i)
			}
		}
	}
	return nil
}

// sendSoftware writes installations as records related to their computer,
// the only way ServiceNow accepts them. A host with more records than fit in
// one request is split over several.
func (r *run) sendSoftware(ctx context.Context, hosts []*hostSoftware) error {
	var (
		items  []externalsvc.ServiceNowIREItem
		owners []*hostSoftware
		count  int
	)
	flush := func() error {
		if len(items) == 0 {
			return nil
		}
		results, err := r.client.IdentifyReconcile(ctx, items, false)
		if err != nil {
			return err
		}
		for i, result := range results {
			if err := result.Err(); err != nil {
				owners[i].failed = true
				r.reject(ctx, owners[i].host.ID, err)
				continue
			}
			r.accepted()
		}
		items, owners, count = nil, nil, 0
		return nil
	}

	for _, hs := range hosts {
		for start := 0; start < len(hs.send); {
			if count == softwareRecordsPerRequest {
				if err := flush(); err != nil {
					return err
				}
			}
			end := min(start+softwareRecordsPerRequest-count, len(hs.send))
			item := hs.item(hs.identity())
			for _, i := range hs.send[start:end] {
				item.Related = append(item.Related, externalsvc.ServiceNowIRERelated{
					ClassName: tableSoftware,
					Values:    i.values(hs.host.DetailUpdatedAt),
				})
			}
			items, owners = append(items, item), append(owners, hs)
			count += end - start
			start = end
		}
	}
	return flush()
}

func (r *run) deleteInstall(ctx context.Context, hs *hostSoftware, sysID string) error {
	err := r.client.Delete(ctx, tableSoftware, sysID)
	if err == nil {
		return nil
	}
	snErr, fromServiceNow := errors.AsType[*externalsvc.ServiceNowError](err)
	if !fromServiceNow {
		return err
	}
	if snErr.StatusCode == http.StatusForbidden {
		// Every delete would fail the same way, so this fails the sync instead of one host.
		return fmt.Errorf("couldn't delete an uninstalled software record (%s). The integration user needs the sam_developer role: %w", tableSoftware, err)
	}
	hs.failed = true
	r.reject(ctx, hs.host.ID, err)
	return nil
}
