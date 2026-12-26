package maintained_apps

import (
	"context"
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
		case "/redirected%20package.exe":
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

func TestHomebrewBottleRequests(t *testing.T) {
	const digest = "ed8b2fab5b94c52c191cad13df7ac941137b2cf58e69e0184692fc7a2acf3c35"
	const bottle = "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:" + digest

	cases := []struct {
		name         string
		url          string
		wantToken    bool
		wantFilename string
	}{
		{name: "bottle", url: bottle, wantToken: true, wantFilename: "gh-ed8b2fab5b94.bottle"},
		{name: "versioned formula", url: "https://ghcr.io/v2/homebrew/core/node/22/blobs/sha256:" + digest, wantToken: true, wantFilename: "node@22-ed8b2fab5b94.bottle"},
		{name: "another registry path", url: "https://ghcr.io/v2/someone/image/blobs/sha256:" + digest},
		{name: "registry manifest, not a blob", url: "https://ghcr.io/v2/homebrew/core/gh/manifests/2.107.0"},
		{name: "plain http", url: "http://ghcr.io/v2/homebrew/core/gh/blobs/sha256:" + digest},
		{name: "lookalike host", url: "https://ghcr.io.example.com/v2/homebrew/core/gh/blobs/sha256:" + digest},
		{name: "host in the user part", url: "https://ghcr.io@example.com/v2/homebrew/core/gh/blobs/sha256:" + digest},
		{name: "explicit port", url: "https://ghcr.io:443/v2/homebrew/core/gh/blobs/sha256:" + digest},
		{name: "parent folder in the path", url: "https://ghcr.io/v2/homebrew/core/../../gh/blobs/sha256:" + digest},
		{name: "encoded slash in the digest", url: "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:..%2F..%2F" + digest},
		{name: "digest that isn't a SHA-256", url: "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:0123456789abcdef"},
		{name: "extra path after the digest", url: "https://ghcr.io/v2/homebrew/core/gh/blobs/sha256:" + digest + "/x"},
		{name: "vendor installer", url: "https://downloads.example.com/app-1.0.pkg"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tt.url, nil)
			require.NoError(t, err)

			AuthorizeInstallerRequest(req)
			if tt.wantToken {
				require.Equal(t, "Bearer QQ==", req.Header.Get("Authorization"))
			} else {
				require.Empty(t, req.Header.Get("Authorization"))
			}
			require.Equal(t, tt.wantFilename, homebrewBottleFilename(req.URL))
		})
	}

	// The registry redirects to blob storage, so the response's own request isn't the bottle URL.
	original, err := http.NewRequestWithContext(t.Context(), http.MethodGet, bottle, nil)
	require.NoError(t, err)
	redirected, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://blobs.example.com/ghcrblobs/blobs/sha256:ed8b2fab5b94c52c", nil)
	require.NoError(t, err)
	redirected.Response = &http.Response{StatusCode: http.StatusTemporaryRedirect, Request: original}
	require.Equal(t, "gh-ed8b2fab5b94.bottle", FilenameFromResponse(&http.Response{Request: redirected, Header: http.Header{}}))

	// A Content-Disposition file name still wins.
	named := &http.Response{Request: redirected, Header: http.Header{"Content-Disposition": []string{`attachment; filename="gh.tar.gz"`}}}
	require.Equal(t, "gh.tar.gz", FilenameFromResponse(named))
}
