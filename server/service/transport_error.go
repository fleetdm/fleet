package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"
)

// FleetErrorEncoder handles fleet-specific error encoding for DeviceSSORequiredError, OrbitError,
// SSOSignInStartError, AutofillConfigProfileError, MailError and OsqueryError.
func FleetErrorEncoder(ctx context.Context, err error, w http.ResponseWriter, enc *json.Encoder, jsonErr *endpointer.JsonError) bool {
	switch e := err.(type) {
	case *fleet.DeviceSSORequiredError:
		// Used to distinguish a "you need to sign in with your IdP" scenario
		// apart from a stale device token, which are both 401.
		w.WriteHeader(http.StatusUnauthorized)
		jsonErr.Message = e.Error()
		jsonErr.Errors = []map[string]string{
			{
				"name":   "base",
				"reason": e.Error(),
			},
		}
		enc.Encode(deviceSSORequiredJSONError{ //nolint:errcheck
			JsonError:   *jsonErr,
			SSORequired: true,
		})
		return true

	case *fleet.OrbitError:
		if e.EntraTokenRequest == nil {
			return false
		}
		w.WriteHeader(e.StatusCode())
		jsonErr.Message = e.Error()
		jsonErr.Errors = []map[string]string{
			{
				"name":   "base",
				"reason": e.Error(),
			},
		}
		enc.Encode(orbitEntraTokenRequestJSONError{ //nolint:errcheck
			JsonError:         *jsonErr,
			EntraTokenRequest: e.EntraTokenRequest,
		})
		return true

	case *fleet.SSOSignInStartError:
		w.WriteHeader(e.StatusCode())
		jsonErr.Message = e.Error()
		jsonErr.Errors = []map[string]string{
			{
				"name":   "base",
				"reason": e.Error(),
			},
		}
		enc.Encode(ssoSignInStartJSONError{ //nolint:errcheck
			JsonError:   *jsonErr,
			SignInError: e.Reason,
		})
		return true

	case *fleet.AutofillConfigProfileError:
		// Set here because this case returns before EncodeError's generic Retry-After handling.
		if e.RetryAfterSeconds > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfterSeconds))
		}
		w.WriteHeader(e.StatusCode())
		jsonErr.Message = e.Message
		jsonErr.Errors = []map[string]string{
			{
				"name":   e.Field,
				"reason": e.Reason,
			},
		}
		for _, reason := range e.MoreReasons {
			jsonErr.Errors = append(jsonErr.Errors, map[string]string{"name": e.Field, "reason": reason})
		}
		if e.Limit > 0 {
			enc.Encode(autofillLimitJSONError{JsonError: *jsonErr, Limit: e.Limit}) //nolint:errcheck
			return true
		}
		enc.Encode(jsonErr) //nolint:errcheck
		return true

	case MailError:
		jsonErr.Message = "Mail Error"
		jsonErr.Errors = []map[string]string{
			{
				"name":   "base",
				"reason": e.Message,
			},
		}
		w.WriteHeader(http.StatusInternalServerError)
		enc.Encode(jsonErr) //nolint:errcheck
		return true

	case *OsqueryError:
		// osquery expects to receive the node_invalid key when a TLS
		// request provides an invalid node_key for authentication. It
		// doesn't use the error message provided, but we provide this
		// for debugging purposes (and perhaps osquery will use this
		// error message in the future).

		errMap := map[string]any{
			"error": e.Error(),
			"uuid":  jsonErr.UUID,
		}
		if e.NodeInvalid() { //nolint:gocritic // ignore ifElseChain
			w.WriteHeader(http.StatusUnauthorized)
			errMap["node_invalid"] = true
		} else if e.Status() != 0 {
			w.WriteHeader(e.Status())
		} else {
			// TODO: osqueryError is not always the result of an internal error on
			// our side, it is also used to represent a client error (invalid data,
			// e.g. malformed json, carve too large, etc., so 4xx), are we returning
			// a 500 because of some osquery-specific requirement?
			w.WriteHeader(http.StatusInternalServerError)
		}
		enc.Encode(errMap) //nolint:errcheck
		return true
	}

	return false
}

// deviceSSORequiredJSONError is the standard error envelope plus the marker the
// "My device" page keys off of to start the Fleet Desktop SSO flow.
type deviceSSORequiredJSONError struct {
	endpointer.JsonError
	SSORequired bool `json:"sso_required"`
}

// orbitEntraTokenRequestJSONError is the standard error envelope plus the Entra token request
// fleetd uses to authenticate the end user without the browser.
type orbitEntraTokenRequestJSONError struct {
	endpointer.JsonError
	EntraTokenRequest *fleet.OrbitEntraDeviceTokenRequest `json:"entra_token_request"`
}

// ssoSignInStartJSONError is the standard error envelope plus the reason the end
// user authentication page shows its own text for.
type ssoSignInStartJSONError struct {
	endpointer.JsonError
	SignInError fleet.WindowsZeroTouchSignInError `json:"sign_in_error"`
}

// autofillLimitJSONError is the standard error envelope plus the monthly limit
// fleetdm.com reported, which the limit banner shows.
type autofillLimitJSONError struct {
	endpointer.JsonError
	Limit int `json:"limit"`
}

// MailError is set when an error performing mail operations
type MailError struct {
	Message string
}

func (e MailError) Error() string {
	return fmt.Sprintf("a mail error occurred: %s", e.Message)
}

// OsqueryError is the error returned to osquery agents.
type OsqueryError struct {
	message     string
	internal    string
	nodeInvalid bool
	StatusCode  int
	platform_http.ErrorWithUUID
}

var (
	_ platform_http.ErrorUUIDer      = (*OsqueryError)(nil)
	_ platform_http.ErrWithLogFields = (*OsqueryError)(nil)
)

// Error implements the error interface.
func (e *OsqueryError) Error() string {
	return e.message
}

// Not ErrWithInternal: LoggingContext.Log would then log Internal() in place of Error() for
// every OsqueryError, and most have no internal detail.
func (e *OsqueryError) LogFields() []any {
	if e.internal == "" {
		return nil
	}
	return []any{"internal", e.internal}
}

// NodeInvalid returns whether the error returned to osquery
// should contain the node_invalid property.
func (e *OsqueryError) NodeInvalid() bool {
	return e.nodeInvalid
}

func (e *OsqueryError) Status() int {
	return e.StatusCode
}

// IsClientError implements ErrWithIsClientError.
// OsqueryError is a client error when the node is invalid (auth failure)
// or when the status code is in the 4xx range.
func (e *OsqueryError) IsClientError() bool {
	if e.nodeInvalid {
		return true
	}
	if e.StatusCode >= 400 && e.StatusCode < 500 {
		return true
	}
	return false
}

func NewOsqueryError(message string, nodeInvalid bool) *OsqueryError {
	return &OsqueryError{
		message:     message,
		nodeInvalid: nodeInvalid,
	}
}

// encodeError is a convenience function that calls endpointer.EncodeError
// with the FleetErrorEncoder. Use this for direct error encoding in handlers.
func encodeError(ctx context.Context, err error, w http.ResponseWriter) {
	endpointer.EncodeError(ctx, err, w, FleetErrorEncoder)
}

// fleetErrorEncoder is an adapter that wraps endpointer.EncodeError with
// FleetErrorEncoder for use as a kithttp.ErrorEncoder.
func fleetErrorEncoder(ctx context.Context, err error, w http.ResponseWriter) {
	endpointer.EncodeError(ctx, err, w, FleetErrorEncoder)
}
