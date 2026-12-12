package mobileconfig

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/scep/depot"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/require"
)

func TestXMLEscapeString(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		// characters that should be escaped
		{"hello & world", "hello &amp; world"},
		{"this is a <test>", "this is a &lt;test&gt;"},
		{"\"quotes\" and 'single quotes'", "&#34;quotes&#34; and &#39;single quotes&#39;"},
		{"special chars: \t\n\r", "special chars: &#x9;&#xA;&#xD;"},
		// no special characters
		{"plain string", "plain string"},
		// string that already contains escaped characters
		{"already &lt;escaped&gt;", "already &amp;lt;escaped&amp;gt;"},
		// empty string
		{"", ""},
		// multiple special characters
		{"A&B<C>D\"'E\tF\nG\r", "A&amp;B&lt;C&gt;D&#34;&#39;E&#x9;F&#xA;G&#xD;"},
		// runes outside the XML character range
		{"abc\x01def", "abc�def"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			out, err := XMLEscapeString(tt.input)
			require.NoError(t, err)
			require.Equal(t, tt.expected, out)
		})
	}
}

func TestHasPayloadType(t *testing.T) {
	build := func(payloadType string) Mobileconfig {
		return Mobileconfig(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>` + payloadType + `</string>
			<key>PayloadIdentifier</key>
			<string>com.example.profile.cert</string>
			<key>PayloadDisplayName</key>
			<string>Test Cert</string>
			<key>PayloadUUID</key>
			<string>00000000-0000-0000-0000-000000000001</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
		</dict>
	</array>
	<key>PayloadDisplayName</key>
	<string>Test Profile</string>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>00000000-0000-0000-0000-000000000002</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>`)
	}

	t.Run("ACME profile reports ACME payload", func(t *testing.T) {
		got, err := build(ACMEPayloadType).HasPayloadType(ACMEPayloadType)
		require.NoError(t, err)
		require.True(t, got)
	})

	t.Run("SCEP profile does not report ACME payload", func(t *testing.T) {
		got, err := build(SCEPPayloadType).HasPayloadType(ACMEPayloadType)
		require.NoError(t, err)
		require.False(t, got)
	})

	t.Run("SCEP profile reports SCEP payload", func(t *testing.T) {
		got, err := build(SCEPPayloadType).HasPayloadType(SCEPPayloadType)
		require.NoError(t, err)
		require.True(t, got)
	})
}

func oid(t *testing.T, id asn1.ObjectIdentifier) []byte {
	b, err := asn1.Marshal(id)
	require.NoError(t, err)
	return b
}

func TestIsSignedProfile(t *testing.T) {
	const profile = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array/>
	<key>PayloadDisplayName</key>
	<string>Test Profile</string>
	<key>PayloadIdentifier</key>
	<string>com.example.profile</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>00000000-0000-0000-0000-000000000002</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>`
	withoutDeclaration := profile[len(`<?xml version="1.0" encoding="UTF-8"?>`)+1:]

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	crtBytes, err := depot.NewCACert().SelfSign(rand.Reader, key.Public(), key)
	require.NoError(t, err)
	crt, err := x509.ParseCertificate(crtBytes)
	require.NoError(t, err)
	signedData, err := pkcs7.NewSignedData([]byte(profile))
	require.NoError(t, err)
	require.NoError(t, signedData.AddSigner(crt, key, pkcs7.SignerInfoConfig{}))
	signed, err := signedData.Finish()
	require.NoError(t, err)

	tests := []struct {
		name           string
		mc             Mobileconfig
		signed         bool
		hasDeclaration bool
	}{
		{"signed", signed, true, false},
		{"signed with an indefinite length", append([]byte{0x30, 0x80}, append(oid(t, pkcs7.OIDSignedData), 0xA0, 0x80)...), true, false},
		{"signed with a three byte length", append([]byte{0x30, 0x83, 0x00, 0x01, 0x00}, append(oid(t, pkcs7.OIDSignedData), 0xA0, 0x80)...), true, false},
		{"truncated length", []byte{0x30, 0x82}, false, false},
		{"enveloped", append([]byte{0x30, 0x80}, append(oid(t, pkcs7.OIDEnvelopedData), 0xA0, 0x80)...), false, false},
		{"with declaration", Mobileconfig(profile), false, true},
		{"surrounding whitespace", Mobileconfig("\n  " + profile), false, true},
		{"without declaration", Mobileconfig(withoutDeclaration), false, false},
		{"byte order mark", Mobileconfig("\xEF\xBB\xBF" + profile), false, false},
		{"only a secret variable", Mobileconfig("$FLEET_SECRET_PROFILE"), false, true},
		{"only a secret variable in braces", Mobileconfig("${FLEET_SECRET_PROFILE}"), false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.signed, tt.mc.IsSignedProfile())
			require.Equal(t, tt.hasDeclaration, tt.mc.HasXMLDeclaration())
		})
	}

	// An unsigned profile without a declaration is rejected with its own message, not the signed one.
	for _, mc := range []Mobileconfig{Mobileconfig(withoutDeclaration), Mobileconfig("\xEF\xBB\xBF" + profile)} {
		_, err := mc.ParseConfigProfile()
		require.EqualError(t, err, NoXMLDeclarationErrMsg)
		_, err = mc.payloadSummary()
		require.EqualError(t, err, NoXMLDeclarationErrMsg)
	}
	_, err = Mobileconfig(signed).ParseConfigProfile()
	require.EqualError(t, err, "signed profiles are not supported")
	_, err = Mobileconfig(signed).payloadSummary()
	require.EqualError(t, err, "signed profiles are not supported")
}
