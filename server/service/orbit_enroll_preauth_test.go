package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnrollOrbitRequestSecretFirst(t *testing.T) {
	// Every field set, so a field added before EnrollSecret fails this test.
	j, err := json.Marshal(fleet.EnrollOrbitRequest{
		EnrollSecret:      "s",
		HardwareUUID:      "u",
		HardwareSerial:    "sn",
		Hostname:          "h",
		Platform:          "p",
		PlatformLike:      "pl",
		OsqueryIdentifier: "o",
		ComputerName:      "c",
		HardwareModel:     "m",
		EUAToken:          "e",
		AutopilotDeviceID: "a",
	})
	require.NoError(t, err)
	secret, _, err := readLeadingEnrollSecret(strings.NewReader(string(j)))
	require.NoError(t, err)
	assert.Equal(t, "s", secret)
}

func TestOrbitEnrollPreAuth(t *testing.T) {
	const goodSecret = "good-secret"
	rest := `"hardware_uuid":"u","hostname":"` + strings.Repeat("a", 10_000) + `"`

	cases := []struct {
		name         string
		body         string
		verifyErr    error
		wantDecodeOK bool
		wantDSLookup bool
		wantStatus   int
	}{
		{name: "invalid secret", body: `{"enroll_secret":"bad",` + rest + `}`, wantDecodeOK: true, wantDSLookup: true, wantStatus: http.StatusUnauthorized},
		{name: "lookup error", body: `{"enroll_secret":"bad",` + rest + `}`, verifyErr: errors.New("db down"), wantDecodeOK: true, wantDSLookup: true, wantStatus: http.StatusInternalServerError},
		{name: "secret not first", body: `{` + rest + `,"enroll_secret":"` + goodSecret + `"}`, wantStatus: http.StatusUnauthorized},
		{name: "secret too long", body: `{"enroll_secret":"` + strings.Repeat("a", maxEnrollSecretLength+1) + `",` + rest + `}`, wantDecodeOK: true, wantStatus: http.StatusUnauthorized},
		{name: "not json", body: `garbage`, wantStatus: http.StatusUnauthorized},
		{name: "empty", body: ``, wantStatus: http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
				if tc.verifyErr != nil {
					return nil, tc.verifyErr
				}
				if secret == goodSecret {
					return &fleet.EnrollSecret{Secret: goodSecret}, nil
				}
				return nil, newNotFoundError()
			}
			svc, ctx := newTestService(t, ds, nil, nil)

			body := &countingReadCloser{r: strings.NewReader(tc.body)}
			r := httptest.NewRequest(http.MethodPost, "/api/fleet/orbit/enroll", nil)
			r.Body = body

			decoded, err := enrollOrbitRequest{}.DecodeRequest(ctx, r)
			if tc.wantDecodeOK {
				require.NoError(t, err)
				var resp fleet.Errorer
				resp, err = enrollOrbitEndpoint(ctx, decoded, svc)
				require.NoError(t, err)
				err = resp.Error()
			}
			require.Error(t, err)
			var sc interface{ StatusCode() int }
			if errors.As(err, &sc) {
				assert.Equal(t, tc.wantStatus, sc.StatusCode())
			} else {
				assert.Equal(t, http.StatusInternalServerError, tc.wantStatus, "unexpected error %v", err)
			}
			assert.Equal(t, tc.wantDSLookup, ds.VerifyEnrollSecretFuncInvoked)
			assert.LessOrEqual(t, body.n, maxEnrollPreAuthPrefixSize, "the rest of the body must not be read")
		})
	}
}

func TestEnrollOrbitReusesPreAuthSecret(t *testing.T) {
	ds := new(mock.Store)
	lookups := 0
	ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		lookups++
		if secret == "good" {
			return &fleet.EnrollSecret{Secret: "good"}, nil
		}
		return nil, newNotFoundError()
	}
	svc, ctx := newTestService(t, ds, nil, nil)

	ctx, err := svc.PreAuthOrbitEnroll(ctx, "good")
	require.NoError(t, err)
	require.Equal(t, 1, lookups)

	s, err := svc.(validationMiddleware).Service.(*Service).lookupEnrollSecret(ctx, "good")
	require.NoError(t, err)
	assert.Equal(t, "good", s.secret)
	assert.Equal(t, 1, lookups, "same secret reuses the pre-auth result")
}
