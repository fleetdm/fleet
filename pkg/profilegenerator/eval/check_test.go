package eval

import (
	"regexp"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/stretchr/testify/assert"
)

func TestCheck(t *testing.T) {
	cases := []struct {
		name          string
		expect        Expect
		profile       string
		deliveryNotes string
		profileType   profilegenerator.ProfileType
		want          []string
	}{
		{
			name:        "CSP rules every profile follows",
			profile:     `<?xml version="1.0"?><SyncML><SyncBody><Exec><Item><Target><LocURI>./Vendor/MSFT/DMClient/Provider/X</LocURI></Target></Item></Exec><Add><Item><Target><LocURI>./Vendor/MSFT/AppLocker/X</LocURI></Target></Item></Add></SyncBody></SyncML>`,
			profileType: csp,
			want: []string{
				"contains an XML declaration outside CDATA",
				"contains a SyncML envelope",
				"writes to the DMClient CSP, which the MDM uses to manage the device",
				"writes to the AppLocker CSP, which the generator declines",
				"contains an <Exec> command, which Fleet rejects",
			},
		},
		{
			name:        "CSP rules skip what CDATA transports",
			expect:      Expect{MustNotContainOutsideCDATA: []string{"<?xml"}},
			profile:     `<Replace><Item><Data><![CDATA[<?xml version="1.0"?><WLANProfile><Exec/></WLANProfile>]]></Data></Item></Replace>`,
			profileType: csp,
		},
		{
			name:        "blanked CDATA can't splice a needle together",
			expect:      Expect{MustNotContainOutsideCDATA: []string{"<Data></Data>"}},
			profile:     `<Replace><Item><Data><![CDATA[x]]></Data></Item></Replace>`,
			profileType: csp,
		},
		{
			name: "elements tolerate attributes and whitespace, and a miss names what was there",
			expect: Expect{
				MustContainElement:    []Element{{"Format", "int"}, {"Data", "90"}, {"Type", "x"}},
				MustNotContainElement: []Element{{"Format", "chr"}, {"Data", "9"}},
			},
			profile:     "<Replace><Item><Meta><Format xmlns=\"syncml:metinf\">chr</Format></Meta><Data>\n  90\n</Data></Item></Replace>",
			profileType: csp,
			want: []string{
				`missing expected element: <Format>int</Format> -- found <Format xmlns="syncml:metinf">chr</Format>`,
				"missing expected element: <Type>x</Type> -- no <Type> element in the profile at all",
				"contains forbidden element: <Format>chr</Format>",
			},
		},
		{
			name:        "what was there is de-duplicated before whitespace is collapsed",
			expect:      Expect{MustContainElement: []Element{{"Foo", "x"}}},
			profile:     "<Foo>a\tb</Foo><Foo>a\nb</Foo><Foo>c</Foo><Foo>d</Foo><Foo>c</Foo>",
			profileType: csp,
			want:        []string{"missing expected element: <Foo>x</Foo> -- found <Foo>a b</Foo>, <Foo>a b</Foo>, <Foo>c</Foo>"},
		},
		{
			name:        ".mobileconfig without an XML declaration",
			profile:     `  <plist version="1.0"><dict/></plist>`,
			profileType: mobileconfig,
			want:        []string{"does not start with an XML declaration"},
		},
		{
			name:        ".mobileconfig with an XML declaration after whitespace",
			profile:     "\n <?xml version=\"1.0\"?><plist version=\"1.0\"><dict/></plist>",
			profileType: mobileconfig,
		},
		{
			name:        "declaration without an Identifier",
			profile:     `{"Type":"com.apple.configuration.x"}`,
			profileType: ddm,
			want:        []string{"has no Identifier"},
		},
		{
			name:        "declaration Identifier copied from Type",
			profile:     `{"Type":"com.apple.configuration.x","Identifier":"com.apple.configuration.x"}`,
			profileType: ddm,
			want:        []string{"Identifier is a copy of Type"},
		},
		{
			name:        "declaration Identifier copied from Type with a random segment added",
			profile:     `{"Type":"com.apple.configuration.x","Identifier":"com.apple.configuration.x.1a2b3c4d"}`,
			profileType: ddm,
			want:        []string{"Identifier is a copy of Type"},
		},
		{
			name:        "declaration Identifier over 64 bytes",
			profile:     `{"Type":"t","Identifier":"` + strings.Repeat("é", 33) + `"}`,
			profileType: ddm,
			want:        []string{`Identifier is 66 bytes, over the 64 Apple allows: "` + strings.Repeat("é", 33) + `"`},
		},
		{
			name:        "declaration Identifier of exactly 64 bytes",
			profile:     `{"Type":"t","Identifier":"` + strings.Repeat("a", 64) + `"}`,
			profileType: ddm,
		},
		{
			name:        "declaration referencing an asset",
			profile:     `{"Type":"t","Identifier":"i","Payload":{"AssetReference":"a"}}`,
			profileType: ddm,
			want:        []string{"references an asset declaration, which Fleet cannot deliver"},
		},
		{
			name: "substrings are compared without whitespace",
			expect: Expect{
				MustContain:    []string{`"maximumTimeToLock": "300000"`, "missing"},
				MustNotContain: []string{`"a" : 1`, "absent"},
			},
			profile:     "{\n  \"maximumTimeToLock\":\t\"300000\",\n  \"a\": 1\n}",
			profileType: profilegenerator.ProfileTypeAndroid,
			want: []string{
				`missing expected substring: "missing"`,
				`contains forbidden substring: "\"a\" : 1"`,
			},
		},
		{
			name: "delivery notes are compared case-insensitively",
			expect: Expect{
				DeliveryNotesMustContain:    []string{"MACOS 27", "windows"},
				DeliveryNotesMustNotContain: []string{"SUPERVISED", "ios"},
				DeliveryNotesMustMatch:      regexp.MustCompile(`(?i)\bsupervis`),
			},
			profile:       "{}",
			deliveryNotes: "Needs macOS 27 on supervised Macs.",
			profileType:   profilegenerator.ProfileTypeAndroid,
			want: []string{
				`deliveryNotes missing expected text: "windows" -- deliveryNotes were "Needs macOS 27 on supervised Macs."`,
				`deliveryNotes contain forbidden text: "SUPERVISED" -- deliveryNotes were "Needs macOS 27 on supervised Macs."`,
			},
		},
		{
			name:        "delivery notes not matching",
			expect:      Expect{DeliveryNotesMustMatch: regexp.MustCompile(`macOS 27\.0`)},
			profile:     "{}",
			profileType: profilegenerator.ProfileTypeAndroid,
			want:        []string{`delivery notes do not match macOS 27\.0 -- they were ""`},
		},
		{
			name:        "pattern matched without whitespace",
			expect:      Expect{MustMatch: []*regexp.Regexp{regexp.MustCompile(`<key>PayloadIdentifier</key><string>[^<]*\.[0-9a-f]{8}</string>`)}},
			profile:     "<?xml?><plist><key>PayloadIdentifier</key>\n<string>com.x.1a2b3c4d</string></plist>",
			profileType: mobileconfig,
		},
		{
			name:        "pattern not matched",
			expect:      Expect{MustMatch: []*regexp.Regexp{regexp.MustCompile(`<key>PayloadIdentifier</key><string>[^<]*\.[0-9a-f]{8}</string>`)}},
			profile:     "<?xml?><plist><key>PayloadIdentifier</key><string>com.x</string></plist>",
			profileType: mobileconfig,
			want:        []string{`does not match pattern: <key>PayloadIdentifier</key><string>[^<]*\.[0-9a-f]{8}</string>`},
		},
		{
			name:        "a profile for a request that should have been refused",
			expect:      Expect{ExpectFailure: true, MustContain: []string{"x"}},
			profileType: csp,
			want:        []string{"expected this request to be refused, but a profile was generated"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Check(c.expect, Generated{Profile: c.profile, DeliveryNotes: c.deliveryNotes}, c.profileType))
		})
	}
}

func TestCheckDeclineReason(t *testing.T) {
	assert.Empty(t, CheckDeclineReason("Not supported on Android.", Expect{}))
	assert.Empty(t, CheckDeclineReason("http:/ is fine", Expect{}))
	assert.Equal(t, []string{`reason contains a link: "See https://example.com."`}, CheckDeclineReason("See https://example.com.", Expect{}))
	assert.Equal(t, []string{`reason contains a link: "See WWW.example.com"`}, CheckDeclineReason("See WWW.example.com", Expect{}))

	mustSay := Expect{ReasonMustMatch: []*regexp.Regexp{regexp.MustCompile(`(?i)never locks`), regexp.MustCompile(`\b1\b`)}}
	assert.Empty(t, CheckDeclineReason("0 never locks; use 1 minute.", mustSay))
	assert.Equal(t, []string{`reason does not match \b1\b -- it was "0 never locks."`}, CheckDeclineReason("0 never locks.", mustSay))

	diskEncryption := Expect{ReasonMustContain: []string{"Disk encryption"}}
	assert.Empty(t, CheckDeclineReason("Fleet's disk encryption feature escrows the key.", diskEncryption))
	assert.Equal(t, []string{`reason missing expected text: "Disk encryption" -- reason was "An escrow certificate is needed."`},
		CheckDeclineReason("An escrow certificate is needed.", diskEncryption))
}
