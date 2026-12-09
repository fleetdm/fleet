package externalrefs

import (
	"context"
	"encoding/xml"
	"fmt"
	"regexp"
)

const ciscoJabberPackageID = "com.cisco.Jabber"

// ciscoJabberShortVersion matches the leading major.minor.patch of the
// receipt version (15.3.1.311358), which is the app's
// CFBundleShortVersionString (15.3.1).
var ciscoJabberShortVersion = regexp.MustCompile(`^\d+\.\d+\.\d+`)

// CiscoJabberPackageVersion returns Cisco Jabber.app's version, as the apps
// table reports it, from the installer at installerURL. Homebrew versions the
// cask by the build timestamp in the download path (20260917083054), which
// no osquery table reports.
func CiscoJabberPackageVersion(ctx context.Context, installerURL string) (string, error) {
	return ciscoJabberPackageVersion(func(start, end int64) ([]byte, error) {
		return rangeGet(ctx, installerURL, start, end)
	})
}

func ciscoJabberPackageVersion(fetch func(start, end int64) ([]byte, error)) (string, error) {
	distXML, err := readXarTopLevelFile(fetch, "Distribution")
	if err != nil {
		return "", err
	}

	var dpr distributionPkgRefs
	if err := xml.Unmarshal(distXML, &dpr); err != nil {
		return "", fmt.Errorf("parsing Distribution file: %w", err)
	}
	for _, ref := range dpr.PkgRefs {
		if ref.ID != ciscoJabberPackageID || ref.Version == "" {
			continue
		}
		v := ciscoJabberShortVersion.FindString(ref.Version)
		if v == "" {
			return "", fmt.Errorf("unexpected %s pkg-ref version %q in Distribution file", ciscoJabberPackageID, ref.Version)
		}
		return v, nil
	}
	return "", fmt.Errorf("no versioned pkg-ref %q in Distribution file", ciscoJabberPackageID)
}
