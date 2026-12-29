package fleetctl

import (
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	eefleetctl "github.com/fleetdm/fleet/v4/ee/fleetctl"
	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/packaging"
	"github.com/fleetdm/fleet/v4/orbit/pkg/update"
	"github.com/fleetdm/fleet/v4/pkg/filepath_windows"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
	"github.com/skratchdot/open-golang/open"
	"github.com/urfave/cli/v2"
)

var (
	opt               packaging.Options
	disableOpenFolder bool
)

func packageCommand() *cli.Command {
	return &cli.Command{
		Name:        "package",
		Aliases:     nil,
		Usage:       "Create a fleetd agent",
		Description: "An easy way to create fully boot-strapped installer packages for Windows, macOS, or Linux",
		Flags: []cli.Flag{
			configFlag(),
			&cli.StringFlag{
				Name:     "type",
				Usage:    "Type of package to build",
				Required: true,
			},
			&cli.StringFlag{
				Name:        "arch",
				Usage:       "Target CPU Architecture for the installer package (Only supported with '--type' deb, rpm, msi, or pkg.tar.zst)",
				Destination: &opt.Architecture,
				Value:       "amd64",
			},
			&cli.StringFlag{
				Name:        "enroll-secret",
				Usage:       "Enroll secret for authenticating to Fleet server",
				Destination: &opt.EnrollSecret,
			},
			&cli.StringFlag{
				Name:        "fleet-url",
				Usage:       "URL (host:port) of Fleet server",
				Destination: &opt.FleetURL,
			},
			&cli.StringFlag{
				Name:        "fleet-certificate",
				Usage:       "Path to the Fleet server certificate chain",
				Destination: &opt.FleetCertificate,
			},
			&cli.StringFlag{
				Name:        "fleet-tls-client-certificate",
				Usage:       "Path to a TLS client certificate to use when connecting to the Fleet server. This functionality is licensed under the Fleet EE License. Usage requires a current Fleet EE subscription.",
				Destination: &opt.FleetTLSClientCertificate,
			},
			&cli.StringFlag{
				Name:        "fleet-tls-client-key",
				Usage:       "Path to a TLS client private key to use when connecting to the Fleet server. This functionality is licensed under the Fleet EE License. Usage requires a current Fleet EE subscription.",
				Destination: &opt.FleetTLSClientKey,
			},
			&cli.StringFlag{
				Name:        "fleet-desktop-alternative-browser-host",
				Usage:       "Alternative host:port to use for Fleet Desktop in the browser (this may be required when using TLS client authentication in the Fleet server)",
				Destination: &opt.FleetDesktopAlternativeBrowserHost,
			},
			&cli.StringFlag{
				Name:        "identifier",
				Usage:       "Identifier for package product",
				Value:       "com.fleetdm.orbit",
				Destination: &opt.Identifier,
			},
			&cli.BoolFlag{
				Name:        "insecure",
				Usage:       "Disable TLS certificate verification",
				Destination: &opt.Insecure,
			},
			&cli.BoolFlag{
				Name:        "service",
				Usage:       "Install orbit/osquery with a persistence service (launchd, systemd, etc.)",
				Value:       true,
				Destination: &opt.StartService,
			},
			&cli.StringFlag{
				Name:        "sign-identity",
				Usage:       "Identity to use for macOS codesigning",
				Destination: &opt.SignIdentity,
			},
			&cli.BoolFlag{
				Name:        "notarize",
				Usage:       "Whether to notarize macOS packages",
				Destination: &opt.Notarize,
			},
			&cli.StringFlag{
				Name:        "osqueryd-channel",
				Usage:       "Update channel of osqueryd to use",
				Value:       "stable",
				Destination: &opt.OsquerydChannel,
			},
			&cli.StringFlag{
				Name:        "desktop-channel",
				Usage:       "Update channel of desktop to use",
				Value:       "stable",
				Destination: &opt.DesktopChannel,
			},
			&cli.StringFlag{
				Name:        "orbit-channel",
				Usage:       "Update channel of Orbit to use",
				Value:       "stable",
				Destination: &opt.OrbitChannel,
			},
			&cli.BoolFlag{
				Name:        "disable-updates",
				Usage:       "Disable auto updates on the generated package",
				Destination: &opt.DisableUpdates,
			},
			&cli.BoolFlag{
				Name:        "disable-setup-experience",
				Usage:       "Disable setup experience for Linux or Windows hosts",
				Destination: &opt.DisableSetupExperience,
			},
			&cli.BoolFlag{
				Name:        "bypass-end-user-auth",
				Usage:       "Skip the end-user authentication prompt during fleetd enrollment (applies to Linux and Windows hosts; macOS only handles end-user auth during MDM enrollment)",
				Destination: &opt.BypassEndUserAuth,
			},
			&cli.BoolFlag{
				Name:        "zero-touch",
				Usage:       "Generates a folder with the files for Windows zero-touch, named like the MSI or by '--outfile' (experimental, only available with '--type msi')",
				Destination: &opt.WindowsZeroTouch,
			},
			&cli.StringFlag{
				Name:        "update-url",
				Usage:       "URL for update server",
				Value:       update.DefaultURL,
				Destination: &opt.UpdateURL,
			},
			&cli.StringFlag{
				Name:        "update-roots",
				Usage:       "Root key JSON metadata for update server (from fleetctl updates roots)",
				Destination: &opt.UpdateRoots,
			},
			&cli.StringFlag{
				Name:        "update-tls-certificate",
				Usage:       "Path to the update server TLS certificate chain",
				Destination: &opt.UpdateTLSServerCertificate,
			},
			&cli.StringFlag{
				Name:        "update-tls-client-certificate",
				Usage:       "Path to a TLS client certificate to use when connecting to the update server. This functionality is licensed under the Fleet EE License. Usage requires a current Fleet EE subscription.",
				Destination: &opt.UpdateTLSClientCertificate,
			},
			&cli.StringFlag{
				Name:        "update-tls-client-key",
				Usage:       "Path to a TLS client private key to use when connecting to the update server. This functionality is licensed under the Fleet EE License. Usage requires a current Fleet EE subscription.",
				Destination: &opt.UpdateTLSClientKey,
			},
			&cli.StringFlag{
				Name:        "osquery-flagfile",
				Usage:       "Flagfile to package and provide to osquery",
				Destination: &opt.OsqueryFlagfile,
			},
			&cli.BoolFlag{
				Name:        "debug",
				Usage:       "Enable debug logging in orbit",
				Destination: &opt.Debug,
			},
			&cli.BoolFlag{
				Name:  "verbose",
				Usage: "Log detailed information when building the package",
			},
			&cli.BoolFlag{
				Name:        "fleet-desktop",
				Usage:       "Include the Fleet Desktop Application in the package",
				Destination: &opt.Desktop,
			},
			&cli.DurationFlag{
				Name:        "update-interval",
				Usage:       "Interval that Orbit will use to check for new updates (10s, 1h, etc.)",
				Value:       15 * time.Minute,
				Destination: &opt.OrbitUpdateInterval,
			},
			&cli.BoolFlag{
				Name:        "disable-open-folder",
				Usage:       "Disable opening the folder at the end",
				Destination: &disableOpenFolder,
			},
			&cli.BoolFlag{
				Name:        "native-tooling",
				Usage:       "Build the package using native tooling (only available in Linux)",
				EnvVars:     []string{"FLEETCTL_NATIVE_TOOLING"},
				Destination: &opt.NativeTooling,
			},
			eefleetctl.LocalWixDirFlag(&opt.LocalWixDir),
			&cli.StringFlag{
				Name:        "macos-devid-pem-content",
				Usage:       "Dev ID certificate keypair content in PEM format",
				EnvVars:     []string{"FLEETCTL_MACOS_DEVID_PEM_CONTENT"},
				Destination: &opt.MacOSDevIDCertificateContent,
			},
			&cli.StringFlag{
				Name:        "app-store-connect-api-key-id",
				Usage:       "App Store Connect API key used for notarization",
				EnvVars:     []string{"FLEETCTL_APP_STORE_CONNECT_API_KEY_ID"},
				Destination: &opt.AppStoreConnectAPIKeyID,
			},
			&cli.StringFlag{
				Name:        "app-store-connect-api-key-issuer",
				Usage:       "Issuer of the App Store Connect API key",
				EnvVars:     []string{"FLEETCTL_APP_STORE_CONNECT_API_KEY_ISSUER"},
				Destination: &opt.AppStoreConnectAPIKeyIssuer,
			},
			&cli.StringFlag{
				Name:        "app-store-connect-api-key-content",
				Usage:       "Contents of the .p8 App Store Connect API key",
				EnvVars:     []string{"FLEETCTL_APP_STORE_CONNECT_API_KEY_CONTENT"},
				Destination: &opt.AppStoreConnectAPIKeyContent,
			},
			&cli.BoolFlag{
				Name:        "use-system-configuration",
				Usage:       "Try to read --fleet-url and --enroll-secret using configuration in the host (currently only macOS profiles are supported)",
				EnvVars:     []string{"FLEETCTL_USE_SYSTEM_CONFIGURATION"},
				Destination: &opt.UseSystemConfiguration,
			},
			&cli.BoolFlag{
				Name:        "enable-scripts",
				Usage:       "Enable script execution",
				EnvVars:     []string{"FLEETCTL_ENABLE_SCRIPTS"},
				Destination: &opt.EnableScripts,
			},
			&cli.StringFlag{
				Name:        "host-identifier",
				Usage:       "Sets the host identifier that orbit and osquery will use when enrolling to Fleet. Options: 'uuid' and 'instance' (requires Fleet >= v4.42.0)",
				Value:       "uuid",
				EnvVars:     []string{"FLEETCTL_HOST_IDENTIFIER"},
				Destination: &opt.HostIdentifier,
			},
			&cli.StringFlag{
				Name:        "end-user-email",
				Usage:       "End user's email that populates human to host mapping in Fleet (only available on Windows and Linux)",
				EnvVars:     []string{"FLEETCTL_END_USER_EMAIL"},
				Destination: &opt.EndUserEmail,
			},
			&cli.BoolFlag{
				Name:        "disable-keystore",
				Usage:       "Disables the use of the keychain on macOS and Credentials Manager on Windows",
				EnvVars:     []string{"FLEETCTL_DISABLE_KEYSTORE"},
				Destination: &opt.DisableKeystore,
			},
			&cli.StringFlag{
				Name:        "osquery-db",
				Usage:       "Sets a custom osquery database directory, it must be an absolute path (requires orbit >= v1.22.0)",
				EnvVars:     []string{"FLEETCTL_OSQUERY_DB"},
				Destination: &opt.OsqueryDB,
			},
			&cli.UintFlag{
				Name:        "cpu-quota",
				Usage:       "CPU quota, as a percentage of one CPU core, that systemd enforces on fleetd (only available with '--type' deb, rpm, or pkg.tar.zst)",
				Value:       20,
				EnvVars:     []string{"FLEETCTL_CPU_QUOTA"},
				Destination: &opt.CPUQuota,
			},
			&cli.StringFlag{
				Name:        "outfile",
				Usage:       "Output file for the generated package (default: named after the platform, architecture and, if fleetctl is logged in to --fleet-url, the fleet)",
				Value:       "",
				Destination: &opt.CustomOutfile,
			},
			&cli.BoolFlag{
				Name:        "fleet-managed-host-identity-certificate",
				Usage:       "Configures fleetd to use TPM-backed key to sign HTTP requests. This functionality is licensed under the Fleet EE License. Usage requires a current Fleet EE subscription.",
				EnvVars:     []string{"FLEETCTL_FLEET_MANAGED_HOST_IDENTITY_CERTIFICATE"},
				Destination: &opt.FleetManagedHostIdentityCertificate,
			},
		},
		Action: func(c *cli.Context) error {
			if opt.FleetURL != "" || opt.EnrollSecret != "" {
				if opt.FleetURL == "" || opt.EnrollSecret == "" {
					return errors.New("--enroll-secret and --fleet-url must be provided together")
				}
			}

			if opt.Insecure && opt.FleetCertificate != "" {
				return errors.New("--insecure and --fleet-certificate may not be provided together")
			}

			if opt.Insecure && opt.UpdateTLSServerCertificate != "" {
				return errors.New("--insecure and --update-tls-certificate may not be provided together")
			}

			if opt.HostIdentifier != "uuid" && opt.HostIdentifier != "instance" {
				return fmt.Errorf("--host-identifier=%s is not supported, currently supported values are 'uuid' and 'instance'", opt.HostIdentifier)
			}

			// Perform checks on the provided fleet client certificate and key.
			if (opt.FleetTLSClientCertificate != "") != (opt.FleetTLSClientKey != "") {
				return errors.New("must specify both fleet-tls-client-certificate and fleet-tls-client-key")
			}
			if opt.FleetTLSClientKey != "" {
				if _, err := tls.LoadX509KeyPair(opt.FleetTLSClientCertificate, opt.FleetTLSClientKey); err != nil {
					return fmt.Errorf("error loading fleet client certificate and key: %w", err)
				}
			}

			if opt.FleetManagedHostIdentityCertificate {
				if c.String("type") != "deb" && c.String("type") != "rpm" && c.String("type") != "pkg.tar.zst" {
					return errors.New("--fleet-managed-host-identity-certificate is only supported for deb/rpm/pkg.tar.zst packages")
				}
				if opt.FleetTLSClientCertificate != "" {
					return errors.New("--fleet-managed-host-identity-certificate and --fleet-tls-client-certificate may not be provided together")
				}
			}

			// Perform checks on the provided update client certificate and key.
			if (opt.UpdateTLSClientCertificate != "") != (opt.UpdateTLSClientKey != "") {
				return errors.New("must specify both update-tls-client-certificate and update-tls-client-key")
			}
			if opt.UpdateTLSClientKey != "" {
				if _, err := tls.LoadX509KeyPair(opt.UpdateTLSClientCertificate, opt.UpdateTLSClientKey); err != nil {
					return fmt.Errorf("error loading update client certificate and key: %w", err)
				}
			}

			if opt.OsqueryDB != "" && !isAbsolutePath(opt.OsqueryDB, c.String("type")) {
				return fmt.Errorf("--osquery-db must be an absolute path: %q", opt.OsqueryDB)
			}

			if c.IsSet("cpu-quota") {
				switch c.String("type") {
				case "deb", "rpm", "pkg.tar.zst":
				default:
					return errors.New("--cpu-quota is only supported for deb/rpm/pkg.tar.zst packages")
				}
				if opt.CPUQuota == 0 {
					return errors.New("--cpu-quota must be greater than 0")
				}
			}

			if opt.WindowsZeroTouch && c.String("type") != "msi" {
				return errors.New("--zero-touch is only supported for msi packages")
			}
			if opt.WindowsZeroTouch && opt.BypassEndUserAuth {
				return errors.New("--zero-touch and --bypass-end-user-auth may not be provided together")
			}
			if opt.WindowsZeroTouch && opt.DisableSetupExperience {
				return errors.New("--zero-touch and --disable-setup-experience may not be provided together")
			}
			// A reset reinstalls the MSI without install-time properties,
			// so it has to carry its URL and secret.
			if opt.WindowsZeroTouch && (opt.FleetURL == "" || opt.EnrollSecret == "") {
				return errors.New("--zero-touch requires --fleet-url and --enroll-secret")
			}
			if opt.WindowsZeroTouch && opt.FleetURL == constant.UnusedFlagKeyword {
				return fmt.Errorf("--zero-touch and --fleet-url=%s may not be provided together", constant.UnusedFlagKeyword)
			}
			if opt.WindowsZeroTouch && opt.EnrollSecret == constant.UnusedFlagKeyword {
				return fmt.Errorf("--zero-touch and --enroll-secret=%s may not be provided together", constant.UnusedFlagKeyword)
			}

			if runtime.GOOS == "windows" && c.String("type") != "msi" {
				return errors.New("Windows can only build MSI packages.")
			}

			if opt.NativeTooling && runtime.GOOS != "linux" {
				return errors.New("native tooling is only available in Linux")
			}

			if opt.LocalWixDir != "" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
				return errors.New(
					`Could not use local WiX to generate an osquery installer. This option is only available on Windows and macOS.
				Visit https://wixtoolset.org/ for more information about how to use WiX.`)
			}

			if opt.EndUserEmail != "" {
				if !fleet.IsLooseEmail(opt.EndUserEmail) {
					return errors.New("Invalid email address specified for --end-user-email.")
				}

				switch c.String("type") {
				case "msi", "deb", "rpm", "pkg.tar.zst":
					// ok
				default:
					return errors.New("Can only set --end-user-email when building an msi, deb, rpm, or pkg.tar.zst package.")
				}
			}

			if opt.FleetCertificate != "" {
				err := checkPEMCertificate(opt.FleetCertificate)
				if err != nil {
					return fmt.Errorf("failed to read fleet server certificate %q: %w", opt.FleetCertificate, err)
				}
			}

			if opt.UpdateTLSServerCertificate != "" {
				err := checkPEMCertificate(opt.UpdateTLSServerCertificate)
				if err != nil {
					return fmt.Errorf("failed to read update server certificate %q: %w", opt.UpdateTLSServerCertificate, err)
				}
			}

			if opt.UseSystemConfiguration && c.String("type") != "pkg" {
				return errors.New("--use-system-configuration is only available for pkg installers")
			}

			if opt.CustomOutfile != "" {
				switch c.String("type") {
				case "deb":
					if !strings.HasSuffix(opt.CustomOutfile, ".deb") {
						return errors.New("output file must end with .deb for deb packages")
					}
				case "rpm":
					if !strings.HasSuffix(opt.CustomOutfile, ".rpm") {
						return errors.New("output file must end with .rpm for rpm packages")
					}
				case "pkg.tar.zst":
					if !strings.HasSuffix(opt.CustomOutfile, ".pkg.tar.zst") {
						return errors.New("output file must end with .pkg.tar.zst for pkg.tar.zst packages")
					}
				case "msi":
					if opt.WindowsZeroTouch && !packaging.WindowsZeroTouchWritesMSI {
						switch name := filepath.Base(opt.CustomOutfile); {
						case name == "." || name == ".." || name == string(filepath.Separator):
							return errors.New("--zero-touch generates a folder, so --outfile must be the folder's name")
						case strings.HasSuffix(strings.ToLower(name), ".msi"):
							return errors.New("--zero-touch generates a folder, so --outfile is the folder's name and can't end with .msi")
						}
					} else if !strings.HasSuffix(opt.CustomOutfile, ".msi") {
						return errors.New("output file must end with .msi for msi packages")
					}
				case "pkg":
					if !strings.HasSuffix(opt.CustomOutfile, ".pkg") {
						return errors.New("output file must end with .pkg for pkg packages")
					}
				default:
					return fmt.Errorf("unsupported package type %q for custom outfile", c.String("type"))
				}
			}

			linuxPackage := false
			switch c.String("type") {
			case "deb", "rpm", "pkg.tar.zst":
				linuxPackage = true
			}
			windowsPackage := c.String("type") == "msi"

			if opt.Architecture != packaging.ArchAmd64 && !(linuxPackage || windowsPackage) {
				return fmt.Errorf("can't use '--arch' with '--type %s'", c.String("type"))
			}

			if opt.Architecture != packaging.ArchAmd64 && opt.Architecture != packaging.ArchArm64 {
				return errors.New("arch must be one of ('amd64', 'arm64')")
			}

			var buildFunc func(packaging.Options) (string, error)
			switch c.String("type") {
			case "pkg":
				opt.NativePlatform = "darwin"
				buildFunc = packaging.BuildPkg
			case "deb":
				if opt.Architecture == packaging.ArchAmd64 {
					opt.NativePlatform = "linux"
				} else {
					opt.NativePlatform = "linux-arm64"
				}
				buildFunc = packaging.BuildDeb
			case "rpm":
				if opt.Architecture == packaging.ArchAmd64 {
					opt.NativePlatform = "linux"
				} else {
					opt.NativePlatform = "linux-arm64"
				}
				buildFunc = packaging.BuildRPM
			case "pkg.tar.zst":
				if opt.Architecture == packaging.ArchAmd64 {
					opt.NativePlatform = "linux"
				} else {
					opt.NativePlatform = "linux-arm64"
				}
				buildFunc = packaging.BuildPkgTarZst
			case "msi":
				if opt.Architecture == packaging.ArchAmd64 {
					opt.NativePlatform = "windows"
				} else {
					opt.NativePlatform = "windows-arm64"
				}
				buildFunc = packaging.BuildMSI
				if opt.WindowsZeroTouch {
					buildFunc = packaging.BuildWindowsZeroTouch
				}
			default:
				return errors.New("type must be one of ('pkg', 'deb', 'rpm', 'msi', 'pkg.tar.zst')")
			}

			// disable detailed logging unless verbose is set
			if !c.Bool("verbose") {
				zlog.Logger = zerolog.Nop()
			}

			fmt.Println("Generating your fleetd agent...")
			// The zero-touch checks and the fleet name lookup share one time limit, so a stuck server holds up the build once.
			deadline := time.Now().Add(fleetNameLookupTimeout)
			var contexts []namedContext
			if opt.WindowsZeroTouch || opt.CustomOutfile == "" {
				contexts = packageContexts(c.String("config"), opt.FleetURL)
			}
			var f packageFleet
			if opt.WindowsZeroTouch {
				var err error
				if f, err = checkZeroTouchServer(contexts, opt.EnrollSecret, deadline, c.App.ErrWriter); err != nil {
					return err
				}
			}
			// opt is package-level, so reset what no flag sets.
			opt.FleetName, opt.FleetID, opt.OtherFleets = "", 0, nil
			if opt.CustomOutfile == "" {
				// On a slow server, the checks can leave no time to look up the fleet they already found.
				if f.Name == "" {
					f = fleetForPackage(contexts, opt.FleetURL, opt.EnrollSecret, deadline, c.App.ErrWriter)
				}
				opt.FleetName, opt.FleetID, opt.OtherFleets = f.Name, f.ID, f.Others
			}
			path, err := buildFunc(opt)
			if err != nil {
				return err
			}

			path, _ = filepath.Abs(path)
			if opt.WindowsZeroTouch {
				fmt.Printf(`
Success! You generated the zero-touch folder at %s

To set up new Windows hosts with it, follow the guide.
Learn how: https://fleetdm.com/learn-more-about/windows-zero-touch-package
`, path)
				if !disableOpenFolder {
					open.Start(path) //nolint:errcheck
				}
				return nil
			}
			fmt.Printf(`
Success! You generated fleetd at %s

To add hosts to Fleet, install fleetd.
Learn how: https://fleetdm.com/learn-more-about/enrolling-hosts
`, path)
			if !disableOpenFolder {
				open.Start(filepath.Dir(path)) //nolint:errcheck
			}
			return nil
		},
	}
}

func checkPEMCertificate(path string) error {
	cert, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if p, _ := pem.Decode(cert); p == nil {
		return errors.New("invalid PEM file")
	}
	return nil
}

// isAbsolutePath returns whether a path is absolute.
// It does not make use of filepath.IsAbs to support
// checking Windows paths from Go code running in unix.
func isAbsolutePath(path, pkgType string) bool {
	if pkgType == "msi" {
		return filepath_windows.IsAbs(path)
	}
	return strings.HasPrefix(path, "/") // this is the unix implementation of filepath.IsAbs
}
