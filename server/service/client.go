package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"
	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v2"

	"github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/pkg/markdown"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/pkg/spec"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/version"
	kithttp "github.com/go-kit/kit/transport/http"
)

const batchSize = 100

var (
	clientVersion = version.Version().Version
	// clientUserAgent tells Fleet that the client is fleetctl 5 or later. Fleet refuses the version check of fleetctl 4, which sends
	// Go's default User-Agent.
	clientUserAgent = "fleetctl/" + clientVersion
)

// Client is used to consume Fleet APIs from Go code
type Client struct {
	*baseClient
	addr          string
	token         string
	customHeaders map[string]string

	outputWriter       io.Writer
	errWriter          io.Writer
	seenLicenseExpired bool
}

type ClientOption func(*Client) error

func NewClient(addr string, insecureSkipVerify bool, rootCA, urlPrefix string, options ...ClientOption) (*Client, error) {
	// TODO #265 refactor all optional parameters to functional options
	// API breaking change, needs a major version release
	baseClient, err := newBaseClient(addr, insecureSkipVerify, rootCA, urlPrefix, nil, fleet.CapabilityMap{}, nil)
	if err != nil {
		return nil, err
	}

	client := &Client{
		baseClient: baseClient,
		addr:       addr,
	}

	for _, option := range options {
		err := option(client)
		if err != nil {
			return nil, err
		}
	}

	if client.errWriter == nil {
		client.errWriter = os.Stderr
	}

	return client, nil
}

func EnableClientDebug() ClientOption {
	return func(c *Client) error {
		httpClient, ok := c.HTTP.(*http.Client)
		if !ok {
			return errors.New("client is not *http.Client")
		}
		var writer io.Writer = os.Stderr
		if c.errWriter != nil {
			writer = c.errWriter
		}
		httpClient.Transport = &logRoundTripper{roundtripper: httpClient.Transport, writer: writer}

		return nil
	}
}

func SetClientOutputWriter(w io.Writer) ClientOption {
	return func(c *Client) error {
		c.outputWriter = w
		return nil
	}
}

func SetClientErrorWriter(w io.Writer) ClientOption {
	return func(c *Client) error {
		c.errWriter = w
		return nil
	}
}

// WithCustomHeaders sets custom headers to be sent with every request made
// with the client.
func WithCustomHeaders(headers map[string]string) ClientOption {
	return func(c *Client) error {
		// clone the map to prevent any changes in the original affecting the client
		m := make(map[string]string, len(headers))
		for k, v := range headers {
			m[k] = v
		}
		c.customHeaders = m
		return nil
	}
}

// WithDialContext makes the client open its connections with dial.
func WithDialContext(dial func(ctx context.Context, network, addr string) (net.Conn, error)) ClientOption {
	return func(c *Client) error {
		httpClient, ok := c.HTTP.(*http.Client)
		if !ok {
			return errors.New("client is not *http.Client")
		}
		transport, ok := httpClient.Transport.(*http.Transport)
		if !ok {
			return errors.New("client transport is not *http.Transport")
		}
		transport.DialContext = dial
		// With a proxy set in the environment, dial would be asked for the proxy instead of the server.
		transport.Proxy = nil
		return nil
	}
}

func (c *Client) doContextWithBodyAndHeaders(ctx context.Context, verb, path, rawQuery string, bodyBytes []byte, headers map[string]string) (*http.Response, error) {
	requestURL, err := c.RequestURL(path, rawQuery)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building request URL")
	}
	request, err := http.NewRequestWithContext(
		ctx,
		verb,
		requestURL,
		bytes.NewBuffer(bodyBytes),
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "creating request object")
	}

	// Set before the custom headers, so that a User-Agent among them wins.
	request.Header.Set("User-Agent", clientUserAgent)
	// set the custom headers first, they should not override the actual headers
	// we set explicitly.
	for k, v := range c.customHeaders {
		request.Header.Set(k, v)
	}
	// Set after the custom headers, so that they can't override it.
	request.Header.Set(fleet.HeaderClientVersion, clientVersion)
	for k, v := range headers {
		request.Header.Set(k, v)
	}

	resp, err := c.HTTP.Do(request)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "do request")
	}

	if !c.seenLicenseExpired && resp.Header.Get(fleet.HeaderLicenseKey) == fleet.HeaderLicenseValueExpired {
		fleet.WriteExpiredLicenseBanner(c.errWriter)
		c.seenLicenseExpired = true
	}

	return resp, nil
}

func (c *Client) doContextWithHeaders(ctx context.Context, verb, path, rawQuery string, params interface{}, headers map[string]string) (*http.Response, error) {
	var bodyBytes []byte
	var err error
	if params != nil {
		switch p := params.(type) {
		case *bytes.Buffer:
			bodyBytes = p.Bytes()
		case []byte:
			bodyBytes = p
		default:
			bodyBytes, err = json.Marshal(params)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "marshaling json")
			}
			if rules := endpointer.ExtractAliasRules(params); len(rules) > 0 {
				bodyBytes, err = endpointer.RewriteOldToNewKeys(bodyBytes, rules)
				if err != nil {
					return nil, ctxerr.Wrap(ctx, err, "rewriting deprecated keys")
				}
			}
		}
	}
	return c.doContextWithBodyAndHeaders(ctx, verb, path, rawQuery, bodyBytes, headers)
}

func (c *Client) Do(verb, path, rawQuery string, params interface{}) (*http.Response, error) {
	return c.DoContext(context.Background(), verb, path, rawQuery, params)
}

func (c *Client) DoContext(ctx context.Context, verb, path, rawQuery string, params interface{}) (*http.Response, error) {
	headers := map[string]string{
		"Content-type": "application/json",
		"Accept":       "application/json",
	}

	return c.doContextWithHeaders(ctx, verb, path, rawQuery, params, headers)
}

func (c *Client) AuthenticatedDo(verb, path, rawQuery string, params interface{}) (*http.Response, error) {
	if c.token == "" {
		return nil, errors.New("authentication token is empty")
	}

	headers := map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": fmt.Sprintf("Bearer %s", c.token),
	}

	return c.doContextWithHeaders(context.Background(), verb, path, rawQuery, params, headers)
}

func (c *Client) AuthenticatedDoCustomHeaders(verb, path, rawQuery string, params interface{}, customHeaders map[string]string) (*http.Response, error) {
	if c.token == "" {
		return nil, errors.New("authentication token is empty")
	}

	headers := map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"Authorization": fmt.Sprintf("Bearer %s", c.token),
	}

	for key, value := range customHeaders {
		headers[key] = value
	}

	return c.doContextWithHeaders(context.Background(), verb, path, rawQuery, params, headers)
}

func (c *Client) SetToken(t string) {
	c.token = t
}

// http.RoundTripper that will log debug information about the request and
// response, including paths, timing, and body.
//
// Inspired by https://stackoverflow.com/a/39528716/491710 and
// github.com/motemen/go-loghttp
type logRoundTripper struct {
	roundtripper http.RoundTripper
	writer       io.Writer
}

// RoundTrip implements http.RoundTripper
func (l *logRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if l.writer == nil {
		l.writer = os.Stderr
	}
	// Log request
	fmt.Fprintf(l.writer, "%s %s\n", req.Method, req.URL)
	reqBody, err := req.GetBody()
	if err != nil {
		fmt.Fprintf(l.writer, "GetBody error: %v\n", err)
	} else {
		defer reqBody.Close()
		buf := &bytes.Buffer{}
		_, _ = io.Copy(buf, reqBody)
		if utf8.Valid(buf.Bytes()) {
			fmt.Fprintf(l.writer, "[body length: %d bytes]\n", buf.Len())
			if _, err := io.Copy(l.writer, buf); err != nil {
				fmt.Fprintf(l.writer, "Copy body error: %v\n", err)
			}
		} else {
			fmt.Fprintf(l.writer, "[binary output suppressed: %d bytes]\n", buf.Len())
		}
	}
	fmt.Fprintf(l.writer, "\n")

	// Perform request using underlying roundtripper
	start := time.Now()
	res, err := l.roundtripper.RoundTrip(req)
	if err != nil {
		fmt.Fprintf(l.writer, "RoundTrip error: %v", err)
		return nil, err
	}

	// Log response
	took := time.Since(start).Truncate(time.Millisecond)
	fmt.Fprintf(l.writer, "%s %s %s (%s)\n", res.Request.Method, res.Request.URL, res.Status, took)

	resBody := &bytes.Buffer{}
	if _, err := io.Copy(resBody, res.Body); err != nil {
		return nil, fmt.Errorf("response buffer copy: %w", err)
	}
	res.Body = io.NopCloser(resBody)

	// Only print text output, don't flood the terminal with binary content
	if utf8.Valid(resBody.Bytes()) {
		fmt.Fprintf(l.writer, "[body length: %d bytes]\n", resBody.Len())
		fmt.Fprint(l.writer, resBody.String())
	} else {
		fmt.Fprintf(l.writer, "[binary output suppressed: %d bytes]\n", resBody.Len())
	}

	return res, nil
}

func (c *Client) authenticatedRequestWithQuery(params interface{}, verb string, path string, responseDest interface{}, query string) error {
	start := time.Now()
	response, err := c.AuthenticatedDo(verb, path, query, params)
	if err != nil {
		return fmt.Errorf("%s %s: %w (API time: %s)", verb, path, err, time.Since(start).Truncate(time.Millisecond))
	}
	if err := c.ParseResponse(verb, path, response, responseDest); err != nil {
		// ParseResponse already adds verb and path to the err.
		return fmt.Errorf("%w (API time: %s)", err, time.Since(start).Truncate(time.Millisecond))
	}
	return nil
}

func (c *Client) authenticatedRequest(params interface{}, verb string, path string, responseDest interface{}) error {
	return c.authenticatedRequestWithQuery(params, verb, path, responseDest, "")
}

func (c *Client) CheckAnyMDMEnabled() error {
	return c.runAppConfigChecks(func(ac *fleet.EnrichedAppConfig) error {
		if !ac.MDM.EnabledAndConfigured && !ac.MDM.WindowsEnabledAndConfigured && !ac.MDM.AndroidEnabledAndConfigured {
			return errors.New(fleet.MDMNotConfiguredMessage)
		}
		return nil
	})
}

func (c *Client) CheckAppleMDMEnabled() error {
	return c.runAppConfigChecks(func(ac *fleet.EnrichedAppConfig) error {
		if !ac.MDM.EnabledAndConfigured {
			return errors.New(fleet.AppleMDMNotConfiguredMessage)
		}
		return nil
	})
}

func (c *Client) CheckPremiumMDMEnabled() error {
	return c.runAppConfigChecks(func(ac *fleet.EnrichedAppConfig) error {
		if ac.License == nil || !ac.License.IsPremium() {
			return errors.New("missing or invalid license")
		}
		if !ac.MDM.EnabledAndConfigured {
			return errors.New(fleet.AppleMDMNotConfiguredMessage)
		}
		return nil
	})
}

func (c *Client) runAppConfigChecks(fn func(ac *fleet.EnrichedAppConfig) error) error {
	appCfg, err := c.GetAppConfig()
	if err != nil {
		var sce kithttp.StatusCoder
		if errors.As(err, &sce) && sce.StatusCode() == http.StatusForbidden {
			// do not return an error, user may not have permission to read app
			// config (e.g. gitops) and those appconfig checks are just convenience
			// to avoid the round-trip with potentially large payload to the server.
			// Those will still be validated with the actual API call.
			return nil
		}
		return err
	}
	return fn(appCfg)
}

// getProfilesContents takes file paths and creates a slice of profile payloads
// ready to batch-apply.
func getProfilesContents(baseDir string, macProfiles, windowsProfiles, androidProfiles []fleet.MDMProfileSpec, expandEnv bool) ([]fleet.MDMProfileBatchPayload, error) {
	// map to check for duplicate names across all profiles
	extByName := make(map[string]string, len(macProfiles))
	result := make([]fleet.MDMProfileBatchPayload, 0, len(macProfiles))

	// iterate over the profiles for each platform
	for platform, profiles := range map[string][]fleet.MDMProfileSpec{
		"macos":   macProfiles,
		"windows": windowsProfiles,
		"android": androidProfiles,
	} {
		for _, profile := range profiles {
			filePath := resolveApplyRelativePath(baseDir, profile.Path)
			fileContents, err := os.ReadFile(filePath)
			if err != nil {
				return nil, fmt.Errorf("applying custom settings: %w", err)
			}

			ext := filepath.Ext(filePath)
			// by default, use the file name (for macOS mobileconfig profiles, we'll switch to
			// their PayloadDisplayName when we parse the profile below)
			name := strings.TrimSuffix(filepath.Base(filePath), ext)
			// for validation errors, we want to include the platform and file name in the error message
			settingsKey := platform + "_settings"
			if platform == "macos" {
				settingsKey = "apple_settings"
			}
			prefixErrMsg := fmt.Sprintf("Couldn't edit %s.configuration_profiles (%s%s)", settingsKey, name, ext)

			if platform == "macos" && (ext == ".mobileconfig" || ext == ".xml") {
				// Parse and check for signed mobile configs before expanding.
				mc := mobileconfig.Mobileconfig(fileContents)
				if mc.IsSignedProfile() {
					return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Configuration profiles can't be signed. Fleet will sign the profile for you. Learn more: https://fleetdm.com/learn-more-about/unsigning-configuration-profiles")
				}
			}

			if expandEnv {
				// Secrets are handled earlier in the flow when config files are initially read
				fileContents, err = spec.ExpandEnvBytesIgnoreSecrets(fileContents)
				if err != nil {
					return nil, fmt.Errorf("expanding environment on file %q: %w", profile.Path, err)
				}
			}

			// validate macOS profiles
			if platform == "macos" {
				switch ext {
				case ".mobileconfig", ".xml": // allowing .xml for backwards compatibility
					// For validation, we need to expand FLEET_SECRET_ variables in <data> tags so the XML parser
					// can properly validate the profile structure. However, we must be careful not to expose
					// secrets in the profile name.
					containsSecrets := len(fleet.ContainsPrefixVars(string(fileContents), fleet.ServerSecretPrefix)) > 0

					if containsSecrets {
						// If profile contains secrets, check for secrets in PayloadDisplayName first
						if err := fleet.ValidateNoSecretsInProfileName(fileContents); err != nil {
							return nil, fmt.Errorf("%s: %w", prefixErrMsg, err)
						}

						// Expand secrets for validation
						validationContents, expandErr := spec.ExpandEnvBytesIncludingSecrets(fileContents)
						if expandErr != nil {
							return nil, fmt.Errorf("%s: expanding secrets for validation: %w", prefixErrMsg, expandErr)
						}

						// Validate the profile structure with expanded secrets
						mcExpanded, validationErr := fleet.NewMDMAppleConfigProfile(validationContents, nil)
						if validationErr != nil {
							errForMsg := errors.Unwrap(validationErr)
							if errForMsg == nil {
								errForMsg = validationErr
							}
							return nil, fmt.Errorf("%s: %w", prefixErrMsg, errForMsg)
						}

						name = strings.TrimSpace(mcExpanded.Name)
					} else {
						// No secrets, parse normally
						mc, err := fleet.NewMDMAppleConfigProfile(fileContents, nil)
						if err != nil {
							errForMsg := errors.Unwrap(err)
							if errForMsg == nil {
								errForMsg = err
							}
							return nil, fmt.Errorf("%s: %w", prefixErrMsg, errForMsg)
						}
						name = strings.TrimSpace(mc.Name)
					}
				case ".json":
					if mdm.GetRawProfilePlatform(fileContents) != "darwin" {
						return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Declaration profiles should include valid JSON.")
					}
				default:
					return nil, fmt.Errorf("%s: %s", prefixErrMsg, "macOS configuration profiles must be .mobileconfig or .json files.")
				}
			}

			if platform == "android" {
				switch ext {
				case ".json":
					if mdm.GetRawProfilePlatform(fileContents) != "android" {
						return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Android profiles should include valid JSON.")
					}
				default:
					return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Android configuration profiles must be .json files.")
				}
			}

			// validate windows profiles
			if platform == "windows" {
				switch ext {
				case ".xml":
					if mdm.GetRawProfilePlatform(fileContents) != "windows" {
						return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Windows configuration profiles can only have <Replace> or <Add> top level elements")
					}
				default:
					return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Windows configuration profiles must be .xml files.")
				}
			}

			// an explicit name replaces the derived one, for every type; the
			// server stores it trimmed, so match that here
			if profile.Name != "" {
				name = strings.TrimSpace(profile.Name)
				if name == "" {
					return nil, fmt.Errorf("%s: %s", prefixErrMsg, "Profile name can't be empty.")
				}
			}

			// check for duplicate names across all profiles
			if _, isDuplicate := extByName[name]; isDuplicate {
				return nil, errors.New(fmtDuplicateNameErrMsg(name))
			}
			extByName[name] = ext

			var activationContents []byte
			if profile.Activation != "" {
				if platform != "macos" || ext != ".json" {
					return nil, fmt.Errorf("%s: %s", prefixErrMsg,
						"activation is only supported for declaration (DDM) profiles.")
				}
				activationContents, err = os.ReadFile(resolveApplyRelativePath(baseDir, profile.Activation))
				if err != nil {
					return nil, fmt.Errorf("%s: reading activation: %w", prefixErrMsg, err)
				}
			}

			// Mirrors validateProfileDeployFlags so the error names the file;
			// the server still enforces these and the license.
			if profile.SelfService && (platform != "macos" || ext == ".json") {
				return nil, fmt.Errorf("%s: %s", prefixErrMsg, SelfServiceUnsupportedProfileErrorMsg)
			}
			if profile.SelfService && profile.Hidden {
				return nil, fmt.Errorf("%s: %s", prefixErrMsg, "hidden requires self_service to be false.")
			}

			result = append(result, fleet.MDMProfileBatchPayload{
				Name:             name,
				Description:      profile.Description,
				Contents:         fileContents,
				Labels:           profile.Labels,
				LabelsIncludeAll: profile.LabelsIncludeAll,
				LabelsIncludeAny: profile.LabelsIncludeAny,
				LabelsExcludeAny: profile.LabelsExcludeAny,
				Activation:       activationContents,
				SelfService:      profile.SelfService,
				Hidden:           profile.Hidden,
			})

		}
	}
	return result, nil
}

// getAssetsContents reads and env-expands the Apple DDM asset files referenced
// by the given specs, returning them as batch payloads. As with profiles,
// FLEET_SECRET_ variables are left for the server to expand.
func getAssetsContents(baseDir string, assets []fleet.MDMProfileSpec, expandEnv bool) ([]fleet.MDMAppleDDMAssetBatchPayload, error) {
	result := make([]fleet.MDMAppleDDMAssetBatchPayload, 0, len(assets))
	seenNames := make(map[string]struct{}, len(assets))
	for _, asset := range assets {
		filePath := resolveApplyRelativePath(baseDir, asset.Path)
		fileContents, err := os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("applying assets: %w", err)
		}
		if expandEnv {
			fileContents, err = spec.ExpandEnvBytesIgnoreSecrets(fileContents)
			if err != nil {
				return nil, fmt.Errorf("expanding environment on file %q: %w", asset.Path, err)
			}
		}
		name := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
		if _, isDuplicate := seenNames[name]; isDuplicate {
			return nil, errors.New(fmtDuplicateNameErrMsg(name))
		}
		seenNames[name] = struct{}{}
		result = append(result, fleet.MDMAppleDDMAssetBatchPayload{Name: name, Contents: fileContents})
	}
	return result, nil
}

// fileContent is used to store the name of a file and its content.
type fileContent struct {
	Filename string
	Content  []byte
}

type errConflictingSoftwareSetupExperienceDeclarations struct {
	URL string
}

func (e errConflictingSoftwareSetupExperienceDeclarations) Error() string {
	return fmt.Sprintf("Couldn't edit software (%s). Setup experience may only be specified directly on software or within setup_experience, but not both. See https://fleetdm.com/learn-more-about/yaml-software-setup-experience.", e.URL)
}

var errConflictingVPPSetupExperienceDeclarations = errors.New("Couldn't edit app store apps. Setup experience may only be specified directly on software or within setup_experience, but not both. See https://fleetdm.com/learn-more-about/yaml-software-setup-experience.")

// TODO: as confirmed by Noah and Marko on Slack:
//
//	> from Noah: "We want to support existing features w/ fleetctl apply for
//	> backwards compatibility GitOps but we don’t need to add new features."
//
// We should deprecate ApplyGroup and use it only for `fleetctl apply` (and
// its current minimal use in `preview`), and have a distinct implementation
// that is `gitops`-only, because both uses have subtle differences in
// behaviour that make it hard to reuse a single implementation (e.g. a missing
// key in gitops means "remove what is absent" while in apply it means "leave
// as-is").
//
// For now I'm just passing a "gitops" bool for a quick fix, but we should
// properly plan that separation and refactor so that gitops can be
// significantly cleaned up and simplified going forward.

func numberWithPluralization(n int, singular string, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

const (
	dryRunAppliedFormat     = "[+] would've applied %s\n"
	appliedFormat           = "[+] applied %s\n"
	applyingTeamFormat      = "[+] applying %s for fleet %s\n"
	appliedTeamFormat       = "[+] applied %s for fleet %s\n"
	dryRunAppliedTeamFormat = "[+] would've applied %s for fleet %s\n"
)

// ApplyGroup applies the given spec group to Fleet.
func (c *Client) ApplyGroup(
	ctx context.Context,
	viaGitOps bool, // TODO: should we fail if this gets called for CAs outside of gitops?
	specs *spec.Group,
	baseDir string,
	logf func(format string, args ...interface{}),
	appconfig *fleet.EnrichedAppConfig,
	opts fleet.ApplyClientSpecOptions,
	teamsSoftwareInstallers map[string][]fleet.SoftwarePackageResponse,
	teamsVPPApps map[string][]fleet.VPPAppResponse,
	teamsScripts map[string][]fleet.ScriptResponse,
	filename *string,
	afterTeamApply func(teamIDsByName map[string]uint) error,
) (map[string]uint, map[string][]fleet.SoftwarePackageResponse, map[string][]fleet.VPPAppResponse, map[string][]fleet.ScriptResponse, error) {
	logfn := func(format string, args ...interface{}) {
		if logf != nil {
			logf(format, args...)
		}
	}

	if err := checkRemovedSpecKeys(specs); err != nil {
		return nil, nil, nil, nil, err
	}

	// fleetctl gitops passes the config it read at the start of the run.
	checkConfig := &lazyAppConfig{client: c, config: appconfig, loaded: appconfig != nil || viaGitOps}
	if err := checkMDMRequirements(specs, checkConfig.get); err != nil {
		return nil, nil, nil, nil, err
	}

	if len(specs.Queries) > 0 {
		if opts.DryRun {
			logfn("[!] ignoring reports, dry run mode only supported for 'config' and 'fleet' specs\n")
		} else {
			if err := c.ApplyQueries(specs.Queries); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying reports: %w", err)
			}
			logfn(appliedFormat, numberWithPluralization(len(specs.Queries), "report", "reports"))
		}
	}

	if len(specs.Labels) > 0 {
		if opts.DryRun {
			logfn("[!] ignoring labels, dry run mode only supported for 'config' and 'fleet' specs\n")
		} else {
			for _, label := range specs.Labels {
				if label.LabelType == fleet.LabelTypeBuiltIn {
					return nil, nil, nil, nil, errors.New("Cannot import built-in labels. Please remove labels with a label_type of builtin and try again.")
				}
			}
			if err := c.ApplyLabels(specs.Labels, nil, nil); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying labels: %w", err)
			}
			logfn(appliedFormat, numberWithPluralization(len(specs.Labels), "label", "labels"))
		}
	}

	// The endpoint is Premium only.
	if specs.MicrosoftGraphCredentials != nil && appconfig != nil && appconfig.License != nil && appconfig.License.IsPremium() {
		if err := c.ApplyMicrosoftGraphCredentials(*specs.MicrosoftGraphCredentials, opts.ApplySpecOptions.DryRun); err != nil {
			// The server answers 402, which ParseResponse converts to client.ErrMissingLicense.
			if errors.Is(err, client.ErrMissingLicense) && viaGitOps && filename != nil {
				return nil, nil, nil, nil, fmt.Errorf("Couldn't edit \"%s\" at \"microsoft_graph_credentials\": Missing or invalid license. Microsoft Graph credentials are available in Fleet Premium only.", *filename)
			}
			return nil, nil, nil, nil, fmt.Errorf("applying microsoft graph credentials: %w", err)
		}
	}

	if specs.CertificateAuthorities != nil {
		// In GitOps, skip deletes here. CA deletions are deferred to a post-op so that team configs
		// can clean up certificate templates (which have FK references to CAs) first. A dry run
		// applies nothing and has no post-op, so it asks for every delete, to list them.
		skipDeletes := viaGitOps && !opts.DryRun
		if err := c.ApplyCertificateAuthoritiesSpec(*specs.CertificateAuthorities, opts.ApplySpecOptions, fleet.BatchApplyCertificateAuthoritiesOpts{SkipDeletes: skipDeletes}, logfn); err != nil {
			// only do this custom message for gitops as we reference the applying filename which only makes sense in gitops
			if err.Error() == "missing or invalid license" && viaGitOps && filename != nil {
				return nil, nil, nil, nil, fmt.Errorf("Couldn't edit \"%s\" at \"certificate_authorities\": Missing or invalid license. Certificate authorities are available in Fleet Premium only.", *filename)
			}
			return nil, nil, nil, nil, fmt.Errorf("applying certificate authorities: %w", err)
		}
		if opts.DryRun {
			logfn("[+] would've applied certificate authorities\n")
		} else {
			logfn("[+] applied certificate authorities\n")
		}
	}

	if specs.AppConfig != nil {
		windowsCustomSettings, err := extractAppCfgWindowsCustomSettings(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		macosCustomSettings, err := extractAppCfgMacOSCustomSettings(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		androidCustomSettings, err := extractAppCfgAndroidCustomSettings(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if err := validateProfileSpecs(macosCustomSettings, windowsCustomSettings, androidCustomSettings); err != nil {
			return nil, nil, nil, nil, err
		}
		scripts, err := extractAppCfgScripts(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		macosSetup, err := extractAppCfgMacOSSetup(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, err
		}

		if macosSetup != nil {
			// Check the setup assistant file before deleting anything.
			var setupAssistant []byte
			if macosSetup.MacOSSetupAssistant.Value != "" {
				content, err := c.validateMacOSSetupAssistant(resolveApplyRelativePath(baseDir, macosSetup.MacOSSetupAssistant.Value))
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("validating apple setup assistant: %w", err)
				}
				setupAssistant = content
			}
			switch {
			case macosSetup.BootstrapPackage.Value != "":
				pkg, err := c.ValidateBootstrapPackageFromURL(macosSetup.BootstrapPackage.Value)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("verifying bootstrap package: %w", err)
				}
				if err := c.UploadBootstrapPackageIfNeeded(pkg, uint(0), opts.DryRun); err != nil {
					return nil, nil, nil, nil, fmt.Errorf("uploading bootstrap package: %w", err)
				}
			case macosSetup.BootstrapPackage.Valid: // explicitly empty
				allowed, err := checkConfig.canDeleteSetupItems()
				if err != nil {
					return nil, nil, nil, nil, err
				}
				if allowed {
					if err := c.DeleteBootstrapPackageIfNeeded(uint(0), opts.DryRun); err != nil {
						return nil, nil, nil, nil, err
					}
				}
			}
			switch {
			case setupAssistant != nil:
				if !opts.DryRun {
					if err := c.uploadMacOSSetupAssistant(setupAssistant, nil, filepath.Base(macosSetup.MacOSSetupAssistant.Value)); err != nil {
						return nil, nil, nil, nil, fmt.Errorf("uploading apple setup assistant: %w", err)
					}
				}
			case macosSetup.MacOSSetupAssistant.Valid && !opts.DryRun: // explicitly empty
				allowed, err := checkConfig.canDeleteSetupItems()
				if err != nil {
					return nil, nil, nil, nil, err
				}
				if allowed {
					if err := c.deleteMacOSSetupAssistant(nil); err != nil {
						return nil, nil, nil, nil, fmt.Errorf("deleting macOS enrollment profile: %w", err)
					}
				}
			}
		}
		if scripts != nil {
			scriptPayloads := make([]fleet.ScriptPayload, len(scripts))
			for i, f := range scripts {
				b, err := os.ReadFile(f)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying scripts for unassigned hosts: %w", err)
				}
				scriptPayloads[i] = fleet.ScriptPayload{
					ScriptContents: b,
					Name:           filepath.Base(f),
				}
			}
			noTeamScripts, err := c.ApplyNoTeamScripts(scriptPayloads, opts.ApplySpecOptions)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying scripts for unassigned hosts: %w", err)
			}
			teamsScripts[fleet.DisplayNameNoTeam] = noTeamScripts

			if opts.DryRun {
				logfn(dryRunAppliedFormat, numberWithPluralization(len(scriptPayloads), "script", "scripts"))
			} else {
				logfn(appliedFormat, numberWithPluralization(len(noTeamScripts), "script", "scripts"))
			}
		}

		rules, err := extractAppCfgYaraRules(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("applying yara rules: %w", err)
		}
		if rules != nil {
			rulePayloads := make([]fleet.YaraRule, len(rules))
			for i, f := range rules {
				path := resolveApplyRelativePath(baseDir, f.Path)
				b, err := os.ReadFile(path)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying yara rules: %w", err)
				}
				rulePayloads[i] = fleet.YaraRule{
					Contents: string(b),
					Name:     filepath.Base(f.Path),
				}
			}
			specs.AppConfig.(map[string]interface{})["yara_rules"] = rulePayloads
		}

		// GitOps `exceptions` remain UI-only for now; strip them defense-in-depth
		// in case the parse-time reject in pkg/spec is bypassed. The other
		// `gitops` sub-keys (`gitops_mode_enabled`, `repository_url`) are
		// settable via YAML and flow through to ModifyAppConfig.
		if gitopsBlock, ok := specs.AppConfig.(map[string]any)["gitops"].(map[string]any); ok {
			delete(gitopsBlock, "exceptions")
		}

		appConfigPayload, err := withoutGitOpsOnlyKeys(specs.AppConfig)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("applying fleet config: %w", err)
		}
		if err := c.ApplyAppConfig(appConfigPayload, opts.ApplySpecOptions); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("applying fleet config: %w", err)
		}
		if opts.DryRun {
			logfn("[+] would've applied fleet config\n")
		} else {
			logfn("[+] applied fleet config\n")
		}

		// We apply profiles after the main AppConfig org_settings because profiles may
		// contain Fleet variables that are set in org_settings, such as $FLEET_VAR_DIGICERT_PASSWORD_My_CA
		//
		// if there is no custom setting but the windows and mac settings are
		// non-nil, this means that we want to clear the existing custom settings,
		// so we still go on with calling the batch-apply endpoint.
		//
		// TODO(mna): shouldn't that be an || instead of && ? I.e. if there are no
		// custom settings but windows is present and empty (but mac is absent),
		// shouldn't that clear the windows ones?
		// Apply DDM assets before profiles/declarations so a declaration in the
		// same GitOps run can reference an asset uploaded alongside it. Assets
		// require premium and turned-on MDM (the batch endpoint rejects the call
		// otherwise), so skip it when either is missing. A non-nil spec means
		// apple_settings is managed, so reconcile even when the asset set is empty
		// (that clears any existing assets).
		if macosAssets := extractAppCfgMacOSAssets(specs.AppConfig); macosAssets != nil &&
			appconfig != nil && appconfig.License.IsPremium() && appconfig.MDM.EnabledAndConfigured {
			assetContents, err := getAssetsContents(baseDir, macosAssets, opts.ExpandEnvConfigProfiles)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			if err := c.applyDDMAssets("", assetContents, opts.ApplySpecOptions); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying assets: %w", err)
			}
			if opts.DryRun {
				logfn("[+] would've applied DDM assets\n")
			} else {
				logfn("[+] applied DDM assets\n")
			}
		}

		if (windowsCustomSettings != nil || macosCustomSettings != nil || androidCustomSettings != nil) || len(windowsCustomSettings)+len(macosCustomSettings)+len(androidCustomSettings) > 0 {
			fileContents, err := getProfilesContents(baseDir, macosCustomSettings, windowsCustomSettings, androidCustomSettings, opts.ExpandEnvConfigProfiles)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			// Figure out if MDM should be enabled.
			assumeEnabled := false
			assumptions := &fleet.TeamSpecsDryRunAssumptions{}
			// This cast is safe because we've already checked AppConfig when extracting custom settings
			mdmConfigMap, ok := specs.AppConfig.(map[string]interface{})["mdm"].(map[string]interface{})
			if ok {
				mdmEnabled, ok := mdmConfigMap["windows_mdm_enabled"]
				if ok {
					assumeEnabled, ok = mdmEnabled.(bool)
					assumeEnabled = ok && assumeEnabled
				}
				if v, ok := mdmConfigMap["enable_profile_validation"].(bool); ok {
					assumptions.EnableProfileValidation = optjson.SetBool(v)
				}
			}
			assumptions.WindowsEnabledAndConfigured = optjson.SetBool(assumeEnabled)
			assumptions.CertificateAuthorities = specs.CertificateAuthorities
			profilesSpecOptions := opts.ApplySpecOptions
			// Since we just updated AppConfig, we don't want to get a stale (cached) AppConfig on the server if
			// this HTTP request gets routed to another Fleet server.
			profilesSpecOptions.NoCache = true
			warnDeletedWindowsProfiles := c.windowsProfileDeletionWarning(appconfig,
				assumptions, nil, fleet.DisplayNameNoTeam, fileContents, logfn)
			if err := c.ApplyNoTeamProfiles(fileContents, profilesSpecOptions, assumptions); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying custom settings: %w", err)
			}
			if opts.DryRun {
				logfn("[+] would've applied MDM profiles\n")
			} else {
				logfn("[+] applied MDM profiles\n")
			}
			warnDeletedWindowsProfiles()
		}
	}

	if specs.EnrollSecret != nil {
		if err := c.ApplyEnrollSecretSpec(specs.EnrollSecret, opts.ApplySpecOptions); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("applying enroll secrets: %w", err)
		}
		if opts.DryRun {
			logfn("[+] would've applied enroll secrets\n")
		} else {
			logfn("[+] applied enroll secrets\n")
		}
	}

	var teamIDsByName map[string]uint
	if len(specs.Teams) > 0 {
		// extract the teams' custom settings and resolve the files immediately, so
		// that any non-existing file error is found before applying the specs.
		tmMDMSettings, extractErr := extractTmSpecsMDMCustomSettings(specs.Teams)
		if extractErr != nil {
			return nil, nil, nil, nil, extractErr
		}

		tmFileContents := make(map[string][]fleet.MDMProfileBatchPayload, len(tmMDMSettings))
		for k, profileSpecs := range tmMDMSettings {
			if err := validateProfileSpecs(profileSpecs.macos, profileSpecs.windows, profileSpecs.android); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("Team %s: %w", k, err)
			}
			fileContents, err := getProfilesContents(baseDir, profileSpecs.macos, profileSpecs.windows, profileSpecs.android, opts.ExpandEnvConfigProfiles)
			if err != nil {
				// TODO: consider adding team name to improve error messages generally for other parts of the config because multiple team configs can be processed at once
				return nil, nil, nil, nil, fmt.Errorf("Fleet %s: %w", k, err)
			}
			tmFileContents[k] = fileContents
		}

		// Resolve DDM asset files up front so missing-file errors surface early.
		tmAssetSpecs := extractTmSpecsMDMAssets(specs.Teams)
		tmAssetContents := make(map[string][]fleet.MDMAppleDDMAssetBatchPayload, len(tmAssetSpecs))
		for k, assetSpecs := range tmAssetSpecs {
			assetContents, err := getAssetsContents(baseDir, assetSpecs, opts.ExpandEnvConfigProfiles)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("Fleet %s: %w", k, err)
			}
			tmAssetContents[k] = assetContents
		}

		tmMacSetup, err := extractTmSpecsMacOSSetup(specs.Teams)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		tmBootstrapPackages := make(map[string]*fleet.MDMAppleBootstrapPackage, len(tmMacSetup))
		tmMacSetupAssistants := make(map[string][]byte, len(tmMacSetup))

		// those are gitops-only features
		tmMacSetupScript := make(map[string]fileContent, len(tmMacSetup))
		tmMacSetupSoftware := make(map[string][]*fleet.MacOSSetupSoftware, len(tmMacSetup))
		// this is a set of software packages or VPP apps that are configured as
		// install_during_setup, by team. This is a gitops-only setting, so it will
		// only be filled when called via this command.
		tmSoftwareMacOSSetup := make(map[string]map[fleet.MacOSSetupSoftware]struct{}, len(tmMacSetup))

		for k, setup := range tmMacSetup {
			switch {
			case setup.BootstrapPackage.Value != "":
				bp, err := c.ValidateBootstrapPackageFromURL(setup.BootstrapPackage.Value)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying fleets: %w", err)
				}
				tmBootstrapPackages[k] = bp
			case setup.BootstrapPackage.Set: // explicitly empty
				tmBootstrapPackages[k] = nil
			}
			switch {
			case setup.MacOSSetupAssistant.Value != "":
				b, err := c.validateMacOSSetupAssistant(resolveApplyRelativePath(baseDir, setup.MacOSSetupAssistant.Value))
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying fleets: %w", err)
				}
				tmMacSetupAssistants[k] = b
			case setup.MacOSSetupAssistant.Set: // explicitly empty
				tmMacSetupAssistants[k] = nil
			}
			if setup.Script.Value != "" {
				if setup.ManualAgentInstall.Value {
					return nil, nil, nil, nil, fmt.Errorf(
						"Couldn\u2019t add setup experience script. To add script, first disable macos_manual_agent_install (fleet %q).", k,
					)
				}
				b, err := c.validateMacOSSetupScript(resolveApplyRelativePath(baseDir, setup.Script.Value))
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying fleets: %w", err)
				}
				tmMacSetupScript[k] = fileContent{Filename: filepath.Base(setup.Script.Value), Content: b}
			}
			if viaGitOps {
				m, err := extractTeamOrNoTeamMacOSSetupSoftware(baseDir, setup.Software.Value)
				if err != nil {
					return nil, nil, nil, nil, err
				}
				tmSoftwareMacOSSetup[k] = m
				tmMacSetupSoftware[k] = setup.Software.Value
			}
		}

		tmScripts, err := extractTmSpecsScripts(specs.Teams)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		tmScriptsPayloads := make(map[string][]fleet.ScriptPayload, len(tmScripts))
		for k, paths := range tmScripts {
			scriptPayloads := make([]fleet.ScriptPayload, len(paths))
			for i, f := range paths {
				b, err := os.ReadFile(f)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("reading script file: %w", err)
				}
				scriptPayloads[i] = fleet.ScriptPayload{
					ScriptContents: b,
					Name:           filepath.Base(f),
				}
			}
			tmScriptsPayloads[k] = scriptPayloads
		}

		tmSoftwarePackages := extractTmSpecsSoftwarePackages(specs.Teams)
		tmSoftwarePackagesPayloads := make(map[string][]fleet.SoftwareInstallerPayload, len(tmSoftwarePackages))
		tmSoftwarePackagesWithPaths := make(map[string]map[string]struct{}, len(tmSoftwarePackages))
		for tmName, software := range tmSoftwarePackages {
			installDuringSetupKeys := tmSoftwareMacOSSetup[tmName]
			softwarePayloads, err := buildSoftwarePackagesPayload(software, installDuringSetupKeys)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying software installers for fleet %q: %w", tmName, err)
			}
			tmSoftwarePackagesPayloads[tmName] = softwarePayloads
			for _, swSpec := range software {
				if swSpec.ReferencedYamlPath != "" {
					// can be referenced by setup_experience.software.package_path
					if tmSoftwarePackagesWithPaths[tmName] == nil {
						tmSoftwarePackagesWithPaths[tmName] = make(map[string]struct{}, len(software))
					}

					tmSoftwarePackagesWithPaths[tmName][swSpec.ReferencedYamlPath] = struct{}{}
				}
			}
		}

		tmFleetMaintainedApps := extractTmSpecsFleetMaintainedApps(specs.Teams)
		for tmName, apps := range tmFleetMaintainedApps {
			installDuringSetupKeys := tmSoftwareMacOSSetup[tmName]
			softwarePayloads, err := buildSoftwarePackagesPayload(apps, installDuringSetupKeys)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying software installers for fleet %q: %w", tmName, err)
			}
			if existingPayloads, ok := tmSoftwarePackagesPayloads[tmName]; ok {
				tmSoftwarePackagesPayloads[tmName] = append(existingPayloads, softwarePayloads...)
			} else {
				tmSoftwarePackagesPayloads[tmName] = softwarePayloads
			}
		}

		tmSoftwareApps := extractTmSpecsSoftwareApps(specs.Teams)
		tmSoftwareAppsPayloads := make(map[string][]fleet.VPPBatchPayload)
		tmSoftwareAppsByAppID := make(map[string]map[string]fleet.TeamSpecAppStoreApp, len(tmSoftwareApps))
		for tmName, apps := range tmSoftwareApps {
			installDuringSetupKeys := tmSoftwareMacOSSetup[tmName]
			appPayloads := make([]fleet.VPPBatchPayload, 0, len(apps))
			for _, app := range apps {
				var installDuringSetup *bool
				if installDuringSetupKeys != nil {
					_, ok := installDuringSetupKeys[fleet.MacOSSetupSoftware{AppStoreID: app.AppStoreID}]
					installDuringSetup = &ok
				}
				if app.InstallDuringSetup.Valid {
					if len(installDuringSetupKeys) > 0 {
						return nil, nil, nil, nil, errConflictingVPPSetupExperienceDeclarations
					}
					installDuringSetup = &app.InstallDuringSetup.Value
				}

				iconHash, err := getIconHashIfValid(app.Icon.Path)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("Couldn't edit app store app (%s). Invalid custom icon file %s: %w", app.AppStoreID, app.Icon.Path, err)
				}

				for _, version := range app.ListVersions() {
					var appConfig json.RawMessage
					appConfig, err = getAppStoreAppConfig(app.Platform, version.Configuration.Path)
					if err != nil {
						return nil, nil, nil, nil, fmt.Errorf("Couldn't edit app store app (%s). Reading configuration %s: %w", app.AppStoreID, version.Configuration.Path, err)
					}

					payload := fleet.VPPBatchPayload{
						AppStoreID:          app.AppStoreID,
						VersionName:         version.Name,
						SelfService:         version.SelfService,
						InstallDuringSetup:  installDuringSetup,
						LabelsExcludeAny:    version.LabelsExcludeAny,
						LabelsIncludeAny:    version.LabelsIncludeAny,
						LabelsIncludeAll:    version.LabelsIncludeAll,
						Categories:          version.Categories,
						DisplayName:         app.DisplayName,
						IconPath:            app.Icon.Path,
						IconHash:            iconHash,
						Platform:            fleet.InstallableDevicePlatform(app.Platform),
						Location:            app.Location,
						AutoUpdateEnabled:   version.AutoUpdateEnabled,
						AutoUpdateStartTime: version.AutoUpdateStartTime,
						AutoUpdateEndTime:   version.AutoUpdateEndTime,
					}
					if appConfig != nil {
						payload.Configuration = appConfig
					}
					if err := setAppStoreAppScripts(&payload, version); err != nil {
						return nil, nil, nil, nil, err
					}
					appPayloads = append(appPayloads, payload)
				}

				// can be referenced by setup_experience.software.app_store_id
				if tmSoftwareAppsByAppID[tmName] == nil {
					tmSoftwareAppsByAppID[tmName] = make(map[string]fleet.TeamSpecAppStoreApp, len(apps))
				}
				tmSoftwareAppsByAppID[tmName][app.AppStoreID] = app
			}
			tmSoftwareAppsPayloads[tmName] = appPayloads
		}

		// if setup_experience.software has some values, they must exist in the software
		// packages or vpp apps. When software is excepted from GitOps, the validation
		// maps (tmSoftwarePackagesWithPaths/tmSoftwareAppsByAppID) are empty because
		// the team spec doesn't include software. Additionally, setup_experience
		// references packages by file path which server-side data doesn't have.
		// The server will validate when the setup experience is applied.
		softwareExcepted := viaGitOps && appconfig != nil && appconfig.GitOpsConfig.Exceptions.Software
		for tmName, setupSw := range tmMacSetupSoftware {
			if softwareExcepted {
				continue
			}
			if err := validateTeamOrNoTeamMacOSSetupSoftware(tmName, setupSw, tmSoftwarePackagesWithPaths[tmName], tmSoftwareAppsByAppID[tmName]); err != nil {
				return nil, nil, nil, nil, err
			}
		}

		// Next, apply the teams specs before saving the profiles, so that any
		// non-existing team gets created.
		teamOpts := fleet.ApplyTeamSpecOptions{
			ApplySpecOptions:  opts.ApplySpecOptions,
			DryRunAssumptions: specs.TeamsDryRunAssumptions,
		}
		teamSpecs := make([]json.RawMessage, len(specs.Teams))
		for i, spec := range specs.Teams {
			if teamSpecs[i], err = withoutGitOpsOnlyKeys(spec); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying fleets: %w", err)
			}
		}
		// In dry-run, the team names returned are the old team names (when team name is modified via gitops)
		teamIDsByName, err = c.ApplyTeams(teamSpecs, teamOpts)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("applying fleets: %w", err)
		}

		// Run any caller-supplied hook between fleet creation and fleet-resource
		// apply. The GitOps fleet flow uses this to apply fleet-scoped labels
		// before possible consumers (profiles, policies etc.) validate label
		// references against the database.
		if afterTeamApply != nil {
			if err := afterTeamApply(teamIDsByName); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("after-fleet-create hook: %w", err)
			}
		}

		// When using GitOps, the team name could change, so we need to check for that
		getTeamName := func(teamName string) string {
			return teamName
		}
		if len(specs.Teams) == 1 && len(teamIDsByName) == 1 {
			for key := range teamIDsByName {
				if key != extractTeamName(specs.Teams[0]) {
					getTeamName = func(teamName string) string {
						return key
					}
				}
			}
		}

		// Apply DDM assets before profiles/declarations so a declaration in the
		// same GitOps run can reference an asset uploaded alongside it. Assets
		// require premium and turned-on MDM (the batch endpoint rejects the call
		// otherwise), so skip it when either is missing.
		if len(tmAssetContents) > 0 && appconfig != nil && appconfig.License.IsPremium() && appconfig.MDM.EnabledAndConfigured {
			for tmName, assets := range tmAssetContents {
				currentTeamName := getTeamName(tmName)
				teamID, ok := teamIDsByName[currentTeamName]
				if opts.DryRun && (teamID == 0 || !ok) {
					logfn("[+] would've applied DDM assets for new fleet %s\n", tmName)
					continue
				}
				if opts.DryRun {
					logfn("[+] would've applied DDM assets for fleet %s\n", tmName)
				} else {
					logfn("[+] applying DDM assets for fleet %s\n", tmName)
				}
				if err := c.applyDDMAssets(currentTeamName, assets, teamOpts.ApplySpecOptions); err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying assets for fleet %q: %w", tmName, err)
				}
			}
		}

		if len(tmFileContents) > 0 {
			// A prior step in this GitOps run may have updated AppConfig (e.g. enabled Windows MDM), so bypass the cached AppConfig on the
			// server. This lets profile validation read the freshly persisted state.
			teamProfilesOpts := teamOpts
			teamProfilesOpts.NoCache = true
			for tmName, profs := range tmFileContents {
				// For non-dry run, currentTeamName and tmName are the same
				currentTeamName := getTeamName(tmName)
				teamID, ok := teamIDsByName[currentTeamName]
				if opts.DryRun && (teamID == 0 || !ok) {
					logfn("[+] would've applied MDM profiles for new fleet %s\n", tmName)
					// The server can't check the profiles of a fleet that doesn't exist yet, but fleetctl can check their CA names.
					if err := c.checkDryRunProfileCANames(profs, teamProfilesOpts.DryRunAssumptions); err != nil {
						return nil, nil, nil, nil, fmt.Errorf("applying custom settings for fleet %q: %w", tmName, err)
					}
				} else {
					if opts.DryRun {
						logfn("[+] would've applied MDM profiles for new fleet %s\n", tmName)
					} else {
						logfn("[+] applying MDM profiles for fleet %s\n", tmName)
					}
					warnDeletedWindowsProfiles := c.windowsProfileDeletionWarning(appconfig, teamProfilesOpts.DryRunAssumptions,
						&teamID, tmName, profs, logfn)
					if err := c.ApplyTeamProfiles(currentTeamName, profs, teamProfilesOpts); err != nil {
						return nil, nil, nil, nil, fmt.Errorf("applying custom settings for fleet %q: %w", tmName, err)
					}
					warnDeletedWindowsProfiles()
				}
			}
		}
		if len(tmBootstrapPackages)+len(tmMacSetupAssistants) > 0 && !opts.DryRun {
			for tmName, tmID := range teamIDsByName {
				if bp, ok := tmBootstrapPackages[tmName]; ok {
					switch {
					case bp != nil:
						if err := c.UploadBootstrapPackageIfNeeded(bp, tmID, opts.DryRun); err != nil {
							return nil, nil, nil, nil, fmt.Errorf("uploading bootstrap package for fleet %q: %w", tmName, err)
						}
					default: // explicitly empty
						allowed, err := checkConfig.canDeleteSetupItems()
						if err != nil {
							return nil, nil, nil, nil, err
						}
						if allowed {
							if err := c.DeleteBootstrapPackageIfNeeded(tmID, opts.DryRun); err != nil {
								return nil, nil, nil, nil, fmt.Errorf("deleting bootstrap package for fleet %q: %w", tmName, err)
							}
						}
					}
				}
				if b, ok := tmMacSetupAssistants[tmName]; ok {
					switch {
					case b != nil:
						var setupAsstName string
						if ms := tmMacSetup[tmName]; ms != nil {
							setupAsstName = filepath.Base(ms.MacOSSetupAssistant.Value)
						}
						if err := c.uploadMacOSSetupAssistant(b, &tmID, setupAsstName); err != nil {
							if strings.Contains(err.Error(), "Couldn't add") {
								// Then the error should look something like this:
								// "Couldn't add. CONFIG_NAME_INVALID"
								// We want the part after the period (this is the error name from Apple)
								// to render a more helpful error message.
								parts := strings.Split(err.Error(), ".")
								if len(parts) < 2 {
									return nil, nil, nil, nil, fmt.Errorf("unexpected error while uploading macOS setup assistant for fleet %q: %w",
										tmName, err)
								}
								return nil, nil, nil, nil, fmt.Errorf("Couldn't edit apple_setup_assistant. Response from Apple: %s. Learn more at %s",
									strings.Trim(parts[1], " "), "https://fleetdm.com/learn-more-about/dep-profile")
							}
							return nil, nil, nil, nil, fmt.Errorf("uploading macOS setup assistant for fleet %q: %w", tmName, err)
						}
					default: // explicitly empty
						allowed, err := checkConfig.canDeleteSetupItems()
						if err != nil {
							return nil, nil, nil, nil, err
						}
						if allowed {
							if err := c.deleteMacOSSetupAssistant(&tmID); err != nil {
								return nil, nil, nil, nil, fmt.Errorf("deleting macOS enrollment profile for fleet %q: %w", tmName, err)
							}
						}
					}
				}
			}
		}
		if viaGitOps && !opts.DryRun {
			for tmName, tmID := range teamIDsByName {
				if fc, ok := tmMacSetupScript[tmName]; ok {
					if err := c.uploadMacOSSetupScript(fc.Filename, fc.Content, &tmID); err != nil {
						return nil, nil, nil, nil, fmt.Errorf("uploading setup experience script for fleet %q: %w", tmName, err)
					}
				} else {
					if err := c.deleteMacOSSetupScript(&tmID); err != nil {
						return nil, nil, nil, nil, fmt.Errorf("deleting setup experience script for fleet %q: %w", tmName, err)
					}
				}
			}
		}
		format := applyingTeamFormat
		if opts.DryRun {
			format = dryRunAppliedTeamFormat
		}
		if len(tmScriptsPayloads) > 0 {
			for tmName, scripts := range tmScriptsPayloads {
				// For non-dry run, currentTeamName and tmName are the same
				currentTeamName := getTeamName(tmName)
				scriptResponses, err := c.ApplyTeamScripts(currentTeamName, scripts, opts.ApplySpecOptions)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying scripts for fleet %q: %w", tmName, err)
				}
				teamsScripts[tmName] = scriptResponses
				if opts.DryRun {
					// We split here on dry-run to capture the number we want to apply
					logfn(dryRunAppliedTeamFormat, numberWithPluralization(len(scripts), "script", "scripts"), tmName)
				} else {
					// vs. the number that actually got applied and returned by the server
					logfn(appliedTeamFormat, numberWithPluralization(len(scriptResponses), "script", "scripts"), tmName)
				}
			}
		}
		// Categories referenced across both the installer and app store batches, unused ones should be deleted.
		categoriesByTeam := map[string][]string{}
		if len(tmSoftwarePackagesPayloads) > 0 {
			for tmName, software := range tmSoftwarePackagesPayloads {
				// For non-dry run, currentTeamName and tmName are the same
				currentTeamName := getTeamName(tmName)
				softwareCount := numberWithPluralization(len(software), "software package", "software packages")
				if !opts.DryRun {
					logfn(applyingTeamFormat, softwareCount, tmName)
				}
				installers, deletedInstallers, categories, err := c.ApplyTeamSoftwareInstallers(currentTeamName, software, opts.ApplySpecOptions, logfn)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying software installers for fleet %q: %w", tmName, err)
				}
				if opts.DryRun {
					logfn(dryRunAppliedTeamFormat, softwareCount, tmName)
				} else {
					logfn(appliedTeamFormat, softwareCount, tmName)
				}
				logSoftwareDeletions(logfn, deletedInstallers, opts.DryRun)
				teamsSoftwareInstallers[tmName] = installers
				categoriesByTeam[currentTeamName] = append(categoriesByTeam[currentTeamName], categories...)
			}
		}
		if len(tmSoftwareAppsPayloads) > 0 && !opts.DeferAppStoreApps {
			for tmName, apps := range tmSoftwareAppsPayloads {
				// For non-dry run, currentTeamName and tmName are the same
				currentTeamName := getTeamName(tmName)
				logfn(format, numberWithPluralization(len(apps), "app store app", "app store apps"), tmName)
				appsResponse, categories, err := c.ApplyTeamAppStoreAppsAssociation(currentTeamName, apps, opts.ApplySpecOptions)
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("applying app store apps for fleet: %q: %w", tmName, err)
				}
				teamsVPPApps[tmName] = appsResponse
				categoriesByTeam[currentTeamName] = append(categoriesByTeam[currentTeamName], categories...)
			}
		}

		// Delete categories no longer referenced by any of the fleet's software.
		if viaGitOps && !opts.DryRun && !softwareExcepted && !opts.DeferAppStoreApps {
			for tmName, tmID := range teamIDsByName {
				if err := c.deleteUnusedSelfServiceCategories(tmID, categoriesByTeam[tmName]); err != nil {
					return nil, nil, nil, nil, fmt.Errorf("deleting unused self-service categories for fleet %q: %w", tmName, err)
				}
			}
		}

		if opts.DryRun {
			logfn(dryRunAppliedFormat, numberWithPluralization(len(specs.Teams), "fleet", "fleets"))
		} else {
			logfn(appliedFormat, numberWithPluralization(len(specs.Teams), "fleet", "fleets"))
		}
	}

	// Policies can reference software installers thus they are applied at this point.
	if len(specs.Policies) > 0 {
		// Policy names must be unique, return error if duplicate policy names are found
		if policyName := fleet.FirstDuplicatePolicySpecName(specs.Policies); policyName != "" {
			return nil, nil, nil, nil, fmt.Errorf(
				"applying policies: policy names must be unique. Please correct policy %q and try again.", policyName,
			)
		}
		if opts.DryRun {
			logfn("[!] ignoring policies, dry run mode only supported for 'config' and 'fleet' specs\n")
		} else {
			// If set, override the team in all the policies.
			if opts.TeamForPolicies != "" {
				for _, policySpec := range specs.Policies {
					policySpec.Team = opts.TeamForPolicies
				}
			}
			if err := c.ApplyPolicies(specs.Policies); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("applying policies: %w", err)
			}

			logfn(appliedFormat, numberWithPluralization(len(specs.Policies), "policy", "policies"))
		}
	}

	return teamIDsByName, teamsSoftwareInstallers, teamsVPPApps, teamsScripts, nil
}

func extractTeamOrNoTeamMacOSSetupSoftware(baseDir string, software []*fleet.MacOSSetupSoftware) (map[fleet.MacOSSetupSoftware]struct{}, error) {
	m := make(map[fleet.MacOSSetupSoftware]struct{}, len(software))
	for _, sw := range software {
		if sw.AppStoreID != "" && sw.PackagePath != "" {
			return nil, errors.New("applying fleets: only one of app_store_id or package_path can be set")
		}
		if sw.PackagePath != "" {
			sw.PackagePath = resolveApplyRelativePath(baseDir, sw.PackagePath)
		}
		m[*sw] = struct{}{}
	}
	return m, nil
}

func validateTeamOrNoTeamMacOSSetupSoftware(teamName string, macOSSetupSoftware []*fleet.MacOSSetupSoftware, pathsWithPackages map[string]struct{}, vppAppsByAppID map[string]fleet.TeamSpecAppStoreApp) error {
	// if setup_experience.software has some values, they must exist in the software
	// packages or vpp apps.
	for _, ssw := range macOSSetupSoftware {
		var valid bool
		if ssw.AppStoreID != "" {
			// check that it exists in the team's Apps
			_, valid = vppAppsByAppID[ssw.AppStoreID]
		} else if ssw.PackagePath != "" {
			// check that it exists in the team's Software installers (PackagePath is
			// already resolved to abs dir)
			_, valid = pathsWithPackages[ssw.PackagePath]
		}
		if !valid {
			label := ssw.AppStoreID
			if label == "" {
				label = ssw.PackagePath
			}
			return fmt.Errorf("applying macOS setup experience software for fleet %q: software %q does not exist for that fleet", teamName, label)
		}
	}
	return nil
}

type softwareScriptContents struct {
	installScript     []byte
	uninstallScript   []byte
	postInstallScript []byte
	preInstallQuery   string
}

func readSoftwareScriptFiles(softwareID, installPath, uninstallPath, preInstallQueryPath, postInstallPath string) (softwareScriptContents, error) {
	var out softwareScriptContents
	var err error

	if preInstallQueryPath != "" {
		queryFile := preInstallQueryPath
		rawSpec, err := os.ReadFile(queryFile)
		if err != nil {
			return out, fmt.Errorf("Couldn't edit software (%s). Unable to read pre-install query file %s: %w", softwareID, queryFile, err)
		}

		rawSpecExpanded, err := spec.ExpandEnvBytes(rawSpec)
		if err != nil {
			return out, fmt.Errorf("Couldn't edit software (%s). Unable to expand environment variable in YAML file %s: %w", softwareID, queryFile, err)
		}

		var top any

		if err := yaml.Unmarshal(rawSpecExpanded, &top); err != nil {
			return out, fmt.Errorf("Couldn't edit software (%s). Unable to parse pre-install query YAML file %s: %w", softwareID, queryFile, err)
		}

		if _, ok := top.(map[any]any); ok {
			// Old apply format
			group, err := spec.GroupFromBytes(rawSpecExpanded)
			if err != nil {
				return out, fmt.Errorf("Couldn't edit software (%s). Unable to parse pre-install apply format query YAML file %s: %w", softwareID, queryFile, err)
			}

			if len(group.Queries) > 1 {
				return out, fmt.Errorf("Couldn't edit software (%s). Pre-install query YAML file %s should have only one query.", softwareID, queryFile)
			}

			if len(group.Queries) == 0 {
				return out, fmt.Errorf("Couldn't edit software (%s). Pre-install query YAML file %s doesn't have a query defined.", softwareID, queryFile)
			}

			out.preInstallQuery = group.Queries[0].Query
		} else {
			// Gitops format
			var querySpecs []fleet.QuerySpec
			if err := yaml.Unmarshal(rawSpecExpanded, &querySpecs); err != nil {
				return out, fmt.Errorf("Couldn't edit software (%s). Unable to parse pre-install query YAML file %s: %w", softwareID, queryFile, err)
			}

			if len(querySpecs) > 1 {
				return out, fmt.Errorf("Couldn't edit software (%s). Pre-install query YAML file %s should have only one query.", softwareID, queryFile)
			}

			if len(querySpecs) == 0 {
				return out, fmt.Errorf("Couldn't edit software (%s). Pre-install query YAML file %s doesn't have a query defined.", softwareID, queryFile)
			}

			out.preInstallQuery = querySpecs[0].Query
		}
	}

	if installPath != "" {
		out.installScript, err = os.ReadFile(installPath)
		if err != nil {
			return out, fmt.Errorf("Couldn't edit software (%s). Unable to read install script file %s: %w", softwareID, installPath, err)
		}
	}

	if postInstallPath != "" {
		out.postInstallScript, err = os.ReadFile(postInstallPath)
		if err != nil {
			return out, fmt.Errorf("Couldn't edit software (%s). Unable to read post-install script file %s: %w", softwareID, postInstallPath, err)
		}
	}

	if uninstallPath != "" {
		out.uninstallScript, err = os.ReadFile(uninstallPath)
		if err != nil {
			return out, fmt.Errorf("Couldn't edit software (%s). Unable to read uninstall script file %s: %w", softwareID, uninstallPath, err)
		}
	}

	return out, nil
}

func setAppStoreAppScripts(payload *fleet.VPPBatchPayload, version fleet.TeamSpecAppStoreAppVersion) error {
	scripts, err := readSoftwareScriptFiles(payload.AppStoreID, version.InstallScript.Path, version.UninstallScript.Path,
		version.PreInstallQuery.Path, version.PostInstallScript.Path)
	if err != nil {
		return err
	}
	if version.InstallScript.Path != "" {
		payload.InstallScript = new(string(scripts.installScript))
	}
	if version.UninstallScript.Path != "" {
		payload.UninstallScript = new(string(scripts.uninstallScript))
	}
	if version.PreInstallQuery.Path != "" {
		payload.PreInstallQuery = new(scripts.preInstallQuery)
	}
	if version.PostInstallScript.Path != "" {
		payload.PostInstallScript = new(string(scripts.postInstallScript))
	}
	return nil
}

func buildSoftwarePackagesPayload(specs []fleet.SoftwarePackageSpec, installDuringSetupKeys map[fleet.MacOSSetupSoftware]struct{}) ([]fleet.SoftwareInstallerPayload, error) {
	softwarePayloads := make([]fleet.SoftwareInstallerPayload, len(specs))
	for i, si := range specs {
		if si.AlwaysDownload && si.SHA256 != "" {
			return nil, errors.New("Couldn't edit software. The 'always_download' option cannot be used with 'hash_sha256'.")
		}

		scripts, err := readSoftwareScriptFiles(si.URL, si.InstallScript.Path, si.UninstallScript.Path, si.PreInstallQuery.Path, si.PostInstallScript.Path)
		if err != nil {
			return nil, err
		}
		qc, ic, pc, us := scripts.preInstallQuery, scripts.installScript, scripts.postInstallScript, scripts.uninstallScript

		iconHash, err := getIconHashIfValid(si.Icon.Path)
		if err != nil {
			return nil, fmt.Errorf("Couldn't edit software (%s). Invalid icon file %s: %w", si.URL, si.Icon.Path, err)
		}

		var installDuringSetup *bool
		if installDuringSetupKeys != nil {
			_, ok := installDuringSetupKeys[fleet.MacOSSetupSoftware{PackagePath: si.ReferencedYamlPath}]
			installDuringSetup = &ok
		}

		if si.InstallDuringSetup.Valid {
			if len(installDuringSetupKeys) > 0 {
				return nil, errConflictingSoftwareSetupExperienceDeclarations{si.URL}
			}
			installDuringSetup = &si.InstallDuringSetup.Value
		}

		// For script packages from path, use "script://" URL scheme to pass the filename
		urlValue := si.URL
		sha256Value := si.SHA256
		if fleet.IsScriptPackage(filepath.Ext(si.ReferencedYamlPath)) && si.URL == "" {
			scriptFilename := filepath.Base(si.ReferencedYamlPath)
			urlValue = "script://" + scriptFilename
			if sha256Value == "" && len(ic) > 0 {
				hash := sha256.Sum256(ic)
				sha256Value = hex.EncodeToString(hash[:])
			}
		}

		var cfg []byte
		if si.Configuration.Path != "" {
			cfg, err = os.ReadFile(si.Configuration.Path)
			if err != nil {
				return nil, fmt.Errorf("Couldn't edit software (%s). Reading configuration %s: %w", si.URL, si.Configuration.Path, err)
			}
			if err := fleet.ValidateAppleAppConfiguration(cfg); err != nil {
				return nil, fmt.Errorf("Couldn't edit software (%s). Configuration %s: %w", si.URL, si.Configuration.Path, err)
			}
		}

		// setup_experience_platform is authored as a comma-separated string
		// (consistent with the query/policy `platform` field); split it into the
		// tri-state pointer-to-slice the batch payload uses: nil = no change,
		// non-nil empty = clear all cross-platform selections, non-empty =
		// replace. The slice must stay non-nil on an explicit empty value so it
		// marshals as [] rather than null — null unmarshals server-side as "no
		// change" and would silently swallow an explicit clear.
		var setupExperiencePlatforms *[]string
		if si.SetupExperiencePlatform.Set {
			ps := make([]string, 0)
			for tok := range strings.SplitSeq(si.SetupExperiencePlatform.Value, ",") {
				if t := strings.TrimSpace(tok); t != "" {
					ps = append(ps, t)
				}
			}
			setupExperiencePlatforms = &ps
		}

		softwarePayloads[i] = fleet.SoftwareInstallerPayload{
			URL:                      urlValue,
			SelfService:              si.SelfService,
			PreInstallQuery:          qc,
			InstallScript:            string(ic),
			PostInstallScript:        string(pc),
			UninstallScript:          string(us),
			InstallDuringSetup:       installDuringSetup,
			SetupExperiencePlatforms: setupExperiencePlatforms,
			LabelsIncludeAny:         si.LabelsIncludeAny,
			LabelsExcludeAny:         si.LabelsExcludeAny,
			LabelsIncludeAll:         si.LabelsIncludeAll,
			SHA256:                   sha256Value,
			Categories:               si.Categories,
			DisplayName:              si.DisplayName,
			IconPath:                 si.Icon.Path,
			IconHash:                 iconHash,
			AlwaysDownload:           si.AlwaysDownload,
			Configuration:            cfg,
		}

		if si.Slug != nil {
			softwarePayloads[i].Slug = si.Slug
			softwarePayloads[i].RollbackVersion = si.Version
		}
	}

	return softwarePayloads, nil
}

func getIconHashIfValid(path string) (string, error) {
	if path == "" {
		return "", nil
	}

	// TODO cache hash for a given path so we don't have to duplicate reads for multiple references to the same icon
	iconReader, err := os.OpenFile(path, os.O_RDONLY, 0o0755)
	if err != nil {
		return "", fmt.Errorf("reading icon file: %w", err)
	}

	defer iconReader.Close()
	if err = ValidateIcon(iconReader); err != nil {
		return "", err
	}

	// Reset file pointer to beginning before hashing
	if _, err := iconReader.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("seeking icon file: %w", err)
	}

	h := sha256.New()
	if _, err := io.Copy(h, iconReader); err != nil {
		return "", fmt.Errorf("hashing icon file: %w", err)
	}
	hash := hex.EncodeToString(h.Sum(nil))
	return hash, nil
}

func getAppStoreAppConfig(platform, path string) (json.RawMessage, error) {
	if path == "" {
		return nil, nil
	}
	if platform == string(fleet.WindowsPlatform) {
		return nil, errors.New("Microsoft Store apps don't support configurations.")
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading app store app configuration file: %w", err)
	}

	switch platform {
	case string(fleet.AndroidPlatform):
		config := json.RawMessage(contents)
		if err := fleet.ValidateAndroidAppConfiguration(config); err != nil {
			return nil, err
		}
		return config, nil
	case string(fleet.IOSPlatform), string(fleet.IPadOSPlatform), string(fleet.TVOSPlatform):
		if err := fleet.ValidateAppleAppConfiguration(contents); err != nil {
			return nil, err
		}
		// Wrap as a JSON-encoded string of XML to match the wire format
		// BatchAssociateVPPApps expects (see ee/server/service/vpp.go).
		wrapped, err := json.Marshal(string(contents))
		if err != nil {
			return nil, fmt.Errorf("wrapping apple app configuration: %w", err)
		}
		return wrapped, nil
	}

	return nil, nil
}

// checkRemovedSpecKeys runs the server's removed-key check on the config and fleet specs. The server would reject them
// too, but only after ApplyGroup has already uploaded bootstrap packages and applied earlier specs.
func checkRemovedSpecKeys(specs *spec.Group) error {
	if specs.AppConfig != nil {
		data, err := json.Marshal(specs.AppConfig)
		if err != nil {
			return fmt.Errorf("marshal app config: %w", err)
		}
		if data, err = endpointer.RewriteOldToNewKeys(data, spec.SpecAliasRules(fleet.AppConfig{})); err != nil {
			return err
		}
		if err := endpointer.CheckRemovedKeys(data, spec.SpecRemovedKeyRules(fleet.AppConfig{})); err != nil {
			return err
		}
	}
	aliasRules := spec.SpecAliasRules(fleet.TeamSpec{})
	removedRules := spec.SpecRemovedKeyRules(fleet.TeamSpec{})
	for _, tm := range specs.Teams {
		data, err := endpointer.RewriteOldToNewKeys(tm, aliasRules)
		if err != nil {
			return err
		}
		if err := endpointer.CheckRemovedKeys(data, removedRules); err != nil {
			return err
		}
	}
	return nil
}

func extractAppCfgMacOSSetup(appCfg any) (*fleet.GitOpsMacOSSetup, error) {
	asMap, ok := appCfg.(map[string]interface{})
	if !ok {
		return nil, nil
	}
	mmdm, ok := asMap["mdm"].(map[string]interface{})
	if !ok {
		return nil, nil
	}

	// GitOps
	mosGitOps, ok := mmdm["setup_experience"].(*fleet.GitOpsMacOSSetup)
	if ok {
		return mosGitOps, nil
	}

	// Legacy fleetctl apply
	mos, ok := mmdm["setup_experience"].(map[string]any)
	if !ok || mos == nil {
		return nil, nil
	}
	items, err := decodeSetupItems("", mos)
	if err != nil {
		return nil, err
	}
	// A key left out keeps the item; an empty or null one deletes it.
	var setup fleet.GitOpsMacOSSetup
	if v, ok := items["macos_bootstrap_package"]; ok {
		setup.BootstrapPackage = optjson.SetString(ptr.ValOrZero(v))
	}
	if v, ok := items["apple_setup_assistant"]; ok {
		setup.MacOSSetupAssistant = optjson.SetString(ptr.ValOrZero(v))
	}
	return &setup, nil
}

// decodeSetupItems returns the setup experience keys that name a file or URL, keyed by name.
func decodeSetupItems(prefix string, setup any) (map[string]*string, error) {
	var raw map[string]json.RawMessage
	if b, err := json.Marshal(setup); err != nil || json.Unmarshal(b, &raw) != nil {
		// not an object, which the server rejects along with the rest of the spec
		return nil, nil
	}
	items := make(map[string]*string)
	for _, key := range []string{"macos_bootstrap_package", "apple_setup_assistant", "macos_script"} {
		v, ok := raw[key]
		if !ok {
			continue
		}
		var s *string
		if err := decodeSpecValue(prefix+"setup_experience."+key, v, &s); err != nil {
			return nil, err
		}
		items[key] = s
	}
	return items, nil
}

// fleetctl apply reads specs as untyped YAML, and since Fleet 5 the server no longer receives the
// profiles, scripts, or setup items, so a value of the wrong type is rejected here instead of being
// read as empty, which would delete what's there.
func decodeSpecValue(key string, value, target any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if err := json.Unmarshal(b, target); err != nil {
		return fmt.Errorf("%s: %s", key, fleet.NewUserMessageError(err, http.StatusBadRequest).UserMessage())
	}
	return nil
}

// Since Fleet 5 the config and fleet API types don't have the profiles, scripts, setup assistant,
// and setup script, so the server rejects them; the client applies them through their own
// endpoints. The bootstrap package URL stays: the server reads it to validate settings that need a
// package before the package is uploaded.
func withoutGitOpsOnlyKeys(spec any) (json.RawMessage, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	paths := [][]string{
		{"scripts"},
		{"mdm", "setup_experience", "apple_setup_assistant"},
		{"mdm", "setup_experience", "macos_script"},
	}
	for _, settings := range []string{"apple_settings", "windows_settings", "android_settings"} {
		paths = append(paths, []string{"mdm", settings, "configuration_profiles"})
	}
	return endpointer.RemoveJSONKeys(b, paths...)
}

// The server used to decode the profiles in fleet specs, so keep its message for a malformed entry.
func profileSpecsDecodeError(teamName, settingsKey string, err error) error {
	return fmt.Errorf("fleet %q: %s.configuration_profiles: %s", teamName, settingsKey,
		fleet.NewUserMessageError(err, http.StatusBadRequest).UserMessage())
}

// The profiles batch endpoint reads a legacy labels list as labels_include_all,
// so a profile that sets both is only caught here.
func validateProfileSpecs(macos, windows, android []fleet.MDMProfileSpec) error {
	invalid := &fleet.InvalidArgumentError{}
	fleet.ValidateMDMProfileSpecs(invalid, "apple", macos)
	fleet.ValidateMDMProfileSpecs(invalid, "windows", windows)
	fleet.ValidateMDMProfileSpecs(invalid, "android", android)
	if invalid.HasErrors() {
		return invalid
	}
	return nil
}

// lazyAppConfig is the config ApplyGroup checks the specs against. fleetctl apply doesn't pass it,
// so it's fetched the first time a check needs it.
type lazyAppConfig struct {
	client *Client
	config *fleet.EnrichedAppConfig
	err    error
	loaded bool
}

func (l *lazyAppConfig) get() (*fleet.EnrichedAppConfig, error) {
	if l.loaded {
		return l.config, l.err
	}
	l.loaded = true
	l.config, l.err = l.client.GetAppConfig()
	if l.err != nil {
		l.err = fmt.Errorf("getting fleet config: %w", l.err)
	}
	return l.config, l.err
}

// An empty bootstrap package or setup assistant is deleted through its own endpoint, which needs
// Premium and Apple MDM.
func (l *lazyAppConfig) canDeleteSetupItems() (bool, error) {
	ac, err := l.get()
	if err != nil {
		return false, err
	}
	return ac != nil && ac.MDM.EnabledAndConfigured && ac.License.IsPremium(), nil
}

// Before Fleet 5 the profiles, bootstrap package, and setup assistant were part of the config and
// fleet requests, and the server rejected them up front when MDM was off or the license wasn't
// Premium. Now they only go to their own endpoints, which GitOps calls after applying the config
// and fleets and dry runs partly skip, so checking here fails the run before anything is applied.
func checkMDMRequirements(specs *spec.Group, getAppConfig func() (*fleet.EnrichedAppConfig, error)) error {
	type scope struct {
		prefix                  string
		macos, windows, android []fleet.MDMProfileSpec
		setup                   *fleet.GitOpsMacOSSetup
	}
	var scopes []scope
	if specs.AppConfig != nil {
		var sc scope
		var err error
		if sc.macos, err = extractAppCfgMacOSCustomSettings(specs.AppConfig); err != nil {
			return err
		}
		if sc.windows, err = extractAppCfgWindowsCustomSettings(specs.AppConfig); err != nil {
			return err
		}
		if sc.android, err = extractAppCfgAndroidCustomSettings(specs.AppConfig); err != nil {
			return err
		}
		if sc.setup, err = extractAppCfgMacOSSetup(specs.AppConfig); err != nil {
			return err
		}
		scopes = append(scopes, sc)
	}
	tmProfiles, err := extractTmSpecsMDMCustomSettings(specs.Teams)
	if err != nil {
		return err
	}
	tmSetups, err := extractTmSpecsMacOSSetup(specs.Teams)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(tmProfiles)) {
		p := tmProfiles[name]
		scopes = append(scopes, scope{prefix: fmt.Sprintf("fleet %q: ", name), macos: p.macos, windows: p.windows, android: p.android, setup: tmSetups[name]})
	}
	for _, name := range slices.Sorted(maps.Keys(tmSetups)) {
		if _, ok := tmProfiles[name]; !ok {
			scopes = append(scopes, scope{prefix: fmt.Sprintf("fleet %q: ", name), setup: tmSetups[name]})
		}
	}

	needed := false
	for _, sc := range scopes {
		needed = needed || len(sc.macos) > 0 || len(sc.windows) > 0 || len(sc.android) > 0 ||
			(sc.setup != nil && (sc.setup.BootstrapPackage.Value != "" || sc.setup.MacOSSetupAssistant.Value != ""))
	}
	if !needed {
		return nil
	}
	ac, err := getAppConfig()
	if err != nil || ac == nil {
		return err
	}

	// The config in the same run can turn Windows MDM on or off; a fleet-only dry run
	// gets that from the assumptions.
	windowsOn := ac.MDM.WindowsEnabledAndConfigured
	androidOn := ac.MDM.AndroidEnabledAndConfigured
	if specs.TeamsDryRunAssumptions != nil {
		if specs.TeamsDryRunAssumptions.WindowsEnabledAndConfigured.Valid {
			windowsOn = specs.TeamsDryRunAssumptions.WindowsEnabledAndConfigured.Value
		}
		androidOn = androidOn || specs.TeamsDryRunAssumptions.AndroidEnabledAndConfigured.Value
	}
	if appCfg, ok := specs.AppConfig.(map[string]any); ok {
		if mdm, ok := appCfg["mdm"].(map[string]any); ok {
			if on, ok := mdm["windows_mdm_enabled"].(bool); ok {
				windowsOn = on
			}
		}
	}

	for _, sc := range scopes {
		if len(sc.macos) > 0 && !ac.MDM.EnabledAndConfigured {
			return errors.New(sc.prefix + `Couldn't update apple_settings because MDM features aren't turned on in Fleet. ` +
				`Use fleetctl generate mdm-apple and then fleet serve with mdm configuration to turn on MDM features.`)
		}
		if len(sc.windows) > 0 && !windowsOn {
			return errors.New(sc.prefix + "Couldn’t edit windows_settings.configuration_profiles. " + fleet.WindowsMDMNotTurnedOnMessage)
		}
		if len(sc.android) > 0 && !androidOn {
			return errors.New(sc.prefix + "Couldn’t edit android_settings.configuration_profiles. " + fleet.AndroidMDMNotConfiguredMessage)
		}
		if sc.setup == nil {
			continue
		}
		for _, item := range []struct{ key, value string }{
			{"macos_bootstrap_package", sc.setup.BootstrapPackage.Value},
			{"apple_setup_assistant", sc.setup.MacOSSetupAssistant.Value},
		} {
			switch {
			case item.value == "":
			case !ac.License.IsPremium():
				return fmt.Errorf("%ssetup_experience.%s: %w", sc.prefix, item.key, ErrMissingLicense)
			case !ac.MDM.EnabledAndConfigured:
				return fmt.Errorf("%ssetup_experience.%s: %s", sc.prefix, item.key, fleet.AppleMDMNotConfiguredMessage)
			}
		}
	}
	return nil
}

// This doesn't confine the path. If a GitOps file path is first read while applying, add it to confineApplyTimePaths in
// pkg/spec.
func resolveApplyRelativePath(baseDir, path string) string {
	return resolveApplyRelativePaths(baseDir, []string{path})[0]
}

// resolves the paths to an absolute path relative to the baseDir, which should
// be the path of the YAML file where the relative paths were specified. If the
// path is already absolute, it is left untouched.
func resolveApplyRelativePaths(baseDir string, paths []string) []string {
	if baseDir == "" {
		return paths
	}

	resolved := make([]string, 0, len(paths))
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		resolved = append(resolved, p)
	}
	return resolved
}

func extractAppCfgCustomSettings(appCfg any, platformKey string) ([]fleet.MDMProfileSpec, error) {
	asMap, ok := appCfg.(map[string]interface{})
	if !ok {
		return nil, nil
	}
	mmdm, ok := asMap["mdm"].(map[string]interface{})
	if !ok {
		return nil, nil
	}
	mos, ok := mmdm[platformKey].(fleet.WithMDMProfileSpecs)
	if !ok || mos == nil {
		return legacyExtractAppCfgCustomSettings(mmdm, platformKey)
	}
	return mos.GetMDMProfileSpecs(), nil
}

// legacyExtractAppCfgCustomSettings is used to extract custom settings for legacy fleetctl apply use case
func legacyExtractAppCfgCustomSettings(mmdm map[string]any, platformKey string) ([]fleet.MDMProfileSpec, error) {
	mos, ok := mmdm[platformKey].(map[string]interface{})
	if !ok || mos == nil {
		return nil, nil
	}
	cs, ok := mos["configuration_profiles"]
	if !ok {
		// custom settings is not present
		return nil, nil
	}

	var specs []fleet.MDMProfileSpec
	if err := decodeSpecValue(platformKey+".configuration_profiles", cs, &specs); err != nil {
		return nil, err
	}
	// return a non-nil slice, so the caller knows that the configuration_profiles key was actually provided.
	csSpecs := make([]fleet.MDMProfileSpec, 0, len(specs))
	for _, spec := range specs {
		if spec.Path != "" {
			csSpecs = append(csSpecs, spec)
		}
	}
	return csSpecs, nil
}

func extractAppCfgMacOSCustomSettings(appCfg any) ([]fleet.MDMProfileSpec, error) {
	return extractAppCfgCustomSettings(appCfg, "apple_settings")
}

func extractAppCfgWindowsCustomSettings(appCfg any) ([]fleet.MDMProfileSpec, error) {
	return extractAppCfgCustomSettings(appCfg, "windows_settings")
}

func extractAppCfgAndroidCustomSettings(appCfg any) ([]fleet.MDMProfileSpec, error) {
	return extractAppCfgCustomSettings(appCfg, "android_settings")
}

// extractMacOSAssetSpecs returns the Apple DDM asset specs from an apple_settings
// value, which may be a fleet.GitOpsMacOSSettings struct (GitOps) or a raw map
// (fleetctl apply).
func extractMacOSAssetSpecs(macOSSettings any) []fleet.MDMProfileSpec {
	switch v := macOSSettings.(type) {
	case fleet.GitOpsMacOSSettings:
		// apple_settings is present (GitOps decodes it into the struct), so assets
		// are reconciled even when none are listed. Normalize nil to a non-nil
		// empty slice so the caller treats it as "reconcile to empty".
		if v.Assets == nil {
			return []fleet.MDMProfileSpec{}
		}
		return v.Assets
	case *fleet.GitOpsMacOSSettings:
		if v == nil {
			return nil
		}
		if v.Assets == nil {
			return []fleet.MDMProfileSpec{}
		}
		return v.Assets
	case map[string]any:
		raw, ok := v["assets"].([]any)
		if !ok {
			return nil
		}
		specs := make([]fleet.MDMProfileSpec, 0, len(raw))
		for _, a := range raw {
			if m, ok := a.(map[string]any); ok {
				if path, ok := m["path"].(string); ok && path != "" {
					specs = append(specs, fleet.MDMProfileSpec{Path: path})
				}
			}
		}
		return specs
	}
	return nil
}

func extractAppCfgMacOSAssets(appCfg any) []fleet.MDMProfileSpec {
	asMap, ok := appCfg.(map[string]any)
	if !ok {
		return nil
	}
	mmdm, ok := asMap["mdm"].(map[string]any)
	if !ok {
		return nil
	}
	return extractMacOSAssetSpecs(mmdm["apple_settings"])
}

// extractTmSpecsMDMAssets returns the Apple DDM asset specs keyed by team name.
//
// Assets are reconciled whenever a team manages apple_settings (the key is
// present), mirroring how configuration_profiles behaves: a present-but-empty asset
// set is a request to clear all of the team's assets. apple_settings is decoded
// through a pointer so its absence (leave assets untouched) is distinguishable
// from an empty apple_settings (reconcile assets to the provided, possibly
// empty, set).
func extractTmSpecsMDMAssets(tmSpecs []json.RawMessage) map[string][]fleet.MDMProfileSpec {
	var m map[string][]fleet.MDMProfileSpec
	for _, tm := range tmSpecs {
		var spec struct {
			Name string `json:"name"`
			MDM  struct {
				MacOSSettings *struct {
					Assets []fleet.MDMProfileSpec `json:"assets"`
				} `json:"apple_settings"`
			} `json:"mdm"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name == "" || spec.MDM.MacOSSettings == nil {
			// apple_settings not managed for this team; leave its assets untouched.
			continue
		}
		if m == nil {
			m = make(map[string][]fleet.MDMProfileSpec)
		}
		// A present but empty (or absent) assets key clears the team's assets, so
		// normalize nil to a non-nil empty slice to signal "reconcile to empty".
		assets := spec.MDM.MacOSSettings.Assets
		if assets == nil {
			assets = []fleet.MDMProfileSpec{}
		}
		m[spec.Name] = assets
	}
	return m
}

func extractAppCfgScripts(appCfg any) ([]string, error) {
	asMap, ok := appCfg.(map[string]interface{})
	if !ok {
		return nil, nil
	}

	scripts, ok := asMap["scripts"]
	if !ok {
		// scripts is not present
		return nil, nil
	}

	var paths []string
	if err := decodeSpecValue("scripts", scripts, &paths); err != nil {
		return nil, err
	}
	// return a non-nil slice, so the caller knows that the scripts key was actually provided.
	scriptsStrings := make([]string, 0, len(paths))
	for _, s := range paths {
		if s != "" {
			scriptsStrings = append(scriptsStrings, s)
		}
	}
	return scriptsStrings, nil
}

func extractAppCfgYaraRules(appCfg interface{}) ([]fleet.YaraRuleSpec, error) {
	asMap, ok := appCfg.(map[string]interface{})
	if !ok {
		return nil, errors.New("extract yara rules: app config is not a map")
	}

	rules, ok := asMap["yara_rules"]
	if !ok {
		// yara_rules is not present. Return an empty slice so that the value is cleared.
		return []fleet.YaraRuleSpec{}, nil
	}

	rulesAny, ok := rules.([]interface{})
	if !ok || rulesAny == nil {
		// If nil, return an empty slice so the value will be cleared.
		return []fleet.YaraRuleSpec{}, nil
	}

	ruleSpecs := make([]fleet.YaraRuleSpec, 0, len(rulesAny))
	for _, v := range rulesAny {
		smap, ok := v.(map[string]interface{})
		if !ok {
			return nil, errors.New("extract yara rules: rule entry is not a map")
		}

		pathEntry, ok := smap["path"]
		if !ok {
			return nil, errors.New("extract yara rules: rule entry missing path")
		}

		path, ok := pathEntry.(string)
		if !ok {
			return nil, errors.New("extract yara rules: rule entry path is not string")
		}

		ruleSpecs = append(ruleSpecs, fleet.YaraRuleSpec{Path: path})
	}
	return ruleSpecs, nil
}

type profileSpecsByPlatform struct {
	macos   []fleet.MDMProfileSpec
	windows []fleet.MDMProfileSpec
	android []fleet.MDMProfileSpec
}

func extractTeamName(tmSpec json.RawMessage) string {
	var s struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(tmSpec, &s); err != nil {
		return ""
	}
	return norm.NFC.String(s.Name)
}

// returns the custom macOS, Windows and Android settings keyed by team name.
func extractTmSpecsMDMCustomSettings(tmSpecs []json.RawMessage) (map[string]profileSpecsByPlatform, error) {
	var m map[string]profileSpecsByPlatform
	for _, tm := range tmSpecs {
		var spec struct {
			Name string `json:"name"`
			MDM  struct {
				MacOSSettings struct {
					CustomSettings json.RawMessage `json:"configuration_profiles"`
				} `json:"apple_settings"`
				WindowsSettings struct {
					CustomSettings json.RawMessage `json:"configuration_profiles"`
				} `json:"windows_settings"`
				AndroidSettings struct {
					CustomSettings json.RawMessage `json:"configuration_profiles"`
				} `json:"android_settings"`
			} `json:"mdm"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name != "" {
			var macOSSettings []fleet.MDMProfileSpec
			var windowsSettings []fleet.MDMProfileSpec
			var androidSettings []fleet.MDMProfileSpec

			// to keep existing bahavior, if any of the custom
			// settings is provided, make the map a non-nil map
			if len(spec.MDM.MacOSSettings.CustomSettings) > 0 ||
				len(spec.MDM.WindowsSettings.CustomSettings) > 0 ||
				len(spec.MDM.AndroidSettings.CustomSettings) > 0 {
				if m == nil {
					m = make(map[string]profileSpecsByPlatform)
				}
			}

			if len(spec.MDM.MacOSSettings.CustomSettings) > 0 {
				if err := json.Unmarshal(spec.MDM.MacOSSettings.CustomSettings, &macOSSettings); err != nil {
					return nil, profileSpecsDecodeError(spec.Name, "apple_settings", err)
				}
				if macOSSettings == nil {
					// to be consistent with the AppConfig custom settings, set it to an
					// empty slice if the provided custom settings are present but empty.
					macOSSettings = []fleet.MDMProfileSpec{}
				}
			}
			if len(spec.MDM.WindowsSettings.CustomSettings) > 0 {
				if err := json.Unmarshal(spec.MDM.WindowsSettings.CustomSettings, &windowsSettings); err != nil {
					return nil, profileSpecsDecodeError(spec.Name, "windows_settings", err)
				}
				if windowsSettings == nil {
					// to be consistent with the AppConfig custom settings, set it to an
					// empty slice if the provided custom settings are present but empty.
					windowsSettings = []fleet.MDMProfileSpec{}
				}
			}
			if len(spec.MDM.AndroidSettings.CustomSettings) > 0 {
				if err := json.Unmarshal(spec.MDM.AndroidSettings.CustomSettings, &androidSettings); err != nil {
					return nil, profileSpecsDecodeError(spec.Name, "android_settings", err)
				}
				if androidSettings == nil {
					// to be consistent with the AppConfig custom settings, set it to an
					// empty slice if the provided custom settings are present but empty.
					androidSettings = []fleet.MDMProfileSpec{}
				}
			}

			// TODO: validate equal names here and API?
			var result profileSpecsByPlatform
			if macOSSettings != nil {
				result.macos = macOSSettings
			}
			if windowsSettings != nil {
				result.windows = windowsSettings
			}
			if androidSettings != nil {
				result.android = androidSettings
			}

			if macOSSettings != nil || windowsSettings != nil || androidSettings != nil {
				m[spec.Name] = result
			}
		}
	}
	return m, nil
}

func extractTmSpecsSoftwarePackages(tmSpecs []json.RawMessage) map[string][]fleet.SoftwarePackageSpec {
	var m map[string][]fleet.SoftwarePackageSpec
	for _, tm := range tmSpecs {
		var spec struct {
			Name     string          `json:"name"`
			Software json.RawMessage `json:"software"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name != "" && len(spec.Software) > 0 {
			if m == nil {
				m = make(map[string][]fleet.SoftwarePackageSpec)
			}
			var software fleet.SoftwareSpec
			var packages []fleet.SoftwarePackageSpec
			if err := json.Unmarshal(spec.Software, &software); err != nil {
				// ignore, will fail in apply team specs call
				continue
			}
			if !software.Packages.Valid {
				// to be consistent with the AppConfig custom settings, set it to an
				// empty slice if the provided custom settings are present but empty.
				packages = []fleet.SoftwarePackageSpec{}
			} else {
				packages = software.Packages.Value
			}
			m[spec.Name] = packages
		}
	}
	return m
}

func extractTmSpecsFleetMaintainedApps(tmSpecs []json.RawMessage) map[string][]fleet.SoftwarePackageSpec {
	var m map[string][]fleet.SoftwarePackageSpec
	for _, tm := range tmSpecs {
		var spec struct {
			Name     string          `json:"name"`
			Software json.RawMessage `json:"software"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name != "" && len(spec.Software) > 0 {
			if m == nil {
				m = make(map[string][]fleet.SoftwarePackageSpec)
			}
			var software fleet.SoftwareSpec
			var packages []fleet.SoftwarePackageSpec
			if err := json.Unmarshal(spec.Software, &software); err != nil {
				// ignore, will fail in apply team specs call
				continue
			}
			if !software.FleetMaintainedApps.Valid {
				// to be consistent with the AppConfig custom settings, set it to an
				// empty slice if the provided custom settings are present but empty.
				packages = []fleet.SoftwarePackageSpec{}
			} else {
				for _, app := range software.FleetMaintainedApps.Value {
					packages = append(packages, app.ToSoftwarePackageSpec())
				}
			}
			m[spec.Name] = packages
		}
	}

	return m
}

func extractTmSpecsSoftwareApps(tmSpecs []json.RawMessage) map[string][]fleet.TeamSpecAppStoreApp {
	var m map[string][]fleet.TeamSpecAppStoreApp
	for _, tm := range tmSpecs {
		var spec struct {
			Name     string          `json:"name"`
			Software json.RawMessage `json:"software"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name != "" && len(spec.Software) > 0 {
			if m == nil {
				m = make(map[string][]fleet.TeamSpecAppStoreApp)
			}
			var software fleet.SoftwareSpec
			var apps []fleet.TeamSpecAppStoreApp
			if err := json.Unmarshal(spec.Software, &software); err != nil {
				// ignore, will fail in apply team specs call
				continue
			}
			if !software.AppStoreApps.Valid {
				// to be consistent with the AppConfig custom settings, set it to an
				// empty slice if the provided custom settings are present but empty.
				apps = []fleet.TeamSpecAppStoreApp{}
			} else {
				apps = software.AppStoreApps.Value
			}
			m[spec.Name] = apps
		}
	}
	return m
}

func extractTmSpecsScripts(tmSpecs []json.RawMessage) (map[string][]string, error) {
	var m map[string][]string
	for _, tm := range tmSpecs {
		var spec struct {
			Name    string          `json:"name"`
			Scripts json.RawMessage `json:"scripts"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name != "" && len(spec.Scripts) > 0 {
			if m == nil {
				m = make(map[string][]string)
			}
			var scripts []string
			if err := decodeSpecValue(fmt.Sprintf("fleet %q: scripts", spec.Name), spec.Scripts, &scripts); err != nil {
				return nil, err
			}
			if scripts == nil {
				// to be consistent with the AppConfig custom settings, set it to an
				// empty slice if the provided custom settings are present but empty.
				scripts = []string{}
			}
			m[spec.Name] = scripts
		}
	}
	return m, nil
}

// returns the setup_experience keyed by team name.
func extractTmSpecsMacOSSetup(tmSpecs []json.RawMessage) (map[string]*fleet.GitOpsMacOSSetup, error) {
	var m map[string]*fleet.GitOpsMacOSSetup
	for _, tm := range tmSpecs {
		var spec struct {
			Name string `json:"name"`
			MDM  struct {
				MacOSSetup json.RawMessage `json:"setup_experience"`
			} `json:"mdm"`
		}
		if err := json.Unmarshal(tm, &spec); err != nil {
			// ignore, this will fail in the call to apply team specs
			continue
		}
		spec.Name = norm.NFC.String(spec.Name)
		if spec.Name == "" {
			continue
		}
		var setup fleet.GitOpsMacOSSetup
		if len(spec.MDM.MacOSSetup) > 0 {
			if _, err := decodeSetupItems(fmt.Sprintf("fleet %q: ", spec.Name), spec.MDM.MacOSSetup); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(spec.MDM.MacOSSetup, &setup); err != nil {
				// ignore, the other settings are sent to the server, which rejects them
				continue
			}
		}
		if m == nil {
			m = make(map[string]*fleet.GitOpsMacOSSetup)
		}
		m[spec.Name] = &setup
	}
	return m, nil
}

func (c *Client) SaveEnvSecrets(alreadySaved map[string]string, toSave map[string]string, dryRun bool) error {
	if len(toSave) == 0 {
		return nil
	}
	// Figure out which secrets need to be saved
	var secretsToSave []fleet.SecretVariable
	for key, value := range toSave {
		if _, ok := alreadySaved[key]; !ok {
			secretsToSave = append(secretsToSave, fleet.SecretVariable{Name: key, Value: value})
			alreadySaved[key] = value
		}
	}
	if len(secretsToSave) == 0 {
		return nil
	}
	return c.SaveSecretVariables(secretsToSave, dryRun)
}

// allGoogleWorkspaceEntriesEmpty reports whether every google_workspace entry in
// a GitOps org_settings.integrations payload has only empty fields. Such entries
// (e.g. produced by unset GitOps variables) are treated as "not configured" so
// the integration is cleared rather than failing validation. An empty list also
// returns true.
func allGoogleWorkspaceEntriesEmpty(entries []any) bool {
	for _, e := range entries {
		m, ok := e.(map[string]any)
		if !ok {
			return false
		}
		for _, v := range m {
			switch t := v.(type) {
			case nil:
			case string:
				if strings.TrimSpace(t) != "" {
					return false
				}
			case map[string]any:
				if len(t) != 0 {
					return false
				}
			case []any:
				if len(t) != 0 {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

func defaultUnsetToFalse(settings ...*optjson.Bool) {
	for _, s := range settings {
		if !s.Valid {
			*s = optjson.SetBool(false)
		}
	}
}

// DoGitOpsOptions controls how DoGitOps applies a config.
type DoGitOpsOptions struct {
	DryRun bool
	// DeferAppStoreApps leaves the fleet's App Store apps as they are and skips the cleanup of unused categories.
	// Policies resolve their apps from teamsVPPApps. The caller must apply the config again without it.
	DeferAppStoreApps bool
}

// DoGitOps applies the GitOps config to Fleet.
func (c *Client) DoGitOps(
	ctx context.Context,
	incoming *spec.GitOps,
	fullFilename string,
	logf func(format string, args ...interface{}),
	opts DoGitOpsOptions,
	teamDryRunAssumptions *fleet.TeamSpecsDryRunAssumptions,
	appConfig *fleet.EnrichedAppConfig, // pass-by-ref to build lists
	teamsSoftwareInstallers map[string][]fleet.SoftwarePackageResponse,
	teamsVPPApps map[string][]fleet.VPPAppResponse,
	teamsScripts map[string][]fleet.ScriptResponse,
	iconSettings *fleet.IconGitOpsSettings,
) (*fleet.TeamSpecsDryRunAssumptions, error) {
	dryRun := opts.DryRun
	baseDir := filepath.Dir(fullFilename)
	filename := filepath.Base(fullFilename)
	var teamAssumptions *fleet.TeamSpecsDryRunAssumptions
	var windowsEULAPath string
	var err error
	logFn := func(format string, args ...interface{}) {
		if logf != nil {
			logf(format, args...)
		}
	}
	scripts := make([]interface{}, len(incoming.Controls.Scripts))
	for i, script := range incoming.Controls.Scripts {
		scripts[i] = *script.Path
	}
	var mdmAppConfig map[string]interface{}
	var team map[string]interface{}

	var eulaPath string

	group := spec.Group{} // as we parse the incoming gitops spec, we'll build out various group specs that will each be applied separately

	// Check GitOps exception enforcement. When an entity type is excepted:
	// - If the key is present in the YAML, fail with an error (premium tier only)
	// - If the key is absent, it's a no-op (existing entities preserved).
	// When an entity type is NOT excepted:
	// - If the key is absent, all entities of that type are deleted.
	var exceptions fleet.GitOpsExceptions
	if appConfig != nil {
		exceptions = appConfig.GitOpsConfig.Exceptions
		if appConfig.License.IsPremium() {
			changeManagementURL := strings.TrimRight(appConfig.ServerSettings.ServerURL, "/") + "/settings/integrations/change-management"
			if exceptions.Labels && incoming.LabelsPresent {
				return nil, fmt.Errorf(
					`"labels" is excepted from GitOps management. Remove the "labels:" key from your GitOps file or disable the exception in Fleet settings at %s`, changeManagementURL,
				)
			}
			if exceptions.Secrets && incoming.SecretsPresent {
				return nil, fmt.Errorf(
					`"secrets" is excepted from GitOps management. Remove the "secrets:" key from your GitOps file or disable the exception in Fleet settings at %s`, changeManagementURL,
				)
			}
			if exceptions.Software && incoming.SoftwarePresent && incoming.TeamName != nil {
				return nil, fmt.Errorf(
					`"software" is excepted from GitOps management. Remove the "software:" key from your GitOps file or disable the exception in Fleet settings at %s`, changeManagementURL,
				)
			}
		}
	}

	var orgLogoActions []orgLogoAction
	if incoming.TeamName == nil {
		// OrgSettings is the basis of the group AppConfig, but we will be adding and removing some
		// items because the GitOps structure is not the same as the AppConfig structure.
		group.AppConfig = incoming.OrgSettings

		// Agent options is a top-level key in the GitOps file but is also stored in the AppConfig.
		group.AppConfig.(map[string]interface{})["agent_options"] = incoming.AgentOptions

		// Enroll secrets are managed separately in Client.ApplyGroup, so we remove them from the
		// OrgSettings so that they are not applied as part of the AppConfig.
		// If secrets are not excepted and key is absent, treat as delete-all.
		if !exceptions.Secrets && !incoming.SecretsPresent {
			incoming.OrgSettings["secrets"] = make([]*fleet.EnrollSecret, 0)
		}
		if orgSecrets, ok := incoming.OrgSettings["secrets"]; ok && (!exceptions.Secrets || !appConfig.License.IsPremium()) {
			group.EnrollSecret = &fleet.EnrollSecretSpec{Secrets: orgSecrets.([]*fleet.EnrollSecret)}
		}
		delete(incoming.OrgSettings, "secrets")

		// Certificate authorities are managed separately in Client.ApplyGroup, so we remove them from the
		// OrgSettings so that they are not applied as part of the AppConfig.
		groupedCAs, err := fleet.ValidateCertificateAuthoritiesSpec(incoming.OrgSettings["certificate_authorities"])
		if err != nil {
			return nil, fmt.Errorf("invalid certificate_authorities: %w", err)
		}
		group.CertificateAuthorities = groupedCAs
		delete(incoming.OrgSettings, "certificate_authorities")

		// Microsoft Graph credentials are applied through their own endpoint too, so they are lifted out of
		// OrgSettings for the same reason and must not reach the AppConfig PATCH.
		graphCreds, err := fleet.ParseMicrosoftGraphCredentials(incoming.OrgSettings["microsoft_graph_credentials"])
		if err != nil {
			return nil, fmt.Errorf("invalid microsoft_graph_credentials: %w", err)
		}
		group.MicrosoftGraphCredentials = &graphCreds
		delete(incoming.OrgSettings, "microsoft_graph_credentials")

		// Plan PUT uploads and strip the gitops-only `path` keys, which
		// aren't part of fleet.OrgInfo. URL changes ride on the PATCH.
		orgLogoActions, err = c.planAndStripOrgLogos(incoming.OrgSettings, baseDir, dryRun, logFn)
		if err != nil {
			return nil, err
		}

		resets, err := applyGitOpsOrgSettingsDefaults(incoming.OrgSettings, appConfig)
		if err != nil {
			return nil, err
		}
		for _, section := range gitOpsHighRiskOrgSettings {
			if keys := resets[section]; len(keys) > 0 {
				verb := "set"
				if dryRun {
					verb = "would've set"
				}
				logFn("[!] %s org_settings.%s to defaults because not defined in YAML: %s\n", verb, section, strings.Join(keys, ", "))
			}
		}

		// windows_eula is applied after ApplyGroup, see doGitOpsWindowsEULA. The
		// file is checked here, before labels or settings are applied, so a bad
		// path can't leave Windows MDM turned on without its agreement.
		windowsEULAPath, err = takeWindowsEULAPath(incoming.OrgSettings, baseDir)
		if err != nil {
			return nil, err
		}

		// Update labels if there were any changes.
		if incoming.LabelChangesSummary.HasChanges() {
			err := c.doGitOpsLabels(incoming, logFn, dryRun)
			if err != nil {
				return nil, err
			}
		}

		// Features
		var features any
		var ok bool
		if features, ok = group.AppConfig.(map[string]any)["features"]; !ok || features == nil {
			features = map[string]any{}
			group.AppConfig.(map[string]any)["features"] = features
		}
		features, ok = features.(map[string]any)
		if !ok {
			return nil, errors.New("org_settings.features config is not a map")
		}
		if enableSoftwareInventory, ok := features.(map[string]any)["enable_software_inventory"]; !ok || enableSoftwareInventory == nil {
			features.(map[string]any)["enable_software_inventory"] = true
		}
		if enableHostUsers, ok := features.(map[string]any)["enable_host_users"]; !ok || enableHostUsers == nil {
			features.(map[string]any)["enable_host_users"] = true
		}
		// historical_data sub-keys default to true on every gitops apply so a
		// deployment that doesn't pin them in YAML keeps dashboard collection
		// enabled. Mirrors the enable_software_inventory carve-out above.
		if err := ensureHistoricalDataDefaults(features.(map[string]any)); err != nil {
			return nil, fmt.Errorf("org_settings.%w", err)
		}

		// Integrations
		var integrations interface{}
		if integrations, ok = group.AppConfig.(map[string]interface{})["integrations"]; !ok || integrations == nil {
			integrations = map[string]interface{}{}
			group.AppConfig.(map[string]interface{})["integrations"] = integrations
		}
		integrations, ok = integrations.(map[string]interface{})
		if !ok {
			return nil, errors.New("org_settings.integrations config is not a map")
		}
		if jira, ok := integrations.(map[string]interface{})["jira"]; !ok || jira == nil {
			integrations.(map[string]interface{})["jira"] = []interface{}{}
		}
		if zendesk, ok := integrations.(map[string]interface{})["zendesk"]; !ok || zendesk == nil {
			integrations.(map[string]interface{})["zendesk"] = []interface{}{}
		}
		if googleCal, ok := integrations.(map[string]interface{})["google_calendar"]; !ok || googleCal == nil {
			integrations.(map[string]interface{})["google_calendar"] = []interface{}{}
		}
		// Google Workspace is cleared when it is not set, set to empty, or when all
		// of its entries have only empty fields (e.g. from unset GitOps variables),
		// so the declarative "absent means remove" behavior holds.
		if gw, ok := integrations.(map[string]any)["google_workspace"]; !ok || gw == nil {
			integrations.(map[string]any)["google_workspace"] = []any{}
		} else if gwList, ok := gw.([]any); ok && allGoogleWorkspaceEntriesEmpty(gwList) {
			integrations.(map[string]any)["google_workspace"] = []any{}
		}
		// Google conditional access is turned off when it is not set: sending the key as null
		// tells the server so, where a missing key keeps it for older fleetctl versions.
		if _, ok := integrations.(map[string]any)["google_conditional_access"]; !ok {
			integrations.(map[string]any)["google_conditional_access"] = json.RawMessage("null")
		}
		if err := ensureEntraConditionalAccessDefaults(integrations.(map[string]any)); err != nil {
			return nil, fmt.Errorf("org_settings.%w", err)
		}
		if conditionalAccessEnabled, ok := integrations.(map[string]interface{})["conditional_access_enabled"]; !ok || conditionalAccessEnabled == nil {
			integrations.(map[string]interface{})["conditional_access_enabled"] = false
		}
		if idpURLs, ok := integrations.(map[string]any)["certificates_idp_introspection_urls"]; !ok || idpURLs == nil {
			integrations.(map[string]any)["certificates_idp_introspection_urls"] = []any{}
		}
		if idpClientIDs, ok := integrations.(map[string]any)["certificates_idp_client_ids"]; !ok || idpClientIDs == nil {
			integrations.(map[string]any)["certificates_idp_client_ids"] = []any{}
		}
		if requireHostEndUserBinding, ok := integrations.(map[string]any)["certificates_disable_host_end_user_binding"]; !ok || requireHostEndUserBinding == nil {
			integrations.(map[string]any)["certificates_disable_host_end_user_binding"] = false
		}
		// ensure that legacy certificate authorities are not set in integrations
		if _, ok := integrations.(map[string]interface{})["ndes_scep_proxy"]; ok {
			return nil, errors.New("org_settings.integrations.ndes_scep_proxy is not supported, please use org_settings.certificate_authorities.ndes_scep_proxy instead")
		}
		if _, ok := integrations.(map[string]interface{})["digicert"]; ok {
			return nil, errors.New("org_settings.integrations.digicert is not supported, please use org_settings.certificate_authorities.digicert instead")
		}
		if _, ok := integrations.(map[string]interface{})["custom_scep_proxy"]; ok {
			return nil, errors.New("org_settings.integrations.custom_scep_proxy is not supported, please use org_settings.certificate_authorities.custom_scep_proxy instead")
		}

		// Ensure webhooks settings exists
		webhookSettings, ok := group.AppConfig.(map[string]any)["webhook_settings"]
		if !ok || webhookSettings == nil {
			webhookSettings = map[string]any{}
			group.AppConfig.(map[string]any)["webhook_settings"] = webhookSettings
		}

		activitiesWebhook, ok := webhookSettings.(map[string]any)["activities_webhook"]
		if !ok || activitiesWebhook == nil {
			activitiesWebhook = map[string]any{}
			webhookSettings.(map[string]any)["activities_webhook"] = activitiesWebhook
		}
		// make sure the "enable" key either exists, or set to false
		if _, ok := activitiesWebhook.(map[string]any)["enable_activities_webhook"]; !ok {
			activitiesWebhook.(map[string]any)["enable_activities_webhook"] = false
		}

		hostStatusWebhook, ok := webhookSettings.(map[string]any)["host_status_webhook"]
		if !ok || hostStatusWebhook == nil {
			hostStatusWebhook = map[string]any{}
			webhookSettings.(map[string]any)["host_status_webhook"] = hostStatusWebhook
		}
		if _, ok := hostStatusWebhook.(map[string]any)["enable_host_status_webhook"]; !ok {
			hostStatusWebhook.(map[string]any)["enable_host_status_webhook"] = false
		}

		failingPoliciesWebhook, ok := webhookSettings.(map[string]any)["failing_policies_webhook"]
		if !ok || failingPoliciesWebhook == nil {
			failingPoliciesWebhook = map[string]any{}
			webhookSettings.(map[string]any)["failing_policies_webhook"] = failingPoliciesWebhook
		}
		if _, ok := failingPoliciesWebhook.(map[string]any)["enable_failing_policies_webhook"]; !ok {
			failingPoliciesWebhook.(map[string]any)["enable_failing_policies_webhook"] = false
		}

		vulnerabilitiesWebhook, ok := webhookSettings.(map[string]any)["vulnerabilities_webhook"]
		if !ok || vulnerabilitiesWebhook == nil {
			vulnerabilitiesWebhook = map[string]any{}
			webhookSettings.(map[string]any)["vulnerabilities_webhook"] = vulnerabilitiesWebhook
		}
		if _, ok := vulnerabilitiesWebhook.(map[string]any)["enable_vulnerabilities_webhook"]; !ok {
			vulnerabilitiesWebhook.(map[string]any)["enable_vulnerabilities_webhook"] = false
		}

		// Ensure mdm config exists
		mdmConfig, ok := group.AppConfig.(map[string]interface{})["mdm"]
		if !ok || mdmConfig == nil {
			mdmConfig = map[string]interface{}{}
			group.AppConfig.(map[string]interface{})["mdm"] = mdmConfig
		}
		mdmAppConfig, ok = mdmConfig.(map[string]interface{})
		if !ok {
			return nil, errors.New("org_settings.mdm config is not a map")
		}

		if appConfig.License.IsPremium() {
			if _, ok := mdmAppConfig["apple_business"]; !ok {
				mdmAppConfig["apple_business"] = []any{}
			}
		}

		// Put in default value for volume_purchasing_program to clear the configuration if it's not set.
		if v, ok := mdmAppConfig["volume_purchasing_program"]; !ok || v == nil {
			mdmAppConfig["volume_purchasing_program"] = []any{}
		}

		// Put in default values for macos_migration
		if incoming.Controls.MacOSMigration != nil {
			mdmAppConfig["macos_migration"] = incoming.Controls.MacOSMigration
		} else {
			mdmAppConfig["macos_migration"] = map[string]interface{}{}
		}
		macOSMigration := mdmAppConfig["macos_migration"].(map[string]interface{})
		if enable, ok := macOSMigration["enable"]; !ok || enable == nil {
			macOSMigration["enable"] = false
		}
		// Put in default value for apple_account_provisioning to clear the
		// configuration if it's not set in the gitops config.
		if incoming.Controls.AppleAccountProvisioning != nil {
			mdmAppConfig["apple_account_provisioning"] = incoming.Controls.AppleAccountProvisioning
		} else {
			mdmAppConfig["apple_account_provisioning"] = map[string]any{}
		}
		// Put in default values for windows_mdm_enabled
		mdmAppConfig["windows_mdm_enabled"] = incoming.Controls.WindowsEnabledAndConfigured
		if incoming.Controls.WindowsEnabledAndConfigured != nil {
			mdmAppConfig["windows_mdm_enabled"] = incoming.Controls.WindowsEnabledAndConfigured
		} else {
			mdmAppConfig["windows_mdm_enabled"] = false
		}
		// Put in default values for windows_mdm_migration_enabled
		mdmAppConfig["windows_mdm_migration_enabled"] = incoming.Controls.WindowsMigrationEnabled
		if incoming.Controls.WindowsMigrationEnabled == nil {
			mdmAppConfig["windows_mdm_migration_enabled"] = false
		}
		mdmAppConfig["windows_entra_tenant_ids"] = incoming.Controls.WindowsEntraTenantIDs
		if incoming.Controls.WindowsEntraTenantIDs == nil {
			mdmAppConfig["windows_entra_tenant_ids"] = []any{}
		}
		mdmAppConfig["windows_entra_client_ids"] = incoming.Controls.WindowsEntraClientIDs
		if incoming.Controls.WindowsEntraClientIDs == nil {
			mdmAppConfig["windows_entra_client_ids"] = []any{}
		}
		// Put in default values for enable_turn_on_windows_mdm_manually
		mdmAppConfig["enable_turn_on_windows_mdm_manually"] = incoming.Controls.EnableTurnOnWindowsMDMManually
		if incoming.Controls.EnableTurnOnWindowsMDMManually == nil {
			mdmAppConfig["enable_turn_on_windows_mdm_manually"] = false
		}
		if windowsEnabledAndConfiguredAssumption, ok := mdmAppConfig["windows_mdm_enabled"].(bool); ok {
			teamAssumptions = &fleet.TeamSpecsDryRunAssumptions{
				WindowsEnabledAndConfigured: optjson.SetBool(windowsEnabledAndConfiguredAssumption),
			}
		}

		// Put in default values for apple_require_hardware_attestation
		mdmAppConfig["apple_require_hardware_attestation"] = incoming.Controls.AppleRequireHardwareAttestation
		if incoming.Controls.AppleRequireHardwareAttestation == nil {
			mdmAppConfig["apple_require_hardware_attestation"] = false
		}

		mdmAppConfig["only_allow_apple_business_enrollment"] = incoming.Controls.OnlyAllowAppleBusinessEnrollment
		if incoming.Controls.OnlyAllowAppleBusinessEnrollment == nil {
			mdmAppConfig["only_allow_apple_business_enrollment"] = false
		}

		mdmAppConfig["only_allow_android_zero_touch_enrollment"] = incoming.Controls.OnlyAllowAndroidZeroTouchEnrollment
		if incoming.Controls.OnlyAllowAndroidZeroTouchEnrollment == nil {
			mdmAppConfig["only_allow_android_zero_touch_enrollment"] = false
		}

		// unlike the other controls booleans, omitted means true
		mdmAppConfig["enable_profile_validation"] = incoming.Controls.EnableProfileValidation
		if incoming.Controls.EnableProfileValidation == nil {
			mdmAppConfig["enable_profile_validation"] = true
		}
		if v, ok := mdmAppConfig["enable_profile_validation"].(bool); ok {
			if teamAssumptions == nil {
				teamAssumptions = &fleet.TeamSpecsDryRunAssumptions{}
			}
			teamAssumptions.EnableProfileValidation = optjson.SetBool(v)
		}

		mdmAppConfig["android_enabled_and_configured"] = incoming.Controls.AndroidEnabledAndConfigured
		if incoming.Controls.AndroidEnabledAndConfigured != nil {
			mdmAppConfig["android_enabled_and_configured"] = incoming.Controls.AndroidEnabledAndConfigured
		} else {
			mdmAppConfig["android_enabled_and_configured"] = false
		}
		if androidEnabledAndConfiguredAssumption, ok := mdmAppConfig["android_enabled_and_configured"].(bool); ok {
			if teamAssumptions == nil {
				teamAssumptions = &fleet.TeamSpecsDryRunAssumptions{
					AndroidEnabledAndConfigured: optjson.SetBool(androidEnabledAndConfiguredAssumption),
				}
			} else {
				teamAssumptions.AndroidEnabledAndConfigured = optjson.SetBool(androidEnabledAndConfiguredAssumption)
			}
		}
		// A dry run saves no CAs, so fleetctl checks the CA names in fleet files' profiles against these.
		if teamAssumptions == nil {
			teamAssumptions = &fleet.TeamSpecsDryRunAssumptions{}
		}
		teamAssumptions.CertificateAuthorities = groupedCAs

		// check for the eula in the mdmAppConfig. If it exists we want to assign it
		// to eulaPath so that it will be applied later. We always delete it from
		// mdmAppConfig so it will not be applied to the group/team though the
		// ApplyGroup method.
		if endUserLicenseAgreement, exists := mdmAppConfig["end_user_license_agreement"]; !exists || endUserLicenseAgreement == nil || (endUserLicenseAgreement == "") {
			eulaPath = ""
		} else if eulaStr, ok := endUserLicenseAgreement.(string); ok && len(eulaStr) > 0 {
			eulaPath = eulaStr
		}
		delete(mdmAppConfig, "end_user_license_agreement")

		group.AppConfig.(map[string]interface{})["scripts"] = scripts

		// we want to apply the EULA only for the global settings
		if appConfig.License.IsPremium() && appConfig.MDM.EnabledAndConfigured {
			if eulaPath != "" {
				eulaPath = resolveApplyRelativePath(baseDir, eulaPath)
			}
			err = c.doGitOpsEULA(eulaPath, logFn, dryRun)
			if err != nil {
				return nil, err
			}
		}

		// Custom host vitals are global-only and fully declarative: an absent
		// `custom_host_vitals:` key clears all existing definitions. Runs last in
		// this branch, after all local-only validation above, since it fetches
		// current server state over the network to compute the diff.
		if err := c.doGitOpsCustomHostVitals(incoming, logFn, dryRun); err != nil {
			return nil, err
		}

	} else if !incoming.IsNoTeam() {
		team = make(map[string]interface{})
		team["name"] = *incoming.TeamName
		team["agent_options"] = incoming.AgentOptions
		team["host_expiry_settings"] = incoming.TeamSettings["host_expiry_settings"]
		if team["host_expiry_settings"] == nil {
			team["host_expiry_settings"] = fleet.HostExpirySettings{}
		}
		if features, ok := incoming.TeamSettings["features"]; ok {
			team["features"] = features
		}
		team["scripts"] = scripts
		// Software: skip if excepted (key already validated as absent above).
		if !exceptions.Software {
			team["software"] = map[string]any{}
			team["software"].(map[string]any)["app_store_apps"] = incoming.Software.AppStoreApps
			team["software"].(map[string]any)["packages"] = incoming.Software.Packages
			team["software"].(map[string]any)["fleet_maintained_apps"] = incoming.Software.FleetMaintainedApps
		}
		// Secrets: if not excepted and key is absent, treat as delete-all.
		if !exceptions.Secrets && !incoming.SecretsPresent {
			if incoming.TeamSettings == nil {
				incoming.TeamSettings = make(map[string]any)
			}
			incoming.TeamSettings["secrets"] = make([]*fleet.EnrollSecret, 0)
		}
		if teamSecrets, ok := incoming.TeamSettings["secrets"]; ok && (!exceptions.Secrets || !appConfig.License.IsPremium()) {
			team["secrets"] = teamSecrets
		}

		// Ensure webhooks settings exists
		webhookSettings, ok := incoming.TeamSettings["webhook_settings"]
		if !ok || webhookSettings == nil {
			webhookSettings = map[string]any{}
		}

		hostStatusWebhook, ok := webhookSettings.(map[string]any)["host_status_webhook"]
		if !ok || hostStatusWebhook == nil {
			hostStatusWebhook = map[string]any{}
			webhookSettings.(map[string]any)["host_status_webhook"] = hostStatusWebhook
		}
		if _, ok := hostStatusWebhook.(map[string]any)["enable_host_status_webhook"]; !ok {
			hostStatusWebhook.(map[string]any)["enable_host_status_webhook"] = false
		}

		failingPoliciesWebhook, ok := webhookSettings.(map[string]any)["failing_policies_webhook"]
		if !ok || failingPoliciesWebhook == nil {
			failingPoliciesWebhook = map[string]any{}
			webhookSettings.(map[string]any)["failing_policies_webhook"] = failingPoliciesWebhook
		}
		if _, ok := failingPoliciesWebhook.(map[string]any)["enable_failing_policies_webhook"]; !ok {
			failingPoliciesWebhook.(map[string]any)["enable_failing_policies_webhook"] = false
		}

		hostActivitiesWebhook, ok := webhookSettings.(map[string]any)["host_activities_webhook"]
		if !ok || hostActivitiesWebhook == nil {
			hostActivitiesWebhook = map[string]any{}
			webhookSettings.(map[string]any)["host_activities_webhook"] = hostActivitiesWebhook
		}
		if _, ok := hostActivitiesWebhook.(map[string]any)["enable_host_activities_webhook"]; !ok {
			hostActivitiesWebhook.(map[string]any)["enable_host_activities_webhook"] = false
		}

		team["webhook_settings"] = webhookSettings

		// Features
		var features any
		if features, ok = team["features"]; !ok || features == nil {
			features = map[string]any{}
			team["features"] = features
		}
		features, ok = features.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Fleet %s features config is not a map", *incoming.TeamName)
		}
		if enableSoftwareInventory, ok := features.(map[string]any)["enable_software_inventory"]; !ok || enableSoftwareInventory == nil {
			features.(map[string]any)["enable_software_inventory"] = true
		}
		if enableHostUsers, ok := features.(map[string]any)["enable_host_users"]; !ok || enableHostUsers == nil {
			features.(map[string]any)["enable_host_users"] = true
		}
		// historical_data sub-keys default to true on every gitops apply.
		// See ensureHistoricalDataDefaults for the rationale.
		if err := ensureHistoricalDataDefaults(features.(map[string]any)); err != nil {
			return nil, fmt.Errorf("Fleet %s %w", *incoming.TeamName, err)
		}

		// Integrations
		var integrations interface{}
		if integrations, ok = incoming.TeamSettings["integrations"]; !ok || integrations == nil {
			integrations = map[string]interface{}{}
		}
		team["integrations"] = integrations
		_, ok = integrations.(map[string]interface{})
		if !ok {
			return nil, errors.New("settings.integrations config is not a map")
		}

		if googleCal, ok := integrations.(map[string]interface{})["google_calendar"]; !ok || googleCal == nil {
			integrations.(map[string]interface{})["google_calendar"] = map[string]interface{}{}
		} else {
			_, ok = googleCal.(map[string]interface{})
			if !ok {
				return nil, errors.New("settings.integrations.google_calendar config is not a map")
			}
		}

		if conditionalAccessEnabled, ok := integrations.(map[string]interface{})["conditional_access_enabled"]; !ok || conditionalAccessEnabled == nil {
			integrations.(map[string]interface{})["conditional_access_enabled"] = false
		} else {
			_, ok = conditionalAccessEnabled.(bool)
			if !ok {
				return nil, errors.New("settings.integrations.conditional_access_enabled config is not a bool")
			}
		}

		team["mdm"] = map[string]interface{}{}
		mdmAppConfig = team["mdm"].(map[string]interface{})
	}

	// name_template (host name template) applies to fleets and to the global
	// config for "No team": for "No team" the controls are merged onto the global
	// config upstream (extractControlsForNoTeam), so it rides the global/team
	// apply block below.
	nameTemplate := ""
	if incoming.Controls.NameTemplate != nil {
		var ok bool
		nameTemplate, ok = incoming.Controls.NameTemplate.(string)
		if !ok {
			return nil, errors.New("controls.name_template must be a string")
		}
	}

	if !incoming.IsNoTeam() {
		mdmAppConfig["name_template"] = nameTemplate

		// Common controls settings between org and team settings
		// Put in default values for apple_settings
		if incoming.Controls.MacOSSettings != nil {
			mdmAppConfig["apple_settings"] = incoming.Controls.MacOSSettings
		} else {
			mdmAppConfig["apple_settings"] = fleet.GitOpsMacOSSettings{
				CustomSettings: []fleet.MDMProfileSpec{},
			}
		}
		// Put in default values for macos_updates
		if incoming.Controls.MacOSUpdates != nil {
			mdmAppConfig["macos_updates"] = incoming.Controls.MacOSUpdates
		} else {
			mdmAppConfig["macos_updates"] = map[string]interface{}{}
		}
		macOSUpdates := mdmAppConfig["macos_updates"].(map[string]interface{})
		if minimumVersion, ok := macOSUpdates["minimum_version"]; !ok || minimumVersion == nil {
			macOSUpdates["minimum_version"] = ""
		}
		if deadline, ok := macOSUpdates["deadline"]; !ok || deadline == nil {
			macOSUpdates["deadline"] = ""
		}
		// Send an explicit null when the file omits deadline_days, otherwise the
		// PATCH would leave a previously stored value in place and the YAML would
		// stop being the source of truth.
		if _, ok := macOSUpdates["deadline_days"]; !ok {
			macOSUpdates["deadline_days"] = nil
		}

		// When update_new_hosts isn't explicitly set, derive it from whether OS updates
		// are configured: default to true when both minimum_version and deadline are set
		// (kept for backward compatibility) and false otherwise. Defaulting to false when
		// updates aren't configured prevents a previously stored "true" from sticking
		// around once minimum_version/deadline are cleared.
		if macOSUpdates["update_new_hosts"] == nil {
			// "latest" mode has no deadline — deadline_days replaces it — so the
			// deadline check alone would read as "not configured" and silently
			// leave new hosts unenforced.
			enforcingLatest := macOSUpdates["minimum_version"] == fleet.AppleOSUpdateLatestVersion &&
				macOSUpdates["deadline_days"] != nil
			macOSUpdates["update_new_hosts"] = enforcingLatest ||
				(macOSUpdates["minimum_version"] != "" && macOSUpdates["deadline"] != "")
		}

		// Put in default values for ios_updates
		if incoming.Controls.IOSUpdates != nil {
			mdmAppConfig["ios_updates"] = incoming.Controls.IOSUpdates
		} else {
			mdmAppConfig["ios_updates"] = map[string]interface{}{}
		}
		iOSUpdates := mdmAppConfig["ios_updates"].(map[string]interface{})
		if minimumVersion, ok := iOSUpdates["minimum_version"]; !ok || minimumVersion == nil {
			iOSUpdates["minimum_version"] = ""
		}
		if deadline, ok := iOSUpdates["deadline"]; !ok || deadline == nil {
			iOSUpdates["deadline"] = ""
		}
		if _, ok := iOSUpdates["deadline_days"]; !ok {
			iOSUpdates["deadline_days"] = nil
		}
		// update_new_hosts is only used for macOS so ignore any values posted for iOS
		iOSUpdates["update_new_hosts"] = nil

		// Put in default values for ipados_updates
		if incoming.Controls.IPadOSUpdates != nil {
			mdmAppConfig["ipados_updates"] = incoming.Controls.IPadOSUpdates
		} else {
			mdmAppConfig["ipados_updates"] = map[string]interface{}{}
		}
		iPadOSUpdates := mdmAppConfig["ipados_updates"].(map[string]interface{})
		if minimumVersion, ok := iPadOSUpdates["minimum_version"]; !ok || minimumVersion == nil {
			iPadOSUpdates["minimum_version"] = ""
		}
		if deadline, ok := iPadOSUpdates["deadline"]; !ok || deadline == nil {
			iPadOSUpdates["deadline"] = ""
		}
		if _, ok := iPadOSUpdates["deadline_days"]; !ok {
			iPadOSUpdates["deadline_days"] = nil
		}
		// update_new_hosts is only used for macOS so ignore any values posted for iPadOS
		iPadOSUpdates["update_new_hosts"] = nil

		// Put in default values for tvos_updates
		if incoming.Controls.TvOSUpdates != nil {
			mdmAppConfig["tvos_updates"] = incoming.Controls.TvOSUpdates
		} else {
			mdmAppConfig["tvos_updates"] = map[string]any{}
		}
		tvOSUpdates := mdmAppConfig["tvos_updates"].(map[string]any)
		if minimumVersion, ok := tvOSUpdates["minimum_version"]; !ok || minimumVersion == nil {
			tvOSUpdates["minimum_version"] = ""
		}
		if deadline, ok := tvOSUpdates["deadline"]; !ok || deadline == nil {
			tvOSUpdates["deadline"] = ""
		}
		if _, ok := tvOSUpdates["deadline_days"]; !ok {
			tvOSUpdates["deadline_days"] = nil
		}
		// update_new_hosts is only used for macOS so ignore any values posted for tvOS
		tvOSUpdates["update_new_hosts"] = nil

		// Put in default values for setup_experience
		if incoming.Controls.MacOSSetup != nil {
			incoming.Controls.MacOSSetup.SetDefaultsIfNeeded()
			mdmAppConfig["setup_experience"] = incoming.Controls.MacOSSetup
		} else {
			mdmAppConfig["setup_experience"] = fleet.NewGitOpsMacOSSetupWithDefaults()
		}
		// Put in default values for windows_settings
		if incoming.Controls.WindowsSettings != nil {
			mdmAppConfig["windows_settings"] = incoming.Controls.WindowsSettings
		} else {
			mdmAppConfig["windows_settings"] = fleet.GitOpsWindowsSettings{
				CustomSettings: optjson.Slice[fleet.MDMProfileSpec]{Value: []fleet.MDMProfileSpec{}},
			}
		}
		if incoming.Controls.LinuxSettings != nil {
			mdmAppConfig["linux_settings"] = incoming.Controls.LinuxSettings
		} else {
			mdmAppConfig["linux_settings"] = fleet.LinuxSettings{}
		}
		// Put in default values for android_settings
		if incoming.Controls.AndroidSettings != nil {
			mdmAppConfig["android_settings"] = incoming.Controls.AndroidSettings
		} else {
			mdmAppConfig["android_settings"] = fleet.GitOpsAndroidSettings{
				CustomSettings: optjson.Slice[fleet.MDMProfileSpec]{Value: []fleet.MDMProfileSpec{}},
			}
		}

		// Put in default values for windows_updates
		if incoming.Controls.WindowsUpdates != nil {
			mdmAppConfig["windows_updates"] = incoming.Controls.WindowsUpdates
		} else {
			mdmAppConfig["windows_updates"] = map[string]interface{}{}
		}
		if appConfig.License.IsPremium() {
			windowsUpdates := mdmAppConfig["windows_updates"].(map[string]interface{})
			if deadlineDays, ok := windowsUpdates["deadline_days"]; !ok || deadlineDays == nil {
				windowsUpdates["deadline_days"] = nil
			}
			if gracePeriodDays, ok := windowsUpdates["grace_period_days"]; !ok || gracePeriodDays == nil {
				windowsUpdates["grace_period_days"] = nil
			}
		}

		macOSSettings := mdmAppConfig["apple_settings"].(fleet.GitOpsMacOSSettings)
		windowsSettings := mdmAppConfig["windows_settings"].(fleet.GitOpsWindowsSettings)
		linuxSettings := mdmAppConfig["linux_settings"].(fleet.LinuxSettings)

		if incoming.Controls.EnableDiskEncryption != nil {
			switch {
			case macOSSettings.EnableDiskEncryption.Set:
				return nil, errors.New("controls.apple_settings.enable_disk_encryption and controls.enable_disk_encryption cannot both be set")
			case macOSSettings.EnableEscrowDiskEncryptionKey.Set:
				return nil, errors.New("controls.apple_settings.enable_escrow_disk_encryption_key and controls.enable_disk_encryption cannot both be set")
			case windowsSettings.EnableDiskEncryption.Set:
				return nil, errors.New("controls.windows_settings.enable_disk_encryption and controls.enable_disk_encryption cannot both be set")
			case linuxSettings.EnableEscrowDiskEncryptionKey.Set:
				return nil, errors.New("controls.linux_settings.enable_escrow_disk_encryption_key and controls.enable_disk_encryption cannot both be set")
			}
		}

		if windowsSettings.RequireBitLockerPIN.Set && incoming.Controls.RequireBitLockerPIN != nil {
			return nil, errors.New("controls.windows_settings.require_bitlocker_pin and controls.windows_require_bitlocker_pin cannot both be set")
		}

		enableDiskEncryption, ok := incoming.Controls.EnableDiskEncryption.(bool)
		if incoming.Controls.EnableDiskEncryption != nil && !ok {
			return nil, errors.New("controls.enable_disk_encryption must be a boolean")
		}
		enableRecoveryLockPassword, ok := incoming.Controls.EnableRecoveryLockPassword.(bool)
		if incoming.Controls.EnableRecoveryLockPassword != nil && !ok {
			return nil, errors.New("controls.macos_recovery_lock_password_enabled must be a boolean")
		}
		requireBitLockerPIN := windowsSettings.RequireBitLockerPIN.Value
		if incoming.Controls.RequireBitLockerPIN != nil {
			requireBitLockerPIN, ok = incoming.Controls.RequireBitLockerPIN.(bool)
			if !ok {
				return nil, errors.New("controls.windows_require_bitlocker_pin must be a boolean")
			}
			mdmAppConfig["windows_require_bitlocker_pin"] = requireBitLockerPIN
		}
		if incoming.Controls.EnableDiskEncryption != nil {
			mdmAppConfig["enable_disk_encryption"] = enableDiskEncryption
		}

		// BitLocker PIN needs Windows encryption on; deprecated flat toggle is the fallback when the per-platform key is unset.
		if requireBitLockerPIN {
			windowsDiskEncryption := windowsSettings.EnableDiskEncryption.Value
			if !windowsSettings.EnableDiskEncryption.Set && incoming.Controls.EnableDiskEncryption != nil {
				windowsDiskEncryption = enableDiskEncryption
			}
			if !windowsDiskEncryption {
				return nil, errors.New("controls.windows_settings.enable_disk_encryption must be true if controls.windows_settings.require_bitlocker_pin is true")
			}
		}

		// A disk encryption setting the file omits is off. The
		// deprecated flat key fans out to the per-platform settings
		// server-side, so those are left absent when it is present but
		// defaulted off when it is not.
		if incoming.Controls.EnableDiskEncryption == nil {
			defaultUnsetToFalse(
				&macOSSettings.EnableDiskEncryption,
				&macOSSettings.EnableEscrowDiskEncryptionKey,
				&windowsSettings.EnableDiskEncryption,
				&linuxSettings.EnableEscrowDiskEncryptionKey,
			)
		}
		if incoming.Controls.RequireBitLockerPIN == nil {
			defaultUnsetToFalse(&windowsSettings.RequireBitLockerPIN)
		}
		mdmAppConfig["apple_settings"] = macOSSettings
		mdmAppConfig["windows_settings"] = windowsSettings
		mdmAppConfig["linux_settings"] = linuxSettings

		mdmAppConfig["macos_recovery_lock_password_enabled"] = enableRecoveryLockPassword

		if incoming.TeamName != nil {
			team["gitops_filename"] = filename
			rawTeam, err := json.Marshal(team)
			if err != nil {
				return nil, fmt.Errorf("error marshalling fleet spec: %w", err)
			}
			group.Teams = []json.RawMessage{rawTeam}
			group.TeamsDryRunAssumptions = teamDryRunAssumptions
		}
	}

	// For the fleet-scoped flow, apply fleet labels via an ApplyGroup hook that
	// fires after the fleet is created and before possible label consumers
	// (profiles, software, policies, declarations) are applied.
	var afterTeamApply func(teamIDsByName map[string]uint) error
	if incoming.TeamName != nil && !incoming.IsNoTeam() {
		afterTeamApply = func(teamIDsByName map[string]uint) error {
			if len(teamIDsByName) != 1 {
				return fmt.Errorf("expected 1 fleet spec to be applied, got %d", len(teamIDsByName))
			}
			for _, teamID := range teamIDsByName {
				incoming.TeamID = &teamID
			}
			if incoming.Labels == nil || len(incoming.Labels) > 0 {
				return c.doGitOpsLabels(incoming, logFn, dryRun)
			}
			return nil
		}
	}

	// Apply org settings, scripts, enroll secrets, certificate authorities, team entities (software, scripts, etc.), and controls.
	teamIDsByName, teamsSoftwareInstallers, teamsVPPApps, teamsScripts, err := c.ApplyGroup(ctx, true, &group, baseDir, logf, appConfig, fleet.ApplyClientSpecOptions{
		ApplySpecOptions: fleet.ApplySpecOptions{
			DryRun:    dryRun,
			Overwrite: true,
		},
		ExpandEnvConfigProfiles: true,
		DeferAppStoreApps:       opts.DeferAppStoreApps,
	}, teamsSoftwareInstallers, teamsVPPApps, teamsScripts, &filename, afterTeamApply)
	if err != nil {
		return nil, err
	}

	// Apply org logo uploads/deletes after the AppConfig PATCH succeeded.
	if incoming.TeamName == nil {
		if err := c.doGitOpsOrgLogos(orgLogoActions, dryRun, logFn); err != nil {
			return nil, err
		}
		if err := c.doGitOpsWindowsEULA(windowsEULAPath, appConfig, teamAssumptions, baseDir, dryRun, logFn); err != nil {
			return nil, err
		}
	}

	var teamSoftwareInstallers []fleet.SoftwarePackageResponse
	var teamVPPApps []fleet.VPPAppResponse
	var teamScripts []fleet.ScriptResponse

	if incoming.TeamName != nil {
		if !incoming.IsNoTeam() {
			if len(teamIDsByName) != 1 {
				return nil, fmt.Errorf("expected 1 fleet spec to be applied, got %d", len(teamIDsByName))
			}
			teamID, ok := teamIDsByName[*incoming.TeamName]
			if ok && teamID == 0 {
				if dryRun {
					logFn("[+] would've added any policies/reports to new fleet %s\n", *incoming.TeamName)

					// fleetctl checks the Android certificates of a fleet that doesn't exist yet as a real run would.
					if err := c.doGitOpsAndroidCertificates(incoming, appConfig, teamDryRunAssumptions, logFn, dryRun); err != nil {
						if gitOpsErr, ok := errors.AsType[*gitOpsValidationError](err); ok {
							return nil, gitOpsErr.WithFileContext(baseDir, filename)
						}
						return nil, err
					}
					if incoming.Software.PatchDeadlineSettings != nil && !exceptions.Software {
						logFn("[+] would've set patch deadline settings for fleet %s\n", *incoming.TeamName)
					}

					return nil, nil
				}
				return nil, fmt.Errorf("fleet %s not created", *incoming.TeamName)
			}
			// incoming.TeamID and fleet-scoped labels were both already applied
			// by the afterTeamApply closure passed to ApplyGroup above.

			teamSoftwareInstallers = teamsSoftwareInstallers[*incoming.TeamName]
			teamVPPApps = teamsVPPApps[*incoming.TeamName]
			teamScripts = teamsScripts[*incoming.TeamName]
		} else {
			noTeamSoftwareInstallers, noTeamVPPApps, err := c.doGitOpsNoTeamSetupAndSoftware(incoming, baseDir, appConfig, exceptions.Software, teamsVPPApps[*incoming.TeamName], logFn, opts)
			if err != nil {
				return nil, err
			}
			// Apply webhook settings for "No Team"
			if err := c.doGitOpsNoTeamWebhookSettings(incoming, appConfig, logFn, dryRun); err != nil {
				return nil, fmt.Errorf("applying webhook settings for unassigned hosts: %w", err)
			}
			if exceptions.Software && !incoming.SoftwarePresent {
				// Software is excepted and not present in YAML — use pre-fetched data
				// for policy validation instead of the empty data from the parser.
				teamSoftwareInstallers = teamsSoftwareInstallers[*incoming.TeamName]
				teamVPPApps = teamsVPPApps[*incoming.TeamName]
			} else {
				teamSoftwareInstallers = noTeamSoftwareInstallers
				teamVPPApps = noTeamVPPApps
			}
			teamScripts = teamsScripts[fleet.DisplayNameNoTeam]
		}
	}

	if err := c.doGitOpsPatchDeadlineSettings(incoming, appConfig, exceptions.Software, logFn, dryRun); err != nil {
		return nil, err
	}

	// Apply Android certificates before policies so that certificate templates
	// exist on the server before the profile reconciler's next cron cycle. This
	// prevents a race where the cron fires after profiles are uploaded (by
	// ApplyGroup above) but before cert templates exist, which would cause ONC
	// profiles to be sent without waiting for the cert.
	err = c.doGitOpsAndroidCertificates(incoming, appConfig, teamDryRunAssumptions, logFn, dryRun)
	if err != nil {
		var gitOpsErr *gitOpsValidationError
		if errors.As(err, &gitOpsErr) {
			return nil, gitOpsErr.WithFileContext(baseDir, filename)
		}
		return nil, err
	}

	// "Unassigned" policies are Premium, so Fleet Free has none to sync unless the file adds some, which the server
	// then rejects.
	freeUnassigned := incoming.IsNoTeam() && (appConfig == nil || appConfig.License == nil || !appConfig.License.IsPremium())
	if !freeUnassigned || len(incoming.Policies) > 0 {
		if err := c.doGitOpsPolicies(incoming, teamSoftwareInstallers, teamVPPApps, teamScripts, logFn, dryRun); err != nil {
			return nil, err
		}
	}

	// apply icon changes from software installers and VPP apps
	if len(teamSoftwareInstallers) > 0 || len(teamVPPApps) > 0 {
		iconUpdates := fleet.IconChanges{}.WithUploadedHashes(iconSettings.UploadedHashes).WithSoftware(teamSoftwareInstallers, teamVPPApps)
		if dryRun {
			logFn(
				"[+] Would've set icons on %s and deleted icons on %s\n",
				numberWithPluralization(len(iconUpdates.IconsToUpdate)+len(iconUpdates.IconsToUpload), "software title", "software titles"),
				numberWithPluralization(len(iconUpdates.TitleIDsToRemoveIconsFrom), "title", "titles"),
			)
		} else {
			if err = c.doGitOpsIcons(iconUpdates, iconSettings.ConcurrentUploads, iconSettings.ConcurrentUpdates); err != nil {
				return nil, err
			}
			logFn(
				"[+] set icons on %s and deleted icons on %s\n",
				numberWithPluralization(len(iconUpdates.IconsToUpdate)+len(iconUpdates.IconsToUpload), "software title", "software titles"),
				numberWithPluralization(len(iconUpdates.TitleIDsToRemoveIconsFrom), "title", "titles"),
			)
			iconSettings.UploadedHashes = iconUpdates.UploadedHashes
		}
	}

	// We currently don't support queries for "No team" thus
	// we just do GitOps for queries for global and team files.
	if !incoming.IsNoTeam() {
		err = c.doGitOpsQueries(incoming, logFn, dryRun)
		if err != nil {
			return nil, err
		}
	}

	return teamAssumptions, nil
}

func (c *Client) doGitOpsIcons(iconUpdates fleet.IconChanges, concurrentUploads int, concurrentUpdates int) error {
	var uploads errgroup.Group
	uploads.SetLimit(concurrentUploads)

	for _, toUpload := range iconUpdates.IconsToUpload {
		uploads.Go(func() error {
			iconReader, err := os.OpenFile(toUpload.Path, os.O_RDONLY, 0o0755)
			if err != nil {
				return fmt.Errorf("failed to read software icon for upload %s: %w", toUpload.Path, err)
			}

			defer iconReader.Close()
			if err = c.UploadIcon(iconUpdates.TeamID, toUpload.TitleID, filepath.Base(toUpload.Path), iconReader); err != nil {
				return fmt.Errorf("failed to upload software icon %s: %w", toUpload.Path, err)
			}

			return nil
		})
	}
	if uploadErr := uploads.Wait(); uploadErr != nil {
		return uploadErr
	}

	var updates errgroup.Group
	updates.SetLimit(concurrentUpdates)
	for _, toUpdate := range iconUpdates.IconsToUpdate {
		updates.Go(func() error {
			err := c.UpdateIcon(iconUpdates.TeamID, toUpdate.TitleID, filepath.Base(toUpdate.Path), toUpdate.Hash)
			if err == nil {
				return nil
			}
			if !errors.Is(err, ErrIconBytesMissing) {
				return fmt.Errorf("failed to update software icon %s: %w", toUpdate.Path, err)
			}

			iconReader, openErr := os.OpenFile(toUpdate.Path, os.O_RDONLY, 0o0755)
			if openErr != nil {
				return fmt.Errorf("failed to read software icon for fallback upload %s: %w", toUpdate.Path, openErr)
			}
			defer iconReader.Close()
			if uploadErr := c.UploadIcon(iconUpdates.TeamID, toUpdate.TitleID, filepath.Base(toUpdate.Path), iconReader); uploadErr != nil {
				return fmt.Errorf("failed to recover software icon via upload %s: %w", toUpdate.Path, uploadErr)
			}
			return nil
		})
	}
	for _, titleToDelete := range iconUpdates.TitleIDsToRemoveIconsFrom {
		updates.Go(func() error {
			if err := c.DeleteIcon(iconUpdates.TeamID, titleToDelete); err != nil {
				return fmt.Errorf("failed to delete software icon: %w", err)
			}

			return nil
		})
	}

	return updates.Wait()
}

func (c *Client) doGitOpsNoTeamSetupAndSoftware(
	config *spec.GitOps,
	baseDir string,
	appconfig *fleet.EnrichedAppConfig,
	softwareExcepted bool,
	currentVPPApps []fleet.VPPAppResponse,
	logFn func(format string, args ...interface{}),
	opts DoGitOpsOptions,
) ([]fleet.SoftwarePackageResponse, []fleet.VPPAppResponse, error) {
	dryRun := opts.DryRun
	if !config.IsNoTeam() || appconfig == nil || !appconfig.License.IsPremium() {
		return nil, nil, nil
	}

	var macOSSetup fleet.GitOpsMacOSSetup
	if config.Controls.MacOSSetup == nil {
		config.Controls.MacOSSetup = &macOSSetup
	}
	macOSSetup = *config.Controls.MacOSSetup

	// load the no-team setup_experience.macos_script if any
	var macosSetupScript *fileContent
	if macOSSetup.Script.Value != "" {
		if macOSSetup.ManualAgentInstall.Value {
			return nil, nil, errors.New(
				"Couldn\u2019t add setup experience script. To add script, first disable macos_manual_agent_install (unassigned hosts).",
			)
		}
		b, err := c.validateMacOSSetupScript(resolveApplyRelativePath(baseDir, macOSSetup.Script.Value))
		if err != nil {
			return nil, nil, fmt.Errorf("applying setup_experience.macos_script for unassigned hosts: %w", err)
		}
		macosSetupScript = &fileContent{Filename: filepath.Base(macOSSetup.Script.Value), Content: b}
	}

	// Apply the setup experience script regardless of software exception status,
	// since it's part of controls, not software.
	if !dryRun {
		if macosSetupScript != nil {
			logFn("[+] applying macos setup experience script for unassigned hosts\n")
			if err := c.uploadMacOSSetupScript(macosSetupScript.Filename, macosSetupScript.Content, nil); err != nil {
				return nil, nil, fmt.Errorf("uploading setup experience script for unassigned hosts: %w", err)
			}
		} else if err := c.deleteMacOSSetupScript(nil); err != nil {
			return nil, nil, fmt.Errorf("deleting setup experience script for unassigned hosts: %w", err)
		}
	}

	// When software is excepted from GitOps, don't apply software for no-team
	// (which would wipe existing software with an empty payload). The caller
	// uses pre-fetched server data for policy validation instead.
	if softwareExcepted && !config.SoftwarePresent {
		return nil, nil, nil
	}

	noTeamSoftwareMacOSSetup, err := extractTeamOrNoTeamMacOSSetupSoftware(baseDir, macOSSetup.Software.Value)
	if err != nil {
		return nil, nil, err
	}

	var softwareInstallers []fleet.SoftwarePackageResponse

	packages := make([]fleet.SoftwarePackageSpec, 0, len(config.Software.Packages))
	packagesWithPaths := make(map[string]struct{}, len(config.Software.Packages))
	for _, software := range config.Software.Packages {
		if software != nil {
			packages = append(packages, *software)
			if software.ReferencedYamlPath != "" {
				// can be referenced by setup_experience.software
				packagesWithPaths[software.ReferencedYamlPath] = struct{}{}
			}
		}
	}
	for _, software := range config.Software.FleetMaintainedApps {
		if software != nil {
			packages = append(packages, software.ToSoftwarePackageSpec())
		}
	}

	var appsPayload []fleet.VPPBatchPayload
	appsByAppID := make(map[string]fleet.TeamSpecAppStoreApp, len(config.Software.AppStoreApps))
	for _, appStoreApp := range config.Software.AppStoreApps {
		if appStoreApp != nil {
			// can be referenced by setup_experience.software
			appsByAppID[appStoreApp.AppStoreID] = *appStoreApp

			_, installDuringSetup := noTeamSoftwareMacOSSetup[fleet.MacOSSetupSoftware{AppStoreID: appStoreApp.AppStoreID}]
			if appStoreApp.InstallDuringSetup.Valid {
				if len(noTeamSoftwareMacOSSetup) > 0 {
					return nil, nil, errConflictingVPPSetupExperienceDeclarations
				}
				installDuringSetup = appStoreApp.InstallDuringSetup.Value
			}

			iconHash, err := getIconHashIfValid(appStoreApp.Icon.Path)
			if err != nil {
				return nil, nil, fmt.Errorf("Couldn't edit app store app (%s). Invalid custom icon file %s: %w", appStoreApp.AppStoreID, appStoreApp.Icon.Path, err)
			}

			for _, version := range appStoreApp.ListVersions() {
				var appConfig json.RawMessage
				appConfig, err = getAppStoreAppConfig(appStoreApp.Platform, version.Configuration.Path)
				if err != nil {
					return nil, nil, fmt.Errorf("Couldn't edit app store app (%s). Reading configuration %s: %w", appStoreApp.AppStoreID, version.Configuration.Path, err)
				}

				payload := fleet.VPPBatchPayload{
					AppStoreID:          appStoreApp.AppStoreID,
					VersionName:         version.Name,
					SelfService:         version.SelfService,
					InstallDuringSetup:  &installDuringSetup,
					DisplayName:         appStoreApp.DisplayName,
					IconPath:            appStoreApp.Icon.Path,
					IconHash:            iconHash,
					Platform:            fleet.InstallableDevicePlatform(appStoreApp.Platform),
					Location:            appStoreApp.Location,
					AutoUpdateEnabled:   version.AutoUpdateEnabled,
					AutoUpdateStartTime: version.AutoUpdateStartTime,
					AutoUpdateEndTime:   version.AutoUpdateEndTime,
					Categories:          version.Categories,
				}
				if appConfig != nil {
					payload.Configuration = appConfig
				}
				if err := setAppStoreAppScripts(&payload, version); err != nil {
					return nil, nil, err
				}
				appsPayload = append(appsPayload, payload)
			}
		}
	}

	if err := validateTeamOrNoTeamMacOSSetupSoftware(*config.TeamName, macOSSetup.Software.Value, packagesWithPaths, appsByAppID); err != nil {
		return nil, nil, err
	}
	swPkgPayload, err := buildSoftwarePackagesPayload(packages, noTeamSoftwareMacOSSetup)
	if err != nil {
		return nil, nil, fmt.Errorf("applying software installers: %w", err)
	}

	format := applyingTeamFormat
	if dryRun {
		format = dryRunAppliedTeamFormat
	}

	softwareCount := numberWithPluralization(len(swPkgPayload), "software package", "software packages")
	if !dryRun {
		logFn(applyingTeamFormat, softwareCount, "'Unassigned'")
	}
	softwareInstallers, deletedInstallers, installerCategories, err := c.ApplyNoTeamSoftwareInstallers(swPkgPayload, fleet.ApplySpecOptions{DryRun: dryRun}, logFn)
	if err != nil {
		return nil, nil, fmt.Errorf("applying software installers: %w", err)
	}
	if dryRun {
		logFn(dryRunAppliedTeamFormat, softwareCount, "'Unassigned'")
	} else {
		logFn(appliedTeamFormat, softwareCount, "'Unassigned'")
	}
	logSoftwareDeletions(logFn, deletedInstallers, dryRun)

	if opts.DeferAppStoreApps {
		return softwareInstallers, currentVPPApps, nil
	}

	logFn(format, numberWithPluralization(len(appsPayload), "app store app", "app store apps"), "'Unassigned'")
	vppApps, appCategories, err := c.ApplyNoTeamAppStoreAppsAssociation(appsPayload, fleet.ApplySpecOptions{DryRun: dryRun})
	if err != nil {
		return nil, nil, fmt.Errorf("applying app store apps: %w", err)
	}

	// Delete categories not referenced by any software.
	if !dryRun && !softwareExcepted {
		categories := slices.Concat(installerCategories, appCategories)
		if err := c.deleteUnusedSelfServiceCategories(0, categories); err != nil {
			return nil, nil, fmt.Errorf("deleting unused self-service categories: %w", err)
		}
	}

	return softwareInstallers, vppApps, nil
}

// logSoftwareDeletions prints one message per software package that a batch
// set deleted (real run) or would delete (dry run), following the per-item
// deletion message pattern used for labels and policies.
func logSoftwareDeletions(logFn func(format string, args ...any), deleted []fleet.DeletedSoftwarePackage, dryRun bool) {
	for _, pkg := range deleted {
		if dryRun {
			logFn("[-] would've deleted software - %s\n", pkg.DisplayName)
		} else {
			logFn("[-] deleted software - %s\n", pkg.DisplayName)
		}
	}
}

// extractFailingPoliciesWebhook extracts and processes failing policies webhook settings from a map
func extractFailingPoliciesWebhook(webhookSettings interface{}) fleet.FailingPoliciesWebhookSettings {
	// Marshal the interface{} to JSON, which handles type conversions
	jsonBytes, err := json.Marshal(webhookSettings)
	if err != nil {
		return fleet.FailingPoliciesWebhookSettings{Enable: false}
	}

	// Unmarshal into a wrapper struct to extract failing_policies_webhook
	var ws struct {
		FailingPoliciesWebhook fleet.FailingPoliciesWebhookSettings `json:"failing_policies_webhook"`
	}
	if err := json.Unmarshal(jsonBytes, &ws); err != nil {
		return fleet.FailingPoliciesWebhookSettings{Enable: false}
	}

	return ws.FailingPoliciesWebhook
}

func extractHostActivitiesWebhook(webhookSettings any) *fleet.HostActivitiesWebhookSettings {
	disabled := &fleet.HostActivitiesWebhookSettings{Enable: false}

	jsonBytes, err := json.Marshal(webhookSettings)
	if err != nil {
		return disabled
	}

	var ws struct {
		HostActivitiesWebhook *fleet.HostActivitiesWebhookSettings `json:"host_activities_webhook"`
	}
	if err := json.Unmarshal(jsonBytes, &ws); err != nil {
		return disabled
	}
	if ws.HostActivitiesWebhook == nil {
		return disabled
	}

	return ws.HostActivitiesWebhook
}

func (c *Client) doGitOpsNoTeamWebhookSettings(
	config *spec.GitOps,
	appCfg *fleet.EnrichedAppConfig,
	logFn func(format string, args ...interface{}),
	dryRun bool,
) error {
	// Check if premium license is available for No Team webhook settings
	if !config.IsNoTeam() || appCfg == nil || appCfg.License == nil || !appCfg.License.IsPremium() {
		return nil
	}

	// Apply webhook settings for "No Team"
	// If webhook_settings are not specified, they will be applied as disabled to clear existing settings
	teamPayload := fleet.TeamPayload{
		WebhookSettings: &fleet.TeamSpecWebhookSettings{
			FailingPoliciesWebhook: &fleet.FailingPoliciesWebhookSettings{
				Enable: false,
			},
			HostActivitiesWebhook: &fleet.HostActivitiesWebhookSettings{
				Enable: false,
			},
		},
	}

	// Extract webhook settings if they exist
	if config.TeamSettings != nil {
		if webhookSettings, ok := config.TeamSettings["webhook_settings"]; ok {
			fpw := extractFailingPoliciesWebhook(webhookSettings)
			teamPayload.WebhookSettings.FailingPoliciesWebhook = &fpw
			teamPayload.WebhookSettings.HostActivitiesWebhook = extractHostActivitiesWebhook(webhookSettings)
		}
	}

	if !dryRun {
		logFn("[+] applying webhook settings for unassigned hosts\n")
		err := c.PatchFleet(0, teamPayload)
		if err != nil {
			return fmt.Errorf("applying webhook settings for unassigned hosts: %w", err)
		}
		logFn("[+] applied webhook settings for unassigned hosts\n")
	} else {
		logFn("[+] would've applied webhook settings for unassigned hosts\n")
	}

	return nil
}

func (c *Client) doGitOpsPatchDeadlineSettings(
	incoming *spec.GitOps,
	appConfig *fleet.EnrichedAppConfig,
	softwareExcepted bool,
	logFn func(format string, args ...any),
	dryRun bool,
) error {
	if incoming.TeamName == nil || appConfig == nil || appConfig.License == nil || !appConfig.License.IsPremium() || softwareExcepted {
		return nil
	}

	var fleetID uint
	target := "unassigned hosts"
	if !incoming.IsNoTeam() {
		if incoming.TeamID == nil {
			return fmt.Errorf("applying patch deadline settings for fleet %s: fleet ID not set", *incoming.TeamName)
		}
		fleetID = *incoming.TeamID
		target = "fleet " + *incoming.TeamName
	}

	desired := fleet.DefaultPatchDeadlineSettings(fleetID)
	if s := incoming.Software.PatchDeadlineSettings; s != nil {
		desired.Days, desired.Time = s.Days, s.Time
	}

	current, err := c.GetPatchDeadlineSettings(fleetID)
	if err != nil {
		return fmt.Errorf("getting patch deadline settings for %s: %w", target, err)
	}
	if slices.Equal(current.Days, desired.Days) && current.Time == desired.Time {
		return nil
	}

	if dryRun {
		logFn("[+] would've set patch deadline settings for %s\n", target)
		return nil
	}
	if err := c.UpdatePatchDeadlineSettings(fleetID, *desired); err != nil {
		return fmt.Errorf("setting patch deadline settings for %s: %w", target, err)
	}
	logFn("[+] set patch deadline settings for %s\n", target)
	return nil
}

func (c *Client) doGitOpsLabels(
	config *spec.GitOps,
	logFn func(format string, args ...any),
	dryRun bool,
) error {
	toDelete := config.LabelChangesSummary.LabelsToRemove
	toMove := config.LabelChangesSummary.LabelsMovements
	nToAdd := len(config.LabelChangesSummary.LabelsToAdd)
	nToUpdate := len(config.LabelChangesSummary.LabelsToUpdate)

	if dryRun {
		if len(toDelete) > 0 {
			logFn("[-] would've deleted %s (This includes renames, since labels are identified by name in YAML.)\n", numberWithPluralization(len(toDelete), "label", "labels"))
		}
		for _, labelToDelete := range toDelete {
			logFn("[-] would've deleted label '%s'\n", labelToDelete.Name)
		}
		if nToAdd > 0 {
			logFn("[+] would've created %s\n", numberWithPluralization(nToAdd, "label", "labels"))
		}
		if nToUpdate > 0 {
			logFn("[+] would've updated %s\n", numberWithPluralization(nToUpdate, "label", "labels"))
		}
		for _, l := range toMove {
			logFn("[-] would've moved label %q from fleet %q to fleet %q\n", l.Name, l.FromTeamName, l.ToTeamName)
		}
		return nil
	}

	if len(toDelete) > 0 {
		logFn("[-] deleting %s (This includes renames, since labels are identified by name in YAML.)\n", numberWithPluralization(len(toDelete), "label", "labels"))
	}
	for _, l := range toDelete {
		logFn("[-] deleting label '%s'\n", l.Name)
	}
	labelsToMove := make([]fleet.LabelToMove, 0, len(toMove))
	for _, l := range toMove {
		move := fleet.LabelToMove{Name: l.Name}
		if l.FromTeamID != nil && *l.FromTeamID > 0 {
			move.FromFleetID = l.FromTeamID
		}
		labelsToMove = append(labelsToMove, move)
		logFn("[-] moving label %q from fleet %q to fleet %q\n", l.Name, l.FromTeamName, l.ToTeamName)
	}
	logFn("[+] applying %s (%d new and %d updated)\n", numberWithPluralization(len(config.Labels), "label", "labels"), nToAdd, nToUpdate)
	return c.ApplyLabels(config.Labels, config.TeamID, labelsToMove)
}

// doGitOpsCustomHostVitals reconciles custom host vital definitions against
// config.CustomHostVitals (an absent key clears all, per parseCustomHostVitals).
// Global-only, so this is a no-op on a team file (config.CustomHostVitals is
// always empty there).
func (c *Client) doGitOpsCustomHostVitals(config *spec.GitOps, logFn func(format string, args ...any), dryRun bool) error {
	if config.TeamName != nil {
		return nil
	}

	desired := config.CustomHostVitals
	if !config.CustomHostVitalsPresent {
		desired = []fleet.CustomHostVital{}
	}

	existing, err := c.listAllCustomHostVitals()
	if err != nil {
		return err
	}

	existingNames := make(map[string]struct{}, len(existing))
	for _, v := range existing {
		existingNames[v.Name] = struct{}{}
	}
	desiredNames := make(map[string]struct{}, len(desired))
	for _, v := range desired {
		desiredNames[v.Name] = struct{}{}
	}

	var toDelete []string
	for _, v := range existing {
		if _, ok := desiredNames[v.Name]; !ok {
			toDelete = append(toDelete, v.Name)
		}
	}
	var toAdd []string
	for _, v := range desired {
		if _, ok := existingNames[v.Name]; !ok {
			toAdd = append(toAdd, v.Name)
		}
	}

	if dryRun {
		if len(toDelete) > 0 {
			logFn("[-] would've deleted %s\n", numberWithPluralization(len(toDelete), "custom host vital", "custom host vitals"))
		}
		for _, name := range toDelete {
			logFn("[-] would've deleted custom host vital '%s'\n", name)
		}
		if len(toAdd) > 0 {
			logFn("[+] would've created %s\n", numberWithPluralization(len(toAdd), "custom host vital", "custom host vitals"))
		}
		return c.SaveCustomHostVitals(desired, true)
	}

	if len(toDelete) > 0 {
		logFn("[-] deleting %s\n", numberWithPluralization(len(toDelete), "custom host vital", "custom host vitals"))
	}
	for _, name := range toDelete {
		logFn("[-] deleting custom host vital '%s'\n", name)
	}
	if len(toAdd) > 0 {
		logFn("[+] creating %s\n", numberWithPluralization(len(toAdd), "custom host vital", "custom host vitals"))
	}
	return c.SaveCustomHostVitals(desired, false)
}

// resolvePolicySoftwareTitleID attempts to resolve the software title ID for a
// policy by trying each available identifier in order: URL, App Store ID, hash,
// then FMA slug. Returns the resolved title ID and true if found, or 0 and
// false if no identifier matched.
//
// When the URL or hash lookup succeeds, installerID additionally carries the
// specific installer_id for that package so the caller can pin the policy to
// it (avoiding the datastore's first-added fallback for multi-package titles).
// installerID is nil for AppStoreID and slug matches, which don't map to a
// single software installer row.
func resolvePolicySoftwareTitleID(
	policy *spec.GitOpsPolicySpec,
	byURL, byAppStoreID, byHash, bySlug map[string]uint,
	installerIDsByURL, installerIDsByHash map[string]uint,
) (titleID uint, installerID *uint, resolved bool) {
	if policy.InstallSoftwareURL != "" {
		if id, ok := byURL[policy.InstallSoftwareURL]; ok {
			if instID, ok := installerIDsByURL[policy.InstallSoftwareURL]; ok {
				return id, &instID, true
			}
			return id, nil, true
		}
	}
	if policy.InstallSoftware.Other == nil {
		return 0, nil, false
	}
	if policy.InstallSoftware.Other.AppStoreID != "" {
		if id, ok := byAppStoreID[policy.InstallSoftware.Other.AppStoreID]; ok {
			return id, nil, true
		}
		// The server stores Microsoft Store IDs uppercase, and the spec keeps them as written.
		if id, ok := byAppStoreID[strings.ToUpper(policy.InstallSoftware.Other.AppStoreID)]; ok {
			return id, nil, true
		}
	}
	if policy.InstallSoftware.Other.HashSHA256 != "" {
		if id, ok := byHash[policy.InstallSoftware.Other.HashSHA256]; ok {
			if instID, ok := installerIDsByHash[policy.InstallSoftware.Other.HashSHA256]; ok {
				return id, &instID, true
			}
			return id, nil, true
		}
	}
	if policy.InstallSoftware.Other.FleetMaintainedAppSlug != "" {
		if id, ok := bySlug[policy.InstallSoftware.Other.FleetMaintainedAppSlug]; ok {
			return id, nil, true
		}
	}
	return 0, nil, false
}

// unresolvedPolicyFMAError is returned when a policy's Fleet-maintained app has no
// software title after the fleet's software was applied in the same run.
func unresolvedPolicyFMAError(policyName, slug string) error {
	return fmt.Errorf("policy %q: could not resolve software title ID for fleet_maintained_app_slug %q", policyName, slug)
}

func (c *Client) doGitOpsPolicies(config *spec.GitOps, teamSoftwareInstallers []fleet.SoftwarePackageResponse, teamVPPApps []fleet.VPPAppResponse, teamScripts []fleet.ScriptResponse, logFn func(format string, args ...interface{}), dryRun bool) error {
	var teamID *uint // Global policies (nil)
	switch {
	case config.TeamID != nil: // Team policies
		teamID = config.TeamID
	case config.IsNoTeam(): // "No team" policies
		teamID = ptr.Uint(0)
	}
	if teamID != nil {
		// Get software titles of packages for the team.
		softwareTitleIDsByInstallerURL := make(map[string]uint)
		softwareTitleIDsByAppStoreAppID := make(map[string]uint)
		softwareTitleIDsByHash := make(map[string]uint)
		softwareTitleIDsBySlug := make(map[string]uint)
		// Parallel maps keyed by URL/hash but returning the specific installer_id
		// rather than the title id. Used to pin a policy to the exact package the
		// GitOps YAML referenced when several packages share a title.
		installerIDsByURL := make(map[string]uint)
		installerIDsByHash := make(map[string]uint)
		for _, softwareInstaller := range teamSoftwareInstallers {
			if softwareInstaller.TitleID == nil {
				// Should not happen, but to not panic we just log a warning.
				logFn("[!] software installer without title id: fleet_id=%d, url=%s\n", *teamID, softwareInstaller.URL)
				continue
			}
			if softwareInstaller.URL == "" && softwareInstaller.HashSHA256 == "" {
				// Should not happen because we previously applied packages via gitops, but to not panic we just log a warning.
				logFn("[!] software installer without url: fleet_id=%d, title_id=%d\n", *teamID, *softwareInstaller.TitleID)
				continue
			}
			// Normal software installers unconditionally claim their URL/hash for
			// both the title and installer maps. In-house apps (InstallerID==0,
			// distinct table) can share a URL or hash with a normal installer; if
			// they do, we must not let their title id displace the normal
			// installer's — the applier would then send a pinned installer_id
			// that doesn't belong to the resolved title and the datastore would
			// 400. So in-house entries only populate the title map when a normal
			// installer hasn't already claimed the key (order-agnostic: if the
			// normal installer iterates later, it unconditionally overwrites).
			if softwareInstaller.InstallerID != 0 {
				softwareTitleIDsByInstallerURL[softwareInstaller.URL] = *softwareInstaller.TitleID
				softwareTitleIDsByHash[softwareInstaller.HashSHA256] = *softwareInstaller.TitleID
				if softwareInstaller.URL != "" {
					installerIDsByURL[softwareInstaller.URL] = softwareInstaller.InstallerID
				}
				if softwareInstaller.HashSHA256 != "" {
					installerIDsByHash[softwareInstaller.HashSHA256] = softwareInstaller.InstallerID
				}
			} else {
				if softwareInstaller.URL != "" {
					if _, taken := installerIDsByURL[softwareInstaller.URL]; !taken {
						softwareTitleIDsByInstallerURL[softwareInstaller.URL] = *softwareInstaller.TitleID
					}
				}
				if softwareInstaller.HashSHA256 != "" {
					if _, taken := installerIDsByHash[softwareInstaller.HashSHA256]; !taken {
						softwareTitleIDsByHash[softwareInstaller.HashSHA256] = *softwareInstaller.TitleID
					}
				}
			}

			if softwareInstaller.Slug != "" {
				softwareTitleIDsBySlug[softwareInstaller.Slug] = *softwareInstaller.TitleID
			}
		}
		for _, vppApp := range teamVPPApps {
			if vppApp.Platform != fleet.MacOSPlatform && vppApp.Platform != fleet.WindowsPlatform {
				continue // ignore mobile apps as they aren't relevant for policies
			}
			if vppApp.TitleID == nil {
				// Should not happen, but to not panic we just log a warning.
				logFn("[!] VPP app without title id: fleet_id=%d, app_store_id=%s\n", *teamID, vppApp.AppStoreID)
				continue
			}
			if vppApp.AppStoreID == "" {
				// Should not happen because we previously applied apps via gitops, but to not panic we just log a warning.
				logFn("[!] VPP app without app ID: fleet_id=%d, title_id=%d\n", *teamID, *vppApp.TitleID)
				continue
			}
			softwareTitleIDsByAppStoreAppID[vppApp.AppStoreID] = *vppApp.TitleID
		}

		for i := range config.Policies {
			config.Policies[i].SoftwareTitleID = ptr.Uint(0) // 0 unsets the installer
			// GitOpsPolicySpec embeds PolicySpec, whose SoftwarePackageID field
			// is JSON-tagged and therefore reachable from user YAML. Any value
			// left over from the incoming spec would leak through the branches
			// that don't produce an installerID (AppStoreID, slug, in-house URL
			// match, unresolved) and either fail the datastore's title/installer
			// validation or silently pin the wrong package. Reset before resolve.
			config.Policies[i].SoftwarePackageID = nil

			if config.Policies[i].Type == fleet.PolicyTypePatch && (config.Policies[i].ForcePatch || config.Policies[i].PatchWhenClosed ||
				config.Policies[i].NotifyBeforePatching || config.Policies[i].PatchDeadline) {
				softwareTitleID, ok := softwareTitleIDsBySlug[config.Policies[i].FleetMaintainedAppSlug]
				if !ok {
					// Should not happen because FMAs are uploaded first. Fail rather than
					// apply the policy without its automation.
					if !dryRun {
						return unresolvedPolicyFMAError(config.Policies[i].Name, config.Policies[i].FleetMaintainedAppSlug)
					}
					continue
				}
				config.Policies[i].SoftwareTitleID = &softwareTitleID
			}

			if config.Policies[i].InstallSoftware.Other == nil {
				continue
			}

			// Try each identifier type in order of specificity. For package policies,
			// both URL and hash are set (from the referenced YAML file). If the primary
			// identifier (URL) fails, fall back to secondary identifiers rather than
			// skipping the policy entirely.
			softwareTitleID, installerID, resolved := resolvePolicySoftwareTitleID(
				config.Policies[i],
				softwareTitleIDsByInstallerURL,
				softwareTitleIDsByAppStoreAppID,
				softwareTitleIDsByHash,
				softwareTitleIDsBySlug,
				installerIDsByURL,
				installerIDsByHash,
			)
			if resolved {
				config.Policies[i].SoftwareTitleID = &softwareTitleID
				// installerID is nil for AppStoreID matches (VPP), slug matches
				// (FMA), and any URL/hash match that didn't land on a
				// software_installers row (e.g., in-house apps, which come from a
				// different table and get InstallerID==0 upstream). Assigning nil
				// skips the pin and lets the datastore use the title's default
				// resolution. Unconditional to overwrite the loop-top reset only
				// when we have a concrete installer to pin against.
				config.Policies[i].SoftwarePackageID = installerID
				// Log a warning if URL was set but didn't match (resolved via fallback).
				if !dryRun && config.Policies[i].InstallSoftwareURL != "" {
					if _, urlOK := softwareTitleIDsByInstallerURL[config.Policies[i].InstallSoftwareURL]; !urlOK {
						logFn("[!] policy %q: software URL lookup failed, resolved via fallback (url=%q, hash=%q)\n",
							config.Policies[i].Name, config.Policies[i].InstallSoftwareURL, config.Policies[i].InstallSoftware.Other.HashSHA256)
					}
				}
			} else {
				if !dryRun {
					if slug := config.Policies[i].InstallSoftware.Other.FleetMaintainedAppSlug; slug != "" {
						return unresolvedPolicyFMAError(config.Policies[i].Name, slug)
					}
					logFn("[!] policy %q: could not resolve software title ID (url=%q, hash=%q)\n",
						config.Policies[i].Name, config.Policies[i].InstallSoftwareURL,
						config.Policies[i].InstallSoftware.Other.HashSHA256)
				}
				continue
			}
		}

		// Get scripts for the team.
		scriptIDsByName := make(map[string]uint)
		for _, script := range teamScripts {
			scriptIDsByName[script.Name] = script.ID
		}
		for i := range config.Policies {
			config.Policies[i].ScriptID = ptr.Uint(0) // 0 unsets the script

			if config.Policies[i].RunScript == nil {
				continue
			}
			scriptID, ok := scriptIDsByName[*config.Policies[i].RunScriptName]
			if !ok {
				if !dryRun { // this shouldn't happen
					logFn("[!] reference to an unknown script: %s\n", *config.Policies[i].RunScriptName)
				}
				continue
			}
			config.Policies[i].ScriptID = &scriptID
		}

		var teamProfiles map[string]string
		hydrateProfiles := func() error {
			if teamProfiles != nil {
				return nil
			}

			profiles, err := c.ListConfigurationProfiles(teamID)
			if err != nil {
				return fmt.Errorf("error listing configuration profiles: %w", err)
			}
			teamProfiles = make(map[string]string, len(profiles))
			for _, profile := range profiles {
				teamProfiles[profile.Name] = profile.ProfileUUID
			}
			return nil
		}
		// assign profile UUIDs for policies with resend configuration profiles
		for i := range config.Policies {
			// default to empty string to unset, and then override if match is found
			config.Policies[i].ProfileUUID = new("")

			if config.Policies[i].ResendConfigurationProfile == "" {
				continue
			}

			if err := hydrateProfiles(); err != nil {
				return fmt.Errorf("error hydrating configuration profiles: %w", err)
			}

			profileUUID, ok := teamProfiles[config.Policies[i].ResendConfigurationProfile]
			if !ok {
				if !dryRun { // this shouldn't happen
					logFn("[!] reference to an unknown configuration profile: %s\n", config.Policies[i].ResendConfigurationProfile)
				}
				continue
			}
			config.Policies[i].ProfileUUID = &profileUUID
		}

		// Get patch policy title IDs for the team
		for _, policy := range config.Policies {
			if policy.Type == fleet.PolicyTypePatch {
				policy.PatchSoftwareTitleID = softwareTitleIDsBySlug[policy.FleetMaintainedAppSlug]
			}
		}
	}

	// Get the ids and names of current policies to figure out which ones to delete
	policies, err := c.GetPolicies(teamID)
	if err != nil {
		return fmt.Errorf("error getting current policies: %w", err)
	}

	if len(config.Policies) > 0 {
		numPolicies := len(config.Policies)
		if dryRun {
			logFn("[+] would've applied %s\n", numberWithPluralization(numPolicies, "policy", "policies"))
		} else {
			logFn("[+] applying %s\n", numberWithPluralization(numPolicies, "policy", "policies"))
		}

		if !dryRun {
			totalApplied := 0
			for i := 0; i < len(config.Policies); i += batchSize {
				end := i + batchSize
				if end > len(config.Policies) {
					end = len(config.Policies)
				}
				totalApplied += end - i
				// Note: We are reusing the spec flow here for adding/updating policies, instead of creating a new flow for GitOps.
				policiesToApply := config.Policies[i:end]
				policiesSpec := make([]*fleet.PolicySpec, len(policiesToApply))
				for i := range policiesToApply {
					policiesSpec[i] = &policiesToApply[i].PolicySpec
				}
				if err := c.ApplyPolicies(policiesSpec); err != nil {
					return fmt.Errorf("error applying policies: %w", err)
				}
				logFn("[+] applied %s\n", numberWithPluralization(totalApplied, "policy", "policies"))
			}
		}
	}

	var policiesToDelete []uint
	for _, oldItem := range policies {
		found := false
		for _, newItem := range config.Policies {
			if oldItem.Name == newItem.Name {
				found = true
				break
			}
			// patch policies are unique by patch_software_title_id so matching by name doesn't always work
			if newItem.Type == fleet.PolicyTypePatch && oldItem.PatchSoftware != nil {
				if oldItem.PatchSoftware.SoftwareTitleID == newItem.PatchSoftwareTitleID {
					found = true
					break
				}
			}
		}
		if !found {
			policiesToDelete = append(policiesToDelete, oldItem.ID)
			if !dryRun {
				logFn("[-] deleting policy %s\n", oldItem.Name)
			} else {
				logFn("[-] would've deleted policy %s\n", oldItem.Name)
			}
		}
	}
	if len(policiesToDelete) > 0 {
		if dryRun {
			logFn("[-] would've deleted %s\n", numberWithPluralization(len(policiesToDelete), "policy", "policies"))
		} else {
			logFn("[-] deleting %s\n", numberWithPluralization(len(policiesToDelete), "policy", "policies"))
		}
		if !dryRun {
			totalDeleted := 0
			for i := 0; i < len(policiesToDelete); i += batchSize {
				end := i + batchSize
				if end > len(policiesToDelete) {
					end = len(policiesToDelete)
				}
				totalDeleted += end - i
				if err := c.DeletePolicies(policiesToDelete[i:end]); err != nil {
					return fmt.Errorf("error deleting policies: %w", err)
				}
				logFn("[-] deleted %s\n", numberWithPluralization(totalDeleted, "policy", "policies"))
			}
		}
	}

	return nil
}

func (c *Client) doGitOpsQueries(config *spec.GitOps, logFn func(format string, args ...interface{}), dryRun bool) error {
	batchSize := 100
	// Get the ids and names of current queries to figure out which ones to delete
	queries, err := c.GetQueries(config.TeamID, nil)
	if err != nil {
		return fmt.Errorf("error getting current reports: %w", err)
	}
	if len(config.Queries) > 0 {
		numQueries := len(config.Queries)
		if dryRun {
			logFn("[+] would've applied %s\n", numberWithPluralization(numQueries, "report", "reports"))
		} else {
			logFn("[+] applying %s\n", numberWithPluralization(numQueries, "report", "reports"))
		}
		if !dryRun {
			appliedCount := 0
			for i := 0; i < len(config.Queries); i += batchSize {
				end := i + batchSize
				if end > len(config.Queries) {
					end = len(config.Queries)
				}
				appliedCount += end - i
				// Note: We are reusing the spec flow here for adding/updating queries, instead of creating a new flow for GitOps.
				if err := c.ApplyQueries(config.Queries[i:end]); err != nil {
					return fmt.Errorf("error applying reports: %w", err)
				}
				logFn("[+] applied %s\n", numberWithPluralization(appliedCount, "report", "reports"))
			}
		}
	}
	var queriesToDelete []uint
	for _, oldQuery := range queries {
		found := false
		for _, newQuery := range config.Queries {
			if oldQuery.Name == newQuery.Name {
				found = true
				break
			}
		}
		if !found {
			queriesToDelete = append(queriesToDelete, oldQuery.ID)
			if !dryRun {
				fmt.Printf("[-] deleting report %s\n", oldQuery.Name)
			} else {
				fmt.Printf("[-] would've deleted report %s\n", oldQuery.Name)
			}
		}
	}
	if len(queriesToDelete) > 0 {
		if dryRun {
			logFn("[-] would've deleted %s\n", numberWithPluralization(len(queriesToDelete), "report", "reports"))
		} else {
			logFn("[-] deleting %s\n", numberWithPluralization(len(queriesToDelete), "report", "reports"))
			deleteCount := 0
			for i := 0; i < len(queriesToDelete); i += batchSize {
				end := i + batchSize
				if end > len(queriesToDelete) {
					end = len(queriesToDelete)
				}
				deleteCount += end - i
				if err := c.DeleteQueries(queriesToDelete[i:end]); err != nil {
					return fmt.Errorf("error deleting reports: %w", err)
				}
				logFn("[-] deleted %s\n", numberWithPluralization(deleteCount, "report", "reports"))
			}
		}
	}
	return nil
}

func (c *Client) doGitOpsAndroidCertificates(config *spec.GitOps, appConfig *fleet.EnrichedAppConfig,
	assumptions *fleet.TeamSpecsDryRunAssumptions, logFn func(format string, args ...any), dryRun bool,
) error {
	certificates := make([]fleet.CertificateTemplateSpec, 0)

	// Extract Android certificates from config if there are any.
	if config.Controls.AndroidSettings != nil {
		androidSettings, ok := config.Controls.AndroidSettings.(fleet.GitOpsAndroidSettings)
		if ok && androidSettings.Certificates.Valid && len(androidSettings.Certificates.Value) > 0 {
			certificates = androidSettings.Certificates.Value
		}
	}

	numCerts := len(certificates)

	teamID := ""
	teamName := ""
	switch {
	case config.IsNoTeam():
		teamName = fleet.DisplayNameNoTeam
		teamID = "0"
	case config.TeamID != nil && *config.TeamID == 0:
		// A fleet that a dry run would create, which has no certificates yet.
		teamName = *config.TeamName
	case config.TeamID != nil:
		teamName = *config.TeamName
		teamID = fmt.Sprintf("%d", *config.TeamID)
	default:
		// global config, ignore
		return nil
	}

	// existing certificate templates
	var existingCertificates []*fleet.CertificateTemplateResponseSummary
	if teamID != "" {
		var err error
		existingCertificates, err = c.GetCertificateTemplates(teamID)
		if err != nil {
			return fmt.Errorf("applying Android certificates: getting existing Android certificates: %w", err)
		}
	}

	if numCerts == 0 && len(existingCertificates) == 0 {
		return nil
	}

	// Certificate templates require a custom SCEP CA, and CAs are Premium-only. If the YAML
	// declares any certificates against a Free server, bail with a friendly error before doing
	// anything destructive on the team. Mirrors the certificate_authorities check at line ~597.
	// appConfig is passed in from DoGitOps, which has already fetched it once for upstream
	// Premium checks; reuse rather than refetch.
	if numCerts > 0 && (appConfig == nil || appConfig.License == nil || !appConfig.License.IsPremium()) {
		return newGitOpsValidationError(
			"Android certificate templates require a custom SCEP CA, which is available in Fleet Premium only.",
		)
	}

	if dryRun {
		logFn("[+] would have attempted to apply %s\n", numberWithPluralization(numCerts, "Android certificate", "Android certificates"))
	} else {
		logFn("[+] attempting to apply %s\n", numberWithPluralization(numCerts, "Android certificate", "Android certificates"))
	}

	certRequests := make([]*fleet.CertificateRequestSpec, len(certificates))
	certsToBeAdded := make(map[string]*fleet.CertificateRequestSpec, len(certificates))
	// CA lookups + per-cert validation are only needed when the YAML declares at least one cert.
	// Skipping the GetCertificateAuthorities call lets delete-only syncs (numCerts == 0,
	// existingCertificates non-empty) succeed without CA-read access.
	if numCerts > 0 {
		casByName, err := c.androidCertificateCAs(dryRun, assumptions)
		if err != nil {
			return err
		}

		for i := range certificates {
			if !certificates[i].NameValid() {
				return newGitOpsValidationError(
					`Invalid characters in "name" field. Only letters, numbers, spaces, dashes, and underscores allowed.`,
				)
			}

			// Validate Fleet variables in subject name
			if err := validateCertificateTemplateFleetVariables(certificates[i].SubjectName); err != nil {
				return newGitOpsValidationError(
					fmt.Sprintf(`Invalid Fleet variable in certificate %q: %s`, certificates[i].Name, err.Error()),
				)
			}

			// Normalize whitespace-only SAN to "" so the value we send matches the server's
			// read-back (the server stores whitespace-only as NULL and COALESCEs reads to ""). Without
			// this, hand-authored YAML like `subject_alternative_name: "  "` would mismatch on every
			// apply and trigger an infinite delete+recreate cycle.
			san := certificates[i].SubjectAlternativeName
			if strings.TrimSpace(san) == "" {
				san = ""
			}

			// Validate the optional SAN at GitOps time so admins get fast feedback before the apply
			// reaches the server. Server re-validates as the source of truth.
			if san != "" {
				if err := validateCertificateTemplateSubjectAlternativeName(san, certificates[i].Name); err != nil {
					return newGitOpsValidationError(
						fmt.Sprintf(`Invalid subject_alternative_name in certificate %q: %s`, certificates[i].Name, err.Error()),
					)
				}
				if err := validateCertificateTemplateFleetVariables(san); err != nil {
					return newGitOpsValidationError(
						fmt.Sprintf(`Invalid Fleet variable in subject_alternative_name of certificate %q: %s`,
							certificates[i].Name, err.Error()),
					)
				}
			}

			ca, ok := casByName[certificates[i].CertificateAuthorityName]
			if !ok {
				return fmt.Errorf("certificate authority %q not found for certificate %q",
					certificates[i].CertificateAuthorityName, certificates[i].Name)
			}
			// Validate that the CA is the right type.
			if ca.Type != string(fleet.CATypeCustomSCEPProxy) {
				return newGitOpsValidationError(fmt.Sprintf("Android certificates: CA `%s` has type `%s`. Currently, only the custom_scep_proxy certificate authority is supported.", ca.Name, ca.Type))
			}

			certRequests[i] = &fleet.CertificateRequestSpec{
				Name:                   certificates[i].Name,
				Team:                   teamName,
				CertificateAuthorityId: ca.ID,
				SubjectName:            certificates[i].SubjectName,
				SubjectAlternativeName: san,
			}
			if _, ok := certsToBeAdded[certificates[i].Name]; ok {
				return newGitOpsValidationError(
					fmt.Sprintf(
						`The name %q is already used by another certificate. Please choose a different name and try again.`,
						certificates[i].Name,
					),
				)
			}

			certsToBeAdded[certificates[i].Name] = certRequests[i]
		}
	}

	var certificatesToDelete []uint
	for _, cert := range existingCertificates {
		if cert != nil {
			newCert, exists := certsToBeAdded[cert.Name]
			if !exists {
				certificatesToDelete = append(certificatesToDelete, cert.ID)
			} else if cert.SubjectName != newCert.SubjectName ||
				cert.SubjectAlternativeName != newCert.SubjectAlternativeName ||
				cert.CertificateAuthorityId != newCert.CertificateAuthorityId {
				// Subject, SAN, or CA changed; mark for deletion (will be recreated).
				certificatesToDelete = append(certificatesToDelete, cert.ID)
			}
		}
	}

	if len(certificatesToDelete) > 0 {
		if dryRun {
			logFn("[-] would've deleted %s\n", numberWithPluralization(len(certificatesToDelete), "Android certificate", "Android certificates"))
		} else {
			logFn("[-] deleting %s\n", numberWithPluralization(len(certificatesToDelete), "Android certificate", "Android certificates"))
			tmId, err := strconv.ParseUint(teamID, 10, 0)
			if err != nil {
				return fmt.Errorf("applying Android certificates: parsing fleet ID: %w", err)
			}
			if err := c.DeleteCertificateTemplates(certificatesToDelete, uint(tmId)); err != nil {
				return fmt.Errorf("applying Android certificates: deleting existing Android certificates: %w", err)
			}
		}
	}

	if dryRun {
		logFn("[+] would've applied %s\n", numberWithPluralization(numCerts, "Android certificate", "Android certificates"))
	} else {
		if numCerts > 0 {
			if err := c.ApplyCertificateSpecs(certRequests); err != nil {
				return fmt.Errorf("applying Android certificates: %w", err)
			}
		}
		logFn("[+] applied %s\n", numberWithPluralization(numCerts, "Android certificate", "Android certificates"))
	}

	return nil
}

// androidCertificateCAs returns the CAs that Android certificates can use, by name. A dry run doesn't save the CAs that the run
// sets, so it returns those, with the IDs of the ones already saved, which tell whether a certificate's CA changes.
func (c *Client) androidCertificateCAs(dryRun bool,
	assumptions *fleet.TeamSpecsDryRunAssumptions,
) (map[string]*fleet.CertificateAuthoritySummary, error) {
	saved, err := c.GetCertificateAuthorities()
	if err != nil {
		return nil, fmt.Errorf("getting certificate authorities: %w", err)
	}
	if !dryRun || assumptions == nil || assumptions.CertificateAuthorities == nil {
		casByName := make(map[string]*fleet.CertificateAuthoritySummary, len(saved))
		for _, ca := range saved {
			casByName[ca.Name] = ca
		}
		return casByName, nil
	}
	// The server matches the CAs a run sets to the saved ones by type and name, ignoring case, so a CA renamed only in case keeps
	// its ID.
	savedIDs := make(map[namedCA]uint, len(saved))
	for _, ca := range saved {
		savedIDs[namedCA{caType: fleet.CAType(ca.Type), name: strings.ToLower(ca.Name)}] = ca.ID
	}
	runCAs := make(map[string]*fleet.CertificateAuthoritySummary)
	for _, ca := range assumptions.CertificateAuthorities.Summaries() {
		// Trimmed and normalized the way the server stores CA names.
		ca.Name = fleet.Preprocess(ca.Name)
		ca.ID = savedIDs[namedCA{caType: fleet.CAType(ca.Type), name: strings.ToLower(ca.Name)}]
		runCAs[ca.Name] = ca
	}
	return runCAs, nil
}

func (c *Client) doGitOpsEULA(eulaPath string, logFn func(format string, args ...interface{}), dryRun bool) error {
	if eulaPath == "" {
		err := c.DeleteEULAIfNeeded(dryRun)
		if err != nil {
			return fmt.Errorf("error deleting EULA: %w", err)
		}
	} else {
		err := c.UploadEULAIfNeeded(eulaPath, dryRun)
		if err != nil {
			return fmt.Errorf("error uploading EULA: %w", err)
		}
	}

	if dryRun {
		logFn("[+] would've applied EULA\n")
	} else {
		logFn("[+] applied EULA\n")
	}

	return nil
}

// takeWindowsEULAPath removes windows_eula from org_settings.mdm, where it isn't
// an app config field, and checks the file it names. A value that isn't a path
// is an error: read as "no agreement", it would delete the one on the server.
func takeWindowsEULAPath(orgSettings map[string]any, baseDir string) (string, error) {
	mdm, ok := orgSettings["mdm"].(map[string]any)
	if !ok {
		return "", nil
	}
	v, exists := mdm["windows_eula"]
	delete(mdm, "windows_eula")
	if !exists || v == nil {
		return "", nil
	}
	path, ok := v.(string)
	if !ok {
		return "", errors.New("windows_eula: must be the path to a markdown file")
	}
	if path == "" {
		return "", nil
	}
	if err := checkWindowsEULAFile(resolveApplyRelativePath(baseDir, path)); err != nil {
		return "", err
	}
	return path, nil
}

// checkWindowsEULAFile catches the mistakes a dry run would otherwise miss when
// the same file turns Windows MDM on, since the server can't be asked then.
func checkWindowsEULAFile(path string) error {
	if !strings.EqualFold(filepath.Ext(path), ".md") {
		return fmt.Errorf("windows_eula: %s must be a markdown (.md) file", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("windows_eula: %w", err)
	}
	// Checked before reading, so a device file or a huge file can't stall the run.
	if !info.Mode().IsRegular() {
		return fmt.Errorf("windows_eula: %s is not a regular file", path)
	}
	if info.Size() > markdown.MaxTermsSize {
		return fmt.Errorf("windows_eula: %s %w", path, markdown.ErrTooLarge)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("windows_eula: %w", err)
	}
	if len(bytes.TrimSpace(content)) == 0 {
		return fmt.Errorf("windows_eula: %s is empty", path)
	}
	if err := markdown.ValidateTerms(content); err != nil {
		return fmt.Errorf("windows_eula: %s %w", path, err)
	}
	return nil
}

// windowsMDMSettle waits out the app config cache, which lasts a second on each
// server. A variable so tests don't wait.
var windowsMDMSettle = func() { time.Sleep(time.Second) }

// doGitOpsWindowsEULA runs after ApplyGroup rather than beside the macOS EULA:
// the same file can turn Windows MDM on, and the Windows EULA endpoints are
// gated on it, so applying first would be refused on the run that enables it.
func (c *Client) doGitOpsWindowsEULA(
	path string,
	appConfig *fleet.EnrichedAppConfig,
	assumptions *fleet.TeamSpecsDryRunAssumptions,
	baseDir string,
	dryRun bool,
	logFn func(format string, args ...any),
) error {
	windowsMDMOnNow := appConfig.MDM.WindowsEnabledAndConfigured
	windowsMDMOnAfter := windowsMDMOnNow
	if assumptions != nil && assumptions.WindowsEnabledAndConfigured.Valid {
		windowsMDMOnAfter = assumptions.WindowsEnabledAndConfigured.Value
	}

	switch {
	case path != "" && !appConfig.License.IsPremium():
		logFn("[!] skipping windows_eula: requires Fleet Premium\n")
		return nil
	case path != "" && !windowsMDMOnAfter:
		logFn("[!] skipping windows_eula: requires Windows MDM to be turned on\n")
		return nil
	case !appConfig.License.IsPremium() || !windowsMDMOnAfter:
		// Nothing to apply, and nothing reachable to delete.
		return nil
	}

	// A dry run leaves the server untouched, so when this file is what turns
	// Windows MDM on the endpoints are still gated. Report the intent instead.
	if dryRun && !windowsMDMOnNow {
		logFn("[+] would've applied Windows EULA\n")
		return nil
	}

	if !windowsMDMOnNow {
		// This run turned Windows MDM on, and a server can still have its app
		// config cached from before and refuse the request. The profiles batch
		// asks for a fresh read instead (no_cache); the EULA endpoints can't.
		windowsMDMSettle()
	}
	if path == "" {
		if err := c.DeleteWindowsEULAIfNeeded(dryRun); err != nil {
			return fmt.Errorf("error deleting Windows EULA: %w", err)
		}
	} else if err := c.UploadWindowsEULAIfNeeded(resolveApplyRelativePath(baseDir, path), dryRun); err != nil {
		return fmt.Errorf("error uploading Windows EULA: %w", err)
	}

	if dryRun {
		logFn("[+] would've applied Windows EULA\n")
	} else {
		logFn("[+] applied Windows EULA\n")
	}
	return nil
}

func (c *Client) GetGitOpsSecrets(
	config *spec.GitOps,
) []string {
	if config.TeamName == nil {
		orgSecrets, ok := config.OrgSettings["secrets"]
		if ok {
			secrets, ok := orgSecrets.([]*fleet.EnrollSecret)
			if ok {
				secretValues := make([]string, 0, len(secrets))
				for _, secret := range secrets {
					secretValues = append(secretValues, secret.Secret)
				}
				return secretValues
			}
		}
	} else {
		teamSecrets, ok := config.TeamSettings["secrets"]
		if ok {
			secrets, ok := teamSecrets.([]*fleet.EnrollSecret)
			if ok {
				secretValues := make([]string, 0, len(secrets))
				for _, secret := range secrets {
					secretValues = append(secretValues, secret.Secret)
				}
				return secretValues
			}
		}
	}
	return nil
}

// ensureHistoricalDataDefaults injects default `true` values for any
// `historical_data` sub-key not explicitly specified in the gitops payload.
// Called for both global and team-spec gitops applies so a deployment that
// doesn't pin `historical_data` in YAML keeps the upgrade-friendly default
// of dashboard collection enabled. Mirrors the existing carve-out for
// `enable_software_inventory`.
//
// Returns an error if `historical_data` is present but is not a map (e.g.
// `historical_data: true` or a list), so a malformed YAML fails the gitops
// run loudly instead of being silently replaced with defaults.
func ensureHistoricalDataDefaults(features map[string]any) error {
	raw, present := features["historical_data"]
	historicalData, ok := raw.(map[string]any)
	switch {
	case !present || raw == nil:
		historicalData = map[string]any{}
		features["historical_data"] = historicalData
	case !ok:
		return fmt.Errorf("features.historical_data must be a map, got %T", raw)
	}
	if v, ok := historicalData["uptime"]; !ok || v == nil {
		historicalData["uptime"] = true
	}
	if v, ok := historicalData["vulnerabilities"]; !ok || v == nil {
		historicalData["vulnerabilities"] = true
	}
	return nil
}

// ensureEntraConditionalAccessDefaults turns off any iOS and iPadOS setting the
// YAML leaves out. The server keeps saved values for missing keys, which REST
// PATCH relies on.
func ensureEntraConditionalAccessDefaults(integrations map[string]any) error {
	raw, present := integrations["entra_conditional_access"]
	entra, ok := raw.(map[string]any)
	switch {
	case !present || raw == nil:
		entra = map[string]any{}
		integrations["entra_conditional_access"] = entra
	case !ok:
		return fmt.Errorf("integrations.entra_conditional_access must be a map, got %T", raw)
	}
	for _, key := range []string{"enable_ios_ipados", "require_additional_checks"} {
		if v, ok := entra[key]; !ok || v == nil {
			entra[key] = false
		}
	}
	return nil
}
