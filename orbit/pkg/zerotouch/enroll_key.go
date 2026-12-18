package zerotouch

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/fleetdm/fleet/v4/orbit/pkg/platform"
)

// EnrollKeyFileName is the file in fleetd's root directory that holds this install's zero-touch enroll key.
const EnrollKeyFileName = "secret-windows-zero-touch-enroll-key.txt"

// EnrollKey returns this fleetd install's zero-touch enroll key, creating it in rootDir when create is set and there's none. It's on
// disk before fleetd sends it, so an install that never got Fleet's response to its enrollment can enroll again with it.
func EnrollKey(rootDir string, create bool) (string, error) {
	path := filepath.Join(rootDir, EnrollKeyFileName)
	b, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(b)) > 0:
		return string(bytes.TrimSpace(b)), nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("read zero-touch enroll key: %w", err)
	case !create:
		return "", nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate zero-touch enroll key: %w", err)
	}
	key := base64.RawURLEncoding.EncodeToString(raw)
	if err := writeEnrollKey(path, key); err != nil {
		return "", err
	}
	return key, nil
}

// writeEnrollKey writes the key atomically, so a restart never leaves a partial key behind. The temporary file is restricted
// before the key is written and, on Windows, open exclusively until then, so no other process can read it.
func writeEnrollKey(path, key string) error {
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("name zero-touch enroll key file: %w", err)
	}
	tmpPath := path + "." + hex.EncodeToString(suffix) + ".tmp"
	tmp, err := platform.CreateRestrictedFile(tmpPath)
	if err != nil {
		return fmt.Errorf("create zero-touch enroll key file: %w", err)
	}
	defer os.Remove(tmpPath) // fails harmlessly once renamed
	if _, err := tmp.WriteString(key); err != nil {
		tmp.Close()
		return fmt.Errorf("write zero-touch enroll key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync zero-touch enroll key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close zero-touch enroll key file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("save zero-touch enroll key file: %w", err)
	}
	return nil
}
