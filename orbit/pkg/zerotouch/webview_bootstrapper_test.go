package zerotouch

import (
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDownloadWebViewBootstrapper(t *testing.T) {
	file := []byte("MZ bootstrapper")
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, srv.URL+"/file", http.StatusFound)
		case "/to-http":
			http.Redirect(w, r, strings.Replace(srv.URL, "https://", "http://", 1)+"/file", http.StatusFound)
		case "/file":
			_, _ = w.Write(file)
		case "/loop":
			http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
		case "/endless":
			_, _ = io.Copy(w, zeros{})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.CheckRedirect = httpsRedirectsOnly

	cases := []struct {
		name    string
		url     string
		wantErr string
	}{
		{"redirect within HTTPS", srv.URL + "/redirect", ""},
		{"redirect to HTTP", srv.URL + "/to-http", errNotHTTPS.Error()},
		{"HTTP link", strings.Replace(srv.URL, "https://", "http://", 1) + "/file", errNotHTTPS.Error()},
		{"not found", srv.URL + "/missing", "404"},
		{"redirect loop", srv.URL + "/loop", "redirected too many times"},
		{"endless", srv.URL + "/endless", "larger than"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			// A file left by an earlier attempt is replaced.
			require.NoError(t, os.WriteFile(filepath.Join(dir, webViewBootstrapper), []byte("old"), 0o600))
			path, err := downloadWebViewBootstrapper(t.Context(), client, c.url, dir)
			entries, rerr := os.ReadDir(dir)
			require.NoError(t, rerr)
			require.Len(t, entries, 1, "no temporary file is left")
			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, filepath.Join(dir, webViewBootstrapper), path)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, file, got)
		})
	}

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := downloadWebViewBootstrapper(ctx, client, srv.URL+"/file", t.TempDir())
		require.ErrorIs(t, err, context.Canceled)
	})
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestMicrosoftSigner(t *testing.T) {
	cn := func(v string) pkix.AttributeTypeAndValue {
		return pkix.AttributeTypeAndValue{Type: oidCommonName, Value: v}
	}
	o := func(v string) pkix.AttributeTypeAndValue {
		return pkix.AttributeTypeAndValue{Type: oidOrganization, Value: v}
	}
	l := pkix.AttributeTypeAndValue{Type: asn1.ObjectIdentifier{2, 5, 4, 7}, Value: "Redmond"}
	cases := []struct {
		name  string
		names []pkix.AttributeTypeAndValue
		want  bool
	}{
		{"Microsoft", []pkix.AttributeTypeAndValue{cn(microsoftCorporation), l, o(microsoftCorporation)}, true},
		{"no organization", []pkix.AttributeTypeAndValue{cn(microsoftCorporation), l}, false},
		{"no common name", []pkix.AttributeTypeAndValue{o(microsoftCorporation)}, false},
		{"another common name", []pkix.AttributeTypeAndValue{cn("Contoso"), o(microsoftCorporation)}, false},
		{"value that contains the name", []pkix.AttributeTypeAndValue{cn("Contoso, O=Microsoft Corporation"), o("Contoso")}, false},
		{"a second common name", []pkix.AttributeTypeAndValue{cn(microsoftCorporation), o(microsoftCorporation), cn("Contoso")}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, microsoftSigner(&x509.Certificate{Subject: pkix.Name{Names: c.names}}))
		})
	}
}
