package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/fleet"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"
	"github.com/fleetdm/fleet/v4/server/platform/jsondecode"
)

// maxEnrollSecretLength matches the VARCHAR(255) secret columns of
// enroll_secrets and host_one_time_enroll_secrets.
const maxEnrollSecretLength = 255

// maxEnrollPreAuthPrefixSize bounds how much of the enroll body is decoded
// before the secret is verified. osquery and fleetd-chrome write compact JSON
// with non-ASCII as raw UTF-8 (at most 4 bytes a character) but escape control
// characters as \u00XX, so a maximal secret fits in `{"enroll_secret":"` + 255
// 6-byte characters + `"`.
const maxEnrollPreAuthPrefixSize = len(`{"enroll_secret":"`) + maxEnrollSecretLength*len(`\u0000`) + len(`"`)

// resolvedEnrollSecret is an enroll secret resolved to either a host's one-time
// secret or a shared (global or fleet) secret.
type resolvedEnrollSecret struct {
	secret  string
	oneTime *fleet.HostOneTimeEnrollSecret
	shared  *fleet.EnrollSecret
}

type enrollSecretCtxKey struct{}

// lookupEnrollSecret resolves enrollSecret, reusing the result PreAuthOsqueryEnroll
// or PreAuthOrbitEnroll stored in ctx for the same secret.
func (svc *Service) lookupEnrollSecret(ctx context.Context, enrollSecret string) (*resolvedEnrollSecret, error) {
	if s, ok := ctx.Value(enrollSecretCtxKey{}).(*resolvedEnrollSecret); ok && s.secret == enrollSecret {
		return s, nil
	}

	res := &resolvedEnrollSecret{secret: enrollSecret}
	if svc.config.MDM.OneTimeEnrollSecretsEnabled() {
		oneTime, err := svc.lookupOneTimeEnrollSecret(ctx, enrollSecret)
		if err != nil {
			return nil, err
		}
		res.oneTime = oneTime
	}
	if res.oneTime == nil {
		shared, err := svc.ds.VerifyEnrollSecret(ctx, enrollSecret)
		if err != nil {
			return nil, err
		}
		res.shared = shared
	}
	return res, nil
}

func (svc *Service) PreAuthOsqueryEnroll(ctx context.Context, enrollSecret string) (context.Context, error) {
	// skipauth: Authorization is currently for user endpoints only.
	svc.authz.SkipAuthorization(ctx)

	if utf8.RuneCountInString(enrollSecret) > maxEnrollSecretLength {
		return ctx, enrollRejected(ctx, errors.New("enroll secret too long"))
	}
	s, err := svc.lookupEnrollSecret(ctx, enrollSecret)
	if err != nil {
		return ctx, enrollRejected(ctx, err)
	}
	return context.WithValue(ctx, enrollSecretCtxKey{}, s), nil
}

// enrollRejected logs a rejected enroll the way EnrollOsquery does: at info
// level, with the cause only in the internal detail.
func enrollRejected(ctx context.Context, cause error) error {
	logging.WithLevel(ctx, slog.LevelInfo)
	recordErrorDetail(ctx, cause)
	return newOsqueryErrorWithInvalidNode("enroll failed")
}

var errEnrollSecretNotFirst = errors.New("enroll_secret is not the first member of the request body")

// readLeadingEnrollSecret reads the enroll secret from the start of body,
// which osquery and fleetd always write as the first member of the enroll request. It
// returns the secret and every byte it consumed, so the caller can replay them
// in front of the rest of the body.
func readLeadingEnrollSecret(body io.Reader) (string, []byte, error) {
	var consumed bytes.Buffer
	dec := json.NewDecoder(io.TeeReader(io.LimitReader(body, int64(maxEnrollPreAuthPrefixSize)), &consumed))

	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", nil, errEnrollSecretNotFirst
	}
	if tok, err := dec.Token(); err != nil || tok != "enroll_secret" {
		return "", nil, errEnrollSecretNotFirst
	}
	tok, err := dec.Token()
	if err != nil {
		return "", nil, errEnrollSecretNotFirst
	}
	secret, ok := tok.(string)
	if !ok {
		return "", nil, errEnrollSecretNotFirst
	}
	return secret, consumed.Bytes(), nil
}

// DecodeRequest reads only the leading enroll secret, so an unauthenticated
// caller can't make the server decode host_details: enrollAgentEndpoint
// verifies the secret before calling decodeHostDetails.
func (enrollOsqueryAgentRequest) DecodeRequest(ctx context.Context, r *http.Request) (any, error) {
	secret, consumed, err := readLeadingEnrollSecret(r.Body)
	if err != nil {
		return nil, enrollRejected(ctx, err)
	}
	return &enrollOsqueryAgentRequest{
		EnrollSecret: secret,
		rest:         io.MultiReader(bytes.NewReader(consumed), r.Body),
	}, nil
}

func (req *enrollOsqueryAgentRequest) decodeHostDetails() error {
	return decodeEnrollRest(req.rest, req)
}

// decodeEnrollRest decodes a whole enroll body once its secret is verified.
func decodeEnrollRest(rest io.Reader, v any) error {
	if err := jsondecode.NewDecoder(rest).Decode(v); err != nil {
		if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return platform_http.PayloadTooLargeError{MaxRequestSize: mbe.Limit}
		}
		return &fleet.BadRequestError{Message: "json decoder error", InternalErr: err}
	}
	return nil
}
