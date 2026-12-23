package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/google/uuid"
)

var ErrInvalidScheme = errors.New("address must start with https:// for remote connections")

// defaultStallCheckInterval is the floor for how often the download stall
// watchdog polls for progress. The watchdog ticks at max(StallTimeout/4, floor),
// so it only takes effect for sub-4s timeouts (i.e. tests).
const defaultStallCheckInterval = time.Second

// HTTPClient interface allows the HTTP methods to be mocked.
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

type BaseClient struct {
	BaseURL            *url.URL
	HTTP               HTTPClient
	URLPrefix          string
	InsecureSkipVerify bool
	// ServerCapabilities is a map of capabilities that the server supports.
	// This map is updated on each response we receive from the server.
	ServerCapabilities fleet.CapabilityMap
	// ClientCapabilities is a map of capabilities that the client supports.
	// This list is given when the client is instantiated and shouldn't be
	// modified afterwards.
	ClientCapabilities fleet.CapabilityMap

	idleConnCloser interface{ CloseIdleConnections() }
}

// ParseResponse processes the status code and parses the response body.
// It does not close the response body (should be closed by the caller).
func (bc *BaseClient) ParseResponse(verb, path string, response *http.Response, responseDest any) error {
	switch response.StatusCode {
	case http.StatusNotFound:
		return &NotFoundErr{
			Msg: ExtractServerErrorText(response.Body),
		}
	case http.StatusUnauthorized:
		// Read once: the body is parsed for the error text and for what comes with it.
		body, _ := io.ReadAll(response.Body)
		errText := ExtractServerErrorText(bytes.NewReader(body))
		if strings.Contains(errText, "password reset required") {
			return ErrPasswordResetRequired
		}
		if strings.Contains(errText, "END_USER_AUTH_REQUIRED") {
			var extra struct {
				EntraTokenRequest *fleet.OrbitEntraDeviceTokenRequest `json:"entra_token_request"`
			}
			if err := json.Unmarshal(body, &extra); err == nil && extra.EntraTokenRequest != nil {
				return &EndUserAuthRequiredError{EntraTokenRequest: extra.EntraTokenRequest}
			}
			return ErrEndUserAuthRequired
		}
		return ErrUnauthenticated
	case http.StatusPaymentRequired:
		return ErrMissingLicense
	default:
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			break
		}

		name, reason := ExtractServerErrorNameReason(response.Body)
		e := &StatusCodeErr{
			Code: response.StatusCode,
			Body: reason,
			Name: name,
		}
		return fmt.Errorf("%s %s received status %w", verb, path, e)
	}

	bc.SetServerCapabilities(response)

	if responseDest != nil {
		if e, ok := responseDest.(BodyHandler); ok {
			if err := e.Handle(response); err != nil {
				return fmt.Errorf("%s %s error with custom body handler contents: %w", verb, path, err)
			}
		} else if response.StatusCode != http.StatusNoContent {
			b, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("reading response body: %w", err)
			}
			if err := json.Unmarshal(b, &responseDest); err != nil {
				const maxBodyLen = 200
				truncatedBytes, isHTML := TruncateAndDetectHTML(b, maxBodyLen)

				if isHTML {
					return fmt.Errorf("decode %s %s response: %w, (server returned HTML instead of JSON), body: %s", verb, path, err, truncatedBytes)
				}
				return fmt.Errorf("decode %s %s response: %w, body: %s", verb, path, err, truncatedBytes)
			}
			if e, ok := responseDest.(fleet.Errorer); ok {
				if e.Error() != nil {
					return fmt.Errorf("%s %s error: %w", verb, path, e.Error())
				}
			}
		}
	}

	bc.SetServerCapabilities(response)

	return nil
}

// URL builds the URL for reqPath on the Fleet server. reqPath must be escaped: callers wrap each dynamic segment with
// url.PathEscape, which keeps characters like "/" and "%" in a name from being read as path syntax. A reqPath with an invalid
// escape sequence yields the base URL (see url.URL.JoinPath); use RequestURL to get an error instead.
func (bc *BaseClient) URL(reqPath, rawQuery string) *url.URL {
	// Preserve any subpath from the base URL (e.g. when Fleet is deployed at
	// https://host/subpath). A subpath can arrive via either BaseURL.Path
	// (Orbit and Fleet Desktop, which parse a single --fleet-url) or URLPrefix
	// (fleetctl, which has a separate --url-prefix config). These two sources
	// are mutually exclusive by configuration convention; setting both
	// concatenates them.
	//
	// URLPrefix is configured unescaped, unlike reqPath, so escape it (keeping its "/" separators) before joining.
	escapedPrefix := (&url.URL{Path: bc.URLPrefix}).EscapedPath()
	u := bc.BaseURL.JoinPath(escapedPrefix, strings.TrimRight(reqPath, "/"))
	u.RawQuery = rawQuery
	return u
}

// RequestURL is URL for building API requests: it returns an error when reqPath is not validly escaped.
func (bc *BaseClient) RequestURL(reqPath, rawQuery string) (string, error) {
	if _, err := url.PathUnescape(reqPath); err != nil {
		return "", fmt.Errorf("invalid request path %q: %w", reqPath, err)
	}
	return bc.URL(reqPath, rawQuery).String(), nil
}

// SetServerCapabilities updates the server capabilities based on the response
// from the server.
func (bc *BaseClient) SetServerCapabilities(response *http.Response) {
	capabilities := response.Header.Get(fleet.CapabilitiesHeader)
	bc.ServerCapabilities.PopulateFromString(capabilities)
}

func (bc *BaseClient) GetServerCapabilities() fleet.CapabilityMap {
	return bc.ServerCapabilities
}

// SetClientCapabilitiesHeader is used to set a header with the client
// capabilities in the given request.
//
// This method is defined in BaseClient because other clients generally have
// custom implementations of a method to perform the requests to the server.
func (bc *BaseClient) SetClientCapabilitiesHeader(req *http.Request) {
	if len(bc.ClientCapabilities) == 0 {
		return
	}

	if req.Header == nil {
		req.Header = http.Header{}
	}

	req.Header.Set(fleet.CapabilitiesHeader, bc.ClientCapabilities.String())
}

func NewBaseClient(
	addr string,
	insecureSkipVerify bool,
	rootCA, urlPrefix string,
	fleetClientCert *tls.Certificate,
	capabilities fleet.CapabilityMap,
	signerWrapper func(*http.Client) *http.Client,
	httpOpts ...fleethttp.ClientOpt,
) (*BaseClient, error) {
	baseURL, err := url.Parse(addr)
	if err != nil {
		return nil, fmt.Errorf("parsing URL: %w", err)
	}

	allowHTTP := insecureSkipVerify || strings.Contains(baseURL.Host, "localhost") || strings.Contains(baseURL.Host, "127.0.0.1")
	if baseURL.Scheme != "https" && !allowHTTP {
		return nil, ErrInvalidScheme
	}

	rootCAPool := x509.NewCertPool()

	tlsConfig := &tls.Config{
		// Osquery itself requires >= TLS 1.2.
		// https://github.com/osquery/osquery/blob/9713ad9e28f1cfe6c16a823fb88bd531e39e192d/osquery/remote/transports/tls.cpp#L97-L98
		MinVersion: tls.VersionTLS12,
	}

	if fleetClientCert != nil {
		tlsConfig.Certificates = []tls.Certificate{*fleetClientCert}
	}

	switch {
	case rootCA != "":
		// read in the root cert file specified in the context
		certs, err := os.ReadFile(rootCA)
		if err != nil {
			return nil, fmt.Errorf("reading root CA: %w", err)
		}
		// add certs to pool
		if ok := rootCAPool.AppendCertsFromPEM(certs); !ok {
			return nil, errors.New("failed to add certificates to root CA pool")
		}
		tlsConfig.RootCAs = rootCAPool
	case insecureSkipVerify:
		// Ignoring "G402: TLS InsecureSkipVerify set true", needed for development/testing.
		tlsConfig.InsecureSkipVerify = true //nolint:gosec
	default:
		rootCAPool, err = x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("loading system cert pool: %w", err)
		}
		tlsConfig.RootCAs = rootCAPool
	}

	httpOpts = append([]fleethttp.ClientOpt{fleethttp.WithNoTimeout(), fleethttp.WithTLSClientConfig(tlsConfig), fleethttp.WithoutOTEL()}, httpOpts...)
	httpClient := fleethttp.NewClient(httpOpts...)
	// Kept before signerWrapper, whose transport doesn't forward CloseIdleConnections.
	idleConnCloser, _ := httpClient.Transport.(interface{ CloseIdleConnections() })
	if signerWrapper != nil {
		httpClient = signerWrapper(httpClient)
	}

	client := &BaseClient{
		BaseURL:            baseURL,
		HTTP:               httpClient,
		InsecureSkipVerify: insecureSkipVerify,
		URLPrefix:          urlPrefix,
		ClientCapabilities: capabilities,
		ServerCapabilities: fleet.CapabilityMap{},
		idleConnCloser:     idleConnCloser,
	}
	return client, nil
}

// BodyHandler is an interface for custom response body handling.
type BodyHandler interface {
	Handle(*http.Response) error
}

type FileResponse struct {
	DestPath      string
	DestFile      string
	DestFilePath  string
	SkipMediaType bool
	ProgressFunc  func(n int)
	// StallTimeout, if > 0, aborts the download when no bytes are read for this
	// duration. Any read resets the clock, so a slow-but-progressing transfer is
	// never aborted; only a silently stalled connection (e.g. a network filter
	// dropping packets) is. Zero disables the watchdog.
	StallTimeout time.Duration
	// stallCheckInterval overrides the stall watchdog's poll floor. Zero uses
	// defaultStallCheckInterval; tests set it small to exercise the watchdog fast.
	stallCheckInterval time.Duration
}

func (f *FileResponse) Handle(resp *http.Response) error {
	var filename string
	if !f.SkipMediaType {
		_, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
		if err != nil {
			return fmt.Errorf("parsing media type from response header: %w", err)
		}
		// Strip any directory components from the server-supplied filename to
		// prevent path traversal.
		filename = filepath.Base(params["filename"])
	}

	// filepath.Base("") returns "." and filepath.Base("..") returns "..",
	// neither of which is a valid installer filename.
	if filename == "" || filename == "." || filename == ".." {
		// DestFile is server-supplied (e.g. the installer name on the Orbit
		// signed-URL download path, where SkipMediaType is set), so use only its
		// base name when building the destination path.
		filename = filepath.Base(f.DestFile)
	}
	if filename == "" || filename == "." || filename == ".." {
		filename = uuid.NewString()
	}

	f.DestFilePath = filepath.Join(f.DestPath, filename)
	destFile, err := os.Create(f.DestFilePath)
	if err != nil {
		return fmt.Errorf("creating file: %w", err)
	}
	defer destFile.Close()

	var bytesRead atomic.Int64

	var respBodyReader io.Reader = resp.Body
	if f.ProgressFunc != nil || f.StallTimeout > 0 {
		respBodyReader = &progressReader{
			Reader: respBodyReader,
			progressFunc: func(n int) {
				if n > 0 {
					bytesRead.Add(int64(n))
				}
				if f.ProgressFunc != nil {
					f.ProgressFunc(n)
				}
			},
		}
	}

	// Stall watchdog: if no bytes are read for StallTimeout, close the body to
	// unblock the io.Copy below. We surface the result as a DeadlineExceeded so
	// callers treat it as transient/retryable (installer.isNetworkOrTransientError).
	var stalled atomic.Bool
	stopWatchdog := make(chan struct{})
	if f.StallTimeout > 0 {
		checkInterval := f.stallCheckInterval
		if checkInterval <= 0 {
			checkInterval = defaultStallCheckInterval
		}
		go func() {
			ticker := time.NewTicker(max(f.StallTimeout/4, checkInterval))
			defer ticker.Stop()
			lastSeen := bytesRead.Load()
			var stalledAt time.Time
			for {
				select {
				case <-stopWatchdog:
					return
				case <-ticker.C:
					current := bytesRead.Load()
					if current == lastSeen {
						if stalledAt.IsZero() {
							stalledAt = time.Now()
						}
						if time.Since(stalledAt) >= f.StallTimeout {
							stalled.Store(true)
							resp.Body.Close()
							return
						}
					} else {
						lastSeen = current
						stalledAt = time.Time{}
					}
				}
			}
		}()
	}

	_, err = io.Copy(destFile, respBodyReader)
	// Once io.Copy returns, stop the watchdog goroutine so it doesn't leak.
	if f.StallTimeout > 0 {
		close(stopWatchdog)
	}
	if err != nil {
		if stalled.Load() {
			return fmt.Errorf("download stalled: no data received for %s: %w", f.StallTimeout, context.DeadlineExceeded)
		}
		return fmt.Errorf("copying from http stream to file: %w", err)
	}

	if err := destFile.Close(); err != nil {
		return fmt.Errorf("closing file after copy: %w", err)
	}

	return nil
}

func (f *FileResponse) GetFilePath() string {
	return f.DestFilePath
}

type progressReader struct {
	io.Reader
	progressFunc func(n int)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.Reader.Read(p)
	pr.progressFunc(n)
	return n, err
}

// DoHTTPRequest performs an HTTP request using the underlying HTTP client.
func (bc *BaseClient) DoHTTPRequest(req *http.Request) (*http.Response, error) {
	return bc.HTTP.Do(req)
}

// CloseIdleConnections closes the HTTP client's pooled idle connections.
func (bc *BaseClient) CloseIdleConnections() {
	if bc.idleConnCloser != nil {
		bc.idleConnCloser.CloseIdleConnections()
	}
}

// GetRawHTTPClient returns the underlying HTTP client for type assertions (e.g., idle connection cleanup).
func (bc *BaseClient) GetRawHTTPClient() HTTPClient {
	return bc.HTTP
}

// SetHTTPClient sets the underlying HTTP client (used in tests).
func (bc *BaseClient) SetHTTPClient(c HTTPClient) {
	bc.HTTP = c
}
