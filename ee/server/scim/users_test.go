package scim

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/elimity-com/scim"
	scimerrors "github.com/elimity-com/scim/errors"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	mockservice "github.com/fleetdm/fleet/v4/server/mock/service"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/scim2/filter-parser/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// alreadyExistsErr implements fleet.AlreadyExistsError for testing.
type alreadyExistsErr struct {
	msg string
}

func (e *alreadyExistsErr) Error() string  { return e.msg }
func (e *alreadyExistsErr) IsExists() bool { return true }

type testMocks struct {
	ds  *mock.Store
	svc *mockservice.Service
}

func newTestMocks() *testMocks {
	m := &testMocks{
		ds:  new(mock.Store),
		svc: new(mockservice.Service),
	}
	m.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
		return nil, platform_mysql.NotFound("User")
	}
	m.ds.SetScimUserFleetUserIDFunc = func(ctx context.Context, scimUserID uint, fleetUserID uint) error {
		return nil
	}
	return m
}

func (m *testMocks) newTestHandler() *UserHandler {
	return &UserHandler{
		ds:          m.ds,
		newActivity: m.svc.NewActivity,
		logger:      slog.New(slog.DiscardHandler),
	}
}

// matchFleetUserByEmail stubs UserByEmail to return user for the given email
// and NotFound for any other.
func (m *testMocks) matchFleetUserByEmail(email string, user *fleet.User) {
	m.ds.UserByEmailFunc = func(ctx context.Context, e string) (*fleet.User, error) {
		if e == email {
			return user, nil
		}
		return nil, platform_mysql.NotFound("User")
	}
}

// captureLinkedBeforeReplace stubs ReplaceScimUser to record whether the
// durable link write had already happened when the mutation was persisted —
// the ordering that keeps mutated identifiers from ever being visible
// unlinked.
func (m *testMocks) captureLinkedBeforeReplace() *bool {
	linkedBefore := new(false)
	m.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
		*linkedBefore = m.ds.SetScimUserFleetUserIDFuncInvoked
		return nil, nil
	}
	return linkedBefore
}

// patchReplaceOp builds a SCIM replace operation for an explicit path.
func patchReplaceOp(t *testing.T, path string, value any) scim.PatchOperation {
	t.Helper()
	parsed, err := filter.ParsePath([]byte(path))
	require.NoError(t, err)
	return scim.PatchOperation{Op: scim.PatchOperationReplace, Path: &parsed, Value: value}
}

type fleetUserOpts struct {
	id         uint
	name       string
	email      string
	globalRole string
	apiOnly    bool
	ssoEnabled bool
}

func newTestFleetUser(opts *fleetUserOpts) *fleet.User {
	user := &fleet.User{
		ID:         100,
		Name:       "Test User",
		Email:      "user@example.com",
		GlobalRole: ptr.String(fleet.RoleMaintainer),
		APIOnly:    false,
		SSOEnabled: true,
	}
	if opts != nil {
		if opts.id != 0 {
			user.ID = opts.id
		}
		if opts.name != "" {
			user.Name = opts.name
		}
		if opts.email != "" {
			user.Email = opts.email
		}
		if opts.globalRole != "" {
			user.GlobalRole = ptr.String(opts.globalRole)
		}
		user.APIOnly = opts.apiOnly
		user.SSOEnabled = opts.ssoEnabled
	}
	return user
}

type scimUserOpts struct {
	id          uint
	userName    string
	fleetUserID uint
	active      *bool
	givenName   string
	familyName  string
	emails      []fleet.ScimUserEmail
}

func newTestScimUser(opts *scimUserOpts) *fleet.ScimUser {
	user := &fleet.ScimUser{
		ID:       1,
		UserName: "user@example.com",
		Emails:   []fleet.ScimUserEmail{},
	}
	if opts != nil {
		if opts.id != 0 {
			user.ID = opts.id
		}
		if opts.userName != "" {
			user.UserName = opts.userName
		}
		if opts.fleetUserID != 0 {
			user.FleetUserID = new(opts.fleetUserID)
		}
		if opts.active != nil {
			user.Active = opts.active
		}
		if opts.givenName != "" {
			user.GivenName = ptr.String(opts.givenName)
		}
		if opts.familyName != "" {
			user.FamilyName = ptr.String(opts.familyName)
		}
		if opts.emails != nil {
			user.Emails = opts.emails
		}
	}
	return user
}

func newTestAttrs(userName string, active *bool, givenName, familyName string) map[string]any {
	attrs := map[string]any{
		"userName": userName,
		"name": map[string]any{
			"givenName":  givenName,
			"familyName": familyName,
		},
	}
	if active != nil {
		attrs["active"] = *active
	}
	return attrs
}

func TestDeleteMatchingFleetUser(t *testing.T) {
	t.Run("no link and no emails: skips deletion and flags it in the audit log", func(t *testing.T) {
		mocks := newTestMocks()
		var gotActivity fleet.ActivityDetails
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			gotActivity = activity
			return nil
		}
		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{id: 7, userName: "johndoe"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)
		require.False(t, mocks.ds.UserByEmailFuncInvoked)
		require.False(t, mocks.ds.DeleteUserFuncInvoked)

		skipped, ok := gotActivity.(fleet.ActivityTypeScimUserDeprovisionSkipped)
		require.True(t, ok, "expected skipped-deprovision activity, got %T", gotActivity)
		require.Equal(t, uint(7), skipped.ScimUserID)
		require.Equal(t, "johndoe", skipped.ScimUserName)
	})

	t.Run("resolves via durable scim_users.user_id link, not email", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{id: 100, email: "victim@example.com", ssoEnabled: true})

		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			require.Equal(t, uint(100), id)
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			require.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		// Identifiers are garbage (mutated), but the durable link points at the Fleet user.
		scimUser := newTestScimUser(&scimUserOpts{id: 7, userName: "nondomain_user_bypass", fleetUserID: 100})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		require.True(t, mocks.ds.UserByIDFuncInvoked)
		require.False(t, mocks.ds.UserByEmailFuncInvoked, "must resolve by link, not by email")
		require.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("linked Fleet user already deleted: no-op", func(t *testing.T) {
		mocks := newTestMocks()
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return nil, platform_mysql.NotFound("User")
		}
		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{id: 7, userName: "x@example.com", fleetUserID: 100})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)
		require.True(t, mocks.ds.UserByIDFuncInvoked)
		require.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("userName is email, matches Fleet user", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{name: "John Doe", email: "john@example.com", ssoEnabled: true})

		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			if email == "john@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}

		var activityCreated bool
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			activityCreated = true
			deleted, ok := activity.(fleet.ActivityTypeDeletedUser)
			require.True(t, ok)
			assert.Equal(t, uint(100), deleted.UserID)
			assert.Equal(t, "John Doe", deleted.UserName)
			assert.Equal(t, "john@example.com", deleted.UserEmail)
			assert.True(t, deleted.FromScimUserDeletion)
			return nil
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{userName: "john@example.com"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.True(t, mocks.ds.UserByEmailFuncInvoked)
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
		assert.True(t, activityCreated)
	})

	t.Run("skips deletion of API-only user", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{
			email:      "api@example.com",
			globalRole: fleet.RoleAdmin,
			apiOnly:    true,
			ssoEnabled: true,
		})

		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{userName: "api@example.com"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.True(t, mocks.ds.UserByEmailFuncInvoked)
		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("skips deletion of non-SSO user", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{
			email:      "nonsso@example.com",
			ssoEnabled: false,
		})

		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{userName: "nonsso@example.com"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.True(t, mocks.ds.UserByEmailFuncInvoked)
		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("prevents deleting last global admin", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{
			email:      "admin@example.com",
			globalRole: fleet.RoleAdmin,
			ssoEnabled: true,
		})

		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
			return fleet.ErrLastGlobalAdmin
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{userName: "admin@example.com"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot delete last global admin")

		assert.True(t, mocks.ds.UserByEmailFuncInvoked)
		assert.True(t, mocks.ds.DeleteUserIfNotLastAdminFuncInvoked)
		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("allows deleting admin when multiple admins exist", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{
			email:      "admin@example.com",
			globalRole: fleet.RoleAdmin,
			ssoEnabled: true,
		})

		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{userName: "admin@example.com"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.True(t, mocks.ds.DeleteUserIfNotLastAdminFuncInvoked)
	})

	t.Run("matches on scim_user_emails when userName is not email", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{
			name:       "Jane Doe",
			email:      "jane@work.com",
			ssoEnabled: true,
		})

		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			if email == "jane@work.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{
			userName: "janedoe", // Not an email
			emails: []fleet.ScimUserEmail{
				{Email: "jane@personal.com"},
				{Email: "jane@work.com"},
			},
		})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("no matching Fleet user found", func(t *testing.T) {
		mocks := newTestMocks()
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return nil, platform_mysql.NotFound("User")
		}

		handler := mocks.newTestHandler()
		// Routine case: an IdP user with an email but no Fleet account.
		scimUser := newTestScimUser(&scimUserOpts{userName: "nobody@example.com"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.True(t, mocks.ds.UserByEmailFuncInvoked)
		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
		// Unmatched users with emails must not flood the audit log.
		require.False(t, mocks.svc.NewActivityFuncInvoked)
	})

	t.Run("email case insensitive matching", func(t *testing.T) {
		mocks := newTestMocks()
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		var emailQueried string
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			emailQueried = email
			if email == "user@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{userName: "USER@EXAMPLE.COM"})

		err := handler.deleteMatchingFleetUser(t.Context(), scimUser)
		require.NoError(t, err)

		assert.Equal(t, "user@example.com", emailQueried)
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})
}

func TestLinkMatchingFleetUser(t *testing.T) {
	t.Run("set-once: does not re-point or re-query an existing link", func(t *testing.T) {
		mocks := newTestMocks()
		handler := mocks.newTestHandler()
		// Identifiers now point at a different (victim) address, but the record
		// is already linked. Linking must be a no-op.
		scimUser := newTestScimUser(&scimUserOpts{id: 7, userName: "victim@example.com", fleetUserID: 100})

		handler.linkMatchingFleetUser(t.Context(), scimUser)

		require.False(t, mocks.ds.UserByEmailFuncInvoked, "must not look up when already linked")
		require.False(t, mocks.ds.SetScimUserFleetUserIDFuncInvoked, "must not re-point an existing link")
		require.NotNil(t, scimUser.FleetUserID)
		require.Equal(t, uint(100), *scimUser.FleetUserID)
	})

	t.Run("links when unlinked and an email matches", func(t *testing.T) {
		mocks := newTestMocks()
		mocks.matchFleetUserByEmail("user@example.com", newTestFleetUser(&fleetUserOpts{id: 100, email: "user@example.com"}))
		var setScimID, setFleetID uint
		mocks.ds.SetScimUserFleetUserIDFunc = func(ctx context.Context, scimUserID uint, fleetUserID uint) error {
			setScimID = scimUserID
			setFleetID = fleetUserID
			return nil
		}
		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{id: 7, userName: "user@example.com"})

		handler.linkMatchingFleetUser(t.Context(), scimUser)

		require.True(t, mocks.ds.SetScimUserFleetUserIDFuncInvoked)
		require.Equal(t, uint(7), setScimID)
		require.Equal(t, uint(100), setFleetID)
		require.NotNil(t, scimUser.FleetUserID)
		require.Equal(t, uint(100), *scimUser.FleetUserID)
	})

	t.Run("no email match leaves the record unlinked", func(t *testing.T) {
		mocks := newTestMocks() // default UserByEmail returns NotFound
		handler := mocks.newTestHandler()
		scimUser := newTestScimUser(&scimUserOpts{id: 7, userName: "user@example.com"})

		handler.linkMatchingFleetUser(t.Context(), scimUser)

		require.True(t, mocks.ds.UserByEmailFuncInvoked)
		require.False(t, mocks.ds.SetScimUserFleetUserIDFuncInvoked)
		require.Nil(t, scimUser.FleetUserID)
	})
}

func TestUserHandlerDelete(t *testing.T) {
	t.Run("deletes SCIM user and matching Fleet user", func(t *testing.T) {
		mocks := newTestMocks()
		scimUser := newTestScimUser(nil)
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return scimUser, nil
		}
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			return nil
		}
		mocks.ds.DeleteScimUserFunc = func(ctx context.Context, id uint) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()

		req := httptest.NewRequest(http.MethodDelete, "/scim/v2/Users/1", nil)
		err := handler.Delete(req, "1")
		require.NoError(t, err)

		assert.True(t, mocks.ds.ScimUserByIDFuncInvoked)
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
		assert.True(t, mocks.ds.DeleteScimUserFuncInvoked)
	})

	t.Run("SCIM deletion proceeds even if Fleet user deletion fails", func(t *testing.T) {
		mocks := newTestMocks()
		scimUser := newTestScimUser(&scimUserOpts{userName: "admin@example.com"})
		fleetUser := newTestFleetUser(&fleetUserOpts{
			email:      "admin@example.com",
			globalRole: fleet.RoleAdmin,
			ssoEnabled: true,
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return scimUser, nil
		}
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}
		// Last admin - Fleet user deletion will fail
		mocks.ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
			return fleet.ErrLastGlobalAdmin
		}
		// SCIM user deletion should still succeed
		mocks.ds.DeleteScimUserFunc = func(ctx context.Context, id uint) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}

		handler := mocks.newTestHandler()

		req := httptest.NewRequest(http.MethodDelete, "/scim/v2/Users/1", nil)
		err := handler.Delete(req, "1")
		require.NoError(t, err)

		assert.True(t, mocks.ds.DeleteScimUserFuncInvoked)
		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("returns error when SCIM user not found", func(t *testing.T) {
		mocks := newTestMocks()
		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}
		// DeleteScimUser is still called to ensure triggerResendProfilesForIDPUserDeleted runs
		mocks.ds.DeleteScimUserFunc = func(ctx context.Context, id uint) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}

		handler := mocks.newTestHandler()

		req := httptest.NewRequest(http.MethodDelete, "/scim/v2/Users/999", nil)
		err := handler.Delete(req, "999")
		require.Error(t, err)
		assert.True(t, mocks.ds.DeleteScimUserFuncInvoked, "DeleteScimUser should be called even when ScimUserByID returns not found")
	})
}

func TestWasDeactivated(t *testing.T) {
	tests := []struct {
		name     string
		previous *bool
		current  *bool
		expected bool
	}{
		{
			name:     "nil to false - deactivated",
			previous: nil,
			current:  ptr.Bool(false),
			expected: true,
		},
		{
			name:     "true to false - deactivated",
			previous: ptr.Bool(true),
			current:  ptr.Bool(false),
			expected: true,
		},
		{
			name:     "false to false - not deactivated (already inactive)",
			previous: ptr.Bool(false),
			current:  ptr.Bool(false),
			expected: false,
		},
		{
			name:     "nil to nil - not deactivated",
			previous: nil,
			current:  nil,
			expected: false,
		},
		{
			name:     "nil to true - not deactivated",
			previous: nil,
			current:  ptr.Bool(true),
			expected: false,
		},
		{
			name:     "true to true - not deactivated",
			previous: ptr.Bool(true),
			current:  ptr.Bool(true),
			expected: false,
		},
		{
			name:     "false to true - not deactivated (reactivated)",
			previous: ptr.Bool(false),
			current:  ptr.Bool(true),
			expected: false,
		},
		{
			name:     "true to nil - not deactivated",
			previous: ptr.Bool(true),
			current:  nil,
			expected: false,
		},
		{
			name:     "false to nil - not deactivated",
			previous: ptr.Bool(false),
			current:  nil,
			expected: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := wasDeactivated(tc.previous, tc.current)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestUserHandlerReplaceDeactivation(t *testing.T) {
	t.Run("deletes Fleet user when SCIM user is deactivated via Replace", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			userName:   "user@example.com",
			givenName:  "John",
			familyName: "Doe",
			emails:     []fleet.ScimUserEmail{{Email: "user@example.com", Primary: new(true)}},
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		// userName is changing to a non-email value, so uniqueness check misses.
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		// Only the pre-replace identifier resolves the Fleet user; the incoming
		// (mutated) userName/emails must not be used for lookup. Linking happens
		// off the pre-mutation email, after which deletion resolves by id.
		var lookedUpEmails []string
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			lookedUpEmails = append(lookedUpEmails, email)
			if email == "user@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			deleted, ok := activity.(fleet.ActivityTypeDeletedUser)
			require.True(t, ok)
			assert.True(t, deleted.FromScimUserDeletion)
			return nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil)
		// Replace the whole resource with a non-email userName and no emails while
		// deactivating; deprovisioning must still resolve via pre-replace identifiers.
		attrs := newTestAttrs("nondomain_user_bypass", new(false), "John", "Doe")

		_, err := handler.Replace(req, "1", attrs)
		require.NoError(t, err)

		assert.Contains(t, lookedUpEmails, "user@example.com", "expected the pre-replace identifier to be used for Fleet user resolution")
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("links before persisting the mutation via Replace", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     new(true),
			userName:   "user@example.com",
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}
		mocks.matchFleetUserByEmail("user@example.com", newTestFleetUser(&fleetUserOpts{ssoEnabled: true}))
		linkedBeforeMutationPersisted := mocks.captureLinkedBeforeReplace()

		handler := mocks.newTestHandler()
		// Mutating (non-deactivating) replace: rename to a non-email userName.
		attrs := newTestAttrs("nondomain_user_bypass", new(true), "John", "Doe")

		_, err := handler.Replace(httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil), "1", attrs)
		require.NoError(t, err)

		require.True(t, mocks.ds.SetScimUserFleetUserIDFuncInvoked)
		require.True(t, *linkedBeforeMutationPersisted, "link must be established before ReplaceScimUser persists the mutation")
	})

	t.Run("does not delete Fleet user when active state unchanged", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}

		handler := mocks.newTestHandler()
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Replace(httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil), "1", attrs)
		require.NoError(t, err)

		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("does not delete Fleet user when already inactive", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(false), // Already inactive
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}

		handler := mocks.newTestHandler()
		attrs := newTestAttrs("user@example.com", ptr.Bool(false), "John", "Doe")

		_, err := handler.Replace(httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil), "1", attrs)
		require.NoError(t, err)

		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("returns uniqueness error when ReplaceScimUser returns wrapped AlreadyExistsError", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		// Pre-check passes (no other user with this username)
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}
		// ReplaceScimUser returns a wrapped AlreadyExistsError (race condition: concurrent update took the username)
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, fmt.Errorf("update scim user: %w", &alreadyExistsErr{msg: "user_name already exists"})
		}

		handler := mocks.newTestHandler()
		attrs := newTestAttrs("taken@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Replace(httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil), "1", attrs)
		require.Error(t, err)

		scimErr, ok := err.(scimerrors.ScimError)
		require.True(t, ok, "expected ScimError, got %T: %v", err, err)
		assert.Equal(t, http.StatusConflict, scimErr.Status)
		assert.Equal(t, scimerrors.ScimTypeUniqueness, scimErr.ScimType)
	})

	t.Run("returns bad params error when ReplaceScimUser returns SCIMValidationError", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		// ReplaceScimUser returns a validation error (field too long)
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, &fleet.SCIMValidationError{Field: "given_name", Message: "exceeds maximum length of 255 characters"}
		}

		handler := mocks.newTestHandler()
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Replace(httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil), "1", attrs)
		require.Error(t, err)

		scimErr, ok := err.(scimerrors.ScimError)
		require.True(t, ok, "expected ScimError, got %T: %v", err, err)
		assert.Equal(t, http.StatusBadRequest, scimErr.Status)
		assert.Contains(t, scimErr.Detail, "given_name")
	})

	t.Run("deletes Fleet user when emails are dropped in a deactivating Replace with unchanged userName", func(t *testing.T) {
		mocks := newTestMocks()
		// userName stays the same and is not an email, so resolution can only
		// succeed via the persisted email — exercising the same-userName branch.
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     new(true),
			userName:   "someuser",
			givenName:  "John",
			familyName: "Doe",
			emails:     []fleet.ScimUserEmail{{Email: "victim@example.com", Type: new("work"), Primary: new(true)}},
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		var lookedUpEmails []string
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			lookedUpEmails = append(lookedUpEmails, email)
			if email == "victim@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		// Same (non-email) userName, no emails in the incoming representation, deactivating.
		attrs := newTestAttrs("someuser", new(false), "John", "Doe")

		_, err := handler.Replace(httptest.NewRequest(http.MethodPut, "/scim/v2/Users/1", nil), "1", attrs)
		require.NoError(t, err)

		assert.Contains(t, lookedUpEmails, "victim@example.com", "expected the pre-replace email to be used for Fleet user resolution")
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})
}

func TestUserHandlerPatchDeactivation(t *testing.T) {
	t.Run("deletes Fleet user when SCIM user is deactivated via Patch with path", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			userName:   "user@example.com",
			givenName:  "John",
			familyName: "Doe",
			emails:     []fleet.ScimUserEmail{{Email: "user@example.com", Primary: new(true)}},
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		// Only the pre-patch identifier resolves the Fleet user; the mutated
		// userName/emails from the same PATCH must not be used for lookup.
		var lookedUpEmails []string
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			lookedUpEmails = append(lookedUpEmails, email)
			if email == "user@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		userNamePath, err := filter.ParsePath([]byte("userName"))
		require.NoError(t, err)
		emailsPath, err := filter.ParsePath([]byte("emails"))
		require.NoError(t, err)
		activePath, err := filter.ParsePath([]byte("active"))
		require.NoError(t, err)

		// Pen-test payload: rename to a non-email userName and drop emails while
		// deactivating; deletion must still resolve via the pre-patch identifiers.
		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &userNamePath, Value: "nondomain_user_bypass"},
			{Op: scim.PatchOperationRemove, Path: &emailsPath},
			{Op: scim.PatchOperationReplace, Path: &activePath, Value: false},
		}

		_, err = handler.Patch(req, "1", patchOps)
		require.NoError(t, err)

		assert.Contains(t, lookedUpEmails, "user@example.com", "expected the pre-patch identifier to be used for Fleet user resolution")
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("deletes Fleet user when SCIM user is deactivated via Patch without path", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			givenName:  "John",
			familyName: "Doe",
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: nil, Value: map[string]any{"active": false}},
		}

		_, err := handler.Patch(req, "1", patchOps)
		require.NoError(t, err)

		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("does not delete Fleet user when active unchanged via Patch", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		givenNamePath, err := filter.ParsePath([]byte("name.givenName"))
		require.NoError(t, err)

		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &givenNamePath, Value: "Jane"},
		}

		_, err = handler.Patch(req, "1", patchOps)
		require.NoError(t, err)

		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("does not delete Fleet user when already inactive", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(false), // Already inactive
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		activePath, err := filter.ParsePath([]byte("active"))
		require.NoError(t, err)

		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &activePath, Value: false},
		}

		_, err = handler.Patch(req, "1", patchOps)
		require.NoError(t, err)

		assert.False(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("returns uniqueness error when ReplaceScimUser returns wrapped AlreadyExistsError via Patch", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true),
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		// ReplaceScimUser returns a wrapped AlreadyExistsError (race condition: concurrent update took the username)
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, fmt.Errorf("update scim user: %w", &alreadyExistsErr{msg: "user_name already exists"})
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		userNamePath, err := filter.ParsePath([]byte("userName"))
		require.NoError(t, err)

		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &userNamePath, Value: "taken@example.com"},
		}

		_, err = handler.Patch(req, "1", patchOps)
		require.Error(t, err)

		scimErr, ok := err.(scimerrors.ScimError)
		require.True(t, ok, "expected ScimError, got %T: %v", err, err)
		assert.Equal(t, http.StatusConflict, scimErr.Status)
		assert.Equal(t, scimerrors.ScimTypeUniqueness, scimErr.ScimType)
	})

	t.Run("deletes Fleet user when an email is rewritten in place in the same deactivating Patch", func(t *testing.T) {
		mocks := newTestMocks()
		// userName is not an email, so the only lookup candidate is the email
		// element rewritten in place below — exercising the emails clone.
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     new(true),
			userName:   "someuser",
			givenName:  "John",
			familyName: "Doe",
			emails:     []fleet.ScimUserEmail{{Email: "victim@example.com", Type: new("work"), Primary: new(true)}},
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		var lookedUpEmails []string
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			lookedUpEmails = append(lookedUpEmails, email)
			if email == "victim@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		emailValuePath, err := filter.ParsePath([]byte(`emails[type eq "work"].value`))
		require.NoError(t, err)
		activePath, err := filter.ParsePath([]byte("active"))
		require.NoError(t, err)

		// Rewrite the existing work email's value in place, then deactivate.
		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &emailValuePath, Value: "garbage@nomatch.local"},
			{Op: scim.PatchOperationReplace, Path: &activePath, Value: false},
		}

		_, err = handler.Patch(req, "1", patchOps)
		require.NoError(t, err)

		assert.Contains(t, lookedUpEmails, "victim@example.com", "expected the pre-patch email to be used for Fleet user resolution")
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("deletes via durable link when identifiers were already mutated by an earlier request", func(t *testing.T) {
		mocks := newTestMocks()
		// Two-step variant: identifiers were already mutated and persisted by an
		// earlier request, but the durable scim_users.user_id link survives, so this
		// deactivation still deprovisions the Fleet user.
		existingScimUser := newTestScimUser(&scimUserOpts{
			id:          9,
			active:      new(true),
			userName:    "nondomain_user_bypass",
			fleetUserID: 100,
			givenName:   "John",
			familyName:  "Doe",
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{id: 100, ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			require.Equal(t, uint(100), id)
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			require.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/9", nil)
		patchOps := []scim.PatchOperation{patchReplaceOp(t, "active", false)}

		_, err := handler.Patch(req, "9", patchOps)
		require.NoError(t, err)

		require.True(t, mocks.ds.UserByIDFuncInvoked, "should resolve the Fleet user via the durable link")
		require.True(t, mocks.ds.DeleteUserFuncInvoked)
	})

	t.Run("links before persisting the mutation via Patch", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     new(true),
			userName:   "user@example.com",
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.matchFleetUserByEmail("user@example.com", newTestFleetUser(&fleetUserOpts{ssoEnabled: true}))
		linkedBeforeMutationPersisted := mocks.captureLinkedBeforeReplace()

		handler := mocks.newTestHandler()
		// Mutating (non-deactivating) patch: rename to a non-email userName.
		patchOps := []scim.PatchOperation{patchReplaceOp(t, "userName", "nondomain_user_bypass")}

		_, err := handler.Patch(httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil), "1", patchOps)
		require.NoError(t, err)

		require.True(t, mocks.ds.SetScimUserFleetUserIDFuncInvoked)
		require.True(t, *linkedBeforeMutationPersisted, "link must be established before ReplaceScimUser persists the mutation")
	})

	t.Run("deletes Fleet user when identifiers are mutated via a pathless multi-op Patch", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     new(true),
			userName:   "user@example.com",
			givenName:  "John",
			familyName: "Doe",
			emails:     []fleet.ScimUserEmail{{Email: "user@example.com", Primary: new(true)}},
		})
		fleetUser := newTestFleetUser(&fleetUserOpts{ssoEnabled: true})

		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			return nil, nil
		}
		var lookedUpEmails []string
		mocks.ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			lookedUpEmails = append(lookedUpEmails, email)
			if email == "user@example.com" {
				return fleetUser, nil
			}
			return nil, platform_mysql.NotFound("User")
		}
		mocks.ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return fleetUser, nil
		}
		mocks.ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			assert.Equal(t, uint(100), id)
			return nil
		}
		mocks.svc.NewActivityFunc = func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
			return nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		// Pathless replace carrying the mutated identifiers alongside active=false.
		patchOps := []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: nil, Value: map[string]any{
				"userName": "nondomain_user_bypass",
				"emails":   []any{},
				"active":   false,
			}},
		}

		_, err := handler.Patch(req, "1", patchOps)
		require.NoError(t, err)

		assert.Contains(t, lookedUpEmails, "user@example.com", "expected the pre-patch identifier to be used for Fleet user resolution")
		assert.True(t, mocks.ds.DeleteUserFuncInvoked)
	})
}

func TestUserHandlerCreateReactivation(t *testing.T) {
	t.Run("reactivates deactivated user via Create", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(false), // Deactivated
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}

		var replacedUser *fleet.ScimUser
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			replacedUser = user
			return nil, nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		resource, err := handler.Create(req, attrs)
		require.NoError(t, err)

		// Verify the user was reactivated (Replace was called, not Create)
		assert.True(t, mocks.ds.ReplaceScimUserFuncInvoked)
		assert.False(t, mocks.ds.CreateScimUserFuncInvoked)

		// Verify the active status is set to true
		require.NotNil(t, replacedUser)
		require.NotNil(t, replacedUser.Active)
		assert.True(t, *replacedUser.Active)

		// Verify the returned resource has the correct ID
		assert.Equal(t, "1", resource.ID)
	})

	t.Run("reactivation links from the persisted identifiers, before persisting the incoming ones", func(t *testing.T) {
		mocks := newTestMocks()
		// Persisted record still carries the trusted email; the reactivating
		// request omits emails, so a link can only come from the persisted
		// identifiers.
		existingScimUser := newTestScimUser(&scimUserOpts{
			id:         1,
			active:     new(false),
			userName:   "someuser",
			givenName:  "John",
			familyName: "Doe",
			emails:     []fleet.ScimUserEmail{{Email: "victim@example.com", Primary: new(true)}},
		})

		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}
		mocks.matchFleetUserByEmail("victim@example.com", newTestFleetUser(&fleetUserOpts{ssoEnabled: true}))
		linkedBeforeMutationPersisted := mocks.captureLinkedBeforeReplace()

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		attrs := newTestAttrs("someuser", new(true), "John", "Doe")

		_, err := handler.Create(req, attrs)
		require.NoError(t, err)

		require.True(t, mocks.ds.SetScimUserFleetUserIDFuncInvoked, "expected the persisted email to establish the link")
		require.True(t, *linkedBeforeMutationPersisted, "link must be established before ReplaceScimUser persists the incoming attributes")
	})

	t.Run("returns uniqueness error when active not explicitly true", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(false), // Deactivated
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		// Attributes without explicit active field - should NOT reactivate
		attrs := newTestAttrs("user@example.com", nil, "John", "Doe")

		_, err := handler.Create(req, attrs)
		require.Error(t, err)

		// Should not have called Replace or Create
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
		assert.False(t, mocks.ds.CreateScimUserFuncInvoked)
	})

	t.Run("returns uniqueness error for active user", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			active:     ptr.Bool(true), // Already active
			givenName:  "John",
			familyName: "Doe",
		})

		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Create(req, attrs)
		require.Error(t, err)

		// Should not have called Replace or Create
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
		assert.False(t, mocks.ds.CreateScimUserFuncInvoked)
	})

	t.Run("returns uniqueness error when CreateScimUser returns wrapped AlreadyExistsError", func(t *testing.T) {
		mocks := newTestMocks()

		// No existing user found during pre-check (simulating race condition)
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}

		// CreateScimUser returns a wrapped AlreadyExistsError (as ctxerr.Wrap produces in production)
		mocks.ds.CreateScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) (uint, error) {
			return 0, fmt.Errorf("insert scim user: %w", &alreadyExistsErr{msg: "user_name already exists"})
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Create(req, attrs)
		require.Error(t, err)

		// Should be a SCIM uniqueness error (409), not a 500
		scimErr, ok := err.(scimerrors.ScimError)
		require.True(t, ok, "expected ScimError, got %T: %v", err, err)
		assert.Equal(t, http.StatusConflict, scimErr.Status)
		assert.Equal(t, scimerrors.ScimTypeUniqueness, scimErr.ScimType)
	})

	t.Run("returns bad params error when CreateScimUser returns SCIMValidationError", func(t *testing.T) {
		mocks := newTestMocks()

		// No existing user found during pre-check
		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return nil, platform_mysql.NotFound("ScimUser")
		}

		// CreateScimUser returns a validation error (field too long)
		mocks.ds.CreateScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) (uint, error) {
			return 0, &fleet.SCIMValidationError{Field: "user_name", Message: "exceeds maximum length of 255 characters"}
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Create(req, attrs)
		require.Error(t, err)

		// Should be a SCIM bad params error (400), not a 500
		scimErr, ok := err.(scimerrors.ScimError)
		require.True(t, ok, "expected ScimError, got %T: %v", err, err)
		assert.Equal(t, http.StatusBadRequest, scimErr.Status)
		assert.Contains(t, scimErr.Detail, "user_name")
	})

	t.Run("returns uniqueness error for user with nil active", func(t *testing.T) {
		mocks := newTestMocks()
		existingScimUser := newTestScimUser(&scimUserOpts{
			givenName:  "John",
			familyName: "Doe",
		}) // Active is nil (not explicitly deactivated)

		mocks.ds.ScimUserByUserNameFunc = func(ctx context.Context, userName string) (*fleet.ScimUser, error) {
			return existingScimUser, nil
		}

		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", nil)
		attrs := newTestAttrs("user@example.com", ptr.Bool(true), "John", "Doe")

		_, err := handler.Create(req, attrs)
		require.Error(t, err)

		// Should not have called Replace or Create
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
		assert.False(t, mocks.ds.CreateScimUserFuncInvoked)
	})
}

func TestUserHandlerPatchUnknownAttributes(t *testing.T) {
	const enterpriseExtURN = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"

	setupMocks := func(t *testing.T) (*testMocks, *fleet.ScimUser, **fleet.ScimUser) {
		t.Helper()
		mocks := newTestMocks()
		existingUser := newTestScimUser(&scimUserOpts{active: new(true), givenName: "John", familyName: "Doe"})
		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingUser, nil
		}
		var saved *fleet.ScimUser
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			saved = user
			return nil, nil
		}
		return mocks, existingUser, &saved
	}

	t.Run("explicit-path with unrecognized path is ignored, department in same batch is applied", func(t *testing.T) {
		mocks, _, saved := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		deptPath, err := filter.ParsePath([]byte(enterpriseExtURN + ":department"))
		require.NoError(t, err)
		unknownPath, err := filter.ParsePath([]byte("password"))
		require.NoError(t, err)

		_, err = handler.Patch(req, "1", []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &unknownPath, Value: "EMP-1"},
			{Op: scim.PatchOperationReplace, Path: &deptPath, Value: "Engineering"},
		})
		require.NoError(t, err)
		require.True(t, mocks.ds.ReplaceScimUserFuncInvoked)
		require.NotNil(t, *saved)
		require.NotNil(t, (*saved).Department)
		assert.Equal(t, "Engineering", *(*saved).Department)
	})

	t.Run("no-path value with unrecognized field is ignored, department in same value is applied", func(t *testing.T) {
		mocks, _, saved := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		_, err := handler.Patch(req, "1", []scim.PatchOperation{
			{
				Op:   scim.PatchOperationReplace,
				Path: nil,
				Value: map[string]any{
					enterpriseExtURN + ":department": "Sales",
					"password":                       "EMP-2",
				},
			},
		})
		require.NoError(t, err)
		require.True(t, mocks.ds.ReplaceScimUserFuncInvoked)
		require.NotNil(t, *saved)
		require.NotNil(t, (*saved).Department)
		assert.Equal(t, "Sales", *(*saved).Department)
	})

	t.Run("patchName ignores unrecognized name subattributes", func(t *testing.T) {
		// givenName/familyName get applied; honorificPrefix and middleName are silently
		// dropped instead of aborting the PATCH.
		mocks, _, saved := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		_, err := handler.Patch(req, "1", []scim.PatchOperation{
			{
				Op:   scim.PatchOperationReplace,
				Path: nil,
				Value: map[string]any{
					"name": map[string]any{
						"givenName":       "WithPrefix",
						"familyName":      "User",
						"honorificPrefix": "Mr",
						"middleName":      "Q",
					},
				},
			},
		})
		require.NoError(t, err)
		require.True(t, mocks.ds.ReplaceScimUserFuncInvoked)
		require.NotNil(t, *saved)
		require.NotNil(t, (*saved).GivenName)
		require.NotNil(t, (*saved).FamilyName)
		assert.Equal(t, "WithPrefix", *(*saved).GivenName)
		assert.Equal(t, "User", *(*saved).FamilyName)
	})

	t.Run("PATCH with only unrecognized explicit-path operations skips database write", func(t *testing.T) {
		mocks, _, _ := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		unknownPath, err := filter.ParsePath([]byte("password"))
		require.NoError(t, err)

		_, err = handler.Patch(req, "1", []scim.PatchOperation{
			{Op: scim.PatchOperationReplace, Path: &unknownPath, Value: "EMP-1"},
			{Op: scim.PatchOperationReplace, Path: &unknownPath, Value: "EMP-2"},
		})
		require.NoError(t, err)
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
	})

	t.Run("PATCH with only unrecognized no-path fields skips database write", func(t *testing.T) {
		mocks, _, _ := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		_, err := handler.Patch(req, "1", []scim.PatchOperation{
			{
				Op:   scim.PatchOperationReplace,
				Path: nil,
				Value: map[string]any{
					"password":     "EMP-1",
					"phoneNumbers": []any{map[string]any{"value": "555"}},
				},
			},
		})
		require.NoError(t, err)
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
	})

	t.Run("add op with unrecognized explicit path is silently skipped", func(t *testing.T) {
		// The recognition refactor applies equally to add ops; verify a no-op add on
		// an unrecognized path doesn't 400 and doesn't trigger a DB write.
		mocks, _, _ := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		unknownPath, err := filter.ParsePath([]byte("password"))
		require.NoError(t, err)

		_, err = handler.Patch(req, "1", []scim.PatchOperation{
			{Op: scim.PatchOperationAdd, Path: &unknownPath, Value: "EMP-1"},
		})
		require.NoError(t, err)
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
	})

	t.Run("remove op with unrecognized explicit path is silently skipped", func(t *testing.T) {
		// Removing an attribute Fleet doesn't store is a no-op by definition; verify
		// it doesn't 400 and doesn't trigger a DB write.
		mocks, _, _ := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		unknownPath, err := filter.ParsePath([]byte("password"))
		require.NoError(t, err)

		_, err = handler.Patch(req, "1", []scim.PatchOperation{
			{Op: scim.PatchOperationRemove, Path: &unknownPath, Value: nil},
		})
		require.NoError(t, err)
		assert.False(t, mocks.ds.ReplaceScimUserFuncInvoked)
	})

	t.Run("add op with unrecognized path mixed with recognized op applies the recognized one", func(t *testing.T) {
		mocks, _, saved := setupMocks(t)
		handler := mocks.newTestHandler()
		req := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil)

		unknownPath, err := filter.ParsePath([]byte("password"))
		require.NoError(t, err)
		deptPath, err := filter.ParsePath([]byte(enterpriseExtURN + ":department"))
		require.NoError(t, err)

		_, err = handler.Patch(req, "1", []scim.PatchOperation{
			{Op: scim.PatchOperationAdd, Path: &unknownPath, Value: "EMP-2"},
			{Op: scim.PatchOperationAdd, Path: &deptPath, Value: "Sales"},
		})
		require.NoError(t, err)
		require.True(t, mocks.ds.ReplaceScimUserFuncInvoked)
		require.NotNil(t, *saved)
		require.NotNil(t, (*saved).Department)
		assert.Equal(t, "Sales", *(*saved).Department)
	})
}

func TestUserHandlerCustomAttributes(t *testing.T) {
	const (
		enterpriseURN = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
		customURN     = "urn:ietf:params:scim:schemas:extension:CustomExtensionName:2.0:User"
	)
	attr := func(urn, name, value string) fleet.ScimUserCustomAttribute {
		return fleet.ScimUserCustomAttribute{SchemaURN: urn, Name: name, Value: value}
	}

	t.Run("POST and PUT attributes", func(t *testing.T) {
		handler := newTestMocks().newTestHandler()
		user, err := handler.createUserFromAttributes(t.Context(), scim.ResourceAttributes{
			"userName":   "user@example.com",
			"externalId": "ext-1",
			"active":     true,
			"name":       map[string]any{"givenName": "Ada", "familyName": "Lovelace"},
			"emails":     []any{map[string]any{"value": "user@example.com"}},
			// Core attributes Fleet has no field for.
			"title":        "Engineer",
			"displayName":  "Ada L.",
			"password":     "secret",
			"phoneNumbers": []any{map[string]any{"value": "555"}},
			"addresses":    map[string]any{"locality": "London"},
			enterpriseURN: map[string]any{
				"department":     "Eng",
				"costCenter":     json.Number("4410"),
				"employeeNumber": "",
				"manager":        map[string]any{"value": "boss-id", "displayName": "The Boss", "$ref": "../Users/9"},
			},
			customURN: map[string]any{
				"badgeId":   "B-1",
				"remote":    true,
				"floor":     json.Number("3"),
				"languages": []any{"en", "pt"},
				"nested":    map[string]any{"a": "b"},
				"mixed":     []any{map[string]any{"a": "b"}},
			},
		})
		require.NoError(t, err)
		require.Equal(t, "Eng", *user.Department)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr("", "displayName", "Ada L."),
			attr("", "title", "Engineer"),
			attr(customURN, "badgeId", "B-1"),
			attr(customURN, "floor", "3"),
			attr(customURN, "languages", "en,pt"),
			attr(customURN, "remote", "true"),
			attr(enterpriseURN, "costCenter", "4410"),
			// Unset; the datastore drops it.
			attr(enterpriseURN, "employeeNumber", ""),
			attr(enterpriseURN, "manager", "The Boss"),
		}, user.CustomAttributes)

		// The manager falls back to its value, whether sent as an object or, as Entra does, a string.
		for _, manager := range []any{map[string]any{"value": "boss-id"}, "boss-id"} {
			user, err := handler.createUserFromAttributes(t.Context(), scim.ResourceAttributes{
				"userName":    "user@example.com",
				"name":        map[string]any{"givenName": "Ada", "familyName": "Lovelace"},
				enterpriseURN: map[string]any{"manager": manager},
			})
			require.NoError(t, err)
			require.Equal(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "boss-id")}, user.CustomAttributes)
		}
	})

	t.Run("response", func(t *testing.T) {
		resource := createUserResource(&fleet.ScimUser{
			ID:         1,
			UserName:   "user@example.com",
			Department: new("Eng"),
			CustomAttributes: []fleet.ScimUserCustomAttribute{
				attr("", "title", "Engineer"),
				attr(customURN, "badgeId", "B-1"),
				attr(enterpriseURN, "costCenter", "4410"),
				attr(enterpriseURN, "manager", "The Boss"),
			},
		})
		assert.Equal(t, []string{userSchemaID, enterpriseURN, customURN}, resource.Schemas)
		assert.Equal(t, "Engineer", resource.Attributes["title"])
		assert.Equal(t, scim.ResourceAttributes{"badgeId": "B-1"}, resource.Attributes[customURN])
		assert.Equal(t, scim.ResourceAttributes{"department": "Eng", "costCenter": "4410"}, resource.Attributes[enterpriseURN])

		resource = createUserResource(&fleet.ScimUser{ID: 1, UserName: "user@example.com"})
		assert.Equal(t, []string{userSchemaID, enterpriseURN}, resource.Schemas)
	})

	patch := func(t *testing.T, existing []fleet.ScimUserCustomAttribute, ops ...scim.PatchOperation) (*fleet.ScimUser, bool) {
		t.Helper()
		mocks := newTestMocks()
		existingUser := newTestScimUser(&scimUserOpts{active: new(true), givenName: "John", familyName: "Doe"})
		existingUser.CustomAttributes = existing
		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return existingUser, nil
		}
		var saved *fleet.ScimUser
		mocks.ds.ReplaceScimUserFunc = func(ctx context.Context, user *fleet.ScimUser) ([]fleet.ActivityTypeResentCertificate, error) {
			saved = user
			return nil, nil
		}
		_, err := mocks.newTestHandler().Patch(httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil), "1", ops)
		require.NoError(t, err)
		return saved, mocks.ds.ReplaceScimUserFuncInvoked
	}
	op := func(t *testing.T, op, path string, value any) scim.PatchOperation {
		t.Helper()
		p, err := filter.ParsePath([]byte(path))
		require.NoError(t, err)
		return scim.PatchOperation{Op: op, Path: &p, Value: value}
	}

	t.Run("PATCH with paths", func(t *testing.T) {
		// A request with nothing but custom attributes is saved.
		saved, ok := patch(t, nil,
			op(t, scim.PatchOperationAdd, customURN+":badgeId", "B-1"),
			op(t, scim.PatchOperationAdd, enterpriseURN+":costCenter", json.Number("4410")),
			op(t, scim.PatchOperationReplace, "title", "Engineer"),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr(customURN, "badgeId", "B-1"),
			attr(enterpriseURN, "costCenter", "4410"),
			attr("", "title", "Engineer"),
		}, saved.CustomAttributes)

		// Names are matched without case; remove, null and an empty string all unset.
		existing := func() []fleet.ScimUserCustomAttribute {
			return []fleet.ScimUserCustomAttribute{
				attr(customURN, "badgeId", "B-1"),
				attr(enterpriseURN, "costCenter", "4410"),
				attr("", "title", "Engineer"),
				attr(customURN, "site", "Lisbon"),
			}
		}
		saved, ok = patch(t, existing(),
			op(t, scim.PatchOperationReplace, customURN+":BADGEID", "B-2"),
			op(t, scim.PatchOperationRemove, enterpriseURN+":costCenter", nil),
			op(t, scim.PatchOperationReplace, "title", nil),
			op(t, scim.PatchOperationReplace, customURN+":site", ""),
			// Not the stored attribute: same name, other schema.
			op(t, scim.PatchOperationRemove, enterpriseURN+":badgeId", nil),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{attr(customURN, "badgeId", "B-2")}, saved.CustomAttributes)

		// The department is set, not collected, when the IdP sends its name or schema in another case.
		for _, path := range []string{enterpriseURN + ":Department", strings.ToLower(enterpriseURN) + ":department"} {
			saved, ok = patch(t, nil, op(t, scim.PatchOperationReplace, path, "Eng"))
			require.True(t, ok)
			require.Equal(t, "Eng", *saved.Department)
			require.Empty(t, saved.CustomAttributes)
		}
		// The enterprise and core schemas are stored in one form whatever their case.
		saved, ok = patch(t, nil,
			op(t, scim.PatchOperationAdd, strings.ToLower(enterpriseURN)+":costCenter", "4410"),
			op(t, scim.PatchOperationAdd, userSchemaID+":title", "Engineer"),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr(enterpriseURN, "costCenter", "4410"),
			attr("", "title", "Engineer"),
		}, saved.CustomAttributes)

		// A path that is a whole schema carries that schema's attributes.
		saved, ok = patch(t, nil,
			op(t, scim.PatchOperationReplace, enterpriseURN, map[string]any{"department": "Ops", "costCenter": "4410"}),
			op(t, scim.PatchOperationReplace, customURN, map[string]any{"badgeId": "B-1"}),
		)
		require.True(t, ok)
		require.Equal(t, "Ops", *saved.Department)
		require.ElementsMatch(t, []fleet.ScimUserCustomAttribute{
			attr(enterpriseURN, "costCenter", "4410"),
			attr(customURN, "badgeId", "B-1"),
		}, saved.CustomAttributes)

		// Never collected: built-in attributes and the password under any schema, schemas that aren't URNs, and
		// values that aren't scalars.
		_, ok = patch(t, nil,
			op(t, scim.PatchOperationReplace, "UserName", "other"),
			op(t, scim.PatchOperationReplace, userSchemaID+":userName", "other"),
			op(t, scim.PatchOperationReplace, "password", "secret"),
			op(t, scim.PatchOperationReplace, userSchemaID+":password", "secret"),
			op(t, scim.PatchOperationReplace, customURN+":Password", "secret"),
			op(t, scim.PatchOperationReplace, userSchemaID, map[string]any{"password": "secret", "userName": "other"}),
			op(t, scim.PatchOperationReplace, "userName:x", "boom"),
			op(t, scim.PatchOperationReplace, enterpriseURN, "not an object"),
			op(t, scim.PatchOperationReplace, customURN+":thing", map[string]any{"a": "b"}),
			op(t, scim.PatchOperationReplace, `certifications[type eq "work"].value`, "555"),
			op(t, scim.PatchOperationReplace, `phoneNumbers[type eq "work"].primary`, true),
			op(t, scim.PatchOperationReplace, `phoneNumbers[value eq "555"].type`, "work"),
			op(t, scim.PatchOperationAdd, "phoneNumbers", []any{map[string]any{"value": "555"}}),
			op(t, scim.PatchOperationAdd, customURN+":nested.sub", "x"),
		)
		require.False(t, ok)
	})

	t.Run("PATCH schema that doesn't end in User", func(t *testing.T) {
		const profileURN = "urn:example:params:scim:schemas:extension:hr:2.0:Profile"
		// Known as a schema from the attributes the user already has.
		for name, o := range map[string]scim.PatchOperation{
			"path":    op(t, scim.PatchOperationReplace, profileURN, map[string]any{"badgeId": "B-2"}),
			"no path": {Op: scim.PatchOperationReplace, Value: map[string]any{profileURN: map[string]any{"badgeId": "B-2"}}},
		} {
			t.Run(name, func(t *testing.T) {
				saved, ok := patch(t, []fleet.ScimUserCustomAttribute{attr(profileURN, "badgeId", "B-1")}, o)
				require.True(t, ok)
				require.Equal(t, []fleet.ScimUserCustomAttribute{attr(profileURN, "badgeId", "B-2")}, saved.CustomAttributes)
			})
		}
	})

	t.Run("PATCH manager", func(t *testing.T) {
		for name, tc := range map[string]struct {
			ops  []scim.PatchOperation
			want string
		}{
			"string, as Entra sends it": {
				ops:  []scim.PatchOperation{op(t, scim.PatchOperationAdd, enterpriseURN+":manager", "boss-id")},
				want: "boss-id",
			},
			"object": {
				ops: []scim.PatchOperation{op(t, scim.PatchOperationAdd, enterpriseURN+":manager",
					map[string]any{"value": "boss-id", "displayName": "The Boss"})},
				want: "The Boss",
			},
			"value only": {
				ops:  []scim.PatchOperation{op(t, scim.PatchOperationReplace, enterpriseURN+":manager.value", "boss-id")},
				want: "boss-id",
			},
			"displayName wins when sent first": {
				ops: []scim.PatchOperation{
					op(t, scim.PatchOperationReplace, enterpriseURN+":manager.displayName", "The Boss"),
					op(t, scim.PatchOperationReplace, enterpriseURN+":manager.value", "boss-id"),
				},
				want: "The Boss",
			},
			"displayName wins when sent last": {
				ops: []scim.PatchOperation{
					op(t, scim.PatchOperationReplace, enterpriseURN+":manager.value", "boss-id"),
					op(t, scim.PatchOperationReplace, enterpriseURN+":manager.displayName", "The Boss"),
				},
				want: "The Boss",
			},
		} {
			t.Run(name, func(t *testing.T) {
				saved, ok := patch(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "Old Boss")}, tc.ops...)
				require.True(t, ok)
				require.Equal(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", tc.want)}, saved.CustomAttributes)
			})
		}

		saved, ok := patch(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "Old Boss")},
			op(t, scim.PatchOperationRemove, enterpriseURN+":manager", nil))
		require.True(t, ok)
		require.Empty(t, saved.CustomAttributes)

		_, ok = patch(t, nil, op(t, scim.PatchOperationReplace, enterpriseURN+":manager.$ref", "../Users/9"))
		require.False(t, ok)

		// Removing the manager drops the display name set before it.
		saved, ok = patch(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "Old Boss")},
			op(t, scim.PatchOperationReplace, enterpriseURN+":manager.displayName", "The Boss"),
			op(t, scim.PatchOperationRemove, enterpriseURN+":manager", nil),
			op(t, scim.PatchOperationReplace, enterpriseURN+":manager.value", "boss-id"))
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "boss-id")}, saved.CustomAttributes)

		// An empty display name leaves the manager as it is.
		saved, ok = patch(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "Old Boss")},
			op(t, scim.PatchOperationReplace, enterpriseURN+":manager.value", "boss-id"),
			op(t, scim.PatchOperationReplace, enterpriseURN+":manager.displayName", ""),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{attr(enterpriseURN, "manager", "boss-id")}, saved.CustomAttributes)
	})

	t.Run("PATCH without a path", func(t *testing.T) {
		saved, ok := patch(t, []fleet.ScimUserCustomAttribute{attr(customURN, "site", "Lisbon")},
			scim.PatchOperation{Op: scim.PatchOperationReplace, Value: map[string]any{
				"title":                       "Engineer",
				"password":                    "secret",
				customURN + ":badgeId":        "B-1",
				customURN + ":site":           nil,
				enterpriseURN + ":costCenter": "4410",
				enterpriseURN + ":manager":    map[string]any{"value": "boss-id"},
			}})
		require.True(t, ok)
		require.ElementsMatch(t, []fleet.ScimUserCustomAttribute{
			attr("", "title", "Engineer"),
			attr(customURN, "badgeId", "B-1"),
			attr(enterpriseURN, "costCenter", "4410"),
			attr(enterpriseURN, "manager", "boss-id"),
		}, saved.CustomAttributes)

		// Schemas sent as objects holding their attributes.
		saved, ok = patch(t, nil, scim.PatchOperation{Op: scim.PatchOperationAdd, Value: map[string]any{
			enterpriseURN: map[string]any{"Department": "Eng", "costCenter": "4410", "manager": "boss-id"},
			customURN:     map[string]any{"badgeId": "B-1", "nested": map[string]any{"a": "b"}},
		}})
		require.True(t, ok)
		require.Equal(t, "Eng", *saved.Department)
		require.ElementsMatch(t, []fleet.ScimUserCustomAttribute{
			attr(customURN, "badgeId", "B-1"),
			attr(enterpriseURN, "costCenter", "4410"),
			attr(enterpriseURN, "manager", "boss-id"),
		}, saved.CustomAttributes)

		_, ok = patch(t, nil, scim.PatchOperation{Op: scim.PatchOperationAdd, Value: map[string]any{
			"password":                 "secret",
			userSchemaID + ":password": "secret",
			userSchemaID:               map[string]any{"password": "secret", "id": "1"},
			"phoneNumbers":             []any{map[string]any{"value": "555"}},
			customURN:                  map[string]any{"nested": map[string]any{"a": "b"}, "password": "secret"},
			// An object under an attribute is a complex value, not a schema.
			customURN + ":thing": map[string]any{"a": "b"},
		}})
		require.False(t, ok)
	})

	t.Run("multi-valued core attributes", func(t *testing.T) {
		// POST and PUT: one attribute per type and sub-attribute. A value without a type is skipped.
		handler := newTestMocks().newTestHandler()
		user, err := handler.createUserFromAttributes(t.Context(), scim.ResourceAttributes{
			"userName": "user@example.com",
			"name":     map[string]any{"givenName": "Ada", "familyName": "Lovelace"},
			"Addresses": []any{
				map[string]any{"type": "work", "country": "ES", "locality": "Madrid", "primary": true, "postalCode": json.Number("28001")},
				map[string]any{"type": "home", "country": "PT", "region": ""},
				map[string]any{"country": "FR"},
				map[string]any{"type": "not_a_type", "country": "IT"},
			},
			"phoneNumbers": []any{
				map[string]any{"type": "mobile", "value": "555", "display": "555"},
				// Of two values of one type, the first is kept.
				map[string]any{"type": "Mobile", "value": "666"},
			},
			"ims":    nil,
			"emails": []any{map[string]any{"type": "work", "value": "user@example.com"}},
		})
		require.NoError(t, err)
		want := []fleet.ScimUserCustomAttribute{
			attr("", "addresses_home_country", "PT"),
			attr("", "addresses_work_country", "ES"),
			attr("", "addresses_work_locality", "Madrid"),
			attr("", "addresses_work_postalCode", "28001"),
			attr("", "phoneNumbers_mobile", "555"),
		}
		require.Equal(t, want, user.CustomAttributes)

		// They go back to the IdP in the form they came in.
		resource := scim.ResourceAttributes{}
		addCustomAttributesToResource(resource, append(want, attr("", "title", "Engineer")))
		require.Equal(t, scim.ResourceAttributes{
			"addresses": []map[string]any{
				{"type": "home", "country": "PT"},
				{"type": "work", "country": "ES", "locality": "Madrid", "postalCode": "28001"},
			},
			"phoneNumbers": []map[string]any{{"type": "mobile", "value": "555"}},
			"title":        "Engineer",
		}, resource)

		// PATCH on one sub-attribute, as Entra sends it, with a path or as a key.
		saved, ok := patch(t, slices.Clone(want),
			op(t, scim.PatchOperationReplace, `addresses[type eq "home"].country`, "Spain"),
			op(t, scim.PatchOperationAdd, `addresses[type eq "other"].locality`, "Porto"),
			op(t, scim.PatchOperationRemove, `Addresses[Type eq "WORK"].locality`, nil),
			scim.PatchOperation{Op: scim.PatchOperationAdd, Value: map[string]any{`phoneNumbers[type eq "work"].value`: "777"}},
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr("", "addresses_home_country", "Spain"),
			attr("", "addresses_work_country", "ES"),
			attr("", "addresses_work_postalCode", "28001"),
			attr("", "phoneNumbers_mobile", "555"),
			attr("", "addresses_other_locality", "Porto"),
			attr("", "phoneNumbers_work", "777"),
		}, saved.CustomAttributes)

		// PATCH on the value of one type: replace drops its other sub-attributes, add keeps them, remove drops all.
		saved, ok = patch(t, slices.Clone(want),
			op(t, scim.PatchOperationReplace, `addresses[type eq "work"]`, map[string]any{"country": "DE"}),
			op(t, scim.PatchOperationAdd, `addresses[type eq "home"]`, map[string]any{"locality": "Lisbon"}),
			op(t, scim.PatchOperationRemove, `phoneNumbers[type eq "mobile"]`, nil),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr("", "addresses_home_country", "PT"),
			attr("", "addresses_work_country", "DE"),
			attr("", "addresses_home_locality", "Lisbon"),
		}, saved.CustomAttributes)

		// PATCH on the whole attribute: replace drops every type, add keeps the others, remove drops all.
		saved, ok = patch(t, slices.Clone(want),
			op(t, scim.PatchOperationReplace, "addresses", []any{map[string]any{"type": "other", "country": "DE"}}),
			op(t, scim.PatchOperationAdd, "phoneNumbers", []any{map[string]any{"type": "work", "value": "777"}}),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr("", "phoneNumbers_mobile", "555"),
			attr("", "addresses_other_country", "DE"),
			attr("", "phoneNumbers_work", "777"),
		}, saved.CustomAttributes)
		saved, ok = patch(t, slices.Clone(want), op(t, scim.PatchOperationRemove, "addresses", nil))
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{attr("", "phoneNumbers_mobile", "555")}, saved.CustomAttributes)

		// A null value unsets, and the whole core schema can be the path.
		saved, ok = patch(t, slices.Clone(want),
			op(t, scim.PatchOperationReplace, "addresses", nil),
			op(t, scim.PatchOperationReplace, `phoneNumbers[type eq "mobile"]`, nil),
			op(t, scim.PatchOperationAdd, userSchemaID, map[string]any{"roles": []any{map[string]any{"type": "it", "value": "admin"}}}),
		)
		require.True(t, ok)
		require.Equal(t, []fleet.ScimUserCustomAttribute{attr("", "roles_it", "admin")}, saved.CustomAttributes)

		// A type that only differs by case is the same value in the response.
		resource = scim.ResourceAttributes{}
		addCustomAttributesToResource(resource, []fleet.ScimUserCustomAttribute{
			attr("", "addresses_Work_country", "ES"), attr("", "addresses_work_locality", "Madrid"),
		})
		require.Equal(t, scim.ResourceAttributes{
			"addresses": []map[string]any{{"type": "Work", "country": "ES", "locality": "Madrid"}},
		}, resource)

		// Forms that aren't collected.
		_, ok = patch(t, nil,
			op(t, scim.PatchOperationAdd, `addresses[type eq "work" and primary eq true].country`, "ES"),
			op(t, scim.PatchOperationAdd, `addresses[type ne "work"].country`, "ES"),
			op(t, scim.PatchOperationAdd, `addresses[type eq "wo_rk"].country`, "ES"),
			op(t, scim.PatchOperationAdd, `addresses[type eq "work"].country`, map[string]any{"a": "b"}),
			op(t, scim.PatchOperationAdd, "addresses.country", "ES"),
			op(t, scim.PatchOperationAdd, "addresses", "ES"),
			op(t, scim.PatchOperationAdd, "addresses", []any{map[string]any{"country": "ES"}}),
			op(t, scim.PatchOperationAdd, userSchemaID, map[string]any{"addresses": "ES"}),
		)
		require.False(t, ok)
	})

	t.Run("passwords are kept out of errors", func(t *testing.T) {
		mocks := newTestMocks()
		mocks.ds.ScimUserByIDFunc = func(ctx context.Context, id uint) (*fleet.ScimUser, error) {
			return newTestScimUser(&scimUserOpts{active: new(true), givenName: "John", familyName: "Doe"}), nil
		}
		_, err := mocks.newTestHandler().Patch(httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/1", nil), "1",
			[]scim.PatchOperation{{Op: scim.PatchOperationReplace, Value: map[string]any{
				"password":   "s3cret",
				customURN:    map[string]any{"Password": "s3cret"},
				"emails":     []any{map[string]any{"value": "not an email"}},
				"externalId": "ext-1",
			}}})
		require.Error(t, err)
		require.Contains(t, fmt.Sprintf("%+v", err), "not an email")
		require.NotContains(t, fmt.Sprintf("%+v", err), "s3cret")
	})

	t.Run("POST and PUT never collect built-in attributes or passwords", func(t *testing.T) {
		user, err := newTestMocks().newTestHandler().createUserFromAttributes(t.Context(), scim.ResourceAttributes{
			"userName":                     "user@example.com",
			"name":                         map[string]any{"givenName": "Ada", "familyName": "Lovelace"},
			userSchemaID:                   map[string]any{"password": "secret", "userName": "other", "title": "Engineer"},
			strings.ToLower(enterpriseURN): map[string]any{"department": "wrong case", "costCenter": "4410"},
			customURN:                      map[string]any{"password": "secret"},
			"userName:x":                   "boom",
		})
		require.NoError(t, err)
		require.Equal(t, "user@example.com", user.UserName)
		require.Equal(t, []fleet.ScimUserCustomAttribute{
			attr("", "title", "Engineer"),
			attr(enterpriseURN, "costCenter", "4410"),
		}, user.CustomAttributes)
	})
}
