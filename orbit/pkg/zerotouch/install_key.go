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
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/platform"
	"github.com/rs/zerolog/log"
)

// InstallKeyFileName is the file in fleetd's root directory that holds this install's zero-touch install key.
const InstallKeyFileName = "secret-windows-zero-touch-install-key.txt"

// InstallKey returns this fleetd install's zero-touch install key, creating it in rootDir when create is set and there's none. It's on
// disk before fleetd sends it, so an install that never got Fleet's response to its enrollment can enroll again with it.
func InstallKey(rootDir string, create bool) (string, error) {
	path := filepath.Join(rootDir, InstallKeyFileName)
	b, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(b)) > 0:
		return string(bytes.TrimSpace(b)), nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("read zero-touch install key: %w", err)
	case !create:
		return "", nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate zero-touch install key: %w", err)
	}
	key := base64.RawURLEncoding.EncodeToString(raw)
	if err := writeInstallKey(path, key); err != nil {
		return "", err
	}
	return key, nil
}

// InstallKeyWhenSaved calls InstallKey until the key is on disk, so the install can enroll again if Fleet's response is lost. Only an
// install that hasn't enrolled yet waits. After maxWait it returns the last error, so a failure that doesn't clear still lets the
// device enroll. It returns ErrStopped once stop is closed.
func InstallKeyWhenSaved(rootDir string, retryInterval, maxWait time.Duration, stop <-chan struct{}) (string, error) {
	// orbit enrolls again over an empty node key file, so only a saved node key skips the wait.
	nodeKey, err := os.ReadFile(filepath.Join(rootDir, constant.OrbitNodeKeyFileName))
	if err == nil && len(bytes.TrimSpace(nodeKey)) > 0 {
		key, err := InstallKey(rootDir, true)
		if stopped(stop) {
			return "", ErrStopped
		}
		return key, err
	}
	waitEnded := time.After(maxWait)
	for failures := 0; ; failures++ {
		key, err := InstallKey(rootDir, true)
		if err == nil {
			if failures > 0 {
				log.Info().Int("failed_attempts", failures).Msg("windows zero-touch: install key saved after retries")
			}
			if stopped(stop) {
				return "", ErrStopped
			}
			return key, nil
		}
		if failures == 0 {
			log.Error().Err(err).Dur("retry_interval", retryInterval).Dur("max_wait", maxWait).Msg("windows zero-touch: " +
				"waiting to enroll until the install key is saved")
		}
		select {
		case <-stop:
			return "", ErrStopped
		case <-waitEnded:
			// select picks either case when both are ready.
			if stopped(stop) {
				return "", ErrStopped
			}
			return "", err
		case <-time.After(retryInterval):
		}
	}
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// writeInstallKey writes the key atomically, so a restart never leaves a partial key behind. The temporary file is restricted
// before the key is written and, on Windows, open exclusively until then, so no other process can read it.
func writeInstallKey(path, key string) error {
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("name zero-touch install key file: %w", err)
	}
	tmpPath := path + "." + hex.EncodeToString(suffix) + ".tmp"
	// Fails harmlessly once renamed. Registered first: on Windows a failed create can leave the file behind.
	defer os.Remove(tmpPath)
	tmp, err := platform.CreateRestrictedFile(tmpPath)
	if err != nil {
		return fmt.Errorf("create zero-touch install key file: %w", err)
	}
	if _, err := tmp.WriteString(key); err != nil {
		tmp.Close()
		return fmt.Errorf("write zero-touch install key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync zero-touch install key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close zero-touch install key file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("save zero-touch install key file: %w", err)
	}
	return nil
}
