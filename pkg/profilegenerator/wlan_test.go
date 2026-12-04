package profilegenerator

import (
	"encoding/hex"
	"regexp"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ported from fleetdm.com's profile-builders.test.js.

func wlan(t *testing.T, network wifiNetwork) string {
	t.Helper()
	xml, whyNot := buildWLANProfileXML(network)
	require.Empty(t, whyNot)
	return xml
}

func wlanWhyNot(network wifiNetwork) string {
	_, whyNot := buildWLANProfileXML(network)
	return whyNot
}

func eap(json string) *jsjson.Value {
	v := mustParseJSON(json)
	return &v
}

func element(xml, name string) string {
	match := regexp.MustCompile(`<` + name + `(?:\s[^>]*)?>([^<]*)</` + name + `>`).FindStringSubmatch(xml)
	if match == nil {
		return "<missing>"
	}
	return match[1]
}

func TestWLANPersonalNetworkInOrder(t *testing.T) {
	xml := wlan(t, wifiNetwork{SSID: "Café & <Guest>", Security: "WPA2Personal", Passphrase: "p&ss<word>", Hidden: true}) //nolint:gosec // A test passphrase.
	assert.Empty(t, whyNotWellFormed(xml))
	assert.True(t, appearsInOrder(xml, "<name>", "<SSIDConfig><SSID><hex>", "</hex><name>", "</SSID><nonBroadcast>true</nonBroadcast>", "<connectionType>ESS", "<connectionMode>manual", "<MSM><security><authEncryption>", "</authEncryption><sharedKey>"))
	assert.Equal(t, strings.ToUpper(hex.EncodeToString([]byte("Café & <Guest>"))), element(xml, "hex"))
	assert.Contains(t, xml, "<name>Café &amp; &lt;Guest&gt;</name>")
	assert.Contains(t, xml, "<keyMaterial>p&amp;ss&lt;word&gt;</keyMaterial>")
	assert.Equal(t, "WPA2PSK", element(xml, "authentication"))
	assert.Equal(t, "AES", element(xml, "encryption"))
}

func TestWLANWPA3Personal(t *testing.T) {
	assert.Equal(t, "WPA3SAE", element(wlan(t, wifiNetwork{SSID: "Home", Security: "WPA3Personal", Passphrase: "correct horse", ConnectAutomatically: true}), "authentication"))
	transition := wlan(t, wifiNetwork{SSID: "Home", Security: "WPA3PersonalTransition", Passphrase: "correct horse", ConnectAutomatically: true})
	assert.Contains(t, transition, `<useOneX>false</useOneX><transitionMode xmlns="http://www.microsoft.com/networking/WLAN/profile/v4">true</transitionMode></authEncryption>`)
}

func TestWLANOpenNetwork(t *testing.T) {
	xml := wlan(t, wifiNetwork{SSID: "Lobby", Security: "Open", ConnectAutomatically: true})
	assert.Equal(t, "open", element(xml, "authentication"))
	assert.Equal(t, "none", element(xml, "encryption"))
	assert.NotContains(t, xml, "<sharedKey>")
	assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Lobby", Security: "Open", Passphrase: "x"}), "An open network has no password")
}

func TestWLANPassphrases(t *testing.T) {
	assert.Equal(t, "passPhrase", element(wlan(t, wifiNetwork{SSID: "Home", Security: "WPA2Personal", Passphrase: strings.Repeat("a", 63)}), "keyType"))
	assert.Equal(t, "networkKey", element(wlan(t, wifiNetwork{SSID: "Home", Security: "WPA2Personal", Passphrase: strings.Repeat("ab", 32)}), "keyType"))
	for _, security := range []string{"WPA3Personal", "WPA3PersonalTransition"} {
		assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Home", Security: security, Passphrase: strings.Repeat("ab", 32)}), "A WPA3 Wi-Fi password must be 8 to 63", security)
	}
	for _, passphrase := range []string{"wifi", strings.Repeat("z", 64), "pässwört-123"} {
		assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Home", Security: "WPA2Personal", Passphrase: passphrase}), "8 to 63 printable ASCII characters", passphrase)
	}
}

func TestWLANPEAP(t *testing.T) {
	unpinned := wlan(t, wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise", EAP: eap(`{"method": "PEAP"}`)})
	assert.Empty(t, whyNotWellFormed(unpinned))
	assert.Equal(t, "false", element(unpinned, "DisableUserPromptForServerValidation"))
	assert.Equal(t, "true", element(unpinned, "PerformServerValidation"))
	assert.Equal(t, "false", element(unpinned, "AcceptServerName"))

	pinned := wlan(t, wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise", EAP: eap(`{"method": "peap-mschapv2", "serverNames": "r1.example.com, r2.example.com", "trustedRootCAThumbprints": "SHA1: 3B 1E FD 3A 66 EA 28 B1 66 97 39 47 03 A7 2C A3 40 A0 5B D5"}`)})
	assert.Equal(t, "true", element(pinned, "DisableUserPromptForServerValidation"))
	assert.Equal(t, "true", element(pinned, "AcceptServerName"))
	assert.Equal(t, "r1.example.com;r2.example.com", element(pinned, "ServerNames"))
	assert.Equal(t, "3b 1e fd 3a 66 ea 28 b1 66 97 39 47 03 a7 2c a3 40 a0 5b d5", element(pinned, "TrustedRootCA"))
	assert.True(t, appearsInOrder(pinned, "<authEncryption><authentication>WPA2</authentication><encryption>AES</encryption><useOneX>true</useOneX></authEncryption><OneX", "<EapMethod>", `<Type xmlns="http://www.microsoft.com/provisioning/EapCommon">25</Type>`, "<ServerValidation>", "<FastReconnect>", "<Type>26</Type>", "<PeapExtensions>"))
}

func TestWLANEAPTLS(t *testing.T) {
	unpinned := wlan(t, wifiNetwork{SSID: "Corp", Security: "WPA3Enterprise", EAP: eap(`{"method": "EAP-TLS"}`)})
	assert.Empty(t, whyNotWellFormed(unpinned))
	assert.Equal(t, "WPA3ENT", element(unpinned, "authentication"))
	assert.Equal(t, "true", element(unpinned, "PerformServerValidation"))
	assert.Equal(t, "false", element(unpinned, "AcceptServerName"))
	assert.Equal(t, "false", element(unpinned, "DisableUserPromptForServerValidation"))

	rootOnly := wlan(t, wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise", EAP: eap(`{"method": "TLS", "trustedRootCAThumbprints": ["3b1efd3a66ea28b16697394703a72ca340a05bd5"]}`)})
	assert.Equal(t, "true", element(rootOnly, "DisableUserPromptForServerValidation"))
	assert.Equal(t, "false", element(rootOnly, "AcceptServerName"))
	assert.Equal(t, "3b 1e fd 3a 66 ea 28 b1 66 97 39 47 03 a7 2c a3 40 a0 5b d5", element(rootOnly, "TrustedRootCA"))
}

func TestWLANWPA3Enterprise192(t *testing.T) {
	xml := wlan(t, wifiNetwork{SSID: "Corp", Security: "WPA3Enterprise192", EAP: eap(`{"method": "TLS"}`)})
	assert.Equal(t, "WPA3ENT192", element(xml, "authentication"))
	assert.Equal(t, "GCMP256", element(xml, "encryption"))
	assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Corp", Security: "WPA3Enterprise192", EAP: eap(`{"method": "PEAP"}`)}), "only supports EAP-TLS")
}

func TestWLANEAPTTLS(t *testing.T) {
	unpinned := wlan(t, wifiNetwork{SSID: "Campus", Security: "WPA2Enterprise", EAP: eap(`{"method": "TTLS"}`)})
	assert.Empty(t, whyNotWellFormed(unpinned))
	assert.Contains(t, unpinned, `<AuthorId xmlns="http://www.microsoft.com/provisioning/EapCommon">311</AuthorId>`)
	assert.Contains(t, unpinned, "<Phase2Authentication><MSCHAPv2Authentication>")
	assert.Equal(t, "false", element(unpinned, "DisablePrompt"))
	pinned := wlan(t, wifiNetwork{SSID: "Campus", Security: "WPA2Enterprise", EAP: eap(`{"method": "EAP-TTLS", "serverNames": ["radius.example.edu"], "trustedRootCAThumbprints": ["3b1efd3a66ea28b16697394703a72ca340a05bd5"]}`)})
	assert.Equal(t, "true", element(pinned, "DisablePrompt"))
	assert.Equal(t, "3b 1e fd 3a 66 ea 28 b1 66 97 39 47 03 a7 2c a3 40 a0 5b d5", element(pinned, "TrustedRootCAHash"))
}

func TestWLANUsesOnlyHTTPNamespaces(t *testing.T) {
	for _, method := range []string{"PEAP", "TLS", "TTLS"} {
		namespaces := regexp.MustCompile(`xmlns="[^"]+"`).FindAllString(wlan(t, wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise", EAP: eap(`{"method": "` + method + `"}`)}), -1)
		assert.Greater(t, len(namespaces), 3)
		for _, namespace := range namespaces {
			assert.True(t, strings.HasPrefix(namespace, `xmlns="http://www.microsoft.com/`), namespace)
		}
	}
}

func TestWLANRejectsBadThumbprintsAndMethods(t *testing.T) {
	assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise", EAP: eap(`{"method": "PEAP", "trustedRootCAThumbprints": ["a1b2"]}`)}), "is not a root CA thumbprint")
	assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise", EAP: eap(`{"method": "EAP-SIM"}`)}), "needs an EAP method of PEAP, TLS, TTLS, not SIM")
	assert.Contains(t, wlanWhyNot(wifiNetwork{SSID: "Corp", Security: "WPA2Enterprise"}), "not none")
}
