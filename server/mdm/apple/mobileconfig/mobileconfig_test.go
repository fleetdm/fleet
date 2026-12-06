package mobileconfig

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"testing"
	"time"

	"github.com/micromdm/plist"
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

func testSignedMobileconfig(t *testing.T, payload []byte) Mobileconfig {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-signer"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	derCert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(derCert)
	require.NoError(t, err)

	sd, err := pkcs7.NewSignedData(payload)
	require.NoError(t, err)
	require.NoError(t, sd.AddSigner(cert, key, pkcs7.SignerInfoConfig{}))
	signed, err := sd.Finish()
	require.NoError(t, err)
	return Mobileconfig(signed)
}

func TestIsSignedProfileAndParseConfigProfile(t *testing.T) {
	const plistBody = `<plist version="1.0">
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

	const doctypeAndPlist = `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
` + plistBody
	const fullXML = `<?xml version="1.0" encoding="UTF-8"?>
` + doctypeAndPlist

	t.Run("unsigned valid profiles", func(t *testing.T) {
		cases := []struct {
			name string
			mc   Mobileconfig
		}{
			{name: "standard xml declaration", mc: Mobileconfig(fullXML)},
			{name: "without xml declaration starting with DOCTYPE", mc: Mobileconfig(doctypeAndPlist)},
			{name: "without xml declaration starting with plist", mc: Mobileconfig(plistBody)},
			{name: "without xml declaration starting with comment", mc: Mobileconfig("<!-- comment -->\n" + plistBody)},
			{name: "with UTF-8 BOM and xml declaration", mc: Mobileconfig(utf8BOM + fullXML)},
			{name: "with UTF-8 BOM and no xml declaration", mc: Mobileconfig(utf8BOM + doctypeAndPlist)},
			{name: "with UTF-8 BOM and leading whitespace", mc: Mobileconfig(utf8BOM + "\n  " + plistBody)},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				require.False(t, tc.mc.IsSignedProfile())
				parsed, err := tc.mc.ParseConfigProfile()
				require.NoError(t, err)
				require.Equal(t, "Test Profile", parsed.PayloadDisplayName)
				require.Equal(t, "com.example.profile", parsed.PayloadIdentifier)
				require.Equal(t, "Configuration", parsed.PayloadType)
				require.NoError(t, tc.mc.ScreenPayloads(false))
			})
		}
	})

	t.Run("signed profiles", func(t *testing.T) {
		signedDER := testSignedMobileconfig(t, []byte(fullXML))
		// Minimal BER indefinite-length ContentInfo with id-signedData OID (as produced by macOS security cms -S).
		signedBER := Mobileconfig([]byte{
			0x30, 0x80,
			0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02,
			0xA0, 0x80, 0x00, 0x00, 0x00, 0x00,
		})
		signedShortMin := Mobileconfig([]byte{
			0x30, 0x0B,
			0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02,
		})
		signedLong1Byte := Mobileconfig([]byte{
			0x30, 0x81, 0x80,
			0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02,
		})

		for _, tc := range []struct {
			name string
			mc   Mobileconfig
		}{
			{name: "DER PKCS7 SignedData", mc: signedDER},
			{name: "BER indefinite-length CMS SignedData", mc: signedBER},
			{name: "ASN1 short-form minimum valid length", mc: signedShortMin},
			{name: "ASN1 1-byte long-form length", mc: signedLong1Byte},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.True(t, tc.mc.IsSignedProfile())
				_, err := tc.mc.ParseConfigProfile()
				require.ErrorContains(t, err, "signed profiles are not supported")
			})
		}
	})

	t.Run("non-signed non-xml inputs are not misclassified as signed", func(t *testing.T) {
		// Valid Apple binary plist (bplist00) for {"PayloadContent":[],"PayloadDisplayName":"Unsigned","PayloadIdentifier":"com.example.bplist","PayloadType":"Configuration"}.
		bplistBytes := []byte{
			0x62, 0x70, 0x6c, 0x69, 0x73, 0x74, 0x30, 0x30, 0xd4, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
			0x08, 0x5e, 0x50, 0x61, 0x79, 0x6c, 0x6f, 0x61, 0x64, 0x43, 0x6f, 0x6e, 0x74, 0x65, 0x6e, 0x74,
			0x5f, 0x10, 0x12, 0x50, 0x61, 0x79, 0x6c, 0x6f, 0x61, 0x64, 0x44, 0x69, 0x73, 0x70, 0x6c, 0x61,
			0x79, 0x4e, 0x61, 0x6d, 0x65, 0x5f, 0x10, 0x11, 0x50, 0x61, 0x79, 0x6c, 0x6f, 0x61, 0x64, 0x49,
			0x64, 0x65, 0x6e, 0x74, 0x69, 0x66, 0x69, 0x65, 0x72, 0x5b, 0x50, 0x61, 0x79, 0x6c, 0x6f, 0x61,
			0x64, 0x54, 0x79, 0x70, 0x65, 0xa0, 0x58, 0x55, 0x6e, 0x73, 0x69, 0x67, 0x6e, 0x65, 0x64, 0x5f,
			0x10, 0x12, 0x63, 0x6f, 0x6d, 0x2e, 0x65, 0x78, 0x61, 0x6d, 0x70, 0x6c, 0x65, 0x2e, 0x62, 0x70,
			0x6c, 0x69, 0x73, 0x74, 0x5d, 0x43, 0x6f, 0x6e, 0x66, 0x69, 0x67, 0x75, 0x72, 0x61, 0x74, 0x69,
			0x6f, 0x6e, 0x08, 0x11, 0x20, 0x35, 0x49, 0x55, 0x56, 0x5f, 0x74, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x09, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x82,
		}
		// Prove the fixture is a valid binary plist that plist.Unmarshal accepts,
		// so the ParseConfigProfile failure below specifically verifies XML-only decoding.
		require.NoError(t, plist.Unmarshal(bplistBytes, &Parsed{}))

		cases := []struct {
			name string
			mc   Mobileconfig
		}{
			{name: "empty", mc: Mobileconfig("")},
			{name: "arbitrary binary", mc: Mobileconfig("\x00\x01\x02")},
			{name: "binary plist", mc: Mobileconfig(bplistBytes)},
			{name: "binary plist with UTF-8 BOM", mc: Mobileconfig(append([]byte(utf8BOM), bplistBytes...))},
			{name: "json", mc: Mobileconfig(`{"Type":"Configuration"}`)},
			{name: "fleet secret variable", mc: Mobileconfig("$FLEET_SECRET_PROFILE")},
			{name: "braced fleet secret variable", mc: Mobileconfig("${FLEET_SECRET_PROFILE}")},
			{name: "non-signed ASN1 sequence", mc: Mobileconfig([]byte{0x30, 0x03, 0x02, 0x01, 0x00})},
			{name: "truncated ASN1 length", mc: Mobileconfig([]byte{0x30, 0x82, 0x01})},
			{name: "ASN1 sequence too short for OID", mc: Mobileconfig([]byte{0x30, 0x05, 0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02})},
			{name: "ASN1 long-form length shorter than OID", mc: Mobileconfig([]byte{0x30, 0x81, 0x00, 0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02})},
			{name: "ASN1 long-form length exceeding 8 bytes", mc: Mobileconfig([]byte{0x30, 0x89, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02})},
			{name: "ASN1 reserved length 0xFF", mc: Mobileconfig([]byte{0x30, 0xFF, 0x06, 0x09, 0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x07, 0x02})},
			{name: "plain text starting with 0", mc: Mobileconfig("0123456789abcdef")},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				require.False(t, tc.mc.IsSignedProfile())
				_, err := tc.mc.ParseConfigProfile()
				require.Error(t, err)
				require.NotContains(t, err.Error(), "signed profiles are not supported")
			})
		}
	})
}
