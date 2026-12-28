// Package msstore looks up Microsoft Store apps in the Microsoft Store catalog.
package msstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
)

// StoreApp is what Fleet stores about a Microsoft Store app when it's added.
type StoreApp struct {
	// StoreID is the uppercase ID the Microsoft Store returns, e.g. 9PLM9XGG6VKS.
	StoreID string
	// Name is the listing's title, else the manifest's package name.
	Name string
	// IconURL is an https URL on store-images.s-microsoft.com, or "".
	IconURL string
	// PackageFamilyName is from the first msstore installer, e.g. OpenAI.Codex_2p2nqsd0c76g0.
	PackageFamilyName string
}

var (
	// ErrNoListing means no market lists the ID, or the ID isn't a valid Microsoft Store ID.
	ErrNoListing = errors.New("microsoft store: no listing")
	// ErrNoPackage means a market lists the app but none provides a package (games, some paid apps).
	ErrNoPackage = errors.New("microsoft store: no package")
	// ErrUnreachable means the Microsoft Store timed out, failed, or returned a response Fleet can't trust.
	ErrUnreachable = errors.New("microsoft store: unreachable")
)

// ClassicAppError means the app uses its own installer (MSI or EXE) instead of an MSIX package.
type ClassicAppError struct {
	Name string
}

func (e *ClassicAppError) Error() string {
	return fmt.Sprintf("microsoft store: %s is a classic app", e.Name)
}

const (
	defaultBaseURL   = "https://storeedgefd.dsx.mp.microsoft.com"
	iconHost         = "store-images.s-microsoft.com"
	maxManifestBytes = 8 << 20 // Teams' classic manifest decodes to 2.2 MB
	maxProductsBytes = 1 << 20
	maxNameRunes     = 255
	maxIconURLLen    = 255 // vpp_apps.icon_url is varchar(255)
)

var (
	markets = []string{"US", "GB", "DE", "FR", "CA", "AU", "IN", "JP", "BR"}
	// timeout is a variable so tests can shorten it.
	timeout = 10 * time.Second
)

type manifestResponse struct {
	Data *struct {
		PackageIdentifier string
		Versions          []struct {
			DefaultLocale struct {
				PackageName string
			}
			Installers []struct {
				InstallerType     string
				PackageFamilyName string
			}
		}
	}
}

type productsResponse struct {
	Payload *struct {
		Title  string
		Images []storeImage
	}
}

type storeImage struct {
	ImageType string
	Width     int
	Height    int
	URL       string `json:"Url"`
}

// GetApp looks up storeID in the Microsoft Store. Errors are ErrNoListing, ErrNoPackage, *ClassicAppError, or wrap
// ErrUnreachable.
func GetApp(ctx context.Context, storeID string) (*StoreApp, error) {
	id := strings.ToUpper(storeID)
	if !storeIDRegex.MatchString(id) {
		return nil, ctxerr.Wrap(ctx, ErrNoListing, "invalid Microsoft Store ID")
	}

	base := defaultBaseURL
	if u := dev_mode.Env("FLEET_DEV_MICROSOFT_STORE_URL"); u != "" {
		base = u
	}
	client := fleethttp.NewClient(fleethttp.WithTimeout(timeout))
	escaped := url.PathEscape(id)

	var manifest manifestResponse
	manifestMarket := ""
	for _, m := range markets {
		u := fmt.Sprintf("%s/v9.0/packageManifests/%s?Market=%s", base, escaped, m)
		var resp manifestResponse
		found, err := getJSON(ctx, client, u, maxManifestBytes, &resp)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "get manifest for %s in market %s", id, m)
		}
		if found && hasInstallers(resp) {
			manifest, manifestMarket = resp, m
			break
		}
	}

	if manifestMarket == "" {
		listing, err := getListing(ctx, client, base, escaped, id, markets)
		if err != nil {
			return nil, err
		}
		if listing != nil {
			return nil, ctxerr.Wrap(ctx, ErrNoPackage, id)
		}
		return nil, ctxerr.Wrap(ctx, ErrNoListing, id)
	}

	if manifest.Data.PackageIdentifier != id {
		return nil, ctxerr.Wrapf(ctx, ErrUnreachable, "manifest for %s in market %s has a different package identifier", id, manifestMarket)
	}

	var packageName, pfn string
	var isMSIX bool
	for _, v := range manifest.Data.Versions {
		if packageName == "" {
			packageName = v.DefaultLocale.PackageName
		}
		for _, inst := range v.Installers {
			if !isMSIX && inst.InstallerType == "msstore" {
				isMSIX, pfn = true, inst.PackageFamilyName
			}
		}
	}
	if isMSIX && !packageFamilyNameRegex.MatchString(pfn) {
		return nil, ctxerr.Wrapf(ctx, ErrUnreachable, "manifest for %s in market %s has an invalid package family name", id, manifestMarket)
	}

	ordered := append([]string{manifestMarket}, markets...)
	listing, err := getListing(ctx, client, base, escaped, id, ordered)
	if err != nil {
		if isMSIX {
			return nil, err
		}
		// The manifest already shows a classic app, so name it from the manifest instead of reporting the Store unreachable.
		listing = nil
	}

	name := cleanName(packageName)
	var iconURL string
	if listing != nil {
		if title := cleanName(listing.Payload.Title); title != "" {
			name = title
		}
		iconURL = pickIcon(listing.Payload.Images)
	}

	if !isMSIX {
		return nil, ctxerr.Wrap(ctx, &ClassicAppError{Name: name}, id)
	}

	return &StoreApp{StoreID: id, Name: name, IconURL: iconURL, PackageFamilyName: pfn}, nil
}

// hasInstallers reports whether a manifest lists any installer. A manifest without one is treated like a missing
// manifest, so the market search continues.
func hasInstallers(m manifestResponse) bool {
	if m.Data == nil {
		return false
	}
	for _, v := range m.Data.Versions {
		if len(v.Installers) > 0 {
			return true
		}
	}
	return false
}

// getListing returns the first products listing in markets, or nil if no market has one.
func getListing(ctx context.Context, client *http.Client, base, escapedID, id string, markets []string) (*productsResponse, error) {
	seen := make(map[string]struct{}, len(markets))
	for _, m := range markets {
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		u := fmt.Sprintf("%s/v9.0/products/%s?market=%s&locale=en-us&deviceFamily=Windows.Desktop", base, escapedID, m)
		var resp productsResponse
		found, err := getJSON(ctx, client, u, maxProductsBytes, &resp)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "get listing for %s in market %s", id, m)
		}
		if found && resp.Payload != nil {
			return &resp, nil
		}
	}
	return nil, nil
}

// getJSON decodes a 200 into out and reports false for a 404. Every other outcome wraps ErrUnreachable. Response
// bodies stay out of errors because they're untrusted.
func getJSON(ctx context.Context, client *http.Client, u string, limit int64, out any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, fmt.Errorf("%w: build request", ErrUnreachable)
	}
	resp, err := client.Do(req)
	if err != nil {
		// The error can carry the URL but never the body.
		return false, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("%w: status %d", ErrUnreachable, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return false, fmt.Errorf("%w: read body", ErrUnreachable)
	}
	if int64(len(body)) > limit {
		return false, fmt.Errorf("%w: body over %d bytes", ErrUnreachable, limit)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, fmt.Errorf("%w: malformed JSON", ErrUnreachable)
	}
	return true, nil
}

func cleanName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > maxNameRunes {
		s = string(r[:maxNameRunes])
	}
	return s
}

// pickIcon picks a 100x100 logo, else the smallest larger one, else the largest smaller one. Only https URLs on
// store-images.s-microsoft.com that fit in the icon_url column qualify.
func pickIcon(images []storeImage) string {
	var exact, larger, smaller *storeImage
	for i := range images {
		img := images[i]
		if img.ImageType != "logo" {
			continue
		}
		img.URL = normalizeIconURL(img.URL)
		if img.URL == "" {
			continue
		}
		switch {
		case img.Width == 100 && img.Height == 100:
			if exact == nil {
				exact = &img
			}
		case img.Width > 100:
			if larger == nil || img.Width < larger.Width {
				larger = &img
			}
		default:
			if smaller == nil || img.Width > smaller.Width {
				smaller = &img
			}
		}
	}

	switch {
	case exact != nil:
		return exact.URL
	case larger != nil:
		if strings.HasSuffix(larger.URL, "=source") {
			if u := larger.URL + "&h=100"; len(u) <= maxIconURLLen {
				return u
			}
		}
		return larger.URL
	case smaller != nil:
		return smaller.URL
	}
	return ""
}

func normalizeIconURL(raw string) string {
	switch {
	case strings.HasPrefix(raw, "//"):
		raw = "https:" + raw
	case strings.HasPrefix(raw, "http:"):
		raw = "https:" + strings.TrimPrefix(raw, "http:")
	}
	if len(raw) > maxIconURLLen {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != iconHost || u.User != nil {
		return ""
	}
	return raw
}
