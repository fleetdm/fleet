//go:build darwin
// +build darwin

package app_sso_platform

import (
	"context"
	_ "embed"
	"testing"

	"github.com/osquery/osquery-go/plugin/table"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata/app_sso_platform_state_sample1.txt
	sample1 string

	//go:embed testdata/app_sso_platform_state_sample2_user_null.txt
	sample2 string

	//go:embed testdata/app_sso_platform_state_empty.txt
	empty string

	//go:embed testdata/app_sso_platform_state_empty_kerberos_status.txt
	noKerberosStatus string

	//go:embed testdata/app_sso_platform_state_configured_not_registered.txt
	configuredNotRegistered string

	//go:embed testdata/app_sso_platform_state_okta.txt
	okta1 string
)

func TestParseAppSSOPlatformCommandOutput(t *testing.T) {
	// Match
	data, err := parseAppSSOPlatformCommandOutput([]byte(sample1), "com.microsoft.CompanyPortalMac.ssoextension", "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.NotNil(t, data)
	require.Equal(t, "34b1ba9a-3b2d-4c6c-ab4b-615f4b143eab", data.deviceID)
	require.Equal(t, "com.microsoft.CompanyPortalMac.ssoextension", data.extensionIdentifier)
	require.Equal(t, "KERBEROS.MICROSOFTONLINE.COM", data.realm)
	require.Equal(t, "foobar@contoso.onmicrosoft.com", data.userPrincipalName)
	require.True(t, data.registrationCompleted)
	require.Equal(t, "POLoginTypeUserSecureEnclaveKey (2)", data.loginType)

	// Platform SSO not set yet.
	data, err = parseAppSSOPlatformCommandOutput([]byte(empty), "com.microsoft.CompanyPortalMac.ssoextension", "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.Nil(t, data)

	// No kerberos status - this could happen if user removes the SSO account via Company portal
	data, err = parseAppSSOPlatformCommandOutput([]byte(noKerberosStatus), "com.microsoft.CompanyPortalMac.ssoextension", "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.Nil(t, data)

	// Platform SSO extension identifier does not match.
	data, err = parseAppSSOPlatformCommandOutput([]byte(sample1), "com.microsoft.Other.other", "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.Nil(t, data)

	// Platform SSO extension identifier matches, but user realm doesn't match.
	data, err = parseAppSSOPlatformCommandOutput([]byte(sample1), "com.microsoft.CompanyPortalMac.ssoextension", "FOOBAR.OTHER.COM")
	require.NoError(t, err)
	require.NotNil(t, data)
	require.Equal(t, "34b1ba9a-3b2d-4c6c-ab4b-615f4b143eab", data.deviceID)
	require.Equal(t, "com.microsoft.CompanyPortalMac.ssoextension", data.extensionIdentifier)
	require.Equal(t, "FOOBAR.OTHER.COM", data.realm)
	require.Equal(t, "", data.userPrincipalName)
	require.Equal(t, "POLoginTypeUserSecureEnclaveKey (2)", data.loginType)

	// None matches.
	data, err = parseAppSSOPlatformCommandOutput([]byte(sample1), "com.microsoft.Other.other", "FOOBAR.OTHER.COM")
	require.NoError(t, err)
	require.Nil(t, data)

	// Platform SSO is configured (device configuration present) but registration not completed and user configuration is null.
	// This can happen when the configuration profile is deployed but the user hasn't registered with SSO yet.
	data, err = parseAppSSOPlatformCommandOutput([]byte(configuredNotRegistered), "com.microsoft.CompanyPortalMac.ssoextension", "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.NotNil(t, data)
	require.Equal(t, "", data.deviceID)
	require.Equal(t, "com.microsoft.CompanyPortalMac.ssoextension", data.extensionIdentifier)
	require.Equal(t, "KERBEROS.MICROSOFTONLINE.COM", data.realm)
	require.Equal(t, "", data.userPrincipalName)
	require.False(t, data.registrationCompleted)
	require.Equal(t, "POLoginTypeUserSecureEnclaveKey (2)", data.loginType)

	// Platform SSO extension identifier matches, but user is not registered yet (null).
	// Can happen if Platform SSO configuration profile was deployed and this is a workstation with two users,
	// and one user registered but not the other one.
	data, err = parseAppSSOPlatformCommandOutput([]byte(sample2), "com.microsoft.CompanyPortalMac.ssoextension", "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.NotNil(t, data)
	require.Equal(t, "34b1ba9a-3b2d-4c6c-ab4b-615f4b143eab", data.deviceID)
	require.Equal(t, "com.microsoft.CompanyPortalMac.ssoextension", data.extensionIdentifier)
	require.Equal(t, "KERBEROS.MICROSOFTONLINE.COM", data.realm)
	require.Equal(t, "", data.userPrincipalName)
	require.Equal(t, "POLoginTypeUserSecureEnclaveKey (2)", data.loginType)
}

func TestParseAppSSOPlatformCommandOutputWithoutRealm(t *testing.T) {
	const entra = "com.microsoft.CompanyPortalMac.ssoextension"
	const okta = "com.okta.mobile.auth-service-extension"

	for _, tc := range []struct {
		name, output, extension string
		want                    *appSSOPlatformData
	}{
		{"okta", okta1, okta, &appSSOPlatformData{
			extensionIdentifier:   okta,
			registrationCompleted: true,
			loginType:             "POLoginTypePassword (1)",
		}},
		{"okta, other extension requested", okta1, entra, nil},
		{"entra reports its realm and UPN", sample1, entra, &appSSOPlatformData{
			extensionIdentifier:   entra,
			deviceID:              "34b1ba9a-3b2d-4c6c-ab4b-615f4b143eab",
			registrationCompleted: true,
			loginType:             "POLoginTypeUserSecureEnclaveKey (2)",
			realm:                 "KERBEROS.MICROSOFTONLINE.COM",
			userPrincipalName:     "foobar@contoso.onmicrosoft.com",
		}},
		{"configured, not registered", configuredNotRegistered, entra, &appSSOPlatformData{
			extensionIdentifier: entra,
			loginType:           "POLoginTypeUserSecureEnclaveKey (2)",
		}},
		{"not configured", empty, okta, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := parseAppSSOPlatformCommandOutput([]byte(tc.output), tc.extension, "")
			require.NoError(t, err)
			require.Equal(t, tc.want, data)
		})
	}

	// Asking for a realm still excludes hosts that don't have one.
	data, err := parseAppSSOPlatformCommandOutput([]byte(okta1), okta, "KERBEROS.MICROSOFTONLINE.COM")
	require.NoError(t, err)
	require.Nil(t, data)
}

func TestGenerateErrors(t *testing.T) {
	// Multiple extension_identifier values.
	_, err := Generate(context.Background(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"extension_identifier": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "extension_identifier_value1",
					},
					{
						Operator:   table.OperatorEquals,
						Expression: "extension_identifier_value2",
					},
				},
			},
			"realm": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "realm_value",
					},
				},
			},
		},
	})
	require.Error(t, err)

	// Multiple realm values.
	_, err = Generate(context.Background(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"extension_identifier": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "extension_identifier_value",
					},
				},
			},
			"realm": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "realm_value1",
					},
					{
						Operator:   table.OperatorEquals,
						Expression: "realm_value2",
					},
				},
			},
		},
	})
	require.Error(t, err)

	// Multiple extension_identifier value.
	_, err = Generate(context.Background(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"realm": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "realm_value",
					},
				},
			},
		},
	})
	require.Error(t, err)

	// Not using equality on extension_identifier.
	_, err = Generate(context.Background(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"extension_identifier": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorLike,
						Expression: "extension_identifier_value",
					},
				},
			},
			"realm": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "realm_value",
					},
				},
			},
		},
	})
	require.Error(t, err)

	// Not using equality on realm.
	_, err = Generate(context.Background(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"extension_identifier": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "extension_identifier_value",
					},
				},
			},
			"realm": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorLike,
						Expression: "realm_value",
					},
				},
			},
		},
	})
	require.Error(t, err)

	// Empty extension_identifier.
	_, err = Generate(context.Background(), table.QueryContext{
		Constraints: map[string]table.ConstraintList{
			"extension_identifier": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "",
					},
				},
			},
			"realm": {
				Constraints: []table.Constraint{
					{
						Operator:   table.OperatorEquals,
						Expression: "realm_value",
					},
				},
			},
		},
	})
	require.Error(t, err)
}
