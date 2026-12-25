package mdm

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"io"
	"math/big"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/tokenpki"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/require"
	"github.com/tj/assert"
)

func TestDecodeCMS(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		out    []byte
		outErr string
	}{
		{
			"valid, decodable message",
			"MIAGCSqGSIb3DQEHA6CAMIACAQAxggFQMIIBTAIBADA0MC8xCTAHBgNVBAYTADEQMA4GA1UEChMHc2NlcC1jYTEQMA4GA1UECxMHU0NFUCBDQQIBATANBgkqhkiG9w0BAQEFAASCAQBusyskXHF7kvWwwBs44zMvQfbtoBOMtESu7Wb2kFlSLOWFJjeb5wMUtmP6OUEYiNC5qP5Ig7m2KHRBtmdG/bUNH+UZQrn84PCIImwNeXl7o0NE5qxQda+R/n4gxCAc5XzjYPCfYVQsFiC2qVps5QPyNlXLoR7hnEm0nSgVeDYW6qg0vg5mZYRZZ01RE2T8HYEUWgjIRiVPbDkj/sGRASsFGuRlCiMx0fdkfH+fB4ir9VvUpW38GjFVkvnGoIflperEaKk6uOfQIzwFpV9kn+xVFxWSq6jNp99ASne40mHIvUH8D/7a7qpfCFWF9RXkY4A/vUU8cQtqUryvqReaWKHHMIAGCSqGSIb3DQEHATAUBggqhkiG9w0DBwQIjCknWIVENfWggAQYGVn0ydCHbO/umUeDFBbz620zBAHJ3yUcBAhglCmprZMW8gAAAAAAAAAAAAA=",
			[]byte("5ADZ-HTZ8-LJJ4-B2F8-JWH3-YPBT"),
			"",
		},
		{
			"valid message encrypted using a different cert",
			"MIAGCSqGSIb3DQEHA6CAMIACAQAxggFtMIIBaQIBADBRMEgxHzAdBgNVBAMMFkZpbGVWYXVsdCBSZWNvdmVyeSBLZXkxJTAjBgNVBA0MHFJvYmVydG9zLU1hY0Jvb2stUHJvLTIubG9jYWwCBQCovxm3MA0GCSqGSIb3DQEBAQUABIIBAHiz8IGpXp+vqfTes7ejbvS11XpnaHCxDeaMYjmEJgZKtwdQhOJZy9clsypwqFv6h/Cva3/SuOEcwBoS2N/YY766jDP8nU4OcUaZWqEcMhRsSs1mil4T+rTnUfQEUKU9xW1j/iFq3xVWDTaBY+5cBgwUmdZb8XoWhXUVoF73OD0NpitnXxsxHokXv+UZzPoydlsCzhfAngl11hELAuFe6/mfq801E1hT+zvzDEDvfwSBMDC14OGDoFORVe/HCBS3NFGpVV+IrqpIpT1wbNx2dazmngduviErpXTgZG2vrCMQN1rN0OeLRtOMcjE6rer+ruuc5hfvTGMwWOgteqd2YQUwgAYJKoZIhvcNAQcBMBQGCCqGSIb3DQMHBAhwRO3eyigWMaCABBhy88Lm9qisQ9sOaf8u8GSzoWFdw2LkjRMECAKJG0H5K6iTAAAAAAAAAAAAAA==",
			nil,
			"pkcs7: no enveloped recipient for provided certificate",
		},
		{
			"invalid message",
			"invalid",
			nil,
			"illegal base64 data at input byte 4",
		},
		{
			"empty message",
			"",
			nil,
			"pkcs7: input data is empty",
		},
	}

	cert, err := tls.X509KeyPair(testSCEPCert, testSCEPKey)
	require.NoError(t, err)
	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key, err := DecryptBase64CMS(c.in, parsed, cert.PrivateKey)
			require.EqualValues(t, c.out, key)
			if c.outErr != "" {
				require.EqualError(t, err, c.outErr)
			}
		})
	}
}

var (
	testSCEPCert = []byte(`-----BEGIN CERTIFICATE-----
MIIDGzCCAgOgAwIBAgIBATANBgkqhkiG9w0BAQsFADAvMQkwBwYD
VQQGEwAxEDAOBgNVBAoTB3NjZXAtY2ExEDAOBgNVBAsTB1NDRVAg
Q0EwHhcNMjIxMjIyMTM0NDMzWhcNMzIxMjIyMTM0NDMzWjAvMQkw
BwYDVQQGEwAxEDAOBgNVBAoTB3NjZXAtY2ExEDAOBgNVBAsTB1ND
RVAgQ0EwggEiMA0GCSqGSIb3DQEBAQUAA4IBDwAwggEKAoIBAQDV
u9YVfl7gu0UgUkOJoES/XrN0WZdIjgvS2upKfvP4LSJOq1Mnp3bH
wWOA2NkHem/kjOVeotOk1aEYIzxbic6VlvNOz9huOhbJyoV4TO5v
tp/GFFcJ4IXh+f1Q4vm/NeH/XxEWn9S20B9OkSMOUievYsAu6iSi
oWaa74q1mnfpzM29p3dNM82mCKutYdkW0EusixU/CQxcVhdcxC+R
RyM4jzBFIipa7H20UtqdkZ03/9BoowJb/h/r4X7TN4tKg2vcwpZK
uJo7VcTBNPxhBowzg3JUmzjCnxPbuU/Ow5kPGOLJtbf4766ToNTM
/J63i3UPshKUBqAE8mIZO3qb7s25AgMBAAGjQjBAMA4GA1UdDwEB
/wQEAwIBBjAPBgNVHRMBAf8EBTADAQH/MB0GA1UdDgQWBBTxPEY4
WvsLCt+HDQfnEPOKrHu0gTANBgkqhkiG9w0BAQsFAAOCAQEAGNf5
R60vRxIfvSOUyV3X7lUk+fVvi1CKC43DsP5OsQ6g5YVGcVXN40U4
2o7JUeb9K1jvqnzWB/3k+lSCkEb0a5KabjZE5Vpdt9xctmgrfNnQ
PBCfDdyb0Upjm61CJeB2SW9+ibT2L+OtL/nZjjlugL7ir9ramQBh
0IY6oB9Yc3TyZyPjnXwbi0jv5cildzIYaYPvPkPPTjezOUqUDgUH
JtdWRBQeJ/6WxAAm9il0KVXOsRPgAsdiDJTF6FdW4lsY8V/R6y0H
hTN1ZSyqklKAuvEZZznfmJsrNYRII2Fv2zOk0Uv/+E+EKTOHbgcC
PQAARDBzDlWvlMGWcbdrdypdeA==
-----END CERTIFICATE-----
`)

	testSCEPKey = []byte(testingKey(`-----BEGIN RSA TESTING KEY-----
MIIEowIBAAKCAQEA1bvWFX5e4LtFIFJDiaBEv16zdFmXSI4L0trqSn7z+C0iTqtT
J6d2x8FjgNjZB3pv5IzlXqLTpNWhGCM8W4nOlZbzTs/YbjoWycqFeEzub7afxhRX
CeCF4fn9UOL5vzXh/18RFp/UttAfTpEjDlInr2LALuokoqFmmu+KtZp36czNvad3
TTPNpgirrWHZFtBLrIsVPwkMXFYXXMQvkUcjOI8wRSIqWux9tFLanZGdN//QaKMC
W/4f6+F+0zeLSoNr3MKWSriaO1XEwTT8YQaMM4NyVJs4wp8T27lPzsOZDxjiybW3
+O+uk6DUzPyet4t1D7ISlAagBPJiGTt6m+7NuQIDAQABAoIBAE6LXL1BV3SW3Wxn
TtKAx0Lcdm5HjkTnjojKUldWGCoXzAfFBiYIcKov83UiO394Cy6eaJxCkix9JVpN
eJzbI8PtWTSZRRwc1MsLVclD3EvJfSW5y9KhZBILYIAdKVKPZqIGOa1qxyz3hsnE
pHFa16KoU5/qA9SQI7jEVuEuBusv4D/dRlEWvva7QOhnLrBPrSnTSZ5LxCFKRviS
XrEQ9AuRJeXCKx4WzXd4IZPpgldYHMJSSGMr0TeVcURbsfveI2IWvOLag0ofTHhx
tolBT2sKzInItLTwt/irZEp5lV08mMGxHuxoCdzhxjFQP8eGOZzPW65c6/D9hEXd
DzWnjdECgYEA9QtTQosOTtAyU1i4Fm76ltT6nywHy23KAMhBaoKgTMccNtjaOCg/
5FCCRD+qoo7TF4jdliP2NrMIbAIhr4jEfHSMKaD/rae1xqInseDCrGi9gzvm8UxG
84VG30Id8s70ZQWZjR/PFFDeNZjNhlk8COO0XoLaqJSZr+A30aSyeUsCgYEA30ok
3EvO1+/gjZv28J9vApdbiEwtO9xoteghElFzdtuEuzA+wL83w8xvKvdb4Rk5xigE
6mV69dBPj8zSyGp0lFTYLFvry5N4S8L6QPzt2nk+Lc3cDKSA5CkAkQ5Dmt5JwhxF
qIPDNZGXmoldIWJ0p/ZSu98/1yXBMQ9gCje/losCgYBwuk4KLbheT27nYsgFIfbL
zpyg/vty/UXRiE53tjISQALdxHLXJMUHvnW++d8Au12m1QLDIDYTQdddALoIa42g
h2k3eWZFuAJqp4xFS1WjROfx6Gu8k8+MFcLd0CfA3K4XjzTtdDWqbe1bkLjz1jdF
C6OdWutGZF4zR53GJtMn8wKBgCfA95cRGB5x4rTTk797YzQ+5lj51wPVVf8s+NZe
EgSTSKpbCJEgejkt6IzpxT3qU9LnxRhGQQIKuF+Nw+lSqrbN9D7RjsWL19sFN7Di
VyaSd3OINyk5EImOkz9AHuEvukoI5o3+B38+EJO+6QnMkaBlxo0UTjVrz12As0Se
cEnJAoGBAOUXjez9oUSzLzqG/WJFrIfHyjDA1vBS1j39XuhDuJGqMdNLlCE8Yr7h
d3gpZeuV3ZC33QAuwAXfRBNnKIDtDGpcrozM1NndcBVDs9GYvobaTiUaODGjsH44
oHwpyQbv9Qs+3bjPOQ7DkwekT+w1cptEKudBCC3WQKui1P0NNL0R
-----END RSA PRIVATE KEY-----
`))
)

// prevent static analysis tools from raising issues due to detection of private key
// in code.
func testingKey(s string) string { return strings.ReplaceAll(s, "TESTING KEY", "PRIVATE KEY") }

func TestGetRawProfilePlatform(t *testing.T) {
	testCases := []struct {
		name     string
		input    []byte
		expected string
	}{
		{
			name:     "Darwin case sensitive",
			input:    []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>"),
			expected: "darwin",
		},
		{
			name:     "Darwin case insensitive",
			input:    []byte("<?XML version=\"1.0\" encoding=\"UTF-8\"?>"),
			expected: "darwin",
		},
		{
			name:     "Windows case sensitive",
			input:    []byte("<Replace this=\"that\">"),
			expected: "windows",
		},
		{
			name:     "Windows case insensitive",
			input:    []byte("<REPLACE this=\"that\">"),
			expected: "windows",
		},
		{
			name:     "Windows case insensitive add ",
			input:    []byte("<ADD this=\"that\">"),
			expected: "windows",
		},
		{
			name:     "Windows case sensitive add",
			input:    []byte("<Add this=\"that\">"),
			expected: "windows",
		},
		{
			name:     "Windows xml with comment",
			input:    []byte("<!-- this is a comment -->"),
			expected: "windows",
		},
		{
			name:     "Whitespace before prefix",
			input:    []byte("   <?xml version=\"1.0\"?>"),
			expected: "darwin",
		},
		{
			name:     "Non-matching prefix",
			input:    []byte("<nonmatching>"),
			expected: "",
		},
		{
			name:     "Empty input",
			input:    []byte(""),
			expected: "",
		},
		{
			name:     "Only whitespaces",
			input:    []byte("   "),
			expected: "",
		},
		{
			name:     "Partial match",
			input:    []byte("<?x"),
			expected: "",
		},
		{
			name:     "DDM JSON",
			input:    []byte(`{"Type": "bar", "Payload": "test"}`),
			expected: "darwin",
		},
		{
			name:     "DDM JSON with whitespace",
			input:    []byte(`     {"Type": "bar", "Payload": "test"}`),
			expected: "darwin",
		},
		{
			name:     "Android JSON",
			input:    []byte(`{"foo": "bar"}`),
			expected: "android",
		},
		{
			name:     "Android JSON with whitespace",
			input:    []byte(`     {"foo": "bar"}`),
			expected: "android",
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			got := GetRawProfilePlatform(tt.input)
			require.Equal(t, tt.expected, got)
		})
	}
}

func TestGuessProfileExtension(t *testing.T) {
	testCases := []struct {
		name     string
		profile  []byte
		expected string
	}{
		{
			name:     "XML with <?xml prefix",
			profile:  []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>"),
			expected: "xml",
		},
		{
			name:     "XML with <replace prefix",
			profile:  []byte("<replace value=\"something\"/>"),
			expected: "xml",
		},
		{
			name:     "XML with <add prefix",
			profile:  []byte("<add key=\"somekey\" value=\"somevalue\"/>"),
			expected: "xml",
		},
		{
			name:     "JSON with { prefix",
			profile:  []byte("{ \"key\": \"value\" }"),
			expected: "json",
		},
		{
			name:     "Empty string",
			profile:  []byte(""),
			expected: "",
		},
		{
			name:     "Text with no recognizable prefix",
			profile:  []byte("This is just some text."),
			expected: "",
		},
		{
			name:     "XML with spaces before prefix",
			profile:  []byte("   <?xml version=\"1.0\" encoding=\"UTF-8\"?>"),
			expected: "xml",
		},
		{
			name:     "JSON with spaces before prefix",
			profile:  []byte("   { \"key\": \"value\" }"),
			expected: "json",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := GuessProfileExtension(tc.profile)
			require.Equal(t, tc.expected, result, "Expected result does not match actual result")
		})
	}
}

func TestDetermineJSONConfigType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		profileJSON string
		wantApple   bool
		wantAndroid bool
		wantErr     bool
		errContains string
	}{
		{
			name: "Valid Apple declaration",
			// Adding a bunch of nonsense keys because this function should return the right thing
			// even in the presence of various value types and keys it does not know about
			profileJSON: `{ "Type": "com.apple.configuration.passcode.settings", "Identifier": "com.fleetdm.config.passcode.settings", "Payload": { "RequireAlphanumericPasscode": true, "MinimumLength": 10, "MinimumComplexCharacters": 1, "MaximumFailedAttempts": 11, "MaximumGracePeriodInMinutes": 1, "MaximumInactivityInMinutes": 15 }, "AnotherKey": null, "ANumericKey": 1, "ADecimalKey": 1.23, "AList": ["1", "2"] }`,
			wantApple:   true,
		},
		{
			name: "Valid Android configuration profile",
			// Similarly adding a bunch of nonsense here to make sure various value types don't
			// somehow trip up the sniffing logic
			profileJSON: `{"name": "jordan was here", "modifyAccountsDisabled": true, "maximumTimeToLock": "1234567", "something": {"else": true}, "anotherThing": null, "numeric": 12345, "decimal": 1.23, "aList": ["1", "2"]}`,
			wantApple:   false,
			wantAndroid: true,
		},
		{
			name:        "Apple declaration minus Type",
			profileJSON: `{ "Identifier": "com.fleetdm.config.passcode.settings", "Payload": { "RequireAlphanumericPasscode": true, "MinimumLength": 10, "MinimumComplexCharacters": 1, "MaximumFailedAttempts": 11, "MaximumGracePeriodInMinutes": 1, "MaximumInactivityInMinutes": 15 } }`,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "apple declaration missing Type",
		},
		{
			name:        "Apple declaration minus Payload",
			profileJSON: `{ "Type": "com.apple.configuration.passcode.settings", "Identifier": "com.fleetdm.config.passcode.settings" }`,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "apple declaration missing Payload",
		},
		{
			name:        "Android profile but with invalid keys containing numbers",
			profileJSON: `{"name": "jordan was here", "modifyAccountsDisabled": true, "maximumTimeToLock": "1234567", "fl33t": true}`,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "android configuration profile contains invalid keys",
		},
		{
			name:        "invalid json",
			profileJSON: `{"payload": "Yes"`,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "unexpected end of JSON input",
		},
		{
			name:        "empty json",
			profileJSON: `{}`,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "JSON is empty",
		},
		{
			name:        "nearly empty json",
			profileJSON: `{"": "something"}`,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "empty string is not a valid JSON configuration key",
		},
		{
			name:        "no json",
			profileJSON: ``,
			wantApple:   false,
			wantAndroid: false,
			wantErr:     true,
			errContains: "unexpected end of JSON input",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotApple, gotAndroid, err := DetermineJSONConfigType([]byte(tt.profileJSON))
			assert.Equal(t, tt.wantApple, gotApple)
			assert.Equal(t, tt.wantAndroid, gotAndroid)
			if tt.wantErr {
				require.ErrorContains(t, err, tt.errContains)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDecryptBase64CMSValidatesStructure(t *testing.T) {
	cert, err := tls.X509KeyPair(testSCEPCert, testSCEPKey)
	require.NoError(t, err)
	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	nested := append(bytes.Repeat([]byte{0x30, 0x80}, cryptoutil.MaxBERDepth+1), 0x02, 0x01, 0x01)
	nested = append(nested, bytes.Repeat([]byte{0x00, 0x00}, cryptoutil.MaxBERDepth+1)...)
	repeated := append([]byte{0x30, 0x80}, bytes.Repeat([]byte{0x02, 0x01, 0x00}, 1000)...)
	repeated = append(repeated, 0x00, 0x00)

	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"nested":   {nested, cryptoutil.ErrBERTooDeep},
		"repeated": {repeated, cryptoutil.ErrBERTooWide},
	} {
		t.Run(name, func(t *testing.T) {
			b64 := base64.StdEncoding.EncodeToString(c.in)
			_, err := DecryptBase64CMS(b64, parsed, cert.PrivateKey)
			require.ErrorIs(t, err, c.want)
			_, err = DecryptBase64CMSWithCerts(b64, cert.PrivateKey, []*x509.Certificate{parsed})
			require.ErrorIs(t, err, c.want)
		})
	}
}

func TestDecryptBase64CMSSizeLimit(t *testing.T) {
	cert, err := tls.X509KeyPair(testSCEPCert, testSCEPKey)
	require.NoError(t, err)
	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	decrypters := map[string]func(string) ([]byte, error){
		"DecryptBase64CMS": func(b64 string) ([]byte, error) { return DecryptBase64CMS(b64, parsed, cert.PrivateKey) },
		"DecryptBase64CMSWithCerts": func(b64 string) ([]byte, error) {
			return DecryptBase64CMSWithCerts(b64, cert.PrivateKey, []*x509.Certificate{parsed})
		},
		"DecryptBase64CMSWithKey": func(b64 string) ([]byte, error) { return DecryptBase64CMSWithKey(b64, cert.PrivateKey) },
	}
	encrypt := func(plain []byte) []byte {
		encrypted, err := pkcs7.Encrypt(plain, []*x509.Certificate{parsed})
		require.NoError(t, err)
		return encrypted
	}

	plain := bytes.Repeat([]byte("a"), 60<<10)
	underLimit := encrypt(plain)
	require.LessOrEqual(t, len(underLimit), maxCMSMessageSize)
	overLimit := encrypt(bytes.Repeat([]byte("a"), maxCMSMessageSize))
	require.Greater(t, len(overLimit), maxCMSMessageSize)

	for name, decrypt := range decrypters {
		t.Run(name, func(t *testing.T) {
			got, err := decrypt(base64.StdEncoding.EncodeToString(underLimit))
			require.NoError(t, err)
			require.Equal(t, plain, got)

			_, err = decrypt(base64.StdEncoding.EncodeToString(overLimit))
			require.ErrorIs(t, err, errCMSMessageTooLarge)
		})
	}
}

func TestDecryptBase64CMSWithKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	original, err := tokenpki.SelfSignedCertForKey(key, "Fleet WSTEP test", 1)
	require.NoError(t, err)
	renewed, err := tokenpki.SelfSignedCertForKey(key, "Fleet WSTEP test", 2)
	require.NoError(t, err)

	const recoveryKey = "123456-123456-123456-123456-123456-123456-123456-123456"
	encrypted, err := pkcs7.Encrypt([]byte(recoveryKey), []*x509.Certificate{original})
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString(encrypted)

	// The certificate-matched decrypt is what breaks on renewal: same key, new serial, no recipient match.
	_, err = DecryptBase64CMS(b64, renewed, key)
	require.ErrorContains(t, err, "no enveloped recipient")

	plain, err := DecryptBase64CMSWithKey(b64, key)
	require.NoError(t, err)
	require.Equal(t, recoveryKey, string(plain))

	_, err = DecryptBase64CMSWithKey(b64, otherKey)
	require.Error(t, err)

	_, err = DecryptBase64CMSWithKey("not base64", key)
	require.Error(t, err)

	_, err = DecryptBase64CMSWithKey(base64.StdEncoding.EncodeToString(append(encrypted, 0x00)), key)
	require.ErrorContains(t, err, "trailing data")

	_, err = DecryptBase64CMSWithKey(base64.StdEncoding.EncodeToString(encrypted[:len(encrypted)/2]), key)
	require.Error(t, err)

	notEnveloped, err := asn1.Marshal(cmsContentInfo{ContentType: pkcs7.OIDData})
	require.NoError(t, err)
	_, err = DecryptBase64CMSWithKey(base64.StdEncoding.EncodeToString(notEnveloped), key)
	require.ErrorIs(t, err, pkcs7.ErrNotEncryptedContent)

	// Trailing elements of the enveloped data are not parsed here, so a truncated one is left to the pkcs7 package.
	type craftedEnvelopedData struct {
		Version        int
		RecipientInfos []cmsRecipientInfo `asn1:"set"`
		Extra          asn1.RawValue
	}
	issuer, err := asn1.Marshal(asn1.RawValue{Class: 0, Tag: 16, IsCompound: true, Bytes: make([]byte, 300)})
	require.NoError(t, err)
	crafted, err := asn1.Marshal(craftedEnvelopedData{
		RecipientInfos: []cmsRecipientInfo{{IssuerAndSerialNumber: cmsIssuerAndSerial{IssuerName: asn1.RawValue{FullBytes: issuer}, SerialNumber: big.NewInt(1)}}},
		Extra:          asn1.RawValue{FullBytes: []byte{0x3F, 0x81}},
	})
	require.NoError(t, err)
	craftedMsg, err := asn1.Marshal(cmsContentInfo{ContentType: pkcs7.OIDEnvelopedData, Content: asn1.RawValue{Class: 2, Tag: 0, IsCompound: true, Bytes: crafted}})
	require.NoError(t, err)
	_, err = DecryptBase64CMSWithKey(base64.StdEncoding.EncodeToString(craftedMsg), key)
	require.ErrorContains(t, err, "end of ber data reached")

	// A message with two recipients does not identify which one the key belongs to.
	other, err := tokenpki.SelfSignedCertForKey(otherKey, "Fleet WSTEP test", 3)
	require.NoError(t, err)
	two, err := pkcs7.Encrypt([]byte(recoveryKey), []*x509.Certificate{original, other})
	require.NoError(t, err)
	_, err = DecryptBase64CMSWithKey(base64.StdEncoding.EncodeToString(two), key)
	require.ErrorContains(t, err, "expected 1")
}

func TestDecryptBase64CMSForAnotherKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	// The same issuer and serial, so the message names cert as its recipient.
	cert, err := tokenpki.SelfSignedCertForKey(key, "Fleet", 1)
	require.NoError(t, err)
	otherCert, err := tokenpki.SelfSignedCertForKey(otherKey, "Fleet", 1)
	require.NoError(t, err)

	encrypted, err := pkcs7.Encrypt([]byte("ABCD-EFGH-IJKL-MNOP-QRST-UVWX"), []*x509.Certificate{otherCert})
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString(encrypted)

	decrypters := map[string]func() ([]byte, error){
		"DecryptBase64CMS": func() ([]byte, error) { return DecryptBase64CMS(b64, cert, key) },
		"DecryptBase64CMSWithCerts": func() ([]byte, error) {
			return DecryptBase64CMSWithCerts(b64, key, []*x509.Certificate{cert})
		},
		"DecryptBase64CMSWithKey": func() ([]byte, error) { return DecryptBase64CMSWithKey(b64, key) },
	}
	for name, decrypt := range decrypters {
		t.Run(name, func(t *testing.T) {
			// A random content key decrypts CBC content without an error about once in 250 tries.
			for range 1000 {
				_, err := decrypt()
				require.ErrorIs(t, err, errContentKeyNotDecrypted)
			}
		})
	}
}

func TestContentKeyDecrypter(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	contentKey := []byte("01234567")
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, &key.PublicKey, contentKey) //nolint:staticcheck // CMS messages from hosts wrap content keys with PKCS #1 v1.5.
	require.NoError(t, err)
	opts := &rsa.PKCS1v15DecryptOptions{SessionKeyLen: len(contentKey)} //nolint:staticcheck // CMS messages from hosts wrap content keys with PKCS #1 v1.5.

	d := &contentKeyDecrypter{Decrypter: key}
	unwrapped, err := d.Decrypt(rand.Reader, wrapped, opts)
	require.NoError(t, err)
	require.Equal(t, contentKey, unwrapped)
	require.False(t, d.failed)

	d = &contentKeyDecrypter{Decrypter: key}
	unwrapped, err = d.Decrypt(rand.Reader, wrapped, &rsa.PKCS1v15DecryptOptions{SessionKeyLen: 16}) //nolint:staticcheck // CMS messages from hosts wrap content keys with PKCS #1 v1.5.
	require.NoError(t, err)
	require.Len(t, unwrapped, 16)
	require.True(t, d.failed)

	d = &contentKeyDecrypter{Decrypter: otherKey}
	unwrapped, err = d.Decrypt(rand.Reader, wrapped, opts)
	require.NoError(t, err)
	require.Len(t, unwrapped, len(contentKey))
	require.True(t, d.failed)
}

type panickingDecrypter struct {
	crypto.Decrypter
}

func (panickingDecrypter) Decrypt(io.Reader, []byte, crypto.DecrypterOpts) ([]byte, error) {
	panic("decrypter panicked")
}

func TestDecryptBase64CMSRecoversDecryptPanic(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cert, err := tokenpki.SelfSignedCertForKey(key, "Fleet", 1)
	require.NoError(t, err)
	encrypted, err := pkcs7.Encrypt([]byte("ABCD-EFGH-IJKL-MNOP-QRST-UVWX"), []*x509.Certificate{cert})
	require.NoError(t, err)
	b64 := base64.StdEncoding.EncodeToString(encrypted)
	panicking := panickingDecrypter{key}

	decrypters := map[string]func() ([]byte, error){
		"DecryptBase64CMS": func() ([]byte, error) { return DecryptBase64CMS(b64, cert, panicking) },
		"DecryptBase64CMSWithCerts": func() ([]byte, error) {
			return DecryptBase64CMSWithCerts(b64, panicking, []*x509.Certificate{cert})
		},
		"DecryptBase64CMSWithKey": func() ([]byte, error) { return DecryptBase64CMSWithKey(b64, panicking) },
	}
	for name, decrypt := range decrypters {
		t.Run(name, func(t *testing.T) {
			plain, err := decrypt()
			require.ErrorContains(t, err, "decrypter panicked")
			require.Nil(t, plain)
		})
	}
}

func TestDecodeAndDecryptRejectsShortInput(t *testing.T) {
	const serverKey = "0123456789abcdef0123456789abcdef"
	_, err := DecodeAndDecrypt(base64.StdEncoding.EncodeToString([]byte{0x30, 0x82, 0x00}), serverKey)
	require.ErrorContains(t, err, "shorter than the nonce")
}
