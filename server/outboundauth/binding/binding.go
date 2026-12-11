/*
Package binding is the part of outbound identity that integrations and the server configuration see: the integrations a binding can name, what an integration asks a profile for, and the profile and registry interfaces. The outboundauth package implements them.

It imports only the standard library and oauth2, so packages that fleetd shares with the server, such as server/config and server/fleet, can name these types without linking outboundauth's providers and Google's federation libraries.
*/
package binding

import (
	"context"

	"golang.org/x/oauth2"
)

// The integrations a binding can name, by their name in the outbound_identity document's bindings.
const (
	// GoogleWorkspace is integrations.google_workspace, Google Workspace user and group sync (the Admin SDK Directory API).
	GoogleWorkspace = "google_workspace"
	// GoogleConditionalAccess is integrations.google_conditional_access, Google conditional access (the Cloud Identity Devices API).
	GoogleConditionalAccess = "google_conditional_access"
)

// Request says what token an integration needs.
type Request struct {
	// Scopes are the OAuth scopes the token is for.
	Scopes []string
	// Subject is a user to act as. For a google profile that's domain-wide delegation: the token is the Workspace user's, not the service account's. Google gates it, not Fleet: the service account's client ID must be authorized for the scopes under domain-wide delegation in the Google Admin console, and the profile's credentials need iam.serviceAccounts.signJwt on the service account.
	// Empty means the profile's own identity, which every integration should use unless its API has to act as a particular user.
	Subject string
}

// Profile gets access tokens for one configured identity.
type Profile interface {
	// Name is the profile's name in the outbound_identity document.
	Name() string
	// Type is the provider type, such as google.
	Type() string
	// Principal is who the tokens are for, for display and logs, such as a Google service account email. It isn't secret. It's empty for a profile that acts as Google application default credentials' own identity, which Fleet only learns from Google.
	Principal() string
	// TokenSource returns a token source for req. Without a subject, token sources for the same scopes share their cached token. ctx bounds the token source's requests and how long its Token waits, so get a token source for each use and don't keep it past ctx. A failure on this server, such as an unreadable token file, is an outboundauth.ConfigError.
	TokenSource(ctx context.Context, req Request) (oauth2.TokenSource, error)
	// SignJWT has the profile's identity sign a JWT with claims, without a private key on this server, for an integration that has to hand a JWT signed by its principal to someone else. For a google profile, Google signs it as the profile's service account with the IAM Credentials signJwt method, so the profile's credentials need iam.serviceAccounts.signJwt on it. ctx bounds the request. A failure on this server is an outboundauth.ConfigError.
	SignJWT(ctx context.Context, claims map[string]any) (string, error)
}

// Info describes a bound integration, without anything secret.
type Info struct {
	Binding   string
	Profile   string
	Type      string
	Principal string
}

// Registry is the profiles bound to integrations, which fleet serve builds from the outbound_identity setting.
type Registry interface {
	// Binding returns the profile an integration is bound to, or nil if it isn't bound.
	Binding(name string) Profile
	// Bindings lists the bound integrations, sorted by binding.
	Bindings() []Info
}
