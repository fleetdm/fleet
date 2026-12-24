package maintained_apps

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/version"
	"github.com/stretchr/testify/require"
)

func TestInstallerFilenameExtraction(t *testing.T) {
	// Mock server to serve the "installers"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			w.Header().Set("Location", "/redirected%20package.exe")
			w.WriteHeader(302)
			_, _ = w.Write([]byte("redirecting"))
		case "/redirected package.exe":
			_, _ = w.Write([]byte("redirected fallback"))
		case "/compliant":
			w.Header().Set("Content-Disposition", `attachment; filename="compliant.msi"`)
			_, _ = w.Write([]byte("compliant"))
		case "/not_compliant":
			w.Header().Set("Content-Disposition", `attachment; filename=not_compliant.pkg`)
			_, _ = w.Write([]byte("not_compliant"))
		}
	}))
	defer srv.Close()

	// follow redirect and fall back to URL, after sanitization, when we don't have a content-disposition header
	client := fleethttp.NewClient(fleethttp.WithTimeout(time.Second))
	_, filename, err := DownloadInstaller(context.Background(), srv.URL+"/redirect", client)
	require.NoError(t, err)
	require.Equal(t, "redirected package.exe", filename)

	// handle properly formatted content-disposition header
	_, filename, err = DownloadInstaller(context.Background(), srv.URL+"/compliant", client)
	require.NoError(t, err)
	require.Equal(t, "compliant.msi", filename)

	// handle non-compliant content-disposition header
	_, filename, err = DownloadInstaller(context.Background(), srv.URL+"/not_compliant", client)
	require.NoError(t, err)
	require.Equal(t, "not_compliant.pkg", filename)
}

func TestDownloadInstallerUserAgent(t *testing.T) {
	// Mimics both CDN rules: Cloudflare-fronted hosts that reject Go's default
	// User-Agent, and Akamai hosts that reject any User-Agent lacking a known
	// HTTP library token.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua := r.UserAgent()
		if strings.HasPrefix(ua, "Go-http-client") || !strings.Contains(ua, "Go-http-client/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	client := fleethttp.NewClient(fleethttp.WithTimeout(time.Second))
	_, _, err := DownloadInstaller(context.Background(), srv.URL+"/installer.pkg", client)
	require.NoError(t, err)
	require.Equal(t, "fleet/"+version.Version().Version+" Go-http-client/1.1", installerUserAgent())
}

func TestDownloadInstallerSkipsBadGzipVariant(t *testing.T) {
	// Mimics a CDN edge that cached an empty body for the gzip variant only.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" || strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte("installer"))
	}))
	defer srv.Close()

	client := fleethttp.NewClient(fleethttp.WithTimeout(5 * time.Second))
	tfr, _, err := DownloadInstaller(t.Context(), srv.URL+"/installer.exe", client)
	require.NoError(t, err)
	defer tfr.Close()
	body, err := io.ReadAll(tfr)
	require.NoError(t, err)
	require.Equal(t, "installer", string(body))

	tfr, _, err = DownloadInstaller(t.Context(), srv.URL+"/empty", client)
	require.ErrorIs(t, err, ErrEmptyInstaller)
	require.Nil(t, tfr)
}
