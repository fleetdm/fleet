package profilegenerator

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The expected values are what the JavaScript generator's functions return for the same input.

func TestWithDoubleEscapedLineBreaksRepaired(t *testing.T) {
	cases := []struct {
		name        string
		content     string
		profileType ProfileType
		want        string
	}{
		{
			name:        "declaration that only parses with real line breaks is rewritten as JSON.stringify would",
			content:     "{\\n  \"Type\": \"com.apple.configuration.passcode.settings\",\\n  \"Payload\": {\"MinimumLength\": 6.0}\\n}",
			profileType: ProfileTypeDDM,
			want:        "{\n  \"Type\": \"com.apple.configuration.passcode.settings\",\n  \"Payload\": {\n    \"MinimumLength\": 6\n  }\n}",
		},
		{
			name:        "declaration that already parses keeps the \\n in its value",
			content:     "{\"Type\":\"x\",\"Payload\":{\"Message\":\"line one\\nline two\"}}",
			profileType: ProfileTypeDDM,
			want:        "{\"Type\":\"x\",\"Payload\":{\"Message\":\"line one\\nline two\"}}",
		},
		{
			name:        "Android policy with a repeated key",
			content:     "{\\n\"passwordPolicies\": [\\n{\"passwordMinimumLength\": 1e1, \"dup\": 1, \"dup\": 2}\\n]\\n}",
			profileType: ProfileTypeAndroid,
			want:        "{\n  \"passwordPolicies\": [\n    {\n      \"passwordMinimumLength\": 10,\n      \"dup\": 2\n    }\n  ]\n}",
		},
		{
			name:        "JSON that doesn't parse either way is left alone",
			content:     "{\\n\"broken\": \\n",
			profileType: ProfileTypeAndroid,
			want:        "{\\n\"broken\": \\n",
		},
		{
			name:        "content with a real line break is left alone",
			content:     "{\n  \"Type\": \"x\\n\"\n}",
			profileType: ProfileTypeDDM,
			want:        "{\n  \"Type\": \"x\\n\"\n}",
		},
		{
			name:        "content without \\n is left alone",
			content:     "{\"Type\": \"x\"}",
			profileType: ProfileTypeDDM,
			want:        "{\"Type\": \"x\"}",
		},
		{
			name:        "plist line breaks beside markup are repaired, those in values aren't",
			content:     "<?xml version=\"1.0\"?>\\n<plist version=\"1.0\">\\n  <dict>\\n\\t<key>Path</key>\\n  <string>C:\\nodejs\\nfoo</string>\\n  </dict>\\n</plist>",
			profileType: ProfileTypeMobileconfig,
			want:        "<?xml version=\"1.0\"?>\n<plist version=\"1.0\">\n  <dict>\n\\t<key>Path</key>\n  <string>C:\\nodejs\\nfoo</string>\n  </dict>\n</plist>",
		},
		{
			name:        "CSP with a Windows path",
			content:     "<Replace><Item><Data>C:\\Program Files\\nodejs</Data></Item></Replace>\\n<Add><Data>a\\n  <b></Data></Add>",
			profileType: ProfileTypeCSP,
			want:        "<Replace><Item><Data>C:\\Program Files\\nodejs</Data></Item></Replace>\n<Add><Data>a\n  <b></Data></Add>",
		},
		{
			name:        "only the \\n right before markup",
			content:     "text \\n\\n<",
			profileType: ProfileTypeCSP,
			want:        "text \\n\n<",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, withDoubleEscapedLineBreaksRepaired(c.content, c.profileType))
		})
	}
}

func TestWithoutLinks(t *testing.T) {
	cases := []struct {
		reason, want string
	}{
		{"Not supported. See [Apple's docs](https://developer.apple.com/documentation/foo) for details.", "Not supported. See Apple's docs for details."},
		{"Use the website (https://example.com/a_b?c=d) or www.example.org , instead .", "Use the website or, instead."},
		{"Read HTTPS://EXAMPLE.COM/X: it explains ; also [docs](WWW.example.com/y).", "Read it explains; also docs."},
		// JavaScript's \s matches Unicode spaces, and trim() removes them.
		{"  Spaces   everywhere\u00a0\u00a0and\u2003here . \u2028", "Spaces everywhere and\u2003here."},
		{"[not a link](ftp://example.com) and [x](mailto:a@b.c)", "[not a link](ftp://example.com) and [x](mailto:a@b.c)"},
		{"Multi\nline\n\nreason with http://a.b/c\nnext", "Multi\nline reason with\nnext"},
		{"", ""},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, withoutLinks(c.reason), c.reason)
	}
}

func TestDoesContentMatchProfileType(t *testing.T) {
	cases := []struct {
		content     string
		profileType ProfileType
		want        bool
	}{
		{"<?xml?><plist version=\"1.0\"><dict/></plist>", ProfileTypeMobileconfig, true},
		{"<plist>", ProfileTypeMobileconfig, true},
		{"<plistx>", ProfileTypeMobileconfig, false},
		{"<plist\u00a0version=\"1.0\">", ProfileTypeMobileconfig, true},
		{"{\"Type\":\"com.apple.configuration.x\",\"Payload\":{}}", ProfileTypeDDM, true},
		{"{\"Type\":1}", ProfileTypeDDM, false},
		{"[{\"Type\":\"x\"}]", ProfileTypeDDM, false},
		{"not json", ProfileTypeDDM, false},
		{"{\"passwordPolicies\":[]}", ProfileTypeAndroid, true},
		{"{\"Type\":\"com.apple.configuration.x\"}", ProfileTypeAndroid, false},
		{"{\"Type\":\"com.google.x\"}", ProfileTypeAndroid, true},
		{"{\"Type\":5}", ProfileTypeAndroid, true},
		{"[]", ProfileTypeAndroid, false},
		{"\"string\"", ProfileTypeAndroid, false},
		{"  \n<Replace>\n<Item/></Replace>", ProfileTypeCSP, true},
		{"<Atomic><Add/></Atomic>", ProfileTypeCSP, true},
		{"<Delete\t/>", ProfileTypeCSP, true},
		{"<Get><Item/></Get>", ProfileTypeCSP, false},
		{"<!-- c --><Replace/>", ProfileTypeCSP, false},
		{"\ufeff<Exec>", ProfileTypeCSP, true},
		{"<Replace/>", ProfileType("unknown"), false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, doesContentMatchProfileType(c.content, c.profileType), "%s %q", c.profileType, c.content)
	}
}
