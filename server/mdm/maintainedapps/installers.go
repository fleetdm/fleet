package maintained_apps

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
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
	AuthorizeInstallerRequest(req)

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

	return tfr, FilenameFromResponse(resp), nil
}

// Homebrew serves formula bottles from GitHub's container registry, which answers
// 401 to a request with no token. This is the anonymous token brew itself sends.
const (
	homebrewBottleHost  = "ghcr.io"
	homebrewBottleToken = "QQ=="
)

// homebrewBottlePath matches a bottle's URL path and captures its formula and
// digest. The formula is "<name>", or "<name>/<version>" for a versioned formula
// such as node@22.
var homebrewBottlePath = regexp.MustCompile(
	`^/v2/homebrew/[a-z0-9][a-z0-9._-]*/([a-z0-9][a-z0-9._+-]*(?:/[a-z0-9][a-z0-9._+-]*)?)/blobs/sha256:([0-9a-f]{64})$`)

// homebrewBottle returns the formula and digest of a Homebrew bottle URL.
func homebrewBottle(u *url.URL) (formula, digest string, ok bool) {
	if u == nil || u.Scheme != "https" || u.Host != homebrewBottleHost {
		return "", "", false
	}
	m := homebrewBottlePath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// AuthorizeInstallerRequest adds the token a Homebrew bottle download needs. Go's
// HTTP client doesn't forward it when the registry redirects to its blob storage.
func AuthorizeInstallerRequest(req *http.Request) {
	if _, _, ok := homebrewBottle(req.URL); ok {
		req.Header.Set("Authorization", "Bearer "+homebrewBottleToken)
	}
}

// homebrewBottleFilename names a bottle after its formula. Its URL ends in a
// digest ("sha256:ed8b..."), which says nothing to an admin reading the file name.
// The name doesn't end in .tar.gz, which fleetd would extract before the install
// script runs.
func homebrewBottleFilename(u *url.URL) string {
	formula, digest, ok := homebrewBottle(u)
	if !ok {
		return ""
	}
	return strings.ReplaceAll(formula, "/", "@") + "-" + digest[:12] + ".bottle"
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

	if filename == "" {
		// The request that got this response can be one a redirect created.
		original := resp.Request
		for original != nil && original.Response != nil && original.Response.Request != nil {
			original = original.Response.Request
		}
		if original != nil {
			filename = homebrewBottleFilename(original.URL)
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
