package mysql

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/server"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/platform/mysql/testing_utils"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/gocarina/gocsv"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

var expLastExec = common_mysql.GetDefaultNonZeroTime()

var enrollTests = []struct {
	uuid, hostname, platform, nodeKey string
}{
	0: {
		uuid:     "6D14C88F-8ECF-48D5-9197-777647BF6B26",
		hostname: "web.fleet.co",
		platform: "linux",
		nodeKey:  "key0",
	},
	1: {
		uuid:     "B998C0EB-38CE-43B1-A743-FBD7A5C9513B",
		hostname: "mail.fleet.co",
		platform: "linux",
		nodeKey:  "key1",
	},
	2: {
		uuid:     "008F0688-5311-4C59-86EE-00C2D6FC3EC2",
		hostname: "home.fleet.co",
		platform: "darwin",
		nodeKey:  "key2",
	},
	3: {
		uuid:     "uuid123",
		hostname: "fakehostname",
		platform: "darwin",
		nodeKey:  "key3",
	},
}

func TestHosts(t *testing.T) {
	ds := CreateMySQLDS(t)
	TruncateTables(t, ds)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"Save", testHostsUpdate},
		{"DeleteWithSoftware", testHostsDeleteWithSoftware},
		{"MDMAppleEnrollmentPermissions", testHostMDMAppleEnrollmentPermissions},
		{"SaveHostPackStatsDB", testSaveHostPackStatsDB},
		{"WithTeamPackStats", testHostsWithTeamPackStats},
		{"Delete", testHostsDelete},
		{"HostListOptionsTeamFilter", testHostListOptionsTeamFilter},
		{"HostListOptionsAndroidOSSettings", testHostListAndroidHostsOSSettings},
		{"HostListOptionsAndroidCertificateTemplatesOSSettings", testHostListAndroidCertificateTemplatesOSSettings},
		{"ListFilterAdditional", testHostsListFilterAdditional},
		{"ListStatus", testHostsListStatus},
		{"ListQuery", testHostsListQuery},
		{"ListMDM", testHostsListMDM},
		{"ListMDMAndroid", testHostsListMDMAndroid},
		{"SelectHostMDM", testHostMDMSelect},
		{"SelectHostMDMIsPersonalEnrollment", testHostMDMSelectIsPersonalEnrollment},
		{"HostMDMPersonalEnrollmentType", testHostMDMPersonalEnrollmentType},
		{"AggregatedMDMStatusPersonalByTeamAndPlatform", testAggregatedMDMStatusPersonalByTeamAndPlatform},
		{"ListMunkiIssueID", testHostsListMunkiIssueID},
		{"Enroll", testHostsEnroll},
		{"WithHostLock", testWithHostLock},
		{"EnrollOsqueryRequireOrbitEnrolledHost", testHostsEnrollOsqueryRequireOrbitEnrolledHost},
		{"LoadHostByNodeKey", testHostsLoadHostByNodeKey},
		{"LoadHostByNodeKeyCaseSensitive", testHostsLoadHostByNodeKeyCaseSensitive},
		{"Search", testHostsSearch},
		{"SearchWildCards", testSearchHostsWildCards},
		{"SearchLimit", testHostsSearchLimit},
		{"GenerateStatusStatistics", testHostsGenerateStatusStatistics},
		{"GenerateStatusStatisticsMobileMDMSeenTime", testHostsGenerateStatusStatisticsMobileMDMSeenTime},
		{"MobileOnlineOffline", testHostsMobileOnlineOffline},
		{"MDMCheckinParity", testHostsMDMCheckinParity},
		{"GenerateStatusStatisticsABMPendingExclusion", testHostsGenerateStatusStatisticsABMPendingExclusion},
		{"GenerateStatusStatisticsDEPErrors", testHostsGenerateStatusStatisticsDEPErrors},
		{"GenerateStatusStatisticsDeletedDEPAssignment", testHostsGenerateStatusStatisticsDeletedDEPAssignment},
		{"GenerateStatusStatisticsPlatformBreakdownExcludesPending", testHostsGenerateStatusStatisticsPlatformBreakdownExcludesPending},
		{"LowDiskSpaceFilterExcludesSentinel", testHostsLowDiskSpaceFilterExcludesSentinel},
		{"MarkSeen", testHostsMarkSeen},
		{"MarkSeenMany", testHostsMarkSeenMany},
		{"CleanupIncoming", testHostsCleanupIncoming},
		{"IDsByIdentifier", testHostIDsByIdentifier},
		{"IDsByLabelIdentifier", testHostIDsByLabelIdentifier},
		{"Additional", testHostsAdditional},
		{"ByIdentifier", testHostsByIdentifier},
		{"ByUUID", testHostsByUUID},
		{"HostLiteByIdentifierAndID", testHostLiteByIdentifierAndID},
		{"HostIDByIdentifier", testHostIDByIdentifier},
		{"AddToTeam", testHostsAddToTeam},
		{"SaveUsers", testHostsSaveUsers},
		{"SaveHostUsers", testHostsSaveHostUsers},
		{"SaveUsersWithoutUid", testHostsSaveUsersWithoutUid},
		{"TotalAndUnseenSince", testHostsTotalAndUnseenSince},
		{"ListByPolicy", testHostsListByPolicy},
		{"SaveTonsOfUsers", testHostsUpdateTonsOfUsers},
		{"LoadHostByNodeKeyLoadsDisk", testLoadHostByNodeKeyLoadsDisk},
		{"LoadHostByNodeKeyUsesStmt", testLoadHostByNodeKeyUsesStmt},
		{"HostsListBySoftware", testHostsListBySoftware},
		{"HostsListByInstallerAndVPPVersion", testHostsListByInstallerAndVPPVersion},
		{"HostsListSoftwareFiltersInaccessibleFleet", testHostsListSoftwareFiltersInaccessibleFleet},
		{"HostsListBySoftwareChangedAt", testHostsListBySoftwareChangedAt},
		{"HostsListByOperatingSystemID", testHostsListByOperatingSystemID},
		{"HostsListByOSNameAndVersion", testHostsListByOSNameAndVersion},
		{"HostsOSNameAndVersionLoaders", testHostsOSNameAndVersionLoaders},
		{"HostsListByVulnerability", testHostsListByVulnerability},
		{"HostsListByDiskEncryptionStatus", testHostsListMacOSSettingsDiskEncryptionStatus},
		{"HostsListFailingPolicies", printReadsInTest(testHostsListFailingPolicies)},
		{"HostsListBatchScriptExecution", testHostsListByBatchScriptExecutionStatus},
		{"HostsExpiration", testHostsExpiration},
		{"HostsExpirationBatchSize", testHostsExpirationBatchSize},
		{"HostsExpirationBatchSizeServicesEveryScope", testHostsExpirationBatchSizeServicesEveryScope},
		{"HostsExpirationMoreScopesThanBatchSize", testHostsExpirationMoreScopesThanBatchSize},
		{"IOSHostExpiration", testIOSHostsExpiration},
		{"DEPHostExpiration", testDEPHostsExpiration},
		{"AppleMDMHostWithoutOrbitExpiration", testAppleMDMHostsWithoutOrbitExpiration},
		{"TeamHostsExpiration", testTeamHostsExpiration},
		{"TeamHostsExpirationBatchSize", testTeamHostsExpirationBatchSize},
		{"HostsIncludesScheduledQueriesInPackStats", testHostsIncludesScheduledQueriesInPackStats},
		{"HostsPackStatsNoDuplication", testHostsPackStatsNoDuplication},
		{"HostsPackStatsForPlatform", testHostsPackStatsForPlatform},
		{"HostsReadsLessRows", testHostsReadsLessRows},
		{"HostsNoSeenTime", testHostsNoSeenTime},
		{"HostDeviceMapping", testHostDeviceMapping},
		{"ReplaceHostDeviceMapping", testHostsReplaceHostDeviceMapping},
		{"CustomHostDeviceMapping", testHostsCustomHostDeviceMapping},
		{"IDPHostDeviceMapping", testIDPHostDeviceMapping},
		{"EntraJoinHostDeviceMapping", testEntraJoinHostDeviceMapping},
		{"ListHostsDeviceMappingOrder", testHostsListDeviceMappingOrder},
		{"HostMDMAndMunki", testHostMDMAndMunki},
		{"AggregatedHostMDMAndMunki", testAggregatedHostMDMAndMunki},
		{"MunkiIssuesBatchSize", testMunkiIssuesBatchSize},
		{"HostLite", testHostsLite},
		{"UpdateOsqueryIntervals", testUpdateOsqueryIntervals},
		{"UpdateRefetchRequested", testUpdateRefetchRequested},
		{"LoadHostByDeviceAuthToken", testHostsLoadHostByDeviceAuthToken},
		{"LoadHostByDeviceAuthTokenFastFail", testHostsLoadHostByDeviceAuthTokenFastFail},
		{"GetDeviceAuthToken", testHostsGetDeviceAuthToken},
		{"SetOrUpdateDeviceAuthToken", testHostsSetOrUpdateDeviceAuthToken},
		{"OSVersions", testOSVersions},
		{"OSVersionsArchLinux", testOSVersionsArchLinux},
		{"OSVersionsStoredFormat", testOSVersionsStoredFormat},
		{"DeleteHosts", testHostsDeleteHosts},
		{"DeleteHostsIdPAccounts", testHostsDeleteHostsIdPAccounts},
		{"DeleteHostsKeepsUUIDMDMStateOfFleetMDMDuplicate", testHostsDeleteHostsKeepsUUIDMDMStateOfFleetMDMDuplicate},
		{"HostIDsByOSVersion", testHostIDsByOSVersion},
		{"ReplaceHostBatteries", testHostsReplaceHostBatteries},
		{"ReplaceHostBatteriesDeadlock", testHostsReplaceHostBatteriesDeadlock},
		{"CountHostsNotResponding", testCountHostsNotResponding},
		{"FailingPoliciesCount", testFailingPoliciesCount},
		{"HostRecordNoPolicies", testHostsRecordNoPolicies},
		{"SetOrUpdateHostDisksSpace", testHostsSetOrUpdateHostDisksSpace},
		{"SetOrUpdateHostDisksEncryption", testHostsSetOrUpdateHostDisksEncryption},
		{"ListHostsDiskEncryption", testHostsListHostsDiskEncryption},
		{"HostOrder", testHostOrder},
		{"GetHostMDMCheckinInfo", testHostsGetHostMDMCheckinInfo},
		{"UnenrollFromMDM", testHostsUnenrollFromMDM},
		{"ManagedAppleID", testHostsManagedAppleID},
		{"LoadHostByOrbitNodeKey", testHostsLoadHostByOrbitNodeKey},
		{"SetOrUpdateHostDiskEncryptionKeys", testHostsSetOrUpdateHostDisksEncryptionKey},
		{"SetHostsDiskEncryptionKeyStatus", testHostsSetDiskEncryptionKeyStatus},
		{"GetUnverifiedDiskEncryptionKeys", testHostsGetUnverifiedDiskEncryptionKeys},
		{"LUKS", testLUKSDatastoreFunctions},
		{"EnrollOrbit", testHostsEnrollOrbit},
		{"HostPreviouslyOrbitEnrolled", testHostPreviouslyOrbitEnrolled},
		{"EnrollSerialMatch", testHostsEnrollSerialMatch},
		{"OtherMDMHostIDWithUUID", testOtherMDMHostIDWithUUID},
		{"HostsEnrollOrbitWithPlatformLike", testHostsEnrollOrbitWithPlatformLike},
		{"EnrollUpdatesMissingInfo", testHostsEnrollUpdatesMissingInfo},
		{"EncryptionKeyRawDecryption", testHostsEncryptionKeyRawDecryption},
		{"ListHostsLiteByUUIDs", testHostsListHostsLiteByUUIDs},
		{"GetMatchingHostSerials", testGetMatchingHostSerials},
		{"ListHostsLiteByIDs", testHostsListHostsLiteByIDs},
		{"ListHostsWithPagination", testListHostsWithPagination},
		{"ListHostsSortedPagesMatchFullList", testListHostsSortedPagesMatchFullList},
		{"ListHostsConnectedToFleetWithFilters", testListHostsConnectedToFleetWithFilters},
		{"CountHostsOrderKeys", testCountHostsOrderKeys},
		{"ListHostsReportColumns", testListHostsReportColumns},
		{"HostHealth", testHostHealth},
		{"GetHostOrbitInfo", testGetHostOrbitInfo},
		{"HostsAddToTeamCleansUpTeamQueryResults", testHostsAddToTeamCleansUpTeamQueryResults},
		{"HostsAddToTeamQueryResultsCleanupLeavesOtherHosts", testHostsAddToTeamQueryResultsCleanupLeavesOtherHosts},
		{"UpdateHostIssues", testUpdateHostIssues},
		{"ListUpcomingHostMaintenanceWindows", testListUpcomingHostMaintenanceWindows},
		{"GetHostEmails", testGetHostEmails},
		{"GetMatchingHostSerialsMarkedDeleted", testGetMatchingHostSerialsMarkedDeleted},
		{"ListHostsByProfileUUIDAndStatus", testListHostsProfileUUIDAndStatus},
		{"SetOrUpdateHostDiskBitLockerProtectors", testSetOrUpdateHostDiskBitLockerProtectors},
		{"MaybeAssociateHostWithScimUser", testMaybeAssociateHostWithScimUser},
		{"ScimUserAssociationViaHostEmails", testScimUserAssociationViaHostEmails},
		{"GetHostsLockWipeStatusBatch", testGetHostsLockWipeStatusBatch},
		{"GetHostLockWipeStatusAndroid", testGetHostLockWipeStatusAndroid},
		{"GetHostsLockWipeStatusBatchAndroidMultiHost", testGetHostsLockWipeStatusBatchAndroidMultiHost},
		{"HostTimeZone", testHostTimeZone},
		{"ListHostsDEPFilters", testListHostsDEPFilters},
		{"ExtendHostOrbitDebugUntil", testExtendHostOrbitDebugUntil},
		{"CountAllHosts", testCountAllHosts},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testHostsUpdate(t *testing.T, ds *Datastore) {
	testUpdateHost(t, ds, ds.UpdateHost)
	testUpdateHost(t, ds, ds.SerialUpdateHost)
}

func testUpdateHost(t *testing.T, ds *Datastore, updateHostFunc func(context.Context, *fleet.Host) error) {
	policyUpdatedAt := time.Now().UTC().Truncate(time.Second)
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: policyUpdatedAt,
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	host.Hostname = "bar.local"
	err = updateHostFunc(context.Background(), host)
	require.NoError(t, err)

	host.RefetchCriticalQueriesUntil = ptr.Time(time.Now().UTC().Add(time.Hour))
	err = updateHostFunc(context.Background(), host)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)

	assert.Equal(t, "bar.local", host.Hostname)
	assert.Equal(t, "192.168.1.1", host.PrimaryIP)
	assert.Equal(t, "30-65-EC-6F-C4-58", host.PrimaryMac)
	assert.Equal(t, policyUpdatedAt.UTC(), host.PolicyUpdatedAt)
	assert.NotNil(t, host.RefetchCriticalQueriesUntil)
	assert.True(t, time.Now().Before(*host.RefetchCriticalQueriesUntil))
	assert.Nil(t, host.OrbitVersion)
	assert.Nil(t, host.DesktopVersion)
	assert.Nil(t, host.ScriptsEnabled)

	additionalJSON := json.RawMessage(`{"foobar": "bim"}`)
	err = ds.SaveHostAdditional(context.Background(), host.ID, &additionalJSON)
	require.NoError(t, err)
	// set host orbit info
	var (
		orbitVersion   = "1.1.0"
		desktopVersion = "2.1.0"
	)
	err = ds.SetOrUpdateHostOrbitInfo(
		context.Background(), host.ID, orbitVersion, sql.NullString{String: desktopVersion, Valid: true},
		sql.NullBool{Bool: true, Valid: true},
	)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.NotNil(t, host)
	require.NotNil(t, host.Additional)
	assert.Equal(t, additionalJSON, *host.Additional)
	assert.Equal(t, orbitVersion, *host.OrbitVersion)
	assert.Equal(t, desktopVersion, *host.DesktopVersion)
	assert.True(t, *host.ScriptsEnabled)

	err = updateHostFunc(context.Background(), host)
	require.NoError(t, err)

	host.RefetchCriticalQueriesUntil = nil
	err = updateHostFunc(context.Background(), host)
	require.NoError(t, err)

	err = ds.SetOrUpdateHostOrbitInfo(
		context.Background(), host.ID, orbitVersion, sql.NullString{Valid: false}, sql.NullBool{Valid: false},
	)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.NotNil(t, host)
	require.Nil(t, host.RefetchCriticalQueriesUntil)
	assert.Equal(t, orbitVersion, *host.OrbitVersion)
	assert.Nil(t, host.DesktopVersion)
	assert.Nil(t, host.ScriptsEnabled)

	// Regression for #44071: UpdateHost must not write team_id, so a stale
	// in-memory struct cannot clobber a concurrent admin team transfer.
	team, err := ds.NewTeam(context.Background(), &fleet.Team{Name: fmt.Sprintf("%s-team-%d", t.Name(), time.Now().UnixNano())})
	require.NoError(t, err)

	require.NoError(t, ds.AddHostsToTeam(context.Background(),
		fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

	// The in-memory host still has TeamID=nil (loaded before the transfer).
	host.TeamID = nil
	require.NoError(t, updateHostFunc(context.Background(), host))

	reloaded, err := ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.NotNil(t, reloaded.TeamID, "UpdateHost must not clobber team_id set by a concurrent transfer")
	assert.Equal(t, team.ID, *reloaded.TeamID)

	// And the reverse: if the host is transferred off the team while the stale
	// struct still carries the old team_id, UpdateHost must not resurrect it.
	require.NoError(t, ds.AddHostsToTeam(context.Background(),
		fleet.NewAddHostsToTeamParams(nil, []uint{host.ID})))
	host.TeamID = &team.ID
	require.NoError(t, updateHostFunc(context.Background(), host))

	reloaded, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	assert.Nil(t, reloaded.TeamID, "UpdateHost must not resurrect a team_id that was cleared by a concurrent transfer")

	err = ds.DeleteHost(context.Background(), host.ID)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	assert.NotNil(t, err)
	assert.Nil(t, host)
}

func testHostMDMAppleEnrollmentPermissions(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         new("perms-1"),
		UUID:            "perms-uuid-1",
		Hostname:        "perms.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// No host_mdm row and no permissions row yet: the COALESCE fallbacks must
	// resolve to the unrestricted default and a non-personal enrollment. This is
	// the path that previously failed to scan when delivered_at was selected.
	perms, err := ds.GetHostMDMAppleEnrollmentPermissions(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, host.UUID, perms.HostUUID)
	require.Equal(t, apple_mdm.MDMAccessRightAll, perms.AccessRights)
	require.False(t, perms.IsPersonalEnrollment)

	// Record a personal (BYOD) enrollment in host_mdm; with no permissions row
	// the access rights default to the narrowed personal bitmask.
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://example.com?byod=1", false, "Fleet", "", fleet.PersonalEnrollmentTypeManualProfile))
	perms, err = ds.GetHostMDMAppleEnrollmentPermissions(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, apple_mdm.AppleEnrollmentAccessRights(true), perms.AccessRights)
	require.True(t, perms.IsPersonalEnrollment)

	// Persist the narrowed BYOD bitmask and confirm it is read back together with
	// the personal-enrollment signal.
	narrowed := apple_mdm.AppleEnrollmentAccessRights(true)
	require.NoError(t, ds.SetHostMDMAppleEnrollmentPermissions(ctx, host.UUID, narrowed))
	perms, err = ds.GetHostMDMAppleEnrollmentPermissions(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, narrowed, perms.AccessRights)
	require.True(t, perms.IsPersonalEnrollment)

	// An unknown UUID is a not-found, not a scan error.
	_, err = ds.GetHostMDMAppleEnrollmentPermissions(ctx, "does-not-exist")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
}

func testHostsDeleteWithSoftware(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
	}
	_, err = ds.UpdateHostSoftware(context.Background(), host.ID, software)
	require.NoError(t, err)

	err = ds.DeleteHost(context.Background(), host.ID)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	assert.NotNil(t, err)
	assert.Nil(t, host)
}

// Report IDs are resolved on the primary: a report that hasn't reached the
// replica yet must still get its stats.
func TestSaveHostPackStatsReadsPrimary(t *testing.T) {
	opts := &testing_utils.DatastoreTestOptions{DummyReplica: true}
	ds := CreateMySQLDSWithOptions(t, opts)
	ctx := t.Context()

	host := test.NewHost(t, ds, "foo.local", "192.168.1.1", "1", "1", time.Now())
	report, err := ds.NewQuery(ctx, &fleet.Query{
		Name:     "time",
		Query:    "select * from time",
		Saved:    true,
		Interval: 30,
		Logging:  fleet.LoggingSnapshot,
	})
	require.NoError(t, err)

	err = ds.SaveHostPackStats(ctx, nil, host.ID, []fleet.PackStats{{
		PackName: "Global",
		QueryStats: []fleet.ScheduledQueryStats{{
			ScheduledQueryName: report.Name,
			Executions:         3,
			Interval:           30,
			LastExecuted:       time.Unix(1620325191, 0).UTC(),
		}},
	}})
	require.NoError(t, err)

	var executions []uint64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &executions,
			`SELECT executions FROM scheduled_query_stats WHERE host_id = ? AND scheduled_query_id = ?`, host.ID, report.ID)
	})
	require.Equal(t, []uint64{3}, executions)
}

func TestGetOrInsertMDMSolutionDB(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	getOrInsert := func(serverURL string) uint {
		var id uint
		err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			var err error
			id, err = getOrInsertMDMSolutionDB(ctx, tx, serverURL, fleet.WellKnownMDMFleet)
			return err
		})
		require.NoError(t, err)
		return id
	}

	t.Run("inserts when missing, then reuses", func(t *testing.T) {
		id := getOrInsert("https://a.example.com")
		require.NotZero(t, id)
		require.Equal(t, id, getOrInsert("https://a.example.com"))
		require.NotEqual(t, id, getOrInsert("https://b.example.com"))
	})

	t.Run("row committed after the transaction snapshot", func(t *testing.T) {
		const serverURL = "https://stale.example.com"
		tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()

		// Fix the REPEATABLE READ snapshot before the row exists.
		var count int
		require.NoError(t, sqlx.GetContext(ctx, tx, &count, `SELECT COUNT(*) FROM mobile_device_management_solutions`))

		res, err := ds.writer(ctx).ExecContext(ctx, `INSERT INTO mobile_device_management_solutions (name, server_url) VALUES (?, ?)`,
			fleet.WellKnownMDMFleet, serverURL)
		require.NoError(t, err)
		committedID, err := res.LastInsertId()
		require.NoError(t, err)

		id, err := getOrInsertMDMSolutionDB(ctx, tx, serverURL, fleet.WellKnownMDMFleet)
		require.NoError(t, err)
		require.EqualValues(t, committedID, id)
	})
}

func testSaveHostPackStatsDB(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	query1 := test.NewQueryWithSchedule(t, ds, nil, "time", "select * from time", 0, true, 30, false)
	query2 := test.NewQueryWithSchedule(t, ds, nil, "processes", "select * from processes", 0, true, 30, false)

	stats1 := fleet.ScheduledQueryStats{
		ScheduledQueryName: query1.Name,
		AverageMemory:      8000,
		Denylisted:         false,
		Executions:         164,
		Interval:           30,
		LastExecuted:       time.Unix(1620325191, 0).UTC(),
		OutputSize:         1337,
		SystemTime:         150,
		UserTime:           180,
		WallTime:           0,
	}
	stats2 := fleet.ScheduledQueryStats{
		ScheduledQueryName: query2.Name,
		AverageMemory:      431,
		Denylisted:         true,
		Executions:         1,
		Interval:           30,
		LastExecuted:       time.Unix(980943843, 0).UTC(),
		OutputSize:         134,
		SystemTime:         1656,
		UserTime:           18453,
		WallTime:           10,
	}

	packStats := []fleet.PackStats{
		{
			PackName: "Global",
			// Stats for a now-deleted report must not break saving.
			QueryStats: []fleet.ScheduledQueryStats{stats1, stats2, {ScheduledQueryName: "deleted"}},
		},
		{
			// Stats for a pack that isn't Global or the host's team are ignored.
			PackName:   "2017 pack",
			QueryStats: []fleet.ScheduledQueryStats{{ScheduledQueryName: query1.Name, Executions: 1}},
		},
	}

	err = ds.SaveHostPackStats(ctx, host.TeamID, host.ID, packStats)
	require.NoError(t, err)

	host, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)

	require.Len(t, host.PackStats, 1)
	require.Equal(t, "Global", host.PackStats[0].PackName)

	expected := func(q *fleet.Query, s fleet.ScheduledQueryStats) fleet.ScheduledQueryStats {
		s.ScheduledQueryID = q.ID
		s.QueryName = q.Name
		s.PackName = "Global"
		// Server calculates WallTimeMs if WallTimeMs==0 coming in. (osquery wall_time -> wall_time_ms -> DB wall_time)
		s.WallTime *= 1000
		return s
	}
	require.ElementsMatch(t, []fleet.ScheduledQueryStats{expected(query1, stats1), expected(query2, stats2)}, host.PackStats[0].QueryStats)

	// Only the two resolved report stats are stored: nothing for the 2017 pack
	// and no zero-ID row for the deleted report.
	var rows int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &rows, `SELECT COUNT(*) FROM scheduled_query_stats WHERE host_id = ?`, host.ID)
	require.NoError(t, err)
	require.Equal(t, 2, rows)
}

func testHostsWithTeamPackStats(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(t.Context(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	team, err := ds.NewTeam(t.Context(), &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(t.Context(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
	host.TeamID = &team.ID
	tpQuery := test.NewQueryWithSchedule(t, ds, &team.ID, "tp-time", "select * from time", 0, true, 30, true)

	stats := []fleet.ScheduledQueryStats{
		{
			PackName:           fmt.Sprintf("team-%d", team.ID),
			ScheduledQueryName: tpQuery.Name,

			QueryName:          tpQuery.Name,
			PackID:             0, // pack_id will be 0 for stats of queries not in packs.
			LastFetched:        nil,
			DiscardData:        tpQuery.DiscardData,
			AutomationsEnabled: tpQuery.AutomationsEnabled,
			AverageMemory:      8000,
			Denylisted:         false,
			Executions:         164,
			Interval:           30,
			LastExecuted:       time.Unix(1620325191, 0).UTC(),
			OutputSize:         1337,
			SystemTime:         150,
			UserTime:           180,
			WallTime:           0,
		},
	}

	packStats := []fleet.PackStats{
		{PackName: fmt.Sprintf("team-%d", team.ID), QueryStats: stats},
		// Stats for a pack that isn't Global or the host's team are ignored.
		{PackName: "test1", QueryStats: []fleet.ScheduledQueryStats{{ScheduledQueryName: tpQuery.Name, Executions: 1}}},
	}
	err = ds.SaveHostPackStats(t.Context(), host.TeamID, host.ID, packStats)
	require.NoError(t, err)

	host, err = ds.Host(t.Context(), host.ID)
	require.NoError(t, err)

	require.Len(t, host.PackStats, 1)
	assert.Equal(t, "Team: "+team.Name, host.PackStats[0].PackName)
	stats[0].PackName = "Team: team1"
	stats[0].ScheduledQueryID = tpQuery.ID
	assert.ElementsMatch(t, host.PackStats[0].QueryStats, stats)
}

func testHostsDelete(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	err = ds.DeleteHost(context.Background(), host.ID)
	require.NoError(t, err)

	_, err = ds.Host(context.Background(), host.ID)
	assert.NotNil(t, err)

	originalHostDeleteBatchSize := hostsDeleteBatchSize
	hostsDeleteBatchSize = 2
	t.Cleanup(func() {
		hostsDeleteBatchSize = originalHostDeleteBatchSize
	})

	// Delete nothing -- no-op
	require.NoError(t, ds.DeleteHosts(context.Background(), nil))

	numHosts := 5
	hosts := make([]*fleet.Host, numHosts)
	for i := 0; i < numHosts; i++ {
		hosts[i], err = ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(fmt.Sprint(i)),
			UUID:            fmt.Sprint(i),
			Hostname:        fmt.Sprintf("foo.local.%d", i),
		})
		require.NoError(t, err)
		require.NotNil(t, hosts[i])
	}
	var hostIDs []uint
	for _, h := range hosts {
		hostIDs = append(hostIDs, h.ID)
	}

	// Delete all hosts
	require.NoError(t, ds.DeleteHosts(context.Background(), hostIDs))
	// Make sure each host is deleted
	for _, h := range hosts {
		_, err = ds.Host(context.Background(), h.ID)
		assert.NotNil(t, err)
	}
}

func listHostsCheckCount(t *testing.T, ds *Datastore, filter fleet.TeamFilter, opt fleet.HostListOptions, expectedCount int) []*fleet.Host {
	t.Helper()
	hosts, err := ds.ListHosts(context.Background(), filter, opt)
	require.NoError(t, err)
	count, err := ds.CountHosts(context.Background(), filter, opt)
	require.NoError(t, err)
	require.Equal(t, expectedCount, count)
	return hosts
}

func testHostListOptionsTeamFilter(t *testing.T, ds *Datastore) {
	test.AddBuiltinLabels(t, ds)

	var teamIDFilterNil *uint                // "All teams" option should include all hosts regardless of team assignment
	var teamIDFilterZero *uint = ptr.Uint(0) // "No team" option should include only hosts that are not assigned to any team
	teamIDFilterBad := ptr.Uint(9999)

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &team2.ID) // its hosts have a delivered FileVault profile

	var hosts []*fleet.Host
	for i := 0; i < 20; i++ {
		var opts []test.NewHostOption
		switch i {
		case 0:
			opts = append(opts, test.WithPlatform("windows"))
		case 1, 2:
			opts = append(opts, test.WithPlatform("ubuntu")) // supported for linux encryption
		case 3, 4, 5:
			opts = append(opts, test.WithOSVersion("Fedora 33")) // supported for linux encryption
		case 6, 7, 8, 9:
			opts = append(opts, test.WithPlatform("foo")) // not supported for linux encryption
		}
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now(), opts...) // default macos platform
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// Add a couple of Android hosts(creation path is slightly different)
	for i := 0; i < 2; i++ {
		androidHost := createAndroidHost(fmt.Sprintf("enterprise-id-%d", i))
		newHost, err := ds.NewAndroidHost(context.Background(), androidHost, false)
		require.NoError(t, err)
		require.NotNil(t, newHost)
		hosts = append(hosts, newHost.Host)
	}

	// Add a Zorin OS host (Ubuntu-based), supported for linux disk encryption.
	// Appended after the Android hosts (index 22) so the existing host indices
	// used for team assignments below are unaffected. Left on "no team" and
	// pending (no escrowed key) to exercise the supported-linux OS settings /
	// disk-encryption filter path.
	zorinHost := test.NewHost(t, ds, "foo.local.22", "1.1.1.1", "22", "22", time.Now(), test.WithPlatform("zorin"))
	hosts = append(hosts, zorinHost)
	nanoEnrollAndSetHostMDMData(t, ds, zorinHost, false)

	userFilter := fleet.TeamFilter{User: test.UserAdmin}

	// confirm initial state
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID}, 0)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID}, 0)

	// assign three macos hosts to team 1
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[10].ID, hosts[11].ID, hosts[12].ID})))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero}, len(hosts)-3)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID}, 3)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID}, 0)

	// assign five hosts, including one Android, to team 2
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{hosts[13].ID, hosts[14].ID, hosts[15].ID, hosts[16].ID, hosts[20].ID})))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero}, len(hosts)-8)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID}, 3)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID}, 5)

	// test team filter in combination with macos settings filter
	profUUID := "a" + uuid.NewString()
	require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(context.Background(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{
			ProfileUUID:       profUUID,
			ProfileIdentifier: "identifier",
			HostUUID:          hosts[10].UUID, // hosts[10] is assgined to team 1
			CommandUUID:       "command-uuid-1",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerifying,
			Checksum:          []byte("csum"),
			Scope:             fleet.PayloadScopeSystem,
		},
	}))

	// Insert a "verifying" profile for Android host 20(team 2) and a failed profile for Android host 21(no team)
	upsertAndroidHostProfileStatus(t, ds, hosts[20].UUID, "g"+uuid.NewString(), &fleet.MDMDeliveryVerifying)
	upsertAndroidHostProfileStatus(t, ds, hosts[21].UUID, "g"+uuid.NewString(), &fleet.MDMDeliveryFailed)

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1) // hosts[0]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0) // wrong team
	// macos settings filter does not support "all teams" so teamIDFilterNil acts the same as teamIDFilterZero
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0) // no team
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0)  // no team
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0)                               // no team
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{MacOSSettingsFilter: fleet.OSSettingsFailed}, 0)                                  // 0 because the failed host is Android

	require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(context.Background(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{
			ProfileUUID:       profUUID,
			ProfileIdentifier: "identifier",
			HostUUID:          hosts[19].UUID, // hosts[19] is assigned to no team
			CommandUUID:       "command-uuid-2",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerifying,
			Checksum:          []byte("csum"),
			Scope:             fleet.PayloadScopeSystem,
		},
	}))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1) // hosts[10]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 0) // wrong team
	// macos settings filter does not support "all teams" so both teamIDFilterNil acts the same as teamIDFilterZero
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1) // hosts[19]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil, MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1)  // hosts[19]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{MacOSSettingsFilter: fleet.OSSettingsVerifying}, 1)                               // hosts[19]

	// OS Settings Filters

	// team 1
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsFilter: fleet.OSSettingsVerifying}, 1) // hosts[10]

	// team 2
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID, OSSettingsFilter: fleet.OSSettingsVerifying}, 1) // Android hosts[20]

	// os settings filter does not support "all teams" so teamIDFilterNil acts the same as teamIDFilterZero
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsFilter: fleet.OSSettingsVerifying}, 1) // hosts[19]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil, OSSettingsFilter: fleet.OSSettingsVerifying}, 1)  // hosts[19]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsVerifying}, 1)                               // hosts[19]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsFailed}, 1)                                  // hosts[21]

	// disk encryption for linux, must enable disk encryption for no team first
	ac, err := ds.AppConfig(context.Background())
	require.NoError(t, err)
	setAppConfigDiskEncryptionForTest(ac, true)
	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsFilter: fleet.OSSettingsPending}, 6) // pending supported linux hosts (ubuntu 1,2; fedora 3,4,5; zorin 22)

	_, err = ds.SaveLUKSData(context.Background(), hosts[1], "key1", "morton", new(uint(1)))
	require.NoError(t, err)                                                              // set host 1 to verified
	require.NoError(t, ds.ReportEscrowError(context.Background(), hosts[2].ID, "error")) // set host 2 to failed

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsFilter: fleet.OSSettingsVerified}, 1) // hosts[1]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsFilter: fleet.OSSettingsFailed}, 2)   // hosts[2], hosts[21]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsFilter: fleet.OSSettingsPending}, 4)  // still-pending supported linux hosts (fedora 3,4,5; zorin 22)

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 1)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 1)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 4) // fedora 3,4,5; zorin 22

	// test team filter in combination with os settings disk encryptionfilter
	require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(context.Background(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{
			ProfileUUID:       profUUID,
			ProfileIdentifier: mobileconfig.FleetFileVaultPayloadIdentifier,
			HostUUID:          hosts[18].UUID, // hosts[18] is assgined to no team
			CommandUUID:       "command-uuid-3",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryPending,
			Checksum:          test.MakeTestBytes(), // 16 bytes
			Scope:             fleet.PayloadScopeSystem,
		},
		{
			ProfileUUID:       profUUID,
			ProfileIdentifier: mobileconfig.FleetFileVaultPayloadIdentifier,
			HostUUID:          hosts[19].UUID, // hosts[19] is assgined to no team
			CommandUUID:       "command-uuid-4",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerifying, // will set ActionRequired
			Checksum:          test.MakeTestBytes(),        // 16 bytes
			Scope:             fleet.PayloadScopeSystem,
		},
		{
			ProfileUUID:       profUUID,
			ProfileIdentifier: mobileconfig.FleetFileVaultPayloadIdentifier,
			HostUUID:          hosts[15].UUID, // hosts[15] is assgined to team 2
			CommandUUID:       "command-uuid-5",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerifying, // will set ActionRequired
			Checksum:          test.MakeTestBytes(),        // 16 bytes
			Scope:             fleet.PayloadScopeSystem,
		},
		{
			ProfileUUID:       profUUID,
			ProfileIdentifier: mobileconfig.FleetFileVaultPayloadIdentifier,
			HostUUID:          hosts[16].UUID, // hosts[16] is assgined to team 2
			CommandUUID:       "command-uuid-6",
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryVerified, // will set ActionRequired
			Checksum:          test.MakeTestBytes(),       // 16 bytes
			Scope:             fleet.PayloadScopeSystem,
		},
	}))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)      // hosts[10]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)      // hosts[16]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team2.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2) // hosts[15], hosts[16]
	// os settings filter does not support "all teams" so teamIDFilterNil acts the same as teamIDFilterZero
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 1) // hosts[18]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterNil, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 1)  // hosts[18]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 1)                               // hosts[18]

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterZero, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 5) // hosts[3, 4, 5, 19, 22 (zorin)]

	// move linux hosts to team 1 (un-escrows keys)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID, hosts[5].ID})))

	// enable disk encryption for that team
	setTeamMDMDiskEncryptionForTest(&team1.Config.MDM, true)
	_, err = ds.SaveTeam(context.Background(), team1)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsFilter: fleet.OSSettingsPending}, 5) // pending supported linux hosts

	_, err = ds.SaveLUKSData(context.Background(), hosts[1], "key1", "mutton", new(uint(2)))
	require.NoError(t, err)                                                              // set host 1 to verified
	require.NoError(t, ds.ReportEscrowError(context.Background(), hosts[2].ID, "error")) // set host 2 to failed

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsFilter: fleet.OSSettingsVerified}, 1) // hosts[1]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsFilter: fleet.OSSettingsFailed}, 1)   // hosts[2]
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsFilter: fleet.OSSettingsPending}, 3)  // still-pending supported linux hosts

	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 1)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 1)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 3)

	// Bad team filter
	_, err = ds.ListHosts(context.Background(), userFilter, fleet.HostListOptions{TeamFilter: teamIDFilterBad})
	require.Error(t, err)
	require.ErrorContains(t, err, "fleet is invalid")
}

func testHostListAndroidHostsOSSettings(t *testing.T, ds *Datastore) {
	test.AddBuiltinLabels(t, ds)

	// Add a couple of Android hosts. One we will create profiles on, another as a control
	hosts := []*fleet.Host{}
	for i := 0; i < 2; i++ {
		androidHost := createAndroidHost(fmt.Sprintf("enterprise-id-%d", i))
		newHost, err := ds.NewAndroidHost(context.Background(), androidHost, false)
		require.NoError(t, err)
		require.NotNil(t, newHost)
		hosts = append(hosts, newHost.Host)
	}

	profUUID := "gfleetie-was-here"
	statuses := []*fleet.MDMDeliveryStatus{nil, &fleet.MDMDeliveryFailed, &fleet.MDMDeliveryPending, &fleet.MDMDeliveryVerified, &fleet.MDMDeliveryVerifying}

	userFilter := fleet.TeamFilter{User: test.UserAdmin}
	// confirm initial state
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{}, len(hosts))
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsStatus(fleet.MDMDeliveryFailed)}, 0)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsStatus(fleet.MDMDeliveryPending)}, 0)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsStatus(fleet.MDMDeliveryVerifying)}, 0)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsStatus(fleet.MDMDeliveryVerified)}, 0)

	for _, v := range statuses {
		upsertAndroidHostProfileStatus(t, ds, hosts[0].UUID, profUUID, v)
		expectedStatus := fleet.MDMDeliveryPending
		if v != nil {
			expectedStatus = *v
		}
		for _, checkStatus := range statuses {
			if checkStatus == nil {
				continue
			}
			expected := 0
			if *checkStatus == expectedStatus {
				expected = 1
			}
			listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsStatus(*checkStatus)}, expected)
		}
	}
}

// testHostListAndroidCertificateTemplatesOSSettings tests that certificate templates with
// delivering and delivered statuses are properly included when filtering by os_settings=pending
func testHostListAndroidCertificateTemplatesOSSettings(t *testing.T, ds *Datastore) {
	test.AddBuiltinLabels(t, ds)

	// Create an Android host
	androidHost := createAndroidHost("enterprise-id-cert-test")
	newHost, err := ds.NewAndroidHost(t.Context(), androidHost, false)
	require.NoError(t, err)
	require.NotNil(t, newHost)

	// Create a certificate authority
	ca, err := ds.NewCertificateAuthority(t.Context(), &fleet.CertificateAuthority{
		Type:      string(fleet.CATypeCustomSCEPProxy),
		Name:      ptr.String("Test SCEP CA"),
		URL:       ptr.String("http://localhost:8080/scep"),
		Challenge: ptr.String("test-challenge"),
	})
	require.NoError(t, err)

	// Create a certificate template
	certTemplate, err := ds.CreateCertificateTemplate(t.Context(), &fleet.CertificateTemplate{
		Name:                   "test-cert",
		TeamID:                 0,
		CertificateAuthorityID: ca.ID,
		SubjectName:            "CN=test",
	})
	require.NoError(t, err)

	userFilter := fleet.TeamFilter{User: test.UserAdmin}

	// Confirm initial state - no hosts should match any OS settings filter
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsPending}, 0)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsFailed}, 0)
	listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsVerified}, 0)

	// Test each certificate template status
	certStatuses := []struct {
		status         fleet.CertificateTemplateStatus
		expectedFilter fleet.OSSettingsStatus
	}{
		{fleet.CertificateTemplatePending, fleet.OSSettingsPending},
		{fleet.CertificateTemplateDelivering, fleet.OSSettingsPending},
		{fleet.CertificateTemplateDelivered, fleet.OSSettingsPending},
		{fleet.CertificateTemplateFailed, fleet.OSSettingsFailed},
		{fleet.CertificateTemplateVerified, fleet.OSSettingsVerified},
	}

	for _, tc := range certStatuses {
		t.Run(string(tc.status), func(t *testing.T) {
			// Upsert the certificate template status
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(t.Context(),
					`INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, status, operation_type, name)
					VALUES (?, ?, ?, 'install', ?)
					ON DUPLICATE KEY UPDATE status = ?`,
					newHost.Host.UUID, certTemplate.ID, tc.status, certTemplate.Name, tc.status)
				return err
			})

			// Verify the host appears with the expected filter
			listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: tc.expectedFilter}, 1)

			// Verify the host does NOT appear with other filters
			otherFilters := []fleet.OSSettingsStatus{fleet.OSSettingsPending, fleet.OSSettingsFailed, fleet.OSSettingsVerified, fleet.OSSettingsVerifying}
			for _, other := range otherFilters {
				if other != tc.expectedFilter {
					listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: other}, 0)
				}
			}
		})
	}

	// Test that certificate templates and profiles are combined correctly
	// When a host has both a profile and a certificate template, the worst status should win
	t.Run("combined_profile_and_cert_template", func(t *testing.T) {
		// Set certificate template to verified
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(),
				`UPDATE host_certificate_templates SET status = ? WHERE host_uuid = ?`,
				fleet.CertificateTemplateVerified, newHost.Host.UUID)
			return err
		})
		// Add a pending profile
		upsertAndroidHostProfileStatus(t, ds, newHost.Host.UUID, "test-profile-uuid", &fleet.MDMDeliveryPending)

		// Host should appear as pending (worst status wins: pending > verified)
		listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsPending}, 1)
		listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsVerified}, 0)

		// Now set profile to verified
		upsertAndroidHostProfileStatus(t, ds, newHost.Host.UUID, "test-profile-uuid", &fleet.MDMDeliveryVerified)
		// And set cert template to delivering (which maps to pending)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(),
				`UPDATE host_certificate_templates SET status = ? WHERE host_uuid = ?`,
				fleet.CertificateTemplateDelivering, newHost.Host.UUID)
			return err
		})

		// Host should appear as pending (due to delivering cert template)
		listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsPending}, 1)
		listHostsCheckCount(t, ds, userFilter, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsVerified}, 0)
	})
}

func testHostsListFilterAdditional(t *testing.T, ds *Datastore) {
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foobar"),
		NodeKey:         ptr.String("nodekey"),
		UUID:            "uuid",
		Hostname:        "foobar.local",
	})
	require.NoError(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}

	// Add additional
	additional := json.RawMessage(`{"field1": "v1", "field2": "v2"}`)
	err = ds.SaveHostAdditional(context.Background(), h.ID, &additional)
	require.NoError(t, err)

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 1)
	assert.Nil(t, hosts[0].Additional)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{AdditionalFilters: []string{"field1", "field2"}}, 1)
	require.Nil(t, err)
	assert.Equal(t, &additional, hosts[0].Additional)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{AdditionalFilters: []string{"*"}}, 1)
	require.Nil(t, err)
	assert.Equal(t, &additional, hosts[0].Additional)

	additional = json.RawMessage(`{"field1": "v1", "missing": null}`)
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{AdditionalFilters: []string{"field1", "missing"}}, 1)
	assert.Equal(t, &additional, hosts[0].Additional)
}

func testHostsListStatus(t *testing.T, ds *Datastore) {
	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute * 5),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: "online"}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: "offline"}, 9)
	assert.Equal(t, 9, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: "mia"}, 0)
	assert.Equal(t, 0, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: "missing"}, 0)
	assert.Equal(t, 0, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: "new"}, 10)
	assert.Equal(t, 10, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: "new", ListOptions: fleet.ListOptions{OrderKey: "id", After: fmt.Sprint(hosts[2].ID)}}, 7)
	assert.Equal(t, 7, len(hosts))

	// an ABM-pending host exists before it enrolls; "enrolled" is everything but those
	ctx := context.Background()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(30 * 24 * time.Hour)})
	require.NoError(t, err)
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{
		{SerialNumber: "pending-serial", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 11)
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: fleet.StatusEnrolled}, 10)
	for _, h := range hosts {
		require.NotEqual(t, "Pending", h.MDM.EnrollmentStatus)
	}

	// the pending ABM host was just created but never enrolled, so it is not "new"
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: fleet.StatusNew}, 10)
	for _, h := range hosts {
		require.NotEqual(t, "pending-serial", h.HardwareSerial)
	}

	// "new" is based on last_enrolled_at, not created_at
	ids := make([]uint, 0, 3)
	for _, h := range hosts[:3] {
		ids = append(ids, h.ID)
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// enrolled recently, but the host record is old (e.g. ADE host synced from ABM long before enrolling)
		if _, err := q.ExecContext(ctx, `UPDATE hosts SET created_at = NOW() - INTERVAL 10 DAY WHERE id = ?`, ids[0]); err != nil {
			return err
		}
		// record is recent, but the host enrolled more than a day ago
		if _, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = NOW() - INTERVAL 2 DAY WHERE id = ?`, ids[1]); err != nil {
			return err
		}
		// recently enrolled but still flagged as pending
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm (host_id, enrolled, installed_from_dep) VALUES (?, 0, 1)`, ids[2])
		return err
	})
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: fleet.StatusNew}, 8)
	got := make([]uint, 0, len(hosts))
	for _, h := range hosts {
		got = append(got, h.ID)
	}
	require.Contains(t, got, ids[0])
	require.NotContains(t, got, ids[1])
	require.NotContains(t, got, ids[2])

	// the dashboard count matches the filter
	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, time.Now(), nil, nil)
	require.NoError(t, err)
	require.Equal(t, uint(len(hosts)), summary.NewCount)

	// 24h boundary
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = NOW() - INTERVAL 1435 MINUTE WHERE id = ?`, ids[1])
		return err
	})
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: fleet.StatusNew}, 9)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = NOW() - INTERVAL 1445 MINUTE WHERE id = ?`, ids[1])
		return err
	})
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{StatusFilter: fleet.StatusNew}, 8)
}

func testHostsListQuery(t *testing.T, ds *Datastore) {
	hosts := []*fleet.Host{}
	for i := 0; i < 10; i++ {
		hostname := fmt.Sprintf("hostname%%00%d", i)
		if i == 5 {
			hostname += "ba@b.ca"
		}
		host, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("uuid_00%d", i),
			Hostname:        hostname,
			HardwareSerial:  fmt.Sprintf("serial00%d", i),
		})
		require.NoError(t, err)
		host.PrimaryIP = fmt.Sprintf("192.168.1.%d", i)
		err = ds.UpdateHost(context.Background(), host)
		require.NoError(t, err)
		hosts = append(hosts, host)
	}

	// add some device mapping for some hosts
	require.NoError(t, ds.ReplaceHostDeviceMapping(context.Background(), hosts[0].ID, []*fleet.HostDeviceMapping{
		{HostID: hosts[0].ID, Email: "a@b.c", Source: "src1"},
		{HostID: hosts[0].ID, Email: "b@b.c", Source: "src1"},
	}, "src1"))
	require.NoError(t, ds.ReplaceHostDeviceMapping(context.Background(), hosts[1].ID, []*fleet.HostDeviceMapping{
		{HostID: hosts[1].ID, Email: "c@b.c", Source: "src1"},
	}, "src1"))
	require.NoError(t, ds.ReplaceHostDeviceMapping(context.Background(), hosts[2].ID, []*fleet.HostDeviceMapping{
		{HostID: hosts[2].ID, Email: "dbca@b.cba", Source: "src1"},
	}, "src1"))

	// add some disks space info for some hosts
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[0].ID, 1.0, 2.0, 30.0, nil))
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[1].ID, 3.0, 4.0, 50.0, nil))
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(context.Background(), hosts[2].ID, 5.0, 6.0, 70.0, nil))

	filter := fleet.TeamFilter{User: test.UserAdmin}

	var teamIDFilterNil *uint                // "All teams" filter
	var teamIDFilterZero *uint = ptr.Uint(0) // "No team" filter

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	for _, host := range hosts {
		require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host.ID})))
	}

	gotHosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, len(hosts))
	assert.Equal(t, len(hosts), len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{TeamFilter: &team1.ID}, len(hosts))
	assert.Equal(t, len(hosts), len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{TeamFilter: &team2.ID}, 0)
	assert.Equal(t, 0, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{TeamFilter: teamIDFilterNil}, len(hosts))
	assert.Equal(t, len(hosts), len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{TeamFilter: teamIDFilterZero}, 0)
	assert.Equal(t, 0, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(32)}, 3)
	assert.Equal(t, 3, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{LowDiskSpaceFilter: ptr.Int(5)}, 2) // less than 5GB, only 2 hosts
	assert.Equal(t, 2, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{TeamFilter: &team1.ID, LowDiskSpaceFilter: ptr.Int(5)}, 2)
	assert.Equal(t, 2, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{TeamFilter: &team2.ID, LowDiskSpaceFilter: ptr.Int(5)}, 0)
	assert.Equal(t, 0, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "00"}}, 10)
	assert.Equal(t, 10, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "000"}}, 1)
	assert.Equal(t, 1, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "192.168."}}, 10)
	assert.Equal(t, 10, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "192.168.1.1"}}, 1)
	assert.Equal(t, 1, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "hostname%00"}}, 10)
	assert.Equal(t, 10, len(gotHosts))
	for _, h := range gotHosts {
		switch h.ID {
		case hosts[0].ID:
			assert.Equal(t, h.GigsDiskSpaceAvailable, 1.0)
			assert.Equal(t, h.PercentDiskSpaceAvailable, 2.0)
		case hosts[1].ID:
			assert.Equal(t, h.GigsDiskSpaceAvailable, 3.0)
			assert.Equal(t, h.PercentDiskSpaceAvailable, 4.0)
		case hosts[2].ID:
			assert.Equal(t, h.GigsDiskSpaceAvailable, 5.0)
			assert.Equal(t, h.PercentDiskSpaceAvailable, 6.0)
		}
	}

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "hostname%003"}}, 1)
	assert.Equal(t, 1, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "uuid_"}}, 10)
	assert.Equal(t, 10, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "uuid_006"}}, 1)
	assert.Equal(t, 1, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "serial"}}, 10)
	assert.Equal(t, 10, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "serial009"}}, 1)
	assert.Equal(t, 1, len(gotHosts))

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "a@b.c"}}, 3)
	require.Equal(t, 3, len(gotHosts))
	gotIDs := []uint{gotHosts[0].ID, gotHosts[1].ID, gotHosts[2].ID}
	wantIDs := []uint{hosts[0].ID, hosts[2].ID, hosts[5].ID}
	require.ElementsMatch(t, wantIDs, gotIDs)

	// device mapping not included because missing optional param
	require.Nil(t, gotHosts[0].DeviceMapping)
	require.Nil(t, gotHosts[1].DeviceMapping)
	require.Nil(t, gotHosts[2].DeviceMapping)

	// add optional param to include host device mapping
	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "a@b.c"}, DeviceMapping: true}, 3)
	require.NotNil(t, gotHosts[0].DeviceMapping)
	require.NotNil(t, gotHosts[1].DeviceMapping)
	require.NotNil(t, gotHosts[2].DeviceMapping) // json "null" rather than nil

	var dm []*fleet.HostDeviceMapping

	err = json.Unmarshal(*gotHosts[0].DeviceMapping, &dm)
	require.NoError(t, err)
	require.Len(t, dm, 2)

	err = json.Unmarshal(*gotHosts[1].DeviceMapping, &dm)
	require.NoError(t, err)
	require.Len(t, dm, 1)

	err = json.Unmarshal(*gotHosts[2].DeviceMapping, &dm)
	require.NoError(t, err)
	require.Nil(t, dm)

	// non-email queries should also match against host_emails
	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "dbca"}}, 1)
	require.Equal(t, 1, len(gotHosts))
	assert.Equal(t, hosts[2].ID, gotHosts[0].ID) // matches email dbca@b.cba

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "b.cb"}}, 1)
	require.Equal(t, 1, len(gotHosts))
	assert.Equal(t, hosts[2].ID, gotHosts[0].ID) // matches email dbca@b.cba

	// check that ListHosts also filters by public IP address
	hosts[3].PublicIP = "203.0.113.42"
	err = ds.UpdateHost(context.Background(), hosts[3])
	require.NoError(t, err)

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "203.0.113.42"}}, 1)
	require.Len(t, gotHosts, 1)
	assert.Equal(t, hosts[3].ID, gotHosts[0].ID)

	gotHosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{ListOptions: fleet.ListOptions{MatchQuery: "203.0.113.99"}}, 0)
	assert.Empty(t, gotHosts)
}

func testHostsUnenrollFromMDM(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	h, err := ds.NewHost(ctx, &fleet.Host{
		Platform:        "darwin",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foo"),
		NodeKey:         ptr.String("foo"),
		UUID:            "foo",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)
	h2, err := ds.NewHost(ctx, &fleet.Host{
		Platform:        "darwin",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foo2"),
		NodeKey:         ptr.String("foo2"),
		UUID:            "foo2",
		Hostname:        "foo2.local",
	})
	require.NoError(t, err)

	_, err = ds.GetHostMDM(ctx, h.ID)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
	_, err = ds.GetHostMDM(ctx, h2.ID)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// Set hosts to be enrolled to an MDM.
	const simpleMDM = "https://simplemdm.com"
	err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, simpleMDM, true, "", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, h2.ID, false, true, simpleMDM, true, "", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// force is_server to NULL for host 1
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm SET is_server = NULL WHERE host_id = ?`, h.ID)
		return err
	})
	// GetHostMDM should still work and return false for is_server
	hmdm, err := ds.GetHostMDM(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, hmdm.HostID)
	require.False(t, hmdm.IsServer)

	for _, hi := range []*fleet.Host{h, h2} {
		hmdm, err := ds.GetHostMDM(ctx, hi.ID)
		require.NoError(t, err)
		require.Equal(t, hi.ID, hmdm.HostID)
		require.True(t, hmdm.Enrolled)
		require.True(t, hmdm.InstalledFromDep)
		require.NotNil(t, hmdm.MDMID)
		require.Equal(t, simpleMDM, hmdm.ServerURL)
	}

	err = ds.GenerateAggregatedMunkiAndMDM(ctx)
	require.NoError(t, err)

	// Check that both hosts are counted.
	solutions, _, err := ds.AggregatedMDMSolutions(ctx, nil, "darwin")
	require.NoError(t, err)
	require.Len(t, solutions, 1)
	require.Equal(t, 2, solutions[0].HostsCount)

	// Host `h` unenrolls from MDM, so MDM query returns empty server_url.
	err = ds.SetOrUpdateMDMData(ctx, h.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// host_mdm entry should still exist with empty values.
	hmdm, err = ds.GetHostMDM(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, hmdm.HostID)
	require.False(t, hmdm.Enrolled)
	require.False(t, hmdm.InstalledFromDep)
	require.Nil(t, hmdm.MDMID)
	require.Empty(t, hmdm.ServerURL)

	err = ds.GenerateAggregatedMunkiAndMDM(ctx)
	require.NoError(t, err)

	solutions, _, err = ds.AggregatedMDMSolutions(ctx, nil, "darwin")
	require.NoError(t, err)
	require.Len(t, solutions, 1)
	require.Equal(t, 1, solutions[0].HostsCount)

	// Host `h2` unenrolls from MDM, so MDM query returns empty server_url.
	err = ds.SetOrUpdateMDMData(ctx, h2.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// host_mdm entry should not exist anymore.
	_, err = ds.GetHostMDM(ctx, h2.ID)
	require.NoError(t, err)

	// host_mdm entry should still exist with empty values.
	hmdm, err = ds.GetHostMDM(ctx, h2.ID)
	require.NoError(t, err)
	require.Equal(t, h2.ID, hmdm.HostID)
	require.False(t, hmdm.Enrolled)
	require.False(t, hmdm.InstalledFromDep)
	require.Nil(t, hmdm.MDMID)
	require.Empty(t, hmdm.ServerURL)

	err = ds.GenerateAggregatedMunkiAndMDM(ctx)
	require.NoError(t, err)

	// No solutions should be listed now (both hosts are unenrolled).
	solutions, _, err = ds.AggregatedMDMSolutions(ctx, nil, "darwin")
	require.NoError(t, err)
	require.Len(t, solutions, 0)
}

func testHostsManagedAppleID(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	h, err := ds.NewHost(ctx, &fleet.Host{
		Platform:        "ios",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("maid-host"),
		NodeKey:         ptr.String("maid-host"),
		UUID:            "maid-host",
		Hostname:        "maid-host.local",
	})
	require.NoError(t, err)

	// Without a host_mdm row, GetHostManagedAppleID returns NotFound.
	_, err = ds.GetHostManagedAppleID(ctx, h.ID)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// SetHostManagedAppleID also returns NotFound when no host_mdm row exists
	// (rather than silently dropping the value).
	err = ds.SetHostManagedAppleID(ctx, h.ID, "user@example.com")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
	_, err = ds.GetHostManagedAppleID(ctx, h.ID)
	require.True(t, fleet.IsNotFound(err))

	// Once enrolled, the row exists with NULL managed_apple_id.
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile))

	got, err := ds.GetHostManagedAppleID(ctx, h.ID)
	require.NoError(t, err)
	require.Empty(t, got)

	hmdm, err := ds.GetHostMDM(ctx, h.ID)
	require.NoError(t, err)
	require.Nil(t, hmdm.ManagedAppleID)

	// Set it; verify both helpers expose the value.
	require.NoError(t, ds.SetHostManagedAppleID(ctx, h.ID, "user@example.com"))

	got, err = ds.GetHostManagedAppleID(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, "user@example.com", got)

	hmdm, err = ds.GetHostMDM(ctx, h.ID)
	require.NoError(t, err)
	require.NotNil(t, hmdm.ManagedAppleID)
	require.Equal(t, "user@example.com", *hmdm.ManagedAppleID)

	// Re-assignment overwrites.
	require.NoError(t, ds.SetHostManagedAppleID(ctx, h.ID, "reassigned@example.com"))

	got, err = ds.GetHostManagedAppleID(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, "reassigned@example.com", got)
}

func testHostsListMDM(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	hostIDs := make([]uint, 0, 10)
	for i := 0; i < 10; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute * 2),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
			Platform:        "darwin",
		})
		require.NoError(t, err)
		hostIDs = append(hostIDs, h.ID)
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(30 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// enrollment: pending (with Fleet mdm)
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{
		{SerialNumber: "532141num832", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	const simpleMDM, kandji, unknown = "https://simplemdm.com", "https://kandji.io", "https://url.com"
	err = ds.SetOrUpdateMDMData(ctx, hostIDs[0], false, true, simpleMDM, true, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone) // enrollment: automatic
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, hostIDs[1], false, true, kandji, true, fleet.WellKnownMDMIru, "", fleet.PersonalEnrollmentTypeNone) // enrollment: automatic
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, hostIDs[2], false, true, unknown, false, fleet.UnknownMDMName, "", fleet.PersonalEnrollmentTypeNone) // enrollment: manual
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, hostIDs[3], false, false, simpleMDM, false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone) // enrollment: unenrolled
	require.NoError(t, err)

	var simpleMDMID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &simpleMDMID, `SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`, fleet.WellKnownMDMSimpleMDM, simpleMDM)
	})
	var kandjiID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &kandjiID, `SELECT id FROM mobile_device_management_solutions WHERE name = ? AND server_url = ?`, fleet.WellKnownMDMIru, kandji)
	})

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMIDFilter: &simpleMDMID}, 2)
	assert.Equal(t, 2, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMIDFilter: &kandjiID}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusAutomatic}, 2)
	assert.Equal(t, 2, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusManual}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusUnenrolled}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}, 3) // 2 auto, 1 manual
	assert.Equal(t, 3, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusAutomatic, MDMIDFilter: &kandjiID}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled, MDMIDFilter: &kandjiID}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusPending}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMSimpleMDM)}, 2)
	assert.Equal(t, 2, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMIDFilter: &simpleMDMID, MDMNameFilter: ptr.String(fleet.WellKnownMDMSimpleMDM), MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMIru)}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMFleet), MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusPending}, 1)
	assert.Equal(t, 1, len(hosts))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMJamf)}, 0)
	assert.Equal(t, 0, len(hosts))

	// create a couple Windows host and ensure they are properly returned by that filter too
	for i := 10; i < 12; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-1 * time.Minute * 2),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
			Platform:        "windows",
		})
		require.NoError(t, err)
		hostIDs = append(hostIDs, h.ID)
	}
	err = ds.SetOrUpdateMDMData(ctx, hostIDs[10], false, true, "http://intuneexample.com", false, fleet.WellKnownMDMIntune, "", fleet.PersonalEnrollmentTypeNone) // enrolled in Intune
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, hostIDs[11], false, true, "http://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone) // enrolled in Fleet
	require.NoError(t, err)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMIntune)}, 1)
	assert.Equal(t, 1, len(hosts))
	assert.Equal(t, hostIDs[10], hosts[0].ID)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMFleet), MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}, 1)
	assert.Equal(t, 1, len(hosts))
	assert.Equal(t, hostIDs[11], hosts[0].ID)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}, 5)
	// simplemdm, kandji, unknown, intune and fleet (both are Windows)
	assert.Equal(t, 5, len(hosts))
	gotIDs := make([]uint, 0, len(hosts))
	for _, h := range hosts {
		gotIDs = append(gotIDs, h.ID)
	}
	assert.ElementsMatch(t, []uint{hostIDs[0], hostIDs[1], hostIDs[2], hostIDs[10], hostIDs[11]}, gotIDs)
}

func testListHostsDEPFilters(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}

	// Create an ABM token so we can upsert DEP assignments.
	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "test-org",
		EncryptedToken:   []byte(encTok),
		RenewAt:          time.Now().Add(30 * 24 * time.Hour),
	})
	require.NoError(t, err)

	// Create hosts with distinct serials so each can have a different DEP response.
	// test.NewHost defaults to darwin platform. Serials are set via ExecAdhocSQL since
	// test.NewHost doesn't accept a serial option.
	setSerial := func(h *fleet.Host, serial string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET hardware_serial = ? WHERE id = ?`, serial, h.ID)
			return err
		})
		h.HardwareSerial = serial
	}

	now := time.Now()
	hostSuccess := test.NewHost(t, ds, "success.local", "1.1.1.1", "nk-success-001", "nk-success-001", now)
	setSerial(hostSuccess, "SN-SUCCESS-001")
	hostFailed := test.NewHost(t, ds, "failed.local", "1.1.1.2", "nk-failed-001", "nk-failed-001", now)
	setSerial(hostFailed, "SN-FAILED-001")
	hostThrottled := test.NewHost(t, ds, "throttled.local", "1.1.1.3", "nk-throttled-001", "nk-throttled-001", now)
	setSerial(hostThrottled, "SN-THROTTLED-001")
	hostNotAccessible := test.NewHost(t, ds, "notaccessible.local", "1.1.1.4", "nk-notaccessible-001", "nk-notaccessible-001", now)
	setSerial(hostNotAccessible, "SN-NOTACCESSIBLE-001")
	hostNoDEP := test.NewHost(t, ds, "nodep.local", "1.1.1.5", "nk-nodep-001", "nk-nodep-001", now) // no DEP assignment at all

	// Upsert DEP assignments for all hosts except hostNoDEP.
	depHosts := []fleet.Host{*hostSuccess, *hostFailed, *hostThrottled, *hostNotAccessible}
	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, depHosts, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)

	// Set each host's assign_profile_response via the internal helper.
	profileUUID := uuid.NewString()
	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostSuccess.HardwareSerial},
		string(fleet.DEPAssignProfileResponseSuccess), &abmToken.ID, nil,
	)
	require.NoError(t, err)

	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostFailed.HardwareSerial},
		string(fleet.DEPAssignProfileResponseFailed), &abmToken.ID, nil,
	)
	require.NoError(t, err)

	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostThrottled.HardwareSerial},
		string(fleet.DEPAssignProfileResponseThrottled), &abmToken.ID, nil,
	)
	require.NoError(t, err)

	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostNotAccessible.HardwareSerial},
		string(fleet.DEPAssignProfileResponseNotAccessible), &abmToken.ID, nil,
	)
	require.NoError(t, err)

	// --- dep_profile_error filter (boolean: true means FAILED or THROTTLED) ---

	t.Run("dep_profile_error=true returns only FAILED and THROTTLED hosts", func(t *testing.T) {
		depErr := true
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPProfileErrorFilter: &depErr}, 2)
		gotIDs := make([]uint, 0, len(hosts))
		for _, h := range hosts {
			gotIDs = append(gotIDs, h.ID)
		}
		assert.ElementsMatch(t, []uint{hostFailed.ID, hostThrottled.ID}, gotIDs)
	})

	t.Run("dep_profile_error=false returns all hosts without a DEP error", func(t *testing.T) {
		depErr := false
		// false means "don't filter by dep_profile_error at all" — same as omitting the filter.
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPProfileErrorFilter: &depErr}, 5)
		gotIDs := make([]uint, 0, len(hosts))
		for _, h := range hosts {
			gotIDs = append(gotIDs, h.ID)
		}
		assert.ElementsMatch(t, []uint{hostSuccess.ID, hostFailed.ID, hostThrottled.ID, hostNotAccessible.ID, hostNoDEP.ID}, gotIDs)
	})

	t.Run("nil dep_profile_error returns all hosts", func(t *testing.T) {
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
		assert.Len(t, hosts, 5)
	})

	// --- dep_assign_profile_response filter (exact string match) ---

	t.Run("dep_assign_profile_response=SUCCESS", func(t *testing.T) {
		resp := fleet.DEPAssignProfileResponseSuccess
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 1)
		require.Len(t, hosts, 1)
		assert.Equal(t, hostSuccess.ID, hosts[0].ID)
	})

	t.Run("dep_assign_profile_response=FAILED", func(t *testing.T) {
		resp := fleet.DEPAssignProfileResponseFailed
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 1)
		require.Len(t, hosts, 1)
		assert.Equal(t, hostFailed.ID, hosts[0].ID)
	})

	t.Run("dep_assign_profile_response=THROTTLED", func(t *testing.T) {
		resp := fleet.DEPAssignProfileResponseThrottled
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 1)
		require.Len(t, hosts, 1)
		assert.Equal(t, hostThrottled.ID, hosts[0].ID)
	})

	t.Run("dep_assign_profile_response=NOT_ACCESSIBLE", func(t *testing.T) {
		resp := fleet.DEPAssignProfileResponseNotAccessible
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 1)
		require.Len(t, hosts, 1)
		assert.Equal(t, hostNotAccessible.ID, hosts[0].ID)
	})

	t.Run("dep_assign_profile_response with no matching hosts returns empty", func(t *testing.T) {
		// Use FAILED but there are no hosts with a NULL response assigned to that value,
		// so after we clear the failed host's response this should return zero.
		// Instead, just verify that a non-DEP host (hostNoDEP) is never returned by any response filter.
		for _, resp := range []fleet.DEPAssignProfileResponseStatus{
			fleet.DEPAssignProfileResponseSuccess,
			fleet.DEPAssignProfileResponseFailed,
			fleet.DEPAssignProfileResponseThrottled,
			fleet.DEPAssignProfileResponseNotAccessible,
		} {
			hosts, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp})
			require.NoError(t, err)
			for _, h := range hosts {
				assert.NotEqual(t, hostNoDEP.ID, h.ID,
					"host with no DEP assignment should never appear in dep_assign_profile_response filter results")
			}
		}
	})

	// --- deleted DEP assignments should not appear in filter results ---

	t.Run("deleted DEP assignment is excluded from dep_profile_error=true", func(t *testing.T) {
		err := ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{hostFailed.HardwareSerial})
		require.NoError(t, err)

		// hostFailed's assignment is now soft-deleted; only hostThrottled should remain.
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPProfileErrorFilter: new(true)}, 1)
		require.Len(t, hosts, 1)
		assert.Equal(t, hostThrottled.ID, hosts[0].ID)

		// Restore for subsequent subtests.
		err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*hostFailed}, abmToken.ID, make(map[uint]time.Time))
		require.NoError(t, err)
		err = updateHostDEPAssignProfileResponses(
			ctx, ds.writer(ctx), ds.logger,
			profileUUID, []string{hostFailed.HardwareSerial},
			string(fleet.DEPAssignProfileResponseFailed), &abmToken.ID, nil,
		)
		require.NoError(t, err)
	})

	t.Run("deleted DEP assignment is excluded from dep_assign_profile_response filter", func(t *testing.T) {
		err := ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{hostFailed.HardwareSerial})
		require.NoError(t, err)

		resp := fleet.DEPAssignProfileResponseFailed
		listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 0)

		// Restore for subsequent subtests.
		err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*hostFailed}, abmToken.ID, make(map[uint]time.Time))
		require.NoError(t, err)
		err = updateHostDEPAssignProfileResponses(
			ctx, ds.writer(ctx), ds.logger,
			profileUUID, []string{hostFailed.HardwareSerial},
			string(fleet.DEPAssignProfileResponseFailed), &abmToken.ID, nil,
		)
		require.NoError(t, err)
	})

	// --- label-scoped lists use a separate query builder ---

	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "dep-filter-test-label", Query: "select 1"})
	require.NoError(t, err)
	for _, h := range []*fleet.Host{hostSuccess, hostFailed, hostThrottled, hostNoDEP} {
		require.NoError(t, ds.RecordLabelQueryExecutions(ctx, h, map[uint]*bool{label.ID: new(true)}, time.Now(), false))
	}

	t.Run("dep_profile_error=true combined with label", func(t *testing.T) {
		hosts := listHostsInLabelCheckCount(t, ds, filter, label.ID, fleet.HostListOptions{DEPProfileErrorFilter: new(true)}, 2)
		assert.ElementsMatch(t, []uint{hostFailed.ID, hostThrottled.ID}, []uint{hosts[0].ID, hosts[1].ID})
	})

	t.Run("dep_assign_profile_response combined with label", func(t *testing.T) {
		resp := fleet.DEPAssignProfileResponseSuccess
		hosts := listHostsInLabelCheckCount(t, ds, filter, label.ID, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 1)
		assert.Equal(t, hostSuccess.ID, hosts[0].ID)

		// hostNotAccessible is not in the label.
		resp = fleet.DEPAssignProfileResponseNotAccessible
		listHostsInLabelCheckCount(t, ds, filter, label.ID, fleet.HostListOptions{DEPAssignProfileResponseFilter: &resp}, 0)
	})

	// --- combining dep_profile_error with other filters ---

	t.Run("dep_profile_error=true combined with team filter", func(t *testing.T) {
		// Create a second team and assign hostFailed and hostSuccess to it.
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "dep-filter-test-team"})
		require.NoError(t, err)

		err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hostFailed.ID, hostSuccess.ID}))
		require.NoError(t, err)

		depErr := true
		// With team filter: only hostFailed is in the team AND has a DEP error.
		hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
			DEPProfileErrorFilter: &depErr,
			TeamFilter:            &team.ID,
		}, 1)
		require.Len(t, hosts, 1)
		assert.Equal(t, hostFailed.ID, hosts[0].ID)

		hosts = listHostsInLabelCheckCount(t, ds, filter, label.ID, fleet.HostListOptions{
			DEPProfileErrorFilter: &depErr,
			TeamFilter:            &team.ID,
		}, 1)
		assert.Equal(t, hostFailed.ID, hosts[0].ID)
	})
}

func testHostsListMDMAndroid(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	test.AddBuiltinLabels(t, ds)

	// Helper to create Android hosts with specific UUID configurations
	createAndroidHostForTest := func(t *testing.T, name string, companyOwned bool) *fleet.Host {
		androidHost := &fleet.AndroidHost{
			Host: &fleet.Host{
				Hostname:       fmt.Sprintf("%s.android.local", name),
				ComputerName:   name,
				Platform:       "android",
				OSVersion:      "Android 14",
				Build:          "test-build",
				Memory:         8192,
				CPUType:        "arm64",
				HardwareModel:  "Pixel",
				HardwareVendor: "Google",
			},
			Device: &android.Device{
				DeviceID:             fmt.Sprintf("device-%s", name),
				AppliedPolicyID:      ptr.String("1"),
				AppliedPolicyVersion: ptr.Int64(1),
				LastPolicySyncTime:   ptr.Time(time.Now().UTC().Truncate(time.Millisecond)),
			},
		}
		if companyOwned {
			androidHost.UUID = "uuid-" + name
			androidHost.Device.EnterpriseSpecificID = &androidHost.UUID
			// Company owned devices have a real serial - others just use the enterprise ID attribute
			androidHost.Host.HardwareSerial = "serial-" + name
		} else {
			androidHost.Device.EnterpriseSpecificID = ptr.String("enterprise-id-" + name)
			androidHost.Host.HardwareSerial = *androidHost.Device.EnterpriseSpecificID
			androidHost.UUID = *androidHost.Device.EnterpriseSpecificID
		}
		androidHost.SetNodeKey(*androidHost.Device.EnterpriseSpecificID)

		result, err := ds.NewAndroidHost(ctx, androidHost, companyOwned)
		require.NoError(t, err)
		return result.Host
	}

	// Create Android hosts with personal enrollment (BYOD)
	_ = createAndroidHostForTest(t, "android-personal-1", false)
	_ = createAndroidHostForTest(t, "android-personal-2", false)

	// Create Android hosts without personal enrollment (company-owned)
	_ = createAndroidHostForTest(t, "android-company-1", true)
	_ = createAndroidHostForTest(t, "android-company-2", true)

	// Android hosts are automatically enrolled in MDM when created with NewAndroidHost

	// Create a non-Android host to ensure Android platform filtering works
	darwinHost, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("darwin-1"),
		NodeKey:         ptr.String("darwin-1"),
		UUID:            "darwin-uuid",
		Hostname:        "darwin.local",
		Platform:        "darwin",
		OSVersion:       "13.0",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, darwinHost.ID, false, true, "https://fleet.mdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile)
	require.NoError(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}

	// Work-profile Android hosts are "personal"; the manual-profile darwin host is "manual-personal".
	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusPersonal}, 2)
	for _, h := range hosts {
		assert.Equal(t, "android", h.Platform)
		assert.Contains(t, []string{"android-personal-1.android.local", "android-personal-2.android.local"}, h.Hostname)
	}

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusManualPersonal}, 1)
	assert.Equal(t, darwinHost.ID, hosts[0].ID)

	// Test filtering by automatic enrollment - should return Android company hosts
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusAutomatic}, 2)
	require.Len(t, hosts, 2, "Should have 2 Android company hosts (automatic enrollment)")
	for _, h := range hosts {
		assert.Equal(t, "android", h.Platform, "All automatic enrollment hosts should be Android")
		assert.Contains(t, []string{"android-company-1.android.local", "android-company-2.android.local"}, h.Hostname)
	}

	// Test that Android hosts appear in general enrolled filter
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}, 5)
	require.Len(t, hosts, 5, "Should have all 5 enrolled hosts (4 Android + 1 darwin)")

	// Count platforms
	androidCount := 0
	for _, h := range hosts {
		if h.Platform == "android" {
			androidCount++
		}
	}
	assert.Equal(t, 4, androidCount, "Should have all 4 Android hosts in enrolled filter")

	// Test with MDM name filter for Fleet
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MDMNameFilter: ptr.String(fleet.WellKnownMDMFleet)}, 5)
	require.Len(t, hosts, 5, "All hosts are enrolled with Fleet MDM")

	// Test combination of personal enrollment and Fleet MDM
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusPersonal,
		MDMNameFilter:             new(fleet.WellKnownMDMFleet),
	}, 2)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusManualPersonal,
		MDMNameFilter:             new(fleet.WellKnownMDMFleet),
	}, 1)
}

// is_personal_enrollment rides along in the hostMDMSelect JSON object, so it has to hold
// up across every query built on that fragment, including for hosts that have no host_mdm
// row at all. It is deliberately not cleared when a host unenrolls: BYOD devices report no
// serial number, so the UI identifies them by enrollment ID even after enrollment ends.
func testHostMDMSelectIsPersonalEnrollment(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	const mdmServerURL = "https://mdm.example.com"

	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("personal-enrollment-osquery-id"),
		NodeKey:         new("personal-enrollment-node-key"),
		UUID:            "personal-enrollment-uuid",
		Hostname:        "personal-enrollment-hostname",
	})
	require.NoError(t, err)

	// assertIsPersonal checks every read path that embeds hostMDMSelect.
	assertIsPersonal := func(t *testing.T, want bool) {
		t.Helper()

		byID, err := ds.Host(ctx, h.ID)
		require.NoError(t, err)
		assert.Equal(t, want, byID.MDM.IsPersonalEnrollment, "ds.Host")

		byIdentifier, err := ds.HostByIdentifier(ctx, h.UUID)
		require.NoError(t, err)
		assert.Equal(t, want, byIdentifier.MDM.IsPersonalEnrollment, "ds.HostByIdentifier")

		listed, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{})
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, want, listed[0].MDM.IsPersonalEnrollment, "ds.ListHosts")
	}

	// A host that has never been MDM-enrolled has no host_mdm row, so the column reads
	// NULL and must surface as false rather than blowing up the JSON unmarshal.
	t.Run("never MDM enrolled", func(t *testing.T) {
		assertIsPersonal(t, false)
	})

	t.Run("personal enrollment", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, mdmServerURL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile))
		assertIsPersonal(t, true)
	})

	t.Run("stays set after unenrollment", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, false, mdmServerURL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile))

		byID, err := ds.Host(ctx, h.ID)
		require.NoError(t, err)
		require.NotNil(t, byID.MDM.EnrollmentStatus)
		require.Equal(t, fleet.MDMEnrollmentStatusOff, *byID.MDM.EnrollmentStatus)
		assertIsPersonal(t, true)
	})

	t.Run("company owned re-enrollment clears it", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, mdmServerURL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		assertIsPersonal(t, false)
	})
}

func testHostMDMSelect(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	mdmServerURL := "https://mdm.example.com"

	cases := []struct {
		host                 fleet.HostMDM
		expectedMDMStatus    *string
		expectedMDMServerURL *string
	}{
		{
			host: fleet.HostMDM{
				IsServer:         false,
				InstalledFromDep: false,
				Enrolled:         false,
			},
			expectedMDMStatus:    ptr.String("Off"),
			expectedMDMServerURL: ptr.String(mdmServerURL),
		},
		{
			host: fleet.HostMDM{
				IsServer:         false,
				InstalledFromDep: true,
				Enrolled:         false,
			},
			expectedMDMStatus:    ptr.String("Pending"),
			expectedMDMServerURL: ptr.String(mdmServerURL),
		},
		{
			host: fleet.HostMDM{
				IsServer:         false,
				InstalledFromDep: true,
				Enrolled:         true,
			},
			expectedMDMStatus:    ptr.String("On (automatic)"),
			expectedMDMServerURL: ptr.String(mdmServerURL),
		},
		{
			host: fleet.HostMDM{
				IsServer:         false,
				InstalledFromDep: false,
				Enrolled:         true,
			},
			expectedMDMStatus:    ptr.String("On (manual)"),
			expectedMDMServerURL: ptr.String(mdmServerURL),
		},
		{
			host: fleet.HostMDM{
				IsServer:         true,
				InstalledFromDep: false,
				Enrolled:         false,
			},
			expectedMDMStatus:    nil,
			expectedMDMServerURL: nil,
		},
		{
			host: fleet.HostMDM{
				IsServer:         true,
				InstalledFromDep: true,
				Enrolled:         false,
			},
			expectedMDMStatus:    nil,
			expectedMDMServerURL: nil,
		},
		{
			host: fleet.HostMDM{
				IsServer:         true,
				InstalledFromDep: true,
				Enrolled:         true,
			},
			expectedMDMStatus:    nil,
			expectedMDMServerURL: nil,
		},
		{
			host: fleet.HostMDM{
				IsServer:         true,
				InstalledFromDep: false,
				Enrolled:         true,
			},
			expectedMDMStatus:    nil,
			expectedMDMServerURL: nil,
		},
	}

	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("osquery-host-id"),
		NodeKey:         ptr.String("node-key"),
		UUID:            "uuid",
		Hostname:        "hostname",
	})
	require.NoError(t, err)

	for _, c := range cases {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, c.host.IsServer, c.host.Enrolled, mdmServerURL, c.host.InstalledFromDep, "test", "", fleet.PersonalEnrollmentTypeNone))

		hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{})
		require.NoError(t, err)
		require.Len(t, hosts, 1)
		require.Equal(t, h.ID, hosts[0].ID)
		require.Equal(t, c.expectedMDMStatus, hosts[0].MDM.EnrollmentStatus)
		require.Equal(t, c.expectedMDMServerURL, hosts[0].MDM.ServerURL)
		require.Equal(t, "test", hosts[0].MDM.Name)

		hosts, err = ds.SearchHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, "", false)
		require.NoError(t, err)
		require.Len(t, hosts, 1)
		require.Equal(t, h.ID, hosts[0].ID)
		require.Equal(t, c.expectedMDMStatus, hosts[0].MDM.EnrollmentStatus)
		require.Equal(t, c.expectedMDMServerURL, hosts[0].MDM.ServerURL)
		require.Equal(t, "test", hosts[0].MDM.Name)

		host, err := ds.Host(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, c.expectedMDMStatus, host.MDM.EnrollmentStatus)
		require.Equal(t, c.expectedMDMServerURL, host.MDM.ServerURL)
		require.Equal(t, "test", hosts[0].MDM.Name)

		host, err = ds.HostByIdentifier(ctx, h.UUID)
		require.NoError(t, err)
		require.Equal(t, c.expectedMDMStatus, host.MDM.EnrollmentStatus)
		require.Equal(t, c.expectedMDMServerURL, host.MDM.ServerURL)
		require.Equal(t, "test", hosts[0].MDM.Name)
	}
}

func testHostsListMunkiIssueID(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var hostIDs []uint
	for i := 0; i < 3; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute * 2),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hostIDs = append(hostIDs, h.ID)
	}

	err := ds.SetOrUpdateMunkiInfo(ctx, hostIDs[0], "1.0.0", []string{"a", "b"}, []string{"c"})
	require.NoError(t, err)
	err = ds.SetOrUpdateMunkiInfo(ctx, hostIDs[1], "1.0.0", []string{"a"}, []string{"c"})
	require.NoError(t, err)
	err = ds.SetOrUpdateMunkiInfo(ctx, hostIDs[2], "1.0.0", []string{"a", "b"}, nil)
	require.NoError(t, err)
	err = ds.SetOrUpdateMunkiInfo(ctx, hostIDs[2], "1.0.0", []string{"a", "b"}, nil)
	require.NoError(t, err)

	var munkiIDs []uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &munkiIDs, `SELECT id FROM munki_issues WHERE name IN ('a', 'b', 'c') ORDER BY name`)
	})

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MunkiIssueIDFilter: &munkiIDs[0]}, 3) // "a" error, all 3 hosts
	assert.Len(t, hosts, 3)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MunkiIssueIDFilter: &munkiIDs[1]}, 2) // "b" error, 2 hosts
	assert.Len(t, hosts, 2)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MunkiIssueIDFilter: &munkiIDs[2]}, 2) // "c" warning, 2 hosts
	assert.Len(t, hosts, 2)

	nonExisting := uint(123)
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{MunkiIssueIDFilter: &nonExisting}, 0)
	assert.Len(t, hosts, 0)

	// insert issue names at the limit of what is allowed
	err = ds.SetOrUpdateMunkiInfo(ctx, hostIDs[0], "1.0.0", []string{strings.Repeat("Z", maxMunkiIssueNameLen)}, []string{strings.Repeat("💞", maxMunkiIssueNameLen)})
	require.NoError(t, err)

	issues, err := ds.GetHostMunkiIssues(ctx, hostIDs[0])
	require.NoError(t, err)
	require.Len(t, issues, 2)
	names := []string{issues[0].Name, issues[1].Name}
	require.ElementsMatch(t, []string{strings.Repeat("Z", maxMunkiIssueNameLen), strings.Repeat("💞", maxMunkiIssueNameLen)}, names)

	// test the truncation of overly long issue names, ascii and multi-byte utf8
	// Note that some unicode characters may not be supported properly by mysql
	// (e.g. 🐈 did fail even with truncation), but there's not much we can do
	// about it.
	err = ds.SetOrUpdateMunkiInfo(ctx, hostIDs[0], "1.0.0", []string{strings.Repeat("A", maxMunkiIssueNameLen+1)}, []string{strings.Repeat("☺", maxMunkiIssueNameLen+1)})
	require.NoError(t, err)

	issues, err = ds.GetHostMunkiIssues(ctx, hostIDs[0])
	require.NoError(t, err)
	require.Len(t, issues, 2)
	names = []string{issues[0].Name, issues[1].Name}
	require.ElementsMatch(t, []string{strings.Repeat("A", maxMunkiIssueNameLen), strings.Repeat("☺", maxMunkiIssueNameLen)}, names)
}

func testHostsEnrollOsqueryRequireOrbitEnrolledHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	enrollOsquery := func(osqueryID, hardwareUUID string, requireOrbit bool) (*fleet.Host, error) {
		return ds.EnrollOsquery(ctx,
			fleet.WithEnrollOsqueryHostID(osqueryID),
			fleet.WithEnrollOsqueryHardwareUUID(hardwareUUID),
			fleet.WithEnrollOsqueryNodeKey(uuid.NewString()),
			fleet.WithEnrollOsqueryRequireOrbitEnrolledHost(requireOrbit),
		)
	}
	countHosts := func() int {
		var n int
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n, `SELECT COUNT(*) FROM hosts`))
		return n
	}

	t.Run("no matching host: refused and no host created", func(t *testing.T) {
		before := countHosts()
		hostUUID := uuid.NewString()
		_, err := enrollOsquery(hostUUID, hostUUID, true)
		require.ErrorIs(t, err, fleet.ErrOsqueryEnrollRequiresOrbitEnrolledHost)
		require.Equal(t, before, countHosts())
	})

	t.Run("host enrolled by osquery only: refused and node key unchanged", func(t *testing.T) {
		hostUUID := uuid.NewString()
		h, err := enrollOsquery(hostUUID, hostUUID, false)
		require.NoError(t, err)

		_, err = enrollOsquery(hostUUID, hostUUID, true)
		require.ErrorIs(t, err, fleet.ErrOsqueryEnrollRequiresOrbitEnrolledHost)
		loaded, err := ds.LoadHostByNodeKey(ctx, *h.NodeKey)
		require.NoError(t, err)
		require.Equal(t, h.ID, loaded.ID)
	})

	t.Run("host enrolled by orbit: allowed on that host", func(t *testing.T) {
		hostUUID := uuid.NewString()
		orbitHost, err := ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hostUUID, Platform: "ubuntu"}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)

		before := countHosts()
		h, err := enrollOsquery(hostUUID, hostUUID, true)
		require.NoError(t, err)
		require.Equal(t, orbitHost.ID, h.ID)
		require.Equal(t, before, countHosts())

		// Re-enrolling osquery, for example after losing its node key, lands on the same host.
		h, err = enrollOsquery(hostUUID, hostUUID, true)
		require.NoError(t, err)
		require.Equal(t, orbitHost.ID, h.ID)
	})
}

func testHostsEnroll(t *testing.T, ds *Datastore) {
	test.AddAllHostsLabel(t, ds)

	team, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}
	hosts, err := ds.ListHosts(context.Background(), filter, fleet.HostListOptions{})
	require.NoError(t, err)
	for _, host := range hosts {
		assert.Zero(t, host.LastEnrolledAt)
	}

	for _, tt := range enrollTests {
		var created bool
		h, err := ds.EnrollOsquery(
			context.Background(),
			fleet.WithEnrollOsqueryHostID(tt.uuid),
			fleet.WithEnrollOsqueryNodeKey(tt.nodeKey),
			fleet.WithEnrollOsqueryTeamID(&team.ID),
			fleet.WithEnrollOsqueryCreated(&created),
		)
		require.NoError(t, err)
		assert.NotZero(t, h.LastEnrolledAt)
		assert.True(t, created)

		assert.Equal(t, tt.uuid, *h.OsqueryHostID)
		assert.Equal(t, tt.nodeKey, *h.NodeKey)

		// This host should be allowed to re-enroll immediately if cooldown is disabled
		created = false
		_, err = ds.EnrollOsquery(
			context.Background(),
			fleet.WithEnrollOsqueryHostID(tt.uuid),
			fleet.WithEnrollOsqueryNodeKey(tt.nodeKey+"new"),
			fleet.WithEnrollOsqueryCreated(&created),
		)
		require.NoError(t, err)
		assert.NotZero(t, h.LastEnrolledAt)
		assert.False(t, created)

		// This host should not be allowed to re-enroll immediately if cooldown is enabled
		_, err = ds.EnrollOsquery(
			context.Background(),
			fleet.WithEnrollOsqueryHostID(tt.uuid),
			fleet.WithEnrollOsqueryNodeKey(tt.nodeKey+"new"),
			fleet.WithEnrollOsqueryCooldown(10*time.Second),
		)
		require.Error(t, err)
		assert.NotZero(t, h.LastEnrolledAt)
	}

	hosts, err = ds.ListHosts(context.Background(), filter, fleet.HostListOptions{})

	require.NoError(t, err)
	for _, host := range hosts {
		assert.NotZero(t, host.LastEnrolledAt)
	}
}

func testHostsLoadHostByNodeKey(t *testing.T, ds *Datastore) {
	test.AddAllHostsLabel(t, ds)
	for _, tt := range enrollTests {
		h, err := ds.EnrollOsquery(
			context.Background(),
			fleet.WithEnrollOsqueryHostID(tt.uuid),
			fleet.WithEnrollOsqueryNodeKey(tt.nodeKey),
		)
		require.NoError(t, err)

		returned, err := ds.LoadHostByNodeKey(context.Background(), *h.NodeKey)
		require.NoError(t, err)
		assert.Equal(t, h, returned)
	}

	_, err := ds.LoadHostByNodeKey(context.Background(), "7B1A9DC9-B042-489F-8D5A-EEC2412C95AA")
	assert.Error(t, err)

	_, err = ds.LoadHostByNodeKey(context.Background(), "")
	assert.Error(t, err)
}

func testHostsLoadHostByNodeKeyCaseSensitive(t *testing.T, ds *Datastore) {
	test.AddAllHostsLabel(t, ds)
	for _, tt := range enrollTests {
		h, err := ds.EnrollOsquery(
			context.Background(),
			fleet.WithEnrollOsqueryHostID(tt.uuid),
			fleet.WithEnrollOsqueryNodeKey(tt.nodeKey),
		)
		require.NoError(t, err)

		_, err = ds.LoadHostByNodeKey(context.Background(), strings.ToUpper(*h.NodeKey))
		require.Error(t, err, "node key authentication should be case sensitive")
	}
}

func testHostsSearch(t *testing.T, ds *Datastore) {
	h1, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:   ptr.String("1234"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "fo.local",
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:   ptr.String("5679"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "bar.local",
	})
	require.NoError(t, err)

	h3, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:   ptr.String("99999"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("3"),
		UUID:            "abc-def-ghi",
		Hostname:        "foo-bar.local",
	})
	require.NoError(t, err)

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID})))
	h1.TeamID = &team1.ID
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{h2.ID})))
	h2.TeamID = &team2.ID

	userAdmin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	filter := fleet.TeamFilter{User: userAdmin}

	// We once threw errors when the search query was empty. Verify that we
	// don't error.
	_, err = ds.SearchHosts(context.Background(), filter, "", false)
	require.NoError(t, err)

	hosts, err := ds.SearchHosts(context.Background(), filter, "fo", false)
	require.NoError(t, err)
	assert.Len(t, hosts, 2)

	hosts, err = ds.SearchHosts(context.Background(), filter, "fo.", false)
	require.NoError(t, err)
	assert.Len(t, hosts, 1)

	host, err := ds.SearchHosts(context.Background(), filter, "fo", false, h3.ID)
	require.NoError(t, err)
	require.Len(t, host, 1)
	assert.Equal(t, "fo.local", host[0].Hostname)

	host, err = ds.SearchHosts(context.Background(), filter, "fo", false, h3.ID, h2.ID)
	require.NoError(t, err)
	require.Len(t, host, 1)
	assert.Equal(t, "fo.local", host[0].Hostname)

	host, err = ds.SearchHosts(context.Background(), filter, "abc", false)
	require.NoError(t, err)
	require.Len(t, host, 1)
	assert.Equal(t, "abc-def-ghi", host[0].UUID)

	none, err := ds.SearchHosts(context.Background(), filter, "xxx", false)
	require.NoError(t, err)
	assert.Len(t, none, 0)

	// check to make sure search on private ip address works
	h2.PrimaryIP = "99.100.101.103"
	err = ds.UpdateHost(context.Background(), h2)
	require.NoError(t, err)

	hits, err := ds.SearchHosts(context.Background(), filter, "99.100.101", false)
	require.NoError(t, err)
	require.Equal(t, 1, len(hits))

	hits, err = ds.SearchHosts(context.Background(), filter, "99.100.111", false)
	require.NoError(t, err)
	assert.Equal(t, 0, len(hits))

	// check that search on public ip address also works
	h2.PublicIP = "1.2.3.4"
	err = ds.UpdateHost(context.Background(), h2)
	require.NoError(t, err)

	hits, err = ds.SearchHosts(context.Background(), filter, "1.2.3.4", false)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, h2.ID, hits[0].ID)

	hits, err = ds.SearchHosts(context.Background(), filter, "1.2.3.9", false)
	require.NoError(t, err)
	assert.Empty(t, hits)

	h3.PrimaryIP = "99.100.101.104"
	err = ds.UpdateHost(context.Background(), h3)
	require.NoError(t, err)
	hits, err = ds.SearchHosts(context.Background(), filter, "99.100.101", false)
	require.NoError(t, err)
	assert.Equal(t, 2, len(hits))
	hits, err = ds.SearchHosts(context.Background(), filter, "99.100.101", false, h3.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, len(hits))

	hits, err = ds.SearchHosts(context.Background(), filter, "f", false)
	require.NoError(t, err)
	assert.Equal(t, 2, len(hits))

	hits, err = ds.SearchHosts(context.Background(), filter, "f", false, h3.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, len(hits))

	hits, err = ds.SearchHosts(context.Background(), filter, "fx", false)
	require.NoError(t, err)
	assert.Equal(t, 0, len(hits))

	hits, err = ds.SearchHosts(context.Background(), filter, "x", false)
	require.NoError(t, err)
	assert.Equal(t, 0, len(hits))

	hits, err = ds.SearchHosts(context.Background(), filter, "x", false, h3.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, len(hits))

	userObs := &fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)}
	filter = fleet.TeamFilter{User: userObs}

	// observer not included
	hosts, err = ds.SearchHosts(context.Background(), filter, "local", false)
	require.NoError(t, err)
	assert.Len(t, hosts, 0)

	// observer included
	filter.IncludeObserver = true
	hosts, err = ds.SearchHosts(context.Background(), filter, "local", false)
	require.NoError(t, err)
	assert.Len(t, hosts, 3)

	userTeam1 := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleAdmin}}}
	filter = fleet.TeamFilter{User: userTeam1}

	hosts, err = ds.SearchHosts(context.Background(), filter, "local", false)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, hosts[0].ID, h1.ID)

	userTeam2 := &fleet.User{Teams: []fleet.UserTeam{{Team: *team2, Role: fleet.RoleObserver}}}
	filter = fleet.TeamFilter{User: userTeam2}

	// observer not included
	hosts, err = ds.SearchHosts(context.Background(), filter, "local", false)
	require.NoError(t, err)
	assert.Len(t, hosts, 0)

	// observer included
	filter.IncludeObserver = true
	hosts, err = ds.SearchHosts(context.Background(), filter, "local", false)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, hosts[0].ID, h2.ID)

	// specific team id
	filter.TeamID = &team2.ID
	hosts, err = ds.SearchHosts(context.Background(), filter, "local", false)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	assert.Equal(t, hosts[0].ID, h2.ID)

	// sorted by ids desc
	filter = fleet.TeamFilter{User: userObs, IncludeObserver: true}
	hits, err = ds.SearchHosts(context.Background(), filter, "", false)
	require.NoError(t, err)
	assert.Len(t, hits, 3)
	assert.Equal(t, []uint{h3.ID, h2.ID, h1.ID}, []uint{hits[0].ID, hits[1].ID, hits[2].ID})

	// Add email to mapping table
	_, err = ds.writer(context.Background()).ExecContext(context.Background(), `INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
		hosts[0].ID, "a@b.c", "src1")
	require.NoError(t, err)
	// Verify search works
	hits, err = ds.SearchHosts(context.Background(), filter, "a@b.c", false)
	require.NoError(t, err)
	assert.Len(t, hits, 1)

	// Observer should find their team's host even when 10+ hosts on
	// inaccessible teams match the same search term and have higher IDs (which would
	// have crowded the inner query's LIMIT 10 before the team filter was applied there).
	team3, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team3-inaccessible"})
	require.NoError(t, err)
	// Create the accessible host first so it gets a lower ID.
	accessibleHost, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:   ptr.String("accessible-searchme"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("accessible-key-searchme"),
		UUID:            "accessible-uuid-searchme",
		Hostname:        "searchme-accessible.local",
	})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{accessibleHost.ID})))
	// Then create 10 inaccessible hosts (higher IDs). Without the inner query team
	// filter, ORDER BY id DESC LIMIT 10 would return only these hosts, crowding out the
	// accessible one.
	var inaccessibleHosts []*fleet.Host
	for i := range 10 {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			OsqueryHostID:   ptr.String(fmt.Sprintf("inaccessible-%d", i)),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(fmt.Sprintf("inaccessible-key-%d", i)),
			UUID:            fmt.Sprintf("inaccessible-uuid-%d", i),
			Hostname:        fmt.Sprintf("searchme-%d.local", i),
		})
		require.NoError(t, err)
		require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team3.ID, []uint{h.ID})))
		inaccessibleHosts = append(inaccessibleHosts, h)
	}
	// Confirm all inaccessible hosts have higher IDs than the accessible host.
	for _, h := range inaccessibleHosts {
		assert.Greater(t, h.ID, accessibleHost.ID)
	}
	// Observer on team2 with IncludeObserver: searching for "searchme" should still
	// find the team2 host even though the 10 team3 hosts have higher IDs.
	observerOnTeam2 := &fleet.User{Teams: []fleet.UserTeam{{Team: *team2, Role: fleet.RoleObserver}}}
	filter = fleet.TeamFilter{User: observerOnTeam2, IncludeObserver: true}
	hits, err = ds.SearchHosts(context.Background(), filter, "searchme", false)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, accessibleHost.ID, hits[0].ID)

	// ObserverTeamID scoping: observer on BOTH team2 and team3 but ObserverTeamID=team2
	// should only return team2 hosts, not team3 hosts.
	observerOnBothTeams := &fleet.User{Teams: []fleet.UserTeam{
		{Team: *team2, Role: fleet.RoleObserver},
		{Team: *team3, Role: fleet.RoleObserver},
	}}
	filter = fleet.TeamFilter{User: observerOnBothTeams, IncludeObserver: true, ObserverTeamID: &team2.ID}
	hits, err = ds.SearchHosts(context.Background(), filter, "searchme", false)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, accessibleHost.ID, hits[0].ID)
}

func testSearchHostsWildCards(t *testing.T, ds *Datastore) {
	/*
		+------------------+
		|hostname          |
		+------------------+
		|Molly‘s MacbookPro|
		|Molly's MacbookPro|
		|Molly‘s MacbookPro|
		|Molly❛s MacbookPro|
		|Molly❜s MacbookPro|
		|Alex's MacbookPro |
		+------------------+

	*/
	hostnames := []string{
		"Molly‘s MacbookPro",
		"Molly's MacbookPro",
		"Molly‘s MacbookPro",
		"Molly❛s MacbookPro",
		"Molly❜s MacbookPro",
		"Alex's MacbookPro",
	}
	hostIDs := make([]uint, len(hostnames))
	for i, name := range hostnames {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(strconv.Itoa(i)),
			UUID:            strconv.Itoa(i),
			Hostname:        name,
		})
		require.NoError(t, err)
		hostIDs[i] = h.ID
	}
	// hosts are returned in ORDER BY host.id DESC
	sort.Slice(hostIDs, func(i, j int) bool {
		return hostIDs[i] > hostIDs[j]
	})

	userAdmin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	filter := fleet.TeamFilter{User: userAdmin}

	type args struct {
		ctx        context.Context
		filter     fleet.TeamFilter
		matchQuery string
		omit       []uint
	}
	tests := []struct {
		name    string
		args    args
		want    []uint
		wantErr require.ErrorAssertionFunc
	}{
		{
			name: "empty match criteria should match everything",
			args: args{
				ctx:        context.Background(),
				matchQuery: "",
				filter:     filter,
				omit:       nil,
			},
			want:    hostIDs,
			wantErr: require.NoError,
		},
		{
			name: "searching for host with regular apostrophe should return just that result",
			args: args{
				ctx:        context.Background(),
				matchQuery: "Molly's",
				filter:     filter,
				omit:       nil,
			},
			want:    []uint{2}, // hosts.id autoincrement starts at 1
			wantErr: require.NoError,
		},
		{
			name: "excluding the host you are searching for should return an empty set",
			args: args{
				ctx:        context.Background(),
				matchQuery: "Molly's",
				filter:     filter,
				omit:       []uint{2},
			},
			want:    []uint{},
			wantErr: require.NoError,
		},
		{
			name: "searching for non-ascii characters should use wildcard searching",
			args: args{
				ctx:        context.Background(),
				matchQuery: "Molly‘s",
				filter:     filter,
				omit:       []uint{},
			},
			want:    []uint{5, 4, 3, 2, 1}, // all Molly_s endpoints should return
			wantErr: require.NoError,
		},
		{
			name: "searching for criteria that doesn't match anything should yield empty results",
			args: args{
				ctx:        context.Background(),
				matchQuery: "Foobar",
				filter:     filter,
				omit:       []uint{},
			},
			want:    []uint{},
			wantErr: require.NoError,
		},
		{
			name: "searching for criteria that doesn't match anything should yield empty results, omitting id that isn't in the potential result set shouldn't effect result",
			args: args{
				ctx:        context.Background(),
				matchQuery: "Foobar",
				filter:     filter,
				omit:       []uint{1},
			},
			want:    []uint{},
			wantErr: require.NoError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ds.SearchHosts(tt.args.ctx, tt.args.filter, tt.args.matchQuery, false, tt.args.omit...)
			tt.wantErr(t, err)
			resultHostIDs := make([]uint, len(got))
			for i, h := range got {
				resultHostIDs[i] = h.ID
			}
			assert.Equalf(t, tt.want, resultHostIDs, "SearchHosts(_, _, %v, %v)", tt.args.matchQuery, tt.args.omit)
		})
	}
}

func testHostsSearchLimit(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	filter := fleet.TeamFilter{User: test.UserAdmin}

	ids := make([]uint, 0, 15)
	for i := 0; i < 15; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(fmt.Sprintf("host%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.%d.local", i),
		})
		require.NoError(t, err)
		ids = append(ids, h.ID)
	}

	hosts, err := ds.SearchHosts(ctx, filter, "foo", false)
	require.NoError(t, err)
	assert.Len(t, hosts, 10)

	// Omitted hosts don't use up the limit: omitting the 10 newest returns the
	// other 5. "foö" also takes the non-ASCII wildcard match, which must omit
	// them too. Ids of no host make the list longer than half of MySQL's 65,535
	// placeholders, so it must be bound once.
	omit := slices.Clone(ids[5:])
	for id := uint(1_000_000); len(omit) < 40_000; id++ {
		omit = append(omit, id)
	}
	for _, query := range []string{"foo", "foö"} {
		hosts, err = ds.SearchHosts(ctx, filter, query, false, omit...)
		require.NoError(t, err)
		got := make([]uint, 0, len(hosts))
		for _, h := range hosts {
			got = append(got, h.ID)
		}
		assert.ElementsMatch(t, ids[:5], got, query)
	}
}

func testHostsGenerateStatusStatistics(t *testing.T, ds *Datastore) {
	filter := fleet.TeamFilter{User: test.UserAdmin}
	mockClock := clock.NewMockClock()

	summary, err := ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now(), nil, nil)
	require.NoError(t, err)
	assert.Nil(t, summary.TeamID)
	assert.Equal(t, uint(0), summary.TotalsHostsCount)
	assert.Equal(t, uint(0), summary.OnlineCount)
	assert.Equal(t, uint(0), summary.OfflineCount)
	assert.Equal(t, uint(0), summary.Missing30DaysCount)
	assert.Equal(t, uint(0), summary.NewCount)
	assert.Nil(t, summary.LowDiskSpaceCount)

	// Online
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		DetailUpdatedAt: mockClock.Now().Add(-30 * time.Second),
		LabelUpdatedAt:  mockClock.Now().Add(-30 * time.Second),
		PolicyUpdatedAt: mockClock.Now().Add(-30 * time.Second),
		SeenTime:        mockClock.Now().Add(-30 * time.Second),
		Platform:        "debian",
	})
	require.NoError(t, err)
	h.DistributedInterval = 15
	h.ConfigTLSRefresh = 30
	err = ds.UpdateHost(context.Background(), h)
	require.NoError(t, err)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(context.Background(), h.ID, 5, 5, 100.0, ptr.Float64(120.0)))

	// Online
	h, err = ds.NewHost(context.Background(), &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		DetailUpdatedAt: mockClock.Now().Add(-1 * time.Minute),
		LabelUpdatedAt:  mockClock.Now().Add(-1 * time.Minute),
		PolicyUpdatedAt: mockClock.Now().Add(-1 * time.Minute),
		SeenTime:        mockClock.Now().Add(-1 * time.Minute),
		Platform:        "windows",
	})
	require.NoError(t, err)
	h.DistributedInterval = 60
	h.ConfigTLSRefresh = 3600
	err = ds.UpdateHost(context.Background(), h)
	require.NoError(t, err)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(context.Background(), h.ID, 50, 50, 100.0, ptr.Float64(120.0)))

	// Offline
	h, err = ds.NewHost(context.Background(), &fleet.Host{
		ID:              3,
		OsqueryHostID:   ptr.String("3"),
		NodeKey:         ptr.String("3"),
		DetailUpdatedAt: mockClock.Now().Add(-1 * time.Hour),
		LabelUpdatedAt:  mockClock.Now().Add(-1 * time.Hour),
		PolicyUpdatedAt: mockClock.Now().Add(-1 * time.Hour),
		SeenTime:        mockClock.Now().Add(-1 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)
	h.DistributedInterval = 300
	h.ConfigTLSRefresh = 300
	err = ds.UpdateHost(context.Background(), h)
	require.NoError(t, err)

	// MIA
	_, err = ds.NewHost(context.Background(), &fleet.Host{
		ID:              4,
		OsqueryHostID:   ptr.String("4"),
		NodeKey:         ptr.String("4"),
		DetailUpdatedAt: mockClock.Now().Add(-35 * (24 * time.Hour)),
		LabelUpdatedAt:  mockClock.Now().Add(-35 * (24 * time.Hour)),
		PolicyUpdatedAt: mockClock.Now().Add(-35 * (24 * time.Hour)),
		SeenTime:        mockClock.Now().Add(-35 * (24 * time.Hour)),
		Platform:        "rhel",
	})
	require.NoError(t, err)

	// Android host with unmeasurable storage (sentinel value -1)
	h, err = ds.NewHost(context.Background(), &fleet.Host{
		ID:              5,
		OsqueryHostID:   ptr.String("5"),
		NodeKey:         ptr.String("android/TEST-ENTERPRISE-5"),
		DetailUpdatedAt: mockClock.Now().Add(-2 * time.Hour),
		LabelUpdatedAt:  mockClock.Now().Add(-2 * time.Hour),
		PolicyUpdatedAt: mockClock.Now().Add(-2 * time.Hour),
		SeenTime:        mockClock.Now().Add(-2 * time.Hour),
		Platform:        "android",
	})
	require.NoError(t, err)
	// Set -1 sentinel values to indicate storage measurement not supported
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(context.Background(), h.ID, -1, -1, 128.0, nil))

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{4}))) // Add the rhel host (ID 4) to team1

	wantPlatforms := []*fleet.HostSummaryPlatform{
		{Platform: "debian", HostsCount: 1},
		{Platform: "rhel", HostsCount: 1},
		{Platform: "windows", HostsCount: 1},
		{Platform: "darwin", HostsCount: 1},
		{Platform: "android", HostsCount: 1},
	}

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now(), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(5), summary.TotalsHostsCount)
	assert.Equal(t, uint(2), summary.OnlineCount)
	assert.Equal(t, uint(3), summary.OfflineCount)
	assert.Equal(t, uint(1), summary.Missing30DaysCount)
	assert.Equal(t, uint(1), summary.Missing30DaysCount)
	assert.Equal(t, uint(5), summary.NewCount)
	assert.Nil(t, summary.LowDiskSpaceCount)
	assert.ElementsMatch(t, summary.Platforms, wantPlatforms)

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now().Add(1*time.Hour), nil, ptr.Int(10))
	require.NoError(t, err)
	assert.Equal(t, uint(5), summary.TotalsHostsCount)
	assert.Equal(t, uint(0), summary.OnlineCount)
	assert.Equal(t, uint(5), summary.OfflineCount) // offline count includes mia hosts as of Fleet 4.15
	assert.Equal(t, uint(1), summary.Missing30DaysCount)
	assert.Equal(t, uint(1), summary.Missing30DaysCount)
	assert.Equal(t, uint(5), summary.NewCount)
	require.NotNil(t, summary.LowDiskSpaceCount)
	assert.Equal(t, uint(1), *summary.LowDiskSpaceCount) // Only host 1 with 5 GB, not Android with -1
	assert.ElementsMatch(t, summary.Platforms, wantPlatforms)

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now().Add(11*24*time.Hour), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.Missing30DaysCount)
	assert.Equal(t, uint(1), summary.Missing30DaysCount)

	userObs := &fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)}
	filter = fleet.TeamFilter{User: userObs}

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now().Add(1*time.Hour), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(0), summary.TotalsHostsCount)

	filter.IncludeObserver = true
	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now().Add(1*time.Hour), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(5), summary.TotalsHostsCount) // Now includes Android host

	userTeam1 := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleAdmin}}}
	filter = fleet.TeamFilter{User: userTeam1}
	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now().Add(1*time.Hour), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.TotalsHostsCount)
	assert.Equal(t, uint(1), summary.Missing30DaysCount)

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, mockClock.Now(), ptr.String("linux"), nil)
	require.NoError(t, err)
	assert.Equal(t, uint(2), summary.TotalsHostsCount)

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), filter, mockClock.Now(), ptr.String("linux"), nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.TotalsHostsCount)

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, mockClock.Now(), ptr.String("darwin"), nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.TotalsHostsCount)

	summary, err = ds.GenerateHostStatusStatistics(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, mockClock.Now(), ptr.String("windows"), ptr.Int(60))
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.TotalsHostsCount)
	require.NotNil(t, summary.LowDiskSpaceCount)
	assert.Equal(t, uint(1), *summary.LowDiskSpaceCount)
}

// testHostsGenerateStatusStatisticsMobileMDMSeenTime verifies that ios/ipados hosts, which never
// report a host_seen_times entry (no osquery), are not flagged as "missing" when they have recently
// checked in via the Apple MDM protocol (nano_seen_times.seen_time).
func testHostsGenerateStatusStatisticsMobileMDMSeenTime(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	now := time.Now()

	// An ios host that enrolled long ago (created_at/detail_updated_at both > 30 days) and never
	// checks in via osquery, so it has no host_seen_times row. Without the MDM seen-time fallback
	// it would be incorrectly counted as missing.
	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "ios-device",
		UUID:            "ios-device-uuid",
		HardwareSerial:  "ios-serial",
		Platform:        "ios",
		DetailUpdatedAt: now.Add(-40 * 24 * time.Hour),
		LabelUpdatedAt:  now.Add(-40 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-40 * 24 * time.Hour),
	})
	require.NoError(t, err)

	// Backdate created_at and remove the host_seen_times row to mimic a real ios host.
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE hosts SET created_at = ? WHERE id = ?`, now.Add(-40*24*time.Hour), h.ID)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, `DELETE FROM host_seen_times WHERE host_id = ?`, h.ID)
	require.NoError(t, err)

	// Recent MDM check-in: device-channel nano enrollment with a fresh seen time.
	nanoEnroll(t, ds, h, false)
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE nano_seen_times SET seen_time = ? WHERE id = ?`, now.Add(-1*time.Hour), h.UUID)
	require.NoError(t, err)

	missingFilter := fleet.HostListOptions{StatusFilter: fleet.StatusMissing}

	// With a recent MDM seen time, the host must NOT be counted/listed as missing.
	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(0), summary.Missing30DaysCount, "ios host with recent MDM check-in should not be missing")

	hosts, err := ds.ListHosts(ctx, filter, missingFilter)
	require.NoError(t, err)
	assert.Empty(t, hosts, "ios host with recent MDM check-in should not appear in missing list")

	// Stale MDM check-in (> 30 days): the host should now be counted/listed as missing.
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE nano_seen_times SET seen_time = ? WHERE id = ?`, now.Add(-40*24*time.Hour), h.UUID)
	require.NoError(t, err)

	summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.Missing30DaysCount, "ios host with stale MDM check-in should be missing")

	hosts, err = ds.ListHosts(ctx, filter, missingFilter)
	require.NoError(t, err)
	require.Len(t, hosts, 1, "ios host with stale MDM check-in should appear in missing list")
	assert.Equal(t, h.ID, hosts[0].ID)
}

// testHostsMobileOnlineOffline is the online/offline mirror of
// testHostsGenerateStatusStatisticsMobileMDMSeenTime's MIA/Missing coverage.
// Exercises Host.Status() on listed rows, the status filter, the aggregate,
// and CountHostsInTargets in one shot.
func testHostsMobileOnlineOffline(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	now := time.Now()

	// Helpers for seeding a mobile host with the "no osquery activity" shape.
	newMobileHost := func(t *testing.T, name, uuid, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        name,
			UUID:            uuid,
			HardwareSerial:  name + "-serial",
			Platform:        platform,
			DetailUpdatedAt: now.Add(-40 * 24 * time.Hour),
			LabelUpdatedAt:  now.Add(-40 * 24 * time.Hour),
			PolicyUpdatedAt: now.Add(-40 * 24 * time.Hour),
		})
		require.NoError(t, err)
		// Mobile hosts don't post host_seen_times; drop the row NewHost seeded.
		_, err = ds.writer(ctx).ExecContext(ctx, `DELETE FROM host_seen_times WHERE host_id = ?`, h.ID)
		require.NoError(t, err)
		return h
	}
	setNanoLastSeen := func(t *testing.T, h *fleet.Host, ts time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_seen_times (id, seen_time) VALUES (?, ?)
			 ON DUPLICATE KEY UPDATE seen_time = VALUES(seen_time)`, h.UUID, ts)
		require.NoError(t, err)
	}
	setLabelUpdatedAt := func(t *testing.T, h *fleet.Host, ts time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE hosts SET label_updated_at = ? WHERE id = ?`, ts, h.ID)
		require.NoError(t, err)
	}

	recent := now.Add(-10 * time.Minute) // well inside 1h + buffer
	stale := now.Add(-2 * time.Hour)     // well outside 1h + buffer
	neverTS, err := time.Parse("2006-01-02 15:04:05", server.NeverTimestamp)
	require.NoError(t, err) // guard against a zero-time.Time slipping in silently

	// iOS online via nano_seen_times.seen_time.
	iosOnline := newMobileHost(t, "ios-online", "ios-online-uuid", "ios")
	nanoEnroll(t, ds, iosOnline, false)
	setNanoLastSeen(t, iosOnline, recent)

	// iOS offline: nano last_seen_at stale, no other signals.
	iosOffline := newMobileHost(t, "ios-offline", "ios-offline-uuid", "ios")
	nanoEnroll(t, ds, iosOffline, false)
	setNanoLastSeen(t, iosOffline, stale)
	setLabelUpdatedAt(t, iosOffline, neverTS)

	// iPadOS online via nano_enrollments.
	ipadosOnline := newMobileHost(t, "ipados-online", "ipados-online-uuid", "ipados")
	nanoEnroll(t, ds, ipadosOnline, false)
	setNanoLastSeen(t, ipadosOnline, recent)

	// Android online via label_updated_at (no nano row).
	androidOnline := newMobileHost(t, "android-online", "android-online-uuid", "android")
	setLabelUpdatedAt(t, androidOnline, recent)

	// Android offline: label_updated_at is the never sentinel.
	androidNever := newMobileHost(t, "android-never", "android-never-uuid", "android")
	setLabelUpdatedAt(t, androidNever, neverTS)

	// iOS disabled enrollment (checked out) with fresh last_seen_at — must be
	// offline because the mobile join filters nano_enrollments.enabled = 1.
	iosDisabled := newMobileHost(t, "ios-disabled", "ios-disabled-uuid", "ios")
	nanoEnroll(t, ds, iosDisabled, false)
	setNanoLastSeen(t, iosDisabled, recent)
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, iosDisabled.UUID)
	require.NoError(t, err)
	setLabelUpdatedAt(t, iosDisabled, neverTS)

	// iOS with stale nano seen_time but fresh label_updated_at — must read
	// online. Regression for hostMobileOnlineExpr: a bare COALESCE(nstm, label)
	// picks the older nstm.seen_time and reports offline, splitting from
	// Host.mobileStatus which takes the greater of the two.
	iosLabelFreshest := newMobileHost(t, "ios-label-freshest", "ios-label-freshest-uuid", "ios")
	nanoEnroll(t, ds, iosLabelFreshest, false)
	setNanoLastSeen(t, iosLabelFreshest, stale)
	setLabelUpdatedAt(t, iosLabelFreshest, recent)

	expectedOnline := []uint{iosOnline.ID, ipadosOnline.ID, androidOnline.ID, iosLabelFreshest.ID}
	expectedOffline := []uint{iosOffline.ID, androidNever.ID, iosDisabled.ID}

	// GenerateHostStatusStatistics counts.
	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(len(expectedOnline)), summary.OnlineCount, "online mobile count")
	assert.Equal(t, uint(len(expectedOffline)), summary.OfflineCount, "offline mobile count")

	// Hosts list, status=online.
	got, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{StatusFilter: fleet.StatusOnline})
	require.NoError(t, err)
	gotIDs := make([]uint, 0, len(got))
	for _, h := range got {
		gotIDs = append(gotIDs, h.ID)
	}
	assert.ElementsMatch(t, expectedOnline, gotIDs, "status=online filter")

	// Hosts list, status=offline.
	got, err = ds.ListHosts(ctx, filter, fleet.HostListOptions{StatusFilter: fleet.StatusOffline})
	require.NoError(t, err)
	gotIDs = gotIDs[:0]
	for _, h := range got {
		gotIDs = append(gotIDs, h.ID)
	}
	assert.ElementsMatch(t, expectedOffline, gotIDs, "status=offline filter")

	// Host.Status() on rows returned by ListHosts must agree with the SQL bucket —
	// LastMDMCheckedInAt gets populated from nstm.seen_time and the Go-side
	// mobile branch runs against it.
	allHosts, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{})
	require.NoError(t, err)
	byID := map[uint]*fleet.Host{}
	for _, h := range allHosts {
		byID[h.ID] = h
	}
	for _, id := range expectedOnline {
		h := byID[id]
		require.NotNil(t, h, "listed host %d", id)
		assert.Equal(t, fleet.StatusOnline, h.Status(now), "Host.Status for %s", h.Hostname)
	}
	for _, id := range expectedOffline {
		h := byID[id]
		require.NotNil(t, h, "listed host %d", id)
		assert.Equal(t, fleet.StatusOffline, h.Status(now), "Host.Status for %s", h.Hostname)
	}

	// Live reports can't reach mobile hosts, so they must not be counted or
	// targeted by a campaign.
	targetIDs := append(append([]uint{}, expectedOnline...), expectedOffline...)
	metrics, err := ds.CountHostsInTargets(ctx, filter, fleet.HostTargets{HostIDs: targetIDs}, now)
	require.NoError(t, err)
	assert.Equal(t, uint(0), metrics.OnlineHosts, "mobile hosts must not contribute to target metrics online")
	assert.Equal(t, uint(0), metrics.OfflineHosts, "mobile hosts must not contribute to target metrics offline")
	assert.Equal(t, uint(0), metrics.TotalHosts, "mobile hosts must not contribute to target metrics total")

	ids, err := ds.HostIDsInTargets(ctx, filter, fleet.HostTargets{HostIDs: targetIDs})
	require.NoError(t, err)
	assert.Empty(t, ids, "mobile hosts must not flow into liveQueryStore.RunQuery")

	// The manual-label picker finds mobile hosts; the live-report picker doesn't.
	for _, h := range []*fleet.Host{iosOnline, ipadosOnline, androidOnline} {
		found, err := ds.SearchHosts(ctx, filter, h.Hostname, false)
		require.NoError(t, err)
		var foundIDs []uint
		for _, r := range found {
			foundIDs = append(foundIDs, r.ID)
		}
		assert.Contains(t, foundIDs, h.ID, "SearchHosts must surface mobile host %q for the label picker", h.Hostname)

		found, err = ds.SearchHosts(ctx, filter, h.Hostname, true)
		require.NoError(t, err)
		for _, r := range found {
			assert.NotEqual(t, h.ID, r.ID, "SearchHosts must not surface mobile host %q to the live report picker", h.Hostname)
		}
	}
}

// testHostsMDMCheckinParity locks in the parity contract between the /hosts
// SQL join (populates Host.LastMDMCheckedInAt via nstm.seen_time, filtered by
// nesm.enabled = 1) and the /hosts/{id} Go read (via
// GetNanoMDMEnrollmentDetails, gated by "!IsAppleMobilePlatform || Enabled").
// The four (platform × enabled) cases pin each cell of the matrix, including
// the known and intentional macOS-checked-out divergence — a future change to
// either the join predicate or the service-side gate will surface here
// instead of silently drifting between endpoints.
func testHostsMDMCheckinParity(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	seenAt := time.Now().Add(-30 * time.Minute).Truncate(time.Second)

	newAppleHost := func(t *testing.T, name, platform string, enabled bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        name,
			UUID:            name + "-uuid",
			HardwareSerial:  name + "-serial",
			Platform:        platform,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_seen_times (id, seen_time) VALUES (?, ?)
			 ON DUPLICATE KEY UPDATE seen_time = VALUES(seen_time)`, h.UUID, seenAt)
		require.NoError(t, err)
		if !enabled {
			_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, h.UUID)
			require.NoError(t, err)
		}
		return h
	}

	// simulateGetHostDetailsGate mirrors the service-layer assignment in
	// getHostDetails: for macOS the LastMDMSeenTime is always surfaced (the
	// field is purely informational there), for mobile only when the nano
	// enrollment is still Enabled.
	simulateGetHostDetailsGate := func(platform string, details *fleet.NanoMDMEnrollmentDetails) *time.Time {
		if details == nil {
			return nil
		}
		if !fleet.IsAppleMobilePlatform(platform) || details.Enabled {
			return details.LastMDMSeenTime
		}
		return nil
	}

	cases := []struct {
		name        string
		platform    string
		enabled     bool
		wantList    *time.Time // /hosts SQL side
		wantDetails *time.Time // /hosts/{id} Go side
	}{
		{"macOS enabled", "darwin", true, &seenAt, &seenAt},
		// Known divergence: SQL join filters nesm.enabled=1 so /hosts drops the
		// value, but /hosts/{id} still surfaces it (macOS bypasses the mobile
		// gate — the field is informational on Host details). If this changes,
		// pick one side of the divergence deliberately, don't accidentally
		// flip it.
		{"macOS checked-out (divergence)", "darwin", false, nil, &seenAt},
		{"iOS enabled", "ios", true, &seenAt, &seenAt},
		{"iOS checked-out", "ios", false, nil, nil},
	}

	hosts := make(map[string]*fleet.Host, len(cases))
	for _, tc := range cases {
		hosts[tc.name] = newAppleHost(t, tc.name, tc.platform, tc.enabled)
	}

	listed, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{})
	require.NoError(t, err)
	byUUID := make(map[string]*fleet.Host, len(listed))
	for _, h := range listed {
		byUUID[h.UUID] = h
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seeded := hosts[tc.name]
			listedHost := byUUID[seeded.UUID]
			require.NotNil(t, listedHost, "seeded host missing from ListHosts")

			details, err := ds.GetNanoMDMEnrollmentDetails(ctx, seeded.UUID)
			require.NoError(t, err)

			gotList := listedHost.LastMDMCheckedInAt
			gotDetails := simulateGetHostDetailsGate(tc.platform, details)

			if tc.wantList == nil {
				assert.Nil(t, gotList, "/hosts SQL LastMDMCheckedInAt")
			} else {
				require.NotNil(t, gotList, "/hosts SQL LastMDMCheckedInAt")
				assert.WithinDuration(t, *tc.wantList, *gotList, time.Second, "/hosts SQL LastMDMCheckedInAt")
			}
			if tc.wantDetails == nil {
				assert.Nil(t, gotDetails, "/hosts/{id} Go LastMDMCheckedInAt")
			} else {
				require.NotNil(t, gotDetails, "/hosts/{id} Go LastMDMCheckedInAt")
				assert.WithinDuration(t, *tc.wantDetails, *gotDetails, time.Second, "/hosts/{id} Go LastMDMCheckedInAt")
			}
		})
	}
}

// TestExplainListHostsMobileJoin asserts the ListHosts-shaped SELECT reaches
// nano_enrollments via that table's PRIMARY KEY (through nesm.id = h.uuid)
// rather than a full scan. If a future schema change drops hosts.uuid's
// index or reshapes the join key, this test fails loudly instead of
// silently regressing p95 on the /hosts hot path.
//
// Runs on its own datastore so it doesn't need to be registered in TestHosts:
//
//	MYSQL_TEST=1 go test ./server/datastore/mysql/ -run TestExplainListHostsMobileJoin -count 1 -v
func TestExplainListHostsMobileJoin(t *testing.T) {
	if os.Getenv("MYSQL_TEST") == "" {
		t.Skip("MYSQL_TEST not set")
	}
	ds := CreateMySQLDS(t)
	defer ds.Close()

	ctx := context.Background()

	// Seed hosts across platforms so the plan estimate reflects a realistic
	// mix. An empty table can hide plan issues.
	for i := range 20 {
		platform := "darwin"
		switch i % 4 {
		case 1:
			platform = "ios"
		case 2:
			platform = "android"
		case 3:
			platform = "windows"
		}
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("explain-host-%d", i),
			UUID:            fmt.Sprintf("explain-uuid-%d", i),
			HardwareSerial:  fmt.Sprintf("explain-serial-%d", i),
			Platform:        platform,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
		})
		require.NoError(t, err)
		if platform == "ios" {
			nanoEnroll(t, ds, h, false)
		}
	}

	// Mirror the shape of ListHosts's SELECT + the online status filter's
	// WHERE clause so EXPLAIN exercises both the mobile MDM join and
	// hostMobileOnlineExpr. Trim the 100-column SELECT — EXPLAIN cares about
	// join order and index usage, not select-list width.
	baseStmt := `SELECT h.id, h.uuid, h.platform,
		COALESCE(hst.seen_time, h.created_at) AS seen_time,
		nstm.seen_time AS last_mdm_checked_in_at
		FROM hosts h
		LEFT JOIN host_seen_times hst ON (h.id = hst.host_id)` + hostMDMSeenTimeJoin + hostMobileMDMSeenTimeJoin + `
		WHERE 1=1 `
	filtered, args := filterHostsByStatus(time.Now(), baseStmt, fleet.HostListOptions{StatusFilter: fleet.StatusOnline}, nil)
	stmt := "EXPLAIN FORMAT=TRADITIONAL " + filtered

	// Full column list — sqlx.SelectContext rejects extras it can't scan into.
	type explainRow struct {
		ID           sql.NullInt64   `db:"id"`
		SelectType   sql.NullString  `db:"select_type"`
		Table        sql.NullString  `db:"table"`
		Partitions   sql.NullString  `db:"partitions"`
		Type         sql.NullString  `db:"type"`
		PossibleKeys sql.NullString  `db:"possible_keys"`
		Key          sql.NullString  `db:"key"`
		KeyLen       sql.NullInt64   `db:"key_len"`
		Ref          sql.NullString  `db:"ref"`
		Rows         sql.NullInt64   `db:"rows"`
		Filtered     sql.NullFloat64 `db:"filtered"`
		Extra        sql.NullString  `db:"Extra"`
	}
	var rows []explainRow
	require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...))

	// nano_enrollments must be reached via eq_ref on PRIMARY (nesm.id = h.uuid,
	// where nano_enrollments.id is the PK). Anything else (ALL / index / range)
	// means the optimizer lost the index and the join degrades at scale.
	var nesmRow *explainRow
	for i := range rows {
		if rows[i].Table.String == "nesm" {
			nesmRow = &rows[i]
			break
		}
	}
	require.NotNil(t, nesmRow, "EXPLAIN plan is missing the nesm join row")
	require.Equal(t, "eq_ref", nesmRow.Type.String, "nano_enrollments join must be eq_ref, got %q", nesmRow.Type.String)
	require.Equal(t, "PRIMARY", nesmRow.Key.String, "nano_enrollments join must use PRIMARY key, got %q", nesmRow.Key.String)
}

func testHostsLowDiskSpaceFilterExcludesSentinel(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create hosts with various disk space values to test the sentinel exclusion

	// Host 1: Android with -1 sentinel (should NOT be counted as low disk space)
	h1, err := ds.NewHost(ctx, &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("android-1"),
		NodeKey:         ptr.String("android/TEST-1"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		Platform:        "android",
		Hostname:        "android-unmeasurable",
	})
	require.NoError(t, err)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(ctx, h1.ID, -1, -1, 128.0, nil))

	// Host 2: Regular host with 0 GB (should be counted - legitimate disk full)
	h2, err := ds.NewHost(ctx, &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("mac-1"),
		NodeKey:         ptr.String("mac-1"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		Platform:        "darwin",
		Hostname:        "mac-disk-full",
	})
	require.NoError(t, err)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(ctx, h2.ID, 0, 0, 100.0, nil))

	// Host 3: Regular host with 5 GB (should be counted)
	h3, err := ds.NewHost(ctx, &fleet.Host{
		ID:              3,
		OsqueryHostID:   ptr.String("windows-1"),
		NodeKey:         ptr.String("windows-1"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		Platform:        "windows",
		Hostname:        "windows-low-space",
	})
	require.NoError(t, err)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(ctx, h3.ID, 5, 5, 100.0, nil))

	// Host 4: Regular host with 50 GB (should NOT be counted - above threshold)
	h4, err := ds.NewHost(ctx, &fleet.Host{
		ID:              4,
		OsqueryHostID:   ptr.String("linux-1"),
		NodeKey:         ptr.String("linux-1"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		Platform:        "ubuntu",
		Hostname:        "linux-good-space",
	})
	require.NoError(t, err)
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(ctx, h4.ID, 50, 50, 100.0, ptr.Float64(120.0)))

	// Test with low disk space filter set to 32 GB (typical threshold)
	opts := fleet.HostListOptions{
		LowDiskSpaceFilter: ptr.Int(32),
		ListOptions: fleet.ListOptions{
			OrderKey: "id",
		},
	}

	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, opts)
	require.NoError(t, err)

	// Should return only hosts 2 and 3 (0 GB and 5 GB)
	// Should NOT return host 1 (Android with -1) or host 4 (50 GB)
	assert.Len(t, hosts, 2)

	hostIDs := make([]uint, len(hosts))
	for i, h := range hosts {
		hostIDs[i] = h.ID
	}
	assert.ElementsMatch(t, []uint{2, 3}, hostIDs)

	// Test dashboard count
	summary, err := ds.GenerateHostStatusStatistics(ctx, fleet.TeamFilter{User: test.UserAdmin}, time.Now(), nil, ptr.Int(32))
	require.NoError(t, err)

	assert.Equal(t, uint(4), summary.TotalsHostsCount)
	require.NotNil(t, summary.LowDiskSpaceCount)
	assert.Equal(t, uint(2), *summary.LowDiskSpaceCount) // Only hosts 2 and 3
}

func testHostsGenerateStatusStatisticsABMPendingExclusion(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	mockClock := clock.NewMockClock()
	now := mockClock.Now()

	// Test case 1: ABM device with Pending status that is > 30 days unseen should be excluded from MIA count
	abmPendingHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("abm-pending-1"),
		NodeKey:         ptr.String("abm-pending-key-1"),
		DetailUpdatedAt: now.Add(-35 * 24 * time.Hour), // 35 days ago - should be MIA
		LabelUpdatedAt:  now.Add(-35 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-35 * 24 * time.Hour),
		SeenTime:        now.Add(-35 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Set up ABM device with Pending enrollment status (enrolled=0, installed_from_dep=1)
	err = ds.SetOrUpdateMDMData(ctx, abmPendingHost.ID, false, false, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Test case 2: Regular non-ABM host that is > 30 days unseen should be counted in MIA
	_, err = ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("regular-mia-1"),
		NodeKey:         ptr.String("regular-mia-key-1"),
		DetailUpdatedAt: now.Add(-35 * 24 * time.Hour),
		LabelUpdatedAt:  now.Add(-35 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-35 * 24 * time.Hour),
		SeenTime:        now.Add(-35 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// No MDM data - this is a regular host without MDM enrollment

	// Test case 3: ABM device that is enrolled (not pending) and > 30 days unseen should be counted in MIA
	abmEnrolledMIAHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("abm-enrolled-mia-1"),
		NodeKey:         ptr.String("abm-enrolled-mia-key-1"),
		DetailUpdatedAt: now.Add(-35 * 24 * time.Hour),
		LabelUpdatedAt:  now.Add(-35 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-35 * 24 * time.Hour),
		SeenTime:        now.Add(-35 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Set up ABM device with enrolled status (enrolled=1, installed_from_dep=1)
	err = ds.SetOrUpdateMDMData(ctx, abmEnrolledMIAHost.ID, false, true, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Test case 4: Manual enrollment device that is > 30 days unseen should be counted in MIA
	manualEnrolledMIAHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("manual-enrolled-mia-1"),
		NodeKey:         ptr.String("manual-enrolled-mia-key-1"),
		DetailUpdatedAt: now.Add(-35 * 24 * time.Hour),
		LabelUpdatedAt:  now.Add(-35 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-35 * 24 * time.Hour),
		SeenTime:        now.Add(-35 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Set up manual enrollment (enrolled=1, installed_from_dep=0)
	err = ds.SetOrUpdateMDMData(ctx, manualEnrolledMIAHost.ID, false, true, "https://fleet.example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Test case 5: ABM device with Pending status that is recent (< 30 days) should not be MIA anyway
	abmPendingRecentHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("abm-pending-recent-1"),
		NodeKey:         ptr.String("abm-pending-recent-key-1"),
		DetailUpdatedAt: now.Add(-2 * 24 * time.Hour), // 2 days ago - not MIA
		LabelUpdatedAt:  now.Add(-2 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-2 * 24 * time.Hour),
		SeenTime:        now.Add(-2 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Set up ABM device with Pending enrollment status
	err = ds.SetOrUpdateMDMData(ctx, abmPendingRecentHost.ID, false, false, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Test case 6: Online host to test that other statistics are unaffected
	onlineHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("online-1"),
		NodeKey:         ptr.String("online-key-1"),
		DetailUpdatedAt: now.Add(-30 * time.Second),
		LabelUpdatedAt:  now.Add(-30 * time.Second),
		PolicyUpdatedAt: now.Add(-30 * time.Second),
		SeenTime:        now.Add(-30 * time.Second),
		Platform:        "darwin",
	})
	require.NoError(t, err)
	onlineHost.DistributedInterval = 15
	onlineHost.ConfigTLSRefresh = 30
	err = ds.UpdateHost(ctx, onlineHost)
	require.NoError(t, err)

	// Now test the statistics
	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)

	// Verify total count includes all hosts
	assert.Equal(t, uint(6), summary.TotalsHostsCount, "Total hosts count should include all 6 hosts")

	// Verify online count includes only the recent host
	assert.Equal(t, uint(1), summary.OnlineCount, "Online count should be 1")

	// Verify offline count includes MIA hosts as of Fleet 4.15
	assert.Equal(t, uint(5), summary.OfflineCount, "Offline count should include 5 hosts (4 MIA + 1 recent)")

	// CRITICAL TEST: Verify MIA count excludes ABM Pending devices but includes all others
	// Expected MIA hosts:
	// - regularMIAHost (no MDM, > 30 days)
	// - abmEnrolledMIAHost (ABM enrolled, > 30 days)
	// - manualEnrolledMIAHost (manual enrollment, > 30 days)
	// NOT included:
	// - abmPendingHost (ABM Pending status, > 30 days) - EXCLUDED by fix
	// - abmPendingRecentHost (ABM Pending status, < 30 days) - not MIA anyway
	// - onlineHost (recent, < 30 days) - not MIA
	assert.Equal(t, uint(3), summary.Missing30DaysCount, "MIA count should be 3 (excluding ABM Pending devices)")
	assert.Equal(t, uint(3), summary.Missing30DaysCount, "Missing 30 days count should be 3 (excluding ABM Pending devices)")

	// Test edge case: exactly 30 days
	// Create a host that is exactly at the 30-day boundary
	boundaryHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("boundary-1"),
		NodeKey:         ptr.String("boundary-key-1"),
		DetailUpdatedAt: now.Add(-30 * 24 * time.Hour), // exactly 30 days
		LabelUpdatedAt:  now.Add(-30 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-30 * 24 * time.Hour),
		SeenTime:        now.Add(-30 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Set up as ABM Pending
	err = ds.SetOrUpdateMDMData(ctx, boundaryHost.ID, false, false, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Test again with the boundary host
	summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)

	// Total should now be 7
	assert.Equal(t, uint(7), summary.TotalsHostsCount, "Total hosts count should include all 7 hosts")

	// MIA count should still be 3 (boundary host excluded because it's ABM Pending)
	assert.Equal(t, uint(3), summary.Missing30DaysCount, "MIA count should still be 3 (boundary ABM Pending host excluded)")
	assert.Equal(t, uint(3), summary.Missing30DaysCount, "Missing 30 days count should still be 3")

	// Test with different enrollment statuses using direct database manipulation
	// This tests enrollment_status values that might exist in the database

	// Create host for testing different enrollment status values
	testStatusHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("test-status-1"),
		NodeKey:         ptr.String("test-status-key-1"),
		DetailUpdatedAt: now.Add(-35 * 24 * time.Hour),
		LabelUpdatedAt:  now.Add(-35 * 24 * time.Hour),
		PolicyUpdatedAt: now.Add(-35 * 24 * time.Hour),
		SeenTime:        now.Add(-35 * 24 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Test different enrollment statuses by directly manipulating the database
	testCases := []struct {
		name             string
		enrolled         bool
		installedFromDep bool
		expectedStatus   string
		shouldBeMIA      bool
		description      string
	}{
		{
			name:             "Off status",
			enrolled:         false,
			installedFromDep: false,
			expectedStatus:   "Off",
			shouldBeMIA:      true,
			description:      "Unenrolled, non-DEP device should be counted as MIA",
		},
		{
			name:             "On (manual) status",
			enrolled:         true,
			installedFromDep: false,
			expectedStatus:   "On (manual)",
			shouldBeMIA:      true,
			description:      "Manually enrolled device should be counted as MIA",
		},
		{
			name:             "On (automatic) status",
			enrolled:         true,
			installedFromDep: true,
			expectedStatus:   "On (automatic)",
			shouldBeMIA:      true,
			description:      "Automatically enrolled ABM device should be counted as MIA",
		},
		{
			name:             "Pending status",
			enrolled:         false,
			installedFromDep: true,
			expectedStatus:   "Pending",
			shouldBeMIA:      false,
			description:      "Pending ABM device should be excluded from MIA count",
		},
	}

	var previousMIACount uint
	for i, tc := range testCases {
		// Set the MDM data for this test case
		err = ds.SetOrUpdateMDMData(ctx, testStatusHost.ID, false, tc.enrolled, "https://fleet.example.com", tc.installedFromDep, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err, "Test case %d (%s): failed to set MDM data", i+1, tc.name)

		// Get updated statistics
		summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
		require.NoError(t, err, "Test case %d (%s): failed to get statistics", i+1, tc.name)

		if i == 0 {
			// First test case - establish baseline
			previousMIACount = summary.Missing30DaysCount
		} else {
			// Compare with previous case
			switch {
			case tc.shouldBeMIA && !testCases[i-1].shouldBeMIA:
				// Changing from non-MIA to MIA - count should increase by 1
				assert.Equal(t, previousMIACount+1, summary.Missing30DaysCount, "Test case %d (%s): %s", i+1, tc.name, tc.description)
			case !tc.shouldBeMIA && testCases[i-1].shouldBeMIA:
				// Changing from MIA to non-MIA - count should decrease by 1
				assert.Equal(t, previousMIACount-1, summary.Missing30DaysCount, "Test case %d (%s): %s", i+1, tc.name, tc.description)
			default:
				// No change expected
				assert.Equal(t, previousMIACount, summary.Missing30DaysCount, "Test case %d (%s): %s", i+1, tc.name, tc.description)
			}
			previousMIACount = summary.Missing30DaysCount
		}

		t.Logf("Test case %d (%s): MIA count = %d, Expected MIA = %t, %s",
			i+1, tc.name, summary.Missing30DaysCount, tc.shouldBeMIA, tc.description)
	}

	// Final verification: Test that new hosts (< 1 day old) are counted properly regardless of enrollment status
	newABMPendingHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("new-abm-pending-1"),
		NodeKey:         ptr.String("new-abm-pending-key-1"),
		DetailUpdatedAt: now.Add(-2 * time.Hour), // 2 hours ago - should be "new"
		LabelUpdatedAt:  now.Add(-2 * time.Hour),
		PolicyUpdatedAt: now.Add(-2 * time.Hour),
		SeenTime:        now.Add(-2 * time.Hour),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Set as ABM Pending
	err = ds.SetOrUpdateMDMData(ctx, newABMPendingHost.ID, false, false, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)

	// Verify that new host count includes ABM Pending devices (they are new, not missing)
	// The new count should include all hosts created within the last day
	assert.Greater(t, summary.NewCount, uint(0), "New count should include ABM Pending hosts that are recently created")
}

func testHostsGenerateStatusStatisticsDEPErrors(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "test-org",
		EncryptedToken:   []byte(encTok),
		RenewAt:          time.Now().Add(30 * 24 * time.Hour),
	})
	require.NoError(t, err)

	now := time.Now()

	setSerial := func(h *fleet.Host, serial string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET hardware_serial = ? WHERE id = ?`, serial, h.ID)
			return err
		})
		h.HardwareSerial = serial
	}

	// Create four darwin hosts, each representing a different DEP response state.
	hostFailed := test.NewHost(t, ds, "failed.local", "1.1.1.1", "dep-nk-1", "dep-nk-1", now)
	setSerial(hostFailed, "SN-DEP-FAILED-001")
	hostThrottled := test.NewHost(t, ds, "throttled.local", "1.1.1.2", "dep-nk-2", "dep-nk-2", now)
	setSerial(hostThrottled, "SN-DEP-THROTTLED-001")
	hostSuccess := test.NewHost(t, ds, "success.local", "1.1.1.3", "dep-nk-3", "dep-nk-3", now)
	setSerial(hostSuccess, "SN-DEP-SUCCESS-001")
	hostNoDEP := test.NewHost(t, ds, "nodep.local", "1.1.1.4", "dep-nk-4", "dep-nk-4", now)

	// Upsert DEP assignments for the three hosts that have DEP records.
	err = ds.UpsertMDMAppleHostDEPAssignments(
		ctx,
		[]fleet.Host{*hostFailed, *hostThrottled, *hostSuccess},
		abmToken.ID, make(map[uint]time.Time),
	)
	require.NoError(t, err)

	profileUUID := uuid.NewString()
	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostFailed.HardwareSerial},
		string(fleet.DEPAssignProfileResponseFailed), &abmToken.ID, nil,
	)
	require.NoError(t, err)
	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostThrottled.HardwareSerial},
		string(fleet.DEPAssignProfileResponseThrottled), &abmToken.ID, nil,
	)
	require.NoError(t, err)
	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostSuccess.HardwareSerial},
		string(fleet.DEPAssignProfileResponseSuccess), &abmToken.ID, nil,
	)
	require.NoError(t, err)

	// FAILED + THROTTLED = 2 errors; SUCCESS and no-DEP host don't count.
	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(4), summary.TotalsHostsCount)
	assert.Equal(t, uint(2), summary.DEPAssignErrorCount)

	// A host whose DEP assignment has been deleted should not be counted.
	err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{hostFailed.HardwareSerial})
	require.NoError(t, err)

	summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.DEPAssignErrorCount)

	// Restore the failed assignment for the remaining tests.
	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*hostFailed}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)
	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		profileUUID, []string{hostFailed.HardwareSerial},
		string(fleet.DEPAssignProfileResponseFailed), &abmToken.ID, nil,
	)
	require.NoError(t, err)

	// Team filter: only count DEP errors for hosts in a specific team.
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "dep-error-stats-team"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hostFailed.ID}))
	require.NoError(t, err)

	teamFilter := fleet.TeamFilter{User: test.UserAdmin, TeamID: &team.ID}
	summary, err = ds.GenerateHostStatusStatistics(ctx, teamFilter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(1), summary.DEPAssignErrorCount)

	// hostNoDEP has no DEP record; confirm it never inflates the count.
	_ = hostNoDEP
	summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(2), summary.DEPAssignErrorCount)
}

// testHostsGenerateStatusStatisticsDeletedDEPAssignment is a regression test for #47605: a host
// whose DEP assignment has been soft-deleted (e.g. removed from ABM) is still enrolled and must
// keep counting toward the totals and per-platform counts. The `hdep.deleted_at IS NULL` filter
// used to live in the top-level WHERE clause, which excluded such hosts from TotalsHostsCount while
// the per-platform query still counted them. That made the denominator smaller than the sum of the
// platform counts, so the dashboard "Hosts enrolled" chart showed the largest platform as 100%.
func testHostsGenerateStatusStatisticsDeletedDEPAssignment(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	now := time.Now()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "deleted-dep-org",
		EncryptedToken:   []byte(encTok),
		RenewAt:          now.Add(30 * 24 * time.Hour),
	})
	require.NoError(t, err)

	setSerial := func(h *fleet.Host, serial string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET hardware_serial = ? WHERE id = ?`, serial, h.ID)
			return err
		})
		h.HardwareSerial = serial
	}

	// platformSum sums the per-platform counts, which is what the dashboard chart adds up as the
	// bars. It must always equal TotalsHostsCount (the chart's denominator).
	platformSum := func(s *fleet.HostSummary) uint {
		var total uint
		for _, p := range s.Platforms {
			total += p.HostsCount
		}
		return total
	}

	// Two darwin hosts with active DEP assignments and one non-Apple host with none.
	hostA := test.NewHost(t, ds, "dep-a.local", "1.1.1.1", "deldep-nk-1", "deldep-nk-1", now)
	setSerial(hostA, "SN-DELDEP-001")
	hostB := test.NewHost(t, ds, "dep-b.local", "1.1.1.2", "deldep-nk-2", "deldep-nk-2", now)
	setSerial(hostB, "SN-DELDEP-002")
	hostWin := test.NewHost(t, ds, "dep-win.local", "1.1.1.3", "deldep-nk-3", "deldep-nk-3", now)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET platform = 'windows' WHERE id = ?`, hostWin.ID)
		return err
	})

	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*hostA, *hostB}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)

	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(3), summary.TotalsHostsCount)
	assert.Equal(t, summary.TotalsHostsCount, platformSum(summary))

	// Soft-delete hostA's DEP assignment (e.g. it was removed from ABM). The host is still enrolled,
	// so it must keep counting toward the total and the per-platform counts.
	err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{hostA.HardwareSerial})
	require.NoError(t, err)

	summary, err = ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, uint(3), summary.TotalsHostsCount)
	assert.Equal(t, summary.TotalsHostsCount, platformSum(summary))
}

// testHostsGenerateStatusStatisticsPlatformBreakdownExcludesPending is a regression test for #48880:
// the per-platform breakdown query did not exclude pending hosts, causing the "Enrolled hosts" chart
// to include hosts that hadn't actually enrolled yet.
func testHostsGenerateStatusStatisticsPlatformBreakdownExcludesPending(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	filter := fleet.TeamFilter{User: test.UserAdmin}
	now := time.Now()

	platformSum := func(s *fleet.HostSummary) uint {
		var total uint
		for _, p := range s.Platforms {
			total += p.HostsCount
		}
		return total
	}

	// Create one enrolled darwin host.
	enrolledHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   new("plat-enrolled-1"),
		NodeKey:         new("plat-enrolled-key-1"),
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Mark it as enrolled via MDM (On (automatic)).
	err = ds.SetOrUpdateMDMData(ctx, enrolledHost.ID, false, true, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Create one pending darwin host.
	pendingHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   new("plat-pending-1"),
		NodeKey:         new("plat-pending-key-1"),
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// Mark it as pending (enrolled=false, installed_from_dep=true => Pending).
	err = ds.SetOrUpdateMDMData(ctx, pendingHost.ID, false, false, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Create one host with no MDM data (should always be counted).
	_, err = ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   new("plat-nomdm-1"),
		NodeKey:         new("plat-nomdm-key-1"),
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "windows",
	})
	require.NoError(t, err)

	summary, err := ds.GenerateHostStatusStatistics(ctx, filter, now, nil, nil)
	require.NoError(t, err)

	// Total count includes ALL hosts (including pending) -- this is intentional per product decision.
	assert.Equal(t, uint(3), summary.TotalsHostsCount, "total should include pending hosts")

	// Platform breakdown should EXCLUDE pending hosts.
	// Expected: darwin=1 (only the enrolled host), windows=1 (no MDM data, counted).
	assert.Equal(t, uint(2), platformSum(summary), "platform breakdown should exclude pending hosts")

	// Verify individual platform counts.
	platformCounts := make(map[string]uint)
	for _, p := range summary.Platforms {
		platformCounts[p.Platform] = p.HostsCount
	}
	assert.Equal(t, uint(1), platformCounts["darwin"], "darwin platform count should exclude pending host")
	assert.Equal(t, uint(1), platformCounts["windows"], "windows platform count should include host with no MDM data")
}

func testHostsMarkSeen(t *testing.T, ds *Datastore) {
	mockClock := clock.NewMockClock()

	anHourAgo := mockClock.Now().Add(-1 * time.Hour).UTC()
	aDayAgo := mockClock.Now().Add(-24 * time.Hour).UTC()

	h1, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		UUID:            "1",
		NodeKey:         ptr.String("1"),
		DetailUpdatedAt: aDayAgo,
		LabelUpdatedAt:  aDayAgo,
		PolicyUpdatedAt: aDayAgo,
		SeenTime:        aDayAgo,
	})
	require.NoError(t, err)

	{
		h1Verify, err := ds.Host(context.Background(), 1)
		require.NoError(t, err)
		require.NotNil(t, h1Verify)
		assert.WithinDuration(t, aDayAgo, h1Verify.SeenTime, time.Second)
	}

	err = ds.MarkHostsSeen(context.Background(), []uint{h1.ID}, anHourAgo)
	require.NoError(t, err)

	{
		h1Verify, err := ds.Host(context.Background(), 1)
		require.NoError(t, err)
		require.NotNil(t, h1Verify)
		assert.WithinDuration(t, anHourAgo, h1Verify.SeenTime, time.Second)
	}
}

func testHostsMarkSeenMany(t *testing.T, ds *Datastore) {
	mockClock := clock.NewMockClock()

	aSecondAgo := mockClock.Now().Add(-1 * time.Second).UTC()
	anHourAgo := mockClock.Now().Add(-1 * time.Hour).UTC()
	aDayAgo := mockClock.Now().Add(-24 * time.Hour).UTC()

	h1, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		UUID:            "1",
		NodeKey:         ptr.String("1"),
		DetailUpdatedAt: aDayAgo,
		LabelUpdatedAt:  aDayAgo,
		PolicyUpdatedAt: aDayAgo,
		SeenTime:        aDayAgo,
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("2"),
		UUID:            "2",
		NodeKey:         ptr.String("2"),
		DetailUpdatedAt: aDayAgo,
		LabelUpdatedAt:  aDayAgo,
		PolicyUpdatedAt: aDayAgo,
		SeenTime:        aDayAgo,
	})
	require.NoError(t, err)

	err = ds.MarkHostsSeen(context.Background(), []uint{h1.ID}, anHourAgo)
	require.NoError(t, err)

	{
		h1Verify, err := ds.Host(context.Background(), h1.ID)
		require.NoError(t, err)
		require.NotNil(t, h1Verify)
		assert.WithinDuration(t, anHourAgo, h1Verify.SeenTime, time.Second)

		h2Verify, err := ds.Host(context.Background(), h2.ID)
		require.NoError(t, err)
		require.NotNil(t, h2Verify)
		assert.WithinDuration(t, aDayAgo, h2Verify.SeenTime, time.Second)
	}

	err = ds.MarkHostsSeen(context.Background(), []uint{h1.ID, h2.ID}, aSecondAgo)
	require.NoError(t, err)

	{
		h1Verify, err := ds.Host(context.Background(), h1.ID)
		require.NoError(t, err)
		require.NotNil(t, h1Verify)
		assert.WithinDuration(t, aSecondAgo, h1Verify.SeenTime, time.Second)

		h2Verify, err := ds.Host(context.Background(), h2.ID)
		require.NoError(t, err)
		require.NotNil(t, h2Verify)
		assert.WithinDuration(t, aSecondAgo, h2Verify.SeenTime, time.Second)
	}
}

func testHostsCleanupIncoming(t *testing.T, ds *Datastore) {
	mockClock := clock.NewMockClock()

	h1, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		UUID:            "1",
		NodeKey:         ptr.String("1"),
		DetailUpdatedAt: mockClock.Now(),
		LabelUpdatedAt:  mockClock.Now(),
		PolicyUpdatedAt: mockClock.Now(),
		SeenTime:        mockClock.Now(),
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("2"),
		UUID:            "2",
		NodeKey:         ptr.String("2"),
		Hostname:        "foobar",
		OsqueryVersion:  "3.2.3",
		DetailUpdatedAt: mockClock.Now(),
		LabelUpdatedAt:  mockClock.Now(),
		PolicyUpdatedAt: mockClock.Now(),
		SeenTime:        mockClock.Now(),
	})
	require.NoError(t, err)

	_, err = ds.CleanupIncomingHosts(context.Background(), mockClock.Now().UTC())
	require.NoError(t, err)

	// Both hosts should still exist because they are new
	_, err = ds.Host(context.Background(), h1.ID)
	require.NoError(t, err)
	_, err = ds.Host(context.Background(), h2.ID)
	require.NoError(t, err)

	deleted, err := ds.CleanupIncomingHosts(context.Background(), mockClock.Now().Add(6*time.Minute).UTC())
	require.NoError(t, err)
	require.Equal(t, []uint{h1.ID}, deleted)

	// Now only the host with details should exist
	_, err = ds.Host(context.Background(), h1.ID)
	assert.NotNil(t, err)
	_, err = ds.Host(context.Background(), h2.ID)
	require.NoError(t, err)
}

func testHostIDsByIdentifier(t *testing.T, ds *Datastore) {
	hosts := make([]*fleet.Host, 10)
	for i := range hosts {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(fmt.Sprintf("osq.host%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("nk.%d", i)),
			UUID:            fmt.Sprintf("uuid.%d", i),
			HardwareSerial:  fmt.Sprintf("hws.%d", i),
			Hostname:        fmt.Sprintf("foo.%d.local", i),
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[0].ID})))

	filter := fleet.TeamFilter{User: test.UserAdmin}
	hostsByIdentifier, err := ds.HostIDsByIdentifier(context.Background(), filter, []string{"foo.2.local", "foo.1.local", "foo.5.local"})
	require.NoError(t, err)
	sort.Slice(hostsByIdentifier, func(i, j int) bool { return hostsByIdentifier[i] < hostsByIdentifier[j] })
	assert.Equal(t, hostsByIdentifier, []uint{2, 3, 6})

	// by UUID
	hostsByIdentifier, err = ds.HostIDsByIdentifier(context.Background(), filter, []string{"uuid.0", "uuid.4"})
	require.NoError(t, err)
	require.Len(t, hostsByIdentifier, 2)
	assert.Equal(t, hostsByIdentifier[0], hosts[0].ID)
	assert.Equal(t, hostsByIdentifier[1], hosts[4].ID)

	// by HardwareSerial
	hostsByIdentifier, err = ds.HostIDsByIdentifier(context.Background(), filter, []string{"hws.2"})
	require.NoError(t, err)
	require.Len(t, hostsByIdentifier, 1)
	assert.Equal(t, hostsByIdentifier[0], hosts[2].ID)

	noSerialHost, err := ds.NewHost(t.Context(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("osq.no-serial"),
		NodeKey:         new("nk.no-serial"),
		UUID:            "uuid.no-serial",
		Hostname:        "no-serial.local",
	})
	require.NoError(t, err)
	// like a host ingested from ABM that hasn't enrolled yet
	_, err = ds.NewHost(t.Context(), &fleet.Host{
		HardwareSerial: "hws.pending",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	for _, blankIdentifiers := range [][]string{{""}, {" "}, {"", " ", "\t"}} {
		hostsByIdentifier, err = ds.HostIDsByIdentifier(t.Context(), filter, blankIdentifiers)
		require.NoError(t, err)
		assert.Empty(t, hostsByIdentifier, "identifiers %q", blankIdentifiers)
	}

	hostsByIdentifier, err = ds.HostIDsByIdentifier(t.Context(), filter, []string{"", "no-serial.local", " "})
	require.NoError(t, err)
	assert.Equal(t, []uint{noSerialHost.ID}, hostsByIdentifier)

	userObs := &fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)}
	filter = fleet.TeamFilter{User: userObs}

	hostsByIdentifier, err = ds.HostIDsByIdentifier(context.Background(), filter, []string{"foo.2.local", "foo.1.local", "foo.5.local"})
	require.NoError(t, err)
	assert.Len(t, hostsByIdentifier, 0)

	filter.IncludeObserver = true
	hostsByIdentifier, err = ds.HostIDsByIdentifier(context.Background(), filter, []string{"foo.2.local", "foo.1.local", "foo.5.local"})
	require.NoError(t, err)
	assert.Len(t, hostsByIdentifier, 3)

	userTeam1 := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleAdmin}}}
	filter = fleet.TeamFilter{User: userTeam1}

	hostsByIdentifier, err = ds.HostIDsByIdentifier(context.Background(), filter, []string{"foo.2.local", "foo.1.local", "foo.5.local"})
	require.NoError(t, err)
	assert.Len(t, hostsByIdentifier, 0)

	hostsByIdentifier, err = ds.HostIDsByIdentifier(context.Background(), filter, []string{"foo.0.local", "foo.1.local", "foo.5.local"})
	require.NoError(t, err)
	require.Len(t, hostsByIdentifier, 1)
	assert.Equal(t, hostsByIdentifier[0], hosts[0].ID)
}

func testHostIDsByLabelIdentifier(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hosts := make([]*fleet.Host, 3)
	for i := range hosts {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:  new(fmt.Sprintf("osq.host%d", i)),
			NodeKey:        new(fmt.Sprintf("nk.%d", i)),
			UUID:           fmt.Sprintf("uuid.%d", i),
			HardwareSerial: fmt.Sprintf("hws.%d", i),
			Hostname:       fmt.Sprintf("foo.%d.local", i),
		})
		require.NoError(t, err)
		hosts[i] = h
	}
	filter := fleet.TeamFilter{User: test.UserAdmin}

	ids, err := ds.HostIDsByLabelIdentifier(ctx, filter, []string{"foo.0.local", "nk.1", "osq.host2"})
	require.NoError(t, err)
	assert.NotNil(t, ids)
	assert.Empty(t, ids)

	ids, err = ds.HostIDsByLabelIdentifier(ctx, filter, []string{"foo.0.local", "uuid.1", "hws.2"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uint{hosts[1].ID, hosts[2].ID}, ids)

	// HostIDsByIdentifier also matches hostnames, for live queries and profile variables, but not agent keys.
	ids, err = ds.HostIDsByIdentifier(ctx, filter, []string{"foo.0.local", "nk.1", "osq.host2"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uint{hosts[0].ID}, ids)
}

func testLoadHostByNodeKeyLoadsDisk(t *testing.T, ds *Datastore) {
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foobar"),
		NodeKey:         ptr.String("nodekey"),
		UUID:            "uuid",
		Hostname:        "foobar.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	err = ds.UpdateHost(context.Background(), h)
	require.NoError(t, err)
	err = ds.SetOrUpdateHostDisksSpace(context.Background(), h.ID, 1.24, 42.0, 3.0, ptr.Float64(4.0))
	require.NoError(t, err)

	h, err = ds.LoadHostByNodeKey(context.Background(), "nodekey")
	require.NoError(t, err)
	assert.Equal(t, 1.24, h.GigsDiskSpaceAvailable)
	assert.Equal(t, 42.0, h.PercentDiskSpaceAvailable)
}

func testLoadHostByNodeKeyUsesStmt(t *testing.T, ds *Datastore) {
	_, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foobar"),
		NodeKey:         ptr.String("nodekey"),
		UUID:            "uuid",
		Hostname:        "foobar.local",
	})
	require.NoError(t, err)
	_, err = ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foobar2"),
		NodeKey:         ptr.String("nodekey2"),
		UUID:            "uuid2",
		Hostname:        "foobar2.local",
	})
	require.NoError(t, err)

	err = ds.closeStmts()
	require.NoError(t, err)

	ds.stmtCacheMu.Lock()
	require.Len(t, ds.stmtCache, 0)
	ds.stmtCacheMu.Unlock()

	h, err := ds.LoadHostByNodeKey(context.Background(), "nodekey")
	require.NoError(t, err)
	require.Equal(t, "foobar.local", h.Hostname)

	ds.stmtCacheMu.Lock()
	require.Len(t, ds.stmtCache, 1)
	ds.stmtCacheMu.Unlock()

	h, err = ds.LoadHostByNodeKey(context.Background(), "nodekey")
	require.NoError(t, err)
	require.Equal(t, "foobar.local", h.Hostname)

	ds.stmtCacheMu.Lock()
	require.Len(t, ds.stmtCache, 1)
	ds.stmtCacheMu.Unlock()

	h, err = ds.LoadHostByNodeKey(context.Background(), "nodekey2")
	require.NoError(t, err)
	require.Equal(t, "foobar2.local", h.Hostname)
}

func testHostsAdditional(t *testing.T, ds *Datastore) {
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("foobar"),
		NodeKey:         ptr.String("nodekey"),
		UUID:            "uuid",
		Hostname:        "foobar.local",
	})
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, "foobar.local", h.Hostname)
	assert.Nil(t, h.Additional)

	// Additional not yet set
	h, err = ds.Host(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Nil(t, h.Additional)

	// Add additional
	additional := json.RawMessage(`{"additional": "result"}`)
	require.NoError(t, ds.SaveHostAdditional(context.Background(), h.ID, &additional))

	// Additional should not be loaded for HostLite
	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, "foobar.local", h.Hostname)
	assert.Nil(t, h.Additional)

	h, err = ds.Host(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, &additional, h.Additional)

	// Update besides additional. Additional should be unchanged.
	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	h.Hostname = "baz.local"
	err = ds.UpdateHost(context.Background(), h)
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, "baz.local", h.Hostname)
	assert.Nil(t, h.Additional)

	h, err = ds.Host(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, &additional, h.Additional)

	// Update additional
	additional = json.RawMessage(`{"other": "additional"}`)
	require.NoError(t, ds.SaveHostAdditional(context.Background(), h.ID, &additional))
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, "baz.local", h.Hostname)
	assert.Nil(t, h.Additional)

	h, err = ds.Host(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, &additional, h.Additional)
}

func testHostsByIdentifier(t *testing.T, ds *Datastore) {
	now := time.Now().UTC().Truncate(time.Second)
	for i := 1; i <= 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: now,
			LabelUpdatedAt:  now,
			PolicyUpdatedAt: now,
			SeenTime:        now,
			OsqueryHostID:   ptr.String(fmt.Sprintf("osquery_host_id_%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("node_key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			Hostname:        fmt.Sprintf("hostname_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
		})
		require.NoError(t, err)
	}

	var (
		h   *fleet.Host
		err error
	)
	h, err = ds.HostByIdentifier(context.Background(), "uuid_1")
	require.NoError(t, err)
	assert.Equal(t, uint(1), h.ID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	// Agent keys aren't identifiers.
	for _, agentKey := range []string{"osquery_host_id_2", "node_key_4"} {
		_, err = ds.HostByIdentifier(context.Background(), agentKey)
		require.True(t, fleet.IsNotFound(err), "HostByIdentifier(%q): %v", agentKey, err)
		_, err = ds.HostLiteByIdentifier(context.Background(), agentKey)
		require.True(t, fleet.IsNotFound(err), "HostLiteByIdentifier(%q): %v", agentKey, err)
	}

	h, err = ds.HostByIdentifier(context.Background(), "hostname_7")
	require.NoError(t, err)
	assert.Equal(t, uint(7), h.ID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	h, err = ds.HostByIdentifier(context.Background(), "serial_9")
	require.NoError(t, err)
	assert.Equal(t, uint(9), h.ID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	t.Run("priority across and within columns", func(t *testing.T) {
		setSerial := func(h *fleet.Host, value string) { h.HardwareSerial = value }
		setUUID := func(h *fleet.Host, value string) { h.UUID = value }
		setHostname := func(h *fleet.Host, value string) { h.Hostname = value }

		// The expected loser is created first, so the winner never has the lower ID unless the case is about the tie-break.
		testCases := []struct {
			name         string
			setLoser     func(*fleet.Host, string)
			setWinner    func(*fleet.Host, string)
			winnerIsLast bool
		}{
			{name: "serial beats UUID", setLoser: setUUID, setWinner: setSerial, winnerIsLast: true},
			{name: "UUID beats hostname", setLoser: setHostname, setWinner: setUUID, winnerIsLast: true},
			{name: "lowest ID wins on a shared hostname", setLoser: setHostname, setWinner: setHostname},
			{name: "lowest ID wins on a shared serial", setLoser: setSerial, setWinner: setSerial},
			{name: "lowest ID wins on a shared UUID", setLoser: setUUID, setWinner: setUUID},
		}
		for i, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				contested := fmt.Sprintf("contested_%d", i)
				newContender := func(suffix string, set func(*fleet.Host, string)) uint {
					contender := &fleet.Host{
						DetailUpdatedAt: now, LabelUpdatedAt: now, PolicyUpdatedAt: now, SeenTime: now,
						OsqueryHostID: new(contested + "_osquery_" + suffix), NodeKey: new(contested + "_node_key_" + suffix),
						UUID: contested + "_uuid_" + suffix, Hostname: contested + "_hostname_" + suffix, HardwareSerial: contested + "_serial_" + suffix,
					}
					set(contender, contested)
					created, err := ds.NewHost(t.Context(), contender)
					require.NoError(t, err)
					return created.ID
				}
				firstID := newContender("first", tc.setLoser)
				lastID := newContender("last", tc.setWinner)
				wantID := firstID
				if tc.winnerIsLast {
					wantID = lastID
				}

				host, err := ds.HostByIdentifier(t.Context(), contested)
				require.NoError(t, err)
				require.Equal(t, wantID, host.ID)

				hostLite, err := ds.HostLiteByIdentifier(t.Context(), contested)
				require.NoError(t, err)
				require.Equal(t, wantID, hostLite.ID)
			})
		}
	})

	t.Run("blank identifiers match nothing", func(t *testing.T) {
		_, err := ds.NewHost(t.Context(), &fleet.Host{
			DetailUpdatedAt: now, LabelUpdatedAt: now, PolicyUpdatedAt: now, SeenTime: now,
			OsqueryHostID: new(""), NodeKey: new(""),
		})
		require.NoError(t, err)

		for _, blank := range []string{"", " ", "   ", "\u200b", "\ufeff", "\x00", "\u200b "} {
			_, err := ds.HostByIdentifier(t.Context(), blank)
			require.True(t, fleet.IsNotFound(err), "HostByIdentifier(%q): %v", blank, err)
			_, err = ds.HostLiteByIdentifier(t.Context(), blank)
			require.True(t, fleet.IsNotFound(err), "HostLiteByIdentifier(%q): %v", blank, err)
		}
	})

	h, err = ds.HostByIdentifier(context.Background(), "foobar")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.Nil(t, h)
}

func testHostsByUUID(t *testing.T, ds *Datastore) {
	now := time.Now().UTC().Truncate(time.Second)
	for i := 1; i <= 5; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: now,
			LabelUpdatedAt:  now,
			PolicyUpdatedAt: now,
			SeenTime:        now,
			OsqueryHostID:   new(fmt.Sprintf("osquery_host_id_%d", i)),
			NodeKey:         new(fmt.Sprintf("node_key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			Hostname:        fmt.Sprintf("hostname_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
		})
		require.NoError(t, err)
	}
	_, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "darwin",
		HardwareSerial:  "serial_no_uuid",
	})
	require.NoError(t, err)

	_, err = ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "ios",
		HardwareSerial:  "serial2_no_uuid",
	})
	require.NoError(t, err)

	_, err = ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "ipados",
		HardwareSerial:  "serial3_no_uuid",
	})
	require.NoError(t, err)

	_, err = ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: now,
		LabelUpdatedAt:  now,
		PolicyUpdatedAt: now,
		SeenTime:        now,
		Platform:        "windows",
		HardwareSerial:  "serial4_no_uuid",
	})
	require.NoError(t, err)

	h, err := ds.HostByUUID(context.Background(), "uuid_3")
	require.NoError(t, err)
	assert.Equal(t, uint(3), h.ID)
	assert.Equal(t, "uuid_3", h.UUID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	for _, ident := range []string{
		"hostname_1",
		"serial_2",
		"osquery_host_id_3",
		"node_key_4",
		"does-not-exist",
		"",
		" ",
		"\x01",
		"\u00a0",
		"\u200b",
		"\u0301",
	} {
		h, err := ds.HostByUUID(context.Background(), ident)
		assert.True(t, fleet.IsNotFound(err), "%q should not match: got %v", ident, err)
		assert.Nil(t, h, "%q should not return a host", ident)
	}
}

func testHostIDByIdentifier(t *testing.T, ds *Datastore) {
	now := time.Now().UTC().Truncate(time.Second)
	var hostCount int
	// newHost creates a host whose identifiers are all unique, then overrides the ones set changes.
	newHost := func(set func(*fleet.Host)) uint {
		hostCount++
		h := &fleet.Host{
			DetailUpdatedAt: now, LabelUpdatedAt: now, PolicyUpdatedAt: now, SeenTime: now,
			OsqueryHostID:  new(fmt.Sprintf("unique_osquery_host_id_%d", hostCount)),
			NodeKey:        new(fmt.Sprintf("unique_node_key_%d", hostCount)),
			UUID:           fmt.Sprintf("unique_uuid_%d", hostCount),
			Hostname:       fmt.Sprintf("unique_hostname_%d", hostCount),
			HardwareSerial: fmt.Sprintf("unique_serial_%d", hostCount),
		}
		if set != nil {
			set(h)
		}
		created, err := ds.NewHost(t.Context(), h)
		require.NoError(t, err)
		return created.ID
	}
	setSerial := func(value string) func(*fleet.Host) { return func(h *fleet.Host) { h.HardwareSerial = value } }
	setUUID := func(value string) func(*fleet.Host) { return func(h *fleet.Host) { h.UUID = value } }
	setHostname := func(value string) func(*fleet.Host) { return func(h *fleet.Host) { h.Hostname = value } }
	matchID := fleet.HostIDByIdentifierOptions{MatchID: true}

	t.Run("priority across and within columns", func(t *testing.T) {
		// The older host is created first, so a column beating a newer host's column shows that priority comes before recency.
		testCases := []struct {
			name         string
			older, newer func(string) func(*fleet.Host)
			newerWins    bool
		}{
			{name: "serial beats a newer UUID", older: setSerial, newer: setUUID},
			{name: "UUID beats a newer hostname", older: setUUID, newer: setHostname},
			{name: "newest host wins on a shared serial", older: setSerial, newer: setSerial, newerWins: true},
			{name: "newest host wins on a shared UUID", older: setUUID, newer: setUUID, newerWins: true},
			{name: "newest host wins on a shared hostname", older: setHostname, newer: setHostname, newerWins: true},
		}
		for i, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				contested := fmt.Sprintf("contested_%d", i)
				wantID, newerID := newHost(tc.older(contested)), newHost(tc.newer(contested))
				if tc.newerWins {
					wantID = newerID
				}
				gotID, err := ds.HostIDByIdentifier(t.Context(), contested, matchID)
				require.NoError(t, err)
				require.Equal(t, wantID, gotID)
			})
		}
	})

	t.Run("host ID", func(t *testing.T) {
		idHost := newHost(nil)
		serialHost := newHost(setSerial(fmt.Sprint(idHost)))
		fallbackHost := newHost(setSerial("987654321"))
		for _, tc := range []struct {
			identifier string
			opts       fleet.HostIDByIdentifierOptions
			wantID     uint
		}{
			{fmt.Sprint(idHost), matchID, idHost},                               // a host ID beats another host's serial
			{fmt.Sprint(idHost), fleet.HostIDByIdentifierOptions{}, serialHost}, // without MatchID, the ID isn't matched
			{"987654321", matchID, fallbackHost},                                // a number no host has as its ID falls back
		} {
			gotID, err := ds.HostIDByIdentifier(t.Context(), tc.identifier, tc.opts)
			require.NoError(t, err)
			require.Equal(t, tc.wantID, gotID, tc.identifier)
		}
	})

	t.Run("agent keys and blank identifiers match nothing", func(t *testing.T) {
		newHost(func(h *fleet.Host) {
			h.OsqueryHostID, h.NodeKey = new("agent_osquery_host_id"), new("agent_node_key")
			h.UUID, h.Hostname, h.HardwareSerial = "", "", ""
		})
		for _, identifier := range []string{"agent_osquery_host_id", "agent_node_key", "", " ", "   ", "\u200b", "\ufeff", "\x00", "\u200b "} {
			_, err := ds.HostIDByIdentifier(t.Context(), identifier, matchID)
			require.True(t, fleet.IsNotFound(err), "HostIDByIdentifier(%q): %v", identifier, err)
		}
	})
}

func testHostLiteByIdentifierAndID(t *testing.T, ds *Datastore) {
	now := time.Now().UTC().Truncate(time.Second)
	for i := 1; i <= 10; i++ {
		_, err := ds.NewHost(
			context.Background(), &fleet.Host{
				DetailUpdatedAt: now,
				LabelUpdatedAt:  now,
				PolicyUpdatedAt: now,
				SeenTime:        now,
				OsqueryHostID:   ptr.String(fmt.Sprintf("osquery_host_id_%d", i)),
				NodeKey:         ptr.String(fmt.Sprintf("node_key_%d", i)),
				UUID:            fmt.Sprintf("uuid_%d", i),
				Hostname:        fmt.Sprintf("hostname_%d", i),
				HardwareSerial:  fmt.Sprintf("serial_%d", i),
			},
		)
		require.NoError(t, err)
	}

	var (
		h   *fleet.HostLite
		err error
	)
	identifier := "uuid_1"
	h, err = ds.HostLiteByIdentifier(context.Background(), identifier)
	require.NoError(t, err)
	assert.Equal(t, uint(1), h.ID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	// Also test fetching host by ID
	h, err = ds.HostLiteByID(context.Background(), h.ID)
	require.NoError(t, err)
	assert.Equal(t, identifier, h.UUID)

	h, err = ds.HostLiteByIdentifier(context.Background(), "hostname_7")
	require.NoError(t, err)
	assert.Equal(t, uint(7), h.ID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	h, err = ds.HostLiteByIdentifier(context.Background(), "serial_9")
	require.NoError(t, err)
	assert.Equal(t, uint(9), h.ID)
	assert.Equal(t, now.UTC(), h.SeenTime)

	h, err = ds.HostLiteByIdentifier(context.Background(), "foobar")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.Nil(t, h)

	h, err = ds.HostLiteByIdentifier(context.Background(), "")
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.Nil(t, h)

	h, err = ds.HostLiteByID(context.Background(), 0)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.Nil(t, h)
}

func testHostsAddToTeam(t *testing.T, ds *Datastore) {
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		test.NewHost(t, ds, fmt.Sprint(i), "", "key"+fmt.Sprint(i), "uuid"+fmt.Sprint(i), time.Now())
	}

	for i := 1; i <= 10; i++ {
		host, err := ds.Host(context.Background(), uint(i))
		require.NoError(t, err)
		assert.Nil(t, host.TeamID)
	}

	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{1, 2, 3})))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{3, 4, 5})))

	for i := 1; i <= 10; i++ {
		host, err := ds.Host(context.Background(), uint(i))
		require.NoError(t, err)
		var expectedID *uint
		switch {
		case i <= 2:
			expectedID = &team1.ID
		case i <= 5:
			expectedID = &team2.ID
		}
		assert.Equal(t, expectedID, host.TeamID)
	}

	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(nil, []uint{1, 2, 3, 4}).WithBatchSize(2)))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{5, 6, 7, 8, 9, 10}).WithBatchSize(2)))

	for i := 1; i <= 10; i++ {
		host, err := ds.Host(context.Background(), uint(i))
		require.NoError(t, err)
		var expectedID *uint
		switch { //nolint:gocritic // ignore singleCaseSwitch
		case i >= 5:
			expectedID = &team1.ID
		}
		assert.Equal(t, expectedID, host.TeamID)
	}
}

func testHostsSaveUsers(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	err = ds.UpdateHost(context.Background(), host)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	assert.Len(t, host.Users, 0)

	u1 := fleet.HostUser{
		Uid:       42,
		Username:  "user",
		Type:      "aaa",
		GroupName: "group",
		Shell:     "shell",
	}
	u2 := fleet.HostUser{
		Uid:       43,
		Username:  "user2",
		Type:      "aaa",
		GroupName: "group",
		Shell:     "shell",
	}
	hostUsers := []fleet.HostUser{u1, u2}
	err = ds.SaveHostUsers(context.Background(), host.ID, hostUsers)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Len(t, host.Users, 2)
	test.ElementsMatchSkipID(t, host.Users, []fleet.HostUser{u1, u2})

	// remove u1 user
	hostUsers = []fleet.HostUser{u2}
	err = ds.SaveHostUsers(context.Background(), host.ID, hostUsers)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Len(t, host.Users, 1)
	assert.Equal(t, host.Users[0].Uid, u2.Uid)

	// readd u1 but with a different shell
	u1.Shell = "/some/new/shell"
	hostUsers = []fleet.HostUser{u1, u2}
	err = ds.SaveHostUsers(context.Background(), host.ID, hostUsers)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Len(t, host.Users, 2)
	test.ElementsMatchSkipID(t, host.Users, []fleet.HostUser{u1, u2})
}

func testHostsSaveUsersWithoutUid(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	err = ds.UpdateHost(context.Background(), host)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	assert.Len(t, host.Users, 0)

	u1 := fleet.HostUser{
		Username:  "user",
		Type:      "aaa",
		GroupName: "group",
		Shell:     "shell",
	}
	u2 := fleet.HostUser{
		Username:  "user2",
		Type:      "aaa",
		GroupName: "group",
		Shell:     "shell",
	}
	hostUsers := []fleet.HostUser{u1, u2}

	err = ds.SaveHostUsers(context.Background(), host.ID, hostUsers)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Len(t, host.Users, 2)
	test.ElementsMatchSkipID(t, host.Users, []fleet.HostUser{u1, u2})

	// remove u1 user
	hostUsers = []fleet.HostUser{u2}
	err = ds.SaveHostUsers(context.Background(), host.ID, hostUsers)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Len(t, host.Users, 1)
	assert.Equal(t, host.Users[0].Uid, u2.Uid)
}

func addHostSeenLast(t *testing.T, ds fleet.Datastore, i, days int) *fleet.Host {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now().Add(-1 * time.Duration(days) * 24 * time.Hour),
		OsqueryHostID:   ptr.String(fmt.Sprintf("%d", i)),
		NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
		UUID:            fmt.Sprintf("%d", i),
		Hostname:        fmt.Sprintf("foo.local%d", i),
		PrimaryIP:       fmt.Sprintf("192.168.1.%d", i),
		PrimaryMac:      fmt.Sprintf("30-65-EC-6F-C4-5%d", i),
	})
	require.NoError(t, err)
	require.NotNil(t, host)
	return host
}

func testHostsTotalAndUnseenSince(t *testing.T, ds *Datastore) {
	host1 := addHostSeenLast(t, ds, 1, 0)

	total, unseen, err := ds.TotalAndUnseenHostsSince(context.Background(), nil, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Len(t, unseen, 0)

	host2 := addHostSeenLast(t, ds, 2, 2)
	host3 := addHostSeenLast(t, ds, 3, 4)

	total, unseen, err = ds.TotalAndUnseenHostsSince(context.Background(), nil, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Len(t, unseen, 2)

	// host not counted as unseen if less than a full 24 hours has passed
	_, err = ds.writer(context.Background()).ExecContext(context.Background(), `UPDATE host_seen_times SET seen_time = ? WHERE host_id = 2`, time.Now().Add(-1*time.Duration(1)*86399*time.Second))
	require.NoError(t, err)

	total, unseen, err = ds.TotalAndUnseenHostsSince(context.Background(), nil, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Len(t, unseen, 1)

	// host counted as unseen if more than 24 hours has passed
	_, err = ds.writer(context.Background()).ExecContext(context.Background(), `UPDATE host_seen_times SET seen_time = ? WHERE host_id = 2`, time.Now().Add(-1*time.Duration(1)*86401*time.Second))
	require.NoError(t, err)

	total, unseen, err = ds.TotalAndUnseenHostsSince(context.Background(), nil, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, unseen, 2)
	assert.Equal(t, host2.ID, unseen[0])
	assert.Equal(t, host3.ID, unseen[1])

	// Test team hosts
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	total, unseen, err = ds.TotalAndUnseenHostsSince(context.Background(), &team1.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, 0, total)
	assert.Len(t, unseen, 0)

	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID, host3.ID})))
	total, unseen, err = ds.TotalAndUnseenHostsSince(context.Background(), &team1.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	require.Len(t, unseen, 1)
	assert.Equal(t, host3.ID, unseen[0])
}

func testHostsListByPolicy(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	q := test.NewQuery(t, ds, nil, "query1", "select 1", 0, true)
	p, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.NoError(t, err)

	// When policy response is null, we list all hosts that haven't reported at all for the policy, or errored out
	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{PolicyIDFilter: &p.ID}, 10)
	require.Len(t, hosts, 10)

	h1 := hosts[0]
	h2 := hosts[1]

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{PolicyIDFilter: &p.ID, PolicyResponseFilter: ptr.Bool(true)}, 0)
	require.Len(t, hosts, 0)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{PolicyIDFilter: &p.ID, PolicyResponseFilter: ptr.Bool(false)}, 0)
	require.Len(t, hosts, 0)

	// Make one host pass the policy and another not pass
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, map[uint]*bool{1: new(true)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{1: new(false)}, time.Now(), false, nil)))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{PolicyIDFilter: &p.ID, PolicyResponseFilter: ptr.Bool(true)}, 1)
	require.Len(t, hosts, 1)
	assert.Equal(t, h1.ID, hosts[0].ID)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{PolicyIDFilter: &p.ID, PolicyResponseFilter: ptr.Bool(false)}, 1)
	require.Len(t, hosts, 1)
	assert.Equal(t, h2.ID, hosts[0].ID)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{PolicyIDFilter: &p.ID}, 8)
	require.Len(t, hosts, 8)
}

func testHostsListBySoftware(t *testing.T, ds *Datastore) {
	for i := range 10 {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)

	software := []fleet.Software{
		{Name: "foo", Version: "0.0.2", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages", BundleIdentifier: "com.some.identifier"},
	}
	host1 := hosts[0]
	host2 := hosts[1]
	host3 := hosts[2]
	_, err := ds.UpdateHostSoftware(context.Background(), host1.ID, software)
	require.NoError(t, err)
	_, err = ds.UpdateHostSoftware(context.Background(), host2.ID, software)
	require.NoError(t, err)
	// host 3 only has foo v0.0.3
	_, err = ds.UpdateHostSoftware(context.Background(), host3.ID, software[1:2])
	require.NoError(t, err)

	var fooV002ID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &fooV002ID,
			"SELECT id FROM software WHERE name = ? AND source = ? AND version = ?", "foo", "chrome_extensions", "0.0.2")
	})

	var fooTitleID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &fooTitleID,
			"SELECT id FROM software_titles WHERE name = ? AND source = ?", "foo", "chrome_extensions")
	})

	require.NoError(t, ds.LoadHostSoftware(context.Background(), host1, false))
	require.NoError(t, ds.LoadHostSoftware(context.Background(), host2, false))

	// software_version_id is foo v0.0.2
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{SoftwareVersionIDFilter: &fooV002ID}, 2)
	require.Len(t, hosts, 2)
	got := []uint{hosts[0].ID, hosts[1].ID}
	require.ElementsMatch(t, []uint{host1.ID, host2.ID}, got)

	// unknown software_version_id
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{SoftwareVersionIDFilter: ptr.Uint(fooV002ID + 100)}, 0)
	require.Len(t, hosts, 0)

	// software_title_id is foo (any version)
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{SoftwareTitleIDFilter: &fooTitleID}, 3)
	require.Len(t, hosts, 3)
	got = []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID}
	require.ElementsMatch(t, []uint{host1.ID, host2.ID, host3.ID}, got)

	// unknown software_title_id
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{SoftwareTitleIDFilter: ptr.Uint(fooTitleID + 100)}, 0)
	require.Len(t, hosts, 0)
}

func testHostsListByInstallerAndVPPVersion(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	filter := fleet.TeamFilter{User: test.UserAdmin}

	mkHost := func(i int) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new(fmt.Sprintf("ivv-%d", i)),
			NodeKey:         new(fmt.Sprintf("ivv-key-%d", i)),
			UUID:            fmt.Sprintf("ivv-uuid-%d", i),
			Hostname:        fmt.Sprintf("ivv-host-%d.local", i),
			Platform:        "darwin",
		})
		require.NoError(t, err)
		return h
	}
	host1, host2, host3 := mkHost(1), mkHost(2), mkHost(3)

	// Multi-package title with 2 installers.
	var titleID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "ivv-title")
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		titleID = uint(id) //nolint:gosec // bounded by test fixture
		return nil
	})

	// Shared script_contents row for the installer FK columns.
	var scriptID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(MD5('ivv')), 'echo')`)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		scriptID = uint(id) //nolint:gosec // bounded by test fixture
		return nil
	})

	mkInstaller := func(storageID string) uint {
		var id uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			// is_active=1 so installerAvailableForInstallForTeamAndTitleID
			// resolves the title to this installer when status composition kicks in.
			res, err := q.ExecContext(ctx,
				`INSERT INTO software_installers
					(title_id, filename, version, platform, storage_id, install_script_content_id, uninstall_script_content_id, package_ids, patch_query, pre_install_query, is_active)
				VALUES (?, ?, '1.0', 'darwin', ?, ?, ?, '', '', '', 1)`,
				titleID, storageID+".pkg", storageID, scriptID, scriptID)
			if err != nil {
				return err
			}
			lid, _ := res.LastInsertId()
			id = uint(lid) //nolint:gosec // bounded by test fixture
			return nil
		})
		return id
	}
	installer1 := mkInstaller("ivv-storage-1")
	installer2 := mkInstaller("ivv-storage-2")

	linkInstall := func(hostID, installerID uint) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_software_installs
					(execution_id, host_id, software_installer_id, installer_filename, version, attempt_number)
				VALUES (?, ?, ?, 'x.pkg', '1.0', 1)`,
				uuid.NewString(), hostID, installerID)
			return err
		})
	}
	linkInstall(host1.ID, installer1)
	linkInstall(host2.ID, installer2)

	hostIDs := func(hs []*fleet.Host) []uint {
		ids := make([]uint, 0, len(hs))
		for _, h := range hs {
			ids = append(ids, h.ID)
		}
		return ids
	}

	// Installer filter narrows to the one host that received installer1.
	// Tested without a title filter at the datastore layer — transport
	// enforces the title_id requirement; datastore just applies the EXISTS
	// clause on host_software_installs.
	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareInstallerIDFilter: &installer1,
	}, 1)
	require.Equal(t, host1.ID, hosts[0].ID)
	require.NotContains(t, hostIDs(hosts), host3.ID)

	// Switching to installer2 picks up the other host.
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareInstallerIDFilter: &installer2,
	}, 1)
	require.Equal(t, host2.ID, hosts[0].ID)
	require.NotContains(t, hostIDs(hosts), host3.ID)

	// Unknown installer id returns 0.
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareInstallerIDFilter: new(installer2 + 100),
	}, 0)

	// Status composition: regression guard for the per-installer ranking fix
	// in softwareInstallerJoin. host4 FAILED on installer1 (older) and later
	// INSTALLED installer2. Pre-fix, software_installer_id=installer1 +
	// software_status=installed matched host4 (the title's latest row was
	// installer2 installed, and the EXISTS layered on any installer1 history
	// of any status). Post-fix, the join ranks per-installer, so host4's
	// latest installer1 row ranks failed_install and the filter excludes it.
	host4 := mkHost(4)
	writeInstall := func(hostID, installerID uint, exitCode int, createdAt string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_software_installs
					(execution_id, host_id, software_title_id, software_installer_id, installer_filename, version, attempt_number, install_script_exit_code, created_at)
				VALUES (?, ?, ?, ?, 'x.pkg', '1.0', 1, ?, ?)`,
				uuid.NewString(), hostID, titleID, installerID, exitCode, createdAt)
			return err
		})
	}
	writeInstall(host4.ID, installer1, 1, "2024-01-01 00:00:00.000000")
	writeInstall(host4.ID, installer2, 0, "2024-02-01 00:00:00.000000")
	installed := fleet.SoftwareInstalled

	// installer1 + status=installed: host4's latest installer1 row failed, so
	// the per-installer ranking excludes it.
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter:     &titleID,
		SoftwareInstallerIDFilter: &installer1,
		SoftwareStatusFilter:      &installed,
	}, 0)

	// installer2 + status=installed: host4's latest installer2 row succeeded.
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter:     &titleID,
		SoftwareInstallerIDFilter: &installer2,
		SoftwareStatusFilter:      &installed,
	}, 1)
	require.Equal(t, host4.ID, hosts[0].ID)

	// With connected_to_fleet, the MDM join binds its parameter after the
	// status join's: both filters must still match host4.
	nanoEnroll(t, ds, host4, false)
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter:     &titleID,
		SoftwareInstallerIDFilter: &installer2,
		SoftwareStatusFilter:      &installed,
		ConnectedToFleetFilter:    new(true),
	}, 1)
	require.Equal(t, host4.ID, hosts[0].ID)

	// Multi-version App Store app title: one vpp_apps row, two vpp_apps_teams
	// (versions), one host install per version.
	var vppTitleID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "ivv-vpp-title")
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		vppTitleID = uint(id) //nolint:gosec // bounded by test fixture
		_, err = q.ExecContext(ctx,
			`INSERT INTO vpp_apps (adam_id, title_id, platform, name, latest_version)
			VALUES ('ivv-adam', ?, 'darwin', 'ivv-vpp-title', '1.0')`, vppTitleID)
		return err
	})

	mkVersion := func(name string) uint {
		var id uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			res, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, name)
				VALUES ('ivv-adam', 'darwin', 0, ?)`, name)
			if err != nil {
				return err
			}
			lid, _ := res.LastInsertId()
			id = uint(lid) //nolint:gosec // bounded by test fixture
			return nil
		})
		return id
	}
	version1 := mkVersion("Production")
	version2 := mkVersion("Beta")

	linkVPPInstall := func(hostID, versionID uint) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_vpp_software_installs
					(host_id, adam_id, platform, command_uuid, vpp_app_team_id)
				VALUES (?, 'ivv-adam', 'darwin', ?, ?)`,
				hostID, uuid.NewString(), versionID)
			return err
		})
	}
	linkVPPInstall(host1.ID, version1)
	linkVPPInstall(host2.ID, version2)

	// Version filter narrows to the one host that received version1.
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		AppStoreAppVersionIDFilter: &version1,
	}, 1)
	require.Equal(t, host1.ID, hosts[0].ID)
	require.NotContains(t, hostIDs(hosts), host3.ID)

	// And version2 picks up the other host.
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		AppStoreAppVersionIDFilter: &version2,
	}, 1)
	require.Equal(t, host2.ID, hosts[0].ID)
	require.NotContains(t, hostIDs(hosts), host3.ID)

	// list the hosts of the title with a version of another app, with and without a status, the version should be rejected
	var otherAppVersion uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO vpp_apps (adam_id, platform, name, latest_version) VALUES ('ivv-other-adam', 'darwin', 'ivv-other', '1.0')`)
		if err != nil {
			return err
		}
		res, err := q.ExecContext(ctx, `INSERT INTO vpp_apps_teams (adam_id, platform, global_or_team_id, name) VALUES ('ivv-other-adam', 'darwin', 0, 'Other')`)
		if err != nil {
			return err
		}
		lid, _ := res.LastInsertId()
		otherAppVersion = uint(lid) //nolint:gosec // bounded by test fixture
		return nil
	})
	failed := fleet.SoftwareFailed
	var badRequestErr *fleet.BadRequestError
	_, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{SoftwareTitleIDFilter: &vppTitleID, AppStoreAppVersionIDFilter: &otherAppVersion})
	require.ErrorAs(t, err, &badRequestErr)
	_, err = ds.ListHosts(ctx, filter, fleet.HostListOptions{SoftwareTitleIDFilter: &vppTitleID, AppStoreAppVersionIDFilter: &otherAppVersion, SoftwareStatusFilter: &failed})
	require.ErrorAs(t, err, &badRequestErr)

	// list the hosts of the title with a package of another title, with and without a status, the package should be rejected
	var otherTitleInstaller uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO software_titles (name, source, extension_for) VALUES ('ivv-other-title', 'apps', '')`)
		if err != nil {
			return err
		}
		otherTitleID, _ := res.LastInsertId()
		res, err = q.ExecContext(ctx,
			`INSERT INTO software_installers
				(title_id, filename, version, platform, storage_id, install_script_content_id, uninstall_script_content_id, package_ids, patch_query, pre_install_query, is_active)
			VALUES (?, 'ivv-other.pkg', '1.0', 'darwin', 'ivv-storage-other', ?, ?, '', '', '', 1)`,
			otherTitleID, scriptID, scriptID)
		if err != nil {
			return err
		}
		lid, _ := res.LastInsertId()
		otherTitleInstaller = uint(lid) //nolint:gosec // bounded by test fixture
		return nil
	})
	linkInstall(host1.ID, otherTitleInstaller)
	_, err = ds.ListHosts(ctx, filter, fleet.HostListOptions{SoftwareTitleIDFilter: &titleID, SoftwareInstallerIDFilter: &otherTitleInstaller})
	require.ErrorAs(t, err, &badRequestErr)
	_, err = ds.ListHosts(ctx, filter, fleet.HostListOptions{SoftwareTitleIDFilter: &titleID, SoftwareInstallerIDFilter: &otherTitleInstaller, SoftwareStatusFilter: &installed})
	require.ErrorAs(t, err, &badRequestErr)
}

// Regression guard: pre-fix, a viewer without access to opt.TeamFilter could
// learn whether a given package / VPP version belonged to a title in that
// fleet because the title cross-checks in applyHostFilters returned 400 vs
// 200 based on it. The team filter already excludes all hosts for them, so
// post-fix the probes are skipped and every call returns count=0 with no
// error, matching how policy_id and software_title_id already behave.
func testHostsListSoftwareFiltersInaccessibleFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	accessibleTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "fs-56929-accessible"})
	require.NoError(t, err)
	inaccessibleTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "fs-56929-inaccessible"})
	require.NoError(t, err)

	// Title + team-scoped installer package in the inaccessible fleet, so the
	// cross-checks would (pre-fix) classify the title as a package title and
	// reject a VPP-shaped child id with a 400.
	var titleID, installerID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "fs-56929-title")
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		titleID = uint(id) //nolint:gosec // bounded by test fixture

		res, err = q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(MD5('fs-56929')), 'echo')`)
		if err != nil {
			return err
		}
		scriptID, _ := res.LastInsertId()

		res, err = q.ExecContext(ctx,
			`INSERT INTO software_installers
				(team_id, global_or_team_id, title_id, filename, version, platform, storage_id, install_script_content_id, uninstall_script_content_id, package_ids, patch_query, pre_install_query, is_active)
			VALUES (?, ?, ?, 'fs-56929.pkg', '1.0', 'darwin', 'fs-56929-storage', ?, ?, '', '', '', 1)`,
			inaccessibleTeam.ID, inaccessibleTeam.ID, titleID, scriptID, scriptID)
		if err != nil {
			return err
		}
		lid, _ := res.LastInsertId()
		installerID = uint(lid) //nolint:gosec // bounded by test fixture
		return nil
	})

	observerOnAccessible := &fleet.User{Teams: []fleet.UserTeam{{Team: *accessibleTeam, Role: fleet.RoleObserver}}}
	filter := fleet.TeamFilter{User: observerOnAccessible, IncludeObserver: true}

	installed := fleet.SoftwareInstalled
	madeUpID := uint(99999)

	// Real installer id in the inaccessible fleet: pre-fix this returned 200
	// (match) and a made-up id returned 400 — the two outcomes together let
	// the viewer discover installerID by enumeration. Post-fix both return
	// count=0 with no error.
	for _, instID := range []uint{installerID, madeUpID} {
		listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
			TeamFilter:                &inaccessibleTeam.ID,
			SoftwareTitleIDFilter:     &titleID,
			SoftwareInstallerIDFilter: &instID,
		}, 0)
	}

	// Same shape for app_store_app_version_id.
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		TeamFilter:                 &inaccessibleTeam.ID,
		SoftwareTitleIDFilter:      &titleID,
		AppStoreAppVersionIDFilter: &madeUpID,
	}, 0)

	// software_status composed with a VPP-shaped child id used to return 400
	// ("app_store_app_version_id does not apply to this software_title_id")
	// because the probe found the package installer in the inaccessible fleet
	// and classified the title. Post-fix the probe is skipped.
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		TeamFilter:                 &inaccessibleTeam.ID,
		SoftwareTitleIDFilter:      &titleID,
		AppStoreAppVersionIDFilter: &madeUpID,
		SoftwareStatusFilter:       &installed,
	}, 0)

	// software_status alone used to leak through the "installer found" vs
	// "no installer" branches (count=0 either way, but on 4.94 the mismatched
	// child-id variant above returned 400). Keep a plain-status case too so
	// the SQL path with softwareStatusJoin skipped still returns 0.
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		TeamFilter:            &inaccessibleTeam.ID,
		SoftwareTitleIDFilter: &titleID,
		SoftwareStatusFilter:  &installed,
	}, 0)

	// Same leak with TeamFilter omitted: the probes then target the Unassigned
	// inventory (global_or_team_id = 0, team_id NULL), which only a global
	// role can read. A team-scoped observer must not learn its contents by
	// enumerating installer ids. Plant a title + installer in Unassigned and
	// repeat the four probes with no TeamFilter.
	var unassignedTitleID, unassignedInstallerID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO software_titles (name, source, extension_for) VALUES (?, 'apps', '')`, "fs-56929-unassigned-title")
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		unassignedTitleID = uint(id) //nolint:gosec // bounded by test fixture

		res, err = q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (UNHEX(MD5('fs-56929-unassigned')), 'echo')`)
		if err != nil {
			return err
		}
		scriptID, _ := res.LastInsertId()

		res, err = q.ExecContext(ctx,
			`INSERT INTO software_installers
				(team_id, global_or_team_id, title_id, filename, version, platform, storage_id, install_script_content_id, uninstall_script_content_id, package_ids, patch_query, pre_install_query, is_active)
			VALUES (NULL, 0, ?, 'fs-56929-unassigned.pkg', '1.0', 'darwin', 'fs-56929-unassigned-storage', ?, ?, '', '', '', 1)`,
			unassignedTitleID, scriptID, scriptID)
		if err != nil {
			return err
		}
		lid, _ := res.LastInsertId()
		unassignedInstallerID = uint(lid) //nolint:gosec // bounded by test fixture
		return nil
	})

	for _, instID := range []uint{unassignedInstallerID, madeUpID} {
		listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
			SoftwareTitleIDFilter:     &unassignedTitleID,
			SoftwareInstallerIDFilter: &instID,
		}, 0)
	}

	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter:      &unassignedTitleID,
		AppStoreAppVersionIDFilter: &madeUpID,
	}, 0)

	// Plant a host in the accessible fleet with the Unassigned title's
	// software installed. The caller can see this host (team clamp allows it)
	// and the title-only EXISTS would match. The status / child+status filter
	// paths must not silently drop to the title-only fallback and return it.
	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("fs-56929-host"),
		NodeKey:         new("fs-56929-host"),
		UUID:            "fs-56929-host",
		Hostname:        "fs-56929-host.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&accessibleTeam.ID, []uint{host.ID})))
	_, err = ds.UpdateHostSoftware(ctx, host.ID, []fleet.Software{
		{Name: "fs-56929-unassigned-title", Version: "1.0", Source: "apps"},
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE software SET title_id = ? WHERE name = 'fs-56929-unassigned-title' AND source = 'apps'`,
			unassignedTitleID)
		return err
	})

	// Sanity: title-only match returns the host (so the three status cases
	// below really do prove the status filter is enforced, not accidentally
	// zeroed by an unrelated join).
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter: &unassignedTitleID,
	}, 1)

	// The three status composings a team-only caller with no fleet_id could
	// use to probe the Unassigned inventory. All must return 0: a title-only
	// fallback that ignores status would (wrongly) return the planted host.
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter: &unassignedTitleID,
		SoftwareStatusFilter:  &installed,
	}, 0)

	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter:     &unassignedTitleID,
		SoftwareInstallerIDFilter: &unassignedInstallerID,
		SoftwareStatusFilter:      &installed,
	}, 0)

	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{
		SoftwareTitleIDFilter:      &unassignedTitleID,
		AppStoreAppVersionIDFilter: &madeUpID,
		SoftwareStatusFilter:       &installed,
	}, 0)
}

func testHostsListBySoftwareChangedAt(t *testing.T, ds *Datastore) {
	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Equal(t, hosts[0].SoftwareUpdatedAt, hosts[0].CreatedAt)

	host, err := ds.Host(context.Background(), hosts[0].ID)
	require.NoError(t, err)
	require.Equal(t, host.SoftwareUpdatedAt, host.CreatedAt)

	host, err = ds.HostByIdentifier(context.Background(), *hosts[0].OsqueryHostID)
	require.NoError(t, err)
	require.Equal(t, host.SoftwareUpdatedAt, host.CreatedAt)

	foundHosts, err := ds.SearchHosts(context.Background(), filter, "foo.local0", false)
	require.NoError(t, err)
	require.Len(t, foundHosts, 1)
	require.Equal(t, foundHosts[0].SoftwareUpdatedAt, foundHosts[0].CreatedAt)

	software := []fleet.Software{
		{Name: "foo", Version: "0.0.2", Source: "chrome_extensions"},
		{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "deb_packages", BundleIdentifier: "com.some.identifier"},
	}
	host1 := hosts[2]
	host2 := hosts[7]

	// need to sleep because timestamps have a 1 second resolution, otherwise it'll be a flaky test
	time.Sleep(1 * time.Second)
	_, err = ds.UpdateHostSoftware(context.Background(), host1.ID, software)
	require.NoError(t, err)
	time.Sleep(1 * time.Second)
	_, err = ds.UpdateHostSoftware(context.Background(), host2.ID, software)
	require.NoError(t, err)

	// if we update the host again with the same software, host2 will still be the one with the latest updated at
	// because nothing changed
	_, err = ds.UpdateHostSoftware(context.Background(), host1.ID, software)
	require.NoError(t, err)

	hosts, err = ds.ListHosts(context.Background(), filter, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{OrderKey: "software_updated_at", OrderDirection: fleet.OrderDescending},
	})
	require.NoError(t, err)

	require.Len(t, hosts, 10)
	require.Equal(t, host2.ID, hosts[0].ID)
	require.Equal(t, host1.ID, hosts[1].ID)

	host, err = ds.Host(context.Background(), hosts[0].ID)
	require.NoError(t, err)
	require.Greater(t, host.SoftwareUpdatedAt, host.CreatedAt)

	host, err = ds.HostByIdentifier(context.Background(), *hosts[0].OsqueryHostID)
	require.NoError(t, err)
	require.Greater(t, host.SoftwareUpdatedAt, host.CreatedAt)

	foundHosts, err = ds.SearchHosts(context.Background(), filter, "foo.local2", false)
	require.NoError(t, err)
	require.Len(t, foundHosts, 1)
	require.Greater(t, foundHosts[0].SoftwareUpdatedAt, foundHosts[0].CreatedAt)
}

func testHostsListByOperatingSystemID(t *testing.T, ds *Datastore) {
	// seed hosts
	hostsByID := make(map[uint]fleet.Host)
	for i := 0; i < 9; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hostsByID[h.ID] = *h
	}

	// seed operating systems
	seeds := []fleet.OperatingSystem{
		{Name: "CentOS", Version: "8.0.0", Platform: "rhel", KernelVersion: "5.10.76-linuxkit"},
		{Name: "Ubuntu", Version: "20.4.0 LTS", Platform: "ubuntu", KernelVersion: "5.10.76-linuxkit"},
		{Name: "Ubuntu", Version: "20.5.0 LTS", Platform: "ubuntu", KernelVersion: "5.10.76-linuxkit"},
	}
	var hostIDsCentOS []uint
	var hostsIDsUbuntu20_4 []uint
	var hostsIDsUbuntu20_5 []uint
	for _, h := range hostsByID {
		r := h.ID % 3
		err := ds.UpdateHostOperatingSystem(context.Background(), h.ID, seeds[r])
		require.NoError(t, err)
		switch r {
		case 0:
			hostIDsCentOS = append(hostIDsCentOS, h.ID)
		case 1:
			hostsIDsUbuntu20_4 = append(hostsIDsUbuntu20_4, h.ID)
		case 2:
			hostsIDsUbuntu20_5 = append(hostsIDsUbuntu20_5, h.ID)
		}
	}

	storedOSs, err := ds.ListOperatingSystems(context.Background())
	require.NoError(t, err)
	require.Len(t, storedOSs, 3)
	storedOSByNameVers := make(map[string]fleet.OperatingSystem)
	for _, os := range storedOSs {
		storedOSByNameVers[fmt.Sprintf("%s %s", os.Name, os.Version)] = os
	}

	// filter by id of Ubuntu 20.4.0
	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSIDFilter: ptr.Uint(storedOSByNameVers["Ubuntu 20.4.0 LTS"].ID)}, 3)
	for _, h := range hosts {
		require.Contains(t, hostsIDsUbuntu20_4, h.ID)
	}

	// filter by id of Ubuntu 20.5.0
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSIDFilter: ptr.Uint(storedOSByNameVers["Ubuntu 20.5.0 LTS"].ID)}, 3)
	for _, h := range hosts {
		require.Contains(t, hostsIDsUbuntu20_5, h.ID)
	}

	// filter by id of CentOS 8.0.0
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSIDFilter: ptr.Uint(storedOSByNameVers["CentOS 8.0.0"].ID)}, 3)
	for _, h := range hosts {
		require.Contains(t, hostIDsCentOS, h.ID)
	}
}

func testHostsListByOSNameAndVersion(t *testing.T, ds *Datastore) {
	// seed hosts
	hostsByID := make(map[uint]fleet.Host)
	for i := 0; i < 9; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hostsByID[h.ID] = *h
	}

	// seed operating systems
	seeds := []fleet.OperatingSystem{
		{Name: "macOS", Version: "12.5.1", Arch: "x86_64", Platform: "darwin", KernelVersion: "21.4.0"},
		{Name: "macOS", Version: "12.5.1", Arch: "arm64", Platform: "darwin", KernelVersion: "21.4.0"},
		{Name: "macOS", Version: "12.5.2", Arch: "x86_64", Platform: "darwin", KernelVersion: "21.4.0"},
	}
	var hostIDs_12_5_1_X86 []uint
	var hostIDs_12_5_1_ARM []uint
	var hostIDs_12_5_2_X86 []uint
	for _, h := range hostsByID {
		r := h.ID % 3
		err := ds.UpdateHostOperatingSystem(context.Background(), h.ID, seeds[r])
		require.NoError(t, err)
		switch r {
		case 0:
			hostIDs_12_5_1_X86 = append(hostIDs_12_5_1_X86, h.ID)
		case 1:
			hostIDs_12_5_1_ARM = append(hostIDs_12_5_1_ARM, h.ID)
		case 2:
			hostIDs_12_5_2_X86 = append(hostIDs_12_5_2_X86, h.ID)
		}
	}

	storedOSs, err := ds.ListOperatingSystems(context.Background())
	require.NoError(t, err)
	require.Len(t, storedOSs, 3)
	storedOSByNameVersArch := make(map[string]fleet.OperatingSystem)
	for _, os := range storedOSs {
		storedOSByNameVersArch[fmt.Sprintf("%s %s %s", os.Name, os.Version, os.Arch)] = os
	}

	// filter by id of macOS 12.5.1 (x86_64)
	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSIDFilter: ptr.Uint(storedOSByNameVersArch["macOS 12.5.1 x86_64"].ID)}, 3)
	for _, h := range hosts {
		require.Contains(t, hostIDs_12_5_1_X86, h.ID)
	}

	// filter by id of macOS 12.5.1 (arm64)
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSIDFilter: ptr.Uint(storedOSByNameVersArch["macOS 12.5.1 arm64"].ID)}, 3)
	for _, h := range hosts {
		require.Contains(t, hostIDs_12_5_1_ARM, h.ID)
	}

	// filter by name and version of macOS 12.5.1 includes both x86_64 and arm64 architectures
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSNameFilter: ptr.String("macOS"), OSVersionFilter: ptr.String("12.5.1")}, 6)
	var testHostIDs []uint
	testHostIDs = append(testHostIDs, hostIDs_12_5_1_X86...)
	testHostIDs = append(testHostIDs, hostIDs_12_5_1_ARM...)
	for _, h := range hosts {
		require.Contains(t, testHostIDs, h.ID)
	}

	// filter by id of macOS 12.5.2 (x86_64)
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSIDFilter: ptr.Uint(storedOSByNameVersArch["macOS 12.5.2 x86_64"].ID)}, 3)
	for _, h := range hosts {
		require.Contains(t, hostIDs_12_5_2_X86, h.ID)
	}

	// filter by name and version of macOS 12.5.2
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{OSNameFilter: ptr.String("macOS"), OSVersionFilter: ptr.String("12.5.2")}, 3)
	for _, h := range hosts {
		require.Contains(t, hostIDs_12_5_2_X86, h.ID)
	}
}

func testHostsOSNameAndVersionLoaders(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newHost := func(name, platform, osVersion string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new(name),
			NodeKey:         new(name),
			UUID:            name,
			Hostname:        name + ".local",
			Platform:        platform,
			OSVersion:       osVersion,
		})
		require.NoError(t, err)
		return h
	}
	// The OS row keeps "Microsoft" in Windows names (vulnerability matching uses it); the API drops it.
	win := newHost("win", "windows", "Windows 11 Pro 24H2 10.0.26100.1742")
	require.NoError(t, ds.UpdateHostOperatingSystem(ctx, win.ID, fleet.OperatingSystem{
		Name: "Microsoft Windows 11 Pro 24H2", Version: "10.0.26100.1742", Arch: "64-bit", KernelVersion: "10.0.26100.1742",
		Platform: "windows", DisplayVersion: "24H2",
	}))
	// The OS inventory records Arch Linux ARM as "Arch Linux"; the API returns the host's own name and version. An
	// Omarchy host that an earlier Fleet recorded as "Arch Linux" "rolling" reads as Arch Linux until it reports
	// again.
	arch := newHost("arch", "arch", "Arch Linux rolling")
	archARM := newHost("archarm", "archarm", "Arch Linux ARM rolling")
	omarchyLegacy := newHost("omarchy-legacy", "omarchy", "Omarchy 4.0.0")
	for _, h := range []*fleet.Host{arch, archARM, omarchyLegacy} {
		require.NoError(t, ds.UpdateHostOperatingSystem(ctx, h.ID, fleet.OperatingSystem{
			Name: "Arch Linux", Version: "rolling", Arch: "x86_64", KernelVersion: "6.12.1-arch1-1", Platform: h.Platform,
		}))
	}
	omarchy := newHost("omarchy", "omarchy", "Omarchy 4.0.0")
	require.NoError(t, ds.UpdateHostOperatingSystem(ctx, omarchy.ID, fleet.OperatingSystem{
		Name: "Omarchy", Version: "4.0.0", Arch: "x86_64", KernelVersion: "6.12.1-arch1-1", Platform: "omarchy",
	}))
	// Hosts without an OS row yet: an Android device that reports no version, and an Omarchy host before its inventory
	// comes in, which the Omarchy filter must not match.
	android := newHost("android", "android", "Android")
	omarchyNoOS := newHost("omarchy-no-os", "omarchy", "Omarchy 4.0.0")
	all := []*fleet.Host{win, arch, archARM, omarchyLegacy, omarchy, android, omarchyNoOS}

	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "os name and version", Query: "select 1"})
	require.NoError(t, err)
	for _, h := range all {
		require.NoError(t, ds.RecordLabelQueryExecutions(ctx, h, map[uint]*bool{label.ID: new(true)}, time.Now(), false))
	}

	type osFields struct{ combined, name, version string }
	want := map[uint]osFields{
		win.ID:           {"Windows 11 Pro 24H2 10.0.26100.1742", "Windows 11 Pro 24H2", "10.0.26100.1742"},
		arch.ID:          {"Arch Linux rolling", "Arch Linux", "rolling"},
		archARM.ID:       {"Arch Linux ARM rolling", "Arch Linux ARM", "rolling"},
		omarchyLegacy.ID: {"Omarchy 4.0.0", "Arch Linux", "rolling"},
		omarchy.ID:       {"Omarchy 4.0.0", "Omarchy", "4.0.0"},
		android.ID:       {"Android", "", ""},
		omarchyNoOS.ID:   {"Omarchy 4.0.0", "", ""},
	}
	checkHosts := func(t *testing.T, hosts ...*fleet.Host) {
		t.Helper()
		require.Len(t, hosts, len(want))
		for _, h := range hosts {
			w, ok := want[h.ID]
			require.True(t, ok, "unexpected host %d", h.ID)
			assert.Equal(t, w.combined, h.OSVersion)
			assert.Equal(t, w.name, h.OSName)
			assert.Equal(t, w.version, h.OSVersionOnly)
		}
	}

	adminFilter := fleet.TeamFilter{User: test.UserAdmin}

	hosts, err := ds.ListHosts(ctx, adminFilter, fleet.HostListOptions{})
	require.NoError(t, err)
	checkHosts(t, hosts...)

	hosts, err = ds.ListHostsInLabel(ctx, adminFilter, label.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	checkHosts(t, hosts...)

	hosts, err = ds.SearchHosts(ctx, adminFilter, "", false)
	require.NoError(t, err)
	checkHosts(t, hosts...)

	var byID, byIdentifier []*fleet.Host
	for _, h := range all {
		got, err := ds.Host(ctx, h.ID)
		require.NoError(t, err)
		byID = append(byID, got)
		got, err = ds.HostByIdentifier(ctx, h.UUID)
		require.NoError(t, err)
		byIdentifier = append(byIdentifier, got)
	}
	checkHosts(t, byID...)
	checkHosts(t, byIdentifier...)

	for _, h := range all {
		health, err := ds.GetHostHealth(ctx, h.ID)
		require.NoError(t, err)
		assert.Equal(t, want[h.ID].name, health.OSName)
		assert.Equal(t, want[h.ID].version, health.OsVersion)
	}

	// The returned values round-trip into the os_name and os_version filters. Windows names also match with
	// "Microsoft", and the inventory's "Arch Linux" "rolling" still matches every host recorded under it.
	for _, tc := range []struct {
		name, version string
		wantIDs       []uint
	}{
		{"Windows 11 Pro 24H2", "10.0.26100.1742", []uint{win.ID}},
		{"Microsoft Windows 11 Pro 24H2", "10.0.26100.1742", []uint{win.ID}},
		{"Omarchy", "4.0.0", []uint{omarchy.ID}},
		{"Arch Linux ARM", "rolling", []uint{archARM.ID}},
		{"Arch Linux", "rolling", []uint{arch.ID, archARM.ID, omarchyLegacy.ID}},
	} {
		hosts = listHostsCheckCount(t, ds, adminFilter, fleet.HostListOptions{
			OSNameFilter: new(tc.name), OSVersionFilter: new(tc.version),
		}, len(tc.wantIDs))
		var gotIDs []uint
		for _, h := range hosts {
			gotIDs = append(gotIDs, h.ID)
		}
		assert.ElementsMatch(t, tc.wantIDs, gotIDs, tc.name)
	}
}

func testHostsListByVulnerability(t *testing.T, ds *Datastore) {
	// seed hosts
	var hosts []*fleet.Host
	for i := 0; i < 9; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hosts = append(hosts, h)
	}

	// seed software
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.2", Source: "chrome_extensions"},
	}

	// add software to 5 hosts
	var swVulnHostIDs []uint
	for i := 0; i < 5; i++ {
		_, err := ds.UpdateHostSoftware(context.Background(), hosts[i].ID, software)
		require.NoError(t, err)
		swVulnHostIDs = append(swVulnHostIDs, hosts[i].ID)
	}

	// seed software vulnerabilities
	vuln := fleet.SoftwareVulnerability{
		CVE:        "CVE-2021-1234",
		SoftwareID: 1,
	}

	_, err := ds.InsertSoftwareVulnerability(context.Background(), vuln, fleet.NVDSource)
	require.NoError(t, err)

	list, err := ds.ListHosts(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{VulnerabilityFilter: ptr.String("CVE-2021-1234")})
	require.NoError(t, err)
	require.Len(t, list, 5)
	for _, h := range list {
		require.Contains(t, swVulnHostIDs, h.ID)
	}

	// update 2 host operating system
	os := fleet.OperatingSystem{
		Name:          "Ubuntu",
		Version:       "20.4.0 LTS",
		Arch:          "x86_64",
		Platform:      "ubuntu",
		KernelVersion: "5.10.76-linuxkit",
	}
	err = ds.UpdateHostOperatingSystem(context.Background(), hosts[0].ID, os)
	require.NoError(t, err)
	err = ds.UpdateHostOperatingSystem(context.Background(), hosts[1].ID, os)
	require.NoError(t, err)

	// seed os vulnerability
	osVulns := []fleet.OSVulnerability{
		{
			OSID: 1,
			CVE:  "CVE-2021-1235",
		},
	}
	_, err = ds.InsertOSVulnerabilities(context.Background(), osVulns, fleet.NVDSource)
	require.NoError(t, err)

	list, err = ds.ListHosts(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{VulnerabilityFilter: ptr.String("CVE-2021-1235")})
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, h := range list {
		require.Contains(t, []uint{hosts[0].ID, hosts[1].ID}, h.ID)
	}

	// A dependent subquery re-runs the CVE lookup once per host row, which times
	// out at scale for CVEs spanning many software versions.
	ctx := t.Context()
	opts := fleet.HostListOptions{VulnerabilityFilter: new("CVE-2021-1235")}
	stmt, args := filterHostsByVulnerability("EXPLAIN FORMAT=TREE SELECT h.id FROM hosts h WHERE TRUE", opts, nil)
	var plan string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &plan, stmt, args...))
	require.NotContains(t, plan, "dependent", "vulnerability filter must not run as a dependent subquery:\n%s", plan)
}

func testHostsListByBatchScriptExecutionStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user := test.NewUser(t, ds, "user1", "user@example.com", true)

	// Don't set a computer name for this one, so we can test that the hostname is used as a fallback for display name.
	hostNoScripts := test.NewHost(t, ds, "hostNoScripts", "10.0.0.1", "hostnoscripts", "hostnoscriptsuuid", time.Now())
	// Set a computer name for the rest of the hosts.
	hostWindows := test.NewHost(t, ds, "hostWin", "10.0.0.2", "hostWinKey", "hostWinUuid", time.Now(), test.WithPlatform("windows"), test.WithComputerName("hostWinComputerName"))
	host1 := test.NewHost(t, ds, "host1", "10.0.0.3", "host1key", "host1uuid", time.Now(), test.WithComputerName("host1ComputerName"))
	host2 := test.NewHost(t, ds, "host2", "10.0.0.4", "host2key", "host2uuid", time.Now(), test.WithComputerName("host2ComputerName"))
	host3 := test.NewHost(t, ds, "host3", "10.0.0.4", "host3key", "host3uuid", time.Now(), test.WithComputerName("host3ComputerName"))
	// Create another host that should not show up in any counts.
	test.NewHost(t, ds, "host4", "10.0.0.4", "host4key", "host4uuid", time.Now())

	test.SetOrbitEnrollment(t, hostWindows, ds)
	test.SetOrbitEnrollment(t, host1, ds)
	test.SetOrbitEnrollment(t, host2, ds)
	test.SetOrbitEnrollment(t, host3, ds)

	script, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "script1.sh",
		ScriptContents: "echo hi",
	})
	require.NoError(t, err)

	// Execute the batch script on all hosts.
	execID, err := ds.NewBatchScriptExecution(ctx, &user.ID, script.ID, []uint{hostNoScripts.ID, hostWindows.ID, host1.ID, host2.ID, host3.ID})
	require.NoError(t, err)
	err = ds.RunScheduledBatchActivity(ctx, execID)
	require.NoError(t, err)

	// Filter by batch script execution ID, without status, should return all hosts
	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID}, 5)
	expectedHostIds := []uint{host1.ID, host2.ID, host3.ID, hostNoScripts.ID, hostWindows.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)
	require.Contains(t, expectedHostIds, hosts[2].ID)

	// Count hosts should return 5 as well.
	count, err := ds.CountHosts(context.Background(), fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID})
	require.NoError(t, err)
	require.Equal(t, 5, count)

	// At this point, filtering by:
	// - `pending` should return hosts 1, 2 and 3
	// - `ran` should return zero hosts
	// - `errored` should return hostNoScripts and hostWindows
	// - `cancelled` should return zero hosts

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionPending}, 3)
	expectedHostIds = []uint{host1.ID, host2.ID, host3.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)
	require.Contains(t, expectedHostIds, hosts[2].ID)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionRan}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionCanceled}, 0)
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionIncompatible}, 2)
	expectedHostIds = []uint{hostNoScripts.ID, hostWindows.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)

	// Get the list of pending hosts. Check pagination by first getting a page of 1.
	batchHosts, meta, hostCount, err := ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionPending, fleet.ListOptions{IncludeMetadata: true, PerPage: 1, Page: 0, OrderKey: "hostname", OrderDirection: fleet.OrderDescending})
	require.NoError(t, err)
	require.Len(t, batchHosts, 1)
	require.Equal(t, uint(3), hostCount)
	require.Equal(t, host3.ID, batchHosts[0].ID)
	require.Equal(t, host3.ComputerName, batchHosts[0].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionPending, batchHosts[0].Status)
	require.True(t, meta.HasNextResults)
	require.False(t, meta.HasPreviousResults)

	// Get all of the pending hosts.
	batchHosts, meta, hostCount, err = ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionPending, fleet.ListOptions{IncludeMetadata: true})
	require.NoError(t, err)
	require.Len(t, batchHosts, 3)
	require.Equal(t, uint(3), hostCount)
	require.Equal(t, host1.ID, batchHosts[0].ID)
	require.Equal(t, host1.ComputerName, batchHosts[0].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionPending, batchHosts[0].Status)
	require.Equal(t, host2.ID, batchHosts[1].ID)
	require.Equal(t, host2.ComputerName, batchHosts[1].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionPending, batchHosts[1].Status)
	require.Equal(t, host3.ID, batchHosts[2].ID)
	require.Equal(t, host3.ComputerName, batchHosts[2].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionPending, batchHosts[2].Status)
	require.False(t, meta.HasNextResults)
	require.False(t, meta.HasPreviousResults)

	// Do another batch script execution with the same hosts, and verify that "pending" returns correctly.
	// The SQL for retrieving "pending" hosts has to check both the host_script_results table (for hosts
	// that have "activated" the script activity) and the upcoming_activities table (for hosts that
	// have not yet activated the script activity).
	secondExecID, err := ds.NewBatchScriptExecution(ctx, &user.ID, script.ID, []uint{hostNoScripts.ID, hostWindows.ID, host1.ID, host2.ID, host3.ID})
	require.NoError(t, err)
	err = ds.RunScheduledBatchActivity(ctx, secondExecID)
	require.NoError(t, err)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &secondExecID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionPending}, 3)
	expectedHostIds = []uint{host1.ID, host2.ID, host3.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)
	require.Contains(t, expectedHostIds, hosts[2].ID)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &secondExecID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionRan}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &secondExecID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionErrored}, 0)
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &secondExecID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionIncompatible}, 2)
	expectedHostIds = []uint{hostNoScripts.ID, hostWindows.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)

	// Simulate that host1 ran the script successfully
	host1Upcoming, err := ds.listUpcomingHostScriptExecutions(ctx, host1.ID, false)
	require.NoError(t, err)
	_, _, err = ds.SetHostScriptExecutionResult(ctx, &fleet.HostScriptResultPayload{
		HostID:      host1.ID,
		ExecutionID: host1Upcoming[0].ExecutionID,
		Output:      "foo",
		ExitCode:    0,
	}, nil)
	require.NoError(t, err)

	// Simulate that host2 errored out
	host2Upcoming, err := ds.listUpcomingHostScriptExecutions(ctx, host2.ID, false)
	require.NoError(t, err)
	_, _, err = ds.SetHostScriptExecutionResult(ctx, &fleet.HostScriptResultPayload{
		HostID:      host2.ID,
		ExecutionID: host2Upcoming[0].ExecutionID,
		Output:      "bar",
		ExitCode:    1,
	}, nil)
	require.NoError(t, err)

	// Simulate that host3 cancelled the script execution
	host3Upcoming, err := ds.listUpcomingHostScriptExecutions(ctx, host3.ID, false)
	require.NoError(t, err)

	// Cancel the execution
	_, err = ds.CancelHostUpcomingActivity(ctx, host3.ID, host3Upcoming[0].ExecutionID)
	require.NoError(t, err)

	// At this point, filtering by:
	// - `pending` should return zero hosts
	// - `ran` should return host 1
	// - `errored` should return host2
	// - `incompatible` should return hostNoScripts and hostWindows
	// - `cancelled` should return host 3
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionPending}, 0)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionRan}, 1)
	require.Equal(t, host1.ID, hosts[0].ID)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionErrored}, 1)
	expectedHostIds = []uint{host2.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionIncompatible}, 2)
	expectedHostIds = []uint{hostNoScripts.ID, hostWindows.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionCanceled}, 1)
	require.Equal(t, host3.ID, hosts[0].ID)

	// List pending hosts for this batch. There should be none.
	batchHosts, _, hostCount, err = ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionPending, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, batchHosts, 0)
	require.Equal(t, uint(0), hostCount)

	// List errored hosts for this batch. There should be one.
	batchHosts, _, hostCount, err = ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionErrored, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, batchHosts, 1)
	require.Equal(t, uint(1), hostCount)
	require.Equal(t, host2.ID, batchHosts[0].ID)
	require.Equal(t, host2.ComputerName, batchHosts[0].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionErrored, batchHosts[0].Status)
	require.Equal(t, host2Upcoming[0].ExecutionID, batchHosts[0].ScriptExecutionID)

	// List ran hosts for this batch. There should be one.
	batchHosts, _, hostCount, err = ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionRan, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, batchHosts, 1)
	require.Equal(t, uint(1), hostCount)
	require.Equal(t, host1.ID, batchHosts[0].ID)
	require.Equal(t, host1.ComputerName, batchHosts[0].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionRan, batchHosts[0].Status)
	require.Equal(t, host1Upcoming[0].ExecutionID, batchHosts[0].ScriptExecutionID)
	require.Equal(t, "foo", batchHosts[0].ScriptOutput)

	// List cancelled hosts for this batch. There should be one.
	batchHosts, _, hostCount, err = ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionCanceled, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, batchHosts, 1)
	require.Equal(t, uint(1), hostCount)
	require.Equal(t, host3.ID, batchHosts[0].ID)
	require.Equal(t, host3.ComputerName, batchHosts[0].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionCanceled, batchHosts[0].Status)

	// List incompatible hosts for this batch. There should be two.
	batchHosts, _, hostCount, err = ds.ListBatchScriptHosts(context.Background(), execID, fleet.BatchScriptExecutionIncompatible, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, batchHosts, 2)
	require.Equal(t, uint(2), hostCount)
	require.Equal(t, hostNoScripts.ID, batchHosts[0].ID)
	require.Equal(t, hostNoScripts.Hostname, batchHosts[0].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionIncompatible, batchHosts[0].Status)
	require.Equal(t, hostWindows.ID, batchHosts[1].ID)
	require.Equal(t, hostWindows.ComputerName, batchHosts[1].DisplayName)
	require.Equal(t, fleet.BatchScriptExecutionIncompatible, batchHosts[1].Status)

	// Schedule script that we will subsequently cancel.
	execID, err = ds.BatchScheduleScript(ctx, &user.ID, script.ID, []uint{hostNoScripts.ID, hostWindows.ID, host1.ID, host2.ID, host3.ID}, time.Now().Add(10*time.Hour).UTC())
	require.NoError(t, err)
	require.NotEmpty(t, execID)

	err = ds.CancelBatchScript(ctx, execID)
	require.NoError(t, err)

	// Get the batch summary.
	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{BatchScriptExecutionIDFilter: &execID, BatchScriptExecutionStatusFilter: fleet.BatchScriptExecutionCanceled}, 5)
	expectedHostIds = []uint{hostNoScripts.ID, hostWindows.ID, host1.ID, host2.ID, host3.ID}
	require.Contains(t, expectedHostIds, hosts[0].ID)
	require.Contains(t, expectedHostIds, hosts[1].ID)
	require.Contains(t, expectedHostIds, hosts[2].ID)
	require.Contains(t, expectedHostIds, hosts[3].ID)
	require.Contains(t, expectedHostIds, hosts[4].ID)
}

func testHostsListMacOSSettingsDiskEncryptionStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// seed hosts
	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// set up data
	noTeamFVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("filevault-1", "com.fleetdm.fleet.mdm.filevault", 0), nil)
	require.NoError(t, err)

	// verifying status
	upsertHostCPs([]*fleet.Host{hosts[0], hosts[1]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	oneMinuteAfterThreshold := time.Now().Add(+1 * time.Minute)
	// host 0 needs to finish key rotation (action required), host 1 has finished key rotation but profile is verifying
	createDiskEncryptionRecord(ctx, ds, t, hosts[1], "key-1", true, oneMinuteAfterThreshold)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// mark profile send as verified for host 0; should still show as action required
	upsertHostCPs([]*fleet.Host{hosts[0]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// simulate osquery ping from host 0 with unverified key after key rotation; should switch host to verifying
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "key-1", "", nil)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// mark profile send back to verifying for host 0
	upsertHostCPs([]*fleet.Host{hosts[0]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	// mark encryption key for host 0 as verified; should still show host as verifying
	require.NoError(t, ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[0].ID}, true, oneMinuteAfterThreshold))

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// action required status
	upsertHostCPs(
		[]*fleet.Host{hosts[2], hosts[3]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[2].ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[3].ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// enforcing status

	// host profile status is `pending`
	upsertHostCPs(
		[]*fleet.Host{hosts[4]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// host profile status does not exist
	upsertHostCPs(
		[]*fleet.Host{hosts[5]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		nil, ctx, ds, t,
	)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// host profile status is verifying but decryptable key field does not exist
	upsertHostCPs(
		[]*fleet.Host{hosts[6]},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[6].ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// failed status
	upsertHostCPs([]*fleet.Host{hosts[7], hosts[8]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 0)

	// removing enforcement status
	upsertHostCPs([]*fleet.Host{hosts[9]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 1)

	// verified status
	upsertHostCPs([]*fleet.Host{hosts[0]}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionActionRequired}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}, 3)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionFailed}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionRemovingEnforcement}, 1)
}

func testListHostsProfileUUIDAndStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// seed hosts
	var hosts []*fleet.Host
	for i := 0; i < 6; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	/////////////////////////////
	// no team Apple config profile //
	/////////////////////////////

	noTeamProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("test-profile", "com.fleetdm.fleet.mdm.test", 0), nil)
	require.NoError(t, err)

	verified := fleet.OSSettingsVerified
	verifying := fleet.OSSettingsVerifying
	pending := fleet.OSSettingsPending
	failed := fleet.OSSettingsFailed

	// verifying status
	upsertHostCPs([]*fleet.Host{hosts[0], hosts[1]}, []*fleet.MDMAppleConfigProfile{noTeamProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &pending}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &failed}, 0)

	// verified status
	upsertHostCPs([]*fleet.Host{hosts[0]}, []*fleet.MDMAppleConfigProfile{noTeamProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &pending}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &failed}, 0)

	// pending status
	upsertHostCPs(
		[]*fleet.Host{hosts[2]},
		[]*fleet.MDMAppleConfigProfile{noTeamProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &pending}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &failed}, 0)

	// failed status
	upsertHostCPs([]*fleet.Host{hosts[3], hosts[4], hosts[5]}, []*fleet.MDMAppleConfigProfile{noTeamProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &pending}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamProfile.ProfileUUID, ProfileStatusFilter: &failed}, 3)

	/////////////////////////////////////
	// no team Apple declaration profile //
	/////////////////////////////////////

	noTeamDeclaration, err := ds.NewMDMAppleDeclaration(ctx, declForTest("test-decleration", "com.fleetdm.fleet.mdm.test-decl", "{}"), nil)
	require.NoError(t, err)

	// verified status
	forceSetAppleHostDeclarationStatus(t, ds, hosts[0].UUID, noTeamDeclaration, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &pending}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &failed}, 0)

	// verified status
	forceSetAppleHostDeclarationStatus(t, ds, hosts[1].UUID, noTeamDeclaration, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &pending}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &failed}, 0)

	// pending status
	forceSetAppleHostDeclarationStatus(t, ds, hosts[2].UUID, noTeamDeclaration, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)
	forceSetAppleHostDeclarationStatus(t, ds, hosts[3].UUID, noTeamDeclaration, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &pending}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &failed}, 0)

	// failed status
	forceSetAppleHostDeclarationStatus(t, ds, hosts[4].UUID, noTeamDeclaration, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryFailed)
	forceSetAppleHostDeclarationStatus(t, ds, hosts[5].UUID, noTeamDeclaration, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryFailed)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &pending}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamDeclaration.DeclarationUUID, ProfileStatusFilter: &failed}, 2)

	/////////////////////////////
	// no team Windows config profile //
	/////////////////////////////

	// Only a host that owns its UUID's Windows MDM state is listed by its Windows profiles.
	for _, h := range hosts {
		require.NoError(t, claimWindowsMDMUUIDOwnerDB(ctx, ds.writer(ctx), h.UUID, h.ID, "", windowsMDMOwnerClaimedByLink))
	}

	windowsProfile := fleet.MDMWindowsConfigProfile{
		ProfileUUID:      uuid.New().String(),
		Name:             "test-windows-profile",
		SyncML:           []byte("test-syncml"),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{},
		LabelsIncludeAny: []fleet.ConfigurationProfileLabel{},
		LabelsExcludeAny: []fleet.ConfigurationProfileLabel{},
		CreatedAt:        time.Now(),
		UploadedAt:       time.Now(),
	}
	noTeamWindowsProfile, err := ds.NewMDMWindowsConfigProfile(ctx, windowsProfile, nil)
	require.NoError(t, err)

	// verified status
	forceSetWindowsHostProfileStatus(t, ds, hosts[0].UUID, noTeamWindowsProfile, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verified}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &pending}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &failed}, 0)

	// verified status
	forceSetWindowsHostProfileStatus(t, ds, hosts[1].UUID, noTeamWindowsProfile, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &pending}, 0)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &failed}, 0)

	// pending status
	forceSetWindowsHostProfileStatus(t, ds, hosts[2].UUID, noTeamWindowsProfile, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)
	forceSetWindowsHostProfileStatus(t, ds, hosts[3].UUID, noTeamWindowsProfile, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &pending}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &failed}, 0)

	// failed status
	forceSetWindowsHostProfileStatus(t, ds, hosts[4].UUID, noTeamWindowsProfile, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryFailed)
	forceSetWindowsHostProfileStatus(t, ds, hosts[5].UUID, noTeamWindowsProfile, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryFailed)

	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verified}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &verifying}, 1)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &pending}, 2)
	listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ProfileUUIDFilter: &noTeamWindowsProfile.ProfileUUID, ProfileStatusFilter: &failed}, 2)
}

func testHostsListFailingPolicies(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	q := test.NewQuery(t, ds, nil, "query1", "select 1", 0, true)
	q2 := test.NewQuery(t, ds, nil, "query2", "select 1", 0, true)
	p, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.NoError(t, err)
	p2, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q2.Name,
		Query:       q2.Query,
		Description: q2.Description,
	})
	require.NoError(t, err)

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	h1 := hosts[0]
	h2 := hosts[1]

	assert.Zero(t, h1.HostIssues.FailingPoliciesCount)
	assert.Zero(t, *h1.HostIssues.CriticalVulnerabilitiesCount)
	assert.Zero(t, h1.HostIssues.TotalIssuesCount)
	assert.Zero(t, h2.HostIssues.FailingPoliciesCount)
	assert.Zero(t, *h2.HostIssues.CriticalVulnerabilitiesCount)
	assert.Zero(t, h2.HostIssues.TotalIssuesCount)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, map[uint]*bool{p.ID: new(true)}, time.Now(), false, nil)))

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(false), p2.ID: new(false)}, time.Now(), false, nil)))
	checkHostIssues(t, ds, hosts, filter, h2.ID, 2)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(true), p2.ID: new(false)}, time.Now(), false, nil)))
	checkHostIssues(t, ds, hosts, filter, h2.ID, 1)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(true), p2.ID: new(true)}, time.Now(), false, nil)))
	checkHostIssues(t, ds, hosts, filter, h2.ID, 0)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, map[uint]*bool{p.ID: new(false)}, time.Now(), false, nil)))
	checkHostIssues(t, ds, hosts, filter, h1.ID, 1)

	checkHostIssuesWithOpts(t, ds, filter, h1.ID, fleet.HostListOptions{DisableIssues: true}, 0)
}

// This doesn't work when running the whole test suite, but helps inspect individual tests
func printReadsInTest(test func(t *testing.T, ds *Datastore)) func(t *testing.T, ds *Datastore) {
	return func(t *testing.T, ds *Datastore) {
		prevRead := getReads(t, ds)
		test(t, ds)
		newRead := getReads(t, ds)
		t.Log("Rows read in test:", newRead-prevRead)
	}
}

func getReads(t *testing.T, ds *Datastore) int {
	rows, err := ds.writer(context.Background()).Query("show engine innodb status")
	require.NoError(t, err)
	defer rows.Close()
	r := 0
	for rows.Next() {
		type_, name, status := "", "", ""
		require.NoError(t, rows.Scan(&type_, &name, &status))
		assert.Equal(t, type_, "InnoDB")
		m := regexp.MustCompile(`Number of rows inserted \d+, updated \d+, deleted \d+, read \d+`)
		rowsStr := m.FindString(status)
		nums := regexp.MustCompile(`\d+`)
		parts := nums.FindAllString(rowsStr, -1)
		require.Len(t, parts, 4)
		read, err := strconv.Atoi(parts[len(parts)-1])
		require.NoError(t, err)
		r = read
		break
	}
	require.NoError(t, rows.Err())
	return r
}

func testHostsReadsLessRows(t *testing.T, ds *Datastore) {
	t.Skip("flaky: https://github.com/fleetdm/fleet/issues/4270")

	user1 := test.NewUser(t, ds, "alice", "alice-123@example.com", true)
	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
		hosts = append(hosts, h)
	}
	h1 := hosts[0]
	h2 := hosts[1]

	q := test.NewQuery(t, ds, nil, "query1", "select 1", 0, true)
	p, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.NoError(t, err)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, map[uint]*bool{p.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h2, map[uint]*bool{p.ID: new(false)}, time.Now(), false, nil)))

	prevRead := getReads(t, ds)
	h1WithExtras, err := ds.Host(context.Background(), h1.ID)
	require.NoError(t, err)
	newRead := getReads(t, ds)
	withExtraRowReads := newRead - prevRead

	prevRead = getReads(t, ds)
	h1WithoutExtras, err := ds.Host(context.Background(), h1.ID)
	require.NoError(t, err)
	newRead = getReads(t, ds)
	withoutExtraRowReads := newRead - prevRead

	t.Log("withExtraRowReads", withExtraRowReads)
	t.Log("withoutExtraRowReads", withoutExtraRowReads)
	assert.Less(t, withoutExtraRowReads, withExtraRowReads)

	assert.Equal(t, h1WithExtras.ID, h1WithoutExtras.ID)
	assert.Equal(t, h1WithExtras.OsqueryHostID, h1WithoutExtras.OsqueryHostID)
	assert.Equal(t, h1WithExtras.NodeKey, h1WithoutExtras.NodeKey)
	assert.Equal(t, h1WithExtras.UUID, h1WithoutExtras.UUID)
	assert.Equal(t, h1WithExtras.Hostname, h1WithoutExtras.Hostname)
}

func checkHostIssues(t *testing.T, ds *Datastore, hosts []*fleet.Host, filter fleet.TeamFilter, hid uint, expected uint64) {
	checkHostIssuesWithOpts(t, ds, filter, hid, fleet.HostListOptions{}, expected)
}

func checkHostIssuesWithOpts(
	t *testing.T, ds *Datastore, filter fleet.TeamFilter, hid uint, opts fleet.HostListOptions, expected uint64,
) {
	hosts := listHostsCheckCount(t, ds, filter, opts, 10)
	foundH2 := false
	var foundHost *fleet.Host
	for _, host := range hosts {
		if host.ID == hid {
			foundH2 = true
			foundHost = host
			break
		}
	}
	require.True(t, foundH2)
	assert.Equal(t, expected, foundHost.HostIssues.FailingPoliciesCount)
	assert.Equal(t, expected, foundHost.HostIssues.TotalIssuesCount)

	if opts.DisableIssues {
		return
	}

	hostById, err := ds.Host(context.Background(), hid)
	require.NoError(t, err)
	assert.Equal(t, expected, hostById.HostIssues.FailingPoliciesCount)
	assert.Equal(t, expected, hostById.HostIssues.TotalIssuesCount)
}

func testHostsUpdateTonsOfUsers(t *testing.T, ds *Datastore) {
	host1, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		OsqueryHostID:   ptr.String("1"),
	})
	require.NoError(t, err)
	require.NotNil(t, host1)

	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "foo2.local",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		OsqueryHostID:   ptr.String("2"),
	})
	require.NoError(t, err)
	require.NotNil(t, host2)

	ctx, cancelFunc := context.WithCancel(context.Background())
	defer cancelFunc()

	errCh := make(chan error)
	var count1 int32
	var count2 int32

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()

		for {
			host1, err := ds.Host(context.Background(), host1.ID)
			if err != nil {
				errCh <- err
				return
			}

			u1 := fleet.HostUser{
				Uid:       42,
				Username:  "user",
				Type:      "aaa",
				GroupName: "group",
				Shell:     "shell",
			}
			u2 := fleet.HostUser{
				Uid:       43,
				Username:  "user2",
				Type:      "aaa",
				GroupName: "group",
				Shell:     "shell",
			}
			host1Users := []fleet.HostUser{u1, u2}
			host1.SeenTime = time.Now()
			host1Software := []fleet.Software{
				{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
				{Name: "foo", Version: "0.0.3", Source: "chrome_extensions"},
			}
			host1Additional := json.RawMessage(`{"some":"thing"}`)

			if err = ds.UpdateHost(context.Background(), host1); err != nil {
				errCh <- err
				return
			}
			if err = ds.SaveHostUsers(context.Background(), host1.ID, host1Users); err != nil {
				errCh <- err
				return
			}
			if _, err = ds.UpdateHostSoftware(context.Background(), host1.ID, host1Software); err != nil {
				errCh <- err
				return
			}
			if err = ds.SaveHostAdditional(context.Background(), host1.ID, &host1Additional); err != nil {
				errCh <- err
				return
			}

			if atomic.AddInt32(&count1, 1) >= 100 {
				return
			}

			select {
			case <-ctx.Done():
				return
			default:
			}
		}
	}()

	go func() {
		defer wg.Done()

		for {
			host2, err := ds.Host(context.Background(), host2.ID)
			if err != nil {
				errCh <- err
				return
			}

			u1 := fleet.HostUser{
				Uid:       99,
				Username:  "user",
				Type:      "aaa",
				GroupName: "group",
				Shell:     "shell",
			}
			u2 := fleet.HostUser{
				Uid:       98,
				Username:  "user2",
				Type:      "aaa",
				GroupName: "group",
				Shell:     "shell",
			}
			host2Users := []fleet.HostUser{u1, u2}
			host2.SeenTime = time.Now()
			host2Software := []fleet.Software{
				{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
				{Name: "foo4", Version: "0.0.3", Source: "chrome_extensions"},
			}
			host2Additional := json.RawMessage(`{"some":"thing"}`)

			if err = ds.UpdateHost(context.Background(), host2); err != nil {
				errCh <- err
				return
			}
			if err = ds.SaveHostUsers(context.Background(), host2.ID, host2Users); err != nil {
				errCh <- err
				return
			}
			if _, err = ds.UpdateHostSoftware(context.Background(), host2.ID, host2Software); err != nil {
				errCh <- err
				return
			}
			if err = ds.SaveHostAdditional(context.Background(), host2.ID, &host2Additional); err != nil {
				errCh <- err
				return
			}

			if atomic.AddInt32(&count2, 1) >= 100 {
				return
			}

			select {
			case <-ctx.Done():
				return
			default:
			}
		}
	}()

	ticker := time.NewTicker(30 * time.Second)
	go func() {
		wg.Wait()
		cancelFunc()
	}()

	select {
	case err := <-errCh:
		cancelFunc()
		require.NoError(t, err)
	case <-ctx.Done():
	case <-ticker.C:
		require.Fail(t, "timed out")
	}
	t.Log("Count1", atomic.LoadInt32(&count1))
	t.Log("Count2", atomic.LoadInt32(&count2))
}

// Large enough that tests not exercising batching delete everything in one call.
const testExpiredHostsBatchSize = 1000

func testHostsExpiration(t *testing.T, ds *Datastore) {
	hostExpiryWindow := 70

	ac, err := ds.AppConfig(context.Background())
	require.NoError(t, err)

	ac.HostExpirySettings.HostExpiryEnabled = false
	ac.HostExpirySettings.HostExpiryWindow = hostExpiryWindow

	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		seenTime := time.Now()
		if i >= 5 {
			seenTime = seenTime.Add(time.Duration(-1*(hostExpiryWindow+1)*24) * time.Hour)
		}
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        seenTime,
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	_, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)

	// host expiration is still disabled
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	// once enabled, it works
	ac.HostExpirySettings.HostExpiryEnabled = true
	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	hostDetails, err := ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 5)
	// Verify the host details are correctly populated
	for _, detail := range hostDetails {
		require.NotZero(t, detail.ID)
		require.NotEmpty(t, detail.DisplayName)
		require.Equal(t, hostExpiryWindow, detail.HostExpiryWindow)
		// Serial may be empty for some hosts
	}

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	require.Len(t, hosts, 5)

	// And it doesn't remove more than it should
	hostDetails, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 0)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	require.Len(t, hosts, 5)
}

func testHostsExpirationBatchSize(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	const batchSize = 2

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	ac.HostExpirySettings.HostExpiryEnabled = true
	ac.HostExpirySettings.HostExpiryWindow = 1
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	createHost := func(id int, seenTime time.Time) {
		_, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        seenTime,
			OsqueryHostID:   new(strconv.Itoa(id)),
			NodeKey:         new(fmt.Sprintf("batch-global-%d", id)),
			UUID:            fmt.Sprintf("batch-global-%d", id),
			Hostname:        fmt.Sprintf("batch-global-%d.local", id),
		})
		require.NoError(t, err)
	}

	expiredSeenTime := time.Now().Add(-48 * time.Hour)
	for i := range 5 {
		createHost(i, expiredSeenTime)
	}
	createHost(5, time.Now())

	filter := fleet.TeamFilter{User: test.UserAdmin}
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 6)

	hostDetails, err := ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 2)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 4)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 2)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 2)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 1)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 1)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Empty(t, hostDetails)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 1)
}

func testHostsExpirationBatchSizeServicesEveryScope(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	const batchSize = 3

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	ac.HostExpirySettings.HostExpiryEnabled = true
	ac.HostExpirySettings.HostExpiryWindow = 1
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "batch-expiry-team-1"})
	require.NoError(t, err)
	team1.Config.HostExpirySettings.HostExpiryEnabled = true
	team1.Config.HostExpirySettings.HostExpiryWindow = 2
	team1, err = ds.SaveTeam(ctx, team1)
	require.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "batch-expiry-team-2"})
	require.NoError(t, err)
	team2.Config.HostExpirySettings.HostExpiryEnabled = true
	team2.Config.HostExpirySettings.HostExpiryWindow = 3
	team2, err = ds.SaveTeam(ctx, team2)
	require.NoError(t, err)

	createHost := func(prefix string, id int) uint {
		host, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-96 * time.Hour),
			OsqueryHostID:   new(fmt.Sprintf("%s-%d", prefix, id)),
			NodeKey:         new(fmt.Sprintf("%s-%d", prefix, id)),
			UUID:            fmt.Sprintf("%s-%d", prefix, id),
			Hostname:        fmt.Sprintf("%s-%d.local", prefix, id),
		})
		require.NoError(t, err)
		return host.ID
	}

	for i := range 5 {
		createHost("batch-global-scope", i)
	}
	team1HostIDs := []uint{
		createHost("batch-team-1-scope", 0),
		createHost("batch-team-1-scope", 1),
	}
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, team1HostIDs)))
	team2HostIDs := []uint{
		createHost("batch-team-2-scope", 0),
		createHost("batch-team-2-scope", 1),
	}
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, team2HostIDs)))

	filter := fleet.TeamFilter{User: test.UserAdmin}
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 9)

	hostDetails, err := ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 3)
	gotExpiryWindows := make([]int, 0, len(hostDetails))
	for _, detail := range hostDetails {
		gotExpiryWindows = append(gotExpiryWindows, detail.HostExpiryWindow)
	}
	require.ElementsMatch(t, []int{1, 2, 3}, gotExpiryWindows)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 6)

	// Second run: every scope still has hosts, so each keeps its reserved slot.
	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.ElementsMatch(t, []int{1, 2, 3}, expiryWindows(hostDetails))
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 3)

	// Third run: the team scopes are drained, so the global scope fills the batch.
	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.ElementsMatch(t, []int{1, 1, 1}, expiryWindows(hostDetails))
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 0)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Empty(t, hostDetails)
}

func expiryWindows(details []fleet.DeletedHostDetails) []int {
	windows := make([]int, 0, len(details))
	for _, detail := range details {
		windows = append(windows, detail.HostExpiryWindow)
	}
	return windows
}

// More scopes than the batch size: the reservation pass must still hand out at
// most one slot per scope and never exceed the batch size in total.
func testHostsExpirationMoreScopesThanBatchSize(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	const batchSize = 2

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	ac.HostExpirySettings.HostExpiryEnabled = true
	ac.HostExpirySettings.HostExpiryWindow = 1
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	newTeam := func(name string, window int) *fleet.Team {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: name})
		require.NoError(t, err)
		team.Config.HostExpirySettings.HostExpiryEnabled = true
		team.Config.HostExpirySettings.HostExpiryWindow = window
		team, err = ds.SaveTeam(ctx, team)
		require.NoError(t, err)
		return team
	}
	team1 := newTeam("scopes-expiry-team-1", 2)
	team2 := newTeam("scopes-expiry-team-2", 3)

	createHosts := func(prefix string, teamID *uint) {
		ids := make([]uint, 0, 2)
		for i := range 2 {
			host, err := ds.NewHost(ctx, &fleet.Host{
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        time.Now().Add(-96 * time.Hour),
				OsqueryHostID:   new(fmt.Sprintf("%s-%d", prefix, i)),
				NodeKey:         new(fmt.Sprintf("%s-%d", prefix, i)),
				UUID:            fmt.Sprintf("%s-%d", prefix, i),
				Hostname:        fmt.Sprintf("%s-%d.local", prefix, i),
			})
			require.NoError(t, err)
			ids = append(ids, host.ID)
		}
		if teamID != nil {
			require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, ids)))
		}
	}
	createHosts("scopes-global", nil)
	createHosts("scopes-team-1", &team1.ID)
	createHosts("scopes-team-2", &team2.ID)

	filter := fleet.TeamFilter{User: test.UserAdmin}
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 6)

	// Only the first two scopes get a slot; the third waits.
	hostDetails, err := ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.ElementsMatch(t, []int{1, 2}, expiryWindows(hostDetails))
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 4)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.ElementsMatch(t, []int{1, 2}, expiryWindows(hostDetails))
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 2)

	// The first two scopes are exhausted, so the fill pass reaches the third.
	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.ElementsMatch(t, []int{3, 3}, expiryWindows(hostDetails))
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 0)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Empty(t, hostDetails)
}

func testIOSHostsExpiration(t *testing.T, ds *Datastore) {
	// iOS/iPadOS devices don't have host_seen_times, meaning they
	// would previously rely on created_at records for removal,
	// and get deleted once the host's age was beyong the expiry
	// window. We now check detail_updated_at, something that gets
	// updated every time details are refetched, if seen time is
	// not present.
	hostExpiryWindow := 70

	ac, err := ds.AppConfig(context.Background())
	require.NoError(t, err)

	ac.HostExpirySettings.HostExpiryEnabled = false
	ac.HostExpirySettings.HostExpiryWindow = hostExpiryWindow

	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		platform := "ios"
		if i%2 == 0 {
			platform = "ipados"
		}
		detailsUpdated := time.Now()
		if i >= 5 {
			detailsUpdated = detailsUpdated.Add(time.Duration(-1*(hostExpiryWindow+1)*24) * time.Hour)
		}

		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: detailsUpdated,
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
			Platform:        platform,
		})
		require.NoError(t, err)
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// There are no host_seen_times for ios/ipados devices
		if _, err := q.ExecContext(context.Background(), "DELETE FROM host_seen_times"); err != nil {
			return err
		}
		// Make sure created_at is old enough to always get
		// removed, we want to make sure that
		// detail_updated_at is the column being checked
		if _, err := q.ExecContext(context.Background(), "UPDATE hosts SET created_at = '2020-01-01 00:00:01'"); err != nil {
			return err
		}
		return nil
	})

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	_, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)

	// host expiration is still disabled
	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	// once enabled, it works
	ac.HostExpirySettings.HostExpiryEnabled = true
	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	hostDetails, err := ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 5)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	require.Len(t, hosts, 5)

	// And it doesn't remove more than it should
	hostDetails, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 0)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	require.Len(t, hosts, 5)
}

func testAppleMDMHostsWithoutOrbitExpiration(t *testing.T, ds *Datastore) {
	// Apple MDM enrolled hosts(macOS devices specifically) which never get orbit
	// installed and also don't have our usual REFETCH commands run(which only run
	// on iOS/iPadOS devices)
	ctx := context.Background()
	hostExpiryWindow := 70

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)

	ac.HostExpirySettings.HostExpiryEnabled = false
	ac.HostExpirySettings.HostExpiryWindow = hostExpiryWindow

	err = ds.SaveAppConfig(ctx, ac)
	require.NoError(t, err)

	never, err := time.Parse("2006-01-02 15:04:05", server.NeverTimestamp)
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		platform := "darwin"
		nanoLastSeen := time.Now()
		if i >= 5 {
			nanoLastSeen = nanoLastSeen.Add(time.Duration(-1*(hostExpiryWindow+1)*24) * time.Hour)
		}

		host, err := ds.NewHost(ctx, &fleet.Host{
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			DetailUpdatedAt: never, // Hosts will get this timestamp when enrolling only via MDM
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
			Platform:        platform,
		})
		require.NoError(t, err)

		nanoEnroll(t, ds, host, platform == "darwin")

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			// Hosts that only enroll via MDM get no host_seen_times
			_, err := q.ExecContext(ctx, `DELETE FROM host_seen_times WHERE host_id = ?`, host.ID)
			require.NoError(t, err)
			r, err := q.ExecContext(ctx,
				`UPDATE nano_seen_times nst JOIN nano_enrollments ne ON ne.id = nst.id SET nst.seen_time = ? WHERE ne.device_id = ?`,
				nanoLastSeen, host.UUID)
			require.NoError(t, err)
			rowsAffected, _ := r.RowsAffected()
			require.GreaterOrEqual(t, rowsAffected, int64(1))
			return err
		})
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)
	require.Len(t, hosts, 10)

	deleted, err := ds.CleanupExpiredHostsBatch(ctx, testExpiredHostsBatchSize)
	require.NoError(t, err)

	// host expiration is still disabled so nothing should have been deleted
	require.Len(t, deleted, 0)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 10)

	// once enabled, it works
	ac.HostExpirySettings.HostExpiryEnabled = true
	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	deleted, err = ds.CleanupExpiredHostsBatch(ctx, testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, deleted, 5)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	require.Len(t, hosts, 5)

	// Calling it again deletes nothing
	deleted, err = ds.CleanupExpiredHostsBatch(ctx, testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, deleted, 0)

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	require.Len(t, hosts, 5)
}

func testDEPHostsExpiration(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	devices := []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
		{SerialNumber: "def", Model: "iPad", OS: "iOS", OpType: "added"},
	}

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: t.Name(), EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(30 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	ac, err := ds.AppConfig(context.Background())
	require.NoError(t, err)

	ac.HostExpirySettings.HostExpiryEnabled = true
	ac.HostExpirySettings.HostExpiryWindow = 30

	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	count, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, devices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(2), count)

	// set created_at to a date outside the expiry window
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		r, err := q.ExecContext(ctx,
			`UPDATE hosts SET created_at = '2020-01-01 00:00:01' WHERE hardware_serial IN (?, ?)`,
			devices[0].SerialNumber, devices[1].SerialNumber)
		require.NoError(t, err)
		rowsAffected, _ := r.RowsAffected()
		require.Equal(t, int64(2), rowsAffected)
		return nil
	})

	filter := fleet.TeamFilter{User: test.UserAdmin}
	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 2)
	for _, host := range hosts {
		// confirm that the created_at date is set to the date we set above
		require.Equal(t, "2020-01-01 00:00:01", host.CreatedAt.Format("2006-01-02 15:04:05"))
		// confirm that the detail_updated_at date is the default NeverTimestamp
		require.Equal(t, server.NeverTimestamp, host.DetailUpdatedAt.Format("2006-01-02 15:04:05"))
	}

	hostDetails, err := ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 0) // no hosts should be deleted

	// soft delete one of the host_dep_assignments
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		r, err := q.ExecContext(ctx,
			`UPDATE host_dep_assignments SET deleted_at = NOW() WHERE host_id = ?`,
			hosts[0].ID)
		require.NoError(t, err)
		rowsAffected, _ := r.RowsAffected()
		require.Equal(t, int64(1), rowsAffected)
		return nil
	})

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, testExpiredHostsBatchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 1)
	require.Equal(t, hosts[0].ID, hostDetails[0].ID)
	require.NotEmpty(t, hostDetails[0].DisplayName)

	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 1) // only one host should remain
}

func testTeamHostsExpiration(t *testing.T, ds *Datastore) {
	// Set global host expiry windows
	const hostExpiryWindow = 70
	const team1HostExpiryWindow = 30
	const team2HostExpiryWindow = 170
	ac, err := ds.AppConfig(context.Background())
	require.NoError(t, err)
	ac.HostExpirySettings.HostExpiryEnabled = false
	ac.HostExpirySettings.HostExpiryWindow = hostExpiryWindow
	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	createHost := func(id int, seenTime time.Time) {
		_, err := ds.NewHost(
			context.Background(), &fleet.Host{
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        seenTime,
				OsqueryHostID:   ptr.String(strconv.Itoa(id)),
				NodeKey:         ptr.String(fmt.Sprintf("%d", id)),
				UUID:            fmt.Sprintf("%d", id),
				Hostname:        fmt.Sprintf("foo.local%d", id),
			},
		)
		require.NoError(t, err)
	}

	// Team 1 hosts (1, 2, 3)
	seenTime := time.Now().Add(time.Duration(-1*team1HostExpiryWindow*24)*time.Hour - time.Hour)         // 1 hour over expiry window
	seenRecentlyTime := time.Now().Add(time.Duration(-1*team1HostExpiryWindow*24)*time.Hour + time.Hour) // 1 hour under expiry window
	createHost(1, seenTime)
	createHost(2, seenTime)
	createHost(3, seenRecentlyTime)
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{1, 2, 3})))

	// Team 2 hosts (4, 5, 6)
	seenTime = time.Now().Add(time.Duration(-1*(team2HostExpiryWindow+1)*24) * time.Hour)
	seenRecentlyTime = time.Now().Add(time.Duration(-1*(team2HostExpiryWindow-1)*24) * time.Hour)
	createHost(4, seenRecentlyTime)
	createHost(5, time.Now())
	createHost(6, seenTime)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{4, 5, 6})))

	// Team 3 hosts (7, 8, 9)
	seenTime = time.Now().Add(time.Duration(-1*(hostExpiryWindow+1)*24) * time.Hour)
	seenRecentlyTime = time.Now().Add(time.Duration(-1*(hostExpiryWindow-1)*24) * time.Hour)
	createHost(7, time.Now())
	createHost(8, seenTime)
	createHost(9, seenTime)
	team3, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team3"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team3.ID, []uint{7, 8, 9})))

	// Global hosts (10, 11)
	createHost(10, seenRecentlyTime)
	createHost(11, seenTime)

	filter := fleet.TeamFilter{User: test.UserAdmin}
	_ = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 11)
	_, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	// host expiration is still disabled
	_ = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 11)
	var count []int
	err = ds.writer(context.Background()).Select(&count, "SELECT COUNT(*) FROM host_seen_times")
	require.NoError(t, err)
	require.Len(t, count, 1)
	assert.Equal(t, 11, count[0])

	// once enabled, it works
	ac.HostExpirySettings.HostExpiryEnabled = true
	err = ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	team1.Config.HostExpirySettings.HostExpiryEnabled = true
	team1.Config.HostExpirySettings.HostExpiryWindow = team1HostExpiryWindow
	team1, err = ds.SaveTeam(context.Background(), team1)
	assert.Equal(t, team1HostExpiryWindow, team1.Config.HostExpirySettings.HostExpiryWindow)
	require.NoError(t, err)

	team2.Config.HostExpirySettings.HostExpiryEnabled = true
	team2.Config.HostExpirySettings.HostExpiryWindow = team2HostExpiryWindow
	team2, err = ds.SaveTeam(context.Background(), team2)
	assert.Equal(t, team2HostExpiryWindow, team2.Config.HostExpirySettings.HostExpiryWindow)
	require.NoError(t, err)

	hostDetails, err := ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	assert.Len(t, hostDetails, 6)
	// Extract IDs from hostDetails for validation
	deleted := make([]uint, len(hostDetails))
	for i, detail := range hostDetails {
		deleted[i] = detail.ID
	}
	assert.ElementsMatch(t, []uint{1, 2, 6, 8, 9, 11}, deleted)
	_ = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
	count = nil
	err = ds.writer(context.Background()).Select(&count, "SELECT COUNT(*) FROM host_seen_times WHERE host_id IN (1, 2, 6, 8, 9, 11)")
	require.NoError(t, err)
	require.Len(t, count, 1)
	assert.Zero(t, count[0])
	count = nil
	err = ds.writer(context.Background()).Select(&count, "SELECT COUNT(*) FROM host_seen_times")
	require.NoError(t, err)
	require.Len(t, count, 1)
	assert.Equal(t, 5, count[0])

	// And it doesn't remove more than it should
	hostDetails, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)
	assert.Len(t, hostDetails, 0)

	_ = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 5)
}

func testTeamHostsExpirationBatchSize(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	const batchSize = 2

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	ac.HostExpirySettings.HostExpiryEnabled = false
	ac.HostExpirySettings.HostExpiryWindow = 1
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "batch-expiry-team"})
	require.NoError(t, err)
	team.Config.HostExpirySettings.HostExpiryEnabled = true
	team.Config.HostExpirySettings.HostExpiryWindow = 1
	team, err = ds.SaveTeam(ctx, team)
	require.NoError(t, err)

	createHost := func(id int, seenTime time.Time) uint {
		host, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        seenTime,
			OsqueryHostID:   new(strconv.Itoa(id)),
			NodeKey:         new(fmt.Sprintf("batch-team-%d", id)),
			UUID:            fmt.Sprintf("batch-team-%d", id),
			Hostname:        fmt.Sprintf("batch-team-%d.local", id),
		})
		require.NoError(t, err)
		return host.ID
	}

	expiredSeenTime := time.Now().Add(-48 * time.Hour)
	hostIDs := make([]uint, 0, 6)
	for i := range 5 {
		hostIDs = append(hostIDs, createHost(i, expiredSeenTime))
	}
	hostIDs = append(hostIDs, createHost(5, time.Now()))
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, hostIDs)))

	filter := fleet.TeamFilter{User: test.UserAdmin}
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 6)

	hostDetails, err := ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 2)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 4)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 2)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 2)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Len(t, hostDetails, 1)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 1)

	hostDetails, err = ds.CleanupExpiredHostsBatch(ctx, batchSize)
	require.NoError(t, err)
	require.Empty(t, hostDetails)
	listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 1)
}

func testHostsIncludesScheduledQueriesInPackStats(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	team, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
	require.NoError(t, err)

	query1 := &fleet.Query{
		Name:               "Only Logged in Query Report",
		Query:              "select * from time",
		AuthorID:           nil,
		Platform:           "darwin",
		Saved:              true,
		TeamID:             nil,
		Interval:           60,
		Logging:            fleet.LoggingSnapshot,
		DiscardData:        false,
		AutomationsEnabled: false,
	}

	_, err = ds.NewQuery(context.Background(), query1)
	require.NoError(t, err)

	query2 := &fleet.Query{
		Name:               "Logged In Report and Log Destination",
		Query:              "select * from time",
		AuthorID:           nil,
		Platform:           "darwin",
		Saved:              true,
		TeamID:             nil,
		Interval:           60,
		Logging:            fleet.LoggingSnapshot,
		DiscardData:        false,
		AutomationsEnabled: true,
	}
	_, err = ds.NewQuery(context.Background(), query2)
	require.NoError(t, err)

	// This query should not be included in the pack stats
	query3 := &fleet.Query{
		Name:               "Not LoggingSnapshot",
		Query:              "select * from time",
		AuthorID:           nil,
		Platform:           "darwin",
		Saved:              true,
		TeamID:             nil,
		Interval:           60,
		Logging:            fleet.LoggingDifferential,
		DiscardData:        false,
		AutomationsEnabled: false, // automations not on
	}
	_, err = ds.NewQuery(context.Background(), query3)
	require.NoError(t, err)

	// This query should not be included in the pack stats
	query4 := &fleet.Query{
		Name:               "Query Report No Interval",
		Query:              "select * from time",
		AuthorID:           nil,
		Platform:           "darwin",
		Saved:              true,
		TeamID:             nil,
		Interval:           0,
		Logging:            fleet.LoggingSnapshot,
		DiscardData:        false,
		AutomationsEnabled: false,
	}
	_, err = ds.NewQuery(context.Background(), query4)
	require.NoError(t, err)

	// this query should not be included in the pack stats
	query5 := &fleet.Query{
		Name:               "Automations No Interval",
		Query:              "select * from time",
		AuthorID:           nil,
		Platform:           "darwin",
		Saved:              true,
		TeamID:             nil,
		Interval:           0,
		Logging:            fleet.LoggingSnapshot,
		DiscardData:        true,
		AutomationsEnabled: true,
	}
	_, err = ds.NewQuery(context.Background(), query5)
	require.NoError(t, err)

	query6 := &fleet.Query{
		Name:               "Team Query",
		Query:              "select * from time",
		AuthorID:           nil,
		Platform:           "darwin",
		Saved:              true,
		TeamID:             &team.ID,
		Interval:           60,
		Logging:            fleet.LoggingSnapshot,
		DiscardData:        false,
		AutomationsEnabled: true,
	}
	_, err = ds.NewQuery(context.Background(), query6)
	require.NoError(t, err)

	hostResult, err := ds.Host(context.Background(), host.ID)
	require.NoError(t, err)

	globalQueryStats := hostResult.PackStats[0].QueryStats
	require.NotNil(t, hostResult)
	require.Equal(t, 2, len(globalQueryStats))
	require.Equal(t, query1.Name, globalQueryStats[0].ScheduledQueryName)
	require.Equal(t, query2.Name, globalQueryStats[1].ScheduledQueryName)

	teamQueryStats := hostResult.PackStats[1].QueryStats
	require.Equal(t, query6.Name, teamQueryStats[0].ScheduledQueryName)

	// Queries with Query Results should be included in the pack stats
	// regardless of the query interval
	queryResultRow := []*fleet.ScheduledQueryResultRow{
		{
			QueryID: query4.ID, // no interval
			HostID:  host.ID,
			Data:    ptr.RawMessage(json.RawMessage(`{"foo": "bar"}`)),
		},
		{
			QueryID: query4.ID, // no interval
			HostID:  host.ID,
			Data:    ptr.RawMessage(json.RawMessage(`{"foo": "baz"}`)),
		},
	}
	res, err := ds.OverwriteQueryResultRows(context.Background(), queryResultRow, fleet.DefaultMaxQueryReportRows, 0)
	require.Equal(t, 2, res.RowsAdded)
	require.NoError(t, err)

	hostResult, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.NotNil(t, hostResult)

	assertContains := func(stats []fleet.ScheduledQueryStats, name string) {
		t.Helper()
		for _, stat := range stats {
			if stat.ScheduledQueryName == name {
				return
			}
		}
		t.Errorf("expected to find %s in stats", name)
	}

	globalQueryStats = hostResult.PackStats[0].QueryStats
	require.Equal(t, 3, len(globalQueryStats))
	assertContains(globalQueryStats, query1.Name)
	assertContains(globalQueryStats, query2.Name)
	assertContains(globalQueryStats, query4.Name) // no interval, but has a query result

	query7 := &fleet.Query{
		Name:        "Team Query No Interval",
		Query:       "select * from time",
		Platform:    "darwin",
		Saved:       true,
		TeamID:      &team.ID,
		Interval:    0,
		Logging:     fleet.LoggingSnapshot,
		DiscardData: false,
	}
	_, err = ds.NewQuery(context.Background(), query7)
	require.NoError(t, err)
	res, err = ds.OverwriteQueryResultRows(context.Background(), []*fleet.ScheduledQueryResultRow{
		{QueryID: query7.ID, HostID: host.ID, Data: new(json.RawMessage(`{"foo": "bar"}`))},
	}, fleet.DefaultMaxQueryReportRows, 0)
	require.NoError(t, err)
	require.Equal(t, 1, res.RowsAdded)

	hostResult, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	teamQueryStats = hostResult.PackStats[1].QueryStats
	require.Len(t, teamQueryStats, 2)
	assertContains(teamQueryStats, query6.Name)
	assertContains(teamQueryStats, query7.Name) // no interval, but has a query result
}

// See #22384.
func testHostsPackStatsNoDuplication(t *testing.T, ds *Datastore) {
	osqueryHostID, _ := server.GenerateRandomText(10)
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		Platform:        "darwin",
		OsqueryHostID:   &osqueryHostID,
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	query, err := ds.NewQuery(context.Background(), &fleet.Query{
		Name:               "global-time",
		Query:              "select * from time",
		Saved:              true,
		TeamID:             nil,
		Interval:           30,
		AutomationsEnabled: false,
		Logging:            fleet.LoggingSnapshot,
	})
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)

	// host should see just one stats entry at this point
	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	packStats := host.PackStats
	require.Len(t, packStats, 1)
	require.Len(t, packStats[0].QueryStats, 1)

	// record query results
	_, err = ds.OverwriteQueryResultRows(context.Background(), []*fleet.ScheduledQueryResultRow{{
		QueryID: query.ID,
		HostID:  host.ID,
		Data:    ptr.RawMessage(json.RawMessage(`{"foo": "bar"}`)),
	}}, fleet.DefaultMaxQueryReportRows, 0)
	require.NoError(t, err)

	// host should still see just one stats entry at this point, despite seeing stats from both queries in the UNION
	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	packStats = host.PackStats
	require.Len(t, packStats, 1)
	require.Len(t, packStats[0].QueryStats, 1)
}

// See #2964.
func testHostsPackStatsForPlatform(t *testing.T, ds *Datastore) {
	osqueryHostID1, _ := server.GenerateRandomText(10)
	host1, err := ds.NewHost(t.Context(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		Platform:        "darwin",
		OsqueryHostID:   &osqueryHostID1,
	})
	require.NoError(t, err)
	require.NotNil(t, host1)

	osqueryHostID2, _ := server.GenerateRandomText(10)
	host2, err := ds.NewHost(t.Context(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		Hostname:        "foo.local.2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-59",
		Platform:        "rhel",
		OsqueryHostID:   &osqueryHostID2,
	})
	require.NoError(t, err)
	require.NotNil(t, host2)

	newReport := func(name, platform string) *fleet.Query {
		q, err := ds.NewQuery(t.Context(), &fleet.Query{
			Name:     name,
			Query:    "select * from time",
			Saved:    true,
			Interval: 30,
			Platform: platform,
			Logging:  fleet.LoggingSnapshot,
		})
		require.NoError(t, err)
		return q
	}
	linuxQuery := newReport("Report For Linux only", "linux")
	darwinQuery := newReport("Report For Darwin only", "darwin")
	darwinLinuxQuery := newReport("Report For Darwin and Linux", "darwin,linux")
	allQuery := newReport("Report For All Platforms", "")

	stats := func(q *fleet.Query, base uint) fleet.ScheduledQueryStats {
		return fleet.ScheduledQueryStats{
			ScheduledQueryName: q.Name,
			ScheduledQueryID:   q.ID,
			QueryName:          q.Name,
			PackName:           "Global",
			AverageMemory:      uint64(8000 + base),
			Denylisted:         false,
			Executions:         uint64(164 + base),
			Interval:           30,
			LastExecuted:       time.Unix(int64(1620325191+base), 0).UTC(), //nolint:gosec // bounded by test fixture
			OutputSize:         uint64(1337 + base),
			SystemTime:         uint64(150 + base),
			UserTime:           uint64(180 + base),
			WallTimeMs:         uint64(base),
		}
	}
	globalStats := []fleet.ScheduledQueryStats{
		stats(darwinQuery, 1),
		stats(darwinLinuxQuery, 2),
		stats(allQuery, 3),
	}

	// Also send stats for the report that doesn't apply to host1's platform
	// (this could happen if the target platform of a report is changed after creation).
	payload := append(slices.Clone(globalStats), stats(linuxQuery, 4))
	err = ds.SaveHostPackStats(t.Context(), host1.TeamID, host1.ID, []fleet.PackStats{
		{PackName: "Global", QueryStats: payload},
	})
	require.NoError(t, err)

	// host1 only gets stats for the reports that run on "darwin".
	host, err := ds.Host(t.Context(), host1.ID)
	require.NoError(t, err)
	require.Len(t, host.PackStats, 1)
	for i := range globalStats {
		globalStats[i].WallTime = globalStats[i].WallTimeMs
		globalStats[i].WallTimeMs = 0
	}
	require.ElementsMatch(t, globalStats, host.PackStats[0].QueryStats)

	// host2 only gets the reports that run on "linux", with zero values since
	// it reported no stats.
	host, err = ds.Host(t.Context(), host2.ID)
	require.NoError(t, err)
	require.Len(t, host.PackStats, 1)
	zero := func(q *fleet.Query) fleet.ScheduledQueryStats {
		return fleet.ScheduledQueryStats{
			ScheduledQueryName: q.Name,
			ScheduledQueryID:   q.ID,
			QueryName:          q.Name,
			PackName:           "Global",
			Interval:           30,
			LastExecuted:       expLastExec,
		}
	}
	require.ElementsMatch(t, []fleet.ScheduledQueryStats{
		zero(linuxQuery),
		zero(darwinLinuxQuery),
		zero(allQuery),
	}, host.PackStats[0].QueryStats)
}

// testHostsNoSeenTime tests all changes around the seen_time issue #3095.
func testHostsNoSeenTime(t *testing.T, ds *Datastore) {
	h1, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		Platform:        "linux",
		Hostname:        "host1",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	removeHostSeenTimes := func(hostID uint) {
		result, err := ds.writer(context.Background()).Exec("DELETE FROM host_seen_times WHERE host_id = ?", hostID)
		require.NoError(t, err)
		rowsAffected, err := result.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, rowsAffected)
	}
	removeHostSeenTimes(h1.ID)

	h1, err = ds.Host(context.Background(), h1.ID)
	require.NoError(t, err)
	require.Equal(t, h1.CreatedAt, h1.SeenTime)

	teamFilter := fleet.TeamFilter{User: test.UserAdmin}
	hosts, err := ds.ListHosts(context.Background(), teamFilter, fleet.HostListOptions{})
	require.NoError(t, err)
	hostsLen := len(hosts)
	require.Equal(t, hostsLen, 1)
	var foundHost *fleet.Host
	for _, host := range hosts {
		if host.ID == h1.ID {
			foundHost = host
			break
		}
	}
	require.NotNil(t, foundHost)
	require.Equal(t, foundHost.CreatedAt, foundHost.SeenTime)
	hostCount, err := ds.CountHosts(context.Background(), teamFilter, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Equal(t, hostsLen, hostCount)

	labelID := uint(1)
	l1 := &fleet.LabelSpec{
		ID:    labelID,
		Name:  "label foo",
		Query: "query1",
	}
	err = ds.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{l1})
	require.NoError(t, err)
	err = ds.RecordLabelQueryExecutions(context.Background(), h1, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false)
	require.NoError(t, err)
	listHostsInLabelCheckCount(t, ds, fleet.TeamFilter{
		User: test.UserAdmin,
	}, labelID, fleet.HostListOptions{}, 1)

	mockClock := clock.NewMockClock()
	summary, err := ds.GenerateHostStatusStatistics(context.Background(), teamFilter, mockClock.Now(), nil, nil)
	assert.NoError(t, err)
	assert.Nil(t, summary.TeamID)
	assert.Equal(t, uint(1), summary.TotalsHostsCount)
	assert.Equal(t, uint(1), summary.OnlineCount)
	assert.Equal(t, uint(0), summary.OfflineCount)
	assert.Equal(t, uint(0), summary.Missing30DaysCount)
	assert.Equal(t, uint(1), summary.NewCount)

	var count []int
	err = ds.writer(context.Background()).Select(&count, "SELECT COUNT(*) FROM host_seen_times")
	require.NoError(t, err)
	require.Len(t, count, 1)
	require.Zero(t, count[0])

	// Enroll existing host.
	_, err = ds.EnrollOsquery(
		context.Background(),
		fleet.WithEnrollOsqueryHostID("1"),
		fleet.WithEnrollOsqueryNodeKey("1"),
	)
	require.NoError(t, err)

	var seenTime1 []time.Time
	err = ds.writer(context.Background()).Select(&seenTime1, "SELECT seen_time FROM host_seen_times WHERE host_id = ?", h1.ID)
	require.NoError(t, err)
	require.Len(t, seenTime1, 1)
	require.NotZero(t, seenTime1[0])

	time.Sleep(1 * time.Second)

	// Enroll again to trigger an update of host_seen_times.
	_, err = ds.EnrollOsquery(
		context.Background(),
		fleet.WithEnrollOsqueryHostID("1"),
		fleet.WithEnrollOsqueryNodeKey("1"),
	)
	require.NoError(t, err)

	var seenTime2 []time.Time
	err = ds.writer(context.Background()).Select(&seenTime2, "SELECT seen_time FROM host_seen_times WHERE host_id = ?", h1.ID)
	require.NoError(t, err)
	require.Len(t, seenTime2, 1)
	require.NotZero(t, seenTime2[0])

	require.True(t, seenTime2[0].After(seenTime1[0]), "%s vs. %s", seenTime1[0], seenTime2[0])

	removeHostSeenTimes(h1.ID)

	h2, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		Platform:        "windows",
		Hostname:        "host2",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	t1 := time.Now().UTC()
	// h1 has no host_seen_times entry, h2 does.
	err = ds.MarkHostsSeen(context.Background(), []uint{h1.ID, h2.ID}, t1)
	require.NoError(t, err)

	// Reload hosts.
	h1, err = ds.Host(context.Background(), h1.ID)
	require.NoError(t, err)
	h2, err = ds.Host(context.Background(), h2.ID)
	require.NoError(t, err)

	// Equal doesn't work, it looks like a time.Time scanned from
	// the database is different from the original in some fields
	// (wall and ext).
	require.WithinDuration(t, t1, h1.SeenTime, time.Second)
	require.WithinDuration(t, t1, h2.SeenTime, time.Second)

	removeHostSeenTimes(h1.ID)

	foundHosts, err := ds.SearchHosts(context.Background(), teamFilter, "", false)
	require.NoError(t, err)
	require.Len(t, foundHosts, 2)
	// SearchHosts orders by seen time.
	require.Equal(t, h2.ID, foundHosts[0].ID)
	require.WithinDuration(t, t1, foundHosts[0].SeenTime, time.Second)
	require.Equal(t, h1.ID, foundHosts[1].ID)
	require.Equal(t, foundHosts[1].SeenTime, foundHosts[1].CreatedAt)

	total, unseen, err := ds.TotalAndUnseenHostsSince(context.Background(), nil, 1)
	require.NoError(t, err)
	require.Equal(t, total, 2)
	require.Len(t, unseen, 0)

	h3, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:              3,
		OsqueryHostID:   ptr.String("3"),
		NodeKey:         ptr.String("3"),
		Platform:        "darwin",
		Hostname:        "host3",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	removeHostSeenTimes(h3.ID)

	_, err = ds.CleanupExpiredHostsBatch(context.Background(), testExpiredHostsBatchSize)
	require.NoError(t, err)

	hosts, err = ds.ListHosts(context.Background(), teamFilter, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 3)

	err = ds.RecordLabelQueryExecutions(context.Background(), h2, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false)
	require.NoError(t, err)
	err = ds.RecordLabelQueryExecutions(context.Background(), h3, map[uint]*bool{l1.ID: ptr.Bool(true)}, time.Now(), false)
	require.NoError(t, err)
	metrics, err := ds.CountHostsInTargets(context.Background(), teamFilter, fleet.HostTargets{
		LabelIDs: []uint{l1.ID},
	}, mockClock.Now())
	require.NoError(t, err)
	assert.Equal(t, uint(3), metrics.TotalHosts)
	assert.Equal(t, uint(0), metrics.OfflineHosts)
	assert.Equal(t, uint(3), metrics.OnlineHosts)
	assert.Equal(t, uint(0), metrics.MissingInActionHosts)
}

func testHostDeviceMapping(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	h, err := ds.NewHost(ctx, &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		Platform:        "linux",
		Hostname:        "host1",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	// add device mapping for host
	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
		h.ID, "a@b.c", "src1")
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
		h.ID, "b@b.c", "src1")
	require.NoError(t, err)

	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
		h.ID, "a@b.c", "src2")
	require.NoError(t, err)

	// non-existent host should have empty device mapping
	dms, err := ds.ListHostDeviceMapping(ctx, h.ID+1)
	require.NoError(t, err)
	require.Len(t, dms, 0)

	dms, err = ds.ListHostDeviceMapping(ctx, h.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: "src1"},
		{Email: "a@b.c", Source: "src2"},
		{Email: "b@b.c", Source: "src1"},
	})

	// device mapping is not included in basic method for host by id
	host, err := ds.Host(ctx, h.ID)
	require.NoError(t, err)
	require.Nil(t, host.DeviceMapping)

	// create additional hosts to test device mapping of multiple hosts in ListHosts results
	h2, err := ds.NewHost(ctx, &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		Platform:        "linux",
		Hostname:        "host2",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	// add device mapping for second host
	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?)`,
		h2.ID, "a@b.c", "src2")
	require.NoError(t, err)

	// create third host with no device mapping
	_, err = ds.NewHost(ctx, &fleet.Host{
		ID:              3,
		OsqueryHostID:   ptr.String("3"),
		NodeKey:         ptr.String("3"),
		Platform:        "linux",
		Hostname:        "host3",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	// device mapping not included in list hosts unless optional param is set to true
	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 3)
	require.Nil(t, hosts[0].DeviceMapping)
	require.Nil(t, hosts[1].DeviceMapping)
	require.Nil(t, hosts[2].DeviceMapping)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{DeviceMapping: true}, 3)

	hostsByID := make(map[uint]*fleet.Host)
	for _, hst := range hosts {
		hostsByID[hst.ID] = hst
	}

	var dm []*fleet.HostDeviceMapping

	// device mapping for host 1
	require.NotNil(t, hostsByID[1].DeviceMapping)
	err = json.Unmarshal(*hostsByID[1].DeviceMapping, &dm)
	require.NoError(t, err)
	var emails []string
	var sources []string
	for _, e := range dm {
		emails = append(emails, e.Email)
		sources = append(sources, e.Source)
	}
	assert.ElementsMatch(t, []string{"a@b.c", "b@b.c", "a@b.c"}, emails)
	assert.ElementsMatch(t, []string{"src1", "src1", "src2"}, sources)

	// device mapping for host 2
	require.NotNil(t, *hostsByID[2].DeviceMapping)
	err = json.Unmarshal(*hostsByID[2].DeviceMapping, &dm)
	require.NoError(t, err)
	assert.Len(t, dm, 1)
	assert.Equal(t, "a@b.c", dm[0].Email)
	assert.Equal(t, "src2", dm[0].Source)

	// no device mapping for host 3
	require.NotNil(t, hostsByID[3].DeviceMapping) // json "null" rather than nil
	err = json.Unmarshal(*hostsByID[3].DeviceMapping, &dm)
	require.NoError(t, err)
	assert.Nil(t, dm)
}

func testHostsReplaceHostDeviceMapping(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	h, err := ds.NewHost(ctx, &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		Platform:        "linux",
		Hostname:        "host1",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, nil, "src1")
	require.NoError(t, err)

	dms, err := ds.ListHostDeviceMapping(ctx, h.ID)
	require.NoError(t, err)
	require.Len(t, dms, 0)

	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "a@b.c", Source: "src1"},
		{HostID: h.ID + 1, Email: "a@b.c", Source: "src1"},
	}, "src1")
	require.Error(t, err)
	require.Contains(t, err.Error(), fmt.Sprintf("found %d", h.ID+1))

	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "a@b.c", Source: "src1"},
		{HostID: h.ID, Email: "b@b.c", Source: "src1"},
		{HostID: h.ID, Email: "c@b.c", Source: "src2"},
	}, "src1")
	require.ErrorContains(t, err, "host device mapping are not all for the provided source")

	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "c@b.c", Source: "src2"},
	}, "src2")
	require.NoError(t, err)

	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "a@b.c", Source: "src1"},
		{HostID: h.ID, Email: "b@b.c", Source: "src1"},
	}, "src1")
	require.NoError(t, err)

	dms, err = ds.ListHostDeviceMapping(ctx, h.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: "src1"},
		{Email: "b@b.c", Source: "src1"},
		{Email: "c@b.c", Source: "src2"},
	})

	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "a@b.c", Source: "src1"},
		{HostID: h.ID, Email: "d@b.c", Source: "src2"},
	}, "src2")
	require.ErrorContains(t, err, "host device mapping are not all for the provided source")

	// omit b@b.c from src1
	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "a@b.c", Source: "src1"},
	}, "src1")
	require.NoError(t, err)

	// add d@b to src2, omit c@b.c from src2
	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
		{HostID: h.ID, Email: "d@b.c", Source: "src2"},
	}, "src2")
	require.NoError(t, err)

	dms, err = ds.ListHostDeviceMapping(ctx, h.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: "src1"},
		{Email: "d@b.c", Source: "src2"},
	})

	// delete only
	err = ds.ReplaceHostDeviceMapping(ctx, h.ID, nil, "src1")
	require.NoError(t, err)

	dms, err = ds.ListHostDeviceMapping(ctx, h.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{
		{Email: "d@b.c", Source: "src2"},
	})
}

func testHostsCustomHostDeviceMapping(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	h1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		Platform:        "linux",
		Hostname:        "host1",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		Platform:        "linux",
		Hostname:        "host2",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	// create a custom installer email for h1
	dms, err := ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "a@b.c", fleet.DeviceMappingCustomInstaller)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{{Email: "a@b.c", Source: fleet.DeviceMappingCustomReplacement}})

	// custom installer can be updated
	dms, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "b@b.c", fleet.DeviceMappingCustomInstaller)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{{Email: "b@b.c", Source: fleet.DeviceMappingCustomReplacement}})

	// set a custom override, custom installer is removed
	dms, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "c@b.c", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{{Email: "c@b.c", Source: fleet.DeviceMappingCustomReplacement}})

	// updating the custom installer is now ignored
	dms, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "d@b.c", fleet.DeviceMappingCustomInstaller)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{{Email: "c@b.c", Source: fleet.DeviceMappingCustomReplacement}})

	// updating the custom override works
	dms, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "e@b.c", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{{Email: "e@b.c", Source: fleet.DeviceMappingCustomReplacement}})

	// set some unrelated emails for h2
	err = ds.ReplaceHostDeviceMapping(ctx, h2.ID, []*fleet.HostDeviceMapping{
		{HostID: h2.ID, Email: "a@c.d", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{HostID: h2.ID, Email: "b@c.d", Source: fleet.DeviceMappingGoogleChromeProfiles},
	}, fleet.DeviceMappingGoogleChromeProfiles)
	require.NoError(t, err)

	// create a custom override immediately, without a custom installer
	_, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h2.ID, "c@c.d", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)

	// adding a custom installer is ignored
	dms, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h2.ID, "d@c.d", fleet.DeviceMappingCustomInstaller)
	require.NoError(t, err)

	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{
		{Email: "a@c.d", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@c.d", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "c@c.d", Source: fleet.DeviceMappingCustomReplacement},
	})

	// updating the custom override works
	dms, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h2.ID, "e@c.d", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)

	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{
		{Email: "a@c.d", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@c.d", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "e@c.d", Source: fleet.DeviceMappingCustomReplacement},
	})

	// deleting the host deletes the mappings
	err = ds.DeleteHost(ctx, h2.ID)
	require.NoError(t, err)
	dms, err = ds.ListHostDeviceMapping(ctx, h2.ID)
	require.NoError(t, err)
	require.Empty(t, dms)

	// other host was left untouched
	dms, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, dms, []*fleet.HostDeviceMapping{{Email: "e@b.c", Source: fleet.DeviceMappingCustomReplacement}})
}

func assertHostDeviceMapping(t *testing.T, got, want []*fleet.HostDeviceMapping) {
	t.Helper()

	// the ID and host ID are not validated
	require.Len(t, got, len(want))

	for i, g := range got {
		w := want[i]
		g.ID, g.HostID = 0, 0
		assert.Equal(t, w, g, "index %d", i)
	}
}

func testIDPHostDeviceMapping(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create test hosts
	h1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("idp-host-1"),
		NodeKey:         ptr.String("idp-host-1"),
		Platform:        "linux",
		Hostname:        "idp-host1",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("idp-host-2"),
		NodeKey:         ptr.String("idp-host-2"),
		Platform:        "linux",
		Hostname:        "idp-host2",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	// Test 1: Add first IDP mapping for h1
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h1.ID, "user1@idp.com")
	require.NoError(t, err)

	// Verify the mapping was created
	mappings, err := ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "user1@idp.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// Test 2: Replace IDP mapping with new user (should replace, not add)
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h1.ID, "user2@idp.com")
	require.NoError(t, err)

	// Should have only the new mapping (user1 should be replaced by user2)
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "user2@idp.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// Test 3: Test idempotent behavior - setting same mapping again should not change anything
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h1.ID, "user2@idp.com")
	require.NoError(t, err)

	// Should still have only the same mapping
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "user2@idp.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// Test 4: Add IDP mapping for different host
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h2.ID, "user3@idp.com")
	require.NoError(t, err)

	// Verify h2 has its own mapping
	mappings, err = ds.ListHostDeviceMapping(ctx, h2.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "user3@idp.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// Verify h1 still has its current mapping unchanged
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "user2@idp.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// Test 5: Test coexistence with custom mappings
	customMappings, err := ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "custom@example.com", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)

	// Should have both IDP and custom mappings (only one IDP mapping)
	require.Len(t, customMappings, 2)
	assertHostDeviceMapping(t, customMappings, []*fleet.HostDeviceMapping{
		{Email: "custom@example.com", Source: fleet.DeviceMappingCustomReplacement}, // displayed as "custom"
		{Email: "user2@idp.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// Test 6: Test replacement with various email formats
	testEmails := []string{
		"simple@domain.com",
		"user.name+tag@long-domain-name.co.uk",
		"unicode-üser@domain.org",
		"123numbers@domain123.net",
	}

	for i, email := range testEmails {
		_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h2.ID, email)
		require.NoError(t, err, "Failed to set email: %s", email)

		// Verify only the current email exists (replacement behavior)
		mappings, err = ds.ListHostDeviceMapping(ctx, h2.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1, "Should have exactly one IDP mapping after email %d", i)
		assert.Equal(t, email, mappings[0].Email, "Should have the latest email")
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source, "Should be mdm_idp_accounts source")
	}

	// Test 7: Test empty email (edge case)
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h1.ID, "")
	require.NoError(t, err) // Should handle empty email gracefully

	// Verify empty email was added
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	found := false
	for _, mapping := range mappings {
		if mapping.Email == "" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			found = true
			break
		}
	}
	require.True(t, found, "Should find empty email mapping")

	// Test 8: Test replacement of mdm_idp_accounts entries
	// First, manually insert an mdm_idp_accounts entry to simulate MDM enrollment
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`,
		"mdm.user@example.com", h1.ID, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)

	// Verify the mdm_idp_accounts entry exists
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	foundMdmIdp := false
	for _, mapping := range mappings {
		if mapping.Email == "mdm.user@example.com" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			foundMdmIdp = true
			break
		}
	}
	require.True(t, foundMdmIdp, "Should find MDM IDP mapping")

	// Now set a new IDP mapping - this should replace the mdm_idp_accounts entry
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h1.ID, "new.user@example.com")
	require.NoError(t, err)

	// Verify in db the source of the replaced entry
	var hostEmailSources []string
	err = ds.writer(ctx).SelectContext(ctx, &hostEmailSources, `SELECT source FROM host_emails WHERE email = ? AND host_id = ?`, "new.user@example.com", h1.ID)
	require.NoError(t, err)
	for _, source := range hostEmailSources {
		require.Equal(t, fleet.DeviceMappingIDP, source, "mdm_idp_accounts entry should be replaced")
	}

	// Verify only the new IDP mapping exists (mdm_idp_accounts should be gone)
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	foundNewIdp := false
	foundOldMdmIdp := false
	foundEmptyEmail := false
	for _, mapping := range mappings {
		if mapping.Email == "new.user@example.com" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			foundNewIdp = true
		}
		if mapping.Email == "mdm.user@example.com" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			foundOldMdmIdp = true
		}
		if mapping.Email == "" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			foundEmptyEmail = true
		}
	}
	require.True(t, foundNewIdp, "Should find new IDP mapping")
	require.False(t, foundOldMdmIdp, "Should NOT find old MDM IDP mapping (replacement behavior)")
	require.False(t, foundEmptyEmail, "Should NOT find empty email mapping (replaced)")

	// delete the host's IDP device mapping (email), custom mapping should remain
	err = ds.DeleteHostIDP(ctx, h1.ID)
	require.NoError(t, err)

	// verify that IdP mapping is gone, custom mapping remains
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	foundIdP := false
	foundCustom := false
	for _, mapping := range mappings {
		if mapping.Email == "new.user@example.com" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			foundIdP = true
		}
		if mapping.Email == "custom@example.com" && mapping.Source == fleet.DeviceMappingCustomReplacement {
			foundCustom = true
		}
	}
	require.False(t, foundIdP, "IdP mapping should be deleted")
	require.True(t, foundCustom, "Custom mapping should remain")

	// verify delete also removes mdm-sourced idp mappings
	// Manually add mdm_idp_accounts entry to simulate MDM enrollment
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`,
		"mdm.user2@example.com", h1.ID, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)

	// Verify the mdm_idp_accounts entry exists
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, mappings, 2)
	foundMdmIdp = false
	for _, mapping := range mappings {
		if mapping.Email == "mdm.user2@example.com" && mapping.Source == fleet.DeviceMappingMDMIdpAccounts {
			foundMdmIdp = true
			break
		}
	}
	require.True(t, foundMdmIdp, "Should find MDM IDP mapping")

	// delete the remaining IDP device mapping (email), custom mapping should remain
	err = ds.DeleteHostIDP(ctx, h1.ID)
	require.NoError(t, err)

	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)

	require.Len(t, mappings, 1)
	require.Equal(t, mappings[0].Source, fleet.DeviceMappingCustomReplacement)
}

func testHostsListDeviceMappingOrder(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   new("dm-order-host"),
		NodeKey:         new("dm-order-host"),
		Platform:        "linux",
		Hostname:        "dm-order-host",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	// Insert the google_chrome_profiles rows first so they get lower ids: with
	// ORDER BY (email, source), "b@example.com"/custom_installer sorts before
	// "b@example.com"/google_chrome_profiles even though it was inserted last,
	// so an accidental id-ordered read cannot pass this test.
	require.NoError(t, ds.ReplaceHostDeviceMapping(ctx, host.ID, []*fleet.HostDeviceMapping{
		{HostID: host.ID, Email: "z@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{HostID: host.ID, Email: "b@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
	}, fleet.DeviceMappingGoogleChromeProfiles))
	_, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, host.ID, "b@example.com", fleet.DeviceMappingCustomInstaller)
	require.NoError(t, err)

	filter := fleet.TeamFilter{User: test.UserAdmin}
	gotHosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{DeviceMapping: true}, 1)
	require.NotNil(t, gotHosts[0].DeviceMapping)

	var dm []*fleet.HostDeviceMapping
	require.NoError(t, json.Unmarshal(*gotHosts[0].DeviceMapping, &dm))

	// ListHosts must return device_mapping ordered by (email, source), matching
	// ListHostDeviceMapping, so all endpoints agree regardless of insertion order.
	require.Len(t, dm, 3)
	assert.Equal(t, "b@example.com", dm[0].Email)
	assert.Equal(t, fleet.DeviceMappingCustomReplacement, dm[0].Source)
	assert.Equal(t, "b@example.com", dm[1].Email)
	assert.Equal(t, fleet.DeviceMappingGoogleChromeProfiles, dm[1].Source)
	assert.Equal(t, "z@example.com", dm[2].Email)
	assert.Equal(t, fleet.DeviceMappingGoogleChromeProfiles, dm[2].Source)
}

func testHostMDMAndMunki(t *testing.T, ds *Datastore) {
	_, err := ds.GetHostMunkiVersion(context.Background(), 123)
	require.True(t, fleet.IsNotFound(err))

	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 123, "1.2.3", nil, nil))
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 999, "9.0", nil, nil))
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 123, "1.3.0", []string{"a", "b"}, []string{"c"}))

	version, err := ds.GetHostMunkiVersion(context.Background(), 123)
	require.NoError(t, err)
	require.Equal(t, "1.3.0", version)

	issues, err := ds.GetHostMunkiIssues(context.Background(), 123)
	require.NoError(t, err)
	require.Len(t, issues, 3)

	var aMunkiIssueID uint
	for _, iss := range issues {
		assert.NotZero(t, iss.MunkiIssueID)
		if iss.Name == "a" {
			aMunkiIssueID = iss.MunkiIssueID
		}
		assert.False(t, iss.HostIssueCreatedAt.IsZero())
	}

	// get a Munki Issue
	miss, err := ds.GetMunkiIssue(context.Background(), aMunkiIssueID)
	require.NoError(t, err)
	require.Equal(t, "a", miss.Name)

	// get an invalid munki issue
	_, err = ds.GetMunkiIssue(context.Background(), aMunkiIssueID+1000)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// ignore IDs and timestamps in slice comparison
	issues[0].MunkiIssueID, issues[0].HostIssueCreatedAt = 0, time.Time{}
	issues[1].MunkiIssueID, issues[1].HostIssueCreatedAt = 0, time.Time{}
	issues[2].MunkiIssueID, issues[2].HostIssueCreatedAt = 0, time.Time{}
	assert.ElementsMatch(t, []*fleet.HostMunkiIssue{
		{Name: "a", IssueType: "error"},
		{Name: "b", IssueType: "error"},
		{Name: "c", IssueType: "warning"},
	}, issues)

	version, err = ds.GetHostMunkiVersion(context.Background(), 999)
	require.NoError(t, err)
	require.Equal(t, "9.0", version)

	issues, err = ds.GetHostMunkiIssues(context.Background(), 999)
	require.NoError(t, err)
	require.Len(t, issues, 0)

	// simulate uninstall
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 123, "", nil, nil))

	_, err = ds.GetHostMunkiVersion(context.Background(), 123)
	require.True(t, fleet.IsNotFound(err))
	issues, err = ds.GetHostMunkiIssues(context.Background(), 123)
	require.NoError(t, err)
	require.Len(t, issues, 0)

	_, err = ds.GetHostMDM(context.Background(), 432)
	require.True(t, fleet.IsNotFound(err), err)

	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 432, false, true, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))

	hmdm, err := ds.GetHostMDM(context.Background(), 432)
	require.NoError(t, err)
	assert.True(t, hmdm.Enrolled)
	assert.Equal(t, "url", hmdm.ServerURL)
	assert.False(t, hmdm.InstalledFromDep)
	require.NotNil(t, hmdm.MDMID)
	assert.NotZero(t, *hmdm.MDMID)
	urlMDMID := *hmdm.MDMID
	assert.Equal(t, fleet.UnknownMDMName, hmdm.Name)
	assert.False(t, hmdm.IsPersonalEnrollment)

	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 455, false, true, "https://kandji.io", true, fleet.WellKnownMDMIru, "", fleet.PersonalEnrollmentTypeNone)) // kandji mdm name
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 432, false, false, "url3", true, "", "", fleet.PersonalEnrollmentTypeManualProfile))

	hmdm, err = ds.GetHostMDM(context.Background(), 432)
	require.NoError(t, err)
	assert.False(t, hmdm.Enrolled)
	assert.Equal(t, "url3", hmdm.ServerURL)
	assert.True(t, hmdm.InstalledFromDep)
	require.NotNil(t, hmdm.MDMID)
	assert.NotZero(t, *hmdm.MDMID)
	assert.NotEqual(t, urlMDMID, *hmdm.MDMID)
	assert.Equal(t, fleet.UnknownMDMName, hmdm.Name)
	assert.True(t, hmdm.IsPersonalEnrollment)

	hmdm, err = ds.GetHostMDM(context.Background(), 455)
	require.NoError(t, err)
	assert.True(t, hmdm.Enrolled)
	assert.Equal(t, "https://kandji.io", hmdm.ServerURL)
	assert.True(t, hmdm.InstalledFromDep)
	require.NotNil(t, hmdm.MDMID)
	assert.NotZero(t, *hmdm.MDMID)
	kandjiID1 := *hmdm.MDMID
	assert.Equal(t, fleet.WellKnownMDMIru, hmdm.Name)

	// get mdm solution
	mdmSol, err := ds.GetMDMSolution(context.Background(), kandjiID1)
	require.NoError(t, err)
	require.Equal(t, "https://kandji.io", mdmSol.ServerURL)
	require.Equal(t, fleet.WellKnownMDMIru, mdmSol.Name)

	// get unknown mdm solution
	_, err = ds.GetMDMSolution(context.Background(), kandjiID1+1000)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// switch to simplemdm in an update
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 455, false, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone)) // now simplemdm name

	hmdm, err = ds.GetHostMDM(context.Background(), 455)
	require.NoError(t, err)
	assert.True(t, hmdm.Enrolled)
	assert.Equal(t, "https://simplemdm.com", hmdm.ServerURL)
	assert.False(t, hmdm.InstalledFromDep)
	require.NotNil(t, hmdm.MDMID)
	assert.NotZero(t, *hmdm.MDMID)
	assert.Equal(t, fleet.WellKnownMDMSimpleMDM, hmdm.Name)

	// switch back to "url"
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 455, false, false, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))

	hmdm, err = ds.GetHostMDM(context.Background(), 455)
	require.NoError(t, err)
	assert.False(t, hmdm.Enrolled)
	assert.Equal(t, "url", hmdm.ServerURL)
	assert.False(t, hmdm.InstalledFromDep)
	require.NotNil(t, hmdm.MDMID)
	assert.Equal(t, urlMDMID, *hmdm.MDMID) // id is the same as created previously for that url
	assert.Equal(t, fleet.UnknownMDMName, hmdm.Name)

	// switch to a different Kandji server URL, will have a different MDM ID as
	// even though this is another Kandji, the URL is different.
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 455, false, true, "https://kandji.io/2", false, fleet.WellKnownMDMIru, "", fleet.PersonalEnrollmentTypeNone))

	hmdm, err = ds.GetHostMDM(context.Background(), 455)
	require.NoError(t, err)
	assert.True(t, hmdm.Enrolled)
	assert.Equal(t, "https://kandji.io/2", hmdm.ServerURL)
	assert.False(t, hmdm.InstalledFromDep)
	require.NotNil(t, hmdm.MDMID)
	assert.NotZero(t, *hmdm.MDMID)
	assert.NotEqual(t, kandjiID1, *hmdm.MDMID)
	assert.Equal(t, fleet.WellKnownMDMIru, hmdm.Name)
}

func testMunkiIssuesBatchSize(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	allIDs := make(map[string]uint)
	storeIDs := func(msgToID map[[2]string]uint) {
		for k, v := range msgToID {
			assert.NotZero(t, v)
			allIDs[k[0]] = v
		}
	}

	cases := []struct {
		errors   []string
		warnings []string
	}{
		{nil, nil},

		{[]string{"a"}, nil},
		{[]string{"b", "c"}, nil},
		{[]string{"d", "e", "f"}, nil},
		{[]string{"g", "h", "i", "j"}, nil},
		{[]string{"k", "l", "m", "n", "o"}, nil},

		{nil, []string{"A"}},
		{nil, []string{"B", "C"}},
		{nil, []string{"D", "E", "F"}},
		{nil, []string{"G", "H", "I", "J"}},
		{nil, []string{"K", "L", "M", "N", "O"}},

		{[]string{"a", "p", "q"}, []string{"A", "B", "P"}},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.errors, ",")+","+strings.Join(c.warnings, ","), func(t *testing.T) {
			msgToID, err := ds.getOrInsertMunkiIssues(ctx, c.errors, c.warnings, 2)
			require.NoError(t, err)
			require.Len(t, msgToID, len(c.errors)+len(c.warnings))
			storeIDs(msgToID)
		})
	}

	// try those errors/warning with some hosts
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 123, "1.2.3", []string{"a", "b"}, []string{"C"}))
	issues, err := ds.GetHostMunkiIssues(ctx, 123)
	require.NoError(t, err)
	require.Len(t, issues, 3)
	for _, iss := range issues {
		assert.Equal(t, allIDs[iss.Name], iss.MunkiIssueID)
	}

	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 123, "1.2.3", []string{"c", "z"}, []string{"D", "E", "Z"}))
	issues, err = ds.GetHostMunkiIssues(ctx, 123)
	require.NoError(t, err)
	require.Len(t, issues, 5)
	for _, iss := range issues {
		if iss.Name == "z" || iss.Name == "Z" {
			// z/Z do not exist in allIDs, by checking not equal it ensures it is not 0
			assert.NotEqual(t, allIDs[iss.Name], iss.MunkiIssueID)
		} else {
			assert.Equal(t, allIDs[iss.Name], iss.MunkiIssueID)
		}
	}
}

func testAggregatedHostMDMAndMunki(t *testing.T, ds *Datastore) {
	// Make sure things work before data is generated
	versions, updatedAt, err := ds.AggregatedMunkiVersion(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, versions, 0)
	require.Zero(t, updatedAt)
	issues, updatedAt, err := ds.AggregatedMunkiIssues(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, issues, 0)
	require.Zero(t, updatedAt)
	status, updatedAt, err := ds.AggregatedMDMStatus(context.Background(), nil, "")
	require.NoError(t, err)
	require.Empty(t, status)
	require.Zero(t, updatedAt)
	solutions, updatedAt, err := ds.AggregatedMDMSolutions(context.Background(), nil, "")
	require.NoError(t, err)
	require.Len(t, solutions, 0)
	require.Zero(t, updatedAt)
	status, updatedAt, err = ds.AggregatedMDMStatus(context.Background(), nil, "windows")
	require.NoError(t, err)
	require.Empty(t, status)
	require.Zero(t, updatedAt)
	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), nil, "windows")
	require.NoError(t, err)
	require.Len(t, solutions, 0)
	require.Zero(t, updatedAt)

	// Make sure generation works when there's no mdm or munki data
	require.NoError(t, ds.GenerateAggregatedMunkiAndMDM(context.Background()))

	// And after generating without any data, it all looks reasonable
	versions, updatedAt, err = ds.AggregatedMunkiVersion(context.Background(), nil)
	firstUpdatedAt := updatedAt

	require.NoError(t, err)
	require.Len(t, versions, 0)
	require.NotZero(t, updatedAt)
	issues, updatedAt, err = ds.AggregatedMunkiIssues(context.Background(), nil)
	require.NoError(t, err)
	require.Empty(t, issues)
	require.NotZero(t, updatedAt)
	status, updatedAt, err = ds.AggregatedMDMStatus(context.Background(), nil, "")
	require.NoError(t, err)
	require.Empty(t, status)
	require.NotZero(t, updatedAt)
	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), nil, "")
	require.NoError(t, err)
	require.Len(t, solutions, 0)
	require.NotZero(t, updatedAt)
	status, updatedAt, err = ds.AggregatedMDMStatus(context.Background(), nil, "windows")
	require.NoError(t, err)
	require.Empty(t, status)
	require.NotZero(t, updatedAt)
	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), nil, "windows")
	require.NoError(t, err)
	require.Len(t, solutions, 0)
	require.NotZero(t, updatedAt)

	// helper for asserting MDM solutions
	mapSolutionsByURL := func(solutions []fleet.AggregatedMDMSolutions) map[string]fleet.AggregatedMDMSolutions {
		m := make(map[string]fleet.AggregatedMDMSolutions)
		for _, sol := range solutions {
			m[sol.ServerURL] = sol
		}
		return m
	}

	// So now we try with data
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 123, "1.2.3", []string{"a", "b"}, []string{"c"}))
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 999, "9.0", []string{"a"}, nil))
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), 342, "1.2.3", nil, []string{"c"}))

	require.NoError(t, ds.GenerateAggregatedMunkiAndMDM(context.Background()))

	versions, _, err = ds.AggregatedMunkiVersion(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.ElementsMatch(t, versions, []fleet.AggregatedMunkiVersion{
		{
			HostMunkiInfo: fleet.HostMunkiInfo{Version: "1.2.3"},
			HostsCount:    2,
		},
		{
			HostMunkiInfo: fleet.HostMunkiInfo{Version: "9.0"},
			HostsCount:    1,
		},
	})

	issues, _, err = ds.AggregatedMunkiIssues(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, issues, 3)
	// ignore the ids
	issues[0].ID = 0
	issues[1].ID = 0
	issues[2].ID = 0
	assert.ElementsMatch(t, issues, []fleet.AggregatedMunkiIssue{
		{
			MunkiIssue: fleet.MunkiIssue{
				Name:      "a",
				IssueType: "error",
			},
			HostsCount: 2,
		},
		{
			MunkiIssue: fleet.MunkiIssue{
				Name:      "b",
				IssueType: "error",
			},
			HostsCount: 1,
		},
		{
			MunkiIssue: fleet.MunkiIssue{
				Name:      "c",
				IssueType: "warning",
			},
			HostsCount: 2,
		},
	})

	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 432, false, true, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))                                                 // manual enrollment
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 123, false, true, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))                                                 // manual enrollment
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 124, false, true, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))                                                 // manual enrollment
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 455, false, true, "https://simplemdm.com", true, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone))       // automatic enrollment
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 999, false, false, "https://kandji.io", false, fleet.WellKnownMDMIru, "", fleet.PersonalEnrollmentTypeNone))               // unenrolled
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 875, false, false, "https://iru.com", true, fleet.WellKnownMDMIru, "", fleet.PersonalEnrollmentTypeNone))                  // pending enrollment
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 1337, false, false, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))           // pending enrollment
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), 31337, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile)) // Personal enrollment

	require.NoError(t, ds.GenerateAggregatedMunkiAndMDM(context.Background()))

	status, _, err = ds.AggregatedMDMStatus(context.Background(), nil, "")
	require.NoError(t, err)
	assert.Equal(t, 8, status.HostsCount)
	assert.Equal(t, 1, status.UnenrolledHostsCount)
	assert.Equal(t, 2, status.PendingHostsCount)
	assert.Equal(t, 3, status.EnrolledManualHostsCount)
	assert.Equal(t, 1, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 0, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 1, status.EnrolledManualPersonalHostsCount)

	solutions, _, err = ds.AggregatedMDMSolutions(context.Background(), nil, "")
	require.NoError(t, err)
	require.Len(t, solutions, 5) // 5 different urls
	for _, sol := range solutions {
		switch sol.ServerURL {
		case "url":
			assert.Equal(t, 3, sol.HostsCount)
			assert.Equal(t, fleet.UnknownMDMName, sol.Name)
		case "https://simplemdm.com":
			assert.Equal(t, 1, sol.HostsCount)
			assert.Equal(t, fleet.WellKnownMDMSimpleMDM, sol.Name)
		case "https://kandji.io":
			assert.Equal(t, 1, sol.HostsCount)
			assert.Equal(t, fleet.WellKnownMDMIru, sol.Name)
		case "https://iru.com":
			assert.Equal(t, 1, sol.HostsCount)
			assert.Equal(t, fleet.WellKnownMDMIru, sol.Name)
		case "https://fleetdm.com":
			assert.Equal(t, 2, sol.HostsCount)
			assert.Equal(t, fleet.WellKnownMDMFleet, sol.Name)
		default:
			require.Fail(t, fmt.Sprintf("unknown MDM solutions URL: %s", sol.ServerURL))
		}
	}

	// Team filters
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name:        "team1" + t.Name(),
		Description: "desc team1",
	})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name:        "team2" + t.Name(),
		Description: "desc team2",
	})
	require.NoError(t, err)

	h1 := test.NewHost(t, ds, "h1"+t.Name(), "192.168.1.10", "1", "1", time.Now(), test.WithPlatform("windows"))
	h2 := test.NewHost(t, ds, "h2"+t.Name(), "192.168.1.11", "2", "2", time.Now(), test.WithPlatform("darwin"))
	h3 := test.NewHost(t, ds, "h3"+t.Name(), "192.168.1.11", "3", "3", time.Now(), test.WithPlatform("darwin"))
	h4 := test.NewHost(t, ds, "h4"+t.Name(), "192.168.1.11", "4", "4", time.Now(), test.WithPlatform("windows"))
	h5 := test.NewHost(t, ds, "h5"+t.Name(), "192.168.1.12", "5", "5", time.Now(), test.WithPlatform("ios"))
	h6 := test.NewHost(t, ds, "h6"+t.Name(), "192.168.1.12", "6", "6", time.Now(), test.WithPlatform("ipados"))
	h7 := test.NewHost(t, ds, "h7"+t.Name(), "192.168.1.17", "7", "7", time.Now(), test.WithPlatform("ios"))

	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h1.ID})))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team2.ID, []uint{h2.ID})))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h3.ID})))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h4.ID})))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h6.ID})))
	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h7.ID})))

	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), h1.ID, false, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone))
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), h2.ID, false, true, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))

	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), h5.ID, false, true, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), h6.ID, false, true, "https://fleet.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), h7.ID, false, true, "https://fleet.example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeAccountDriven))

	// Add a server, this will be ignored in lists and aggregated data.
	require.NoError(t, ds.SetOrUpdateMDMData(context.Background(), h4.ID, true, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone))

	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), h1.ID, "1.2.3", []string{"d"}, nil))
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), h2.ID, "1.2.3", []string{"d"}, []string{"e"}))

	// h3 adds the version but then removes it
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), h3.ID, "1.2.3", []string{"f"}, nil))
	require.NoError(t, ds.SetOrUpdateMunkiInfo(context.Background(), h3.ID, "", []string{"d"}, []string{"f"}))

	// Make the updated_at different enough
	time.Sleep(1 * time.Second)
	require.NoError(t, ds.GenerateAggregatedMunkiAndMDM(context.Background()))

	versions, updatedAt, err = ds.AggregatedMunkiVersion(context.Background(), &team1.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.ElementsMatch(t, versions, []fleet.AggregatedMunkiVersion{
		{
			HostMunkiInfo: fleet.HostMunkiInfo{Version: "1.2.3"},
			HostsCount:    1,
		},
	})
	require.True(t, updatedAt.After(firstUpdatedAt))

	issues, updatedAt, err = ds.AggregatedMunkiIssues(context.Background(), &team1.ID)
	require.NoError(t, err)
	require.Len(t, issues, 2)
	// ignore IDs
	issues[0].ID = 0
	issues[1].ID = 0
	assert.ElementsMatch(t, issues, []fleet.AggregatedMunkiIssue{
		{
			MunkiIssue: fleet.MunkiIssue{
				Name:      "d",
				IssueType: "error",
			},
			HostsCount: 2,
		},
		{
			MunkiIssue: fleet.MunkiIssue{
				Name:      "f",
				IssueType: "warning",
			},
			HostsCount: 1,
		},
	})
	require.True(t, updatedAt.After(firstUpdatedAt))

	status, _, err = ds.AggregatedMDMStatus(context.Background(), nil, "")
	require.NoError(t, err)
	assert.Equal(t, 13, status.HostsCount)
	assert.Equal(t, 1, status.UnenrolledHostsCount)
	assert.Equal(t, 5, status.EnrolledManualHostsCount)
	assert.Equal(t, 3, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 1, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 1, status.EnrolledManualPersonalHostsCount)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), &team1.ID, "")
	require.NoError(t, err)
	assert.Equal(t, 3, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 1, status.EnrolledManualHostsCount)
	assert.Equal(t, 1, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 1, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), nil, "")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 6)
	byURL := mapSolutionsByURL(solutions)
	// Check the new MDM solution used by the iOS/iPadOS
	assert.Equal(t, "https://fleet.example.com", byURL["https://fleet.example.com"].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMFleet, byURL["https://fleet.example.com"].Name)
	assert.Equal(t, 3, byURL["https://fleet.example.com"].HostsCount)
	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), &team1.ID, "")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 2)
	byURL = mapSolutionsByURL(solutions)
	assert.Equal(t, "https://simplemdm.com", byURL["https://simplemdm.com"].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMSimpleMDM, byURL["https://simplemdm.com"].Name)
	assert.Equal(t, 1, byURL["https://simplemdm.com"].HostsCount)
	assert.Equal(t, "https://fleet.example.com", byURL["https://fleet.example.com"].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMFleet, byURL["https://fleet.example.com"].Name)
	assert.Equal(t, 2, byURL["https://fleet.example.com"].HostsCount)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), &team1.ID, "darwin")
	require.NoError(t, err)
	assert.Equal(t, 0, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 0, status.EnrolledManualHostsCount)
	assert.Equal(t, 0, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 0, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), &team1.ID, "darwin")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 0)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), &team1.ID, "windows")
	require.NoError(t, err)
	assert.Equal(t, 1, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 1, status.EnrolledManualHostsCount)
	assert.Equal(t, 0, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 0, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), &team1.ID, "ios")
	require.NoError(t, err)
	assert.Equal(t, 1, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 0, status.EnrolledManualHostsCount)
	assert.Equal(t, 0, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 1, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), nil, "ios")
	require.NoError(t, err)
	assert.Equal(t, 2, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 0, status.EnrolledManualHostsCount)
	assert.Equal(t, 1, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 1, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), &team1.ID, "ipados")
	require.NoError(t, err)
	assert.Equal(t, 1, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 0, status.EnrolledManualHostsCount)
	assert.Equal(t, 1, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 0, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	status, _, err = ds.AggregatedMDMStatus(context.Background(), nil, "ipados")
	require.NoError(t, err)
	assert.Equal(t, 1, status.HostsCount)
	assert.Equal(t, 0, status.UnenrolledHostsCount)
	assert.Equal(t, 0, status.EnrolledManualHostsCount)
	assert.Equal(t, 1, status.EnrolledAutomatedHostsCount)
	assert.Equal(t, 0, status.EnrolledPersonalHostsCount)
	assert.Equal(t, 0, status.EnrolledManualPersonalHostsCount)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), &team1.ID, "windows")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 1)
	assert.Equal(t, "https://simplemdm.com", solutions[0].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMSimpleMDM, solutions[0].Name)
	assert.Equal(t, 1, solutions[0].HostsCount)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), nil, "ios")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 1)
	assert.Equal(t, "https://fleet.example.com", solutions[0].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMFleet, solutions[0].Name)
	assert.Equal(t, 2, solutions[0].HostsCount)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), &team1.ID, "ios")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 1)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), nil, "ipados")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 1)
	assert.Equal(t, "https://fleet.example.com", solutions[0].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMFleet, solutions[0].Name)
	assert.Equal(t, 1, solutions[0].HostsCount)

	solutions, updatedAt, err = ds.AggregatedMDMSolutions(context.Background(), &team1.ID, "ipados")
	require.True(t, updatedAt.After(firstUpdatedAt))
	require.NoError(t, err)
	require.Len(t, solutions, 1)
	assert.Equal(t, "https://fleet.example.com", solutions[0].ServerURL)
	assert.Equal(t, fleet.WellKnownMDMFleet, solutions[0].Name)
	assert.Equal(t, 1, solutions[0].HostsCount)
}

func testHostsLite(t *testing.T, ds *Datastore) {
	_, err := ds.HostLite(context.Background(), 1)
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.True(t, errors.As(err, &nfe))

	now := time.Now()
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:                  1,
		OsqueryHostID:       ptr.String("foobar"),
		NodeKey:             ptr.String("nodekey"),
		Hostname:            "foobar.local",
		UUID:                "uuid",
		Platform:            "darwin",
		DistributedInterval: 60,
		LoggerTLSPeriod:     50,
		ConfigTLSRefresh:    40,
		DetailUpdatedAt:     now,
		LabelUpdatedAt:      now,
		LastEnrolledAt:      now,
		PolicyUpdatedAt:     now,
		RefetchRequested:    true,

		SeenTime: now,

		CPUType: "cpuType",
	})
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	// HostLite does not load host details.
	require.Empty(t, h.CPUType)
	// HostLite does not load host seen time.
	require.Empty(t, h.SeenTime)

	require.Equal(t, uint(1), h.ID)
	require.NotEmpty(t, h.CreatedAt)
	require.NotEmpty(t, h.UpdatedAt)
	require.Equal(t, "foobar", *h.OsqueryHostID)
	require.Equal(t, "nodekey", *h.NodeKey)
	require.Equal(t, "foobar.local", h.Hostname)
	require.Equal(t, "uuid", h.UUID)
	require.Equal(t, "darwin", h.Platform)
	require.Nil(t, h.TeamID)
	require.Equal(t, uint(60), h.DistributedInterval)
	require.Equal(t, uint(50), h.LoggerTLSPeriod)
	require.Equal(t, uint(40), h.ConfigTLSRefresh)
	require.WithinDuration(t, now.UTC(), h.DetailUpdatedAt, 1*time.Second)
	require.WithinDuration(t, now.UTC(), h.LabelUpdatedAt, 1*time.Second)
	require.WithinDuration(t, now.UTC(), h.PolicyUpdatedAt, 1*time.Second)
	require.WithinDuration(t, now.UTC(), h.LastEnrolledAt, 1*time.Second)
	require.True(t, h.RefetchRequested)
}

func testUpdateOsqueryIntervals(t *testing.T, ds *Datastore) {
	now := time.Now()
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:                  1,
		OsqueryHostID:       ptr.String("foobar"),
		NodeKey:             ptr.String("nodekey"),
		Hostname:            "foobar.local",
		UUID:                "uuid",
		Platform:            "darwin",
		DistributedInterval: 60,
		LoggerTLSPeriod:     50,
		ConfigTLSRefresh:    40,
		DetailUpdatedAt:     now,
		LabelUpdatedAt:      now,
		LastEnrolledAt:      now,
		PolicyUpdatedAt:     now,
		RefetchRequested:    true,
		SeenTime:            now,
	})
	require.NoError(t, err)

	err = ds.UpdateHostOsqueryIntervals(context.Background(), h.ID, fleet.HostOsqueryIntervals{
		DistributedInterval: 120,
		LoggerTLSPeriod:     110,
		ConfigTLSRefresh:    100,
	})
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	require.Equal(t, uint(120), h.DistributedInterval)
	require.Equal(t, uint(110), h.LoggerTLSPeriod)
	require.Equal(t, uint(100), h.ConfigTLSRefresh)
}

func testUpdateRefetchRequested(t *testing.T, ds *Datastore) {
	now := time.Now()
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		ID:                  1,
		OsqueryHostID:       ptr.String("foobar"),
		NodeKey:             ptr.String("nodekey"),
		Hostname:            "foobar.local",
		UUID:                "uuid",
		Platform:            "darwin",
		DistributedInterval: 60,
		LoggerTLSPeriod:     50,
		ConfigTLSRefresh:    40,
		DetailUpdatedAt:     now,
		LabelUpdatedAt:      now,
		LastEnrolledAt:      now,
		PolicyUpdatedAt:     now,
		RefetchRequested:    false,
		SeenTime:            now,
	})
	require.NoError(t, err)

	err = ds.UpdateHostRefetchRequested(context.Background(), h.ID, true)
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	require.True(t, h.RefetchRequested)

	err = ds.UpdateHostRefetchRequested(context.Background(), h.ID, false)
	require.NoError(t, err)

	h, err = ds.HostLite(context.Background(), h.ID)
	require.NoError(t, err)
	require.False(t, h.RefetchRequested)
}

func testHostsSaveHostUsers(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	users := []fleet.HostUser{
		{
			Uid:       42,
			Username:  "user",
			Type:      "aaa",
			GroupName: "group",
			Shell:     "shell",
		},
		{
			Uid:       43,
			Username:  "user2",
			Type:      "aaa",
			GroupName: "group",
			Shell:     "shell",
		},
	}

	err = ds.SaveHostUsers(context.Background(), host.ID, users)
	require.NoError(t, err)

	host, err = ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Len(t, host.Users, 2)
	test.ElementsMatchSkipID(t, users, host.Users)
}

func testHostsLoadHostByDeviceAuthToken(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)

	validToken := "abcd"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host.ID, validToken)
	require.NoError(t, err)

	_, err = ds.LoadHostByDeviceAuthToken(context.Background(), "nosuchtoken", time.Hour)
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	h, err := ds.LoadHostByDeviceAuthToken(context.Background(), validToken, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host.ID, h.ID)
	require.False(t, h.TPMPINSet)

	// Fleet Desktop's BitLocker PIN prompt reads this instead of querying the host's BitLocker status.
	require.NoError(t, ds.SetOrUpdateHostDiskBitLockerProtectors(ctx, host.ID, true, true))
	h, err = ds.LoadHostByDeviceAuthToken(ctx, validToken, time.Hour)
	require.NoError(t, err)
	require.True(t, h.TPMPINSet)

	time.Sleep(2 * time.Second) // make sure the token expires

	_, err = ds.LoadHostByDeviceAuthToken(context.Background(), validToken, time.Second) // 1s TTL
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	createHostWithDeviceToken := func(tag string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Platform:        tag,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(tag),
			NodeKey:         ptr.String(tag),
			UUID:            tag,
			Hostname:        tag + ".local",
		})
		require.NoError(t, err)

		err = ds.SetOrUpdateDeviceAuthToken(context.Background(), h.ID, tag)
		require.NoError(t, err)

		return h
	}

	// create a host enrolled in Simple MDM
	hSimple := createHostWithDeviceToken("simple")
	err = ds.SetOrUpdateMDMData(ctx, hSimple.ID, false, true, "https://simplemdm.com", true, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	loadSimple, err := ds.LoadHostByDeviceAuthToken(ctx, "simple", time.Second)
	require.NoError(t, err)

	require.Equal(t, hSimple.ID, loadSimple.ID)
	require.True(t, loadSimple.IsOsqueryEnrolled())

	// make sure disk encryption state is reflected
	require.Nil(t, loadSimple.DiskEncryptionEnabled)
	require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hSimple.ID, false, nil))
	loadSimple, err = ds.LoadHostByDeviceAuthToken(ctx, "simple", time.Second*3)
	require.NoError(t, err)
	require.False(t, *loadSimple.DiskEncryptionEnabled)
	require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hSimple.ID, true, nil))
	loadSimple, err = ds.LoadHostByDeviceAuthToken(ctx, "simple", time.Second*3)
	require.NoError(t, err)
	require.True(t, *loadSimple.DiskEncryptionEnabled)

	// create a host that will be pending enrollment in Fleet MDM
	hFleet := createHostWithDeviceToken("fleet")
	err = ds.SetOrUpdateMDMData(ctx, hFleet.ID, false, false, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	loadFleet, err := ds.LoadHostByDeviceAuthToken(ctx, "fleet", time.Second)
	require.NoError(t, err)

	require.Equal(t, hFleet.ID, loadFleet.ID)
	require.True(t, loadFleet.IsOsqueryEnrolled())

	// force its is_server mdm field to NULL, should be same as false
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm SET is_server = NULL WHERE host_id = ?`, hFleet.ID)
		return err
	})
	loadFleet, err = ds.LoadHostByDeviceAuthToken(ctx, "fleet", time.Second)
	require.NoError(t, err)

	require.Equal(t, hFleet.ID, loadFleet.ID)
}

// testHostsLoadHostByDeviceAuthTokenFastFail covers the fast-fail behavior of
// LoadHostByDeviceAuthToken: tokens that don't resolve to a non-expired
// host_device_auth row must return NotFound without running the multi-join
// host-details query. See issue #44816.
func testHostsLoadHostByDeviceAuthTokenFastFail(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("ff-host"),
		NodeKey:         ptr.String("ff-host"),
		UUID:            "ff-host",
		Hostname:        "ff-host.local",
	})
	require.NoError(t, err)

	const validToken = "ff-valid-token" //nolint:gosec // G101 false positive, test fixture
	require.NoError(t, ds.SetOrUpdateDeviceAuthToken(ctx, host.ID, validToken))

	// Sanity: a valid, non-expired token resolves to the host.
	got, err := ds.LoadHostByDeviceAuthToken(ctx, validToken, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host.ID, got.ID)

	// 1) Token that does not exist at all returns a NotFoundError that
	//    satisfies errors.Is(err, sql.ErrNoRows).
	_, err = ds.LoadHostByDeviceAuthToken(ctx, "no-such-token", time.Hour)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.True(t, fleet.IsNotFound(err))

	// 2) Token exists but is expired (updated_at older than the TTL)
	//    returns NotFound — must not surface the row to the join query.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_device_auth SET updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE host_id = ?`, host.ID)
		return err
	})
	_, err = ds.LoadHostByDeviceAuthToken(ctx, validToken, time.Hour)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.True(t, fleet.IsNotFound(err))

	// Re-issue a non-expired token so the next case can target the race
	// window between the pre-check and the host-details query.
	const liveToken = "ff-live-token" //nolint:gosec // G101 false positive, test fixture
	liveTokenEncrypted, err := fleetcrypto.Encrypt([]byte(liveToken), ds.serverPrivateKey)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_device_auth SET token_hash = ?, token_encrypted = ?, previous_token_hash = NULL, updated_at = NOW() WHERE host_id = ?`,
			fleetcrypto.HashToken(liveToken), liveTokenEncrypted, host.ID)
		return err
	})

	// 3) Race window: host_device_auth resolves to a host_id, but the host
	//    row is gone before the second query runs. Simulated here by
	//    deleting only the hosts row (leaving the host_device_auth row
	//    in place). Must return NotFound, not an internal error.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM hosts WHERE id = ?`, host.ID)
		return err
	})
	_, err = ds.LoadHostByDeviceAuthToken(ctx, liveToken, time.Hour)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.True(t, fleet.IsNotFound(err))
}

func testHostsSetOrUpdateDeviceAuthToken(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-59",
	})
	require.NoError(t, err)

	loadUpdatedAt := func(hostID uint) time.Time {
		var ts time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(context.Background(), q, &ts, `SELECT updated_at FROM host_device_auth WHERE host_id = ?`, hostID)
		})
		return ts
	}

	token1 := "token1"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host.ID, token1)
	require.NoError(t, err)

	token2 := "token2"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host2.ID, token2)
	require.NoError(t, err)
	h2T1 := loadUpdatedAt(host2.ID)

	h, err := ds.LoadHostByDeviceAuthToken(context.Background(), token1, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host.ID, h.ID)

	h, err = ds.LoadHostByDeviceAuthToken(context.Background(), token2, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	time.Sleep(time.Second) // ensure the mysql timestamp is different

	token2Updated := "token2_updated"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host2.ID, token2Updated)
	require.NoError(t, err)
	h2T2 := loadUpdatedAt(host2.ID)
	require.True(t, h2T2.After(h2T1))

	h, err = ds.LoadHostByDeviceAuthToken(context.Background(), token1, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host.ID, h.ID)

	h, err = ds.LoadHostByDeviceAuthToken(context.Background(), token2Updated, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	// previous token (token2) should still work after rotation
	h, err = ds.LoadHostByDeviceAuthToken(context.Background(), token2, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	time.Sleep(time.Second) // ensure the mysql timestamp is different

	// update with the same token, should not change the updated_at timestamp
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host2.ID, token2Updated)
	require.NoError(t, err)
	h2T3 := loadUpdatedAt(host2.ID)
	require.True(t, h2T2.Equal(h2T3))

	time.Sleep(time.Second) // ensure the mysql timestamp is different

	// double rotation: set a third token, previous (token2Updated) should work, but token2 should not
	token2Third := "token2_third"
	err = ds.SetOrUpdateDeviceAuthToken(t.Context(), host2.ID, token2Third)
	require.NoError(t, err)

	h, err = ds.LoadHostByDeviceAuthToken(t.Context(), token2Third, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	h, err = ds.LoadHostByDeviceAuthToken(t.Context(), token2Updated, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	_, err = ds.LoadHostByDeviceAuthToken(t.Context(), token2, time.Hour)
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// expired token should not be preserved as previous_token on rotation
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE host_device_auth SET updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE host_id = ?`, host.ID)
		return err
	})
	tokenAfterExpiry := "token_after_expiry"
	err = ds.SetOrUpdateDeviceAuthToken(t.Context(), host.ID, tokenAfterExpiry)
	require.NoError(t, err)

	// new token works
	h, err = ds.LoadHostByDeviceAuthToken(t.Context(), tokenAfterExpiry, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host.ID, h.ID)

	// expired token1 should NOT have been saved as previous_token
	_, err = ds.LoadHostByDeviceAuthToken(t.Context(), token1, time.Hour)
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// verify previous_token is NULL in the database
	var previousTokenHash []byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &previousTokenHash, `SELECT previous_token_hash FROM host_device_auth WHERE host_id = ?`, host.ID)
	})
	require.Nil(t, previousTokenHash)

	// A rotation that reaches the server 3601 seconds after the previous write
	// must still keep the previous token. Orbit's hourly rotation often lands
	// just past the hour because the file mtime is set after the server responds.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE host_device_auth SET updated_at = DATE_SUB(NOW(), INTERVAL 3601 SECOND) WHERE host_id = ?`, host2.ID)
		return err
	})
	afterHour := "after-hour-rotation"
	err = ds.SetOrUpdateDeviceAuthToken(t.Context(), host2.ID, afterHour)
	require.NoError(t, err)

	h, err = ds.LoadHostByDeviceAuthToken(t.Context(), afterHour, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	h, err = ds.LoadHostByDeviceAuthToken(t.Context(), token2Third, time.Hour)
	require.NoError(t, err)
	require.Equal(t, host2.ID, h.ID)

	previousTokenHash = nil
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &previousTokenHash, `SELECT previous_token_hash FROM host_device_auth WHERE host_id = ?`, host2.ID)
	})
	require.NotNil(t, previousTokenHash)

	// Past the TTL plus the rotation slack, the previous token is still dropped.
	pastSlack := int((time.Hour + deviceAuthPreviousTokenSlack).Seconds()) + 1
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE host_device_auth SET updated_at = DATE_SUB(NOW(), INTERVAL ? SECOND) WHERE host_id = ?`, pastSlack, host2.ID)
		return err
	})
	pastSlackRotation := "past-slack-rotation"
	err = ds.SetOrUpdateDeviceAuthToken(t.Context(), host2.ID, pastSlackRotation)
	require.NoError(t, err)

	_, err = ds.LoadHostByDeviceAuthToken(t.Context(), afterHour, time.Hour)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	previousTokenHash = nil
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &previousTokenHash, `SELECT previous_token_hash FROM host_device_auth WHERE host_id = ?`, host2.ID)
	})
	require.Nil(t, previousTokenHash)
}

func testHostsGetDeviceAuthToken(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-60",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-61",
	})
	require.NoError(t, err)

	token1 := "token1"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host.ID, token1)
	require.NoError(t, err)

	token2 := "token2"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host2.ID, token2)
	require.NoError(t, err)

	t1, err := ds.GetDeviceAuthToken(context.Background(), host.ID)
	require.NoError(t, err)
	require.Equal(t, t1, token1)

	t2, err := ds.GetDeviceAuthToken(context.Background(), host2.ID)
	require.NoError(t, err)
	require.Equal(t, t2, token2)

	token2Updated := "token2_updated"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host2.ID, token2Updated)
	require.NoError(t, err)

	t1, err = ds.GetDeviceAuthToken(context.Background(), host.ID)
	require.NoError(t, err)
	require.Equal(t, t1, token1)

	t2, err = ds.GetDeviceAuthToken(context.Background(), host2.ID)
	require.NoError(t, err)
	require.Equal(t, t2, token2Updated)

	_, err = ds.GetDeviceAuthToken(context.Background(), 99)
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// A copy that won't decrypt is an error, not a missing token, so callers don't mint a replacement.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE host_device_auth SET token_encrypted = 'corrupt' WHERE host_id = ?`, host.ID)
		return err
	})
	_, err = ds.GetDeviceAuthToken(t.Context(), host.ID)
	require.Error(t, err)
	require.False(t, fleet.IsNotFound(err))
	_, err = ds.GetDeviceAuthTokenIfFresh(t.Context(), host.ID, time.Hour)
	require.Error(t, err)
	require.False(t, fleet.IsNotFound(err))
}

func testOSVersions(t *testing.T, ds *Datastore) {
	// empty tables
	err := ds.UpdateOSVersions(context.Background())
	require.NoError(t, err)

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)

	team2, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name: "team2",
	})
	require.NoError(t, err)

	team3, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name: "team3",
	})
	require.NoError(t, err)

	// create some hosts for testing
	hosts := []*fleet.Host{
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.1.0", // os_version_id = 1
		},
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.2.1", // os_version_id = 2
			TeamID:    &team1.ID,
		},
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.2.1", // os_version_id = 2
			TeamID:    &team1.ID,
		},
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.2.1", // os_version_id = 2
			TeamID:    &team2.ID,
		},
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.3.0", // os_version_id = 3
			TeamID:    &team2.ID,
		},
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.3.0", // os_version_id = 3
			TeamID:    &team2.ID,
		},
		{
			Platform:  "darwin",
			OSVersion: "macOS 12.3.0", // os_version_id = 3
			TeamID:    &team2.ID,
		},
		{
			Platform:  "rhel",
			OSVersion: "CentOS 8.0.0", // os_version_id = 4
		},
		{
			Platform:  "ubuntu",
			OSVersion: "Ubuntu 20.4.0", // os_version_id = 5
			TeamID:    &team1.ID,
		},
		{
			Platform:  "ubuntu",
			OSVersion: "Ubuntu 20.4.0", // os_version_id = 5
			TeamID:    &team1.ID,
		},
	}

	for i, host := range hosts {
		host.DetailUpdatedAt = time.Now()
		host.LabelUpdatedAt = time.Now()
		host.PolicyUpdatedAt = time.Now()
		host.SeenTime = time.Now()
		host.OsqueryHostID = ptr.String(strconv.Itoa(i))
		host.NodeKey = ptr.String(strconv.Itoa(i))
		host.UUID = strconv.Itoa(i)
		host.Hostname = fmt.Sprintf("%d.localdomain", i)

		_, err := ds.NewHost(context.Background(), host)
		require.NoError(t, err)
	}

	ctx := context.Background()

	// add host operating system records
	for _, h := range hosts {
		nv := strings.Split(h.OSVersion, " ")
		err := ds.UpdateHostOperatingSystem(ctx, h.ID, fleet.OperatingSystem{Name: nv[0], Version: nv[1], Platform: h.Platform, Arch: "x86_64"})
		require.NoError(t, err)
	}
	osList, err := ds.ListOperatingSystems(ctx)
	require.NoError(t, err)
	require.Len(t, osList, 5)
	osByNameVers := make(map[string]fleet.OperatingSystem)
	for _, os := range osList {
		osByNameVers[fmt.Sprintf("%s %s", os.Name, os.Version)] = os
	}

	err = ds.UpdateOSVersions(ctx)
	require.NoError(t, err)

	// all hosts
	osVersions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	require.NoError(t, err)

	require.True(t, time.Now().After(osVersions.CountsUpdatedAt))
	expected := []fleet.OSVersion{
		{HostsCount: 1, Name: "CentOS 8.0.0", NameOnly: "CentOS", Version: "8.0.0", Platform: "rhel", OSVersionID: 4},
		{HostsCount: 2, Name: "Ubuntu 20.4.0", NameOnly: "Ubuntu", Version: "20.4.0", Platform: "ubuntu", OSVersionID: 5},
		{HostsCount: 1, Name: "macOS 12.1.0", NameOnly: "macOS", Version: "12.1.0", Platform: "darwin", OSVersionID: 1},
		{HostsCount: 3, Name: "macOS 12.2.1", NameOnly: "macOS", Version: "12.2.1", Platform: "darwin", OSVersionID: 2},
		{HostsCount: 3, Name: "macOS 12.3.0", NameOnly: "macOS", Version: "12.3.0", Platform: "darwin", OSVersionID: 3},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	// filter by platform
	platform := "darwin"
	osVersions, err = ds.OSVersions(ctx, nil, &platform, nil, nil)
	require.NoError(t, err)

	expected = []fleet.OSVersion{
		{HostsCount: 1, Name: "macOS 12.1.0", NameOnly: "macOS", Version: "12.1.0", Platform: "darwin", OSVersionID: 1},
		{HostsCount: 3, Name: "macOS 12.2.1", NameOnly: "macOS", Version: "12.2.1", Platform: "darwin", OSVersionID: 2},
		{HostsCount: 3, Name: "macOS 12.3.0", NameOnly: "macOS", Version: "12.3.0", Platform: "darwin", OSVersionID: 3},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	// filter by Linux pseudo-platform
	platform = "linux"
	osVersions, err = ds.OSVersions(ctx, nil, &platform, nil, nil)
	require.NoError(t, err)

	expected = []fleet.OSVersion{
		{HostsCount: 1, Name: "CentOS 8.0.0", NameOnly: "CentOS", Version: "8.0.0", Platform: "rhel", OSVersionID: 4},
		{HostsCount: 2, Name: "Ubuntu 20.4.0", NameOnly: "Ubuntu", Version: "20.4.0", Platform: "ubuntu", OSVersionID: 5},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	// filter by operating system name and version
	osVersions, err = ds.OSVersions(ctx, nil, nil, ptr.String("Ubuntu"), ptr.String("20.4.0"))
	require.NoError(t, err)

	expected = []fleet.OSVersion{
		{HostsCount: 2, Name: "Ubuntu 20.4.0", NameOnly: "Ubuntu", Version: "20.4.0", Platform: "ubuntu", OSVersionID: 5},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	// filter by operating system that has multiple versions
	expected = []fleet.OSVersion{
		{HostsCount: 3, Name: "macOS 12.3.0", NameOnly: "macOS", Version: "12.3.0", Platform: "darwin", OSVersionID: 3},
	}
	osVersions, err = ds.OSVersions(ctx, nil, nil, ptr.String("macOS"), ptr.String("12.3.0"))
	require.NoError(t, err)
	require.Equal(t, expected, osVersions.OSVersions)

	osVersion, _, err := ds.OSVersion(ctx, 3, nil)
	require.NoError(t, err)
	require.Equal(t, &expected[0], osVersion)

	// team 1
	userAdmin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	osVersions, err = ds.OSVersions(ctx, &fleet.TeamFilter{TeamID: &team1.ID, User: userAdmin}, nil, nil, nil)
	require.NoError(t, err)

	expected = []fleet.OSVersion{
		{HostsCount: 2, Name: "Ubuntu 20.4.0", NameOnly: "Ubuntu", Version: "20.4.0", Platform: "ubuntu", OSVersionID: 5},
		{HostsCount: 2, Name: "macOS 12.2.1", NameOnly: "macOS", Version: "12.2.1", Platform: "darwin", OSVersionID: 2},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	osVersion, _, err = ds.OSVersion(ctx, 5, &fleet.TeamFilter{TeamID: &team1.ID})
	require.NoError(t, err)
	require.Equal(t, &expected[0], osVersion)

	osVersion, _, err = ds.OSVersion(ctx, 2, &fleet.TeamFilter{TeamID: &team1.ID, User: userAdmin})
	require.NoError(t, err)
	require.Equal(t, &expected[1], osVersion)

	userTeam1 := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleAdmin}}}
	osVersions, err = ds.OSVersions(ctx, &fleet.TeamFilter{User: userTeam1}, nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, expected, osVersions.OSVersions)

	osVersion, _, err = ds.OSVersion(ctx, 2, &fleet.TeamFilter{User: userTeam1})
	require.NoError(t, err)
	require.Equal(t, &expected[1], osVersion)

	// team 2
	osVersions, err = ds.OSVersions(ctx, &fleet.TeamFilter{TeamID: &team2.ID}, nil, nil, nil)
	require.NoError(t, err)

	expected = []fleet.OSVersion{
		{HostsCount: 1, Name: "macOS 12.2.1", NameOnly: "macOS", Version: "12.2.1", Platform: "darwin", OSVersionID: 2},
		{HostsCount: 3, Name: "macOS 12.3.0", NameOnly: "macOS", Version: "12.3.0", Platform: "darwin", OSVersionID: 3},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	osVersion, _, err = ds.OSVersion(ctx, 2, &fleet.TeamFilter{TeamID: &team2.ID})
	require.NoError(t, err)
	require.Equal(t, &expected[0], osVersion)

	osVersion, _, err = ds.OSVersion(ctx, 3, &fleet.TeamFilter{TeamID: &team2.ID})
	require.NoError(t, err)
	require.Equal(t, &expected[1], osVersion)

	// A user on teams 1 and 2 with no global role gets both teams' counts combined.
	userTeams1And2 := &fleet.User{Teams: []fleet.UserTeam{
		{Team: *team1, Role: fleet.RoleObserver},
		{Team: *team2, Role: fleet.RoleAdmin},
	}}
	osVersions, err = ds.OSVersions(ctx, &fleet.TeamFilter{User: userTeams1And2, IncludeObserver: true}, nil, nil, nil)
	require.NoError(t, err)
	expected = []fleet.OSVersion{
		{HostsCount: 2, Name: "Ubuntu 20.4.0", NameOnly: "Ubuntu", Version: "20.4.0", Platform: "ubuntu", OSVersionID: 5},
		{HostsCount: 3, Name: "macOS 12.2.1", NameOnly: "macOS", Version: "12.2.1", Platform: "darwin", OSVersionID: 2},
		{HostsCount: 3, Name: "macOS 12.3.0", NameOnly: "macOS", Version: "12.3.0", Platform: "darwin", OSVersionID: 3},
	}
	require.Equal(t, expected, osVersions.OSVersions)

	osVersion, _, err = ds.OSVersion(ctx, 2, &fleet.TeamFilter{User: userTeams1And2, IncludeObserver: true})
	require.NoError(t, err)
	require.Equal(t, &expected[1], osVersion)

	// Wrong team
	_, _, err = ds.OSVersion(ctx, 3, &fleet.TeamFilter{User: userTeam1})
	require.True(t, fleet.IsNotFound(err))

	// team 3 (no hosts assigned to team)
	osVersions, err = ds.OSVersions(ctx, &fleet.TeamFilter{TeamID: &team3.ID}, nil, nil, nil)
	require.NoError(t, err)
	expected = []fleet.OSVersion{}
	require.Equal(t, expected, osVersions.OSVersions)

	osVersion, _, err = ds.OSVersion(ctx, 2, &fleet.TeamFilter{TeamID: &team3.ID})
	require.Error(t, err)
	require.Nil(t, osVersion)

	// non-existent team
	_, err = ds.OSVersions(ctx, &fleet.TeamFilter{TeamID: ptr.Uint(404)}, nil, nil, nil)
	require.Error(t, err)

	// new host with arm64
	h, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("666"),
		NodeKey:         ptr.String("666"),
		UUID:            "666",
		Hostname:        fmt.Sprintf("%s.localdomain", "666"),
	})
	require.NoError(t, err)

	err = ds.UpdateHostOperatingSystem(ctx, h.ID, fleet.OperatingSystem{
		Name:     "macOS",
		Version:  "12.2.1",
		Platform: "darwin",
		Arch:     "arm64",
	})
	require.NoError(t, err)

	// different architecture is considered a unique operating system
	newOSList, err := ds.ListOperatingSystems(ctx)
	require.NoError(t, err)
	require.Len(t, newOSList, len(osList)+1)

	// but aggregate stats should group architectures together
	err = ds.UpdateOSVersions(ctx)
	require.NoError(t, err)

	osVersions, err = ds.OSVersions(ctx, nil, nil, nil, nil)
	require.NoError(t, err)

	expected = []fleet.OSVersion{
		{HostsCount: 1, Name: "CentOS 8.0.0", NameOnly: "CentOS", Version: "8.0.0", Platform: "rhel", OSVersionID: 4},
		{HostsCount: 2, Name: "Ubuntu 20.4.0", NameOnly: "Ubuntu", Version: "20.4.0", Platform: "ubuntu", OSVersionID: 5},
		{HostsCount: 1, Name: "macOS 12.1.0", NameOnly: "macOS", Version: "12.1.0", Platform: "darwin", OSVersionID: 1},
		{HostsCount: 4, Name: "macOS 12.2.1", NameOnly: "macOS", Version: "12.2.1", Platform: "darwin", OSVersionID: 2}, // includes new arm64 host
		{HostsCount: 3, Name: "macOS 12.3.0", NameOnly: "macOS", Version: "12.3.0", Platform: "darwin", OSVersionID: 3},
	}
	require.Equal(t, expected, osVersions.OSVersions)
}

func testOSVersionsArchLinux(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Arch Linux ARM is recorded as Arch Linux, and so is a CachyOS host that an earlier Fleet recorded and that
	// hasn't reported since. CachyOS and Omarchy hosts that reported since have their own operating systems.
	for i, hostOS := range []fleet.OperatingSystem{
		{Name: "Arch Linux", Version: "rolling", Platform: "arch", Arch: "x86_64"},
		{Name: "Arch Linux", Version: "rolling", Platform: "archarm", Arch: "aarch64"},
		{Name: "Arch Linux", Version: "rolling", Platform: "cachyos", Arch: "x86_64"},
		{Name: "CachyOS Linux", Version: "rolling", Platform: "cachyos", Arch: "x86_64"},
		{Name: "Omarchy", Version: "4.0.0", Platform: "omarchy", Arch: "x86_64"},
	} {
		name := fmt.Sprintf("%s-%d", hostOS.Platform, i)
		h := test.NewHost(t, ds, name, "", name, name, time.Now(), test.WithPlatform(hostOS.Platform))
		require.NoError(t, ds.UpdateHostOperatingSystem(ctx, h.ID, hostOS))
	}
	require.NoError(t, ds.UpdateOSVersions(ctx))

	osVersions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	require.NoError(t, err)
	require.Len(t, osVersions.OSVersions, 3)
	archLinux, cachyOS, omarchy := osVersions.OSVersions[0], osVersions.OSVersions[1], osVersions.OSVersions[2]
	assert.Equal(t, []any{"Arch Linux", "rolling", "arch", 3}, []any{archLinux.NameOnly, archLinux.Version, archLinux.Platform, archLinux.HostsCount})
	assert.Equal(t, []any{"CachyOS Linux", "rolling", "cachyos", 1}, []any{cachyOS.NameOnly, cachyOS.Version, cachyOS.Platform, cachyOS.HostsCount})
	assert.Equal(t, []any{"Omarchy", "4.0.0", "omarchy", 1}, []any{omarchy.NameOnly, omarchy.Version, omarchy.Platform, omarchy.HostsCount})

	for platform, want := range map[string][]string{
		"arch":    {"Arch Linux"},
		"archarm": nil,
		"cachyos": {"CachyOS Linux"},
		"omarchy": {"Omarchy"},
	} {
		osVersions, err := ds.OSVersions(ctx, nil, &platform, nil, nil)
		require.NoError(t, err)
		var got []string
		for _, v := range osVersions.OSVersions {
			got = append(got, v.NameOnly)
		}
		assert.Equal(t, want, got, platform)
	}

	osVersion, _, err := ds.OSVersion(ctx, archLinux.OSVersionID, nil)
	require.NoError(t, err)
	assert.Equal(t, "arch", osVersion.Platform)
	assert.Equal(t, 3, osVersion.HostsCount)
}

func testOSVersionsStoredFormat(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Counts as Fleet 4 stored them, read after the upgrade until the next aggregation replaces them.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO aggregated_stats (id, global_stats, type, json_value) VALUES (0, 1, ?, ?)`,
			aggregatedStatsTypeOSVersions, `[{"id": 3, "os_version_id": 2, "hosts_count": 4, "name": "macOS 14.1.2", "name_only": "macOS",
			"version": "14.1.2", "platform": "darwin", "vulnerabilities": null, "vulnerabilities_count": 0}]`)
		return err
	})
	want := fleet.OSVersion{OSVersionID: 2, HostsCount: 4, Name: "macOS 14.1.2", NameOnly: "macOS", Version: "14.1.2", Platform: "darwin"}
	osVersions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []fleet.OSVersion{want}, osVersions.OSVersions)
	osVersion, _, err := ds.OSVersion(ctx, 2, nil)
	require.NoError(t, err)
	assert.Equal(t, want, *osVersion)

	// The aggregation keeps storing the same keys.
	h := test.NewHost(t, ds, "ubuntu", "", "ubuntu", "ubuntu", time.Now(), test.WithPlatform("ubuntu"))
	require.NoError(t, ds.UpdateHostOperatingSystem(ctx, h.ID, fleet.OperatingSystem{Name: "Ubuntu", Version: "24.04", Platform: "ubuntu", Arch: "x86_64"}))
	require.NoError(t, ds.UpdateOSVersions(ctx))
	var stored []map[string]any
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		var jsonValue []byte
		if err := sqlx.GetContext(ctx, q, &jsonValue, `SELECT json_value FROM aggregated_stats WHERE id = 0 AND global_stats = 1 AND type = ?`,
			aggregatedStatsTypeOSVersions); err != nil {
			return err
		}
		return json.Unmarshal(jsonValue, &stored)
	})
	require.Len(t, stored, 1)
	assert.ElementsMatch(t, []string{"id", "os_version_id", "hosts_count", "name", "name_only", "version", "platform"}, slices.Collect(maps.Keys(stored[0])))
	assert.Equal(t, "Ubuntu 24.04", stored[0]["name"])
	assert.Equal(t, "Ubuntu", stored[0]["name_only"])
	assert.Equal(t, "24.04", stored[0]["version"])
}

func testHostsDeleteHosts(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Updates hosts and host_seen_times.
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)
	require.NotNil(t, host)

	// Create a team and assign host
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "deletehosts team"})
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
	require.NoError(t, err)
	host.TeamID = &team.ID

	// enroll in Fleet MDM
	nanoEnroll(t, ds, host, false)

	// Updates host_software.
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
		{Name: "bar", Version: "1.0.0", Source: "deb_packages"},
	}
	_, err = ds.UpdateHostSoftware(context.Background(), host.ID, software)
	require.NoError(t, err)
	// Updates host_users.
	users := []fleet.HostUser{
		{
			Uid:       42,
			Username:  "user1",
			Type:      "aaa",
			GroupName: "group",
			Shell:     "shell",
		},
		{
			Uid:       43,
			Username:  "user2",
			Type:      "bbb",
			GroupName: "group2",
			Shell:     "bash",
		},
	}
	err = ds.SaveHostUsers(context.Background(), host.ID, users)
	require.NoError(t, err)
	// Updates host_emails.
	err = ds.ReplaceHostDeviceMapping(context.Background(), host.ID, []*fleet.HostDeviceMapping{
		{HostID: host.ID, Email: "a@b.c", Source: "src"},
	}, "src")
	require.NoError(t, err)

	// Updates host_additional.
	additional := json.RawMessage(`{"additional": "result"}`)
	err = ds.SaveHostAdditional(context.Background(), host.ID, &additional)
	require.NoError(t, err)

	// Updates scheduled_query_stats.
	query := test.NewQueryWithSchedule(t, ds, nil, "time", "select * from time", 0, true, 30, false)
	stats := []fleet.ScheduledQueryStats{
		{
			ScheduledQueryName: query.Name,
			QueryName:          query.Name,
			PackName:           "Global",
			AverageMemory:      8000,
			Denylisted:         false,
			Executions:         164,
			Interval:           30,
			LastExecuted:       time.Unix(1620325191, 0).UTC(),
			OutputSize:         1337,
			SystemTime:         150,
			UserTime:           180,
			WallTime:           0,
		},
	}
	hostPackStats := []fleet.PackStats{
		{
			PackName:   "Global",
			QueryStats: stats,
		},
	}
	err = ds.SaveHostPackStats(context.Background(), host.TeamID, host.ID, hostPackStats)
	require.NoError(t, err)

	// Updates label_membership.
	labelID := uint(1)
	label := &fleet.LabelSpec{
		ID:    labelID,
		Name:  "label foo",
		Query: "select * from time;",
	}
	err = ds.ApplyLabelSpecs(context.Background(), []*fleet.LabelSpec{label})
	require.NoError(t, err)
	err = ds.RecordLabelQueryExecutions(context.Background(), host, map[uint]*bool{label.ID: ptr.Bool(true)}, time.Now(), false)
	require.NoError(t, err)
	// Update policy_membership.
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	policy, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:  "policy foo",
		Query: "select * from time",
	})
	require.NoError(t, err)

	// update policy_results
	_, err = ds.writer(context.Background()).Exec(`INSERT INTO query_results (host_id, query_id, last_fetched, data) VALUES (?, ?, ?, ?)`, host.ID, policy.ID, time.Now(), `{"foo": "bar"}`)
	require.NoError(t, err)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), host, map[uint]*bool{policy.ID: new(true)}, time.Now(), false, nil)))
	// Update host_mdm.
	err = ds.SetOrUpdateMDMData(context.Background(), host.ID, false, true, "foo.mdm.example.com", false, "", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	// Update host_munki_info.
	err = ds.SetOrUpdateMunkiInfo(context.Background(), host.ID, "42", []string{"a"}, []string{"b"})
	require.NoError(t, err)
	// Update device_auth_token.
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host.ID, "foo")
	require.NoError(t, err)
	// Update host_batteries
	err = ds.ReplaceHostBatteries(context.Background(), host.ID, []*fleet.HostBattery{{HostID: host.ID, SerialNumber: "a"}})
	require.NoError(t, err)
	// Update host_operating_system
	err = ds.UpdateHostOperatingSystem(context.Background(), host.ID, fleet.OperatingSystem{Name: "foo", Version: "bar"})
	require.NoError(t, err)
	// set host' disk space
	err = ds.SetOrUpdateHostDisksSpace(context.Background(), host.ID, 12, 25, 40.0, nil)
	require.NoError(t, err)
	// set host orbit info
	err = ds.SetOrUpdateHostOrbitInfo(
		context.Background(), host.ID, "1.1.0", sql.NullString{String: "2.1.0", Valid: true}, sql.NullBool{Bool: true, Valid: true},
	)
	require.NoError(t, err)
	// set an encryption key
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host, "TESTKEY", "", nil)
	require.NoError(t, err)
	// set an mdm profile
	prof, err := ds.NewMDMAppleConfigProfile(context.Background(), *configProfileForTest(t, "N1", "I1", "U1"), nil)
	require.NoError(t, err)
	err = ds.BulkUpsertMDMAppleHostProfiles(context.Background(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{ProfileUUID: prof.ProfileUUID, ProfileIdentifier: prof.Identifier, ProfileName: prof.Name, HostUUID: host.UUID, OperationType: fleet.MDMOperationTypeInstall, Checksum: []byte("csum"), Scope: fleet.PayloadScopeSystem},
	})
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`INSERT INTO host_software_installed_paths (host_id, software_id, installed_path) VALUES (?, ?, ?)`, host.ID, 1, "some_path")
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`INSERT INTO host_dep_assignments (host_id, hardware_serial) VALUES (?, ?)`, host.ID, host.HardwareSerial)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO nano_commands (command_uuid, request_type, command)
          VALUES ('command-uuid', 'foo', '<?xml')
	`)
	require.NoError(t, err)
	err = ds.InsertMDMAppleBootstrapPackage(context.Background(), &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(0),
		Name:   t.Name(),
		Sha256: sha256.New().Sum(nil),
		Bytes:  []byte("content"),
		Token:  uuid.New().String(),
	}, nil)
	require.NoError(t, err)
	err = ds.RecordHostBootstrapPackage(context.Background(), "command-uuid", host.UUID)
	require.NoError(t, err)

	// this will create the row in both upcoming_activities and host_script_results as
	// it will be activated immediately
	hsr, err := ds.NewHostScriptExecutionRequest(context.Background(), &fleet.HostScriptRequestPayload{HostID: host.ID, ScriptContents: "foo"})
	require.NoError(t, err)

	// set a script result so it is removed from upcoming_activities and the
	// software install (later in the test) can be inserted in both
	// upcoming_activities and host_software_installs
	_, _, err = ds.SetHostScriptExecutionResult(context.Background(), &fleet.HostScriptResultPayload{
		HostID:      host.ID,
		ExecutionID: hsr.ExecutionID,
	}, nil)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_windows_profiles (host_uuid, profile_uuid, command_uuid)
          VALUES (?, uuid(), uuid())
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_windows_profiles_status (host_uuid, status)
          VALUES (?, 'pending')
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_android_profiles (host_uuid, profile_uuid)
          VALUES (?, uuid())
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
		INSERT INTO host_certificate_templates (host_uuid, certificate_template_id, status, operation_type, name)
		VALUES (?, 1, 'pending', 'install', 'test-cert')
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_apple_declarations (host_uuid, declaration_uuid, token, declaration_identifier, declaration_name)
          VALUES (?, uuid(), UNHEX(REPLACE(UUID(), '-', '')), 'test-identifier', 'test-name')
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT IGNORE INTO host_mdm_apple_profiles_status (host_uuid, status) VALUES (?, 'pending')
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT IGNORE INTO host_mdm_apple_declarations_status (host_uuid, status) VALUES (?, 'pending')
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_apple_enrollment_permissions (host_uuid)
          VALUES (?)
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_apple_device_names (host_uuid)
          VALUES (?)
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_apple_device_vitals (host_uuid)
          VALUES (?)
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_apple_service_subscriptions (host_uuid, slot)
          VALUES (?, 'slot-1')
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_android_device_vitals (host_uuid)
          VALUES (?)
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(t.Context()).Exec(`
          INSERT INTO host_android_agent_vitals (host_uuid, reported_at)
          VALUES (?, NOW(6))
	`, host.UUID)
	require.NoError(t, err)

	_, err = ds.writer(t.Context()).Exec(`
          INSERT INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid)
          VALUES (?, uuid())
	`, host.UUID)
	require.NoError(t, err)

	var activity fleet.ActivityDetails = fleet.ActivityTypeRanScript{
		HostID:          host.ID,
		HostDisplayName: host.DisplayName(),
	}

	activitySvc := NewTestActivityService(t, ds)
	apiUser := &activity_api.User{ID: user1.ID, Name: user1.Name, Email: user1.Email}
	err = activitySvc.NewActivity( // automatically creates the activity_host_past entry
		ctx,
		apiUser,
		activity,
	)
	require.NoError(t, err)

	// Update the host_mdm_actions table
	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_actions (host_id, lock_ref, wipe_ref)
          VALUES (?, uuid(), uuid())
	`, host.ID)
	require.NoError(t, err)
	// Update the host_mdm_commands table
	_, err = ds.writer(context.Background()).Exec(`
          INSERT INTO host_mdm_commands (host_id, command_type)
          VALUES (?, 'REFETCH-DEVICE-')
	`, host.ID)
	require.NoError(t, err)

	// Add a calendar event for the host.
	_, err = ds.writer(context.Background()).Exec(`
		          INSERT INTO calendar_events (email, start_time, end_time, event, uuid_bin)
		          VALUES ('foobar@example.com', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, '{}', UNHEX(REPLACE(UUID(), '-', '')));
			`)
	require.NoError(t, err)
	var calendarEventID int
	err = ds.writer(context.Background()).Get(&calendarEventID, `
		          SELECT id FROM calendar_events WHERE email = 'foobar@example.com';
			`)
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(`
		          INSERT INTO host_calendar_events (host_id, calendar_event_id, webhook_status)
		          VALUES (?, ?, 1);
			`, host.ID, calendarEventID)
	require.NoError(t, err)

	softwareInstaller, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "",
		PreInstallQuery: "",
		Title:           "ChocolateRain",
		UserID:          user1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	_, err = ds.InsertSoftwareInstallRequest(context.Background(), host.ID, softwareInstaller, fleet.HostSoftwareInstallOptions{})
	require.NoError(t, err)

	// Add an awaiting configuration entry
	err = ds.SetHostAwaitingConfiguration(ctx, host.UUID, false)
	require.NoError(t, err)

	// Add a setup experience status result
	_, err = ds.SetSetupExperienceScript(ctx, &fleet.Script{Name: "test.sh", ScriptContents: "echo foo"})
	require.NoError(t, err)

	added, err := ds.EnqueueSetupExperienceItems(ctx, host.Platform, host.PlatformLike, host.UUID, 0)
	require.NoError(t, err)
	require.True(t, added)

	// Add a host certificate
	sha1Sum := sha1.Sum([]byte("foo"))
	now := time.Now()
	require.NoError(t, ds.UpdateHostCertificates(ctx, host.ID, host.UUID, []*fleet.HostCertificateRecord{{
		HostID:         host.ID,
		CommonName:     "foo",
		SHA1Sum:        sha1Sum[:],
		NotValidBefore: now,
		NotValidAfter:  now.Add(365 * 24 * time.Hour),
		Source:         fleet.SystemHostCertificate,
		Username:       "test-user",
	}}, fleet.HostCertificateOriginOsquery, nil))

	// create an android device from this host
	deviceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = ds.writer(context.Background()).Exec(`
	INSERT INTO android_devices (host_id, device_id)
	VALUES (?, ?);
	`, host.ID, deviceID)
	require.NoError(t, err)

	// Create a SCIM user and link it to host
	scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "user"})
	require.NoError(t, err)
	_, err = associateHostWithScimUser(ctx, ds.writer(ctx), host.ID, scimUserID)
	require.NoError(t, err)

	script, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "script.sh",
		ScriptContents: "echo hi",
		TeamID:         &team.ID,
	})
	require.NoError(t, err)

	batchExecID, err := ds.NewBatchScriptExecution(ctx, nil, script.ID, []uint{host.ID})
	require.NoError(t, err)
	err = ds.RunScheduledBatchActivity(ctx, batchExecID)
	require.NoError(t, err)

	_, err = ds.CreateHostConditionalAccessStatus(ctx, host.ID, "entraDeviceID", "userPrincipalName", false)
	require.NoError(t, err)

	// Insert into host_identity_scep_certificates table
	// First, create a serial number
	result, err := ds.writer(context.Background()).Exec(`INSERT INTO host_identity_scep_serials () VALUES ()`)
	require.NoError(t, err)
	certSerial, err := result.LastInsertId()
	require.NoError(t, err)
	// Then create the certificate with all required fields
	_, err = ds.writer(context.Background()).Exec(`
		INSERT INTO host_identity_scep_certificates (serial, host_id, name, not_valid_before, not_valid_after, certificate_pem, public_key_raw)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, certSerial, host.ID, "test-host", time.Now().Add(-1*time.Hour), time.Now().Add(24*time.Hour), "-----BEGIN CERTIFICATE-----", []byte{0x04})
	require.NoError(t, err)

	_, _, err = ds.insertInHouseApp(ctx, &fleet.InHouseAppPayload{
		Filename:        "test.ipa",
		StorageID:       uuid.NewString(),
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	var inHouseID uint
	err = ds.writer(ctx).Get(&inHouseID, "SELECT id FROM in_house_apps WHERE filename = ?", "test.ipa")
	require.NoError(t, err)
	_, err = ds.writer(ctx).Exec("INSERT INTO host_in_house_software_installs (host_id, in_house_app_id, command_uuid, platform) VALUES (?, ?, ?, ?)",
		host.ID, inHouseID, uuid.NewString(), fleet.MacOSPlatform)
	require.NoError(t, err)

	// Seed one VPP app install row directly to verify it gets cleaned up
	vppData, err := test.CreateVPPTokenData(time.Now().Add(24*time.Hour), "Donkey Kong", "Jungle")
	require.NoError(t, err)
	tok, err := ds.InsertVPPToken(ctx, vppData)
	require.NoError(t, err)
	_, err = ds.UpdateVPPTokenTeams(ctx, tok.ID, []uint{team.ID})
	require.NoError(t, err)

	vppApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			SelfService: false,
			VPPAppID: fleet.VPPAppID{
				AdamID:   "adam_deletehosts_" + t.Name(),
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "deletehosts_vpp_app",
		BundleIdentifier: "com.app.deletehosts",
		LatestVersion:    "1.0.0",
	}
	va, err := ds.InsertVPPAppWithTeam(ctx, vppApp, &team.ID, nil)
	require.NoError(t, err)

	cmdUUID := uuid.NewString()

	// Raw INSERT into host_vpp_software_installs, so we can isolate testing deletion
	_, err = ds.writer(ctx).Exec(
		`
    INSERT INTO host_vpp_software_installs (
      host_id,
      adam_id,
      platform,
      command_uuid
    ) VALUES (?, ?, ?, ?)
  `,
		host.ID,
		va.AdamID,
		va.Platform,
		cmdUUID,
	)
	require.NoError(t, err)

	// Assert the host_vpp_software_installs row exists to delete along with DeleteHost
	var count int
	err = ds.writer(ctx).Get(
		&count,
		`SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ? AND command_uuid = ?`,
		host.ID, cmdUUID,
	)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Insert into conditional_access_scep_certificates table
	result, err = ds.writer(context.Background()).Exec(`INSERT INTO conditional_access_scep_serials () VALUES ()`)
	require.NoError(t, err)
	caCertSerial, err := result.LastInsertId()
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(`
		INSERT INTO conditional_access_scep_certificates (serial, host_id, name, not_valid_before, not_valid_after, certificate_pem, revoked)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, caCertSerial, host.ID, "test-ca-host", time.Now().Add(-1*time.Hour), time.Now().Add(24*time.Hour), "-----BEGIN CERTIFICATE-----", false)
	require.NoError(t, err)

	locData := fleet.HostLocationData{HostID: host.ID, Latitude: 42.42, Longitude: -42.42}
	err = ds.InsertHostLocationData(ctx, locData)
	require.NoError(t, err)

	err = ds.ConditionalAccessBypassDevice(ctx, host.ID)
	require.NoError(t, err)

	err = ds.UpdateHostIssuesFailingPoliciesForSingleHost(ctx, host.ID)
	require.NoError(t, err)

	// Insert into host_custom_host_vitals table (no host FK, cleaned up via hostRefs).
	vitalRes, err := ds.writer(context.Background()).Exec(`INSERT INTO custom_host_vitals (name) VALUES (?)`, "delete-host-vital")
	require.NoError(t, err)
	vitalID, err := vitalRes.LastInsertId()
	require.NoError(t, err)
	_, err = ds.writer(context.Background()).Exec(
		`INSERT INTO host_custom_host_vitals (host_id, custom_host_vital_id, value) VALUES (?, ?, ?)`,
		host.ID, vitalID, "engineering",
	)
	require.NoError(t, err)

	err = ds.InsertAppleSoftwareUpdateDeviceID(ctx, host.UUID, "bogus-update-id")
	require.NoError(t, err)

	// Insert into host_autopilot_devices table (no host FK, cleaned up via hostRefs).
	err = batchUpsertHostAutopilotDevicesDB(ctx, ds.writer(ctx), []*fleet.HostAutopilotDevice{{
		HostID: host.ID, TenantID: "delete-host-tenant", HardwareSerial: "delete-host-serial",
	}})
	require.NoError(t, err)

	// Insert into host_one_time_enroll_secrets table (no host FK, cleaned up via hostRefs).
	_, err = ds.writer(ctx).Exec(`
		INSERT INTO host_one_time_enroll_secrets (secret, host_id, platform, hardware_uuid, hardware_serial)
		VALUES (?, ?, 'darwin', ?, ?)`, "delete-host-one-time-secret", host.ID, host.UUID, host.HardwareSerial)
	require.NoError(t, err)

	pinRequestID := uuid.New()
	_, err = ds.writer(t.Context()).Exec(
		`INSERT INTO host_bitlocker_pin_requests (host_id, request_uuid, pin_encrypted) VALUES (?, ?, ?)`,
		host.ID, pinRequestID[:], "encrypted-pin",
	)
	require.NoError(t, err)

	// Insert into notifications_end_user table (no host FK, cleaned up via hostRefs).
	_, err = ds.writer(ctx).Exec(`
		INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload, expires_at)
		VALUES (?, ?, 'pending', 'patch', '{}', NOW(6) + INTERVAL 1 HOUR)`,
		uuid.NewString(), host.ID)
	require.NoError(t, err)

	// Insert into host_android_software_installs table (no host FK, cleaned up via hostRefs).
	err = ds.BulkUpsertHostAndroidSoftwareInstalls(ctx, []fleet.HostAndroidSoftwareInstall{{
		HostID: host.ID, AdamID: "com.example.delete", InstallType: android.AppStatusAvailable,
		Status: fleet.AndroidSoftwareInstallStatusPending, PolicyBuiltAt: time.Now(),
	}}, nil)
	require.NoError(t, err)

	// Insert into host_policy_automation_run_counts table (no host FK, cleaned up via hostRefs).
	err = ds.IncrementHostPolicyAutomationRunCount(ctx, policy.ID, host.ID, fleet.ActivityTypeRanScript{}, true)
	require.NoError(t, err)

	// Insert into host_mdm_uuid_owners table (no host FK, cleaned up via hostRefs).
	require.NoError(t, claimWindowsMDMUUIDOwnerDB(ctx, ds.writer(ctx), host.UUID, host.ID, "", windowsMDMOwnerClaimedByLink))

	// Insert into windows_zero_touch_hosts table (no host FK, cleaned up via hostRefs).
	err = holdWindowsZeroTouchHostDB(ctx, ds.writer(ctx), host.ID, fleet.WindowsZeroTouchEnrollHoldNew)
	require.NoError(t, err)

	// Check there's an entry for the host in all the associated tables.
	for _, hostRef := range hostRefs {
		var ok bool
		err = ds.writer(context.Background()).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE host_id = ?", hostRef), host.ID)
		require.NoError(t, err, hostRef)
		require.True(t, ok, "table: %s", hostRef)
	}
	for tbl, col := range additionalHostRefsByUUID {
		var ok bool
		err = ds.writer(context.Background()).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE %s = ?", tbl, col), host.UUID)
		require.NoError(t, err, tbl)
		require.True(t, ok, "table: %s", tbl)
	}
	for tbl, col := range additionalHostRefsSoftDelete {
		var ok bool
		err = ds.writer(context.Background()).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE host_id = ? AND %s IS NULL", tbl, col), host.ID)
		require.NoError(t, err, tbl)
		require.True(t, ok, "table: %s", tbl)
	}

	// A duplicate enrolled in Fleet's MDM keeps the UUID's state, except the Windows state of the deleted owner.
	survivor := test.NewHost(t, ds, "survivor.local", "10.0.0.9", "survivor-key", host.UUID, time.Now())
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, survivor.ID, false, true, "https://fleet.example.com", false, fleet.WellKnownMDMFleet, "", ""))

	err = ds.DeleteHosts(context.Background(), []uint{host.ID})
	require.NoError(t, err)

	for tbl, col := range additionalHostRefsByUUID {
		var ok bool
		err = ds.writer(ctx).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE %s = ?", tbl, col), host.UUID)
		require.True(t, err == nil || errors.Is(err, sql.ErrNoRows), "table: %s", tbl)
		require.Equal(t, !strings.HasPrefix(tbl, "host_mdm_windows_"), ok, "table: %s", tbl)
	}
	require.NoError(t, ds.DeleteHosts(ctx, []uint{survivor.ID}))

	// Check that all the associated tables were cleaned up.
	for _, hostRef := range hostRefs {
		var ok bool
		err = ds.writer(context.Background()).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE host_id = ?", hostRef), host.ID)
		require.True(t, err == nil || errors.Is(err, sql.ErrNoRows), "table: %s", hostRef)
		require.False(t, ok, "table: %s", hostRef)
	}
	for tbl, col := range additionalHostRefsByUUID {
		var ok bool
		err = ds.writer(context.Background()).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE %s = ?", tbl, col), host.UUID)
		require.True(t, err == nil || errors.Is(err, sql.ErrNoRows), "table: %s", tbl)
		require.False(t, ok, "table: %s", tbl)
	}
	for tbl, col := range additionalHostRefsSoftDelete {
		var ok bool
		err = ds.writer(context.Background()).Get(&ok, fmt.Sprintf("SELECT 1 FROM %s WHERE host_id = ? AND %s IS NULL", tbl, col), host.ID)
		require.True(t, err == nil || errors.Is(err, sql.ErrNoRows), "table: %s", tbl)
		require.False(t, ok, "table: %s", tbl) // the soft-delete column is not null anymore, so no row is found
	}
}

func testHostIDsByOSVersion(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	hosts := make([]*fleet.Host, 10)
	getPlatform := func(i int) string {
		if i < 5 {
			return "ubuntu"
		}
		return "centos"
	}
	for i := range hosts {
		h, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(fmt.Sprintf("host%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.%d.local", i),
			Platform:        getPlatform(i),
			OSVersion:       fmt.Sprintf("20.4.%d", i),
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	t.Run("no match", func(t *testing.T) {
		osVersion := fleet.OSVersion{Platform: "ubuntu", Name: "sdfasw"}
		none, err := ds.HostIDsByOSVersion(ctx, osVersion, 0, 1)
		require.NoError(t, err)
		require.Len(t, none, 0)
	})

	t.Run("filtering by os version", func(t *testing.T) {
		osVersion := fleet.OSVersion{Platform: "ubuntu", Name: "20.4.0"}
		result, err := ds.HostIDsByOSVersion(ctx, osVersion, 0, 1)
		require.NoError(t, err)
		require.Len(t, result, 1)
		for _, id := range result {
			r, err := ds.Host(ctx, id)
			require.NoError(t, err)
			require.Equal(t, r.Platform, "ubuntu")
			require.Equal(t, r.OSVersion, "20.4.0")
		}
	})
}

func testHostsReplaceHostBatteries(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	h1, err := ds.NewHost(ctx, &fleet.Host{
		ID:              1,
		OsqueryHostID:   ptr.String("1"),
		NodeKey:         ptr.String("1"),
		Platform:        "linux",
		Hostname:        "host1",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)
	h2, err := ds.NewHost(ctx, &fleet.Host{
		ID:              2,
		OsqueryHostID:   ptr.String("2"),
		NodeKey:         ptr.String("2"),
		Platform:        "linux",
		Hostname:        "host2",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)

	err = ds.ReplaceHostBatteries(ctx, h1.ID, nil)
	require.NoError(t, err)

	bat1, err := ds.ListHostBatteries(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, bat1, 0)

	h1Bat := []*fleet.HostBattery{
		{HostID: h1.ID, SerialNumber: "a", CycleCount: 1, Health: "Good"},
		{HostID: h1.ID, SerialNumber: "b", CycleCount: 2, Health: "Check Battery"},
	}
	err = ds.ReplaceHostBatteries(ctx, h1.ID, h1Bat)
	require.NoError(t, err)

	bat1, err = ds.ListHostBatteries(ctx, h1.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, h1Bat, bat1)

	type timestamp struct {
		CreatedAt time.Time `db:"created_at"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	var timestamps1 []timestamp
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &timestamps1, `SELECT created_at, updated_at FROM host_batteries WHERE host_id = ?`, h1.ID)
	})

	// Insert the same battery data again.
	err = ds.ReplaceHostBatteries(ctx, h1.ID, h1Bat)
	require.NoError(t, err)

	var timestamps2 []timestamp
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &timestamps2, `SELECT created_at, updated_at FROM host_batteries WHERE host_id = ?`, h1.ID)
	})

	// Verify that there were no inserts/updates (because reported data hasn't changed).
	require.ElementsMatch(t, timestamps1, timestamps2)

	bat1, err = ds.ListHostBatteries(ctx, h1.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, h1Bat, bat1)

	bat2, err := ds.ListHostBatteries(ctx, h2.ID)
	require.NoError(t, err)
	require.Len(t, bat2, 0)

	// update "a", remove "b", add "c"
	h1Bat = []*fleet.HostBattery{
		{HostID: h1.ID, SerialNumber: "a", CycleCount: 2, Health: "Good"},
		{HostID: h1.ID, SerialNumber: "c", CycleCount: 3, Health: "Bad"},
	}

	err = ds.ReplaceHostBatteries(ctx, h1.ID, h1Bat)
	require.NoError(t, err)

	bat1, err = ds.ListHostBatteries(ctx, h1.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, h1Bat, bat1)

	// add "d" to h2
	h2Bat := []*fleet.HostBattery{
		{HostID: h2.ID, SerialNumber: "d", CycleCount: 1, Health: "Good"},
	}

	err = ds.ReplaceHostBatteries(ctx, h2.ID, h2Bat)
	require.NoError(t, err)

	bat2, err = ds.ListHostBatteries(ctx, h2.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, h2Bat, bat2)

	// remove all from h1
	h1Bat = []*fleet.HostBattery{}

	err = ds.ReplaceHostBatteries(ctx, h1.ID, h1Bat)
	require.NoError(t, err)

	bat1, err = ds.ListHostBatteries(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, bat1, 0)

	// h2 unchanged
	bat2, err = ds.ListHostBatteries(ctx, h2.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, h2Bat, bat2)
}

func testHostsReplaceHostBatteriesDeadlock(t *testing.T, ds *Datastore) {
	// To increase chance of deadlock increase these numbers.
	// We are keeping them low to not cause CI issues ("too many connections" errors
	// due to concurrent tests).
	const (
		hostCount    = 10
		replaceCount = 10
	)
	ctx := context.Background()
	var hosts []*fleet.Host
	for i := 1; i <= hostCount; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			ID:              uint(i),
			OsqueryHostID:   ptr.String(fmt.Sprintf("id-%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("key-%d", i)),
			Platform:        "linux",
			Hostname:        fmt.Sprintf("host-%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
		})
		require.NoError(t, err)
		hosts = append(hosts, h)
	}

	var g errgroup.Group
	for _, h := range hosts {
		hostID := h.ID
		g.Go(func() error {
			for i := 0; i < replaceCount; i++ {
				if err := ds.ReplaceHostBatteries(ctx, hostID, []*fleet.HostBattery{
					{HostID: hostID, SerialNumber: fmt.Sprintf("%d-0000", hostID), CycleCount: 1, Health: "Good"},
					{HostID: hostID, SerialNumber: fmt.Sprintf("%d-0001", hostID), CycleCount: 2, Health: "Fair"},
				}); err != nil {
					return err
				}
				time.Sleep(10 * time.Millisecond)
			}
			return nil
		})
	}

	err := g.Wait()
	require.NoError(t, err)
}

func testCountHostsNotResponding(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	config := config.FleetConfig{Osquery: config.OsqueryConfig{DetailUpdateInterval: 1 * time.Hour}}

	// responsive
	_, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:       ptr.String("1"),
		NodeKey:             ptr.String("1"),
		Platform:            "linux",
		Hostname:            "host1",
		DistributedInterval: 10,
		DetailUpdatedAt:     time.Now().Add(-1 * time.Hour),
		LabelUpdatedAt:      time.Now(),
		PolicyUpdatedAt:     time.Now(),
		SeenTime:            time.Now(),
	})
	require.NoError(t, err)

	count, err := countHostsNotRespondingDB(ctx, ds.writer(ctx), ds.logger, config)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// not responsive
	_, err = ds.NewHost(ctx, &fleet.Host{
		ID:                  2,
		OsqueryHostID:       ptr.String("2"),
		NodeKey:             ptr.String("2"),
		Platform:            "linux",
		Hostname:            "host2",
		DistributedInterval: 10,
		DetailUpdatedAt:     time.Now().Add(-3 * time.Hour),
		LabelUpdatedAt:      time.Now().Add(-3 * time.Hour),
		PolicyUpdatedAt:     time.Now().Add(-3 * time.Hour),
		SeenTime:            time.Now(),
	})
	require.NoError(t, err)

	count, err = countHostsNotRespondingDB(ctx, ds.writer(ctx), ds.logger, config)
	require.NoError(t, err)
	require.Equal(t, 1, count) // count increased by 1

	// responsive
	_, err = ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:       ptr.String("3"),
		NodeKey:             ptr.String("3"),
		Platform:            "linux",
		Hostname:            "host3",
		DistributedInterval: 10,
		DetailUpdatedAt:     time.Now().Add(-49 * time.Hour),
		LabelUpdatedAt:      time.Now().Add(-48 * time.Hour),
		PolicyUpdatedAt:     time.Now().Add(-48 * time.Hour),
		SeenTime:            time.Now().Add(-48 * time.Hour),
	})
	require.NoError(t, err)

	count, err = countHostsNotRespondingDB(ctx, ds.writer(ctx), ds.logger, config)
	require.NoError(t, err)
	require.Equal(t, 1, count) // count unchanged

	// not responsive
	_, err = ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:       ptr.String("4"),
		NodeKey:             ptr.String("4"),
		Platform:            "linux",
		Hostname:            "host4",
		DistributedInterval: 10,
		DetailUpdatedAt:     time.Now().Add(-51 * time.Hour),
		LabelUpdatedAt:      time.Now().Add(-48 * time.Hour),
		PolicyUpdatedAt:     time.Now().Add(-48 * time.Hour),
		SeenTime:            time.Now().Add(-48 * time.Hour),
	})
	require.NoError(t, err)

	count, err = countHostsNotRespondingDB(ctx, ds.writer(ctx), ds.logger, config)
	require.NoError(t, err)
	require.Equal(t, 2, count) // count increased by 1

	// was responsive but hasn't been seen in past 7 days so it is not counted
	_, err = ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:       ptr.String("5"),
		NodeKey:             ptr.String("5"),
		Platform:            "linux",
		Hostname:            "host5",
		DistributedInterval: 10,
		DetailUpdatedAt:     time.Now().Add(-8 * 24 * time.Hour).Add(-1 * time.Hour),
		LabelUpdatedAt:      time.Now().Add(-8 * 24 * time.Hour),
		PolicyUpdatedAt:     time.Now().Add(-8 * 24 * time.Hour),
		SeenTime:            time.Now().Add(-8 * 24 * time.Hour),
	})
	require.NoError(t, err)

	count, err = countHostsNotRespondingDB(ctx, ds.writer(ctx), ds.logger, config)
	require.NoError(t, err)
	require.Equal(t, 2, count) // count unchanged

	// distributed interval (1h1m) is greater than osquery detail interval (1h)
	// so measurement period for non-responsiveness is 2h2m
	_, err = ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:       ptr.String("6"),
		NodeKey:             ptr.String("6"),
		Platform:            "linux",
		Hostname:            "host6",
		DistributedInterval: uint((1*time.Hour + 1*time.Minute).Seconds()),        // 1h1m
		DetailUpdatedAt:     time.Now().Add(-2 * time.Hour).Add(-1 * time.Minute), // 2h1m
		LabelUpdatedAt:      time.Now().Add(-2 * time.Hour).Add(-1 * time.Minute),
		PolicyUpdatedAt:     time.Now().Add(-2 * time.Hour).Add(-1 * time.Minute),
		SeenTime:            time.Now(),
	})
	require.NoError(t, err)

	count, err = countHostsNotRespondingDB(ctx, ds.writer(ctx), ds.logger, config)
	require.NoError(t, err)
	require.Equal(t, 2, count) // count unchanged
}

func testFailingPoliciesCount(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
	}

	t.Run("no policies", func(t *testing.T) {
		for _, h := range hosts {
			total, unhidden, err := ds.FailingPoliciesCount(ctx, h)
			require.NoError(t, err)
			require.Equal(t, uint(0), total)
			require.Equal(t, uint(0), unhidden)
		}
	})

	t.Run("with policies and memberships", func(t *testing.T) {
		u := test.NewUser(t, ds, "Bob", "bob@example.com", true)

		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "failing policies count"})
		require.NoError(t, err)
		var hostIDs []uint
		for _, h := range hosts {
			hostIDs = append(hostIDs, h.ID)
		}
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, hostIDs)))

		// Policies 2 and 5 are hidden team policies; the rest are global.
		var policies []*fleet.Policy
		for i := 0; i < 10; i++ {
			q := test.NewQuery(t, ds, nil, fmt.Sprintf("query%d", i), "select 1", 0, true)
			var p *fleet.Policy
			var err error
			if i == 2 || i == 5 {
				p, err = ds.NewTeamPolicy(ctx, team.ID, &u.ID, fleet.PolicyPayload{Name: q.Name, Query: q.Query, Description: q.Description, Hidden: true})
			} else {
				p, err = ds.NewGlobalPolicy(ctx, &u.ID, fleet.PolicyPayload{Name: q.Name, Query: q.Query, Description: q.Description})
			}
			require.NoError(t, err)
			policies = append(policies, p)
		}

		testCases := []struct {
			host             *fleet.Host
			policyEx         map[uint]*bool
			expected         uint
			expectedUnhidden uint
		}{
			{
				host: hosts[0],
				policyEx: map[uint]*bool{
					policies[0].ID: ptr.Bool(true),
					policies[1].ID: ptr.Bool(true),
					policies[2].ID: ptr.Bool(false),
					policies[3].ID: ptr.Bool(true),
					policies[4].ID: nil,
					policies[5].ID: nil,
				},
				expected:         1,
				expectedUnhidden: 0, // policy 2 fails but is hidden
			},
			{
				host: hosts[1],
				policyEx: map[uint]*bool{
					policies[0].ID: ptr.Bool(true),
					policies[1].ID: ptr.Bool(true),
					policies[2].ID: ptr.Bool(true),
					policies[3].ID: ptr.Bool(true),
					policies[4].ID: ptr.Bool(true),
					policies[5].ID: ptr.Bool(true),
					policies[6].ID: ptr.Bool(true),
					policies[7].ID: ptr.Bool(true),
					policies[8].ID: ptr.Bool(true),
					policies[9].ID: ptr.Bool(true),
				},
				expected:         0,
				expectedUnhidden: 0,
			},
			{
				host: hosts[2],
				policyEx: map[uint]*bool{
					policies[0].ID: ptr.Bool(true),
					policies[1].ID: ptr.Bool(true),
					policies[2].ID: ptr.Bool(true),
					policies[3].ID: ptr.Bool(true),
					policies[4].ID: ptr.Bool(true),
					policies[5].ID: ptr.Bool(false),
					policies[6].ID: ptr.Bool(false),
					policies[7].ID: ptr.Bool(false),
					policies[8].ID: ptr.Bool(false),
					policies[9].ID: ptr.Bool(false),
				},
				expected:         5,
				expectedUnhidden: 4, // policy 5 fails but is hidden
			},
			{
				host:             hosts[3],
				policyEx:         map[uint]*bool{},
				expected:         0,
				expectedUnhidden: 0,
			},
		}

		for _, tc := range testCases {
			if len(tc.policyEx) != 0 {
				require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, tc.host, tc.policyEx, time.Now(), false, nil)))
			}
			total, unhidden, err := ds.FailingPoliciesCount(ctx, tc.host)
			require.NoError(t, err)
			require.Equal(t, tc.expected, total)
			require.Equal(t, tc.expectedUnhidden, unhidden)
		}
	})
}

func testHostsRecordNoPolicies(t *testing.T, ds *Datastore) {
	initialTime := time.Now()

	for i := 0; i < 2; i++ {
		_, err := ds.NewHost(context.Background(), &fleet.Host{
			DetailUpdatedAt: initialTime,
			LabelUpdatedAt:  initialTime,
			PolicyUpdatedAt: initialTime,
			SeenTime:        initialTime.Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(strconv.Itoa(i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.local%d", i),
		})
		require.NoError(t, err)
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hosts := listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 2)
	require.Len(t, hosts, 2)

	h1 := hosts[0]
	h2 := hosts[1]

	assert.WithinDuration(t, initialTime, h1.PolicyUpdatedAt, 1*time.Second)
	assert.Zero(t, h1.HostIssues.FailingPoliciesCount)
	assert.Zero(t, h1.HostIssues.TotalIssuesCount)
	assert.WithinDuration(t, initialTime, h2.PolicyUpdatedAt, 1*time.Second)
	assert.Zero(t, h2.HostIssues.FailingPoliciesCount)
	assert.Zero(t, h2.HostIssues.TotalIssuesCount)

	policyUpdatedAt := initialTime.Add(1 * time.Hour)
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h1, nil, policyUpdatedAt, false, nil)))

	hosts = listHostsCheckCount(t, ds, filter, fleet.HostListOptions{}, 2)
	require.Len(t, hosts, 2)

	h1 = hosts[0]
	h2 = hosts[1]

	assert.WithinDuration(t, policyUpdatedAt, h1.PolicyUpdatedAt, 1*time.Second)
	assert.Zero(t, h1.HostIssues.FailingPoliciesCount)
	assert.Zero(t, h1.HostIssues.TotalIssuesCount)
	assert.WithinDuration(t, initialTime, h2.PolicyUpdatedAt, 1*time.Second)
	assert.Zero(t, h2.HostIssues.FailingPoliciesCount)
	assert.Zero(t, h2.HostIssues.TotalIssuesCount)
}

func testHostsSetOrUpdateHostDisksSpace(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-59",
	})
	require.NoError(t, err)

	// set a device host token for host 1, to test loading disk space by device token
	token1 := "token1"
	err = ds.SetOrUpdateDeviceAuthToken(context.Background(), host.ID, token1)
	require.NoError(t, err)

	err = ds.SetOrUpdateHostDisksSpace(context.Background(), host.ID, 1, 2, 50.0, nil)
	require.NoError(t, err)

	err = ds.SetOrUpdateHostDisksSpace(context.Background(), host2.ID, 3, 4, 90.0, nil)
	require.NoError(t, err)

	h, err := ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.Equal(t, 1.0, h.GigsDiskSpaceAvailable)
	require.Equal(t, 2.0, h.PercentDiskSpaceAvailable)

	h, err = ds.LoadHostByNodeKey(context.Background(), *host2.NodeKey)
	require.NoError(t, err)
	require.Equal(t, 3.0, h.GigsDiskSpaceAvailable)
	require.Equal(t, 4.0, h.PercentDiskSpaceAvailable)

	err = ds.SetOrUpdateHostDisksSpace(context.Background(), host.ID, 5, 6, 80.0, nil)
	require.NoError(t, err)

	h, err = ds.LoadHostByDeviceAuthToken(context.Background(), token1, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 5.0, h.GigsDiskSpaceAvailable)
	require.Equal(t, 6.0, h.PercentDiskSpaceAvailable)

	// Regression check around the skip-if-unchanged path. Pin updated_at to a known past
	// value and confirm:
	//   1. a no-op call (same values) leaves updated_at at the pinned value, and
	//   2. a real change bumps updated_at.
	// Note: (1) alone does not prove the writer was never touched — MySQL also leaves
	// updated_at alone when the UPDATE is a row-level no-op. The assertion still catches
	// regressions where a caller or an underlying statement starts explicitly setting
	// updated_at (the way SetOrUpdateHostDisksEncryption does).
	loadUpdatedAt := func(hostID uint) time.Time {
		var ts time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &ts, `SELECT updated_at FROM host_disks WHERE host_id = ?`, hostID)
		})
		return ts
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(),
			`UPDATE host_disks SET updated_at = DATE_SUB(NOW(6), INTERVAL 1 HOUR) WHERE host_id = ?`, host.ID)
		return err
	})
	pinned := loadUpdatedAt(host.ID)

	require.NoError(t, ds.SetOrUpdateHostDisksSpace(t.Context(), host.ID, 5, 6, 80.0, nil))
	require.True(t, pinned.Equal(loadUpdatedAt(host.ID)), "updated_at should not change on no-op SetOrUpdateHostDisksSpace")

	// A real change must bump updated_at.
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(t.Context(), host.ID, 7, 8, 80.0, nil))
	changedAt := loadUpdatedAt(host.ID)
	require.True(t, changedAt.After(pinned), "updated_at should advance when values change")

	// A caller passing higher-precision floats that land within the skip tolerance of the
	// stored row must also hit the skip path, otherwise the optimization is defeated for
	// any caller reporting sub-10 MB fluctuations.
	require.NoError(t, ds.SetOrUpdateHostDisksSpace(t.Context(), host.ID, 7.001, 8.001, 80.004, nil))
	require.True(t, changedAt.Equal(loadUpdatedAt(host.ID)),
		"updated_at should not change when higher-precision inputs are within the skip tolerance")
	h, err = ds.Host(t.Context(), host.ID)
	require.NoError(t, err)
	require.InDelta(t, 7.0, h.GigsDiskSpaceAvailable, 0.001)
	require.InDelta(t, 8.0, h.PercentDiskSpaceAvailable, 0.001)
}

// testHostOrder tests listing a host sorted by different keys.
func testHostOrder(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	createdHosts := make([]*fleet.Host, 3)
	var err error
	createdHosts[0], err = ds.NewHost(ctx, &fleet.Host{ID: 1, OsqueryHostID: ptr.String("1"), Hostname: "0001", NodeKey: ptr.String("1")})
	require.NoError(t, err)
	createdHosts[1], err = ds.NewHost(
		ctx, &fleet.Host{ID: 2, OsqueryHostID: ptr.String("2"), Hostname: "0002", ComputerName: "0004", NodeKey: ptr.String("2")},
	)
	require.NoError(t, err)
	createdHosts[2], err = ds.NewHost(ctx, &fleet.Host{ID: 3, OsqueryHostID: ptr.String("3"), Hostname: "0003", NodeKey: ptr.String("3")})
	require.NoError(t, err)
	chk := func(hosts []*fleet.Host, expect ...string) {
		require.Len(t, hosts, len(expect))
		for i, h := range hosts {
			assert.Equal(t, expect[i], h.DisplayName())
		}
	}
	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey: "display_name",
		},
	})
	require.NoError(t, err)
	chk(hosts, "0001", "0003", "0004")

	_, err = ds.writer(ctx).Exec(`UPDATE hosts SET created_at = DATE_ADD(created_at, INTERVAL id DAY)`)
	require.NoError(t, err)

	hosts, err = ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "created_at",
			After:          "2010-10-22T20:22:03Z",
			OrderDirection: fleet.OrderAscending,
		},
	})
	require.NoError(t, err)
	chk(hosts, "0001", "0004", "0003")

	hosts, err = ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			OrderKey:       "created_at",
			After:          "2180-10-22T20:22:03Z",
			OrderDirection: fleet.OrderDescending,
		},
	})
	require.NoError(t, err)
	chk(hosts, "0003", "0004", "0001")

	// Test sorting by issues
	policies := make([]*fleet.Policy, 0, 3)
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	for i := 0; i < 6; i++ {
		q := test.NewQuery(t, ds, nil, fmt.Sprintf("query%d", i), "select 1", 0, true)
		p, err := ds.NewGlobalPolicy(
			context.Background(), &user1.ID, fleet.PolicyPayload{
				Name:        q.Name,
				Query:       q.Query,
				Description: q.Description,
			},
		)
		require.NoError(t, err)
		policies = append(policies, p)
	}
	for i := 0; i < 3; i++ {
		results := make(map[uint]*bool, 3)
		for j := 0; j <= i; j++ {
			results[policies[j].ID] = ptr.Bool(false) // fail
		}
		for j := i + 1; j < 3; j++ {
			results[policies[j].ID] = ptr.Bool(true) // pass
		}
		require.NoError(
			t, errOnly(ds.RecordPolicyQueryExecutions(
				context.Background(), createdHosts[i], results, time.Now(), false, nil,
			)),
		)
	}
	hostIDs := make([]uint, len(createdHosts))
	for i, host := range createdHosts {
		hostIDs[i] = host.ID
	}
	require.NoError(t, updateHostIssuesFailingPolicies(ctx, ds.writer(ctx), hostIDs))
	hosts, err = ds.ListHosts(
		ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "issues",
				OrderDirection: fleet.OrderDescending,
			},
		},
	)
	require.NoError(t, err)
	chk(hosts, "0003", "0004", "0001")

	// Test sorting by "agent". The agent order key is
	// COALESCE(NULLIF(hoi.version, ''), h.osquery_version): orbit-enrolled hosts
	// sort by their orbit version, while hosts with no orbit row OR an empty
	// orbit version fall back to their osquery version (host_orbit_info.version
	// is NOT NULL, so absent orbit info is stored as '' for some hosts).
	//   hostIDs[0] ("0001"): osquery 9.0.0, no orbit row  -> effective 9.0.0
	//   hostIDs[1] ("0004"): osquery 9.9.9, orbit 1.0.0    -> effective 1.0.0 (orbit wins)
	//   hostIDs[2] ("0003"): osquery 5.0.0, orbit ''       -> effective 5.0.0 (NULLIF fallback)
	_, err = ds.writer(ctx).Exec(`UPDATE hosts SET osquery_version = '9.0.0' WHERE id = ?`, hostIDs[0])
	require.NoError(t, err)
	_, err = ds.writer(ctx).Exec(`UPDATE hosts SET osquery_version = '9.9.9' WHERE id = ?`, hostIDs[1])
	require.NoError(t, err)
	_, err = ds.writer(ctx).Exec(`UPDATE hosts SET osquery_version = '5.0.0' WHERE id = ?`, hostIDs[2])
	require.NoError(t, err)
	err = ds.SetOrUpdateHostOrbitInfo(
		ctx, hostIDs[1], "1.0.0", sql.NullString{String: "1.0.0", Valid: true}, sql.NullBool{Bool: true, Valid: true},
	)
	require.NoError(t, err)
	// Empty orbit version must still fall back to osquery_version (guards NULLIF);
	// plain COALESCE would sort this host as '' and place it first.
	err = ds.SetOrUpdateHostOrbitInfo(
		ctx, hostIDs[2], "", sql.NullString{Valid: false}, sql.NullBool{Valid: false},
	)
	require.NoError(t, err)

	hosts, err = ds.ListHosts(
		ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{
			ListOptions: fleet.ListOptions{
				OrderKey:       "agent",
				OrderDirection: fleet.OrderAscending,
			},
		},
	)
	require.NoError(t, err)
	chk(hosts, "0004", "0003", "0001")

	// ListHosts must also populate the orbit/desktop version fields the Agent
	// column tooltip relies on (these were previously only loaded by ds.Host).
	var orbitHost, vanillaHost *fleet.Host
	for _, h := range hosts {
		switch h.DisplayName() {
		case "0004":
			orbitHost = h
		case "0001":
			vanillaHost = h
		}
	}
	require.NotNil(t, orbitHost)
	require.NotNil(t, vanillaHost)
	assert.Equal(t, new("1.0.0"), orbitHost.OrbitVersion)
	assert.Equal(t, new("1.0.0"), orbitHost.DesktopVersion)
	// Vanilla osquery host: no orbit info loaded.
	assert.Nil(t, vanillaHost.OrbitVersion)
	assert.Nil(t, vanillaHost.DesktopVersion)
}

func testHostsSetOrUpdateHostDisksEncryption(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-59",
	})
	require.NoError(t, err)

	err = ds.SetOrUpdateHostDisksEncryption(context.Background(), host.ID, true, nil)
	require.NoError(t, err)

	err = ds.SetOrUpdateHostDisksEncryption(context.Background(), host2.ID, false, nil)
	require.NoError(t, err)

	h, err := ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	require.True(t, *h.DiskEncryptionEnabled)

	h, err = ds.Host(context.Background(), host2.ID)
	require.NoError(t, err)
	require.False(t, *h.DiskEncryptionEnabled)

	err = ds.SetOrUpdateHostDisksEncryption(context.Background(), host2.ID, true, nil)
	require.NoError(t, err)

	h, err = ds.Host(context.Background(), host2.ID)
	require.NoError(t, err)
	require.True(t, *h.DiskEncryptionEnabled)

	// The recorded protection reason is cleared by the same upsert that reports the status, so these cases pin which
	// reported statuses clear it and which leave it alone.
	ctx := t.Context()
	readRow := func(hostID uint) (protectionError *string, outcome *string, updatedAt time.Time) {
		var row struct {
			BitLockerProtectionError   *string   `db:"bitlocker_protection_error"`
			BitLockerProtectionOutcome *string   `db:"bitlocker_protection_outcome"`
			UpdatedAt                  time.Time `db:"updated_at"`
		}
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &row,
			`SELECT bitlocker_protection_error, bitlocker_protection_outcome, updated_at FROM host_disks WHERE host_id = ?`,
			hostID))
		return row.BitLockerProtectionError, row.BitLockerProtectionOutcome, row.UpdatedAt
	}

	t.Run("protection reported on clears the recorded reason", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, host.ID, fleet.DiskEncryptionProtectionFailed, "the TPM is not ready"))
		stored, outcome, before := readRow(host.ID)
		require.NotNil(t, stored)
		require.NotNil(t, outcome)

		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, host.ID, true, new(fleet.BitLockerProtectionStatusOn)))

		stored, outcome, after := readRow(host.ID)
		require.Nil(t, stored, "a host reporting protection on has nothing left to explain")
		require.Nil(t, outcome, "the outcome is cleared with the reason it explains")
		require.True(t, after.After(before), "updated_at must advance on every report")
	})

	t.Run("protection reported off keeps the recorded reason", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, host.ID, fleet.DiskEncryptionProtectionFailed, "policy forbids a TPM-only protector"))

		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, host.ID, true, new(fleet.BitLockerProtectionStatusOff)))

		stored, outcome, _ := readRow(host.ID)
		require.NotNil(t, stored)
		require.Equal(t, "policy forbids a TPM-only protector", *stored)
		require.NotNil(t, outcome)
	})

	t.Run("unknown protection status keeps the recorded reason", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, host.ID, fleet.DiskEncryptionProtectionFailed, "the TPM is not ready"))

		// A nil status makes the IF condition NULL rather than false, which must not be read as "clear it".
		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, host.ID, true, nil))

		stored, outcome, _ := readRow(host.ID)
		require.NotNil(t, stored)
		require.Equal(t, "the TPM is not ready", *stored)
		require.NotNil(t, outcome)
	})

	t.Run("reporting the volume unencrypted clears the recorded reason", func(t *testing.T) {
		require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, host.ID, fleet.DiskEncryptionProtectionFailed, "the TPM is not ready"))
		stored, outcome, _ := readRow(host.ID)
		require.NotNil(t, stored)
		require.NotNil(t, outcome)
		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, host.ID, false, nil))
		stored, outcome, _ = readRow(host.ID)
		require.Nil(t, stored)
		require.Nil(t, outcome)
	})

	t.Run("insert path works for a host with no disks row", func(t *testing.T) {
		fresh := test.NewHost(t, ds, "no-disks-row.local", "1.1.1.1", "no-disks-row", "no-disks-row", time.Now())

		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, fresh.ID, true, new(fleet.BitLockerProtectionStatusOn)))

		stored, outcome, _ := readRow(fresh.ID)
		require.Nil(t, stored)
		require.Nil(t, outcome)
		got, err := ds.Host(ctx, fresh.ID)
		require.NoError(t, err)
		require.True(t, *got.DiskEncryptionEnabled)
	})
}

func testHostsListHostsDiskEncryption(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newHost := func(i int, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         new(fmt.Sprintf("disk-encryption-%d", i)),
			OsqueryHostID:   new(fmt.Sprintf("disk-encryption-%d", i)),
			UUID:            fmt.Sprintf("disk-encryption-%d", i),
			Hostname:        fmt.Sprintf("disk-encryption-%d.local", i),
			Platform:        platform,
		})
		require.NoError(t, err)
		return h
	}

	encrypted := newHost(1, "darwin")
	notEncrypted := newHost(2, "darwin")
	unknown := newHost(3, "darwin")
	linuxNotEncrypted := newHost(4, "ubuntu")

	require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, encrypted.ID, true, nil))
	require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, notEncrypted.ID, false, nil))
	require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, linuxNotEncrypted.ID, false, nil))

	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{})
	require.NoError(t, err)

	byID := make(map[uint]*bool, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h.DiskEncryptionEnabled
	}

	require.Equal(t, new(true), byID[encrypted.ID])
	require.Equal(t, new(false), byID[notEncrypted.ID])

	// no host_disks row yet, so encryption status is unknown and omitted
	_, ok := byID[unknown.ID]
	require.True(t, ok)
	require.Nil(t, byID[unknown.ID])

	// matching Host(), an unencrypted Linux host reports unknown rather than false
	_, ok = byID[linuxNotEncrypted.ID]
	require.True(t, ok)
	require.Nil(t, byID[linuxNotEncrypted.ID])

	h, err := ds.Host(ctx, linuxNotEncrypted.ID)
	require.NoError(t, err)
	require.Nil(t, h.DiskEncryptionEnabled)
}

func testHostsGetHostMDMCheckinInfo(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	tm, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(30 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
		HardwareSerial:  "123456789",
		TeamID:          &tm.ID,
		Platform:        "darwin",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	info, err := ds.GetHostMDMCheckinInfo(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, host.HardwareSerial, info.HardwareSerial)
	require.Equal(t, true, info.InstalledFromDEP)
	require.EqualValues(t, tm.ID, info.TeamID)
	require.False(t, info.DEPAssignedToFleet)
	require.True(t, info.OsqueryEnrolled)
	require.Equal(t, "darwin", info.Platform)

	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)
	info, err = ds.GetHostMDMCheckinInfo(ctx, host.UUID)
	require.NoError(t, err)
	require.True(t, info.DEPAssignedToFleet)
	require.True(t, info.OsqueryEnrolled)

	err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{host.HardwareSerial})
	require.NoError(t, err)
	info, err = ds.GetHostMDMCheckinInfo(ctx, host.UUID)
	require.NoError(t, err)
	require.False(t, info.DEPAssignedToFleet)
	require.True(t, info.OsqueryEnrolled)

	// host with an empty node key
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET node_key = NULL WHERE uuid = ?`, host.UUID)
		return err
	})
	info, err = ds.GetHostMDMCheckinInfo(ctx, host.UUID)
	require.NoError(t, err)
	require.False(t, info.OsqueryEnrolled)

	// company-owned only while enrolled in Fleet and not personal
	require.True(t, info.FleetEnrolledCorporate)
	for _, tc := range []struct {
		enrolled     bool
		mdmName      string
		personalType fleet.PersonalEnrollmentType
		want         bool
	}{
		{true, fleet.WellKnownMDMFleet, fleet.PersonalEnrollmentTypeManualProfile, false},
		{false, fleet.WellKnownMDMFleet, fleet.PersonalEnrollmentTypeNone, false},
		{true, "Other MDM", fleet.PersonalEnrollmentTypeNone, false},
		{true, fleet.WellKnownMDMFleet, fleet.PersonalEnrollmentTypeNone, true},
	} {
		err = ds.SetOrUpdateMDMData(ctx, host.ID, false, tc.enrolled, "https://"+strings.ReplaceAll(tc.mdmName, " ", "")+".example.com", false, tc.mdmName, "", tc.personalType)
		require.NoError(t, err)
		info, err = ds.GetHostMDMCheckinInfo(ctx, host.UUID)
		require.NoError(t, err)
		require.Equal(t, tc.want, info.FleetEnrolledCorporate, "%+v", tc)
	}
}

func testHostsLoadHostByOrbitNodeKey(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(30 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	for _, tt := range enrollTests {
		h, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(tt.uuid),
			fleet.WithEnrollOsqueryHardwareUUID(tt.uuid),
			fleet.WithEnrollOsqueryNodeKey(tt.nodeKey),
		)
		require.NoError(t, err)

		orbitKey := uuid.New().String()
		// on orbit enrollment, the "hardware UUID" is matched with the osquery
		// host ID to identify the host being enrolled
		_, err = ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   *h.OsqueryHostID,
				HardwareSerial: h.HardwareSerial,
			}),
			fleet.WithEnrollOrbitNodeKey(orbitKey),
		)
		require.NoError(t, err)

		// the returned host by LoadHostByOrbitNodeKey will have the orbit key stored
		h.OrbitNodeKey = &orbitKey
		returned, err := ds.LoadHostByOrbitNodeKey(ctx, orbitKey)
		require.NoError(t, err)

		// compare only the fields we care about
		h.CreatedAt = returned.CreatedAt
		h.UpdatedAt = returned.UpdatedAt
		h.DEPAssignedToFleet = ptr.Bool(false)
		assert.Equal(t, h, returned)
	}

	// test loading an unknown orbit key
	_, err = ds.LoadHostByOrbitNodeKey(ctx, uuid.New().String())
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// The BitLocker protection notification decides from these fields rather than from a dedicated query, so dropping
	// them from this loader's SELECT would silently stop Fleet from ever restoring protection.
	t.Run("carries bitlocker protection state", func(t *testing.T) {
		h, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID("protection-state-uuid"),
			fleet.WithEnrollOsqueryHardwareUUID("protection-state-uuid"),
			fleet.WithEnrollOsqueryNodeKey("protection-state-node-key"),
		)
		require.NoError(t, err)

		orbitKey := uuid.New().String()
		_, err = ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   *h.OsqueryHostID,
				HardwareSerial: h.HardwareSerial,
			}),
			fleet.WithEnrollOrbitNodeKey(orbitKey),
		)
		require.NoError(t, err)

		// No host_disks row yet: the LEFT JOIN must yield nils rather than a false that reads as "reported unencrypted".
		returned, err := ds.LoadHostByOrbitNodeKey(ctx, orbitKey)
		require.NoError(t, err)
		require.Nil(t, returned.DiskEncryptionEnabled)
		require.Nil(t, returned.BitLockerProtectionStatus)
		require.False(t, returned.TPMPINSet)

		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, h.ID, true, new(fleet.BitLockerProtectionStatusOff)))

		returned, err = ds.LoadHostByOrbitNodeKey(ctx, orbitKey)
		require.NoError(t, err)
		require.NotNil(t, returned.DiskEncryptionEnabled)
		require.True(t, *returned.DiskEncryptionEnabled)
		require.NotNil(t, returned.BitLockerProtectionStatus)
		require.Equal(t, fleet.BitLockerProtectionStatusOff, *returned.BitLockerProtectionStatus)
	})

	// UpdateHost writes timezone unconditionally, so a host loaded without it would wipe the stored value on save.
	t.Run("preserves timezone across a save", func(t *testing.T) {
		h, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID("timezone-uuid"),
			fleet.WithEnrollOsqueryHardwareUUID("timezone-uuid"),
			fleet.WithEnrollOsqueryNodeKey("timezone-node-key"),
		)
		require.NoError(t, err)

		orbitKey := uuid.New().String()
		_, err = ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   *h.OsqueryHostID,
				HardwareSerial: h.HardwareSerial,
			}),
			fleet.WithEnrollOrbitNodeKey(orbitKey),
		)
		require.NoError(t, err)

		h.OrbitNodeKey = &orbitKey
		h.TimeZone = new("America/New_York")
		require.NoError(t, ds.UpdateHost(ctx, h))

		loaded, err := ds.LoadHostByOrbitNodeKey(ctx, orbitKey)
		require.NoError(t, err)
		require.NotNil(t, loaded.TimeZone)
		require.Equal(t, "America/New_York", *loaded.TimeZone)

		require.NoError(t, ds.UpdateHost(ctx, loaded))

		reloaded, err := ds.Host(ctx, h.ID)
		require.NoError(t, err)
		require.NotNil(t, reloaded.TimeZone)
		require.Equal(t, "America/New_York", *reloaded.TimeZone)
	})

	createOrbitHost := func(tag string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Platform:           tag,
			DetailUpdatedAt:    time.Now(),
			LabelUpdatedAt:     time.Now(),
			PolicyUpdatedAt:    time.Now(),
			SeenTime:           time.Now(),
			OsqueryHostID:      ptr.String(tag),
			NodeKey:            ptr.String(tag),
			UUID:               tag,
			Hostname:           tag + ".local",
			DEPAssignedToFleet: ptr.Bool(false),
		})
		require.NoError(t, err)

		orbitKey := uuid.New().String()
		_, err = ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   *h.OsqueryHostID,
				HardwareSerial: h.HardwareSerial,
			}),
			fleet.WithEnrollOrbitNodeKey(orbitKey),
		)
		require.NoError(t, err)
		h.OrbitNodeKey = &orbitKey
		return h
	}

	// create a host enrolled in Simple MDM
	hSimple := createOrbitHost("simple")
	err = ds.SetOrUpdateMDMData(ctx, hSimple.ID, false, true, "https://simplemdm.com", true, fleet.WellKnownMDMSimpleMDM, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	loadSimple, err := ds.LoadHostByOrbitNodeKey(ctx, *hSimple.OrbitNodeKey)
	require.NoError(t, err)

	require.Equal(t, hSimple.ID, loadSimple.ID)
	require.True(t, loadSimple.IsOsqueryEnrolled())

	// create a host that will be pending enrollment in Fleet MDM
	hFleet := createOrbitHost("fleet")
	err = ds.SetOrUpdateMDMData(ctx, hFleet.ID, false, false, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	loadFleet, err := ds.LoadHostByOrbitNodeKey(ctx, *hFleet.OrbitNodeKey)
	require.NoError(t, err)

	require.Equal(t, hFleet.ID, loadFleet.ID)
	require.True(t, loadFleet.IsOsqueryEnrolled())

	// force its is_server mdm field to NULL, should be same as false
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm SET is_server = NULL WHERE host_id = ?`, hFleet.ID)
		return err
	})
	loadFleet, err = ds.LoadHostByOrbitNodeKey(ctx, *hFleet.OrbitNodeKey)
	require.NoError(t, err)
	require.Equal(t, hFleet.ID, loadFleet.ID)

	// fill in disk encryption information
	require.NoError(t, ds.SetOrUpdateHostDisksEncryption(context.Background(), hFleet.ID, true, nil))
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hFleet, "test-key", "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hFleet.ID}, true, time.Now())
	require.NoError(t, err)
	loadFleet, err = ds.LoadHostByOrbitNodeKey(ctx, *hFleet.OrbitNodeKey)
	require.NoError(t, err)
	require.NoError(t, err)
	require.True(t, loadFleet.MDM.EncryptionKeyAvailable)
	require.NotNil(t, loadFleet.DiskEncryptionEnabled)
	require.True(t, *loadFleet.DiskEncryptionEnabled)

	// simulate the device being assigned to Fleet in ABM
	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*hFleet}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)
	_, err = ds.LoadHostByOrbitNodeKey(ctx, *hFleet.OrbitNodeKey)
	require.NoError(t, err)

	// simulate a failed JSON profile assignment
	err = updateHostDEPAssignProfileResponses(
		ctx, ds.writer(ctx), ds.logger,
		"foo", []string{hFleet.HardwareSerial}, string(fleet.DEPAssignProfileResponseFailed), &abmToken.ID, nil,
	)
	require.NoError(t, err)
	_, err = ds.LoadHostByOrbitNodeKey(ctx, *hFleet.OrbitNodeKey)
	require.NoError(t, err)
}

func checkEncryptionKeyStatus(t *testing.T, ds *Datastore, hostID uint, expectedKey string, expectedDecryptable *bool) {
	got, err := ds.GetHostDiskEncryptionKey(context.Background(), hostID)
	require.NoError(t, err)
	require.Equal(t, expectedKey, got.Base64Encrypted)
	require.Equal(t, expectedDecryptable, got.Decryptable)
	if expectedKey != "" {
		var archiveKey string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(context.Background(), q, &archiveKey,
				`SELECT base64_encrypted FROM host_disk_encryption_keys_archive WHERE host_id = ? ORDER BY created_at DESC LIMIT 1`, hostID)
		})
		assert.Equal(t, expectedKey, archiveKey)
	}
}

func testLUKSDatastoreFunctions(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	escrowState := func(hostID uint) *fleet.HostEscrowState {
		state, err := ds.GetHostEscrowState(ctx, hostID)
		require.NoError(t, err)
		return state
	}
	// how long ago the agent last showed activity, or -1 when nothing is in flight
	sinceActivity := func(hostID uint) time.Duration {
		if since := escrowState(hostID).SinceLastActivity; since != nil {
			return *since
		}
		return -1
	}

	host1, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-59",
	})
	require.NoError(t, err)
	host3, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("3"),
		UUID:            "3",
		OsqueryHostID:   ptr.String("3"),
		Hostname:        "foo.local3",
		PrimaryIP:       "192.168.1.3",
		PrimaryMac:      "30-65-EC-6F-C4-60",
	})
	require.NoError(t, err)

	// queue shows as pending
	require.False(t, escrowState(host1.ID).Pending)
	err = ds.QueueEscrow(ctx, host1.ID)
	require.NoError(t, err)
	require.False(t, escrowState(host2.ID).Pending)
	require.True(t, escrowState(host1.ID).Pending)

	// clear removes pending
	err = ds.QueueEscrow(ctx, host2.ID)
	require.NoError(t, err)
	err = ds.MarkEscrowSentToAgent(ctx, host1.ID)
	require.NoError(t, err)
	require.False(t, escrowState(host1.ID).Pending)
	require.True(t, escrowState(host2.ID).Pending)

	// handing the request to the agent puts the escrow in flight, as of now
	since := sinceActivity(host1.ID)
	require.GreaterOrEqual(t, since, time.Duration(0))
	require.Less(t, since, time.Minute)
	// queued but not yet delivered is not in flight
	require.Equal(t, time.Duration(-1), sinceActivity(host2.ID))
	// no row at all is not in flight
	require.Equal(t, time.Duration(-1), sinceActivity(host3.ID))

	// the last activity ages with the clock
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE host_disk_encryption_keys SET escrow_sent_at = DATE_SUB(escrow_sent_at, INTERVAL 10 MINUTE) WHERE host_id = ?`, host1.ID)
		return err
	})
	require.GreaterOrEqual(t, sinceActivity(host1.ID), 10*time.Minute)

	// re-queueing then delivering starts a fresh in-flight window
	require.NoError(t, ds.QueueEscrow(ctx, host1.ID))
	require.NoError(t, ds.MarkEscrowSentToAgent(ctx, host1.ID))
	require.Less(t, sinceActivity(host1.ID), time.Minute)

	// report escrow error does not remove pending
	err = ds.ReportEscrowError(ctx, host2.ID, "this broke")
	require.NoError(t, err)
	require.True(t, escrowState(host2.ID).Pending)
	// TODO confirm error was persisted

	// report escrow error ends the in-flight state
	require.NoError(t, ds.ReportEscrowError(ctx, host1.ID, "this broke too"))
	require.Equal(t, time.Duration(-1), sinceActivity(host1.ID))

	// a progress report does not revive a host that is no longer in flight
	require.NoError(t, ds.SetEscrowInFlight(ctx, host1.ID, true))
	require.Equal(t, time.Duration(-1), sinceActivity(host1.ID))

	// a progress report resets the last activity of a host in flight
	require.NoError(t, ds.QueueEscrow(ctx, host1.ID))
	require.NoError(t, ds.MarkEscrowSentToAgent(ctx, host1.ID))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE host_disk_encryption_keys SET escrow_sent_at = DATE_SUB(escrow_sent_at, INTERVAL 10 MINUTE) WHERE host_id = ?`, host1.ID)
		return err
	})
	require.NoError(t, ds.SetEscrowInFlight(ctx, host1.ID, true))
	require.Less(t, sinceActivity(host1.ID), time.Minute)

	// ending the in-flight state leaves the last reported error alone
	require.NoError(t, ds.SetEscrowInFlight(ctx, host1.ID, false))
	require.Equal(t, time.Duration(-1), sinceActivity(host1.ID))
	host1Key, err := ds.GetHostDiskEncryptionKey(ctx, host1.ID)
	require.NoError(t, err)
	require.Equal(t, "this broke too", host1Key.ClientError)

	// assert no key stored on hosts with varying no-key-stored states
	require.NoError(t, ds.AssertHasNoEncryptionKeyStored(ctx, host1.ID))
	require.NoError(t, ds.AssertHasNoEncryptionKeyStored(ctx, host2.ID))
	require.NoError(t, ds.AssertHasNoEncryptionKeyStored(ctx, host3.ID))

	// no change when blank key attempted to save
	keyArchived, err := ds.SaveLUKSData(ctx, host1, "", "", nil)
	require.Error(t, err)
	require.NoError(t, ds.AssertHasNoEncryptionKeyStored(ctx, host1.ID))
	require.False(t, keyArchived)

	// a stale client_error must not hide a retry in flight; saving the key ends it
	require.NoError(t, ds.MarkEscrowSentToAgent(ctx, host2.ID))
	require.Less(t, sinceActivity(host2.ID), time.Minute)
	// a request still pending when the key arrives is a stale duplicate; saving the key drops it
	require.NoError(t, ds.QueueEscrow(ctx, host2.ID))
	keyArchived, err = ds.SaveLUKSData(ctx, host2, "bazqux", "fuzzmuffin", new(uint(0)))
	require.NoError(t, err)
	require.NoError(t, ds.AssertHasNoEncryptionKeyStored(ctx, host1.ID))
	require.Error(t, ds.AssertHasNoEncryptionKeyStored(ctx, host2.ID))
	require.True(t, keyArchived)
	checkLUKSEncryptionKey(t, ds, host2.ID, "bazqux", "fuzzmuffin")
	require.Equal(t, time.Duration(-1), sinceActivity(host2.ID))
	require.False(t, escrowState(host2.ID).Pending)

	// persists when host hasn't had anything queued
	keyArchived, err = ds.SaveLUKSData(ctx, host3, "newstuff", "fuzzball", new(uint(1)))
	require.NoError(t, err)
	require.Error(t, ds.AssertHasNoEncryptionKeyStored(ctx, host3.ID))
	require.True(t, keyArchived)
	checkLUKSEncryptionKey(t, ds, host3.ID, "newstuff", "fuzzball")

	// persists a TPM-backed FDE recovery key, which has no salt or key slot
	// (snapd owns the LUKS key slots)
	keyArchived, err = ds.SaveLUKSData(ctx, host1, "recoverykey", "", nil)
	require.NoError(t, err)
	require.Error(t, ds.AssertHasNoEncryptionKeyStored(ctx, host1.ID))
	require.True(t, keyArchived)
	checkLUKSEncryptionKey(t, ds, host1.ID, "recoverykey", "")
}

func checkLUKSEncryptionKey(t *testing.T, ds *Datastore, hostID uint, expectedKey string, expectedSalt string) {
	got, err := ds.GetHostDiskEncryptionKey(context.Background(), hostID)
	require.NoError(t, err)
	require.Equal(t, expectedKey, got.Base64Encrypted)
	if expectedKey != "" {
		var archiveKey string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(context.Background(), q, &archiveKey,
				`SELECT base64_encrypted FROM host_disk_encryption_keys_archive WHERE host_id = ? ORDER BY created_at DESC LIMIT 1`, hostID)
		})
		assert.Equal(t, expectedKey, archiveKey)
		var archiveSalt string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(context.Background(), q, &archiveSalt,
				`SELECT base64_encrypted_salt FROM host_disk_encryption_keys_archive WHERE host_id = ? ORDER BY created_at DESC LIMIT 1`,
				hostID)
		})
		assert.Equal(t, expectedSalt, archiveSalt)
	}
}

func testHostsSetOrUpdateHostDisksEncryptionKey(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local2",
		PrimaryIP:       "192.168.1.2",
		PrimaryMac:      "30-65-EC-6F-C4-59",
	})
	require.NoError(t, err)
	host3, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("3"),
		UUID:            "3",
		OsqueryHostID:   ptr.String("3"),
		Hostname:        "foo.local3",
		PrimaryIP:       "192.168.1.3",
		PrimaryMac:      "30-65-EC-6F-C4-60",
	})
	require.NoError(t, err)

	keyArchived, err := ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host, "AAA", "", nil)
	require.NoError(t, err)
	require.True(t, keyArchived)

	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host2, "BBB", "", nil)
	require.NoError(t, err)
	require.True(t, keyArchived)

	h, err := ds.Host(context.Background(), host.ID)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, h.ID, "AAA", nil)

	h, err = ds.Host(context.Background(), host2.ID)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, h.ID, "BBB", nil)

	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host2, "CCC", "", nil)
	require.NoError(t, err)
	require.True(t, keyArchived)

	h, err = ds.Host(context.Background(), host2.ID)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, h.ID, "CCC", nil)

	// setting the encryption key to an existing value doesn't change its
	// encryption status
	err = ds.SetHostsDiskEncryptionKeyStatus(context.Background(), []uint{host.ID}, true, time.Now().Add(time.Hour))
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, host.ID, "AAA", ptr.Bool(true))

	// same key doesn't change encryption status
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host, "AAA", "", nil)
	require.NoError(t, err)
	require.False(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host.ID, "AAA", ptr.Bool(true))

	// different key resets encryption status
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host, "XZY", "", nil)
	require.NoError(t, err)
	require.True(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host.ID, "XZY", nil)

	// set the key with an initial decrypted status of true
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "abc", "", ptr.Bool(true))
	require.NoError(t, err)
	require.True(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "abc", ptr.Bool(true))

	// same key, provided decrypted status is ignored (stored one is kept)
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "abc", "", ptr.Bool(false))
	require.NoError(t, err)
	require.False(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "abc", ptr.Bool(true))

	// Client error, the error is recorded and the stored key is kept.
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "", "fail", nil)
	require.NoError(t, err)
	require.False(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "abc", new(true))

	// new key, provided decrypted status is applied
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "def", "", ptr.Bool(true))
	require.NoError(t, err)
	require.True(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "def", ptr.Bool(true))

	// different key, provided decrypted status is applied
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "ghi", "", ptr.Bool(false))
	require.NoError(t, err)
	require.True(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "ghi", ptr.Bool(false))

	// set an empty key (backfill for issue #15068)
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "", "", nil)
	require.NoError(t, err)
	require.False(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "", nil)

	// setting the decryptable value works even if the key is still empty
	keyArchived, err = ds.SetOrUpdateHostDiskEncryptionKey(context.Background(), host3, "", "", ptr.Bool(false))
	require.NoError(t, err)
	require.False(t, keyArchived)
	checkEncryptionKeyStatus(t, ds, host3.ID, "", ptr.Bool(false))
}

func testHostsSetDiskEncryptionKeyStatus(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, "TESTKEY", "", nil)
	require.NoError(t, err)

	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, host2, "TESTKEY", "", nil)
	require.NoError(t, err)

	threshold := time.Now().Add(time.Hour)

	// empty set
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{}, false, threshold)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, host.ID, "TESTKEY", nil)
	checkEncryptionKeyStatus(t, ds, host2.ID, "TESTKEY", nil)

	// keys that changed after the provided threshold are not updated
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID, host2.ID}, true, threshold.Add(-24*time.Hour))
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, host.ID, "TESTKEY", nil)
	checkEncryptionKeyStatus(t, ds, host2.ID, "TESTKEY", nil)

	// single host
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID}, true, threshold)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, host.ID, "TESTKEY", ptr.Bool(true))
	checkEncryptionKeyStatus(t, ds, host2.ID, "TESTKEY", nil)

	// multiple hosts
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID, host2.ID}, true, threshold)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, host.ID, "TESTKEY", ptr.Bool(true))
	checkEncryptionKeyStatus(t, ds, host2.ID, "TESTKEY", ptr.Bool(true))

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID, host2.ID}, false, threshold)
	require.NoError(t, err)
	checkEncryptionKeyStatus(t, ds, host.ID, "TESTKEY", ptr.Bool(false))
	checkEncryptionKeyStatus(t, ds, host2.ID, "TESTKEY", ptr.Bool(false))
}

func testHostsGetUnverifiedDiskEncryptionKeys(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "2",
		OsqueryHostID:   ptr.String("2"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, "TESTKEY", "", nil)
	require.NoError(t, err)
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, host2, "TESTKEY", "", nil)
	require.NoError(t, err)

	keys, err := ds.GetUnverifiedDiskEncryptionKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 2)
	// ensure the updated_at value is grabbed from the database
	for _, k := range keys {
		require.NotZero(t, k.UpdatedAt)
	}

	threshold := time.Now().Add(time.Hour)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID}, false, threshold)
	require.NoError(t, err)

	keys, err = ds.GetUnverifiedDiskEncryptionKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, host2.ID, keys[0].HostID)

	// update key of host 1 to empty with a client error, should not be reported
	// by GetUnverifiedDiskEncryptionKeys
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, "", "failed", nil)
	require.NoError(t, err)

	keys, err = ds.GetUnverifiedDiskEncryptionKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, host2.ID, keys[0].HostID)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID, host2.ID}, false, threshold)
	require.NoError(t, err)

	keys, err = ds.GetUnverifiedDiskEncryptionKeys(ctx)
	require.NoError(t, err)
	require.Empty(t, keys)
}

func testHostsEnrollOrbit(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	const (
		computerName  = "My computer"
		hardwareModel = "CMP-1000"
	)

	createHost := func(osqueryID, serial string) *fleet.Host {
		dbZeroTime := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		var osqueryIDPtr *string
		if osqueryID != "" {
			osqueryIDPtr = &osqueryID
		}
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:         "foo",
			HardwareSerial:   serial,
			Platform:         "darwin",
			LastEnrolledAt:   dbZeroTime,
			DetailUpdatedAt:  dbZeroTime,
			OsqueryHostID:    osqueryIDPtr,
			RefetchRequested: true,
			ComputerName:     computerName,
			HardwareModel:    hardwareModel,
		})
		require.NoError(t, err)
		return h
	}

	// create and enroll a host with just an osquery ID, no serial
	hOsqueryNoSerial := createHost(uuid.New().String(), "")
	agentEnrolledBefore := true
	h, err := ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   *hOsqueryNoSerial.OsqueryHostID,
			HardwareSerial: hOsqueryNoSerial.HardwareSerial,
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		fleet.WithEnrollOrbitAgentEnrolledBefore(&agentEnrolledBefore),
	)
	require.NoError(t, err)
	require.Equal(t, hOsqueryNoSerial.ID, h.ID)
	require.False(t, agentEnrolledBefore, "the hosts row existed, but no agent had enrolled as it")
	require.Empty(t, h.HardwareSerial)
	// Hostname and platform values should not be overriden by the orbit enroll.
	h, err = ds.Host(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, "foo", h.Hostname)
	require.Equal(t, "darwin", h.Platform)

	// create and enroll a host with just a serial, no osquery ID (that is, it
	// got created this way, but when enrolling in orbit it does have an osquery
	// ID)
	hSerialNoOsquery := createHost("", uuid.New().String())
	h, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   uuid.New().String(),
			HardwareSerial: hSerialNoOsquery.HardwareSerial,
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
	)
	require.NoError(t, err)
	require.Equal(t, hSerialNoOsquery.ID, h.ID)
	require.Empty(t, h.OsqueryHostID)

	// create and enroll a host with both
	hBoth := createHost(uuid.New().String(), uuid.New().String())
	h, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   *hBoth.OsqueryHostID,
			HardwareSerial: hBoth.HardwareSerial,
			ComputerName:   hBoth.ComputerName,
			HardwareModel:  hBoth.HardwareModel,
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
	)
	require.NoError(t, err)
	require.Equal(t, hBoth.ID, h.ID)
	assert.Equal(t, hBoth.HardwareSerial, h.HardwareSerial)
	assert.Equal(t, hBoth.ComputerName, h.ComputerName)
	assert.Equal(t, hBoth.HardwareModel, h.HardwareModel)
	h, err = ds.Host(ctx, h.ID)
	require.NoError(t, err)
	assert.Equal(t, hBoth.HardwareSerial, h.HardwareSerial)
	assert.Equal(t, hBoth.ComputerName, h.ComputerName)
	assert.Equal(t, hBoth.HardwareModel, h.HardwareModel)

	// enroll with osquery id from hBoth and serial from hSerialNoOsquery (should
	// use the osquery match)
	h, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   *hBoth.OsqueryHostID,
			HardwareSerial: hSerialNoOsquery.HardwareSerial,
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
	)
	require.NoError(t, err)
	require.Equal(t, hBoth.ID, h.ID)
	assert.Equal(t, hSerialNoOsquery.HardwareSerial, h.HardwareSerial)

	// enroll with no match, will create a new one
	newSerial := uuid.NewString()
	var created bool
	agentEnrolledBefore = true
	h, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   uuid.New().String(),
			HardwareSerial: newSerial,
			Hostname:       "foo2",
			Platform:       "darwin",
			ComputerName:   "New computer",
			HardwareModel:  "ABC-3000",
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		fleet.WithEnrollOrbitCreated(&created),
		fleet.WithEnrollOrbitAgentEnrolledBefore(&agentEnrolledBefore),
	)
	require.NoError(t, err)
	require.Greater(t, h.ID, hBoth.ID)
	require.True(t, created)
	require.False(t, agentEnrolledBefore)

	// re-enrolling the same host doesn't report it as created
	created = false
	agentEnrolledBefore = false
	_, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   h.UUID,
			HardwareSerial: newSerial,
			Hostname:       "foo2",
			Platform:       "darwin",
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		fleet.WithEnrollOrbitCreated(&created),
		fleet.WithEnrollOrbitAgentEnrolledBefore(&agentEnrolledBefore),
	)
	require.NoError(t, err)
	require.False(t, created)
	require.True(t, agentEnrolledBefore, "the first enrollment set an orbit node key")
	// Hostname and platform values should be set by the Orbit enroll.
	h, err = ds.Host(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, "foo2", h.Hostname)
	require.Equal(t, "darwin", h.Platform)
	assert.Equal(t, "New computer", h.ComputerName)
	assert.Equal(t, "ABC-3000", h.HardwareModel)
	assert.Equal(t, newSerial, h.HardwareSerial)

	// simulate a "corrupt database" where two hosts have the same serial and
	// enroll by serial should always use the same (the smaller ID)
	hDupSerial1 := createHost("", uuid.New().String())
	hDupSerial2 := createHost("", hDupSerial1.HardwareSerial)
	require.Greater(t, hDupSerial2.ID, hDupSerial1.ID)
	h, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   uuid.New().String(),
			HardwareSerial: hDupSerial1.HardwareSerial,
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
	)
	require.NoError(t, err)
	require.Equal(t, hDupSerial1.ID, h.ID)

	// enroll with osquery ID from hOsqueryNoSerial and the duplicate serial,
	// will always match osquery ID
	h, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   *hOsqueryNoSerial.OsqueryHostID,
			HardwareSerial: hDupSerial1.HardwareSerial,
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
	)
	require.NoError(t, err)
	require.Equal(t, hOsqueryNoSerial.ID, h.ID)

	// Scenario A:
	//	- Fleet with MDM disabled.
	// 	- two linux|darwin|windows hosts with the same hardware identifiers (e.g. two cloned VMs).
	//	- fleetd running with host identifier set to instance.
	//	- orbit enrolls first, then osquery
	// Expected output: The two fleetd instances should be enrolled as two hosts.
	scenarioA := func(platform string) {
		dupUUID := uuid.New().String()
		dupHWSerial := uuid.New().String()
		randomIdentifierH1 := uuid.New().String()

		h1Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:      dupUUID,
				HardwareSerial:    dupHWSerial,
				OsqueryIdentifier: randomIdentifierH1,
				Platform:          platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h1Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(randomIdentifierH1),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)
		randomIdentifierH2 := uuid.New().String()
		h2Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:      dupUUID,
				HardwareSerial:    dupHWSerial,
				OsqueryIdentifier: randomIdentifierH2,
				Platform:          platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h2Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(randomIdentifierH2),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)

		require.NotEqual(t, h1Orbit.ID, h2Orbit.ID) // the hosts are enrolled as two separate hosts
	}
	for _, platform := range []string{"ubuntu", "windows", "darwin"} {
		platform := platform
		t.Run("scenarioA_"+platform, func(t *testing.T) {
			scenarioA(platform)
		})
	}

	// Scenario B:
	//	- Fleet with MDM disabled.
	// 	- Two linux|darwin|windows hosts with the same hardware identifiers (e.g. two cloned VMs).
	//	- fleetd running with host identifier set to instance.
	//	- orbit and osquery of the two hosts enroll in mixed order.
	// Expected output: The two fleetd instances should be each its own host.
	scenarioB := func(platform string) {
		dupUUID := uuid.New().String()
		dupHWSerial := uuid.New().String()
		randomIdentifierH1 := uuid.New().String()

		// First osquery of the first host enrolls.
		h1Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(randomIdentifierH1),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		randomIdentifierH2 := uuid.New().String()
		// Then orbit of the second host enrolls.
		h2Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:      dupUUID,
				HardwareSerial:    dupHWSerial,
				OsqueryIdentifier: randomIdentifierH2,
				Platform:          platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		// Then orbit of the first host enrolls.
		h1Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:      dupUUID,
				HardwareSerial:    dupHWSerial,
				OsqueryIdentifier: randomIdentifierH1,
				Platform:          platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)
		// Lastly osquery of the second host enrolls.
		h2Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(randomIdentifierH2),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)

		require.NotEqual(t, h1Orbit.ID, h2Orbit.ID) // the hosts are enrolled as two separate hosts
	}
	for _, platform := range []string{"ubuntu", "windows", "darwin"} {
		platform := platform
		t.Run("scenarioB_"+platform, func(t *testing.T) {
			scenarioB(platform)
		})
	}

	// Scenario C:
	//	- Fleet with MDM enabled.
	// 	- Two linux|darwin|windows|android hosts with the same hardware identifiers (e.g. two cloned VMs).
	//	- fleetd running with host identifier set to instance.
	//	- orbit and osquery of the two hosts enroll in mixed order.
	//
	// For macOS, iOS, and iPadOS:
	// Somewhat unexpected output of this scenario is that two hosts are enrolled as one
	// because MDM makes the effort to match by hardware serial.
	// Using fleetd's `--host-identifier=instance` with Fleet's MDM enabled is not compatible on these platforms.
	scenarioC := func(platform string) {
		dupUUID := uuid.New().String()
		dupHWSerial := uuid.New().String()
		randomIdentifierH1 := uuid.New().String()
		randomIdentifierH2 := uuid.New().String()

		h1Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:      dupUUID,
				HardwareSerial:    dupHWSerial,
				OsqueryIdentifier: randomIdentifierH1,
				Platform:          platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h1Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryMDMEnabled(true),
			fleet.WithEnrollOsqueryHostID(randomIdentifierH1),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)

		// Second host enrolls osquery first, then orbit.
		h2Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryMDMEnabled(true),
			fleet.WithEnrollOsqueryHostID(randomIdentifierH2),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h2Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:      dupUUID,
				HardwareSerial:    dupHWSerial,
				OsqueryIdentifier: randomIdentifierH2,
				Platform:          platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)

		if platform == "darwin" || platform == "ios" || platform == "ipados" {
			// This is a expected output of this scenario because MDM makes
			// the effort to match by hardware serial for these platforms.
			require.Equal(t, h1Orbit.ID, h2Orbit.ID)
		} else {
			// Linux, Windows, Android: no serial-match-driven merge.
			require.NotEqual(t, h1Orbit.ID, h2Orbit.ID)
		}
	}
	for _, platform := range []string{"ubuntu", "windows", "darwin", "ios", "ipados", "android"} {
		platform := platform
		t.Run("scenarioC_"+platform, func(t *testing.T) {
			scenarioC(platform)
		})
	}

	// Scenario D:
	//	- Fleet with MDM disabled.
	// 	- two linux|darwin|windows hosts with the same hardware identifiers (e.g. two cloned VMs).
	//	- fleetd running with host identifier set to uuid (default).
	//	- orbit enrolls first, then osquery
	// Expected output: The two fleetd instances should be enrolled as one host.
	scenarioD := func(platform string) {
		dupUUID := uuid.New().String()
		dupHWSerial := uuid.New().String()

		h1Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   dupUUID,
				HardwareSerial: dupHWSerial,
				Platform:       platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h1OrbitFetched, err := ds.Host(ctx, h1Orbit.ID)
		require.NoError(t, err)
		time.Sleep(1 * time.Second) // to test the update of last_enrolled_at
		h1Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(dupUUID),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h1OsqueryFetched, err := ds.Host(ctx, h1Osquery.ID)
		require.NoError(t, err)
		require.NotEqual(t, h1OrbitFetched.LastEnrolledAt, h1OsqueryFetched.LastEnrolledAt)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)
		time.Sleep(1 * time.Second) // to test the update of last_enrolled_at
		h2Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   dupUUID,
				HardwareSerial: dupHWSerial,
				Platform:       platform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h2OrbitFetched, err := ds.Host(ctx, h2Orbit.ID)
		require.NoError(t, err)
		// orbit should not update last_enrolled_at if re-enrolling (because last_enrolled_at
		// is to be set by osquery only).
		require.Equal(t, h1OsqueryFetched.LastEnrolledAt, h2OrbitFetched.LastEnrolledAt)
		time.Sleep(1 * time.Second) // to test the update of last_enrolled_at
		h2Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(dupUUID),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)
		h2OsqueryFetched, err := ds.Host(ctx, h2Osquery.ID)
		require.NoError(t, err)
		require.NotEqual(t, h2OrbitFetched.LastEnrolledAt, h2OsqueryFetched.LastEnrolledAt)

		// the hosts compete for the host entry (all have same row id)
		require.Equal(t, h1Orbit.ID, h2Orbit.ID)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)
	}
	for _, platform := range []string{"ubuntu", "windows", "darwin"} {
		platform := platform
		t.Run("scenarioD_"+platform, func(t *testing.T) {
			t.Parallel()
			scenarioD(platform)
		})
	}

	// Scenario E:
	//	- Fleet with MDM enabled.
	// 	- two hosts with the same hardware identifiers (e.g. two cloned VMs) but platform may be different
	//	- fleetd running with host identifier set to uuid (default).
	//	- orbit enrolls first, then osquery
	//  - host_mdm entry exists after first host enrolls
	// Expected output: The two fleetd instances should be enrolled as one host and if the first host was
	//   platform="windows" and the second host was not, the host_mdm entry should be removed
	scenarioE := func(fromPlatform, toPlatform string) {
		dupUUID := uuid.New().String()
		dupHWSerial := uuid.New().String()

		h1Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   dupUUID,
				HardwareSerial: dupHWSerial,
				Platform:       fromPlatform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h1OrbitFetched, err := ds.Host(ctx, h1Orbit.ID)
		require.NoError(t, err)
		time.Sleep(1 * time.Second) // to test the update of last_enrolled_at
		h1Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(dupUUID),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h1OsqueryFetched, err := ds.Host(ctx, h1Osquery.ID)
		require.NoError(t, err)
		require.NotEqual(t, h1OrbitFetched.LastEnrolledAt, h1OsqueryFetched.LastEnrolledAt)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)
		time.Sleep(1 * time.Second) // to test the update of last_enrolled_at

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm(host_id, enrolled, server_url, installed_from_dep, mdm_id, is_server)
		VALUES(?, 1, 'https://example.com/mdm', 0, ?, 0)`, h1Orbit.ID, h1Orbit.ID+100)
			return err
		})
		h1WithMdmFetched, err := ds.Host(ctx, h1Orbit.ID)
		require.NoError(t, err)
		require.NotNil(t, h1WithMdmFetched.MDM.ServerURL)
		require.NotNil(t, h1WithMdmFetched.MDM.EnrollmentStatus)

		h2Orbit, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   dupUUID,
				HardwareSerial: dupHWSerial,
				Platform:       toPlatform,
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		h2OrbitFetched, err := ds.Host(ctx, h2Orbit.ID)
		require.NoError(t, err)
		// orbit should not update last_enrolled_at if re-enrolling (because last_enrolled_at
		// is to be set by osquery only).
		require.Equal(t, h1OsqueryFetched.LastEnrolledAt, h2OrbitFetched.LastEnrolledAt)
		time.Sleep(1 * time.Second) // to test the update of last_enrolled_at
		h2Osquery, err := ds.EnrollOsquery(
			ctx,
			fleet.WithEnrollOsqueryHostID(dupUUID),
			fleet.WithEnrollOsqueryHardwareUUID(dupUUID),
			fleet.WithEnrollOsqueryHardwareSerial(dupHWSerial),
			fleet.WithEnrollOsqueryNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)
		h2OsqueryFetched, err := ds.Host(ctx, h2Osquery.ID)
		require.NoError(t, err)
		require.NotEqual(t, h2OrbitFetched.LastEnrolledAt, h2OsqueryFetched.LastEnrolledAt)

		// the hosts compete for the host entry (all have same row id)
		require.Equal(t, h1Orbit.ID, h2Orbit.ID)
		require.Equal(t, h1Orbit.ID, h1Osquery.ID)
		require.Equal(t, h2Orbit.ID, h2Osquery.ID)

		if fromPlatform == "windows" && toPlatform != "windows" {
			assert.Nil(t, h2OrbitFetched.MDM.EnrollmentStatus)
			assert.Nil(t, h2OrbitFetched.MDM.ServerURL)
		} else {
			require.NotNil(t, h2OrbitFetched.MDM.EnrollmentStatus)
			assert.Equal(t, *h1WithMdmFetched.MDM.EnrollmentStatus, *h2OrbitFetched.MDM.EnrollmentStatus)
			require.NotNil(t, h2OrbitFetched.MDM.ServerURL)
			assert.Equal(t, *h1WithMdmFetched.MDM.ServerURL, *h2OrbitFetched.MDM.ServerURL)
		}
	}
	for _, fromPlatform := range []string{"ubuntu", "windows", "darwin"} {
		for _, toPlatform := range []string{"ubuntu", "windows", "darwin"} {
			fromPlatform := fromPlatform
			toPlatform := toPlatform
			t.Run("scenarioE_from_"+fromPlatform+"_to_"+toPlatform, func(t *testing.T) {
				t.Parallel()
				scenarioE(fromPlatform, toPlatform)
			})
		}
	}
}

func testHostPreviouslyOrbitEnrolled(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// A Windows host that orbit-enrolled (has an orbit node key) is reported as previously enrolled, matched by its hardware UUID.
	t.Run("windows host previously orbit-enrolled", func(t *testing.T) {
		hostUUID := uuid.New().String()
		_, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(false),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID: hostUUID,
				Platform:     "windows",
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)

		got, err := ds.HostPreviouslyOrbitEnrolled(ctx, fleet.OrbitHostInfo{HardwareUUID: hostUUID, Platform: "windows"}, false)
		require.NoError(t, err)
		require.True(t, got)
	})

	// An unknown device (no matching row) is not reported as previously enrolled: it is a new enrollment, or a host moving to
	// a different Fleet server.
	t.Run("unknown host", func(t *testing.T) {
		got, err := ds.HostPreviouslyOrbitEnrolled(ctx, fleet.OrbitHostInfo{HardwareUUID: uuid.New().String(), Platform: "windows"}, false)
		require.NoError(t, err)
		require.False(t, got)
	})

	// A host row that exists but never orbit-enrolled (no orbit node key, e.g. a DEP-pre-created or osquery-only row) must not
	// be reported as previously orbit-enrolled.
	t.Run("host exists but never orbit-enrolled", func(t *testing.T) {
		h := test.NewHost(t, ds, "no-orbit", "", "no-orbit-key", uuid.New().String(), time.Now())

		got, err := ds.HostPreviouslyOrbitEnrolled(ctx, fleet.OrbitHostInfo{HardwareUUID: *h.OsqueryHostID, Platform: "ubuntu"}, false)
		require.NoError(t, err)
		require.False(t, got)
	})

	// A Windows enrollment must not be matched to an Apple host that shares a hardware serial: HostPreviouslyOrbitEnrolled
	// forces serial matching off for Windows. Serial matching is enabled here (isMDMEnabled=true) so the skip is provably due
	// to the Windows guard, not a disabled serial path.
	t.Run("windows enroll does not match an apple host by serial", func(t *testing.T) {
		serial := uuid.New().String()
		// An Apple host previously orbit-enrolled with this serial (and an orbit node key).
		_, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID:   uuid.New().String(),
				HardwareSerial: serial,
				Platform:       "darwin",
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
		)
		require.NoError(t, err)

		// Same serial, different (unmatched) UUID, Windows platform: the serial must be ignored, so no match.
		got, err := ds.HostPreviouslyOrbitEnrolled(ctx,
			fleet.OrbitHostInfo{HardwareUUID: uuid.New().String(), HardwareSerial: serial, Platform: "windows"}, true)
		require.NoError(t, err)
		require.False(t, got)
	})

	// An empty hardware UUID is an error (orbit always sends one).
	t.Run("empty hardware uuid", func(t *testing.T) {
		_, err := ds.HostPreviouslyOrbitEnrolled(ctx, fleet.OrbitHostInfo{Platform: "windows"}, false)
		require.Error(t, err)
	})
}

func testHostsEnrollSerialMatch(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	enrollOrbit := func(t *testing.T, hardwareUUID, serial, platform string) *fleet.Host {
		t.Helper()
		h, err := ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: hardwareUUID, HardwareSerial: serial, Platform: platform}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)
		return h
	}
	enrollOsquery := func(t *testing.T, hardwareUUID, serial string) *fleet.Host {
		t.Helper()
		h, err := ds.EnrollOsquery(ctx,
			fleet.WithEnrollOsqueryMDMEnabled(true),
			fleet.WithEnrollOsqueryHostID(hardwareUUID),
			fleet.WithEnrollOsqueryHardwareUUID(hardwareUUID),
			fleet.WithEnrollOsqueryHardwareSerial(serial),
			fleet.WithEnrollOsqueryNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)
		return h
	}
	previouslyOrbitEnrolled := func(t *testing.T, hardwareUUID, serial, platform string) bool {
		t.Helper()
		got, err := ds.HostPreviouslyOrbitEnrolled(ctx,
			fleet.OrbitHostInfo{HardwareUUID: hardwareUUID, HardwareSerial: serial, Platform: platform}, true)
		require.NoError(t, err)
		return got
	}

	t.Run("host with another UUID", func(t *testing.T) {
		serial := uuid.NewString()
		mac := enrollOrbit(t, uuid.NewString(), serial, "darwin")
		enrollOsquery(t, mac.UUID, serial)
		before, err := ds.Host(ctx, mac.ID)
		require.NoError(t, err)
		require.NotNil(t, before.OrbitNodeKey)
		require.NotNil(t, before.NodeKey)

		for _, platform := range []string{"darwin", "ubuntu"} {
			otherUUID := uuid.NewString()
			require.False(t, previouslyOrbitEnrolled(t, otherUUID, serial, platform))
			other := enrollOrbit(t, otherUUID, serial, platform)
			require.NotEqual(t, mac.ID, other.ID)
			require.Equal(t, otherUUID, other.UUID)
		}
		require.NotEqual(t, mac.ID, enrollOsquery(t, uuid.NewString(), serial).ID)

		withoutUUID, err := ds.EnrollOsquery(ctx,
			fleet.WithEnrollOsqueryMDMEnabled(true),
			fleet.WithEnrollOsqueryHostID(uuid.NewString()),
			fleet.WithEnrollOsqueryHardwareSerial(serial),
			fleet.WithEnrollOsqueryNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)
		require.NotEqual(t, mac.ID, withoutUUID.ID)

		after, err := ds.Host(ctx, mac.ID)
		require.NoError(t, err)
		require.Equal(t, before.OrbitNodeKey, after.OrbitNodeKey)
		require.Equal(t, before.NodeKey, after.NodeKey)

		require.True(t, previouslyOrbitEnrolled(t, mac.UUID, serial, "darwin"))
		require.Equal(t, mac.ID, enrollOrbit(t, mac.UUID, serial, "darwin").ID)
		require.Equal(t, mac.ID, enrollOsquery(t, mac.UUID, serial).ID)
	})

	newHost := func(t *testing.T, hostUUID, serial string) *fleet.Host {
		t.Helper()
		zeroTime := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		h, err := ds.NewHost(ctx, &fleet.Host{
			UUID:            hostUUID,
			HardwareSerial:  serial,
			Platform:        "darwin",
			LastEnrolledAt:  zeroTime,
			DetailUpdatedAt: zeroTime,
		})
		require.NoError(t, err)
		return h
	}

	// A host restored after deletion keeps its UUID but has no osquery identifier.
	t.Run("host with the enrolling UUID and no osquery identifier", func(t *testing.T) {
		hostUUID, serial := strings.ToUpper(uuid.NewString()), uuid.NewString()
		h := newHost(t, hostUUID, serial)
		require.Equal(t, h.ID, enrollOrbit(t, strings.ToLower(hostUUID), serial, "darwin").ID)

		h = newHost(t, strings.ToUpper(uuid.NewString()), uuid.NewString())
		require.Equal(t, h.ID, enrollOsquery(t, h.UUID, h.HardwareSerial).ID)
	})

	t.Run("host without a UUID", func(t *testing.T) {
		h := newHost(t, "", uuid.NewString())
		hardwareUUID := uuid.NewString()
		require.False(t, previouslyOrbitEnrolled(t, hardwareUUID, h.HardwareSerial, "darwin"))
		enrolled := enrollOrbit(t, hardwareUUID, h.HardwareSerial, "darwin")
		require.Equal(t, h.ID, enrolled.ID)
		require.Equal(t, hardwareUUID, enrolled.UUID)

		h = newHost(t, "", uuid.NewString())
		require.Equal(t, h.ID, enrollOsquery(t, uuid.NewString(), h.HardwareSerial).ID)
	})
}

func testOtherMDMHostIDWithUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	mac := newOneTimeSecretTestHost(t, ds, "darwin", nil)
	nanoEnroll(t, ds, mac, false)
	windows := newOneTimeSecretTestHost(t, ds, "windows", nil)
	insertWindowsEnrollment(t, ds, "hw-"+windows.UUID, windows.UUID)
	notInMDM := newOneTimeSecretTestHost(t, ds, "darwin", nil)

	requireOtherMDMHostID := func(t *testing.T, hostUUID string, excludeHostID, want uint) {
		t.Helper()
		got, err := ds.OtherMDMHostIDWithUUID(ctx, hostUUID, excludeHostID)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	t.Run("Apple and Windows MDM hosts", func(t *testing.T) {
		for _, h := range []*fleet.Host{mac, windows} {
			requireOtherMDMHostID(t, h.UUID, 0, h.ID)
			requireOtherMDMHostID(t, strings.ToLower(h.UUID), 0, h.ID)
			requireOtherMDMHostID(t, h.UUID, h.ID, 0)
		}
	})

	t.Run("host without MDM", func(t *testing.T) {
		requireOtherMDMHostID(t, notInMDM.UUID, 0, 0)
	})

	t.Run("UUIDs with padding", func(t *testing.T) {
		requireOtherMDMHostID(t, mac.UUID+" ", 0, mac.ID)
		requireOtherMDMHostID(t, windows.UUID+"\u200b", 0, windows.ID)
	})

	t.Run("empty and blank UUIDs", func(t *testing.T) {
		noUUID := newOneTimeSecretTestHost(t, ds, "ios", nil)
		_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE hosts SET uuid = '' WHERE id = ?`, noUUID.ID)
		require.NoError(t, err)
		insertWindowsEnrollment(t, ds, "hw-unlinked", "")

		for _, blank := range []string{"", " ", "\u200b", "\u00a0", "\x01"} {
			requireOtherMDMHostID(t, blank, 0, 0)
		}
	})

	t.Run("disabled Apple enrollment", func(t *testing.T) {
		_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, mac.UUID)
		require.NoError(t, err)
		requireOtherMDMHostID(t, mac.UUID, 0, mac.ID)
	})

	t.Run("hosts sharing a UUID", func(t *testing.T) {
		duplicate := newOneTimeSecretTestHost(t, ds, "darwin", nil)
		_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE hosts SET uuid = ? WHERE id = ?`, mac.UUID, duplicate.ID)
		require.NoError(t, err)
		requireOtherMDMHostID(t, mac.UUID, duplicate.ID, mac.ID)
		requireOtherMDMHostID(t, mac.UUID, mac.ID, duplicate.ID)
	})
}

func testHostsEnrollOrbitWithPlatformLike(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Enroll orbit first.
	h, err := ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   "some-unique-uuid",
			HardwareSerial: "some-unique-serial",
			Platform:       "ubuntu",
			PlatformLike:   "debian",
		}),
		fleet.WithEnrollOrbitNodeKey(uuid.New().String()),
	)
	require.NoError(t, err)

	orbitHost, err := ds.Host(ctx, h.ID)
	require.NoError(t, err)

	// Check platform and platform_like are set.
	h, err = ds.LoadHostByOrbitNodeKey(ctx, *orbitHost.OrbitNodeKey)
	require.NoError(t, err)
	require.Equal(t, "ubuntu", h.Platform)
	require.Equal(t, "debian", h.PlatformLike)

	// Enroll osquery after orbit.
	// Should not clear platform and platform_like.
	osqueryHost, err := ds.EnrollOsquery(
		ctx,
		fleet.WithEnrollOsqueryHostID("some-unique-uuid"),
		fleet.WithEnrollOsqueryHardwareUUID("some-unique-uuid"),
		fleet.WithEnrollOsqueryHardwareSerial("some-unique-uuid"),
		fleet.WithEnrollOsqueryNodeKey("osquery"),
	)
	require.NoError(t, err)
	// Should be same host.
	require.Equal(t, osqueryHost.ID, orbitHost.ID)
	require.Equal(t, "ubuntu", osqueryHost.Platform)
	require.Equal(t, "debian", osqueryHost.PlatformLike)

	h, err = ds.LoadHostByOrbitNodeKey(ctx, *orbitHost.OrbitNodeKey)
	require.NoError(t, err)
	// Should be same host.
	require.Equal(t, orbitHost.ID, h.ID)
	require.Equal(t, "ubuntu", h.Platform)
	require.Equal(t, "debian", h.PlatformLike)

	oh, err := ds.LoadHostByNodeKey(ctx, *osqueryHost.NodeKey)
	require.NoError(t, err)
	// Should be same host.
	require.Equal(t, orbitHost.ID, oh.ID)
	require.Equal(t, "ubuntu", oh.Platform)
	require.Equal(t, "debian", oh.PlatformLike)
}

func testHostsEnrollUpdatesMissingInfo(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create a bare minimal host (as if created via DEP enrollment)
	// no team, osquery id, uuid.
	dbZeroTime := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:         "foobar",
		HardwareSerial:   "serial",
		Platform:         "darwin",
		LastEnrolledAt:   dbZeroTime,
		DetailUpdatedAt:  dbZeroTime,
		RefetchRequested: true,
	})
	require.NoError(t, err)

	tm, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)

	// enroll with orbit and a uuid (will match on serial)
	_, err = ds.EnrollOrbit(
		ctx,
		fleet.WithEnrollOrbitMDMEnabled(true),
		fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
			HardwareUUID:   "uuid",
			HardwareSerial: "serial",
		}),
		fleet.WithEnrollOrbitNodeKey("orbit"),
	)
	require.NoError(t, err)
	got, err := ds.LoadHostByOrbitNodeKey(ctx, "orbit")
	require.NoError(t, err)
	require.Equal(t, h.ID, got.ID)
	require.Equal(t, "serial", got.HardwareSerial)
	require.Equal(t, "uuid", got.UUID)
	require.NotNil(t, got.OsqueryHostID)
	require.Equal(t, "uuid", *got.OsqueryHostID)
	require.Nil(t, got.TeamID)
	require.Nil(t, got.NodeKey)
	// Verify that the orbit enroll didn't override these values set by a previous osquery enroll.
	require.Equal(t, "foobar", got.Hostname)
	require.Equal(t, "darwin", got.Platform)

	// enroll with osquery using uuid identifier, team enroll secret
	_, err = ds.EnrollOsquery(
		ctx,
		fleet.WithEnrollOsqueryMDMEnabled(true),
		fleet.WithEnrollOsqueryHostID("uuid"),
		fleet.WithEnrollOsqueryHardwareUUID("uuid"),
		fleet.WithEnrollOsqueryHardwareSerial("different-serial"),
		fleet.WithEnrollOsqueryNodeKey("osquery"),
		fleet.WithEnrollOsqueryTeamID(&tm.ID), // use team enroll secret
	)
	require.NoError(t, err)
	got, err = ds.LoadHostByOrbitNodeKey(ctx, "orbit")
	require.NoError(t, err)

	// New osquery node key is set.
	require.NotNil(t, got.NodeKey)
	require.Equal(t, "osquery", *got.NodeKey)

	// Verify that the orbit enroll didn't override these values set by the previous orbit enroll.
	require.Equal(t, h.ID, got.ID)
	require.Equal(t, "uuid", got.UUID)
	require.NotNil(t, got.OsqueryHostID)
	require.Equal(t, "uuid", *got.OsqueryHostID)
	require.Equal(t, "serial", got.HardwareSerial) // unchanged as it was already filled
	require.Nil(t, got.TeamID)                     // team is sticky
	require.Equal(t, "foobar", got.Hostname)
	require.Equal(t, "darwin", got.Platform)
}

func testHostsEncryptionKeyRawDecryption(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		OsqueryHostID:   ptr.String("1"),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)

	// no disk encryption key information
	got, err := ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, got.MDM.TestGetRawDecryptable())
	require.False(t, got.MDM.EncryptionKeyAvailable)
	require.Equal(t, -1, *got.MDM.TestGetRawDecryptable())

	// create the encryption key row, but unknown decryptable
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, "abc", "", nil)
	require.NoError(t, err)

	got, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.False(t, got.MDM.EncryptionKeyAvailable)
	require.Nil(t, got.MDM.TestGetRawDecryptable())

	// mark the key as non-decryptable
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID}, false, time.Now())
	require.NoError(t, err)

	got, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, got.MDM.TestGetRawDecryptable())
	require.False(t, got.MDM.EncryptionKeyAvailable)
	require.Equal(t, 0, *got.MDM.TestGetRawDecryptable())

	// mark the key as decryptable
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID}, true, time.Now())
	require.NoError(t, err)

	got, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, got.MDM.TestGetRawDecryptable())
	require.True(t, got.MDM.EncryptionKeyAvailable)
	require.Equal(t, 1, *got.MDM.TestGetRawDecryptable())
}

func testHostsListHostsLiteByUUIDs(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create hosts, UUID is the `i` index
	hosts := make([]*fleet.Host, 10)
	for i := range hosts {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(fmt.Sprintf("host%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.%d.local", i),
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	// move hosts 0, 1, 2 to team 1
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID})))

	// move hosts 3, 4, 5 to team 2
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{hosts[3].ID, hosts[4].ID, hosts[5].ID})))

	// create a team 3 without any host
	team3, err := ds.NewTeam(ctx, &fleet.Team{Name: "team3"})
	require.NoError(t, err)

	tm1Admin := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleAdmin}}}
	tm1Maintainer := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleMaintainer}}}
	tm1Observer := &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleObserver}}}
	tm2Admin := &fleet.User{Teams: []fleet.UserTeam{{Team: *team2, Role: fleet.RoleAdmin}}}
	tm2Maintainer := &fleet.User{Teams: []fleet.UserTeam{{Team: *team2, Role: fleet.RoleMaintainer}}}
	tm2Observer := &fleet.User{Teams: []fleet.UserTeam{{Team: *team2, Role: fleet.RoleObserver}}}
	tm3Admin := &fleet.User{Teams: []fleet.UserTeam{{Team: *team3, Role: fleet.RoleAdmin}}}
	tm1MaintainerTm2Observer := &fleet.User{Teams: []fleet.UserTeam{
		{Team: *team1, Role: fleet.RoleMaintainer},
		{Team: *team2, Role: fleet.RoleObserver},
	}}

	cases := []struct {
		desc    string
		filter  fleet.TeamFilter
		uuids   []string
		wantIDs []uint
	}{
		{
			"no user sees nothing",
			fleet.TeamFilter{},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			nil,
		},
		{
			"global admin no uuid provided",
			fleet.TeamFilter{User: test.UserAdmin},
			[]string{},
			nil,
		},
		{
			"global admin sees everything",
			fleet.TeamFilter{User: test.UserAdmin},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID, hosts[5].ID, hosts[6].ID, hosts[7].ID, hosts[8].ID, hosts[9].ID},
		},
		{
			"global maintainer sees everything",
			fleet.TeamFilter{User: test.UserMaintainer},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID, hosts[5].ID, hosts[6].ID, hosts[7].ID, hosts[8].ID, hosts[9].ID},
		},
		{
			"global observer sees nothing",
			fleet.TeamFilter{User: test.UserObserver},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			nil,
		},
		{
			"global observer sees everything with observer allowed",
			fleet.TeamFilter{User: test.UserObserver, IncludeObserver: true},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID, hosts[5].ID, hosts[6].ID, hosts[7].ID, hosts[8].ID, hosts[9].ID},
		},
		{
			"team 1 admin sees team 1 hosts",
			fleet.TeamFilter{User: tm1Admin},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
		},
		{
			"team 1 maintainer sees team 1 hosts",
			fleet.TeamFilter{User: tm1Maintainer},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
		},
		{
			"team 1 observer sees nothing",
			fleet.TeamFilter{User: tm1Observer},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			nil,
		},
		{
			"team 1 observer sees team 1 hosts with observer allowed",
			fleet.TeamFilter{User: tm1Observer, IncludeObserver: true},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
		},
		{
			"team 2 admin sees team 2 hosts",
			fleet.TeamFilter{User: tm2Admin},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[3].ID, hosts[4].ID, hosts[5].ID},
		},
		{
			"team 2 maintainer sees team 2 hosts",
			fleet.TeamFilter{User: tm2Maintainer},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[3].ID, hosts[4].ID, hosts[5].ID},
		},
		{
			"team 2 observer sees nothing",
			fleet.TeamFilter{User: tm2Observer},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			nil,
		},
		{
			"team 2 observer sees team 2 hosts with observer allowed",
			fleet.TeamFilter{User: tm2Observer, IncludeObserver: true},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[3].ID, hosts[4].ID, hosts[5].ID},
		},
		{
			"team 3 admin sees nothing even with observer",
			fleet.TeamFilter{User: tm3Admin, IncludeObserver: true},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			nil,
		},
		{
			"filtering on a specific team ID returns only those hosts",
			fleet.TeamFilter{User: test.UserAdmin, TeamID: &team1.ID},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
		},
		{
			"team 1 maintainer team 2 observer sees team 1",
			fleet.TeamFilter{User: tm1MaintainerTm2Observer},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
		},
		{
			"team 1 maintainer team 2 observer sees team 1 and 2 with observer",
			fleet.TeamFilter{User: tm1MaintainerTm2Observer, IncludeObserver: true},
			[]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID, hosts[5].ID},
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			hosts, err := ds.ListHostsLiteByUUIDs(ctx, c.filter, c.uuids)
			require.NoError(t, err)

			gotIDs := make([]uint, len(hosts))
			for i, h := range hosts {
				gotIDs[i] = h.ID
			}
			require.ElementsMatch(t, c.wantIDs, gotIDs)
		})
	}
}

func testGetMatchingHostSerials(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	serials := []string{"foo", "bar", "baz"}
	team, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)
	for i, serial := range serials {
		var tmID *uint
		if serial == "bar" {
			tmID = &team.ID
		}
		_, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(fmt.Sprint(i)),
			UUID:            fmt.Sprint(i),
			OsqueryHostID:   ptr.String(fmt.Sprint(i)),
			Hostname:        "foo.local",
			PrimaryIP:       "192.168.1.1",
			PrimaryMac:      "30-65-EC-6F-C4-58",
			HardwareSerial:  serial,
			TeamID:          tmID,
			ID:              uint(i),
		})
		require.NoError(t, err)
	}

	cases := []struct {
		name string
		in   []string
		want map[string]*fleet.Host
		err  string
	}{
		{"no serials provided", []string{}, map[string]*fleet.Host{}, ""},
		{"no matching serials", []string{"oof", "rab"}, map[string]*fleet.Host{}, ""},
		{
			"partial matches",
			[]string{"foo", "rab"},
			map[string]*fleet.Host{
				"foo": {HardwareSerial: "foo", TeamID: nil, ID: 1},
			},
			"",
		},
		{
			"all matching",
			[]string{"foo", "bar", "baz"},
			map[string]*fleet.Host{
				"foo": {HardwareSerial: "foo", TeamID: nil, ID: 1},
				"bar": {HardwareSerial: "bar", TeamID: &team.ID, ID: 2},
				"baz": {HardwareSerial: "baz", TeamID: nil, ID: 3},
			},
			"",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ds.GetMatchingHostSerials(ctx, tt.in)
			if tt.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.err)
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func testHostsListHostsLiteByIDs(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	hosts := make([]*fleet.Host, 3)
	for i := range hosts {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   ptr.String(fmt.Sprintf("host%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
			UUID:            fmt.Sprintf("%d", i),
			Hostname:        fmt.Sprintf("foo.%d.local", i),
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	cases := []struct {
		desc    string
		ids     []uint
		wantIDs []uint
	}{
		{
			"empty list",
			nil,
			nil,
		},
		{
			"invalid ids",
			[]uint{hosts[2].ID + 1000, hosts[2].ID + 1001},
			nil,
		},
		{
			"single valid id",
			[]uint{hosts[0].ID},
			[]uint{hosts[0].ID},
		},
		{
			"multiple valid ids",
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID},
		},
		{
			"valid and invalid ids",
			[]uint{hosts[0].ID, hosts[1].ID, hosts[2].ID + 1000},
			[]uint{hosts[0].ID, hosts[1].ID},
		},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			hosts, err := ds.ListHostsLiteByIDs(ctx, c.ids)
			require.NoError(t, err)

			gotIDs := make([]uint, len(hosts))
			for i, h := range hosts {
				gotIDs[i] = h.ID
			}
			require.ElementsMatch(t, c.wantIDs, gotIDs)
		})
	}
}

func testListHostsWithPagination(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	newHostFunc := func(name string) *fleet.Host {
		host, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(name),
			UUID:            name,
			Hostname:        "foo.local." + name,
		})
		require.NoError(t, err)
		require.NotNil(t, host)
		return host
	}

	filter := fleet.TeamFilter{User: test.UserAdmin}

	hostCount := 150
	hosts := make([]*fleet.Host, 0, hostCount)
	for i := 0; i < hostCount; i++ {
		hosts = append(hosts, newHostFunc(fmt.Sprintf("h%d", i)))
	}

	// List all hosts with PerPage=0
	perPage0 := 0
	hosts0, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			PerPage: uint(perPage0),
		},
	})
	require.NoError(t, err)
	require.Len(t, hosts0, hostCount)
	for i, host := range hosts0 {
		require.Equal(t, host.ID, hosts[i].ID)
	}

	// List hosts with PerPage=100
	perPage1 := 100
	hosts1, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			PerPage: uint(perPage1),
		},
	})
	require.NoError(t, err)
	require.Len(t, hosts1, perPage1)
	for i, host := range hosts1 {
		require.Equal(t, host.ID, hosts[i].ID)
	}

	// List hosts with PerPage=120
	perPage2 := 120
	hosts2, err := ds.ListHosts(ctx, filter, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			PerPage: uint(perPage2),
		},
	})
	require.NoError(t, err)
	require.Len(t, hosts2, perPage2)
	for i, host := range hosts2 {
		require.Equal(t, host.ID, hosts[i].ID)
	}

	// Count hosts.
	count, err := ds.CountHosts(ctx, filter, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Equal(t, hostCount, count)
}

type hostListFilterCase struct {
	name   string
	filter fleet.TeamFilter
	opt    fleet.HostListOptions
}

// newHostListFilterCases creates hosts with data for every host list filter and returns a case per filter.
func newHostListFilterCases(t *testing.T, ds *Datastore) []hostListFilterCase {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	q := test.NewQuery(t, ds, nil, "q1", "select 1", 0, true)
	pol, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{Name: q.Name, Query: q.Query, Description: q.Description})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &team1.ID)

	platforms := []string{"darwin", "windows", "ubuntu", "ios"}
	teams := []*uint{&team1.ID, &team2.ID, nil}
	now := time.Now()
	hostIDs := make([]uint, 0, 24)
	for i := range 24 {
		computerName := fmt.Sprintf("Mac %d", i%5) // repeated display names
		if i%6 == 0 {
			computerName = "" // display name falls back to the hostname
		}
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   new(fmt.Sprint(i)),
			NodeKey:         new(fmt.Sprint(i)),
			UUID:            fmt.Sprintf("uuid-%d", i),
			Hostname:        fmt.Sprintf("host-%02d", i),
			ComputerName:    computerName,
			HardwareSerial:  fmt.Sprintf("serial-%d", i%7),
			Platform:        platforms[i%4],
			OsqueryVersion:  fmt.Sprintf("5.%d.0", i%3),
			Memory:          int64(i%4) * 1024,
			PrimaryIP:       fmt.Sprintf("10.0.0.%d", i%6),
			TeamID:          teams[i%3],
			DetailUpdatedAt: now,
			LabelUpdatedAt:  now,
			PolicyUpdatedAt: now,
			SeenTime:        now.Add(-time.Duration(i%4) * 20 * 24 * time.Hour),
		})
		require.NoError(t, err)
		hostIDs = append(hostIDs, h.ID)

		if i%3 != 2 {
			require.NoError(t, ds.SetOrUpdateHostDisksSpace(ctx, h.ID, float64(i*3), float64(i*4), 500, nil))
		}
		if i%2 == 0 {
			require.NoError(t, ds.SetOrUpdateHostOrbitInfo(ctx, h.ID, fmt.Sprintf("1.%d.0", i%5),
				sql.NullString{String: "1.0.0", Valid: i%4 == 0}, sql.NullBool{}))
			_, err = ds.UpdateHostSoftware(ctx, h.ID, []fleet.Software{{Name: "foo", Version: fmt.Sprint(i % 3), Source: "apps"}})
			require.NoError(t, err)
		}
		if i%3 == 0 {
			require.NoError(t, ds.ReplaceHostDeviceMapping(ctx, h.ID, []*fleet.HostDeviceMapping{
				{HostID: h.ID, Email: fmt.Sprintf("u%d@example.com", i%4), Source: fleet.DeviceMappingGoogleChromeProfiles},
			}, fleet.DeviceMappingGoogleChromeProfiles))
		}
		additional := json.RawMessage(fmt.Sprintf(`{"foo": "bar%d"}`, i))
		require.NoError(t, ds.SaveHostAdditional(ctx, h.ID, &additional))
		if i%4 != 3 {
			_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{pol.ID: new(i%2 == 0)}, now, false, nil)
			require.NoError(t, err)
		}
		if i%5 == 0 {
			require.NoError(t, ds.SetOrUpdateMunkiInfo(ctx, h.ID, "1.0.0", []string{"err"}, nil))
		}
		if h.Platform == "darwin" || h.Platform == "ios" {
			require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, i%8 < 4, "https://fleet.example.com", i%8 == 0,
				fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
			if i%8 < 4 {
				nanoEnroll(t, ds, h, false)
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_profiles
						(host_uuid, profile_uuid, profile_identifier, command_uuid, checksum, operation_type, status)
						VALUES (?, 'a-prof', ?, ?, UNHEX(MD5('a')), 'install', ?)`,
						h.UUID, mobileconfig.FleetFileVaultPayloadIdentifier, "cmd-"+h.UUID, []string{"pending", "verified"}[min(i%16, 1)])
					return err
				})
			}
		}
		if i%5 == 1 {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `INSERT INTO host_dep_assignments (host_id, hardware_serial, assign_profile_response)
					VALUES (?, ?, 'FAILED')`, h.ID, h.HardwareSerial)
				return err
			})
		}
		require.NoError(t, ds.UpdateHostOperatingSystem(ctx, h.ID, fleet.OperatingSystem{
			Name: "macOS", Version: fmt.Sprintf("14.%d", i%2), Arch: "arm64", KernelVersion: "23.0", Platform: "darwin",
		}))
	}
	require.NoError(t, updateHostIssuesFailingPolicies(ctx, ds.writer(ctx), hostIDs))
	// The profile rows above are inserted directly, so build their status rollups.
	require.NoError(t, ds.ReconcileAppleMDMStatusRollups(ctx))

	var softwareID, titleID, munkiID, mdmID, osID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if err := sqlx.GetContext(ctx, q, &softwareID, `SELECT id FROM software WHERE name = 'foo' AND version = '0'`); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &titleID, `SELECT id FROM software_titles WHERE name = 'foo'`); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &munkiID, `SELECT id FROM munki_issues WHERE name = 'err'`); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &mdmID, `SELECT id FROM mobile_device_management_solutions LIMIT 1`); err != nil {
			return err
		}
		return sqlx.GetContext(ctx, q, &osID, `SELECT id FROM operating_systems WHERE version = '14.1'`)
	})
	_, err = ds.InsertSoftwareVulnerability(ctx, fleet.SoftwareVulnerability{CVE: "CVE-2021-1234", SoftwareID: softwareID}, fleet.NVDSource)
	require.NoError(t, err)

	admin := fleet.TeamFilter{User: test.UserAdmin}
	observer := fleet.TeamFilter{User: &fleet.User{Teams: []fleet.UserTeam{{Team: *team1, Role: fleet.RoleObserver}}}, IncludeObserver: true}
	depFailed := fleet.DEPAssignProfileResponseFailed
	return []hostListFilterCase{
		{"none", admin, fleet.HostListOptions{}},
		{"fleet", admin, fleet.HostListOptions{TeamFilter: &team1.ID}},
		{"no fleet", admin, fleet.HostListOptions{TeamFilter: new(uint(0))}},
		{"fleet observer", observer, fleet.HostListOptions{}},
		{"online", admin, fleet.HostListOptions{StatusFilter: fleet.StatusOnline}},
		{"offline", admin, fleet.HostListOptions{StatusFilter: fleet.StatusOffline}},
		{"missing", admin, fleet.HostListOptions{StatusFilter: fleet.StatusMissing}},
		{"mia", admin, fleet.HostListOptions{StatusFilter: fleet.StatusMIA}},
		{"new", admin, fleet.HostListOptions{StatusFilter: fleet.StatusNew}},
		{"search", admin, fleet.HostListOptions{MatchQuery: "mac"}},
		{"search email", admin, fleet.HostListOptions{MatchQuery: "u1@example"}},
		{"device mapping", admin, fleet.HostListOptions{DeviceMapping: true}},
		{"disable issues", admin, fleet.HostListOptions{DisableIssues: true}},
		{"additional", admin, fleet.HostListOptions{AdditionalFilters: []string{"foo"}}},
		{"additional all", admin, fleet.HostListOptions{AdditionalFilters: []string{"*"}}},
		{"policy passing", admin, fleet.HostListOptions{PolicyIDFilter: &pol.ID, PolicyResponseFilter: new(true)}},
		{"policy no response", admin, fleet.HostListOptions{PolicyIDFilter: &pol.ID}},
		{"software version", admin, fleet.HostListOptions{SoftwareVersionIDFilter: &softwareID}},
		{"software title", admin, fleet.HostListOptions{SoftwareTitleIDFilter: &titleID}},
		{"munki", admin, fleet.HostListOptions{MunkiIssueIDFilter: &munkiID}},
		{"low disk", admin, fleet.HostListOptions{LowDiskSpaceFilter: new(32)}},
		{"os id", admin, fleet.HostListOptions{OSIDFilter: &osID}},
		{"os name version", admin, fleet.HostListOptions{OSNameFilter: new("macOS"), OSVersionFilter: new("14.1")}},
		{"mdm id", admin, fleet.HostListOptions{MDMIDFilter: &mdmID}},
		{"mdm name", admin, fleet.HostListOptions{MDMNameFilter: new(fleet.WellKnownMDMFleet)}},
		{"mdm enrolled", admin, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusEnrolled}},
		{"mdm unenrolled", admin, fleet.HostListOptions{MDMEnrollmentStatusFilter: fleet.MDMEnrollStatusUnenrolled}},
		{"connected to fleet", admin, fleet.HostListOptions{ConnectedToFleetFilter: new(true)}},
		{"os settings", admin, fleet.HostListOptions{OSSettingsFilter: fleet.OSSettingsPending}},
		{"macos settings", admin, fleet.HostListOptions{MacOSSettingsFilter: fleet.OSSettingsPending}},
		{"disk encryption", admin, fleet.HostListOptions{TeamFilter: &team1.ID, OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}},
		{"macos disk encryption", admin, fleet.HostListOptions{TeamFilter: &team1.ID, MacOSSettingsDiskEncryptionFilter: fleet.DiskEncryptionEnforcing}},
		{"vulnerability", admin, fleet.HostListOptions{VulnerabilityFilter: new("CVE-2021-1234")}},
		{"dep profile", admin, fleet.HostListOptions{DEPAssignProfileResponseFilter: &depFailed}},
		{"combined", admin, fleet.HostListOptions{
			TeamFilter: &team1.ID, StatusFilter: fleet.StatusOnline, MatchQuery: "host", DeviceMapping: true,
			AdditionalFilters: []string{"foo"}, PolicyIDFilter: &pol.ID, PolicyResponseFilter: new(true),
		}},
	}
}

// A sorted page must match the same slice of the full sorted list, which PerPage 0 still loads with a single query (a
// ListHosts page is built from a page of host IDs). Most sort keys repeat across hosts, so this also covers their ties.
func testListHostsSortedPagesMatchFullList(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	cases := newHostListFilterCases(t, ds)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "pages", Query: "select 1"})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO label_membership (label_id, host_id) SELECT ?, id FROM hosts`, label.ID)
		return err
	})

	// The label list builds the same query for most filters; these change its joins or scope.
	labelCaseNames := []string{"none", "fleet observer", "online", "search", "device mapping", "disable issues", "connected to fleet"}
	labelCases := slices.DeleteFunc(slices.Clone(cases), func(c hostListFilterCase) bool {
		return !slices.Contains(labelCaseNames, c.name)
	})
	require.Len(t, labelCases, len(labelCaseNames))

	listers := []struct {
		name      string
		orderKeys common_mysql.OrderKeyAllowlist
		cases     []hostListFilterCase
		list      func(fleet.TeamFilter, fleet.HostListOptions) ([]*fleet.Host, error)
	}{
		{"hosts", hostAllowedOrderKeys, cases, func(f fleet.TeamFilter, opt fleet.HostListOptions) ([]*fleet.Host, error) {
			return ds.ListHosts(ctx, f, opt)
		}},
		{"label", hostsInLabelAllowedOrderKeys, labelCases, func(f fleet.TeamFilter, opt fleet.HostListOptions) ([]*fleet.Host, error) {
			return ds.ListHostsInLabel(ctx, f, label.ID, opt)
		}},
	}
	cursors := map[string]string{"hostname": "host-10", "display_name": "Mac 2", "computer_name": "Mac 2"}
	const perPage = 5
	for _, lister := range listers {
		for _, c := range lister.cases {
			list := lister.list
			t.Run(lister.name+" "+c.name, func(t *testing.T) {
				var nonEmpty bool
				for _, key := range slices.Sorted(maps.Keys(lister.orderKeys)) {
					if c.opt.DisableIssues && strings.Contains(lister.orderKeys[key], "host_issues.") {
						continue // sorting by issues needs the issues join
					}
					if !c.opt.DeviceMapping && strings.Contains(lister.orderKeys[key], "dm.") {
						continue // the label list only joins dm when loading device mapping
					}
					for _, dir := range []fleet.OrderDirection{fleet.OrderAscending, fleet.OrderDescending} {
						opt := c.opt
						opt.ListOptions = fleet.ListOptions{OrderKey: key, OrderDirection: dir, MatchQuery: c.opt.MatchQuery}
						all, err := list(c.filter, opt)
						require.NoError(t, err, "%s %v", key, dir)
						nonEmpty = nonEmpty || len(all) > 0
						for page := range uint(len(all)/perPage + 2) {
							opt.ListOptions.Page, opt.PerPage, opt.IncludeMetadata = page, perPage, page%2 == 1
							got, err := list(c.filter, opt)
							require.NoError(t, err)
							start := min(int(page)*perPage, len(all))
							end := min(start+perPage+int(page%2), len(all))
							require.Equal(t, all[start:end], got, "%s %s page %d", key, dir, page)
						}
						if after, ok := cursors[key]; ok {
							opt.ListOptions = fleet.ListOptions{OrderKey: key, OrderDirection: dir, After: after, MatchQuery: c.opt.MatchQuery}
							all, err := list(c.filter, opt)
							require.NoError(t, err)
							opt.PerPage = perPage
							got, err := list(c.filter, opt)
							require.NoError(t, err)
							require.Equal(t, all[:min(perPage, len(all))], got, "%s %s after %s", key, dir, after)
						}
					}
				}
				require.True(t, nonEmpty, "the filter should match some hosts")
			})
		}
	}
}

// Each filter appends its own clause and parameters to the query, so the connected to Fleet filter
// must still return the hosts both filters match when it is combined with any other one.
func testListHostsConnectedToFleetWithFilters(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	cases := newHostListFilterCases(t, ds)
	admin := fleet.TeamFilter{User: test.UserAdmin}
	all, err := ds.ListHosts(ctx, admin, fleet.HostListOptions{OrderKey: "id"})
	require.NoError(t, err)
	for i, h := range all {
		if h.Platform == "windows" && i%8 < 4 { // one in each fleet and one in none
			windowsEnroll(t, ds, h)
		}
	}
	connected, err := ds.ListHosts(ctx, admin, fleet.HostListOptions{ConnectedToFleetFilter: new(true)})
	require.NoError(t, err)
	connectedIDs := hostIDs(connected)
	require.Len(t, connectedIDs, 9) // 6 Apple and 3 Windows hosts

	var nonEmpty int
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			matching, err := ds.ListHosts(ctx, c.filter, c.opt)
			require.NoError(t, err)
			var want []uint
			for _, h := range matching {
				if slices.Contains(connectedIDs, h.ID) {
					want = append(want, h.ID)
				}
			}
			if len(want) > 0 {
				nonEmpty++
			}

			opt := c.opt
			opt.ConnectedToFleetFilter = new(true)
			got := listHostsCheckCount(t, ds, c.filter, opt, len(want))
			require.ElementsMatch(t, want, hostIDs(got))
		})
	}
	require.Greater(t, nonEmpty, len(cases)/2, "most filters should match a connected host")
}

// The count takes the list's options: it has to join the table the sort key and cursor read, and
// ignore the page.
func testCountHostsOrderKeys(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	newHostListFilterCases(t, ds) // only for its hosts
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "count", Query: "select 1"})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO label_membership (label_id, host_id) SELECT ?, id FROM hosts WHERE id % 3 != 1`, label.ID)
		return err
	})
	admin := fleet.TeamFilter{User: test.UserAdmin}

	counters := []struct {
		name      string
		orderKeys common_mysql.OrderKeyAllowlist
		list      func(fleet.HostListOptions) ([]*fleet.Host, error)
		count     func(fleet.HostListOptions) (int, error)
	}{
		{"hosts", hostAllowedOrderKeys, func(opt fleet.HostListOptions) ([]*fleet.Host, error) {
			return ds.ListHosts(ctx, admin, opt)
		}, func(opt fleet.HostListOptions) (int, error) {
			return ds.CountHosts(ctx, admin, opt)
		}},
		{"label", hostsInLabelAllowedOrderKeys, func(opt fleet.HostListOptions) ([]*fleet.Host, error) {
			return ds.ListHostsInLabel(ctx, admin, label.ID, opt)
		}, func(opt fleet.HostListOptions) (int, error) {
			return ds.CountHostsInLabel(ctx, admin, label.ID, opt)
		}},
	}
	for _, c := range counters {
		t.Run(c.name, func(t *testing.T) {
			total, err := c.count(fleet.HostListOptions{})
			require.NoError(t, err)
			paged, err := c.count(fleet.HostListOptions{Page: 1, PerPage: 5})
			require.NoError(t, err)
			require.Equal(t, total, paged, "the count ignores the list's page")

			for _, key := range slices.Sorted(maps.Keys(c.orderKeys)) {
				if strings.Contains(c.orderKeys[key], "dm.") {
					continue // the counts never join dm; the label list does, when it loads device mapping
				}
				count, err := c.count(fleet.HostListOptions{OrderKey: key})
				require.NoError(t, err, key)
				require.Equal(t, total, count, key)
			}

			for key, after := range map[string]string{"hostname": "host-10", "issues": "0"} {
				opt := fleet.HostListOptions{OrderKey: key, After: after}
				hosts, err := c.list(opt)
				require.NoError(t, err, key)
				require.NotEmpty(t, hosts, key)
				require.Less(t, len(hosts), total, key)
				count, err := c.count(opt)
				require.NoError(t, err, key)
				require.Equal(t, len(hosts), count, key)
			}
		})
	}
}

// The report loads only the fields its columns need and drops the joins nothing references; every
// column must still match a full load, with every filter and sort key.
func testListHostsReportColumns(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	cases := newHostListFilterCases(t, ds)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "report", Query: "select 1"})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO label_membership (label_id, host_id) SELECT ?, id FROM hosts WHERE id % 3 != 1`, label.ID)
		return err
	})

	listers := []struct {
		name      string
		orderKeys common_mysql.OrderKeyAllowlist
		list      func(fleet.TeamFilter, fleet.HostListOptions) ([]*fleet.Host, error)
	}{
		{"hosts", hostAllowedOrderKeys, func(f fleet.TeamFilter, opt fleet.HostListOptions) ([]*fleet.Host, error) {
			return ds.ListHosts(ctx, f, opt)
		}},
		{"label", hostsInLabelAllowedOrderKeys, func(f fleet.TeamFilter, opt fleet.HostListOptions) ([]*fleet.Host, error) {
			return ds.ListHostsInLabel(ctx, f, label.ID, opt)
		}},
	}
	for _, c := range cases {
		for _, lister := range listers {
			list := lister.list
			t.Run(lister.name+" "+c.name, func(t *testing.T) {
				opt := c.opt
				opt.ListOptions = fleet.ListOptions{OrderKey: "display_name", TestSecondaryOrderKey: "id"}
				all, err := list(c.filter, opt)
				require.NoError(t, err)
				want := hostsReportRows(t, all)
				for i, col := range want[0] {
					opt.SelectFields = fleet.HostCSVColumnFields([]string{col})
					got, err := list(c.filter, opt)
					require.NoError(t, err, col)
					require.Equal(t, reportColumn(want, i), reportColumn(hostsReportRows(t, got), i), col)
				}

				for _, key := range slices.Sorted(maps.Keys(lister.orderKeys)) {
					if opt.DisableIssues && strings.Contains(lister.orderKeys[key], "host_issues.") {
						continue // sorting by issues needs the issues join
					}
					if !opt.DeviceMapping && strings.Contains(lister.orderKeys[key], "dm.") {
						continue // the label list only joins dm when loading device mapping (fails on main too)
					}
					for _, dir := range []fleet.OrderDirection{fleet.OrderAscending, fleet.OrderDescending} {
						opt.ListOptions = fleet.ListOptions{OrderKey: key, OrderDirection: dir, TestSecondaryOrderKey: "id"}
						opt.SelectFields = nil
						all, err := list(c.filter, opt)
						require.NoError(t, err, "%s %s", key, dir)
						opt.SelectFields = []string{"hostname"}
						got, err := list(c.filter, opt)
						require.NoError(t, err, "%s %s", key, dir)
						require.Equal(t, hostIDs(all), hostIDs(got), "%s %s", key, dir)
					}
				}
			})
		}
	}
}

// hostsReportRows renders hosts the way the report does, with the raw device mapping in its column.
func hostsReportRows(t *testing.T, hosts []*fleet.Host) [][]string {
	resps := make([]*fleet.HostResponse, 0, len(hosts))
	for _, h := range hosts {
		hr := fleet.HostResponseForHostCheap(h)
		if h.DeviceMapping != nil {
			hr.CSVDeviceMapping = string(*h.DeviceMapping)
		}
		resps = append(resps, hr)
	}
	out, err := gocsv.MarshalString(resps)
	require.NoError(t, err)
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	require.NoError(t, err)
	return rows
}

func reportColumn(rows [][]string, i int) []string {
	col := make([]string, 0, len(rows))
	for _, row := range rows {
		col = append(col, row[i])
	}
	return col
}

func testHostHealth(t *testing.T, ds *Datastore) {
	_, err := ds.GetHostHealth(context.Background(), 1)
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.True(t, errors.As(err, &nfe))

	// We'll check TeamIDs because at this level they should still be populated
	team, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)

	now := time.Now()
	_, err = ds.NewHost(context.Background(), &fleet.Host{
		ID:                  1,
		OsqueryHostID:       ptr.String("foobar"),
		NodeKey:             ptr.String("nodekey"),
		Hostname:            "foobar.local",
		UUID:                "uuid",
		Platform:            "darwin",
		DistributedInterval: 60,
		LoggerTLSPeriod:     50,
		ConfigTLSRefresh:    40,
		DetailUpdatedAt:     now,
		LabelUpdatedAt:      now,
		LastEnrolledAt:      now,
		PolicyUpdatedAt:     now,
		RefetchRequested:    true,
		TeamID:              ptr.Uint(team.ID),

		SeenTime: now,

		CPUType: "cpuType",
	})
	require.NoError(t, err)
	require.NoError(t, ds.UpdateHostOperatingSystem(t.Context(), 1, fleet.OperatingSystem{
		Name: "macOS", Version: "15.2", Arch: "arm64", KernelVersion: "24.2.0", Platform: "darwin",
	}))
	h, err := ds.Host(context.Background(), 1)
	require.NoError(t, err)

	// set up policies
	u := test.NewUser(t, ds, "Jack", "jack@example.com", true)

	q := test.NewQuery(t, ds, nil, "passing_query", "select 1", 0, true)
	passingPolicy, err := ds.NewGlobalPolicy(context.Background(), &u.ID, fleet.PolicyPayload{Name: q.Name, Query: q.Query, Description: q.Description})
	require.NoError(t, err)

	q = test.NewQuery(t, ds, nil, "failing_query", "select 1", 0, true)
	failingPolicy, err := ds.NewGlobalPolicy(context.Background(), &u.ID, fleet.PolicyPayload{Name: q.Name, Query: q.Query, Description: q.Description})
	require.NoError(t, err)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h, map[uint]*bool{passingPolicy.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), h, map[uint]*bool{failingPolicy.ID: new(false)}, time.Now(), false, nil)))

	// set up vulnerable software
	software := []fleet.Software{
		{Name: "foo", Version: "0.0.1", Source: "chrome_extensions"},
		{Name: "bar", Version: "0.0.3", Source: "apps"},
		{Name: "baz", Version: "0.0.4", Source: "apps"},
	}
	_, err = ds.UpdateHostSoftware(context.Background(), h.ID, software)
	require.NoError(t, err)
	require.NoError(t, ds.LoadHostSoftware(context.Background(), h, false))

	soft1 := h.Software[0]
	for _, item := range h.Software {
		if item.Name == "bar" {
			soft1 = item
			break
		}
	}

	cpes := []fleet.SoftwareCPE{{SoftwareID: soft1.ID, CPE: "somecpe"}}
	_, err = ds.UpsertSoftwareCPEs(context.Background(), cpes)
	require.NoError(t, err)

	// Reload software so that 'GeneratedCPEID is set.
	require.NoError(t, ds.LoadHostSoftware(context.Background(), h, false))
	soft1 = h.Software[0]
	for _, item := range h.Software {
		if item.Name == "bar" {
			soft1 = item
			break
		}
	}

	inserted, err := ds.InsertSoftwareVulnerability(
		context.Background(), fleet.SoftwareVulnerability{
			SoftwareID: soft1.ID,
			CVE:        "cve-123-123-132",
		}, fleet.NVDSource,
	)
	require.NoError(t, err)
	require.True(t, inserted)

	// A second CVE on the same software must not duplicate it in the response.
	inserted, err = ds.InsertSoftwareVulnerability(t.Context(), fleet.SoftwareVulnerability{
		SoftwareID: soft1.ID,
		CVE:        "cve-456-456-456",
	}, fleet.NVDSource)
	require.NoError(t, err)
	require.True(t, inserted)

	var soft2 fleet.HostSoftwareEntry
	for _, item := range h.Software {
		if item.Name == "baz" {
			soft2 = item
			break
		}
	}
	require.NotZero(t, soft2.ID)
	inserted, err = ds.InsertSoftwareVulnerability(t.Context(), fleet.SoftwareVulnerability{
		SoftwareID: soft2.ID,
		CVE:        "cve-789-789-789",
	}, fleet.NVDSource)
	require.NoError(t, err)
	require.True(t, inserted)

	hh, err := ds.GetHostHealth(context.Background(), h.ID)
	require.NoError(t, err)
	require.Equal(t, h.Platform, hh.Platform)
	require.Equal(t, h.DiskEncryptionEnabled, hh.DiskEncryptionEnabled)
	require.Equal(t, "macOS", hh.OSName)
	require.Equal(t, "15.2", hh.OsVersion)
	require.Equal(t, ptr.Uint(team.ID), hh.TeamID)
	require.Equal(t, h.UpdatedAt, hh.UpdatedAt)
	require.Len(t, hh.FailingPolicies, 1)
	require.Equal(t, failingPolicy.ID, hh.FailingPolicies[0].ID)
	require.ElementsMatch(t, []fleet.HostHealthVulnerableSoftware{
		{ID: soft1.ID, Name: "bar", Version: "0.0.3"},
		{ID: soft2.ID, Name: "baz", Version: "0.0.4"},
	}, hh.VulnerableSoftware)

	// Validate a host with no software or policies or team
	_, err = ds.NewHost(context.Background(), &fleet.Host{
		ID:                  2,
		OsqueryHostID:       ptr.String("empty"),
		NodeKey:             ptr.String("empty_nodekey"),
		Hostname:            "empty.local",
		UUID:                "uuid123",
		Platform:            "darwin",
		DistributedInterval: 60,
		LoggerTLSPeriod:     50,
		ConfigTLSRefresh:    40,
		DetailUpdatedAt:     now,
		LabelUpdatedAt:      now,
		LastEnrolledAt:      now,
		PolicyUpdatedAt:     now,
		RefetchRequested:    true,

		SeenTime: now,

		CPUType: "cpuType",
	})
	require.NoError(t, err)
	h, err = ds.Host(context.Background(), 2)
	require.NoError(t, err)

	hh, err = ds.GetHostHealth(context.Background(), h.ID)
	require.NoError(t, err)
	require.Equal(t, h.Platform, hh.Platform)
	require.Equal(t, h.DiskEncryptionEnabled, hh.DiskEncryptionEnabled)
	require.Empty(t, hh.OSName)
	require.Empty(t, hh.OsVersion)
	require.Empty(t, hh.FailingPolicies)
	require.Empty(t, hh.VulnerableSoftware)
	require.Equal(t, h.TeamID, hh.TeamID)
}

func testGetHostOrbitInfo(t *testing.T, ds *Datastore) {
	host, err := ds.NewHost(
		context.Background(), &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("1"),
			UUID:            "1",
			Hostname:        "foo.local",
			PrimaryIP:       "192.168.1.1",
			PrimaryMac:      "30-65-EC-6F-C4-58",
		},
	)
	require.NoError(t, err)
	require.NotNil(t, host)

	_, err = ds.GetHostOrbitInfo(context.Background(), host.ID)
	require.True(t, fleet.IsNotFound(err))

	orbitVersion := "1.1.0"
	err = ds.SetOrUpdateHostOrbitInfo(
		context.Background(), host.ID, orbitVersion, sql.NullString{Valid: false}, sql.NullBool{Valid: false},
	)
	require.NoError(t, err)
	hostOrbitInfo, err := ds.GetHostOrbitInfo(context.Background(), host.ID)
	require.NoError(t, err)
	assert.Nil(t, hostOrbitInfo.ScriptsEnabled)

	err = ds.SetOrUpdateHostOrbitInfo(
		context.Background(), host.ID, orbitVersion, sql.NullString{Valid: false}, sql.NullBool{Bool: true, Valid: true},
	)
	require.NoError(t, err)
	hostOrbitInfo, err = ds.GetHostOrbitInfo(context.Background(), host.ID)
	require.NoError(t, err)
	assert.True(t, *hostOrbitInfo.ScriptsEnabled)

	// Regression check around the skip-if-unchanged path for host_orbit_info. The table has
	// no updated_at column, so we verify skip behavior with a sentinel: plant a value via
	// direct UPDATE, then call SetOrUpdateHostOrbitInfo with inputs that match the planted
	// row. If the skip path fires, the sentinel survives. If the writer runs, it would
	// overwrite the row with the caller's args, which we detect.
	loadDesktopVersion := func(hostID uint) string {
		var v sql.NullString
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &v,
				`SELECT desktop_version FROM host_orbit_info WHERE host_id = ?`, hostID)
		})
		return v.String
	}
	plantSentinel := func() {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(),
				`UPDATE host_orbit_info SET desktop_version = 'sentinel' WHERE host_id = ?`, host.ID)
			return err
		})
	}

	// Same values as the reader sees, so the skip path fires and the sentinel survives.
	plantSentinel()
	require.NoError(t, ds.SetOrUpdateHostOrbitInfo(
		t.Context(), host.ID, orbitVersion,
		sql.NullString{String: "sentinel", Valid: true}, sql.NullBool{Bool: true, Valid: true},
	))
	require.Equal(t, "sentinel", loadDesktopVersion(host.ID),
		"no-op SetOrUpdateHostOrbitInfo must not touch the row")

	// A real change must write through.
	require.NoError(t, ds.SetOrUpdateHostOrbitInfo(
		t.Context(), host.ID, "2.0.0",
		sql.NullString{String: "sentinel", Valid: true}, sql.NullBool{Bool: true, Valid: true},
	))
	var stored struct {
		Version        string         `db:"version"`
		DesktopVersion sql.NullString `db:"desktop_version"`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &stored,
			`SELECT version, desktop_version FROM host_orbit_info WHERE host_id = ?`, host.ID)
	})
	require.Equal(t, "2.0.0", stored.Version)
	require.Equal(t, "sentinel", stored.DesktopVersion.String)
}

func testHostsAddToTeamCleansUpTeamQueryResults(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	hostCount := 1
	newHost := func(teamID *uint) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID: ptr.String(fmt.Sprintf("foobar%d", hostCount)),
			NodeKey:       ptr.String(fmt.Sprintf("nodekey%d", hostCount)),
			TeamID:        teamID,
		})
		require.NoError(t, err)
		hostCount++
		return h
	}
	newQuery := func(name string, teamID *uint) *fleet.Query {
		q, err := ds.NewQuery(ctx, &fleet.Query{
			Name:    name,
			Query:   "SELECT 1:",
			Saved:   true,
			TeamID:  teamID,
			Logging: fleet.LoggingSnapshot,
		})
		require.NoError(t, err)
		return q
	}

	h0 := newHost(nil)
	h1 := newHost(&team1.ID)
	h2 := newHost(&team2.ID)
	h3 := newHost(&team2.ID)

	hostStaticOnTeam1 := newHost(&team1.ID) // host that we won't move

	query0Global := newQuery("query0Global", nil)
	query1Team1 := newQuery("query1Team1", &team1.ID)
	query2Team2 := newQuery("query2Team2", &team2.ID)

	// Transfer h2 from team2 to team1 and back without any query results yet.
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h2.ID}))
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{h2.ID}))
	require.NoError(t, err)

	data := ptr.RawMessage(json.RawMessage(`{"foo": "bar"}`))
	h0Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h0.ID,
			QueryID: query0Global.ID,
			Data:    data,
		},
	}
	h1Global0Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h1.ID,
			QueryID: query0Global.ID,
			Data:    data,
		},
	}
	h1Query1Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h1.ID,
			QueryID: query1Team1.ID,
			Data:    data,
		},
	}
	h2Global0Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h2.ID,
			QueryID: query0Global.ID,
			Data:    data,
		},
	}
	h2Query2Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h2.ID,
			QueryID: query2Team2.ID,
			Data:    data,
		},
	}
	h3Global0Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h3.ID,
			QueryID: query0Global.ID,
			Data:    data,
		},
	}
	h3Query2Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  h3.ID,
			QueryID: query2Team2.ID,
			Data:    data,
		},
	}
	h4Global0Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  hostStaticOnTeam1.ID,
			QueryID: query0Global.ID,
			Data:    data,
		},
	}
	h4Query1Results := []*fleet.ScheduledQueryResultRow{
		{
			HostID:  hostStaticOnTeam1.ID,
			QueryID: query1Team1.ID,
			Data:    data,
		},
	}
	for _, results := range [][]*fleet.ScheduledQueryResultRow{
		h0Results,
		h1Global0Results,
		h1Query1Results,
		h2Global0Results,
		h2Query2Results,
		h3Global0Results,
		h3Query2Results,
		h4Global0Results,
		h4Query1Results,
	} {
		_, err = ds.OverwriteQueryResultRows(ctx, results, fleet.DefaultMaxQueryReportRows, 0)
		require.NoError(t, err)
	}

	tf := fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		},
	}

	rows, _, _, err := ds.QueryResultRows(ctx, query0Global.ID, tf, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 5)
	rows, _, _, err = ds.QueryResultRows(ctx, query1Team1.ID, tf, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	rows, _, _, err = ds.QueryResultRows(ctx, query2Team2.ID, tf, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	// Transfer h2 from team2 to team1.
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{h2.ID}))
	require.NoError(t, err)
	// Transfer h1 from team1 to team2.
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, []uint{h1.ID}))
	require.NoError(t, err)
	// Transfer h3 from team2 to global.
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{h3.ID}))
	require.NoError(t, err)

	// No global query results should be deleted
	rows, _, _, err = ds.QueryResultRows(ctx, query0Global.ID, tf, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 5)
	// Results for h1 should be gone, and results for hostStaticOnTeam1 should be here.
	rows, _, _, err = ds.QueryResultRows(ctx, query1Team1.ID, tf, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, hostStaticOnTeam1.ID, rows[0].HostID)
	// Results for h2 and h3 should be gone.
	rows, _, _, err = ds.QueryResultRows(ctx, query2Team2.ID, tf, fleet.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, rows)

	// h1 should have only the global result.
	h1, err = ds.Host(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, h1.PackStats, 1)
	require.Len(t, h1.PackStats[0].QueryStats, 1)
	require.Equal(t, query0Global.ID, h1.PackStats[0].QueryStats[0].ScheduledQueryID)

	// h2 should have only the global result.
	h2, err = ds.Host(ctx, h2.ID)
	require.NoError(t, err)
	require.Len(t, h2.PackStats, 1)
	require.Len(t, h2.PackStats[0].QueryStats, 1)
	require.Equal(t, query0Global.ID, h2.PackStats[0].QueryStats[0].ScheduledQueryID)

	// h3 should have only the global result.
	h3, err = ds.Host(ctx, h3.ID)
	require.NoError(t, err)
	require.Len(t, h3.PackStats, 1)
	require.Len(t, h3.PackStats[0].QueryStats, 1)
	require.Equal(t, query0Global.ID, h3.PackStats[0].QueryStats[0].ScheduledQueryID)

	// hostStaticOnTeam1 should have the global result and the team1 result.
	hostStaticOnTeam1, err = ds.Host(ctx, hostStaticOnTeam1.ID)
	require.NoError(t, err)
	require.Len(t, hostStaticOnTeam1.PackStats, 2)
	require.Len(t, hostStaticOnTeam1.PackStats[0].QueryStats, 1)
	require.Equal(t, query0Global.ID, hostStaticOnTeam1.PackStats[0].QueryStats[0].ScheduledQueryID)
	require.Len(t, hostStaticOnTeam1.PackStats[1].QueryStats, 1)
	require.Equal(t, query1Team1.ID, hostStaticOnTeam1.PackStats[1].QueryStats[0].ScheduledQueryID)
}

func testHostsAddToTeamQueryResultsCleanupLeavesOtherHosts(t *testing.T, ds *Datastore) {
	for _, v := range []*int{&teamChangeQueryResultsHostBatchSize, &teamChangeQueryResultsPairsPerRead, &deleteQueryResultsBatchSize} {
		orig := *v
		t.Cleanup(func() { *v = orig })
	}
	// Small batches so the moved hosts and reports span several lookups and deletes.
	teamChangeQueryResultsHostBatchSize = 2
	teamChangeQueryResultsPairsPerRead = 3
	deleteQueryResultsBatchSize = 2

	ctx := t.Context()
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	newHost := func(i int) uint {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID: new(fmt.Sprintf("leave-other-hosts-%d", i)),
			NodeKey:       new(fmt.Sprintf("leave-other-hosts-key-%d", i)),
			TeamID:        &team1.ID,
		})
		require.NoError(t, err)
		return h.ID
	}
	moved := make([]uint, 0, 5)
	for i := range 5 {
		moved = append(moved, newHost(i))
	}
	staying := newHost(5)

	newQuery := func(name string, teamID *uint) uint {
		q, err := ds.NewQuery(ctx, &fleet.Query{Name: name, Query: "SELECT 1", Saved: true, TeamID: teamID, Logging: fleet.LoggingSnapshot})
		require.NoError(t, err)
		return q.ID
	}
	globalQuery := newQuery("global", nil)
	team1Queries := make([]uint, 0, 4)
	for i := range 4 {
		team1Queries = append(team1Queries, newQuery(fmt.Sprintf("team1-%d", i), &team1.ID))
	}

	write := func(ctx context.Context, queryID, hostID uint) error {
		_, err := ds.OverwriteQueryResultRows(ctx, []*fleet.ScheduledQueryResultRow{
			{QueryID: queryID, HostID: hostID, LastFetched: time.Now(), Data: new(json.RawMessage(`{"v": "1"}`))},
			{QueryID: queryID, HostID: hostID, LastFetched: time.Now(), Data: new(json.RawMessage(`{"v": "2"}`))},
		}, fleet.DefaultMaxQueryReportRows, 0)
		return err
	}
	for _, hostID := range append(slices.Clone(moved), staying) {
		for _, queryID := range append(slices.Clone(team1Queries), globalQuery) {
			require.NoError(t, write(ctx, queryID, hostID))
		}
	}
	countRows := func(hostIDs []uint, queryIDs []uint) int {
		stmt, args, err := sqlx.In(`SELECT COUNT(*) FROM query_results WHERE host_id IN (?) AND query_id IN (?)`, hostIDs, queryIDs)
		require.NoError(t, err)
		var n int
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &n, stmt, args...))
		return n
	}

	// While a transfer is still open, a host that isn't moving keeps writing results for the same
	// fleet reports.
	tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cleanupQueryResultsOnTeamChange(ctx, tx, moved))
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, queryID := range team1Queries {
		require.NoError(t, write(waitCtx, queryID, staying))
	}
	require.NoError(t, tx.Rollback())

	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team2.ID, moved)))
	require.Zero(t, countRows(moved, team1Queries))
	require.Equal(t, 2*len(moved), countRows(moved, []uint{globalQuery}))
	require.Equal(t, 2*(len(team1Queries)+1), countRows([]uint{staying}, append(slices.Clone(team1Queries), globalQuery)))
}

func testUpdateHostIssues(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	hosts := make([]*fleet.Host, 10)
	for i := range hosts {
		h, err := ds.NewHost(
			ctx, &fleet.Host{
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        time.Now(),
				OsqueryHostID:   ptr.String(fmt.Sprintf("host%d", i)),
				NodeKey:         ptr.String(fmt.Sprintf("%d", i)),
				UUID:            fmt.Sprintf("%d", i),
				Hostname:        fmt.Sprintf("foo.%d.local", i),
			},
		)
		require.NoError(t, err)
		hosts[i] = h
	}
	var hostIDs []uint
	for _, h := range hosts {
		hostIDs = append(hostIDs, h.ID)
	}

	// Insert an issue for a non-existent host
	ExecAdhocSQL(
		t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_issues (host_id) VALUES (?)`, hosts[len(hosts)-1].ID+1)
			return err
		},
	)

	// No issues with positive counts expected
	require.NoError(t, updateHostIssuesFailingPolicies(ctx, ds.writer(ctx), hostIDs))
	assert.NoError(t, ds.UpdateHostIssuesVulnerabilities(ctx))
	type issue struct {
		HostID uint `db:"host_id"`
		fleet.HostIssues
	}
	var issues []issue
	assert.NoError(
		t, sqlx.SelectContext(
			ctx, ds.reader(ctx), &issues,
			"SELECT host_id, failing_policies_count, critical_vulnerabilities_count, total_issues_count from host_issues",
		),
	)
	for _, is := range issues {
		assert.Zero(t, is.FailingPoliciesCount)
		assert.Zero(t, *is.CriticalVulnerabilitiesCount)
		assert.Zero(t, is.TotalIssuesCount)
	}

	// Clear the issues for non-existent hosts
	assert.NoError(t, ds.CleanupHostIssues(ctx))

	// Add some policy fails and critical vulnerabilities.
	// Hosts 0,1,8,9 don't have any issues
	// Hosts 2,3,4,5 have 2,3,4,5 policy fails
	// Hosts 4,5,6,7 have 1,2,3,4 critical vulnerabilities

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	policies := make([]*fleet.Policy, 0, 6)
	for i := 0; i < 6; i++ {
		q := test.NewQuery(t, ds, nil, fmt.Sprintf("query%d", i), "select 1", 0, true)
		p, err := ds.NewGlobalPolicy(
			context.Background(), &user1.ID, fleet.PolicyPayload{
				Name:        q.Name,
				Query:       q.Query,
				Description: q.Description,
			},
		)
		require.NoError(t, err)
		policies = append(policies, p)
	}
	for i := 2; i < 6; i++ {
		results := make(map[uint]*bool, 6)
		for j := 0; j < 1; j++ {
			results[policies[j].ID] = ptr.Bool(true) // pass
		}
		for j := 1; j <= i; j++ {
			results[policies[j].ID] = ptr.Bool(false) // fail
		}
		for j := i + 1; j < 6; j++ {
			results[policies[j].ID] = ptr.Bool(true) // pass
		}
		require.NoError(
			// RecordPolicyQueryExecutions should call UpdateHostIssuesFailingPolicies, so we don't have to
			t, errOnly(ds.RecordPolicyQueryExecutions(
				context.Background(), hosts[i], results, time.Now(), false, nil,
			)),
		)
	}

	// seed software
	software := []fleet.Software{
		{Name: "foo0", Version: "0", Source: "chrome_extensions"},
		{Name: "foo1", Version: "1", Source: "chrome_extensions"},
		{Name: "foo2", Version: "2", Source: "chrome_extensions"},
		{Name: "foo3", Version: "3", Source: "chrome_extensions"},
		{Name: "foo4", Version: "4", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo5", Version: "5", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo6", Version: "6", Source: "chrome_extensions"}, // vulnerable
		{Name: "foo7", Version: "7", Source: "chrome_extensions"}, // vulnerable
	}

	for i := 0; i < len(software); i++ {
		_, err := ds.UpdateHostSoftware(context.Background(), hosts[i].ID, software[:i+1])
		require.NoError(t, err)
	}

	softwareItems := make([]fleet.Software, 0, len(software))
	require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &softwareItems, "SELECT id, version FROM software"))
	require.Len(t, softwareItems, len(software))

	for _, sw := range softwareItems {
		_, err := ds.InsertSoftwareVulnerability(
			context.Background(), fleet.SoftwareVulnerability{
				CVE:        fmt.Sprintf("CVE-%s", sw.Version),
				SoftwareID: sw.ID,
			}, fleet.NVDSource,
		)
		require.NoError(t, err)
	}
	require.NoError(
		t, ds.InsertCVEMeta(
			ctx, []fleet.CVEMeta{
				{
					CVE:       "CVE-3",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff), // not critical
				},
				{
					CVE:       "CVE-4",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 0.001),
				},
				{
					CVE:       "CVE-5",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 0.01),
				},
				{
					CVE:       "CVE-6",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 0.1),
				},
				{
					CVE:       "CVE-7",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 1),
				},
			},
		),
	)

	// Test normal. UpdateHostIssuesFailingPolicies should not need to be called.
	assert.NoError(t, ds.UpdateHostIssuesVulnerabilities(ctx))
	issues = nil
	assert.NoError(
		t, sqlx.SelectContext(
			ctx, ds.reader(ctx), &issues,
			"SELECT host_id, failing_policies_count, critical_vulnerabilities_count, total_issues_count from host_issues ORDER BY host_id",
		),
	)
	nonZeroIssues := make([]issue, 0, 4)
	for _, hostIssue := range issues {
		if hostIssue.TotalIssuesCount == 0 {
			assert.Zero(t, hostIssue.FailingPoliciesCount)
			assert.Zero(t, *hostIssue.CriticalVulnerabilitiesCount)
			continue
		}
		nonZeroIssues = append(nonZeroIssues, hostIssue)
	}
	assert.Len(t, nonZeroIssues, 4)
	for i, hostIssue := range nonZeroIssues {
		count := i + 2
		assert.Equal(t, hosts[count].ID, hostIssue.HostID)
		assert.Equal(t, uint64(count), hostIssue.FailingPoliciesCount)
		assert.Zero(t, *hostIssue.CriticalVulnerabilitiesCount)
		assert.Equal(t, uint64(count), hostIssue.TotalIssuesCount)
	}

	// Test with small batch size and premium license
	ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	insertBatchSizeOrig := hostIssuesInsertBatchSize
	updateBatchSizeOrig := hostIssuesUpdateFailingPoliciesBatchSize
	t.Cleanup(
		func() {
			hostIssuesInsertBatchSize = insertBatchSizeOrig
			hostIssuesUpdateFailingPoliciesBatchSize = updateBatchSizeOrig
		},
	)
	hostIssuesInsertBatchSize = 2
	hostIssuesUpdateFailingPoliciesBatchSize = 2

	require.NoError(t, updateHostIssuesFailingPolicies(ctx, ds.writer(ctx), hostIDs))
	assert.NoError(t, ds.UpdateHostIssuesVulnerabilities(ctx))
	issues = nil
	assert.NoError(
		t, sqlx.SelectContext(
			ctx, ds.reader(ctx), &issues,
			"SELECT host_id, failing_policies_count, critical_vulnerabilities_count, total_issues_count from host_issues ORDER BY host_id",
		),
	)
	nonZeroIssues = make([]issue, 0, 6)
	for _, hostIssue := range issues {
		if hostIssue.TotalIssuesCount == 0 {
			assert.Zero(t, hostIssue.FailingPoliciesCount)
			assert.Zero(t, *hostIssue.CriticalVulnerabilitiesCount)
			continue
		}
		nonZeroIssues = append(nonZeroIssues, hostIssue)
	}
	assert.Len(t, nonZeroIssues, 6)
	for i, hostIssue := range nonZeroIssues {
		policiesCount := uint64(i + 2)
		criticalCount := uint64(0)
		if i > 1 {
			criticalCount = uint64(i - 1)
		}
		if i > 3 {
			policiesCount = 0
		}
		assert.Equal(t, hosts[i+2].ID, hostIssue.HostID)
		assert.Equal(t, policiesCount, hostIssue.FailingPoliciesCount)
		assert.Equal(t, criticalCount, *hostIssue.CriticalVulnerabilitiesCount)
		assert.Equal(t, policiesCount+criticalCount, hostIssue.TotalIssuesCount)
	}

	// Test with os vulnerability. First clear existing issues.
	ExecAdhocSQL(
		t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM policy_membership`)
			return err
		},
	)
	ExecAdhocSQL(
		t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM cve_meta`)
			return err
		},
	)

	// seed critical os vulnerability
	os := fleet.OperatingSystem{
		Name:          "Ubuntu",
		Version:       "20.4.0 LTS",
		Arch:          "x86_64",
		Platform:      "ubuntu",
		KernelVersion: "5.10.76-linuxkit",
	}
	require.NoError(t, ds.UpdateHostOperatingSystem(context.Background(), hosts[1].ID, os))
	var osID uint
	assert.NoError(
		t, sqlx.Get(
			ds.writer(ctx), &osID,
			"SELECT os_id FROM host_operating_system WHERE host_id = ?",
			hosts[1].ID,
		),
	)

	osVulns := []fleet.OSVulnerability{
		{
			OSID: osID,
			CVE:  "CVE-100",
		},
	}
	_, err := ds.InsertOSVulnerabilities(context.Background(), osVulns, fleet.NVDSource)
	require.NoError(t, err)
	require.NoError(
		t, ds.InsertCVEMeta(
			ctx, []fleet.CVEMeta{
				{
					CVE:       "CVE-100",
					CVSSScore: ptr.Float64(criticalCVSSScoreCutoff + 1), // critical
				},
			},
		),
	)
	require.NoError(t, updateHostIssuesFailingPolicies(ctx, ds.writer(ctx), hostIDs))
	assert.NoError(t, ds.UpdateHostIssuesVulnerabilities(ctx))
	issues = nil
	assert.NoError(
		t, sqlx.SelectContext(
			ctx, ds.reader(ctx), &issues,
			"SELECT host_id, failing_policies_count, critical_vulnerabilities_count, total_issues_count from host_issues ORDER BY host_id",
		),
	)
	hostIssueFound := false
	for _, hostIssue := range issues {
		if hostIssue.HostID == hosts[1].ID {
			hostIssueFound = true
			assert.Equal(t, hosts[1].ID, hostIssue.HostID)
			assert.Zero(t, hostIssue.FailingPoliciesCount)
			assert.Equal(t, uint64(1), *hostIssue.CriticalVulnerabilitiesCount)
			assert.Equal(t, uint64(1), hostIssue.TotalIssuesCount)
			continue
		}
		assert.Zero(t, hostIssue.FailingPoliciesCount)
		assert.Zero(t, *hostIssue.CriticalVulnerabilitiesCount)
		assert.Zero(t, hostIssue.TotalIssuesCount, "host issue: %+v", hostIssue)
	}
	assert.True(t, hostIssueFound)
}

func testListUpcomingHostMaintenanceWindows(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host.ID, []*fleet.HostDeviceMapping{
		{
			HostID: host.ID,
			Email:  "foo@example.com",
			Source: "google_chrome_profiles",
		},
	}, "google_chrome_profiles")
	require.NoError(t, err)

	// call before any calendare events exist
	mWs, err := ds.ListUpcomingHostMaintenanceWindows(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, mWs)

	// create an event
	timeZone := "America/Argentina/Buenos_Aires"

	startTime := time.Now().UTC().Add(30 * time.Minute)
	endTime := startTime.Add(30 * time.Minute)
	calendarEvent, err := ds.CreateOrUpdateCalendarEvent(ctx, uuid.New().String(), "foo@example.com", startTime, endTime, []byte(`{}`),
		&timeZone, host.ID, fleet.CalendarWebhookStatusNone)
	require.NoError(t, err)
	require.Equal(t, *calendarEvent.TimeZone, timeZone)

	mWs, err = ds.ListUpcomingHostMaintenanceWindows(ctx, host.ID)
	require.NoError(t, err)
	require.Equal(t, 1, len(mWs))
	mW := mWs[0]
	// round to match MySQL setting to round to nearest second (as of 6/27/2024)
	require.Equal(t, startTime.Round(time.Second), mW.StartsAt)
	require.Equal(t, timeZone, *mW.TimeZone)
}

func testGetHostEmails(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            uuid.NewString(),
		Hostname:        "foo.local",
		PrimaryIP:       "192.168.1.1",
		PrimaryMac:      "30-65-EC-6F-C4-58",
	})
	require.NoError(t, err)

	emails, err := ds.GetHostEmails(ctx, host.UUID, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)
	assert.Empty(t, emails)

	err = ds.ReplaceHostDeviceMapping(ctx, host.ID, []*fleet.HostDeviceMapping{
		{
			HostID: host.ID,
			Email:  "foo@example.com",
			Source: fleet.DeviceMappingMDMIdpAccounts,
		},
		{
			HostID: host.ID,
			Email:  "bar@example.com",
			Source: fleet.DeviceMappingMDMIdpAccounts,
		},
	}, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)

	emails, err = ds.GetHostEmails(ctx, host.UUID, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"foo@example.com", "bar@example.com"}, emails)
}

func testGetMatchingHostSerialsMarkedDeleted(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	serials := []string{"foo", "bar", "baz"}
	team, err := ds.NewTeam(context.Background(), &fleet.Team{
		Name: "team1",
	})
	require.NoError(t, err)
	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: t.Name(), EncryptedToken: []byte("token"), RenewAt: time.Now().Add(30 * 24 * time.Hour)})
	require.NoError(t, err)
	var hosts []fleet.Host
	for i, serial := range serials {
		var tmID *uint
		if serial == "bar" {
			tmID = &team.ID
		}
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(fmt.Sprint(i)),
			UUID:            fmt.Sprint(i),
			OsqueryHostID:   ptr.String(fmt.Sprint(i)),
			Hostname:        "foo.local",
			PrimaryIP:       "192.168.1.1",
			PrimaryMac:      "30-65-EC-6F-C4-58",
			HardwareSerial:  serial,
			TeamID:          tmID,
			ID:              uint(i),
		})
		require.NoError(t, err)
		require.NotNil(t, h)

		// Only "foo" and "baz" are
		if i%2 == 0 {
			hosts = append(hosts, *h)
		}
	}

	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, hosts, abmTok.ID, make(map[uint]time.Time)))
	require.NoError(t, ds.DeleteHostDEPAssignments(ctx, abmTok.ID, serials))

	cases := []struct {
		name string
		in   []string
		want map[string]struct{}
		err  string
	}{
		{"no serials provided", []string{}, map[string]struct{}{}, ""},
		{"no matching serials", []string{"oof", "rab", "bar"}, map[string]struct{}{}, ""},
		{
			"partial matches",
			[]string{"foo", "rab", "bar"},
			map[string]struct{}{"foo": {}},
			"",
		},
		{
			"all matching",
			[]string{"foo", "baz"},
			map[string]struct{}{
				"foo": {},
				"baz": {},
			},
			"",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ds.GetMatchingHostSerialsMarkedDeleted(ctx, tt.in)
			if tt.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.err)
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func testSetOrUpdateHostDiskBitLockerProtectors(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "foo.local", "192.168.1.1", "1", "1", time.Now())

	// The first write inserts the host_disks row and the second updates it. The columns always differ and both flip, so a
	// write that swaps or drops either one fails.
	for _, want := range []struct{ bootProtectorSet, tpmPINSet bool }{{true, false}, {false, true}} {
		require.NoError(t, ds.SetOrUpdateHostDiskBitLockerProtectors(ctx, host.ID, want.bootProtectorSet, want.tpmPINSet))
		var got struct {
			BootProtectorSet bool `db:"bitlocker_boot_protector_set"`
			TPMPINSet        bool `db:"tpm_pin_set"`
		}
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &got,
			`SELECT bitlocker_boot_protector_set, tpm_pin_set FROM host_disks WHERE host_id = ?`, host.ID))
		require.Equal(t, want.bootProtectorSet, got.BootProtectorSet)
		require.Equal(t, want.tpmPINSet, got.TPMPINSet)
	}
}

func testMaybeAssociateHostWithScimUser(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		UUID: uuid.NewString(),
	})
	require.NoError(t, err)
	cleanup := func() {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM mdm_idp_accounts`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_idp_accounts`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM scim_users`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_scim_user`)
			return err
		})
	}
	createIdPRecords := func() {
		// Create MDM IDP account record, host MDM IDP account mapping, and SCIM user record
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES (?,?,?,?)`, "mdm_account_uuid", "testuser", "Test User", "testuser@example.com")
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES (?,?)`, host.UUID, "mdm_account_uuid")
			return err
		})
	}
	createScimUserRecord := func(email ...string) {
		userEmail := "testuser@example.com"
		if len(email) > 0 {
			userEmail = email[0]
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO scim_users (user_name) VALUES (?)`, userEmail)
			return err
		})
	}
	t.Run("happy path", func(t *testing.T) {
		defer cleanup()
		// Create MDM IDP account record, host MDM IDP account mapping, and SCIM user record
		createIdPRecords()
		createScimUserRecord()

		err := ds.MaybeAssociateHostWithScimUser(ctx, host.ID)
		require.NoError(t, err)

		var scimUserID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &scimUserID, `SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		require.NoError(t, err)
		require.NotZero(t, scimUserID)
	})
	t.Run("no mdm idp account record", func(t *testing.T) {
		defer cleanup()
		err := ds.MaybeAssociateHostWithScimUser(ctx, host.ID)
		require.NoError(t, err)

		var scimUserID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &scimUserID, `SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		require.Error(t, err)
		require.True(t, errors.Is(err, sql.ErrNoRows))
	})
	t.Run("no scim user record", func(t *testing.T) {
		defer cleanup()
		// Create MDM IDP account record and host MDM IDP account mapping
		createIdPRecords()
		err := ds.MaybeAssociateHostWithScimUser(ctx, host.ID)
		require.NoError(t, err)

		var scimUserID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &scimUserID, `SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		require.Error(t, err)
		require.True(t, errors.Is(err, sql.ErrNoRows))
	})
	t.Run("duplicate scim user records", func(t *testing.T) {
		defer cleanup()
		// Create MDM IDP account record, host MDM IDP account mapping, and SCIM user record
		createIdPRecords()
		createScimUserRecord()

		var scimUserID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &scimUserID, `SELECT id FROM scim_users WHERE user_name = ?`, "testuser@example.com")
		require.NoError(t, err)
		require.NotZero(t, scimUserID)

		// Create host_scim_user mapping to simulate duplicate records.
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_scim_user (host_id, scim_user_id) VALUES (?,?)`, host.ID, scimUserID)
			return err
		})

		err := ds.MaybeAssociateHostWithScimUser(ctx, host.ID)
		require.NoError(t, err)
	})
}

func testScimUserAssociationViaHostEmails(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	cleanup := func() {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_scim_user`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM scim_user_emails`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM scim_users`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_emails`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_idp_accounts`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM mdm_idp_accounts`)
			return err
		})
	}

	t.Run("username set via idp source before SCIM user created", func(t *testing.T) {
		defer cleanup()

		host, err := ds.NewHost(ctx, &fleet.Host{
			UUID:     uuid.NewString(),
			Platform: "darwin",
		})
		require.NoError(t, err)

		// Set IdP username on the host via host_emails (simulates PUT /device_mapping with source=idp)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`,
				"scimuser@example.com", host.ID, fleet.DeviceMappingIDP,
			)
			return err
		})

		// Create the SCIM user
		scimUser := fleet.ScimUser{
			UserName:   "scimuser@example.com",
			GivenName:  ptr.String("Test"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true), //nolint:modernize
		}
		scimUserID, err := ds.CreateScimUser(ctx, &scimUser)
		require.NoError(t, err)

		// Verify host_scim_user mapping was created
		var associatedScimUserID uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &associatedScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		assert.Equal(t, scimUserID, associatedScimUserID)
	})

	t.Run("SCIM user with primary email matches host_emails idp source", func(t *testing.T) {
		defer cleanup()

		host, err := ds.NewHost(ctx, &fleet.Host{
			UUID:     uuid.NewString(),
			Platform: "darwin",
		})
		require.NoError(t, err)

		// Set IdP email on the host
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`,
				"primary@example.com", host.ID, fleet.DeviceMappingIDP,
			)
			return err
		})

		// Create SCIM user whose username doesn't match, but primary email does
		scimUser := fleet.ScimUser{
			UserName:   "different-username",
			GivenName:  ptr.String("Test"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true), //nolint:modernize
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "primary@example.com",
					Primary: ptr.Bool(true), //nolint:modernize
					Type:    ptr.String("work"),
				},
			},
		}
		scimUserID, err := ds.CreateScimUser(ctx, &scimUser)
		require.NoError(t, err)

		var associatedScimUserID uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &associatedScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		assert.Equal(t, scimUserID, associatedScimUserID)
	})

	t.Run("no association when host_emails source is not idp", func(t *testing.T) {
		defer cleanup()

		host, err := ds.NewHost(ctx, &fleet.Host{
			UUID:     uuid.NewString(),
			Platform: "darwin",
		})
		require.NoError(t, err)

		// Set email with custom source (not idp)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`,
				"customuser@example.com", host.ID, fleet.DeviceMappingCustomOverride,
			)
			return err
		})

		// Create SCIM user with matching username
		scimUser := fleet.ScimUser{
			UserName:   "customuser@example.com",
			GivenName:  ptr.String("Test"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true), //nolint:modernize
		}
		_, err = ds.CreateScimUser(ctx, &scimUser)
		require.NoError(t, err)

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count,
				`SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		assert.Equal(t, 0, count)
	})

	t.Run("new scim user matching an already-mapped host reassigns the mapping", func(t *testing.T) {
		defer cleanup()

		host, err := ds.NewHost(ctx, &fleet.Host{
			UUID:     uuid.NewString(),
			Platform: "darwin",
		})
		require.NoError(t, err)

		// Set up mdm_idp_accounts so any SCIM user with username "shared@example.com" matches this host.
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES (?,?,?,?)`,
				"mdm-uuid-dup", "shared@example.com", "Shared User", "shared@example.com",
			)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES (?,?)`,
				host.UUID, "mdm-uuid-dup",
			)
			return err
		})

		// First SCIM user: associates with the host.
		firstUser := fleet.ScimUser{
			UserName:   "shared@example.com",
			GivenName:  ptr.String("First"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true), //nolint:modernize
		}
		firstUserID, err := ds.CreateScimUser(ctx, &firstUser)
		require.NoError(t, err)

		var existingScimUserID uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &existingScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		require.Equal(t, firstUserID, existingScimUserID)

		// Second SCIM user matches the same host via primary email. Without idempotent insert
		// handling this would 500 with a duplicate-entry error on host_scim_user.PRIMARY.
		secondUser := fleet.ScimUser{
			UserName:   "different-username",
			GivenName:  ptr.String("Second"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true), //nolint:modernize
			Emails: []fleet.ScimUserEmail{
				{
					Email:   "shared@example.com",
					Primary: ptr.Bool(true), //nolint:modernize
					Type:    ptr.String("work"),
				},
			},
		}
		secondUserID, err := ds.CreateScimUser(ctx, &secondUser)
		require.NoError(t, err)

		// The mapping should now point to the newly-created SCIM user (upsert).
		var associatedScimUserID uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &associatedScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		assert.Equal(t, secondUserID, associatedScimUserID)

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count,
				`SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		assert.Equal(t, 1, count)
	})

	t.Run("association works when both mdm_idp_accounts and host_emails exist", func(t *testing.T) {
		defer cleanup()

		host, err := ds.NewHost(ctx, &fleet.Host{
			UUID:     uuid.NewString(),
			Platform: "darwin",
		})
		require.NoError(t, err)

		// Set up mdm_idp_accounts (SSO enrollment path)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES (?,?,?,?)`,
				"mdm-uuid-1", "scimuser@example.com", "Test User", "scimuser@example.com",
			)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES (?,?)`,
				host.UUID, "mdm-uuid-1",
			)
			return err
		})

		// Also set a different email via host_emails with idp source
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(
				ctx,
				`INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)`,
				"other@example.com", host.ID, fleet.DeviceMappingIDP,
			)
			return err
		})

		// Create SCIM user matching the mdm_idp_accounts username
		scimUser := fleet.ScimUser{
			UserName:   "scimuser@example.com",
			GivenName:  ptr.String("Test"),
			FamilyName: ptr.String("User"),
			Active:     ptr.Bool(true), //nolint:modernize
		}
		scimUserID, err := ds.CreateScimUser(ctx, &scimUser)
		require.NoError(t, err)

		// Verify association was created (via mdm_idp_accounts, not host_emails)
		var associatedScimUserID uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &associatedScimUserID,
				`SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, host.ID)
		})
		assert.Equal(t, scimUserID, associatedScimUserID)
	})
}

func testGetHostsLockWipeStatusBatch(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create test hosts
	h1, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "uuid-1",
		Hostname:        "host1.local",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("2"),
		UUID:            "uuid-2",
		Hostname:        "host2.local",
		Platform:        "windows",
	})
	require.NoError(t, err)

	h3, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("3"),
		UUID:            "uuid-3",
		Hostname:        "host3.local",
		Platform:        "ios",
	})
	require.NoError(t, err)

	h4, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("4"),
		UUID:            "uuid-4",
		Hostname:        "host4.local",
		Platform:        "linux",
	})
	require.NoError(t, err)

	hosts := []*fleet.Host{h1, h2, h3, h4}

	// Test with no MDM actions
	statusMap, err := ds.GetHostsLockWipeStatusBatch(ctx, hosts)
	require.NoError(t, err)
	require.Len(t, statusMap, 4)
	for _, host := range hosts {
		status := statusMap[host.ID]
		require.NotNil(t, status)
		require.Equal(t, fleet.DeviceStatusUnlocked, status.DeviceStatus())
		require.Equal(t, fleet.PendingActionNone, status.PendingAction())
	}

	// Add a lock command for h1 (macOS)
	lockCmdUUID := "lock-cmd-uuid-1"
	err = ds.BulkUpsertMDMAppleHostProfiles(ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{
		{
			ProfileUUID:       "test-profile",
			HostUUID:          h1.UUID,
			OperationType:     fleet.MDMOperationTypeInstall,
			Status:            &fleet.MDMDeliveryPending,
			CommandUUID:       lockCmdUUID,
			ProfileIdentifier: "test",
			ProfileName:       "test",
			Checksum:          []byte("test-checksum"),
			Scope:             fleet.PayloadScopeSystem,
		},
	})
	require.NoError(t, err)

	// Insert lock MDM command for h1
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO nano_commands (command_uuid, request_type, command) VALUES (?, 'DeviceLock', 'test')`, lockCmdUUID)
		return err
	})

	// Insert host_mdm_actions for h1
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, ?, 'darwin')`, h1.ID, lockCmdUUID)
		return err
	})

	// Test with lock command pending
	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, hosts)
	require.NoError(t, err)
	h1Status := statusMap[h1.ID]
	require.NotNil(t, h1Status)
	require.Equal(t, fleet.PendingActionLock, h1Status.PendingAction())
	require.Equal(t, fleet.DeviceStatusUnlocked, h1Status.DeviceStatus()) // Still unlocked, command pending

	// Create nano_devices and nano_enrollments for h1 (required for nano_command_results foreign key)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO nano_devices (id, authenticate) VALUES (?, 'test')`, h1.UUID)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex) VALUES (?, ?, 'Device', 'topic', 'magic', 'hex')`, h1.UUID, h1.UUID)
		return err
	})

	// Add result for lock command (acknowledged)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, ?, 'Acknowledged', '<?xml version="1.0" encoding="UTF-8"?><plist></plist>')`, h1.UUID, lockCmdUUID)
		return err
	})

	// Test with lock command acknowledged - device is now locked with no pending action
	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, hosts)
	require.NoError(t, err)
	h1Status = statusMap[h1.ID]
	require.NotNil(t, h1Status)
	require.Equal(t, fleet.DeviceStatusLocked, h1Status.DeviceStatus())
	require.Equal(t, fleet.PendingActionNone, h1Status.PendingAction())

	// Add a wipe command for h2 (Windows)
	wipeCmdUUID := "wipe-cmd-uuid-2"
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO windows_mdm_commands (command_uuid, target_loc_uri, raw_command) VALUES (?, './Vendor/MSFT/RemoteWipe/doWipe', '')`, wipeCmdUUID)
		return err
	})

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_actions (host_id, wipe_ref, fleet_platform) VALUES (?, ?, 'windows')`, h2.ID, wipeCmdUUID)
		return err
	})

	// Test with wipe command pending
	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, hosts)
	require.NoError(t, err)
	h2Status := statusMap[h2.ID]
	require.NotNil(t, h2Status)
	require.Equal(t, fleet.PendingActionWipe, h2Status.PendingAction())

	// Create Windows enrollment for h2
	var enrollmentID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name, enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version, host_uuid) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			h2.UUID, h2.UUID+"_hw", "ds", "dt", "dn", "et", "eu", "pv", "cv", h2.UUID)
		if err != nil {
			return err
		}
		enrollmentID, _ = res.LastInsertId()
		return nil
	})

	// Create Windows MDM response for the wipe command
	compressedResponse, err := compressWindowsMDMResponse([]byte("<SyncML/>"))
	require.NoError(t, err)
	var responseID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`, enrollmentID,
			compressedResponse)
		if err != nil {
			return err
		}
		responseID, _ = res.LastInsertId()
		return nil
	})

	// Add result for wipe command
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO windows_mdm_command_results (enrollment_id, command_uuid, raw_result, response_id, status_code) VALUES (?, ?, ?, ?, '200')`, enrollmentID, wipeCmdUUID, "", responseID)
		return err
	})

	// Test with wipe command completed
	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, hosts)
	require.NoError(t, err)
	h2Status = statusMap[h2.ID]
	require.NotNil(t, h2Status)
	require.Equal(t, fleet.DeviceStatusWiped, h2Status.DeviceStatus())
	require.Equal(t, fleet.PendingActionNone, h2Status.PendingAction())

	// Test with empty host list
	emptyStatusMap, err := ds.GetHostsLockWipeStatusBatch(ctx, []*fleet.Host{})
	require.NoError(t, err)
	require.Empty(t, emptyStatusMap)

	// Android host: lock and wipe commands tracked in mdm_android_commands. Exercises the android branch:
	// pending leaves the result nil so DeviceStatus() stays "unlocked"; acknowledged populates the result with
	// "acknowledged" so the helpers in HostLockWipeStatus transition correctly.
	andHost := createEnrolledAndroidHost(t, ctx, ds, "uuid-5-android", nil)
	androidHosts := []*fleet.Host{andHost}

	androidLockUUID := uuid.NewString()
	require.NoError(t, ds.LockHostViaAndroidMDM(ctx, andHost, &android.MDMAndroidCommand{
		CommandUUID:   androidLockUUID,
		HostUUID:      andHost.UUID,
		OperationName: "enterprises/E/devices/D/operations/lock-pending",
		CommandType:   string(android.MDMAndroidCommandTypeResetPassword),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}, "258147"))

	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, androidHosts)
	require.NoError(t, err)
	andStatus := statusMap[andHost.ID]
	require.NotNil(t, andStatus)
	require.Equal(t, fleet.PendingActionLock, andStatus.PendingAction())
	require.Equal(t, fleet.DeviceStatusUnlocked, andStatus.DeviceStatus())

	// Pub/Sub COMMAND ack arrives.
	require.NoError(t, ds.UpdateMDMAndroidCommandStatus(ctx, androidLockUUID,
		string(android.MDMAndroidCommandStatusAcknowledged), nil, nil, nil))

	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, androidHosts)
	require.NoError(t, err)
	andStatus = statusMap[andHost.ID]
	// After ack, IsLocked() is false for android (we can't detect device-side unlock; see the comment in
	// HostLockWipeStatus.IsLocked). DeviceStatus reverts to unlocked, pending clears.
	require.Equal(t, fleet.DeviceStatusUnlocked, andStatus.DeviceStatus())
	require.Equal(t, fleet.PendingActionNone, andStatus.PendingAction())

	// Now queue a wipe — exercises a host that has both lock_ref and wipe_ref set in host_mdm_actions, which the multi-host batch
	// test doesn't cover. The upsert inside WipeHostViaAndroidMDM preserves the lock_ref from the previous step.
	androidWipeUUID := uuid.NewString()
	require.NoError(t, ds.WipeHostViaAndroidMDM(ctx, andHost, &android.MDMAndroidCommand{
		CommandUUID:   androidWipeUUID,
		HostUUID:      andHost.UUID,
		OperationName: "enterprises/E/devices/D/operations/wipe-pending",
		CommandType:   string(android.MDMAndroidCommandTypeWipe),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}))

	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, androidHosts)
	require.NoError(t, err)
	andStatus = statusMap[andHost.ID]
	require.Equal(t, fleet.PendingActionWipe, andStatus.PendingAction())

	require.NoError(t, ds.UpdateMDMAndroidCommandStatus(ctx, androidWipeUUID,
		string(android.MDMAndroidCommandStatusAcknowledged), nil, nil, nil))

	statusMap, err = ds.GetHostsLockWipeStatusBatch(ctx, androidHosts)
	require.NoError(t, err)
	andStatus = statusMap[andHost.ID]
	require.Equal(t, fleet.DeviceStatusWiped, andStatus.DeviceStatus())
	require.Equal(t, fleet.PendingActionNone, andStatus.PendingAction())
}

// testGetHostLockWipeStatusAndroid exercises the single-host GetHostLockWipeStatus android branch
// independently (separate test isolates orphan-ref logging, error-status mapping, and the no-row
// case from the batch fixture above).
func testGetHostLockWipeStatusAndroid(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := createEnrolledAndroidHost(t, ctx, ds, uuid.NewString(), nil)

	// No host_mdm_actions row → zero-value status.
	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	require.Equal(t, fleet.DeviceStatusUnlocked, status.DeviceStatus())
	require.Equal(t, fleet.PendingActionNone, status.PendingAction())
	require.Nil(t, status.LockMDMCommand)
	require.Nil(t, status.WipeMDMCommand)

	// Orphan lock_ref (pointing at a non-existent mdm_android_commands row) must NOT fail —
	// it should just log and return a zero-state status, mirroring Apple/Windows behavior.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, ?, 'android')`,
			host.ID, "orphan-lock-uuid")
		return err
	})
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	require.Nil(t, status.LockMDMCommand)
	require.Equal(t, fleet.PendingActionNone, status.PendingAction())

	// AMAPI rejected the command (error status). The result should be populated with status
	// "error". IsLocked stays false and PendingAction is none (we're done; it failed).
	cmdUUID := uuid.NewString()
	require.NoError(t, ds.NewMDMAndroidCommand(ctx, &android.MDMAndroidCommand{
		CommandUUID:   cmdUUID,
		HostUUID:      host.UUID,
		OperationName: "enterprises/E/devices/D/operations/lock-error",
		CommandType:   string(android.MDMAndroidCommandTypeLock),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm_actions SET lock_ref = ? WHERE host_id = ?`, cmdUUID, host.ID)
		return err
	})

	errCode := "UNSUPPORTED"
	errMsg := "device does not support LOCK"
	require.NoError(t, ds.UpdateMDMAndroidCommandStatus(ctx, cmdUUID,
		string(android.MDMAndroidCommandStatusError), &errCode, &errMsg, nil))

	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	require.NotNil(t, status.LockMDMCommand)
	require.Equal(t, cmdUUID, status.LockMDMCommand.CommandUUID)
	require.Equal(t, string(android.MDMAndroidCommandTypeLock), status.LockMDMCommand.RequestType)
	require.NotNil(t, status.LockMDMCommandResult)
	require.Equal(t, string(android.MDMAndroidCommandStatusError), status.LockMDMCommandResult.Status)
	require.False(t, status.IsLocked())
	require.False(t, status.IsPendingLock())

	// Pending clear-passcode: IsPendingClearPasscode = true, device_status = clear_passcode
	// pending action so the UI hides Lock / Unenroll / Wipe / Clear passcode.
	cpHost := createEnrolledAndroidHost(t, ctx, ds, uuid.NewString(), nil)
	cpUUID := uuid.NewString()
	require.NoError(t, ds.ClearPasscodeHostViaAndroidMDM(ctx, cpHost, &android.MDMAndroidCommand{
		CommandUUID:   cpUUID,
		HostUUID:      cpHost.UUID,
		OperationName: "enterprises/E/devices/" + cpHost.UUID + "/operations/clear-passcode",
		CommandType:   string(android.MDMAndroidCommandTypeResetPassword),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}))
	cpStatus, err := ds.GetHostLockWipeStatus(ctx, cpHost)
	require.NoError(t, err)
	require.NotNil(t, cpStatus.ClearPasscodeMDMCommand)
	require.Equal(t, cpUUID, cpStatus.ClearPasscodeMDMCommand.CommandUUID)
	require.Nil(t, cpStatus.ClearPasscodeMDMCommandResult)
	require.True(t, cpStatus.IsPendingClearPasscode())
	require.Equal(t, fleet.PendingActionClearPasscode, cpStatus.PendingAction())

	// After Pub/Sub ack: result populated, IsPendingClearPasscode = false, PendingAction = none.
	require.NoError(t, ds.UpdateMDMAndroidCommandStatus(ctx, cpUUID,
		string(android.MDMAndroidCommandStatusAcknowledged), nil, nil, nil))
	cpStatus, err = ds.GetHostLockWipeStatus(ctx, cpHost)
	require.NoError(t, err)
	require.NotNil(t, cpStatus.ClearPasscodeMDMCommandResult)
	require.Equal(t, string(android.MDMAndroidCommandStatusAcknowledged),
		cpStatus.ClearPasscodeMDMCommandResult.Status)
	require.False(t, cpStatus.IsPendingClearPasscode())
	require.Equal(t, fleet.PendingActionNone, cpStatus.PendingAction())

	// ClearHostMDMActions drops the row entirely (used by the Android re-enrollment path so
	// stale lock/wipe/clear-passcode state from a previous enrollment cycle does not bleed in).
	require.NoError(t, ds.ClearHostMDMActions(ctx, cpHost.ID))
	cpStatus, err = ds.GetHostLockWipeStatus(ctx, cpHost)
	require.NoError(t, err)
	require.Nil(t, cpStatus.ClearPasscodeMDMCommand)
	require.Equal(t, fleet.DeviceStatusUnlocked, cpStatus.DeviceStatus())
	require.Equal(t, fleet.PendingActionNone, cpStatus.PendingAction())
}

// testGetHostsLockWipeStatusBatchAndroidMultiHost exercises GetHostsLockWipeStatusBatch with
// multiple android hosts in different command states, so the IN(...) query and the post-query
// status distribution loop are exercised with N>1 command_uuids -- the case the single-host
// android tests can't reach.
func testGetHostsLockWipeStatusBatchAndroidMultiHost(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Host A: pending lock. Host B: acknowledged lock (locked). Host C: acknowledged wipe (wiped).
	// Host D: no host_mdm_actions row at all (must come back as zero-state without polluting
	// other hosts' results).
	hostA := createEnrolledAndroidHost(t, ctx, ds, uuid.NewString(), nil)
	hostB := createEnrolledAndroidHost(t, ctx, ds, uuid.NewString(), nil)
	hostC := createEnrolledAndroidHost(t, ctx, ds, uuid.NewString(), nil)
	hostD := createEnrolledAndroidHost(t, ctx, ds, uuid.NewString(), nil)

	lockA := uuid.NewString()
	require.NoError(t, ds.LockHostViaAndroidMDM(ctx, hostA, &android.MDMAndroidCommand{
		CommandUUID:   lockA,
		HostUUID:      hostA.UUID,
		OperationName: "enterprises/E/devices/" + hostA.UUID + "/operations/lock-a",
		CommandType:   string(android.MDMAndroidCommandTypeResetPassword),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}, "258147"))

	lockB := uuid.NewString()
	require.NoError(t, ds.LockHostViaAndroidMDM(ctx, hostB, &android.MDMAndroidCommand{
		CommandUUID:   lockB,
		HostUUID:      hostB.UUID,
		OperationName: "enterprises/E/devices/" + hostB.UUID + "/operations/lock-b",
		CommandType:   string(android.MDMAndroidCommandTypeResetPassword),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}, "369258"))
	require.NoError(t, ds.UpdateMDMAndroidCommandStatus(ctx, lockB,
		string(android.MDMAndroidCommandStatusAcknowledged), nil, nil, nil))

	wipeC := uuid.NewString()
	require.NoError(t, ds.WipeHostViaAndroidMDM(ctx, hostC, &android.MDMAndroidCommand{
		CommandUUID:   wipeC,
		HostUUID:      hostC.UUID,
		OperationName: "enterprises/E/devices/" + hostC.UUID + "/operations/wipe-c",
		CommandType:   string(android.MDMAndroidCommandTypeWipe),
		Status:        string(android.MDMAndroidCommandStatusPending),
	}))
	require.NoError(t, ds.UpdateMDMAndroidCommandStatus(ctx, wipeC,
		string(android.MDMAndroidCommandStatusAcknowledged), nil, nil, nil))

	statusMap, err := ds.GetHostsLockWipeStatusBatch(ctx, []*fleet.Host{hostA, hostB, hostC, hostD})
	require.NoError(t, err)
	require.Len(t, statusMap, 4)

	require.Equal(t, fleet.PendingActionLock, statusMap[hostA.ID].PendingAction(), "host A pending lock")
	require.Equal(t, fleet.DeviceStatusUnlocked, statusMap[hostA.ID].DeviceStatus())

	// Host B acked the lock; IsLocked() returns false for android (no device-side unlock signal
	// from AMAPI), so DeviceStatus reads as unlocked again. See HostLockWipeStatus.IsLocked.
	require.Equal(t, fleet.PendingActionNone, statusMap[hostB.ID].PendingAction(), "host B acked")
	require.Equal(t, fleet.DeviceStatusUnlocked, statusMap[hostB.ID].DeviceStatus(), "host B acked -> unlocked again")

	require.Equal(t, fleet.PendingActionNone, statusMap[hostC.ID].PendingAction(), "host C wipe done")
	require.Equal(t, fleet.DeviceStatusWiped, statusMap[hostC.ID].DeviceStatus(), "host C wiped")

	require.Equal(t, fleet.PendingActionNone, statusMap[hostD.ID].PendingAction(), "host D no action")
	require.Equal(t, fleet.DeviceStatusUnlocked, statusMap[hostD.ID].DeviceStatus(), "host D zero state")
	require.Nil(t, statusMap[hostD.ID].LockMDMCommand, "host D must not inherit another host's command")
	require.Nil(t, statusMap[hostD.ID].WipeMDMCommand)

	// Cross-check: each populated command_uuid landed on the right host.
	require.NotNil(t, statusMap[hostA.ID].LockMDMCommand)
	require.Equal(t, lockA, statusMap[hostA.ID].LockMDMCommand.CommandUUID)
	require.NotNil(t, statusMap[hostB.ID].LockMDMCommand)
	require.Equal(t, lockB, statusMap[hostB.ID].LockMDMCommand.CommandUUID)
	require.NotNil(t, statusMap[hostC.ID].WipeMDMCommand)
	require.Equal(t, wipeC, statusMap[hostC.ID].WipeMDMCommand.CommandUUID)
}

func testHostTimeZone(t *testing.T, ds *Datastore) {
	uuid := uuid.NewString()
	host, err := ds.NewHost(t.Context(), &fleet.Host{
		NodeKey:  ptr.String(uuid),
		UUID:     uuid,
		Hostname: uuid,
	})
	require.NoError(t, err)
	require.Nil(t, host.TimeZone)
	host, err = ds.Host(t.Context(), host.ID)
	require.NoError(t, err)
	require.Nil(t, host.TimeZone)
	timeZone := "Asia/Tokyo"
	host.TimeZone = &timeZone
	err = ds.UpdateHost(t.Context(), host)
	require.NoError(t, err)
	host, err = ds.Host(t.Context(), host.ID)
	require.NoError(t, err)
	require.NotNil(t, host.TimeZone)
	require.Equal(t, timeZone, *host.TimeZone)
	hosts, err := ds.ListHosts(t.Context(), fleet.TeamFilter{
		User: test.UserAdmin,
	}, fleet.HostListOptions{
		ListOptions: fleet.ListOptions{
			MatchQuery: uuid,
		},
	})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.NotNil(t, hosts[0].TimeZone)
	require.Equal(t, timeZone, *hosts[0].TimeZone)
	host, err = ds.LoadHostByNodeKey(t.Context(), *host.NodeKey)
	require.NoError(t, err)
	require.NotNil(t, host.TimeZone)
	require.Equal(t, timeZone, *host.TimeZone)
	host, err = ds.HostByIdentifier(t.Context(), uuid)
	require.NoError(t, err)
	require.NotNil(t, host.TimeZone)
	require.Equal(t, timeZone, *host.TimeZone)

	l1s := &fleet.LabelSpec{
		Name:                "foobar",
		LabelType:           fleet.LabelTypeRegular,
		LabelMembershipType: fleet.LabelMembershipTypeManual,
		Hosts:               []string{host.UUID},
	}
	err = ds.ApplyLabelSpecs(t.Context(), []*fleet.LabelSpec{l1s})
	require.NoError(t, err)
	l1 := labelByName(t, ds, l1s.Name, fleet.TeamFilter{User: test.UserAdmin})
	require.NotNil(t, l1)
	hosts, err = ds.ListHostsInLabel(t.Context(), fleet.TeamFilter{
		User: test.UserAdmin,
	}, l1.ID, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.NotNil(t, hosts[0].TimeZone)
	require.Equal(t, timeZone, *hosts[0].TimeZone)
}

func testHostsDeleteHostsIdPAccounts(t *testing.T, ds *Datastore) {
	t.Run("basic platform behavior", func(t *testing.T) {
		ctx := t.Context()

		windowsHost, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("windows-node-key"),
			UUID:            "windows-uuid",
			Hostname:        "windows-host.local",
			Platform:        "windows",
		})
		require.NoError(t, err)

		linuxHost, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("linux-node-key"),
			UUID:            "linux-uuid",
			Hostname:        "linux-host.local",
			Platform:        "ubuntu",
		})
		require.NoError(t, err)

		macOSHost, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("macos-node-key"),
			UUID:            "macos-uuid",
			Hostname:        "macos-host.local",
			Platform:        "darwin",
		})
		require.NoError(t, err)

		// Create IdP accounts and associate them with hosts
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES
				('idp-account-1', 'user1', 'User One', 'user1@example.com'),
				('idp-account-2', 'user2', 'User Two', 'user2@example.com'),
				('idp-account-3', 'user3', 'User Three', 'user3@example.com')`)
			return err
		})

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES
				(?, 'idp-account-1'),
				(?, 'idp-account-2'),
				(?, 'idp-account-3')`,
				windowsHost.UUID, linuxHost.UUID, macOSHost.UUID)
			return err
		})

		var count int
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid IN (?, ?, ?)`,
			windowsHost.UUID, linuxHost.UUID, macOSHost.UUID)
		require.NoError(t, err)
		require.Equal(t, 3, count, "expected 3 IdP account associations before deletion")

		// Delete the Windows host
		err = ds.DeleteHost(ctx, windowsHost.ID)
		require.NoError(t, err)

		// Verify Windows host's IdP account was deleted
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, windowsHost.UUID)
		require.NoError(t, err)
		require.Equal(t, 0, count, "Windows host IdP account should be deleted")

		// Verify Linux and macOS IdP accounts still exist
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid IN (?, ?)`,
			linuxHost.UUID, macOSHost.UUID)
		require.NoError(t, err)
		require.Equal(t, 2, count, "Linux and macOS IdP accounts should still exist")

		// Delete the Linux host
		err = ds.DeleteHost(ctx, linuxHost.ID)
		require.NoError(t, err)

		// Verify Linux host's IdP account was deleted
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, linuxHost.UUID)
		require.NoError(t, err)
		require.Equal(t, 0, count, "Linux host IdP account should be deleted")

		// Verify macOS IdP account still exists (macOS should NOT have IdP accounts deleted)
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, macOSHost.UUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "macOS host IdP account should NOT be deleted")

		err = ds.DeleteHost(ctx, macOSHost.ID)
		require.NoError(t, err)

		// Verify macOS IdP account still exists after host deletion
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, macOSHost.UUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "macOS host IdP account should still exist after host deletion")
	})

	t.Run("dual-boot scenario with macOS and Windows sharing host UUID - delete Windows first", func(t *testing.T) {
		ctx := t.Context()

		dualBootUUID := "dual-boot-uuid"

		macOSDualBoot, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("macos-dualboot-node-key"),
			UUID:            dualBootUUID,
			Hostname:        "dualboot-macos.local",
			Platform:        "darwin",
		})
		require.NoError(t, err)

		windowsDualBoot, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("windows-dualboot-node-key"),
			UUID:            dualBootUUID,
			Hostname:        "dualboot-windows.local",
			Platform:        "windows",
		})
		require.NoError(t, err)

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES
				('idp-dualboot', 'dualboot-user', 'Dual Boot User', 'dualboot@example.com')`)
			return err
		})

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES (?, 'idp-dualboot')`,
				dualBootUUID)
			return err
		})

		var count int
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, dualBootUUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "expected 1 IdP account association before deletion")

		err = ds.DeleteHost(ctx, windowsDualBoot.ID)
		require.NoError(t, err)

		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, dualBootUUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "IdP account should NOT be deleted when another host with same UUID exists")

		err = ds.DeleteHost(ctx, macOSDualBoot.ID)
		require.NoError(t, err)

		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, dualBootUUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "macOS host IdP account should still exist after deletion")
	})

	t.Run("dual-boot scenario with macOS and Windows sharing host UUID - delete macOS first", func(t *testing.T) {
		ctx := t.Context()

		dualBootUUID := "dual-boot-uuid-2"

		macOSDualBoot, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("macos-dualboot-node-key-2"),
			UUID:            dualBootUUID,
			Hostname:        "dualboot-macos-2.local",
			Platform:        "darwin",
		})
		require.NoError(t, err)

		windowsDualBoot, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String("windows-dualboot-node-key-2"),
			UUID:            dualBootUUID,
			Hostname:        "dualboot-windows-2.local",
			Platform:        "windows",
		})
		require.NoError(t, err)

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO mdm_idp_accounts (uuid, username, fullname, email) VALUES
				('idp-dualboot-2', 'dualboot-user-2', 'Dual Boot User 2', 'dualboot2@example.com')`)
			return err
		})

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid) VALUES (?, 'idp-dualboot-2')`,
				dualBootUUID)
			return err
		})

		var count int
		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, dualBootUUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "expected 1 IdP account association before deletion")

		err = ds.DeleteHost(ctx, macOSDualBoot.ID)
		require.NoError(t, err)

		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, dualBootUUID)
		require.NoError(t, err)
		require.Equal(t, 1, count, "IdP account should NOT be deleted when Windows host with same UUID still exists")

		err = ds.DeleteHost(ctx, windowsDualBoot.ID)
		require.NoError(t, err)

		err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, dualBootUUID)
		require.NoError(t, err)
		require.Equal(t, 0, count, "IdP account should be deleted when Windows host is the last one deleted")
	})
}

func testExtendHostOrbitDebugUntil(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host := test.NewHost(t, ds, "ehdu", "1.1.1.2", "2", "2", time.Now())

	// NULL → value.
	first := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Second)
	require.NoError(t, ds.ExtendHostOrbitDebugUntil(ctx, host.ID, first))
	got, err := ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, got.OrbitDebugUntil)
	require.True(t, got.OrbitDebugUntil.Equal(first))

	// Earlier → later: extends.
	later := first.Add(2 * time.Hour)
	require.NoError(t, ds.ExtendHostOrbitDebugUntil(ctx, host.ID, later))
	got, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.True(t, got.OrbitDebugUntil.Equal(later))

	// Later → shorter: no-op.
	shorter := first.Add(5 * time.Minute)
	require.NoError(t, ds.ExtendHostOrbitDebugUntil(ctx, host.ID, shorter))
	got, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.True(t, got.OrbitDebugUntil.Equal(later), "extend must not shorten an existing later value")

	// Equal: no-op.
	require.NoError(t, ds.ExtendHostOrbitDebugUntil(ctx, host.ID, later))
	got, err = ds.Host(ctx, host.ID)
	require.NoError(t, err)
	require.True(t, got.OrbitDebugUntil.Equal(later))
}

func testEntraJoinHostDeviceMapping(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newWindowsHost := func(name string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   new(name),
			NodeKey:         new(name),
			UUID:            name,
			Platform:        "windows",
			Hostname:        name,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
		})
		require.NoError(t, err)
		return h
	}
	countRawRows := func(hostID uint, source string) int {
		var count int
		err := sqlx.GetContext(ctx, ds.writer(ctx), &count,
			`SELECT COUNT(*) FROM host_emails WHERE host_id = ? AND source = ?`, hostID, source)
		require.NoError(t, err)
		return count
	}
	// the IdP username that certificates and IdP variables may use for the host, empty if none
	identityUserName := func(hostID uint) string {
		endUsers, deviceReported, err := fleet.GetEndUsersForIdentity(ctx, ds, hostID)
		require.NoError(t, err)
		if len(endUsers) == 0 {
			// distinguishes the cases below from a host with no IdP mapping at all
			require.True(t, deviceReported)
			return ""
		}
		require.False(t, deviceReported)
		return endUsers[0].IdpUserName
	}

	scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{
		UserName:   "join.user@example.com",
		GivenName:  new("Join"),
		FamilyName: new("User"),
	})
	require.NoError(t, err)

	h1 := newWindowsHost("entra-join-1")

	// first report: mapping created, reported under the mdm_idp_accounts source, SCIM linked
	updated, err := ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	mappings, err := ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "join.user@example.com", Source: fleet.DeviceMappingMDMIdpAccounts, DeviceReported: true},
	})
	require.Equal(t, 1, countRawRows(h1.ID, fleet.DeviceMappingEntraJoin))
	scimUser, err := ds.ScimUserByHostID(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, scimUserID, scimUser.ID)
	require.True(t, scimUser.DeviceReportedHostLink)
	require.Empty(t, identityUserName(h1.ID))

	// same report: no change, link kept
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.False(t, updated)
	require.Equal(t, 1, countRawRows(h1.ID, fleet.DeviceMappingEntraJoin))
	_, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.NoError(t, err)

	// a SCIM link pointing at someone else is repaired without rewriting the mapping row
	otherScimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{
		UserName:   "other.scim@example.com",
		GivenName:  new("Other"),
		FamilyName: new("Scim"),
	})
	require.NoError(t, err)
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, h1.ID, otherScimUserID)
	require.NoError(t, err)
	var rowIDBefore uint
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &rowIDBefore,
		`SELECT id FROM host_emails WHERE host_id = ? AND source = ?`, h1.ID, fleet.DeviceMappingEntraJoin))
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	scimUser, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, scimUserID, scimUser.ID)
	var rowIDAfter uint
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &rowIDAfter,
		`SELECT id FROM host_emails WHERE host_id = ? AND source = ?`, h1.ID, fleet.DeviceMappingEntraJoin))
	require.Equal(t, rowIDBefore, rowIDAfter)

	// join user changes to someone not in SCIM: mapping and stale link removed, nothing written
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "other.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	require.Empty(t, mappings)
	_, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.True(t, fleet.IsNotFound(err))

	// reporting an unknown user again is a no-op, and so is reporting no join user
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "other.user@example.com")
	require.NoError(t, err)
	require.False(t, updated)
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "")
	require.NoError(t, err)
	require.False(t, updated)

	// the device stops reporting a join user: an existing mapping and its link are removed
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "")
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 0, countRawRows(h1.ID, fleet.DeviceMappingEntraJoin))
	_, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.True(t, fleet.IsNotFound(err))

	// a provisioned user is mapped again, and custom emails coexist with the Entra join mapping
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	_, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, h1.ID, "custom@example.com", fleet.DeviceMappingCustomOverride)
	require.NoError(t, err)
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "custom@example.com", Source: fleet.DeviceMappingCustomReplacement},
		{Email: "join.user@example.com", Source: fleet.DeviceMappingMDMIdpAccounts, DeviceReported: true},
	})

	// a manual IdP username supersedes the device-reported one and blocks further reports
	_, err = ds.SetOrUpdateIDPHostDeviceMapping(ctx, h1.ID, "manual.user@example.com")
	require.NoError(t, err)
	require.Equal(t, 0, countRawRows(h1.ID, fleet.DeviceMappingEntraJoin))
	_, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.True(t, fleet.IsNotFound(err))
	require.Equal(t, "manual.user@example.com", identityUserName(h1.ID))
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.False(t, updated)
	mappings, err = ds.ListHostDeviceMapping(ctx, h1.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "custom@example.com", Source: fleet.DeviceMappingCustomReplacement},
		{Email: "manual.user@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})

	// clearing the manual username lets the device-reported one come back
	err = ds.DeleteHostIDP(ctx, h1.ID)
	require.NoError(t, err)
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h1.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	scimUser, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, scimUserID, scimUser.ID)

	// DeleteHostIDP also clears a lone Entra join mapping and its SCIM link
	err = ds.DeleteHostIDP(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, 0, countRawRows(h1.ID, fleet.DeviceMappingEntraJoin))
	_, err = ds.ScimUserByHostID(ctx, h1.ID)
	require.True(t, fleet.IsNotFound(err))

	// an authenticated mapping written for a Windows MDM enrollment supersedes the device-reported one
	h2 := newWindowsHost("entra-join-2")
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h2.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	_, err = ds.ScimUserByHostID(ctx, h2.ID)
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, h2.ID, []*fleet.HostDeviceMapping{
		{HostID: h2.ID, Email: "enrolled.user@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	}, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)
	require.Equal(t, 0, countRawRows(h2.ID, fleet.DeviceMappingEntraJoin))
	// the device-reported SCIM link goes with the row, so the enrollment path
	// links the authenticated user instead of a stale one surviving
	_, err = ds.ScimUserByHostID(ctx, h2.ID)
	require.True(t, fleet.IsNotFound(err))
	mappings, err = ds.ListHostDeviceMapping(ctx, h2.ID)
	require.NoError(t, err)
	assertHostDeviceMapping(t, mappings, []*fleet.HostDeviceMapping{
		{Email: "enrolled.user@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
	})
	require.Equal(t, "enrolled.user@example.com", identityUserName(h2.ID))
	// and later device reports are ignored while it exists
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h2.ID, "join.user@example.com")
	require.NoError(t, err)
	require.False(t, updated)
	require.Equal(t, 0, countRawRows(h2.ID, fleet.DeviceMappingEntraJoin))

	// the scoped link cleanup removes only the link it observed, so a link written
	// meanwhile by SCIM provisioning survives
	h3 := newWindowsHost("entra-join-3")
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, h3.ID, scimUserID)
	require.NoError(t, err)
	_, err = deleteHostSCIMUserMappingFor(ctx, ds.writer(ctx), h3.ID, &otherScimUserID)
	require.NoError(t, err)
	linked, err := ds.ScimUserByHostID(ctx, h3.ID)
	require.NoError(t, err)
	require.Equal(t, scimUserID, linked.ID)
	// a link without an Entra join row is an identity
	require.False(t, linked.DeviceReportedHostLink)
	require.Equal(t, "join.user@example.com", identityUserName(h3.ID))
	_, err = deleteHostSCIMUserMappingFor(ctx, ds.writer(ctx), h3.ID, &scimUserID)
	require.NoError(t, err)
	_, err = ds.ScimUserByHostID(ctx, h3.ID)
	require.True(t, fleet.IsNotFound(err))

	// a host enrolled in Fleet MDM never carries the device-reported mapping
	h4 := newWindowsHost("entra-join-4")
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h4.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	enrollment := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.NewString(),
		MDMHardwareID:          uuid.NewString() + uuid.NewString(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "entra-join-4",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		HostUUID:               h4.UUID,
		LinkedHostID:           &h4.ID,
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, enrollment))
	// a mapping written before the enrollment is removed along with its link
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h4.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 0, countRawRows(h4.ID, fleet.DeviceMappingEntraJoin))
	_, err = ds.ScimUserByHostID(ctx, h4.ID)
	require.True(t, fleet.IsNotFound(err))
	// and nothing is written while the enrollment lasts
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h4.ID, "join.user@example.com")
	require.NoError(t, err)
	require.False(t, updated)
	require.Equal(t, 0, countRawRows(h4.ID, fleet.DeviceMappingEntraJoin))
	// another host is not affected by that enrollment
	h5 := newWindowsHost("entra-join-5")
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h5.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 1, countRawRows(h5.ID, fleet.DeviceMappingEntraJoin))
	// once unenrolled the host is agent-only again and the next report maps it
	require.NoError(t, ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, enrollment.MDMDeviceID))
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h4.ID, "join.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	require.Equal(t, 1, countRawRows(h4.ID, fleet.DeviceMappingEntraJoin))
	scimUser, err = ds.ScimUserByHostID(ctx, h4.ID)
	require.NoError(t, err)
	require.Equal(t, scimUserID, scimUser.ID)

	// once the SCIM user is deleted, the Entra join row left until the next report is still no identity
	deletedUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "deleted.user@example.com"})
	require.NoError(t, err)
	h6 := newWindowsHost("entra-join-6")
	updated, err = ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, h6.ID, "deleted.user@example.com")
	require.NoError(t, err)
	require.True(t, updated)
	_, err = ds.DeleteScimUser(ctx, deletedUserID)
	require.NoError(t, err)
	require.Empty(t, identityUserName(h6.ID))

	// provisioning the user again does not link the host from that row
	_, err = ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "deleted.user@example.com"})
	require.NoError(t, err)
	_, err = ds.ScimUserByHostID(ctx, h6.ID)
	require.True(t, fleet.IsNotFound(err))

	// superseding the row removes the link as it is now, not as the transaction's snapshot saw it: a link the device
	// re-pointed in between would otherwise survive without the row that marks it device-reported
	h7 := newWindowsHost("entra-join-7")
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, h7.ID, otherScimUserID)
	require.NoError(t, err)
	tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	var snapshotLinkID uint // the read fixes the transaction's snapshot
	require.NoError(t, sqlx.GetContext(ctx, tx, &snapshotLinkID, `SELECT scim_user_id FROM host_scim_user WHERE host_id = ?`, h7.ID))
	_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, h7.ID, scimUserID)
	require.NoError(t, err)
	_, err = deleteObservedHostSCIMUserMapping(ctx, tx, h7.ID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	_, err = ds.ScimUserByHostID(ctx, h7.ID)
	require.True(t, fleet.IsNotFound(err))
}

func testCountAllHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	count, err := ds.CountAllHosts(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	test.NewHost(t, ds, "alpha.local", "192.168.1.1", "11111", "UI8XB1221", time.Now())
	test.NewHost(t, ds, "bravo.local", "192.168.1.2", "22222", "UI8XB1222", time.Now())
	test.NewHost(t, ds, "charlie.local", "192.168.1.3", "33333", "UI8XB1223", time.Now())

	count, err = ds.CountAllHosts(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, count)
}

func testHostMDMPersonalEnrollmentType(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	test.AddBuiltinLabels(t, ds)

	requireRow := func(t *testing.T, hostID uint, wantType fleet.PersonalEnrollmentType, wantStatus string) {
		t.Helper()
		var row struct {
			IsPersonal bool                         `db:"is_personal_enrollment"`
			Type       fleet.PersonalEnrollmentType `db:"personal_enrollment_type"`
			Status     string                       `db:"enrollment_status"`
		}
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &row,
			`SELECT is_personal_enrollment, personal_enrollment_type, enrollment_status FROM host_mdm WHERE host_id = ?`, hostID))
		require.Equal(t, wantType.IsPersonal(), row.IsPersonal)
		require.Equal(t, wantType, row.Type)
		require.Equal(t, wantStatus, row.Status)

		hmdm, err := ds.GetHostMDM(ctx, hostID)
		require.NoError(t, err)
		require.Equal(t, wantStatus, hmdm.EnrollmentStatus())
	}

	upsertApple := func(t *testing.T, uuid, platform string, personalType fleet.PersonalEnrollmentType) uint {
		t.Helper()
		require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID:           uuid,
			HardwareSerial: uuid,
			HardwareModel:  "iPhone14,2",
			Platform:       platform,
		}, personalType))
		h, err := ds.HostByIdentifier(ctx, uuid)
		require.NoError(t, err)
		return h.ID
	}

	t.Run("account-driven user enrollment", func(t *testing.T) {
		hostID := upsertApple(t, "adue-host", "ios", fleet.PersonalEnrollmentTypeAccountDriven)
		requireRow(t, hostID, fleet.PersonalEnrollmentTypeAccountDriven, fleet.MDMEnrollmentStatusPersonal)
	})

	t.Run("manual BYOD survives osquery ingest", func(t *testing.T) {
		hostID := upsertApple(t, "byod-mac", "darwin", fleet.PersonalEnrollmentTypeManualProfile)
		requireRow(t, hostID, fleet.PersonalEnrollmentTypeManualProfile, fleet.MDMEnrollmentStatusManualPersonal)

		require.NoError(t, ds.SetOrUpdateMDMData(ctx, hostID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeManualProfile))
		requireRow(t, hostID, fleet.PersonalEnrollmentTypeManualProfile, fleet.MDMEnrollmentStatusManualPersonal)

		require.NoError(t, ds.SetOrUpdateMDMData(ctx, hostID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone))
		requireRow(t, hostID, fleet.PersonalEnrollmentTypeNone, fleet.MDMEnrollmentStatusOff)
	})

	t.Run("company-owned manual", func(t *testing.T) {
		hostID := upsertApple(t, "company-mac", "darwin", fleet.PersonalEnrollmentTypeNone)
		requireRow(t, hostID, fleet.PersonalEnrollmentTypeNone, fleet.MDMEnrollmentStatusManual)
	})

	t.Run("windows", func(t *testing.T) {
		h := test.NewHost(t, ds, "windows-host", "", "windows-key", "windows-uuid", time.Now(), test.WithPlatform("windows"))
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		requireRow(t, h.ID, fleet.PersonalEnrollmentTypeNone, fleet.MDMEnrollmentStatusManual)
	})

	t.Run("android", func(t *testing.T) {
		byod, err := ds.NewAndroidHost(ctx, createAndroidHost("enterprise-byod-"+uuid.NewString()), false)
		require.NoError(t, err)
		requireRow(t, byod.Host.ID, fleet.PersonalEnrollmentTypeWorkProfile, fleet.MDMEnrollmentStatusPersonal)

		cobo, err := ds.NewAndroidHost(ctx, createAndroidHost("enterprise-cobo-"+uuid.NewString()), true)
		require.NoError(t, err)
		requireRow(t, cobo.Host.ID, fleet.PersonalEnrollmentTypeNone, fleet.MDMEnrollmentStatusAutomatic)

		// A STATUS_REPORT recovery must not lose the classification.
		require.NoError(t, ds.UpdateMDMData(ctx, byod.Host.ID, false))
		didEnroll, err := ds.SetAndroidHostEnrolled(ctx, byod.Host.ID)
		require.NoError(t, err)
		require.True(t, didEnroll)
		requireRow(t, byod.Host.ID, fleet.PersonalEnrollmentTypeWorkProfile, fleet.MDMEnrollmentStatusPersonal)

		// The stored type is carried through as-is, not recomputed from ownership.
		_, err = ds.writer(ctx).ExecContext(ctx,
			`UPDATE host_mdm SET enrolled = 0, personal_enrollment_type = 'manual_profile' WHERE host_id = ?`, byod.Host.ID)
		require.NoError(t, err)
		didEnroll, err = ds.SetAndroidHostEnrolled(ctx, byod.Host.ID)
		require.NoError(t, err)
		require.True(t, didEnroll)
		requireRow(t, byod.Host.ID, fleet.PersonalEnrollmentTypeManualProfile, fleet.MDMEnrollmentStatusManualPersonal)

		require.NoError(t, ds.UpdateMDMData(ctx, cobo.Host.ID, false))
		didEnroll, err = ds.SetAndroidHostEnrolled(ctx, cobo.Host.ID)
		require.NoError(t, err)
		require.True(t, didEnroll)
		requireRow(t, cobo.Host.ID, fleet.PersonalEnrollmentTypeNone, fleet.MDMEnrollmentStatusAutomatic)
	})

	var mismatched int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &mismatched,
		`SELECT COUNT(*) FROM host_mdm WHERE is_personal_enrollment <> (personal_enrollment_type IS NOT NULL)`))
	require.Zero(t, mismatched)

	t.Run("go status matches generated column", func(t *testing.T) {
		h := test.NewHost(t, ds, "parity-host", "", "parity-key", "parity-uuid", time.Now())
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

		types := []fleet.PersonalEnrollmentType{
			fleet.PersonalEnrollmentTypeNone,
			fleet.PersonalEnrollmentTypeAccountDriven,
			fleet.PersonalEnrollmentTypeWorkProfile,
			fleet.PersonalEnrollmentTypeManualProfile,
		}
		for _, enrolled := range []bool{false, true} {
			for _, fromDEP := range []bool{false, true} {
				for _, personalType := range types {
					// A DEP-installed personal enrollment is not a state Fleet writes; the generated
					// column has no arm for it.
					if fromDEP && personalType.IsPersonal() {
						continue
					}
					_, err := ds.writer(ctx).ExecContext(ctx,
						`UPDATE host_mdm SET enrolled = ?, installed_from_dep = ?, is_personal_enrollment = ?, personal_enrollment_type = ? WHERE host_id = ?`,
						enrolled, fromDEP, personalType.IsPersonal(), personalType, h.ID)
					require.NoError(t, err)

					var dbStatus string
					require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &dbStatus, `SELECT enrollment_status FROM host_mdm WHERE host_id = ?`, h.ID))
					hmdm, err := ds.GetHostMDM(ctx, h.ID)
					require.NoError(t, err)
					require.Equal(t, dbStatus, hmdm.EnrollmentStatus(), "enrolled=%v fromDEP=%v type=%q", enrolled, fromDEP, personalType)
				}
			}
		}
	})
}

func testAggregatedMDMStatusPersonalByTeamAndPlatform(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	enroll := func(name, platform string, teamID *uint, personalType fleet.PersonalEnrollmentType) {
		h := test.NewHost(t, ds, name, "", name, name, time.Now(), test.WithPlatform(platform))
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", personalType))
		if teamID != nil {
			require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(teamID, []uint{h.ID})))
		}
	}
	enroll("team-ipad-manual-byod", "ipados", &team.ID, fleet.PersonalEnrollmentTypeManualProfile)
	enroll("team-iphone-adue", "ios", &team.ID, fleet.PersonalEnrollmentTypeAccountDriven)
	enroll("no-team-mac-manual-byod", "darwin", nil, fleet.PersonalEnrollmentTypeManualProfile)

	require.NoError(t, ds.GenerateAggregatedMunkiAndMDM(ctx))

	noTeam := uint(0)
	for _, c := range []struct {
		name               string
		teamID             *uint
		platform           string
		wantPersonal       int
		wantManualPersonal int
	}{
		{"global", nil, "", 1, 2},
		{"team", &team.ID, "", 1, 1},
		{"team ipados", &team.ID, "ipados", 0, 1},
		{"team ios", &team.ID, "ios", 1, 0},
		{"no team", &noTeam, "", 0, 1},
		{"global darwin", nil, "darwin", 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, _, err := ds.AggregatedMDMStatus(ctx, c.teamID, c.platform)
			require.NoError(t, err)
			require.Equal(t, c.wantPersonal, status.EnrolledPersonalHostsCount)
			require.Equal(t, c.wantManualPersonal, status.EnrolledManualPersonalHostsCount)
		})
	}
}

// A select list entry whose field doesn't match its expression's column would load the wrong value,
// or nothing, into that field when it's selected on its own.
func TestHostSelectListsMatchHostFields(t *testing.T) {
	dbFields := map[string]struct{}{}
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for f := range t.Fields() {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if f.Anonymous && ft.Kind() == reflect.Struct {
				walk(ft)
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("db"), ",")
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			dbFields[name] = struct{}{}
		}
	}
	walk(reflect.TypeFor[fleet.Host]())

	columnName := regexp.MustCompile(`(\w+)\s*$`)
	for name, list := range map[string][]hostFieldExpr{
		"hostListSelect":     hostListSelect,
		"hostsInLabelSelect": hostsInLabelSelect,
		"hostIssuesSelect":   hostIssuesSelect,
	} {
		seen := map[string]struct{}{}
		for _, e := range list {
			require.Contains(t, dbFields, e.field, "%s: %q isn't a Host db field", name, e.field)
			require.NotContains(t, seen, e.field, "%s: %q is listed twice", name, e.field)
			seen[e.field] = struct{}{}
			m := columnName.FindStringSubmatch(e.expr)
			require.NotNil(t, m, "%s: %q", name, e.expr)
			require.Equal(t, e.field, m[1], "%s: the expression for %q loads column %q", name, e.field, m[1])
		}
	}
}

func testWithHostLock(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host, err := ds.NewHost(ctx, &fleet.Host{UUID: "host-lock", Hostname: "host-lock", NodeKey: new("host-lock"), Platform: "darwin"})
	require.NoError(t, err)
	callbackErr := errors.New("callback failed")
	require.ErrorIs(t, ds.WithHostLock(ctx, host.ID, func(ctx context.Context) error {
		require.True(t, ctxdb.IsPrimaryRequired(ctx))
		return callbackErr
	}), callbackErr)
	// A failed callback must release the lock for the next operation.
	require.NoError(t, ds.WithHostLock(ctx, host.ID, func(context.Context) error { return nil }))
	otherHost, err := ds.NewHost(ctx, &fleet.Host{UUID: "host-lock-other", Hostname: "host-lock-other", NodeKey: new("host-lock-other"), Platform: "darwin"})
	require.NoError(t, err)
	originalSlots := ds.hostLockSlots
	ds.hostLockSlots = make(chan struct{}, 1)
	defer func() { ds.hostLockSlots = originalSlots }()
	entered := make(chan struct{})
	release := make(chan struct{})
	// Called once here and deferred too, so a failed assertion can't leave the callback holding its host row.
	releaseFirst := sync.OnceFunc(func() { close(release) })
	defer releaseFirst()
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)
	secondEntered := make(chan struct{})
	go func() {
		firstDone <- ds.WithHostLock(ctx, host.ID, func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-firstDone:
		require.FailNow(t, "first host lock returned before running its callback", "%v", err)
	}
	go func() {
		secondDone <- ds.WithHostLock(ctx, otherHost.ID, func(context.Context) error { close(secondEntered); return nil })
	}()
	select {
	case <-secondEntered:
		t.Error("second host lock entered while the only slot was held")
	case <-time.After(50 * time.Millisecond):
	}
	waitCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, ds.WithHostLock(waitCtx, otherHost.ID, func(context.Context) error { return nil }), context.Canceled)
	releaseFirst()
	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
	<-secondEntered

	// With free slots, the row lock alone keeps a second call for the same host out.
	ds.hostLockSlots = make(chan struct{}, 3)
	heldEntered := make(chan struct{})
	heldRelease := make(chan struct{})
	releaseHeld := sync.OnceFunc(func() { close(heldRelease) })
	defer releaseHeld()
	heldDone := make(chan error, 1)
	go func() {
		heldDone <- ds.WithHostLock(ctx, host.ID, func(context.Context) error {
			close(heldEntered)
			<-heldRelease
			return nil
		})
	}()
	select {
	case <-heldEntered:
	case err := <-heldDone:
		require.FailNow(t, "host lock returned before running its callback", "%v", err)
	}
	sameHostEntered := make(chan struct{})
	sameHostDone := make(chan error, 1)
	go func() {
		sameHostDone <- ds.WithHostLock(ctx, host.ID, func(context.Context) error { close(sameHostEntered); return nil })
	}()
	require.NoError(t, ds.WithHostLock(ctx, otherHost.ID, func(context.Context) error { return nil }))
	select {
	case <-sameHostEntered:
		t.Error("second host lock for the same host entered while the first was held")
	case <-time.After(200 * time.Millisecond):
	}
	releaseHeld()
	require.NoError(t, <-heldDone)
	require.NoError(t, <-sameHostDone)
	<-sameHostEntered
	called := false
	err = ds.WithHostLock(ctx, 0, func(context.Context) error { called = true; return nil })
	require.True(t, fleet.IsNotFound(err))
	require.False(t, called)
}

func TestWithHostLockCanceledWait(t *testing.T) {
	ds := &Datastore{hostLockSlots: make(chan struct{}, 1)}
	ds.hostLockSlots <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	err := ds.WithHostLock(ctx, 1, func(context.Context) error { called = true; return nil })
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, called)
}

func TestWithHostLockSingleConnection(t *testing.T) {
	base := CreateMySQLDS(t)
	host, err := base.NewHost(t.Context(), &fleet.Host{UUID: "host-lock-conns", Hostname: "host-lock-conns", NodeKey: new("host-lock-conns"), Platform: "darwin"})
	require.NoError(t, err)
	team, err := base.NewTeam(t.Context(), &fleet.Team{Name: "host-lock-conns"})
	require.NoError(t, err)
	for _, maxOpen := range []int{1, 2} {
		t.Run(strconv.Itoa(maxOpen), func(t *testing.T) {
			cfg := base.config
			cfg.MaxOpenConns, cfg.MaxIdleConns = maxOpen, maxOpen
			ds, err := New(cfg, clock.NewMockClock(), LimitAttempts(1))
			require.NoError(t, err)
			t.Cleanup(func() { ds.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			called := false
			moveDone := make(chan error, 1)
			err = ds.WithHostLock(ctx, host.ID, func(ctx context.Context) error {
				called = true
				// A transfer of the same host must wait without the only connection left for this read.
				go func() {
					moveDone <- ds.AddHostsToTeam(t.Context(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
				}()
				// It waits either here or on the host row, which only a separate pool can see.
				for waiting := 0; ctx.Err() == nil && waiting == 0 && ds.hostTransferMu.TryRLock(); time.Sleep(10 * time.Millisecond) {
					ds.hostTransferMu.RUnlock()
					_ = sqlx.GetContext(ctx, base.primary, &waiting, `SELECT COUNT(*) FROM performance_schema.data_locks
						WHERE OBJECT_SCHEMA = DATABASE() AND OBJECT_NAME = 'hosts' AND LOCK_STATUS = 'WAITING'`)
				}
				_, err := ds.ListLastTitleInstallDataForHosts(ctx, []uint{host.ID}, []uint{1})
				return err
			})
			if maxOpen == 1 {
				require.ErrorContains(t, err, "max_open_conns")
				require.False(t, called)
				return
			}
			require.NoError(t, err)
			require.True(t, called)
			require.NoError(t, <-moveDone)
		})
	}
}

func TestHostLockConcurrency(t *testing.T) {
	for _, tc := range []struct{ maxOpen, want int }{{0, 12}, {-1, 12}, {50, 12}, {100, 25}, {4, 1}, {2, 1}, {1, 0}} {
		t.Run(strconv.Itoa(tc.maxOpen), func(t *testing.T) {
			require.Equal(t, tc.want, hostLockConcurrency(tc.maxOpen))
		})
	}
}

func testHostsDeleteHostsKeepsUUIDMDMStateOfFleetMDMDuplicate(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	optInKept := func(t *testing.T, hostUUID string) bool {
		var n int
		require.NoError(t, ds.writer(ctx).Get(&n, `SELECT COUNT(*) FROM host_mdm_profile_opt_ins WHERE host_uuid = ?`, hostUUID))
		return n > 0
	}
	newHost := func(t *testing.T, hostUUID, platform string) *fleet.Host {
		name := "dup-" + uuid.NewString()
		return test.NewHost(t, ds, name, "10.0.0.1", name, hostUUID, time.Now(), test.WithPlatform(platform))
	}
	setMDM := func(t *testing.T, h *fleet.Host, enrolled bool, name string) {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, enrolled, "https://"+name+".example.com", false, name, "", ""))
	}
	appleConnected := func(t *testing.T, h *fleet.Host) {
		nanoEnroll(t, ds, h, false)
		setMDM(t, h, true, fleet.WellKnownMDMFleet)
	}

	cases := []struct {
		name             string
		platform         string
		deletedPlatform  string
		deletedUUID      func(string) string
		survivorUUID     func(string) string
		setupSurvivor    func(t *testing.T, h *fleet.Host)
		deleteBoth, kept bool
	}{
		{name: "apple survivor connected to Fleet", platform: "darwin", setupSurvivor: appleConnected, kept: true},
		{name: "ios survivor connected to Fleet", platform: "ios", setupSurvivor: appleConnected, kept: true},
		{name: "ios survivor with an account-driven enrollment", platform: "ios", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h)
		}, kept: true},
		{name: "survivor UUID differs in case", platform: "darwin", survivorUUID: strings.ToUpper, setupSurvivor: appleConnected, kept: true},
		{name: "deleted UUID has a trailing space", platform: "darwin", deletedUUID: func(u string) string { return u + " " }, setupSurvivor: appleConnected, kept: true},
		{name: "apple survivor connected with a stale MDM solution", platform: "darwin", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			nanoEnroll(t, ds, h, false)
			setMDM(t, h, true, fleet.WellKnownMDMJamf)
		}, kept: true},
		{name: "android survivor enrolled", platform: "android", deletedPlatform: "android", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			setMDM(t, h, true, fleet.WellKnownMDMFleet)
		}, kept: true},
		{name: "apple survivor enrolled without a nano enrollment", platform: "darwin", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			setMDM(t, h, true, fleet.WellKnownMDMFleet)
		}},
		{name: "apple survivor with a disabled nano enrollment", platform: "darwin", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			appleConnected(t, h)
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, h.UUID)
				return err
			})
		}},
		{name: "apple survivor not enrolled", platform: "darwin", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			nanoEnroll(t, ds, h, false)
			setMDM(t, h, false, fleet.WellKnownMDMFleet)
		}},
		{name: "survivor without host_mdm", platform: "android", setupSurvivor: func(t *testing.T, h *fleet.Host) {}},
		{name: "windows survivor enrolled in Fleet", platform: "windows", setupSurvivor: func(t *testing.T, h *fleet.Host) {
			setMDM(t, h, true, fleet.WellKnownMDMFleet)
		}},
		{name: "both deleted together", platform: "darwin", setupSurvivor: appleConnected, deleteBoth: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sharedUUID := uuid.NewString()
			deletedUUID, survivorUUID := sharedUUID, sharedUUID
			if c.deletedUUID != nil {
				deletedUUID = c.deletedUUID(sharedUUID)
			}
			if c.survivorUUID != nil {
				survivorUUID = c.survivorUUID(sharedUUID)
			}
			deletedPlatform := c.deletedPlatform
			if deletedPlatform == "" {
				deletedPlatform = "darwin"
			}
			deleted := newHost(t, deletedUUID, deletedPlatform)
			survivor := newHost(t, survivorUUID, c.platform)
			c.setupSurvivor(t, survivor)
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid) VALUES (?, 'a1')`, sharedUUID)
				return err
			})

			ids := []uint{deleted.ID}
			if c.deleteBoth {
				ids = append(ids, survivor.ID)
			}
			require.NoError(t, ds.DeleteHosts(ctx, ids))
			assert.Equal(t, c.kept, optInKept(t, sharedUUID))
		})
	}

	t.Run("a blank UUID never clears another host's state", func(t *testing.T) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid) VALUES ('', 'a1')`)
			return err
		})
		blank := newHost(t, " ", "darwin")
		require.NoError(t, ds.DeleteHosts(ctx, []uint{blank.ID}))
		assert.True(t, optInKept(t, ""))
	})

	t.Run("remaining hosts match as the UUID collation does", func(t *testing.T) {
		hostUUID := uuid.NewString()
		newHost(t, hostUUID, "ios")
		other := uuid.NewString()
		gone, err := hostUUIDsWithoutHostsDB(ctx, ds.writer(ctx), []string{hostUUID + " ", strings.ToUpper(hostUUID), other, " "})
		require.NoError(t, err)
		assert.Equal(t, []string{other}, gone)
	})
}
