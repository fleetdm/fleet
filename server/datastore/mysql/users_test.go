package mysql

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsers(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"Create", testUsersCreate},
		{"ByID", testUsersByID},
		{"Delete", testUsersDelete},
		{"Save", testUsersSave},
		{"Has", testUsersHas},
		{"NewInitialUser", testUsersNewInitialUser},
		{"List", testUsersList},
		{"Teams", testUsersTeams},
		{"CreateWithTeams", testUsersCreateWithTeams},
		{"SaveMany", testUsersSaveMany},
		{"ExternalIdentities", testUsersExternalIdentities},
		{"ExternalIdentitiesExactMatch", testUsersExternalIdentitiesExactMatch},
		{"ExternalIdentitiesConcurrent", testUsersExternalIdentitiesConcurrent},
		{"SetAdminForcedPasswordReset", testUsersSetAdminForcedPasswordReset},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testUsersCreate(t *testing.T, ds *Datastore) {
	createTests := []struct {
		password, email                  string
		isAdmin, passwordReset, sso, mfa bool
		resultingPasswordReset           bool
		inviteID                         *uint
		errorMsg                         *string
	}{
		{"foobar", "mike@fleet.co", true, false, true, false, false, nil, nil},
		{"foobar", "jason@fleet.co", true, false, false, true, false, nil, nil},
		{"foobar", "jason2@fleet.co", true, true, true, false, false, nil, nil},
		{"foobar", "jason3@fleet.co", true, true, false, false, true, nil, nil},
		{"foobar", "jason4@fleet.co", true, true, false, false, true, ptr.Uint(1), nil},
		// Simulating a race condition where two users accept the same invite
		{"foobar", "jason5@fleet.co", true, true, false, false, true, ptr.Uint(1), ptr.String("users.invite_id")},
	}

	for _, tt := range createTests {
		u := &fleet.User{
			Password:                 []byte(tt.password),
			AdminForcedPasswordReset: tt.passwordReset,
			Email:                    tt.email,
			SSOEnabled:               tt.sso,
			MFAEnabled:               tt.mfa,
			GlobalRole:               ptr.String(fleet.RoleObserver),
			InviteID:                 tt.inviteID,
		}

		// truncating because we're truncating under the hood to match the DB
		beforeUserCreate := time.Now().Truncate(time.Second)
		user, err := ds.NewUser(context.Background(), u)
		afterUserCreate := time.Now().Truncate(time.Second)
		if tt.errorMsg != nil {
			assert.ErrorContains(t, err, *tt.errorMsg)
			continue
		}
		assert.Nil(t, err)

		assert.LessOrEqual(t, beforeUserCreate, user.CreatedAt)
		assert.LessOrEqual(t, beforeUserCreate, user.UpdatedAt)
		assert.GreaterOrEqual(t, afterUserCreate, user.CreatedAt)
		assert.GreaterOrEqual(t, afterUserCreate, user.UpdatedAt)

		verify, err := ds.UserByEmail(context.Background(), tt.email)
		assert.Nil(t, err)

		assert.Equal(t, user.ID, verify.ID)
		assert.Equal(t, tt.email, verify.Email)
		assert.Equal(t, tt.email, verify.Email)
		assert.Equal(t, tt.sso, verify.SSOEnabled)
		assert.Equal(t, tt.mfa, verify.MFAEnabled)
		assert.Equal(t, tt.resultingPasswordReset, verify.AdminForcedPasswordReset)
		assert.Equal(t, tt.inviteID, verify.InviteID)

		assert.LessOrEqual(t, beforeUserCreate, verify.CreatedAt)
		assert.LessOrEqual(t, beforeUserCreate, verify.UpdatedAt)
		assert.GreaterOrEqual(t, afterUserCreate, verify.CreatedAt)
		assert.GreaterOrEqual(t, afterUserCreate, verify.UpdatedAt)
	}
}

func testUsersByID(t *testing.T, ds *Datastore) {
	users := createTestUsers(t, ds)
	for _, tt := range users {
		returned, err := ds.UserByID(context.Background(), tt.ID)
		assert.Nil(t, err)
		assert.Equal(t, tt.ID, returned.ID)
	}

	// test missing user
	_, err := ds.UserByID(context.Background(), 10000000000)
	assert.NotNil(t, err)
}

func createTestUsers(t *testing.T, ds fleet.Datastore) []*fleet.User {
	createTests := []struct {
		password, email             string
		isAdmin, passwordReset, mfa bool
	}{
		{"foobar", "mike@fleet.co", true, false, true},
		{"foobar", "jason@fleet.co", false, false, false},
	}

	var users []*fleet.User
	for _, tt := range createTests {
		u := &fleet.User{
			Name:                     tt.email,
			Password:                 []byte(tt.password),
			AdminForcedPasswordReset: tt.passwordReset,
			Email:                    tt.email,
			MFAEnabled:               tt.mfa,
			GlobalRole:               ptr.String(fleet.RoleObserver),
		}

		user, err := ds.NewUser(context.Background(), u)
		assert.Nil(t, err)

		users = append(users, user)
	}
	assert.NotEmpty(t, users)
	return users
}

func testUsersDelete(t *testing.T, ds *Datastore) {
	_, err := ds.UserOrDeletedUserByID(context.Background(), 999999)
	var nfe fleet.NotFoundError
	assert.ErrorAs(t, err, &nfe)

	users := createTestUsers(t, ds)
	for _, tt := range users {
		err := ds.DeleteUser(context.Background(), tt.ID)
		assert.Nil(t, err)
		_, err = ds.UserByID(context.Background(), tt.ID)
		var nfe fleet.NotFoundError
		assert.ErrorAs(t, err, &nfe)
		returned, err := ds.UserOrDeletedUserByID(context.Background(), tt.ID)
		require.NoError(t, err)
		assert.Equal(t, tt.ID, returned.ID)
		assert.True(t, returned.Deleted)
	}
}

func testUsersSave(t *testing.T, ds *Datastore) {
	users := createTestUsers(t, ds)
	testUserGlobalRole(t, ds, users)
	testEmailAttribute(t, ds, users)
	testPasswordAttribute(t, ds, users)
	testMFAAttribute(t, ds, users)
	testSettingsAttribute(t, ds, users)
}

func testMFAAttribute(t *testing.T, ds fleet.Datastore, users []*fleet.User) {
	for _, user := range users {
		user.MFAEnabled = true
		err := ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		verify, err := ds.UserByID(context.Background(), user.ID)
		assert.Nil(t, err)
		assert.True(t, verify.MFAEnabled)

		user.MFAEnabled = false
		err = ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		verify, err = ds.UserByID(context.Background(), user.ID)
		assert.Nil(t, err)
		assert.False(t, verify.MFAEnabled)
	}
}

func testSettingsAttribute(t *testing.T, ds fleet.Datastore, users []*fleet.User) {
	for _, user := range users {
		user.Settings = &fleet.UserSettings{}
		err := ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		verify, err := ds.UserByID(context.Background(), user.ID)
		assert.Nil(t, err)
		// settings should only be returned via dedicated method
		assert.Nil(t, verify.Settings)

		user.Settings.HiddenHostColumns = []string{"osquery_version"}
		err = ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		// call the settings db method here
		settings, err := ds.UserSettings(context.Background(), user.ID)
		assert.Nil(t, err)
		assert.Equal(t, settings.HiddenHostColumns, user.Settings.HiddenHostColumns)
	}
}

func testPasswordAttribute(t *testing.T, ds fleet.Datastore, users []*fleet.User) {
	for _, user := range users {
		randomText, err := server.GenerateRandomText(8) // GenerateRandomText(8)
		assert.Nil(t, err)
		user.Password = []byte(randomText)
		err = ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		verify, err := ds.UserByID(context.Background(), user.ID)
		assert.Nil(t, err)
		assert.Equal(t, user.Password, verify.Password)
	}
}

func testEmailAttribute(t *testing.T, ds fleet.Datastore, users []*fleet.User) {
	for _, user := range users {
		user.Email = fmt.Sprintf("test.%s", user.Email)
		err := ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		verify, err := ds.UserByID(context.Background(), user.ID)
		assert.Nil(t, err)
		assert.Equal(t, user.Email, verify.Email)
	}
}

func testUserGlobalRole(t *testing.T, ds fleet.Datastore, users []*fleet.User) {
	for _, user := range users {
		user.GlobalRole = ptr.String("admin")
		err := ds.SaveUser(context.Background(), user)
		assert.Nil(t, err)

		verify, err := ds.UserByID(context.Background(), user.ID)
		assert.Nil(t, err)
		assert.Equal(t, user.GlobalRole, verify.GlobalRole)
	}
	err := ds.SaveUser(context.Background(), &fleet.User{
		Name:       "some@email.asd",
		Password:   []byte("asdasd"),
		Email:      "some@email.asd",
		GlobalRole: ptr.String(fleet.RoleObserver),
		Teams:      []fleet.UserTeam{{Role: fleet.RoleMaintainer}},
	})
	var ferr *fleet.Error
	require.True(t, errors.As(err, &ferr))
	assert.Equal(t, "Cannot specify both global and fleet-scoped roles", ferr.Message)
}

func testUsersNewInitialUser(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	first, err := ds.NewInitialUser(ctx, &fleet.User{
		Name:       "first",
		Password:   []byte("p4ssw0rd.123"),
		Email:      "first@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	require.NoError(t, err)
	require.NotZero(t, first.ID)

	_, err = ds.NewInitialUser(ctx, &fleet.User{
		Name:       "second",
		Password:   []byte("p4ssw0rd.123"),
		Email:      "second@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	var existsErr *existsError
	require.ErrorAs(t, err, &existsErr)

	users, err := ds.ListUsers(ctx, fleet.UserListOptions{})
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, first.ID, users[0].ID)
}

func testUsersHas(t *testing.T, ds *Datastore) {
	has, err := ds.HasUsers(context.Background())
	require.Nil(t, err)
	require.False(t, has)

	createTestUsers(t, ds)
	has, err = ds.HasUsers(context.Background())
	require.Nil(t, err)
	require.True(t, has)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), "ALTER TABLE users ADD COLUMN settings2 json NOT NULL DEFAULT (JSON_OBJECT())")
		return err
	})

	// fails right now due to SELECT *
	_, err = ds.ListUsers(context.Background(), fleet.UserListOptions{})
	assert.ErrorContains(t, err, "missing destination name settings2")

	// should succeed since we are being pickier about what we select
	has, err = ds.HasUsers(context.Background())
	require.Nil(t, err)
	require.True(t, has)

	// cleanup
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), "ALTER TABLE users DROP COLUMN settings2")
		return err
	})
}

func testUsersList(t *testing.T, ds *Datastore) {
	createTestUsers(t, ds)

	users, err := ds.ListUsers(context.Background(), fleet.UserListOptions{})
	assert.NoError(t, err)
	require.Len(t, users, 2)

	users, err = ds.ListUsers(context.Background(), fleet.UserListOptions{ListOptions: fleet.ListOptions{MatchQuery: "jason"}})
	assert.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "jason@fleet.co", users[0].Email)

	users, err = ds.ListUsers(context.Background(), fleet.UserListOptions{ListOptions: fleet.ListOptions{MatchQuery: "ike"}})
	assert.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "mike@fleet.co", users[0].Email)
}

func testUsersTeams(t *testing.T, ds *Datastore) {
	for i := 0; i < 10; i++ {
		_, err := ds.NewTeam(context.Background(), &fleet.Team{Name: fmt.Sprintf("%d", i)})
		require.NoError(t, err)
	}

	users := createTestUsers(t, ds)

	assert.Len(t, users[0].Teams, 0)
	assert.Len(t, users[1].Teams, 0)

	// Add invalid team should fail
	users[0].Teams = []fleet.UserTeam{
		{
			Team: fleet.Team{ID: 13},
			Role: "foobar",
		},
	}
	err := ds.SaveUser(context.Background(), users[0])
	require.Error(t, err)

	// Add valid team should succeed
	users[0].Teams = []fleet.UserTeam{
		{
			Team: fleet.Team{ID: 3},
			Role: fleet.RoleObserver,
		},
	}
	users[0].GlobalRole = nil
	err = ds.SaveUser(context.Background(), users[0])
	require.NoError(t, err)

	users, err = ds.ListUsers(
		context.Background(),
		fleet.UserListOptions{
			ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderDescending},
		},
	)
	require.NoError(t, err)

	assert.Len(t, users[0].Teams, 1)
	// For user with a global role, Teams should be empty
	assert.Len(t, users[1].Teams, 0)

	users[1].Teams = []fleet.UserTeam{
		{
			Team: fleet.Team{ID: 1},
			Role: fleet.RoleObserver,
		},
		{
			Team: fleet.Team{ID: 2},
			Role: fleet.RoleObserver,
		},
		{
			Team: fleet.Team{ID: 3},
			Role: fleet.RoleObserver,
		},
	}
	users[1].GlobalRole = nil
	err = ds.SaveUser(context.Background(), users[1])
	require.NoError(t, err)

	users, err = ds.ListUsers(
		context.Background(),
		fleet.UserListOptions{
			ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderDescending},
		},
	)
	require.NoError(t, err)

	assert.Len(t, users[0].Teams, 1)
	assert.Len(t, users[1].Teams, 3)

	// Clear teams
	users[1].Teams = []fleet.UserTeam{}
	users[1].GlobalRole = ptr.String(fleet.RoleObserver)
	err = ds.SaveUser(context.Background(), users[1])
	require.NoError(t, err)

	users, err = ds.ListUsers(
		context.Background(),
		fleet.UserListOptions{
			ListOptions: fleet.ListOptions{OrderKey: "name", OrderDirection: fleet.OrderDescending},
		},
	)
	require.NoError(t, err)

	assert.Len(t, users[0].Teams, 1)
	assert.Len(t, users[1].Teams, 0)
}

func testUsersCreateWithTeams(t *testing.T, ds *Datastore) {
	for i := 0; i < 10; i++ {
		_, err := ds.NewTeam(context.Background(), &fleet.Team{Name: fmt.Sprintf("%d", i)})
		require.NoError(t, err)
	}

	u := &fleet.User{
		Password: []byte("foo"),
		Teams: []fleet.UserTeam{
			{
				Team: fleet.Team{ID: 6},
				Role: fleet.RoleObserver,
			},
			{
				Team: fleet.Team{ID: 3},
				Role: fleet.RoleObserver,
			},
			{
				Team: fleet.Team{ID: 9},
				Role: fleet.RoleMaintainer,
			},
		},
	}
	user, err := ds.NewUser(context.Background(), u)
	assert.Nil(t, err)
	assert.Len(t, user.Teams, 3)

	user, err = ds.UserByID(context.Background(), user.ID)
	require.NoError(t, err)
	assert.Len(t, user.Teams, 3)

	assert.Equal(t, uint(3), user.Teams[0].ID)
	assert.Equal(t, "observer", user.Teams[0].Role)
	assert.Equal(t, uint(6), user.Teams[1].ID)
	assert.Equal(t, "observer", user.Teams[1].Role)
	assert.Equal(t, uint(9), user.Teams[2].ID)
	assert.Equal(t, "maintainer", user.Teams[2].Role)
}

func testUsersSaveMany(t *testing.T, ds *Datastore) {
	u1 := test.NewUser(t, ds, t.Name()+"Admin1", t.Name()+"admin1@fleet.co", true)
	u2 := test.NewUser(t, ds, t.Name()+"Admin2", t.Name()+"admin2@fleet.co", true)
	u3 := test.NewUser(t, ds, t.Name()+"Admin3", t.Name()+"admin3@fleet.co", true)

	u1.Email += "m"
	u2.Email += "m"
	u3.Email += "m"

	require.NoError(t, ds.SaveUsers(context.Background(), []*fleet.User{u1, u2, u3}))

	gotU1, err := ds.UserByID(context.Background(), u1.ID)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(gotU1.Email, "fleet.com"))

	gotU2, err := ds.UserByID(context.Background(), u3.ID)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(gotU2.Email, "fleet.com"))

	gotU3, err := ds.UserByID(context.Background(), u3.ID)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(gotU3.Email, "fleet.com"))
}

func testUsersExternalIdentities(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	u1 := test.NewUser(t, ds, "u1", "u1@example.com", false)
	u2 := test.NewUser(t, ds, "u2", "u2@example.com", false)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "t1"})
	require.NoError(t, err)
	u1.GlobalRole = nil
	u1.Teams = []fleet.UserTeam{{Team: *team, Role: fleet.RoleObserver}}
	require.NoError(t, ds.SaveUser(ctx, u1))

	a, b, c := fleet.ExternalIdentity{Issuer: "gh", Subject: "a"},
		fleet.ExternalIdentity{Issuer: "gh", Subject: "b"},
		fleet.ExternalIdentity{Issuer: "okta", Subject: "c"}

	added, removed, err := ds.SetUserExternalIdentities(ctx, u1.ID, []fleet.ExternalIdentity{a, b})
	require.NoError(t, err)
	assert.ElementsMatch(t, []fleet.ExternalIdentity{a, b}, added)
	assert.Empty(t, removed)

	added, removed, err = ds.SetUserExternalIdentities(ctx, u1.ID, []fleet.ExternalIdentity{b, c})
	require.NoError(t, err)
	assert.Equal(t, []fleet.ExternalIdentity{c}, added)
	assert.Equal(t, []fleet.ExternalIdentity{a}, removed)

	added, removed, err = ds.SetUserExternalIdentities(ctx, u1.ID, []fleet.ExternalIdentity{c, b})
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Empty(t, removed)

	got, err := ds.ListUserExternalIdentities(ctx, u1.ID)
	require.NoError(t, err)
	assert.Equal(t, []fleet.ExternalIdentity{b, c}, got)

	// An identity bound to u1 cannot be bound to u2, and u1 keeps it.
	_, _, err = ds.SetUserExternalIdentities(ctx, u2.ID, []fleet.ExternalIdentity{b})
	var conflict *fleet.ConflictError
	require.ErrorAs(t, err, &conflict)
	got, err = ds.ListUserExternalIdentities(ctx, u2.ID)
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = ds.ListUserExternalIdentities(ctx, u1.ID)
	require.NoError(t, err)
	assert.Equal(t, []fleet.ExternalIdentity{b, c}, got)

	user, err := ds.UserByExternalIdentity(ctx, "gh", "b")
	require.NoError(t, err)
	assert.Equal(t, u1.ID, user.ID)
	require.Len(t, user.Teams, 1)
	assert.Equal(t, team.ID, user.Teams[0].ID)

	_, err = ds.UserByExternalIdentity(ctx, "gh", "a")
	require.True(t, fleet.IsNotFound(err), err)
	// The issuer is part of the key: the same subject under another issuer is a different identity.
	_, err = ds.UserByExternalIdentity(ctx, "okta", "b")
	require.True(t, fleet.IsNotFound(err), err)

	added, removed, err = ds.SetUserExternalIdentities(ctx, u1.ID, nil)
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.ElementsMatch(t, []fleet.ExternalIdentity{b, c}, removed)

	_, _, err = ds.SetUserExternalIdentities(ctx, u1.ID, []fleet.ExternalIdentity{a})
	require.NoError(t, err)
	require.NoError(t, ds.DeleteUser(ctx, u1.ID))
	_, err = ds.UserByExternalIdentity(ctx, "gh", "a")
	require.True(t, fleet.IsNotFound(err), err)
}

// Concurrent replaces for one user are serialized: none reports a conflict with
// itself, and exactly one reports each identity as added.
func testUsersExternalIdentitiesConcurrent(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	u := test.NewUser(t, ds, "u1", "u1@example.com", false)
	ids := []fleet.ExternalIdentity{{Issuer: "gh", Subject: "a"}, {Issuer: "gh", Subject: "b"}}

	const n = 8
	var wg sync.WaitGroup
	addedCounts := make([]int, n)
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			added, _, err := ds.SetUserExternalIdentities(ctx, u.ID, ids)
			addedCounts[i], errs[i] = len(added), err
		})
	}
	wg.Wait()

	total := 0
	for i := range n {
		require.NoError(t, errs[i])
		total += addedCounts[i]
	}
	assert.Equal(t, len(ids), total)
	got, err := ds.ListUserExternalIdentities(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, ids, got)
}

// OIDC subjects are case-sensitive opaque strings: a lookalike must never match a binding.
func testUsersExternalIdentitiesExactMatch(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	u1 := test.NewUser(t, ds, "u1", "u1@example.com", false)
	u2 := test.NewUser(t, ds, "u2", "u2@example.com", false)
	sub := "repo:acme/infra:ref:refs/heads/main"
	_, _, err := ds.SetUserExternalIdentities(ctx, u1.ID, []fleet.ExternalIdentity{{Issuer: "github", Subject: sub}})
	require.NoError(t, err)

	for _, lookalike := range []string{
		"repo:acme/infra:ref:refs/heads/MAIN",
		"repo:acme/infra:ref:refs/heads/maín",
		"repo:acme/infra:ref:refs/heads/main ",
		"REPO:ACME/INFRA:REF:REFS/HEADS/MAIN",
	} {
		_, err := ds.UserByExternalIdentity(ctx, "github", lookalike)
		require.True(t, fleet.IsNotFound(err), "lookalike %q must not resolve: %v", lookalike, err)
	}
	_, err = ds.UserByExternalIdentity(ctx, "GITHUB", sub)
	require.True(t, fleet.IsNotFound(err), "issuer name must match exactly")

	// Case variants are distinct identities and can be bound to different users.
	_, _, err = ds.SetUserExternalIdentities(ctx, u2.ID, []fleet.ExternalIdentity{
		{Issuer: "github", Subject: "repo:acme/infra:ref:refs/heads/MAIN"},
	})
	require.NoError(t, err)
	got, err := ds.UserByExternalIdentity(ctx, "github", sub)
	require.NoError(t, err)
	require.Equal(t, u1.ID, got.ID)
}

func testUsersSetAdminForcedPasswordReset(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	endpoints := []fleet.APIEndpointRef{{Method: "GET", Path: "/api/v1/fleet/version"}}
	user, err := ds.NewUser(ctx, &fleet.User{
		Name:         "api-only",
		Email:        "api-only@example.com",
		Password:     []byte("foobar"),
		GlobalRole:   new(fleet.RoleObserver),
		APIOnly:      true,
		APIEndpoints: endpoints,
	})
	require.NoError(t, err)

	for _, required := range []bool{true, true, false} {
		require.NoError(t, ds.SetUserAdminForcedPasswordReset(ctx, user.ID, required))
		got, err := ds.UserByID(ctx, user.ID)
		require.NoError(t, err)
		assert.Equal(t, required, got.AdminForcedPasswordReset)
		assert.Equal(t, fleet.RoleObserver, *got.GlobalRole)
		assert.Equal(t, endpoints, got.APIEndpoints)
	}

	err = ds.SetUserAdminForcedPasswordReset(ctx, user.ID+1000, true)
	require.True(t, fleet.IsNotFound(err), err)
}
