package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnrollSendsEUAToken(t *testing.T) {
	// nolint:gosec // not a real credential, test-only JWT fragment
	euaTokenValue := "eyJhbGciOiJSUzI1NiJ9.test-eua-token"
	const testNodeKey = "test-node-key-abc"

	testCases := []struct {
		name   string
		token  string
		assert func(t *testing.T, receivedBody fleet.EnrollOrbitRequest, rawBody []byte)
	}{
		{
			name:  "eua_token included in enroll request when set",
			token: euaTokenValue,
			assert: func(t *testing.T, receivedBody fleet.EnrollOrbitRequest, rawBody []byte) {
				require.Equal(t, euaTokenValue, receivedBody.EUAToken)
			},
		},
		{
			name:  "eua_token omitted from enroll request when empty",
			token: "",
			assert: func(t *testing.T, receivedBody fleet.EnrollOrbitRequest, rawBody []byte) {
				// Verify the eua_token key is not present in the JSON body (omitempty).
				require.Falsef(t, bytes.Contains(rawBody, []byte(`"eua_token"`)),
					"eua_token should not appear in JSON when empty, got: %s", string(rawBody))
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var receivedBody fleet.EnrollOrbitRequest
			var rawBody []byte

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var err error
				rawBody, err = io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.NoError(t, json.Unmarshal(rawBody, &receivedBody))

				resp := fleet.EnrollOrbitResponse{OrbitNodeKey: testNodeKey}
				w.Header().Set("Content-Type", "application/json")
				err = json.NewEncoder(w).Encode(resp)
				assert.NoError(t, err)
			}))
			defer srv.Close()

			oc := &OrbitClient{
				enrollSecret: "secret",
				hostInfo:     fleet.OrbitHostInfo{HardwareUUID: "uuid-1", Platform: "windows"},
			}
			oc.SetEUAToken(tc.token)
			bc, err := NewBaseClient(srv.URL, true, "", "", nil, fleet.CapabilityMap{}, nil)
			require.NoError(t, err)
			oc.BaseClient = bc

			nodeKey, err := oc.enroll()
			require.NoError(t, err)
			require.Equal(t, testNodeKey, nodeKey)
			require.Equal(t, "secret", receivedBody.EnrollSecret)
			require.Equal(t, "uuid-1", receivedBody.HardwareUUID)

			tc.assert(t, receivedBody, rawBody)
		})
	}
}

func TestEnrollWithEntraIDToken(t *testing.T) {
	tokenReq := fleet.OrbitEntraDeviceTokenRequest{TenantID: "tenant", ClientID: "client", Nonce: "uuid-1.mac"}
	// nolint:gosec // not a real credential
	const idToken = "header.payload.signature"

	// authRequired answers like Fleet does when the end user must authenticate, with the token request if withRequest.
	authRequired := func(t *testing.T, w http.ResponseWriter, withRequest bool) {
		body := map[string]any{
			"message": fleet.OrbitIDPAuthRequiredMessage,
			"errors":  []map[string]string{{"name": "base", "reason": fleet.OrbitIDPAuthRequiredMessage}},
		}
		if withRequest {
			body["entra_token_request"] = tokenReq
		}
		w.WriteHeader(http.StatusUnauthorized)
		assert.NoError(t, json.NewEncoder(w).Encode(body))
	}

	type result struct {
		key        string
		sentTokens []string
		tokenCalls int
		ssoOpened  int
		// ssoOpenedAt is the number of enroll requests sent when the SSO window first opened.
		ssoOpenedAt int
	}
	// run enrolls against a server that accepts the enroll request once accept returns true. The SSO window function fails
	// after recording the call, which keeps the enroll loop from sleeping like it does once the browser is open.
	run := func(t *testing.T, withRequest bool, getToken func(call int) (string, error), accept func(req fleet.EnrollOrbitRequest, call int) bool) result {
		t.Setenv("FLEETD_ENROLL_RETRY_INTERVAL", "1ms")
		origEnroll, origRetry := entraTokenEnrollDelay, entraTokenRetryDelay
		entraTokenEnrollDelay, entraTokenRetryDelay = 0, 0
		t.Cleanup(func() { entraTokenEnrollDelay, entraTokenRetryDelay = origEnroll, origRetry })
		_, nodeKeyPath := newNodeKeyFile(t, "")

		var res result
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req fleet.EnrollOrbitRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			res.sentTokens = append(res.sentTokens, req.EntraIDToken)
			if accept(req, len(res.sentTokens)) {
				writeEnrollResponse(t, w, "new-key")
				return
			}
			authRequired(t, w, withRequest)
		}))
		t.Cleanup(srv.Close)

		oc := newReenrollTestClient(t, srv.URL, nodeKeyPath)
		oc.SetOpenSSOWindowFunc(func() error {
			res.ssoOpened++
			if res.ssoOpened == 1 {
				res.ssoOpenedAt = len(res.sentTokens)
			}
			return assert.AnError
		})
		if getToken != nil {
			oc.SetEntraIDTokenFunc(func(req fleet.OrbitEntraDeviceTokenRequest) (string, error) {
				assert.Equal(t, tokenReq, req)
				res.tokenCalls++
				return getToken(res.tokenCalls)
			})
		}
		key, err := oc.getNodeKeyOrEnroll()
		require.NoError(t, err)
		res.key = key
		// The token is the end user's credential and isn't kept after enrolling.
		require.Empty(t, oc.entraIDToken)
		require.Zero(t, oc.entraTokenFailures)
		return res
	}
	hasToken := func(req fleet.EnrollOrbitRequest, _ int) bool { return req.EntraIDToken == idToken }
	afterCalls := func(n int) func(fleet.EnrollOrbitRequest, int) bool {
		return func(_ fleet.EnrollOrbitRequest, call int) bool { return call > n }
	}

	t.Run("token enrolls without opening the SSO window", func(t *testing.T) {
		res := run(t, true, func(int) (string, error) { return idToken, nil }, hasToken)
		require.Equal(t, "new-key", res.key)
		require.Equal(t, []string{"", idToken}, res.sentTokens)
		require.Equal(t, 1, res.tokenCalls)
		require.Zero(t, res.ssoOpened)
	})

	t.Run("three failures then the SSO window", func(t *testing.T) {
		res := run(t, true, func(int) (string, error) { return "", assert.AnError }, afterCalls(5))
		require.Equal(t, 3, res.tokenCalls)
		// One enroll request per failed token, then the browser.
		require.Equal(t, 4, res.ssoOpenedAt)
		require.Equal(t, []string{"", "", "", "", "", ""}, res.sentTokens)
	})

	t.Run("a token that works on the second try", func(t *testing.T) {
		res := run(t, true, func(call int) (string, error) {
			if call == 1 {
				return "", assert.AnError
			}
			return idToken, nil
		}, hasToken)
		require.Equal(t, []string{"", "", idToken}, res.sentTokens)
		require.Zero(t, res.ssoOpened)
	})

	t.Run("no Entra tokens on this host goes to the SSO window at once", func(t *testing.T) {
		res := run(t, true, func(int) (string, error) { return "", ErrEntraTokenUnavailable }, afterCalls(3))
		require.Equal(t, 1, res.tokenCalls)
		require.Equal(t, 1, res.ssoOpenedAt)
		require.Equal(t, 3, res.ssoOpened)
	})

	t.Run("no logged-in user never opens the SSO window", func(t *testing.T) {
		res := run(t, true, func(call int) (string, error) {
			if call <= 10 {
				return "", ErrEntraTokenNoUser
			}
			return idToken, nil
		}, hasToken)
		require.Equal(t, 11, res.tokenCalls)
		require.Len(t, res.sentTokens, 12)
		require.Zero(t, res.ssoOpened)
	})

	t.Run("server rejects the tokens then the SSO window", func(t *testing.T) {
		res := run(t, true, func(int) (string, error) { return idToken, nil }, afterCalls(5))
		require.Equal(t, 3, res.tokenCalls)
		// A rejected token isn't sent again.
		require.Equal(t, []string{"", idToken, idToken, idToken, "", ""}, res.sentTokens)
		require.Equal(t, 4, res.ssoOpenedAt)
	})

	t.Run("no token request behaves as before", func(t *testing.T) {
		res := run(t, false, func(int) (string, error) { return idToken, nil }, afterCalls(2))
		require.Zero(t, res.tokenCalls)
		require.Equal(t, []string{"", "", ""}, res.sentTokens)
		require.Equal(t, 1, res.ssoOpenedAt)
	})

	t.Run("no token function behaves as before", func(t *testing.T) {
		res := run(t, true, nil, afterCalls(2))
		require.Equal(t, []string{"", "", ""}, res.sentTokens)
		require.Equal(t, 1, res.ssoOpenedAt)
	})
}

func TestParseResponseEndUserAuthRequired(t *testing.T) {
	bc, err := NewBaseClient("https://test.com", true, "", "", nil, fleet.CapabilityMap{}, nil)
	require.NoError(t, err)
	parse := func(body string) error {
		return bc.ParseResponse("POST", "/api/fleet/orbit/enroll", &http.Response{
			StatusCode: http.StatusUnauthorized,
			Body:       io.NopCloser(bytes.NewBufferString(body)),
		}, &struct{}{})
	}
	const base = `"message": "END_USER_AUTH_REQUIRED", "errors": [{"name": "base", "reason": "END_USER_AUTH_REQUIRED"}]`

	err = parse(`{` + base + `}`)
	require.ErrorIs(t, err, ErrEndUserAuthRequired)
	_, ok := errors.AsType[*EndUserAuthRequiredError](err)
	require.False(t, ok)

	err = parse(`{` + base + `, "entra_token_request": {"tenant_id": "t", "client_id": "c", "nonce": "n"}}`)
	require.ErrorIs(t, err, ErrEndUserAuthRequired)
	require.NotErrorIs(t, err, ErrUnauthenticated)
	authErr, ok := errors.AsType[*EndUserAuthRequiredError](err)
	require.True(t, ok)
	require.Equal(t, &fleet.OrbitEntraDeviceTokenRequest{TenantID: "t", ClientID: "c", Nonce: "n"}, authErr.EntraTokenRequest)

	// A token request only means something with END_USER_AUTH_REQUIRED.
	err = parse(`{"message": "Authentication required", "entra_token_request": {"tenant_id": "t", "client_id": "c", "nonce": "n"}}`)
	require.ErrorIs(t, err, ErrUnauthenticated)
	require.ErrorIs(t, parse(`not json`), ErrUnauthenticated)
}
