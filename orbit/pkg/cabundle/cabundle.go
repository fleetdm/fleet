// Package cabundle holds the CA bundle that fleetctl installs as <orbit root>/certs.pem,
// which orbit passes to osquery as --tls_server_certs when no Fleet certificate is set.
package cabundle

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fleetdm/fleet/v4/orbit/pkg/atomicfile"
)

// FileName is the name of the bundle in the orbit root directory.
const FileName = "certs.pem"

// Bundle is generated and updated by .github/workflows/update-certs.yml.
//
//go:embed certs.pem
var Bundle []byte

// Refresh overwrites <rootDir>/certs.pem with Bundle if they differ, and reports whether it did.
// Package upgrades and auto-updates never rewrite the installed file, so without this hosts keep
// the bundle of the fleetctl version that built their package. A missing file is restored, because
// osquery doesn't fall back to the system store without it.
//
// Callers must not call it when a Fleet certificate (--fleet-certificate) is configured.
func Refresh(rootDir string) (bool, error) {
	path := filepath.Join(rootDir, FileName)
	installed, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	if bytes.Equal(installed, Bundle) {
		return false, nil
	}
	if err := writeAtomic(path, Bundle); err != nil {
		return false, err
	}
	return true, nil
}

// writeAtomic writes to a temp file and renames it over path, so osquery never reads a partial bundle.
func writeAtomic(path string, data []byte) error {
	// Same mode fleetctl package uses; the bundle holds only public CA certificates.
	return atomicfile.Write(path, data, 0o644)
}
