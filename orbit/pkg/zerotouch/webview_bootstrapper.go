package zerotouch

import (
	"context"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	// webViewBootstrapper is the bootstrapper's file name in webViewDir, a folder in fleetd's zero-touch folder.
	webViewBootstrapper = "MicrosoftEdgeWebview2Setup.exe"
	webViewDir          = "webview2"
	// webViewBootstrapperMaxSize is far above the bootstrapper's size, about 2 MB.
	webViewBootstrapperMaxSize = 16 << 20
	// webViewDownloadTimeout leaves room in webViewWaitLimit to retry a download that stalled.
	webViewDownloadTimeout = 5 * time.Minute
	microsoftCorporation   = "Microsoft Corporation"
)

var (
	errNotHTTPS = errors.New("the WebView2 bootstrapper download left HTTPS")

	oidCommonName   = asn1.ObjectIdentifier{2, 5, 4, 3}
	oidOrganization = asn1.ObjectIdentifier{2, 5, 4, 10}
)

func httpsRedirectsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return errNotHTTPS
	}
	if len(via) >= 10 {
		return errors.New("the WebView2 bootstrapper download redirected too many times")
	}
	return nil
}

// downloadWebViewBootstrapper downloads the bootstrapper into dir under a temporary name, then renames it to
// webViewBootstrapper, so the name only ever holds a complete download.
func downloadWebViewBootstrapper(ctx context.Context, client *http.Client, url, dir string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if req.URL.Scheme != "https" {
		return "", errNotHTTPS
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download the WebView2 bootstrapper: %s", resp.Status)
	}

	f, err := os.CreateTemp(dir, webViewBootstrapper+".*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // Already gone after the rename.
	n, err := io.Copy(f, io.LimitReader(resp.Body, webViewBootstrapperMaxSize+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("download the WebView2 bootstrapper: %w", err)
	}
	if n > webViewBootstrapperMaxSize {
		return "", fmt.Errorf("the WebView2 bootstrapper is larger than %d bytes", webViewBootstrapperMaxSize)
	}
	path := filepath.Join(dir, webViewBootstrapper)
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}

// microsoftSigner reports whether cert's subject has a common name and an organization, and every one of them is
// Microsoft Corporation. Compared per attribute, so a value that only contains those words doesn't pass.
func microsoftSigner(cert *x509.Certificate) bool {
	var cn, o bool
	for _, n := range cert.Subject.Names {
		var seen *bool
		switch {
		case n.Type.Equal(oidCommonName):
			seen = &cn
		case n.Type.Equal(oidOrganization):
			seen = &o
		default:
			continue
		}
		if v, ok := n.Value.(string); !ok || v != microsoftCorporation {
			return false
		}
		*seen = true
	}
	return cn && o
}
