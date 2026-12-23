package microsoft_mdm

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func syncMLWithBody(body string) []byte {
	return []byte(`<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD><SessionID>1</SessionID></SyncHdr><SyncBody>` + body +
		`<Final/></SyncBody></SyncML>`)
}

func soapWithBody(body string) []byte {
	return []byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Header></s:Header><s:Body>` + body +
		`</s:Body></s:Envelope>`)
}

// fill repeats elem as many times as fits in a body just under the size limit of the Windows MDM routes.
func fill(elem string) string {
	return strings.Repeat(elem, (int(fleet.MaxMicrosoftMDMSize)-500)/len(elem))
}

func TestXMLDecodeLimits(t *testing.T) {
	syncML := func(body []byte) error { return UnmarshalSyncML(body, new(fleet.SyncML)) }
	soap := func(body []byte) error { return UnmarshalSoapRequest(body, new(fleet.SoapRequest)) }

	// The smallest Status a device could send: a short CmdRef and no whitespace.
	shortStatus := `<Status><CmdID>1</CmdID><MsgRef>1</MsgRef><CmdRef>1</CmdRef><Cmd>Get</Cmd><Data>200</Data></Status>`
	// Raw XML in Data: the default AppLocker rule that Windows creates.
	rawXMLRule := `<FilePathRule Id="921cc481-6e17-4653-8f75-050b80acca20" ` +
		`Name="(Default Rule) All files located in the Program Files folder" ` +
		`Description="Allows members of the Everyone group to run applications that are located in the Program Files folder." ` +
		`UserOrGroupSid="S-1-1-0" Action="Allow"><Conditions><FilePathCondition Path="%PROGRAMFILES%\*"/></Conditions></FilePathRule>`
	// A Store app in an app inventory, at about 30 bytes per attribute.
	appPackage := `<Package Name="Microsoft.WindowsCalculator" PackageFullName="Microsoft.WindowsCalculator_11.2405.2.0_x64__8wekyb3d8bbwe" ` +
		`Version="11.2405.2.0" Publisher="CN=Microsoft Corporation, O=Microsoft Corporation, L=Redmond, S=Washington, C=US" ` +
		`Architecture="9" ResourceID="" IsBundle="0" IsFramework="0" IsResourcePackage="0" PackageStatus="0" RequiresReinstall="0" ` +
		`IsStub="0" IsProvisioned="0"/>`
	// Equal signs that aren't attributes, in all the places XML allows them.
	equalSigns := strings.Repeat("=", int(fleet.MaxMicrosoftMDMSize)/8)
	nested := strings.Repeat(`<a>`, maxXMLDepth+1) + strings.Repeat(`</a>`, maxXMLDepth+1)

	cases := []struct {
		name      string
		unmarshal func([]byte) error
		body      []byte
		wantErr   string
	}{
		{"shortest statuses up to the size limit", syncML, syncMLWithBody(fill(shortStatus)), ""},
		{"raw XML in Data up to the size limit", syncML, syncMLWithBody(`<Results><Item><Data>` + fill(rawXMLRule) +
			`</Data></Item></Results>`), ""},
		{"app inventory in Data up to the size limit", syncML, syncMLWithBody(`<Results><Item><Data><AppInventoryResults>` +
			fill(appPackage) + `</AppInventoryResults></Data></Item></Results>`), ""},
		{"equal signs that aren't attributes", syncML, append([]byte(`<?pi `+equalSigns+`?><!-- `+equalSigns+` -->`), syncMLWithBody(
			`<Status a="`+equalSigns+`"><Data>`+equalSigns+`<![CDATA[`+equalSigns+`]]></Data></Status>`)...), ""},
		{"content after the root element", syncML, append(syncMLWithBody(shortStatus), `&bad;<Status/>`...), ""},
		{"empty statuses within the minimum limit", syncML, syncMLWithBody(strings.Repeat(`<Status/>`, minXMLLimit-1)), ""},
		{"empty statuses over the minimum limit", syncML, syncMLWithBody(strings.Repeat(`<Status/>`, minXMLLimit+1)), "too many elements"},
		{"empty statuses up to the size limit", syncML, syncMLWithBody(fill(`<Status/>`)), "too many elements"},
		{"empty statuses after raw XML in Data", syncML, syncMLWithBody(`<Results><Item><Data><a/></Data></Item></Results>` +
			fill(`<Status/>`)), "too many elements"},
		{"attributes in one start tag in Data", syncML, syncMLWithBody(`<Results><Item><Data><x` + fill(` a=""`) + `/></Data></Item></Results>`),
			"more than 1000 attributes"},
		{"attributes after a directive with a quoted >", syncML, append([]byte(`<!DOCTYPE SyncML "a><b ">`),
			syncMLWithBody(`<Status`+fill(` a=""`)+`/>`)...), "more than 1000 attributes"},
		// Data's content is kept as a string, so its attributes are capped only per tag.
		{"attributes spread over start tags in Data", syncML, syncMLWithBody(`<Results><Item><Data>` +
			fill(`<x`+strings.Repeat(` a=""`, maxXMLAttrsPerTag-1)+`/>`) + `</Data></Item></Results>`), ""},
		{"attributes spread over Data tags", syncML, syncMLWithBody(`<Status>` +
			fill(`<Item><Data`+strings.Repeat(` a=""`, maxXMLAttrsPerTag-1)+`/></Item>`) + `</Status>`), "too many attributes"},
		{"attributes spread over start tags outside Data", syncML, syncMLWithBody(
			fill(`<x` + strings.Repeat(` a=""`, maxXMLAttrsPerTag-1) + `/>`)), "too many attributes"},
		{"deep nesting in Data", syncML, syncMLWithBody(`<Results><Item><Data>` + nested + `</Data></Item></Results>`), "nests deeper than"},
		{"syntax error", syncML, []byte(`<SyncML><SyncBody><Status></SyncBody`), "XML syntax error"},
		// Every element of a SOAP request counts.
		{"SOAP elements within the minimum limit", soap, soapWithBody(strings.Repeat(`<x/>`, minXMLLimit-10)), ""},
		{"SOAP elements up to the size limit", soap, soapWithBody(fill(`<x/>`)), "too many elements"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			err := c.unmarshal(c.body)
			runtime.ReadMemStats(&after)

			if c.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, c.wantErr)
			if !strings.Contains(c.wantErr, "syntax") {
				_, isBadRequest := errors.AsType[*fleet.BadRequestError](err)
				assert.True(t, isBadRequest, "got %T", err)
			}
			// Decoding a device's message takes over 25 times its size, and decoding these bodies whole takes 50 MB to 300 MB.
			assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<10+8*len(c.body)))
		})
	}
}

// TestSyncMLListElements checks that every repeated element of fleet.SyncML counts toward the limit, so that a new slice
// field isn't left uncapped.
func TestSyncMLListElements(t *testing.T) {
	found := map[string]struct{}{}
	collectXMLListElements(reflect.TypeFor[fleet.SyncML](), found, map[reflect.Type]bool{})
	assert.Equal(t, syncMLListElements, found)
}

// collectXMLListElements adds to found the element names that encoding/xml decodes into a new slice entry, in t and the
// types it holds.
func collectXMLListElements(t reflect.Type, found map[string]struct{}, seen map[reflect.Type]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for field := range t.Fields() {
		tag := field.Tag.Get("xml")
		name, opts, _ := strings.Cut(tag, ",")
		if tag == "-" || (opts != "" && opts != "omitempty") {
			// Skipped fields, attributes, character data, inner XML and comments.
			continue
		}
		if name == "" {
			name = field.Name
		}
		// Keep the last name of a path like "Source>LocURI", without a namespace.
		name = name[strings.LastIndex(name, ">")+1:]
		name = name[strings.LastIndex(name, " ")+1:]
		if field.Type.Kind() == reflect.Slice && field.Type != reflect.TypeFor[[]byte]() {
			found[name] = struct{}{}
		}
		collectXMLListElements(field.Type, found, seen)
	}
}
