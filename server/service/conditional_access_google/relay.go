package conditional_access_google

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/str"
)

const (
	registrationPath  = "/api/v1/google-conditional-access"
	connectPath       = registrationPath + "/connect"
	connectFinishPath = connectPath + "/finish"
	connectStatusPath = connectPath + "/status"
	signInPath        = registrationPath + "/sign-in"
)

const maxRelayResponseBytes = 1 << 20

type RelayOption func(*relayOptions)

type relayOptions struct {
	allowHTTP bool
}

// AllowHTTP accepts a plain HTTP relay URI for a dev or test mock. Otherwise HTTPS is
// required, since the relay exchanges the server secret.
func AllowHTTP() RelayOption {
	return func(o *relayOptions) { o.allowHTTP = true }
}

// relay sends this server's URL as the Origin, which fleetdm.com calls back.
type relay struct {
	uri    string
	uriErr error
	c      *http.Client
}

// NewRelay never fails: an unusable or unparsable uri fails each request instead, so an
// unused integration doesn't stop the server from starting.
func NewRelay(uri string, opts ...RelayOption) Relay {
	var o relayOptions
	for _, opt := range opts {
		opt(&o)
	}
	// A followed 307 or 308 would resend the server secret to another host.
	return &relay{
		uri:    strings.TrimRight(uri, "/"),
		uriErr: validateRelayURI(uri, o.allowHTTP),
		c:      fleethttp.NewClient(fleethttp.WithFollowRedir(false)),
	}
}

func validateRelayURI(uri string, allowHTTP bool) error {
	u, err := url.Parse(uri)
	if err != nil {
		return fmt.Errorf("invalid relay uri: %w", err)
	}
	switch {
	case u.Scheme == "" || u.Host == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return fmt.Errorf("invalid relay uri %q: a scheme and host are required, with no query or fragment", uri)
	case u.Scheme != "https" && (u.Scheme != "http" || !allowHTTP):
		return fmt.Errorf("invalid relay uri %q: must use https", uri)
	}
	return nil
}

// Connection is a pending connection on fleetdm.com.
type Connection struct {
	FleetServerSecret string `json:"fleetServerSecret"`
	Nonce             string `json:"nonce"`
}

// ConnectionState is what fleetdm.com has for a secret.
type ConnectionState string

const (
	ConnectionPending   ConnectionState = "pending"
	ConnectionConnected ConnectionState = "connected"
)

// The error codes fleetdm.com answers the connection routes with.
const (
	RelayErrorInvalidRequest    = "invalid_request"
	RelayErrorInvalidOrigin     = "invalid_origin"
	RelayErrorUnknownConnection = "unknown_connection"
	RelayErrorAlreadyConnected  = "already_connected"
	RelayErrorProofInvalid      = "proof_invalid"
	RelayErrorProofRefused      = "proof_refused"
	RelayErrorGoogleUnavailable = "google_unavailable"
)

type registerRequest struct {
	CustomerID string `json:"googleCustomerId"`
}

// Registration holds the per-server secret.
type Registration struct {
	FleetServerSecret string `json:"fleetServerSecret"`
}

func (r *relay) Register(ctx context.Context, serverURL, customerID string) (*Registration, error) {
	var resp Registration
	// Errors carry only fleetdm.com's answer: the caller names the operation.
	if err := r.send(ctx, relayCall{
		method: http.MethodPost, path: registrationPath, serverURL: serverURL,
		body: registerRequest{CustomerID: customerID},
	}, &resp); err != nil {
		return nil, err
	}
	if resp.FleetServerSecret == "" {
		return nil, errors.New("empty fleetServerSecret in response")
	}
	return &resp, nil
}

type startConnectionRequest struct {
	CustomerID string `json:"googleCustomerId"`
}

func (r *relay) StartConnection(ctx context.Context, serverURL, customerID string) (*Connection, error) {
	var resp Connection
	// Errors carry only fleetdm.com's answer: the caller names the operation.
	if err := r.send(ctx, relayCall{
		method: http.MethodPost, path: connectPath, serverURL: serverURL,
		body: startConnectionRequest{CustomerID: customerID},
	}, &resp); err != nil {
		return nil, err
	}
	if resp.FleetServerSecret == "" || resp.Nonce == "" {
		return nil, errors.New("missing fleetServerSecret or nonce in response")
	}
	return &resp, nil
}

type finishConnectionRequest struct {
	CustomerID string `json:"googleCustomerId"`
	Assertion  string `json:"assertion"`
}

// errMissingSecret keeps a call that names a connection from going out without its
// secret: fleetdm.com would answer it like a connection it doesn't know.
var errMissingSecret = errors.New("missing connection secret")

func (r *relay) FinishConnection(ctx context.Context, serverURL, customerID, secret, assertion string) error {
	if secret == "" {
		return errMissingSecret
	}
	var resp struct {
		Result ConnectionState `json:"result"`
	}
	if err := r.send(ctx, relayCall{
		method: http.MethodPost, path: connectFinishPath, serverURL: serverURL, secret: secret,
		body: finishConnectionRequest{CustomerID: customerID, Assertion: assertion},
	}, &resp); err != nil {
		return err
	}
	if resp.Result != ConnectionConnected {
		return fmt.Errorf("unexpected result %q in response", resp.Result)
	}
	return nil
}

func (r *relay) ConnectionStatus(ctx context.Context, serverURL, secret string) (ConnectionState, error) {
	if secret == "" {
		return "", errMissingSecret
	}
	var resp struct {
		Status ConnectionState `json:"status"`
	}
	call := relayCall{method: http.MethodPost, path: connectStatusPath, serverURL: serverURL, secret: secret}
	if err := r.send(ctx, call, &resp); err != nil {
		// The code is required: a 404 from a proxy or a missing route says nothing about
		// the connection.
		if se, ok := errors.AsType[*RelayStatusError](err); ok && se.Code == http.StatusNotFound &&
			se.ErrorCode == RelayErrorUnknownConnection {
			err = &relayNotFoundError{RelayStatusError: se}
		}
		return "", err
	}
	switch resp.Status {
	case ConnectionPending, ConnectionConnected:
		return resp.Status, nil
	}
	return "", fmt.Errorf("unexpected status %q in response", resp.Status)
}

// RelayErrorCode returns fleetdm.com's error code, or "" when err isn't an answer that
// carries one.
func RelayErrorCode(err error) string {
	if se, ok := errors.AsType[*RelayStatusError](err); ok {
		return se.ErrorCode
	}
	return ""
}

type deregisterRequest struct {
	CustomerID string `json:"googleCustomerId"`
	Secret     string `json:"fleetServerSecret"`
}

func (r *relay) Deregister(ctx context.Context, serverURL, customerID, secret string) error {
	err := r.send(ctx, relayCall{
		method: http.MethodDelete, path: registrationPath, serverURL: serverURL,
		body: deregisterRequest{CustomerID: customerID, Secret: secret},
	}, nil)
	if se, ok := errors.AsType[*RelayStatusError](err); ok && se.Code == http.StatusNotFound {
		err = &relayNotFoundError{RelayStatusError: se}
	}
	return err
}

func (r *relay) SignInURL(customerID, hostUUID, token string) (string, error) {
	if r.uriErr != nil {
		return "", r.uriErr
	}
	q := url.Values{}
	q.Set("googleCustomerId", customerID)
	q.Set("hostUuid", hostUUID)
	q.Set("token", token)
	return r.uri + signInPath + "?" + q.Encode(), nil
}

// relayCall is one request to fleetdm.com: serverURL goes out as the Origin, secret,
// unless empty, as the bearer token, and body, unless nil, as JSON.
type relayCall struct {
	method, path      string
	serverURL, secret string
	body              any
}

// send decodes a 2xx response into response, which may be nil. Other statuses return a
// *RelayStatusError.
func (r *relay) send(ctx context.Context, call relayCall, response any) error {
	if r.uriErr != nil {
		return r.uriErr
	}
	// The relay appends paths to the origin.
	origin := strings.TrimRight(call.serverURL, "/")
	if origin == "" {
		return errors.New("missing origin: server URL is not set")
	}
	var reqBody io.Reader
	if call.body != nil {
		b, err := json.Marshal(call.body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, call.method, r.uri+call.path, reqBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Origin", origin)
	if call.secret != "" {
		req.Header.Set("Authorization", "Bearer "+call.secret)
	}
	if call.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := r.c.Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, str.MaxErrorResponseBytes+1))
		var answer struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(bodyBytes, &answer)
		return &RelayStatusError{
			Code: resp.StatusCode, ErrorCode: answer.Error,
			RespErr: str.TruncateErrorResponse(strings.TrimSpace(string(bodyBytes))),
		}
	}
	if response == nil {
		// Drain so the connection can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxRelayResponseBytes))
		return nil
	}
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRelayResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if len(respBody) > maxRelayResponseBytes {
		return fmt.Errorf("response body exceeds %d bytes", maxRelayResponseBytes)
	}
	if len(respBody) == 0 {
		return errors.New("decode response: empty response body")
	}
	if err := json.Unmarshal(respBody, response); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// RelayStatusError is a non-2xx relay response with its body.
type RelayStatusError struct {
	Code    int
	RespErr string
	// ErrorCode is the "error" field of a JSON body, one of the RelayError codes.
	ErrorCode string
}

func (e *RelayStatusError) Error() string {
	if detail := cmp.Or(e.ErrorCode, e.RespErr); detail != "" {
		return fmt.Sprintf("%d: %s", e.Code, detail)
	}
	return fmt.Sprintf("%d", e.Code)
}

func (e *RelayStatusError) StatusCode() int { return e.Code }

func (e *RelayStatusError) Body() string { return e.RespErr }

// relayNotFoundError is a 404 on Deregister or ConnectionStatus: no matching registration
// or connection.
type relayNotFoundError struct {
	*RelayStatusError
}

func (e *relayNotFoundError) IsNotFound() bool    { return true }
func (e *relayNotFoundError) IsClientError() bool { return true }
func (e *relayNotFoundError) Unwrap() error       { return e.RelayStatusError }
