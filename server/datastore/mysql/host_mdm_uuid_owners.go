package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

// Hosts can share a hardware UUID, but MDM state is keyed by UUID, so host_mdm_uuid_owners names the one host per MDM platform
// that owns it.

// isBlankHostUUID reports whether MySQL sees hostUUID as empty: host UUID columns use PAD SPACE collations, which ignore trailing
// spaces, so a whitespace-only UUID matches an empty one.
func isBlankHostUUID(hostUUID string) bool {
	return strings.TrimSpace(hostUUID) == ""
}

const (
	windowsMDMOwnerClaimedByEnrollment = "windows_enrollment"
	windowsMDMOwnerClaimedByLink       = "windows_link"
)

// hostIsWindowsMDMOwner is true when the hosts row aliased h owns its UUID's Windows MDM state.
const hostIsWindowsMDMOwner = `EXISTS (
	SELECT 1 FROM host_mdm_uuid_owners hmuo
	WHERE hmuo.host_id = h.id AND hmuo.host_uuid = h.uuid AND hmuo.mdm_platform = 'windows'
)`

// windowsHostIDOfUUIDOwnerFirst selects the host with the UUID bound to its placeholder: its Windows MDM owner, else the highest id.
const windowsHostIDOfUUIDOwnerFirst = `SELECT h.id FROM hosts h WHERE h.uuid = ? ORDER BY ` + hostIsWindowsMDMOwner + ` DESC, h.id DESC LIMIT 1`

// windowsMDMOwnerIsLive is true while the owner row aliased host_mdm_uuid_owners's host exists. Losing its enrollment, as on re-enrollment, doesn't
// end ownership: only deleting the host hands the device to another. Host UUIDs don't change, so the UUID match is only a guard.
const windowsMDMOwnerIsLive = `EXISTS (SELECT 1 FROM hosts ho WHERE ho.id = hmuo.host_id AND ho.uuid = hmuo.host_uuid)`

// claimWindowsMDMUUIDOwnerDB makes hostID the owner of hostUUID's Windows MDM state, or returns a
// *fleet.WindowsMDMUUIDOwnedByOtherHostError if another host is its live owner: what a host reports about its device can be faked,
// so ownership never moves on its own. hardwareID is the MDM hardware ID of the enrollment the claim is for; an empty one keeps the
// hardware ID the owner has.
func claimWindowsMDMUUIDOwnerDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string, hostID uint, hardwareID, claimedBy string) error {
	if isBlankHostUUID(hostUUID) || hostID == 0 {
		return nil
	}

	var owner struct {
		HostID     uint   `db:"host_id"`
		Live       bool   `db:"live"`
		HardwareID string `db:"mdm_hardware_id"`
	}
	err := sqlx.GetContext(ctx, tx, &owner, `
		SELECT hmuo.host_id, `+windowsMDMOwnerIsLive+` AS live, hmuo.mdm_hardware_id
		FROM host_mdm_uuid_owners hmuo
		WHERE hmuo.host_uuid = ? AND hmuo.mdm_platform = 'windows'
		FOR UPDATE`, hostUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return ctxerr.Wrap(ctx, err, "load windows mdm owner of uuid")
	case owner.HostID == hostID:
		// Most claims confirm a link that is already there, so write only a change.
		if hardwareID == "" || owner.HardwareID == hardwareID {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE host_mdm_uuid_owners SET mdm_hardware_id = ? WHERE host_uuid = ? AND mdm_platform = 'windows'`,
			hardwareID, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "record hardware id of windows mdm owner")
		}
		return nil
	case owner.Live:
		return ctxerr.Wrap(ctx, &fleet.WindowsMDMUUIDOwnedByOtherHostError{HostUUID: hostUUID, OwnerHostID: owner.HostID},
			"claim windows mdm owner of uuid")
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by, mdm_hardware_id) VALUES (?, 'windows', ?, ?, ?)
		ON DUPLICATE KEY UPDATE host_id = VALUES(host_id), claimed_at = CURRENT_TIMESTAMP(6), claimed_by = VALUES(claimed_by),
			mdm_hardware_id = VALUES(mdm_hardware_id)`,
		hostUUID, hostID, claimedBy, hardwareID); err != nil {
		return ctxerr.Wrap(ctx, err, "claim windows mdm owner of uuid")
	}
	return nil
}

func (ds *Datastore) GetWindowsMDMUUIDOwnerHardwareID(ctx context.Context, hostID uint, hostUUID string) (string, error) {
	if isBlankHostUUID(hostUUID) {
		return "", nil
	}
	var hardwareID string
	err := sqlx.GetContext(ctx, ds.reader(ctx), &hardwareID, `
		SELECT mdm_hardware_id FROM host_mdm_uuid_owners
		WHERE host_uuid = ? AND mdm_platform = 'windows' AND host_id = ?`, hostUUID, hostID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", ctxerr.Wrap(ctx, err, "get hardware id of windows mdm owner")
	}
	return hardwareID, nil
}

func (ds *Datastore) GetWindowsMDMUUIDOwner(ctx context.Context, hostUUID string) (uint, error) {
	if isBlankHostUUID(hostUUID) {
		return 0, nil
	}
	var ownerID uint
	err := sqlx.GetContext(ctx, ds.reader(ctx), &ownerID, `
		SELECT hmuo.host_id FROM host_mdm_uuid_owners hmuo
		WHERE hmuo.host_uuid = ? AND hmuo.mdm_platform = 'windows' AND `+windowsMDMOwnerIsLive, hostUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, nil
	case err != nil:
		return 0, ctxerr.Wrap(ctx, err, "get windows mdm owner of uuid")
	}
	return ownerID, nil
}
