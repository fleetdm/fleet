package scepserver_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	filedepot "github.com/fleetdm/fleet/v4/server/mdm/scep/depot/file"
	scepserver "github.com/fleetdm/fleet/v4/server/mdm/scep/server"
	"github.com/stretchr/testify/require"
)

type forbiddenError struct{}

func (forbiddenError) Error() string   { return "SCEP is not available with this CA" }
func (forbiddenError) StatusCode() int { return http.StatusForbidden }

func TestRefuseEnrollmentMiddleware(t *testing.T) {
	depot, err := filedepot.NewFileDepot("../testdata/testca")
	require.NoError(t, err)
	crt, key, err := depot.CA([]byte{})
	require.NoError(t, err)
	svc, err := scepserver.NewService(crt[0], key, scepserver.NopCSRSigner())
	require.NoError(t, err)

	e := scepserver.MakeServerEndpoints(svc)
	e.GetEndpoint = scepserver.RefuseEnrollmentMiddleware(forbiddenError{})(e.GetEndpoint)
	e.PostEndpoint = scepserver.RefuseEnrollmentMiddleware(forbiddenError{})(e.PostEndpoint)
	server := httptest.NewServer(scepserver.MakeHTTPHandler(e, svc, slog.New(slog.DiscardHandler)))
	t.Cleanup(func() {
		server.Close()
		os.Remove("../testdata/testca/serial")
		os.Remove("../testdata/testca/index.txt")
	})

	for _, op := range []string{"GetCACaps", "GetCACert"} {
		resp, err := http.Get(server.URL + "/scep?operation=" + op) //nolint:gosec
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusForbidden, resp.StatusCode, op)
		require.Contains(t, string(body), "SCEP is not available with this CA", op)
	}

	resp, err := http.Post(server.URL+"/scep?operation=PKIOperation", "application/x-pki-message", nil) //nolint:gosec
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}
