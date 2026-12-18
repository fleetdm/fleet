package main

import (
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"time"

	"github.com/briandowns/spinner"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/platform/logging"
	"github.com/fleetdm/fleet/v4/server/shellquote"
	_ "github.com/go-sql-driver/mysql"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel"
	otelsdklog "go.opentelemetry.io/otel/sdk/log"
)

var tracer = otel.Tracer("github.com/fleetdm/fleet/v4/cmd/fleet")

func init() {
	rand.Seed(time.Now().UnixNano())
}

// Launch is the entrypoint that sets up and runs the Fleet commands.
func main() {
	rootCmd := createRootCmd()

	configManager := config.NewManager(rootCmd)

	rootCmd.AddCommand(createVulnProcessingCmd(configManager))
	rootCmd.AddCommand(createPrepareCmd(configManager))
	rootCmd.AddCommand(createServeCmd(configManager))
	rootCmd.AddCommand(createConfigDumpCmd(configManager))
	rootCmd.AddCommand(createVersionCmd(configManager))

	// See if the program is being piped data on stdin.
	fi, err := os.Stdin.Stat()
	if err != nil {
		initFatal(err, "getting stdin stats")
	}
	if fi.Mode()&os.ModeNamedPipe != 0 {
		_, _ = fmt.Fprintln(os.Stderr, "Reading additional arguments from stdin...")
		// See charsets at https://godoc.org/github.com/briandowns/spinner#pkg-variables
		s := spinner.New(spinner.CharSets[24], 200*time.Millisecond)
		s.Writer = os.Stderr
		s.Start()

		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			initFatal(err, "reading from stdin")
		}

		// Split the string into arguments like a shell would.
		extraArgs, err := shellquote.Split(string(data))
		if err != nil {
			initFatal(err, "splitting arguments from stdin")
		}

		// Add the new args to the existing args
		os.Args = append(os.Args, extraArgs...)

		s.Stop()
	}

	if err := rootCmd.Execute(); err != nil {
		initFatal(err, "running root command")
	}
}

// initFatal prints an error message and exits with a non-zero status.
//
// It is declared as a var so tests can override the behavior without
// terminating the test binary via os.Exit.
var initFatal = func(err error, message string) {
	fmt.Printf("Failed to start: %s: %v\n", message, err)
	os.Exit(1)
}

func createRootCmd() *cobra.Command {
	// rootCmd represents the base command when called without any subcommands
	rootCmd := &cobra.Command{
		Use:   "fleet",
		Short: "osquery management and orchestration",
		Long: `Fleet server (https://fleetdm.com)

Configurable Options:

Options may be supplied in a yaml configuration file or via environment
variables. You only need to define the configuration values for which you
wish to override the default value.
`,
	}

	rootCmd.PersistentFlags().StringP("config", "c", "", "Path to a configuration file")

	return rootCmd
}

// devServerPrivateKey is used by --dev when no key is configured, so prepare db
// and serve encrypt and decrypt with the same key.
const devServerPrivateKey = "insecure-dev-private-key-0000000"

func applyDevFlags(cfg *config.FleetConfig) {
	// set database and object storage configs to work with local docker-compose setup if a given value is missing
	setIfEmpty := func(target *string, value string) {
		if *target == "" {
			*target = value
		}
	}

	// We don't set defaults for database and username here because there are already defaults in config.go
	// that match our default dev setup.
	setIfEmpty(&cfg.Mysql.Password, "insecure")
	if cfg.Server.PrivateKeySecretArn == "" {
		setIfEmpty(&cfg.Server.PrivateKey, devServerPrivateKey)
	}

	if useS3DevConfig() {
		setIfEmpty(&cfg.S3.CarvesBucket, "carves-dev")
		setIfEmpty(&cfg.S3.CarvesRegion, "localhost")
		setIfEmpty(&cfg.S3.CarvesPrefix, "dev-prefix")
		setIfEmpty(&cfg.S3.CarvesEndpointURL, "http://localhost:9000")
		setIfEmpty(&cfg.S3.CarvesAccessKeyID, "locals3")
		setIfEmpty(&cfg.S3.CarvesSecretAccessKey, "locals3")
		if cfg.S3.CarvesAccessKeyID == "locals3" && cfg.S3.CarvesSecretAccessKey == "locals3" {
			// can't rely on zero values
			cfg.S3.CarvesDisableSSL = true
			cfg.S3.CarvesForceS3PathStyle = true
		}

		setIfEmpty(&cfg.S3.SoftwareInstallersBucket, "software-installers-dev")
		setIfEmpty(&cfg.S3.SoftwareInstallersRegion, "localhost")
		setIfEmpty(&cfg.S3.SoftwareInstallersPrefix, "dev-prefix")
		setIfEmpty(&cfg.S3.SoftwareInstallersEndpointURL, "http://localhost:9000")
		setIfEmpty(&cfg.S3.SoftwareInstallersAccessKeyID, "locals3")
		setIfEmpty(&cfg.S3.SoftwareInstallersSecretAccessKey, "locals3")
		if cfg.S3.SoftwareInstallersAccessKeyID == "locals3" && cfg.S3.SoftwareInstallersSecretAccessKey == "locals3" {
			// can't rely on zero values
			cfg.S3.SoftwareInstallersDisableSSL = true
			cfg.S3.SoftwareInstallersForceS3PathStyle = true
		}
	}
}

// initLogger creates a *slog.Logger with the appropriate handler based on the
// Fleet configuration (JSON format, debug level, tracing, OTEL logs).
func initLogger(cfg config.FleetConfig, loggerProvider *otelsdklog.LoggerProvider) *slog.Logger {
	return logging.NewSlogLogger(logging.Options{
		JSON:            cfg.Logging.JSON,
		Debug:           cfg.Logging.Debug,
		TracingEnabled:  cfg.Logging.TracingEnabled,
		OtelLogsEnabled: cfg.Logging.OtelLogsEnabled,
		LoggerProvider:  loggerProvider,
	})
}
