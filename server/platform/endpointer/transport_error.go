package endpointer

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/redact"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"
	kithttp "github.com/go-kit/kit/transport/http"
	"github.com/go-sql-driver/mysql"
)

// ErrBadRoute is used for mux errors
var ErrBadRoute = errors.New("bad route")

const requestTimeoutReason = "The request timed out."

// DomainErrorEncoder handles domain-specific error encoding.
// It returns true if it handled the error, false if default handling should be used.
// The encoder should write the appropriate status code and response body.
type DomainErrorEncoder func(ctx context.Context, err error, w http.ResponseWriter, enc *json.Encoder, jsonErr *JsonError) (handled bool)

type JsonError struct {
	Message string              `json:"message"`
	Code    int                 `json:"code,omitempty"`
	Errors  []map[string]string `json:"errors,omitempty"`
	UUID    string              `json:"uuid,omitempty"`
}

// use baseError to encode an JsonError.Errors field with an error that has
// a generic "name" field. The frontend client always expects errors in a
// []map[string]string format.
func baseError(err string) []map[string]string {
	return []map[string]string{
		{
			"name":   "base",
			"reason": err,
		},
	}
}

type validationErrorInterface interface {
	error
	Invalid() []map[string]string
}

type permissionErrorInterface interface {
	error
	PermissionError() []map[string]string
}

type badRequestErrorInterface interface {
	error
	BadRequestError() []map[string]string
}

type NotFoundErrorInterface interface {
	error
	IsNotFound() bool
}

type ExistsErrorInterface interface {
	error
	IsExists() bool
}

type conflictErrorInterface interface {
	error
	IsConflict() bool
}

// safeReason returns the text that may be sent to the client for err, replacing
// infrastructure detail that describes Fleet rather than the caller's request.
func safeReason(err error, reason string) string {
	// An ErrWithInternal has already separated its safe message from its detail.
	if _, ok := errors.AsType[platform_http.ErrWithInternal](err); ok {
		return reason
	}
	if me, ok := errors.AsType[*mysql.MySQLError](err); ok {
		if me.Number == 1062 {
			return "Duplicate entry"
		}
		return platform_http.GenericErrorMessage
	}
	// database/sql builds these with fmt.Errorf, so there is no type to match on.
	if strings.HasPrefix(reason, "sql: ") {
		return platform_http.GenericErrorMessage
	}
	return reason
}

// EncodeError encodes error and status header to the client.
// The domainEncoder parameter allows services to inject domain-specific error
// handling. If nil, only generic error handling is performed.
func EncodeError(ctx context.Context, err error, w http.ResponseWriter, domainEncoder DomainErrorEncoder) {
	ctxerr.Handle(ctx, err)
	origErr := err

	// The body is always JSON; without this Go sniffs it as text/plain.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// Every encode below, including the domain encoder's, goes through enc.
	enc := json.NewEncoder(redact.JSONWriter(ctx, w))
	enc.SetIndent("", "  ")

	err = ctxerr.Cause(err)

	// Matched on the original error, not the cause: a wrapper can carry the uuid
	// and be unwrapped away, and the log lines match on the full chain.
	var uuid string
	var uuidErr platform_http.ErrorUUIDer
	if errors.As(origErr, &uuidErr) {
		uuid = uuidErr.UUID()
	}
	// Fall back to the request id so a response with replaced detail stays traceable.
	if uuid == "" {
		if logCtx, ok := logging.FromContext(ctx); ok {
			uuid = logCtx.RequestID
		}
	}

	jsonErr := JsonError{
		UUID: uuid,
	}

	// Try domain-specific error encoder first
	if domainEncoder != nil {
		if handled := domainEncoder(ctx, err, w, enc, &jsonErr); handled {
			return
		}
	}

	// NOTE: this matches on the concrete type of the root cause resolved above, so an error
	// type only maps to its status while it is what ctxerr.Cause returns. An error that
	// implements the single-error Unwrap is replaced here by whatever it wraps and silently
	// falls through to 500, however faithfully it implements the interfaces below. Status
	// carrying types therefore expose their cause through Internal() and, if they need to stay
	// traversable by errors.Is/As, the Unwrap() []error form, which errors.Unwrap ignores.
	// See BadRequestError and fleetdm/fleet#52547.
	switch e := err.(type) {
	case validationErrorInterface:
		if statusErr, ok := e.(interface{ Status() int }); ok {
			w.WriteHeader(statusErr.Status())
		} else {
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		jsonErr.Message = "Validation Failed"
		jsonErr.Errors = e.Invalid()
	case permissionErrorInterface:
		jsonErr.Message = "Permission Denied"
		jsonErr.Errors = e.PermissionError()
		w.WriteHeader(http.StatusForbidden)
	case NotFoundErrorInterface:
		jsonErr.Message = "Resource Not Found"
		jsonErr.Errors = baseError(safeReason(e, e.Error()))
		w.WriteHeader(http.StatusNotFound)
	case ExistsErrorInterface:
		jsonErr.Message = "Resource Already Exists"
		jsonErr.Errors = baseError(safeReason(e, e.Error()))
		w.WriteHeader(http.StatusConflict)
	case conflictErrorInterface:
		jsonErr.Message = "Conflict"
		jsonErr.Errors = baseError(safeReason(e, e.Error()))
		w.WriteHeader(http.StatusConflict)
	case badRequestErrorInterface:
		jsonErr.Message = "Bad request"
		jsonErr.Errors = baseError(safeReason(e, e.Error()))
		w.WriteHeader(http.StatusBadRequest)
	case *mysql.MySQLError:
		jsonErr.Message = "Validation Failed"
		jsonErr.Errors = baseError(safeReason(e, e.Error()))
		statusCode := http.StatusUnprocessableEntity
		if e.Number == 1062 {
			statusCode = http.StatusConflict
		}
		w.WriteHeader(statusCode)
	case *platform_http.Error:
		jsonErr.Message = e.Error()
		jsonErr.Code = e.Code
		w.WriteHeader(http.StatusUnprocessableEntity)
	default:
		// when there's a tcp read timeout, the error is *net.OpError but the cause is an internal
		// poll.DeadlineExceeded which we cannot match against, so we match against the original error
		// The OpError text names the server's own bound address, so it stays in the logs only.
		var opErr *net.OpError
		if errors.As(origErr, &opErr) {
			jsonErr.Message = http.StatusText(http.StatusRequestTimeout)
			jsonErr.Errors = baseError(requestTimeoutReason)
			w.WriteHeader(http.StatusRequestTimeout)
			enc.Encode(jsonErr) //nolint:errcheck
			return
		}
		if platform_http.IsForeignKey(err) {
			jsonErr.Message = "Validation Failed"
			jsonErr.Errors = baseError(safeReason(err, err.Error()))
			w.WriteHeader(http.StatusUnprocessableEntity)
			enc.Encode(jsonErr) //nolint:errcheck
			return
		}

		// context.Canceled typically means the client disconnected before the server finished
		// processing. Return 499 (Client Closed Request, nginx convention) so observability tools
		// correctly classify it as a client error rather than a server error.
		if errors.Is(origErr, context.Canceled) {
			jsonErr.Message = "Client Closed Request"
			jsonErr.Errors = baseError(safeReason(origErr, origErr.Error()))
			w.WriteHeader(499)
			enc.Encode(jsonErr) //nolint:errcheck
			return
		}

		// Get specific status code if it is available from this error type,
		// defaulting to HTTP 500
		status := http.StatusInternalServerError
		var sce kithttp.StatusCoder
		if errors.As(err, &sce) {
			status = sce.StatusCode()
		}

		// See header documentation
		// https://developer.mozilla.org/en-US/docs/Web/HTTP/Headers/Retry-After)
		var ewra platform_http.ErrWithRetryAfter
		if errors.As(err, &ewra) {
			w.Header().Add("Retry-After", strconv.Itoa(ewra.RetryAfter()))
		}

		msg := err.Error()
		reason := err.Error()
		var ume *platform_http.UserMessageError
		if errors.As(err, &ume) {
			if text := http.StatusText(status); text != "" {
				msg = text
			}
			reason = ume.UserMessage()
		}

		w.WriteHeader(status)
		jsonErr.Message = safeReason(err, msg)
		jsonErr.Errors = baseError(safeReason(err, reason))
	}

	enc.Encode(jsonErr) //nolint:errcheck
}
