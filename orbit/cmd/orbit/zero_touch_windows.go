//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/update"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch"
	"github.com/rs/zerolog/log"
)

// decideWindowsZeroTouch reports whether Windows zero-touch setup runs on this device. Errors are logged: without the
// decision fleetd behaves as a regular install.
func decideWindowsZeroTouch(rootDir string, requested bool) bool {
	active, err := zerotouch.Decide(rootDir, requested, &zerotouch.WindowsSystem{RootDir: rootDir})
	if err != nil {
		log.Error().Err(err).Msg("decide windows zero-touch")
		return false
	}
	return active
}

// startWindowsZeroTouch starts zero-touch setup and registers it for the orbit config. The sign-in screen components come
// from their TUF target, which zero-touch packages also bundle, so they're there before the device is online.
func startWindowsZeroTouch(rootDir, fleetURL string, client zerotouch.Client, updateRunner *update.Runner,
	registerReceiver func(*zerotouch.Runner), setupPageURL func() (string, error), restart func(reason string),
	disableSetupExperience, updateChecked, devMode bool,
) error {
	target := update.WindowsSignInTarget
	if runtime.GOARCH == "arm64" {
		target = update.WindowsSignInArm64Target
	}
	targetPath, _, componentsDir := update.LocalTargetPaths(rootDir, update.WindowsSignInTargetName, target)

	orbitPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("get fleetd path: %w", err)
	}
	fleetURL = strings.TrimRight(fleetURL, "/")
	sys := &zerotouch.WindowsSystem{
		RootDir:   rootDir,
		OrbitPath: orbitPath,
		ComponentsDir: func() (string, error) {
			if _, err := os.Stat(componentsDir); err != nil {
				return "", err
			}
			return componentsDir, nil
		},
		// The view loads Fleet's frontend once during Windows setup, so it's cached at the sign-in screen.
		PrewarmURL: fleetURL + "/login",
	}
	var checkForUpdates func() (bool, error)
	if updateRunner != nil {
		checkForUpdates = func() (bool, error) {
			updated, err := updateRunner.UpdateAction()
			// As at fleetd's start: dev mode doesn't restart for an update.
			return updated && !devMode, err
		}
	}
	r, err := zerotouch.NewRunner(zerotouch.Options{
		RootDir:       rootDir,
		FleetURL:      fleetURL,
		ComponentsDir: sys.ComponentsDir,
		SetupPageURL:  setupPageURL,
		Restart:       restart,

		DisableSetupExperience: disableSetupExperience,
		CheckForUpdates:        checkForUpdates,
		UpdateChecked:          updateChecked,
		RemoveDownloadedComponents: func() error {
			if updateRunner != nil {
				updateRunner.RemoveRunnerOptTarget(update.WindowsSignInTargetName)
			}
			// The target's path is bin/<target>/<platform>/<channel>/<file>.
			dir := filepath.Dir(filepath.Dir(filepath.Dir(targetPath)))
			if filepath.Base(dir) != update.WindowsSignInTargetName {
				return fmt.Errorf("unexpected sign-in components directory %s", dir)
			}
			return os.RemoveAll(dir)
		},
	}, client, sys)
	if err != nil {
		return err
	}
	if r == nil {
		return nil
	}
	// Only while setup needs them: they're removed once the sign-in screen is done with them.
	if updateRunner != nil && r.ComponentsNeeded() && !updateRunner.HasRunnerOptTarget(update.WindowsSignInTargetName) {
		updateRunner.AddRunnerOptTarget(update.WindowsSignInTargetName)
		updateRunner.SetTargetInfo(update.WindowsSignInTargetName, target)
		if err := updateRunner.StoreLocalHash(update.WindowsSignInTargetName); err != nil {
			log.Info().Err(err).Msg("windows zero-touch: sign-in components not downloaded yet")
		}
	}
	if updateRunner != nil {
		updateRunner.SetHold(r.HoldsUpdates)
	}
	registerReceiver(r)
	r.Start()
	return nil
}
