//go:build darwin || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	openQueryPrefix = "SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM processes WHERE "
	openQuerySuffix = ");"
)

// checkCloseAndReopenPaths logs the close_and_reopen_paths that fit the programs the open
// query looks for. If the app already sets paths, it checks that they match one of them.
func checkCloseAndReopenPaths(ctx context.Context, logger *slog.Logger, openQuery, installScript string, added, startMenuTargets []string) error {
	open, err := openQueryPrograms(ctx, openQuery, added)
	if err != nil {
		return err
	}
	if len(open) == 0 {
		return nil
	}

	paths, notes := closeAndReopenPaths(open, startMenuTargets)
	logger.InfoContext(ctx, "Close and reopen paths", "paths", paths, "notes", strings.Join(notes, "; "))

	shipped := shippedCloseAndReopenPaths(installScript)
	if len(shipped) == 0 || slices.ContainsFunc(open, func(program string) bool {
		return slices.ContainsFunc(shipped, func(path string) bool { return matchesAppPath(path, program) })
	}) {
		return nil
	}
	return fmt.Errorf("close_and_reopen_paths (%s) match none of the programs that the open query looks for (%s), so Fleet wouldn't close and reopen the app",
		strings.Join(shipped, ", "), strings.Join(open, ", "))
}

// Windows keeps shortcuts to MSIX apps' programs here. The programs run from another folder.
const appAliasDir = `\appdata\local\microsoft\windowsapps\`

// openQueryPrograms returns the executables that the open query looks for.
func openQueryPrograms(ctx context.Context, openQuery string, executables []string) ([]string, error) {
	condition, hasPrefix := strings.CutPrefix(strings.TrimSpace(openQuery), openQueryPrefix)
	condition, hasSuffix := strings.CutSuffix(condition, openQuerySuffix)
	if !hasPrefix || !hasSuffix {
		return nil, errors.New("can't tell which programs the open query looks for")
	}

	var programs []string
	for _, table := range standInProcessTables(executables) {
		execTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
		output, err := runOsqueryi(execTimeout, table+"SELECT path FROM processes WHERE "+condition+";")
		cancel()
		if err != nil {
			return nil, fmt.Errorf("listing the programs that the open query looks for: %w", err)
		}
		var rows []struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(output, &rows); err != nil {
			return nil, fmt.Errorf("parsing osquery output %q: %w", output, err)
		}
		for _, row := range rows {
			if !strings.Contains(strings.ToLower(row.Path), appAliasDir) {
				programs = append(programs, row.Path)
			}
		}
	}
	return programs, nil
}

// Folders that every user shares. Fleet installs apps as SYSTEM, which has its own
// %LocalAppData% and %AppData%, so apps in a user's folder have no usable path.
var sharedFolders = []struct{ variable, dir string }{
	{`%ProgramFiles(x86)%\`, `C:\Program Files (x86)\`},
	{`%ProgramFiles%\`, `C:\Program Files\`},
	{`%ProgramData%\`, `C:\ProgramData\`},
}

const (
	usersDir       = `C:\Users\`
	windowsAppsDir = `%ProgramFiles%\WindowsApps\`
)

var pathVersionRegex = regexp.MustCompile(`\d+(\.\d+)+`)

// closeAndReopenPaths turns the programs that the open query looks for into values for
// close_and_reopen_paths. The notes say what to check before using them.
func closeAndReopenPaths(open, startMenuTargets []string) (paths, notes []string) {
	note := func(n string) {
		if !slices.Contains(notes, n) {
			notes = append(notes, n)
		}
	}

	// Reopen what the user opened, not the helpers and extra copies that share its name.
	programs := slices.DeleteFunc(slices.Clone(open), func(program string) bool {
		return !slices.ContainsFunc(startMenuTargets, func(target string) bool { return strings.EqualFold(target, program) })
	})
	if len(programs) == 0 {
		note("not in the Start menu")
		programs = open
	}

	for _, program := range programs {
		if hasFoldPrefix(program, usersDir) {
			note("installed in the user's folder")
			continue
		}
		path := program
		for _, folder := range sharedFolders {
			if hasFoldPrefix(program, folder.dir) {
				path = folder.variable + program[len(folder.dir):]
				break
			}
		}

		folder, file := path[:strings.LastIndex(path, `\`)+1], windowsBaseName(path)
		if pathVersionRegex.MatchString(file) {
			note("version number in the filename")
			continue
		}
		if rest, ok := strings.CutPrefix(folder, windowsAppsDir); ok {
			// The rest of an MSIX folder's name is the version, architecture, and publisher.
			pkg, subfolder, _ := strings.Cut(rest, `\`)
			name, _, _ := strings.Cut(pkg, "_")
			folder = windowsAppsDir + name + `_*\` + subfolder
		} else if pathVersionRegex.MatchString(folder) {
			// Some installers leave the old version's folder in place, so it's what reopens.
			note("version number in a folder name")
			folder = pathVersionRegex.ReplaceAllLiteralString(folder, "*")
		}
		if path = folder + file; !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths, notes
}

// The script that closes and reopens the app starts with its paths, in single quotes.
var (
	shippedPathsRegex = regexp.MustCompile(`(?m)^\$appPaths = @\((.*)\) \| ForEach-Object`)
	quotedPathRegex   = regexp.MustCompile(`'((?:[^']|'')*)'`)
)

func shippedCloseAndReopenPaths(installScript string) []string {
	list := shippedPathsRegex.FindStringSubmatch(installScript)
	if list == nil {
		return nil
	}
	var paths []string
	for _, quoted := range quotedPathRegex.FindAllStringSubmatch(list[1], -1) {
		paths = append(paths, strings.ReplaceAll(quoted[1], "''", "'"))
	}
	return paths
}

// matchesAppPath matches a program the way the script does, with PowerShell's -like.
func matchesAppPath(path, program string) bool {
	for _, folder := range sharedFolders {
		if hasFoldPrefix(path, folder.variable) {
			path = folder.dir + path[len(folder.variable):]
			break
		}
	}
	pattern := strings.ReplaceAll(regexp.QuoteMeta(path), `\*`, ".*")
	return regexp.MustCompile("(?is)^" + pattern + "$").MatchString(program)
}

func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
