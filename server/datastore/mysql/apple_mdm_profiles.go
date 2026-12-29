package mysql

// Apple configuration profiles (mobileconfig) in the datastore.
//
// Belongs here: creating, updating, listing, and deleting configuration profiles, payload scope
// conflicts, the batch set of Apple profiles, each host's profile rows (delivery status changes,
// resends, stale row cleanup), a host's certificate profile, moving managed certificate rows when a
// profile is adopted, self-service opt-ins, and lookups of custom disk encryption profiles.
//
// Does not belong here: DDM declarations (apple_mdm_declarations.go), status rollups and summaries
// (apple_mdm_profile_status.go), reconciler snapshots (apple_mdm_batched.go), and the
// cross-platform batch set and the renewal of managed certificates (mdm.go).

import (
	"bytes"
	"context"
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) VerifyAppleConfigProfileScopesDoNotConflict(ctx context.Context, cps []*fleet.MDMAppleConfigProfile) error {
	return ds.withReadTx(ctx, func(tx common_mysql.DBReadTx) error {
		return ds.verifyAppleConfigProfileScopesDoNotConflictDB(ctx, tx, cps)
	})
}

func (ds *Datastore) verifyAppleConfigProfileScopesDoNotConflictDB(ctx context.Context, tx sqlx.QueryerContext, cps []*fleet.MDMAppleConfigProfile) error {
	if len(cps) == 0 {
		return nil
	}
	incomingProfileIdentifiers := make([]string, 0, len(cps))
	for i := range cps {
		incomingProfileIdentifiers = append(incomingProfileIdentifiers, cps[i].Identifier)
	}
	stmt := `
	SELECT
		profile_uuid,
		profile_id,
		team_id,
		name,
		scope,
		identifier,
		mobileconfig,
		created_at,
		uploaded_at,
		checksum
	FROM
		mdm_apple_configuration_profiles
	WHERE
	  identifier IN (?)
	`
	stmt, args, err := sqlx.In(stmt, incomingProfileIdentifiers)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "sqlx.In verifyAppleConfigProfileScopesDoNotConflict")
	}

	var existingProfiles []*fleet.MDMAppleConfigProfile
	if err = sqlx.SelectContext(ctx, tx, &existingProfiles, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "querying existing apple config profiles by identifier")
	}

	existingProfilesByIdentifier := make(map[string][]*fleet.MDMAppleConfigProfile)
	for _, existingProfile := range existingProfiles {
		existingProfilesByIdentifier[existingProfile.Identifier] = append(existingProfilesByIdentifier[existingProfile.Identifier], existingProfile)
	}

	for _, cp := range cps {
		existingProfiles := existingProfilesByIdentifier[cp.Identifier]
		isEdit := false
		scopeImplicitlyChanged := false
		var conflictingProfile *fleet.MDMAppleConfigProfile

		// We have to look through all profiles with the same identifier(which is potentially number
		// of teams + 1, for no team) in most cases but even in the case of a large number of teams
		for _, existingProfile := range existingProfiles {
			var incomingProfileTeamID, existingProfileTeamID uint
			if existingProfile.TeamID != nil {
				existingProfileTeamID = *existingProfile.TeamID
			}
			if cp.TeamID != nil {
				incomingProfileTeamID = *cp.TeamID
			}
			if incomingProfileTeamID == existingProfileTeamID {
				isEdit = true
			}

			if existingProfile.Scope != cp.Scope {
				if cp.Checksum == nil {
					checksum := md5.Sum(cp.Mobileconfig) // nolint:gosec // Dismiss G401, we are not using this for secret/security reasons
					cp.Checksum = checksum[:]
				}

				// If the existing profile is marked as system scope, the new profile is user scope
				// but the checksums match, this is a profile that existed prior to User Channel
				// support being added and is unmodified, so allow the existing behavior to continue
				if existingProfile.Scope == fleet.PayloadScopeSystem && cp.Scope == fleet.PayloadScopeUser && bytes.Equal(existingProfile.Checksum, cp.Checksum) {
					cp.Scope = existingProfile.Scope
					conflictingProfile = nil
					break
				}

				parsedConflictingMobileConfig, err := existingProfile.Mobileconfig.ParseConfigProfile()
				if err != nil {
					ds.logger.DebugContext(
						ctx, "error parsing existing profile mobileconfig while checking for scope conflicts",
						"profile_uuid", existingProfile.ProfileUUID,
						"err", err,
					)
				}
				// The existing profile has a different scope in the XML than in Fleet's DB, meaning
				// it existed prior to User channel profiles support being added and this is an
				// implicit change the user may not be aware of.
				if err == nil && fleet.PayloadScope(parsedConflictingMobileConfig.PayloadScope) != existingProfile.Scope {
					scopeImplicitlyChanged = true
				}

				conflictingProfile = existingProfile
			}
		}
		if conflictingProfile != nil {
			var errorMessage string
			// If you change this URL you may need to change the frontend code as well which adds a
			// nicely formatted link to the error message.
			const learnMoreSameScope = "https://fleetdm.com/learn-more-about/macos-configuration-profiles-same-scope"
			if isEdit {
				if scopeImplicitlyChanged {
					errorMessage = fmt.Sprintf(`Couldn't edit configuration profile (%s) because it was previously delivered to some hosts on the device channel. Change "PayloadScope" to "System" to keep existing behavior. Alternatively, if you want this profile to be delivered on the user channel, please specify a new identifier for this profile and delete the old profile. Learn more: %s`, cp.Identifier, learnMoreSameScope)
				} else {
					errorMessage = fmt.Sprintf(`Couldn't edit configuration profile (%s) because the profile's "PayloadScope" has changed. To change the “PayloadScope” of an existing profile, add a new profile with a new identifier with the desired scope and delete the old profile. Learn more: %s`, cp.Identifier, learnMoreSameScope)
				}
			} else {
				errorMessage = fmt.Sprintf(`Couldn't add configuration profile. This profile has the same "PayloadIdentifier" but a different "PayloadScope" as another profile in a separate fleet. Learn more: %s`, learnMoreSameScope)
			}
			return &fleet.BadRequestError{Message: errorMessage}
		}
	}
	return nil
}

func (ds *Datastore) NewMDMAppleConfigProfile(ctx context.Context, cp fleet.MDMAppleConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAppleConfigProfile, error) {
	profUUID := fleet.MDMAppleProfileUUIDPrefix + uuid.New().String()

	// Set default scope if not provided
	if cp.Scope == "" {
		cp.Scope = fleet.PayloadScopeSystem
	}

	stmt := `
INSERT INTO
    mdm_apple_configuration_profiles (profile_uuid, team_id, identifier, name, description, scope, mobileconfig, checksum, uploaded_at, secrets_updated_at, self_service, hidden, has_filevault_payload, has_fde_recovery_key_escrow_payload)
(SELECT ?, ?, ?, ?, ?, ?, ?, UNHEX(MD5(?)), CURRENT_TIMESTAMP(), ?, ?, ?, ?, ? FROM DUAL WHERE
	NOT EXISTS (
		SELECT 1 FROM mdm_windows_configuration_profiles WHERE name = ? AND team_id = ?
	) AND NOT EXISTS (
		SELECT 1 FROM mdm_apple_declarations WHERE name = ? AND team_id = ?
	) AND NOT EXISTS (
		SELECT 1 FROM mdm_android_configuration_profiles WHERE name = ? AND team_id = ?
	)
)`

	var teamID uint
	if cp.TeamID != nil {
		teamID = *cp.TeamID
	}

	var profileID int64
	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		err := ds.verifyAppleConfigProfileScopesDoNotConflictDB(ctx, tx, []*fleet.MDMAppleConfigProfile{&cp})
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, stmt,
			profUUID, teamID, cp.Identifier, cp.Name, cp.Description, cp.Scope, cp.Mobileconfig, cp.Mobileconfig, cp.SecretsUpdatedAt, cp.SelfService, cp.Hidden,
			cp.HasFileVaultPayload, cp.HasFDERecoveryKeyEscrowPayload, cp.Name, teamID, cp.Name,
			teamID, cp.Name, teamID)
		if err != nil {
			switch {
			case IsDuplicate(err):
				return ctxerr.Wrap(ctx, formatErrorDuplicateConfigProfile(err, &cp))
			default:
				return ctxerr.Wrap(ctx, err, "creating new apple mdm config profile")
			}
		}

		aff, _ := res.RowsAffected()
		if aff == 0 {
			return &existsError{
				ResourceType: "MDMAppleConfigProfile.PayloadDisplayName",
				Identifier:   cp.Name,
				TeamID:       cp.TeamID,
			}
		}

		// record the ID as we want to return a fleet.Profile instance with it
		// filled in.
		profileID, _ = res.LastInsertId()

		labels := make([]fleet.ConfigurationProfileLabel, 0, len(cp.LabelsIncludeAll)+len(cp.LabelsIncludeAny)+len(cp.LabelsExcludeAny))
		for i := range cp.LabelsIncludeAll {
			cp.LabelsIncludeAll[i].ProfileUUID = profUUID
			cp.LabelsIncludeAll[i].Exclude = false
			cp.LabelsIncludeAll[i].RequireAll = true
			labels = append(labels, cp.LabelsIncludeAll[i])
		}
		for i := range cp.LabelsIncludeAny {
			cp.LabelsIncludeAny[i].ProfileUUID = profUUID
			cp.LabelsIncludeAny[i].Exclude = false
			cp.LabelsIncludeAny[i].RequireAll = false
			labels = append(labels, cp.LabelsIncludeAny[i])
		}
		for i := range cp.LabelsExcludeAny {
			cp.LabelsExcludeAny[i].ProfileUUID = profUUID
			cp.LabelsExcludeAny[i].Exclude = true
			cp.LabelsExcludeAny[i].RequireAll = false
			labels = append(labels, cp.LabelsExcludeAny[i])
		}
		var profWithoutLabels []string
		if len(labels) == 0 {
			profWithoutLabels = append(profWithoutLabels, profUUID)
		}
		if _, err := batchSetProfileLabelAssociationsDB(ctx, tx, labels, profWithoutLabels, "darwin"); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting darwin profile label associations")
		}
		if _, err := batchSetProfileVariableAssociationsDB(ctx, tx, []fleet.MDMProfileUUIDFleetVariables{
			{ProfileUUID: profUUID, FleetVariables: usesFleetVars},
		}, "darwin", false); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting darwin profile variable associations")
		}

		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting profile and label associations")
	}

	return &fleet.MDMAppleConfigProfile{
		ProfileUUID:  profUUID,
		ProfileID:    uint(profileID), //nolint:gosec,staticcheck // G115: IDs are never negative; legacy ID is still stored
		Identifier:   cp.Identifier,
		Name:         cp.Name,
		Description:  cp.Description,
		Scope:        cp.Scope,
		Mobileconfig: cp.Mobileconfig,
		TeamID:       cp.TeamID,
		SelfService:  cp.SelfService,
		Hidden:       cp.Hidden,
	}, nil
}

// UpdateMDMAppleConfigProfile updates an existing configuration profile's
// contents (if cp.Mobileconfig is non-empty) and/or label targeting in
// place, preserving its ProfileUUID.
func (ds *Datastore) UpdateMDMAppleConfigProfile(ctx context.Context, cp fleet.MDMAppleConfigProfile, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAppleConfigProfile, error) {
	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		var existing struct {
			Identifier  string `db:"identifier"`
			Name        string `db:"name"`
			Description string `db:"description"`
			SelfService bool   `db:"self_service"`
			Hidden      bool   `db:"hidden"`
		}
		err := sqlx.GetContext(ctx, tx, &existing,
			`SELECT identifier, name, description, self_service, hidden FROM mdm_apple_configuration_profiles WHERE profile_uuid = ?`, cp.ProfileUUID)
		if err != nil {
			if err == sql.ErrNoRows {
				return ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithName(cp.ProfileUUID))
			}
			return ctxerr.Wrap(ctx, err, "get existing apple config profile")
		}
		if existing.Identifier != cp.Identifier {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: "The new profile's PayloadIdentifier must match the existing profile's.",
			})
		}
		if cp.Name == "" {
			cp.Name = existing.Name
		}

		var teamID uint
		if cp.TeamID != nil {
			teamID = *cp.TeamID
		}
		nameChanged := cp.Name != existing.Name
		nameGuard := ""
		var nameGuardArgs []any
		if nameChanged {
			nameGuard, nameGuardArgs = profileRenameGuard(appleProfileNameTables.profileTable, cp.Name, teamID)
		}
		nameExists := func() error {
			return ctxerr.Wrap(ctx, &existsError{
				ResourceType: "MDMAppleConfigProfile.PayloadDisplayName",
				Identifier:   cp.Name,
				TeamID:       cp.TeamID,
			})
		}

		if len(cp.Mobileconfig) > 0 {
			// Reject a changed PayloadScope like the create/GitOps paths do: the
			// scope column (which drives the delivery channel) is never updated
			// here, so the stored XML and the column would disagree. As on
			// create, an absent PayloadScope means System.
			if cp.Scope == "" {
				cp.Scope = fleet.PayloadScopeSystem
			}
			if err := ds.verifyAppleConfigProfileScopesDoNotConflictDB(ctx, tx, []*fleet.MDMAppleConfigProfile{&cp}); err != nil {
				return ctxerr.Wrap(ctx, err, "verifying payload scope on update")
			}

			// Preserve uploaded_at unless the contents change, as the batch
			// upsert does, so a rename doesn't re-send the profile. The IF sees
			// the pre-update values since SET evaluates left to right.
			stmt := `
UPDATE mdm_apple_configuration_profiles
SET uploaded_at = IF(checksum = UNHEX(MD5(?)), uploaded_at, CURRENT_TIMESTAMP()),
	mobileconfig = ?, checksum = UNHEX(MD5(?)), name = ?, description = ?, secrets_updated_at = ?, self_service = ?, hidden = ?,
	has_filevault_payload = ?, has_fde_recovery_key_escrow_payload = ?
WHERE profile_uuid = ? AND identifier = ?` + nameGuard
			args := append([]any{
				cp.Mobileconfig, cp.Mobileconfig, cp.Mobileconfig, cp.Name, cp.Description, cp.SecretsUpdatedAt, cp.SelfService, cp.Hidden,
				cp.HasFileVaultPayload, cp.HasFDERecoveryKeyEscrowPayload, cp.ProfileUUID, cp.Identifier,
			}, nameGuardArgs...)
			res, err := tx.ExecContext(ctx, stmt, args...)
			if err != nil {
				switch {
				case IsDuplicate(err):
					return ctxerr.Wrap(ctx, formatErrorDuplicateConfigProfile(err, &cp))
				default:
					return ctxerr.Wrap(ctx, err, "updating apple mdm config profile contents")
				}
			}
			if aff, _ := res.RowsAffected(); aff == 0 {
				// A rename blocked by the guard matches no row; the
				// profile is known to exist from the SELECT above.
				if nameChanged {
					return nameExists()
				}
				return ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithName(cp.ProfileUUID))
			}
		} else if nameChanged || existing.Description != cp.Description || existing.SelfService != cp.SelfService || existing.Hidden != cp.Hidden {
			// Name, description and deploy flags are not part of the checksum, so
			// they are written without touching uploaded_at: a bump would
			// re-verify every installed copy.
			stmt := `UPDATE mdm_apple_configuration_profiles SET name = ?, description = ?, self_service = ?, hidden = ? WHERE profile_uuid = ?` + nameGuard
			args := append([]any{cp.Name, cp.Description, cp.SelfService, cp.Hidden, cp.ProfileUUID}, nameGuardArgs...)
			res, err := tx.ExecContext(ctx, stmt, args...)
			if err != nil {
				if IsDuplicate(err) {
					return ctxerr.Wrap(ctx, formatErrorDuplicateConfigProfile(err, &cp))
				}
				return ctxerr.Wrap(ctx, err, "updating apple mdm config profile metadata")
			}
			if aff, _ := res.RowsAffected(); aff == 0 {
				if nameChanged {
					return nameExists()
				}
				return ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithName(cp.ProfileUUID))
			}
		}

		if !existing.SelfService && cp.SelfService {
			if err := seedSelfServiceProfileOptInsDB(ctx, tx, []string{cp.ProfileUUID}); err != nil {
				return err
			}
		}

		labels := make([]fleet.ConfigurationProfileLabel, 0, len(cp.LabelsIncludeAll)+len(cp.LabelsIncludeAny)+len(cp.LabelsExcludeAny))
		for i := range cp.LabelsIncludeAll {
			cp.LabelsIncludeAll[i].ProfileUUID = cp.ProfileUUID
			cp.LabelsIncludeAll[i].Exclude = false
			cp.LabelsIncludeAll[i].RequireAll = true
			labels = append(labels, cp.LabelsIncludeAll[i])
		}
		for i := range cp.LabelsIncludeAny {
			cp.LabelsIncludeAny[i].ProfileUUID = cp.ProfileUUID
			cp.LabelsIncludeAny[i].Exclude = false
			cp.LabelsIncludeAny[i].RequireAll = false
			labels = append(labels, cp.LabelsIncludeAny[i])
		}
		for i := range cp.LabelsExcludeAny {
			cp.LabelsExcludeAny[i].ProfileUUID = cp.ProfileUUID
			cp.LabelsExcludeAny[i].Exclude = true
			cp.LabelsExcludeAny[i].RequireAll = false
			labels = append(labels, cp.LabelsExcludeAny[i])
		}
		var profWithoutLabels []string
		if len(labels) == 0 {
			profWithoutLabels = append(profWithoutLabels, cp.ProfileUUID)
		}
		if _, err := batchSetProfileLabelAssociationsDB(ctx, tx, labels, profWithoutLabels, "darwin"); err != nil {
			return ctxerr.Wrap(ctx, err, "updating darwin profile label associations")
		}

		// Reset variable associations only on a content update, but then
		// unconditionally, so an edit that removes the profile's last Fleet
		// variable still clears the stale association. A labels-only update
		// must leave them alone or variable-driven resends would break.
		if len(cp.Mobileconfig) > 0 {
			if _, err := batchSetProfileVariableAssociationsDB(ctx, tx, []fleet.MDMProfileUUIDFleetVariables{
				{ProfileUUID: cp.ProfileUUID, FleetVariables: usesFleetVars},
			}, "darwin", false); err != nil {
				return ctxerr.Wrap(ctx, err, "updating darwin profile variable associations")
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	updated, err := ds.GetMDMAppleConfigProfile(ctxdb.RequirePrimary(ctx, true), cp.ProfileUUID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get updated apple config profile")
	}
	return updated, nil
}

func formatErrorDuplicateConfigProfile(err error, cp *fleet.MDMAppleConfigProfile) error {
	switch {
	case strings.Contains(err.Error(), "idx_mdm_apple_config_prof_team_identifier"):
		return &existsError{
			ResourceType: "MDMAppleConfigProfile.PayloadIdentifier",
			Identifier:   cp.Identifier,
			TeamID:       cp.TeamID,
		}
	case strings.Contains(err.Error(), "idx_mdm_apple_config_prof_team_name"):
		return &existsError{
			ResourceType: "MDMAppleConfigProfile.PayloadDisplayName",
			Identifier:   cp.Name,
			TeamID:       cp.TeamID,
		}
	default:
		return err
	}
}

func (ds *Datastore) ListMDMAppleConfigProfiles(ctx context.Context, teamID *uint) ([]*fleet.MDMAppleConfigProfile, error) {
	stmt := `
SELECT
	profile_uuid,
	profile_id,
	team_id,
	name,
	description,
	scope,
	identifier,
	mobileconfig,
	created_at,
	uploaded_at,
	checksum
FROM
	mdm_apple_configuration_profiles
WHERE
	team_id=? AND identifier NOT IN (?)
ORDER BY name`

	if teamID == nil {
		teamID = new(uint(0))
	}

	fleetIdentifiers := []string{}
	for idf := range mobileconfig.FleetPayloadIdentifiers() {
		fleetIdentifiers = append(fleetIdentifiers, idf)
	}
	stmt, args, err := sqlx.In(stmt, teamID, fleetIdentifiers)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In ListMDMAppleConfigProfiles")
	}

	var res []*fleet.MDMAppleConfigProfile
	if err = sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, args...); err != nil {
		return nil, err
	}
	return res, nil
}

func (ds *Datastore) GetMDMAppleConfigProfile(ctx context.Context, profileUUID string) (*fleet.MDMAppleConfigProfile, error) {
	return ds.getMDMAppleConfigProfileByIDOrUUID(ctx, 0, profileUUID)
}

func (ds *Datastore) getMDMAppleConfigProfileByIDOrUUID(ctx context.Context, id uint, uuid string) (*fleet.MDMAppleConfigProfile, error) {
	stmt := `
SELECT
	profile_uuid,
	profile_id,
	team_id,
	name,
	description,
	scope,
	identifier,
	mobileconfig,
	checksum,
	created_at,
	uploaded_at,
	secrets_updated_at,
	self_service,
	hidden
FROM
	mdm_apple_configuration_profiles
WHERE
`
	var arg any
	if uuid != "" {
		arg = uuid
		stmt += `profile_uuid = ?`
	} else {
		arg = id
		stmt += `profile_id = ?`
	}

	var res fleet.MDMAppleConfigProfile
	err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, arg)
	if err != nil {
		if err == sql.ErrNoRows {
			if uuid != "" {
				return nil, ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithName(uuid))
			}
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithID(id))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm apple config profile")
	}

	// get the labels for that profile, except if the profile was loaded by the
	// old (deprecated) endpoint.
	if uuid != "" {
		labels, err := ds.listProfileLabelsForProfiles(ctx, nil, []string{res.ProfileUUID}, nil, nil)
		if err != nil {
			return nil, err
		}
		for _, lbl := range labels {
			switch {
			case lbl.Exclude && lbl.RequireAll:
				// this should never happen so log it for debugging
				ds.logger.DebugContext(
					ctx, "unsupported profile label: cannot be both exclude and require all",
					"profile_uuid", lbl.ProfileUUID,
					"label_name", lbl.LabelName,
				)
			case lbl.Exclude && !lbl.RequireAll:
				res.LabelsExcludeAny = append(res.LabelsExcludeAny, lbl)
			case !lbl.Exclude && !lbl.RequireAll:
				res.LabelsIncludeAny = append(res.LabelsIncludeAny, lbl)
			default:
				// default include all
				res.LabelsIncludeAll = append(res.LabelsIncludeAll, lbl)
			}
		}
	}

	return &res, nil
}

func (ds *Datastore) DeleteMDMAppleConfigProfile(ctx context.Context, profileUUID string) error {
	var affectedHostUUIDs []string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := deleteMDMAppleConfigProfileByIDOrUUID(ctx, tx, 0, profileUUID); err != nil {
			return err
		}

		// cancel any pending host installs immediately for this profile
		hosts, err := cancelAppleHostInstallsForDeletedMDMProfiles(ctx, tx, []string{profileUUID})
		if err != nil {
			return err
		}
		affectedHostUUIDs = hosts

		if err := deleteMDMProfileOptIns(ctx, tx, []string{profileUUID}); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}
	ds.dispatchAppleStatusRollupRefresh(ctx, appleProfilesStatusRollup, affectedHostUUIDs)
	return nil
}

func deleteMDMAppleConfigProfileByIDOrUUID(ctx context.Context, tx sqlx.ExtContext, id uint, uuid string) error {
	var arg any
	where := `profile_uuid = ?`
	if uuid != "" {
		arg = uuid
	} else {
		arg = id
		where = `profile_id = ?`
	}
	if err := snapshotProfileNamesForDeletionDB(ctx, tx, appleProfileNameTables, "p."+where, arg); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM mdm_apple_configuration_profiles WHERE `+where, arg)
	if err != nil {
		if isMySQLForeignKey(err) {
			if strings.Contains(err.Error(), "fk_policies_resend_apple_profile") {
				return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: "Couldn't delete. Policy automations use this profile. Please disable policy automations for this profile and try again."})
			}
		}
		return ctxerr.Wrap(ctx, err)
	}

	deleted, _ := res.RowsAffected()
	if deleted != 1 {
		if uuid != "" {
			return ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithName(uuid))
		}
		return ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithID(id))
	}

	return nil
}

// cancelAppleHostInstallsForDeletedMDMProfiles returns the hosts that had rows for the profiles; the tx owner refreshes their
// status rollup after commit.
func cancelAppleHostInstallsForDeletedMDMProfiles(ctx context.Context, tx sqlx.ExtContext, profileUUIDs []string) ([]string, error) {
	// For Apple profiles, we can safely delete the rows for hosts where status
	// is NULL and operation type is install, but if the status is not NULL, the
	// install command _may_ have been sent to the host, we need to change the
	// operation to remove and set the status to NULL. As a precaution to avoid
	// sending the Install command if possible at all, we deactivate the command
	// in the nano queue if the status is Pending (that is, not NULL, but no sign
	// that the host received it yet).

	if len(profileUUIDs) == 0 {
		return nil, nil
	}

	affectedHostUUIDs, err := selectHostUUIDsWithRowsDB(ctx, tx, "host_mdm_apple_profiles", "profile_uuid", profileUUIDs)
	if err != nil {
		return nil, err
	}

	const delStmt = `
	DELETE FROM
		host_mdm_apple_profiles
	WHERE
		profile_uuid IN (?) AND
		status IS NULL AND
		operation_type = ?`

	stmt, args, err := sqlx.In(delStmt, profileUUIDs, fleet.MDMOperationTypeInstall)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "deleting host_mdm_apple_profiles that have not been sent to host")
	}

	const deactivateNanoStmt = `
	UPDATE
		nano_enrollment_queue
		JOIN nano_enrollments ne
		    ON nano_enrollment_queue.id = ne.id
		JOIN host_mdm_apple_profiles hmap
			ON hmap.command_uuid = nano_enrollment_queue.command_uuid AND
				hmap.host_uuid = ne.device_id
	SET
		nano_enrollment_queue.active = 0
	WHERE
		hmap.profile_uuid IN (?) AND
		hmap.status = ? AND
		hmap.operation_type = ?`

	stmt, args, err = sqlx.In(deactivateNanoStmt, profileUUIDs, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "deactivating nano_enrollment_queue for commands that were pending send to host")
	}

	// we set the ignore_error flag if install status was "pending" or "failed"
	// because the profile may _not_ have been delivered, so if the remove
	// command fails, we don't want to show it.
	const updStmt = `
	UPDATE
		host_mdm_apple_profiles
	SET
		operation_type = ?,
		ignore_error = IF(status IN (?), 1, 0),
		status = NULL
	WHERE
		profile_uuid IN (?) AND
		status IS NOT NULL AND
		operation_type = ?`

	stmt, args, err = sqlx.In(updStmt, fleet.MDMOperationTypeRemove,
		[]fleet.MDMDeliveryStatus{fleet.MDMDeliveryPending, fleet.MDMDeliveryFailed}, profileUUIDs, fleet.MDMOperationTypeInstall)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "updating host_mdm_apple_profiles to pending remove")
	}

	return affectedHostUUIDs, nil
}

// selectHostUUIDsWithRowsDB returns the distinct hosts that have rows in table whose column is one of values.
func selectHostUUIDsWithRowsDB(ctx context.Context, q sqlx.QueryerContext, table, column string, values []string) ([]string, error) {
	stmt, args, err := sqlx.In(`SELECT DISTINCT host_uuid FROM `+table+` WHERE `+column+` IN (?)`, values)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "building select of affected hosts in %s", table)
	}
	var hostUUIDs []string
	if err := sqlx.SelectContext(ctx, q, &hostUUIDs, stmt, args...); err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "selecting affected hosts in %s", table)
	}
	return hostUUIDs, nil
}

// deleteMDMProfileOptIns deletes all rows referencing the profiles with the given UUIDs.
func deleteMDMProfileOptIns(ctx context.Context, tx sqlx.ExtContext, profileUUIDs []string) error {
	stmt := "DELETE FROM host_mdm_profile_opt_ins WHERE profile_uuid IN (?)"
	stmt, args, err := sqlx.In(stmt, profileUUIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building in statement for deleting mdm profile opt ins")
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	return ctxerr.Wrap(ctx, err, "executing delete for mdm profile opt ins")
}

// deleteHostMDMProfileOptIns deletes all rows referencing the host.
func deleteHostMDMProfileOptIns(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM host_mdm_profile_opt_ins WHERE host_uuid = ?", hostUUID)
	return ctxerr.Wrap(ctx, err, "executing delete for mdm profile opt ins")
}

func (ds *Datastore) GetMDMAppleConfigProfileByTeamAndIdentifier(ctx context.Context, teamID *uint, profileIdentifier string) (*fleet.MDMAppleConfigProfile, error) {
	var tmID uint
	if teamID != nil {
		tmID = *teamID
	}
	const stmt = `
SELECT
	profile_uuid,
	profile_id,
	team_id,
	name,
	description,
	scope,
	identifier,
	mobileconfig,
	checksum,
	created_at,
	uploaded_at,
	secrets_updated_at
FROM
	mdm_apple_configuration_profiles
WHERE
	team_id = ? AND identifier = ?`
	var res fleet.MDMAppleConfigProfile
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, tmID, profileIdentifier); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithMessage(fmt.Sprintf("identifier: %s, fleet_id: %d", profileIdentifier, tmID)))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm apple config profile by team and identifier")
	}
	return &res, nil
}

func (ds *Datastore) DeleteMDMAppleConfigProfileByTeamAndIdentifier(ctx context.Context, teamID *uint, profileIdentifier string) error {
	if teamID == nil {
		teamID = new(uint(0))
	}

	res, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM mdm_apple_configuration_profiles WHERE team_id = ? AND identifier = ?`, teamID, profileIdentifier)
	if err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	if deleted, _ := res.RowsAffected(); deleted == 0 {
		message := fmt.Sprintf("identifier: %s, fleet_id: %d", profileIdentifier, *teamID)
		return ctxerr.Wrap(ctx, notFound("MDMAppleConfigProfile").WithMessage(message))
	}

	return nil
}

func (ds *Datastore) UpsertMDMAppleFleetConfigProfile(ctx context.Context, cp fleet.MDMAppleConfigProfile) error {
	var teamID uint
	if cp.TeamID != nil {
		teamID = *cp.TeamID
	}
	if cp.Scope == "" {
		cp.Scope = fleet.PayloadScopeSystem
	}

	// This method skips the name-collision checks NewMDMAppleConfigProfile makes
	// against Windows/Android profiles and declarations, on the grounds that
	// users cannot take a Fleet-reserved name. Enforce that premise so a future
	// caller cannot use this path to bypass those checks for a user profile.
	if _, ok := fleetmdm.FleetReservedProfileNames()[cp.Name]; !ok {
		return ctxerr.Errorf(ctx, "profile %q is not fleet-controlled", cp.Name)
	}

	//
	// uploaded_at is assigned before checksum so it still compares against the
	// stored value: re-rendering identical bytes must leave the row untouched,
	// or the reconciler would treat it as a change.
	stmt := `
INSERT INTO mdm_apple_configuration_profiles
	(profile_uuid, team_id, identifier, name, scope, mobileconfig, checksum, uploaded_at)
VALUES
	(?, ?, ?, ?, ?, ?, UNHEX(MD5(?)), CURRENT_TIMESTAMP())
ON DUPLICATE KEY UPDATE
	uploaded_at = IF(checksum = UNHEX(MD5(VALUES(mobileconfig))), uploaded_at, CURRENT_TIMESTAMP()),
	name = VALUES(name),
	scope = VALUES(scope),
	mobileconfig = VALUES(mobileconfig),
	checksum = UNHEX(MD5(VALUES(mobileconfig)))`

	_, err := ds.writer(ctx).ExecContext(ctx, stmt,
		fleet.MDMAppleProfileUUIDPrefix+uuid.New().String(), teamID, cp.Identifier, cp.Name, cp.Scope,
		cp.Mobileconfig, cp.Mobileconfig)
	return ctxerr.Wrap(ctx, err, "upsert fleet-controlled apple config profile")
}

func (ds *Datastore) GetHostMDMAppleProfiles(ctx context.Context, hostUUID string) ([]fleet.HostMDMAppleProfile, error) {
	// Use the profile's name, since the host's copy isn't updated on a rename.
	// The copy is only read once the profile is deleted, which refreshes it.
	stmt := fmt.Sprintf(
		`
SELECT
	hmap.profile_uuid,
	COALESCE(macp.name, hmap.profile_name) AS name,
	hmap.profile_identifier AS identifier,
	-- internally, a NULL status implies that the cron needs to pick up
	-- this profile, for the user that difference doesn't exist, the
	-- profile is effectively pending. This is consistent with all our
	-- aggregation functions.
	COALESCE(hmap.status, '%s') AS status,
	COALESCE(hmap.operation_type, '') AS operation_type,
	COALESCE(hmap.detail, '') AS detail,
	hmap.scope,
	CASE
		WHEN hmap.scope = 'User' THEN  COALESCE((SELECT nu.user_short_name FROM nano_enrollments ne INNER JOIN nano_users nu ON ne.user_id = nu.id WHERE ne.type = 'User' AND ne.enabled = 1 AND ne.device_id = hmap.host_uuid ORDER BY ne.created_at ASC, ne.id ASC LIMIT 1), '')
		ELSE ''
	END AS managed_local_account,
	COALESCE(macp.hidden, FALSE) AS hidden,
	COALESCE(macp.self_service, FALSE) AS self_service
FROM
	host_mdm_apple_profiles hmap
	LEFT JOIN mdm_apple_configuration_profiles macp
		ON hmap.profile_uuid = macp.profile_uuid
WHERE
	hmap.host_uuid = ? AND (NOT (hmap.operation_type = '%s' AND COALESCE(hmap.status, '%s') IN('%s', '%s')))

UNION ALL

SELECT
	hmad.declaration_uuid AS profile_uuid,
	COALESCE(mad.name, hmad.declaration_name) AS name,
	hmad.declaration_identifier AS identifier,
	-- internally, a NULL status implies that the cron needs to pick up
	-- this profile, for the user that difference doesn't exist, the
	-- profile is effectively pending. This is consistent with all our
	-- aggregation functions.
	COALESCE(hmad.status, '%s') AS status,
	COALESCE(hmad.operation_type, '') AS operation_type,
	COALESCE(hmad.detail, '') AS detail,
	hmad.scope,
	CASE
		WHEN hmad.scope = 'User' THEN  COALESCE((SELECT nu.user_short_name FROM nano_enrollments ne INNER JOIN nano_users nu ON ne.user_id = nu.id WHERE ne.type = 'User' AND ne.enabled = 1 AND ne.device_id = hmad.host_uuid ORDER BY ne.created_at ASC, ne.id ASC LIMIT 1), '')
		ELSE ''
	END AS managed_local_account,
	COALESCE(mad.hidden, FALSE) AS hidden,
	FALSE AS self_service
FROM
	host_mdm_apple_declarations hmad
	LEFT JOIN mdm_apple_declarations mad
		ON hmad.declaration_uuid = mad.declaration_uuid
WHERE
	hmad.host_uuid = ? AND hmad.declaration_name NOT IN (?) AND NOT (hmad.operation_type = '%s' AND COALESCE(hmad.status, '%s') IN('%s', '%s'))`,
		fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeRemove,
		fleet.MDMDeliveryPending,
		fleet.MDMDeliveryVerifying,
		fleet.MDMDeliveryVerified,
		fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeRemove,
		fleet.MDMDeliveryPending,
		fleet.MDMDeliveryVerifying,
		fleet.MDMDeliveryVerified,
	)

	stmt, args, err := sqlx.In(stmt, hostUUID, hostUUID, fleetmdm.ListFleetReservedMacOSDeclarationNames())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	var profiles []fleet.HostMDMAppleProfile
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &profiles, stmt, args...); err != nil {
		return nil, err
	}
	return profiles, nil
}

func (ds *Datastore) GetAppleHostMDMCertificateProfile(ctx context.Context, hostUUID string,
	profileUUID string, caName string,
) (*fleet.HostMDMCertificateProfile, error) {
	stmt := `
	SELECT
		hmap.host_uuid,
		hmap.profile_uuid,
		hmap.status,
		hmmc.challenge_retrieved_at,
		hmmc.not_valid_before,
		hmmc.not_valid_after,
		hmmc.type,
		hmmc.ca_name,
		hmmc.serial
	FROM
		host_mdm_apple_profiles hmap
	JOIN host_mdm_managed_certificates hmmc
		ON hmap.host_uuid = hmmc.host_uuid AND hmap.profile_uuid = hmmc.profile_uuid
	WHERE
		hmmc.host_uuid = ? AND hmmc.profile_uuid = ? AND hmmc.ca_name = ?`
	var profile fleet.HostMDMCertificateProfile
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &profile, stmt, hostUUID, profileUUID, caName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &profile, nil
}

// ResendHostCertificateProfile marks the given profile UUID to be resent to the host with the given UUID. It
// also deactivates prior nano commands and resets the retry counter for the profile UUID and host UUID.
//
// FIXME: We really should have a more generic function to handle this. Something seems off with our
// existing methods for "resending" profiles. Scenarios have been observed where the old command
// bytes are sent again without reevaluating the profile variables, which is particularly problematic
// for certificate profiles where we need to regenerate the dynamic challenges. The main difference between
// the existing flow and the implementation below is that it zeroes out prior retries and blanks the
// command uuid to force the reconcile cron to reevaluate the command template to generate
// the challenge. It feels like we have some leaky abstractions somewhere that we need to clean up.
func (ds *Datastore) ResendHostCertificateProfile(ctx context.Context, hostUUID string, profUUID string) error {
	deactivateNanoStmt := `
UPDATE
	nano_enrollment_queue
	JOIN nano_enrollments ne
		ON nano_enrollment_queue.id = ne.id
	JOIN host_mdm_apple_profiles hmap
		ON hmap.command_uuid = nano_enrollment_queue.command_uuid AND
			hmap.host_uuid = ne.device_id
SET
	nano_enrollment_queue.active = 0
WHERE
	hmap.profile_uuid = ? AND
	hmap.host_uuid = ?`

	// TODO: figure out variables_updated_at timing skew with jordan
	updateStmt := `
UPDATE
	host_mdm_apple_profiles
SET
	status = NULL,
	command_uuid = '',
	detail = '',
	retries = 0,
	variables_updated_at = NOW(6)
WHERE
	profile_uuid = ? AND
	host_uuid = ? AND
	operation_type = ?`

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, deactivateNanoStmt, profUUID, hostUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deactivating nano_enrollment_queue for commands that were pending send to host")
		}
		if rows, _ := res.RowsAffected(); rows == 0 {
			// this should never happen, log for debugging
			ds.logger.ErrorContext(ctx, "resend custom scep profile: nano not deactivated", "host_uuid", hostUUID, "profile_uuid", profUUID)
		}

		res, err = tx.ExecContext(ctx, updateStmt, profUUID, hostUUID, fleet.MDMOperationTypeInstall)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resending host MDM profile")
		}
		if rows, _ := res.RowsAffected(); rows == 0 {
			// this should never happen, log for debugging
			ds.logger.ErrorContext(ctx, "resend custom scep profile: host mdm apple profiles not updated", "host_uuid", hostUUID, "profile_uuid", profUUID)
		}

		return appleProfilesStatusRollup.refreshDB(ctx, tx, []string{hostUUID}, true)
	})
}

// seedSelfServiceProfileOptInsDB opts in every host that has the profiles installed.
// It must run in the same transaction that flips the profiles to self-service,
// or the reconciler could observe self-service without opt-ins and remove them.
func seedSelfServiceProfileOptInsDB(ctx context.Context, tx sqlx.ExtContext, profileUUIDs []string) error {
	if len(profileUUIDs) == 0 {
		return nil
	}
	stmt, args, err := sqlx.In(`INSERT IGNORE INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid)
SELECT host_uuid, profile_uuid FROM host_mdm_apple_profiles WHERE profile_uuid IN (?) AND operation_type = ?`,
		profileUUIDs, fleet.MDMOperationTypeInstall)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build seed self-service opt-ins")
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	return ctxerr.Wrap(ctx, err, "seed self-service opt-ins")
}

// batchSetMDMAppleProfilesDB must be called from inside a transaction.
func (ds *Datastore) batchSetMDMAppleProfilesDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	tmID *uint,
	profiles []*fleet.MDMAppleConfigProfile,
	profilesVariablesByIdentifier []fleet.MDMProfileIdentifierFleetVariables,
) (updatedDB bool, err error) {
	const loadExistingProfiles = `
SELECT
  identifier,
  profile_uuid,
  name,
  mobileconfig,
  secrets_updated_at,
  self_service
FROM
  mdm_apple_configuration_profiles
WHERE
  team_id = ? AND
  identifier IN (?)
`

	const moveRenamedProfileAside = `
UPDATE
  mdm_apple_configuration_profiles
SET
  name = ?
WHERE
  profile_uuid = ?
`

	const deleteProfilesNotInList = `
DELETE FROM
  mdm_apple_configuration_profiles
WHERE
  team_id = ? AND
  identifier NOT IN (?)
`

	const loadToBeDeletedProfilesNotInList = `
SELECT
	profile_uuid
FROM
	mdm_apple_configuration_profiles
WHERE
	team_id = ? AND
	identifier NOT IN (?)
`

	const insertNewOrEditedProfile = `
INSERT INTO
  mdm_apple_configuration_profiles (
    profile_uuid, team_id, identifier, name, description, scope, mobileconfig, checksum, uploaded_at, secrets_updated_at, self_service, hidden,
    has_filevault_payload, has_fde_recovery_key_escrow_payload
  )
VALUES
  -- see https://stackoverflow.com/a/51393124/1094941
  ( CONCAT('` + fleet.MDMAppleProfileUUIDPrefix + `', CONVERT(uuid() USING utf8mb4)), ?, ?, ?, ?, ?, ?, UNHEX(MD5(mobileconfig)), CURRENT_TIMESTAMP(6), ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
  -- a rename alone doesn't re-send the profile, so it isn't a new upload
  uploaded_at = IF(checksum = VALUES(checksum), uploaded_at, CURRENT_TIMESTAMP(6)),
  secrets_updated_at = VALUES(secrets_updated_at),
  checksum = VALUES(checksum),
  name = VALUES(name),
  description = VALUES(description),
  mobileconfig = VALUES(mobileconfig),
  self_service = VALUES(self_service),
  hidden = VALUES(hidden),
  has_filevault_payload = VALUES(has_filevault_payload),
  has_fde_recovery_key_escrow_payload = VALUES(has_fde_recovery_key_escrow_payload)
`

	// use a profile team id of 0 if no-team
	var profTeamID uint
	if tmID != nil {
		profTeamID = *tmID
	}

	// We don't verify profile scopes conflict, as we have already done it at the service level

	// build a list of identifiers for the incoming profiles, will keep the
	// existing ones if there's a match and no change
	incomingIdents := make([]string, len(profiles))
	// at the same time, index the incoming profiles keyed by identifier for ease
	// or processing
	incomingProfs := make(map[string]*fleet.MDMAppleConfigProfile, len(profiles))
	for i, p := range profiles {
		incomingIdents[i] = p.Identifier
		incomingProfs[p.Identifier] = p
	}

	var existingProfiles []*fleet.MDMAppleConfigProfile

	if len(incomingIdents) > 0 {
		// load existing profiles that match the incoming profiles by identifiers
		stmt, args, err := sqlx.In(loadExistingProfiles, profTeamID, incomingIdents)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "build query to load existing profiles")
		}
		if err := sqlx.SelectContext(ctx, tx, &existingProfiles, stmt, args...); err != nil {
			return false, ctxerr.Wrap(ctx, err, "load existing profiles")
		}
	}

	// figure out if we need to delete any profiles
	keepIdents := make([]string, 0, len(incomingIdents))
	var flippedToSelfService []string
	for _, p := range existingProfiles {
		if newP := incomingProfs[p.Identifier]; newP != nil {
			keepIdents = append(keepIdents, p.Identifier)
			if !p.SelfService && newP.SelfService {
				flippedToSelfService = append(flippedToSelfService, p.ProfileUUID)
			}
		}
	}

	// profiles that are managed and delivered by Fleet
	fleetIdents := []string{}
	for ident := range mobileconfig.FleetPayloadIdentifiers() {
		fleetIdents = append(fleetIdents, ident)
	}

	var (
		stmt                string
		args                []any
		deletedProfileUUIDs []string
	)
	// load the profiles that will be deleted, so we can cancel the install immediately
	stmt, args, err = sqlx.In(loadToBeDeletedProfilesNotInList, profTeamID, append(keepIdents, fleetIdents...))
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "build query to load profiles to be deleted")
	}
	if err := sqlx.SelectContext(ctx, tx, &deletedProfileUUIDs, stmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "load profiles to be deleted")
	}

	if len(deletedProfileUUIDs) > 0 {
		if err := snapshotProfileNamesForDeletionDB(ctx, tx, appleProfileNameTables, "p.profile_uuid IN (?)", deletedProfileUUIDs); err != nil {
			return false, err
		}
	}

	// delete the obsolete profiles (all those that are not in keepIdents or delivered by Fleet)
	var result sql.Result
	stmt, args, err = sqlx.In(deleteProfilesNotInList, profTeamID, append(keepIdents, fleetIdents...))
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "build statement to delete obsolete profiles")
	}
	if result, err = tx.ExecContext(ctx, stmt, args...); err != nil {
		if isMySQLForeignKey(err) {
			if strings.Contains(err.Error(), "fk_policies_resend_apple_profile") {
				return false, ctxerr.Wrap(ctx, &fleet.ConflictError{Message: "Couldn't delete. Policy automations use one or more of the profiles being deleted. Please disable policy automations for the profiles being deleted and try again."})
			}
		}
		return false, ctxerr.Wrap(ctx, err, "delete obsolete profiles")
	}
	if result != nil {
		rows, _ := result.RowsAffected()
		updatedDB = rows > 0
	}

	// The upserts below run one at a time in map order and (team_id, name) is
	// unique, so a chain or swap of names would fail unless each profile
	// happened to be renamed after the one holding its new name. Moving the
	// renamed ones aside first makes any order work. The temporary name must
	// not be in use by any kept or incoming profile: the upsert matches on any
	// unique key, so a clash would update the wrong row through the name.
	takenNames := make(map[string]struct{}, len(existingProfiles)+len(incomingProfs))
	for _, p := range existingProfiles {
		takenNames[p.Name] = struct{}{}
	}
	for _, p := range incomingProfs {
		takenNames[p.Name] = struct{}{}
	}
	for _, p := range existingProfiles {
		if newP := incomingProfs[p.Identifier]; newP == nil || newP.Name == p.Name {
			continue
		}
		tmpName := "fleet-renaming-" + p.ProfileUUID
		for i := 2; ; i++ {
			if _, taken := takenNames[tmpName]; !taken {
				break
			}
			tmpName = fmt.Sprintf("fleet-renaming-%s-%d", p.ProfileUUID, i)
		}
		takenNames[tmpName] = struct{}{}
		if _, err := tx.ExecContext(ctx, moveRenamedProfileAside, tmpName, p.ProfileUUID); err != nil {
			return false, ctxerr.Wrapf(ctx, err, "move renamed profile with identifier %q aside", p.Identifier)
		}
	}

	// insert the new profiles and the ones that have changed, and track those
	// that did insert or update, as we will need to update their variables (if
	// the profile did not change, its variables cannot have changed since the
	// contents is the same as it was already).
	for _, p := range incomingProfs {
		if result, err = tx.ExecContext(ctx, insertNewOrEditedProfile, profTeamID, p.Identifier, p.Name, p.Description, p.Scope,
			p.Mobileconfig, p.SecretsUpdatedAt, p.SelfService, p.Hidden, p.HasFileVaultPayload, p.HasFDERecoveryKeyEscrowPayload); err != nil {
			return false, ctxerr.Wrapf(ctx, err, "insert new/edited profile with identifier %q", p.Identifier)
		}
		didInsertOrUpdate := insertOnDuplicateDidInsertOrUpdate(result)

		updatedDB = updatedDB || didInsertOrUpdate
	}
	if err := seedSelfServiceProfileOptInsDB(ctx, tx, flippedToSelfService); err != nil {
		return false, err
	}

	var mappedIncomingProfiles []*BatchSetAssociationIncomingProfile
	for _, p := range profiles {
		mappedIncomingProfiles = append(mappedIncomingProfiles, &BatchSetAssociationIncomingProfile{
			Name:             p.Identifier,
			ProfileUUID:      p.ProfileUUID,
			LabelsIncludeAll: p.LabelsIncludeAll,
			LabelsIncludeAny: p.LabelsIncludeAny,
			LabelsExcludeAny: p.LabelsExcludeAny,
		})
	}

	updatedLabels, err := ds.batchSetLabelAndVariableAssociations(ctx, tx, "darwin", tmID, mappedIncomingProfiles, profilesVariablesByIdentifier)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "setting labels and variable associations")
	}

	return updatedDB || updatedLabels, nil
}

func (ds *Datastore) BulkDeleteMDMAppleHostsConfigProfiles(ctx context.Context, profs []*fleet.MDMAppleProfilePayload) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		return ds.bulkDeleteMDMAppleHostsConfigProfilesDB(ctx, tx, profs)
	})
}

func (ds *Datastore) bulkDeleteMDMAppleHostsConfigProfilesDB(ctx context.Context, tx sqlx.ExtContext, profs []*fleet.MDMAppleProfilePayload) error {
	if len(profs) == 0 {
		return nil
	}

	if err := transferAdoptedMDMManagedCertificatesDB(ctx, tx, profs); err != nil {
		return err
	}

	executeDeleteBatch := func(valuePart string, args []any) error {
		stmt := fmt.Sprintf(`DELETE FROM host_mdm_apple_profiles WHERE (profile_uuid, host_uuid) IN (%s)`, strings.TrimSuffix(valuePart, ","))
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "error deleting host_mdm_apple_profiles")
		}
		return nil
	}

	var (
		args       []any
		sb         strings.Builder
		batchCount int
	)

	const defaultBatchSize = 1000 // results in this times 2 placeholders
	batchSize := defaultBatchSize
	if ds.testDeleteMDMProfilesBatchSize > 0 {
		batchSize = ds.testDeleteMDMProfilesBatchSize
	}

	resetBatch := func() {
		batchCount = 0
		args = args[:0]
		sb.Reset()
	}

	for _, p := range profs {
		args = append(args, p.ProfileUUID, p.HostUUID)
		sb.WriteString("(?, ?),")
		batchCount++

		if batchCount >= batchSize {
			if err := executeDeleteBatch(sb.String(), args); err != nil {
				return err
			}
			resetBatch()
		}
	}

	if batchCount > 0 {
		if err := executeDeleteBatch(sb.String(), args); err != nil {
			return err
		}
	}

	hostUUIDs := make([]string, 0, len(profs))
	for _, p := range profs {
		hostUUIDs = append(hostUUIDs, p.HostUUID)
	}
	return appleProfilesStatusRollup.refreshDB(ctx, tx, hostUUIDs, false)
}

// transferAdoptedMDMManagedCertificatesDB moves the managed certificate rows of host profiles
// that another profile adopted over to that profile. Renewal and the cleanup cron join on the
// host profile row, so left behind they would lose a certificate that is still on the device.
func transferAdoptedMDMManagedCertificatesDB(ctx context.Context, tx sqlx.ExtContext, profs []*fleet.MDMAppleProfilePayload) error {
	type adoption struct{ fromProfileUUID, toProfileUUID string }
	hostUUIDsByAdoption := make(map[adoption][]string)
	for _, p := range profs {
		if p.AdoptedByProfileUUID != "" {
			a := adoption{fromProfileUUID: p.ProfileUUID, toProfileUUID: p.AdoptedByProfileUUID}
			hostUUIDsByAdoption[a] = append(hostUUIDsByAdoption[a], p.HostUUID)
		}
	}

	// The adopted rows track the certificates on the device, so they replace any rows the adopter
	// still has from an earlier stint in that fleet, including ones for CAs it no longer references.
	// The join skips hosts with nothing to transfer, so replaying an adoption from a stale snapshot
	// does not delete the rows an earlier pass already moved.
	const deleteSupersededStmt = `
		DELETE adopter FROM host_mdm_managed_certificates adopter
		JOIN host_mdm_managed_certificates adopted
			ON adopted.host_uuid = adopter.host_uuid AND adopted.profile_uuid = ?
		WHERE adopter.profile_uuid = ? AND adopter.host_uuid IN (?)`
	const transferStmt = `
		UPDATE host_mdm_managed_certificates SET profile_uuid = ?
		WHERE profile_uuid = ? AND host_uuid IN (?)`

	const batchSize = 1000
	for a, hostUUIDs := range hostUUIDsByAdoption {
		err := common_mysql.BatchProcessSimple(hostUUIDs, batchSize, func(batch []string) error {
			stmt, args, err := sqlx.In(deleteSupersededStmt, a.fromProfileUUID, a.toProfileUUID, batch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build delete superseded managed certificates")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "delete superseded managed certificates")
			}
			stmt, args, err = sqlx.In(transferStmt, a.toProfileUUID, a.fromProfileUUID, batch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build transfer managed certificates")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "transfer managed certificates")
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (ds *Datastore) GetMDMAppleProfilesContents(ctx context.Context, uuids []string) (map[string]mobileconfig.Mobileconfig, error) {
	if len(uuids) == 0 {
		return nil, nil
	}

	stmt := `
          SELECT profile_uuid, mobileconfig as mobileconfig
          FROM mdm_apple_configuration_profiles WHERE profile_uuid IN (?)
	`
	query, args, err := sqlx.In(stmt, uuids)
	if err != nil {
		return nil, err
	}

	rows, err := ds.reader(ctx).QueryxContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make(map[string]mobileconfig.Mobileconfig)
	for rows.Next() {
		var uid string
		var mobileconfig mobileconfig.Mobileconfig
		if err := rows.Scan(&uid, &mobileconfig); err != nil {
			return nil, err
		}
		results[uid] = mobileconfig
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// acmeProfileUUIDs returns the set of profile UUIDs in the payload whose
// config profile contains a com.apple.security.acme payload.
func (ds *Datastore) acmeProfileUUIDs(ctx context.Context, payload []*fleet.MDMAppleBulkUpsertHostProfilePayload) (map[string]struct{}, error) {
	seen := make(map[string]struct{}, len(payload))
	uuids := make([]string, 0, len(payload))
	for _, p := range payload {
		if _, ok := seen[p.ProfileUUID]; ok || p.ProfileUUID == "" {
			continue
		}
		seen[p.ProfileUUID] = struct{}{}
		uuids = append(uuids, p.ProfileUUID)
	}
	if len(uuids) == 0 {
		return map[string]struct{}{}, nil
	}

	stmt, args, err := sqlx.In(
		`SELECT profile_uuid FROM mdm_apple_configuration_profiles
			WHERE profile_uuid IN (?) AND LOCATE('com.apple.security.acme', mobileconfig) > 0`,
		uuids,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building acme profile lookup")
	}
	var acmeUUIDs []string
	// Read from the primary: a stale replica miss would persist
	// has_acme_payload=false and silently disable the removal trigger.
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &acmeUUIDs, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "looking up acme profiles")
	}
	res := make(map[string]struct{}, len(acmeUUIDs))
	for _, u := range acmeUUIDs {
		res[u] = struct{}{}
	}
	return res, nil
}

// BulkUpsertMDMAppleHostProfiles is used to update the status of profile delivery to hosts.
func (ds *Datastore) BulkUpsertMDMAppleHostProfiles(ctx context.Context, payload []*fleet.MDMAppleBulkUpsertHostProfilePayload) error {
	if len(payload) == 0 {
		return nil
	}

	// Persist the ACME flag so the RemoveProfile trigger can detect it after the
	// config profile is deleted.
	acmeProfiles, err := ds.acmeProfileUUIDs(ctx, payload)
	if err != nil {
		return err
	}

	executeUpsertBatch := func(valuePart string, args []any) error {
		stmt := fmt.Sprintf(
			`
	    INSERT INTO host_mdm_apple_profiles (
              profile_uuid,
              profile_identifier,
              profile_name,
              host_uuid,
              status,
              operation_type,
              detail,
              command_uuid,
              checksum,
              secrets_updated_at,
              ignore_error,
              variables_updated_at,
			  scope,
			  has_acme_payload
            )
            VALUES %s
            ON DUPLICATE KEY UPDATE
              status = VALUES(status),
              operation_type = VALUES(operation_type),
              detail = VALUES(detail),
              checksum = VALUES(checksum),
              secrets_updated_at = VALUES(secrets_updated_at),
              -- on a remove, only ever raise the ignore error flag
              ignore_error = IF(VALUES(operation_type) = '%s', ignore_error OR VALUES(ignore_error), VALUES(ignore_error)),
              profile_identifier = VALUES(profile_identifier),
              profile_name = VALUES(profile_name),
              command_uuid = VALUES(command_uuid),
              variables_updated_at = VALUES(variables_updated_at),
			  scope = VALUES(scope),
              -- preserve the install-time flag on remove ops (the config profile is gone by then)
              has_acme_payload = IF(VALUES(operation_type) = '%s', has_acme_payload, VALUES(has_acme_payload))`,
			strings.TrimSuffix(valuePart, ","), fleet.MDMOperationTypeRemove, fleet.MDMOperationTypeRemove,
		)

		// We need to run with retry due to deadlocks.
		// The INSERT/ON DUPLICATE KEY UPDATE pattern is prone to deadlocks when multiple
		// threads are modifying nearby rows. That's because this statement uses gap locks.
		// When two transactions acquire the same gap lock, they may deadlock.
		// Two simultaneous transactions may happen when cron job runs and the user is updating via the UI at the same time.
		err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			_, err := tx.ExecContext(ctx, stmt, args...)
			return err
		})
		return err
	}

	generateValueArgs := func(p *fleet.MDMAppleBulkUpsertHostProfilePayload) (string, []any) {
		_, hasACME := acmeProfiles[p.ProfileUUID]
		valuePart := "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?),"
		args := []any{
			p.ProfileUUID, p.ProfileIdentifier, p.ProfileName, p.HostUUID, p.Status, p.OperationType, p.Detail, p.CommandUUID,
			p.Checksum, p.SecretsUpdatedAt, p.IgnoreError, p.VariablesUpdatedAt, p.Scope, hasACME,
		}
		return valuePart, args
	}

	const defaultBatchSize = 1000 // number of parameters is this times number of placeholders
	batchSize := defaultBatchSize
	if ds.testUpsertMDMDesiredProfilesBatchSize > 0 {
		batchSize = ds.testUpsertMDMDesiredProfilesBatchSize
	}

	if err := batchProcessDB(payload, batchSize, generateValueArgs, executeUpsertBatch); err != nil {
		return err
	}

	hostUUIDs := make([]string, 0, len(payload))
	for _, p := range payload {
		hostUUIDs = append(hostUUIDs, p.HostUUID)
	}
	// The profile rows are already committed; failing here would stop the caller from enqueueing their commands. The
	// rollup is reporting-only and the reconcile cron repairs it.
	if err := appleProfilesStatusRollup.refreshDB(ctx, ds.writer(ctx), hostUUIDs, true); err != nil {
		ds.logger.ErrorContext(ctx, "updating apple profiles status rollup after bulk upsert", "err", err)
	}
	return nil
}

func (ds *Datastore) UpdateOrDeleteHostMDMAppleProfile(ctx context.Context, profile *fleet.HostMDMAppleProfile) error {
	if profile.OperationType == fleet.MDMOperationTypeRemove && profile.Status != nil {
		var ignoreError bool
		if *profile.Status == fleet.MDMDeliveryFailed {
			// Check whether we should ignore the error.
			err := sqlx.GetContext(ctx, ds.reader(ctx), &ignoreError, `
				SELECT ignore_error FROM host_mdm_apple_profiles WHERE host_uuid = ? AND command_uuid = ?`,
				profile.HostUUID, profile.CommandUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "get ignore error")
			}
		}
		if ignoreError ||
			(*profile.Status == fleet.MDMDeliveryVerifying || *profile.Status == fleet.MDMDeliveryVerified) {
			// In one transaction so a failed refresh keeps the row, and a retried report can find it and refresh again.
			return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
				if _, err := tx.ExecContext(ctx, `
          DELETE FROM host_mdm_apple_profiles
          WHERE host_uuid = ? AND command_uuid = ?
        `, profile.HostUUID, profile.CommandUUID); err != nil {
					return err
				}
				return appleProfilesStatusRollup.refreshDB(ctx, tx, []string{profile.HostUUID}, false)
			})
		}
	}

	detail := profile.Detail

	if profile.OperationType == fleet.MDMOperationTypeRemove && profile.Status != nil && *profile.Status == fleet.MDMDeliveryFailed {
		detail = fmt.Sprintf("Failed to remove: %s", detail)
	}

	// Check whether we want to set an install operation as 'verifying' for a
	// device Fleet manages over MDM only.
	var isMDMOnlyInstallVerifying bool
	if profile.OperationType == fleet.MDMOperationTypeInstall && profile.Status != nil && *profile.Status == fleet.MDMDeliveryVerifying {
		if err := ds.writer(ctx).GetContext(
			ctx, &isMDMOnlyInstallVerifying, `
          SELECT platform IN ('ios', 'ipados', 'tvos') FROM hosts WHERE uuid = ?`,
			profile.HostUUID,
		); err != nil {
			return err
		}
	}

	status := profile.Status
	if isMDMOnlyInstallVerifying {
		// iOS/iPadOS/tvOS devices do not have osquery,
		// thus they go from 'pending' straight to 'verified'
		status = &fleet.MDMDeliveryVerified
	}

	// We need to run with retry due to potential deadlocks with BulkSetPendingMDMHostProfiles.
	// Deadlock seen in 2024/12/12 loadtest: https://docs.google.com/document/d/1-Q6qFTd7CDm-lh7MVRgpNlNNJijk6JZ4KO49R1fp80U

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		if profile.VariablesUpdatedAt != nil {
			// Only update variable_updated_at if the caller supplied it. Not all callers care but
			// we don't want to "lose" it since the install time should never need to be earlier
			// than it currently is set to.
			_, err = tx.ExecContext(ctx, `
          UPDATE host_mdm_apple_profiles
          SET status = ?, operation_type = ?, detail = ?, variables_updated_at = ?
          WHERE host_uuid = ? AND command_uuid = ?
        `, status, profile.OperationType, detail, profile.VariablesUpdatedAt, profile.HostUUID, profile.CommandUUID)
		} else {
			_, err = tx.ExecContext(ctx, `
          UPDATE host_mdm_apple_profiles
          SET status = ?, operation_type = ?, detail = ?
          WHERE host_uuid = ? AND command_uuid = ?
        `, status, profile.OperationType, detail, profile.HostUUID, profile.CommandUUID)
		}
		if err != nil {
			return err
		}
		return appleProfilesStatusRollup.refreshDB(ctx, tx, []string{profile.HostUUID}, true)
	})
	return err
}

// NOTE: this method is only used internally to upsert Fleet-controlled
// profiles (called in service.ensureFleetProfiles with the Fleet configuration
// profiles). Those are known not to use any Fleet variables. This method must
// not be used for any profile that uses Fleet variables.
// Also note this method does not implement the "do not allow profile scope to change"
// logic that other methods do and if it is ever used for non-fleet-controlled profiles
// it will need to.
func (ds *Datastore) BulkUpsertMDMAppleConfigProfiles(ctx context.Context, payload []*fleet.MDMAppleConfigProfile) error {
	if len(payload) == 0 {
		return nil
	}

	var args []any
	var sb strings.Builder
	for _, cp := range payload {
		var teamID uint
		if cp.TeamID != nil {
			teamID = *cp.TeamID
		}

		args = append(args, teamID, cp.Identifier, cp.Name, cp.Scope, cp.Mobileconfig, cp.SecretsUpdatedAt)
		// see https://stackoverflow.com/a/51393124/1094941
		sb.WriteString("( CONCAT('a', CONVERT(uuid() USING utf8mb4)), ?, ?, ?, ?, ?, UNHEX(MD5(mobileconfig)), CURRENT_TIMESTAMP(), ?),")
	}

	stmt := fmt.Sprintf(`
          INSERT INTO
              mdm_apple_configuration_profiles (profile_uuid, team_id, identifier, name, scope, mobileconfig, checksum, uploaded_at, secrets_updated_at)
          VALUES %s
          ON DUPLICATE KEY UPDATE
            uploaded_at = IF(checksum = VALUES(checksum) AND name = VALUES(name), uploaded_at, CURRENT_TIMESTAMP()),
            mobileconfig = VALUES(mobileconfig),
            checksum = VALUES(checksum),
		    secrets_updated_at = VALUES(secrets_updated_at)
`, strings.TrimSuffix(sb.String(), ","))

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrapf(ctx, err, "upsert mdm config profiles")
	}

	return nil
}

func (ds *Datastore) CleanupHostMDMAppleProfiles(ctx context.Context) error {
	// Delete pending commands that don't have a corresponding entry in nano_enrollment_queue.
	// This could occur when the host re-enrolls in MDM with outstanding Pending commands.
	// This could also occur due to errors (i.e., large server/DB load) or server being stopped while processing the profiles.
	// After the entry is deleted, the mdm_apple_profile_manager job will try to requeue the profile.
	// The cutoff is read once, from the DB clock, so the DELETE can't match hosts the SELECT didn't, and that the rollup refresh misses.
	var cutoff time.Time
	if err := sqlx.GetContext(ctx, ds.writer(ctx), &cutoff, `SELECT NOW(6) - INTERVAL 1 HOUR`); err != nil {
		return ctxerr.Wrap(ctx, err, "get stale host_mdm_apple_profiles cutoff")
	}
	where := fmt.Sprintf(`
WHERE (
        hmap.status IS NULL
        OR hmap.status = '%s'
    )
    AND hmap.updated_at < ?
    AND NOT EXISTS (
        SELECT 1
        FROM
            nano_enrollments ne
            STRAIGHT_JOIN nano_enrollment_queue neq ON neq.id = ne.id
            AND neq.command_uuid = hmap.command_uuid
            AND neq.active = 1
        WHERE
            ne.device_id = hmap.host_uuid
            AND ne.enabled = 1
    )`,
		fleet.MDMDeliveryPending)
	var hostUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &hostUUIDs, `SELECT DISTINCT hmap.host_uuid FROM host_mdm_apple_profiles AS hmap`+where, cutoff); err != nil {
		return ctxerr.Wrap(ctx, err, "select hosts with stale host_mdm_apple_profiles")
	}
	if len(hostUUIDs) == 0 {
		return nil
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, `DELETE hmap FROM host_mdm_apple_profiles AS hmap`+where, cutoff); err != nil {
		return ctxerr.Wrap(ctx, err, "delete from host_mdm_apple_profiles")
	}
	return appleProfilesStatusRollup.refreshDB(ctx, ds.writer(ctx), hostUUIDs, false)
}

func (ds *Datastore) GetCustomDiskEncryptionProfiles(ctx context.Context, fleetID uint) (*fleet.CustomDiskEncryptionProfiles, error) {
	// Fleet's own FileVault profile shares the table but never has the flags set.
	const appleStmt = `
	SELECT
		COALESCE(MAX(has_filevault_payload), 0) AS file_vault,
		COALESCE(MAX(has_fde_recovery_key_escrow_payload), 0) AS escrow
	FROM mdm_apple_configuration_profiles
	WHERE team_id = ? AND (has_filevault_payload = 1 OR has_fde_recovery_key_escrow_payload = 1)`
	var apple struct {
		FileVault bool `db:"file_vault"`
		Escrow    bool `db:"escrow"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &apple, appleStmt, fleetID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get apple disk encryption profiles")
	}
	var windows [][]byte
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &windows,
		`SELECT syncml FROM mdm_windows_configuration_profiles WHERE team_id = ? AND targets_bitlocker_csp = 1`, fleetID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get windows disk encryption profiles")
	}
	return &fleet.CustomDiskEncryptionProfiles{AppleFileVault: apple.FileVault, AppleEscrow: apple.Escrow, WindowsBitLocker: windows}, nil
}

func (ds *Datastore) ApplyHostMDMProfileOptInChanges(ctx context.Context, changes *fleet.MDMProfileOptInChanges) error {
	if changes == nil || (len(changes.Add) == 0 && len(changes.Purge) == 0) {
		return nil
	}

	// sqlx.In can't expand a slice of (host, profile) structs, so build the tuples by hand.
	pairsToArgs := func(pairs []fleet.HostProfileUUID) (string, []any) {
		args := make([]any, 0, 2*len(pairs))
		for _, p := range pairs {
			args = append(args, p.HostUUID, p.ProfileUUID)
		}
		return strings.TrimSuffix(strings.Repeat("(?, ?),", len(pairs)), ","), args
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := common_mysql.BatchProcessSimple(changes.Add, hostIDsFanoutBatchSize, func(batch []fleet.HostProfileUUID) error {
			values, args := pairsToArgs(batch)
			stmt := `INSERT IGNORE INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid) VALUES ` + values
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "adding host mdm profile opt-ins")
			}
			return nil
		}); err != nil {
			return err
		}

		return common_mysql.BatchProcessSimple(changes.Purge, hostIDsFanoutBatchSize, func(batch []fleet.HostProfileUUID) error {
			values, args := pairsToArgs(batch)
			stmt := `DELETE FROM host_mdm_profile_opt_ins WHERE (host_uuid, profile_uuid) IN (` + values + `)`
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "purging host mdm profile opt-ins")
			}
			return nil
		})
	})
}

func (ds *Datastore) BulkGetHostMDMProfileOptIns(ctx context.Context, hostUUIDs []string) (map[string]map[string]struct{}, error) {
	return ds.bulkGetHostMDMProfileOptInsTransaction(ctx, ds.reader(ctx), hostUUIDs)
}

func (ds *Datastore) bulkGetHostMDMProfileOptInsTransaction(
	ctx context.Context,
	tx common_mysql.DBReadTx,
	hostUUIDs []string,
) (map[string]map[string]struct{}, error) {
	out := make(map[string]map[string]struct{}, len(hostUUIDs))
	if len(hostUUIDs) == 0 {
		return out, nil
	}

	const stmt = `
		SELECT
			host_uuid,
			profile_uuid
		FROM host_mdm_profile_opt_ins
		WHERE host_uuid IN (?)
	`

	err := common_mysql.BatchProcessSimple(hostUUIDs, 5000, func(batch []string) error {
		q, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build host mdm profile opt-ins")
		}

		var rows []struct {
			HostUUID    string `db:"host_uuid"`
			ProfileUUID string `db:"profile_uuid"`
		}
		if err := sqlx.SelectContext(ctx, tx, &rows, q, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select host mdm profile opt-ins")
		}

		for _, r := range rows {
			if _, ok := out[r.HostUUID]; !ok {
				out[r.HostUUID] = make(map[string]struct{})
			}
			out[r.HostUUID][r.ProfileUUID] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "batch process host mdm profile opt-ins")
	}

	return out, nil
}

func (ds *Datastore) HasHostMDMProfileOptIn(ctx context.Context, hostUUID, profileUUID string) (bool, error) {
	if hostUUID == "" {
		return false, fleet.NewInvalidArgumentError("hostUUID", "hostUUID cannot be empty")
	}
	if profileUUID == "" {
		return false, fleet.NewInvalidArgumentError("profileUUID", "profileUUID cannot be empty")
	}

	out, err := ds.BulkGetHostMDMProfileOptIns(ctx, []string{hostUUID})
	if err != nil {
		return false, err
	}
	if profiles, ok := out[hostUUID]; ok {
		_, optedIn := profiles[profileUUID]
		return optedIn, nil
	}
	return false, nil
}

func (ds *Datastore) QueueHostMDMAppleProfileInstall(ctx context.Context, hostUUID string, profile *fleet.AppleProfileForReconcile) error {
	// command_uuid is kept on conflict so the reconciler can cancel whatever command it supersedes.
	stmt := `
INSERT INTO host_mdm_apple_profiles
	(host_uuid, profile_uuid, profile_identifier, profile_name, checksum, secrets_updated_at, scope, operation_type, status, command_uuid, detail)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, '', '')
ON DUPLICATE KEY UPDATE
	profile_identifier = VALUES(profile_identifier),
	profile_name = VALUES(profile_name),
	checksum = VALUES(checksum),
	secrets_updated_at = VALUES(secrets_updated_at),
	scope = VALUES(scope),
	operation_type = VALUES(operation_type),
	status = NULL,
	detail = '',
	retries = 0`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, profile.ProfileUUID, profile.ProfileIdentifier, profile.ProfileName,
		profile.Checksum, profile.SecretsUpdatedAt, profile.Scope, fleet.MDMOperationTypeInstall); err != nil {
		return ctxerr.Wrap(ctx, err, "queue host mdm apple profile install")
	}
	return appleProfilesStatusRollup.refreshDB(ctx, ds.writer(ctx), []string{hostUUID}, true)
}

func (ds *Datastore) QueueHostMDMAppleProfileRemoval(ctx context.Context, hostUUID, profileUUID string) error {
	// An install that was never sent to the device has nothing to remove, so drop the row instead.
	if _, err := ds.writer(ctx).ExecContext(ctx, `
DELETE FROM host_mdm_apple_profiles
WHERE host_uuid = ? AND profile_uuid = ? AND operation_type = ? AND status IS NULL AND command_uuid = ''`,
		hostUUID, profileUUID, fleet.MDMOperationTypeInstall); err != nil {
		return ctxerr.Wrap(ctx, err, "delete unsent host mdm apple profile install")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, `
UPDATE host_mdm_apple_profiles
SET operation_type = ?, status = NULL, detail = '', retries = 0
WHERE host_uuid = ? AND profile_uuid = ?`,
		fleet.MDMOperationTypeRemove, hostUUID, profileUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "queue host mdm apple profile removal")
	}
	return appleProfilesStatusRollup.refreshDB(ctx, ds.writer(ctx), []string{hostUUID}, false)
}
