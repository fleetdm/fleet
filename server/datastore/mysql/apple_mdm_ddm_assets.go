package mysql

// Apple DDM assets in the datastore.
//
// Belongs here: creating, listing, downloading, deleting, and batch setting DDM assets, and reading
// them for delivery to a host.
//
// Does not belong here: linking assets to a declaration (apple_mdm_declarations.go), and MDM config
// assets such as certificates and keys (apple_mdm_config_assets.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) ListAppleDDMAssets(ctx context.Context, teamID *uint) ([]*fleet.DDMAsset, error) {
	if teamID == nil {
		teamID = new(uint(0))
	}

	assets := []*fleet.DDMAsset{}
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &assets, `SELECT asset_uuid, team_id, identifier, name, token, created_at, uploaded_at
		FROM mdm_apple_declaration_assets WHERE team_id = ?`, teamID)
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
	err := sqlx.GetContext(ctx, ds.reader(ctx), &asset, `SELECT asset_uuid, team_id, identifier, name, token, created_at, uploaded_at
		FROM mdm_apple_declaration_assets WHERE asset_uuid = ?`, assetUUID)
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
	err := sqlx.GetContext(ctx, ds.reader(ctx), &asset, `SELECT asset_uuid, team_id, identifier, name, token, created_at, uploaded_at, raw_json
		FROM mdm_apple_declaration_assets WHERE asset_uuid = ?`, assetUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("Asset").WithName(assetUUID)
		}
		return nil, ctxerr.Wrap(ctx, err, "getting apple ddm asset")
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
		const updateStmt = `
			UPDATE mdm_apple_declaration_assets
			SET uploaded_at = IF(raw_json = ? AND name = ? AND IFNULL(secrets_updated_at = ?, TRUE), uploaded_at, NOW(6)),
			    name = ?, raw_json = ?, secrets_updated_at = ?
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

	var asset fleet.DownloadableDDMAsset
	err := sqlx.GetContext(ctx, ds.reader(ctx), &asset, `SELECT a.asset_uuid, a.team_id, a.identifier, a.name, a.token, a.created_at, a.uploaded_at, a.raw_json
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
	return &asset, nil
}
