package profilegenerator

import (
	"cmp"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jstext"
)

// wifiNetwork is a Wi-Fi network a Windows profile adds, from the model's command.
type wifiNetwork struct {
	SSID       string
	Security   string
	Passphrase string
	// EAP is an enterprise network's EAP configuration: {method, serverNames?, trustedRootCAThumbprints?, authMode?}.
	EAP                  *jsjson.Value
	Hidden               bool
	ConnectAutomatically bool
}

type wlanAuthEncryption struct {
	authentication, encryption string
	useOneX, transitionMode    bool
}

var wlanAuthEncryptionBySecurity = map[string]wlanAuthEncryption{
	"Open":                   {authentication: "open", encryption: "none"},
	"WPA2Personal":           {authentication: "WPA2PSK", encryption: "AES"},
	"WPA3Personal":           {authentication: "WPA3SAE", encryption: "AES"},
	"WPA3PersonalTransition": {authentication: "WPA3SAE", encryption: "AES", transitionMode: true},
	"WPA2Enterprise":         {authentication: "WPA2", encryption: "AES", useOneX: true},
	"WPA3Enterprise":         {authentication: "WPA3ENT", encryption: "AES", useOneX: true},
	"WPA3Enterprise192":      {authentication: "WPA3ENT192", encryption: "GCMP256", useOneX: true},
}

// wlanSecurities is wlanAuthEncryptionBySecurity's keys in the order a validation error lists them.
var wlanSecurities = []string{"Open", "WPA2Personal", "WPA3Personal", "WPA3PersonalTransition", "WPA2Enterprise", "WPA3Enterprise", "WPA3Enterprise192"}

type wlanServerValidation struct {
	serverNames string
	thumbprints []string
}

// Server certificate validation stays on for every method.  Without server names or a root CA to trust, the user is
// asked to confirm the server instead, rather than validation being switched off.
var wlanEAPConfigBuildersByMethod = map[string]func(wlanServerValidation) string{
	// PEAP with EAP-MSCHAPv2 inside, from the WPA2-Enterprise with PEAP-MSCHAPv2 sample.
	"PEAP": func(validation wlanServerValidation) string {
		return eapHostConfig(25, 0, `<Eap xmlns="http://www.microsoft.com/provisioning/BaseEapConnectionPropertiesV1"><Type>25</Type>`+
			`<EapType xmlns="http://www.microsoft.com/provisioning/MsPeapConnectionPropertiesV1">`+
			fmt.Sprintf(`<ServerValidation><DisableUserPromptForServerValidation>%t</DisableUserPromptForServerValidation><ServerNames>%s</ServerNames>%s</ServerValidation>`, validation.hasAny(), escapeXML(validation.serverNames), validation.trustedRootCAElements("TrustedRootCA"))+
			`<FastReconnect>true</FastReconnect><InnerEapOptional>false</InnerEapOptional>`+
			mschapv2EAP+
			`<EnableQuarantineChecks>false</EnableQuarantineChecks><RequireCryptoBinding>false</RequireCryptoBinding>`+
			`<PeapExtensions><PerformServerValidation xmlns="http://www.microsoft.com/provisioning/MsPeapConnectionPropertiesV2">true</PerformServerValidation>`+
			fmt.Sprintf(`<AcceptServerName xmlns="http://www.microsoft.com/provisioning/MsPeapConnectionPropertiesV2">%t</AcceptServerName></PeapExtensions>`, validation.serverNames != "")+
			`</EapType></Eap>`)
	},
	// EAP-TLS with a certificate from the device's store, from the EAP configuration sample.
	"TLS": func(validation wlanServerValidation) string {
		return eapHostConfig(13, 0, `<Eap xmlns="http://www.microsoft.com/provisioning/BaseEapConnectionPropertiesV1"><Type>13</Type>`+
			`<EapType xmlns="http://www.microsoft.com/provisioning/EapTlsConnectionPropertiesV1">`+
			`<CredentialsSource><CertificateStore><SimpleCertSelection>true</SimpleCertSelection></CertificateStore></CredentialsSource>`+
			fmt.Sprintf(`<ServerValidation><DisableUserPromptForServerValidation>%t</DisableUserPromptForServerValidation><ServerNames>%s</ServerNames>%s</ServerValidation>`, validation.hasAny(), escapeXML(validation.serverNames), validation.trustedRootCAElements("TrustedRootCA"))+
			`<DifferentUsername>false</DifferentUsername>`+
			`<PerformServerValidation xmlns="http://www.microsoft.com/provisioning/EapTlsConnectionPropertiesV2">true</PerformServerValidation>`+
			fmt.Sprintf(`<AcceptServerName xmlns="http://www.microsoft.com/provisioning/EapTlsConnectionPropertiesV2">%t</AcceptServerName>`, validation.serverNames != "")+
			`</EapType></Eap>`)
	},
	// EAP-TTLS with MSCHAPv2 inside.  Microsoft's TTLS method is AuthorId 311, unlike its PEAP and TLS methods.
	"TTLS": func(validation wlanServerValidation) string {
		return eapHostConfig(21, 311, `<EapTtls xmlns="http://www.microsoft.com/provisioning/EapTtlsConnectionPropertiesV1">`+
			fmt.Sprintf(`<ServerValidation><ServerNames>%s</ServerNames>%s<DisablePrompt>%t</DisablePrompt></ServerValidation>`, escapeXML(validation.serverNames), validation.trustedRootCAElements("TrustedRootCAHash"), validation.hasAny())+
			`<Phase2Authentication><MSCHAPv2Authentication><UseWinlogonCredentials>false</UseWinlogonCredentials></MSCHAPv2Authentication></Phase2Authentication>`+
			`<Phase1Identity><IdentityPrivacy>false</IdentityPrivacy></Phase1Identity>`+
			`</EapTtls>`)
	},
}

// EAP-MSCHAPv2, prompting for credentials rather than reusing the Windows sign-in.
const mschapv2EAP = `<Eap xmlns="http://www.microsoft.com/provisioning/BaseEapConnectionPropertiesV1"><Type>26</Type>` +
	`<EapType xmlns="http://www.microsoft.com/provisioning/MsChapV2ConnectionPropertiesV1"><UseWinLogonCredentials>false</UseWinLogonCredentials></EapType>` +
	`</Eap>`

var (
	eapMethodPrefix   = regexp.MustCompile(`^EAP-`)
	eapMethodMSCHAPv2 = regexp.MustCompile(`[-/ ]?MSCHAPV2$`)
	wpa2NetworkKey    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	wlanPassphrase    = regexp.MustCompile(`^[\x20-\x7E]{8,63}$`)
	serverNameSplit   = regexp.MustCompile(`[` + jstext.Space + `,;]+`)
	thumbprintLabel   = regexp.MustCompile(`(?i)^sha-?1[` + jstext.Space + `]*[:=]?[` + jstext.Space + `]*`)
	thumbprintSpacers = regexp.MustCompile(`[` + jstext.Space + `:-]`)
	thumbprintDigits  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// buildWLANProfileXML writes the WLAN_profile document a Windows WiFi CSP WlanXml node takes, on one line, or says
// why it can't.
//
// WLAN_profile enforces element order and closed value lists, and an enterprise network's EAP configuration is most of
// the document, so it is written here rather than by the model.  PEAP and TLS follow Microsoft's published samples
// (https://learn.microsoft.com/en-us/windows/win32/nativewifi/wireless-profile-samples), whose namespaces read https://
// where Windows only accepts the http:// ones the schemas declare.  Microsoft publishes no TTLS sample, so TTLS follows
// its EapTtlsConnectionPropertiesV1 schema, except for TrustedRootCAHash, which is written the way GEANT's eduroam
// configuration tool writes it rather than as the schema's TrustedRootCAHashes.
func buildWLANProfileXML(network wifiNetwork) (xml, whyNot string) {
	authEncryption := wlanAuthEncryptionBySecurity[network.Security]
	isEnterprise := authEncryption.useOneX
	if network.Security == "Open" && network.Passphrase != "" {
		return "", "An open network has no password.  A network with one is WPA2 or WPA3 Personal."
	}

	// The method's usual spellings -- EAP-TLS, PEAP-MSCHAPv2 -- name the same three methods.
	var eapMethod string
	if network.EAP != nil {
		if method, ok := network.EAP.Get("method"); ok && isTruthy(method) {
			eapMethod = eapMethodMSCHAPv2.ReplaceAllString(eapMethodPrefix.ReplaceAllString(strings.ToUpper(jsjson.ToString(method)), ""), "")
		}
	}
	buildEAPConfig, knownMethod := wlanEAPConfigBuildersByMethod[eapMethod]
	if isEnterprise && !knownMethod {
		return "", fmt.Sprintf("An enterprise network needs an EAP method of PEAP, TLS, TTLS, not %s.", cmp.Or(eapMethod, "none"))
	}
	if network.Security == "WPA3Enterprise192" && eapMethod != "TLS" {
		return "", "WPA3-Enterprise 192-bit mode only supports EAP-TLS."
	}
	var validation wlanServerValidation
	if isEnterprise {
		if validation, whyNot = wlanServerValidationFrom(*network.EAP); whyNot != "" {
			return "", whyNot
		}
	}

	security := "<authEncryption>" +
		"<authentication>" + authEncryption.authentication + "</authentication>" +
		"<encryption>" + authEncryption.encryption + "</encryption>" +
		fmt.Sprintf("<useOneX>%t</useOneX>", isEnterprise)
	if authEncryption.transitionMode {
		security += `<transitionMode xmlns="http://www.microsoft.com/networking/WLAN/profile/v4">true</transitionMode>`
	}
	security += "</authEncryption>"
	if !isEnterprise && network.Passphrase != "" {
		// Windows refuses to install a profile whose key is anything other than a passphrase of 8 to 63 printable
		// ASCII characters, or, for WPA2 only, a 64-digit hex key: WPA3's SAE authenticates with a passphrase.
		var keyType string
		switch {
		case network.Security == "WPA2Personal" && wpa2NetworkKey.MatchString(network.Passphrase):
			keyType = "networkKey"
		case wlanPassphrase.MatchString(network.Passphrase):
			keyType = "passPhrase"
		case network.Security == "WPA2Personal":
			return "", "A Wi-Fi password must be 8 to 63 printable ASCII characters, or a 64-digit hex key."
		default:
			return "", "A WPA3 Wi-Fi password must be 8 to 63 printable ASCII characters."
		}
		security += "<sharedKey><keyType>" + keyType + "</keyType><protected>false</protected><keyMaterial>" + escapeXML(network.Passphrase) + "</keyMaterial></sharedKey>"
	}
	if isEnterprise {
		authMode := "machineOrUser"
		if mode, ok := network.EAP.Get("authMode"); ok && mode.Kind == jsjson.String && slices.Contains([]string{"machineOrUser", "machine", "user", "guest"}, mode.String) {
			authMode = mode.String
		}
		security += `<OneX xmlns="http://www.microsoft.com/networking/OneX/v1">` +
			"<authMode>" + authMode + "</authMode>" +
			"<EAPConfig>" + buildEAPConfig(validation) + "</EAPConfig>" +
			"</OneX>"
	}

	nonBroadcast := ""
	if network.Hidden {
		nonBroadcast = "<nonBroadcast>true</nonBroadcast>"
	}
	connectionMode := "manual"
	if network.ConnectAutomatically {
		connectionMode = "auto"
	}
	return `<?xml version="1.0"?>` +
		`<WLANProfile xmlns="http://www.microsoft.com/networking/WLAN/profile/v1">` +
		"<name>" + escapeXML(network.SSID) + "</name>" +
		"<SSIDConfig><SSID><hex>" + strings.ToUpper(hex.EncodeToString([]byte(network.SSID))) + "</hex><name>" + escapeXML(network.SSID) + "</name></SSID>" + nonBroadcast + "</SSIDConfig>" +
		"<connectionType>ESS</connectionType>" +
		"<connectionMode>" + connectionMode + "</connectionMode>" +
		"<MSM><security>" + security + "</security></MSM>" +
		"</WLANProfile>", ""
}

func eapHostConfig(eapType, authorID int, configXML string) string {
	eapCommon := func(name string, value int) string {
		return fmt.Sprintf(`<%s xmlns="http://www.microsoft.com/provisioning/EapCommon">%d</%s>`, name, value, name)
	}
	return `<EapHostConfig xmlns="http://www.microsoft.com/provisioning/EapHostConfig">` +
		"<EapMethod>" + eapCommon("Type", eapType) + eapCommon("VendorId", 0) + eapCommon("VendorType", 0) + eapCommon("AuthorId", authorID) + "</EapMethod>" +
		`<Config xmlns="http://www.microsoft.com/provisioning/EapHostConfig">` + configXML + "</Config>" +
		"</EapHostConfig>"
}

// wlanServerValidationFrom is the RADIUS servers and root CAs an enterprise network trusts.  serverNames and
// trustedRootCAThumbprints are each a list, or a string holding one entry.
//
// Windows separates server names with semicolons, and a thumbprint is the 40 hex digits of a certificate's SHA-1
// hash, which admins often paste with a "SHA1" label or separators.
func wlanServerValidationFrom(eap jsjson.Value) (validation wlanServerValidation, whyNot string) {
	asList := func(key string) []string {
		value, _ := eap.Get(key)
		entries := []jsjson.Value{value}
		if value.Kind == jsjson.Array {
			entries = value.Items
		}
		var list []string
		for _, entry := range entries {
			if entry.Kind == jsjson.String && jstext.Trim(entry.String) != "" {
				list = append(list, entry.String)
			}
		}
		return list
	}
	var serverNames []string
	for _, name := range serverNameSplit.Split(strings.Join(asList("serverNames"), " "), -1) {
		if name != "" {
			serverNames = append(serverNames, name)
		}
	}
	validation.serverNames = strings.Join(serverNames, ";")
	for _, thumbprint := range asList("trustedRootCAThumbprints") {
		digits := strings.ToLower(thumbprintSpacers.ReplaceAllString(thumbprintLabel.ReplaceAllString(jstext.Trim(thumbprint), ""), ""))
		if !thumbprintDigits.MatchString(digits) {
			return wlanServerValidation{}, jsjson.Quote(thumbprint) + " is not a root CA thumbprint, which is the 40 hex digits of the certificate's SHA-1 hash."
		}
		validation.thumbprints = append(validation.thumbprints, digits)
	}
	return validation, ""
}

// hasAny is whether the network says which RADIUS servers or root CAs to trust, so the user need not confirm the
// server.
func (v wlanServerValidation) hasAny() bool {
	return v.serverNames != "" || len(v.thumbprints) > 0
}

// trustedRootCAElements is one element per trusted root CA, its thumbprint written as Windows exports it: hex bytes
// separated by spaces.
func (v wlanServerValidation) trustedRootCAElements(elementName string) string {
	var b strings.Builder
	for _, thumbprint := range v.thumbprints {
		pairs := make([]string, 0, len(thumbprint)/2)
		for i := 0; i < len(thumbprint); i += 2 {
			pairs = append(pairs, thumbprint[i:i+2])
		}
		fmt.Fprintf(&b, "<%s>%s</%s>", elementName, strings.Join(pairs, " "), elementName)
	}
	return b.String()
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// escapeXML is text, safe inside an XML element.
func escapeXML(text string) string { return xmlEscaper.Replace(text) }

// isTruthy is whether a JSON value is truthy in JavaScript.
func isTruthy(v jsjson.Value) bool {
	switch v.Kind {
	case jsjson.Null:
		return false
	case jsjson.Bool:
		return v.Bool
	case jsjson.Number:
		return v.Number != 0
	case jsjson.String:
		return v.String != ""
	}
	return true
}
