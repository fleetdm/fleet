package fleetctl

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"

	eefleetctl "github.com/fleetdm/fleet/v4/ee/fleetctl"
	"github.com/fleetdm/fleet/v4/server/contexts/redact"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/version"
	"github.com/urfave/cli/v2"
)

const (
	defaultFileMode = 0o600
)

func fleetSecretValues() []string {
	var vals []string
	for _, kv := range os.Environ() {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, fleet.ServerSecretPrefix) {
			vals = append(vals, v)
		}
	}
	return vals
}

func CreateApp(
	reader io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	exitErrHandler cli.ExitErrHandlerFunc,
) *cli.App {
	app := cli.NewApp()
	app.Name = "fleetctl"
	app.Usage = "CLI for operating Fleet"
	app.Version = version.Version().Version
	app.ExitErrHandler = exitErrHandler
	cli.VersionPrinter = func(c *cli.Context) {
		version.PrintFull()
	}
	app.Reader = reader
	// fleetctl expands FLEET_SECRET_* values client-side for validation, and
	// errors quoting the expanded content would print them (e.g. to CI logs).
	secrets := fleetSecretValues()
	app.Writer = redact.Writer(stdout, secrets)
	app.ErrWriter = redact.Writer(stderr, secrets)
	app.DisableSliceFlagSeparator = true

	app.Commands = []*cli.Command{
		apiCommand(),
		applyCommand(),
		setupCommand(),
		loginCommand(),
		logoutCommand(),
		queryCommand(),
		getCommand(),
		{
			Name:  "config",
			Usage: "Modify Fleet server connection settings",
			Subcommands: []*cli.Command{
				configSetCommand(),
				configGetCommand(),
			},
		},
		convertCommand(),
		goqueryCommand(),
		userCommand(),
		debugCommand(),
		previewCommand(),
		eefleetctl.UpdatesCommand(),
		hostsCommand(),
		vulnerabilityDataStreamCommand(),
		packageCommand(),
		generateCommand(),
		{
			// It's become common for folks to unintentionally install fleetctl when they actually
			// need the Fleet server. This is hopefully a more helpful error message.
			Name:  "prepare",
			Usage: "This is not the binary you're looking for. Please use the fleet server binary for prepare commands.",
			Action: func(c *cli.Context) error {
				return errors.New("This is not the binary you're looking for. Please use the fleet server binary for prepare commands.")
			},
		},
		triggerCommand(),
		mdmCommand(),
		runScriptCommand(),
		gitopsCommand(),
		generateGitopsCommand(),
		newCommand(),
	}
	registerRemovedCommands(app)
	registerRemovedFlags(app)
	return app
}

func RunApp(args []string, clientOpts ...service.ClientOption) (*bytes.Buffer, error) {
	// first arg must be the binary name. Allow tests to omit it.
	args = append([]string{""}, args...)

	w := new(bytes.Buffer)
	app := CreateApp(nil, w, os.Stderr, func(_ *cli.Context, _ error) {})
	StashRawArgs(app, args)
	app.Metadata[clientOptionsKey] = clientOpts
	err := app.Run(args)
	return w, err
}
