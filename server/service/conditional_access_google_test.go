package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// disconnectingGoogleCARelay cancels the request as fleetdm.com answers, as a client
// that disconnects mid-request does. Like the HTTP relay, it fails on a canceled context.
type disconnectingGoogleCARelay struct {
	*mockedGoogleConditionalAccessClient
	disconnect context.CancelFunc
	// duringFinish runs while fleetdm.com handles a finish.
	duringFinish func()
	// contextBoundClients makes each Cloud Identity client fail once the context it was built with ends, as one whose token source comes from an outbound identity does.
	contextBoundClients bool
}

func (r *disconnectingGoogleCARelay) cloudIdentity(ctx context.Context, creds conditional_access_google.Credentials) (conditional_access_google.CloudIdentity, error) {
	ci, err := r.mockedGoogleConditionalAccessClient.cloudIdentity(ctx, creds)
	if err != nil || !r.contextBoundClients {
		return ci, err
	}
	return &contextBoundCloudIdentity{CloudIdentity: ci, built: ctx}, nil
}

// contextBoundCloudIdentity fails every call once the context it was built with ends.
type contextBoundCloudIdentity struct {
	conditional_access_google.CloudIdentity
	built context.Context
}

func (c *contextBoundCloudIdentity) CheckDelegation(ctx context.Context) error {
	if err := c.built.Err(); err != nil {
		return err
	}
	return c.CloudIdentity.CheckDelegation(ctx)
}

func (c *contextBoundCloudIdentity) SetClientState(ctx context.Context, name string, state fleet.GoogleConditionalAccessClientState) error {
	if err := c.built.Err(); err != nil {
		return err
	}
	return c.CloudIdentity.SetClientState(ctx, name, state)
}

func (c *contextBoundCloudIdentity) ListDeviceUserNames(ctx context.Context, deviceID string) ([]string, error) {
	if err := c.built.Err(); err != nil {
		return nil, err
	}
	return c.CloudIdentity.ListDeviceUserNames(ctx, deviceID)
}

func (c *contextBoundCloudIdentity) FindDeviceIDs(ctx context.Context, androidDeviceID string) ([]string, error) {
	if err := c.built.Err(); err != nil {
		return nil, err
	}
	return c.CloudIdentity.FindDeviceIDs(ctx, androidDeviceID)
}

func (c *contextBoundCloudIdentity) DeviceExists(ctx context.Context, deviceID string) (bool, error) {
	if err := c.built.Err(); err != nil {
		return false, err
	}
	return c.CloudIdentity.DeviceExists(ctx, deviceID)
}

func (r *disconnectingGoogleCARelay) StartConnection(ctx context.Context, serverURL, customerID string) (*conditional_access_google.Connection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defer r.disconnect()
	return r.mockedGoogleConditionalAccessClient.StartConnection(ctx, serverURL, customerID)
}

func (r *disconnectingGoogleCARelay) FinishConnection(ctx context.Context, serverURL, customerID, secret, assertion string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer r.disconnect()
	if r.duringFinish != nil {
		r.duringFinish()
	}
	return r.mockedGoogleConditionalAccessClient.FinishConnection(ctx, serverURL, customerID, secret, assertion)
}

func (r *disconnectingGoogleCARelay) Deregister(ctx context.Context, serverURL, customerID, secret string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer r.disconnect()
	return r.mockedGoogleConditionalAccessClient.Deregister(ctx, serverURL, customerID, secret)
}

// googleCADisconnectTest is a service whose client disconnects as fleetdm.com answers
// and whose datastore, like MySQL, fails writes on a canceled context.
type googleCADisconnectTest struct {
	svc   fleet.Service
	ctx   context.Context
	ds    *mock.Store
	relay *disconnectingGoogleCARelay

	settings   *fleet.GoogleConditionalAccessIntegration
	row        *fleet.ConditionalAccessGoogleIntegration
	key        []byte
	activities []string
	// saveSecretErr fails saving a row that holds a secret.
	saveSecretErr error
	// activityErr fails logging an activity.
	activityErr error
	// beforePromote runs as the unconfirmed secret is confirmed.
	beforePromote func()
	// afterGuardedUpdate runs once an update guarded by the secret has changed the row.
	afterGuardedUpdate func()
	// baseCtx is the admin's context, which each request derives from.
	baseCtx context.Context
}

// newRequest starts a new request, since the previous one's client disconnected.
func (g *googleCADisconnectTest) newRequest(t *testing.T) {
	g.ctx, g.relay.disconnect = context.WithCancel(g.baseCtx)
	t.Cleanup(g.relay.disconnect)
}

// newGoogleCADisconnectTest starts from a connected integration when customerID is set.
func newGoogleCADisconnectTest(t *testing.T, customerID string) *googleCADisconnectTest {
	g := &googleCADisconnectTest{}
	appConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
	}
	if customerID != "" {
		appConfig.Integrations.GoogleConditionalAccess = &fleet.GoogleConditionalAccessIntegration{
			CustomerID: customerID, AdminEmail: "admin@example.com",
		}
		g.row = &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: "secret-" + customerID, State: fleet.ConditionalAccessGoogleStateConnected,
		}
		g.key = []byte(newGoogleCATestKey(t, "sa@example.com"))
	}
	g.settings = appConfig.Integrations.GoogleConditionalAccess

	ds := new(mock.Store)
	g.ds = ds
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) { return appConfig.Copy(), nil }
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		*appConfig = *conf
		g.settings = conf.Integrations.GoogleConditionalAccess
		return nil
	}
	ds.GetGoogleConditionalAccessIntegrationFunc = func(context.Context) (*fleet.ConditionalAccessGoogleIntegration, error) {
		if g.row == nil {
			return nil, &notFoundError{}
		}
		row := *g.row
		return &row, nil
	}
	ds.SaveGoogleConditionalAccessIntegrationFunc = func(ctx context.Context, row *fleet.ConditionalAccessGoogleIntegration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g.saveSecretErr != nil && row.ProxyServerSecret != "" {
			return g.saveSecretErr
		}
		saved := *row
		g.row = &saved
		return nil
	}
	guardedUpdate := func(
		ctx context.Context, secret string, fromStates []fleet.ConditionalAccessGoogleState,
		row *fleet.ConditionalAccessGoogleIntegration,
	) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if g.row == nil || g.row.ProxyServerSecret != secret || !slices.Contains(fromStates, g.row.State) {
			return false, nil
		}
		g.row = row
		if g.afterGuardedUpdate != nil {
			g.afterGuardedUpdate()
		}
		return true, nil
	}
	ds.SetGoogleConditionalAccessIntegrationStateFunc = func(
		ctx context.Context, secret string, fromStates []fleet.ConditionalAccessGoogleState,
		toState fleet.ConditionalAccessGoogleState, errorMessage *string,
	) (bool, error) {
		if g.beforePromote != nil && ctx.Err() == nil {
			g.beforePromote()
		}
		return guardedUpdate(ctx, secret, fromStates,
			&fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: secret, State: toState, ErrorMessage: errorMessage})
	}
	ds.ClearGoogleConditionalAccessIntegrationSecretFunc = func(
		ctx context.Context, secret string, fromStates []fleet.ConditionalAccessGoogleState,
		toState fleet.ConditionalAccessGoogleState, errorMessage *string,
	) (bool, error) {
		return guardedUpdate(ctx, secret, fromStates,
			&fleet.ConditionalAccessGoogleIntegration{State: toState, ErrorMessage: errorMessage})
	}
	ds.GetAllMDMConfigAssetsByNameFunc = func(context.Context, []fleet.MDMAssetName, sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		if g.key == nil {
			return nil, &notFoundError{}
		}
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetGoogleConditionalAccessServiceAccountKey: {Value: g.key},
		}, nil
	}
	ds.GetAllMDMConfigAssetsHashesFunc = func(context.Context, []fleet.MDMAssetName) (map[fleet.MDMAssetName]string, error) {
		if g.key == nil {
			return nil, &notFoundError{}
		}
		return map[fleet.MDMAssetName]string{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey: "hash"}, nil
	}
	ds.ReplaceMDMConfigAssetsFunc = func(ctx context.Context, assets []fleet.MDMConfigAsset, _ sqlx.ExtContext) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.key = assets[0].Value
		return nil
	}
	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, _ []fleet.MDMAssetName) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.key = nil
		return nil
	}
	// Every app config update reads these.
	ds.ListVPPTokensFunc = func(context.Context) ([]*fleet.VPPTokenDB, error) { return nil, nil }
	ds.ListABMTokensFunc = func(context.Context) ([]*fleet.ABMToken, error) { return nil, nil }

	g.relay = &disconnectingGoogleCARelay{mockedGoogleConditionalAccessClient: &mockedGoogleConditionalAccessClient{}}
	opts := &TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierPremium},
		ConditionalAccessGoogleClient: &GoogleConditionalAccessClient{
			Relay: g.relay, CloudIdentity: g.relay.cloudIdentity,
		},
	}
	cfg := config.TestConfig()
	cfg.Server.PrivateKey = "test-private-key-not-used-by-mock"
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
	opts.ActivityMock.NewActivityFunc = func(ctx context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g.activityErr != nil {
			return g.activityErr
		}
		g.activities = append(g.activities, act.ActivityName())
		return nil
	}
	g.svc = svc
	g.baseCtx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})
	g.newRequest(t)
	return g
}

func TestGoogleConditionalAccessClientDisconnects(t *testing.T) {
	key := newGoogleCATestKey(t, "sa2@example.com")
	connected := func(customerID string) *fleet.ConditionalAccessGoogleIntegration {
		return &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: "secret-" + customerID, State: fleet.ConditionalAccessGoogleStateConnected,
		}
	}

	t.Run("connecting saves the registration", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key)))
		require.Equal(t, connected("C02cajzvg"), g.row)
		_, registers, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, registers)
		finishes, _, _ := g.relay.connectCalls()
		require.Equal(t, []string{"C02cajzvg"}, finishes)
		require.Empty(t, deregisters)
		require.Equal(t, []string{fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}.ActivityName()}, g.activities)
	})

	t.Run("a connection whose secret can't be saved is dropped", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		g.saveSecretErr = errors.New("save failed")
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
		require.ErrorContains(t, err, "save failed")
		_, _, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, deregisters)
		require.Equal(t, []string{"secret-C02cajzvg"}, g.relay.deregisterSecrets())
		require.False(t, g.row.Registered())
		require.Empty(t, g.row.ProxyServerSecret)
		finishes, _, _ := g.relay.connectCalls()
		require.Empty(t, finishes)
		require.Empty(t, g.activities)
	})

	t.Run("changing the customer replaces the registration", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "C02cajzvg")
		require.NoError(t, g.svc.UpdateGoogleConditionalAccess(g.ctx, new("C03other"), nil, nil))
		require.Equal(t, connected("C03other"), g.row)
		require.Equal(t, "C03other", g.settings.CustomerID)
		_, registers, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C03other"}, registers)
		require.Equal(t, []string{"C02cajzvg"}, deregisters)
		require.Equal(t, []string{fleet.ActivityTypeEditedConditionalAccessIntegrationGoogle{}.ActivityName()}, g.activities)
	})

	t.Run("deleting removes the integration", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "C02cajzvg")
		require.NoError(t, g.svc.DeleteGoogleConditionalAccess(g.ctx))
		require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{State: fleet.ConditionalAccessGoogleStateDeleted}, g.row)
		require.Nil(t, g.key)
		require.Nil(t, g.settings)
		_, _, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, deregisters)
		require.Equal(t, []string{fleet.ActivityTypeDeletedConditionalAccessIntegrationGoogle{}.ActivityName()}, g.activities)
	})

	// The rest of an app config update runs on the canceled request, so these check the
	// integration's state rather than the update's result.
	connectConfig := `{"integrations": {"google_conditional_access": {
		"customer_id": "C02cajzvg", "admin_email": "admin@example.com", "api_key_json": ` + key + `}}}`

	t.Run("a config update saves the registration", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		_, _ = g.svc.ModifyAppConfig(g.ctx, []byte(connectConfig), fleet.ApplySpecOptions{})
		require.Equal(t, connected("C02cajzvg"), g.row)
		_, registers, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, registers)
		require.Empty(t, deregisters)
		require.Equal(t, []string{fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}.ActivityName()}, g.activities)
	})

	t.Run("a config update drops a registration that can't be saved", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		g.saveSecretErr = errors.New("save failed")
		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(connectConfig), fleet.ApplySpecOptions{})
		require.ErrorContains(t, err, "save failed")
		_, _, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, deregisters)
		require.False(t, g.row.Registered())
	})

	t.Run("a config update doesn't keep the secret of a customer it left", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "C02cajzvg")
		_, _ = g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C03other"}}}`),
			fleet.ApplySpecOptions{})
		_, _, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, deregisters)
		require.False(t, g.row.Registered())
	})
}

func TestGoogleConditionalAccessConnect(t *testing.T) {
	key := newGoogleCATestKey(t, "sa@example.com")
	const proofRefused = "Google didn't accept this service account for the customer ID. Check the customer ID, and check " +
		"that the service account's domain-wide delegation includes https://www.googleapis.com/auth/cloud-identity.devices.readonly."
	settings := `{"integrations": {"google_conditional_access": {"customer_id": "C02cajzvg", "admin_email": "admin@example.com"}}}`
	added := []string{fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}.ActivityName()}
	firstSecret := "secret-C02cajzvg" //nolint:gosec // the fake relay's secret

	// connectFailing leaves a connection whose finish failed with finishErr.
	connectFailing := func(t *testing.T, finishErr error) *googleCADisconnectTest {
		g := newGoogleCADisconnectTest(t, "")
		g.relay.finishErr = finishErr
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
		var gwErr *fleet.GatewayError
		require.ErrorAs(t, err, &gwErr)
		g.relay.mu.Lock()
		g.relay.finishErr = nil
		g.relay.mu.Unlock()
		g.newRequest(t)
		return g
	}
	// failedConnect leaves a connection whose finish fleetdm.com refused.
	failedConnect := func(t *testing.T) *googleCADisconnectTest {
		return connectFailing(t, &conditional_access_google.RelayStatusError{
			Code: http.StatusForbidden, ErrorCode: conditional_access_google.RelayErrorProofRefused,
		})
	}
	// unansweredConnect leaves a connection whose finish got no answer from fleetdm.com.
	unansweredConnect := func(t *testing.T) *googleCADisconnectTest {
		return connectFailing(t, errors.New("send request: context deadline exceeded"))
	}
	resend := func(t *testing.T, g *googleCADisconnectTest) {
		g.newRequest(t)
		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(settings), fleet.ApplySpecOptions{})
		require.NoError(t, err)
	}
	// leftovers are the two ways a failed connect keeps its secret.
	leftovers := map[string]func(t *testing.T) *googleCADisconnectTest{
		"a finish without an answer": unansweredConnect,
		"a refused connection":       failedConnect,
	}
	relayDown := &conditional_access_google.RelayStatusError{Code: http.StatusServiceUnavailable}

	t.Run("a failed finish is recorded by what fleetdm.com answered", func(t *testing.T) {
		coded := func(status int, code conditional_access_google.RelayErrorCode) error {
			return &conditional_access_google.RelayStatusError{Code: status, ErrorCode: code}
		}
		pending, failed := fleet.ConditionalAccessGoogleStatePending, fleet.ConditionalAccessGoogleStateRegistrationFailed
		for _, tc := range []struct {
			finishErr error
			state     fleet.ConditionalAccessGoogleState
			secret    string
			// message is the admin's message, empty when the relay's own error is shown.
			message string
		}{
			// No answer, or one that isn't a refusal, doesn't say the proof was judged.
			{finishErr: errors.New("send request: context deadline exceeded"), state: pending, secret: firstSecret},
			{finishErr: relayDown, state: pending, secret: firstSecret},
			{finishErr: coded(http.StatusInternalServerError, "server_error"), state: pending, secret: firstSecret},
			{
				finishErr: coded(http.StatusConflict, conditional_access_google.RelayErrorAlreadyConnected),
				state:     failed, secret: firstSecret,
				message: "This Google customer ID is already connected to another Fleet server. " +
					"If that server is gone, contact Fleet support.",
			},
			{
				finishErr: coded(http.StatusForbidden, conditional_access_google.RelayErrorProofRefused),
				state:     failed, secret: firstSecret, message: proofRefused,
			},
			{
				finishErr: coded(http.StatusBadRequest, conditional_access_google.RelayErrorProofInvalid),
				state:     failed, secret: firstSecret,
				message: "fleetdm.com couldn't use this server's proof. Check the server's clock and try again.",
			},
			{
				finishErr: coded(http.StatusNotFound, conditional_access_google.RelayErrorUnknownConnection),
				state:     failed, secret: firstSecret, message: "The connection attempt expired. Try again.",
			},
			// fleetdm.com dropped the connection, so its secret isn't kept.
			{
				finishErr: coded(http.StatusBadGateway, conditional_access_google.RelayErrorGoogleUnavailable),
				state:     failed, message: "fleetdm.com couldn't reach Google to check this server's proof. Try again.",
			},
		} {
			g := newGoogleCADisconnectTest(t, "")
			g.relay.finishErr = tc.finishErr
			err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
			var gwErr *fleet.GatewayError
			require.ErrorAs(t, err, &gwErr, tc.finishErr)
			if tc.message == "" {
				require.Contains(t, gwErr.Error(), "Couldn't register with fleetdm.com", tc.finishErr)
			} else {
				require.Equal(t, tc.message, gwErr.Error(), tc.finishErr)
			}
			require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
				ProxyServerSecret: tc.secret, State: tc.state, ErrorMessage: new(gwErr.Error()),
			}, g.row, tc.finishErr)
			require.Equal(t, "C02cajzvg", g.settings.CustomerID, tc.finishErr)
			require.Empty(t, g.activities, tc.finishErr)
			// The read-only check ran before fleetdm.com was called.
			_, _, readOnlyChecks := g.relay.connectCalls()
			require.Equal(t, []string{"admin@example.com/C02cajzvg"}, readOnlyChecks, tc.finishErr)
		}
	})

	t.Run("the next connect promotes a connection fleetdm.com completed, without a new proof", func(t *testing.T) {
		g := failedConnect(t)
		g.relay.connectionStatus = conditional_access_google.ConnectionConnected

		require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key)))
		require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: firstSecret, State: fleet.ConditionalAccessGoogleStateConnected,
		}, g.row)
		finishes, statusChecks, _ := g.relay.connectCalls()
		require.Equal(t, []string{"C02cajzvg"}, finishes, "only the first attempt's proof")
		require.Equal(t, []string{firstSecret}, statusChecks)
		_, registers, deregisters, _ := g.relay.calls()
		require.Equal(t, []string{"C02cajzvg"}, registers)
		require.Empty(t, deregisters)
		require.Equal(t, added, g.activities)
	})

	t.Run("the next connect drops a connection fleetdm.com didn't complete and starts again", func(t *testing.T) {
		for _, status := range []conditional_access_google.ConnectionState{conditional_access_google.ConnectionPending, ""} {
			g := failedConnect(t)
			g.relay.connectionStatus = status
			g.relay.registerSecret = "secret-2"

			require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key)), status)
			require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
				ProxyServerSecret: "secret-2", State: fleet.ConditionalAccessGoogleStateConnected,
			}, g.row)
			if status == conditional_access_google.ConnectionPending {
				require.Equal(t, []string{firstSecret}, g.relay.deregisterSecrets())
			} else {
				// fleetdm.com has nothing for the secret, so there is nothing to drop.
				require.Empty(t, g.relay.deregisterSecrets())
			}
			finishes, _, _ := g.relay.connectCalls()
			require.Len(t, finishes, 2)
			require.Equal(t, added, g.activities)
		}
	})

	t.Run("the next connect keeps the unconfirmed secret while fleetdm.com can't settle it", func(t *testing.T) {
		for name, tc := range map[string]struct {
			outage  func(g *googleCADisconnectTest)
			deletes int
		}{
			"no status": {outage: func(g *googleCADisconnectTest) { g.relay.statusErr = relayDown }},
			// Still pending there, its finish may arrive after a new connection replaced its secret.
			"no delete of a connection still pending there": {
				outage: func(g *googleCADisconnectTest) {
					g.relay.connectionStatus = conditional_access_google.ConnectionPending
					g.relay.deregisterErr = relayDown
				},
				deletes: 1,
			},
		} {
			g := failedConnect(t)
			tc.outage(g)
			before := *g.row

			err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
			var gwErr *fleet.GatewayError
			require.ErrorAs(t, err, &gwErr, name)
			require.Equal(t, &before, g.row, name)
			_, registers, _, _ := g.relay.calls()
			require.Len(t, registers, 1, name)
			require.Len(t, g.relay.deregisterSecrets(), tc.deletes, name)
		}
	})

	t.Run("a resend promotes a finish without an answer that fleetdm.com completed", func(t *testing.T) {
		g := unansweredConnect(t)
		checks, _, _, _ := g.relay.calls()
		g.relay.connectionStatus = conditional_access_google.ConnectionConnected

		resend(t, g)
		require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: firstSecret, State: fleet.ConditionalAccessGoogleStateConnected,
		}, g.row)
		finishes, statusChecks, _ := g.relay.connectCalls()
		require.Len(t, finishes, 1, "no new proof")
		require.Equal(t, []string{firstSecret}, statusChecks)
		checksAfter, _, _, _ := g.relay.calls()
		require.Equal(t, checks, checksAfter, "Google isn't asked")
		require.Equal(t, added, g.activities)
	})

	t.Run("a resend asks once about a finish without an answer that fleetdm.com didn't complete", func(t *testing.T) {
		for _, status := range []conditional_access_google.ConnectionState{conditional_access_google.ConnectionPending, ""} {
			g := unansweredConnect(t)
			message := g.row.ErrorMessage
			checks, _, _, _ := g.relay.calls()
			g.relay.connectionStatus = status

			resend(t, g)
			require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
				ProxyServerSecret: firstSecret, State: fleet.ConditionalAccessGoogleStateRegistrationFailed, ErrorMessage: message,
			}, g.row, status)
			// A connection still pending may be another attempt's, about to finish, so it's
			// left to expire.
			require.Empty(t, g.relay.deregisterSecrets(), status)

			// The outcome is known now, so the next resend asks nobody.
			resend(t, g)
			finishes, statusChecks, _ := g.relay.connectCalls()
			require.Len(t, finishes, 1, status)
			require.Equal(t, []string{firstSecret}, statusChecks, status)
			checksAfter, registers, _, _ := g.relay.calls()
			require.Equal(t, checks, checksAfter, status)
			require.Len(t, registers, 1, status)
			require.Empty(t, g.activities, status)
		}
	})

	t.Run("a resend asks again while fleetdm.com can't answer the status", func(t *testing.T) {
		g := unansweredConnect(t)
		g.relay.statusErr = relayDown
		before := *g.row

		resend(t, g)
		require.Equal(t, &before, g.row)
		resend(t, g)
		_, statusChecks, _ := g.relay.connectCalls()
		require.Equal(t, []string{firstSecret, firstSecret}, statusChecks)
		require.Empty(t, g.relay.deregisterSecrets())
	})

	t.Run("a resend after a refusal calls neither Google nor fleetdm.com", func(t *testing.T) {
		g := failedConnect(t)
		checks, _, _, _ := g.relay.calls()
		before := *g.row

		resend(t, g)
		require.Equal(t, &before, g.row)
		finishes, statusChecks, _ := g.relay.connectCalls()
		require.Len(t, finishes, 1)
		require.Empty(t, statusChecks)
		checksAfter, registers, deregisters, _ := g.relay.calls()
		require.Equal(t, checks, checksAfter)
		require.Len(t, registers, 1)
		require.Empty(t, deregisters)
		require.Empty(t, g.activities)
	})

	t.Run("a resend after google_unavailable starts again with one new proof", func(t *testing.T) {
		g := connectFailing(t, &conditional_access_google.RelayStatusError{
			Code: http.StatusBadGateway, ErrorCode: conditional_access_google.RelayErrorGoogleUnavailable,
		})
		g.relay.registerSecret = "secret-2"

		resend(t, g)
		require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: "secret-2", State: fleet.ConditionalAccessGoogleStateConnected,
		}, g.row)
		finishes, statusChecks, readOnlyChecks := g.relay.connectCalls()
		require.Len(t, finishes, 2)
		require.Empty(t, statusChecks)
		require.Len(t, readOnlyChecks, 2)
		require.Equal(t, added, g.activities)
	})

	t.Run("removing the integration needs fleetdm.com to drop the secret a failed connect left", func(t *testing.T) {
		for name, leftover := range leftovers {
			g := leftover(t)
			g.relay.deregisterErr = relayDown
			before := *g.row

			// fleetdm.com may hold a registration for it, and without its secret nobody could
			// remove it.
			err := g.svc.DeleteGoogleConditionalAccess(g.ctx)
			var gwErr *fleet.GatewayError
			require.ErrorAs(t, err, &gwErr, name)
			require.Equal(t, &before, g.row, name)
			require.NotNil(t, g.settings, name)
			require.NotNil(t, g.key, name)

			g.relay.deregisterErr = nil
			g.newRequest(t)
			require.NoError(t, g.svc.DeleteGoogleConditionalAccess(g.ctx), name)
			require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{State: fleet.ConditionalAccessGoogleStateDeleted}, g.row, name)
			require.Equal(t, []string{firstSecret, firstSecret}, g.relay.deregisterSecrets(), name)
			require.Nil(t, g.settings, name)
			require.Empty(t, g.activities, name)
		}
	})

	t.Run("a customer change needs fleetdm.com to drop the secret a failed connect left", func(t *testing.T) {
		changes := map[string]func(g *googleCADisconnectTest) error{
			"endpoint": func(g *googleCADisconnectTest) error {
				return g.svc.UpdateGoogleConditionalAccess(g.ctx, new("C03other"), nil, nil)
			},
			"config update": func(g *googleCADisconnectTest) error {
				_, err := g.svc.ModifyAppConfig(g.ctx,
					[]byte(`{"integrations": {"google_conditional_access": {"customer_id": "C03other"}}}`), fleet.ApplySpecOptions{})
				return err
			},
		}
		type scenario struct {
			name     string
			leftover func(t *testing.T) *googleCADisconnectTest
			change   func(g *googleCADisconnectTest) error
		}
		var scenarios []scenario
		for leftoverName, leftover := range leftovers {
			for changeName, change := range changes {
				scenarios = append(scenarios, scenario{leftoverName + ", " + changeName, leftover, change})
			}
		}
		for _, sc := range scenarios {
			name, change := sc.name, sc.change
			g := sc.leftover(t)
			g.relay.deregisterErr = relayDown
			before := *g.row

			var gwErr *fleet.GatewayError
			require.ErrorAs(t, change(g), &gwErr, name)
			require.Equal(t, &before, g.row, name)
			require.Equal(t, "C02cajzvg", g.settings.CustomerID, name)
			_, started, _, _ := g.relay.calls()
			require.Equal(t, []string{"C02cajzvg"}, started, name)

			g.relay.deregisterErr = nil
			g.newRequest(t)
			// This client stays connected, so the config update gets to save the settings.
			g.relay.disconnect = func() {}
			require.NoError(t, change(g), name)
			require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
				ProxyServerSecret: "secret-C03other", State: fleet.ConditionalAccessGoogleStateConnected,
			}, g.row, name)
			require.Equal(t, "C03other", g.settings.CustomerID, name)
			_, registers, deregisters, _ := g.relay.calls()
			require.Equal(t, []string{"C02cajzvg", "C03other"}, registers, name)
			require.Equal(t, []string{"C02cajzvg", "C02cajzvg"}, deregisters, name)
			_, statusChecks, _ := g.relay.connectCalls()
			require.Empty(t, statusChecks, "the previous customer's connection isn't resolved: "+name)
			require.Equal(t, added, g.activities, name)
		}
	})

	t.Run("a missing read-only scope fails before fleetdm.com is called", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		// Google's answer for a scope that isn't in the delegation, a sentence with its period.
		g.relay.readOnlyCheckErr = errors.New("unauthorized_client: Client is unauthorized to retrieve access tokens using this " +
			"method, or client not authorized for any of the scopes requested.")
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		require.ErrorContains(t, err, "unauthorized_client")
		require.ErrorContains(t, err, "the scopes requested. Add https://www.googleapis.com/auth/cloud-identity.devices.readonly to")
		_, registers, _, _ := g.relay.calls()
		require.Empty(t, registers)
		require.Nil(t, g.row)
		require.Nil(t, g.settings)
	})

	t.Run("a connected integration doesn't need the read-only scope for a key change", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "C02cajzvg")
		g.relay.readOnlyCheckErr = errors.New("unauthorized_client: Client is unauthorized")
		require.NoError(t, g.svc.UpdateGoogleConditionalAccess(g.ctx, nil, nil, []byte(newGoogleCATestKey(t, "sa3@example.com"))))
		_, _, readOnlyChecks := g.relay.connectCalls()
		require.Empty(t, readOnlyChecks)
		require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.row.State)
	})

	t.Run("a promote that lost to another attempt drops the registration", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		g.beforePromote = func() { g.row.ProxyServerSecret = "secret-other" }
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
		var conflict *fleet.ConflictError
		require.ErrorAs(t, err, &conflict)
		require.Contains(t, conflict.Error(), "Try again")
		require.Equal(t, []string{firstSecret}, g.relay.deregisterSecrets())
		require.Equal(t, "secret-other", g.row.ProxyServerSecret)
		require.False(t, g.row.Registered())
		require.Empty(t, g.activities)
	})

	t.Run("a connection another attempt confirmed first stays registered", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		g.beforePromote = func() { g.row.State = fleet.ConditionalAccessGoogleStateConnected }
		require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key)))
		require.Empty(t, g.relay.deregisterSecrets())
		require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: firstSecret, State: fleet.ConditionalAccessGoogleStateConnected,
		}, g.row)
	})

	t.Run("a resend whose delegation check fails records it without connecting", func(t *testing.T) {
		g := connectFailing(t, &conditional_access_google.RelayStatusError{
			Code: http.StatusBadGateway, ErrorCode: conditional_access_google.RelayErrorGoogleUnavailable,
		})
		g.relay.checkErr = errors.New("unauthorized_client")
		resend(t, g)
		require.Empty(t, g.row.ProxyServerSecret)
		require.False(t, g.row.Registered())
		require.Contains(t, *g.row.ErrorMessage, "unauthorized_client")
		_, registers, _, _ := g.relay.calls()
		require.Len(t, registers, 1)
	})

	t.Run("a failed finish leaves the row another attempt replaced", func(t *testing.T) {
		for _, finishErr := range []error{
			&conditional_access_google.RelayStatusError{
				Code: http.StatusNotFound, ErrorCode: conditional_access_google.RelayErrorUnknownConnection,
			},
			&conditional_access_google.RelayStatusError{
				Code: http.StatusBadGateway, ErrorCode: conditional_access_google.RelayErrorGoogleUnavailable,
			},
			errors.New("send request: context deadline exceeded"),
		} {
			g := newGoogleCADisconnectTest(t, "")
			other := fleet.ConditionalAccessGoogleIntegration{
				ProxyServerSecret: "secret-other", State: fleet.ConditionalAccessGoogleStateConnected,
			}
			g.relay.duringFinish = func() {
				row := other
				g.row = &row
			}
			g.relay.finishErr = finishErr

			err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
			var gwErr *fleet.GatewayError
			require.ErrorAs(t, err, &gwErr, finishErr)
			require.Equal(t, &other, g.row, finishErr)
		}
	})

	t.Run("a connection fleetdm.com dropped gives up its secret, and only its own", func(t *testing.T) {
		connect := func(t *testing.T, g *googleCADisconnectTest) string {
			g.relay.finishErr = &conditional_access_google.RelayStatusError{
				Code: http.StatusBadGateway, ErrorCode: conditional_access_google.RelayErrorGoogleUnavailable,
			}
			err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
			var gwErr *fleet.GatewayError
			require.ErrorAs(t, err, &gwErr)
			return gwErr.Error()
		}

		t.Run("after a resend recorded it as failed", func(t *testing.T) {
			g := newGoogleCADisconnectTest(t, "")
			// The resend asked fleetdm.com about the connection while its finish was in flight.
			g.relay.duringFinish = func() { g.row.State = fleet.ConditionalAccessGoogleStateRegistrationFailed }
			reason := connect(t, g)
			require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
				State: fleet.ConditionalAccessGoogleStateRegistrationFailed, ErrorMessage: &reason,
			}, g.row)
		})

		t.Run("while another attempt connects", func(t *testing.T) {
			g := newGoogleCADisconnectTest(t, "")
			other := fleet.ConditionalAccessGoogleIntegration{
				ProxyServerSecret: "secret-other", State: fleet.ConditionalAccessGoogleStateConnected,
			}
			// The other attempt saves its secret right after this one's failure is recorded.
			g.afterGuardedUpdate = func() {
				row := other
				g.row = &row
			}
			connect(t, g)
			require.Equal(t, &other, g.row)
		})
	})

	t.Run("a proof that can't be signed is recorded against the connection", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(newGoogleCATestKey(t, "")))
		require.ErrorContains(t, err, "client_email")
		require.Equal(t, firstSecret, g.row.ProxyServerSecret)
		require.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, g.row.State)
		require.NotNil(t, g.row.ErrorMessage)
		require.Contains(t, *g.row.ErrorMessage, "Couldn't sign the proof for fleetdm.com")
		finishes, _, _ := g.relay.connectCalls()
		require.Empty(t, finishes)
	})

	t.Run("a server URL fleetdm.com doesn't accept is reported as the server URL's problem", func(t *testing.T) {
		g := newGoogleCADisconnectTest(t, "")
		g.relay.registerErr = &conditional_access_google.RelayStatusError{
			Code: http.StatusBadRequest, ErrorCode: conditional_access_google.RelayErrorInvalidOrigin,
		}
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C02cajzvg", "admin@example.com", []byte(key))
		var gwErr *fleet.GatewayError
		require.ErrorAs(t, err, &gwErr)
		require.Contains(t, gwErr.Error(), "server URL")
		require.NotContains(t, gwErr.Error(), string(conditional_access_google.RelayErrorInvalidOrigin))
		require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{
			State: fleet.ConditionalAccessGoogleStateRegistrationFailed, ErrorMessage: new(gwErr.Error()),
		}, g.row)
		finishes, _, _ := g.relay.connectCalls()
		require.Empty(t, finishes)
	})
}

type fakeGoogleCARelay struct {
	registers   []string // "customerID serverURL" of each StartConnection
	finishes    []string // "customerID serverURL"
	deregisters []string // "customerID serverURL"
	// deregisterErr fails Deregister without recording the call.
	deregisterErr error
}

func (f *fakeGoogleCARelay) StartConnection(_ context.Context, serverURL, customerID string) (*conditional_access_google.Connection, error) {
	f.registers = append(f.registers, customerID+" "+serverURL)
	return &conditional_access_google.Connection{FleetServerSecret: "secret-" + customerID, Nonce: "nonce"}, nil
}

func (f *fakeGoogleCARelay) FinishConnection(_ context.Context, serverURL, customerID, _, _ string) error {
	f.finishes = append(f.finishes, customerID+" "+serverURL)
	return nil
}

func (f *fakeGoogleCARelay) ConnectionStatus(context.Context, string, string) (conditional_access_google.ConnectionState, error) {
	return "", &notFoundError{}
}

func (f *fakeGoogleCARelay) Deregister(_ context.Context, serverURL, customerID, _ string) error {
	if f.deregisterErr != nil {
		return f.deregisterErr
	}
	f.deregisters = append(f.deregisters, customerID+" "+serverURL)
	return nil
}

func (f *fakeGoogleCARelay) SignInURL(customerID, hostUUID, token string) (string, error) {
	return "https://fleetdm.example.com/sign-in?" + customerID + hostUUID + token, nil
}

type fakeGoogleCACloudIdentity struct {
	unmanaged     *[]string
	delegationErr error
}

func (f fakeGoogleCACloudIdentity) CheckDelegation(context.Context) error { return f.delegationErr }

func (f fakeGoogleCACloudIdentity) SetClientState(_ context.Context, name string, state fleet.GoogleConditionalAccessClientState) error {
	if state.Managed != nil && !*state.Managed {
		*f.unmanaged = append(*f.unmanaged, name)
	}
	return nil
}

func (f fakeGoogleCACloudIdentity) FindDeviceIDs(context.Context, string) ([]string, error) {
	return nil, errors.New("unexpected device search")
}

func (f fakeGoogleCACloudIdentity) ListDeviceUserNames(context.Context, string) ([]string, error) {
	return nil, errors.New("unexpected device user listing")
}

func (f fakeGoogleCACloudIdentity) DeviceExists(context.Context, string) (bool, error) {
	return false, errors.New("unexpected device check")
}

type googleCAAppConfigTest struct {
	svc       fleet.Service
	ctx       context.Context
	ds        *mock.Store
	relay     *fakeGoogleCARelay
	unmanaged []string
	rows      []fleet.ConditionalAccessGoogleIntegration // saved rows, in order
	config    *fleet.AppConfig                           // the stored app config
	saveErr   error                                      // returned by SaveAppConfig
	// storedKey is the stored service account key, nil when none is stored.
	storedKey []byte
	// checkedKeys are the keys the delegation check ran with, in order.
	checkedKeys   []string
	delegationErr error
}

const googleCATestKey = `{"client_email":"sa@example.com","private_key":"pk"}`

// newGoogleCAAppConfigTest sets up a Premium service whose integration is connected to
// C02cajzvg from https://old.example.com.
func newGoogleCAAppConfigTest(t *testing.T) *googleCAAppConfigTest {
	g := &googleCAAppConfigTest{ds: new(mock.Store), relay: &fakeGoogleCARelay{}, storedKey: []byte(googleCATestKey)}
	ds := g.ds

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://old.example.com"},
	}
	dsAppConfig.Integrations.GoogleConditionalAccess = &fleet.GoogleConditionalAccessIntegration{
		CustomerID: "C02cajzvg", AdminEmail: "admin@example.com",
	}
	g.config = dsAppConfig
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig.Copy(), nil }
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		if g.saveErr != nil {
			return g.saveErr
		}
		*dsAppConfig = *conf
		return nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
	// A server URL change queues a DEP profile sync.
	ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) { return job, nil }

	ds.GetGoogleConditionalAccessIntegrationFunc = func(ctx context.Context) (*fleet.ConditionalAccessGoogleIntegration, error) {
		return &fleet.ConditionalAccessGoogleIntegration{
			ProxyServerSecret: "secret-" + "C02cajzvg", State: fleet.ConditionalAccessGoogleStateConnected,
		}, nil
	}
	ds.SaveGoogleConditionalAccessIntegrationFunc = func(ctx context.Context, row *fleet.ConditionalAccessGoogleIntegration) error {
		g.rows = append(g.rows, *row)
		return nil
	}
	ds.SetGoogleConditionalAccessIntegrationStateFunc = func(
		_ context.Context, secret string, _ []fleet.ConditionalAccessGoogleState, toState fleet.ConditionalAccessGoogleState, _ *string,
	) (bool, error) {
		g.rows = append(g.rows, fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: secret, State: toState})
		return true, nil
	}
	ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		if g.storedKey == nil {
			return nil, &notFoundError{}
		}
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
			fleet.MDMAssetGoogleConditionalAccessServiceAccountKey: {Value: g.storedKey},
		}, nil
	}
	ds.ReplaceMDMConfigAssetsFunc = func(ctx context.Context, assets []fleet.MDMConfigAsset, _ sqlx.ExtContext) error {
		for _, a := range assets {
			if a.Name == fleet.MDMAssetGoogleConditionalAccessServiceAccountKey {
				g.storedKey = a.Value
			}
		}
		return nil
	}
	ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName) error {
		g.storedKey = nil
		return nil
	}

	opts := &TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierPremium},
		ConditionalAccessGoogleClient: &GoogleConditionalAccessClient{
			Relay: g.relay,
			CloudIdentity: func(_ context.Context, creds conditional_access_google.Credentials) (conditional_access_google.CloudIdentity, error) {
				if !creds.ReadOnly {
					g.checkedKeys = append(g.checkedKeys, string(creds.ServiceAccountKey))
				}
				return fakeGoogleCACloudIdentity{unmanaged: &g.unmanaged, delegationErr: g.delegationErr}, nil
			},
		},
	}
	cfg := config.TestConfig()
	cfg.Server.PrivateKey = "72414F4A688151F75D032F5CDA095FC4"
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
	opts.ActivityMock.NewActivityFunc = func(context.Context, *activity_api.User, activity_api.ActivityDetails) error { return nil }
	g.svc = svc
	g.ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	return g
}

func TestModifyAppConfigGoogleConditionalAccessUnrelatedUpdate(t *testing.T) {
	g := newGoogleCAAppConfigTest(t)

	_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"org_info": {"org_name": "Test2"}}`), fleet.ApplySpecOptions{})
	require.NoError(t, err)
	require.False(t, g.ds.GetGoogleConditionalAccessIntegrationFuncInvoked)
	require.False(t, g.ds.GetAllMDMConfigAssetsByNameFuncInvoked)
}

func TestModifyAppConfigGoogleConditionalAccessGitOps(t *testing.T) {
	gitops := fleet.ApplySpecOptions{Overwrite: true}

	t.Run("a null setting deregisters and turns it off", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": null}}`), gitops)
		require.NoError(t, err)
		require.Equal(t, []string{"C02cajzvg https://old.example.com"}, g.relay.deregisters)
		require.Empty(t, g.unmanaged)
		require.Nil(t, g.storedKey)
		require.Equal(t, []fleet.ConditionalAccessGoogleIntegration{{State: fleet.ConditionalAccessGoogleStateDeleted}}, g.rows)
		require.Nil(t, g.config.Integrations.GoogleConditionalAccess)
	})

	t.Run("a missing setting keeps it, as older fleetctl versions never send it", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"org_info": {"org_name": "Test2"}}`), gitops)
		require.NoError(t, err)
		require.Empty(t, g.relay.deregisters)
		require.NotNil(t, g.config.Integrations.GoogleConditionalAccess)
	})

	t.Run("a null setting outside GitOps keeps it", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": null}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Empty(t, g.relay.deregisters)
		require.NotNil(t, g.config.Integrations.GoogleConditionalAccess)
	})
}

func TestModifyAppConfigGoogleConditionalAccessRemoval(t *testing.T) {
	const turnOff = `{"integrations": {"google_conditional_access": null}}`
	gitops := fleet.ApplySpecOptions{Overwrite: true}

	t.Run("failed deregistration changes nothing", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		g.relay.deregisterErr = &conditional_access_google.RelayStatusError{Code: 503}

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(turnOff), gitops)
		var gwErr *fleet.GatewayError
		require.ErrorAs(t, err, &gwErr)
		require.False(t, g.ds.DeleteMDMConfigAssetsByNameFuncInvoked)
		require.Empty(t, g.rows)
		require.False(t, g.ds.SaveAppConfigFuncInvoked)
	})

	t.Run("a missing registration on fleetdm.com doesn't block it", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		g.relay.deregisterErr = &notFoundError{}

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(turnOff), gitops)
		require.NoError(t, err)
		require.Equal(t, []fleet.ConditionalAccessGoogleIntegration{{State: fleet.ConditionalAccessGoogleStateDeleted}}, g.rows)
		require.Nil(t, g.storedKey)
		require.Nil(t, g.config.Integrations.GoogleConditionalAccess)
	})

	t.Run("failed config save keeps the key and the setting for a retry", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		g.saveErr = errors.New("save failed")

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(turnOff), gitops)
		require.ErrorContains(t, err, "save failed")
		// The registration is gone, so the row can't keep its secret.
		require.Equal(t, []string{"C02cajzvg https://old.example.com"}, g.relay.deregisters)
		require.Equal(t, []fleet.ConditionalAccessGoogleIntegration{{State: fleet.ConditionalAccessGoogleStateDeleted}}, g.rows)
		require.False(t, g.ds.DeleteMDMConfigAssetsByNameFuncInvoked)
		require.NotNil(t, g.config.Integrations.GoogleConditionalAccess)
	})

	t.Run("customer change leaves with the old URL and registers with the new one", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		// The new registration signs a proof with the stored key.
		g.storedKey = []byte(newGoogleCATestKey(t, "sa@example.com"))

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{
			"server_settings": {"server_url": "https://new.example.com"},
			"integrations": {"google_conditional_access": {"customer_id": "C03other"}}
		}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Equal(t, []string{"C02cajzvg https://old.example.com"}, g.relay.deregisters)
		require.Equal(t, []string{"C03other https://new.example.com"}, g.relay.registers)
		require.Equal(t, []string{"C03other https://new.example.com"}, g.relay.finishes)
		require.Empty(t, g.unmanaged)
	})
}

func TestModifyAppConfigGoogleConditionalAccessKey(t *testing.T) {
	gitops := fleet.ApplySpecOptions{Overwrite: true}
	const newKey = `{"client_email":"sa2@example.com","private_key":"pk2"}`
	withKey := func(key string) []byte {
		return []byte(`{"integrations": {"google_conditional_access": {
			"customer_id": "C02cajzvg", "admin_email": "admin@example.com", "api_key_json": ` + key + `}}}`)
	}

	t.Run("a new key replaces the stored key and reconnects", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(newKey), gitops)
		require.NoError(t, err)
		require.Equal(t, []string{newKey}, g.checkedKeys)
		require.JSONEq(t, newKey, string(g.storedKey))
		require.Len(t, g.rows, 1)
		require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.rows[0].State)
		require.Empty(t, g.relay.registers)
		require.Empty(t, g.relay.deregisters)
		require.Equal(t, &fleet.GoogleConditionalAccessIntegration{CustomerID: "C02cajzvg", AdminEmail: "admin@example.com"},
			g.config.Integrations.GoogleConditionalAccess)
	})

	t.Run("the stored key, formatted differently, is a no-op", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(`{"private_key": "pk", "client_email": "sa@example.com"}`), gitops)
		require.NoError(t, err)
		require.Empty(t, g.checkedKeys)
		require.False(t, g.ds.ReplaceMDMConfigAssetsFuncInvoked)
		require.Empty(t, g.rows)
	})

	t.Run("the masked key keeps the stored key", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(`"********"`), gitops)
		require.NoError(t, err)
		require.Empty(t, g.checkedKeys)
		require.False(t, g.ds.ReplaceMDMConfigAssetsFuncInvoked)
		require.Empty(t, g.rows)
		require.JSONEq(t, googleCATestKey, string(g.storedKey))
	})

	t.Run("a dry run checks the new key and stores nothing", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(newKey), fleet.ApplySpecOptions{Overwrite: true, DryRun: true})
		require.NoError(t, err)
		require.Equal(t, []string{newKey}, g.checkedKeys)
		require.False(t, g.ds.ReplaceMDMConfigAssetsFuncInvoked)
		require.Empty(t, g.rows)
	})

	t.Run("a failed delegation check with a new key stores nothing", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		g.delegationErr = errors.New("unauthorized_client")

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(newKey), gitops)
		require.ErrorContains(t, err, "unauthorized_client")
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		require.False(t, g.ds.ReplaceMDMConfigAssetsFuncInvoked)
		require.Empty(t, g.rows)
		require.False(t, g.ds.SaveAppConfigFuncInvoked)
	})

	t.Run("a key missing its private key is rejected before any Google call", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(`{"client_email": "sa2@example.com"}`), gitops)
		require.ErrorContains(t, err, "api_key_json must include client_email and private_key")
		require.Empty(t, g.checkedKeys)
	})

	t.Run("a new key without the server private key is rejected before any Google call", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		testSetEmptyPrivateKey = true
		t.Cleanup(func() { testSetEmptyPrivateKey = false })

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(newKey), gitops)
		require.ErrorContains(t, err, "Missing required private key")
		require.Empty(t, g.checkedKeys)
	})

	t.Run("turning it on with a key connects", func(t *testing.T) {
		g := newGoogleCAAppConfigTest(t)
		g.config.Integrations.GoogleConditionalAccess = nil
		g.storedKey = nil
		g.ds.GetGoogleConditionalAccessIntegrationFunc = func(ctx context.Context) (*fleet.ConditionalAccessGoogleIntegration, error) {
			return nil, &notFoundError{}
		}
		// Connecting signs a proof, so the key must hold a real private key.
		signingKey := newGoogleCATestKey(t, "sa2@example.com")

		_, err := g.svc.ModifyAppConfig(g.ctx, withKey(signingKey), gitops)
		require.NoError(t, err)
		require.Equal(t, []string{signingKey}, g.checkedKeys)
		require.JSONEq(t, signingKey, string(g.storedKey))
		require.Equal(t, []string{"C02cajzvg https://old.example.com"}, g.relay.registers)
		require.Equal(t, []string{"C02cajzvg https://old.example.com"}, g.relay.finishes)
		require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.rows[len(g.rows)-1].State)
		require.Empty(t, g.config.Integrations.GoogleConditionalAccess.APIKeyJSON)
	})
}

func TestModifyAppConfigGoogleConditionalAccessKeyRequired(t *testing.T) {
	const settings = `{"integrations": {"google_conditional_access": {"customer_id": "C02cajzvg", "admin_email": "admin@example.com"}}}`
	for _, opts := range []fleet.ApplySpecOptions{{}, {Overwrite: true}, {Overwrite: true, DryRun: true}} {
		g := newGoogleCAAppConfigTest(t)
		g.config.Integrations.GoogleConditionalAccess = nil
		g.storedKey = nil
		g.ds.GetGoogleConditionalAccessIntegrationFunc = func(ctx context.Context) (*fleet.ConditionalAccessGoogleIntegration, error) {
			return &fleet.ConditionalAccessGoogleIntegration{State: fleet.ConditionalAccessGoogleStateDeleted}, nil
		}

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(settings), opts)
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, []map[string]string{{
			"name":   "integrations.google_conditional_access.api_key_json",
			"reason": "api_key_json is required because no service account key is stored",
		}}, invalid.Invalid())
		require.Empty(t, g.checkedKeys)
		require.Empty(t, g.rows)
		require.False(t, g.ds.SaveAppConfigFuncInvoked)
	}
}
