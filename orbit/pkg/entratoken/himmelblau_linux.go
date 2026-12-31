//go:build linux

package entratoken

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/google/uuid"
)

// On Linux, the authorize request carries the PRT SSO cookie that Himmelblau issues to the Entra
// user it signed in. The cookie comes from himmelblaud's own socket and not from its
// com.microsoft.identity.broker1 D-Bus service, which is an optional package, needs the graphical
// session and can prompt the user. The socket is Himmelblau's internal protocol, so a Himmelblau
// update can break it.

// himmelblauBrokerSocket is a variable for tests.
var himmelblauBrokerSocket = "/run/himmelblaud/broker_sock"

const (
	himmelblauProtocolVersion = "0.0"
	himmelblauMaxReplySize    = 1 << 20
	himmelblauPRTCookieName   = "x-ms-RefreshTokenCredential"
)

// brokerCall sends one request to himmelblaud and returns its reply. The daemon resolves the Entra
// account from the UID of the calling process, so it refuses root and local users. Errors never
// include the request or the reply, which carry the host's nonce and credentials.
func brokerCall(ctx context.Context, method string, req any) (json.RawMessage, error) {
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode Himmelblau %s request: %w", method, err)
	}
	msg, err := json.Marshal(map[string][]string{method: {himmelblauProtocolVersion, uuid.NewString(), string(reqJSON)}})
	if err != nil {
		return nil, fmt.Errorf("encode Himmelblau %s request: %w", method, err)
	}

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", himmelblauBrokerSocket)
	if err != nil {
		return nil, fmt.Errorf("connect to Himmelblau: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if _, err := conn.Write(msg); err != nil {
		return nil, fmt.Errorf("send Himmelblau %s request: %w", method, err)
	}
	// The daemon keeps the connection open after its reply, which has no length prefix or
	// delimiter, so the reply ends where the bytes read so far parse.
	var reply []byte
	buf := make([]byte, 64<<10)
	for !json.Valid(reply) {
		if len(reply) > himmelblauMaxReplySize {
			return nil, fmt.Errorf("Himmelblau %s reply is too large", method)
		}
		n, err := conn.Read(buf)
		reply = append(reply, buf[:n]...)
		if err != nil && !json.Valid(reply) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				err = ctxErr
			}
			return nil, fmt.Errorf("read Himmelblau %s reply: %w", method, err)
		}
	}

	var failure struct {
		Error *struct {
			Context string `json:"context"`
		} `json:"error"`
	}
	if err := json.Unmarshal(reply, &failure); err == nil && failure.Error != nil {
		return nil, fmt.Errorf("Himmelblau %s: %s", method, failure.Error.Context)
	}
	return bytes.TrimSpace(reply), nil
}

// himmelblauUsername returns the Entra user Himmelblau signed in for the user running this process.
func himmelblauUsername(ctx context.Context) (string, error) {
	reply, err := brokerCall(ctx, "getAccounts", struct{}{})
	if err != nil {
		return "", err
	}
	var accounts struct {
		Accounts []struct {
			Username string `json:"username"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(reply, &accounts); err != nil {
		return "", errors.New("Himmelblau getAccounts: unexpected reply")
	}
	if len(accounts.Accounts) == 0 || accounts.Accounts[0].Username == "" {
		return "", errors.New("Himmelblau getAccounts: no Entra account for this user")
	}
	return accounts.Accounts[0].Username, nil
}

// himmelblauPRTCookie returns the Cookie header with this process's user's PRT SSO cookie for uri.
// Himmelblau copies the sso_nonce of uri into the cookie.
func himmelblauPRTCookie(ctx context.Context, uri string) (string, error) {
	username, err := himmelblauUsername(ctx)
	if err != nil {
		return "", err
	}
	type account struct {
		Username string `json:"username"`
	}
	reply, err := brokerCall(ctx, "acquirePrtSsoCookie", struct {
		SSOURL  string  `json:"ssoUrl"`
		Account account `json:"account"`
	}{SSOURL: uri, Account: account{Username: username}})
	if err != nil {
		return "", err
	}
	var cookie struct {
		Content string `json:"cookieContent"`
	}
	if err := json.Unmarshal(reply, &cookie); err != nil || cookie.Content == "" {
		return "", errors.New("Himmelblau acquirePrtSsoCookie: reply without a cookie")
	}
	return himmelblauPRTCookieName + "=" + cookie.Content, nil
}

// authorize sends the authorize request with the PRT SSO cookie of the user running this process.
// It runs in the entra-device-token command, as the logged-in user.
func authorize(ctx context.Context, authorizeURL string) (*authorizeResponse, error) {
	u, err := url.Parse(authorizeURL)
	if err != nil {
		return nil, errors.New("invalid authorize URL")
	}
	return authorizeWithCookies(ctx, fleethttp.NewTransport(), authorizeURL, u.Query().Get("redirect_uri"), himmelblauPRTCookie)
}
