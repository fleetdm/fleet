package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingReadCloser struct {
	r io.Reader
	n int
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func (c *countingReadCloser) Close() error { return nil }

func TestReadLeadingEnrollSecret(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		want    string
		wantErr bool
	}{
		{name: "osquery format", body: `{"enroll_secret":"abc","host_identifier":"h","host_details":{}}`, want: "abc"},
		{name: "whitespace", body: " {\n  \"enroll_secret\" : \"abc\" ,\"host_details\":{}}", want: "abc"},
		{name: "escaped", body: `{"enroll_secret":"a\"bé"}`, want: "a\"bé"},
		{name: "only secret", body: `{"enroll_secret":"abc"}`, want: "abc"},
		{name: "not first", body: `{"host_details":{},"enroll_secret":"abc"}`, wantErr: true},
		{name: "not an object", body: `["enroll_secret","abc"]`, wantErr: true},
		{name: "not a string", body: `{"enroll_secret":{"a":"b"}}`, wantErr: true},
		{name: "empty", body: ``, wantErr: true},
		{name: "secret longer than prefix limit", body: `{"enroll_secret":"` + strings.Repeat("a", maxEnrollPreAuthPrefixSize) + `"}`, wantErr: true},
		{name: "max length 4-byte secret", body: `{"enroll_secret":"` + strings.Repeat("😀", maxEnrollSecretLength) + `"}`, want: strings.Repeat("😀", maxEnrollSecretLength)},
		{name: "max length escaped secret", body: `{"enroll_secret":"` + strings.Repeat(`\u0001`, maxEnrollSecretLength) + `"}`, want: strings.Repeat("\x01", maxEnrollSecretLength)},
		{name: "max length escaped secret with whitespace", body: `{ "enroll_secret":"` + strings.Repeat(`\u0001`, maxEnrollSecretLength) + `"}`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := strings.NewReader(tc.body)
			secret, consumed, err := readLeadingEnrollSecret(r)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, secret)
			rest, err := io.ReadAll(r)
			require.NoError(t, err)
			assert.Equal(t, tc.body, string(consumed)+string(rest))
		})
	}
}

func TestOsqueryEnrollPreAuth(t *testing.T) {
	const goodSecret = "good-secret"
	hostDetails := `"host_identifier":"h","host_details":{` + strings.Repeat(`"t":{"k":"v"},`, 3_000) + `"x":{}}`

	cases := []struct {
		name         string
		body         string
		wantDecodeOK bool
		wantDSLookup bool
	}{
		{name: "invalid secret", body: `{"enroll_secret":"bad",` + hostDetails + `}`, wantDecodeOK: true, wantDSLookup: true},
		{name: "secret not first", body: `{` + hostDetails + `,"enroll_secret":"` + goodSecret + `"}`},
		{name: "secret too long", body: `{"enroll_secret":"` + strings.Repeat("a", maxEnrollSecretLength+1) + `",` + hostDetails + `}`, wantDecodeOK: true},
		{name: "not json", body: `garbage`},
		{name: "empty", body: ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
				if secret == goodSecret {
					return &fleet.EnrollSecret{Secret: goodSecret}, nil
				}
				return nil, newNotFoundError()
			}
			svc, ctx := newTestService(t, ds, nil, nil)

			body := &countingReadCloser{r: strings.NewReader(tc.body)}
			r := httptest.NewRequest(http.MethodPost, "/api/osquery/enroll", nil)
			r.Body = body

			var err error
			decoded, err := enrollOsqueryAgentRequest{}.DecodeRequest(ctx, r)
			if tc.wantDecodeOK {
				require.NoError(t, err)
				var resp fleet.Errorer
				resp, err = enrollAgentEndpoint(ctx, decoded, svc)
				require.NoError(t, err)
				err = resp.Error()
			}
			var osqErr *OsqueryError
			require.ErrorAs(t, err, &osqErr)
			assert.True(t, osqErr.NodeInvalid())
			assert.Equal(t, tc.wantDSLookup, ds.VerifyEnrollSecretFuncInvoked)
			assert.LessOrEqual(t, body.n, maxEnrollPreAuthPrefixSize, "host_details must not be read")
		})
	}
}

func TestEnrollOsqueryReusesPreAuthSecret(t *testing.T) {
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

	ctx, err := svc.PreAuthOsqueryEnroll(ctx, "good")
	require.NoError(t, err)
	require.Equal(t, 1, lookups)

	s, err := svc.(validationMiddleware).Service.(*Service).lookupOsqueryEnrollSecret(ctx, "good")
	require.NoError(t, err)
	assert.Equal(t, "good", s.secret)
	assert.Equal(t, 1, lookups, "same secret reuses the pre-auth result")

	_, err = svc.(validationMiddleware).Service.(*Service).lookupOsqueryEnrollSecret(ctx, "bad")
	require.Error(t, err)
	assert.Equal(t, 2, lookups, "a different secret is looked up again")
}

func TestEnrollOsqueryAgentRequestHostDetails(t *testing.T) {
	body := `{
		"enroll_secret": "s",
		"host_identifier": "h",
		"platform_type": "21",
		"host_details": {
			"os_version": {"name": "macOS", "platform": "darwin", "build": "", "arch": "arm64"},
			"system_info": {"hostname": "mac", "uuid": "U", "hardware_serial": "SN", "board_model": "x"},
			"platform_info": {"vendor": "Apple"},
			"unknown_table": {"a": "b"}
		}
	}`
	var req enrollOsqueryAgentRequest
	require.NoError(t, json.NewDecoder(strings.NewReader(body)).Decode(&req))
	assert.Equal(t, "s", req.EnrollSecret)
	assert.Equal(t, "h", req.HostIdentifier)
	assert.Equal(t, map[string]map[string]string{
		"os_version":  {"name": "macOS", "platform": "darwin", "build": ""},
		"system_info": {"hostname": "mac", "uuid": "U", "hardware_serial": "SN"},
	}, req.hostDetails())

	var empty enrollOsqueryAgentRequest
	require.NoError(t, json.NewDecoder(strings.NewReader(`{"enroll_secret":"s"}`)).Decode(&empty))
	assert.Empty(t, empty.hostDetails())
}
