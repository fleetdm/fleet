// Package paths resolves common per-OS application-data roots derived from a
// given home directory.
//
// Deriving roots FROM the home dir (rather than from environment variables) is
// deliberate: when scanning other users' homes as root we cannot read their
// %APPDATA%/$XDG_* environment, so we reconstruct the conventional locations.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

// Roots holds resolved application-data roots for one home directory. Fields
// that don't apply to the current OS are left empty.
type Roots struct {
	Home          string // the home directory itself
	AppData       string // Windows %APPDATA% (Roaming)
	LocalAppData  string // Windows %LOCALAPPDATA% (Local)
	MacAppSupport string // macOS ~/Library/Application Support
	XDGConfig     string // ~/.config
	XDGData       string // ~/.local/share
}

// For builds the Roots for a single home directory.
func For(home string) Roots {
	r := Roots{
		Home:      home,
		XDGConfig: filepath.Join(home, ".config"),
		XDGData:   filepath.Join(home, ".local", "share"),
	}
	switch runtime.GOOS {
	case "windows":
		r.AppData = filepath.Join(home, "AppData", "Roaming")
		r.LocalAppData = filepath.Join(home, "AppData", "Local")
	case "darwin":
		r.MacAppSupport = filepath.Join(home, "Library", "Application Support")
	}
	return r
}

// WindowsDir returns a machine-wide Windows directory from its environment
// variable, falling back to its conventional name on the system drive.
func WindowsDir(env, fallback string) string {
	if d := os.Getenv(env); d != "" {
		return d
	}
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	return filepath.Join(drive+`\`, fallback)
}

// MachineNodeDir returns %ProgramFiles%\nodejs, or "" when that path is a link.
// nvm-windows makes it a link into one user's profile, and that user's tools
// must not be reported, or hashed as SYSTEM, for every account. The per-user
// nvm directories already cover them.
func MachineNodeDir() string {
	d := filepath.Join(WindowsDir("ProgramFiles", "Program Files"), "nodejs")
	if isLink(d) {
		return ""
	}
	return d
}

// isLink reports whether p is a symlink or a Windows junction.
func isLink(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	return fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0
}

// NodeModulesDirs returns the global node_modules directories that may hold
// npm-installed tools for this home: per-user npm and bun prefixes, every
// version a Node version manager (nvm, nvm-windows, fnm) installed, and the
// system-wide prefixes. Directories are not checked for existence.
func NodeModulesDirs(home string) []string {
	return nodeModulesDirsFor(runtime.GOOS, home)
}

// maxNodeVersions bounds the Node versions read per version manager.
const maxNodeVersions = 32

func nodeModulesDirsFor(goos, home string) []string {
	dirs := []string{
		filepath.Join(home, ".npm-global", "lib", "node_modules"),
		filepath.Join(home, ".bun", "install", "global", "node_modules"),
	}
	// One directory per installed Node version.
	var versioned []string
	switch goos {
	case "windows":
		dirs = append(dirs, filepath.Join(home, "AppData", "Roaming", "npm", "node_modules"))
		if d := MachineNodeDir(); d != "" {
			dirs = append(dirs, filepath.Join(d, "node_modules"))
		}
		versioned = []string{
			filepath.Join(home, "AppData", "Roaming", "nvm", "*", "node_modules"),
			filepath.Join(home, "AppData", "Local", "nvm", "*", "node_modules"),
			filepath.Join(home, "AppData", "Roaming", "fnm", "node-versions", "*", "installation", "node_modules"),
		}
	default:
		dirs = append(dirs, "/usr/local/lib/node_modules", "/opt/homebrew/lib/node_modules", "/usr/lib/node_modules")
		versioned = []string{
			filepath.Join(home, ".nvm", "versions", "node", "*", "lib", "node_modules"),
			filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "lib", "node_modules"),
			filepath.Join(home, ".fnm", "node-versions", "*", "installation", "lib", "node_modules"),
			filepath.Join(home, "Library", "Application Support", "fnm", "node-versions", "*", "installation", "lib", "node_modules"),
		}
	}
	for _, pattern := range versioned {
		matches, _ := filepath.Glob(pattern)
		// The version directories are the user's to create, and every npm
		// agent is probed in each one.
		dirs = append(dirs, matches[:min(len(matches), maxNodeVersions)]...)
	}
	return dirs
}
