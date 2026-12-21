package scepserver_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/ioutil"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
	"github.com/fleetdm/fleet/v4/server/mdm/scep/depot"
	filedepot "github.com/fleetdm/fleet/v4/server/mdm/scep/depot/file"
	scepserver "github.com/fleetdm/fleet/v4/server/mdm/scep/server"
	"github.com/smallstep/scep"
	"github.com/stretchr/testify/require"
)

// TestCACaps also checks that MakeHTTPHandler leaves r.Pattern alone: otelhttp reads it after the handler returns to set
// http.route on metrics.
func TestCACaps(t *testing.T) {
	_, svc, teardown := newServer(t)
	defer teardown()
	handler := scepserver.MakeHTTPHandler(scepserver.MakeServerEndpoints(svc), svc, slog.New(slog.DiscardHandler))

	cases := []struct {
		method     string
		wantStatus int
	}{
		{http.MethodGet, http.StatusOK},
		{http.MethodHead, http.StatusOK},
		{http.MethodPost, http.StatusOK},
		{http.MethodPut, http.StatusMethodNotAllowed},
	}
	for _, c := range cases {
		t.Run(c.method, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), c.method, "/scep?operation=GetCACaps", nil)
			req.Pattern = "/scep"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			require.Equal(t, c.wantStatus, rec.Code)
			require.Equal(t, "/scep", req.Pattern)
		})
	}
}

func TestEncodePKCSReq_Request(t *testing.T) {
	pkcsreq := loadTestFile(t, "../testdata/PKCSReq.der")
	msg := scepserver.SCEPRequest{
		Operation: "PKIOperation",
		Message:   pkcsreq,
	}
	methods := []string{"POST", "GET"}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			r := httptest.NewRequest(method, "http://acme.co/scep", nil)
			rr := *r
			if err := scepserver.EncodeSCEPRequest(context.Background(), &rr, msg); err != nil {
				t.Fatal(err)
			}

			q := r.URL.Query()
			if have, want := q.Get("operation"), msg.Operation; have != want {
				t.Errorf("have %s, want %s", have, want)
			}

			if method == "POST" {
				if have, want := rr.ContentLength, int64(len(msg.Message)); have != want {
					t.Errorf("have %d, want %d", have, want)
				}
			}

			if method == "GET" {
				if q.Get("message") == "" {
					t.Errorf("expected GET PKIOperation to have a non-empty message field")
				}
			}

		})
	}

}

func TestGetCACertMessage(t *testing.T) {
	testMsg := "testMsg"
	sr := scepserver.SCEPRequest{Operation: "GetCACert", Message: []byte(testMsg)}
	req, err := http.NewRequest("GET", "http://127.0.0.1:8080/scep", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = scepserver.EncodeSCEPRequest(context.Background(), req, sr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(req.URL.RawQuery, "message="+testMsg) {
		t.Fatal("RawQuery does not contain message")
	}
}

func TestEncodeSCEPRequest_PKIOperation_UsesStdBase64(t *testing.T) {
	// Data that encodes to "++++////" in standard base64
	testData := []byte{0xfb, 0xef, 0xbe, 0xff, 0xff, 0xff}

	req, _ := http.NewRequest("GET", "http://example.com/scep", nil)
	if err := scepserver.EncodeSCEPRequest(t.Context(), req, scepserver.SCEPRequest{
		Operation: "PKIOperation",
		Message:   testData,
	}); err != nil {
		t.Fatal(err)
	}

	// Verify message decodes correctly with StdEncoding (not URLEncoding)
	msg := req.URL.Query().Get("message")
	if _, err := base64.StdEncoding.DecodeString(msg); err != nil {
		t.Fatalf("message should be valid standard base64: %v", err)
	}
}

func TestPKIOperation(t *testing.T) {
	server, _, teardown := newServer(t)
	defer teardown()
	pkcsreq := loadTestFile(t, "../testdata/PKCSReq.der")
	body := bytes.NewReader(pkcsreq)
	url := server.URL + "/scep?operation=PKIOperation"
	resp, err := http.Post(url, "", body) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Error("expected", http.StatusOK, "got", resp.StatusCode)
	}
}

func TestPKIOperationGET(t *testing.T) {
	server, _, teardown := newServer(t)
	defer teardown()
	pkcsreq := loadTestFile(t, "../testdata/PKCSReq.der")
	message := base64.StdEncoding.EncodeToString(pkcsreq)
	req, err := http.NewRequest("GET", server.URL+"/scep", nil)
	if err != nil {
		t.Fatal(err)
	}
	params := req.URL.Query()
	params.Set("operation", "PKIOperation")
	params.Set("message", message)
	req.URL.RawQuery = params.Encode()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Error("expected", http.StatusOK, "got", resp.StatusCode)
	}
}

func TestPKIOperationUndecryptableEnvelope(t *testing.T) {
	server, svc, teardown := newServer(t)
	defer teardown()

	caRaw, _, err := svc.GetCACert(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caRaw)
	if err != nil {
		t.Fatal(err)
	}
	req, err := mdmtest.NewPKCSReqUndecryptableBy(caCert)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.Post(server.URL+"/scep?operation=PKIOperation", "", bytes.NewReader(req.Raw)) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/x-pki-message" {
		t.Fatalf("expected application/x-pki-message, got %q", got)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	certRep, err := scep.ParsePKIMessage(body)
	if err != nil {
		t.Fatal(err)
	}
	if certRep.PKIStatus != scep.FAILURE {
		t.Errorf("expected pkiStatus %s, got %s", scep.FAILURE, certRep.PKIStatus)
	}
	if certRep.FailInfo != scep.BadRequest {
		t.Errorf("expected failInfo %s, got %s", scep.BadRequest, certRep.FailInfo)
	}
	if certRep.TransactionID != req.TransactionID {
		t.Errorf("expected transaction id %s, got %s", req.TransactionID, certRep.TransactionID)
	}
}

func TestInvalidReqs(t *testing.T) {
	server, _, teardown := newServer(t)
	defer teardown()
	// Check that invalid requests return status 400.
	req, err := http.NewRequest("GET", server.URL+"/scep", nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 {
		t.Error("expected", http.StatusBadRequest, "got", resp.StatusCode)
	}

	req, err = http.NewRequest("GET", server.URL+"/scep", nil)
	if err != nil {
		t.Fatal(err)
	}

	params := req.URL.Query()
	params.Set("operation", "PKIOperation")
	params.Set("message", "")
	req.URL.RawQuery = params.Encode()

	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 {
		t.Error("expected", http.StatusBadRequest, "got", resp.StatusCode)
	}

	params = req.URL.Query()
	params.Set("operation", "InvalidOperation")
	req.URL.RawQuery = params.Encode()

	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 {
		t.Error("expected", http.StatusBadRequest, "got", resp.StatusCode)
	}

	postReq, err := http.NewRequest("POST", server.URL+"/scep", nil)
	if err != nil {
		t.Fatal(err)
	}

	params = req.URL.Query()
	params.Set("operation", "PKIOperation")
	req.URL.RawQuery = params.Encode()

	resp, err = http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 {
		t.Error("expected", http.StatusBadRequest, "got", resp.StatusCode)
	}

	params = req.URL.Query()
	params.Set("operation", "InvalidOperation")
	req.URL.RawQuery = params.Encode()

	resp, err = http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 {
		t.Error("expected", http.StatusBadRequest, "got", resp.StatusCode)
	}
}

// berGuardService rejects PKIOperation messages the way Fleet's SCEP services do, with a
// fleet.BadRequestError.
type berGuardService struct {
	scepserver.Service
}

func (s berGuardService) PKIOperation(ctx context.Context, data []byte) ([]byte, error) {
	if err := cryptoutil.ValidateBERDepth(data, cryptoutil.MaxBERDepth); err != nil {
		return nil, &fleet.BadRequestError{
			Message:     "invalid request body",
			InternalErr: err,
		}
	}
	return s.Service.PKIOperation(ctx, data)
}

func TestPKIOperationFleetBadRequestError(t *testing.T) {
	_, svc, teardown := newServer(t)
	defer teardown()

	guarded := berGuardService{Service: svc}
	var logBuf bytes.Buffer
	slogLogger := slog.New(slog.NewTextHandler(&logBuf, nil))
	r := http.NewServeMux()
	r.Handle("/scep", scepserver.MakeHTTPHandler(scepserver.MakeServerEndpoints(guarded), guarded, slogLogger))
	server := httptest.NewServer(r)
	defer server.Close()

	// Each 0x30 0x80 opens an indefinite-length SEQUENCE, so this nests one level past MaxBERDepth.
	body := bytes.Repeat([]byte{0x30, 0x80}, cryptoutil.MaxBERDepth+1)
	resp, err := http.Post(server.URL+"/scep?operation=PKIOperation", "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected %d, got %d", http.StatusBadRequest, resp.StatusCode)
	}
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(respBody)); got != "invalid request body" {
		t.Errorf("expected body %q, got %q", "invalid request body", got)
	}
	// The response only carries the public message, so the BER depth error must reach the log.
	if logs := logBuf.String(); !strings.Contains(logs, "SCEP request failed") || !strings.Contains(logs, "status=400") ||
		!strings.Contains(logs, "internal=") || !strings.Contains(logs, "depth") {
		t.Errorf("expected the internal error to be logged, got %q", logs)
	}
}

func TestPKIOperationMalformedBody(t *testing.T) {
	server, _, teardown := newServer(t)
	defer teardown()

	resp, err := http.Post(server.URL+"/scep?operation=PKIOperation", "application/octet-stream", strings.NewReader("hello")) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected %d, got %d", http.StatusBadRequest, resp.StatusCode)
	}
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(respBody)); got != "invalid request body" {
		t.Errorf("expected body %q, got %q", "invalid request body", got)
	}
}

func TestPKIOperationRequestSize(t *testing.T) {
	server, _, teardown := newServer(t)
	defer teardown()
	const maxRequestSize = 64 << 10

	post := func(body []byte) *http.Response {
		resp, err := http.Post(server.URL+"/scep?operation=PKIOperation", "application/octet-stream", bytes.NewReader(body)) //nolint:gosec
		require.NoError(t, err)
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	get := func(message []byte) *http.Response {
		query := "operation=PKIOperation&message=" + base64.StdEncoding.EncodeToString(message)
		resp, err := http.Get(server.URL + "/scep?" + query) //nolint:gosec
		require.NoError(t, err)
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	readBody := func(resp *http.Response) string {
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return strings.TrimSpace(string(b))
	}

	pkcsreq := loadTestFile(t, "../testdata/PKCSReq.der")
	atLimit := append(bytes.Clone(pkcsreq), make([]byte, maxRequestSize-len(pkcsreq))...)
	overLimit := append(bytes.Clone(atLimit), 0x00)

	require.Equal(t, http.StatusOK, post(atLimit).StatusCode)
	resp := post(overLimit)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Equal(t, "request too large", readBody(resp))

	require.Equal(t, http.StatusOK, get(atLimit).StatusCode)
	resp = get(overLimit)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Equal(t, "request too large", readBody(resp))
}

func newServer(t *testing.T, opts ...scepserver.ServiceOption) (*httptest.Server, scepserver.Service, func()) {
	var err error
	var depot depot.Depot // cert storage
	{
		depot, err = filedepot.NewFileDepot("../testdata/testca")
		if err != nil {
			t.Fatal(err)
		}
		depot = &noopDepot{depot}
	}
	crt, key, err := depot.CA([]byte{})
	if err != nil {
		t.Fatal(err)
	}
	var svc scepserver.Service // scep service
	{
		svc, err = scepserver.NewService(crt[0], key, scepserver.NopCSRSigner())
		if err != nil {
			t.Fatal(err)
		}
	}
	slogLogger := slog.New(slog.DiscardHandler)
	e := scepserver.MakeServerEndpoints(svc)
	scepHandler := scepserver.MakeHTTPHandler(e, svc, slogLogger)
	r := http.NewServeMux()
	r.Handle("/scep", scepHandler)
	server := httptest.NewServer(r)
	teardown := func() {
		server.Close()
		os.Remove("../testdata/testca/serial")
		os.Remove("../testdata/testca/index.txt")
	}
	return server, svc, teardown
}

type noopDepot struct{ depot.Depot }

func (d *noopDepot) Put(name string, crt *x509.Certificate) error {
	return nil
}

/* helpers */

func loadTestFile(t *testing.T, path string) []byte {
	data, err := ioutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type identifierRecordingService struct {
	scepserver.ServiceWithIdentifier
	identifier string
}

func (s *identifierRecordingService) GetCACaps(_ context.Context, identifier string) ([]byte, error) {
	s.identifier = identifier
	return []byte("POSTPKIOperation"), nil
}

// TestHTTPHandlerWithIdentifierRouting checks which requests the SCEP proxy routes reach the service, and that the identifier path
// value is decoded once.
func TestHTTPHandlerWithIdentifierRouting(t *testing.T) {
	svc := &identifierRecordingService{}
	handler := scepserver.MakeHTTPHandlerWithIdentifier(scepserver.MakeServerEndpointsWithIdentifier(svc), "/mdm/scep/proxy/",
		slog.New(slog.DiscardHandler))
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	cases := []struct {
		name           string
		method         string
		path           string
		wantStatus     int
		wantIdentifier string
	}{
		{"get", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2CNDES", http.StatusOK, "host,profile,NDES"},
		{"get with pkiclient.exe suffix", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2CNDES/pkiclient.exe", http.StatusOK,
			"host,profile,NDES"},
		{"escaped slash stays in the identifier", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2Cca%2Fname", http.StatusOK,
			"host,profile,ca/name"},
		{"head", http.MethodHead, "/mdm/scep/proxy/host%2Cprofile%2CNDES", http.StatusOK, "host,profile,NDES"},
		{"post", http.MethodPost, "/mdm/scep/proxy/host%2Cprofile%2CNDES", http.StatusOK, "host,profile,NDES"},
		{"post with pkiclient.exe suffix", http.MethodPost, "/mdm/scep/proxy/host%2Cprofile%2CNDES/pkiclient.exe", http.StatusOK,
			"host,profile,NDES"},
		{"missing identifier", http.MethodGet, "/mdm/scep/proxy/", http.StatusNotFound, ""},
		{"unknown suffix", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2CNDES/other", http.StatusNotFound, ""},
		{"unsupported method", http.MethodPut, "/mdm/scep/proxy/host%2Cprofile%2CNDES", http.StatusMethodNotAllowed, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc.identifier = ""
			req, err := http.NewRequestWithContext(t.Context(), c.method, server.URL+c.path+"?operation=GetCACaps", nil)
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()

			require.Equal(t, c.wantStatus, resp.StatusCode)
			require.Equal(t, c.wantIdentifier, svc.identifier)
		})
	}
}

// TestHTTPHandlerWithIdentifierAccessLog checks that the SCEP proxy access log keeps the fourth identifier field out of the
// logged path, however the client encodes it, and logs everything else as before.
func TestHTTPHandlerWithIdentifierAccessLog(t *testing.T) {
	const secret = "secret-value"
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := &identifierRecordingService{}
	server := httptest.NewServer(scepserver.MakeHTTPHandlerWithIdentifier(scepserver.MakeServerEndpointsWithIdentifier(svc),
		"/mdm/scep/proxy/", logger))
	t.Cleanup(server.Close)

	cases := []struct {
		name     string
		method   string
		path     string
		wantPath string
	}{
		{"escaped commas", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2Cca%2C" + secret,
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED"},
		{"literal commas", http.MethodGet, "/mdm/scep/proxy/host,profile,ca," + secret,
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED"},
		{"pkiclient.exe suffix", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2Cca%2C" + secret + "/pkiclient.exe",
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED/pkiclient.exe"},
		{"post", http.MethodPost, "/mdm/scep/proxy/host%2Cprofile%2Cca%2C" + secret,
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED"},
		{"post with pkiclient.exe suffix", http.MethodPost, "/mdm/scep/proxy/host%2Cprofile%2Cca%2C" + secret + "/pkiclient.exe",
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED/pkiclient.exe"},
		{"double-encoded commas", http.MethodGet, "/mdm/scep/proxy/host%252Cprofile%252Cca%252C" + secret,
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED"},
		{"fields after the fourth", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2Cca%2C" + secret + "%2C" + secret,
			"/mdm/scep/proxy/host%2Cprofile%2Cca%2CREDACTED"},
		{"identifier the second unescape rejects", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2Cca%2C" + secret + "%25zz",
			"/mdm/scep/proxy/REDACTED"},
		{"double-encoded commas the second unescape rejects", http.MethodGet,
			"/mdm/scep/proxy/host%252Cprofile%252Cca%252C" + secret + "%25zz", "/mdm/scep/proxy/REDACTED"},
		{"three fields the second unescape rejects", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2CNDES%25zz",
			"/mdm/scep/proxy/REDACTED"},
		{"three fields with escaped commas", http.MethodGet, "/mdm/scep/proxy/host%2Cprofile%2CNDES",
			"/mdm/scep/proxy/host%2Cprofile%2CNDES"},
		{"three fields with literal commas", http.MethodGet, "/mdm/scep/proxy/host,profile,NDES/pkiclient.exe",
			"/mdm/scep/proxy/host,profile,NDES/pkiclient.exe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logs.Reset()
			const query = "?operation=GetCACaps&message=ca-name"
			req, err := http.NewRequestWithContext(t.Context(), c.method, server.URL+c.path+query, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", "scep-test-agent")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			require.NotContains(t, logs.String(), secret)
			var line map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
			delete(line, "time")
			require.Equal(t, map[string]any{
				"level":      "INFO",
				"msg":        "",
				"method":     c.method,
				"status":     float64(http.StatusOK),
				"proto":      "HTTP/1.1",
				"host":       "127.0.0.1",
				"user_agent": "scep-test-agent",
				"path":       c.wantPath + query,
			}, line)
		})
	}
}
