package conditional_access_google

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/require"
)

const origin = "https://fleet.example.com"

type recordedRequest struct {
	method, path, origin, auth string
	body                       map[string]string
}

// newTestRelay returns the client itself, so its connection calls can be tested before
// the Relay interface carries them.
func newTestRelay(t *testing.T, status int, response string) (*relay, *[]recordedRequest) {
	uri, requests := newRecordingServer(t, status, response)
	return NewRelay(uri, AllowHTTP()).(*relay), requests
}

func newRecordingServer(t *testing.T, status int, response string) (string, *[]recordedRequest) {
	var requests []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests = append(requests, recordedRequest{
			method: r.Method, path: r.URL.Path, origin: r.Header.Get("Origin"), auth: r.Header.Get("Authorization"), body: body,
		})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &requests
}

func TestRegister(t *testing.T) {
	p, requests := newTestRelay(t, http.StatusOK, `{"fleetServerSecret":"s3cret"}`)

	resp, err := p.Register(t.Context(), origin, "C02cajzvg")
	require.NoError(t, err)
	require.Equal(t, &Registration{FleetServerSecret: "s3cret"}, resp)
	require.Equal(t, []recordedRequest{{
		method: http.MethodPost,
		path:   "/api/v1/google-conditional-access",
		origin: origin,
		body:   map[string]string{"googleCustomerId": "C02cajzvg"},
	}}, *requests)
}

func TestRegisterWithoutSecretFails(t *testing.T) {
	p, _ := newTestRelay(t, http.StatusOK, `{}`)
	_, err := p.Register(t.Context(), origin, "C02cajzvg")
	require.ErrorContains(t, err, "fleetServerSecret")
}

func TestStartConnection(t *testing.T) {
	p, requests := newTestRelay(t, http.StatusOK, `{"fleetServerSecret":"s3cret","nonce":"n0nce"}`)

	conn, err := p.StartConnection(t.Context(), origin, "C02cajzvg")
	require.NoError(t, err)
	require.Equal(t, &Connection{FleetServerSecret: "s3cret", Nonce: "n0nce"}, conn)
	require.Equal(t, []recordedRequest{{
		method: http.MethodPost,
		path:   "/api/v1/google-conditional-access/connect",
		origin: origin,
		body:   map[string]string{"googleCustomerId": "C02cajzvg"},
	}}, *requests)
}

func TestStartConnectionIncompleteResponse(t *testing.T) {
	for _, response := range []string{`{"nonce":"n0nce"}`, `{"fleetServerSecret":"s3cret"}`} {
		p, _ := newTestRelay(t, http.StatusOK, response)
		_, err := p.StartConnection(t.Context(), origin, "C02cajzvg")
		require.Error(t, err, response)
	}
}

func TestFinishConnection(t *testing.T) {
	p, requests := newTestRelay(t, http.StatusOK, `{"result":"connected"}`)

	require.NoError(t, p.FinishConnection(t.Context(), origin, "C02cajzvg", "pending-s3cret", "signed.request.here"))
	require.Equal(t, []recordedRequest{{
		method: http.MethodPost,
		path:   "/api/v1/google-conditional-access/connect/finish",
		origin: origin,
		auth:   "Bearer pending-s3cret",
		body:   map[string]string{"googleCustomerId": "C02cajzvg", "assertion": "signed.request.here"},
	}}, *requests)

	p, _ = newTestRelay(t, http.StatusOK, `{"result":"pending"}`)
	require.Error(t, p.FinishConnection(t.Context(), origin, "C02cajzvg", "pending-s3cret", "signed.request.here"))
}

func TestFinishConnectionErrorOmitsAssertion(t *testing.T) {
	p, _ := newTestRelay(t, http.StatusInternalServerError, "boom")
	err := p.FinishConnection(t.Context(), origin, "C02cajzvg", "pending-s3cret", "signed.request.here")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "signed.request.here")
	require.NotContains(t, err.Error(), "pending-s3cret")
}

func TestConnectionStatus(t *testing.T) {
	for _, want := range []ConnectionState{ConnectionPending, ConnectionConnected} {
		p, requests := newTestRelay(t, http.StatusOK, `{"status":"`+string(want)+`"}`)
		got, err := p.ConnectionStatus(t.Context(), origin, "s3cret")
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Equal(t, []recordedRequest{{
			method: http.MethodPost,
			path:   "/api/v1/google-conditional-access/connect/status",
			origin: origin,
			auth:   "Bearer s3cret",
		}}, *requests)
	}

	p, _ := newTestRelay(t, http.StatusNotFound, `{"error":"unknown_connection"}`)
	_, err := p.ConnectionStatus(t.Context(), origin, "s3cret")
	require.True(t, fleet.IsNotFound(err), "%v", err)
	require.Equal(t, RelayErrorUnknownConnection, RelayErrorCode(err))

	// A 404 that isn't the relay's own answer says nothing about the connection.
	for _, response := range []string{"Not Found", `{"error":"invalid_request"}`} {
		p, _ = newTestRelay(t, http.StatusNotFound, response)
		_, err = p.ConnectionStatus(t.Context(), origin, "s3cret")
		se, ok := errors.AsType[*RelayStatusError](err)
		require.True(t, ok, "%s: %v", response, err)
		require.Equal(t, http.StatusNotFound, se.StatusCode())
		require.False(t, fleet.IsNotFound(err), response)
	}

	p, _ = newTestRelay(t, http.StatusOK, `{"status":"maybe"}`)
	_, err = p.ConnectionStatus(t.Context(), origin, "s3cret")
	require.Error(t, err)
}

func TestConnectionCallsRequireSecret(t *testing.T) {
	p, requests := newTestRelay(t, http.StatusOK, `{"result":"connected","status":"connected"}`)

	require.Error(t, p.FinishConnection(t.Context(), origin, "C02cajzvg", "", "signed.request.here"))
	_, err := p.ConnectionStatus(t.Context(), origin, "")
	require.Error(t, err)
	require.False(t, fleet.IsNotFound(err))
	require.Empty(t, *requests)
}

func TestRelayErrorCodes(t *testing.T) {
	p, _ := newTestRelay(t, http.StatusNotFound, `{"error":"unknown_connection"}`)
	err := p.FinishConnection(t.Context(), origin, "C02cajzvg", "s3cret", "signed.request.here")
	require.Equal(t, RelayErrorUnknownConnection, RelayErrorCode(err))
	se, ok := errors.AsType[*RelayStatusError](err)
	require.True(t, ok, "%v", err)
	require.Equal(t, http.StatusNotFound, se.StatusCode())
	// Only a status check reads a 404 as "no such connection".
	require.False(t, fleet.IsNotFound(err))

	// A body that isn't the relay's JSON has no code.
	p, _ = newTestRelay(t, http.StatusBadGateway, "<html>proxy error</html>")
	_, err = p.StartConnection(t.Context(), origin, "C02cajzvg")
	require.Error(t, err)
	require.Empty(t, RelayErrorCode(err))
	require.Empty(t, RelayErrorCode(errors.New("not a relay error")))
}

func TestDeregister(t *testing.T) {
	p, requests := newTestRelay(t, http.StatusOK, ``)

	require.NoError(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"))
	require.Equal(t, []recordedRequest{{
		method: http.MethodDelete,
		path:   "/api/v1/google-conditional-access",
		origin: origin,
		body:   map[string]string{"googleCustomerId": "C02cajzvg", "fleetServerSecret": "s3cret"},
	}}, *requests)
}

func TestDeregisterNotFound(t *testing.T) {
	p, _ := newTestRelay(t, http.StatusNotFound, `{"error":"not found"}`)
	err := p.Deregister(t.Context(), origin, "C02cajzvg", "wrong")
	require.True(t, fleet.IsNotFound(err))
}

func TestRelayStatusError(t *testing.T) {
	p, _ := newTestRelay(t, http.StatusConflict, "registered from another origin\n")
	_, err := p.StartConnection(t.Context(), origin, "C02cajzvg")
	se, ok := errors.AsType[*RelayStatusError](err)
	require.True(t, ok)
	require.Equal(t, http.StatusConflict, se.StatusCode())
	require.Equal(t, "registered from another origin", se.Body())
	require.False(t, fleet.IsNotFound(err))
	// The caller names the operation, so the error carries only fleetdm.com's answer.
	require.EqualError(t, err, "409: registered from another origin")
	require.EqualError(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"), "409: registered from another origin")

	// A coded answer reads as its code, without the JSON around it.
	p, _ = newTestRelay(t, http.StatusConflict, `{"error":"already_connected"}`)
	_, err = p.StartConnection(t.Context(), origin, "C02cajzvg")
	require.EqualError(t, err, "409: already_connected")

	// Only Deregister and a status check treat a 404 as "not found".
	p, _ = newTestRelay(t, http.StatusNotFound, `{"error":"not found"}`)
	_, err = p.StartConnection(t.Context(), origin, "C02cajzvg")
	require.False(t, fleet.IsNotFound(err))
}

func TestRelayResponseBodies(t *testing.T) {
	// An empty 2xx body is fine when no response is expected.
	p, _ := newTestRelay(t, http.StatusNoContent, ``)
	require.NoError(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"))

	p, _ = newTestRelay(t, http.StatusOK, ``)
	_, err := p.StartConnection(t.Context(), origin, "C02cajzvg")
	require.ErrorContains(t, err, "empty response body")

	p, _ = newTestRelay(t, http.StatusOK, `{"fleetServerSecret":"`+strings.Repeat("x", maxRelayResponseBytes)+`"}`)
	_, err = p.StartConnection(t.Context(), origin, "C02cajzvg")
	require.ErrorContains(t, err, "exceeds")
}

func TestRelayRequiresOriginAndValidURI(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	t.Cleanup(srv.Close)

	p := NewRelay(srv.URL, AllowHTTP()).(*relay)
	_, err := p.StartConnection(t.Context(), "", "C02cajzvg")
	require.ErrorContains(t, err, "missing origin")

	// An unusable or unparsable URI fails the request, not NewRelay.
	for _, uri := range []string{"fleetdm.com", srv.URL + "?x=1", srv.URL + "#frag", srv.URL + "/%zz"} {
		p := NewRelay(uri, AllowHTTP())
		require.ErrorContains(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"), "invalid relay uri", uri)
	}
	require.False(t, called)
}

func TestRelayTrimsTrailingSlashes(t *testing.T) {
	uri, requests := newRecordingServer(t, http.StatusOK, ``)
	p := NewRelay(uri+"/", AllowHTTP())

	require.NoError(t, p.Deregister(t.Context(), origin+"/", "C02cajzvg", "s3cret"))
	require.Len(t, *requests, 1)
	require.Equal(t, "/api/v1/google-conditional-access", (*requests)[0].path)
	require.Equal(t, origin, (*requests)[0].origin)
}

func TestRelayDoesNotFollowRedirects(t *testing.T) {
	targetCalled := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalled = true }))
	t.Cleanup(target.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+registrationPath, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	p := NewRelay(srv.URL, AllowHTTP()).(*relay)
	err := p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret")
	se, ok := errors.AsType[*RelayStatusError](err)
	require.True(t, ok, err)
	require.Equal(t, http.StatusTemporaryRedirect, se.StatusCode())
	require.False(t, targetCalled)
}

func TestDeregisterIgnoresLargeBody(t *testing.T) {
	p, _ := newTestRelay(t, http.StatusOK, strings.Repeat("x", maxRelayResponseBytes+1))
	require.NoError(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"))
}

func TestRelayStopsOnCancel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	p := NewRelay(srv.URL, AllowHTTP()).(*relay)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := p.StartConnection(ctx, origin, "C02cajzvg")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 5*time.Second)
}

func TestRelayRequiresHTTPS(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	t.Cleanup(srv.Close)

	// Plain HTTP needs AllowHTTP.
	for _, uri := range []string{srv.URL, "ftp://fleetdm.example.com"} {
		p := NewRelay(uri)
		require.ErrorContains(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"), "must use https", uri)
	}
	require.False(t, called)

	// The allowance is for HTTP only.
	p := NewRelay("ftp://fleetdm.example.com", AllowHTTP())
	require.ErrorContains(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"), "must use https")

	// HTTPS needs no allowance.
	p = NewRelay("https://127.0.0.1:1")
	// Nothing listens there, so the send fails.
	require.ErrorContains(t, p.Deregister(t.Context(), origin, "C02cajzvg", "s3cret"), "send request")
}

func TestSignInURL(t *testing.T) {
	r := NewRelay("https://fleetdm.example.com/")
	u, err := r.SignInURL("C02cajzvg", "host uuid/1", "tok+en")
	require.NoError(t, err)
	require.Equal(t, "https://fleetdm.example.com/api/v1/google-conditional-access/sign-in?googleCustomerId=C02cajzvg&hostUuid=host+uuid%2F1&token=tok%2Ben", u)

	_, err = NewRelay("http://insecure.example.com").SignInURL("C02cajzvg", "h", "t")
	require.Error(t, err)
}
