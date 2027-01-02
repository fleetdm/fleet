//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/ee/maintained-apps/systemextensions"
	"github.com/micromdm/plist"
)

// checkSystemExtensions returns an error when the system extensions in the
// installed app don't match its profile in docs/solutions, which admins deploy
// from the app's page on fleetdm.com.
func checkSystemExtensions(ctx context.Context, appLogger *slog.Logger, ac *AppCommander, appPaths []string) error {
	// appPaths can be entries that the install removed.
	appPaths = slices.DeleteFunc(slices.Clone(appPaths), func(appPath string) bool {
		_, err := os.Stat(appPath)
		return errors.Is(err, fs.ErrNotExist)
	})
	if len(appPaths) == 0 {
		appLogger.WarnContext(ctx, "No new app to check for system extensions")
		return nil
	}

	// macOS only loads the extensions of apps in /Applications, so there's no
	// need to look anywhere else.
	var extensions []systemextensions.Extension
	for _, appPath := range appPaths {
		found, err := findSystemExtensions(ctx, appPath)
		if err != nil {
			return fmt.Errorf("looking for system extensions in %s: %w", appPath, err)
		}
		extensions = append(extensions, found...)
	}
	for _, ext := range extensions {
		appLogger.InfoContext(ctx, fmt.Sprintf("Found system extension: %s, team ID: %s, types: %v", ext.BundleID, ext.TeamID, ext.Types))
	}
	installed := systemextensions.NewPolicy(extensions)

	profilePath := systemextensions.ProfilePath(ac.Slug)
	profile, err := os.ReadFile(profilePath)
	hasProfile := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading system extension profile: %w", err)
	}

	switch {
	case !hasProfile && installed.Empty():
		return nil
	case installed.Empty():
		return fmt.Errorf("the app no longer ships a system extension: delete %s", profilePath)
	case hasProfile:
		published, err := systemextensions.Parse(profile)
		if err != nil {
			return fmt.Errorf("%s: %w", profilePath, err)
		}
		if published.Equal(installed) {
			appLogger.InfoContext(ctx, "System extension profile check passed")
			return nil
		}
	}

	expected, err := systemextensions.Render(ac.Name, ac.Slug, installed)
	if err != nil {
		return fmt.Errorf("rendering system extension profile: %w", err)
	}
	// Printed instead of logged, because the logger escapes line breaks.
	fmt.Fprintf(os.Stderr, "Expected contents of %s:\n\n%s\n", profilePath, expected)
	return fmt.Errorf("the app's system extensions don't match %s: replace its contents with the profile printed above", profilePath)
}

func findSystemExtensions(ctx context.Context, root string) ([]systemextensions.Extension, error) {
	var extensions []systemextensions.Extension
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			// An app's own updater can replace files during the walk.
			return nil
		}
		if err != nil {
			return err
		}
		// Jabra Direct ships old driver extensions only in helper apps that
		// remove them.
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "DeactivateSystemExtension") {
			return filepath.SkipDir
		}
		if !entry.IsDir() || !slices.Contains([]string{".systemextension", ".dext"}, filepath.Ext(path)) {
			return nil
		}
		ext, err := readSystemExtension(ctx, path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		extensions = append(extensions, ext)
		return filepath.SkipDir
	})
	return extensions, err
}

func readSystemExtension(ctx context.Context, path string) (systemextensions.Extension, error) {
	var ext systemextensions.Extension

	// A .dext is a flat bundle, with no Contents folder.
	infoPlist, err := os.ReadFile(filepath.Join(path, "Contents", "Info.plist"))
	if errors.Is(err, fs.ErrNotExist) {
		infoPlist, err = os.ReadFile(filepath.Join(path, "Info.plist"))
	}
	if err != nil {
		return ext, err
	}
	var info map[string]any
	if err := plist.Unmarshal(infoPlist, &info); err != nil {
		return ext, fmt.Errorf("parsing Info.plist: %w", err)
	}
	ext.BundleID, _ = info["CFBundleIdentifier"].(string)

	signature, err := exec.CommandContext(ctx, "codesign", "-dv", path).CombinedOutput()
	if err != nil {
		return ext, fmt.Errorf("reading signature: %w: %s", err, strings.TrimSpace(string(signature)))
	}
	for line := range strings.Lines(string(signature)) {
		if teamID, ok := strings.CutPrefix(strings.TrimSpace(line), "TeamIdentifier="); ok && teamID != "not set" {
			ext.TeamID = teamID
		}
	}
	if ext.BundleID == "" || ext.TeamID == "" {
		return ext, errors.New("no bundle identifier or team identifier")
	}

	entitlementsPlist, err := exec.CommandContext(ctx, "codesign", "-d", "--entitlements", "-", "--xml", path).Output()
	if err != nil {
		return ext, fmt.Errorf("reading entitlements: %w", err)
	}
	var entitlements map[string]any
	if len(entitlementsPlist) > 0 {
		if err := plist.Unmarshal(entitlementsPlist, &entitlements); err != nil {
			return ext, fmt.Errorf("parsing entitlements: %w", err)
		}
	}

	ext.Types = systemExtensionTypes(path, info, entitlements)
	return ext, nil
}

func systemExtensionTypes(path string, info, entitlements map[string]any) []string {
	var types []string
	if _, ok := info["NetworkExtension"]; ok {
		types = append(types, systemextensions.TypeNetwork)
	}
	if allowed, _ := entitlements["com.apple.developer.endpoint-security.client"].(bool); allowed {
		types = append(types, systemextensions.TypeEndpointSecurity)
	}
	if allowed, _ := entitlements["com.apple.developer.driverkit"].(bool); allowed || filepath.Ext(path) == ".dext" {
		types = append(types, systemextensions.TypeDriver)
	}
	return types
}
