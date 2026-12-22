package mysql

import (
	"context"
	"crypto/md5" //nolint:gosec // (only used for tests)
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

func TestPolicies(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"NewGlobalPolicyLegacy", testPoliciesNewGlobalPolicyLegacy},
		{"NewGlobalPolicyProprietary", testPoliciesNewGlobalPolicyProprietary},
		{"GlobalPolicyPendingScriptsAndInstalls", testGlobalPolicyPendingScriptsAndInstalls},
		{"MembershipViewDeferred", func(t *testing.T, ds *Datastore) { testPoliciesMembershipView(true, t, ds) }},
		{"MembershipViewNotDeferred", func(t *testing.T, ds *Datastore) { testPoliciesMembershipView(false, t, ds) }},
		{"TeamPolicyLegacy", testTeamPolicyLegacy},
		{"TeamPolicyProprietary", testTeamPolicyProprietary},
		{"TeamPolicyPendingScriptsAndInstalls", testTeamPolicyPendingScriptsAndInstalls},
		{"ListMergedTeamPolicies", testListMergedTeamPolicies},
		{"PolicyQueriesForHost", testPolicyQueriesForHost},
		{"PolicyQueriesForHostPlatforms", testPolicyQueriesForHostPlatforms},
		{"PoliciesByID", testPoliciesByID},
		{"TeamPolicyTransfer", testTeamPolicyTransfer},
		{"ApplyPolicySpec", testApplyPolicySpec},
		{"ApplyPolicySpecDefaultType", testApplyPolicySpecDefaultType},
		{"ApplyPolicySpecWithQueryPlatformChanges", testApplyPolicySpecWithQueryPlatformChanges},
		{"Save", testPoliciesSave},
		{"DelUser", testPoliciesDelUser},
		{"FlippingPoliciesForHost", testFlippingPoliciesForHost},
		{"NarrowedMembershipUpsert", testPoliciesNarrowedMembershipUpsert},
		{"PlatformUpdate", testPolicyPlatformUpdate},
		{"CleanupPolicyMembership", testPolicyCleanupPolicyMembership},
		{"DeleteAllPolicyMemberships", testDeleteAllPolicyMemberships},
		{"PolicyViolationDays", testPolicyViolationDays},
		{"IncreasePolicyAutomationIteration", testIncreasePolicyAutomationIteration},
		{"WebhooksAndTicketsPolicies", testWebhooksAndTicketsPolicies},
		{"WebhooksAndTicketsWrites", testWebhooksAndTicketsWrites},
		{"WebhooksAndTicketsByPatchPolicySlug", testWebhooksAndTicketsByPatchPolicySlug},
		{"ListAndCountPoliciesInScope", testListAndCountPoliciesInScope},
		{"OutdatedAutomationBatch", testOutdatedAutomationBatch},
		{"TestListGlobalPoliciesCanPaginate", testListGlobalPoliciesCanPaginate},
		{"TestListTeamPoliciesCanPaginate", testListTeamPoliciesCanPaginate},
		{"TestCountPolicies", testCountPolicies},
		{"TestUpdatePolicyHostCounts", testUpdatePolicyHostCounts},
		{"TestCachedPolicyCountDeletesOnPolicyChange", testCachedPolicyCountDeletesOnPolicyChange},
		{"TestPoliciesListOptions", testPoliciesListOptions},
		{"TestPoliciesPlatformFilter", testPoliciesPlatformFilter},
		{"TestPoliciesNameUnicode", testPoliciesNameUnicode},
		{"TestPoliciesNameEmoji", testPoliciesNameEmoji},
		{"TestPoliciesNameSort", testPoliciesNameSort},
		{"TestGetCalendarPolicies", testGetCalendarPolicies},
		{"GetTeamHostsPolicyMemberships", testGetTeamHostsPolicyMemberships},
		{"GetTeamHostsPolicyMembershipsEmailPriority", testGetTeamHostsPolicyMembershipsEmailPriority},
		{"TestPoliciesNewGlobalPolicyWithInstaller", testNewGlobalPolicyWithInstaller},
		{"TestPoliciesTeamPoliciesWithInstaller", testTeamPoliciesWithInstaller},
		{"TestPoliciesTeamPoliciesWithVPP", testTeamPoliciesWithVPP},
		{"ApplyPolicySpecWithInstallers", testApplyPolicySpecWithInstallers},
		{"ApplyPolicySpecFirstAddedInstaller", testApplyPolicySpecFirstAddedInstaller},
		{"ApplyPolicySpecPinnedInstaller", testApplyPolicySpecPinnedInstaller},
		{"TestPoliciesNewGlobalPolicyWithScript", testNewGlobalPolicyWithScript},
		{"TestPoliciesTeamPoliciesWithScript", testTeamPoliciesWithScript},
		{"TestPoliciesTeamPoliciesWithResendProfile", testTeamPoliciesWithResendProfile},
		{"TestPoliciesApplyPolicySpecsWithResendProfile", testApplyPolicySpecsWithResendProfile},
		{"TestPoliciesApplyPolicySpecsWithScript", testApplyPolicySpecsWithScript},
		{"TestPoliciesResendProfileRejectsFleetManaged", testPoliciesResendProfileRejectsFleetManaged},
		{"TestPoliciesGetPoliciesWithAssociatedProfile", testGetPoliciesWithAssociatedProfile},
		{"TestPoliciesApplyPolicySpecsResendProfileChangeResetsStats", testApplyPolicySpecsResendProfileChangeResetsStats},
		{"TestPoliciesSaveResendProfile", testSavePolicyResendProfile},
		{"TestPoliciesResendProfileAutomationFilter", testResendProfileAutomationFilter},
		{"TeamPoliciesNoTeam", testTeamPoliciesNoTeam},
		{"TestPoliciesBySoftwareTitleID", testPoliciesBySoftwareTitleID},
		{"TestClearAutoInstallPolicyStatusForHost", testClearAutoInstallPolicyStatusForHost},
		{"PolicyLabels", testPolicyLabels},
		{"PolicyLabelsUnknownMembership", testPolicyLabelsUnknownMembership},
		{"PolicyLabelMembershipCleanup", testPolicyLabelMembershipCleanup},
		{"DeletePolicyWithSoftwareActivatesNextActivity", testDeletePolicyWithSoftwareActivatesNextActivity},
		{"DeletePolicyWithScriptActivatesNextActivity", testDeletePolicyWithScriptActivatesNextActivity},
		{"SimultaneousSavePolicy", testSimultaneousSavePolicy},
		{"IsPolicyFailing", testIsPolicyFailing},
		{"ResetAttemptsOnFailingToPassingSync", testResetAttemptsOnFailingToPassingSync},
		{"PolicyModificationResetsAttemptNumber", testPolicyModificationResetsAttemptNumber},
		{"TeamPatchPolicy", testTeamPatchPolicy},
		{"SyncPatchPolicyQueries", testSyncPatchPolicyQueries},
		{"ApplyPolicySpecsDynamicAndPatchSameFMA", testApplyPolicySpecsDynamicAndPatchSameFMA},
		{"ApplyPolicySpecsPatchWhenClosedRejectsPreInstallQuery", testApplyPolicySpecsPatchWhenClosedRejectsPreInstallQuery},
		{"ApplyPolicySpecsNotifyBeforePatchingRejectsWindows", testApplyPolicySpecsNotifyBeforePatchingRejectsWindows},
		{"PatchDeadlineRoundTrip", testPatchDeadlineRoundTrip},
		{"ApplyPolicySpecsRenamePatchPolicyRegression43687", testApplyPolicySpecsRenamePatchPolicyRegression43687},
		{"PoliciesHidden", testPoliciesHidden},
		{"TeamPolicyAutomationFilter", testTeamPolicyAutomationFilter},
		{"BatchedPolicyMembershipCleanup", testBatchedPolicyMembershipCleanup},
		{"BatchedPolicyMembershipCleanupOnPolicyUpdate", testBatchedPolicyMembershipCleanupOnPolicyUpdate},
		{"DeletePoliciesDefersCleanup", testDeletePoliciesDefersCleanup},
		{"CleanupPendingPolicyMembership", testCleanupPendingPolicyMembership},
		{"EditDuringFullCleanup", testEditDuringFullCleanup},
		{"RequestDuringPartialCleanup", testRequestDuringPartialCleanup},
		{"PolicyChangesRequestMembershipCleanup", testPolicyChangesRequestMembershipCleanup},
		{"SavePolicyDoesNotBlockUnrelatedPolicyIngestion", testSavePolicyDoesNotBlockUnrelatedPolicyIngestion},
		{"SavePolicyPartialMembershipCleanup", testSavePolicyPartialMembershipCleanup},
		{"ApplyPolicySpecNoSpuriousStatsReset", testApplyPolicySpecNoSpuriousStatsReset},
		{"ApplyPolicySpecsMembershipCleanupOnlyOnChange", testApplyPolicySpecsMembershipCleanupOnlyOnChange},
		{"ApplyPolicySpecsUnchangedDoesNotLockPolicies", testApplyPolicySpecsUnchangedDoesNotLockPolicies},
		{"ApplyPolicySpecsDoesNotLockScripts", testApplyPolicySpecsDoesNotLockScripts},
		{"ApplyPolicySpecsAppliesChangedFields", testApplyPolicySpecsAppliesChangedFields},
		{"StalePolicyIDsForHost", testStalePolicyIDsForHost},
		{"GetPoliciesForConditionalAccessSQLInjection", testGetPoliciesForConditionalAccess},
		{"RecordPolicyQueryExecutionsDeletedPolicy", testRecordPolicyQueryExecutionsDeletedPolicy},
		{"UpdateHostPolicyCountsDoesNotWaitOnMembershipLocks", testUpdateHostPolicyCountsDoesNotWaitOnMembershipLocks},
		{"RecordPolicyQueryExecutionsStalePolicyIDs", testRecordPolicyQueryExecutionsStalePolicyIDs},
		{"GetHostIssuesLastUpdated", testGetHostIssuesLastUpdated},
		{"ResetPolicy", testResetPolicy},
		{"ResetPolicyForHost", testResetPolicyForHost},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testPoliciesNewGlobalPolicyLegacy(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	q, err := ds.NewQuery(context.Background(), &fleet.Query{
		Name:        "query1",
		Description: "query1 desc",
		Query:       "select 1;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	p, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.NoError(t, err)

	assert.Equal(t, "query1", p.Name)
	assert.Equal(t, "query1 desc", p.Description)
	assert.Equal(t, "select 1;", p.Query)
	require.NotNil(t, p.AuthorID)
	assert.Equal(t, user1.ID, *p.AuthorID)

	q2, err := ds.NewQuery(context.Background(), &fleet.Query{
		Name:        "query2",
		Description: "query2 desc",
		Query:       "select 42;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	_, err = ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q2.Name,
		Query:       q2.Query,
		Description: q2.Description,
	})
	require.NoError(t, err)

	policies, err := ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	assert.Equal(t, q.Name, policies[0].Name)
	assert.Equal(t, q.Query, policies[0].Query)
	assert.Equal(t, q.Description, policies[0].Description)
	assert.Equal(t, q2.Name, policies[1].Name)
	assert.Equal(t, q2.Query, policies[1].Query)
	assert.Equal(t, q2.Description, policies[1].Description)
	require.NotNil(t, policies[1].AuthorID)
	assert.Equal(t, user1.ID, *policies[1].AuthorID)

	// The original query can be removed as the policy owns it's own query.
	require.NoError(t, ds.DeleteQuery(context.Background(), nil, q.Name))

	_, err = ds.DeleteGlobalPolicies(context.Background(), []uint{policies[0].ID, policies[1].ID})
	require.NoError(t, err)

	policies, err = ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 0)
}

func testPoliciesNewGlobalPolicyProprietary(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	ctx := context.Background()
	p, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.NoError(t, err)

	assert.Equal(t, "query1", p.Name)
	assert.Equal(t, "query1 desc", p.Description)
	assert.Equal(t, "select 1;", p.Query)
	require.NotNil(t, p.Resolution)
	assert.Equal(t, "query1 resolution", *p.Resolution)
	require.NotNil(t, p.AuthorID)
	assert.Equal(t, user1.ID, *p.AuthorID)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "query2",
		Query:       "select 2;",
		Description: "query2 desc",
		Resolution:  "query2 resolution",
	})
	require.NoError(t, err)

	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	assert.Equal(t, "query1", policies[0].Name)
	assert.Equal(t, "select 1;", policies[0].Query)
	assert.Equal(t, "query1 desc", policies[0].Description)
	require.NotNil(t, policies[0].Resolution)
	assert.Equal(t, "query1 resolution", *policies[0].Resolution)
	require.NotNil(t, policies[0].AuthorID)
	assert.Equal(t, user1.ID, *policies[0].AuthorID)
	assert.Equal(t, "query2", policies[1].Name)
	assert.Equal(t, "select 2;", policies[1].Query)
	assert.Equal(t, "query2 desc", policies[1].Description)
	require.NotNil(t, policies[1].Resolution)
	assert.Equal(t, "query2 resolution", *policies[1].Resolution)
	require.NotNil(t, policies[1].AuthorID)
	assert.Equal(t, user1.ID, *policies[1].AuthorID)

	// Can't create a global policy with an existing name.
	p3, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 3;",
		Description: "query1 other description",
		Resolution:  "query1 other resolution",
	})
	require.Error(t, err)
	var isExist interface {
		IsExists() bool
	}
	require.True(t, errors.As(err, &isExist) && isExist.IsExists())
	require.Nil(t, p3)

	_, err = ds.DeleteGlobalPolicies(ctx, []uint{policies[0].ID, policies[1].ID})
	require.NoError(t, err)

	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 0)

	// Now the name is available and we can create the global policy.
	p3, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 3;",
		Description: "query1 other description",
		Resolution:  "query1 other resolution",
	})
	require.NoError(t, err)
	assert.Equal(t, "query1", p3.Name)
	assert.Equal(t, "select 3;", p3.Query)
	assert.Equal(t, "query1 other description", p3.Description)
	require.NotNil(t, p3.Resolution)
	assert.Equal(t, "query1 other resolution", *p3.Resolution)
	require.NotNil(t, p3.AuthorID)
	assert.Equal(t, user1.ID, *p3.AuthorID)
}

func testGlobalPolicyPendingScriptsAndInstalls(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())

	// create a new script and associate with global policy
	script, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "script1.sh",
		ScriptContents: "echo",
		TeamID:         nil,
	})
	require.NoError(t, err)
	policy1, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "UPDATE policies SET script_id = ?", script.ID)
		return err
	})
	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)

	// create pending script execution
	_, err = ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         host1.ID,
		ScriptContents: "echo",
		UserID:         &user.ID,
		PolicyID:       &policy1.ID,
		SyncRequest:    true,
		ScriptID:       &script.ID,
	})
	require.NoError(t, err)
	pendingScripts, err := ds.ListPendingHostScriptExecutions(ctx, host1.ID)
	require.NoError(t, err)
	require.Equal(t, 1, len(pendingScripts))

	// delete the policy
	_, err = ds.DeleteGlobalPolicies(ctx, []uint{policy1.ID})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	pendingScripts, err = ds.ListPendingHostScriptExecutions(ctx, host1.ID)
	require.NoError(t, err)
	require.Equal(t, 0, len(pendingScripts))

	// create a new installer and associate with global policy
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	tfr1, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		UninstallScript:   "goodbye",
		InstallerFile:     tfr1,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	policy2, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:        "query2",
		Query:       "select 1;",
		Description: "query2 desc",
		Resolution:  "query2 resolution",
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "UPDATE policies SET software_installer_id = ?", installerID)
		return err
	})
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)

	// create a pending software install request
	_, err = ds.InsertSoftwareInstallRequest(ctx, host2.ID, installerID, fleet.HostSoftwareInstallOptions{PolicyID: &policy2.ID})
	require.NoError(t, err)

	pendingInstalls, err := ds.listUpcomingSoftwareInstalls(ctx, host2.ID, false)
	require.NoError(t, err)
	require.Equal(t, 1, len(pendingInstalls))

	// delete the policy
	_, err = ds.DeleteGlobalPolicies(ctx, []uint{policy2.ID})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	pendingInstalls, err = ds.listUpcomingSoftwareInstalls(ctx, host2.ID, false)
	require.NoError(t, err)
	require.Equal(t, 0, len(pendingInstalls))
}

func testPoliciesListOptions(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	ctx := context.Background()

	_, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "apple",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.NoError(t, err)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "banana",
		Query:       "select 1;",
		Description: "query2 desc",
		Resolution:  "query2 resolution",
	})
	require.NoError(t, err)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "cherry",
		Query:       "select 1;",
		Description: "query3 desc",
		Resolution:  "query3 resolution",
	})
	require.NoError(t, err)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "apple pie",
		Query:       "select 1;",
		Description: "query4 desc",
		Resolution:  "query4 resolution",
	})
	require.NoError(t, err)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "rotten apple",
		Query:       "select 1;",
		Description: "query5 desc",
		Resolution:  "query5 resolution",
	})
	require.NoError(t, err)

	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{MatchQuery: "apple", OrderKey: "name", OrderDirection: fleet.OrderAscending}, "")
	require.NoError(t, err)
	require.Len(t, policies, 3)
	assert.Equal(t, "apple", policies[0].Name)
	assert.Equal(t, "apple pie", policies[1].Name)
	assert.Equal(t, "rotten apple", policies[2].Name)
}

func testPoliciesPlatformFilter(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	ctx := t.Context()

	// Cross-platform policy (empty platform string targets all platforms)
	_, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "cross-platform",
		Query: "select 1;",
	})
	require.NoError(t, err)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:     "macos-only",
		Query:    "select 1;",
		Platform: "darwin",
	})
	require.NoError(t, err)

	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:     "win-linux",
		Query:    "select 1;",
		Platform: "windows,linux",
	})
	require.NoError(t, err)

	// Empty platform = no filter, returns all policies
	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{OrderKey: "name"}, "")
	require.NoError(t, err)
	require.Len(t, policies, 3)

	// darwin matches cross-platform (empty) + macos-only
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{OrderKey: "name"}, "darwin")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	names := []string{policies[0].Name, policies[1].Name}
	assert.ElementsMatch(t, []string{"cross-platform", "macos-only"}, names)

	// windows matches cross-platform + win-linux
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{OrderKey: "name"}, "windows")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	names = []string{policies[0].Name, policies[1].Name}
	assert.ElementsMatch(t, []string{"cross-platform", "win-linux"}, names)

	// linux matches cross-platform + win-linux
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{OrderKey: "name"}, "linux")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	names = []string{policies[0].Name, policies[1].Name}
	assert.ElementsMatch(t, []string{"cross-platform", "win-linux"}, names)

	// chrome matches only cross-platform (no chrome-targeted policies exist)
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{OrderKey: "name"}, "chrome")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, "cross-platform", policies[0].Name)

	// CountPolicies is filtered consistently.
	count, err := ds.CountPolicies(ctx, nil, "", "", "darwin")
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	count, err = ds.CountPolicies(ctx, nil, "", "", "chrome")
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	count, err = ds.CountPolicies(ctx, nil, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 3, count)

	// Test team-scoped list / count with platform.
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	_, err = ds.NewTeamPolicy(ctx, team.ID, &user1.ID, fleet.PolicyPayload{
		Name:     "team-darwin",
		Query:    "select 1;",
		Platform: "darwin",
	})
	require.NoError(t, err)
	_, err = ds.NewTeamPolicy(ctx, team.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "team-all",
		Query: "select 1;",
	})
	require.NoError(t, err)

	// ListMergedTeamPolicies with darwin: team-darwin, team-all, and the 2
	// matching global policies (cross-platform, macos-only)
	merged, err := ds.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{OrderKey: "name"}, "", "darwin")
	require.NoError(t, err)
	require.Len(t, merged, 4)

	// ListTeamPolicies with windows: the team has no darwin-only policy, so
	// we expect team-all (empty platform) + cross-platform + win-linux inherited.
	teamPols, inherited, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{OrderKey: "name"}, fleet.ListOptions{OrderKey: "name"}, "", "windows")
	require.NoError(t, err)
	require.Len(t, teamPols, 1)
	assert.Equal(t, "team-all", teamPols[0].Name)
	require.Len(t, inherited, 2)
	inheritedNames := []string{inherited[0].Name, inherited[1].Name}
	assert.ElementsMatch(t, []string{"cross-platform", "win-linux"}, inheritedNames)

	// CountMergedTeamPolicies with platform filter
	mergedCount, err := ds.CountMergedTeamPolicies(ctx, team.ID, "", "", "darwin")
	require.NoError(t, err)
	assert.Equal(t, 4, mergedCount)
}

func testPoliciesMembershipView(deferred bool, t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("1234"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)

	host2, err := ds.NewHost(ctx, &fleet.Host{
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

	q, err := ds.NewQuery(ctx, &fleet.Query{
		Name:        "query1",
		Description: "query1 desc",
		Query:       "select 1;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	p, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.NoError(t, err)

	assert.Equal(t, "query1", p.Name)
	assert.Equal(t, "select 1;", p.Query)
	assert.Equal(t, "query1 desc", p.Description)
	require.NotNil(t, p.AuthorID)
	assert.Equal(t, user1.ID, *p.AuthorID)

	q2, err := ds.NewQuery(ctx, &fleet.Query{
		Name:        "query2",
		Description: "query2 desc",
		Query:       "select 42;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	p2, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        q2.Name,
		Query:       q2.Query,
		Description: q2.Description,
	})
	require.NoError(t, err)

	assert.Equal(t, "query2", p2.Name)
	assert.Equal(t, "select 42;", p2.Query)
	assert.Equal(t, "query2 desc", p2.Description)
	require.NotNil(t, p2.AuthorID)
	assert.Equal(t, user1.ID, *p2.AuthorID)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host1, map[uint]*bool{p.ID: new(true)}, time.Now(), deferred, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host1, map[uint]*bool{p.ID: new(true)}, time.Now(), deferred, nil)))

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{p.ID: nil}, time.Now(), deferred, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{p.ID: new(false)}, time.Now(), deferred, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{p.ID: new(true)}, time.Now(), deferred, nil)))

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{p2.ID: nil}, time.Now(), deferred, nil)))

	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))

	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 2)

	assert.Equal(t, p.ID, policies[0].ID)
	assert.Equal(t, uint(2), policies[0].PassingHostCount)
	assert.Equal(t, uint(0), policies[0].FailingHostCount)

	assert.Equal(t, p2.ID, policies[1].ID)
	assert.Equal(t, uint(0), policies[1].PassingHostCount)
	assert.Equal(t, uint(0), policies[1].FailingHostCount)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host1, map[uint]*bool{p.ID: new(false)}, time.Now(), deferred, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{p2.ID: new(false)}, time.Now(), deferred, nil)))

	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))

	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 2)

	assert.Equal(t, p.ID, policies[0].ID)
	assert.Equal(t, uint(1), policies[0].PassingHostCount)
	assert.Equal(t, uint(1), policies[0].FailingHostCount)

	assert.Equal(t, p2.ID, policies[1].ID)
	assert.Equal(t, uint(0), policies[1].PassingHostCount)
	assert.Equal(t, uint(1), policies[1].FailingHostCount)

	// Test with pre-computed newlyPassingPolicyIDs (non-nil) to exercise the path where
	// RecordPolicyQueryExecutions skips calling FlippingPoliciesForHost internally.
	// host1 currently has p.ID=failing, so flipping to passing with pre-computed IDs.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(
		ctx, host1, map[uint]*bool{p.ID: new(true)}, time.Now(), deferred, []uint{p.ID},
	)))
	// Also test with an empty (but non-nil) slice, which means "already computed, no newly passing".
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(
		ctx, host2, map[uint]*bool{p2.ID: new(true)}, time.Now(), deferred, []uint{},
	)))

	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	// host1: p now passing again (was failing), host2: p still passing
	assert.Equal(t, p.ID, policies[0].ID)
	assert.Equal(t, uint(2), policies[0].PassingHostCount)
	assert.Equal(t, uint(0), policies[0].FailingHostCount)
	// host2: p2 now passing (was failing)
	assert.Equal(t, p2.ID, policies[1].ID)
	assert.Equal(t, uint(1), policies[1].PassingHostCount)
	assert.Equal(t, uint(0), policies[1].FailingHostCount)

	policy, err := ds.Policy(ctx, policies[0].ID)
	require.NoError(t, err)
	assert.Equal(t, policies[0], policy)

	queries, err := ds.PolicyQueriesForHost(ctx, host1)
	require.NoError(t, err)
	require.Len(t, queries, 2)
	assert.Equal(t, q.Query, queries[fmt.Sprint(q.ID)])
	assert.Equal(t, q2.Query, queries[fmt.Sprint(q2.ID)])

	// create a couple teams and team-specific policies
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	t1pol, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "team1pol",
		Query: "SELECT 1",
	})
	require.NoError(t, err)
	t2pol, err := ds.NewTeamPolicy(ctx, team2.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "team2pol",
		Query: "SELECT 2",
	})
	require.NoError(t, err)
	t2pol2, err := ds.NewTeamPolicy(ctx, team2.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "team2pol2",
		Query: "SELECT 3",
	})
	require.NoError(t, err)

	// create hosts in each team
	host3, err := ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("3"),
		fleet.WithEnrollOsqueryNodeKey("3"),
		fleet.WithEnrollOsqueryTeamID(&team1.ID),
	)
	require.NoError(t, err)
	host4, err := ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("4"),
		fleet.WithEnrollOsqueryNodeKey("4"),
		fleet.WithEnrollOsqueryTeamID(&team2.ID),
	)
	require.NoError(t, err)
	host5, err := ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("5"),
		fleet.WithEnrollOsqueryNodeKey("5"),
		fleet.WithEnrollOsqueryTeamID(&team2.ID),
	)
	require.NoError(t, err)

	// create some policy results
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host3, map[uint]*bool{t1pol.ID: new(true), p.ID: new(true), p2.ID: new(false)}, time.Now(), deferred, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host4, map[uint]*bool{t2pol.ID: new(false), t2pol2.ID: new(true), p.ID: new(false)}, time.Now(), deferred, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host5, map[uint]*bool{t2pol.ID: new(true), t2pol2.ID: new(true), p2.ID: new(true)}, time.Now(), deferred, nil)))

	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))

	t1Pols, t1Inherited, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, t1Pols, 1)
	assert.Equal(t, uint(1), t1Pols[0].PassingHostCount)
	assert.Equal(t, uint(0), t1Pols[0].FailingHostCount)

	require.Len(t, t1Inherited, 2)
	require.Equal(t, p.ID, t1Inherited[0].ID)
	assert.Equal(t, uint(1), t1Inherited[0].PassingHostCount)
	assert.Equal(t, uint(0), t1Inherited[0].FailingHostCount)
	require.Equal(t, p2.ID, t1Inherited[1].ID)
	assert.Equal(t, uint(0), t1Inherited[1].PassingHostCount)
	assert.Equal(t, uint(1), t1Inherited[1].FailingHostCount)

	t2Pols, t2Inherited, err := ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, t2Pols, 2)
	require.Equal(t, t2pol.ID, t2Pols[0].ID)
	assert.Equal(t, uint(1), t2Pols[0].PassingHostCount)
	assert.Equal(t, uint(1), t2Pols[0].FailingHostCount)
	require.Equal(t, t2pol2.ID, t2Pols[1].ID)
	assert.Equal(t, uint(2), t2Pols[1].PassingHostCount)
	assert.Equal(t, uint(0), t2Pols[1].FailingHostCount)

	require.Len(t, t2Inherited, 2)
	require.Equal(t, p.ID, t2Inherited[0].ID)
	assert.Equal(t, uint(0), t2Inherited[0].PassingHostCount)
	assert.Equal(t, uint(1), t2Inherited[0].FailingHostCount)
	require.Equal(t, p2.ID, t2Inherited[1].ID)
	assert.Equal(t, uint(1), t2Inherited[1].PassingHostCount)
	assert.Equal(t, uint(0), t2Inherited[1].FailingHostCount)
}

func testTeamPolicyLegacy(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	q, err := ds.NewQuery(ctx, &fleet.Query{
		Name:        "query1",
		Description: "query1 desc",
		Query:       "select 1;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	q2, err := ds.NewQuery(ctx, &fleet.Query{
		Name:        "query2",
		Description: "query2 desc",
		Query:       "select 1;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)

	prevPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, prevPolicies, 0)

	_, err = ds.NewTeamPolicy(ctx, 99999999, &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
	})
	require.Error(t, err)

	p, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
		Resolution:  "some resolution",
	})
	require.NoError(t, err)

	assert.Equal(t, "query1", p.Name)
	assert.Equal(t, "select 1;", p.Query)
	assert.Equal(t, "query1 desc", p.Description)
	require.NotNil(t, p.AuthorID)
	assert.Equal(t, user1.ID, *p.AuthorID)

	require.NotNil(t, p.Resolution)
	assert.Equal(t, "some resolution", *p.Resolution)

	gpol, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "global_1",
		Query: "SELECT 1",
	})
	require.NoError(t, err)

	globalPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, globalPolicies, 1)

	p2, err := ds.NewTeamPolicy(ctx, team2.ID, &user1.ID, fleet.PolicyPayload{
		Name:        q2.Name,
		Query:       q2.Query,
		Description: q2.Description,
	})
	require.NoError(t, err)

	assert.Equal(t, "query2", p2.Name)
	assert.Equal(t, "select 1;", p2.Query)
	assert.Equal(t, "query2 desc", p2.Description)
	require.NotNil(t, p2.AuthorID)
	assert.Equal(t, user1.ID, *p2.AuthorID)

	teamPolicies, inherited1, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	assert.Equal(t, q.Name, teamPolicies[0].Name)
	assert.Equal(t, q.Query, teamPolicies[0].Query)
	assert.Equal(t, q.Description, teamPolicies[0].Description)
	require.NotNil(t, teamPolicies[0].AuthorID)
	require.Equal(t, user1.ID, *teamPolicies[0].AuthorID)

	require.Len(t, inherited1, 1)
	require.Equal(t, gpol, inherited1[0])

	team2Policies, inherited2, err := ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team2Policies, 1)
	assert.Equal(t, q2.Name, team2Policies[0].Name)
	assert.Equal(t, q2.Query, team2Policies[0].Query)
	assert.Equal(t, q2.Description, team2Policies[0].Description)
	require.NotNil(t, team2Policies[0].AuthorID)
	require.Equal(t, user1.ID, *team2Policies[0].AuthorID)

	require.Len(t, inherited2, 1)
	require.Equal(t, gpol, inherited2[0])

	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{teamPolicies[0].ID})
	require.NoError(t, err)

	teamPolicies, inherited1, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 0)
	require.Len(t, inherited1, 1)
}

func testTeamPolicyProprietary(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	requireLabels := func(t *testing.T, expected []string, actual []fleet.LabelIdent) {
		actualLabels := make([]string, 0, len(actual))
		for _, label := range actual {
			actualLabels = append(actualLabels, label.LabelName)
		}
		require.Equal(t, expected, actualLabels)
	}

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	label1, err := ds.NewLabel(ctx, &fleet.Label{Name: "label1"})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{Name: "label2"})
	require.NoError(t, err)

	gpol, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:             "existing-query-global-1",
		Query:            "select 1;",
		Description:      "query1 desc",
		Resolution:       "query1 resolution",
		LabelsIncludeAny: []string{label1.Name, label2.Name},
	})
	require.NoError(t, err)
	requireLabels(t, []string{label1.Name, label2.Name}, gpol.LabelsIncludeAny)

	// A policy can combine an include scope with an exclude scope; both persist.
	gpol1, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:             "global-query-both-labels",
		Query:            "select 1;",
		Description:      "query1 desc",
		Resolution:       "query1 resolution",
		LabelsIncludeAny: []string{label2.Name},
		LabelsExcludeAny: []string{label1.Name},
	})
	require.NoError(t, err)
	requireLabels(t, []string{label2.Name}, gpol1.LabelsIncludeAny)
	requireLabels(t, []string{label1.Name}, gpol1.LabelsExcludeAny)
	// Remove it so the global-policy count assertions below still hold.
	_, err = ds.DeleteGlobalPolicies(ctx, []uint{gpol1.ID})
	require.NoError(t, err)

	// Cannot create policy with invalid label set
	gpol1, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:             "global-query-invalid-label",
		Query:            "select 1;",
		Description:      "query1 desc",
		Resolution:       "query1 resolution",
		LabelsExcludeAny: []string{"invalid"},
	})
	require.Error(t, err)
	require.Nil(t, gpol1)

	prevPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, prevPolicies, 1)
	requireLabels(t, []string{label1.Name, label2.Name}, prevPolicies[0].LabelsIncludeAny)
	require.Equal(t, gpol, prevPolicies[0])

	// team does not exist
	_, err = ds.NewTeamPolicy(ctx, 99999999, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.Error(t, err)

	p, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                  "query1",
		Query:                 "select 1;",
		Description:           "query1 desc",
		Resolution:            "query1 resolution",
		CalendarEventsEnabled: true,
		LabelsExcludeAny:      []string{label1.Name, label2.Name},
	})
	require.NoError(t, err)

	// Can't create a team policy with same team id and name.
	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "query1",
		Query: "select 1;",
	})
	require.Error(t, err)
	var isExist interface {
		IsExists() bool
	}
	require.True(t, errors.As(err, &isExist) && isExist.IsExists(), err)

	// Can't create a global policy with an existing global name.
	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "existing-query-global-1",
		Query: "select 1;",
	})
	require.Error(t, err)
	require.True(t, errors.As(err, &isExist) && isExist.IsExists(), err)

	assert.Equal(t, "query1", p.Name)
	assert.Equal(t, "select 1;", p.Query)
	assert.Equal(t, "query1 desc", p.Description)
	require.NotNil(t, p.Resolution)
	assert.Equal(t, "query1 resolution", *p.Resolution)
	require.NotNil(t, p.AuthorID)
	assert.Equal(t, user1.ID, *p.AuthorID)
	assert.True(t, p.CalendarEventsEnabled)
	requireLabels(t, []string{label1.Name, label2.Name}, p.LabelsExcludeAny)

	globalPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, globalPolicies, len(prevPolicies))

	p2, err := ds.NewTeamPolicy(ctx, team2.ID, &user1.ID, fleet.PolicyPayload{
		Name:        "query2",
		Query:       "select 2;",
		Description: "query2 desc",
		Resolution:  "query2 resolution",
	})
	require.NoError(t, err)

	assert.Equal(t, "query2", p2.Name)
	assert.Equal(t, "select 2;", p2.Query)
	assert.Equal(t, "query2 desc", p2.Description)
	require.NotNil(t, p2.Resolution)
	assert.Equal(t, "query2 resolution", *p2.Resolution)
	require.NotNil(t, p2.AuthorID)
	assert.Equal(t, user1.ID, *p2.AuthorID)

	teamPolicies, inherited1, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	assert.Equal(t, "query1", teamPolicies[0].Name)
	assert.Equal(t, "select 1;", teamPolicies[0].Query)
	assert.Equal(t, "query1 desc", teamPolicies[0].Description)
	require.NotNil(t, teamPolicies[0].Resolution)
	assert.Equal(t, "query1 resolution", *teamPolicies[0].Resolution)
	require.NotNil(t, teamPolicies[0].AuthorID)
	require.Equal(t, user1.ID, *teamPolicies[0].AuthorID)
	requireLabels(t, []string{label1.Name, label2.Name}, teamPolicies[0].LabelsExcludeAny)

	require.Len(t, inherited1, 1)
	require.Equal(t, gpol, inherited1[0])

	team2Policies, inherited2, err := ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team2Policies, 1)
	assert.Equal(t, "query2", team2Policies[0].Name)
	assert.Equal(t, "select 2;", team2Policies[0].Query)
	assert.Equal(t, "query2 desc", team2Policies[0].Description)
	require.NotNil(t, team2Policies[0].Resolution)
	assert.Equal(t, "query2 resolution", *team2Policies[0].Resolution)
	require.NotNil(t, team2Policies[0].AuthorID)
	require.Equal(t, user1.ID, *team2Policies[0].AuthorID)

	require.Len(t, inherited2, 1)
	require.Equal(t, gpol, inherited2[0])

	// Can't create a policy with the same name on the same team.
	p3, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 2;",
		Description: "query2 other description",
		Resolution:  "query2 other resolution",
	})
	require.Error(t, err)
	require.Nil(t, p3)

	// A policy can combine an include scope with an exclude scope; both persist
	// and round-trip from the DB.
	pCombined, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:             "query-combined",
		Query:            "select 2;",
		Description:      "combined description",
		Resolution:       "combined resolution",
		LabelsIncludeAny: []string{label2.Name},
		LabelsExcludeAny: []string{label1.Name},
	})
	require.NoError(t, err)
	requireLabels(t, []string{label2.Name}, pCombined.LabelsIncludeAny)
	requireLabels(t, []string{label1.Name}, pCombined.LabelsExcludeAny)
	pCombinedReloaded, err := ds.Policy(ctx, pCombined.ID)
	require.NoError(t, err)
	requireLabels(t, []string{label2.Name}, pCombinedReloaded.LabelsIncludeAny)
	requireLabels(t, []string{label1.Name}, pCombinedReloaded.LabelsExcludeAny)
	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{pCombined.ID})
	require.NoError(t, err)

	// The datastore guard (updatePolicyLabelsTx) rejects invalid scope
	// combinations even when a caller skips PolicyPayload.Verify: two include
	// scopes is not allowed.
	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:             "query-two-include-scopes",
		Query:            "select 2;",
		LabelsIncludeAny: []string{label2.Name},
		LabelsIncludeAll: []string{label1.Name},
	})
	require.ErrorIs(t, err, fleet.ErrPolicyConflictingIncludeLabels)

	// Can create a policy with include_all labels.
	pIncludeAll, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:             "query-include-all",
		Query:            "select 1;",
		Description:      "include_all desc",
		Resolution:       "include_all resolution",
		LabelsIncludeAll: []string{label1.Name, label2.Name},
	})
	require.NoError(t, err)
	require.NotNil(t, pIncludeAll)
	requireLabels(t, []string{label1.Name, label2.Name}, pIncludeAll.LabelsIncludeAll)
	require.Empty(t, pIncludeAll.LabelsIncludeAny)
	require.Empty(t, pIncludeAll.LabelsExcludeAny)

	// Reading the policy back round-trips include_all from the DB.
	pReloaded, err := ds.Policy(ctx, pIncludeAll.ID)
	require.NoError(t, err)
	requireLabels(t, []string{label1.Name, label2.Name}, pReloaded.LabelsIncludeAll)
	require.Empty(t, pReloaded.LabelsIncludeAny)
	require.Empty(t, pReloaded.LabelsExcludeAny)

	// A policy can combine include_all with exclude_all; both persist and
	// round-trip, exercising the exclude_all encoding (exclude=1, require_all=1).
	pExclAll, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:             "query-include-all-exclude-all",
		Query:            "select 1;",
		LabelsIncludeAll: []string{label1.Name},
		LabelsExcludeAll: []string{label2.Name},
	})
	require.NoError(t, err)
	requireLabels(t, []string{label1.Name}, pExclAll.LabelsIncludeAll)
	requireLabels(t, []string{label2.Name}, pExclAll.LabelsExcludeAll)
	pExclAllReloaded, err := ds.Policy(ctx, pExclAll.ID)
	require.NoError(t, err)
	requireLabels(t, []string{label1.Name}, pExclAllReloaded.LabelsIncludeAll)
	requireLabels(t, []string{label2.Name}, pExclAllReloaded.LabelsExcludeAll)
	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{pExclAll.ID})
	require.NoError(t, err)

	// Cleanup the include_all policy so later assertions on team1 policy counts hold.
	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{pIncludeAll.ID})
	require.NoError(t, err)

	// Can't create a policy with a non-existant label
	p3, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:             "query-nolabel",
		Query:            "select 2;",
		Description:      "query2 other description",
		Resolution:       "query2 other resolution",
		LabelsExcludeAny: []string{"invalid"},
	})
	require.Error(t, err)
	require.Nil(t, p3)

	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{teamPolicies[0].ID})
	require.NoError(t, err)

	teamPolicies, inherited1, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 0)
	require.Len(t, inherited1, 1)
	require.Equal(t, gpol, inherited1[0])

	// Now the name is available and we can create the policy in the team.
	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 2;",
		Description: "query2 other description",
		Resolution:  "query2 other resolution",
	})
	require.NoError(t, err)

	teamPolicies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	assert.Equal(t, "query1", teamPolicies[0].Name)
	assert.Equal(t, "select 2;", teamPolicies[0].Query)
	assert.Equal(t, "query2 other description", teamPolicies[0].Description)
	require.NotNil(t, teamPolicies[0].Resolution)
	assert.Equal(t, "query2 other resolution", *teamPolicies[0].Resolution)
	require.NotNil(t, team2Policies[0].AuthorID)
	require.Equal(t, user1.ID, *team2Policies[0].AuthorID)
}

func testTeamPolicyPendingScriptsAndInstalls(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// create a script and associate it with a team policy
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	host1 := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())

	script, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "script1.sh",
		ScriptContents: "echo",
		TeamID:         &team1.ID,
	})
	require.NoError(t, err)
	policy1, err := ds.NewTeamPolicy(ctx, team1.ID, nil, fleet.PolicyPayload{
		Name:        "team1",
		Query:       "select 1;",
		Description: "description",
		Resolution:  "resolution",
		ScriptID:    &script.ID,
	})
	require.NoError(t, err)

	// create pending script execution
	_, err = ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         host1.ID,
		ScriptContents: "echo",
		UserID:         &user.ID,
		PolicyID:       &policy1.ID,
		SyncRequest:    true,
		ScriptID:       &script.ID,
	})
	require.NoError(t, err)
	pendingScripts, err := ds.ListPendingHostScriptExecutions(ctx, host1.ID)
	require.NoError(t, err)
	require.Equal(t, 1, len(pendingScripts))

	// delete the policy
	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{policy1.ID})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	pendingScripts, err = ds.ListPendingHostScriptExecutions(ctx, host1.ID)
	require.NoError(t, err)
	require.Equal(t, 0, len(pendingScripts))

	// create a software install and associate it with a team policy
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	host2 := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	tfr1, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		UninstallScript:   "goodbye",
		InstallerFile:     tfr1,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user.ID,
		TeamID:            &team2.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	policy2, err := ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
		Name:                "team2",
		Query:               "select 1;",
		Description:         "description2",
		Resolution:          "resolution2",
		SoftwareInstallerID: &installerID,
	})
	require.NoError(t, err)
	// create a pending software install request
	_, err = ds.InsertSoftwareInstallRequest(ctx, host2.ID, installerID, fleet.HostSoftwareInstallOptions{PolicyID: &policy2.ID})
	require.NoError(t, err)

	pendingInstalls, err := ds.listUpcomingSoftwareInstalls(ctx, host2.ID, false)
	require.NoError(t, err)
	require.Equal(t, 1, len(pendingInstalls))

	// delete the policy
	_, err = ds.DeleteTeamPolicies(ctx, team2.ID, []uint{policy2.ID})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	pendingInstalls, err = ds.listUpcomingSoftwareInstalls(ctx, host2.ID, false)
	require.NoError(t, err)
	require.Equal(t, 0, len(pendingInstalls))
}

func testListMergedTeamPolicies(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	gpol, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
		Name:        "query1 global",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.NoError(t, err)

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	team1policy, err := ds.NewTeamPolicy(ctx, team1.ID, nil, fleet.PolicyPayload{
		Name:        "query2 team1",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	team2policy, err := ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
		Name:        "query3 team2",
		Query:       "select 2;",
		Description: "query2 desc",
		Resolution:  "query2 resolution",
	})
	require.NoError(t, err)

	// Test list options affect both global and team policies
	merged, err := ds.ListMergedTeamPolicies(ctx, team1.ID, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderDescending,
	}, "", "")
	require.NoError(t, err)

	require.Len(t, merged, 2)
	assert.Equal(t, team1policy.ID, merged[0].ID)
	assert.Equal(t, gpol.ID, merged[1].ID)

	// Test filter
	merged, err = ds.ListMergedTeamPolicies(ctx, team1.ID, fleet.ListOptions{
		MatchQuery: "query1",
	}, "", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, gpol.ID, merged[0].ID)

	merged, err = ds.ListMergedTeamPolicies(ctx, team1.ID, fleet.ListOptions{
		MatchQuery: "query2",
	}, "", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, team1policy.ID, merged[0].ID)

	// Test HostPolicyCounts

	// Global Host
	host, err := ds.NewHost(context.Background(),
		&fleet.Host{OsqueryHostID: ptr.String("host1"), NodeKey: ptr.String(fmt.Sprint("host1", 1)), TeamID: nil})
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{gpol.ID: new(true)}, time.Now(), false, nil)
	require.NoError(t, err)

	err = ds.UpdateHostPolicyCounts(context.Background())
	require.NoError(t, err)

	// team 1 shows no host counts
	merged, err = ds.ListMergedTeamPolicies(ctx, team1.ID, fleet.ListOptions{
		OrderKey: "name",
	}, "", "")
	require.NoError(t, err)
	require.Len(t, merged, 2)
	assert.Equal(t, gpol.ID, merged[0].ID)
	assert.Equal(t, uint(0), merged[0].PassingHostCount)
	assert.Equal(t, uint(0), merged[0].FailingHostCount)
	assert.Equal(t, team1policy.ID, merged[1].ID)
	assert.Equal(t, uint(0), merged[1].PassingHostCount)
	assert.Equal(t, uint(0), merged[1].FailingHostCount)

	// move host to team1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host.ID}))
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{team1policy.ID: new(true)}, time.Now(), false, nil)
	require.NoError(t, err)

	err = ds.UpdateHostPolicyCounts(context.Background())
	require.NoError(t, err)

	// team 1 shows host counts
	merged, err = ds.ListMergedTeamPolicies(ctx, team1.ID, fleet.ListOptions{
		OrderKey: "name",
	}, "", "")
	require.NoError(t, err)
	require.Len(t, merged, 2)
	assert.Equal(t, gpol.ID, merged[0].ID)
	assert.Equal(t, uint(1), merged[0].PassingHostCount)
	assert.Equal(t, uint(0), merged[0].FailingHostCount)
	assert.Equal(t, team1policy.ID, merged[1].ID)
	assert.Equal(t, uint(1), merged[1].PassingHostCount)
	assert.Equal(t, uint(0), merged[1].FailingHostCount)

	// team2 shows no host counts
	merged, err = ds.ListMergedTeamPolicies(ctx, team2.ID, fleet.ListOptions{
		OrderKey: "name",
	}, "", "")
	require.NoError(t, err)
	require.Len(t, merged, 2)
	assert.Equal(t, gpol.ID, merged[0].ID)
	assert.Equal(t, uint(0), merged[0].PassingHostCount)
	assert.Equal(t, uint(0), merged[0].FailingHostCount)
	assert.Equal(t, team2policy.ID, merged[1].ID)
	assert.Equal(t, uint(0), merged[1].PassingHostCount)
	assert.Equal(t, uint(0), merged[1].FailingHostCount)
}

func newTestHostWithPlatform(t *testing.T, ds *Datastore, hostname, platform string, teamID *uint) *fleet.Host {
	nodeKey, err := server.GenerateRandomText(32)
	require.NoError(t, err)
	host, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:   ptr.String(uuid.NewString()),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &nodeKey,
		UUID:            uuid.NewString(),
		Hostname:        hostname,
		Platform:        platform,
		OSVersion:       "15.4.1",
		ComputerName:    hostname,
	})
	require.NoError(t, err)
	if teamID != nil {
		err := ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(teamID, []uint{host.ID}))
		require.NoError(t, err)
		host, err = ds.Host(context.Background(), host.ID)
		require.NoError(t, err)
	}
	return host
}

func newTestPolicy(t *testing.T, ds *Datastore, user *fleet.User, name, platforms string, teamID *uint) *fleet.Policy {
	query := fmt.Sprintf("select %s;", name)
	if teamID == nil {
		gp, err := ds.NewGlobalPolicy(context.Background(), &user.ID, fleet.PolicyPayload{
			Name:     name,
			Query:    query,
			Platform: platforms,
		})
		require.NoError(t, err)
		return gp
	}
	tp, err := ds.NewTeamPolicy(context.Background(), *teamID, &user.ID, fleet.PolicyPayload{
		Name:     name,
		Query:    query,
		Platform: platforms,
	})
	require.NoError(t, err)
	return tp
}

type expectedPolicyResults struct {
	policyQueries map[string]string
	hostPolicies  []*fleet.HostPolicy
}

func expectedPolicyQueries(policies ...*fleet.Policy) expectedPolicyResults {
	queries := make(map[string]string)
	for _, policy := range policies {
		queries[fmt.Sprint(policy.ID)] = policy.Query
	}
	hostPolicies := make([]*fleet.HostPolicy, len(policies))
	for i := range policies {
		hostPolicies[i] = &fleet.HostPolicy{
			PolicyData: policies[i].PolicyData,
		}
	}
	return expectedPolicyResults{
		policyQueries: queries,
		hostPolicies:  hostPolicies,
	}
}

func testPolicyQueriesForHostPlatforms(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	// Global hosts:
	var global *uint
	host1GlobalUbuntu := newTestHostWithPlatform(t, ds, "host1_global_ubuntu", "ubuntu", global)
	host2GlobalDarwin := newTestHostWithPlatform(t, ds, "host2_global_darwin", "darwin", global)
	host3GlobalWindows := newTestHostWithPlatform(t, ds, "host3_global_windows", "windows", global)
	host4GlobalEmpty := newTestHostWithPlatform(t, ds, "host4_global_empty_platform", "", global)

	// team1 hosts:
	host1t1Rhel := newTestHostWithPlatform(t, ds, "host1_team1_ubuntu", "rhel", &team1.ID)
	host2t1Darwin := newTestHostWithPlatform(t, ds, "host2_team1_darwin", "darwin", &team1.ID)
	host3t1Windows := newTestHostWithPlatform(t, ds, "host3_team1_windows", "windows", &team1.ID)
	host4t1Empty := newTestHostWithPlatform(t, ds, "host4_team1_empty_platform", "", &team1.ID)

	// team2 hosts
	host1t2Debian := newTestHostWithPlatform(t, ds, "host1_team2_ubuntu", "debian", &team2.ID)
	host2t2Darwin := newTestHostWithPlatform(t, ds, "host2_team2_darwin", "darwin", &team2.ID)
	host3t2Windows := newTestHostWithPlatform(t, ds, "host3_team2_windows", "windows", &team2.ID)
	host4t2Empty := newTestHostWithPlatform(t, ds, "host4_team2_empty_platform", "", &team2.ID)

	// Global policies:
	policy1GlobalLinuxDarwin := newTestPolicy(t, ds, user1, "policy1_global_linux_darwin", "linux,darwin", global)
	policy2GlobalWindows := newTestPolicy(t, ds, user1, "policy2_global_windows", "windows", global)
	policy3GlobalAll := newTestPolicy(t, ds, user1, "policy3_global_all", "", global)

	// Team1 policies:
	policy1t1Darwin := newTestPolicy(t, ds, user1, "policy1_team1_darwin", "darwin", &team1.ID)
	policy2t1Windows := newTestPolicy(t, ds, user1, "policy2_team1_windows", "windows", &team1.ID)
	policy3t1All := newTestPolicy(t, ds, user1, "policy3_team1_all", "", &team1.ID)

	// Team2 policies:
	policy1t2LinuxDarwin := newTestPolicy(t, ds, user1, "policy1_team2_linux_darwin", "linux,darwin", &team2.ID)
	policy2t2Windows := newTestPolicy(t, ds, user1, "policy2_team2_windows", "windows", &team2.ID)
	policy3t2All1 := newTestPolicy(t, ds, user1, "policy3_team2_all1", "linux,darwin,windows", &team2.ID)
	policy4t2All2 := newTestPolicy(t, ds, user1, "policy4_team2_all2", "", &team2.ID)

	for _, tc := range []struct {
		host             *fleet.Host
		expectedPolicies expectedPolicyResults
	}{
		{
			host: host1GlobalUbuntu,
			expectedPolicies: expectedPolicyQueries(
				policy1GlobalLinuxDarwin,
				policy3GlobalAll,
			),
		},
		{
			host: host2GlobalDarwin,
			expectedPolicies: expectedPolicyQueries(
				policy1GlobalLinuxDarwin,
				policy3GlobalAll,
			),
		},
		{
			host: host3GlobalWindows,
			expectedPolicies: expectedPolicyQueries(
				policy2GlobalWindows,
				policy3GlobalAll,
			),
		},
		{
			host: host4GlobalEmpty,
			expectedPolicies: expectedPolicyQueries(
				policy3GlobalAll,
			),
		},
		{
			host: host1t1Rhel,
			expectedPolicies: expectedPolicyQueries(
				policy1GlobalLinuxDarwin,
				policy3GlobalAll,

				policy3t1All,
			),
		},
		{
			host: host2t1Darwin,
			expectedPolicies: expectedPolicyQueries(
				policy1GlobalLinuxDarwin,
				policy3GlobalAll,

				policy3t1All,
				policy1t1Darwin,
			),
		},
		{
			host: host3t1Windows,
			expectedPolicies: expectedPolicyQueries(
				policy2GlobalWindows,
				policy3GlobalAll,

				policy3t1All,
				policy2t1Windows,
			),
		},
		{
			host: host4t1Empty,
			expectedPolicies: expectedPolicyQueries(
				policy3GlobalAll,

				policy3t1All,
			),
		},
		{
			host: host1t2Debian,
			expectedPolicies: expectedPolicyQueries(
				policy1GlobalLinuxDarwin,
				policy3GlobalAll,

				policy1t2LinuxDarwin,
				policy3t2All1,
				policy4t2All2,
			),
		},
		{
			host: host2t2Darwin,
			expectedPolicies: expectedPolicyQueries(
				policy1GlobalLinuxDarwin,
				policy3GlobalAll,

				policy1t2LinuxDarwin,
				policy3t2All1,
				policy4t2All2,
			),
		},
		{
			host: host3t2Windows,
			expectedPolicies: expectedPolicyQueries(
				policy2GlobalWindows,
				policy3GlobalAll,

				policy2t2Windows,
				policy3t2All1,
				policy4t2All2,
			),
		},
		{
			host: host4t2Empty,
			expectedPolicies: expectedPolicyQueries(
				policy3GlobalAll,

				policy4t2All2,
			),
		},
	} {
		t.Run(tc.host.Hostname, func(t *testing.T) {
			// PolicyQueriesForHost is the endpoint used by osquery agents when they check in.
			queries, err := ds.PolicyQueriesForHost(context.Background(), tc.host)
			require.NoError(t, err)
			require.Equal(t, tc.expectedPolicies.policyQueries, queries)
			// ListPoliciesForHost is the endpoint used by fleet UI/API clients.
			hostPolicies, err := ds.ListPoliciesForHost(context.Background(), tc.host)
			require.NoError(t, err)
			sort.Slice(hostPolicies, func(i, j int) bool {
				return hostPolicies[i].ID < hostPolicies[j].ID
			})
			sort.Slice(tc.expectedPolicies.hostPolicies, func(i, j int) bool {
				return tc.expectedPolicies.hostPolicies[i].ID < tc.expectedPolicies.hostPolicies[j].ID
			})
			require.Equal(t, tc.expectedPolicies.hostPolicies, hostPolicies)
		})
	}
}

func testPolicyQueriesForHost(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	host1, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:   ptr.String("1234"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)

	require.NoError(t, ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID})))
	host1, err = ds.Host(context.Background(), host1.ID)
	require.NoError(t, err)

	host2, err := ds.NewHost(context.Background(), &fleet.Host{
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

	q, err := ds.NewQuery(context.Background(), &fleet.Query{
		Name:        "query1",
		Description: "query1 desc",
		Query:       "select 1;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	gp, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Name:        q.Name,
		Query:       q.Query,
		Description: q.Description,
		Resolution:  "some gp resolution",
	})
	require.NoError(t, err)

	q2, err := ds.NewQuery(context.Background(), &fleet.Query{
		Name:        "query2",
		Description: "query2 desc",
		Query:       "select 42;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	tp, err := ds.NewTeamPolicy(context.Background(), team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                     q2.Name,
		Query:                    q2.Query,
		Description:              q2.Description,
		Resolution:               "some other gp resolution",
		ConditionalAccessEnabled: true,
	})
	require.NoError(t, err)

	queries, err := ds.PolicyQueriesForHost(context.Background(), host1)
	require.NoError(t, err)
	require.Len(t, queries, 2)
	assert.Equal(t, q.Query, queries[fmt.Sprint(q.ID)])
	assert.Equal(t, q2.Query, queries[fmt.Sprint(q2.ID)])

	queries, err = ds.PolicyQueriesForHost(context.Background(), host2)
	require.NoError(t, err)
	require.Len(t, queries, 1)
	assert.Equal(t, q.Query, queries[fmt.Sprint(q.ID)])

	// Team policy ran with failing result.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), host1, map[uint]*bool{tp.ID: new(false), gp.ID: nil}, time.Now(), false, nil)))

	policies, err := ds.ListPoliciesForHost(context.Background(), host1)
	require.NoError(t, err)
	require.Len(t, policies, 2)

	checkGlobaPolicy := func(policy *fleet.HostPolicy) {
		assert.Equal(t, "query1", policy.Name)
		assert.Equal(t, "select 1;", policy.Query)
		assert.Equal(t, "query1 desc", policy.Description)
		require.NotNil(t, policy.AuthorID)
		assert.Equal(t, user1.ID, *policy.AuthorID)
		assert.Equal(t, "Alice", policy.AuthorName)
		assert.Equal(t, "alice@example.com", policy.AuthorEmail)
		assert.NotNil(t, policy.Resolution)
		assert.Equal(t, "some gp resolution", *policy.Resolution)
		assert.False(t, policy.ConditionalAccessEnabled)
	}

	// Failing policy is listed first.
	assert.Equal(t, "fail", policies[0].Response)
	assert.Equal(t, "query2", policies[0].Name)
	assert.Equal(t, "select 42;", policies[0].Query)
	assert.Equal(t, "query2 desc", policies[0].Description)
	require.NotNil(t, policies[0].AuthorID)
	assert.Equal(t, user1.ID, *policies[0].AuthorID)
	assert.Equal(t, "Alice", policies[0].AuthorName)
	assert.Equal(t, "alice@example.com", policies[0].AuthorEmail)
	assert.NotNil(t, policies[0].Resolution)
	assert.Equal(t, "some other gp resolution", *policies[0].Resolution)
	assert.True(t, policies[0].ConditionalAccessEnabled)

	checkGlobaPolicy(policies[1])
	assert.Equal(t, "", policies[1].Response)

	policies, err = ds.ListPoliciesForHost(context.Background(), host2)
	require.NoError(t, err)
	require.Len(t, policies, 1)

	checkGlobaPolicy(policies[0])
	assert.Equal(t, "", policies[0].Response)

	// Global policy ran with passing result.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), host2, map[uint]*bool{gp.ID: new(true)}, time.Now(), false, nil)))

	policies, err = ds.ListPoliciesForHost(context.Background(), host2)
	require.NoError(t, err)
	require.Len(t, policies, 1)

	checkGlobaPolicy(policies[0])

	assert.Equal(t, "pass", policies[0].Response)

	// Manually insert a global policy with null resolution.
	res, err := ds.writer(context.Background()).ExecContext(
		context.Background(),
		fmt.Sprintf(`INSERT INTO policies (name, query, description, checksum) VALUES (?, ?, ?, %s)`, policiesChecksumComputedColumn()),
		q.Name+"2", q.Query, q.Description+"2",
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	require.NoError(t,
		errOnly(ds.RecordPolicyQueryExecutions(context.Background(), host2, map[uint]*bool{uint(id): nil}, //nolint:gosec // dismiss G115
			time.Now(), false, nil)))

	policies, err = ds.ListPoliciesForHost(context.Background(), host2)
	require.NoError(t, err)
	require.Len(t, policies, 2)

	// Global policy with null resolution is listed first, followed by passing policy.
	assert.Equal(t, "query1 desc2", policies[0].Description)
	assert.NotNil(t, policies[0].Resolution)
	assert.Empty(t, *policies[0].Resolution)

	assert.NotNil(t, policies[1].Resolution)
	assert.Equal(t, "some gp resolution", *policies[1].Resolution)
}

func testPoliciesByID(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	policy1 := newTestPolicy(t, ds, user1, "policy1", "darwin", nil)
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	policy2 := newTestPolicy(t, ds, user1, "policy2", "darwin", &team1.ID)
	host1 := newTestHostWithPlatform(t, ds, "host1", "darwin", nil)

	// Associate an installer to policy2
	installer, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	policy2.SoftwareInstallerID = ptr.Uint(installerID)
	err = ds.SavePolicy(context.Background(), policy2, false, false)
	require.NoError(t, err)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), host1, map[uint]*bool{policy1.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, ds.UpdateHostPolicyCounts(context.Background()))

	policiesByID, err := ds.PoliciesByID(context.Background(), []uint{1, 2})
	require.NoError(t, err)
	assert.Equal(t, len(policiesByID), 2)
	assert.Equal(t, policiesByID[1].ID, policy1.ID)
	assert.Equal(t, policiesByID[1].Name, policy1.Name)
	assert.Nil(t, policiesByID[1].SoftwareInstallerID)
	assert.Equal(t, uint(1), policiesByID[1].PassingHostCount)
	assert.Equal(t, policiesByID[2].ID, uint(2))
	assert.Equal(t, policiesByID[2].Name, "policy2")
	assert.NotNil(t, policiesByID[2].SoftwareInstallerID)
	assert.Equal(t, uint(1), *policiesByID[2].SoftwareInstallerID)

	_, err = ds.PoliciesByID(context.Background(), []uint{1, 2, 3})
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
}

func testTeamPolicyTransfer(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "team1"})
	require.NoError(t, err)

	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "team2"})
	require.NoError(t, err)

	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("1234"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("1"),
		UUID:            "1",
		Hostname:        "foo.local",
	})
	require.NoError(t, err)
	host2, err := ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("2"),
		fleet.WithEnrollOsqueryNodeKey("2"),
		fleet.WithEnrollOsqueryTeamID(&team1.ID),
	)
	require.NoError(t, err)

	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host1.ID})))
	host1, err = ds.Host(ctx, host1.ID)
	require.NoError(t, err)

	tq, err := ds.NewQuery(ctx, &fleet.Query{
		Name:        "query1",
		Description: "query1 desc",
		Query:       "select 1;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	team1Policy, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        tq.Name,
		Query:       tq.Query,
		Description: tq.Description,
	})
	require.NoError(t, err)

	gq, err := ds.NewQuery(ctx, &fleet.Query{
		Name:        "query2",
		Description: "query2 desc",
		Query:       "select 2;",
		Saved:       true,
		Logging:     fleet.LoggingSnapshot,
	})
	require.NoError(t, err)
	globalPolicy, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        gq.Name,
		Query:       gq.Query,
		Description: gq.Description,
	})
	require.NoError(t, err)

	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host1, map[uint]*bool{team1Policy.ID: new(false), globalPolicy.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host1, map[uint]*bool{team1Policy.ID: new(true), globalPolicy.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{team1Policy.ID: new(false), globalPolicy.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{team1Policy.ID: new(true), globalPolicy.ID: new(true)}, time.Now(), false, nil)))

	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))

	checkPassingCount := func(tm1, tm1Inherited, tm2Inherited, global uint) {
		t.Helper()
		require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
		policies, inherited, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
		require.NoError(t, err)
		require.Len(t, policies, 1)
		assert.Equal(t, tm1, policies[0].PassingHostCount)
		require.Len(t, inherited, 1)
		assert.Equal(t, tm1Inherited, inherited[0].PassingHostCount)

		policies, inherited, err = ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
		require.NoError(t, err)
		require.Len(t, policies, 0) // team 2 has no policies of its own
		require.Len(t, inherited, 1)
		assert.Equal(t, tm2Inherited, inherited[0].PassingHostCount)

		policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
		require.NoError(t, err)
		require.Len(t, policies, 1)
		assert.Equal(t, global, policies[0].PassingHostCount)
	}

	// both hosts belong to team1 and pass the team and the global policy
	checkPassingCount(2, 2, 0, 2)

	// team policies are removed when AddHostsToTeam is called
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(ptr.Uint(team2.ID), []uint{host1.ID})))
	// host2 passes tm1 and the global (so team1's inherited too), host1 passes the team2's inherited and the global
	checkPassingCount(1, 1, 1, 2)

	// all host policies are removed when a host is enrolled in the same team
	_, err = ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("2"),
		fleet.WithEnrollOsqueryNodeKey("2"),
		fleet.WithEnrollOsqueryTeamID(&team1.ID),
	)
	require.NoError(t, err)
	checkPassingCount(0, 0, 1, 1)

	// all host policies are removed on re-enroll even when the enroll secret
	// belongs to a different team — but team_id stays put (orbit/osquery
	// re-enrollment no longer changes a host's team).
	_, err = ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("2"),
		fleet.WithEnrollOsqueryNodeKey("2"),
		fleet.WithEnrollOsqueryTeamID(&team2.ID),
	)
	require.NoError(t, err)
	// host1 is in team2, host2 stays in team1 (sticky)
	checkPassingCount(0, 0, 1, 1)

	// Re-record policy executions for host2; host2 is still in team1.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{team1Policy.ID: new(true), globalPolicy.ID: new(true)}, time.Now(), false, nil)))
	checkPassingCount(1, 1, 1, 2)

	// all host policies are removed when a host is re-enrolled. The host's
	// team_id is unchanged even though the re-enroll specifies no team.
	_, err = ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("2"),
		fleet.WithEnrollOsqueryNodeKey("2"),
	)
	require.NoError(t, err)
	checkPassingCount(0, 0, 1, 1)
}

func testApplyPolicySpec(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "User1", "user1@example.com", true)
	ctx := context.Background()
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	unicode, _ := strconv.Unquote(`"\uAC00"`)         // 가
	unicodeEq, _ := strconv.Unquote(`"\u1100\u1161"`) // ᄀ + ᅡ

	// Add a user-defined label
	fooLabel, err := ds.NewLabel(
		context.Background(),
		&fleet.Label{
			Name:                "Foo",
			Query:               "select 1",
			LabelType:           fleet.LabelTypeRegular,
			LabelMembershipType: fleet.LabelMembershipTypeManual,
		},
	)
	require.NoError(t, err)

	barLabel, err := ds.NewLabel(
		context.Background(),
		&fleet.Label{
			Name:                "Bar",
			Query:               "select 1",
			LabelType:           fleet.LabelTypeRegular,
			LabelMembershipType: fleet.LabelMembershipTypeManual,
		},
	)
	require.NoError(t, err)

	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:             "query1" + unicodeEq,
			Query:            "select 1;",
			Description:      "query1 desc",
			Resolution:       "some resolution",
			Team:             "",
			Platform:         "",
			LabelsIncludeAny: []string{fooLabel.Name},
			Type:             fleet.PolicyTypeDynamic,
		},
		{
			Name:                  "query2",
			Query:                 "select 2;",
			Description:           "query2 desc",
			Resolution:            "some other resolution",
			Team:                  "team1",
			Platform:              "darwin",
			CalendarEventsEnabled: true,
			LabelsExcludeAny:      []string{barLabel.Name},
			Type:                  fleet.PolicyTypeDynamic,
		},
		{
			Name:        "query3",
			Query:       "select 3;",
			Description: "query3 desc",
			Resolution:  "some other good resolution",
			Team:        "team1",
			Platform:    "windows,linux",
			Type:        fleet.PolicyTypeDynamic,
		},
		{
			Name:        "query4",
			Query:       "select 4;",
			Description: "query4 desc",
			Resolution:  "some other good resolution 2",
			Team:        fleet.DisplayNameNoTeam,
			Platform:    "",
			Type:        fleet.PolicyTypeDynamic,
		},
	}))

	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, "query1"+unicode, policies[0].Name)
	assert.Equal(t, "select 1;", policies[0].Query)
	assert.Equal(t, "query1 desc", policies[0].Description)
	require.NotNil(t, policies[0].AuthorID)
	assert.Equal(t, user1.ID, *policies[0].AuthorID)
	require.NotNil(t, policies[0].Resolution)
	assert.Equal(t, "some resolution", *policies[0].Resolution)
	assert.Equal(t, "", policies[0].Platform)
	assert.Equal(t, []fleet.LabelIdent{{
		LabelName: fooLabel.Name,
		LabelID:   fooLabel.ID,
	}}, policies[0].LabelsIncludeAny)
	assert.Equal(t, policies[0].Type, fleet.PolicyTypeDynamic)

	teamPolicies, _, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 2)
	assert.Equal(t, "query2", teamPolicies[0].Name)
	assert.Equal(t, "select 2;", teamPolicies[0].Query)
	assert.Equal(t, "query2 desc", teamPolicies[0].Description)
	require.NotNil(t, teamPolicies[0].AuthorID)
	assert.Equal(t, user1.ID, *teamPolicies[0].AuthorID)
	require.NotNil(t, teamPolicies[0].Resolution)
	assert.Equal(t, "some other resolution", *teamPolicies[0].Resolution)
	assert.Equal(t, "darwin", teamPolicies[0].Platform)
	assert.True(t, teamPolicies[0].CalendarEventsEnabled)
	assert.Equal(t, []fleet.LabelIdent{{
		LabelName: barLabel.Name,
		LabelID:   barLabel.ID,
	}}, teamPolicies[0].LabelsExcludeAny)

	assert.Equal(t, "query3", teamPolicies[1].Name)
	assert.Equal(t, "select 3;", teamPolicies[1].Query)
	assert.Equal(t, "query3 desc", teamPolicies[1].Description)
	require.NotNil(t, teamPolicies[1].AuthorID)
	assert.Equal(t, user1.ID, *teamPolicies[1].AuthorID)
	require.NotNil(t, teamPolicies[1].Resolution)
	assert.Equal(t, "some other good resolution", *teamPolicies[1].Resolution)
	assert.Equal(t, "windows,linux", teamPolicies[1].Platform)
	assert.False(t, teamPolicies[1].CalendarEventsEnabled)

	noTeamPolicies, _, err := ds.ListTeamPolicies(ctx, fleet.PolicyNoTeamID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, noTeamPolicies, 1)
	assert.Equal(t, "query4", noTeamPolicies[0].Name)
	assert.Equal(t, "select 4;", noTeamPolicies[0].Query)
	assert.Equal(t, "query4 desc", noTeamPolicies[0].Description)
	require.NotNil(t, noTeamPolicies[0].AuthorID)
	assert.Equal(t, user1.ID, *noTeamPolicies[0].AuthorID)
	require.NotNil(t, noTeamPolicies[0].Resolution)
	assert.Equal(t, "some other good resolution 2", *noTeamPolicies[0].Resolution)
	assert.Equal(t, "", noTeamPolicies[0].Platform)
	assert.False(t, noTeamPolicies[0].CalendarEventsEnabled)
	assert.NotNil(t, noTeamPolicies[0].TeamID)
	assert.Zero(t, *noTeamPolicies[0].TeamID)

	// Make sure apply is idempotent
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:             "query1" + unicode,
			Query:            "select 1;",
			Description:      "query1 desc",
			Resolution:       "some resolution",
			Team:             "",
			Platform:         "",
			LabelsIncludeAny: []string{fooLabel.Name},
			Type:             fleet.PolicyTypeDynamic,
		},
		{
			Name:                  "query2",
			Query:                 "select 2;",
			Description:           "query2 desc",
			Resolution:            "some other resolution",
			Team:                  "team1",
			Platform:              "darwin",
			CalendarEventsEnabled: true,
			LabelsExcludeAny:      []string{barLabel.Name},
			Type:                  fleet.PolicyTypeDynamic,
		},
		{
			Name:        "query3",
			Query:       "select 3;",
			Description: "query3 desc",
			Resolution:  "some other good resolution",
			Team:        "team1",
			Platform:    "windows,linux",
			Type:        fleet.PolicyTypeDynamic,
		},
		{
			Name:        "query4",
			Query:       "select 4;",
			Description: "query4 desc",
			Resolution:  "some other good resolution 2",
			Team:        fleet.DisplayNameNoTeam,
			Platform:    "",
			Type:        fleet.PolicyTypeDynamic,
		},
	}))

	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	teamPolicies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 2)
	noTeamPolicies, _, err = ds.ListTeamPolicies(ctx, fleet.PolicyNoTeamID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, noTeamPolicies, 1)

	// Test policy updating.
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:             "query1" + unicodeEq,
			Query:            "select 1 from updated;",
			Description:      "query1 desc updated",
			Resolution:       "some resolution updated",
			Team:             "", // No error, team did not change
			Platform:         "",
			LabelsExcludeAny: []string{fooLabel.Name, barLabel.Name},
			Type:             fleet.PolicyTypeDynamic,
		},
		{
			Name:                  "query2",
			Query:                 "select 2 from updated;",
			Description:           "query2 desc updated",
			Resolution:            "some other resolution updated",
			Team:                  "team1", // No error, team did not change
			Platform:              "windows",
			CalendarEventsEnabled: false,
			Type:                  fleet.PolicyTypeDynamic,
		},
	}))
	policies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)

	assert.Equal(t, "query1"+unicode, policies[0].Name)
	assert.Equal(t, "select 1 from updated;", policies[0].Query)
	assert.Equal(t, "query1 desc updated", policies[0].Description)
	require.NotNil(t, policies[0].AuthorID)
	assert.Equal(t, user1.ID, *policies[0].AuthorID)
	require.NotNil(t, policies[0].Resolution)
	assert.Equal(t, "some resolution updated", *policies[0].Resolution)
	assert.Equal(t, "", policies[0].Platform)
	assert.False(t, policies[0].CalendarEventsEnabled)
	assert.Contains(t, policies[0].LabelsExcludeAny, fleet.LabelIdent{
		LabelName: fooLabel.Name,
		LabelID:   fooLabel.ID,
	})
	assert.Contains(t, policies[0].LabelsExcludeAny, fleet.LabelIdent{
		LabelName: barLabel.Name,
		LabelID:   barLabel.ID,
	})

	teamPolicies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 2)

	assert.Equal(t, "query2", teamPolicies[0].Name)
	assert.Equal(t, "select 2 from updated;", teamPolicies[0].Query)
	assert.Equal(t, "query2 desc updated", teamPolicies[0].Description)
	require.NotNil(t, teamPolicies[0].AuthorID)
	assert.Equal(t, user1.ID, *teamPolicies[0].AuthorID)
	assert.Equal(t, team1.ID, *teamPolicies[0].TeamID)
	require.NotNil(t, teamPolicies[0].Resolution)
	assert.Equal(t, "some other resolution updated", *teamPolicies[0].Resolution)
	assert.Equal(t, "windows", teamPolicies[0].Platform)
	assert.Nil(t, teamPolicies[0].LabelsIncludeAny)
	assert.Nil(t, teamPolicies[0].LabelsExcludeAny)

	// Creating the same policy for a different team is allowed.
	require.NoError(
		t, ds.ApplyPolicySpecs(
			ctx, user1.ID, []*fleet.PolicySpec{
				{
					Name:        "query1" + unicode,
					Query:       "select 1 from updated again;",
					Description: "query1 desc updated again",
					Resolution:  "some resolution updated again",
					Team:        "team1",
					Platform:    "",
					Type:        fleet.PolicyTypeDynamic,
				},
			}))
}

func updatePolicyFailureCountsForHosts(ctx context.Context, ds *Datastore, hosts []*fleet.Host) ([]*fleet.Host, error) {
	if len(hosts) == 0 {
		return hosts, nil
	}

	// Get policy failure counts for each host
	hostIDs := make([]uint, 0, len(hosts))

	for _, host := range hosts {
		hostIDs = append(hostIDs, host.ID)
	}

	query, args, err := sqlx.In(
		`
		SELECT
			pm.host_id,
			COUNT(*) AS failing_policy_count
		FROM
			policy_membership pm
		WHERE
			pm.passes = 0 AND
			pm.host_id IN (?)
		GROUP BY
			pm.host_id
	`, hostIDs,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build policy failure count query")
	}

	var policyFailureCounts []struct {
		HostID             uint   `db:"host_id"`
		FailingPolicyCount uint64 `db:"failing_policy_count"`
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &policyFailureCounts, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get policy failure counts for hosts")
	}

	// Map policy failure counts to hosts
	hostIDToPolicyFailureCounts := make(map[uint]uint64)
	for _, policyFailureCount := range policyFailureCounts {
		hostIDToPolicyFailureCounts[policyFailureCount.HostID] = policyFailureCount.FailingPolicyCount
	}

	for _, host := range hosts {
		host.TotalIssuesCount = hostIDToPolicyFailureCounts[host.ID]
		host.FailingPoliciesCount = hostIDToPolicyFailureCounts[host.ID]
	}

	return hosts, nil
}

func testApplyPolicySpecDefaultType(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "User1", "user1@example.com", true)
	ctx := context.Background()

	// Apply a policy spec with an empty Type (simulates omitting "type" from JSON).
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:  "no-type-policy",
			Query: "SELECT 1;",
			Type:  "", // omitted
		},
	}))

	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, "no-type-policy", policies[0].Name)
	assert.Equal(t, fleet.PolicyTypeDynamic, policies[0].Type)
}

func testApplyPolicySpecWithQueryPlatformChanges(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	unicode, _ := strconv.Unquote(`"\uAC00"`)         // 가
	unicodeEq, _ := strconv.Unquote(`"\u1100\u1161"`) // ᄀ + ᅡ

	user1 := test.NewUser(t, ds, "User1", "user1@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1" + unicode})
	require.NoError(t, err)

	globalNames := []string{"global query1" + unicode, "global query2" + unicode, "global query3" + unicode}
	teamNames := []string{"team query1", "team query2", "team query3"}
	require.NoError(
		t, ds.ApplyPolicySpecs(
			ctx, user1.ID, []*fleet.PolicySpec{
				{
					Name:     globalNames[0],
					Query:    "select 1;",
					Team:     "",
					Platform: "",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     globalNames[1],
					Query:    "select 2;",
					Team:     "",
					Platform: "darwin",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     globalNames[2],
					Query:    "select 3;",
					Team:     "",
					Platform: "darwin,linux",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     teamNames[0],
					Query:    "select 1;",
					Team:     "team1" + unicode,
					Platform: "",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     teamNames[1],
					Query:    "select 2;",
					Team:     "team1" + unicode,
					Platform: "darwin",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     teamNames[2],
					Query:    "select 3;",
					Team:     "team1" + unicodeEq,
					Platform: "darwin,linux",
					Type:     fleet.PolicyTypeDynamic,
				},
			},
		),
	)

	// create hosts with different platforms, for that team
	const hostWin, hostMac, hostDeb, hostLin = 0, 1, 2, 3
	platforms := []string{"windows", "darwin", "debian", "linux"}
	teamHosts := make([]*fleet.Host, len(platforms))
	for i, pl := range platforms {
		id := fmt.Sprintf("%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), i)
		h, err := ds.NewHost(
			ctx, &fleet.Host{
				OsqueryHostID:   &id,
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        time.Now(),
				NodeKey:         &id,
				UUID:            id,
				Hostname:        id,
				Platform:        pl,
				TeamID:          ptr.Uint(team1.ID),
			},
		)
		require.NoError(t, err)
		teamHosts[i] = h
	}

	// create hosts with different platforms, without team
	globalHosts := make([]*fleet.Host, len(platforms))
	for i, pl := range platforms {
		id := fmt.Sprintf("g%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), i)
		h, err := ds.NewHost(
			ctx, &fleet.Host{
				OsqueryHostID:   &id,
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        time.Now(),
				NodeKey:         &id,
				UUID:            id,
				Hostname:        id,
				Platform:        pl,
			},
		)
		require.NoError(t, err)
		globalHosts[i] = h
	}

	// load the global policies
	gPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, gPolicies, 3)
	// load the team policies
	tPolicies, _, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tPolicies, 3)

	// index the policies by name for easier access in the rest of the test
	polsByName := make(map[string]*fleet.Policy, len(gPolicies)+len(tPolicies))
	globalPolsByName := make(map[string]*fleet.Policy, len(gPolicies))
	for _, pol := range tPolicies {
		polsByName[pol.Name] = pol
	}
	for _, pol := range gPolicies {
		globalPolsByName[pol.Name] = pol
		polsByName[pol.Name] = pol
	}

	// record some results for each policy
	// Note: we are adding results to hosts that shouldn't have results, based on their platform.
	for _, h := range teamHosts {
		res := make(map[uint]*bool, len(polsByName))
		for _, pol := range polsByName {
			res[pol.ID] = ptr.Bool(false)
		}
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}
	for _, h := range globalHosts {
		res := make(map[uint]*bool, len(globalPolsByName))
		for _, pol := range globalPolsByName {
			res[pol.ID] = ptr.Bool(false)
		}
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}
	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)

	// Update host failure counts and ensure they are correct
	teamHosts, err = updatePolicyFailureCountsForHosts(ctx, ds, teamHosts)
	require.NoError(t, err)
	assert.Equal(t, uint64(6), teamHosts[hostWin].FailingPoliciesCount)
	assert.Equal(t, uint64(6), teamHosts[hostMac].FailingPoliciesCount)
	assert.Equal(t, uint64(6), teamHosts[hostDeb].FailingPoliciesCount)
	assert.Equal(t, uint64(6), teamHosts[hostLin].FailingPoliciesCount)
	globalHosts, err = updatePolicyFailureCountsForHosts(ctx, ds, globalHosts)
	require.NoError(t, err)
	assert.Equal(t, uint64(3), globalHosts[hostWin].FailingPoliciesCount)
	assert.Equal(t, uint64(3), globalHosts[hostMac].FailingPoliciesCount)
	assert.Equal(t, uint64(3), globalHosts[hostDeb].FailingPoliciesCount)
	assert.Equal(t, uint64(3), globalHosts[hostLin].FailingPoliciesCount)

	// Ensure policy passing and failing counts are correct
	gPolicies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, gPolicies, 3)
	tPolicies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tPolicies, 3)

	for _, pol := range gPolicies {
		polsByName[pol.Name] = pol
	}
	for _, pol := range tPolicies {
		polsByName[pol.Name] = pol
	}
	assert.Equal(t, uint(8), polsByName[globalNames[0]].FailingHostCount)
	assert.Equal(t, uint(8), polsByName[globalNames[1]].FailingHostCount)
	assert.Equal(t, uint(8), polsByName[globalNames[2]].FailingHostCount)
	assert.Equal(t, uint(4), polsByName[teamNames[0]].FailingHostCount)
	assert.Equal(t, uint(4), polsByName[teamNames[1]].FailingHostCount)
	assert.Equal(t, uint(4), polsByName[teamNames[2]].FailingHostCount)

	// Update policies
	require.NoError(
		t, ds.ApplyPolicySpecs(
			ctx, user1.ID, []*fleet.PolicySpec{
				{
					Name:        globalNames[0],
					Query:       "select 1;",
					Team:        "",
					Platform:    "",
					Description: "updated", // update description
					Type:        fleet.PolicyTypeDynamic,
				},
				{
					Name:     globalNames[1],
					Query:    "select 2 updated;", // update query
					Team:     "",
					Platform: "darwin",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     globalNames[2],
					Query:    "select 3;",
					Team:     "",
					Platform: "darwin", // update platform
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     "new global query",
					Query:    "select 4;",
					Team:     "",
					Platform: "",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     teamNames[0],
					Query:    "select 1;",
					Team:     "team1" + unicode,
					Platform: "linux", // update platform
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:                  teamNames[1],
					Query:                 "select 2;",
					Team:                  "team1" + unicode,
					Platform:              "darwin",
					CalendarEventsEnabled: true, // update calendar events
					Type:                  fleet.PolicyTypeDynamic,
				},
				{
					Name:     teamNames[2],
					Query:    "select 3 updated;", // update query
					Team:     "team1" + unicodeEq,
					Platform: "darwin,linux",
					Type:     fleet.PolicyTypeDynamic,
				},
				{
					Name:     "new team query",
					Query:    "select 4;",
					Team:     "team1" + unicode,
					Platform: "",
					Type:     fleet.PolicyTypeDynamic,
				},
			},
		),
	)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Update host failure counts and ensure they are correct
	teamHosts, err = updatePolicyFailureCountsForHosts(ctx, ds, teamHosts)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), teamHosts[hostWin].FailingPoliciesCount) // kept result from globalNames[0]
	assert.Equal(t, uint64(3), teamHosts[hostMac].FailingPoliciesCount)
	assert.Equal(t, uint64(2), teamHosts[hostDeb].FailingPoliciesCount)
	assert.Equal(t, uint64(2), teamHosts[hostLin].FailingPoliciesCount)
	globalHosts, err = updatePolicyFailureCountsForHosts(ctx, ds, globalHosts)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), globalHosts[hostWin].FailingPoliciesCount)
	assert.Equal(t, uint64(2), globalHosts[hostMac].FailingPoliciesCount)
	assert.Equal(t, uint64(1), globalHosts[hostDeb].FailingPoliciesCount)
	assert.Equal(t, uint64(1), globalHosts[hostLin].FailingPoliciesCount)

	// Ensure policy passing and failing counts are correct
	gPolicies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, gPolicies, 4)
	tPolicies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tPolicies, 4)

	for _, pol := range gPolicies {
		polsByName[pol.Name] = pol
	}
	for _, pol := range tPolicies {
		polsByName[pol.Name] = pol
	}
	// The partial cleanups refreshed their policies' counts; the full ones leave them to the aggregation.
	for _, want := range []struct {
		name          string
		failing       uint
		countsCleared bool
	}{
		{globalNames[0], 8, false},
		{globalNames[1], 0, true},  // updated query
		{globalNames[2], 2, false}, // updated platform
		{teamNames[0], 2, false},   // updated platform
		{teamNames[1], 1, false},   // updated calendar events
		{teamNames[2], 0, true},    // updated query
	} {
		pol := polsByName[want.name]
		require.NotNil(t, pol, want.name)
		assert.Equal(t, want.failing, pol.FailingHostCount, want.name)
		assert.Equal(t, want.countsCleared, pol.HostCountUpdatedAt == nil, want.name)
	}

	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)
	gPolicies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, gPolicies, 4)
	tPolicies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tPolicies, 4)

	for _, pol := range gPolicies {
		polsByName[pol.Name] = pol
	}
	for _, pol := range tPolicies {
		polsByName[pol.Name] = pol
	}
	assert.Equal(t, uint(8), polsByName[globalNames[0]].FailingHostCount) // platform is "" -- no change
	assert.Equal(t, uint(0), polsByName[globalNames[1]].FailingHostCount) // updated query
	assert.Equal(t, uint(2), polsByName[globalNames[2]].FailingHostCount) // updated platform
	assert.Equal(t, uint(2), polsByName[teamNames[0]].FailingHostCount)   // updated platform
	assert.Equal(t, uint(1), polsByName[teamNames[1]].FailingHostCount)   // platform is "darwin" -- no change
	assert.Equal(t, uint(0), polsByName[teamNames[2]].FailingHostCount)   // updated query
}

func testPoliciesSave(t *testing.T, ds *Datastore) {
	requireLabels := func(t *testing.T, expected []string, actual []fleet.LabelIdent) {
		actualLabels := make([]string, 0, len(actual))
		for _, label := range actual {
			actualLabels = append(actualLabels, label.LabelName)
		}
		require.Equal(t, expected, actualLabels)
	}

	user1 := test.NewUser(t, ds, "User1", "user1@example.com", true)
	ctx := context.Background()
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	label1, err := ds.NewLabel(ctx, &fleet.Label{Name: "label1"})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{Name: "label2"})
	require.NoError(t, err)

	err = ds.SavePolicy(ctx, &fleet.Policy{
		PolicyData: fleet.PolicyData{
			ID:    99999999,
			Name:  "non-existent query",
			Query: "select 1;",
		},
	}, false, false,
	)
	require.Error(t, err)
	var nfe *common_mysql.NotFoundError
	require.True(t, errors.As(err, &nfe))

	payload := fleet.PolicyPayload{
		Name:             "global query",
		Query:            "select 1;",
		Description:      "global query desc",
		Resolution:       "global query resolution",
		LabelsIncludeAny: []string{label1.Name, label2.Name},
		// TODO also find out where policies get selected and add the logic for checking labels
	}
	gp, err := ds.NewGlobalPolicy(ctx, &user1.ID, payload)
	require.NoError(t, err)
	require.Equal(t, gp.Name, payload.Name)
	require.Equal(t, gp.Query, payload.Query)
	require.Equal(t, gp.Description, payload.Description)
	require.Equal(t, *gp.Resolution, payload.Resolution)
	require.Equal(t, gp.Critical, payload.Critical)
	requireLabels(t, []string{label1.Name, label2.Name}, gp.LabelsIncludeAny)

	computeChecksum := func(policy fleet.Policy) string {
		h := md5.New() //nolint:gosec // (only used for tests)
		// Compute the same way as DB does.
		teamStr := ""
		if policy.TeamID != nil {
			teamStr = fmt.Sprint(*policy.TeamID)
		}
		cols := []string{teamStr, policy.Name}
		_, _ = fmt.Fprint(h, strings.Join(cols, "\x00"))
		checksum := h.Sum(nil)
		return hex.EncodeToString(checksum)
	}

	var globalChecksum []uint8
	err = ds.writer(context.Background()).Get(&globalChecksum, `SELECT checksum FROM policies WHERE id = ?`, gp.ID)
	require.NoError(t, err)
	assert.Equal(t, computeChecksum(*gp), hex.EncodeToString(globalChecksum))

	payload = fleet.PolicyPayload{
		Name:                  "team1 query",
		Query:                 "select 2;",
		Description:           "team1 query desc",
		Resolution:            "team1 query resolution",
		Critical:              true,
		CalendarEventsEnabled: true,
		LabelsExcludeAny:      []string{label1.Name, label2.Name},
	}
	tp1, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, payload)
	require.NoError(t, err)
	require.Equal(t, tp1.Name, payload.Name)
	require.Equal(t, tp1.Query, payload.Query)
	require.Equal(t, tp1.Description, payload.Description)
	require.Equal(t, *tp1.Resolution, payload.Resolution)
	require.Equal(t, tp1.Critical, payload.Critical)
	assert.Equal(t, tp1.CalendarEventsEnabled, payload.CalendarEventsEnabled)
	requireLabels(t, []string{label1.Name, label2.Name}, tp1.LabelsExcludeAny)
	var teamChecksum []uint8
	err = ds.writer(context.Background()).Get(&teamChecksum, `SELECT checksum FROM policies WHERE id = ?`, tp1.ID)
	require.NoError(t, err)
	assert.Equal(t, computeChecksum(*tp1), hex.EncodeToString(teamChecksum))

	// Change name only of a global query.
	gp2 := *gp
	gp2.Name = "global query updated"
	gp2.Critical = true
	// Swap labels include to labels exclude
	gp2.LabelsExcludeAny = gp2.LabelsIncludeAny
	gp2.LabelsIncludeAny = nil
	err = ds.SavePolicy(ctx, &gp2, false, false)
	require.NoError(t, err)
	gp, err = ds.Policy(ctx, gp.ID)
	require.NoError(t, err)
	require.Empty(t, gp.LabelsIncludeAny)
	requireLabels(t, []string{label1.Name, label2.Name}, gp.LabelsExcludeAny)
	gp2.UpdateCreateTimestamps = gp.UpdateCreateTimestamps
	require.Equal(t, &gp2, gp)
	var globalChecksum2 []uint8
	err = ds.writer(context.Background()).Get(&globalChecksum2, `SELECT checksum FROM policies WHERE id = ?`, gp.ID)
	require.NoError(t, err)
	assert.NotEqual(t, globalChecksum, globalChecksum2, "Checksum should be different since policy name changed")
	assert.Equal(t, computeChecksum(*gp), hex.EncodeToString(globalChecksum2))

	// A policy can be saved with both an include and an exclude scope; both persist.
	gp2.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: label1.Name}}
	gp2.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: label2.Name}}
	err = ds.SavePolicy(ctx, &gp2, false, false)
	require.NoError(t, err)
	gpCombined, err := ds.Policy(ctx, gp.ID)
	require.NoError(t, err)
	requireLabels(t, []string{label2.Name}, gpCombined.LabelsIncludeAny)
	requireLabels(t, []string{label1.Name}, gpCombined.LabelsExcludeAny)

	// Restore the exclude-only scope so the remaining assertions are unaffected.
	gp2.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	gp2.LabelsIncludeAny = nil
	err = ds.SavePolicy(ctx, &gp2, false, false)
	require.NoError(t, err)

	// Change name, query, description and resolution of a team policy.
	tp2 := *tp1
	tp2.Name = "team1 query updated"
	tp2.Query = "select 12;"
	tp2.Description = "team1 query desc updated"
	tp2.Resolution = ptr.String("team1 query resolution updated")
	tp2.Critical = false
	tp2.CalendarEventsEnabled = false
	// Swap labels include and exclude
	tp2.LabelsIncludeAny = tp2.LabelsExcludeAny
	tp2.LabelsExcludeAny = nil
	err = ds.SavePolicy(ctx, &tp2, true, true)
	require.NoError(t, err)
	tp1, err = ds.Policy(ctx, tp1.ID)
	require.Empty(t, tp1.LabelsExcludeAny)
	requireLabels(t, []string{label1.Name, label2.Name}, tp1.LabelsIncludeAny)
	tp2.UpdateCreateTimestamps = tp1.UpdateCreateTimestamps
	require.NoError(t, err)
	require.Equal(t, tp1, &tp2)
	var teamChecksum2 []uint8
	err = ds.writer(context.Background()).Get(&teamChecksum2, `SELECT checksum FROM policies WHERE id = ?`, tp1.ID)
	require.NoError(t, err)
	assert.NotEqual(t, teamChecksum, teamChecksum2, "Checksum should be different since policy name changed")
	assert.Equal(t, computeChecksum(*tp1), hex.EncodeToString(teamChecksum2))

	loadMembershipStmt, args, err := sqlx.In(`SELECT policy_id, host_id FROM policy_membership WHERE policy_id = ?`, tp2.ID)
	require.NoError(t, err)

	type polHostIDs struct {
		PolicyID uint `db:"policy_id"`
		HostID   uint `db:"host_id"`
	}
	var rows []polHostIDs
	err = ds.writer(context.Background()).SelectContext(context.Background(), &rows, loadMembershipStmt, args...)
	require.NoError(t, err)
	require.Len(t, rows, 0)
}

func testCachedPolicyCountDeletesOnPolicyChange(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "team1"})
	require.NoError(t, err)

	teamHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("test-1"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("test-1"),
		UUID:            "test-1",
		Hostname:        "foo.local",
		Platform:        "windows",
	})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{teamHost.ID})))

	globalHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("test-2"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("test-2"),
		UUID:            "test-2",
		Hostname:        "foo.local",
		Platform:        "windows",
	})
	require.NoError(t, err)

	globalPolicy, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "global query",
		Query:       "select 1;",
		Description: "global query desc",
		Resolution:  "global query resolution",
	})
	require.NoError(t, err)

	teamPolicy, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        "team query",
		Query:       "select 1;",
		Description: "team query desc",
		Resolution:  "team query resolution",
	})
	require.NoError(t, err)

	// teamHost and globalHost fail all policies
	require.NoError(
		t, errOnly(ds.RecordPolicyQueryExecutions(
			ctx, teamHost, map[uint]*bool{globalPolicy.ID: new(false), globalPolicy.ID: new(false)}, time.Now(), false, nil,
		)),
	)
	require.NoError(
		t, errOnly(ds.RecordPolicyQueryExecutions(
			ctx, teamHost, map[uint]*bool{teamPolicy.ID: new(false), teamPolicy.ID: new(false)}, time.Now(), false, nil,
		)),
	)
	require.NoError(
		t, errOnly(ds.RecordPolicyQueryExecutions(
			ctx, globalHost, map[uint]*bool{globalPolicy.ID: new(false), globalPolicy.ID: new(false)}, time.Now(), false, nil,
		)),
	)

	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)

	globalPolicy, err = ds.Policy(ctx, globalPolicy.ID)
	require.NoError(t, err)
	assert.Equal(t, uint(2), globalPolicy.FailingHostCount)
	teamPolicies, inheritedPolicies, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	require.Len(t, inheritedPolicies, 1)
	assert.Equal(t, uint(1), teamPolicies[0].FailingHostCount)
	assert.Equal(t, uint(1), inheritedPolicies[0].FailingHostCount)

	var count uint64
	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count > 0"))
	assert.Equal(t, uint64(2), count)
	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count = 2"))
	assert.Equal(t, uint64(1), count)

	// Update the global policy sql to trigger a cache invalidation
	err = ds.SavePolicy(ctx, globalPolicy, true, true)
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	globalPolicy, err = ds.Policy(ctx, globalPolicy.ID)
	require.NoError(t, err)
	assert.Equal(t, uint(0), globalPolicy.FailingHostCount)
	teamPolicies, inheritedPolicies, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	require.Len(t, inheritedPolicies, 1)
	assert.Equal(t, uint(1), teamPolicies[0].FailingHostCount)
	assert.Equal(t, uint(0), inheritedPolicies[0].FailingHostCount)
	// Only the team host now has issues
	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count > 0"))
	assert.Equal(t, uint64(1), count)
	require.NoError(
		t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count = 1 AND host_id = ?", teamHost.ID),
	)
	assert.Equal(t, uint64(1), count)

	// Update the team policy platform to trigger a cache invalidation
	err = ds.SavePolicy(ctx, teamPolicy, false, true)
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	teamPolicies, inheritedPolicies, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	require.Len(t, inheritedPolicies, 1)
	// The partial cleanup refreshed the counts from the results the windows host still has.
	assert.Equal(t, uint(1), teamPolicies[0].FailingHostCount)
	assert.Equal(t, uint(0), inheritedPolicies[0].FailingHostCount)
}

func testPoliciesDelUser(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "User1", "user1@example.com", true)
	user2 := test.NewUser(t, ds, "User2", "user2@example.com", true)
	ctx := context.Background()
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	gp, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "global query",
		Query:       "select 1;",
		Description: "global query desc",
		Resolution:  "global query resolution",
	})
	require.NoError(t, err)
	tp, err := ds.NewTeamPolicy(ctx, team1.ID, &user2.ID, fleet.PolicyPayload{
		Name:        "team1 query",
		Query:       "select 2;",
		Description: "team1 query desc",
		Resolution:  "team1 query resolution",
	})
	require.NoError(t, err)

	err = ds.DeleteUser(ctx, user1.ID)
	require.NoError(t, err)
	err = ds.DeleteUser(ctx, user2.ID)
	require.NoError(t, err)

	tp, err = ds.Policy(ctx, tp.ID)
	require.NoError(t, err)
	assert.Nil(t, tp.AuthorID)
	assert.Equal(t, "<deleted>", tp.AuthorName)
	assert.Empty(t, tp.AuthorEmail)

	gp, err = ds.Policy(ctx, gp.ID)
	require.NoError(t, err)
	assert.Nil(t, gp.AuthorID)
	assert.Equal(t, "<deleted>", gp.AuthorName)
	assert.Empty(t, gp.AuthorEmail)
}

func testFlippingPoliciesForHost(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	ctx := context.Background()
	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("test-1"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("test-1"),
		UUID:            "test-1",
		Hostname:        "foo.local",
		Platform:        "windows",
	})
	require.NoError(t, err)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	p1, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "policy1",
		Query: "select 41;",
	})
	require.NoError(t, err)
	p2, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy2",
		Query: "select 42;",
	})
	require.NoError(t, err)
	// Create some unused policy.
	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "policy3",
		Query: "select 43;",
	})
	require.NoError(t, err)
	pfailed, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy_failed",
		Query: "select * from unexistent_table;",
	})
	require.NoError(t, err)
	p4, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy_failed_to_run_then_pass",
		Query: "select 42;",
	})
	require.NoError(t, err)
	p5, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy_failed_to_run_then_fail",
		Query: "select 42;",
	})
	require.NoError(t, err)

	// Unknown policies will be considered their first execution.
	newFailing, newPassing, err := ds.FlippingPoliciesForHost(ctx, host1.ID, map[uint]*bool{
		99997: nil, // considered as didn't run.
		99998: ptr.Bool(false),
		99999: ptr.Bool(true),
	})
	require.NoError(t, err)
	sort.Slice(newFailing, func(i, j int) bool {
		return newFailing[i] < newFailing[j]
	})
	require.Equal(t, []uint{99998}, newFailing)
	require.Empty(t, newPassing) // because this would be the first run.

	// Unknown host.
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, 99999, map[uint]*bool{
		p1.ID: ptr.Bool(false),
	})
	require.NoError(t, err)
	require.Equal(t, []uint{p1.ID}, newFailing)
	require.Empty(t, newPassing)

	// Empty incoming results.
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, map[uint]*bool{})
	require.NoError(t, err)
	require.Empty(t, newFailing)
	require.Empty(t, newPassing)

	// incoming policy 1 with first new failing result: => no
	// incoming policy 2 with first new passing result: => yes
	incoming := map[uint]*bool{
		p1.ID: ptr.Bool(false),
		p2.ID: ptr.Bool(true),
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Equal(t, []uint{p1.ID}, newFailing)
	require.Empty(t, newPassing) // because this would be the first run.

	// Record the above executions.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, incoming, time.Now(), false, nil)
	require.NoError(t, err)

	// incoming policy 1 with passing result: no => yes
	// incoming policy 2 with failing result: yes => no
	incoming = map[uint]*bool{
		p1.ID: ptr.Bool(true),
		p2.ID: ptr.Bool(false),
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Equal(t, []uint{p2.ID}, newFailing)
	require.Equal(t, []uint{p1.ID}, newPassing)

	// Record the above executions.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, incoming, time.Now(), false, nil)
	require.NoError(t, err)

	// incoming policy 1 with passing result: yes => yes
	// incoming policy 2 with failing result: no => no
	incoming = map[uint]*bool{
		p1.ID: ptr.Bool(true),
		p2.ID: ptr.Bool(false),
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Empty(t, newFailing)
	require.Empty(t, newPassing)

	// Record the above executions.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, incoming, time.Now(), false, nil)
	require.NoError(t, err)

	// incoming policy 1 failed to execute: yes => no
	// incoming policy 2 failed to execute: no => no
	incoming = map[uint]*bool{
		p1.ID: ptr.Bool(false),
		p2.ID: ptr.Bool(false),
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Equal(t, []uint{p1.ID}, newFailing)
	require.Empty(t, newPassing)

	// incoming pfailed failed to execute: ---
	incoming = map[uint]*bool{
		pfailed.ID: nil,
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Empty(t, newFailing)
	require.Empty(t, newPassing)

	// Record the above executions.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, incoming, time.Now(), false, nil)
	require.NoError(t, err)

	// incoming pfailed again failed to execute: --- -> ---
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Empty(t, newFailing)
	require.Empty(t, newPassing)

	// incoming policy 4 failed to run: => ---
	// incoming policy 5 failed to run: => ---
	incoming = map[uint]*bool{
		p4.ID: nil,
		p5.ID: nil,
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Empty(t, newFailing)
	require.Empty(t, newPassing)

	// Record the above executions.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, incoming, time.Now(), false, nil)
	require.NoError(t, err)

	// incoming policy 4 with first new failing result: --- => no
	// incoming policy 5 with first new passing result: --- => yes
	incoming = map[uint]*bool{
		p4.ID: ptr.Bool(false),
		p5.ID: ptr.Bool(true),
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Equal(t, []uint{p4.ID}, newFailing)
	require.Empty(t, newPassing) // because this would be the first run.

	// incoming policy 4 now fails to execute: no => ---
	// incoming policy 5 now fails to execute: yes => ---
	incoming = map[uint]*bool{
		p4.ID: nil,
		p5.ID: nil,
	}
	newFailing, newPassing, err = ds.FlippingPoliciesForHost(ctx, host1.ID, incoming)
	require.NoError(t, err)
	require.Empty(t, newFailing)
	require.Empty(t, newPassing)
}

// testPoliciesNarrowedMembershipUpsert pins the five delta cases that
// RecordPolicyQueryExecutions handles (via policiesNeedingMembershipWrite)
// after the #44191 optimization: first-run-pass writes a row, steady-state
// re-reports skip the UPSERT (preserving updated_at), real flips update the
// row, nil-incoming clears existing rows to NULL, and first-run-nil does
// not create a row.
func testPoliciesNarrowedMembershipUpsert(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	host, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("narrowed-upsert-host"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("narrowed-upsert-host"),
		UUID:            "narrowed-upsert-host",
		Hostname:        "narrowed-upsert-host.local",
	})
	require.NoError(t, err)

	policyA, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "narrowed-upsert-policyA",
		Query: "select 1;",
	})
	require.NoError(t, err)
	policyB, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "narrowed-upsert-policyB",
		Query: "select 2;",
	})
	require.NoError(t, err)

	type membershipRow struct {
		Passes    sql.NullBool `db:"passes"`
		UpdatedAt time.Time    `db:"updated_at"`
	}
	getRow := func(t *testing.T, policyID uint) (membershipRow, bool) {
		var row membershipRow
		err := sqlx.GetContext(ctx, ds.writer(ctx), &row,
			`SELECT passes, updated_at FROM policy_membership WHERE host_id = ? AND policy_id = ?`,
			host.ID, policyID)
		if errors.Is(err, sql.ErrNoRows) {
			return membershipRow{}, false
		}
		require.NoError(t, err)
		return row, true
	}

	// 1. First-run passing → row created with passes=true.
	t1 := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host,
		map[uint]*bool{policyA.ID: new(true)}, t1, false, nil)))
	row, ok := getRow(t, policyA.ID)
	require.True(t, ok, "first-run passing should create the row")
	require.True(t, row.Passes.Valid)
	require.True(t, row.Passes.Bool)
	originalUpdatedAt := row.UpdatedAt

	// 2. Steady-state re-report → no UPSERT, updated_at unchanged. We pass a
	// clearly different timestamp; if our optimization works, the stored
	// updated_at should still match the original (not the new t2).
	t2 := t1.Add(2 * time.Minute)
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host,
		map[uint]*bool{policyA.ID: new(true)}, t2, false, nil)))
	row, _ = getRow(t, policyA.ID)
	require.True(t, row.Passes.Valid)
	require.True(t, row.Passes.Bool)
	require.Equal(t, originalUpdatedAt.Unix(), row.UpdatedAt.Unix(),
		"steady-state re-report should not refresh updated_at")

	// 3. Real flip (passing → failing) → row updated.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host,
		map[uint]*bool{policyA.ID: new(false)}, time.Now(), false, nil)))
	row, ok = getRow(t, policyA.ID)
	require.True(t, ok)
	require.True(t, row.Passes.Valid)
	require.False(t, row.Passes.Bool, "flip should update stored value to false")

	// 4. Nil-incoming over existing known value → cleared to NULL.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host,
		map[uint]*bool{policyA.ID: nil}, time.Now(), false, nil)))
	row, ok = getRow(t, policyA.ID)
	require.True(t, ok, "row should still exist after nil-clear")
	require.False(t, row.Passes.Valid, "passes should be NULL after nil-incoming clears it")

	// 5. First-run nil → no row created (nothing to record).
	_, exists := getRow(t, policyB.ID)
	require.False(t, exists, "precondition: no row for policyB")
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host,
		map[uint]*bool{policyB.ID: nil}, time.Now(), false, nil)))
	_, exists = getRow(t, policyB.ID)
	require.False(t, exists, "first-run nil should not create a row")
}

func testPolicyPlatformUpdate(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	const hostWin, hostMac, hostDeb, hostLin = 0, 1, 2, 3
	platforms := []string{"windows", "darwin", "debian", "linux"}

	// create hosts with different platforms, for that team
	teamHosts := make([]*fleet.Host, len(platforms))
	for i, pl := range platforms {
		id := fmt.Sprintf("%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        pl,
			TeamID:          ptr.Uint(tm.ID),
		})
		require.NoError(t, err)
		teamHosts[i] = h
	}

	// create hosts with different platforms, without team
	globalHosts := make([]*fleet.Host, len(platforms))
	for i, pl := range platforms {
		id := fmt.Sprintf("g%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        pl,
		})
		require.NoError(t, err)
		globalHosts[i] = h
	}

	// new global policy for any platform
	_, err = ds.NewGlobalPolicy(ctx, ptr.Uint(user.ID), fleet.PolicyPayload{Name: "g1", Query: "select 1", Platform: ""})
	require.NoError(t, err)
	// new team policy for any platform
	_, err = ds.NewTeamPolicy(ctx, tm.ID, ptr.Uint(user.ID), fleet.PolicyPayload{Name: "t1", Query: "select 1", Platform: ""})
	require.NoError(t, err)

	// new global and team policies for Linux, via apply spec
	err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{Name: "g2", Query: "select 2", Platform: "linux", Type: fleet.PolicyTypeDynamic},
		{Name: "t2", Query: "select 2", Team: tm.Name, Platform: "linux", Type: fleet.PolicyTypeDynamic},
	})
	require.NoError(t, err)

	// load the global policies
	gpols, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, gpols, 2)
	// load the team policies
	tpols, _, err := ds.ListTeamPolicies(ctx, tm.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, tpols, 2)

	// index the policies by name for easier access in the rest of the test
	polsByName := make(map[string]*fleet.Policy, len(gpols)+len(tpols))
	for _, tpol := range tpols {
		polsByName[tpol.Name] = tpol
	}
	for _, gpol := range gpols {
		polsByName[gpol.Name] = gpol
	}

	// updating without change works fine
	err = ds.SavePolicy(ctx, polsByName["g1"], false, false)
	require.NoError(t, err)
	err = ds.SavePolicy(ctx, polsByName["t2"], false, false)
	require.NoError(t, err)
	// apply specs that result in an update (without change) works fine
	err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{Name: polsByName["g2"].Name, Query: polsByName["g2"].Query, Platform: polsByName["g2"].Platform, Type: fleet.PolicyTypeDynamic},
		{Name: polsByName["t1"].Name, Query: polsByName["t1"].Query, Team: tm.Name, Platform: polsByName["t1"].Platform, Type: fleet.PolicyTypeDynamic},
	})
	require.NoError(t, err)

	pol, err := ds.Policy(ctx, polsByName["g2"].ID)
	require.NoError(t, err)
	require.Equal(t, polsByName["g2"], pol)
	pol, err = ds.Policy(ctx, polsByName["t1"].ID)
	require.NoError(t, err)
	require.Equal(t, polsByName["t1"], pol)

	// record some results for each policy
	for i, h := range teamHosts {
		res := map[uint]*bool{
			polsByName["t1"].ID: ptr.Bool(true),
		}
		if i == hostDeb || i == hostLin {
			// also record a result for linux policy
			res[polsByName["t2"].ID] = ptr.Bool(true)
		}
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}
	for i, h := range globalHosts {
		res := map[uint]*bool{
			polsByName["g1"].ID: ptr.Bool(true),
		}
		if i == hostDeb || i == hostLin {
			// also record a result for linux policy
			res[polsByName["g2"].ID] = ptr.Bool(true)
		}
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}

	wantHostsByPol := map[string][]uint{
		"g1": {globalHosts[hostWin].ID, globalHosts[hostMac].ID, globalHosts[hostDeb].ID, globalHosts[hostLin].ID},
		"g2": {globalHosts[hostDeb].ID, globalHosts[hostLin].ID},
		"t1": {teamHosts[hostWin].ID, teamHosts[hostMac].ID, teamHosts[hostDeb].ID, teamHosts[hostLin].ID},
		"t2": {teamHosts[hostDeb].ID, teamHosts[hostLin].ID},
	}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update global policy g1 from any => linux
	g1 := polsByName["g1"]
	g1.Platform = "linux"
	polsByName["g1"] = g1
	err = ds.SavePolicy(ctx, g1, false, false)
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	wantHostsByPol["g1"] = []uint{globalHosts[hostDeb].ID, globalHosts[hostLin].ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update team policy t1 from any => windows, darwin
	t1 := polsByName["t1"]
	t1.Platform = "windows,darwin"
	polsByName["t1"] = t1
	err = ds.SavePolicy(ctx, t1, false, false)
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	wantHostsByPol["t1"] = []uint{teamHosts[hostWin].ID, teamHosts[hostMac].ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update g2 from linux => any, t2 from linux => debian, via ApplySpecs
	t2, g2 := polsByName["t2"], polsByName["g2"]
	g2.Platform = ""
	t2.Platform = "debian"
	polsByName["t2"], polsByName["g2"] = t2, g2
	err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{Name: g2.Name, Query: g2.Query, Platform: g2.Platform, Type: fleet.PolicyTypeDynamic},
		{Name: t2.Name, Query: t2.Query, Team: tm.Name, Platform: t2.Platform, Type: fleet.PolicyTypeDynamic},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	// nothing should've changed for g2 (platform changed to any, so nothing to cleanup),
	// while t2 should now only accept debian
	wantHostsByPol["t2"] = []uint{teamHosts[hostDeb].ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)
}

func assertPolicyMembership(t *testing.T, ds *Datastore, polsByName map[string]*fleet.Policy, wantPolNameToHostIDs map[string][]uint) {
	policyIDs := make([]uint, 0, len(polsByName))
	for _, pol := range polsByName {
		policyIDs = append(policyIDs, pol.ID)
	}
	loadMembershipStmt, args, err := sqlx.In(`SELECT policy_id, host_id FROM policy_membership WHERE policy_id IN (?)`, policyIDs)
	require.NoError(t, err)

	type polHostIDs struct {
		PolicyID uint `db:"policy_id"`
		HostID   uint `db:"host_id"`
	}
	var rows []polHostIDs
	err = ds.writer(context.Background()).SelectContext(context.Background(), &rows, loadMembershipStmt, args...)
	require.NoError(t, err)

	// index the host IDs by policy ID
	hostIDsByPolID := make(map[uint][]uint, len(policyIDs))
	for _, row := range rows {
		hostIDsByPolID[row.PolicyID] = append(hostIDsByPolID[row.PolicyID], row.HostID)
	}

	// assert that they match the expected list of hosts by policy
	for polNm, hostIDs := range wantPolNameToHostIDs {
		pol, ok := polsByName[polNm]
		if !ok {
			require.Len(t, hostIDs, 0)
			continue
		}
		got := hostIDsByPolID[pol.ID]
		require.ElementsMatch(t, hostIDs, got)
	}
}

func testPolicyViolationDays(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	then := time.Now().Add(-48 * time.Hour)

	setStatsTimestampDB := func(updatedAt time.Time) error {
		_, err := ds.writer(ctx).ExecContext(ctx, `
			UPDATE aggregated_stats SET created_at = ?, updated_at = ? WHERE id = ? AND global_stats = ? AND type = ?
		`, then, updatedAt, 0, true, aggregatedStatsTypePolicyViolationsDays)
		return err
	}

	user := test.NewUser(t, ds, "Bob", "bob@example.com", true)

	hosts := make([]*fleet.Host, 3)
	for i, name := range []string{"h1", "h2", "h3"} {
		id := fmt.Sprintf("%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: then,
			LabelUpdatedAt:  then,
			PolicyUpdatedAt: then,
			SeenTime:        then,
			NodeKey:         &id,
			UUID:            id,
			Hostname:        name,
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	createPolStmt := fmt.Sprintf(
		`INSERT INTO policies (name, query, description, author_id, platforms, created_at, updated_at, checksum) VALUES (?, ?, '', ?, ?, ?, ?, %s)`,
		policiesChecksumComputedColumn(),
	)
	res, err := ds.writer(ctx).ExecContext(ctx, createPolStmt, "test_pol", "select 1", user.ID, "", then, then)
	require.NoError(t, err)
	id, _ := res.LastInsertId()
	pol, err := ds.Policy(ctx, uint(id)) //nolint:gosec // dismiss G115
	require.NoError(t, err)

	require.NoError(t, ds.InitializePolicyViolationDays(ctx)) // sets starting violation count to zero

	// initialize policy statuses: 1 failling, 2 passing
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), hosts[0], map[uint]*bool{pol.ID: new(false)}, then, false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), hosts[1], map[uint]*bool{pol.ID: new(true)}, then, false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(context.Background(), hosts[2], map[uint]*bool{pol.ID: new(true)}, then, false, nil)))

	// setup db for test: starting counts zero, more than 24h since last updated, one outstanding violation
	require.NoError(t, setStatsTimestampDB(time.Now().Add(-25*time.Hour)))
	require.NoError(t, ds.IncrementPolicyViolationDays(ctx))
	actual, possible, err := amountPolicyViolationDaysDB(ctx, ds.reader(ctx))
	require.NoError(t, err)
	// actual should increment from 0 -> 1 (+1 outstanding violation)
	require.Equal(t, 1, actual)
	// possible should increment from 0 -> 3 (3 total hosts * 1 policy)
	require.Equal(t, 3, possible)
	// reset violation counts to zero for next test
	require.NoError(t, ds.InitializePolicyViolationDays(ctx))

	// setup for test: starting counts zero, less than 24h since last updated, one outstanding violation
	require.NoError(t, setStatsTimestampDB(time.Now().Add(-1*time.Hour)))
	require.NoError(t, ds.IncrementPolicyViolationDays(ctx))
	actual, possible, err = amountPolicyViolationDaysDB(ctx, ds.reader(ctx))
	require.NoError(t, err)
	// count should not increment from zero
	require.Equal(t, 0, actual)
	// possible should not increment from zero
	require.Equal(t, 0, possible)
	// leave counts at zero for next test

	// setup for test: starting count zero, more than 24h since last updated, add second outstanding violation
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, hosts[1], map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)))
	require.NoError(t, setStatsTimestampDB(time.Now().Add(-25*time.Hour)))
	require.NoError(t, ds.IncrementPolicyViolationDays(ctx))
	actual, possible, err = amountPolicyViolationDaysDB(ctx, ds.reader(ctx))
	require.NoError(t, err)
	// actual should increment from 0 -> 2 (+2 outstanding violations)
	require.Equal(t, 2, actual) // leave count at two for next test
	// possible should increment from 0 -> 3 (3 total hosts * 1 policy)
	require.Equal(t, 3, possible)
	// leave counts at 2 actual and 3 possible for next test

	// setup for test: starting counts at 2 actual and 3 possible, more than 24h since last updated, resolve one outstaning violation
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, hosts[1], map[uint]*bool{pol.ID: new(true)}, time.Now(), false, nil)))
	require.NoError(t, setStatsTimestampDB(time.Now().Add(-25*time.Hour)))
	require.NoError(t, ds.IncrementPolicyViolationDays(ctx))
	actual, possible, err = amountPolicyViolationDaysDB(ctx, ds.reader(ctx))
	require.NoError(t, err)
	// actual should increment from 2 -> 3 (+1 outstanding violation)
	require.Equal(t, 3, actual)
	// possible should increment from 3 -> 6 (3 total hosts * 1 policy)
	require.Equal(t, 6, possible)
	// leave counts at 3 actual and 6 possible

	// attempt again immediately after last update, counts should not increment
	require.NoError(t, ds.IncrementPolicyViolationDays(ctx))
	actual, possible, err = amountPolicyViolationDaysDB(ctx, ds.reader(ctx))
	require.NoError(t, err)
	require.Equal(t, 3, actual)
	require.Equal(t, 6, possible)
}

func testPolicyCleanupPolicyMembership(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Bob", "bob@example.com", true)

	// create hosts with different platforms
	hostWin, hostMac, hostDeb, hostLin := 0, 1, 2, 3
	platforms := []string{"windows", "darwin", "debian", "linux"}
	hosts := make([]*fleet.Host, len(platforms))
	for i, pl := range platforms {
		id := fmt.Sprintf("%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        pl,
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	// create some policies, using direct insert statements to control the timestamps
	createPolStmt := fmt.Sprintf(
		`INSERT INTO policies (name, query, description, author_id, platforms, created_at, updated_at, checksum)
                    VALUES (?, ?, '', ?, ?, ?, ?, %s)`, policiesChecksumComputedColumn(),
	)

	jan2020 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	feb2020 := time.Date(2020, 2, 1, 0, 0, 0, 0, time.UTC)
	mar2020 := time.Date(2020, 3, 1, 0, 0, 0, 0, time.UTC)
	apr2020 := time.Date(2020, 4, 1, 0, 0, 0, 0, time.UTC)
	may2020 := time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC)
	pols := make([]*fleet.Policy, 3)
	for i, dt := range []time.Time{jan2020, feb2020, mar2020} {
		res, err := ds.writer(ctx).ExecContext(ctx, createPolStmt, "p"+strconv.Itoa(i+1), "select 1", user.ID, "", dt, dt)
		require.NoError(t, err)
		id, _ := res.LastInsertId()
		pol, err := ds.Policy(ctx, uint(id)) //nolint:gosec // dismiss G115
		require.NoError(t, err)
		pols[i] = pol
	}
	// index the policies by name for easier access in the rest of the test
	polsByName := make(map[string]*fleet.Policy, len(pols))
	for _, pol := range pols {
		polsByName[pol.Name] = pol
	}

	wantHostsByPol := map[string][]uint{
		"p1": {},
		"p2": {},
		"p3": {},
	}
	// no recently updated policies
	err := ds.CleanupPolicyMembership(ctx, time.Now())
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)
	var count uint64
	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues"))
	assert.Zero(t, count)

	// record results for each policy, all hosts, even if invalid for the policy
	for _, h := range hosts {
		res := map[uint]*bool{
			polsByName["p1"].ID: ptr.Bool(false), // This failing policy will increment the host_issues count.
			polsByName["p2"].ID: ptr.Bool(true),
			polsByName["p3"].ID: ptr.Bool(true),
		}
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}
	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count > 0"))
	assert.Equal(t, uint64(len(hosts)), count)

	// no recently updated policies, so no host gets cleaned up
	wantHostsByPol = map[string][]uint{
		"p1": {hosts[hostWin].ID, hosts[hostMac].ID, hosts[hostDeb].ID, hosts[hostLin].ID},
		"p2": {hosts[hostWin].ID, hosts[hostMac].ID, hosts[hostDeb].ID, hosts[hostLin].ID},
		"p3": {hosts[hostWin].ID, hosts[hostMac].ID, hosts[hostDeb].ID, hosts[hostLin].ID},
	}
	err = ds.CleanupPolicyMembership(ctx, time.Now())
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update policy p1, but do not change the platform (still any)
	pols[0].Description = "updated"
	updatePolicyWithTimestamp(t, ds, pols[0], feb2020)
	err = ds.CleanupPolicyMembership(ctx, time.Now())
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update policy p1 to "windows", but cleanup with a timestamp of apr2020, so
	// not "recently updated", no changes
	pols[0].Platform = "windows"
	updatePolicyWithTimestamp(t, ds, pols[0], mar2020)
	err = ds.CleanupPolicyMembership(ctx, apr2020)
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// now cleanup with a timestamp of mar2020+1h, so "recently updated", only windows
	// hosts are kept
	err = ds.CleanupPolicyMembership(ctx, mar2020.Add(time.Hour))
	require.NoError(t, err)
	wantHostsByPol["p1"] = []uint{hosts[hostWin].ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)
	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count > 0"))
	assert.Equal(t, uint64(1), count, "only the Windows host should have issues")

	// update policy p2 to "linux,darwin", but cleanup with a timestamp of just over 24h, so
	// not "recently updated", no changes
	pols[1].Platform = "linux,darwin"
	updatePolicyWithTimestamp(t, ds, pols[1], mar2020)
	err = ds.CleanupPolicyMembership(ctx, mar2020.Add(25*time.Hour))
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// now cleanup with a timestamp of just under 24h, so it is "recently updated"
	err = ds.CleanupPolicyMembership(ctx, mar2020.Add(23*time.Hour))
	require.NoError(t, err)
	wantHostsByPol["p2"] = []uint{hosts[hostMac].ID, hosts[hostDeb].ID, hosts[hostLin].ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update policy p2 to just "linux", p3 to "debian", both get cleaned up (using apr2020
	// because p3 was created with mar2020, so it will not be detected as updated if we use
	// that same timestamp for the update).
	pols[1].Platform = "linux"
	updatePolicyWithTimestamp(t, ds, pols[1], apr2020)
	pols[2].Platform = "debian"
	updatePolicyWithTimestamp(t, ds, pols[2], apr2020)
	err = ds.CleanupPolicyMembership(ctx, apr2020.Add(time.Hour))
	require.NoError(t, err)
	wantHostsByPol["p2"] = []uint{hosts[hostDeb].ID, hosts[hostLin].ID}
	wantHostsByPol["p3"] = []uint{hosts[hostDeb].ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// cleaning up again 1h later doesn't change anything
	err = ds.CleanupPolicyMembership(ctx, apr2020.Add(2*time.Hour))
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// update policy p1 to allow any, doesn't clean up anything
	pols[0].Platform = ""
	updatePolicyWithTimestamp(t, ds, pols[0], may2020)
	err = ds.CleanupPolicyMembership(ctx, may2020.Add(time.Hour))
	require.NoError(t, err)
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)
}

func updatePolicyWithTimestamp(t *testing.T, ds *Datastore, p *fleet.Policy, ts time.Time) {
	sqlStmt := `
		UPDATE policies
			SET name = ?, query = ?, description = ?, resolution = ?, platforms = ?, updated_at = ?
			WHERE id = ?`
	_, err := ds.writer(context.Background()).ExecContext(
		context.Background(), sqlStmt, p.Name, p.Query, p.Description, p.Resolution, p.Platform, ts, p.ID,
	)
	require.NoError(t, err)
}

func testDeleteAllPolicyMemberships(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alan", "alan@example.com", true)
	ctx := context.Background()
	globalPolicy, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:        "query1",
		Query:       "select 1;",
		Description: "query1 desc",
		Resolution:  "query1 resolution",
	})
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String("567898"),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String("4"),
		UUID:            "4",
		Hostname:        "bar.local",
	})
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(
		ctx,
		host,
		map[uint]*bool{globalPolicy.ID: ptr.Bool(false)},
		time.Now(),
		false, nil,
	)
	require.NoError(t, err)

	hostPolicies, err := ds.ListPoliciesForHost(ctx, host)
	require.NoError(t, err)
	require.Len(t, hostPolicies, 1)

	var count int
	err = ds.writer(ctx).Get(&count, "select COUNT(*) from policy_membership")
	require.NoError(t, err)
	require.Equal(t, 1, count)

	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count > 0"))
	assert.Equal(t, 1, count)

	err = deleteAllPolicyMemberships(ctx, ds.writer(ctx), host.ID)
	require.NoError(t, err)

	err = ds.writer(ctx).Get(&count, "select COUNT(*) from policy_membership")
	require.NoError(t, err)
	require.Equal(t, 0, count)

	require.NoError(t, ds.writer(ctx).Get(&count, "select COUNT(*) from host_issues WHERE total_issues_count > 0"))
	assert.Zero(t, count)
}

func testIncreasePolicyAutomationIteration(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	pol1, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: "policy1"})
	require.NoError(t, err)
	pol2, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: "policy2"})
	require.NoError(t, err)
	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol1.ID))
	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol2.ID))
	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol2.ID))
	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol2.ID))
	type at []struct {
		PolicyID  uint `db:"policy_id"`
		Iteration int  `db:"iteration"`
	}
	var automations at
	err = ds.writer(ctx).Select(&automations, `SELECT policy_id, iteration FROM policy_automation_iterations;`)
	require.NoError(t, err)
	require.ElementsMatch(t, automations, at{
		{pol1.ID, 1},
		{pol2.ID, 3},
	})
}

func testOutdatedAutomationBatch(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	h1, err := ds.NewHost(ctx, &fleet.Host{OsqueryHostID: ptr.String("host1"), NodeKey: ptr.String("host1")})
	require.NoError(t, err)
	h2, err := ds.NewHost(ctx, &fleet.Host{OsqueryHostID: ptr.String("host2"), NodeKey: ptr.String("host2")})
	require.NoError(t, err)

	pol1, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: "policy1"})
	require.NoError(t, err)
	pol2, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: "policy2"})
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(ctx, h1, map[uint]*bool{pol1.ID: new(false), pol2.ID: new(true)}, time.Now(), false, nil)
	require.NoError(t, err)
	_, err = ds.RecordPolicyQueryExecutions(ctx, h2, map[uint]*bool{pol1.ID: new(false), pol2.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)

	batch, err := ds.OutdatedAutomationBatch(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, batch, []fleet.PolicyFailure{})

	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol1.ID))
	batch, err = ds.OutdatedAutomationBatch(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, batch, []fleet.PolicyFailure{
		{
			PolicyID: pol1.ID,
			Host: fleet.PolicySetHost{
				ID: h1.ID,
			},
		},
		{
			PolicyID: pol1.ID,
			Host: fleet.PolicySetHost{
				ID: h2.ID,
			},
		},
	})

	batch, err = ds.OutdatedAutomationBatch(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, batch, []fleet.PolicyFailure{})

	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol1.ID))
	require.NoError(t, ds.IncreasePolicyAutomationIteration(ctx, pol2.ID))
	batch, err = ds.OutdatedAutomationBatch(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, batch, []fleet.PolicyFailure{
		{
			PolicyID: pol1.ID,
			Host: fleet.PolicySetHost{
				ID: h1.ID,
			},
		}, {
			PolicyID: pol1.ID,
			Host: fleet.PolicySetHost{
				ID: h2.ID,
			},
		}, {
			PolicyID: pol2.ID,
			Host: fleet.PolicySetHost{
				ID: h2.ID,
			},
		},
	})

	batch, err = ds.OutdatedAutomationBatch(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, batch, []fleet.PolicyFailure{})
}

func testListGlobalPoliciesCanPaginate(t *testing.T, ds *Datastore) {
	// create 30 policies
	for i := 0; i < 30; i++ {
		_, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: fmt.Sprintf("global policy %d", i)})
		require.NoError(t, err)
	}

	// create 30 team policies
	tm, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	for i := 0; i < 30; i++ {
		_, err := ds.NewTeamPolicy(context.Background(), tm.ID, nil, fleet.PolicyPayload{Name: fmt.Sprintf("team policy %d", i)})
		require.NoError(t, err)
	}

	// Page 0 contains 20 policies
	policies, err := ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{
		Page:    0,
		PerPage: 20,
	}, "")

	assert.Equal(t, "global policy 0", policies[0].Name)
	assert.Len(t, policies, 20)
	require.NoError(t, err)

	// Page 1 contains 10 policies
	policies, err = ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{
		Page:    1,
		PerPage: 20,
	}, "")

	assert.Equal(t, "global policy 20", policies[0].Name)
	assert.Len(t, policies, 10)
	require.NoError(t, err)

	// No list options returns all policies
	policies, err = ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{}, "")
	assert.Len(t, policies, 30)
	require.NoError(t, err)
}

func testListTeamPoliciesCanPaginate(t *testing.T, ds *Datastore) {
	tm, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// create 30 team policies
	for i := 0; i < 30; i++ {
		_, err := ds.NewTeamPolicy(context.Background(), tm.ID, nil, fleet.PolicyPayload{Name: fmt.Sprintf("team policy %d", i)})
		require.NoError(t, err)
	}

	// create 30 global policies
	for i := 0; i < 30; i++ {
		_, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: fmt.Sprintf("global policy %d", i)})
		require.NoError(t, err)
	}

	// Page 0 contains 20 policies
	policies, _, err := ds.ListTeamPolicies(context.Background(), tm.ID, fleet.ListOptions{
		Page:    0,
		PerPage: 20,
	}, fleet.ListOptions{}, "", "")

	assert.Equal(t, "team policy 0", policies[0].Name)
	assert.Len(t, policies, 20)
	require.NoError(t, err)

	// Page 1 contains 10 policies
	policies, _, err = ds.ListTeamPolicies(context.Background(), tm.ID, fleet.ListOptions{
		Page:    1,
		PerPage: 20,
	}, fleet.ListOptions{}, "", "")

	assert.Equal(t, "team policy 20", policies[0].Name)
	assert.Len(t, policies, 10)
	require.NoError(t, err)

	// No list options returns all policies
	policies, _, err = ds.ListTeamPolicies(context.Background(), 1, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	assert.Len(t, policies, 30)
	require.NoError(t, err)
}

func testCountPolicies(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// no policies
	globalCount, err := ds.CountPolicies(ctx, nil, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 0, globalCount)

	teamCount, err := ds.CountPolicies(ctx, &tm.ID, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 0, teamCount)

	mergedCount, err := ds.CountMergedTeamPolicies(ctx, tm.ID, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 0, mergedCount)

	// 10 global policies
	for i := 0; i < 10; i++ {
		_, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: fmt.Sprintf("global policy %d", i)})
		require.NoError(t, err)
	}

	globalCount, err = ds.CountPolicies(ctx, nil, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 10, globalCount)

	teamCount, err = ds.CountPolicies(ctx, &tm.ID, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 0, teamCount)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, tm.ID, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 10, mergedCount)

	// add 5 team policies
	for i := 0; i < 5; i++ {
		_, err := ds.NewTeamPolicy(ctx, tm.ID, nil, fleet.PolicyPayload{Name: fmt.Sprintf("team policy %d", i)})
		require.NoError(t, err)
	}

	teamCount, err = ds.CountPolicies(ctx, &tm.ID, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 5, teamCount)

	globalCount, err = ds.CountPolicies(ctx, nil, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 10, globalCount)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, tm.ID, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 15, mergedCount)

	// test filter
	globalCount, err = ds.CountPolicies(ctx, nil, "global policy 1", "", "")
	require.NoError(t, err)
	assert.Equal(t, 1, globalCount)

	teamCount, err = ds.CountPolicies(ctx, &tm.ID, "team policy 1", "", "")
	require.NoError(t, err)
	assert.Equal(t, 1, teamCount)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, tm.ID, "policy 1", "", "")
	require.NoError(t, err)
	assert.Equal(t, 2, mergedCount)

	// test automation filter doesn't affect global policy count
	globalCount, err = ds.CountPolicies(ctx, nil, "", "scripts", "")
	require.NoError(t, err)
	assert.Equal(t, 10, globalCount)
}

func testUpdatePolicyHostCounts(t *testing.T, ds *Datastore) {
	// new policy
	policy, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: "global policy 1"})
	require.NoError(t, err)

	// create 4 global hosts
	var globalHosts []*fleet.Host
	for i := 100; i < 104; i++ {
		h, err := ds.NewHost(
			context.Background(),
			&fleet.Host{OsqueryHostID: ptr.String(fmt.Sprintf("host%d", i)), NodeKey: ptr.String(fmt.Sprintf("host%d", i)), TeamID: nil},
		)
		require.NoError(t, err)
		globalHosts = append(globalHosts, h)
	}

	// add policy responses to global hosts
	for _, h := range globalHosts {
		res := map[uint]*bool{
			policy.ID: ptr.Bool(true),
		}
		_, err = ds.RecordPolicyQueryExecutions(context.Background(), h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}

	// check policy host counts before update
	policy, err = ds.Policy(context.Background(), policy.ID)
	require.NoError(t, err)
	require.Equal(t, uint(0), policy.FailingHostCount)
	require.Equal(t, uint(0), policy.PassingHostCount)
	assert.Nil(t, policy.HostCountUpdatedAt)

	// update policy host counts
	now := time.Now().Truncate(time.Second)
	later := now.Add(10 * time.Second)
	err = ds.UpdateHostPolicyCounts(context.Background())
	require.NoError(t, err)

	// check policy host counts
	policy, err = ds.Policy(context.Background(), policy.ID)
	require.NoError(t, err)
	require.Equal(t, uint(0), policy.FailingHostCount)
	require.Equal(t, uint(4), policy.PassingHostCount)
	require.NotNil(t, policy.HostCountUpdatedAt)
	assert.True(
		t, policy.HostCountUpdatedAt.Compare(now) >= 0, fmt.Sprintf("reference:%v HostCountUpdatedAt:%v", now, *policy.HostCountUpdatedAt),
	)
	assert.True(
		t, policy.HostCountUpdatedAt.Compare(later) < 0, fmt.Sprintf("later:%v HostCountUpdatedAt:%v", later, *policy.HostCountUpdatedAt),
	)

	team, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// create 4 team hosts
	var teamHosts []*fleet.Host
	for i := 0; i < 4; i++ {
		h, err := ds.NewHost(context.Background(), &fleet.Host{OsqueryHostID: ptr.String(fmt.Sprintf("host%d", i)), NodeKey: ptr.String(fmt.Sprintf("host%d", i)), TeamID: &team.ID})
		require.NoError(t, err)
		teamHosts = append(teamHosts, h)
	}

	// add policy responses to team hosts
	for _, h := range teamHosts {
		var result *bool
		switch h.ID % 5 {
		case 0, 1: // 2 fails
			result = ptr.Bool(false)
		case 2: // 1 pass
			result = ptr.Bool(true)
		default:
			// remain null
		}

		res := map[uint]*bool{
			policy.ID: result,
		}
		_, err = ds.RecordPolicyQueryExecutions(context.Background(), h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}

	// update policy host counts
	now = time.Now().Truncate(time.Second)
	later = now.Add(10 * time.Second)
	err = ds.UpdateHostPolicyCounts(context.Background())
	require.NoError(t, err)

	// check policy host counts
	policy, err = ds.Policy(context.Background(), policy.ID)
	require.NoError(t, err)
	require.Equal(t, uint(2), policy.FailingHostCount)
	require.Equal(t, uint(5), policy.PassingHostCount)
	require.NotNil(t, policy.HostCountUpdatedAt)
	assert.True(
		t, policy.HostCountUpdatedAt.Compare(now) >= 0, fmt.Sprintf("reference:%v HostCountUpdatedAt:%v", now, *policy.HostCountUpdatedAt),
	)
	assert.True(
		t, policy.HostCountUpdatedAt.Compare(later) < 0, fmt.Sprintf("later:%v HostCountUpdatedAt:%v", later, *policy.HostCountUpdatedAt),
	)

	// new global policy
	policy2, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: "global policy 2"})
	require.NoError(t, err)

	// new team
	team2, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	// create 4 team2 hosts
	for i := 4; i < 8; i++ {
		h, err := ds.NewHost(
			context.Background(), &fleet.Host{
				OsqueryHostID: ptr.String(fmt.Sprintf("host%d", i)), NodeKey: ptr.String(fmt.Sprintf("host%d", i)), TeamID: &team2.ID,
			},
		)
		require.NoError(t, err)
		teamHosts = append(teamHosts, h)
	}

	// Update policy results for all hosts.
	// All fail policy 1, all pass policy 2
	for _, h := range globalHosts {
		res := map[uint]*bool{
			policy.ID:  ptr.Bool(false),
			policy2.ID: ptr.Bool(true),
		}
		_, err = ds.RecordPolicyQueryExecutions(context.Background(), h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}
	for _, h := range teamHosts {
		res := map[uint]*bool{
			policy.ID:  ptr.Bool(false),
			policy2.ID: ptr.Bool(true),
		}
		_, err = ds.RecordPolicyQueryExecutions(context.Background(), h, res, time.Now(), false, nil)
		require.NoError(t, err)
	}

	// update policy host counts
	now = time.Now().Truncate(time.Second)
	later = now.Add(10 * time.Second)
	err = ds.UpdateHostPolicyCounts(context.Background())
	require.NoError(t, err)

	// check policy 1 host counts
	policy, err = ds.Policy(context.Background(), policy.ID)
	require.NoError(t, err)
	require.Equal(t, uint(12), policy.FailingHostCount)
	require.Equal(t, uint(0), policy.PassingHostCount)
	require.NotNil(t, policy.HostCountUpdatedAt)
	assert.True(
		t, policy.HostCountUpdatedAt.Compare(now) >= 0, fmt.Sprintf("reference:%v HostCountUpdatedAt:%v", now, *policy.HostCountUpdatedAt),
	)
	assert.True(
		t, policy.HostCountUpdatedAt.Compare(later) < 0, fmt.Sprintf("later:%v HostCountUpdatedAt:%v", later, *policy.HostCountUpdatedAt),
	)

	// check policy 2 host counts
	policy2, err = ds.Policy(context.Background(), policy2.ID)
	require.NoError(t, err)
	require.Equal(t, uint(0), policy2.FailingHostCount)
	require.Equal(t, uint(12), policy2.PassingHostCount)
	require.NotNil(t, policy2.HostCountUpdatedAt)
	assert.True(
		t, policy2.HostCountUpdatedAt.Compare(now) >= 0,
		fmt.Sprintf("reference:%v HostCountUpdatedAt:%v", now, *policy2.HostCountUpdatedAt),
	)
	assert.True(
		t, policy2.HostCountUpdatedAt.Compare(later) < 0, fmt.Sprintf("later:%v HostCountUpdatedAt:%v", later, *policy2.HostCountUpdatedAt),
	)
}

func testPoliciesNameUnicode(t *testing.T, ds *Datastore) {
	var equivalentNames []string
	item, _ := strconv.Unquote(`"\uAC00"`) // 가
	equivalentNames = append(equivalentNames, item)
	item, _ = strconv.Unquote(`"\u1100\u1161"`) // ᄀ + ᅡ
	equivalentNames = append(equivalentNames, item)

	// Save policy
	policy, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: equivalentNames[0]})
	require.NoError(t, err)
	assert.Equal(t, equivalentNames[0], policy.Name)

	// Try to create policy with equivalent name
	_, err = ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: equivalentNames[1]})
	var existsErr *existsError
	assert.ErrorAs(t, err, &existsErr)

	// Try to update a different policy with equivalent name -- not allowed
	policyEmoji, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: "💻"})
	require.NoError(t, err)
	err = ds.SavePolicy(
		context.Background(), &fleet.Policy{PolicyData: fleet.PolicyData{ID: policyEmoji.ID, Name: equivalentNames[1]}}, false, false,
	)
	assert.True(t, IsDuplicate(err), err)

	// Try to find policy with equivalent name
	policies, err := ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{MatchQuery: equivalentNames[1]}, "")
	assert.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, equivalentNames[0], policies[0].Name)

	// Test team methods
	team, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// Create team policy
	teamPolicy, err := ds.NewTeamPolicy(context.Background(), team.ID, nil, fleet.PolicyPayload{Name: equivalentNames[0]})
	require.NoError(t, err)
	assert.Equal(t, equivalentNames[0], teamPolicy.Name)

	// Try to create another team policy with equivalent name -- not allowed
	_, err = ds.NewTeamPolicy(context.Background(), team.ID, nil, fleet.PolicyPayload{Name: equivalentNames[1]})
	assert.ErrorAs(t, err, &existsErr)

	// ListTeamPolicies, including inherited policy
	teamPolicies, inheritedPolicies, err := ds.ListTeamPolicies(
		context.Background(), team.ID, fleet.ListOptions{MatchQuery: equivalentNames[1]}, fleet.ListOptions{MatchQuery: equivalentNames[1]}, "", "",
	)
	assert.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	assert.Equal(t, equivalentNames[0], teamPolicies[0].Name)
	require.Len(t, inheritedPolicies, 1)
	assert.Equal(t, equivalentNames[0], inheritedPolicies[0].Name)

	// CountPolicies
	count, err := ds.CountPolicies(context.Background(), &team.ID, equivalentNames[1], "", "")
	assert.NoError(t, err)
	assert.Equal(t, 1, count)
	count, err = ds.CountPolicies(context.Background(), nil, equivalentNames[1], "", "")
	assert.NoError(t, err)
	assert.Equal(t, 1, count)
}

func testPoliciesNameEmoji(t *testing.T, ds *Datastore) {
	// Try to save policies with emojis
	emoji0 := "🔥"
	_, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: emoji0})
	require.NoError(t, err)
	emoji1 := "💻"
	policyEmoji, err := ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: emoji1})
	require.NoError(t, err)
	assert.Equal(t, emoji1, policyEmoji.Name)

	// Try to find policy with emoji0
	policies, err := ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{MatchQuery: emoji0}, "")
	assert.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, emoji0, policies[0].Name)

	// Try to find policy with emoji1
	policies, err = ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{MatchQuery: emoji1}, "")
	assert.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, emoji1, policies[0].Name)
}

// Ensure case-insensitive sort order for policy names
func testPoliciesNameSort(t *testing.T, ds *Datastore) {
	var policies [3]*fleet.Policy
	var err error
	// Save policy
	policies[1], err = ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: "В"})
	require.NoError(t, err)
	policies[2], err = ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: "о"})
	require.NoError(t, err)
	policies[0], err = ds.NewGlobalPolicy(context.Background(), nil, fleet.PolicyPayload{Name: "а"})
	require.NoError(t, err)

	policiesResult, err := ds.ListGlobalPolicies(context.Background(), fleet.ListOptions{OrderKey: "name"}, "")
	assert.NoError(t, err)
	require.Len(t, policies, 3)
	for i, policy := range policies {
		assert.Equal(t, policy.Name, policiesResult[i].Name)
	}
}

func testGetCalendarPolicies(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Test with non-existent team.
	_, err := ds.GetCalendarPolicies(ctx, 999)
	require.NoError(t, err)

	team, err := ds.NewTeam(ctx, &fleet.Team{
		Name: "Foobar",
	})
	require.NoError(t, err)

	// Test when the team has no policies.
	_, err = ds.GetCalendarPolicies(ctx, team.ID)
	require.NoError(t, err)

	// Create a global query to test that only team policies are returned.
	_, err = ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
		Name:  "Global Policy",
		Query: "SELECT * FROM time;",
	})
	require.NoError(t, err)

	_, err = ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:                  "Team Policy 1",
		Query:                 "SELECT * FROM system_info;",
		CalendarEventsEnabled: false,
	})
	require.NoError(t, err)

	// Test when the team has policies, but none is configured for calendar.
	_, err = ds.GetCalendarPolicies(ctx, team.ID)
	require.NoError(t, err)

	teamPolicy2, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:                  "Team Policy 2",
		Query:                 "SELECT * FROM osquery_info;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)
	teamPolicy3, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:                  "Team Policy 3",
		Query:                 "SELECT * FROM os_version;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)

	calendarPolicies, err := ds.GetCalendarPolicies(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, calendarPolicies, 2)
	require.Equal(t, calendarPolicies[0].ID, teamPolicy2.ID)
	require.Equal(t, calendarPolicies[1].ID, teamPolicy3.ID)
}

func testGetTeamHostsPolicyMemberships(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	//
	// Test setup:
	//
	// 	team1:
	//		team1Policy1 (calendar), team1Policy2
	//		host1, host5, host6
	//
	// 	team2:
	//		team2Policy1 (calendar), team2Policy2 (calendar)
	//		host2, host3
	//
	//	global:
	//		Global Policy 1
	//		host4
	//
	//

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	team1Policy1, err := ds.NewTeamPolicy(ctx, team1.ID, nil, fleet.PolicyPayload{
		Name:                  "Team 1 Policy 1",
		Query:                 "SELECT * FROM osquery_info;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)
	team1Policy2, err := ds.NewTeamPolicy(ctx, team1.ID, nil, fleet.PolicyPayload{
		Name:                  "Team 1 Policy 2",
		Query:                 "SELECT * FROM system_info;",
		CalendarEventsEnabled: false,
	})
	require.NoError(t, err)
	team2Policy1, err := ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
		Name:                  "Team 2 Policy 1",
		Query:                 "SELECT * FROM os_version;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)
	team2Policy2, err := ds.NewTeamPolicy(ctx, team2.ID, nil, fleet.PolicyPayload{
		Name:                  "Team 2 Policy 2",
		Query:                 "SELECT * FROM processes;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)
	_, err = ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
		Name:  "Global Policy 1",
		Query: "SELECT * FROM foobar;",
	})
	require.NoError(t, err)

	// Empty teams.
	hostsTeam1, err := ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team1.ID, []uint{team1Policy1.ID, team1Policy2.ID}, nil)
	require.NoError(t, err)
	require.Empty(t, hostsTeam1)

	host1, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("host1"),
		NodeKey:        ptr.String("host1"),
		HardwareSerial: "serial1",
		ComputerName:   "display_name1",
		TeamID:         &team1.ID,
	})
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("host2"),
		NodeKey:        ptr.String("host2"),
		HardwareSerial: "serial2",
		ComputerName:   "display_name2",
		TeamID:         &team2.ID,
	})
	require.NoError(t, err)
	host3, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("host3"),
		NodeKey:        ptr.String("host3"),
		HardwareSerial: "serial3",
		ComputerName:   "display_name3",
		TeamID:         &team2.ID,
	})
	require.NoError(t, err)
	host4, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("host4"),
		NodeKey:        ptr.String("host4"),
		HardwareSerial: "serial4",
		ComputerName:   "display_name4",
	})
	require.NoError(t, err)
	host5, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("host5"),
		NodeKey:        ptr.String("host5"),
		HardwareSerial: "serial5",
		ComputerName:   "display_name5",
		TeamID:         &team1.ID,
	})
	require.NoError(t, err)
	host6, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:  ptr.String("host6"),
		NodeKey:        ptr.String("host6"),
		HardwareSerial: "serial6",
		ComputerName:   "display_name6",
		TeamID:         &team1.ID,
	})
	require.NoError(t, err)

	// Some domain that doesn't exist on any of the hosts
	hostsTeam1, err = ds.GetTeamHostsPolicyMemberships(ctx, "not-exists.com", team1.ID, []uint{team1Policy1.ID, team1Policy2.ID}, nil)
	require.NoError(t, err)
	require.Empty(t, hostsTeam1)

	// No policy results yet (and no calendar events).
	hostsTeam1, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team1.ID, []uint{team1Policy1.ID, team1Policy2.ID}, nil)
	require.NoError(t, err)
	require.Empty(t, hostsTeam1)

	//
	// Email setup
	//
	// 	host1 has foo@example.com, zoo@example.com
	//	host2 has foo@example.com, foo@other.com
	//	host3 has zoo@example.com
	//	host4 has foo@example.com
	//	host5 has foo@other.com
	//	host6 has bar@example.com
	//

	err = ds.ReplaceHostDeviceMapping(ctx, host1.ID, []*fleet.HostDeviceMapping{
		{HostID: host1.ID, Email: "foo@example.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host1.ID, []*fleet.HostDeviceMapping{
		{HostID: host1.ID, Email: "zoo@example.com", Source: "custom"},
	}, "custom")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host2.ID, []*fleet.HostDeviceMapping{
		{HostID: host2.ID, Email: "foo@example.com", Source: "custom"},
	}, "custom")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host2.ID, []*fleet.HostDeviceMapping{
		{HostID: host2.ID, Email: "foo@other.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host3.ID, []*fleet.HostDeviceMapping{
		{HostID: host3.ID, Email: "zoo@example.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host4.ID, []*fleet.HostDeviceMapping{
		{HostID: host4.ID, Email: "foo@example.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host5.ID, []*fleet.HostDeviceMapping{
		{HostID: host5.ID, Email: "foo@other.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles")
	require.NoError(t, err)
	err = ds.ReplaceHostDeviceMapping(ctx, host6.ID, []*fleet.HostDeviceMapping{
		{HostID: host6.ID, Email: "bar@example.com", Source: "google_chrome_profiles"},
	}, "google_chrome_profiles")
	require.NoError(t, err)

	//
	// Results setup
	//
	//	host1 (team1) is passing team1Policy1 (calendar) and failing team1Policy2.
	//	host2 (team2) is failing team2Policy1 (calendar) and passing team2Policy2 (calendar).
	//	host3 (team2) is passing all policies.
	//	host5 (team1) is failing all policies.
	//	host6 (team1) has not returned results.
	//

	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, map[uint]*bool{
		team1Policy1.ID: ptr.Bool(true),
		team1Policy2.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{
		team2Policy1.ID: ptr.Bool(false),
		team2Policy2.ID: ptr.Bool(true),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(ctx, host3, map[uint]*bool{
		team2Policy1.ID: ptr.Bool(true),
		team2Policy2.ID: ptr.Bool(true),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	_, err = ds.RecordPolicyQueryExecutions(ctx, host5, map[uint]*bool{
		team1Policy1.ID: ptr.Bool(false),
		team1Policy2.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	team1Policies, err := ds.GetCalendarPolicies(ctx, team1.ID)
	require.NoError(t, err)
	require.Len(t, team1Policies, 1)
	team2Policies, err := ds.GetCalendarPolicies(ctx, team2.ID)
	require.NoError(t, err)
	require.Len(t, team2Policies, 2)

	// Only returns the failing host, because the passing hosts do not have a calendar event.
	hostsTeam1, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team1.ID, []uint{team1Policies[0].ID}, nil)
	require.NoError(t, err)
	sort.Slice(hostsTeam1, func(i, j int) bool {
		return hostsTeam1[i].HostID < hostsTeam1[j].HostID
	})
	require.Len(t, hostsTeam1, 1)
	require.Equal(t, host5.ID, hostsTeam1[0].HostID)
	require.Empty(t, hostsTeam1[0].Email)
	require.False(t, hostsTeam1[0].Passing)
	require.Equal(t, "serial5", hostsTeam1[0].HostHardwareSerial)
	require.Equal(t, "display_name5", hostsTeam1[0].HostDisplayName)

	//
	// Create a calendar event on host1 and host6.
	//
	tZ := "America/Argentina/Buenos_Aires"
	now := time.Now()
	eventUUID1 := uuid.New().String()
	_, err = ds.CreateOrUpdateCalendarEvent(ctx, eventUUID1, "foo@example.com", now, now.Add(30*time.Minute), []byte(`{"foo": "bar"}`), &tZ,
		host1.ID, fleet.CalendarWebhookStatusPending)
	require.NoError(t, err)
	eventUUID2 := uuid.New().String()
	_, err = ds.CreateOrUpdateCalendarEvent(ctx, eventUUID2, "bar@example.com", now, now.Add(30*time.Minute), []byte(`{"foo": "bar"}`), &tZ,
		host6.ID, fleet.CalendarWebhookStatusPending)
	require.NoError(t, err)

	hostsTeam1, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team1.ID, []uint{team1Policies[0].ID}, nil)
	require.NoError(t, err)
	sort.Slice(hostsTeam1, func(i, j int) bool {
		return hostsTeam1[i].HostID < hostsTeam1[j].HostID
	})
	require.Len(t, hostsTeam1, 3)
	require.Equal(t, host1.ID, hostsTeam1[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam1[0].Email)
	require.True(t, hostsTeam1[0].Passing)
	require.Equal(t, "serial1", hostsTeam1[0].HostHardwareSerial)
	require.Equal(t, "display_name1", hostsTeam1[0].HostDisplayName)
	require.Equal(t, host5.ID, hostsTeam1[1].HostID)
	require.Empty(t, hostsTeam1[1].Email)
	require.False(t, hostsTeam1[1].Passing)
	require.Equal(t, "serial5", hostsTeam1[1].HostHardwareSerial)
	require.Equal(t, "display_name5", hostsTeam1[1].HostDisplayName)
	require.Equal(t, host6.ID, hostsTeam1[2].HostID)
	require.Equal(t, "bar@example.com", hostsTeam1[2].Email)
	require.True(t, hostsTeam1[2].Passing)
	require.Equal(t, "serial6", hostsTeam1[2].HostHardwareSerial)
	require.Equal(t, "display_name6", hostsTeam1[2].HostDisplayName)

	//
	// Move host 4 to team1 and have it fail all team1 policies.
	//

	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{host4.ID}))
	require.NoError(t, err)
	_, err = ds.RecordPolicyQueryExecutions(ctx, host4, map[uint]*bool{
		team1Policy1.ID: ptr.Bool(false),
		team1Policy2.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	hostsTeam1, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team1.ID, []uint{team1Policies[0].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam1, 4)
	sort.Slice(hostsTeam1, func(i, j int) bool {
		return hostsTeam1[i].HostID < hostsTeam1[j].HostID
	})
	require.Equal(t, host1.ID, hostsTeam1[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam1[0].Email)
	require.True(t, hostsTeam1[0].Passing)
	require.Equal(t, "serial1", hostsTeam1[0].HostHardwareSerial)
	require.Equal(t, "display_name1", hostsTeam1[0].HostDisplayName)
	require.Equal(t, host4.ID, hostsTeam1[1].HostID)
	require.Equal(t, "foo@example.com", hostsTeam1[1].Email)
	require.False(t, hostsTeam1[1].Passing)
	require.Equal(t, "serial4", hostsTeam1[1].HostHardwareSerial)
	require.Equal(t, "display_name4", hostsTeam1[1].HostDisplayName)
	require.Equal(t, host5.ID, hostsTeam1[2].HostID)
	require.Empty(t, hostsTeam1[2].Email)
	require.False(t, hostsTeam1[2].Passing)
	require.Equal(t, "serial5", hostsTeam1[2].HostHardwareSerial)
	require.Equal(t, "display_name5", hostsTeam1[2].HostDisplayName)
	require.Equal(t, host6.ID, hostsTeam1[3].HostID)
	require.Equal(t, "bar@example.com", hostsTeam1[3].Email)
	require.True(t, hostsTeam1[3].Passing)
	require.Equal(t, "serial6", hostsTeam1[3].HostHardwareSerial)
	require.Equal(t, "display_name6", hostsTeam1[3].HostDisplayName)

	//
	// host3 doesn't have a calendar event so it's not returned by GetTeamHostsPolicyMemberships.
	//

	hostsTeam2, err := ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 1)
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.False(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)

	//
	// Create a calendar event on host2 and host3.
	//
	now = time.Now()
	_, err = ds.CreateOrUpdateCalendarEvent(ctx, eventUUID1, "foo@example.com", now, now.Add(30*time.Minute), []byte(`{"foo": "bar"}`), &tZ,
		host2.ID, fleet.CalendarWebhookStatusPending)
	require.NoError(t, err)
	eventUUID3 := uuid.New().String()
	calendarEventHost3, err := ds.CreateOrUpdateCalendarEvent(ctx, eventUUID3, "zoo@example.com", now, now.Add(30*time.Minute),
		[]byte(`{"foo": "bar"}`), &tZ, host3.ID, fleet.CalendarWebhookStatusPending)
	require.NoError(t, err)

	//
	// Now it should return host3 because it's passing and has a calendar event.
	//

	hostsTeam2, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 2)
	sort.Slice(hostsTeam2, func(i, j int) bool {
		return hostsTeam2[i].HostID < hostsTeam1[j].HostID
	})
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.False(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)
	require.Equal(t, host3.ID, hostsTeam2[1].HostID)
	require.Equal(t, "zoo@example.com", hostsTeam2[1].Email)
	require.True(t, hostsTeam2[1].Passing)
	require.Equal(t, "serial3", hostsTeam2[1].HostHardwareSerial)
	require.Equal(t, "display_name3", hostsTeam2[1].HostDisplayName)

	//
	// Make host2 policy results invalid (NULL).
	//

	_, err = ds.RecordPolicyQueryExecutions(
		ctx, host2, map[uint]*bool{
			team2Policy1.ID: nil,
			team2Policy2.ID: nil,
		}, time.Now(), false, nil,
	)
	require.NoError(t, err)

	hostsTeam2, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 2)
	sort.Slice(
		hostsTeam2, func(i, j int) bool {
			return hostsTeam2[i].HostID < hostsTeam1[j].HostID
		},
	)
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.True(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)
	require.Equal(t, host3.ID, hostsTeam2[1].HostID)
	require.Equal(t, "zoo@example.com", hostsTeam2[1].Email)
	require.True(t, hostsTeam2[1].Passing)
	require.Equal(t, "serial3", hostsTeam2[1].HostHardwareSerial)
	require.Equal(t, "display_name3", hostsTeam2[1].HostDisplayName)

	//
	// Make host2 pass all policies.
	//

	_, err = ds.RecordPolicyQueryExecutions(ctx, host2, map[uint]*bool{
		team2Policy1.ID: ptr.Bool(true),
		team2Policy2.ID: ptr.Bool(true),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	hostsTeam2, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 2)
	sort.Slice(hostsTeam2, func(i, j int) bool {
		return hostsTeam2[i].HostID < hostsTeam1[j].HostID
	})
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.True(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)
	require.Equal(t, host3.ID, hostsTeam2[1].HostID)
	require.Equal(t, "zoo@example.com", hostsTeam2[1].Email)
	require.True(t, hostsTeam2[1].Passing)
	require.Equal(t, "serial3", hostsTeam2[1].HostHardwareSerial)
	require.Equal(t, "display_name3", hostsTeam2[1].HostDisplayName)

	// Retrieve the data only for host2.
	hostsTeam2, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID},
		&host2.ID)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 1)
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.True(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)

	//
	// Delete host3 calendar event
	//

	err = ds.DeleteCalendarEvent(ctx, calendarEventHost3.ID)
	require.NoError(t, err)

	hostsTeam2, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 1)
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.True(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)

	//
	// Edit team2Policy1 platform (which removes all its policy_membership entries).
	//

	team2Policy1.Platform = "darwin"
	err = ds.SavePolicy(ctx, team1Policy1, false, true)
	require.NoError(t, err)
	team1Policy1.Platform = "darwin"
	err = ds.SavePolicy(ctx, team2Policy1, false, true)
	require.NoError(t, err)

	//
	// We should still get host2 as passing because it has an associated calendar event.
	//

	hostsTeam2, err = ds.GetTeamHostsPolicyMemberships(ctx, "example.com", team2.ID, []uint{team2Policies[0].ID, team2Policies[1].ID}, nil)
	require.NoError(t, err)
	require.Len(t, hostsTeam2, 1)
	require.Equal(t, host2.ID, hostsTeam2[0].HostID)
	require.Equal(t, "foo@example.com", hostsTeam2[0].Email)
	require.True(t, hostsTeam2[0].Passing)
	require.Equal(t, "serial2", hostsTeam2[0].HostHardwareSerial)
	require.Equal(t, "display_name2", hostsTeam2[0].HostDisplayName)
}

func testGetTeamHostsPolicyMembershipsEmailPriority(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test-team"})
	require.NoError(t, err)

	calendarPolicy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:                  "Calendar Policy",
		Query:                 "SELECT 1;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)

	newHost := func(name string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:  ptr.String(name),
			NodeKey:        ptr.String(name),
			HardwareSerial: name + "-serial",
			ComputerName:   name,
			TeamID:         &team.ID,
		})
		require.NoError(t, err)
		// Make the host fail the calendar policy so it always appears in results.
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{calendarPolicy.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
		return h
	}

	setEmails := func(hostID uint, mappings ...*fleet.HostDeviceMapping) {
		// Group by source so each source gets its own ReplaceHostDeviceMapping call,
		// matching production usage (each source replaces its own slice).
		bySource := make(map[string][]*fleet.HostDeviceMapping)
		for _, m := range mappings {
			bySource[m.Source] = append(bySource[m.Source], m)
		}
		for src, ms := range bySource {
			err := ds.ReplaceHostDeviceMapping(ctx, hostID, ms, src)
			require.NoError(t, err)
		}
	}

	getResults := func(domain string) []fleet.HostPolicyMembershipData {
		results, err := ds.GetTeamHostsPolicyMemberships(ctx, domain, team.ID, []uint{calendarPolicy.ID}, nil)
		require.NoError(t, err)
		sort.Slice(results, func(i, j int) bool { return results[i].HostID < results[j].HostID })
		return results
	}

	emailFor := func(results []fleet.HostPolicyMembershipData, h *fleet.Host) string {
		for _, r := range results {
			if r.HostID == h.ID {
				return r.Email
			}
		}
		t.Fatalf("host %d not found in results", h.ID)
		return ""
	}

	testCases := []struct {
		name     string
		mappings []*fleet.HostDeviceMapping
		expected string
	}{
		{
			name: "idp-vs-chrome",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "chrome@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
				{Email: "idp@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
			},
			expected: "idp@example.com",
		},
		{
			name: "idpsrc-vs-chrome",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "chrome@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
				{Email: "idpsrc@example.com", Source: fleet.DeviceMappingIDP},
			},
			expected: "idpsrc@example.com",
		},
		{
			name: "entra-join-vs-chrome",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "chrome@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
				{Email: "entra@example.com", Source: fleet.DeviceMappingEntraJoin},
			},
			expected: "entra@example.com",
		},
		{
			name: "custom-vs-chrome",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "chrome@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
				{Email: "custom@example.com", Source: "custom"},
			},
			expected: "chrome@example.com",
		},
		{
			name: "multi-idp",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "zebra@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
				{Email: "apple@example.com", Source: fleet.DeviceMappingMDMIdpAccounts},
			},
			expected: "apple@example.com",
		},
		{
			name: "multi-chrome",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "zebra@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
				{Email: "apple@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
			},
			expected: "apple@example.com",
		},
		{
			name: "idp-wrong-domain",
			mappings: []*fleet.HostDeviceMapping{
				{Email: "idp@other.com", Source: fleet.DeviceMappingMDMIdpAccounts},
				{Email: "chrome@example.com", Source: fleet.DeviceMappingGoogleChromeProfiles},
			},
			expected: "chrome@example.com",
		},
	}

	for _, tC := range testCases {
		host := newHost(tC.name)

		for _, m := range tC.mappings {
			m.HostID = host.ID
		}
		setEmails(host.ID, tC.mappings...)

		results := getResults("example.com")
		require.Equal(t, tC.expected, emailFor(results, host), tC.name)
	}
}

func testNewGlobalPolicyWithInstaller(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	_, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Query:               "SELECT 1;",
		SoftwareInstallerID: ptr.Uint(1),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, errSoftwareTitleIDOnGlobalPolicy)
}

func testNewGlobalPolicyWithScript(t *testing.T, ds *Datastore) {
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	_, err := ds.NewGlobalPolicy(context.Background(), &user1.ID, fleet.PolicyPayload{
		Query:    "SELECT 1;",
		ScriptID: ptr.Uint(1),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, errScriptIDOnGlobalPolicy)
}

func testTeamPoliciesWithInstaller(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"}) // team2 has no policies
	require.NoError(t, err)

	// Policy p1 has no associated installer.
	p1, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                "p1",
		Query:               "SELECT 1;",
		SoftwareInstallerID: nil,
	})
	require.NoError(t, err)
	// Create and associate an installer to p2.
	installer, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	require.Nil(t, p1.SoftwareInstallerID)
	p2, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                "p2",
		Query:               "SELECT 1;",
		SoftwareInstallerID: ptr.Uint(installerID),
	})
	require.NoError(t, err)
	require.NotNil(t, p2.SoftwareInstallerID)
	require.Equal(t, installerID, *p2.SoftwareInstallerID)
	// Create p3 as global policy.
	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "p3",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	p2, err = ds.Policy(ctx, p2.ID)
	require.NoError(t, err)
	require.NotNil(t, p2.SoftwareInstallerID)
	require.Equal(t, installerID, *p2.SoftwareInstallerID)

	// Policy p4 in "No team" with associated installer.
	installer1, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	noTeamInstallerID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		InstallerFile:     installer1,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            ptr.Uint(fleet.PolicyNoTeamID),
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	p4, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:                "p4",
		Query:               "SELECT 4;",
		SoftwareInstallerID: ptr.Uint(noTeamInstallerID),
	})
	require.NoError(t, err)
	_, err = ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:                "p4",
		Query:               "SELECT 4;",
		SoftwareInstallerID: ptr.Uint(installerID),
	})
	require.Error(t, err, "software installer is associated with a different team")

	policiesWithInstallers, err := ds.GetPoliciesWithAssociatedInstaller(ctx, fleet.PolicyNoTeamID, []uint{p4.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithInstallers, 1)
	require.Equal(t, p4.ID, policiesWithInstallers[0].ID)

	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team1.ID, []uint{})
	require.NoError(t, err)
	require.Empty(t, policiesWithInstallers)

	// p1 has no associated installers.
	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team1.ID, []uint{p1.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithInstallers)

	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team1.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithInstallers, 1)
	require.Equal(t, p2.ID, policiesWithInstallers[0].ID)
	require.Equal(t, installerID, policiesWithInstallers[0].InstallerID)
	require.False(t, policiesWithInstallers[0].OverridePreInstallQuery, "neither patch option is on")

	// The flag is on for a policy that skips the install while the app is open.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE policies SET notify_before_patching = 1 WHERE id = ?`, p2.ID)
		return err
	})
	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team1.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithInstallers, 1)
	require.True(t, policiesWithInstallers[0].OverridePreInstallQuery)

	// patch_deadline alone also carries the app open query.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE policies SET notify_before_patching = 0, patch_deadline = 1 WHERE id = ?`, p2.ID)
		return err
	})
	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team1.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithInstallers, 1)
	require.True(t, policiesWithInstallers[0].OverridePreInstallQuery)

	// p2 has associated installer but belongs to team1.
	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team2.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithInstallers)

	p1.SoftwareInstallerID = ptr.Uint(installerID)
	err = ds.SavePolicy(ctx, p1, false, false)
	require.NoError(t, err)

	p1.SoftwareInstallerID = ptr.Uint(noTeamInstallerID)
	err = ds.SavePolicy(ctx, p1, false, false)
	require.Error(t, err, "software installer is associated with a different team")

	p2, err = ds.Policy(ctx, p2.ID)
	require.NoError(t, err)
	require.NotNil(t, p2.SoftwareInstallerID)
	require.Equal(t, installerID, *p2.SoftwareInstallerID)

	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team1.ID, []uint{p1.ID, p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithInstallers, 2)
	require.Equal(t, p1.ID, policiesWithInstallers[0].ID)
	require.Equal(t, installerID, policiesWithInstallers[0].InstallerID)
	require.Equal(t, p2.ID, policiesWithInstallers[1].ID)
	require.Equal(t, installerID, policiesWithInstallers[1].InstallerID)

	policiesWithInstallers, err = ds.GetPoliciesWithAssociatedInstaller(ctx, team2.ID, []uint{p1.ID, p2.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithInstallers)
}

func testTeamPoliciesWithVPP(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"}) // team2 has no policies
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create team1 app
	team1App, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.appy",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_app", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)
	team1Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, team1App.TitleID)
	require.NoError(t, err)

	// Policy p1 has no associated app.
	p1, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "p1",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)
	// Create and associate an app to p2.
	p2, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:           "p2",
		Query:          "SELECT 1;",
		VPPAppsTeamsID: &team1Meta.VPPAppsTeamsID,
	})
	require.NoError(t, err)
	require.Equal(t, team1Meta.VPPAppsTeamsID, *p2.VPPAppsTeamsID)
	p2, err = ds.Policy(ctx, p2.ID)
	require.NoError(t, err)
	require.NotNil(t, p2.VPPAppsTeamsID)
	require.Equal(t, team1Meta.VPPAppsTeamsID, *p2.VPPAppsTeamsID)

	// create no-team app
	noTeamApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.appy",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_app", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	noTeamMeta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, ptr.Uint(0), noTeamApp.TitleID)
	require.NoError(t, err)
	require.NotEqual(t, noTeamMeta.VPPAppsTeamsID, team1Meta.VPPAppsTeamsID)
	require.Equal(t, noTeamMeta.AdamID, team1Meta.AdamID)

	// Policy p4 in "No team" with associated app.
	p4, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:           "p4",
		Query:          "SELECT 4;",
		VPPAppsTeamsID: ptr.Uint(noTeamMeta.VPPAppsTeamsID),
	})
	require.NoError(t, err)

	// create another team1 app
	team1App2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp2", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)
	team1Meta2, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, team1App2.TitleID)
	require.NoError(t, err)

	require.NoError(t, err)
	_, err = ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:           "p5",
		Query:          "SELECT 5;",
		VPPAppsTeamsID: ptr.Uint(team1Meta2.VPPAppsTeamsID),
	})
	require.Error(t, err, "app is associated with a different team")

	policiesWithVPPs, err := ds.GetPoliciesWithAssociatedVPP(ctx, fleet.PolicyNoTeamID, []uint{p4.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithVPPs, 1)
	require.Equal(t, p4.ID, policiesWithVPPs[0].ID)
	require.Equal(t, noTeamMeta.AdamID, policiesWithVPPs[0].AdamID)
	require.Equal(t, noTeamMeta.Platform, policiesWithVPPs[0].Platform)

	policiesWithVPPs, err = ds.GetPoliciesWithAssociatedVPP(ctx, team1.ID, []uint{})
	require.NoError(t, err)
	require.Empty(t, policiesWithVPPs)

	// p1 has no associated apps.
	policiesWithVPPs, err = ds.GetPoliciesWithAssociatedVPP(ctx, team1.ID, []uint{p1.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithVPPs)

	policiesWithVPPs, err = ds.GetPoliciesWithAssociatedVPP(ctx, team1.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithVPPs, 1)
	require.Equal(t, p2.ID, policiesWithVPPs[0].ID)
	require.Equal(t, team1Meta.AdamID, policiesWithVPPs[0].AdamID)

	// p2 has associated app but belongs to team1.
	policiesWithVPPs, err = ds.GetPoliciesWithAssociatedVPP(ctx, team2.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithVPPs)

	p1.VPPAppsTeamsID = ptr.Uint(team1Meta.VPPAppsTeamsID)
	err = ds.SavePolicy(ctx, p1, false, false)
	require.NoError(t, err)

	p1.VPPAppsTeamsID = ptr.Uint(noTeamMeta.VPPAppsTeamsID)
	err = ds.SavePolicy(ctx, p1, false, false)
	require.Error(t, err, "VPP app is associated with a different team")

	p2, err = ds.Policy(ctx, p2.ID)
	require.NoError(t, err)
	require.NotNil(t, p2.VPPAppsTeamsID)
	require.Equal(t, team1Meta.VPPAppsTeamsID, *p2.VPPAppsTeamsID)

	policiesWithVPPs, err = ds.GetPoliciesWithAssociatedVPP(ctx, team1.ID, []uint{p1.ID, p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithVPPs, 2)
	require.Equal(t, p1.ID, policiesWithVPPs[0].ID)
	require.Equal(t, team1Meta.AdamID, policiesWithVPPs[0].AdamID)
	require.Equal(t, p2.ID, policiesWithVPPs[1].ID)
	require.Equal(t, team1Meta.AdamID, policiesWithVPPs[1].AdamID)

	policiesWithVPPs, err = ds.GetPoliciesWithAssociatedVPP(ctx, team2.ID, []uint{p1.ID, p2.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithVPPs)

	// create another team1 app, this time with an automatic policy
	team1App3, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp3", BundleIdentifier: "com.app.vpp3",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp3", Platform: fleet.MacOSPlatform}, AddAutoInstallPolicy: true},
	}, &team1.ID, nil)
	require.NoError(t, err)

	automaticPolicies, err := ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{team1App3.TitleID}, team1.ID)
	require.NoError(t, err)
	require.Len(t, automaticPolicies, 1)
	// VPP-backed policies dispatch to `AppStoreApp.AutomaticInstallPolicies`
	// at the title level, not via InstallerID — the field stays nil.
	require.Nil(t, automaticPolicies[0].InstallerID)

	policyWithVPP, err := ds.Policy(ctx, automaticPolicies[0].ID)
	require.NoError(t, err)
	require.Equal(t, *policyWithVPP.VPPAppsTeamsID, team1App3.VPPAppTeam.AppTeamID)
	require.Equal(t, `SELECT 1 FROM apps WHERE bundle_identifier = 'com.app.vpp3';`, policyWithVPP.Query)
}

func testTeamPoliciesWithScript(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Sierra", "sierra@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"}) // team2 has no policies
	require.NoError(t, err)

	// Policy p1 has no associated script.
	p1, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                "p1",
		Query:               "SELECT 1;",
		SoftwareInstallerID: nil,
	})
	require.NoError(t, err)
	// Create and associate a script to p2.
	script, err := ds.NewScript(context.Background(), &fleet.Script{
		TeamID:         &team1.ID,
		Name:           "hello-world.sh",
		ScriptContents: "echo 'Hello World'",
	})
	require.NoError(t, err)
	require.Nil(t, p1.ScriptID)
	p2, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:     "p2",
		Query:    "SELECT 1;",
		ScriptID: &script.ID,
	})
	require.NoError(t, err)
	require.NotNil(t, p2.ScriptID)
	require.Equal(t, script.ID, *p2.ScriptID)
	// Create p3 as global policy.
	_, err = ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "p3",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	p2, err = ds.Policy(ctx, p2.ID)
	require.NoError(t, err)
	require.NotNil(t, p2.ScriptID)
	require.Equal(t, script.ID, *p2.ScriptID)

	// Policy p4 in "No team" with associated script.
	noTeamScript, err := ds.NewScript(context.Background(), &fleet.Script{
		Name:           "hello-world.sh",
		ScriptContents: "echo 'Hello NoTeam'",
	})
	require.NoError(t, err)
	p4, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:     "p4",
		Query:    "SELECT 4;",
		ScriptID: &noTeamScript.ID,
	})
	require.NoError(t, err)
	_, err = ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:     "p4",
		Query:    "SELECT 4;",
		ScriptID: &script.ID,
	})
	require.Error(t, err, "script is associated with a different team")

	policiesWithScripts, err := ds.GetPoliciesWithAssociatedScript(ctx, fleet.PolicyNoTeamID, []uint{p4.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithScripts, 1)
	require.Equal(t, p4.ID, policiesWithScripts[0].ID)

	policiesWithScripts, err = ds.GetPoliciesWithAssociatedScript(ctx, team1.ID, []uint{})
	require.NoError(t, err)
	require.Empty(t, policiesWithScripts)

	// p1 has no associated scripts.
	policiesWithScripts, err = ds.GetPoliciesWithAssociatedScript(ctx, team1.ID, []uint{p1.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithScripts)

	policiesWithScripts, err = ds.GetPoliciesWithAssociatedScript(ctx, team1.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithScripts, 1)
	require.Equal(t, p2.ID, policiesWithScripts[0].ID)
	require.Equal(t, script.ID, policiesWithScripts[0].ScriptID)

	// p2 has associated script but belongs to team1.
	policiesWithScripts, err = ds.GetPoliciesWithAssociatedScript(ctx, team2.ID, []uint{p2.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithScripts)

	p1.ScriptID = ptr.Uint(script.ID)
	err = ds.SavePolicy(ctx, p1, false, false)
	require.NoError(t, err)

	p1.ScriptID = ptr.Uint(noTeamScript.ID)
	err = ds.SavePolicy(ctx, p1, false, false)
	require.Error(t, err, "script is associated with a different team")

	p2, err = ds.Policy(ctx, p2.ID)
	require.NoError(t, err)
	require.NotNil(t, p2.ScriptID)
	require.Equal(t, script.ID, *p2.ScriptID)

	policiesWithScripts, err = ds.GetPoliciesWithAssociatedScript(ctx, team1.ID, []uint{p1.ID, p2.ID})
	require.NoError(t, err)
	require.Len(t, policiesWithScripts, 2)
	require.Equal(t, p1.ID, policiesWithScripts[0].ID)
	require.Equal(t, script.ID, policiesWithScripts[0].ScriptID)
	require.Equal(t, p2.ID, policiesWithScripts[1].ID)
	require.Equal(t, script.ID, policiesWithScripts[1].ScriptID)

	policiesWithScripts, err = ds.GetPoliciesWithAssociatedScript(ctx, team2.ID, []uint{p1.ID, p2.ID})
	require.NoError(t, err)
	require.Empty(t, policiesWithScripts)
}

func testTeamPoliciesWithResendProfile(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Romeo", "romeo@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team resend profile"})
	require.NoError(t, err)

	appleProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "apple-profile",
		Identifier:   "com.example.apple-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(appleProf.ProfileUUID, fleet.MDMAppleProfileUUIDPrefix))

	winProf, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "windows-profile",
		SyncML: []byte("<Replace></Replace>"),
		TeamID: &team1.ID,
	}, nil)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(winProf.ProfileUUID, fleet.MDMWindowsProfileUUIDPrefix))

	// A profile on another team, to exercise the assertTeamMatches check.
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "other team resend profile"})
	require.NoError(t, err)
	otherTeamProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "other-team-apple-profile",
		Identifier:   "com.example.other-team-apple-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team2.ID,
	}, nil)
	require.NoError(t, err)

	cases := []struct {
		name        string
		profileUUID *string
		wantApple   *string
		wantWindows *string
		wantErrMsg  string
	}{
		{
			name:        "apple profile UUID goes to the apple column",
			profileUUID: &appleProf.ProfileUUID,
			wantApple:   &appleProf.ProfileUUID,
		},
		{
			name:        "windows profile UUID goes to the windows column",
			profileUUID: &winProf.ProfileUUID,
			wantWindows: &winProf.ProfileUUID,
		},
		{
			name:        "nil profile UUID leaves both columns null",
			profileUUID: nil,
		},
		{
			name:        "unrecognized prefix is rejected",
			profileUUID: new("z" + uuid.NewString()),
			wantErrMsg:  "has an invalid prefix",
		},
		{
			name:        "nonexistent profile is rejected",
			profileUUID: new(fleet.MDMAppleProfileUUIDPrefix + uuid.NewString()),
			wantErrMsg:  "does not exist",
		},
		{
			name:        "profile belonging to another team is rejected",
			profileUUID: &otherTeamProf.ProfileUUID,
			wantErrMsg:  "does not belong to fleet ID",
		},
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
				Name:        fmt.Sprintf("resend policy %d", i),
				Query:       "SELECT 1;",
				ProfileUUID: c.profileUUID,
			})
			if c.wantErrMsg != "" {
				require.Error(t, err)
				var bre *fleet.BadRequestError
				require.ErrorAs(t, err, &bre)
				require.Contains(t, bre.Message, c.wantErrMsg)
				return
			}
			require.NoError(t, err)

			// The returned policy reflects what was inserted.
			require.Equal(t, c.wantApple, p.ResendAppleProfileUUID)
			require.Equal(t, c.wantWindows, p.ResendWindowsProfileUUID)

			// And so does a fresh read from the DB.
			got, err := ds.Policy(ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, c.wantApple, got.ResendAppleProfileUUID)
			require.Equal(t, c.wantWindows, got.ResendWindowsProfileUUID)
		})
	}
}

// testPoliciesResendProfileRejectsFleetManaged verifies that a policy cannot be pinned to one of
// Fleet's own profiles. Fleet rewrites and removes those as the settings that produce them change
// (disk encryption, Windows OS updates, the fleetd config and CA profiles), so a policy holding one
// for resend would reference a profile whose lifecycle it does not control.
func testPoliciesResendProfileRejectsFleetManaged(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Whiskey", "whiskey@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team fleet managed profiles"})
	require.NoError(t, err)

	// Fleet's own profiles are ordinary rows in the profile tables — created by
	// MDMAppleReconcileFileVaultProfile, mdmWindowsEnableOSUpdates and friends — so nothing stops a
	// caller from passing their UUIDs.
	appleManaged, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         fleetmdm.FleetFileVaultProfileName,
		Identifier:   "com.fleetdm.fleet.mdm.filevault",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)
	fleetdConfig, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         fleetmdm.FleetdConfigProfileName,
		Identifier:   "com.fleetdm.fleetd.config",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)
	windowsManaged, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   fleetmdm.FleetWindowsOSUpdatesProfileName,
		SyncML: []byte("<Replace></Replace>"),
		TeamID: &team1.ID,
	}, nil)
	require.NoError(t, err)

	// A user-authored profile in the same team, to show only the managed ones are refused.
	userProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "my-own-profile",
		Identifier:   "com.example.my-own-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)

	managed := []struct {
		name        string
		profileUUID string
		profileName string
	}{
		{"apple disk encryption", appleManaged.ProfileUUID, fleetmdm.FleetFileVaultProfileName},
		{"fleetd configuration", fleetdConfig.ProfileUUID, fleetmdm.FleetdConfigProfileName},
		{"windows OS updates", windowsManaged.ProfileUUID, fleetmdm.FleetWindowsOSUpdatesProfileName},
	}

	requireRejected := func(t *testing.T, err error, profileName string) {
		t.Helper()
		require.Error(t, err)
		var bre *fleet.BadRequestError
		require.ErrorAs(t, err, &bre)
		require.Contains(t, bre.Message, profileName)
		require.Contains(t, bre.Message, "managed by Fleet")
	}

	// Every write path converges on assertProfileTeamMatches, so each is exercised here.
	for i, c := range managed {
		t.Run("create: "+c.name, func(t *testing.T) {
			_, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
				Name:        fmt.Sprintf("managed create %d", i),
				Query:       "SELECT 1;",
				Platform:    "darwin,windows",
				ProfileUUID: &c.profileUUID,
			})
			requireRejected(t, err, c.profileName)
		})

		t.Run("modify: "+c.name, func(t *testing.T) {
			p, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
				Name:        fmt.Sprintf("managed modify %d", i),
				Query:       "SELECT 1;",
				Platform:    "darwin,windows",
				ProfileUUID: &userProf.ProfileUUID,
			})
			require.NoError(t, err)

			require.NoError(t, p.SetResendProfileUUID(c.profileUUID))
			requireRejected(t, ds.SavePolicy(ctx, p, false, false), c.profileName)

			// The stored policy still points at the profile it had before the rejected change.
			got, err := ds.Policy(ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, &userProf.ProfileUUID, got.ResendAppleProfileUUID)
		})

		t.Run("specs: "+c.name, func(t *testing.T) {
			err := ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{{
				Name:        fmt.Sprintf("managed spec %d", i),
				Team:        team1.Name,
				Query:       "SELECT 1;",
				Platform:    "darwin,windows",
				ProfileUUID: &c.profileUUID,
			}})
			requireRejected(t, err, c.profileName)
		})
	}

	// A user-authored profile is still accepted on every path.
	t.Run("user-authored profile is accepted", func(t *testing.T) {
		p, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
			Name:        "user profile policy",
			Query:       "SELECT 1;",
			Platform:    "darwin",
			ProfileUUID: &userProf.ProfileUUID,
		})
		require.NoError(t, err)
		require.Equal(t, &userProf.ProfileUUID, p.ResendAppleProfileUUID)

		require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{{
			Name:        "user profile spec",
			Team:        team1.Name,
			Query:       "SELECT 1;",
			Platform:    "darwin",
			ProfileUUID: &userProf.ProfileUUID,
		}}))
	})
}

func testGetPoliciesWithAssociatedProfile(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Oscar", "oscar@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team get policies with profile"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "other team get policies with profile"})
	require.NoError(t, err)

	appleProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "get-apple-profile",
		Identifier:   "com.example.get-apple-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)
	winProf, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "get-windows-profile",
		SyncML: []byte("<Replace></Replace>"),
		TeamID: &team1.ID,
	}, nil)
	require.NoError(t, err)
	noTeamProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "get-no-team-profile",
		Identifier:   "com.example.get-no-team-profile",
		Mobileconfig: []byte("<plist></plist>"),
	}, nil)
	require.NoError(t, err)

	newPolicy := func(teamID uint, name string, profileUUID *string) *fleet.Policy {
		p, err := ds.NewTeamPolicy(ctx, teamID, &user1.ID, fleet.PolicyPayload{
			Name:        name,
			Query:       "SELECT 1;",
			ProfileUUID: profileUUID,
		})
		require.NoError(t, err)
		return p
	}

	appleResendPolicy := newPolicy(team1.ID, "apple resend policy", &appleProf.ProfileUUID)
	winResendPolicy := newPolicy(team1.ID, "windows resend policy", &winProf.ProfileUUID)
	noResendPolicy := newPolicy(team1.ID, "no resend policy", nil)
	noTeamResendPolicy := newPolicy(fleet.PolicyNoTeamID, "no team resend policy", &noTeamProf.ProfileUUID)

	// No policy IDs requested: no query, no results.
	got, err := ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, nil)
	require.NoError(t, err)
	require.Empty(t, got)

	// An Apple resend policy returns the policy and profile names alongside the UUID; those
	// are what the resend activity records.
	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, []uint{appleResendPolicy.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, fleet.PolicyProfileData{
		PolicyID:    appleResendPolicy.ID,
		PolicyName:  "apple resend policy",
		ProfileUUID: appleProf.ProfileUUID,
		ProfileName: appleProf.Name,
	}, got[0])

	// A Windows resend policy resolves its name from the Windows profile table.
	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, []uint{winResendPolicy.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, fleet.PolicyProfileData{
		PolicyID:    winResendPolicy.ID,
		PolicyName:  "windows resend policy",
		ProfileUUID: winProf.ProfileUUID,
		ProfileName: winProf.Name,
	}, got[0])

	// A policy without an associated profile is filtered out, even when asked for alongside
	// policies that have one.
	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, []uint{noResendPolicy.ID})
	require.NoError(t, err)
	require.Empty(t, got)

	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, []uint{appleResendPolicy.ID, winResendPolicy.ID, noResendPolicy.ID})
	require.NoError(t, err)
	require.Len(t, got, 2)
	byID := make(map[uint]fleet.PolicyProfileData, len(got))
	for _, p := range got {
		byID[p.PolicyID] = p
	}
	require.Equal(t, appleProf.ProfileUUID, byID[appleResendPolicy.ID].ProfileUUID)
	require.Equal(t, winProf.ProfileUUID, byID[winResendPolicy.ID].ProfileUUID)

	// The team ID scopes the lookup: a policy from another team is not returned even when its
	// ID is requested, so a host can't have another team's profile resent.
	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team2.ID, []uint{appleResendPolicy.ID, winResendPolicy.ID})
	require.NoError(t, err)
	require.Empty(t, got)

	// "No team" policies live under PolicyNoTeamID and are not returned for a real team.
	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, fleet.PolicyNoTeamID, []uint{noTeamResendPolicy.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, noTeamProf.ProfileUUID, got[0].ProfileUUID)
	require.Equal(t, noTeamProf.Name, got[0].ProfileName)

	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, []uint{noTeamResendPolicy.ID})
	require.NoError(t, err)
	require.Empty(t, got)

	// Renaming the profile or the policy is reflected on the next lookup, since both names are
	// read through rather than copied onto the policy.
	appleProf.Name = "get-apple-profile-renamed"
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_configuration_profiles SET name = ? WHERE profile_uuid = ?`,
			appleProf.Name, appleProf.ProfileUUID)
		return err
	})
	got, err = ds.GetPoliciesWithAssociatedProfile(ctx, team1.ID, []uint{appleResendPolicy.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, appleProf.Name, got[0].ProfileName)
}

func testApplyPolicySpecsWithResendProfile(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Juliet", "juliet@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team specs resend profile"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "other team specs resend profile"})
	require.NoError(t, err)

	newAppleProf := func(name string, teamID *uint) *fleet.MDMAppleConfigProfile {
		prof, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			Name:         name,
			Identifier:   "com.example." + name,
			Mobileconfig: []byte("<plist></plist>"),
			TeamID:       teamID,
		}, nil)
		require.NoError(t, err)
		return prof
	}
	team1Prof := newAppleProf("specs-team1-profile", &team1.ID)
	team2Prof := newAppleProf("specs-team2-profile", &team2.ID)

	winProf, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "specs-windows-profile",
		SyncML: []byte("<Replace></Replace>"),
		TeamID: &team1.ID,
	}, nil)
	require.NoError(t, err)

	spec := func(name, team string, profileUUID *string) *fleet.PolicySpec {
		return &fleet.PolicySpec{
			Name:        name,
			Team:        team,
			Query:       "SELECT 1;",
			ProfileUUID: profileUUID,
		}
	}

	// Apple and Windows UUIDs land in their respective columns.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		spec("apple resend", team1.Name, &team1Prof.ProfileUUID),
		spec("windows resend", team1.Name, &winProf.ProfileUUID),
		spec("no resend", team1.Name, nil),
	})
	require.NoError(t, err)

	policies, _, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	byName := make(map[string]*fleet.Policy, len(policies))
	for _, p := range policies {
		byName[p.Name] = p
	}
	require.NotNil(t, byName["apple resend"])
	require.NotNil(t, byName["windows resend"])
	require.Equal(t, &team1Prof.ProfileUUID, byName["apple resend"].ResendAppleProfileUUID)
	require.Nil(t, byName["apple resend"].ResendWindowsProfileUUID)
	require.Equal(t, &winProf.ProfileUUID, byName["windows resend"].ResendWindowsProfileUUID)
	require.Nil(t, byName["windows resend"].ResendAppleProfileUUID)
	require.NotNil(t, byName["no resend"])
	require.Nil(t, byName["no resend"].ResendAppleProfileUUID)
	require.Nil(t, byName["no resend"].ResendWindowsProfileUUID)

	// An empty UUID clears both columns.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		spec("apple resend", team1.Name, new("")),
	})
	require.NoError(t, err)
	cleared, err := ds.Policy(ctx, byName["apple resend"].ID)
	require.NoError(t, err)
	require.Nil(t, cleared.ResendAppleProfileUUID)
	require.Nil(t, cleared.ResendWindowsProfileUUID)

	errCases := []struct {
		name       string
		spec       *fleet.PolicySpec
		wantErrMsg string
	}{
		{
			name:       "profile on a global policy is rejected",
			spec:       spec("global resend", "", &team1Prof.ProfileUUID),
			wantErrMsg: "resend configuration profile can only be set on fleet-level policies",
		},
		{
			name:       "profile belonging to another team is rejected",
			spec:       spec("cross team resend", team1.Name, &team2Prof.ProfileUUID),
			wantErrMsg: "does not belong to fleet ID",
		},
		{
			name:       "nonexistent profile is rejected",
			spec:       spec("missing resend", team1.Name, new(fleet.MDMAppleProfileUUIDPrefix+uuid.NewString())),
			wantErrMsg: "does not exist",
		},
		{
			name:       "unrecognized prefix is rejected",
			spec:       spec("bad prefix resend", team1.Name, new("z"+uuid.NewString())),
			wantErrMsg: "has an invalid prefix",
		},
	}

	for _, c := range errCases {
		t.Run(c.name, func(t *testing.T) {
			err := ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{c.spec})
			require.Error(t, err)
			require.Contains(t, err.Error(), c.wantErrMsg)

			// The rejected policy must not have been created.
			var count int
			err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM policies WHERE name = ?`, c.spec.Name)
			require.NoError(t, err)
			require.Zero(t, count)
		})
	}
}

func testApplyPolicySpecsWithScript(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	user := test.NewUser(t, ds, "Mercutio", "mercutio@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team specs script"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "other team specs script"})
	require.NoError(t, err)

	newScript := func(name string, teamID *uint) *fleet.Script {
		script, err := ds.NewScript(ctx, &fleet.Script{
			Name:           name,
			ScriptContents: "echo",
			TeamID:         teamID,
		})
		require.NoError(t, err)
		return script
	}
	team1Script := newScript("specs-team1.sh", &team1.ID)
	team2Script := newScript("specs-team2.sh", &team2.ID)
	noTeamScript := newScript("specs-no-team.sh", nil)

	spec := func(name, team string, scriptID *uint) *fleet.PolicySpec {
		return &fleet.PolicySpec{
			Name:     name,
			Team:     team,
			Query:    "SELECT 1;",
			ScriptID: scriptID,
		}
	}

	// A script on the same team, and a "No team" script on a "No team" policy, are accepted.
	err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		spec("team script", team1.Name, &team1Script.ID),
		spec("no team script", fleet.DisplayNameNoTeam, &noTeamScript.ID),
	})
	require.NoError(t, err)

	teamPolicies, _, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	require.Equal(t, &team1Script.ID, teamPolicies[0].ScriptID)

	noTeamPolicies, _, err := ds.ListTeamPolicies(ctx, 0, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, noTeamPolicies, 1)
	require.Equal(t, &noTeamScript.ID, noTeamPolicies[0].ScriptID)

	// script_id: 0 clears the script on an existing policy.
	err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		spec("team script", team1.Name, new(uint(0))),
	})
	require.NoError(t, err)
	cleared, err := ds.Policy(ctx, teamPolicies[0].ID)
	require.NoError(t, err)
	require.Nil(t, cleared.ScriptID)

	errCases := []struct {
		name       string
		spec       *fleet.PolicySpec
		wantErrMsg string
	}{
		{
			name:       "script on a global policy is rejected",
			spec:       spec("global script", "", &team1Script.ID),
			wantErrMsg: errScriptIDOnGlobalPolicy.Error(),
		},
		{
			name:       "script belonging to another team is rejected",
			spec:       spec("cross team script", team1.Name, &team2Script.ID),
			wantErrMsg: "does not belong to fleet ID",
		},
		{
			name:       "nonexistent script is rejected",
			spec:       spec("missing script", team1.Name, new(uint(999999))),
			wantErrMsg: "does not exist",
		},
	}

	for _, c := range errCases {
		t.Run(c.name, func(t *testing.T) {
			err := ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{c.spec})
			require.Error(t, err)
			require.Contains(t, err.Error(), c.wantErrMsg)

			// The rejected policy must not have been created.
			var count int
			err = ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM policies WHERE name = ?`, c.spec.Name)
			require.NoError(t, err)
			require.Zero(t, count)
		})
	}
}

func testApplyPolicySpecsResendProfileChangeResetsStats(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	user1 := test.NewUser(t, ds, "Benvolio", "benvolio@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team resend profile stats"})
	require.NoError(t, err)

	newAppleProf := func(name string) *fleet.MDMAppleConfigProfile {
		prof, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			Name:         name,
			Identifier:   "com.example." + name,
			Mobileconfig: []byte("<plist></plist>"),
			TeamID:       &team.ID,
		}, nil)
		require.NoError(t, err)
		return prof
	}
	prof1 := newAppleProf("stats-profile-1")
	prof2 := newAppleProf("stats-profile-2")

	applySpec := func(profileUUID *string) {
		require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
			{
				Name:        "resend stats policy",
				Query:       "SELECT 1;",
				Team:        team.Name,
				Platform:    "darwin",
				Type:        fleet.PolicyTypeDynamic,
				ProfileUUID: profileUUID,
			},
		}))
		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	}

	applySpec(&prof1.ProfileUUID)

	policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, fleet.PolicyAutomationTypeNone, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	pol := policies[0]

	hostKey := "resend-stats-host"
	h, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   &hostKey,
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &hostKey,
		UUID:            hostKey,
		Hostname:        hostKey,
		Platform:        "darwin",
		TeamID:          &team.ID,
	})
	require.NoError(t, err)

	recordFailingResult := func() {
		_, err := ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
		require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
	}

	failingHostCount := func() uint {
		policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, fleet.PolicyAutomationTypeNone, "")
		require.NoError(t, err)
		require.Len(t, policies, 1)
		return policies[0].FailingHostCount
	}

	membershipCount := func() int {
		var count int
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &count,
			`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, pol.ID))
		return count
	}

	recordFailingResult()
	require.Equal(t, uint(1), failingHostCount())
	require.Equal(t, 1, membershipCount())

	// Re-applying the same profile must NOT reset memberships or stats.
	applySpec(&prof1.ProfileUUID)
	require.Equal(t, uint(1), failingHostCount())
	require.Equal(t, 1, membershipCount())

	// Switching to a different profile resets both.
	applySpec(&prof2.ProfileUUID)
	require.Zero(t, membershipCount())
	require.Zero(t, failingHostCount())

	updated, err := ds.Policy(ctx, pol.ID)
	require.NoError(t, err)
	require.Equal(t, &prof2.ProfileUUID, updated.ResendAppleProfileUUID)
}

func testSavePolicyResendProfile(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Mercutio", "mercutio@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team save resend profile"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "other team save resend profile"})
	require.NoError(t, err)

	appleProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "save-apple-profile",
		Identifier:   "com.example.save-apple-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)
	winProf, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "save-windows-profile",
		SyncML: []byte("<Replace></Replace>"),
		TeamID: &team1.ID,
	}, nil)
	require.NoError(t, err)
	team2Prof, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "save-team2-apple-profile",
		Identifier:   "com.example.save-team2-apple-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team2.ID,
	}, nil)
	require.NoError(t, err)

	p, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "save resend policy",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)
	require.Nil(t, p.ResendAppleProfileUUID)
	require.Nil(t, p.ResendWindowsProfileUUID)

	// Setting an Apple profile persists.
	p.ResendAppleProfileUUID = &appleProf.ProfileUUID
	require.NoError(t, ds.SavePolicy(ctx, p, false, false))
	p, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, &appleProf.ProfileUUID, p.ResendAppleProfileUUID)
	require.Nil(t, p.ResendWindowsProfileUUID)

	// Switching to a Windows profile clears the Apple column.
	p.ResendAppleProfileUUID = nil
	p.ResendWindowsProfileUUID = &winProf.ProfileUUID
	require.NoError(t, ds.SavePolicy(ctx, p, false, false))
	p, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.Nil(t, p.ResendAppleProfileUUID)
	require.Equal(t, &winProf.ProfileUUID, p.ResendWindowsProfileUUID)

	// Unsetting clears both columns.
	p.ResendWindowsProfileUUID = nil
	require.NoError(t, ds.SavePolicy(ctx, p, false, false))
	p, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.Nil(t, p.ResendAppleProfileUUID)
	require.Nil(t, p.ResendWindowsProfileUUID)

	t.Run("profile belonging to another team is rejected", func(t *testing.T) {
		saved := *p
		saved.ResendAppleProfileUUID = &team2Prof.ProfileUUID
		err := ds.SavePolicy(ctx, &saved, false, false)
		require.Error(t, err)
		var bre *fleet.BadRequestError
		require.ErrorAs(t, err, &bre)
		require.Contains(t, bre.Message, "does not belong to fleet ID")
	})

	t.Run("both columns at once is rejected", func(t *testing.T) {
		// Guarded by the ck_policies_resend_profile_uuid check constraint.
		saved := *p
		saved.ResendAppleProfileUUID = &appleProf.ProfileUUID
		saved.ResendWindowsProfileUUID = &winProf.ProfileUUID
		require.Error(t, ds.SavePolicy(ctx, &saved, false, false))
	})

	t.Run("global policy rejects a resend profile", func(t *testing.T) {
		// On create.
		_, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
			Name:        "global resend policy",
			Query:       "SELECT 1;",
			ProfileUUID: &appleProf.ProfileUUID,
		})
		require.ErrorIs(t, err, errProfileUUIDOnGlobalPolicy)

		// And on save.
		gp, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
			Name:  "global no resend policy",
			Query: "SELECT 1;",
		})
		require.NoError(t, err)
		gp.ResendAppleProfileUUID = &appleProf.ProfileUUID
		require.ErrorIs(t, ds.SavePolicy(ctx, gp, false, false), errProfileUUIDOnGlobalPolicy)
	})
}

func testResendProfileAutomationFilter(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Tybalt", "tybalt@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team resend automation filter"})
	require.NoError(t, err)

	appleProf, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "filter-apple-profile",
		Identifier:   "com.example.filter-apple-profile",
		Mobileconfig: []byte("<plist></plist>"),
		TeamID:       &team1.ID,
	}, nil)
	require.NoError(t, err)
	winProf, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "filter-windows-profile",
		SyncML: []byte("<Replace></Replace>"),
		TeamID: &team1.ID,
	}, nil)
	require.NoError(t, err)

	applePolicy, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        "filter apple resend",
		Query:       "SELECT 1;",
		ProfileUUID: &appleProf.ProfileUUID,
	})
	require.NoError(t, err)
	winPolicy, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:        "filter windows resend",
		Query:       "SELECT 1;",
		ProfileUUID: &winProf.ProfileUUID,
	})
	require.NoError(t, err)
	// A policy with a different automation, which must be filtered out.
	script, err := ds.NewScript(ctx, &fleet.Script{
		TeamID:         &team1.ID,
		Name:           "filter-hello-world.sh",
		ScriptContents: "echo 'Hello World'",
	})
	require.NoError(t, err)
	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:     "filter script",
		Query:    "SELECT 1;",
		ScriptID: &script.ID,
	})
	require.NoError(t, err)
	// And one with no automation at all.
	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "filter none",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	opts := fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderAscending}

	// Unfiltered, all four are listed.
	all, _, err := ds.ListTeamPolicies(ctx, team1.ID, opts, fleet.ListOptions{}, fleet.PolicyAutomationTypeNone, "")
	require.NoError(t, err)
	require.Len(t, all, 4)

	// The "profiles" automation type returns both the Apple- and Windows-backed policies.
	profiles, _, err := ds.ListTeamPolicies(ctx, team1.ID, opts, fleet.ListOptions{}, fleet.PolicyAutomationTypeProfiles, "")
	require.NoError(t, err)
	require.Len(t, profiles, 2)
	assert.Equal(t, applePolicy.ID, profiles[0].ID)
	assert.Equal(t, winPolicy.ID, profiles[1].ID)

	count, err := ds.CountPolicies(ctx, &team1.ID, "", fleet.PolicyAutomationTypeProfiles, "")
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// The "scripts" automation type must not pick up the profile policies.
	scripts, _, err := ds.ListTeamPolicies(ctx, team1.ID, opts, fleet.ListOptions{}, fleet.PolicyAutomationTypeScripts, "")
	require.NoError(t, err)
	require.Len(t, scripts, 1)
	assert.Equal(t, "filter script", scripts[0].Name)
}

func testApplyPolicySpecWithInstallers(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "User1", "user1@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	newHost := func(name string, teamID *uint, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   ptr.String(uuid.New().String()),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(uuid.New().String()),
			UUID:            uuid.New().String(),
			Hostname:        name,
			TeamID:          teamID,
			Platform:        platform,
		})
		require.NoError(t, err)
		return h
	}

	host1Team1 := newHost("host1Team1", &team1.ID, "darwin")

	tfr1, err := fleet.NewTempFileReader(strings.NewReader("hello1"), t.TempDir)
	require.NoError(t, err)
	installer1ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1;",
		PostInstallScript: "world1",
		InstallerFile:     tfr1,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	installer1, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer1ID)
	require.NoError(t, err)
	require.NotNil(t, installer1.TitleID)
	tfr2, err := fleet.NewTempFileReader(strings.NewReader("hello2"), t.TempDir)
	require.NoError(t, err)
	installer2ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello2",
		PreInstallQuery:   "SELECT 2;",
		PostInstallScript: "world2",
		InstallerFile:     tfr2,
		StorageID:         "storage2",
		Filename:          "file2",
		Title:             "file2",
		Version:           "1.0",
		Source:            "deb_packages",
		UserID:            user1.ID,
		TeamID:            &team2.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	installer2, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer2ID)
	require.NoError(t, err)
	require.NotNil(t, installer2.TitleID)
	tfr3, err := fleet.NewTempFileReader(strings.NewReader("hello3"), t.TempDir)
	require.NoError(t, err)
	installer3ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello3",
		PreInstallQuery:   "SELECT 3;",
		PostInstallScript: "world3",
		InstallerFile:     tfr3,
		StorageID:         "storage3",
		Filename:          "file3",
		Title:             "file3",
		Version:           "1.0",
		Source:            "rpm_packages",
		UserID:            user1.ID,
		TeamID:            nil,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	installer3, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer3ID)
	require.NoError(t, err)
	require.NotNil(t, installer3.TitleID)
	// Another installer on team1 to test changing installers.
	tfr5, err := fleet.NewTempFileReader(strings.NewReader("hello5"), t.TempDir)
	require.NoError(t, err)
	installer5ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello5",
		PreInstallQuery:   "SELECT 5;",
		PostInstallScript: "world5",
		InstallerFile:     tfr5,
		StorageID:         "storage5",
		Filename:          "file5",
		Title:             "file5",
		Version:           "1.0",
		Source:            "programs",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	installer5, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer5ID)
	require.NoError(t, err)
	require.NotNil(t, installer5.TitleID)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create VPP apps
	va1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)
	va2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp2", BundleIdentifier: "com.app.vpp2",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_2", Platform: fleet.MacOSPlatform}},
	}, &team2.ID, nil)
	require.NoError(t, err)
	va1NoTeam, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.vpp1",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_1", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)

	// Installers cannot be assigned to global policies.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Global policy",
			Query:           "SELECT 1;",
			Description:     "Description",
			Resolution:      "Resolution",
			Team:            "",
			Platform:        "darwin",
			SoftwareTitleID: installer1.TitleID,
		},
	})
	require.Error(t, err)
	require.ErrorIs(t, err, errSoftwareTitleIDOnGlobalPolicy)

	// Apply two team policies associated to two installers and a "No team" policy associated to an installer.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: installer1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "Team policy 2",
			Query:           "SELECT 2;",
			Description:     "Description 2",
			Resolution:      "Resolution 2",
			Team:            "team2",
			Platform:        "linux",
			SoftwareTitleID: installer2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "No team policy 3",
			Query:           "SELECT 3;",
			Description:     "Description 3",
			Resolution:      "Resolution 3",
			Team:            fleet.DisplayNameNoTeam,
			Platform:        "linux",
			SoftwareTitleID: installer3.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: &va1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 2",
			Query:           "SELECT 2;",
			Description:     "Description 2",
			Resolution:      "Resolution 2",
			Team:            "team2",
			Platform:        "linux",
			SoftwareTitleID: &va2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP No team policy 3",
			Query:           "SELECT 3;",
			Description:     "Description 3",
			Resolution:      "Resolution 3",
			Team:            fleet.DisplayNameNoTeam,
			Platform:        "linux",
			SoftwareTitleID: &va1NoTeam.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	team1Policies, _, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team1Policies, 2)

	require.NotNil(t, team1Policies[0].SoftwareInstallerID)
	require.NotNil(t, team1Policies[1].VPPAppsTeamsID)
	policy1Team1 := team1Policies[0]
	require.Equal(t, installer1.InstallerID, *team1Policies[0].SoftwareInstallerID)
	vppPolicy1Team1 := team1Policies[1]
	va1Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, va1.TitleID)
	require.NoError(t, err)
	require.Equal(t, va1Meta.VPPAppsTeamsID, *vppPolicy1Team1.VPPAppsTeamsID)

	team2Policies, _, err := ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team2Policies, 2)
	require.NotNil(t, team2Policies[0].SoftwareInstallerID)
	require.Equal(t, installer2.InstallerID, *team2Policies[0].SoftwareInstallerID)
	vppPolicy2Team2 := team2Policies[1]
	va2Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, va2.TitleID)
	require.NoError(t, err)
	require.Equal(t, va2Meta.VPPAppsTeamsID, *vppPolicy2Team2.VPPAppsTeamsID)

	noTeamPolicies, _, err := ds.ListTeamPolicies(ctx, fleet.PolicyNoTeamID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, noTeamPolicies, 2)
	require.NotNil(t, noTeamPolicies[0].SoftwareInstallerID)
	require.Equal(t, installer3.InstallerID, *noTeamPolicies[0].SoftwareInstallerID)
	vppNoTeamPolicy := noTeamPolicies[1]
	vNoTeamMeta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, ptr.Uint(0), va1NoTeam.TitleID)
	require.NoError(t, err)
	require.Equal(t, vNoTeamMeta.VPPAppsTeamsID, *vppNoTeamPolicy.VPPAppsTeamsID)

	// Record policy execution on policy1Team1.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1Team1, map[uint]*bool{
		policy1Team1.ID:    ptr.Bool(false),
		vppPolicy1Team1.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)
	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)

	// Unset software installer from "Team policy 1" and the VPP policy.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: nil,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: nil,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	team1Policies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team1Policies, 2)
	require.Nil(t, team1Policies[0].SoftwareInstallerID)
	require.Nil(t, team1Policies[1].VPPAppsTeamsID)
	// Should not clear results because we've cleared not changed/set-new installer.
	require.Equal(t, uint(1), team1Policies[0].FailingHostCount)
	require.Equal(t, uint(1), team1Policies[1].FailingHostCount)

	// Set "Team policy 1" to a software installer on team2.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: installer2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.Error(t, err)
	var notFoundErr *common_mysql.NotFoundError
	require.ErrorAs(t, err, &notFoundErr)

	// Set "Team policy 1" to a VPP app on team2.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: &va2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &notFoundErr)

	// Set "No team policy 3" to a software installer on team2.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "No team policy 3",
			Query:           "SELECT 3;",
			Description:     "Description 3",
			Resolution:      "Resolution 3",
			Team:            fleet.DisplayNameNoTeam,
			Platform:        "darwin",
			SoftwareTitleID: installer2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &notFoundErr)

	// Set "No Team policy 3" to a VPP app on team2.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "No team policy 3",
			Query:           "SELECT 3;",
			Description:     "Description 3",
			Resolution:      "Resolution 3",
			Team:            fleet.DisplayNameNoTeam,
			Platform:        "darwin",
			SoftwareTitleID: &va2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &notFoundErr)

	// Set "Team policy 1" to a software title that doesn't exist.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: ptr.Uint(999_999),
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &notFoundErr)

	// Set "No team policy 3" to a software title that doesn't exist.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "No team policy 3",
			Query:           "SELECT 3;",
			Description:     "Description 3",
			Resolution:      "Resolution 3",
			Team:            fleet.DisplayNameNoTeam,
			Platform:        "darwin",
			SoftwareTitleID: ptr.Uint(999_999),
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &notFoundErr)

	// Unset software installer from "Team policy 2" using 0.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 2",
			Query:           "SELECT 2;",
			Description:     "Description 2",
			Resolution:      "Resolution 2",
			Team:            "team2",
			Platform:        "linux",
			SoftwareTitleID: ptr.Uint(0),
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	team2Policies, _, err = ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team2Policies, 2)
	require.Nil(t, team2Policies[0].SoftwareInstallerID)
	require.Equal(t, va2Meta.VPPAppsTeamsID, *team2Policies[1].VPPAppsTeamsID) // stays set since Apply doesn't delete

	// Apply team policies associated to two installers (again, with two installers with the same title), and same with VPP apps
	tfr4, err := fleet.NewTempFileReader(strings.NewReader("hello3"), t.TempDir)
	require.NoError(t, err)
	installer4ID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello3",
		PreInstallQuery:   "SELECT 3;",
		PostInstallScript: "world3",
		InstallerFile:     tfr4,
		StorageID:         "storage3",
		Filename:          "file1",
		Title:             "file1", // same title as installer1.
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team2.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	installer4, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer4ID)
	require.NoError(t, err)
	require.NotNil(t, installer2.TitleID)
	va4Team2, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp4", BundleIdentifier: "com.app.vpp4",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_4", Platform: fleet.MacOSPlatform}},
	}, &team2.ID, nil)
	require.NoError(t, err)

	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: installer1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "Team policy 2",
			Query:           "SELECT 2;",
			Description:     "Description 2",
			Resolution:      "Resolution 2",
			Team:            "team2",
			Platform:        "linux",
			SoftwareTitleID: installer4.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: &va1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 2",
			Query:           "SELECT 2;",
			Description:     "Description 2",
			Resolution:      "Resolution 2",
			Team:            "team2",
			Platform:        "linux",
			SoftwareTitleID: &va4Team2.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	team1Policies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team1Policies, 2)
	require.NotNil(t, team1Policies[0].SoftwareInstallerID)
	require.Equal(t, installer1.InstallerID, *team1Policies[0].SoftwareInstallerID)
	require.NotNil(t, team1Policies[1].VPPAppsTeamsID)
	require.NoError(t, err)
	require.Equal(t, va1Meta.VPPAppsTeamsID, *team1Policies[1].VPPAppsTeamsID)

	// Should clear results because we've are setting an installer.
	require.Equal(t, uint(0), team1Policies[0].FailingHostCount)
	countBiggerThanZero := true
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&countBiggerThanZero,
			`SELECT COUNT(*) > 0 FROM policy_membership WHERE policy_id = ?`,
			team1Policies[0].ID,
		)
	})
	require.False(t, countBiggerThanZero)
	team2Policies, _, err = ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team2Policies, 2)
	require.NotNil(t, team2Policies[0].SoftwareInstallerID)
	require.Equal(t, installer4.InstallerID, *team2Policies[0].SoftwareInstallerID)
	require.NotNil(t, team2Policies[1].VPPAppsTeamsID)
	va4Team2Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team2.ID, va4Team2.TitleID)
	require.NoError(t, err)
	require.Equal(t, va4Team2Meta.VPPAppsTeamsID, *team2Policies[1].VPPAppsTeamsID)

	// Record policy execution on policy1Team1 + VPP equivalent to test that setting the same installer won't clear results.
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1Team1, map[uint]*bool{
		policy1Team1.ID:    ptr.Bool(false),
		vppPolicy1Team1.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)
	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: installer1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: &va1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	team1Policies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team1Policies, 2)
	require.Equal(t, uint(1), team1Policies[0].FailingHostCount)
	countBiggerThanZero = false
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&countBiggerThanZero,
			`SELECT COUNT(*) > 0 FROM policy_membership WHERE policy_id = ?`,
			team1Policies[0].ID,
		)
	})
	require.True(t, countBiggerThanZero)
	require.Equal(t, uint(1), team1Policies[1].FailingHostCount)
	countBiggerThanZero = false
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&countBiggerThanZero,
			`SELECT COUNT(*) > 0 FROM policy_membership WHERE policy_id = ?`,
			team1Policies[1].ID,
		)
	})
	require.True(t, countBiggerThanZero)

	va4Team1, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp4", BundleIdentifier: "com.app.vpp4",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_vpp_app_4", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)

	// Now change the installer, should clear results.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:            "Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: installer5.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
		{
			Name:            "VPP Team policy 1",
			Query:           "SELECT 1;",
			Description:     "Description 1",
			Resolution:      "Resolution 1",
			Team:            "team1",
			Platform:        "darwin",
			SoftwareTitleID: &va4Team1.TitleID,
			Type:            fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	team1Policies, _, err = ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, team1Policies, 2)
	require.Equal(t, uint(0), team1Policies[0].FailingHostCount)
	countBiggerThanZero = true
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&countBiggerThanZero,
			`SELECT COUNT(*) > 0 FROM policy_membership WHERE policy_id = ?`,
			team1Policies[0].ID,
		)
	})
	require.False(t, countBiggerThanZero)
	require.Equal(t, uint(0), team1Policies[1].FailingHostCount)
	countBiggerThanZero = true
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q,
			&countBiggerThanZero,
			`SELECT COUNT(*) > 0 FROM policy_membership WHERE policy_id = ?`,
			team1Policies[1].ID,
		)
	})
	require.False(t, countBiggerThanZero)
}

func testTeamPoliciesNoTeam(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	newHost := func(name string, teamID *uint, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   ptr.String(uuid.New().String()),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         ptr.String(uuid.New().String()),
			UUID:            uuid.New().String(),
			Hostname:        name,
			TeamID:          teamID,
			Platform:        platform,
		})
		require.NoError(t, err)
		return h
	}

	host0NoTeam := newHost("host0NoTeam", nil, "darwin")
	host1Team1 := newHost("host1Team1", &team1.ID, "darwin")
	host2Team1 := newHost("host2Team1", &team1.ID, "linux")
	host3Team2 := newHost("host1Team1", &team2.ID, "windows")
	host5NoTeam := newHost("host5NoTeam", nil, "windows")

	policy0NoTeam, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy0NoTeam",
		Query: "SELECT 0;",
	})
	require.NoError(t, err)
	require.NotNil(t, policy0NoTeam.TeamID)
	require.Equal(t, fleet.PolicyNoTeamID, *policy0NoTeam.TeamID)
	tp, err := ds.TeamPolicy(ctx, fleet.PolicyNoTeamID, policy0NoTeam.ID)
	require.NoError(t, err)
	require.Equal(t, tp, policy0NoTeam)

	policy1Team1, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy1Team1",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)
	policy2Team2, err := ds.NewTeamPolicy(ctx, team2.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy2Team2",
		Query: "SELECT 2;",
	})
	require.NoError(t, err)
	policy3NoTeam, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy3NoTeam",
		Query: "SELECT 3;",
	})
	require.NoError(t, err)
	policy4Team2, err := ds.NewTeamPolicy(ctx, team2.ID, &user1.ID, fleet.PolicyPayload{
		Name:  "policy4Team2",
		Query: "SELECT 4;",
	})
	require.NoError(t, err)

	globalPolicy1, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "globalPolicy1",
		Query: "SELECT gp1;",
	})
	require.NoError(t, err)
	globalPolicy2, err := ds.NewGlobalPolicy(ctx, &user1.ID, fleet.PolicyPayload{
		Name:  "globalPolicy2",
		Query: "SELECT gp2;",
	})
	require.NoError(t, err)

	// Results for host0NoTeam
	_, err = ds.RecordPolicyQueryExecutions(ctx, host0NoTeam, map[uint]*bool{
		globalPolicy1.ID: ptr.Bool(false),
		globalPolicy2.ID: ptr.Bool(false),
		policy0NoTeam.ID: ptr.Bool(true),
		policy3NoTeam.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	// Results for host1Team1
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1Team1, map[uint]*bool{
		globalPolicy1.ID: ptr.Bool(true),
		globalPolicy2.ID: nil, // failed to execute, e.g. typo on SQL.
		policy1Team1.ID:  ptr.Bool(true),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	// Results for host2Team1
	_, err = ds.RecordPolicyQueryExecutions(ctx, host2Team1, map[uint]*bool{
		globalPolicy1.ID: ptr.Bool(false),
		globalPolicy2.ID: ptr.Bool(true),
		policy1Team1.ID:  ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	// Results for host3Team2
	_, err = ds.RecordPolicyQueryExecutions(ctx, host3Team2, map[uint]*bool{
		globalPolicy1.ID: ptr.Bool(true),
		policy2Team2.ID:  ptr.Bool(true),
		policy4Team2.ID:  ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	// Results for host5NoTeam
	_, err = ds.RecordPolicyQueryExecutions(ctx, host5NoTeam, map[uint]*bool{
		globalPolicy1.ID: ptr.Bool(true),
		globalPolicy2.ID: ptr.Bool(false),
		policy0NoTeam.ID: ptr.Bool(false),
		policy3NoTeam.ID: ptr.Bool(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)

	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)

	// Tests on global domain.
	globalPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, globalPolicies, 2)
	require.Equal(t, globalPolicy1.ID, globalPolicies[0].ID)
	require.Equal(t, uint(2), globalPolicies[0].FailingHostCount)
	require.Equal(t, uint(3), globalPolicies[0].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, globalPolicies[1].ID)
	require.Equal(t, uint(2), globalPolicies[1].FailingHostCount)
	require.Equal(t, uint(1), globalPolicies[1].PassingHostCount)
	ids := make([]uint, 0, len(globalPolicies))
	for _, globalPolicy := range globalPolicies {
		p, err := ds.Policy(ctx, globalPolicy.ID)
		require.NoError(t, err)
		require.Equal(t, p, globalPolicy)
		ids = append(ids, globalPolicy.ID)
	}
	c, err := ds.CountPolicies(ctx, nil, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 2, c)
	globalPoliciesByID, err := ds.PoliciesByID(ctx, ids)
	require.NoError(t, err)
	require.Len(t, globalPoliciesByID, 2)
	require.Equal(t, globalPoliciesByID[globalPolicies[0].ID], globalPolicies[0])
	require.Equal(t, globalPoliciesByID[globalPolicies[1].ID], globalPolicies[1])

	// Tests on team1 domain.
	teamPolicies, inheritedPolicies, err := ds.ListTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	require.Equal(t, policy1Team1.ID, teamPolicies[0].ID)
	require.Equal(t, uint(1), teamPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), teamPolicies[0].PassingHostCount)
	require.Len(t, inheritedPolicies, 2)
	require.Equal(t, globalPolicy1.ID, inheritedPolicies[0].ID)
	require.Equal(t, uint(1), inheritedPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), inheritedPolicies[0].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, inheritedPolicies[1].ID)
	require.Equal(t, uint(0), inheritedPolicies[1].FailingHostCount)
	require.Equal(t, uint(1), inheritedPolicies[1].PassingHostCount)
	ids = make([]uint, 0, len(teamPolicies))
	for _, teamPolicy := range teamPolicies {
		p, err := ds.Policy(ctx, teamPolicy.ID)
		require.NoError(t, err)
		require.Equal(t, p, teamPolicy)
		ids = append(ids, teamPolicy.ID)
	}
	teamPoliciesByID, err := ds.PoliciesByID(ctx, ids)
	require.NoError(t, err)
	require.Len(t, teamPoliciesByID, 1)
	require.Equal(t, teamPoliciesByID[teamPolicies[0].ID], teamPolicies[0])
	c, err = ds.CountMergedTeamPolicies(ctx, team1.ID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 3, c)
	c, err = ds.CountPolicies(ctx, &team1.ID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, c)
	mergedTeamPolicies, err := ds.ListMergedTeamPolicies(ctx, team1.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, mergedTeamPolicies, 3)
	require.Equal(t, policy1Team1.ID, mergedTeamPolicies[0].ID)
	require.Equal(t, uint(1), mergedTeamPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[0].PassingHostCount)
	require.Equal(t, globalPolicy1.ID, mergedTeamPolicies[1].ID)
	require.Equal(t, uint(1), mergedTeamPolicies[1].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[1].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, mergedTeamPolicies[2].ID)
	require.Equal(t, uint(0), mergedTeamPolicies[2].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[2].PassingHostCount)

	// Tests on team2 domain.
	teamPolicies, inheritedPolicies, err = ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 2)
	require.Equal(t, policy2Team2.ID, teamPolicies[0].ID)
	require.Equal(t, uint(0), teamPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), teamPolicies[0].PassingHostCount)
	require.Equal(t, policy4Team2.ID, teamPolicies[1].ID)
	require.Equal(t, uint(1), teamPolicies[1].FailingHostCount)
	require.Equal(t, uint(0), teamPolicies[1].PassingHostCount)
	require.Len(t, inheritedPolicies, 2)
	require.Equal(t, globalPolicy1.ID, inheritedPolicies[0].ID)
	require.Equal(t, uint(0), inheritedPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), inheritedPolicies[0].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, inheritedPolicies[1].ID)
	require.Equal(t, uint(0), inheritedPolicies[1].FailingHostCount)
	require.Equal(t, uint(0), inheritedPolicies[1].PassingHostCount)
	ids = make([]uint, 0, len(teamPolicies))
	for _, teamPolicy := range teamPolicies {
		p, err := ds.Policy(ctx, teamPolicy.ID)
		require.NoError(t, err)
		require.Equal(t, p, teamPolicy)
		ids = append(ids, teamPolicy.ID)
	}
	teamPoliciesByID, err = ds.PoliciesByID(ctx, ids)
	require.NoError(t, err)
	require.Len(t, teamPoliciesByID, 2)
	require.Equal(t, teamPoliciesByID[teamPolicies[0].ID], teamPolicies[0])
	require.Equal(t, teamPoliciesByID[teamPolicies[1].ID], teamPolicies[1])
	c, err = ds.CountMergedTeamPolicies(ctx, team2.ID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 4, c)
	c, err = ds.CountPolicies(ctx, &team2.ID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 2, c)
	mergedTeamPolicies, err = ds.ListMergedTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, mergedTeamPolicies, 4)
	require.Equal(t, policy2Team2.ID, mergedTeamPolicies[0].ID)
	require.Equal(t, uint(0), mergedTeamPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[0].PassingHostCount)
	require.Equal(t, policy4Team2.ID, mergedTeamPolicies[1].ID)
	require.Equal(t, uint(1), mergedTeamPolicies[1].FailingHostCount)
	require.Equal(t, uint(0), mergedTeamPolicies[1].PassingHostCount)
	require.Equal(t, globalPolicy1.ID, mergedTeamPolicies[2].ID)
	require.Equal(t, uint(0), mergedTeamPolicies[2].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[2].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, mergedTeamPolicies[3].ID)
	require.Equal(t, uint(0), mergedTeamPolicies[3].FailingHostCount)
	require.Equal(t, uint(0), mergedTeamPolicies[3].PassingHostCount)

	// Tests on "No team" domain.
	teamPolicies, inheritedPolicies, err = ds.ListTeamPolicies(ctx, fleet.PolicyNoTeamID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 2)
	require.Equal(t, policy0NoTeam.ID, teamPolicies[0].ID)
	require.Equal(t, uint(1), teamPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), teamPolicies[0].PassingHostCount)
	require.Equal(t, policy3NoTeam.ID, teamPolicies[1].ID)
	require.Equal(t, uint(2), teamPolicies[1].FailingHostCount)
	require.Equal(t, uint(0), teamPolicies[1].PassingHostCount)
	require.Len(t, inheritedPolicies, 2)
	require.Equal(t, globalPolicy1.ID, inheritedPolicies[0].ID)
	require.Equal(t, uint(1), inheritedPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), inheritedPolicies[0].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, inheritedPolicies[1].ID)
	require.Equal(t, uint(2), inheritedPolicies[1].FailingHostCount)
	require.Equal(t, uint(0), inheritedPolicies[1].PassingHostCount)
	ids = make([]uint, 0, len(teamPolicies))
	for _, teamPolicy := range teamPolicies {
		p, err := ds.Policy(ctx, teamPolicy.ID)
		require.NoError(t, err)
		require.Equal(t, p, teamPolicy)
		ids = append(ids, teamPolicy.ID)
	}
	teamPoliciesByID, err = ds.PoliciesByID(ctx, ids)
	require.NoError(t, err)
	require.Len(t, teamPoliciesByID, 2)
	require.Equal(t, teamPoliciesByID[teamPolicies[0].ID], teamPolicies[0])
	require.Equal(t, teamPoliciesByID[teamPolicies[1].ID], teamPolicies[1])
	c, err = ds.CountMergedTeamPolicies(ctx, fleet.PolicyNoTeamID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 4, c)
	c, err = ds.CountPolicies(ctx, new(fleet.PolicyNoTeamID), "", "", "")
	require.NoError(t, err)
	require.Equal(t, 2, c)
	mergedTeamPolicies, err = ds.ListMergedTeamPolicies(ctx, fleet.PolicyNoTeamID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, mergedTeamPolicies, 4)
	require.Equal(t, policy0NoTeam.ID, mergedTeamPolicies[0].ID)
	require.Equal(t, uint(1), mergedTeamPolicies[0].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[0].PassingHostCount)
	require.Equal(t, policy3NoTeam.ID, mergedTeamPolicies[1].ID)
	require.Equal(t, uint(2), mergedTeamPolicies[1].FailingHostCount)
	require.Equal(t, uint(0), mergedTeamPolicies[1].PassingHostCount)
	require.Equal(t, globalPolicy1.ID, mergedTeamPolicies[2].ID)
	require.Equal(t, uint(1), mergedTeamPolicies[2].FailingHostCount)
	require.Equal(t, uint(1), mergedTeamPolicies[2].PassingHostCount)
	require.Equal(t, globalPolicy2.ID, mergedTeamPolicies[3].ID)
	require.Equal(t, uint(2), mergedTeamPolicies[3].FailingHostCount)
	require.Equal(t, uint(0), mergedTeamPolicies[3].PassingHostCount)

	// Test ListPoliciesForHost and PolicyQueriesForHost for host0NoTeam.
	host0Policies, err := ds.ListPoliciesForHost(ctx, host0NoTeam)
	require.NoError(t, err)
	require.Len(t, host0Policies, 4)
	require.Equal(t, globalPolicy1.ID, host0Policies[0].ID)
	require.Equal(t, "fail", host0Policies[0].Response)
	require.Equal(t, globalPolicy2.ID, host0Policies[1].ID)
	require.Equal(t, "fail", host0Policies[1].Response)
	require.Equal(t, policy3NoTeam.ID, host0Policies[2].ID)
	require.Equal(t, "fail", host0Policies[2].Response)
	require.Equal(t, policy0NoTeam.ID, host0Policies[3].ID)
	require.Equal(t, "pass", host0Policies[3].Response)
	host0PolicyQueries, err := ds.PolicyQueriesForHost(ctx, host0NoTeam)
	require.NoError(t, err)
	require.Len(t, host0PolicyQueries, 4)
	require.Equal(t, "SELECT gp1;", host0PolicyQueries[strconv.FormatUint(uint64(globalPolicy1.ID), 10)])
	require.Equal(t, "SELECT gp2;", host0PolicyQueries[strconv.FormatUint(uint64(globalPolicy2.ID), 10)])
	require.Equal(t, "SELECT 0;", host0PolicyQueries[strconv.FormatUint(uint64(policy0NoTeam.ID), 10)])
	require.Equal(t, "SELECT 3;", host0PolicyQueries[strconv.FormatUint(uint64(policy3NoTeam.ID), 10)])

	// Test ListPoliciesForHost and PolicyQueriesForHost for host1Team1.
	host1Policies, err := ds.ListPoliciesForHost(ctx, host1Team1)
	require.NoError(t, err)
	require.Len(t, host1Policies, 3)
	require.Equal(t, globalPolicy2.ID, host1Policies[0].ID)
	require.Equal(t, "", host1Policies[0].Response)
	require.Equal(t, globalPolicy1.ID, host1Policies[1].ID)
	require.Equal(t, "pass", host1Policies[1].Response)
	require.Equal(t, policy1Team1.ID, host1Policies[2].ID)
	require.Equal(t, "pass", host1Policies[2].Response)
	host1PolicyQueries, err := ds.PolicyQueriesForHost(ctx, host1Team1)
	require.NoError(t, err)
	require.Len(t, host1PolicyQueries, 3)
	require.Equal(t, "SELECT gp1;", host1PolicyQueries[strconv.FormatUint(uint64(globalPolicy1.ID), 10)])
	require.Equal(t, "SELECT gp2;", host1PolicyQueries[strconv.FormatUint(uint64(globalPolicy2.ID), 10)])
	require.Equal(t, "SELECT 1;", host1PolicyQueries[strconv.FormatUint(uint64(policy1Team1.ID), 10)])

	// Test ListPoliciesForHost and PolicyQueriesForHost for host2Team1.
	host2Policies, err := ds.ListPoliciesForHost(ctx, host2Team1)
	require.NoError(t, err)
	require.Len(t, host2Policies, 3)
	require.Equal(t, globalPolicy1.ID, host2Policies[0].ID)
	require.Equal(t, "fail", host2Policies[0].Response)
	require.Equal(t, policy1Team1.ID, host2Policies[1].ID)
	require.Equal(t, "fail", host2Policies[1].Response)
	require.Equal(t, globalPolicy2.ID, host2Policies[2].ID)
	require.Equal(t, "pass", host2Policies[2].Response)
	host2PolicyQueries, err := ds.PolicyQueriesForHost(ctx, host2Team1)
	require.NoError(t, err)
	require.Len(t, host2PolicyQueries, 3)
	require.Equal(t, "SELECT gp1;", host2PolicyQueries[strconv.FormatUint(uint64(globalPolicy1.ID), 10)])
	require.Equal(t, "SELECT gp2;", host2PolicyQueries[strconv.FormatUint(uint64(globalPolicy2.ID), 10)])
	require.Equal(t, "SELECT 1;", host2PolicyQueries[strconv.FormatUint(uint64(policy1Team1.ID), 10)])

	// Test ListPoliciesForHost and PolicyQueriesForHost for host3Team2.
	host3Policies, err := ds.ListPoliciesForHost(ctx, host3Team2)
	require.NoError(t, err)
	require.Len(t, host3Policies, 4)
	require.Equal(t, policy4Team2.ID, host3Policies[0].ID)
	require.Equal(t, "fail", host3Policies[0].Response)
	require.Equal(t, globalPolicy2.ID, host3Policies[1].ID)
	require.Equal(t, "", host3Policies[1].Response)
	require.Equal(t, globalPolicy1.ID, host3Policies[2].ID)
	require.Equal(t, "pass", host3Policies[2].Response)
	require.Equal(t, policy2Team2.ID, host3Policies[3].ID)
	require.Equal(t, "pass", host3Policies[3].Response)
	host3PolicyQueries, err := ds.PolicyQueriesForHost(ctx, host3Team2)
	require.NoError(t, err)
	require.Len(t, host3PolicyQueries, 4)
	require.Equal(t, "SELECT gp1;", host3PolicyQueries[strconv.FormatUint(uint64(globalPolicy1.ID), 10)])
	require.Equal(t, "SELECT gp2;", host3PolicyQueries[strconv.FormatUint(uint64(globalPolicy2.ID), 10)])
	require.Equal(t, "SELECT 2;", host3PolicyQueries[strconv.FormatUint(uint64(policy2Team2.ID), 10)])
	require.Equal(t, "SELECT 4;", host3PolicyQueries[strconv.FormatUint(uint64(policy4Team2.ID), 10)])

	// Test ListPoliciesForHost and PolicyQueriesForHost for host5NoTeam.
	host5Policies, err := ds.ListPoliciesForHost(ctx, host5NoTeam)
	require.NoError(t, err)
	require.Len(t, host5Policies, 4)
	require.Equal(t, globalPolicy2.ID, host5Policies[0].ID)
	require.Equal(t, "fail", host5Policies[0].Response)
	require.Equal(t, policy0NoTeam.ID, host5Policies[1].ID)
	require.Equal(t, "fail", host5Policies[1].Response)
	require.Equal(t, policy3NoTeam.ID, host5Policies[2].ID)
	require.Equal(t, "fail", host5Policies[2].Response)
	require.Equal(t, globalPolicy1.ID, host5Policies[3].ID)
	require.Equal(t, "pass", host5Policies[3].Response)
	host5PolicyQueries, err := ds.PolicyQueriesForHost(ctx, host5NoTeam)
	require.NoError(t, err)
	require.Len(t, host5PolicyQueries, 4)
	require.Equal(t, "SELECT gp1;", host5PolicyQueries[strconv.FormatUint(uint64(globalPolicy1.ID), 10)])
	require.Equal(t, "SELECT gp2;", host5PolicyQueries[strconv.FormatUint(uint64(globalPolicy2.ID), 10)])
	require.Equal(t, "SELECT 0;", host5PolicyQueries[strconv.FormatUint(uint64(policy0NoTeam.ID), 10)])
	require.Equal(t, "SELECT 3;", host5PolicyQueries[strconv.FormatUint(uint64(policy3NoTeam.ID), 10)])
}

func testPoliciesBySoftwareTitleID(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	policy1 := newTestPolicy(t, ds, user1, "policy 1", "darwin", &team1.ID)
	policy2 := newTestPolicy(t, ds, user1, "policy 2", "darwin", &team2.ID)

	// Get policies for an invalid title ID
	policies, err := ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{999}, team1.ID)
	require.NoError(t, err)
	require.Empty(t, policies)

	installer, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)

	// Associate an installer to policy 1 on team 1.
	installer1ID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	policy1.SoftwareInstallerID = ptr.Uint(installer1ID)
	err = ds.SavePolicy(context.Background(), policy1, false, false)
	require.NoError(t, err)

	// Associate an installer to policy 2 on team 2.
	installer2ID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage2",
		Filename:          "file2",
		Title:             "file2",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team2.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	policy2.SoftwareInstallerID = ptr.Uint(installer2ID)
	err = ds.SavePolicy(context.Background(), policy2, false, false)
	require.NoError(t, err)

	// get the software installer metadata as we will need the associated software title ids.
	installer1, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer1ID)
	require.NoError(t, err)
	require.NotNil(t, installer1.TitleID)
	installer2, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer2ID)
	require.NoError(t, err)
	require.NotNil(t, installer2.TitleID)

	// software title 1 should have policy 1 when filtering by team 1
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer1.TitleID}, team1.ID)
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, policy1.ID, policies[0].ID)
	require.Equal(t, policy1.Name, policies[0].Name)
	// InstallerID is the join key used by the software-titles list to
	// dispatch policies to the specific package on a multi-package title;
	// verify it's populated so per-package attribution works.
	require.NotNil(t, policies[0].InstallerID)
	require.Equal(t, installer1ID, *policies[0].InstallerID)

	// software title 1 should not have any policies when filtering by team 2
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer1.TitleID}, team2.ID)
	require.NoError(t, err)
	require.Len(t, policies, 0)

	// software title 2 should have policy 2 when filtering by team 2
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer2.TitleID}, team2.ID)
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, policy2.ID, policies[0].ID)
	require.Equal(t, policy2.Name, policies[0].Name)
	require.NotNil(t, policies[0].InstallerID)
	require.Equal(t, installer2ID, *policies[0].InstallerID)

	// software title 2 should not have any policies when filtering by team 1
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer2.TitleID}, team1.ID)
	require.NoError(t, err)
	require.Len(t, policies, 0)

	// software title 2 should not have any policies when filtering by no team
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer2.TitleID}, 0)
	require.NoError(t, err)
	require.Len(t, policies, 0)

	// Associate a couple of installers to policy 3 on no team.
	installer3ID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello noteam",
		PreInstallQuery:   "SELECT 1 from noteam",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage3noteam",
		Filename:          "file3noteam",
		Title:             "file3noteam",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            nil,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	installer4ID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello noteam",
		PreInstallQuery:   "SELECT 1 from noteam",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage4noteam",
		Filename:          "file4noteam",
		Title:             "file4noteam",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            nil,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	policy3 := newTestPolicy(t, ds, user1, "policy 3", "darwin", ptr.Uint(0))
	policy3.SoftwareInstallerID = ptr.Uint(installer3ID)
	err = ds.SavePolicy(context.Background(), policy3, false, false)
	require.NoError(t, err)

	policy4 := newTestPolicy(t, ds, user1, "policy 4", "darwin", ptr.Uint(0))
	policy4.SoftwareInstallerID = ptr.Uint(installer4ID)
	err = ds.SavePolicy(context.Background(), policy4, false, false)
	require.NoError(t, err)

	installer3, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer3ID)
	require.NoError(t, err)
	require.NotNil(t, installer3.TitleID)

	installer4, err := ds.GetSoftwareInstallerMetadataByID(ctx, installer4ID)
	require.NoError(t, err)
	require.NotNil(t, installer3.TitleID)

	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer3.TitleID, *installer4.TitleID}, 0)
	require.NoError(t, err)
	require.Len(t, policies, 2)
	expected := map[uint]fleet.AutomaticInstallPolicy{
		policy3.ID: {ID: policy3.ID, Name: policy3.Name, TitleID: *installer3.TitleID, InstallerID: new(installer3ID), Type: fleet.PolicyTypeDynamic},
		policy4.ID: {ID: policy4.ID, Name: policy4.Name, TitleID: *installer4.TitleID, InstallerID: new(installer4ID), Type: fleet.PolicyTypeDynamic},
	}

	for _, got := range policies {
		require.Equal(t, expected[got.ID], got)
	}

	// performance test for 50_000 title ids, ensure batching works
	megaTitleIDs := make([]uint, 0, 50_000)
	megaTitleIDs = append(megaTitleIDs, *installer3.TitleID)
	for i := uint(0); i < (50_000 - 2); i++ {
		megaTitleIDs = append(megaTitleIDs, *installer4.TitleID+i+1)
	}
	megaTitleIDs = append(megaTitleIDs, *installer4.TitleID)
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, megaTitleIDs, 0)
	require.NoError(t, err)
	require.Len(t, policies, 2)

	// "No team" titles should not have any policies when filtering by team 1
	policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{*installer3.TitleID, *installer4.TitleID}, 1)
	require.NoError(t, err)
	require.Len(t, policies, 0)
}

func testClearAutoInstallPolicyStatusForHost(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1" + t.Name()})
	require.NoError(t, err)
	test.CreateInsertGlobalVPPToken(t, ds)

	// create a regular policy
	policy1 := newTestPolicy(t, ds, user1, "policy 1"+t.Name(), "darwin", &team1.ID)

	// create an automatic install policy
	policy2 := newTestPolicy(t, ds, user1, "policy 2"+t.Name(), "darwin", &team1.ID)
	policy3 := newTestPolicy(t, ds, user1, "policy 3"+t.Name(), "darwin", &team1.ID)

	installer, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installer1ID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		InstallerFile:     installer,
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	policy2.SoftwareInstallerID = ptr.Uint(installer1ID)
	err = ds.SavePolicy(context.Background(), policy2, false, false)
	require.NoError(t, err)

	team1App, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.appy",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_app", Platform: fleet.MacOSPlatform}},
	}, &team1.ID, nil)
	require.NoError(t, err)
	team1Meta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team1.ID, team1App.TitleID)
	require.NoError(t, err)

	policy3.VPPAppsTeamsID = ptr.Uint(team1Meta.VPPAppsTeamsID)
	err = ds.SavePolicy(context.Background(), policy3, false, false)
	require.NoError(t, err)

	// create a host
	host, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   ptr.String(uuid.New().String()),
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         ptr.String(uuid.New().String()),
		UUID:            uuid.New().String(),
		Hostname:        "host" + t.Name(),
		TeamID:          &team1.ID,
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// record a policy run for both policies
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
		policy1.ID: ptr.Bool(true),
		policy2.ID: ptr.Bool(false), // software isn't installed on host, so Fleet should install it
		policy3.ID: ptr.Bool(false), // software isn't installed on host, so Fleet should install it
	}, time.Now(), false, nil)
	require.NoError(t, err)

	hostPolicies, err := ds.ListPoliciesForHost(ctx, host)
	require.NoError(t, err)
	require.Len(t, hostPolicies, 3)
	sort.Slice(hostPolicies, func(i, j int) bool {
		return hostPolicies[i].ID < hostPolicies[j].ID
	})
	require.Equal(t, hostPolicies[0].Response, "pass")
	require.Equal(t, hostPolicies[1].Response, "fail")
	require.Equal(t, hostPolicies[2].Response, "fail")

	// clear status for the installer automatic install policy
	err = ds.ClearSoftwareInstallerAutoInstallPolicyStatusForHosts(ctx, installer1ID, []uint{host.ID})
	require.NoError(t, err)

	// the status should be NULL for the automatic install policy but not the "regular" one
	hostPolicies, err = ds.ListPoliciesForHost(ctx, host)
	require.NoError(t, err)
	require.Len(t, hostPolicies, 3)
	sort.Slice(hostPolicies, func(i, j int) bool {
		return hostPolicies[i].ID < hostPolicies[j].ID
	})
	require.Equal(t, hostPolicies[0].Response, "pass")
	require.Empty(t, hostPolicies[1].Response)
	// policy for VPP app should still be "fail"
	require.Equal(t, hostPolicies[2].Response, "fail")

	// clear status for the vpp app automatic install policy
	err = ds.ClearVPPAppAutoInstallPolicyStatusForHosts(ctx, team1Meta.VPPAppsTeamsID, []uint{host.ID})
	require.NoError(t, err)

	// the status should be NULL for the automatic install policy but not the "regular" one
	hostPolicies, err = ds.ListPoliciesForHost(ctx, host)
	require.NoError(t, err)
	require.Len(t, hostPolicies, 3)
	sort.Slice(hostPolicies, func(i, j int) bool {
		return hostPolicies[i].ID < hostPolicies[j].ID
	})
	require.Equal(t, hostPolicies[0].Response, "pass")
	require.Empty(t, hostPolicies[1].Response)
	require.Empty(t, hostPolicies[2].Response)
}

func testPolicyLabels(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	assertPolicies := func(t *testing.T, havePolicies []*fleet.HostPolicy, wantPolicies []*fleet.Policy, hostName string) {
		haveMap := map[uint]string{}
		wantMap := map[uint]string{}
		missingPolicies := []string{}
		extraPolicies := []string{}
		for _, policy := range havePolicies {
			haveMap[policy.ID] = policy.Name
		}
		for _, policy := range wantPolicies {
			wantMap[policy.ID] = policy.Name
		}
		for _, wantPolicy := range wantPolicies {
			if _, ok := haveMap[wantPolicy.ID]; !ok {
				missingPolicies = append(missingPolicies, wantPolicy.Name)
			}
		}
		for _, havePolicy := range havePolicies {
			if _, ok := wantMap[havePolicy.ID]; !ok {
				extraPolicies = append(extraPolicies, havePolicy.Name)
			}
		}

		if len(missingPolicies) > 0 || len(extraPolicies) > 0 {
			t.Errorf("%s missing policies: %q, extra policies: %q", hostName, missingPolicies, extraPolicies)
		}
	}

	assertQueries := func(t *testing.T, havePolicies map[string]string, wantPolicies []*fleet.Policy, hostName string) {
		haveMap := map[uint]string{}
		wantMap := map[uint]string{}
		missingPolicies := []string{}
		extraPolicies := []string{}
		for policyID := range havePolicies {
			i, err := strconv.Atoi(policyID)
			require.NoError(t, err)
			haveMap[uint(i)] = policyID //nolint:gosec // dismiss G115
		}
		for _, policy := range wantPolicies {
			wantMap[policy.ID] = policy.Name
		}
		for _, wantPolicy := range wantPolicies {
			if _, ok := haveMap[wantPolicy.ID]; !ok {
				missingPolicies = append(missingPolicies, wantPolicy.Name)
			}
		}
		for havePolicy, haveStr := range haveMap {
			if _, ok := wantMap[havePolicy]; !ok {
				extraPolicies = append(extraPolicies, haveStr)
			}
		}

		if len(missingPolicies) > 0 || len(extraPolicies) > 0 {
			t.Errorf("%s missing policies: %q, extra policies: %q", hostName, missingPolicies, extraPolicies)
		}
	}

	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	label1, err := ds.NewLabel(ctx, &fleet.Label{Name: "label1"})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{Name: "label2"})
	require.NoError(t, err)

	// labels.created_at is second-granular, and this test creates its labels and hosts inside one second. A tie reads as
	// "the host has not evaluated this label yet", which correctly withholds every exclude-scoped policy -- not what this
	// test is about. Backdate the labels so the hosts' label_updated_at is unambiguously later.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE labels SET created_at = ? WHERE id IN (?, ?)`,
			time.Now().Add(-time.Minute), label1.ID, label2.ID)
		return err
	})

	hostNoLabels := test.NewHost(t, ds, "host-no-labels", "10.0.0.1", "key1", "uuid1", time.Now())
	hostLabel1 := test.NewHost(t, ds, "host-label1", "10.0.0.2", "key2", "uuid2", time.Now())
	hostLabel2 := test.NewHost(t, ds, "host-label2", "10.0.0.3", "key3", "uuid3", time.Now())
	hostLabelBoth := test.NewHost(t, ds, "host-label-both", "10.0.0.4", "key4", "uuid4", time.Now())

	// Apply da labels
	require.NoError(t, ds.AddLabelsToHost(ctx, hostLabel1.ID, []uint{label1.ID}))
	require.NoError(t, ds.AddLabelsToHost(ctx, hostLabel2.ID, []uint{label2.ID}))
	require.NoError(t, ds.AddLabelsToHost(ctx, hostLabelBoth.ID, []uint{label1.ID, label2.ID}))

	// create our policies
	policyNoLabel := newTestPolicy(t, ds, user1, "policy no label", "", nil)

	policyIncludeLabel1 := newTestPolicy(t, ds, user1, "policy include label1", "", nil)
	policyIncludeLabel1.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: label1.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyIncludeLabel1, false, false))

	policyExcludeLabel2 := newTestPolicy(t, ds, user1, "policy exclude label2", "", nil)
	policyExcludeLabel2.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyExcludeLabel2, false, false))

	policyIncludeBoth := newTestPolicy(t, ds, user1, "policy include both", "", nil)
	policyIncludeBoth.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyIncludeBoth, false, false))

	policyExcludeBoth := newTestPolicy(t, ds, user1, "policy exclude both", "", nil)
	policyExcludeBoth.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyExcludeBoth, false, false))

	policyIncludeAllBoth := newTestPolicy(t, ds, user1, "policy include all both", "", nil)
	policyIncludeAllBoth.LabelsIncludeAll = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyIncludeAllBoth, false, false))

	policyIncludeAllOnly1 := newTestPolicy(t, ds, user1, "policy include all only1", "", nil)
	policyIncludeAllOnly1.LabelsIncludeAll = []fleet.LabelIdent{{LabelName: label1.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyIncludeAllOnly1, false, false))

	// exclude_all: a host is excluded only when it is a member of ALL the listed labels.
	policyExcludeAllBoth := newTestPolicy(t, ds, user1, "policy exclude all both", "", nil)
	policyExcludeAllBoth.LabelsExcludeAll = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyExcludeAllBoth, false, false))

	policyExcludeAllOnly1 := newTestPolicy(t, ds, user1, "policy exclude all only1", "", nil)
	policyExcludeAllOnly1.LabelsExcludeAll = []fleet.LabelIdent{{LabelName: label1.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policyExcludeAllOnly1, false, false))

	// The testing grid of truth
	//
	// | hosts \ policies | No labels | include 1 | exclude 2 | include both | exclude both | include_all both | include_all 1 | exclude_all both | exclude_all 1 |
	// |------------------+-----------+-----------+-----------+--------------+--------------+------------------+---------------+------------------+---------------|
	// | no label         | X         |           | X         |              | X            |                  |               | X                | X             |
	// | label 1          | X         | X         | X         | X            |              |                  | X             | X                |               |
	// | label 2          | X         |           |           | X            |              |                  |               | X                | X             |
	// | label both       | X         | X         |           | X            |              | X                | X             |                  |               |

	tcs := []struct {
		Host     *fleet.Host
		Policies []*fleet.Policy
	}{
		{
			Host: hostNoLabels,
			Policies: []*fleet.Policy{
				policyNoLabel,
				policyExcludeLabel2,
				policyExcludeBoth,
				policyExcludeAllBoth,
				policyExcludeAllOnly1,
			},
		},
		{
			Host: hostLabel1,
			Policies: []*fleet.Policy{
				policyNoLabel,
				policyIncludeLabel1,
				policyExcludeLabel2,
				policyIncludeBoth,
				policyIncludeAllOnly1,
				policyExcludeAllBoth,
			},
		},
		{
			Host: hostLabel2,
			Policies: []*fleet.Policy{
				policyNoLabel,
				policyIncludeBoth,
				policyExcludeAllBoth,
				policyExcludeAllOnly1,
			},
		},
		{
			Host: hostLabelBoth,
			Policies: []*fleet.Policy{
				policyNoLabel,
				policyIncludeLabel1,
				policyIncludeBoth,
				policyIncludeAllBoth,
				policyIncludeAllOnly1,
			},
		},
	}

	for _, tc := range tcs {
		policies, err := ds.ListPoliciesForHost(ctx, tc.Host)
		require.NoError(t, err)
		assertPolicies(t, policies, tc.Policies, tc.Host.Hostname)
		queries, err := ds.PolicyQueriesForHost(ctx, tc.Host)
		require.NoError(t, err)
		assertQueries(t, queries, tc.Policies, tc.Host.Hostname)
	}
}

func testPolicyLabelsUnknownMembership(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	setLabelUpdatedAt := func(t *testing.T, host *fleet.Host, ts time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET label_updated_at = ? WHERE id = ?`, ts, host.ID)
			return err
		})
		host.LabelUpdatedAt = ts
	}

	policyNames := func(t *testing.T, host *fleet.Host) []string {
		t.Helper()
		queries, err := ds.PolicyQueriesForHost(ctx, host)
		require.NoError(t, err)
		policies, err := ds.ListPoliciesForHost(ctx, host)
		require.NoError(t, err)

		byID := make(map[uint]string, len(policies))
		var listed []string
		for _, p := range policies {
			byID[p.ID] = p.Name
			listed = append(listed, p.Name)
		}
		var sent []string
		for idStr := range queries {
			id, err := strconv.Atoi(idStr)
			require.NoError(t, err)
			name, ok := byID[uint(id)] //nolint:gosec // dismiss G115
			require.True(t, ok, "policy %s sent to host but not listed for it", idStr)
			sent = append(sent, name)
		}
		sort.Strings(listed)
		sort.Strings(sent)
		// The two paths share the label-scoping predicate, so they must never disagree.
		require.Equal(t, listed, sent)
		return sent
	}

	// The host enrolls before any of the labels below exist, so it cannot have evaluated them.
	host := test.NewHost(t, ds, "unknown-membership-host", "10.0.0.1", "key1", "uuid1", time.Now())
	setLabelUpdatedAt(t, host, common_mysql.GetDefaultNonZeroTime())

	dynamicLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "dynamic-mdm-enrolled", Query: "select 1;"})
	require.NoError(t, err)
	require.Equal(t, fleet.LabelMembershipTypeDynamic, dynamicLabel.LabelMembershipType)
	dynamicLabel2, err := ds.NewLabel(ctx, &fleet.Label{Name: "dynamic-other", Query: "select 1;"})
	require.NoError(t, err)
	manualLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "manual-label",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)

	unscoped := newTestPolicy(t, ds, user1, "unscoped", "", nil)

	excludeDynamic := newTestPolicy(t, ds, user1, "exclude any dynamic", "", nil)
	excludeDynamic.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: dynamicLabel.Name}}
	require.NoError(t, ds.SavePolicy(ctx, excludeDynamic, false, false))

	excludeManual := newTestPolicy(t, ds, user1, "exclude any manual", "", nil)
	excludeManual.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: manualLabel.Name}}
	require.NoError(t, ds.SavePolicy(ctx, excludeManual, false, false))

	excludeAllDynamic := newTestPolicy(t, ds, user1, "exclude all dynamic", "", nil)
	excludeAllDynamic.LabelsExcludeAll = []fleet.LabelIdent{
		{LabelName: dynamicLabel.Name},
		{LabelName: dynamicLabel2.Name},
	}
	require.NoError(t, ds.SavePolicy(ctx, excludeAllDynamic, false, false))

	includeDynamic := newTestPolicy(t, ds, user1, "include any dynamic", "", nil)
	includeDynamic.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: dynamicLabel.Name}}
	require.NoError(t, ds.SavePolicy(ctx, includeDynamic, false, false))

	t.Run("host that has never reported labels is held out of exclude scope", func(t *testing.T) {
		require.ElementsMatch(t, []string{
			unscoped.Name,
			// A manual label's membership is server-populated, so its absence is known, not unknown.
			excludeManual.Name,
		}, policyNames(t, host))
	})

	// labels.created_at and hosts.label_updated_at are both second-granular, so pivot on the stored value: a wall-clock
	// time.Now() here can land in the same second the labels were created, which is the ambiguous case, not the resolved one.
	newestDynamicCreatedAt := func(t *testing.T) time.Time {
		t.Helper()
		var ts time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &ts,
				`SELECT MAX(created_at) FROM labels WHERE id IN (?, ?)`, dynamicLabel.ID, dynamicLabel2.ID)
		})
		return ts
	}

	t.Run("membership stays unknown while the timestamps are tied", func(t *testing.T) {
		setLabelUpdatedAt(t, host, newestDynamicCreatedAt(t))
		require.ElementsMatch(t, []string{
			unscoped.Name,
			excludeManual.Name,
		}, policyNames(t, host))
	})

	t.Run("labels reported after the labels were created resolves the scope", func(t *testing.T) {
		setLabelUpdatedAt(t, host, newestDynamicCreatedAt(t).Add(time.Second))
		require.ElementsMatch(t, []string{
			unscoped.Name,
			excludeManual.Name,
			excludeDynamic.Name,
			excludeAllDynamic.Name,
		}, policyNames(t, host))
	})

	// GetHostHealth and the conditional-access IdP build a &fleet.Host{ID, Platform} with no LabelUpdatedAt; a zero timestamp
	// would make every dynamic label look unevaluated and silently hide exclude-scoped policies from them.
	t.Run("minimal host struct scopes off the stored timestamp", func(t *testing.T) {
		minimal := &fleet.Host{ID: host.ID, Platform: host.Platform}
		require.True(t, minimal.LabelUpdatedAt.IsZero())

		full, err := ds.ListPoliciesForHost(ctx, host)
		require.NoError(t, err)
		lean, err := ds.ListPoliciesForHost(ctx, minimal)
		require.NoError(t, err)

		names := func(ps []*fleet.HostPolicy) []string {
			var out []string
			for _, p := range ps {
				out = append(out, p.Name)
			}
			sort.Strings(out)
			return out
		}
		require.Equal(t, names(full), names(lean))
		require.Contains(t, names(lean), excludeDynamic.Name)
	})

	t.Run("confirmed membership still excludes", func(t *testing.T) {
		require.NoError(t, ds.AddLabelsToHost(ctx, host.ID, []uint{dynamicLabel.ID}))
		t.Cleanup(func() {
			require.NoError(t, ds.RemoveLabelsFromHost(ctx, host.ID, []uint{dynamicLabel.ID}))
		})
		require.ElementsMatch(t, []string{
			unscoped.Name,
			excludeManual.Name,
			// exclude_all needs membership in every listed label; the host is only in one.
			excludeAllDynamic.Name,
			includeDynamic.Name,
		}, policyNames(t, host))
	})

	t.Run("label created after the host's last report is unknown again", func(t *testing.T) {
		newLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "dynamic-added-later", Query: "select 1;"})
		require.NoError(t, err)
		excludeNew := newTestPolicy(t, ds, user1, "exclude any newly created label", "", nil)
		excludeNew.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: newLabel.Name}}
		require.NoError(t, ds.SavePolicy(ctx, excludeNew, false, false))

		// labels.created_at is second-granular, so pivot on the stored value rather than wall-clock now.
		var createdAt time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &createdAt, `SELECT created_at FROM labels WHERE id = ?`, newLabel.ID)
		})

		setLabelUpdatedAt(t, host, createdAt.Add(-time.Second))
		require.NotContains(t, policyNames(t, host), excludeNew.Name)

		setLabelUpdatedAt(t, host, createdAt.Add(time.Second))
		require.Contains(t, policyNames(t, host), excludeNew.Name)
	})
}

func testPolicyLabelMembershipCleanup(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Create labels
	label1, err := ds.NewLabel(ctx, &fleet.Label{Name: "cleanup-label1"})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{Name: "cleanup-label2"})
	require.NoError(t, err)

	// Create hosts with different label combinations
	hostNoLabels := test.NewHost(t, ds, "cleanup-host-no-labels", "10.0.0.1", "key1", "uuid1", time.Now())
	hostLabel1 := test.NewHost(t, ds, "cleanup-host-label1", "10.0.0.2", "key2", "uuid2", time.Now())
	hostLabel2 := test.NewHost(t, ds, "cleanup-host-label2", "10.0.0.3", "key3", "uuid3", time.Now())
	hostLabelBoth := test.NewHost(t, ds, "cleanup-host-label-both", "10.0.0.4", "key4", "uuid4", time.Now())

	// Apply labels to hosts
	require.NoError(t, ds.AddLabelsToHost(ctx, hostLabel1.ID, []uint{label1.ID}))
	require.NoError(t, ds.AddLabelsToHost(ctx, hostLabel2.ID, []uint{label2.ID}))
	require.NoError(t, ds.AddLabelsToHost(ctx, hostLabelBoth.ID, []uint{label1.ID, label2.ID}))

	// Create a policy with no label targets (applies to all hosts)
	policy := newTestPolicy(t, ds, user1, "cleanup test policy", "", nil)

	// Record policy results for all hosts
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}

	// Verify all hosts have membership
	polsByName := map[string]*fleet.Policy{policy.Name: policy}
	wantHostsByPol := map[string][]uint{
		policy.Name: {hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID},
	}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Update policy to include only label1
	policy.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: label1.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policy, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Verify only hosts with label1 still have membership
	wantHostsByPol[policy.Name] = []uint{hostLabel1.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Update policy to include both labels (include any means host must have at least one)
	policy.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policy, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Since no new memberships were added, only hosts that had membership AND match the criteria remain
	// hostLabel2 was removed in the previous step, so it won't come back
	wantHostsByPol[policy.Name] = []uint{hostLabel1.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Re-record membership for all hosts to test exclude labels
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
	wantHostsByPol[policy.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Update policy to exclude label2
	policy.LabelsIncludeAny = nil
	policy.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policy, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Verify hosts with label2 are removed (hostLabel2 and hostLabelBoth)
	wantHostsByPol[policy.Name] = []uint{hostNoLabels.ID, hostLabel1.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Re-record membership for all hosts, then switch to exclude_all of both
	// labels: a host is removed only if it is a member of BOTH labels.
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
	wantHostsByPol[policy.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	policy.LabelsExcludeAny = nil
	policy.LabelsExcludeAll = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policy, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Only the host that is a member of BOTH labels (hostLabelBoth) is removed.
	wantHostsByPol[policy.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Reset the policy's label scope so later steps start from a clean slate.
	policy.LabelsExcludeAll = nil
	require.NoError(t, ds.SavePolicy(ctx, policy, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Test ApplyPolicySpecs with label changes
	// First, re-record membership for all hosts
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
	wantHostsByPol[policy.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Apply spec with include label1 only
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:             policy.Name,
			Query:            policy.Query,
			LabelsIncludeAny: []string{label1.Name},
			Type:             fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Verify only hosts with label1 remain
	wantHostsByPol[policy.Name] = []uint{hostLabel1.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Test combined platform and label cleanup
	// Create hosts with different platforms
	hostWinLabel1 := test.NewHost(t, ds, "cleanup-host-win-label1", "10.0.0.5", "key5", "uuid5", time.Now())
	hostWinLabel1.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, hostWinLabel1))
	require.NoError(t, ds.AddLabelsToHost(ctx, hostWinLabel1.ID, []uint{label1.ID}))

	hostMacLabel1 := test.NewHost(t, ds, "cleanup-host-mac-label1", "10.0.0.6", "key6", "uuid6", time.Now())
	hostMacLabel1.Platform = "darwin"
	require.NoError(t, ds.UpdateHost(ctx, hostMacLabel1))
	require.NoError(t, ds.AddLabelsToHost(ctx, hostMacLabel1.ID, []uint{label1.ID}))

	// Create a new policy for platform + label test
	policy2 := newTestPolicy(t, ds, user1, "cleanup test policy 2", "", nil)

	// Record membership for all hosts with label1
	for _, h := range []*fleet.Host{hostLabel1, hostLabelBoth, hostWinLabel1, hostMacLabel1} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy2.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}

	polsByName[policy2.Name] = policy2
	wantHostsByPol[policy2.Name] = []uint{hostLabel1.ID, hostLabelBoth.ID, hostWinLabel1.ID, hostMacLabel1.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Update policy2 to windows platform AND include label1
	policy2.Platform = "windows"
	policy2.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: label1.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policy2, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// Only windows hosts with label1 should remain
	wantHostsByPol[policy2.Name] = []uint{hostWinLabel1.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// include_all cleanup: switch policy to require BOTH label1 and label2.
	// Only hostLabelBoth qualifies; hosts with one of the two should have their membership cleaned up.
	policy3 := newTestPolicy(t, ds, user1, "cleanup test policy 3 include_all", "", nil)
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy3.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
	polsByName[policy3.Name] = policy3
	wantHostsByPol[policy3.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	policy3.LabelsIncludeAll = []fleet.LabelIdent{{LabelName: label1.Name}, {LabelName: label2.Name}}
	require.NoError(t, ds.SavePolicy(ctx, policy3, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	// Only the host with BOTH labels should retain membership.
	wantHostsByPol[policy3.Name] = []uint{hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// include_all cleanup via ApplyPolicySpecs (GitOps path).
	// Clear the label scope, so that the spec below changes it, and re-record membership for all hosts so cleanup has
	// something to remove.
	policy3.LabelsIncludeAll = nil
	require.NoError(t, ds.SavePolicy(ctx, policy3, false, false))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy3.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
	wantHostsByPol[policy3.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:             policy3.Name,
			Query:            policy3.Query,
			LabelsIncludeAll: []string{label1.Name, label2.Name},
			Type:             fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	// Spec apply should trigger the same membership cleanup — only hostLabelBoth remains.
	wantHostsByPol[policy3.Name] = []uint{hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	// Re-applying the same label scope skips the cleanup, so re-recorded membership is kept.
	for _, h := range []*fleet.Host{hostNoLabels, hostLabel1, hostLabel2, hostLabelBoth} {
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{policy3.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{Name: policy3.Name, Query: policy3.Query, LabelsIncludeAll: []string{label1.Name, label2.Name}, Type: fleet.PolicyTypeDynamic},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	wantHostsByPol[policy3.Name] = []uint{hostNoLabels.ID, hostLabel1.ID, hostLabel2.ID, hostLabelBoth.ID}
	assertPolicyMembership(t, ds, polsByName, wantHostsByPol)

	freshName := "cleanup test policy 4 include_all create"
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:             freshName,
			Query:            "SELECT 1",
			LabelsIncludeAll: []string{label1.Name, label2.Name},
			Type:             fleet.PolicyTypeDynamic,
		},
	})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	allPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	var freshPolicy *fleet.Policy
	for _, p := range allPolicies {
		if p.Name == freshName {
			freshPolicy = p
			break
		}
	}
	require.NotNil(t, freshPolicy, "fresh policy created via spec should exist")
	require.Len(t, freshPolicy.LabelsIncludeAll, 2)
	require.Empty(t, freshPolicy.LabelsIncludeAny)
	require.Empty(t, freshPolicy.LabelsExcludeAny)
}

func testDeletePolicyWithSoftwareActivatesNextActivity(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	u := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	hostTm := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	hostNoTm := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	// move hostTm to team1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hostTm.ID}))
	require.NoError(t, err)

	// Create a couple policies with an associated installer, one for team1 and
	// one for no team
	installer, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
	require.NoError(t, err)
	installerIDTm, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "hello",
		InstallerFile:   installer,
		StorageID:       "storage1",
		Filename:        "file1",
		Title:           "file1",
		Version:         "1.0",
		Source:          "apps",
		UserID:          u.ID,
		TeamID:          &team1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)
	installer, err = fleet.NewTempFileReader(strings.NewReader("hello2"), t.TempDir)
	require.NoError(t, err)
	installerIDNoTm, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "hello2",
		InstallerFile:   installer,
		StorageID:       "storage2",
		Filename:        "file2",
		Title:           "file2",
		Version:         "2.0",
		Source:          "apps",
		UserID:          u.ID,
		TeamID:          nil,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	policyTm, err := ds.NewTeamPolicy(ctx, team1.ID, &u.ID, fleet.PolicyPayload{
		Name:                "p1",
		Query:               "SELECT 1;",
		SoftwareInstallerID: ptr.Uint(installerIDTm),
	})
	require.NoError(t, err)
	policyNoTm, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &u.ID, fleet.PolicyPayload{
		Name:                "p2",
		Query:               "SELECT 2;",
		SoftwareInstallerID: ptr.Uint(installerIDNoTm),
	})
	require.NoError(t, err)

	// enqueue a script execution on hostNoTm
	scriptExec, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         hostNoTm.ID,
		ScriptContents: "echo",
		UserID:         &u.ID,
		SyncRequest:    true,
	})
	require.NoError(t, err)

	// record a failing policy for both hosts, would enqueue the install
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, hostNoTm, map[uint]*bool{policyNoTm.ID: new(false)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, hostTm, map[uint]*bool{policyTm.ID: new(false)}, time.Now(), false, nil)))

	// simulate the work of "processSoftwareForNewlyFailingPolicies"
	installUUIDNoTm, err := ds.InsertSoftwareInstallRequest(ctx, hostNoTm.ID, installerIDNoTm,
		fleet.HostSoftwareInstallOptions{
			SelfService: false,
			PolicyID:    &policyNoTm.ID,
		})
	require.NoError(t, err)
	installUUIDTm, err := ds.InsertSoftwareInstallRequest(ctx, hostTm.ID, installerIDTm,
		fleet.HostSoftwareInstallOptions{
			SelfService: false,
			PolicyID:    &policyTm.ID,
		})
	require.NoError(t, err)

	// check the upcoming activities before deletion
	activities, _, err := ds.ListHostUpcomingActivities(ctx, hostNoTm.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, activities, 2)
	require.Equal(t, scriptExec.ExecutionID, activities[0].UUID)
	require.Equal(t, installUUIDNoTm, activities[1].UUID)

	activities, _, err = ds.ListHostUpcomingActivities(ctx, hostTm.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, activities, 1)
	require.Equal(t, installUUIDTm, activities[0].UUID)

	checkUpcomingActivities(t, ds, hostNoTm, scriptExec.ExecutionID, installUUIDNoTm)
	checkUpcomingActivities(t, ds, hostTm, installUUIDTm)

	// delete both policies, will cancel and activate next
	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{policyTm.ID})
	require.NoError(t, err)
	_, err = ds.DeleteTeamPolicies(ctx, fleet.PolicyNoTeamID, []uint{policyNoTm.ID})
	require.NoError(t, err)
	// Before the cleanup that removes the policies runs.
	checkUpcomingActivities(t, ds, hostNoTm, scriptExec.ExecutionID)
	checkUpcomingActivities(t, ds, hostTm)

	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	checkUpcomingActivities(t, ds, hostNoTm, scriptExec.ExecutionID)
	checkUpcomingActivities(t, ds, hostTm)
}

func testDeletePolicyWithScriptActivatesNextActivity(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	u := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	hostTm := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	hostNoTm := test.NewHost(t, ds, "host2", "2", "host2key", "host2uuid", time.Now())
	// move hostTm to team1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team1.ID, []uint{hostTm.ID}))
	require.NoError(t, err)

	// Create a couple policies with an associated script, one for team1 and
	// one for no team
	scriptTm, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "script1.sh",
		ScriptContents: "echo",
		TeamID:         &team1.ID,
	})
	require.NoError(t, err)
	scriptNoTm, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "script2.sh",
		ScriptContents: "echo",
		TeamID:         nil,
	})
	require.NoError(t, err)

	policyTm, err := ds.NewTeamPolicy(ctx, team1.ID, &u.ID, fleet.PolicyPayload{
		Name:     "p1",
		Query:    "SELECT 1;",
		ScriptID: &scriptTm.ID,
	})
	require.NoError(t, err)
	policyNoTm, err := ds.NewTeamPolicy(ctx, fleet.PolicyNoTeamID, &u.ID, fleet.PolicyPayload{
		Name:     "p2",
		Query:    "SELECT 2;",
		ScriptID: &scriptNoTm.ID,
	})
	require.NoError(t, err)

	// enqueue a script execution on hostNoTm
	scriptExec, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         hostNoTm.ID,
		ScriptContents: "echo",
		UserID:         &u.ID,
		SyncRequest:    true,
	})
	require.NoError(t, err)

	// record a failing policy for both hosts, would enqueue the associated
	// scripts
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, hostNoTm, map[uint]*bool{policyNoTm.ID: new(false)}, time.Now(), false, nil)))
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, hostTm, map[uint]*bool{policyTm.ID: new(false)}, time.Now(), false, nil)))

	// simulate the work of "processScriptsForNewlyFailingPolicies"
	hsrPolicyNoTm, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         hostNoTm.ID,
		ScriptContents: "echo",
		UserID:         &u.ID,
		PolicyID:       &policyNoTm.ID,
		SyncRequest:    true,
		ScriptID:       &scriptNoTm.ID,
	})
	require.NoError(t, err)
	hsrPolicyTm, err := ds.NewHostScriptExecutionRequest(ctx, &fleet.HostScriptRequestPayload{
		HostID:         hostTm.ID,
		ScriptContents: "echo",
		UserID:         &u.ID,
		PolicyID:       &policyTm.ID,
		SyncRequest:    true,
		ScriptID:       &scriptTm.ID,
	})
	require.NoError(t, err)

	// check the upcoming activities before deletion
	activities, _, err := ds.ListHostUpcomingActivities(ctx, hostNoTm.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, activities, 2)
	require.Equal(t, scriptExec.ExecutionID, activities[0].UUID)
	require.Equal(t, hsrPolicyNoTm.ExecutionID, activities[1].UUID)

	activities, _, err = ds.ListHostUpcomingActivities(ctx, hostTm.ID, fleet.ListOptions{})
	require.NoError(t, err)
	require.Len(t, activities, 1)
	require.Equal(t, hsrPolicyTm.ExecutionID, activities[0].UUID)

	checkUpcomingActivities(t, ds, hostNoTm, scriptExec.ExecutionID, hsrPolicyNoTm.ExecutionID)
	checkUpcomingActivities(t, ds, hostTm, hsrPolicyTm.ExecutionID)

	// delete both policies, will cancel and activate next
	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{policyTm.ID})
	require.NoError(t, err)
	_, err = ds.DeleteTeamPolicies(ctx, fleet.PolicyNoTeamID, []uint{policyNoTm.ID})
	require.NoError(t, err)
	// Before the cleanup that removes the policies runs.
	checkUpcomingActivities(t, ds, hostNoTm, scriptExec.ExecutionID)
	checkUpcomingActivities(t, ds, hostTm)

	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	checkUpcomingActivities(t, ds, hostNoTm, scriptExec.ExecutionID)
	checkUpcomingActivities(t, ds, hostTm)
}

// The UI can send simultaneous PATCH requests for policies (e.g. "Manage automations" page)
// This is testing that the backend retries upon finding deadlocks.
// Deadlocks will happen because all transactions may be trying to clear `policy_membership` for the same
// host.
func testSimultaneousSavePolicy(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	var policies []*fleet.Policy
	for i := range 10 {
		policies = append(policies, newTestPolicy(t, ds, user1, fmt.Sprintf("policy%d", i), "darwin", &team1.ID))
	}
	host1 := newTestHostWithPlatform(t, ds, "host1", "darwin", &team1.ID)

	// Record results for host1 for all policies
	host1Results := make(map[uint]*bool)
	for _, policy := range policies {
		host1Results[policy.ID] = ptr.Bool(true)
	}
	_, err = ds.RecordPolicyQueryExecutions(ctx, host1, host1Results, time.Now(), false, nil)
	require.NoError(t, err)

	// Run simultaneous
	var g errgroup.Group
	for i := range 10 {
		g.Go(func() error {
			policy := policies[i]
			policy.Query += "just changing something here"
			// NOTE: shouldRemoveAllPolicyMemberships is true when the user updates
			// software item associated to an installer, so we set it to true here to
			// simulate that.
			return ds.SavePolicy(context.Background(), policy, true, true)
		})
	}

	err = g.Wait()
	require.NoError(t, err)
}

func testIsPolicyFailing(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create test data
	host := test.NewHost(t, ds, "host1", "10.0.0.1", "host1Key", "host1UUID", time.Now())
	user := test.NewUser(t, ds, "User", "test@example.com", true)

	policy, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "policy",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	// No policy membership record exists
	// Edge case, should consider it as failing
	isFailing, err := ds.IsPolicyFailing(ctx, policy.ID, host.ID)
	require.NoError(t, err)
	require.True(t, isFailing, "policy with no membership record is considered failing")

	// Exists with passes = NULL
	// failing
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{policy.ID: nil}, time.Now(), false, nil)
	require.NoError(t, err)

	isFailing, err = ds.IsPolicyFailing(ctx, policy.ID, host.ID)
	require.NoError(t, err)
	require.True(t, isFailing, "policy with NULL passes should be considered still failing")

	// exists with passes = false
	// failing
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{policy.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)

	isFailing, err = ds.IsPolicyFailing(ctx, policy.ID, host.ID)
	require.NoError(t, err)
	require.True(t, isFailing, "policy with passes=false should be considered still failing")

	// exists with passes = true
	// Not failing
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{policy.ID: new(true)}, time.Now(), false, nil)
	require.NoError(t, err)

	isFailing, err = ds.IsPolicyFailing(ctx, policy.ID, host.ID)
	require.NoError(t, err)
	require.False(t, isFailing, "policy with passes=true should NOT be considered still failing")

	// Different host
	host2 := test.NewHost(t, ds, "host2", "10.0.0.2", "host2Key", "host2UUID", time.Now())
	isFailing, err = ds.IsPolicyFailing(ctx, policy.ID, host2.ID)
	require.NoError(t, err)
	require.True(t, isFailing, "policy with no membership record for different host should be considered still failing")

	// Different policy for the same host
	policy2, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "policy 2",
		Query: "SELECT 2;",
	})
	require.NoError(t, err)

	isFailing, err = ds.IsPolicyFailing(ctx, policy2.ID, host.ID)
	require.NoError(t, err)
	require.True(t, isFailing, "different policy with no membership record should be considered still failing")
}

func testResetAttemptsOnFailingToPassingSync(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Bob", "bob@example.com", true)

	// Create policies
	p1, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "policy-sync-1",
		Query: "SELECT 1",
	})
	require.NoError(t, err)
	p2, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "policy-sync-2",
		Query: "SELECT 2",
	})
	require.NoError(t, err)

	// Enroll a host
	host, err := ds.EnrollOsquery(ctx,
		fleet.WithEnrollOsqueryHostID("hsync1"),
		fleet.WithEnrollOsqueryNodeKey("nsync1"),
	)
	require.NoError(t, err)

	// p1 will be failing
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{p1.ID: new(false)}, time.Now(), false, nil)))

	// Create rows with attempt_number > 0 and attempt_number IS NULL (pending)
	// p1 - completed attempt
	execID1 := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_script_results (host_id, execution_id, output, runtime, policy_id, attempt_number) VALUES (?, ?, '', 0, ?, 1)`, host.ID, execID1, p1.ID)
	require.NoError(t, err)
	execID2 := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_software_installs (execution_id, host_id, policy_id, attempt_number, installer_filename, version) VALUES (?, ?, ?, 1, 'x', '1.0.0')`, execID2, host.ID, p1.ID)
	require.NoError(t, err)
	execID1Pending := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_script_results (host_id, execution_id, output, runtime, policy_id, attempt_number) VALUES (?, ?, '', 0, ?, NULL)`, host.ID, execID1Pending, p1.ID)
	require.NoError(t, err)
	execID2Pending := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_software_installs (execution_id, host_id, policy_id, attempt_number, installer_filename, version) VALUES (?, ?, ?, NULL, 'x-pending', '1.0.0')`, execID2Pending, host.ID, p1.ID)
	require.NoError(t, err)
	// p2 - completed attempt
	execID3 := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_script_results (host_id, execution_id, output, runtime, policy_id, attempt_number) VALUES (?, ?, '', 0, ?, 1)`, host.ID, execID3, p2.ID)
	require.NoError(t, err)
	execID4 := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_software_installs (execution_id, host_id, policy_id, attempt_number, installer_filename, version) VALUES (?, ?, ?, 1, 'y', '2.0.0')`, execID4, host.ID, p2.ID)
	require.NoError(t, err)
	execID3Pending := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_script_results (host_id, execution_id, output, runtime, policy_id, attempt_number) VALUES (?, ?, '', 0, ?, NULL)`, host.ID, execID3Pending, p2.ID)
	require.NoError(t, err)
	execID4Pending := uuid.NewString()
	_, err = ds.writer(ctx).Exec(`INSERT INTO host_software_installs (execution_id, host_id, policy_id, attempt_number, installer_filename, version) VALUES (?, ?, ?, NULL, 'y-pending', '2.0.0')`, execID4Pending, host.ID, p2.ID)
	require.NoError(t, err)

	// p1 is now passing
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{p1.ID: new(true), p2.ID: new(true)}, time.Now(), false, nil)
	require.NoError(t, err)

	// p1 rows should be reset to 0 (both completed and pending)
	var cnt int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &cnt, `SELECT COUNT(*) FROM host_script_results WHERE host_id = ? AND policy_id = ? AND attempt_number = 0`, host.ID, p1.ID)
	require.NoError(t, err)
	require.Equal(t, 2, cnt, "both completed and pending script attempts should be reset to 0")
	err = sqlx.GetContext(ctx, ds.reader(ctx), &cnt, `SELECT COUNT(*) FROM host_software_installs WHERE host_id = ? AND policy_id = ? AND attempt_number = 0`, host.ID, p1.ID)
	require.NoError(t, err)
	require.Equal(t, 2, cnt, "both completed and pending install attempts should be reset to 0")

	// p2 rows should remain unchanged (no transition, first execution was passing)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &cnt, `SELECT COUNT(*) FROM host_script_results WHERE host_id = ? AND policy_id = ? AND attempt_number = 1`, host.ID, p2.ID)
	require.NoError(t, err)
	require.Equal(t, 1, cnt)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &cnt, `SELECT COUNT(*) FROM host_software_installs WHERE host_id = ? AND policy_id = ? AND attempt_number = 1`, host.ID, p2.ID)
	require.NoError(t, err)
	require.Equal(t, 1, cnt)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &cnt, `SELECT COUNT(*) FROM host_script_results WHERE host_id = ? AND policy_id = ? AND attempt_number IS NULL`, host.ID, p2.ID)
	require.NoError(t, err)
	require.Equal(t, 1, cnt, "p2 pending script should remain NULL")
	err = sqlx.GetContext(ctx, ds.reader(ctx), &cnt, `SELECT COUNT(*) FROM host_software_installs WHERE host_id = ? AND policy_id = ? AND attempt_number IS NULL`, host.ID, p2.ID)
	require.NoError(t, err)
	require.Equal(t, 1, cnt, "p2 pending install should remain NULL")
}

func testPolicyModificationResetsAttemptNumber(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	// Create script content
	var scriptContentID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO script_contents (md5_checksum, contents) VALUES (?, ?)`,
			"md5hash", "echo 'test'")
		if err != nil {
			return err
		}
		scriptContentID, err = res.LastInsertId()
		return err
	})

	// Create a script
	script, err := ds.NewScript(ctx, &fleet.Script{
		Name:            "test.sh",
		TeamID:          &team.ID,
		ScriptContentID: uint(scriptContentID), //nolint:gosec // dismiss G115
		ScriptContents:  "echo 'test'",
	})
	require.NoError(t, err)

	// Create a software title and installer
	titleID := int64(0)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO software_titles (name, source) VALUES (?, ?)`, "Test App", "apps")
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	})

	installerID := int64(0)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `
			INSERT INTO software_installers (team_id, global_or_team_id, title_id, storage_id, filename, extension, version, install_script_content_id, uninstall_script_content_id, platform, package_ids, patch_query)
			VALUES (?, ?, ?, 'storage', 'test.pkg', 'pkg', '1.0', ?, ?, 'darwin', '', '')
		`, team.ID, team.ID, titleID, scriptContentID, scriptContentID)
		if err != nil {
			return err
		}
		installerID, err = res.LastInsertId()
		return err
	})

	// Create a policy
	policy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:     t.Name(),
		Query:    "SELECT 1;",
		Platform: "darwin",
	})
	require.NoError(t, err)

	// Insert software install attempts for this policy
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_software_installs (execution_id, host_id, software_installer_id, user_id, self_service, policy_id, install_script_exit_code, attempt_number)
			VALUES ('install-1', 1, ?, NULL, 0, ?, 1, 1)
		`, installerID, policy.ID)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_software_installs (execution_id, host_id, software_installer_id, user_id, self_service, policy_id, install_script_exit_code, attempt_number)
			VALUES ('install-2', 1, ?, NULL, 0, ?, NULL, 2)
		`, installerID, policy.ID)
		return err
	})

	// Insert script execution attempts for this policy
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_script_results (host_id, execution_id, script_content_id, output, exit_code, script_id, policy_id, attempt_number)
			VALUES (1, 'script-1', ?, 'output', 1, ?, ?, 1)
		`, scriptContentID, script.ID, policy.ID)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_script_results (host_id, execution_id, script_content_id, output, exit_code, script_id, policy_id, attempt_number)
			VALUES (1, 'script-2', ?, '', NULL, ?, ?, 2)
		`, scriptContentID, script.ID, policy.ID)
		return err
	})

	// Modify the policy - this should reset attempt_number to 0 for all automations using this policy
	err = ds.SavePolicy(ctx, policy, false, false)
	require.NoError(t, err)

	// Verify software install attempts were reset
	type installResult struct {
		ExecutionID   string `db:"execution_id"`
		AttemptNumber *int64 `db:"attempt_number"`
	}
	var installResults []installResult
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &installResults, `
			SELECT execution_id, attempt_number
			FROM host_software_installs
			WHERE policy_id = ?
			ORDER BY execution_id ASC
		`, policy.ID)
	})

	require.Len(t, installResults, 2)
	require.NotNil(t, installResults[0].AttemptNumber)
	require.Equal(t, int64(0), *installResults[0].AttemptNumber)
	require.NotNil(t, installResults[1].AttemptNumber)
	require.Equal(t, int64(0), *installResults[1].AttemptNumber)

	// Verify script execution attempts were also reset
	type scriptResult struct {
		ExecutionID   string `db:"execution_id"`
		AttemptNumber *int64 `db:"attempt_number"`
	}
	var scriptResults []scriptResult
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &scriptResults, `
			SELECT execution_id, attempt_number
			FROM host_script_results
			WHERE script_id = ? AND policy_id = ?
			ORDER BY execution_id ASC
		`, script.ID, policy.ID)
	})

	require.Len(t, scriptResults, 2)
	require.Equal(t, "script-1", scriptResults[0].ExecutionID)
	require.NotNil(t, scriptResults[0].AttemptNumber)
	require.Equal(t, int64(0), *scriptResults[0].AttemptNumber)
	require.Equal(t, "script-2", scriptResults[1].ExecutionID)
	require.NotNil(t, scriptResults[1].AttemptNumber)
	require.Equal(t, int64(0), *scriptResults[1].AttemptNumber)
}

// testBatchedPolicyMembershipCleanup verifies that cleanupPolicyMembershipForPolicy and
// cleanupPolicyMembershipOnPolicyUpdate correctly delete rows in small batches (to reduce lock
// contention) rather than in a single large DELETE, and that all memberships are fully removed.
func testBatchedPolicyMembershipCleanup(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Override batch size to force multiple batches with a small number of hosts.
	orig := policyMembershipDeleteBatchSize
	policyMembershipDeleteBatchSize = 2
	t.Cleanup(func() { policyMembershipDeleteBatchSize = orig })

	// Create a policy and 5 hosts (more than the batch size of 2).
	pol := newTestPolicy(t, ds, user1, "batch cleanup policy", "", nil)
	hosts := make([]*fleet.Host, 5)
	for i := range hosts {
		id := fmt.Sprintf("batch-cleanup-%d", i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        "linux",
		})
		require.NoError(t, err)
		hosts[i] = h
	}

	// Record failing results for all hosts so they all have policy_membership rows and host_issues entries.
	for _, h := range hosts {
		_, err := ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
	}

	// Collect host IDs for scoped host_issues assertions (avoids flakiness if other tests
	// leave rows in host_issues).
	hostIDs := make([]uint, len(hosts))
	for i, h := range hosts {
		hostIDs[i] = h.ID
	}
	hostIssuesQ, hostIssuesArgs, err := sqlx.In(
		`SELECT COUNT(*) FROM host_issues WHERE host_id IN (?) AND total_issues_count > 0`, hostIDs,
	)
	require.NoError(t, err)

	// Confirm all memberships exist.
	var count int
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, pol.ID))
	require.Equal(t, 5, count)

	// Confirm all hosts have failing policy issues.
	require.NoError(t, ds.writer(ctx).Get(&count, hostIssuesQ, hostIssuesArgs...))
	require.Equal(t, 5, count)

	// Run the full cleanup function directly (simulates what ApplyPolicySpecs triggers when a
	// query changes — shouldRemoveAllPolicyMemberships == true).
	err = cleanupPolicyMembershipForPolicy(ctx, ds.reader(ctx), ds.writer(ctx), pol.ID, ds.logger)
	require.NoError(t, err)

	// All policy_membership rows must be gone.
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, pol.ID))
	assert.Zero(t, count)

	// host_issues must be updated (no more failing policies for those hosts).
	require.NoError(t, ds.writer(ctx).Get(&count, hostIssuesQ, hostIssuesArgs...))
	assert.Zero(t, count)
}

// hostFailingPolicyCounts returns the hosts' failing policy counts, in host ID order.
func hostFailingPolicyCounts(t *testing.T, ds *Datastore, hostIDs []uint) []int {
	t.Helper()
	stmt, args, err := sqlx.In(`SELECT failing_policies_count FROM host_issues WHERE host_id IN (?) ORDER BY host_id`, hostIDs)
	require.NoError(t, err)
	var counts []int
	require.NoError(t, sqlx.SelectContext(t.Context(), ds.writer(t.Context()), &counts, stmt, args...))
	return counts
}

// testDeletePoliciesDefersCleanup checks that deleting policies only marks them: they are gone from every read at once
// and free their name and script, but keep their per-host rows until the policy_membership_cleanup schedule removes
// those, keeping the automation history detached, and then the policies.
func testDeletePoliciesDefersCleanup(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	script, err := ds.NewScript(ctx, &fleet.Script{Name: "script.sh", ScriptContents: "echo", TeamID: &team.ID})
	require.NoError(t, err)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "label1", Query: "select 1;"})
	require.NoError(t, err)

	deleted, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{
		Name: "deleted", Query: "select 1;", ScriptID: &script.ID, LabelsIncludeAny: []string{label.Name},
		WebhooksAndTicketsEnabled: true, CalendarEventsEnabled: true, ConditionalAccessEnabled: true,
	})
	require.NoError(t, err)
	kept := newTestPolicy(t, ds, user, "kept", "", &team.ID)
	deletedGlobal := newTestPolicy(t, ds, user, "deleted_global", "", nil)
	keptGlobal := newTestPolicy(t, ds, user, "kept_global", "", nil)
	deletedIDs := []uint{deleted.ID, deletedGlobal.ID}
	keptIDs := []uint{kept.ID, keptGlobal.ID}

	host := newTestHostWithPlatform(t, ds, "host", "darwin", &team.ID)
	require.NoError(t, ds.RecordLabelQueryExecutions(ctx, host, map[uint]*bool{label.ID: new(true)}, time.Now(), false))
	for _, id := range append(slices.Clone(deletedIDs), keptIDs...) {
		recordFailingPolicyResults(t, ds, id, []*fleet.Host{host})
	}
	require.Equal(t, []int{4}, hostFailingPolicyCounts(t, ds, []uint{host.ID}))
	// Has only answered the policies being deleted.
	host2 := newTestHostWithPlatform(t, ds, "host2", "darwin", &team.ID)
	for _, id := range deletedIDs {
		recordFailingPolicyResults(t, ds, id, []*fleet.Host{host2})
	}

	// Completed automation history and a queued App Store install.
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO vpp_apps (adam_id, platform, name, latest_version) VALUES ('adam-1', 'darwin', 'App', '1.0')`)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_script_results (host_id, execution_id, output, runtime, exit_code, policy_id) VALUES (?, ?, '', 0, 0, ?)`,
		host.ID, uuid.NewString(), deleted.ID)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_software_installs (execution_id, host_id, policy_id, install_script_exit_code, installer_filename, version)
		VALUES (?, ?, ?, 0, 'x', '1.0.0')`,
		uuid.NewString(), host.ID, deleted.ID)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_vpp_software_installs (host_id, adam_id, platform, command_uuid, policy_id) VALUES (?, 'adam-1', 'darwin', ?, ?)`,
		host.ID, uuid.NewString(), deleted.ID)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO host_policy_automation_run_counts (policy_id, activity_type, host_id, success_count) VALUES (?, 'ran_script', ?, 1)`,
		deleted.ID, host.ID)
	require.NoError(t, err)
	res, err := ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO upcoming_activities (host_id, activity_type, execution_id, payload) VALUES (?, 'vpp_app_install', ?, '{}')`,
		host.ID, uuid.NewString())
	require.NoError(t, err)
	upcomingID, err := res.LastInsertId()
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO vpp_app_upcoming_activities (upcoming_activity_id, adam_id, platform, policy_id) VALUES (?, 'adam-1', 'darwin', ?)`,
		upcomingID, deleted.ID)
	require.NoError(t, err)
	historyTables := []string{
		"host_script_results", "host_software_installs", "host_vpp_software_installs", "vpp_app_upcoming_activities",
	}

	// Policies of other fleets are left alone.
	_, err = ds.DeleteTeamPolicies(ctx, team.ID, []uint{deleted.ID, keptGlobal.ID})
	require.NoError(t, err)
	_, err = ds.DeleteGlobalPolicies(ctx, []uint{deletedGlobal.ID})
	require.NoError(t, err)

	// An edit that read the policy before the delete can't put back what the delete cleared.
	err = ds.SavePolicy(ctx, deleted, false, false)
	require.True(t, fleet.IsNotFound(err))

	for _, id := range deletedIDs {
		require.Equal(t, 1, countRowsForTest(t, ds, `SELECT COUNT(*) FROM policies WHERE id = ?`, id))
		require.Equal(t, 2, policyMembershipCount(t, ds, id))
	}

	for _, id := range deletedIDs {
		_, err = ds.Policy(ctx, id)
		require.True(t, fleet.IsNotFound(err), id)
		_, err = ds.PolicyLite(ctx, id)
		require.True(t, fleet.IsNotFound(err), id)
		_, err = ds.PoliciesByID(ctx, []uint{id})
		require.True(t, fleet.IsNotFound(err), id)
	}
	_, err = ds.TeamPolicy(ctx, team.ID, deleted.ID)
	require.True(t, fleet.IsNotFound(err))

	policyIDs := func(policies []*fleet.Policy) []uint {
		ids := make([]uint, 0, len(policies))
		for _, p := range policies {
			ids = append(ids, p.ID)
		}
		slices.Sort(ids)
		return ids
	}
	globalPolicies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Equal(t, []uint{keptGlobal.ID}, policyIDs(globalPolicies))
	teamPolicies, inherited, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Equal(t, []uint{kept.ID}, policyIDs(teamPolicies))
	require.Equal(t, []uint{keptGlobal.ID}, policyIDs(inherited))
	merged, err := ds.ListMergedTeamPolicies(ctx, team.ID, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Equal(t, keptIDs, policyIDs(merged))
	inScope, err := ds.ListPoliciesInScope(ctx, &team.ID, true, fleet.ListOptions{}, fleet.PolicyListFilter{})
	require.NoError(t, err)
	require.Equal(t, keptIDs, policyIDs(inScope))

	count, err := ds.CountPolicies(ctx, nil, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, count)
	count, err = ds.CountPolicies(ctx, &team.ID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, count)
	count, err = ds.CountMergedTeamPolicies(ctx, team.ID, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 2, count)
	count, err = ds.CountPoliciesInScope(ctx, &team.ID, true, "", fleet.PolicyListFilter{})
	require.NoError(t, err)
	require.Equal(t, 2, count)

	byName, err := ds.WebhooksAndTicketsByPolicyName(ctx, &team.ID, []string{deleted.Name, kept.Name})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{kept.Name: false}, byName)
	byName, err = ds.WebhooksAndTicketsByPolicyName(ctx, nil, []string{deletedGlobal.Name, keptGlobal.Name})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{keptGlobal.Name: false}, byName)
	webhookPolicies, err := ds.FilterWebhooksAndTicketsPolicies(ctx, []uint{deleted.ID, kept.ID})
	require.NoError(t, err)
	require.Empty(t, webhookPolicies)
	calendarPolicies, err := ds.GetCalendarPolicies(ctx, team.ID)
	require.NoError(t, err)
	require.Empty(t, calendarPolicies)
	conditionalAccessPolicies, err := ds.GetPoliciesForConditionalAccess(ctx, team.ID, "darwin")
	require.NoError(t, err)
	require.Empty(t, conditionalAccessPolicies)
	statsCount, err := amountPoliciesDB(ctx, ds.reader(ctx))
	require.NoError(t, err)
	require.Equal(t, 2, statsCount)

	// Hosts are no longer sent the query, and results they still report for it are dropped.
	wantQueries := map[string]string{fmt.Sprint(kept.ID): kept.Query, fmt.Sprint(keptGlobal.ID): keptGlobal.Query}
	queries, err := ds.PolicyQueriesForHost(ctx, host)
	require.NoError(t, err)
	require.Equal(t, wantQueries, queries)
	queries, err = ds.PolicyQueriesForHostFiltered(ctx, host, append(slices.Clone(deletedIDs), keptIDs...))
	require.NoError(t, err)
	require.Equal(t, wantQueries, queries)
	hostPolicies, err := ds.ListPoliciesForHost(ctx, host)
	require.NoError(t, err)
	hostPolicyIDs := make([]uint, 0, len(hostPolicies))
	for _, p := range hostPolicies {
		hostPolicyIDs = append(hostPolicyIDs, p.ID)
	}
	slices.Sort(hostPolicyIDs)
	require.Equal(t, keptIDs, hostPolicyIDs)
	failing, _, err := ds.FailingPoliciesCount(ctx, host)
	require.NoError(t, err)
	require.EqualValues(t, 2, failing)
	for policyID, want := range map[uint]int{deleted.ID: 0, kept.ID: 1} {
		hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: user},
			fleet.HostListOptions{PolicyIDFilter: &policyID, PolicyResponseFilter: new(false)})
		require.NoError(t, err)
		require.Len(t, hosts, want, policyID)
	}
	noResponseOpts := fleet.HostListOptions{PolicyIDFilter: &kept.ID}
	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: user}, noResponseOpts)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host2.ID, hosts[0].ID)
	count, err = ds.CountHosts(ctx, fleet.TeamFilter{User: user}, noResponseOpts)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Their script is free before the cleanup runs.
	require.NoError(t, ds.DeleteScript(ctx, script.ID))

	// Re-applying a deleted policy's own spec, as GitOps does when a policy comes back, creates it again under its
	// freed name, and a later apply updates the new policy, not the deleted one with the same name.
	specs := []*fleet.PolicySpec{
		{Name: deletedGlobal.Name, Query: deletedGlobal.Query},
		{Name: deleted.Name, Query: deleted.Query, Team: team.Name},
	}
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, specs))
	globalPolicies, err = ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	teamPolicies, _, err = ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	var recreatedIDs []uint
	for _, p := range append(globalPolicies, teamPolicies...) {
		if p.Name == deletedGlobal.Name || p.Name == deleted.Name {
			require.NotContains(t, deletedIDs, p.ID)
			recreatedIDs = append(recreatedIDs, p.ID)
		}
	}
	require.Len(t, recreatedIDs, 2)
	for _, spec := range specs {
		spec.LabelsIncludeAny = []string{label.Name}
	}
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, specs))
	for _, id := range recreatedIDs {
		recreated, err := ds.Policy(ctx, id)
		require.NoError(t, err)
		require.Equal(t, []fleet.LabelIdent{{LabelName: label.Name, LabelID: label.ID}}, recreated.LabelsIncludeAny)
	}

	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	for _, id := range deletedIDs {
		require.Zero(t, countRowsForTest(t, ds, `SELECT COUNT(*) FROM policies WHERE id = ?`, id))
		require.Zero(t, policyMembershipCount(t, ds, id))
	}
	require.Zero(t, countRowsForTest(t, ds, `SELECT COUNT(*) FROM host_policy_automation_run_counts WHERE policy_id = ?`, deleted.ID))
	for _, table := range historyTables {
		require.Equal(t, 1, countRowsForTest(t, ds, `SELECT COUNT(*) FROM `+table+` WHERE policy_id IS NULL`), table)
	}
	require.Equal(t, []int{2}, hostFailingPolicyCounts(t, ds, []uint{host.ID}))
	_, err = ds.Policy(ctx, keptGlobal.ID)
	require.NoError(t, err)
}

// testBatchedPolicyMembershipCleanupOnPolicyUpdate verifies that cleanupPolicyMembershipOnPolicyUpdate
// deletes rows in batches for both the platform and label sections.
func testBatchedPolicyMembershipCleanupOnPolicyUpdate(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Override batch size to force multiple batches.
	orig := policyMembershipDeleteBatchSize
	policyMembershipDeleteBatchSize = 2
	t.Cleanup(func() { policyMembershipDeleteBatchSize = orig })

	// ── Part 1: platform-based cleanup ──────────────────────────────────────
	// Create a windows-only policy.
	pol := newTestPolicy(t, ds, user1, "batch platform cleanup", "windows", nil)

	// Create 5 linux hosts (wrong platform) + 1 windows host (should remain).
	winID := "batch-win-0"
	winHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   &winID,
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &winID,
		UUID:            winID,
		Hostname:        winID,
		Platform:        "windows",
	})
	require.NoError(t, err)

	linuxHosts := make([]*fleet.Host, 5)
	for i := range linuxHosts {
		id := fmt.Sprintf("batch-lin-%d", i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        "linux",
		})
		require.NoError(t, err)
		linuxHosts[i] = h
	}

	// Record results for all hosts (simulating results arriving before platform filter applied).
	allHosts := append([]*fleet.Host{winHost}, linuxHosts...)
	for _, h := range allHosts {
		_, err := ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
	}

	var count int
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, pol.ID))
	require.Equal(t, 6, count)

	// Run the platform-aware cleanup (simulates CleanupPolicyMembership cron).
	err = cleanupPolicyMembershipOnPolicyUpdate(ctx, ds.reader(ctx), ds.writer(ctx), pol.ID, pol.Platform, ds.logger)
	require.NoError(t, err)

	// Only the windows host should remain.
	var hostIDs []uint
	require.NoError(t, ds.writer(ctx).Select(&hostIDs, `SELECT host_id FROM policy_membership WHERE policy_id = ?`, pol.ID))
	require.ElementsMatch(t, []uint{winHost.ID}, hostIDs)

	// ── Part 2: label-based cleanup ─────────────────────────────────────────
	// Create a label and a policy that targets only hosts in that label.
	inclLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "batch-incl-label"})
	require.NoError(t, err)

	// Create 1 host that belongs to the label (should survive cleanup) and 5
	// that do not (should be removed in multiple batches of 2).
	lblID := "batch-lbl-0"
	lblHost, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   &lblID,
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &lblID,
		UUID:            lblID,
		Hostname:        lblID,
		Platform:        "linux",
	})
	require.NoError(t, err)
	require.NoError(t, ds.AddLabelsToHost(ctx, lblHost.ID, []uint{inclLabel.ID}))

	nonLblHosts := make([]*fleet.Host, 5)
	for i := range nonLblHosts {
		id := fmt.Sprintf("batch-nonlbl-%d", i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        "linux",
		})
		require.NoError(t, err)
		nonLblHosts[i] = h
	}

	// Create a label-scoped policy (no platform restriction).
	lblPol := newTestPolicy(t, ds, user1, "batch label cleanup", "", nil)
	lblPol.LabelsIncludeAny = []fleet.LabelIdent{{LabelName: inclLabel.Name}}
	require.NoError(t, ds.SavePolicy(ctx, lblPol, false, false))

	// Record policy results for all label-test hosts so policy_membership is populated.
	labelHosts := append([]*fleet.Host{lblHost}, nonLblHosts...)
	for _, h := range labelHosts {
		_, err := ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{lblPol.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
	}

	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, lblPol.ID))
	require.Equal(t, 6, count)

	// Run cleanupPolicyMembershipOnPolicyUpdate with no platform restriction so
	// only the label-based branch fires.
	err = cleanupPolicyMembershipOnPolicyUpdate(ctx, ds.reader(ctx), ds.writer(ctx), lblPol.ID, "" /* no platform filter */, ds.logger)
	require.NoError(t, err)

	// Only the host that belongs to the include label should remain.
	var lblHostIDs []uint
	require.NoError(t, ds.writer(ctx).Select(&lblHostIDs, `SELECT host_id FROM policy_membership WHERE policy_id = ?`, lblPol.ID))
	require.ElementsMatch(t, []uint{lblHost.ID}, lblHostIDs)
}

// policyCleanupFlags returns whether the policy has a full and a partial membership cleanup pending.
func policyCleanupFlags(t *testing.T, ds *Datastore, policyID uint) (removeAll, partial bool) {
	t.Helper()
	var flags struct {
		RemoveAll bool `db:"needs_full_membership_cleanup"`
		Partial   bool `db:"needs_partial_membership_cleanup"`
	}
	require.NoError(t, ds.writer(t.Context()).GetContext(t.Context(), &flags,
		`SELECT needs_full_membership_cleanup, needs_partial_membership_cleanup FROM policies WHERE id = ?`, policyID))
	return flags.RemoveAll, flags.Partial
}

// countRowsForTest runs a SELECT COUNT(*) on the primary, expanding slice arguments for IN (?).
func countRowsForTest(t *testing.T, ds *Datastore, stmt string, args ...any) int {
	t.Helper()
	stmt, args, err := sqlx.In(stmt, args...)
	require.NoError(t, err)
	var n int
	require.NoError(t, sqlx.GetContext(t.Context(), ds.writer(t.Context()), &n, stmt, args...))
	return n
}

func policyMembershipCount(t *testing.T, ds *Datastore, policyID uint) int {
	t.Helper()
	var count int
	require.NoError(t, ds.writer(t.Context()).GetContext(t.Context(), &count,
		`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, policyID))
	return count
}

func policyStatsCount(t *testing.T, ds *Datastore, policyID uint) int {
	t.Helper()
	var count int
	require.NoError(t, ds.writer(t.Context()).GetContext(t.Context(), &count,
		`SELECT COUNT(*) FROM policy_stats WHERE policy_id = ?`, policyID))
	return count
}

func recordFailingPolicyResults(t *testing.T, ds *Datastore, policyID uint, hosts []*fleet.Host) {
	t.Helper()
	for _, h := range hosts {
		_, err := ds.RecordPolicyQueryExecutions(t.Context(), h, map[uint]*bool{policyID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
	}
}

func testCleanupPendingPolicyMembership(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	setFlags := func(t *testing.T, policyID uint, removeAll, partial bool) {
		t.Helper()
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE policies SET needs_full_membership_cleanup = ?, needs_partial_membership_cleanup = ? WHERE id = ?`,
			removeAll, partial, policyID)
		require.NoError(t, err)
	}
	updatedAt := func(t *testing.T, policyID uint) time.Time {
		t.Helper()
		var ts time.Time
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &ts, `SELECT updated_at FROM policies WHERE id = ?`, policyID))
		return ts
	}

	t.Run("finishes an interrupted full cleanup", func(t *testing.T) {
		pol := newTestPolicy(t, ds, user, "interrupted full", "", nil)
		recordFailingPolicyResults(t, ds, pol.ID, newPolicyTestHosts(t, ds, 4, "interrupted-full"))
		setFlags(t, pol.ID, true, false)
		// An older second, so a clear that bumps updated_at can't match it by landing in the same second.
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE policies SET updated_at = DATE_SUB(updated_at, INTERVAL 1 HOUR) WHERE id = ?`, pol.ID)
		require.NoError(t, err)
		before := updatedAt(t, pol.ID)

		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
		assert.Zero(t, policyMembershipCount(t, ds, pol.ID))
		removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll)
		assert.False(t, partial)
		assert.Equal(t, before, updatedAt(t, pol.ID), "clearing the request isn't a policy change")
	})

	t.Run("clears a request with nothing left to delete", func(t *testing.T) {
		pol := newTestPolicy(t, ds, user, "nothing left", "", nil)
		setFlags(t, pol.ID, true, true)

		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
		removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll)
		assert.False(t, partial)
	})

	t.Run("re-applying an unchanged spec requests no cleanup", func(t *testing.T) {
		spec := &fleet.PolicySpec{Name: "reapplied", Query: "select 1;", Type: fleet.PolicyTypeDynamic}
		require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
		var pol fleet.Policy
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &pol, `SELECT id FROM policies WHERE name = ?`, spec.Name))
		removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll, "a new policy has no results to clean up")
		assert.False(t, partial, "a new policy has no results to clean up")
		hosts := newPolicyTestHosts(t, ds, 3, "reapplied")
		recordFailingPolicyResults(t, ds, pol.ID, hosts)

		spec.Query = "select 2;"
		require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
		recordFailingPolicyResults(t, ds, pol.ID, hosts)

		require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
		removeAll, partial = policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll)
		assert.False(t, partial)
		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
		assert.Equal(t, len(hosts), policyMembershipCount(t, ds, pol.ID))
	})

	t.Run("counts wait for the pending cleanup", func(t *testing.T) {
		pol := newTestPolicy(t, ds, user, "counts", "", nil)
		recordFailingPolicyResults(t, ds, pol.ID, newPolicyTestHosts(t, ds, 2, "counts"))
		setFlags(t, pol.ID, false, true)

		require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
		assert.Zero(t, policyStatsCount(t, ds, pol.ID), "counts must not be rebuilt from results about to be deleted")

		// The cleanup refreshes the counts itself, without waiting for the hourly aggregation.
		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
		got, err := ds.Policy(ctx, pol.ID)
		require.NoError(t, err)
		assert.Equal(t, uint(2), got.FailingHostCount)
		assert.NotNil(t, got.HostCountUpdatedAt)
	})

	t.Run("hourly reconcile leaves pending policies to the cleanup", func(t *testing.T) {
		pol := newTestPolicy(t, ds, user, "reconcile", "", nil)
		linuxHost := newTestHostWithPlatform(t, ds, "reconcile-linux", "ubuntu", nil)
		recordFailingPolicyResults(t, ds, pol.ID, []*fleet.Host{linuxHost})
		// A platform change an hour ago, which the reconcile would otherwise clean up.
		_, err := ds.writer(ctx).ExecContext(ctx, `
			UPDATE policies SET platforms = 'darwin', needs_partial_membership_cleanup = 1,
				created_at = DATE_SUB(NOW(), INTERVAL 2 HOUR), updated_at = DATE_SUB(NOW(), INTERVAL 1 HOUR)
			WHERE id = ?`, pol.ID)
		require.NoError(t, err)

		require.NoError(t, ds.CleanupPolicyMembership(ctx, time.Now()))
		assert.Equal(t, 1, policyMembershipCount(t, ds, pol.ID))

		require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
		assert.Zero(t, policyMembershipCount(t, ds, pol.ID))
	})

	t.Run("a label change through GitOps clears the counts", func(t *testing.T) {
		label, err := ds.NewLabel(ctx, &fleet.Label{Name: "label change counts", Query: "select 1;"})
		require.NoError(t, err)
		spec := &fleet.PolicySpec{Name: "label change counts", Query: "select 1;", Type: fleet.PolicyTypeDynamic}
		require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
		var pol fleet.Policy
		require.NoError(t, ds.writer(ctx).GetContext(ctx, &pol, `SELECT id FROM policies WHERE name = ?`, spec.Name))
		recordFailingPolicyResults(t, ds, pol.ID, newPolicyTestHosts(t, ds, 2, "label-change-counts"))
		require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
		require.Positive(t, policyStatsCount(t, ds, pol.ID))

		spec.LabelsIncludeAny = []string{label.Name}
		require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
		assert.Zero(t, policyStatsCount(t, ds, pol.ID))
		_, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.True(t, partial)
	})

	t.Run("a request made during the cleanup is not lost", func(t *testing.T) {
		orig := policyMembershipDeleteBatchSize
		policyMembershipDeleteBatchSize = 1
		t.Cleanup(func() { policyMembershipDeleteBatchSize = orig })

		pol := newTestPolicy(t, ds, user, "request during cleanup", "", nil)
		hosts := newPolicyTestHosts(t, ds, 2, "during-cleanup")
		recordFailingPolicyResults(t, ds, pol.ID, hosts)
		pol.Query = "SELECT 2;"
		require.NoError(t, ds.SavePolicy(ctx, pol, true, true))

		// Holds the cleanup after it deleted the first host's result.
		ingestionTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = ingestionTx.Rollback() }()
		_, err = ingestionTx.ExecContext(ctx, `SELECT 1 FROM policy_membership WHERE policy_id = ? AND host_id = ? FOR UPDATE`,
			pol.ID, hosts[1].ID)
		require.NoError(t, err)

		cleanupErr := make(chan error, 1)
		go func() { cleanupErr <- ds.CleanupPendingPolicyMembership(ctx) }()
		// Not policyMembershipCount: Eventually runs this off the test goroutine, where require can't stop the test.
		require.Eventually(t, func() bool {
			var count int
			err := ds.writer(ctx).GetContext(ctx, &count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, pol.ID)
			return err == nil && count == 1
		}, 10*time.Second, 50*time.Millisecond)

		// The first host reports for the old query, behind the cleanup, and then the query changes again.
		recordFailingPolicyResults(t, ds, pol.ID, hosts[:1])
		require.Equal(t, 2, policyMembershipCount(t, ds, pol.ID))
		pol.Query = "SELECT 3;"
		require.NoError(t, ds.SavePolicy(ctx, pol, true, true))
		require.NoError(t, ingestionTx.Rollback())

		require.NoError(t, <-cleanupErr)
		assert.Zero(t, policyMembershipCount(t, ds, pol.ID))
		removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll)
		assert.False(t, partial)
	})
}

// stallPolicyCleanup runs CleanupPendingPolicyMembership in the background, one host per batch, held at stallAt's
// result as a slow ingestion transaction would hold it. It returns once the results of the hosts behind are deleted.
func stallPolicyCleanup(t *testing.T, ds *Datastore, policyID uint, stallAt *fleet.Host, behind []*fleet.Host) (release func() error) {
	t.Helper()
	ctx := t.Context()
	orig := policyMembershipDeleteBatchSize
	policyMembershipDeleteBatchSize = 1
	t.Cleanup(func() { policyMembershipDeleteBatchSize = orig })

	lockTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lockTx.Rollback() })
	_, err = lockTx.ExecContext(ctx, `SELECT 1 FROM policy_membership WHERE policy_id = ? AND host_id = ? FOR UPDATE`,
		policyID, stallAt.ID)
	require.NoError(t, err)

	cleanupErr := make(chan error, 1)
	go func() { cleanupErr <- ds.CleanupPendingPolicyMembership(ctx) }()
	var once sync.Once
	var workerErr error
	release = func() error {
		once.Do(func() {
			_ = lockTx.Rollback()
			workerErr = <-cleanupErr
		})
		return workerErr
	}
	// Runs before the batch size is restored, so a failed test doesn't leave the worker running.
	t.Cleanup(func() { _ = release() })
	stmt, args, err := sqlx.In(`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ? AND host_id IN (?)`, policyID, hostIDs(behind))
	require.NoError(t, err)
	// Not countRowsForTest: Eventually runs this off the test goroutine, where require can't stop the test.
	require.Eventually(t, func() bool {
		var count int
		err := ds.writer(ctx).GetContext(ctx, &count, stmt, args...)
		return err == nil && count == 0
	}, 10*time.Second, 50*time.Millisecond)

	return release
}

// reportFailing records a failing result for each host the way ingestion does, and counts the hosts it made newly
// failing, which is what runs the policy's automations.
func reportFailing(t *testing.T, ds *Datastore, policyID uint, hosts []*fleet.Host, newlyFailing map[uint]int) {
	t.Helper()
	ctx := t.Context()
	for _, h := range hosts {
		incoming := map[uint]*bool{policyID: new(false)}
		flipped, _, err := ds.FlippingPoliciesForHost(ctx, h.ID, incoming)
		require.NoError(t, err)
		_, err = ds.RecordPolicyQueryExecutions(ctx, h, incoming, time.Now(), false, nil)
		require.NoError(t, err)
		if slices.Contains(flipped, policyID) {
			newlyFailing[h.ID]++
		}
	}
}

// testEditDuringFullCleanup checks that an edit requesting only a partial cleanup, made while a full cleanup runs,
// doesn't restart it, so a still-failing host the full cleanup already passed is newly failing only once.
func testEditDuringFullCleanup(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	noMembers, err := ds.NewLabel(ctx, &fleet.Label{Name: "no members", Query: "select 1;"})
	require.NoError(t, err)

	savePolicy := func(t *testing.T, name string) *fleet.Policy { return newTestPolicy(t, ds, user, name, "", nil) }
	saveQueryChange := func(pol *fleet.Policy) error {
		pol.Query = "SELECT 2;"
		return ds.SavePolicy(ctx, pol, true, true)
	}
	applySpec := func(pol *fleet.Policy, excludeAny ...string) error {
		return ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{{
			Name: pol.Name, Query: pol.Query, Type: fleet.PolicyTypeDynamic, LabelsExcludeAny: excludeAny,
		}})
	}

	// A server that predates the partial generation requests a cleanup with these statements.
	oldServerRequest := func(stmt string) func(pol *fleet.Policy) error {
		return func(pol *fleet.Policy) error {
			_, err := ds.writer(ctx).ExecContext(ctx, stmt, pol.ID)
			return err
		}
	}

	cases := []struct {
		name        string
		newPolicy   func(t *testing.T, name string) *fleet.Policy
		requestFull func(pol *fleet.Policy) error
		edit        func(pol *fleet.Policy) error
		// outOfScope is the platform of a host behind the cleanup that the edit takes out of scope.
		outOfScope string
		// rewipes means the full cleanup runs again, so the hosts behind it are newly failing a second time.
		rewipes bool
	}{
		{
			name: "rename", newPolicy: savePolicy, requestFull: saveQueryChange,
			edit: func(pol *fleet.Policy) error {
				pol.Name += " renamed"
				return ds.SavePolicy(ctx, pol, false, false)
			},
		},
		{
			name: "label", newPolicy: savePolicy, requestFull: saveQueryChange,
			edit: func(pol *fleet.Policy) error {
				pol.LabelsExcludeAny = []fleet.LabelIdent{{LabelName: noMembers.Name}}
				return ds.SavePolicy(ctx, pol, false, true)
			},
		},
		{
			name: "platform", newPolicy: savePolicy, requestFull: saveQueryChange, outOfScope: "darwin",
			edit: func(pol *fleet.Policy) error {
				pol.Platform = "linux"
				return ds.SavePolicy(ctx, pol, false, true)
			},
		},
		{
			name: "ApplyPolicySpecs labels",
			newPolicy: func(t *testing.T, name string) *fleet.Policy {
				pol := &fleet.Policy{Name: name, Query: "SELECT 1;"}
				require.NoError(t, applySpec(pol))
				require.NoError(t, ds.writer(ctx).GetContext(ctx, &pol.ID, `SELECT id FROM policies WHERE name = ?`, name))
				return pol
			},
			requestFull: func(pol *fleet.Policy) error {
				pol.Query = "SELECT 2;"
				return applySpec(pol)
			},
			edit: func(pol *fleet.Policy) error { return applySpec(pol, noMembers.Name) },
		},
		{
			name: "old server full request", newPolicy: savePolicy, requestFull: saveQueryChange, rewipes: true,
			edit: oldServerRequest(`UPDATE policies SET needs_full_membership_cleanup = 1,
				membership_cleanup_generation = membership_cleanup_generation + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`),
		},
		{
			// It can't tell an old server's partial request from a full one, so it runs the full cleanup again.
			name: "old server partial request", newPolicy: savePolicy, requestFull: saveQueryChange, rewipes: true,
			edit: oldServerRequest(`UPDATE policies SET needs_partial_membership_cleanup = 1,
				membership_cleanup_generation = membership_cleanup_generation + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			prefix := "edit-during-full-" + strings.ReplaceAll(c.name, " ", "-")
			pol := c.newPolicy(t, prefix)
			var outOfScope []*fleet.Host
			if c.outOfScope != "" {
				outOfScope = append(outOfScope, newTestHostWithPlatform(t, ds, prefix+"-out", c.outOfScope, nil))
			}
			hosts := newPolicyTestHosts(t, ds, 4, prefix)
			recordFailingPolicyResults(t, ds, pol.ID, slices.Concat(outOfScope, hosts))
			require.NoError(t, c.requestFull(pol))

			newlyFailing := map[uint]int{}
			behind := slices.Concat(outOfScope, hosts[:2])
			release := stallPolicyCleanup(t, ds, pol.ID, hosts[2], behind)
			reportFailing(t, ds, pol.ID, behind, newlyFailing)
			require.NoError(t, c.edit(pol))
			require.NoError(t, release())

			removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
			assert.False(t, removeAll)
			assert.False(t, partial)
			if len(outOfScope) > 0 {
				assert.Zero(t, countRowsForTest(t, ds, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ? AND host_id IN (?)`,
					pol.ID, hostIDs(outOfScope)), "the partial cleanup removes the results of hosts out of scope")
			}
			assert.Zero(t, policyStatsCount(t, ds, pol.ID), "counts stay not yet run after a full cleanup, until the aggregation")

			reportFailing(t, ds, pol.ID, hosts, newlyFailing)
			for i, h := range hosts {
				want := 1
				if c.rewipes && i < 2 {
					want = 2
				}
				assert.Equal(t, want, newlyFailing[h.ID], "newly failing count of host %d", h.ID)
			}
		})
	}
}

// testRequestDuringPartialCleanup checks that a request made during a partial cleanup runs after it: a full request as a
// full cleanup, and a partial request as another partial cleanup.
func testRequestDuringPartialCleanup(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	newMacs := func(prefix string) []*fleet.Host {
		return []*fleet.Host{
			newTestHostWithPlatform(t, ds, prefix+"-mac-0", "darwin", nil),
			newTestHostWithPlatform(t, ds, prefix+"-mac-1", "darwin", nil),
		}
	}

	t.Run("full request", func(t *testing.T) {
		pol := newTestPolicy(t, ds, user, "full during partial", "", nil)
		macs := newMacs("full-during-partial")
		linux := newPolicyTestHosts(t, ds, 2, "full-during-partial")
		recordFailingPolicyResults(t, ds, pol.ID, slices.Concat(macs, linux))
		pol.Platform = "linux"
		require.NoError(t, ds.SavePolicy(ctx, pol, false, true))

		release := stallPolicyCleanup(t, ds, pol.ID, macs[1], macs[:1])
		pol.Query = "SELECT 2;"
		require.NoError(t, ds.SavePolicy(ctx, pol, true, true))
		require.NoError(t, release())

		assert.Zero(t, policyMembershipCount(t, ds, pol.ID), "a full cleanup ran after the partial one")
		assert.Zero(t, policyStatsCount(t, ds, pol.ID))
		removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll)
		assert.False(t, partial)
	})

	t.Run("partial request", func(t *testing.T) {
		pol := newTestPolicy(t, ds, user, "partial during partial", "", nil)
		macs := newMacs("partial-during-partial")
		windows := newTestHostWithPlatform(t, ds, "partial-during-partial-windows", "windows", nil)
		linux := newPolicyTestHosts(t, ds, 2, "partial-during-partial")
		recordFailingPolicyResults(t, ds, pol.ID, slices.Concat(macs, []*fleet.Host{windows}, linux))
		pol.Platform = "linux,windows"
		require.NoError(t, ds.SavePolicy(ctx, pol, false, true))

		release := stallPolicyCleanup(t, ds, pol.ID, macs[1], macs[:1])
		pol.Platform = "linux"
		require.NoError(t, ds.SavePolicy(ctx, pol, false, true))
		require.NoError(t, release())

		assertPolicyMembership(t, ds, map[string]*fleet.Policy{pol.Name: pol}, map[string][]uint{pol.Name: hostIDs(linux)})
		got, err := ds.Policy(ctx, pol.ID)
		require.NoError(t, err)
		assert.Equal(t, uint(len(linux)), got.FailingHostCount, "partial cleanups on their own refresh the counts")
		assert.NotNil(t, got.HostCountUpdatedAt)
		removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
		assert.False(t, removeAll)
		assert.False(t, partial)
	})
}

// testPolicyChangesRequestMembershipCleanup checks that a change that invalidates a policy's results only requests their
// cleanup, so it doesn't wait on result ingestion, and that CleanupPendingPolicyMembership then removes them.
func testPolicyChangesRequestMembershipCleanup(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	cases := []struct {
		name   string
		change func(pol *fleet.Policy) error
	}{
		{"ApplyPolicySpecs", func(pol *fleet.Policy) error {
			return ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
				{Name: pol.Name, Query: "SELECT 1 WHERE 1 = 2;", Type: fleet.PolicyTypeDynamic},
			})
		}},
		{"SavePolicy", func(pol *fleet.Policy) error {
			pol.Query = "SELECT 1 WHERE 1 = 2;"
			return ds.SavePolicy(ctx, pol, true, true)
		}},
		{"ResetPolicy", func(pol *fleet.Policy) error {
			return ds.ResetPolicy(ctx, pol.ID)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pol := newTestPolicy(t, ds, user, "requested "+c.name, "", nil)
			hosts := newPolicyTestHosts(t, ds, 4, "requested-"+c.name)
			recordFailingPolicyResults(t, ds, pol.ID, hosts)
			require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
			require.Positive(t, policyStatsCount(t, ds, pol.ID))

			require.NoError(t, c.change(pol))
			removeAll, _ := policyCleanupFlags(t, ds, pol.ID)
			assert.True(t, removeAll)
			assert.Equal(t, len(hosts), policyMembershipCount(t, ds, pol.ID), "the change must leave the results to the cleanup")
			assert.Zero(t, policyStatsCount(t, ds, pol.ID))

			require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
			assert.Zero(t, policyMembershipCount(t, ds, pol.ID))
			removeAll, _ = policyCleanupFlags(t, ds, pol.ID)
			assert.False(t, removeAll)
		})
	}
}

// testSavePolicyDoesNotBlockUnrelatedPolicyIngestion guards the cross-policy reach: the
// per-batch host issues recompute locks policy_membership by host_id only, so it covers
// every policy those hosts belong to, not just the one being edited.
func testSavePolicyDoesNotBlockUnrelatedPolicyIngestion(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	// Batch > 1 so the multi-host recompute (and its blanket FOR UPDATE) actually runs.
	orig := policyMembershipDeleteBatchSize
	policyMembershipDeleteBatchSize = 5
	t.Cleanup(func() { policyMembershipDeleteBatchSize = orig })

	target := newTestPolicy(t, ds, user1, "target policy", "", nil)
	unrelated := newTestPolicy(t, ds, user1, "unrelated policy", "", nil)
	hosts := newPolicyTestHosts(t, ds, 40, "cross-policy")
	for _, h := range hosts {
		_, err := ds.RecordPolicyQueryExecutions(ctx, h,
			map[uint]*bool{target.ID: new(false), unrelated.ID: new(true)}, time.Now(), false, nil)
		require.NoError(t, err)
	}

	// Stall the wipe so it cannot finish before we probe; otherwise it completes in
	// milliseconds on a test database and the probe never overlaps it.
	barrier, err := ds.writer(ctx).Connx(ctx)
	require.NoError(t, err)
	defer barrier.Close() //nolint:errcheck // test cleanup
	barrierTx, err := barrier.BeginTxx(ctx, nil)
	require.NoError(t, err)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { _ = barrierTx.Rollback() }) }
	t.Cleanup(release)
	var locked int
	require.NoError(t, barrierTx.GetContext(ctx, &locked,
		`SELECT 1 FROM policy_membership WHERE policy_id = ? AND host_id = ? FOR UPDATE`,
		target.ID, hosts[len(hosts)-1].ID))

	// A short lock timeout turns "blocked" into a fast, unambiguous error.
	probe, err := ds.writer(ctx).Connx(ctx)
	require.NoError(t, err)
	defer probe.Close() //nolint:errcheck // test cleanup
	_, err = probe.ExecContext(ctx, `SET SESSION innodb_lock_wait_timeout = 1`)
	require.NoError(t, err)

	target.Query = "SELECT 1 WHERE 1 = 2;"
	saveErr := make(chan error, 1)
	go func() {
		if err := ds.SavePolicy(ctx, target, true, true); err != nil {
			saveErr <- err
			return
		}
		saveErr <- ds.CleanupPendingPolicyMembership(ctx)
	}()

	// Replay the RecordPolicyQueryExecutions upsert for the unrelated policy on a host the
	// wipe has already passed. Its accumulated locks must not cover this row.
	var attempts int
	var lockErrs []error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		attempts++
		if _, err := probe.ExecContext(ctx, `
			INSERT IGNORE INTO policy_membership (updated_at, policy_id, host_id, passes)
			VALUES (?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE updated_at = VALUES(updated_at), passes = VALUES(passes)`,
			time.Now(), unrelated.ID, hosts[0].ID, true); err != nil {
			lockErrs = append(lockErrs, err)
		}
	}
	require.Positive(t, attempts)
	release()
	require.NoError(t, <-saveErr)

	require.Empty(t, lockErrs,
		"ingestion for an unrelated policy was blocked by a policy edit (%d attempts): %v", attempts, lockErrs)
	// The unrelated policy keeps its rows; only the edited policy is wiped.
	var count int
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, unrelated.ID))
	assert.Equal(t, len(hosts), count)
	require.NoError(t, ds.writer(ctx).Get(&count, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, target.ID))
	assert.Zero(t, count)
}

// testSavePolicyPartialMembershipCleanup covers a save that keeps the results: it requests a partial cleanup, which
// removes only the hosts the policy no longer targets. testPolicyChangesRequestMembershipCleanup covers the full cleanup.
func testSavePolicyPartialMembershipCleanup(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	pol := newTestPolicy(t, ds, user, "partial cleanup policy", "", nil)
	macHost := newTestHostWithPlatform(t, ds, "partial-mac", "darwin", nil)
	linuxHost := newTestHostWithPlatform(t, ds, "partial-linux", "ubuntu", nil)
	recordFailingPolicyResults(t, ds, pol.ID, []*fleet.Host{macHost, linuxHost})
	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
	require.Positive(t, policyStatsCount(t, ds, pol.ID))

	pol.Platform = "darwin"
	require.NoError(t, ds.SavePolicy(ctx, pol, false, false))
	removeAll, partial := policyCleanupFlags(t, ds, pol.ID)
	assert.False(t, removeAll)
	assert.True(t, partial)
	assert.Equal(t, 2, policyMembershipCount(t, ds, pol.ID), "the save must leave the results to the cleanup")
	assert.Positive(t, policyStatsCount(t, ds, pol.ID), "counts must be kept")

	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	assertPolicyMembership(t, ds, map[string]*fleet.Policy{pol.Name: pol}, map[string][]uint{pol.Name: {macHost.ID}})
	_, partial = policyCleanupFlags(t, ds, pol.ID)
	assert.False(t, partial)
}

// newPolicyTestHosts creates n linux hosts with unique identifiers derived from prefix.
func newPolicyTestHosts(t *testing.T, ds *Datastore, n int, prefix string) []*fleet.Host {
	t.Helper()
	ctx := context.Background()
	hosts := make([]*fleet.Host, n)
	for i := range hosts {
		id := fmt.Sprintf("%s-%d", prefix, i)
		h, err := ds.NewHost(ctx, &fleet.Host{
			OsqueryHostID:   &id,
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &id,
			UUID:            id,
			Hostname:        id,
			Platform:        "linux",
		})
		require.NoError(t, err)
		hosts[i] = h
	}
	return hosts
}

func testSyncPatchPolicyQueries(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	const staleQuery = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.stale' AND version_compare(bundle_short_version, '1.0') < 0);"
	const fixedQuery = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.stale' AND version_compare(bundle_version, '100') < 0);"
	const otherQuery = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.example.other' AND version_compare(bundle_short_version, '1.0') < 0);"

	addFMA := func(name, bundleID, patchQuery string) (installerID, titleID uint) {
		fma, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
			Name: name, Slug: name + "/darwin", Platform: "darwin", UniqueIdentifier: bundleID,
		})
		require.NoError(t, err)
		tfr, err := fleet.NewTempFileReader(strings.NewReader(name), t.TempDir)
		require.NoError(t, err)
		installerID, titleID, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID: &team.ID, Title: name, Source: "apps", Platform: "darwin", BundleIdentifier: bundleID,
			InstallScript: "echo install", UninstallScript: "echo uninstall",
			InstallerFile: tfr, StorageID: name, Filename: name + ".pkg", Version: "1.0",
			UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{}, FleetMaintainedAppID: &fma.ID,
			PatchQuery: patchQuery,
		})
		require.NoError(t, err)
		return installerID, titleID
	}
	staleInstallerID, staleTitleID := addFMA("stale", "com.example.stale", staleQuery)
	_, otherTitleID := addFMA("other", "com.example.other", otherQuery)

	stalePolicy, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{Type: fleet.PolicyTypePatch, PatchSoftwareTitleID: &staleTitleID})
	require.NoError(t, err)
	otherPolicy, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{Type: fleet.PolicyTypePatch, PatchSoftwareTitleID: &otherTitleID})
	require.NoError(t, err)

	setInstallerPatchQuery := func(query string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE software_installers SET patch_query = ? WHERE id = ?`, query, staleInstallerID)
			return err
		})
	}
	policyQuery := func(policyID uint) string {
		p, err := ds.Policy(ctx, policyID)
		require.NoError(t, err)
		return p.Query
	}
	policyResultCounts := func(policyID uint) (membership int, stats int) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if err := sqlx.GetContext(ctx, q, &membership, `SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, policyID); err != nil {
				return err
			}
			return sqlx.GetContext(ctx, q, &stats, `SELECT COUNT(*) FROM policy_stats WHERE policy_id = ?`, policyID)
		})
		return membership, stats
	}

	host := test.NewHost(t, ds, "host1", "1", "host1key", "host1uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
	recordResults := func() {
		_, err := ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{stalePolicy.ID: new(false), otherPolicy.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
		require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
	}
	recordResults()

	// Policies already in step with their installers keep their results.
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, staleQuery, policyQuery(stalePolicy.ID))
	membership, stats := policyResultCounts(stalePolicy.ID)
	require.Equal(t, 1, membership)
	require.Equal(t, 1, stats)

	// An installer whose patch query was refreshed in place, without its policy.
	setInstallerPatchQuery(fixedQuery)
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, fixedQuery, policyQuery(stalePolicy.ID))
	removeAll, _ := policyCleanupFlags(t, ds, stalePolicy.ID)
	require.True(t, removeAll, "a changed query must request the removal of stale policy membership")
	_, stats = policyResultCounts(stalePolicy.ID)
	require.Zero(t, stats, "a changed query must clear stale policy stats")
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))
	membership, _ = policyResultCounts(stalePolicy.ID)
	require.Zero(t, membership)

	// The other policy was already current, so it's untouched.
	require.Equal(t, otherQuery, policyQuery(otherPolicy.ID))
	membership, stats = policyResultCounts(otherPolicy.ID)
	require.Equal(t, 1, membership)
	require.Equal(t, 1, stats)

	// A second pass has nothing to do.
	recordResults()
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	membership, _ = policyResultCounts(stalePolicy.ID)
	require.Equal(t, 1, membership)

	// Without a patch query the default one is generated, as when the policy was created.
	setInstallerPatchQuery("")
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, staleQuery, policyQuery(stalePolicy.ID))

	// A newer cached version that isn't active yet doesn't move the policy.
	v2ID, err := ds.InsertFleetMaintainedAppVersion(ctx, staleInstallerID, &fleet.UploadSoftwareInstallerPayload{
		Version: "2.0", StorageID: "stale2", Filename: "stale2.pkg", Extension: "pkg",
		InstallScript: "echo install", UninstallScript: "echo uninstall", PatchQuery: fixedQuery,
	})
	require.NoError(t, err)
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, staleQuery, policyQuery(stalePolicy.ID))

	// The flip generates the same query the sync does, so the sync keeps the results.
	require.NoError(t, ds.SetFleetMaintainedAppActiveInstaller(ctx, &fleet.UpdateSoftwareInstallerPayload{TeamID: &team.ID, TitleID: staleTitleID}, v2ID))
	require.Equal(t, fixedQuery, policyQuery(stalePolicy.ID))
	recordResults()
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, fixedQuery, policyQuery(stalePolicy.ID))
	membership, _ = policyResultCounts(stalePolicy.ID)
	require.Equal(t, 1, membership)

	// No-team Windows title without a patch query: the default programs query.
	winFMA, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name: "Example Win", Slug: "example-win/windows", Platform: "windows", UniqueIdentifier: "Example Win",
	})
	require.NoError(t, err)
	tfr, err := fleet.NewTempFileReader(strings.NewReader("win"), t.TempDir)
	require.NoError(t, err)
	_, winTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		Title: "Example Win", Source: "programs", Platform: "windows",
		InstallScript: "install", UninstallScript: "uninstall",
		InstallerFile: tfr, StorageID: "win", Filename: "win.msi", Extension: "msi", Version: "1.0",
		UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{}, FleetMaintainedAppID: &winFMA.ID,
	})
	require.NoError(t, err)
	winPolicy, err := ds.NewTeamPolicy(ctx, 0, &user.ID, fleet.PolicyPayload{Type: fleet.PolicyTypePatch, PatchSoftwareTitleID: &winTitleID})
	require.NoError(t, err)
	const winQuery = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM programs WHERE name = 'Example Win' AND version_compare(version, '1.0') < 0);"
	require.Equal(t, winQuery, winPolicy.Query)
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, winQuery, policyQuery(winPolicy.ID))

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE policies SET query = 'SELECT 1;' WHERE id = ?`, winPolicy.ID)
		return err
	})
	require.NoError(t, ds.SyncPatchPolicyQueries(ctx))
	require.Equal(t, winQuery, policyQuery(winPolicy.ID))
}

func testTeamPatchPolicy(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	payload := &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		StorageID:         "storage1",
		Filename:          "maintained1",
		Title:             "Maintained1",
		Version:           "1.0",
		Source:            "apps",
		Platform:          "darwin",
		BundleIdentifier:  "fleet.maintained1",
		UserID:            user1.ID,
		TeamID:            &team1.ID,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	}
	installerID, titleID, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), payload)
	require.NoError(t, err)

	// create a patch policy for an installer with no associated FMA
	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                 "p1",
		Query:                "SELECT 1;",
		Type:                 fleet.PolicyTypePatch,
		PatchSoftwareTitleID: &titleID,
	})
	require.ErrorContains(t, err, "Software installer for Fleet maintained app with title ID")

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "Maintained1",
		Slug:             "maintained1",
		Platform:         "darwin",
		UniqueIdentifier: "fleet.maintained1",
	})
	require.NoError(t, err)

	require.NoError(t, ds.DeleteSoftwareInstaller(ctx, installerID))

	payload.FleetMaintainedAppID = &maintainedApp.ID
	installerID, titleID, err = ds.MatchOrCreateSoftwareInstaller(context.Background(), payload)
	require.NoError(t, err)

	p1, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                 "p1",
		Query:                "SELECT 1;",
		Type:                 fleet.PolicyTypePatch,
		PatchSoftwareTitleID: &titleID,
	})
	require.NoError(t, err)
	require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'fleet.maintained1' AND version_compare(bundle_short_version, '1.0') < 0);", p1.Query)

	_, err = ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:     "p2",
		Query:    "SELECT 1;",
		Platform: "darwin",
	})
	require.NoError(t, err)

	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{p1.ID})
	require.NoError(t, err)

	// everything automatically generated
	p3, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Type:                 fleet.PolicyTypePatch,
		PatchSoftwareTitleID: &titleID,
		Hidden:               true,
	})
	require.NoError(t, err)
	require.True(t, p3.Hidden)
	require.Equal(t, "macOS - Maintained1 up to date", p3.Name)
	require.Equal(t, "Outdated software might introduce security vulnerabilities or compatibility issues.", p3.Description)
	require.Equal(t, "Install the latest version from self-service.", *p3.Resolution)
	require.Equal(t, "darwin", p3.Platform)
	require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'fleet.maintained1' AND version_compare(bundle_short_version, '1.0') < 0);", p3.Query)

	_, err = ds.DeleteTeamPolicies(ctx, team1.ID, []uint{p3.ID})
	require.NoError(t, err)

	// some fields should not be overwritten
	p4, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Name:                 "name",
		Description:          "description",
		Resolution:           "resolution",
		Type:                 fleet.PolicyTypePatch,
		PatchSoftwareTitleID: &titleID,
	})
	require.NoError(t, err)
	require.Equal(t, "name", p4.Name)
	require.Equal(t, "description", p4.Description)
	require.Equal(t, "resolution", *p4.Resolution)
	require.Equal(t, "darwin", p4.Platform)
	require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'fleet.maintained1' AND version_compare(bundle_short_version, '1.0') < 0);", p4.Query)

	// test GetPatchPolicy
	data, err := ds.GetPatchPolicy(ctx, &team1.ID, titleID)
	require.NoError(t, err)
	require.Equal(t, p4.ID, data.ID)
	require.Equal(t, p4.Name, data.Name)
	require.False(t, data.NotifyBeforePatching)
	require.False(t, data.ForcePatch)

	// set the patch policy to install the Fleet-maintained app with no other patch option, force_patch should be set
	p4.SoftwareInstallerID = &installerID
	require.NoError(t, ds.SavePolicy(ctx, p4, false, false))

	data, err = ds.GetPatchPolicy(ctx, &team1.ID, titleID)
	require.NoError(t, err)
	require.True(t, data.ForcePatch)

	// notify_before_patching round-trips through SavePolicy and both read paths.
	p4.NotifyBeforePatching = true
	require.NoError(t, ds.SavePolicy(ctx, p4, false, false))

	reloaded, err := ds.Policy(ctx, p4.ID)
	require.NoError(t, err)
	require.True(t, reloaded.NotifyBeforePatching)
	require.False(t, reloaded.PatchWhenClosed)

	data, err = ds.GetPatchPolicy(ctx, &team1.ID, titleID)
	require.NoError(t, err)
	require.True(t, data.NotifyBeforePatching)
	require.False(t, data.ForcePatch)

	payload2 := &fleet.UploadSoftwareInstallerPayload{
		Filename:        "bar",
		Title:           "bar",
		UserID:          user1.ID,
		TeamID:          &team1.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	}
	_, titleID2, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), payload2)
	require.NoError(t, err)

	_, err = ds.GetPatchPolicy(ctx, &team1.ID, titleID2)
	require.True(t, fleet.IsNotFound(err))

	maintainedApp2, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "Maintained2",
		Slug:             "maintained2",
		Platform:         "windows",
		UniqueIdentifier: "fleet.maintained2",
	})
	require.NoError(t, err)

	payload3 := &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		PreInstallQuery:      "SELECT 1",
		PostInstallScript:    "world",
		StorageID:            "storage2",
		Filename:             "maintained2",
		Title:                "Maintained2",
		Version:              "1.0",
		Source:               "programs",
		Platform:             "windows",
		BundleIdentifier:     "fleet.maintained2",
		UserID:               user1.ID,
		TeamID:               &team1.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp2.ID,
	}
	_, titleID3, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), payload3)
	require.NoError(t, err)

	p5, err := ds.NewTeamPolicy(ctx, team1.ID, &user1.ID, fleet.PolicyPayload{
		Type:                 fleet.PolicyTypePatch,
		PatchSoftwareTitleID: &titleID3,
	})
	require.NoError(t, err)
	require.Equal(t, "Windows - Maintained2 up to date", p5.Name)
	require.Equal(t, "windows", p5.Platform)
	require.Equal(t, "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM programs WHERE name = 'Maintained2' AND version_compare(version, '1.0') < 0);", p5.Query)

	//////////////////////////////////////////////
	// ApplyPolicySpecs

	// Test ApplyPolicySpecs with patch policies using a separate team.
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	// Set up an FMA installer on team2 for the valid slug test.
	team2Payload := &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		PreInstallQuery:      "SELECT 1",
		PostInstallScript:    "world",
		StorageID:            "storage-team2",
		Filename:             "maintained1-team2",
		Title:                "Maintained1",
		Version:              "1.0",
		Source:               "apps",
		Platform:             "darwin",
		BundleIdentifier:     "fleet.maintained1",
		UserID:               user1.ID,
		TeamID:               &team2.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp.ID,
	}
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, team2Payload)
	require.NoError(t, err)

	// ApplyPolicySpecs with type=patch and empty fleet_maintained_app_slug should return an error.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:  "patch-no-slug",
			Query: "SELECT 1;",
			Team:  "team2",
			Type:  fleet.PolicyTypePatch,
		},
	})
	require.Error(t, err)

	// ApplyPolicySpecs with type=patch and a non-existent fleet_maintained_app_slug should return an error.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "patch-bad-slug",
			Query:                  "SELECT 1;",
			Team:                   "team2",
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "nonexistent-slug",
		},
	})
	require.Error(t, err)

	// ApplyPolicySpecs with type=patch and a valid fleet_maintained_app_slug should succeed.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "patch-valid-slug",
			Query:                  "SELECT 1;",
			Team:                   "team2",
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "maintained1",
		},
	})
	require.NoError(t, err)

	// Verify the policy was created with the expected auto-generated query and platform.
	policies, _, err := ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, "patch-valid-slug", policies[0].Name)
	require.Equal(t, fleet.PolicyTypePatch, policies[0].Type)
	require.Equal(t, "darwin", policies[0].Platform)
	require.Contains(t, policies[0].Query, "fleet.maintained1")

	// Renaming a patch policy via ApplyPolicySpecs should update it, not delete it.
	previousID := policies[0].ID
	var previousChecksum []byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &previousChecksum, `SELECT checksum FROM policies WHERE id = ?`, previousID)
	})

	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "patch-renamed",
			Query:                  "SELECT 1;",
			Team:                   "team2",
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "maintained1",
		},
	})
	require.NoError(t, err)

	policies, _, err = ds.ListTeamPolicies(ctx, team2.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, previousID, policies[0].ID)
	require.Equal(t, "patch-renamed", policies[0].Name)
	require.Equal(t, fleet.PolicyTypePatch, policies[0].Type)

	var newChecksum []byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &newChecksum, `SELECT checksum FROM policies WHERE id = ?`, previousID)
	})
	require.NotEqual(t, previousChecksum, newChecksum)
}

// testApplyPolicySpecsDynamicAndPatchSameFMA is a regression test for a unique
// index collision on (team_id, patch_software_title_id). A dynamic policy that
// carries fleet_maintained_app_slug (e.g. install_software automation) must not
// reuse the FMA's title id in patch_software_title_id, otherwise a separate
// patch policy on the same team and FMA collides with it.
func testApplyPolicySpecsDynamicAndPatchSameFMA(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-fma-collision"})
	require.NoError(t, err)

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "Maintained1",
		Slug:             "maintained1",
		Platform:         "darwin",
		UniqueIdentifier: "fleet.maintained1",
	})
	require.NoError(t, err)

	_, fmaTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		PreInstallQuery:      "SELECT 1",
		PostInstallScript:    "world",
		StorageID:            "storage-fma-collision",
		Filename:             "maintained1",
		Title:                "Maintained1",
		Version:              "1.0",
		Source:               "apps",
		Platform:             "darwin",
		BundleIdentifier:     "fleet.maintained1",
		UserID:               user1.ID,
		TeamID:               &team1.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp.ID,
	})
	require.NoError(t, err)

	// Apply a dynamic install_software policy that references the FMA slug. With
	// the bug, the FMA's title id was written into patch_software_title_id even
	// though spec.Type was dynamic.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "install-fma-dynamic",
			Query:                  "SELECT 1;",
			Team:                   team1.Name,
			Platform:               "darwin",
			Type:                   fleet.PolicyTypeDynamic,
			FleetMaintainedAppSlug: "maintained1",
			SoftwareTitleID:        &fmaTitleID,
		},
	})
	require.NoError(t, err)

	// Apply a patch policy on the same team for the same FMA slug. With the bug
	// this collided with the dynamic row on (team_id, patch_software_title_id).
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "patch-fma",
			Query:                  "SELECT 1;",
			Team:                   team1.Name,
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "maintained1",
		},
	})
	require.NoError(t, err)

	// Verify both policies exist and that patch_software_title_id is only set on
	// the patch policy.
	type policyRow struct {
		Name                 string `db:"name"`
		Type                 string `db:"type"`
		PatchSoftwareTitleID *uint  `db:"patch_software_title_id"`
	}
	var rows []policyRow
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &rows,
			`SELECT name, type, patch_software_title_id FROM policies WHERE team_id = ? ORDER BY type`,
			team1.ID,
		)
	})
	require.Len(t, rows, 2)

	byType := make(map[string]policyRow, len(rows))
	for _, r := range rows {
		byType[r.Type] = r
	}

	dyn, ok := byType[fleet.PolicyTypeDynamic]
	require.True(t, ok, "dynamic policy must be persisted")
	require.Equal(t, "install-fma-dynamic", dyn.Name)
	require.Nil(t, dyn.PatchSoftwareTitleID, "dynamic policy must not set patch_software_title_id")

	patch, ok := byType[fleet.PolicyTypePatch]
	require.True(t, ok, "patch policy must be persisted")
	require.Equal(t, "patch-fma", patch.Name)
	require.NotNil(t, patch.PatchSoftwareTitleID, "patch policy must set patch_software_title_id")
	require.Equal(t, fmaTitleID, *patch.PatchSoftwareTitleID)
}

func testApplyPolicySpecsPatchWhenClosedRejectsPreInstallQuery(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-pwc-pre-install"})
	require.NoError(t, err)

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "Maintained2",
		Slug:             "maintained2",
		Platform:         "darwin",
		UniqueIdentifier: "fleet.maintained2",
	})
	require.NoError(t, err)

	// The package carries a user-set pre-install query.
	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		PreInstallQuery:      "SELECT 1",
		StorageID:            "storage-pwc-pre-install",
		Filename:             "maintained2",
		Title:                "Maintained2",
		Version:              "1.0",
		Source:               "apps",
		Platform:             "darwin",
		BundleIdentifier:     "fleet.maintained2",
		UserID:               user1.ID,
		TeamID:               &team1.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp.ID,
	})
	require.NoError(t, err)

	spec := func(patchWhenClosed, notifyBeforePatching, patchDeadline bool) []*fleet.PolicySpec {
		return []*fleet.PolicySpec{{
			Name:                   "patch-fma-when-closed",
			Query:                  "SELECT 1;",
			Team:                   team1.Name,
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "maintained2",
			PatchWhenClosed:        patchWhenClosed,
			NotifyBeforePatching:   notifyBeforePatching,
			PatchDeadline:          patchDeadline,
		}}
	}

	// The rejected batch wrote nothing.
	assertNothingWritten := func() {
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM policies WHERE name = ?`, "patch-fma-when-closed")
		})
		require.Zero(t, count)
	}

	// patch_when_closed is rejected while the package has its own pre-install query.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, spec(true, false, false))
	require.ErrorContains(t, err, `pre_install_query can't be set on Fleet-maintained app "maintained2" when patch_when_closed is true`)
	assertNothingWritten()

	// notify_before_patching is rejected for the same reason, and names itself in the error.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, spec(false, true, false))
	require.ErrorContains(t, err, `pre_install_query can't be set on Fleet-maintained app "maintained2" when notify_before_patching is true`)
	assertNothingWritten()

	err = ds.ApplyPolicySpecs(ctx, user1.ID, spec(false, false, true))
	require.ErrorContains(t, err, `pre_install_query can't be set on Fleet-maintained app "maintained2" when patch_deadline is true`)
	assertNothingWritten()

	// The same spec applies without any patch option.
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, spec(false, false, false)))
}

func testApplyPolicySpecsNotifyBeforePatchingRejectsWindows(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-nbp-windows"})
	require.NoError(t, err)

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "MaintainedWin",
		Slug:             "maintained-win",
		Platform:         "windows",
		UniqueIdentifier: "fleet.maintainedwin",
	})
	require.NoError(t, err)

	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		StorageID:            "storage-nbp-windows",
		Filename:             "maintained-win",
		Title:                "MaintainedWin",
		Version:              "1.0",
		Source:               "programs",
		Platform:             "windows",
		BundleIdentifier:     "fleet.maintainedwin",
		UserID:               user1.ID,
		TeamID:               &team1.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp.ID,
	})
	require.NoError(t, err)

	spec := func(notifyBeforePatching, patchDeadline bool) []*fleet.PolicySpec {
		return []*fleet.PolicySpec{{
			Name:                   "patch-fma-notify",
			Query:                  "SELECT 1;",
			Team:                   team1.Name,
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "maintained-win",
			NotifyBeforePatching:   notifyBeforePatching,
			PatchDeadline:          patchDeadline,
		}}
	}

	// notify_before_patching is macOS-only, so a Windows Fleet-maintained app is rejected.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, spec(true, false))
	require.ErrorContains(t, err, fleet.ErrPolicyNotifyBeforePatchingRequiresMacOS.Error())

	err = ds.ApplyPolicySpecs(ctx, user1.ID, spec(false, true))
	require.ErrorContains(t, err, fleet.ErrPolicyPatchDeadlineRequiresMacOS.Error())

	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM policies WHERE name = ?`, "patch-fma-notify")
	})
	require.Zero(t, count)

	// The same Windows patch policy applies without notify_before_patching.
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, spec(false, false)))
}

func testPatchDeadlineRoundTrip(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-patch-deadline"})
	require.NoError(t, err)

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "MaintainedDeadline",
		Slug:             "maintained-deadline",
		Platform:         "darwin",
		UniqueIdentifier: "fleet.maintaineddeadline",
	})
	require.NoError(t, err)
	_, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		StorageID:            "storage-deadline",
		Filename:             "maintained-deadline",
		Title:                "MaintainedDeadline",
		Version:              "1.0",
		Source:               "apps",
		Platform:             "darwin",
		BundleIdentifier:     "fleet.maintaineddeadline",
		UserID:               user.ID,
		TeamID:               &team.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp.ID,
	})
	require.NoError(t, err)

	// Create.
	p, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{
		Name:                         "deadline",
		Type:                         fleet.PolicyTypePatch,
		PatchSoftwareTitleID:         &titleID,
		PatchDeadline:                true,
		ContinuousAutomationsEnabled: true,
	})
	require.NoError(t, err)
	require.True(t, p.PatchDeadline)
	require.False(t, p.PatchWhenClosed)
	require.False(t, p.NotifyBeforePatching)

	reloaded, err := ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.True(t, reloaded.PatchDeadline)

	data, err := ds.GetPatchPolicy(ctx, &team.ID, titleID)
	require.NoError(t, err)
	require.True(t, data.PatchDeadline)
	require.False(t, data.NotifyBeforePatching)

	list, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.True(t, list[0].PatchDeadline)

	// SavePolicy.
	p.PatchDeadline = false
	p.NotifyBeforePatching = true
	require.NoError(t, ds.SavePolicy(ctx, p, false, false))
	data, err = ds.GetPatchPolicy(ctx, &team.ID, titleID)
	require.NoError(t, err)
	require.False(t, data.PatchDeadline)
	require.True(t, data.NotifyBeforePatching)

	// ApplyPolicySpecs sets it, forces continuous automations on, and clears it again.
	applySpec := func(patchDeadline bool) {
		require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{{
			Name:                   "deadline",
			Team:                   team.Name,
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "maintained-deadline",
			PatchDeadline:          patchDeadline,
		}}))
	}
	applySpec(true)
	reloaded, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.True(t, reloaded.PatchDeadline)
	require.False(t, reloaded.NotifyBeforePatching)
	require.True(t, reloaded.ContinuousAutomationsEnabled)

	applySpec(false)
	reloaded, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.False(t, reloaded.PatchDeadline)
	require.False(t, reloaded.ContinuousAutomationsEnabled)
}

// testApplyPolicySpecsRenamePatchPolicyRegression43687 reproduces the customer
// scenario from issue #43687: GitOps renaming a patch policy that references
// an FMA (e.g. "Adobe Reader up to date" -> "Adobe Reader") used to 5xx with
// "applying policy specs: select policies id: sql: no rows in result set"
// because the upsert UPDATE matched by (team_id, patch_software_title_id) but
// did not update the name, and the post-upsert SELECT then looked up the row
// by the new name and found nothing.
func testApplyPolicySpecsRenamePatchPolicyRegression43687(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-43687"})
	require.NoError(t, err)

	maintainedApp, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
		Name:             "Adobe Reader",
		Slug:             "adobe-reader/darwin",
		Platform:         "darwin",
		UniqueIdentifier: "com.adobe.Reader",
	})
	require.NoError(t, err)

	_, _, err = ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		PreInstallQuery:      "SELECT 1",
		PostInstallScript:    "world",
		StorageID:            "storage-43687",
		Filename:             "adobe-reader",
		Title:                "Adobe Reader",
		Version:              "1.0",
		Source:               "apps",
		Platform:             "darwin",
		BundleIdentifier:     "com.adobe.Reader",
		UserID:               user1.ID,
		TeamID:               &team.ID,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &maintainedApp.ID,
	})
	require.NoError(t, err)

	// Apply the original patch policy with the auto-generated-style name.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "Adobe Reader up to date",
			Team:                   team.Name,
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "adobe-reader/darwin",
		},
	})
	require.NoError(t, err)

	policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, "Adobe Reader up to date", policies[0].Name)
	originalID := policies[0].ID

	// Rename the policy via GitOps. Same FMA slug, only the name changes. The
	// pre-fix code path failed here with "select policies id: sql: no rows in
	// result set" because the ON DUPLICATE KEY UPDATE matched by
	// (team_id, patch_software_title_id) but did not update name, and the
	// follow-up SELECT WHERE name = "Adobe Reader" returned no rows.
	err = ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:                   "Adobe Reader",
			Team:                   team.Name,
			Type:                   fleet.PolicyTypePatch,
			FleetMaintainedAppSlug: "adobe-reader/darwin",
		},
	})
	require.NoError(t, err)

	// The same row must now carry the new name (update, not delete + recreate).
	policies, _, err = ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, originalID, policies[0].ID)
	require.Equal(t, "Adobe Reader", policies[0].Name)
	require.Equal(t, fleet.PolicyTypePatch, policies[0].Type)
}

func testTeamPolicyAutomationFilter(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

	gpol, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
		Name:        "query 1",
		Query:       "select 1;",
		Description: "query desc",
		Resolution:  "query resolution",
	})
	require.NoError(t, err)

	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), &fleet.UploadSoftwareInstallerPayload{
		InstallScript:     "hello",
		PreInstallQuery:   "SELECT 1",
		PostInstallScript: "world",
		StorageID:         "storage1",
		Filename:          "file1",
		Title:             "file1",
		Version:           "1.0",
		Source:            "apps",
		UserID:            user1.ID,
		TeamID:            nil,
		ValidatedLabels:   &fleet.LabelIdentsWithScope{},
	})
	require.NoError(t, err)

	// Add an FMA.
	fma, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{ID: 1})
	require.NoError(t, err)

	payload := &fleet.UploadSoftwareInstallerPayload{
		InstallScript:        "hello",
		PreInstallQuery:      "SELECT 1",
		PostInstallScript:    "world",
		StorageID:            "storage-maintained1",
		Filename:             "maintained1",
		Title:                "Maintained1",
		Version:              "1.0",
		Source:               "apps",
		Platform:             "darwin",
		BundleIdentifier:     "fleet.maintained1",
		UserID:               user1.ID,
		TeamID:               nil,
		ValidatedLabels:      &fleet.LabelIdentsWithScope{},
		FleetMaintainedAppID: &fma.ID,
	}
	_, titleID2, err := ds.MatchOrCreateSoftwareInstaller(context.Background(), payload)
	require.NoError(t, err)

	test.CreateInsertGlobalVPPToken(t, ds)

	// create team1 app
	teamApp, err := ds.InsertVPPAppWithTeam(ctx, &fleet.VPPApp{
		Name: "vpp1", BundleIdentifier: "com.app.appy",
		VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "adam_app", Platform: fleet.MacOSPlatform}},
	}, nil, nil)
	require.NoError(t, err)
	teamAppMeta, err := ds.GetVPPAppMetadataByTeamAndTitleID(ctx, nil, teamApp.TitleID)
	require.NoError(t, err)

	// Create policies with automations
	teamInstallerPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:                "query 2",
		Query:               "select 1;",
		SoftwareInstallerID: &installerID,
	})
	require.NoError(t, err)

	teamAppStorePolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:           "query 3",
		Query:          "select 1;",
		VPPAppsTeamsID: &teamAppMeta.VPPAppsTeamsID,
	})
	require.NoError(t, err)

	script, err := ds.NewScript(context.Background(), &fleet.Script{
		TeamID:         nil,
		Name:           "hello-world.sh",
		ScriptContents: "echo 'Hello World'",
	})
	require.NoError(t, err)
	teamScriptPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:     "query 4",
		Query:    "SELECT 1;",
		ScriptID: &script.ID,
	})
	require.NoError(t, err)

	teamCalendarPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:                  "query 5",
		Query:                 "SELECT 1;",
		CalendarEventsEnabled: true,
	})
	require.NoError(t, err)

	teamConditionalPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:                     "query 6",
		Query:                    "SELECT 1;",
		ConditionalAccessEnabled: true,
	})
	require.NoError(t, err)

	teamWebhookPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:  "query 7",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	teamPatchPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:                 "query 8",
		Query:                "SELECT 1;",
		Type:                 fleet.PolicyTypePatch,
		PatchSoftwareTitleID: &titleID2,
	})
	require.NoError(t, err)

	// TODO: test ticket integration policies?

	setWebhooksAndTickets(t, ds, teamWebhookPolicy.ID)
	// The "other" filter only matches the fleet's own policies, not inherited ones.
	setWebhooksAndTickets(t, ds, gpol.ID)

	// All policies are listed
	merged, err := ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "", "")
	require.NoError(t, err)

	require.Len(t, merged, 8)
	assert.Equal(t, gpol.ID, merged[0].ID)
	assert.Equal(t, teamInstallerPolicy.ID, merged[1].ID)
	assert.Equal(t, teamAppStorePolicy.ID, merged[2].ID)
	assert.Equal(t, teamScriptPolicy.ID, merged[3].ID)
	assert.Equal(t, teamCalendarPolicy.ID, merged[4].ID)
	assert.Equal(t, teamConditionalPolicy.ID, merged[5].ID)
	assert.Equal(t, teamWebhookPolicy.ID, merged[6].ID)
	assert.Equal(t, teamPatchPolicy.ID, merged[7].ID)

	mergedCount, err := ds.CountMergedTeamPolicies(ctx, 0, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, 8, mergedCount)

	// Test software
	merged, err = ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "software", "")
	require.NoError(t, err)
	require.Len(t, merged, 2)
	assert.Equal(t, teamInstallerPolicy.ID, merged[0].ID)
	assert.Equal(t, teamAppStorePolicy.ID, merged[1].ID)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, 0, "", "software", "")
	require.NoError(t, err)
	assert.Equal(t, 2, mergedCount)

	// Test patch
	merged, err = ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "patch", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, teamPatchPolicy.ID, merged[0].ID)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, 0, "", "patch", "")
	require.NoError(t, err)
	assert.Equal(t, 1, mergedCount)

	// Test scripts
	merged, err = ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "scripts", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, teamScriptPolicy.ID, merged[0].ID)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, 0, "", "scripts", "")
	require.NoError(t, err)
	assert.Equal(t, 1, mergedCount)

	// Test calendar
	merged, err = ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "calendar", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, teamCalendarPolicy.ID, merged[0].ID)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, 0, "", "calendar", "")
	require.NoError(t, err)
	assert.Equal(t, 1, mergedCount)

	// Test conditional_access
	merged, err = ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "conditional_access", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, teamConditionalPolicy.ID, merged[0].ID)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, 0, "", "conditional_access", "")
	require.NoError(t, err)
	assert.Equal(t, 1, mergedCount)

	// Test other
	merged, err = ds.ListMergedTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, "other", "")
	require.NoError(t, err)
	require.Len(t, merged, 1)
	assert.Equal(t, teamWebhookPolicy.ID, merged[0].ID)

	mergedCount, err = ds.CountMergedTeamPolicies(ctx, 0, "", "other", "")
	require.NoError(t, err)
	assert.Equal(t, 1, mergedCount)

	// Test not merged
	policies, _, err := ds.ListTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, fleet.ListOptions{}, "software", "")
	require.NoError(t, err)
	require.Len(t, policies, 2)
	assert.Equal(t, teamInstallerPolicy.ID, policies[0].ID)
	assert.Equal(t, teamAppStorePolicy.ID, policies[1].ID)

	mergedCount, err = ds.CountPolicies(ctx, new(uint(0)), "", "software", "")
	require.NoError(t, err)
	assert.Equal(t, 2, mergedCount)

	// Test not merged patch
	policies, _, err = ds.ListTeamPolicies(ctx, 0, fleet.ListOptions{
		OrderKey:       "name",
		OrderDirection: fleet.OrderAscending,
	}, fleet.ListOptions{}, "patch", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, teamPatchPolicy.ID, policies[0].ID)

	mergedCount, err = ds.CountPolicies(ctx, new(uint(0)), "", "patch", "")
	require.NoError(t, err)
	assert.Equal(t, 1, mergedCount)
}

// testApplyPolicySpecNoSpuriousStatsReset verifies that re-applying a team
// policy via ApplyPolicySpecs does not spuriously reset policy_stats when the
// only change is author_id (e.g. a different user runs GitOps) and the spec
// has SoftwareTitleID set to ptr.Uint(0) (as the GitOps client does for all
// team policies to "unset" the installer field).
func testApplyPolicySpecNoSpuriousStatsReset(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	user1 := test.NewUser(t, ds, "StatsUser1", "statsuser1@example.com", true)
	user2 := test.NewUser(t, ds, "StatsUser2", "statsuser2@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	// Create a team policy (no software installer) as user1.
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user1.ID, []*fleet.PolicySpec{
		{
			Name:     "stats-test-policy",
			Query:    "SELECT 1;",
			Team:     team.Name,
			Platform: "darwin",
			Type:     fleet.PolicyTypeDynamic,
		},
	}))

	// Create a host on the team and record a failing result.
	hostID := fmt.Sprintf("%s-host", strings.ReplaceAll(t.Name(), "/", "_"))
	h, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID:   &hostID,
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &hostID,
		UUID:            hostID,
		Hostname:        hostID,
		Platform:        "darwin",
		TeamID:          &team.ID,
	})
	require.NoError(t, err)

	// Get the policy to find its ID.
	policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	pol := policies[0]

	// Record a failing result for the host.
	_, err = ds.RecordPolicyQueryExecutions(ctx, h, map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)

	// Update aggregate counts.
	err = ds.UpdateHostPolicyCounts(ctx)
	require.NoError(t, err)

	// Verify the policy has a failing host count of 1.
	policies, _, err = ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.Equal(t, uint(1), policies[0].FailingHostCount)

	// Now re-apply the same policy as a DIFFERENT user (simulating GitOps run
	// by a different API token), with SoftwareTitleID=ptr.Uint(0) as the GitOps
	// client sets for all team policies. This changes author_id in the DB, which
	// causes insertOnDuplicateDidInsertOrUpdate to return true. Before the fix,
	// the comparison logic would see SoftwareTitleID!=nil and incorrectly
	// conclude the software installer changed, resetting stats.
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user2.ID, []*fleet.PolicySpec{
		{
			Name:            "stats-test-policy",
			Query:           "SELECT 1;",
			Team:            team.Name,
			Platform:        "darwin",
			SoftwareTitleID: new(uint), // ptr to 0, as GitOps does
			Type:            fleet.PolicyTypeDynamic,
		},
	}))

	// Verify that policy stats were NOT reset.
	policies, _, err = ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, uint(1), policies[0].FailingHostCount, "policy stats should not have been reset")
}

func testStalePolicyIDsForHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	passingPolicy := newTestPolicy(t, ds, user, "stale-passing-policy", "darwin", nil)
	failingPolicy := newTestPolicy(t, ds, user, "stale-failing-policy", "darwin", nil)
	otherPolicy := newTestPolicy(t, ds, user, "stale-other-policy", "darwin", nil)
	host := newTestHostWithPlatform(t, ds, "stale-host", "darwin", nil)
	otherHost := newTestHostWithPlatform(t, ds, "stale-other-host", "darwin", nil)
	hostWithoutRows := newTestHostWithPlatform(t, ds, "stale-host-without-rows", "darwin", nil)
	allResults := map[uint]*bool{passingPolicy.ID: new(true), failingPolicy.ID: new(false), otherPolicy.ID: new(true)}
	for _, h := range []*fleet.Host{host, otherHost} {
		_, err := ds.RecordPolicyQueryExecutions(ctx, h, allResults, time.Now(), false, nil)
		require.NoError(t, err)
	}

	cases := []struct {
		name     string
		hostID   uint
		reported map[uint]*bool
		want     []uint
	}{
		{"all policies reported", host.ID, allResults, nil},
		{"some policies reported", host.ID, map[uint]*bool{failingPolicy.ID: new(true)}, []uint{passingPolicy.ID, otherPolicy.ID}},
		{"no policies reported", host.ID, nil, []uint{passingPolicy.ID, failingPolicy.ID, otherPolicy.ID}},
		{"host without membership", hostWithoutRows.ID, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ds.StalePolicyIDsForHost(ctx, c.hostID, c.reported)
			require.NoError(t, err)
			assert.ElementsMatch(t, c.want, got)
		})
	}
}

// testApplyPolicySpecsMembershipCleanupOnlyOnChange verifies that ApplyPolicySpecs skips the membership cleanup for
// unchanged policies, and that the cleanup removes the membership of deleted hosts without locking the policy's other
// membership rows, which policy result ingestion writes to.
func testApplyPolicySpecsMembershipCleanupOnlyOnChange(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	spec := &fleet.PolicySpec{Name: "cleanup-policy", Query: "SELECT 1;", Platform: "darwin", Type: fleet.PolicyTypeDynamic}
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
	policies, err := ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	pol := policies[0]
	polsByName := map[string]*fleet.Policy{pol.Name: pol}

	host := newTestHostWithPlatform(t, ds, "cleanup-host", "darwin", nil)
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)
	// Deleting a host deletes its membership, so an orphaned row can only be inserted directly.
	const orphanHostID = 999999
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO policy_membership (policy_id, host_id, passes) VALUES (?, ?, 0)`, pol.ID, orphanHostID)
		return err
	})

	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
	// Orphan was not cleaned up because the policy was unchanged.
	assertPolicyMembership(t, ds, polsByName, map[string][]uint{pol.Name: {host.ID, orphanHostID}})

	// Hold a lock on the host's membership row, as policy result ingestion would. A cleanup that touched the row would
	// wait on it until the timeout.
	tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }() // before TestPolicies truncates the tables, which would wait on this lock
	_, err = tx.ExecContext(ctx, `SELECT 1 FROM policy_membership WHERE policy_id = ? AND host_id = ? FOR UPDATE`, pol.ID, host.ID)
	require.NoError(t, err)

	spec.Platform = "darwin,linux"
	applyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, ds.ApplyPolicySpecs(applyCtx, user.ID, []*fleet.PolicySpec{spec}))
	require.NoError(t, ds.CleanupPendingPolicyMembership(applyCtx))
	// Orphan was cleaned up because the policy was changed.
	assertPolicyMembership(t, ds, polsByName, map[string][]uint{pol.Name: {host.ID}})
}

func testApplyPolicySpecsUnchangedDoesNotLockPolicies(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	script, err := ds.NewScript(ctx, &fleet.Script{Name: "remediate.sh", ScriptContents: "echo", TeamID: &tm.ID})
	require.NoError(t, err)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: t.Name(), Query: "SELECT 1;"})
	require.NoError(t, err)
	specs := []*fleet.PolicySpec{
		{Name: "with script", Team: tm.Name, Query: "SELECT 1;", ScriptID: &script.ID},
		{Name: "with label", Team: tm.Name, Query: "SELECT 1;", LabelsIncludeAny: []string{label.Name}},
	}
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, specs))
	policies, _, err := ds.ListTeamPolicies(ctx, tm.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 2)

	// Hold the lock a host's policy_membership write or queued script or install takes on its policy.
	hostTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = hostTx.Rollback() }()
	for _, p := range policies {
		_, err = hostTx.ExecContext(ctx, `SELECT id FROM policies WHERE id = ? FOR SHARE`, p.ID)
		require.NoError(t, err)
	}

	applyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, ds.ApplyPolicySpecs(applyCtx, user.ID, specs))
	require.NoError(t, hostTx.Rollback())

	// A changed spec is still applied.
	specs[0].Query = "SELECT 2;"
	specs[1].LabelsIncludeAny = nil
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, specs))
	for _, p := range policies {
		got, err := ds.Policy(ctx, p.ID)
		require.NoError(t, err)
		switch got.Name {
		case "with script":
			require.Equal(t, "SELECT 2;", got.Query)
		case "with label":
			require.Empty(t, got.LabelsIncludeAny)
		}
	}
}

func testApplyPolicySpecsAppliesChangedFields(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	other := test.NewUser(t, ds, "Bob", "bob@example.com", true)
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	scriptA, err := ds.NewScript(ctx, &fleet.Script{Name: "a.sh", ScriptContents: "echo a", TeamID: &tm.ID})
	require.NoError(t, err)
	scriptB, err := ds.NewScript(ctx, &fleet.Script{Name: "b.sh", ScriptContents: "echo b", TeamID: &tm.ID})
	require.NoError(t, err)
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: t.Name(), Query: "SELECT 1;"})
	require.NoError(t, err)

	cases := []struct {
		name   string
		author uint
		change func(*fleet.PolicySpec)
		check  func(*testing.T, *fleet.Policy)
	}{
		{"query", user.ID, func(s *fleet.PolicySpec) { s.Query = "SELECT 2;" }, func(t *testing.T, p *fleet.Policy) { require.Equal(t, "SELECT 2;", p.Query) }},
		{"description", user.ID, func(s *fleet.PolicySpec) { s.Description = "new" }, func(t *testing.T, p *fleet.Policy) { require.Equal(t, "new", p.Description) }},
		{"resolution", user.ID, func(s *fleet.PolicySpec) { s.Resolution = "new" }, func(t *testing.T, p *fleet.Policy) { require.Equal(t, "new", *p.Resolution) }},
		{"platform", user.ID, func(s *fleet.PolicySpec) { s.Platform = "darwin,linux" }, func(t *testing.T, p *fleet.Policy) { require.Equal(t, "darwin,linux", p.Platform) }},
		{"critical", user.ID, func(s *fleet.PolicySpec) { s.Critical = true }, func(t *testing.T, p *fleet.Policy) { require.True(t, p.Critical) }},
		{"calendar events", user.ID, func(s *fleet.PolicySpec) { s.CalendarEventsEnabled = true }, func(t *testing.T, p *fleet.Policy) { require.True(t, p.CalendarEventsEnabled) }},
		{"conditional access", user.ID, func(s *fleet.PolicySpec) { s.ConditionalAccessEnabled = true }, func(t *testing.T, p *fleet.Policy) { require.True(t, p.ConditionalAccessEnabled) }},
		{"continuous automations", user.ID, func(s *fleet.PolicySpec) { s.ContinuousAutomationsEnabled = true }, func(t *testing.T, p *fleet.Policy) { require.True(t, p.ContinuousAutomationsEnabled) }},
		{"hidden", user.ID, func(s *fleet.PolicySpec) { s.Hidden = true }, func(t *testing.T, p *fleet.Policy) { require.True(t, p.Hidden) }},
		{"script", user.ID, func(s *fleet.PolicySpec) { s.ScriptID = &scriptB.ID }, func(t *testing.T, p *fleet.Policy) { require.Equal(t, scriptB.ID, *p.ScriptID) }},
		{"labels", user.ID, func(s *fleet.PolicySpec) { s.LabelsIncludeAny = []string{label.Name} }, func(t *testing.T, p *fleet.Policy) { require.Len(t, p.LabelsIncludeAny, 1) }},
		{"author", other.ID, func(s *fleet.PolicySpec) {}, func(t *testing.T, p *fleet.Policy) { require.Equal(t, other.ID, *p.AuthorID) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := func() *fleet.PolicySpec {
				return &fleet.PolicySpec{Name: c.name, Team: tm.Name, Query: "SELECT 1;", Platform: "darwin", ScriptID: &scriptA.ID}
			}
			require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec()}))
			changed := spec()
			c.change(changed)
			require.NoError(t, ds.ApplyPolicySpecs(ctx, c.author, []*fleet.PolicySpec{changed}))

			policies, _, err := ds.ListTeamPolicies(ctx, tm.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
			require.NoError(t, err)
			for _, p := range policies {
				if p.Name == c.name {
					got, err := ds.Policy(ctx, p.ID)
					require.NoError(t, err)
					c.check(t, got)
					return
				}
			}
			t.Fatalf("policy %q not found", c.name)
		})
	}
}

func testApplyPolicySpecsDoesNotLockScripts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	script, err := ds.NewScript(ctx, &fleet.Script{Name: "remediate.sh", ScriptContents: "echo", TeamID: &tm.ID})
	require.NoError(t, err)
	spec := &fleet.PolicySpec{Name: t.Name(), Team: tm.Name, Query: "SELECT 1;", ScriptID: &script.ID}
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))

	// Activating a queued run of the script locks the policy row, then the script row. Hold the script lock.
	hostTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = hostTx.Rollback() }()
	_, err = hostTx.ExecContext(ctx, `SELECT id FROM scripts WHERE id = ? FOR SHARE`, script.ID)
	require.NoError(t, err)

	spec.Query = "SELECT 2;"
	applyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, ds.ApplyPolicySpecs(applyCtx, user.ID, []*fleet.PolicySpec{spec}))
	require.NoError(t, hostTx.Rollback())
}

func testGetPoliciesForConditionalAccess(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	// Two "No team" (team_id = 0) policies enrolled in conditional access, one
	// per supported platform.
	darwinPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:                     "ca-darwin",
		Query:                    "SELECT 1;",
		Platform:                 "darwin",
		ConditionalAccessEnabled: true,
	})
	require.NoError(t, err)
	windowsPolicy, err := ds.NewTeamPolicy(ctx, 0, nil, fleet.PolicyPayload{
		Name:                     "ca-windows",
		Query:                    "SELECT 1;",
		Platform:                 "windows",
		ConditionalAccessEnabled: true,
	})
	require.NoError(t, err)

	ids, err := ds.GetPoliciesForConditionalAccess(ctx, 0, "darwin")
	require.NoError(t, err)
	require.Equal(t, []uint{darwinPolicy.ID}, ids)

	filterEscape := `nomatch%' OR platforms LIKE '%`
	ids, err = ds.GetPoliciesForConditionalAccess(ctx, 0, filterEscape)
	require.NoError(t, err)
	require.Empty(t, ids)
	require.NotContains(t, ids, darwinPolicy.ID)
	require.NotContains(t, ids, windowsPolicy.ID)

	ids, err = ds.GetPoliciesForConditionalAccess(ctx, 0, `' OR 1=1 -- `)
	require.NoError(t, err)
	require.Empty(t, ids)
}

func testRecordPolicyQueryExecutionsDeletedPolicy(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "host1", "10.0.0.1", "host1Key", "host1UUID", time.Now())
	user := test.NewUser(t, ds, "User", "test@example.com", true)

	validPolicy, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "valid-policy",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	deletedPolicy, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "deleted-policy",
		Query: "SELECT 2;",
	})
	require.NoError(t, err)

	// Simulate policy deleted after query was distributed but before results arrived.
	_, err = ds.DeleteGlobalPolicies(ctx, []uint{deletedPolicy.ID})
	require.NoError(t, err)
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// A mixed batch (valid + deleted policy) must not return an error.
	require.NoError(t, errOnly(ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
		validPolicy.ID:   new(true),
		deletedPolicy.ID: new(true),
	}, time.Now(), false, nil)))

	// The valid policy's membership row must have been written.
	var count int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ? AND host_id = ?`,
		validPolicy.ID, host.ID,
	)
	require.NoError(t, err)
	require.Equal(t, 1, count, "valid policy membership row must exist")

	// The deleted policy's row must not exist (INSERT IGNORE skipped it).
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ? AND host_id = ?`,
		deletedPolicy.ID, host.ID,
	)
	require.NoError(t, err)
	require.Equal(t, 0, count, "deleted policy membership row must not exist")
}

func testRecordPolicyQueryExecutionsStalePolicyIDs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "host1", "10.0.0.1", "host1Key", "host1UUID", time.Now())
	otherHost := test.NewHost(t, ds, "host2", "10.0.0.2", "host2Key", "host2UUID", time.Now())
	user := test.NewUser(t, ds, "User", "test@example.com", true)

	newPolicy := func(name string) *fleet.Policy {
		p, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
			Name:  name,
			Query: "SELECT 1;",
		})
		require.NoError(t, err)
		return p
	}
	p1 := newPolicy("p1")
	p2 := newPolicy("p2")
	p3 := newPolicy("p3")

	membershipPolicyIDs := func(hostID uint) []uint {
		var ids []uint
		err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids,
			`SELECT policy_id FROM policy_membership WHERE host_id = ? ORDER BY policy_id`, hostID)
		require.NoError(t, err)
		return ids
	}
	failingCount := func(hostID uint) int {
		var count int
		err := sqlx.GetContext(ctx, ds.reader(ctx), &count,
			`SELECT COALESCE((SELECT failing_policies_count FROM host_issues WHERE host_id = ?), 0)`, hostID)
		require.NoError(t, err)
		return count
	}

	// First run: no stored rows yet, so no stale policies.
	stale, err := ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
		p1.ID: new(true),
		p2.ID: new(false),
		p3.ID: new(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)
	require.Empty(t, stale)
	stale, err = ds.RecordPolicyQueryExecutions(ctx, otherHost, map[uint]*bool{
		p3.ID: new(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)
	require.Empty(t, stale)
	require.Equal(t, 2, failingCount(host.ID))

	// p3 absent from the incoming results: reported as stale, but NOT deleted.
	stale, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
		p1.ID: new(true),
		p2.ID: new(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{p3.ID}, stale)
	require.Equal(t, []uint{p1.ID, p2.ID, p3.ID}, membershipPolicyIDs(host.ID))

	// Policies that failed to execute (nil result) are present in the incoming
	// results, so they are not stale.
	stale, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
		p1.ID: new(true),
		p2.ID: new(false),
		p3.ID: nil,
	}, time.Now(), false, nil)
	require.NoError(t, err)
	require.Empty(t, stale)

	// Deleting the stale rows (the caller's decision) drops the failing count.
	stale, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
		p1.ID: new(true),
		p2.ID: new(false),
	}, time.Now(), false, nil)
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{p3.ID}, stale)
	require.NoError(t, ds.ClearHostPolicyMembershipForPolicies(ctx, host.ID, stale))
	require.NoError(t, ds.UpdateHostIssuesFailingPoliciesForSingleHost(ctx, host.ID))
	require.Equal(t, []uint{p1.ID, p2.ID}, membershipPolicyIDs(host.ID))
	require.Equal(t, 1, failingCount(host.ID))

	// The other host's membership is untouched.
	require.Equal(t, []uint{p3.ID}, membershipPolicyIDs(otherHost.ID))
	require.Equal(t, 1, failingCount(otherHost.ID))

	// nil results (the "no policies in scope" wildcard case): all stored rows
	// are reported stale and remain until the caller deletes them.
	stale, err = ds.RecordPolicyQueryExecutions(ctx, host, nil, time.Now(), false, []uint{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint{p1.ID, p2.ID}, stale)
	require.NoError(t, ds.ClearHostPolicyMembershipForPolicies(ctx, host.ID, stale))
	require.NoError(t, ds.UpdateHostIssuesFailingPoliciesForSingleHost(ctx, host.ID))
	require.Empty(t, membershipPolicyIDs(host.ID))
	require.Equal(t, 0, failingCount(host.ID))
}

func testResetPolicy(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create two hosts.
	host1 := test.NewHost(t, ds, "host1", "1.1.1.1", "uuid-host1", "node-key-host1", time.Now())
	host2 := test.NewHost(t, ds, "host2", "1.1.1.2", "uuid-host2", "node-key-host2", time.Now())

	// Create a team.
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "-team"})
	require.NoError(t, err)

	// Create a global policy (the one we will reset).
	policy, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{
		Name:  t.Name(),
		Query: "SELECT 1;",
	})
	require.NoError(t, err)

	// Create a second policy (team policy) to prove reset is scoped.
	otherPolicy, err := ds.NewTeamPolicy(ctx, team.ID, nil, fleet.PolicyPayload{
		Name:  t.Name() + "-other",
		Query: "SELECT 2;",
	})
	require.NoError(t, err)

	// Seed policy_membership for both policies.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO policy_membership (policy_id, host_id, passes) VALUES (?,?,1),(?,?,0)`,
			policy.ID, host1.ID,
			policy.ID, host2.ID,
		)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO policy_membership (policy_id, host_id, passes) VALUES (?,?,1)`,
			otherPolicy.ID, host1.ID,
		)
		return err
	})

	// Seed policy_stats for both policies.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO policy_stats (policy_id, inherited_team_id, passing_host_count, failing_host_count) VALUES (?,0,1,1)`,
			policy.ID,
		)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO policy_stats (policy_id, inherited_team_id, passing_host_count, failing_host_count) VALUES (?,0,5,3)`,
			otherPolicy.ID,
		)
		return err
	})

	// Create a script_content row so host_script_results FK constraints are satisfied.
	// md5_checksum is BINARY(16) — pass raw bytes, not a hex string.
	checksum := md5.Sum([]byte(t.Name())) //nolint:gosec // md5 only for test fixture
	var scriptContentID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (?, ?)`,
			checksum[:], "echo test",
		)
		if err != nil {
			return err
		}
		scriptContentID, err = res.LastInsertId()
		return err
	})

	// Seed automation result rows using real FK-valid IDs.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_script_results (host_id, execution_id, script_content_id, output, exit_code, policy_id, attempt_number) VALUES (?,'reset-script-1',?,'out',0,?,2)`,
			host1.ID, scriptContentID, policy.ID,
		)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_script_results (host_id, execution_id, script_content_id, output, exit_code, policy_id, attempt_number) VALUES (?,'other-script-1',?,'out',0,?,3)`,
			host1.ID, scriptContentID, otherPolicy.ID,
		)
		return err
	})

	// --- action ---
	require.NoError(t, ds.ResetPolicy(ctx, policy.ID))
	require.NoError(t, ds.CleanupPendingPolicyMembership(ctx))

	// policy_membership for policy must be empty.
	var memberCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &memberCount,
			`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, policy.ID)
	})
	require.Equal(t, 0, memberCount, "policy_membership must be wiped")

	// policy_stats for policy must be empty.
	var statsCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &statsCount,
			`SELECT COUNT(*) FROM policy_stats WHERE policy_id = ?`, policy.ID)
	})
	require.Equal(t, 0, statsCount, "policy_stats must be wiped")

	// attempt_number for the reset policy's script result must be 0.
	var attemptNum int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &attemptNum,
			`SELECT attempt_number FROM host_script_results WHERE execution_id = 'reset-script-1'`)
	})
	require.Equal(t, 0, attemptNum, "automation attempt_number must be reset to 0")

	// The other policy's rows must be untouched.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &memberCount,
			`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ?`, otherPolicy.ID)
	})
	require.Equal(t, 1, memberCount, "other policy membership must be untouched")

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &statsCount,
			`SELECT COUNT(*) FROM policy_stats WHERE policy_id = ?`, otherPolicy.ID)
	})
	require.Equal(t, 1, statsCount, "other policy stats must be untouched")

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &attemptNum,
			`SELECT attempt_number FROM host_script_results WHERE execution_id = 'other-script-1'`)
	})
	require.Equal(t, 3, attemptNum, "other policy attempt_number must be untouched")
}

func testResetPolicyForHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host1 := test.NewHost(t, ds, "host1", "1.1.1.1", "uuid-host1", "node-key-host1", time.Now())
	host2 := test.NewHost(t, ds, "host2", "1.1.1.2", "uuid-host2", "node-key-host2", time.Now())
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "-team"})
	require.NoError(t, err)
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host1.ID})))

	policy, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: t.Name(), Query: "SELECT 1;"})
	require.NoError(t, err)
	otherPolicy, err := ds.NewGlobalPolicy(ctx, nil, fleet.PolicyPayload{Name: t.Name() + "-other", Query: "SELECT 2;"})
	require.NoError(t, err)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO policy_membership (policy_id, host_id, passes) VALUES (?,?,0),(?,?,0),(?,?,1)`,
			policy.ID, host1.ID,
			policy.ID, host2.ID,
			otherPolicy.ID, host1.ID,
		)
		return err
	})

	checksum := md5.Sum([]byte(t.Name())) //nolint:gosec // md5 only for test fixture
	var scriptContentID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO script_contents (md5_checksum, contents) VALUES (?, ?)`, checksum[:], "echo test")
		if err != nil {
			return err
		}
		scriptContentID, err = res.LastInsertId()
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_script_results (host_id, execution_id, script_content_id, output, exit_code, policy_id, attempt_number)
			VALUES (?,'host-reset-1',?,'out',0,?,2),(?,'host-reset-2',?,'out',0,?,2),(?,'host-reset-other',?,'out',0,?,3)`,
			host1.ID, scriptContentID, policy.ID,
			host2.ID, scriptContentID, policy.ID,
			host1.ID, scriptContentID, otherPolicy.ID,
		)
		return err
	})

	// Seed stale counts: both hosts failing overall, host1 failing under its team, host2 under "No team".
	require.NoError(t, ds.UpdateHostPolicyCounts(ctx))
	stats := func(policyID uint, inheritedTeamID *uint) (passing, failing uint) {
		var row struct {
			Passing uint `db:"passing_host_count"`
			Failing uint `db:"failing_host_count"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if inheritedTeamID == nil {
				return sqlx.GetContext(ctx, q, &row,
					`SELECT passing_host_count, failing_host_count FROM policy_stats WHERE policy_id = ? AND inherited_team_id IS NULL`, policyID)
			}
			return sqlx.GetContext(ctx, q, &row,
				`SELECT passing_host_count, failing_host_count FROM policy_stats WHERE policy_id = ? AND inherited_team_id = ?`, policyID, *inheritedTeamID)
		})
		return row.Passing, row.Failing
	}
	_, failing := stats(policy.ID, nil)
	require.Equal(t, uint(2), failing)
	_, failing = stats(policy.ID, &team.ID)
	require.Equal(t, uint(1), failing)

	require.NoError(t, ds.ResetPolicyForHost(ctx, host1.ID, policy.ID))

	// Counts are refreshed immediately, without waiting for the cron.
	passing, failing := stats(policy.ID, nil)
	require.Equal(t, uint(0), passing)
	require.Equal(t, uint(1), failing, "overall failing count must drop by one")
	_, failing = stats(policy.ID, &team.ID)
	require.Equal(t, uint(0), failing, "host1's team inherited count must drop to zero")
	_, failing = stats(policy.ID, new(uint(0)))
	require.Equal(t, uint(1), failing, "No team inherited count (host2) must be untouched")
	passing, _ = stats(otherPolicy.ID, nil)
	require.Equal(t, uint(1), passing, "other policy counts must be untouched")

	countMembership := func(policyID, hostID uint) int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n,
				`SELECT COUNT(*) FROM policy_membership WHERE policy_id = ? AND host_id = ?`, policyID, hostID)
		})
		return n
	}
	attempts := func(executionID string) int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n,
				`SELECT attempt_number FROM host_script_results WHERE execution_id = ?`, executionID)
		})
		return n
	}

	require.Equal(t, 0, countMembership(policy.ID, host1.ID), "target host membership must be cleared")
	require.Equal(t, 0, attempts("host-reset-1"), "target host attempts must be reset")
	require.Equal(t, 1, countMembership(policy.ID, host2.ID), "other host membership must be untouched")
	require.Equal(t, 2, attempts("host-reset-2"), "other host attempts must be untouched")
	require.Equal(t, 1, countMembership(otherPolicy.ID, host1.ID), "other policy membership must be untouched")
	require.Equal(t, 3, attempts("host-reset-other"), "other policy attempts must be untouched")
}

// testApplyPolicySpecFirstAddedInstaller verifies that GitOps policy application resolves a title with
// multiple active packages to the first-added package (smallest installer_id) deterministically.
func testApplyPolicySpecFirstAddedInstaller(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	user := test.NewUser(t, ds, "Spec First Added", "spec-first-added@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "spec-first-added-team"})
	require.NoError(t, err)

	var titleID uint
	newPkg := func(storage, filename string) uint {
		tfr, err := fleet.NewTempFileReader(strings.NewReader("hello-"+storage), t.TempDir)
		require.NoError(t, err)
		id, tID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript:    "install",
			InstallerFile:    tfr,
			StorageID:        storage,
			Filename:         filename,
			Title:            "SpecMultiPkg",
			Version:          "1.0",
			Source:           "apps",
			BundleIdentifier: "com.example.specmultipkg",
			UserID:           user.ID,
			TeamID:           &team.ID,
			Platform:         "darwin",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		titleID = tID
		return id
	}
	installerA := newPkg("spec-a", "pkgA.pkg")
	installerB := newPkg("spec-b", "pkgB.pkg")
	require.Less(t, installerA, installerB)

	err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{
			Name:            "spec multi-package policy",
			Query:           "SELECT 1;",
			Team:            team.Name,
			SoftwareTitleID: &titleID,
		},
	})
	require.NoError(t, err)

	policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, policies, 1)
	require.NotNil(t, policies[0].SoftwareInstallerID)
	require.Equal(t, installerA, *policies[0].SoftwareInstallerID, "GitOps must resolve to the first-added package")
}

// testApplyPolicySpecPinnedInstaller verifies that when a spec sets SoftwarePackageID,
// the datastore pins the policy to that specific installer instead of falling back
// to the title's first-added package. Covers the case where multiple single-package
// YAMLs share a bundle identifier and collapse into one title with several
// installers, and GitOps needs to preserve which installer the policy YAML referenced.
func testApplyPolicySpecPinnedInstaller(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Spec Pinned", "spec-pinned@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "spec-pinned-team"})
	require.NoError(t, err)

	var titleID uint
	newPkg := func(storage, filename string) uint {
		tfr, err := fleet.NewTempFileReader(strings.NewReader("hello-"+storage), t.TempDir)
		require.NoError(t, err)
		id, tID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript:    "install",
			InstallerFile:    tfr,
			StorageID:        storage,
			Filename:         filename,
			Title:            "SpecPinnedPkg",
			Version:          "1.0",
			Source:           "apps",
			BundleIdentifier: "com.example.specpinnedpkg",
			UserID:           user.ID,
			TeamID:           &team.ID,
			Platform:         "darwin",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		titleID = tID
		return id
	}
	installerA := newPkg("pinned-a", "pkgA.pkg")
	installerB := newPkg("pinned-b", "pkgB.pkg")
	require.Less(t, installerA, installerB)

	t.Run("SoftwarePackageID pins the non-first-added installer", func(t *testing.T) {
		err := ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
			{
				Name:              "policy pinned to B",
				Query:             "SELECT 1;",
				Team:              team.Name,
				SoftwareTitleID:   &titleID,
				SoftwarePackageID: &installerB,
			},
		})
		require.NoError(t, err)

		policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
		require.NoError(t, err)
		var pinned *fleet.Policy
		for _, p := range policies {
			if p.Name == "policy pinned to B" {
				pinned = p
				break
			}
		}
		require.NotNil(t, pinned)
		require.NotNil(t, pinned.SoftwareInstallerID)
		require.Equal(t, installerB, *pinned.SoftwareInstallerID, "SoftwarePackageID must pin the specific installer, not the first-added default")
	})

	t.Run("two policies on the same title with different pins land on different installers", func(t *testing.T) {
		// Regression guard for the collision path: when two policies share
		// (team, title) but pin different installers, the applier can't stash
		// the per-policy id in a team+title-keyed map — the second pin would
		// overwrite the first and both rows would end up on the last one.
		// Validate + use inline instead.
		err := ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
			{
				Name:              "collision A pins first installer",
				Query:             "SELECT 1;",
				Team:              team.Name,
				SoftwareTitleID:   &titleID,
				SoftwarePackageID: &installerA,
			},
			{
				Name:              "collision B pins second installer",
				Query:             "SELECT 1;",
				Team:              team.Name,
				SoftwareTitleID:   &titleID,
				SoftwarePackageID: &installerB,
			},
		})
		require.NoError(t, err)

		policies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
		require.NoError(t, err)
		byName := map[string]*fleet.Policy{}
		for _, p := range policies {
			byName[p.Name] = p
		}
		polA := byName["collision A pins first installer"]
		polB := byName["collision B pins second installer"]
		require.NotNil(t, polA)
		require.NotNil(t, polB)
		require.NotNil(t, polA.SoftwareInstallerID)
		require.NotNil(t, polB.SoftwareInstallerID)
		require.Equal(t, installerA, *polA.SoftwareInstallerID, "first policy must keep its own pin")
		require.Equal(t, installerB, *polB.SoftwareInstallerID, "second policy must keep its own pin, not overwrite the first")
	})

	t.Run("SoftwarePackageID that doesn't belong to the title is rejected", func(t *testing.T) {
		// Create a second title with its own installer, then try to pin a policy
		// on the first title to the second title's installer.
		tfr, err := fleet.NewTempFileReader(strings.NewReader("other"), t.TempDir)
		require.NoError(t, err)
		otherInstaller, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript:    "install",
			InstallerFile:    tfr,
			StorageID:        "pinned-other",
			Filename:         "other.pkg",
			Title:            "SpecPinnedOther",
			Version:          "1.0",
			Source:           "apps",
			BundleIdentifier: "com.example.specpinnedother",
			UserID:           user.ID,
			TeamID:           &team.ID,
			Platform:         "darwin",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)

		err = ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
			{
				Name:              "policy pinned to wrong title's installer",
				Query:             "SELECT 1;",
				Team:              team.Name,
				SoftwareTitleID:   &titleID,
				SoftwarePackageID: &otherInstaller,
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "does not belong to software_title_id")
	})
}

func testPoliciesHidden(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team hidden"})
	require.NoError(t, err)

	p, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{Name: "hidden", Query: "SELECT 1;", Hidden: true})
	require.NoError(t, err)
	require.True(t, p.Hidden)
	got, err := ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.True(t, got.Hidden)

	got.Hidden = false
	require.NoError(t, ds.SavePolicy(ctx, got, false, false))
	got, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.False(t, got.Hidden)

	spec := &fleet.PolicySpec{Name: "hidden", Team: team.Name, Query: "SELECT 1;", Hidden: true}
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
	got, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.True(t, got.Hidden)

	spec.Hidden = false
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
	got, err = ds.Policy(ctx, p.ID)
	require.NoError(t, err)
	require.False(t, got.Hidden)

	teamPolicies, _, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Len(t, teamPolicies, 1)
	require.False(t, teamPolicies[0].Hidden)

	// Hidden policies are still listed for a host; only the device endpoints filter them out.
	host := test.NewHost(t, ds, "host-hidden", "1.1.1.1", "hidden-key", "hidden-uuid", time.Now())
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
	spec.Hidden = true
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{spec}))
	hostPolicies, err := ds.ListPoliciesForHost(ctx, host)
	require.NoError(t, err)
	require.Len(t, hostPolicies, 1)
	require.True(t, hostPolicies[0].Hidden)

	// Global ("All fleets") policies can be hidden too, via create and GitOps.
	gp, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{Name: "hidden global", Query: "SELECT 1;", Hidden: true})
	require.NoError(t, err)
	require.True(t, gp.Hidden)
	got, err = ds.Policy(ctx, gp.ID)
	require.NoError(t, err)
	require.True(t, got.Hidden)
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{Name: "hidden global", Query: "SELECT 1;", Hidden: false},
	}))
	got, err = ds.Policy(ctx, gp.ID)
	require.NoError(t, err)
	require.False(t, got.Hidden)
}

func testUpdateHostPolicyCountsDoesNotWaitOnMembershipLocks(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice@example.com", true)
	pol := newTestPolicy(t, ds, user, "counted policy", "", nil)
	hosts := newPolicyTestHosts(t, ds, 2, "counts-lock")
	_, err := ds.RecordPolicyQueryExecutions(ctx, hosts[0], map[uint]*bool{pol.ID: new(true)}, time.Now(), false, nil)
	require.NoError(t, err)
	_, err = ds.RecordPolicyQueryExecutions(ctx, hosts[1], map[uint]*bool{pol.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)

	// Stands in for an in-flight policy result write holding a row lock.
	writerTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	// defer, not t.Cleanup: the subtest's table truncation would otherwise wait on this lock.
	defer writerTx.Rollback() //nolint:errcheck // test cleanup
	_, err = writerTx.ExecContext(ctx,
		`UPDATE policy_membership SET passes = 0 WHERE policy_id = ? AND host_id = ?`, pol.ID, hosts[0].ID)
	require.NoError(t, err)

	cronCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, ds.UpdateHostPolicyCounts(cronCtx))
	require.NoError(t, writerTx.Rollback())

	got, err := ds.Policy(ctx, pol.ID)
	require.NoError(t, err)
	assert.Equal(t, uint(1), got.PassingHostCount)
	assert.Equal(t, uint(1), got.FailingHostCount)
}

// setWebhooksAndTickets turns the webhook or ticket automation on for the policies.
func setWebhooksAndTickets(t *testing.T, ds *Datastore, policyIDs ...uint) {
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		stmt, args, err := sqlx.In(`UPDATE policies SET webhooks_and_tickets_enabled = 1 WHERE id IN (?)`, policyIDs)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(t.Context(), stmt, args...)
		return err
	})
}

func testWebhooksAndTicketsPolicies(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	team2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	newPolicy := func(name string, teamID *uint) uint {
		payload := fleet.PolicyPayload{Name: name, Query: "SELECT 1;"}
		var p *fleet.Policy
		var err error
		if teamID == nil {
			p, err = ds.NewGlobalPolicy(ctx, nil, payload)
		} else {
			p, err = ds.NewTeamPolicy(ctx, *teamID, nil, payload)
		}
		require.NoError(t, err)
		require.False(t, p.WebhooksAndTicketsEnabled)
		return p.ID
	}
	global1, global2 := newPolicy("global1", nil), newPolicy("global2", nil)
	team1b := newPolicy("team1b", &team1.ID)
	team2a := newPolicy("team2a", &team2.ID)
	noTeam := newPolicy("no team", new(uint(0)))
	const deletedID = 999999

	setWebhooksAndTickets(t, ds, global1, team1b, noTeam)
	p, err := ds.Policy(ctx, team1b)
	require.NoError(t, err)
	require.True(t, p.WebhooksAndTicketsEnabled)

	filtered, err := ds.FilterWebhooksAndTicketsPolicies(ctx, []uint{global1, global2, team1b, team2a, noTeam, deletedID})
	require.NoError(t, err)
	require.ElementsMatch(t, []fleet.PolicyIDAndTeam{
		{ID: global1}, {ID: team1b, TeamID: &team1.ID}, {ID: noTeam, TeamID: new(uint(0))},
	}, filtered)
	filtered, err = ds.FilterWebhooksAndTicketsPolicies(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, filtered)
}

func testWebhooksAndTicketsWrites(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice-webhook@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "webhook writes"})
	require.NoError(t, err)
	script, err := ds.NewScript(ctx, &fleet.Script{Name: "webhook-writes.sh", ScriptContents: "echo", TeamID: &team.ID})
	require.NoError(t, err)

	// Create and save keep the flag.
	global, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{Name: "g", Query: "SELECT 1", WebhooksAndTicketsEnabled: true})
	require.NoError(t, err)
	require.True(t, global.WebhooksAndTicketsEnabled)
	teamPolicy, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{Name: "t", Query: "SELECT 1", WebhooksAndTicketsEnabled: true})
	require.NoError(t, err)
	require.True(t, teamPolicy.WebhooksAndTicketsEnabled)
	_, err = ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{Name: "s", Query: "SELECT 1", ScriptID: &script.ID})
	require.NoError(t, err)
	teamPolicy.WebhooksAndTicketsEnabled = false
	require.NoError(t, ds.SavePolicy(ctx, teamPolicy, false, false))
	got, err := ds.Policy(ctx, teamPolicy.ID)
	require.NoError(t, err)
	require.False(t, got.WebhooksAndTicketsEnabled)

	byName, err := ds.WebhooksAndTicketsByPolicyName(ctx, &team.ID, []string{"t", "s", "g", "missing"})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"t": false, "s": false}, byName)
	byName, err = ds.WebhooksAndTicketsByPolicyName(ctx, nil, []string{"g", "t"})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"g": true}, byName)

	// Spec apply writes the flag on new and existing policies, and a change alone is applied.
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{Name: "t", Query: "SELECT 1", Team: team.Name, WebhooksAndTicketsEnabled: true},
		{Name: "spec new", Query: "SELECT 1", Team: team.Name, WebhooksAndTicketsEnabled: true},
	}))
	byName, err = ds.WebhooksAndTicketsByPolicyName(ctx, &team.ID, []string{"t", "spec new"})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"t": true, "spec new": true}, byName)
	require.NoError(t, ds.ApplyPolicySpecs(ctx, user.ID, []*fleet.PolicySpec{
		{Name: "t", Query: "SELECT 1", Team: team.Name},
		{Name: "g", Query: "SELECT 1"},
	}))
	byName, err = ds.WebhooksAndTicketsByPolicyName(ctx, &team.ID, []string{"t", "spec new"})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"t": false, "spec new": true}, byName)
	byName, err = ds.WebhooksAndTicketsByPolicyName(ctx, nil, []string{"g"})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"g": false}, byName)
}

func testWebhooksAndTicketsByPatchPolicySlug(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "Alice", "alice-patch-webhook@example.com", true)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "patch webhook"})
	require.NoError(t, err)
	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "patch webhook other"})
	require.NoError(t, err)

	addPatchPolicy := func(teamID uint, name string, webhook bool) {
		fma, err := ds.UpsertMaintainedApp(ctx, &fleet.MaintainedApp{
			Name: name, Slug: name + "/darwin", Platform: "darwin", UniqueIdentifier: "com.example." + name,
		})
		require.NoError(t, err)
		tfr, err := fleet.NewTempFileReader(strings.NewReader(name), t.TempDir)
		require.NoError(t, err)
		_, titleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID: &teamID, Title: name, Source: "apps", Platform: "darwin", BundleIdentifier: "com.example." + name,
			InstallScript: "echo install", UninstallScript: "echo uninstall",
			InstallerFile: tfr, StorageID: name, Filename: name + ".pkg", Version: "1.0",
			UserID: user.ID, ValidatedLabels: &fleet.LabelIdentsWithScope{}, FleetMaintainedAppID: &fma.ID,
		})
		require.NoError(t, err)
		_, err = ds.NewTeamPolicy(ctx, teamID, &user.ID, fleet.PolicyPayload{
			Type: fleet.PolicyTypePatch, PatchSoftwareTitleID: &titleID, WebhooksAndTicketsEnabled: webhook,
		})
		require.NoError(t, err)
	}
	addPatchPolicy(team.ID, "on", true)
	addPatchPolicy(team.ID, "off", false)
	addPatchPolicy(otherTeam.ID, "elsewhere", true)

	bySlug, err := ds.WebhooksAndTicketsByPatchPolicySlug(ctx, team.ID, []string{"on/darwin", "off/darwin", "elsewhere/darwin", "missing/darwin"})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"on/darwin": true, "off/darwin": false}, bySlug)

	bySlug, err = ds.WebhooksAndTicketsByPatchPolicySlug(ctx, team.ID, nil)
	require.NoError(t, err)
	require.Empty(t, bySlug)
}

func testListAndCountPoliciesInScope(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "scope team"})
	require.NoError(t, err)
	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "scope other team"})
	require.NoError(t, err)
	script, err := ds.NewScript(ctx, &fleet.Script{Name: "scope.sh", ScriptContents: "echo", TeamID: &team.ID})
	require.NoError(t, err)

	newPolicy := func(name string, teamID *uint, payload fleet.PolicyPayload) uint {
		payload.Name, payload.Query = name, "SELECT 1;"
		var p *fleet.Policy
		var err error
		if teamID == nil {
			p, err = ds.NewGlobalPolicy(ctx, nil, payload)
		} else {
			p, err = ds.NewTeamPolicy(ctx, *teamID, nil, payload)
		}
		require.NoError(t, err)
		return p.ID
	}
	newPolicy("global webhook", nil, fleet.PolicyPayload{WebhooksAndTicketsEnabled: true, Platform: "darwin"})
	newPolicy("global plain", nil, fleet.PolicyPayload{Platform: "windows"})
	newPolicy("team script", &team.ID, fleet.PolicyPayload{ScriptID: &script.ID})
	newPolicy("team calendar", &team.ID, fleet.PolicyPayload{CalendarEventsEnabled: true})
	newPolicy("team webhook", &team.ID, fleet.PolicyPayload{WebhooksAndTicketsEnabled: true})
	newPolicy("unassigned conditional", new(uint(0)), fleet.PolicyPayload{ConditionalAccessEnabled: true, Platform: "darwin"})
	newPolicy("other team", &otherTeam.ID, fleet.PolicyPayload{})

	check := func(teamID *uint, merge bool, filter fleet.PolicyListFilter, want ...string) {
		t.Helper()
		policies, err := ds.ListPoliciesInScope(ctx, teamID, merge, fleet.ListOptions{OrderKey: "name"}, filter)
		require.NoError(t, err)
		var got []string
		for _, p := range policies {
			got = append(got, p.Name)
		}
		require.ElementsMatch(t, want, got)
		count, err := ds.CountPoliciesInScope(ctx, teamID, merge, "", filter)
		require.NoError(t, err)
		require.Equal(t, len(want), count)
	}
	none := fleet.PolicyListFilter{}
	check(nil, false, none, "global webhook", "global plain")
	check(nil, true, none, "global webhook", "global plain") // merging needs a fleet
	check(&team.ID, false, none, "team script", "team calendar", "team webhook")
	check(&team.ID, true, none, "team script", "team calendar", "team webhook", "global webhook", "global plain")
	check(new(uint(0)), false, none, "unassigned conditional")
	check(new(uint(0)), true, none, "unassigned conditional", "global webhook", "global plain")

	webhook := fleet.PolicyListFilter{AutomationType: fleet.PolicyAutomationWebhookOrTicket}
	check(nil, false, webhook, "global webhook")
	check(&team.ID, false, webhook, "team webhook")
	check(&team.ID, true, webhook, "team webhook", "global webhook")
	check(&team.ID, false, fleet.PolicyListFilter{AutomationType: fleet.PolicyAutomationScript}, "team script")
	check(&team.ID, false, fleet.PolicyListFilter{AutomationType: fleet.PolicyAutomationCalendar}, "team calendar")
	check(new(uint(0)), false, fleet.PolicyListFilter{AutomationType: fleet.PolicyAutomationConditionalAccess}, "unassigned conditional")
	check(&team.ID, false, fleet.PolicyListFilter{AutomationType: fleet.PolicyAutomationSoftware})
	check(&team.ID, false, fleet.PolicyListFilter{AutomationType: fleet.PolicyAutomationConfigurationProfile})
	check(&team.ID, false, fleet.PolicyListFilter{Type: fleet.PolicyTypeDynamic}, "team script", "team calendar", "team webhook")
	check(&team.ID, false, fleet.PolicyListFilter{Type: fleet.PolicyTypePatch})
	check(nil, false, fleet.PolicyListFilter{Platform: "darwin"}, "global webhook")
	check(&team.ID, true, fleet.PolicyListFilter{Platform: "windows"}, "team script", "team calendar", "team webhook", "global plain")

	count, err := ds.CountPoliciesInScope(ctx, &team.ID, true, "calendar", none)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	afterCursor := func(teamID *uint, merge bool, after string, want ...string) {
		t.Helper()
		policies, err := ds.ListPoliciesInScope(ctx, teamID, merge, fleet.ListOptions{OrderKey: "name", After: after}, none)
		require.NoError(t, err)
		var got []string
		for _, p := range policies {
			got = append(got, p.Name)
		}
		require.Equal(t, want, got)
	}
	afterCursor(nil, false, "global plain", "global webhook")
	afterCursor(&team.ID, false, "team script", "team webhook")
	afterCursor(&team.ID, true, "team calendar", "team script", "team webhook")
	afterCursor(new(uint(0)), true, "global webhook", "unassigned conditional")

	_, inherited, err := ds.ListTeamPolicies(ctx, team.ID, fleet.ListOptions{}, fleet.ListOptions{OrderKey: "name", After: "global plain"}, "", "")
	require.NoError(t, err)
	require.Len(t, inherited, 1)
	require.Equal(t, "global webhook", inherited[0].Name)
}

func testGetHostIssuesLastUpdated(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	// Not found keeps GetHost from adding a host_issues row for a number tried as a host ID before its lookup as a serial.
	_, err := ds.GetHostIssuesLastUpdated(ctx, 123456)
	require.True(t, fleet.IsNotFound(err), err)

	host := test.NewHost(t, ds, "host", "1", "hostkey", "hostuuid", time.Now())
	lastUpdated, err := ds.GetHostIssuesLastUpdated(ctx, host.ID)
	require.NoError(t, err)
	require.Zero(t, lastUpdated)

	require.NoError(t, ds.UpdateHostIssuesFailingPoliciesForSingleHost(ctx, host.ID))
	lastUpdated, err = ds.GetHostIssuesLastUpdated(ctx, host.ID)
	require.NoError(t, err)
	require.NotZero(t, lastUpdated)
}
