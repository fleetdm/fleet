package service

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Windows MDM Auth uses MD5
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/platform/logging/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NewSoapRequest takes a SOAP request in the form of a byte slice and tries to unmarshal it into a SoapRequest struct.
func NewSoapRequest(request []byte) (fleet.SoapRequest, error) {
	// Sanity check on input
	if len(request) == 0 {
		return fleet.SoapRequest{}, errors.New("soap request is invalid")
	}

	// Unmarshal the XML data from the request into the SoapRequest struct
	var req fleet.SoapRequest
	err := xml.Unmarshal(request, &req)
	if err != nil {
		return req, fmt.Errorf("there was a problem unmarshalling soap request: %v", err)
	}

	// If there was no error, return the SoapRequest and a nil error
	return req, nil
}

func TestValidSoapResponse(t *testing.T) {
	relatesTo := "urn:uuid:0d5a1441-5891-453b-becf-a2e5f6ea3749"
	soapFaultMsg := NewSoapFault(syncml.SoapErrorAuthentication, fleet.MDEDiscovery, errors.New("test"))
	sres, err := NewSoapResponse(&soapFaultMsg, relatesTo)
	require.NoError(t, err)
	outXML, err := xml.MarshalIndent(sres, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	require.Contains(t, string(outXML), fmt.Sprintf("<a:RelatesTo>%s</a:RelatesTo>", relatesTo))
}

func TestInvalidSoapResponse(t *testing.T) {
	relatesTo := "urn:uuid:0d5a1441-5891-453b-becf-a2e5f6ea3749"
	_, err := NewSoapResponse(relatesTo, relatesTo)
	require.Error(t, err)
}

func TestFaultMessageSoapResponse(t *testing.T) {
	targetErrorString := "invalid input request"
	soapFaultMsg := NewSoapFault(syncml.SoapErrorAuthentication, fleet.MDEDiscovery, errors.New(targetErrorString))
	sres, err := NewSoapResponse(&soapFaultMsg, "urn:uuid:0d5a1441-5891-453b-becf-a2e5f6ea3749")
	require.NoError(t, err)
	outXML, err := xml.MarshalIndent(sres, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	require.Contains(t, string(outXML), fmt.Sprintf("<s:text xml:lang=\"en-us\">%s</s:text>", targetErrorString))
}

// func NewRequestSecurityTokenResponseCollection(provisionedToken string) (fleet.RequestSecurityTokenResponseCollection, error) {
func TestRequestSecurityTokenResponseCollectionSoapResponse(t *testing.T) {
	provisionedToken := "provisionedToken"
	reqSecTokenCollectionMsg, err := NewRequestSecurityTokenResponseCollection(provisionedToken)
	require.NoError(t, err)
	sres, err := NewSoapResponse(&reqSecTokenCollectionMsg, "urn:uuid:0d5a1441-5891-453b-becf-a2e5f6ea3749")
	require.NoError(t, err)
	outXML, err := xml.MarshalIndent(sres, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	require.Contains(t, string(outXML), fmt.Sprintf("base64binary\">%s</BinarySecurityToken>", provisionedToken))
}

func TestGetPoliciesResponseSoapResponse(t *testing.T) {
	minKey := "2048"
	getPoliciesMsg, err := NewGetPoliciesResponse(minKey, "10", "20")
	require.NoError(t, err)
	sres, err := NewSoapResponse(&getPoliciesMsg, "urn:uuid:0d5a1441-5891-453b-becf-a2e5f6ea3749")
	require.NoError(t, err)
	outXML, err := xml.MarshalIndent(sres, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	require.Contains(t, string(outXML), fmt.Sprintf("<minimalKeyLength>%s</minimalKeyLength>", minKey))
}

func TestValidSoapRequestWithDiscoverMsg(t *testing.T) {
	requestBytes := []byte(`
	<s:Envelope xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:s="http://www.w3.org/2003/05/soap-envelope">
	<s:Header>
		<a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/management/2012/01/enrollment/IDiscoveryService/Discover</a:Action>
		<a:MessageID>urn:uuid:748132ec-a575-4329-b01b-6171a9cf8478</a:MessageID>
		<a:ReplyTo>
		<a:Address>http://www.w3.org/2005/08/addressing/anonymous</a:Address>
		</a:ReplyTo>
		<a:To s:mustUnderstand="1">https://mdmwindows.com:443/EnrollmentServer/Discovery.svc</a:To>
	</s:Header>
	<s:Body>
		<Discover xmlns="http://schemas.microsoft.com/windows/management/2012/01/enrollment">
		<request xmlns:i="http://www.w3.org/2001/XMLSchema-instance">
			<EmailAddress>demo@mdmwindows.com</EmailAddress>
			<RequestVersion>5.0</RequestVersion>
			<DeviceType>CIMClient_Windows</DeviceType>
			<ApplicationVersion>6.2.9200.2965</ApplicationVersion>
			<OSEdition>48</OSEdition>
			<AuthPolicies>
			<AuthPolicy>OnPremise</AuthPolicy>
			<AuthPolicy>Federated</AuthPolicy>
			</AuthPolicies>
		</request>
		</Discover>
	</s:Body>
	</s:Envelope>
		  `)

	req, err := NewSoapRequest(requestBytes)
	require.NoError(t, err)
	err = req.IsValidDiscoveryMsg()
	require.NoError(t, err)
}

func TestInvalidSoapRequestWithDiscoverMsg(t *testing.T) {
	requestBytes := []byte(`
	<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:u="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd" xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:wst="http://docs.oasis-open.org/ws-sx/ws-trust/200512" xmlns:ac="http://schemas.xmlsoap.org/ws/2006/12/authorization">
	<s:Header>
		<a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/pki/2009/01/enrollment/RST/wstep</a:Action>
		<a:MessageID>urn:uuid:0d5a1441-5891-453b-becf-a2e5f6ea3749</a:MessageID>
		<a:ReplyTo>
		<a:Address>http://www.w3.org/2005/08/addressing/anonymous</a:Address>
		</a:ReplyTo>
		<a:To s:mustUnderstand="1">https://mdmwindows.com/EnrollmentServer/Enrollment.svc</a:To>
		<wsse:Security s:mustUnderstand="1">
		<wsse:BinarySecurityToken ValueType="http://schemas.microsoft.com/5.0.0.0/ConfigurationManager/Enrollment/DeviceEnrollmentUserToken" EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd#base64binary">aGVsbG93b3JsZA==</wsse:BinarySecurityToken>
		</wsse:Security>
	</s:Header>
	<s:Body>
		<wst:RequestSecurityToken>
		<wst:TokenType>http://schemas.microsoft.com/5.0.0.0/ConfigurationManager/Enrollment/DeviceEnrollmentToken</wst:TokenType>
		<wst:RequestType>http://docs.oasis-open.org/ws-sx/ws-trust/200512/Issue</wst:RequestType>
		<wsse:BinarySecurityToken ValueType="http://schemas.microsoft.com/windows/pki/2009/01/enrollment#PKCS10" EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd#base64binary">MIICzjCCAboCAQAwSzFJMEcGA1UEAxNAMkI5QjUyQUMtREYzOC00MTYxLTgxNDItRjRCMUUwIURCMjU3QzNBMDg3NzhGNEZCNjFFMjc0OTA2NkMxRjI3ADCCASIwDQYJKoZIhvcNAQEBBQADggEPADCCAQoCggEBAKogsEpbKL8fuXpTNAE5RTZim8JO5CCpxj3z+SuWabs/s9Zse6RziKr12R4BXPiYE1zb8god4kXxet8x3ilGqAOoXKkdFTdNkdVa23PEMrIZSX5MuQ7mwGtctayARxmDvsWRF/icxJbqSO+bYIKvuifesOCHW2cJ1K+JSKijTMik1N8NFbLi5fg1J+xImT9dW1z2fLhQ7SNEMLosUPHsbU9WKoDBfnPsLHzmhM2IMw+5dICZRoxHZalh70FefBk0XoT8b6w4TIvc8572TyPvvdwhc5o/dvyR3nAwTmJpjBs1YhJfSdP+EBN1IC2T/i/mLNUuzUSC2OwiHPbZ6MMr/hUCAwEAAaBCMEAGCSqGSIb3DQEJDjEzMDEwLwYKKwYBBAGCN0IBAAQhREIyNTdDM0EwODc3OEY0RkI2MUUyNzQ5MDY2QzFGMjcAMAkGBSsOAwIdBQADggEBACQtxyy74sCQjZglwdh/Ggs6ofMvnWLMq9A9rGZyxAni66XqDUoOg5PzRtSt+Gv5vdLQyjsBYVzo42W2HCXLD2sErXWwh/w0k4H7vcRKgEqv6VYzpZ/YRVaewLYPcqo4g9NoXnbW345OPLwT3wFvVR5v7HnD8LB2wHcnMu0fAQORgafCRWJL1lgw8VZRaGw9BwQXCF/OrBNJP1ivgqtRdbSoH9TD4zivlFFa+8VDz76y2mpfo0NbbD+P0mh4r0FOJan3X9bLswOLFD6oTiyXHgcVSzLN0bQ6aQo0qKp3yFZYc8W4SgGdEl07IqNquKqJ/1fvmWxnXEbl3jXwb1efhbM=</wsse:BinarySecurityToken>
		<ac:AdditionalContext xmlns="http://schemas.xmlsoap.org/ws/2006/12/authorization">
			<ac:ContextItem Name="UXInitiated">
			<ac:Value>false</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="HWDevID">
			<ac:Value>BF2D12A95AE42E47D58465E9A71336CAF33FCCAD3088F140F4D50B371FB2256F</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="Locale">
			<ac:Value>en-US</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="TargetedUserLoggedIn">
			<ac:Value>true</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="OSEdition">
			<ac:Value>48</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="DeviceName">
			<ac:Value>DESKTOP-0C89RC0</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="MAC">
			<ac:Value>00-0C-29-7B-4E-4C</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="MAC">
			<ac:Value>00-0C-29-7B-4E-56</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="DeviceID">
			<ac:Value>DB257C3A08778F4FB61E2749066C1F27</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="EnrollmentType">
			<ac:Value>Full</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="DeviceType">
			<ac:Value>CIMClient_Windows</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="OSVersion">
			<ac:Value>10.0.19045.2965</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="ApplicationVersion">
			<ac:Value>10.0.19045.2965</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="NotInOobe">
			<ac:Value>false</ac:Value>
			</ac:ContextItem>
			<ac:ContextItem Name="RequestVersion">
			<ac:Value>5.0</ac:Value>
			</ac:ContextItem>
		</ac:AdditionalContext>
		</wst:RequestSecurityToken>
	</s:Body>
	</s:Envelope>
		  `)

	req, err := NewSoapRequest(requestBytes)
	require.NoError(t, err)
	err = req.IsValidDiscoveryMsg()
	require.Error(t, err)
}

// TestRejectUnsupportedAuth verifies that a policy/enroll request following the OnPremise auth policy with a
// <wsse:UsernameToken> (username + plaintext password) is turned into an actionable fault, while other token errors pass
// through unchanged.
func TestRejectUnsupportedAuth(t *testing.T) {
	sentinel := errors.New("binarySecurityToken is empty")

	header := func(security string) []byte {
		return []byte(`
			<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">
			<s:Header>
				<a:Action s:mustUnderstand="1">http://schemas.microsoft.com/windows/pki/2009/01/enrollmentpolicy/IPolicy/GetPolicies</a:Action>
				<a:MessageID>urn:uuid:148132ec-a575-4322-b01b-6172a9cf8478</a:MessageID>
				<a:To s:mustUnderstand="1">https://mdmwindows.com/EnrollmentServer/Policy.svc</a:To>` + security + `
			</s:Header>
			</s:Envelope>`)
	}

	const secretPassword = "SuperSecret-PlaintextPassword"
	usernameToken := `
				<wsse:Security s:mustUnderstand="1">
					<wsse:UsernameToken>
						<wsse:Username>user@example.com</wsse:Username>
						<wsse:Password>` + secretPassword + `</wsse:Password>
					</wsse:UsernameToken>
				</wsse:Security>`
	binarySecurityToken := `
				<wsse:Security s:mustUnderstand="1">
					<wsse:BinarySecurityToken ValueType="` + syncml.BinarySecurityAzureEnroll + `" EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd#base64binary">dG9rZW4=</wsse:BinarySecurityToken>
				</wsse:Security>`
	// A present-but-empty BinarySecurityToken element (ValueType/EncodingType set, no content) is a genuine empty-token
	// error, not OnPremise auth, so it must keep the original "binarySecurityToken is empty" error.
	emptyBinarySecurityToken := `
				<wsse:Security s:mustUnderstand="1">
					<wsse:BinarySecurityToken ValueType="` + syncml.BinarySecurityAzureEnroll + `" EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd#base64binary"></wsse:BinarySecurityToken>
				</wsse:Security>`

	testCases := []struct {
		name              string
		security          string
		wantActionableMsg bool
	}{
		{name: "username/password (OnPremise) is rejected with actionable message", security: usernameToken, wantActionableMsg: true},
		{name: "binary security token passes the original error through", security: binarySecurityToken, wantActionableMsg: false},
		{name: "present-but-empty binary security token passes the original error through", security: emptyBinarySecurityToken, wantActionableMsg: false},
		{name: "missing security header passes the original error through", security: "", wantActionableMsg: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			raw := header(tc.security)
			req, err := NewSoapRequest(raw)
			require.NoError(t, err)
			req.Raw = raw // DecodeBody populates Raw in production; the NewSoapRequest test helper does not.

			got := rejectUnsupportedAuth(&req, sentinel)

			if tc.wantActionableMsg {
				require.Contains(t, got.Error(), "is not supported")
				require.Contains(t, got.Error(), "Microsoft Entra ID")
				// The plaintext password must never be echoed back into the fault (and therefore the logs).
				require.NotContains(t, got.Error(), secretPassword)
			} else {
				require.Equal(t, sentinel, got)
			}
		})
	}
}

func TestProvisioningDocGeneration(t *testing.T) {
	deviceIdentityFingerprint := "031336C933CC7E228B88880D78824FB2909A0A2F"
	serverIdentityFingerprint := "F9A4F20FC50D990FDD0E3DB9AFCBF401818D5462"

	// Preparing the WAP Provisioning Doc response
	certStoreData := NewCertStoreProvisioningData(
		"full",
		deviceIdentityFingerprint,
		[]byte{0x1, 0x2, 0x3},
		serverIdentityFingerprint,
		[]byte{0x4, 0x5, 0x6})

	// Preparing the WAP Provisioning Doc response
	appConfigData := NewApplicationProvisioningData(microsoft_mdm.MDE2EnrollPath, "testuser", "testpassword")
	appDMClientData := NewDMClientProvisioningData()
	provDoc := NewProvisioningDoc(certStoreData, appConfigData, appDMClientData)

	outXML, err := xml.MarshalIndent(provDoc, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	require.Contains(t, string(outXML), deviceIdentityFingerprint)
	require.Contains(t, string(outXML), serverIdentityFingerprint)
	require.Contains(t, string(outXML), microsoft_mdm.MDE2EnrollPath)
	require.Contains(t, string(outXML), "testuser")
	require.Contains(t, string(outXML), "testpassword")
}

func TestValidSyncMLCmdStatus(t *testing.T) {
	testMsgRef := "testmsgref"
	testCmdRef := "testcmdref"
	testCmdOrig := "testcmdorig"
	testStatusCode := "teststatuscode"
	cmdMsg := NewSyncMLCmdStatus(testMsgRef, testCmdRef, testCmdOrig, testStatusCode)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdStatus, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<MsgRef>%s</MsgRef>", testMsgRef))
	require.Contains(t, payload, fmt.Sprintf("<CmdRef>%s</CmdRef>", testCmdRef))
	require.Contains(t, payload, fmt.Sprintf("<Cmd>%s</Cmd>", testCmdOrig))
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testStatusCode))
}

func TestValidNewSyncMLCmdGet(t *testing.T) {
	testOmaURI := "testuri"
	cmdMsg := newSyncMLNoFormat(fleet.CmdGet, testOmaURI)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdGet, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testOmaURI))
}

func TestValidNewSyncMLCmdBool(t *testing.T) {
	testOmaURI := "testuri"
	testData := "testdata"
	cmdMsg := newSyncMLCmdBool(fleet.CmdReplace, testOmaURI, testData)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdReplace, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testOmaURI))
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testData))
	require.Contains(t, payload, "<Type xmlns=\"syncml:metinf\">text/plain</Type>")
	require.Contains(t, payload, "<Format xmlns=\"syncml:metinf\">bool</Format>")
}

func TestValidNewSyncMLCmdInt(t *testing.T) {
	testOmaURI := "testuri"
	testData := "testdata"
	cmdMsg := newSyncMLCmdInt(fleet.CmdReplace, testOmaURI, testData)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdReplace, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testOmaURI))
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testData))
	require.Contains(t, payload, "<Type xmlns=\"syncml:metinf\">text/plain</Type>")
	require.Contains(t, payload, "<Format xmlns=\"syncml:metinf\">int</Format>")
}

func TestValidSyncMLCmdText(t *testing.T) {
	testOmaURI := "testuri"
	testData := "testdata"
	cmdMsg := newSyncMLCmdText(fleet.CmdReplace, testOmaURI, testData)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdReplace, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testOmaURI))
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testData))
	require.Contains(t, payload, "<Type xmlns=\"syncml:metinf\">text/plain</Type>")
	require.Contains(t, payload, "<Format xmlns=\"syncml:metinf\">chr</Format>")
}

func TestSyncMLCmdTextEscapesXMLMetacharacters(t *testing.T) {
	t.Parallel()
	cmdMsg := newSyncMLCmdText(fleet.CmdReplace, "testuri", `AT&T <Reader>`)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	payload := string(outXML)

	// The marshaled XML must be well-formed (parseable) and carry escaped entities, not raw metacharacters. A raw
	// "&"/"<" here would make xml.Unmarshal fail, which is exactly the device-side rejection we are preventing.
	require.NoError(t, xml.Unmarshal(outXML, new(fleet.SyncMLCmd)), "escaped command must be well-formed XML")
	require.Contains(t, payload, "AT&amp;T")
	require.Contains(t, payload, "&lt;Reader&gt;")
	require.NotContains(t, payload, "AT&T", "raw ampersand must not appear unescaped")
}

func TestWindowsTOSRedirectURIAllowed(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		redirectURI string
		want        bool
	}{
		// Legitimate Autopilot/Entra broker callback and browser-based federated flows.
		{"ms-appx-web broker callback", "ms-appx-web://Microsoft.AAD.BrokerPlugin", true},
		{"ms-appx-web mixed case scheme", "MS-APPX-WEB://Microsoft.AAD.BrokerPlugin", true},
		{"ms-aadj-redir OOBE callback", "ms-aadj-redir://auth/mdm", true},
		{"ms-aadj-redir mixed case scheme", "MS-AADJ-REDIR://auth/mdm", true},
		{"https url", "https://enroll.example.com/continue", true},

		// Script-executing schemes must be rejected (issue #16880).
		{"javascript scheme", "javascript:console.log(424281957)//", false},
		{"javascript mixed case scheme", "JavaScript:alert(1)", false},
		{"data scheme", "data:text/html,<script>alert(1)</script>", false},
		{"vbscript scheme", "vbscript:msgbox(1)", false},

		// Other schemes and malformed/scheme-less values are rejected by the allow-list.
		{"http scheme", "http://enroll.example.com/continue", false},
		{"empty", "", false},
		{"scheme-less relative", "Microsoft.AAD.BrokerPlugin", false},
		{"leading space before javascript", " javascript:alert(1)", false},
		{"control character in scheme", "java\tscript:alert(1)", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, windowsTOSRedirectURIAllowed(tc.redirectURI))
		})
	}
}

func TestGetMDMWindowsTOSContent(t *testing.T) {
	if !hasBuildTag("full") {
		t.Skip("This test requires running with -tags full")
	}

	svc, _ := newTestService(t, new(mock.DataStore), nil, nil)
	render := func(t *testing.T, serveCSP bool, redirectURI string) (string, http.Header) {
		var content string
		var err error
		h := endpointer.BrowserSecurityHeadersHandler(serveCSP, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			content, err = svc.GetMDMWindowsTOSContent(r.Context(), redirectURI, "req-id")
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		require.NoError(t, err)
		return content, rec.Header()
	}

	for _, tc := range []struct {
		name        string
		redirectURI string
	}{
		{"ms-appx-web", "ms-appx-web://Microsoft.AAD.BrokerPlugin"},
		{"ms-aadj-redir", "ms-aadj-redir://auth/mdm"},
		{"https", "https://enroll.example.com/continue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, _ := render(t, true, tc.redirectURI)
			require.Contains(t, content, `href="`+tc.redirectURI+`?IsAccepted=true&amp;OpaqueBlob=req-id"`)
			// CSP blocks inline scripts and event handlers, so accepting must not rely on them.
			require.NotContains(t, content, "<script")
			require.NotContains(t, strings.ToLower(content), "onclick")
		})
	}

	t.Run("CSP enabled", func(t *testing.T) {
		content, header := render(t, true, "ms-aadj-redir://auth/mdm")
		nonce := regexp.MustCompile(`style-src 'self' 'nonce-([^']+)'`).FindStringSubmatch(header.Get("Content-Security-Policy"))
		require.Len(t, nonce, 2)
		require.Contains(t, content, `<style nonce="`+nonce[1]+`">`)
	})

	t.Run("CSP disabled", func(t *testing.T) {
		content, header := render(t, false, "ms-aadj-redir://auth/mdm")
		require.Empty(t, header.Get("Content-Security-Policy"))
		require.Contains(t, content, `<style nonce="disabled">`)
	})
}

func TestValidSyncMLCmdXml(t *testing.T) {
	testOmaURI := "testuri"
	testData := "testdata"
	cmdMsg := newSyncMLCmdXml(fleet.CmdReplace, testOmaURI, testData)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdReplace, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testOmaURI))
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testData))
	require.Contains(t, payload, "<Type xmlns=\"syncml:metinf\">text/plain</Type>")
	require.Contains(t, payload, "<Format xmlns=\"syncml:metinf\">xml</Format>")
}

func TestValidSyncMLCmdAlert(t *testing.T) {
	testData := "1234"
	cmdMsg := newSyncMLNoItem(fleet.CmdAlert, testData)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdAlert, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testData))
}

func TestValidSyncMLCmd(t *testing.T) {
	testCmdSource := "testcmdsource"
	testCmdTarget := "testcmdtarget"
	testCmdDataType := "testcmddatatype"
	testCmdDataFormat := "testchr"
	testCmdDataValue := "testdata"
	cmdMsg := NewSyncMLCmd(fleet.CmdReplace, testCmdSource, testCmdTarget, testCmdDataType, testCmdDataFormat, testCmdDataValue)
	outXML, err := xml.MarshalIndent(cmdMsg, "", "  ")
	require.NoError(t, err)
	require.NotEmpty(t, outXML)
	payload := string(outXML)
	err = checkWrappedSyncMLCmd(fleet.CmdReplace, payload)
	require.NoError(t, err)
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testCmdSource))
	require.Contains(t, payload, fmt.Sprintf("<LocURI>%s</LocURI>", testCmdTarget))
	require.Contains(t, payload, fmt.Sprintf("<Data>%s</Data>", testCmdDataValue))
	require.Contains(t, payload, fmt.Sprintf("<Type xmlns=\"syncml:metinf\">%s</Type>", testCmdDataType))
	require.Contains(t, payload, fmt.Sprintf("<Format xmlns=\"syncml:metinf\">%s</Format>", testCmdDataFormat))
}

// checkWrappedSyncMLCmd checks that the payload is wrapped in the given tag.
func checkWrappedSyncMLCmd(tag string, data string) error {
	trimmedData := strings.TrimSpace(data)
	openTag := fmt.Sprintf("<%s>", tag)
	closeTag := fmt.Sprintf("</%s>", tag)
	if !strings.HasPrefix(trimmedData, openTag) || !strings.HasSuffix(trimmedData, closeTag) {
		return fmt.Errorf("payload is not wrapped in %s%s", openTag, closeTag)
	}
	return nil
}

func TestBuildCommandFromProfileBytes(t *testing.T) {
	t.Run("fail unmarshalling xml", func(t *testing.T) {
		cmd, err := buildCommandFromProfileBytes([]byte("<Replace></Add>"), "")
		require.Nil(t, cmd)
		require.ErrorContains(t, err, "unmarshalling profile")
	})

	t.Run("non atomic profile", func(t *testing.T) {
		// build and generate a command
		cmd, err := buildCommandFromProfileBytes(syncMLForTest("foo/bar"), "uuid-1")
		require.Nil(t, err)
		require.Equal(t, "uuid-1", cmd.CommandUUID)
		require.Empty(t, cmd.TargetLocURI)

		cmds, err := fleet.UnmarshallMultiTopLevelXMLProfile(cmd.RawCommand)
		require.NoError(t, err)

		replaceCommandsSeen := 0
		firstReplaceCmdID := ""
		for _, cmdXML := range cmds {
			if cmdXML.XMLName.Local == fleet.CmdReplace {
				replaceCommandsSeen++
				require.NotEmpty(t, cmdXML.CmdID.Value)
				firstReplaceCmdID = cmdXML.CmdID.Value // This works because we only expect one
			}
		}
		require.EqualValues(t, 1, replaceCommandsSeen)
		// generated xml contains additional comments about CmdID
		require.Equal(
			t,
			fmt.Sprintf(`<Add><!-- CmdID generated by Fleet --><CmdID>uuid-1</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Add><Replace><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Replace>`, firstReplaceCmdID),
			string(cmd.RawCommand),
		)

		// build and generate a second command with the same syncml
		cmd, err = buildCommandFromProfileBytes(syncMLForTestWithExec("foo/bar"), "uuid-2")
		require.Nil(t, err)
		require.Equal(t, "uuid-2", cmd.CommandUUID)
		require.Empty(t, cmd.TargetLocURI)
		cmds, err = fleet.UnmarshallMultiTopLevelXMLProfile(cmd.RawCommand)
		require.NoError(t, err)

		replaceCommandsSeen = 0
		secondReplaceCmdID := ""
		secondExecCmdID := ""
		for _, cmdXML := range cmds {
			if cmdXML.XMLName.Local == fleet.CmdReplace {
				replaceCommandsSeen++
				require.NotEmpty(t, cmdXML.CmdID.Value)
				secondReplaceCmdID = cmdXML.CmdID.Value // This works because we only expect one
			} else if cmdXML.XMLName.Local == fleet.CmdExec {
				require.NotEmpty(t, cmdXML.CmdID.Value)
				secondExecCmdID = cmdXML.CmdID.Value
			}
		}
		require.EqualValues(t, 1, replaceCommandsSeen)
		require.NotEqualValues(t, "", secondReplaceCmdID)
		// generated xml contains additional comments about CmdID
		require.Equal(
			t,
			fmt.Sprintf(`<Add><!-- CmdID generated by Fleet --><CmdID>uuid-2</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Add><Replace><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Replace><Exec><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Exec>`, secondReplaceCmdID, secondExecCmdID),
			string(cmd.RawCommand),
		)

		// uuids of replaces are different
		require.NotEqual(t, firstReplaceCmdID, secondReplaceCmdID)
	})

	t.Run("atomic profile", func(t *testing.T) {
		// build and generate a command
		cmd, err := buildCommandFromProfileBytes(atomicSyncMLForTest("foo/bar"), "uuid-1")
		require.Nil(t, err)
		require.Equal(t, "uuid-1", cmd.CommandUUID)
		require.Empty(t, cmd.TargetLocURI)

		syncOne := new(fleet.SyncMLCmd)
		err = xml.Unmarshal(cmd.RawCommand, syncOne)
		require.NoError(t, err)
		require.Len(t, syncOne.ReplaceCommands, 1)
		require.NotEmpty(t, syncOne.ReplaceCommands[0].CmdID.Value)
		// generated xml contains additional comments about CmdID
		require.Equal(
			t,
			fmt.Sprintf(`<Atomic><!-- CmdID generated by Fleet --><CmdID>uuid-1</CmdID><Replace><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Replace><Add><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Add></Atomic>`, syncOne.ReplaceCommands[0].CmdID.Value, syncOne.AddCommands[0].CmdID.Value),
			string(cmd.RawCommand),
		)

		// build and generate a second command with the same syncml
		cmd, err = buildCommandFromProfileBytes(atomicSyncMLForTestWithExec("foo/bar"), "uuid-2")
		require.Nil(t, err)
		require.Equal(t, "uuid-2", cmd.CommandUUID)
		require.Empty(t, cmd.TargetLocURI)
		syncTwo := new(fleet.SyncMLCmd)
		err = xml.Unmarshal(cmd.RawCommand, syncTwo)
		require.NoError(t, err)
		require.Len(t, syncTwo.ReplaceCommands, 1)
		require.NotEmpty(t, syncTwo.ReplaceCommands[0].CmdID.Value)
		// generated xml contains additional comments about CmdID
		require.Equal(
			t,
			fmt.Sprintf(`<Atomic><!-- CmdID generated by Fleet --><CmdID>uuid-2</CmdID><Replace><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Replace><Add><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Add><Exec><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>foo/bar</LocURI></Target></Item></Exec></Atomic>`, syncTwo.ReplaceCommands[0].CmdID.Value, syncTwo.AddCommands[0].CmdID.Value, syncTwo.ExecCommands[0].CmdID.Value),
			string(cmd.RawCommand),
		)

		// uuids of replaces are different
		require.NotEqual(t, syncOne.ReplaceCommands[0].CmdID.Value, syncTwo.ReplaceCommands[0].CmdID.Value)
	})

	t.Run("SCEP profiles", func(t *testing.T) {
		// build and generate a command
		scepCmdWithAtomic, err := buildCommandFromProfileBytes(atomicSyncMLForTest("/Vendor/MSFT/ClientCertificateInstall/SCEP"), "uuid-1")
		require.Nil(t, err)
		require.Equal(t, "uuid-1", scepCmdWithAtomic.CommandUUID)
		require.Empty(t, scepCmdWithAtomic.TargetLocURI)
		syncTwo := new(fleet.SyncMLCmd)
		err = xml.Unmarshal(scepCmdWithAtomic.RawCommand, syncTwo)
		require.NoError(t, err)

		expectedString := "<Atomic><!-- CmdID generated by Fleet --><CmdID>uuid-1</CmdID><Replace><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>/Vendor/MSFT/ClientCertificateInstall/SCEP</LocURI></Target></Item></Replace><Add><!-- CmdID generated by Fleet --><CmdID>%s</CmdID><Item><Target><LocURI>/Vendor/MSFT/ClientCertificateInstall/SCEP</LocURI></Target></Item></Add></Atomic>"
		require.Equal(
			t,
			fmt.Sprintf(expectedString, syncTwo.ReplaceCommands[0].CmdID.Value, syncTwo.AddCommands[0].CmdID.Value),
			string(scepCmdWithAtomic.RawCommand),
		)

		scepCmdWithoutAtomic, err := buildCommandFromProfileBytes(syncMLForTest("/Vendor/MSFT/ClientCertificateInstall/SCEP"), "uuid-1")
		require.Nil(t, err)
		require.Equal(t, "uuid-1", scepCmdWithoutAtomic.CommandUUID)
		require.Empty(t, scepCmdWithoutAtomic.TargetLocURI)
		syncTwo = new(fleet.SyncMLCmd)
		err = xml.Unmarshal(scepCmdWithAtomic.RawCommand, syncTwo)
		require.NoError(t, err)

		require.Equal(
			t,
			fmt.Sprintf(expectedString, syncTwo.ReplaceCommands[0].CmdID.Value, syncTwo.AddCommands[0].CmdID.Value),
			string(scepCmdWithAtomic.RawCommand),
		)
	})

	t.Run("scope-less SCEP profile is wrapped in Atomic", func(t *testing.T) {
		scepLocURI := "Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/ServerURL"
		cmd, err := buildCommandFromProfileBytes(syncMLForTest(scepLocURI), "uuid-scopeless")
		require.NoError(t, err)
		require.Contains(t, string(cmd.RawCommand), "<Atomic>")

		// A non-wrapped profile unmarshalls into a single top-level command; only an <Atomic> wrapper populates both nested
		// command slices, so this is a definitive check that the scope-less SCEP profile was wrapped.
		wrapped := new(fleet.SyncMLCmd)
		require.NoError(t, xml.Unmarshal(cmd.RawCommand, wrapped))
		require.Len(t, wrapped.ReplaceCommands, 1)
		require.Len(t, wrapped.AddCommands, 1)
	})
}

func syncMLForTest(locURI string) []byte {
	return []byte(fmt.Sprintf(`
<Add>
  <Item>
    <Target>
      <LocURI>%s</LocURI>
    </Target>
  </Item>
</Add>
<Replace>
  <Item>
    <Target>
      <LocURI>%s</LocURI>
    </Target>
  </Item>
</Replace>`, locURI, locURI))
}

func atomicSyncMLForTest(locURI string) []byte {
	data := syncMLForTest(locURI)
	return fmt.Appendf([]byte{}, `
<Atomic>%s</Atomic>`, data)
}

func syncMLForTestWithExec(locURI string) []byte {
	return []byte(fmt.Sprintf(`
<Add>
  <Item>
    <Target>
      <LocURI>%s</LocURI>
    </Target>
  </Item>
</Add>
<Replace>
  <Item>
    <Target>
      <LocURI>%s</LocURI>
    </Target>
  </Item>
</Replace>
<Exec>
  <Item>
    <Target>
	  <LocURI>%s</LocURI>
	</Target>
  </Item>
</Exec>`, locURI, locURI, locURI))
}

func atomicSyncMLForTestWithExec(locURI string) []byte {
	data := syncMLForTestWithExec(locURI)
	return fmt.Appendf([]byte{}, `
<Atomic>%s</Atomic>`, data)
}

// stubFleetWindowsProfileEnsure stubs the read made by ensureFleetWindowsProfiles, which ReconcileWindowsProfiles runs before the
// reconcile pass, for tests that exercise the pass rather than the ensure step.
func stubFleetWindowsProfileEnsure(ds *mock.Store) {
	ds.ListMDMWindowsConfigProfilesByNameFunc = func(ctx context.Context, name string) ([]*fleet.MDMWindowsConfigProfile, error) {
		return nil, nil
	}
}

// Setups a reconciler test run by mocking required datastore methods, for a single profile pending installation.
// Use $FLEET_VAR_HOST_UUID in the profile SyncML to simulate error in profile variable processing flow.
func setupReconcilerTest(ds *mock.Store, hostToProfile map[string]*fleet.MDMWindowsConfigProfile) (capturedUpdates *[]*fleet.MDMWindowsBulkUpsertHostProfilePayload, managedCerts *[]*fleet.MDMManagedCertificate) {
	// Cursor stubs: tests don't care about cursor state, just need the
	// reconciler not to panic on the calls.
	ds.GetMDMWindowsReconcileCursorFunc = func(ctx context.Context) (string, error) {
		return "", nil
	}
	ds.SetMDMWindowsReconcileCursorFunc = func(ctx context.Context, cursor string) error {
		return nil
	}
	stubFleetWindowsProfileEnsure(ds)

	// The cron's batched path loads a snapshot (hosts + profiles + current state) per window and computes install/remove deltas in
	// memory. Return every host from hostToProfile in a single window, each paired with its profile under a unique team_id so
	// ComputeWindowsReconcileDeltas maps each host to exactly its mapped profile (regardless of whether two hosts share a profile).
	// Empty current state => every mapped profile is a fresh install, matching the legacy listInstall fixture. The `after != ""`
	// guard keeps these single-tick tests from looping (everything is delivered in the first window).
	ds.GetWindowsProfileReconcileSnapshotFunc = func(ctx context.Context, after string, batch int) (
		[]*fleet.WindowsHostReconcileInfo,
		[]*fleet.WindowsProfileForReconcile,
		map[uint]map[uint]struct{},
		map[string][]*fleet.MDMWindowsProfilePayload,
		error,
	) {
		if after != "" {
			return nil, nil, nil, nil, nil
		}
		// Emit ONE profile row per unique ProfileUUID (the real snapshot is profile-scoped, not per-host). Each unique profile gets its
		// own team, and every host that maps to that profile is placed in that team, so ComputeWindowsReconcileDeltas fans the single
		// profile out to all its hosts, exercising shared-profile grouping the way production does. Hosts are returned ascending by UUID
		// to match `ORDER BY h.uuid`.
		hostUUIDs := make([]string, 0, len(hostToProfile))
		for hostUUID := range hostToProfile {
			hostUUIDs = append(hostUUIDs, hostUUID)
		}
		sort.Strings(hostUUIDs)
		teamByProfile := make(map[string]uint, len(hostToProfile))
		var hosts []*fleet.WindowsHostReconcileInfo
		var profiles []*fleet.WindowsProfileForReconcile
		var nextHostID uint
		for _, hostUUID := range hostUUIDs {
			profile := hostToProfile[hostUUID]
			tid, ok := teamByProfile[profile.ProfileUUID]
			if !ok {
				tid = uint(len(teamByProfile) + 1)
				teamByProfile[profile.ProfileUUID] = tid
				profiles = append(profiles, &fleet.WindowsProfileForReconcile{
					ProfileUUID: profile.ProfileUUID,
					ProfileName: profile.Name,
					TeamID:      tid,
				})
			}
			nextHostID++
			hostID, teamID := nextHostID, tid
			hosts = append(hosts, &fleet.WindowsHostReconcileInfo{HostID: hostID, UUID: hostUUID, TeamID: &teamID})
		}
		return hosts, profiles, nil, map[string][]*fleet.MDMWindowsProfilePayload{}, nil
	}

	ds.GetMDMWindowsProfilesContentsFunc = func(ctx context.Context, profileUUIDs []string) (map[string]fleet.MDMWindowsProfileContents, error) {
		profileContentsMap := make(map[string]fleet.MDMWindowsProfileContents)
		for _, profile := range hostToProfile {
			profileContentsMap[profile.ProfileUUID] = fleet.MDMWindowsProfileContents{
				SyncML:   profile.SyncML,
				Checksum: []byte("test-checksum"),
			}
		}
		return profileContentsMap, nil
	}

	ds.MDMWindowsBulkInsertCommandsFunc = func(ctx context.Context, cmds []*fleet.MDMWindowsCommand) error {
		return nil
	}
	ds.MDMWindowsEnqueueCommandAndUpsertHostProfilesFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		return nil
	}

	// Modify-install delete pass: default to no retained prior content (no LocURIs removed) and a no-op enqueue, so reconcile tests
	// that don't exercise edited-profile <Delete> generation don't nil-panic. Tests covering it can override these.
	ds.GetWindowsMDMProfilePriorContentsFunc = func(ctx context.Context, keys []fleet.MDMWindowsProfileVersionKey) ([]fleet.MDMWindowsProfilePriorContent, error) {
		return nil, nil
	}
	ds.MDMWindowsInsertCommandForHostUUIDsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand) error {
		return nil
	}

	// Default: every requested profile still exists. Tests that want to
	// exercise the deletion-race guard can override this with their own Func.
	ds.GetExistingMDMWindowsProfileUUIDsFunc = func(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error) {
		out := make(map[string]struct{}, len(profileUUIDs))
		for _, u := range profileUUIDs {
			out[u] = struct{}{}
		}
		return out, nil
	}

	capturedUpdates = &[]*fleet.MDMWindowsBulkUpsertHostProfilePayload{}
	ds.BulkUpsertMDMWindowsHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		*capturedUpdates = append(*capturedUpdates, payload...)
		return nil
	}

	ds.GetMDMWindowsBitLockerSummaryFunc = func(ctx context.Context, teamID *uint) (*fleet.MDMWindowsBitLockerSummary, error) {
		return &fleet.MDMWindowsBitLockerSummary{}, nil
	}

	// Default every host to a live user context, so the user-scope gate is a no-op unless a test opts in. Only called at
	// all when a profile in the batch is user-scoped.
	ds.GetMDMWindowsUserContextByHostUUIDFunc = func(ctx context.Context, hostUUIDs []string) (map[string]fleet.WindowsEnrollmentUserContext, error) {
		out := make(map[string]fleet.WindowsEnrollmentUserContext, len(hostUUIDs))
		signedIn := fleet.WindowsMDMLoginStatusUser
		for _, hostUUID := range hostUUIDs {
			out[hostUUID] = fleet.WindowsEnrollmentUserContext{
				HostUUID:        hostUUID,
				EnrollUserID:    "user@example.com",
				LastLoginStatus: &signedIn,
			}
		}
		return out, nil
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			MDM: fleet.MDM{
				WindowsEnabledAndConfigured: true,
			},
		}, nil
	}

	ds.BulkDeleteMDMWindowsHostsConfigProfilesFunc = func(ctx context.Context, payload []*fleet.MDMWindowsProfilePayload) error {
		return nil
	}

	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{
			CustomScepProxy: []fleet.CustomSCEPProxyCA{},
		}, nil
	}

	managedCerts = &[]*fleet.MDMManagedCertificate{}
	ds.BulkUpsertMDMManagedCertificatesFunc = func(ctx context.Context, payload []*fleet.MDMManagedCertificate) error {
		*managedCerts = payload
		return nil
	}

	return capturedUpdates, managedCerts
}

func TestProcessClientEventAlertLoginStatus(t *testing.T) {
	// alertWithLoginStatus builds the device event alert Windows sends in the first message of every session.
	alertWithLoginStatus := func(value string) fleet.ProtoCmdOperation {
		alertType := syncml.AlertTypeLoginStatus
		return fleet.ProtoCmdOperation{
			Verb: fleet.CmdAlert,
			Cmd: fleet.SyncMLCmd{
				Data: new(syncml.CmdAlertClientEvent),
				Items: []fleet.CmdItem{{
					Meta: &fleet.Meta{Type: &fleet.MetaAttr{Content: &alertType}},
					Data: &fleet.RawXmlData{Content: value},
				}},
			},
		}
	}

	newSvc := func(t *testing.T) (*mock.Store, *Service) {
		ds := new(mock.Store)
		return ds, &Service{ds: ds, logger: testutils.TestLogger(t)}
	}

	for _, tc := range []struct {
		name     string
		value    string
		expected fleet.WindowsMDMLoginStatus
	}{
		{name: "user", value: "user", expected: fleet.WindowsMDMLoginStatusUser},
		{name: "others (the OOBE value)", value: "others", expected: fleet.WindowsMDMLoginStatusOthers},
		{name: "none", value: "none", expected: fleet.WindowsMDMLoginStatusNone},
		{name: "surrounding whitespace and case", value: "  User\n", expected: fleet.WindowsMDMLoginStatusUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds, svc := newSvc(t)
			var recorded *fleet.WindowsMDMLoginStatus
			ds.SetMDMWindowsEnrollmentLoginStatusFunc = func(ctx context.Context, enrollmentID uint, status *fleet.WindowsMDMLoginStatus) error {
				recorded = status
				return nil
			}

			device := &fleet.MDMWindowsEnrolledDevice{ID: 7, MDMDeviceID: "device-1"}
			svc.processClientEventAlert(t.Context(), device, alertWithLoginStatus(tc.value))

			require.True(t, ds.SetMDMWindowsEnrollmentLoginStatusFuncInvoked)
			require.NotNil(t, recorded)
			require.Equal(t, tc.expected, *recorded)
			require.NotNil(t, device.LastLoginStatus, "the in-memory enrollment must reflect the new value")
			require.Equal(t, tc.expected, *device.LastLoginStatus)
		})
	}

	t.Run("unrecognized value clears the observation", func(t *testing.T) {
		// Ignoring the value would leave a previously stored "user" in place and keep delivering user-scoped profiles
		// on a stale observation. Clearing reads as "not known to be signed in", so profiles hold instead.
		ds, svc := newSvc(t)
		var called bool
		var recorded *fleet.WindowsMDMLoginStatus
		ds.SetMDMWindowsEnrollmentLoginStatusFunc = func(ctx context.Context, enrollmentID uint, status *fleet.WindowsMDMLoginStatus) error {
			called, recorded = true, status
			return nil
		}

		signedIn := fleet.WindowsMDMLoginStatusUser
		device := &fleet.MDMWindowsEnrolledDevice{ID: 7, MDMDeviceID: "device-1", LastLoginStatus: &signedIn}
		svc.processClientEventAlert(t.Context(), device, alertWithLoginStatus("superuser"))

		require.True(t, called, "the stale observation must be cleared, not left in place")
		require.Nil(t, recorded)
		require.Nil(t, device.LastLoginStatus)
	})

	t.Run("unchanged value is not rewritten", func(t *testing.T) {
		// The device reports this on every session, as often as once a minute on the aggressive poll, so re-reporting
		// the same value must not write.
		ds, svc := newSvc(t)
		ds.SetMDMWindowsEnrollmentLoginStatusFunc = func(ctx context.Context, enrollmentID uint, status *fleet.WindowsMDMLoginStatus) error {
			return nil
		}

		signedIn := fleet.WindowsMDMLoginStatusUser
		device := &fleet.MDMWindowsEnrolledDevice{ID: 7, MDMDeviceID: "device-1", LastLoginStatus: &signedIn}
		svc.processClientEventAlert(t.Context(), device, alertWithLoginStatus("user"))

		require.False(t, ds.SetMDMWindowsEnrollmentLoginStatusFuncInvoked, "re-reporting the same value must not write")
		require.NotNil(t, device.LastLoginStatus)
		require.Equal(t, fleet.WindowsMDMLoginStatusUser, *device.LastLoginStatus)
	})

	t.Run("other 1224 alert types are ignored", func(t *testing.T) {
		ds, svc := newSvc(t)
		ds.SetMDMWindowsEnrollmentLoginStatusFunc = func(ctx context.Context, enrollmentID uint, status *fleet.WindowsMDMLoginStatus) error {
			return nil
		}

		otherType := "com.microsoft/MDM/AADUserToken"
		cmd := fleet.ProtoCmdOperation{
			Verb: fleet.CmdAlert,
			Cmd: fleet.SyncMLCmd{
				Data: new(syncml.CmdAlertClientEvent),
				Items: []fleet.CmdItem{{
					Meta: &fleet.Meta{Type: &fleet.MetaAttr{Content: &otherType}},
					Data: &fleet.RawXmlData{Content: "a-token"},
				}},
			},
		}
		svc.processClientEventAlert(t.Context(), &fleet.MDMWindowsEnrolledDevice{ID: 7}, cmd)

		require.False(t, ds.SetMDMWindowsEnrollmentLoginStatusFuncInvoked)
	})

	t.Run("a write failure does not fail the session", func(t *testing.T) {
		ds, svc := newSvc(t)
		ds.SetMDMWindowsEnrollmentLoginStatusFunc = func(ctx context.Context, enrollmentID uint, status *fleet.WindowsMDMLoginStatus) error {
			return errors.New("db is down")
		}

		device := &fleet.MDMWindowsEnrolledDevice{ID: 7, MDMDeviceID: "device-1"}
		// Recording user context is best-effort; the device's response must not depend on it.
		require.NotPanics(t, func() { svc.processClientEventAlert(t.Context(), device, alertWithLoginStatus("user")) })
		require.Nil(t, device.LastLoginStatus, "a failed write must not leave a phantom value in memory")
	})
}

// windowsUserScopeTickResult is what one reconcile tick did with a user-scoped profile: which hosts got a command, and which
// host rows were written by the final (non-command) upsert pass.
type windowsUserScopeTickResult struct {
	enqueuedHosts []string
	finalUpserts  []*fleet.MDMWindowsBulkUpsertHostProfilePayload
}

// upsertFor returns the final-pass row written for a host, or nil.
func (r windowsUserScopeTickResult) upsertFor(hostUUID string) *fleet.MDMWindowsBulkUpsertHostProfilePayload {
	for _, p := range r.finalUpserts {
		if p.HostUUID == hostUUID {
			return p
		}
	}
	return nil
}

// runWindowsUserScopeTick drives one ReconcileWindowsProfiles tick over a single profile applied to every host in contexts.
// currentRows is optional: pass the host_mdm_windows_profiles rows the snapshot should report as already present, to exercise
// what the gate does on a pass after the first.
// runWindowsUserScopeTickWithExistence is runWindowsUserScopeTick with the profile-existence check overridden, for the
// deletion-race cases.
func runWindowsUserScopeTickWithExistence(
	t *testing.T, syncML string, contexts map[string]fleet.WindowsEnrollmentUserContext,
	existence func(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error),
) (windowsUserScopeTickResult, *mock.Store) {
	t.Helper()
	return runWindowsUserScopeTickOpts(t, syncML, contexts, existence)
}

func runWindowsUserScopeTick(
	t *testing.T, syncML string, contexts map[string]fleet.WindowsEnrollmentUserContext,
	currentRows ...map[string][]*fleet.MDMWindowsProfilePayload,
) (windowsUserScopeTickResult, *mock.Store) {
	t.Helper()
	return runWindowsUserScopeTickOpts(t, syncML, contexts, nil, currentRows...)
}

func runWindowsUserScopeTickOpts(
	t *testing.T, syncML string, contexts map[string]fleet.WindowsEnrollmentUserContext,
	existence func(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error),
	currentRows ...map[string][]*fleet.MDMWindowsProfilePayload,
) (windowsUserScopeTickResult, *mock.Store) {
	t.Helper()
	ctx := t.Context()
	ds := new(mock.Store)

	profile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "wuser-scope-profile",
		Name:        "User Scope Profile",
		SyncML:      []byte(syncML),
	}
	hostToProfile := make(map[string]*fleet.MDMWindowsConfigProfile, len(contexts))
	for hostUUID := range contexts {
		hostToProfile[hostUUID] = profile
	}
	finalUpserts, _ := setupReconcilerTest(ds, hostToProfile)
	if existence != nil {
		ds.GetExistingMDMWindowsProfileUUIDsFunc = existence
	}

	if len(currentRows) > 0 {
		// Reuse the harness's hosts, profiles, and labels; only swap in the current rows.
		snapshot := ds.GetWindowsProfileReconcileSnapshotFunc
		ds.GetWindowsProfileReconcileSnapshotFunc = func(ctx context.Context, after string, batch int) (
			[]*fleet.WindowsHostReconcileInfo,
			[]*fleet.WindowsProfileForReconcile,
			map[uint]map[uint]struct{},
			map[string][]*fleet.MDMWindowsProfilePayload,
			error,
		) {
			hosts, profiles, labels, _, err := snapshot(ctx, after, batch)
			if hosts == nil {
				return nil, nil, nil, nil, err
			}
			return hosts, profiles, labels, currentRows[0], err
		}
	}

	ds.GetMDMWindowsUserContextByHostUUIDFunc = func(ctx context.Context, hostUUIDs []string) (map[string]fleet.WindowsEnrollmentUserContext, error) {
		out := make(map[string]fleet.WindowsEnrollmentUserContext, len(hostUUIDs))
		for _, hostUUID := range hostUUIDs {
			if uc, ok := contexts[hostUUID]; ok {
				out[hostUUID] = uc
			}
		}
		return out, nil
	}

	var result windowsUserScopeTickResult
	ds.MDMWindowsEnqueueCommandAndUpsertHostProfilesFunc = func(
		ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payloads []*fleet.MDMWindowsBulkUpsertHostProfilePayload,
	) error {
		result.enqueuedHosts = append(result.enqueuedHosts, hostUUIDs...)
		return nil
	}

	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, slog.New(slog.DiscardHandler), false))
	result.finalUpserts = *finalUpserts
	return result, ds
}

// userScopedSyncML targets the user channel; deviceScopedSyncML is the control.
const (
	userScopedSyncML   = `<Replace><Item><Target><LocURI>./User/Vendor/MSFT/Policy/Config/Experience/AllowTailoredExperiencesWithDiagnosticData</LocURI></Target><Data>0</Data></Item></Replace>`
	deviceScopedSyncML = `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Experience/AllowCortana</LocURI></Target><Data>0</Data></Item></Replace>`
)

// entraContext is an enrollment that binds a user identity (Autopilot / Entra join), optionally with a reported login status.
func entraContext(hostUUID string, status *fleet.WindowsMDMLoginStatus) fleet.WindowsEnrollmentUserContext {
	return fleet.WindowsEnrollmentUserContext{HostUUID: hostUUID, EnrollUserID: "victor@example.com", LastLoginStatus: status}
}

// programmaticContext is a fleetd enrollment: enroll_user_id is an orbit node key, so no user identity is ever bound.
func programmaticContext(hostUUID string) fleet.WindowsEnrollmentUserContext {
	return fleet.WindowsEnrollmentUserContext{HostUUID: hostUUID, EnrollUserID: "rn2rbwjgNQCWVw2lbBn2DxzJ4rs4wcCu"}
}

// deviceBoundContextWithStatus is a programmatic (device-bound) enrollment with an observed login status.
func deviceBoundContextWithStatus(hostUUID string, status *fleet.WindowsMDMLoginStatus) fleet.WindowsEnrollmentUserContext {
	uc := programmaticContext(hostUUID)
	uc.LastLoginStatus = status
	return uc
}

func TestReconcileWindowsProfilesHoldsUserScopedProfilesUntilUserSignsIn(t *testing.T) {
	others := fleet.WindowsMDMLoginStatusOthers
	none := fleet.WindowsMDMLoginStatusNone

	// Every one of these means "no MDM user yet". The OOBE value is `others` (the setup account is signed in but has no
	// MDM account), so a gate that engaged only on `none` would never fire on the flow this fixes.
	for name, status := range map[string]*fleet.WindowsMDMLoginStatus{
		"never observed":       nil,
		"others (during OOBE)": &others,
		"none":                 &none,
	} {
		t.Run(name, func(t *testing.T) {
			result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
				"host-a": entraContext("host-a", status),
			})

			require.Empty(t, result.enqueuedHosts, "no command may be sent while the host has no MDM user context")

			row := result.upsertFor("host-a")
			require.NotNil(t, row, "the hold must be recorded so it is visible rather than silent")
			require.Nil(t, row.Status, "a held profile stays pending (NULL status) so the reconciler revisits it")
			require.Equal(t, fleet.WindowsUserScopeHoldDetail, row.Detail)
			require.Empty(t, row.CommandUUID, "a held row must not point at a command that was never enqueued")
		})
	}
}

func TestReconcileWindowsProfilesDeliversUserScopedProfilesOnceUserPresent(t *testing.T) {
	signedIn := fleet.WindowsMDMLoginStatusUser
	result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": entraContext("host-a", &signedIn),
	})

	require.Equal(t, []string{"host-a"}, result.enqueuedHosts)
	require.Nil(t, result.upsertFor("host-a"), "a delivered profile is written by the enqueue path, not the final pass")
}

func TestReconcileWindowsProfilesDeliversUserScopedProfilesOnEnrollmentsWithoutUserIdentity(t *testing.T) {
	// A fleetd enrollment stores an orbit node key rather than a UPN, which says nothing about whether the device's user
	// channel is writable: it resolves to whoever is signed in. Until the device reports a login status Fleet must not
	// predict failure from the enrollment type, or it would freeze user-scoped profiles for every pre-existing fleetd
	// enrollment at upgrade time and forever for a client that never sends the alert.
	result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": programmaticContext("host-a"),
	})

	require.Equal(t, []string{"host-a"}, result.enqueuedHosts, "enrollments with no bound user and no observation are not gated")
	require.Nil(t, result.upsertFor("host-a"), "no hold row: the profile went out through the normal enqueue path")
}

func TestReconcileWindowsProfilesHoldsDeviceBoundEnrollmentsThatReportedNoUser(t *testing.T) {
	user := fleet.WindowsMDMLoginStatusUser
	others := fleet.WindowsMDMLoginStatusOthers
	none := fleet.WindowsMDMLoginStatusNone

	// A device-bound enrollment that positively reported no usable user context holds, with the wording that matches the
	// enrollment kind: it waits for anyone to sign in, not for an Entra user.
	for name, status := range map[string]*fleet.WindowsMDMLoginStatus{
		"nobody signed in": &none,
		"others":           &others,
	} {
		t.Run(name, func(t *testing.T) {
			result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
				"host-a": deviceBoundContextWithStatus("host-a", status),
			})

			require.Empty(t, result.enqueuedHosts, "no command may go out while the device says nobody usable is signed in")
			row := result.upsertFor("host-a")
			require.NotNil(t, row, "the hold must be recorded on the host's profile row")
			require.Nil(t, row.Status)
			require.Equal(t, fleet.WindowsUserScopeHoldDetailAnyUser, row.Detail,
				"a device-bound hold waits for any user, so it must not mention Entra")
			require.Empty(t, row.CommandUUID)
		})
	}

	t.Run("delivers once someone signs in", func(t *testing.T) {
		result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
			"host-a": deviceBoundContextWithStatus("host-a", &user),
		})

		require.Equal(t, []string{"host-a"}, result.enqueuedHosts,
			"a reported user releases the hold: the user channel resolves to whoever holds the console")
		require.Nil(t, result.upsertFor("host-a"))
	})
}

// systemBoundContext is an enrollment fleetd moved to SYSTEM. Windows reports LoginStatus "user" for it, whoever is signed in.
func systemBoundContext(hostUUID string) fleet.WindowsEnrollmentUserContext {
	signedIn := fleet.WindowsMDMLoginStatusUser
	uc := deviceBoundContextWithStatus(hostUUID, &signedIn)
	uc.AccountSID = fleet.WindowsSystemAccountSID
	return uc
}

func TestReconcileWindowsProfilesHoldsUserScopedProfilesOnSystemBoundEnrollments(t *testing.T) {
	result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": systemBoundContext("host-a"),
	})

	require.Empty(t, result.enqueuedHosts, "the reported user is SYSTEM, so the profile would reach no person")
	row := result.upsertFor("host-a")
	require.NotNil(t, row)
	require.Nil(t, row.Status)
	require.Equal(t, fleet.WindowsUserScopeHoldDetailSystem, row.Detail)
	require.Empty(t, row.CommandUUID)
}

func TestReconcileWindowsProfilesHeldModifyKeepsInstalledChecksum(t *testing.T) {
	others := fleet.WindowsMDMLoginStatusOthers

	// The host has version "installed-checksum" of the profile applied and verified; the profile has since been edited,
	// so the reconciler triggers a modify. The gate holds it, and the held row must keep recording the version the
	// device actually has: the preserved checksum is what makes the eventual delivery a modify with its supplemental
	// <Delete>s, and what keeps the retained prior version alive until then.
	verified := fleet.MDMDeliveryVerified
	currentRows := map[string][]*fleet.MDMWindowsProfilePayload{
		"host-a": {{
			ProfileUUID:   "wuser-scope-profile",
			ProfileName:   "User Scope Profile",
			HostUUID:      "host-a",
			OperationType: fleet.MDMOperationTypeInstall,
			Status:        &verified,
			Checksum:      []byte("installed-checksum"),
		}},
	}

	result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": entraContext("host-a", &others),
	}, currentRows)

	require.Empty(t, result.enqueuedHosts, "the modify is held: no command may go out")
	row := result.upsertFor("host-a")
	require.NotNil(t, row, "the hold must be recorded")
	require.Nil(t, row.Status)
	require.Equal(t, []byte("installed-checksum"), row.Checksum,
		"a held modify keeps the installed version's checksum, not the never-sent edit's")
}

func TestReconcileWindowsProfilesDropsHeldInstallForDeletedProfile(t *testing.T) {
	others := fleet.WindowsMDMLoginStatusOthers

	result, ds := runWindowsUserScopeTickWithExistence(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": entraContext("host-a", &others),
	}, func(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error) {
		// The admin deleted the profile between the reconcile snapshot and the upsert.
		return map[string]struct{}{}, nil
	})

	require.Empty(t, result.enqueuedHosts)
	require.True(t, ds.GetExistingMDMWindowsProfileUUIDsFuncInvoked,
		"the deletion-race guard must still see the fully held profile")
	require.Nil(t, result.upsertFor("host-a"),
		"no held row may be written for a deleted profile: it would be orphaned with nothing to resolve it")
}

func TestReconcileWindowsProfilesDoesNotRewriteAnUnchangedHold(t *testing.T) {
	others := fleet.WindowsMDMLoginStatusOthers

	// heldRow is what the gate wrote on an earlier pass. A held row keeps a NULL status, so it recomputes as work on
	// every reconcile pass for as long as the hold lasts, which can be days.
	heldRow := func(detail string) map[string][]*fleet.MDMWindowsProfilePayload {
		return map[string][]*fleet.MDMWindowsProfilePayload{
			"host-a": {{
				ProfileUUID:   "wuser-scope-profile",
				ProfileName:   "User Scope Profile",
				HostUUID:      "host-a",
				OperationType: fleet.MDMOperationTypeInstall,
				Detail:        detail,
			}},
		}
	}

	t.Run("row already says what the gate would write", func(t *testing.T) {
		result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
			"host-a": entraContext("host-a", &others),
		}, heldRow(fleet.WindowsUserScopeHoldDetail))

		require.Empty(t, result.enqueuedHosts, "the profile is still held")
		require.Nil(t, result.upsertFor("host-a"), "an unchanged hold must not be rewritten every pass")
	})

	t.Run("row is stale so the hold is written", func(t *testing.T) {
		// A row reset elsewhere (the SCIM and custom-host-vitals paths both clear status, detail, and command_uuid to
		// force redelivery) looks held apart from the detail. Skipping that write would leave the hold invisible.
		result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
			"host-a": entraContext("host-a", &others),
		}, heldRow(""))

		require.Empty(t, result.enqueuedHosts)
		row := result.upsertFor("host-a")
		require.NotNil(t, row, "a row that does not already carry the hold detail must be written")
		require.Equal(t, fleet.WindowsUserScopeHoldDetail, row.Detail)
	})
}

func TestReconcileWindowsProfilesPartitionsHostsByUserContext(t *testing.T) {
	signedIn := fleet.WindowsMDMLoginStatusUser
	others := fleet.WindowsMDMLoginStatusOthers

	// One command is addressed to many hosts, so the gate has to split the target rather than decide per profile. Only the
	// host still waiting on first sign-in is held; the fleetd enrollment is not gated at all.
	result, _ := runWindowsUserScopeTick(t, userScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-ready":  entraContext("host-ready", &signedIn),
		"host-oobe":   entraContext("host-oobe", &others),
		"host-fleetd": programmaticContext("host-fleetd"),
	})

	require.ElementsMatch(t, []string{"host-ready", "host-fleetd"}, result.enqueuedHosts,
		"only the host awaiting first sign-in is withheld")

	held := result.upsertFor("host-oobe")
	require.NotNil(t, held)
	require.Nil(t, held.Status)
	require.Equal(t, fleet.WindowsUserScopeHoldDetail, held.Detail)
	require.Nil(t, result.upsertFor("host-fleetd"), "an ungated host has no hold row")
}

func TestReconcileWindowsProfilesDeviceScopedUnaffectedByUserContext(t *testing.T) {
	others := fleet.WindowsMDMLoginStatusOthers
	result, ds := runWindowsUserScopeTick(t, deviceScopedSyncML, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": entraContext("host-a", &others),
		"host-b": programmaticContext("host-b"),
		"host-c": systemBoundContext("host-c"),
	})

	require.ElementsMatch(t, []string{"host-a", "host-b", "host-c"}, result.enqueuedHosts,
		"device-scoped profiles deliver regardless of user context")
	require.False(t, ds.GetMDMWindowsUserContextByHostUUIDFuncInvoked,
		"fleets without user-scoped profiles must not pay for the enrollment lookup")
}

func TestReconcileWindowsProfilesHoldsMixedScopeProfilesWhole(t *testing.T) {
	others := fleet.WindowsMDMLoginStatusOthers
	mixed := `<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/Experience/AllowCortana</LocURI></Target><Data>0</Data></Item></Replace>` +
		`<Replace><Item><Target><LocURI>./User/Vendor/MSFT/Policy/Config/Experience/AllowTailoredExperiencesWithDiagnosticData</LocURI></Target><Data>0</Data></Item></Replace>`

	result, _ := runWindowsUserScopeTick(t, mixed, map[string]fleet.WindowsEnrollmentUserContext{
		"host-a": entraContext("host-a", &others),
	})

	require.Empty(t, result.enqueuedHosts, "a mixed-scope profile holds as a unit; its device half must not ship early")
	row := result.upsertFor("host-a")
	require.NotNil(t, row)
	require.Equal(t, fleet.WindowsUserScopeHoldDetail, row.Detail)
}

func TestReconcileWindowsProfilesWithFleetVariableError(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	// Setup test data with a profile containing Fleet variable
	testHostUUID := "test-host-uuid"
	// Profile with Fleet variable that would cause preprocessing to succeed normally
	testProfile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "test-profile-uuid",
		Name:        "Test Profile with Variable",
		SyncML:      []byte(`<Replace><Item><Target><LocURI>./Test</LocURI></Target><Data>Host: $FLEET_VAR_HOST_UUID</Data></Item></Replace>`),
	}

	hostToProfile := map[string]*fleet.MDMWindowsConfigProfile{
		testHostUUID: testProfile,
	}
	capturedUpdates, managedCerts := setupReconcilerTest(ds, hostToProfile)

	var receivedCommand *fleet.MDMWindowsCommand
	ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, updates []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		receivedCommand = cmd
		// Simulate error only for commands with substituted UUID (to test error handling)
		if strings.Contains(string(cmd.RawCommand), testHostUUID) {
			return errors.New("command insert failed after preprocessing")
		}
		*capturedUpdates = append(*capturedUpdates, updates...)
		return nil
	}

	var rollupHosts []string
	ds.RefreshMDMWindowsProfilesStatusRollupFunc = func(ctx context.Context, hostUUIDs []string) error {
		rollupHosts = append(rollupHosts, hostUUIDs...)
		return nil
	}

	// Run ReconcileWindowsProfiles
	err := ReconcileWindowsProfiles(ctx, ds, logger, false)
	require.NoError(t, err) // The function should not return an error even if insert fails
	require.Equal(t, []string{testHostUUID}, rollupHosts, "the rollup is refreshed once for the hosts the window had work for")

	// Verify the command was preprocessed (UUID should be substituted)
	require.NotNil(t, receivedCommand, "Command should have been created")
	require.Contains(t, string(receivedCommand.RawCommand), testHostUUID, "UUID should have been substituted in the command")
	require.NotContains(t, string(receivedCommand.RawCommand), "$FLEET_VAR_HOST_UUID", "Fleet variable should have been replaced")

	// Verify managed certs is empty as no certs were in the profile
	require.Empty(t, managedCerts, "No managed certificates should have been added")

	// Verify that the error was captured and the profile was marked as failed
	require.True(t, ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFuncInvoked, "MDMWindowsInsertCommandAndUpsertHostProfilesForHosts should have been called")
	require.True(t, ds.BulkUpsertMDMWindowsHostProfilesFuncInvoked, "BulkUpsertMDMWindowsHostProfiles should have been called")

	// Find the error status update
	var foundError bool
	for _, update := range *capturedUpdates {
		if update.Status != nil && *update.Status == fleet.MDMDeliveryFailed {
			foundError = true
			require.Contains(t, update.Detail, "command insert failed after preprocessing", "Error detail should contain the original error message")
			break
		}
	}
	require.True(t, foundError, "Should have found a failed status update")
}

// The SCEP proxy only accepts a Windows NDES request whose URL carries the command UUID of the host's current delivery.
func TestReconcileWindowsProfilesNDESProxyURLCarriesCommandUUID(t *testing.T) {
	ds := new(mock.Store)
	const hostUUID, profileUUID = "ndes-host", "w-ndes-profile"
	setupReconcilerTest(ds, map[string]*fleet.MDMWindowsConfigProfile{hostUUID: {
		ProfileUUID: profileUUID,
		Name:        "NDES",
		SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/test/Install/ServerURL</LocURI></Target>` +
			`<Data>$FLEET_VAR_NDES_SCEP_PROXY_URL</Data></Item></Replace>`),
	}})
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
			MDM:            fleet.MDM{WindowsEnabledAndConfigured: true},
		}, nil
	}
	ds.RefreshMDMWindowsProfilesStatusRollupFunc = func(ctx context.Context, hostUUIDs []string) error { return nil }
	var gotCmd *fleet.MDMWindowsCommand
	var gotRows []*fleet.MDMWindowsBulkUpsertHostProfilePayload
	ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand,
		updates []*fleet.MDMWindowsBulkUpsertHostProfilePayload,
	) error {
		gotCmd, gotRows = cmd, updates
		return nil
	}

	require.NoError(t, ReconcileWindowsProfiles(t.Context(), ds, slog.New(slog.DiscardHandler), false))

	require.NotNil(t, gotCmd)
	require.Len(t, gotRows, 1)
	require.NotEmpty(t, gotRows[0].CommandUUID)
	require.Equal(t, gotCmd.CommandUUID, gotRows[0].CommandUUID)
	wantURL := "https://fleet.example.com/mdm/scep/proxy/" + url.PathEscape(hostUUID+","+profileUUID+",NDES,"+gotRows[0].CommandUUID)
	require.Contains(t, string(gotCmd.RawCommand), "<Data>"+wantURL+"</Data>")
}

func TestReconcileWindowsProfilesRefreshesRollupWhenBatchFails(t *testing.T) {
	ds := new(mock.Store)
	testProfile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "test-profile-uuid",
		Name:        "Test Profile",
		SyncML:      []byte(`<Replace><Item><Target><LocURI>./Test</LocURI></Target><Data>1</Data></Item></Replace>`),
	}
	setupReconcilerTest(ds, map[string]*fleet.MDMWindowsConfigProfile{"host-a": testProfile, "host-b": testProfile})

	// The commands are enqueued (committed) before the final host profile upsert fails.
	ds.BulkUpsertMDMWindowsHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		return errors.New("upsert failed")
	}
	var rollupHosts []string
	ds.RefreshMDMWindowsProfilesStatusRollupFunc = func(ctx context.Context, hostUUIDs []string) error {
		rollupHosts = append(rollupHosts, hostUUIDs...)
		return nil
	}

	err := ReconcileWindowsProfiles(t.Context(), ds, slog.New(slog.DiscardHandler), false)
	require.ErrorContains(t, err, "upsert failed")
	require.ElementsMatch(t, []string{"host-a", "host-b"}, rollupHosts)
}

func TestReconcileWindowsProfileWithCertificateFailureDoesNotAddManagedCertificate(t *testing.T) {
	ctx := t.Context()
	ctx = license.NewContext(ctx, &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	})
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	// Setup test data with a profile containing a certificate that will fail processing
	testHostUUID := "test-host-uuid"
	testProfile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "test-profile-uuid",
		Name:        "Test Profile with Cert",
		SyncML:      []byte(`<Replace><Item><Target><LocURI>./Certificate</LocURI></Target><Data>$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_CA</Data></Item></Replace>`),
	}

	hostToProfile := map[string]*fleet.MDMWindowsConfigProfile{
		testHostUUID: testProfile,
	}
	capturedUpdates, managedCerts := setupReconcilerTest(ds, hostToProfile)

	// Override GetGroupedCertificateAuthorities to return a valid CA
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{
			CustomScepProxy: []fleet.CustomSCEPProxyCA{
				{
					ID:        1,
					Name:      "CA",
					URL:       "https://scep.proxy.url",
					Challenge: "secret",
				},
			},
		}, nil
	}

	ds.NewChallengeFunc = func(ctx context.Context, scope fleet.ChallengeScope) (string, error) {
		return "secret", nil
	}

	ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, updates []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		return errors.New("fake error to check managed certificate")
	}

	// Run ReconcileWindowsProfiles
	err := ReconcileWindowsProfiles(ctx, ds, logger, false)
	require.NoError(t, err) // The function should not return an error even if cert processing fails

	// Verify no managed certificates were added due to failure
	require.Empty(t, managedCerts, "No managed certificates should have been added")

	// Verify that the error was captured and the profile was marked as failed
	require.True(t, ds.BulkUpsertMDMWindowsHostProfilesFuncInvoked, "BulkUpsertMDMWindowsHostProfiles should have been called")

	// Find the error status update
	var foundError bool
	for _, update := range *capturedUpdates {
		if update.Status != nil && *update.Status == fleet.MDMDeliveryFailed {
			foundError = true
			require.Contains(t, update.Detail, "fake error to check managed certificate", "Error detail should indicate certificate processing failure")
			break
		}
	}
	require.True(t, foundError, "Should have found a failed status update")
}

func TestReconcileWindowsProfilesWithOneHostFailingStillAddsManagedCertificate(t *testing.T) {
	ctx := t.Context()
	ctx = license.NewContext(ctx, &fleet.LicenseInfo{
		Tier: fleet.TierPremium,
	})
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	// Setup test data with a profile containing a certificate that will fail processing
	testHostUUID := "test-host-uuid"
	testProfile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "test-profile-uuid",
		Name:        "Test Profile with Cert",
		SyncML:      []byte(`<Replace><Item><Target><LocURI>./Certificate</LocURI></Target><Data>$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_CA</Data></Item></Replace><Replace><Item><Target><LocURI>./Certificate</LocURI></Target><Data>$FLEET_VAR_HOST_END_USER_IDP_USERNAME</Data></Item></Replace>`),
	}
	testHostUUID2 := "test-host-uuid-2"
	hostToProfile := map[string]*fleet.MDMWindowsConfigProfile{
		testHostUUID:  testProfile,
		testHostUUID2: testProfile,
	}

	capturedUpdates, managedCerts := setupReconcilerTest(ds, hostToProfile)

	// Override GetGroupedCertificateAuthorities to return a valid CA
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{
			CustomScepProxy: []fleet.CustomSCEPProxyCA{
				{
					ID:        1,
					Name:      "CA",
					URL:       "https://scep.proxy.url",
					Challenge: "secret",
				},
			},
		}, nil
	}

	ds.NewChallengeFunc = func(ctx context.Context, scope fleet.ChallengeScope) (string, error) {
		return "secret", nil
	}

	ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, updates []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		*capturedUpdates = append(*capturedUpdates, updates...)
		return nil
	}

	ds.HostIDsByIdentifierFunc = func(ctx context.Context, filter fleet.TeamFilter, hostnames []string) ([]uint, error) {
		if hostnames[0] == testHostUUID {
			return []uint{1}, nil
		}
		return []uint{2}, nil
	}

	ds.ScimUserByHostIDFunc = func(ctx context.Context, hostID uint) (*fleet.HostScimUser, error) {
		if hostID == 1 {
			return &fleet.HostScimUser{
				UserName: "test@example.com"}, nil
		}
		return nil, nil
	}
	ds.ListHostDeviceMappingFunc = func(ctx context.Context, id uint) ([]*fleet.HostDeviceMapping, error) {
		return []*fleet.HostDeviceMapping{}, nil
	}

	// Run ReconcileWindowsProfiles
	err := ReconcileWindowsProfiles(ctx, ds, logger, false)
	require.NoError(t, err) // The function should not return an error even if cert processing fails

	// Verify one managed certificates were added, for the successful host, but not for the failing one
	require.NotNil(t, managedCerts, "Managed certificates slice should not be nil")
	require.Len(t, *managedCerts, 1, "No managed certificates should have been added")

	// Verify that the error was captured and the profile was marked as failed
	require.True(t, ds.BulkUpsertMDMWindowsHostProfilesFuncInvoked, "BulkUpsertMDMWindowsHostProfiles should have been called")

	// Check the error and only one error
	foundErrors := 0
	for _, update := range *capturedUpdates {
		if update.Status != nil && *update.Status == fleet.MDMDeliveryFailed {
			foundErrors++
			require.Contains(t, update.Detail, "There is no IdP username for this host.", "Error detail should indicate missing IdP username")
			break
		}
	}
	require.EqualValues(t, 1, foundErrors, "Should have found one failed status update")
}

// TestReconcileWindowsProfilesConditionalAccessTracksCertificate covers a profile pointed at Fleet's conditional access
// SCEP server: the URL is filled in, the admin's challenge passes through, and the certificate is tracked by type.
func TestReconcileWindowsProfilesConditionalAccessTracksCertificate(t *testing.T) {
	ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
	ds := new(mock.Store)

	profile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "conditional-access-profile",
		Name:        "Conditional access",
		SyncML: []byte(`<Add><Item><Target><LocURI>./User/Vendor/MSFT/ClientCertificateInstall/SCEP/ca/Install/ServerURL</LocURI></Target><Data>$FLEET_VAR_` +
			string(fleet.FleetVarConditionalAccessSCEPURL) + `</Data></Item></Add>` +
			`<Add><Item><Target><LocURI>./User/Vendor/MSFT/ClientCertificateInstall/SCEP/ca/Install/Challenge</LocURI></Target><Data>aB3+/= secret</Data></Item></Add>`),
	}
	hostUUIDs := []string{"host-1", "host-2"}
	_, managedCerts := setupReconcilerTest(ds, map[string]*fleet.MDMWindowsConfigProfile{
		hostUUIDs[0]: profile,
		hostUUIDs[1]: profile,
	})

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
			MDM:            fleet.MDM{WindowsEnabledAndConfigured: true},
		}, nil
	}
	commandsByHost := map[string]string{}
	ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, updates []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		for _, hostUUID := range hostUUIDs {
			commandsByHost[hostUUID] = string(cmd.RawCommand)
		}
		return nil
	}

	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, slog.New(slog.DiscardHandler), false))

	require.Len(t, commandsByHost, len(hostUUIDs))
	for _, hostUUID := range hostUUIDs {
		require.Contains(t, commandsByHost[hostUUID], "https://fleet.example.com"+fleet.ConditionalAccessSCEPPath)
		require.Contains(t, commandsByHost[hostUUID], "<Data>aB3+/= secret</Data>")
	}
	require.Len(t, *managedCerts, len(hostUUIDs))
	for _, cert := range *managedCerts {
		require.Equal(t, fleet.CAConfigConditionalAccess, cert.Type)
		require.Equal(t, fleet.ConditionalAccessManagedCertificateCAName, cert.CAName)
	}
}

// TestReconcileWindowsProfilesSkipsDeletedProfile covers the race where an
// admin deletes a Windows profile between the cron's initial list and the
// per-profile upsert. Without the guard, the cron would insert a
// host_mdm_windows_profiles row + enqueue an install command for a profile
// that no longer exists in mdm_windows_configuration_profiles; later the
// remove path can't build a <Delete> command (SyncML is gone) and the row
// is stuck. The fix: GetExistingMDMWindowsProfileUUIDs pre-filter right
// before the upsert loop.
func TestReconcileWindowsProfilesSkipsDeletedProfile(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	deletedProfile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "deleted-profile-uuid",
		Name:        "Deleted Before Upsert",
		SyncML:      []byte(`<Replace><Item><Target><LocURI>./Test</LocURI></Target><Data>v</Data></Item></Replace>`),
	}
	hostToProfile := map[string]*fleet.MDMWindowsConfigProfile{
		"host-a": deletedProfile,
	}
	setupReconcilerTest(ds, hostToProfile)

	// Simulate the race: the reconcile snapshot and
	// GetMDMWindowsProfilesContents already ran (both set up by
	// setupReconcilerTest to include the profile). Between those and the
	// upsert, the admin deleted the profile, so
	// GetExistingMDMWindowsProfileUUIDs returns an empty set.
	ds.GetExistingMDMWindowsProfileUUIDsFunc = func(ctx context.Context, profileUUIDs []string) (map[string]struct{}, error) {
		return map[string]struct{}{}, nil
	}

	err := ReconcileWindowsProfiles(ctx, ds, logger, false)
	require.NoError(t, err)
	require.True(t, ds.GetExistingMDMWindowsProfileUUIDsFuncInvoked, "existence pre-check must run")
	require.False(t, ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFuncInvoked,
		"no zombie row should be written when the profile is gone")
}

// windowsReconcileSnapshot is the state one ReconcileWindowsProfiles tick sees: the hosts, the profiles live for their teams, the
// rows already on those hosts, and the SyncML behind every profile UUID either side references.
type windowsReconcileSnapshot struct {
	hosts    []*fleet.WindowsHostReconcileInfo
	profiles []*fleet.WindowsProfileForReconcile
	current  map[string][]*fleet.MDMWindowsProfilePayload
	contents map[string][]byte
	// userContexts overrides the harness default of every host having a live user context. Set it to exercise the user-scope gate.
	userContexts map[string]fleet.WindowsEnrollmentUserContext
}

// windowsReconcileResult is what the reconciler did with that snapshot: the commands it enqueued, the host rows it deleted, and
// the rows written by the final (non-command) upsert pass.
type windowsReconcileResult struct {
	commands     []*fleet.MDMWindowsCommand
	deletedRows  []*fleet.MDMWindowsProfilePayload
	deleteCalls  int
	finalUpserts []*fleet.MDMWindowsBulkUpsertHostProfilePayload
	// deleteCommandHosts are the hosts every <Delete> this tick was addressed to, so a partially held removal can be checked.
	deleteCommandHosts []string
}

// upsertFor returns the final-pass row written for a (host, profile) pair, or nil.
func (r windowsReconcileResult) upsertFor(hostUUID, profileUUID string) *fleet.MDMWindowsBulkUpsertHostProfilePayload {
	for _, p := range r.finalUpserts {
		if p.HostUUID == hostUUID && p.ProfileUUID == profileUUID {
			return p
		}
	}
	return nil
}

// deletedPairs returns the deleted rows as a set of (host, profile) keys, which is how the tests below assert on them.
func (r windowsReconcileResult) deletedPairs() map[hostProfileKey]struct{} {
	out := make(map[hostProfileKey]struct{}, len(r.deletedRows))
	for _, row := range r.deletedRows {
		out[hostProfileKey{hostUUID: row.HostUUID, profileUUID: row.ProfileUUID}] = struct{}{}
	}
	return out
}

// requireNoDeleteCommands asserts the tick sent no <Delete> at all.
func (r windowsReconcileResult) requireNoDeleteCommands(t *testing.T, msg string) {
	t.Helper()
	for _, cmd := range r.commands {
		require.NotContains(t, string(cmd.RawCommand), "<Delete", msg)
	}
}

// hasDeleteCommand reports whether the tick sent any <Delete>.
func (r windowsReconcileResult) hasDeleteCommand() bool {
	for _, cmd := range r.commands {
		if strings.Contains(string(cmd.RawCommand), "<Delete") {
			return true
		}
	}
	return false
}

const windowsReconcileTestChecksum = "test-checksum"

// runWindowsReconcileOnce drives a single ReconcileWindowsProfiles tick over the given snapshot. The suppressed-remove tests below
// differ only in the snapshot they set up and the assertions they make, so the mock wiring lives here.
func runWindowsReconcileOnce(t *testing.T, snapshot windowsReconcileSnapshot) windowsReconcileResult {
	t.Helper()
	ctx := t.Context()
	ds := new(mock.Store)
	finalUpserts, _ := setupReconcilerTest(ds, map[string]*fleet.MDMWindowsConfigProfile{})

	if snapshot.userContexts != nil {
		ds.GetMDMWindowsUserContextByHostUUIDFunc = func(ctx context.Context, hostUUIDs []string) (map[string]fleet.WindowsEnrollmentUserContext, error) {
			out := make(map[string]fleet.WindowsEnrollmentUserContext, len(hostUUIDs))
			for _, hostUUID := range hostUUIDs {
				if uc, ok := snapshot.userContexts[hostUUID]; ok {
					out[hostUUID] = uc
				}
			}
			return out, nil
		}
	}

	ds.GetWindowsProfileReconcileSnapshotFunc = func(ctx context.Context, after string, batch int) (
		[]*fleet.WindowsHostReconcileInfo,
		[]*fleet.WindowsProfileForReconcile,
		map[uint]map[uint]struct{},
		map[string][]*fleet.MDMWindowsProfilePayload,
		error,
	) {
		// Everything is delivered in the first window; a non-empty cursor ends the drain.
		if after != "" {
			return nil, nil, nil, nil, nil
		}
		return snapshot.hosts, snapshot.profiles, nil, snapshot.current, nil
	}

	ds.GetMDMWindowsProfilesContentsFunc = func(ctx context.Context, profileUUIDs []string) (map[string]fleet.MDMWindowsProfileContents, error) {
		out := make(map[string]fleet.MDMWindowsProfileContents, len(profileUUIDs))
		for _, profUUID := range profileUUIDs {
			if syncML, ok := snapshot.contents[profUUID]; ok {
				out[profUUID] = fleet.MDMWindowsProfileContents{SyncML: syncML, Checksum: []byte(windowsReconcileTestChecksum)}
			}
		}
		return out, nil
	}

	var result windowsReconcileResult
	ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, updates []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		result.commands = append(result.commands, cmd)
		if strings.Contains(string(cmd.RawCommand), "<Delete") {
			result.deleteCommandHosts = append(result.deleteCommandHosts, hostUUIDs...)
		}
		return nil
	}
	ds.MDMWindowsBulkInsertCommandsFunc = func(ctx context.Context, cmds []*fleet.MDMWindowsCommand) error {
		result.commands = append(result.commands, cmds...)
		return nil
	}
	ds.BulkDeleteMDMWindowsHostsConfigProfilesFunc = func(ctx context.Context, payload []*fleet.MDMWindowsProfilePayload) error {
		result.deleteCalls++
		result.deletedRows = append(result.deletedRows, payload...)
		return nil
	}

	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, slog.New(slog.DiscardHandler), false))
	result.finalUpserts = *finalUpserts
	return result
}

// installedRow builds a verified install row, the shape a profile already delivered to a host has.
func installedRow(profileUUID, profileName, hostUUID string) *fleet.MDMWindowsProfilePayload {
	return &fleet.MDMWindowsProfilePayload{
		ProfileUUID:   profileUUID,
		ProfileName:   profileName,
		HostUUID:      hostUUID,
		OperationType: fleet.MDMOperationTypeInstall,
		Status:        &fleet.MDMDeliveryVerified,
		Checksum:      []byte(windowsReconcileTestChecksum),
	}
}

// windowsTestProfileSyncML returns a single-<Replace> profile targeting the named policy node.
func windowsTestProfileSyncML(setting string) []byte {
	return []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/` + setting +
		`</LocURI></Target><Data>0</Data></Item></Replace>`)
}

// windowsTestUserProfileSyncML is windowsTestProfileSyncML on the user channel, the scope whose <Delete> needs a user context.
func windowsTestUserProfileSyncML(setting string) []byte {
	return []byte(`<Replace><Item><Target><LocURI>./User/Vendor/MSFT/Policy/Config/` + setting +
		`</LocURI></Target><Data>0</Data></Item></Replace>`)
}

// TestReconcileWindowsProfilesDeletesSuppressedRemoveRows covers profiles removed from a host while every one of their LocURIs is
// still enforced by a profile that remains applicable to that host. There is no <Delete> to send, so no command ack will ever
// arrive to clean the host rows up; the reconciler has to delete them itself.
func TestReconcileWindowsProfilesDeletesSuppressedRemoveRows(t *testing.T) {
	// singleProfileReplaced: one host, one removed profile fully protected by the one profile still live on its team.
	singleProfileReplaced := func() (windowsReconcileSnapshot, []hostProfileKey) {
		const (
			hostUUID       = "host-a"
			keptProfile    = "kept-profile-uuid"
			removedProfile = "removed-profile-uuid"
		)
		// Both profiles enforce the same single LocURI, so the removed one is fully protected by the kept one. The kept profile is
		// already installed here, which is what makes this the minimal case: the tick sends nothing at all.
		shared := windowsTestProfileSyncML("Experience/AllowCortana")
		teamID := uint(1)
		return windowsReconcileSnapshot{
			hosts: []*fleet.WindowsHostReconcileInfo{{HostID: 1, UUID: hostUUID, TeamID: &teamID}},
			profiles: []*fleet.WindowsProfileForReconcile{
				{ProfileUUID: keptProfile, ProfileName: "Kept", TeamID: teamID, Checksum: []byte(windowsReconcileTestChecksum)},
			},
			current: map[string][]*fleet.MDMWindowsProfilePayload{
				hostUUID: {
					installedRow(keptProfile, "Kept", hostUUID),
					installedRow(removedProfile, "Removed", hostUUID),
				},
			},
			contents: map[string][]byte{keptProfile: shared, removedProfile: shared},
		}, []hostProfileKey{{hostUUID: hostUUID, profileUUID: removedProfile}}
	}

	// wholeSetReplaced: a team's entire profile set batch-replaced by differently-named profiles carrying the same LocURIs, so
	// every remove is suppressed on the same tick. The replacements are not installed yet, so they install on this tick too and
	// the no-<Delete> check has real commands to scan.
	wholeSetReplaced := func() (windowsReconcileSnapshot, []hostProfileKey) {
		const (
			profileCount = 25
			hostCount    = 4
		)
		oldProfileUUID := func(i int) string { return fmt.Sprintf("old-profile-%d", i) }
		newProfileUUID := func(i int) string { return fmt.Sprintf("new-profile-%d", i) }
		hostUUIDFor := func(i int) string { return fmt.Sprintf("host-%d", i) }
		teamID := uint(1)

		snapshot := windowsReconcileSnapshot{
			current:  make(map[string][]*fleet.MDMWindowsProfilePayload, hostCount),
			contents: make(map[string][]byte, profileCount*2),
		}
		var want []hostProfileKey
		for h := range hostCount {
			snapshot.hosts = append(snapshot.hosts, &fleet.WindowsHostReconcileInfo{HostID: uint(h + 1), UUID: hostUUIDFor(h), TeamID: &teamID})
			rows := make([]*fleet.MDMWindowsProfilePayload, 0, profileCount)
			for p := range profileCount {
				// Only the old set is installed; the new set has just been applied and is not on the hosts yet.
				rows = append(rows, installedRow(oldProfileUUID(p), fmt.Sprintf("Old %d", p), hostUUIDFor(h)))
				want = append(want, hostProfileKey{hostUUID: hostUUIDFor(h), profileUUID: oldProfileUUID(p)})
			}
			snapshot.current[hostUUIDFor(h)] = rows
		}
		for p := range profileCount {
			snapshot.profiles = append(snapshot.profiles, &fleet.WindowsProfileForReconcile{
				ProfileUUID: newProfileUUID(p), ProfileName: fmt.Sprintf("New %d", p), TeamID: teamID,
				Checksum: []byte(windowsReconcileTestChecksum),
			})
			// Each old profile is replaced by a differently-named new profile targeting the identical LocURI.
			shared := windowsTestProfileSyncML(fmt.Sprintf("Experience/Setting%d", p))
			snapshot.contents[oldProfileUUID(p)] = shared
			snapshot.contents[newProfileUUID(p)] = shared
		}
		return snapshot, want
	}

	for _, tc := range []struct {
		name  string
		build func() (windowsReconcileSnapshot, []hostProfileKey)
	}{
		{name: "single profile replaced", build: singleProfileReplaced},
		{name: "whole profile set replaced", build: wholeSetReplaced},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, wantPairs := tc.build()

			result := runWindowsReconcileOnce(t, snapshot)

			result.requireNoDeleteCommands(t, "no <Delete> may be sent while another profile still enforces the LocURI")
			require.Len(t, result.deletedRows, len(wantPairs),
				"every suppressed remove must delete its host row instead of leaving it behind")
			require.Equal(t, 1, result.deleteCalls, "suppressed removes must be deleted in one batch, not one call per profile")
			gotPairs := result.deletedPairs()
			for _, want := range wantPairs {
				require.Contains(t, gotPairs, want)
			}
		})
	}
}

// TestReconcileWindowsProfilesDeletesRemoveRowsWithNoLocURIs covers a removed profile whose content yields no LocURIs, so the
// command comes back nil for a reason other than LocURI protection.
func TestReconcileWindowsProfilesDeletesRemoveRowsWithNoLocURIs(t *testing.T) {
	const (
		hostUUID       = "host-a"
		keptProfile    = "kept-profile-uuid"
		removedProfile = "removed-profile-uuid"
	)
	teamID := uint(1)

	// The kept profile shares no LocURI with the removed one, so protection plays no part: the only reason there is no <Delete>
	// is that the removed profile has no LocURIs to target.
	result := runWindowsReconcileOnce(t, windowsReconcileSnapshot{
		hosts: []*fleet.WindowsHostReconcileInfo{{HostID: 1, UUID: hostUUID, TeamID: &teamID}},
		profiles: []*fleet.WindowsProfileForReconcile{
			{ProfileUUID: keptProfile, ProfileName: "Kept", TeamID: teamID, Checksum: []byte(windowsReconcileTestChecksum)},
		},
		current: map[string][]*fleet.MDMWindowsProfilePayload{
			hostUUID: {
				installedRow(keptProfile, "Kept", hostUUID),
				installedRow(removedProfile, "Removed", hostUUID),
			},
		},
		contents: map[string][]byte{
			keptProfile:    windowsTestProfileSyncML("Camera/AllowCamera"),
			removedProfile: []byte(""), // empty (no LocURIs)
		},
	})

	require.Len(t, result.deletedRows, 1, "a profile with no LocURIs must not stay stuck on the host")
	require.Contains(t, result.deletedPairs(), hostProfileKey{hostUUID: hostUUID, profileUUID: removedProfile})
}

// removeGateOutcome is what the user-scope gate does with one host's pending removal.
type removeGateOutcome int

const (
	removeSent        removeGateOutcome = iota // the <Delete> goes out
	removeHeld                                 // no <Delete>; the row is rewritten to record the wait
	removeHeldQuietly                          // no <Delete>; the row already records the wait, so it is not rewritten
	removeDropped                              // no <Delete>; the row is deleted because nothing was ever applied to the device
)

// TestReconcileWindowsProfilesGatesUserScopedRemovals covers the removal half of the user-scope gate. A <Delete> against a
// "./User/..." node needs the same MDM user context the install needed, and Windows rejecting one is invisible in the ack path:
// WindowsResponseToDeliveryStatusForRemove reads the codes a missing user context produces as success, which would drop the row
// as a completed removal while the setting is still applied in a signed-out user's hive.
func TestReconcileWindowsProfilesGatesUserScopedRemovals(t *testing.T) {
	const (
		hostUUID       = "host-a"
		removedProfile = "removed-profile-uuid"
		profileName    = "Removed"
	)
	teamID := uint(1)
	signedIn := fleet.WindowsMDMLoginStatusUser
	others := fleet.WindowsMDMLoginStatusOthers
	none := fleet.WindowsMDMLoginStatusNone

	// delivered is the row of a profile already on the host, which is what makes its removal need a user context.
	delivered := func() *fleet.MDMWindowsProfilePayload {
		return installedRow(removedProfile, profileName, hostUUID)
	}
	// sourceRow covers the other states a pending removal can start from, which installedRow cannot express.
	sourceRow := func(op fleet.MDMOperationType, status *fleet.MDMDeliveryStatus, detail string) *fleet.MDMWindowsProfilePayload {
		row := installedRow(removedProfile, profileName, hostUUID)
		row.OperationType, row.Status, row.Detail = op, status, detail
		return row
	}

	userScoped := windowsTestUserProfileSyncML("Experience/AllowTailoredExperiencesWithDiagnosticData")

	for _, tc := range []struct {
		name    string
		syncML  []byte
		row     *fleet.MDMWindowsProfilePayload
		context *fleet.WindowsEnrollmentUserContext
		want    removeGateOutcome
		// wantDetail is the expected hold detail for a removeHeld outcome; empty means the user-bound (Entra) wording.
		wantDetail string
	}{
		{
			name: "delivered user-scoped profile, host awaiting first sign-in", syncML: userScoped, row: delivered(),
			context: new(entraContext(hostUUID, &others)), want: removeHeld,
		},
		{
			// A device-bound enrollment that positively reported an empty console holds the removal too, with the
			// wording that matches: it waits for anyone to sign in, not for an Entra user.
			name: "delivered user-scoped profile, device-bound enrollment reported nobody signed in", syncML: userScoped,
			row:     delivered(),
			context: new(deviceBoundContextWithStatus(hostUUID, &none)), want: removeHeld,
			wantDetail: fleet.WindowsUserScopeRemoveHoldDetailAnyUser,
		},
		{
			name: "delivered user-scoped profile, user signed in", syncML: userScoped, row: delivered(),
			context: new(entraContext(hostUUID, &signedIn)), want: removeSent,
		},
		{
			// A fleetd enrollment binds no user identity, which says nothing about whether the user channel is writable.
			name: "delivered user-scoped profile, enrollment with no bound user identity", syncML: userScoped, row: delivered(),
			context: new(programmaticContext(hostUUID)), want: removeSent,
		},
		{
			name: "delivered user-scoped profile, host with no enrollment row", syncML: userScoped, row: delivered(),
			context: nil, want: removeSent,
		},
		{
			name: "delivered device-scoped profile, host awaiting first sign-in", syncML: windowsTestProfileSyncML("Experience/AllowCortana"),
			row: delivered(), context: new(entraContext(hostUUID, &others)), want: removeSent,
		},
		{
			// Deletes are not wrapped in <Atomic>, so an ungated mixed removal would delete the device nodes, take a
			// rejection on the user nodes, and still read as a completed removal. Holding keeps the removal whole.
			name:   "delivered mixed-scope profile, host awaiting first sign-in",
			syncML: append(windowsTestProfileSyncML("Experience/AllowCortana"), userScoped...),
			row:    delivered(), context: new(entraContext(hostUUID, &others)), want: removeHeld,
		},
		{
			// The install was held by this same gate and never sent, so there is nothing in any user's hive to delete. This
			// row shape (NULL status, no command, the hold detail) is the only proof of never-delivered available here.
			name: "install held by the gate and never sent, host awaiting first sign-in", syncML: userScoped,
			row:     sourceRow(fleet.MDMOperationTypeInstall, nil, fleet.WindowsUserScopeHoldDetail),
			context: new(entraContext(hostUUID, &others)), want: removeDropped,
		},
		{
			// A failed install is NOT proof that nothing was applied: a non-atomic profile can apply earlier commands before a
			// later one fails. Dropping the row would leave those settings enforced with nothing tracking them.
			name: "install failed, host awaiting first sign-in", syncML: userScoped,
			row:     sourceRow(fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, "some other failure"),
			context: new(entraContext(hostUUID, &others)), want: removeHeld,
		},
		{
			// The custom-host-vitals and SCIM resend paths set exactly `status = NULL, detail = NULL, command_uuid = ''` on
			// profiles that ARE installed. That shape must never be mistaken for a profile that never shipped.
			name: "install reset for resend, host awaiting first sign-in", syncML: userScoped,
			row:     sourceRow(fleet.MDMOperationTypeInstall, nil, ""),
			context: new(entraContext(hostUUID, &others)), want: removeHeld,
		},
		{
			// A hold lasts until the user signs in, which can be days, and the row keeps a NULL status the whole time.
			name: "removal already held, host awaiting first sign-in", syncML: userScoped,
			row:     sourceRow(fleet.MDMOperationTypeRemove, nil, fleet.WindowsUserScopeRemoveHoldDetail),
			context: new(entraContext(hostUUID, &others)), want: removeHeldQuietly,
		},
		{
			// The profile was delivered to a person before fleetd moved the enrollment, so a <Delete> would miss their hive.
			name: "delivered user-scoped profile, enrollment bound to SYSTEM", syncML: userScoped, row: delivered(),
			context: new(systemBoundContext(hostUUID)), want: removeHeld,
			wantDetail: fleet.WindowsUserScopeRemoveHoldDetailSystem,
		},
		{
			name: "install held by the gate and never sent, enrollment bound to SYSTEM", syncML: userScoped,
			row:     sourceRow(fleet.MDMOperationTypeInstall, nil, fleet.WindowsUserScopeHoldDetailSystem),
			context: new(systemBoundContext(hostUUID)), want: removeDropped,
		},
		{
			name: "removal already held, enrollment bound to SYSTEM", syncML: userScoped,
			row:     sourceRow(fleet.MDMOperationTypeRemove, nil, fleet.WindowsUserScopeRemoveHoldDetailSystem),
			context: new(systemBoundContext(hostUUID)), want: removeHeldQuietly,
		},
		{
			name:   "delivered device-scoped profile, enrollment bound to SYSTEM",
			syncML: windowsTestProfileSyncML("Experience/AllowCortana"), row: delivered(),
			context: new(systemBoundContext(hostUUID)), want: removeSent,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userContexts := map[string]fleet.WindowsEnrollmentUserContext{}
			if tc.context != nil {
				userContexts[hostUUID] = *tc.context
			}

			// No profile is desired for the team, so the host's one row is the pending removal under test.
			result := runWindowsReconcileOnce(t, windowsReconcileSnapshot{
				hosts:        []*fleet.WindowsHostReconcileInfo{{HostID: 1, UUID: hostUUID, TeamID: &teamID}},
				current:      map[string][]*fleet.MDMWindowsProfilePayload{hostUUID: {tc.row}},
				contents:     map[string][]byte{removedProfile: tc.syncML},
				userContexts: userContexts,
			})

			row := result.upsertFor(hostUUID, removedProfile)
			if tc.want == removeSent {
				require.True(t, result.hasDeleteCommand(), "the removal must go out")
				require.Empty(t, result.deletedRows, "a sent removal resolves on the command ack, not here")
				require.Nil(t, row, "a sent removal is recorded by the enqueue path, not the final pass")
				return
			}

			result.requireNoDeleteCommands(t, "no <Delete> may be sent while the host has no MDM user context")

			if tc.want == removeDropped {
				require.Nil(t, row, "a removal with nothing to delete is resolved, not held")
				require.Len(t, result.deletedRows, 1,
					"a profile that never reached the device must have its row dropped rather than wait for a user")
				require.Contains(t, result.deletedPairs(), hostProfileKey{hostUUID: hostUUID, profileUUID: removedProfile})
				return
			}

			require.Empty(t, result.deletedRows, "a held removal keeps its row: the setting may still be on the device")
			if tc.want == removeHeldQuietly {
				require.Nil(t, row, "an unchanged hold must not be rewritten every pass")
				return
			}

			require.NotNil(t, row, "the hold must be recorded so it is visible rather than silent")
			require.Nil(t, row.Status, "a held removal stays pending (NULL status) so the reconciler revisits it")
			require.Equal(t, fleet.MDMOperationTypeRemove, row.OperationType)
			wantDetail := tc.wantDetail
			if wantDetail == "" {
				wantDetail = fleet.WindowsUserScopeRemoveHoldDetail
			}
			require.Equal(t, wantDetail, row.Detail)
			require.Empty(t, row.CommandUUID, "a held row must not point at a command that was never enqueued")
		})
	}
}

// TestReconcileWindowsProfilesPartitionsRemovalsByUserContext covers one removed profile across hosts in different user-context
// states. A single <Delete> is addressed to many hosts, so the gate has to split the target rather than decide per profile.
func TestReconcileWindowsProfilesPartitionsRemovalsByUserContext(t *testing.T) {
	const (
		removedProfile = "removed-profile-uuid"
		hostReady      = "host-ready"
		hostOOBE       = "host-oobe"
		hostFleetd     = "host-fleetd"
	)
	teamID := uint(1)
	signedIn := fleet.WindowsMDMLoginStatusUser
	others := fleet.WindowsMDMLoginStatusOthers

	snapshot := windowsReconcileSnapshot{
		contents: map[string][]byte{removedProfile: windowsTestUserProfileSyncML("Experience/AllowWindowsSpotlight")},
		current:  map[string][]*fleet.MDMWindowsProfilePayload{},
		userContexts: map[string]fleet.WindowsEnrollmentUserContext{
			hostReady:  entraContext(hostReady, &signedIn),
			hostOOBE:   entraContext(hostOOBE, &others),
			hostFleetd: programmaticContext(hostFleetd),
		},
	}
	for i, hostUUID := range []string{hostReady, hostOOBE, hostFleetd} {
		snapshot.hosts = append(snapshot.hosts, &fleet.WindowsHostReconcileInfo{HostID: uint(i + 1), UUID: hostUUID, TeamID: &teamID})
		snapshot.current[hostUUID] = []*fleet.MDMWindowsProfilePayload{installedRow(removedProfile, "Removed", hostUUID)}
	}

	result := runWindowsReconcileOnce(t, snapshot)

	require.ElementsMatch(t, []string{hostReady, hostFleetd}, result.deleteCommandHosts,
		"only the host awaiting first sign-in is withheld from the removal")
	require.Empty(t, result.deletedRows, "a held removal keeps its row; the hosts that were sent a <Delete> resolve on the ack")

	held := result.upsertFor(hostOOBE, removedProfile)
	require.NotNil(t, held, "the withheld host must have its wait recorded")
	require.Equal(t, fleet.WindowsUserScopeRemoveHoldDetail, held.Detail)
	require.Nil(t, result.upsertFor(hostReady, removedProfile), "a sent removal is recorded by the enqueue path")
	require.Nil(t, result.upsertFor(hostFleetd, removedProfile), "a sent removal is recorded by the enqueue path")
}

// TestReconcileWindowsProfilesDeletesRowAfterTransferToMirroredTeam covers transferring a host between two teams whose profiles
// enforce the same LocURIs. Unlike the deleted-profile case, the outgoing profile still exists (it just no longer applies here)
// and the protecting profile is not installed yet: it is only desired, and it installs on this same tick.
func TestReconcileWindowsProfilesDeletesRowAfterTransferToMirroredTeam(t *testing.T) {
	const (
		hostUUID     = "transferred-host"
		teamAProfile = "team-a-profile-uuid"
		teamBProfile = "team-b-profile-uuid"
	)
	// Mirrored profiles: two distinct profiles, in two distinct teams, enforcing an identical LocURI set.
	mirrored := windowsTestProfileSyncML("Experience/AllowCortana")
	teamBID := uint(2)

	// The host has already been moved to team B, still carrying the verified row for team A's profile.
	result := runWindowsReconcileOnce(t, windowsReconcileSnapshot{
		hosts: []*fleet.WindowsHostReconcileInfo{{HostID: 1, UUID: hostUUID, TeamID: &teamBID}},
		profiles: []*fleet.WindowsProfileForReconcile{
			{ProfileUUID: teamBProfile, ProfileName: "Mirrored", TeamID: teamBID, Checksum: []byte(windowsReconcileTestChecksum)},
		},
		current: map[string][]*fleet.MDMWindowsProfilePayload{
			hostUUID: {installedRow(teamAProfile, "Mirrored", hostUUID)},
		},
		contents: map[string][]byte{teamAProfile: mirrored, teamBProfile: mirrored},
	})

	result.requireNoDeleteCommands(t, "the transfer must not open an enforcement gap on a LocURI the incoming profile still enforces")
	// Only the outgoing team's row is dropped, keyed by (profile, host), so the profile itself and other hosts still in team A are untouched.
	require.Len(t, result.deletedRows, 1, "the outgoing team's row must not stay listed alongside the incoming team's profile")
	require.Contains(t, result.deletedPairs(), hostProfileKey{hostUUID: hostUUID, profileUUID: teamAProfile})
}

// TestReconcileWindowsProfilesSkipsInsertLag covers the asymmetric race
// where a profile was just inserted on the primary but the replica
// hasn't caught up: GetMDMWindowsProfilesContents (replica) misses the
// row even though GetExistingMDMWindowsProfileUUIDs (primary) sees it.
// Without the skip-and-continue, the cron would error out with
// "missing profile content", leave the cursor unchanged, and re-fire the
// same race every 30s until the replica converges. The fix: log + skip
// + advance the cursor; the hosts stay in the listing universe and the
// next tick picks them up after replication catches up.
func TestReconcileWindowsProfilesSkipsInsertLag(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	freshProfile := &fleet.MDMWindowsConfigProfile{
		ProfileUUID: "fresh-profile-uuid",
		Name:        "Just-Inserted-On-Primary",
		SyncML:      []byte(`<Replace><Item><Target><LocURI>./Test</LocURI></Target><Data>v</Data></Item></Replace>`),
	}
	hostToProfile := map[string]*fleet.MDMWindowsConfigProfile{
		"host-a": freshProfile,
	}
	setupReconcilerTest(ds, hostToProfile)

	// Simulate insert-lag: the existence pre-check (primary) finds the
	// profile, but the content fetch (replica) returns nothing because
	// replication hasn't caught up to the just-committed insert.
	ds.GetMDMWindowsProfilesContentsFunc = func(ctx context.Context, profileUUIDs []string) (map[string]fleet.MDMWindowsProfileContents, error) {
		return map[string]fleet.MDMWindowsProfileContents{}, nil
	}

	err := ReconcileWindowsProfiles(ctx, ds, logger, false)
	require.NoError(t, err, "insert-lag must not fail the tick; the cursor must advance so the next tick can retry")
	require.True(t, ds.GetExistingMDMWindowsProfileUUIDsFuncInvoked,
		"existence pre-check still runs (it confirms the profile exists on primary)")
	require.False(t, ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHostsFuncInvoked,
		"no install command should be enqueued when content is not yet visible")
}

// TestReconcileWindowsProfilesEmptyPopulation covers the cron's two
// terminating branches when there is no pending Windows MDM work.
// A fresh ("") cursor stays empty and writes nothing. A non-empty cursor
// (left over from a prior partial pass) is reset to "" exactly once. In
// both cases the cron returns nil and the per-host / per-profile mocks
// are never reached, so leaving them nil on the mock store is itself an
// implicit assertion.
func TestReconcileWindowsProfilesEmptyPopulation(t *testing.T) {
	cases := []struct {
		name            string
		initialCursor   string
		wantSetCalls    int
		wantFinalCursor string
	}{
		{
			name:            "fresh cursor and no work is a no-op",
			initialCursor:   "",
			wantSetCalls:    0,
			wantFinalCursor: "",
		},
		{
			name:            "non-empty cursor is reset to empty once",
			initialCursor:   "left-over-host-uuid",
			wantSetCalls:    1,
			wantFinalCursor: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			ds := new(mock.Store)
			stubFleetWindowsProfileEnsure(ds)
			logger := slog.New(slog.DiscardHandler)
			cursor := tc.initialCursor
			var setCalls int

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.MDM.WindowsEnabledAndConfigured = true
				return cfg, nil
			}
			ds.GetMDMWindowsReconcileCursorFunc = func(ctx context.Context) (string, error) {
				return cursor, nil
			}
			ds.SetMDMWindowsReconcileCursorFunc = func(ctx context.Context, c string) error {
				cursor = c
				setCalls++
				return nil
			}
			ds.GetWindowsProfileReconcileSnapshotFunc = func(ctx context.Context, after string, batch int) (
				[]*fleet.WindowsHostReconcileInfo,
				[]*fleet.WindowsProfileForReconcile,
				map[uint]map[uint]struct{},
				map[string][]*fleet.MDMWindowsProfilePayload,
				error,
			) {
				return nil, nil, nil, nil, nil
			}

			require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
			require.Equal(t, tc.wantSetCalls, setCalls)
			require.Equal(t, tc.wantFinalCursor, cursor)
		})
	}
}

// setReconcileWindowsBudgets sets the three drain-loop tunables for the duration of a test and restores them on cleanup.
func setReconcileWindowsBudgets(t *testing.T, scanBatch, deliveryCap int, scanBudget time.Duration) {
	t.Helper()
	savedBatch := reconcileWindowsProfilesBatchSize
	savedCap := reconcileWindowsProfilesDeliveryCap
	savedBudget := reconcileWindowsProfilesScanBudget
	t.Cleanup(func() {
		reconcileWindowsProfilesBatchSize = savedBatch
		reconcileWindowsProfilesDeliveryCap = savedCap
		reconcileWindowsProfilesScanBudget = savedBudget
	})
	reconcileWindowsProfilesBatchSize = scanBatch
	reconcileWindowsProfilesDeliveryCap = deliveryCap
	reconcileWindowsProfilesScanBudget = scanBudget
}

// setKeys returns the keys of a set as a slice (order unspecified).
func setKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// windowSnapshotFunc returns a GetWindowsProfileReconcileSnapshot stub that pages allHosts (ascending) into windows of the
// requested batch size, honoring the `after` cursor, and returns the given profiles for every non-empty window. Hosts present in
// `delivered` get a matching verified install row per profile, so a delivered host no longer computes as work (modeling the real
// upsert flipping rows to verified) and a later full pass is a true no-op. If calls is non-nil it is incremented per invocation.
func windowSnapshotFunc(
	allHosts []string,
	profiles []*fleet.WindowsProfileForReconcile,
	delivered map[string]struct{},
	calls *int,
) func(context.Context, string, int) ([]*fleet.WindowsHostReconcileInfo, []*fleet.WindowsProfileForReconcile, map[uint]map[uint]struct{}, map[string][]*fleet.MDMWindowsProfilePayload, error) {
	return func(_ context.Context, after string, batch int) (
		[]*fleet.WindowsHostReconcileInfo,
		[]*fleet.WindowsProfileForReconcile,
		map[uint]map[uint]struct{},
		map[string][]*fleet.MDMWindowsProfilePayload,
		error,
	) {
		if calls != nil {
			*calls++
		}
		var hosts []*fleet.WindowsHostReconcileInfo
		for i, h := range allHosts {
			if h > after {
				hosts = append(hosts, &fleet.WindowsHostReconcileInfo{HostID: uint(i + 1), UUID: h}) //nolint:gosec
				if len(hosts) == batch {
					break
				}
			}
		}
		if len(hosts) == 0 {
			return nil, nil, nil, nil, nil
		}
		currentByHost := map[string][]*fleet.MDMWindowsProfilePayload{}
		for _, h := range hosts {
			if _, ok := delivered[h.UUID]; !ok {
				continue
			}
			for _, p := range profiles {
				currentByHost[h.UUID] = append(currentByHost[h.UUID], &fleet.MDMWindowsProfilePayload{
					ProfileUUID:   p.ProfileUUID,
					HostUUID:      h.UUID,
					Checksum:      p.Checksum,
					OperationType: fleet.MDMOperationTypeInstall,
					Status:        &fleet.MDMDeliveryVerified,
				})
			}
		}
		return hosts, profiles, nil, currentByHost, nil
	}
}

// newDrainLoopTestDS wires a mock.Store for ReconcileWindowsProfiles drain-loop tests: Windows MDM enabled, a cursor backed by
// *cursor, the windowing snapshot over allHosts/profiles, and the downstream execute stubs a non-variable install needs. Enqueued
// hosts are recorded in `delivered` so a later pass is a no-op. Observe results via *cursor, the `delivered` set, and *calls.
func newDrainLoopTestDS(
	ds *mock.Store,
	allHosts []string,
	profiles []*fleet.WindowsProfileForReconcile,
	delivered map[string]struct{},
	cursor *string,
	calls *int,
) {
	stubFleetWindowsProfileEnsure(ds)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		cfg := &fleet.AppConfig{}
		cfg.MDM.WindowsEnabledAndConfigured = true
		return cfg, nil
	}
	ds.GetMDMWindowsReconcileCursorFunc = func(ctx context.Context) (string, error) { return *cursor, nil }
	ds.SetMDMWindowsReconcileCursorFunc = func(ctx context.Context, c string) error {
		*cursor = c
		return nil
	}
	ds.GetWindowsProfileReconcileSnapshotFunc = windowSnapshotFunc(allHosts, profiles, delivered, calls)
	ds.GetMDMWindowsProfilesContentsFunc = func(ctx context.Context, uuids []string) (map[string]fleet.MDMWindowsProfileContents, error) {
		out := map[string]fleet.MDMWindowsProfileContents{}
		for _, p := range profiles {
			out[p.ProfileUUID] = fleet.MDMWindowsProfileContents{
				SyncML:   []byte(`<Replace><Item><Target><LocURI>./Test</LocURI></Target><Data>v</Data></Item></Replace>`),
				Checksum: p.Checksum,
			}
		}
		return out, nil
	}
	ds.GetExistingMDMWindowsProfileUUIDsFunc = func(ctx context.Context, uuids []string) (map[string]struct{}, error) {
		out := map[string]struct{}{}
		for _, p := range profiles {
			out[p.ProfileUUID] = struct{}{}
		}
		return out, nil
	}
	ds.GetGroupedCertificateAuthoritiesFunc = func(ctx context.Context, includeSecrets bool) (*fleet.GroupedCertificateAuthorities, error) {
		return &fleet.GroupedCertificateAuthorities{}, nil
	}
	ds.MDMWindowsBulkInsertCommandsFunc = func(ctx context.Context, cmds []*fleet.MDMWindowsCommand) error { return nil }
	ds.MDMWindowsEnqueueCommandAndUpsertHostProfilesFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		for _, h := range hostUUIDs {
			delivered[h] = struct{}{}
		}
		return nil
	}
	ds.BulkUpsertMDMWindowsHostProfilesFunc = func(ctx context.Context, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		return nil
	}
	ds.BulkUpsertMDMManagedCertificatesFunc = func(ctx context.Context, payload []*fleet.MDMManagedCertificate) error {
		return nil
	}
}

// TestReconcileWindowsProfilesDeliveryCapThrottlesPerTick exercises the within-tick drain loop's delivery cap: with a large scan
// window but a small per-tick delivery cap, a bulk change (every enrolled host needs the same profile) is throttled to
// deliveryCap hosts per tick, the cursor advances only to the last delivered host, and successive ticks drain the remainder until
// the host space is exhausted (cursor resets to ""). This preserves the writer-pressure smoothing the legacy 2000-host batch
// provided.
func TestReconcileWindowsProfilesDeliveryCapThrottlesPerTick(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	// Large scan window (the whole fleet fits in one window), small delivery cap, no wall-clock limit.
	setReconcileWindowsBudgets(t, 100 /*scanBatch*/, 3 /*deliveryCap*/, time.Hour)

	allHosts := []string{"h00", "h01", "h02", "h03", "h04", "h05", "h06", "h07", "h08", "h09"}
	profiles := []*fleet.WindowsProfileForReconcile{{ProfileUUID: "shared-profile", ProfileName: "Shared", TeamID: 0, Checksum: []byte("c")}}
	delivered := map[string]struct{}{}
	var cursor string
	newDrainLoopTestDS(ds, allHosts, profiles, delivered, &cursor, nil)

	// Capture exactly which hosts each enqueue delivered (still marking them delivered for convergence).
	var deliveredBatches [][]string
	ds.MDMWindowsEnqueueCommandAndUpsertHostProfilesFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
		deliveredBatches = append(deliveredBatches, append([]string{}, hostUUIDs...))
		for _, h := range hostUUIDs {
			delivered[h] = struct{}{}
		}
		return nil
	}

	// Tick 1: deliver the first 3 hosts (contiguous prefix); cursor advances to the last delivered host.
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Equal(t, "h02", cursor)
	require.Equal(t, [][]string{{"h00", "h01", "h02"}}, deliveredBatches)

	// Ticks 2-3: next 3 hosts each.
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Equal(t, "h05", cursor)
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Equal(t, "h08", cursor)

	// Tick 4: final host (short window) drains and resets the cursor.
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Empty(t, cursor)

	// Tick 5: empty fleet pass, cursor stays reset, nothing re-delivered.
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Empty(t, cursor)

	// Every host was delivered exactly once across the ticks.
	var all []string
	for _, b := range deliveredBatches {
		all = append(all, b...)
	}
	require.ElementsMatch(t, allHosts, all)
}

// TestReconcileWindowsProfilesDrainsMultipleWindowsPerTick covers the core drain behavior the other tests don't: when the delivery
// cap spans several scan windows, one tick reads window after window (cheap indexed reads) accumulating delivered hosts until the
// cap is reached mid-window. With scanBatch=2 and cap=5 over 6 hosts that all need work, tick 1 makes 3 snapshot reads (delivering
// 2+2+1) and stops at the 5th host; tick 2 delivers the remainder and resets the cursor.
func TestReconcileWindowsProfilesDrainsMultipleWindowsPerTick(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	setReconcileWindowsBudgets(t, 2 /*scanBatch*/, 5 /*deliveryCap*/, time.Hour)

	allHosts := []string{"h0", "h1", "h2", "h3", "h4", "h5"}
	profiles := []*fleet.WindowsProfileForReconcile{{ProfileUUID: "p", ProfileName: "P", TeamID: 0, Checksum: []byte("c")}}
	delivered := map[string]struct{}{}
	var cursor string
	var snapshotCalls int
	newDrainLoopTestDS(ds, allHosts, profiles, delivered, &cursor, &snapshotCalls)

	// Tick 1: drains 3 windows (2+2+1) to reach the cap of 5, stopping mid-third-window at h4.
	snapshotCalls = 0
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Equal(t, 3, snapshotCalls, "one tick should read multiple windows to fill the cap")
	require.Equal(t, "h4", cursor)
	require.ElementsMatch(t, []string{"h0", "h1", "h2", "h3", "h4"}, setKeys(delivered))

	// Tick 2: delivers the last host; the short final window resets the cursor.
	snapshotCalls = 0
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Empty(t, cursor)
	require.ElementsMatch(t, allHosts, setKeys(delivered))

	// Tick 3: full no-op pass over the now all-delivered fleet, cursor stays reset.
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Empty(t, cursor)
}

// TestReconcileWindowsProfilesScanBudgetHaltsDrain exercises the scan-budget branch of the drain loop: when the wall-clock budget
// is already exhausted, the tick stops after the first scanned window and persists the cursor at the last scanned host (it does
// NOT keep draining to the end of the fleet, and does NOT reset the cursor). The next tick resumes from there.
func TestReconcileWindowsProfilesScanBudgetHaltsDrain(t *testing.T) {
	ctx := context.Background()
	ds := new(mock.Store)
	logger := slog.New(slog.DiscardHandler)

	// Small windows, generous delivery cap (so the cap never governs), and an already-expired scan budget so the loop halts after
	// the first window.
	setReconcileWindowsBudgets(t, 2 /*scanBatch*/, 1000 /*deliveryCap*/, time.Nanosecond)

	allHosts := []string{"h0", "h1", "h2", "h3", "h4", "h5"}
	// No profiles => no work; this test is purely about the scan/cursor mechanics, so execute is never reached.
	delivered := map[string]struct{}{}
	var cursor string
	var snapshotCalls int
	newDrainLoopTestDS(ds, allHosts, nil /*profiles*/, delivered, &cursor, &snapshotCalls)

	// Tick 1: the budget is already spent, so only the first window is scanned and the cursor advances to its last host (not reset).
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Equal(t, 1, snapshotCalls)
	require.Equal(t, "h1", cursor)

	// Tick 2: resumes from the persisted cursor, reads the NEXT window and advances again, confirming progress isn't lost.
	snapshotCalls = 0
	require.NoError(t, ReconcileWindowsProfiles(ctx, ds, logger, false))
	require.Equal(t, 1, snapshotCalls)
	require.Equal(t, "h3", cursor)
}

func TestRekeyWindowsDevice(t *testing.T) {
	ds := new(mock.Store)
	kv := new(mock.KVStore)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{
		KeyValueStore: kv,
	})

	var credsHash *[]byte
	const testEnrollmentID uint = 123
	// Captured before the local `syncml` string variable below shadows the syncml package.
	pollScheduleLocURI := syncml.DMClientPollIntervalLocURI
	invalidCredentialsStatus := syncml.CmdStatusInvalidCredentials
	enrollmentHostUUID := "host-uuid-123"
	ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
		return &fleet.MDMWindowsEnrolledDevice{
			ID:              testEnrollmentID,
			MDMDeviceID:     "device",
			HostUUID:        enrollmentHostUUID,
			CredentialsHash: credsHash,
			// Loaded as 1 so the per-session refresh fires when the pending fetch returns empty (asserted at the end of
			// the test); a device loaded with the flag at 0 skips the refresh entirely.
			HasPendingCommands: true,
			// Already announced, so the deferred mdm_enrolled path short-circuits: this test is about rekeying.
			EnrolledActivityAt: new(time.Now()),
		}, nil
	}

	hostSeenAt := time.Now()
	var hostLookupErr error
	ds.WindowsHostLiteByUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.HostLite, error) {
		return &fleet.HostLite{ID: 1, UUID: hostUUID, SeenTime: hostSeenAt}, hostLookupErr
	}

	ds.MDMWindowsUpdateEnrolledDeviceCredentialsFunc = func(ctx context.Context, deviceId string, credentialsHash []byte) error {
		require.Equal(t, "device", deviceId)
		credsHash = &credentialsHash
		return nil
	}

	ackCalled := 0
	ds.MDMWindowsAcknowledgeEnrolledDeviceCredentialsFunc = func(ctx context.Context, deviceId string) error {
		require.Equal(t, "device", deviceId)
		ackCalled++
		return nil
	}

	// Each saved message's CmdRefs, so the test can tell exactly which device responses were persisted.
	var savedCmdRefs [][]string
	ds.MDMWindowsSaveResponseFunc = func(ctx context.Context, enrolledDevice *fleet.MDMWindowsEnrolledDevice, enrichedSyncML fleet.EnrichedSyncML,
		commandIDsBeingResent []string,
	) (*fleet.MDMWindowsSaveResponseResult, error) {
		savedCmdRefs = append(savedCmdRefs, enrichedSyncML.CmdRefUUIDs)
		return nil, nil
	}

	// Keep the raw nonce the service stores so the device digest is built against the nonce currently in effect.
	var nonce string
	var nonceSetCalls int
	var lastNonceTTL time.Duration
	kv.SetFunc = func(ctx context.Context, key string, value string, expireTime time.Duration) error {
		nonce = value
		nonceSetCalls++
		lastNonceTTL = expireTime
		return nil
	}
	kv.GetFunc = func(ctx context.Context, key string) (*string, error) {
		return &nonce, nil
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			ServerSettings: fleet.ServerSettings{
				ServerURL: "fake-mdm-server.com",
			},
		}, nil
	}

	syncml := `<SyncML xmlns="SYNCML:SYNCML1.2">
  <SyncHdr>
    <VerDTD>1.2</VerDTD>
    <VerProto>DM/1.2</VerProto>
    <SessionID>1</SessionID>
    <MsgID>1</MsgID>
    <Target>
      <LocURI>fake-mdm-server.com</LocURI>
    </Target>
    <Source>
      <LocURI>device</LocURI>
    </Source>
  </SyncHdr>
  <SyncBody>
    <Alert>
      <CmdID>2</CmdID>
      <Data>1201</Data>
    </Alert>
    <Status>
      <CmdID>3</CmdID>
      <MsgRef>1</MsgRef>
      <CmdRef>pending-cmd-uuid</CmdRef>
      <Cmd>Replace</Cmd>
      <Data>200</Data>
    </Status>
    <Final />
  </SyncBody>
</SyncML>`

	var req *fleet.SyncML
	err := xml.Unmarshal([]byte(syncml), &req)
	require.NoError(t, err)

	// A legacy enrollment is not rekeyed when it has no linked host, its host is missing, or the host was not seen past the cutoff.
	for _, tc := range []struct {
		hostUUID  string
		lookupErr error
		seenAt    time.Time
	}{
		{hostUUID: "", seenAt: time.Now()},
		{hostUUID: "host-uuid-123", lookupErr: &notFoundError{}},
		{hostUUID: "host-uuid-123", seenAt: time.Now().Add(-windowsMDMRekeyMaxOffline - time.Hour)},
	} {
		enrollmentHostUUID, hostLookupErr, hostSeenAt = tc.hostUUID, tc.lookupErr, tc.seenAt
		_, err = svc.GetMDMWindowsManagementResponse(ctx, req)
		require.ErrorContains(t, err, "device was not MDM enrolled")
		require.Nil(t, credsHash)
	}

	// Any other lookup failure also refuses the rekey, but surfaces the error instead of posing as an unknown device.
	enrollmentHostUUID, hostLookupErr = "host-uuid-123", errors.New("boom")
	_, err = svc.GetMDMWindowsManagementResponse(ctx, req)
	require.ErrorContains(t, err, "check windows rekey eligibility")
	require.Nil(t, credsHash)

	hostLookupErr, hostSeenAt = nil, time.Now()
	res, err := svc.GetMDMWindowsManagementResponse(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, res)

	seenStatuses := 0
	seenReplaces := 0
	seenOther := 0
	var username string
	var password string
	for _, cmd := range res.SyncBody.Raw {
		switch cmd.XMLName.Local {
		case fleet.CmdStatus:
			require.Equal(t, "200", *cmd.Data)
			seenStatuses++
		case fleet.CmdReplace:
			containsAuthReplace := strings.Contains(cmd.GetTargetURI(), "AAuthName") || strings.Contains(cmd.GetTargetURI(), "AAuthSecret")
			require.True(t, containsAuthReplace, "Replace command should be for AAuthName or AAuthSecret")
			seenReplaces++

			if strings.Contains(cmd.GetTargetURI(), "AAuthName") {
				username = cmd.GetTargetData()
			} else if strings.Contains(cmd.GetTargetURI(), "AAuthSecret") {
				password = cmd.GetTargetData()
			}
		default:
			seenOther++
		}
	}

	assert.Equal(t, 1, seenStatuses, "should have one Status command")
	assert.Equal(t, 2, seenReplaces, "should have two Replace commands")
	assert.Equal(t, 0, seenOther, "should not have other commands")

	// Respond with no credentials again to get a nonce
	res, err = svc.GetMDMWindowsManagementResponse(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, res)

	// Require Chal in header
	require.Len(t, res.SyncBody.Raw, 1, "should short circuit with challenge")
	chalFound := false
	for _, cmd := range res.SyncBody.Raw {
		if cmd.Chal != nil {
			chalFound = true
			// The service stored the raw nonce (captured by kv.SetFunc) and returned its base64 form here.
			require.Equal(t, base64.StdEncoding.EncodeToString([]byte(nonce)), *cmd.Chal.Meta.NextNonce.Content)
			break
		}
	}
	require.True(t, chalFound, "should have challenge command")
	require.Empty(t, savedCmdRefs, "device responses must not be saved before the device authenticates")

	// Now respond with credentials to ack the rekey
	// WE only need to mock this as we short-circuit when challenging or invalid creds
	ds.MDMWindowsGetPendingCommandsFunc = func(ctx context.Context, enrollmentID uint) ([]*fleet.MDMWindowsCommand, error) {
		require.Equal(t, testEnrollmentID, enrollmentID)
		// A still-pending internal poll-schedule Replace must NOT block the per-session refresh: the
		// has_pending_commands flag excludes poll commands by definition, so the refresh gate must too.
		return []*fleet.MDMWindowsCommand{
			{
				CommandUUID:  "poll-schedule-cmd-uuid",
				RawCommand:   []byte(`<Replace><CmdID>poll-schedule-cmd-uuid</CmdID></Replace>`),
				TargetLocURI: pollScheduleLocURI,
			},
		}, nil
	}
	ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
		return document, nil
	}
	// No NON-POLL pending commands means the session has drained the flag-relevant queue, so the service refreshes the
	// denormalized has_pending_commands flag (at most once per session).
	ds.MDMWindowsRefreshHasPendingCommandsFunc = func(ctx context.Context, enrollmentID uint) error {
		require.Equal(t, testEnrollmentID, enrollmentID)
		return nil
	}
	ds.GetWindowsMDMCommandsForResendingFunc = func(ctx context.Context, enrollmentID uint, failedCommandIds []string) ([]*fleet.MDMWindowsCommand, error) {
		return []*fleet.MDMWindowsCommand{}, nil
	}

	// parseSyncML unmarshals into a fresh struct because xml.Unmarshal appends repeated elements to an existing struct's slices.
	parseSyncML := func(raw string) *fleet.SyncML {
		var msg *fleet.SyncML
		require.NoError(t, xml.Unmarshal([]byte(raw), &msg))
		return msg
	}

	// credsSyncML builds a check-in with the given message ID, auth digest, and SyncBody commands.
	credsSyncML := func(msgID string, digest []byte, body string) *fleet.SyncML {
		return parseSyncML(fmt.Sprintf(`<SyncML xmlns="SYNCML:SYNCML1.2">
  <SyncHdr>
    <VerDTD>1.2</VerDTD>
    <VerProto>DM/1.2</VerProto>
    <SessionID>1</SessionID>
    <MsgID>%s</MsgID>
    <Target>
      <LocURI>fake-mdm-server.com</LocURI>
    </Target>
    <Source>
      <LocURI>device</LocURI>
    </Source>
	<Cred>
		<Meta>
        <Format xmlns="syncml:metinf">b64</Format>
        <Type xmlns="syncml:metinf">syncml:auth-md5</Type>
      </Meta>
      <Data>%s</Data>
	</Cred>
  </SyncHdr>
  <SyncBody>
%s
    <Final />
  </SyncBody>
</SyncML>`, msgID, base64.StdEncoding.EncodeToString(digest), body))
	}
	const sessionStartBody = `    <Alert>
      <CmdID>2</CmdID>
      <Data>1201</Data>
    </Alert>
    <Status>
      <CmdID>3</CmdID>
      <MsgRef>1</MsgRef>
      <CmdRef>pending-cmd-uuid</CmdRef>
      <Cmd>Replace</Cmd>
      <Data>200</Data>
    </Status>`
	const resultsBody = `    <Status>
      <CmdID>2</CmdID>
      <MsgRef>1</MsgRef>
      <CmdRef>get-cmd-uuid</CmdRef>
      <Cmd>Get</Cmd>
      <Data>200</Data>
    </Status>
    <Results>
      <CmdID>3</CmdID>
      <MsgRef>1</MsgRef>
      <CmdRef>get-cmd-uuid</CmdRef>
      <Item>
        <Source>
          <LocURI>./DevDetail/Ext/Microsoft/DeviceName</LocURI>
        </Source>
        <Data>DESKTOP-TEST</Data>
      </Item>
    </Results>`

	// Wrong credentials are challenged again and the device responses are still not saved.
	challengeNonce := nonce
	res, err = svc.GetMDMWindowsManagementResponse(ctx, credsSyncML("1", hashMDMCredentials(username, "wrong-password", nonce), sessionStartBody))
	require.NoError(t, err)
	require.Len(t, res.SyncBody.Raw, 1, "should short circuit with challenge")
	require.NotNil(t, res.SyncBody.Raw[0].Chal)
	require.Equal(t, invalidCredentialsStatus, *res.SyncBody.Raw[0].Data)
	require.Empty(t, savedCmdRefs, "device responses must not be saved with invalid credentials")
	require.NotEqual(t, challengeNonce, nonce, "invalid credentials should rotate the nonce")
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte(nonce)), *res.SyncBody.Raw[0].Chal.Meta.NextNonce.Content)

	// The retry must authenticate against the rotated nonce. MsgID 1 starts the session, so the nonce TTL is not refreshed.
	nonceSetCalls = 0
	res, err = svc.GetMDMWindowsManagementResponse(ctx, credsSyncML("1", hashMDMCredentials(username, password, nonce), sessionStartBody))
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, 1, ackCalled, "acknowledge should have been called once")
	require.Equal(t, [][]string{{"pending-cmd-uuid"}}, savedCmdRefs, "device responses should be saved once the device authenticates")
	require.Zero(t, nonceSetCalls, "the nonce TTL must not be refreshed at session start")
	require.True(t, ds.MDMWindowsRefreshHasPendingCommandsFuncInvoked,
		"refresh should run when no non-poll commands are pending, even with a poll-schedule command still queued")

	// A mid-session message carrying Results that fails authentication is challenged and its Results are not saved.
	savedCmdRefs = nil
	res, err = svc.GetMDMWindowsManagementResponse(ctx, credsSyncML("2", hashMDMCredentials(username, "wrong-password", nonce), resultsBody))
	require.NoError(t, err)
	require.Len(t, res.SyncBody.Raw, 1, "should short circuit with challenge")
	require.NotNil(t, res.SyncBody.Raw[0].Chal)
	require.Equal(t, invalidCredentialsStatus, *res.SyncBody.Raw[0].Data)
	require.Empty(t, savedCmdRefs, "mid-session Results must not be saved with invalid credentials")

	// The resent message authenticates, its Results are saved, and the session nonce is kept alive for the rest of the session.
	nonceSetCalls = 0
	sessionNonce := nonce
	res, err = svc.GetMDMWindowsManagementResponse(ctx, credsSyncML("2", hashMDMCredentials(username, password, nonce), resultsBody))
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, [][]string{{"get-cmd-uuid", "get-cmd-uuid"}}, savedCmdRefs, "mid-session Status and Results should be saved")
	require.Equal(t, 1, nonceSetCalls, "the nonce TTL should be refreshed on an authenticated mid-session message")
	require.Equal(t, sessionNonce, nonce, "refreshing the TTL must keep the session nonce")
	require.Equal(t, windowsMDMAuthNonceTTL, lastNonceTTL)
}

func hashMDMCredentials(username, password, nonce string) []byte {
	credsHash := md5.Sum([]byte(username + ":" + password)) //nolint:gosec // Windows MDM Auth uses MD5
	encodedCreds := base64.StdEncoding.EncodeToString(credsHash[:])
	nonceHash := md5.Sum([]byte(encodedCreds + ":" + nonce)) //nolint:gosec // Windows MDM Auth uses MD5
	return nonceHash[:]
}

func TestGetESPCommands(t *testing.T) {
	t.Parallel()
	const deviceID = "test-device-id"
	const hostUUID = "test-host-uuid"
	const enrollmentID = uint(42)

	// newSvc returns a mock-backed Service with every datastore method handleESPRelease can call defaulted to a
	// no-op success return. Tests override ONLY the methods whose specific behavior they care about, which
	// keeps each subtest focused on its one variable instead of being a wall of mock-setup boilerplate.
	//
	// Tests that need a method to return an error / different value / track invocations install their own
	// override; tests that need to assert "this method must NOT be called" install a t.Fatal override or
	// assert ds.<Func>Invoked == false (the auto-set flag is independent of the func body).
	newSvc := func(t *testing.T) (*mock.Store, *Service) {
		ds := new(mock.Store)
		// HostLiteByIdentifier exposes OsqueryHostID so Stage 3's setupExperienceHostUUID() resolves to the same
		// key Windows orbit uses as setup_experience_status_results.host_uuid (production data shape).
		osqueryHostID := "osquery-" + hostUUID
		ds.HostLiteByIdentifierFunc = func(ctx context.Context, identifier string) (*fleet.HostLite, error) {
			return &fleet.HostLite{ID: 1, UUID: identifier, OsqueryHostID: &osqueryHostID, TeamID: nil}, nil
		}
		// Stage 1, 2, 3 listings default empty so the wait gates pass through to finalize cleanly.
		ds.GetWindowsMDMHostForReconcileFunc = func(ctx context.Context, hUUID string) (*fleet.WindowsHostReconcileInfo, error) {
			return nil, nil
		}
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return nil, nil
		}
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return nil, nil
		}
		// No setup-experience items configured: empty Stage 3 disambiguates to "safe to release". Tests that
		// expect waiting due to items configured override this to return true.
		ds.HasWindowsSetupExperienceItemsForTeamFunc = func(ctx context.Context, teamID uint) (bool, error) {
			return false, nil
		}
		// windows_require_all_software defaults to false via the no-team / app-config path. setRequireAll(ds, true)
		// flips it for tests that need require_all=true.
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}
		// No release attempt queued yet.
		ds.MDMWindowsGetESPReleaseAckStatusFunc = func(ctx context.Context, enrollmentID uint, targetLocURI, cmdUUIDPrefix string) (*fleet.MDMWindowsESPReleaseAckStatus, error) {
			return &fleet.MDMWindowsESPReleaseAckStatus{}, nil
		}
		// Finalize side-effects: default no-op success. Tests that need to capture, fail, or assert ordering
		// install their own override.
		ds.MDMWindowsInsertCommandsForEnrollmentFunc = func(ctx context.Context, id uint, cmds []*fleet.MDMWindowsCommand) error {
			assert.Equal(t, enrollmentID, id)
			return nil
		}
		ds.SetMDMWindowsAwaitingConfigurationFunc = func(ctx context.Context, mdmDeviceID string, from, to fleet.WindowsMDMAwaitingConfiguration) (bool, error) {
			return true, nil
		}
		ds.CancelPendingSetupExperienceStepsFunc = func(ctx context.Context, hUUID string) error {
			return nil
		}
		ds.CancelHostUpcomingActivityFunc = func(ctx context.Context, hostID uint, executionID string) (fleet.ActivityDetails, error) {
			return nil, nil
		}
		svc := &Service{ds: ds, logger: testutils.TestLogger(t)}
		svc.SetActivityService(&mock.MockActivityService{})
		return ds, svc
	}

	// newActiveDevice returns the most common device fixture used by these tests: AwaitingConfiguration=Active
	// with the standard test deviceID/hostUUID. Tests that need a different state (Pending, None) or a timeout
	// timestamp construct their own struct literal.
	newActiveDevice := func() *fleet.MDMWindowsEnrolledDevice {
		return &fleet.MDMWindowsEnrolledDevice{
			ID:                    enrollmentID,
			MDMDeviceID:           deviceID,
			HostUUID:              hostUUID,
			AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationActive,
		}
	}

	t.Run("no awaiting configuration returns nil", func(t *testing.T) {
		_, svc := newSvc(t)
		device := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:           deviceID,
			AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone,
		}

		cmds, err := svc.getESPCommands(t.Context(), device, nil)
		require.NoError(t, err)
		assert.Nil(t, cmds)
	})

	t.Run("pending without host UUID sends hold commands", func(t *testing.T) {
		_, svc := newSvc(t)
		device := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:           deviceID,
			HostUUID:              "",
			AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationPending,
		}

		cmds, err := svc.getESPCommands(t.Context(), device, nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds, "should return hold commands")
	})

	t.Run("pending with host UUID transitions to active", func(t *testing.T) {
		// On orbit link, the enrollment moves to Active and a single InstallationState=3 advances the ESP to
		// account setup. The release comes later, via ServerHasFinishedProvisioning.
		//
		// DevDetail linking can set HostUUID on any message, so the transition is not gated to session start.
		for _, tc := range []struct {
			name string
			msg  *fleet.SyncML
		}{
			{"no message", nil},
			{"session start", &fleet.SyncML{SyncHdr: fleet.SyncHdr{MsgID: "2"}}},
			{"mid-session", &fleet.SyncML{SyncHdr: fleet.SyncHdr{MsgID: "7"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ds, svc := newSvc(t)
				device := &fleet.MDMWindowsEnrolledDevice{
					MDMDeviceID:           deviceID,
					HostUUID:              hostUUID,
					AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationPending,
				}
				transitioned := false
				ds.SetMDMWindowsAwaitingConfigurationFunc = func(ctx context.Context, mdmDeviceID string, from, to fleet.WindowsMDMAwaitingConfiguration) (bool, error) {
					transitioned = true
					return true, nil
				}

				cmds, err := svc.getESPCommands(t.Context(), device, tc.msg)
				require.NoError(t, err)
				require.Len(t, cmds, 1)
				assert.Contains(t, cmds[0].GetTargetURI(), "DevicePreparation/PolicyProviders/")
				assert.Contains(t, cmds[0].GetTargetURI(), "/InstallationState")
				assert.True(t, transitioned)
			})
		}
	})

	t.Run("pending hold commands are only sent at session start", func(t *testing.T) {
		_, svc := newSvc(t)
		device := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:           deviceID,
			AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationPending,
		}
		msg := func(msgID string) *fleet.SyncML {
			return &fleet.SyncML{SyncHdr: fleet.SyncHdr{MsgID: msgID}}
		}

		for _, id := range []string{"1", "2", " 2 ", "not-a-number", ""} {
			cmds, err := svc.getESPCommands(t.Context(), device, msg(id))
			require.NoError(t, err)
			assert.NotEmpty(t, cmds, "MsgID %q should get the hold commands", id)
		}
		// An empty response lets the device end the session.
		for _, id := range []string{"3", "28"} {
			cmds, err := svc.getESPCommands(t.Context(), device, msg(id))
			require.NoError(t, err)
			assert.Empty(t, cmds, "MsgID %q is mid-session and should get no hold commands", id)
		}
	})

	t.Run("active with pending profiles waits", func(t *testing.T) {
		ds, svc := newSvc(t)
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return []fleet.HostMDMWindowsProfile{
				{ProfileUUID: "prof-1", Name: "WiFi", Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall},
			}, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		assert.Nil(t, cmds, "should wait while profiles are pending")
	})

	t.Run("active with verifying profiles waits", func(t *testing.T) {
		ds, svc := newSvc(t)
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return []fleet.HostMDMWindowsProfile{
				{ProfileUUID: "prof-1", Name: "WiFi", Status: &fleet.MDMDeliveryVerifying, OperationType: fleet.MDMOperationTypeInstall},
			}, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		assert.Nil(t, cmds, "should wait while profiles are verifying")
	})

	t.Run("active queues unqueued profiles via per-host reconcile and waits", func(t *testing.T) {
		ds, svc := newSvc(t)
		// setupReconcilerTest wires the execute-step mocks (contents, command insert, host-profile upserts) and an
		// AppConfig with Windows MDM enabled, so the ESP stage-1 per-host reconcile can actually queue the profile.
		profile := &fleet.MDMWindowsConfigProfile{ProfileUUID: "prof-1", Name: "WiFi", SyncML: syncMLForTest("./Device/WiFi")}
		setupReconcilerTest(ds, map[string]*fleet.MDMWindowsConfigProfile{hostUUID: profile})
		// Non-variable installs dispatch through MDMWindowsEnqueueCommandAndUpsertHostProfiles; capture its payloads.
		var queued []*fleet.MDMWindowsBulkUpsertHostProfilePayload
		ds.MDMWindowsEnqueueCommandAndUpsertHostProfilesFunc = func(ctx context.Context, hostUUIDs []string, cmd *fleet.MDMWindowsCommand, payload []*fleet.MDMWindowsBulkUpsertHostProfilePayload) error {
			queued = append(queued, payload...)
			return nil
		}
		ds.GetWindowsMDMHostForReconcileFunc = func(ctx context.Context, hUUID string) (*fleet.WindowsHostReconcileInfo, error) {
			return &fleet.WindowsHostReconcileInfo{HostID: 1, UUID: hUUID, TeamID: nil}, nil
		}
		ds.ListWindowsProfilesForReconcileByTeamFunc = func(ctx context.Context, teamID uint) ([]*fleet.WindowsProfileForReconcile, error) {
			return []*fleet.WindowsProfileForReconcile{
				{ProfileUUID: profile.ProfileUUID, ProfileName: profile.Name, TeamID: teamID, Checksum: []byte("c")},
			}, nil
		}
		ds.BulkGetHostLabelMembershipsFunc = func(ctx context.Context, hostIDs []uint, labelIDs []uint) (map[uint]map[uint]struct{}, error) {
			return nil, nil
		}
		ds.BulkGetHostMDMWindowsProfilesByUUIDsFunc = func(ctx context.Context, hostUUIDs []string) (map[string][]*fleet.MDMWindowsProfilePayload, error) {
			return map[string][]*fleet.MDMWindowsProfilePayload{}, nil
		}
		// Stage 2 sees the freshly queued (pending) row and blocks the release.
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return []fleet.HostMDMWindowsProfile{
				{ProfileUUID: profile.ProfileUUID, Name: profile.Name, Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall},
			}, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		assert.Nil(t, cmds, "should wait while the freshly queued profile is pending")
		require.NotEmpty(t, queued, "per-host reconcile must queue the unqueued profile")
		assert.Equal(t, profile.ProfileUUID, queued[0].ProfileUUID)
		assert.Equal(t, hostUUID, queued[0].HostUUID)
	})

	t.Run("active with failing per-host reconcile returns error and does not release", func(t *testing.T) {
		ds, svc := newSvc(t)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: true}}, nil
		}
		ds.GetWindowsMDMHostForReconcileFunc = func(ctx context.Context, hUUID string) (*fleet.WindowsHostReconcileInfo, error) {
			return nil, errors.New("boom")
		}

		_, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.Error(t, err, "a reconcile failure must block the release; the next checkin retries")
		assert.False(t, ds.GetHostMDMWindowsProfilesFuncInvoked, "should not evaluate delivery status when reconcile failed")
	})

	// setRequireAll flips the windows_require_all_software lookup to the given value via the no-team /
	// app-config path. Default in newSvc is false; call this with true when a test needs require_all=true. The
	// team-config path is covered explicitly by its own subtest.
	setRequireAll := func(ds *mock.Store, requireAll bool) {
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			ac := &fleet.AppConfig{}
			ac.MDM.MacOSSetup.RequireAllSoftwareWindows = requireAll
			return ac, nil
		}
	}

	t.Run("active with all profiles delivered releases device", func(t *testing.T) {
		ds, svc := newSvc(t)
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return []fleet.HostMDMWindowsProfile{
				{ProfileUUID: "prof-1", Name: "WiFi", Status: &fleet.MDMDeliveryVerified, OperationType: fleet.MDMOperationTypeInstall},
			}, nil
		}
		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds, "should return release commands")
		assert.True(t, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked,
			"release path must persist final commands as the dropped-response retry backup")
		assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"release path must stay Active until the user-scope ServerHasFinishedProvisioning Replace acks 200")
	})

	t.Run("active with no profiles releases device", func(t *testing.T) {
		ds, svc := newSvc(t)

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds, "should return release commands when no profiles configured")
		assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"release path must stay Active until the user-scope release is acked")
	})

	// The user-scope release retry phase: once release commands have been queued (ack.Attempted), the handler bypasses
	// the wait gates entirely and drives the Active -> None transition off the ack of the user-scope
	// ServerHasFinishedProvisioning Replace.
	t.Run("user-scope release retry phase", func(t *testing.T) {
		// newRetrySvc wires newSvc with the given ack status and fails the test if the wait gates are consulted:
		// the retry phase must decide from the ack alone.
		newRetrySvc := func(t *testing.T, ack fleet.MDMWindowsESPReleaseAckStatus) (*mock.Store, *Service) {
			ds, svc := newSvc(t)
			ds.MDMWindowsGetESPReleaseAckStatusFunc = func(ctx context.Context, enrollmentID uint, targetLocURI, cmdUUIDPrefix string) (*fleet.MDMWindowsESPReleaseAckStatus, error) {
				require.Contains(t, targetLocURI, "./User/", "ack status must be looked up for the user-scope release URI")
				require.Equal(t, espReleaseAttemptCmdIDPrefix, cmdUUIDPrefix, "ack status must be scoped to Fleet's own release attempts")
				return &ack, nil
			}
			ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
				t.Fatal("retry phase must not re-run the profile wait gate")
				return nil, nil
			}
			ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
				t.Fatal("retry phase must not re-run the setup experience wait gate")
				return nil, nil
			}
			return ds, svc
		}
		// sessionMsg builds a minimal incoming message with the given device MsgID.
		sessionMsg := func(msgID string) *fleet.SyncML {
			return &fleet.SyncML{SyncHdr: fleet.SyncHdr{MsgID: msgID}}
		}

		t.Run("acked 200 transitions to None", func(t *testing.T) {
			ds, svc := newRetrySvc(t, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, Acked200: true, LatestStatus: "200"})
			var casFrom, casTo fleet.WindowsMDMAwaitingConfiguration
			ds.SetMDMWindowsAwaitingConfigurationFunc = func(ctx context.Context, mdmDeviceID string, from, to fleet.WindowsMDMAwaitingConfiguration) (bool, error) {
				casFrom, casTo = from, to
				return true, nil
			}

			cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), sessionMsg("5"))
			require.NoError(t, err)
			assert.Empty(t, cmds, "nothing to send once the release is acked")
			require.True(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked, "200 ack must commit the ESP completion")
			assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, casFrom)
			assert.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, casTo)
		})

		t.Run("attempt in flight waits", func(t *testing.T) {
			ds, svc := newRetrySvc(t, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, HasUnacked: true})

			cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), sessionMsg("2"))
			require.NoError(t, err)
			assert.Empty(t, cmds, "must not stack another attempt while one is in flight")
			assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked)
			assert.False(t, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked)
		})

		t.Run("acked 405 re-sends the user-scope Replace at session start", func(t *testing.T) {
			ds, svc := newRetrySvc(t, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, LatestStatus: "405"})
			var persistedUUIDs []string
			ds.MDMWindowsInsertCommandsForEnrollmentFunc = func(ctx context.Context, id uint, persistCmds []*fleet.MDMWindowsCommand) error {
				assert.Equal(t, enrollmentID, id)
				for _, c := range persistCmds {
					persistedUUIDs = append(persistedUUIDs, c.CommandUUID)
				}
				return nil
			}

			cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), sessionMsg("2"))
			require.NoError(t, err)
			require.Len(t, cmds, 1, "retry sends exactly the user-scope Replace")
			assert.Equal(t, fleet.CmdReplace, cmds[0].XMLName.Local)
			assert.Contains(t, cmds[0].GetTargetURI(), "./User/Vendor/MSFT/DMClient/Provider/")
			assert.Contains(t, cmds[0].GetTargetURI(), "ServerHasFinishedProvisioning")
			assert.True(t, strings.HasPrefix(cmds[0].CmdID.Value, espReleaseAttemptCmdIDPrefix),
				"the retry CmdID must carry the attempt prefix or the ack-status lookup will never see its ack")
			require.Equal(t, []string{cmds[0].CmdID.Value}, persistedUUIDs,
				"the retry must be persisted with the inline CmdID so the ack clears the backup and is recorded in results")
			assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked, "must stay Active until a 200 ack")
		})

		// If we get a 405 mid-session, we do not send another retry right away but wait for the next session (typically within 60 seconds).
		t.Run("acked 405 mid-session waits for the next session", func(t *testing.T) {
			ds, svc := newRetrySvc(t, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, LatestStatus: "405"})

			cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), sessionMsg("5"))
			require.NoError(t, err)
			assert.Empty(t, cmds, "a mid-session retry would ping-pong the failing Replace")
			assert.False(t, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked)
		})

		t.Run("nil request message still retries", func(t *testing.T) {
			// Defensive default: a missing message must err toward retrying (never retrying wedges the device).
			ds, svc := newRetrySvc(t, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, LatestStatus: "405"})

			cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
			require.NoError(t, err)
			require.Len(t, cmds, 1)
			assert.True(t, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked)
		})

		t.Run("timeout gives up and transitions to None", func(t *testing.T) {
			ds, svc := newRetrySvc(t, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, LatestStatus: "405"})
			device := newActiveDevice()
			past := time.Now().Add(-4 * time.Hour)
			device.AwaitingConfigurationAt = &past

			cmds, err := svc.getESPCommands(t.Context(), device, sessionMsg("2"))
			require.NoError(t, err)
			assert.Empty(t, cmds, "timeout stops the retry loop")
			assert.True(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
				"the timeout must bound the retry loop for devices whose user context never initializes")
			assert.False(t, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked)
		})
	})

	// findCmdByLocURI returns the first SyncMLCmd whose target LocURI contains
	// the given substring, or nil if none match.
	findCmdByLocURI := func(cmds []*fleet.SyncMLCmd, substr string) *fleet.SyncMLCmd {
		for _, c := range cmds {
			if c.GetTargetURI() != "" && strings.Contains(c.GetTargetURI(), substr) {
				return c
			}
		}
		return nil
	}

	t.Run("profile failure alone does not block even with require_all=true", func(t *testing.T) {
		// Profile delivery failures (e.g. CSP not supported on the host's edition) should not trigger the ESP
		// block screen. The windows_require_all_software setting is software-scoped (matching macOS), so a
		// failed profile with no software failure must release the device normally.
		ds, svc := newSvc(t)
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return []fleet.HostMDMWindowsProfile{
				{ProfileUUID: "prof-1", Name: "WiFi", Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall},
			}, nil
		}
		setRequireAll(ds, true)

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds, "profile failure alone should release the device")

		// Release path: ServerHasFinishedProvisioning is set, BlockInStatusPage is not.
		assert.NotNil(t, findCmdByLocURI(cmds, "ServerHasFinishedProvisioning"),
			"profile-only failure must release the device")
		assert.Nil(t, findCmdByLocURI(cmds, "BlockInStatusPage"),
			"profile-only failure must not block the device")
		// No software failure and no timeout means no error text on the release.
		assert.Nil(t, findCmdByLocURI(cmds, "CustomErrorText"),
			"profile-only failure should not surface error text")
		// Cancel should NOT be called: profile failures don't trigger cancel.
		assert.False(t, ds.CancelPendingSetupExperienceStepsFuncInvoked,
			"profile failure must not cancel pending setup experience steps")
	})

	t.Run("profile failure combined with software failure still blocks on software", func(t *testing.T) {
		// When BOTH a profile and a software install fail, the software failure still triggers the block (with
		// require_all=true) and the software-specific error text wins (because it's more actionable than a
		// generic timeout/profile message).
		ds, svc := newSvc(t)
		ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hUUID string) ([]fleet.HostMDMWindowsProfile, error) {
			return []fleet.HostMDMWindowsProfile{
				{ProfileUUID: "prof-1", Name: "WiFi", Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall},
			}, nil
		}
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return []*fleet.SetupExperienceStatusResult{
				{Name: "Critical App", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(7))},
			}, nil
		}
		setRequireAll(ds, true)

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds)

		assert.NotNil(t, findCmdByLocURI(cmds, "BlockInStatusPage"),
			"software failure with require_all=true blocks regardless of profile state")
		errCmd := findCmdByLocURI(cmds, "CustomErrorText")
		require.NotNil(t, errCmd)
		require.NotNil(t, errCmd.Items[0].Data)
		assert.Equal(t, microsoft_mdm.ESPSoftwareFailureErrorText, errCmd.Items[0].Data.Content,
			"software failure error text takes precedence over profile/timeout text")
	})

	t.Run("software failure with require_all=false soft blocks with continue anyway", func(t *testing.T) {
		// When software fails but "Cancel setup if software fails" is off, the device still surfaces the ESP failure
		// UI listing the failed software by name, with a "Continue anyway" option so the user can proceed to the
		// desktop and install the missing software via self-service.
		ds, svc := newSvc(t)
		hostTeamID := uint(9)
		osqueryHostID := "osquery-" + hostUUID
		ds.HostLiteByIdentifierFunc = func(ctx context.Context, identifier string) (*fleet.HostLite, error) {
			return &fleet.HostLite{ID: 1, UUID: identifier, OsqueryHostID: &osqueryHostID, TeamID: &hostTeamID}, nil
		}
		// windows_require_all_software stays false via the team path (zero-value team config).
		ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
			return &fleet.TeamLite{ID: tid}, nil
		}
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			require.Equal(t, hostTeamID, teamID,
				"list call must pass the host's team ID so display-name enrichment is team-scoped")
			return []*fleet.SetupExperienceStatusResult{
				{Name: "slack-installer", DisplayName: "Slack", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(1))},
				{Name: "Zoom", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(2))},
				{Name: "Notepad++", Status: fleet.SetupExperienceStatusSuccess, SoftwareInstallerID: new(uint(3))},
				{Name: "Docker", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(4))},
			}, nil
		}
		activitySvc := &mock.MockActivityService{}
		svc.SetActivityService(activitySvc)

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds)

		blockCmd := findCmdByLocURI(cmds, "BlockInStatusPage")
		require.NotNil(t, blockCmd, "soft block must surface the ESP failure UI")
		require.NotNil(t, blockCmd.Items[0].Data)
		assert.Equal(t, "5", blockCmd.Items[0].Data.Content,
			"soft block must offer Reset PC and Continue Anyway (1|4) per DMClient CSP bit flags")

		errCmd := findCmdByLocURI(cmds, "CustomErrorText")
		require.NotNil(t, errCmd)
		require.NotNil(t, errCmd.Items[0].Data)
		assert.Equal(t,
			"Slack, Zoom, and Docker failed to install. "+
				"Reset your device to try again, or proceed and install missing software via self-service. "+
				"If unavailable, contact your IT admin.",
			errCmd.Items[0].Data.Content,
			"soft block must list only the failed software, in result order, preferring custom display names")

		assert.Nil(t, findCmdByLocURI(cmds, "ServerHasFinishedProvisioning"),
			"soft block must NOT signal ESP success")
		assert.False(t, ds.CancelPendingSetupExperienceStepsFuncInvoked,
			"soft block must not cancel setup experience steps")
		assert.False(t, ds.CancelHostUpcomingActivityFuncInvoked,
			"soft block must not cancel upcoming activities")
		assert.False(t, activitySvc.NewActivityFuncInvoked,
			"soft block must not emit canceled_setup_experience: setup was not cancelled")
		assert.True(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"soft block finalizes: awaiting_configuration must transition out of Active")
	})

	t.Run("timeout with require_all=false and a failure soft blocks listing failed software", func(t *testing.T) {
		// A failure that occurred before the 3-hour timeout (with a sibling still stuck) must still be surfaced: the
		// timeout path scans for failures so it lists the failed software rather than releasing silently.
		ds, svc := newSvc(t)
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return []*fleet.SetupExperienceStatusResult{
				{Name: "Slack", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(1))},
				{Name: "Stuck App", Status: fleet.SetupExperienceStatusPending, SoftwareInstallerID: new(uint(2)), HostSoftwareInstallsExecutionID: new("exec-stuck")},
			}, nil
		}
		past := time.Now().Add(-4 * time.Hour)
		device := newActiveDevice()
		device.AwaitingConfigurationAt = &past

		cmds, err := svc.getESPCommands(t.Context(), device, nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds)

		blockCmd := findCmdByLocURI(cmds, "BlockInStatusPage")
		require.NotNil(t, blockCmd, "timeout with a failure must surface the ESP failure UI")
		assert.Equal(t, "5", blockCmd.Items[0].Data.Content,
			"timeout soft block must offer Reset PC and Continue Anyway")
		errCmd := findCmdByLocURI(cmds, "CustomErrorText")
		require.NotNil(t, errCmd)
		assert.Equal(t,
			"Slack failed to install. "+
				"Reset your device to try again, or proceed and install missing software via self-service. "+
				"If unavailable, contact your IT admin.",
			errCmd.Items[0].Data.Content,
			"timeout with a failure must list the failed software, not the timeout text")
		assert.Nil(t, findCmdByLocURI(cmds, "ServerHasFinishedProvisioning"),
			"timeout soft block must NOT signal ESP success")
		assert.True(t, ds.CancelPendingSetupExperienceStepsFuncInvoked,
			"timeout must cancel the still-pending sibling")
	})

	t.Run("timeout cancel tolerates upcoming activity already gone", func(t *testing.T) {
		// CancelHostUpcomingActivity returns notFound when the row is already absent (e.g., a previous finalize
		// attempt cancelled the queue row and crashed before the status table update; the retry sees status
		// still Pending and re-tries). Tolerating notFound keeps retries idempotent; anything stricter would
		// loop forever on the same checkin until the 3-hour timeout expires server-side.
		ds, svc := newSvc(t)
		past := time.Now().Add(-4 * time.Hour)
		device := newActiveDevice()
		device.AwaitingConfigurationAt = &past
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return []*fleet.SetupExperienceStatusResult{
				{Name: "Already Cancelled Queue", Status: fleet.SetupExperienceStatusPending, HostSoftwareInstallsExecutionID: new("exec-gone")},
			}, nil
		}
		ds.CancelHostUpcomingActivityFunc = func(ctx context.Context, hostID uint, executionID string) (fleet.ActivityDetails, error) {
			return nil, newNotFoundError()
		}

		_, err := svc.getESPCommands(t.Context(), device, nil)
		require.NoError(t, err,
			"notFound from CancelHostUpcomingActivity must be tolerated -- otherwise mid-loop crashes loop forever on retry")
		assert.True(t, ds.CancelPendingSetupExperienceStepsFuncInvoked,
			"after tolerating the notFound, the status-table cancel must still run so the iteration eventually clears "+
				"the rows and the next retry's pending check skips them")
	})

	t.Run("require_all read via team config blocks when team has windows_require_all_software=true", func(t *testing.T) {
		// Covers the team-path branch of the windows_require_all_software lookup chain (HostLite returns
		// TeamID set -> TeamLite -> team config). Other tests use the no-team path via setRequireAll.
		ds, svc := newSvc(t)
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return []*fleet.SetupExperienceStatusResult{
				{Name: "Critical App", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(7))},
			}, nil
		}
		// Team-path overrides: HostLite returns a host with TeamID set; TeamLite returns the team config with
		// windows_require_all_software=true. AppConfig MUST NOT be consulted on the team path.
		teamID := uint(42)
		ds.HostLiteByIdentifierFunc = func(ctx context.Context, identifier string) (*fleet.HostLite, error) {
			return &fleet.HostLite{ID: 1, UUID: identifier, TeamID: &teamID}, nil
		}
		ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
			require.Equal(t, teamID, tid, "TeamLite must be called with the host's team_id")
			return &fleet.TeamLite{
				ID: tid,
				Config: fleet.TeamConfigLite{
					MDM: fleet.TeamMDM{MacOSSetup: fleet.MacOSSetup{RequireAllSoftwareWindows: true}},
				},
			}, nil
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			ac := &fleet.AppConfig{}
			ac.MDM.MacOSSetup.RequireAllSoftwareWindows = false
			return ac, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		require.NotEmpty(t, cmds)
		assert.True(t, ds.TeamLiteFuncInvoked, "TeamLite must be called on the team path")
		assert.NotNil(t, findCmdByLocURI(cmds, "BlockInStatusPage"),
			"team config windows_require_all_software=true must drive the block path")
	})

	t.Run("persist failure aborts finalize without committing CAS", func(t *testing.T) {
		// Safety property: if the persist (dropped-response retry safety net) fails, we must NOT commit the CAS
		// transition Active -> None. Otherwise the device would be left without an inline send AND without the
		// retry backup -- stuck on "Working on it..." forever, since awaiting_configuration=None means subsequent
		// management sessions return no ESP commands. Persist runs before the CAS for exactly this reason.
		ds, svc := newSvc(t)
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return []*fleet.SetupExperienceStatusResult{
				{Name: "Critical App", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(7))},
			}, nil
		}
		setRequireAll(ds, true)
		ds.MDMWindowsInsertCommandsForEnrollmentFunc = func(ctx context.Context, enrollmentID uint, cmds []*fleet.MDMWindowsCommand) error {
			return errors.New("transient db error")
		}
		ds.SetMDMWindowsAwaitingConfigurationFunc = func(ctx context.Context, mdmDeviceID string, from, to fleet.WindowsMDMAwaitingConfiguration) (bool, error) {
			t.Fatal("CAS Active->None must NOT run when persist fails")
			return false, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.Error(t, err, "must return error so device retries on next session")
		assert.Nil(t, cmds)
		assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"CAS must NOT have been invoked when persist fails")
	})

	t.Run("cancel failure aborts finalize without committing CAS", func(t *testing.T) {
		// Cancel runs before persist and CAS. A transient cancel failure must abort the finalize cleanly:
		// otherwise we'd commit awaiting=None while leaving non-terminal setup-experience rows behind, which is
		// exactly the state cancellation is supposed to prevent. CancelPendingSetupExperienceSteps is idempotent
		// so a retry on the next session is safe.
		ds, svc := newSvc(t)
		ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
			return []*fleet.SetupExperienceStatusResult{
				{Name: "Critical App", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(7))},
			}, nil
		}
		setRequireAll(ds, true)
		ds.CancelPendingSetupExperienceStepsFunc = func(ctx context.Context, hUUID string) error {
			return errors.New("transient db error")
		}
		ds.MDMWindowsInsertCommandsForEnrollmentFunc = func(ctx context.Context, enrollmentID uint, cmds []*fleet.MDMWindowsCommand) error {
			t.Fatal("persist must NOT run when cancel fails")
			return nil
		}
		ds.SetMDMWindowsAwaitingConfigurationFunc = func(ctx context.Context, mdmDeviceID string, from, to fleet.WindowsMDMAwaitingConfiguration) (bool, error) {
			t.Fatal("CAS Active->None must NOT run when cancel fails")
			return false, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.Error(t, err, "must return error so device retries on next session")
		assert.Nil(t, cmds)
		assert.False(t, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked,
			"persist must NOT have been invoked when cancel fails")
		assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"CAS must NOT have been invoked when cancel fails")
	})

	t.Run("require_all lookup error returns error and keeps device active", func(t *testing.T) {
		// Failing AppConfig (not HostLite) ensures the test exercises the require_all chain itself rather than
		// erroring out earlier at setupExperienceHostUUID. With HostLite returning a valid host (default),
		// loadRequireAll proceeds to AppConfig and gets the error injected here. Property under test is the
		// same regardless of which lookup fails: any error in the finalize path must keep the device Active.
		ds, svc := newSvc(t)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return nil, errors.New("transient db error")
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.Error(t, err, "must return error so device retries on next session")
		assert.Nil(t, cmds)
		assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"must NOT transition to None on lookup failure")
	})

	t.Run("active waits when results empty but setup experience configured", func(t *testing.T) {
		// Setup experience is configured for the team but orbit hasn't called SetupExperienceInit yet, so
		// results are empty. The disambiguation must wait for orbit rather than releasing.
		ds, svc := newSvc(t)
		ds.HasWindowsSetupExperienceItemsForTeamFunc = func(ctx context.Context, teamID uint) (bool, error) {
			return true, nil
		}

		cmds, err := svc.getESPCommands(t.Context(), newActiveDevice(), nil)
		require.NoError(t, err)
		assert.Nil(t, cmds, "should wait for orbit to initialize setup experience")
		// Must NOT have proceeded to the Active->None transition.
		assert.False(t, ds.SetMDMWindowsAwaitingConfigurationFuncInvoked,
			"must not transition state while waiting for orbit init")
	})
}

func TestReconcileWindowsMDMPollSchedule(t *testing.T) {
	t.Parallel()
	const deviceID = "test-device-id"
	const enrollmentID = uint(7)

	// assertEnqueuedInterval parses the captured raw command exactly as the session delivery path does, confirming it is a well-formed
	// Replace on the Poll node with the expected interval.
	assertEnqueuedInterval := func(t *testing.T, cmd *fleet.MDMWindowsCommand, interval string) {
		t.Helper()
		require.NotNil(t, cmd, "a poll command should have been enqueued")
		assert.Equal(t, syncml.DMClientPollIntervalLocURI, cmd.TargetLocURI)
		assert.NotEmpty(t, cmd.CommandUUID)
		parsed, err := fleet.UnmarshallMultiTopLevelXMLProfile(cmd.RawCommand)
		require.NoError(t, err)
		require.Len(t, parsed, 1)
		assert.Equal(t, fleet.CmdReplace, parsed[0].XMLName.Local)
		assert.Equal(t, syncml.DMClientPollIntervalLocURI, parsed[0].GetTargetURI())
		assert.Equal(t, interval, parsed[0].GetTargetData())
	}

	// The reconcile relaxes the poll iff the host's persisted fleetd_sync_capable differs from its current poll_schedule_relaxed: it enqueues
	// a Replace carrying the relaxed (480m) or fast (1m) interval and records the new intended state. The not-capable+fast case also covers
	// the unlinked / never-reported-capable enrollment (fleetd_sync_capable defaults to false).
	for _, c := range []struct {
		name         string
		syncCapable  bool
		relaxed      bool
		wantEnqueue  bool
		wantInterval string // only checked when wantEnqueue
	}{
		{"capable host on fast poll is relaxed", true, false, true, windowsMDMRelaxedPollIntervalMinutes},
		{"capable host already relaxed is a no-op", true, true, false, ""},
		{"not-capable host marked relaxed is restored to fast", false, true, true, windowsMDMFastPollIntervalMinutes},
		{"not-capable host already on fast poll is a no-op", false, false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var enqueued *fleet.MDMWindowsCommand
			var intendedRelaxed *bool
			ds := new(mock.Store)
			ds.MDMWindowsEnqueuePollScheduleCommandFunc = func(
				ctx context.Context, id uint, cmd *fleet.MDMWindowsCommand, relaxed bool,
			) error {
				assert.Equal(t, enrollmentID, id)
				enqueued, intendedRelaxed = cmd, &relaxed
				return nil
			}
			svc := &Service{ds: ds, logger: testutils.TestLogger(t)}

			device := &fleet.MDMWindowsEnrolledDevice{
				ID: enrollmentID, MDMDeviceID: deviceID, PollScheduleRelaxed: c.relaxed, FleetdSyncCapable: c.syncCapable,
			}
			require.NoError(t, svc.reconcileWindowsMDMPollSchedule(t.Context(), device))

			require.Equal(t, c.wantEnqueue, ds.MDMWindowsEnqueuePollScheduleCommandFuncInvoked)
			if c.wantEnqueue {
				assertEnqueuedInterval(t, enqueued, c.wantInterval)
				require.NotNil(t, intendedRelaxed)
				// The recorded intended state always equals the capability (relax iff capable).
				assert.Equal(t, c.syncCapable, *intendedRelaxed)
			}
		})
	}
}

// TestHasAuthorizedAzureAudience covers the audience-matching logic that authorizes Entra-issued tokens for Windows
// automatic enrollment, including the v2 (client ID / GUID `aud`) path added for issue #46388 and the unchanged v1
// (server-URL `aud`) path.
func TestHasAuthorizedAzureAudience(t *testing.T) {
	const (
		serverHost = "fleet.example.com"
		clientID   = "11111111-1111-1111-1111-111111111111"
		clientID2  = "22222222-2222-2222-2222-222222222222"
		serverURL  = "https://fleet.example.com"
	)
	for _, tc := range []struct {
		name      string
		audiences []string
		clientIDs []string
		want      bool
	}{
		// v1 (server URL) path - unchanged behavior, no client IDs configured.
		{"v1 server URL, no client IDs", []string{serverURL}, nil, true},
		{"v1 server URL with path", []string{serverURL + "/some/path"}, nil, true},
		{"v1 host case-insensitive (RFC 3986)", []string{"https://Fleet.Example.COM"}, nil, true},
		{"v1 same host different port is rejected", []string{"https://fleet.example.com:8443"}, nil, false},
		{"v1 different host", []string{"https://evil.example.com"}, nil, false},

		// v2 (client ID) path.
		{"v2 client ID match", []string{clientID}, []string{clientID}, true},
		{"v2 matches second configured client ID", []string{clientID2}, []string{clientID, clientID2}, true},
		{"v2 client ID, case-insensitive aud", []string{strings.ToUpper(clientID)}, []string{clientID}, true},
		{"v2 client ID with surrounding whitespace", []string{"  " + clientID + "  "}, []string{clientID}, true},
		{"v2 client ID not in allowlist", []string{"99999999-9999-9999-9999-999999999999"}, []string{clientID}, false},

		// Backward compatibility: a v2-style GUID aud with no client IDs configured is not authorized.
		{"GUID aud, no client IDs configured", []string{clientID}, nil, false},

		// Mixed / multiple audiences: any one match wins.
		{"multiple auds, client ID wins", []string{"urn:something", clientID}, []string{clientID}, true},
		{"multiple auds, server URL wins", []string{"urn:something", serverURL}, []string{clientID}, true},
		{"multiple auds, none match", []string{"urn:something", "https://other.example.com"}, []string{clientID}, false},

		// Degenerate inputs.
		{"empty audiences", nil, []string{clientID}, false},
		{"empty everything", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, hasAuthorizedAzureAudience(tc.audiences, serverHost, tc.clientIDs))
		})
	}

	// A GUID aud must not match a misconfigured (empty) serverHost - GUIDs parse to a URL with an empty host.
	t.Run("empty serverHost does not match GUID aud", func(t *testing.T) {
		assert.False(t, hasAuthorizedAzureAudience([]string{clientID}, "", nil))
	})
}

// TestHasAuthorizedAzureTenant covers the tenant-matching logic that authorizes Entra-issued tokens by the `tid`
// claim. The comparison is case-insensitive: the GUID validator accepts upper-case tenant IDs, and
// Entra emits `tid` lower-cased, so a tenant ID stored with upper-case hex must still authorize enrollment.
func TestHasAuthorizedAzureTenant(t *testing.T) {
	const (
		tenantA = "1a86b496-e2a4-43ef-ba00-20004e29b13b"
		tenantB = "6dca58c4-c817-4730-831b-f3348931df05"
	)
	for _, tc := range []struct {
		name      string
		tenantIDs []string
		token     string
		want      bool
	}{
		{"exact match", []string{tenantA}, tenantA, true},
		{"matches second configured", []string{tenantA, tenantB}, tenantB, true},
		{"configured upper, token lower", []string{strings.ToUpper(tenantB)}, tenantB, true},
		{"configured lower, token upper", []string{tenantB}, strings.ToUpper(tenantB), true},
		{"surrounding whitespace", []string{"  " + tenantA + "  "}, tenantA, true},
		{"not configured", []string{tenantA}, tenantB, false},
		{"empty configured", nil, tenantA, false},
		{"empty token", []string{tenantA}, "", false},
		{"empty token with whitespace", []string{tenantA}, "   ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, hasAuthorizedAzureTenant(tc.tenantIDs, tc.token))
		})
	}
}

// TestIsFleetdPresentOnDevice covers the fleetd-presence decision for a Windows MDM session.
func TestIsFleetdPresentOnDevice(t *testing.T) {
	t.Parallel()

	enrolledAt := time.Date(2026, 6, 10, 9, 36, 32, 0, time.UTC)

	cases := []struct {
		name        string
		nonUPN      bool          // enroll_user_id is a device token (programmatic enrollment), not a UPN
		unlinked    bool          // enrollment not yet linked to a host
		noVersion   bool          // host_orbit_info has an empty version
		seenOffset  time.Duration // host's last check-in, relative to the enrollment's created_at
		usedByOrbit bool          // orbit enrolled with a one-time secret minted for the enrollment
		recorded    bool          // the enrollment already records fleetd as present
		wantPresent bool
		// An install sent the secret through the registry since the last delete, so the policy is deleted once fleetd is present
		// (not in one-time mode).
		policySent       bool
		oneTime          bool
		sentErr          bool
		deleteFails      bool
		wantPolicyDelete bool
	}{
		{name: "non-UPN enrollment is always present", nonUPN: true, wantPresent: true},
		{name: "UPN already recorded as present skips the host lookups", recorded: true, seenOffset: -20 * 24 * time.Hour, wantPresent: true},
		{name: "UPN not yet linked to a host", unlinked: true, wantPresent: false},
		{name: "UPN with empty orbit version", noVersion: true, seenOffset: time.Minute, wantPresent: false},
		{name: "UPN with empty orbit version, one-time secret used by orbit", noVersion: true, usedByOrbit: true, wantPresent: true},
		{name: "UPN stale check-in before enrollment (wipe)", seenOffset: -20 * 24 * time.Hour, wantPresent: false},
		{name: "UPN fresh check-in after enrollment", seenOffset: time.Minute, wantPresent: true},
		{name: "UPN check-in within grace before enrollment", seenOffset: -fleetdPresenceGracePeriod / 2, wantPresent: true},
		// Exactly on the threshold (seen_time == created_at - grace) must count as present: the check is inclusive
		// ("at/after"). This fails under a strict After() comparison and passes under !Before().
		{name: "UPN check-in exactly at grace boundary", seenOffset: -fleetdPresenceGracePeriod, wantPresent: true},
		{name: "UPN check-in beyond grace before enrollment", seenOffset: -2 * fleetdPresenceGracePeriod, wantPresent: false},
		{name: "secret sent through the registry: policy deleted when fleetd is first seen", seenOffset: time.Minute, policySent: true, wantPresent: true, wantPolicyDelete: true},
		{name: "secret sent through the registry: nothing deleted before fleetd is seen", seenOffset: -20 * 24 * time.Hour, policySent: true, wantPresent: false},
		{name: "secret sent through the registry: nothing deleted once presence is recorded", recorded: true, policySent: true, wantPresent: true},
		{name: "secret sent through the registry with one-time secrets: the profile owns the policy", seenOffset: time.Minute, policySent: true, oneTime: true, wantPresent: true},
		{name: "secret sent through the registry: presence not recorded when queuing the delete fails", seenOffset: time.Minute, policySent: true, deleteFails: true, wantPresent: true, wantPolicyDelete: true},
		{name: "presence not recorded when the check for a secret sent through the registry fails", seenOffset: time.Minute, sentErr: true, wantPresent: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			enrollUser := "alice@example.com"
			if tc.nonUPN {
				enrollUser = "device-token"
			}
			hostUUID := "host-1"
			if tc.unlinked {
				hostUUID = ""
			}
			version := "1.56.2"
			if tc.noVersion {
				version = ""
			}

			ds := new(mock.Store)
			ds.WindowsHostLiteByUUIDFunc = func(context.Context, string) (*fleet.HostLite, error) {
				return &fleet.HostLite{ID: 1, SeenTime: enrolledAt.Add(tc.seenOffset)}, nil
			}
			ds.GetHostOrbitInfoFunc = func(context.Context, uint) (*fleet.HostOrbitInfo, error) {
				return &fleet.HostOrbitInfo{Version: version}, nil
			}
			ds.WindowsMDMEnrollSecretUsedByOrbitFunc = func(context.Context, uint) (bool, error) {
				return tc.usedByOrbit, nil
			}
			ds.MDMWindowsSetEnrollmentFleetdPresentFunc = func(ctx context.Context, enrollmentID uint, linkedHostUUID string) error {
				assert.EqualValues(t, 17, enrollmentID)
				assert.Equal(t, hostUUID, linkedHostUUID)
				return nil
			}
			ds.MDMWindowsEnrollSecretPolicySentSinceDeleteFunc = func(ctx context.Context, enrollmentID uint, installLocURI, policyLocURI string) (bool, error) {
				assert.EqualValues(t, 17, enrollmentID)
				assert.Equal(t, syncml.FleetdWindowsInstallerGUID, installLocURI)
				assert.Equal(t, windowsEnrollSecretPolicyURI, policyLocURI)
				if tc.sentErr {
					return false, errors.New("query failed")
				}
				return tc.policySent, nil
			}
			ds.MDMWindowsInsertCommandsForEnrollmentFunc = func(ctx context.Context, enrollmentID uint, cmds []*fleet.MDMWindowsCommand) error {
				assert.Equal(t, uint(17), enrollmentID)
				require.Len(t, cmds, 1)
				cmd := cmds[0]
				assert.Equal(t, windowsEnrollSecretPolicyURI, cmd.TargetLocURI)
				assert.Contains(t, string(cmd.RawCommand), "<Delete><CmdID>"+cmd.CommandUUID+"</CmdID>")
				if tc.deleteFails {
					return errors.New("insert failed")
				}
				return nil
			}
			svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler)}
			svc.config.MDM.WindowsOneTimeEnrollSecrets = tc.oneTime

			var recordedAt *time.Time
			if tc.recorded {
				recordedAt = &enrolledAt
			}
			present, err := svc.isFleetdPresentOnDevice(t.Context(), &fleet.MDMWindowsEnrolledDevice{
				ID:              17,
				MDMDeviceID:     "device-17",
				MDMEnrollUserID: enrollUser,
				HostUUID:        hostUUID,
				CreatedAt:       enrolledAt,
				FleetdPresentAt: recordedAt,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.wantPresent, present)
			assert.Equal(t, !tc.recorded && !tc.nonUPN && !tc.unlinked, ds.WindowsHostLiteByUUIDFuncInvoked)
			assert.Equal(t, tc.wantPresent && !tc.recorded && !tc.nonUPN && !tc.deleteFails && !tc.sentErr, ds.MDMWindowsSetEnrollmentFleetdPresentFuncInvoked)
			assert.Equal(t, tc.wantPolicyDelete, ds.MDMWindowsInsertCommandsForEnrollmentFuncInvoked)
		})
	}
}

// TestReleaseUnusedFleetdInstallSecret covers the gates around the deletion. TestIsFleetdPresentOnDevice covers the presence decision.
func TestReleaseUnusedFleetdInstallSecret(t *testing.T) {
	t.Parallel()

	enrolledAt := time.Date(2026, 6, 10, 9, 36, 32, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		disabled    bool          // windows one-time enroll secrets turned off
		enrollUser  string        // a UPN for a user-driven enrollment, a device token for a programmatic one
		seenOffset  time.Duration // host's last check-in, relative to the enrollment's created_at
		wantDeleted bool
	}{
		{name: "the linked host's fleetd is already running", enrollUser: "alice@example.com", seenOffset: time.Minute, wantDeleted: true},
		{name: "a re-imaged device's old host keeps it for the install", enrollUser: "alice@example.com", seenOffset: -20 * 24 * time.Hour},
		{name: "windows one-time enroll secrets disabled", disabled: true, enrollUser: "alice@example.com", seenOffset: time.Minute},
		{name: "programmatic enrollment", enrollUser: "device-token", seenOffset: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ds := new(mock.Store)
			ds.WindowsHostLiteByUUIDFunc = func(context.Context, string) (*fleet.HostLite, error) {
				return &fleet.HostLite{ID: 1, SeenTime: enrolledAt.Add(tc.seenOffset)}, nil
			}
			ds.GetHostOrbitInfoFunc = func(context.Context, uint) (*fleet.HostOrbitInfo, error) {
				return &fleet.HostOrbitInfo{Version: "1.63.0"}, nil
			}
			ds.WindowsMDMEnrollSecretUsedByOrbitFunc = func(context.Context, uint) (bool, error) {
				return false, nil
			}
			ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFunc = func(ctx context.Context, enrollmentID uint) error {
				assert.EqualValues(t, 17, enrollmentID)
				return nil
			}
			ds.MDMWindowsSetEnrollmentFleetdPresentFunc = func(context.Context, uint, string) error { return nil }
			svc := &Service{ds: ds, config: config.FleetConfig{MDM: config.MDMConfig{WindowsOneTimeEnrollSecrets: !tc.disabled}}}

			svc.releaseUnusedFleetdInstallSecret(t.Context(), &fleet.MDMWindowsEnrolledDevice{
				ID: 17, MDMEnrollUserID: tc.enrollUser, HostUUID: "host-1", CreatedAt: enrolledAt,
			})
			require.Equal(t, tc.wantDeleted, ds.DeleteUnusedWindowsMDMOneTimeEnrollSecretsFuncInvoked)
		})
	}
}

// TestESPReleaseIncludesSkipUserStatusPage verifies that the ESP release
// commands set SkipUserStatusPage=true so that subsequent user logins on an
// already-enrolled device skip the Account setup ESP phase (#51380).
func TestESPReleaseIncludesSkipUserStatusPage(t *testing.T) {
	const provID = "test-provider"
	cmds := buildESPReleaseCommands(provID)

	var found bool
	for _, cmd := range cmds {
		uri := cmd.GetTargetURI()
		if strings.Contains(uri, "SkipUserStatusPage") {
			found = true
			assert.Contains(t, uri, "/Device/",
				"SkipUserStatusPage must be at Device scope, not User scope")
			require.NotNil(t, cmd.Items, "SkipUserStatusPage command must have Items")
			require.NotEmpty(t, cmd.Items, "SkipUserStatusPage command must have at least one Item")
			require.NotNil(t, cmd.Items[0].Data, "SkipUserStatusPage Item must have Data")
			assert.Equal(t, "true", cmd.Items[0].Data.Content,
				"SkipUserStatusPage must be set to true in release commands")
		}
	}
	assert.True(t, found,
		"release commands must include SkipUserStatusPage=true; without it, a second user "+
			"signing in to an already-enrolled device hits a fresh Account setup ESP that hangs (#51380)")
}

// TestCheckWindowsMDMEnrollmentCanReplaceExisting covers which fleetd and Entra enrollments may replace the existing enrollment
// held by the hardware ID they present. Replacing it deletes that enrollment and its host's lock/wipe and related state.
func TestCheckWindowsMDMEnrollmentCanReplaceExisting(t *testing.T) {
	const (
		hwID                   = "F19B99942A3B9C53679F46017599C1FC4953B9BD3F0BC20FF681D0F93FAE5992"
		enrollingHost          = "7C3BA655-C134-4CA5-A23B-CA8147643DA0"
		existingHost           = "A5D3F1A9-1B40-49DC-9D54-B4F558850CB9"
		enrollingEntraDeviceID = "261b8f91-f3fb-4f3d-bc31-de657b7f002b"
		existingEntraDeviceID  = "b5b5715b-73e8-4c03-a6b5-89a121c39d3c"
		deviceID               = "CA47C1C7D55D0643B85CDDE133EE5B99"
	)

	// Attributes of the first warning whose message contains want, or nil when nothing matched.
	warnAttrs := func(h *testutils.TestHandler, want string) map[string]string {
		for _, r := range h.Records() {
			if r.Level != slog.LevelWarn || !strings.Contains(r.Message, want) {
				continue
			}
			attrs := make(map[string]string, 3)
			r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })
			return attrs
		}
		return nil
	}

	linked := &fleet.MDMWindowsEnrolledDevice{ID: 1, HostUUID: existingHost}
	// Enrollments holding the device ID under another hardware ID.
	linkedOtherHardwareID := &fleet.MDMWindowsEnrolledDevice{ID: 2, HostUUID: existingHost}
	linkedEntraOtherHardwareID := &fleet.MDMWindowsEnrolledDevice{ID: 3, HostUUID: existingHost, EntraDeviceID: existingEntraDeviceID}
	linkedEntra := &fleet.MDMWindowsEnrolledDevice{HostUUID: existingHost, EntraDeviceID: existingEntraDeviceID}
	unlinkedEntra := &fleet.MDMWindowsEnrolledDevice{EntraDeviceID: existingEntraDeviceID}
	wipeCmd := &fleet.MDMCommand{}
	wiped := &fleet.HostLockWipeStatus{
		HostFleetPlatform: "windows", WipeMDMCommand: wipeCmd, WipeMDMCommandResult: &fleet.MDMCommandResult{Status: "200"},
	}
	pendingWipe := &fleet.HostLockWipeStatus{HostFleetPlatform: "windows", WipeMDMCommand: wipeCmd}
	noLockWipe := &fleet.HostLockWipeStatus{HostFleetPlatform: "windows"}
	const refused = "hardware ID is enrolled to another host"
	const refusedDeviceID = "device ID is enrolled to another host"

	for _, tc := range []struct {
		name                   string
		enrollingHost          string
		enrollingEntraDeviceID string
		autopilotEntraDeviceID string                          // Entra device ID of the existing host's Autopilot record, empty for none
		existing               *fleet.MDMWindowsEnrolledDevice // nil means no enrollment holds the hardware ID
		byDeviceID             *fleet.MDMWindowsEnrolledDevice // nil means no enrollment holds the device ID
		existingDeleted        bool
		lockWipe               *fleet.HostLockWipeStatus
		dsErr                  error
		wantErr                string
		wantKept               string // Entra device ID a fleetd re-enrollment carries over
	}{
		{name: "no existing enrollment", enrollingHost: enrollingHost},
		{name: "existing enrollment not linked to a host", enrollingHost: enrollingHost, existing: &fleet.MDMWindowsEnrolledDevice{}},
		{name: "same host re-enrolling", enrollingHost: existingHost, existing: linked},
		{name: "same host re-enrolling keeps its Entra device ID", enrollingHost: existingHost, existing: linkedEntra, wantKept: existingEntraDeviceID},
		{
			name: "same host re-enrolling with its UUID in another case", enrollingHost: strings.ToLower(existingHost),
			existing: linkedEntra, lockWipe: noLockWipe, wantKept: existingEntraDeviceID,
		},
		{name: "fleetd enrollment over an unlinked Entra enrollment", enrollingHost: enrollingHost, existing: unlinkedEntra, wantErr: refused},
		{name: "existing host was deleted", enrollingHost: enrollingHost, existing: linked, existingDeleted: true},
		{name: "existing host was wiped", enrollingHost: enrollingHost, existing: linked, lockWipe: wiped},
		{name: "different host", enrollingHost: enrollingHost, existing: linked, lockWipe: noLockWipe, wantErr: refused},
		{name: "different host, existing host's wipe pending", enrollingHost: enrollingHost, existing: linked, lockWipe: pendingWipe, wantErr: refused},
		{name: "Entra: same host re-enrolling", enrollingEntraDeviceID: existingEntraDeviceID, existing: linkedEntra},
		{
			name: "Entra: existing host unbound, its wipe pending", enrollingEntraDeviceID: enrollingEntraDeviceID, existing: linked,
			lockWipe: pendingWipe, wantErr: refused,
		},
		{name: "Entra: existing host unbound, was wiped", enrollingEntraDeviceID: enrollingEntraDeviceID, existing: linked, lockWipe: wiped},
		{
			name: "Entra: existing enrollment unbound and not linked to a host", enrollingEntraDeviceID: enrollingEntraDeviceID,
			existing: &fleet.MDMWindowsEnrolledDevice{},
		},
		{name: "Entra: different host", enrollingEntraDeviceID: enrollingEntraDeviceID, existing: linkedEntra, lockWipe: noLockWipe, wantErr: refused},
		{name: "Entra: different host, existing host was wiped", enrollingEntraDeviceID: enrollingEntraDeviceID, existing: linkedEntra, lockWipe: wiped},
		{
			name: "Entra: different host, existing enrollment unlinked", enrollingEntraDeviceID: enrollingEntraDeviceID, existing: unlinkedEntra,
			wantErr: refused,
		},
		{name: "Entra: no deviceid, enrollment bound", existing: linkedEntra, lockWipe: noLockWipe, wantErr: refused},
		{name: "Entra: no deviceid, existing host unbound", existing: linked, lockWipe: noLockWipe, wantErr: refused},
		{
			name: "Entra: same Autopilot host", enrollingEntraDeviceID: existingEntraDeviceID, existing: linked,
			autopilotEntraDeviceID: existingEntraDeviceID,
		},
		{
			name: "Entra: same Autopilot host, Entra device ID in uppercase", enrollingEntraDeviceID: existingEntraDeviceID, existing: linked,
			autopilotEntraDeviceID: strings.ToUpper(existingEntraDeviceID),
		},
		{
			name: "Entra: different host than the Autopilot host", enrollingEntraDeviceID: enrollingEntraDeviceID, existing: linked,
			autopilotEntraDeviceID: existingEntraDeviceID, lockWipe: noLockWipe, wantErr: refused,
		},
		{
			name: "Entra: no deviceid, Autopilot host", existing: linked, autopilotEntraDeviceID: existingEntraDeviceID,
			lockWipe: noLockWipe, wantErr: refused,
		},
		{name: "same enrollment holds both IDs", enrollingHost: existingHost, existing: linked, byDeviceID: linked},
		{name: "device ID held by the same host, its Entra device ID not carried over", enrollingHost: existingHost, byDeviceID: linkedEntraOtherHardwareID},
		{
			name: "device ID held by another host", enrollingHost: enrollingHost, byDeviceID: linkedOtherHardwareID, lockWipe: noLockWipe,
			wantErr: refusedDeviceID,
		},
		{name: "device ID held by a wiped host", enrollingHost: enrollingHost, byDeviceID: linkedOtherHardwareID, lockWipe: wiped},
		{
			name: "Entra: device ID held by another host", enrollingEntraDeviceID: enrollingEntraDeviceID,
			byDeviceID: linkedEntraOtherHardwareID, lockWipe: noLockWipe, wantErr: refusedDeviceID,
		},
		{
			name: "Entra: device ID held by an unbound host", enrollingEntraDeviceID: enrollingEntraDeviceID,
			byDeviceID: linkedOtherHardwareID, lockWipe: noLockWipe, wantErr: refusedDeviceID,
		},
		{name: "lookup fails", enrollingHost: enrollingHost, dsErr: errors.New("db is down"), wantErr: "db is down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.MDMWindowsGetEnrolledDeviceWithHardwareIDFunc = func(_ context.Context, gotHWID string) (*fleet.MDMWindowsEnrolledDevice, error) {
				require.Equal(t, hwID, gotHWID)
				if tc.dsErr != nil {
					return nil, tc.dsErr
				}
				if tc.existing == nil {
					return nil, &notFoundError{}
				}
				return tc.existing, nil
			}
			ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(_ context.Context, gotDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
				require.Equal(t, deviceID, gotDeviceID)
				if tc.byDeviceID == nil {
					return nil, &notFoundError{}
				}
				return tc.byDeviceID, nil
			}
			ds.HostByUUIDFunc = func(_ context.Context, gotUUID string) (*fleet.Host, error) {
				require.Equal(t, existingHost, gotUUID)
				if tc.existingDeleted {
					return nil, &notFoundError{}
				}
				return &fleet.Host{ID: 1, UUID: gotUUID, Platform: "windows"}, nil
			}
			ds.GetHostAutopilotDeviceFunc = func(_ context.Context, hostID uint) (*fleet.HostAutopilotDevice, error) {
				require.EqualValues(t, 1, hostID)
				if tc.autopilotEntraDeviceID == "" {
					return nil, &notFoundError{}
				}
				return &fleet.HostAutopilotDevice{HostID: hostID, EntraDeviceID: tc.autopilotEntraDeviceID}, nil
			}
			ds.GetHostLockWipeStatusFunc = func(_ context.Context, host *fleet.Host) (*fleet.HostLockWipeStatus, error) {
				require.Equal(t, existingHost, host.UUID)
				return tc.lockWipe, nil
			}
			handler := testutils.NewTestHandler()
			svc := &Service{ds: ds, logger: slog.New(handler)}

			kept, err := svc.checkWindowsMDMEnrollmentCanReplaceExisting(t.Context(), hwID, deviceID, tc.enrollingHost, tc.enrollingEntraDeviceID)
			require.Equal(t, tc.wantKept, kept)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Nil(t, warnAttrs(handler, "refusing windows MDM enrollment"), "an allowed enrollment must not be reported as refused")
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
			if tc.dsErr != nil {
				return
			}

			// Whole-map equality so a renamed or extra attribute fails too: this log line is the only signal.
			attrs := warnAttrs(handler, "refusing windows MDM enrollment")
			idKey, id, matched := "mdm_hardware_id", hwID, tc.existing
			if tc.wantErr == refusedDeviceID {
				idKey, id, matched = "mdm_device_id", deviceID, tc.byDeviceID
			}
			if tc.enrollingHost == "" && matched.EntraDeviceID == "" && tc.autopilotEntraDeviceID == "" {
				require.Equal(t, map[string]string{
					idKey:                       id,
					"enrolling_entra_device_id": tc.enrollingEntraDeviceID,
					"existing_host_uuid":        matched.HostUUID,
				}, attrs)
				return
			}
			if tc.enrollingHost == "" && tc.enrollingEntraDeviceID == "" {
				require.Equal(t, map[string]string{
					idKey:                      id,
					"existing_entra_device_id": existingEntraDeviceID,
					"existing_host_uuid":       matched.HostUUID,
				}, attrs)
				return
			}
			if matched.HostUUID == "" {
				require.Equal(t, map[string]string{
					idKey:                       id,
					"enrolling_host_uuid":       tc.enrollingHost,
					"enrolling_entra_device_id": tc.enrollingEntraDeviceID,
					"existing_entra_device_id":  existingEntraDeviceID,
				}, attrs)
				return
			}
			if tc.enrollingHost == "" {
				require.Equal(t, map[string]string{
					idKey:                       id,
					"enrolling_host_uuid":       tc.enrollingHost,
					"enrolling_entra_device_id": tc.enrollingEntraDeviceID,
					"existing_entra_device_id":  existingEntraDeviceID,
					"existing_host_uuid":        matched.HostUUID,
				}, attrs)
				return
			}
			require.Equal(t, map[string]string{
				idKey:                 id,
				"enrolling_host_uuid": tc.enrollingHost,
				"existing_host_uuid":  existingHost,
			}, attrs)
		})
	}
}

// serveFleetdMetadata serves the fleetd-base metadata that the fleetd install command is built from.
func serveFleetdMetadata(t *testing.T, status int) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"fleetd_base_msi_url":"https://example.com/fleetd.msi","fleetd_base_msi_sha256":"abc"}`))
	}))
	t.Cleanup(srv.Close)
	dev_mode.SetOverride("FLEET_DEV_DOWNLOAD_FLEETDM_URL", srv.URL, t)
}

func TestEnqueueInstallFleetdMintsOnlyWhenInstalling(t *testing.T) {
	const globalSecret = "global-enroll-secret"
	device := &fleet.MDMWindowsEnrolledDevice{ID: 17, MDMDeviceID: "device-17"}

	newService := func(t *testing.T, windowsOneTimeEnrollSecrets bool) (*Service, *mock.Store, *[]string) {
		ds := new(mock.Store)
		var events []string
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}, nil
		}
		ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
			return []*fleet.EnrollSecret{{Secret: globalSecret}}, nil
		}
		ds.MintWindowsMDMOneTimeEnrollSecretFunc = func(ctx context.Context, enrollmentID uint) error {
			require.Equal(t, device.ID, enrollmentID)
			events = append(events, "mint")
			return nil
		}
		ds.MDMWindowsInsertCommandsForEnrollmentFunc = func(ctx context.Context, enrollmentID uint, cmds []*fleet.MDMWindowsCommand) error {
			require.Equal(t, device.ID, enrollmentID)
			require.Len(t, cmds, 1)
			events = append(events, "insert:"+string(cmds[0].RawCommand))
			return nil
		}
		// A user-driven enrollment, which gets an EUA token unless one-time enroll secrets are on.
		ds.MDMWindowsGetEnrolledDeviceWithDeviceIDFunc = func(ctx context.Context, mdmDeviceID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			return &fleet.MDMWindowsEnrolledDevice{ID: device.ID, MDMDeviceID: mdmDeviceID, MDMEnrollUserID: "user@example.com"}, nil
		}
		cfg := config.TestConfig()
		cfg.MDM.WindowsOneTimeEnrollSecrets = windowsOneTimeEnrollSecrets
		cfg.MDM.WindowsWSTEPIdentityCert = "testdata/server.pem"
		cfg.MDM.WindowsWSTEPIdentityKey = "testdata/server.key"
		svc, _ := newTestServiceWithConfig(t, ds, cfg, nil, nil)
		return svc.(validationMiddleware).Service.(*Service), ds, &events
	}

	t.Run("enabled: mints for the enrollment before the command is queued", func(t *testing.T) {
		serveFleetdMetadata(t, http.StatusOK)
		svc, ds, events := newService(t, true)
		require.NoError(t, svc.enqueueInstallFleetdCommand(t.Context(), device))

		require.Len(t, *events, 2)
		require.Equal(t, "mint", (*events)[0], "the placeholder has to have a secret to resolve to by the time it can be delivered")
		// The command stores only the placeholder, never the value, and the global secret is not even looked up.
		require.Contains(t, (*events)[1], fleet.HostSecretPlaceholder(fleet.HostSecretEnrollSecret))
		require.NotContains(t, (*events)[1], globalSecret)
		require.False(t, ds.GetEnrollSecretsFuncInvoked)
		// The one-time secret confirms the end user, so no token is sent.
		require.NotContains(t, (*events)[1], "EUA_TOKEN=")
	})

	t.Run("disabled: queues the global secret without minting", func(t *testing.T) {
		serveFleetdMetadata(t, http.StatusOK)
		svc, _, events := newService(t, false)
		require.NoError(t, svc.enqueueInstallFleetdCommand(t.Context(), device))

		require.Len(t, *events, 1)
		require.Contains(t, (*events)[0], `FLEET_SECRET="`+globalSecret+`"`)
		require.Contains(t, (*events)[0], `EUA_TOKEN="`)
		require.NotContains(t, (*events)[0], windowsEnrollSecretPolicyURI)
	})

	for _, tc := range []struct{ name, secret string }{
		{"double quote", `a"b&<c>`},
		{"trailing backslash", `ab\`},
		{"non-ASCII character", "añb"},
	} {
		t.Run("disabled: a global secret with a "+tc.name+" goes to the registry ahead of the install", func(t *testing.T) {
			serveFleetdMetadata(t, http.StatusOK)
			svc, ds, events := newService(t, false)
			ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
				return []*fleet.EnrollSecret{{Secret: tc.secret}}, nil
			}
			require.NoError(t, svc.enqueueInstallFleetdCommand(t.Context(), device))
			require.Len(t, *events, 1)
			raw := strings.TrimPrefix((*events)[0], "insert:")
			require.NotContains(t, raw, "FLEET_SECRET=")

			// Parsed the way delivery parses it.
			cmds, err := fleet.UnmarshallMultiTopLevelXMLProfile([]byte(raw))
			require.NoError(t, err)
			var verbs []string
			for _, cmd := range cmds {
				verbs = append(verbs, cmd.XMLName.Local)
			}
			require.Equal(t, []string{"Add", "Replace", "Add", "Exec"}, verbs)
			require.Equal(t, windowsEnrollSecretADMXInstallURI, *cmds[0].Items[0].Target)
			require.Equal(t, windowsEnrollSecretPolicyURI, *cmds[1].Items[0].Target)
			// Results for these aren't stored, so they must not look like a queued command to the response handler.
			require.True(t, fleet.IsFleetInternalCmdID(cmds[0].CmdID.Value))
			require.True(t, fleet.IsFleetInternalCmdID(cmds[1].CmdID.Value))

			// The policy value is escaped twice, as an attribute inside the <Data> text.
			var policy struct {
				Data struct {
					Value string `xml:"value,attr"`
				} `xml:"data"`
			}
			require.NoError(t, xml.Unmarshal([]byte("<p>"+html.UnescapeString(cmds[1].Items[0].Data.Content)+"</p>"), &policy))
			require.Equal(t, tc.secret, policy.Data.Value)
		})
	}

	for _, tc := range []struct{ name, secret string }{
		{"a character XML can't carry", "a\x01b"},
		{"a custom variable", `a"$FLEET_SECRET_FOO`},
		{"a host secret variable", "a${FLEET_HOST_SECRET_ENROLL_SECRET}"},
	} {
		t.Run("disabled: a global secret with "+tc.name+" is not installed", func(t *testing.T) {
			serveFleetdMetadata(t, http.StatusOK)
			svc, ds, events := newService(t, false)
			ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
				return []*fleet.EnrollSecret{{Secret: tc.secret}}, nil
			}
			require.NoError(t, svc.enqueueInstallFleetdCommand(t.Context(), device))
			require.Empty(t, *events)
		})
	}

	t.Run("an install skipped for missing metadata leaves no secret behind", func(t *testing.T) {
		// A minted secret nobody is delivered is still a live credential for the enrollment, so it must not be created ahead of
		// an early return.
		serveFleetdMetadata(t, http.StatusInternalServerError)
		svc, _, events := newService(t, true)
		require.NoError(t, svc.enqueueInstallFleetdCommand(t.Context(), device))
		require.Empty(t, *events)
	})
}

func TestShouldSendFleetdInstall(t *testing.T) {
	now := time.Date(2026, 6, 10, 9, 36, 32, 0, time.UTC)

	for _, tc := range []struct {
		name      string
		attempts  int
		pending   bool
		sinceLast time.Duration
		want      bool
	}{
		{name: "never sent", want: true},
		{name: "pending", attempts: 1, pending: true, sinceLast: 10 * fleetdInstallRetryMaxDelay},
		{name: "first retry too early", attempts: 1, sinceLast: 5*time.Minute - time.Second},
		{name: "first retry due", attempts: 1, sinceLast: 5 * time.Minute, want: true},
		{name: "second retry too early", attempts: 2, sinceLast: 10*time.Minute - time.Second},
		{name: "second retry due", attempts: 2, sinceLast: 10 * time.Minute, want: true},
		{name: "capped retry too early", attempts: 5000, sinceLast: 24*time.Hour - time.Second},
		{name: "capped retry due", attempts: 5000, sinceLast: 24 * time.Hour, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.MDMWindowsGetCommandAttemptsFunc = func(_ context.Context, enrollmentID uint, targetLocURI string) (*fleet.MDMWindowsCommandAttempts, error) {
				require.EqualValues(t, 17, enrollmentID)
				require.Equal(t, syncml.FleetdWindowsInstallerGUID, targetLocURI)
				attempts := &fleet.MDMWindowsCommandAttempts{Count: tc.attempts, HasPending: tc.pending}
				if tc.attempts > 0 {
					attempts.LastAttemptAt = new(now.Add(-tc.sinceLast))
				}
				return attempts, nil
			}
			svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), clock: clock.NewMockClock(now)}

			got, err := svc.shouldSendFleetdInstall(t.Context(), &fleet.MDMWindowsEnrolledDevice{ID: 17})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestProcessIncomingMDMCmdsEnrollSecretStatuses(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{})
	svcImpl := svc.(validationMiddleware).Service.(*Service)
	var logs bytes.Buffer
	svcImpl.logger = slog.New(slog.NewTextHandler(&logs, nil))
	enrolledDevice := &fleet.MDMWindowsEnrolledDevice{ID: 42, MDMDeviceID: "device-1", HostUUID: "host-1", EnrolledActivityAt: new(time.Now())}

	ds.MDMWindowsSaveResponseFunc = func(ctx context.Context, _ *fleet.MDMWindowsEnrolledDevice, _ fleet.EnrichedSyncML, _ []string) (*fleet.MDMWindowsSaveResponseResult, error) {
		return nil, nil
	}
	var resendLookup []string
	ds.GetWindowsMDMCommandsForResendingFunc = func(ctx context.Context, enrollmentID uint, cmdUUIDs []string) ([]*fleet.MDMWindowsCommand, error) {
		assert.Equal(t, enrolledDevice.ID, enrollmentID)
		resendLookup = cmdUUIDs
		return nil, nil
	}

	status := func(cmdRef, cmd, code string) string {
		return `<Status><CmdID>s-` + cmdRef + `</CmdID><MsgRef>1</MsgRef><CmdRef>` + cmdRef + `</CmdRef><Cmd>` + cmd + `</Cmd><Data>` + code +
			`</Data></Status>`
	}
	raw := `<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD><VerProto>DM/1.2</VerProto><SessionID>1</SessionID>` +
		`<MsgID>1</MsgID><Source><LocURI>device-1</LocURI></Source></SyncHdr><SyncBody>` +
		status(fleetdEnrollSecretCmdIDPrefix+"admx", "Add", "418") + status("profile-add", "Add", "418") +
		status(fleetdEnrollSecretCmdIDPrefix+"policy", "Replace", "500") + `<Final/></SyncBody></SyncML>`
	reqMsg := &fleet.SyncML{}
	require.NoError(t, xml.Unmarshal([]byte(raw), reqMsg))
	reqMsg.Raw = []byte(raw)

	_, err := svcImpl.processIncomingMDMCmds(ctx, enrolledDevice, reqMsg, RequestAuthStateTrusted)
	require.NoError(t, err)
	// The device answers 418 to the ADMX ingest on every resent fleetd install. Resending it as a Replace would clone that install.
	require.Equal(t, []string{"profile-add"}, resendLookup)
	// A failed secret write is logged, the expected 418 isn't.
	require.Equal(t, 1, strings.Count(logs.String(), "didn't apply the enroll secret"))
	require.Contains(t, logs.String(), "cmd_ref="+fleetdEnrollSecretCmdIDPrefix+"policy status=500")
}

func TestGetPendingMDMCmdsFailsUndeliverableCommands(t *testing.T) {
	pollCmd := &fleet.MDMWindowsCommand{
		CommandUUID:  "poll",
		RawCommand:   []byte(`<Replace><CmdID>poll</CmdID><Item><Target><LocURI>` + syncml.DMClientPollIntervalLocURI + `</LocURI></Target></Item></Replace>`),
		TargetLocURI: syncml.DMClientPollIntervalLocURI,
	}
	badCmd := func(data string) []byte {
		return []byte(`<Replace><CmdID>bad</CmdID><Item><Target><LocURI>./Device/A</LocURI></Target><Data>` + data + `</Data></Item></Replace>`)
	}
	errStore := errors.New("store unavailable")

	for _, c := range []struct {
		name          string
		raw           []byte
		expandSecrets func(ctx context.Context, document string) (string, error)
		lookupErr     error
		failErr       error
		// wantReason is empty when the command isn't failed.
		wantReason string
		delivered  bool
		// stillPending is whether the bad command still counts as pending, which keeps has_pending_commands set.
		stillPending bool
	}{
		{
			name:       "host secret Windows doesn't support",
			raw:        badCmd(fleet.HostSecretPlaceholder(fleet.HostSecretRecoveryLockPassword)),
			wantReason: "host secret type RECOVERY_LOCK_PASSWORD is not supported on Windows",
		},
		{
			name: "host secret from a custom variable",
			raw:  badCmd("$FLEET_SECRET_ALIAS"),
			// a value that runs into the placeholder name, which the validation error would quote
			expandSecrets: func(_ context.Context, document string) (string, error) {
				return strings.ReplaceAll(document, "$FLEET_SECRET_ALIAS", fleet.HostSecretPlaceholder(fleet.HostSecretEnrollSecret)+"_v4lue"), nil
			},
			wantReason: "a $FLEET_HOST_SECRET_ variable comes from a custom variable",
		},
		{
			name: "missing secret variable",
			raw:  badCmd("$FLEET_SECRET_GONE"),
			expandSecrets: func(_ context.Context, document string) (string, error) {
				if strings.Contains(document, "$FLEET_SECRET_GONE") {
					return "", fleet.MissingSecretsError{MissingSecrets: []string{"GONE"}}
				}
				return document, nil
			},
			wantReason: "custom variable not found: $FLEET_SECRET_GONE",
		},
		{
			name: "custom variable fixed only on the primary so far",
			raw:  badCmd("$FLEET_SECRET_FIXED"),
			expandSecrets: func(ctx context.Context, document string) (string, error) {
				value := "value"
				if !ctxdb.IsPrimaryRequired(ctx) {
					value = fleet.HostSecretPlaceholder(fleet.HostSecretEnrollSecret)
				}
				return strings.ReplaceAll(document, "$FLEET_SECRET_FIXED", value), nil
			},
			delivered:    true,
			stillPending: true,
		},
		{
			name:       "doesn't parse",
			raw:        []byte(`<Replace><CmdID>bad</CmdID>`),
			wantReason: "XML syntax error",
		},
		{
			name: "doesn't parse once expanded",
			raw:  badCmd("$FLEET_SECRET_BREAKS"),
			// an unescaped value, which the parser would quote in its error
			expandSecrets: func(_ context.Context, document string) (string, error) {
				return strings.ReplaceAll(document, "$FLEET_SECRET_BREAKS", "s3cr3t&v4lue"), nil
			},
			wantReason: "the command isn't valid XML once its variables are expanded",
		},
		{
			name:         "enroll secret lookup fails",
			raw:          badCmd(fleet.HostSecretPlaceholder(fleet.HostSecretEnrollSecret)),
			lookupErr:    errStore,
			stillPending: true,
		},
		{
			name:         "recording the failure fails",
			raw:          badCmd(fleet.HostSecretPlaceholder(fleet.HostSecretRecoveryLockPassword)),
			failErr:      errStore,
			wantReason:   "host secret type RECOVERY_LOCK_PASSWORD is not supported on Windows",
			stillPending: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.MDMWindowsGetPendingCommandsFunc = func(ctx context.Context, enrollmentID uint) ([]*fleet.MDMWindowsCommand, error) {
				return []*fleet.MDMWindowsCommand{{CommandUUID: "bad", RawCommand: c.raw}, pollCmd}, nil
			}
			ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) {
				if c.expandSecrets != nil {
					return c.expandSecrets(ctx, document)
				}
				return document, nil
			}
			ds.GetLiveWindowsMDMOneTimeEnrollSecretFunc = func(ctx context.Context, enrollmentID uint) (string, error) {
				return "one-time-secret", c.lookupErr
			}
			var failedReason string
			ds.MDMWindowsFailUndeliverableCommandFunc = func(ctx context.Context, enrolledDevice *fleet.MDMWindowsEnrolledDevice, commandUUID, reason string) error {
				require.Equal(t, "bad", commandUUID)
				failedReason = reason
				return c.failErr
			}
			svc, _ := newTestService(t, ds, nil, nil)

			cmds, onlyPollCmdsPending, err := svc.(validationMiddleware).Service.(*Service).getPendingMDMCmds(t.Context(),
				&fleet.MDMWindowsEnrolledDevice{ID: 1})
			require.NoError(t, err, "one bad command must not fail the whole management session")
			wantSent := []string{"poll"}
			if c.delivered {
				wantSent = []string{"bad", "poll"}
			}
			sent := make([]string, 0, len(cmds))
			for _, cmd := range cmds {
				sent = append(sent, cmd.CmdID.Value)
			}
			require.Equal(t, wantSent, sent)
			require.Equal(t, !c.stillPending, onlyPollCmdsPending)
			// Only the lookup case resolves the one-time enroll secret. A host secret aliased by a custom variable must be refused
			// before it's resolved.
			require.Equal(t, c.lookupErr != nil, ds.GetLiveWindowsMDMOneTimeEnrollSecretFuncInvoked)
			if c.wantReason == "" {
				require.False(t, ds.MDMWindowsFailUndeliverableCommandFuncInvoked)
				return
			}
			require.Contains(t, failedReason, c.wantReason)
			require.NotContains(t, failedReason, "v4lue", "a variable's value must not reach the recorded reason")
		})
	}
}

func TestGetPendingMDMCmdsHoldsBackRecentSCEPStatusProbes(t *testing.T) {
	probeUUID := fleet.WindowsSCEPStatusProbeCmdUUIDPrefix + "install-1"
	var probeQueuedAt time.Time
	ds := new(mock.Store)
	ds.MDMWindowsGetPendingCommandsFunc = func(ctx context.Context, enrollmentID uint) ([]*fleet.MDMWindowsCommand, error) {
		return []*fleet.MDMWindowsCommand{{
			CommandUUID: probeUUID,
			RawCommand:  []byte(`<Get><CmdID>` + probeUUID + `</CmdID><Item><Target><LocURI>./Device/A</LocURI></Target></Item></Get>`),
			CreatedAt:   probeQueuedAt,
		}}, nil
	}
	ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) { return document, nil }
	svc, _ := newTestService(t, ds, nil, nil)

	for _, c := range []struct {
		name     string
		age      time.Duration
		wantSent int
	}{
		{name: "just queued", age: 0, wantSent: 0},
		{name: "queued long enough", age: fleet.WindowsSCEPStatusProbeDelay + time.Second, wantSent: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			probeQueuedAt = time.Now().Add(-c.age)
			cmds, onlyPollCmdsPending, err := svc.(validationMiddleware).Service.(*Service).getPendingMDMCmds(t.Context(),
				&fleet.MDMWindowsEnrolledDevice{ID: 1})
			require.NoError(t, err)
			require.Len(t, cmds, c.wantSent)
			// A held-back probe is still pending, so the session must not clear has_pending_commands.
			require.False(t, onlyPollCmdsPending)
		})
	}
}

// A failed check for a RemoteWipe in progress holds the RemoteWipe and sends the other commands.
func TestGetPendingMDMCmdsHoldsRemoteWipeWhenTheCheckFails(t *testing.T) {
	const wipeLocURI = "./Device/Vendor/MSFT/RemoteWipe/doWipeProtected"
	var checkErr error
	ds := new(mock.Store)
	ds.MDMWindowsGetPendingCommandsFunc = func(ctx context.Context, enrollmentID uint) ([]*fleet.MDMWindowsCommand, error) {
		return []*fleet.MDMWindowsCommand{
			{
				CommandUUID:  "wipe",
				RawCommand:   []byte(`<Exec><CmdID>wipe</CmdID><Item><Target><LocURI>` + wipeLocURI + `</LocURI></Target></Item></Exec>`),
				TargetLocURI: wipeLocURI,
			},
			{
				CommandUUID:  "profile",
				RawCommand:   []byte(`<Replace><CmdID>profile</CmdID><Item><Target><LocURI>./Device/A</LocURI></Target></Item></Replace>`),
				TargetLocURI: "./Device/A",
			},
		}, nil
	}
	ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) { return document, nil }
	ds.MDMWindowsRemoteWipeInProgressFunc = func(ctx context.Context, enrollmentID, hostID uint) (bool, error) {
		return false, checkErr
	}
	svc, _ := newTestService(t, ds, nil, nil)

	for _, c := range []struct {
		name     string
		checkErr error
		wantSent []string
	}{
		{name: "check succeeds", wantSent: []string{"wipe", "profile"}},
		{name: "check fails", checkErr: errors.New("database unavailable"), wantSent: []string{"profile"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkErr = c.checkErr
			cmds, onlyPollCmdsPending, err := svc.(validationMiddleware).Service.(*Service).getPendingMDMCmds(t.Context(),
				&fleet.MDMWindowsEnrolledDevice{ID: 1})
			require.NoError(t, err)
			sent := make([]string, 0, len(cmds))
			for _, cmd := range cmds {
				sent = append(sent, cmd.CmdID.Value)
			}
			require.Equal(t, c.wantSent, sent)
			require.False(t, onlyPollCmdsPending)
		})
	}
}
