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

var errOpenQueryNoMatch = errors.New("the open query doesn't match any program the installer added, so Fleet would treat the app as closed while it's open")

const openQueryFixHint = "Set open_process_names in the app's winget input to the process that runs while the app is open. It's usually the program that the Start menu opens, but some launchers start another program and exit."

// maxStandInTableLength keeps the osqueryi command under Windows' 32,767 character limit.
const maxStandInTableLength = 15_000

var uninstallerRegex = regexp.MustCompile(`(?i)^unins`)

// checkOpenQuery checks that a Windows manifest's open query would notice the app running.
// added are the programs the installer added or replaced, existing are the ones that were
// there before, and startMenuTargets are the added ones that the Start menu opens.
func checkOpenQuery(ctx context.Context, logger *slog.Logger, openQuery string, added, existing, startMenuTargets []string) error {
	if strings.TrimSpace(openQuery) == "" {
		return errors.New("manifest has no open query")
	}
	if len(added) == 0 {
		return errors.New("not checked, because the installer didn't add any programs")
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
		// An installer keeps files that are already up to date, so the app's own program
		// might not count as added on a runner image that ships with the app.
		wasInstalled, err := openQueryMatches(ctx, openQuery, existing)
		if err != nil {
			return err
		}
		if wasInstalled {
			return fmt.Errorf("not checked, because the open query matches a program that was there before the install: %s", openQuery)
		}
		return fmt.Errorf("%w: the Start menu opens %s: %s", errOpenQueryNoMatch, strings.Join(opened, ", "), openQuery)
	}

	if len(opened) > 0 {
		matches, err := openQueryMatches(ctx, openQuery, opened)
		if err != nil {
			return err
		}
		if !matches {
			return fmt.Errorf("the open query matches a program the installer added, but not one the Start menu opens (%s): %s", strings.Join(opened, ", "), openQuery)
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
