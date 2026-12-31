//go:build darwin || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

var (
	errOpenQueryNoMatch    = errors.New("the open query doesn't match any program the installer added, so Fleet would treat the app as closed while it's open")
	errOpenQueryNotOpened  = errors.New("the open query matches a program the installer added, but not one the Start menu opens")
	errOpenQueryNotChecked = errors.New("not checked")
)

const openQueryFixHint = "Set open_process_names in the app's winget input to the process that runs while the app is open. It's usually the program that the Start menu opens. If the query is already right, because a launcher starts another program and exits, add the app to openQueryExceptions."

// openQueryExceptions are the apps whose open query is meant to differ from what the check
// expects, with the one error that is expected. Any other error still fails the app.
var openQueryExceptions = map[string]error{
	// Remote access hosts that run all the time. Matching them would hold back every update.
	"splashtop-streamer/windows": errOpenQueryNoMatch,
	"teamviewer-host/windows":    errOpenQueryNoMatch,
	"vnc-server/windows":         errOpenQueryNoMatch,
	// Unpacks its program the first time it's opened.
	"synology-drive-client/windows": errOpenQueryNoMatch,

	// The Start menu opens a launcher that starts the program in the query.
	"blender/windows":           errOpenQueryNotOpened,
	"blender-arm64/windows":     errOpenQueryNotOpened,
	"google-ads-editor/windows": errOpenQueryNotOpened,
	"preform/windows":           errOpenQueryNotOpened,
	"protonvpn/windows":         errOpenQueryNotOpened,
	// The Start menu opens a program that stays running in the background, so the query looks
	// for the app's windows instead.
	"citrix-workspace/windows":      errOpenQueryNotOpened,
	"citrix-workspace-ltsr/windows": errOpenQueryNotOpened,
	"druva-insync/windows":          errOpenQueryNotOpened,
	// A command-line tool. The Start menu only opens its shells and Git GUI.
	"git/windows":       errOpenQueryNotOpened,
	"git-arm64/windows": errOpenQueryNotOpened,
}

func isOpenQueryException(slug string, err error) bool {
	expected, ok := openQueryExceptions[slug]
	return ok && errors.Is(err, expected)
}

// reportOpenQuery logs the result of the open query check and returns whether it fails the
// app or only warns.
func reportOpenQuery(ctx context.Context, logger *slog.Logger, slug string, err error) (failed, warned bool) {
	switch {
	case err == nil:
		return false, false
	case isOpenQueryException(slug, err):
		logger.InfoContext(ctx, fmt.Sprintf("Open query check: expected for this app: %v", err))
		return false, false
	case errors.Is(err, errOpenQueryNotChecked):
		logger.WarnContext(ctx, fmt.Sprintf("Open query check: %v", err))
		return false, true
	}
	logger.ErrorContext(ctx, fmt.Sprintf("Open query check failed: %v", err))
	if errors.Is(err, errOpenQueryNoMatch) || errors.Is(err, errOpenQueryNotOpened) {
		logger.ErrorContext(ctx, openQueryFixHint)
	}
	return true, false
}

// maxStandInTableLength keeps the osqueryi command under Windows' 32,767 character limit.
const maxStandInTableLength = 15_000

// unrelatedProgram always runs on Windows and isn't part of any app.
const unrelatedProgram = `C:\Windows\explorer.exe`

var uninstallerRegex = regexp.MustCompile(`(?i)^unins`)

// checkOpenQuery checks that a Windows manifest's open query would notice the app running.
// added are the programs the installer added or replaced, and startMenuTargets are the ones
// among them that the Start menu opens.
func checkOpenQuery(ctx context.Context, logger *slog.Logger, openQuery string, added, startMenuTargets []string) error {
	if strings.TrimSpace(openQuery) == "" {
		return errors.New("manifest has no open query")
	}
	alwaysOpen, err := openQueryMatches(ctx, openQuery, []string{unrelatedProgram})
	if err != nil {
		return err
	}
	if alwaysOpen {
		return fmt.Errorf("the open query treats the app as open when only %s runs, so Fleet would never update it: %s", unrelatedProgram, openQuery)
	}
	if len(added) == 0 {
		return fmt.Errorf("%w, because the installer didn't add any programs", errOpenQueryNotChecked)
	}

	var opened []string
	for _, target := range startMenuTargets {
		if !uninstallerRegex.MatchString(windowsBaseName(target)) {
			opened = append(opened, target)
		}
	}

	matches, err := openQueryMatches(ctx, openQuery, added)
	if err != nil {
		return err
	}
	if !matches {
		if len(opened) == 0 {
			// Command-line tools, drivers, and runtimes have nothing to detect.
			logger.InfoContext(ctx, fmt.Sprintf("Open query matches none of the %d programs the installer added, and the app isn't in the Start menu: %s", len(added), openQuery))
			return nil
		}
		return fmt.Errorf("%w: the Start menu opens %s: %s", errOpenQueryNoMatch, strings.Join(opened, ", "), openQuery)
	}

	if len(opened) > 0 {
		matches, err := openQueryMatches(ctx, openQuery, opened)
		if err != nil {
			return err
		}
		if !matches {
			return fmt.Errorf("%w (%s): %s", errOpenQueryNotOpened, strings.Join(opened, ", "), openQuery)
		}
	}
	logger.InfoContext(ctx, "Open query check passed")
	return nil
}

// openQueryMatches reports whether the open query would find any of the executables
// running. It runs the query as shipped, with a stand-in for osquery's processes table.
func openQueryMatches(ctx context.Context, openQuery string, executables []string) (bool, error) {
	for _, table := range standInProcessTables(executables) {
		execTimeout, cancel := context.WithTimeout(ctx, 30*time.Second)
		output, err := runOsqueryi(execTimeout, table+openQuery)
		cancel()
		if err != nil {
			return false, fmt.Errorf("executing open query: %w", err)
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(output, &rows); err != nil {
			return false, fmt.Errorf("parsing open query output %q: %w", output, err)
		}
		// The query returns a row only when no matching process runs.
		if len(rows) == 0 {
			return true, nil
		}
	}
	return false, nil
}

// standInProcessTables returns WITH clauses that replace osquery's processes table with one
// that has a row for each executable, split to fit the command line.
func standInProcessTables(executables []string) []string {
	var tables, rows []string
	length := 0
	flush := func() {
		if len(rows) > 0 {
			tables = append(tables, "WITH processes(name, path, cmdline) AS (VALUES "+strings.Join(rows, ",")+") ")
			rows, length = nil, 0
		}
	}
	for _, exe := range executables {
		path := strings.ReplaceAll(exe, "'", "''")
		row := fmt.Sprintf(`('%s','%s','')`, windowsBaseName(path), path)
		if length+len(row) > maxStandInTableLength {
			flush()
		}
		rows = append(rows, row)
		length += len(row) + 1
	}
	flush()
	return tables
}

// windowsBaseName is filepath.Base for Windows paths on any OS.
func windowsBaseName(path string) string {
	return path[strings.LastIndex(path, `\`)+1:]
}
