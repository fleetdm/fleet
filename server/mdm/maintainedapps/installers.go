package maintained_apps

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/version"
)

// InstallerTimeout is the timeout duration for downloading and adding a maintained app.
const InstallerTimeout = 15 * time.Minute

// DownloadInstaller downloads the maintained app installer located at the given URL.
func DownloadInstaller(ctx context.Context, installerURL string, client *http.Client) (*fleet.TempFileReader, string, error) {
	// validate the URL before doing the request
	_, err := url.ParseRequestURI(installerURL)
	if err != nil {
		return nil, "", fleet.NewInvalidArgumentError(
			"fleet_maintained_app.url",
			fmt.Sprintf("Couldn't download maintained app installer. URL (%q) is invalid", installerURL),
		)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, installerURL, nil)
	if err != nil {
		return nil, "", ctxerr.Wrapf(ctx, err, "creating request for URL %s", installerURL)
	}
	// Vendor CDNs disagree on which clients to allow: some Cloudflare-fronted
	// hosts 403 a User-Agent that starts with "Go-http-client", while Akamai
	// (downloads.tableau.com) 403s any User-Agent without a known HTTP library
	// token. Leading with fleet/<version> and keeping the Go token satisfies both.
	req.Header.Set("User-Agent", installerUserAgent())
	PrepareInstallerRequest(req)

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", ctxerr.Wrapf(ctx, err, "performing request for URL %s", installerURL)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, "", fleet.NewInvalidArgumentError(
			"fleet_maintained_app.url",
			fmt.Sprintf("Couldn't download maintained app installer. URL (%q) doesn't exist. Please make sure that URLs are publicy accessible to the internet.", installerURL),
		)
	}

	// Allow all 2xx and 3xx status codes in this pass.
	if resp.StatusCode > 400 {
		return nil, "", fleet.NewInvalidArgumentError(
			"fleet_maintained_app.url",
			fmt.Sprintf("Couldn't download maintained app installer. URL (%q) received response status code %d.", installerURL, resp.StatusCode),
		)
	}

	tfr, err := fleet.NewTempFileReader(resp.Body, nil)
	if err != nil {
		return nil, "", ctxerr.Wrapf(ctx, err, "reading installer %q contents", installerURL)
	}
	if err := CheckInstallerNotEmpty(tfr); err != nil {
		_ = tfr.Close()
		return nil, "", ctxerr.Wrapf(ctx, err, "downloading installer from URL %s", installerURL)
	}

	return tfr, FilenameFromResponse(resp), nil
}

// ErrEmptyInstaller is returned when a server answers an installer download with
// a success status and no content.
var ErrEmptyInstaller = errors.New("server returned an empty file")

// PrepareInstallerRequest asks for the installer's bytes as published. Without
// an explicit Accept-Encoding, Go's transport requests gzip, and CDNs cache that
// variant separately: Postman's has served an empty 200 for it while the
// uncompressed variant at the same URL was intact.
func PrepareInstallerRequest(req *http.Request) {
	req.Header.Set("Accept-Encoding", "identity")
}

// CheckInstallerNotEmpty returns ErrEmptyInstaller if the downloaded file has no content.
func CheckInstallerNotEmpty(tfr *fleet.TempFileReader) error {
	info, err := tfr.Stat()
	if err != nil {
		return fmt.Errorf("checking installer size: %w", err)
	}
	if info.Size() == 0 {
		return ErrEmptyInstaller
	}
	return nil
}

func installerUserAgent() string {
	return "fleet/" + version.Version().Version + " Go-http-client/1.1"
}

func FilenameFromResponse(resp *http.Response) string {
	var filename string
	cdh, ok := resp.Header["Content-Disposition"]
	if ok && len(cdh) > 0 {
		_, params, err := mime.ParseMediaType(cdh[0])
		if err == nil {
			filename = params["filename"]
		} else {
			// fallback for responses that include a filename in their content-disposition header
			// but the header isn't technically RFC compliant
			cdhParts := strings.Split(cdh[0], "filename=")
			if len(cdhParts) > 1 {
				unescapedFilename, err := url.QueryUnescape(cdhParts[1])
				if err == nil {
					filename = unescapedFilename
				}
			}
		}
	}

	// Fall back on extracting the filename from the URL
	// This is OK for the first 20 apps we support, but we should do something more robust once we
	// support more apps.
	if filename == "" && resp.Request.URL.Path != "" {
		filename = path.Base(resp.Request.URL.Path)
	}

	return filename
}
