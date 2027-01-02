package fleetctl

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/packaging"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/ghodss/yaml"
	zlog "github.com/rs/zerolog/log"
)

// fleetNameLookupTimeout bounds the requests fleetctl package sends before building: fleetctl's API client opts out of the
// default HTTP timeout, and a wrong --fleet-url must not stall the package build.
var fleetNameLookupTimeout = 10 * time.Second

// packageFleet is what the package file name needs about the fleet an enroll secret belongs to: its name, and its ID
// with the other fleets, to tell apart fleets whose names clean up the same.
type packageFleet struct {
	Name   string
	ID     uint
	Others []packaging.Fleet
}

// fleetForPackage finds the fleet that enrollSecret belongs to, asking the server through contexts, the fleetctl config
// contexts logged in to fleetURL. It returns the zero value whenever the fleet can't be found, which never fails the build: Fleet
// Free, a global (Unassigned) secret, a role that can't read enroll secrets (Fleet masks them), no matching context, or
// any error. Only an invalid or expired token prints a note, to errWriter. It gives up at deadline.
func fleetForPackage(contexts []namedContext, fleetURL, enrollSecret string, deadline time.Time, errWriter io.Writer) packageFleet {
	if enrollSecret == "" {
		return packageFleet{}
	}
	listed, unauthenticated := false, false
	for _, cc := range contexts {
		timeout := time.Until(deadline)
		if timeout <= 0 {
			break
		}
		found, err := fleetFromServer(cc.Context, enrollSecret, timeout)
		switch {
		case err == nil && found.Name != "":
			return found
		case err == nil:
			listed = true
			zlog.Debug().Str("context", cc.name).Msg("fleet name lookup: no fleet visible to this user has the enroll secret")
		default:
			unauthenticated = unauthenticated || errors.Is(err, service.ErrUnauthenticated)
			zlog.Debug().Err(err).Str("context", cc.name).Msg("fleet name lookup: list fleets")
		}
	}
	if unauthenticated && !listed {
		fmt.Fprintf(errWriter, "Note: the fleet's name was left out of the package's filename because the API token for %s is invalid or "+
			"expired. To add it, log in with: fleetctl login\n", fleetURL)
	}
	return packageFleet{}
}

type namedContext struct {
	name string
	Context
}

// packageContexts returns the fleetctl config contexts logged in to fleetURL, "default" first, or none on any error.
func packageContexts(configPath, fleetURL string) []namedContext {
	target, ok := normalizeServerURL(fleetURL)
	if !ok {
		return nil
	}
	// Read the config directly: `package` must not create ~/.fleet/config as a side effect.
	b, err := os.ReadFile(configPath)
	if err != nil {
		zlog.Debug().Err(err).Msg("package: read fleetctl config")
		return nil
	}
	var config configFile
	if err := yaml.Unmarshal(b, &config); err != nil {
		zlog.Debug().Err(err).Msg("package: parse fleetctl config")
		return nil
	}

	var contexts []namedContext
	for name, cc := range config.Contexts {
		if address, ok := normalizeServerURL(joinURLPrefix(cc.Address, cc.URLPrefix)); ok && address == target && cc.Token != "" {
			contexts = append(contexts, namedContext{name: name, Context: cc})
		}
	}
	slices.SortFunc(contexts, func(a, b namedContext) int {
		switch {
		case a.name == b.name:
			return 0
		case a.name == "default":
			return -1
		case b.name == "default":
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	return contexts
}

// packageClient returns an API client logged in as the context's user, whose requests give up after timeout.
func packageClient(cc Context, timeout time.Duration) (*service.Client, error) {
	options := []service.ClientOption{service.SetClientErrorWriter(io.Discard)}
	if len(cc.CustomHeaders) > 0 {
		options = append(options, service.WithCustomHeaders(cc.CustomHeaders))
	}
	client, err := service.NewClient(cc.Address, cc.TLSSkipVerify, cc.RootCA, cc.URLPrefix, options...)
	if err != nil {
		return nil, err
	}
	httpClient, ok := client.HTTP.(*http.Client)
	if !ok {
		return nil, errors.New("unexpected HTTP client type")
	}
	httpClient.Timeout = timeout
	// A redirect would send the token or the custom headers on to another server, so it ends these optional reads instead.
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.SetToken(cc.Token)
	return client, nil
}

// fleetFromServer lists the fleets visible to the context's user and returns the one with enrollSecret, or the zero
// value if none has it.
func fleetFromServer(cc Context, enrollSecret string, timeout time.Duration) (packageFleet, error) {
	client, err := packageClient(cc, timeout)
	if err != nil {
		return packageFleet{}, err
	}
	fleets, err := client.ListTeams("")
	if err != nil {
		return packageFleet{}, err
	}
	f := fleetWithSecret(fleets, enrollSecret)
	if f == nil {
		return packageFleet{}, nil
	}
	return newPackageFleet(f, fleets), nil
}

// newPackageFleet returns f as the package file name needs it, among the fleets listed with it.
func newPackageFleet(f *fleet.Team, fleets []fleet.Team) packageFleet {
	match := packageFleet{Name: f.Name, ID: f.ID}
	for _, other := range fleets {
		if other.ID != f.ID {
			match.Others = append(match.Others, packaging.Fleet{ID: other.ID, Name: other.Name})
		}
	}
	return match
}

// fleetWithSecret returns the fleet with enrollSecret, or nil.
func fleetWithSecret(fleets []fleet.Team, enrollSecret string) *fleet.Team {
	for i, f := range fleets {
		if hasSecret(f.Secrets, enrollSecret) {
			return &fleets[i]
		}
	}
	return nil
}

func hasSecret(secrets []*fleet.EnrollSecret, enrollSecret string) bool {
	for _, s := range secrets {
		// Fleet masks the secrets the user can't read, so a masked one never identifies the fleet. Orbit trims the packaged
		// secret when it reads it, and Fleet's lookup ignores trailing spaces on the stored one, as MySQL's PAD SPACE does.
		if s != nil && s.Secret != fleet.MaskedPassword && strings.TrimRight(s.Secret, " ") == strings.TrimSpace(enrollSecret) {
			return true
		}
	}
	return false
}

func joinURLPrefix(address, prefix string) string {
	if prefix = strings.Trim(prefix, "/"); prefix == "" {
		return address
	}
	return strings.TrimRight(address, "/") + "/" + prefix
}

// normalizeServerURL returns rawURL as scheme://host[:port][/path], lowercased, without a default port or a trailing
// slash, so that equivalent spellings of a server URL compare equal. A URL without a scheme is taken as https, since
// --fleet-url's help says "host:port".
func normalizeServerURL(rawURL string) (string, bool) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", false
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" || strings.Contains(host, ":") {
		host = net.JoinHostPort(host, port)
		host = strings.TrimSuffix(host, ":")
	}
	return scheme + "://" + host + strings.TrimRight(u.Path, "/"), true
}
