package fleet

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/google/uuid"
)

const (
	// scepInstallLocURINode is the Windows SCEP ClientCertificateInstall node in scope-less form.
	scepInstallLocURINode = "Vendor/MSFT/ClientCertificateInstall/SCEP"

	// WindowsSCEPSubjectNameSuffix ends the LocURI of the SCEP node carrying the certificate's
	// subject name as an X.500 string.
	WindowsSCEPSubjectNameSuffix = "/Install/SubjectName"

	WindowsMDMAuthNoncePrefix = "mwenonce:"
	// WindowsMDMUnlinkedEnrollmentRefetchPrefix marks, per enrollment row ID, that an unlinked enrollment already requested its one host
	// refetch.
	WindowsMDMUnlinkedEnrollmentRefetchPrefix = "mwerefetch:"
	// WindowsZeroTouchUnmovedEnrollmentRefetchPrefix marks, per enrollment row ID, a refetch already requested for an unmoved enrollment.
	WindowsZeroTouchUnmovedEnrollmentRefetchPrefix = "wztrefetch:"
)

//////////////////////////////////////////////////////////////////////////////////////////////////////////
// MS-MDE2 XML types used by the SOAP protocol
// MS-MDE2 is a client-to-server protocol that consists of a SOAP-based Web service.
// SOAP is a lightweight and XML based protocol that consists of three parts:
// - An envelope that defines a framework for describing what is in a message and how to process it
// - A set of encoding rules for expressing instances of application-defined datatypes
// - And a convention for representing remote procedure calls and responses.

// SoapResponse is the Soap Envelope Response type for MS-MDE2 responses from the server
// This envelope XML message is composed by a mandatory SOAP envelope, a SOAP header, and a SOAP body
type SoapResponse struct {
	XMLName xml.Name       `xml:"http://schemas.xmlsoap.org/soap/envelope/ Envelope"`
	XMLNSS  string         `xml:"xmlns:s,attr"`
	XMLNSA  string         `xml:"xmlns:a,attr"`
	XMLNSU  *string        `xml:"xmlns:u,attr,omitempty"`
	Header  ResponseHeader `xml:"http://schemas.xmlsoap.org/soap/envelope/ Header"`
	Body    BodyResponse   `xml:"http://schemas.xmlsoap.org/soap/envelope/ Body"`
}

// SoapRequest is the Soap Envelope Request type for MS-MDE2 responses to the server
// This envelope XML message is composed by a mandatory SOAP envelope, a SOAP header, and a SOAP body
type SoapRequest struct {
	XMLName   xml.Name      `xml:"Envelope"`
	XMLNSS    string        `xml:"s,attr"`
	XMLNSA    string        `xml:"a,attr"`
	XMLNSU    *string       `xml:"u,attr,omitempty"`
	XMLNSWsse *string       `xml:"wsse,attr,omitempty"`
	XMLNSWST  *string       `xml:"wst,attr,omitempty"`
	XMLNSAC   *string       `xml:"ac,attr,omitempty"`
	Header    RequestHeader `xml:"Header"`
	Body      BodyRequest   `xml:"Body"`

	// Raw XML, stored alongside the decoded fields for convenience
	Raw []byte `xml:"-"`
}

// GetHeaderBinarySecurityToken returns the header BinarySecurityToken if present
func (req *SoapRequest) GetHeaderBinarySecurityToken() (*HeaderBinarySecurityToken, error) {
	if req.Header.Security == nil {
		return nil, errors.New("binarySecurityToken is not present")
	}

	if len(req.Header.Security.Security.Content) == 0 {
		return nil, errors.New("binarySecurityToken is empty")
	}

	if req.Header.Security.Security.Encoding != syncml.EnrollEncode {
		return nil, errors.New("binarySecurityToken encoding is invalid")
	}

	if req.Header.Security.Security.Value != syncml.BinarySecurityDeviceEnroll && req.Header.Security.Security.Value != syncml.BinarySecurityAzureEnroll {
		return nil, errors.New("binarySecurityToken type is invalid")
	}

	return &req.Header.Security.Security, nil
}

// GetMessageID returns the message ID from the header
func (req *SoapRequest) GetMessageID() string {
	return req.Header.MessageID
}

// isValidHeader checks for required fields in the header
func (req *SoapRequest) isValidHeader() error {
	// Check for required fields

	if len(req.XMLNSS) == 0 {
		return errors.New("invalid SOAP header: XMLNSS")
	}

	if len(req.XMLNSA) == 0 {
		return errors.New("invalid SOAP header: XMLNSA")
	}

	if len(req.Header.MessageID) == 0 {
		return errors.New("invalid SOAP header: Header.MessageID")
	}

	if len(req.Header.Action.Content) == 0 {
		return errors.New("invalid SOAP header: Header.Action")
	}

	if len(req.Header.ReplyTo.Address) == 0 {
		return errors.New("invalid SOAP header: Header.ReplyTo")
	}

	if len(req.Header.To.Content) == 0 {
		return errors.New("invalid SOAP header: Header.To")
	}

	return nil
}

// isValidBody checks for the presence of only one message
func (req *SoapRequest) isValidBody() error {
	nonNilCount := 0

	if req.Body.Discover != nil {
		nonNilCount++
	}
	if req.Body.GetPolicies != nil {
		nonNilCount++
	}
	if req.Body.RequestSecurityToken != nil {
		nonNilCount++
	}

	if nonNilCount != 1 {
		return errors.New("invalid SOAP body: Multiple messages or no message")
	}

	return nil
}

// enrollmentVersionAtLeast reports whether the dotted MS-MDE2 version string v (e.g. "9.0") is
// greater than or equal to minVersion (e.g. "4.0"). Components are compared numerically so that
// "10.0" is correctly ordered above "9.0". It returns an error if v is empty or contains a
// non-numeric component.
func enrollmentVersionAtLeast(v, minVersion string) (bool, error) {
	if v == "" {
		return false, errors.New("version is empty")
	}

	vParts := strings.Split(v, ".")
	minParts := strings.Split(minVersion, ".")

	for i := 0; i < len(vParts) || i < len(minParts); i++ {
		var vNum, minNum int
		if i < len(vParts) {
			n, err := strconv.Atoi(vParts[i])
			if err != nil {
				return false, fmt.Errorf("invalid version component %q", vParts[i])
			}
			vNum = n
		}
		if i < len(minParts) {
			// minVersion is expected to be well-formed, but validate it so we don't silently accept bad values.
			n, err := strconv.Atoi(minParts[i])
			if err != nil {
				return false, fmt.Errorf("invalid minVersion component %q", minParts[i])
			}
			minNum = n
		}
		if vNum != minNum {
			return vNum > minNum, nil
		}
	}

	// All compared components are equal.
	return true, nil
}

// IsValidDiscoveryMsg checks for required fields in the Discover message
func (req *SoapRequest) IsValidDiscoveryMsg() error {
	if err := req.isValidHeader(); err != nil {
		return fmt.Errorf("invalid discover message: %s", err)
	}

	if err := req.isValidBody(); err != nil {
		return fmt.Errorf("invalid discover message: %s", err)
	}

	if req.Body.Discover == nil {
		return errors.New("invalid discover message: Discover message not present")
	}

	if len(req.Body.Discover.XMLNS) == 0 {
		return errors.New("invalid discover message: XMLNS")
	}

	// Accept any RequestVersion >= the minimum supported version. The discovery response pins the
	// protocol to EnrollmentVersionV4 and the client negotiates down, so newer Windows builds that
	// advertise higher versions (e.g. "9.0") must not be rejected by an exact-match allow-list.
	atLeastMin, err := enrollmentVersionAtLeast(req.Body.Discover.Request.RequestVersion, syncml.MinSupportedEnrollmentVersion)
	if err != nil {
		return fmt.Errorf("invalid discover message: Request.RequestVersion=%q is not a valid version: %w",
			req.Body.Discover.Request.RequestVersion, err)
	}
	if !atLeastMin {
		return fmt.Errorf("invalid discover message: Request.RequestVersion=%q is below the minimum supported version %q",
			req.Body.Discover.Request.RequestVersion, syncml.MinSupportedEnrollmentVersion)
	}

	// Traverse the AuthPolicies slice and check for valid values
	isInvalidAuth := true
	for _, authPolicy := range req.Body.Discover.Request.AuthPolicies.AuthPolicy {
		if authPolicy == syncml.AuthOnPremise {
			isInvalidAuth = false
			break
		}
	}

	if isInvalidAuth {
		return errors.New("invalid discover message: Request.AuthPolicies")
	}

	return nil
}

// IsValidGetPolicyMsg checks for required fields in the GetPolicies message
func (req *SoapRequest) IsValidGetPolicyMsg() error {
	if err := req.isValidHeader(); err != nil {
		return fmt.Errorf("invalid getpolicies message:  %s", err)
	}

	if err := req.isValidBody(); err != nil {
		return fmt.Errorf("invalid getpolicies message: %s", err)
	}

	if req.Body.GetPolicies == nil {
		return errors.New("invalid getpolicies message:  GetPolicies message not present")
	}

	if len(req.Body.GetPolicies.XMLNS) == 0 {
		return errors.New("invalid getpolicies message: XMLNS")
	}

	return nil
}

// IsValidRequestSecurityTokenMsg checks for required fields in the RequestSecurityToken message
func (req *SoapRequest) IsValidRequestSecurityTokenMsg() error {
	if err := req.isValidHeader(); err != nil {
		return fmt.Errorf("invalid requestsecuritytoken message: %s", err)
	}

	if err := req.isValidBody(); err != nil {
		return fmt.Errorf("invalid requestsecuritytoken message: %s", err)
	}

	if req.Body.RequestSecurityToken == nil {
		return errors.New("invalid requestsecuritytoken message: RequestSecurityToken message not present")
	}

	if len(req.Body.RequestSecurityToken.TokenType) == 0 {
		return errors.New("invalid requestsecuritytoken message: TokenType")
	}

	if len(req.Body.RequestSecurityToken.RequestType) == 0 {
		return errors.New("invalid requestsecuritytoken message: RequestType")
	}

	if len(req.Body.RequestSecurityToken.BinarySecurityToken.ValueType) == 0 {
		return errors.New("invalid requestsecuritytoken message: BinarySecurityToken.ValueType")
	}

	if req.Body.RequestSecurityToken.BinarySecurityToken.ValueType != syncml.EnrollReqTypePKCS10 &&
		req.Body.RequestSecurityToken.BinarySecurityToken.ValueType != syncml.EnrollReqTypePKCS7 {
		return errors.New("invalid requestsecuritytoken message: BinarySecurityToken.EncodingType not supported")
	}

	if len(req.Body.RequestSecurityToken.BinarySecurityToken.Content) == 0 {
		return errors.New("invalid requestsecuritytoken message: BinarySecurityToken.Content")
	}

	if len(req.Body.RequestSecurityToken.AdditionalContext.ContextItems) == 0 {
		return errors.New("invalid requestsecuritytoken message: AdditionalContext.ContextItems missing")
	}

	reqEnrollType, err := req.Body.RequestSecurityToken.GetContextItem(syncml.ReqSecTokenContextItemEnrollmentType)
	if err != nil || (reqEnrollType != syncml.ReqSecTokenEnrollTypeDevice && reqEnrollType != syncml.ReqSecTokenEnrollTypeFull) {
		return fmt.Errorf("invalid requestsecuritytoken message %s: %s - %v", syncml.ReqSecTokenContextItemEnrollmentType, reqEnrollType, err)
	}

	reqDeviceID, err := req.Body.RequestSecurityToken.GetContextItem(syncml.ReqSecTokenContextItemDeviceID)
	if err != nil || len(reqDeviceID) == 0 {
		return fmt.Errorf("invalid requestsecuritytoken message %s: %s - %v", syncml.ReqSecTokenContextItemDeviceID, reqDeviceID, err)
	}

	reqHwDeviceID, err := req.Body.RequestSecurityToken.GetContextItem(syncml.ReqSecTokenContextItemHWDevID)
	if err != nil || len(reqHwDeviceID) == 0 {
		return fmt.Errorf("invalid requestsecuritytoken message %s: %s - %v", syncml.ReqSecTokenContextItemHWDevID, reqHwDeviceID, err)
	}

	reqOSEdition, err := req.Body.RequestSecurityToken.GetContextItem(syncml.ReqSecTokenContextItemOSEdition)
	if err != nil || len(reqOSEdition) == 0 {
		return fmt.Errorf("invalid requestsecuritytoken message %s: %s - %v", syncml.ReqSecTokenContextItemOSEdition, reqOSEdition, err)
	}

	reqOSVersion, err := req.Body.RequestSecurityToken.GetContextItem(syncml.ReqSecTokenContextItemOSVersion)
	if err != nil || len(reqOSVersion) == 0 {
		return fmt.Errorf("invalid requestsecuritytoken message %s: %s - %v", syncml.ReqSecTokenContextItemOSVersion, reqOSVersion, err)
	}

	return nil
}

// Get RequestSecurityToken MDM Message from the body
func (req *SoapRequest) GetRequestSecurityTokenMessage() (*RequestSecurityToken, error) {
	if req.Body.RequestSecurityToken == nil {
		return nil, errors.New("invalid body: RequestSecurityToken message not present")
	}

	return req.Body.RequestSecurityToken, nil
}

// MS-MDE2 and MS-MDM Message types
const (
	MDEDiscovery = iota
	MDEPolicy
	MDEEnrollment
	MDEFault
	MSMDM
)

///////////////////////////////////////////////////////////////
/// Microsoft MS-MDE2 SOAP messages

// ResponseHeader is the header for MDM responses from the server
type ResponseHeader struct {
	Action     Action      `xml:"Action"`
	RelatesTo  string      `xml:"a:RelatesTo"`
	ActivityId *ActivityId `xml:"ActivityId,omitempty"`
	Security   *WsSecurity `xml:"o:Security,omitempty"`
}

// RequestHeader is the header for MDM requests to the server
type RequestHeader struct {
	Action    Action         `xml:"Action"`
	MessageID string         `xml:"MessageID"`
	ReplyTo   ReplyTo        `xml:"ReplyTo"`
	To        To             `xml:"To"`
	Security  *TokenSecurity `xml:"Security,omitempty"`
}

// BodyReponse is the body of the MDM SOAP response message
type BodyResponse struct {
	Xsd                                    *string                                 `xml:"xmlns:xsd,attr,omitempty"`
	Xsi                                    *string                                 `xml:"xmlns:xsi,attr,omitempty"`
	DiscoverResponse                       *DiscoverResponse                       `xml:"DiscoverResponse,omitempty"`
	GetPoliciesResponse                    *GetPoliciesResponse                    `xml:"GetPoliciesResponse,omitempty"`
	RequestSecurityTokenResponseCollection *RequestSecurityTokenResponseCollection `xml:"RequestSecurityTokenResponseCollection,omitempty"`
	SoapFault                              *SoapFault                              `xml:"s:fault,omitempty"`
}

// BodyRequest is the body of the MDM SOAP request message
type BodyRequest struct {
	Xsi                  *string               `xml:"xsi,attr,omitempty"`
	Xsd                  *string               `xml:"xsd,attr,omitempty"`
	Discover             *Discover             `xml:"Discover,omitempty"`
	GetPolicies          *GetPolicies          `xml:"GetPolicies,omitempty"`
	RequestSecurityToken *RequestSecurityToken `xml:"RequestSecurityToken,omitempty"`
}

// HTTP request header field used to indicate the intent of the SOAP request, using a URI value
// See section 6.1.1 on SOAP Spec - https://www.w3.org/TR/2000/NOTE-SOAP-20000508/#_Toc478383527
type Action struct {
	Content        string `xml:",chardata"`
	MustUnderstand string `xml:"mustUnderstand,attr"`
}

// ActivityId is a unique identifier for the activity
type ActivityId struct {
	Content       string `xml:",chardata"`
	CorrelationId string `xml:"CorrelationId,attr"`
	XMLNS         string `xml:"xmlns,attr"`
}

// Timestamp for certificate authentication
type Timestamp struct {
	ID      string `xml:"u:Id,attr"`
	Created string `xml:"u:Created"`
	Expires string `xml:"u:Expires"`
}

// Security token container
type WsSecurity struct {
	XMLNS          string    `xml:"xmlns:o,attr"`
	MustUnderstand string    `xml:"s:mustUnderstand,attr"`
	Timestamp      Timestamp `xml:"u:Timestamp"`
}

// Security token container for encoded security sensitive data
type HeaderBinarySecurityToken struct {
	Content  string `xml:",chardata"`
	Value    string `xml:"ValueType,attr"`
	Encoding string `xml:"EncodingType,attr"`
}

// Get RequestSecurityToken MDM Message from the body
func (token *HeaderBinarySecurityToken) IsValidToken() error {
	if token == nil {
		return errors.New("binary security token is not present")
	}

	if len(token.Content) == 0 {
		return errors.New("binary security token is empty")
	}

	if token.Value != syncml.BinarySecurityDeviceEnroll && token.Value != syncml.BinarySecurityAzureEnroll {
		return errors.New("binary security token is invalid")
	}

	return nil
}

// Check if input token is a valid Azure JWT token
func (token *HeaderBinarySecurityToken) IsAzureJWTToken() bool {
	if token == nil {
		return false
	}

	if token.Value == syncml.BinarySecurityAzureEnroll {
		return true
	}

	return false
}

// Check if input token is a valid Device Enroll token
func (token *HeaderBinarySecurityToken) IsDeviceToken() bool {
	if token == nil {
		return false
	}

	if token.Value == syncml.BinarySecurityDeviceEnroll {
		return true
	}

	return false
}

// TokenSecurity is the security token container for BinSecurityToken
type TokenSecurity struct {
	MustUnderstand string                    `xml:"mustUnderstand,attr"`
	Security       HeaderBinarySecurityToken `xml:"BinarySecurityToken"`
}

// To target endpoint header field
type To struct {
	Content        string `xml:",chardata"`
	MustUnderstand string `xml:"mustUnderstand,attr"`
}

// ReplyTo message correlation header field
type ReplyTo struct {
	Address string `xml:"Address"`
}

///////////////////////////////////////////////////////////////
/// Discover MS-MDE2 Message request type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/36e33def-59ab-484f-b0bc-701496346925

type Discover struct {
	XMLNS   string          `xml:"xmlns,attr"`
	Request DiscoverRequest `xml:"request"`
}

type AuthPolicies struct {
	AuthPolicy []string `xml:"AuthPolicy"`
}

type DiscoverRequest struct {
	XMLNS              string       `xml:"i,attr"`
	EmailAddress       string       `xml:"EmailAddress"`
	RequestVersion     string       `xml:"RequestVersion"`
	DeviceType         string       `xml:"DeviceType"`
	ApplicationVersion string       `xml:"ApplicationVersion"`
	OSEdition          string       `xml:"OSEdition"`
	AuthPolicies       AuthPolicies `xml:"AuthPolicies"`
}

///////////////////////////////////////////////////////////////
/// GetPolicies MS-MDE2 Message request type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/02b080e4-d1d8-4e0c-af14-b77931cec404

type GetPolicies struct {
	XMLNS         string        `xml:"xmlns,attr"`
	Client        Client        `xml:"client"`
	RequestFilter RequestFilter `xml:"requestFilter"`
}

type ClientContent struct {
	Content string `xml:",chardata"`
	Xsi     string `xml:"nil,attr"`
}

type Client struct {
	LastUpdate        ClientContent `xml:"lastUpdate"`
	PreferredLanguage ClientContent `xml:"preferredLanguage"`
}

type RequestFilter struct {
	Xsi string `xml:"nil,attr"`
}

///////////////////////////////////////////////////////////////
/// RequestSecurityToken MS-MDE2 Message request type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/6ba9c509-8bce-4899-85b2-8c3d41f8f845

type RequestSecurityToken struct {
	TokenType           string                 `xml:"TokenType"`
	RequestType         string                 `xml:"RequestType"`
	BinarySecurityToken BinarySecurityToken    `xml:"BinarySecurityToken"`
	AdditionalContext   AdditionalContext      `xml:"AdditionalContext"`
	MapContextItems     map[string]ContextItem `xml:"-"`
}

// BinarySecurityToken contains the base64 encoding representation of the security token
// BinarySecurityToken is the sole operation in the WSTEP protocol. It provides the mechanism for
// certificate enrollment requests, retrieval of pending certificate status, and the request of the
// server key exchange certificate.
// The token format is defined by the WS-Trust X509v3 Enrollment Extensions [MS-WSTEP] specification
// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/5b02c625-ced2-4a01-a8e1-da0ae84f5bb7
type BinarySecurityToken struct {
	Content      string  `xml:",chardata"`
	XMLNS        *string `xml:"xmlns,attr"`
	ValueType    string  `xml:"ValueType,attr"`
	EncodingType string  `xml:"EncodingType,attr"`
}

type ContextItem struct {
	Name  string `xml:"Name,attr"`
	Value string `xml:"Value"`
}

type AdditionalContext struct {
	XMLNS        string        `xml:"xmlns,attr"`
	ContextItems []ContextItem `xml:"ContextItem"`
}

// Get Binary Security Token
func (msg RequestSecurityToken) GetBinarySecurityTokenData() (string, error) {
	if len(msg.BinarySecurityToken.Content) == 0 {
		return "", errors.New("BinarySecurityToken is empty")
	}

	return msg.BinarySecurityToken.Content, nil
}

// Get Binary Security Token Type
func (msg RequestSecurityToken) GetBinarySecurityTokenType() (string, error) {
	if msg.BinarySecurityToken.ValueType == syncml.EnrollReqTypePKCS10 ||
		msg.BinarySecurityToken.ValueType == syncml.EnrollReqTypePKCS7 {
		return msg.BinarySecurityToken.ValueType, nil
	}

	return "", errors.New("BinarySecurityToken is invalid")
}

// Get SecurityToken Context Item
func (msg *RequestSecurityToken) GetContextItem(item string) (string, error) {
	if len(msg.AdditionalContext.ContextItems) == 0 {
		return "", errors.New("ContextItems is empty")
	}

	// Generate map of ContextItems if not there
	if msg.MapContextItems == nil {
		contextMap := make(map[string]ContextItem)
		for _, item := range msg.AdditionalContext.ContextItems {
			contextMap[item.Name] = item
		}
		msg.MapContextItems = contextMap
	}

	itemVal, ok := msg.MapContextItems[item]
	if !ok {
		return "", fmt.Errorf("ContextItem item %s is not present", item)
	}

	return itemVal.Value, nil
}

///////////////////////////////////////////////////////////////
/// DiscoverResponse MS-MDE2 Message response type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/aa198049-e691-41f9-a45a-b973b9089be7

type DiscoverResponse struct {
	XMLName        xml.Name       `xml:"DiscoverResponse"`
	XMLNS          string         `xml:"xmlns,attr"`
	DiscoverResult DiscoverResult `xml:"DiscoverResult"`
}

type DiscoverResult struct {
	AuthPolicy                 string  `xml:"AuthPolicy"`
	EnrollmentVersion          string  `xml:"EnrollmentVersion"`
	EnrollmentPolicyServiceUrl string  `xml:"EnrollmentPolicyServiceUrl"`
	EnrollmentServiceUrl       string  `xml:"EnrollmentServiceUrl"`
	AuthServiceUrl             *string `xml:"AuthenticationServiceUrl"`
}

///////////////////////////////////////////////////////////////
/// GetPoliciesResponse MS-MDE2 Message response type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/6e74dcdb-c3d9-4044-af10-536224904e72

type GetPoliciesResponse struct {
	XMLName  xml.Name `xml:"GetPoliciesResponse"`
	XMLNS    string   `xml:"xmlns,attr"`
	Response Response `xml:"response"`
	OIDs     OIDs     `xml:"oIDs"`
}

type ContentAttr struct {
	Content string `xml:",chardata"`
	Xsi     string `xml:"xsi:nil,attr"`
	XMLNS   string `xml:"xmlns:xsi,attr"`
}

type GenericAttr struct {
	Xsi string `xml:"xsi:nil,attr"`
}

type CertificateValidity struct {
	ValidityPeriodSeconds string `xml:"validityPeriodSeconds"`
	RenewalPeriodSeconds  string `xml:"renewalPeriodSeconds"`
}

type Permission struct {
	Enroll     string `xml:"enroll"`
	AutoEnroll string `xml:"autoEnroll"`
}

type ProviderAttr struct {
	Content string `xml:",chardata"`
}

type PrivateKeyAttributes struct {
	MinimalKeyLength      string         `xml:"minimalKeyLength"`
	KeySpec               GenericAttr    `xml:"keySpec"`
	KeyUsageProperty      GenericAttr    `xml:"keyUsageProperty"`
	Permissions           GenericAttr    `xml:"permissions"`
	AlgorithmOIDReference GenericAttr    `xml:"algorithmOIDReference"`
	CryptoProviders       []ProviderAttr `xml:"provider"`
}
type Revision struct {
	MajorRevision string `xml:"majorRevision"`
	MinorRevision string `xml:"minorRevision"`
}

type Attributes struct {
	CommonName                string               `xml:"commonName"`
	PolicySchema              string               `xml:"policySchema"`
	CertificateValidity       CertificateValidity  `xml:"certificateValidity"`
	Permission                Permission           `xml:"permission"`
	PrivateKeyAttributes      PrivateKeyAttributes `xml:"privateKeyAttributes"`
	Revision                  Revision             `xml:"revision"`
	SupersededPolicies        GenericAttr          `xml:"supersededPolicies"`
	PrivateKeyFlags           GenericAttr          `xml:"privateKeyFlags"`
	SubjectNameFlags          GenericAttr          `xml:"subjectNameFlags"`
	EnrollmentFlags           GenericAttr          `xml:"enrollmentFlags"`
	GeneralFlags              GenericAttr          `xml:"generalFlags"`
	HashAlgorithmOIDReference string               `xml:"hashAlgorithmOIDReference"`
	RARequirements            GenericAttr          `xml:"rARequirements"`
	KeyArchivalAttributes     GenericAttr          `xml:"keyArchivalAttributes"`
	Extensions                GenericAttr          `xml:"extensions"`
}

type GPPolicy struct {
	PolicyOIDReference string      `xml:"policyOIDReference"`
	CAs                GenericAttr `xml:"cAs"`
	Attributes         Attributes  `xml:"attributes"`
}

type Policies struct {
	Policy GPPolicy `xml:"policy"`
}

type Response struct {
	PolicyID           string      `xml:"policyID"`
	PolicyFriendlyName ContentAttr `xml:"policyFriendlyName"`
	NextUpdateHours    ContentAttr `xml:"nextUpdateHours"`
	PoliciesNotChanged ContentAttr `xml:"policiesNotChanged"`
	Policies           Policies    `xml:"policies"`
}

type OID struct {
	Value          string `xml:"value"`
	Group          string `xml:"group"`
	OIDReferenceID string `xml:"oIDReferenceID"`
	DefaultName    string `xml:"defaultName"`
}

type OIDs struct {
	Content string `xml:",chardata"`
	OID     []OID  `xml:"oID"`
}

///////////////////////////////////////////////////////////////
/// RequestSecurityTokenResponseCollection MS-MDE2 Message response type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/3452fe7d-2441-49f7-8801-c056b58edb6a

type RequestSecurityTokenResponseCollection struct {
	XMLName                      xml.Name                     `xml:"RequestSecurityTokenResponseCollection"`
	XMLNS                        string                       `xml:"xmlns,attr"`
	RequestSecurityTokenResponse RequestSecurityTokenResponse `xml:"RequestSecurityTokenResponse"`
}

type SecAttr struct {
	Content string `xml:",chardata"`
	XMLNS   string `xml:"xmlns,attr"`
}

type RequestedSecurityToken struct {
	BinarySecurityToken BinarySecurityToken `xml:"BinarySecurityToken"`
}

type RequestSecurityTokenResponse struct {
	TokenType              string                 `xml:"TokenType"`
	DispositionMessage     SecAttr                `xml:"DispositionMessage"`
	RequestedSecurityToken RequestedSecurityToken `xml:"RequestedSecurityToken"`
	RequestID              SecAttr                `xml:"RequestID"`
}

///////////////////////////////////////////////////////////////
/// SoapFault MS-MDE2 Message response type
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/0a78f419-5fd7-4ddb-bc76-1c0f7e11da23

type Subcode struct {
	Value string `xml:"s:value"`
}

type Code struct {
	Value   string  `xml:"s:value"`
	Subcode Subcode `xml:"s:subcode"`
}

type ReasonText struct {
	Content string `xml:",chardata"`
	Lang    string `xml:"xml:lang,attr"`
}

type Reason struct {
	Text ReasonText `xml:"s:text"`
}

type SoapFault struct {
	XMLName             xml.Name `xml:"s:fault"`
	Code                Code     `xml:"s:code"`
	Reason              Reason   `xml:"s:reason"`
	OriginalMessageType int      `xml:"-"`
}

//////////////////////////////////////////////////////////////////////////////
/// WindowsMDMAccessTokenPayload is the payload that gets encoded as JSON and
/// provided as opaque access token to the RegisterDeviceWithManagement API

type WindowsMDMAccessTokenPayload struct {
	// Type is the enrollment type, such as "programmatic".
	Type    WindowsMDMEnrollmentType `json:"type"`
	Payload struct {
		OrbitNodeKey string `json:"orbit_node_key"`
	} `json:"payload"`
}

type WindowsMDMEnrollmentType int

// List of supported Windows MDM enrollment types

const (
	WindowsMDMProgrammaticEnrollmentType WindowsMDMEnrollmentType = 1
)

func (t *WindowsMDMAccessTokenPayload) IsValidToken() error {
	// Only BSProgrammaticEnrollment are supported for now
	if t.Type != WindowsMDMProgrammaticEnrollmentType {
		return errors.New("invalid binary security payload type")
	}

	if len(t.Payload.OrbitNodeKey) == 0 {
		return errors.New("invalid binary security payload content")
	}

	return nil
}

func (t *WindowsMDMAccessTokenPayload) GetType() WindowsMDMEnrollmentType {
	return t.Type
}

///////////////////////////////////////////////////////////////
/// MS-MDE2 ProvisioningDoc (XML Provisioning Schema) message type
/// Section 2.2.9.1 on the specification
/// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/35e1aca6-1b8a-48ba-bbc0-23af5d46907a

type Param struct {
	Name     string `xml:"name,attr,omitempty"`
	Value    string `xml:"value,attr,omitempty"`
	Datatype string `xml:"datatype,attr,omitempty"`
}

type Characteristic struct {
	Type            string           `xml:"type,attr"`
	Params          []Param          `xml:"parm"`
	Characteristics []Characteristic `xml:"characteristic,omitempty"`
}

type WapProvisioningDoc struct {
	XMLName         xml.Name         `xml:"wap-provisioningdoc"`
	Version         string           `xml:"version,attr"`
	Characteristics []Characteristic `xml:"characteristic"`
}

// Add Characteristic to the Characteristic container
func (msg *Characteristic) AddCharacteristic(c Characteristic) {
	msg.Characteristics = append(msg.Characteristics, c)
}

// Add Param to the Params container
func (msg *Characteristic) AddParam(name string, value string, dataType string) {
	param := Param{Name: name, Value: value, Datatype: dataType}
	msg.Params = append(msg.Params, param)
}

// Add Characteristic to the WapProvisioningDoc
func (msg *WapProvisioningDoc) AddCharacteristic(c Characteristic) {
	msg.Characteristics = append(msg.Characteristics, c)
}

// GetEncodedB64Representation returns encoded WapProvisioningDoc representation
func (msg WapProvisioningDoc) GetEncodedB64Representation() (string, error) {
	rawXML, err := xml.MarshalIndent(msg, "", "  ")
	if err != nil {
		return "", err
	}

	// Appending the XML header beforing encoding it
	xmlContent := append([]byte(xml.Header), rawXML...)

	// Create a replacer to replace both "\n" and "\t"
	replacer := strings.NewReplacer("\n", "", "\t", "")

	// Use the replacer on the string representation of xmlContent
	xmlStripContent := []byte(replacer.Replace(string(xmlContent)))

	return base64.StdEncoding.EncodeToString(xmlStripContent), nil
}

///////////////////////////////////////////////////////////////
/// MDMWindowsEnrolledDevice type
/// Contains the information of the enrolled Windows host

// WindowsMDMEnrollType represents how a Windows device enrolled in MDM.
type WindowsMDMEnrollType int

const (
	// WindowsMDMEnrollTypeProgrammatic is enrollment via fleetd/orbit using an orbit node key.
	WindowsMDMEnrollTypeProgrammatic WindowsMDMEnrollType = iota
	// WindowsMDMEnrollTypeAutomatic is enrollment via Azure JWT (Autopilot, Entra join, Settings app).
	WindowsMDMEnrollTypeAutomatic
)

// WindowsMDMAwaitingConfiguration represents the state of a Windows device's setup experience.
type WindowsMDMAwaitingConfiguration uint

const (
	// WindowsMDMAwaitingConfigurationNone means the device is not awaiting configuration (default, or setup complete/failed).
	WindowsMDMAwaitingConfigurationNone WindowsMDMAwaitingConfiguration = 0
	// WindowsMDMAwaitingConfigurationPending means the device enrolled via autopilot in OOBE and is waiting for orbit
	// to register and setup experience items to be enqueued.
	WindowsMDMAwaitingConfigurationPending WindowsMDMAwaitingConfiguration = 1
	// WindowsMDMAwaitingConfigurationActive means ESP commands have been enqueued and setup progress is being tracked.
	WindowsMDMAwaitingConfigurationActive WindowsMDMAwaitingConfiguration = 2
)

// MDMWindowsESPReleaseAckStatus summarizes the delivery state of the ESP release command that completes the
// Windows Autopilot "Account setup" phase (the user-scope ServerHasFinishedProvisioning Replace).
type MDMWindowsESPReleaseAckStatus struct {
	// Attempted is true when at least one release command targeting the URI has been queued for the enrollment.
	Attempted bool
	// Acked200 is true when any attempt has a recorded 200 result.
	Acked200 bool
	// HasUnacked is true when an attempt is still queued without any response (in flight).
	HasUnacked bool
	// LatestStatus is the status code of the most recently acked attempt ("405", "200", ...), empty when no
	// attempt has a recorded result yet.
	LatestStatus string
}

// MDMWindowsCommandAttempts summarizes the commands queued for a Windows MDM enrollment that target the same LocURI.
type MDMWindowsCommandAttempts struct {
	Count int `db:"attempts"`
	// HasPending is true when one of them is still waiting for the device's response.
	HasPending bool `db:"has_pending"`
	// LastAttemptAt is when the latest one was queued or answered, whichever is later. It is nil when Count is 0.
	LastAttemptAt *time.Time `db:"last_attempt_at"`
	// LastStatus is the status code of the newest answered one, empty when none was answered.
	LastStatus string `db:"last_status"`
}

// MDMWindowsHostConfigState is the per-host Windows MDM state read in a single query on each orbit config check-in for a connected Windows
// host: the Autopilot ESP awaiting-configuration value and whether the host's most recent Windows MDM enrollment has queued, unacknowledged
// MDM commands. Reading both in one query keeps the hot orbit config path to a single round trip.
type MDMWindowsHostConfigState struct {
	AwaitingConfiguration WindowsMDMAwaitingConfiguration
	HasPendingCommands    bool
	// FleetdSyncCapable is the last-observed value of the X-Fleet-Capabilities CapabilityWindowsMDMSync flag for this enrollment, persisted by
	// the orbit-config endpoint. GetOrbitConfig reads it to write-on-change; the OMA-DM management session (which has no capability header)
	// reads it to gate poll relaxation.
	FleetdSyncCapable bool
	// ManagedLocalAccountEscrowed is true once the device has escrowed a managed local account password for this enrollment.
	ManagedLocalAccountEscrowed bool
	// ManagedLocalAccountRotationRequested asks the device to re-provision the account even though a password is already
	// escrowed. Cleared once it escrows the replacement.
	ManagedLocalAccountRotationRequested bool
	// FleetdBitLockerPINCapable is the last-observed value of the X-Fleet-Capabilities CapabilityWindowsBitLockerPIN
	// flag for this enrollment, persisted by the orbit-config endpoint. The device and Fleet Desktop endpoints carry no
	// capability header, so they read this column to decide whether to offer the end user the PIN form.
	FleetdBitLockerPINCapable bool
	// BitLockerPINRequestPending is true while the end user has submitted a startup PIN that the agent has not yet collected.
	// It is denormalized from host_bitlocker_pin_requests so the orbit config poll can answer "is a PIN waiting?" from the
	// enrollment row it already reads. That table is the source of truth; setBitLockerPINPendingFlag keeps this column in step.
	BitLockerPINRequestPending bool
	// EnrollmentID is the enrollment row's, and EnrollmentUpdatedAt is when Fleet last changed that row: a device that enrolls again
	// keeps its row. AccountSID is the account fleetd moved the enrollment to, empty until then.
	EnrollmentID        uint
	EnrollmentUpdatedAt time.Time
	AccountSID          string
}

type MDMWindowsEnrolledDevice struct {
	ID                     uint   `db:"id"`
	HostUUID               string `db:"host_uuid"`
	MDMDeviceID            string `db:"mdm_device_id"`
	MDMHardwareID          string `db:"mdm_hardware_id"`
	MDMDeviceState         string `db:"device_state"`
	MDMDeviceType          string `db:"device_type"`
	MDMDeviceName          string `db:"device_name"`
	MDMEnrollType          string `db:"enroll_type"`
	MDMEnrollUserID        string `db:"enroll_user_id"`
	MDMEnrollProtoVersion  string `db:"enroll_proto_version"`
	MDMEnrollClientVersion string `db:"enroll_client_version"`
	MDMNotInOOBE           bool   `db:"not_in_oobe"`
	// ZTDRegistrationID is the Autopilot ZTDID the device supplied at enrollment
	ZTDRegistrationID string `db:"ztd_registration_id"`
	// EntraDeviceID is the Entra device ID signed into the access token of an Entra enrollment, empty for other enrollments.
	EntraDeviceID           string                          `db:"entra_device_id"`
	AwaitingConfiguration   WindowsMDMAwaitingConfiguration `db:"awaiting_configuration"`
	AwaitingConfigurationAt *time.Time                      `db:"awaiting_configuration_at"`
	CredentialsHash         *[]byte                         `db:"credentials_hash"`
	CredentialsAcknowledged bool                            `db:"credentials_acknowledged"`
	// LastLoginStatus is the value of the com.microsoft/MDM/LoginStatus device alert the device last reported.
	LastLoginStatus *WindowsMDMLoginStatus `db:"last_login_status"`
	// LastLoginStatusAt is when LastLoginStatus last changed. It is written on change, not on every session.
	LastLoginStatusAt *time.Time `db:"last_login_status_at"`
	// AccountSID is the SID of the account fleetd moved this enrollment to. Empty if it's still tied to the account that made it.
	AccountSID string `db:"account_sid"`
	// PollScheduleRelaxed is the INTENDED DMClient poll schedule for this enrollment: true once we have enqueued a Replace to relax its poll
	// (because its fleetd can be woken on demand), false for the aggressive default. Delivery and acknowledgment of that Replace are tracked
	// by the standard Windows MDM command queue, so this only records what we last asked for; the management session re-enqueues only when
	// desired differs from it.
	PollScheduleRelaxed bool `db:"poll_schedule_relaxed"`
	// FleetdSyncCapable is the last-observed CapabilityWindowsMDMSync value for this enrollment, persisted by the orbit-config endpoint. The
	// management session has no capability header, so it gates poll relaxation on this persisted flag rather than re-deriving the capability.
	FleetdSyncCapable bool `db:"fleetd_sync_capable"`
	// HasPendingCommands is the denormalized pending-commands flag as loaded at session start. The management session uses it to gate the
	// per-session refresh: when it is already false and the pending fetch is empty, the refresh is skipped so idle check-ins do zero
	// writer-side statements.
	HasPendingCommands bool `db:"has_pending_commands"`
	// HardwareSerial is the SMBIOS serial the device reported over OMA-DM (DevDetail), persisted while the enrollment
	// is still unlinked so a one-time enroll secret minted for the enrollment captures it.
	HardwareSerial *string `db:"hardware_serial"`
	// EnrolledActivityAt is when the mdm_enrolled activity was recorded for this enrollment, and nil until it has been.
	EnrolledActivityAt *time.Time `db:"enrolled_activity_at"`
	// DeletedHostTeamID is set when the enrollment's host was deleted. It is cleared when the host is linked again.
	DeletedHostTeamID *uint `db:"deleted_host_team_id"`
	// FleetdPresentAt is when fleetd was first seen present for this enrollment, and nil until it has been or after its host is deleted.
	FleetdPresentAt *time.Time `db:"fleetd_present_at"`
	CreatedAt       time.Time  `db:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at"`

	// LinkedHostID is the host that owns HostUUID's Windows MDM state. On insert, it is the enrolling host.
	LinkedHostID *uint `db:"linked_host_id"`
}

// WindowsMDMUUIDOwnedByOtherHostError is returned when a host claims the Windows MDM state of a hardware UUID that another host owns.
type WindowsMDMUUIDOwnedByOtherHostError struct {
	HostUUID    string
	OwnerHostID uint
}

func (e *WindowsMDMUUIDOwnedByOtherHostError) Error() string {
	return fmt.Sprintf("the Windows MDM state of hardware UUID %s belongs to host %d", e.HostUUID, e.OwnerHostID)
}

// WindowsEnrollmentDefaultFleet is the cacheable shape of Datastore.GetWindowsEnrollmentDefaultFleet (see the cached_mysql
// layer). Nil FleetID and empty FleetName mean no default is configured.
type WindowsEnrollmentDefaultFleet struct {
	FleetID   *uint
	FleetName string
}

func (w *WindowsEnrollmentDefaultFleet) Clone() (Cloner, error) {
	return w.Copy(), nil
}

func (w *WindowsEnrollmentDefaultFleet) Copy() *WindowsEnrollmentDefaultFleet {
	clone := *w
	if w.FleetID != nil {
		clone.FleetID = new(*w.FleetID)
	}
	return &clone
}

func (e MDMWindowsEnrolledDevice) AuthzType() string {
	return "mdm_windows"
}

// MDMWindowsSaveResponseResult contains information about significant events
// detected while processing a Windows MDM response. The service layer uses
// this to create activities and fire webhooks.
type MDMWindowsSaveResponseResult struct {
	// WipeFailed is non-nil when a wipe command was processed and the status
	// code indicates failure (not 2xx).
	WipeFailed *MDMWindowsWipeResult
	// WipeSucceeded is non-nil when a wipe command was processed and the
	// status code indicates success (2xx).
	WipeSucceeded *MDMWindowsWipeResult
}

type MDMWindowsWipeResult struct {
	HostUUID string
	// Reset is set when the command was a Reset (doWipePersistProvisionedData) rather than a Wipe.
	Reset bool
}

///////////////////////////////////////////////////////////////
// Microsoft MS-MDM message
// MS-MDM is a client-to-server protocol that consists of a SOAP-based Web service.
// MDM is based on the OMA-DM protocol. Messages are issued by a requester and results and status are returned by a responder as a SynCML message.
// A SyncML message is a well-formed XML document that adheres to the document type definition (DTD), but which does not require validation.
// The XML document is identified by a SyncML document element type that serves as a parent container for the SyncML message.
// The SyncML message consists of a header specified by the SyncHdr  element type and a body specified by the SyncBody element type.
// The SyncML header identifies the routing and versioning information about the SyncML message.
// The SyncML body functions as a container for one or more SyncML commands.
// A SyncML command is specified by individual element types that provide specific details about the command, including any data or meta-information.
// MS-MDM uses a subset of the SyncML message definition specified in OMA-SyncMLRP spec. MDM-specific SyncML xml message format is defined in OMA-DMRP.

type SyncML struct {
	XMLName  xml.Name `xml:"SyncML"`
	Xmlns    string   `xml:"xmlns,attr"`
	SyncHdr  SyncHdr  `xml:"SyncHdr"`
	SyncBody SyncBody `xml:"SyncBody"`

	// Raw XML, stored alongside the decoded fields for convenience
	Raw []byte `xml:"-"`
}

type EnrichedSyncML struct {
	*SyncML
	CmdRefUUIDToStatus  map[string]SyncMLCmd
	CmdRefUUIDToResults map[string]SyncMLCmd
	CmdRefUUIDs         []string
}

func (e EnrichedSyncML) HasCommands() bool {
	return len(e.CmdRefUUIDs) > 0
}

func NewEnrichedSyncML(syncML *SyncML) EnrichedSyncML {
	result := EnrichedSyncML{
		SyncML:              syncML,
		CmdRefUUIDToStatus:  make(map[string]SyncMLCmd),
		CmdRefUUIDToResults: make(map[string]SyncMLCmd),
	}
	for _, protoOp := range result.SyncML.GetOrderedCmds() {
		// results and status should contain a command they're referencing
		cmdRef := protoOp.Cmd.CmdRef
		if !protoOp.Cmd.ShouldBeTracked(protoOp.Verb) || cmdRef == nil {
			continue
		}

		switch protoOp.Verb {
		case CmdStatus:
			result.CmdRefUUIDToStatus[*cmdRef] = protoOp.Cmd
		case CmdResults:
			result.CmdRefUUIDToResults[*cmdRef] = protoOp.Cmd
		default:
			continue
		}
		result.CmdRefUUIDs = append(result.CmdRefUUIDs, *cmdRef)
	}
	return result
}

type SyncHdr struct {
	VerDTD    string   `xml:"VerDTD"`
	VerProto  string   `xml:"VerProto"`
	SessionID string   `xml:"SessionID"`
	MsgID     string   `xml:"MsgID"`
	Target    *LocURI  `xml:"Target,omitempty"`
	Source    *LocURI  `xml:"Source,omitempty"`
	Meta      *MetaHdr `xml:"Meta,omitempty"`
	Cred      *CredHdr `xml:"Cred,omitempty"`
}

type MetaHdr struct {
	MaxMsgSize *string `xml:"MaxMsgSize,omitempty"`
}

type CredHdr struct {
	Meta Meta   `xml:"Meta"`
	Data string `xml:"Data"`
}

// ProtoCmds contains a slice of SyncML protocol commands
type ProtoCmds []SyncMLCmd

// See supported Commands in section 2.2.7.1
type SyncBody struct {
	Final *string `xml:"Final,omitempty"`

	// Request Protocol Commands
	Add     ProtoCmds `xml:"Add,omitempty"`
	Alert   ProtoCmds `xml:"Alert,omitempty"`
	Atomic  ProtoCmds `xml:"Atomic,omitempty"`
	Delete  ProtoCmds `xml:"Delete,omitempty"`
	Exec    ProtoCmds `xml:"Exec,omitempty"`
	Get     ProtoCmds `xml:"Get,omitempty"`
	Replace ProtoCmds `xml:"Replace,omitempty"`

	// Response Protocol Commands
	Results ProtoCmds `xml:"Results,omitempty"`
	Status  ProtoCmds `xml:"Status,omitempty"`

	// Raw container
	Raw ProtoCmds `xml:",omitempty"`
}

// ProtoCmdState is the state of the SyncML protocol commands
type ProtoCmdState int

const (
	Received           ProtoCmdState = iota // Protocol Command was received
	Pending                                 // Protocol Command is on the pending queue and has not been sent yet
	Sent                                    // Protocol Command has been sent
	ResponseProcessing                      // Protocol Command was acknowledged and is being processed
	ResponseAck                             // Protocol Command was acknowledged and processed
)

// Supported protocol command verbs
const (
	CmdAdd     = "Add"     // Protocol Command verb Add
	CmdAlert   = "Alert"   // Protocol Command verb Alert
	CmdAtomic  = "Atomic"  // Protocol Command verb Atomic
	CmdDelete  = "Delete"  // Protocol Command verb Delete
	CmdExec    = "Exec"    // Protocol Command verb Exec
	CmdGet     = "Get"     // Protocol Command verb Get
	CmdReplace = "Replace" // Protocol Command verb Replace
	CmdResults = "Results" // Protocol Command verb Results
	CmdStatus  = "Status"  // Protocol Command verb Status
)

// FleetInternalCmdIDPrefix marks Fleet-injected SyncML commands that are sent inline in a management response but never
// persisted to windows_mdm_commands. The device's <Status>/<Results> for these commands will reference a CmdID that
// won't match any row in windows_mdm_commands. MDMWindowsSaveResponse uses this prefix to skip them before warning
// about "unmatched Windows MDM commands". Example: the DevDetail/SMBIOSSerialNumber Get used to link unlinked Windows
// MDM enrollments (see server/service/microsoft_mdm.go).
const FleetInternalCmdIDPrefix = "fleet-internal-"

// IsFleetInternalCmdID reports whether a SyncML CmdID was injected by Fleet itself and is intentionally absent from
// windows_mdm_commands.
func IsFleetInternalCmdID(cmdID string) bool {
	return strings.HasPrefix(cmdID, FleetInternalCmdIDPrefix)
}

// WindowsSCEPStatusProbeCmdUUIDPrefix marks the queued <Get> commands that read a proxied SCEP profile's
// ClientCertificateInstall status after the host ACKs the install.
const WindowsSCEPStatusProbeCmdUUIDPrefix = "scep-status-"

// WindowsSCEPStatusProbeDelay is how long a SCEP status probe stays queued before it is sent, which gives the device's
// SCEP enrollment time to finish and spaces consecutive probes.
const WindowsSCEPStatusProbeDelay = 30 * time.Second

// IsWindowsSCEPStatusProbeCmdUUID reports whether a Windows MDM command is a SCEP status probe.
func IsWindowsSCEPStatusProbeCmdUUID(cmdUUID string) bool {
	return strings.HasPrefix(cmdUUID, WindowsSCEPStatusProbeCmdUUIDPrefix)
}

// WindowsESPReleaseCmdIDPrefix marks the CmdID of every user-scope ESP release attempt Fleet sends (the initial finalize's
// Replace and each retry).
const WindowsESPReleaseCmdIDPrefix = "esp-release-"

// ValidateWindowsMDMCommandID rejects a CmdID that starts with a prefix Fleet reserves for the commands it sends itself.
// Fleet recognizes those commands by their CmdID, and a command an admin runs keeps the CmdID it was given.
func ValidateWindowsMDMCommandID(cmdID string) error {
	for _, prefix := range []string{FleetInternalCmdIDPrefix, WindowsSCEPStatusProbeCmdUUIDPrefix, WindowsESPReleaseCmdIDPrefix} {
		if strings.HasPrefix(cmdID, prefix) {
			return NewInvalidArgumentError("command", fmt.Sprintf("CmdID can't start with %q. This prefix is reserved for commands Fleet sends.", prefix))
		}
	}
	return nil
}

// ProtoCmdOperation is the abstraction to represent a SyncML Protocol Command
type ProtoCmdOperation struct {
	Verb string    `db:"verb"`
	Cmd  SyncMLCmd `db:"cmd"`
}

// CmdID struct holds the value of a CmdID and a flag to determine whether
// to include a comment when marshaling to XML.
type CmdID struct {
	Value               string
	IncludeFleetComment bool
}

// MarshalXML implements the xml.Marshaler interface
// It optionally adds a predefined comment before the CmdID value when marshaled to XML.
func (c CmdID) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	if c.IncludeFleetComment {
		if err := e.EncodeToken(xml.Comment(" CmdID generated by Fleet ")); err != nil {
			return err
		}
	}

	return e.EncodeElement(c.Value, start)
}

// UnMarshalXML implements the xml.UnMarshaler interface
// It decodes an XML element's content into the CmdID's Value field.
func (c *CmdID) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var value string
	if err := d.DecodeElement(&value, &start); err != nil {
		return err
	}
	c.Value = value
	return nil
}

// Protocol Command
type SyncMLCmd struct {
	XMLName xml.Name         `xml:",omitempty"`
	CmdID   CmdID            `xml:"CmdID"`
	MsgRef  *string          `xml:"MsgRef,omitempty"`
	CmdRef  *string          `xml:"CmdRef,omitempty"`
	Cmd     *string          `xml:"Cmd,omitempty"`
	Data    *string          `xml:"Data,omitempty"`
	Items   []CmdItem        `xml:"Item,omitempty"`
	Chal    *SyncMLChallenge `xml:"Chal,omitempty"`

	// ReplaceCommands is a catch-all for any nested <Replace> commands,
	// which can be found under <Atomic> elements.
	//
	// NOTE: in theory Atomics can have anything except Get verbs, but
	// for the moment we're not allowing anything besides Replaces and Adds
	ReplaceCommands []SyncMLCmd `xml:"Replace,omitempty"`

	// AddCommands is a catch-all for any nested <Add> commands,
	// which can be found under <Atomic> elements.
	AddCommands []SyncMLCmd `xml:"Add,omitempty"`

	// ExecCommands is a catch-all for any nested <Exec> commands,
	// which can be found under <Atomic> elements.
	ExecCommands []SyncMLCmd `xml:"Exec,omitempty"`

	// DeleteCommands is a catch-all for any nested <Delete> commands,
	// which can be found under <Atomic> elements.
	DeleteCommands []SyncMLCmd `xml:"Delete,omitempty"`
}

type SyncMLChallenge struct {
	Meta ChallengeMeta `xml:"Meta"`
}

type ChallengeMeta struct {
	Meta
	NextNonce MetaAttr `xml:"NextNonce,omitempty"`
}

// ParseWindowsMDMCommand parses the raw XML as a single Windows MDM command.
// A single <Exec> command is accepted as input.
func ParseWindowsMDMCommand(rawXMLCmd []byte) (*SyncMLCmd, error) {
	// a command must have the <Exec> element as top-level
	var cmdMsg SyncMLCmd
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimSpace(rawXMLCmd)))
	if err := dec.Decode(&cmdMsg); err != nil {
		return nil, fmt.Errorf("The payload isn't valid XML: %w", err)
	}

	// check if there were multiple top-level elements provided
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("You can run only a single <Exec> command.")
	}

	if cmdMsg.XMLName.Local != CmdExec {
		return nil, errors.New("You can run only <Exec> command type.")
	}
	if len(cmdMsg.Items) != 1 {
		return nil, errors.New("You can run only a single <Exec> command.")
	}
	return &cmdMsg, nil
}

// WindowsMDMRequiresPremiumCmdMessage is the error message displayed by fleetctl mdm
// run-command when a Premium license is required. It must be kept in sync with
// the SyncMLCmd.IsPremium implementation below so that it reflects the proper
// command names.
const WindowsMDMRequiresPremiumCmdMessage = "Missing or invalid license. Wipe command is available in Fleet Premium only."

// IsPremium returns true if the command is available for Fleet premium only.
// See e.g. https://learn.microsoft.com/en-us/windows/client-management/mdm/remotewipe-csp#dowipe
// for details.
func (cmd SyncMLCmd) IsPremium() bool {
	// NOTE: if this implementation changes, make sure to also update the error
	// message above - the WindowsMDMRequiresPremiumCmdMessage constant.
	//
	// LocURITargetsReservedNode canonicalizes the target so the premium gate matches every LocURI form Windows accepts.
	return LocURITargetsReservedNode(cmd.GetTargetURI(), syncml.FleetRemoteWipeTargetLocURI)
}

// DataType returns the SyncMLDataType corresponding to the command's format.
// This is the inverse of the NewTypedSyncMLCmd operation (regarding the
// format part of the command).
func (cmd SyncMLCmd) DataType() SyncMLDataType {
	if cmd.IsEmpty() || cmd.Items[0].Meta == nil ||
		cmd.Items[0].Meta.Format == nil || cmd.Items[0].Meta.Format.Content == nil {
		return SFNoFormat
	}

	switch strings.TrimSpace(*cmd.Items[0].Meta.Format.Content) {
	case "chr":
		return SFText
	case "xml":
		return SFXml
	case "b64":
		return SFBase64
	case "int":
		return SFInteger
	case "bool":
		return SFBoolean
	default:
		return SFNoFormat
	}
}

type CmdItem struct {
	Source *string     `xml:"Source>LocURI,omitempty"`
	Target *string     `xml:"Target>LocURI,omitempty"`
	Meta   *Meta       `xml:"Meta,omitempty"`
	Data   *RawXmlData `xml:"Data"`
}

type RawXmlData struct {
	Attrs   []xml.Attr `xml:",any,attr"`
	Content string     `xml:",innerxml"`
}

type Meta struct {
	Type   *MetaAttr `xml:"Type,omitempty"`
	Format *MetaAttr `xml:"Format,omitempty"`
}

type MetaAttr struct {
	XMLNS   string  `xml:"xmlns,attr"`
	Content *string `xml:",chardata"`
}

type LocURI struct {
	LocURI *string `xml:",omitempty"`
}

func (msg *SyncML) IsValidHeader() error {
	if strings.TrimSpace(msg.Xmlns) == "" {
		return errors.New("msg namespace")
	}

	// SyncML DTD version check
	if msg.SyncHdr.VerDTD != syncml.SyncMLSupportedVersion {
		return errors.New("unsupported DTD version")
	}

	// SyncML Proto version check
	if msg.SyncHdr.VerProto != syncml.SyncMLVerProto {
		return errors.New("unsupported proto version")
	}

	// SyncML SessionID check
	if msg.SyncHdr.SessionID == "" {
		return errors.New("sessionID")
	}

	// SyncML MsgID check
	if msg.SyncHdr.MsgID == "" {
		return errors.New("MsgID")
	}

	// Target LocURI check
	if msg.SyncHdr.Target == nil || msg.SyncHdr.Target.LocURI == nil || strings.TrimSpace(*msg.SyncHdr.Target.LocURI) == "" {
		return errors.New("Target.LocURI")
	}

	// Device ID check
	if msg.SyncHdr.Source == nil || msg.SyncHdr.Source.LocURI == nil || strings.TrimSpace(*msg.SyncHdr.Source.LocURI) == "" {
		return errors.New("Source.LocURI")
	}

	return nil
}

func (msg *SyncML) IsValidBody() error {
	nonNilCount := 0

	if len(msg.SyncBody.Add) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Alert) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Atomic) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Delete) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Exec) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Get) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Replace) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Status) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Results) > 0 {
		nonNilCount++
	}

	if len(msg.SyncBody.Raw) > 0 {
		nonNilCount++
	}

	if nonNilCount == 0 {
		return errors.New("no SyncML protocol commands")
	}

	return nil
}

// IsValidMsg checks for required fields in the SyncML message
func (msg *SyncML) IsValidMsg() error {
	if err := msg.IsValidHeader(); err != nil {
		return fmt.Errorf("invalid SyncML header: %s", err)
	}

	if err := msg.IsValidBody(); err != nil {
		return fmt.Errorf("invalid SyncML body: %s", err)
	}

	return nil
}

func (msg *SyncML) IsFinal() bool {
	if (msg.SyncBody.Final != nil) && strings.TrimSpace(*msg.SyncBody.Final) != "" {
		return true
	}

	return false
}

func (msg *SyncML) GetMessageID() (string, error) {
	if strings.TrimSpace(msg.SyncHdr.MsgID) != "" {
		return msg.SyncHdr.MsgID, nil
	}

	return "", errors.New("message id is empty")
}

func (msg *SyncML) GetSessionID() (string, error) {
	if strings.TrimSpace(msg.SyncHdr.SessionID) != "" {
		return msg.SyncHdr.SessionID, nil
	}

	return "", errors.New("session id is empty")
}

func (msg *SyncML) GetSource() (string, error) {
	if (msg.SyncHdr.Source != nil) &&
		(msg.SyncHdr.Source.LocURI != nil) &&
		strings.TrimSpace(*msg.SyncHdr.Source.LocURI) != "" {

		return *msg.SyncHdr.Source.LocURI, nil
	}

	return "", errors.New("message source is empty")
}

func (msg *SyncML) GetTarget() (string, error) {
	if (msg.SyncHdr.Target != nil) &&
		(msg.SyncHdr.Target.LocURI != nil) &&
		strings.TrimSpace(*msg.SyncHdr.Target.LocURI) != "" {

		return *msg.SyncHdr.Target.LocURI, nil
	}

	return "", errors.New("message target is empty")
}

// GetOrderedCmds returns the commands in the order they are defined in the message.
func (msg *SyncML) GetOrderedCmds() []ProtoCmdOperation {
	var cmds []ProtoCmdOperation

	// Helper function to add commands to the cmds slice
	addCmds := func(cmdsList ProtoCmds, verb string) {
		for _, cmd := range cmdsList {
			cmds = append(cmds, ProtoCmdOperation{Verb: verb, Cmd: cmd})
		}
	}

	// Process each command one by one
	if msg.SyncBody.Add != nil {
		addCmds(msg.SyncBody.Add, CmdAdd)
	}
	if msg.SyncBody.Alert != nil {
		addCmds(msg.SyncBody.Alert, CmdAlert)
	}
	if msg.SyncBody.Atomic != nil {
		addCmds(msg.SyncBody.Atomic, CmdAtomic)
	}
	if msg.SyncBody.Delete != nil {
		addCmds(msg.SyncBody.Delete, CmdDelete)
	}
	if msg.SyncBody.Exec != nil {
		addCmds(msg.SyncBody.Exec, CmdExec)
	}
	if msg.SyncBody.Get != nil {
		addCmds(msg.SyncBody.Get, CmdGet)
	}
	if msg.SyncBody.Replace != nil {
		addCmds(msg.SyncBody.Replace, CmdReplace)
	}
	if msg.SyncBody.Results != nil {
		addCmds(msg.SyncBody.Results, CmdResults)
	}
	if msg.SyncBody.Status != nil {
		addCmds(msg.SyncBody.Status, CmdStatus)
	}

	return cmds
}

type MDMCommandType int

const (
	MDMRaw MDMCommandType = iota
	MDMAdd
	MDMAlert
	MDMAtomic
	MDMDelete
	MDMExec
	MDMGet
	MDMReplace
	MDMResults
	MDMStatus
)

type SyncMLDataType uint16

const (
	SFEmpty SyncMLDataType = iota
	SFNoFormat
	SFText
	SFXml
	SFInteger
	SFBoolean
	SFBase64
)

func (msg *SyncML) AppendCommand(cmdType MDMCommandType, cmd SyncMLCmd) {
	switch cmdType {
	case MDMRaw:
		if msg.SyncBody.Raw == nil {
			msg.SyncBody.Raw = []SyncMLCmd{}
		}
		msg.SyncBody.Raw = append(msg.SyncBody.Raw, cmd)
	case MDMAdd:
		if msg.SyncBody.Add == nil {
			msg.SyncBody.Add = []SyncMLCmd{}
		}
		msg.SyncBody.Add = append(msg.SyncBody.Add, cmd)
	case MDMAlert:
		if msg.SyncBody.Alert == nil {
			msg.SyncBody.Alert = []SyncMLCmd{}
		}
		msg.SyncBody.Alert = append(msg.SyncBody.Alert, cmd)
	case MDMAtomic:
		if msg.SyncBody.Atomic == nil {
			msg.SyncBody.Atomic = []SyncMLCmd{}
		}
		msg.SyncBody.Atomic = append(msg.SyncBody.Atomic, cmd)
	case MDMDelete:
		if msg.SyncBody.Delete == nil {
			msg.SyncBody.Delete = []SyncMLCmd{}
		}
		msg.SyncBody.Delete = append(msg.SyncBody.Delete, cmd)
	case MDMExec:
		if msg.SyncBody.Exec == nil {
			msg.SyncBody.Exec = []SyncMLCmd{}
		}
		msg.SyncBody.Exec = append(msg.SyncBody.Exec, cmd)
	case MDMGet:
		if msg.SyncBody.Get == nil {
			msg.SyncBody.Get = []SyncMLCmd{}
		}
		msg.SyncBody.Get = append(msg.SyncBody.Get, cmd)
	case MDMReplace:
		if msg.SyncBody.Replace == nil {
			msg.SyncBody.Replace = []SyncMLCmd{}
		}
		msg.SyncBody.Replace = append(msg.SyncBody.Replace, cmd)
	case MDMResults:
		if msg.SyncBody.Results == nil {
			msg.SyncBody.Results = []SyncMLCmd{}
		}
		msg.SyncBody.Results = append(msg.SyncBody.Results, cmd)
	case MDMStatus:
		if msg.SyncBody.Status == nil {
			msg.SyncBody.Status = []SyncMLCmd{}
		}
		msg.SyncBody.Status = append(msg.SyncBody.Status, cmd)
	}
}

// SetID sets the MsgID field in the SyncML header
func (msg *SyncML) SetID(cmdID int) {
	msg.SyncHdr.MsgID = strconv.Itoa(cmdID)
}

// IsValid checks for required fields in the SyncML command
func (cmd *SyncMLCmd) IsValid() bool {
	if len(cmd.Items) == 0 && cmd.Data == nil {
		return false
	}

	return true
}

// IsEmpty checks if there are not items in the command
func (cmd *SyncMLCmd) IsEmpty() bool {
	return len(cmd.Items) == 0
}

// GetTargetURI returns the first protocol commands target URI from the items list
// This is OK as the protocol commands only have one item when sent from the server
func (cmd *SyncMLCmd) GetTargetURI() string {
	if cmd.IsEmpty() {
		return ""
	}

	if cmd.Items[0].Target != nil {
		return *cmd.Items[0].Target
	}

	return ""
}

// GetTargetData returns the first protocol commands target data from the items list
// This is OK as the protocol commands only have one item when sent from the server
func (cmd *SyncMLCmd) GetTargetData() string {
	if cmd.IsEmpty() {
		return ""
	}

	if cmd.Items[0].Data != nil {
		return cmd.Items[0].Data.Content
	}

	return ""
}

// GetNormalizedTargetDataForVerification returns the first protocol commands target data
// and normalizes for verification processes
func (cmd *SyncMLCmd) GetNormalizedTargetDataForVerification() string {
	content := cmd.GetTargetData()

	content = strings.TrimSpace(content)
	content = strings.TrimPrefix(content, "<![CDATA[")
	content = strings.TrimSuffix(content, "]]>")

	return content
}

func (cmd *SyncMLCmd) ShouldBeTracked(cmdVerb string) bool {
	if (cmdVerb == "") || cmd.CmdRef == nil || *cmd.CmdRef == "0" {
		return false
	}

	return true
}

// /////////////////////////////////////////////////////////////
// MDMWindowsCommand type
// Represents a command in the windows_mdm_commands table
type MDMWindowsCommand struct {
	CommandUUID  string    `db:"command_uuid"`
	RawCommand   []byte    `db:"raw_command"`
	TargetLocURI string    `db:"target_loc_uri"`
	CreatedAt    time.Time `db:"created_at"`
	UpdatedAt    time.Time `db:"updated_at"`
}

// MDMWindowsCommandHistoryCleanupCounts reports what one retention sweep of the
// Windows MDM command history tables deleted.
type MDMWindowsCommandHistoryCleanupCounts struct {
	Responses int64
	Results   int64
	Commands  int64
}

// Total returns the number of rows deleted across all three tables.
func (c MDMWindowsCommandHistoryCleanupCounts) Total() int64 {
	return c.Responses + c.Results + c.Commands
}

// GetEncodedBinarySecurityToken returns the base64 form of a input payload
func GetEncodedBinarySecurityToken(typeID WindowsMDMEnrollmentType, payload string) (string, error) {
	var pld WindowsMDMAccessTokenPayload
	pld.Type = typeID

	switch typeID {
	case WindowsMDMProgrammaticEnrollmentType:
		pld.Payload.OrbitNodeKey = payload
	default:
		return "", fmt.Errorf("invalid enrollment type: %v", typeID)
	}

	rawBytes, err := json.Marshal(pld)
	if err != nil {
		return "", err
	}

	return base64.URLEncoding.EncodeToString(rawBytes), nil
}

// HostMDMWindowsProfile represents the status of an MDM profile for a Windows host.
type HostMDMWindowsProfile struct {
	HostUUID      string             `db:"host_uuid" json:"host_uuid"`
	CommandUUID   string             `db:"command_uuid" json:"command_uuid"`
	ProfileUUID   string             `db:"profile_uuid" json:"profile_uuid"`
	Name          string             `db:"name" json:"name"`
	Status        *MDMDeliveryStatus `db:"status" json:"status"`
	OperationType MDMOperationType   `db:"operation_type" json:"operation_type"`
	Detail        string             `db:"detail" json:"detail"`
	Hidden        bool               `db:"hidden" json:"hidden"`
}

func (p HostMDMWindowsProfile) ToHostMDMProfile() HostMDMProfile {
	return HostMDMProfile{
		HostUUID:      p.HostUUID,
		ProfileUUID:   p.ProfileUUID,
		Name:          p.Name,
		Identifier:    "",
		Status:        p.Status.StringPtr(),
		OperationType: p.OperationType,
		Detail:        p.Detail,
		Platform:      "windows",
		SelfService:   false,
		Hidden:        p.Hidden,
	}
}

// BuildMDMWindowsProfilePayloadFromMDMResponse builds a
// MDMWindowsProfilePayload for a command that was used to deliver a
// configuration profile.
//
// Profiles are either groups of `<Replace>` or `<Add>` commands at the top-level or wrapped in an `<Atomic>`,
// all commands, whether nested or not has their own CmdID, and therefore their own status in the MDM server
// responses. For example a profile might look like:
//
// <Atomic>
//
//	<CmdID>foo</CmdID>
//
//	<Replace>
//	  <CmdID>bar</CmdID>
//	  ...
//	</Replace>
//	<Replace>
//	  <CmdID>baz</CmdID>
//	  ...
//	</Replace>
//
// </Atomic>
//
// And the response from the MDM server will be something like:
//
// <SyncBody>
// <Status>
//
//	<CmdID>foo</CmdID>
//	<Cmd>Atomic</Cmd>
//	<Data>200</Data>
//	...
//
// </Status>
// <Status>
//
//	<CmdID>bar</CmdID>
//	<Cmd>Replace</Cmd>
//	<Data>200</Data>
//	...
//
// </Status>
// <Status>
//
//	<CmdID>baz</CmdID>
//	<Cmd>Replace</Cmd>
//	<Data>200</Data>
//	...
//
// </Status>
// ...
// </SyncBody>
//
// As currently specified:
//   - The status of the resulting command is:
//   - If atomic: the status of the atomic command
//   - If not atomic: then any failed commands will result in a failed profile delivery
//   - If any command is pending, then the profile delivery is pending
//   - Otherwise the profile delivery is verified
//   - The detail of the resulting command should be an aggregate of all the
//     status responses for that given command
func BuildMDMWindowsProfilePayloadFromMDMResponse(
	// storedCmd is the command as stored, with its custom variables unexpanded: the detail quotes its LocURIs.
	storedCmd MDMWindowsCommand,
	statuses map[string]SyncMLCmd,
	hostUUID string,
	isRemoveOperation bool,
) (*MDMWindowsProfilePayload, error) {
	cmds, err := UnmarshallMultiTopLevelXMLProfile(storedCmd.RawCommand)
	if err != nil {
		return nil, err
	}

	// Select the appropriate status mapper based on operation type.
	// For remove operations, 404 (Not Found), 405 (Not Allowed), and
	// 500 (Command Failed) are treated as success since the setting is
	// effectively not on the device. Our remove operations are best-effort.
	statusMapper := WindowsResponseToDeliveryStatus
	if isRemoveOperation {
		statusMapper = WindowsResponseToDeliveryStatusForRemove
	}

	var commandStatus MDMDeliveryStatus
	if len(cmds) == 0 { // nolint: gocritic // Switch does not make sense for the else-if where we also check the Cmd name
		commandStatus = MDMDeliveryPending
	} else if len(cmds) == 1 && cmds[0].XMLName.Local == CmdAtomic {
		status, ok := statuses[storedCmd.CommandUUID]
		if !ok {
			return nil, fmt.Errorf("missing status for root command %s", storedCmd.CommandUUID)
		}
		commandStatus = statusMapper(*status.Data)
	} else {
		// non atomic profile, loop over all commands to determine overall status
		for _, cmd := range cmds {
			status, ok := statuses[cmd.CmdID.Value]
			if !ok {
				return nil, fmt.Errorf("missing status for command %s", cmd.CmdID.Value)
			}
			cmdStatus := statusMapper(*status.Data)
			if cmdStatus == MDMDeliveryFailed {
				// Failed always take precedence
				commandStatus = MDMDeliveryFailed
				break
			} else if cmdStatus == MDMDeliveryPending && commandStatus != MDMDeliveryFailed {
				// If we get pending, we set to pending unless we already have failed
				commandStatus = MDMDeliveryPending
			}
		}
		if commandStatus == "" {
			// Only if command status was not set by failed or pending do we mark it as verifying
			commandStatus = MDMDeliveryVerified
		}
	}

	var details []string
	// userChannelRejected records whether a user-channel LocURI is among the ones that failed. It is the per-LocURI signal.
	var userChannelRejected bool
	// Only failures contribute to the admin-facing detail string.
	if commandStatus == MDMDeliveryFailed || isRemoveOperation {
		addDetail := func(cmd SyncMLCmd, status SyncMLCmd) {
			locURI := cmd.GetTargetURI()
			if commandStatus == MDMDeliveryFailed {
				details = append(details, fmt.Sprintf("%s: status %s", locURI, *status.Data))
			}
			if isUserChannelLocURI(locURI) && isWindowsUserContextRejection(*status.Data) {
				userChannelRejected = true
			}
		}

		if len(cmds) == 1 && cmds[0].XMLName.Local == CmdAtomic {
			// atomic profile
			for _, nested := range slices.Concat(cmds[0].ReplaceCommands, cmds[0].AddCommands, cmds[0].DeleteCommands, cmds[0].ExecCommands) {
				if status, ok := statuses[nested.CmdID.Value]; ok && status.Data != nil {
					addDetail(nested, status)
				}
			}
		} else {
			// non atomic profile, loop over all commands
			for _, cmd := range cmds {
				if status, ok := statuses[cmd.CmdID.Value]; ok && status.Data != nil {
					addDetail(cmd, status)
				}
			}
		}
	}

	detail := strings.Join(details, ", ")
	return &MDMWindowsProfilePayload{
		HostUUID:            hostUUID,
		Status:              &commandStatus,
		OperationType:       "",
		Detail:              detail,
		CommandUUID:         storedCmd.CommandUUID,
		UserChannelRejected: userChannelRejected,
	}, nil
}

// isUserChannelLocURI reports whether a LocURI targets a node on the OMA-DM user channel, using the same canonicalization
// the scope classifier uses so the two cannot disagree.
func isUserChannelLocURI(locURI string) bool {
	return strings.HasPrefix(CanonicalLocURI(locURI), "User/")
}

// isWindowsUserContextRejection reports whether a SyncML status on a user-channel LocURI is one Windows returns when the
// operation cannot be applied for want of a user context. This is an allow-list.
//
// The entries are the codes actually observed in testing: 500 on the SCEP root node of an enrollment with no bound user
// identity, 405 on a user-scope write during OOBE, and 404 on a user-scope Replace on a device-bound enrollment with
// nobody signed in. The caller holds only while the enrollment is awaiting a user context, and once one is present these
// errors count as real failures.
func isWindowsUserContextRejection(status string) bool {
	switch status {
	case syncml.CmdStatusCommandFailed, syncml.CmdStatusNotAllowed, syncml.CmdStatusNotFound:
		return true
	default:
		return false
	}
}

// WindowsResponseToDeliveryStatus converts a response string from Windows MDM
// into an MDMDeliveryStatus.
//
// If the response starts with "2" (any 2xx response), it returns
// MDMDeliveryVerified, otherwise, it returns MDMDeliveryFailed.
func WindowsResponseToDeliveryStatus(resp string) MDMDeliveryStatus {
	if len(resp) == 0 {
		return MDMDeliveryPending
	}

	if strings.HasPrefix(resp, "2") {
		return MDMDeliveryVerified
	}

	return MDMDeliveryFailed
}

// WindowsResponseToDeliveryStatusForRemove converts a SyncML response status to an
// MDMDeliveryStatus for remove operations. Profile removal is best-effort: the admin
// wants the profile gone from Fleet regardless of whether the device can undo it.
//
// Treated as success (verified):
//   - 2xx: device confirmed removal
//   - 404 (Not Found): setting was never on the device
//   - 405 (Not Allowed): CSP node is read-only per OMA-DM spec
//   - 500 (Command Failed): CSP doesn't support <Delete>; in manual testing Windows
//     returns 500 (not 405) for nodes that can't be deleted, such as
//     DeviceLock/AccountLockoutPolicy and some SystemServices CSP nodes
func WindowsResponseToDeliveryStatusForRemove(resp string) MDMDeliveryStatus {
	if len(resp) == 0 {
		return MDMDeliveryPending
	}
	if strings.HasPrefix(resp, "2") ||
		resp == syncml.CmdStatusNotFound ||
		resp == syncml.CmdStatusNotAllowed ||
		resp == syncml.CmdStatusCommandFailed {
		return MDMDeliveryVerified
	}
	return MDMDeliveryFailed
}

// BuildDeleteCommandFromProfileBytes generates SyncML <Delete> commands that
// reverse the settings applied by the given profile. It parses the profile's
// SyncML to extract all OMA-URIs from <Replace> and <Add> commands,
// then generates <Delete> commands targeting those same URIs.
//
// Delete commands are never wrapped in <Atomic>, even if the original profile
// was atomic. Removal is best-effort: individual deletions may fail (e.g., the
// CSP node doesn't support deletion).
//
// locURIsInUseByOtherProfiles is an optional set of LocURIs that are still targeted by other active profiles in the same team.
// These LocURIs will be skipped when generating <Delete> commands, so that deleting one profile does not undo settings enforced
// by a different profile. Both sides are compared in CanonicalLocURI form, so the set may hold any spelling and still protects a
// node the deleted profile spells differently.
func BuildDeleteCommandFromProfileBytes(profileBytes []byte, commandUUID string, profileUUID string, locURIsInUseByOtherProfiles ...map[string]struct{}) (*MDMWindowsCommand, error) {
	// Substitute $FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID with the profile UUID.
	// This is the only Fleet variable that appears in LocURIs (enforced by
	// upload validation). The install path replaces it with the profile UUID
	// so the CSP node is created at e.g. .../SCEP/<profileUUID>/Install/ServerURL.
	// The delete path must use the same UUID so the <Delete> targets the right node.
	normalized := FleetVarSCEPWindowsCertificateIDRegexp.ReplaceAll(profileBytes, []byte(profileUUID))

	// Mirror the install-side behavior: SCEP profiles are wrapped in <Atomic> if not already.
	normalized = WrapSCEPProfileInAtomic(normalized)

	allURIs := ExtractLocURIsFromProfileBytes(normalized)
	if len(allURIs) == 0 {
		return nil, nil
	}

	// Filter out LocURIs that are still targeted by other active profiles, comparing canonical forms.
	inUse := make(map[string]struct{})
	if len(locURIsInUseByOtherProfiles) > 0 {
		for uri := range locURIsInUseByOtherProfiles[0] {
			inUse[CanonicalLocURI(uri)] = struct{}{}
		}
	}

	var safeURIs []string
	for _, uri := range allURIs {
		if _, ok := inUse[CanonicalLocURI(uri)]; !ok {
			safeURIs = append(safeURIs, uri)
		}
	}

	return BuildDeleteCommandFromLocURIs(safeURIs, commandUUID)
}

// BuildDeleteCommandFromLocURIs generates individual <Delete> commands for
// the given LocURIs. Returns nil if locURIs is empty.
func BuildDeleteCommandFromLocURIs(locURIs []string, commandUUID string) (*MDMWindowsCommand, error) {
	if len(locURIs) == 0 {
		return nil, nil
	}

	var deleteCmds []SyncMLCmd
	for _, uri := range locURIs {
		cmdID := uuid.NewString()
		if len(deleteCmds) == 0 {
			cmdID = commandUUID
		}
		target := uri
		deleteCmds = append(deleteCmds, SyncMLCmd{
			XMLName: xml.Name{Local: CmdDelete},
			CmdID:   CmdID{Value: cmdID, IncludeFleetComment: true},
			Items:   []CmdItem{{Target: &target}},
		})
	}

	rawCommand, err := xml.Marshal(deleteCmds)
	if err != nil {
		return nil, fmt.Errorf("marshalling delete commands: %w", err)
	}

	return &MDMWindowsCommand{
		CommandUUID:  commandUUID,
		RawCommand:   rawCommand,
		TargetLocURI: "",
	}, nil
}

// xml.Unmarshal expects a single top-level element, or all top-level elements to have the same <Tag>
// We therefore wrap the incoming profile bytes with Root, and then parse the individual commands into an array for further processing.
func UnmarshallMultiTopLevelXMLProfile(profileBytes []byte) ([]SyncMLCmd, error) {
	// Wrap the profile bytes in a root element to handle multiple top-level commands
	wrappedXML := "<root>" + string(profileBytes) + "</root>"

	// Parse the XML to extract individual command elements
	var root struct {
		Commands []SyncMLCmd `xml:",any"`
	}

	if err := xml.Unmarshal([]byte(wrappedXML), &root); err != nil {
		return nil, fmt.Errorf("unmarshalling wrapped profile: %w", err)
	}

	if len(root.Commands) == 0 {
		return nil, errors.New("no commands found in profile")
	}

	return root.Commands, nil
}

// CanonicalLocURI returns the comparison form of an OMA-DM LocURI: surrounding whitespace trimmed, the optional "./" prefix
// dropped, and an explicit leading "Device/" scope segment dropped. Windows treats "./Device/Vendor/X", "./Vendor/X",
// "Device/Vendor/X" and "Vendor/X" as the same device-scoped node (see validateLocURIFormat's empirically-verified notes; user
// scope must be explicit, so "./User/..." stays distinct).
func CanonicalLocURI(locURI string) string {
	s := strings.TrimSpace(locURI)
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "Device/")
	return s
}

// WrapSCEPProfileInAtomic wraps profileBytes in <Atomic> when the profile targets the Windows SCEP ClientCertificateInstall
// node and isn't already wrapped.
func WrapSCEPProfileInAtomic(profileBytes []byte) []byte {
	if bytes.Contains(profileBytes, []byte(scepInstallLocURINode)) && !bytes.Contains(profileBytes, []byte("<Atomic>")) {
		return fmt.Appendf([]byte{}, "<Atomic>%s</Atomic>", profileBytes)
	}
	return profileBytes
}

// WindowsMDMLoginStatus is the value of the com.microsoft/MDM/LoginStatus device alert (see syncml.AlertTypeLoginStatus).
type WindowsMDMLoginStatus string

const (
	// WindowsMDMLoginStatusUser means a user with an MDM account is signed in, so the user channel is writable.
	WindowsMDMLoginStatusUser WindowsMDMLoginStatus = "user"

	// WindowsMDMLoginStatusOthers means someone is signed in but has no MDM account, so only device-wide configuration
	// applies. This is the value Windows reports throughout OOBE, where the setup account (defaultuser0) holds the
	// session.
	WindowsMDMLoginStatusOthers WindowsMDMLoginStatus = "others"

	// WindowsMDMLoginStatusNone means no user is signed in.
	WindowsMDMLoginStatusNone WindowsMDMLoginStatus = "none"
)

// IsValid reports whether status is one of the three documented values. Anything else is ignored rather than persisted, so an
// unrecognized value cannot silently release the user-scoped profile gate.
func (s WindowsMDMLoginStatus) IsValid() bool {
	switch s {
	case WindowsMDMLoginStatusUser, WindowsMDMLoginStatusOthers, WindowsMDMLoginStatusNone:
		return true
	default:
		return false
	}
}

// WindowsUserScopeHoldDetail is shown while Fleet is waiting for a user context that can still arrive. The row stays pending
// (NULL status), so the reconciler re-evaluates it every tick and delivers as soon as the device reports a signed-in MDM user.
const WindowsUserScopeHoldDetail = "Waiting for an end user to sign in with a Microsoft Entra ID account. " +
	"Fleet will deliver this profile automatically."

// WindowsUserScopeRemoveHoldDetail is the removal counterpart of WindowsUserScopeHoldDetail: a <Delete> on a user-channel node
// needs the same user context an install does, so a removal waits on the same signal.
const WindowsUserScopeRemoveHoldDetail = "Waiting for an end user to sign in with a Microsoft Entra ID account. " +
	"Fleet will remove this profile automatically."

// WindowsUserScopeHoldDetailAnyUser is the hold detail for a device-bound enrollment (no Entra user attached, e.g. a
// fleetd enrollment). Its user channel resolves to whoever is signed in, so the wait is for any user, not an Entra one.
const WindowsUserScopeHoldDetailAnyUser = "Waiting for an end user to sign in. " +
	"Fleet will deliver this profile automatically."

// WindowsUserScopeRemoveHoldDetailAnyUser is the removal counterpart of WindowsUserScopeHoldDetailAnyUser.
const WindowsUserScopeRemoveHoldDetailAnyUser = "Waiting for an end user to sign in. " +
	"Fleet will remove this profile automatically."

// WindowsUserScopeHoldDetailSystem is the hold detail for an enrollment fleetd moved to the SYSTEM account. Unlike the other
// holds, no sign-in ends it.
const WindowsUserScopeHoldDetailSystem = "Fleet doesn't deliver user-scoped profiles to hosts set up with Windows zero-touch yet."

// WindowsUserScopeRemoveHoldDetailSystem is the removal counterpart of WindowsUserScopeHoldDetailSystem.
const WindowsUserScopeRemoveHoldDetailSystem = "Fleet doesn't remove user-scoped profiles from hosts set up with Windows zero-touch yet."

// IsWindowsUserScopeHoldDetail reports whether a host profile row's detail is one the user-scope gate wrote while
// waiting for a user context, which is what distinguishes a deliberately-held row from an ordinary pending one.
func IsWindowsUserScopeHoldDetail(detail string) bool {
	switch detail {
	case WindowsUserScopeHoldDetail, WindowsUserScopeRemoveHoldDetail,
		WindowsUserScopeHoldDetailAnyUser, WindowsUserScopeRemoveHoldDetailAnyUser,
		WindowsUserScopeHoldDetailSystem, WindowsUserScopeRemoveHoldDetailSystem:
		return true
	default:
		return false
	}
}

// IsWindowsUserScopeInstallHoldDetail reports whether a detail is one of the install-direction hold texts. A pending
// removal whose install row still carries one of these never reached the device at all.
func IsWindowsUserScopeInstallHoldDetail(detail string) bool {
	return detail == WindowsUserScopeHoldDetail || detail == WindowsUserScopeHoldDetailAnyUser ||
		detail == WindowsUserScopeHoldDetailSystem
}

// WindowsUserScopeHoldDetailFor returns the hold detail matching the operation being held and the kind of enrollment
// doing the waiting: user-bound (Entra UPN) enrollments wait for their enrolled user, device-bound ones for any user, and
// ones bound to SYSTEM for Fleet to support them.
func WindowsUserScopeHoldDetailFor(op MDMOperationType, state WindowsUserContextState, userBoundEnrollment bool) string {
	switch {
	case op == MDMOperationTypeRemove && state == WindowsUserContextSystem:
		return WindowsUserScopeRemoveHoldDetailSystem
	case state == WindowsUserContextSystem:
		return WindowsUserScopeHoldDetailSystem
	case op == MDMOperationTypeRemove && userBoundEnrollment:
		return WindowsUserScopeRemoveHoldDetail
	case op == MDMOperationTypeRemove:
		return WindowsUserScopeRemoveHoldDetailAnyUser
	case userBoundEnrollment:
		return WindowsUserScopeHoldDetail
	default:
		return WindowsUserScopeHoldDetailAnyUser
	}
}

// WindowsEnrollmentUserContext is the slice of an enrollment the user-scoped profile gate reads: who the enrollment is bound
// to, and the last user context the device reported.
type WindowsEnrollmentUserContext struct {
	HostUUID string `db:"host_uuid"`
	// EnrollUserID is a UPN for user-driven (Entra) enrollments and the orbit node key for programmatic ones, which is
	// what distinguishes an enrollment that can have a user context from one that never will.
	EnrollUserID    string                 `db:"enroll_user_id"`
	LastLoginStatus *WindowsMDMLoginStatus `db:"last_login_status"`
	AccountSID      string                 `db:"account_sid"`
}

// WindowsUserContextState is whether an enrollment has, or could ever have, an MDM user context. It decides what happens to
// user-scoped profiles: deliver, hold, or fail fast.
type WindowsUserContextState string

const (
	// WindowsUserContextPresent means the enrollment reported LoginStatus "user": the user channel is writable.
	WindowsUserContextPresent WindowsUserContextState = "present"

	// WindowsUserContextCanArrive means the enrollment has no usable user context now but can gain one at a sign-in.
	// For a user-bound (UPN) enrollment this covers "others", "none", and never-observed alike: the hold releases on a
	// positive "user" report, not on the absence of a contrary one. For a device-bound enrollment it means a positively
	// observed non-"user" status: the device itself said nobody usable is signed in.
	WindowsUserContextCanArrive WindowsUserContextState = "can_arrive"

	// WindowsUserContextUnknown means the enrollment binds no user identity AND has never reported a login status, so
	// Fleet cannot tell whether the user channel is writable: on a device-bound enrollment it resolves to whoever is
	// signed in, which the enrollment row alone cannot see.
	//
	// Fleet does not gate these enrollments. Delivery proceeds as it always has, and a genuine rejection surfaces through
	// the normal failure path rather than being predicted from the enrollment type. Once the device reports a login
	// status the enrollment leaves this state for good: "user" delivers, anything else holds until a sign-in.
	WindowsUserContextUnknown WindowsUserContextState = "unknown"

	// WindowsUserContextSystem means fleetd moved the enrollment to the SYSTEM account (Windows zero-touch), so that deleting a
	// local user can't unenroll the device. Windows then reports LoginStatus "user" whoever is signed in, accepts user-channel
	// writes, and applies them to SYSTEM. Nothing sent there reaches a person, so user-scoped profiles are always held.
	WindowsUserContextSystem WindowsUserContextState = "system"
)

// WindowsSystemAccountSID is the well-known SID of the SYSTEM account.
const WindowsSystemAccountSID = "S-1-5-18"

// HoldsUserScope reports whether Fleet holds the enrollment's user-scoped profiles instead of sending them.
func (s WindowsUserContextState) HoldsUserScope() bool {
	return s == WindowsUserContextCanArrive || s == WindowsUserContextSystem
}

// WindowsProfileScope is the OMA-DM channel a Windows profile writes to.
type WindowsProfileScope string

const (
	// WindowsProfileScopeDevice targets the device channel ("./Device/..." or the equivalent scope-less spelling). It is
	// deliverable whenever the device is enrolled.
	WindowsProfileScopeDevice WindowsProfileScope = "device"

	// WindowsProfileScopeUser targets the user channel ("./User/..."). Windows rejects these writes until the enrollment has
	// an MDM user context, so delivery is gated on the enrollment's observed user context.
	WindowsProfileScopeUser WindowsProfileScope = "user"
)

// WindowsProfileScopeFromBytes classifies a Windows profile by the channel its commands write to: user scope if ANY target
// LocURI resolves under "./User/", device scope otherwise. A profile mixing both is user-scoped, because its user-channel
// commands fail without a user context and the SCEP atomic wrapper makes delivery all-or-nothing anyway.
//
// Classification reads the LocURI as written, before Fleet variables and secrets are substituted per host. The scope segment is
// therefore expected to be literal: a profile must spell out "./User/" or "User/" for user channel.
func WindowsProfileScopeFromBytes(profileBytes []byte) WindowsProfileScope {
	normalized := WrapSCEPProfileInAtomic(profileBytes)

	cmds, err := UnmarshallMultiTopLevelXMLProfile(normalized)
	if err != nil || len(cmds) == 0 {
		// Unparseable content cannot be shown to target the user channel. Delivery fails on its own terms elsewhere; do
		// not let a parse failure route a profile into the user-context gate.
		return WindowsProfileScopeDevice
	}

	for _, cmd := range cmds {
		if cmd.XMLName.Local == CmdAtomic {
			for _, nested := range slices.Concat(cmd.ReplaceCommands, cmd.AddCommands, cmd.ExecCommands, cmd.DeleteCommands) {
				if isUserChannelLocURI(nested.GetTargetURI()) {
					return WindowsProfileScopeUser
				}
			}
			continue
		}
		switch cmd.XMLName.Local {
		case CmdReplace, CmdAdd, CmdExec, CmdDelete:
			if isUserChannelLocURI(cmd.GetTargetURI()) {
				return WindowsProfileScopeUser
			}
		}
	}
	return WindowsProfileScopeDevice
}

// ExtractLocURIsFromProfileBytes returns all Target LocURIs found in the
// profile's Replace and Add commands. Exec commands are excluded (they
// trigger one-time actions, not persistent settings). For Atomic profiles,
// nested commands are inspected.
func ExtractLocURIsFromProfileBytes(profileBytes []byte) []string {
	// Mirror the install-side SCEP normalization.
	normalized := WrapSCEPProfileInAtomic(profileBytes)

	cmds, err := UnmarshallMultiTopLevelXMLProfile(normalized)
	if err != nil || len(cmds) == 0 {
		return nil
	}

	// The returned URIs are compared across profile versions and across profiles (edit-diffing, shared-LocURI protection) and become
	// <Delete> targets. Trim surrounding whitespace so a formatting-only change to a LocURI's spelling is not treated as a different
	// node, which would generate a <Delete> for a node the new version still enforces.
	var uris []string
	for _, cmd := range cmds {
		if cmd.XMLName.Local == CmdAtomic {
			for _, nested := range cmd.ReplaceCommands {
				if uri := strings.TrimSpace(nested.GetTargetURI()); uri != "" {
					uris = append(uris, uri)
				}
			}
			for _, nested := range cmd.AddCommands {
				if uri := strings.TrimSpace(nested.GetTargetURI()); uri != "" {
					uris = append(uris, uri)
				}
			}
		} else if cmd.XMLName.Local == CmdReplace || cmd.XMLName.Local == CmdAdd {
			if uri := strings.TrimSpace(cmd.GetTargetURI()); uri != "" {
				uris = append(uris, uri)
			}
		}
	}
	return uris
}

// LocURITargetsReservedNode reports whether locURI targets the given Fleet-reserved node, or any descendant of it, matching
// at path-segment boundaries.
func LocURITargetsReservedNode(locURI, reservedLocURI string) bool {
	node := strings.Trim(reservedLocURI, "/")
	// Frame both the canonicalized LocURI and the node with "/" so the substring match is boundary-safe on both ends.
	return strings.Contains("/"+CanonicalLocURI(locURI)+"/", "/"+node+"/")
}

// ProfileTargetsReservedLocURI reports whether any Target LocURI in the profile targets the given Fleet-reserved node.
func ProfileTargetsReservedLocURI(profileBytes []byte, reservedLocURI string) bool {
	// Quick reject without parsing: the reserved node name (minus the "/" anchors) must appear literally somewhere for any
	// LocURI form, scoped or scope-less, to target it. Most Windows profiles don't reference it, so this avoids the XML parse
	// below for the common case (this helper runs in loops over every profile during profile set/update flows).
	// XML references (e.g. "&#101;") only decode to the node name when parsed, so any "&" takes the slow path.
	if !bytes.Contains(profileBytes, []byte(strings.Trim(reservedLocURI, "/"))) && !bytes.Contains(profileBytes, []byte("&")) {
		return false
	}
	// Confirm a real Add/Replace Target LocURI targets the node
	for _, uri := range ExtractLocURIsFromProfileBytes(profileBytes) {
		if LocURITargetsReservedNode(uri, reservedLocURI) {
			return true
		}
	}
	return false
}
