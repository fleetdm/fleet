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

// The default body size limit of the Windows MDM routes.
const windowsMDMBodyLimit = int(fleet.MaxMicrosoftMDMSize)

func syncMLWithBody(body string) []byte {
	return []byte(`<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD><VerProto>DM/1.2</VerProto><SessionID>1</SessionID>` +
		`<MsgID>2</MsgID><Target><LocURI>https://fleet.example.com/api/mdm/microsoft/management</LocURI></Target>` +
		`<Source><LocURI>D3C1A6F0E1A94B8C9B3E2F1A0B9C8D7E</LocURI></Source></SyncHdr><SyncBody>` + body + `<Final/></SyncBody></SyncML>`)
}

func soapWithBody(body string) []byte {
	return []byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing">` +
		`<s:Header><a:Action s:mustUnderstand="1">` +
		`http://schemas.microsoft.com/windows/management/2012/01/enrollment/IDiscoveryService/Discover</a:Action>` +
		`</s:Header><s:Body>` + body + `</s:Body></s:Envelope>`)
}

// repeatToFill repeats elem as many times as fits in a body of about size bytes.
func repeatToFill(elem string, size int) string {
	return strings.Repeat(elem, size/len(elem))
}

func TestUnmarshalSyncML(t *testing.T) {
	// A Status for each command Fleet sent, as a device reports them. Fleet's command IDs are UUIDs.
	deviceStatus := `<Status><CmdID>12</CmdID><MsgRef>1</MsgRef><CmdRef>5c6f2f80-8a3b-4b8e-9d1a-0d6c7f3e2a11</CmdRef>` +
		`<Cmd>Replace</Cmd><Data>200</Data></Status>`
	deviceResults := `<Results><CmdID>3</CmdID><MsgRef>1</MsgRef><CmdRef>2</CmdRef>` +
		`<Item><Source><LocURI>./DevDetail/SwV</LocURI></Source>` +
		`<Meta><Format xmlns="syncml:metinf">chr</Format><Type xmlns="syncml:metinf">text/plain</Type></Meta>` +
		`<Data>10.0.26100.1</Data></Item></Results>`
	// Raw XML in Data: the default AppLocker rule that Windows creates.
	rawXMLRule := `<FilePathRule Id="921cc481-6e17-4653-8f75-050b80acca20" ` +
		`Name="(Default Rule) All files located in the Program Files folder" ` +
		`Description="Allows members of the Everyone group to run applications that are located in the Program Files folder." ` +
		`UserOrGroupSid="S-1-1-0" Action="Allow"><Conditions><FilePathCondition Path="%PROGRAMFILES%\*"/></Conditions></FilePathRule>`
	manyAttrs := repeatToFill(` a=""`, windowsMDMBodyLimit-500)
	// Start tags each one attribute under the limit for a tag.
	tagsUnderAttrLimit := repeatToFill(`<x`+strings.Repeat(` a=""`, maxXMLAttrsPerTag-1)+`/>`, windowsMDMBodyLimit-500)
	// Equal signs that aren't attributes, in all the places XML allows them.
	equalSigns := repeatToFill("=", windowsMDMBodyLimit/8)
	// The smallest Status a device could send: a short CmdRef and no whitespace.
	shortStatus := `<Status><CmdID>1</CmdID><MsgRef>1</MsgRef><CmdRef>1</CmdRef><Cmd>Get</Cmd><Data>200</Data></Status>`

	cases := []struct {
		name    string
		body    []byte
		wantErr string
		want    func(t *testing.T, msg *fleet.SyncML)
	}{
		{
			name: "small device message",
			body: syncMLWithBody(`<Alert><CmdID>1</CmdID><Data>1201</Data></Alert>` + deviceStatus),
			want: func(t *testing.T, msg *fleet.SyncML) {
				require.Len(t, msg.SyncBody.Alert, 1)
				require.Len(t, msg.SyncBody.Status, 1)
				assert.Equal(t, "200", *msg.SyncBody.Status[0].Data)
			},
		},
		{
			name: "statuses up to the body size limit",
			body: syncMLWithBody(repeatToFill(deviceStatus, windowsMDMBodyLimit-500)),
			want: func(t *testing.T, msg *fleet.SyncML) {
				assert.Greater(t, len(msg.SyncBody.Status), 10_000)
			},
		},
		{
			name: "shortest statuses up to the body size limit",
			body: syncMLWithBody(repeatToFill(shortStatus, windowsMDMBodyLimit-500)),
			want: func(t *testing.T, msg *fleet.SyncML) {
				assert.Greater(t, len(msg.SyncBody.Status), 20_000)
			},
		},
		{
			name: "results with items and attributes up to the body size limit",
			body: syncMLWithBody(repeatToFill(deviceResults, windowsMDMBodyLimit-500)),
			want: func(t *testing.T, msg *fleet.SyncML) {
				require.Greater(t, len(msg.SyncBody.Results), 5_000)
				assert.Equal(t, "10.0.26100.1", msg.SyncBody.Results[0].Items[0].Data.Content)
			},
		},
		{
			name: "raw XML in Data is kept",
			body: syncMLWithBody(`<Results><CmdID>3</CmdID><Item><Data><a b="c"><d>e</d></a></Data></Item></Results>`),
			want: func(t *testing.T, msg *fleet.SyncML) {
				assert.Equal(t, `<a b="c"><d>e</d></a>`, msg.SyncBody.Results[0].Items[0].Data.Content)
			},
		},
		{
			name: "raw XML in Data up to the body size limit",
			body: syncMLWithBody(`<Results><CmdID>3</CmdID><Item><Meta><Format xmlns="syncml:metinf">xml</Format></Meta><Data>` +
				repeatToFill(rawXMLRule, windowsMDMBodyLimit-500) + `</Data></Item></Results>`),
			want: func(t *testing.T, msg *fleet.SyncML) {
				require.Len(t, msg.SyncBody.Results, 1)
				assert.True(t, strings.HasPrefix(msg.SyncBody.Results[0].Items[0].Data.Content, rawXMLRule))
			},
		},
		{
			name: "empty statuses within the minimum limit",
			body: syncMLWithBody(strings.Repeat(`<Status/>`, minXMLLimit-1)),
			want: func(t *testing.T, msg *fleet.SyncML) {
				assert.Len(t, msg.SyncBody.Status, minXMLLimit-1)
			},
		},
		{
			name:    "empty statuses over the minimum limit",
			body:    syncMLWithBody(strings.Repeat(`<Status/>`, minXMLLimit+1)),
			wantErr: "too many elements",
		},
		{
			name:    "empty statuses up to the body size limit",
			body:    syncMLWithBody(repeatToFill(`<Status/>`, windowsMDMBodyLimit-500)),
			wantErr: "too many elements",
		},
		{
			name:    "empty items in one status",
			body:    syncMLWithBody(`<Status>` + repeatToFill(`<Item/>`, windowsMDMBodyLimit-500) + `</Status>`),
			wantErr: "too many elements",
		},
		{
			name:    "empty commands nested in an atomic",
			body:    syncMLWithBody(`<Atomic>` + repeatToFill(`<Replace/>`, windowsMDMBodyLimit-500) + `</Atomic>`),
			wantErr: "too many elements",
		},
		{
			name:    "attributes on a Data element",
			body:    syncMLWithBody(`<Results><Item><Data` + manyAttrs + `/></Item></Results>`),
			wantErr: "more than 1000 attributes",
		},
		{
			name:    "attributes in raw XML in Data",
			body:    syncMLWithBody(`<Results><Item><Data><x` + manyAttrs + `/></Data></Item></Results>`),
			wantErr: "more than 1000 attributes",
		},
		{
			name:    "attributes after a directive with a quoted >",
			body:    append([]byte(`<!DOCTYPE SyncML "a><b ">`), syncMLWithBody(`<Status`+manyAttrs+`/>`)...),
			wantErr: "more than 1000 attributes",
		},
		{
			name: "attributes spread over start tags in Data",
			body: syncMLWithBody(`<Results><Item><Data>` + tagsUnderAttrLimit +
				`</Data></Item></Results>`),
			wantErr: "too many attributes",
		},
		{
			name: "equal signs that aren't attributes",
			body: append([]byte(`<?xml version="1.0"?><?pi `+equalSigns+`?><!-- `+equalSigns+` -->`), syncMLWithBody(
				`<Status a="`+equalSigns+`"><CmdID>1</CmdID><Data>`+equalSigns+`<![CDATA[`+equalSigns+`]]></Data></Status>`)...),
			want: func(t *testing.T, msg *fleet.SyncML) {
				require.Len(t, msg.SyncBody.Status, 1)
			},
		},
		{
			name: "content after the root element",
			body: append(syncMLWithBody(deviceStatus), []byte(`&bad;<Status/>`)...),
			want: func(t *testing.T, msg *fleet.SyncML) {
				require.Len(t, msg.SyncBody.Status, 1)
			},
		},
		{
			name:    "deep nesting",
			body:    syncMLWithBody(strings.Repeat(`<a>`, 100) + strings.Repeat(`</a>`, 100)),
			wantErr: "nests deeper than",
		},
		{
			name: "deep nesting in Data",
			body: syncMLWithBody(`<Results><Item><Data>` + strings.Repeat(`<a>`, 100) + strings.Repeat(`</a>`, 100) +
				`</Data></Item></Results>`),
			wantErr: "nests deeper than",
		},
		{
			name:    "empty statuses after raw XML in Data",
			body:    syncMLWithBody(`<Results><Item><Data><a/></Data></Item></Results>` + repeatToFill(`<Status/>`, windowsMDMBodyLimit-500)),
			wantErr: "too many elements",
		},
		{
			name:    "syntax error",
			body:    []byte(`<SyncML><SyncBody><Status></SyncBody`),
			wantErr: "XML syntax error",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var msg fleet.SyncML
			err := UnmarshalSyncML(c.body, &msg)
			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				if !strings.Contains(c.wantErr, "syntax") {
					_, isBadRequest := errors.AsType[*fleet.BadRequestError](err)
					assert.True(t, isBadRequest, "got %T", err)
				}
				return
			}
			require.NoError(t, err)
			c.want(t, &msg)
		})
	}
}

func TestUnmarshalSoapRequest(t *testing.T) {
	discover := `<Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment"><request>` +
		`<EmailAddress>demo@example.com</EmailAddress><RequestVersion>5.0</RequestVersion><DeviceType>CIMClient_Windows</DeviceType>` +
		`<AuthPolicies><AuthPolicy>OnPremise</AuthPolicy><AuthPolicy>Federated</AuthPolicy></AuthPolicies></request></Discover>`
	var contextItems strings.Builder
	for _, name := range []string{
		"UXInitiated", "HWDevID", "Locale", "TargetedUserLoggedIn", "OSEdition", "DeviceName", "MAC", "MAC", "DeviceID", "EnrollmentType",
		"DeviceType", "OSVersion", "ApplicationVersion", "NotInOobe", "RequestVersion",
	} {
		contextItems.WriteString(`<ac:ContextItem Name="` + name + `"><ac:Value>value</ac:Value></ac:ContextItem>`)
	}
	enroll := `<wst:RequestSecurityToken xmlns:wst="http://docs.oasis-open.org/ws-sx/ws-trust/200512">` +
		`<wst:TokenType>http://schemas.microsoft.com/5.0.0.0/ConfigurationManager/Enrollment/DeviceEnrollmentToken</wst:TokenType>` +
		`<ac:AdditionalContext xmlns:ac="http://schemas.xmlsoap.org/ws/2006/12/authorization">%s</ac:AdditionalContext>` +
		`</wst:RequestSecurityToken>`

	cases := []struct {
		name    string
		body    []byte
		wantErr string
		want    func(t *testing.T, req *fleet.SoapRequest)
	}{
		{
			name: "discover",
			body: soapWithBody(discover),
			want: func(t *testing.T, req *fleet.SoapRequest) {
				assert.Equal(t, []string{"OnPremise", "Federated"}, req.Body.Discover.Request.AuthPolicies.AuthPolicy)
			},
		},
		{
			name: "enroll",
			body: soapWithBody(strings.Replace(enroll, "%s", contextItems.String(), 1)),
			want: func(t *testing.T, req *fleet.SoapRequest) {
				items := req.Body.RequestSecurityToken.AdditionalContext.ContextItems
				require.Len(t, items, 15)
				assert.Equal(t, "UXInitiated", items[0].Name)
			},
		},
		{
			name: "empty auth policies",
			body: soapWithBody(`<Discover><request><AuthPolicies>` + repeatToFill(`<AuthPolicy/>`, windowsMDMBodyLimit-500) +
				`</AuthPolicies></request></Discover>`),
			wantErr: "too many elements",
		},
		{
			name:    "empty context items",
			body:    soapWithBody(strings.Replace(enroll, "%s", repeatToFill(`<ac:ContextItem/>`, windowsMDMBodyLimit-500), 1)),
			wantErr: "too many elements",
		},
		{
			name:    "unknown elements",
			body:    soapWithBody(repeatToFill(`<x/>`, windowsMDMBodyLimit-500)),
			wantErr: "too many elements",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var req fleet.SoapRequest
			err := UnmarshalSoapRequest(c.body, &req)
			if c.wantErr != "" {
				require.ErrorContains(t, err, c.wantErr)
				_, isBadRequest := errors.AsType[*fleet.BadRequestError](err)
				assert.True(t, isBadRequest, "got %T", err)
				return
			}
			require.NoError(t, err)
			c.want(t, &req)
		})
	}
}

// TestUnmarshalSyncMLBoundsAllocations checks that a body packed with what is costly to decode is rejected for a small part
// of what decoding a device's message of the same size takes, which is over 25 times its size.
func TestUnmarshalSyncMLBoundsAllocations(t *testing.T) {
	manyAttrs := repeatToFill(` a=""`, windowsMDMBodyLimit-500)
	tagsUnderAttrLimit := repeatToFill(`<x`+strings.Repeat(` a=""`, maxXMLAttrsPerTag-1)+`/>`, windowsMDMBodyLimit-500)
	cases := []struct {
		name    string
		body    []byte
		wantErr string
	}{
		// Decoding the whole body allocates over 300 MB.
		{"empty statuses", syncMLWithBody(repeatToFill(`<Status/>`, windowsMDMBodyLimit-500)), "too many elements"},
		// Reading the start tag allocates over 100 MB.
		{"attributes in one start tag", syncMLWithBody(`<Status` + manyAttrs + `/>`), "more than 1000 attributes"},
		// Decoding the whole body allocates over 50 MB.
		{"attributes spread over start tags in Data", syncMLWithBody(`<Results><Item><Data>` +
			tagsUnderAttrLimit + `</Data></Item></Results>`), "too many attributes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			var msg fleet.SyncML
			err := UnmarshalSyncML(c.body, &msg)
			runtime.ReadMemStats(&after)

			require.ErrorContains(t, err, c.wantErr)
			assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(8*len(c.body)))
		})
	}
}

// TestSyncMLListElements checks that every repeated element of fleet.SyncML counts toward the limit, so that a new slice
// field isn't left uncapped.
func TestSyncMLListElements(t *testing.T) {
	found := map[string]struct{}{}
	collectXMLListElements(reflect.TypeFor[fleet.SyncML](), found, map[reflect.Type]bool{})
	require.NotEmpty(t, found)
	for name := range found {
		assert.Contains(t, syncMLListElements, name)
	}
	for name := range syncMLListElements {
		assert.Contains(t, found, name)
	}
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
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if opts != "" && opts != "omitempty" {
			// Attributes, character data, inner XML and comments.
			continue
		}
		if field.Anonymous {
			collectXMLListElements(field.Type, found, seen)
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
