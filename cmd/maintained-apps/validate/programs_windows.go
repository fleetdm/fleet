package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// installedPrograms lists the .exe files on disk by lowercase path.
type installedPrograms struct {
	executables map[string]executable
	// rootDirs are the folders at the root of the system drive. Runner images keep large
	// toolchains there, so only folders that an installer adds are searched.
	rootDirs map[string]struct{}
}

type executable struct {
	path    string
	size    int64
	modTime time.Time
}

// Folders that hold installers and temporary files, not installed apps.
var skippedProgramDirs = []string{"temp", "package cache", "go-build", "$recycle.bin"}

func listPrograms(ctx context.Context, logger *slog.Logger) installedPrograms {
	return listProgramsSince(ctx, logger, nil)
}

func listProgramsSince(ctx context.Context, logger *slog.Logger, before *installedPrograms) installedPrograms {
	start := time.Now()
	programs := installedPrograms{executables: map[string]executable{}, rootDirs: map[string]struct{}{}}

	var dirs []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramData", "LOCALAPPDATA", "APPDATA"} {
		if dir := os.Getenv(env); dir != "" {
			dirs = append(dirs, dir)
		}
	}
	systemDrive := os.Getenv("SystemDrive") + `\`
	entries, err := os.ReadDir(systemDrive)
	if err != nil {
		logger.WarnContext(ctx, fmt.Sprintf("Listing %s: %v", systemDrive, err))
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		programs.rootDirs[entry.Name()] = struct{}{}
		if before != nil {
			if _, existed := before.rootDirs[entry.Name()]; !existed {
				dirs = append(dirs, systemDrive+entry.Name())
			}
		}
	}

	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				logger.DebugContext(ctx, fmt.Sprintf("Listing programs: %v", err))
				return nil
			}
			if entry.IsDir() {
				if slices.Contains(skippedProgramDirs, strings.ToLower(entry.Name())) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(path), ".exe") {
				return nil
			}
			exe := executable{path: path}
			if info, err := entry.Info(); err == nil {
				exe.size, exe.modTime = info.Size(), info.ModTime()
			}
			programs.executables[strings.ToLower(path)] = exe
			return nil
		})
	}
	logger.DebugContext(ctx, fmt.Sprintf("Listed %d programs in %s", len(programs.executables), time.Since(start).Round(time.Millisecond)))
	return programs
}

// checkOpenProcesses compares the open query, and the paths that the install script closes
// and reopens, with the programs that were added or replaced since before.
func checkOpenProcesses(ctx context.Context, logger *slog.Logger, openQuery, installScript string, before installedPrograms) error {
	added := map[string]string{}
	for key, exe := range listProgramsSince(ctx, logger, &before).executables {
		if old, existed := before.executables[key]; !existed || old != exe {
			added[key] = exe.path
		}
	}
	var executables []string
	for _, path := range added {
		executables = append(executables, path)
	}
	slices.Sort(executables)
	var existing []string
	for _, exe := range before.executables {
		existing = append(existing, exe.path)
	}

	targets, err := startMenuTargets(ctx)
	if err != nil {
		return fmt.Errorf("reading Start menu shortcuts: %w", err)
	}
	targets = append(targets, msixTargets(ctx, logger, executables)...)
	var opened []string
	for _, target := range targets {
		// Other apps on the runner have shortcuts too.
		if path, ok := added[strings.ToLower(target)]; ok && !slices.Contains(opened, path) {
			opened = append(opened, path)
		}
	}
	slices.Sort(opened)

	logger.DebugContext(ctx, "Programs the installer added", "executables", executables, "start_menu", opened)
	return errors.Join(
		checkOpenQuery(ctx, logger, openQuery, executables, existing, opened),
		checkCloseAndReopenPaths(ctx, logger, openQuery, installScript, executables, opened),
	)
}

// TargetPath of an advertised MSI shortcut is an icon in C:\Windows\Installer, so ask
// Windows Installer for the program instead.
const startMenuTargetsScript = `
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$shell = New-Object -ComObject WScript.Shell
$msi = New-Object -ComObject WindowsInstaller.Installer
function Get-MsiProperty($Object, $Name, $Arguments) {
    $Object.GetType().InvokeMember($Name, 'GetProperty', $null, $Object, $Arguments)
}
$dirs = @([Environment]::GetFolderPath('CommonPrograms'), [Environment]::GetFolderPath('Programs')) | Where-Object { $_ }
$targets = @(Get-ChildItem $dirs -Recurse -Filter *.lnk -ErrorAction SilentlyContinue | ForEach-Object {
    $target = $null
    try {
        $advertised = Get-MsiProperty $msi 'ShortcutTarget' @($_.FullName)
        $product = Get-MsiProperty $advertised 'StringData' @(1)
        $component = Get-MsiProperty $advertised 'StringData' @(3)
        $target = Get-MsiProperty $msi 'ComponentPath' @($product, $component)
    } catch { }
    if (-not $target) { $target = $shell.CreateShortcut($_.FullName).TargetPath }
    if ($target) { $target }
})
ConvertTo-Json -InputObject $targets -Compress
`

// startMenuTargets returns the program that each Start menu shortcut opens.
func startMenuTargets(ctx context.Context) ([]string, error) {
	execTimeout, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	output, err := exec.CommandContext(execTimeout, "powershell", "-NoProfile", "-NonInteractive", "-Command", startMenuTargetsScript).Output()
	if err != nil {
		return nil, err
	}
	var targets []string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(output), "\ufeff")), &targets); err != nil {
		return nil, fmt.Errorf("parsing %q: %w", output, err)
	}
	return targets, nil
}

// msixTargets returns the programs that the Start menu opens for MSIX packages, which have
// no shortcut files.
func msixTargets(ctx context.Context, logger *slog.Logger, executables []string) []string {
	windowsApps := filepath.Join(os.Getenv("ProgramFiles"), "WindowsApps") + `\`
	var targets, seen []string
	for _, path := range executables {
		rest, ok := strings.CutPrefix(path, windowsApps)
		if !ok {
			continue
		}
		pkg, _, _ := strings.Cut(rest, `\`)
		if slices.Contains(seen, pkg) {
			continue
		}
		seen = append(seen, pkg)

		contents, err := os.ReadFile(windowsApps + pkg + `\AppxManifest.xml`)
		if err != nil {
			logger.WarnContext(ctx, fmt.Sprintf("Reading MSIX manifest: %v", err))
			continue
		}
		var manifest struct {
			Applications []struct {
				Executable     string `xml:"Executable,attr"`
				VisualElements struct {
					AppListEntry string `xml:"AppListEntry,attr"`
				} `xml:"VisualElements"`
			} `xml:"Applications>Application"`
		}
		if err := xml.Unmarshal(contents, &manifest); err != nil {
			logger.WarnContext(ctx, fmt.Sprintf("Parsing MSIX manifest of %s: %v", pkg, err))
			continue
		}
		for _, app := range manifest.Applications {
			if app.Executable != "" && app.VisualElements.AppListEntry != "none" {
				targets = append(targets, filepath.Join(windowsApps+pkg, app.Executable))
			}
		}
	}
	return targets
}
