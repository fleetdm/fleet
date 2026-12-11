package outboundauth_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

const (
	directoryScope       = "https://www.googleapis.com/auth/admin.directory.user.readonly"
	devicesScope         = "https://www.googleapis.com/auth/cloud-identity.devices"
	cloudPlatformScope   = "https://www.googleapis.com/auth/cloud-platform"
	sharedServiceAccount = "fleet-directory@example-project.iam.gserviceaccount.com"
)

// profileDocument is an outbound_identity document with one google profile, google, with the lines of its credential_source and google blocks.
func profileDocument(credentialSource, google string) string {
	if google == "" {
		google = "    google: {}\n"
	} else {
		google = "    google:\n" + google
	}
	return "version: 1\nprofiles:\n  google:\n    type: google\n    credential_source:\n" + credentialSource + google
}

const (
	fileSource          = "      type: file\n      file: /var/run/secrets/fleet/outbound/google/token\n"
	callerIdentitySrc   = "      type: aws_caller_identity\n"
	googleDefaultSource = "      type: google_default\n"
	federatedGoogle     = "      workload_identity_provider: " + outboundauthtest.Provider + "\n      service_account: " + outboundauthtest.ServiceAccount + "\n"
	secondHop           = "      impersonate_service_account: " + sharedServiceAccount + "\n"
)

func TestParse(t *testing.T) {
	doc, err := outboundauth.Parse([]byte(profileDocument(fileSource, federatedGoogle)))
	require.NoError(t, err)
	assert.Equal(t, 1, doc.Version)
	assert.Equal(t, outboundauth.CredentialFile, doc.Profiles["google"].CredentialSource.Type)
	assert.Equal(t, outboundauthtest.ServiceAccount, doc.Profiles["google"].Google.ServiceAccount)

	// JSON is YAML, and the inline env var is usually JSON.
	doc, err = outboundauth.Parse([]byte(`{"version": 1, "profiles": {"p": {"type": "google", "credential_source": {"type": "aws_caller_identity", "aws_caller_identity": {"region": "us-gov-west-1"}}, "google": {"workload_identity_provider": "projects/123456789/locations/global/workloadIdentityPools/fleet/providers/aws", "service_account": "` + outboundauthtest.ServiceAccount + `"}}}}`))
	require.NoError(t, err)
	assert.Equal(t, "us-gov-west-1", doc.Profiles["p"].CredentialSource.AWSCallerIdentity.Region)

	// aws_caller_identity's block is optional.
	doc, err = outboundauth.Parse([]byte(profileDocument(callerIdentitySrc, federatedGoogle)))
	require.NoError(t, err)
	assert.Nil(t, doc.Profiles["google"].CredentialSource.AWSCallerIdentity)

	// google_default needs no google settings at all, and can impersonate one service account or two.
	for _, google := range []string{"", "      service_account: " + outboundauthtest.ServiceAccount + "\n", "      service_account: " + outboundauthtest.ServiceAccount + "\n" + secondHop} {
		_, err = outboundauth.Parse([]byte(profileDocument(googleDefaultSource, google)))
		require.NoError(t, err, google)
	}
}

func TestParseRefuses(t *testing.T) {
	valid := profileDocument(fileSource, federatedGoogle)
	cases := []struct {
		name, doc, err string
	}{
		{"empty", ``, "the document is empty"},
		{"not yaml", `version: [`, "outbound_identity: yaml"},
		{"version", strings.Replace(valid, "version: 1", "version: 2", 1), "version must be 1"},
		{"unknown field", strings.Replace(valid, "type: google", "type: google\n    issuer: x", 1), "field issuer not found"},
		{"a secret is an unknown field", strings.Replace(valid, "type: google", "type: google\n    client_secret: x", 1), "field client_secret not found"},
		{"the old subject_token block", strings.Replace(valid, "credential_source:", "subject_token:", 1), "field subject_token not found"},
		{"the old source field", strings.Replace(valid, "      type: file", "      source: file", 1), "field source not found"},
		{"claim checks are gone", profileDocument(fileSource+"      expected_audience: x\n", federatedGoogle), "field expected_audience not found"},
		{"token lifetime is gone", profileDocument(fileSource, federatedGoogle+"      token_lifetime: 30m\n"), "field token_lifetime not found"},
		{"the delegation switch is gone", profileDocument(fileSource, federatedGoogle+"      allow_domain_wide_delegation: true\n"), "field allow_domain_wide_delegation not found"},
		{"aws keys are unknown fields", profileDocument(callerIdentitySrc+"      aws_caller_identity: {access_key_id: AKIDEXAMPLE}\n", federatedGoogle), "field access_key_id not found"},
		{"two documents", valid + "---\nversion: 1\n", "only one document"},
		{"profile name", strings.ReplaceAll(valid, "google:\n    type", "Google_Directory:\n    type"), "profile name \"Google_Directory\""},
		{"no type", strings.Replace(valid, "type: google", "", 1), "type is required"},
		{"unknown type", strings.Replace(valid, "type: google", "type: entra", 1), "unknown type \"entra\""},
		{"no google block", strings.Split(valid, "    google:")[0] + "bindings: {}\n", "type google needs a google block"},
		{"no credential type", profileDocument("      file: /x\n", federatedGoogle), "credential_source: type is required"},
		{"unknown credential type", profileDocument("      type: aws_web_identity\n", federatedGoogle), "unknown type \"aws_web_identity\"; this Fleet supports file, aws_caller_identity and google_default"},
		{"relative file", strings.Replace(valid, "file: /var/run", "file: var/run", 1), "file must be a clean absolute path"},
		{"unclean file", strings.Replace(valid, "file: /var/run", "file: /var/../run", 1), "file must be a clean absolute path"},
		{"no file", profileDocument("      type: file\n", federatedGoogle), "type file needs file"},
		{"file with caller identity block", profileDocument(fileSource+"      aws_caller_identity: {}\n", federatedGoogle), "aws_caller_identity is only for type aws_caller_identity"},
		{"caller identity with file", profileDocument(callerIdentitySrc+"      file: /x\n", federatedGoogle), "file is only for type file"},
		{"caller identity region", profileDocument(callerIdentitySrc+"      aws_caller_identity: {region: evil.example.com/x}\n", federatedGoogle), "aws_caller_identity.region must be an AWS region name"},
		{"caller identity unknown field", profileDocument(callerIdentitySrc+"      aws_caller_identity: {role_arn: x}\n", federatedGoogle), "field role_arn not found"},
		{"default with file", profileDocument(googleDefaultSource+"      file: /x\n", ""), "file is only for type file"},
		{"default with caller identity block", profileDocument(googleDefaultSource+"      aws_caller_identity: {}\n", ""), "aws_caller_identity is only for type aws_caller_identity"},
		{"default with a pool provider", profileDocument(googleDefaultSource, federatedGoogle), "workload_identity_provider is only for credential_source types file and aws_caller_identity"},
		{"default second hop without a first", profileDocument(googleDefaultSource, secondHop), "impersonate_service_account needs service_account"},
		{"default user as service account", profileDocument(googleDefaultSource, "      service_account: admin@example.com\n"), "service_account must be a Google service account email"},
		{"provider", strings.Replace(valid, outboundauthtest.Provider, "https://sts.example.com/pool", 1), "workload_identity_provider must be"},
		{"workforce pool", strings.Replace(valid, outboundauthtest.Provider, "//iam.googleapis.com/locations/global/workforcePools/p/providers/x", 1), "workload_identity_provider must be"},
		{"no provider", profileDocument(callerIdentitySrc, "      service_account: "+outboundauthtest.ServiceAccount+"\n"), "workload_identity_provider is required"},
		{"no service account", profileDocument(fileSource, "      workload_identity_provider: "+outboundauthtest.Provider+"\n"), "service_account is required"},
		{"user as service account", strings.Replace(valid, outboundauthtest.ServiceAccount, "admin@example.com", 1), "service_account must be a Google service account email"},
		{"user to impersonate", profileDocument(fileSource, federatedGoogle+"      impersonate_service_account: admin@example.com\n"), "impersonate_service_account must be a Google service account email"},
		{"impersonate itself", profileDocument(fileSource, federatedGoogle+"      impersonate_service_account: "+outboundauthtest.ServiceAccount+"\n"), "impersonate_service_account is the same as service_account"},
		{"unknown binding", valid + "bindings:\n  google_calendar: google\n", "bindings.google_calendar: unknown integration; known ones are google_conditional_access, google_workspace"},
		{"missing profile", valid + "bindings:\n  google_workspace: other\n", "bindings.google_workspace: no profile named \"other\""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := outboundauth.Parse([]byte(c.doc))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.err)
		})
	}
}

func TestLoad(t *testing.T) {
	ctx := t.Context()

	// Neither setting: no registry, and every integration is unbound.
	r, err := outboundauth.Load(ctx, "", "", outboundauth.Options{})
	require.NoError(t, err)
	assert.Nil(t, r)
	assert.Nil(t, r.Profile("google"))
	assert.Empty(t, r.Bindings())

	_, err = outboundauth.Load(ctx, "/x", "version: 1", outboundauth.Options{})
	require.ErrorContains(t, err, "set outbound_identity.config_file or outbound_identity.config, not both")

	_, err = outboundauth.Load(ctx, filepath.Join(t.TempDir(), "missing.yaml"), "", outboundauth.Options{})
	require.ErrorContains(t, err, "read outbound_identity.config_file")

	file := filepath.Join(t.TempDir(), "outbound-identity.yaml")
	// A profile with no binding is fine: nothing uses it yet.
	require.NoError(t, os.WriteFile(file, []byte(outboundauthtest.GoogleDocument("/var/run/token")), 0o600))
	r, err = outboundauth.Load(ctx, file, "", outboundauth.Options{})
	require.NoError(t, err)
	p := r.Profile("google")
	require.NotNil(t, p)
	assert.Equal(t, "google", p.Name())
	assert.Equal(t, outboundauth.TypeGoogle, p.Type())
	assert.Equal(t, outboundauthtest.ServiceAccount, p.Principal())
	assert.Empty(t, r.Bindings())

	// Google default credentials aren't looked for at startup, and their own identity isn't known until Google says.
	r, err = outboundauth.Load(ctx, "", profileDocument(googleDefaultSource, ""), outboundauth.Options{})
	require.NoError(t, err)
	p = r.Profile("google")
	require.NotNil(t, p)
	assert.Empty(t, p.Principal())
}

func TestBindings(t *testing.T) {
	ctx := t.Context()

	doc, err := outboundauth.Parse([]byte(outboundauthtest.GoogleDocument("/var/run/token", outboundauth.BindingGoogleWorkspace)))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{outboundauth.BindingGoogleWorkspace: "google"}, doc.Bindings)

	// Without the setting, every integration is unbound.
	r, err := outboundauth.Load(ctx, "", "", outboundauth.Options{})
	require.NoError(t, err)
	assert.Nil(t, r.Binding(outboundauth.BindingGoogleWorkspace))

	r, err = outboundauth.Load(ctx, "", outboundauthtest.GoogleDocument("/var/run/token", outboundauth.BindingGoogleWorkspace, outboundauth.BindingGoogleConditionalAccess), outboundauth.Options{})
	require.NoError(t, err)
	p := r.Binding(outboundauth.BindingGoogleConditionalAccess)
	require.NotNil(t, p)
	assert.Same(t, p, r.Binding(outboundauth.BindingGoogleWorkspace))
	assert.Same(t, p, r.Profile("google"))
	assert.Equal(t, []outboundauth.BindingInfo{
		{Binding: "google_conditional_access", Profile: "google", Type: "google", Principal: outboundauthtest.ServiceAccount},
		{Binding: "google_workspace", Profile: "google", Type: "google", Principal: outboundauthtest.ServiceAccount},
	}, r.Bindings())

	// A profile with no binding serves no integration.
	r, err = outboundauth.Load(ctx, "", outboundauthtest.GoogleDocument("/var/run/token"), outboundauth.Options{})
	require.NoError(t, err)
	assert.NotNil(t, r.Profile("google"))
	assert.Nil(t, r.Binding(outboundauth.BindingGoogleWorkspace))
	assert.Nil(t, r.Binding(outboundauth.BindingGoogleConditionalAccess))
}

// newFileProfile builds the registry of a document with a token file source against the Google fake, and returns its google profile.
func newFileProfile(t *testing.T, fake *outboundauthtest.GoogleServer, tokens *outboundauthtest.TokenDir) outboundauth.Profile {
	t.Helper()
	r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument(tokens.Path()), outboundauth.Options{HTTPClient: fake.HTTPClient()})
	require.NoError(t, err)
	p := r.Profile("google")
	require.NotNil(t, p)
	return p
}

// load builds the registry of doc against the Google fake, with the AWS fake's credentials, and returns its google profile.
func load(t *testing.T, fake *outboundauthtest.GoogleServer, doc string) outboundauth.Profile {
	t.Helper()
	r, err := outboundauth.Load(t.Context(), "", doc, outboundauth.Options{HTTPClient: fake.HTTPClient(), AWSConfig: outboundauthtest.AWSConfig()})
	require.NoError(t, err)
	p := r.Profile("google")
	require.NotNil(t, p)
	return p
}

func token(t *testing.T, p outboundauth.Profile, req outboundauth.Request) (*oauth2.Token, error) {
	t.Helper()
	require.NotNil(t, p)
	ts, err := p.TokenSource(t.Context(), req)
	if err != nil {
		return nil, err
	}
	return ts.Token()
}

func TestGoogleFileSource(t *testing.T) {
	ctx := t.Context()
	fake := outboundauthtest.NewGoogleServer(t)
	p := newFileProfile(t, fake, outboundauthtest.NewTokenDir(t))

	tok, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
	require.NoError(t, err)
	assert.Equal(t, "sa:"+outboundauthtest.ServiceAccount+":"+directoryScope+"-2", tok.AccessToken)
	assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, fake.Calls())

	// Cached, across token sources for the same scopes.
	tok2, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
	require.NoError(t, err)
	assert.Equal(t, tok.AccessToken, tok2.AccessToken)
	assert.Len(t, fake.Calls(), 2)

	// Other scopes get their own token, through their own exchange, as Google's library does for each credential.
	_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}})
	require.NoError(t, err)
	assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount, "sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, fake.Calls())

	_, err = p.TokenSource(ctx, outboundauth.Request{})
	require.ErrorContains(t, err, "no scopes")
}

func TestGoogleFileSourceRereadsRotatedToken(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	// Expired a second after it's issued, so a Token call after that exchanges again in the foreground.
	fake.TokenLifetime = time.Second
	tokens := outboundauthtest.NewTokenDir(t)
	ts, err := newFileProfile(t, fake, tokens).TokenSource(t.Context(), outboundauth.Request{Scopes: []string{directoryScope}})
	require.NoError(t, err)

	_, err = ts.Token()
	require.NoError(t, err)
	claims := outboundauthtest.SubjectClaims()
	claims["jti"] = "rotated"
	rotated := outboundauthtest.JWT(claims)
	tokens.WriteToken(rotated)
	time.Sleep(1100 * time.Millisecond)
	_, err = ts.Token()
	require.NoError(t, err)
	subjects := fake.SubjectTokens()
	require.Len(t, subjects, 2)
	assert.NotEqual(t, subjects[0], subjects[1])
	assert.Equal(t, rotated, subjects[1])
}

func TestGoogleConcurrentCallersShareOneExchange(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	p := newFileProfile(t, fake, outboundauthtest.NewTokenDir(t))
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, fake.Calls())
}

// TestGoogleSlowGoogleHonoursCallerDeadlines checks that while Google is slow, each caller gets its error at its own deadline, not after the caller ahead of it in the library's lock gives up.
func TestGoogleSlowGoogleHonoursCallerDeadlines(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	fake.Delay("sts", time.Minute)
	p := newFileProfile(t, fake, outboundauthtest.NewTokenDir(t))
	req := outboundauth.Request{Scopes: []string{directoryScope}}

	// A caller with no deadline, such as a cron job, is the first to wait on Google.
	background, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() {
		ts, err := p.TokenSource(background, req)
		if assert.NoError(t, err) {
			_, err = ts.Token()
			assert.ErrorIs(t, err, context.Canceled)
		}
	})
	require.Eventually(t, func() bool { return len(fake.Calls()) == 1 }, 5*time.Second, 10*time.Millisecond)

	deadlines := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 300 * time.Millisecond, 400 * time.Millisecond, 500 * time.Millisecond}
	for _, deadline := range deadlines {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), deadline)
			defer cancel()
			start := time.Now()
			ts, err := p.TokenSource(ctx, req)
			if assert.NoError(t, err) {
				_, err = ts.Token()
				elapsed := time.Since(start)
				assert.ErrorIs(t, err, context.DeadlineExceeded)
				_, isConfig := errors.AsType[*outboundauth.ConfigError](err)
				assert.False(t, isConfig, "a deadline isn't a configuration error")
				assert.GreaterOrEqual(t, elapsed, deadline)
				assert.Less(t, elapsed, deadline+500*time.Millisecond, "caller with a %s deadline returned after %s", deadline, elapsed)
			}
		})
	}
	// The first caller is still waiting well after every deadline.
	time.Sleep(2 * time.Second)
	stop()
	wg.Wait()
	// Only the first caller's request reached Google while it was slow.
	assert.Len(t, fake.Calls(), 1)
}

func TestGoogleRefusals(t *testing.T) {
	cases := []struct {
		step, body, err string
		status          int
	}{
		{"sts", `{"error":"invalid_request","error_description":"Invalid value for \"audience\"."}`, "exchange the subject token at Google STS (the subject token has iss \"" + outboundauthtest.Issuer + "\", aud [\"" + outboundauthtest.Audience + "\"], sub \"" + outboundauthtest.Subject + "\", exp ", http.StatusBadRequest},
		{"sts", `{"error":"temporarily_unavailable"}`, "exchange the subject token at Google STS (the subject token has iss", http.StatusServiceUnavailable},
		{"generateAccessToken", `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Permission 'iam.serviceAccounts.getAccessToken' denied"}}`, "get an access token as the profile's service account: oauth2: \"PERMISSION_DENIED\" \"Permission 'iam.serviceAccounts.getAccessToken' denied\"", http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s %d", c.step, c.status), func(t *testing.T) {
			fake := outboundauthtest.NewGoogleServer(t)
			fake.Fail(c.step, c.status, c.body)
			p := newFileProfile(t, fake, outboundauthtest.NewTokenDir(t))
			_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "outbound identity profile google: "+c.err)
			assert.NotContains(t, err.Error(), outboundauthtest.ServiceAccount)
			retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
			require.True(t, ok)
			assert.Equal(t, c.status, retrieveErr.Response.StatusCode)
			_, isConfig := errors.AsType[*outboundauth.ConfigError](err)
			assert.False(t, isConfig)
		})
	}
}

// TestGoogleRefusedTokenNamesClaims checks that when STS refuses a token file's token, the error has its claims, so a wrong audience or issuer is obvious, but never the token or its signature.
func TestGoogleRefusedTokenNamesClaims(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	tokens := outboundauthtest.NewTokenDir(t)
	claims := outboundauthtest.SubjectClaims()
	claims["aud"] = "api://AzureADTokenExchange"
	claims["exp"] = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).Unix()
	wrong := outboundauthtest.JWT(claims)
	tokens.WriteToken(wrong)
	p := newFileProfile(t, fake, tokens)

	_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `outbound identity profile google: exchange the subject token at Google STS (the subject token has iss "`+outboundauthtest.Issuer+`", aud "api://AzureADTokenExchange", sub "`+outboundauthtest.Subject+`", exp 2030-01-02T03:04:05Z): oauth2: "invalid_grant" "The audience in ID Token does not match the expected audience."`)
	for part := range strings.SplitSeq(wrong, ".") {
		assert.NotContains(t, err.Error(), part)
	}
	retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
	require.True(t, ok)
	assert.Equal(t, http.StatusBadRequest, retrieveErr.Response.StatusCode)

	// A token that isn't a JWT says so.
	tokens.WriteToken("projected-token")
	_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}})
	require.ErrorContains(t, err, "exchange the subject token at Google STS (the subject token isn't a JWT): oauth2: \"invalid_grant\"")
}

func TestLocalFailuresAreConfigErrors(t *testing.T) {
	requireConfigError := func(t *testing.T, err error, contains string) {
		t.Helper()
		require.Error(t, err)
		assert.Contains(t, err.Error(), contains)
		cfgErr, ok := errors.AsType[*outboundauth.ConfigError](err)
		require.True(t, ok, "%v isn't a ConfigError", err)
		assert.Equal(t, "google", cfgErr.Profile)
		_, isRefusal := errors.AsType[*oauth2.RetrieveError](err)
		assert.False(t, isRefusal)
	}

	t.Run("missing token file", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		p := load(t, fake, outboundauthtest.GoogleDocument(filepath.Join(t.TempDir(), "token")))
		_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		requireConfigError(t, err, "outbound identity profile google: read the subject token file")
		assert.Empty(t, fake.Calls())
	})

	t.Run("empty token file", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		tokens := outboundauthtest.NewTokenDir(t)
		tokens.WriteToken("")
		p := load(t, fake, outboundauthtest.GoogleDocument(tokens.Path()))
		_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		requireConfigError(t, err, "is empty")
		assert.Empty(t, fake.Calls())
	})

	t.Run("AWS credentials can't be loaded", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		broken := outboundauthtest.AWSConfig()
		broken.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{}, errors.New("no EKS Pod Identity agent")
		})
		r, err := outboundauth.Load(t.Context(), "", profileDocument(callerIdentitySrc, federatedGoogle), outboundauth.Options{HTTPClient: fake.HTTPClient(), AWSConfig: broken})
		require.NoError(t, err)
		_, err = token(t, r.Profile("google"), outboundauth.Request{Scopes: []string{directoryScope}})
		requireConfigError(t, err, "outbound identity profile google: load the AWS credentials: no EKS Pod Identity agent")
		assert.Empty(t, fake.Calls())
	})

	t.Run("Pod Identity agent refuses", func(t *testing.T) {
		agent := outboundauthtest.NewPodIdentityAgent(t)
		agent.Fail(http.StatusBadRequest, "no association for the service account")
		fake := outboundauthtest.NewGoogleServer(t)
		r, err := outboundauth.Load(t.Context(), "", profileDocument(callerIdentitySrc, federatedGoogle), outboundauth.Options{HTTPClient: fake.HTTPClient(), AWSConfig: outboundauthtest.AWSEndpointConfig(agent.URL, time.Second)})
		require.NoError(t, err)
		_, err = token(t, r.Profile("google"), outboundauth.Request{Scopes: []string{directoryScope}})
		requireConfigError(t, err, "no association for the service account")
		assert.Empty(t, fake.Calls())
	})

	t.Run("metadata server refuses", func(t *testing.T) {
		metadata := outboundauthtest.UseMetadata(t)
		metadata.Fail(http.StatusNotFound)
		fake := outboundauthtest.NewGoogleServer(t)
		_, err := token(t, load(t, fake, profileDocument(googleDefaultSource, "")), outboundauth.Request{Scopes: []string{directoryScope}})
		requireConfigError(t, err, "credentials: cannot fetch token")
	})

	t.Run("delegation without a service account to sign as", func(t *testing.T) {
		outboundauthtest.UseMetadata(t)
		fake := outboundauthtest.NewGoogleServer(t)
		_, err := token(t, load(t, fake, profileDocument(googleDefaultSource, "")), outboundauth.Request{Scopes: []string{directoryScope}, Subject: "user@example.com"})
		requireConfigError(t, err, "with default credentials it needs service_account")
	})
}

// TestNetworkFailuresAreNotConfigErrors checks that a request to the platform's credential endpoint that gets no answer (refused, reset or timed out, through the AWS SDK's and Google's own clients) isn't a configuration error, so integrations retry it later, and that it isn't taken for Google's refusal either.
func TestNetworkFailuresAreNotConfigErrors(t *testing.T) {
	requireNetworkError := func(t *testing.T, err error, contains string) {
		t.Helper()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outbound identity profile google: ")
		assert.Contains(t, err.Error(), contains)
		_, isConfig := errors.AsType[*outboundauth.ConfigError](err)
		assert.False(t, isConfig, "%v is a ConfigError", err)
		_, isRefusal := errors.AsType[*oauth2.RetrieveError](err)
		assert.False(t, isRefusal)
	}
	awsToken := func(t *testing.T, fake *outboundauthtest.GoogleServer, awsCfg *aws.Config) error {
		t.Helper()
		r, err := outboundauth.Load(t.Context(), "", profileDocument(callerIdentitySrc, federatedGoogle), outboundauth.Options{HTTPClient: fake.HTTPClient(), AWSConfig: awsCfg})
		require.NoError(t, err)
		_, err = token(t, r.Profile("google"), outboundauth.Request{Scopes: []string{directoryScope}})
		return err
	}

	t.Run("Pod Identity agent refuses connections", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		err := awsToken(t, fake, outboundauthtest.AWSEndpointConfig("http://"+outboundauthtest.ClosedAddress(t)+"/v1/credentials", time.Second))
		requireNetworkError(t, err, "exceeded maximum number of attempts")
		_, ok := errors.AsType[*url.Error](err)
		assert.True(t, ok)
		assert.Empty(t, fake.Calls())
	})

	t.Run("Pod Identity agent times out", func(t *testing.T) {
		agent := outboundauthtest.NewPodIdentityAgent(t)
		agent.Delay(5 * time.Second)
		fake := outboundauthtest.NewGoogleServer(t)
		err := awsToken(t, fake, outboundauthtest.AWSEndpointConfig(agent.URL, 50*time.Millisecond))
		requireNetworkError(t, err, "Client.Timeout exceeded")
		assert.Empty(t, fake.Calls())

		// The same agent answering serves.
		agent.Delay(0)
		require.NoError(t, awsToken(t, fake, outboundauthtest.AWSEndpointConfig(agent.URL, time.Second)))
	})

	t.Run("DNS lookup fails", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		broken := outboundauthtest.AWSConfig()
		broken.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{}, fmt.Errorf("no EC2 IMDS role found, %w", &net.DNSError{Err: "no such host", Name: "imds.invalid", IsNotFound: true})
		})
		requireNetworkError(t, awsToken(t, fake, broken), "no such host")
	})

	t.Run("metadata server refuses connections", func(t *testing.T) {
		outboundauthtest.UseUnreachableMetadata(t)
		fake := outboundauthtest.NewGoogleServer(t)
		for _, google := range []string{"", "      service_account: " + outboundauthtest.ServiceAccount + "\n"} {
			p := load(t, fake, profileDocument(googleDefaultSource, google))
			_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
			requireNetworkError(t, err, "credentials: cannot fetch token")
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
		}
		assert.Empty(t, fake.Calls())
	})

	t.Run("metadata server drops the connection", func(t *testing.T) {
		metadata := outboundauthtest.UseMetadata(t)
		metadata.Drop(true)
		fake := outboundauthtest.NewGoogleServer(t)
		p := load(t, fake, profileDocument(googleDefaultSource, ""))
		_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		requireNetworkError(t, err, "credentials: cannot fetch token")

		metadata.Drop(false)
		_, err = token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		require.NoError(t, err)
	})
}

// TestGoogleDelegation checks that a request with a subject is domain-wide delegation, with no switch in Fleet: Google decides whether the service account may act as the user.
func TestGoogleDelegation(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	p := load(t, fake, outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path()))
	tok, err := token(t, p, outboundauth.Request{Scopes: []string{"calendar"}, Subject: "user@example.com"})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(tok.AccessToken, "delegated:user@example.com:calendar-"), tok.AccessToken)
	assert.Equal(t, []string{"sts", "signJwt " + outboundauthtest.ServiceAccount, "token"}, fake.Calls())
	signed := fake.Signed()
	require.Len(t, signed, 1)
	assert.Equal(t, outboundauthtest.ServiceAccount, signed[0].Iss)
	assert.Equal(t, "user@example.com", signed[0].Sub)
	assert.Equal(t, "https://oauth2.googleapis.com/token", signed[0].Aud)

	// Without a subject, the same profile acts as its service account.
	tok, err = token(t, p, outboundauth.Request{Scopes: []string{"calendar"}})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(tok.AccessToken, "sa:"+outboundauthtest.ServiceAccount+":calendar-"), tok.AccessToken)
}

// TestGoogleTokenCache checks that subject-less token providers are shared, one per scope set, and that a request with a subject gets a fresh one every time, so nothing is kept per user; the federated hop is shared by both.
func TestGoogleTokenCache(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	p := load(t, fake, outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path()))

	for range 2 {
		_, err := token(t, p, outboundauth.Request{Scopes: []string{"calendar"}, Subject: "user@example.com"})
		require.NoError(t, err)
	}
	_, err := token(t, p, outboundauth.Request{Scopes: []string{"calendar"}, Subject: "other@example.com"})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"sts", "signJwt " + outboundauthtest.ServiceAccount, "token",
		"signJwt " + outboundauthtest.ServiceAccount, "token",
		"signJwt " + outboundauthtest.ServiceAccount, "token",
	}, fake.Calls())
	assert.Len(t, fake.Signed(), 3)

	calls := len(fake.Calls())
	for range 3 {
		_, err := token(t, p, outboundauth.Request{Scopes: []string{"calendar"}})
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, fake.Calls()[calls:])
}

func TestGoogleDelegationRefusals(t *testing.T) {
	cases := []struct {
		step, body, err string
		status          int
	}{
		{"signJwt", `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Permission 'iam.serviceAccounts.signJwt' denied"}}`, "sign the delegation assertion as the profile's service account: oauth2: \"PERMISSION_DENIED\"", http.StatusForbidden},
		{"token", `{"error":"unauthorized_client","error_description":"Client is unauthorized to retrieve access tokens using this method."}`, "get a delegated access token for the user: oauth2: \"unauthorized_client\"", http.StatusUnauthorized},
		{"token", `{"error":"backendError"}`, "get a delegated access token for the user: oauth2: \"backendError\"", http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s %d", c.step, c.status), func(t *testing.T) {
			fake := outboundauthtest.NewGoogleServer(t)
			fake.Fail(c.step, c.status, c.body)
			p := load(t, fake, outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path()))
			_, err := token(t, p, outboundauth.Request{Scopes: []string{"calendar"}, Subject: "user@example.com"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "outbound identity profile google: "+c.err)
			assert.NotContains(t, err.Error(), "user@example.com")
			assert.NotContains(t, err.Error(), outboundauthtest.ServiceAccount)
			retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
			require.True(t, ok)
			assert.Equal(t, c.status, retrieveErr.Response.StatusCode)
		})
	}
}

// TestGoogleSignJWT checks that a profile has Google sign a JWT as its service account with signJwt, authenticated by its hop, with the claims as given, and that a refusal keeps its status.
func TestGoogleSignJWT(t *testing.T) {
	claims := map[string]any{"iss": outboundauthtest.ServiceAccount, "scope": devicesScope, "aud": "https://oauth2.googleapis.com/token", "iat": 1000, "exp": 1120, "jti": "n0nce"}

	t.Run("service account", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		p := load(t, fake, outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path()))
		signed, err := p.SignJWT(t.Context(), claims)
		require.NoError(t, err)
		assert.Equal(t, []string{"sts", "signJwt " + outboundauthtest.ServiceAccount}, fake.Calls())
		assert.Equal(t, []outboundauthtest.Claims{{
			Iss: outboundauthtest.ServiceAccount, Scope: devicesScope, Aud: "https://oauth2.googleapis.com/token", Iat: 1000, Exp: 1120, Jti: "n0nce",
		}}, fake.Signed())
		parts := strings.Split(signed, ".")
		require.Len(t, parts, 3)
		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		require.NoError(t, err)
		want, err := json.Marshal(claims)
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(payload))

		// A token request afterwards shares the hop's exchange.
		_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}, Subject: "admin@example.com"})
		require.NoError(t, err)
		assert.Equal(t, []string{"sts", "signJwt " + outboundauthtest.ServiceAccount, "signJwt " + outboundauthtest.ServiceAccount, "token"}, fake.Calls())
	})

	t.Run("second hop", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		fake.Grant(outboundauthtest.ServiceAccount, sharedServiceAccount)
		p := load(t, fake, fmt.Sprintf(profileDocument("      type: file\n      file: %s\n", federatedGoogle+secondHop), outboundauthtest.NewTokenDir(t).Path()))
		shared := map[string]any{"iss": sharedServiceAccount, "jti": "n0nce"}
		_, err := p.SignJWT(t.Context(), shared)
		require.NoError(t, err)
		assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount, "signJwt " + sharedServiceAccount + " as " + outboundauthtest.ServiceAccount}, fake.Calls())
		require.Len(t, fake.Signed(), 1)
		assert.Equal(t, sharedServiceAccount, fake.Signed()[0].Iss)
		assert.False(t, fake.Signed()[0].HasSub)
	})

	t.Run("refused", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		fake.Fail("signJwt", http.StatusForbidden, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Permission 'iam.serviceAccounts.signJwt' denied"}}`)
		p := load(t, fake, outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path()))
		_, err := p.SignJWT(t.Context(), claims)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outbound identity profile google: sign a JWT as the profile's service account: oauth2: \"PERMISSION_DENIED\"")
		assert.NotContains(t, err.Error(), outboundauthtest.ServiceAccount)
		retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
		require.True(t, ok)
		assert.Equal(t, http.StatusForbidden, retrieveErr.Response.StatusCode)
		_, isConfig := errors.AsType[*outboundauth.ConfigError](err)
		assert.False(t, isConfig)
	})

	t.Run("hop refused", func(t *testing.T) {
		fake := outboundauthtest.NewGoogleServer(t)
		fake.Fail("sts", http.StatusBadRequest, `{"error":"invalid_grant","error_description":"refused"}`)
		p := load(t, fake, outboundauthtest.GoogleDocument(outboundauthtest.NewTokenDir(t).Path()))
		_, err := p.SignJWT(t.Context(), claims)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outbound identity profile google: exchange the subject token at Google STS")
		retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
		require.True(t, ok)
		assert.Equal(t, http.StatusBadRequest, retrieveErr.Response.StatusCode)
		assert.Equal(t, []string{"sts"}, fake.Calls())
	})

	t.Run("default credentials without a service account", func(t *testing.T) {
		outboundauthtest.UseMetadata(t)
		fake := outboundauthtest.NewGoogleServer(t)
		p := load(t, fake, profileDocument(googleDefaultSource, ""))
		_, err := p.SignJWT(t.Context(), claims)
		require.Error(t, err)
		cfgErr, ok := errors.AsType[*outboundauth.ConfigError](err)
		require.True(t, ok, "%v isn't a ConfigError", err)
		assert.Equal(t, "google", cfgErr.Profile)
		assert.Contains(t, err.Error(), "needs service_account")
		assert.Empty(t, fake.Calls())
	})
}

// TestGoogleSecondHop checks impersonate_service_account for each credential source type: the first service account impersonates the shared one, which the profile acts as, with or without a subject.
func TestGoogleSecondHop(t *testing.T) {
	cases := []struct {
		name   string
		doc    string
		first  []string
		caller string
		setup  func(t *testing.T)
	}{
		{
			name:   "file",
			doc:    profileDocument("      type: file\n      file: %s\n", federatedGoogle+secondHop),
			first:  []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount},
			caller: outboundauthtest.ServiceAccount,
		},
		{
			name:   "aws_caller_identity",
			doc:    profileDocument(callerIdentitySrc, federatedGoogle+secondHop),
			first:  []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount},
			caller: outboundauthtest.ServiceAccount,
		},
		{
			name:   "google_default",
			doc:    profileDocument(googleDefaultSource, "      service_account: "+outboundauthtest.ServiceAccount+"\n"+secondHop),
			first:  []string{"generateAccessToken " + outboundauthtest.ServiceAccount + " as " + outboundauthtest.DefaultServiceAccount},
			caller: outboundauthtest.ServiceAccount,
			setup:  func(t *testing.T) { outboundauthtest.UseMetadata(t) },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.setup != nil {
				c.setup(t)
			}
			fake := outboundauthtest.NewGoogleServer(t)
			fake.Grant(outboundauthtest.DefaultServiceAccount, outboundauthtest.ServiceAccount)
			fake.Grant(outboundauthtest.ServiceAccount, sharedServiceAccount)
			doc := c.doc
			if strings.Contains(doc, "%s") {
				doc = fmt.Sprintf(doc, outboundauthtest.NewTokenDir(t).Path())
			}
			p := load(t, fake, doc)
			assert.Equal(t, sharedServiceAccount, p.Principal())

			tok, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(tok.AccessToken, "sa:"+sharedServiceAccount+":"+directoryScope+"-"), tok.AccessToken)
			assert.Equal(t, append(c.first, "generateAccessToken "+sharedServiceAccount+" as "+c.caller), fake.Calls())

			// Other scopes, and a subject, reuse the first hop's token. The shared account signs the assertion as itself.
			_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}})
			require.NoError(t, err)
			tok, err = token(t, p, outboundauth.Request{Scopes: []string{"calendar"}, Subject: "user@example.com"})
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(tok.AccessToken, "delegated:user@example.com:calendar-"), tok.AccessToken)
			assert.Equal(t, []string{
				"generateAccessToken " + sharedServiceAccount + " as " + c.caller,
				"signJwt " + sharedServiceAccount + " as " + c.caller,
				"token",
			}, fake.Calls()[len(c.first)+1:])
			require.Len(t, fake.Signed(), 1)
			assert.Equal(t, sharedServiceAccount, fake.Signed()[0].Iss)
		})
	}
}

func TestGoogleSecondHopNotGranted(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	p := load(t, fake, profileDocument(fmt.Sprintf("      type: file\n      file: %s\n", outboundauthtest.NewTokenDir(t).Path()), federatedGoogle+secondHop))
	_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
	require.Error(t, err)
	// The error says which hop was refused, without the accounts' emails.
	assert.Contains(t, err.Error(), "outbound identity profile google: get an access token as the profile's service account: oauth2: \"PERMISSION_DENIED\"")
	retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
	require.True(t, ok)
	assert.Equal(t, http.StatusForbidden, retrieveErr.Response.StatusCode)

	// The first hop refused instead.
	fake = outboundauthtest.NewGoogleServer(t)
	fake.Fail("generateAccessToken", http.StatusForbidden, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"denied"}}`)
	p = load(t, fake, profileDocument(fmt.Sprintf("      type: file\n      file: %s\n", outboundauthtest.NewTokenDir(t).Path()), federatedGoogle+secondHop))
	_, err = token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
	require.ErrorContains(t, err, "get an access token as service_account, the first of the two: oauth2: \"PERMISSION_DENIED\"")
}

func TestGoogleDefaultCredentials(t *testing.T) {
	t.Run("as the default identity", func(t *testing.T) {
		metadata := outboundauthtest.UseMetadata(t)
		fake := outboundauthtest.NewGoogleServer(t)
		p := load(t, fake, profileDocument(googleDefaultSource, ""))
		tok, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(tok.AccessToken, "sa:"+outboundauthtest.DefaultServiceAccount+":"+directoryScope+"-"), tok.AccessToken)
		// Cached per scope set like any other token, and nothing goes to Google's token endpoints.
		_, err = token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		require.NoError(t, err)
		_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}})
		require.NoError(t, err)
		assert.Equal(t, []string{directoryScope, devicesScope}, metadata.Scopes())
		assert.Empty(t, fake.Calls())
	})

	t.Run("impersonating service_account", func(t *testing.T) {
		metadata := outboundauthtest.UseMetadata(t)
		fake := outboundauthtest.NewGoogleServer(t)
		fake.Grant(outboundauthtest.DefaultServiceAccount, outboundauthtest.ServiceAccount)
		p := load(t, fake, profileDocument(googleDefaultSource, "      service_account: "+outboundauthtest.ServiceAccount+"\n"))
		assert.Equal(t, outboundauthtest.ServiceAccount, p.Principal())
		tok, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(tok.AccessToken, "sa:"+outboundauthtest.ServiceAccount+":"+directoryScope+"-"), tok.AccessToken)
		_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"generateAccessToken " + outboundauthtest.ServiceAccount + " as " + outboundauthtest.DefaultServiceAccount,
			"generateAccessToken " + outboundauthtest.ServiceAccount + " as " + outboundauthtest.DefaultServiceAccount,
		}, fake.Calls())
		// One default token for both, with the scope impersonation needs.
		assert.Equal(t, []string{cloudPlatformScope}, metadata.Scopes())

		// A subject is delegation as service_account, signed with the default credentials.
		tok, err = token(t, p, outboundauth.Request{Scopes: []string{"calendar"}, Subject: "user@example.com"})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(tok.AccessToken, "delegated:user@example.com:calendar-"), tok.AccessToken)
		assert.Equal(t, []string{"signJwt " + outboundauthtest.ServiceAccount + " as " + outboundauthtest.DefaultServiceAccount, "token"}, fake.Calls()[2:])
		assert.Equal(t, outboundauthtest.ServiceAccount, fake.Signed()[0].Iss)
	})

	t.Run("not granted", func(t *testing.T) {
		outboundauthtest.UseMetadata(t)
		fake := outboundauthtest.NewGoogleServer(t)
		p := load(t, fake, profileDocument(googleDefaultSource, "      service_account: "+outboundauthtest.ServiceAccount+"\n"))
		_, err := token(t, p, outboundauth.Request{Scopes: []string{directoryScope}})
		require.ErrorContains(t, err, "outbound identity profile google: get an access token as the profile's service account: oauth2: \"PERMISSION_DENIED\"")
		retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
		require.True(t, ok)
		assert.Equal(t, http.StatusForbidden, retrieveErr.Response.StatusCode)
	})
}

func TestAWSCallerIdentitySource(t *testing.T) {
	fake := outboundauthtest.NewGoogleServer(t)
	p := load(t, fake, profileDocument(callerIdentitySrc, federatedGoogle))
	assert.Equal(t, outboundauthtest.ServiceAccount, p.Principal())

	ts, err := p.TokenSource(t.Context(), outboundauth.Request{Scopes: []string{directoryScope}})
	require.NoError(t, err)
	tok, err := ts.Token()
	require.NoError(t, err)
	assert.Equal(t, "sa:"+outboundauthtest.ServiceAccount+":"+directoryScope+"-2", tok.AccessToken)
	assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, fake.Calls())
	assert.Equal(t, []outboundauthtest.AWSCaller{{Region: outboundauthtest.AWSRegion, AccessKeyID: outboundauthtest.AWSAccessKeyID, SessionToken: true}}, fake.AWSCallers())
	// Cached like any other token, and other scopes sign a new request.
	_, err = ts.Token()
	require.NoError(t, err)
	assert.Len(t, fake.AWSCallers(), 1)
	_, err = token(t, p, outboundauth.Request{Scopes: []string{devicesScope}})
	require.NoError(t, err)
	assert.Len(t, fake.AWSCallers(), 2)

	// Long-term credentials have no session token to send.
	longTerm := outboundauthtest.AWSConfig()
	longTerm.Credentials = credentials.NewStaticCredentialsProvider(outboundauthtest.AWSAccessKeyID, "long-term-secret", "")
	fake = outboundauthtest.NewGoogleServer(t)
	r, err := outboundauth.Load(t.Context(), "", profileDocument(callerIdentitySrc, federatedGoogle), outboundauth.Options{HTTPClient: fake.HTTPClient(), AWSConfig: longTerm})
	require.NoError(t, err)
	_, err = token(t, r.Profile("google"), outboundauth.Request{Scopes: []string{directoryScope}})
	require.NoError(t, err)
	assert.Equal(t, []outboundauthtest.AWSCaller{{Region: outboundauthtest.AWSRegion, AccessKeyID: outboundauthtest.AWSAccessKeyID}}, fake.AWSCallers())
	// The secret never leaves Fleet, only the signature made with it.
	subjects := fake.SubjectTokens()
	require.Len(t, subjects, 1)
	assert.NotContains(t, subjects[0], "long-term-secret")

	// Delegation works the same way, with the federated token signing the assertion.
	fake = outboundauthtest.NewGoogleServer(t)
	tok, err = token(t, load(t, fake, profileDocument(callerIdentitySrc, federatedGoogle)), outboundauth.Request{Scopes: []string{"calendar"}, Subject: "user@example.com"})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(tok.AccessToken, "delegated:user@example.com:calendar-"), tok.AccessToken)
	assert.Equal(t, []string{"sts", "signJwt " + outboundauthtest.ServiceAccount, "token"}, fake.Calls())
}

func TestAWSCallerIdentityRefusals(t *testing.T) {
	body := `{"error":"invalid_grant","error_description":"The caller does not have permission"}`
	for name, google := range map[string]string{"service account": federatedGoogle, "impersonate": federatedGoogle + secondHop} {
		t.Run(name, func(t *testing.T) {
			fake := outboundauthtest.NewGoogleServer(t)
			fake.Fail("sts", http.StatusForbidden, body)
			_, err := token(t, load(t, fake, profileDocument(callerIdentitySrc, google)), outboundauth.Request{Scopes: []string{directoryScope}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "outbound identity profile google: exchange the AWS credentials at Google STS: oauth2: \"invalid_grant\" \"The caller does not have permission\"")
			retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err)
			require.True(t, ok)
			assert.Equal(t, http.StatusForbidden, retrieveErr.Response.StatusCode)
		})
	}
}

func TestAWSCallerIdentityRegion(t *testing.T) {
	ctx := t.Context()
	exchange := func(t *testing.T, doc string, awsCfg *aws.Config) []outboundauthtest.AWSCaller {
		t.Helper()
		fake := outboundauthtest.NewGoogleServer(t)
		r, err := outboundauth.Load(ctx, "", doc, outboundauth.Options{HTTPClient: fake.HTTPClient(), AWSConfig: awsCfg})
		require.NoError(t, err)
		_, err = token(t, r.Profile("google"), outboundauth.Request{Scopes: []string{directoryScope}})
		require.NoError(t, err)
		return fake.AWSCallers()
	}
	withRegion := profileDocument(callerIdentitySrc+"      aws_caller_identity:\n        region: us-west-2\n", federatedGoogle)
	noBlock := profileDocument(callerIdentitySrc, federatedGoogle)

	// The block's region wins over the AWS configuration's.
	callers := exchange(t, withRegion, outboundauthtest.AWSConfig())
	require.Len(t, callers, 1)
	assert.Equal(t, "us-west-2", callers[0].Region)

	// No region anywhere: there's no regional endpoint for Google to call.
	noRegion := outboundauthtest.AWSConfig()
	noRegion.Region = ""
	_, err := outboundauth.Load(ctx, "", noBlock, outboundauth.Options{AWSConfig: noRegion})
	require.ErrorContains(t, err, "outbound_identity: profiles.google: credential_source: AWS STS GetCallerIdentity, which the target calls to verify Fleet's AWS credentials, needs a regional endpoint: set aws_caller_identity.region or AWS_REGION")
	callers = exchange(t, withRegion, noRegion)
	assert.Equal(t, "us-west-2", callers[0].Region)

	// No credentials provider at all is refused at startup too.
	noCredentials := outboundauthtest.AWSConfig()
	noCredentials.Credentials = nil
	_, err = outboundauth.Load(ctx, "", noBlock, outboundauth.Options{AWSConfig: noCredentials})
	require.ErrorContains(t, err, "the AWS configuration has no credentials")

	// The AWS SDK's default chain: AWS_REGION, and credentials from the environment (EKS Pod Identity and IRSA come through the same chain), with no shared files.
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_REGION", "eu-west-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDENVIRONMENT")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake")
	t.Setenv("AWS_SESSION_TOKEN", "fake-session")
	callers = exchange(t, noBlock, nil)
	assert.Equal(t, []outboundauthtest.AWSCaller{{Region: "eu-west-1", AccessKeyID: "AKIDENVIRONMENT", SessionToken: true}}, callers)
	callers = exchange(t, withRegion, nil)
	assert.Equal(t, "us-west-2", callers[0].Region)
	t.Setenv("AWS_REGION", "")
	_, err = outboundauth.Load(ctx, "", noBlock, outboundauth.Options{})
	require.ErrorContains(t, err, "needs a regional endpoint")
}

func TestManagedMessage(t *testing.T) {
	r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument("/var/run/token"), outboundauth.Options{})
	require.NoError(t, err)
	assert.Equal(t, "Google Workspace credentials are managed in the server configuration (outbound_identity binding google_workspace, profile google), so they can't be set through the API, UI or GitOps. Remove api_key_json.",
		outboundauth.ManagedMessage(outboundauth.BindingGoogleWorkspace, r.Profile("google"), "Google Workspace", "api_key_json"))
}
