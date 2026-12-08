package mockserver_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	cag "github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google/mockserver"
	"github.com/stretchr/testify/require"
)

const (
	devicesScope  = "https://www.googleapis.com/auth/cloud-identity.devices"
	readOnlyScope = "https://www.googleapis.com/auth/cloud-identity.devices.readonly"
)

// connect registers origin for customer the way the Fleet server does: it starts a
// connection, signs the proof for admin@example.com and finishes. It returns the secret.
func (e *env) connect(t *testing.T, origin string) string {
	conn, err := e.relay.StartConnection(t.Context(), origin, customer)
	require.NoError(t, err)
	require.NoError(t, e.relay.FinishConnection(t.Context(), origin, customer, conn.FleetServerSecret, e.signProof(t, conn.Nonce)))
	return conn.FleetServerSecret
}

// signProof signs a proof for admin@example.com whose audience is the Google surface the
// relay checks proofs with.
func (e *env) signProof(t *testing.T, nonce string) string {
	dev_mode.SetOverride(cag.EndpointOverrideEnv, e.googleURL+"/", t)
	proof, err := cag.SignDevicesProof(newKey(t), "admin@example.com", nonce)
	require.NoError(t, err)
	return proof
}

// finish posts a proof and returns the status and the error code.
func (e *env) finish(t *testing.T, secret, customerID, assertion string) (int, string) {
	status, b := e.do(t, "POST", "/api/v1/google-conditional-access/connect/finish", "",
		map[string]string{"Authorization": "Bearer " + secret},
		map[string]string{"googleCustomerId": customerID, "assertion": assertion})
	var body struct {
		Error  string `json:"error"`
		Result string `json:"result"`
	}
	require.NoError(t, json.Unmarshal(b, &body), string(b))
	if status == http.StatusOK {
		require.Equal(t, "connected", body.Result)
	}
	return status, body.Error
}

// unsignedJWT joins the segments of a JWT with a signature the mock never checks.
func unsignedJWT(header, claims string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(header)) + "." + enc([]byte(claims)) + ".c2ln"
}

// token mints an access token from the mock's token endpoint.
func (e *env) token(t *testing.T, scope, subject string) string {
	claims := fmt.Sprintf(`{"iss":"sa@example.iam.gserviceaccount.com","sub":%q,"scope":%q}`, subject, scope)
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {unsignedJWT(`{"alg":"RS256"}`, claims)}}
	res, err := e.http.PostForm(e.srv.URL+"/token", form)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var body struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	return body.AccessToken
}

func (e *env) googleCalls(*testing.T) []string {
	return e.mock.State().Calls
}

// tokenInfo asks the Google surface about token, in a POST body as the relay does, so the
// token stays out of URLs.
func (e *env) tokenInfo(t *testing.T, token string) (int, []byte) {
	res, err := e.http.PostForm(e.srv.URL+"/tokeninfo", url.Values{"access_token": {token}})
	require.NoError(t, err)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, b
}

func TestConnectPendingExpires(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}, Now: clock})
	ctx := t.Context()

	conn, err := e.relay.StartConnection(ctx, "https://fleet.example.com", customer)
	require.NoError(t, err)
	advance(10*time.Minute - time.Second)
	state, err := e.relay.ConnectionStatus(ctx, "https://fleet.example.com", conn.FleetServerSecret)
	require.NoError(t, err)
	require.Equal(t, cag.ConnectionPending, state)

	advance(2 * time.Second)
	_, err = e.relay.ConnectionStatus(ctx, "https://fleet.example.com", conn.FleetServerSecret)
	require.Equal(t, http.StatusNotFound, relayStatus(t, err))
	require.Equal(t, cag.RelayErrorUnknownConnection, cag.RelayErrorCode(err))
	status, errCode := e.finish(t, conn.FleetServerSecret, customer, "a.b.c")
	require.Equal(t, http.StatusNotFound, status)
	require.Equal(t, cag.RelayErrorUnknownConnection, errCode)
	require.Empty(t, e.googleCalls(t), "an expired connection never reaches Google")

	// The next start clears it out.
	_, err = e.relay.StartConnection(ctx, "https://fleet.example.com", customer)
	require.NoError(t, err)
	require.Len(t, e.mock.State().Pending, 1)
}

func TestConnect(t *testing.T) {
	e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
	ctx := t.Context()

	conn, err := e.relay.StartConnection(ctx, "https://fleet-a.example.com/", customer)
	require.NoError(t, err)
	require.NotEmpty(t, conn.FleetServerSecret)
	require.NotEmpty(t, conn.Nonce)
	status, err := e.relay.ConnectionStatus(ctx, "https://fleet-a.example.com", conn.FleetServerSecret)
	require.NoError(t, err)
	require.Equal(t, cag.ConnectionPending, status)

	st := e.mock.State()
	require.Len(t, st.Pending, 1)
	require.Equal(t, customer, st.Pending[0].CustomerID)
	require.Equal(t, "https://fleet-a.example.com", st.Pending[0].Origin)
	require.WithinDuration(t, time.Now().Add(10*time.Minute), st.Pending[0].ExpiresAt, time.Minute)
	require.Empty(t, st.Registrations)

	proof := e.signProof(t, conn.Nonce)
	require.NoError(t, e.relay.FinishConnection(ctx, "https://fleet-a.example.com", customer, conn.FleetServerSecret, proof))
	st = e.mock.State()
	require.Empty(t, st.Pending)
	require.Len(t, st.Registrations, 1)
	reg := st.Registrations[0]
	require.Equal(t, customer, reg.CustomerID)
	require.Equal(t, "https://fleet-a.example.com", reg.Origin)
	require.Equal(t, conn.FleetServerSecret, reg.Secret)
	require.Regexp(t, `^[0-9]+$`, reg.ClientID)

	// The relay redeemed the proof, listed one device with no fields, and revoked the token.
	require.Equal(t, []string{"POST /token", "GET /v1/devices", "POST /tokeninfo", "POST /revoke"}, e.googleCalls(t))

	status, err = e.relay.ConnectionStatus(ctx, "https://fleet-a.example.com", conn.FleetServerSecret)
	require.NoError(t, err)
	require.Equal(t, cag.ConnectionConnected, status)

	// A repeat after a lost response answers connected without calling Google.
	require.NoError(t, e.relay.FinishConnection(ctx, "https://fleet-a.example.com", customer, conn.FleetServerSecret, proof))
	require.Len(t, e.googleCalls(t), 4)

	// Neither the proof, the token nor the pending secret shows in the state.
	connB, err := e.relay.StartConnection(ctx, "https://fleet-b.example.com", customer)
	require.NoError(t, err)
	status2, b := e.do(t, "GET", "/_mock/state", "", nil, nil)
	require.Equal(t, http.StatusOK, status2)
	require.NotContains(t, string(b), proof)
	require.NotContains(t, string(b), connB.FleetServerSecret)
	require.NotContains(t, string(b), connB.Nonce)
	require.NotContains(t, string(b), "mock-")

	// Another server can start a connection for the registered customer, the same way,
	// but can't finish it, and nothing changes.
	code, errCode := e.finish(t, connB.FleetServerSecret, customer, e.signProof(t, connB.Nonce))
	require.Equal(t, http.StatusConflict, code)
	require.Equal(t, "already_connected", errCode)
	require.Equal(t, st.Registrations, e.mock.State().Registrations)
	require.Len(t, e.googleCalls(t), 4)

	// Deleting needs the customer and the secret.
	err = e.relay.Deregister(ctx, "https://fleet-a.example.com", customer, connB.FleetServerSecret)
	require.True(t, fleet.IsNotFound(err), "%v", err)
	require.NoError(t, e.relay.Deregister(ctx, "https://fleet-a.example.com", customer, conn.FleetServerSecret))
	require.Empty(t, e.mock.State().Registrations)
	_, err = e.relay.ConnectionStatus(ctx, "https://fleet-a.example.com", conn.FleetServerSecret)
	require.True(t, fleet.IsNotFound(err), "%v", err)
}

func TestConnectStartRefusesBadRequests(t *testing.T) {
	e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
	for _, id := range []string{"", "02mock00", "CC0123456789012345678901234567890123", "C02moc", "my_customer", "C02-mock00", "c02mock00"} {
		_, err := e.relay.StartConnection(t.Context(), "https://fleet.example.com", id)
		require.Equal(t, http.StatusBadRequest, relayStatus(t, err), id)
		require.Equal(t, cag.RelayErrorInvalidRequest, cag.RelayErrorCode(err), id)
	}
	// A request without an Origin has its own code, as on fleetdm.com.
	status, b := e.do(t, "POST", "/api/v1/google-conditional-access/connect", "", nil, map[string]string{"googleCustomerId": customer})
	require.Equal(t, http.StatusBadRequest, status)
	require.JSONEq(t, `{"error":"invalid_origin"}`, string(b))
	require.Empty(t, e.mock.State().Pending)

	// The old create route is gone.
	status, _ = e.do(t, "POST", "/api/v1/google-conditional-access", "", map[string]string{"Origin": "https://fleet.example.com"},
		map[string]string{"googleCustomerId": customer})
	require.Equal(t, http.StatusNotFound, status)
}

func TestConnectFinishOneAttempt(t *testing.T) {
	e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
	ctx := t.Context()

	_, errCode := e.finish(t, "nope", customer, "a.b.c")
	require.Equal(t, "unknown_connection", errCode)

	conn, err := e.relay.StartConnection(ctx, "https://fleet.example.com", customer)
	require.NoError(t, err)
	// Another customer than the pending connection's is refused and doesn't use it up.
	code, errCode := e.finish(t, conn.FleetServerSecret, "C03mock00", e.signProof(t, conn.Nonce))
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "invalid_request", errCode)

	// A refused proof uses up the pending connection.
	code, errCode = e.finish(t, conn.FleetServerSecret, customer, e.signProof(t, "another-nonce"))
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "proof_invalid", errCode)
	code, errCode = e.finish(t, conn.FleetServerSecret, customer, e.signProof(t, conn.Nonce))
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "unknown_connection", errCode)
	_, err = e.relay.ConnectionStatus(ctx, "https://fleet.example.com", conn.FleetServerSecret)
	require.True(t, fleet.IsNotFound(err), "%v", err)
	require.Empty(t, e.mock.State().Registrations)
	require.Empty(t, e.googleCalls(t))
}

func TestConnectClaimsRules(t *testing.T) {
	e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
	aud := e.srv.URL + "/token"
	now := time.Now().Unix()
	claims := func(nonce string, override map[string]any) string {
		c := map[string]any{
			"iss": "sa@example.iam.gserviceaccount.com", "sub": "admin@example.com", "scope": readOnlyScope,
			"aud": aud, "iat": now, "exp": now + 120, "jti": nonce,
		}
		for k, v := range override {
			if v == nil {
				delete(c, k)
			} else {
				c[k] = v
			}
		}
		b, err := json.Marshal(c)
		require.NoError(t, err)
		return string(b)
	}
	const header = `{"alg":"RS256","typ":"JWT"}`

	cases := map[string]func(nonce string) string{
		"two segments": func(nonce string) string {
			return strings.Join(strings.Split(unsignedJWT(header, claims(nonce, nil)), ".")[:2], ".")
		},
		"alg none":  func(nonce string) string { return unsignedJWT(`{"alg":"none"}`, claims(nonce, nil)) },
		"alg HS256": func(nonce string) string { return unsignedJWT(`{"alg":"HS256"}`, claims(nonce, nil)) },
		"no iss":    func(nonce string) string { return unsignedJWT(header, claims(nonce, map[string]any{"iss": nil})) },
		"no sub":    func(nonce string) string { return unsignedJWT(header, claims(nonce, map[string]any{"sub": nil})) },
		"full scope": func(nonce string) string {
			return unsignedJWT(header, claims(nonce, map[string]any{"scope": devicesScope}))
		},
		"two scopes": func(nonce string) string {
			return unsignedJWT(header, claims(nonce, map[string]any{"scope": readOnlyScope + " " + devicesScope}))
		},
		"other audience": func(nonce string) string {
			return unsignedJWT(header, claims(nonce, map[string]any{"aud": "https://oauth2.googleapis.com/token"}))
		},
		"audience as array": func(nonce string) string {
			return unsignedJWT(header, claims(nonce, map[string]any{"aud": []string{aud}}))
		},
		"expired": func(nonce string) string {
			return unsignedJWT(header, claims(nonce, map[string]any{"iat": now - 300, "exp": now - 10}))
		},
		"issued ahead": func(nonce string) string {
			return unsignedJWT(header, claims(nonce, map[string]any{"iat": now + 120, "exp": now + 240}))
		},
		"lives too long": func(nonce string) string { return unsignedJWT(header, claims(nonce, map[string]any{"exp": now + 121})) },
		"no exp":         func(nonce string) string { return unsignedJWT(header, claims(nonce, map[string]any{"exp": nil})) },
		"wrong nonce":    func(string) string { return unsignedJWT(header, claims("another", nil)) },
		"duplicate key": func(nonce string) string {
			c := claims(nonce, nil)
			return unsignedJWT(header, strings.TrimSuffix(c, "}")+`,"sub":"someone@example.com"}`)
		},
	}
	for name, proof := range cases {
		conn, err := e.relay.StartConnection(t.Context(), "https://fleet.example.com", customer)
		require.NoError(t, err)
		code, errCode := e.finish(t, conn.FleetServerSecret, customer, proof(conn.Nonce))
		require.Equal(t, http.StatusBadRequest, code, name)
		require.Equal(t, "proof_invalid", errCode, name)
	}
	require.Empty(t, e.googleCalls(t), "a proof that fails the claims check never reaches Google")
	require.Empty(t, e.mock.State().Registrations)

	// The same claims with none of the changes pass: the mock doesn't check the signature.
	conn, err := e.relay.StartConnection(t.Context(), "https://fleet.example.com", customer)
	require.NoError(t, err)
	code, _ := e.finish(t, conn.FleetServerSecret, customer, unsignedJWT(header, claims(conn.Nonce, nil)))
	require.Equal(t, http.StatusOK, code)
}

func TestConnectProofRefusedByGoogle(t *testing.T) {
	refused := func(t *testing.T, e *env, customerID string) {
		conn, err := e.relay.StartConnection(t.Context(), "https://fleet.example.com", customerID)
		require.NoError(t, err)
		code, errCode := e.finish(t, conn.FleetServerSecret, customerID, e.signProof(t, conn.Nonce))
		require.Equal(t, http.StatusForbidden, code)
		require.Equal(t, "proof_refused", errCode)
		require.Empty(t, e.mock.State().Registrations)
	}

	t.Run("the admin can't act in the customer", func(t *testing.T) {
		e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
		e.mock.SetCustomerAdmins(customer, "someone@example.com")
		refused(t, e, customer)
		// The token was revoked all the same.
		require.Equal(t, []string{"POST /token", "GET /v1/devices", "POST /revoke"}, e.googleCalls(t))
	})

	t.Run("a customer Google doesn't know", func(t *testing.T) {
		e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
		refused(t, e, "C09other00")
	})

	t.Run("the read-only scope isn't delegated", func(t *testing.T) {
		e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
		e.mock.SetReadOnlyScope(false)
		refused(t, e, customer)
		require.Equal(t, []string{"POST /token"}, e.googleCalls(t))
	})

	t.Run("Google is unreachable", func(t *testing.T) {
		e := newEnv(t, mockserver.Config{Relay: true, ProofGoogleURL: "http://127.0.0.1:1"})
		conn, err := e.relay.StartConnection(t.Context(), "https://fleet.example.com", customer)
		require.NoError(t, err)
		code, errCode := e.finish(t, conn.FleetServerSecret, customer, e.signProof(t, conn.Nonce))
		require.Equal(t, http.StatusBadGateway, code)
		require.Equal(t, "google_unavailable", errCode)
		require.Empty(t, e.mock.State().Registrations)
	})
}

func TestConnectDeletePending(t *testing.T) {
	e := newEnv(t, mockserver.Config{Relay: true, Google: true, CustomerIDs: []string{customer}})
	ctx := t.Context()
	conn, err := e.relay.StartConnection(ctx, "https://fleet.example.com", customer)
	require.NoError(t, err)
	require.NoError(t, e.relay.Deregister(ctx, "https://fleet.example.com", customer, conn.FleetServerSecret))
	require.Empty(t, e.mock.State().Pending)
	_, err = e.relay.ConnectionStatus(ctx, "https://fleet.example.com", conn.FleetServerSecret)
	require.True(t, fleet.IsNotFound(err), "%v", err)
	code, errCode := e.finish(t, conn.FleetServerSecret, customer, e.signProof(t, conn.Nonce))
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "unknown_connection", errCode)

	err = e.relay.Deregister(ctx, "https://fleet.example.com", customer, conn.FleetServerSecret)
	require.True(t, fleet.IsNotFound(err), "%v", err)
}

func TestGoogleTokenScopes(t *testing.T) {
	e := newEnv(t, mockserver.Config{Google: true, CustomerIDs: []string{customer}})
	bare := strings.TrimPrefix(customer, "C")
	list := func(token string) int {
		status, _ := e.do(t, "GET", "/v1/devices?customer=customers/"+bare, "", map[string]string{"Authorization": "Bearer " + token}, nil)
		return status
	}

	// A read-only token lists devices but can't change a client state.
	readOnly := e.token(t, readOnlyScope, "admin@example.com")
	require.Equal(t, http.StatusOK, list(readOnly))
	status, _ := e.do(t, "PATCH", "/v1/devices/d1/deviceUsers/u1/clientStates/"+bare+"-fleet?customer=customers/"+bare+"&updateMask=managed", "",
		map[string]string{"Authorization": "Bearer " + readOnly}, map[string]string{"managed": "MANAGED"})
	require.Equal(t, http.StatusForbidden, status)
	require.Empty(t, e.mock.State().Devices)
	// A token for another scope lists nothing.
	require.Equal(t, http.StatusForbidden, list(e.token(t, "https://www.googleapis.com/auth/cloud-identity.devices.lookup", "admin@example.com")))

	// Token info names the scope and the service account's client ID.
	status, b := e.tokenInfo(t, readOnly)
	require.Equal(t, http.StatusOK, status, string(b))
	var info struct {
		Scope string `json:"scope"`
		Azp   string `json:"azp"`
	}
	require.NoError(t, json.Unmarshal(b, &info))
	require.Equal(t, readOnlyScope, info.Scope)
	require.Regexp(t, `^[0-9]+$`, info.Azp)

	// A revoked token is gone.
	res, err := e.http.PostForm(e.srv.URL+"/revoke", url.Values{"token": {readOnly}})
	require.NoError(t, err)
	res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	status, _ = e.tokenInfo(t, readOnly)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, http.StatusUnauthorized, list(readOnly))

	// Without the read-only scope in the delegation, Google refuses to issue it.
	e.mock.SetReadOnlyScope(false)
	err = e.cloudIdentityAs(t, cag.Credentials{AdminEmail: "admin@example.com", CustomerID: customer, ReadOnly: true}).CheckDelegation(t.Context())
	require.True(t, cag.IsAuthError(err), "%v", err)
	require.Contains(t, err.Error(), "unauthorized_client")
	require.NoError(t, e.cloudIdentity(t, customer).CheckDelegation(t.Context()))
}

func TestGoogleCustomerAdmins(t *testing.T) {
	e := newEnv(t, mockserver.Config{Google: true, CustomerIDs: []string{customer}})
	e.mock.SetCustomerAdmins(customer, "Admin@Example.com")
	require.NoError(t, e.cloudIdentity(t, customer).CheckDelegation(t.Context()))
	err := e.cloudIdentityAs(t, cag.Credentials{AdminEmail: "someone@example.com", CustomerID: customer}).CheckDelegation(t.Context())
	require.True(t, cag.IsAuthError(err), "%v", err)

	// No admins named: any admin may act.
	e.mock.SetCustomerAdmins(customer)
	require.NoError(t, e.cloudIdentityAs(t, cag.Credentials{AdminEmail: "someone@example.com", CustomerID: customer}).CheckDelegation(t.Context()))
}
