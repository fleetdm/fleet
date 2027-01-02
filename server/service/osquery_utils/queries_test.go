package osquery_utils

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/dataflatten"
	"github.com/fleetdm/fleet/v4/orbit/pkg/table/dataflattentable"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	_ "github.com/mattn/go-sqlite3"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/publicip"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	"github.com/fleetdm/fleet/v4/server/mock"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/jmoiron/sqlx"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/exp/maps"
)

func TestSoftwareIngestionMutations(t *testing.T) {
	dcvViewer := &fleet.Software{
		BundleIdentifier: "com.nicesoftware.dcvviewer",
		Source:           "apps",
		Version:          "2024.0 (r8004)",
	}

	MutateSoftwareOnIngestion(t.Context(), dcvViewer, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2024.0.8004", dcvViewer.Version)

	noOp := &fleet.Software{
		BundleIdentifier: "com.nicesoftware.dcvviewer",
		Source:           "apps",
		Version:          "2024",
	}

	MutateSoftwareOnIngestion(t.Context(), noOp, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2024", noOp.Version)

	noMatch := &fleet.Software{
		BundleIdentifier: "com.google.chrome",
		Source:           "apps",
		Version:          "2024.0 (r8004)",
	}

	MutateSoftwareOnIngestion(t.Context(), noMatch, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2024.0 (r8004)", noMatch.Version)

	for expectedName, s := range map[string]*fleet.Software{
		"SynologyAssistant": {
			Name:             "DSAssistant",
			BundleIdentifier: "com.synology.DSAssistant",
			Source:           "apps",
		},
		"BlueStacksMIM": {
			Name:             "HD-MultiInstanceManager",
			BundleIdentifier: "com.now.gg.BlueStacksMIM",
			Source:           "apps",
		},
		"JPKIUninstall": {
			Name:             "JPKIUninstall.scpt",
			BundleIdentifier: "jp.go.jpki.JPKIUninstall",
			Source:           "apps",
		},
		"OracleDataModeler": {
			Name:             "datamodeler.sh",
			BundleIdentifier: "com.oracle.OracleDataModeler",
			Source:           "apps",
		},
		"EaseUS NTFS Service": {
			Name:             "euntfsservice",
			BundleIdentifier: "com.easeus.ntfsformacdaemon",
			Source:           "apps",
		},
		"Poly Lens Desktop (Legacy)": {
			Name:             "legacyhost",
			BundleIdentifier: "com.poly.lens.legacyhost.app",
			Source:           "apps",
		},
		"Zen Browser Plugin Container": {
			Name:             "plugin-container",
			BundleIdentifier: "app.zen-browser.plugincontainer",
			Source:           "apps",
		},
		"Mozilla Plugin Container": {
			Name:             "plugin-container",
			BundleIdentifier: "org.mozilla.plugincontainer",
			Source:           "apps",
		},
		"Chrome Remote Desktop Host Uninstaller": {
			Name:             "remoting_host_uninstaller",
			BundleIdentifier: "com.google.chromeremotedesktop.me2me-host-uninstaller",
			Source:           "apps",
		},
		"Android Emulator": {
			Name:             "runemu",
			BundleIdentifier: "",
			Source:           "apps",
		},
		"Oracle SQLDeveloper": {
			Name:             "sqldeveloper.sh/",
			BundleIdentifier: "com.oracle.SQLDeveloper",
			Source:           "apps",
		},
	} {
		MutateSoftwareOnIngestion(t.Context(), s, slog.New(slog.DiscardHandler))
		assert.Equal(t, expectedName, s.Name)
	}

	// Test customAppSanitizers TNMS case
	sw := &fleet.Software{
		Name:             "TNMS 21.10.0.590.1",
		BundleIdentifier: "TNMS_21.10.0.590.1",
		Source:           "apps",
	}
	MutateSoftwareOnIngestion(t.Context(), sw, slog.New(slog.DiscardHandler))
	assert.Equal(t, "TNMS", sw.Name)
	assert.Equal(t, "21.10.0.590.1", sw.Version)

	// Test JetBrains version sanitizer - extracts version from product name
	jetbrainsGoLand := &fleet.Software{
		Name:    "GoLand 2025.3.3",
		Source:  "programs",
		Vendor:  "JetBrains s.r.o.",
		Version: "253.31033.139",
	}
	MutateSoftwareOnIngestion(t.Context(), jetbrainsGoLand, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2025.3.3", jetbrainsGoLand.Version)

	// Test JetBrains with 2-part year.minor version (like "WebStorm 2025.1")
	jetbrainsWebStorm := &fleet.Software{
		Name:    "WebStorm 2025.1",
		Source:  "programs",
		Vendor:  "JetBrains s.r.o.",
		Version: "251.23774.424",
	}
	MutateSoftwareOnIngestion(t.Context(), jetbrainsWebStorm, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2025.1", jetbrainsWebStorm.Version)

	// Test JetBrains with 4-part version number
	jetbrainsIntelliJ := &fleet.Software{
		Name:    "IntelliJ IDEA 2025.3.1.1",
		Source:  "programs",
		Vendor:  "JetBrains s.r.o.",
		Version: "253.31033.200",
	}
	MutateSoftwareOnIngestion(t.Context(), jetbrainsIntelliJ, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2025.3.1.1", jetbrainsIntelliJ.Version)

	// Test JetBrains Toolbox is excluded (reports correct version)
	jetbrainsToolbox := &fleet.Software{
		Name:    "JetBrains Toolbox",
		Source:  "programs",
		Vendor:  "JetBrains s.r.o.",
		Version: "2.6.2.38498",
	}
	MutateSoftwareOnIngestion(t.Context(), jetbrainsToolbox, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2.6.2.38498", jetbrainsToolbox.Version)

	// Test Python version sanitizer - recovers marketing version from the name
	// (registry DisplayName "Python 3.14.5 (64-bit)" with DisplayVersion
	// "3.14.5150.0").
	pythonWin := &fleet.Software{
		Name:    "Python 3.14.5 (64-bit)",
		Source:  "programs",
		Vendor:  "Python Software Foundation",
		Version: "3.14.5150.0",
	}
	MutateSoftwareOnIngestion(t.Context(), pythonWin, slog.New(slog.DiscardHandler))
	assert.Equal(t, "3.14.5", pythonWin.Version)

	// Test Python sanitizer handles the .0 micro collapse (3.14.0 -> "3.14.150.0")
	pythonWinDotZero := &fleet.Software{
		Name:    "Python 3.14.0 (64-bit)",
		Source:  "programs",
		Vendor:  "Python Software Foundation",
		Version: "3.14.150.0",
	}
	MutateSoftwareOnIngestion(t.Context(), pythonWinDotZero, slog.New(slog.DiscardHandler))
	assert.Equal(t, "3.14.0", pythonWinDotZero.Version)

	// Test Python sanitizer normalizes the component MSI ARP entries (which the
	// python.org installer registers alongside the bundle, all sharing the same
	// bogus DisplayVersion) to the same marketing version as the bundle, so a
	// single install doesn't appear in inventory under two different versions.
	for _, componentName := range []string{
		"Python 3.14.5 Core Interpreter (64-bit)",
		"Python 3.14.5 Standard Library (64-bit)",
		"Python 3.14.5 Executables (64-bit)",
		"Python 3.14.5 Tcl/Tk (64-bit)",
		"Python 3.14.5 pip Bootstrap (64-bit)",
		"Python 3.14.5 Development Libraries (64-bit)",
		"Python 3.14.5 Documentation (64-bit)",
		"Python 3.14.5 Utility Scripts (64-bit)",
	} {
		pythonComponent := &fleet.Software{
			Name:    componentName,
			Source:  "programs",
			Vendor:  "Python Software Foundation",
			Version: "3.14.5150.0",
		}
		MutateSoftwareOnIngestion(t.Context(), pythonComponent, slog.New(slog.DiscardHandler))
		assert.Equal(t, "3.14.5", pythonComponent.Version, "component %q", componentName)
	}

	// Test Python sanitizer doesn't touch non-PSF software named like Python
	notPython := &fleet.Software{
		Name:    "Python 3.14.5 (64-bit)",
		Source:  "programs",
		Vendor:  "Some Other Vendor",
		Version: "3.14.5150.0",
	}
	MutateSoftwareOnIngestion(t.Context(), notPython, slog.New(slog.DiscardHandler))
	assert.Equal(t, "3.14.5150.0", notPython.Version)

	// Test AnyDesk version sanitizer - strips the client-ID prefix AnyDesk writes
	// into its registry DisplayVersion ("ad 9.7.15" for the generic client).
	anyDesk := &fleet.Software{
		Name:    "AnyDesk",
		Source:  "programs",
		Vendor:  "AnyDesk Software GmbH",
		Version: "ad 9.7.15",
	}
	MutateSoftwareOnIngestion(t.Context(), anyDesk, slog.New(slog.DiscardHandler))
	assert.Equal(t, "9.7.15", anyDesk.Version)

	// Test AnyDesk custom clients, which carry an ID in the prefix
	anyDeskCustom := &fleet.Software{
		Name:    "AnyDesk",
		Source:  "programs",
		Vendor:  "AnyDesk Software GmbH",
		Version: "ad1a2b3c4 9.7.15",
	}
	MutateSoftwareOnIngestion(t.Context(), anyDeskCustom, slog.New(slog.DiscardHandler))
	assert.Equal(t, "9.7.15", anyDeskCustom.Version)

	// Test AnyDesk sanitizer leaves an already-clean version alone
	anyDeskClean := &fleet.Software{
		Name:    "AnyDesk",
		Source:  "programs",
		Vendor:  "AnyDesk Software GmbH",
		Version: "9.7.15",
	}
	MutateSoftwareOnIngestion(t.Context(), anyDeskClean, slog.New(slog.DiscardHandler))
	assert.Equal(t, "9.7.15", anyDeskClean.Version)

	// Test AnyDesk sanitizer doesn't touch other vendors' prefixed versions
	notAnyDesk := &fleet.Software{
		Name:    "Some App",
		Source:  "programs",
		Vendor:  "Some Other Vendor",
		Version: "ad 9.7.15",
	}
	MutateSoftwareOnIngestion(t.Context(), notAnyDesk, slog.New(slog.DiscardHandler))
	assert.Equal(t, "ad 9.7.15", notAnyDesk.Version)

	// Test Raspberry Pi Imager version sanitizer - strips the leading "v" the
	// macOS build embeds in CFBundleShortVersionString.
	rpiImager := &fleet.Software{
		BundleIdentifier: "com.raspberrypi.rpi-imager",
		Source:           "apps",
		Version:          "v2.0.11.1",
	}
	MutateSoftwareOnIngestion(t.Context(), rpiImager, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2.0.11.1", rpiImager.Version)

	// Test Raspberry Pi Imager sanitizer leaves an already-clean version alone
	rpiImagerClean := &fleet.Software{
		BundleIdentifier: "com.raspberrypi.rpi-imager",
		Source:           "apps",
		Version:          "2.0.11.1",
	}
	MutateSoftwareOnIngestion(t.Context(), rpiImagerClean, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2.0.11.1", rpiImagerClean.Version)

	// Test Raspberry Pi Imager sanitizer drops a non-numeric suffix so the
	// ingested version stays comparable with version_compare
	rpiImagerSuffix := &fleet.Software{
		BundleIdentifier: "com.raspberrypi.rpi-imager",
		Source:           "apps",
		Version:          "v2.0.11.1-beta",
	}
	MutateSoftwareOnIngestion(t.Context(), rpiImagerSuffix, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2.0.11.1", rpiImagerSuffix.Version)

	// Test Raspberry Pi Imager version sanitizer also applies on Windows,
	// where the installer embeds the same leading "v" in DisplayVersion
	rpiImagerWindows := &fleet.Software{
		Name:    "Raspberry Pi Imager",
		Source:  "programs",
		Version: "v2.0.8",
	}
	MutateSoftwareOnIngestion(t.Context(), rpiImagerWindows, slog.New(slog.DiscardHandler))
	assert.Equal(t, "2.0.8", rpiImagerWindows.Version)

	// Test Raspberry Pi Imager Windows sanitizer doesn't touch other software
	notRpiImagerWindows := &fleet.Software{
		Name:    "Some Other App",
		Source:  "programs",
		Version: "v2.0.8",
	}
	MutateSoftwareOnIngestion(t.Context(), notRpiImagerWindows, slog.New(slog.DiscardHandler))
	assert.Equal(t, "v2.0.8", notRpiImagerWindows.Version)

	// Test JetBrains software without version in name is not transformed
	jetbrainsNoVersionInName := &fleet.Software{
		Name:    "IntelliJ IDEA",
		Source:  "programs",
		Vendor:  "JetBrains s.r.o.",
		Version: "253.31033.139",
	}
	MutateSoftwareOnIngestion(t.Context(), jetbrainsNoVersionInName, slog.New(slog.DiscardHandler))
	assert.Equal(t, "253.31033.139", jetbrainsNoVersionInName.Version)

	// Test non-JetBrains software is not transformed
	nonJetbrains := &fleet.Software{
		Name:    "Some Software 2025.1.1",
		Source:  "programs",
		Vendor:  "Some Vendor",
		Version: "253.31033.139",
	}
	MutateSoftwareOnIngestion(t.Context(), nonJetbrains, slog.New(slog.DiscardHandler))
	assert.Equal(t, "253.31033.139", nonJetbrains.Version)

	// Test RHEL kernel version and release are joined
	rhelKernel := &fleet.Software{
		Name:    "kernel",
		Source:  "rpm_packages",
		Version: "5.14.0",
		Release: "362.24.1.el9_3",
	}
	MutateSoftwareOnIngestion(t.Context(), rhelKernel, slog.New(slog.DiscardHandler))
	assert.Equal(t, "5.14.0-362.24.1.el9_3", rhelKernel.Version)
	assert.Equal(t, "", rhelKernel.Release)

	// Test RHEL kernel without release is not modified
	rhelKernelNoRelease := &fleet.Software{
		Name:    "kernel",
		Source:  "rpm_packages",
		Version: "5.14.0",
		Release: "",
	}
	MutateSoftwareOnIngestion(t.Context(), rhelKernelNoRelease, slog.New(slog.DiscardHandler))
	assert.Equal(t, "5.14.0", rhelKernelNoRelease.Version)

	// Test non-kernel rpm package is not modified
	rpmPackage := &fleet.Software{
		Name:    "openssl",
		Source:  "rpm_packages",
		Version: "3.0.7",
		Release: "24.el9",
	}
	MutateSoftwareOnIngestion(t.Context(), rpmPackage, slog.New(slog.DiscardHandler))
	assert.Equal(t, "3.0.7", rpmPackage.Version)
	assert.Equal(t, "24.el9", rpmPackage.Release)

	// Test Windows Defender sanitizer - MsMpEng.exe → Windows Defender (#18494)
	winDefender := &fleet.Software{
		Name:   "MsMpEng.exe",
		Source: "programs",
	}
	MutateSoftwareOnIngestion(t.Context(), winDefender, slog.New(slog.DiscardHandler))
	assert.Equal(t, "Windows Defender", winDefender.Name)

	// Test Windows Defender case-insensitive match
	winDefenderLower := &fleet.Software{
		Name:   "msmpeng.exe",
		Source: "programs",
	}
	MutateSoftwareOnIngestion(t.Context(), winDefenderLower, slog.New(slog.DiscardHandler))
	assert.Equal(t, "Windows Defender", winDefenderLower.Name)

	// Test Windows Defender with wrong source is not mutated
	winDefenderWrongSource := &fleet.Software{
		Name:   "MsMpEng.exe",
		Source: "apps",
	}
	MutateSoftwareOnIngestion(t.Context(), winDefenderWrongSource, slog.New(slog.DiscardHandler))
	assert.Equal(t, "MsMpEng.exe", winDefenderWrongSource.Name)

	// Test R.app version sanitizer extracts the version from
	// CFBundleShortVersionString; the "R" name is duplicated in some builds.
	rAppDoubled := &fleet.Software{
		BundleIdentifier: "org.R-project.R",
		Source:           "apps",
		Version:          "R R 4.6.1 GUI 1.83 High Sierra build",
	}
	MutateSoftwareOnIngestion(t.Context(), rAppDoubled, slog.New(slog.DiscardHandler))
	assert.Equal(t, "4.6.1", rAppDoubled.Version)

	rAppSingle := &fleet.Software{
		BundleIdentifier: "org.R-project.R",
		Source:           "apps",
		Version:          "R 4.2.0 GUI 1.78 Big Sur ARM build",
	}
	MutateSoftwareOnIngestion(t.Context(), rAppSingle, slog.New(slog.DiscardHandler))
	assert.Equal(t, "4.2.0", rAppSingle.Version)

	// Test R.app sanitizer leaves an unrecognized version format alone
	rAppNoMatch := &fleet.Software{
		BundleIdentifier: "org.R-project.R",
		Source:           "apps",
		Version:          "4.6.1",
	}
	MutateSoftwareOnIngestion(t.Context(), rAppNoMatch, slog.New(slog.DiscardHandler))
	assert.Equal(t, "4.6.1", rAppNoMatch.Version)

	// AI CLIs reported by catalog slug are stored under their product name
	aiCLI := &fleet.Software{Name: "claude-code", Source: "ai_clis", Version: "2.0.14"}
	MutateSoftwareOnIngestion(t.Context(), aiCLI, slog.New(slog.DiscardHandler))
	require.Equal(t, "Claude Code", aiCLI.Name)

	aiCLIUnknownSlug := &fleet.Software{Name: "brand-new-agent", Source: "ai_clis"}
	MutateSoftwareOnIngestion(t.Context(), aiCLIUnknownSlug, slog.New(slog.DiscardHandler))
	require.Equal(t, "brand-new-agent", aiCLIUnknownSlug.Name)

	// The same name under another source is the package's own name
	homebrewCodex := &fleet.Software{Name: "codex", Source: "homebrew_packages"}
	MutateSoftwareOnIngestion(t.Context(), homebrewCodex, slog.New(slog.DiscardHandler))
	require.Equal(t, "codex", homebrewCodex.Name)

	// Cursor rule files are named by the developer, so they share one title
	cursorRule := &fleet.Software{Name: "acme-billing-api.mdc", Source: "ai_skills"}
	MutateSoftwareOnIngestion(t.Context(), cursorRule, slog.New(slog.DiscardHandler))
	require.Equal(t, "Cursor rules", cursorRule.Name)

	cursorRuleUpper := &fleet.Software{Name: "Testing.MDC", Source: "ai_skills"}
	MutateSoftwareOnIngestion(t.Context(), cursorRuleUpper, slog.New(slog.DiscardHandler))
	require.Equal(t, "Cursor rules", cursorRuleUpper.Name)

	instructionFile := &fleet.Software{Name: "CLAUDE.md", Source: "ai_skills"}
	MutateSoftwareOnIngestion(t.Context(), instructionFile, slog.New(slog.DiscardHandler))
	require.Equal(t, "CLAUDE.md", instructionFile.Name)
}

func TestDetailQueryNetworkInterfaces(t *testing.T) {
	var initialHost fleet.Host
	host := initialHost

	ingest := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["network_interface_unix"].IngestFunc

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, nil))
	assert.Equal(t, initialHost, host)

	var rows []map[string]string
	require.NoError(t, json.Unmarshal([]byte(`
[
  {"address":"10.0.1.2","mac":"bc:d0:74:4b:10:6d"}
]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "10.0.1.2", host.PrimaryIP)
	assert.Equal(t, "bc:d0:74:4b:10:6d", host.PrimaryMac)

	rows = make([]map[string]string, 1)
	require.NoError(
		t, json.Unmarshal(
			[]byte(`
[
  {"address":"fd7a:115c:a1e0::d401:6637","mac":"b2:a2:e4:62:0f:1e"}
]`),
			&rows,
		),
	)
	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "fd7a:115c:a1e0::d401:6637", host.PrimaryIP)
	assert.Equal(t, "b2:a2:e4:62:0f:1e", host.PrimaryMac)
}

func TestDetailQueryScheduledQueryStats(t *testing.T) {
	host := fleet.Host{ID: 1}
	ds := new(mock.Store)

	var gotPackStats []fleet.PackStats
	ds.SaveHostPackStatsFunc = func(ctx context.Context, teamID *uint, hostID uint, stats []fleet.PackStats) error {
		if hostID != host.ID {
			return errors.New("not found")
		}
		gotPackStats = stats
		return nil
	}

	ingest := GetDetailQueries(t.Context(), config.FleetConfig{App: config.AppConfig{EnableScheduledQueryStats: true}}, nil, nil, nil)["scheduled_query_stats"].DirectIngestFunc

	ctx := t.Context()
	require.NoError(t, ingest(ctx, slog.New(slog.DiscardHandler), &host, ds, nil))
	assert.Len(t, host.PackStats, 0)

	resJSON := `
[
  {
    "average_memory":"33",
    "delimiter":"/",
    "denylisted":"0",
    "executions":"1",
    "interval":"33",
    "last_executed":"1620325191",
    "name":"pack/pack-2/time",
    "output_size":"",
    "query":"SELECT * FROM time",
    "system_time":"100",
    "user_time":"60",
    "wall_time":"180"
  },
  {
    "average_memory":"8000",
    "delimiter":"/",
    "denylisted":"0",
    "executions":"164",
    "interval":"30",
    "last_executed":"1620325191",
    "name":"pack/test/osquery info",
    "output_size":"1337",
    "query":"SELECT * FROM osquery_info",
    "system_time":"150",
    "user_time":"180",
    "wall_time_ms":"0"
  },
  {
    "average_memory":"50400",
    "delimiter":"/",
    "denylisted":"1",
    "executions":"188",
    "interval":"30",
    "last_executed":"1620325203",
    "name":"pack/test/processes?",
    "output_size":"",
    "query":"SELECT * FROM processes",
    "system_time":"140",
    "user_time":"190",
    "wall_time":"1111",
    "wall_time_ms":"1"
  },
  {
    "average_memory":"0",
    "delimiter":"/",
    "denylisted":"0",
    "executions":"1",
    "interval":"3600",
    "last_executed":"1620323381",
    "name":"pack/test/processes?-1",
    "output_size":"",
    "query":"SELECT * FROM processes",
    "system_time":"0",
    "user_time":"0",
    "wall_time_ms":"0"
  },
  {
    "average_memory":"0",
    "delimiter":"/",
    "denylisted":"0",
    "executions":"105",
    "interval":"47",
    "last_executed":"1620325190",
    "name":"pack/test/time",
    "output_size":"",
    "query":"SELECT * FROM time",
    "system_time":"70",
    "user_time":"50",
    "wall_time_ms":"1"
  }
]
`

	var rows []map[string]string
	require.NoError(t, json.Unmarshal([]byte(resJSON), &rows))

	require.NoError(t, ingest(ctx, slog.New(slog.DiscardHandler), &host, ds, rows))
	assert.Len(t, gotPackStats, 2)
	sort.Slice(gotPackStats, func(i, j int) bool {
		return gotPackStats[i].PackName < gotPackStats[j].PackName
	})
	assert.Equal(t, gotPackStats[0].PackName, "pack-2")
	assert.ElementsMatch(t, gotPackStats[0].QueryStats,
		[]fleet.ScheduledQueryStats{
			{
				ScheduledQueryName: "time",
				PackName:           "pack-2",
				AverageMemory:      33,
				Denylisted:         false,
				Executions:         1,
				Interval:           33,
				LastExecuted:       time.Unix(1620325191, 0).UTC(),
				OutputSize:         0,
				SystemTime:         100,
				UserTime:           60,
				WallTimeMs:         180 * 1000,
			},
		},
	)
	assert.Equal(t, gotPackStats[1].PackName, "test")
	assert.ElementsMatch(t, gotPackStats[1].QueryStats,
		[]fleet.ScheduledQueryStats{
			{
				ScheduledQueryName: "osquery info",
				PackName:           "test",
				AverageMemory:      8000,
				Denylisted:         false,
				Executions:         164,
				Interval:           30,
				LastExecuted:       time.Unix(1620325191, 0).UTC(),
				OutputSize:         1337,
				SystemTime:         150,
				UserTime:           180,
				WallTimeMs:         0,
			},
			{
				ScheduledQueryName: "processes?",
				PackName:           "test",
				AverageMemory:      50400,
				Denylisted:         true,
				Executions:         188,
				Interval:           30,
				LastExecuted:       time.Unix(1620325203, 0).UTC(),
				OutputSize:         0,
				SystemTime:         140,
				UserTime:           190,
				WallTimeMs:         1,
			},
			{
				ScheduledQueryName: "processes?-1",
				PackName:           "test",
				AverageMemory:      0,
				Denylisted:         false,
				Executions:         1,
				Interval:           3600,
				LastExecuted:       time.Unix(1620323381, 0).UTC(),
				OutputSize:         0,
				SystemTime:         0,
				UserTime:           0,
				WallTimeMs:         0,
			},
			{
				ScheduledQueryName: "time",
				PackName:           "test",
				AverageMemory:      0,
				Denylisted:         false,
				Executions:         105,
				Interval:           47,
				LastExecuted:       time.Unix(1620325190, 0).UTC(),
				OutputSize:         0,
				SystemTime:         70,
				UserTime:           50,
				WallTimeMs:         1,
			},
		},
	)

	require.NoError(t, ingest(ctx, slog.New(slog.DiscardHandler), &host, ds, nil))
	assert.Len(t, gotPackStats, 0)
}

func sortedKeysCompare(t *testing.T, m map[string]DetailQuery, expectedKeys []string) {
	var keys []string
	for key := range m {
		keys = append(keys, key)
	}
	assert.ElementsMatch(t, keys, expectedKeys)
}

func TestGetDetailQueries(t *testing.T) {
	queriesNoConfig := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)

	baseQueries := []string{
		"network_interface_unix",
		"network_interface_windows",
		"network_interface_chrome",
		"timezone_unix",
		"timezone_windows",
		"os_version",
		"os_version_windows",
		"osquery_flags",
		"osquery_info",
		"system_info",
		"uptime",
		"disk_space_unix",
		"disk_space_darwin",
		"disk_space_darwin_legacy",
		"disk_space_windows",
		"mdm",
		"mdm_windows",
		"munki_info",
		"google_chrome_profiles",
		"battery",
		"os_windows",
		"os_unix_like",
		"os_chrome",
		"kubequery_info",
		"orbit_info",
		"disk_encryption_darwin",
		"disk_encryption_linux",
		"disk_encryption_windows",
		"chromeos_profile_user_info",
		"certificates_darwin",
		"certificates_windows",
	}

	require.Len(t, queriesNoConfig, len(baseQueries))
	sortedKeysCompare(t, queriesNoConfig, baseQueries)

	// the Entra join user query is premium only
	premiumCtx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
	withToolCalls := config.FleetConfig{Osquery: config.OsqueryConfig{AISessionMaxToolCalls: fleet.DefaultHostAISessionMaxEvents}}
	queriesPremium := GetDetailQueries(premiumCtx, withToolCalls, nil, nil, nil)
	premiumQueries := append([]string{}, baseQueries...)
	premiumQueries = append(premiumQueries, "entra_join_user_windows", "ai_agent_sessions", "ai_agent_session_events")
	require.Len(t, queriesPremium, len(premiumQueries))
	sortedKeysCompare(t, queriesPremium, premiumQueries)

	// collecting AI sessions can be turned off in the org settings
	aiSessionsOff := &fleet.AppConfig{ServerSettings: fleet.ServerSettings{AISessionsDisabled: true}}
	queriesPremiumNoAISessions := GetDetailQueries(premiumCtx, withToolCalls, aiSessionsOff, nil, nil)
	require.NotContains(t, queriesPremiumNoAISessions, "ai_agent_sessions")
	require.NotContains(t, queriesPremiumNoAISessions, "ai_agent_session_events")
	require.Contains(t, queriesPremiumNoAISessions, "entra_join_user_windows")
	queriesPremiumAISessions := GetDetailQueries(premiumCtx, withToolCalls, &fleet.AppConfig{}, nil, nil)
	require.Contains(t, queriesPremiumAISessions, "ai_agent_sessions")
	require.Contains(t, queriesPremiumAISessions, "ai_agent_session_events")

	// with no tool calls to store, only the sessions are collected
	queriesPremiumNoToolCalls := GetDetailQueries(premiumCtx, config.FleetConfig{}, &fleet.AppConfig{}, nil, nil)
	require.Contains(t, queriesPremiumNoToolCalls, "ai_agent_sessions")
	require.NotContains(t, queriesPremiumNoToolCalls, "ai_agent_session_events")

	queriesWithUsers := GetDetailQueries(t.Context(), config.FleetConfig{App: config.AppConfig{EnableScheduledQueryStats: true}}, nil, &fleet.Features{EnableHostUsers: true}, nil)
	qs := baseQueries
	qs = append(qs, "users", "users_chrome", "scheduled_query_stats")
	require.Len(t, queriesWithUsers, len(qs))
	sortedKeysCompare(t, queriesWithUsers, qs)

	queriesWithUsersAndSoftware := GetDetailQueries(t.Context(), config.FleetConfig{App: config.AppConfig{EnableScheduledQueryStats: true}}, nil, &fleet.Features{EnableHostUsers: true, EnableSoftwareInventory: true}, nil)
	qs = baseQueries
	qs = append(qs, "users", "users_chrome", "software_macos", "software_linux", "software_windows", "software_vscode_extensions", "software_jetbrains_plugins", "software_adobe_plugins", "software_linux_fleetd_pacman", "software_linux_fleetd_nix",
		"software_chrome", "software_python_packages", "software_python_packages_with_users_dir", "scheduled_query_stats", "software_macos_firefox", "software_macos_codesign", "software_macos_executable_sha256", "software_macos_homebrew_executable_sha256", "software_windows_last_opened_at", "software_deb_last_opened_at", "software_rpm_last_opened_at", "software_windows_acrobat_dc", "software_go_binaries", "software_windows_program_files_scan")
	require.Len(t, queriesWithUsersAndSoftware, len(qs))
	sortedKeysCompare(t, queriesWithUsersAndSoftware, qs)

	// AI tools inventory is premium only
	queriesPremiumWithSoftware := GetDetailQueries(premiumCtx, config.FleetConfig{}, nil, &fleet.Features{EnableSoftwareInventory: true}, nil)
	require.Contains(t, queriesPremiumWithSoftware, "software_ai_tools")
	require.NotContains(t, queriesPremium, "software_ai_tools")
	require.NotContains(t, queriesWithUsersAndSoftware, "software_ai_tools")

	// test that appropriate mdm queries are added based on app config
	var mdmQueriesBase, mdmQueriesWindows []string
	for k, q := range mdmQueries {
		switch {
		case slices.Equal(q.Platforms, []string{"windows"}):
			mdmQueriesWindows = append(mdmQueriesWindows, k)
		default:
			mdmQueriesBase = append(mdmQueriesBase, k)
		}
	}
	ac := fleet.AppConfig{}
	ac.MDM.EnabledAndConfigured = true
	// windows mdm is disabled by default, windows mdm queries should not be present
	gotQueries := GetDetailQueries(t.Context(), config.FleetConfig{}, &ac, nil, nil)
	wantQueries := baseQueries
	wantQueries = append(wantQueries, mdmQueriesBase...)
	require.Len(t, gotQueries, len(wantQueries))
	sortedKeysCompare(t, gotQueries, wantQueries)
	// enable windows mdm, windows mdm queries should be present
	ac.MDM.WindowsEnabledAndConfigured = true
	gotQueries = GetDetailQueries(t.Context(), config.FleetConfig{}, &ac, nil, nil)
	wantQueries = append(wantQueries, mdmQueriesWindows...)
	require.Len(t, gotQueries, len(wantQueries))
	sortedKeysCompare(t, gotQueries, wantQueries)

	// Check that TPM PIN verify queries are only added iff RequireBitLockerPIN is set

	testCases := []struct {
		name string
		ac   fleet.AppConfig
		want []string
	}{
		{
			name: "windows MDM not enabled",
			ac:   fleet.AppConfig{},
		},
		{
			name: "windows MDM is enabled but disk encryption is not enabled",
			ac: fleet.AppConfig{
				MDM: fleet.MDM{
					WindowsEnabledAndConfigured: true,
				},
			},
		},
		{
			name: "windows MDM is enabled with disk encryption but TPM PIN is not enforced",
			ac: fleet.AppConfig{
				MDM: fleet.MDM{
					WindowsEnabledAndConfigured: true,
					EnableDiskEncryption:        optjson.SetBool(true),
					WindowsSettings: fleet.WindowsSettings{
						EnableDiskEncryption: optjson.SetBool(true),
					},
				},
			},
		},
		{
			name: "windows MDM is enabled with disk encryption and TPM PIN is enforced",
			ac: fleet.AppConfig{
				MDM: fleet.MDM{
					WindowsEnabledAndConfigured: true,
					EnableDiskEncryption:        optjson.SetBool(true),
					WindowsSettings: fleet.WindowsSettings{
						EnableDiskEncryption: optjson.SetBool(true),
					},
					RequireBitLockerPIN: optjson.SetBool(true),
				},
			},
			want: maps.Keys(tpmPINQueries),
		},
		{
			name: "TPM PIN queries follow the windows setting, not the aggregate",
			ac: fleet.AppConfig{
				MDM: fleet.MDM{
					WindowsEnabledAndConfigured: true,
					// aggregate off because linux escrow is off, but windows on
					EnableDiskEncryption: optjson.SetBool(false),
					WindowsSettings: fleet.WindowsSettings{
						EnableDiskEncryption: optjson.SetBool(true),
					},
					LinuxSettings: fleet.LinuxSettings{
						EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
					},
					RequireBitLockerPIN: optjson.SetBool(true),
				},
			},
			want: maps.Keys(tpmPINQueries),
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			got := GetDetailQueries(t.Context(), config.FleetConfig{}, &tt.ac, nil, nil)
			for _, name := range tt.want {
				_, ok := got[name]
				require.True(t, ok)
			}
		})
	}
}

// As of osquery 5.25.0, a failing discovery query makes osquery drop the host's whole distributed batch, so discovery must not
// use tables backed by external commands, which fail for reasons the host controls (e.g. PowerShell Constrained Language Mode).
func TestDiscoveryAvoidsCommandBackedTables(t *testing.T) {
	ac := fleet.AppConfig{MDM: fleet.MDM{
		EnabledAndConfigured:        true,
		WindowsEnabledAndConfigured: true,
		WindowsSettings:             fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(true)},
		RequireBitLockerPIN:         optjson.SetBool(true),
	}}
	queries := GetDetailQueries(t.Context(), config.FleetConfig{}, &ac, nil, nil)
	require.Contains(t, queries, "tpm_pin_config_verify")
	for name, q := range queries {
		assert.NotContains(t, q.Discovery, "bitlocker_key_protectors", name)
	}
}

// TestBitLockerProtectorGatedQueries runs the queries that act on missing protectors as SQL and ingests what they return. The
// registry always calls for a command, so only the protectors decide whether one is sent.
func TestBitLockerProtectorGatedQueries(t *testing.T) {
	relax := bitlockerPolicyQueries["bitlocker_startup_policy_relax"]
	tpmPIN := tpmPINQueries["tpm_pin_config_verify"]

	tests := []struct {
		name       string
		protectors []int
		wantRelax  bool
		wantTPMPIN bool
	}{
		{name: "no protectors", wantRelax: true, wantTPMPIN: true},
		{name: "recovery key only", protectors: []int{3}, wantRelax: true, wantTPMPIN: true},
		{name: "TPM only", protectors: []int{1, 3}, wantTPMPIN: true},
		{name: "external startup key", protectors: []int{2, 3}, wantTPMPIN: true},
		{name: "TPM and PIN", protectors: []int{3, 4}},
		{name: "TPM and startup key", protectors: []int{3, 5}, wantTPMPIN: true},
		{name: "TPM, PIN, and startup key", protectors: []int{3, 6}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := sqlx.Open("sqlite3", ":memory:")
			require.NoError(t, err)
			defer db.Close()
			db.SetMaxOpenConns(1) // each connection to :memory: is its own database
			db.MustExec(`
				CREATE TABLE registry (key TEXT, path TEXT, name TEXT, data TEXT);
				CREATE TABLE bitlocker_key_protectors (drive_letter TEXT, key_protector_type INTEGER);
				INSERT INTO bitlocker_key_protectors VALUES ('D:', 1), ('D:', 4)`)
			const fveKey = `HKEY_LOCAL_MACHINE\SOFTWARE\Policies\Microsoft\FVE`
			db.MustExec(`INSERT INTO registry VALUES (?, ?, 'UseTPM', ?)`,
				fveKey, fveKey+`\UseTPM`, strconv.Itoa(microsoft_mdm.PolicyOptDropdownDisallowed))
			for _, protector := range tt.protectors {
				db.MustExec(`INSERT INTO bitlocker_key_protectors VALUES ('C:', ?)`, protector)
			}

			sendsCommand := func(q DetailQuery) bool {
				sqlRows, err := db.Queryx(q.Query)
				require.NoError(t, err)
				defer sqlRows.Close()
				var rows []map[string]string
				for sqlRows.Next() {
					values := make(map[string]any)
					require.NoError(t, sqlRows.MapScan(values))
					row := make(map[string]string, len(values))
					for name, value := range values {
						row[name] = fmt.Sprint(value)
					}
					rows = append(rows, row)
				}
				require.NoError(t, sqlRows.Err())

				ds := new(mock.Store)
				ds.MDMWindowsInsertCommandForHostsFunc = func(context.Context, []string, *fleet.MDMWindowsCommand) error { return nil }
				require.NoError(t, q.DirectIngestFunc(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{ID: 1, UUID: "test-uuid"}, ds, rows))
				return ds.MDMWindowsInsertCommandForHostsFuncInvoked
			}
			require.Equal(t, tt.wantRelax, sendsCommand(relax))
			require.Equal(t, tt.wantTPMPIN, sendsCommand(tpmPIN))
		})
	}
}

func TestLUKSVerifyQueryFollowsEffectiveLinuxEscrowSetting(t *testing.T) {
	globalOn := &fleet.AppConfig{MDM: fleet.MDM{
		LinuxSettings: fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(true)},
	}}
	globalOff := &fleet.AppConfig{MDM: fleet.MDM{
		LinuxSettings: fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(false)},
	}}
	teamOn := &fleet.TeamMDM{LinuxSettings: fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(true)}}
	teamOff := &fleet.TeamMDM{LinuxSettings: fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(false)}}

	for _, tc := range []struct {
		name string
		ac   *fleet.AppConfig
		team *fleet.TeamMDM
		want bool
	}{
		{"global on, no team", globalOn, nil, true},
		{"global off, no team", globalOff, nil, false},
		{"the team setting overrides global on", globalOn, teamOff, false},
		{"the team setting overrides global off", globalOff, teamOn, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := GetDetailQueries(t.Context(), config.FleetConfig{}, tc.ac, nil, tc.team)
			_, ok := got["luks_verify"]
			require.Equal(t, tc.want, ok)
		})
	}
}

func TestDiskSpaceDarwinLegacyQueryExcludesGigsAll(t *testing.T) {
	queries := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)

	// disk_space_darwin_legacy targets darwin where the `disk_space`` table is
	// unavailable. gigs_all_disk_space is only ingested for Linux hosts, so the
	// legacy darwin query should not include it.
	legacy, ok := queries["disk_space_darwin_legacy"]
	require.True(t, ok)
	assert.NotContains(t, legacy.Query, "gigs_all_disk_space")

	// disk_space_unix targets Linux and should include gigs_all_disk_space.
	unix, ok := queries["disk_space_unix"]
	require.True(t, ok)
	assert.Contains(t, unix.Query, "gigs_all_disk_space")
}

func TestDetailQueriesOSVersionUnixLike(t *testing.T) {
	var initialHost fleet.Host
	host := initialHost

	ingest := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["os_version"].IngestFunc

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, nil))
	assert.Equal(t, initialHost, host)

	// Rolling release for archlinux
	var rows []map[string]string
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "kube2",
    "arch": "x86_64",
    "build": "rolling",
    "codename": "",
    "major": "0",
    "minor": "0",
    "name": "Arch Linux",
    "patch": "0",
    "platform": "arch",
    "platform_like": "",
    "version": ""
}]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "Arch Linux rolling", host.OSVersion)

	// Arch Linux based distribution with a major, minor and patch should still be ingested with "rolling".
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "kube2",
    "arch": "x86_64",
    "build": "rolling",
    "codename": "",
    "major": "1",
    "minor": "2",
    "name": "Arch Linux",
    "patch": "3",
    "platform": "arch",
    "platform_like": "",
    "version": ""
}]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "Arch Linux rolling", host.OSVersion)

	// Omarchy reports its own platform and a versioned BUILD_ID, which the host
	// keeps as its version.
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "omarchy-host",
    "arch": "x86_64",
    "build": "4.0.0",
    "codename": "",
    "major": "4",
    "minor": "0",
    "name": "Omarchy",
    "patch": "0",
    "platform": "omarchy",
    "platform_like": "arch",
    "version": "4.0.0"
}]`),
		&rows,
	))

	require.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	require.Equal(t, "Omarchy 4.0.0", host.OSVersion)
	require.Equal(t, "omarchy", host.Platform)
	require.Equal(t, "arch", host.PlatformLike)

	// AMD Ryzen AI Developer Platform is a Debian-based distribution that ships its
	// own os-release ID. Values below are what osquery 5.23.1 reports on a real host.
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "amd-halo",
    "arch": "x86_64",
    "build": "",
    "codename": "rex",
    "major": "1",
    "minor": "0",
    "name": "AMD Ryzen AI Developer Platform",
    "patch": "0",
    "platform": "amd-ryzen-ai-developer-platform",
    "platform_like": "debian",
    "version": "1 (rex)"
}]`),
		&rows,
	))

	require.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	require.Equal(t, "AMD Ryzen AI Developer Platform 1.0.0", host.OSVersion)
	require.Equal(t, "amd-ryzen-ai-developer-platform", host.Platform)
	require.Equal(t, "debian", host.PlatformLike)

	// Simulate Ubuntu host with incorrect `patch` number
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "kube2",
    "arch": "x86_64",
    "build": "",
    "codename": "bionic",
    "major": "18",
    "minor": "4",
    "name": "Ubuntu",
    "patch": "0",
    "platform": "ubuntu",
    "platform_like": "debian",
    "version": "18.04.5 LTS (Bionic Beaver)"
}]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "Ubuntu 18.04.5 LTS", host.OSVersion)
}

func TestDetailQueriesOSVersionWindows(t *testing.T) {
	var initialHost fleet.Host
	host := initialHost

	ingest := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["os_version_windows"].IngestFunc

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, nil))
	assert.Equal(t, initialHost, host)

	var rows []map[string]string
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "WinBox",
    "arch": "64-bit",
    "build": "22000",
    "codename": "Microsoft Windows 11 Enterprise",
    "major": "10",
    "minor": "0",
    "name": "Microsoft Windows 11 Enterprise",
    "patch": "",
    "platform": "windows",
    "platform_like": "windows",
    "version": "10.0.22000",
	"display_version": "21H2",
	"release_id": ""
}]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "Windows 11 Enterprise 21H2 10.0.22000", host.OSVersion)

	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "WinBox",
    "arch": "64-bit",
    "build": "17763",
    "codename": "Microsoft Windows 10 Enterprise LTSC",
    "major": "10",
    "minor": "0",
    "name": "Microsoft Windows 10 Enterprise LTSC",
    "patch": "",
    "platform": "windows",
    "platform_like": "windows",
    "version": "10.0.17763",
	"display_version": "",
	"release_id": "1809"
}]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "Windows 10 Enterprise LTSC 10.0.17763", host.OSVersion)
}

func TestDetailQueriesOSVersionChrome(t *testing.T) {
	var initialHost fleet.Host
	host := initialHost

	ingest := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["os_version"].IngestFunc

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, nil))
	assert.Equal(t, initialHost, host)

	var rows []map[string]string
	require.NoError(t, json.Unmarshal([]byte(`
[{
    "hostname": "chromeo",
    "arch": "x86_64",
    "build": "chrome-build",
    "codename": "",
    "major": "1",
    "minor": "3",
    "name": "chromeos",
    "patch": "7",
    "platform": "chrome",
    "platform_like": "chrome",
    "version": "1.3.3.7"
}]`),
		&rows,
	))

	assert.NoError(t, ingest(t.Context(), slog.New(slog.DiscardHandler), &host, rows))
	assert.Equal(t, "chromeos 1.3.3.7", host.OSVersion)
}

func TestDetailQueriesSystemInfoUUID(t *testing.T) {
	ingest := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["system_info"].IngestFunc

	const storedUUID = "5B1D3C1E-0A5A-4E0B-9E1B-1D2C3B4A5F6E"
	cases := []struct {
		name        string
		stored      string
		reported    string
		wantUUID    string
		wantWarnLog bool
	}{
		{"first report sets the UUID", "", storedUUID, storedUUID, false},
		{"same UUID", storedUUID, storedUUID, storedUUID, false},
		{"case-only difference keeps the stored UUID", storedUUID, strings.ToLower(storedUUID), storedUUID, false},
		{"different UUID is ignored", storedUUID, "11111111-2222-3333-4444-555555555555", storedUUID, true},
		{"empty UUID is ignored", storedUUID, "", storedUUID, true},
		{"empty UUID on a host without one", "", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			host := fleet.Host{UUID: c.stored, Hostname: "old-hostname"}

			err := ingest(t.Context(), logger, &host, []map[string]string{{"uuid": c.reported, "hostname": "new-hostname"}})
			require.NoError(t, err)
			require.Equal(t, c.wantUUID, host.UUID)
			require.Equal(t, "new-hostname", host.Hostname)
			require.Equal(t, c.wantWarnLog, logs.Len() > 0, logs.String())
		})
	}
}

func TestDetailQueriesSystemInfoSerial(t *testing.T) {
	ingest := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["system_info"].IngestFunc

	const storedSerial = "C02XK1ZZJG5H"
	cases := []struct {
		name        string
		stored      string
		reported    string
		wantSerial  string
		wantWarnLog bool
	}{
		{"first report sets the serial", "", storedSerial, storedSerial, false},
		{"same serial", storedSerial, storedSerial, storedSerial, false},
		{"case-only difference keeps the stored serial", storedSerial, strings.ToLower(storedSerial), storedSerial, false},
		{"different serial is ignored", storedSerial, "C02OTHERJG5H", storedSerial, true},
		{"empty serial is ignored", storedSerial, "", storedSerial, false},
		{"placeholder serial is ignored", storedSerial, "Default string", storedSerial, false},
		{"placeholder serial on a host without one", "", "Default string", "", false},
		{"-1 is ignored", storedSerial, "-1", storedSerial, false},
		{"recorded placeholder is replaced", "Default string", storedSerial, storedSerial, false},
		{"recorded placeholder is cleared by a placeholder", "System Serial Number", "Default string", "", false},
		{"recorded -1 is replaced", "-1", storedSerial, storedSerial, false},
		{"recorded repeated character is replaced", "0", storedSerial, storedSerial, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			host := fleet.Host{UUID: "host-uuid", HardwareSerial: c.stored}

			err := ingest(t.Context(), logger, &host, []map[string]string{{"uuid": "host-uuid", "hardware_serial": c.reported}})
			require.NoError(t, err)
			require.Equal(t, c.wantSerial, host.HardwareSerial)
			require.Equal(t, c.wantWarnLog, logs.Len() > 0, logs.String())
		})
	}
}

func TestDetailQueriesUptimeChrome(t *testing.T) {
	query := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["uptime"]
	assert.Contains(t, query.Platforms, "chrome")

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	host := fleet.Host{Platform: "chrome"}

	require.NoError(t, query.IngestFunc(t.Context(), logger, &host, nil))
	assert.Zero(t, host.Uptime)
	assert.True(t, host.LastRestartedAt.IsZero())
	assert.Empty(t, logs.String())

	before := time.Now()
	require.NoError(t, query.IngestFunc(t.Context(), logger, &host, []map[string]string{{"total_seconds": "3600"}}))
	after := time.Now()
	assert.Equal(t, time.Hour, host.Uptime)
	assert.False(t, host.LastRestartedAt.Before(before.Add(-time.Hour)))
	assert.False(t, host.LastRestartedAt.After(after.Add(-time.Hour)))
}

func TestDirectIngestMDMMac(t *testing.T) {
	ds := new(mock.Store)
	var host fleet.Host

	cases := []struct {
		name       string
		got        map[string]string
		wantParams []any
		wantErr    string
		enrollRef  string
	}{
		{
			"empty server URL",
			map[string]string{
				"enrolled":           "false",
				"installed_from_dep": "",
				"server_url":         "",
			},
			[]any{false, false, "", false, fleet.UnknownMDMName},
			"",
			"",
		},
		{
			"with Fleet payload identifier",
			map[string]string{
				"enrolled":           "true",
				"installed_from_dep": "true",
				"server_url":         "https://test.example.com",
				"payload_identifier": apple_mdm.FleetPayloadIdentifier,
			},
			[]any{false, true, "https://test.example.com", true, fleet.WellKnownMDMFleet},
			"",
			"",
		},
		{
			"with a query string on the server URL",
			map[string]string{
				"enrolled":           "true",
				"installed_from_dep": "true",
				"server_url":         "https://jamf.com/1/some/path?one=1&two=2",
			},
			[]any{false, true, "https://jamf.com/1/some/path", true, fleet.WellKnownMDMJamf},
			"",
			"",
		},
		{
			"with invalid installed_from_dep",
			map[string]string{
				"enrolled":           "true",
				"installed_from_dep": "invalid",
				"server_url":         "https://jamf.com/1/some/path?one=1&two=2",
			},
			[]any{},
			"parsing installed_from_dep",
			"",
		},
		{
			"with invalid enrolled",
			map[string]string{
				"enrolled":           "invalid",
				"installed_from_dep": "false",
				"server_url":         "https://jamf.com/1/some/path?one=1&two=2",
			},
			[]any{},
			"parsing enrolled",
			"",
		},
		{
			"with invalid server_url",
			map[string]string{
				"enrolled":           "false",
				"installed_from_dep": "false",
				"server_url":         "ht tp://foo.com",
			},
			[]any{},
			"parsing server_url",
			"",
		},
		{
			"with invalid enrollment reference",
			map[string]string{
				"enrolled":           "true",
				"installed_from_dep": "true",
				"server_url":         "https://test.example.com?enroll_reference=foobar",
				"payload_identifier": apple_mdm.FleetPayloadIdentifier,
			},
			[]any{false, true, "https://test.example.com", true, fleet.WellKnownMDMFleet},
			"",
			"foobar",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						MacOSSetup: fleet.MacOSSetup{
							EnableEndUserAuthentication: true,
						},
					},
				}, nil
			}
			ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string, installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType) error {
				require.Equal(t, isServer, c.wantParams[0])
				require.Equal(t, enrolled, c.wantParams[1])
				require.Equal(t, serverURL, c.wantParams[2])
				require.Equal(t, installedFromDep, c.wantParams[3])
				require.Equal(t, name, c.wantParams[4])
				require.Equal(t, fleetEnrollmentRef, c.enrollRef)
				require.Equal(t, fleet.PersonalEnrollmentTypeNone, personalType)
				return nil
			}

			err := directIngestMDMMac(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{c.got})
			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				require.False(t, ds.SetOrUpdateMDMDataFuncInvoked)
			} else {
				require.True(t, ds.SetOrUpdateMDMDataFuncInvoked)
				require.NoError(t, err)
			}
			ds.SetOrUpdateMDMDataFuncInvoked = false
		})
	}
}

func TestDirectIngestMDMFleetEnrollRef(t *testing.T) {
	ds := new(mock.Store)
	var host fleet.Host

	generateRows := func(serverURL, payloadIdentifier string) []map[string]string {
		return []map[string]string{
			{
				"enrolled":           "true",
				"installed_from_dep": "true",
				"server_url":         serverURL,
				"payload_identifier": payloadIdentifier,
			},
		}
	}

	type testCase struct {
		name          string
		mdmData       []map[string]string
		wantServerURL string
		wantEnrollRef string
	}

	for _, tc := range []testCase{
		{
			name:          "Fleet enroll_reference",
			mdmData:       generateRows("https://test.example.com?enroll_reference=test-reference", apple_mdm.FleetPayloadIdentifier),
			wantServerURL: "https://test.example.com",
			wantEnrollRef: "test-reference",
		},
		{
			name:          "Fleet no enroll_reference",
			mdmData:       generateRows("https://test.example.com", apple_mdm.FleetPayloadIdentifier),
			wantServerURL: "https://test.example.com",
			wantEnrollRef: "",
		},
		{
			name:          "Fleet enrollment_reference",
			mdmData:       generateRows("https://test.example.com?enrollment_reference=test-reference", apple_mdm.FleetPayloadIdentifier),
			wantServerURL: "https://test.example.com",
			wantEnrollRef: "test-reference",
		},
		{
			name:          "Fleet enroll_reference with other query params",
			mdmData:       generateRows("https://test.example.com?token=abcdefg&enroll_reference=test-reference", apple_mdm.FleetPayloadIdentifier),
			wantServerURL: "https://test.example.com",
			wantEnrollRef: "test-reference",
		},
		{
			name:          "non-Fleet enroll_reference",
			mdmData:       generateRows("https://test.example.com?enroll_reference=test-reference", "com.unknown.mdm"),
			wantServerURL: "https://test.example.com",
			wantEnrollRef: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string, installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType) error {
				require.False(t, isServer)
				require.True(t, enrolled)
				require.True(t, installedFromDep)
				require.Equal(t, fleet.PersonalEnrollmentTypeNone, personalType)

				require.Equal(t, tc.wantServerURL, serverURL)
				require.Equal(t, tc.wantEnrollRef, fleetEnrollmentRef)
				if tc.wantEnrollRef != "" {
					require.NotContains(t, serverURL, tc.wantEnrollRef) // query string is removed
				}
				if tc.mdmData[0]["payload_identifier"] == apple_mdm.FleetPayloadIdentifier {
					require.Equal(t, name, fleet.WellKnownMDMFleet)
				} else {
					require.Equal(t, name, fleet.UnknownMDMName)
				}

				return nil
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					MDM: fleet.MDM{
						MacOSSetup: fleet.MacOSSetup{
							EnableEndUserAuthentication: true,
						},
					},
				}, nil
			}

			err := directIngestMDMMac(t.Context(), slog.New(slog.DiscardHandler), &host, ds, tc.mdmData)
			require.NoError(t, err)
			require.True(t, ds.SetOrUpdateMDMDataFuncInvoked)
			ds.SetOrUpdateMDMDataFuncInvoked = false
		})
	}

	t.Run("end user authentication disabled", func(t *testing.T) {
		// Test that email isn't set when end user authentication is disabled
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{
					MacOSSetup: fleet.MacOSSetup{
						EnableEndUserAuthentication: false,
					},
				},
			}, nil
		}
		ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string, installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType) error {
			require.False(t, isServer)
			require.True(t, enrolled)
			require.True(t, installedFromDep)
			require.Equal(t, "https://test.example.com", serverURL)
			require.Equal(t, "test-reference", fleetEnrollmentRef)
			require.Equal(t, fleet.WellKnownMDMFleet, name)
			require.Equal(t, fleet.PersonalEnrollmentTypeNone, personalType)

			return nil
		}

		t.Run("no team", func(t *testing.T) {
			err := directIngestMDMMac(t.Context(), slog.New(slog.DiscardHandler), &host, ds, generateRows("https://test.example.com?enroll_reference=test-reference", apple_mdm.FleetPayloadIdentifier))
			require.NoError(t, err)
			require.True(t, ds.SetOrUpdateMDMDataFuncInvoked)
			ds.SetOrUpdateMDMDataFuncInvoked = false
		})

		t.Run("team", func(t *testing.T) {
			host.TeamID = ptr.Uint(1)
			err := directIngestMDMMac(t.Context(), slog.New(slog.DiscardHandler), &host, ds, generateRows("https://test.example.com?enroll_reference=test-reference", apple_mdm.FleetPayloadIdentifier))
			require.NoError(t, err)
			require.True(t, ds.SetOrUpdateMDMDataFuncInvoked)
			ds.SetOrUpdateMDMDataFuncInvoked = false
		})
	})
}

// TestDirectIngestMDMMacPersonalEnrollment guards that the macOS detail-query
// ingest reads the BYOD signal back from the profile's ServerURL (byod=1) rather
// than hardcoding it, which would otherwise clobber the personal enrollment type
// set by the Apple Authenticate flow on every check-in.
func TestDirectIngestMDMMacPersonalEnrollment(t *testing.T) {
	ds := new(mock.Store)
	var host fleet.Host

	generateRows := func(serverURL, payloadIdentifier string) []map[string]string {
		return []map[string]string{
			{
				"enrolled":           "true",
				"installed_from_dep": "false",
				"server_url":         serverURL,
				"payload_identifier": payloadIdentifier,
			},
		}
	}

	for _, tc := range []struct {
		name         string
		mdmData      []map[string]string
		stored       *fleet.PersonalEnrollmentType // nil: no host_mdm row yet
		wantPersonal fleet.PersonalEnrollmentType
	}{
		{
			name:         "Fleet byod=1",
			mdmData:      generateRows("https://test.example.com?byod=1", apple_mdm.FleetPayloadIdentifier),
			stored:       new(fleet.PersonalEnrollmentTypeManualProfile),
			wantPersonal: fleet.PersonalEnrollmentTypeManualProfile,
		},
		{
			name:         "Fleet no byod",
			mdmData:      generateRows("https://test.example.com", apple_mdm.FleetPayloadIdentifier),
			wantPersonal: fleet.PersonalEnrollmentTypeNone,
		},
		{
			name:         "Fleet byod=1 alongside other params",
			mdmData:      generateRows("https://test.example.com?enroll_reference=ref&byod=1", apple_mdm.FleetPayloadIdentifier),
			stored:       new(fleet.PersonalEnrollmentTypeManualProfile),
			wantPersonal: fleet.PersonalEnrollmentTypeManualProfile,
		},
		{
			name:         "Fleet byod=1 on a company-owned host is ignored",
			mdmData:      generateRows("https://test.example.com?byod=1", apple_mdm.FleetPayloadIdentifier),
			stored:       new(fleet.PersonalEnrollmentTypeNone),
			wantPersonal: fleet.PersonalEnrollmentTypeNone,
		},
		{
			name:         "Fleet byod=1 without an enrollment record is ignored",
			mdmData:      generateRows("https://test.example.com?byod=1", apple_mdm.FleetPayloadIdentifier),
			wantPersonal: fleet.PersonalEnrollmentTypeNone,
		},
		{
			name:         "Fleet byod=0",
			mdmData:      generateRows("https://test.example.com?byod=0", apple_mdm.FleetPayloadIdentifier),
			wantPersonal: fleet.PersonalEnrollmentTypeNone,
		},
		{
			name:         "non-Fleet byod=1 ignored",
			mdmData:      generateRows("https://test.example.com?byod=1", "com.unknown.mdm"),
			wantPersonal: fleet.PersonalEnrollmentTypeNone,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
				if tc.stored == nil {
					return nil, &notFoundErrorForTest{}
				}
				return &fleet.HostMDM{IsPersonalEnrollment: tc.stored.IsPersonal(), PersonalEnrollmentType: *tc.stored}, nil
			}
			ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string, installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType) error {
				require.Equal(t, tc.wantPersonal, personalType)
				require.Equal(t, "https://test.example.com", serverURL) // query string is stripped
				return nil
			}

			err := directIngestMDMMac(t.Context(), slog.New(slog.DiscardHandler), &host, ds, tc.mdmData)
			require.NoError(t, err)
			require.True(t, ds.SetOrUpdateMDMDataFuncInvoked)
			ds.SetOrUpdateMDMDataFuncInvoked = false
		})
	}
}

func TestDirectIngestMDMWindows(t *testing.T) {
	ds := new(mock.Store)
	ds.GetHostAutopilotDeviceFunc = func(ctx context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
		return nil, &notFoundErrorForTest{}
	}
	ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
		return nil, &notFoundErrorForTest{}
	}
	cases := []struct {
		name string
		data []map[string]string
		// enrollments, if set, are the device's enrollment registry entries in key order, each a discovery URL and a provider ID.
		// The mdm_windows query turns them into data.
		enrollments          [][2]string
		wantEnrolled         bool
		wantInstalledFromDep bool
		wantIsServer         bool
		wantServerURL        string
		wantMDMSolName       string
		// enrollmentAge is how long ago the host last enrolled, 0 for no record of an enrollment.
		enrollmentAge        time.Duration
		windowsMDMOff        bool
		wantMDMDataUnchanged bool
	}{
		{
			name: "off empty server URL",
			data: []map[string]string{
				{
					"discovery_service_url": "",
					"aad_resource_id":       "https://example.com",
					"provider_id":           "Some_ID",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         false,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "",
		},
		{
			name: "off missing aad_resource_id and server url",
			data: []map[string]string{
				{
					"provider_id":       "Some_ID",
					"installation_type": "Client",
				},
			},
			wantEnrolled:         false,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "",
		},
		{
			name:                 "off no rows",
			data:                 []map[string]string{},
			wantEnrolled:         false,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "",
		},
		{
			name: "on automatic",
			data: []map[string]string{
				{
					"discovery_service_url": "https://example.com",
					"aad_resource_id":       "https://example.com",
					"provider_id":           "Some_ID",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: true,
			wantIsServer:         false,
			wantServerURL:        "https://example.com",
		},
		{
			name: "on manual",
			data: []map[string]string{
				{
					"discovery_service_url": "https://example.com",
					"aad_resource_id":       "",
					"provider_id":           "Local_Management",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://example.com",
		},
		{
			name: "on manual missing aad_resource_id",
			data: []map[string]string{
				{
					"discovery_service_url": "https://example.com",
					"provider_id":           "Some_ID",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://example.com",
		},
		{
			name: "is_server",
			data: []map[string]string{
				{
					"discovery_service_url": "https://example.com",
					"aad_resource_id":       "https://example.com",
					"provider_id":           "Some_ID",
					"installation_type":     "Windows SeRvEr 99.9",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: true,
			wantIsServer:         true,
			wantServerURL:        "https://example.com",
		},

		// Test that names are being calculated correctly

		{
			name: "on manual jumpcloud",
			data: []map[string]string{
				{
					"discovery_service_url": "https://jumpcloud.com",
					"aad_resource_id":       "",
					"provider_id":           "Local_Management",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://jumpcloud.com",
			wantMDMSolName:       fleet.WellKnownMDMJumpCloud,
		},
		{
			name: "on manual airwatch",
			data: []map[string]string{
				{
					"discovery_service_url": "https://airwatch.com",
					"aad_resource_id":       "",
					"provider_id":           "Local_Management",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://airwatch.com",
			wantMDMSolName:       fleet.WellKnownMDMVMWare,
		},
		{
			name: "on manual awmdm",
			data: []map[string]string{
				{
					"discovery_service_url": "https://awmdm.com",
					"aad_resource_id":       "",
					"provider_id":           "Local_Management",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://awmdm.com",
			wantMDMSolName:       fleet.WellKnownMDMVMWare,
		},
		{
			name: "on manual microsoft",
			data: []map[string]string{
				{
					"discovery_service_url": "https://microsoft.com",
					"aad_resource_id":       "",
					"provider_id":           "Local_Management",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://microsoft.com",
			wantMDMSolName:       fleet.WellKnownMDMIntune,
		},
		{
			name: "on manual fleetdm cloud hosted",
			data: []map[string]string{
				{
					"discovery_service_url": "https://fleetdm.com",
					"aad_resource_id":       "",
					"provider_id":           "Local_Management",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://fleetdm.com",
			wantMDMSolName:       fleet.WellKnownMDMFleet,
		},

		{
			name: "on manual fleetdm self hosted",
			data: []map[string]string{
				{
					"discovery_service_url": "https://myinstall.local",
					"aad_resource_id":       "",
					"provider_id":           "Fleet",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:         true,
			wantInstalledFromDep: false,
			wantIsServer:         false,
			wantServerURL:        "https://myinstall.local",
			wantMDMSolName:       fleet.WellKnownMDMFleet,
		},
		{
			// Windows never applied Fleet's answer to the enrollment, as after a power cut during it.
			name: "off unfinished enrollment in this fleet server",
			data: []map[string]string{
				{
					"discovery_service_url": "https://FLEET.example.com/api/mdm/microsoft/discovery",
					"installation_type":     "Client",
				},
			},
		},
		{
			name:                 "unchanged while fleet's record of the unfinished enrollment is recent",
			data:                 []map[string]string{{"discovery_service_url": "https://fleet.example.com/api/mdm/microsoft/discovery"}},
			enrollmentAge:        WindowsEnrollmentInProgressTimeLimit - time.Minute,
			wantMDMDataUnchanged: true,
		},
		{
			name:          "off unfinished enrollment that fleet recorded a while ago",
			data:          []map[string]string{{"discovery_service_url": "https://fleet.example.com/api/mdm/microsoft/discovery"}},
			enrollmentAge: WindowsEnrollmentInProgressTimeLimit + time.Minute,
		},
		{
			// A report collected before Windows made the enrollment, arriving after the device enrolled.
			name:                 "unchanged without an enrollment in the registry right after the host enrolled",
			enrollmentAge:        WindowsEnrollmentInProgressTimeLimit - time.Minute,
			wantMDMDataUnchanged: true,
		},
		{
			name:                 "unchanged with an empty server URL right after the host enrolled",
			data:                 []map[string]string{{"discovery_service_url": "", "installation_type": "Client"}},
			enrollmentAge:        WindowsEnrollmentInProgressTimeLimit - time.Minute,
			wantMDMDataUnchanged: true,
		},
		{
			name:          "off without an enrollment in the registry once windows mdm is turned off",
			enrollmentAge: WindowsEnrollmentInProgressTimeLimit - time.Minute,
			windowsMDMOff: true,
		},
		{
			name: "on enrollment without a provider id in another server",
			data: []map[string]string{
				{
					"discovery_service_url": "https://mdm.example.com/EnrollmentServer/Discovery.svc",
					"installation_type":     "Client",
				},
			},
			wantEnrolled:   true,
			wantServerURL:  "https://mdm.example.com/EnrollmentServer/Discovery.svc",
			wantMDMSolName: fleet.UnknownMDMName,
		},
		{
			name: "on enrollment in this fleet server after an unfinished one",
			enrollments: [][2]string{
				{"https://fleet.example.com/api/mdm/microsoft/discovery", ""},
				{"https://fleet.example.com/api/mdm/microsoft/discovery", fleet.WellKnownMDMFleet},
			},
			wantEnrolled:   true,
			wantServerURL:  "https://fleet.example.com/api/mdm/microsoft/discovery",
			wantMDMSolName: fleet.WellKnownMDMFleet,
		},
		{
			name: "on enrollment in another server with a shorter URL after an unfinished one in this fleet server",
			enrollments: [][2]string{
				{"https://fleet.example.com/api/mdm/microsoft/discovery", ""},
				{"https://mdm.example.com/Discovery.svc", "MS DM Server"},
			},
			wantEnrolled:   true,
			wantServerURL:  "https://mdm.example.com/Discovery.svc",
			wantMDMSolName: fleet.UnknownMDMName,
		},
	}
	// queryEnrollments returns what the mdm_windows query reports for these registry entries, see the cases' enrollments.
	queryEnrollments := func(t *testing.T, enrollments [][2]string) []map[string]string {
		db, err := sqlx.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer db.Close()
		db.SetMaxOpenConns(1) // each connection to :memory: is its own database
		db.MustExec(`CREATE TABLE registry (key TEXT, path TEXT, name TEXT, data TEXT)`)
		insert := func(key, name, data string) {
			db.MustExec(`INSERT INTO registry VALUES (?, ?, ?, ?)`, key, key+`\`+name, name, data)
		}
		insert(`HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Windows NT\CurrentVersion`, "InstallationType", "Client")
		for i, enrollment := range enrollments {
			key := `HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Enrollments\` + strconv.Itoa(i)
			insert(key, "UPN", "user@example.com")
			insert(key, "EnrollmentState", "1")
			insert(key, "DiscoveryServiceFullURL", enrollment[0])
			if enrollment[1] != "" {
				insert(key, "ProviderID", enrollment[1])
			}
		}
		var rows []map[string]string
		sqlRows, err := db.Queryx(extraDetailQueries["mdm_windows"].Query)
		require.NoError(t, err)
		defer sqlRows.Close()
		for sqlRows.Next() {
			var aadResourceID, discoveryURL, providerID, installationType sql.NullString
			require.NoError(t, sqlRows.Scan(&aadResourceID, &discoveryURL, &providerID, &installationType))
			rows = append(rows, map[string]string{
				"aad_resource_id": aadResourceID.String, "discovery_service_url": discoveryURL.String,
				"provider_id": providerID.String, "installation_type": installationType.String,
			})
		}
		require.NoError(t, sqlRows.Err())
		return rows
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.enrollments != nil {
				c.data = queryEnrollments(t, c.enrollments)
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
					MDM:            fleet.MDM{WindowsEnabledAndConfigured: !c.windowsMDMOff},
				}, nil
			}
			ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string, installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType) error {
				require.Equal(t, c.wantEnrolled, enrolled)
				require.Equal(t, c.wantInstalledFromDep, installedFromDep)
				require.Equal(t, c.wantIsServer, isServer)
				require.Equal(t, c.wantServerURL, serverURL)
				require.Equal(t, c.wantMDMSolName, name)
				require.Empty(t, fleetEnrollmentRef)
				require.Equal(t, fleet.PersonalEnrollmentTypeNone, personalType)
				return nil
			}
			ds.MDMWindowsGetEnrolledDeviceWithHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
				return nil, common_mysql.NotFound("MDMWindowsEnrolledDevice")
			}
			ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
				if c.enrollmentAge == 0 {
					return nil, common_mysql.NotFound("MDMWindowsEnrolledDevice")
				}
				return &fleet.MDMWindowsHostConfigState{EnrolledAt: time.Now().Add(-c.enrollmentAge)}, nil
			}
			ds.SetOrUpdateMDMDataFuncInvoked = false
			ds.MDMWindowsGetEnrolledDeviceWithHostUUIDFuncInvoked = false

			err := directIngestMDMWindows(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{}, ds, c.data)
			require.NoError(t, err)
			require.Equal(t, !c.wantMDMDataUnchanged, ds.SetOrUpdateMDMDataFuncInvoked)
		})
	}
}

func TestDirectIngestChromeProfiles(t *testing.T) {
	ds := new(mock.Store)
	ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, hostID uint, mapping []*fleet.HostDeviceMapping, source string) error {
		require.Equal(t, hostID, uint(1))
		require.Equal(t, mapping, []*fleet.HostDeviceMapping{
			{HostID: hostID, Email: "test@example.com", Source: "google_chrome_profiles"},
			{HostID: hostID, Email: "test+2@example.com", Source: "google_chrome_profiles"},
		})
		require.Equal(t, source, "google_chrome_profiles")
		return nil
	}

	host := fleet.Host{
		ID: 1,
	}

	err := directIngestChromeProfiles(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
		{"email": "test@example.com"},
		{"email": "test+2@example.com"},
	})

	require.NoError(t, err)
	require.True(t, ds.ReplaceHostDeviceMappingFuncInvoked)

	t.Run("over the per-host limit", func(t *testing.T) {
		var got []*fleet.HostDeviceMapping
		ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, hostID uint, mapping []*fleet.HostDeviceMapping, source string) error {
			got = mapping
			return nil
		}

		// Every email is reported twice, so the limit must count distinct emails.
		var rows []map[string]string
		for i := range maxChromeProfileEmailsPerHost + 50 {
			email := fmt.Sprintf("user%04d@example.com", i)
			rows = append(rows, map[string]string{"email": email}, map[string]string{"email": email})
		}
		require.NoError(t, directIngestChromeProfiles(t.Context(), slog.New(slog.DiscardHandler), &host, ds, rows))

		require.Len(t, got, maxChromeProfileEmailsPerHost)
		for i, m := range got {
			assert.Equal(t, fmt.Sprintf("user%04d@example.com", i), m.Email)
			assert.Equal(t, host.ID, m.HostID)
			assert.Equal(t, fleet.DeviceMappingGoogleChromeProfiles, m.Source)
		}
	})

	t.Run("over the email length limit", func(t *testing.T) {
		var got []*fleet.HostDeviceMapping
		ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, hostID uint, mapping []*fleet.HostDeviceMapping, source string) error {
			got = mapping
			return nil
		}

		// The column limit is in characters, so a multi-byte email of exactly 255 characters fits.
		maxLengthMultiByte := strings.Repeat("é", maxHostEmailLength-len("@example.com")) + "@example.com"
		tooLong := strings.Repeat("a", maxHostEmailLength+1-len("@example.com")) + "@example.com"
		require.NoError(t, directIngestChromeProfiles(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"email": tooLong},
			{"email": "test@example.com"},
			{"email": maxLengthMultiByte},
		}))

		require.Len(t, got, 2)
		assert.Equal(t, "test@example.com", got[0].Email)
		assert.Equal(t, maxLengthMultiByte, got[1].Email)
	})
}

func TestDirectIngestBattery(t *testing.T) {
	tests := []struct {
		name            string
		input           map[string]string
		expectedBattery *fleet.HostBattery
	}{
		{
			name:            "max_capacity >= 80%, cycleCount < 1000",
			input:           map[string]string{"serial_number": "a", "cycle_count": "2", "designed_capacity": "3000", "max_capacity": "2400"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "a", CycleCount: 2, Health: batteryStatusGood},
		},
		{
			name:            "max_capacity < 50%",
			input:           map[string]string{"serial_number": "b", "cycle_count": "3", "designed_capacity": "3000", "max_capacity": "2399"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "b", CycleCount: 3, Health: batteryStatusDegraded},
		},
		{
			name:            "missing max_capacity",
			input:           map[string]string{"serial_number": "c", "cycle_count": "4", "designed_capacity": "3000", "max_capacity": ""},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "c", CycleCount: 4, Health: batteryStatusUnknown},
		},
		{
			name:            "missing designed_capacity and max_capacity",
			input:           map[string]string{"serial_number": "d", "cycle_count": "5", "designed_capacity": "", "max_capacity": ""},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "d", CycleCount: 5, Health: batteryStatusUnknown},
		},
		{
			name:            "missing designed_capacity",
			input:           map[string]string{"serial_number": "e", "cycle_count": "6", "designed_capacity": "", "max_capacity": "2000"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "e", CycleCount: 6, Health: batteryStatusUnknown},
		},
		{
			name:            "invalid designed_capacity and max_capacity",
			input:           map[string]string{"serial_number": "f", "cycle_count": "7", "designed_capacity": "foo", "max_capacity": "bar"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "f", CycleCount: 7, Health: batteryStatusUnknown},
		},
		{
			name:            "cycleCount >= 1000",
			input:           map[string]string{"serial_number": "g", "cycle_count": "1000", "designed_capacity": "3000", "max_capacity": "2400"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "g", CycleCount: 1000, Health: batteryStatusDegraded},
		},
		{
			name:            "cycleCount >= 1000 with degraded health",
			input:           map[string]string{"serial_number": "h", "cycle_count": "1001", "designed_capacity": "3000", "max_capacity": "2399"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "h", CycleCount: 1001, Health: batteryStatusDegraded},
		},
		{
			name:            "missing cycle_count",
			input:           map[string]string{"serial_number": "i", "cycle_count": "", "designed_capacity": "3000", "max_capacity": "2400"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "i", CycleCount: 0, Health: batteryStatusGood},
		},
		{
			name:            "missing cycle_count with degraded health",
			input:           map[string]string{"serial_number": "j", "cycle_count": "", "designed_capacity": "3000", "max_capacity": "2399"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "j", CycleCount: 0, Health: batteryStatusDegraded},
		},
		{
			name:            "invalid cycle_count",
			input:           map[string]string{"serial_number": "k", "cycle_count": "foo", "designed_capacity": "3000", "max_capacity": "2400"},
			expectedBattery: &fleet.HostBattery{HostID: uint(1), SerialNumber: "k", CycleCount: 0, Health: batteryStatusGood},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)

			ds.ReplaceHostBatteriesFunc = func(ctx context.Context, id uint, mappings []*fleet.HostBattery) error {
				require.Len(t, mappings, 1)
				require.Equal(t, tt.expectedBattery, mappings[0])
				return nil
			}

			host := fleet.Host{
				ID: 1,
			}

			err := directIngestBattery(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{tt.input})
			require.NoError(t, err)
			require.True(t, ds.ReplaceHostBatteriesFuncInvoked)
		})
	}
}

func TestDirectIngestOSWindows(t *testing.T) {
	ds := new(mock.Store)

	testCases := []struct {
		expected fleet.OperatingSystem
		data     []map[string]string
	}{
		{
			expected: fleet.OperatingSystem{
				Name:             "Microsoft Windows 11 Enterprise 21H2",
				Version:          "10.0.22000.795",
				Arch:             "64-bit",
				KernelVersion:    "10.0.22000.795",
				DisplayVersion:   "21H2",
				InstallationType: "Client",
			},
			data: []map[string]string{
				{"name": "Microsoft Windows 11 Enterprise", "display_version": "21H2", "version": "10.0.22000.795", "arch": "64-bit", "installation_type": "Client"},
			},
		},
		{
			expected: fleet.OperatingSystem{
				Name:           "Microsoft Windows 10 Enterprise", // no display_version
				Version:        "10.0.17763.2183",
				Arch:           "64-bit",
				KernelVersion:  "10.0.17763.2183",
				DisplayVersion: "",
			},
			data: []map[string]string{
				{"name": "Microsoft Windows 10 Enterprise", "display_version": "", "version": "10.0.17763.2183", "arch": "64-bit"},
			},
		},
		{
			expected: fleet.OperatingSystem{
				Name:             "Microsoft Windows Server 2022 Datacenter 21H2 (Server Core)",
				Version:          "10.0.20348.1850",
				Arch:             "64-bit",
				KernelVersion:    "10.0.20348.1850",
				DisplayVersion:   "21H2",
				InstallationType: "Server Core",
			},
			data: []map[string]string{
				{"name": "Microsoft Windows Server 2022 Datacenter", "display_version": "21H2", "version": "10.0.20348.1850", "arch": "64-bit", "installation_type": "Server Core"},
			},
		},
		{
			expected: fleet.OperatingSystem{
				Name:             "Microsoft Windows Server 2022 Datacenter 21H2",
				Version:          "10.0.20348.1850",
				Arch:             "64-bit",
				KernelVersion:    "10.0.20348.1850",
				DisplayVersion:   "21H2",
				InstallationType: "Server",
			},
			data: []map[string]string{
				{"name": "Microsoft Windows Server 2022 Datacenter", "display_version": "21H2", "version": "10.0.20348.1850", "arch": "64-bit", "installation_type": "Server"},
			},
		},
	}

	host := fleet.Host{ID: 1}

	for _, tt := range testCases {
		ds.UpdateHostOperatingSystemFunc = func(ctx context.Context, hostID uint, hostOS fleet.OperatingSystem) error {
			require.Equal(t, host.ID, hostID)
			require.Equal(t, tt.expected, hostOS)
			return nil
		}

		err := directIngestOSWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, tt.data)
		require.NoError(t, err)

		require.True(t, ds.UpdateHostOperatingSystemFuncInvoked)
		ds.UpdateHostOperatingSystemFuncInvoked = false
	}
}

func TestDirectIngestOSUnixLike(t *testing.T) {
	ds := new(mock.Store)

	for i, tc := range []struct {
		data     []map[string]string
		expected fleet.OperatingSystem
	}{
		{
			data: []map[string]string{
				{
					"name":           "macOS",
					"version":        "12.5",
					"major":          "12",
					"minor":          "5",
					"patch":          "0",
					"build":          "21G72",
					"arch":           "x86_64",
					"kernel_version": "21.6.0",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "macOS",
				Version:       "12.5.0",
				Arch:          "x86_64",
				KernelVersion: "21.6.0",
			},
		},
		// macOS with Rapid Security Response version
		{
			data: []map[string]string{
				{
					"name":           "macOS",
					"version":        "13.4.1",
					"major":          "13",
					"minor":          "4",
					"patch":          "1",
					"build":          "22F82",
					"arch":           "arm64",
					"kernel_version": "21.6.0",
					"extra":          "(c) ",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "macOS",
				Version:       "13.4.1 (c)",
				Arch:          "arm64",
				KernelVersion: "21.6.0",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "Ubuntu",
					"version":        "20.04.2 LTS (Focal Fossa)",
					"major":          "20",
					"minor":          "4",
					"patch":          "0",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "5.10.76-linuxkit",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "Ubuntu",
				Version:       "20.04.2 LTS",
				Arch:          "x86_64",
				KernelVersion: "5.10.76-linuxkit",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "Zorin OS",
					"version":        "18.1",
					"major":          "18",
					"minor":          "0",
					"patch":          "0",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "6.14.0-37-generic",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "Zorin OS",
				Version:       "18.1",
				Arch:          "x86_64",
				KernelVersion: "6.14.0-37-generic",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "CentOS Linux",
					"version":        "CentOS Linux release 7.9.2009 (Core)",
					"major":          "7",
					"minor":          "9",
					"patch":          "2009",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "5.10.76-linuxkit",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "CentOS Linux",
				Version:       "7.9.2009",
				Arch:          "x86_64",
				KernelVersion: "5.10.76-linuxkit",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "Debian GNU/Linux",
					"version":        "10 (buster)",
					"major":          "10",
					"minor":          "0",
					"patch":          "0",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "5.10.76-linuxkit",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "Debian GNU/Linux",
				Version:       "10.0.0",
				Arch:          "x86_64",
				KernelVersion: "5.10.76-linuxkit",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "CentOS Linux",
					"version":        "CentOS Linux release 7.9.2009 (Core)",
					"major":          "7",
					"minor":          "9",
					"patch":          "2009",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "5.10.76-linuxkit",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "CentOS Linux",
				Version:       "7.9.2009",
				Arch:          "x86_64",
				KernelVersion: "5.10.76-linuxkit",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "Arch Linux ARM",
					"version":        "",
					"major":          "1",
					"minor":          "2",
					"patch":          "3",
					"build":          "",
					"arch":           "aarch64",
					"kernel_version": "6.6.10-1-ARCH",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "Arch Linux",
				Version:       "1.2.3",
				Arch:          "aarch64",
				KernelVersion: "6.6.10-1-ARCH",
			},
		},
		{
			data: []map[string]string{
				{
					"name":           "Arch Linux",
					"version":        "",
					"major":          "1",
					"minor":          "2",
					"patch":          "3",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "6.6.10-1-ARCH",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "Arch Linux",
				Version:       "1.2.3",
				Arch:          "x86_64",
				KernelVersion: "6.6.10-1-ARCH",
			},
		},
		{
			// CachyOS is an Arch-based rolling-release distribution. It reports a
			// date-based VERSION_ID (parsed into major/minor/patch) but BUILD_ID=rolling,
			// so it gets its own row with a "rolling" version.
			data: []map[string]string{
				{
					"name":           "CachyOS Linux",
					"version":        "20260628.0.549485",
					"major":          "20260628",
					"minor":          "0",
					"patch":          "549485",
					"build":          "rolling",
					"arch":           "x86_64",
					"kernel_version": "6.16.3-2-cachyos",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "CachyOS Linux",
				Version:       "rolling",
				Arch:          "x86_64",
				KernelVersion: "6.16.3-2-cachyos",
			},
		},
		{
			// Omarchy is an Arch-based distribution. Unlike CachyOS it reports a
			// versioned BUILD_ID rather than "rolling", so its row has that version.
			data: []map[string]string{
				{
					"name":           "Omarchy",
					"version":        "4.0.0",
					"major":          "4",
					"minor":          "0",
					"patch":          "0",
					"build":          "4.0.0",
					"arch":           "x86_64",
					"kernel_version": "6.16.3-arch1-1",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "Omarchy",
				Version:       "4.0.0",
				Arch:          "x86_64",
				KernelVersion: "6.16.3-arch1-1",
			},
		},
		{
			// AMD Ryzen AI Developer Platform is a distinct Debian-based release, so
			// it keeps its own OS inventory row rather than aggregating onto Debian.
			data: []map[string]string{
				{
					"name":           "AMD Ryzen AI Developer Platform",
					"version":        "1 (rex)",
					"major":          "1",
					"minor":          "0",
					"patch":          "0",
					"build":          "",
					"arch":           "x86_64",
					"kernel_version": "6.18.44+rex+5-amd64",
				},
			},
			expected: fleet.OperatingSystem{
				Name:          "AMD Ryzen AI Developer Platform",
				Version:       "1.0.0",
				Arch:          "x86_64",
				KernelVersion: "6.18.44+rex+5-amd64",
			},
		},
	} {
		t.Run(tc.expected.Name, func(t *testing.T) {
			ds.UpdateHostOperatingSystemFunc = func(ctx context.Context, hostID uint, hostOS fleet.OperatingSystem) error {
				require.Equal(t, uint(i), hostID) //nolint:gosec // dismiss G115
				require.Equal(t, tc.expected, hostOS)
				return nil
			}

			err := directIngestOSUnixLike(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{ID: uint(i)}, //nolint:gosec // dismiss G115
				ds, tc.data)

			require.NoError(t, err)
			require.True(t, ds.UpdateHostOperatingSystemFuncInvoked)
			ds.UpdateHostOperatingSystemFuncInvoked = false
		})
	}
}

func TestDirectIngestSoftware(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := fleet.Host{ID: uint(1)}

	t.Run("ingesting installed software path", func(t *testing.T) {
		data := []map[string]string{
			{
				"name":              "Software 1",
				"version":           "12.5.0",
				"source":            "apps",
				"bundle_identifier": "com.bundle.com",
				"vendor":            "EvilCorp",
				"installed_path":    "",
			},
			{
				"name":              "Software 2",
				"version":           "0.0.1",
				"source":            "apps",
				"bundle_identifier": "coms.widgets.com",
				"vendor":            "widgets",
				"installed_path":    "/tmp/some_path",
			},
		}

		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			return nil, nil
		}

		t.Run("errors are reported back", func(t *testing.T) {
			ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
				return errors.New("some error")
			}
			require.Error(t, directIngestSoftware(ctx, logger, &host, ds, data), "some error")
			ds.UpdateHostSoftwareInstalledPathsFuncInvoked = false
		})

		t.Run("only entries with installed_path set are persisted", func(t *testing.T) {
			var calledWith map[string]fleet.ExecutableHashes
			ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
				calledWith = maps.Clone(sPaths)
				return nil
			}

			require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
			require.True(t, ds.UpdateHostSoftwareFuncInvoked)

			require.Len(t, calledWith, 1)
			require.Contains(t, strings.Join(maps.Keys(calledWith), " "), fmt.Sprintf("%s%s%s%s%s%s%s%s%s%s%s", data[1]["installed_path"], fleet.SoftwareFieldSeparator, "", fleet.SoftwareFieldSeparator, "", fleet.SoftwareFieldSeparator, "", fleet.SoftwareFieldSeparator, "", fleet.SoftwareFieldSeparator, data[1]["name"]))

			ds.UpdateHostSoftwareInstalledPathsFuncInvoked = false
		})
	})

	t.Run("ai_tool marker", func(t *testing.T) {
		data := []map[string]string{
			{"name": "Claude", "version": "1.2.4", "source": "apps", "bundle_identifier": "com.anthropic.claudefordesktop", "ai_tool": "1"},
			{"name": "Safari", "version": "18.0", "source": "apps", "bundle_identifier": "com.apple.Safari"},
			{"name": "github", "version": "", "source": "mcp_servers", "ai_tool": "1"},
		}
		var ingested []fleet.Software
		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			ingested = software
			return nil, nil
		}
		ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
			return nil
		}
		var marked []fleet.Software
		ds.MarkSoftwareAsAIToolFunc = func(ctx context.Context, software []fleet.Software) error {
			marked = software
			return nil
		}

		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		require.Len(t, ingested, 3)
		require.True(t, ptr.ValOrZero(ingested[0].AITool))
		require.False(t, ptr.ValOrZero(ingested[1].AITool))
		require.True(t, ptr.ValOrZero(ingested[2].AITool))
		require.True(t, ds.MarkSoftwareAsAIToolFuncInvoked)
		require.Equal(t, []fleet.Software{ingested[0], ingested[2]}, marked)
		first := ingested

		// No flagged rows, no call.
		ds.MarkSoftwareAsAIToolFuncInvoked = false
		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data[1:2]))
		require.False(t, ds.MarkSoftwareAsAIToolFuncInvoked)

		// Software the host already reports flagged needs no lookup.
		flaggedClaude, unflaggedGithub := first[0], first[2]
		unflaggedGithub.AITool = nil
		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			return &fleet.UpdateHostSoftwareDBResult{WasCurrInstalled: []fleet.Software{flaggedClaude, first[1], unflaggedGithub}}, nil
		}
		ds.MarkSoftwareAsAIToolFuncInvoked = false
		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		require.True(t, ds.MarkSoftwareAsAIToolFuncInvoked)
		require.Equal(t, []fleet.Software{first[2]}, marked)

		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			return &fleet.UpdateHostSoftwareDBResult{WasCurrInstalled: []fleet.Software{flaggedClaude, first[1], first[2]}}, nil
		}
		ds.MarkSoftwareAsAIToolFuncInvoked = false
		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		require.False(t, ds.MarkSoftwareAsAIToolFuncInvoked)

		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			return nil, nil
		}
		ds.MarkSoftwareAsAIToolFuncInvoked = false
		ds.MarkSoftwareAsAIToolFunc = func(ctx context.Context, software []fleet.Software) error {
			return errors.New("mark failed")
		}
		require.ErrorContains(t, directIngestSoftware(ctx, logger, &host, ds, data), "mark failed")
		ds.MarkSoftwareAsAIToolFunc = nil
		ds.MarkSoftwareAsAIToolFuncInvoked = false
		ds.UpdateHostSoftwareFuncInvoked = false
		ds.UpdateHostSoftwareInstalledPathsFuncInvoked = false
	})

	t.Run("vendor gets truncated", func(t *testing.T) {
		for _, tc := range []struct {
			data     []map[string]string
			expected string
		}{
			{
				data: []map[string]string{
					{
						"name":              "Software 1",
						"version":           "12.5",
						"source":            "My backyard",
						"bundle_identifier": "",
						"vendor":            "Fleet",
					},
				},
				expected: "Fleet",
			},
			{
				data: []map[string]string{
					{
						"name":              "Software 1",
						"version":           "12.5",
						"source":            "My backyard",
						"bundle_identifier": "",
						"vendor":            `oFZTwTV5WxJt02EVHEBcnhLzuJ8wnxKwfbabPWy7yTSiQbabEcAGDVmoXKZEZJLWObGD0cVfYptInHYgKjtDeDsBh2a8669EnyAqyBECXbFjSh1111`,
					},
				},
				expected: `oFZTwTV5WxJt02EVHEBcnhLzuJ8wnxKwfbabPWy7yTSiQbabEcAGDVmoXKZEZJLWObGD0cVfYptInHYgKjtDeDsBh2a8669EnyAqyBECXbFjSh1...`,
			},
		} {
			ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
				require.Len(t, software, 1)
				require.Equal(t, tc.expected, software[0].Vendor)
				return nil, nil
			}

			ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
				// NOP - This functionality is tested elsewhere
				return nil
			}

			require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, tc.data))
			require.True(t, ds.UpdateHostSoftwareFuncInvoked)
			ds.UpdateHostSoftwareFuncInvoked = false
		}
	})

	t.Run("cdhash_sha256", func(t *testing.T) {
		data := []map[string]string{
			{
				"name":              "Software 1",
				"version":           "12.5.0",
				"source":            "apps",
				"bundle_identifier": "com.bundle.com",
				"vendor":            "EvilCorp",

				"installed_path":    "/Applications/Software1.app",
				"team_identifier":   "corp1",
				"cdhash_sha256":     "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
				"executable_sha256": "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890",
				"executable_path":   "/Applications/Software1.app/Contents/MacOS/Software1",
			},
			{
				"name":              "Software 2",
				"version":           "0.0.1",
				"source":            "apps",
				"bundle_identifier": "coms.widgets.com",
				"vendor":            "widgets",

				"team_identifier": "corp2",
				"installed_path":  "/Applications/Software2.app",
			},
		}
		var dataAsSoftware []fleet.Software
		for _, entry := range data {
			software := fleet.Software{
				Name:             entry["name"],
				Version:          entry["version"],
				Source:           entry["source"],
				BundleIdentifier: entry["bundle_identifier"],
				Vendor:           entry["vendor"],
			}
			dataAsSoftware = append(dataAsSoftware, software)
		}

		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			return nil, nil
		}
		ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
			require.Len(t, sPaths, 2)
			require.Contains(t, sPaths,
				fmt.Sprintf(
					"%s%s%s%s%s%s%s%s%s%s%s",
					data[0]["installed_path"],
					fleet.SoftwareFieldSeparator,
					data[0]["team_identifier"],
					fleet.SoftwareFieldSeparator,
					data[0]["cdhash_sha256"],
					fleet.SoftwareFieldSeparator,
					data[0]["executable_sha256"],
					fleet.SoftwareFieldSeparator,
					data[0]["executable_path"],
					fleet.SoftwareFieldSeparator,
					dataAsSoftware[0].ToUniqueStr(),
				),
			)
			require.Contains(t, sPaths,
				fmt.Sprintf(
					"%s%s%s%s%s%s%s%s%s%s%s",
					data[1]["installed_path"],
					fleet.SoftwareFieldSeparator,
					data[1]["team_identifier"],
					fleet.SoftwareFieldSeparator,
					"",
					fleet.SoftwareFieldSeparator,
					"",
					fleet.SoftwareFieldSeparator,
					"",
					fleet.SoftwareFieldSeparator,
					dataAsSoftware[1].ToUniqueStr(),
				),
			)
			return nil
		}

		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		require.True(t, ds.UpdateHostSoftwareInstalledPathsFuncInvoked)
		ds.UpdateHostSoftwareInstalledPathsFuncInvoked = false
	})

	t.Run("homebrew keg with several executables", func(t *testing.T) {
		const kegPath = "/opt/homebrew/Cellar/git"
		binaries := []string{"git", "git-shell", "git-upload-pack"}

		var data []map[string]string
		for _, binary := range binaries {
			data = append(data, map[string]string{
				"name":              "git",
				"version":           "2.46.0",
				"source":            "homebrew_packages",
				"installed_path":    kegPath,
				"executable_path":   kegPath + "/2.46.0/bin/" + binary,
				"executable_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(binary))),
			})
		}
		keg := fleet.Software{Name: "git", Version: "2.46.0", Source: "homebrew_packages"}

		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			// The fanned out rows all describe the same software.
			require.Len(t, software, len(binaries))
			for _, s := range software {
				require.Equal(t, keg.ToUniqueStr(), s.ToUniqueStr())
			}
			return nil, nil
		}
		ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
			// ... but each one is its own installed path row, differing only in the executable.
			require.Len(t, sPaths, len(binaries))
			for _, row := range data {
				require.Contains(t, sPaths, fleet.HostSoftwareInstalledPathKey{
					InstalledPath:     kegPath,
					ExecutableSHA256:  row["executable_sha256"],
					ExecutablePath:    row["executable_path"],
					SoftwareUniqueStr: keg.ToUniqueStr(),
				}.String())
			}
			return nil
		}

		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		require.True(t, ds.UpdateHostSoftwareFuncInvoked)
		require.True(t, ds.UpdateHostSoftwareInstalledPathsFuncInvoked)
		ds.UpdateHostSoftwareFuncInvoked = false
		ds.UpdateHostSoftwareInstalledPathsFuncInvoked = false
	})

	t.Run("all software columns are copied properly", func(t *testing.T) {
		data := []map[string]string{
			{
				"name":              "Test Software",
				"version":           "1.2.3",
				"source":            "chrome_extensions",
				"vendor":            "Test Vendor",
				"installed_path":    "/Applications/TestSoftware.app",
				"release":           "1.0",
				"arch":              "x86_64",
				"bundle_identifier": "com.test.software",
				"extension_id":      "ext123",
				"extension_for":     "chrome",
				"last_opened_at":    "1672574400",
			},
		}

		var capturedSoftware []fleet.Software
		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			capturedSoftware = make([]fleet.Software, len(software))
			copy(capturedSoftware, software)
			return nil, nil
		}

		ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
			return nil
		}

		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		require.True(t, ds.UpdateHostSoftwareFuncInvoked)
		require.Len(t, capturedSoftware, 1)

		software := capturedSoftware[0]

		// Verify all columns from lines 1838-1848 are properly copied
		assert.Equal(t, "Test Software", software.Name)
		assert.Equal(t, "1.2.3", software.Version)
		assert.Equal(t, "chrome_extensions", software.Source)
		assert.Equal(t, "Test Vendor", software.Vendor)
		assert.Equal(t, "1.0", software.Release)
		assert.Equal(t, "x86_64", software.Arch)
		assert.Equal(t, "com.test.software", software.BundleIdentifier)
		assert.Equal(t, "ext123", software.ExtensionID)
		assert.Equal(t, "chrome", software.ExtensionFor)

		// Verify last_opened_at is properly parsed and set
		require.NotNil(t, software.LastOpenedAt)
		expectedTime := time.Unix(1672574400, 0).UTC()
		assert.True(t, software.LastOpenedAt.Equal(expectedTime))

		ds.UpdateHostSoftwareFuncInvoked = false
	})

	t.Run("rpm epoch", func(t *testing.T) {
		data := []map[string]string{
			{"name": "mod_ssl", "version": "2.4.62", "release": "13.el9_8.6", "arch": "x86_64", "source": "rpm_packages", "epoch": "1"},
			{"name": "httpd", "version": "2.4.62", "release": "13.el9_8.6", "arch": "x86_64", "source": "rpm_packages", "epoch": ""},
		}

		var got []fleet.Software
		ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
			got = software
			return nil, nil
		}
		ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
			return nil
		}

		require.NoError(t, directIngestSoftware(ctx, logger, &host, ds, data))
		epochs := map[string]*uint32{}
		for _, sw := range got {
			epochs[sw.Name] = sw.Epoch
		}
		require.Equal(t, map[string]*uint32{"mod_ssl": new(uint32(1)), "httpd": nil}, epochs)
	})
}

func TestDirectIngestUsersManagedLocalAccount(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	baseRows := []map[string]string{
		{"uid": "501", "username": "alice", "type": "standard", "groupname": "staff", "shell": "/bin/zsh", "uuid": "alice-uuid"},
		{"uid": "502", "username": "_fleetadmin", "type": "standard", "groupname": "staff", "shell": "/bin/zsh", "uuid": "fleetadmin-uuid"},
	}

	t.Run("darwin with row and NULL account_uuid -> captures uuid, excludes from host_users", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return "", "", nil
		}

		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			assert.Equal(t, "host-uuid", hostUUID)
			return nil, nil
		}
		ds.SetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID, accountUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "fleetadmin-uuid", accountUUID)
			return nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error {
			require.Len(t, users, 1)
			assert.Equal(t, "alice", users[0].Username)
			return nil
		}

		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, baseRows))
		assert.True(t, ds.GetManagedLocalAccountUUIDFuncInvoked)
		assert.True(t, ds.SetManagedLocalAccountUUIDFuncInvoked)
		assert.True(t, ds.SaveHostUsersFuncInvoked)
	})

	t.Run("darwin with row and different account_uuid -> captures uuid, excludes from host_users", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return "", "", nil
		}

		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			assert.Equal(t, "host-uuid", hostUUID)
			return new("some-uuid"), nil
		}
		ds.SetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID, accountUUID string) error {
			assert.Equal(t, "host-uuid", hostUUID)
			assert.Equal(t, "fleetadmin-uuid", accountUUID)
			return nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error {
			require.Len(t, users, 1)
			assert.Equal(t, "alice", users[0].Username)
			return nil
		}

		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, baseRows))
		assert.True(t, ds.GetManagedLocalAccountUUIDFuncInvoked)
		assert.True(t, ds.SetManagedLocalAccountUUIDFuncInvoked)
		assert.True(t, ds.SaveHostUsersFuncInvoked)
	})

	t.Run("darwin with row and existing account_uuid -> no Set call", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return "", "", nil
		}
		existing := "fleetadmin-uuid"

		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			return &existing, nil
		}
		ds.SetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID, accountUUID string) error {
			t.Fatalf("SetManagedLocalAccountUUID should not be called when account_uuid already set")
			return nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error { return nil }

		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, baseRows))
		assert.True(t, ds.GetManagedLocalAccountUUIDFuncInvoked)
		assert.False(t, ds.SetManagedLocalAccountUUIDFuncInvoked)
	})

	t.Run("darwin with no row -> no Set call", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return "", "", nil
		}
		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			return nil, common_mysql.NotFound("ManagedLocalAccount")
		}
		ds.SetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID, accountUUID string) error {
			t.Fatalf("SetManagedLocalAccountUUID should not be called when no row exists")
			return nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error { return nil }

		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, baseRows))
		assert.True(t, ds.GetManagedLocalAccountUUIDFuncInvoked)
		assert.False(t, ds.SetManagedLocalAccountUUIDFuncInvoked)
	})

	t.Run("darwin without _fleetadmin row -> no Get/Set calls", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return "", "", nil
		}
		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			t.Fatalf("GetManagedLocalAccountUUID should not be called when _fleetadmin is absent")
			return nil, nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error { return nil }

		rows := []map[string]string{
			{"uid": "501", "username": "alice", "type": "standard", "groupname": "staff", "shell": "/bin/zsh", "uuid": "alice-uuid"},
		}
		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, rows))
		assert.False(t, ds.GetManagedLocalAccountUUIDFuncInvoked)
		assert.False(t, ds.SetManagedLocalAccountUUIDFuncInvoked)
	})

	t.Run("non-darwin -> no Get/Set calls even when _fleetadmin present", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "linux"}

		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			t.Fatalf("GetManagedLocalAccountUUID should not be called on non-darwin")
			return nil, nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error {
			// _fleetadmin is not skipped on non-darwin (guard is darwin-only),
			// so it passes through unchanged.
			require.Len(t, users, 2)
			return nil
		}

		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, baseRows))
		assert.False(t, ds.GetManagedLocalAccountUUIDFuncInvoked)
	})

	t.Run("darwin Get error -> ingest still succeeds, no Set call", func(t *testing.T) {
		ds := new(mock.Store)
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return "", "", nil
		}

		ds.GetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID string) (*string, error) {
			return nil, errors.New("boom")
		}
		ds.SetManagedLocalAccountUUIDFunc = func(ctx context.Context, hostUUID, accountUUID string) error {
			t.Fatalf("SetManagedLocalAccountUUID should not be called after Get error")
			return nil
		}
		ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error { return nil }

		require.NoError(t, directIngestUsers(t.Context(), logger, host, ds, baseRows))
	})
}

func TestIngestKubequeryInfo(t *testing.T) {
	err := ingestKubequeryInfo(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{}, nil)
	require.Error(t, err)
	err = ingestKubequeryInfo(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{}, []map[string]string{})
	require.Error(t, err)
	err = ingestKubequeryInfo(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{}, []map[string]string{
		{
			"cluster_name": "foo",
		},
	})
	require.NoError(t, err)
}

func TestDirectDiskEncryption(t *testing.T) {
	ds := new(mock.Store)
	var expectEncrypted bool
	ds.SetOrUpdateHostDisksEncryptionFunc = func(ctx context.Context, id uint, encrypted bool, bitlockerProtectionStatus *int) error {
		assert.Equal(t, expectEncrypted, encrypted)
		return nil
	}

	host := fleet.Host{
		ID: 1,
	}

	// set to true (osquery returned a row)
	expectEncrypted = true
	err := directIngestDiskEncryption(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
		{"col1": "1"},
	})
	require.NoError(t, err)
	require.True(t, ds.SetOrUpdateHostDisksEncryptionFuncInvoked)
	ds.SetOrUpdateHostDisksEncryptionFuncInvoked = false

	// set to false (osquery returned nothing)
	expectEncrypted = false
	err = directIngestDiskEncryption(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{})
	require.NoError(t, err)
	require.True(t, ds.SetOrUpdateHostDisksEncryptionFuncInvoked)
	ds.SetOrUpdateHostDisksEncryptionFuncInvoked = false
}

// TestUsesMacOSDiskEncryptionQueryDoesNotGateOnSecureToken guards against reintroducing
// the user_uuid predicate that caused https://github.com/fleetdm/fleet/issues/45369.
// In the post-ADE window the disk_encryption.user_uuid column can be empty while
// FileVault is on; filtering on it makes the host appear unencrypted and blocks
// recovery-key escrow until the user logs out/in.
func TestUsesMacOSDiskEncryptionQueryDoesNotGateOnSecureToken(t *testing.T) {
	require.NotContains(t, usesMacOSDiskEncryptionQuery, "user_uuid",
		"usesMacOSDiskEncryptionQuery must not filter on user_uuid; see issue #45369")
	require.Contains(t, usesMacOSDiskEncryptionQuery, "filevault_status = 'on'")
}

func TestDirectIngestDiskEncryptionWindows(t *testing.T) {
	ds := new(mock.Store)
	var gotEncrypted bool
	var gotProtectionStatus *int
	ds.SetOrUpdateHostDisksEncryptionFunc = func(ctx context.Context, id uint, encrypted bool, bitlockerProtectionStatus *int) error {
		gotEncrypted = encrypted
		gotProtectionStatus = bitlockerProtectionStatus
		return nil
	}

	host := fleet.Host{ID: 1}

	t.Run("no rows = not encrypted", func(t *testing.T) {
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{})
		require.NoError(t, err)
		assert.False(t, gotEncrypted)
		assert.Nil(t, gotProtectionStatus)
	})

	t.Run("fully encrypted and protection on", func(t *testing.T) {
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"conversion_status": strconv.Itoa(fleet.BitLockerConversionStatusFullyEncrypted), "protection_status": strconv.Itoa(fleet.BitLockerProtectionStatusOn)},
		})
		require.NoError(t, err)
		assert.True(t, gotEncrypted)
		require.NotNil(t, gotProtectionStatus)
		assert.Equal(t, fleet.BitLockerProtectionStatusOn, *gotProtectionStatus)
	})

	t.Run("fully decrypted", func(t *testing.T) {
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"conversion_status": strconv.Itoa(fleet.BitLockerConversionStatusFullyDecrypted), "protection_status": strconv.Itoa(fleet.BitLockerProtectionStatusOff)},
		})
		require.NoError(t, err)
		assert.False(t, gotEncrypted)
		require.NotNil(t, gotProtectionStatus)
		assert.Equal(t, fleet.BitLockerProtectionStatusOff, *gotProtectionStatus)
	})

	t.Run("in-progress conversion statuses are not encrypted", func(t *testing.T) {
		for _, cs := range []int{2, 3, 4, 5} { // encrypting, decrypting, encryption paused, decryption paused
			err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
				{"conversion_status": strconv.Itoa(cs), "protection_status": strconv.Itoa(fleet.BitLockerProtectionStatusOff)},
			})
			require.NoError(t, err)
			assert.False(t, gotEncrypted, "conversion_status=%d should not be treated as encrypted", cs)
		}
	})

	t.Run("fully encrypted but protection off", func(t *testing.T) {
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"conversion_status": strconv.Itoa(fleet.BitLockerConversionStatusFullyEncrypted), "protection_status": strconv.Itoa(fleet.BitLockerProtectionStatusOff)},
		})
		require.NoError(t, err)
		assert.True(t, gotEncrypted)
		require.NotNil(t, gotProtectionStatus)
		assert.Equal(t, fleet.BitLockerProtectionStatusOff, *gotProtectionStatus)
	})

	t.Run("protection status unknown normalized to nil", func(t *testing.T) {
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"conversion_status": strconv.Itoa(fleet.BitLockerConversionStatusFullyEncrypted), "protection_status": strconv.Itoa(fleet.BitLockerProtectionStatusUnknown)},
		})
		require.NoError(t, err)
		assert.True(t, gotEncrypted)
		assert.Nil(t, gotProtectionStatus, "unknown protection status should be normalized to nil")
	})

	t.Run("invalid conversion_status returns error", func(t *testing.T) {
		ds.SetOrUpdateHostDisksEncryptionFuncInvoked = false
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"conversion_status": "bad", "protection_status": "1"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parsing bitlocker conversion_status")
		assert.False(t, ds.SetOrUpdateHostDisksEncryptionFuncInvoked, "should not update DB on parse error")
	})

	t.Run("invalid protection_status returns error", func(t *testing.T) {
		ds.SetOrUpdateHostDisksEncryptionFuncInvoked = false
		err := directIngestDiskEncryptionWindows(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
			{"conversion_status": "1", "protection_status": "bad"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parsing bitlocker protection_status")
		assert.False(t, ds.SetOrUpdateHostDisksEncryptionFuncInvoked, "should not update DB on parse error")
	})
}

func TestDirectIngestDiskEncryptionLinux(t *testing.T) {
	ds := new(mock.Store)
	var expectEncrypted bool
	ds.SetOrUpdateHostDisksEncryptionFunc = func(ctx context.Context, id uint, encrypted bool, bitlockerProtectionStatus *int) error {
		assert.Equal(t, expectEncrypted, encrypted)
		return nil
	}
	host := fleet.Host{
		ID: 1,
	}

	expectEncrypted = false
	err := directIngestDiskEncryptionLinux(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{})
	require.NoError(t, err)
	require.True(t, ds.SetOrUpdateHostDisksEncryptionFuncInvoked)
	ds.SetOrUpdateHostDisksEncryptionFuncInvoked = false

	expectEncrypted = true
	err = directIngestDiskEncryptionLinux(t.Context(), slog.New(slog.DiscardHandler), &host, ds, []map[string]string{
		{"path": "/etc/hosts", "encrypted": "0"},
		{"path": "/tmp", "encrypted": "0"},
		{"path": "/", "encrypted": "1"},
	})
	require.NoError(t, err)
	require.True(t, ds.SetOrUpdateHostDisksEncryptionFuncInvoked)

	// composefs (bootc): "/" is an overlay with no row, and the root filesystem is at /sysroot.
	for _, tc := range []struct {
		name     string
		rows     []map[string]string
		expected bool
	}{
		{
			name: "composefs, encrypted /sysroot",
			rows: []map[string]string{
				{"path": "/sysroot", "encrypted": "1"},
				{"path": "/var", "encrypted": "1"},
				{"path": "/boot", "encrypted": "0"},
			},
			expected: true,
		},
		{
			name:     "composefs, unencrypted /sysroot",
			rows:     []map[string]string{{"path": "/sysroot", "encrypted": "0"}},
			expected: false,
		},
		{
			name: "an unencrypted / wins over /sysroot",
			rows: []map[string]string{
				{"path": "/", "encrypted": "0"},
				{"path": "/sysroot", "encrypted": "1"},
			},
			expected: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			var got *bool
			ds.SetOrUpdateHostDisksEncryptionFunc = func(ctx context.Context, id uint, encrypted bool, bitlockerProtectionStatus *int) error {
				got = &encrypted
				return nil
			}
			err := directIngestDiskEncryptionLinux(t.Context(), slog.New(slog.DiscardHandler), &host, ds, tc.rows)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Equal(t, tc.expected, *got)
		})
	}
}

// TestDiskSpaceUnixRootFilesystem runs disk_space_unix against sqlite, which osquery embeds, to check
// which mount it reports: "/", unless "/" is a composefs overlay and the root filesystem is at /sysroot.
func TestDiskSpaceUnixRootFilesystem(t *testing.T) {
	query := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, nil, nil)["disk_space_unix"].Query

	type mount struct {
		path, typ, device                   string
		blocks, blocksAvailable, blocksSize int64
	}
	for _, tc := range []struct {
		name          string
		mounts        []mount
		expectedTotal string
	}{
		{
			name:          "ext4 /",
			mounts:        []mount{{"/", "ext4", "/dev/sda2", 25_000_000, 10_000_000, 4096}},
			expectedTotal: "102.4",
		},
		{
			name: "composefs / with the root filesystem at /sysroot",
			mounts: []mount{
				{"/", "overlay", "composefs:abc", 2_500, 0, 4096},
				{"/sysroot", "ext4", "/dev/mapper/root", 10_000_000, 8_000_000, 4096},
			},
			expectedTotal: "40.96",
		},
		{
			name:          "overlay / with no /sysroot, as in a container",
			mounts:        []mount{{"/", "overlay", "overlay", 25_000_000, 10_000_000, 4096}},
			expectedTotal: "102.4",
		},
		{
			name: "ext4 / wins over /sysroot",
			mounts: []mount{
				{"/", "ext4", "/dev/sda2", 25_000_000, 10_000_000, 4096},
				{"/sysroot", "ext4", "/dev/sdb1", 10_000_000, 8_000_000, 4096},
			},
			expectedTotal: "102.4",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open("sqlite3", ":memory:")
			require.NoError(t, err)
			defer db.Close()

			_, err = db.Exec(`CREATE TABLE mounts (path TEXT, type TEXT, device TEXT, blocks INTEGER, blocks_available INTEGER, blocks_size INTEGER)`)
			require.NoError(t, err)
			for _, m := range tc.mounts {
				_, err = db.Exec(`INSERT INTO mounts VALUES (?, ?, ?, ?, ?, ?)`, m.path, m.typ, m.device, m.blocks, m.blocksAvailable, m.blocksSize)
				require.NoError(t, err)
			}

			var percentAvailable, gigsAvailable, gigsTotal string
			var gigsAll sql.NullString
			require.NoError(t, db.QueryRow(query).Scan(&percentAvailable, &gigsAvailable, &gigsTotal, &gigsAll))
			require.Equal(t, tc.expectedTotal, gigsTotal)
		})
	}
}

func TestDirectIngestDiskEncryptionKeyDarwinSameKeyNewEnvelope(t *testing.T) {
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	newHost := func() *fleet.Host { return &fleet.Host{ID: 1, Platform: "darwin"} }

	caCert, caKey, err := apple_mdm.NewSCEPCACertKey()
	require.NoError(t, err)
	caCertPEM := tokenpki.PEMCertificate(caCert.Raw)
	caKeyPEM := tokenpki.PEMRSAPrivateKey(caKey)
	encrypt := func(plain string) string {
		b, err := pkcs7.Encrypt([]byte(plain), []*x509.Certificate{caCert})
		require.NoError(t, err)
		return base64.StdEncoding.EncodeToString(b)
	}
	storedBlob := encrypt("AAAA-BBBB")

	newDS := func(stored *fleet.HostDiskEncryptionKey) *mock.Store {
		ds := new(mock.Store)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{MDM: fleet.MDM{MacOSSettings: fleet.MacOSSettings{
				EnableEscrowDiskEncryptionKey: optjson.SetBool(true),
			}}}, nil
		}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) { return true, nil }
		ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
			return stored, nil
		}
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, _ []fleet.MDMAssetName, _ sqlx.QueryerContext,
		) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
				fleet.MDMAssetCACert: {Name: fleet.MDMAssetCACert, Value: caCertPEM},
				fleet.MDMAssetCAKey:  {Name: fleet.MDMAssetCAKey, Value: caKeyPEM},
			}, nil
		}
		ds.GetAllMDMConfigAssetsByNameIncludingDeletedFunc = func(ctx context.Context, _ []fleet.MDMAssetName) ([]fleet.MDMConfigAsset, error) {
			return []fleet.MDMConfigAsset{{Name: fleet.MDMAssetCACert, Value: caCertPEM}}, nil
		}
		ds.ReplaceHostDiskEncryptionKeyBlobFunc = func(ctx context.Context, hostID uint, currentBase64Encrypted, newBase64Encrypted string) (bool, error) {
			return true, nil
		}
		ds.SetOrUpdateHostDiskEncryptionKeyFunc = func(ctx context.Context, h *fleet.Host, key, clientError string, decryptable *bool) (bool, error) {
			return true, nil
		}
		return ds
	}
	filevaultPRK := func(blob string) []map[string]string {
		return []map[string]string{{"filevault_key": blob, "encrypted": "1"}}
	}
	fileLines := func(blob string) []map[string]string {
		raw, err := base64.StdEncoding.DecodeString(blob)
		require.NoError(t, err)
		return []map[string]string{{"hex_line": hex.EncodeToString(raw), "encrypted": "1"}}
	}

	for _, tc := range []struct {
		name   string
		ingest func(ctx context.Context, logger *slog.Logger, host *fleet.Host, ds fleet.Datastore, rows []map[string]string) error
		rows   func(blob string) []map[string]string
	}{
		{"filevault_prk", directIngestDiskEncryptionKeyFileDarwin, filevaultPRK},
		{"file_lines", directIngestDiskEncryptionKeyFileLinesDarwin, fileLines},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("same plaintext replaces the blob in place", func(t *testing.T) {
				ds := newDS(&fleet.HostDiskEncryptionKey{Base64Encrypted: storedBlob, Decryptable: new(true)})
				incoming := encrypt("AAAA-BBBB")
				var replaced string
				ds.ReplaceHostDiskEncryptionKeyBlobFunc = func(ctx context.Context, hostID uint, currentBase64Encrypted, newBase64Encrypted string) (bool, error) {
					require.Equal(t, storedBlob, currentBase64Encrypted, "the swap is conditional on the compared blob")
					replaced = newBase64Encrypted
					return true, nil
				}
				h := newHost()
				require.NoError(t, tc.ingest(ctx, logger, h, ds, tc.rows(incoming)))
				require.Equal(t, incoming, replaced)
				require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
				require.False(t, h.DiskEncryptionKeyEscrowed)
			})

			t.Run("different plaintext is a new key", func(t *testing.T) {
				ds := newDS(&fleet.HostDiskEncryptionKey{Base64Encrypted: storedBlob, Decryptable: new(true)})
				h := newHost()
				require.NoError(t, tc.ingest(ctx, logger, h, ds, tc.rows(encrypt("CCCC-DDDD"))))
				require.False(t, ds.ReplaceHostDiskEncryptionKeyBlobFuncInvoked)
				require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
				require.True(t, h.DiskEncryptionKeyEscrowed)
			})

			t.Run("unverified stored key skips the comparison", func(t *testing.T) {
				for _, decryptable := range []*bool{nil, new(false)} {
					ds := newDS(&fleet.HostDiskEncryptionKey{Base64Encrypted: storedBlob, Decryptable: decryptable})
					require.NoError(t, tc.ingest(ctx, logger, newHost(), ds, tc.rows(encrypt("AAAA-BBBB"))))
					require.False(t, ds.GetAllMDMConfigAssetsByNameFuncInvoked)
					require.False(t, ds.ReplaceHostDiskEncryptionKeyBlobFuncInvoked)
					require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
				}
			})

			t.Run("undecryptable report falls through to the normal path", func(t *testing.T) {
				ds := newDS(&fleet.HostDiskEncryptionKey{Base64Encrypted: storedBlob, Decryptable: new(true)})
				garbage := base64.StdEncoding.EncodeToString([]byte("not a cms envelope"))
				require.NoError(t, tc.ingest(ctx, logger, newHost(), ds, tc.rows(garbage)))
				require.False(t, ds.ReplaceHostDiskEncryptionKeyBlobFuncInvoked)
				require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
			})
		})
	}
}

func TestDirectIngestDiskEncryptionKeyDarwin(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := &fleet.Host{ID: 1, Platform: "darwin"}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(true),
				MacOSSettings: fleet.MacOSSettings{
					EnableDiskEncryption:          optjson.SetBool(true),
					EnableEscrowDiskEncryptionKey: optjson.SetBool(true),
				},
			},
		}, nil
	}

	// Default to connected to Fleet MDM; the dedicated subtest below overrides this.
	ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) {
		return true, nil
	}
	ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
		return nil, &notFoundErrorForTest{}
	}

	var wantKey string

	mockFileLines := func(wantKey string, wantEncrypted string) []map[string]string {
		var output []map[string]string
		scanner := bufio.NewScanner(bytes.NewBuffer([]byte(wantKey)))
		scanner.Split(bufio.ScanLines)

		for scanner.Scan() {
			line := scanner.Text()
			item := make(map[string]string)
			item["hex_line"] = hex.EncodeToString([]byte(line))
			item["encrypted"] = wantEncrypted
			output = append(output, item)
		}
		return output
	}

	mockFilevaultPRK := func(wantKey string, wantEncrypted string) []map[string]string {
		return []map[string]string{
			{"filevault_key": base64.StdEncoding.EncodeToString([]byte(wantKey)), "encrypted": wantEncrypted},
		}
	}

	ds.SetOrUpdateHostDiskEncryptionKeyFunc = func(ctx context.Context, incomingHost *fleet.Host, encryptedBase64Key, clientError string,
		decryptable *bool,
	) (bool, error) {
		if base64.StdEncoding.EncodeToString([]byte(wantKey)) != encryptedBase64Key {
			return false, errors.New("key mismatch")
		}
		if host.ID != incomingHost.ID {
			return false, errors.New("host ID mismatch")
		}
		if encryptedBase64Key == "" && (decryptable == nil || *decryptable == true) {
			return false, errors.New("decryptable should be false if the key is empty")
		}
		return false, nil
	}

	t.Run("host not connected to Fleet MDM", func(t *testing.T) {
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) {
			return false, nil
		}
		defer func() {
			ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) {
				return true, nil
			}
		}()

		// A host that isn't enrolled in Fleet's MDM must not have its key escrowed,
		// even with an encrypted disk and a key present (e.g. left over from a prior MDM).
		err := directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds,
			[]map[string]string{{"encrypted": "1", "hex_line": hex.EncodeToString([]byte("prk"))}})
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, mockFilevaultPRK("prk", "1"))
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
	})

	t.Run("empty key", func(t *testing.T) {
		err := directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds, []map[string]string{})
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, []map[string]string{})
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)

		err = directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds, []map[string]string{{"encrypted": "0"}})
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, []map[string]string{{"encrypted": "0"}})
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)

		err = directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds, []map[string]string{{"encrypted": "1"}})
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, []map[string]string{{"encrypted": "1"}})
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false

		err = directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds, []map[string]string{{"encrypted": "1", "hex_line": ""}})
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, []map[string]string{{"encrypted": "1", "filevault_key": ""}})
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false
	})

	t.Run("key contains new lines and carriage return", func(t *testing.T) {
		wantKey = "This is only a \n\r\n\n test."

		err := directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds, mockFileLines(wantKey, "1"))
		// it is a known limitation with the current file_lines implementation that causes this to fail
		// because it relies on bufio.ScanLines, which drops "\r" from "\r\n"
		require.ErrorContains(t, err, "key mismatch")
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, mockFilevaultPRK(wantKey, "1"))
		// filevault_prk does not have the scan lines limitation
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false
	})

	t.Run("key contains new lines", func(t *testing.T) {
		wantKey = "This is only a \n\n\n test."

		err := directIngestDiskEncryptionKeyFileLinesDarwin(ctx, logger, host, ds, mockFileLines(wantKey, "1"))
		// new lines are not a problem if they are not preceded by carriage return
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false

		err = directIngestDiskEncryptionKeyFileDarwin(ctx, logger, host, ds, mockFilevaultPRK(wantKey, "1"))
		// filevault_prk does not have the scan lines limitation
		require.NoError(t, err)
		require.True(t, ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked)
		ds.SetOrUpdateHostDiskEncryptionKeyFuncInvoked = false
	})
}

func TestDirectIngestHostMacOSProfiles(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	h := &fleet.Host{ID: 1}

	toRows := func(profs []*fleet.HostMacOSProfile) []map[string]string {
		rows := make([]map[string]string, len(profs))
		for i, p := range profs {
			rows[i] = map[string]string{
				"identifier":   p.Identifier,
				"display_name": p.DisplayName,
				"install_date": p.InstallDate.Format("2006-01-02 15:04:05 -0700"),
			}
		}
		return rows
	}

	var installedProfiles []*fleet.HostMacOSProfile
	ds.GetHostMDMProfilesExpectedForVerificationFunc = func(ctx context.Context, host *fleet.Host) (map[string]*fleet.ExpectedMDMProfile, error) {
		require.Equal(t, h.ID, host.ID)
		expected := make(map[string]*fleet.ExpectedMDMProfile, len(installedProfiles))
		for _, p := range installedProfiles {
			expected[p.Identifier] = &fleet.ExpectedMDMProfile{
				Identifier:          p.Identifier,
				EarliestInstallDate: p.InstallDate,
			}
		}
		return expected, nil
	}
	ds.UpdateHostMDMProfilesVerificationFunc = func(ctx context.Context, host *fleet.Host, toVerify, toFailed, toRetry []string) error {
		require.Equal(t, h.UUID, host.UUID)
		require.Equal(t, len(installedProfiles), len(toVerify))
		require.Len(t, toFailed, 0)
		require.Len(t, toRetry, 0)
		for _, p := range installedProfiles {
			require.Contains(t, toVerify, p.Identifier)
		}
		return nil
	}

	// expect no error: happy path
	installedProfiles = []*fleet.HostMacOSProfile{
		{
			Identifier:  "com.example.test",
			DisplayName: "Test Profile",
			InstallDate: time.Now().Truncate(time.Second),
		},
	}
	rows := toRows(installedProfiles)
	require.NoError(t, directIngestMacOSProfiles(ctx, logger, h, ds, rows))

	// expect no error: identifer or display name is empty
	installedProfiles = append(installedProfiles, &fleet.HostMacOSProfile{
		Identifier:  "",
		DisplayName: "",
		InstallDate: time.Now().Truncate(time.Second),
	})
	rows = toRows(installedProfiles)
	require.NoError(t, directIngestMacOSProfiles(ctx, logger, h, ds, rows))

	// expect no error: empty rows
	require.NoError(t, directIngestMacOSProfiles(ctx, logger, h, ds, []map[string]string{}))

	// expect no error: locale-formatted install dates (12-hour with AM/PM and a
	// narrow no-break space) as emitted by `/usr/bin/profiles` on macOS 14+
	fixedInstall := time.Date(2026, 4, 10, 16, 25, 20, 0, time.UTC)
	for i := range installedProfiles {
		installedProfiles[i].InstallDate = fixedInstall
	}
	rows = toRows(installedProfiles)
	for _, row := range rows {
		row["install_date"] = "2026-04-10 4:25:20\u202fPM +0000"
	}
	require.NoError(t, directIngestMacOSProfiles(ctx, logger, h, ds, rows))

	// expect error: unrecognized install date format
	rows[0]["install_date"] = time.Now().Format(time.UnixDate)
	require.ErrorContains(t, directIngestMacOSProfiles(ctx, logger, h, ds, rows), "unsupported install_date format")
}

func TestBuildConfigProfilesMacOSQueryQuotesUsername(t *testing.T) {
	cases := []struct {
		username string
		want     string
	}{
		{"alice", `username = 'alice' AND`},
		{"o'brien", `username = 'o''brien' AND`},
		{`alice" OR 1=1 OR --`, `username = 'alice" OR 1=1 OR --' AND`},
		{`a\" OR 1=1 --`, `username = 'a\" OR 1=1 --' AND`},
		{"alice' OR 1=1 OR '", `username = 'alice'' OR 1=1 OR ''' AND`},
	}
	for _, c := range cases {
		ds := new(mock.Store)
		ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
			return c.username, "user-uuid", nil
		}
		query, ok := buildConfigProfilesMacOSQuery(t.Context(), slog.New(slog.DiscardHandler), &fleet.Host{UUID: "host-uuid"}, ds)
		require.True(t, ok)
		require.Contains(t, query, c.want, c.username)
	}
}

func TestParseMacOSProfileInstallDate(t *testing.T) {
	const (
		nnbsp = "\u202f" // narrow no-break space (U+202F), emitted by macOS 14+ before AM/PM
		nbsp  = "\u00a0" // no-break space (U+00A0)
	)

	mustUTC := func(s string) time.Time {
		ts, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return ts
	}

	for _, tc := range []struct {
		name    string
		input   string
		want    time.Time
		wantErr bool
	}{
		{
			name:  "24-hour NSDate.description (common case)",
			input: "2026-04-10 16:25:38 +0000",
			want:  mustUTC("2026-04-10T16:25:38Z"),
		},
		{
			// verbatim from a customer's `SELECT * FROM macos_profiles` output
			name:  "12-hour PM with narrow no-break space (macOS 14+)",
			input: "2026-04-10 4:25:20" + nnbsp + "PM +0000",
			want:  mustUTC("2026-04-10T16:25:20Z"),
		},
		{
			// verbatim from the same customer output
			name:  "12-hour AM with narrow no-break space",
			input: "2024-09-25 8:53:53" + nnbsp + "AM +0000",
			want:  mustUTC("2024-09-25T08:53:53Z"),
		},
		{
			name:  "12-hour with regular space (macOS 13 and earlier)",
			input: "2026-04-10 4:25:20 PM +0000",
			want:  mustUTC("2026-04-10T16:25:20Z"),
		},
		{
			name:  "12-hour with no-break space",
			input: "2026-04-10 4:25:20" + nbsp + "PM +0000",
			want:  mustUTC("2026-04-10T16:25:20Z"),
		},
		{
			name:  "noon",
			input: "2026-04-10 12:00:00" + nnbsp + "PM +0000",
			want:  mustUTC("2026-04-10T12:00:00Z"),
		},
		{
			name:  "after midnight",
			input: "2026-04-10 12:30:00" + nnbsp + "AM +0000",
			want:  mustUTC("2026-04-10T00:30:00Z"),
		},
		{
			name:  "two-digit 12-hour",
			input: "2026-04-10 11:05:00" + nnbsp + "PM +0000",
			want:  mustUTC("2026-04-10T23:05:00Z"),
		},
		{
			name:  "non-UTC offset",
			input: "2026-04-10 4:25:20" + nnbsp + "PM -0700",
			want:  mustUTC("2026-04-10T23:25:20Z"),
		},
		{
			name:    "unsupported format",
			input:   "Fri Apr 10 16:25:38 PDT 2026",
			wantErr: true,
		},
		{
			name:    "empty",
			input:   "",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMacOSProfileInstallDate(tc.input)
			if tc.wantErr {
				require.ErrorContains(t, err, "unsupported install_date format")
				return
			}
			require.NoError(t, err)
			require.True(t, got.Equal(tc.want), "got %s, want %s", got.UTC(), tc.want)
		})
	}
}

func TestDirectIngestMDMDeviceIDWindows(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	orbitNodeKey := "orbit-node-key"
	host := &fleet.Host{ID: 1, UUID: "mdm-windows-hw-uuid"}

	returnEnrollmentsUpdated := true
	ds.MDMWindowsClearDeletedHostTeamFunc = func(ctx context.Context, mdmDeviceID string) error { return nil }
	ds.UpdateMDMWindowsEnrollmentsHostUUIDFunc = func(ctx context.Context, _ uint, hostUUID string, deviceID string) (bool, error) {
		require.NotEmpty(t, deviceID)
		require.Equal(t, host.UUID, hostUUID)
		return returnEnrollmentsUpdated, nil
	}
	ds.GetHostAutopilotDeviceFunc = func(ctx context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
		return nil, &notFoundErrorForTest{}
	}
	ds.UpdateMDMInstalledFromDEPFunc = func(ctx context.Context, hostID uint, enrolledFromDEP bool) error {
		return nil
	}
	ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
		return nil, "", nil
	}

	baseEnrolledDeviceToReturn := fleet.MDMWindowsEnrolledDevice{
		ID:                     1,
		MDMHardwareID:          "12345",
		MDMDeviceState:         "MDMDeviceEnrolledEnrolled",
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "Fleetie-PC",
		MDMEnrollUserID:        "a1b2c3d4e5f6g7h8i9j0",
		MDMEnrollProtoVersion:  "7.0",
		MDMEnrollClientVersion: "10.0.26200.7020",
		MDMEnrollType:          "Full",
	}
	ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, deviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
		device := baseEnrolledDeviceToReturn
		device.MDMDeviceID = deviceID
		return &device, nil
	}

	ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, hostID uint, mappings []*fleet.HostDeviceMapping, source string) error {
		require.Len(t, mappings, 1)
		require.Equal(t, baseEnrolledDeviceToReturn.MDMEnrollUserID, mappings[0].Email)
		require.Equal(t, host.ID, mappings[0].HostID)
		require.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		require.Equal(t, fleet.DeviceMappingMDMIdpAccounts, source)
		return nil
	}

	baseSCIMUser := fleet.ScimUser{
		ID:         1,
		UserName:   "fleetie@example.com",
		GivenName:  ptr.String("Fleetie"),
		FamilyName: ptr.String("McDougal"),
		Emails:     []fleet.ScimUserEmail{{ScimUserID: 1, Email: "fleetie@example.com"}},
	}
	returnSCIMUser := true

	ds.ScimUserByUserNameOrEmailFunc = func(ctx context.Context, name string, email string) (*fleet.ScimUser, error) {
		if returnSCIMUser {
			return &baseSCIMUser, nil
		}
		return nil, common_mysql.NotFound("SCIMUser")
	}

	ds.SetOrUpdateHostSCIMUserMappingFunc = func(ctx context.Context, hostID uint, scimUserID uint) ([]fleet.ActivityTypeResentCertificate, error) {
		require.Equal(t, host.ID, hostID)
		require.Equal(t, baseSCIMUser.ID, scimUserID)
		return nil, nil
	}

	ds.DeleteHostSCIMUserMappingFunc = func(ctx context.Context, hostID uint) ([]fleet.ActivityTypeResentCertificate, error) {
		require.Equal(t, host.ID, hostID)
		return nil, nil
	}

	ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFunc = func(ctx context.Context, enrollmentID uint) error {
		return nil
	}

	testCases := []struct {
		name                                                 string
		rows                                                 []map[string]string
		expectError                                          string
		mdmEnrollUserID                                      string
		mdmEnrollNotInOOBE                                   bool
		plainOsquery                                         bool
		returnSCIMUser                                       bool
		expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked bool
		expectUpdateMDMInstalledFromDEPFuncInvoked           bool
		expectReplaceHostDeviceMappingFuncInvoked            bool
		expectScimUserByUserNameOrEmailFuncInvoked           bool
		expectDeleteHostSCIMUserMappingFuncInvoked           bool
		expectDeleteUnusedSecretsFuncInvoked                 bool
	}{
		{
			// if no rows, assume the registry key is not present (i.e. mdm is turned off) and do nothing
			name: "no rows",
			rows: []map[string]string{},
		},
		{
			name: "multiple rows",
			rows: []map[string]string{
				{"name": "mdm-windows-hostname", "data": "mdm-windows-device-id"},
				{"name": "mdm-windows-hostname2", "data": "mdm-windows-device-id2"},
			}, expectError: "invalid number of rows",
		},
		{
			name: "happy path, device without UPN",
			rows: []map[string]string{
				{"name": "mdm-windows-hostname", "data": "mdm-windows-device-id"},
			},
			expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked: true,
		},
		{
			name: "happy path, device enrolled by Fleetie@example.com via Autopilot",
			rows: []map[string]string{
				{"name": "mdm-windows-hostname", "data": "mdm-windows-device-id"},
			},
			mdmEnrollUserID: "fleetie@example.com",
			expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked: true,
			expectReplaceHostDeviceMappingFuncInvoked:            true,
			expectScimUserByUserNameOrEmailFuncInvoked:           true,
			expectDeleteUnusedSecretsFuncInvoked:                 true,
		},
		{
			name: "device was enrolled by fleetie@example.com via Settings app",
			rows: []map[string]string{
				{"name": "mdm-windows-hostname", "data": "mdm-windows-device-id"},
			},
			mdmEnrollUserID:    "fleetie@example.com",
			mdmEnrollNotInOOBE: true,
			expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked: true,
			expectUpdateMDMInstalledFromDEPFuncInvoked:           true,
			expectScimUserByUserNameOrEmailFuncInvoked:           true,
			expectReplaceHostDeviceMappingFuncInvoked:            true,
			expectDeleteUnusedSecretsFuncInvoked:                 true,
		},
		{
			// Without fleetd, the secret is still needed by the fleetd install Fleet sends.
			name: "device enrolled by fleetie@example.com runs plain osquery",
			rows: []map[string]string{
				{"name": "mdm-windows-hostname", "data": "mdm-windows-device-id"},
			},
			mdmEnrollUserID: "fleetie@example.com",
			plainOsquery:    true,
			expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked: true,
			expectReplaceHostDeviceMappingFuncInvoked:            true,
			expectScimUserByUserNameOrEmailFuncInvoked:           true,
		},
	}

	resetInvocationFlags := func() {
		ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked = false
		ds.UpdateMDMInstalledFromDEPFuncInvoked = false
		ds.ReplaceHostDeviceMappingFuncInvoked = false
		ds.ScimUserByUserNameOrEmailFuncInvoked = false
		ds.DeleteHostSCIMUserMappingFuncInvoked = false
		ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFuncInvoked = false
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			resetInvocationFlags()

			// set base enrolled device state
			if tc.mdmEnrollUserID != "" {
				baseEnrolledDeviceToReturn.MDMEnrollUserID = tc.mdmEnrollUserID
			} else {
				// random string that looks like the sort of device IDs we get from the orbit enroll path
				baseEnrolledDeviceToReturn.MDMEnrollUserID = "a1b2c3d4e5f6g7h8i9j0"
			}
			baseEnrolledDeviceToReturn.MDMNotInOOBE = tc.mdmEnrollNotInOOBE
			host.OrbitNodeKey = &orbitNodeKey
			if tc.plainOsquery {
				host.OrbitNodeKey = nil
			}

			// If no updates were done no further actions should be taken. This generic case covers this behavior.
			if tc.expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked {
				returnEnrollmentsUpdated = false
				err := directIngestMDMDeviceIDWindows(ctx, logger, host, ds, tc.rows)
				require.NoError(t, err)

				require.Equal(t, tc.expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
				require.Equal(t, false, ds.UpdateMDMInstalledFromDEPFuncInvoked)
				require.Equal(t, false, ds.ReplaceHostDeviceMappingFuncInvoked)
				require.Equal(t, false, ds.ScimUserByUserNameOrEmailFuncInvoked)
				require.Equal(t, false, ds.DeleteHostSCIMUserMappingFuncInvoked)
				require.False(t, ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFuncInvoked)
			}

			// Run the actual defined testcase
			returnEnrollmentsUpdated = true
			returnSCIMUser = true
			err := directIngestMDMDeviceIDWindows(ctx, logger, host, ds, tc.rows)
			if tc.expectError != "" {
				require.ErrorContains(t, err, tc.expectError)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, tc.expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
			require.Equal(t, tc.expectUpdateMDMInstalledFromDEPFuncInvoked, ds.UpdateMDMInstalledFromDEPFuncInvoked)
			require.Equal(t, tc.expectReplaceHostDeviceMappingFuncInvoked, ds.ReplaceHostDeviceMappingFuncInvoked)
			require.Equal(t, tc.expectScimUserByUserNameOrEmailFuncInvoked, ds.ScimUserByUserNameOrEmailFuncInvoked)
			require.Equal(t, tc.expectDeleteUnusedSecretsFuncInvoked, ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFuncInvoked)
			// this test will always return a SCIM user if invoked and as such should update the mapping and never delete it
			require.Equal(t, false, ds.DeleteHostSCIMUserMappingFuncInvoked)

			// Test the case where no user is returned if applicable
			if tc.expectScimUserByUserNameOrEmailFuncInvoked {
				resetInvocationFlags()

				returnSCIMUser = false
				err = directIngestMDMDeviceIDWindows(ctx, logger, host, ds, tc.rows)
				require.NoError(t, err)

				require.Equal(t, tc.expectUpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked, ds.UpdateMDMWindowsEnrollmentsHostUUIDFuncInvoked)
				require.Equal(t, tc.expectUpdateMDMInstalledFromDEPFuncInvoked, ds.UpdateMDMInstalledFromDEPFuncInvoked)
				require.Equal(t, tc.expectReplaceHostDeviceMappingFuncInvoked, ds.ReplaceHostDeviceMappingFuncInvoked)
				require.Equal(t, tc.expectScimUserByUserNameOrEmailFuncInvoked, ds.ScimUserByUserNameOrEmailFuncInvoked)
				// this test will never return a SCIM user if invoked and as such should always delete the mapping
				require.Equal(t, true, ds.DeleteHostSCIMUserMappingFuncInvoked)
			}
		})
	}
}

func TestShouldRemoveSoftware(t *testing.T) {
	tests := []struct {
		name string
		want bool
		s    *fleet.Software
		h    *fleet.Host
	}{
		{
			name: "parallels windows software on MacOS host",
			want: true,
			h:    &fleet.Host{Platform: "darwin"},
			s:    &fleet.Software{BundleIdentifier: "com.parallels.winapp.notepad", Name: "Notepad.app"},
		},
		{
			name: "regular macos software",
			want: false,
			h:    &fleet.Host{Platform: "darwin"},
			s:    &fleet.Software{BundleIdentifier: "com.apple.dock", Name: "Dock.app"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, shouldRemoveSoftware(tt.h, tt.s))
		})
	}
}

func TestIngestNetworkInterface(t *testing.T) {
	t.Parallel()

	// NOTE: It was decided that we should allow ingesting private IPs on the PublicIP field,
	// see https://github.com/fleetdm/fleet/issues/11102.
	for _, tc := range []struct {
		name  string
		ip    string
		valid bool
	}{
		{"public IPv6", "598b:6910:e935:63ff:54db:1753:9c01:4c84", true},
		{"private IPv6", "fd42:fdaa:1234:5678::1a2b", true},
		{"public IPv4", "190.18.97.12", true},
		{"private IPv4", "127.0.0.1", true},
		{"IP could not be determined", "", true},
		{"invalid value ends up in the context", "invalid-ip", false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			h := fleet.Host{PublicIP: "190.18.97.3"} // set to some old value that should always be overridden
			err := ingestNetworkInterface(publicip.NewContext(t.Context(), tc.ip), slog.New(slog.DiscardHandler), &h, nil)
			require.NoError(t, err)
			if tc.valid {
				require.Equal(t, tc.ip, h.PublicIP)
			} else {
				require.Empty(t, h.PublicIP)
			}
		})
	}

	t.Run("primaryIP and primaryMAC", func(t *testing.T) {
		h := fleet.Host{PublicIP: "190.18.97.3"} // set to some old value that should always be overridden
		ip := "10.0.0.1"
		var b bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug}))

		// Happy path
		rows := []map[string]string{
			{"address": "address", "mac": "mac"},
		}
		err := ingestNetworkInterface(publicip.NewContext(t.Context(), ip), logger, &h, rows)
		require.NoError(t, err)
		assert.Equal(t, ip, h.PublicIP)
		assert.Equal(t, "mac", h.PrimaryMac)
		assert.Equal(t, "address", h.PrimaryIP)
		assert.Empty(t, b.String())

		// No rows
		b.Reset()
		h = fleet.Host{PublicIP: "190.18.97.3"}
		err = ingestNetworkInterface(publicip.NewContext(t.Context(), ip), logger, &h, []map[string]string{})
		require.NoError(t, err)
		assert.Equal(t, ip, h.PublicIP)
		assert.Empty(t, h.PrimaryMac)
		assert.Empty(t, h.PrimaryIP)
		assert.Contains(t, b.String(), "did not find a private IP address")

		// Too many rows
		b.Reset()
		h = fleet.Host{PublicIP: "190.18.97.3"}
		rows = []map[string]string{
			{"address": "address", "mac": "mac"},
			{"address": "address2", "mac": "mac2"},
		}
		err = ingestNetworkInterface(publicip.NewContext(t.Context(), ip), logger, &h, rows)
		require.NoError(t, err)
		assert.Equal(t, ip, h.PublicIP)
		assert.Empty(t, h.PrimaryMac)
		assert.Empty(t, h.PrimaryIP)
		assert.Contains(t, b.String(), "expected single result")
	})
}

func TestDirectIngestHostCertificates(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

	row1 := map[string]string{
		"ca":                "0",
		"common_name":       "Cert 1 Common Name",
		"issuer":            "/C=US/O=Issuer 1 Inc./CN=Issuer 1 Common Name",
		"subject":           "/C=US/O=Subject 1 Inc./OU=Subject 1 Org Unit/CN=Subject 1 Common Name",
		"key_algorithm":     "rsaEncryption",
		"key_strength":      "2048",
		"key_usage":         "Data Encipherment, Key Encipherment, Digital Signature",
		"serial":            "123abc",
		"signing_algorithm": "sha256WithRSAEncryption",
		"not_valid_after":   "1822755797",
		"not_valid_before":  "1770228826",
		"sha1":              "9c1e9c00d8120c1a9d96274d2a17c38ffa30fd31",
		"source":            "user",
		"path":              "/Users/mna/Library/Keychains/login.keychain-db",
	}

	// row2 will be ingested correctly with the issue field containing a / in the value
	row2 := map[string]string{
		"ca":                "1",
		"common_name":       "Cert 2 Common Name",
		"issuer":            `/C=US/O=Issuer 2 Inc.\/foobar/CN=Issuer 2 Common Name`,
		"subject":           "/C=US/O=Subject 1 Inc./OU=Subject 1 Org Unit/CN=Subject 1 Common Name",
		"key_algorithm":     "rsaEncryption",
		"key_strength":      "2048",
		"key_usage":         "Data Encipherment, Key Encipherment, Digital Signature",
		"serial":            "123abcd",
		"signing_algorithm": "sha256WithRSAEncryption",
		"not_valid_after":   "1822755797",
		"not_valid_before":  "1770228826",
		"sha1":              "9c1e9c00d8120c1a9d96274d2a17c38ffa30fd32",
		"source":            "system",
		"path":              "/Library/Keychains/System.keychain",
	}

	ds.UpdateHostCertificatesFunc = func(ctx context.Context, hostID uint, hostUUID string, certs []*fleet.HostCertificateRecord, origin fleet.HostCertificateOrigin, observedScopes []fleet.HostCertificateScope) error {
		require.Equal(t, host.ID, hostID)
		require.Equal(t, host.UUID, hostUUID)
		require.Equal(t, fleet.HostCertificateOriginOsquery, origin)
		require.Len(t, certs, 2)
		require.Equal(t, "9c1e9c00d8120c1a9d96274d2a17c38ffa30fd31", hex.EncodeToString(certs[0].SHA1Sum))
		require.Equal(t, "Cert 1 Common Name", certs[0].CommonName)
		require.Equal(t, "Subject 1 Common Name", certs[0].SubjectCommonName)
		require.Equal(t, "Subject 1 Inc.", certs[0].SubjectOrganization)
		require.Equal(t, "Subject 1 Org Unit", certs[0].SubjectOrganizationalUnit)
		require.Equal(t, "US", certs[0].SubjectCountry)
		require.Equal(t, "Issuer 1 Common Name", certs[0].IssuerCommonName)
		require.Equal(t, "Issuer 1 Inc.", certs[0].IssuerOrganization)
		require.Empty(t, certs[0].IssuerOrganizationalUnit)
		require.Equal(t, "US", certs[0].IssuerCountry)
		require.Equal(t, "rsaEncryption", certs[0].KeyAlgorithm)
		require.Equal(t, 2048, certs[0].KeyStrength)
		require.Equal(t, "Data Encipherment, Key Encipherment, Digital Signature", certs[0].KeyUsage)
		require.Equal(t, "123abc", certs[0].Serial)
		require.Equal(t, "sha256WithRSAEncryption", certs[0].SigningAlgorithm)
		require.Equal(t, int64(1822755797), certs[0].NotValidAfter.Unix())
		require.Equal(t, int64(1770228826), certs[0].NotValidBefore.Unix())
		require.False(t, certs[0].CertificateAuthority)
		require.EqualValues(t, "user", certs[0].Source)
		require.Equal(t, "mna", certs[0].Username)

		require.Equal(t, "9c1e9c00d8120c1a9d96274d2a17c38ffa30fd32", hex.EncodeToString(certs[1].SHA1Sum))
		require.Equal(t, "Cert 2 Common Name", certs[1].CommonName)
		require.Equal(t, "Subject 1 Common Name", certs[1].SubjectCommonName)
		require.Equal(t, "Subject 1 Inc.", certs[1].SubjectOrganization)
		require.Equal(t, "Subject 1 Org Unit", certs[1].SubjectOrganizationalUnit)
		require.Equal(t, "US", certs[1].SubjectCountry)
		require.Equal(t, "Issuer 2 Common Name", certs[1].IssuerCommonName)
		require.Equal(t, "Issuer 2 Inc./foobar", certs[1].IssuerOrganization)
		require.Empty(t, certs[1].IssuerOrganizationalUnit)
		require.Equal(t, "US", certs[1].IssuerCountry)
		require.Equal(t, "rsaEncryption", certs[1].KeyAlgorithm)
		require.Equal(t, 2048, certs[1].KeyStrength)
		require.Equal(t, "Data Encipherment, Key Encipherment, Digital Signature", certs[1].KeyUsage)
		require.Equal(t, "123abcd", certs[1].Serial)
		require.Equal(t, "sha256WithRSAEncryption", certs[1].SigningAlgorithm)
		require.Equal(t, int64(1822755797), certs[1].NotValidAfter.Unix())
		require.Equal(t, int64(1770228826), certs[1].NotValidBefore.Unix())
		require.True(t, certs[1].CertificateAuthority)
		require.EqualValues(t, "system", certs[1].Source)

		return nil
	}

	err := directIngestHostCertificatesDarwin(ctx, logger, host, ds, []map[string]string{row1, row2})
	require.NoError(t, err)
	require.True(t, ds.UpdateHostCertificatesFuncInvoked)
}

func TestDirectIngestHostCertificatesDarwinHexEscapes(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}

	// Simulate osquery outputting Cyrillic characters as literal \xHH escape
	// sequences. "АБ" in UTF-8 is bytes D0 90 D0 91, which osquery returns as
	// the 16-character ASCII string `\xD0\x90\xD0\x91`.
	row := map[string]string{
		"ca":                "0",
		"common_name":       `\xD0\x90\xD0\x91`,
		"subject":           `/C=US/O=\xD0\x90\xD0\x91/OU=\xD0\x92\xD0\x93/CN=\xD0\x94\xD0\x95`,
		"issuer":            `/O=\xD0\x96\xD0\x97/CN=\xD0\x98\xD0\x9A`,
		"key_algorithm":     "rsaEncryption",
		"key_strength":      "2048",
		"key_usage":         "Digital Signature",
		"serial":            "abc123",
		"signing_algorithm": "sha256WithRSAEncryption",
		"not_valid_after":   "1822755797",
		"not_valid_before":  "1770228826",
		"sha1":              "aabbccdd00112233445566778899aabbccddeeff",
		"source":            "system",
		"path":              "/Library/Keychains/System.keychain",
	}

	ds.UpdateHostCertificatesFunc = func(ctx context.Context, hostID uint, hostUUID string, certs []*fleet.HostCertificateRecord, origin fleet.HostCertificateOrigin, observedScopes []fleet.HostCertificateScope) error {
		require.Equal(t, fleet.HostCertificateOriginOsquery, origin)
		require.Len(t, certs, 1)
		cert := certs[0]

		assert.Equal(t, "АБ", cert.CommonName)
		assert.Equal(t, "ДЕ", cert.SubjectCommonName)
		assert.Equal(t, "АБ", cert.SubjectOrganization)
		assert.Equal(t, "ВГ", cert.SubjectOrganizationalUnit)
		assert.Equal(t, "US", cert.SubjectCountry)
		assert.Equal(t, "ИК", cert.IssuerCommonName)
		assert.Equal(t, "ЖЗ", cert.IssuerOrganization)

		return nil
	}

	err := directIngestHostCertificatesDarwin(ctx, logger, host, ds, []map[string]string{row})
	require.NoError(t, err)
	require.True(t, ds.UpdateHostCertificatesFuncInvoked)
}

// windowsCertRow builds an osquery Windows `certificates` table row for tests,
// starting from a common set of base fields and applying the given overrides.
func windowsCertRow(overrides map[string]string) map[string]string {
	r := map[string]string{
		"ca":                "0",
		"key_algorithm":     "RSA",
		"key_strength":      "2048",
		"key_usage":         "CERT_DIGITAL_SIGNATURE_KEY_USAGE",
		"signing_algorithm": "sha256RSA",
		"not_valid_after":   "1780784467",
		"not_valid_before":  "1749248467",
		"serial":            "05",
	}
	maps.Copy(r, overrides)
	return r
}

func TestDirectIngestHostCertificatesWindows(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}

	const (
		userSID    = "S-1-5-21-1043593016-4249271388-1765263865-1000"
		secondUSID = "S-1-5-21-1043593016-4249271388-1765263865-1500"
		// Microsoft Entra ID (Azure AD) accounts on Entra-joined devices use the
		// S-1-12-1 SID prefix rather than S-1-5-21.
		entraSID = "S-1-12-1-1234567890-1234567890-1234567890-1234567890"
	)

	const (
		machineSHA1 = "AAAA1111BBBB2222CCCC3333DDDD4444EEEE5555"
		sysAcctSHA1 = "1111AAAA2222BBBB3333CCCC4444DDDD5555EEEE"
		userSHA1    = "EE5E756CC1A0782078C7C45180A4544A37D0F6D7"
		entraSHA1   = "FACE1234FACE1234FACE1234FACE1234FACE1234"
	)

	// Machine-wide LocalMachine store: empty sid and empty username.
	machine := windowsCertRow(map[string]string{
		"common_name": "Fleet Root CA",
		"subject2":    "CN=Fleet Root CA, O=Fleet Device Management Inc., OU=Engineering, C=US",
		"issuer2":     "CN=Fleet Root CA, O=Fleet Device Management Inc., C=US",
		"sha1":        machineSHA1,
		"username":    "",
		"sid":         "",
		"path":        "LocalMachine\\Personal",
	})

	// LocalSystem account (S-1-5-18) store, enumerated three times across redundant hive views. These must collapse into
	// a single System entry and be retained (a distinct cert from LocalMachine, often a device/enrollment cert).
	sysAcctCurrentUser := windowsCertRow(map[string]string{
		"common_name": "Device Enrollment",
		"subject2":    "CN=Device Enrollment, C=US",
		"issuer2":     "CN=Fleet SCEP CA, C=US",
		"sha1":        sysAcctSHA1,
		"username":    "SYSTEM",
		"sid":         "S-1-5-18",
		"path":        "CurrentUser\\Personal",
	})
	sysAcctServices := maps.Clone(sysAcctCurrentUser)
	sysAcctServices["path"] = "Services\\S-1-5-18\\Personal"
	sysAcctUsersHive := maps.Clone(sysAcctCurrentUser)
	sysAcctUsersHive["path"] = "Users\\S-1-5-18\\Personal"

	// Real interactive user (S-1-5-21-*), present in the Personal hive and the redundant _Classes sub-hive (same base
	// SID). These collapse into one User/Admin entry. The issuer carries a quoted comma to exercise the parser.
	userAdmin := windowsCertRow(map[string]string{
		"common_name": "admin@example.com",
		"subject2":    "CN=admin@example.com, OU=fleet-abc, OU=People, O=Example",
		"issuer2":     `CN=SCEP CA, O="Example, Inc.", C=US`,
		"sha1":        userSHA1,
		"username":    "Admin",
		"sid":         userSID,
		"path":        "Users\\" + userSID + "\\Personal",
	})
	userAdminClasses := maps.Clone(userAdmin)
	userAdminClasses["sid"] = userSID + "_Classes"
	userAdminClasses["path"] = "Users\\" + userSID + "_Classes\\Personal"

	// The same certificate (same SHA1) also installed in a second user's store
	userBob := maps.Clone(userAdmin)
	userBob["username"] = "Bob"
	userBob["sid"] = secondUSID
	userBob["path"] = "Users\\" + secondUSID + "\\Personal"

	// An Entra ID (Azure AD) user, whose hive SID uses the S-1-12-1 prefix
	entraUser := windowsCertRow(map[string]string{
		"common_name": "entra@example.com",
		"subject2":    "CN=entra@example.com, O=Example",
		"issuer2":     "CN=SCEP CA, C=US",
		"sha1":        entraSHA1,
		"username":    "AzureAD\\entrauser",
		"sid":         entraSID,
		"path":        "Users\\" + entraSID + "\\Personal",
	})

	rows := []map[string]string{
		machine,
		sysAcctCurrentUser, sysAcctServices, sysAcctUsersHive,
		userAdmin, userAdminClasses,
		userBob,
		entraUser,
	}

	type scopeKey struct {
		sha1     string
		source   fleet.HostCertificateSource
		username string
	}

	ds.UpdateHostCertificatesFunc = func(ctx context.Context, hostID uint, hostUUID string, certs []*fleet.HostCertificateRecord, origin fleet.HostCertificateOrigin, observedScopes []fleet.HostCertificateScope) error {
		require.Equal(t, host.ID, hostID)
		require.Equal(t, host.UUID, hostUUID)
		require.Equal(t, fleet.HostCertificateOriginOsquery, origin)

		// 8 rows collapse to 5 distinct (SHA1, scope, username) entries.
		require.Len(t, certs, 5)

		expected := map[scopeKey]bool{
			{machineSHA1, fleet.SystemHostCertificate, ""}:               true,
			{sysAcctSHA1, fleet.SystemHostCertificate, ""}:               true,
			{userSHA1, fleet.UserHostCertificate, "Admin"}:               true,
			{userSHA1, fleet.UserHostCertificate, "Bob"}:                 true,
			{entraSHA1, fleet.UserHostCertificate, "AzureAD\\entrauser"}: true,
		}
		seen := map[scopeKey]bool{}
		for _, cert := range certs {
			sha1 := strings.ToUpper(hex.EncodeToString(cert.SHA1Sum))
			k := scopeKey{sha1, cert.Source, cert.Username}
			require.True(t, expected[k], "unexpected (sha1, scope, username): %+v", k)
			seen[k] = true

			require.Equal(t, "RSA", cert.KeyAlgorithm)
			require.Equal(t, "sha256RSA", cert.SigningAlgorithm)

			switch k {
			case scopeKey{machineSHA1, fleet.SystemHostCertificate, ""}:
				// non-DN fields are mapped straight from the osquery row
				require.Equal(t, "Fleet Root CA", cert.CommonName)
				require.Equal(t, int64(1780784467), cert.NotValidAfter.Unix())
				require.Equal(t, int64(1749248467), cert.NotValidBefore.Unix())
				require.Equal(t, "05", cert.Serial)
				require.Equal(t, 2048, cert.KeyStrength)
				require.Equal(t, "CERT_DIGITAL_SIGNATURE_KEY_USAGE", cert.KeyUsage)
				require.False(t, cert.CertificateAuthority)
				// distinguished name fields are parsed from subject2 / issuer2
				require.Equal(t, "Fleet Root CA", cert.SubjectCommonName)
				require.Equal(t, "Fleet Device Management Inc.", cert.SubjectOrganization)
				require.Equal(t, "Engineering", cert.SubjectOrganizationalUnit)
				require.Equal(t, "US", cert.SubjectCountry)
				require.Equal(t, "Fleet Root CA", cert.IssuerCommonName)
				require.Equal(t, "US", cert.IssuerCountry)
			case scopeKey{sysAcctSHA1, fleet.SystemHostCertificate, ""}:
				require.Equal(t, "Device Enrollment", cert.SubjectCommonName)
				require.Equal(t, "US", cert.SubjectCountry)
				require.Equal(t, "Fleet SCEP CA", cert.IssuerCommonName)
			case scopeKey{userSHA1, fleet.UserHostCertificate, "Admin"}, scopeKey{userSHA1, fleet.UserHostCertificate, "Bob"}:
				require.Equal(t, "admin@example.com", cert.SubjectCommonName)
				require.Equal(t, "Example", cert.SubjectOrganization)
				require.Equal(t, "fleet-abc+OU=People", cert.SubjectOrganizationalUnit)
				// quoted comma inside the issuer organization must be preserved
				require.Equal(t, "Example, Inc.", cert.IssuerOrganization)
				require.Equal(t, "SCEP CA", cert.IssuerCommonName)
				require.Equal(t, "US", cert.IssuerCountry)
			case scopeKey{entraSHA1, fleet.UserHostCertificate, "AzureAD\\entrauser"}:
				require.Equal(t, "entra@example.com", cert.SubjectCommonName)
				require.Equal(t, "Example", cert.SubjectOrganization)
				require.Equal(t, "SCEP CA", cert.IssuerCommonName)
				require.Equal(t, "US", cert.IssuerCountry)
			}
		}
		require.Equal(t, expected, seen)

		// Observed scopes: System is always observed, plus each user that reported
		// a cert. This is what lets reconciliation preserve logged-off users.
		require.ElementsMatch(t, []fleet.HostCertificateScope{
			{Source: fleet.SystemHostCertificate},
			{Source: fleet.UserHostCertificate, Username: "Admin"},
			{Source: fleet.UserHostCertificate, Username: "Bob"},
			{Source: fleet.UserHostCertificate, Username: "AzureAD\\entrauser"},
		}, observedScopes)

		return nil
	}

	err := directIngestHostCertificatesWindows(ctx, logger, host, ds, rows)
	require.NoError(t, err)
	require.True(t, ds.UpdateHostCertificatesFuncInvoked)
}

func TestDirectIngestHostCertificatesWindowsMalformedDN(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}

	// subject2 contains a non-empty fragment with no '=' (malformed osquery output).
	// The certificate must still be ingested best-effort, not dropped.
	row := windowsCertRow(map[string]string{
		"common_name": "malformed.example.com",
		"subject2":    "CN=malformed.example.com, garbage-no-equals, C=US",
		"issuer2":     "CN=Issuer CA, C=US",
		"sha1":        "1234123412341234123412341234123412341234",
		"username":    "",
		"sid":         "",
		"path":        "LocalMachine\\Personal",
	})

	var got []*fleet.HostCertificateRecord
	ds.UpdateHostCertificatesFunc = func(ctx context.Context, hostID uint, hostUUID string, certs []*fleet.HostCertificateRecord, origin fleet.HostCertificateOrigin, observedScopes []fleet.HostCertificateScope) error {
		got = certs
		return nil
	}

	require.NoError(t, directIngestHostCertificatesWindows(ctx, logger, host, ds, []map[string]string{row}))
	require.True(t, ds.UpdateHostCertificatesFuncInvoked)
	// The cert is kept, with the parseable fields populated (the malformed fragment is dropped).
	require.Len(t, got, 1)
	require.Equal(t, "malformed.example.com", got[0].SubjectCommonName)
	require.Equal(t, "US", got[0].SubjectCountry)
	require.Equal(t, fleet.SystemHostCertificate, got[0].Source)
}

func TestGenerateSQLForAllExists(t *testing.T) {
	// Combine two queries
	query1 := "SELECT 1 WHERE foo = bar"
	query2 := "SELECT 1 WHERE baz = qux"
	sql := generateSQLForAllExists(query1, query2)
	assert.Equal(t, "SELECT 1 WHERE EXISTS (SELECT 1 WHERE foo = bar) AND EXISTS (SELECT 1 WHERE baz = qux)", sql)

	// Default
	sql = generateSQLForAllExists()
	require.Equal(t, "SELECT 0 LIMIT 0", sql)

	// sanitize semicolons from subqueries
	query1 = "SELECT 1 WHERE foo = bar;"
	query2 = "SELECT 1 WHERE baz = qux;"
	sql = generateSQLForAllExists(query1, query2)
	assert.Equal(t, "SELECT 1 WHERE EXISTS (SELECT 1 WHERE foo = bar) AND EXISTS (SELECT 1 WHERE baz = qux)", sql)

	// sanitize only trailing semicolons
	query1 = "SELECT 1 WHERE foo = 'ba;r';"
	query2 = "SELECT 1 WHERE baz = 'qu;x';;; "
	sql = generateSQLForAllExists(query1, query2)
	assert.Equal(t, "SELECT 1 WHERE EXISTS (SELECT 1 WHERE foo = 'ba;r') AND EXISTS (SELECT 1 WHERE baz = 'qu;x')", sql)
}

func TestLuksVerifyQueryDiscovery(t *testing.T) {
	lsblkTbl := "SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'lsblk'"
	cryptsetupLuksSaltTbl := "SELECT 1 FROM osquery_registry WHERE active = true AND registry = 'table' AND name = 'cryptsetup_luks_salt'"

	require.Equal(t,
		fmt.Sprintf("SELECT 1 WHERE EXISTS (%s) AND EXISTS (%s);", lsblkTbl, cryptsetupLuksSaltTbl),
		luksVerifyQuery.Discovery,
	)
}

func TestLuksVerifyQueryNotSentWithoutStoredKey(t *testing.T) {
	host := &fleet.Host{ID: 1, Platform: "ubuntu", OrbitNodeKey: new("node-key")}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"no key stored", common_mysql.NotFound("HostDiskEncryptionKey")},
		{"reading the key fails", errors.New("connection refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
				return nil, tc.err
			}
			query, ok := luksVerifyQuery.QueryFunc(t.Context(), slog.New(slog.DiscardHandler), host, ds)
			require.False(t, ok)
			require.Empty(t, query)
		})
	}
}

func TestLuksVerifyQueryIngester(t *testing.T) {
	decrypter := func(encrypted string) (string, error) {
		return encrypted, nil
	}
	ctx := t.Context()

	nonLUKSHost := &fleet.Host{ID: 1, Platform: "skynet"}
	// the stored key's updated_at when the batch was sent, as the query echoes it
	sentKeyUpdatedAt := time.Date(2026, 11, 10, 23, 39, 47, 123456000, time.UTC)
	luksHost := &fleet.Host{ID: 1, Platform: "ubuntu", DetailUpdatedAt: sentKeyUpdatedAt.Add(time.Hour)}
	sentKeyVersion := strconv.FormatInt(sentKeyUpdatedAt.UnixMicro(), 10)

	testCases := []struct {
		name         string
		rows         []map[string]string
		err          error
		host         *fleet.Host
		setUp        func(t *testing.T, ds *mock.Store)
		expectations func(t *testing.T, ds *mock.Store, err error)
		// the operator-facing line must appear exactly when a key was deleted
		wantDeleteLog bool
	}{
		{
			name: "No results",
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.False(t, ds.GetHostDiskEncryptionKeyFuncInvoked)
				require.False(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "host is not LUKS capable",
			host: nonLUKSHost,
			rows: []map[string]string{
				{
					"key_slot": "0",
					"salt":     "some salty bits",
				},
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.False(t, ds.GetHostDiskEncryptionKeyFuncInvoked)
				require.False(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "disk encryption entry not found on DB",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot": "0",
					"salt":     "some salty bits",
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					require.Equal(t, uint(1), hostID)
					return nil, common_mysql.NotFound("HostDiskEncryptionKey")
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.False(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "error is thrown while getting the host disk encryption key",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot": "0",
					"salt":     "some salty bits",
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					require.Equal(t, uint(1), hostID)
					return nil, errors.New("some error")
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.Error(t, err)
				require.False(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "stored key matches the one reported",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot": "0",
					"salt":     "some salty bits",
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					require.Equal(t, uint(1), hostID)
					return &fleet.HostDiskEncryptionKey{
						KeySlot:             ptr.Uint(0),
						Base64EncryptedSalt: "some salty bits",
					}, nil
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.False(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "stored key does not match the one reported",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot":          "0",
					"salt":              "some sour bits",
					"key_updated_at_us": sentKeyVersion,
				},
				{
					"key_slot":          "1",
					"salt":              "some spicy bits",
					"key_updated_at_us": sentKeyVersion,
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					require.Equal(t, uint(1), hostID)
					return &fleet.HostDiskEncryptionKey{
						KeySlot:             ptr.Uint(0),
						Base64EncryptedSalt: base64.StdEncoding.EncodeToString([]byte("some salty bits")),
						UpdatedAt:           sentKeyUpdatedAt,
					}, nil
				}
				ds.DeleteLUKSDataFunc = func(ctx context.Context, hostID uint, keySlot uint, notUpdatedAfter time.Time) (bool, error) {
					require.Equal(t, uint(1), hostID)
					require.Equal(t, uint(0), keySlot)
					// only the key stored when the batch was sent may go
					require.True(t, sentKeyUpdatedAt.Equal(notUpdatedAfter), notUpdatedAfter)
					return true, nil
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.True(t, ds.DeleteLUKSDataFuncInvoked)
			},
			wantDeleteLog: true,
		},
		{
			name: "stored key does not match and was read from a replica behind the one read when the batch was sent",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot":          "0",
					"salt":              "some sour bits",
					"key_updated_at_us": sentKeyVersion,
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					return &fleet.HostDiskEncryptionKey{
						KeySlot:             new(uint(0)),
						Base64EncryptedSalt: "some salty bits",
						UpdatedAt:           sentKeyUpdatedAt.Add(-time.Minute),
					}, nil
				}
				ds.DeleteLUKSDataFunc = func(ctx context.Context, hostID uint, keySlot uint, notUpdatedAfter time.Time) (bool, error) {
					// the newer key the batch was sent for was never compared with the results
					require.True(t, sentKeyUpdatedAt.Add(-time.Minute).Equal(notUpdatedAfter), notUpdatedAfter)
					return false, nil
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.True(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "stored key does not match but changed after the batch was sent",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot":          "0",
					"salt":              "some sour bits",
					"key_updated_at_us": sentKeyVersion,
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					return &fleet.HostDiskEncryptionKey{
						KeySlot:             new(uint(1)),
						Base64EncryptedSalt: "some salty bits",
					}, nil
				}
				ds.DeleteLUKSDataFunc = func(ctx context.Context, hostID uint, keySlot uint, notUpdatedAfter time.Time) (bool, error) {
					return false, nil
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.True(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
		{
			name: "error is returned while deleting the key",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot":          "0",
					"salt":              "some sour bits",
					"key_updated_at_us": sentKeyVersion,
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					return &fleet.HostDiskEncryptionKey{
						KeySlot:             new(uint(1)),
						Base64EncryptedSalt: "some salty bits",
					}, nil
				}
				ds.DeleteLUKSDataFunc = func(ctx context.Context, hostID uint, keySlot uint, notUpdatedAfter time.Time) (bool, error) {
					return false, errors.New("some error")
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.Error(t, err)
			},
		},
		{
			name: "stored key does not match but the results don't say which key they checked",
			host: luksHost,
			rows: []map[string]string{
				{
					"key_slot": "0",
					"salt":     "some sour bits",
				},
			},
			setUp: func(t *testing.T, ds *mock.Store) {
				ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
					return &fleet.HostDiskEncryptionKey{
						KeySlot:             new(uint(1)),
						Base64EncryptedSalt: "some salty bits",
					}, nil
				}
			},
			expectations: func(t *testing.T, ds *mock.Store, err error) {
				require.NoError(t, err)
				require.False(t, ds.DeleteLUKSDataFuncInvoked)
			},
		},
	}

	sut := luksVerifyQueryIngester(decrypter)
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			if tc.setUp != nil {
				tc.setUp(t, ds)
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
			tc.expectations(t, ds, sut(ctx, logger, tc.host, ds, tc.rows))
			require.Equal(t, tc.wantDeleteLog, strings.Contains(logs.String(), "LUKS key do not match, deleting"), logs.String())
		})
	}
}

func TestUserIngestNoUID(t *testing.T) {
	ctx := t.Context()
	host := fleet.Host{ID: 1}
	ds := new(mock.Store)
	savedUsers := 0

	ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error {
		savedUsers = len(users)
		return nil
	}

	input := []map[string]string{
		{"uid": "1000", "shell": "/bin/sh"},
		// Missing uid
		{"shell": "/bin/sh"},
	}

	err := usersQuery.DirectIngestFunc(ctx, nil, &host, ds, input)
	require.NoError(t, err)
	// Saved the good user, ignored the one missing a uid
	require.Equal(t, 1, savedUsers)
}

func TestUserIngestMacosUpdateManagedUser(t *testing.T) {
	ctx := t.Context()
	host := fleet.Host{ID: 1, UUID: "host-uuid", Platform: "darwin"}
	ds := new(mock.Store)
	userUUIDForUpdate := "uuid-1234"

	ds.GetNanoMDMUserEnrollmentUsernameAndUUIDFunc = func(ctx context.Context, hostUUID string) (string, string, error) {
		return "fleetie", userUUIDForUpdate, nil
	}

	ds.UpdateNanoMDMUserEnrollmentUsernameFunc = func(ctx context.Context, deviceID string, userUUID string, username string) error {
		require.Equal(t, host.UUID, deviceID)
		require.Equal(t, userUUIDForUpdate, userUUID)
		require.Equal(t, "new fleetie", username)
		return nil
	}

	ds.SaveHostUsersFunc = func(ctx context.Context, hostID uint, users []fleet.HostUser) error {
		require.Len(t, users, 2)
		return nil
	}

	input := []map[string]string{
		{"uid": "1000", "shell": "/bin/sh", "username": "new fleetie", "uuid": userUUIDForUpdate},
		{"uid": "500", "shell": "/bin/sh", "username": "someone else", "uuid": "some-other-uuid"},
	}

	err := usersQuery.DirectIngestFunc(ctx, nil, &host, ds, input)
	require.NoError(t, err)
	require.True(t, ds.UpdateNanoMDMUserEnrollmentUsernameFuncInvoked)
	require.True(t, ds.SaveHostUsersFuncInvoked)
}

func TestMaxString(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		a    string
		b    string
		want string
	}{
		{a: "", b: "", want: ""},
		{a: "1", b: "", want: "1"},
		{a: "", b: "2", want: "2"},
		{a: "1751737544", b: "1751737555", want: "1751737555"},
	}
	for _, tc := range testCases {
		t.Run(fmt.Sprintf("a=%s,b=%s", tc.a, tc.b), func(t *testing.T) {
			got := maxString(tc.a, tc.b)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestWindowsLastOpenedAt(t *testing.T) {
	processFunc := SoftwareOverrideQueries["windows_last_opened_at"].SoftwareProcessResults
	prefetchResults := []map[string]string{
		{"executable_path": "", "last_opened_at": "1751756656"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGECORE\\135.0.3179.73\\MSEDGEWEBVIEW2.EXE", "last_opened_at": "1744841906"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGEUPDATE\\MICROSOFTEDGEUPDATE.EXE", "last_opened_at": "1751755072"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGEWEBVIEW\\APPLICATION\\135.0.3179.54\\MSEDGEWEBVIEW2.EXE", "last_opened_at": "1744305414"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGEWEBVIEW\\APPLICATION\\136.0.3240.64\\MSEDGEWEBVIEW2.EXE", "last_opened_at": "1747354446"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGEWEBVIEW\\APPLICATION\\137.0.3296.68\\MSEDGEWEBVIEW2.EXE", "last_opened_at": "1751739680"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGEWEBVIEW\\APPLICATION\\137.0.3296.93\\MSEDGEWEBVIEW2.EXE", "last_opened_at": "1751755195"},
		{"executable_path": "\\PROGRAM FILES (X86)\\MICROSOFT\\EDGE\\APPLICATION\\MSEDGE.EXE", "last_opened_at": "1744224613"},
		{"executable_path": "\\PROGRAM FILES\\WINDOWSAPPS\\MICROSOFT.MSPAINT_6.2410.13017.0_X64__8WEKYB3D8BBWE\\PAINTSTUDIO.VIEW.EXE", "last_opened_at": "1751739848"},
		{"executable_path": "\\PROGRAM FILES\\WINDOWSAPPS\\MICROSOFT.PAINT_11.2504.531.0_X64__8WEKYB3D8BBWE\\PAINTAPP\\MSPAINT.EXE", "last_opened_at": "1751739842"},
		{"executable_path": "\\PROGRAM FILES\\CMAKE\\BIN\\CMAKE.EXE", "last_opened_at": "1751756660"},
		{"executable_path": "\\PROGRAM FILES\\CMAKE\\BIN\\CTEST.EXE", "last_opened_at": "1751756665"},
		{"executable_path": "\\PROGRAM FILES\\GIT\\CMD\\GIT.EXE", "last_opened_at": "1751756656"},
		{"executable_path": "\\PROGRAM FILES\\MOZILLA FIREFOX\\CRASHHELPER.EXE", "last_opened_at": "1751650445"},
		{"executable_path": "\\PROGRAM FILES\\MOZILLA FIREFOX\\FIREFOX.EXE", "last_opened_at": "1751755087"},
		{"executable_path": "\\PROGRAM FILES\\MOZILLA FIREFOX\\PINGSENDER.EXE", "last_opened_at": "1750358363"},
		{"executable_path": "\\PROGRAM FILES\\POWERTOYS\\POWERTOYS.EXE", "last_opened_at": "1747935582"},
		{"executable_path": "\\STRAWBERRY\\PERL\\BIN\\PERL.EXE", "last_opened_at": "1749664524"},
		{"executable_path": "\\USERS\\ZACH\\.VSCODE\\EXTENSIONS\\MS-VSCODE.CPPTOOLS-1.24.5-WIN32-X64\\BIN\\CPPTOOLS-SRV.EXE", "last_opened_at": "1749678210"},
		{"executable_path": "\\USERS\\ZACH\\.VSCODE\\EXTENSIONS\\MS-VSCODE.CPPTOOLS-1.24.5-WIN32-X64\\LLVM\\BIN\\CLANG-FORMAT.EXE", "last_opened_at": "1749678028"},
		{"executable_path": "\\USERS\\ZACH\\.VSCODE\\EXTENSIONS\\MS-VSCODE.CPPTOOLS-1.25.3-WIN32-X64\\BIN\\CPPTOOLS-SRV.EXE", "last_opened_at": "1751739766"},
		{"executable_path": "\\USERS\\ZACH\\.VSCODE\\EXTENSIONS\\MS-VSCODE.CPPTOOLS-1.25.3-WIN32-X64\\BIN\\CPPTOOLS.EXE", "last_opened_at": "1751739736"},
		{"executable_path": "\\USERS\\ZACH\\.VSCODE\\EXTENSIONS\\MS-VSCODE.CPPTOOLS-1.26.3-WIN32-X64\\BIN\\CPPTOOLS-SRV.EXE", "last_opened_at": "1751756684"},
		{"executable_path": "\\USERS\\ZACH\\.VSCODE\\EXTENSIONS\\MS-VSCODE.CPPTOOLS-1.26.3-WIN32-X64\\BIN\\CPPTOOLS.EXE", "last_opened_at": "1751756656"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\1PASSWORD\\APP\\8\\1PASSWORD-BROWSERSUPPORT.EXE", "last_opened_at": "1751650028"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\1PASSWORD\\APP\\8\\1PASSWORD.EXE", "last_opened_at": "1751755191"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\1PASSWORD\\UPDATE\\8\\1PASSWORD.EXE", "last_opened_at": "1751650139"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\PROGRAMS\\MICROSOFT VS CODE\\BIN\\CODE-TUNNEL.EXE", "last_opened_at": "1751756657"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\PROGRAMS\\MICROSOFT VS CODE\\CODE.EXE", "last_opened_at": "1751756772"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\PROGRAMS\\MICROSOFT VS CODE\\RESOURCES\\APP\\NODE_MODULES\\@VSCODE\\RIPGREP\\BIN\\RG.EXE", "last_opened_at": "1751756656"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\PROGRAMS\\MICROSOFT VS CODE\\RESOURCES\\APP\\NODE_MODULES\\@VSCODE\\VSCE-SIGN\\BIN\\VSCE-SIGN.EXE", "last_opened_at": "1751739739"},
		{"executable_path": "\\USERS\\ZACH\\APPDATA\\LOCAL\\PROGRAMS\\MICROSOFT VS CODE\\TOOLS\\INNO_UPDATER.EXE", "last_opened_at": "1751739781"},
	}
	softwareResults := []map[string]string{
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "", "source": "ie_extensions", "vendor": "", "version": ""},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\System32\\", "name": "", "source": "programs", "vendor": "Microsoft Corporation", "version": ""},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\windows\\System32\\", "name": "", "source": "programs", "vendor": "Microsoft Corporation", "version": ""},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "", "source": "programs", "vendor": "", "version": "1.3.195.61"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.FilePicker_cw5n1h2txyewy", "name": "1527c705-839a-4832-9118-54d4Bd6a0c89", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.19640.1000"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Users\\zach\\AppData\\Local\\1Password\\app\\8", "name": "1Password", "source": "programs", "vendor": "AgileBits, Inc.", "version": "8.10.82"},
		{"extension_for": "firefox", "extension_id": "{d634138d-c276-4fc8-924b-40a0ea21d284}", "installed_path": "C:\\Users\\zach\\AppData\\Roaming\\Mozilla\\Firefox\\Profiles\\0oxsfufm.default-release\\extensions\\{d634138d-c276-4fc8-924b-40a0ea21d284}.xpi", "name": "1Password – Password Manager", "source": "firefox_addons", "vendor": "", "version": "8.10.76.34"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\AppUp.IntelGraphicsExperience_1.100.5688.0_x64__8j3eq9eme6ctt", "name": "AppUp.IntelGraphicsExperience", "source": "programs", "vendor": "INTEL CORP", "version": "1.100.5688.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "Application Verifier x64 External Package", "source": "programs", "vendor": "Microsoft", "version": "10.1.20348.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\CMake\\", "name": "CMake", "source": "programs", "vendor": "Kitware", "version": "3.28.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.CapturePicker_cw5n1h2txyewy", "name": "CapturePicker", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.19580.1000"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\STMicroelectronicsMEMS.DellFreeFallDataProtection_1.0.27.0_x64__rp6h1c31mfy1y", "name": "Dell Free Fall Data Protection", "source": "programs", "vendor": "STMICROELECTRONICS S.R.L.", "version": "1.0.27.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\system32\\DellTPad", "name": "Dell PointStick Driver", "source": "programs", "vendor": "ALPS ELECTRIC CO., LTD.", "version": "10.3201.101.326"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.AppResolverUX_cw5n1h2txyewy", "name": "E2A4F912-2574-4A75-9BB0-0D023378592B", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.19640.1000"},
		{"extension_for": "edge", "extension_id": "jmjflgjpcpepeafmmgdpfkogkghcpiha", "installed_path": "C:\\Users\\zach\\AppData\\Local\\Microsoft\\Edge\\User Data\\Default\\Extensions\\jmjflgjpcpepeafmmgdpfkogkghcpiha\\1.2.1_0", "name": "Edge relevant text changes", "source": "chrome_extensions", "vendor": "", "version": "1.2.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.AddSuggestedFoldersToLibraryDialog_cw5n1h2txyewy", "name": "F46D4000-FD22-4DB4-AC8E-4E1DDDE828FE", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.26100.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "Fleet osquery", "source": "programs", "vendor": "Fleet Device Management (fleetdm.com)", "version": "1.44.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.XboxGamingOverlay_7.325.5191.0_x64__8wekyb3d8bbwe", "name": "Game Bar", "source": "programs", "vendor": "Microsoft Corporation", "version": "7.325.5191.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\Git\\", "name": "Git", "source": "programs", "vendor": "The Git Development Community", "version": "2.43.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "GitHub CLI", "source": "programs", "vendor": "GitHub, Inc.", "version": "2.69.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\138.0.3351.65\\BHO\\ie_to_edge_bho_64.dll", "name": "IEToEdge BHO", "source": "ie_extensions", "vendor": "", "version": "138.0.3351.65"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\AppUp.IntelOptaneMemoryandStorageManagement_18.1.1042.0_x64__8j3eq9eme6ctt", "name": "Intel® Optane™ Memory and Storage Management", "source": "programs", "vendor": "INTEL CORP", "version": "18.1.1042.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.NET.Native.Framework.1.7_1.7.27413.0_x64__8wekyb3d8bbwe", "name": "Microsoft .Net Native Framework Package 1.7", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.7.27413.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.NET.Native.Framework.2.2_2.2.29512.0_x64__8wekyb3d8bbwe", "name": "Microsoft .Net Native Framework Package 2.2", "source": "programs", "vendor": "Microsoft Corporation", "version": "2.2.29512.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.NET.Native.Runtime.1.7_1.7.27422.0_x64__8wekyb3d8bbwe", "name": "Microsoft .Net Native Runtime Package 1.7", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.7.27422.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.NET.Native.Runtime.2.2_2.2.28604.0_x64__8wekyb3d8bbwe", "name": "Microsoft .Net Native Runtime Package 2.2", "source": "programs", "vendor": "Microsoft Corporation", "version": "2.2.28604.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files (x86)\\Microsoft\\Edge\\Application", "name": "Microsoft Edge", "source": "programs", "vendor": "Microsoft Corporation", "version": "138.0.3351.65"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files (x86)\\Microsoft\\EdgeWebView\\Application", "name": "Microsoft Edge WebView2 Runtime", "source": "programs", "vendor": "Microsoft Corporation", "version": "137.0.3296.93"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.Services.Store.Engagement_10.0.23012.0_x64__8wekyb3d8bbwe", "name": "Microsoft Engagement Framework", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.23012.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\Microsoft Office", "name": "Microsoft Office Home and Student 2019 - en-us", "source": "programs", "vendor": "Microsoft Corporation", "version": "16.0.18925.20138"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsStore_22505.1401.17.0_x64__8wekyb3d8bbwe", "name": "Microsoft Store", "source": "programs", "vendor": "Microsoft Corporation", "version": "22505.1401.17.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\MSTeams_25153.1010.3727.5483_x64__8wekyb3d8bbwe", "name": "Microsoft Teams", "source": "programs", "vendor": "Microsoft", "version": "25153.1010.3727.5483"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\System32\\ieframe.dll", "name": "Microsoft Url Search Hook", "source": "ie_extensions", "vendor": "", "version": "11.0.26100.4343"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.VCLibs.140.00.UWPDesktop_14.0.33519.0_x64__8wekyb3d8bbwe", "name": "Microsoft Visual C++ 2015 UWP Desktop Runtime Package", "source": "programs", "vendor": "Microsoft Platform Extensions", "version": "14.0.33519.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.VCLibs.140.00_14.0.33519.0_x64__8wekyb3d8bbwe", "name": "Microsoft Visual C++ 2015 UWP Runtime Package", "source": "programs", "vendor": "Microsoft Platform Extensions", "version": "14.0.33519.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Users\\zach\\AppData\\Local\\Programs\\Microsoft VS Code\\", "name": "Microsoft Visual Studio Code (User)", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.101.2"},
		{"extension_for": "", "extension_id": "", "installed_path": "\"C:\\Program Files (x86)\\Microsoft Visual Studio\\Installer\"", "name": "Microsoft Visual Studio Installer", "source": "programs", "vendor": "Microsoft Corporation", "version": "3.12.2320.19252"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.AAD.BrokerPlugin_cw5n1h2txyewy", "name": "Microsoft.AAD.BrokerPlugin", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "1000.19580.1000.2"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.AV1VideoExtension_1.3.20.0_x64__8wekyb3d8bbwe", "name": "Microsoft.AV1VideoExtension", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.3.20.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.AVCEncoderVideoExtension_1.1.17.0_x64__8wekyb3d8bbwe", "name": "Microsoft.AVCEncoderVideoExtension", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.1.17.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.AccountsControl_cw5n1h2txyewy", "name": "Microsoft.AccountsControl", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.26100.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.ApplicationCompatibilityEnhancements_1.2411.16.0_x64__8wekyb3d8bbwe", "name": "Microsoft.ApplicationCompatibilityEnhancements", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2411.16.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.AsyncTextService_8wekyb3d8bbwe", "name": "Microsoft.AsyncTextService", "source": "programs", "vendor": "CN=Microsoft Corporation, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.26100.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.BingSearch_1.1.34.0_x64__8wekyb3d8bbwe", "name": "Microsoft.BingSearch", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.1.34.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.BioEnrollment_cw5n1h2txyewy", "name": "Microsoft.BioEnrollment", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.19587.1000"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.CommandPalette_0.2.1.0_x64__8wekyb3d8bbwe", "name": "Microsoft.CommandPalette", "source": "programs", "vendor": "Microsoft Corporation", "version": "0.2.1.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\microsoft.creddialoghost_cw5n1h2txyewy", "name": "Microsoft.CredDialogHost", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.19595.1001"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.DesktopAppInstaller_1.26.400.0_x64__8wekyb3d8bbwe", "name": "Microsoft.DesktopAppInstaller", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.26.400.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\Microsoft.ECApp_8wekyb3d8bbwe", "name": "Microsoft.ECApp", "source": "programs", "vendor": "CN=Microsoft Corporation, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.26100.4061"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.Edge.GameAssist_1.0.3336.0_x64__8wekyb3d8bbwe", "name": "Microsoft.Edge.GameAssist", "source": "programs", "vendor": "CN=Microsoft Corporation, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "1.0.3336.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.GetHelp_10.2409.22951.0_x64__8wekyb3d8bbwe", "name": "Microsoft.GetHelp", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.2409.22951.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.HEIFImageExtension_1.2.20.0_x64__8wekyb3d8bbwe", "name": "Microsoft.HEIFImageExtension", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2.20.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.LockApp_cw5n1h2txyewy", "name": "Microsoft.LockApp", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.26100.4202"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.MPEG2VideoExtension_1.2.10.0_x64__8wekyb3d8bbwe", "name": "Microsoft.MPEG2VideoExtension", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2.10.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.MSPaint_6.2410.13017.0_x64__8wekyb3d8bbwe", "name": "Microsoft.MSPaint", "source": "programs", "vendor": "Microsoft Corporation", "version": "6.2410.13017.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.MicrosoftEdgeDevToolsClient_8wekyb3d8bbwe", "name": "Microsoft.MicrosoftEdgeDevToolsClient", "source": "programs", "vendor": "CN=Microsoft Corporation, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "1000.25128.1000.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.Paint_11.2504.531.0_x64__8wekyb3d8bbwe", "name": "Microsoft.Paint", "source": "programs", "vendor": "Microsoft Corporation", "version": "11.2504.531.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.People_10.2202.100.0_x64__8wekyb3d8bbwe", "name": "Microsoft.People", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.2202.100.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.PowerAutomateDesktop_1.0.1420.0_x64__8wekyb3d8bbwe", "name": "Microsoft.PowerAutomateDesktop", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.0.1420.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.RawImageExtension_2.5.5.0_x64__8wekyb3d8bbwe", "name": "Microsoft.RawImageExtension", "source": "programs", "vendor": "Microsoft Corporation", "version": "2.5.5.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.ScreenSketch_11.2504.42.0_x64__8wekyb3d8bbwe", "name": "Microsoft.ScreenSketch", "source": "programs", "vendor": "Microsoft Corporation", "version": "11.2504.42.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.SecHealthUI_1000.27840.1000.0_x64__8wekyb3d8bbwe", "name": "Microsoft.SecHealthUI", "source": "programs", "vendor": "Microsoft Corporation", "version": "1000.27840.1000.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.StorePurchaseApp_22505.1401.0.0_x64__8wekyb3d8bbwe", "name": "Microsoft.StorePurchaseApp", "source": "programs", "vendor": "Microsoft Corporation", "version": "22505.1401.0.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.UI.Xaml.2.0_2.1810.18004.0_x64__8wekyb3d8bbwe", "name": "Microsoft.UI.Xaml.2.0", "source": "programs", "vendor": "Microsoft Platform Extensions", "version": "2.1810.18004.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.UI.Xaml.2.7_7.2409.9001.0_x64__8wekyb3d8bbwe", "name": "Microsoft.UI.Xaml.2.7", "source": "programs", "vendor": "Microsoft Platform Extensions", "version": "7.2409.9001.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.UI.Xaml.2.8_8.2310.30001.0_x64__8wekyb3d8bbwe", "name": "Microsoft.UI.Xaml.2.8", "source": "programs", "vendor": "Microsoft Platform Extensions", "version": "8.2310.30001.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\Microsoft.UI.Xaml.CBS_8wekyb3d8bbwe", "name": "Microsoft.UI.Xaml.CBS", "source": "programs", "vendor": "Microsoft Platform Extensions", "version": "9.2311.10002.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.VP9VideoExtensions_1.2.6.0_x64__8wekyb3d8bbwe", "name": "Microsoft.VP9VideoExtensions", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2.6.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WebMediaExtensions_1.2.14.0_x64__8wekyb3d8bbwe", "name": "Microsoft.WebMediaExtensions", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2.14.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WebpImageExtension_1.2.10.0_x64__8wekyb3d8bbwe", "name": "Microsoft.WebpImageExtension", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2.10.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Win32WebViewHost_cw5n1h2txyewy", "name": "Microsoft.Win32WebViewHost", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.26100.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.AppRep.ChxApp_cw5n1h2txyewy", "name": "Microsoft.Windows.Apprep.ChxApp", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "1000.25128.1000.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsCalculator_11.2502.2.0_x64__8wekyb3d8bbwe", "name": "Microsoft.WindowsCalculator", "source": "programs", "vendor": "Microsoft Corporation", "version": "11.2502.2.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsCamera_2025.2505.2.0_x64__8wekyb3d8bbwe", "name": "Microsoft.WindowsCamera", "source": "programs", "vendor": "Microsoft Corporation", "version": "2025.2505.2.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsNotepad_11.2504.62.0_x64__8wekyb3d8bbwe", "name": "Microsoft.WindowsNotepad", "source": "programs", "vendor": "Microsoft Corporation", "version": "11.2504.62.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsTerminal_1.22.11141.0_x64__8wekyb3d8bbwe", "name": "Microsoft.WindowsTerminal", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.22.11141.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.XboxGameCallableUI_cw5n1h2txyewy", "name": "Microsoft.XboxGameCallableUI", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "1000.25128.1000.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.XboxIdentityProvider_12.115.1001.0_x64__8wekyb3d8bbwe", "name": "Microsoft.XboxIdentityProvider", "source": "programs", "vendor": "Microsoft Corporation", "version": "12.115.1001.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.XboxSpeechToTextOverlay_1.97.17002.0_neutral_split.scale-125_8wekyb3d8bbwe", "name": "Microsoft.XboxSpeechToTextOverlay", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.97.17002.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.YourPhone_1.25052.76.0_x64__8wekyb3d8bbwe", "name": "Microsoft.YourPhone", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.25052.76.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.ZuneMusic_11.2505.2.0_x64__8wekyb3d8bbwe", "name": "Microsoft.ZuneMusic", "source": "programs", "vendor": "Microsoft Corporation", "version": "11.2505.2.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\SxS\\MicrosoftWindows.54792954.Filons_cw5n1h2txyewy", "name": "MicrosoftWindows.54792954.Filons", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.4351.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\SxS\\MicrosoftWindows.56978801.Voiess_cw5n1h2txyewy", "name": "MicrosoftWindows.56978801.Voiess", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.4351.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\SxS\\MicrosoftWindows.57058570.Speion_cw5n1h2txyewy", "name": "MicrosoftWindows.57058570.Speion", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.4351.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\SxS\\MicrosoftWindows.57074914.Livtop_cw5n1h2txyewy", "name": "MicrosoftWindows.57074914.Livtop", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.4351.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\MicrosoftWindows.Client.CBS_cw5n1h2txyewy", "name": "MicrosoftWindows.Client.CBS", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.107.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\MicrosoftWindows.Client.Core_cw5n1h2txyewy", "name": "MicrosoftWindows.Client.Core", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.46.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\MicrosoftWindows.Client.CoreAI_cw5n1h2txyewy", "name": "MicrosoftWindows.Client.CoreAI", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.4351.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\WINDOWS\\SystemApps\\MicrosoftWindows.Client.FileExp_cw5n1h2txyewy", "name": "MicrosoftWindows.Client.FileExp", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.3.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\MicrosoftWindows.Client.OOBE_cw5n1h2txyewy", "name": "MicrosoftWindows.Client.OOBE", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.7.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\MicrosoftWindows.Client.Photon_cw5n1h2txyewy", "name": "MicrosoftWindows.Client.Photon", "source": "programs", "vendor": "Microsoft Windows", "version": "1000.26100.8.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\MicrosoftWindows.CrossDevice_1.25061.25.0_x64__cw5n1h2txyewy", "name": "MicrosoftWindows.CrossDevice", "source": "programs", "vendor": "Microsoft Windows", "version": "1.25061.25.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\Mozilla Firefox", "name": "Mozilla Firefox (x64 en-US)", "source": "programs", "vendor": "Mozilla", "version": "139.0.4"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.OutlookForWindows_1.2025.129.300_x64__8wekyb3d8bbwe", "name": "Outlook for Windows", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.2025.129.300"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.PinningConfirmationDialog_cw5n1h2txyewy", "name": "PinningConfirmationDialog", "source": "programs", "vendor": "Microsoft Corporation", "version": "1000.25140.1001.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\PowerToys\\", "name": "PowerToys (Preview)", "source": "programs", "vendor": "Microsoft Corporation", "version": "0.91.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "PowerToys (Preview) x64", "source": "programs", "vendor": "Microsoft Corporation", "version": "0.91.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Strawberry\\", "name": "Strawberry Perl (64-bit)", "source": "programs", "vendor": "strawberryperl.com project", "version": "5.38.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\MicrosoftWindows.UndockedDevKit_cw5n1h2txyewy", "name": "UDK Package", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.26100.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\Microsoft Visual Studio\\2022\\Community", "name": "Visual Studio Community 2022", "source": "programs", "vendor": "Microsoft Corporation", "version": "17.12.4"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WidgetsPlatformRuntime_1.6.9.0_x64__8wekyb3d8bbwe", "name": "Widgets Platform Runtime", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.6.9.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "WinAppDeploy", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.1.20348.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\MicrosoftWindows.Client.WebExperience_525.15301.20.0_x64__cw5n1h2txyewy", "name": "Windows Web Experience Pack", "source": "programs", "vendor": "Microsoft Windows", "version": "525.15301.20.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Windows.CBSPreview_cw5n1h2txyewy", "name": "Windows.CBSPreview", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "10.0.19580.1000"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Windows.PrintDialog_cw5n1h2txyewy", "name": "Windows.PrintDialog", "source": "programs", "vendor": "CN=Microsoft Windows, O=Microsoft Corporation, L=Redmond, S=Washington, C=US", "version": "6.2.3.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsAppRuntime.1.3_3000.934.1904.0_x86__8wekyb3d8bbwe", "name": "WindowsAppRuntime.1.3", "source": "programs", "vendor": "Microsoft Corporation", "version": "3000.934.1904.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsAppRuntime.1.4_4000.1136.2333.0_x64__8wekyb3d8bbwe", "name": "WindowsAppRuntime.1.4", "source": "programs", "vendor": "Microsoft Corporation", "version": "4000.1136.2333.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsAppRuntime.1.5_5001.373.1736.0_x64__8wekyb3d8bbwe", "name": "WindowsAppRuntime.1.5", "source": "programs", "vendor": "Microsoft Corporation", "version": "5001.373.1736.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsAppRuntime.1.6_6000.486.517.0_x64__8wekyb3d8bbwe", "name": "WindowsAppRuntime.1.6", "source": "programs", "vendor": "Microsoft Corporation", "version": "6000.486.517.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.WindowsAppRuntime.1.7_7000.522.1444.0_x64__8wekyb3d8bbwe", "name": "WindowsAppRuntime.1.7", "source": "programs", "vendor": "Microsoft Corporation", "version": "7000.522.1444.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.GamingApp_2506.1001.20.0_x64__8wekyb3d8bbwe", "name": "Xbox", "source": "programs", "vendor": "Microsoft Corporation", "version": "2506.1001.20.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.XboxGameOverlay_1.54.4001.0_x64__8wekyb3d8bbwe", "name": "Xbox Game Bar Plugin", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.54.4001.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\Microsoft.Xbox.TCUI_1.24.10001.0_x64__8wekyb3d8bbwe", "name": "Xbox TCUI", "source": "programs", "vendor": "Microsoft Corporation", "version": "1.24.10001.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Windows\\SystemApps\\Microsoft.Windows.FileExplorer_cw5n1h2txyewy", "name": "c5e2524a-ea46-4f67-841f-6a9465d9d515", "source": "programs", "vendor": "Microsoft Corporation", "version": "10.0.26100.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Program Files\\WindowsApps\\microsoft.windowscommunicationsapps_16005.14326.22342.0_x64__8wekyb3d8bbwe", "name": "microsoft.windowscommunicationsapps", "source": "programs", "vendor": "Microsoft Corporation", "version": "16005.14326.22342.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "vcpp_crt.redist.clickonce", "source": "programs", "vendor": "Microsoft Corporation", "version": "14.29.30157"},
		{"extension_for": "", "bundle_identifier": "", "extension_id": "99b17261-8f6e-45f0-9ad5-a69c6f509a4f", "installed_path": "/c:/Users/zach/.vscode/extensions/ms-vscode.cpptools-themes-2.0.0", "last_opened_at": "", "name": "ms-vscode.cpptools-themes", "source": "vscode_extensions", "vendor": "Microsoft", "version": "2.0.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "C:\\Users\\zach\\AppData\\Local\\Programs\\Python\\Python312\\Lib\\site-packages\\pip-23.2.1.dist-info", "name": "pip", "source": "python_packages", "vendor": "", "version": "23.2.1"},
	}
	softwareWithLastUsed := processFunc(softwareResults, prefetchResults)

	for _, software := range softwareWithLastUsed {
		if software["source"] != "programs" {
			// Last opened at should only be set for programs
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["installed_path"] == "C:\\Windows\\System32\\" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "Strawberry Perl (64-bit)" {
			assert.Equal(t, "1749664524", software["last_opened_at"])
		}

		if software["name"] == "Microsoft.MSPaint" {
			assert.Equal(t, "1751739848", software["last_opened_at"])
		}

		if software["name"] == "Microsoft.Paint" {
			assert.Equal(t, "1751739842", software["last_opened_at"])
		}

		if software["name"] == "Microsoft Visual Studio Code (User)" {
			assert.Equal(t, "1751756772", software["last_opened_at"])
		}

		if software["name"] == "CMake" {
			assert.Equal(t, "1751756665", software["last_opened_at"])
		}

		if software["name"] == "Mozilla Firefox (x64 en-US)" {
			assert.Equal(t, "1751755087", software["last_opened_at"])
		}
	}
}

// adobePluginsColumns are the columns the software_adobe_plugins query reports, which
// are also the row keys the software ingestion reads.
var adobePluginsColumns = []string{
	"name", "version", "bundle_identifier", "extension_id", "extension_for",
	"source", "vendor", "last_opened_at", "installed_path",
}

// selectedColumns returns the output column names of a single-table SELECT query: the
// alias when an item has one, the column name otherwise. It splits the SELECT list on
// commas rather than on newlines, so reformatting the query doesn't change the result.
func selectedColumns(t *testing.T, query string) []string {
	t.Helper()
	_, selectList, ok := strings.Cut(query, "SELECT")
	require.True(t, ok, "query has no SELECT")
	selectList, _, ok = strings.Cut(selectList, "FROM")
	require.True(t, ok, "query has no FROM")

	var columns []string
	for item := range strings.SplitSeq(selectList, ",") {
		item = strings.TrimSpace(item)
		require.NotEmpty(t, item, "empty item in SELECT list")
		if _, alias, ok := strings.Cut(item, " AS "); ok {
			item = alias
		}
		columns = append(columns, strings.TrimSpace(item))
	}
	require.NotEmpty(t, columns, "no columns parsed out of query")
	return columns
}

// TestSoftwareLinuxPacmanVersion runs the pacman software query against sqlite,
// which osquery embeds, to check the epoch is dropped and pkgrel becomes release.
func TestSoftwareLinuxPacmanVersion(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE fleetd_pacman_packages (name TEXT, version TEXT, arch TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO fleetd_pacman_packages VALUES
		('ffmpeg', '2:9.0.1-4', 'x86_64'),
		('curl', '8.16.0-1', 'x86_64'),
		('linux-omarchy', '6.17.1.arch1-2', 'x86_64'),
		('some-split', '1:2.0-3.1', 'any'),
		('no-release', '1.2.3', 'any')`)
	require.NoError(t, err)

	rows, err := db.Query(softwareLinuxPacman.Query)
	require.NoError(t, err)
	defer rows.Close()

	type pkg struct{ name, version, release, source, arch string }
	var got []pkg
	for rows.Next() {
		var p pkg
		var extensionID, extensionFor, vendor, installedPath string
		require.NoError(t, rows.Scan(&p.name, &p.version, &extensionID, &extensionFor, &p.source, &p.release, &vendor, &p.arch, &installedPath))
		got = append(got, p)
	}
	require.NoError(t, rows.Err())

	require.Equal(t, []pkg{
		{name: "ffmpeg", version: "9.0.1", release: "4", source: "pacman_packages", arch: "x86_64"},
		{name: "curl", version: "8.16.0", release: "1", source: "pacman_packages", arch: "x86_64"},
		{name: "linux-omarchy", version: "6.17.1.arch1", release: "2", source: "pacman_packages", arch: "x86_64"},
		{name: "some-split", version: "2.0", release: "3.1", source: "pacman_packages", arch: "any"},
		{name: "no-release", version: "1.2.3", release: "", source: "pacman_packages", arch: "any"},
	}, got)
}

// TestSoftwareLinuxNix runs the Nix software query against sqlite, which osquery embeds.
func TestSoftwareLinuxNix(t *testing.T) {
	require.Equal(t, []string{"nixos"}, softwareLinuxNix.Platforms)
	require.Equal(t, discoveryTable("fleetd_nix_packages"), softwareLinuxNix.Discovery)
	require.Nil(t, softwareLinuxNix.IngestFunc)
	require.Nil(t, softwareLinuxNix.DirectIngestFunc)

	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE fleetd_nix_packages (name TEXT, version TEXT, output TEXT, store_path TEXT, direct INTEGER, profiles TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO fleetd_nix_packages VALUES
		('openssl', '3.0.14', '', '/nix/store/aaa-openssl-3.0.14', 0, ''),
		('openssl', '3.0.14', 'bin', '/nix/store/bbb-openssl-3.0.14-bin', 1, 'system')`)
	require.NoError(t, err)

	rows, err := db.Query(softwareLinuxNix.Query)
	require.NoError(t, err)
	defer rows.Close()

	type pkg struct{ name, version, source, installedPath string }
	var got []pkg
	for rows.Next() {
		var p pkg
		var extensionID, extensionFor, release, vendor, arch string
		require.NoError(t, rows.Scan(&p.name, &p.version, &extensionID, &extensionFor, &p.source, &release, &vendor, &arch, &p.installedPath))
		got = append(got, p)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []pkg{
		{name: "openssl", version: "3.0.14", source: "nix_packages", installedPath: "/nix/store/aaa-openssl-3.0.14"},
		{name: "openssl", version: "3.0.14", source: "nix_packages", installedPath: "/nix/store/bbb-openssl-3.0.14-bin"},
	}, got)
}

func TestSoftwareAdobePlugins(t *testing.T) {
	// Adobe Creative Cloud doesn't run on Linux, and the adobe_plugins table only
	// exists on fleetd builds that ship it.
	require.Equal(t, []string{"darwin", "windows"}, softwareAdobePlugins.Platforms)
	require.Equal(t, discoveryTable("adobe_plugins"), softwareAdobePlugins.Discovery)

	// The results of this query are appended to the main software queries, so it
	// must not ingest anything on its own.
	require.Nil(t, softwareAdobePlugins.IngestFunc)
	require.Nil(t, softwareAdobePlugins.DirectIngestFunc)

	// The query reports exactly the columns the software ingestion reads, so a renamed
	// or dropped alias (e.g. bundle_id not aliased to bundle_identifier) fails here
	// instead of silently ingesting an empty field.
	require.Equal(t, adobePluginsColumns, selectedColumns(t, softwareAdobePlugins.Query))
	require.Contains(t, softwareAdobePlugins.Query, "FROM adobe_plugins")

	// The fleetd table emits its own rows, one per plugin, including a user column, so
	// there is no cached_users join.
	require.NotContains(t, strings.ToUpper(softwareAdobePlugins.Query), "JOIN")
	// No scan_level constraint, so the table's default (standard) scan level is used.
	require.NotContains(t, softwareAdobePlugins.Query, "scan_level")

	// bundle_identifier and extension_for stay empty, and the plugin's bundle id goes in
	// extension_id, which is not part of a software title's identity. Storing either of the
	// other two puts plugin titles on keys they can collide with (a macOS app with the same
	// bundle id, the extension directory name when the manifest can't be read, or a manifest
	// that changes which applications it supports), and a dropped title leaves the software
	// row with no title at all.
	require.Contains(t, softwareAdobePlugins.Query, "'' AS bundle_identifier")
	require.Contains(t, softwareAdobePlugins.Query, "bundle_id AS extension_id")
	require.Contains(t, softwareAdobePlugins.Query, "'' AS extension_for")
	require.NotContains(t, softwareAdobePlugins.Query, "bundle_id AS bundle_identifier")
	require.NotContains(t, softwareAdobePlugins.Query, "host_application")
}

func TestDirectIngestSoftwareAdobePlugins(t *testing.T) {
	ds := new(mock.Store)
	host := fleet.Host{ID: 1, Platform: "darwin"}

	// Rows as the software_adobe_plugins query reports them: one plugin with a manifest, and
	// one whose manifest is missing or unparseable, for which fleetd falls back to the
	// extension's directory name and leaves the other fields empty. extension_for is empty for
	// every row, because the query doesn't select the table's host_application.
	withManifest := map[string]string{
		"name":              "Artisan Pro X",
		"version":           "1.3.3",
		"bundle_identifier": "",
		"extension_id":      "com.vendorx.artisanprox",
		"extension_for":     "",
		"source":            "adobe_plugins",
		"vendor":            "VendorX",
		"last_opened_at":    "",
		"installed_path":    "/Library/Application Support/Adobe/CEP/extensions/com.vendorx.artisanprox",
	}
	withoutManifest := map[string]string{
		"name":              "com.vendory.colorizer",
		"version":           "",
		"bundle_identifier": "",
		"extension_id":      "",
		"extension_for":     "",
		"source":            "adobe_plugins",
		"vendor":            "",
		"last_opened_at":    "",
		"installed_path":    "/Library/Application Support/Adobe/UXP/extensions/com.vendory.colorizer",
	}
	for _, row := range []map[string]string{withManifest, withoutManifest} {
		require.ElementsMatch(t, adobePluginsColumns, maps.Keys(row))
	}

	var gotSoftware []fleet.Software
	ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
		gotSoftware = software
		return nil, nil
	}
	var gotPaths []string
	ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
		gotPaths = maps.Keys(sPaths)
		return nil
	}

	require.NoError(t, directIngestSoftware(t.Context(), slog.New(slog.DiscardHandler), &host, ds,
		[]map[string]string{withManifest, withoutManifest}))

	require.Equal(t, []fleet.Software{
		{
			Name:        "Artisan Pro X",
			Version:     "1.3.3",
			Source:      "adobe_plugins",
			Vendor:      "VendorX",
			ExtensionID: "com.vendorx.artisanprox",
		},
		{
			Name:   "com.vendory.colorizer",
			Source: "adobe_plugins",
		},
	}, gotSoftware)

	require.Len(t, gotPaths, 2)
	for _, row := range []map[string]string{withManifest, withoutManifest} {
		require.Contains(t, strings.Join(gotPaths, " "),
			row["installed_path"]+fleet.SoftwareFieldSeparator)
	}
}

func TestWindowsAcrobatDC(t *testing.T) {
	processFunc := SoftwareOverrideQueries["windows_acrobat_dc"].SoftwareProcessResults
	softwareResults := []map[string]string{
		{"name": "Adobe Acrobat Reader 64-bit"},
		{"name": "Adobe Acrobat 2017"},
		{"name": "Acrobat Reader"},
	}

	testCases := []struct {
		name            string
		registryResults []map[string]string
		expected        []map[string]string
	}{
		{
			name:            "no registry results",
			registryResults: nil,
			expected:        softwareResults,
		},
		{
			name: "registry results",
			registryResults: []map[string]string{
				{"present": ""},
			},
			expected: []map[string]string{
				{"name": "Adobe Acrobat Reader DC 64-bit"},
				{"name": "Adobe Acrobat DC 2017"},
				{"name": "Acrobat Reader DC"},
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			result := processFunc(softwareResults, testCase.registryResults)
			require.Equal(t, testCase.expected, result)
		})
	}
}

func TestWindowsProgramFilesScan(t *testing.T) {
	processFunc := SoftwareOverrideQueries["windows_program_files_scan"].SoftwareProcessResults

	testCases := []struct {
		name            string
		mainResults     []map[string]string
		fileScanResults []map[string]string
		expected        []map[string]string
	}{
		{
			name: "no file scan results returns main unchanged",
			mainResults: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
			},
			fileScanResults: nil,
			expected: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
			},
		},
		{
			name: "all duplicates filtered out",
			mainResults: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
				{"name": "CMake", "source": "programs", "installed_path": `C:\Program Files\CMake\`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\Git\cmd\git.exe`, "filename": "git.exe", "product_version": "2.43.0", "file_version": "2.43.0"},
				{"path": `C:\Program Files\CMake\bin\cmake.exe`, "filename": "cmake.exe", "product_version": "3.28.1", "file_version": "3.28.1"},
			},
			expected: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
				{"name": "CMake", "source": "programs", "installed_path": `C:\Program Files\CMake\`},
			},
		},
		{
			name: "new entries appended with correct columns",
			mainResults: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\Adobe\DNG Converter\DNGConverter.exe`, "filename": "DNGConverter.exe", "product_version": "16.1", "file_version": "16.1.0.0"},
			},
			expected: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
				{
					"name": "DNGConverter.exe", "version": "16.1", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Adobe\DNG Converter`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name:        "Windows Defender row from the WinDefend service is appended",
			mainResults: []map[string]string{},
			fileScanResults: []map[string]string{
				{"path": `C:\ProgramData\Microsoft\Windows Defender\Platform\4.18.26100.4-0\MsMpEng.exe`, "filename": "MsMpEng.exe", "product_version": "4.18.26100.4", "file_version": "4.18.26100.4"},
				{"path": `C:\Program Files\SomeApp\app.exe`, "filename": "app.exe", "product_version": "1.0", "file_version": "1.0.0.0"},
			},
			expected: []map[string]string{
				{
					"name": "MsMpEng.exe", "version": "4.18.26100.4", "source": "programs",
					"vendor": "", "installed_path": `C:\ProgramData\Microsoft\Windows Defender\Platform\4.18.26100.4-0`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
				{
					"name": "app.exe", "version": "1.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\SomeApp`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "Windows Defender row is kept when programs entries are installed elsewhere",
			mainResults: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
				{"name": "Windows Tool", "source": "programs", "installed_path": `C:\ProgramData\Microsoft\Windows`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\ProgramData\Microsoft\Windows Defender\Platform\4.18.26100.4-0\MsMpEng.exe`, "filename": "MsMpEng.exe", "product_version": "4.18.26100.4", "file_version": "4.18.26100.4"},
			},
			expected: []map[string]string{
				{"name": "Git", "source": "programs", "installed_path": `C:\Program Files\Git\`},
				{"name": "Windows Tool", "source": "programs", "installed_path": `C:\ProgramData\Microsoft\Windows`},
				{
					"name": "MsMpEng.exe", "version": "4.18.26100.4", "source": "programs",
					"vendor": "", "installed_path": `C:\ProgramData\Microsoft\Windows Defender\Platform\4.18.26100.4-0`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name:        "Windows Defender in-box copy is reported when the service still runs it",
			mainResults: []map[string]string{},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\Windows Defender\MsMpEng.exe`, "filename": "MsMpEng.exe", "product_version": "4.18.1909.6", "file_version": "4.18.1909.6"},
			},
			expected: []map[string]string{
				{
					"name": "MsMpEng.exe", "version": "4.18.1909.6", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Windows Defender`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name:        "version falls back to file_version when product_version is empty",
			mainResults: []map[string]string{},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\SomeApp\app.exe`, "filename": "app.exe", "product_version": "", "file_version": "1.0.0.0"},
			},
			expected: []map[string]string{
				{
					"name": "app.exe", "version": "1.0.0.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\SomeApp`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "case-insensitive path matching deduplicates",
			mainResults: []map[string]string{
				{"name": "Adobe Acrobat", "source": "programs", "installed_path": `C:\Program Files\Adobe`},
			},
			fileScanResults: []map[string]string{
				{"path": `c:\program files\Adobe\subfolder\tool.exe`, "filename": "tool.exe", "product_version": "1.0", "file_version": "1.0"},
			},
			expected: []map[string]string{
				{"name": "Adobe Acrobat", "source": "programs", "installed_path": `C:\Program Files\Adobe`},
			},
		},
		{
			name: "exe in parent directory of known install path is not a duplicate",
			mainResults: []map[string]string{
				{"name": "GoLand", "source": "programs", "installed_path": `C:\Program Files\JetBrains\GoLand 2025.3.3`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\JetBrains\updater.exe`, "filename": "updater.exe", "product_version": "1.0", "file_version": "1.0"},
			},
			expected: []map[string]string{
				{"name": "GoLand", "source": "programs", "installed_path": `C:\Program Files\JetBrains\GoLand 2025.3.3`},
				{
					"name": "updater.exe", "version": "1.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\JetBrains`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "drive root installed_path does not suppress file scan results",
			mainResults: []map[string]string{
				{"name": "SomeTool", "source": "programs", "installed_path": `C:\`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\NewApp\app.exe`, "filename": "app.exe", "product_version": "1.0", "file_version": "1.0"},
			},
			expected: []map[string]string{
				{"name": "SomeTool", "source": "programs", "installed_path": `C:\`},
				{
					"name": "app.exe", "version": "1.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\NewApp`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "system32 installed_path does not suppress file scan results",
			mainResults: []map[string]string{
				{"name": "SysTool", "source": "programs", "installed_path": `C:\Windows\System32`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\AnotherApp\tool.exe`, "filename": "tool.exe", "product_version": "3.0", "file_version": "3.0"},
			},
			expected: []map[string]string{
				{"name": "SysTool", "source": "programs", "installed_path": `C:\Windows\System32`},
				{
					"name": "tool.exe", "version": "3.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\AnotherApp`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "Program Files root installed_path does not suppress file scan results",
			mainResults: []map[string]string{
				{"name": "BadEntry", "source": "programs", "installed_path": `C:\Program Files`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\SomeVendor\app.exe`, "filename": "app.exe", "product_version": "2.0", "file_version": "2.0"},
			},
			expected: []map[string]string{
				{"name": "BadEntry", "source": "programs", "installed_path": `C:\Program Files`},
				{
					"name": "app.exe", "version": "2.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\SomeVendor`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "exe matched by folder name when the program has no install_location",
			mainResults: []map[string]string{
				{"name": "7-Zip 26.06 (x64 edition)", "source": "programs", "installed_path": ""},
				{"name": "Node.js", "source": "programs", "installed_path": ""},
				{"name": "Git", "source": "programs", "installed_path": ""},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\7-Zip\7z.exe`, "filename": "7z.exe", "product_version": "26.06", "file_version": "26.6.0.0"},
				{"path": `C:\Program Files\7-Zip\7zFM.exe`, "filename": "7zFM.exe", "product_version": "26.06", "file_version": "26.6.0.0"},
				{"path": `C:\Program Files\nodejs\node.exe`, "filename": "node.exe", "product_version": "26.13.0", "file_version": "26.13.0.0"},
				{"path": `C:\Program Files\Git\cmd\git.exe`, "filename": "git.exe", "product_version": "2.43.0", "file_version": "2.43.0"},
			},
			expected: []map[string]string{
				{"name": "7-Zip 26.06 (x64 edition)", "source": "programs", "installed_path": ""},
				{"name": "Node.js", "source": "programs", "installed_path": ""},
				{"name": "Git", "source": "programs", "installed_path": ""},
			},
		},
		{
			name: "folder name must match the whole program name",
			mainResults: []map[string]string{
				{"name": "Adobe Acrobat (64-bit)", "source": "programs", "installed_path": ""},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\Adobe\DNG Converter\DNGConverter.exe`, "filename": "DNGConverter.exe", "product_version": "16.1", "file_version": "16.1.0.0"},
			},
			expected: []map[string]string{
				{"name": "Adobe Acrobat (64-bit)", "source": "programs", "installed_path": ""},
				{
					"name": "DNGConverter.exe", "version": "16.1", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Adobe\DNG Converter`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "only trailing versions, years and parenthesized parts are trimmed from program names",
			mainResults: []map[string]string{
				{"name": "7-Zip-26.06", "source": "programs", "installed_path": ""},
				{"name": "Autodesk 3ds Max 2026", "source": "programs", "installed_path": ""},
				{"name": "Microsoft 365 Apps for enterprise - en-us", "source": "programs", "installed_path": ""},
				{"name": "Acme (CAD) Suite", "source": "programs", "installed_path": ""},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\Acme Suite\viewer.exe`, "filename": "viewer.exe", "product_version": "3.0", "file_version": "3.0.0.0"},
				{"path": `C:\Program Files\7-Zip\7z.exe`, "filename": "7z.exe", "product_version": "26.06", "file_version": "26.6.0.0"},
				{"path": `C:\Program Files\Autodesk\AutoCAD 2026\acad.exe`, "filename": "acad.exe", "product_version": "25.1", "file_version": "25.1.0.0"},
				{"path": `C:\Program Files\Microsoft\Tool\tool.exe`, "filename": "tool.exe", "product_version": "1.0", "file_version": "1.0"},
			},
			expected: []map[string]string{
				{"name": "7-Zip-26.06", "source": "programs", "installed_path": ""},
				{"name": "Autodesk 3ds Max 2026", "source": "programs", "installed_path": ""},
				{"name": "Microsoft 365 Apps for enterprise - en-us", "source": "programs", "installed_path": ""},
				{"name": "Acme (CAD) Suite", "source": "programs", "installed_path": ""},
				{
					"name": "viewer.exe", "version": "3.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Acme Suite`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
				{
					"name": "acad.exe", "version": "25.1", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Autodesk\AutoCAD 2026`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
				{
					"name": "tool.exe", "version": "1.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Microsoft\Tool`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name:        "Windows component folders and uninstallers are skipped",
			mainResults: []map[string]string{},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\Internet Explorer\iexplore.exe`, "filename": "iexplore.exe", "product_version": "11.0.26100.1", "file_version": "11.0.26100.1"},
				{"path": `C:\Program Files\Windows Media Player\wmplayer.exe`, "filename": "wmplayer.exe", "product_version": "12.0.26100.1", "file_version": "12.0.26100.1"},
				{"path": `C:\Program Files\Common Files\microsoft shared\helper.exe`, "filename": "helper.exe", "product_version": "1.0", "file_version": "1.0"},
				{"path": `C:\Program Files\Common Files\Acme\updater.exe`, "filename": "updater.exe", "product_version": "3.1", "file_version": "3.1"},
				{"path": `C:\Program Files\Windows Mail Sync\sync.exe`, "filename": "sync.exe", "product_version": "2.0", "file_version": "2.0"},
				{"path": `C:\Program Files\SomeApp\unins000.exe`, "filename": "unins000.exe", "product_version": "1.0", "file_version": "1.0"},
				{"path": `C:\Program Files\SomeApp\Uninstall.exe`, "filename": "Uninstall.exe", "product_version": "1.0", "file_version": "1.0"},
			},
			expected: []map[string]string{
				{
					"name": "updater.exe", "version": "3.1", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Common Files\Acme`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
				{
					"name": "sync.exe", "version": "2.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\Windows Mail Sync`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
		{
			name: "non-programs entries in main do not affect dedup",
			mainResults: []map[string]string{
				{"name": "1Password", "source": "chrome_extensions", "installed_path": `C:\Program Files\SomeApp`},
			},
			fileScanResults: []map[string]string{
				{"path": `C:\Program Files\SomeApp\app.exe`, "filename": "app.exe", "product_version": "2.0", "file_version": "2.0"},
			},
			expected: []map[string]string{
				{"name": "1Password", "source": "chrome_extensions", "installed_path": `C:\Program Files\SomeApp`},
				{
					"name": "app.exe", "version": "2.0", "source": "programs",
					"vendor": "", "installed_path": `C:\Program Files\SomeApp`,
					"extension_id": "", "extension_for": "", "upgrade_code": "",
					"release": "", "arch": "", "bundle_identifier": "", "last_opened_at": "",
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := processFunc(tc.mainResults, tc.fileScanResults)
			require.Equal(t, tc.expected, result)
		})
	}
}

func TestTPMPinConfigVerifyDirectIngest(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	ctx := t.Context()
	testHost := &fleet.Host{UUID: "test-uuid", ID: 1}

	noPIN := map[string]string{"name": "tpm_pin_set", "data": "0"}
	// policyRows builds the registry rows for a host already configured the way Fleet's PIN flow needs, with overrides
	// applied. An override with an empty value removes that registry value.
	policyRows := func(overrides map[string]string) []map[string]string {
		values := map[string]string{
			"UseTPMPIN":                    strconv.Itoa(microsoft_mdm.PolicyOptDropdownOptional),
			"UseEnhancedPin":               "1",
			"MinimumPIN":                   strconv.Itoa(microsoft_mdm.BitLockerPINMinLength),
			"DisallowStandardUserPINReset": "0",
			// Policies Fleet does not check live under the same key.
			"UseTPM": strconv.Itoa(microsoft_mdm.PolicyOptDropdownOptional),
		}
		maps.Copy(values, overrides)
		rows := []map[string]string{noPIN}
		for name, data := range values {
			if data != "" {
				rows = append(rows, map[string]string{"name": name, "data": data})
			}
		}
		return rows
	}

	tests := []struct {
		name    string
		host    *fleet.Host
		rows    []map[string]string
		wantCmd bool
	}{
		{
			name: "nil host",
			host: nil,
		},
		{
			name: "empty UUID host",
			host: &fleet.Host{UUID: ""},
		},
		{
			name:    "no policy key",
			host:    testHost,
			rows:    []map[string]string{noPIN},
			wantCmd: true,
		},
		{
			name: "a PIN is already set",
			host: testHost,
			rows: []map[string]string{{"name": "tpm_pin_set", "data": "1"}},
		},
		{
			name: "whether a PIN is set is unknown",
			host: testHost,
			rows: []map[string]string{},
		},
		{
			name: "everything already configured",
			host: testHost,
			rows: policyRows(nil),
		},
		{
			name: "a required PIN protector is fine",
			host: testHost,
			rows: policyRows(map[string]string{"UseTPMPIN": strconv.Itoa(microsoft_mdm.PolicyOptDropdownRequired)}),
		},
		{
			// Both are Windows' defaults, which already match what Fleet sets.
			name: "unset minimum length and unset standard user restriction are fine",
			host: testHost,
			rows: policyRows(map[string]string{"MinimumPIN": "", "DisallowStandardUserPINReset": ""}),
		},
		{
			name: "registry value names match regardless of case",
			host: testHost,
			rows: []map[string]string{
				noPIN,
				{"name": "usetpmpin", "data": strconv.Itoa(microsoft_mdm.PolicyOptDropdownOptional)},
				{"name": "USEENHANCEDPIN", "data": "1"},
			},
		},
		{
			name:    "an unset PIN protector policy",
			host:    testHost,
			rows:    policyRows(map[string]string{"UseTPMPIN": ""}),
			wantCmd: true,
		},
		{
			name:    "a disallowed PIN protector",
			host:    testHost,
			rows:    policyRows(map[string]string{"UseTPMPIN": strconv.Itoa(microsoft_mdm.PolicyOptDropdownDisallowed)}),
			wantCmd: true,
		},
		{
			name:    "an empty PIN protector policy",
			host:    testHost,
			rows:    append(policyRows(map[string]string{"UseTPMPIN": ""}), map[string]string{"name": "UseTPMPIN", "data": ""}),
			wantCmd: true,
		},
		{
			name:    "an unrecognized PIN protector policy",
			host:    testHost,
			rows:    policyRows(map[string]string{"UseTPMPIN": "3"}),
			wantCmd: true,
		},
		{
			name:    "enhanced PINs not configured",
			host:    testHost,
			rows:    policyRows(map[string]string{"UseEnhancedPin": ""}),
			wantCmd: true,
		},
		{
			name:    "enhanced PINs disabled",
			host:    testHost,
			rows:    policyRows(map[string]string{"UseEnhancedPin": "0"}),
			wantCmd: true,
		},
		{
			// A longer minimum would make Windows reject a PIN Fleet accepted.
			name:    "a longer minimum PIN length",
			host:    testHost,
			rows:    policyRows(map[string]string{"MinimumPIN": "8"}),
			wantCmd: true,
		},
		{
			name:    "a shorter minimum PIN length",
			host:    testHost,
			rows:    policyRows(map[string]string{"MinimumPIN": "4"}),
			wantCmd: true,
		},
		{
			name:    "standard users are not allowed to change their PIN",
			host:    testHost,
			rows:    policyRows(map[string]string{"DisallowStandardUserPINReset": "1"}),
			wantCmd: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)

			var inserted []*fleet.MDMWindowsCommand
			if tt.wantCmd {
				ds.MDMWindowsInsertCommandForHostsFunc = func(
					ctx context.Context,
					hostUUIDs []string,
					cmd *fleet.MDMWindowsCommand,
				) error {
					require.Equal(t, []string{tt.host.UUID}, hostUUIDs)
					require.NotNil(t, cmd)
					inserted = append(inserted, cmd)
					return nil
				}
			}

			ingestFunc := tpmPINQueries["tpm_pin_config_verify"].DirectIngestFunc
			require.NoError(t, ingestFunc(ctx, logger, tt.host, ds, tt.rows))
			if !tt.wantCmd {
				require.Empty(t, inserted)
				return
			}
			// Any mismatch sends one command that sets the startup policy and every PIN policy together.
			require.Len(t, inserted, 1)
			require.Equal(t, "./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication", inserted[0].TargetLocURI)
			raw := string(inserted[0].RawCommand)
			for _, locURI := range []string{
				"./Device/Vendor/MSFT/BitLocker/SystemDrivesRequireStartupAuthentication",
				"./Device/Vendor/MSFT/BitLocker/SystemDrivesMinimumPINLength",
				"./Device/Vendor/MSFT/BitLocker/SystemDrivesEnhancedPIN",
				"./Device/Vendor/MSFT/BitLocker/SystemDrivesDisallowStandardUsersCanChangePIN",
			} {
				require.Contains(t, raw, "<LocURI>"+locURI+"</LocURI>")
			}
		})
	}

	t.Run("a failed insert is returned", func(t *testing.T) {
		ds := new(mock.Store)
		ds.MDMWindowsInsertCommandForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand) error {
			return errors.New("insert failed")
		}
		ingestFunc := tpmPINQueries["tpm_pin_config_verify"].DirectIngestFunc
		require.ErrorContains(t, ingestFunc(ctx, logger, testHost, ds, []map[string]string{noPIN}), "insert failed")
	})
}

// TestBitlockerStartupPolicyRelaxDirectIngest covers the query that lifts a startup-authentication policy blocking
// Fleet from restoring BitLocker protection on an encrypted but unprotected volume.
func TestBitlockerStartupPolicyRelaxDirectIngest(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	ctx := t.Context()

	testHost := &fleet.Host{UUID: "test-uuid", ID: 1}
	row := func(value int) []map[string]string {
		return []map[string]string{{"data": strconv.Itoa(value)}}
	}

	tests := []struct {
		name      string
		host      *fleet.Host
		rows      []map[string]string
		wantCmd   bool
		wantError bool
	}{
		{
			name: "nil host",
			host: nil,
		},
		{
			name: "empty UUID host",
			host: &fleet.Host{UUID: ""},
		},
		{
			name:      "more rows than the query can return",
			host:      testHost,
			rows:      append(row(microsoft_mdm.PolicyOptDropdownDisallowed), row(microsoft_mdm.PolicyOptDropdownDisallowed)...),
			wantError: true,
		},
		{
			// The deadlock: policy forbids the only protector Fleet can add without the end user.
			name:    "a banned TPM-only protector is permitted so protection can be restored",
			host:    testHost,
			rows:    row(microsoft_mdm.PolicyOptDropdownDisallowed),
			wantCmd: true,
		},
		{
			name: "an already permitted TPM-only protector needs no command",
			host: testHost,
			rows: row(microsoft_mdm.PolicyOptDropdownOptional),
		},
		{
			// Required also permits the protector, so nothing is blocking the agent.
			name: "a required TPM-only protector needs no command",
			host: testHost,
			rows: row(microsoft_mdm.PolicyOptDropdownRequired),
		},
		{
			name: "an unset dropdown already permits a TPM-only protector",
			host: testHost,
			rows: []map[string]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)

			cmdInserted := false
			if tt.wantCmd {
				ds.MDMWindowsInsertCommandForHostsFunc = func(
					ctx context.Context,
					hostUUIDs []string,
					cmd *fleet.MDMWindowsCommand,
				) error {
					cmdInserted = true
					require.Equal(t, []string{tt.host.UUID}, hostUUIDs)
					require.NotNil(t, cmd)
					// The command has to permit a TPM-only protector, otherwise it does not unblock the agent.
					require.Contains(t, string(cmd.RawCommand),
						fmt.Sprintf(`ConfigureTPMUsageDropDown_Name" value="%d"`, microsoft_mdm.PolicyOptDropdownOptional))
					return nil
				}
			}

			ingestFunc := bitlockerPolicyQueries["bitlocker_startup_policy_relax"].DirectIngestFunc
			err := ingestFunc(ctx, logger, tt.host, ds, tt.rows)
			require.Equal(t, tt.wantError, err != nil)
			require.Equal(t, tt.wantCmd, cmdInserted)
		})
	}
}

func TestDebLastOpenedAt(t *testing.T) {
	processFunc := SoftwareOverrideQueries["deb_last_opened_at"].SoftwareProcessResults
	debPackageResults := []map[string]string{
		{"package": "accountsservice", "last_opened_at": "1753287489"},
		{"package": "acl", "last_opened_at": "1752178409"},
		{"package": "adduser", "last_opened_at": "1753287887"},
		{"package": "alsa-base", "last_opened_at": "1752178572"},
		{"package": "alsa-utils", "last_opened_at": "1753806108"},
		{"package": "anacron", "last_opened_at": "1754439481"},
		{"package": "apg", "last_opened_at": "1752178498"},
		{"package": "apparmor", "last_opened_at": "1753978475"},
		{"package": "apport", "last_opened_at": "1754439481"},
		{"package": "apport-core-dump-handler", "last_opened_at": "1752791628"},
		{"package": "apport-gtk", "last_opened_at": "1752791824"},
		{"package": "appstream", "last_opened_at": "1754361022"},
		{"package": "apt", "last_opened_at": "1754439481"},
		{"package": "apt-file", "last_opened_at": "1753293736"},
		{"package": "apt-utils", "last_opened_at": "1753978482"},
		{"package": "aptdaemon", "last_opened_at": "1752791767"},
		{"package": "aspell", "last_opened_at": "1752178619"},
		{"package": "at-spi2-core", "last_opened_at": "1753806242"},
		{"package": "avahi-daemon", "last_opened_at": "1753806108"},
		{"package": "baobab", "last_opened_at": "1753806594"},
	}
	softwareResults := []map[string]string{
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "accountsservice", "source": "deb_packages", "vendor": "", "version": "23.13.9-2ubuntu6"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "acl", "source": "deb_packages", "vendor": "", "version": "2.3.2-1build1.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "adduser", "source": "deb_packages", "vendor": "", "version": "3.137ubuntu1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "adwaita-icon-theme", "source": "deb_packages", "vendor": "", "version": "46.0-1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "alsa-base", "source": "deb_packages", "vendor": "", "version": "1.0.25+dfsg-0ubuntu7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "alsa-topology-conf", "source": "deb_packages", "vendor": "", "version": "1.2.5.1-2"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "alsa-ucm-conf", "source": "deb_packages", "vendor": "", "version": "1.2.10-1ubuntu5.7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "alsa-utils", "source": "deb_packages", "vendor": "", "version": "1.2.9-1ubuntu5"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "anacron", "source": "deb_packages", "vendor": "", "version": "2.3-39ubuntu2"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apg", "source": "deb_packages", "vendor": "", "version": "2.2.3.dfsg.1-5build3"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apparmor", "source": "deb_packages", "vendor": "", "version": "4.0.1really4.0.1-0ubuntu0.24.04.4"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apport", "source": "deb_packages", "vendor": "", "version": "2.28.1-0ubuntu3.8"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apport-core-dump-handler", "source": "deb_packages", "vendor": "", "version": "2.28.1-0ubuntu3.8"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apport-gtk", "source": "deb_packages", "vendor": "", "version": "2.28.1-0ubuntu3.8"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apport-symptoms", "source": "deb_packages", "vendor": "", "version": "0.25"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "appstream", "source": "deb_packages", "vendor": "", "version": "1.0.2-1build6"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apt", "source": "deb_packages", "vendor": "", "version": "2.8.3"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apt-config-icons", "source": "deb_packages", "vendor": "", "version": "1.0.2-1build6"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apt-config-icons-hidpi", "source": "deb_packages", "vendor": "", "version": "1.0.2-1build6"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "apt-file", "source": "deb_packages", "vendor": "", "version": "3.3"},
		// Add some non-deb_packages software to test filtering
		{"extension_for": "firefox", "extension_id": "test-extension", "installed_path": "", "name": "Firefox Extension", "source": "firefox_addons", "vendor": "", "version": "1.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "chrome-extension", "source": "chrome_extensions", "vendor": "", "version": "1.0"},
	}
	softwareWithLastUsed := processFunc(softwareResults, debPackageResults)

	for _, software := range softwareWithLastUsed {
		if software["source"] != "deb_packages" {
			// Last opened at should only be set for deb_packages
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "accountsservice" {
			assert.Equal(t, "1753287489", software["last_opened_at"])
		}

		if software["name"] == "acl" {
			assert.Equal(t, "1752178409", software["last_opened_at"])
		}

		if software["name"] == "adduser" {
			assert.Equal(t, "1753287887", software["last_opened_at"])
		}

		if software["name"] == "alsa-base" {
			assert.Equal(t, "1752178572", software["last_opened_at"])
		}

		if software["name"] == "alsa-utils" {
			assert.Equal(t, "1753806108", software["last_opened_at"])
		}

		if software["name"] == "anacron" {
			assert.Equal(t, "1754439481", software["last_opened_at"])
		}

		if software["name"] == "apg" {
			assert.Equal(t, "1752178498", software["last_opened_at"])
		}

		if software["name"] == "apparmor" {
			assert.Equal(t, "1753978475", software["last_opened_at"])
		}

		if software["name"] == "apport" {
			assert.Equal(t, "1754439481", software["last_opened_at"])
		}

		if software["name"] == "apport-core-dump-handler" {
			assert.Equal(t, "1752791628", software["last_opened_at"])
		}

		if software["name"] == "apport-gtk" {
			assert.Equal(t, "1752791824", software["last_opened_at"])
		}

		if software["name"] == "appstream" {
			assert.Equal(t, "1754361022", software["last_opened_at"])
		}

		if software["name"] == "apt" {
			assert.Equal(t, "1754439481", software["last_opened_at"])
		}

		if software["name"] == "apt-file" {
			assert.Equal(t, "1753293736", software["last_opened_at"])
		}

		// Test packages that don't have last_opened_at data
		if software["name"] == "adwaita-icon-theme" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "alsa-topology-conf" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "alsa-ucm-conf" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "apport-symptoms" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "apt-config-icons" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "apt-config-icons-hidpi" {
			assert.Equal(t, "", software["last_opened_at"])
		}
	}
}

func TestRpmLastOpenedAt(t *testing.T) {
	processFunc := SoftwareOverrideQueries["rpm_last_opened_at"].SoftwareProcessResults
	rpmPackageResults := []map[string]string{
		{"package": "bash", "last_opened_at": "1753287489"},
		{"package": "coreutils", "last_opened_at": "1752178409"},
		{"package": "curl", "last_opened_at": "1753287887"},
		{"package": "firewalld", "last_opened_at": "1752178572"},
		{"package": "git", "last_opened_at": "1753806108"},
		{"package": "httpd", "last_opened_at": "1754439481"},
		{"package": "java-11-openjdk", "last_opened_at": "1752178498"},
		{"package": "kernel", "last_opened_at": "1753978475"},
		{"package": "libcurl", "last_opened_at": "1754439481"},
		{"package": "mysql-server", "last_opened_at": "1752791628"},
		{"package": "nginx", "last_opened_at": "1752791824"},
		{"package": "nodejs", "last_opened_at": "1754361022"},
		{"package": "openssh-server", "last_opened_at": "1754439481"},
		{"package": "postgresql", "last_opened_at": "1753293736"},
		{"package": "python3", "last_opened_at": "1753978482"},
		{"package": "redis", "last_opened_at": "1752791767"},
		{"package": "systemd", "last_opened_at": "1752178619"},
		{"package": "vim", "last_opened_at": "1753806242"},
		{"package": "wget", "last_opened_at": "1753806108"},
		{"package": "yum", "last_opened_at": "1753806594"},
	}
	softwareResults := []map[string]string{
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "bash", "source": "rpm_packages", "vendor": "", "version": "4.2.46-35.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "coreutils", "source": "rpm_packages", "vendor": "", "version": "8.22-24.el7_9.2"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "curl", "source": "rpm_packages", "vendor": "", "version": "7.29.0-59.el7_9.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "firewalld", "source": "rpm_packages", "vendor": "", "version": "0.6.3-13.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "git", "source": "rpm_packages", "vendor": "", "version": "1.8.3.1-25.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "httpd", "source": "rpm_packages", "vendor": "", "version": "2.4.6-97.el7_9.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "java-11-openjdk", "source": "rpm_packages", "vendor": "", "version": "11.0.21.0.9-1.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "kernel", "source": "rpm_packages", "vendor": "", "version": "3.10.0-1160.105.1.el7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "libcurl", "source": "rpm_packages", "vendor": "", "version": "7.29.0-59.el7_9.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "mysql-server", "source": "rpm_packages", "vendor": "", "version": "5.7.44-1.el7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "nginx", "source": "rpm_packages", "vendor": "", "version": "1.20.1-9.el7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "nodejs", "source": "rpm_packages", "vendor": "", "version": "16.20.2-1.el7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "openssh-server", "source": "rpm_packages", "vendor": "", "version": "7.4p1-23.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "postgresql", "source": "rpm_packages", "vendor": "", "version": "13.14-1.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "python3", "source": "rpm_packages", "vendor": "", "version": "3.6.8-18.el7_9.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "redis", "source": "rpm_packages", "vendor": "", "version": "5.0.3-1.el7"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "systemd", "source": "rpm_packages", "vendor": "", "version": "219-78.el7_9.8"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "vim", "source": "rpm_packages", "vendor": "", "version": "7.4.629-8.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "wget", "source": "rpm_packages", "vendor": "", "version": "1.14-18.el7_6.1"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "yum", "source": "rpm_packages", "vendor": "", "version": "3.4.3-168.el7_9"},
		// Add some packages that don't have last_opened_at data
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "glibc", "source": "rpm_packages", "vendor": "", "version": "2.17-325.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "openssl", "source": "rpm_packages", "vendor": "", "version": "1.0.2k-26.el7_9"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "zlib", "source": "rpm_packages", "vendor": "", "version": "1.2.7-18.el7"},
		// Add some non-rpm_packages software to test filtering
		{"extension_for": "firefox", "extension_id": "test-extension", "installed_path": "", "name": "Firefox Extension", "source": "firefox_addons", "vendor": "", "version": "1.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "chrome-extension", "source": "chrome_extensions", "vendor": "", "version": "1.0"},
		{"extension_for": "", "extension_id": "", "installed_path": "", "name": "deb-package", "source": "deb_packages", "vendor": "", "version": "1.0"},
	}
	softwareWithLastUsed := processFunc(softwareResults, rpmPackageResults)

	for _, software := range softwareWithLastUsed {
		if software["source"] != "rpm_packages" {
			// Last opened at should only be set for rpm_packages
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "bash" {
			assert.Equal(t, "1753287489", software["last_opened_at"])
		}

		if software["name"] == "coreutils" {
			assert.Equal(t, "1752178409", software["last_opened_at"])
		}

		if software["name"] == "curl" {
			assert.Equal(t, "1753287887", software["last_opened_at"])
		}

		if software["name"] == "firewalld" {
			assert.Equal(t, "1752178572", software["last_opened_at"])
		}

		if software["name"] == "git" {
			assert.Equal(t, "1753806108", software["last_opened_at"])
		}

		if software["name"] == "httpd" {
			assert.Equal(t, "1754439481", software["last_opened_at"])
		}

		if software["name"] == "java-11-openjdk" {
			assert.Equal(t, "1752178498", software["last_opened_at"])
		}

		if software["name"] == "kernel" {
			assert.Equal(t, "1753978475", software["last_opened_at"])
		}

		if software["name"] == "libcurl" {
			assert.Equal(t, "1754439481", software["last_opened_at"])
		}

		if software["name"] == "mysql-server" {
			assert.Equal(t, "1752791628", software["last_opened_at"])
		}

		if software["name"] == "nginx" {
			assert.Equal(t, "1752791824", software["last_opened_at"])
		}

		if software["name"] == "nodejs" {
			assert.Equal(t, "1754361022", software["last_opened_at"])
		}

		if software["name"] == "openssh-server" {
			assert.Equal(t, "1754439481", software["last_opened_at"])
		}

		if software["name"] == "postgresql" {
			assert.Equal(t, "1753293736", software["last_opened_at"])
		}

		if software["name"] == "python3" {
			assert.Equal(t, "1753978482", software["last_opened_at"])
		}

		if software["name"] == "redis" {
			assert.Equal(t, "1752791767", software["last_opened_at"])
		}

		if software["name"] == "systemd" {
			assert.Equal(t, "1752178619", software["last_opened_at"])
		}

		if software["name"] == "vim" {
			assert.Equal(t, "1753806242", software["last_opened_at"])
		}

		if software["name"] == "wget" {
			assert.Equal(t, "1753806108", software["last_opened_at"])
		}

		if software["name"] == "yum" {
			assert.Equal(t, "1753806594", software["last_opened_at"])
		}

		// Test packages that don't have last_opened_at data
		if software["name"] == "glibc" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "openssl" {
			assert.Equal(t, "", software["last_opened_at"])
		}

		if software["name"] == "zlib" {
			assert.Equal(t, "", software["last_opened_at"])
		}
	}
}

func TestMaybeAssignWindowsEnrollmentDefaultFleet(t *testing.T) {
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	defaultTeamID := uint(7)
	enrollmentCreatedAt := time.Now().UTC()

	userDrivenDevice := &fleet.MDMWindowsEnrolledDevice{
		ID:              1,
		MDMDeviceID:     "device-1",
		MDMEnrollUserID: "user@example.com",
		CreatedAt:       enrollmentCreatedAt,
	}

	testCases := []struct {
		name           string
		defaultTeamID  *uint
		hostTeamID     *uint
		hostCreatedAt  time.Time
		expectTransfer bool
	}{
		{
			name:           "no default fleet configured",
			defaultTeamID:  nil,
			hostCreatedAt:  enrollmentCreatedAt.Add(2 * time.Minute),
			expectTransfer: false,
		},
		{
			name:           "new host gets the default fleet",
			defaultTeamID:  &defaultTeamID,
			hostCreatedAt:  enrollmentCreatedAt.Add(2 * time.Minute),
			expectTransfer: true,
		},
		{
			name:           "host created at the same time as the enrollment gets the default fleet",
			defaultTeamID:  &defaultTeamID,
			hostCreatedAt:  enrollmentCreatedAt,
			expectTransfer: true,
		},
		{
			name:           "host created before the enrollment (incl. parked Unassigned) stays put",
			defaultTeamID:  &defaultTeamID,
			hostCreatedAt:  enrollmentCreatedAt.Add(-time.Minute),
			expectTransfer: false,
		},
		{
			name:           "host already on a fleet stays put",
			defaultTeamID:  &defaultTeamID,
			hostTeamID:     new(uint(3)),
			hostCreatedAt:  enrollmentCreatedAt.Add(2 * time.Minute),
			expectTransfer: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
				return tc.defaultTeamID, "Workstations", nil
			}
			ds.HostLiteByIDFunc = func(ctx context.Context, id uint) (*fleet.HostLite, error) {
				require.True(t, ctxdb.IsPrimaryRequired(ctx), "host read must hit the primary (read-after-write with orbit enroll)")
				return &fleet.HostLite{ID: id, TeamID: tc.hostTeamID, CreatedAt: tc.hostCreatedAt}, nil
			}
			ds.AddHostsToTeamFunc = func(ctx context.Context, params *fleet.AddHostsToTeamParams) error {
				require.NotNil(t, params.TeamID)
				require.Equal(t, defaultTeamID, *params.TeamID)
				require.Equal(t, []uint{42}, params.HostIDs)
				return nil
			}
			ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs []uint, teamIDs []uint, profileUUIDs []string, hostUUIDs []string) (updates fleet.MDMProfilesUpdates, err error) {
				require.Equal(t, []uint{42}, hostIDs)
				return fleet.MDMProfilesUpdates{}, nil
			}

			err := maybeAssignWindowsEnrollmentDefaultFleet(ctx, logger, ds, 42, userDrivenDevice)
			require.NoError(t, err)
			require.Equal(t, tc.expectTransfer, ds.AddHostsToTeamFuncInvoked)
			require.Equal(t, tc.expectTransfer, ds.BulkSetPendingMDMHostProfilesFuncInvoked)
			if tc.defaultTeamID == nil {
				require.False(t, ds.HostLiteByIDFuncInvoked, "no host lookup needed when no default is configured")
			}
		})
	}
}

func TestDirectIngestMDMMacOSSoftwareUpdateID(t *testing.T) {
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)
	hostUUID := "test-uuid"
	host := fleet.Host{ID: 1, UUID: hostUUID}
	var insertedDeviceID string
	ds.InsertAppleSoftwareUpdateDeviceIDFunc = func(ctx context.Context, hostUUID, updateDeviceID string) error {
		insertedDeviceID = updateDeviceID
		return nil
	}

	t.Run("no rows returns with no error", func(t *testing.T) {
		require.NoError(t, directIngestMDMMacOSSoftwareUpdateID(t.Context(), logger, &host, ds, []map[string]string{}))
		require.False(t, ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked)
	})

	t.Run("empty value return error", func(t *testing.T) {
		err := directIngestMDMMacOSSoftwareUpdateID(t.Context(), logger, &host, ds, []map[string]string{
			{"value": ""},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "empty software update device ID")
		require.False(t, ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked)
	})

	t.Run("intel mac takes board-id", func(t *testing.T) {
		err := directIngestMDMMacOSSoftwareUpdateID(t.Context(), logger, &host, ds, []map[string]string{
			{"key": "compatible", "value": "Intel"},
			{"key": "board-id", "value": "valid-id"},
		})
		require.NoError(t, err)
		require.True(t, ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked)
		require.Equal(t, "valid-id", insertedDeviceID)

		ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked = false
		insertedDeviceID = ""
	})

	t.Run("intel T2 mac takes bridge-model", func(t *testing.T) {
		err := directIngestMDMMacOSSoftwareUpdateID(t.Context(), logger, &host, ds, []map[string]string{
			{"key": "bridge-model", "value": "valid-bridge-model"},
			{"key": "compatible", "value": "Intel"},
			{"key": "board-id", "value": "valid-id"},
		})
		require.NoError(t, err)
		require.True(t, ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked)
		require.Equal(t, "valid-bridge-model", insertedDeviceID)
	})

	t.Run("apple silicon mac takes compatible", func(t *testing.T) {
		err := directIngestMDMMacOSSoftwareUpdateID(t.Context(), logger, &host, ds, []map[string]string{
			{"key": "compatible", "value": "Apple Silicon\x00Mac16,7"},
		})
		require.NoError(t, err)
		require.True(t, ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked)
		require.Equal(t, "Apple Silicon", insertedDeviceID)

		ds.InsertAppleSoftwareUpdateDeviceIDFuncInvoked = false
		insertedDeviceID = ""
	})
}

type notFoundErrorForTest struct{}

func (e *notFoundErrorForTest) Error() string    { return "not found" }
func (e *notFoundErrorForTest) IsNotFound() bool { return true }

// newLinkWindowsHostMDMEnrollmentStore mocks the first link of an enrollment to a host.
func newLinkWindowsHostMDMEnrollmentStore(device *fleet.MDMWindowsEnrolledDevice) *mock.Store {
	ds := new(mock.Store)
	ds.MDMWindowsClearDeletedHostTeamFunc = func(ctx context.Context, mdmDeviceID string) error { return nil }
	ds.UpdateMDMWindowsEnrollmentsHostUUIDFunc = func(ctx context.Context, _ uint, hostUUID, mdmDeviceID string) (bool, error) {
		return true, nil
	}
	ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
		return device, nil
	}
	// No default fleet configured, so the assignment helper returns before touching anything else.
	ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
		return nil, "", nil
	}
	ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, id uint, mappings []*fleet.HostDeviceMapping, source string) error {
		return nil
	}
	ds.ScimUserByUserNameOrEmailFunc = func(ctx context.Context, userName, email string) (*fleet.ScimUser, error) {
		return nil, &notFoundErrorForTest{}
	}
	ds.DeleteHostSCIMUserMappingFunc = func(ctx context.Context, hostID uint) ([]fleet.ActivityTypeResentCertificate, error) {
		return nil, nil
	}
	return ds
}

// A pending Autopilot host must keep installed_from_dep when its enrollment is linked out of OOBE.
func TestLinkWindowsHostMDMEnrollmentKeepsAutopilotPendingMarker(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		hasAutopilotRow bool
		wantDEPCleared  bool
	}{
		{"an ordinary Windows host is demoted to manual", false, true},
		{"a pending Autopilot host keeps its marker", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := newLinkWindowsHostMDMEnrollmentStore(&fleet.MDMWindowsEnrolledDevice{MDMEnrollUserID: "user@example.com", MDMNotInOOBE: true})
			var depCleared bool
			ds.GetHostAutopilotDeviceFunc = func(ctx context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
				if tc.hasAutopilotRow {
					return &fleet.HostAutopilotDevice{HostID: hostID, GroupTag: "Engineering"}, nil
				}
				return nil, &notFoundErrorForTest{}
			}
			ds.UpdateMDMInstalledFromDEPFunc = func(ctx context.Context, hostID uint, enrolledFromDEP bool) error {
				depCleared = !enrolledFromDEP
				return nil
			}

			updated, err := LinkWindowsHostMDMEnrollment(t.Context(), slog.New(slog.DiscardHandler), ds, 1, "host-uuid", "device-1", false)
			require.NoError(t, err)
			require.True(t, updated)
			assert.Equal(t, tc.wantDEPCleared, depCleared)
		})
	}
}

func TestLinkWindowsHostMDMEnrollmentDeletedHostReturns(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		enrollUser string
		replaceErr error
		wantClear  bool
	}{
		{name: "user-driven enrollment", enrollUser: "user@example.com", wantClear: true},
		{name: "failed bookkeeping keeps the marker for a retry", enrollUser: "user@example.com", replaceErr: errors.New("replace failed")},
		{name: "programmatic enrollment", enrollUser: "host-uuid", wantClear: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := newLinkWindowsHostMDMEnrollmentStore(&fleet.MDMWindowsEnrolledDevice{MDMEnrollUserID: tc.enrollUser, DeletedHostTeamID: new(uint(0))})
			ds.ReplaceHostDeviceMappingFunc = func(ctx context.Context, id uint, mappings []*fleet.HostDeviceMapping, source string) error {
				return tc.replaceErr
			}

			_, err := LinkWindowsHostMDMEnrollment(t.Context(), slog.New(slog.DiscardHandler), ds, 1, "host-uuid", "device-1", false)
			if tc.replaceErr != nil {
				require.ErrorIs(t, err, tc.replaceErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantClear, ds.MDMWindowsClearDeletedHostTeamFuncInvoked)
			// The returning host keeps the fleet its enroll secret put it in, so the default fleet is not even looked up.
			require.False(t, ds.GetWindowsEnrollmentDefaultFleetFuncInvoked)
		})
	}
}

// A host sharing its UUID with the owner of the UUID's Windows MDM state links nothing, and callers can tell it from no change.
func TestLinkWindowsHostMDMEnrollmentUUIDOwnedByOtherHost(t *testing.T) {
	t.Parallel()

	ds := newLinkWindowsHostMDMEnrollmentStore(&fleet.MDMWindowsEnrolledDevice{MDMEnrollUserID: "user@example.com"})
	ds.UpdateMDMWindowsEnrollmentsHostUUIDFunc = func(ctx context.Context, _ uint, hostUUID, mdmDeviceID string) (bool, error) {
		return false, &fleet.WindowsMDMUUIDOwnedByOtherHostError{HostUUID: hostUUID, OwnerHostID: 2}
	}

	linked, err := LinkWindowsHostMDMEnrollment(t.Context(), slog.New(slog.DiscardHandler), ds, 1, "host-uuid", "device-1", true)
	require.True(t, IsWindowsMDMLinkRefused(err), "got %v", err)
	require.False(t, linked)
	require.False(t, ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFuncInvoked)
	require.False(t, IsWindowsMDMLinkRefused(nil))
}

func TestLinkWindowsHostMDMEnrollmentReleasesUnusedInstallSecret(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		fleetdOnDevice bool
		alreadyLinked  bool
		enrollUser     string
		wantDeleted    bool
	}{
		{name: "fleetd reported a user-driven enrollment", fleetdOnDevice: true, enrollUser: "user@example.com", wantDeleted: true},
		{name: "linked without proof that fleetd runs on the device", enrollUser: "user@example.com"},
		{name: "already linked, so it happened once before", fleetdOnDevice: true, alreadyLinked: true, enrollUser: "user@example.com"},
		{name: "programmatic enrollment never gets an install secret", fleetdOnDevice: true, enrollUser: "device-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := newLinkWindowsHostMDMEnrollmentStore(&fleet.MDMWindowsEnrolledDevice{ID: 7, MDMEnrollUserID: tc.enrollUser})
			ds.UpdateMDMWindowsEnrollmentsHostUUIDFunc = func(ctx context.Context, _ uint, hostUUID, mdmDeviceID string) (bool, error) {
				return !tc.alreadyLinked, nil
			}
			ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFunc = func(ctx context.Context, enrollmentID uint) error {
				assert.EqualValues(t, 7, enrollmentID)
				return nil
			}

			_, err := LinkWindowsHostMDMEnrollment(t.Context(), slog.New(slog.DiscardHandler), ds, 1, "host-uuid", "device-1", tc.fleetdOnDevice)
			require.NoError(t, err)
			require.Equal(t, tc.wantDeleted, ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFuncInvoked)
		})
	}
}

// An Autopilot device that enrolled as a host other than its pending one becomes identifiable when its enrollment is linked, which
// is when its Autopilot record moves to that host.
func TestLinkWindowsHostMDMEnrollmentMovesAutopilotRecord(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		ztdID    string
		moveErr  error
		wantMove bool
	}{
		{name: "an enrollment carrying an Autopilot device ID", ztdID: "ap-1", wantMove: true},
		{name: "a move failure does not fail the link", ztdID: "ap-1", moveErr: errors.New("db unavailable"), wantMove: true},
		{name: "an enrollment without an Autopilot device ID", ztdID: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A self-deploying enrollment has no UPN, which must not skip the move.
			ds := newLinkWindowsHostMDMEnrollmentStore(&fleet.MDMWindowsEnrolledDevice{
				ZTDRegistrationID: tc.ztdID, EntraDeviceID: "entra-1",
			})
			ds.MoveWindowsAutopilotRecordToHostFunc = func(ctx context.Context, hostID uint, autopilotDeviceID, entraDeviceID string) (bool, error) {
				assert.EqualValues(t, 1, hostID)
				assert.Equal(t, tc.ztdID, autopilotDeviceID)
				assert.Equal(t, "entra-1", entraDeviceID)
				return tc.moveErr == nil, tc.moveErr
			}

			_, err := LinkWindowsHostMDMEnrollment(t.Context(), slog.New(slog.DiscardHandler), ds, 1, "host-uuid", "device-1", false)
			require.NoError(t, err)
			require.Equal(t, tc.wantMove, ds.MoveWindowsAutopilotRecordToHostFuncInvoked)
		})
	}
}

// osquery detail ingest runs on every refetch and derives installed_from_dep from the enrollment's OOBE flag. An
// already-provisioned Autopilot device re-enrolls out of OOBE, so without an exception the next refetch would clear
// the marker and demote the host to manual.
func TestDirectIngestMDMWindowsKeepsAutopilotMarker(t *testing.T) {
	t.Parallel()

	ds := new(mock.Store)
	var gotAutomatic, gotEnrolled bool

	ds.GetHostAutopilotDeviceFunc = func(ctx context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
		return &fleet.HostAutopilotDevice{HostID: hostID, GroupTag: "Engineering"}, nil
	}
	ds.MDMWindowsGetEnrolledDeviceWithHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
		return &fleet.MDMWindowsEnrolledDevice{MDMNotInOOBE: true}, nil
	}
	ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string,
		installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType,
	) error {
		gotEnrolled, gotAutomatic = enrolled, installedFromDep
		return nil
	}

	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}
	rows := []map[string]string{{
		"discovery_service_url": "https://example.com/api/mdm/microsoft/discovery",
		"aad_resource_id":       "https://example.com",
		"provider_id":           fleet.WellKnownMDMFleet,
		"installation_type":     "Client",
	}}
	require.NoError(t, directIngestMDMWindows(t.Context(), slog.New(slog.DiscardHandler), host, ds, rows))

	assert.True(t, gotEnrolled)
	assert.True(t, gotAutomatic, "an Autopilot host that re-enrolls out of OOBE must still read as automatic")
}

func TestDirectIngestMDMWindowsZeroTouchIsAutomatic(t *testing.T) {
	t.Parallel()

	fleetRow := map[string]string{
		"discovery_service_url": "https://example.com/api/mdm/microsoft/discovery",
		"provider_id":           fleet.WellKnownMDMFleet,
		"installation_type":     "Client",
	}
	otherMDMRow := map[string]string{
		"discovery_service_url": "https://other-mdm.example.com/discovery",
		"provider_id":           "Some_ID",
		"installation_type":     "Client",
	}
	cases := []struct {
		name          string
		row           map[string]string
		zeroTouch     *fleet.WindowsZeroTouchHost
		wantAutomatic bool
	}{
		{name: "held for its sign-in", row: fleetRow, zeroTouch: &fleet.WindowsZeroTouchHost{Status: fleet.WindowsZeroTouchAwaitingSignIn},
			wantAutomatic: true},
		{name: "set up", row: fleetRow, zeroTouch: &fleet.WindowsZeroTouchHost{Status: fleet.WindowsZeroTouchCompleted}, wantAutomatic: true},
		{name: "not zero-touch", row: fleetRow},
		{name: "zero-touch host enrolled in another MDM", row: otherMDMRow,
			zeroTouch: &fleet.WindowsZeroTouchHost{Status: fleet.WindowsZeroTouchCompleted}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.GetHostAutopilotDeviceFunc = func(ctx context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
				return nil, &notFoundErrorForTest{}
			}
			ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
				if c.zeroTouch == nil {
					return nil, &notFoundErrorForTest{}
				}
				return c.zeroTouch, nil
			}
			var gotEnrolled, gotAutomatic bool
			ds.SetOrUpdateMDMDataFunc = func(ctx context.Context, hostID uint, isServer, enrolled bool, serverURL string,
				installedFromDep bool, name string, fleetEnrollmentRef string, personalType fleet.PersonalEnrollmentType,
			) error {
				gotEnrolled, gotAutomatic = enrolled, installedFromDep
				return nil
			}

			host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}
			require.NoError(t, directIngestMDMWindows(t.Context(), slog.New(slog.DiscardHandler), host, ds, []map[string]string{c.row}))
			assert.True(t, gotEnrolled)
			assert.Equal(t, c.wantAutomatic, gotAutomatic)
		})
	}

	t.Run("a failed lookup fails the ingestion", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetHostAutopilotDeviceFunc = func(ctx context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
			return nil, &notFoundErrorForTest{}
		}
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, errors.New("database is down")
		}
		host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}
		require.Error(t, directIngestMDMWindows(t.Context(), slog.New(slog.DiscardHandler), host, ds, []map[string]string{fleetRow}))
		require.False(t, ds.SetOrUpdateMDMDataFuncInvoked, "a wrong label must not be written")
	})
}

// The Windows enrollment default fleet is assigned only to hosts created at or after their enrollment row.
func TestWindowsEnrollmentDefaultFleetSkipsPendingAutopilotHost(t *testing.T) {
	t.Parallel()

	enrollmentCreated := time.Now()
	for _, tc := range []struct {
		name        string
		hostCreated time.Time
		wantMoved   bool
	}{
		{"a host the autopilot sync created days earlier is left alone", enrollmentCreated.Add(-72 * time.Hour), false},
		{"a host created by the enrollment itself is assigned", enrollmentCreated.Add(time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			teamID := uint(7)
			var moved bool

			ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
				return &teamID, "Workstations", nil
			}
			ds.HostLiteByIDFunc = func(ctx context.Context, id uint) (*fleet.HostLite, error) {
				return &fleet.HostLite{ID: id, CreatedAt: tc.hostCreated}, nil
			}
			ds.AddHostsToTeamFunc = func(ctx context.Context, params *fleet.AddHostsToTeamParams) error {
				moved = true
				return nil
			}
			ds.BulkSetPendingMDMHostProfilesFunc = func(ctx context.Context, hostIDs, teamIDs []uint,
				profileUUIDs, hostUUIDs []string,
			) (fleet.MDMProfilesUpdates, error) {
				return fleet.MDMProfilesUpdates{}, nil
			}

			device := &fleet.MDMWindowsEnrolledDevice{
				MDMDeviceID: "device-1",
				CreatedAt:   enrollmentCreated,
			}
			require.NoError(t, maybeAssignWindowsEnrollmentDefaultFleet(t.Context(), slog.New(slog.DiscardHandler), ds, 1, device))
			assert.Equal(t, tc.wantMoved, moved)
		})
	}
}

// This ingester is the only source of the signals that drive the missing-boot-protector repair and the startup PIN
// requirement.
func TestBitlockerKeyProtectorsVerifyDirectIngest(t *testing.T) {
	host := &fleet.Host{ID: 42, UUID: "host-uuid"}

	type written struct{ bootProtectorSet, tpmPINSet bool }
	for _, tt := range []struct {
		name      string
		host      *fleet.Host
		rows      []map[string]string
		dsErr     error
		wantWrite *written
		wantErr   bool
	}{
		{name: "nil host stores nothing", host: nil},
		{name: "empty UUID host stores nothing", host: &fleet.Host{ID: 42, UUID: ""}},
		{
			name: "no protectors at all records neither",
			host: host, rows: []map[string]string{{"boot_protector_set": "0", "tpm_pin_set": "0"}},
			wantWrite: &written{bootProtectorSet: false, tpmPINSet: false},
		},
		{
			name: "a TPM-only protector records a boot protector without a PIN",
			host: host, rows: []map[string]string{{"boot_protector_set": "1", "tpm_pin_set": "0"}},
			wantWrite: &written{bootProtectorSet: true, tpmPINSet: false},
		},
		{
			name: "a TPM and PIN protector records both",
			host: host, rows: []map[string]string{{"boot_protector_set": "1", "tpm_pin_set": "1"}},
			wantWrite: &written{bootProtectorSet: true, tpmPINSet: true},
		},
		{
			name: "no rows leaves the columns alone rather than claiming no protector",
			host: host, rows: nil,
		},
		{
			name: "more rows than expected also leaves the columns alone",
			host: host, rows: []map[string]string{
				{"boot_protector_set": "1", "tpm_pin_set": "1"},
				{"boot_protector_set": "0", "tpm_pin_set": "0"},
			},
		},
		{
			name: "a datastore failure is propagated rather than swallowed",
			host: host, rows: []map[string]string{{"boot_protector_set": "0", "tpm_pin_set": "0"}}, dsErr: errors.New("write failed"),
			wantWrite: &written{}, wantErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			var got *written
			ds.SetOrUpdateHostDiskBitLockerProtectorsFunc = func(_ context.Context, hostID uint, bootProtectorSet, tpmPINSet bool) error {
				require.Equal(t, tt.host.ID, hostID)
				got = &written{bootProtectorSet: bootProtectorSet, tpmPINSet: tpmPINSet}
				return tt.dsErr
			}

			err := bitlockerPolicyQueries["bitlocker_key_protectors_verify"].DirectIngestFunc(
				t.Context(), slog.New(slog.DiscardHandler), tt.host, ds, tt.rows)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			if tt.wantWrite == nil {
				require.Nil(t, got, "must not write for a host it cannot identify or an answer it did not get")
				return
			}
			require.NotNil(t, got)
			require.Equal(t, *tt.wantWrite, *got)
		})
	}
}

func TestDirectIngestEntraJoinUser(t *testing.T) {
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	host := &fleet.Host{ID: 42, UUID: "entra-join-uuid", Platform: "windows"}

	cases := []struct {
		name     string
		rows     []map[string]string
		wantCall bool
		wantUPN  string
	}{
		{name: "no rows clears the mapping", rows: nil, wantCall: true, wantUPN: ""},
		{name: "join record without a user clears the mapping", rows: []map[string]string{{"user_email": ""}}, wantCall: true, wantUPN: ""},
		{name: "upn with entra-allowed punctuation", rows: []map[string]string{{"user_email": "o'brien@example.com"}}, wantCall: true, wantUPN: "o'brien@example.com"},
		{name: "malformed value clears the mapping", rows: []map[string]string{{"user_email": "DESKTOP-ABC"}}, wantCall: true, wantUPN: ""},
		{name: "valid upn is normalized", rows: []map[string]string{{"user_email": "  Join.User@Example.COM "}}, wantCall: true, wantUPN: "join.user@example.com"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.SetOrUpdateEntraJoinHostDeviceMappingFunc = func(ctx context.Context, hostID uint, upn string) (bool, error) {
				require.Equal(t, host.ID, hostID)
				require.Equal(t, c.wantUPN, upn)
				return true, nil
			}
			err := directIngestEntraJoinUser(ctx, logger, host, ds, c.rows)
			require.NoError(t, err)
			require.Equal(t, c.wantCall, ds.SetOrUpdateEntraJoinHostDeviceMappingFuncInvoked)
		})
	}

	t.Run("datastore error is returned", func(t *testing.T) {
		ds := new(mock.Store)
		ds.SetOrUpdateEntraJoinHostDeviceMappingFunc = func(ctx context.Context, hostID uint, upn string) (bool, error) {
			return false, errors.New("boom")
		}
		err := directIngestEntraJoinUser(ctx, logger, host, ds, []map[string]string{{"user_email": "join.user@example.com"}})
		require.ErrorContains(t, err, "boom")
	})

	t.Run("results from a non-windows host are ignored", func(t *testing.T) {
		ds := new(mock.Store)
		ds.SetOrUpdateEntraJoinHostDeviceMappingFunc = func(ctx context.Context, hostID uint, upn string) (bool, error) {
			return true, nil
		}
		macHost := &fleet.Host{ID: 43, UUID: "not-windows", Platform: "darwin"}
		err := directIngestEntraJoinUser(ctx, logger, macHost, ds, []map[string]string{{"user_email": "join.user@example.com"}})
		require.NoError(t, err)
		require.False(t, ds.SetOrUpdateEntraJoinHostDeviceMappingFuncInvoked)
	})
}

func TestMacOSHomebrewExecutableSHA256(t *testing.T) {
	override := SoftwareOverrideQueries["macos_homebrew_executable_sha256"]
	require.Equal(t, []string{"darwin"}, override.Platforms)
	require.Equal(t, `SELECT 1 FROM pragma_table_info('executable_hashes') WHERE name = 'path_type'`, override.Discovery)
	processFunc := override.SoftwareProcessResults

	keg := func(name, version string) map[string]string {
		return map[string]string{
			"name":           name,
			"version":        version,
			"source":         "homebrew_packages",
			"vendor":         "",
			"installed_path": "/opt/homebrew/Cellar/" + name,
		}
	}
	exec := func(name, version, binary, hash string) map[string]string {
		return map[string]string{
			"keg_path":          "/opt/homebrew/Cellar/" + name,
			"version":           version,
			"executable_path":   "/opt/homebrew/Cellar/" + name + "/" + version + "/bin/" + binary,
			"executable_sha256": hash,
			"hash_state":        "hashed",
		}
	}
	withExecutablePath := func(row map[string]string, path string) map[string]string {
		out := maps.Clone(row)
		out["executable_path"] = path
		return out
	}
	deferred := func(name, version, binary string) map[string]string {
		row := exec(name, version, binary, "")
		row["hash_state"] = "deferred"
		return row
	}
	withExecs := func(row map[string]string, executables string) map[string]string {
		out := maps.Clone(row)
		out["executable_hashes"] = executables
		return out
	}
	safariApp := map[string]string{
		"name":           "Safari.app",
		"version":        "18.1",
		"source":         "apps",
		"installed_path": "/Applications/Safari.app",
	}

	for _, tc := range []struct {
		name     string
		main     []map[string]string
		results  []map[string]string
		expected []map[string]string
	}{
		{
			name:     "no override rows leaves the main results untouched",
			main:     []map[string]string{keg("git", "2.46.0"), safariApp},
			results:  nil,
			expected: []map[string]string{keg("git", "2.46.0"), safariApp},
		},
		{
			name: "a keg carries its executables keyed relative to the Cellar directory",
			main: []map[string]string{keg("git", "2.46.0")},
			results: []map[string]string{
				exec("git", "2.46.0", "git", "aa"),
				exec("git", "2.46.0", "git-shell", "bb"),
				exec("git", "2.46.0", "git-upload-pack", "cc"),
			},
			expected: []map[string]string{
				withExecs(keg("git", "2.46.0"), `{"2.46.0/bin/git":"aa","2.46.0/bin/git-shell":"bb","2.46.0/bin/git-upload-pack":"cc"}`),
			},
		},
		{
			name: "two kegs of the same formula do not mix",
			main: []map[string]string{keg("git", "2.45.0"), keg("git", "2.46.0")},
			results: []map[string]string{
				exec("git", "2.45.0", "git", "aa"),
				exec("git", "2.46.0", "git", "bb"),
				exec("git", "2.46.0", "git-shell", "cc"),
			},
			expected: []map[string]string{
				withExecs(keg("git", "2.45.0"), `{"2.45.0/bin/git":"aa"}`),
				withExecs(keg("git", "2.46.0"), `{"2.46.0/bin/git":"bb","2.46.0/bin/git-shell":"cc"}`),
			},
		},
		{
			name:    "a formula with no Mach-O executables carries an empty document",
			main:    []map[string]string{keg("cocoapods", "1.15.2"), keg("jq", "1.7.1")},
			results: []map[string]string{exec("jq", "1.7.1", "jq", "aa")},
			expected: []map[string]string{
				withExecs(keg("cocoapods", "1.15.2"), `{}`),
				withExecs(keg("jq", "1.7.1"), `{"1.7.1/bin/jq":"aa"}`),
			},
		},
		{
			name:    "rows from other sources are untouched",
			main:    []map[string]string{safariApp, keg("jq", "1.7.1")},
			results: []map[string]string{exec("jq", "1.7.1", "jq", "aa")},
			expected: []map[string]string{
				safariApp,
				withExecs(keg("jq", "1.7.1"), `{"1.7.1/bin/jq":"aa"}`),
			},
		},
		{
			name: "a deferred executable is membership without a hash",
			main: []map[string]string{keg("jq", "1.7.1")},
			results: []map[string]string{
				deferred("jq", "1.7.1", "jq"),
				exec("jq", "1.7.1", "jq-real", "aa"),
			},
			expected: []map[string]string{
				withExecs(keg("jq", "1.7.1"), `{"1.7.1/bin/jq":"","1.7.1/bin/jq-real":"aa"}`),
			},
		},
		{
			name:    "a keg whose executables were all deferred still reports them",
			main:    []map[string]string{keg("jq", "1.7.1")},
			results: []map[string]string{deferred("jq", "1.7.1", "jq"), deferred("jq", "1.7.1", "jq-real")},
			expected: []map[string]string{
				withExecs(keg("jq", "1.7.1"), `{"1.7.1/bin/jq":"","1.7.1/bin/jq-real":""}`),
			},
		},
		{
			name: "an executable with neither a hash nor a state is not membership",
			main: []map[string]string{keg("jq", "1.7.1")},
			results: []map[string]string{
				{
					"keg_path": "/opt/homebrew/Cellar/jq", "version": "1.7.1",
					"executable_path": "/opt/homebrew/Cellar/jq/1.7.1/bin/jq", "executable_sha256": "",
					"hash_state": "unavailable",
				},
				exec("jq", "1.7.1", "jq-real", "aa"),
			},
			expected: []map[string]string{
				withExecs(keg("jq", "1.7.1"), `{"1.7.1/bin/jq-real":"aa"}`),
			},
		},
		{
			name:    "an executable outside its keg is ignored",
			main:    []map[string]string{keg("jq", "1.7.1")},
			results: []map[string]string{withExecutablePath(exec("jq", "1.7.1", "jq", "aa"), "/usr/local/bin/jq")},
			expected: []map[string]string{
				withExecs(keg("jq", "1.7.1"), `{}`),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, processFunc(tc.main, tc.results))
		})
	}
}

// TestMacOSHomebrewExecutableSHA256Query runs the Homebrew executable hash override query against
// sqlite, which osquery embeds, to check that a keg only picks up its own executables.
func TestMacOSHomebrewExecutableSHA256Query(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	_, err = db.Exec(`CREATE TABLE homebrew_packages (name TEXT, path TEXT, version TEXT, type TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO homebrew_packages VALUES
		('git', '/opt/homebrew/Cellar/git', '2.46.0', 'formula'),
		('git', '/opt/homebrew/Cellar/git', '2.45.0', 'formula'),
		('node', '/opt/homebrew/Cellar/node', '1.2', 'formula'),
		('node_exporter', '/opt/homebrew/Cellar/node_exporter', '1.2', 'formula'),
		('jq', '/usr/local/Cellar/jq', '1.7.1', 'formula'),
		('docker', '/opt/homebrew/Caskroom/docker', '4.34.0', 'cask')`)
	require.NoError(t, err)

	_, err = db.Exec(`CREATE TABLE executable_hashes (path TEXT, executable_path TEXT, executable_sha256 TEXT, path_type TEXT, hash_state TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO executable_hashes VALUES
		('/opt/homebrew/Cellar/git/2.46.0/bin/git', '/opt/homebrew/Cellar/git/2.46.0/bin/git', 'aaaa', 'file', 'hashed'),
		('/opt/homebrew/Cellar/git/2.46.0/sbin/git-daemon', '/opt/homebrew/Cellar/git/2.46.0/sbin/git-daemon', 'bbbb', 'file', 'hashed'),
		('/opt/homebrew/Cellar/git/2.45.0/bin/git', '/opt/homebrew/Cellar/git/2.45.0/bin/git', 'cccc', 'file', 'hashed'),
		('/usr/local/Cellar/jq/1.7.1/bin/jq', '/usr/local/Cellar/jq/1.7.1/bin/jq', 'dddd', 'file', 'hashed'),
		-- a file the hashing budget did not reach this run, which is still part of its keg
		('/usr/local/Cellar/jq/1.7.1/bin/jq-deferred', '/usr/local/Cellar/jq/1.7.1/bin/jq-deferred', '', 'file', 'deferred'),
		-- a keg of the same formula at a version this one is a prefix of
		('/opt/homebrew/Cellar/node/1.2.3/bin/node', '/opt/homebrew/Cellar/node/1.2.3/bin/node', 'eeee', 'file', 'hashed'),
		-- a formula whose name starts with another formula's name plus an underscore
		('/opt/homebrew/Cellar/node_exporter/1.2/bin/node_exporter', '/opt/homebrew/Cellar/node_exporter/1.2/bin/node_exporter', 'ffff', 'file', 'hashed'),
		-- an app bundle, which the apps override already reports
		('/Applications/Safari.app', '/Applications/Safari.app/Contents/MacOS/Safari', 'gggg', 'bundle', 'hashed'),
		-- a cask binary, which is out of scope
		('/opt/homebrew/Caskroom/docker/4.34.0/bin/docker', '/opt/homebrew/Caskroom/docker/4.34.0/bin/docker', 'hhhh', 'file', 'hashed')`)
	require.NoError(t, err)

	rows, err := db.Query(SoftwareOverrideQueries["macos_homebrew_executable_sha256"].Query)
	require.NoError(t, err)
	defer rows.Close()

	type execRow struct{ kegPath, version, executablePath, executableSHA256, hashState string }
	var got []execRow
	for rows.Next() {
		var r execRow
		require.NoError(t, rows.Scan(&r.kegPath, &r.version, &r.executablePath, &r.executableSHA256, &r.hashState))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())

	require.ElementsMatch(t, []execRow{
		{"/opt/homebrew/Cellar/git", "2.46.0", "/opt/homebrew/Cellar/git/2.46.0/bin/git", "aaaa", "hashed"},
		{"/opt/homebrew/Cellar/git", "2.46.0", "/opt/homebrew/Cellar/git/2.46.0/sbin/git-daemon", "bbbb", "hashed"},
		{"/opt/homebrew/Cellar/git", "2.45.0", "/opt/homebrew/Cellar/git/2.45.0/bin/git", "cccc", "hashed"},
		{"/usr/local/Cellar/jq", "1.7.1", "/usr/local/Cellar/jq/1.7.1/bin/jq", "dddd", "hashed"},
		{"/usr/local/Cellar/jq", "1.7.1", "/usr/local/Cellar/jq/1.7.1/bin/jq-deferred", "", "deferred"},
		{"/opt/homebrew/Cellar/node_exporter", "1.2", "/opt/homebrew/Cellar/node_exporter/1.2/bin/node_exporter", "ffff", "hashed"},
	}, got)
}

func TestTimezoneQueryPlatforms(t *testing.T) {
	unix := hostDetailQueries["timezone_unix"]
	win := hostDetailQueries["timezone_windows"]
	for _, p := range []string{"darwin", "ubuntu", "rhel", "linux"} {
		assert.True(t, unix.RunsForPlatform(p), p)
		assert.False(t, win.RunsForPlatform(p), p)
	}
	for _, p := range []string{"ios", "ipados", "chrome", "android"} {
		assert.False(t, unix.RunsForPlatform(p), p)
		assert.False(t, win.RunsForPlatform(p), p)
	}
	assert.False(t, unix.RunsForPlatform("windows"))
	assert.True(t, win.RunsForPlatform("windows"))
}

func TestIngestTimezone(t *testing.T) {
	row := func(k, v string) []map[string]string { return []map[string]string{{k: v}} }
	const key, wkey = "symlink_target_path", "data"

	cases := []struct {
		name   string
		ingest func(context.Context, *slog.Logger, *fleet.Host, []map[string]string) error
		rows   []map[string]string
		want   string // "" means unchanged
	}{
		{"unix macOS", ingestTimezoneUnix, row(key, "/var/db/timezone/zoneinfo/America/New_York"), "America/New_York"},
		{"unix linux", ingestTimezoneUnix, row(key, "/usr/share/zoneinfo/Europe/Sarajevo"), "Europe/Sarajevo"},
		{"unix relative", ingestTimezoneUnix, row(key, "../usr/share/zoneinfo/Asia/Tokyo"), "Asia/Tokyo"},
		{"unix posix", ingestTimezoneUnix, row(key, "/usr/share/zoneinfo/posix/America/Chicago"), "America/Chicago"},
		{"unix right", ingestTimezoneUnix, row(key, "/usr/share/zoneinfo/right/UTC"), "UTC"},
		{"unix invalid name", ingestTimezoneUnix, row(key, "/usr/share/zoneinfo/Not/AZone"), ""},
		{"unix Local", ingestTimezoneUnix, row(key, "/usr/share/zoneinfo/Local"), ""},
		{"unix Factory", ingestTimezoneUnix, row(key, "/usr/share/zoneinfo/Factory"), ""},
		{"unix garbage", ingestTimezoneUnix, row(key, "garbage"), ""},
		{"unix empty", ingestTimezoneUnix, row(key, ""), ""},
		{"unix missing key", ingestTimezoneUnix, row("other", "/usr/share/zoneinfo/Asia/Tokyo"), ""},
		{"unix zero rows", ingestTimezoneUnix, nil, ""},
		{"unix two rows", ingestTimezoneUnix, []map[string]string{{key: "/usr/share/zoneinfo/Asia/Tokyo"}, {key: "/usr/share/zoneinfo/Asia/Tokyo"}}, ""},
		{"windows known", ingestTimezoneWindows, row(wkey, "Eastern Standard Time"), "America/New_York"},
		{"windows padded", ingestTimezoneWindows, row(wkey, " Pacific Standard Time\n"), "America/Los_Angeles"},
		{"windows unknown", ingestTimezoneWindows, row(wkey, "Mars Standard Time"), ""},
		{"windows empty", ingestTimezoneWindows, row(wkey, ""), ""},
		{"windows missing key", ingestTimezoneWindows, row("other", "Eastern Standard Time"), ""},
		{"windows zero rows", ingestTimezoneWindows, nil, ""},
		{"windows two rows", ingestTimezoneWindows, []map[string]string{{wkey: "Eastern Standard Time"}, {wkey: "Eastern Standard Time"}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			host := &fleet.Host{TimeZone: new("Europe/Berlin")}
			require.NoError(t, c.ingest(t.Context(), slog.New(slog.DiscardHandler), host, c.rows))
			want := c.want
			if want == "" {
				want = "Europe/Berlin"
			}
			require.NotNil(t, host.TimeZone)
			assert.Equal(t, want, *host.TimeZone)

			// An unknown stored value stays unknown on invalid input and is set on valid input.
			for _, initial := range []*string{nil, new("")} {
				host := &fleet.Host{TimeZone: initial}
				require.NoError(t, c.ingest(t.Context(), slog.New(slog.DiscardHandler), host, c.rows))
				if c.want == "" {
					assert.Equal(t, initial, host.TimeZone)
				} else {
					require.NotNil(t, host.TimeZone)
					assert.Equal(t, c.want, *host.TimeZone)
				}
			}
		})
	}
}

func TestWindowsTimezonesMap(t *testing.T) {
	require.Len(t, windowsTimezones, 142)
	for k, v := range windowsTimezones {
		_, err := time.LoadLocation(v)
		require.NoError(t, err, k)
		assert.NotEmpty(t, v, k)
		assert.NotEqual(t, "Local", v, k)
		assert.NotEqual(t, "Factory", v, k)
	}
}

// TestSoftwareAIToolsQuery runs the software_ai_tools query against sqlite, which osquery embeds,
// to check which ai_tools rows it keeps and how it maps them onto software sources.
func TestSoftwareAIToolsQuery(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE ai_tools (type TEXT, name TEXT, version TEXT, path TEXT, evidence TEXT, source TEXT, category TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO ai_tools VALUES
		('agents', 'claude-code', '2.0.14', '/Users/a/.local/bin/claude', 'catalog,running', 'native', 'coding-assistant'),
		('agents', 'claude-code', '', '/opt/homebrew/bin/claude', 'binary,catalog,tool_home', 'homebrew', 'coding-assistant'),
		('agents', 'my-project', '', '/Users/a/src/my-project', 'framework:crewai', 'evidence', 'agent-runtime'),
		('mcp_server', 'github', '', '/Users/a/.cursor/mcp.json', '', 'cursor', ''),
		('mcp_server', 'node server.js', '', '', '', 'process', ''),
		('agent_instruction', 'CLAUDE.md', '', '/Users/a/src/x/CLAUDE.md', '', 'claude', 'skill'),
		('skill', 'pdf', '1.0', '/Users/a/.claude/skills/pdf/SKILL.md', '', 'claude', 'skill'),
		('apps', 'Claude', '1.2.4', '/Applications/Claude.app', '', 'apps', ''),
		('ide_plugins', 'GitHub Copilot', '1.0.0', '/Users/a/.vscode/extensions/github.copilot-1.0.0', '', 'vscode', ''),
		('browser_extension', 'ChatGPT', '1.0', '/Users/a/Library/x/manifest.json', '', 'chrome', ''),
		('sockets', 'api.openai.com', '', '', '', 'egress', ''),
		('some_future_type', 'x', '1.0', '/Users/a/x', '', 'x', '')`)
	require.NoError(t, err)

	rows, err := db.Query(softwareAITools.Query)
	require.NoError(t, err)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	// directIngestSoftware and AIToolsProcessResults read rows by these keys, so a renamed alias
	// would ingest empty fields instead of failing.
	require.Equal(t, []string{
		"name", "version", "bundle_identifier", "extension_id", "extension_for", "source", "vendor",
		"last_opened_at", "installed_path", "ai_type", "ai_install_method",
	}, cols)

	type aiRow struct{ name, version, source, path, aiType string }
	var got []aiRow
	for rows.Next() {
		var r aiRow
		var bundleID, extensionID, extensionFor, vendor, lastOpenedAt, installMethod string
		require.NoError(t, rows.Scan(&r.name, &r.version, &bundleID, &extensionID, &extensionFor, &r.source, &vendor, &lastOpenedAt, &r.path, &r.aiType, &installMethod))
		// A value in either column puts the title on a key a real app can own, and the title
		// insert silently drops it.
		require.Empty(t, bundleID)
		require.Empty(t, extensionFor)
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []aiRow{
		{"claude-code", "2.0.14", "ai_clis", "/Users/a/.local/bin/claude", "agents"},
		{"claude-code", "", "ai_clis", "/opt/homebrew/bin/claude", "agents"},
		{"github", "", "mcp_servers", "/Users/a/.cursor/mcp.json", "mcp_server"},
		{"CLAUDE.md", "", "ai_skills", "/Users/a/src/x/CLAUDE.md", "agent_instruction"},
		{"pdf", "1.0", "ai_skills", "/Users/a/.claude/skills/pdf/SKILL.md", "skill"},
		{"Claude", "1.2.4", "ai_tools", "/Applications/Claude.app", "apps"},
		{"GitHub Copilot", "1.0.0", "ai_tools", "/Users/a/.vscode/extensions/github.copilot-1.0.0", "ide_plugins"},
		{"ChatGPT", "1.0", "ai_tools", "/Users/a/Library/x/manifest.json", "browser_extension"},
	}, got)
}

func TestAIToolsProcessResults(t *testing.T) {
	sw := func(name, source, path string) map[string]string {
		return map[string]string{"name": name, "version": "1.0", "source": source, "installed_path": path}
	}
	brew := func(name, version, path string) map[string]string {
		return map[string]string{"name": name, "version": version, "source": "homebrew_packages", "installed_path": path}
	}
	ai := func(aiType, name, path string) map[string]string {
		source := "ai_tools"
		switch aiType {
		case "agents":
			source = "ai_clis"
		case "mcp_server":
			source = "mcp_servers"
		case "agent_instruction":
			source = "ai_skills"
		}
		return map[string]string{"name": name, "version": "", "source": source, "installed_path": path, "ai_type": aiType}
	}
	type result struct{ name, source, path, aiTool string }
	summarize := func(rows []map[string]string) []result {
		out := make([]result, 0, len(rows))
		for _, r := range rows {
			out = append(out, result{r["name"], r["source"], r["installed_path"], r["ai_tool"]})
		}
		return out
	}

	for _, tc := range []struct {
		name     string
		platform string
		main     []map[string]string
		ai       []map[string]string
		want     []result
	}{
		{
			name:     "app marker flags the app at the same path and is not stored",
			platform: "darwin",
			main:     []map[string]string{sw("Claude", "apps", "/Applications/Claude.app"), sw("Safari", "apps", "/Applications/Safari.app")},
			ai:       []map[string]string{ai("apps", "Claude", "/Applications/Claude.app")},
			want:     []result{{"Claude", "apps", "/Applications/Claude.app", "1"}, {"Safari", "apps", "/Applications/Safari.app", ""}},
		},
		{
			name:     "browser extension manifest flags the extension directory",
			platform: "darwin",
			main: []map[string]string{
				sw("ChatGPT", "chrome_extensions", "/Users/a/Library/Chrome/Default/Extensions/abc/1.0_0"),
				sw("Claude", "chrome_extensions", "/Users/a/Library/Chrome/Profile 1/Extensions/def/2.0_0/"),
			},
			ai: []map[string]string{
				ai("browser_extension", "ChatGPT", "/Users/a/Library/Chrome/Default/Extensions/abc/1.0_0/manifest.json"),
				ai("browser_extension", "Claude", "/Users/a/Library/Chrome/Profile 1/Extensions/def/2.0_0/manifest.json"),
			},
			want: []result{
				{"ChatGPT", "chrome_extensions", "/Users/a/Library/Chrome/Default/Extensions/abc/1.0_0", "1"},
				{"Claude", "chrome_extensions", "/Users/a/Library/Chrome/Profile 1/Extensions/def/2.0_0/", "1"},
			},
		},
		{
			name:     "Windows browser extension manifest flags the extension directory",
			platform: "windows",
			main:     []map[string]string{sw("ChatGPT", "chrome_extensions", `C:\Users\a\AppData\Local\Google\Chrome\User Data\Default\Extensions\abc\1.0_0`)},
			ai:       []map[string]string{ai("browser_extension", "ChatGPT", `C:\Users\A\AppData\Local\Google\Chrome\User Data\Default\Extensions\abc\1.0_0\Manifest.json`)},
			want:     []result{{"ChatGPT", "chrome_extensions", `C:\Users\a\AppData\Local\Google\Chrome\User Data\Default\Extensions\abc\1.0_0`, "1"}},
		},
		{
			name:     "Windows paths match case-insensitively",
			platform: "windows",
			main:     []map[string]string{sw("Foo", "programs", `c:\users\a\appdata\local\programs\foo\`)},
			ai:       []map[string]string{ai("agents", "foo", `C:\Users\A\AppData\Local\Programs\Foo`)},
			want:     []result{{"Foo", "programs", `c:\users\a\appdata\local\programs\foo\`, "1"}},
		},
		{
			name:     "Windows network paths match case-insensitively",
			platform: "windows",
			main:     []map[string]string{sw("Foo", "programs", `\\fileserver\apps\foo\`)},
			ai:       []map[string]string{ai("agents", "foo", `\\FileServer\Apps\Foo`)},
			want:     []result{{"Foo", "programs", `\\fileserver\apps\foo\`, "1"}},
		},
		{
			name:     "macOS paths stay case-sensitive",
			platform: "darwin",
			main:     []map[string]string{sw("Foo", "apps", "/Applications/foo.app")},
			ai:       []map[string]string{ai("agents", "foo", "/Applications/Foo.app")},
			want:     []result{{"Foo", "apps", "/Applications/foo.app", ""}, {"foo", "ai_clis", "/Applications/Foo.app", "1"}},
		},
		{
			name:     "agent matching the npm package at the same path flags it and is not stored",
			platform: "darwin",
			// npm_packages reports the package's package.json; fleetd reports its directory.
			main: []map[string]string{sw("@openai/codex", "npm_packages", "/usr/local/lib/node_modules/@openai/codex/package.json")},
			ai:   []map[string]string{ai("agents", "codex", "/usr/local/lib/node_modules/@openai/codex")},
			want: []result{{"@openai/codex", "npm_packages", "/usr/local/lib/node_modules/@openai/codex/package.json", "1"}},
		},
		{
			// The slug differs from the formula name, so only the path can match.
			name:     "agent inside an installed Homebrew version flags that version and is not stored",
			platform: "darwin",
			main: []map[string]string{
				brew("block-goose-cli", "1.1.0", "/opt/homebrew/Cellar/block-goose-cli"),
				brew("block-goose-cli", "1.2.0", "/opt/homebrew/Cellar/block-goose-cli"),
			},
			ai: []map[string]string{ai("agents", "goose", "/opt/homebrew/Cellar/block-goose-cli/1.2.0/bin/goose")},
			want: []result{
				{"block-goose-cli", "homebrew_packages", "/opt/homebrew/Cellar/block-goose-cli", ""},
				{"block-goose-cli", "homebrew_packages", "/opt/homebrew/Cellar/block-goose-cli", "1"},
			},
		},
		{
			name:     "agent inside a Homebrew version the host doesn't report is stored",
			platform: "darwin",
			main:     []map[string]string{brew("block-goose-cli", "1.1.0", "/opt/homebrew/Cellar/block-goose-cli")},
			ai:       []map[string]string{ai("agents", "goose", "/opt/homebrew/Cellar/block-goose-cli/1.2.0/bin/goose")},
			want: []result{
				{"block-goose-cli", "homebrew_packages", "/opt/homebrew/Cellar/block-goose-cli", ""},
				{"goose", "ai_clis", "/opt/homebrew/Cellar/block-goose-cli/1.2.0/bin/goose", "1"},
			},
		},
		{
			// Until fleetd reports the resolved path, a symlinked CLI only matches by path.
			name:     "agent linked from a Homebrew bin dir is stored",
			platform: "darwin",
			main: []map[string]string{
				brew("claude-code", "2.0.14", "/opt/homebrew/Caskroom/claude-code"),
				brew("jq", "1.7.1", "/usr/local/Cellar/jq"),
			},
			ai: []map[string]string{
				ai("agents", "claude-code", "/opt/homebrew/bin/claude"),
				ai("agents", "goose", "/usr/local/bin/goose"),
			},
			want: []result{
				{"claude-code", "homebrew_packages", "/opt/homebrew/Caskroom/claude-code", ""},
				{"jq", "homebrew_packages", "/usr/local/Cellar/jq", ""},
				{"claude-code", "ai_clis", "/opt/homebrew/bin/claude", "1"},
				{"goose", "ai_clis", "/usr/local/bin/goose", "1"},
			},
		},
		{
			name:     "agent named like an unrelated Homebrew package is stored",
			platform: "darwin",
			main:     []map[string]string{brew("goose", "3.24.0", "/opt/homebrew/Cellar/goose")},
			ai:       []map[string]string{ai("agents", "goose", "/Users/a/.local/bin/goose")},
			want: []result{
				{"goose", "homebrew_packages", "/opt/homebrew/Cellar/goose", ""},
				{"goose", "ai_clis", "/Users/a/.local/bin/goose", "1"},
			},
		},
		{
			name:     "unmatched native agent is stored",
			platform: "darwin",
			ai:       []map[string]string{ai("agents", "claude-code", "/Users/a/.local/bin/claude")},
			want:     []result{{"claude-code", "ai_clis", "/Users/a/.local/bin/claude", "1"}},
		},
		{
			name:     "MCP servers and instruction files are stored",
			platform: "darwin",
			ai: []map[string]string{
				ai("mcp_server", "github", "/Users/a/.cursor/mcp.json"),
				ai("mcp_server", "github", "/Users/a/Library/Application Support/Claude/claude_desktop_config.json"),
				ai("agent_instruction", "CLAUDE.md", "/Users/a/src/x/CLAUDE.md"),
			},
			want: []result{
				{"github", "mcp_servers", "/Users/a/.cursor/mcp.json", "1"},
				{"github", "mcp_servers", "/Users/a/Library/Application Support/Claude/claude_desktop_config.json", "1"},
				{"CLAUDE.md", "ai_skills", "/Users/a/src/x/CLAUDE.md", "1"},
			},
		},
		{
			name:     "unmatched marker rows are dropped",
			platform: "darwin",
			ai: []map[string]string{
				ai("apps", "ChatGPT", "/Applications/ChatGPT.app"),
				ai("ide_plugins", "GitHub Copilot Chat", "/Applications/Visual Studio Code.app/Contents/Resources/app/extensions/copilot"),
				ai("browser_extension", "Claude", "/Users/a/Extensions/x/manifest.json"),
			},
			want: []result{},
		},
		{
			name:     "no ai_tools rows leaves the software rows unchanged",
			platform: "darwin",
			main:     []map[string]string{sw("Claude", "apps", "/Applications/Claude.app")},
			want:     []result{{"Claude", "apps", "/Applications/Claude.app", ""}},
		},
		{
			name:     "null rows are skipped",
			platform: "darwin",
			main:     []map[string]string{sw("Claude", "apps", "/Applications/Claude.app"), nil},
			ai:       []map[string]string{nil, ai("apps", "Claude", "/Applications/Claude.app")},
			want:     []result{{"Claude", "apps", "/Applications/Claude.app", "1"}, {"", "", "", ""}},
		},
		{
			name:     "main rows without a path are never flagged",
			platform: "darwin",
			main:     []map[string]string{sw("Foo", "apps", ""), sw("Bar", "deb_packages", "")},
			ai:       []map[string]string{ai("apps", "Foo", "")},
			want:     []result{{"Foo", "apps", "", ""}, {"Bar", "deb_packages", "", ""}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := AIToolsProcessResults(tc.platform, tc.main, tc.ai)
			require.Equal(t, tc.want, summarize(got))
		})
	}
}

// TestLuksVerifyQuerySelectsRootLUKSDevice runs the LUKS verification SQL against sqlite,
// which osquery embeds, over lsblk output flattened the way orbit's lsblk table does it.
func TestLuksVerifyQuerySelectsRootLUKSDevice(t *testing.T) {
	// Captured from an Omarchy 4 VM (util-linux 2.42): the btrfs root device lists
	// "/home" as its mountpoint and "/" only under "mountpoints".
	omarchy, err := os.ReadFile("testdata/lsblk-omarchy.json")
	require.NoError(t, err)

	// "/" is the regular mountpoint, two hops below the LUKS container.
	lvmOnLUKS := `{"blockdevices": [
		{"path": "/dev/nvme0n1", "kname": "nvme0n1", "pkname": null, "fstype": null, "mountpoint": null, "mountpoints": [null],
		 "children": [
			{"path": "/dev/nvme0n1p1", "kname": "nvme0n1p1", "pkname": "nvme0n1", "fstype": "vfat", "mountpoint": "/boot", "mountpoints": ["/boot"]},
			{"path": "/dev/nvme0n1p2", "kname": "nvme0n1p2", "pkname": "nvme0n1", "fstype": "crypto_LUKS", "mountpoint": null, "mountpoints": [null],
			 "children": [
				{"path": "/dev/mapper/cryptlvm", "kname": "dm-0", "pkname": "nvme0n1p2", "fstype": "LVM2_member", "mountpoint": null, "mountpoints": [null],
				 "children": [
					{"path": "/dev/mapper/vg-swap", "kname": "dm-1", "pkname": "dm-0", "fstype": "swap", "mountpoint": "[SWAP]", "mountpoints": ["[SWAP]"]},
					{"path": "/dev/mapper/vg-root", "kname": "dm-2", "pkname": "dm-0", "fstype": "ext4", "mountpoint": "/", "mountpoints": ["/"]}
				 ]}
			 ]}
		 ]}
	]}`

	// util-linux before 2.37 has no "mountpoints" column.
	legacy := `{"blockdevices": [
		{"path": "/dev/sda", "kname": "sda", "pkname": null, "fstype": null, "mountpoint": null,
		 "children": [
			{"path": "/dev/sda1", "kname": "sda1", "pkname": "sda", "fstype": "vfat", "mountpoint": "/boot/efi"},
			{"path": "/dev/sda2", "kname": "sda2", "pkname": "sda", "fstype": "crypto_LUKS", "mountpoint": null,
			 "children": [
				{"path": "/dev/mapper/root", "kname": "dm-0", "pkname": "sda2", "fstype": "ext4", "mountpoint": "/"}
			 ]}
		 ]}
	]}`

	// LUKS exists but holds /home, not the root filesystem.
	unencryptedRoot := `{"blockdevices": [
		{"path": "/dev/sda", "kname": "sda", "pkname": null, "fstype": null, "mountpoint": null, "mountpoints": [null],
		 "children": [
			{"path": "/dev/sda1", "kname": "sda1", "pkname": "sda", "fstype": "ext4", "mountpoint": "/", "mountpoints": ["/"]},
			{"path": "/dev/sda2", "kname": "sda2", "pkname": "sda", "fstype": "crypto_LUKS", "mountpoint": null, "mountpoints": [null],
			 "children": [
				{"path": "/dev/mapper/home", "kname": "dm-0", "pkname": "sda2", "fstype": "ext4", "mountpoint": "/home", "mountpoints": ["/home"]}
			 ]}
		 ]}
	]}`

	ds := new(mock.Store)
	keyUpdatedAt := time.Date(2026, 11, 10, 23, 32, 56, 654321000, time.UTC)
	ds.GetHostDiskEncryptionKeyFunc = func(ctx context.Context, hostID uint) (*fleet.HostDiskEncryptionKey, error) {
		return &fleet.HostDiskEncryptionKey{HostID: hostID, UpdatedAt: keyUpdatedAt}, nil
	}
	host := &fleet.Host{ID: 1, Platform: "omarchy", OrbitNodeKey: new("node-key")}
	query, ok := luksVerifyQuery.QueryFunc(t.Context(), slog.New(slog.DiscardHandler), host, ds)
	require.True(t, ok)

	for _, tc := range []struct {
		name  string
		lsblk []byte
		want  string // LUKS device whose salt the query must return, empty for no rows
	}{
		{"btrfs root with subvolumes (Omarchy)", omarchy, "/dev/vda2"},
		{"LVM on LUKS", []byte(lvmOnLUKS), "/dev/nvme0n1p2"},
		{"legacy lsblk without mountpoints", []byte(legacy), "/dev/sda2"},
		{"unencrypted root", []byte(unencryptedRoot), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sql.Open("sqlite3", ":memory:")
			require.NoError(t, err)
			defer db.Close()

			_, err = db.Exec(`CREATE TABLE lsblk (fullkey TEXT, parent TEXT, key TEXT, value TEXT, query TEXT)`)
			require.NoError(t, err)
			_, err = db.Exec(`CREATE TABLE cryptsetup_luks_salt (device TEXT, key_slot TEXT, salt TEXT)`)
			require.NoError(t, err)

			flattened, err := dataflatten.Json(tc.lsblk, dataflatten.WithQuery([]string{"*"}))
			require.NoError(t, err)
			for _, row := range dataflattentable.ToMap(flattened, "*", nil) {
				_, err = db.Exec(`INSERT INTO lsblk VALUES (?, ?, ?, ?, ?)`,
					row["fullkey"], row["parent"], row["key"], row["value"], row["query"])
				require.NoError(t, err)
			}

			// A salt for every LUKS container so the test fails if the wrong one is picked.
			_, err = db.Exec(`INSERT INTO cryptsetup_luks_salt
				SELECT p.value, '1', 'salt-for-' || p.value
				FROM lsblk f JOIN lsblk p ON p.parent = f.parent AND p.key = 'path'
				WHERE f.key = 'fstype' AND f.value = 'crypto_LUKS'`)
			require.NoError(t, err)

			rows, err := db.Query(query)
			require.NoError(t, err)
			defer rows.Close()
			var got []string
			for rows.Next() {
				var salt, keySlot, sentKeyUpdatedAt string
				require.NoError(t, rows.Scan(&salt, &keySlot, &sentKeyUpdatedAt))
				got = append(got, salt)
				// the ingester deletes only the key stored when the batch was sent
				require.Equal(t, strconv.FormatInt(keyUpdatedAt.UnixMicro(), 10), sentKeyUpdatedAt)
			}
			require.NoError(t, rows.Err())

			if tc.want == "" {
				require.Empty(t, got)
				return
			}
			require.Equal(t, []string{"salt-for-" + tc.want}, got)
		})
	}
}

// TestSoftwareWindowsApplicationID runs the Windows software query against sqlite, which osquery embeds.
func TestSoftwareWindowsApplicationID(t *testing.T) {
	newDB := func(t *testing.T, programsColumns string) *sql.DB {
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		for _, stmt := range []string{
			`CREATE TABLE users (uid INTEGER, gid INTEGER, uuid TEXT, username TEXT, type TEXT, shell TEXT, directory TEXT)`,
			`CREATE TABLE "groups" (gid INTEGER, groupname TEXT)`,
			`CREATE TABLE programs (` + programsColumns + `)`,
			`CREATE TABLE ie_extensions (name TEXT, version TEXT, path TEXT)`,
			`CREATE TABLE chrome_extensions (uid INTEGER, name TEXT, version TEXT, identifier TEXT, browser_type TEXT, path TEXT)`,
			`CREATE TABLE firefox_addons (uid INTEGER, name TEXT, version TEXT, identifier TEXT, path TEXT)`,
			`CREATE TABLE chocolatey_packages (name TEXT, version TEXT, path TEXT)`,
			`INSERT INTO users VALUES (1001, 1001, 'u1', 'alice', 'local', 'C:\Windows\system32\cmd.exe', 'C:\Users\alice')`,
			`INSERT INTO chrome_extensions VALUES (1001, 'uBlock', '1.0', 'cjpalhdlnbpafiamejdnhcphjbkeiagm', 'chrome', 'C:\ext')`,
		} {
			_, err = db.Exec(stmt)
			require.NoError(t, err, stmt)
		}
		return db
	}

	t.Run("osquery 5.17.0 programs columns", func(t *testing.T) {
		db := newDB(t, `name TEXT, version TEXT, install_location TEXT, install_source TEXT, language TEXT, publisher TEXT,
			uninstall_string TEXT, install_date TEXT, identifying_number TEXT, package_family_name TEXT, upgrade_code TEXT`)
		_, err := db.Exec(`INSERT INTO programs (name, version, publisher, install_location, package_family_name, upgrade_code) VALUES
			('Codex', '1.0.0.0', 'OpenAI', 'C:\Program Files\WindowsApps\OpenAI.Codex', 'OpenAI.Codex_2p2nqsd0c76g0', ''),
			('7-Zip', '24.09', 'Igor Pavlov', 'C:\Program Files\7-Zip', '', '{23170F69-40C1-2702-0000-000004000000}')`)
		require.NoError(t, err)

		rows, err := db.Query(softwareWindows.Query)
		require.NoError(t, err)
		defer rows.Close()
		cols, err := rows.Columns()
		require.NoError(t, err)
		require.Equal(t, "application_id", cols[len(cols)-1])

		got := map[string][2]string{}
		for rows.Next() {
			var name, version, extensionID, extensionFor, source, vendor, installedPath, upgradeCode, applicationID string
			require.NoError(t, rows.Scan(&name, &version, &extensionID, &extensionFor, &source, &vendor, &installedPath, &upgradeCode, &applicationID))
			got[name] = [2]string{source, applicationID}
		}
		require.NoError(t, rows.Err())
		require.Equal(t, map[string][2]string{
			"Codex":  {"programs", "OpenAI.Codex_2p2nqsd0c76g0"},
			"7-Zip":  {"programs", ""},
			"uBlock": {"chrome_extensions", ""},
		}, got)
	})

	t.Run("osquery 5.16.0 programs columns fail", func(t *testing.T) {
		db := newDB(t, `name TEXT, version TEXT, install_location TEXT, install_source TEXT, language TEXT, publisher TEXT,
			uninstall_string TEXT, install_date TEXT, identifying_number TEXT`)
		_, err := db.Exec(softwareWindows.Query)
		require.ErrorContains(t, err, "no such column")
	})

	t.Run("Fleet Free includes the query", func(t *testing.T) {
		queries := GetDetailQueries(t.Context(), config.FleetConfig{}, nil, &fleet.Features{EnableSoftwareInventory: true}, nil)
		require.Contains(t, queries, "software_windows")
		require.Equal(t, softwareWindows.Query, queries["software_windows"].Query)
		require.Contains(t, queries["software_windows"].Query, "package_family_name AS application_id")
	})
}

func TestDirectIngestSoftwareWindowsApplicationID(t *testing.T) {
	ds := new(mock.Store)
	host := &fleet.Host{ID: 1, Platform: "windows"}
	var ingested []fleet.Software
	ds.UpdateHostSoftwareFunc = func(ctx context.Context, hostID uint, software []fleet.Software, _ ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
		ingested = software
		return nil, nil
	}
	ds.UpdateHostSoftwareInstalledPathsFunc = func(ctx context.Context, hostID uint, sPaths map[string]fleet.ExecutableHashes, result *fleet.UpdateHostSoftwareDBResult) error {
		return nil
	}

	row := func(name, source, applicationID, upgradeCode string) map[string]string {
		return map[string]string{
			"name": name, "version": "1.0", "source": source, "vendor": "", "installed_path": "",
			"extension_id": "", "extension_for": "", "upgrade_code": upgradeCode, "application_id": applicationID,
		}
	}
	rows := []map[string]string{
		row("Codex", "programs", "OpenAI.Codex_2p2nqsd0c76g0", ""),
		row("Codex smart quote", "programs", "OpenAI.Codex\u2019_2p2nqsd0c76g0", ""),
		row("Wildcard", "programs", "Microsoft.*_8wekyb3d8bbwe", ""),
		row("Empty", "programs", "", ""),
		row("Extension", "chrome_extensions", "OpenAI.Codex_2p2nqsd0c76g0", ""),
		row("7-Zip", "programs", "", "{23170F69-40C1-2702-0000-000004000000}"),
	}
	rows[4]["extension_id"] = "cjpalhdlnbpafiamejdnhcphjbkeiagm"
	rows[4]["extension_for"] = "chrome"

	require.NoError(t, directIngestSoftware(t.Context(), slog.New(slog.DiscardHandler), host, ds, rows))
	require.Len(t, ingested, len(rows))
	byName := map[string]fleet.Software{}
	for _, s := range ingested {
		byName[s.Name] = s
	}
	require.Equal(t, new("OpenAI.Codex_2p2nqsd0c76g0"), byName["Codex"].ApplicationID)
	for _, name := range []string{"Codex smart quote", "Wildcard", "Empty", "Extension", "7-Zip"} {
		require.Nil(t, byName[name].ApplicationID, name)
	}

	want, err := fleet.SoftwareFromOsqueryRow("7-Zip", "1.0", "programs", "", "", "", "", "", "", "", "", "{23170F69-40C1-2702-0000-000004000000}", "")
	require.NoError(t, err)
	require.Equal(t, *want, byName["7-Zip"])
}

// TestSoftwareMacOSHashingSkipsWriteProtectedApps runs the codesign and executable hash override
// queries against sqlite, which osquery embeds. Apps on the sealed system volume (and its
// cryptexes, where Safari lives) or SIP-protected /Library/Apple can't be modified, so they aren't
// signed-checked or hashed; apps on the writable volume still are.
func TestSoftwareMacOSHashingSkipsWriteProtectedApps(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	paths := []string{
		"/System/Applications/Music.app",
		"/System/Library/CoreServices/PassViewer.app",
		"/System/Volumes/Preboot/Cryptexes/App/System/Applications/Safari.app",
		"/Library/Apple/System/Library/CoreServices/XProtect.app",
		"/Applications/Slack.app",
		"/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper.app",
		"/Users/alice/Applications/Tool.app",
		"/Library/Application Support/Google/GoogleUpdater/Current/GoogleUpdater.app",
		"/Library/Applications/Other.app",
	}
	wantKept := []string{
		"/Applications/Slack.app",
		"/Applications/Visual Studio Code.app/Contents/Frameworks/Code Helper.app",
		"/Users/alice/Applications/Tool.app",
		"/Library/Application Support/Google/GoogleUpdater/Current/GoogleUpdater.app",
		"/Library/Applications/Other.app",
	}

	_, err = db.Exec(`
		CREATE TABLE apps (path TEXT);
		CREATE TABLE codesign (path TEXT);
		CREATE TABLE executable_hashes (path TEXT);`)
	require.NoError(t, err)
	for _, p := range paths {
		for _, insert := range []string{
			`INSERT INTO apps VALUES (?)`,
			`INSERT INTO codesign VALUES (?)`,
			`INSERT INTO executable_hashes VALUES (?)`,
		} {
			_, err = db.Exec(insert, p)
			require.NoError(t, err)
		}
	}

	for _, name := range []string{"macos_codesign", "macos_executable_sha256"} {
		t.Run(name, func(t *testing.T) {
			rows, err := db.Query(SoftwareOverrideQueries[name].Query)
			require.NoError(t, err)
			defer rows.Close()
			cols, err := rows.Columns()
			require.NoError(t, err)
			pathIdx := slices.Index(cols, "path")
			require.NotEqual(t, -1, pathIdx)

			var got []string
			for rows.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				require.NoError(t, rows.Scan(ptrs...))
				got = append(got, vals[pathIdx].(string))
			}
			require.NoError(t, rows.Err())
			require.ElementsMatch(t, wantKept, got)
		})
	}
}
