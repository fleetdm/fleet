package mysql

import (
	"context"
	"os/exec"
	"slices"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/migrations/tables"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/platform/mysql/testing_utils"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrationStatus(t *testing.T) {
	ds := createMySQLDSForMigrationTests(t, t.Name())
	t.Cleanup(func() {
		ds.Close()
	})

	status, err := ds.MigrationStatus(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, fleet.NoMigrationsCompleted, status.StatusCode)
	assert.Empty(t, status.MissingTable)

	require.Nil(t, ds.MigrateTables(context.Background()))

	status, err = ds.MigrationStatus(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, fleet.AllMigrationsCompleted, status.StatusCode)
	assert.Empty(t, status.MissingTable)

	// Unknown versions older than the baseline are Fleet 4 records, which the
	// baseline migration checked.
	_, err = ds.writer(context.Background()).Exec(`INSERT INTO `+tables.MigrationClient.TableName+` (version_id, is_applied) VALUES (?, 1)`, tables.Fleet5BaselineVersion-1)
	require.NoError(t, err)
	status, err = ds.MigrationStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, fleet.AllMigrationsCompleted, status.StatusCode)

	// Insert unknown migration.
	_, err = ds.writer(context.Background()).Exec(`INSERT INTO `+tables.MigrationClient.TableName+` (version_id, is_applied) VALUES (?, 1)`, tables.Fleet5BaselineVersion+1)
	require.NoError(t, err)
	status, err = ds.MigrationStatus(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, fleet.UnknownMigrations, status.StatusCode)
	assert.Equal(t, []int64{tables.Fleet5BaselineVersion + 1}, status.UnknownTable)
	_, err = ds.writer(context.Background()).Exec(`DELETE FROM `+tables.MigrationClient.TableName+` WHERE version_id = ?`, tables.Fleet5BaselineVersion+1)
	require.NoError(t, err)

	status, err = ds.MigrationStatus(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, fleet.AllMigrationsCompleted, status.StatusCode)
	assert.Empty(t, status.MissingTable)
}

func TestMigrationStatusFleet4Upgrade(t *testing.T) {
	ds := createMySQLDSForMigrationTests(t, t.Name())
	t.Cleanup(func() {
		ds.Close()
	})
	ctx := t.Context()

	// A Fleet 4.95 database: every Fleet 4 migration applied, plus one a
	// pre-release build recorded before it was renumbered, no baseline yet.
	_, err := tables.MigrationClient.GetDBVersion(ds.primary.DB)
	require.NoError(t, err)
	for _, v := range slices.Concat(tables.Fleet4Migrations, tables.Fleet4OptionalMigrations, []int64{20260217181748}) {
		_, err := ds.writer(ctx).Exec(`INSERT INTO `+tables.MigrationClient.TableName+` (version_id, is_applied) VALUES (?, 1)`, v)
		require.NoError(t, err)
	}
	status, err := ds.MigrationStatus(ctx)
	require.NoError(t, err)
	assert.Equal(t, fleet.SomeMigrationsCompleted, status.StatusCode)
	fleet5Versions := getVersionsFromMigrations(tables.MigrationClient.Migrations)
	assert.ElementsMatch(t, fleet5Versions, status.MissingTable)

	for _, v := range fleet5Versions {
		_, err = ds.writer(ctx).Exec(`INSERT INTO `+tables.MigrationClient.TableName+` (version_id, is_applied) VALUES (?, 1)`, v)
		require.NoError(t, err)
	}
	status, err = ds.MigrationStatus(ctx)
	require.NoError(t, err)
	assert.Equal(t, fleet.AllMigrationsCompleted, status.StatusCode)
}

func TestMigrations(t *testing.T) {
	// Create the database (must use raw MySQL client to do this)
	ds := createMySQLDSForMigrationTests(t, t.Name())
	defer ds.Close()

	require.NoError(t, ds.MigrateTables(context.Background()))

	// Built-in labels must have "platform" unset: label queries must run on every
	// host so membership clears when a host's OS changes (e.g. Ubuntu reinstalled
	// as Windows). If there's a reason for one of these to have a "platform" set,
	// please add the exception here.
	var count int
	err := sqlx.Get(ds.primary, &count, `SELECT COUNT(*) FROM labels WHERE label_type = ? AND platform != ''`, fleet.LabelTypeBuiltIn)
	require.NoError(t, err)
	require.Zero(t, count)

	// Dump schema to dumpfile
	cmd := exec.Command( // nolint:gosec // Waive G204 since this is a test file
		"docker", "compose", "exec", "-T", "mysql_test",
		// Command run inside container
		"mysqldump", "-u"+testing_utils.TestUsername, "-p"+testing_utils.TestPassword, "TestMigrations", "--compact", "--skip-comments",
	)

	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "mysqldump: %s", string(output))
}

func createMySQLDSForMigrationTests(t *testing.T, dbName string) *Datastore {
	// Create a datastore client in order to run migrations as usual
	config := config.MysqlConfig{
		Username: testing_utils.TestUsername,
		Password: testing_utils.TestPassword,
		Address:  testing_utils.TestAddress,
		Database: dbName,
	}
	ds, err := newDSWithConfig(t, dbName, config)
	require.NoError(t, err)
	return ds
}
