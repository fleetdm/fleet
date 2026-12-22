package mysql

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mdm "github.com/fleetdm/fleet/v4/server/mdm"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nanomdm_mysql "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/storage/mysql"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// hostMDMCommandsBatchSize bounds the rows per statement when inserting or deleting host MDM
// commands. This is a var so that it can be modified in tests.
var hostMDMCommandsBatchSize = 10000

func isAppleHostConnectedToFleetMDM(ctx context.Context, q sqlx.QueryerContext, h *fleet.Host) (bool, error) {
	var uuid string

	// safe to use with interpolation rather than prepared statements because we're using a numeric
	// ID here
	err := sqlx.GetContext(ctx, q, &uuid, fmt.Sprintf(`
	  SELECT ne.id
	  FROM nano_enrollments ne
	    JOIN hosts h ON h.uuid = ne.id
	    JOIN host_mdm hm ON hm.host_id = h.id
	  WHERE h.id = %d
	    AND ne.enabled = 1
	    AND ne.type IN ('Device', 'User Enrollment (Device)')
	    AND hm.enrolled = 1 LIMIT 1
	`, h.ID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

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
	for i := 0; i < len(cps); i++ {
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
		ProfileID:    uint(profileID), //nolint:gosec // dismiss G115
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

func formatErrorDuplicateDeclaration(err error, decl *fleet.MDMAppleDeclaration) error {
	switch {
	case strings.Contains(err.Error(), "idx_mdm_apple_declaration_team_identifier"):
		return &existsError{
			ResourceType: "MDMAppleDeclaration.Identifier",
			Identifier:   decl.Identifier,
			TeamID:       decl.TeamID,
		}
	case strings.Contains(err.Error(), "idx_mdm_apple_declaration_team_name"):
		return &existsError{
			ResourceType: "MDMAppleDeclaration.Name",
			Identifier:   decl.Name,
			TeamID:       decl.TeamID,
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
		teamID = ptr.Uint(0)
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

func (ds *Datastore) GetMDMAppleDeclaration(ctx context.Context, declUUID string) (*fleet.MDMAppleDeclaration, error) {
	stmt := `
SELECT
	declaration_uuid,
	team_id,
	name,
	description,
	identifier,
	raw_json,
	scope,
	token,
	created_at,
	uploaded_at,
	secrets_updated_at,
	hidden
FROM
	mdm_apple_declarations
WHERE
	declaration_uuid = ?`

	var res fleet.MDMAppleDeclaration
	err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, declUUID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleDeclaration").WithName(declUUID))
		}

		return nil, ctxerr.Wrap(ctx, err, "get mdm apple declaration")
	}

	labels, err := ds.listProfileLabelsForProfiles(ctx, nil, nil, nil, []string{res.DeclarationUUID})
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

	// Callers that write the declaration back must carry this forward; one
	// written without an activation has its stored activation deleted.
	activation, err := ds.getCustomActivationForDeclaration(ctx, res.DeclarationUUID)
	if err != nil {
		return nil, err
	}
	res.Activation = activation

	return &res, nil
}

// Returns nil when the declaration has none, which is a normal state.
func (ds *Datastore) getCustomActivationForDeclaration(ctx context.Context, declUUID string) (*fleet.MDMAppleCustomActivation, error) {
	const stmt = `
SELECT
	activation_uuid,
	team_id,
	identifier,
	raw_json,
	declaration_uuid,
	configuration_identifier,
	secrets_updated_at,
	created_at,
	uploaded_at
FROM
	mdm_apple_ddm_activations
WHERE
	declaration_uuid = ?`

	var act fleet.MDMAppleCustomActivation
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &act, stmt, declUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get declaration custom activation")
	}
	return &act, nil
}

func (ds *Datastore) DeleteMDMAppleDeclaration(ctx context.Context, declUUID string) error {
	var affectedHostUUIDs []string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		hosts, err := deleteMDMAppleDeclarationAndPostProcessing(ctx, tx, declUUID)
		affectedHostUUIDs = hosts
		return err
	})
	if err != nil {
		return err
	}
	ds.dispatchAppleStatusRollupRefresh(ctx, appleDeclarationsStatusRollup, affectedHostUUIDs)
	return nil
}

// deleteMDMAppleDeclarationAndPostProcessing returns the hosts whose declaration rows changed; the tx owner refreshes their
// status rollup after commit.
func deleteMDMAppleDeclarationAndPostProcessing(ctx context.Context, tx sqlx.ExtContext, declUUID string) ([]string, error) {
	if err := deleteMDMAppleDeclaration(ctx, tx, declUUID); err != nil {
		return nil, err
	}
	// cancel any pending host installs immediately for this declaration
	return cancelAppleHostInstallsForDeletedMDMDeclarations(ctx, tx, []string{declUUID})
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

// cancelAppleHostInstallsForDeletedMDMDeclarations returns the hosts that had rows for the declarations; the tx owner refreshes
// their status rollup after commit.
func cancelAppleHostInstallsForDeletedMDMDeclarations(ctx context.Context, tx sqlx.ExtContext, declUUIDs []string) ([]string, error) {
	// For Apple declarations, we can safely delete the rows for hosts where
	// status is NULL and operation type is install, but if the status is not
	// NULL, we need to change the operation to remove and set the status to NULL
	// (i.e. Enforcing removal (pending)) so that on the next reconcile there is
	// a DDM command issued to sync the host with the new declarative state
	// (which will not include the deleted declaration(s) anymore).

	if len(declUUIDs) == 0 {
		return nil, nil
	}

	affectedHostUUIDs, err := selectHostUUIDsWithRowsDB(ctx, tx, "host_mdm_apple_declarations", "declaration_uuid", declUUIDs)
	if err != nil {
		return nil, err
	}

	const delStmt = `
	DELETE FROM
		host_mdm_apple_declarations
	WHERE
		declaration_uuid IN (?) AND
		( status IS NULL OR status IN (?) ) AND
		operation_type = ?`

	stmt, args, err := sqlx.In(delStmt, declUUIDs, []fleet.MDMDeliveryStatus{fleet.MDMDeliveryPending, fleet.MDMDeliveryFailed}, fleet.MDMOperationTypeInstall)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "deleting host_mdm_apple_declarations that have not been sent to host")
	}

	const updStmt = `
	UPDATE
		host_mdm_apple_declarations
	SET
		status = NULL,
		operation_type = ?
	WHERE
		declaration_uuid IN (?) AND
		status IS NOT NULL AND
		operation_type = ?`

	stmt, args, err = sqlx.In(updStmt, fleet.MDMOperationTypeRemove, declUUIDs, fleet.MDMOperationTypeInstall)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building in statement")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "updating host_mdm_apple_declarations that may have been sent to host")
	}

	return affectedHostUUIDs, nil
}

func (ds *Datastore) DeleteMDMAppleDeclarationByName(ctx context.Context, teamID *uint, name string) error {
	var affectedHostUUIDs []string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		const loadStmt = `SELECT declaration_uuid FROM mdm_apple_declarations WHERE team_id = ? AND name = ?`
		var globalOrTmID uint
		if teamID != nil {
			globalOrTmID = *teamID
		}
		var declUUID string
		err := sqlx.GetContext(ctx, tx, &declUUID, loadStmt, globalOrTmID, name)
		switch {
		case err == nil:
			// Declaration exists, delete it.
			hosts, err := deleteMDMAppleDeclarationAndPostProcessing(ctx, tx, declUUID)
			affectedHostUUIDs = hosts
			return err
		case errors.Is(err, sql.ErrNoRows):
			// Declaration doesn't exist, nothing to do.
			return nil
		default:
			return ctxerr.Wrap(ctx, err, "load apple mdm declaration")
		}
	})
	if err != nil {
		return err
	}
	ds.dispatchAppleStatusRollupRefresh(ctx, appleDeclarationsStatusRollup, affectedHostUUIDs)
	return nil
}

func deleteMDMAppleDeclaration(ctx context.Context, tx sqlx.ExtContext, uuid string) error {
	if err := snapshotProfileNamesForDeletionDB(ctx, tx, declarationNameTables, "p.declaration_uuid = ?", uuid); err != nil {
		return err
	}

	stmt := `DELETE FROM mdm_apple_declarations WHERE declaration_uuid = ?`
	res, err := tx.ExecContext(ctx, stmt, uuid)
	if err != nil {
		return ctxerr.Wrap(ctx, err)
	}

	deleted, _ := res.RowsAffected()
	if deleted != 1 {
		return ctxerr.Wrap(ctx, notFound("MDMAppleDeclaration").WithName(uuid))
	}

	return nil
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
		teamID = ptr.Uint(0)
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

func (ds *Datastore) NewMDMAppleEnrollmentProfile(
	ctx context.Context,
	payload fleet.MDMAppleEnrollmentProfilePayload,
) (*fleet.MDMAppleEnrollmentProfile, error) {
	res, err := ds.writer(ctx).ExecContext(
		ctx,
		`
INSERT INTO
    mdm_apple_enrollment_profiles (token, type, dep_profile)
VALUES (?, ?, ?)
ON DUPLICATE KEY UPDATE
    token = VALUES(token),
    type = VALUES(type),
    dep_profile = VALUES(dep_profile)
`,
		payload.Token, payload.Type, payload.DEPProfile,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err)
	}
	id, _ := res.LastInsertId()
	return &fleet.MDMAppleEnrollmentProfile{
		ID:         uint(id), //nolint:gosec // dismiss G115
		Token:      payload.Token,
		Type:       payload.Type,
		DEPProfile: payload.DEPProfile,
	}, nil
}

func (ds *Datastore) GetMDMAppleEnrollmentProfileByToken(ctx context.Context, token string) (*fleet.MDMAppleEnrollmentProfile, error) {
	var enrollment fleet.MDMAppleEnrollmentProfile
	if err := sqlx.GetContext(
		ctx, ds.reader(ctx),
		&enrollment,
		`
SELECT
    id,
    token,
    type,
    dep_profile,
    created_at,
    updated_at
FROM
    mdm_apple_enrollment_profiles
WHERE
    token = ? OR (previous_token = ? AND previous_token_expires_at > NOW(6))
`,
		token, token,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleEnrollmentProfile"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get enrollment profile by token")
	}
	return &enrollment, nil
}

func (ds *Datastore) RotateMDMAppleAutomaticEnrollmentToken(ctx context.Context, newToken string, gracePeriod time.Duration, profileUpdateJob *fleet.Job) (*time.Time, error) {
	if newToken == "" {
		return nil, ctxerr.New(ctx, "new automatic enrollment token is required")
	}
	if gracePeriod < 0 {
		return nil, ctxerr.New(ctx, "grace period can't be negative")
	}
	if profileUpdateJob == nil {
		return nil, ctxerr.New(ctx, "profile update job is required")
	}

	var previousTokenExpiresAt *time.Time
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// MySQL evaluates single-table UPDATE assignments left to right, so
		// previous_token gets the token being replaced.
		const rotateStmt = `
UPDATE mdm_apple_enrollment_profiles
SET
    previous_token = IF(? > 0, token, NULL),
    previous_token_expires_at = IF(? > 0, NOW(6) + INTERVAL ? MICROSECOND, NULL),
    token = ?
WHERE
    type = ? AND token IS NOT NULL AND token != ''`
		micros := gracePeriod.Microseconds()
		res, err := tx.ExecContext(ctx, rotateStmt, micros, micros, micros, newToken, fleet.MDMAppleEnrollmentTypeAutomatic)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "rotate automatic enrollment token")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ctxerr.Wrap(ctx, notFound("MDMAppleEnrollmentProfile"), "rotate automatic enrollment token")
		}

		const expiresStmt = `SELECT previous_token_expires_at FROM mdm_apple_enrollment_profiles WHERE type = ?`
		if err := sqlx.GetContext(ctx, tx, &previousTokenExpiresAt, expiresStmt, fleet.MDMAppleEnrollmentTypeAutomatic); err != nil {
			return ctxerr.Wrap(ctx, err, "get previous automatic enrollment token expiration")
		}

		// Queued in the same transaction so the new token is never stored without
		// the job that publishes it to Apple. Otherwise a retry after a failed
		// enqueue would rotate again and drop the token Apple still advertises.
		if _, err := insertJobDB(ctx, tx, profileUpdateJob); err != nil {
			return ctxerr.Wrap(ctx, err, "queue automatic enrollment profile update job")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return previousTokenExpiresAt, nil
}

func (ds *Datastore) GetMDMAppleEnrollmentProfileByType(ctx context.Context, typ fleet.MDMAppleEnrollmentType) (*fleet.MDMAppleEnrollmentProfile, error) {
	var enrollment fleet.MDMAppleEnrollmentProfile
	if err := sqlx.GetContext(
		ctx, ds.writer(ctx), // use writer as it is used just after creation in some cases
		&enrollment,
		`
SELECT
    id,
    token,
    type,
    dep_profile,
    created_at,
    updated_at
FROM
    mdm_apple_enrollment_profiles
WHERE
    type = ?
`,
		typ,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleEnrollmentProfile"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get enrollment profile by type")
	}
	return &enrollment, nil
}

func (ds *Datastore) GetMDMAppleCommandRequestType(ctx context.Context, commandUUID string) (string, error) {
	var rt string
	err := sqlx.GetContext(ctx, ds.reader(ctx), &rt, `SELECT request_type FROM nano_commands WHERE command_uuid = ?`, commandUUID)
	if err == sql.ErrNoRows {
		return "", ctxerr.Wrap(ctx, notFound("MDMAppleCommand").WithName(commandUUID))
	}
	return rt, err
}

func (ds *Datastore) IsMDMAppleCommandQueuedForEnrollment(ctx context.Context, enrollmentID, commandUUID string) (bool, error) {
	var exists bool
	// primary, like nanomdm's StoreCommandReport, so a just-enqueued command isn't missed due to replica lag
	err := sqlx.GetContext(ctx, ds.writer(ctx), &exists,
		`SELECT EXISTS(SELECT 1 FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?)`, enrollmentID, commandUUID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "check command queued for enrollment")
	}
	return exists, nil
}

func (ds *Datastore) GetVPPCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
	var results []*fleet.MDMCommandResult
	err := sqlx.SelectContext(
		ctx,
		ds.reader(ctx),
		&results,
		`
SELECT
	ncr.id as host_uuid,
	ncr.command_uuid,
	ncr.status,
	ncr.result,
	ncr.updated_at,
	nc.request_type,
	nc.command as payload,
	nc.name
FROM
	nano_command_results ncr
INNER JOIN
	nano_commands nc ON ncr.command_uuid = nc.command_uuid AND ncr.id = ? AND ncr.command_uuid = ?
LEFT JOIN
	host_vpp_software_installs hvsi ON ncr.command_uuid = hvsi.command_uuid
LEFT JOIN
	upcoming_activities ua ON ncr.command_uuid = ua.execution_id AND ua.activity_type = 'software_install'
WHERE
	ua.id IS NOT NULL OR
	hvsi.id IS NOT NULL
`, hostUUID, commandUUID,
	)

	if err == sql.ErrNoRows || len(results) == 0 {
		var validCommandExists bool
		err = sqlx.GetContext(
			ctx,
			ds.reader(ctx),
			&validCommandExists,
			`SELECT COUNT(*) > 0 command_exists
					FROM hosts h
					LEFT JOIN host_vpp_software_installs hvsi ON h.id = hvsi.host_id AND hvsi.command_uuid = ?
					LEFT JOIN upcoming_activities ua ON h.id = ua.host_id AND ua.execution_id = ?
					WHERE h.uuid = ? AND (hvsi.id IS NOT NULL OR ua.id IS NOT NULL)`,
			commandUUID,
			commandUUID,
			hostUUID,
		)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get vpp command existence")
		}
		if validCommandExists {
			return nil, nil // no results, but command did reference a VPP install
		}
		return nil, notFound("HostMDMCommand").WithName(commandUUID)
	}

	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get vpp command results")
	}
	return results, nil
}

func (ds *Datastore) GetMDMAppleCommandResults(ctx context.Context, commandUUID string, hostUUID string) ([]*fleet.MDMCommandResult, error) {
	query := `
SELECT
	nq.id AS host_uuid,
	nc.command_uuid,
	COALESCE(ncr.updated_at, nc.created_at) AS updated_at,
	COALESCE(ncr.status, 'Pending') AS status,
	request_type,
	nc.command AS payload,
	COALESCE(ncr.result, '') AS result,
	nc.name
FROM
	nano_enrollment_queue nq
	JOIN nano_commands nc ON nq.command_uuid = nc.command_uuid
	LEFT JOIN nano_command_results ncr ON nq.id = ncr.id
		AND nc.command_uuid = ncr.command_uuid
WHERE
	nq.active = 1
	AND nc.command_uuid = ?`

	args := []any{commandUUID}
	if hostUUID != "" {
		query += " AND nq.id = ?"
		args = append(args, hostUUID)
	}

	var results []*fleet.MDMCommandResult
	err := sqlx.SelectContext(
		ctx,
		ds.reader(ctx),
		&results,
		query,
		args...,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get command results")
	}
	return results, nil
}

func (ds *Datastore) MDMAppleUpsertHost(ctx context.Context, mdmHost *fleet.Host, personalType fleet.PersonalEnrollmentType,
	opts ...fleet.MDMAppleIngestOption,
) error {
	var cfg fleet.MDMAppleIngestConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	appCfg, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "mdm apple upsert host get app config")
	}
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return ingestMDMAppleDeviceFromCheckinDB(ctx, tx, mdmHost, ds.logger, appCfg, personalType, cfg.SerialAttested)
	})
}

func ingestMDMAppleDeviceFromCheckinDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	mdmHost *fleet.Host,
	logger *slog.Logger,
	appCfg *fleet.AppConfig,
	personalType fleet.PersonalEnrollmentType,
	serialAttested bool,
) error {
	if mdmHost.HardwareSerial == "" {
		return ctxerr.New(ctx, "ingest mdm apple host from checkin expected device serial number but got empty string")
	}
	if mdmHost.UUID == "" {
		return ctxerr.New(ctx, "ingest mdm apple host from checkin expected unique device id but got empty string")
	}

	accountDriven := personalType == fleet.PersonalEnrollmentTypeAccountDriven
	enrolledHostInfo, err := matchAppleMDMCheckinHost(ctx, tx, mdmHost.UUID, mdmHost.HardwareSerial, accountDriven)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return insertMDMAppleHostDB(ctx, tx, mdmHost, logger, appCfg, personalType)

	case err != nil:
		return ctxerr.Wrap(ctx, err, "get mdm apple host by serial number or udid")

	default:
		if err := rejectAppleMDMCheckinDB(ctx, tx, logger, mdmHost.UUID, mdmHost.HardwareSerial, accountDriven, serialAttested,
			enrolledHostInfo); err != nil {
			return err
		}
		takenFromAgent := agentClaimedAppleHost(enrolledHostInfo, mdmHost.UUID)
		if takenFromAgent {
			if err := takeAppleHostFromAgentDB(ctx, tx, logger, enrolledHostInfo, mdmHost.UUID, mdmHost.HardwareSerial); err != nil {
				return err
			}
			// The host's fleet is the agent's choice. Apple Business's is the one its device would otherwise be in.
			if enrolledHostInfo.AppleBusinessAssigned {
				if err := moveHostToAppleBusinessDefaultFleetDB(ctx, tx, enrolledHostInfo.ID, mdmHost.Platform); err != nil {
					return err
				}
			}
		}
		if err := updateMDMAppleHostDB(ctx, tx, enrolledHostInfo.ID, mdmHost, appCfg, personalType); err != nil {
			return err
		}
		// An Apple TV synced before tvOS was a platform was created as a macOS host, with its label.
		if takenFromAgent || (enrolledHostInfo.Platform != mdmHost.Platform && fleet.IsAppleTVPlatform(mdmHost.Platform)) {
			return upsertMDMAppleHostLabelMembershipDB(ctx, tx, logger, fleet.Host{ID: enrolledHostInfo.ID, Platform: mdmHost.Platform})
		}
		return nil
	}
}

// matchAppleMDMCheckinHost returns the host an Apple MDM check-in with the device's UUID (its enrollment ID when
// accountDriven) and serial lands on.
func matchAppleMDMCheckinHost(ctx context.Context, q sqlx.QueryerContext, uuid, serial string, accountDriven bool) (*enrolledHostInfo, error) {
	// An account-driven user enrollment's serial is its enrollment ID, chosen by the device, so it's never matched
	// against other hosts' serials.
	if accountDriven {
		serial = ""
	}
	// MDM is necessarily enabled if this gets called, always pass true for that parameter.
	return matchHostDuringEnrollment(ctx, q, mdmEnroll, true, "", uuid, serial, "", "")
}

// rejectAppleMDMCheckinDB returns a ConflictError when an Apple MDM check-in may not land on matched, the host it
// matched. The check-in wrapper runs it to answer the device, since errors from Fleet's check-in service never reach the
// device, and the check-in upsert runs it again in its transaction.
func rejectAppleMDMCheckinDB(ctx context.Context, q sqlx.QueryerContext, logger *slog.Logger, uuid, serial string,
	accountDriven, serialAttested bool, matched *enrolledHostInfo,
) error {
	if accountDriven {
		taken, err := accountDrivenEnrollmentIDTaken(ctx, q, uuid)
		if err != nil {
			return err
		}
		if taken {
			logger.InfoContext(ctx, "refusing MDM check-in: enrollment ID matches another host", "enrollment_id", uuid)
			return ctxerr.Wrap(ctx, errAccountDrivenEnrollmentIDTaken())
		}
	}

	if agentClaimedAppleHost(matched, uuid) {
		if err := refuseAppleHostTakeover(ctx, logger, matched, uuid, serial, serialAttested); err != nil {
			return err
		}
	}

	// A host matched by the self-reported serial gets its UUID rewritten by updateMDMAppleHostDB, so the serial
	// mustn't be enrolled under another UUID. Hosts can share a serial, and the match picks the lowest ID, so
	// every host with the serial is checked, not just the matched one.
	// hosts.uuid compares case-insensitively, like the match that found this host.
	if strings.EqualFold(matched.UUID, uuid) || serial == "" {
		return nil
	}
	enrolledUUID, err := enrolledUUIDForSerial(ctx, q, serial, uuid)
	if err != nil {
		return err
	}
	if enrolledUUID != "" {
		logger.InfoContext(ctx, "refusing MDM check-in: serial is enrolled under another UUID",
			"serial", serial, "claimed_uuid", uuid, "enrolled_uuid", enrolledUUID)
		return ctxerr.Wrap(ctx, errSerialEnrolledUnderAnotherUUID())
	}
	return nil
}

// agentClaimedAppleHost reports whether an Apple MDM device with uuid matched a host only an agent has enrolled as, under
// a UUID that isn't the device's. The host's identifiers are then the agent's own report, and not this device's. That
// covers a match by the device's serial, and by the device's UUID used as the agent's osquery identifier. A host matched
// by the identifier without a UUID of its own can't be told apart from the device's own osquery, so it isn't covered.
func agentClaimedAppleHost(matched *enrolledHostInfo, uuid string) bool {
	if matched.State() != hostEnrollmentStateAgentOnly || strings.EqualFold(matched.UUID, uuid) {
		return false
	}
	return matched.MatchedBy == hostMatchedByAppleSerial || matched.HasUUID
}

// refuseAppleHostTakeover returns a ConflictError when an Apple MDM device may not take matched, a host an agent enrolled
// as (agentClaimedAppleHost). Taking it rests on Apple vouching for the device's serial; without that, the device's claim
// is as unproven as the agent's. Matched by the agent's osquery identifier, the host must also have no serial or the
// device's: Apple doesn't vouch for every device's UDID (ACME binds the serial only), so a device could present another
// machine's identifier.
func refuseAppleHostTakeover(ctx context.Context, logger *slog.Logger, matched *enrolledHostInfo, uuid, serial string,
	serialAttested bool,
) error {
	if !serialAttested {
		logger.InfoContext(ctx, "refusing Apple MDM enrollment: host an agent enrolled as, and the device's serial isn't attested",
			"host_id", matched.ID, "serial", serial, "claimed_uuid", uuid, "agent_uuid", matched.UUID)
		return ctxerr.Wrap(ctx, errAppleHostClaimedByAgent())
	}
	if matched.MatchedBy == hostMatchedByOsqueryIdentifier && matched.HardwareSerial != "" &&
		!strings.EqualFold(matched.HardwareSerial, serial) {
		logger.InfoContext(ctx, "refusing Apple MDM enrollment: identifier of a host an agent enrolled as with another serial",
			"host_id", matched.ID, "serial", serial, "host_serial", matched.HardwareSerial, "claimed_uuid", uuid)
		return ctxerr.Wrap(ctx, errAppleIdentifierOfAnotherHost())
	}
	return nil
}

// takeAppleHostFromAgentDB gives an Apple MDM device the host an agent claimed with the device's serial
// (agentClaimedAppleHost). The agent loses its identifier and credentials, so it enrolls again as a host of its own
// instead of matching this one. The caller decides the host's fleet.
func takeAppleHostFromAgentDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, matched *enrolledHostInfo, uuid, serial string) error {
	if _, err := tx.ExecContext(ctx,
		// The device's UUID and serial too, so that an OTA enrollment's host creation, which finds hosts by serial, finds
		// this one instead of adding another.
		`UPDATE hosts SET osquery_host_id = ?, uuid = ?, hardware_serial = ?, orbit_node_key = NULL, node_key = NULL WHERE id = ?`,
		uuid, uuid, serial, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent identity of apple host")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_device_auth WHERE host_id = ?`, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent device token of apple host")
	}
	// The agent reported these, for its fleet's policies.
	if err := deleteAllPolicyMemberships(ctx, tx, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent policy results of apple host")
	}
	// What the agent reported about its own machine, which isn't this device. The built-in labels come back with the
	// device's platform once the host is updated.
	for _, table := range appleHostRefsTakenFromAgent {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE host_id = ?", table), matched.ID); err != nil {
			return ctxerr.Wrapf(ctx, err, "clear agent %s of apple host", table)
		}
	}
	// Through queries, since query_results is only indexed by query first: a delete by host_id alone scans every
	// host's results.
	if _, err := tx.ExecContext(ctx,
		`DELETE qr FROM queries q JOIN query_results qr ON qr.query_id = q.id AND qr.host_id = ?`, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear agent query_results of apple host")
	}
	// The agent's host identity certificate would otherwise make every enrollment over the host prove it holds that
	// certificate, which the device's own fleetd can't.
	if _, err := tx.ExecContext(ctx, `UPDATE host_identity_scep_certificates SET revoked = 1 WHERE host_id = ? AND revoked = 0`,
		matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "revoke agent host identity certificates of apple host")
	}
	never := common_mysql.GetDefaultNonZeroTime()
	if _, err := tx.ExecContext(ctx, `UPDATE hosts SET label_updated_at = ?, policy_updated_at = ?, detail_updated_at = ? WHERE id = ?`,
		never, never, never, matched.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "reset agent report times of apple host")
	}
	logger.WarnContext(ctx, "Apple MDM enrollment took a host an agent had enrolled as with the device's serial",
		"host_id", matched.ID, "serial", serial, "agent_uuid", matched.UUID, "device_uuid", uuid,
		"apple_business_assigned", matched.AppleBusinessAssigned)
	return nil
}

// appleHostRefsTakenFromAgent are the tables cleared when an Apple MDM device takes a host from an agent: what an MDM
// re-enrollment clears, and what it keeps because the re-enrolling device is the same machine.
var appleHostRefsTakenFromAgent = append(slices.Clone(appleHostRefsForMDMReset),
	"host_software",
	"host_software_installed_paths",
	"host_users",
	"host_orbit_info",
	"host_additional",
	"scheduled_query_stats",
	"host_disk_encryption_keys",
)

// moveHostToAppleBusinessDefaultFleetDB moves a host to the default fleet for its platform of the Apple Business token
// it's assigned through, or to no fleet when the token has none.
func moveHostToAppleBusinessDefaultFleetDB(ctx context.Context, tx sqlx.ExtContext, hostID uint, platform string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE hosts h SET h.team_id = (
			SELECT CASE ?
				WHEN 'ios' THEN abt.ios_default_team_id
				WHEN 'ipados' THEN abt.ipados_default_team_id
				WHEN 'tvos' THEN abt.tvos_default_team_id
				ELSE abt.macos_default_team_id
			END
			FROM host_dep_assignments hda JOIN abm_tokens abt ON abt.id = hda.abm_token_id
			WHERE hda.host_id = h.id AND hda.deleted_at IS NULL
		) WHERE h.id = ?`, platform, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "move host to apple business default fleet")
	}
	return nil
}

func (ds *Datastore) RejectAppleMDMCheckin(ctx context.Context, uuid, serial string, accountDriven, serialAttested bool) error {
	if uuid == "" {
		return nil
	}
	// The primary, like the check-in upsert this runs ahead of.
	q := ds.writer(ctx)
	matched, err := matchAppleMDMCheckinHost(ctx, q, uuid, serial, accountDriven)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return ctxerr.Wrap(ctx, err, "match host for apple mdm check-in")
	}
	return rejectAppleMDMCheckinDB(ctx, q, ds.logger, uuid, serial, accountDriven, serialAttested, matched)
}

func errAppleHostClaimedByAgent() error {
	return &fleet.ConflictError{
		Message: "This device's serial number belongs to another host. Delete that host, then try again.",
	}
}

func errAppleIdentifierOfAnotherHost() error {
	return &fleet.ConflictError{
		Message: "This device's identifier belongs to another host. Delete that host, then try again.",
	}
}

func errSerialEnrolledUnderAnotherUUID() error {
	return &fleet.ConflictError{
		Message: "This device's serial number belongs to a host that's already enrolled. Delete the host or turn off MDM, then try again.",
	}
}

func errAccountDrivenEnrollmentIDTaken() error {
	return &fleet.ConflictError{Message: "This enrollment ID belongs to another host."}
}

// accountDrivenEnrollmentIDTaken reports whether the device-chosen enrollment ID matches (by osquery_host_id, like
// matchHostDuringEnrollment) a host that isn't the enrollment's own earlier one, e.g. another device's hardware UUID.
// An account-driven enrollment's host always has its enrollment ID as both UUID and serial (see
// lifecycle.resetApple), which a real device's host never does.
func accountDrivenEnrollmentIDTaken(ctx context.Context, q sqlx.QueryerContext, enrollmentID string) (bool, error) {
	var taken bool
	if err := sqlx.GetContext(ctx, q, &taken, `
		SELECT EXISTS(SELECT 1 FROM hosts h WHERE h.osquery_host_id = ?
 			AND NOT (h.uuid = ? AND h.hardware_serial = ? AND EXISTS (
 				SELECT 1 FROM host_mdm hm WHERE hm.host_id = h.id AND hm.personal_enrollment_type = 'account_driven')))`,
		enrollmentID, enrollmentID, enrollmentID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "checking for another host with the enrollment ID")
	}
	return taken, nil
}

// enrolledUUIDForSerial returns the UUID of a host with the serial that's enrolled under a UUID other than uuid, or ""
// if there's none.
func enrolledUUIDForSerial(ctx context.Context, q sqlx.QueryerContext, serial, uuid string) (string, error) {
	var enrolledUUID string
	err := sqlx.GetContext(ctx, q, &enrolledUUID, `
		SELECT h.uuid FROM hosts h
		JOIN nano_enrollments ne ON ne.device_id = h.uuid AND ne.enabled = 1
		WHERE h.hardware_serial = ? AND h.uuid != ?
		LIMIT 1`, serial, uuid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "checking for an enrolled host with the same serial")
	}
	return enrolledUUID, nil
}

func mdmHostEnrollFields(mdmHost *fleet.Host) (refetchRequested bool, lastEnrolledAt time.Time) {
	supportsOsquery := mdmHost.SupportsOsquery()
	lastEnrolledAt, err := time.Parse("2006-01-02 15:04:05", server.NeverTimestamp)
	if err != nil {
		panic(err)
	}
	if !supportsOsquery {
		// Given the device does not have osquery, we set the last_enrolled_at as the MDM enroll time.
		lastEnrolledAt = time.Now()
	}
	// iOS/iPadOS/tvOS have no osquery, so their inventory only comes from MDM
	// refetch commands. Flag freshly-enrolled iPhones/iPads/Apple TVs so the
	// iphone_ipad_refetcher cron picks them up on its next tick instead of
	// waiting for the 1-hour staleness window — without this the host page
	// shows no installable software until the user manually clicks Refetch.
	refetchRequested = supportsOsquery || fleet.IsAppleMDMOnlyPlatform(mdmHost.Platform)
	return refetchRequested, lastEnrolledAt
}

func updateMDMAppleHostDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	hostID uint,
	mdmHost *fleet.Host,
	appCfg *fleet.AppConfig,
	personalType fleet.PersonalEnrollmentType,
) error {
	refetchRequested, lastEnrolledAt := mdmHostEnrollFields(mdmHost)

	// A host transitioning from company-owned to personal (BYOD) must not
	// keep vitals collected under the prior, non-personal enrollment. Both
	// reads below must happen before the UPDATE further down, which can
	// change hosts.uuid (matchHostDuringEnrollment may match an existing
	// host by hardware serial even when the incoming UUID differs) -- the
	// stale vitals are keyed by the host's *previous* UUID, not the new one.
	transitioningToPersonal := false
	var previousUUID string
	if personalType.IsPersonal() {
		var previouslyPersonal bool
		err := sqlx.GetContext(ctx, tx, &previouslyPersonal, `SELECT is_personal_enrollment FROM host_mdm WHERE host_id = ?`, hostID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ctxerr.Wrap(ctx, err, "get host mdm enrollment type")
		}
		transitioningToPersonal = err == nil && !previouslyPersonal
		if transitioningToPersonal {
			if err := sqlx.GetContext(ctx, tx, &previousUUID, `SELECT uuid FROM hosts WHERE id = ?`, hostID); err != nil {
				return ctxerr.Wrap(ctx, err, "load host uuid before update")
			}
		}
	}

	args := []interface{}{
		mdmHost.HardwareSerial,
		mdmHost.UUID,
		mdmHost.HardwareModel,
		mdmHost.Platform,
		refetchRequested,
		// Set osquery_host_id to the device UUID only if it is not already set.
		mdmHost.UUID,
		hostID,
	}

	// Only update last_enrolled_at if this is an iOS/iPadOS/tvOS device.
	// macOS should not update last_enrolled_at as it is set when osquery enrolls.
	lastEnrolledAtColumn := ""
	if fleet.IsAppleMDMOnlyPlatform(mdmHost.Platform) {
		lastEnrolledAtColumn = "last_enrolled_at = ?,"
		args = append([]interface{}{lastEnrolledAt}, args...)
	}

	updateStmt := fmt.Sprintf(`
		UPDATE hosts SET
			%s
			hardware_serial = ?,
			uuid = ?,
			hardware_model = ?,
			platform =  ?,
			refetch_requested = ?,
			osquery_host_id = COALESCE(NULLIF(osquery_host_id, ''), ?)
		WHERE id = ?`, lastEnrolledAtColumn)

	if _, err := tx.ExecContext(ctx, updateStmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "update mdm apple host")
	}

	mdmHost.ID = hostID

	// load the enrolled team id for that host, will be needed later in the
	// HostActionReset lifecycle
	if err := sqlx.GetContext(ctx, tx, &mdmHost.TeamID, `SELECT team_id FROM hosts WHERE id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "load host team id")
	}

	// clear any host_mdm_actions following re-enrollment here
	if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_actions WHERE host_id = ?`, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "error clearing mdm apple host_mdm_actions")
	}

	if transitioningToPersonal {
		if err := deleteHostMDMAppleDeviceVitalsDB(ctx, tx, previousUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "clear stale device vitals on enrollment type change")
		}
	}

	if err := upsertMDMAppleHostMDMInfoDB(ctx, tx, appCfg, appleMDMInfoFromCheckin, personalType, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
	}

	return nil
}

func insertMDMAppleHostDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	mdmHost *fleet.Host,
	logger *slog.Logger,
	appCfg *fleet.AppConfig,
	personalType fleet.PersonalEnrollmentType,
) error {
	refetchRequested, lastEnrolledAt := mdmHostEnrollFields(mdmHost)

	var args []any
	extraColumns := ""
	if mdmHost.TeamID != nil {
		extraColumns += "team_id,"
		args = append(args, *mdmHost.TeamID)
	}

	args = append(args, mdmHost.HardwareSerial,
		mdmHost.UUID,
		mdmHost.HardwareModel,
		mdmHost.Platform,
		lastEnrolledAt,
		server.NeverTimestamp,
		mdmHost.UUID,
		refetchRequested)

	var placeholders []string
	for range args {
		placeholders = append(placeholders, "?")
	}

	insertStmt := fmt.Sprintf(`
		INSERT INTO hosts (
			%s
			hardware_serial,
			uuid,
			hardware_model,
			platform,
			last_enrolled_at,
			detail_updated_at,
			osquery_host_id,
			refetch_requested
		) VALUES (%s)`, extraColumns, strings.Join(placeholders, ","))

	res, err := tx.ExecContext(
		ctx,
		insertStmt,
		args...,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "insert mdm apple host")
	}

	id, err := res.LastInsertId()
	if err != nil {
		return ctxerr.Wrap(ctx, err, "last insert id mdm apple host")
	}
	if id < 1 {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host unexpected last insert id")
	}

	mdmHost.ID = uint(id)

	// Preserve any pre-existing display name (e.g. set by a prior fleetd
	// enrollment) so that the mdm_enrolled activity uses the most accurate
	// name and matches the fleet_enrolled activity for the same host.
	if err := insertHostDisplayNamesIfAbsent(ctx, tx, *mdmHost); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host insert display names")
	}

	if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, logger, *mdmHost); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert label membership")
	}

	if err := upsertMDMAppleHostMDMInfoDB(ctx, tx, appCfg, appleMDMInfoFromCheckin, personalType, mdmHost.ID); err != nil {
		return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
	}
	return nil
}

// hostToCreateFromMDM defines a common set of parameters required to create
// host records without a pre-existing osquery enrollment from MDM flows like
// ADE ingestion or OTA enrollments
type hostToCreateFromMDM struct {
	// HardwareSerial should match the value for hosts.hardware_serial
	HardwareSerial string
	// HardwareModel should match the value for hosts.hardware_model
	HardwareModel string
	// PlatformHint is used to determine hosts.platform, if it:
	//
	// - contains "iphone" the platform is "ios"
	// - contains "ipod" the platform is "ios"
	// - contains "ipad" the platform is "ipados"
	// - contains "appletv" the platform is "tvos"
	// - otherwise the platform is "darwin"
	PlatformHint string
	// Optional UUID to be set before authenticate mdm
	UUID *string
}

// appleMDMDefaultTeamIDs are the resolved per-platform default team ids from an
// Apple Business token, used to pick each new host's team as it is created.
type appleMDMDefaultTeamIDs struct {
	macOS  *uint
	iOS    *uint
	iPadOS *uint
	tvOS   *uint
}

func createHostFromMDMDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	logger *slog.Logger,
	devices []hostToCreateFromMDM,
	source appleMDMInfoSource,
	personalType fleet.PersonalEnrollmentType,
	teamIDs appleMDMDefaultTeamIDs,
) (int64, []fleet.Host, error) {
	// NOTE: order of arguments for teams is important, see the CASE in the statement.
	args := []any{teamIDs.iOS, teamIDs.iPadOS, teamIDs.tvOS, teamIDs.macOS}
	us, unionArgs := unionSelectDevices(devices)
	args = append(args, unionArgs...)

	stmt := fmt.Sprintf(
		`
		INSERT INTO hosts (
			hardware_serial,
			hardware_model,
			platform,
			last_enrolled_at,
			detail_updated_at,
			osquery_host_id,
			refetch_requested,
			team_id
		) (
			SELECT
				us.hardware_serial,
				COALESCE(GROUP_CONCAT(DISTINCT us.hardware_model), ''),
				us.platform,
				'`+server.NeverTimestamp+`' AS last_enrolled_at,
				'`+server.NeverTimestamp+`' AS detail_updated_at,
				NULL AS osquery_host_id,
				IF(us.platform IN ('ios', 'ipados', 'tvos'), 0, 1) AS refetch_requested,
				CASE
					WHEN us.platform = 'ios' THEN ?
					WHEN us.platform = 'ipados' THEN ?
					WHEN us.platform = 'tvos' THEN ?
					ELSE ?
				END AS team_id
			FROM (%s) us
			LEFT JOIN hosts h ON us.hardware_serial = h.hardware_serial
		WHERE
			h.id IS NULL
		GROUP BY
			us.hardware_serial, us.platform)`,
		us,
	)

	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "inserting new host in MDM ingestion")
	}

	n, _ := res.RowsAffected()
	// get new host ids
	args = []any{}
	parts := []string{}
	for _, d := range devices {
		args = append(args, d.HardwareSerial)
		parts = append(parts, "?")
	}

	var whenCases []string
	var whenArgs []interface{}
	updateUUIDHosts := map[string]string{}
	for _, d := range devices {
		if d.UUID != nil {
			whenCases = append(whenCases, "WHEN hardware_serial = ? THEN ?")
			whenArgs = append(whenArgs, d.HardwareSerial, d.UUID)
			updateUUIDHosts[d.HardwareSerial] = *d.UUID
		}
	}

	for serial := range updateUUIDHosts {
		whenArgs = append(whenArgs, serial)
	}

	if len(updateUUIDHosts) > 0 {
		stmt = fmt.Sprintf(`
	UPDATE hosts
	SET uuid = CASE %s ELSE uuid END
	WHERE hardware_serial IN (%s)
		`, strings.Join(whenCases, " "), strings.TrimSuffix(strings.Repeat("?,", len(updateUUIDHosts)), ","))
		_, err = tx.ExecContext(ctx, stmt, whenArgs...)
		if err != nil {
			return 0, nil, ctxerr.Wrap(ctx, err, "setting uuid for hosts")
		}
	}

	var hostsWithEnrolled []struct {
		fleet.Host
		Enrolled *bool `db:"enrolled"`
	}
	err = sqlx.SelectContext(ctx, tx, &hostsWithEnrolled, fmt.Sprintf(`
			SELECT
				h.id,
				h.platform,
				h.hardware_model,
				h.hardware_serial,
				h.hostname,
				COALESCE(hmdm.enrolled, 0) as enrolled,
				h.uuid
			FROM hosts h
			LEFT JOIN host_mdm hmdm ON hmdm.host_id = h.id
			WHERE h.hardware_serial IN(%s)`,
		strings.Join(parts, ",")),
		args...)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host get host ids")
	}

	var hosts []fleet.Host
	var unmanagedHostIDs []uint
	for _, h := range hostsWithEnrolled {
		hosts = append(hosts, h.Host)
		if h.Enrolled == nil || !*h.Enrolled {
			unmanagedHostIDs = append(unmanagedHostIDs, h.ID)
		}
	}

	// Preserve any pre-existing display name (e.g. set by a prior fleetd
	// enrollment) so that the mdm_enrolled activity uses the most accurate
	// name and matches the fleet_enrolled activity for the same host.
	if err := insertHostDisplayNamesIfAbsent(ctx, tx, hosts...); err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host insert display names")
	}

	if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, logger, hosts...); err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert label membership")
	}

	appCfg, err := appConfigDB(ctx, tx)
	if err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host get app config")
	}

	// only upsert MDM info for hosts that are unmanaged. This
	// prevents us from overriding valuable info with potentially
	// incorrect data. For example: if a host is enrolled in a
	// third-party MDM, but gets assigned in ABM to Fleet (during
	// migration) we'll get an 'added' event. In that case, we
	// expect that MDM info will be updated in due time as we ingest
	// future osquery data from the host
	if err := upsertMDMAppleHostMDMInfoDB(
		ctx,
		tx,
		appCfg,
		source,
		personalType,
		unmanagedHostIDs...,
	); err != nil {
		return 0, nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
	}

	return n, hosts, nil
}

func (ds *Datastore) IngestMDMAppleDeviceFromOTAEnrollment(
	ctx context.Context,
	teamID *uint,
	idpUUID string,
	deviceInfo fleet.MDMAppleMachineInfo,
	personalType fleet.PersonalEnrollmentType,
	opts ...fleet.MDMAppleIngestOption,
) (string, error) {
	var cfg fleet.MDMAppleIngestConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		previousAcctUUID = ""

		// createHostFromMDMDB rewrites the UUID of the host matching the serial, so don't let a device take over
		// a host that's still enrolled under another UUID.
		enrolledUUID, err := enrolledUUIDForSerial(ctx, tx, deviceInfo.Serial, deviceInfo.UDID)
		if err != nil {
			return err
		}
		if enrolledUUID != "" {
			ds.logger.InfoContext(ctx, "refusing OTA enrollment: serial is enrolled under another UUID",
				"serial", deviceInfo.Serial, "claimed_uuid", deviceInfo.UDID, "enrolled_uuid", enrolledUUID)
			return ctxerr.Wrap(ctx, errSerialEnrolledUnderAnotherUUID())
		}

		// createHostFromMDMDB rewrites the UUID of a host an agent claimed with the device's serial, so take it from the
		// agent first, as a check-in does. The device's fleet is the one the enroll secret names.
		matched, err := matchAppleMDMCheckinHost(ctx, tx, deviceInfo.UDID, deviceInfo.Serial,
			personalType == fleet.PersonalEnrollmentTypeAccountDriven)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return ctxerr.Wrap(ctx, err, "match host for OTA enrollment")
		case agentClaimedAppleHost(matched, deviceInfo.UDID):
			if err := refuseAppleHostTakeover(ctx, ds.logger, matched, deviceInfo.UDID, deviceInfo.Serial, cfg.SerialAttested); err != nil {
				return err
			}
			if err := takeAppleHostFromAgentDB(ctx, tx, ds.logger, matched, deviceInfo.UDID, deviceInfo.Serial); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE hosts SET team_id = ? WHERE id = ?`, teamID, matched.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "move host to the OTA enroll secret's fleet")
			}
		}

		toInsert := []hostToCreateFromMDM{
			{
				HardwareSerial: deviceInfo.Serial,
				PlatformHint:   deviceInfo.Product,
				HardwareModel:  deviceInfo.Product,
				UUID:           &deviceInfo.UDID,
			},
		}
		_, hosts, err := createHostFromMDMDB(ctx, tx, ds.logger, toInsert, appleMDMInfoFromOTAEnrollment, personalType,
			// OTA enrollment gets its fleet from the enroll secret, so every platform resolves to the same one.
			appleMDMDefaultTeamIDs{macOS: teamID, iOS: teamID, iPadOS: teamID, tvOS: teamID})
		if idpUUID != "" && len(hosts) > 0 {
			host := hosts[0]
			ds.logger.InfoContext(ctx, fmt.Sprintf("associating host %s with idp account %s", host.UUID, idpUUID))
			previousAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, host.UUID, idpUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "associating host with idp account")
			}

			// Associate the host with the matching SCIM user so IdP attributes populate.
			// Skip if a mapping already exists.
			var existingScimUserID uint
			existsErr := sqlx.GetContext(ctx, tx, &existingScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
			switch {
			case existsErr == nil:
				// already mapped — nothing to do
			case !errors.Is(existsErr, sql.ErrNoRows):
				ds.logger.ErrorContext(ctx, "failed to check existing host_scim_user mapping",
					"host_uuid", host.UUID, "host_id", host.ID, "error", existsErr)
			default:
				var idpAccount fleet.MDMIdPAccount
				if getErr := sqlx.GetContext(ctx, tx, &idpAccount,
					`SELECT uuid, username, fullname, email FROM mdm_idp_accounts WHERE uuid = ?`, idpUUID); getErr != nil {
					ds.logger.ErrorContext(ctx, "failed to load mdm idp account for scim association",
						"host_uuid", host.UUID, "idp_uuid", idpUUID, "error", getErr)
				} else if scimErr := maybeAssociateHostMDMIdPWithScimUser(ctx, tx, ds.logger, host.ID, &idpAccount); scimErr != nil {
					ds.logger.ErrorContext(ctx, "failed to associate scim user with migrated host",
						"host_uuid", host.UUID, "host_id", host.ID, "idp_uuid", idpUUID, "error", scimErr)
				}
			}
		} else if idpUUID == "" && len(hosts) > 0 {
			ds.logger.InfoContext(ctx, "clearing previous mdm idp account association", "host_uuid", hosts[0].UUID)
			linkedAcctUUID, clearErr := getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, hosts[0].UUID)
			if clearErr == nil {
				if _, clearErr = tx.ExecContext(ctx, "DELETE FROM host_mdm_idp_accounts WHERE host_uuid = ?", hosts[0].UUID); clearErr == nil {
					previousAcctUUID = linkedAcctUUID
				}
			}
			if clearErr != nil {
				// We intentionally do not error out here, to avoid breaking the other queries if we fail to remove this, as this is non-critical to remove.
				ds.logger.ErrorContext(ctx, "failed to clear mdm idp account association", "host_uuid", hosts[0].UUID, "error", clearErr)
			}
		}

		return ctxerr.Wrap(ctx, err, "creating host from OTA enrollment")
	})
	if err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

func (ds *Datastore) IngestMDMAppleDevicesFromDEPSync(
	ctx context.Context,
	devices []godep.Device,
	abmTokenID uint,
	defaultTeams fleet.ABDefaultTeams,
) (createdCount int64, err error) {
	if len(devices) < 1 {
		ds.logger.DebugContext(ctx, "ingesting devices from DEP received < 1 device, skipping", "len(devices)", len(devices))
		return 0, nil
	}
	migrationDeadlinesBySerial := make(map[string]time.Time, len(devices))
	for _, device := range devices {
		if device.MDMMigrationDeadline != nil {
			migrationDeadlinesBySerial[device.SerialNumber] = *device.MDMMigrationDeadline
		}
	}

	// A default team configured on the token may have been deleted since; in that
	// case we still ingest the device, it just lands in "Unassigned".
	resolveTeamID := func(team *fleet.Team) (*uint, error) {
		if team == nil {
			return nil, nil
		}

		exists, err := ds.TeamExists(ctx, team.ID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "ingest mdm apple host get team by name")
		}
		if exists {
			return &team.ID, nil
		}

		// If the team doesn't exist, we still ingest the device, but it won't
		// belong to any team.
		ds.logger.DebugContext(ctx, "ingesting devices from ABM: unable to find default fleet assigned in config, the devices won't be assigned to a fleet", "fleet_id", team)
		return nil, nil
	}

	var teamIDs appleMDMDefaultTeamIDs
	for _, resolve := range []struct {
		team *fleet.Team
		dest **uint
	}{
		{defaultTeams.MacOS, &teamIDs.macOS},
		{defaultTeams.IOS, &teamIDs.iOS},
		{defaultTeams.IPadOS, &teamIDs.iPadOS},
		{defaultTeams.TvOS, &teamIDs.tvOS},
	} {
		id, err := resolveTeamID(resolve.team)
		if err != nil {
			return 0, err
		}
		*resolve.dest = id
	}

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		htc := make([]hostToCreateFromMDM, len(devices))
		for i, d := range devices {
			htc[i] = hostToCreateFromMDM{
				HardwareSerial: d.SerialNumber,
				HardwareModel:  d.Model,
				PlatformHint:   d.DeviceFamily,
			}
		}

		n, hosts, err := createHostFromMDMDB(
			ctx,
			tx,
			ds.logger,
			htc,
			appleMDMInfoFromDEPSync,
			fleet.PersonalEnrollmentTypeNone,
			teamIDs,
		)
		if err != nil {
			return err
		}
		createdCount = n

		migrationDeadlinesByHostID := make(map[uint]time.Time, len(devices))
		for _, host := range hosts {
			if migrationDeadline, ok := migrationDeadlinesBySerial[host.HardwareSerial]; ok {
				migrationDeadlinesByHostID[host.ID] = migrationDeadline
			}
		}

		if err := upsertHostDEPAssignmentsDB(ctx, tx, hosts, abmTokenID, migrationDeadlinesByHostID); err != nil {
			return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert DEP assignments")
		}

		return nil
	})

	return createdCount, err
}

func (ds *Datastore) UpsertMDMAppleHostDEPAssignments(ctx context.Context, hosts []fleet.Host, abmTokenID uint, mdmMigrationDeadlinesByHostID map[uint]time.Time) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		if err := upsertHostDEPAssignmentsDB(ctx, tx, hosts, abmTokenID, mdmMigrationDeadlinesByHostID); err != nil {
			return ctxerr.Wrap(ctx, err, "upsert host DEP assignments")
		}

		return nil
	})
}

func upsertHostDEPAssignmentsDB(ctx context.Context, tx sqlx.ExtContext, hosts []fleet.Host, abmTokenID uint, migrationDeadlinesByHostID map[uint]time.Time) error {
	if len(hosts) == 0 {
		return nil
	}

	stmt := `
		INSERT INTO host_dep_assignments (host_id, abm_token_id, mdm_migration_deadline, hardware_serial)
		VALUES %s
		ON DUPLICATE KEY UPDATE
			added_at = CURRENT_TIMESTAMP,
			deleted_at = NULL,
			abm_token_id = VALUES(abm_token_id),
			mdm_migration_deadline = VALUES(mdm_migration_deadline),
			hardware_serial = VALUES(hardware_serial)`

	hostIDs := []uint{}
	args := []any{}
	values := []string{}
	for _, host := range hosts {
		var deadline *time.Time
		if d, ok := migrationDeadlinesByHostID[host.ID]; ok {
			deadline = &d
		}
		args = append(args, host.ID, abmTokenID, deadline, host.HardwareSerial)
		values = append(values, "(?, ?, ?, ?)")

		hostIDs = append(hostIDs, host.ID)
	}

	_, err := tx.ExecContext(ctx, fmt.Sprintf(stmt, strings.Join(values, ",")), args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments")
	}

	// Cover a case where an ADE enrolled host enrolls before the DEP sync comes in and fix previous installed_from_dep=0 if set.
	stmt, args, err = sqlx.In(`UPDATE host_mdm hm
JOIN mobile_device_management_solutions mdms ON mdms.id = hm.mdm_id
SET hm.installed_from_dep = 1
WHERE hm.host_id IN (?)
  AND hm.enrolled = 1
  AND hm.is_personal_enrollment = 0
  AND mdms.name = 'Fleet'`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments update installed_from_dep")
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments update installed_from_dep")
	}

	// null any renewal_excluded_at for the given hosts
	stmt, args, err = sqlx.In(`UPDATE nano_cert_auth_associations ncaa
		JOIN hosts h ON h.uuid = ncaa.id
		SET ncaa.renewal_excluded_at = NULL
		WHERE h.id IN (?)`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments null renewal_excluded_at")
	}
	_, err = tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host dep assignments null renewal_excluded_at")
	}

	return nil
}

func upsertHostDisplayNames(ctx context.Context, tx sqlx.ExtContext, hosts ...fleet.Host) error {
	var args []interface{}
	var parts []string
	for _, h := range hosts {
		args = append(args, h.ID, h.DisplayName())
		parts = append(parts, "(?, ?)")
	}

	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
			INSERT INTO host_display_names (host_id, display_name) VALUES %s
			ON DUPLICATE KEY UPDATE display_name = VALUES(display_name)`, strings.Join(parts, ",")),
		args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert host display names")
	}

	return nil
}

// insertHostDisplayNamesIfAbsent inserts host_display_names rows for the given
// hosts but does NOT overwrite an existing row. This is used by MDM enrollment
// paths so that a display name previously set by a fleetd enrollment (which is
// considered the most accurate source) is preserved when the host later
// enrolls into MDM.
func insertHostDisplayNamesIfAbsent(ctx context.Context, tx sqlx.ExtContext, hosts ...fleet.Host) error {
	if len(hosts) == 0 {
		return nil
	}
	// Insert a row even when DisplayName() is empty so that downstream
	// callers (e.g. GetHostMDMCheckinInfo) can scan display_name as a
	// non-nullable string from a LEFT JOIN on host_display_names.
	var args []any
	var parts []string
	for _, h := range hosts {
		args = append(args, h.ID, h.DisplayName())
		parts = append(parts, "(?, ?)")
	}

	_, err := tx.ExecContext(ctx, fmt.Sprintf(
		`INSERT IGNORE INTO host_display_names (host_id, display_name) VALUES %s`,
		strings.Join(parts, ","),
	),
		args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "insert host display names if absent")
	}

	return nil
}

type appleMDMInfoSource int

const (
	appleMDMInfoFromDEPSync       appleMDMInfoSource = iota // enrolled=0, from_dep=1, narrow ON DUPLICATE
	appleMDMInfoFromOTAEnrollment                           // enrolled=1, from_dep=0, narrow ON DUPLICATE
	appleMDMInfoFromCheckin                                 // enrolled=1, from_dep=derived, wide ON DUPLICATE
)

func upsertMDMAppleHostMDMInfoDB(ctx context.Context, tx sqlx.ExtContext, appCfg *fleet.AppConfig, source appleMDMInfoSource, personalType fleet.PersonalEnrollmentType, hostIDs ...uint) error {
	if len(hostIDs) == 0 {
		return nil
	}

	serverURL, err := apple_mdm.ResolveAppleMDMURL(appCfg.MDMUrl())
	if err != nil {
		return ctxerr.Wrap(ctx, err, "resolve Fleet MDM URL")
	}

	// if the device is coming from the DEP sync, we don't consider it
	// enrolled yet.
	enrolled := source != appleMDMInfoFromDEPSync

	mdmID, err := getOrInsertMDMSolutionDB(ctx, tx, serverURL, fleet.WellKnownMDMFleet)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get or insert mdm solution")
	}

	depAssignedSet := map[uint]struct{}{}
	if source == appleMDMInfoFromCheckin && !personalType.IsPersonal() {
		stmt, args, err := sqlx.In(`
		SELECT host_id FROM host_dep_assignments
		WHERE host_id IN (?) AND deleted_at IS NULL`, hostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "query dep assigned hosts")
		}
		var depAssigned []uint
		if err := sqlx.SelectContext(ctx, tx, &depAssigned, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "query dep assigned hosts")
		}

		for _, id := range depAssigned {
			depAssignedSet[id] = struct{}{}
		}
	}

	args := []interface{}{}
	parts := []string{}
	for _, id := range hostIDs {
		var isDepAssigned bool
		switch source {
		case appleMDMInfoFromCheckin:
			_, isDepAssigned = depAssignedSet[id]
		case appleMDMInfoFromDEPSync:
			isDepAssigned = true
		default:
			isDepAssigned = false
		}
		args = append(args, enrolled, serverURL, isDepAssigned, mdmID, false, id, personalType.IsPersonal(), personalType)
		parts = append(parts, "(?, ?, ?, ?, ?, ?, ?, ?)")
	}

	stmt := fmt.Sprintf(`
		INSERT INTO host_mdm (enrolled, server_url, installed_from_dep, mdm_id, is_server, host_id, is_personal_enrollment, personal_enrollment_type) VALUES %s
		ON DUPLICATE KEY UPDATE enrolled = VALUES(enrolled), is_personal_enrollment = VALUES(is_personal_enrollment),
			personal_enrollment_type = VALUES(personal_enrollment_type)`, strings.Join(parts, ","))

	if source == appleMDMInfoFromCheckin {
		stmt += `, installed_from_dep = VALUES(installed_from_dep)`
	}

	_, err = tx.ExecContext(ctx, stmt, args...)

	return ctxerr.Wrap(ctx, err, "upsert host mdm info")
}

func upsertMDMAppleHostLabelMembershipDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, hosts ...fleet.Host) error {
	// Builtin label memberships are usually inserted when the first distributed
	// query results are received; however, we want to insert pending MDM hosts
	// now because it may still be some time before osquery is running on these
	// devices. Because these are Apple devices, we're adding them to the "All
	// Hosts" and one of "macOS", "iOS", "iPadOS", "tvOS" labels.
	platformLabelNames := map[string]string{
		"ios":    fleet.BuiltinLabelIOS,
		"ipados": fleet.BuiltinLabelIPadOS,
		"tvos":   fleet.BuiltinLabelTvOS,
		// at this point, any other platform is assumed to be "darwin"
		"darwin": fleet.BuiltinLabelNameMacOS,
	}
	wantedLabelNames := append(slices.Collect(maps.Values(platformLabelNames)), fleet.BuiltinLabelNameAllHosts)
	slices.Sort(wantedLabelNames) // keep the generated statement stable across calls

	labels := []struct {
		ID   uint   `db:"id"`
		Name string `db:"name"`
	}{}
	stmt, selectArgs, err := sqlx.In(`SELECT id, name FROM labels WHERE label_type = 1 AND name IN (?)`, wantedLabelNames)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build builtin labels query")
	}
	err = sqlx.SelectContext(ctx, tx, &labels, stmt, selectArgs...)
	switch {
	case err != nil:
		return ctxerr.Wrap(ctx, err, "get builtin labels")
	case len(labels) != len(wantedLabelNames):
		// Builtin labels can get deleted so it is important that we check that
		// they still exist before we continue.
		logger.ErrorContext(ctx, fmt.Sprintf("expected %d builtin labels but got %d", len(wantedLabelNames), len(labels)))
		return nil
	default:
		// continue
	}

	// We cannot assume IDs on labels, thus we look by name.
	labelIDsByName := make(map[string]uint, len(labels))
	for _, label := range labels {
		labelIDsByName[label.Name] = label.ID
	}
	allHostsLabelID := labelIDsByName[fleet.BuiltinLabelNameAllHosts]

	parts := []string{}
	args := []interface{}{}
	for _, h := range hosts {
		labelName, ok := platformLabelNames[h.Platform]
		if !ok {
			labelName = fleet.BuiltinLabelNameMacOS
		}
		parts = append(parts, "(?,?),(?,?)")
		args = append(args, h.ID, allHostsLabelID, h.ID, labelIDsByName[labelName])
	}
	_, err = tx.ExecContext(ctx, fmt.Sprintf(`
			INSERT INTO label_membership (host_id, label_id) VALUES %s
			ON DUPLICATE KEY UPDATE host_id = host_id`, strings.Join(parts, ",")), args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert label membership")
	}

	var tvOSHostIDs []uint
	for _, h := range hosts {
		if h.Platform == "tvos" {
			tvOSHostIDs = append(tvOSHostIDs, h.ID)
		}
	}
	if len(tvOSHostIDs) > 0 {
		stmt, args, err := sqlx.In(`DELETE FROM label_membership WHERE label_id = ? AND host_id IN (?)`,
			labelIDsByName[fleet.BuiltinLabelNameMacOS], tvOSHostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build stale macOS label membership query")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete stale macOS label membership")
		}
	}

	return nil
}

// deleteMDMOSCustomSettingsForHost deletes configuration profiles and
// declarations for a host based on its platform.
func (ds *Datastore) deleteMDMOSCustomSettingsForHost(ctx context.Context, tx sqlx.ExtContext, uuid, platform string) error {
	appleTables := []string{
		"host_mdm_apple_profiles", "host_mdm_apple_declarations",
		"host_mdm_apple_profiles_status", "host_mdm_apple_declarations_status",
	}
	tableMap := map[string][]string{
		"darwin":  appleTables,
		"ios":     appleTables,
		"ipados":  appleTables,
		"tvos":    appleTables,
		"windows": {"host_mdm_windows_profiles"},
		"android": {"host_mdm_android_profiles"},
	}

	tables, ok := tableMap[platform]
	if !ok {
		return ctxerr.Errorf(ctx, "unsupported platform %s", platform)
	}

	for _, table := range tables {
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`
                    DELETE FROM %s
                    WHERE host_uuid = ?`, table), uuid)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "removing all %s from host %s", table, uuid)
		}
	}

	// The host's Windows profile rows are gone, so drop its now-orphaned per-host profile status rollup.
	if platform == "windows" {
		if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{uuid}, false); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing windows profiles status rollup for host")
		}
	}

	return nil
}

func (ds *Datastore) MDMTurnOff(ctx context.Context, uuid string) (users []*fleet.User, activities []fleet.ActivityDetails, err error) {
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var host fleet.Host
		err := sqlx.GetContext(
			ctx, tx, &host,
			`SELECT id, platform FROM hosts WHERE uuid = ? LIMIT 1`, uuid,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "getting host info from UUID")
		}

		if !fleet.ClassicMDMSupported(host.Platform) {
			return ctxerr.Errorf(ctx, "unsupported host platform: %q", host.Platform)
		}

		// NOTE: set installed_from_dep = 0 so DEP host will not be
		// counted as pending after it unenrolls.
		_, err = tx.ExecContext(ctx, `
			UPDATE host_mdm
			SET
			  enrolled = 0,
			  installed_from_dep = 0,
			  server_url = '',
			  mdm_id = NULL
			WHERE
			  host_id = ?`, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clearing host_mdm for host")
		}

		// Since the host is unenrolled, delete all profiles assigned to the
		// host manually, the device won't Acknowledge any more requests (eg:
		// to delete profiles) and profiles are automatically removed on
		// unenrollment.
		if err := ds.deleteMDMOSCustomSettingsForHost(ctx, tx, uuid, host.Platform); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting profiles for host")
		}

		if err := deleteHostOneTimeEnrollSecrets(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting one-time enroll secrets for host")
		}

		// Only mobile hosts can register with Google conditional access.
		if fleet.IsMobilePlatform(host.Platform) {
			if err := queueGoogleConditionalAccessUnmarkDB(ctx, tx, []string{uuid}); err != nil {
				return err
			}
		}

		// clear up the MDM-dependent upcoming activities as it won't be able
		// to process them anymore
		if err := ds.ClearMDMUpcomingActivitiesDB(ctx, tx, uuid); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting mdm-related upcoming activities for host")
		}

		// Apple wipes the device-side recovery lock when the MDM profile is removed.
		// Soft-delete the stored password so the recovery-lock cron re-enqueues a fresh
		// SetRecoveryLock if/when this host re-enrolls. Unlike disk encryption keys
		// (intentionally kept across unenroll), a stored recovery lock has no
		// post-unenroll utility. No-op for non-darwin hosts since the table only
		// contains darwin/Apple-silicon rows.
		if err := softDeleteHostRecoveryLockPassword(ctx, tx, uuid); err != nil {
			return err
		}

		// Clear MDM-delivered certs dropped on unenroll. All platforms:
		// iOS/iPadOS lose their refetch channel too.
		if err := softDeleteMDMHostCertsDB(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing mdm host certificates for host")
		}

		// we may need to create corresponding "past" activities for "canceled" VPP
		// app installs, so we return those to the MDM lifecycle to handle.
		usersVPP, activitiesVPP, err := ds.markAllPendingVPPInstallsAsFailedForHost(ctx, tx, host.ID, host.Platform, softwareTypeVPP)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "marking pending vpp installs as failed for host")
		}
		usersInHouse, activitiesInHouse, err := ds.markAllPendingVPPInstallsAsFailedForHost(ctx, tx, host.ID, host.Platform, softwareTypeInHouseApp)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "marking pending in house app installs as failed for host")
		}
		users = slices.Concat(users, usersVPP, usersInHouse)
		activities = slices.Concat(activities, activitiesVPP, activitiesInHouse)

		// NOTE: intentionally keeping disk encryption keys and bootstrap
		// package information.

		// iPhones, iPads and Apple TVs have no osquery thus we don't need to refetch.
		if fleet.IsAppleMDMOnlyPlatform(host.Platform) {
			return nil
		}

		// request a refetch to update any eventually consistent stale information.
		err = updateHostRefetchRequestedDB(ctx, tx, host.ID, true)
		return ctxerr.Wrap(ctx, err, "setting host refetch requested")
	})
	return users, activities, err
}

func unionSelectDevices(devices []hostToCreateFromMDM) (stmt string, args []interface{}) {
	for i, d := range devices {
		if i == 0 {
			stmt = "SELECT ? hardware_serial, ? hardware_model, ? platform"
		} else {
			stmt += " UNION SELECT ?, ?, ?"
		}

		// map the platform hint to Fleet's hosts.platform field.
		normalizedHint := strings.ToLower(d.PlatformHint)
		platform := string(fleet.MacOSPlatform)
		switch {
		case strings.Contains(normalizedHint, "iphone"), strings.Contains(normalizedHint, "ipod"):
			platform = string(fleet.IOSPlatform)
		case strings.Contains(normalizedHint, "ipad"):
			platform = string(fleet.IPadOSPlatform)
		// Matches both the DEP sync device_family ("AppleTV") and OTA-style product
		// strings ("AppleTV14,1").
		case strings.Contains(normalizedHint, "appletv"):
			platform = string(fleet.TVOSPlatform)
		}
		args = append(args, d.HardwareSerial, d.HardwareModel, platform)
	}

	return stmt, args
}

func (ds *Datastore) GetHostDEPAssignment(ctx context.Context, hostID uint) (*fleet.HostDEPAssignment, error) {
	var res fleet.HostDEPAssignment
	err := sqlx.GetContext(ctx, ds.reader(ctx), &res, `
		SELECT host_id, added_at, deleted_at, abm_token_id, mdm_migration_deadline, mdm_migration_completed,
		       profile_uuid, assign_profile_response, response_updated_at, throttled_retry_after, hardware_serial, device_family
		FROM host_dep_assignments hdep WHERE hdep.host_id = ?`, hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("HostDEPAssignment").WithID(hostID))
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting host dep assignments")
	}
	return &res, nil
}

func (ds *Datastore) GetHostDEPAssignmentsBySerial(ctx context.Context, serial string) ([]*fleet.HostDEPAssignment, error) {
	var res []*fleet.HostDEPAssignment
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, `
		SELECT host_id, added_at, deleted_at, abm_token_id, mdm_migration_deadline, mdm_migration_completed, device_family
		FROM host_dep_assignments hdep
		WHERE hdep.hardware_serial = ? AND hdep.deleted_at IS NULL`, serial)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "getting host dep assignments by serial")
	}
	return res, nil
}

func (ds *Datastore) SetHostDEPAssignmentsDeviceFamily(ctx context.Context, abmTokenID uint, deviceFamily string, serials []string) error {
	if len(serials) == 0 {
		return nil
	}
	stmt, args, err := sqlx.In(`
		UPDATE host_dep_assignments
		SET device_family = ?
		WHERE abm_token_id = ? AND hardware_serial IN (?)`, deviceFamily, abmTokenID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building query to set host dep assignments device family")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "set host dep assignments device family")
	}
	return nil
}

func (ds *Datastore) ListDEPSerialsWithDeviceFamily(ctx context.Context, deviceFamily string, serials []string) ([]string, error) {
	if len(serials) == 0 {
		return nil, nil
	}
	stmt, args, err := sqlx.In(`
		SELECT DISTINCT hardware_serial
		FROM host_dep_assignments
		WHERE device_family = ? AND deleted_at IS NULL AND hardware_serial IN (?)`, deviceFamily, serials)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query to list dep serials with device family")
	}
	var res []string
	// read from the primary: this decides which enrollment profile a just-synced device is assigned
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &res, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list dep serials with device family")
	}
	return res, nil
}

func (ds *Datastore) ReconcileDuplicateDEPHostOnDelete(ctx context.Context, serial, platform string, deletedHostID uint) (duplicateExists bool, err error) {
	if serial == "" || platform == "" {
		return false, nil
	}
	type candidate struct {
		HostID              uint `db:"host_id"`
		HasActiveAssignment bool `db:"has_active_assignment"`
		HasAnyAssignment    bool `db:"has_any_assignment"`
	}
	var candidates []candidate
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &candidates, `
		SELECT
			h.id AS host_id,
			EXISTS (
				SELECT 1 FROM host_dep_assignments a
				WHERE a.host_id = h.id AND a.hardware_serial = h.hardware_serial AND a.deleted_at IS NULL
			) AS has_active_assignment,
			EXISTS (
				SELECT 1 FROM host_dep_assignments a WHERE a.host_id = h.id
			) AS has_any_assignment
		FROM hosts h
		WHERE h.hardware_serial = ? AND h.platform = ? AND h.id != ?`, serial, platform, deletedHostID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "find surviving dep hosts")
	}

	if len(candidates) == 0 {
		return false, nil
	}

	// If any survivor already owns an active assignment for this serial, the ABM
	// relationship is already preserved and there's nothing to do.
	for _, c := range candidates {
		if c.HasActiveAssignment {
			return true, nil
		}
	}

	// Otherwise transfer the deleted host's assignment to a survivor that has no
	// assignment row of its own. host_id is the primary key, so a survivor that
	// already has a (soft-deleted) row can't be a transfer target.
	for _, c := range candidates {
		if !c.HasAnyAssignment {
			if _, err := ds.writer(ctx).ExecContext(
				ctx,
				`UPDATE host_dep_assignments SET host_id = ? WHERE host_id = ? AND hardware_serial = ? AND deleted_at IS NULL`,
				c.HostID, deletedHostID, serial,
			); err != nil {
				return true, ctxerr.Wrap(ctx, err, "transfer dep assignment to surviving host")
			}
			return true, nil
		}
	}

	// No survivor can take the assignment; leave the deleted host's row in place.
	return true, nil
}

func (ds *Datastore) SetHostMDMMigrationCompleted(ctx context.Context, hostID uint) error {
	_, err := ds.writer(ctx).ExecContext(
		ctx, `
		UPDATE host_dep_assignments
		SET mdm_migration_completed = mdm_migration_deadline
		WHERE host_id = ?`, hostID,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "set mdm migration completed for host_id %d", hostID)
	}
	return nil
}

func (ds *Datastore) DeleteHostDEPAssignmentsFromAnotherABM(ctx context.Context, abmTokenID uint, serials []string) error {
	if len(serials) == 0 {
		return nil
	}

	type depAssignment struct {
		HardwareSerial string `db:"hardware_serial"`
		ABMTokenID     uint   `db:"abm_token_id"`
	}
	selectStmt, selectArgs, err := sqlx.In(`
		SELECT h.hardware_serial, hdep.abm_token_id
		FROM hosts h
		JOIN host_dep_assignments hdep ON h.id = hdep.host_id
		WHERE hdep.abm_token_id != ? AND h.hardware_serial IN (?)`, abmTokenID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN statement for selecting host serials")
	}
	var others []depAssignment
	// FIXME: Should we use the writer here? Should we use a transaction?
	if err = sqlx.SelectContext(ctx, ds.reader(ctx), &others, selectStmt, selectArgs...); err != nil {
		return ctxerr.Wrap(ctx, err, "selecting host serials")
	}
	tokenToSerials := map[uint][]string{}
	for _, other := range others {
		tokenToSerials[other.ABMTokenID] = append(tokenToSerials[other.ABMTokenID], other.HardwareSerial)
	}
	for otherTokenID, otherSerials := range tokenToSerials {
		if err := ds.DeleteHostDEPAssignments(ctx, otherTokenID, otherSerials); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting DEP assignments for other ABM")
		}
	}
	return nil
}

func (ds *Datastore) DeleteHostDEPAssignments(ctx context.Context, abmTokenID uint, serials []string) error {
	if len(serials) == 0 {
		return nil
	}

	selectStmt, selectArgs, err := sqlx.In(`
		SELECT h.id, h.hardware_serial, hmdm.enrollment_status
		FROM hosts h
		JOIN host_dep_assignments hdep ON h.id = hdep.host_id
		LEFT JOIN host_mdm hmdm ON h.id = hmdm.host_id
		WHERE hdep.abm_token_id = ? AND h.hardware_serial IN (?)`, abmTokenID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN statement for selecting host IDs")
	}

	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		type hostWithEnrollmentStatus struct {
			ID               uint    `db:"id"`
			HardwareSerial   string  `db:"hardware_serial"`
			EnrollmentStatus *string `db:"enrollment_status"`
		}
		var hosts []hostWithEnrollmentStatus
		if err = sqlx.SelectContext(ctx, tx, &hosts, selectStmt, selectArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "selecting host IDs")
		}
		if len(hosts) == 0 {
			// Nothing to delete. Hosts may have already been transferred to another ABM.
			return nil
		}

		hostIDs := make([]uint, 0, len(hosts))
		pendingHostIDs := make([]uint, 0)
		byStatus := make(map[string][]string)
		for _, host := range hosts {
			hostIDs = append(hostIDs, host.ID)
			if host.EnrollmentStatus == nil {
				byStatus["unexpected_nil_status"] = append(byStatus["unexpected_nil_status"], host.HardwareSerial)
			} else {
				byStatus[*host.EnrollmentStatus] = append(byStatus[*host.EnrollmentStatus], host.HardwareSerial)
				if *host.EnrollmentStatus == fleet.MDMEnrollmentStatusPending {
					pendingHostIDs = append(pendingHostIDs, host.ID)
				}
			}
		}
		var logs []any
		for status, serials := range byStatus {
			logs = append(logs, status, fmt.Sprintf("%+v", serials))
		}
		ds.logger.InfoContext(ctx, "preparing to delete host DEP assignments: select hosts with enrollment status", logs...)

		ds.logger.InfoContext(ctx, "deleting host DEP assignments", "host_ids", fmt.Sprintf("%+v", hostIDs))

		stmt, args, err := sqlx.In(`
          UPDATE host_dep_assignments
          SET deleted_at = NOW(),
		  mdm_migration_deadline = NULL,
		  mdm_migration_completed = NULL
          WHERE host_id IN (?)`, hostIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building IN statement")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting DEP assignment by host_id")
		}

		// If pending host is no longer in ABM, we should delete it because it will never enroll in Fleet.
		// If the host is later re-added to ABM, it will be re-created.
		if len(byStatus[fleet.MDMEnrollmentStatusPending]) == 0 {
			return nil
		}
		ds.logger.InfoContext(ctx, "deleting pending hosts that are no longer in ABM", "host_ids", fmt.Sprintf("%+v", pendingHostIDs), "serials", fmt.Sprintf("%+v", byStatus[fleet.MDMEnrollmentStatusPending]))

		return deleteHosts(ctx, tx, pendingHostIDs)
	})
}

func (ds *Datastore) MarkHostDEPAssignmentDeleted(ctx context.Context, hostID uint) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE host_dep_assignments
		SET deleted_at = NOW(), mdm_migration_deadline = NULL, mdm_migration_completed = NULL
		WHERE host_id = ? AND deleted_at IS NULL`, hostID)
	return ctxerr.Wrap(ctx, err, "mark host dep assignment deleted")
}

func (ds *Datastore) MarkHostDEPAssignmentsDeleted(ctx context.Context, hostIDs []uint) error {
	if len(hostIDs) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`
		UPDATE host_dep_assignments
		SET deleted_at = NOW(), mdm_migration_deadline = NULL, mdm_migration_completed = NULL
		WHERE host_id IN (?) AND deleted_at IS NULL`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN statement for marking host dep assignments deleted")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "mark host dep assignments deleted")
	}
	return nil
}

func (ds *Datastore) RestoreMDMApplePendingDEPHost(ctx context.Context, host *fleet.Host) error {
	ac, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "restore pending dep host get app config")
	}

	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Insert a new host row with the same ID as the host that was deleted. We set only a
		// limited subset of fields just as if the host were initially ingested from DEP sync;
		// however, we also restore the UUID. Note that we are explicitly not restoring the
		// osquery_host_id.
		stmt := `
INSERT INTO hosts (
	id,
	uuid,
	hardware_serial,
	hardware_model,
	platform,
	last_enrolled_at,
	detail_updated_at,
	osquery_host_id,
	refetch_requested,
	team_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

		// Handle zero time values by converting them to nil for SQL NULL
		var lastEnrolledAt, detailUpdatedAt interface{}
		if !host.LastEnrolledAt.IsZero() {
			lastEnrolledAt = host.LastEnrolledAt
		}
		if !host.DetailUpdatedAt.IsZero() {
			detailUpdatedAt = host.DetailUpdatedAt
		}

		args := []interface{}{
			host.ID,
			host.UUID,
			host.HardwareSerial,
			host.HardwareModel,
			host.Platform,
			lastEnrolledAt,
			detailUpdatedAt,
			nil, // osquery_host_id is not restored
			host.RefetchRequested,
			host.TeamID,
		}

		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "restore pending dep host")
		}

		// Upsert related host tables for the restored host just as if it were initially ingested
		// from DEP sync. Note we are not upserting host_dep_assignments in order to preserve the
		// existing timestamps.
		if err := upsertHostDisplayNames(ctx, tx, *host); err != nil {
			// TODO: Why didn't this work as expected?
			return ctxerr.Wrap(ctx, err, "restore pending dep host display name")
		}
		if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, ds.logger, *host); err != nil {
			return ctxerr.Wrap(ctx, err, "restore pending dep host label membership")
		}
		if err := upsertMDMAppleHostMDMInfoDB(ctx, tx, ac, appleMDMInfoFromDEPSync, fleet.PersonalEnrollmentTypeNone, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "ingest mdm apple host upsert MDM info")
		}

		return nil
	})
}

func (ds *Datastore) GetNanoMDMEnrollment(ctx context.Context, id string) (*fleet.NanoEnrollment, error) {
	var nanoEnroll fleet.NanoEnrollment
	// use writer as it is used just after creation in some cases
	err := sqlx.GetContext(ctx, ds.writer(ctx), &nanoEnroll, `SELECT id, device_id, type, enabled, token_update_tally
		FROM nano_enrollments WHERE id = ?`, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting data from nano_enrollments for id %s", id)
	}

	return &nanoEnroll, nil
}

func (ds *Datastore) GetNanoMDMUserEnrollment(ctx context.Context, deviceId string) (*fleet.NanoEnrollment, error) {
	var nanoEnroll fleet.NanoEnrollment
	// use writer as it is used just after creation in some cases
	// Note that we only ever return the first active user enrollment from the device.
	// created_at has second granularity, so id breaks ties: every query that
	// resolves a host's user channel must agree on which enrollment that is, or
	// the channel a user-scoped profile installs on can differ from the channel
	// later commands for it are sent to.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &nanoEnroll, `SELECT id, device_id, type, enabled, token_update_tally
		FROM nano_enrollments WHERE type = 'User' AND enabled = 1 AND device_id = ? ORDER BY created_at ASC, id ASC LIMIT 1`, deviceId)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, ctxerr.Wrapf(ctx, err, "getting data from nano_enrollments for device id %s", deviceId)
	}

	return &nanoEnroll, nil
}

func (ds *Datastore) UpdateNanoMDMUserEnrollmentUsername(ctx context.Context, deviceId string, userUUID string, username string) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE nano_users SET user_short_name = ? WHERE id = ? AND device_id = ?
	`, username, deviceId+":"+userUUID, deviceId)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "updating nano user enrollment username for device id %s", deviceId)
	}
	return nil
}

func (ds *Datastore) GetNanoMDMUserEnrollmentUsernameAndUUID(ctx context.Context, deviceID string) (string, string, error) {
	var nanoUser fleet.NanoUser
	// Note that we only ever return the first active user enrollment from the device
	err := sqlx.GetContext(ctx, ds.reader(ctx), &nanoUser, `
		SELECT
			COALESCE(nu.user_short_name, '') as user_short_name,
			nu.id AS id
		FROM
			nano_enrollments ne
			INNER JOIN nano_users nu ON ne.user_id = nu.id
		WHERE
			ne.type = 'User' AND
			ne.enabled = 1 AND
			ne.device_id = ?
		ORDER BY ne.created_at ASC, ne.id ASC
		LIMIT 1`, deviceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", nil
		}
		return "", "", ctxerr.Wrapf(ctx, err, "getting username from nano_users for device id %s", deviceID)
	}

	username := nanoUser.UserShortName
	userID := nanoUser.ID
	// The userID from nano should be of the form
	// deviceid + ":" + userID
	if strings.HasPrefix(nanoUser.ID, deviceID) {
		// If it does, we can extract the userID
		userID = strings.TrimPrefix(nanoUser.ID, deviceID+":")
	} else {
		ds.logger.DebugContext(ctx, "userID from nano does not match expected deviceID prefixed format", "deviceID", deviceID, "userID", nanoUser.ID)
	}
	return username, userID, nil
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
		args                []interface{}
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

// fileVaultVerificationPredicates returns the SQL for whether encryption is
// confirmed once the FileVault profile is delivered: from the escrowed key
// (hdek) or, when enforcing without escrow, from the reported disk state (hd).
// Mirrors MDMHostData.keyVerification / diskVerification. None hold when the
// fleet delivers no FileVault profile: a delivered one is awaiting removal.
func fileVaultVerificationPredicates(cfg fleet.DiskEncryptionConfig) (confirmed, notConfirmed, unknown string) {
	if cfg.MacOSFileVaultOff() {
		return `FALSE`, `FALSE`, `FALSE`
	}
	if cfg.MacOSEnforceOnly() {
		return `hd.encrypted = 1`, `hd.encrypted = 0`, `hd.encrypted IS NULL`
	}
	return `hdek.decryptable = 1`,
		`(hdek.host_id IS NULL OR hdek.decryptable = 0)`,
		// key present, not yet checked by the cron
		`(hdek.host_id IS NOT NULL AND hdek.decryptable IS NULL)`
}

// sqlCaseMDMAppleStatus returns a SQL snippet that can be used to determine the status of a host
// based on the status of its profiles, declarations, filevault status, recovery lock status, and host-name
// template status. It should be used in conjunction with sqlJoinMDMAppleProfilesStatus,
// sqlJoinMDMAppleDeclarationsStatus, sqlJoinRecoveryLockStatus, and sqlJoinDeviceNameStatus (all four joins are
// required — omitting any one leaves a referenced column, e.g. dn_failed, undefined). It assumes the
// hosts, host_disk_encryption_keys and host_disks tables to be aliased as 'h', 'hdek' and 'hd'.
// cfg selects the fileVaultVerificationPredicates.
func sqlCaseMDMAppleStatus(cfg fleet.DiskEncryptionConfig) string {
	// NOTE: To make this snippet reusable, we're not using sqlx.Named here because it would
	// complicate usage in other queries (e.g., list hosts).
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	fvConfirmed, fvNotConfirmed, fvUnknown := fileVaultVerificationPredicates(cfg)
	// a delivered profile awaiting removal is pending, like removing enforcement
	fvDeliveredPending := fvNotConfirmed
	if cfg.MacOSFileVaultOff() {
		fvDeliveredPending = `TRUE`
	}
	return `
	CASE WHEN (prof_failed
		OR decl_failed
		OR fv_failed
		OR rl_failed
		OR dn_failed) THEN
		` + failed + `
	WHEN (prof_pending
		OR decl_pending
		OR rl_pending
		OR dn_pending
		-- special case for filevault, it's pending if the profile is
		-- pending OR the profile is delivered but encryption is not confirmed
		OR(fv_pending
			OR((fv_verifying
				OR fv_verified)
			AND ` + fvDeliveredPending + `))) THEN
		` + pending + `
	WHEN (prof_verifying
		OR decl_verifying
		OR rl_verifying
		OR dn_verifying
		-- fv profile verifying and encryption confirmed or unknown
		OR(fv_verifying
			AND (` + fvUnknown + ` OR ` + fvConfirmed + `))
		-- fv profile verified but encryption unknown
		OR(fv_verified
			AND ` + fvUnknown + `)) THEN
		` + verifying + `
	WHEN (prof_verified
		OR decl_verified
		OR rl_verified
		OR dn_verified
		OR(fv_verified
			AND ` + fvConfirmed + `)) THEN
		` + verified + `
	END
`
}

// sqlJoinMDMAppleProfilesStatus returns a SQL snippet that joins the maintained host_mdm_apple_profiles_status rollup to
// the hosts table. For each host it exposes a boolean for each status category of its profiles (prof_*) and, separately,
// of its filevault profile (fv_*). The rollup holds only the highest-priority bucket per host, which is all
// sqlCaseMDMAppleStatus needs since it checks the categories in the same priority order. The snippet assumes the hosts
// table to be aliased as 'h'.
func sqlJoinMDMAppleProfilesStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		SELECT
			host_uuid,
			status = ` + pending + ` AS prof_pending,
			status = ` + failed + ` AS prof_failed,
			status = ` + verifying + ` AS prof_verifying,
			status = ` + verified + ` AS prof_verified,
			filevault_status = ` + pending + ` AS fv_pending,
			filevault_status = ` + failed + ` AS fv_failed,
			filevault_status = ` + verifying + ` AS fv_verifying,
			filevault_status = ` + verified + ` AS fv_verified
		FROM
			host_mdm_apple_profiles_status) hmap ON h.uuid = hmap.host_uuid
`
}

// sqlJoinRecoveryLockStatus returns a SQL snippet that can be used to join the host_recovery_key_passwords
// table to the hosts table. For each host, it derives a boolean value for each status category.
// The value will be 1 if the host has recovery lock in the given status. The snippet assumes the hosts
// table to be aliased as 'h'. Recovery lock is only applicable to macOS hosts.
func sqlJoinRecoveryLockStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		-- recovery lock statuses grouped by host uuid
		-- NULL status is treated as pending (retry state after failed enqueue)
		SELECT
			host_uuid,
			MAX(IF(status IS NULL OR status = ` + pending + `, 1, 0)) AS rl_pending,
			MAX(IF(status = ` + failed + `, 1, 0)) AS rl_failed,
			MAX(IF(status = ` + verifying + `, 1, 0)) AS rl_verifying,
			MAX(IF(status = ` + verified + `, 1, 0)) AS rl_verified
		FROM
			host_recovery_key_passwords
		WHERE
			deleted = 0
		GROUP BY
			host_uuid) hrlp ON h.uuid = hrlp.host_uuid
`
}

// sqlJoinDeviceNameStatus returns a SQL snippet that can be used to join the
// host_mdm_apple_device_names table (host-name template enforcement) to the
// hosts table. For each host it derives a boolean value for each status
// category; the value will be 1 if the host has a device-name row in the given
// status. Ineligible hosts have no row, so they contribute to no bucket. A NULL
// status is treated as pending (queued for the cron), same as recovery lock. The
// snippet assumes the hosts table to be aliased as 'h'.
func sqlJoinDeviceNameStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		-- host-name template status per host (host_uuid is the primary key)
		-- NULL status is treated as pending (queued for the cron)
		SELECT
			host_uuid,
			IF(status IS NULL OR status = ` + pending + `, 1, 0) AS dn_pending,
			IF(status = ` + failed + `, 1, 0) AS dn_failed,
			IF(status = ` + verifying + `, 1, 0) AS dn_verifying,
			IF(status = ` + verified + `, 1, 0) AS dn_verified
		FROM
			host_mdm_apple_device_names) hmadn ON h.uuid = hmadn.host_uuid
`
}

// quotedSQLStringList renders values as a comma-separated list of single-quoted
// SQL literals, for the snippets that can't use placeholders because they are
// composed into larger queries. Only ever called with Fleet's own compile-time
// constants, never with user input.
func quotedSQLStringList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("'%s'", v)
	}
	return strings.Join(quoted, ", ")
}

// sqlJoinMDMAppleDeclarationsStatus returns a SQL snippet that joins the maintained host_mdm_apple_declarations_status
// rollup to the hosts table. For each host it exposes a boolean for each status category of its declarations (decl_*),
// see sqlJoinMDMAppleProfilesStatus. The snippet assumes the hosts table to be aliased as 'h'.
func sqlJoinMDMAppleDeclarationsStatus() string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
	)
	return `
	LEFT JOIN (
		SELECT
			host_uuid,
			status = ` + pending + ` AS decl_pending,
			status = ` + failed + ` AS decl_failed,
			status = ` + verifying + ` AS decl_verifying,
			status = ` + verified + ` AS decl_verified
		FROM
			host_mdm_apple_declarations_status) hmad ON h.uuid = hmad.host_uuid
`
}

// appleStatusRollupBatchSize bounds how many host UUIDs are recomputed per statement in appleStatusRollup.refreshDB and per
// page in ReconcileAppleMDMStatusRollups.
const appleStatusRollupBatchSize = 1000

// appleStatusRollupAsyncRefreshTimeout bounds a single async rollup refresh.
const appleStatusRollupAsyncRefreshTimeout = 15 * time.Minute

// appleStatusRollup is a per-host rollup of the aggregate delivery status of an Apple source table
// (host_mdm_apple_profiles or host_mdm_apple_declarations), read by sqlJoinMDMAppleProfilesStatus and
// sqlJoinMDMAppleDeclarationsStatus. Every path that inserts, updates the status/operation_type of, or deletes rows in the
// source table MUST refresh it for the affected hosts, on the same transaction/connection that made the change. If a path
// misses it, the hourly apple_mdm_status_rollups_reconcile cron heals the drift.
type appleStatusRollup struct {
	table       string
	sourceTable string
	// upsertStmt recomputes the rollup rows for the hosts in its IN (?) from their current source rows.
	upsertStmt string
}

// appleHostStatusBucketExpr reduces a group of Apple profile or declaration rows (aliased as 's') matching filter to a single
// status bucket. Its priority order (failed > pending > verifying > verified, install-only for verifying/verified, NULL
// treated as pending) is the one sqlCaseMDMAppleStatus evaluates.
func appleHostStatusBucketExpr(filter string) string {
	var (
		failed    = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryFailed))
		pending   = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryPending))
		verifying = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerifying))
		verified  = fmt.Sprintf("'%s'", string(fleet.MDMDeliveryVerified))
		install   = fmt.Sprintf("'%s'", string(fleet.MDMOperationTypeInstall))
	)
	return `CASE
		WHEN SUM(CASE WHEN s.status = ` + failed + ` AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + failed + `
		WHEN SUM(CASE WHEN (s.status IS NULL OR s.status = ` + pending + `) AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + pending + `
		WHEN SUM(CASE WHEN s.operation_type = ` + install + ` AND s.status = ` + verifying + ` AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + verifying + `
		WHEN SUM(CASE WHEN s.operation_type = ` + install + ` AND s.status = ` + verified + ` AND ` + filter + ` THEN 1 ELSE 0 END) > 0 THEN ` + verified + `
		ELSE ''
	END`
}

var (
	appleProfilesStatusRollup = func() appleStatusRollup {
		filevault := fmt.Sprintf("'%s'", mobileconfig.FleetFileVaultPayloadIdentifier)
		return appleStatusRollup{
			table:       "host_mdm_apple_profiles_status",
			sourceTable: "host_mdm_apple_profiles",
			upsertStmt: `
INSERT INTO host_mdm_apple_profiles_status (host_uuid, status, filevault_status)
SELECT s.host_uuid,
	` + appleHostStatusBucketExpr(`s.profile_identifier != `+filevault) + `,
	` + appleHostStatusBucketExpr(`s.profile_identifier = `+filevault) + `
FROM host_mdm_apple_profiles s
WHERE s.host_uuid IN (?)
GROUP BY s.host_uuid
ON DUPLICATE KEY UPDATE status = VALUES(status), filevault_status = VALUES(filevault_status)`,
		}
	}()

	appleDeclarationsStatusRollup = func() appleStatusRollup {
		reservedDeclNames := quotedSQLStringList(fleetmdm.ListFleetReservedMacOSDeclarationNames())
		return appleStatusRollup{
			table:       "host_mdm_apple_declarations_status",
			sourceTable: "host_mdm_apple_declarations",
			upsertStmt: `
INSERT INTO host_mdm_apple_declarations_status (host_uuid, status)
SELECT s.host_uuid,
	` + appleHostStatusBucketExpr(`s.declaration_name NOT IN (`+reservedDeclNames+`)`) + `
FROM host_mdm_apple_declarations s
WHERE s.host_uuid IN (?)
GROUP BY s.host_uuid
ON DUPLICATE KEY UPDATE status = VALUES(status)`,
		}
	}()
)

// appleStatusRollupForTable returns the status rollup of an Apple host source table, false for other tables.
func appleStatusRollupForTable(sourceTable string) (appleStatusRollup, bool) {
	switch sourceTable {
	case appleProfilesStatusRollup.sourceTable:
		return appleProfilesStatusRollup, true
	case appleDeclarationsStatusRollup.sourceTable:
		return appleDeclarationsStatusRollup, true
	}
	return appleStatusRollup{}, false
}

// orphanDeleteStmt drops rollup rows for hosts in the IN (?) batch that no longer have any source rows. The NOT EXISTS checks
// the orphan condition at execution time.
func (r appleStatusRollup) orphanDeleteStmt() string {
	return `
DELETE FROM ` + r.table + `
WHERE host_uuid IN (?)
	AND NOT EXISTS (SELECT 1 FROM ` + r.sourceTable + ` s WHERE s.host_uuid = ` + r.table + `.host_uuid)`
}

// refreshDB recomputes the rollup rows for the given hosts from their current source rows. skipOrphanDelete can be set when
// the caller knows every host still has source rows (e.g. it only updated or inserted rows).
func (r appleStatusRollup) refreshDB(ctx context.Context, ext sqlx.ExtContext, hostUUIDs []string, skipOrphanDelete bool) error {
	seen := make(map[string]struct{}, len(hostUUIDs))
	uniqueHostUUIDs := make([]string, 0, len(hostUUIDs))
	for _, u := range hostUUIDs {
		if _, ok := seen[u]; ok || u == "" {
			continue
		}
		seen[u] = struct{}{}
		uniqueHostUUIDs = append(uniqueHostUUIDs, u)
	}

	return common_mysql.BatchProcessSimple(uniqueHostUUIDs, appleStatusRollupBatchSize, func(batch []string) error {
		stmt, args, err := sqlx.In(r.upsertStmt, batch)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building upsert for %s", r.table)
		}
		if _, err := ext.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "upserting %s rows", r.table)
		}
		if skipOrphanDelete {
			return nil
		}
		stmt, args, err = sqlx.In(r.orphanDeleteStmt(), batch)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "building orphan-delete for %s", r.table)
		}
		if _, err := ext.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrapf(ctx, err, "deleting orphan %s rows", r.table)
		}
		return nil
	})
}

// dispatchAppleStatusRollupRefresh refreshes the rollup for the given hosts asynchronously. Bulk admin operations use it so
// their request latency does not scale with fleet size. If the process dies before or during the refresh, the hourly
// apple_mdm_status_rollups_reconcile cron heals the drift.
func (ds *Datastore) dispatchAppleStatusRollupRefresh(ctx context.Context, r appleStatusRollup, hostUUIDs []string) {
	if len(hostUUIDs) == 0 {
		return
	}
	if ds.testSynchronousAppleRollupDispatch {
		if err := r.refreshDB(ctx, ds.writer(ctx), hostUUIDs, false); err != nil {
			ds.logger.ErrorContext(ctx, "synchronous apple status rollup refresh failed", "table", r.table, "hosts", len(hostUUIDs), "err", err)
		}
		return
	}
	go func() {
		// Detach from the request context so the refresh outlives the HTTP request that triggered it.
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appleStatusRollupAsyncRefreshTimeout)
		defer cancel()
		if err := r.refreshDB(bgCtx, ds.writer(bgCtx), hostUUIDs, false); err != nil {
			ds.logger.ErrorContext(bgCtx, "async apple status rollup refresh failed; hourly reconcile will heal",
				"table", r.table, "hosts", len(hostUUIDs), "err", err)
		}
	}()
}

// ReconcileAppleMDMStatusRollups recomputes host_mdm_apple_profiles_status and host_mdm_apple_declarations_status from their
// source tables for every host, and removes rollup rows for hosts that no longer have any source rows. Each pass pages by
// host_uuid in bounded batches, one statement per page.
func (ds *Datastore) ReconcileAppleMDMStatusRollups(ctx context.Context) error {
	batchSize := appleStatusRollupBatchSize
	if ds.testAppleStatusRollupReconcileBatchSize > 0 {
		batchSize = ds.testAppleStatusRollupReconcileBatchSize
	}

	for _, r := range []appleStatusRollup{appleProfilesStatusRollup, appleDeclarationsStatusRollup} {
		var rowsChanged, orphansRemoved int64
		// exec runs stmt with the IN (?) bound to hostUUIDs and returns the number of affected rows.
		exec := func(stmt string, hostUUIDs []string) (int64, error) {
			stmt, args, err := sqlx.In(stmt, hostUUIDs)
			if err != nil {
				return 0, err
			}
			res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
			if err != nil {
				return 0, err
			}
			n, _ := res.RowsAffected()
			return n, nil
		}

		// Pass 1: recompute the rollup for every host that currently has source rows.
		cursor := ""
		for {
			var hostUUIDs []string
			if err := sqlx.SelectContext(ctx, ds.writer(ctx), &hostUUIDs, `
SELECT DISTINCT host_uuid FROM `+r.sourceTable+` WHERE host_uuid > ? ORDER BY host_uuid LIMIT ?`,
				cursor, batchSize); err != nil {
				return ctxerr.Wrapf(ctx, err, "paging hosts of %s for status reconcile", r.sourceTable)
			}
			if len(hostUUIDs) == 0 {
				break
			}
			n, err := exec(r.upsertStmt, hostUUIDs)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "reconciling %s", r.table)
			}
			rowsChanged += n
			if len(hostUUIDs) < batchSize {
				break
			}
			cursor = hostUUIDs[len(hostUUIDs)-1]
		}

		// Pass 2: remove rollup rows for hosts that no longer have any source rows. Candidates come from a non-locking read; the
		// DELETE re-checks NOT EXISTS at execution time.
		cursor = ""
		for {
			var candidateUUIDs []string
			if err := sqlx.SelectContext(ctx, ds.writer(ctx), &candidateUUIDs, `
SELECT r.host_uuid
FROM `+r.table+` r
LEFT JOIN `+r.sourceTable+` s ON s.host_uuid = r.host_uuid
WHERE r.host_uuid > ? AND s.host_uuid IS NULL
ORDER BY r.host_uuid LIMIT ?`,
				cursor, batchSize); err != nil {
				return ctxerr.Wrapf(ctx, err, "paging orphan %s rows", r.table)
			}
			if len(candidateUUIDs) == 0 {
				break
			}
			n, err := exec(r.orphanDeleteStmt(), candidateUUIDs)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "removing orphan %s rows", r.table)
			}
			orphansRemoved += n
			if len(candidateUUIDs) < batchSize {
				break
			}
			cursor = candidateUUIDs[len(candidateUUIDs)-1]
		}

		if rowsChanged > 0 || orphansRemoved > 0 {
			ds.logger.InfoContext(ctx, "reconciled apple status rollup",
				"table", r.table, "rows_changed", rowsChanged, "orphans_removed", orphansRemoved)
		}
	}
	return nil
}

func (ds *Datastore) GetMDMAppleProfilesSummary(ctx context.Context, teamID *uint) (*fleet.MDMProfilesSummary, error) {
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get disk encryption settings for profiles summary")
	}

	stmt := `
SELECT
	COUNT(id) AS count,
	%s AS status
FROM
	hosts h
	%s
	%s
	%s
	%s
	LEFT JOIN host_disk_encryption_keys hdek ON h.id = hdek.host_id
	LEFT JOIN host_disks hd ON h.id = hd.host_id
WHERE
	platform IN('darwin', 'ios', 'ipados', 'tvos') AND %s
GROUP BY
	status HAVING status IS NOT NULL`

	teamFilter := "team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = fmt.Sprintf("team_id = %d", *teamID)
	}

	stmt = fmt.Sprintf(stmt, sqlCaseMDMAppleStatus(diskEncryptionConfig), sqlJoinMDMAppleProfilesStatus(), sqlJoinMDMAppleDeclarationsStatus(), sqlJoinRecoveryLockStatus(), sqlJoinDeviceNameStatus(), teamFilter)

	var dest []struct {
		Count  uint   `db:"count"`
		Status string `db:"status"`
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt); err != nil {
		return nil, err
	}

	byStatus := make(map[string]uint)
	for _, s := range dest {
		if _, ok := byStatus[s.Status]; ok {
			return nil, fmt.Errorf("duplicate status %s", s.Status)
		}
		byStatus[s.Status] = s.Count
	}

	var res fleet.MDMProfilesSummary
	for s, c := range byStatus {
		switch fleet.MDMDeliveryStatus(s) {
		case fleet.MDMDeliveryFailed:
			res.Failed = c
		case fleet.MDMDeliveryPending:
			res.Pending = c
		case fleet.MDMDeliveryVerifying:
			res.Verifying = c
		case fleet.MDMDeliveryVerified:
			res.Verified = c
		default:
			return nil, fmt.Errorf("unknown status %s", s)
		}
	}

	return &res, nil
}

func (ds *Datastore) InsertMDMIdPAccount(ctx context.Context, account *fleet.MDMIdPAccount) error {
	stmt := `
      INSERT INTO mdm_idp_accounts
        (uuid, username, fullname, email)
      VALUES
        (COALESCE(NULLIF(TRIM(?), ''), UUID()), ?, ?, ?)
      ON DUPLICATE KEY UPDATE
        username   = VALUES(username),
        fullname   = VALUES(fullname)`

	_, err := ds.writer(ctx).ExecContext(ctx, stmt, account.UUID, account.Username, account.Fullname, account.Email)
	return ctxerr.Wrap(ctx, err, "creating new MDM IdP account")
}

func (ds *Datastore) GetMDMIdPAccountByEmail(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
	stmt := `SELECT uuid, username, fullname, email FROM mdm_idp_accounts WHERE email = ?`
	var acct fleet.MDMIdPAccount
	err := sqlx.GetContext(ctx, ds.reader(ctx), &acct, stmt, email)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMIdPAccount").WithMessage(fmt.Sprintf("with email %s", email)))
		}
		return nil, ctxerr.Wrap(ctx, err, "select mdm_idp_accounts by email")
	}
	return &acct, nil
}

func (ds *Datastore) GetMDMIdPAccountByUUID(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
	stmt := `SELECT uuid, username, fullname, email FROM mdm_idp_accounts WHERE uuid = ?`
	var acct fleet.MDMIdPAccount
	err := sqlx.GetContext(ctx, ds.reader(ctx), &acct, stmt, uuid)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMIdPAccount").WithMessage(fmt.Sprintf("with uuid %s", uuid)))
		}
		return nil, ctxerr.Wrap(ctx, err, "select mdm_idp_accounts")
	}
	return &acct, nil
}

func subqueryFileVaultVerifying(cfg fleet.DiskEncryptionConfig) (string, []any) {
	// profile delivered and encryption unknown, or profile verifying and
	// encryption confirmed — mirrors PopulateOSSettingsAndMacOSSettings, see
	// https://github.com/fleetdm/fleet/issues/45369
	confirmed, _, unknown := fileVaultVerificationPredicates(cfg)
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND hmap.operation_type = ?
                AND (
		  (hmap.status IN (?, ?) AND ` + unknown + `)
		  OR
		  (hmap.status = ? AND ` + confirmed + `)
		)`
	args := []interface{}{
		mobileconfig.FleetFileVaultPayloadIdentifier, // profile_identifier
		fleet.MDMOperationTypeInstall,                // operation_type
		fleet.MDMDeliveryVerifying,                   // branch 1: status IN
		fleet.MDMDeliveryVerified,                    // branch 1: status IN
		fleet.MDMDeliveryVerifying,                   // branch 2: status =
	}
	return sql, args
}

func subqueryFileVaultVerified(cfg fleet.DiskEncryptionConfig) (string, []any) {
	confirmed, _, _ := fileVaultVerificationPredicates(cfg)
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND ` + confirmed + `
                AND hmap.profile_identifier = ?
                AND hmap.status = ?
                AND hmap.operation_type = ?`
	args := []interface{}{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMDeliveryVerified,
		fleet.MDMOperationTypeInstall,
	}
	return sql, args
}

func subqueryFileVaultActionRequired(cfg fleet.DiskEncryptionConfig) (string, []any) {
	_, notConfirmed, _ := fileVaultVerificationPredicates(cfg)
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND ` + notConfirmed + `
                AND hmap.profile_identifier = ?
                AND (hmap.status = ? OR hmap.status = ?)
                AND hmap.operation_type = ?`
	args := []interface{}{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMDeliveryVerifying,
		fleet.MDMDeliveryVerified,
		fleet.MDMOperationTypeInstall,
	}
	return sql, args
}

func subqueryFileVaultEnforcing() (string, []interface{}) {
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND (hmap.status IS NULL OR hmap.status = ?)
                AND hmap.operation_type = ?
		`
	args := []interface{}{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeInstall,
	}
	return sql, args
}

func subqueryFileVaultFailed() (string, []interface{}) {
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
			    h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND hmap.status = ?`
	args := []interface{}{mobileconfig.FleetFileVaultPayloadIdentifier, fleet.MDMDeliveryFailed}
	return sql, args
}

func subqueryFileVaultRemovingEnforcement(cfg fleet.DiskEncryptionConfig) (string, []any) {
	// a delivered profile in a fleet that delivers none is awaiting removal
	deliveredAwaitingRemoval := `FALSE`
	if cfg.MacOSFileVaultOff() {
		deliveredAwaitingRemoval = `TRUE`
	}
	sql := `
            SELECT
                1 FROM host_mdm_apple_profiles hmap
            WHERE
                h.uuid = hmap.host_uuid
                AND hmap.profile_identifier = ?
                AND (
		  (hmap.operation_type = ? AND (hmap.status IS NULL OR hmap.status = ?))
		  OR
		  (hmap.operation_type = ? AND hmap.status IN (?, ?) AND ` + deliveredAwaitingRemoval + `)
		)`
	args := []any{
		mobileconfig.FleetFileVaultPayloadIdentifier,
		fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending,
		fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying, fleet.MDMDeliveryVerified,
	}
	return sql, args
}

func (ds *Datastore) GetMDMAppleFileVaultSummary(ctx context.Context, teamID *uint) (*fleet.MDMAppleFileVaultSummary, error) {
	diskEncryptionConfig, err := ds.GetConfigEnableDiskEncryption(ctx, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get disk encryption settings for filevault summary")
	}
	sqlFmt := `
SELECT
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS verified,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS verifying,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS action_required,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS enforcing,
    COUNT(
		CASE WHEN EXISTS (%s)
            THEN 1
        END) AS failed,
    COUNT(
        CASE WHEN EXISTS (%s)
            THEN 1
        END) AS removing_enforcement
FROM
    hosts h
    LEFT JOIN host_disk_encryption_keys hdek ON h.id = hdek.host_id
    LEFT JOIN host_disks hd ON h.id = hd.host_id
	LEFT JOIN host_mdm hm ON h.id = hm.host_id
	LEFT JOIN nano_enrollments ne ON ne.id = h.uuid AND ne.enabled = 1 AND ne.type IN ('Device', 'User Enrollment (Device)')
WHERE
    h.platform = 'darwin' AND ne.id IS NOT NULL AND hm.enrolled = 1 AND %s`

	var args []interface{}
	subqueryVerified, subqueryVerifiedArgs := subqueryFileVaultVerified(diskEncryptionConfig)
	args = append(args, subqueryVerifiedArgs...)
	subqueryVerifying, subqueryVerifyingArgs := subqueryFileVaultVerifying(diskEncryptionConfig)
	args = append(args, subqueryVerifyingArgs...)
	subqueryActionRequired, subqueryActionRequiredArgs := subqueryFileVaultActionRequired(diskEncryptionConfig)
	args = append(args, subqueryActionRequiredArgs...)
	subqueryEnforcing, subqueryEnforcingArgs := subqueryFileVaultEnforcing()
	args = append(args, subqueryEnforcingArgs...)
	subqueryFailed, subqueryFailedArgs := subqueryFileVaultFailed()
	args = append(args, subqueryFailedArgs...)
	subqueryRemovingEnforcement, subqueryRemovingEnforcementArgs := subqueryFileVaultRemovingEnforcement(diskEncryptionConfig)
	args = append(args, subqueryRemovingEnforcementArgs...)

	teamFilter := "h.team_id IS NULL"
	if teamID != nil && *teamID > 0 {
		teamFilter = "h.team_id = ?"
		args = append(args, *teamID)
	}

	stmt := fmt.Sprintf(sqlFmt, subqueryVerified, subqueryVerifying, subqueryActionRequired, subqueryEnforcing, subqueryFailed, subqueryRemovingEnforcement, teamFilter)

	var res fleet.MDMAppleFileVaultSummary
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, args...); err != nil {
		return nil, err
	}

	return &res, nil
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

func (ds *Datastore) InsertMDMAppleBootstrapPackage(ctx context.Context, bp *fleet.MDMAppleBootstrapPackage, pkgStore fleet.MDMBootstrapPackageStore) error {
	// A fleet's existing package is replaced in this single write rather than deleted beforehand, so
	// a failed upload leaves it in place. created_at is reset because it's the package's upload time.
	const upsertStmt = `
INSERT INTO mdm_apple_bootstrap_packages (team_id, name, sha256, bytes, token) VALUES (?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
	name = VALUES(name),
	sha256 = VALUES(sha256),
	bytes = VALUES(bytes),
	token = VALUES(token),
	created_at = CURRENT_TIMESTAMP`
	execUpsert := func(args ...any) error {
		if _, err := ds.writer(ctx).ExecContext(ctx, upsertStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "save bootstrap package")
		}
		return nil
	}

	if pkgStore == nil {
		// no S3 storage configured, save the metadata and the content in the DB
		return execUpsert(bp.TeamID, bp.Name, bp.Sha256, bp.Bytes, bp.Token)
	}

	// using distinct storages for content and metadata introduces an
	// intractable problem: the operation cannot be atomic (all succeed or all
	// fail together), so what we do instead is to minimize the risk of data
	// inconsistency:
	//
	//   1. check if the package is already on S3, to avoid a costly upload if
	//   it is.
	//   2. if it is not already on S3, upload the package - if this fails,
	//   return and the DB was not touched and data is still consistent.
	//   3. after upload, save the metadata in the DB - if this fails, the
	//   only possible inconsistency is an unused package stored on S3, which a
	//   cron job will eventually cleanup.
	//   4. if everything succeeds, data is consistent and the S3 package
	//   cannot be used before it is uploaded (since the DB row is saved
	//   after upload).
	pkgID := hex.EncodeToString(bp.Sha256)
	ok, err := pkgStore.Exists(ctx, pkgID)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "check if bootstrap package %s already exists", pkgID)
	}
	if !ok {
		var content io.ReadSeeker = bytes.NewReader(bp.Bytes)
		if bp.PackageFile != nil {
			content = bp.PackageFile
		}
		if err := pkgStore.Put(ctx, pkgID, content); err != nil {
			return ctxerr.Wrapf(ctx, err, "upload bootstrap package %s to S3", pkgID)
		}
	}

	// save in the DB with a NULL bytes content (to indicate it is on S3)
	return execUpsert(bp.TeamID, bp.Name, bp.Sha256, nil, bp.Token)
}

func (ds *Datastore) DeleteMDMAppleBootstrapPackage(ctx context.Context, teamID uint) error {
	// NOTE: if S3 storage is used for the bootstrap package, we don't delete it
	// here. The reason for this is that other teams may be using the same
	// package, so it would use the same S3 key (based on its hash). Instead we
	// rely on the cron job to clear unused packages from S3. Outside of using up
	// space in the bucket, an unused package on S3 is not a problem.

	stmt := "DELETE FROM mdm_apple_bootstrap_packages WHERE team_id = ?"
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, teamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete bootstrap package")
	}

	deleted, _ := res.RowsAffected()
	if deleted != 1 {
		return ctxerr.Wrap(ctx, notFound("BootstrapPackage").WithFleetID(teamID))
	}
	return nil
}

func (ds *Datastore) GetMDMAppleBootstrapPackageBytes(ctx context.Context, token string, pkgStore fleet.MDMBootstrapPackageStore) (*fleet.MDMAppleBootstrapPackage, error) {
	const stmt = `SELECT name, bytes, sha256 FROM mdm_apple_bootstrap_packages WHERE token = ?`

	var bp fleet.MDMAppleBootstrapPackage
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &bp, stmt, token); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("BootstrapPackage").WithMessage(token))
		}
		return nil, ctxerr.Wrap(ctx, err, "get bootstrap package bytes")
	}

	if pkgStore != nil && len(bp.Bytes) == 0 {
		// bootstrap package is stored on S3, retrieve it
		pkgID := hex.EncodeToString(bp.Sha256)
		rc, _, err := pkgStore.Get(ctx, pkgID)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "get bootstrap package %s from S3", pkgID)
		}
		defer rc.Close()

		// TODO: optimize memory usage by supporting a streaming approach
		// throughout the API (we have a similar issue with software installers).
		// Currently we load everything in memory and those can be quite big.
		bp.Bytes, err = io.ReadAll(rc)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "reading bootstrap package %s from S3", pkgID)
		}
	}
	return &bp, nil
}

func (ds *Datastore) GetMDMAppleBootstrapPackageSummary(ctx context.Context, teamID uint) (*fleet.MDMAppleBootstrapPackageSummary, error) {
	// DEP hosts are included from the start (so they show as pending before they enroll). Manually
	// enrolled hosts are included only once Fleet has sent them the bootstrap package. Hosts with a
	// pending migration only count as pending if they'll get the package once they migrate.
	allowedDuringMigration, err := ds.bootstrapPackageAllowedDuringMigration(ctx, &teamID)
	if err != nil {
		return nil, err
	}

	stmt := `
          SELECT
              COUNT(IF(ncr.status = 'Acknowledged', 1, NULL)) AS installed,
              COUNT(IF(ncr.status = 'Error', 1, NULL)) AS failed,
              COUNT(IF((hmabp.skipped = 0 OR hmabp.skipped IS NULL) AND (? OR hda.mdm_migration_deadline IS NULL OR hda.mdm_migration_completed IS NOT NULL) AND (ncr.status IS NULL OR (ncr.status != 'Acknowledged' AND ncr.status != 'Error')), 1, NULL)) AS pending
          FROM
              hosts h
          LEFT JOIN host_mdm_apple_bootstrap_packages hmabp ON
              hmabp.host_uuid = h.uuid
          LEFT JOIN nano_command_results ncr ON
              ncr.command_uuid  = hmabp.command_uuid
		  LEFT JOIN host_dep_assignments hda ON
		      hda.host_id = h.id
          JOIN host_mdm hm ON
              hm.host_id = h.id
          WHERE
              (hm.installed_from_dep = 1 OR hmabp.host_uuid IS NOT NULL) AND COALESCE(h.team_id, 0) = ? AND h.platform = 'darwin'`

	var bp fleet.MDMAppleBootstrapPackageSummary
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &bp, stmt, allowedDuringMigration, teamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get bootstrap package summary")
	}
	return &bp, nil
}

func (ds *Datastore) RecordSkippedHostBootstrapPackage(ctx context.Context, hostUUID string) error {
	stmt := `INSERT INTO host_mdm_apple_bootstrap_packages (host_uuid, command_uuid, skipped) VALUES (?, NULL, 1)
        ON DUPLICATE KEY UPDATE skipped = 1, command_uuid = NULL`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID)
	return ctxerr.Wrap(ctx, err, "record skipped bootstrap package")
}

func (ds *Datastore) RecordHostBootstrapPackage(ctx context.Context, commandUUID string, hostUUID string) error {
	stmt := `INSERT INTO host_mdm_apple_bootstrap_packages (command_uuid, host_uuid, skipped) VALUES (?, ?, 0)
        ON DUPLICATE KEY UPDATE command_uuid = command_uuid, skipped = 0`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, commandUUID, hostUUID)
	return ctxerr.Wrap(ctx, err, "record bootstrap package command")
}

func (ds *Datastore) GetHostBootstrapPackageCommand(ctx context.Context, hostUUID string) (string, error) {
	var cmdUUID string
	err := sqlx.GetContext(ctx, ds.reader(ctx), &cmdUUID, `SELECT command_uuid FROM host_mdm_apple_bootstrap_packages WHERE host_uuid = ? AND skipped=0`, hostUUID)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", ctxerr.Wrap(ctx, notFound("HostMDMBootstrapPackage").WithName(hostUUID))
		}
		return "", ctxerr.Wrap(ctx, err, "get bootstrap package command")
	}
	return cmdUUID, nil
}

func (ds *Datastore) GetHostMDMMacOSSetup(ctx context.Context, hostID uint) (*fleet.HostMDMMacOSSetup, error) {
	// The join on host_mdm_apple_bootstrap_packages scopes this to hosts Fleet sent the package to,
	// whether they enrolled via DEP or manually.
	stmt := `
SELECT
    CASE
        WHEN ncr.status = 'Acknowledged' THEN ?
        WHEN ncr.status = 'Error' THEN ?
        ELSE ?
    END AS bootstrap_package_status,
    COALESCE(ncr.result, '') AS result,
		mabs.name AS bootstrap_package_name
FROM
    hosts h
JOIN host_mdm_apple_bootstrap_packages hmabp ON
    hmabp.host_uuid = h.uuid
LEFT JOIN nano_command_results ncr ON
    ncr.command_uuid = hmabp.command_uuid
JOIN mdm_apple_bootstrap_packages mabs ON
		COALESCE(h.team_id, 0) = mabs.team_id
WHERE
    h.id = ? AND hmabp.skipped = 0`

	args := []interface{}{fleet.MDMBootstrapPackageInstalled, fleet.MDMBootstrapPackageFailed, fleet.MDMBootstrapPackagePending, hostID}

	var dest fleet.HostMDMMacOSSetup
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, args...); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("HostMDMMacOSSetup").WithID(hostID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host mdm macos setup")
	}

	if dest.BootstrapPackageStatus == fleet.MDMBootstrapPackageFailed {
		decoded, err := mdm.DecodeCommandResults(dest.Result)
		if err != nil {
			dest.Detail = "Unable to decode command result"
		} else {
			dest.Detail = apple_mdm.FmtErrorChain(decoded.ErrorChain)
		}
	}
	return &dest, nil
}

func (ds *Datastore) GetMDMAppleBootstrapPackageMeta(ctx context.Context, teamID uint) (*fleet.MDMAppleBootstrapPackage, error) {
	stmt := "SELECT team_id, name, sha256, token, created_at, updated_at FROM mdm_apple_bootstrap_packages WHERE team_id = ?"
	var bp fleet.MDMAppleBootstrapPackage
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &bp, stmt, teamID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("BootstrapPackage").WithFleetID(teamID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get bootstrap package meta")
	}
	return &bp, nil
}

func (ds *Datastore) CleanupUnusedBootstrapPackages(ctx context.Context, pkgStore fleet.MDMBootstrapPackageStore, removeCreatedBefore time.Time) error {
	if pkgStore == nil {
		// no-op in this case, possible if not running with a Premium license or
		// configured S3 storage
		return nil
	}

	// get the list of bootstrap package hashes that are in use
	var shaIDs [][]byte
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &shaIDs, `SELECT DISTINCT sha256 FROM mdm_apple_bootstrap_packages`); err != nil {
		return ctxerr.Wrap(ctx, err, "get list of bootstrap packages in use")
	}
	var pkgIDs []string
	for _, sha := range shaIDs {
		pkgIDs = append(pkgIDs, hex.EncodeToString(sha))
	}

	_, err := pkgStore.Cleanup(ctx, pkgIDs, removeCreatedBefore)
	return ctxerr.Wrap(ctx, err, "cleanup unused bootstrap packages")
}

func (ds *Datastore) SetOrUpdateMDMAppleSetupAssistant(ctx context.Context, asst *fleet.MDMAppleSetupAssistant) (*fleet.MDMAppleSetupAssistant, error) {
	const stmt = `
		INSERT INTO
			mdm_apple_setup_assistants (team_id, global_or_team_id, name, profile)
		VALUES
			(?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			updated_at = IF(profile = VALUES(profile) AND name = VALUES(name), updated_at, CURRENT_TIMESTAMP),
			name = VALUES(name),
			profile = VALUES(profile)
`
	var globalOrTmID uint
	if asst.TeamID != nil {
		globalOrTmID = *asst.TeamID
	}
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, asst.TeamID, globalOrTmID, asst.Name, asst.Profile)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "upsert mdm apple setup assistant")
	}

	// TODO(mna): to improve, previously we only cleared the profile UUIDs if the
	// profile/name did change, but from tests it seems we can't rely on
	// insertOnDuplicateDidUpdate to handle this case properly (presumably
	// because the updated_at update condition is too complex?), so at the moment
	// this clears the profile uuids at all times, even if the profile did not
	// change.
	if insertOnDuplicateDidInsertOrUpdate(res) {
		// profile was updated, need to clear the profile uuids
		if err := ds.SetMDMAppleSetupAssistantProfileUUID(ctx, asst.TeamID, "", ""); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "clear mdm apple setup assistant profiles")
		}
	}

	// reload to return the proper timestamp and id
	return ds.getMDMAppleSetupAssistant(ctx, ds.writer(ctx), asst.TeamID)
}

func (ds *Datastore) SetMDMAppleSetupAssistantProfileUUID(ctx context.Context, teamID *uint, profileUUID, abmTokenOrgName string) error {
	const clearStmt = `
		DELETE FROM mdm_apple_setup_assistant_profiles
			WHERE setup_assistant_id = (
				SELECT
					id
				FROM
					mdm_apple_setup_assistants
				WHERE
					global_or_team_id = ?
			)`

	const upsertStmt = `
	INSERT INTO mdm_apple_setup_assistant_profiles (
		setup_assistant_id, abm_token_id, profile_uuid
	) (
		SELECT
			mas.id, abt.id, ?
		FROM
			mdm_apple_setup_assistants mas,
			abm_tokens abt
		WHERE
			mas.global_or_team_id = ? AND
			abt.organization_name = ? AND
			mas.id IS NOT NULL AND
			abt.id IS NOT NULL
	)
	ON DUPLICATE KEY UPDATE
		profile_uuid = VALUES(profile_uuid),
		tvos_profile_uuid = NULL
	`

	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID
	}

	if profileUUID == "" && abmTokenOrgName == "" {
		// delete all profile uuids for that team, regardless of ABM token
		_, err := ds.writer(ctx).ExecContext(ctx, clearStmt, globalOrTmID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete mdm apple setup assistant profiles")
		}
		return nil
	}

	_, err := ds.writer(ctx).ExecContext(ctx, upsertStmt, profileUUID, globalOrTmID, abmTokenOrgName)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm apple setup assistant profile uuid")
	}
	return nil
}

func (ds *Datastore) GetMDMAppleSetupAssistantProfileForABMToken(ctx context.Context, teamID *uint, abmTokenOrgName string) (string, time.Time, error) {
	// to preserve previous behavior, the updated_at we use is the one of the
	// setup assistant (what we refer to as "uploaded_at" in the API responses),
	// as the important signal is when the content of the setup assistant
	// changes.
	const stmt = `
	SELECT
		msap.profile_uuid,
		mas.updated_at
	FROM
		mdm_apple_setup_assistants mas
	INNER JOIN
		mdm_apple_setup_assistant_profiles msap ON mas.id = msap.setup_assistant_id
	INNER JOIN
		abm_tokens abt ON abt.id = msap.abm_token_id
	WHERE
		mas.global_or_team_id = ? AND
		abt.organization_name = ?
`
	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID
	}
	var asstProf struct {
		ProfileUUID string    `db:"profile_uuid"`
		UpdatedAt   time.Time `db:"updated_at"`
	}
	if err := sqlx.GetContext(ctx, ds.writer(ctx) /* needs to read recent writes */, &asstProf, stmt, globalOrTmID, abmTokenOrgName); err != nil {
		if err == sql.ErrNoRows {
			return "", time.Time{}, ctxerr.Wrap(ctx, notFound("MDMAppleSetupAssistant").WithID(globalOrTmID))
		}
		return "", time.Time{}, ctxerr.Wrap(ctx, err, "get mdm apple setup assistant")
	}
	return asstProf.ProfileUUID, asstProf.UpdatedAt, nil
}

func (ds *Datastore) GetMDMAppleSetupAssistant(ctx context.Context, teamID *uint) (*fleet.MDMAppleSetupAssistant, error) {
	return ds.getMDMAppleSetupAssistant(ctx, ds.reader(ctx), teamID)
}

func (ds *Datastore) getMDMAppleSetupAssistant(ctx context.Context, q sqlx.QueryerContext, teamID *uint) (*fleet.MDMAppleSetupAssistant, error) {
	const stmt = `
	SELECT
		id,
		team_id,
		name,
		profile,
		updated_at as uploaded_at
	FROM
		mdm_apple_setup_assistants
	WHERE global_or_team_id = ?`

	var asst fleet.MDMAppleSetupAssistant
	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID
	}
	if err := sqlx.GetContext(ctx, q, &asst, stmt, globalOrTmID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleSetupAssistant").WithID(globalOrTmID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm apple setup assistant")
	}
	return &asst, nil
}

func (ds *Datastore) DeleteMDMAppleSetupAssistant(ctx context.Context, teamID *uint) error {
	// this deletes the setup assistant for that team, and via foreign key
	// cascade also the profiles associated with it.
	const stmt = `
		DELETE FROM mdm_apple_setup_assistants
		WHERE global_or_team_id = ?`

	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID
	}
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, globalOrTmID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete mdm apple setup assistant")
	}
	return nil
}

func (ds *Datastore) ListMDMAppleDEPSerialsInTeam(ctx context.Context, teamID *uint) ([]string, error) {
	var args []any
	teamCond := `h.team_id IS NULL`
	if teamID != nil {
		teamCond = `h.team_id = ?`
		args = append(args, *teamID)
	}

	stmt := fmt.Sprintf(`
SELECT
	h.hardware_serial
FROM
	hosts h
	JOIN host_dep_assignments hda ON hda.host_id = h.id
WHERE
	h.hardware_serial != '' AND
	-- team_id condition
	%s AND
	hda.deleted_at IS NULL
`, teamCond)

	var serials []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &serials, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list mdm apple dep serials")
	}
	return serials, nil
}

func (ds *Datastore) ListMDMAppleDEPSerialsInHostIDs(ctx context.Context, hostIDs []uint) ([]string, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}

	stmt := `
SELECT
	h.hardware_serial
FROM
	hosts h
	JOIN host_dep_assignments hda ON hda.host_id = h.id
WHERE
	h.hardware_serial != '' AND
	h.id IN (?) AND
	hda.deleted_at IS NULL
`

	var serials []string
	if err := common_mysql.BatchProcessSimple(hostIDs, hostIDsFanoutBatchSize, func(batch []uint) error {
		inStmt, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "prepare statement arguments")
		}
		var batchSerials []string
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batchSerials, inStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "list mdm apple dep serials")
		}
		serials = append(serials, batchSerials...)
		return nil
	}); err != nil {
		return nil, err
	}
	return serials, nil
}

func (ds *Datastore) SetMDMAppleDefaultSetupAssistantProfileUUID(ctx context.Context, teamID *uint, profileUUID, abmTokenOrgName string) error {
	const clearStmt = `
		DELETE FROM mdm_apple_default_setup_assistants
			WHERE global_or_team_id = ?`

	const upsertStmt = `
		INSERT INTO
			mdm_apple_default_setup_assistants (team_id, global_or_team_id, profile_uuid, abm_token_id)
		SELECT
			?, ?, ?, abt.id
		FROM
			abm_tokens abt
		WHERE
			abt.organization_name = ?
		ON DUPLICATE KEY UPDATE
			profile_uuid = VALUES(profile_uuid),
			tvos_profile_uuid = NULL
`
	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID
	}

	if profileUUID == "" && abmTokenOrgName == "" {
		// delete all profile uuids for that team, regardless of ABM token
		_, err := ds.writer(ctx).ExecContext(ctx, clearStmt, globalOrTmID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete mdm apple default setup assistant")
		}
		return nil
	}

	// upsert the profile uuid for the provided token
	_, err := ds.writer(ctx).ExecContext(ctx, upsertStmt, teamID, globalOrTmID, profileUUID, abmTokenOrgName)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "upsert mdm apple default setup assistant")
	}
	return nil
}

const (
	tvOSProfileDefaultRowSubquery = `
		SELECT mad.id
		FROM mdm_apple_default_setup_assistants mad
		INNER JOIN abm_tokens abt ON mad.abm_token_id = abt.id
		WHERE mad.global_or_team_id = ? AND abt.organization_name = ?`
	tvOSProfileCustomRowSubquery = `
		SELECT msap.id
		FROM mdm_apple_setup_assistant_profiles msap
		INNER JOIN mdm_apple_setup_assistants mas ON mas.id = msap.setup_assistant_id
		INNER JOIN abm_tokens abt ON abt.id = msap.abm_token_id
		WHERE mas.global_or_team_id = ? AND abt.organization_name = ?`
)

func tvOSProfileUUIDTableAndSubquery(custom bool) (table, subquery string) {
	if custom {
		return "mdm_apple_setup_assistant_profiles", tvOSProfileCustomRowSubquery
	}
	return "mdm_apple_default_setup_assistants", tvOSProfileDefaultRowSubquery
}

func (ds *Datastore) GetMDMAppleSetupAssistantTvOSProfileUUID(ctx context.Context, teamID *uint, custom bool, abmTokenOrgName string) (*string, error) {
	table, subquery := tvOSProfileUUIDTableAndSubquery(custom)
	stmt := fmt.Sprintf(`SELECT tvos_profile_uuid FROM %s WHERE id = (%s)`, table, subquery)

	var profileUUID *string
	err := sqlx.GetContext(ctx, ds.writer(ctx) /* needs to read recent writes */, &profileUUID, stmt, ptr.ValOrZero(teamID), abmTokenOrgName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleSetupAssistantProfile").WithID(ptr.ValOrZero(teamID)))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm apple setup assistant tvos profile uuid")
	}
	return profileUUID, nil
}

func (ds *Datastore) SetMDMAppleSetupAssistantTvOSProfileUUID(ctx context.Context, teamID *uint, custom bool, mainProfileUUID, tvOSProfileUUID, abmTokenOrgName string) error {
	table, subquery := tvOSProfileUUIDTableAndSubquery(custom)
	// MySQL can't update a table it selects from in a subquery, hence the derived table.
	stmt := fmt.Sprintf(`UPDATE %s SET tvos_profile_uuid = ? WHERE id = (SELECT id FROM (%s) t) AND profile_uuid = ?`, table, subquery)

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, tvOSProfileUUID, ptr.ValOrZero(teamID), abmTokenOrgName, mainProfileUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set mdm apple setup assistant tvos profile uuid")
	}
	return nil
}

func (ds *Datastore) GetMDMAppleDefaultSetupAssistant(ctx context.Context, teamID *uint, abmTokenOrgName string) (profileUUID string, updatedAt time.Time, err error) {
	const stmt = `
	SELECT
		mad.profile_uuid,
		mad.updated_at
	FROM
		mdm_apple_default_setup_assistants mad
	INNER JOIN
		abm_tokens abt ON mad.abm_token_id = abt.id
	WHERE
		mad.global_or_team_id = ? AND
		abt.organization_name = ?
	`

	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID
	}
	var asstProf struct {
		ProfileUUID string    `db:"profile_uuid"`
		UpdatedAt   time.Time `db:"updated_at"`
	}
	if err := sqlx.GetContext(ctx, ds.writer(ctx) /* needs to read recent writes */, &asstProf, stmt, globalOrTmID, abmTokenOrgName); err != nil {
		if err == sql.ErrNoRows {
			return "", time.Time{}, ctxerr.Wrap(ctx, notFound("MDMAppleDefaultSetupAssistant").WithID(globalOrTmID))
		}
		return "", time.Time{}, ctxerr.Wrap(ctx, err, "get mdm apple default setup assistant")
	}
	return asstProf.ProfileUUID, asstProf.UpdatedAt, nil
}

func (ds *Datastore) UpdateHostDEPAssignProfileResponses(ctx context.Context, payload *godep.ProfileResponse, abmTokenID uint) error {
	return ds.updateHostDEPAssignProfileResponses(ctx, payload, &abmTokenID)
}

func (ds *Datastore) UpdateHostDEPAssignProfileResponsesSameABM(ctx context.Context, payload *godep.ProfileResponse) error {
	return ds.updateHostDEPAssignProfileResponses(ctx, payload, nil)
}

func (ds *Datastore) updateHostDEPAssignProfileResponses(ctx context.Context, payload *godep.ProfileResponse, abmTokenID *uint) error {
	if payload == nil {
		// caller should ensure this does not happen
		ds.logger.DebugContext(ctx, "update host dep assign profiles responses received nil payload")
		return nil
	}

	// we expect all devices to success so pre-allocate just the success slice
	success := make([]string, 0, len(payload.Devices))
	var (
		notAccessible []string
		failed        []string
		throttled     []string
	)

	for serial, status := range payload.Devices {
		switch status {
		case string(fleet.DEPAssignProfileResponseSuccess):
			success = append(success, serial)
		case string(fleet.DEPAssignProfileResponseNotAccessible):
			notAccessible = append(notAccessible, serial)
		case string(fleet.DEPAssignProfileResponseFailed):
			failed = append(failed, serial)
		case string(fleet.DEPAssignProfileResponseThrottled):
			throttled = append(throttled, serial)
		default:
			// this should never happen unless Apple changes the response format, so we log it for
			// future debugging
			ds.logger.DebugContext(ctx, "unrecognized assign profile response", "serial", serial, "status", status)
		}
	}

	// Without a wait from Apple, throttled hosts fall back to depThrottledCooldownPeriod.
	var throttledRetryAfterSeconds *int64
	if payload.RetryAfterSeconds > 0 {
		throttledRetryAfterSeconds = new(min(int64(payload.RetryAfterSeconds), int64(depThrottledMaxRetryAfter.Seconds())))
		if int64(payload.RetryAfterSeconds) > *throttledRetryAfterSeconds {
			ds.logger.WarnContext(ctx, "capping Apple's retry_after_seconds for throttled profile assignments",
				"retry_after_seconds", payload.RetryAfterSeconds, "capped_to", *throttledRetryAfterSeconds)
		}
	}

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, success,
			string(fleet.DEPAssignProfileResponseSuccess), abmTokenID, nil); err != nil {
			return err
		}
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, notAccessible,
			string(fleet.DEPAssignProfileResponseNotAccessible), abmTokenID, nil); err != nil {
			return err
		}
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, failed,
			string(fleet.DEPAssignProfileResponseFailed), abmTokenID, nil); err != nil {
			return err
		}
		if err := updateHostDEPAssignProfileResponses(ctx, tx, ds.logger, payload.ProfileUUID, throttled,
			string(fleet.DEPAssignProfileResponseThrottled), abmTokenID, throttledRetryAfterSeconds); err != nil {
			return err
		}
		return nil
	})
}

func updateHostDEPAssignProfileResponses(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, profileUUID string, serials []string,
	status string, abmTokenID *uint, retryAfterSeconds *int64,
) error {
	if len(serials) == 0 {
		return nil
	}

	setABMTokenID := ""
	if abmTokenID != nil {
		setABMTokenID = "abm_token_id = ?," //nolint:gosec // G101 false positive
	}
	stmt := fmt.Sprintf(`
UPDATE
	host_dep_assignments
JOIN
	hosts ON id = host_id
SET
	%s
	profile_uuid = ?,
	assign_profile_response = ?,
	response_updated_at = CURRENT_TIMESTAMP,
	throttled_retry_after = DATE_ADD(CURRENT_TIMESTAMP, INTERVAL ? SECOND),
	retry_job_id = 0
WHERE
	hosts.hardware_serial IN (?)
`, setABMTokenID)
	var args []interface{}
	var err error
	if abmTokenID != nil {
		stmt, args, err = sqlx.In(stmt, abmTokenID, profileUUID, status, retryAfterSeconds, serials)
	} else {
		stmt, args, err = sqlx.In(stmt, profileUUID, status, retryAfterSeconds, serials)
	}
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare statement arguments")
	}
	res, err := tx.ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update host dep assignments")
	}

	n, _ := res.RowsAffected()
	attrs := []any{"profile_uuid", profileUUID, "status", status, "devices", n, "serials", fmt.Sprintf("%s", serials), "abm_token_id", abmTokenID}
	if retryAfterSeconds != nil {
		attrs = append(attrs, "retry_after_seconds", *retryAfterSeconds)
	}
	logger.InfoContext(ctx, "update host dep assign profile responses", attrs...)

	return nil
}

// depFailedCooldownPeriod is the waiting period following a failed DEP assign profile request for a host.
const (
	depFailedCooldownPeriod    = 1 * time.Hour // TODO: Make this a test config option?
	depThrottledCooldownPeriod = 24 * time.Hour
	// depThrottledMaxRetryAfter caps Apple's retry_after_seconds so that a bad value can't keep a
	// host from being assigned for longer than this.
	depThrottledMaxRetryAfter = 7 * 24 * time.Hour
)

func (ds *Datastore) ScreenDEPAssignProfileSerialsForCooldown(ctx context.Context, serials []string) (skipSerialsByOrgName map[string][]string, serialsByOrgName map[string][]string, err error) {
	if len(serials) == 0 {
		return skipSerialsByOrgName, serialsByOrgName, nil
	}

	stmt := `
SELECT
	CASE WHEN (assign_profile_response = ? AND (response_updated_at > DATE_SUB(NOW(), INTERVAL ? SECOND) OR retry_job_id != 0)) OR
	(assign_profile_response = ? AND (COALESCE(throttled_retry_after, DATE_ADD(response_updated_at, INTERVAL ? SECOND)) > NOW() OR retry_job_id != 0)) THEN
		'skip'
	ELSE
		'assign'
	END AS status,
	h.hardware_serial,
	abm.organization_name
FROM
	host_dep_assignments hda
	JOIN hosts h ON h.id = hda.host_id
	JOIN abm_tokens abm ON abm.id = hda.abm_token_id
WHERE
	h.hardware_serial IN (?)
`

	stmt, args, err := sqlx.In(stmt, string(fleet.DEPAssignProfileResponseFailed), depFailedCooldownPeriod.Seconds(), string(fleet.DEPAssignProfileResponseThrottled), depThrottledCooldownPeriod.Seconds(), serials)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "screen dep serials: prepare statement arguments")
	}

	var rows []struct {
		Status         string `db:"status"`
		HardwareSerial string `db:"hardware_serial"`
		ABMOrgName     string `db:"organization_name"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "screen dep serials: get rows")
	}

	serialsByOrgName = make(map[string][]string)
	skipSerialsByOrgName = make(map[string][]string)

	for _, r := range rows {
		switch r.Status {
		case "assign":
			serialsByOrgName[r.ABMOrgName] = append(serialsByOrgName[r.ABMOrgName], r.HardwareSerial)
		case "skip":
			skipSerialsByOrgName[r.ABMOrgName] = append(skipSerialsByOrgName[r.ABMOrgName], r.HardwareSerial)
		default:
			return nil, nil, ctxerr.New(ctx, fmt.Sprintf("screen dep serials: %s unrecognized status: %s", r.HardwareSerial, r.Status))
		}
	}

	var totalProcessed int
	for _, serials := range skipSerialsByOrgName {
		totalProcessed += len(serials)
	}
	for _, serials := range serialsByOrgName {
		totalProcessed += len(serials)
	}
	if totalProcessed != len(serials) {
		ds.logger.WarnContext(ctx, fmt.Sprintf("screen dep serials: expected to process %d serials but processed %d", len(serials), totalProcessed))
	}

	return skipSerialsByOrgName, serialsByOrgName, nil
}

func (ds *Datastore) GetDEPAssignProfileExpiredCooldowns(ctx context.Context) (map[uint][]string, error) {
	const stmt = `
SELECT
	COALESCE(team_id, 0) AS team_id,
	h.hardware_serial
FROM
	host_dep_assignments
	JOIN hosts h ON h.id = host_id
	LEFT JOIN jobs j ON j.id = retry_job_id
WHERE
	(assign_profile_response = ?
	AND(retry_job_id = 0 OR j.state = ?)
	AND(response_updated_at IS NULL
		OR response_updated_at <= DATE_SUB(NOW(), INTERVAL ? SECOND))
) OR (assign_profile_response = ?
	AND(retry_job_id = 0 OR j.state = ?)
	AND(response_updated_at IS NULL
		OR COALESCE(throttled_retry_after, DATE_ADD(response_updated_at, INTERVAL ? SECOND)) <= NOW()))
ORDER BY response_updated_at ASC
LIMIT ?`

	var rows []struct {
		TeamID         uint   `db:"team_id"`
		HardwareSerial string `db:"hardware_serial"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, string(fleet.DEPAssignProfileResponseFailed), string(fleet.JobStateFailure), depFailedCooldownPeriod.Seconds(), string(fleet.DEPAssignProfileResponseThrottled), string(fleet.JobStateFailure), depThrottledCooldownPeriod.Seconds(), apple_mdm.DEPSyncLimit); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host dep assign profile expired cooldowns")
	}

	serialsByTeamID := make(map[uint][]string, len(rows))
	for _, r := range rows {
		serialsByTeamID[r.TeamID] = append(serialsByTeamID[r.TeamID], r.HardwareSerial)
	}
	return serialsByTeamID, nil
}

func (ds *Datastore) UpdateDEPAssignProfileRetryPending(ctx context.Context, jobID uint, serials []string) error {
	if len(serials) == 0 {
		return nil
	}

	stmt := `
UPDATE
	host_dep_assignments
JOIN
	hosts ON id = host_id
SET
	retry_job_id = ?
WHERE
	hosts.hardware_serial IN (?)`

	stmt, args, err := sqlx.In(stmt, jobID, serials)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare statement arguments")
	}

	res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "update dep assign profile retry pending")
	}

	n, _ := res.RowsAffected()
	ds.logger.InfoContext(ctx, "update dep assign profile retry pending", "job_id", jobID, "devices", n, "serials", fmt.Sprintf("%s", serials))

	return nil
}

func (ds *Datastore) MDMResetEnrollment(ctx context.Context, hostUUID string, scepRenewalInProgress bool) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var hosts []fleet.Host
		err := sqlx.SelectContext(
			ctx, tx, &hosts,
			`SELECT id, platform, team_id FROM hosts WHERE uuid = ?`, hostUUID,
		)
		switch {
		case err != nil:
			return ctxerr.Wrap(ctx, err, "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) == 0:
			return ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID), "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) > 1:
			// This shouldn't happen, but if it does, we log the IDs of the hosts
			// with the same UUID for debugging purposes.
			ids := make([]uint, len(hosts))
			for _, host := range hosts {
				ids = append(ids, host.ID)
			}
			ds.logger.InfoContext(ctx, "multiple hosts found with the same uuid", "host_ids", fmt.Sprintf("%v", ids))
		}
		host := hosts[0]

		if !fleet.ClassicMDMSupported(host.Platform) {
			return ctxerr.Errorf(ctx, "unsupported host platform: %q", host.Platform)
		}

		// ! Heavily consider putting methods above this check, so they always run on MDM renewals and not only fresh/re-enrollments
		// ! It's a place easy for bugs to occur due to resets etc.
		if scepRenewalInProgress {
			// FIXME: We need to revisit this flow. Short-circuiting in random places means it is
			// much more difficult to reason about the state of the host. We should try instead
			// to centralize the flow control in the lifecycle methods.
			ds.logger.InfoContext(ctx, "host lifecycle action received for a SCEP renewal in process, skipping additional reset actions", "host_uuid", hostUUID)
			return nil
		}

		// Reconcile host_emails and host_scim_users sourced from mdm_idp_accounts.
		//
		// Note that we aren't deleting the mdm_idp_accounts themselves, just prior associations
		// for the host. This ensures that hosts that reenroll their emails up-to-date.
		switch host.Platform {
		case "darwin", "ios", "ipados", "tvos":
			idp, err := reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, host.ID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_emails sourced from mdm_idp_accounts")
			}
			// An IdP username set by an admin is kept by the reconcile above, so keep the
			// SCIM link derived from it too: there is no IdP account to rebuild it from.
			// Without either, drop the link so a host re-enrolled without SSO doesn't keep
			// showing its previous user.
			keepManualLink := false
			if idp == nil {
				if err := sqlx.GetContext(ctx, tx, &keepManualLink,
					`SELECT EXISTS (SELECT 1 FROM host_emails WHERE host_id = ? AND source = ?)`,
					host.ID, fleet.DeviceMappingIDP); err != nil {
					return ctxerr.Wrap(ctx, err, "checking for manually set idp mapping")
				}
			}
			if !keepManualLink {
				if _, err := tx.ExecContext(ctx, `DELETE FROM host_scim_user WHERE host_id = ?`, host.ID); err != nil {
					return ctxerr.Wrap(ctx, err, "resetting host_scim_users")
				}
				if err := maybeAssociateHostMDMIdPWithScimUser(ctx, tx, ds.logger, host.ID, idp); err != nil {
					return ctxerr.Wrap(ctx, err, "re-associating host with scim user from mdm idp account")
				}
			}
		}

		// Deleting profiles from this table will cause all profiles to
		// be re-delivered on the next cron run.
		if err := ds.deleteMDMOSCustomSettingsForHost(ctx, tx, hostUUID, host.Platform); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting profiles status")
		}

		// A (re-)enrolling device gets the fleetd profile re-delivered, which mints
		// a fresh one-time enroll secret; any secret minted for the previous
		// enrollment must not remain usable.
		if err := deleteHostOneTimeEnrollSecrets(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting one-time enroll secrets")
		}

		// Delete any stored disk encryption keys. This covers cases
		// where hosts re-enroll without sending a CheckOut message
		// first, for example:
		//
		// - IT admin wiping the host locally
		// - Host restoring from a back-up
		//
		// This also means that somebody running `sudo profiles renew
		// --type enrollment` will report disk encryption as "pending"
		// for a short period of time.
		_, err = tx.ExecContext(ctx, `
                    DELETE FROM host_disk_encryption_keys
                    WHERE host_id = ?`, host.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resetting disk encryption key information for host")
		}

		// Clear MDM-delivered certs for the same re-enroll-without-CheckOut
		// cases (local wipe, restore from backup, manual MDM profile removal).
		if err := softDeleteMDMHostCertsDB(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting mdm host certificates for host")
		}

		if err := deleteHostMDMProfileOptIns(ctx, tx, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting host_mdm_profile_opt_ins for host")
		}

		// Do platform-specific cleanup.
		switch host.Platform {
		case "ios", "ipados", "tvos":
			// Clear refetch commands for iOS, iPadOS and tvOS hosts.
			// FIXME: Do we care about wipe/lock commands? How can we consolidate this with host deletion? See https://github.com/fleetdm/fleet/pull/29283/files#r2098735905
			_, err = tx.ExecContext(ctx, `
					DELETE FROM host_mdm_commands
					WHERE host_id = ? AND instr(command_type, ?)`, host.ID, fleet.RefetchBaseCommandUUIDPrefix)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_mdm_commands for host")
			}

		case "darwin":
			// Deleting the matching entry on this table will cause
			// the aggregate report to show this host as 'pending' to
			// install the bootstrap package.
			_, err = tx.ExecContext(ctx, `DELETE FROM host_mdm_apple_bootstrap_packages WHERE host_uuid = ?`, hostUUID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting host_mdm_apple_bootstrap_packages")
			}

			_, err = tx.ExecContext(
				ctx,
				"UPDATE nano_enrollments SET hardware_attested = false WHERE id = ?",
				hostUUID,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "resetting hardware_attested")
			}

			// Soft-delete the recovery lock password: Apple wipes the device-side recovery lock
			// whenever the MDM profile is removed, and any subsequent Authenticate means the
			// device went through an unenroll/re-enroll (or wipe/restore). Also unsticks rows
			// whose SetRecoveryLock command was abandoned by nanomdm's ClearQueue (same
			// Authenticate fires both cleanups). Table is keyed by host_uuid.
			if err := softDeleteHostRecoveryLockPassword(ctx, tx, hostUUID); err != nil {
				return err
			}

			// Same reasoning for the managed local account password, as recovery lock password, which shares the escrow model
			if err := softDeleteManagedLocalAccountPasswordDB(ctx, tx, hostUUID); err != nil {
				return err
			}
		}

		// reset the enrolled_from_migration value. We only get to this
		// stage if the host is enrolling with Fleet, SCEP renewals are
		// short-circuited before this. Not filtered on enabled: nanomdm
		// disables the enrollment on Authenticate until its TokenUpdate.
		_, err = tx.ExecContext(
			ctx,
			"UPDATE nano_enrollments SET enrolled_from_migration = 0 WHERE id = ?",
			hostUUID,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "setting enrolled_from_migration")
		}
		_, err = tx.ExecContext(
			ctx,
			`UPDATE nano_devices SET platform = ?, enroll_team_id = ? WHERE id = ?`,
			host.Platform, host.TeamID, hostUUID,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "setting platform and enroll_team_id")
		}

		return nil
	})
}

func (ds *Datastore) ClearHostEnrolledFromMigration(ctx context.Context, hostUUID string) error {
	const stmt = `
UPDATE nano_enrollments
SET enrolled_from_migration = 0
WHERE id = ? AND enabled = 1 AND enrolled_from_migration = 1`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "resetting enrolled_from_migration value")
	}
	return nil
}

// MDMLockCleanupMinutes is the minimum number of minutes that must have elapsed
// since unlock_ref was set before CleanAppleMDMLock will clear the lock state.
// This prevents the trailing Idle check-in (sent by the device right after
// acknowledging the lock command) from prematurely clearing the lock state.
const MDMLockCleanupMinutes = 1

func (ds *Datastore) CleanAppleMDMLock(ctx context.Context, hostUUID string) error {
	stmt := fmt.Sprintf(`
UPDATE host_mdm_actions hma
JOIN hosts h ON hma.host_id = h.id
SET hma.unlock_ref = NULL,
    hma.lock_ref = NULL,
    hma.unlock_pin = NULL
WHERE h.uuid = ? AND (
	(hma.unlock_ref IS NOT NULL AND hma.unlock_pin IS NOT NULL AND h.platform = 'darwin'
		AND (STR_TO_DATE(hma.unlock_ref, '%%Y-%%m-%%d %%H:%%i:%%s') IS NULL
			OR STR_TO_DATE(hma.unlock_ref, '%%Y-%%m-%%d %%H:%%i:%%s') <= UTC_TIMESTAMP() - INTERVAL %d MINUTE))
	OR (hma.unlock_ref IS NOT NULL AND (h.platform = 'ios' OR h.platform = 'ipados'))
)`, MDMLockCleanupMinutes)

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up macOS lock")
	}

	return nil
}

func (ds *Datastore) batchSetMDMAppleDeclarations(ctx context.Context, tx sqlx.ExtContext, tmID *uint,
	incomingDeclarations []*fleet.MDMAppleDeclaration, profilesVariablesByIdentifier []fleet.MDMProfileIdentifierFleetVariables,
) (updatedDB bool, rollupHostUUIDs []string, err error) {
	// First, build a list of names (which are usually filenames) for the incoming declarations.
	// We will keep the existing ones if there's a match and no change.
	// At the same time, index the incoming declarations keyed by name for ease of processing.
	incomingNames := make([]string, len(incomingDeclarations))
	incomingDeclarationsMap := make(map[string]*fleet.MDMAppleDeclaration, len(incomingDeclarations))
	for i, p := range incomingDeclarations {
		name := strings.ToLower(p.Name)
		incomingNames[i] = name
		incomingDeclarationsMap[name] = p
	}

	teamIDOrZero := ds.teamIDPtrToUint(tmID)
	existingDecls, err := ds.getExistingDeclarations(ctx, tx, incomingNames, teamIDOrZero)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "load existing declarations")
	}

	// figure out which declarations we should not delete, and put those into keepNames list
	keepNames := make([]string, 0, len(existingDecls)+len(fleetmdm.ListFleetReservedMacOSDeclarationNames()))
	for _, p := range existingDecls {
		if newP := incomingDeclarationsMap[strings.ToLower(p.Name)]; newP != nil {
			keepNames = append(keepNames, p.Name)
			newP.DeclarationUUID = p.DeclarationUUID
		}
	}
	keepNames = append(keepNames, fleetmdm.ListFleetReservedMacOSDeclarationNames()...)

	deletedDeclUUIDs, deletedDeclarations, err := ds.deleteObsoleteDeclarations(ctx, tx, keepNames, teamIDOrZero)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "delete obsolete declarations")
	}
	if len(deletedDeclUUIDs) > 0 {
		// cancel installs of the deleted declarations immediately
		if rollupHostUUIDs, err = cancelAppleHostInstallsForDeletedMDMDeclarations(ctx, tx, deletedDeclUUIDs); err != nil {
			return false, nil, ctxerr.Wrap(ctx, err, "cancel installs of deleted declarations")
		}
	}

	insertedOrUpdatedDeclarations, err := ds.insertOrUpdateDeclarations(ctx, tx, incomingDeclarations, teamIDOrZero)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "insert/update declarations")
	}

	updatedLabels, err := ds.updateDeclarationsLabelAssociations(ctx, tx, incomingDeclarationsMap, teamIDOrZero)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "update declaration label associations")
	}

	updatedVars, err := ds.updateDeclarationsVariableAssociations(ctx, tx, incomingDeclarationsMap, teamIDOrZero, profilesVariablesByIdentifier)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "update declaration variable associations")
	}

	updatedAssets, err := ds.updateDeclarationsAssetAssociations(ctx, tx, incomingDeclarationsMap, teamIDOrZero)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "update declaration asset associations")
	}

	updatedActivations, err := batchSetDeclarationActivationsDB(ctx, tx, incomingDeclarations, teamIDOrZero)
	if err != nil {
		return false, nil, ctxerr.Wrap(ctx, err, "update declaration activations")
	}

	return deletedDeclarations || insertedOrUpdatedDeclarations || updatedLabels || updatedVars || updatedAssets ||
		updatedActivations, rollupHostUUIDs, nil
}

// updateDeclarationsAssetAssociations reconciles mdm_apple_declaration_asset_references
// for the incoming declarations: it inserts the asset references resolved on
// each declaration and removes any that are no longer present.
func (ds *Datastore) updateDeclarationsAssetAssociations(ctx context.Context, tx sqlx.ExtContext,
	incomingDeclarationsMap map[string]*fleet.MDMAppleDeclaration, teamID uint,
) (updatedDB bool, err error) {
	if len(incomingDeclarationsMap) == 0 {
		return false, nil
	}

	incomingNames := make([]string, 0, len(incomingDeclarationsMap))
	for _, p := range incomingDeclarationsMap {
		incomingNames = append(incomingNames, p.Name)
	}

	// Reload declarations by name to get their (possibly newly generated) UUIDs.
	currentDecls, err := ds.getExistingDeclarations(ctx, tx, incomingNames, teamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "load declarations for asset associations")
	}

	for _, decl := range currentDecls {
		incoming := incomingDeclarationsMap[strings.ToLower(decl.Name)]
		if incoming == nil {
			continue
		}

		updated, err := setMDMAppleDeclarationAssetReferencesDB(ctx, tx, decl.DeclarationUUID, incoming.AssetReferenceUUIDs)
		if err != nil {
			return false, err
		}
		updatedDB = updatedDB || updated
	}

	return updatedDB, nil
}

func (ds *Datastore) updateDeclarationsLabelAssociations(ctx context.Context, tx sqlx.ExtContext,
	incomingDeclarationsMap map[string]*fleet.MDMAppleDeclaration, teamID uint,
) (updatedDB bool, err error) {
	var incomingLabels []fleet.ConfigurationProfileLabel
	var declWithoutLabels []string
	if len(incomingDeclarationsMap) > 0 {
		incomingNames := make([]string, 0, len(incomingDeclarationsMap))
		for _, p := range incomingDeclarationsMap {
			incomingNames = append(incomingNames, p.Name)
		}

		// load current declarations (again) that match the incoming declarations by name to grab their uuids
		// this is an easy way to grab the identifiers for both the existing declarations and the new ones we generated.
		//
		// TODO(roberto): if we're a bit careful, we can harvest this
		// information without this extra request in the previous DB
		// calls. Due to time constraints, I'm leaving that
		// optimization for a later iteration.
		newlyInsertedDecls, err := ds.getExistingDeclarations(ctx, tx, incomingNames, teamID)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "load newly inserted declarations")
		}

		for _, newlyInsertedDecl := range newlyInsertedDecls {
			incomingDecl, ok := incomingDeclarationsMap[strings.ToLower(newlyInsertedDecl.Name)]
			if !ok {
				return false, ctxerr.Errorf(ctx, "declaration %q is in the database but was not incoming",
					newlyInsertedDecl.Name)
			}

			var declHasLabel bool
			for _, label := range incomingDecl.LabelsIncludeAll {
				label.ProfileUUID = newlyInsertedDecl.DeclarationUUID
				label.Exclude = false
				label.RequireAll = true
				incomingLabels = append(incomingLabels, label)
				declHasLabel = true
			}
			for _, label := range incomingDecl.LabelsIncludeAny {
				label.ProfileUUID = newlyInsertedDecl.DeclarationUUID
				label.Exclude = false
				label.RequireAll = false
				incomingLabels = append(incomingLabels, label)
				declHasLabel = true
			}
			for _, label := range incomingDecl.LabelsExcludeAny {
				label.ProfileUUID = newlyInsertedDecl.DeclarationUUID
				label.Exclude = true
				label.RequireAll = false
				incomingLabels = append(incomingLabels, label)
				declHasLabel = true
			}
			if !declHasLabel {
				declWithoutLabels = append(declWithoutLabels, newlyInsertedDecl.DeclarationUUID)
			}
		}
	}

	if updatedDB, err = batchSetDeclarationLabelAssociationsDB(ctx, tx,
		incomingLabels, declWithoutLabels); err != nil {
		return false, ctxerr.Wrap(ctx, err, "inserting apple declaration label associations")
	}
	return updatedDB, err
}

func (ds *Datastore) updateDeclarationsVariableAssociations(ctx context.Context, tx sqlx.ExtContext,
	incomingDeclarationsMap map[string]*fleet.MDMAppleDeclaration, teamID uint,
	profilesVariablesByIdentifier []fleet.MDMProfileIdentifierFleetVariables,
) (updatedDB bool, err error) {
	if len(incomingDeclarationsMap) == 0 {
		return false, nil
	}

	incomingNames := make([]string, 0, len(incomingDeclarationsMap))
	for _, p := range incomingDeclarationsMap {
		incomingNames = append(incomingNames, p.Name)
	}

	// Load declaration UUIDs by name (same approach as updateDeclarationsLabelAssociations)
	currentDecls, err := ds.getExistingDeclarations(ctx, tx, incomingNames, teamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "load declarations for variable associations")
	}

	// Build a map from identifier to variables, filtering for declaration entries only
	varsByIdentifier := make(map[string][]fleet.FleetVarName, len(profilesVariablesByIdentifier))
	for _, pv := range profilesVariablesByIdentifier {
		if name, ok := strings.CutPrefix(pv.Identifier, fleet.MDMAppleDeclarationUUIDPrefix); ok {
			varsByIdentifier[name] = pv.FleetVariables
		}
	}

	// Map declaration UUIDs to their variables, including declarations without
	// variables so stale associations get cleared.
	var profilesVarsToUpsert []fleet.MDMProfileUUIDFleetVariables
	for _, decl := range currentDecls {
		vars := varsByIdentifier[decl.Identifier]
		profilesVarsToUpsert = append(profilesVarsToUpsert, fleet.MDMProfileUUIDFleetVariables{
			ProfileUUID:    decl.DeclarationUUID,
			FleetVariables: vars,
		})
	}

	if len(profilesVarsToUpsert) > 0 {
		if updatedDB, err = batchSetProfileVariableAssociationsDB(ctx, tx, profilesVarsToUpsert, "darwin", true); err != nil {
			return false, ctxerr.Wrap(ctx, err, "inserting declaration variable associations")
		}
	}

	return updatedDB, nil
}

func (ds *Datastore) insertOrUpdateDeclarations(ctx context.Context, tx sqlx.ExtContext, incomingDeclarations []*fleet.MDMAppleDeclaration,
	teamID uint,
) (updatedDB bool, err error) {
	const insertStmt = `
INSERT INTO mdm_apple_declarations (
	declaration_uuid,
	identifier,
	name,
	description,
	raw_json,
	scope,
	secrets_updated_at,
	uploaded_at,
	team_id,
	hidden
)
VALUES (
	?,?,?,?,?,?,?,NOW(6),?,?
)
ON DUPLICATE KEY UPDATE
  uploaded_at = IF(raw_json = VALUES(raw_json) AND IFNULL(secrets_updated_at = VALUES(secrets_updated_at), TRUE), uploaded_at, NOW(6)),
  secrets_updated_at = VALUES(secrets_updated_at),
  name = VALUES(name),
  description = VALUES(description),
  identifier = VALUES(identifier),
  scope = VALUES(scope),
  raw_json = VALUES(raw_json),
  hidden = VALUES(hidden)
`

	updatedDeclarationUUIDs := make([]string, 0, len(incomingDeclarations))
	for _, d := range incomingDeclarations {
		declUUID := fleet.MDMAppleDeclarationUUIDPrefix + uuid.NewString()
		// Scope defaults to System
		scope := d.Scope
		if scope == "" {
			scope = fleet.PayloadScopeSystem
		}
		var result sql.Result
		if result, err = tx.ExecContext(ctx, insertStmt,
			declUUID,
			d.Identifier,
			d.Name,
			d.Description,
			d.RawJSON,
			scope,
			d.SecretsUpdatedAt,
			teamID,
			d.Hidden); err != nil {
			return false, ctxerr.Wrapf(ctx, err, "insert new/edited declaration with identifier %q", d.Identifier)
		}
		updatedDB = updatedDB || insertOnDuplicateDidInsertOrUpdate(result)

		if insertOnDuplicateDidInsertOrUpdate(result) {
			updatedDeclarationUUIDs = append(updatedDeclarationUUIDs, d.DeclarationUUID)
		}
	}

	// If we updated any declarations, make sure to update the associated host entries with the new name
	// since other changes should not trigger an update but rather a full replace, name does not.
	if len(updatedDeclarationUUIDs) > 0 {
		const updateHostDeclarationsName = `
		UPDATE host_mdm_apple_declarations hmad
		JOIN mdm_apple_declarations mad ON hmad.declaration_uuid = mad.declaration_uuid
		SET hmad.declaration_name = mad.name
		WHERE hmad.declaration_uuid IN (?)`
		updateHostDeclarationsNameStmt, args, err := sqlx.In(updateHostDeclarationsName, updatedDeclarationUUIDs)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "build query to update host declaration names")
		}
		if _, err := tx.ExecContext(ctx, updateHostDeclarationsNameStmt, args...); err != nil {
			return false, ctxerr.Wrap(ctx, err, "update host declaration names")
		}
	}

	return updatedDB, nil
}

// deleteObsoleteDeclarations deletes all declarations that are not in the keepNames list.
func (ds *Datastore) deleteObsoleteDeclarations(ctx context.Context, tx sqlx.ExtContext, keepNames []string, teamID uint) (
	deletedDeclUUIDs []string, updatedDB bool, err error,
) {
	const loadToBeDeletedProfilesStmt = `
SELECT
	declaration_uuid
FROM
  mdm_apple_declarations
WHERE
  team_id = ? AND name NOT IN (?)
`

	const fmtDeleteStmt = `
DELETE FROM
  mdm_apple_declarations
WHERE
  team_id = ? AND name NOT IN (?)
`

	selStmt, selArgs, err := sqlx.In(loadToBeDeletedProfilesStmt, teamID, keepNames)
	if err != nil {
		return nil, false, ctxerr.Wrap(ctx, err, "build query to load deleted declarations")
	}
	if err := sqlx.SelectContext(ctx, tx, &deletedDeclUUIDs, selStmt, selArgs...); err != nil {
		return nil, false, ctxerr.Wrap(ctx, err, "load deleted declarations")
	}
	if len(deletedDeclUUIDs) > 0 {
		if err := snapshotProfileNamesForDeletionDB(ctx, tx, declarationNameTables, "p.declaration_uuid IN (?)", deletedDeclUUIDs); err != nil {
			return nil, false, err
		}
	}

	delStmt, delArgs, err := sqlx.In(fmtDeleteStmt, teamID, keepNames)
	if err != nil {
		return nil, false, ctxerr.Wrap(ctx, err, "build query to delete obsolete profiles")
	}

	var result sql.Result
	if result, err = tx.ExecContext(ctx, delStmt, delArgs...); err != nil {
		return nil, false, ctxerr.Wrap(ctx, err, "delete obsolete declarations")
	}
	if result != nil {
		rows, _ := result.RowsAffected()
		updatedDB = rows > 0
	}
	return deletedDeclUUIDs, updatedDB, nil
}

func (ds *Datastore) getExistingDeclarations(ctx context.Context, tx sqlx.ExtContext, incomingNames []string,
	teamID uint,
) ([]*fleet.MDMAppleDeclaration, error) {
	const loadExistingDecls = `
SELECT
  name,
  identifier,
  declaration_uuid,
  raw_json
FROM
  mdm_apple_declarations
WHERE
  team_id = ? AND
  name IN (?)
`
	var existingDecls []*fleet.MDMAppleDeclaration
	if len(incomingNames) > 0 {
		// load existing declarations that match the incoming declarations by names
		loadExistingDeclsStmt, args, err := sqlx.In(loadExistingDecls, teamID, incomingNames)
		if err != nil { // TODO(JVE): do we need to create similar errors for testing decls?
			return nil, ctxerr.Wrap(ctx, err, "build query to load existing declarations")
		}
		if err := sqlx.SelectContext(ctx, tx, &existingDecls, loadExistingDeclsStmt,
			args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "load existing declarations")
		}
	}
	return existingDecls, nil
}

func (ds *Datastore) teamIDPtrToUint(tmID *uint) uint {
	if tmID != nil {
		return *tmID
	}
	return 0
}

func (ds *Datastore) NewMDMAppleDeclaration(ctx context.Context, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName) (*fleet.MDMAppleDeclaration, error) {
	const stmt = `
INSERT INTO mdm_apple_declarations (
	declaration_uuid,
	team_id,
	identifier,
	name,
	description,
	raw_json,
	scope,
	secrets_updated_at,
	hidden,
	uploaded_at)
(SELECT ?,?,?,?,?,?,?,?,?,CURRENT_TIMESTAMP() FROM DUAL WHERE
	NOT EXISTS (
 		SELECT 1 FROM mdm_windows_configuration_profiles WHERE name = ? AND team_id = ?
 	) AND NOT EXISTS (
 		SELECT 1 FROM mdm_apple_configuration_profiles WHERE name = ? AND team_id = ?
 	) AND NOT EXISTS (
		SELECT 1 FROM mdm_android_configuration_profiles WHERE name = ? AND team_id = ?
	)
)`

	// An OS-update declaration is tracked as the team's OS-update profile within
	// the insert transaction so it rolls back together on failure.
	isSoftwareUpdate := false
	if rawDecl, err := fleet.GetRawDeclarationValues(declaration.RawJSON); err == nil {
		isSoftwareUpdate = rawDecl.Type == apple_mdm.DeclarationTypeSoftwareUpdate
	}

	return ds.insertOrUpsertMDMAppleDeclaration(ctx, stmt, declaration, usesFleetVars, isSoftwareUpdate, fleet.MDMAppleActivationApply)
}

func (ds *Datastore) SetOrUpdateMDMAppleDeclaration(ctx context.Context, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName, activationAction fleet.MDMAppleActivationAction) (*fleet.MDMAppleDeclaration, error) {
	const stmt = `
INSERT INTO mdm_apple_declarations (
	declaration_uuid,
	team_id,
	identifier,
	name,
	description,
	raw_json,
	scope,
	secrets_updated_at,
	hidden,
	uploaded_at)
(SELECT ?,?,?,?,?,?,?,?,?,NOW(6) FROM DUAL WHERE
	NOT EXISTS (
 		SELECT 1 FROM mdm_windows_configuration_profiles WHERE name = ? AND team_id = ?
 	) AND NOT EXISTS (
 		SELECT 1 FROM mdm_apple_configuration_profiles WHERE name = ? AND team_id = ?
 	) AND NOT EXISTS (
		SELECT 1 FROM mdm_android_configuration_profiles WHERE name = ? AND team_id = ?
	)
)
ON DUPLICATE KEY UPDATE
	identifier = VALUES(identifier),
	description = VALUES(description),
	scope = VALUES(scope),
	uploaded_at = IF(raw_json = VALUES(raw_json) AND IFNULL(secrets_updated_at = VALUES(secrets_updated_at), TRUE), uploaded_at, NOW(6)),
	name = VALUES(name),
	raw_json = VALUES(raw_json),
	hidden = VALUES(hidden)`

	// OS-update tracking must follow the new content so an edit away from (or
	// into) an OS-update declaration reconciles the tracking row -- except for
	// Fleet-reserved declarations: the settings-managed OS updates declarations
	// are softwareupdate-typed too, but the tracking table records only custom
	// profiles (it's what blocks the settings path), so tracking them would
	// make OS updates settings block themselves.
	isSoftwareUpdate := false
	if _, reserved := fleetmdm.FleetReservedProfileNames()[declaration.Name]; !reserved {
		if rawDecl, err := fleet.GetRawDeclarationValues(declaration.RawJSON); err == nil {
			isSoftwareUpdate = rawDecl.Type == apple_mdm.DeclarationTypeSoftwareUpdate
		}
	}

	return ds.insertOrUpsertMDMAppleDeclaration(ctx, stmt, declaration, usesFleetVars, isSoftwareUpdate, activationAction)
}

func (ds *Datastore) insertOrUpsertMDMAppleDeclaration(ctx context.Context, insOrUpsertStmt string, declaration *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName, isSoftwareUpdate bool, activationAction fleet.MDMAppleActivationAction) (*fleet.MDMAppleDeclaration, error) {
	declUUID := fleet.MDMAppleDeclarationUUIDPrefix + uuid.NewString()

	var tmID uint
	if declaration.TeamID != nil {
		tmID = *declaration.TeamID
	}

	// Guard the enum('System','User') column against an unset scope from callers
	// that don't populate it (e.g. software-update declarations).
	scope := declaration.Scope
	if scope == "" {
		scope = fleet.PayloadScopeSystem
	}

	// Keyed on the identifier: the upsert may have renamed the row, and
	// whichever key it matched, the row now carries this identifier.
	const reloadStmt = `SELECT declaration_uuid FROM mdm_apple_declarations WHERE identifier = ? AND team_id = ?`

	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Both (team_id, identifier) and (team_id, name) are unique, so a name
		// owned by one declaration and an identifier owned by another would let
		// ON DUPLICATE KEY UPDATE pick either row. The other platforms' tables
		// are checked too: the INSERT's NOT EXISTS only guards a fresh insert.
		var nameTaken bool
		if err := sqlx.GetContext(ctx, tx, &nameTaken,
			`SELECT (EXISTS (SELECT 1 FROM mdm_apple_declarations WHERE team_id = ? AND name = ? AND identifier != ?)
		AND EXISTS (SELECT 1 FROM mdm_apple_declarations WHERE team_id = ? AND identifier = ?))
	OR EXISTS (SELECT 1 FROM mdm_apple_configuration_profiles WHERE team_id = ? AND name = ?)
	OR EXISTS (SELECT 1 FROM mdm_windows_configuration_profiles WHERE team_id = ? AND name = ?)
	OR EXISTS (SELECT 1 FROM mdm_android_configuration_profiles WHERE team_id = ? AND name = ?)`,
			tmID, declaration.Name, declaration.Identifier, tmID, declaration.Identifier,
			tmID, declaration.Name, tmID, declaration.Name, tmID, declaration.Name); err != nil {
			return ctxerr.Wrap(ctx, err, "checking apple mdm declaration name")
		}
		if nameTaken {
			return &existsError{
				ResourceType: "MDMAppleDeclaration.Name",
				Identifier:   declaration.Name,
				TeamID:       declaration.TeamID,
			}
		}

		res, err := tx.ExecContext(ctx, insOrUpsertStmt,
			declUUID, tmID, declaration.Identifier, declaration.Name, declaration.Description, declaration.RawJSON,
			scope, declaration.SecretsUpdatedAt, declaration.Hidden,
			declaration.Name, tmID, declaration.Name, tmID, declaration.Name, tmID)
		if err != nil {
			switch {
			case IsDuplicate(err):
				return ctxerr.Wrap(ctx, formatErrorDuplicateDeclaration(err, declaration))
			default:
				return ctxerr.Wrap(ctx, err, "creating new apple mdm declaration")
			}
		}

		aff, _ := res.RowsAffected()
		if aff == 0 {
			return &existsError{
				ResourceType: "MDMAppleDeclaration.Name",
				Identifier:   declaration.Name,
				TeamID:       declaration.TeamID,
			}
		}

		// An upsert keeps the existing row's UUID, so everything keyed on the
		// declaration must use the reloaded UUID, not the one generated above.
		if err := sqlx.GetContext(ctx, tx, &declUUID, reloadStmt, declaration.Identifier, tmID); err != nil {
			return ctxerr.Wrap(ctx, err, "reload apple mdm declaration")
		}

		if _, err := setMDMAppleDeclarationAssetReferencesDB(ctx, tx, declUUID, declaration.AssetReferenceUUIDs); err != nil {
			return err
		}

		labels := make([]fleet.ConfigurationProfileLabel, 0,
			len(declaration.LabelsIncludeAll)+len(declaration.LabelsIncludeAny)+len(declaration.LabelsExcludeAny))
		for i := range declaration.LabelsIncludeAll {
			declaration.LabelsIncludeAll[i].ProfileUUID = declUUID
			declaration.LabelsIncludeAll[i].Exclude = false
			declaration.LabelsIncludeAll[i].RequireAll = true
			labels = append(labels, declaration.LabelsIncludeAll[i])
		}
		for i := range declaration.LabelsIncludeAny {
			declaration.LabelsIncludeAny[i].ProfileUUID = declUUID
			declaration.LabelsIncludeAny[i].Exclude = false
			declaration.LabelsIncludeAny[i].RequireAll = false
			labels = append(labels, declaration.LabelsIncludeAny[i])
		}
		for i := range declaration.LabelsExcludeAny {
			declaration.LabelsExcludeAny[i].ProfileUUID = declUUID
			declaration.LabelsExcludeAny[i].Exclude = true
			declaration.LabelsExcludeAny[i].RequireAll = false
			labels = append(labels, declaration.LabelsExcludeAny[i])
		}
		var declWithoutLabels []string
		if len(labels) == 0 {
			declWithoutLabels = []string{declUUID}
		}
		if _, err := batchSetDeclarationLabelAssociationsDB(ctx, tx, labels, declWithoutLabels); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting mdm declaration label associations")
		}

		if _, err := batchSetProfileVariableAssociationsDB(ctx, tx, []fleet.MDMProfileUUIDFleetVariables{
			{ProfileUUID: declUUID, FleetVariables: usesFleetVars},
		}, "darwin", true); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting declaration variable associations")
		}

		if activationAction == fleet.MDMAppleActivationApply {
			if _, err := setMDMAppleDDMActivationDB(ctx, tx, declUUID, tmID, declaration); err != nil {
				return err
			}
		}

		if isSoftwareUpdate {
			if err := trackAppleUpdateConfigProfileDB(ctx, tx, tmID, declUUID); err != nil {
				return err
			}
		} else if err := untrackAppleUpdateConfigProfileDB(ctx, tx, declUUID); err != nil {
			// an upsert may have edited an OS-update declaration into content
			// that no longer targets OS updates; a stale tracking row would
			// keep blocking the team's OS updates settings
			return err
		}

		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting declaration and label associations")
	}

	declaration.DeclarationUUID = declUUID
	return declaration, nil
}

// setMDMAppleDeclarationAssetReferencesDB reconciles the asset references of a
// single declaration against the incoming set, so an edit that drops an asset
// doesn't leave the old reference behind. The declaration UUID must be the one
// stored in mdm_apple_declarations (an upsert keeps the pre-existing UUID).
func setMDMAppleDeclarationAssetReferencesDB(ctx context.Context, tx sqlx.ExtContext, declUUID string, assetRefs []string) (updatedDB bool, err error) {
	// Remove references that are no longer present, keeping only the incoming set.
	delStmt := `DELETE FROM mdm_apple_declaration_asset_references WHERE declaration_uuid = ?`
	delArgs := []any{declUUID}
	if len(assetRefs) > 0 {
		delStmt, delArgs, err = sqlx.In(`DELETE FROM mdm_apple_declaration_asset_references
			WHERE declaration_uuid = ? AND asset_uuid NOT IN (?)`, declUUID, assetRefs)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "building delete stale declaration asset references query")
		}
	}
	if res, err := tx.ExecContext(ctx, delStmt, delArgs...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "deleting stale declaration asset references")
	} else if aff, _ := res.RowsAffected(); aff > 0 {
		updatedDB = true
	}

	if len(assetRefs) == 0 {
		return updatedDB, nil
	}

	insStmt := `INSERT INTO mdm_apple_declaration_asset_references (declaration_uuid, asset_uuid) VALUES ` +
		strings.Repeat("(?, ?),", len(assetRefs)-1) + "(?, ?) ON DUPLICATE KEY UPDATE asset_uuid = VALUES(asset_uuid)"
	insArgs := make([]any, 0, len(assetRefs)*2)
	for _, ref := range assetRefs {
		insArgs = append(insArgs, declUUID, ref)
	}
	if res, err := tx.ExecContext(ctx, insStmt, insArgs...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "inserting declaration asset references")
	} else if aff, _ := res.RowsAffected(); aff > 0 {
		updatedDB = true
	}

	return updatedDB, nil
}

// batchSetDeclarationActivationsDB matches declarations by name because the
// batch upsert keys on it, so an incoming declaration's UUID isn't necessarily
// the stored one. A declaration with no activation has any stored one removed,
// which is how dropping the activation key from GitOps YAML clears it.
func batchSetDeclarationActivationsDB(ctx context.Context, tx sqlx.ExtContext,
	incomingDeclarations []*fleet.MDMAppleDeclaration, teamID uint,
) (updatedDB bool, err error) {
	if len(incomingDeclarations) == 0 {
		return false, nil
	}

	names := make([]string, 0, len(incomingDeclarations))
	for _, d := range incomingDeclarations {
		names = append(names, d.Name)
	}

	const uuidsStmt = `SELECT name, declaration_uuid FROM mdm_apple_declarations WHERE team_id = ? AND name IN (?)`
	stmt, args, err := sqlx.In(uuidsStmt, teamID, names)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "sqlx.In resolve declaration uuids")
	}
	var rows []struct {
		Name            string `db:"name"`
		DeclarationUUID string `db:"declaration_uuid"`
	}
	if err := sqlx.SelectContext(ctx, tx, &rows, stmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "resolve declaration uuids")
	}
	uuidByName := make(map[string]string, len(rows))
	for _, r := range rows {
		uuidByName[r.Name] = r.DeclarationUUID
	}

	for _, d := range incomingDeclarations {
		declUUID, ok := uuidByName[d.Name]
		if !ok {
			return false, ctxerr.Errorf(ctx, "declaration %q not found after upsert", d.Name)
		}
		updated, err := setMDMAppleDDMActivationDB(ctx, tx, declUUID, teamID, d)
		if err != nil {
			return false, err
		}
		updatedDB = updatedDB || updated
	}

	return updatedDB, nil
}

// Keyed on declaration_uuid rather than inserted fresh, so an edit keeps the
// same activation_uuid and its variable associations survive.
func setMDMAppleDDMActivationDB(ctx context.Context, tx sqlx.ExtContext, declUUID string, tmID uint,
	declaration *fleet.MDMAppleDeclaration,
) (updatedDB bool, err error) {
	if declaration.Activation == nil {
		const deleteStmt = `DELETE FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`
		res, err := tx.ExecContext(ctx, deleteStmt, declUUID)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "deleting declaration activation")
		}
		deleted, _ := res.RowsAffected()
		return deleted > 0, nil
	}

	act := declaration.Activation

	// The upsert fires on any unique key, so an identifier held by a different
	// declaration's activation would overwrite that row. (team_id,
	// configuration_identifier) needs no guard: it's always the same declaration.
	const conflictStmt = `
SELECT 1 FROM mdm_apple_ddm_activations
WHERE team_id = ? AND identifier = ? AND declaration_uuid != ?`

	var conflict bool
	switch err := sqlx.GetContext(ctx, tx, &conflict, conflictStmt, tmID, act.Identifier, declUUID); {
	case err == nil:
		// Not an existsError: the callers turn those into a message about the
		// configuration profile's identifier, which isn't the one that clashed.
		return false, ctxerr.Wrap(ctx, &fleet.ConflictError{
			Message: "An activation with this identifier already exists.",
		}, "conflicting activation identifier")
	case !errors.Is(err, sql.ErrNoRows):
		return false, ctxerr.Wrap(ctx, err, "checking for conflicting activation identifier")
	}

	const upsertStmt = `
INSERT INTO mdm_apple_ddm_activations (
	activation_uuid,
	team_id,
	identifier,
	raw_json,
	declaration_uuid,
	configuration_identifier,
	secrets_updated_at,
	uploaded_at
)
VALUES (?,?,?,?,?,?,?,NOW(6))
ON DUPLICATE KEY UPDATE
	uploaded_at = IF(raw_json = VALUES(raw_json)
		AND identifier = VALUES(identifier)
		AND IFNULL(secrets_updated_at = VALUES(secrets_updated_at), TRUE), uploaded_at, NOW(6)),
	identifier = VALUES(identifier),
	raw_json = VALUES(raw_json),
	configuration_identifier = VALUES(configuration_identifier),
	secrets_updated_at = VALUES(secrets_updated_at)
`

	// insertOnDuplicateDidInsertOrUpdate needs a LAST_INSERT_ID this table has no
	// AUTO_INCREMENT to supply, and CLIENT_FOUND_ROWS makes RowsAffected report 1
	// for unchanged rows. uploaded_at only advances when the content changes.
	var prevUploadedAt sql.NullTime
	const prevStmt = `SELECT uploaded_at FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`
	if err := sqlx.GetContext(ctx, tx, &prevUploadedAt, prevStmt, declUUID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, ctxerr.Wrap(ctx, err, "reading current activation")
	}

	if _, err := tx.ExecContext(
		ctx, upsertStmt,
		uuid.NewString(),
		tmID,
		act.Identifier,
		act.RawJSON,
		declUUID,
		declaration.Identifier,
		act.SecretsUpdatedAt,
	); err != nil {
		return false, ctxerr.Wrap(ctx, err, "inserting declaration activation")
	}

	// On an edit the upsert keeps the existing row, so the generated UUID is unused.
	var reloaded struct {
		ActivationUUID string    `db:"activation_uuid"`
		UploadedAt     time.Time `db:"uploaded_at"`
	}
	const reloadStmt = `SELECT activation_uuid, uploaded_at FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`
	if err := sqlx.GetContext(ctx, tx, &reloaded, reloadStmt, declUUID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "reload declaration activation")
	}
	activationUUID := reloaded.ActivationUUID
	updatedDB = !prevUploadedAt.Valid || !prevUploadedAt.Time.Equal(reloaded.UploadedAt)

	updatedVars, err := setVariableAssociationsForColumnDB(ctx, tx, []fleet.MDMProfileUUIDFleetVariables{
		{ProfileUUID: activationUUID, FleetVariables: act.FleetVariables},
	}, "apple_ddm_activation_uuid")
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "inserting activation variable associations")
	}

	return updatedDB || updatedVars, nil
}

func batchSetDeclarationLabelAssociationsDB(ctx context.Context, tx sqlx.ExtContext,
	declarationLabels []fleet.ConfigurationProfileLabel, declUUIDsWithoutLabels []string,
) (updatedDB bool, err error) {
	if len(declarationLabels)+len(declUUIDsWithoutLabels) == 0 {
		return false, nil
	}

	// delete any decl+label tuple that is NOT in the list of provided tuples
	// but are associated with the provided declarations (so we don't delete
	// unrelated decl+label tuples)
	deleteStmt := `
	  DELETE FROM mdm_declaration_labels
	  WHERE ((apple_declaration_uuid, label_id) NOT IN (%s) OR label_id IS NULL) AND
	  apple_declaration_uuid IN (?)
	`

	// used when only declUUIDsWithoutLabels is provided, there are no
	// labels to keep, delete all labels for declarations in this list.
	deleteNoLabelStmt := `
	  DELETE FROM mdm_declaration_labels
	  WHERE apple_declaration_uuid IN (?)
	`

	upsertStmt := `
	  INSERT INTO mdm_declaration_labels
              (apple_declaration_uuid, label_id, exclude, require_all)
          VALUES
              %s
          ON DUPLICATE KEY UPDATE
              exclude = VALUES(exclude),
			  require_all = VALUES(require_all)
	`

	selectStmt := `
		SELECT apple_declaration_uuid as profile_uuid, label_id, exclude, require_all FROM mdm_declaration_labels
		WHERE (apple_declaration_uuid, label_id) IN (%s)
	`

	if len(declarationLabels) == 0 {
		deleteNoLabelStmt, args, err := sqlx.In(deleteNoLabelStmt, declUUIDsWithoutLabels)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "sqlx.In delete labels for declarations without labels")
		}

		var result sql.Result
		if result, err = tx.ExecContext(ctx, deleteNoLabelStmt, args...); err != nil {
			return false, ctxerr.Wrap(ctx, err, "deleting labels for declarations without labels")
		}
		if result != nil {
			rows, _ := result.RowsAffected()
			updatedDB = rows > 0
		}
		return updatedDB, nil
	}

	var (
		insertBuilder         strings.Builder
		selectOrDeleteBuilder strings.Builder
		selectParams          []any
		insertParams          []any
		deleteParams          []any

		setProfileUUIDs = make(map[string]struct{})
		labelsToInsert  = make(map[string]*fleet.ConfigurationProfileLabel, len(declarationLabels))
	)
	for i, pl := range declarationLabels {
		labelsToInsert[fmt.Sprintf("%s\n%d", pl.ProfileUUID, pl.LabelID)] = &declarationLabels[i]
		if i > 0 {
			insertBuilder.WriteString(",")
			selectOrDeleteBuilder.WriteString(",")
		}
		insertBuilder.WriteString("(?, ?, ?, ?)")
		selectOrDeleteBuilder.WriteString("(?, ?)")
		selectParams = append(selectParams, pl.ProfileUUID, pl.LabelID)
		insertParams = append(insertParams, pl.ProfileUUID, pl.LabelID, pl.Exclude, pl.RequireAll)
		deleteParams = append(deleteParams, pl.ProfileUUID, pl.LabelID)

		setProfileUUIDs[pl.ProfileUUID] = struct{}{}
	}

	// Determine if we need to update the database
	var existingProfileLabels []fleet.ConfigurationProfileLabel
	err = sqlx.SelectContext(ctx, tx, &existingProfileLabels,
		fmt.Sprintf(selectStmt, selectOrDeleteBuilder.String()), selectParams...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "selecting existing profile labels")
	}

	updateNeeded := false
	if len(existingProfileLabels) == len(labelsToInsert) {
		for _, existing := range existingProfileLabels {
			toInsert, ok := labelsToInsert[fmt.Sprintf("%s\n%d", existing.ProfileUUID, existing.LabelID)]
			if !ok || existing.Exclude != toInsert.Exclude || existing.RequireAll != toInsert.RequireAll {
				updateNeeded = true
				break
			}
		}
	} else {
		updateNeeded = true
	}

	if updateNeeded {
		_, err = tx.ExecContext(ctx, fmt.Sprintf(upsertStmt, insertBuilder.String()), insertParams...)
		if err != nil {
			if isChildForeignKeyError(err) {
				// one of the provided labels doesn't exist
				return false, foreignKey("mdm_declaration_labels", fmt.Sprintf("(declaration, label)=(%v)", insertParams))
			}

			return false, ctxerr.Wrap(ctx, err, "setting label associations for declarations")
		}
		updatedDB = true
	}

	deleteStmt = fmt.Sprintf(deleteStmt, selectOrDeleteBuilder.String())

	profUUIDs := make([]string, 0, len(setProfileUUIDs)+len(declUUIDsWithoutLabels))
	for k := range setProfileUUIDs {
		profUUIDs = append(profUUIDs, k)
	}
	profUUIDs = append(profUUIDs, declUUIDsWithoutLabels...)
	deleteArgs := deleteParams
	deleteArgs = append(deleteArgs, profUUIDs)

	deleteStmt, args, err := sqlx.In(deleteStmt, deleteArgs...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "sqlx.In delete labels for declarations")
	}
	var result sql.Result
	if result, err = tx.ExecContext(ctx, deleteStmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "deleting labels for declarations")
	}
	if result != nil {
		rows, err := result.RowsAffected()
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "count rows affected by insert")
		}
		updatedDB = updatedDB || rows > 0
	}

	return updatedDB, nil
}

func (ds *Datastore) MDMAppleDDMDeclarationsToken(ctx context.Context, hostUUID string, scope fleet.PayloadScope) (*fleet.MDMAppleDDMDeclarationsToken, error) {
	const stmt = `
SELECT
	COALESCE(MD5(CONCAT(COUNT(0), GROUP_CONCAT(CONCAT(CONCAT(CONCAT(HEX(mad.token), IFNULL(hmad.variables_updated_at, '')), IFNULL(hmad.assets_updated_at, '')), IFNULL(hmad.activation_updated_at, ''))
		ORDER BY
			mad.uploaded_at DESC, mad.declaration_uuid ASC separator ''))), '') AS token,
	COALESCE(MAX(mad.created_at), NOW()) AS latest_created_timestamp
FROM
	host_mdm_apple_declarations hmad
	JOIN mdm_apple_declarations mad ON hmad.declaration_uuid = mad.declaration_uuid
WHERE
	hmad.host_uuid = ? AND hmad.scope = ? AND hmad.operation_type = ?`

	// NOTE: the token generated as part of this query decides if the DDM session
	// proceeds with sending the declarations - if the token differs from what
	// the host last applied, it will proceed. That's why we use only the "to be
	// installed" declarations for the token generation. If some declarations get
	// removed, then they will be ignored in the token generation, which will
	// change the token and make the DDM session proceed (and declarations not
	// sent get removed).
	//
	// The scope filter keeps the device and user channels independent: each
	// channel computes its token over only its own declarations, and the Go-side
	// token computation in handleDeclarationItems applies the same scope filter
	// so the two stay byte-identical.

	var res fleet.MDMAppleDDMDeclarationsToken
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, hostUUID, scope, fleet.MDMOperationTypeInstall); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get DDM declarations token")
	}

	return &res, nil
}

func (ds *Datastore) MDMAppleDDMDeclarationItems(ctx context.Context, hostUUID string, scope fleet.PayloadScope) ([]fleet.MDMAppleDDMDeclarationItem, error) {
	const stmt = `
SELECT
	HEX(mad.token) as token,
	mad.identifier, mad.declaration_uuid, status, operation_type, mad.uploaded_at,
	hmad.variables_updated_at,
	hmad.assets_updated_at,
	hmad.activation_updated_at,
	JSON_UNQUOTE(JSON_EXTRACT(mad.raw_json, '$.Type')) AS declaration_type,
	IF(hmad.variables_updated_at IS NOT NULL AND operation_type = ?, mad.raw_json, NULL) as raw_json
FROM
	host_mdm_apple_declarations hmad
	JOIN mdm_apple_declarations mad ON mad.declaration_uuid = hmad.declaration_uuid
WHERE
	hmad.host_uuid = ? AND hmad.scope = ?`

	var res []fleet.MDMAppleDDMDeclarationItem
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt,
		fleet.MDMOperationTypeInstall, hostUUID, scope); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get DDM declaration items")
	}

	return res, nil
}

// ListCustomActivationsForDeclarations returns the custom activations attached
// to the given declarations. Declarations without one are simply absent, and
// the caller synthesizes Fleet's activation for those.
func (ds *Datastore) ListCustomActivationsForDeclarations(ctx context.Context, declUUIDs []string) ([]*fleet.MDMAppleDDMActivationItem, error) {
	if len(declUUIDs) == 0 {
		return nil, nil
	}

	// Custom host vitals aren't recorded in mdm_configuration_profile_variables,
	// so they only show up by scanning the body -- same approach as the reconciler.
	const stmt = `
SELECT
	act.declaration_uuid,
	act.identifier,
	HEX(act.token) AS token,
	act.raw_json,
	(
		EXISTS(SELECT 1 FROM mdm_configuration_profile_variables v WHERE v.apple_ddm_activation_uuid = act.activation_uuid)
		OR INSTR(act.raw_json, ?) > 0
	) AS has_fleet_variables
FROM
	mdm_apple_ddm_activations act
WHERE
	act.declaration_uuid IN (?)`

	q, args, err := sqlx.In(stmt, fleet.CustomHostVitalPrefix, declUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build custom activations query")
	}

	var res []*fleet.MDMAppleDDMActivationItem
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, q, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list custom activations for declarations")
	}

	return res, nil
}

// MDMAppleDDMActivationResponse resolves an activation request to either the
// stored custom activation or the declaration Fleet synthesizes one for,
// restricted to declarations the host is scoped to. RawJSON is nil for the
// synthesized case.
//
// Generated activations are named after the declaration's UUID rather than its
// identifier so an admin-chosen activation identifier can never collide with
// one Fleet invents.
func (ds *Datastore) MDMAppleDDMActivationResponse(ctx context.Context, identifier string, hostUUID string, scope fleet.PayloadScope) (*fleet.MDMAppleDDMActivationForDelivery, error) {
	const stmt = `
SELECT
	act.raw_json,
	mad.identifier AS configuration_identifier,
	HEX(mad.token) AS token,
	HEX(act.token) AS activation_token,
	hmad.variables_updated_at,
	hmad.assets_updated_at,
	hmad.activation_updated_at,
	mad.declaration_uuid
FROM
	host_mdm_apple_declarations hmad
	JOIN mdm_apple_declarations mad ON mad.declaration_uuid = hmad.declaration_uuid
	LEFT JOIN mdm_apple_ddm_activations act ON act.declaration_uuid = mad.declaration_uuid
WHERE
	hmad.host_uuid = ? AND hmad.scope = ? AND hmad.operation_type = ?
	AND (
		act.identifier = ?
		OR (act.activation_uuid IS NULL AND CONCAT(mad.declaration_uuid, ?) = ?)
	)`

	var res fleet.MDMAppleDDMActivationForDelivery
	if err := sqlx.GetContext(
		ctx, ds.reader(ctx), &res, stmt,
		hostUUID, scope, fleet.MDMOperationTypeInstall,
		identifier, fleet.MDMAppleGeneratedActivationSuffix, identifier,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("MDMAppleActivation").WithName(identifier)
		}
		return nil, ctxerr.Wrap(ctx, err, "get ddm activation response")
	}
	return &res, nil
}

func (ds *Datastore) MDMAppleDDMDeclarationsResponse(ctx context.Context, identifier string, hostUUID string, scope fleet.PayloadScope) (*fleet.MDMAppleDeclaration, error) {
	// TODO: When hosts table is indexed by uuid, consider joining on hosts to ensure that the
	// declaration for the host's current team is returned. In the case where the specified
	// identifier is not unique to the team, the cron should ensure that any conflicting
	// declarations are removed, but the join would provide an extra layer of safety.
	const stmt = `
SELECT
	mad.declaration_uuid, mad.raw_json, HEX(mad.token) as token,
	hmad.variables_updated_at, hmad.assets_updated_at, hmad.activation_updated_at
FROM
	host_mdm_apple_declarations hmad
	JOIN mdm_apple_declarations mad ON hmad.declaration_uuid = mad.declaration_uuid
WHERE
	hmad.host_uuid = ? AND hmad.scope = ? AND identifier = ? AND operation_type = ?`

	var res fleet.MDMAppleDeclaration
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, hostUUID, scope, identifier, fleet.MDMOperationTypeInstall); err != nil {
		if err == sql.ErrNoRows {
			return nil, notFound("MDMAppleDeclaration").WithName(identifier)
		}
		return nil, ctxerr.Wrap(ctx, err, "get ddm declarations response")
	}

	return &res, nil
}

func (ds *Datastore) MDMAppleHostDeclarationsGetAndClearResync(ctx context.Context) (deviceHostUUIDs []string, userHostUUIDs []string, err error) {
	stmt := `
	SELECT DISTINCT host_uuid, scope
	FROM host_mdm_apple_declarations
	WHERE resync = '1'
	`
	type resyncRow struct {
		HostUUID string             `db:"host_uuid"`
		Scope    fleet.PayloadScope `db:"scope"`
	}
	var rows []resyncRow
	if err = sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "get resync host uuids")
	}

	// Partition by channel so the reconciler only pokes the channel that needs a
	// resync. A host with resync rows on both channels appears in both slices;
	// clearing is done once per unique host UUID.
	uniqueHostUUIDs := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r.Scope == fleet.PayloadScopeUser {
			userHostUUIDs = append(userHostUUIDs, r.HostUUID)
		} else {
			deviceHostUUIDs = append(deviceHostUUIDs, r.HostUUID)
		}
		if _, ok := seen[r.HostUUID]; !ok {
			seen[r.HostUUID] = struct{}{}
			uniqueHostUUIDs = append(uniqueHostUUIDs, r.HostUUID)
		}
	}

	err = common_mysql.BatchProcessSimple(uniqueHostUUIDs, 1000, func(uuids []string) error {
		clearStmt := `
		UPDATE host_mdm_apple_declarations
		SET resync = '0'
		WHERE host_uuid IN (?) AND resync = '1'
		`
		clearStmt, args, err := sqlx.In(clearStmt, uuids)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "sqlx.In clear resync host uuids")
		}
		_, err = ds.writer(ctx).ExecContext(ctx, clearStmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "clear resync host uuids")
		}
		return nil
	})
	return deviceHostUUIDs, userHostUUIDs, err
}

func cleanUpDuplicateRemoveInstall(ctx context.Context, tx sqlx.ExtContext, profilesToInsert map[string]*fleet.MDMAppleHostDeclaration) error {
	// If we are inserting a declaration that has a matching pending "remove" declaration (same hash),
	// we will mark the insert as verified. Why? Because there is nothing for the host to do if the same
	// declaration was removed and then immediately added back. This is a corner case that should rarely happen
	// except in testing.
	// However, it is possible that the profile was actually removed on the device, but we did not get a status update.
	// Because of that small possibility, we flag this declaration with resync=1 to make sure we do a DeclarativeManagement sync.
	if len(profilesToInsert) == 0 {
		return nil
	}
	var findRemoveProfilesArgs []any
	var foundInstall bool
	for _, p := range profilesToInsert {
		if p.OperationType == fleet.MDMOperationTypeInstall {
			findRemoveProfilesArgs = append(findRemoveProfilesArgs, p.HostUUID, p.Token)
			foundInstall = true
		}
	}
	if !foundInstall {
		return nil
	}
	findRemoveProfiles := fmt.Sprintf(`
		SELECT host_uuid, token
		FROM host_mdm_apple_declarations
		WHERE (host_uuid, token) IN (%s)
		AND operation_type = ?
		AND status = ?
		`, strings.TrimSuffix(strings.Repeat("(?,?),", len(findRemoveProfilesArgs)/2), ","))
	findRemoveProfilesArgs = append(findRemoveProfilesArgs, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending)
	type tokensToMark struct {
		HostUUID string `db:"host_uuid"`
		Token    string `db:"token"`
	}
	var tokensToMarkVerified []tokensToMark
	err := sqlx.SelectContext(ctx, tx, &tokensToMarkVerified, findRemoveProfiles, findRemoveProfilesArgs...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "selecting tokens to mark verified")
	}

	if len(tokensToMarkVerified) > 0 {
		deleteRemoveProfiles := fmt.Sprintf(`
			DELETE FROM host_mdm_apple_declarations
			WHERE (host_uuid, token) IN (%s)
			AND operation_type = ?
			AND status = ?
			`, strings.TrimSuffix(strings.Repeat("(?,?),", len(tokensToMarkVerified)), ","))
		var removeProfilesArgs []any
		var markVerifiedArgs []any
		markVerifiedArgs = append(markVerifiedArgs, fleet.MDMDeliveryVerified)
		for _, t := range tokensToMarkVerified {
			removeProfilesArgs = append(removeProfilesArgs, t.HostUUID, t.Token)
			markVerifiedArgs = append(markVerifiedArgs, t.HostUUID, t.Token)
		}
		removeProfilesArgs = append(removeProfilesArgs, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending)
		_, err = tx.ExecContext(ctx, deleteRemoveProfiles, removeProfilesArgs...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "bulk delete pending declarations")
		}
		markInstallProfilesVerified := fmt.Sprintf(`
			UPDATE host_mdm_apple_declarations
			SET status = ?, resync = 1
			WHERE (host_uuid, token) IN (%s)
			AND operation_type = ?
			`, strings.TrimSuffix(strings.Repeat("(?,?),", len(tokensToMarkVerified)), ","))
		markVerifiedArgs = append(markVerifiedArgs, fleet.MDMOperationTypeInstall)
		_, err = tx.ExecContext(ctx, markInstallProfilesVerified, markVerifiedArgs...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "bulk set declarations mark verified")
		}
	}
	return nil
}

// MDMAppleStoreDDMStatusReport updates the status of the host's declarations
// for a single channel. The scope filter keeps a user-channel status report
// from touching device-channel rows (and vice versa): the report only carries
// the declarations for the channel it arrived on, so matching/cleaning must be
// scoped to that channel or the other channel's rows would look "removed".
func (ds *Datastore) MDMAppleStoreDDMStatusReport(ctx context.Context, hostUUID string, scope fleet.PayloadScope, updates []*fleet.MDMAppleHostDeclaration) error {
	getHostDeclarationsStmt := `
    SELECT host_uuid, status, operation_type, HEX(token) as token, secrets_updated_at, variables_updated_at, assets_updated_at, activation_updated_at, declaration_uuid, declaration_identifier, declaration_name
    FROM host_mdm_apple_declarations
    WHERE host_uuid = ? AND scope = ?
  `

	updateHostDeclarationsStmt := `
INSERT INTO host_mdm_apple_declarations
    (host_uuid, declaration_uuid, status, operation_type, detail, declaration_name, declaration_identifier, token, secrets_updated_at, scope)
VALUES
  %s
ON DUPLICATE KEY UPDATE
  status = VALUES(status),
  operation_type = VALUES(operation_type),
  detail = VALUES(detail)
  `

	deletePendingRemovesStmt := `
  DELETE FROM host_mdm_apple_declarations
  WHERE host_uuid = ? AND scope = ? AND operation_type = 'remove' AND (status = 'pending' OR status IS NULL)
  `

	var current []*fleet.MDMAppleHostDeclaration
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &current, getHostDeclarationsStmt, hostUUID, scope); err != nil {
		return ctxerr.Wrap(ctx, err, "getting current host declarations")
	}

	updatesByToken := make(map[string]*fleet.MDMAppleHostDeclaration, len(updates))
	for _, u := range updates {
		updatesByToken[u.Token] = u
	}

	var args []any
	var insertVals strings.Builder
	for _, c := range current {
		// Skip updates for 'remove' operations because it is possible that IT admin removed a profile and then re-added it.
		// Pending removes are cleaned up after we update status of installs.
		if u, ok := updatesByToken[fleet.EffectiveDDMToken(c.Token, c.VariablesUpdatedAt, c.AssetsUpdatedAt, c.ActivationUpdatedAt)]; ok && c.OperationType != fleet.MDMOperationTypeRemove {
			insertVals.WriteString("(?, ?, ?, ?, ?, ?, ?, UNHEX(?), ?, ?),")
			args = append(args, hostUUID, c.DeclarationUUID, u.Status, u.OperationType, u.Detail, c.Name, c.Identifier, c.Token,
				c.SecretsUpdatedAt, scope)
		}
	}

	// TODO: Do we want to take action if an update coming from the host is not found in the current "expected" declarations?

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if len(args) != 0 {
			stmt := fmt.Sprintf(updateHostDeclarationsStmt, strings.TrimSuffix(insertVals.String(), ","))
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "updating existing declarations")
			}
		}

		if _, err := tx.ExecContext(ctx, deletePendingRemovesStmt, hostUUID, scope); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting pending removals")
		}

		return appleDeclarationsStatusRollup.refreshDB(ctx, tx, []string{hostUUID}, false)
	})

	return ctxerr.Wrap(ctx, err, "updating host declarations")
}

func (ds *Datastore) SetHostMDMAppleDeclarationStatus(ctx context.Context, hostUUID string, declarationUUID string, status *fleet.MDMDeliveryStatus, detail string, variablesUpdatedAt *time.Time) error {
	stmt := `UPDATE host_mdm_apple_declarations SET status = ?, detail = ?, variables_updated_at = COALESCE(?, variables_updated_at) WHERE host_uuid = ? AND declaration_uuid = ?`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, status, detail, variablesUpdatedAt, hostUUID, declarationUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set host declaration status")
	}
	return appleDeclarationsStatusRollup.refreshDB(ctx, ds.writer(ctx), []string{hostUUID}, true)
}

func (ds *Datastore) MDMAppleSetPendingDeclarationsAs(ctx context.Context, hostUUID string, scope fleet.PayloadScope, status *fleet.MDMDeliveryStatus, detail string) error {
	// The scope filter is required because a DeclarativeManagement command ack
	// arrives on a single channel: a user-channel ack must only transition the
	// host's user-scoped pending declarations (and vice versa), not the other
	// channel's.
	stmt := `
  UPDATE host_mdm_apple_declarations
  SET
    status = ?,
    detail = ?
  WHERE
    operation_type = ?
    AND status = ?
    AND host_uuid = ?
    AND scope = ?
  `

	if _, err := ds.writer(ctx).ExecContext(
		ctx, stmt,
		// SET ...
		status, detail,
		// WHERE ...
		fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending, hostUUID, scope,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "updating host declaration status to verifying")
	}
	return appleDeclarationsStatusRollup.refreshDB(ctx, ds.writer(ctx), []string{hostUUID}, true)
}

// MDMAppleSetRemoveDeclarationsAsPending doesn't refresh the status rollup: NULL and pending fall in the same bucket.
func (ds *Datastore) MDMAppleSetRemoveDeclarationsAsPending(ctx context.Context, hostUUID string, declarationUUIDs []string) error {
	stmt := `
  UPDATE host_mdm_apple_declarations
  SET
    status = ?
  WHERE
    host_uuid = ?
    AND declaration_uuid IN (?)
    AND operation_type = ?
    AND status IS NULL
  `

	stmt, args, err := sqlx.In(stmt, fleet.MDMDeliveryPending, hostUUID, declarationUUIDs, fleet.MDMOperationTypeRemove)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building IN clause")
	}

	_, err = ds.writer(ctx).ExecContext(ctx, stmt, args...)
	return ctxerr.Wrap(ctx, err, "updating host declaration status to pending")
}

func (ds *Datastore) InsertMDMAppleDDMRequest(ctx context.Context, hostUUID, messageType string, rawJSON json.RawMessage) error {
	const stmt = `
INSERT INTO
    mdm_apple_declarative_requests (
        enrollment_id,
        message_type,
        raw_json
    )
VALUES
    (?, ?, ?)
`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, messageType, rawJSON); err != nil {
		return ctxerr.Wrap(ctx, err, "writing apple declarative request to db")
	}

	return nil
}

func encrypt(plainText []byte, privateKey string) ([]byte, error) {
	block, err := aes.NewCipher([]byte(privateKey))
	if err != nil {
		return nil, fmt.Errorf("create new cipher: %w", err)
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create new gcm: %w", err)
	}

	nonce := make([]byte, aesGCM.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	return aesGCM.Seal(nonce, nonce, plainText, nil), nil
}

func decrypt(encrypted []byte, privateKey string) ([]byte, error) {
	block, err := aes.NewCipher([]byte(privateKey))
	if err != nil {
		return nil, fmt.Errorf("create new cipher: %w", err)
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create new gcm: %w", err)
	}

	// Get the nonce size
	nonceSize := aesGCM.NonceSize()

	// Extract the nonce from the encrypted data
	nonce, ciphertext := encrypted[:nonceSize], encrypted[nonceSize:]

	decrypted, err := aesGCM.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypting: %w", err)
	}

	return decrypted, nil
}

func (ds *Datastore) InsertMDMConfigAssets(ctx context.Context, assets []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
	insertFunc := func(tx sqlx.ExtContext) error {
		if err := insertMDMConfigAssets(ctx, tx, assets, ds.serverPrivateKey); err != nil {
			return ctxerr.Wrap(ctx, err, "insert mdm config assets")
		}
		return nil
	}
	if tx != nil {
		return insertFunc(tx)
	}
	return ds.withRetryTxx(ctx, insertFunc)
}

func (ds *Datastore) GetAllMDMConfigAssetsByName(ctx context.Context, assetNames []fleet.MDMAssetName,
	queryerContext sqlx.QueryerContext,
) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
	if len(assetNames) == 0 {
		return nil, nil
	}

	stmt := `
SELECT
    name, value, HEX(md5_checksum) as md5_checksum
FROM
   mdm_config_assets
WHERE
    name IN (?)
	AND deletion_uuid = ''
	`

	stmt, args, err := sqlx.In(stmt, assetNames)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building sqlx.In statement")
	}

	var res []fleet.MDMConfigAsset
	if queryerContext == nil {
		queryerContext = ds.reader(ctx)
	}
	if err := sqlx.SelectContext(ctx, queryerContext, &res, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get mdm config assets by name")
	}

	if len(res) == 0 {
		return nil, notFound("MDMConfigAsset")
	}

	assetMap := make(map[fleet.MDMAssetName]fleet.MDMConfigAsset, len(res))
	for _, asset := range res {
		decryptedVal, err := decrypt(asset.Value, ds.serverPrivateKey)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, fmt.Errorf("%w: %w", fleet.ErrMDMConfigAssetUndecryptable, err), "decrypting mdm config asset %s", asset.Name)
		}

		assetMap[asset.Name] = fleet.MDMConfigAsset{Name: asset.Name, Value: decryptedVal, MD5Checksum: asset.MD5Checksum}
	}

	if len(res) < len(assetNames) {
		return assetMap, ErrPartialResult
	}

	return assetMap, nil
}

func (ds *Datastore) GetAllMDMConfigAssetsByNameIncludingDeleted(ctx context.Context, assetNames []fleet.MDMAssetName) ([]fleet.MDMConfigAsset, error) {
	if len(assetNames) == 0 {
		return nil, nil
	}

	stmt := `
SELECT
    name, value, HEX(md5_checksum) as md5_checksum
FROM
   mdm_config_assets
WHERE
    name IN (?)
ORDER BY id DESC`

	stmt, args, err := sqlx.In(stmt, assetNames)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building sqlx.In statement")
	}

	var res []fleet.MDMConfigAsset
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get mdm config assets by name including deleted")
	}

	for i, asset := range res {
		decryptedVal, err := decrypt(asset.Value, ds.serverPrivateKey)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "decrypting mdm config asset %s", asset.Name)
		}
		res[i].Value = decryptedVal
	}

	return res, nil
}

func (ds *Datastore) GetAllMDMConfigAssetsHashes(ctx context.Context, assetNames []fleet.MDMAssetName) (map[fleet.MDMAssetName]string, error) {
	if len(assetNames) == 0 {
		return nil, nil
	}

	stmt := `
SELECT name, HEX(md5_checksum) as md5_checksum
FROM mdm_config_assets
WHERE name IN (?) AND deletion_uuid = ''`

	stmt, args, err := sqlx.In(stmt, assetNames)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building sqlx.In statement")
	}

	var res []fleet.MDMConfigAsset
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get mdm config checksums by name")
	}

	if len(res) == 0 {
		return nil, notFound("MDMConfigAsset")
	}

	assetMap := make(map[fleet.MDMAssetName]string, len(res))
	for _, asset := range res {
		assetMap[asset.Name] = asset.MD5Checksum
	}

	if len(res) < len(assetNames) {
		return assetMap, ErrPartialResult
	}

	return assetMap, nil
}

func (ds *Datastore) DeleteMDMConfigAssetsByName(ctx context.Context, assetNames []fleet.MDMAssetName) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := softDeleteMDMConfigAssetsByName(ctx, tx, assetNames); err != nil {
			return ctxerr.Wrap(ctx, err, "delete mdm config assets by name")
		}

		return nil
	})
}

func (ds *Datastore) HardDeleteMDMConfigAsset(ctx context.Context, assetName fleet.MDMAssetName) error {
	stmt := `
DELETE FROM mdm_config_assets
WHERE name = ?`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, assetName)
	// ctxerr.Wrap returns nil if err is nil
	return ctxerr.Wrap(ctx, err, "hard delete mdm config asset")
}

func softDeleteMDMConfigAssetsByName(ctx context.Context, tx sqlx.ExtContext, assetNames []fleet.MDMAssetName) error {
	stmt := `
UPDATE
    mdm_config_assets
SET
    deleted_at = CURRENT_TIMESTAMP(),
	deletion_uuid = ?
WHERE
    name IN (?) AND deletion_uuid = ''
	`

	deletionUUID := uuid.New().String()

	stmt, args, err := sqlx.In(stmt, deletionUUID, assetNames)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "sqlx.In softDeleteMDMConfigAssetsByName")
	}

	_, err = tx.ExecContext(ctx, stmt, args...)
	return ctxerr.Wrap(ctx, err, "deleting mdm config assets")
}

func insertMDMConfigAssets(ctx context.Context, tx sqlx.ExtContext, assets []fleet.MDMConfigAsset, privateKey string) error {
	stmt := `
INSERT INTO mdm_config_assets
  (name, value, md5_checksum)
VALUES
  %s`

	var args []any
	var insertVals strings.Builder

	for _, a := range assets {
		encryptedVal, err := encrypt(a.Value, privateKey)
		if err != nil {
			return ctxerr.Wrap(ctx, err, fmt.Sprintf("encrypting mdm config asset %s", a.Name))
		}

		hexChecksum := md5ChecksumBytes(encryptedVal)
		insertVals.WriteString(`(?, ?, UNHEX(?)),`)
		args = append(args, a.Name, encryptedVal, hexChecksum)
	}

	stmt = fmt.Sprintf(stmt, strings.TrimSuffix(insertVals.String(), ","))

	_, err := tx.ExecContext(ctx, stmt, args...)

	return ctxerr.Wrap(ctx, err, "writing mdm config assets to db")
}

func (ds *Datastore) ReplaceMDMConfigAssets(ctx context.Context, assets []fleet.MDMConfigAsset, tx sqlx.ExtContext) error {
	replaceFunc := func(tx sqlx.ExtContext) error {
		var names []fleet.MDMAssetName
		for _, a := range assets {
			names = append(names, a.Name)
		}

		if err := softDeleteMDMConfigAssetsByName(ctx, tx, names); err != nil {
			return ctxerr.Wrap(ctx, err, "upsert mdm config assets soft delete")
		}

		if err := insertMDMConfigAssets(ctx, tx, assets, ds.serverPrivateKey); err != nil {
			return ctxerr.Wrap(ctx, err, "upsert mdm config assets insert")
		}
		return nil
	}
	if tx != nil {
		return replaceFunc(tx)
	}
	return ds.withRetryTxx(ctx, replaceFunc)
}

// ListIOSAndIPadOSToRefetch returns up to `limit` iPhones/iPads that should be
// refetched (their details haven't been updated in the given `interval`, or
// they were just enrolled and have refetch_requested=1 still waiting to be
// cleared by the DeviceInformation ack), longest-waiting first. Hosts that
// already have every refetch command outstanding are skipped.
func (ds *Datastore) ListIOSAndIPadOSToRefetch(ctx context.Context, interval time.Duration, limit int) (devices []fleet.AppleDevicesToRefetch,
	err error,
) {
	// The detail_updated_at staleness check alone skips freshly-enrolled hosts
	// (their timestamp is set to the enroll time), which would otherwise wait
	// up to `interval` before getting their first inventory. The
	// refetch_requested branch lets the next cron tick pick up brand-new
	// BYOD/manual iOS hosts (set during MDMAppleUpsertHost) and gets cleared
	// by the DeviceInformation ack handler, so we don't end up resending on
	// every tick after the first refetch.
	//
	// Offline devices never ack, so they keep their tracking rows and stale
	// detail_updated_at; without the "< 3 outstanding" filter they would fill
	// every batch. Each branch is a single (platform, refetch_requested) range
	// of idx_hosts_platform_refetch_detail read in detail_updated_at order, so
	// it stops at the limit instead of scanning every mobile host.
	const branchSelect = `
	(SELECT h.id, h.uuid, h.platform, h.refetch_requested, h.detail_updated_at
	FROM hosts h FORCE INDEX (idx_hosts_platform_refetch_detail)
		INNER JOIN nano_enrollments ne ON ne.id = h.uuid AND ne.enabled = 1
	WHERE TRIM(h.uuid) != ''
		AND (SELECT COUNT(*) FROM host_mdm_commands hmc
			WHERE hmc.host_id = h.id AND hmc.command_type IN (?)) < ?`
	const requestedBranch = branchSelect + `
		AND h.platform = ? AND h.refetch_requested = 1
	ORDER BY h.detail_updated_at
	LIMIT ?)`
	const staleBranch = branchSelect + `
		AND h.platform = ? AND h.refetch_requested = 0
		AND h.detail_updated_at < NOW() - INTERVAL ? SECOND
	ORDER BY h.detail_updated_at
	LIMIT ?)`
	const hostsStmt = `
SELECT
	c.id as host_id,
	c.uuid as uuid,
	c.platform,
	hmdm.installed_from_dep,
	hmdm.is_personal_enrollment,
	(SELECT JSON_ARRAYAGG(hmc.command_type) FROM host_mdm_commands hmc
		WHERE hmc.host_id = c.id AND hmc.command_type IN (?)) as commands_already_sent
FROM (%s
) c
	INNER JOIN host_mdm hmdm ON hmdm.host_id = c.id
ORDER BY c.refetch_requested DESC, c.detail_updated_at, c.id
LIMIT ?`

	refetchTypes := []string{
		fleet.RefetchAppsCommandUUIDPrefix,
		fleet.RefetchCertsCommandUUIDPrefix,
		fleet.RefetchDeviceCommandUUIDPrefix,
	}
	args := []any{refetchTypes}
	var branches []string
	for _, platform := range []string{"ios", "ipados", "tvos"} {
		branches = append(branches, requestedBranch, staleBranch)
		args = append(
			args,
			refetchTypes, len(refetchTypes), platform, limit,
			refetchTypes, len(refetchTypes), platform, int(interval.Seconds()), limit,
		)
	}
	args = append(args, limit)
	stmt, args, err := sqlx.In(fmt.Sprintf(hostsStmt, strings.Join(branches, " UNION ALL ")), args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In for list iOS and iPadOS to refetch")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &devices, stmt, args...); err != nil {
		return nil, err
	}

	return devices, nil
}

func (ds *Datastore) GetEnrollmentIDsWithPendingMDMAppleCommands(ctx context.Context) (uuids []string, err error) {
	const stmt = `
SELECT DISTINCT
    neq.id
FROM
    nano_enrollment_queue neq
    LEFT JOIN nano_command_results ncr ON ncr.command_uuid = neq.command_uuid
    AND ncr.id = neq.id
WHERE
    neq.active = 1
    AND ncr.status IS NULL
    AND neq.created_at >= NOW() - INTERVAL 7 DAY
    AND neq.priority IN (0, 1)
ORDER BY RAND()
LIMIT 500
`

	var deviceUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &deviceUUIDs, stmt); err != nil {
		return nil, err
	}

	return deviceUUIDs, nil
}

func (ds *Datastore) GetABMTokenByOrgName(ctx context.Context, orgName string) (*fleet.ABMToken, error) {
	tok, err := ds.getABMToken(ctx, 0, orgName, "")
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get ABM token by org name")
	}

	return tok, nil
}

func (ds *Datastore) GetABMTokenByUniqueToken(ctx context.Context, uniqueToken string) (*fleet.ABMToken, error) {
	tok, err := ds.getABMToken(ctx, 0, "", uniqueToken)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get ABM token by unique token")
	}

	return tok, nil
}

func (ds *Datastore) SaveABMToken(ctx context.Context, tok *fleet.ABMToken) error {
	const stmt = `
UPDATE
	abm_tokens
SET
	organization_name = ?,
	apple_id = ?,
	terms_expired = ?,
	renew_at = ?,
	server_uuid = NULLIF(?, ''),
	token = ?,
	macos_default_team_id = ?,
	ios_default_team_id = ?,
	ipados_default_team_id = ?,
	tvos_default_team_id = ?,
	byod_default_team_id = ?
WHERE
	id = ?`

	doubleEncTok, err := encrypt(tok.EncryptedToken, ds.serverPrivateKey)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt with datastore.serverPrivateKey")
	}

	_, err = ds.writer(ctx).ExecContext(
		ctx,
		stmt,
		tok.OrganizationName,
		tok.AppleID,
		tok.TermsExpired,
		tok.RenewAt.UTC(),
		tok.ServerUUID,
		doubleEncTok,
		tok.MacOSDefaultTeamID,
		tok.IOSDefaultTeamID,
		tok.IPadOSDefaultTeamID,
		tok.TvOSDefaultTeamID,
		tok.BYODDefaultTeamID,
		tok.ID,
	)
	return ctxerr.Wrap(ctx, err, "updating abm_token")
}

func (ds *Datastore) InsertABMToken(ctx context.Context, tok *fleet.ABMToken) (*fleet.ABMToken, error) {
	// Check that RenewAt is not zero
	if tok.RenewAt.IsZero() {
		return nil, ctxerr.New(ctx, "ABM token RenewAt date cannot be zero")
	}

	const stmt = `
INSERT INTO
	abm_tokens
	(organization_name, apple_id, terms_expired, renew_at, token, server_uuid, is_default, enrollment_url_token, macos_default_team_id, ios_default_team_id, ipados_default_team_id, tvos_default_team_id, byod_default_team_id)
VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?)
`
	doubleEncTok, err := encrypt(tok.EncryptedToken, ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "encrypt abm_token with datastore.serverPrivateKey")
	}

	urlToken, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating random token for ABM enrollment URL")
	}

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Only the first ABM token inserted is default.
		var count int
		if err := tx.QueryRowxContext(ctx, "SELECT COUNT(*) FROM abm_tokens").Scan(&count); err != nil {
			return ctxerr.Wrap(ctx, err, "counting abm_tokens")
		}

		tok.IsDefault = count == 0
		res, err := tx.ExecContext(
			ctx,
			stmt,
			tok.OrganizationName,
			tok.AppleID,
			tok.TermsExpired,
			tok.RenewAt,
			doubleEncTok,
			tok.ServerUUID,
			tok.IsDefault,
			urlToken,
			tok.MacOSDefaultTeamID,
			tok.IOSDefaultTeamID,
			tok.IPadOSDefaultTeamID,
			tok.TvOSDefaultTeamID,
			tok.BYODDefaultTeamID,
		)
		if err != nil {
			if IsDuplicate(err) {
				return &fleet.ConflictError{
					Message: fmt.Sprintf("An Apple Business Manager connection already exists for '%s'.", tok.OrganizationName),
				}
			}
			return ctxerr.Wrap(ctx, err, "inserting abm_token")
		}

		tokenID, _ := res.LastInsertId()
		tok.ID = uint(tokenID) //nolint:gosec // dismiss G115
		return nil
	}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting abm_token with retry")
	}

	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	url, err := apple_mdm.ResolveAppleMDMURL(cfg.MDMUrl())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token MDM server url")
	}

	tok.MDMServerURL = url

	return tok, nil
}

func (ds *Datastore) ListABMTokens(ctx context.Context) ([]*fleet.ABMToken, error) {
	stmt := `
SELECT
	abt.id,
	abt.organization_name,
	abt.apple_id,
	abt.terms_expired,
	abt.token_invalid,
	COALESCE(abt.server_uuid, '') AS server_uuid,
	abt.is_default,
	abt.renew_at,
	abt.token,
	abt.enrollment_url_token,
	abt.macos_default_team_id,
	abt.ios_default_team_id,
	abt.ipados_default_team_id,
	abt.tvos_default_team_id,
	abt.byod_default_team_id,
	COALESCE(t1.name, :no_team) as macos_team,
	COALESCE(t2.name, :no_team) as ios_team,
	COALESCE(t3.name, :no_team) as ipados_team,
	COALESCE(t5.name, :no_team) as tvos_team,
	COALESCE(t4.name, :no_team) as byod_team
FROM
	abm_tokens abt
LEFT OUTER JOIN
	teams t1 ON t1.id = abt.macos_default_team_id
LEFT OUTER JOIN
	teams t2 ON t2.id = abt.ios_default_team_id
LEFT OUTER JOIN
	teams t3 ON t3.id = abt.ipados_default_team_id
LEFT OUTER JOIN
	teams t4 ON t4.id = abt.byod_default_team_id
LEFT OUTER JOIN
	teams t5 ON t5.id = abt.tvos_default_team_id

	`

	stmt, args, err := sqlx.Named(stmt, map[string]any{"no_team": fleet.DisplayNameNoTeam})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list ABM tokens query from named args")
	}

	var tokens []*fleet.ABMToken
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &tokens, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list ABM tokens")
	}

	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	url, err := apple_mdm.ResolveAppleMDMURL(cfg.MDMUrl())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token MDM server url")
	}

	for _, tok := range tokens {
		tok.MDMServerURL = url

		tok.PopulateTeams()

		// decrypt the token with the serverPrivateKey, the resulting value will be
		// the token still encrypted, but just with the ABM cert and key (it is that
		// encrypted value that is stored with another layer of encryption with the
		// serverPrivateKey).
		decrypted, err := decrypt(tok.EncryptedToken, ds.serverPrivateKey)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "decrypting abm token with datastore.serverPrivateKey")
		}
		tok.EncryptedToken = decrypted
	}

	return tokens, nil
}

func (ds *Datastore) DeleteABMToken(ctx context.Context, tokenID uint) error {
	const stmt = `
DELETE FROM
	abm_tokens
WHERE ID = ?
		`

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx, stmt, tokenID); err != nil {
			return err
		}

		var count int
		if err := tx.QueryRowxContext(ctx, "SELECT COUNT(*) FROM abm_tokens").Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return nil
		}

		_, err := tx.ExecContext(ctx, "UPDATE abm_tokens SET is_default = 1")
		return err
	})
	return ctxerr.Wrap(ctx, err, "deleting ABM token")
}

func (ds *Datastore) GetABMTokenByID(ctx context.Context, tokenID uint) (*fleet.ABMToken, error) {
	tok, err := ds.getABMToken(ctx, tokenID, "", "")
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get ABM token by id")
	}

	return tok, nil
}

func (ds *Datastore) getABMToken(ctx context.Context, tokenID uint, orgName string, uniqueToken string) (*fleet.ABMToken, error) {
	stmt := `
SELECT
	abt.id,
	abt.organization_name,
	abt.apple_id,
	abt.terms_expired,
	abt.token_invalid,
	COALESCE(abt.server_uuid, '') AS server_uuid,
	abt.is_default,
	abt.renew_at,
	abt.token,
	abt.enrollment_url_token,
	abt.macos_default_team_id,
	abt.ios_default_team_id,
	abt.ipados_default_team_id,
	abt.tvos_default_team_id,
	abt.byod_default_team_id,
	COALESCE(t1.name, :no_team) as macos_team,
	COALESCE(t2.name, :no_team) as ios_team,
	COALESCE(t3.name, :no_team) as ipados_team,
	COALESCE(t5.name, :no_team) as tvos_team,
	COALESCE(t4.name, :no_team) as byod_team
FROM
	abm_tokens abt
LEFT OUTER JOIN
	teams t1 ON t1.id = abt.macos_default_team_id
LEFT OUTER JOIN
	teams t2 ON t2.id = abt.ios_default_team_id
LEFT OUTER JOIN
	teams t3 ON t3.id = abt.ipados_default_team_id
LEFT OUTER JOIN
	teams t4 ON t4.id = abt.byod_default_team_id
LEFT OUTER JOIN
	teams t5 ON t5.id = abt.tvos_default_team_id
%s
	`

	stmt, args, err := sqlx.Named(stmt, map[string]any{"no_team": fleet.DisplayNameNoTeam})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list ABM tokens query from named args")
	}

	var ident any = orgName
	clause := "WHERE abt.organization_name = ?"
	if tokenID != 0 {
		clause = "WHERE abt.id = ?"
		ident = tokenID
	} else if uniqueToken != "" {
		clause = "WHERE abt.enrollment_url_token = ?"
		ident = uniqueToken
	}

	stmt = fmt.Sprintf(stmt, clause)

	args = append(args, ident)

	var tok fleet.ABMToken
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &tok, stmt, args...); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("ABMToken"))
		}

		return nil, ctxerr.Wrap(ctx, err, "get ABM token")
	}

	// decrypt the token with the serverPrivateKey, the resulting value will be
	// the token still encrypted, but just with the ABM cert and key (it is that
	// encrypted value that is stored with another layer of encryption with the
	// serverPrivateKey).
	decrypted, err := decrypt(tok.EncryptedToken, ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "decrypting abm token with datastore.serverPrivateKey")
	}
	tok.EncryptedToken = decrypted

	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	url, err := apple_mdm.ResolveAppleMDMURL(cfg.MDMUrl())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token MDM server url")
	}

	tok.MDMServerURL = url

	tok.PopulateTeams()

	return &tok, nil
}

func (ds *Datastore) GetABMTokenCount(ctx context.Context) (int, error) {
	var count int
	const countStmt = `SELECT COUNT(*) FROM abm_tokens`

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, countStmt); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "counting existing ABM tokens")
	}

	return count, nil
}

func (ds *Datastore) SetABMTokenTermsExpiredForOrgName(ctx context.Context, orgName string, expired bool) (wasSet bool, err error) {
	const stmt = `UPDATE abm_tokens SET terms_expired = ? WHERE organization_name = ? AND terms_expired != ?`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, expired, orgName, expired)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "update abm_tokens terms_expired")
	}
	affRows, _ := res.RowsAffected()

	if affRows > 0 {
		// if it did update the row, then the previous value was the opposite of
		// expired
		wasSet = !expired
	} else {
		// if it did not update any row, then the previous value was the same
		wasSet = expired
	}
	return wasSet, nil
}

func (ds *Datastore) SetABMTokenInvalidForOrgName(ctx context.Context, orgName string, invalid bool) (wasSet bool, err error) {
	const stmt = `UPDATE abm_tokens SET token_invalid = ? WHERE organization_name = ? AND token_invalid != ?`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, invalid, orgName, invalid)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "update abm_tokens token_invalid")
	}
	affRows, _ := res.RowsAffected()

	if affRows > 0 {
		// if it did update the row, then the previous value was the opposite of
		// invalid
		wasSet = !invalid
	} else {
		// if it did not update any row, then the previous value was the same
		wasSet = invalid
	}
	return wasSet, nil
}

func (ds *Datastore) IsABMTokenInvalidForOrgName(ctx context.Context, orgName string) (bool, error) {
	const stmt = `SELECT token_invalid FROM abm_tokens WHERE organization_name = ?`

	var invalid bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &invalid, stmt, orgName); err != nil {
		if err == sql.ErrNoRows {
			return false, ctxerr.Wrap(ctx, notFound("ABMToken"))
		}
		return false, ctxerr.Wrap(ctx, err, "get abm_tokens token_invalid")
	}
	return invalid, nil
}

func (ds *Datastore) CountABMTokensWithTermsExpired(ctx context.Context) (int, error) {
	// The expectation is that abm_tokens will have few rows (we don't even
	// support pagination on the "list ABM tokens" endpoint), so this query
	// should be very fast even without index on terms_expired.
	const stmt = `SELECT COUNT(*) FROM abm_tokens WHERE terms_expired = 1`

	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, stmt); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count ABM tokens with terms expired")
	}
	return count, nil
}

func (ds *Datastore) GetABMTokenOrgNamesAssociatedWithTeam(ctx context.Context, teamID *uint) ([]string, error) {
	stmt := `
SELECT DISTINCT
	abmt.organization_name
FROM
	abm_tokens abmt
	JOIN host_dep_assignments hda ON hda.abm_token_id = abmt.id
	JOIN hosts h ON hda.host_id = h.id
WHERE
	%s
UNION
SELECT DISTINCT
	abmt.organization_name
FROM
	abm_tokens abmt
WHERE
	%s
`
	var args []any
	teamFilter := `h.team_id IS NULL`
	abmtFilter := `abmt.macos_default_team_id IS NULL OR abmt.ios_default_team_id IS NULL OR abmt.ipados_default_team_id IS NULL OR abmt.tvos_default_team_id IS NULL OR abmt.byod_default_team_id IS NULL`
	if teamID != nil {
		teamFilter = `h.team_id = ?`
		abmtFilter = `abmt.macos_default_team_id = ? OR abmt.ios_default_team_id = ? OR abmt.ipados_default_team_id = ? OR abmt.tvos_default_team_id = ? OR abmt.byod_default_team_id = ?`
		args = append(args, *teamID, *teamID, *teamID, *teamID, *teamID, *teamID)
	}

	stmt = fmt.Sprintf(stmt, teamFilter, abmtFilter)

	var orgNames []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &orgNames, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting org names for team from db")
	}

	return orgNames, nil
}

func (ds *Datastore) AddHostMDMCommands(ctx context.Context, commands []fleet.HostMDMCommand) error {
	if len(commands) == 0 {
		return nil
	}

	// A UUID-less writer must not downgrade a recorded UUID to NULL: that
	// would strip the row of its ack-matching protection and reintroduce the
	// duplicate-enqueue bug for whichever flow recorded it.
	const baseStmt = `
		INSERT INTO host_mdm_commands (host_id, command_type, command_uuid)
		VALUES %s
		ON DUPLICATE KEY UPDATE
		command_uuid = COALESCE(NULLIF(VALUES(command_uuid), ''), command_uuid)`

	// All batches commit together: callers track commands before enqueueing
	// them, so a partially applied insert would leave rows for commands that
	// were never sent.
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for i := 0; i < len(commands); i += hostMDMCommandsBatchSize {
			start := i
			end := min(i+hostMDMCommandsBatchSize, len(commands))
			totalToProcess := end - start
			const numberOfArgsPerInsert = 3 // number of ? in each VALUES clause
			// NULLIF keeps rows from non-adopting flows on the legacy NULL
			// semantics instead of storing an empty string.
			values := strings.TrimSuffix(
				strings.Repeat("(?,?,NULLIF(?, '')),", totalToProcess), ",",
			)
			stmt := fmt.Sprintf(baseStmt, values)
			args := make([]any, 0, totalToProcess*numberOfArgsPerInsert)
			for j := start; j < end; j++ {
				item := commands[j]
				args = append(
					args, item.HostID, item.CommandType, item.CommandUUID,
				)
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert into host_mdm_commands")
			}
		}
		return nil
	})
}

func (ds *Datastore) GetHostMDMCommands(ctx context.Context, hostID uint) (commands []fleet.HostMDMCommand, err error) {
	const stmt = `SELECT host_id, command_type, COALESCE(command_uuid, '') AS command_uuid FROM host_mdm_commands WHERE host_id = ?`
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &commands, stmt, hostID); err != nil {
		return nil, err
	}
	return commands, nil
}

func (ds *Datastore) RemoveHostMDMCommand(ctx context.Context, command fleet.HostMDMCommand) error {
	// Without a UUID the caller can't say which command it means, so the row
	// goes regardless — the pre-UUID semantics, kept for flows that don't
	// record UUIDs yet.
	if command.CommandUUID == "" {
		const stmt = `
			DELETE FROM host_mdm_commands
			WHERE host_id = ? AND command_type = ?`
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, command.HostID, command.CommandType); err != nil {
			return ctxerr.Wrap(ctx, err, "delete from host_mdm_commands")
		}
		return nil
	}
	// With a UUID, only the matching row is cleared: an ack of a stale
	// duplicate must not clear the tracking for the newest command still in
	// the queue. NULL rows predate UUID recording and any ack clears them.
	const stmt = `
		DELETE FROM host_mdm_commands
		WHERE host_id = ? AND command_type = ? AND (command_uuid = ? OR command_uuid IS NULL)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, command.HostID, command.CommandType, command.CommandUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "delete from host_mdm_commands by uuid")
	}
	return nil
}

func (ds *Datastore) RemoveHostMDMCommands(ctx context.Context, hostIDs []uint, commandType, commandUUID string) error {
	if len(hostIDs) == 0 {
		return nil
	}
	// Batched so the IN list stays under MySQL's 65,535 placeholder limit.
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return common_mysql.BatchProcessSimple(hostIDs, hostMDMCommandsBatchSize, func(batch []uint) error {
			// An empty commandUUID keeps the pre-UUID semantics: rows go
			// regardless. With a UUID, only rows tracking that command (or
			// pre-UUID rows) are removed, so a rollback can't delete a row
			// another flow legitimately tracked in the meantime.
			query := `
				DELETE FROM host_mdm_commands
				WHERE host_id IN (?) AND command_type = ?`
			queryArgs := []any{batch, commandType}
			if commandUUID != "" {
				query += ` AND (command_uuid = ? OR command_uuid IS NULL)`
				queryArgs = append(queryArgs, commandUUID)
			}
			stmt, args, err := sqlx.In(query, queryArgs...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build delete from host_mdm_commands")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "batch delete from host_mdm_commands")
			}
			return nil
		})
	})
}

func (ds *Datastore) RemoveHostMDMCommandByHostUUID(ctx context.Context, hostUUID, commandType string) error {
	// A join and not `host_id = (SELECT id FROM hosts WHERE uuid = ?)`: hosts.uuid carries only a
	// non-unique index, so cloned VMs and double-enrolled devices can share one, and a scalar
	// subselect would raise ER_SUBQUERY_NO_1_ROW on exactly those hosts. Clearing the command for
	// every host holding that UUID is right anyway, since the MDM enrollment is keyed by UUID.
	const stmt = `
		DELETE hmc FROM host_mdm_commands hmc
		JOIN hosts h ON h.id = hmc.host_id
		WHERE h.uuid = ? AND hmc.command_type = ?`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, commandType); err != nil {
		return ctxerr.Wrap(ctx, err, "delete from host_mdm_commands by host uuid")
	}
	return nil
}

func (ds *Datastore) CleanupHostMDMCommands(ctx context.Context) error {
	// A row with a UUID lives while that command is still outstanding in the nano
	// queue, using nano's own test (active, no result or only a NotNow) so the two
	// never disagree; matched on device_id so user-channel commands count. The
	// 1-hour grace covers a producer writing its row before enqueueing. Rows
	// without a UUID keep the old 1-day rule.
	const selectStmt = `
		SELECT hmc.host_id, hmc.command_type, hmc.command_uuid
		FROM host_mdm_commands AS hmc
		LEFT JOIN hosts h ON h.id = hmc.host_id
		WHERE h.id IS NULL
		OR (hmc.command_uuid IS NULL AND hmc.updated_at < NOW() - INTERVAL 1 DAY)
		OR (
			hmc.command_uuid IS NOT NULL
			AND hmc.updated_at < NOW() - INTERVAL 1 HOUR
			AND NOT EXISTS (
				SELECT 1
				FROM nano_enrollment_queue neq
				JOIN nano_enrollments ne ON ne.id = neq.id
				LEFT JOIN nano_command_results ncr
					ON ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid
				WHERE neq.command_uuid = hmc.command_uuid
					AND ne.device_id = h.uuid
					AND neq.active = 1
					AND (ncr.status IS NULL OR ncr.status = 'NotNow')
			)
		)
		LIMIT 50000`

	type staleRow struct {
		HostID      uint    `db:"host_id"`
		CommandType string  `db:"command_type"`
		CommandUUID *string `db:"command_uuid"`
	}
	var stale []staleRow
	// Select from the primary and delete in short batches keyed on the row's full
	// identity, so a run never holds one long DELETE and a row re-tracked since the
	// select is left alone. The LIMIT just bounds a run; the next one takes the rest.
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &stale, selectStmt); err != nil {
		return ctxerr.Wrap(ctx, err, "select stale host_mdm_commands")
	}

	const deleteStmt = `DELETE FROM host_mdm_commands WHERE %s`
	return common_mysql.BatchProcessSimple(stale, hostMDMCommandsBatchSize, func(batch []staleRow) error {
		const numberOfArgsPerRow = 3
		conds := strings.TrimSuffix(
			strings.Repeat("(host_id = ? AND command_type = ? AND command_uuid <=> ?) OR ", len(batch)), " OR ",
		)
		args := make([]any, 0, len(batch)*numberOfArgsPerRow)
		for _, r := range batch {
			args = append(args, r.HostID, r.CommandType, r.CommandUUID)
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, fmt.Sprintf(deleteStmt, conds), args...); err != nil {
			return ctxerr.Wrap(ctx, err, "batch delete stale host_mdm_commands")
		}
		return nil
	})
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

func (ds *Datastore) CleanupStaleNanoRefetchCommands(ctx context.Context, enrollmentID string, commandUUIDPrefix string, currentCommandUUID string, olderThan time.Duration) error {
	// Step 1: Get up to 3 old command UUIDs from nano_enrollment_queue for this
	// enrollment. The PK is (id, command_uuid) so filtering by id first is efficient,
	// and the LIKE prefix on command_uuid narrows within that enrollment's entries.
	// 3 may seem like too few but in load testing because of how often this runs it
	// was found that larger numbers can cause too much contention
	const selectOldCmds = `
		SELECT command_uuid FROM nano_enrollment_queue
		WHERE id = ?
		  AND command_uuid LIKE ?
		  AND command_uuid != ?
		  AND created_at < NOW() - INTERVAL ? SECOND
		LIMIT 3`

	var oldCmdUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &oldCmdUUIDs, selectOldCmds, enrollmentID, commandUUIDPrefix+"%", currentCommandUUID, int(olderThan.Seconds())); err != nil {
		return ctxerr.Wrap(ctx, err, "select old nano refetch commands")
	}
	if len(oldCmdUUIDs) == 0 {
		return nil
	}

	// Step 2: From ncr, find which of those command UUIDs have been acknowledged or
	// errored for this enrollment. The PK (id, command_uuid) makes this efficient
	// since we provide both id and the command_uuid IN list. The result must be
	// old too: a late answer to an old command is a fresh row.
	selectAckQuery, args, err := sqlx.In(`
		SELECT command_uuid FROM nano_command_results
		WHERE id = ? AND command_uuid IN (?) AND status IN ('Acknowledged', 'Error')
		  AND updated_at < NOW() - INTERVAL ? SECOND`,
		enrollmentID, oldCmdUUIDs, int(olderThan.Seconds()))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build IN query for nano command results")
	}

	var ackCmdUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ackCmdUUIDs, selectAckQuery, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select acknowledged nano command results")
	}
	if len(ackCmdUUIDs) == 0 {
		return nil
	}

	// Step 3: Delete from neq and ncr in the same transaction, scoped to this enrollment. We may not
	// need to delete in a transaction here but it's the easiest way to ensure we cleanup ncr and further
	// we absolutely must ensure we don't delete from ncr before deleting from neq to avoid command resends
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		deleteNEQ, delArgs, err := sqlx.In(
			`DELETE FROM nano_enrollment_queue WHERE id = ? AND command_uuid IN (?)`,
			enrollmentID, ackCmdUUIDs,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete neq query")
		}
		if _, err := tx.ExecContext(ctx, deleteNEQ, delArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete stale nano enrollment queue entries")
		}

		deleteNCR, delArgs, err := sqlx.In(
			`DELETE FROM nano_command_results WHERE id = ? AND command_uuid IN (?)`,
			enrollmentID, ackCmdUUIDs,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete ncr query")
		}
		if _, err := tx.ExecContext(ctx, deleteNCR, delArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete stale nano command results entries")
		}

		return nil
	})
}

func (ds *Datastore) GetMDMAppleOSUpdatesSettingsByHostSerial(ctx context.Context, serial string) (string, *fleet.AppleOSUpdateSettings, error) {
	stmt := `
SELECT
	team_id, platform
FROM
	hosts h
JOIN
	host_dep_assignments hdep ON h.id = host_id
WHERE
	h.hardware_serial = ? AND deleted_at IS NULL AND h.platform IN ('darwin', 'ios', 'ipados', 'tvos')
LIMIT 1`

	var dest struct {
		TeamID   *uint  `db:"team_id"`
		Platform string `db:"platform"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, serial); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// The host may not be an Apple host, or may not have a DEP assignment
			// yet (e.g. the enrollment request arrived before the host/DEP
			// assignment row was created or replicated). Return a not-found error
			// so callers can skip the OS updates check and allow enrollment to
			// proceed.
			return "", nil, ctxerr.Wrap(ctx, notFound("Host").WithName(serial), "getting team id for host")
		}
		return "", nil, ctxerr.Wrap(ctx, err, "getting team id for host")
	}

	var settings fleet.AppleOSUpdateSettings
	if dest.TeamID == nil {
		// use the global settings
		ac, err := ds.AppConfig(ctx)
		if err != nil {
			return "", nil, ctxerr.Wrap(ctx, err, "getting app config for os update settings")
		}
		switch dest.Platform {
		case "ios":
			settings = ac.MDM.IOSUpdates
		case "ipados":
			settings = ac.MDM.IPadOSUpdates
		case "darwin":
			settings = ac.MDM.MacOSUpdates
		case "tvos":
			settings = ac.MDM.TvOSUpdates
		default:
			return "", nil, ctxerr.New(ctx, fmt.Sprintf("unsupported platform %s", dest.Platform))
		}
	} else {
		// use the team settings
		tm, err := ds.TeamLite(ctx, *dest.TeamID)
		if err != nil {
			return "", nil, ctxerr.Wrap(ctx, err, "getting team os update settings")
		}
		switch dest.Platform {
		case "ios":
			settings = tm.Config.MDM.IOSUpdates
		case "ipados":
			settings = tm.Config.MDM.IPadOSUpdates
		case "darwin":
			settings = tm.Config.MDM.MacOSUpdates
		case "tvos":
			settings = tm.Config.MDM.TvOSUpdates
		default:
			return "", nil, ctxerr.New(ctx, fmt.Sprintf("unsupported platform %s", dest.Platform))
		}
	}

	return dest.Platform, &settings, nil
}

// ClearMDMUpcomingActivitiesDB clears the upcoming activities of the host that
// require MDM to be processed, for when MDM is turned off for the host (or
// when it turns on again, e.g. after removing the enrollment profile - it may
// not necessarily report as "turned off" in that scenario).
func (ds *Datastore) ClearMDMUpcomingActivitiesDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	// NOTE: must be updated if new activity types that require MDM are added to
	// the upcoming activities.
	const deleteUpcomingMDMActivities = `
DELETE FROM upcoming_activities
	USING upcoming_activities
		JOIN hosts h ON upcoming_activities.host_id = h.id
WHERE
	h.uuid = ? AND
	upcoming_activities.activity_type IN ('vpp_app_install', 'in_house_app_install')
`
	_, err := tx.ExecContext(ctx, deleteUpcomingMDMActivities, hostUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clearing upcoming activities")
	}

	// get the host ID for that uuid
	var hostID uint
	if err := sqlx.GetContext(ctx, tx, &hostID, "SELECT id FROM hosts WHERE uuid = ?", hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return ctxerr.Wrap(ctx, err, "load host ID by UUID")
	}

	// ensure that if there's an activity waiting to be activated, it does get
	// activated
	if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
		return ctxerr.Wrap(ctx, err, "activate next upcoming activity")
	}
	return nil
}

func (ds *Datastore) GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx context.Context, hostUUID string) (*fleet.MDMAppleEnrolledDeviceInfo, error) {
	const stmt = `
SELECT
	d.id,
	COALESCE(d.serial_number, '') as serial_number,
	d.authenticate,
	d.platform,
	d.enroll_team_id
FROM
	nano_devices d
	JOIN nano_enrollments e ON d.id = e.device_id
	LEFT OUTER JOIN hosts h ON h.uuid = d.id
WHERE
	e.type IN ('Device', 'User Enrollment (Device)') AND
	e.enabled = 1 AND
	d.id = ? AND
	h.id IS NULL
`

	var res fleet.MDMAppleEnrolledDeviceInfo
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &res, stmt, hostUUID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("NanoDevice").WithName(hostUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm apple enrolled device info")
	}
	return &res, nil
}

func (ds *Datastore) GetMDMAppleHostMDMEnrollRef(ctx context.Context, hostID uint) (string, error) {
	const stmt = `SELECT fleet_enroll_ref FROM host_mdm WHERE host_id = ?`
	var dest string
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, hostID); err != nil {
		if err == sql.ErrNoRows {
			return "", ctxerr.Wrap(ctx, notFound("HostMDMEnrollRef").WithID(hostID))
		}
		return "", ctxerr.Wrap(ctx, err, "get mdm apple host mdm enroll ref by host id")
	}
	return dest, nil
}

func (ds *Datastore) UpdateMDMAppleHostMDMEnrollRef(ctx context.Context, hostID uint, enrollRef string) (bool, error) {
	const stmt = `UPDATE host_mdm SET fleet_enroll_ref = ? WHERE host_id = ?`
	r, err := ds.writer(ctx).ExecContext(ctx, stmt, enrollRef, hostID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "update mdm apple host mdm enroll ref by host id")
	}
	n, _ := r.RowsAffected()

	return n > 0, nil
}

func (ds *Datastore) DeactivateMDMAppleHostSCEPRenewCommands(ctx context.Context, hostUUID string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var cmdUUIDs []string

		selectStmt := `SELECT renew_command_uuid FROM nano_cert_auth_associations WHERE id = ? AND renew_command_uuid IS NOT NULL`
		if err := sqlx.SelectContext(ctx, tx, &cmdUUIDs, selectStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "get mdm apple host scep renew commands info")
		}
		if len(cmdUUIDs) == 0 {
			ds.logger.InfoContext(ctx, "no active scep renew commands to deactivate for host", "host_uuid", hostUUID)
			return nil
		}

		ds.logger.InfoContext(ctx, "deactivating scep renew commands for host", "host_uuid", hostUUID, "command_uuids", fmt.Sprintf("%v", cmdUUIDs))

		clearStmt := `UPDATE nano_cert_auth_associations SET renew_command_uuid = NULL WHERE id = ?`
		if _, err := tx.ExecContext(ctx, clearStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm apple host scep renew commands: clear renew_command_uuid")
		}

		deactivateStmt, args, err := sqlx.In(`UPDATE nano_enrollment_queue SET active = 0 WHERE id = ? AND command_uuid IN(?)`, hostUUID, cmdUUIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm apple host scep renew commands: build query")
		}
		if _, err := tx.ExecContext(ctx, deactivateStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm apple host scep renew commands: deactivate in enrollment queue")
		}

		return nil
	})
}

func (ds *Datastore) CancelHostMDMCommand(ctx context.Context, host *fleet.Host, commandUUID string) (string, error) {
	var requestType string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Cancelable command types are only ever enqueued on the device
		// channel, whose enrollment id is the host UUID — scoping on it also
		// makes another host's command a not-found.
		var cmd struct {
			RequestType       string `db:"request_type"`
			Active            bool   `db:"active"`
			HasTerminalResult bool   `db:"has_terminal_result"`
		}
		const selStmt = `
SELECT
	nc.request_type,
	neq.active,
	EXISTS (
		SELECT 1 FROM nano_command_results ncr
		WHERE ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid AND ncr.status != 'NotNow'
	) AS has_terminal_result
FROM nano_enrollment_queue neq
JOIN nano_commands nc ON nc.command_uuid = neq.command_uuid
WHERE neq.id = ? AND neq.command_uuid = ?`
		switch err := sqlx.GetContext(ctx, tx, &cmd, selStmt, host.UUID, commandUUID); {
		case errors.Is(err, sql.ErrNoRows):
			return ctxerr.Wrap(ctx, notFound("HostMDMCommand"))
		case err != nil:
			return ctxerr.Wrap(ctx, err, "get mdm command to cancel")
		}
		if !cmd.Active {
			// consistent with the unified queue, a second cancel of the same
			// command is a not-found
			return ctxerr.Wrap(ctx, notFound("HostMDMCommand"))
		}
		if _, ok := fleet.CancelableAppleMDMRequestTypes[cmd.RequestType]; !ok {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: "Couldn't cancel. Only lock, wipe, and clear passcode commands can be canceled.",
			})
		}
		if cmd.HasTerminalResult {
			return ctxerr.Wrap(ctx, &fleet.BadRequestError{
				Message: "Couldn't cancel. The command has already run on the host.",
			})
		}
		requestType = cmd.RequestType

		// The terminal-result guard is re-checked inside the UPDATE because
		// StoreCommandReport writes nano_command_results without touching the
		// queue row, so an in-flight result can land between the SELECT above
		// and here. Whichever lands first wins: result first → the cancel
		// aborts below and the normal ack pipeline proceeds untouched;
		// deactivation first → the late ack takes the restore path in
		// UpdateHostLockWipeStatusFromAppleMDMResult.
		const cancelStmt = `
UPDATE nano_enrollment_queue neq
SET neq.active = 0
WHERE neq.id = ? AND neq.command_uuid = ? AND neq.active = 1
	AND NOT EXISTS (
		SELECT 1 FROM nano_command_results ncr
		WHERE ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid AND ncr.status != 'NotNow'
	)`
		res, err := tx.ExecContext(ctx, cancelStmt, host.UUID, commandUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm command to cancel")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// lost a race since the SELECT: either a terminal result landed
			// (the command ran) or a concurrent cancel deactivated the row
			var terminal bool
			if err := sqlx.GetContext(ctx, tx, &terminal,
				`SELECT EXISTS (SELECT 1 FROM nano_command_results WHERE id = ? AND command_uuid = ? AND status != 'NotNow')`,
				host.UUID, commandUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "disambiguate mdm command cancel conflict")
			}
			if terminal {
				return ctxerr.Wrap(ctx, &fleet.BadRequestError{
					Message: "Couldn't cancel. The command has already run on the host.",
				})
			}
			return ctxerr.Wrap(ctx, notFound("HostMDMCommand"))
		}

		// Clear the host's pending lock/wipe bookkeeping, but only when it
		// points at this very command: raw commands sent via POST /commands/run
		// never write host_mdm_actions, and a ref set by a newer command must
		// not be touched. Only the matched columns are NULLed so the rest of
		// the row (fleet_platform, other refs) survives.
		var clearStmt string
		switch cmd.RequestType {
		case "DeviceLock", fleet.EnableLostModeCmdName:
			clearStmt = `UPDATE host_mdm_actions SET lock_ref = NULL, unlock_pin = NULL WHERE host_id = ? AND lock_ref = ?`
		case "EraseDevice":
			clearStmt = `UPDATE host_mdm_actions SET wipe_ref = NULL WHERE host_id = ? AND wipe_ref = ?`
		default:
			// ClearPasscode has no host_mdm_actions reference on Apple hosts
			return nil
		}
		if _, err := tx.ExecContext(ctx, clearStmt, host.ID, commandUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "clear host_mdm_actions ref for canceled mdm command")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return requestType, nil
}

func (ds *Datastore) ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx context.Context, limit int) ([]string, error) {
	const stmt = `
SELECT
	d.id
FROM
	nano_devices d
	JOIN nano_enrollments e ON d.id = e.device_id
	LEFT OUTER JOIN hosts h ON h.uuid = d.id
WHERE
	e.type IN ('Device', 'User Enrollment (Device)') AND
	e.enabled = 1 AND
	d.platform IN ('ios', 'ipados', 'tvos') AND
	h.id IS NULL
LIMIT ?
`

	var res []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, limit); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list mdm apple enrolled but deleted iDevices")
	}
	return res, nil
}

func (ds *Datastore) GetNanoMDMEnrollmentDetails(ctx context.Context, hostUUID string) (*fleet.NanoMDMEnrollmentDetails, error) {
	// We are specifically only looking at the singular device enrollment row and not the
	// potentially many user enrollment rows that will exist for a given device. The device
	// enrollment row is the only one that gets regularly updated with the last seen time. Along
	// those same lines authenticate_at gets updated only at the authenticate step during the
	// enroll process and as such is a good indicator of the last enrollment or reenrollment.
	query := `
	SELECT nd.authenticate_at, nst.seen_time AS last_seen_at, ne.hardware_attested, nd.unlock_token,
	  nd.bootstrap_token_b64 IS NOT NULL AS bootstrap_token_escrowed,
	  ne.type AS enrollment_type,
	  ne.enabled
	FROM nano_devices nd
	  INNER JOIN nano_enrollments ne ON ne.id = nd.id
	  LEFT JOIN nano_seen_times nst ON nst.id = ne.id
	WHERE ne.type IN ('Device', 'User Enrollment (Device)') AND nd.id = ?`
	var row struct {
		AuthenticateAt         *time.Time `db:"authenticate_at"`
		LastSeenAt             *time.Time `db:"last_seen_at"`
		HardwareAttested       bool       `db:"hardware_attested"`
		UnlockToken            []byte     `db:"unlock_token"`
		BootstrapTokenEscrowed bool       `db:"bootstrap_token_escrowed"`
		EnrollmentType         string     `db:"enrollment_type"`
		Enabled                bool       `db:"enabled"`
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &row, query, hostUUID)
	if err == sql.ErrNoRows {
		return &fleet.NanoMDMEnrollmentDetails{}, nil
	}
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get mdm enrollment times")
	}
	res := &fleet.NanoMDMEnrollmentDetails{
		LastMDMEnrollmentTime:  row.AuthenticateAt,
		LastMDMSeenTime:        row.LastSeenAt,
		HardwareAttested:       row.HardwareAttested,
		BootstrapTokenEscrowed: row.BootstrapTokenEscrowed,
		EnrollmentType:         row.EnrollmentType,
		Enabled:                row.Enabled,
	}
	if len(row.UnlockToken) > 0 {
		decrypted := nanomdm_mysql.DecryptOrPassthrough(row.UnlockToken, ds.serverPrivateKey)
		s := string(decrypted)
		res.UnlockToken = &s
	}
	return res, nil
}

func (ds *Datastore) AssociateHostMDMIdPAccount(ctx context.Context, hostUUID, idpAcctUUID string) (string, error) {
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		previousAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, hostUUID, idpAcctUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "associate host mdm idp account")
		}

		// get the host ID from the UUID to reconcile IdP accounts
		var hostID uint
		err = sqlx.GetContext(ctx, tx, &hostID, `SELECT id FROM hosts WHERE uuid = ?`, hostUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host ID for IdP reconciliation")
		}

		// reconcile IdP accounts after association is created
		if hostID > 0 {
			_, err = reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, hostID)
			if err != nil {
				// log error but don't fail, matches Apple enrollment pattern
				ds.logger.ErrorContext(ctx, "failed to reconcile IdP accounts after association",
					"err", err, "host_id", hostID, "host_uuid", hostUUID)
			}
		}

		return nil
	})
	if err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

func (ds *Datastore) ReconcileMDMAppleEnrollRef(ctx context.Context, enrollRef string, machineInfo *fleet.MDMAppleMachineInfo) (string, string, error) {
	if machineInfo == nil {
		ds.logger.InfoContext(ctx, "reconcile mdm apple enroll ref: machine info is nil")
		return "", "", ctxerr.New(ctx, "machine info is nil")
	}

	var previousAcctUUID string
	if enrollRef == "" {
		// delete from host_mdm_idp_accounts if enrollRef is empty, which indicates a new enrollment without IDP.
		// we do this outside the transaction to avoid breaking the getMDMAppleLegacyEnrollRefDB logic, if we fail here.
		if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			var err error
			previousAcctUUID, err = getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, machineInfo.UDID)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `DELETE FROM host_mdm_idp_accounts WHERE host_uuid = ?`, machineInfo.UDID)
			return err
		}); err != nil {
			// log the error, but let the flow continue
			ds.logger.ErrorContext(ctx, "failed to delete host mdm idp account association for empty enroll ref", "err", err, "host_uuid", machineInfo.UDID)
			previousAcctUUID = ""
		}
	}

	var result, replacedAcctUUID string
	// TODO: maybe we don't need a transaction here?
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if enrollRef != "" {
			// only associate if we have a non-empty enroll ref, to avoid empty account_uuid in table.
			var err error
			replacedAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, machineInfo.UDID, enrollRef)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "associate host mdm idp account")
			}
		}

		legacyRef, err := getMDMAppleLegacyEnrollRefDB(ctx, tx, ds.logger, machineInfo.UDID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get mdm apple legacy enroll ref")
		}
		result = legacyRef
		return nil
	})
	if err != nil {
		// The removal above is already committed, so it is still reported; a new
		// link rolls back with this transaction.
		return "", previousAcctUUID, err
	}
	if enrollRef != "" {
		previousAcctUUID = replacedAcctUUID
	}
	return result, previousAcctUUID, nil
}

func (ds *Datastore) AssociateHostMDMIdPAccountFromSSO(ctx context.Context, hostUUID string, acctUUID string, replaceExisting bool) (string, error) {
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		previousAcctUUID, err = getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, hostUUID)
		if err != nil {
			return err
		}
		if replaceExisting || previousAcctUUID == "" {
			return upsertHostMDMIdPAccountDB(ctx, tx, hostUUID, acctUUID)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

// associateHostMDMIdPAccountDB links the host to the account and returns the
// account it was linked to before, empty if none.
func associateHostMDMIdPAccountDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string, acctUUID string) (string, error) {
	previousAcctUUID, err := getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, hostUUID)
	if err != nil {
		return "", err
	}
	if err := upsertHostMDMIdPAccountDB(ctx, tx, hostUUID, acctUUID); err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

// getHostMDMIdPAccountUUIDForUpdateDB locks the (possibly absent) row so a
// concurrent write cannot slip in between this read and the caller's write.
func getHostMDMIdPAccountUUIDForUpdateDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) (string, error) {
	var acctUUID string
	err := sqlx.GetContext(ctx, tx, &acctUUID,
		`SELECT account_uuid FROM host_mdm_idp_accounts WHERE host_uuid = ? FOR UPDATE`, hostUUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", ctxerr.Wrap(ctx, err, "get existing host mdm idp account")
	}
	return acctUUID, nil
}

func upsertHostMDMIdPAccountDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string, acctUUID string) error {
	const stmt = `
INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid)
VALUES (?, ?)
ON DUPLICATE KEY UPDATE
	account_uuid = VALUES(account_uuid)`

	_, err := tx.ExecContext(ctx, stmt, hostUUID, acctUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "associate host mdm idp account")
	}
	return nil
}

func getMDMAppleLegacyEnrollRefDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, hostUUID string) (string, error) {
	const stmt = `SELECT enroll_ref FROM legacy_host_mdm_enroll_refs WHERE host_uuid = ?`

	var enrollRefs []string
	if err := sqlx.SelectContext(ctx, tx, &enrollRefs, stmt, hostUUID); err != nil {
		return "", ctxerr.Wrap(ctx, err, "get mdm apple legacy enroll ref")
	}

	var result string
	if len(enrollRefs) > 0 {
		// if we have more than one ref, we'll just use the first one
		result = enrollRefs[0]
	}
	if len(enrollRefs) > 1 {
		// this should not happen, but if it does we want to know about it
		logger.InfoContext(ctx, "host uuid has multiple legacy enroll refs", "host_uuid", hostUUID, "enroll_refs", fmt.Sprintf("%+v", enrollRefs))
	}

	return result, nil
}

func (ds *Datastore) GetMDMIdPAccountsByHostUUIDs(ctx context.Context, hostUUIDs []string) (map[string]*fleet.MDMIdPAccount, error) {
	type HostMDMIDPAccountRow struct {
		fleet.MDMIdPAccount
		HostUUID string `db:"host_uuid"`
	}
	stmt := `
SELECT
	mia.uuid, mia.username, mia.fullname, mia.email, hmia.host_uuid
FROM
	mdm_idp_accounts mia
INNER JOIN
	host_mdm_idp_accounts hmia ON hmia.account_uuid = mia.uuid
WHERE
	hmia.host_uuid IN (?)`
	stmt, args, err := sqlx.In(stmt, hostUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "prepare get mdm idp accounts by host uuids")
	}
	res := []*HostMDMIDPAccountRow{}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, args...)
	if err != nil {
		return nil, err
	}
	// map the results to a map of host UUIDs to MDMIdPAccount
	idpAccounts := make(map[string]*fleet.MDMIdPAccount, len(res))
	for _, row := range res {
		idpAccounts[row.HostUUID] = &row.MDMIdPAccount
	}
	return idpAccounts, nil
}

func (ds *Datastore) GetMDMIdPAccountByHostUUID(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
	return getMDMIdPAccountByHostUUID(ctx, ds.reader(ctx), hostUUID)
}

func getMDMIdPAccountByHostUUID(ctx context.Context, q sqlx.QueryerContext, hostUUID string) (*fleet.MDMIdPAccount, error) {
	stmt := `
SELECT
	uuid, username, fullname, email
FROM
	mdm_idp_accounts
WHERE
	uuid = (SELECT account_uuid FROM host_mdm_idp_accounts WHERE host_uuid = ?)`

	var idp fleet.MDMIdPAccount
	if err := sqlx.GetContext(ctx, q, &idp, stmt, hostUUID); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // TODO: maybe return a not found error?
		}
		return nil, ctxerr.Wrap(ctx, err, "get host mdm idp account")
	}

	return &idp, nil
}

func (ds *Datastore) GetLatestAppleMDMCommandOfType(ctx context.Context, hostUUID string, commandType string) (*fleet.MDMCommand, error) {
	const stmt = `
	SELECT id as host_uuid, command_uuid, request_type FROM nano_view_queue WHERE id = ? AND request_type = ? ORDER BY created_at DESC LIMIT 1
	`

	var cmd fleet.MDMCommand
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &cmd, stmt, hostUUID, commandType); err != nil {
		if err == sql.ErrNoRows {
			return nil, notFound("MDMCommand")
		}
		return nil, ctxerr.Wrap(ctx, err, "get latest apple mdm command of type")
	}

	return &cmd, nil
}

func (ds *Datastore) SetLockCommandForLostModeCheckin(ctx context.Context, hostID uint, commandUUID string) error {
	// We know we can insert here, as this is only called when processing a
	// a new iphone/ipad checkin with lost mode enabled.
	const stmt = `
	INSERT INTO host_mdm_actions (host_id, lock_ref)
	VALUES (?, ?)
	`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, hostID, commandUUID)
	return ctxerr.Wrap(ctx, err, "set lock ref for lost mode checkin")
}

func (ds *Datastore) InsertHostLocationData(ctx context.Context, locData fleet.HostLocationData) error {
	const stmt = `
		INSERT INTO host_last_known_locations
			(host_id, latitude, longitude)
		VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE
			latitude = VALUES(latitude),
			longitude = VALUES(longitude)
	`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, locData.HostID, locData.Latitude, locData.Longitude)
	return ctxerr.Wrap(ctx, err, "insert host location data")
}

func (ds *Datastore) GetHostLocationData(ctx context.Context, hostID uint) (*fleet.HostLocationData, error) {
	var ret fleet.HostLocationData

	err := sqlx.GetContext(ctx, ds.reader(ctx), &ret, "SELECT host_id, latitude, longitude FROM host_last_known_locations WHERE host_id = ?", hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("HostLocation"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host location data")
	}

	return &ret, nil
}

func (ds *Datastore) DeleteHostLocationData(ctx context.Context, hostID uint) error {
	const stmt = `
	 	DELETE FROM host_last_known_locations WHERE host_id = ?
	`
	_, err := ds.writer(ctx).ExecContext(ctx, stmt, hostID)
	return ctxerr.Wrap(ctx, err, "delete host location data")
}

func (ds *Datastore) IsAppleEnrollmentRenewalCommand(ctx context.Context, commandUUID, hostUUID string) (bool, error) {
	const stmt = `SELECT EXISTS(SELECT 1 FROM nano_cert_auth_associations WHERE renew_command_uuid = ? AND id = ? ORDER BY created_at DESC LIMIT 1)`

	var exists bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &exists, stmt, commandUUID, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "check if command is apple enrollment renewal")
	}

	return exists, nil
}

// appleHostRefsForMDMReset are the tables referenced by host ids.
// These tables are cleared when the host is re-enrolled.
var appleHostRefsForMDMReset = []string{
	"label_membership",
	"host_disks",
	"host_mdm_commands",
	"host_batteries",
	"host_operating_system",
	"host_certificates",
	"host_issues",
	"host_last_known_locations",
	"host_munki_info",
	"host_munki_issues",
}

func (ds *Datastore) MDMAppleResetOnReenrollment(ctx context.Context, hostUUID string, preserveHostActivities bool) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var hosts []fleet.Host
		err := sqlx.SelectContext(
			ctx, tx, &hosts,
			`SELECT id, platform FROM hosts WHERE uuid = ?`, hostUUID,
		)
		switch {
		case err != nil:
			return ctxerr.Wrap(ctx, err, "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) == 0:
			return ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID), "resetting mdm enrollment: getting host info from UUID")
		case len(hosts) > 1:
			// This shouldn't happen, but if it does, we log the IDs of the hosts
			// with the same UUID for debugging purposes.
			hostIDs := make([]uint, len(hosts))
			for i, host := range hosts {
				hostIDs[i] = host.ID
			}
			ds.logger.InfoContext(ctx, "multiple hosts found with the same uuid", "host_ids", fmt.Sprintf("%v", hostIDs), "processed_host_id", hosts[0].ID)
		}
		host := hosts[0]

		if _, err := ds.batchCancelAllHostUpcomingActivities(ctx, tx, host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "cancel upcoming activities for mdm reset", "host_uuid", hostUUID)
		}

		for _, table := range appleHostRefsForMDMReset {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE host_id = ?", table), host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, fmt.Sprintf("clear %s for mdm reset", table), "host_uuid", hostUUID)
			}
		}
		if err := upsertMDMAppleHostLabelMembershipDB(ctx, tx, ds.logger, host); err != nil {
			return ctxerr.Wrap(ctx, err, "restore builtin label memberships for mdm reset", "host_uuid", hostUUID)
		}

		// Reset label_updated_at to the "never" sentinel (2000-01-01 UTC) so the
		// exclude-any dynamic-label guard treats the cleared memberships as
		// not-yet-reported instead of trusting them until the next label report.
		if _, err := tx.ExecContext(ctx, `UPDATE hosts SET label_updated_at = ? WHERE id = ?`,
			common_mysql.GetDefaultNonZeroTime(), host.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "reset label_updated_at for mdm reset", "host_uuid", hostUUID)
		}

		// Hide results from before the wipe from the host's current install and script statuses; the rows
		// stay so past activities can still show their details.
		for _, table := range []string{
			"host_software_installs",
			"host_vpp_software_installs",
			"host_in_house_software_installs",
			"host_script_results",
		} {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET removed = 1 WHERE host_id = ? AND removed = 0", table), host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, fmt.Sprintf("hide %s for mdm reset", table), "host_uuid", hostUUID)
			}
		}

		// Clear the PSSO registration (keys cascade) so an ADE re-enrollment
		// starts from fresh device keys.
		if _, err := tx.ExecContext(ctx, "DELETE FROM mdm_apple_psso_devices WHERE host_uuid = ?", hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "clear psso registration for mdm reset", "host_uuid", hostUUID)
		}

		if !preserveHostActivities {
			if err := ds.clearHostActivitiesForAppleMDMReset(ctx, tx, hostUUID, host.ID); err != nil {
				return ctxerr.Wrap(ctx, err, "clear host activities for mdm reset")
			}
		}

		return nil
	})
}

func (ds *Datastore) clearHostActivitiesForAppleMDMReset(ctx context.Context, tx sqlx.ExtContext, hostUUID string, hostID uint) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM activity_host_past WHERE host_id = ?", hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "clear past host activities for mdm reset", "host_id", fmt.Sprintf("%d", hostID), "host_uuid", hostUUID)
	}

	if _, err := tx.ExecContext(ctx, "UPDATE nano_enrollment_queue SET active = 0 WHERE active = 1 AND id IN (SELECT id FROM nano_enrollments WHERE device_id = ?)", hostUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "deactivate nano enrollment queue for mdm reset", "host_uuid", hostUUID)
	}

	return nil
}

func (ds *Datastore) HasAppleUpdateConfigProfileConfigured(ctx context.Context, teamID uint) (bool, error) {
	const stmt = `
	SELECT COUNT(*) > 0 FROM mdm_configuration_profile_update_settings mcpus
    	INNER JOIN mdm_apple_declarations mad ON mad.declaration_uuid = mcpus.apple_declaration_uuid
	WHERE mad.team_id = ?`

	var configured bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &configured, stmt, teamID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check if apple update config profile is configured")
	}

	return configured, nil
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

// trackAppleUpdateConfigProfileDB records declUUID as the team's OS-update
// declaration within the caller's transaction
func trackAppleUpdateConfigProfileDB(ctx context.Context, tx sqlx.ExtContext, teamID uint, declUUID string) error {
	const insertStmt = `INSERT INTO mdm_configuration_profile_update_settings (apple_declaration_uuid) VALUES (?)
		ON DUPLICATE KEY UPDATE apple_declaration_uuid = apple_declaration_uuid`
	if _, err := tx.ExecContext(ctx, insertStmt, declUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "inserting software update profile")
	}
	return nil
}

// untrackAppleUpdateConfigProfileDB removes declUUID's OS-update tracking row
// within the caller's transaction
func untrackAppleUpdateConfigProfileDB(ctx context.Context, tx sqlx.ExtContext, declUUID string) error {
	const stmt = `DELETE FROM mdm_configuration_profile_update_settings WHERE apple_declaration_uuid = ?`
	if _, err := tx.ExecContext(ctx, stmt, declUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting software update profile tracking")
	}
	return nil
}

func (ds *Datastore) InsertADUEEnrollmentChallenge(ctx context.Context, abmTokenID *uint, idpAccountUUID string, expiration time.Duration) (challenge string, err error) {
	if expiration.Seconds() <= 0 {
		return "", ctxerr.New(ctx, "challenge expiration must be greater than zero")
	}

	if idpAccountUUID == "" {
		return "", ctxerr.New(ctx, "idp account uuid is required")
	}

	challengeBytes, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generating ADUE enrollment challenge")
	}
	challenge = string(challengeBytes)

	expireAt := time.Now().Add(expiration)
	const stmt = `INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at) VALUES (?, ?, ?, ?)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, fleetcrypto.HashToken(challenge), abmTokenID, idpAccountUUID, expireAt); err != nil {
		return "", ctxerr.Wrap(ctx, err, "inserting ADUE enrollment challenge")
	}

	return challenge, nil
}

func (ds *Datastore) GetADUEEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.ADUEEnrollmentChallenge, error) {
	const stmt = `SELECT id, abm_token_id, idp_account_uuid, expires_at, used_at FROM mdm_adue_enrollment_challenges WHERE challenge_hash = ?`
	var adueChallenge fleet.ADUEEnrollmentChallenge
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &adueChallenge, stmt, fleetcrypto.HashToken(challenge)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("ADUEEnrollmentChallenge"))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting ADUE enrollment challenge with lock")
	}
	return &adueChallenge, nil
}

func (ds *Datastore) getADUEEnrollmentChallengeForWrite(ctx context.Context, tx sqlx.QueryerContext, challenge string) (*fleet.ADUEEnrollmentChallenge, error) {
	const stmt = `SELECT id, abm_token_id, idp_account_uuid, expires_at, used_at FROM mdm_adue_enrollment_challenges WHERE challenge_hash = ? FOR UPDATE`
	var adueChallenge fleet.ADUEEnrollmentChallenge
	if err := sqlx.GetContext(ctx, tx, &adueChallenge, stmt, fleetcrypto.HashToken(challenge)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("ADUEEnrollmentChallenge"))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting ADUE enrollment challenge with lock")
	}
	return &adueChallenge, nil
}

func (ds *Datastore) ConsumeADUEEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.ADUEEnrollmentChallenge, error) {
	var enrollChallenge *fleet.ADUEEnrollmentChallenge
	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		chall, err := ds.getADUEEnrollmentChallengeForWrite(ctx, tx, challenge)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "fetching account driven enrollment challenge")
		}

		if chall == nil {
			// It should not be nil, as that would have produced an error, but better safe than sorry.
			return ctxerr.New(ctx, "account driven enrollment challenge not found")
		}

		enrollChallenge = chall

		if enrollChallenge.UsedAt != nil {
			return &fleet.BadRequestError{
				Message: "account driven enrollment challenge can only be used once",
			}
		}

		if time.Now().After(enrollChallenge.ExpiresAt) {
			return &fleet.BadRequestError{
				Message: "account driven enrollment challenge has expired",
			}
		}
		const stmt = `UPDATE mdm_adue_enrollment_challenges SET used_at = NOW() WHERE id = ? AND used_at IS NULL`
		if _, err := tx.ExecContext(ctx, stmt, enrollChallenge.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "consuming ADUE enrollment challenge")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return enrollChallenge, nil
}

func (ds *Datastore) CleanupExpiredADUEEnrollmentChallenges(ctx context.Context) error {
	const stmt = `DELETE FROM mdm_adue_enrollment_challenges WHERE expires_at < NOW() - INTERVAL 24 HOUR`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up expired ADUE enrollment challenges")
	}
	return nil
}

func (ds *Datastore) InsertMDMAppleDEPEnrollmentChallenge(ctx context.Context, idpAccountUUID, hardwareSerial, hostUUID string, expiration time.Duration) (string, error) {
	if expiration <= 0 {
		return "", ctxerr.New(ctx, "challenge expiration must be greater than zero")
	}
	if idpAccountUUID == "" || hardwareSerial == "" || hostUUID == "" {
		return "", ctxerr.New(ctx, "idp account uuid, hardware serial and host uuid are required")
	}

	challengeBytes, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generating automatic enrollment challenge")
	}
	challenge := string(challengeBytes)

	const stmt = `
INSERT INTO mdm_apple_dep_enrollment_challenges
	(challenge_hash, idp_account_uuid, hardware_serial, host_uuid, expires_at)
VALUES
	(?, ?, ?, ?, NOW(6) + INTERVAL ? MICROSECOND)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, fleetcrypto.HashToken(challenge), idpAccountUUID, hardwareSerial, hostUUID, expiration.Microseconds()); err != nil {
		return "", ctxerr.Wrap(ctx, err, "inserting automatic enrollment challenge")
	}
	return challenge, nil
}

func (ds *Datastore) GetMDMAppleDEPEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.MDMAppleDEPEnrollmentChallenge, error) {
	return getMDMAppleDEPEnrollmentChallengeDB(ctx, ds.reader(ctx), challenge)
}

func getMDMAppleDEPEnrollmentChallengeDB(ctx context.Context, q sqlx.QueryerContext, challenge string) (*fleet.MDMAppleDEPEnrollmentChallenge, error) {
	const stmt = `
SELECT id, idp_account_uuid, hardware_serial, host_uuid, expires_at, used_at
FROM mdm_apple_dep_enrollment_challenges
WHERE challenge_hash = ?`
	var chal fleet.MDMAppleDEPEnrollmentChallenge
	if err := sqlx.GetContext(ctx, q, &chal, stmt, fleetcrypto.HashToken(challenge)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleDEPEnrollmentChallenge"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get automatic enrollment challenge")
	}
	return &chal, nil
}

func (ds *Datastore) ConsumeMDMAppleDEPEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.MDMAppleDEPEnrollmentChallenge, error) {
	// A single conditional UPDATE decides which of several concurrent
	// redemptions gets the challenge.
	const stmt = `
UPDATE mdm_apple_dep_enrollment_challenges
SET used_at = NOW(6)
WHERE challenge_hash = ? AND used_at IS NULL AND expires_at > NOW(6)`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, fleetcrypto.HashToken(challenge))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "consume automatic enrollment challenge")
	}
	consumed, err := res.RowsAffected()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "consume automatic enrollment challenge rows affected")
	}

	chal, err := getMDMAppleDEPEnrollmentChallengeDB(ctx, ds.writer(ctx), challenge)
	if err != nil {
		return nil, err
	}
	if consumed == 0 {
		reason := "expired"
		if chal.UsedAt != nil {
			reason = "already used"
		}
		return nil, ctxerr.Wrap(ctx, notFound("MDMAppleDEPEnrollmentChallenge"), "automatic enrollment challenge "+reason)
	}
	return chal, nil
}

func (ds *Datastore) CleanupExpiredMDMAppleDEPEnrollmentChallenges(ctx context.Context) error {
	const stmt = `DELETE FROM mdm_apple_dep_enrollment_challenges WHERE expires_at < NOW(6) - INTERVAL 24 HOUR`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up expired automatic enrollment challenges")
	}
	return nil
}

func (ds *Datastore) GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx context.Context, teamID *uint) ([]string, error) {
	if teamID == nil {
		// This should never be called with a nil teamID, as its primary purpose is to handle cleaning up team references
		return nil, ctxerr.New(ctx, "teamID is required")
	}

	var orgNames []string
	const stmt = `
	SELECT organization_name
		FROM abm_tokens
	WHERE macos_default_team_id = ? OR ios_default_team_id = ? OR ipados_default_team_id = ? OR tvos_default_team_id = ? OR byod_default_team_id = ?
	`
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &orgNames, stmt, *teamID, *teamID, *teamID, *teamID, *teamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token org names associated by default teams")
	}

	return orgNames, nil
}

// Older servers can replace a declaration without clearing its stored data.
// Only an exact placeholder in the current declaration authorizes those bytes.
const appleAssetHasData = `(a.data IS NOT NULL AND COALESCE(CAST(JSON_UNQUOTE(JSON_EXTRACT(a.raw_json, '$.Payload.Reference.DataURL')) AS BINARY)
	IN ('$FLEET_VAR_ASSET_DATA_URL', '${FLEET_VAR_ASSET_DATA_URL}'), FALSE))`

func (ds *Datastore) ListAppleDDMAssets(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) {
	if teamID == nil {
		teamID = new(uint(0))
	}

	assets := []*fleet.DDMAsset{}
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &assets, `SELECT asset_uuid, team_id, identifier, name, token, created_at, uploaded_at, `+appleAssetHasData+` AS has_data
		FROM mdm_apple_declaration_assets a WHERE team_id = ?`, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing apple ddm assets")
	}
	return assets, nil
}

func (ds *Datastore) GetAppleDDMAsset(ctx context.Context, assetUUID string) (*fleet.DDMAsset, error) {
	if assetUUID == "" {
		return nil, ctxerr.New(ctx, "asset UUID is required")
	}

	var asset fleet.DDMAsset
	err := sqlx.GetContext(ctx, ds.reader(ctx), &asset, `SELECT asset_uuid, team_id, identifier, name, token, created_at, uploaded_at, `+appleAssetHasData+` AS has_data
		FROM mdm_apple_declaration_assets a WHERE asset_uuid = ?`, assetUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("Asset").WithName(assetUUID)
		}
		return nil, ctxerr.Wrap(ctx, err, "getting apple ddm asset")
	}
	return &asset, nil
}

func (ds *Datastore) GetAppleDDMAssetForDownload(ctx context.Context, assetUUID string) (*fleet.DownloadableDDMAsset, error) {
	if assetUUID == "" {
		return nil, ctxerr.New(ctx, "asset UUID is required")
	}

	var asset fleet.DownloadableDDMAsset
	err := sqlx.GetContext(ctx, ds.reader(ctx), &asset, `SELECT asset_uuid, team_id, identifier, name, token, created_at, uploaded_at, raw_json, data, `+appleAssetHasData+` AS has_data
		FROM mdm_apple_declaration_assets a WHERE asset_uuid = ?`, assetUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("Asset").WithName(assetUUID)
		}
		return nil, ctxerr.Wrap(ctx, err, "getting apple ddm asset")
	}
	if !asset.HasData {
		asset.ReferenceData = nil
	}
	return &asset, nil
}

func (ds *Datastore) CreateAppleDDMAsset(ctx context.Context, name, identifier string, data []byte, teamID *uint) (string, error) {
	if name == "" {
		return "", ctxerr.New(ctx, "asset name is required")
	}
	if identifier == "" {
		return "", ctxerr.New(ctx, "asset identifier is required")
	}
	if len(data) == 0 {
		return "", ctxerr.New(ctx, "asset data is required")
	}

	assetUUID := uuid.NewString()
	if teamID == nil {
		teamID = new(uint(0))
	}

	now := time.Now()

	_, secretsUpdatedAt, err := ds.ExpandEmbeddedSecretsAndUpdatedAt(ctx, string(data))
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "expanding embedded secrets")
	}

	_, err = ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO mdm_apple_declaration_assets 
		(asset_uuid, team_id, identifier, name, raw_json, uploaded_at, secrets_updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		assetUUID, teamID, identifier, name, data, now, secretsUpdatedAt)
	if err != nil {
		if IsDuplicate(err) {
			switch {
			case strings.Contains(err.Error(), "asset_team_name"):
				return "", alreadyExists("asset_name", name).WithTeamID(*teamID)
			case strings.Contains(err.Error(), "asset_team_identifier"):
				return "", alreadyExists("asset_identifier", identifier).WithTeamID(*teamID)
			}
		}
		return "", ctxerr.Wrap(ctx, err, "inserting apple ddm asset")
	}

	return assetUUID, nil
}

func (ds *Datastore) UpdateAppleDDMAsset(ctx context.Context, current *fleet.DownloadableDDMAsset, name string, declaration, data []byte, secretsUpdatedAt *time.Time, recordActivity func(context.Context) error) error {
	// Compare bytes, since raw_json's collation ignores case. Names are not
	// delivered to hosts, so a rename alone must not move uploaded_at.
	sameContent := bytes.Equal(current.Data, declaration) && bytes.Equal(current.ReferenceData, data)
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Validation happens outside the transaction (it may look up secrets).
		// Check the snapshot under lock so a concurrent edit cannot be lost
		// when this request omitted a field.
		var saved struct {
			Name  string `db:"name"`
			Token []byte `db:"token"`
		}
		err := sqlx.GetContext(ctx, tx, &saved, `
			SELECT name, token FROM mdm_apple_declaration_assets
			WHERE asset_uuid = ? AND team_id = ? FOR UPDATE`, current.AssetUUID, current.TeamID)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("Asset").WithName(current.AssetUUID)
		}
		if err != nil {
			return ctxerr.Wrap(ctx, err, "locking Apple DDM asset")
		}
		if saved.Name != current.Name || !bytes.Equal(saved.Token, current.Checksum) {
			return &fleet.ConflictError{Message: "The asset changed while it was being edited. Please try again."}
		}

		_, err = tx.ExecContext(ctx, `
			UPDATE mdm_apple_declaration_assets
			SET uploaded_at = IF(? AND (secrets_updated_at <=> ?), uploaded_at, NOW(6)),
			    name = ?, raw_json = ?, data = ?, secrets_updated_at = ?
			WHERE asset_uuid = ?`,
			sameContent, secretsUpdatedAt, name, declaration, data, secretsUpdatedAt, current.AssetUUID)
		if IsDuplicate(err) {
			return &fleet.ConflictError{Message: fmt.Sprintf("An asset with the name %q already exists for this fleet", name)}
		}
		if err != nil {
			return ctxerr.Wrap(ctx, err, "updating Apple DDM asset")
		}
		return recordActivity(common_mysql.ContextWithTx(ctx, tx.(common_mysql.WrappedExtContext)))
	})
}

func (ds *Datastore) DeleteAppleDDMAsset(ctx context.Context, assetUUID string) error {
	if assetUUID == "" {
		return ctxerr.New(ctx, "asset UUID is required")
	}

	res, err := ds.writer(ctx).ExecContext(ctx, `
		DELETE FROM mdm_apple_declaration_assets 
		WHERE asset_uuid = ?`, assetUUID)
	if err != nil {
		if isMySQLForeignKey(err) {
			return foreignKey("asset", assetUUID)
		}
		return ctxerr.Wrap(ctx, err, "deleting apple ddm asset")
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking rows affected for apple ddm asset deletion")
	}
	if rowsAffected == 0 {
		return ctxerr.Wrap(ctx, notFound("Asset").WithName(assetUUID))
	}

	return nil
}

func (ds *Datastore) BatchSetAppleDDMAssets(ctx context.Context, teamID *uint, assets []*fleet.MDMAppleDDMAssetToSet) (*fleet.MDMAppleDDMAssetsBatchChanges, error) {
	tid := uint(0)
	if teamID != nil {
		tid = *teamID
	}

	// Compute secrets_updated_at for each asset before the transaction, since it
	// reads from the datastore.
	secretsUpdatedAt := make([]*time.Time, len(assets))
	for i, a := range assets {
		_, updatedAt, err := ds.ExpandEmbeddedSecretsAndUpdatedAt(ctx, string(a.Data))
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "expanding embedded secrets")
		}
		secretsUpdatedAt[i] = updatedAt
	}

	changes := &fleet.MDMAppleDDMAssetsBatchChanges{}
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Reset accumulated changes so a transaction retry doesn't duplicate them.
		created, edited, deleted := make([]string, 0), make([]string, 0), make([]string, 0)

		// Load existing assets for the team, including their type (parsed from the
		// stored JSON) so we can reject in-place type changes.
		type existingAsset struct {
			AssetUUID  string    `db:"asset_uuid"`
			Name       string    `db:"name"`
			Identifier string    `db:"identifier"`
			Type       string    `db:"type"`
			UploadedAt time.Time `db:"uploaded_at"`
		}
		var existing []existingAsset
		if err := sqlx.SelectContext(ctx, tx, &existing, `
			SELECT asset_uuid, name, identifier, uploaded_at, COALESCE(JSON_UNQUOTE(JSON_EXTRACT(raw_json, '$.Type')), '') AS type
			FROM mdm_apple_declaration_assets WHERE team_id = ?`, tid); err != nil {
			return ctxerr.Wrap(ctx, err, "loading existing apple ddm assets")
		}
		existingByIdentifier := make(map[string]existingAsset, len(existing))
		for _, e := range existing {
			existingByIdentifier[e.Identifier] = e
		}

		// uploaded_at only changes when the content actually changes, so that a
		// no-op GitOps apply does not trigger unnecessary resyncs. The uploaded_at
		// assignment is evaluated first (left to right) so it sees the pre-update
		// column values. It is also our single source of truth for whether an asset
		// was edited: a bumped uploaded_at means the row changed (see below).
		// Batch currently accepts only self-hosted URLs. Replacing a hosted
		// declaration must also retire its previous download.
		const updateStmt = `
			UPDATE mdm_apple_declaration_assets
			SET uploaded_at = IF(data IS NULL AND raw_json = ? AND name = ? AND IFNULL(secrets_updated_at = ?, TRUE), uploaded_at, NOW(6)),
			    name = ?, raw_json = ?, data = NULL, secrets_updated_at = ?
			WHERE asset_uuid = ?`
		const insertStmt = `
			INSERT INTO mdm_apple_declaration_assets
			(asset_uuid, team_id, identifier, name, raw_json, uploaded_at, secrets_updated_at)
			VALUES (?, ?, ?, ?, ?, NOW(6), ?)`

		// Assets we ran an UPDATE against, tracked in input order. After the loop we
		// re-read their uploaded_at and treat a bumped value as an edit — keying off
		// uploaded_at keeps the edit signal identical to the resync signal.
		type updatedAsset struct {
			name           string
			assetUUID      string
			prevUploadedAt time.Time
		}
		var updated []updatedAsset

		incomingIdentifiers := make(map[string]struct{}, len(assets))
		for i, a := range assets {
			incomingIdentifiers[a.Identifier] = struct{}{}
			if e, ok := existingByIdentifier[a.Identifier]; ok {
				if e.Type != a.Type {
					return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: fmt.Sprintf(
						"Couldn't edit asset %q. Changing an existing asset's type isn't supported; use a new identifier to create a new asset.", a.Identifier,
					)})
				}
				if _, err := tx.ExecContext(ctx, updateStmt,
					a.Data, a.Name, secretsUpdatedAt[i],
					a.Name, a.Data, secretsUpdatedAt[i], e.AssetUUID); err != nil {
					if IsDuplicate(err) {
						return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: fmt.Sprintf("An asset with the name %q already exists for this fleet", a.Name)})
					}
					return ctxerr.Wrap(ctx, err, "updating apple ddm asset")
				}
				updated = append(updated, updatedAsset{name: a.Name, assetUUID: e.AssetUUID, prevUploadedAt: e.UploadedAt})
			} else {
				if _, err := tx.ExecContext(ctx, insertStmt,
					uuid.NewString(), tid, a.Identifier, a.Name, a.Data, secretsUpdatedAt[i]); err != nil {
					if IsDuplicate(err) {
						return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: fmt.Sprintf("An asset with the name %q already exists for this fleet", a.Name)})
					}
					return ctxerr.Wrap(ctx, err, "inserting apple ddm asset")
				}
				created = append(created, a.Name)
			}
		}

		// An asset was edited only if its uploaded_at advanced. Re-read the current
		// values for the rows we updated and compare against the pre-update value,
		// so a no-op apply (uploaded_at unchanged) reports no edit.
		if len(updated) > 0 {
			uuidsToReload := make([]string, 0, len(updated))
			for _, u := range updated {
				uuidsToReload = append(uuidsToReload, u.assetUUID)
			}
			reloadStmt, reloadArgs, err := sqlx.In(
				`SELECT asset_uuid, uploaded_at FROM mdm_apple_declaration_assets WHERE asset_uuid IN (?)`, uuidsToReload,
			)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building reload uploaded_at query")
			}
			var reloaded []struct {
				AssetUUID  string    `db:"asset_uuid"`
				UploadedAt time.Time `db:"uploaded_at"`
			}
			if err := sqlx.SelectContext(ctx, tx, &reloaded, reloadStmt, reloadArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "reloading apple ddm assets uploaded_at")
			}
			uploadedByUUID := make(map[string]time.Time, len(reloaded))
			for _, r := range reloaded {
				uploadedByUUID[r.AssetUUID] = r.UploadedAt
			}
			for _, u := range updated {
				if uploadedByUUID[u.assetUUID].After(u.prevUploadedAt) {
					edited = append(edited, u.name)
				}
			}
		}

		// Delete assets that are no longer in the desired set, refusing to delete
		// any that are still referenced by a declaration.
		var toDelete []string
		for _, e := range existing {
			if _, ok := incomingIdentifiers[e.Identifier]; !ok {
				toDelete = append(toDelete, e.AssetUUID)
				deleted = append(deleted, e.Name)
			}
		}
		if len(toDelete) > 0 {
			refStmt, refArgs, err := sqlx.In(`
				SELECT DISTINCT a.identifier
				FROM mdm_apple_declaration_asset_references r
				JOIN mdm_apple_declaration_assets a ON a.asset_uuid = r.asset_uuid
				WHERE r.asset_uuid IN (?)`, toDelete)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building referenced assets query")
			}
			var referenced []string
			if err := sqlx.SelectContext(ctx, tx, &referenced, refStmt, refArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "checking referenced assets")
			}
			if len(referenced) > 0 {
				return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: fmt.Sprintf(
					"Couldn't delete asset(s) %s. A configuration profile is linked to them. Please delete the profile and try again.", strings.Join(referenced, ", "),
				)})
			}

			delStmt, delArgs, err := sqlx.In(`DELETE FROM mdm_apple_declaration_assets WHERE asset_uuid IN (?)`, toDelete)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building delete assets query")
			}
			if _, err := tx.ExecContext(ctx, delStmt, delArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting apple ddm assets")
			}
		}

		changes.Created, changes.Edited, changes.Deleted = created, edited, deleted
		return nil
	})
	if err != nil {
		return nil, err
	}

	return changes, nil
}

func (ds *Datastore) GetAppleDDMAssetsReferencedByDeclarations(ctx context.Context, declarationUUIDs []string) ([]*fleet.DDMAsset, error) {
	if len(declarationUUIDs) == 0 {
		return []*fleet.DDMAsset{}, nil
	}

	query, args, err := sqlx.In(`
		SELECT DISTINCT a.asset_uuid, a.team_id, a.identifier, a.name, a.token, a.created_at, a.uploaded_at
		FROM mdm_apple_declaration_assets a
		JOIN mdm_apple_declaration_asset_references r ON r.asset_uuid = a.asset_uuid
		WHERE r.declaration_uuid IN (?)
	`, declarationUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for apple ddm assets referenced by declarations")
	}

	var assets []*fleet.DDMAsset
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &assets, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting apple ddm assets referenced by declarations")
	}

	return assets, nil
}

// GetAppleDDMAssetForDelivery returns the asset with the given identifier that
// belongs to the given team, and is referenced by the given host's current declarations.
func (ds *Datastore) GetAppleDDMAssetForDelivery(ctx context.Context, identifier string, hostUUID string) (*fleet.DownloadableDDMAsset, error) {
	if identifier == "" {
		return nil, ctxerr.New(ctx, "asset identifier is required")
	}

	var asset struct {
		fleet.DownloadableDDMAsset
		HostUUID string `db:"host_uuid"`
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &asset, `SELECT a.asset_uuid, a.team_id, a.identifier, a.name, a.token, a.created_at, a.uploaded_at, a.raw_json, `+appleAssetHasData+` AS has_data, h.uuid AS host_uuid
		FROM
			hosts h
			JOIN host_mdm_apple_declarations hmad ON hmad.host_uuid = h.uuid
			JOIN mdm_apple_declaration_asset_references r ON r.declaration_uuid = hmad.declaration_uuid
			JOIN mdm_apple_declaration_assets a ON a.asset_uuid = r.asset_uuid
			AND a.team_id = COALESCE(h.team_id, 0)
		WHERE
			h.uuid = ?
			AND a.identifier = ?`, hostUUID, identifier)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("Asset").WithName(identifier)
		}
		return nil, ctxerr.Wrap(ctx, err, "getting apple ddm asset by identifier")
	}
	if asset.HasData {
		if ds.serverPrivateKey == "" {
			return nil, ctxerr.New(ctx, "server private key required for Apple asset data")
		}
		asset.HostKey = ds.appleAssetHostKey(asset.HostUUID, asset.AssetUUID, asset.Checksum)
	}
	return &asset.DownloadableDDMAsset, nil
}

// A signature over an empty GET body is reusable. Bind the URL to the host
// and asset revision so a stale URL cannot return different bytes.
func (ds *Datastore) appleAssetHostKey(hostUUID, assetUUID string, token []byte) string {
	mac := hmac.New(sha256.New, []byte(ds.serverPrivateKey))
	fmt.Fprintf(mac, "apple-asset-data\x00%s\x00%s\x00%s", hostUUID, assetUUID, token)
	return hex.EncodeToString(mac.Sum(nil))
}

func (ds *Datastore) GetAppleDDMAssetData(ctx context.Context, assetUUID, hostKey, certHash string) ([]byte, error) {
	// Cert associations outlive enrollment. Check the enabled device and
	// current fleet, and allow either channel's installed declarations.
	var result struct {
		HostUUID string `db:"host_uuid"`
		Data     []byte `db:"data"`
		Token    []byte `db:"token"`
	}
	// Authorization and data must come from the same current snapshot. A
	// replica could still allow a revoked enrollment or removed reference.
	err := sqlx.GetContext(ctx, ds.primary, &result, `
		SELECT h.uuid AS host_uuid, a.data, a.token
		FROM nano_cert_auth_associations c
		JOIN nano_enrollments e ON e.id = c.id AND e.enabled = 1
		JOIN hosts h ON h.uuid = e.device_id
		JOIN host_mdm_apple_declarations d ON d.host_uuid = h.uuid AND d.operation_type = 'install'
		JOIN mdm_apple_declaration_asset_references r ON r.declaration_uuid = d.declaration_uuid
		JOIN mdm_apple_declaration_assets a ON a.asset_uuid = r.asset_uuid AND a.team_id = COALESCE(h.team_id, 0)
		WHERE c.sha256 = ? AND a.asset_uuid = ? AND `+appleAssetHasData+`
		LIMIT 1`, certHash, assetUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("Asset")
		}
		return nil, ctxerr.Wrap(ctx, err, "getting Apple DDM asset data")
	}
	if ds.serverPrivateKey == "" || !hmac.Equal([]byte(hostKey), []byte(ds.appleAssetHostKey(result.HostUUID, assetUUID, result.Token))) {
		return nil, notFound("Asset")
	}
	return result.Data, nil
}

func (ds *Datastore) GetHostDEPAssignmentsByHostIDs(ctx context.Context, hostIDs []uint) ([]*fleet.HostDEPAssignment, error) {
	if len(hostIDs) == 0 {
		return []*fleet.HostDEPAssignment{}, nil
	}

	var res []*fleet.HostDEPAssignment
	query, args, err := sqlx.In(`SELECT host_id, added_at, deleted_at, abm_token_id, mdm_migration_deadline, mdm_migration_completed, hardware_serial
		FROM host_dep_assignments hdep
		WHERE hdep.host_id IN (?) AND hdep.deleted_at IS NULL`, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query for host dep assignments by host IDs")
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &res, query, args...)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "getting host dep assignments by host IDs")
	}
	return res, nil
}

func (ds *Datastore) InsertAppleSoftwareUpdateDeviceID(ctx context.Context, hostUUID string, updateDeviceID string) error {
	if hostUUID == "" {
		return ctxerr.New(ctx, "host UUID is required")
	}

	if updateDeviceID == "" {
		return ctxerr.New(ctx, "update device ID is required")
	}

	const stmt = `
		INSERT INTO host_mdm_apple_os_updates (host_uuid, software_update_device_id) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE software_update_device_id = VALUES(software_update_device_id)
	`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, updateDeviceID); err != nil {
		return ctxerr.Wrap(ctx, err, "inserting Apple software update device ID")
	}

	return nil
}

func (ds *Datastore) GetLastAppleOSUpdatesUpdate(ctx context.Context) (*time.Time, error) {
	const stmt = `SELECT MAX(updated_at) FROM apple_software_update_assets`

	var lastUpdate *time.Time
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &lastUpdate, stmt); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting last apple os updates update")
	}

	return lastUpdate, nil
}

func (ds *Datastore) UpsertAppleOSUpdates(ctx context.Context, updates map[string][]fleet.OSUpdateAsset) error {
	if len(updates) == 0 {
		return nil
	}

	stmt := `
		INSERT INTO apple_software_update_assets (class, product_version, build, posting_date, expiration_date, supported_devices)
			VALUES %s
			ON DUPLICATE KEY UPDATE
				posting_date = VALUES(posting_date),
				expiration_date = VALUES(expiration_date),
				supported_devices = VALUES(supported_devices),
				updated_at = NOW(6)
	`

	args := []any{}
	for class, assets := range updates {
		for _, asset := range assets {
			supportedDevices, err := json.Marshal(asset.SupportedDevices)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "marshaling supported devices")
			}
			args = append(
				args,
				class,
				asset.ProductVersion,
				asset.Build,
				asset.PostingDate,
				asset.ExpirationDate,
				supportedDevices,
			)

		}
	}

	valueStrings := []string{}
	for i := 0; i < len(args); i += 6 {
		valueStrings = append(valueStrings, "(?, ?, ?, ?, ?, ?)")
	}
	stmt = fmt.Sprintf(stmt, strings.Join(valueStrings, ","))
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "upserting apple os updates")
	}

	return nil
}

func (ds *Datastore) DeleteStaleAppleOSUpdates(ctx context.Context, updates map[string][]fleet.OSUpdateAsset) (int64, error) {
	var deleted int64
	for class, assets := range updates {
		if len(assets) == 0 {
			// Apple didn't report any asset for this class; assume the response was incomplete
			// rather than deleting every cached asset for the class.
			continue
		}

		// delete the cached assets for this class that are not in the set Apple currently reports
		args := []any{class}
		placeholders := make([]string, 0, len(assets))
		for _, asset := range assets {
			args = append(args, asset.ProductVersion, asset.Build)
			placeholders = append(placeholders, "(?, ?)")
		}
		stmt := fmt.Sprintf(`
			DELETE FROM apple_software_update_assets
			WHERE class = ? AND (product_version, build) NOT IN (%s)
		`, strings.Join(placeholders, ","))

		res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		if err != nil {
			return deleted, ctxerr.Wrapf(ctx, err, "deleting stale apple os updates for class %s", class)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return deleted, ctxerr.Wrapf(ctx, err, "counting deleted apple os updates for class %s", class)
		}
		deleted += n
	}

	return deleted, nil
}

func (ds *Datastore) ListAppleOSUpdateAssets(ctx context.Context) (map[string][]fleet.AppleSoftwareUpdateAsset, error) {
	// we do N selects, one for each class of OS updates
	classes := []string{"macos", "ios"}

	results := make(map[string][]fleet.AppleSoftwareUpdateAsset, len(classes))
	for _, class := range classes {
		var assets []fleet.AppleSoftwareUpdateAsset
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &assets, `
			SELECT product_version, build, posting_date, expiration_date, supported_devices, first_seen_at, updated_at
			FROM apple_software_update_assets
			WHERE class = ?
			ORDER BY posting_date DESC
		`, class); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "listing apple os update assets")
		}
		results[class] = assets
	}

	return results, nil
}

func (ds *Datastore) ListAppleOSUpdateHostsForReconcile(ctx context.Context, cursor string, batchSize int, teamsWithLatest map[string]map[uint]int) ([]*fleet.AppleSoftwareUpdateHost, error) {
	stmt := `
		SELECT 
			hmaou.host_uuid,
			hmaou.software_update_device_id,
			hmaou.target_os_version,
			hmaou.target_deadline,
			hmaou.resolved_at,
			IFNULL(h.team_id, 0) AS team_id,
			h.platform
		FROM host_mdm_apple_os_updates hmaou
			INNER JOIN hosts h ON h.uuid = hmaou.host_uuid
		WHERE 
			hmaou.host_uuid > ? AND (
				(hmaou.target_os_version != '' OR hmaou.resolved_at IS NOT NULL) -- include hosts not part of a team that already has a target update configured`
	var args []any
	args = append(args, cursor)
	// Iterated in a fixed order so the generated statement is stable.
	for _, platform := range []string{"darwin", "ios", "ipados", "tvos"} {
		if len(teamsWithLatest[platform]) == 0 {
			continue
		}
		teamIDs := slices.Collect(maps.Keys(teamsWithLatest[platform]))
		query, inArgs, err := sqlx.In(`
			OR (h.platform = ? AND IFNULL(h.team_id, 0) IN (?))`, platform, teamIDs)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "building team filter for %s updates", platform)
		}

		stmt += query
		args = append(args, inArgs...)
	}

	stmt += `
	)
		ORDER BY hmaou.host_uuid
		LIMIT ?
	`
	args = append(args, batchSize)
	var hosts []*fleet.AppleSoftwareUpdateHost
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing apple os update hosts for reconcile")
	}
	return hosts, nil
}

func (ds *Datastore) SetAppleOSUpdateTargetsAndResend(ctx context.Context, targets []*fleet.ComputedAppleSoftwareUpdateHost) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		targetsToResend := make([]*fleet.ComputedAppleSoftwareUpdateHost, 0, len(targets))

		executeBatch := func(valuePart string, args []any) error {
			valuePart = strings.TrimPrefix(valuePart, ",")
			stmt := fmt.Sprintf(`
		INSERT INTO host_mdm_apple_os_updates (host_uuid, target_os_version, target_deadline, resolved_at)
		VALUES %s
			ON DUPLICATE KEY UPDATE
				target_os_version = VALUES(target_os_version),
				target_deadline = VALUES(target_deadline),
				resolved_at = VALUES(resolved_at)
		`, valuePart)

			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "upserting apple os update targets")
			}

			return nil
		}

		updateGenerateValueArgs := func(target *fleet.ComputedAppleSoftwareUpdateHost) (string, []any) {
			if target.Resend {
				targetsToResend = append(targetsToResend, target)
			}
			resolvedAt := sql.NullTime{Valid: target.ResolvedAt != nil}
			if resolvedAt.Valid {
				resolvedAt.Time = *target.ResolvedAt
			}
			return ",(?, ?, ?, ?)", []any{
				target.HostUUID,
				target.TargetOSVersion,
				target.TargetDeadline,
				resolvedAt,
			}
		}

		if err := batchProcessDB(targets, 1000, updateGenerateValueArgs, executeBatch); err != nil {
			return ctxerr.Wrap(ctx, err, "batch processing apple os update targets")
		}

		if len(targetsToResend) == 0 {
			return nil
		}

		var sb strings.Builder
		sb.WriteString("UPDATE host_mdm_apple_declarations SET status=NULL, detail='', variables_updated_at = CASE host_uuid ")
		args := make([]any, 0, len(targetsToResend)*2+len(targetsToResend))
		for _, hu := range targetsToResend {
			sb.WriteString("WHEN ? THEN ? ")
			args = append(args, hu.HostUUID, hu.ResolvedAt)
		}
		sb.WriteString("END WHERE host_uuid IN (?)")
		uuids := make([]string, len(targetsToResend))
		for i, hu := range targetsToResend {
			uuids[i] = hu.HostUUID
		}
		args = append(args, uuids)
		stmt, args, err := sqlx.In(sb.String(), args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building sql for updating apple os update hosts to resend")
		}
		declNames := common_mdm.ListFleetReservedMacOSDeclarationNames()
		declStmt, declArgs, err := sqlx.In(` AND declaration_name IN (?)`, declNames)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building declaration name filter")
		}
		stmt += declStmt
		args = append(args, declArgs...)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "updating apple os update hosts to resend")
		}
		return nil
	})
}

func (ds *Datastore) GetAppleOSUpdateHostByUUID(ctx context.Context, hostUUID string) (*fleet.AppleSoftwareUpdateHost, error) {
	const stmt = `
		SELECT
			hmaou.host_uuid,
			hmaou.software_update_device_id,
			hmaou.target_os_version,
			hmaou.target_deadline,
			hmaou.resolved_at,
			IFNULL(h.team_id, 0) AS team_id,
			h.platform
		FROM host_mdm_apple_os_updates hmaou
			INNER JOIN hosts h ON h.uuid = hmaou.host_uuid
		WHERE hmaou.host_uuid = ?`

	var host fleet.AppleSoftwareUpdateHost
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &host, stmt, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// No tracking row for this host yet; let the caller decide how to handle
			// a missing host (the DDM service treats nil as "not found").
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "getting apple os update host by uuid")
	}
	return &host, nil
}

func (ds *Datastore) ExcludeHostCertAssociationsFromRenewal(ctx context.Context, assocs []fleet.SCEPIdentityAssociation) error {
	if len(assocs) == 0 {
		return nil
	}

	args := make([]any, 0, len(assocs)*2)
	for _, assoc := range assocs {
		args = append(args, assoc.HostUUID, assoc.SHA256)
	}

	stmt := fmt.Sprintf(`
		UPDATE nano_cert_auth_associations
		SET renewal_excluded_at = NOW()
		WHERE (id, sha256) IN (%s)`, strings.TrimSuffix(strings.Repeat("(?,?),", len(assocs)), ","))

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "excluding host cert associations from renewal")
	}
	return nil
}

func (ds *Datastore) ClearCertRenewalExclusions(ctx context.Context) error {
	const stmt = `
		UPDATE nano_cert_auth_associations
		SET renewal_excluded_at = NULL
		WHERE renewal_excluded_at IS NOT NULL`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "clearing cert renewal exclusions")
	}
	return nil
}

func (ds *Datastore) ResetPendingCertRenewals(ctx context.Context) error {
	const batchSize = 1000
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for {
			var cmdUUIDs []string
			if err := sqlx.SelectContext(ctx, tx, &cmdUUIDs, `SELECT renew_command_uuid FROM nano_cert_auth_associations
        		WHERE renew_command_uuid IS NOT NULL LIMIT ?`, batchSize); err != nil {
				return ctxerr.Wrap(ctx, err, "selecting pending cert renewals")
			}

			if len(cmdUUIDs) == 0 {
				return nil
			}

			// deactivate batched renewal commands in the queue
			stmt, args, err := sqlx.In(`UPDATE nano_enrollment_queue q
				SET q.active = 0 WHERE command_uuid IN (?)`, cmdUUIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building query for deactivating active cert renewal commands in nano_enrollment_queue")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "deactivating active cert renewal commands in nano_enrollment_queue")
			}

			stmt, args, err = sqlx.In(`UPDATE nano_cert_auth_associations
				SET renew_command_uuid = NULL
				WHERE renew_command_uuid IN (?)`, cmdUUIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building query for resetting pending cert renewals")
			}

			// reset all pending cert renewals
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "resetting pending cert renewals")
			}
		}
	})
}

func (ds *Datastore) isAppleMDMCommandPending(ctx context.Context, hostUUID, cmdUUID string) (bool, error) {
	var cmd struct {
		Active            bool `db:"active"`
		HasTerminalResult bool `db:"has_terminal_result"`
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &cmd, `
SELECT
	neq.active,
	EXISTS (
		SELECT 1 FROM nano_command_results ncr
		WHERE ncr.id = neq.id AND ncr.command_uuid = neq.command_uuid AND ncr.status != 'NotNow'
	) AS has_terminal_result
FROM nano_enrollment_queue neq
WHERE neq.id = ? AND neq.command_uuid = ?`, hostUUID, cmdUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "check apple mdm command pending")
	}
	return cmd.Active && !cmd.HasTerminalResult, nil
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

func (ds *Datastore) NewAppleSCEPChallenge(ctx context.Context, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
	// The serial and UUID come from the device's MachineInfo, whose signature doesn't vouch for them, and the
	// enrollment certificate is bound to them. Don't issue one for the serial of a host enrolled under another UUID.
	if serial, uuid := ptr.ValOrZero(info.Serial), ptr.ValOrZero(info.UUID); serial != "" && uuid != "" {
		enrolledUUID, err := enrolledUUIDForSerial(ctx, ds.writer(ctx), serial, uuid)
		if err != nil {
			return "", err
		}
		if enrolledUUID != "" {
			ds.logger.InfoContext(ctx, "refusing Apple SCEP challenge: serial is enrolled under another UUID",
				"purpose", info.Purpose, "serial", serial, "claimed_uuid", uuid, "enrolled_uuid", enrolledUUID)
			return "", ctxerr.Wrap(ctx, errSerialEnrolledUnderAnotherUUID())
		}
	}
	return newAppleSCEPChallengeDB(ctx, ds.writer(ctx), ds.serverPrivateKey, info, ttl)
}

func newAppleSCEPChallengeDB(ctx context.Context, q sqlx.ExecerContext, key string, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", ctxerr.New(ctx, "challenge ttl must be greater than zero")
	}
	challenge, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generating apple scep challenge")
	}
	if err := insertSCEPChallengeDB(ctx, q, key, string(challenge), info, ttl); err != nil {
		return "", err
	}
	return string(challenge), nil
}

// insertSCEPChallengeDB stores the challenge's hash for lookups and an encrypted copy so it can be
// handed out again while unconsumed (see findOrCreateSCEPChallengeDB).
func insertSCEPChallengeDB(ctx context.Context, q sqlx.ExecerContext, key, challenge string, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) error {
	encrypted, err := fleetcrypto.Encrypt([]byte(challenge), key)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt scep challenge")
	}
	_, err = q.ExecContext(ctx, `INSERT INTO mdm_apple_scep_challenges
		(challenge_hash, challenge_encrypted, purpose, host_uuid, hardware_serial, idp_account_uuid, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, NOW(6) + INTERVAL ? MICROSECOND)`,
		fleetcrypto.HashToken(challenge), encrypted, info.Purpose, info.UUID, info.Serial, info.IDPAccountUUID, ttl.Microseconds())
	return ctxerr.Wrap(ctx, err, "insert scep challenge")
}

// findOrCreateSCEPChallengeDB returns the host's unconsumed, unexpired challenge for purpose, creating one with
// newToken if there's none. Locking the challenges table alone doesn't serialize concurrent callers: two transactions
// that both find no row hold compatible gap locks and can both insert. The caller must lock a row that serializes calls
// for the host.
func findOrCreateSCEPChallengeDB(ctx context.Context, tx sqlx.ExtContext, key, hostUUID string, purpose fleet.AppleMDMCertPurpose,
	ttl time.Duration, newToken func() ([]byte, error),
) (string, error) {
	var encrypted []byte
	err := sqlx.GetContext(ctx, tx, &encrypted, `SELECT challenge_encrypted FROM mdm_apple_scep_challenges
		WHERE host_uuid = ? AND purpose = ? AND consumed_at IS NULL AND expires_at > NOW(6)
		ORDER BY id DESC LIMIT 1`, hostUUID, purpose)
	switch {
	case err == nil:
		// A copy that won't decrypt is an error: minting a replacement would leave two live challenges.
		challenge, err := fleetcrypto.Decrypt(encrypted, key)
		if err != nil {
			return "", ctxerr.Wrapf(ctx, err, "decrypt %s scep challenge", purpose)
		}
		return string(challenge), nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", ctxerr.Wrapf(ctx, err, "getting %s scep challenge", purpose)
	}

	token, err := newToken()
	if err != nil {
		return "", ctxerr.Wrapf(ctx, err, "generating %s scep challenge", purpose)
	}
	info := fleet.AppleSCEPChallengeInfo{Purpose: purpose, UUID: &hostUUID}
	if err := insertSCEPChallengeDB(ctx, tx, key, string(token), info, ttl); err != nil {
		return "", err
	}
	return string(token), nil
}

// findOrCreateAppleEnrollmentSCEPChallenge returns the enrollment's unconsumed, unexpired challenge for purpose,
// creating one if there's none. enrollmentID is the enrollment's device channel ID.
func (ds *Datastore) findOrCreateAppleEnrollmentSCEPChallenge(ctx context.Context, enrollmentID string, purpose fleet.AppleMDMCertPurpose,
	ttl time.Duration, newToken func() ([]byte, error),
) (string, error) {
	var challenge string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Every enrollment has a nano_enrollments row keyed by exactly this ID, ADUE included.
		var lockedID string
		if err := sqlx.GetContext(ctx, tx, &lockedID, `SELECT id FROM nano_enrollments WHERE id = ? FOR UPDATE`, enrollmentID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrapf(ctx, notFound("NanoEnrollment").WithName(enrollmentID), "creating %s scep challenge", purpose)
			}
			return ctxerr.Wrapf(ctx, err, "locking nano enrollment for %s scep challenge", purpose)
		}
		var err error
		challenge, err = findOrCreateSCEPChallengeDB(ctx, tx, ds.serverPrivateKey, enrollmentID, purpose, ttl, newToken)
		return err
	})
	return challenge, err
}

func (ds *Datastore) ConsumeAppleSCEPChallenge(ctx context.Context, challenge string) (*fleet.AppleSCEPChallengeInfo, error) {
	if len(challenge) == 0 {
		return nil, fleet.NewInvalidArgumentError("challenge", "challenge cannot be empty")
	}

	challengeHash := fleetcrypto.HashToken(challenge)
	var info fleet.AppleSCEPChallengeInfo
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		rows, err := tx.ExecContext(ctx, `UPDATE mdm_apple_scep_challenges
			SET consumed_at = NOW(6)
			WHERE challenge_hash = ? AND purpose <> ? AND consumed_at IS NULL AND expires_at > NOW(6)
		`, challengeHash, fleet.ConditionalAccessSCEPChallengePurpose)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "consume apple scep challenge")
		}
		affected, err := rows.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "consume apple scep challenge")
		}
		if affected == 0 {
			return notFound("apple SCEP challenge")
		}

		err = sqlx.GetContext(ctx, tx, &info, `SELECT purpose, host_uuid, hardware_serial, idp_account_uuid FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, challengeHash)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "fetch apple scep challenge info")
		}
		return nil
	})

	return &info, err
}

func (ds *Datastore) SetAppleSCEPChallengeIssuedCert(ctx context.Context, challenge string, certSerial int64) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE mdm_apple_scep_challenges
		SET issued_cert_serial = ?
		WHERE challenge_hash = ? AND consumed_at IS NOT NULL AND issued_cert_serial IS NULL
	`, certSerial, fleetcrypto.HashToken(challenge))
	return ctxerr.Wrap(ctx, err, "set apple scep challenge issued cert")
}

func (ds *Datastore) CleanupAppleSCEPChallenges(ctx context.Context) error {
	const stmt = `DELETE FROM mdm_apple_scep_challenges
		WHERE consumed_at < NOW(6) - INTERVAL 7 DAY
		OR (consumed_at IS NULL AND expires_at < NOW(6) - INTERVAL 7 DAY)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up apple scep challenges")
	}
	return nil
}
