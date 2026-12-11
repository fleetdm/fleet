package outboundauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	aws_config "github.com/aws/aws-sdk-go-v2/config"
	"github.com/fleetdm/fleet/v4/server/outboundauth/google"
	"github.com/fleetdm/fleet/v4/server/outboundauth/subject"
	"golang.org/x/oauth2"
	"gopkg.in/yaml.v3"
)

// The settings that hold the outbound_identity document, as errors name them.
const (
	ConfigFileSetting = "outbound_identity.config_file"
	ConfigSetting     = "outbound_identity.config"
)

// Provider types.
const (
	// TypeGoogle gets Google access tokens as a service account, from any of the credential source types.
	TypeGoogle = "google"
)

// Credential source types.
const (
	// CredentialFile reads a subject token from a file before every exchange, such as a projected Kubernetes ServiceAccount token, and exchanges it at Google STS.
	CredentialFile = "file"
	// CredentialAWSCallerIdentity signs an AWS STS GetCallerIdentity request with the AWS credentials from the AWS SDK's default chain, which Google STS replays to AWS (a Google workload identity pool AWS provider).
	CredentialAWSCallerIdentity = "aws_caller_identity"
	// CredentialGoogleDefault uses Google application default credentials, such as the service account attached to Cloud Run, GKE or Compute Engine through the metadata server. There's no workload identity pool or STS exchange.
	CredentialGoogleDefault = "google_default"
)

/*
Document is the outbound_identity setting, version 1:

	version: 1
	profiles:
	  google-workspace:
	    type: google
	    credential_source:
	      type: file
	      file: /var/run/secrets/fleet/outbound/google/token
	    google:
	      workload_identity_provider: //iam.googleapis.com/projects/123456789/locations/global/workloadIdentityPools/fleet/providers/eks
	      service_account: fleet-directory@example.iam.gserviceaccount.com
	bindings:
	  google_workspace: google-workspace
	  google_conditional_access: google-workspace

Decoding is strict: an unknown field is an error.
*/
type Document struct {
	Version  int                      `yaml:"version"`
	Profiles map[string]ProfileConfig `yaml:"profiles"`
	// Bindings maps an integration, by its binding name, to a profile name.
	Bindings map[string]string `yaml:"bindings"`
}

// ProfileConfig is one profile: a provider type, its credential source, and the provider type's settings, in the block named for the type.
type ProfileConfig struct {
	Type             string                 `yaml:"type"`
	CredentialSource CredentialSourceConfig `yaml:"credential_source"`
	Google           *GoogleConfig          `yaml:"google"`
}

// CredentialSourceConfig says how a profile proves its identity. Each type uses its platform's standard credential chain, and the document never holds a credential.
type CredentialSourceConfig struct {
	// Type is CredentialFile, CredentialAWSCallerIdentity or CredentialGoogleDefault.
	Type string `yaml:"type"`
	// File is the token file's absolute path, for CredentialFile. Mount the projected volume's directory, not the file with subPath, which isn't updated when the kubelet rotates the token.
	File string `yaml:"file"`
	// AWSCallerIdentity configures CredentialAWSCallerIdentity. It may be left out.
	AWSCallerIdentity *AWSCallerIdentityConfig `yaml:"aws_caller_identity"`
}

// AWSCallerIdentityConfig configures CredentialAWSCallerIdentity. The AWS credentials come from the AWS SDK's default chain (for example EKS Pod Identity); the target learns the IAM role from AWS STS GetCallerIdentity, which needs no permission.
type AWSCallerIdentityConfig struct {
	// Region is the region of the STS endpoint the target calls. Empty means the AWS SDK's default region (AWS_REGION).
	Region string `yaml:"region"`
}

// GoogleConfig configures TypeGoogle.
type GoogleConfig struct {
	// WorkloadIdentityProvider is the workload identity pool provider that trusts the subject token's issuer, or for CredentialAWSCallerIdentity the AWS account: //iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider> (the leading //iam.googleapis.com/ may be left out). It's required for CredentialFile and CredentialAWSCallerIdentity, and refused for CredentialGoogleDefault.
	WorkloadIdentityProvider string `yaml:"workload_identity_provider"`
	// ServiceAccount is the email of the service account to impersonate. It's required for CredentialFile and CredentialAWSCallerIdentity (the pool's principal for this Fleet server needs roles/iam.workloadIdentityUser on it). For CredentialGoogleDefault it's optional: empty means acting as the default credentials' own identity.
	ServiceAccount string `yaml:"service_account"`
	// ImpersonateServiceAccount, if set, is a second service account that ServiceAccount impersonates, and that the profile then acts as: one shared account can hold the Workspace admin role for several Fleet servers, each with its own ServiceAccount. ServiceAccount needs iam.serviceAccounts.getAccessToken on it (and signJwt for domain-wide delegation).
	ImpersonateServiceAccount string `yaml:"impersonate_service_account"`
}

var (
	profileNameRegexp       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	googleProviderRegexp    = regexp.MustCompile(`^//iam\.googleapis\.com/projects/[0-9]+/locations/global/workloadIdentityPools/[a-z0-9-]+/providers/[a-z0-9-]+$`)
	googleServiceAccountExp = regexp.MustCompile(`^[a-z0-9-]+@[a-z0-9-]+\.iam\.gserviceaccount\.com$|^[0-9]+-compute@developer\.gserviceaccount\.com$`)
)

// Parse decodes and checks an outbound_identity document, YAML or JSON. It makes no request and reads no file.
func Parse(data []byte) (*Document, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc Document
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("outbound_identity: the document is empty")
		}
		return nil, fmt.Errorf("outbound_identity: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("outbound_identity: only one document is allowed")
	}
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return &doc, nil
}

// Validate checks the document without making requests or reading files.
func (d *Document) Validate() error {
	if d.Version != 1 {
		return fmt.Errorf("outbound_identity: version must be 1, not %d", d.Version)
	}
	names := make([]string, 0, len(d.Profiles))
	for name := range d.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !profileNameRegexp.MatchString(name) {
			return fmt.Errorf("outbound_identity: profile name %q must be 1 to 63 lowercase letters, digits and dashes, starting with a letter or digit", name)
		}
		p := d.Profiles[name]
		if err := p.validate(); err != nil {
			return fmt.Errorf("outbound_identity: profiles.%s: %w", name, err)
		}
	}
	bindings := make([]string, 0, len(d.Bindings))
	for b := range d.Bindings {
		bindings = append(bindings, b)
	}
	sort.Strings(bindings)
	for _, b := range bindings {
		types, known := bindingTypes[b]
		if !known {
			return fmt.Errorf("outbound_identity: bindings.%s: unknown integration; known ones are %s", b, strings.Join(knownBindings(), ", "))
		}
		name := d.Bindings[b]
		p, ok := d.Profiles[name]
		if !ok {
			return fmt.Errorf("outbound_identity: bindings.%s: no profile named %q", b, name)
		}
		if !slices.Contains(types, p.Type) {
			return fmt.Errorf("outbound_identity: bindings.%s: profile %s is type %s, which can't serve this integration (it needs %s)", b, name, p.Type, strings.Join(types, " or "))
		}
	}
	return nil
}

func knownBindings() []string {
	names := make([]string, 0, len(bindingTypes))
	for b := range bindingTypes {
		names = append(names, b)
	}
	sort.Strings(names)
	return names
}

func (p *ProfileConfig) validate() error {
	if err := p.CredentialSource.validate(); err != nil {
		return fmt.Errorf("credential_source: %w", err)
	}
	switch p.Type {
	case TypeGoogle:
		if p.Google == nil {
			return errors.New("type google needs a google block")
		}
		if err := p.Google.validate(p.CredentialSource.Type); err != nil {
			return fmt.Errorf("google: %w", err)
		}
	case "":
		return errors.New("type is required")
	default:
		return fmt.Errorf("unknown type %q; this Fleet supports %s", p.Type, TypeGoogle)
	}
	return nil
}

func (s *CredentialSourceConfig) validate() error {
	switch s.Type {
	case CredentialFile:
		switch {
		case s.File == "":
			return errors.New("type file needs file, the token file's path")
		case !filepath.IsAbs(s.File) || filepath.Clean(s.File) != s.File:
			return errors.New("file must be a clean absolute path")
		case s.AWSCallerIdentity != nil:
			return errors.New("aws_caller_identity is only for type aws_caller_identity")
		}
	case CredentialAWSCallerIdentity:
		switch {
		case s.File != "":
			return errors.New("file is only for type file")
		case s.AWSCallerIdentity != nil && s.AWSCallerIdentity.Region != "" && !subject.IsAWSRegion(s.AWSCallerIdentity.Region):
			return errors.New("aws_caller_identity.region must be an AWS region name, such as us-east-1")
		}
	case CredentialGoogleDefault:
		switch {
		case s.File != "":
			return errors.New("file is only for type file")
		case s.AWSCallerIdentity != nil:
			return errors.New("aws_caller_identity is only for type aws_caller_identity")
		}
	case "":
		return errors.New("type is required")
	default:
		return fmt.Errorf("unknown type %q; this Fleet supports %s, %s and %s", s.Type, CredentialFile, CredentialAWSCallerIdentity, CredentialGoogleDefault)
	}
	return nil
}

func (g *GoogleConfig) validate(credentialType string) error {
	if credentialType == CredentialGoogleDefault {
		switch {
		case g.WorkloadIdentityProvider != "":
			return errors.New("workload_identity_provider is only for credential_source types file and aws_caller_identity: google_default credentials are Google's already, with no exchange")
		case g.ServiceAccount != "" && !googleServiceAccountExp.MatchString(g.ServiceAccount):
			return errors.New("service_account must be a Google service account email (<name>@<project>.iam.gserviceaccount.com)")
		case g.ServiceAccount == "" && g.ImpersonateServiceAccount != "":
			return errors.New("impersonate_service_account needs service_account, which impersonates it; to impersonate one service account, set service_account alone")
		}
	} else {
		switch {
		case g.WorkloadIdentityProvider == "":
			return errors.New("workload_identity_provider is required")
		case !googleProviderRegexp.MatchString(g.stsAudience()):
			return errors.New("workload_identity_provider must be //iam.googleapis.com/projects/<project number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>")
		case g.ServiceAccount == "":
			return errors.New("service_account is required: Workspace and Cloud Identity APIs only accept a service account, which the federated principal impersonates")
		case !googleServiceAccountExp.MatchString(g.ServiceAccount):
			return errors.New("service_account must be a Google service account email (<name>@<project>.iam.gserviceaccount.com)")
		}
	}
	switch {
	case g.ImpersonateServiceAccount == "":
		return nil
	case !googleServiceAccountExp.MatchString(g.ImpersonateServiceAccount):
		return errors.New("impersonate_service_account must be a Google service account email (<name>@<project>.iam.gserviceaccount.com)")
	case g.ImpersonateServiceAccount == g.ServiceAccount:
		return errors.New("impersonate_service_account is the same as service_account; leave it out to act as service_account")
	}
	return nil
}

func (g *GoogleConfig) stsAudience() string {
	if strings.HasPrefix(g.WorkloadIdentityProvider, "projects/") {
		return "//iam.googleapis.com/" + g.WorkloadIdentityProvider
	}
	return g.WorkloadIdentityProvider
}

// Options are what New needs besides the document.
type Options struct {
	// HTTPClient makes the providers' requests to Google. It defaults to a fleethttp client with a timeout of google.TokenTimeout. Tests send Google's requests to a fake with its transport.
	HTTPClient *http.Client
	// Logger logs each profile and binding once.
	Logger *slog.Logger
	// AWSConfig replaces the AWS SDK's default configuration for aws_caller_identity credential sources. Tests only.
	AWSConfig *aws.Config
}

// Load reads the outbound_identity document from a file or from the inline setting (at most one may be set) and builds its Registry. With neither set it returns a nil Registry, so every integration uses the credential in its settings.
func Load(ctx context.Context, file, inline string, opts Options) (*Registry, error) {
	var data []byte
	switch {
	case file != "" && inline != "":
		return nil, fmt.Errorf("set %s or %s, not both", ConfigFileSetting, ConfigSetting)
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", ConfigFileSetting, err)
		}
		data = b
	case inline != "":
		data = []byte(inline)
	default:
		return nil, nil
	}
	doc, err := Parse(data)
	if err != nil {
		return nil, err
	}
	return New(ctx, doc, opts)
}

// New builds the Registry for a document that Parse returned (or one that passes Validate). It reads no token, AWS credentials or Google default credentials, and makes no request, except that loading the AWS configuration can look up the region from the instance metadata service when AWS_DEFAULTS_MODE is auto.
func New(ctx context.Context, doc *Document, opts Options) (*Registry, error) {
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	r := &Registry{profiles: map[string]Profile{}, bindings: map[string]Profile{}}
	names := make([]string, 0, len(doc.Profiles))
	for name := range doc.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	bound := map[string][]string{}
	for b, name := range doc.Bindings {
		bound[name] = append(bound[name], b)
	}
	// Each profile's log line, written once every profile has been built.
	logs := make([][]any, 0, len(names))
	for _, name := range names {
		c := doc.Profiles[name]
		p, err := newProfile(ctx, name, c, opts)
		if err != nil {
			return nil, fmt.Errorf("outbound_identity: profiles.%s: %w", name, err)
		}
		r.profiles[name] = p
		for _, b := range bound[name] {
			r.bindings[b] = p
		}
		sort.Strings(bound[name])
		logs = append(logs, []any{"profile", name, "type", p.Type(), "principal", p.Principal(),
			"credential_source", c.CredentialSource.Type, "bindings", strings.Join(bound[name], ",")})
	}
	if opts.Logger != nil {
		for _, args := range logs {
			opts.Logger.InfoContext(ctx, "outbound identity profile", args...)
		}
	}
	return r, nil
}

// loadAWSConfig returns the AWS SDK's default configuration, or Options.AWSConfig, with region if it's set.
func loadAWSConfig(ctx context.Context, region string, opts Options) (aws.Config, error) {
	var awsCfg aws.Config
	if opts.AWSConfig != nil {
		awsCfg = opts.AWSConfig.Copy()
	} else {
		var loadOpts []func(*aws_config.LoadOptions) error
		if region != "" {
			loadOpts = append(loadOpts, aws_config.WithRegion(region))
		}
		cfg, err := aws_config.LoadDefaultConfig(ctx, loadOpts...)
		if err != nil {
			return aws.Config{}, fmt.Errorf("load the AWS configuration: %w", err)
		}
		awsCfg = cfg
	}
	if region != "" {
		awsCfg.Region = region
	}
	return awsCfg, nil
}

// newProfile builds a profile of its provider type, with its credential source.
func newProfile(ctx context.Context, name string, c ProfileConfig, opts Options) (Profile, error) {
	switch c.Type {
	case TypeGoogle:
		g := c.Google
		cfg := google.Config{
			ServiceAccount:            g.ServiceAccount,
			ImpersonateServiceAccount: g.ImpersonateServiceAccount,
			HTTPClient:                opts.HTTPClient,
		}
		switch src := c.CredentialSource; src.Type {
		case CredentialFile:
			cfg.Audience = g.stsAudience()
			cfg.SubjectToken = subject.File{Path: src.File}.SubjectToken
		case CredentialAWSCallerIdentity:
			region := ""
			if src.AWSCallerIdentity != nil {
				region = src.AWSCallerIdentity.Region
			}
			awsCfg, err := loadAWSConfig(ctx, region, opts)
			if err != nil {
				return nil, fmt.Errorf("credential_source: %w", err)
			}
			creds, err := subject.NewAWSCallerIdentity(awsCfg)
			if err != nil {
				return nil, fmt.Errorf("credential_source: %w", err)
			}
			cfg.Audience = g.stsAudience()
			cfg.AWSCredentials = creds
		case CredentialGoogleDefault:
			cfg.DefaultCredentials = true
		}
		p, err := google.New(cfg)
		if err != nil {
			return nil, err
		}
		return &googleProfile{name: name, p: p}, nil
	default:
		return nil, fmt.Errorf("unknown type %q", c.Type)
	}
}

type googleProfile struct {
	name string
	p    *google.Provider
}

func (g *googleProfile) Name() string      { return g.name }
func (g *googleProfile) Type() string      { return TypeGoogle }
func (g *googleProfile) Principal() string { return g.p.ServiceAccount() }

func (g *googleProfile) TokenSource(ctx context.Context, req Request) (oauth2.TokenSource, error) {
	ts, err := g.p.TokenSource(ctx, req.Scopes, req.Subject)
	if err != nil {
		return nil, profileError(g.name, err)
	}
	return &profileTokenSource{profile: g.name, ts: ts}, nil
}

func (g *googleProfile) SignJWT(ctx context.Context, claims map[string]any) (string, error) {
	signed, err := g.p.SignJWT(ctx, claims)
	if err != nil {
		return "", profileError(g.name, err)
	}
	return signed, nil
}

// profileTokenSource names the profile in every error, so an integration's error says which profile failed.
type profileTokenSource struct {
	profile string
	ts      oauth2.TokenSource
}

func (p *profileTokenSource) Token() (*oauth2.Token, error) {
	tok, err := p.ts.Token()
	if err != nil {
		return nil, profileError(p.profile, err)
	}
	return tok, nil
}

// profileError names the profile in err, and makes a failure on this server a *ConfigError.
func profileError(profile string, err error) error {
	if _, ok := errors.AsType[*google.LocalError](err); ok {
		return &ConfigError{Profile: profile, Err: err}
	}
	return fmt.Errorf("outbound identity profile %s: %w", profile, err)
}
