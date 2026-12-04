//go:build darwin

package tcc_access

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/user"
	"github.com/micromdm/plist"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

// Starting with macOS 27, the user-level TCC.db is gone from the user's home and apps can no longer
// read TCC databases directly (the system TCC.db is still readable with Full Disk Access). The
// supported replacement is `tccutil list`, which only reports service, client and auth status.
const tccUtilMinMacOSMajor = 27

var (
	tccUtilPath = "/usr/bin/tccutil"

	// MDM-managed (PPPC profile) grants aren't in any TCC.db, but `tccutil list` reports them.
	mdmOverridesPath = "/Library/Application Support/com.apple.TCC/MDMOverrides.plist"

	macOSMajorVersion = func() (int, error) {
		v, err := unix.Sysctl("kern.osproductversion")
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.SplitN(v, ".", 2)[0])
	}

	consoleUser = func() (string, error) {
		u, err := user.UserLoggedInViaGui()
		if err != nil || u == nil {
			return "", err
		}
		return *u, nil
	}

	// runTCCUtil runs tccutil in the user's GUI session: from a launchd daemon (orbit), tccutil
	// only reports system-domain records unless run via `launchctl asuser`.
	runTCCUtil = func(ctx context.Context, uid, username string, args ...string) (string, int, error) {
		cmdArgs := append([]string{"asuser", uid, "/usr/bin/sudo", "-u", username, "--", tccUtilPath}, args...)
		cmd := exec.CommandContext(ctx, "/bin/launchctl", cmdArgs...)
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			code = exitErr.ExitCode()
		} else if err != nil {
			return "", -1, fmt.Errorf("run tccutil %v: %w: %s", args, err, stderr.String())
		}
		// tccutil uses exit codes 1 (no records/denied) and 2 (limited) without writing to stderr,
		// whereas launchctl and sudo failures (e.g. the user logged out) do.
		if code > 2 || (code != 0 && stderr.Len() > 0) {
			return "", code, fmt.Errorf("run tccutil %v: exit code %d: %s", args, code, strings.TrimSpace(stderr.String()))
		}
		return stdout.String(), code, nil
	}
)

// tccUtilTimeout bounds all tccutil calls for a user, which spawn one process per service and per
// (service, client) pair.
const tccUtilTimeout = 30 * time.Second

// useTCCUtil returns whether username's TCC records must be listed with tccutil. Only the console
// user is supported because tccutil needs the user's GUI session.
func useTCCUtil(username string) bool {
	major, err := macOSMajorVersion()
	if err != nil {
		log.Debug().Err(err).Msg("tcc_access: getting macOS version")
		return false
	}
	if major < tccUtilMinMacOSMajor {
		return false
	}
	console, err := consoleUser()
	if err != nil {
		log.Debug().Err(err).Msg("tcc_access: getting console user")
		return false
	}
	return console == username && !strings.HasPrefix(username, "-")
}

// getTCCUtilUserRows builds the user-level rows for a user from `tccutil list`. tccutil merges
// user, system and MDM-managed records, so pairs present in the system TCC.db or in
// MDMOverrides.plist are excluded.
func getTCCUtilUserRows(ctx context.Context, uid, username string) ([]map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, tccUtilTimeout)
	defer cancel()

	systemPairs := make(map[[2]string]struct{})
	sysRows, err := getTCCAccessRows("0", tccPathPrefix+tccPathSuffix)
	if err != nil {
		return nil, fmt.Errorf("read system TCC.db: %w", err)
	}
	for _, r := range sysRows {
		systemPairs[[2]string{r["service"], r["client"]}] = struct{}{}
	}
	if err := addMDMOverridePairs(systemPairs); err != nil {
		return nil, err
	}

	services, err := tccUtilList(ctx, uid, username)
	if err != nil {
		return nil, err
	}

	var rows []map[string]string
	for _, service := range services {
		clients, err := tccUtilList(ctx, uid, username, "-s", service)
		if err != nil {
			return nil, err
		}
		fullService := "kTCCService" + service
		seen := make(map[string]struct{})
		for _, client := range clients {
			if _, ok := seen[client]; ok {
				// e.g. AppleEvents lists a client once per target; tccutil doesn't report the target.
				continue
			}
			seen[client] = struct{}{}
			if _, ok := systemPairs[[2]string{fullService, client}]; ok {
				continue
			}
			authValue, err := tccUtilAuthValue(ctx, uid, username, service, client)
			if err != nil {
				return nil, err
			}
			clientType := "0"
			if strings.HasPrefix(client, "/") {
				clientType = "1"
			}
			row := map[string]string{
				"source":      "user",
				"uid":         uid,
				"service":     fullService,
				"client":      client,
				"client_type": clientType,
			}
			if authValue != "" {
				row["auth_value"] = authValue
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// tccUtilList returns the lines of `tccutil list [args]`. tccutil exits with 1 and no output when
// there are no records.
func tccUtilList(ctx context.Context, uid, username string, args ...string) ([]string, error) {
	out, code, err := runTCCUtil(ctx, uid, username, append([]string{"list"}, args...)...)
	if err != nil {
		return nil, err
	}
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			lines = append(lines, l)
		}
	}
	if code != 0 {
		if len(lines) > 0 {
			return nil, fmt.Errorf("tccutil list %v: exit code %d", args, code)
		}
		return nil, nil
	}
	return lines, nil
}

// tccUtilAuthValue maps `tccutil list -s SERVICE -b CLIENT` to the TCC.db auth_value
// (0 denied, 2 allowed, 3 limited). Returns "" if the status is unknown.
func tccUtilAuthValue(ctx context.Context, uid, username, service, client string) (string, error) {
	out, code, err := runTCCUtil(ctx, uid, username, "list", "-s", service, "-b", client)
	if err != nil {
		return "", err
	}
	switch strings.TrimSpace(out) {
	case "granted":
		return "2", nil
	case "denied":
		return "0", nil
	case "limited":
		return "3", nil
	}
	switch code {
	case 0:
		return "2", nil
	case 1:
		return "0", nil
	case 2:
		return "3", nil
	}
	return "", nil
}

// addMDMOverridePairs adds the (service, client) pairs granted by MDM profiles. The plist maps
// each client identifier to its services.
func addMDMOverridePairs(pairs map[[2]string]struct{}) error {
	b, err := os.ReadFile(mdmOverridesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read MDM TCC overrides: %w", err)
	}
	var overrides map[string]map[string]any
	if err := plist.Unmarshal(b, &overrides); err != nil {
		return fmt.Errorf("parse MDM TCC overrides: %w", err)
	}
	for client, services := range overrides {
		for service := range services {
			pairs[[2]string{service, client}] = struct{}{}
		}
	}
	return nil
}
