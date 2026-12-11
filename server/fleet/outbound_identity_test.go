package fleet

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateGoogleWorkspaceIntegrationsServerManaged(t *testing.T) {
	// Only the domain is needed: no key, no impersonated user.
	intgs := []*GoogleWorkspaceIntegration{{Domain: " example.com ", ImpersonatedUserEmail: " admin@example.com "}}
	invalid := &InvalidArgumentError{}
	ValidateGoogleWorkspaceIntegrationsServerManaged(intgs, invalid)
	require.False(t, invalid.HasErrors(), invalid.Error())
	assert.Equal(t, "example.com", intgs[0].Domain)
	assert.Equal(t, "admin@example.com", intgs[0].ImpersonatedUserEmail)

	invalid = &InvalidArgumentError{}
	ValidateGoogleWorkspaceIntegrationsServerManaged([]*GoogleWorkspaceIntegration{{}}, invalid)
	require.True(t, invalid.HasErrors())
	assert.Contains(t, invalid.Error(), "integrations.google_workspace.domain")

	invalid = &InvalidArgumentError{}
	ValidateGoogleWorkspaceIntegrationsServerManaged([]*GoogleWorkspaceIntegration{{Domain: "a.com"}, {Domain: "b.com"}}, invalid)
	assert.Contains(t, invalid.Error(), "not yet supported")

	// Unbound, the same settings still need a key and an impersonated user, as before.
	invalid = &InvalidArgumentError{}
	ValidateGoogleWorkspaceIntegrations([]*GoogleWorkspaceIntegration{{Domain: "example.com"}}, invalid)
	var fields []string
	for _, e := range invalid.Errors {
		fields = append(fields, e.name)
	}
	assert.Contains(t, fields, "integrations.google_workspace.api_key_json.client_email")
	assert.Contains(t, fields, "integrations.google_workspace.impersonated_user_email")
}

func TestGoogleConditionalAccessIntegrationValidateServerManaged(t *testing.T) {
	g := &GoogleConditionalAccessIntegration{CustomerID: "C01234abc"}
	invalid := &InvalidArgumentError{}
	g.ValidateServerManaged(invalid)
	require.False(t, invalid.HasErrors(), invalid.Error())

	// The key isn't checked here (the service refuses it with its own message), but an admin email, if given, still has to be one.
	g = &GoogleConditionalAccessIntegration{CustomerID: "C01234abc", AdminEmail: "not an email", APIKeyJSON: `{"x":1}`}
	invalid = &InvalidArgumentError{}
	g.ValidateServerManaged(invalid)
	require.True(t, invalid.HasErrors())
	assert.Contains(t, invalid.Error(), "admin_email")
	assert.NotContains(t, invalid.Error(), "api_key_json")

	invalid = &InvalidArgumentError{}
	ValidateGoogleConditionalAccessIntegrationServerManaged(&GoogleConditionalAccessIntegration{CustomerID: "bad"}, invalid)
	assert.Contains(t, invalid.Error(), "integrations.google_conditional_access.customer_id")

	// Unbound, admin_email is required as before.
	invalid = &InvalidArgumentError{}
	(&GoogleConditionalAccessIntegration{CustomerID: "C01234abc"}).Validate(invalid)
	assert.Contains(t, invalid.Error(), "admin_email is required")
}

func TestIsGoogleWorkspaceConfiguredBound(t *testing.T) {
	// Bound to an outbound_identity profile, the domain is enough: the profile is the credential.
	intg := Integrations{GoogleWorkspace: []*GoogleWorkspaceIntegration{{Domain: "example.com"}}}
	assert.True(t, intg.IsGoogleWorkspaceConfigured(true))
	assert.False(t, intg.IsGoogleWorkspaceConfigured(false))
	assert.False(t, Integrations{GoogleWorkspace: []*GoogleWorkspaceIntegration{{}}}.IsGoogleWorkspaceConfigured(true))
	assert.False(t, Integrations{}.IsGoogleWorkspaceConfigured(true))
}
