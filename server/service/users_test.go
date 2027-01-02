package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WatchBeam/clock"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mail"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserAuth(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	const (
		teamID      = 1
		otherTeamID = 2
	)
	ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
		team1 := &fleet.TeamSummary{ID: teamID}
		team2 := &fleet.TeamSummary{ID: otherTeamID}
		return []*fleet.TeamSummary{team1, team2}, nil
	}
	ds.InviteByTokenFunc = func(ctx context.Context, token string) (*fleet.Invite, error) {
		return &fleet.Invite{
			Email: "some@email.com",
			UpdateCreateTimestamps: fleet.UpdateCreateTimestamps{
				CreateTimestamp: fleet.CreateTimestamp{CreatedAt: time.Now()},
				UpdateTimestamp: fleet.UpdateTimestamp{UpdatedAt: time.Now()},
			},
		}, nil
	}
	ds.NewUserFunc = func(ctx context.Context, user *fleet.User) (*fleet.User, error) {
		return &fleet.User{}, nil
	}
	ds.DeleteInviteFunc = func(ctx context.Context, id uint) error {
		return nil
	}
	ds.InviteByEmailFunc = func(ctx context.Context, email string) (*fleet.Invite, error) {
		return nil, errors.New("AA")
	}

	ds.DeletePasswordResetRequestsForUserFunc = func(ctx context.Context, userID uint) error {
		return nil
	}

	ds.DeletePendingEmailChangesFunc = func(ctx context.Context, userID uint) error {
		return nil
	}

	ds.DestroyAllSessionsForUserFunc = func(ctx context.Context, userID uint) error {
		return nil
	}

	userTeamMaintainerID := uint(999)
	userGlobalMaintainerID := uint(888)
	var self *fleet.User // to be set by tests
	ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		switch id {
		case userTeamMaintainerID:
			return &fleet.User{
				ID:    userTeamMaintainerID,
				Teams: []fleet.UserTeam{{Team: fleet.Team{ID: teamID}, Role: fleet.RoleMaintainer}},
			}, nil
		case userGlobalMaintainerID:
			return &fleet.User{
				ID:         userGlobalMaintainerID,
				GlobalRole: ptr.String(fleet.RoleMaintainer),
			}, nil
		default:
			return self, nil
		}
	}

	ds.SaveUserFunc = func(ctx context.Context, user *fleet.User) error {
		return nil
	}
	ds.SetUserAdminForcedPasswordResetFunc = func(ctx context.Context, userID uint, required bool) error {
		return nil
	}
	ds.ListUsersFunc = func(ctx context.Context, opts fleet.UserListOptions) ([]*fleet.User, error) {
		return nil, nil
	}
	ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
		return nil
	}
	ds.DestroyAllSessionsForUserFunc = func(ctx context.Context, id uint) error {
		return nil
	}
	ds.ListSessionsForUserFunc = func(ctx context.Context, id uint) ([]*fleet.Session, error) {
		return nil, nil
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
		return nil // Allow delete (multiple admins exist)
	}
	ds.SaveUserIfNotLastAdminFunc = func(ctx context.Context, user *fleet.User) error {
		return nil // Allow save (multiple admins exist)
	}

	testCases := []struct {
		name string
		user *fleet.User

		shouldFailGlobalWrite bool
		shouldFailTeamWrite   bool

		shouldFailWriteRoleGlobalToGlobal    bool
		shouldFailWriteRoleGlobalToTeam      bool
		shouldFailWriteRoleTeamToAnotherTeam bool
		shouldFailWriteRoleTeamToGlobal      bool

		shouldFailWriteRoleOwnDomain bool

		shouldFailGlobalRead bool
		shouldFailTeamRead   bool

		shouldFailGlobalDelete bool
		shouldFailTeamDelete   bool

		shouldFailGlobalPasswordReset bool
		shouldFailTeamPasswordReset   bool

		shouldFailGlobalChangePassword bool
		shouldFailTeamChangePassword   bool

		shouldFailListAll  bool
		shouldFailListTeam bool
	}{
		{
			name:                                 "global admin",
			user:                                 &fleet.User{ID: 1000, GlobalRole: ptr.String(fleet.RoleAdmin)},
			shouldFailGlobalWrite:                false,
			shouldFailTeamWrite:                  false,
			shouldFailWriteRoleGlobalToGlobal:    false,
			shouldFailWriteRoleGlobalToTeam:      false,
			shouldFailWriteRoleTeamToAnotherTeam: false,
			shouldFailWriteRoleTeamToGlobal:      false,
			shouldFailWriteRoleOwnDomain:         false,
			shouldFailGlobalRead:                 false,
			shouldFailTeamRead:                   false,
			shouldFailGlobalDelete:               false,
			shouldFailTeamDelete:                 false,
			shouldFailGlobalPasswordReset:        false,
			shouldFailTeamPasswordReset:          false,
			shouldFailGlobalChangePassword:       false,
			shouldFailTeamChangePassword:         false,
			shouldFailListAll:                    false,
			shouldFailListTeam:                   false,
		},
		{
			name:                                 "global maintainer",
			user:                                 &fleet.User{ID: 1000, GlobalRole: ptr.String(fleet.RoleMaintainer)},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         true,
			shouldFailGlobalRead:                 false,
			shouldFailTeamRead:                   false,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    false,
			shouldFailListTeam:                   false,
		},
		{
			name:                                 "global observer",
			user:                                 &fleet.User{ID: 1000, GlobalRole: ptr.String(fleet.RoleObserver)},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         true,
			shouldFailGlobalRead:                 false,
			shouldFailTeamRead:                   false,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    false,
			shouldFailListTeam:                   false,
		},
		{
			name:                                 "team admin, belongs to team",
			user:                                 &fleet.User{ID: 1000, Teams: []fleet.UserTeam{{Team: fleet.Team{ID: teamID}, Role: fleet.RoleAdmin}}},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  false,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         false,
			shouldFailGlobalRead:                 true,
			shouldFailTeamRead:                   false,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 false,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    true,
			shouldFailListTeam:                   false,
		},
		{
			name:                                 "team maintainer, belongs to team",
			user:                                 &fleet.User{ID: 1000, Teams: []fleet.UserTeam{{Team: fleet.Team{ID: teamID}, Role: fleet.RoleMaintainer}}},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         true,
			shouldFailGlobalRead:                 true,
			shouldFailTeamRead:                   true,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    true,
			shouldFailListTeam:                   true,
		},
		{
			name:                                 "team observer, belongs to team",
			user:                                 &fleet.User{ID: 1000, Teams: []fleet.UserTeam{{Team: fleet.Team{ID: teamID}, Role: fleet.RoleObserver}}},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         true,
			shouldFailGlobalRead:                 true,
			shouldFailTeamRead:                   true,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    true,
			shouldFailListTeam:                   true,
		},
		{
			name:                                 "team maintainer, DOES NOT belong to team",
			user:                                 &fleet.User{ID: 1000, Teams: []fleet.UserTeam{{Team: fleet.Team{ID: otherTeamID}, Role: fleet.RoleMaintainer}}},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         true,
			shouldFailGlobalRead:                 true,
			shouldFailTeamRead:                   true,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    true,
			shouldFailListTeam:                   true,
		},
		{
			name:                                 "team admin, DOES NOT belong to team",
			user:                                 &fleet.User{ID: 1000, Teams: []fleet.UserTeam{{Team: fleet.Team{ID: otherTeamID}, Role: fleet.RoleAdmin}}},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         false, // this is testing changing its own role in the team it belongs to.
			shouldFailGlobalRead:                 true,
			shouldFailTeamRead:                   true,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    true,
			shouldFailListTeam:                   true,
		},
		{
			name:                                 "team observer, DOES NOT belong to team",
			user:                                 &fleet.User{ID: 1000, Teams: []fleet.UserTeam{{Team: fleet.Team{ID: otherTeamID}, Role: fleet.RoleObserver}}},
			shouldFailGlobalWrite:                true,
			shouldFailTeamWrite:                  true,
			shouldFailWriteRoleGlobalToGlobal:    true,
			shouldFailWriteRoleGlobalToTeam:      true,
			shouldFailWriteRoleTeamToAnotherTeam: true,
			shouldFailWriteRoleTeamToGlobal:      true,
			shouldFailWriteRoleOwnDomain:         true,
			shouldFailGlobalRead:                 true,
			shouldFailTeamRead:                   true,
			shouldFailGlobalDelete:               true,
			shouldFailTeamDelete:                 true,
			shouldFailGlobalPasswordReset:        true,
			shouldFailTeamPasswordReset:          true,
			shouldFailGlobalChangePassword:       true,
			shouldFailTeamChangePassword:         true,
			shouldFailListAll:                    true,
			shouldFailListTeam:                   true,
		},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			err := tt.user.SetPassword(test.GoodPassword, 10, 10)
			require.NoError(t, err)

			// To test a user reading/modifying itself.
			u := *tt.user
			self = &u

			// A user can always read itself (read rego action).
			_, err = svc.User(ctx, tt.user.ID)
			require.NoError(t, err)

			// A user can always write itself (write rego action).
			_, err = svc.ModifyUser(ctx, tt.user.ID, fleet.UserPayload{Name: ptr.String("Foo")})
			require.NoError(t, err)

			// A user can always change its own password (change_password rego action).
			_, err = svc.ModifyUser(ctx, tt.user.ID, fleet.UserPayload{Password: ptr.String(test.GoodPassword), NewPassword: ptr.String(test.GoodPassword2)})
			require.NoError(t, err)

			changeRole := func(role string) string {
				switch role {
				case fleet.RoleMaintainer:
					return fleet.RoleAdmin // promote
				case fleet.RoleAdmin:
					return fleet.RoleMaintainer // demote
				case fleet.RoleObserver:
					return fleet.RoleAdmin // promote
				default:
					t.Fatalf("unknown role: %s", role)
					return ""
				}
			}

			// Test a user modifying its own role within its domain (write_role rego action).
			if tt.user.GlobalRole != nil {
				_, err = svc.ModifyUser(ctx, tt.user.ID, fleet.UserPayload{GlobalRole: ptr.String(changeRole(*tt.user.GlobalRole))})
				checkAuthErr(t, tt.shouldFailWriteRoleOwnDomain, err)
			} else { // Team user
				ownTeamDifferentRole := []fleet.UserTeam{
					{
						Team: fleet.Team{ID: tt.user.Teams[0].ID},
						Role: changeRole(tt.user.Teams[0].Role),
					},
				}
				_, err = svc.ModifyUser(ctx, tt.user.ID, fleet.UserPayload{Teams: &ownTeamDifferentRole})
				checkAuthErr(t, tt.shouldFailWriteRoleOwnDomain, err)
			}

			teams := []fleet.UserTeam{{Team: fleet.Team{ID: teamID}, Role: fleet.RoleMaintainer}}
			_, _, err = svc.CreateUser(ctx, fleet.UserPayload{
				Name:     ptr.String("Some Name"),
				Email:    ptr.String("some@email.com"),
				Password: ptr.String(test.GoodPassword),
				Teams:    &teams,
			})
			checkAuthErr(t, tt.shouldFailTeamWrite, err)

			_, _, err = svc.CreateUser(ctx, fleet.UserPayload{
				Name:       ptr.String("Some Name"),
				Email:      ptr.String("some@email.com"),
				Password:   ptr.String(test.GoodPassword),
				GlobalRole: ptr.String(fleet.RoleAdmin),
			})
			checkAuthErr(t, tt.shouldFailGlobalWrite, err)

			_, err = svc.ModifyUser(ctx, userGlobalMaintainerID, fleet.UserPayload{Name: ptr.String("Foo")})
			checkAuthErr(t, tt.shouldFailGlobalWrite, err)

			_, err = svc.ModifyUser(ctx, userTeamMaintainerID, fleet.UserPayload{Name: ptr.String("Bar")})
			checkAuthErr(t, tt.shouldFailTeamWrite, err)

			_, err = svc.ModifyUser(ctx, userGlobalMaintainerID, fleet.UserPayload{GlobalRole: ptr.String(fleet.RoleMaintainer)})
			checkAuthErr(t, tt.shouldFailWriteRoleGlobalToGlobal, err)

			_, err = svc.ModifyUser(ctx, userGlobalMaintainerID, fleet.UserPayload{Teams: &teams})
			checkAuthErr(t, tt.shouldFailWriteRoleGlobalToTeam, err)

			anotherTeams := []fleet.UserTeam{{Team: fleet.Team{ID: otherTeamID}, Role: fleet.RoleMaintainer}}
			_, err = svc.ModifyUser(ctx, userTeamMaintainerID, fleet.UserPayload{Teams: &anotherTeams})
			checkAuthErr(t, tt.shouldFailWriteRoleTeamToAnotherTeam, err)

			_, err = svc.ModifyUser(ctx, userTeamMaintainerID, fleet.UserPayload{GlobalRole: ptr.String(fleet.RoleMaintainer)})
			checkAuthErr(t, tt.shouldFailWriteRoleTeamToGlobal, err)

			_, err = svc.User(ctx, userGlobalMaintainerID)
			checkAuthErr(t, tt.shouldFailGlobalRead, err)

			_, err = svc.User(ctx, userTeamMaintainerID)
			checkAuthErr(t, tt.shouldFailTeamRead, err)

			_, err = svc.DeleteUser(ctx, userGlobalMaintainerID)
			checkAuthErr(t, tt.shouldFailGlobalDelete, err)

			_, err = svc.DeleteUser(ctx, userTeamMaintainerID)
			checkAuthErr(t, tt.shouldFailTeamDelete, err)

			_, err = svc.RequirePasswordReset(ctx, userGlobalMaintainerID, false)
			checkAuthErr(t, tt.shouldFailGlobalPasswordReset, err)

			_, err = svc.RequirePasswordReset(ctx, userTeamMaintainerID, false)
			checkAuthErr(t, tt.shouldFailTeamPasswordReset, err)

			_, err = svc.ModifyUser(ctx, userGlobalMaintainerID, fleet.UserPayload{NewPassword: ptr.String(test.GoodPassword2)})
			checkAuthErr(t, tt.shouldFailGlobalChangePassword, err)

			_, err = svc.ModifyUser(ctx, userTeamMaintainerID, fleet.UserPayload{NewPassword: ptr.String(test.GoodPassword2)})
			checkAuthErr(t, tt.shouldFailTeamChangePassword, err)

			_, err = svc.ListUsers(ctx, fleet.UserListOptions{})
			checkAuthErr(t, tt.shouldFailListAll, err)

			_, err = svc.ListUsers(ctx, fleet.UserListOptions{TeamID: teamID})
			checkAuthErr(t, tt.shouldFailListTeam, err)
		})
	}
}

func TestModifyUserEmail(t *testing.T) {
	user := &fleet.User{
		ID:    3,
		Email: "foo@bar.com",
	}
	err := user.SetPassword(test.GoodPassword, 10, 10)
	require.NoError(t, err)
	ms := new(mock.Store)
	ms.PendingEmailChangeFunc = func(ctx context.Context, id uint, em, tk string) error {
		return nil
	}
	ms.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return user, nil
	}
	ms.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
		return nil, &notFoundErr{}
	}
	ms.InviteByEmailFunc = func(ctx context.Context, email string) (*fleet.Invite, error) {
		return nil, &notFoundErr{}
	}
	ms.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		config := &fleet.AppConfig{
			SMTPSettings: &fleet.SMTPSettings{
				SMTPConfigured:         true,
				SMTPAuthenticationType: fleet.AuthTypeNameNone,
				SMTPPort:               1025,
				SMTPServer:             "127.0.0.1",
				SMTPSenderAddress:      "xxx@fleet.co",
			},
		}
		return config, nil
	}
	ms.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
		// verify this isn't changed yet
		assert.Equal(t, "foo@bar.com", u.Email)
		// verify is changed per bug 1123
		assert.Equal(t, "minion", u.Position)
		return nil
	}
	svc, ctx := newTestService(t, ms, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})
	payload := fleet.UserPayload{
		Email:    ptr.String("zip@zap.com"),
		Password: ptr.String(test.GoodPassword),
		Position: ptr.String("minion"),
	}
	_, err = svc.ModifyUser(ctx, 3, payload)
	require.Nil(t, err)
	assert.True(t, ms.PendingEmailChangeFuncInvoked)
	assert.True(t, ms.SaveUserFuncInvoked)
}

func TestModifyUserEmailNoPassword(t *testing.T) {
	user := &fleet.User{
		ID:    3,
		Email: "foo@bar.com",
	}
	err := user.SetPassword(test.GoodPassword, 10, 10)
	require.NoError(t, err)
	ms := new(mock.Store)
	ms.PendingEmailChangeFunc = func(ctx context.Context, id uint, em, tk string) error {
		return nil
	}
	ms.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return user, nil
	}
	ms.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
		return user, nil
	}
	ms.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		config := &fleet.AppConfig{
			SMTPSettings: &fleet.SMTPSettings{
				SMTPConfigured:         true,
				SMTPAuthenticationType: fleet.AuthTypeNameNone,
				SMTPPort:               1025,
				SMTPServer:             "127.0.0.1",
				SMTPSenderAddress:      "xxx@fleet.co",
			},
		}
		return config, nil
	}
	ms.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
		return nil
	}
	svc, ctx := newTestService(t, ms, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})
	payload := fleet.UserPayload{
		Email: ptr.String("zip@zap.com"),
		// NO PASSWORD
	}
	_, err = svc.ModifyUser(ctx, 3, payload)
	require.NotNil(t, err)
	var iae *fleet.InvalidArgumentError
	ok := errors.As(err, &iae)
	require.True(t, ok)
	require.Len(t, iae.Errors, 1)
	assert.False(t, ms.PendingEmailChangeFuncInvoked)
	assert.False(t, ms.SaveUserFuncInvoked)
}

func TestMFAHandling(t *testing.T) {
	admin := &fleet.User{
		Name:       "Fleet Admin",
		Email:      "admin@foo.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	}

	ms := new(mock.Store)
	svc, ctx := newTestService(t, ms, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

	payload := fleet.UserPayload{
		Email:      ptr.String("foo@example.com"),
		Name:       ptr.String("Full Name"),
		Password:   ptr.String(test.GoodPassword),
		MFAEnabled: ptr.Bool(true),
		SSOEnabled: ptr.Bool(true),
		GlobalRole: ptr.String(fleet.RoleObserver),
	}

	// test creation

	_, _, err := svc.CreateUser(ctx, payload)
	require.ErrorContains(t, err, "SSO")

	appConfig := &fleet.AppConfig{SMTPSettings: &fleet.SMTPSettings{}}
	ms.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return appConfig, nil
	}

	payload.SSOEnabled = nil
	ms.InviteByEmailFunc = func(ctx context.Context, email string) (*fleet.Invite, error) {
		return nil, &notFoundErr{}
	}
	_, _, err = svc.CreateUser(ctx, payload)
	require.ErrorContains(t, err, "mail")

	appConfig.SMTPSettings.SMTPConfigured = true
	ms.NewUserFunc = func(ctx context.Context, user *fleet.User) (*fleet.User, error) {
		user.ID = 4
		return user, nil
	}
	user, _, err := svc.CreateUser(ctx, payload)
	require.NoError(t, err)
	require.False(t, user.MFAEnabled)

	premiumCtx := license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	user, _, err = svc.CreateUser(premiumCtx, payload)
	require.NoError(t, err)
	require.True(t, user.MFAEnabled)

	// test modification

	appConfig.SMTPSettings.SMTPConfigured = false
	ms.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return user, nil
	}
	_, err = svc.ModifyUser(ctx, user.ID, fleet.UserPayload{SSOEnabled: ptr.Bool(true)})
	require.ErrorContains(t, err, "SSO")

	user.SSOEnabled = true
	user.MFAEnabled = false
	_, err = svc.ModifyUser(ctx, user.ID, fleet.UserPayload{MFAEnabled: ptr.Bool(true)})
	require.ErrorContains(t, err, "license")

	_, err = svc.ModifyUser(premiumCtx, user.ID, fleet.UserPayload{MFAEnabled: ptr.Bool(true)})
	require.ErrorContains(t, err, "SSO")

	user.SSOEnabled = false
	_, err = svc.ModifyUser(premiumCtx, user.ID, fleet.UserPayload{MFAEnabled: ptr.Bool(true)})
	require.ErrorContains(t, err, "mail")

	ms.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
		return nil
	}
	user.MFAEnabled = true // allow keeping MFA on when modifying a user with MFA already on
	_, err = svc.ModifyUser(ctx, user.ID, fleet.UserPayload{MFAEnabled: ptr.Bool(true), Name: ptr.String("Joe Bob")})
	require.NoError(t, err)
	_, err = svc.ModifyUser(ctx, user.ID, fleet.UserPayload{Name: ptr.String("Joe Bob")})
	require.NoError(t, err)

	user.MFAEnabled = false
	appConfig.SMTPSettings.SMTPConfigured = true
	_, err = svc.ModifyUser(premiumCtx, user.ID, fleet.UserPayload{MFAEnabled: ptr.Bool(true)})
	require.NoError(t, err)
}

func TestModifyAdminUserEmailNoPassword(t *testing.T) {
	user := &fleet.User{
		ID:    3,
		Email: "foo@bar.com",
	}
	err := user.SetPassword(test.GoodPassword, 10, 10)
	require.NoError(t, err)
	ms := new(mock.Store)
	ms.PendingEmailChangeFunc = func(ctx context.Context, id uint, em, tk string) error {
		return nil
	}
	ms.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return user, nil
	}
	ms.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
		return user, nil
	}
	ms.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		config := &fleet.AppConfig{
			SMTPSettings: &fleet.SMTPSettings{
				SMTPConfigured:         true,
				SMTPAuthenticationType: fleet.AuthTypeNameNone,
				SMTPPort:               1025,
				SMTPServer:             "127.0.0.1",
				SMTPSenderAddress:      "xxx@fleet.co",
			},
		}
		return config, nil
	}
	ms.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
		return nil
	}
	svc, ctx := newTestService(t, ms, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})
	payload := fleet.UserPayload{
		Email: ptr.String("zip@zap.com"),
		// NO PASSWORD
		// Password: &test.TestGoodPassword,
	}
	_, err = svc.ModifyUser(ctx, 3, payload)
	require.NotNil(t, err)
	var iae *fleet.InvalidArgumentError
	ok := errors.As(err, &iae)
	require.True(t, ok)
	require.Len(t, iae.Errors, 1)
	assert.False(t, ms.PendingEmailChangeFuncInvoked)
	assert.False(t, ms.SaveUserFuncInvoked)
}

func TestModifyAdminUserEmailPassword(t *testing.T) {
	user := &fleet.User{
		ID:    3,
		Email: "foo@bar.com",
	}
	err := user.SetPassword(test.GoodPassword, 10, 10)
	require.NoError(t, err)
	ms := new(mock.Store)
	ms.PendingEmailChangeFunc = func(ctx context.Context, id uint, em, tk string) error {
		return nil
	}
	ms.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
		return nil, &notFoundErr{}
	}
	ms.InviteByEmailFunc = func(ctx context.Context, email string) (*fleet.Invite, error) {
		return nil, &notFoundErr{}
	}
	ms.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return user, nil
	}
	ms.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		config := &fleet.AppConfig{
			SMTPSettings: &fleet.SMTPSettings{
				SMTPConfigured:         true,
				SMTPAuthenticationType: fleet.AuthTypeNameNone,
				SMTPPort:               1025,
				SMTPServer:             "127.0.0.1",
				SMTPSenderAddress:      "xxx@fleet.co",
			},
		}
		return config, nil
	}
	ms.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
		return nil
	}
	svc, ctx := newTestService(t, ms, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})
	payload := fleet.UserPayload{
		Email:    ptr.String("zip@zap.com"),
		Password: ptr.String(test.GoodPassword),
	}
	_, err = svc.ModifyUser(ctx, 3, payload)
	require.Nil(t, err)
	assert.True(t, ms.PendingEmailChangeFuncInvoked)
	assert.True(t, ms.SaveUserFuncInvoked)
}

func TestUsersWithDS(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *mysql.Datastore)
	}{
		{"CreateUserForcePasswdReset", testUsersCreateUserForcePasswdReset},
		{"ChangePassword", testUsersChangePassword},
		{"RequirePasswordReset", testUsersRequirePasswordReset},
		{"UsersCreateUserWithAPIOnly", testUsersCreateUserWithAPIOnly},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer mysqltest.TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

// Test that CreateUser creates a user that will be forced to
// reset its password upon first login (see #2570).
func testUsersCreateUserForcePasswdReset(t *testing.T, ds *mysql.Datastore) {
	svc, ctx := newTestService(t, ds, nil, nil)

	// Create admin user.
	admin := &fleet.User{
		Name:       "Fleet Admin",
		Email:      "admin@foo.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	}
	err := admin.SetPassword(test.GoodPassword, 10, 10)
	require.NoError(t, err)
	admin, err = ds.NewUser(ctx, admin)
	require.NoError(t, err)

	// As the admin, create a new user.
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})
	user, sessionKey, err := svc.CreateUser(ctx, fleet.UserPayload{
		Name:       ptr.String("Some Observer"),
		Email:      ptr.String("some-observer@email.com"),
		Password:   ptr.String(test.GoodPassword),
		GlobalRole: ptr.String(fleet.RoleObserver),
	})
	require.NoError(t, err)
	require.Nil(t, sessionKey) // only set when creating API-only users

	user, err = ds.UserByID(context.Background(), user.ID)
	require.NoError(t, err)
	require.True(t, user.AdminForcedPasswordReset)
}

func testUsersChangePassword(t *testing.T, ds *mysql.Datastore) {
	svc, ctx := newTestService(t, ds, nil, nil)
	users := createTestUsers(t, ds)
	passwordChangeTests := []struct {
		user        fleet.User
		oldPassword string
		newPassword string
		anyErr      bool
		wantErr     error
	}{
		{ // all good
			user:        users["admin1@example.com"],
			oldPassword: test.GoodPassword,
			newPassword: test.GoodPassword2,
		},
		{ // prevent password reuse
			user:        users["admin1@example.com"],
			oldPassword: test.GoodPassword2,
			newPassword: test.GoodPassword,
			wantErr:     fleet.NewInvalidArgumentError("new_password", "Cannot reuse old password"),
		},
		{ // all good
			user:        users["user1@example.com"],
			oldPassword: test.GoodPassword,
			newPassword: test.GoodPassword2,
		},
		{ // bad old password
			user:        users["user1@example.com"],
			oldPassword: "wrong_password",
			newPassword: test.GoodPassword2,
			anyErr:      true,
		},
		{ // missing old password
			user:        users["user1@example.com"],
			newPassword: test.GoodPassword2,
			wantErr:     fleet.NewInvalidArgumentError("old_password", "Old password cannot be empty"),
		},
	}

	for _, tt := range passwordChangeTests {
		t.Run("", func(t *testing.T) {
			tt := tt
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: &tt.user})

			err := svc.ChangePassword(ctx, tt.oldPassword, tt.newPassword)
			if tt.anyErr { //nolint:gocritic // ignore ifElseChain
				require.NotNil(t, err)
			} else if tt.wantErr != nil {
				require.Equal(t, tt.wantErr, ctxerr.Cause(err))
			} else {
				require.Nil(t, err)
			}

			if err != nil {
				return
			}

			// Attempt login after successful change
			_, _, err = svc.Login(context.Background(), tt.user.Email, tt.newPassword, false)
			require.Nil(t, err, "should be able to login with new password")
		})
	}
}

// The user RequirePasswordReset loads may be stale (read from a replica), and saving it back could restore an old role.
func TestRequirePasswordResetDoesNotSaveLoadedUser(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return &fleet.User{ID: id, GlobalRole: new(fleet.RoleAdmin)}, nil
	}
	ds.SaveUserFunc = func(ctx context.Context, user *fleet.User) error {
		t.Error("SaveUser must not be called")
		return nil
	}
	var gotID uint
	var gotRequired bool
	ds.SetUserAdminForcedPasswordResetFunc = func(ctx context.Context, userID uint, required bool) error {
		gotID, gotRequired = userID, required
		return nil
	}
	ds.DestroyAllSessionsForUserFunc = func(ctx context.Context, id uint) error { return nil }
	ds.DeletePasswordResetRequestsForUserFunc = func(ctx context.Context, userID uint) error { return nil }
	ds.DeletePendingEmailChangesFunc = func(ctx context.Context, userID uint) error { return nil }

	for _, required := range []bool{true, false} {
		user, err := svc.RequirePasswordReset(test.UserContext(ctx, test.UserAdmin), 42, required)
		require.NoError(t, err)
		assert.Equal(t, required, user.AdminForcedPasswordReset)
		assert.Equal(t, uint(42), gotID)
		assert.Equal(t, required, gotRequired)
	}
	assert.False(t, ds.SaveUserFuncInvoked)
}

func TestRequirePasswordResetRejectsAPIOnlyUser(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)
	ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		return &fleet.User{ID: id, APIOnly: true, GlobalRole: new(fleet.RoleAdmin)}, nil
	}

	var setTo []bool
	ds.SetUserAdminForcedPasswordResetFunc = func(ctx context.Context, userID uint, required bool) error {
		setTo = append(setTo, required)
		return nil
	}
	adminCtx := test.UserContext(ctx, test.UserAdmin)

	_, err := svc.RequirePasswordReset(adminCtx, 42, true)
	var invalid *fleet.InvalidArgumentError
	require.ErrorAs(t, err, &invalid)
	assert.Empty(t, setTo)

	user, err := svc.RequirePasswordReset(adminCtx, 42, false)
	require.NoError(t, err)
	assert.False(t, user.AdminForcedPasswordReset)
	assert.Equal(t, []bool{false}, setTo)
}

func testUsersRequirePasswordReset(t *testing.T, ds *mysql.Datastore) {
	svc, ctx := newTestService(t, ds, nil, nil)
	createTestUsers(t, ds)

	for _, tt := range testUsers {
		t.Run(tt.Email, func(t *testing.T) {
			user, err := ds.UserByEmail(context.Background(), tt.Email)
			require.Nil(t, err)

			var sessions []*fleet.Session

			// Log user in
			_, _, err = svc.Login(test.UserContext(ctx, test.UserAdmin), tt.Email, tt.PlaintextPassword, false)
			require.Nil(t, err, "login unsuccessful")
			sessions, err = svc.GetInfoAboutSessionsForUser(test.UserContext(ctx, test.UserAdmin), user.ID)
			require.Nil(t, err)
			require.Len(t, sessions, 1, "user should have one session")

			// Reset and verify sessions destroyed
			retUser, err := svc.RequirePasswordReset(test.UserContext(ctx, test.UserAdmin), user.ID, true)
			require.Nil(t, err)
			assert.True(t, retUser.AdminForcedPasswordReset)
			checkUser, err := ds.UserByEmail(context.Background(), tt.Email)
			require.Nil(t, err)
			assert.True(t, checkUser.AdminForcedPasswordReset)
			sessions, err = svc.GetInfoAboutSessionsForUser(test.UserContext(ctx, test.UserAdmin), user.ID)
			require.Nil(t, err)
			require.Len(t, sessions, 0, "sessions should be destroyed")

			// try undo
			retUser, err = svc.RequirePasswordReset(test.UserContext(ctx, test.UserAdmin), user.ID, false)
			require.Nil(t, err)
			assert.False(t, retUser.AdminForcedPasswordReset)
			checkUser, err = ds.UserByEmail(context.Background(), tt.Email)
			require.Nil(t, err)
			assert.False(t, checkUser.AdminForcedPasswordReset)
		})
	}
}

func TestRequestPasswordResetStoresEmailedToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ds := new(mock.Store)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				ServerSettings: fleet.ServerSettings{ServerURL: "https://acme.co"},
				SMTPSettings:   &fleet.SMTPSettings{SMTPConfigured: true},
			}, nil
		}
		ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return &fleet.User{ID: 1, Email: email}, nil
		}
		var storedToken string
		ds.NewPasswordResetRequestFunc = func(ctx context.Context, req *fleet.PasswordResetRequest) (*fleet.PasswordResetRequest, error) {
			storedToken = req.Token
			return req, nil
		}
		var emailedToken string
		mailer := &mockMailService{SendEmailFn: func(e fleet.Email) error {
			emailedToken = e.Mailer.(*mail.PasswordResetMailer).Token
			return nil
		}}
		svc := &Service{
			ds:          ds,
			config:      config.TestConfig(),
			mailService: mailer,
			clock:       clock.NewMockClock(),
			authz:       authz.Must(),
			logger:      discardLogger(),
		}

		require.NoError(t, svc.RequestPasswordReset(t.Context(), "user@acme.co"))
		synctest.Wait()
		require.NotEmpty(t, emailedToken)
		assert.Equal(t, emailedToken, storedToken)
	})
}

// slowMailService takes delay to send an email, unless its context ends first.
type slowMailService struct {
	delay      time.Duration
	err        error
	panicValue any
	sentTo     []string
}

func (m *slowMailService) CanSendEmail(fleet.SMTPSettings) bool { return true }

func (m *slowMailService) SendEmail(ctx context.Context, e fleet.Email) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(m.delay):
	}
	if m.panicValue != nil {
		panic(m.panicValue)
	}
	if m.err != nil {
		return m.err
	}
	m.sentTo = append(m.sentTo, e.To...)
	return nil
}

func TestRequestPasswordResetResponseTime(t *testing.T) {
	const (
		userEmail    = "user@example.com"
		ssoEmail     = "sso@example.com"
		unknownEmail = "unknown@example.com"
	)
	for _, tc := range []struct {
		name      string
		email     string
		mailer    slowMailService
		lookupErr error
		insertErr error
		wantSent  []string
		wantLog   []string // substrings of the only log line, or empty for no log
	}{
		{name: "password user", email: userEmail, mailer: slowMailService{delay: 30 * time.Second}, wantSent: []string{userEmail}},
		{name: "very slow send", email: userEmail, mailer: slowMailService{delay: 4 * time.Minute}, wantSent: []string{userEmail}},
		{
			name: "send never finishes", email: userEmail, mailer: slowMailService{delay: time.Hour},
			wantLog: []string{"failed to send password reset request email", "user 42", context.DeadlineExceeded.Error()},
		},
		{name: "SSO user", email: ssoEmail},
		{name: "unknown email", email: unknownEmail},
		{
			name: "send fails", email: userEmail, mailer: slowMailService{delay: 30 * time.Second, err: errors.New("mail server unreachable")},
			wantLog: []string{"failed to send password reset request email", "user 42", "mail server unreachable"},
		},
		{
			name: "send panics", email: userEmail, mailer: slowMailService{delay: 30 * time.Second, panicValue: "boom"},
			wantLog: []string{"panic sending password reset request email", "boom", "slowMailService"},
		},
		{
			name: "user lookup fails", email: userEmail, lookupErr: errors.New("lookup failed"),
			wantLog: []string{"failed to send password reset request email", "lookup failed"},
		},
		{
			name: "saving the token fails", email: userEmail, insertErr: errors.New("insert failed"),
			wantLog: []string{"failed to send password reset request email", "user 42", "insert failed"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ds := new(mock.Store)
				ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
					return &fleet.AppConfig{SMTPSettings: &fleet.SMTPSettings{SMTPConfigured: true}}, nil
				}
				ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
					if tc.lookupErr != nil {
						return nil, tc.lookupErr
					}
					if email == unknownEmail {
						return nil, &notFoundError{}
					}
					return &fleet.User{ID: 42, Email: email, SSOEnabled: email == ssoEmail}, nil
				}
				ds.NewPasswordResetRequestFunc = func(ctx context.Context, req *fleet.PasswordResetRequest) (*fleet.PasswordResetRequest, error) {
					return req, tc.insertErr
				}
				var logs bytes.Buffer
				mailer := tc.mailer
				svc := &Service{
					ds:          ds,
					config:      config.TestConfig(),
					mailService: &mailer,
					clock:       clock.NewMockClock(),
					authz:       authz.Must(),
					logger:      slog.New(slog.NewTextHandler(&logs, nil)),
				}

				ctx, cancel := context.WithCancel(t.Context())
				start := time.Now()
				require.NoError(t, svc.RequestPasswordReset(ctx, tc.email))
				require.Equal(t, time.Second, time.Since(start))

				// The email must still go out after the request ends.
				cancel()
				time.Sleep(10 * time.Minute)
				synctest.Wait()

				assert.Equal(t, tc.wantSent, mailer.sentTo)
				if len(tc.wantLog) == 0 {
					assert.Empty(t, logs.String())
					return
				}
				assert.Equal(t, 1, strings.Count(logs.String(), "\n"), logs.String())
				for _, want := range tc.wantLog {
					assert.Contains(t, logs.String(), want)
				}
				assert.NotContains(t, logs.String(), tc.email)
			})
		})
	}
}

func TestPerformRequiredPasswordReset(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	svc, ctx := newTestService(t, ds, nil, nil)

	createTestUsers(t, ds)

	for _, tt := range testUsers {
		t.Run(tt.Email, func(t *testing.T) {
			user, err := ds.UserByEmail(context.Background(), tt.Email)
			require.Nil(t, err)

			_, err = svc.RequirePasswordReset(test.UserContext(ctx, test.UserAdmin), user.ID, true)
			require.Nil(t, err)

			ctx = refreshCtx(t, ctx, user, ds, nil)

			session, err := ds.NewSession(context.Background(), user.ID, 8)
			require.Nil(t, err)
			ctx = refreshCtx(t, ctx, user, ds, session)

			// should error when reset not required
			_, err = svc.RequirePasswordReset(ctx, user.ID, false)
			require.Nil(t, err)
			ctx = refreshCtx(t, ctx, user, ds, session)
			_, err = svc.PerformRequiredPasswordReset(ctx, test.GoodPassword2)
			require.NotNil(t, err)

			_, err = svc.RequirePasswordReset(ctx, user.ID, true)
			require.Nil(t, err)
			ctx = refreshCtx(t, ctx, user, ds, session)

			// should error when using same password
			_, err = svc.PerformRequiredPasswordReset(ctx, tt.PlaintextPassword)
			require.Equal(t, "validation failed: new_password Cannot reuse old password", err.Error())

			// should succeed with good new password
			u, err := svc.PerformRequiredPasswordReset(ctx, test.GoodPassword2)
			require.Nil(t, err)
			assert.False(t, u.AdminForcedPasswordReset)

			ctx = context.Background()

			// Now user should be able to login with new password
			u, _, err = svc.Login(ctx, tt.Email, test.GoodPassword2, false)
			require.Nil(t, err)
			assert.False(t, u.AdminForcedPasswordReset)
		})
	}
}

func TestResetPassword(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	svc, ctx := newTestService(t, ds, nil, nil)
	createTestUsers(t, ds)
	passwordResetTests := []struct {
		token       string
		newPassword string
		wantErr     error
	}{
		{ // all good
			token:       "abcd",
			newPassword: test.GoodPassword2,
		},
		{ // prevent reuse
			token:       "abcd",
			newPassword: test.GoodPassword2,
			wantErr:     fleet.NewInvalidArgumentError("new_password", "Cannot reuse old password"),
		},
		{ // bad token
			token:       "dcbaz",
			newPassword: test.GoodPassword,
			wantErr:     fleet.NewAuthFailedError("invalid password reset token"),
		},
		{ // missing token
			newPassword: test.GoodPassword,
			wantErr:     fleet.NewInvalidArgumentError("token", "Token cannot be empty field"),
		},
	}

	for _, tt := range passwordResetTests {
		t.Run("", func(t *testing.T) {
			request := &fleet.PasswordResetRequest{
				UpdateCreateTimestamps: fleet.UpdateCreateTimestamps{
					CreateTimestamp: fleet.CreateTimestamp{
						CreatedAt: time.Now(),
					},
					UpdateTimestamp: fleet.UpdateTimestamp{
						UpdatedAt: time.Now(),
					},
				},
				ExpiresAt: time.Now().Add(time.Hour * 24),
				UserID:    1,
				Token:     "abcd",
			}
			_, err := ds.NewPasswordResetRequest(context.Background(), request)
			assert.Nil(t, err)

			serr := svc.ResetPassword(test.UserContext(ctx, &fleet.User{ID: 1}), tt.token, tt.newPassword)
			if tt.wantErr != nil {
				assert.Equal(t, tt.wantErr.Error(), ctxerr.Cause(serr).Error())
			} else {
				assert.Nil(t, serr)
			}
		})
	}
}

// TestResetPasswordConcurrent verifies that a single password reset token can be
// consumed by at most one concurrent request. Firing many requests with the same
// valid token and distinct new passwords must result in exactly one success; the
// rest must fail because the token has already been consumed.
func TestResetPasswordConcurrent(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	svc, ctx := newTestService(t, ds, nil, nil)
	createTestUsers(t, ds)

	const token = "concurrent-reset-token"
	_, err := ds.NewPasswordResetRequest(t.Context(), &fleet.PasswordResetRequest{
		ExpiresAt: time.Now().Add(time.Hour * 24),
		UserID:    1,
		Token:     token,
	})
	require.NoError(t, err)

	const n = 10
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Each request sets a distinct new password so none is rejected by
			// the "cannot reuse old password" check.
			pw := fmt.Sprintf("racePassword%d!", i)
			<-start
			errs[i] = svc.ResetPassword(ctx, token, pw)
		}(i)
	}
	close(start)
	wg.Wait()

	var succeeded int
	for _, e := range errs {
		if e == nil {
			succeeded++
		}
	}
	require.Equal(t, 1, succeeded, "exactly one concurrent reset should succeed for a single-use token")
}

// TestResetPasswordTokenSurvivesRejection verifies that a reset request rejected by
// validation (a password that is too weak, or a reused current password) does NOT
// consume the token. The user can retry with the same token and a valid password.
// This guards the deliberate ordering in ResetPassword: the token is consumed only
// after all read-only validation has passed.
func TestResetPasswordTokenSurvivesRejection(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	svc, ctx := newTestService(t, ds, nil, nil)
	createTestUsers(t, ds) // user ID 1's current password is test.GoodPassword

	const token = "survives-rejection-token"
	_, err := ds.NewPasswordResetRequest(t.Context(), &fleet.PasswordResetRequest{
		ExpiresAt: time.Now().Add(time.Hour * 24),
		UserID:    1,
		Token:     token,
	})
	require.NoError(t, err)

	// A password that fails the strength requirements is rejected before consuming the token.
	require.Error(t, svc.ResetPassword(ctx, token, "short"))

	// A password that satisfies the strength requirements but is too long for bcrypt to
	// hash is rejected before consuming the token. Hashing happens after the strength
	// check, so without hashing-before-consume this rejection would burn the token.
	tooLong := "aA1!" + strings.Repeat("x", 60) // 64 chars: has a number and symbol, exceeds bcrypt's limit
	require.Error(t, svc.ResetPassword(ctx, token, tooLong))

	// Reusing the current password is rejected before consuming the token.
	require.Error(t, svc.ResetPassword(ctx, token, test.GoodPassword))

	// The token was not burned by the rejected attempts: a valid new password succeeds.
	require.NoError(t, svc.ResetPassword(ctx, token, test.GoodPassword2))

	// After a successful reset the token is consumed and can no longer be used.
	require.Error(t, svc.ResetPassword(ctx, token, test.GoodPassword))
}

func refreshCtx(t *testing.T, ctx context.Context, user *fleet.User, ds fleet.Datastore, session *fleet.Session) context.Context {
	reloadedUser, err := ds.UserByEmail(ctx, user.Email)
	require.NoError(t, err)

	return viewer.NewContext(ctx, viewer.Viewer{User: reloadedUser, Session: session})
}

func TestAuthenticatedUser(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)

	createTestUsers(t, ds)
	svc, ctx := newTestService(t, ds, nil, nil)
	admin1, err := ds.UserByEmail(context.Background(), "admin1@example.com")
	require.NoError(t, err)
	admin1Session, err := ds.NewSession(context.Background(), admin1.ID, 8)
	require.NoError(t, err)

	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin1, Session: admin1Session})
	user, err := svc.AuthenticatedUser(ctx)
	assert.Nil(t, err)
	assert.Equal(t, user, admin1)
}

func TestIsAdminOfTheModifiedTeams(t *testing.T) {
	type teamWithRole struct {
		teamID uint
		role   string
	}
	type roles struct {
		global *string
		teams  []teamWithRole
	}
	for _, tc := range []struct {
		name string
		// actionUserRoles are the roles of the user executing the role change action.
		actionUserRoles roles
		// targetUserOriginalTeams are the original teams the target user belongs to.
		targetUserOriginalTeams []teamWithRole
		// targetUserNewTeams are the new teams the target user will be added to.
		targetUserNewTeams []teamWithRole

		expected bool
	}{
		{
			name: "global-admin-allmighty",
			actionUserRoles: roles{
				global: ptr.String(fleet.RoleAdmin),
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: true,
		},
		{
			name: "global-maintainer-cannot-modify-team-users",
			actionUserRoles: roles{
				global: ptr.String(fleet.RoleMaintainer),
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleMaintainer,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-of-original-and-new",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleAdmin,
					},
					{
						teamID: 2,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: true,
		},
		{
			name: "team-admin-of-one-original-and-leave-other-team-unmodified",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleMaintainer,
					},
					{
						teamID: 2,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleMaintainer,
				},
				{
					teamID: 2,
					role:   fleet.RoleMaintainer,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleMaintainer,
				},
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: true,
		},
		{
			name: "team-admin-of-original-only",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleAdmin,
					},
					{
						teamID: 2,
						role:   fleet.RoleMaintainer,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-of-new-only",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleObserver,
					},
					{
						teamID: 2,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-but-new-another-team-observer",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
				{
					teamID: 2,
					role:   fleet.RoleObserver,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-but-new-another-team-admin",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-but-original-another-team",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-but-change-role-another-team",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
				{
					teamID: 2,
					role:   fleet.RoleMaintainer,
				},
			},
			expected: false,
		},
		{
			name: "team-admin-of-one-original-only",
			actionUserRoles: roles{
				teams: []teamWithRole{
					{
						teamID: 1,
						role:   fleet.RoleMaintainer,
					},
					{
						teamID: 2,
						role:   fleet.RoleAdmin,
					},
				},
			},
			targetUserOriginalTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleMaintainer,
				},
				{
					teamID: 2,
					role:   fleet.RoleMaintainer,
				},
			},
			targetUserNewTeams: []teamWithRole{
				{
					teamID: 1,
					role:   fleet.RoleAdmin,
				},
				{
					teamID: 2,
					role:   fleet.RoleAdmin,
				},
			},
			expected: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userTeamsFn := func(twr []teamWithRole) []fleet.UserTeam {
				var userTeams []fleet.UserTeam
				for _, ot := range twr {
					userTeams = append(userTeams, fleet.UserTeam{
						Team: fleet.Team{ID: ot.teamID},
						Role: ot.role,
					})
				}
				return userTeams
			}

			actionUserTeams := userTeamsFn(tc.actionUserRoles.teams)
			originalUserTeams := userTeamsFn(tc.targetUserOriginalTeams)
			newUserTeams := userTeamsFn(tc.targetUserNewTeams)

			result := isAdminOfTheModifiedTeams(
				&fleet.User{
					GlobalRole: tc.actionUserRoles.global,
					Teams:      actionUserTeams,
				},
				originalUserTeams,
				newUserTeams,
			)
			require.Equal(t, tc.expected, result)
		})
	}
}

// TestAdminAddRoleOtherTeam is an explicit test to check that
// that an admin cannot add itself to another team.
func TestTeamAdminAddRoleOtherTeam(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// adminTeam2 is a team admin of team with ID=2.
	adminTeam2 := &fleet.User{
		ID: 1,
		Teams: []fleet.UserTeam{
			{
				Team: fleet.Team{ID: 2},
				Role: fleet.RoleAdmin,
			},
		},
	}

	ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
		if id != 1 {
			return nil, newNotFoundError()
		}
		return adminTeam2, nil
	}
	ds.SaveUserFunc = func(ctx context.Context, user *fleet.User) error {
		return nil
	}

	ctx = viewer.NewContext(ctx, viewer.Viewer{User: adminTeam2})
	require.NoError(t, adminTeam2.SetPassword("p4ssw0rd.1337", 10, 10))

	// adminTeam2 tries to add itself to team with ID=3 as admin.
	_, err := svc.ModifyUser(ctx, adminTeam2.ID, fleet.UserPayload{
		Teams: &[]fleet.UserTeam{
			{
				Team: fleet.Team{ID: 2},
				Role: fleet.RoleAdmin,
			},
			{
				Team: fleet.Team{ID: 3},
				Role: fleet.RoleAdmin,
			},
		},
	})
	require.Equal(t, (&authz.Forbidden{}).Error(), err.Error())
	require.False(t, ds.SaveUserFuncInvoked)
}

func testUsersCreateUserWithAPIOnly(t *testing.T, ds *mysql.Datastore) {
	svc, ctx := newTestService(t, ds, nil, nil)

	host, err := ds.NewHost(ctx, &fleet.Host{
		UUID:          "uuid-42",
		OsqueryHostID: ptr.String("osquery_host_id-42"),
	})
	require.NoError(t, err)

	// Create admin user.
	admin := &fleet.User{
		Name:       "Fleet Admin",
		Email:      "admin@foo.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	}
	err = admin.SetPassword(test.GoodPassword, 10, 10)
	require.NoError(t, err)
	admin, err = ds.NewUser(ctx, admin)
	require.NoError(t, err)

	// As the admin, create a new API-only user.
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})
	apiOnlyUser, sessionKey, err := svc.CreateUser(ctx, fleet.UserPayload{
		Name:       ptr.String("Some Observer"),
		Email:      ptr.String("some-observer@email.com"),
		Password:   ptr.String(test.GoodPassword),
		GlobalRole: ptr.String(fleet.RoleObserver),
		APIOnly:    ptr.Bool(true),
	})
	require.NoError(t, err)
	require.NotNil(t, sessionKey)
	require.NotEmpty(t, *sessionKey)

	sessions, err := svc.GetInfoAboutSessionsForUser(ctx, apiOnlyUser.ID)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	session := sessions[0]
	require.Equal(t, *sessionKey, session.Key)

	refreshCtx(t, ctx, apiOnlyUser, ds, session)

	hosts, err := svc.ListHosts(ctx, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, host.ID, hosts[0].ID)
}

type adminTestUserOpts struct {
	id         uint
	email      string
	globalRole string
	apiOnly    bool
}

func newAdminTestUser(opts *adminTestUserOpts) *fleet.User {
	user := &fleet.User{
		ID:         1,
		Email:      "admin@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
		APIOnly:    false,
	}
	if opts != nil {
		if opts.id != 0 {
			user.ID = opts.id
		}
		if opts.email != "" {
			user.Email = opts.email
		}
		if opts.globalRole != "" {
			user.GlobalRole = ptr.String(opts.globalRole)
		}
		user.APIOnly = opts.apiOnly
	}
	return user
}

func setupAdminTestContext(t *testing.T, adminUser *fleet.User) (*mock.Store, fleet.Service, context.Context) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: adminUser})
	return ds, svc, ctx
}

func TestDeleteUserLastAdminProtection(t *testing.T) {
	t.Run("prevents deleting last global admin", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return adminUser, nil
		}
		ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
			return fleet.ErrLastGlobalAdmin
		}

		_, err := svc.DeleteUser(ctx, adminUser.ID)
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Contains(t, err.Error(), "cannot delete the last global admin")
	})

	t.Run("allows deleting admin when multiple admins exist", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return adminUser, nil
		}
		ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
			return nil
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		_, err := svc.DeleteUser(ctx, adminUser.ID)
		require.NoError(t, err)
		assert.True(t, ds.DeleteUserIfNotLastAdminFuncInvoked)
	})

	t.Run("prevents deleting last global admin even if api-only user", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		apiOnlyAdmin := newAdminTestUser(&adminTestUserOpts{
			id:      2,
			email:   "api-admin@example.com",
			apiOnly: true,
		})
		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return apiOnlyAdmin, nil
		}
		ds.DeleteUserIfNotLastAdminFunc = func(ctx context.Context, id uint) error {
			return fleet.ErrLastGlobalAdmin
		}

		_, err := svc.DeleteUser(ctx, apiOnlyAdmin.ID)
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Contains(t, err.Error(), "cannot delete the last global admin")
	})

	t.Run("allows deleting non-admin user", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		maintainerUser := newAdminTestUser(&adminTestUserOpts{
			id:         3,
			email:      "maintainer@example.com",
			globalRole: fleet.RoleMaintainer,
		})
		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return maintainerUser, nil
		}
		ds.DeleteUserFunc = func(ctx context.Context, id uint) error {
			return nil
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		_, err := svc.DeleteUser(ctx, maintainerUser.ID)
		require.NoError(t, err)
		assert.True(t, ds.DeleteUserFuncInvoked)
		assert.False(t, ds.DeleteUserIfNotLastAdminFuncInvoked)
	})
}

func TestModifyUserLastAdminProtection(t *testing.T) {
	// setupModifyUserMocks sets up common mocks needed for ModifyUser tests.
	setupModifyUserMocks := func(ds *mock.Store, targetUser *fleet.User) {
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return targetUser, nil
		}
	}

	t.Run("prevents demoting last global admin via global_role change", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)
		setupModifyUserMocks(ds, adminUser)
		ds.SaveUserIfNotLastAdminFunc = func(ctx context.Context, u *fleet.User) error {
			return fleet.ErrLastGlobalAdmin
		}

		_, err := svc.ModifyUser(ctx, adminUser.ID, fleet.UserPayload{
			GlobalRole: ptr.String(fleet.RoleMaintainer),
		})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Contains(t, err.Error(), "cannot demote the last global admin")
	})

	t.Run("prevents demoting last global admin via teams assignment", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)
		setupModifyUserMocks(ds, adminUser)
		ds.SaveUserIfNotLastAdminFunc = func(ctx context.Context, u *fleet.User) error {
			return fleet.ErrLastGlobalAdmin
		}
		ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
			return []*fleet.TeamSummary{{ID: 1}}, nil
		}

		teams := []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}
		_, err := svc.ModifyUser(ctx, adminUser.ID, fleet.UserPayload{
			Teams: &teams,
		})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Contains(t, err.Error(), "cannot demote the last global admin")
	})

	t.Run("allows demoting admin when multiple admins exist", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)
		setupModifyUserMocks(ds, adminUser)
		ds.SaveUserIfNotLastAdminFunc = func(ctx context.Context, u *fleet.User) error {
			return nil
		}
		_, err := svc.ModifyUser(ctx, adminUser.ID, fleet.UserPayload{
			GlobalRole: ptr.String(fleet.RoleMaintainer),
		})
		require.NoError(t, err)
	})

	t.Run("allows changing admin to admin (no demotion)", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)
		setupModifyUserMocks(ds, adminUser)
		ds.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
			return nil
		}
		_, err := svc.ModifyUser(ctx, adminUser.ID, fleet.UserPayload{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		})
		require.NoError(t, err)
		// SaveUserIfNotLastAdmin should NOT have been called since role isn't changing
		assert.False(t, ds.SaveUserIfNotLastAdminFuncInvoked)
	})

	t.Run("prevents demoting last global admin even if api-only user", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		apiOnlyAdmin := newAdminTestUser(&adminTestUserOpts{
			id:      2,
			email:   "api-admin@example.com",
			apiOnly: true,
		})
		setupModifyUserMocks(ds, apiOnlyAdmin)
		ds.SaveUserIfNotLastAdminFunc = func(ctx context.Context, u *fleet.User) error {
			return fleet.ErrLastGlobalAdmin
		}

		_, err := svc.ModifyUser(ctx, apiOnlyAdmin.ID, fleet.UserPayload{
			GlobalRole: ptr.String(fleet.RoleMaintainer),
		})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Contains(t, err.Error(), "cannot demote the last global admin")
	})
}

func TestModifyUserAPIOnlyStatusProtection(t *testing.T) {
	setupModifyUserMocks := func(ds *mock.Store, targetUser *fleet.User) {
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return targetUser, nil
		}
	}

	t.Run("cannot promote non-API user to API-only via api_only:true", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		regularUser := newAdminTestUser(&adminTestUserOpts{id: 2, email: "regular@example.com", apiOnly: false})
		ds, svc, ctx := setupAdminTestContext(t, adminUser)
		setupModifyUserMocks(ds, regularUser)

		_, err := svc.ModifyUser(ctx, regularUser.ID, fleet.UserPayload{APIOnly: new(true)})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
	})

	t.Run("cannot demote API-only user to non-API via api_only:false", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		apiUser := newAdminTestUser(&adminTestUserOpts{id: 2, email: "api@example.com", apiOnly: true})
		ds, svc, ctx := setupAdminTestContext(t, adminUser)
		setupModifyUserMocks(ds, apiUser)

		_, err := svc.ModifyUser(ctx, apiUser.ID, fleet.UserPayload{APIOnly: new(false)})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
	})
}

func TestPasswordChangeClearsTokensAndSessions(t *testing.T) {
	t.Run("ModifyUser with new password clears reset tokens, email changes, and sessions", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		err := adminUser.SetPassword(test.GoodPassword, 10, 10)
		require.NoError(t, err)

		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			return adminUser, nil
		}
		ds.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
			return nil
		}
		var deletedPasswordResetForUserID uint
		ds.DeletePasswordResetRequestsForUserFunc = func(ctx context.Context, userID uint) error {
			deletedPasswordResetForUserID = userID
			return nil
		}

		var deletedEmailChangesForUserID uint
		ds.DeletePendingEmailChangesFunc = func(ctx context.Context, userID uint) error {
			deletedEmailChangesForUserID = userID
			return nil
		}

		var destroyedSessionsForUserID uint
		ds.DestroyAllSessionsForUserFunc = func(ctx context.Context, userID uint) error {
			destroyedSessionsForUserID = userID
			return nil
		}

		_, err = svc.ModifyUser(ctx, adminUser.ID, fleet.UserPayload{
			Password:    ptr.String(test.GoodPassword),
			NewPassword: ptr.String(test.GoodPassword2),
		})
		require.NoError(t, err)

		assert.True(t, ds.DeletePasswordResetRequestsForUserFuncInvoked, "DeletePasswordResetRequestsForUser should be called")
		assert.Equal(t, adminUser.ID, deletedPasswordResetForUserID, "should delete password reset tokens for the correct user")
		assert.Equal(t, adminUser.ID, deletedEmailChangesForUserID, "should delete pending email changes for the correct user")

		assert.True(t, ds.DestroyAllSessionsForUserFuncInvoked, "DestroyAllSessionsForUser should be called")
		assert.Equal(t, adminUser.ID, destroyedSessionsForUserID, "should destroy sessions for the correct user")
	})

	t.Run("ChangePassword clears reset tokens, email changes, and sessions", func(t *testing.T) {
		adminUser := newAdminTestUser(nil)
		err := adminUser.SetPassword(test.GoodPassword, 10, 10)
		require.NoError(t, err)

		ds, svc, ctx := setupAdminTestContext(t, adminUser)

		ds.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
			return nil
		}

		var deletedPasswordResetForUserID uint
		ds.DeletePasswordResetRequestsForUserFunc = func(ctx context.Context, userID uint) error {
			deletedPasswordResetForUserID = userID
			return nil
		}

		var deletedEmailChangesForUserID uint
		ds.DeletePendingEmailChangesFunc = func(ctx context.Context, userID uint) error {
			deletedEmailChangesForUserID = userID
			return nil
		}

		var destroyedSessionsForUserID uint
		ds.DestroyAllSessionsForUserFunc = func(ctx context.Context, userID uint) error {
			destroyedSessionsForUserID = userID
			return nil
		}

		err = svc.ChangePassword(ctx, test.GoodPassword, test.GoodPassword2)
		require.NoError(t, err)

		assert.True(t, ds.DeletePasswordResetRequestsForUserFuncInvoked, "DeletePasswordResetRequestsForUser should be called")
		assert.Equal(t, adminUser.ID, deletedPasswordResetForUserID, "should delete password reset tokens for the correct user")
		assert.Equal(t, adminUser.ID, deletedEmailChangesForUserID, "should delete pending email changes for the correct user")

		assert.True(t, ds.DestroyAllSessionsForUserFuncInvoked, "DestroyAllSessionsForUser should be called")
		assert.Equal(t, adminUser.ID, destroyedSessionsForUserID, "should destroy sessions for the correct user")
	})

	t.Run("ResetPassword clears reset tokens and sessions", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil)

		targetUser := &fleet.User{
			ID:    42,
			Email: "user@example.com",
		}
		err := targetUser.SetPassword(test.GoodPassword, 10, 10)
		require.NoError(t, err)

		resetToken := "valid-reset-token" // #nosec G101 - test data
		ds.FindPasswordResetByTokenFunc = func(ctx context.Context, token string) (*fleet.PasswordResetRequest, error) {
			if token == resetToken {
				return &fleet.PasswordResetRequest{
					UserID: targetUser.ID,
					Token:  token,
				}, nil
			}
			return nil, errors.New("token not found")
		}

		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			if id == targetUser.ID {
				return targetUser, nil
			}
			return nil, errors.New("user not found")
		}

		// Consuming the token, saving the password, and clearing the user's other reset
		// links and sessions now happen atomically inside the datastore, so the service
		// delegates to a single ResetPassword call.
		var (
			passedToken string
			passedUser  *fleet.User
		)
		ds.ResetPasswordFunc = func(ctx context.Context, token string, u *fleet.User) error {
			passedToken = token
			passedUser = u
			return nil
		}

		err = svc.ResetPassword(ctx, resetToken, test.GoodPassword2)
		require.NoError(t, err)

		require.True(t, ds.ResetPasswordFuncInvoked, "ResetPassword should be called")
		assert.Equal(t, resetToken, passedToken, "should consume the provided token")
		require.NotNil(t, passedUser)
		assert.Equal(t, targetUser.ID, passedUser.ID, "should reset the correct user")
		// The password must already be hashed before it reaches the datastore transaction.
		require.NoError(t, passedUser.ValidatePassword(test.GoodPassword2), "new password should be hashed before the reset transaction")
	})

	t.Run("PerformRequiredPasswordReset clears other sessions but keeps current", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil)

		targetUser := &fleet.User{
			ID:                       42,
			Email:                    "user@example.com",
			AdminForcedPasswordReset: true,
		}
		err := targetUser.SetPassword(test.GoodPassword, 10, 10)
		require.NoError(t, err)

		currentSession := &fleet.Session{ID: 1, UserID: targetUser.ID}
		otherSession := &fleet.Session{ID: 2, UserID: targetUser.ID}

		// CanPerformPasswordReset requires a session to be present.
		ctx = viewer.NewContext(ctx, viewer.Viewer{
			User:    targetUser,
			Session: currentSession,
		})

		ds.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
			return nil
		}

		var deletedPasswordResetForUserID uint
		ds.DeletePasswordResetRequestsForUserFunc = func(ctx context.Context, userID uint) error {
			deletedPasswordResetForUserID = userID
			return nil
		}

		var deletedEmailChangesForUserID uint
		ds.DeletePendingEmailChangesFunc = func(ctx context.Context, userID uint) error {
			deletedEmailChangesForUserID = userID
			return nil
		}

		ds.ListSessionsForUserFunc = func(ctx context.Context, userID uint) ([]*fleet.Session, error) {
			return []*fleet.Session{currentSession, otherSession}, nil
		}

		var destroyedSessionIDs []uint
		ds.DestroySessionFunc = func(ctx context.Context, s *fleet.Session) error {
			destroyedSessionIDs = append(destroyedSessionIDs, s.ID)
			return nil
		}

		_, err = svc.PerformRequiredPasswordReset(ctx, test.GoodPassword2)
		require.NoError(t, err)

		assert.True(t, ds.DeletePasswordResetRequestsForUserFuncInvoked, "DeletePasswordResetRequestsForUser should be called")
		assert.Equal(t, targetUser.ID, deletedPasswordResetForUserID, "should delete password reset tokens for the correct user")
		assert.Equal(t, targetUser.ID, deletedEmailChangesForUserID, "should delete pending email changes for the correct user")

		assert.False(t, ds.DestroyAllSessionsForUserFuncInvoked, "DestroyAllSessionsForUser should NOT be called")
		assert.True(t, ds.ListSessionsForUserFuncInvoked, "ListSessionsForUser should be called")
		assert.True(t, ds.DestroySessionFuncInvoked, "DestroySession should be called")
		assert.Equal(t, []uint{otherSession.ID}, destroyedSessionIDs, "should only destroy the other session, not the current one")
	})
}

// TestListUsersFiltersTeamsToRequesterScope verifies that a team-scoped admin
// listing users does not receive team memberships (IDs/names/roles) for teams
// the requester has no role in. Regression test for the cross-team data
// exposure on GET /api/latest/fleet/users for shared multi-team users.
func TestListUsersFiltersTeamsToRequesterScope(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// A user shared across team 1 and team 2, as returned by the datastore
	// (ds.ListUsers always loads the user's full team list).
	sharedUserTeams := []fleet.UserTeam{
		{Team: fleet.Team{ID: 1, Name: "Team 1"}, Role: fleet.RoleObserver},
		{Team: fleet.Team{ID: 2, Name: "Team 2"}, Role: fleet.RoleObserver},
	}
	ds.ListUsersFunc = func(ctx context.Context, opt fleet.UserListOptions) ([]*fleet.User, error) {
		return []*fleet.User{{
			ID:    10,
			Teams: append([]fleet.UserTeam{}, sharedUserTeams...),
		}}, nil
	}

	// Requester is an admin of team 1 only, listing users of team 1.
	teamOneAdmin := &fleet.User{
		ID:    1,
		Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}},
	}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: teamOneAdmin})

	resp, err := listUsersEndpoint(ctx, &listUsersRequest{
		ListOptions: fleet.UserListOptions{TeamID: 1},
	}, svc)
	require.NoError(t, err)

	lr, ok := resp.(listUsersResponse)
	require.True(t, ok)
	require.NoError(t, lr.Err)
	require.Len(t, lr.Users, 1)

	// The requester must only see team 1 (in scope), never team 2.
	require.Len(t, lr.Users[0].Teams, 1)
	require.Equal(t, uint(1), lr.Users[0].Teams[0].ID)
}

// TestListUsersGlobalRequesterSeesAllTeams verifies the filter does not strip
// teams for a global-role requester, who is authorized to see all teams.
func TestListUsersGlobalRequesterSeesAllTeams(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	ds.ListUsersFunc = func(ctx context.Context, opt fleet.UserListOptions) ([]*fleet.User, error) {
		return []*fleet.User{{
			ID: 10,
			Teams: []fleet.UserTeam{
				{Team: fleet.Team{ID: 1, Name: "Team 1"}, Role: fleet.RoleObserver},
				{Team: fleet.Team{ID: 2, Name: "Team 2"}, Role: fleet.RoleObserver},
			},
		}}, nil
	}

	ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})

	resp, err := listUsersEndpoint(ctx, &listUsersRequest{}, svc)
	require.NoError(t, err)

	lr, ok := resp.(listUsersResponse)
	require.True(t, ok)
	require.NoError(t, lr.Err)
	require.Len(t, lr.Users, 1)
	require.Len(t, lr.Users[0].Teams, 2)
}

// TestListUsersComputesStatus verifies that listing users stamps each user's
// computed status, and that it is computed from the user's full team
// memberships BEFORE they are stripped to the requester's scope (so a user
// whose only teams are outside the requester's scope isn't misreported as
// having no access).
func TestListUsersComputesStatus(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	now := time.Now() //nolint:staticcheck // it is referenced.
	ds.ListUsersFunc = func(ctx context.Context, opt fleet.UserListOptions) ([]*fleet.User, error) {
		return []*fleet.User{
			{
				// recent login -> active
				ID:          10,
				GlobalRole:  new(fleet.RoleAdmin),
				LastLoginAt: new(now.Add(-24 * time.Hour)),
			},
			{
				// stale login -> inactive
				ID:          11,
				GlobalRole:  new(fleet.RoleAdmin),
				LastLoginAt: new(now.Add(-31 * 24 * time.Hour)),
			},
			{
				// no roles -> no access
				ID: 12,
			},
			{
				// only member of team 2, which is outside the requester's
				// scope: status must be computed from the full memberships
				// (inactive), not the stripped ones (which would be no access)
				ID:          13,
				Teams:       []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}},
				LastLoginAt: new(now.Add(-31 * 24 * time.Hour)),
			},
		}, nil
	}

	// Requester is an admin of team 1 only.
	teamOneAdmin := &fleet.User{
		ID:    1,
		Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}},
	}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: teamOneAdmin})

	resp, err := listUsersEndpoint(ctx, &listUsersRequest{
		ListOptions: fleet.UserListOptions{TeamID: 1},
	}, svc)
	require.NoError(t, err)

	lr, ok := resp.(listUsersResponse)
	require.True(t, ok)
	require.NoError(t, lr.Err)
	require.Len(t, lr.Users, 4)

	require.Equal(t, fleet.UserStatusActive, lr.Users[0].Status)
	require.Equal(t, fleet.UserStatusInactive, lr.Users[1].Status)
	require.Equal(t, fleet.UserStatusNoAccess, lr.Users[2].Status)
	require.Equal(t, fleet.UserStatusInactive, lr.Users[3].Status)
	// ...and team 2 was still stripped from the response.
	require.Empty(t, lr.Users[3].Teams)
}

func TestModifyUserEmailChangeMailFailures(t *testing.T) {
	adminUser := newAdminTestUser(nil)
	setup := func(t *testing.T, smtpConfigured bool, opts *TestServerOpts) (*mock.Store, fleet.Service, context.Context, *[]string) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: adminUser})

		var activities []string
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			activities = append(activities, activity.ActivityName())
			return nil
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{SMTPSettings: &fleet.SMTPSettings{SMTPConfigured: smtpConfigured}}, nil
		}
		stored := fleet.User{ID: 2, Email: "target@example.com", GlobalRole: new(fleet.RoleObserver)}
		ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
			u := stored
			return &u, nil
		}
		ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
			return nil, &notFoundErr{}
		}
		ds.InviteByEmailFunc = func(ctx context.Context, email string) (*fleet.Invite, error) {
			return nil, &notFoundErr{}
		}
		ds.SaveUserFunc = func(ctx context.Context, u *fleet.User) error {
			stored = *u
			return nil
		}
		ds.PendingEmailChangeFunc = func(ctx context.Context, userID uint, newEmail, token string) error { return nil }
		return ds, svc, ctx, &activities
	}
	payload := fleet.UserPayload{
		Email:      new("target-new@example.com"),
		GlobalRole: new(fleet.RoleMaintainer),
	}

	t.Run("fails before saving anything when email isn't set up", func(t *testing.T) {
		ds, svc, ctx, activities := setup(t, false, &TestServerOpts{})

		_, err := svc.ModifyUser(ctx, 2, payload)
		require.ErrorIs(t, err, errMailerRequiredForEmailChange)
		assert.False(t, ds.SaveUserFuncInvoked)
		assert.False(t, ds.PendingEmailChangeFuncInvoked)
		assert.Empty(t, *activities)
	})

	t.Run("saves nothing when the email can't be sent", func(t *testing.T) {
		cases := []struct {
			name    string
			payload fleet.UserPayload
		}{
			{"with a role change", payload},
			{"with a password change", fleet.UserPayload{Email: new("target-new@example.com"), NewPassword: new(test.GoodPassword2)}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				failingMailer := &mockMailService{SendEmailFn: func(e fleet.Email) error { return errors.New("mail server unreachable") }}
				ds, svc, ctx, activities := setup(t, true, &TestServerOpts{MailService: failingMailer})

				_, err := svc.ModifyUser(ctx, 2, c.payload)
				require.Error(t, err)
				assert.True(t, failingMailer.Invoked)
				assert.False(t, ds.SaveUserFuncInvoked)
				assert.False(t, ds.PendingEmailChangeFuncInvoked)
				assert.Empty(t, *activities)
			})
		}
	})

	t.Run("stores the token that was emailed", func(t *testing.T) {
		var emailedToken, storedToken string
		mailer := &mockMailService{SendEmailFn: func(e fleet.Email) error {
			emailedToken = e.Mailer.(*mail.ChangeEmailMailer).Token
			return nil
		}}
		ds, svc, ctx, _ := setup(t, true, &TestServerOpts{MailService: mailer})
		ds.PendingEmailChangeFunc = func(ctx context.Context, userID uint, newEmail, token string) error {
			storedToken = token
			return nil
		}

		_, err := svc.ModifyUser(ctx, 2, payload)
		require.NoError(t, err)
		require.NotEmpty(t, emailedToken)
		assert.Equal(t, emailedToken, storedToken)
	})
}
