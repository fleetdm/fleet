package mysqlredis

import (
	"context"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// This file holds the mysqlredis overrides for write-path methods that mutate
// cached host fields. Each wrapper delegates to the inner Datastore first, then
// invalidates the Redis-backed host cache on success. Errors from the inner
// call short-circuit invalidation. We must not poison the cache on transient
// failures.
//
// Invalidation reason labels must be one of the low-cardinality values the
// metric in metrics.go expects: update | enroll | team | delete | cert.
//
// NOTE: If hostCacheEnabled is false, every helper used here is a no-op and
// these wrappers behave identically to the inner methods.

// UpdateHost wraps the inner UpdateHost to invalidate the cache entry for the
// host's current node_key after a successful write. The old node_key entry (if
// re-enrollment changed it) becomes unreachable and expires via TTL.
func (d *Datastore) UpdateHost(ctx context.Context, host *fleet.Host) error {
	if err := d.Datastore.UpdateHost(ctx, host); err != nil {
		return err
	}
	d.invalidateAfterHostUpdate(ctx, host, "update")
	return nil
}

// SerialUpdateHost wraps the inner SerialUpdateHost. SerialUpdateHost enqueues
// to the datastore's writeCh and blocks until the write completes, so on
// return the UPDATE has already hit MySQL and we can safely invalidate. This
// wrap is essential because the writeCh loop in mysql.go invokes the inner
// UpdateHost directly and bypasses any wrapper on that method.
func (d *Datastore) SerialUpdateHost(ctx context.Context, host *fleet.Host) error {
	if err := d.Datastore.SerialUpdateHost(ctx, host); err != nil {
		return err
	}
	d.invalidateAfterHostUpdate(ctx, host, "update")
	return nil
}

// UpdateHostOsqueryIntervals invalidates by host ID after the inner write.
// Affected fields: distributed_interval, config_tls_refresh, logger_tls_period.
func (d *Datastore) UpdateHostOsqueryIntervals(ctx context.Context, hostID uint, intervals fleet.HostOsqueryIntervals) error {
	if err := d.Datastore.UpdateHostOsqueryIntervals(ctx, hostID, intervals); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, hostID, "update")
	return nil
}

// RecordLabelQueryExecutions invalidates the cached label_updated_at so the
// next check-in doesn't request label queries again before they're due.
func (d *Datastore) RecordLabelQueryExecutions(ctx context.Context, host *fleet.Host, results map[uint]*bool, updated time.Time, deferredSaveHost bool) error {
	if err := d.Datastore.RecordLabelQueryExecutions(ctx, host, results, updated, deferredSaveHost); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, host.ID, "update")
	return nil
}

// RecordLabelQueryExecutionsWithChanges is used by the ETag wrapper.
// A successful write advances label_updated_at even if membership is unchanged.
func (d *Datastore) RecordLabelQueryExecutionsWithChanges(ctx context.Context, host *fleet.Host, results map[uint]*bool, updated time.Time, deferredSaveHost bool) (bool, error) {
	changed, err := d.Datastore.RecordLabelQueryExecutionsWithChanges(ctx, host, results, updated, deferredSaveHost)
	if err != nil {
		return changed, err
	}
	d.hostCacheDeleteByID(ctx, host.ID, "update")
	return changed, nil
}

// UpdateHostRefetchRequested invalidates by host ID after the inner write.
// Affected field: refetch_requested. Staleness would cause admin-triggered
// refetches to be delayed by up to TTL; invalidation keeps that latency low.
func (d *Datastore) UpdateHostRefetchRequested(ctx context.Context, hostID uint, value bool) error {
	if err := d.Datastore.UpdateHostRefetchRequested(ctx, hostID, value); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, hostID, "update")
	return nil
}

// UpdateHostRefetchCriticalQueriesUntil invalidates by host ID after the inner
// write. Affected field: refetch_critical_queries_until.
func (d *Datastore) UpdateHostRefetchCriticalQueriesUntil(ctx context.Context, hostID uint, until *time.Time) error {
	if err := d.Datastore.UpdateHostRefetchCriticalQueriesUntil(ctx, hostID, until); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, hostID, "update")
	return nil
}

// SetAndroidHostIPs invalidates by host ID after the inner write, only when an
// IP changed, so the agent's periodic report doesn't make its next request a
// cache miss. Affected fields: public_ip, primary_ip.
func (d *Datastore) SetAndroidHostIPs(ctx context.Context, hostID uint, publicIP, primaryIP string) (bool, error) {
	changed, err := d.Datastore.SetAndroidHostIPs(ctx, hostID, publicIP, primaryIP)
	if err != nil {
		return false, err
	}
	if changed {
		d.hostCacheDeleteByID(ctx, hostID, "update")
	}
	return changed, nil
}

// SetOrUpdateHostDisksEncryption invalidates by host ID after the inner write.
func (d *Datastore) SetOrUpdateHostDisksEncryption(
	ctx context.Context, hostID uint, encrypted bool, bitlockerProtectionStatus *int,
) error {
	if err := d.Datastore.SetOrUpdateHostDisksEncryption(ctx, hostID, encrypted, bitlockerProtectionStatus); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, hostID, "update")
	return nil
}

// SetOrUpdateHostDiskBitLockerProtectors invalidates by host ID after the inner write.
func (d *Datastore) SetOrUpdateHostDiskBitLockerProtectors(ctx context.Context, hostID uint, bootProtectorSet, tpmPINSet bool) error {
	if err := d.Datastore.SetOrUpdateHostDiskBitLockerProtectors(ctx, hostID, bootProtectorSet, tpmPINSet); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, hostID, "update")
	return nil
}

// EnrollOrbit invalidates for the returned host on successful enrollment. Orbit enrollment may create a new
// hosts row or update an existing one's orbit_node_key + team_id; in either case the cached snapshot is stale.
//
// Asymmetry with EnrollOsquery: mysql.EnrollOsquery does a final SELECT that hydrates host.NodeKey and
// host.OrbitNodeKey on the returned struct, but mysql.EnrollOrbit does NOT, the *fleet.Host it returns has
// only ID/ComputerName/Hostname/HardwareModel/HardwareSerial/Platform/PlatformLike populated.
//
// Replay opts to recover the just-issued orbit_node_key so the negative-cache plug fires for orbit, matching
// the contract the helper is documented to provide. Without this, an /orbit/* probe arriving in the 0-5s
// window before EnrollOrbit committed leaves an onk_miss:<K> entry that survives the wrapper, and the
// freshly-enrolled host returns NotFound from the negative cache for up to hostCacheNegativeTTL on its
// first /orbit/* requests.
func (d *Datastore) EnrollOrbit(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
	host, err := d.Datastore.EnrollOrbit(ctx, opts...)
	if err != nil {
		return nil, err
	}
	cfg := &fleet.DatastoreEnrollOrbitConfig{}
	for _, opt := range opts {
		opt(cfg)
	}
	if host != nil && host.ID != 0 {
		d.hostCacheDeleteByID(ctx, host.ID, "enroll")
		d.hostCacheClearDirectEntries(ctx, "", cfg.OrbitNodeKey)
	}
	return host, nil
}

// AddHostsToTeam patches team_id on every cached host in the batch after a
// successful team reassignment, keeping each entry's existing expiry (see
// rewriteTeamOnHostIDs for why patching beats invalidating here).
func (d *Datastore) AddHostsToTeam(ctx context.Context, params *fleet.AddHostsToTeamParams) error {
	if err := d.Datastore.AddHostsToTeam(ctx, params); err != nil {
		return err
	}
	if params != nil {
		d.rewriteTeamOnHostIDs(ctx, params.HostIDs, params.TeamID)
	}
	return nil
}

// DeleteTeam collects the team's host IDs before the inner delete (which
// NULLs hosts.team_id via FK cascade), then invalidates their cached
// snapshots so subsequent config requests load from MySQL.
func (d *Datastore) DeleteTeam(ctx context.Context, tid uint) error {
	hostIDs, err := d.Datastore.HostIDsByTeamID(ctx, tid)
	if err != nil {
		return err
	}
	if err := d.Datastore.DeleteTeam(ctx, tid); err != nil {
		return err
	}
	d.invalidateHostIDs(ctx, hostIDs, "team")
	return nil
}

// UpdateHostIdentityCertHostIDBySerial invalidates for the host whose
// has_host_identity_cert just flipped. This is the security-critical path: a
// stale `false` would cause AuthenticateHost to skip the httpsig verification
// for up to TTL. Explicit invalidation closes that window to a round-trip.
func (d *Datastore) UpdateHostIdentityCertHostIDBySerial(ctx context.Context, serialNumber uint64, hostID uint) error {
	if err := d.Datastore.UpdateHostIdentityCertHostIDBySerial(ctx, serialNumber, hostID); err != nil {
		return err
	}
	d.hostCacheDeleteByID(ctx, hostID, "cert")
	return nil
}

// invalidateAfterHostUpdate is the common tail for write paths that update an already-existing host
// (UpdateHost, SerialUpdateHost). DELs the known node keys directly via pipelinedDEL, skipping the two
// id2nk/id2onk reverse-index GETs that hostCacheDeleteByID would perform.
//
// Fallback rule is asymmetric and follows real host shapes in the hosts table:
//   - NodeKey absent: anomalous. Every osquery-capable platform (darwin/windows/linux/android) has a
//     non-null node_key, and hosts without a node_key never enter this cache. A caller arriving here with no NodeKey
//     is loading a sparsely-populated host, so fall back to hostCacheDeleteByID and let the reverse
//     indices resolve whatever is cached.
//   - OrbitNodeKey absent: normal. Run osquery without Orbit. no LoadHostByOrbitNodeKey ever populated
//
// This path does NOT clear by direct keys to cover the pre-enrollment-negative-cache race that motivates
// invalidateAfterHostEnroll's direct-keys clear: that race cannot apply to UpdateHost callers (you cannot
// UPDATE a host that doesn't exist yet), so no negative entry from a probe-before-row can survive here.
func (d *Datastore) invalidateAfterHostUpdate(ctx context.Context, host *fleet.Host, reason string) {
	if host == nil || host.ID == 0 || !d.hostCacheEnabled {
		return
	}

	nk := ""
	if host.NodeKey != nil {
		nk = *host.NodeKey
	}
	onk := ""
	if host.OrbitNodeKey != nil {
		onk = *host.OrbitNodeKey
	}

	if nk == "" {
		d.hostCacheDeleteByID(ctx, host.ID, reason)
		return
	}

	keys := []string{
		hostCacheKeyByNodeKey(nk),
		hostCacheKeyMiss(nk),
		hostCacheIndexByID(host.ID),
	}
	if onk != "" {
		keys = append(keys, hostCacheKeyByOrbitNodeKey(onk), hostCacheKeyOrbitMiss(onk))
	}
	// Always include id2onk in the DEL list. If the host has an orbit_node_key the index needs to be
	// cleared along with the rest; if it doesn't, the DEL is a no-op (DEL on a missing key returns 0).
	keys = append(keys, hostCacheOrbitIndexByID(host.ID))

	d.pipelinedDEL(ctx, keys)
	d.recordHostCacheInvalidation(ctx, reason)
}

// MDMWindowsDeleteEnrolledDeviceOnReenrollment invalidates the host the deleted enrollment was linked to: a host back from a
// wipe or reset has its node keys cleared here.
func (d *Datastore) MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx context.Context, mdmDeviceHWID string) (string, error) {
	hostUUID, err := d.Datastore.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, mdmDeviceHWID)
	if err != nil || hostUUID == "" || !d.hostCacheEnabled {
		return hostUUID, err
	}
	host, err := d.Datastore.HostLiteByIdentifier(ctx, hostUUID)
	switch {
	case fleet.IsNotFound(err):
	case err != nil:
		// The enrollment is already gone, so the entry is left to expire with its TTL.
		logging.WithErr(ctx, err)
	default:
		d.hostCacheDeleteByID(ctx, host.ID, "enroll")
	}
	return hostUUID, nil
}

// MDMAppleUpsertHost invalidates the host an Apple MDM device enrolled as: when it takes a host from an agent, it clears
// the agent's node keys, which a cached entry would otherwise keep authenticating until its TTL.
func (d *Datastore) MDMAppleUpsertHost(ctx context.Context, mdmHost *fleet.Host, personalType fleet.PersonalEnrollmentType,
	opts ...fleet.MDMAppleIngestOption,
) error {
	if err := d.Datastore.MDMAppleUpsertHost(ctx, mdmHost, personalType, opts...); err != nil {
		return err
	}
	if mdmHost.ID != 0 {
		d.hostCacheDeleteByID(ctx, mdmHost.ID, "enroll")
	}
	return nil
}

// IngestMDMAppleDeviceFromOTAEnrollment invalidates the host like MDMAppleUpsertHost.
func (d *Datastore) IngestMDMAppleDeviceFromOTAEnrollment(ctx context.Context, teamID *uint, idpUUID string,
	deviceInfo fleet.MDMAppleMachineInfo, personalType fleet.PersonalEnrollmentType, opts ...fleet.MDMAppleIngestOption,
) (string, error) {
	previousAcctUUID, err := d.Datastore.IngestMDMAppleDeviceFromOTAEnrollment(ctx, teamID, idpUUID, deviceInfo, personalType, opts...)
	if err != nil || !d.hostCacheEnabled {
		return previousAcctUUID, err
	}
	// By UUID only: a lookup by any identifier tries the serial first, which another host can have set to this UDID.
	host, err := d.Datastore.HostByUUID(ctx, deviceInfo.UDID)
	switch {
	case fleet.IsNotFound(err):
	case err != nil:
		// The host is already enrolled, so the entry is left to expire with its TTL.
		logging.WithErr(ctx, err)
	default:
		d.hostCacheDeleteByID(ctx, host.ID, "enroll")
	}
	return previousAcctUUID, nil
}

// invalidateAfterHostEnroll is the common tail for write paths that may CREATE a host or rotate its
// node_key (NewHost, EnrollOsquery, EnrollOrbit). Does the by-ID invalidation that
// invalidateAfterHostUpdate does, plus a direct-keys clear using the caller-supplied NodeKey and
// OrbitNodeKey on the returned *fleet.Host.
//
// The direct-keys clear plugs the pre-enrollment-negative-cache race: if a poll arrived with the
// new node_key BEFORE the host row existed, LoadHostByNodeKey returned NotFound and wrote
// nk_miss:<new_key> with a 5s TTL but did NOT populate the reverse index (no host ID to point at).
// hostCacheDeleteByID's reverse-index walk cannot find that entry; only a direct DEL using the
// just-issued node_key can. Without the direct clear, the freshly-enrolled host's first 0-5s of
// auth attempts return NotFound from the negative cache.
//
// Does NOT record a second invalidation; hostCacheDeleteByID already bumped the counter.
func (d *Datastore) invalidateAfterHostEnroll(ctx context.Context, host *fleet.Host, reason string) {
	if host == nil || host.ID == 0 {
		return
	}
	d.hostCacheDeleteByID(ctx, host.ID, reason)

	nk := ""
	if host.NodeKey != nil {
		nk = *host.NodeKey
	}
	onk := ""
	if host.OrbitNodeKey != nil {
		onk = *host.OrbitNodeKey
	}
	d.hostCacheClearDirectEntries(ctx, nk, onk)
}
