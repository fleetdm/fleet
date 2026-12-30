package mysql

// Apple DDM declarations in the datastore.
//
// Belongs here: creating, updating, and deleting declarations, their labels, variables, asset
// references, and custom activations, the batch set of declarations, each host's declaration rows
// (status changes, resync, cancelling installs of deleted declarations), what a host gets from the
// DDM protocol (tokens, declaration items), and storing DDM requests and status reports.
//
// Does not belong here: the assets that declarations refer to (apple_mdm_ddm_assets.go), OS update
// targets (apple_mdm_os_updates.go), and reconciler snapshots (apple_mdm_batched.go).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"

	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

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
