package scepserver_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	filedepot "github.com/fleetdm/fleet/v4/server/mdm/scep/depot/file"
	scepserver "github.com/fleetdm/fleet/v4/server/mdm/scep/server"
	"github.com/stretchr/testify/require"
)

type staticAppConfig struct{ mdm fleet.MDM }

func (c staticAppConfig) AppConfig(context.Context) (*fleet.AppConfig, error) {
	return &fleet.AppConfig{MDM: c.mdm}, nil
}

func (c staticAppConfig) AppConfigUrls(context.Context) (*fleet.AppConfigUrls, error) {
	return &fleet.AppConfigUrls{}, nil
}

func TestACMEOnlyEnrollmentMiddleware(t *testing.T) {
	depot, err := filedepot.NewFileDepot("../testdata/testca")
	require.NoError(t, err)
	crt, key, err := depot.CA([]byte{})
	require.NoError(t, err)
	svc, err := scepserver.NewService(crt[0], key, scepserver.NopCSRSigner())
	require.NoError(t, err)
	t.Cleanup(func() {
		os.Remove("../testdata/testca/serial")
		os.Remove("../testdata/testca/index.txt")
	})

	for _, c := range []struct {
		name       string
		mdm        fleet.MDM
		wantStatus int
		wantBody   string
	}{
		{"SCEP allowed", fleet.MDM{AppleRequireHardwareAttestation: true}, http.StatusOK, ""},
		{"Apple Business only and hardware attestation", fleet.MDM{OnlyAllowAppleBusinessEnrollment: true, AppleRequireHardwareAttestation: true}, http.StatusForbidden, (&fleet.ABOnlyEnrollmentForbiddenError{}).Error()},
		{"require ACME, without Apple Business only", fleet.MDM{AppleRequireACME: true, AppleRequireHardwareAttestation: true}, http.StatusForbidden, (&fleet.ACMEOnlyEnrollmentForbiddenError{}).Error()},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := scepserver.MakeServerEndpoints(svc)
			e.GetEndpoint = scepserver.ACMEOnlyEnrollmentMiddleware(staticAppConfig{c.mdm})(e.GetEndpoint)
			e.PostEndpoint = scepserver.ACMEOnlyEnrollmentMiddleware(staticAppConfig{c.mdm})(e.PostEndpoint)
			server := httptest.NewServer(scepserver.MakeHTTPHandler(e, svc, slog.New(slog.DiscardHandler)))
			t.Cleanup(server.Close)

			resp, err := http.Get(server.URL + "/scep?operation=GetCACaps") //nolint:gosec
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, c.wantStatus, resp.StatusCode)
			require.Contains(t, string(body), c.wantBody)

			resp, err = http.Post(server.URL+"/scep?operation=PKIOperation", "application/x-pki-message", nil) //nolint:gosec
			require.NoError(t, err)
			resp.Body.Close()
			if c.wantStatus == http.StatusForbidden {
				require.Equal(t, http.StatusForbidden, resp.StatusCode)
			}
		})
	}
}
