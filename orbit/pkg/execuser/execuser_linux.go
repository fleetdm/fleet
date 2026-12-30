package execuser

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	userpkg "github.com/fleetdm/fleet/v4/orbit/pkg/user"
	"github.com/rs/zerolog/log"
)

// NixOS keeps the setuid sudo outside the store, in a directory that is not on
// the minimal PATH systemd gives services, so it is resolved by its fixed path.
var (
	nixosMarkerFile = "/etc/NIXOS"
	nixosSudoPath   = "/run/wrappers/bin/sudo"
)

func sudoCommand() string {
	if _, err := os.Stat(nixosMarkerFile); err != nil {
		return "sudo"
	}
	if _, err := os.Stat(nixosSudoPath); err != nil {
		return "sudo"
	}
	return nixosSudoPath
}

// base command to setup an exec.Cmd using `runuser`
func baserun(path string, opts eopts) (cmd *exec.Cmd, err error) {
	if opts.user == "" {
		return nil, errors.New("missing user")
	}

	args, env, err := getConfigForCommand(opts.user, path, opts.xdgSessionEnv)
	if err != nil {
		return nil, fmt.Errorf("get args: %w", err)
	}

	for _, nv := range opts.env {
		env = append(env, fmt.Sprintf("%s=%s", nv[0], nv[1]))
	}

	// Hold any command line arguments to pass to the command.
	cmdArgs := make([]string, 0, len(opts.args)*2)
	if len(opts.args) > 0 {
		for _, arg := range opts.args {
			cmdArgs = append(cmdArgs, arg[0])
			if arg[1] != "" {
				cmdArgs = append(cmdArgs, arg[1])
			}
		}
	}

	// Run `env` to setup the environment.
	args = append(args, "env")
	args = append(args, env...)
	// Pass the command and its arguments.
	args = append(args, path)
	args = append(args, cmdArgs...)

	// Use sudo to run the command as the login user.
	args = append([]string{sudoCommand()}, args...)

	// If a timeout is set, prefix the command with "timeout".
	if opts.timeout > 0 {
		args = append([]string{"timeout", fmt.Sprintf("%ds", int(opts.timeout.Seconds()))}, args...)
	}

	cmd = exec.Command(args[0], args[1:]...) // #nosec G204
	return
}

// run a command, passing its output to stdout and stderr.
func run(path string, opts eopts) (lastLogs string, err error) {
	cmd, err := baserun(path, opts)
	if err != nil {
		return "", err
	}

	cmd.Stderr = os.Stderr
	cmd.Stdout = os.Stdout
	log.Info().Str("program", path).Str("user", opts.user).Msg("running command")

	if err := start(cmd, opts.startupWait); err != nil {
		return "", fmt.Errorf("open path %q: %w", path, err)
	}
	return "", nil
}

// start starts cmd. If startupWait is set, it returns an error if cmd exits with a failure within that time.
func start(cmd *exec.Cmd, startupWait time.Duration) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap the child process in a background goroutine. Orbit runs as root and
	// only calls Start here (it monitors the desktop process separately, so this
	// function must return after starting it). Without a corresponding Wait, every
	// `sudo`/`timeout` child that exits becomes a zombie. When the desktop fails to
	// start and Orbit respawns it in a loop, these zombies accumulate by the
	// thousands. See https://github.com/fleetdm/fleet/issues/41796.
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		if err != nil {
			log.Debug().Err(err).Msg("run cmd wait")
		}
		exited <- err
	}()
	if startupWait <= 0 {
		return nil
	}
	select {
	case err := <-exited:
		return err
	case <-time.After(startupWait):
		return nil
	}
}

// bracketScript runs the command named by the first positional parameter, with its
// stdout and exit status bracketed by markers.
//
// The command runs under the login user's shell (see getConfigForCommand), whose
// startup files write to the same stdout (/etc/profile, /etc/profile.d/*,
// ~/.profile, ~/.bash_logout). Without the markers that output is indistinguishable
// from the command's own, and prepending it to a passphrase silently corrupts it.
//
// The status travels in the closing marker because the process status is the
// shell's by then. The script goes over stdin because as an argument it is expanded
// by the login shell on some sudo implementations, leaving the inner shell to run
// that shell's argv[0] instead of the command.
func bracketScript(nonce string) string {
	return fmt.Sprintf(`echo "B-%s"; cmd=$1; shift; "$cmd" "$@"; echo "E-%s:$?"`, nonce, nonce)
}

// newOutputNonce returns a random tag for one invocation's markers, so that no
// startup file can produce output that looks like them.
func newOutputNonce() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate output marker: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// parseBracketedOutput returns the wrapped command's own stdout and exit status,
// discarding whatever the login shell wrote around them.
//
// ok is false when the markers are absent or malformed, meaning the wrapper did not
// run as expected; callers then fall back to the raw output and the process exit
// code, which is no worse than not wrapping at all.
func parseBracketedOutput(b []byte, nonce string) (output []byte, exitCode int, ok bool) {
	// Redundant with the search below, which already fails on empty input, but
	// nilaway needs it to see that the slice further down is guarded.
	if len(b) == 0 {
		return nil, 0, false
	}

	begin := []byte("B-" + nonce + "\n")
	i := bytes.LastIndex(b, begin)
	if i < 0 {
		return nil, 0, false
	}

	out, after, found := bytes.Cut(b[i+len(begin):], []byte("E-"+nonce+":"))
	if !found {
		return nil, 0, false
	}

	// The status is the rest of the marker's line; anything past it was written
	// after the command exited.
	statusLine, _, _ := bytes.Cut(after, []byte("\n"))
	status, err := strconv.Atoi(string(statusLine))
	if err != nil {
		return nil, 0, false
	}

	return out, status, true
}

// runWithOutput runs a command and return its output and exit code.
func runWithOutput(path string, opts eopts) (output []byte, exitCode int, err error) {
	nonce, err := newOutputNonce()
	if err != nil {
		return nil, -1, err
	}

	// The command and its arguments become the inner shell's positional parameters;
	// the script itself arrives on stdin. See bracketScript.
	opts.args = append([][2]string{
		{"-s", ""},
		{path, ""},
	}, opts.args...)

	// baserun logs the program it launches, which is the wrapping shell, so name
	// the actual command here too.
	log.Info().Str("program", path).Msg("running command through a shell wrapper")

	cmd, err := baserun("sh", opts)
	if err != nil {
		return nil, -1, err
	}
	cmd.Stdin = strings.NewReader(bracketScript(nonce))

	output, err = cmd.Output()
	if bracketed, status, ok := parseBracketedOutput(output, nonce); ok {
		if status != 0 {
			return bracketed, status, fmt.Errorf("%q exited with code %d", path, status)
		}
		return bracketed, 0, nil
	}
	log.Debug().Str("path", path).Msg("output markers not found, using raw command output")

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
			return output, exitCode, fmt.Errorf("%q exited with code %d: %w", path, exitCode, err)
		}
		return output, -1, fmt.Errorf("%q error: %w", path, err)
	}

	return output, exitCode, nil
}

func getUserID(user string) (string, error) {
	uid_, err := exec.Command("id", "-u", user).Output()
	if err != nil {
		return "", fmt.Errorf("failed to execute id command for %q: %w", user, err)
	}
	uid := strings.TrimSpace(string(uid_))
	if uid == "" {
		return "", errors.New("failed to get uid")
	}
	return uid, nil
}

func getDisplayVariableForSession(userID string, displaySessionType userpkg.GuiSessionType) string {
	if displaySessionType == userpkg.GuiSessionTypeX11 {
		x11Display, err := getUserX11Display(userID)
		if err != nil {
			log.Error().Err(err).Msg("failed to get X11 display, using default :0")
			// TODO(lucas): Revisit when working on multi-user/multi-session support.
			// Default to display ':0' if user display could not be found.
			// This assumes there's only one desktop session and belongs to the
			// user returned in `getLoginUID'.
			return ":0"
		}
		return x11Display
	}

	waylandDisplay, err := getUserWaylandDisplay(userID)
	if err != nil {
		log.Error().Err(err).Msg("failed to get wayland display, using default wayland-0")
		// TODO(lucas): Revisit when working on multi-user/multi-session support.
		// Default to display 'wayland-0' if user display could not be found.
		// This assumes there's only one desktop session and belongs to the
		// user returned in `getLoginUID'.
		return "wayland-0"
	}
	return waylandDisplay
}

func getConfigForCommand(user string, path string, xdgSessionEnv bool) (args []string, env []string, err error) {
	// Get user ID
	userID, err := getUserID(user)
	if err != nil {
		return nil, nil, fmt.Errorf("get user ID: %w", err)
	}
	log.Info().Str("user", user).Str("id", userID).Msg("attempting to get user session type and display")

	// Get user's display session type.
	userDisplaySession, err := userpkg.GetUserDisplaySessionType(userID)
	if err != nil {
		// Wayland is the default for most distributions,
		// thus we assume wayland if we couldn't determine the session type.
		log.Error().Err(err).Msg("assuming wayland session")
		userDisplaySession = &userpkg.UserDisplaySession{
			Type: userpkg.GuiSessionTypeWayland,
		}
	} else if userDisplaySession.Type == userpkg.GuiSessionTypeTty {
		return nil, nil, fmt.Errorf("user %q (%s) is not running a GUI session", user, userID)
	}

	// Get user's "display" variable for the GUI session.
	display := getDisplayVariableForSession(userID, userDisplaySession.Type)

	log.Info().
		Str("path", path).
		Str("user", user).
		Str("id", userID).
		Str("display", display).
		Str("session_type", userDisplaySession.Type.String()).
		Msg("running sudo")

	// On openSUSE Leap 16+ we drop -i (login shell). With -i, sudo runs the target
	// user's shell as a login shell and passes the rest of the command via
	// `bash --login -c`, which sources /etc/profile and /etc/profile.d/* and
	// shell-escapes the inline command. On Leap 16 that environment indirection
	// causes our `env KEY=val ... fleet-desktop` invocation to lose env vars, so
	// fleet-desktop exits with "missing URL environment ..." and Orbit respawns it
	// in a tight loop. -H sets HOME to the target user; sudo's default env_reset
	// already sets USER/LOGNAME/SHELL.
	//
	// We keep -i on every other supported distribution to preserve the previously
	// QA'd behavior.
	if isOpenSUSELeap16Plus() {
		args = []string{"-n", "-u", user, "-H"}
	} else {
		args = []string{"-n", "-i", "-u", user, "-H"}
	}
	env = make([]string, 0)

	// sudo resets the environment. Without XDG_SESSION_TYPE Chromium-based browsers
	// fall back to X11 on Wayland sessions.
	if xdgSessionEnv {
		env = append(env, "XDG_SESSION_TYPE="+userDisplaySession.Type.String())
	}

	x11Display := display
	if userDisplaySession.Type == userpkg.GuiSessionTypeWayland {
		env = append(env, "WAYLAND_DISPLAY="+display)
		// For xdg-open to work on a Wayland session we still need to set the DISPLAY variable.
		x11Display = ":" + strings.TrimPrefix(display, "wayland-")
	}
	env = append(env, "DISPLAY="+x11Display)

	// X servers (and Xwayland) reject clients without the session's auth cookie
	// ("Authorization required, but no authorization protocol specified"). Display
	// managers such as SDDM and GDM keep it at a random per-login path that sudo's
	// env_reset drops, so it's recovered from the user's own processes.
	if xdgSessionEnv {
		xauthority, err := getUserXAuthority("/proc", userID, x11Display)
		if err != nil {
			log.Debug().Err(err).Str("id", userID).Msg("XAUTHORITY not found, not setting it")
		} else {
			env = append(env, "XAUTHORITY="+xauthority)
		}
	}

	env = append(env,
		// DBUS_SESSION_BUS_ADDRESS sets the location of the user login session bus.
		// Required by the libayatana-appindicator3 library to display a tray icon
		// on the desktop session.
		//
		// This is required for Ubuntu 18, and not required for Ubuntu 21/22
		// (because it's already part of the user).
		fmt.Sprintf("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%s/bus", userID),
		// sudo's env_reset drops XDG_RUNTIME_DIR, and libwayland resolves a relative
		// WAYLAND_DISPLAY against it. On compositors whose socket isn't wayland-0
		// (Hyprland uses wayland-1) GTK and Qt then fall back to an X11 display that
		// doesn't exist, so zenity and kdialog fail with "Failed to open display".
		"XDG_RUNTIME_DIR=/run/user/"+userID,
	)

	return args, env, nil
}

// isOpenSUSELeap16Plus reports whether the host is running openSUSE Leap 16 or
// newer. We scope the no-login-shell sudo workaround to that distribution since
// it is the one observed to break under sudo -i; other distributions retain the
// previous (login-shell) launch path so we don't have to re-QA them.
func isOpenSUSELeap16Plus() bool {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return false
	}
	var id, versionID string
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		// /etc/os-release values may be quoted.
		value = strings.Trim(value, `"'`)
		switch key {
		case "ID":
			id = value
		case "VERSION_ID":
			versionID = value
		}
	}
	if id != "opensuse-leap" {
		return false
	}
	// VERSION_ID is typically "16" or "16.0"; compare the major component.
	major, _, _ := strings.Cut(versionID, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return false
	}
	return n >= 16
}

// getUserWaylandDisplay returns the value to set on WAYLAND_DISPLAY for the given user.
func getUserWaylandDisplay(uid string) (string, error) {
	matches, err := filepath.Glob("/run/user/" + uid + "/wayland-*")
	if err != nil {
		return "", fmt.Errorf("list wayland socket files: %w", err)
	}
	sort.Slice(matches, func(i, j int) bool {
		return matches[i] < matches[j]
	})
	for _, match := range matches {
		if strings.HasSuffix(match, ".lock") {
			continue
		}
		return filepath.Base(match), nil
	}
	return "", errors.New("wayland socket not found")
}

// getUserX11Display returns the value to set on DISPLAY for the given user.
// It scans /proc to find a process owned by the user that has DISPLAY set
// in its environment.
func getUserX11Display(userID string) (string, error) {
	uid, err := strconv.ParseUint(userID, 10, 32)
	if err != nil {
		return "", fmt.Errorf("parse user ID %q: %w", userID, err)
	}

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return "", fmt.Errorf("read /proc: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Skip non-PID directories.
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		// Check if the process belongs to our target user.
		info, err := entry.Info()
		if err != nil {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(uid) {
			continue
		}

		// Try to read DISPLAY from this process's environment.
		display, err := readEnvFromProc(entry.Name(), "DISPLAY")
		if err != nil || display == "" {
			continue
		}

		log.Debug().Msgf("found DISPLAY variable in %q", entry.Name())
		return display, nil
	}

	return "", fmt.Errorf("DISPLAY not found in any process for user %s", userID)
}

// getUserXAuthority returns the XAUTHORITY of a process owned by the given user
// whose DISPLAY is display. procRoot is /proc outside of tests.
//
// Processes on other displays are not used: their cookie can belong to a different
// X server, and passing it would override a working default (~/.Xauthority).
func getUserXAuthority(procRoot string, userID string, display string) (string, error) {
	uid, err := strconv.ParseUint(userID, 10, 32)
	if err != nil {
		return "", fmt.Errorf("parse user ID %q: %w", userID, err)
	}

	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", procRoot, err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(uid) {
			continue
		}

		environPath := filepath.Join(procRoot, entry.Name(), "environ")
		processDisplay, err := readEnvFromProcFile(environPath, "DISPLAY")
		if err != nil || processDisplay != display {
			continue
		}
		xauthority, err := readEnvFromProcFile(environPath, "XAUTHORITY")
		if err != nil || !isUsableXAuthority(xauthority) {
			continue
		}
		return xauthority, nil
	}

	return "", fmt.Errorf("XAUTHORITY not found in any process for user %s on display %q", userID, display)
}

// isUsableXAuthority reports whether path, read from a user-controlled process
// environment, is an existing absolute file path. Stale values are common: a
// long-lived process can outlive the login whose cookie file it points to.
func isUsableXAuthority(path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

// readEnvFromProc reads a specific environment variable from /proc/<pid>/environ.
func readEnvFromProc(pid string, envVar string) (string, error) {
	return readEnvFromProcFile(fmt.Sprintf("/proc/%s/environ", pid), envVar)
}

// readEnvFromProcFile reads a specific environment variable from a /proc environ file.
// The file contains null-byte separated KEY=VALUE entries.
func readEnvFromProcFile(path string, envVar string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	prefix := envVar + "="
	for entry := range bytes.SplitSeq(data, []byte{0}) {
		if s := string(entry); strings.HasPrefix(s, prefix) {
			return s[len(prefix):], nil
		}
	}
	return "", nil
}
