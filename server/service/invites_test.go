package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mail"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	fleet_httptest "github.com/fleetdm/fleet/v4/server/test/httptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/guregu/null.v3"
)

func TestInviteNewUserMock(t *testing.T) {
	ms := new(mock.Store)
	ms.UserByEmailFunc = mock.UserWithEmailNotFound()
	ms.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://acme.co"}}, nil
	}

	ms.NewInviteFunc = func(ctx context.Context, i *fleet.Invite) (*fleet.Invite, error) {
		return i, nil
	}
	mailer := &mockMailService{SendEmailFn: func(e fleet.Email) error { return nil }}

	svc := validationMiddleware{&Service{
		ds:          ms,
		config:      config.TestConfig(),
		mailService: mailer,
		clock:       clock.NewMockClock(),
		authz:       authz.Must(),
	}, ms, nil}

	payload := fleet.InvitePayload{
		Email: ptr.String("user@acme.co"),
	}

	payload.SSOEnabled = ptr.Bool(true)
	payload.MFAEnabled = ptr.Bool(true)
	_, err := svc.InviteNewUser(test.UserContext(context.Background(), test.UserAdmin), payload)
	require.Error(t, err)

	payload.SSOEnabled = nil
	_, err = svc.InviteNewUser(test.UserContext(context.Background(), test.UserAdmin), payload)
	require.ErrorContains(t, err, "license")

	// happy path
	invite, err := svc.InviteNewUser(license.NewContext(test.UserContext(context.Background(), test.UserAdmin), &fleet.LicenseInfo{Tier: fleet.TierPremium}), payload)
	require.Nil(t, err)
	assert.Equal(t, test.UserAdmin.ID, invite.InvitedBy)
	assert.True(t, ms.NewInviteFuncInvoked)
	assert.True(t, ms.AppConfigFuncInvoked)
	assert.True(t, mailer.Invoked)

	ms.UserByEmailFunc = mock.UserByEmailWithUser(new(fleet.User))
	_, err = svc.InviteNewUser(test.UserContext(context.Background(), test.UserAdmin), payload)
	require.NotNil(t, err, "should err if the user we're inviting already exists")
}

func TestInviteNewUserStoresEmailedToken(t *testing.T) {
	ds := new(mock.Store)
	ds.UserByEmailFunc = mock.UserWithEmailNotFound()
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://acme.co"}}, nil
	}
	var storedToken string
	ds.NewInviteFunc = func(ctx context.Context, i *fleet.Invite) (*fleet.Invite, error) {
		storedToken = i.Token
		return i, nil
	}
	var emailedToken string
	mailer := &mockMailService{SendEmailFn: func(e fleet.Email) error {
		emailedToken = e.Mailer.(*mail.InviteMailer).Token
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

	_, err := svc.InviteNewUser(test.UserContext(t.Context(), test.UserAdmin), fleet.InvitePayload{Email: new("user@acme.co")})
	require.NoError(t, err)
	require.NotEmpty(t, emailedToken)
	assert.Equal(t, emailedToken, storedToken)
}

func TestUpdateInvite(t *testing.T) {
	ms := new(mock.Store)
	ms.InviteFunc = func(ctx context.Context, id uint) (*fleet.Invite, error) {
		if id != 1 {
			return nil, sql.ErrNoRows
		}

		return &fleet.Invite{
			ID:         1,
			Name:       "John Appleseed",
			Email:      "john_appleseed@example.com",
			SSOEnabled: true,
			GlobalRole: null.NewString("observer", true),
		}, nil
	}
	ms.UpdateInviteFunc = func(ctx context.Context, id uint, i *fleet.Invite) (*fleet.Invite, error) {
		return nil, nil
	}

	mailer := &mockMailService{SendEmailFn: func(e fleet.Email) error { return nil }}

	svc := validationMiddleware{&Service{
		ds:          ms,
		config:      config.TestConfig(),
		mailService: mailer,
		clock:       clock.NewMockClock(),
		authz:       authz.Must(),
	}, ms, nil}

	// email is the same
	payload := fleet.InvitePayload{
		Name:  ptr.String("Johnny Appleseed"),
		Email: ptr.String("john_appleseed@example.com"),
	}

	ctx := test.UserContext(context.Background(), test.UserAdmin)

	// update the invite (email is the same)
	_, err := svc.UpdateInvite(ctx, 1, payload)
	require.NoError(t, err)
	require.True(t, ms.InviteFuncInvoked)

	payload = fleet.InvitePayload{MFAEnabled: ptr.Bool(true)}
	_, err = svc.UpdateInvite(ctx, 1, payload)
	require.Error(t, err)

	payload = fleet.InvitePayload{MFAEnabled: ptr.Bool(true), SSOEnabled: ptr.Bool(false)}
	_, err = svc.UpdateInvite(ctx, 1, payload)
	require.ErrorContains(t, err, "license")

	ms.UpdateInviteFuncInvoked = false
	ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	_, err = svc.UpdateInvite(ctx, 1, payload)
	require.NoError(t, err)
	require.True(t, ms.UpdateInviteFuncInvoked)
}

func TestConsoleOIDCInvitations(t *testing.T) {
	cfg := config.TestConfig()
	cfg.Auth.OIDCIssuer = "https://idp.example.test"
	ds := new(mock.Store)
	ds.UserByEmailFunc = mock.UserWithEmailNotFound()
	invite := fleet.Invite{
		ID: 42, Email: "invitee@example.test", SSOEnabled: true,
		GlobalRole: null.StringFrom(fleet.RoleObserver),
		CreatedAt:  time.Now(),
	}
	ds.InviteFunc = func(context.Context, uint) (*fleet.Invite, error) {
		storedInvite := invite
		return &storedInvite, nil
	}
	ds.InviteByTokenFunc = func(_ context.Context, token string) (*fleet.Invite, error) {
		if token != "test-token" {
			return nil, sql.ErrNoRows
		}
		return &invite, nil
	}
	ds.UpdateInviteFunc = func(_ context.Context, _ uint, updated *fleet.Invite) (*fleet.Invite, error) {
		invite = *updated
		return updated, nil
	}
	opts := &TestServerOpts{FleetConfig: &cfg, SkipCreateTestUsers: true}
	svc, ctx := NewTestService(t, ds, cfg, opts)
	admin := test.UserContext(ctx, test.UserAdmin)
	const message = "OpenID Connect requires an existing Fleet user with a subject mapping"
	payload := fleet.InvitePayload{Email: new(invite.Email), SSOEnabled: new(true)}
	_, err := svc.InviteNewUser(admin, payload)
	require.ErrorContains(t, err, message)

	_, err = svc.UpdateInvite(admin, invite.ID, fleet.InvitePayload{SSOEnabled: new(true)})
	require.ErrorContains(t, err, message)
	_, err = svc.CreateUserFromInvite(ctx, fleet.UserPayload{
		Email: new(invite.Email), InviteToken: new("test-token"), Name: new("Invitee"),
		SSOInvite: new(true),
	})
	require.ErrorContains(t, err, message)

	_, server := RunServerForTestsWithServiceWithDS(t, ctx, ds, svc, opts)
	defer server.Close()
	verifyURL := server.URL + "/api/v1/fleet/invites/test-token"
	blocked, err := server.Client().Get(verifyURL)
	require.NoError(t, err)
	defer blocked.Body.Close()
	require.Equal(t, http.StatusUnprocessableEntity, blocked.StatusCode)
	var failure struct {
		Errors []struct {
			Name   string
			Reason string
		}
	}
	require.NoError(t, json.NewDecoder(blocked.Body).Decode(&failure))
	require.Len(t, failure.Errors, 1)
	require.Equal(t, "sso_enabled", failure.Errors[0].Name)
	require.Contains(t, failure.Errors[0].Reason, message)

	// A pending SSO invitation can be converted to a password invitation.
	updated, err := svc.UpdateInvite(admin, invite.ID, fleet.InvitePayload{SSOEnabled: new(false)})
	require.NoError(t, err)
	require.False(t, updated.SSOEnabled)
	converted, err := server.Client().Get(verifyURL)
	require.NoError(t, err)
	defer converted.Body.Close()
	require.Equal(t, http.StatusOK, converted.StatusCode)
	var pending verifyInviteResponse
	require.NoError(t, json.NewDecoder(converted.Body).Decode(&pending))
	require.NotNil(t, pending.Invite)
	require.Equal(t, uint(42), pending.Invite.ID)
	require.False(t, pending.Invite.SSOEnabled)
}

func TestConsoleOIDCInviteCutover(t *testing.T) {
	ds, conns := mysqltest.CreateNamedMySQLDSWithConns(t, "consoleOIDCInviteCutover")
	email := make(chan string, 1)
	mailer := &mockMailService{SendEmailFn: func(e fleet.Email) error {
		email <- e.Mailer.(*mail.InviteMailer).Token
		return nil
	}}
	request := func(server *httptest.Server, token, method, path string, body any, status int, result any) {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		headers := map[string]string{"Content-Type": "application/json"}
		if token != "" {
			headers["Authorization"] = "Bearer " + token
		}
		resp := fleet_httptest.DoHTTPReq(t, server.Client(), decodeJSON, method, data, server.URL+"/api/v1/fleet/"+path, headers, status)
		defer resp.Body.Close()
		if result != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(result))
		}
	}

	cfg := config.TestConfig()
	_, saml := RunServerForTestsWithDS(t, ds, &TestServerOpts{FleetConfig: &cfg, DBConns: conns, MailService: mailer})
	defer saml.Close()
	admin := testUsers["admin1"]
	adminToken := GetToken(t, admin.Email, admin.PlaintextPassword, saml.URL)
	const invitee = "invitee@example.test"
	var created createInviteResponse
	request(saml, adminToken, http.MethodPost, "invites", fleet.InvitePayload{
		Email: new(invitee), GlobalRole: null.StringFrom(fleet.RoleObserver), SSOEnabled: new(true),
	}, http.StatusOK, &created)
	require.NotNil(t, created.Invite)
	var token string
	select {
	case token = <-email:
	default:
		t.Fatal("invitation email was not sent")
	}
	require.NotEmpty(t, token)
	verifyPath := "invites/" + token
	var pending verifyInviteResponse
	request(saml, "", http.MethodGet, verifyPath, nil, http.StatusOK, &pending)
	require.NotNil(t, pending.Invite)
	require.True(t, pending.Invite.SSOEnabled)
	saml.Close()

	cfg.Auth.OIDCIssuer = "https://idp.example.test"
	cfg.Auth.OIDCClientID = "fleet-console"
	_, oidc := RunServerForTestsWithDS(t, ds, &TestServerOpts{FleetConfig: &cfg, DBConns: conns, SkipCreateTestUsers: true})
	defer oidc.Close()
	adminToken = GetToken(t, admin.Email, admin.PlaintextPassword, oidc.URL)
	request(oidc, "", http.MethodGet, verifyPath, nil, http.StatusUnprocessableEntity, nil)
	request(oidc, "", http.MethodPost, "users", fleet.UserPayload{
		Email: new(invitee), Name: new("Invitee"), InviteToken: &token, SSOInvite: new(true),
	}, http.StatusUnprocessableEntity, nil)
	request(oidc, adminToken, http.MethodPatch, fmt.Sprintf("invites/%d", created.Invite.ID), fleet.InvitePayload{
		SSOEnabled: new(false),
	}, http.StatusOK, nil)

	pending = verifyInviteResponse{}
	request(oidc, "", http.MethodGet, verifyPath, nil, http.StatusOK, &pending)
	require.NotNil(t, pending.Invite)
	require.Equal(t, created.Invite.ID, pending.Invite.ID)
	require.False(t, pending.Invite.SSOEnabled)
	var accepted createUserResponse
	request(oidc, "", http.MethodPost, "users", fleet.UserPayload{
		Email: new(invitee), Name: new("Invitee"), InviteToken: &token, Password: &test.GoodPassword,
	}, http.StatusOK, &accepted)
	require.NotNil(t, accepted.User)
	require.False(t, accepted.User.SSOEnabled)
	require.Equal(t, new(fleet.RoleObserver), accepted.User.GlobalRole)
	require.NotEmpty(t, GetToken(t, invitee, test.GoodPassword, oidc.URL))
	request(oidc, "", http.MethodGet, verifyPath, nil, http.StatusNotFound, nil)
}

func TestVerifyInvite(t *testing.T) {
	ms := new(mock.Store)
	svc, ctx := newTestService(t, ms, nil, nil)

	ms.InviteByTokenFunc = func(ctx context.Context, token string) (*fleet.Invite, error) {
		if token != "abcd" {
			return nil, newTestNotFoundError()
		}
		return &fleet.Invite{
			ID: 1,
			UpdateCreateTimestamps: fleet.UpdateCreateTimestamps{
				CreateTimestamp: fleet.CreateTimestamp{
					CreatedAt: time.Now().AddDate(-1, 0, 0),
				},
			},
		}, nil
	}
	wantErr := fleet.NewInvalidArgumentError("invite_token", "Invite token has expired.")
	_, err := svc.VerifyInvite(test.UserContext(ctx, test.UserAdmin), "abcd")
	assert.Equal(t, err, wantErr)

	_, err = svc.VerifyInvite(test.UserContext(ctx, test.UserAdmin), "bad_token")
	assert.True(t, fleet.IsNotFound(err), err)
}

func TestDeleteInvite(t *testing.T) {
	ms := new(mock.Store)
	svc, ctx := newTestService(t, ms, nil, nil)

	ms.DeleteInviteFunc = func(context.Context, uint) error { return nil }
	err := svc.DeleteInvite(test.UserContext(ctx, test.UserAdmin), 1)
	require.Nil(t, err)
	assert.True(t, ms.DeleteInviteFuncInvoked)
}

func TestListInvites(t *testing.T) {
	ms := new(mock.Store)
	svc, ctx := newTestService(t, ms, nil, nil)

	ms.ListInvitesFunc = func(context.Context, fleet.ListOptions) ([]*fleet.Invite, error) {
		return nil, nil
	}
	_, err := svc.ListInvites(test.UserContext(ctx, test.UserAdmin), fleet.ListOptions{})
	require.Nil(t, err)
	assert.True(t, ms.ListInvitesFuncInvoked)
}

func TestInvitesAuth(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	ds.ListInvitesFunc = func(context.Context, fleet.ListOptions) ([]*fleet.Invite, error) {
		return nil, nil
	}
	ds.DeleteInviteFunc = func(context.Context, uint) error { return nil }
	ds.UserByEmailFunc = func(ctx context.Context, email string) (*fleet.User, error) {
		return nil, newNotFoundError()
	}
	ds.NewInviteFunc = func(ctx context.Context, i *fleet.Invite) (*fleet.Invite, error) {
		return &fleet.Invite{}, nil
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	var testCases = []struct {
		name            string
		user            *fleet.User
		shouldFailWrite bool
		shouldFailRead  bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			true,
			true,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			true,
			true,
		},
		{
			"team admin, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			true,
		},
		{
			"team maintainer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			true,
		},
		{
			"team observer, belongs to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			true,
		},
		{
			"team maintainer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleMaintainer}}},
			true,
			true,
		},
		{
			"team admin, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleAdmin}}},
			true,
			true,
		},
		{
			"team observer, DOES NOT belong to team",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 2}, Role: fleet.RoleObserver}}},
			true,
			true,
		},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			_, err := svc.InviteNewUser(ctx, fleet.InvitePayload{
				Email:      ptr.String("e@mail.com"),
				Name:       ptr.String("name"),
				Position:   ptr.String("someposition"),
				SSOEnabled: ptr.Bool(false),
				GlobalRole: null.StringFromPtr(tt.user.GlobalRole),
				Teams: []fleet.UserTeam{
					{
						Team: fleet.Team{ID: 1},
						Role: fleet.RoleMaintainer,
					},
				},
			})
			checkAuthErr(t, tt.shouldFailWrite, err)

			_, err = svc.ListInvites(ctx, fleet.ListOptions{})
			checkAuthErr(t, tt.shouldFailRead, err)

			err = svc.DeleteInvite(ctx, 99)
			checkAuthErr(t, tt.shouldFailWrite, err)
		})
	}
}
