//go:build linux

package entratoken

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeBrokerRequest struct {
	method string
	// params is the request JSON the method was called with.
	params string
}

// newFakeBroker serves himmelblaud's protocol on a socket that brokerCall uses for the test: it
// writes what reply returns for each request and, like the daemon, keeps the connection open.
func newFakeBroker(t *testing.T, reply func(fakeBrokerRequest) []byte) *[]fakeBrokerRequest {
	// A short path: Unix socket paths are limited to about 100 bytes.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "b.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skipf("unix socket in %s: %v", dir, err)
	}
	prev := himmelblauBrokerSocket
	himmelblauBrokerSocket = path

	var (
		mu       sync.Mutex
		requests []fakeBrokerRequest
		conns    []net.Conn
	)
	t.Cleanup(func() {
		himmelblauBrokerSocket = prev
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
			go func() {
				var raw []byte
				buf := make([]byte, 4096)
				for !json.Valid(raw) {
					n, err := conn.Read(buf)
					raw = append(raw, buf[:n]...)
					if err != nil {
						return
					}
				}
				var msg map[string][]string
				if !assert.NoError(t, json.Unmarshal(raw, &msg)) || !assert.Len(t, msg, 1) {
					return
				}
				var req fakeBrokerRequest
				for method, args := range msg {
					if !assert.Len(t, args, 3) {
						return
					}
					assert.Equal(t, "0.0", args[0])
					req = fakeBrokerRequest{method: method, params: args[2]}
				}
				mu.Lock()
				requests = append(requests, req)
				mu.Unlock()
				_, _ = conn.Write(reply(req))
			}()
		}
	}()
	return &requests
}

func TestHimmelblauAuthorize(t *testing.T) {
	const (
		redirect = "msauth.com.fleetdm.orbit://auth"
		upn      = "user@example.onmicrosoft.com"
	)
	requests := newFakeBroker(t, func(req fakeBrokerRequest) []byte {
		switch req.method {
		case "getAccounts":
			return []byte(`{"accounts":[{"username":"` + upn + `","realm":"tenant"}]}`)
		case "acquirePrtSsoCookie":
			var params struct {
				SSOURL  string `json:"ssoUrl"`
				Account struct {
					Username string `json:"username"`
				} `json:"account"`
			}
			// The handler runs outside the test goroutine, where require can't stop the test.
			if err := json.Unmarshal([]byte(req.params), &params); err != nil {
				t.Errorf("unmarshal acquirePrtSsoCookie params: %v", err)
				return []byte(`{}`)
			}
			assert.Equal(t, upn, params.Account.Username)
			u, err := url.Parse(params.SSOURL)
			if err != nil {
				t.Errorf("parse ssoUrl: %v", err)
				return []byte(`{}`)
			}
			// Like Himmelblau, bind the cookie to the URL's sso_nonce.
			content := "h.first.s"
			if n := u.Query().Get("sso_nonce"); n != "" {
				content = "h.for-" + n + ".s"
			}
			return []byte(`{"cookieName":"x-ms-RefreshTokenCredential","cookieContent":"` + content + `","account":{"username":"` + upn + `"}}`)
		}
		return []byte(`{"error":{"context":"unknown method","status":0,"subStatus":0}}`)
	})

	var cookies []string
	entra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookies = append(cookies, r.Header.Get("Cookie"))
		q := r.URL.Query()
		if q.Get("sso_nonce") == "" {
			q.Set("sso_nonce", "n1")
			w.Header().Set("Location", r.URL.Path+"?"+q.Encode())
			w.WriteHeader(http.StatusFound)
			return
		}
		if r.Header.Get("Cookie") != "x-ms-RefreshTokenCredential=h.for-n1.s" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Location", redirect+"/?code=abc")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(entra.Close)

	q := url.Values{"client_id": {"x"}, "redirect_uri": {redirect}}
	resp, err := authorize(t.Context(), entra.URL+"/tenant/oauth2/v2.0/authorize?"+q.Encode())
	require.NoError(t, err)
	code, err := extractCode(resp, redirect)
	require.NoError(t, err)
	require.Equal(t, "abc", code)
	require.Equal(t, []string{"x-ms-RefreshTokenCredential=h.first.s", "x-ms-RefreshTokenCredential=h.for-n1.s"}, cookies)

	var methods []string
	for _, r := range *requests {
		methods = append(methods, r.method)
	}
	require.Equal(t, []string{"getAccounts", "acquirePrtSsoCookie", "getAccounts", "acquirePrtSsoCookie"}, methods)
}

func TestHimmelblauBrokerCall(t *testing.T) {
	t.Run("reply split across writes", func(t *testing.T) {
		newFakeBroker(t, func(fakeBrokerRequest) []byte { return []byte(" {\"accounts\":\n[]}\n") })
		reply, err := brokerCall(t.Context(), "getAccounts", struct{}{})
		require.NoError(t, err)
		require.JSONEq(t, `{"accounts":[]}`, string(reply))
	})

	t.Run("daemon error keeps only its context", func(t *testing.T) {
		newFakeBroker(t, func(fakeBrokerRequest) []byte {
			return []byte(`{"error":{"context":"Unable to find account","status":0,"subStatus":0,"secret":"s3cret"}}`)
		})
		_, err := himmelblauPRTCookie(t.Context(), "https://login.example/authorize?nonce=host-nonce")
		require.EqualError(t, err, "Himmelblau getAccounts: Unable to find account")
	})

	t.Run("no account", func(t *testing.T) {
		newFakeBroker(t, func(fakeBrokerRequest) []byte { return []byte(`{"accounts":[]}`) })
		_, err := himmelblauPRTCookie(t.Context(), "https://login.example/authorize")
		require.ErrorContains(t, err, "no Entra account")
	})

	t.Run("reply without a cookie doesn't leak the reply", func(t *testing.T) {
		newFakeBroker(t, func(req fakeBrokerRequest) []byte {
			if req.method == "getAccounts" {
				return []byte(`{"accounts":[{"username":"u@example.com"}]}`)
			}
			return []byte(`{"cookieName":"x-ms-RefreshTokenCredential","other":"s3cret"}`)
		})
		_, err := himmelblauPRTCookie(t.Context(), "https://login.example/authorize?nonce=host-nonce")
		require.ErrorContains(t, err, "reply without a cookie")
		require.NotContains(t, err.Error(), "s3cret")
		require.NotContains(t, err.Error(), "host-nonce")
	})

	t.Run("oversized reply", func(t *testing.T) {
		newFakeBroker(t, func(fakeBrokerRequest) []byte {
			return []byte(`{"accounts":"` + strings.Repeat("a", himmelblauMaxReplySize+(128<<10)))
		})
		_, err := brokerCall(t.Context(), "getAccounts", struct{}{})
		require.ErrorContains(t, err, "too large")
	})

	t.Run("reply that never parses", func(t *testing.T) {
		newFakeBroker(t, func(fakeBrokerRequest) []byte { return []byte(`{"accounts":[`) })
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := brokerCall(ctx, "getAccounts", struct{}{})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Less(t, time.Since(start), 5*time.Second)
	})

	t.Run("no daemon", func(t *testing.T) {
		prev := himmelblauBrokerSocket
		himmelblauBrokerSocket = filepath.Join(t.TempDir(), "missing.sock")
		t.Cleanup(func() { himmelblauBrokerSocket = prev })
		_, err := brokerCall(t.Context(), "getAccounts", struct{}{})
		require.ErrorContains(t, err, "connect to Himmelblau")

	})
}

func setHimmelblauConfigFile(t *testing.T, exists bool) {
	path := filepath.Join(t.TempDir(), "himmelblau.conf")
	if exists {
		require.NoError(t, os.WriteFile(path, nil, 0o644))
	}
	prev := himmelblauConfigFile
	himmelblauConfigFile = path
	t.Cleanup(func() { himmelblauConfigFile = prev })
}

func TestGetIDTokenAsLoggedInUserNoHimmelblau(t *testing.T) {
	// A running daemon isn't what makes a Himmelblau host.
	newFakeBroker(t, func(fakeBrokerRequest) []byte { return []byte(`{}`) })
	setHimmelblauConfigFile(t, false)
	_, err := GetIDTokenAsLoggedInUser(t.Context(), Request{
		TenantID:    "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b",
		ClientID:    "d6f479f6-9b7c-459d-baa4-9146b15e93bb",
		RedirectURI: DefaultRedirectURI,
		Nonce:       "host.mac",
	})
	require.ErrorIs(t, err, ErrNoHimmelblau)
}

func TestGetIDTokenAsLoggedInUserNoUser(t *testing.T) {
	// No daemon socket: the config file alone keeps the host on the token path.
	setHimmelblauConfigFile(t, true)
	req := Request{
		TenantID:    "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b",
		ClientID:    "d6f479f6-9b7c-459d-baa4-9146b15e93bb",
		RedirectURI: DefaultRedirectURI,
		Nonce:       "host.mac",
	}
	prev := loggedInGuiUser
	t.Cleanup(func() { loggedInGuiUser = prev })

	// Nobody logged in at all, and users logged in without a desktop session: orbit waits for one in both cases.
	loggedInGuiUser = func() (*user.User, error) { return nil, fmt.Errorf("get login users: %w", user.ErrNoUserSession) }
	_, err := GetIDTokenAsLoggedInUser(t.Context(), req)
	require.ErrorIs(t, err, ErrNoUserLoggedIn)
	loggedInGuiUser = func() (*user.User, error) { return nil, nil }
	_, err = GetIDTokenAsLoggedInUser(t.Context(), req)
	require.ErrorIs(t, err, ErrNoUserLoggedIn)

	// A failure to list users is a failed attempt.
	loggedInGuiUser = func() (*user.User, error) { return nil, errors.New("loginctl list-users exec failed") }
	_, err = GetIDTokenAsLoggedInUser(t.Context(), req)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNoUserLoggedIn)
}

func TestChildFailureReason(t *testing.T) {
	require.Equal(t, ": authorize: AADSTS50058", childFailureReason("profile noise\n"+ChildErrorPrefix+"authorize: AADSTS50058\n"))
	// Anything else on stdout could be a token.
	require.Empty(t, childFailureReason("h.p.s\n"))
	require.Empty(t, childFailureReason(""))
	require.Len(t, childFailureReason(ChildErrorPrefix+strings.Repeat("a", 1000)), 302)
}
