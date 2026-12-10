package fleet

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateAppleAppConfiguration(t *testing.T) {
	const fragment = `<dict>
	<key>ServerURL</key>
	<string>https://example.com</string>
	<key>EnableTelemetry</key>
	<true/>
</dict>`

	const fullDoc = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>ServerURL</key>
	<string>https://example.com</string>
</dict>
</plist>`

	const nested = `<dict>
	<key>Outer</key>
	<dict>
		<key>Inner</key>
		<string>value</string>
	</dict>
	<key>List</key>
	<array>
		<dict>
			<key>K</key>
			<string>v</string>
		</dict>
	</array>
</dict>`

	cases := []struct {
		name    string
		input   string
		wantErr bool
		errSub  string
	}{
		{name: "empty", input: ""},
		{name: "bare dict fragment", input: fragment},
		{name: "full plist document", input: fullDoc},
		{name: "nested dict and array of dicts", input: nested},
		{name: "garbage non-XML", input: "not a plist", wantErr: true, errSub: "The configuration isn't valid XML."},
		{name: "malformed XML unclosed tag", input: "<dict><key>foo</key><string>bar", wantErr: true, errSub: "The configuration isn't valid XML."},
		{name: "root is array", input: `<array><string>x</string></array>`, wantErr: true, errSub: "The configuration isn't valid XML."},
		{name: "root is string", input: `<string>oops</string>`, wantErr: true, errSub: "The configuration isn't valid XML."},
		{
			name:  "allowed variable",
			input: `<dict><key>HostID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`,
		},
		{
			name:  "allowed variable with braces",
			input: `<dict><key>HostID</key><string>${FLEET_VAR_HOST_UUID}</string></dict>`,
		},
		{
			name:  "multiple allowed variables in one string",
			input: `<dict><key>K</key><string>https://x/$FLEET_VAR_HOST_UUID/$FLEET_VAR_HOST_HARDWARE_SERIAL</string></dict>`,
		},
		{
			name:  "custom host vital",
			input: `<dict><key>AssetTag</key><string>$FLEET_HOST_VITAL_12</string><key>Braced</key><string>${FLEET_HOST_VITAL_3}</string></dict>`,
		},
		{
			name:    "malformed custom host vital",
			input:   `<dict><key>AssetTag</key><string>$FLEET_HOST_VITAL_asset_tag</string></dict>`,
			wantErr: true,
			errSub:  `Invalid custom host vital reference "$FLEET_HOST_VITAL_asset_tag"`,
		},
		{
			name:    "credential variable not allowed in app config",
			input:   `<dict><key>K</key><string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name:    "unknown variable name",
			input:   `<dict><key>K</key><string>$FLEET_VAR_BOGUS_NAME</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_BOGUS_NAME",
		},
		{
			name: "all standard plist value types accepted",
			input: `<dict>
	<key>S</key><string>val</string>
	<key>I</key><integer>42</integer>
	<key>R</key><real>3.14</real>
	<key>T</key><true/>
	<key>F</key><false/>
	<key>D</key><data>YWJj</data>
	<key>A</key><array><string>x</string><integer>1</integer></array>
</dict>`,
		},
		{
			name:    "ASCII control character in string value",
			input:   "<dict><key>K</key><string>x\x01y</string></dict>",
			wantErr: true,
			errSub:  "The configuration isn't valid XML.",
		},
		{
			name:    "json null token",
			input:   "null",
			wantErr: true,
			errSub:  "The configuration isn't valid XML.",
		},
		{
			name:    "hex-entity-encoded $ does not bypass disallow list",
			input:   `<dict><key>K</key><string>&#x24;FLEET_VAR_NDES_SCEP_CHALLENGE</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name:    "decimal-entity-encoded $ does not bypass disallow list",
			input:   `<dict><key>K</key><string>&#36;FLEET_VAR_NDES_SCEP_CHALLENGE</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name:    "disallowed variable inside a CDATA section is caught",
			input:   `<dict><key>K</key><string><![CDATA[$FLEET_VAR_NDES_SCEP_CHALLENGE]]></string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name:    "disallowed variable nested inside an array is caught",
			input:   `<dict><key>K</key><array><dict><key>Inner</key><string>$FLEET_VAR_BOGUS</string></dict></array></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_BOGUS",
		},
		{
			name:    "disallowed variable used as a key is caught",
			input:   `<dict><key>$FLEET_VAR_BOGUS</key><string>x</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_BOGUS",
		},
		{
			name:    "duplicate key bypass: disallowed var hidden by last-wins map semantics",
			input:   `<dict><key>K</key><string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string><key>K</key><string>safe_value</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name:    "trailing sibling bypass: disallowed var in element dropped by parser",
			input:   `<dict><key>K</key><string>safe</string></dict><dict><key>X</key><string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string></dict>`,
			wantErr: true,
			errSub:  "unsupported variable $FLEET_VAR_NDES_SCEP_CHALLENGE",
		},
		{
			name:    "openstep dict format rejected",
			input:   `{ServerURL = "https://x.com";}`,
			wantErr: true,
			errSub:  "The configuration isn't valid XML.",
		},
		{
			name:    "binary plist rejected",
			input:   "bplist00\xd1\x01\x02Q1Q2\x08\x0b\r\x00\x00\x00\x00\x00\x00\x01\x01\x00\x00\x00\x00\x00\x00\x00\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x0f",
			wantErr: true,
			errSub:  "The configuration isn't valid XML.",
		},
		{
			name:  "Command with an empty dict",
			input: `<dict><key>Command</key><dict></dict></dict>`,
		},
		{
			name:  "managed configuration with a ServerURL key",
			input: `<dict><key>ServerURL</key><string>https://wiki.acme.internal</string></dict>`,
		},
		{
			name:    "Command next to another root key",
			input:   `<dict><key>Command</key><dict/><key>Other</key><string>y</string></dict>`,
			wantErr: true,
			errSub:  `"Command" must be the only key in the root <dict>`,
		},
		{
			name:    "Command with a value that isn't a dict",
			input:   `<dict><key>Command</key><string>x</string></dict>`,
			wantErr: true,
			errSub:  `"Command" must be a <dict>`,
		},
		{
			name:    "Command with two unsupported keys",
			input:   `<dict><key>Command</key><dict><key>example2</key><integer>1</integer><key>example1</key><integer>1</integer></dict></dict>`,
			wantErr: true,
			errSub:  `"Command" doesn't support "example1"`,
		},
		{
			name:    "Command with ManagementFlags set to 2",
			input:   `<dict><key>Command</key><dict><key>ManagementFlags</key><integer>2</integer></dict></dict>`,
			wantErr: true,
			errSub:  `"ManagementFlags" must be 0, 1, 4, or 5`,
		},
		{
			name:    "Command with ManagementFlags as a string",
			input:   `<dict><key>Command</key><dict><key>ManagementFlags</key><string>0</string></dict></dict>`,
			wantErr: true,
			errSub:  `"ManagementFlags" must be 0, 1, 4, or 5`,
		},
		{
			name:    "Command with Configuration as a string",
			input:   `<dict><key>Command</key><dict><key>Configuration</key><string>x</string></dict></dict>`,
			wantErr: true,
			errSub:  `"Configuration" must be a <dict>`,
		},
		{
			name:    "Command with Attributes as an array",
			input:   `<dict><key>Command</key><dict><key>Attributes</key><array/></dict></dict>`,
			wantErr: true,
			errSub:  `"Attributes" must be a <dict>`,
		},
		{
			name:    "Attributes with two unsupported keys",
			input:   `<dict><key>Command</key><dict><key>Attributes</key><dict><key>example2</key><string>x</string><key>example1</key><string>x</string></dict></dict></dict>`,
			wantErr: true,
			errSub:  `"Attributes" doesn't support "example1"`,
		},
		{
			name:    "Attributes with VPNUUID as an integer",
			input:   `<dict><key>Command</key><dict><key>Attributes</key><dict><key>VPNUUID</key><integer>1</integer></dict></dict></dict>`,
			wantErr: true,
			errSub:  `"VPNUUID" must be a <string>`,
		},
		{
			name:    "Attributes with Removable as a string",
			input:   `<dict><key>Command</key><dict><key>Attributes</key><dict><key>Removable</key><string>true</string></dict></dict></dict>`,
			wantErr: true,
			errSub:  `"Removable" must be <true/> or <false/>`,
		},
		{
			name:    "Attributes with AssociatedDomains as a string",
			input:   `<dict><key>Command</key><dict><key>Attributes</key><dict><key>AssociatedDomains</key><string>example.com</string></dict></dict></dict>`,
			wantErr: true,
			errSub:  `"AssociatedDomains" must be an <array> of <string>`,
		},
		{
			name:    "Attributes with AssociatedDomains holding an integer",
			input:   `<dict><key>Command</key><dict><key>Attributes</key><dict><key>AssociatedDomains</key><array><string>example.com</string><integer>1</integer></array></dict></dict></dict>`,
			wantErr: true,
			errSub:  `"AssociatedDomains" must be an <array> of <string>`,
		},
		{
			name: "Command with ManagementFlags, Configuration and a VPNUUID attribute",
			input: `<dict>
	<key>Command</key>
	<dict>
		<key>ManagementFlags</key>
		<integer>1</integer>
		<key>Configuration</key>
		<dict>
			<key>ServerURL</key>
			<string>https://wiki.acme.internal</string>
		</dict>
		<key>Attributes</key>
		<dict>
			<key>VPNUUID</key>
			<string>3B7C0E5A-9D21-4F6B-8E3C-A51F02D7B6E4</string>
		</dict>
	</dict>
</dict>`,
		},
		{
			name: "Command with every supported key and attribute",
			input: `<dict><key>Command</key><dict>
	<key>ManagementFlags</key><integer>0</integer>
	<key>Configuration</key><dict><key>ServerURL</key><string>https://example.com</string></dict>
	<key>Attributes</key><dict>
		<key>VPNUUID</key><string>a</string>
		<key>DNSProxyUUID</key><string>b</string>
		<key>ContentFilterUUID</key><string>c</string>
		<key>RelayUUID</key><string>d</string>
		<key>CellularSliceUUID</key><string>e</string>
		<key>AssociatedDomains</key><array><string>example.com</string></array>
		<key>AssociatedDomainsEnableDirectDownloads</key><true/>
		<key>Removable</key><false/>
		<key>Hideable</key><true/>
		<key>Lockable</key><false/>
		<key>TapToPayScreenLock</key><true/>
	</dict>
</dict></dict>`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateAppleAppConfiguration([]byte(c.input))
			if c.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.errSub)
				var iae *InvalidArgumentError
				require.ErrorAs(t, err, &iae)
				return
			}
			require.NoError(t, err)
		})
	}
}
