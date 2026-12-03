package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/activity"
	"github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/activity/internal/types"
	platform_authz "github.com/fleetdm/fleet/v4/server/platform/authz"
	platform_errors "github.com/fleetdm/fleet/v4/server/platform/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Test fixtures
var (
	johnUser = &activity.User{ID: 100, Name: "John Doe", Email: "john@example.com", Gravatar: "gravatar1", APIOnly: false}
	janeUser = &activity.User{ID: 200, Name: "Jane Smith", Email: "jane@example.com", Gravatar: "gravatar2", APIOnly: true}
)

// Bare-bones mocks for testing service logic in isolation.
// For richer mocks used in integration tests, see tests/mocks_test.go.

type mockAuthorizer struct {
	authErr error
}

func (m *mockAuthorizer) Authorize(ctx context.Context, subject platform_authz.AuthzTyper, action platform_authz.Action) error {
	return m.authErr
}

type mockDatastore struct {
	activities                   []*api.Activity
	hostPastActivities           []*api.Activity
	meta                         *api.PaginationMetadata
	hostPastActivitiesMeta       *api.PaginationMetadata
	err                          error
	hostPastActivitiesErr        error
	lastOpt                      types.ListOptions
	lastHostPastActivitiesOpt    types.ListOptions
	lastHostPastActivitiesHostID uint
}

func (m *mockDatastore) ListActivities(ctx context.Context, opt types.ListOptions) ([]*api.Activity, *api.PaginationMetadata, error) {
	m.lastOpt = opt
	return m.activities, m.meta, m.err
}

func (m *mockDatastore) ListHostPastActivities(ctx context.Context, hostID uint, opt types.ListOptions) ([]*api.Activity, *api.PaginationMetadata, error) {
	m.lastHostPastActivitiesOpt = opt
	m.lastHostPastActivitiesHostID = hostID
	return m.hostPastActivities, m.hostPastActivitiesMeta, m.hostPastActivitiesErr
}

func (m *mockDatastore) MarkActivitiesAsStreamed(ctx context.Context, activityIDs []uint) error {
	return nil
}

func (m *mockDatastore) NewActivity(ctx context.Context, user *api.User, activity api.ActivityDetails, details []byte, createdAt time.Time) error {
	return nil
}

func (m *mockDatastore) NewActivities(ctx context.Context, user *api.User, activities []api.ActivityDetails, details [][]byte, createdAt time.Time) error {
	return nil
}

func (m *mockDatastore) CleanupExpiredActivities(ctx context.Context, maxCount int, expiryWindowDays int) error {
	return nil
}

func (m *mockDatastore) CleanupHostActivities(ctx context.Context, hostIDs []uint) error {
	return nil
}

type mockUserProvider struct {
	users         []*activity.User
	listUsersErr  error
	searchUserIDs []uint
	searchErr     error
	lastIDs       []uint
	lastQuery     string
	globalAdmin   bool
}

func (m *mockUserProvider) ViewerIsGlobalAdmin(ctx context.Context) bool {
	return m.globalAdmin
}

func (m *mockUserProvider) UsersByIDs(ctx context.Context, ids []uint) ([]*activity.User, error) {
	m.lastIDs = ids
	return m.users, m.listUsersErr
}

func (m *mockUserProvider) FindUserIDs(ctx context.Context, query string) ([]uint, error) {
	m.lastQuery = query
	return m.searchUserIDs, m.searchErr
}

type mockHostProvider struct {
	host *activity.Host
	err  error
	// byID, when set, are the hosts GetHostLite finds, and lookupID is the host ID that HostIDByIDOrIdentifier returns.
	byID     map[uint]*activity.Host
	lookupID uint
	lookups  []string
}

type hostNotFoundError struct{}

func (hostNotFoundError) Error() string    { return "host not found" }
func (hostNotFoundError) IsNotFound() bool { return true }

func (m *mockHostProvider) GetHostLite(ctx context.Context, hostID uint) (*activity.Host, error) {
	if m.byID != nil {
		if host, ok := m.byID[hostID]; ok {
			return host, nil
		}
		return nil, hostNotFoundError{}
	}
	return m.host, m.err
}

func (m *mockHostProvider) HostIDByIDOrIdentifier(ctx context.Context, identifier string) (uint, error) {
	m.lookups = append(m.lookups, identifier)
	if m.byID != nil {
		if m.lookupID == 0 {
			return 0, hostNotFoundError{}
		}
		return m.lookupID, nil
	}
	if m.err != nil || m.host == nil {
		return 0, m.err
	}
	return m.host.ID, nil
}

// mockDataProviders combines all provider interfaces for testing.
type mockDataProviders struct {
	*mockUserProvider
	*mockHostProvider
	webhookConfig      *activity.ActivitiesWebhookSettings
	webhookErr         error
	hostWebhooks       []activity.HostActivitiesWebhook
	hostWebhooksErr    error
	hostWebhooksCalled bool
	hostWebhookHostIDs []uint
}

func (m *mockDataProviders) GetActivitiesWebhookConfig(ctx context.Context) (*activity.ActivitiesWebhookSettings, error) {
	return m.webhookConfig, m.webhookErr
}

func (m *mockDataProviders) GetHostActivitiesWebhooks(ctx context.Context, hostIDs []uint) ([]activity.HostActivitiesWebhook, error) {
	m.hostWebhooksCalled = true
	m.hostWebhookHostIDs = hostIDs
	return m.hostWebhooks, m.hostWebhooksErr
}

func (m *mockDataProviders) ActivateNextUpcomingActivity(ctx context.Context, hostID uint, fromCompletedExecID string) error {
	return nil
}

// testSetup holds test dependencies with pre-configured mocks
type testSetup struct {
	svc       *Service
	authz     *mockAuthorizer
	ds        *mockDatastore
	providers *mockDataProviders
}

// setupTest creates a service with default working mocks.
// Use functional options to customize mock behavior.
func setupTest(opts ...func(*testSetup)) *testSetup {
	ts := &testSetup{
		authz: &mockAuthorizer{},
		ds:    &mockDatastore{},
		providers: &mockDataProviders{
			mockUserProvider: &mockUserProvider{},
			mockHostProvider: &mockHostProvider{},
		},
	}
	for _, opt := range opts {
		opt(ts)
	}
	ts.svc = NewService(ts.authz, ts.ds, ts.providers, slog.New(slog.DiscardHandler))
	return ts
}

// Setup options

func withAuthError(err error) func(*testSetup) {
	return func(ts *testSetup) { ts.authz.authErr = err }
}

func withActivities(activities []*api.Activity) func(*testSetup) {
	return func(ts *testSetup) { ts.ds.activities = activities }
}

func withMeta(meta *api.PaginationMetadata) func(*testSetup) {
	return func(ts *testSetup) { ts.ds.meta = meta }
}

func withDatastoreError(err error) func(*testSetup) {
	return func(ts *testSetup) { ts.ds.err = err }
}

func withUsers(users []*activity.User) func(*testSetup) {
	return func(ts *testSetup) { ts.providers.mockUserProvider.users = users }
}

func withUsersByIDsError(err error) func(*testSetup) {
	return func(ts *testSetup) { ts.providers.mockUserProvider.listUsersErr = err }
}

func withSearchUserIDs(ids []uint) func(*testSetup) {
	return func(ts *testSetup) { ts.providers.mockUserProvider.searchUserIDs = ids }
}

func withSearchError(err error) func(*testSetup) {
	return func(ts *testSetup) { ts.providers.mockUserProvider.searchErr = err }
}

func TestListActivitiesBasic(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	details := json.RawMessage(`{"key": "value"}`)

	ts := setupTest(
		withActivities([]*api.Activity{
			{ID: 1, Type: "test_activity", Details: &details},
			{ID: 2, Type: "another_activity"},
		}),
		withMeta(&api.PaginationMetadata{HasNextResults: true}),
	)

	activities, meta, err := ts.svc.ListActivities(ctx, api.ListOptions{
		PerPage: 10,
		Page:    0,
	})
	require.NoError(t, err)
	assert.Len(t, activities, 2)
	assert.NotNil(t, meta)
	assert.True(t, meta.HasNextResults)

	// Verify options were passed correctly
	assert.Equal(t, uint(10), ts.ds.lastOpt.PerPage)
	assert.Equal(t, uint(0), ts.ds.lastOpt.Page)
}

func TestListActivitiesTranslatesStoredDetails(t *testing.T) {
	t.Parallel()
	// The output is compared as exact text, which also keeps numbers from losing precision.
	cases := []struct {
		name, stored, want string
	}{
		{"old keys", `{"team_id": 7, "team_name": "Old", "n": 1}`, `{"fleet_id":7,"fleet_name":"Old","n":1}`},
		{"old and new keys keep the new ones", `{"team_id": 7, "fleet_id": 8, "team_name": null, "fleet_name": "New"}`,
			`{"fleet_id":8,"fleet_name":"New"}`},
		{"new keys", `{"fleet_id": 7, "fleet_name": "New"}`, `{"fleet_id": 7, "fleet_name": "New"}`},
		{"removed key names as values", `{"fleet_name": "team_id", "other": "teams"}`, `{"fleet_name":"team_id","other":"teams"}`},
		{"nested keys are left alone", `{"teams": [{"id": 1, "team_id": 2}], "x": {"team_name": "n"}}`,
			`{"fleets":[{"id":1,"team_id":2}],"x":{"team_name":"n"}}`},
		{"app-owned configuration", `{"team_id": 1, "configuration": {"managedConfiguration": {"team_id": 5, "teams": [1]}}}`,
			`{"configuration":{"managedConfiguration":{"team_id":5,"teams":[1]}},"fleet_id":1}`},
		{"large ids", `{"team_id": 9007199254740993}`, `{"fleet_id":9007199254740993}`},
		{"malformed details", `{"team_id": `, `{"team_id": `},
		{"details that are not an object", `[{"team_id": 1}]`, `[{"team_id": 1}]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stored := json.RawMessage(c.stored)
			ts := setupTest(withActivities([]*api.Activity{{ID: 1, Type: "test_activity", Details: &stored}, {ID: 2, Type: "no_details"}}))
			activities, _, err := ts.svc.ListActivities(t.Context(), api.ListOptions{PerPage: 10})
			require.NoError(t, err)
			assert.Equal(t, c.want, string(*activities[0].Details))
			assert.Nil(t, activities[1].Details)
		})
	}
}

func TestListActivitiesMasksWebhookURLs(t *testing.T) {
	t.Parallel()
	const fullURL = "https://hooks.example.com/services/T000/B000/abc?token=xyz"
	newActivities := func() []*api.Activity {
		enabled := json.RawMessage(`{"webhook_url": "` + fullURL + `"}`)
		edited := json.RawMessage(`{"webhook_url": "` + fullURL + `"}`)
		return []*api.Activity{
			{ID: 1, Type: "enabled_activity_automations", Details: &enabled},
			{ID: 2, Type: "edited_activity_automations", Details: &edited},
		}
	}
	cases := []struct {
		name        string
		globalAdmin bool
		wantURL     string
	}{
		{"global admin", true, fullURL},
		{"other roles", false, "https://hooks.example.com"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := setupTest(withActivities(newActivities()))
			ts.providers.mockUserProvider.globalAdmin = c.globalAdmin
			activities, _, err := ts.svc.ListActivities(t.Context(), api.ListOptions{PerPage: 10})
			require.NoError(t, err)
			require.Len(t, activities, 2)
			for _, a := range activities {
				var details map[string]string
				require.NoError(t, json.Unmarshal(*a.Details, &details))
				assert.Equal(t, c.wantURL, details["webhook_url"], a.Type)
			}
		})
	}
}

func TestListActivitiesWithUserEnrichment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ts := setupTest(
		withActivities([]*api.Activity{
			{ID: 1, Type: "test_activity", ActorID: &johnUser.ID},
			{ID: 2, Type: "another_activity", ActorID: &janeUser.ID},
			{ID: 3, Type: "system_activity"}, // No actor
		}),
		withUsers([]*activity.User{johnUser, janeUser}),
	)

	activities, meta, err := ts.svc.ListActivities(ctx, api.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, activities, 3)
	assert.Nil(t, meta)

	// Verify user IDs were passed to UsersByIDs
	assert.ElementsMatch(t, []uint{johnUser.ID, janeUser.ID}, ts.providers.mockUserProvider.lastIDs)

	// Verify activity 1 was enriched with John's data
	assert.Equal(t, johnUser.Email, *activities[0].ActorEmail)
	assert.Equal(t, johnUser.Gravatar, *activities[0].ActorGravatar)
	assert.Equal(t, johnUser.Name, *activities[0].ActorFullName)
	assert.Equal(t, johnUser.APIOnly, *activities[0].ActorAPIOnly)

	// Verify activity 2 was enriched with Jane's data
	assert.Equal(t, janeUser.Email, *activities[1].ActorEmail)
	assert.Equal(t, janeUser.Gravatar, *activities[1].ActorGravatar)
	assert.Equal(t, janeUser.Name, *activities[1].ActorFullName)
	assert.Equal(t, janeUser.APIOnly, *activities[1].ActorAPIOnly)

	// Verify activity 3 has no user enrichment (no actor)
	assert.Nil(t, activities[2].ActorEmail)
	assert.Nil(t, activities[2].ActorGravatar)
	assert.Nil(t, activities[2].ActorFullName)
	assert.Nil(t, activities[2].ActorAPIOnly)
}

func TestListActivitiesDeletedUserFallsBackToStoredName(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	storedName := "original_name"
	storedEmail := "original@example.com"
	deletedUserID := uint(999)

	ts := setupTest(
		withActivities([]*api.Activity{
			{ID: 1, Type: "test_activity", ActorID: &deletedUserID, ActorFullName: &storedName, ActorEmail: &storedEmail},
		}),
		// UsersByIDs returns nothing for the deleted user
		withUsers(nil),
	)

	activities, _, err := ts.svc.ListActivities(ctx, api.ListOptions{})
	require.NoError(t, err)
	require.Len(t, activities, 1)

	// Enrichment found no user, so the stored values from the DB are preserved
	require.NotNil(t, activities[0].ActorFullName)
	assert.Equal(t, "original_name", *activities[0].ActorFullName)
	require.NotNil(t, activities[0].ActorEmail)
	assert.Equal(t, "original@example.com", *activities[0].ActorEmail)
	// Gravatar and API-only are not stored in the activity table, so they remain nil
	assert.Nil(t, activities[0].ActorGravatar)
	assert.Nil(t, activities[0].ActorAPIOnly)
}

// TestListActivitiesWithMatchQuery verifies that user search queries are properly
// translated into user ID filters for the datastore.
//
// When user searches for "john", the service:
// 1. Calls FindUserIDs("john") which returns matching user IDs (100, 200, 300)
// 2. Passes ALL matching user IDs to the datastore query
// 3. Datastore filters activities to those by any of the matching users
//
// Note: The search may return users who have no activities;
// the datastore simply won't find any activities for those user IDs.
func TestListActivitiesWithMatchQuery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ts := setupTest(
		withActivities([]*api.Activity{
			{ID: 1, Type: "test_activity", ActorID: &johnUser.ID},
		}),
		withSearchUserIDs([]uint{100, 200, 300}), // 3 users match "john", but only user 100 has activities
		withUsers([]*activity.User{johnUser}),
	)

	activities, meta, err := ts.svc.ListActivities(ctx, api.ListOptions{
		MatchQuery: "john",
	})
	require.NoError(t, err)

	// Verify the activity was returned and enriched
	require.Len(t, activities, 1)
	assert.Equal(t, uint(1), activities[0].ID)
	assert.Equal(t, johnUser.Email, *activities[0].ActorEmail)
	assert.Nil(t, meta, "metadata not configured in test setup")

	// Verify FindUserIDs was called with the query
	assert.Equal(t, "john", ts.providers.mockUserProvider.lastQuery)

	// Verify all matching user IDs were passed to datastore (even those without activities)
	assert.ElementsMatch(t, []uint{100, 200, 300}, ts.ds.lastOpt.MatchingUserIDs)
}

// TestListActivitiesWithMatchQueryNoMatchingUsers verifies behavior when the user
// search returns no matching users. The empty user ID list should still be passed
// to the datastore, which will then return no activities (since no users matched).
func TestListActivitiesWithMatchQueryNoMatchingUsers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ts := setupTest(
		withActivities([]*api.Activity{}), // Datastore returns nothing when filtering by empty user list
		withSearchUserIDs([]uint{}),       // No users match "nonexistent"
	)

	activities, meta, err := ts.svc.ListActivities(ctx, api.ListOptions{
		MatchQuery: "nonexistent",
	})
	require.NoError(t, err)
	assert.Empty(t, activities)
	assert.Nil(t, meta)

	// Verify FindUserIDs was called
	assert.Equal(t, "nonexistent", ts.providers.mockUserProvider.lastQuery)

	// Empty slice should be passed to datastore (not nil)
	assert.NotNil(t, ts.ds.lastOpt.MatchingUserIDs)
	assert.Empty(t, ts.ds.lastOpt.MatchingUserIDs)
}

func TestListActivitiesWithDuplicateUserIDs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Multiple activities by the same user
	ts := setupTest(
		withActivities([]*api.Activity{
			{ID: 1, Type: "created_policy", ActorID: &johnUser.ID},
			{ID: 2, Type: "deleted_policy", ActorID: &johnUser.ID},
			{ID: 3, Type: "edited_policy", ActorID: &johnUser.ID},
		}),
		withUsers([]*activity.User{johnUser}),
	)

	activities, meta, err := ts.svc.ListActivities(ctx, api.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, activities, 3)
	assert.Nil(t, meta)

	// UsersByIDs should only be called with unique IDs (deduplication)
	assert.Equal(t, []uint{johnUser.ID}, ts.providers.mockUserProvider.lastIDs)

	// All activities should be enriched with John's data
	for i, a := range activities {
		require.NotNil(t, a.ActorEmail, "activity %d should have ActorEmail", i)
		assert.Equal(t, johnUser.Email, *a.ActorEmail)
		assert.Equal(t, johnUser.Name, *a.ActorFullName)
	}
}

func TestListActivitiesCursorPaginationMetadata(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	ts := setupTest(
		withActivities([]*api.Activity{{ID: 1}}),
		withMeta(&api.PaginationMetadata{HasNextResults: true}),
	)

	// Without cursor (After="") - should include metadata
	_, meta, err := ts.svc.ListActivities(ctx, api.ListOptions{
		PerPage: 10,
	})
	require.NoError(t, err)
	assert.True(t, ts.ds.lastOpt.IncludeMetadata, "should include metadata when After is empty")
	assert.NotNil(t, meta)

	// With cursor (After="123") - should not include metadata
	_, _, err = ts.svc.ListActivities(ctx, api.ListOptions{
		PerPage: 10,
		After:   "123",
	})
	require.NoError(t, err)
	assert.False(t, ts.ds.lastOpt.IncludeMetadata, "should not include metadata when After is set")
}

// TestListActivitiesErrors tests hard-fail error scenarios (authorization denied, datastore errors).
func TestListActivitiesErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		opts        []func(*testSetup)
		listOpts    api.ListOptions
		errContains string
	}{
		{
			name:        "authorization denied",
			opts:        []func(*testSetup){withAuthError(errors.New("forbidden"))},
			errContains: "forbidden",
		},
		{
			name:        "datastore error",
			opts:        []func(*testSetup){withDatastoreError(errors.New("database error"))},
			errContains: "database error",
		},
		{
			name: "user enrichment error",
			opts: []func(*testSetup){
				withActivities([]*api.Activity{
					{ID: 1, Type: "test_activity", ActorID: new(uint(100))},
				}),
				withUsersByIDsError(errors.New("user service error")),
			},
			errContains: "user service error",
		},
		{
			name: "search users error",
			opts: []func(*testSetup){
				withActivities([]*api.Activity{
					{ID: 1, Type: "test_activity"},
				}),
				withSearchError(errors.New("search error")),
			},
			listOpts:    api.ListOptions{MatchQuery: "john"},
			errContains: "search error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			ts := setupTest(tc.opts...)

			activities, meta, err := ts.svc.ListActivities(ctx, tc.listOpts)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errContains)
			assert.Nil(t, activities)
			assert.Nil(t, meta)
		})
	}
}

// mockJSONLogger is a mock implementation of api.JSONLogger for testing.
type mockJSONLogger struct {
	logs      []string
	failAfter int
}

var errStreamFailed = errors.New("streaming failed")

func (j *mockJSONLogger) Write(ctx context.Context, logs []json.RawMessage) error {
	for _, l := range logs {
		if j.failAfter > 0 && len(j.logs) == j.failAfter {
			return errStreamFailed
		}
		j.logs = append(j.logs, string(l))
	}
	return nil
}

// mockStreamingDatastore extends mockDatastore with streaming-specific behavior.
type mockStreamingDatastore struct {
	activities    []*api.Activity
	streamedIDs   []uint
	listErr       error
	markErr       error
	listCallCount int
	markCallCount int
}

func (m *mockStreamingDatastore) ListActivities(ctx context.Context, opt types.ListOptions) ([]*api.Activity, *api.PaginationMetadata, error) {
	m.listCallCount++
	if m.listErr != nil {
		return nil, nil, m.listErr
	}

	// Filter activities based on cursor (After) - simulates WHERE id > afterID
	var filtered []*api.Activity
	var afterID uint
	if opt.After != "" {
		id, _ := strconv.ParseUint(opt.After, 10, 64)
		afterID = uint(id)
	}
	for _, a := range m.activities {
		if a.ID > afterID {
			filtered = append(filtered, a)
		}
	}

	// Apply per_page limit
	if opt.PerPage > 0 && uint(len(filtered)) > opt.PerPage {
		filtered = filtered[:opt.PerPage]
	}

	return filtered, nil, nil
}

func (m *mockStreamingDatastore) ListHostPastActivities(ctx context.Context, hostID uint, opt types.ListOptions) ([]*api.Activity, *api.PaginationMetadata, error) {
	panic("not implemented")
}

func (m *mockStreamingDatastore) MarkActivitiesAsStreamed(ctx context.Context, activityIDs []uint) error {
	m.markCallCount++
	if m.markErr != nil {
		return m.markErr
	}
	m.streamedIDs = append(m.streamedIDs, activityIDs...)
	return nil
}

func (m *mockStreamingDatastore) NewActivity(ctx context.Context, user *api.User, activity api.ActivityDetails, details []byte, createdAt time.Time) error {
	panic("not implemented")
}

func (m *mockStreamingDatastore) NewActivities(ctx context.Context, user *api.User, activities []api.ActivityDetails, details [][]byte, createdAt time.Time) error {
	panic("not implemented")
}

func (m *mockStreamingDatastore) CleanupExpiredActivities(ctx context.Context, maxCount int, expiryWindowDays int) error {
	panic("not implemented")
}

func (m *mockStreamingDatastore) CleanupHostActivities(ctx context.Context, hostIDs []uint) error {
	panic("not implemented")
}

func newTestActivity(id uint, actorName string, actorID uint, actType, details string) *api.Activity {
	jsonDetails := json.RawMessage(details)
	return &api.Activity{
		ID:            id,
		ActorFullName: &actorName,
		ActorID:       &actorID,
		Type:          actType,
		Details:       &jsonDetails,
	}
}

func TestStreamActivities(t *testing.T) {
	t.Parallel()

	newStreamingService := func(ds *mockStreamingDatastore) *Service {
		return NewService(&mockAuthorizer{}, ds, &mockDataProviders{mockUserProvider: &mockUserProvider{}, mockHostProvider: &mockHostProvider{}}, slog.New(slog.DiscardHandler))
	}

	t.Run("basic streaming", func(t *testing.T) {
		t.Parallel()
		activities := []*api.Activity{
			newTestActivity(1, "user1", 7, "action1", `{"key1":"val1"}`),
			newTestActivity(2, "user2", 8, "action2", `{"key2":"val2"}`),
			newTestActivity(3, "user3", 9, "action3", `{"key3":"val3"}`),
		}

		ds := &mockStreamingDatastore{activities: activities}
		svc := newStreamingService(ds)

		var auditLogger mockJSONLogger
		err := svc.StreamActivities(t.Context(), &auditLogger)

		require.NoError(t, err)
		assert.Len(t, auditLogger.logs, 3)
		assert.Equal(t, []uint{1, 2, 3}, ds.streamedIDs)

		// Verify each activity was logged correctly
		for i, logEntry := range auditLogger.logs {
			var a api.Activity
			err := json.Unmarshal([]byte(logEntry), &a)
			require.NoError(t, err)
			assert.Equal(t, activities[i].ID, a.ID)
			assert.Equal(t, activities[i].Type, a.Type)
		}
	})

	t.Run("fail to stream an activity", func(t *testing.T) {
		t.Parallel()
		activities := []*api.Activity{
			newTestActivity(1, "user1", 7, "action1", `{"key1":"val1"}`),
			newTestActivity(2, "user2", 8, "action2", `{"key2":"val2"}`),
			newTestActivity(3, "user3", 9, "action3", `{"key3":"val3"}`),
		}

		ds := &mockStreamingDatastore{activities: activities}
		svc := newStreamingService(ds)

		// Logger fails after first activity
		auditLogger := mockJSONLogger{failAfter: 1}
		err := svc.StreamActivities(t.Context(), &auditLogger)

		require.Error(t, err)
		require.ErrorIs(t, err, errStreamFailed)
		// Only the first activity should have been logged
		assert.Len(t, auditLogger.logs, 1)
		// Only the first activity should have been marked as streamed
		assert.Equal(t, []uint{1}, ds.streamedIDs)
	})

	t.Run("fail to stream first activity", func(t *testing.T) {
		t.Parallel()
		activities := []*api.Activity{
			newTestActivity(1, "user1", 7, "action1", `{"key1":"val1"}`),
		}

		ds := &mockStreamingDatastore{activities: activities}
		svc := newStreamingService(ds)

		// Logger that fails immediately
		immediateFailLogger := &immediateFailJSONLogger{}
		err := svc.StreamActivities(t.Context(), immediateFailLogger)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "stream first activity")
		// Nothing should be marked as streamed since first activity failed
		assert.Empty(t, ds.streamedIDs)
	})

	t.Run("empty activity list returns early", func(t *testing.T) {
		t.Parallel()
		ds := &mockStreamingDatastore{activities: []*api.Activity{}}
		svc := newStreamingService(ds)

		var auditLogger mockJSONLogger
		err := svc.StreamActivities(t.Context(), &auditLogger)

		require.NoError(t, err)
		assert.Empty(t, auditLogger.logs)
		assert.Empty(t, ds.streamedIDs)
		assert.Equal(t, 1, ds.listCallCount)
		assert.Equal(t, 0, ds.markCallCount)
	})

	t.Run("list activities error", func(t *testing.T) {
		t.Parallel()
		ds := &mockStreamingDatastore{listErr: errors.New("database error")}
		svc := newStreamingService(ds)

		var auditLogger mockJSONLogger
		err := svc.StreamActivities(t.Context(), &auditLogger)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "database error")
	})

	t.Run("mark streamed error is included in multierror", func(t *testing.T) {
		t.Parallel()
		activities := []*api.Activity{
			newTestActivity(1, "user1", 7, "action1", `{}`),
		}

		ds := &mockStreamingDatastore{
			activities: activities,
			markErr:    errors.New("mark error"),
		}
		svc := newStreamingService(ds)

		var auditLogger mockJSONLogger
		err := svc.StreamActivities(t.Context(), &auditLogger)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "mark error")
		// Activity was still logged even though marking failed
		assert.Len(t, auditLogger.logs, 1)
	})

	t.Run("bigger than batch", func(t *testing.T) {
		t.Parallel()

		// Create activities that span 3 batches: 2 full batches + 1 extra item
		// IDs start from 1 (not 0) because cursor pagination uses id > afterID
		totalActivities := int(streamBatchSize)*2 + 1
		allActivities := make([]*api.Activity, totalActivities)
		for i := range allActivities {
			allActivities[i] = newTestActivity(uint(i+1), "user", uint(i+1), "action", `{}`) //nolint:gosec // dismiss G115
		}

		// The mock now uses cursor-based filtering (id > afterID)
		ds := &mockStreamingDatastore{activities: allActivities}
		svc := newStreamingService(ds)

		var auditLogger mockJSONLogger
		err := svc.StreamActivities(t.Context(), &auditLogger)

		require.NoError(t, err)
		// All activities should have been logged
		assert.Len(t, auditLogger.logs, totalActivities)
		// All activities should have been marked as streamed (3 calls, one per batch)
		assert.Equal(t, 3, ds.markCallCount)
		assert.Equal(t, 3, ds.listCallCount)
		// Verify all IDs were marked as streamed (IDs 1 to totalActivities)
		expectedIDs := make([]uint, totalActivities)
		for i := range expectedIDs {
			expectedIDs[i] = uint(i + 1) //nolint:gosec // dismiss G115
		}
		assert.Equal(t, expectedIDs, ds.streamedIDs)
	})
}

// immediateFailJSONLogger always fails on Write.
type immediateFailJSONLogger struct{}

func (j *immediateFailJSONLogger) Write(ctx context.Context, logs []json.RawMessage) error {
	return errStreamFailed
}

func TestListHostPastActivitiesResolvesHost(t *testing.T) {
	t.Parallel()
	hosts := map[uint]*activity.Host{7: {ID: 7}, 42: {ID: 42}}
	testCases := []struct {
		name        string
		identifier  string
		lookupID    uint
		wantHostID  uint
		wantLookups []string
		wantErr     bool
	}{
		{name: "a host ID isn't looked up", identifier: "7", wantHostID: 7},
		{name: "an identifier is looked up", identifier: "serial", lookupID: 42, wantHostID: 42, wantLookups: []string{"serial"}},
		{name: "a number that isn't a host ID names another host", identifier: "99", lookupID: 42, wantHostID: 42, wantLookups: []string{"99"}},
		{name: "no host has the number", identifier: "99", wantLookups: []string{"99"}, wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := setupTest(func(ts *testSetup) {
				ts.providers.mockHostProvider = &mockHostProvider{byID: hosts, lookupID: tc.lookupID}
			})
			_, _, err := ts.svc.ListHostPastActivities(t.Context(), tc.identifier, api.ListOptions{})
			require.Equal(t, tc.wantLookups, ts.providers.mockHostProvider.lookups)
			if tc.wantErr {
				require.True(t, platform_errors.IsNotFound(err), "got %v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantHostID, ts.ds.lastHostPastActivitiesHostID)
		})
	}
}
