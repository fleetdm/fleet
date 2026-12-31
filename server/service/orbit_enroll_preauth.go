package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

// enrollOrbitRequest holds the leading enroll secret until enrollOrbitEndpoint
// has verified it and decodes the rest of the body.
type enrollOrbitRequest struct {
	fleet.EnrollOrbitRequest

	// rest is the whole body, decoded only after the secret is verified.
	rest io.Reader
}

// DecodeRequest reads only the leading enroll secret, so an unauthenticated
// caller can't make the server decode the rest of the body.
func (enrollOrbitRequest) DecodeRequest(ctx context.Context, r *http.Request) (any, error) {
	secret, consumed, err := readLeadingEnrollSecret(r.Body)
	if err != nil {
		return nil, orbitEnrollRejected(ctx, err)
	}
	return &enrollOrbitRequest{
		EnrollSecret: secret,
		rest:         io.MultiReader(bytes.NewReader(consumed), r.Body),
	}, nil
}

func (svc *Service) PreAuthOrbitEnroll(ctx context.Context, enrollSecret string) (context.Context, error) {
	// skipauth: Authorization is currently for user endpoints only.
	svc.authz.SkipAuthorization(ctx)

	if utf8.RuneCountInString(enrollSecret) > maxEnrollSecretLength {
		return ctx, orbitEnrollRejected(ctx, errors.New("enroll secret too long"))
	}
	s, err := svc.lookupEnrollSecret(ctx, enrollSecret)
	if err != nil {
		logging.WithLevel(ctx, slog.LevelInfo)
		return ctx, orbitEnrollSecretError(ctx, err)
	}
	return context.WithValue(ctx, enrollSecretCtxKey{}, s), nil
}

// orbitEnrollRejected rejects a request with the response EnrollOrbit gives an
// unknown secret.
func orbitEnrollRejected(ctx context.Context, cause error) error {
	logging.WithLevel(ctx, slog.LevelInfo)
	recordErrorDetail(ctx, cause)
	return fleet.NewAuthFailedError("invalid secret")
}

// orbitEnrollSecretError maps a lookupEnrollSecret error to the response
// EnrollOrbit has always given: 401 for an unknown secret, 500 otherwise.
func orbitEnrollSecretError(ctx context.Context, err error) error {
	if fleet.IsNotFound(err) {
		// Expected when a deleted host re-enrolls with a deleted secret.
		return fleet.NewAuthFailedError("invalid secret")
	}
	recordErrorDetail(ctx, err)
	return fleet.OrbitError{Message: "enroll failed"}
}
