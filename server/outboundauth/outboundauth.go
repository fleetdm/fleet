/*
Package outboundauth gives Fleet's integrations short-lived credentials for external APIs from an outbound identity: the identity the platform Fleet runs on gives this server, configured in the server configuration instead of a credential stored in the database.

The outbound_identity server setting is a YAML or JSON document (see Document) of named profiles and of bindings from integrations to profiles. A profile pairs a credential source, which is how Fleet proves who it is through the platform's standard credential chain (a projected Kubernetes ServiceAccount token read from a file, the AWS SDK's default chain, or Google application default credentials), with a provider type that turns it into access tokens for the target (google: Google STS and the IAM Credentials API). The document holds no secret.

An integration bound to a profile gets its tokens from the profile, and its credential can't be set through the API, UI or GitOps; one stored before the binding is kept but not used, so removing the binding goes back to it. An integration that isn't bound works as before, with the credential in its settings.

A new provider type implements Profile and is added where newProfile builds profiles; integrations only see Profile.
*/
package outboundauth

import (
	"fmt"
	"sort"

	"github.com/fleetdm/fleet/v4/server/outboundauth/binding"
)

// The consumer-facing types live in the binding package, which fleetd can import without linking the providers.
type (
	// Request says what token an integration needs.
	Request = binding.Request
	// Profile gets access tokens for one configured identity.
	Profile = binding.Profile
	// BindingInfo describes a bound integration, without anything secret.
	BindingInfo = binding.Info
)

// Bindings are the integrations a profile can serve, by their name in the outbound_identity document's bindings.
const (
	BindingGoogleWorkspace         = binding.GoogleWorkspace
	BindingGoogleConditionalAccess = binding.GoogleConditionalAccess
)

// ConfigError is a failure on this Fleet server rather than at the target: the token file is missing, empty or unreadable, or the AWS or Google default credentials can't be loaded or are refused by the platform's credential endpoint. Retrying won't help until the server's configuration or platform is fixed, so integrations report it as a configuration problem, not an outage. A network failure reaching the credential endpoint (a timeout, a refused or reset connection, a failed DNS lookup) isn't one: it's an outage, as a network failure reaching the target is.
type ConfigError struct {
	// Profile is the profile's name.
	Profile string
	Err     error
}

func (e *ConfigError) Error() string {
	return fmt.Sprintf("outbound identity profile %s: %v", e.Profile, e.Err)
}

func (e *ConfigError) Unwrap() error { return e.Err }

// bindingTypes are the integrations a profile can serve, by their binding name, with the provider types each accepts.
var bindingTypes = map[string][]string{
	BindingGoogleWorkspace:         {TypeGoogle},
	BindingGoogleConditionalAccess: {TypeGoogle},
}

var _ binding.Registry = (*Registry)(nil)

// Registry holds the profiles and bindings of the server's outbound_identity setting. A nil Registry has none, so every integration uses the credential in its settings, as it does without the setting.
type Registry struct {
	profiles map[string]Profile
	bindings map[string]Profile
}

// Binding returns the profile an integration is bound to, or nil if it isn't bound.
func (r *Registry) Binding(name string) Profile {
	if r == nil {
		return nil
	}
	return r.bindings[name]
}

// Profile returns a profile by name, or nil.
func (r *Registry) Profile(name string) Profile {
	if r == nil {
		return nil
	}
	return r.profiles[name]
}

// Bindings lists the bound integrations, sorted by binding.
func (r *Registry) Bindings() []BindingInfo {
	if r == nil {
		return nil
	}
	infos := make([]BindingInfo, 0, len(r.bindings))
	for b, p := range r.bindings {
		infos = append(infos, BindingInfo{Binding: b, Profile: p.Name(), Type: p.Type(), Principal: p.Principal()})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Binding < infos[j].Binding })
	return infos
}

// ManagedMessage says why a bound integration's credential field can't be set, for a field-level validation error. integration is its display name, such as "Google Workspace", and field the field to remove.
func ManagedMessage(binding string, p Profile, integration, field string) string {
	name := ""
	if p != nil {
		name = p.Name()
	}
	return fmt.Sprintf("%s credentials are managed in the server configuration (outbound_identity binding %s, profile %s), so they can't be set through the API, UI or GitOps. Remove %s.", integration, binding, name, field)
}
