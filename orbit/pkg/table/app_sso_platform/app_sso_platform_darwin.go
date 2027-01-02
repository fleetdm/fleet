//go:build darwin
// +build darwin

package app_sso_platform

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/fleetdm/fleet/v4/orbit/pkg/user"
	"github.com/osquery/osquery-go/plugin/table"
	"github.com/rs/zerolog/log"
)

var errMissingExtensionIdentifier = errors.New("app_sso_platform requires an extension_identifier, e.g. WHERE extension_identifier = 'com.okta.mobile.auth-service-extension'")

// Columns is the schema of the table.
func Columns() []table.ColumnDefinition {
	return []table.ColumnDefinition{
		// Extension identifier of the Platform SSO extension (e.g. "com.microsoft.CompanyPortalMac.ssoextension").
		// Required column, currently supports setting this once per query.
		table.TextColumn("extension_identifier"),
		// Realm of the user that logged via Platform SSO (e.g. "KERBEROS.MICROSOFTONLINE.COM").
		// Empty if the identity provider doesn't use Kerberos (e.g. Okta).
		// Optional constraint, currently supports setting this once per query.
		table.TextColumn("realm"),
		// Device ID extracted from "Device Configuration" -> "deviceSigningCertificate" -> Subject -> CommonName.
		table.TextColumn("device_id"),
		// User principal name of the user that logged in via Platform SSO.
		table.TextColumn("user_principal_name"),
		// Whether Platform SSO registration is completed. Extracted from "Device Configuration" -> "registrationCompleted" (0 = false, 1 = true).
		table.IntegerColumn("registration_completed"),
		// Login type extracted from "Device Configuration" -> "loginType" (e.g. "POLoginTypeUserSecureEnclaveKey (2)").
		table.TextColumn("login_type"),
	}
}

// Generate is called to return the results for the table at query time.
//
// Constraints for generating can be retrieved from the queryContext.
func Generate(ctx context.Context, queryContext table.QueryContext) ([]map[string]string, error) {
	extensionIdentifierConstraints, ok := queryContext.Constraints["extension_identifier"]
	if !ok || len(extensionIdentifierConstraints.Constraints) == 0 {
		return nil, errMissingExtensionIdentifier
	}

	var expectedExtensionIdentifiers []string
	for _, constraint := range extensionIdentifierConstraints.Constraints {
		if constraint.Operator != table.OperatorEquals {
			return nil, errors.New("only supported operator for 'extension_identifier' is '='")
		}
		if constraint.Expression == "" {
			continue
		}
		expectedExtensionIdentifiers = append(expectedExtensionIdentifiers, constraint.Expression)
	}
	if len(expectedExtensionIdentifiers) == 0 {
		return nil, errMissingExtensionIdentifier
	} else if len(expectedExtensionIdentifiers) > 1 {
		return nil, errors.New("only one extension_identifier can be set")
	}

	// realm is optional because only Kerberos-based setups have one.
	var expectedRealms []string
	for _, constraint := range queryContext.Constraints["realm"].Constraints {
		if constraint.Operator != table.OperatorEquals {
			return nil, errors.New("only supported operator for 'realm' is '='")
		}
		if constraint.Expression == "" {
			continue
		}
		expectedRealms = append(expectedRealms, constraint.Expression)
	}
	var expectedRealm string
	if len(expectedRealms) > 1 {
		return nil, errors.New("only one realm can be set")
	} else if len(expectedRealms) == 1 {
		expectedRealm = expectedRealms[0]
	}

	loggedInUser, err := user.UserLoggedInViaGui()
	if err != nil {
		return nil, fmt.Errorf("failed to check user logged in: %w", err)
	}
	if loggedInUser == nil || *loggedInUser == "" {
		// User is not logged in, nothing to do so we return no results.
		return nil, nil
	}

	output, err := executeAppSSOPlatform(*loggedInUser)
	if err != nil {
		return nil, fmt.Errorf("failed to execute app-sso platform: %w", err)
	}

	appSSOPlatform, err := parseAppSSOPlatformCommandOutput(output, expectedExtensionIdentifiers[0], expectedRealm)
	if err != nil {
		return nil, fmt.Errorf("failed to parse \"app-sso platform --state\" output: %w", err)
	}
	if appSSOPlatform == nil {
		// Device not registered, nothing to do so we return no results.
		return nil, nil
	}

	registrationCompleted := "0"
	if appSSOPlatform.registrationCompleted {
		registrationCompleted = "1"
	}

	return []map[string]string{{
		"extension_identifier":   appSSOPlatform.extensionIdentifier,
		"realm":                  appSSOPlatform.realm,
		"registration_completed": registrationCompleted,
		"device_id":              appSSOPlatform.deviceID,
		"user_principal_name":    appSSOPlatform.userPrincipalName,
		"login_type":             appSSOPlatform.loginType,
	}}, nil
}

func executeAppSSOPlatform(loggedInUser string) ([]byte, error) {
	uid_, err := exec.Command("id", "-u", loggedInUser).Output()
	if err != nil {
		return nil, fmt.Errorf("failed to execute id command: %w", err)
	}
	uid := strings.TrimSpace(string(uid_))
	if uid == "" {
		return nil, errors.New("failed to get uid")
	}
	cmd := exec.Command("launchctl", "asuser", uid,
		"sudo", "-iu", loggedInUser, "/usr/bin/app-sso", "platform", "--state",
	)
	return cmd.Output()
}

var (
	// deviceRe extracts JSON after "Device Configuration:" and before "Login Configuration:"
	deviceRe = regexp.MustCompile(`(?s)Device Configuration:\n\s(\{.*?\}|\(null\))\n\nLogin Configuration:`)
	// userRe extracts JSON after "User Configuration:" and before "SSO Tokens:" (or end of string)
	userRe = regexp.MustCompile(`(?s)User Configuration:\n\s(\{.*?\}|\(null\))\n\n`)
)

// extractJSONSections finds JSON blocks for "Device Configuration" and "User Configuration".
func extractJSONSections(s []byte) (deviceConfig string, userConfig string, err error) {
	deviceMatch := deviceRe.FindSubmatch(s)
	userMatch := userRe.FindSubmatch(s)

	if len(deviceMatch) < 2 {
		return "", "", errors.New("match for \"Device Configuration\" not found")
	}
	if len(userMatch) < 2 {
		return "", "", errors.New("match for \"User Configuration\" JSON not found")
	}

	return string(deviceMatch[1]), string(userMatch[1]), nil
}

type appSSOPlatformData struct {
	extensionIdentifier   string
	deviceID              string
	registrationCompleted bool
	loginType             string
	realm                 string
	userPrincipalName     string
}

// parseAppSSOPlatformCommandOutput parses the output of "app-sso platform --state".
// An empty expectedRealm matches any realm, including none.
func parseAppSSOPlatformCommandOutput(output []byte, expectedExtensionIdentifier string, expectedRealm string) (*appSSOPlatformData, error) {
	deviceConfigJSON, userConfigJSON, err := extractJSONSections(output)
	if err != nil {
		return nil, fmt.Errorf("could not extract JSON sections: %w", err)
	}
	if deviceConfigJSON == "(null)" {
		log.Debug().Msg("device not registered")
		return nil, nil
	}
	deviceConfig := struct {
		DeviceSigningCertificate string `json:"deviceSigningCertificate"`
		ExtensionIdentifier      string `json:"extensionIdentifier"`
		RegistrationCompleted    bool   `json:"registrationCompleted"`
		LoginType                string `json:"loginType"`
	}{}
	if err := json.Unmarshal([]byte(deviceConfigJSON), &deviceConfig); err != nil {
		return nil, fmt.Errorf("could not unmarshal \"Device Configuration\" JSON: %w", err)
	}
	if expectedExtensionIdentifier != deviceConfig.ExtensionIdentifier {
		log.Debug().Str("extensionIdentifier", deviceConfig.ExtensionIdentifier).Msg("device registered, but found unmatched extension")
		return nil, nil
	}
	var deviceID string
	if deviceConfig.DeviceSigningCertificate != "" {
		dsc, err := base64.RawURLEncoding.DecodeString(deviceConfig.DeviceSigningCertificate)
		if err != nil {
			return nil, fmt.Errorf("failed to decode \"deviceSigningCertificate\": %w", err)
		}
		deviceSigningCertificate, err := x509.ParseCertificate(dsc)
		if err != nil {
			return nil, fmt.Errorf("failed to parse \"deviceSigningCertificate\": %w", err)
		}
		deviceID = deviceSigningCertificate.Subject.CommonName
	}
	log.Debug().Str(
		"\"Device Configuration\"", deviceID,
	).Msg("found device ID")
	userConfig := struct {
		KerberosStatus []map[string]any `json:"kerberosStatus"`
	}{}
	if userConfigJSON == "(null)" {
		log.Debug().Msg("user not registered")
		return &appSSOPlatformData{
			extensionIdentifier:   deviceConfig.ExtensionIdentifier,
			deviceID:              deviceID,
			registrationCompleted: deviceConfig.RegistrationCompleted,
			loginType:             deviceConfig.LoginType,
			realm:                 expectedRealm,
			userPrincipalName:     "",
		}, nil
	}
	if err := json.Unmarshal([]byte(userConfigJSON), &userConfig); err != nil {
		return nil, fmt.Errorf("could not unmarshal \"User Configuration\" JSON: %w", err)
	}
	if len(userConfig.KerberosStatus) == 0 {
		if expectedRealm != "" {
			return nil, nil
		}
		return &appSSOPlatformData{
			extensionIdentifier:   deviceConfig.ExtensionIdentifier,
			deviceID:              deviceID,
			registrationCompleted: deviceConfig.RegistrationCompleted,
			loginType:             deviceConfig.LoginType,
		}, nil
	}
	realm_, ok := userConfig.KerberosStatus[0]["realm"]
	if !ok {
		return nil, errors.New("missing \"realm\" key in \"kerberosStatus\"")
	}
	realm, ok := realm_.(string)
	if !ok {
		return nil, fmt.Errorf("unexpected type for \"realm\" key in \"kerberosStatus\": %T", err)
	}
	upn_, ok := userConfig.KerberosStatus[0]["upn"]
	if !ok {
		return nil, errors.New("missing \"upn\" key in \"kerberosStatus\"")
	}
	upn, ok := upn_.(string)
	if !ok {
		return nil, fmt.Errorf("unexpected type for \"upn\" key in \"kerberosStatus\": %T", err)
	}
	if upn == "" {
		return nil, errors.New("empty \"upn\" key in \"kerberosStatus\"")
	}
	if expectedRealm != "" && expectedRealm != realm {
		log.Debug().Str("realm", realm).Msg("user registered, but found unmatched realm")
		return &appSSOPlatformData{
			extensionIdentifier:   deviceConfig.ExtensionIdentifier,
			deviceID:              deviceID,
			registrationCompleted: deviceConfig.RegistrationCompleted,
			loginType:             deviceConfig.LoginType,
			realm:                 expectedRealm,
			userPrincipalName:     "",
		}, nil
	}
	suffix := fmt.Sprintf("@%s", realm)
	upn = strings.TrimSuffix(upn, suffix)
	upn = strings.ReplaceAll(upn, "\\@", "@")
	log.Debug().Str(
		"extension_identifier", deviceConfig.ExtensionIdentifier,
	).Str(
		"device_id", deviceID,
	).Str(
		"realm", realm,
	).Str(
		"user_principal_name", upn,
	).Msg("device and user found")
	return &appSSOPlatformData{
		extensionIdentifier:   deviceConfig.ExtensionIdentifier,
		deviceID:              deviceID,
		registrationCompleted: deviceConfig.RegistrationCompleted,
		loginType:             deviceConfig.LoginType,
		realm:                 realm,
		userPrincipalName:     upn,
	}, nil
}
