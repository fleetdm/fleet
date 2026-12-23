package service

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/ee/server/service/hostidentity/httpsig"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/cryptoutil"
	"github.com/smallstep/pkcs7"
)

// This code largely adapted from fleet/website/api/controllers/get-est-device-certificate.js
func (svc *Service) RequestCertificate(ctx context.Context, p fleet.RequestCertificatePayload) (*string, error) {
	auth, authOk := authz.FromContext(ctx)
	if !authOk {
		// This shouldn't be possible
		return nil, &fleet.BadRequestError{Message: "Missing authentication authorization context"}
	}

	var hostID *uint
	if auth.AuthnMethod() == authz.AuthnHTTPMessageSignature {
		// Device-auth path
		svc.authz.SkipAuthorization(ctx)

		hostIdentityCert, certOk := httpsig.FromContext(ctx)
		if !certOk {
			return nil, fleet.NewPermissionError("Missing host identity certificate for signed certificate request.")
		}
		if hostIdentityCert.HostID == nil {
			return nil, fleet.NewPermissionError("Host identity certificate is not associated with an enrolled host.")
		}
		hostID = hostIdentityCert.HostID

	} else if err := svc.authz.Authorize(ctx, &fleet.RequestCertificatePayload{}, fleet.ActionWrite); err != nil {
		// User-based auth path
		return nil, err
	}

	certificateRequest, err := svc.parseCSR(ctx, p.CSR)
	if err != nil {
		svc.logger.ErrorContext(ctx, "Failed to parse CSR during certificate request", "err", err)
		return nil, InvalidCSRError{}
	}

	ca, err := svc.ds.GetCertificateAuthorityByID(ctx, p.ID, true)
	if err != nil {
		return nil, err
	}

	issueCert, err := svc.newCertificateIssuer(ca)
	if err != nil {
		return nil, &fleet.BadRequestError{Message: err.Error(), InternalErr: err}
	}

	if err := svc.verifyRequesterIdentity(ctx, p, hostID, fleet.CAType(ca.Type), certificateRequest); err != nil {
		return nil, err
	}

	envelope, err := issueCert(ctx, certificateRequest)
	if err != nil {
		svc.logger.ErrorContext(ctx, "Certificate request to the certificate authority failed", "ca_id", ca.ID, "ca_type", ca.Type, "err", err)
		// A CA that could not serve the request gets a 503 with Retry-After, so curl --retry and
		// similar clients wait and retry instead of failing the install.
		if _, ok := errors.AsType[fleet.CertificateAuthorityTransientError](err); ok {
			return nil, err
		}
		return nil, &fleet.BadRequestError{Message: err.Error(), InternalErr: err}
	}

	if !p.ReturnPEMCertificate {
		// Wrap the certificate in a PEM block for easier consumption by the client.
		return new("-----BEGIN PKCS7-----\n" + string(envelope) + "\n-----END PKCS7-----\n"), nil
	}

	pemCert, err := pkcs7EnvelopeToPEM(envelope)
	if err != nil {
		svc.logger.ErrorContext(ctx, "Failed to convert PKCS7 envelope to PEM certificate", "ca_id", ca.ID, "err", err)
		return nil, ctxerr.Wrap(ctx, err, "converting PKCS7 envelope to PEM certificate")
	}
	return &pemCert, nil
}

// verifyRequesterIdentity applies the identity safeguards to the CSR: the IdP introspection
// allowlist, the calling host's end-user binding, and IdP token introspection. hostID is the
// calling host for device-signed requests and nil otherwise.
func (svc *Service) verifyRequesterIdentity(ctx context.Context, p fleet.RequestCertificatePayload, hostID *uint, caType fleet.CAType,
	certificateRequest *x509.CertificateRequest,
) error {
	appConfig, err := svc.ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "loading app config for certificate request")
	}

	idpProvided, err := p.IdPCredentialsProvided()
	if err != nil {
		return err
	}

	// server.allow_request_certificate_any_idp skips both identity safeguards: any endpoint may
	// vouch, and device requests are not bound to the host's end user.
	var bindHostID *uint
	if !svc.config.Server.AllowRequestCertificateAnyIdP {
		if err := appConfig.Integrations.CheckCertIdPIntrospection(p.IDPOauthURL, p.IDPClientID); err != nil {
			return err
		}
		if !appConfig.Integrations.CertificatesDisableHostEndUserBinding.Value {
			bindHostID = hostID
		}
	}

	// Both identity checks bind to one identity in the CSR. Usually that is its single email
	// address, which the UPN must agree with, and a CSR missing either cannot be bound, so it is
	// refused rather than partly checked. Google CAS refuses a certificate that mixes the UPN with
	// email, DNS, URI or IP SANs, so for it the UPN is the identity and the only SAN allowed. That
	// shape is checked on every request, since Google would reject anything else.
	var identity, csrEmail, csrUsername string
	upnOnly := caType == fleet.CATypeGoogleCAS
	switch {
	case upnOnly:
		identity, err = extractCSROnlyUPN(ctx, certificateRequest)
		if err == nil {
			err = checkCSROnlyUPNSubject(ctx, certificateRequest, identity)
		}
		if err != nil {
			svc.logger.ErrorContext(ctx, "CSR did not have the UPN-only format the certificate authority requires", "err", err)
			return InvalidCSRError{}
		}
	case bindHostID != nil || idpProvided:
		csrEmail, csrUsername, err = svc.extractCSRUserInfo(ctx, certificateRequest)
		if err != nil {
			svc.logger.ErrorContext(ctx, "CSR did not have expected format for identity verification", "err", err)
			return InvalidCSRError{}
		}
		// The UPN is a SAN entry independent of the email, and it is the field 802.1X and AD-backed
		// mTLS authenticate on, so binding the email alone would still let a caller name a victim
		// there. Binding the UPN to the email binds it transitively once the email is bound below.
		if bindHostID != nil && !upnMatchesEmail(csrEmail, csrUsername) {
			mismatch := hostEndUserMismatchError()
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to host end user binding", "host_id", *bindHostID, "err", mismatch)
			return mismatch
		}
		identity = csrEmail
	}

	// Runs before introspection: a pure DB lookup, so a request that cannot pass it never reaches
	// the network.
	if bindHostID != nil {
		if err := svc.verifyHostEndUserBinding(ctx, *bindHostID, identity); err != nil {
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to host end user binding", "host_id", *bindHostID, "err", err)
			return err
		}
	}

	idpUsername := ""
	if idpProvided {
		introspectionResponse, err := svc.introspectIDPToken(ctx, *p.IDPClientID, *p.IDPToken, *p.IDPOauthURL)
		if err != nil {
			svc.logger.ErrorContext(ctx, "Failed to introspect IDP token during certificate request", "idp_url", *p.IDPOauthURL, "err", err)
			return InvalidIDPTokenError{}
		}
		if !introspectionResponse.Active {
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to inactive IDP token", "idp_url", *p.IDPOauthURL)
			return InvalidIDPTokenError{}
		}
		// This field is technically optional in the spec though its omittance may indicate an incompatible IDP or setup
		if introspectionResponse.Username == nil || len(*introspectionResponse.Username) == 0 {
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to missing username in IDP token introspection response")
			return InvalidIDPTokenError{}
		}

		idpUsername = *introspectionResponse.Username

		// Without host binding this is checked after the token, so an invalid token is reported as such.
		if !upnOnly && !upnMatchesEmail(csrEmail, csrUsername) {
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to mismatch between CSR email and UPN", "csr_email", csrEmail, "csr_upn", csrUsername)
			return InvalidCSRError{}
		}

		// The CSR's identity must name the user the IdP token belongs to. The email is compared
		// exactly, as it always has been; the Google CAS UPN ignoring ASCII case, as IdPs compare usernames.
		if upnOnly && !equalFoldASCII(identity, idpUsername) {
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to mismatch between CSR UPN and IDP token username", "csr_upn", identity, "idp_username", idpUsername)
			return InvalidIDPTokenError{}
		}
		if !upnOnly && csrEmail != idpUsername {
			svc.logger.ErrorContext(ctx, "Failing Certificate Request due to mismatch between CSR email and IDP token username", "csr_email", csrEmail, "idp_username", idpUsername)
			// The email in the CSR must match the username from the IDP token introspection
			return InvalidIDPTokenError{}
		}
	}

	logAttrs := []any{"ca_id", p.ID, "idp_username", idpUsername}
	if upnOnly {
		logAttrs = append(logAttrs, "csr_upn", identity)
		if hostID != nil {
			logAttrs = append(logAttrs, "host_id", *hostID)
		}
	}
	svc.logger.InfoContext(ctx, "Retrieving certificate", logAttrs...)
	return nil
}

// certificateIssuer issues a certificate for a caller-supplied CSR from one certificate authority.
// It returns the certificate as a base64-encoded PKCS7 envelope.
type certificateIssuer func(ctx context.Context, csr *x509.CertificateRequest) ([]byte, error)

func (svc *Service) newCertificateIssuer(ca *fleet.CertificateAuthority) (certificateIssuer, error) {
	switch fleet.CAType(ca.Type) {
	case fleet.CATypeHydrant, fleet.CATypeCustomESTProxy:
		estCA, err := ca.ESTProxyCA()
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, csr *x509.CertificateRequest) ([]byte, error) {
			return issueESTCertificate(ctx, svc.estService, estCA, csr)
		}, nil
	case fleet.CATypeNDESSCEPProxy:
		if ca.URL == nil {
			return nil, errors.New("Certificate authority does not have a SCEP URL configured.")
		}
		scepURL := *ca.URL
		return func(ctx context.Context, csr *x509.CertificateRequest) ([]byte, error) {
			return issueSCEPCertificate(ctx, svc.scepEnrollmentClient, scepURL, csr)
		}, nil
	case fleet.CATypeGoogleCAS:
		googleCAS, err := ca.GoogleCASCA()
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, csr *x509.CertificateRequest) ([]byte, error) {
			return svc.issueGoogleCASCertificate(ctx, googleCAS, csr)
		}, nil
	default:
		return nil, errors.New("This API currently only supports Hydrant, EST, NDES, and Google CAS Certificate Authorities.")
	}
}

// issueESTCertificate serves Hydrant and custom EST CAs. The CA receives the CSR's DER as the client signed it, base64
// encoded, so nothing else in the request payload reaches it, and parseCSR has refused the parts of the DER that Go
// skips and a CA could take certificate contents from. It is wrapped because EST bodies use MIME base64 (RFC 7030 via
// RFC 2045), which limits lines to 76 characters.
func issueESTCertificate(ctx context.Context, estService fleet.ESTService, ca fleet.ESTProxyCA, csr *x509.CertificateRequest) ([]byte, error) {
	certificate, err := estService.GetCertificate(ctx, ca, string(wrapBase64(csr.Raw))) //nolint (staticheck bug)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "EST certificate request failed")
	}
	return certificate.Certificate, nil
}

// issueSCEPCertificate serves SCEP CAs. Any challenge the CA requires must already be in the
// caller-signed CSR, since Fleet cannot add one without the CSR's private key.
func issueSCEPCertificate(ctx context.Context, client fleet.SCEPEnrollmentClient, scepURL string, csr *x509.CertificateRequest) ([]byte, error) {
	cert, err := client.GetCertificate(ctx, scepURL, csr)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "SCEP certificate request failed")
	}
	envelope, err := pkcs7.DegenerateCertificate(cert.Raw)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "encoding issued certificate as PKCS7")
	}
	return wrapBase64(envelope), nil
}

// issueGoogleCASCertificate serves Google CAS CAs. Google returns a PEM certificate, which is
// wrapped as a PKCS7 envelope so the response has the same shape as every other CA's.
func (svc *Service) issueGoogleCASCertificate(ctx context.Context, ca fleet.GoogleCASCA, csr *x509.CertificateRequest) ([]byte, error) {
	cert, err := svc.googleCASService.IssueCertificate(ctx, ca, csr)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "Google CAS certificate request failed")
	}
	if err := checkIssuedIdentity(ctx, cert, csr); err != nil {
		// Google issued it, so it stays valid unless revoked; the pool and serial identify it.
		// RequestCertificate logs the error.
		svc.logger.ErrorContext(ctx, "Not returning the certificate Google CAS issued", "ca_pool", ca.CAPoolResourceName(),
			"serial", cert.SerialNumber.String())
		return nil, err
	}
	envelope, err := pkcs7.DegenerateCertificate(cert.Raw)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "encoding issued certificate as PKCS7")
	}
	return wrapBase64(envelope), nil
}

// checkIssuedIdentity requires the issued certificate to identify the requester only by the CSR's UPN.
func checkIssuedIdentity(ctx context.Context, cert *x509.Certificate, csr *x509.CertificateRequest) error {
	requested, err := extractCSROnlyUPN(ctx, csr)
	if err != nil {
		return err
	}
	sanOID := asn1.ObjectIdentifier{2, 5, 29, 17}
	securityIdentifierOID := asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 25, 2}
	var issued string
	sans := 0
	for _, ext := range cert.Extensions {
		switch {
		case ext.Id.Equal(securityIdentifierOID):
			return ctxerr.New(ctx, "Google CAS issued a certificate with identity information Fleet didn't request. Check the CA pool's issuance policy.")
		case ext.Id.Equal(sanOID):
			sans++
			if issued, err = parseOnlyUPNSAN(ctx, ext.Value); err != nil {
				return ctxerr.Wrap(ctx, err, "Google CAS issued a certificate whose SAN isn't only the requested UPN. Check the CA pool's issuance policy.")
			}
		}
	}
	if sans != 1 || issued != requested {
		return ctxerr.New(ctx, "Google CAS issued a certificate for another UPN than the requested one. Check the CA pool's issuance policy.")
	}
	return nil
}

// wrapBase64 base64-encodes data in 64-character lines, which PEM (RFC 7468) requires and MIME
// base64 (RFC 2045) allows. encoding/pem wraps only when writing a whole block with its armor.
func wrapBase64(data []byte) []byte {
	const lineLength = 64
	encoded := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(encoded) > lineLength {
		b.WriteString(encoded[:lineLength])
		b.WriteByte('\n')
		encoded = encoded[lineLength:]
	}
	b.WriteString(encoded)
	return []byte(b.String())
}

func hostEndUserMismatchError() error {
	return fleet.NewPermissionError("Certificate subject does not match the end user identity recorded for this host.")
}

// verifyHostEndUserBinding requires the CSR's identity to be the one the calling host is recorded as
// belonging to. It fails closed: a host with no recorded IdP username is rejected, which is what
// stops a host enrolled with a leaked enroll secret even when it holds a valid stolen token.
func (svc *Service) verifyHostEndUserBinding(ctx context.Context, hostID uint, identity string) error {
	mismatch := hostEndUserMismatchError()

	// Only an end user from a trusted source is an identity to bind to.
	endUsers, _, err := fleet.GetEndUsersForIdentity(ctx, svc.ds, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting end users for host end user binding")
	}
	// GetEndUsersForIdentity returns at most one record, the SCIM one where it exists and otherwise one built
	// from device mapping, so index zero is the host's identity. Same shape as the Fleet variable
	// expansion in certificate_templates.go and profile_variables.go.
	if len(endUsers) == 0 || endUsers[0].IdpUserName == "" {
		return mismatch
	}
	// Case-insensitive for ASCII letters only, matching the IdP username check.
	if !equalFoldASCII(endUsers[0].IdpUserName, identity) {
		return mismatch
	}
	// The host UUID is client-chosen and end users are linked to hosts by UUID, so a host row that shares its
	// UUID with another may hold an end user it never proved. Refuse both rows: Fleet can't tell which is real.
	shared, err := svc.ds.HostSharesUUIDWithOtherHost(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "checking host uuid for host end user binding")
	}
	if shared {
		svc.logger.WarnContext(ctx, "host shares its UUID with another host, its end user can't be trusted for a certificate request",
			"host_id", hostID)
		return mismatch
	}
	return nil
}

// upnMatchesEmail reports whether a CSR's UPN names the same identity as its email: the full
// address or its complete local part, compared case-insensitively as IdPs do. A shorter prefix
// such as "ali" for alice@example.com, or a truncated domain, names no identity and is refused,
// as is an empty UPN, which would otherwise be a prefix of everything.
func upnMatchesEmail(email, upn string) bool {
	if upn == "" {
		return false
	}
	return strings.EqualFold(upn, email) || strings.EqualFold(upn, fleet.EmailLocalPart(email))
}

// pkcs7EnvelopeToPEM converts a base64-encoded PKCS7 envelope (as returned by an EST
// /simpleenroll response, per RFC 7030) into a single PEM-encoded CERTIFICATE block.
// It returns an error unless the envelope contains exactly one certificate.
func pkcs7EnvelopeToPEM(envelope []byte) (string, error) {
	// EST returns base64-encoded PKCS7 with potential whitespace; strip it before decoding.
	stripped := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, string(envelope))

	derBytes, err := base64.StdEncoding.DecodeString(stripped)
	if err != nil {
		return "", fmt.Errorf("decoding base64 PKCS7 envelope: %w", err)
	}

	p7, err := pkcs7.Parse(derBytes)
	if err != nil {
		return "", fmt.Errorf("parsing PKCS7 envelope: %w", err)
	}
	// Per RFC 7030 §4.2.3, the EST /simpleenroll SimplePKIResponse carries the single
	// issued certificate. Reject anything else so callers don't have to guess which cert
	// is the leaf.
	if len(p7.Certificates) != 1 {
		return "", fmt.Errorf("expected exactly 1 certificate in EST PKCS7 envelope, got %d", len(p7.Certificates))
	}

	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p7.Certificates[0].Raw})
	if pemBytes == nil {
		return "", errors.New("encoding certificate to PEM")
	}
	return string(pemBytes), nil
}

func (svc *Service) introspectIDPToken(ctx context.Context, idpClientID, idpToken, idpOauthURL string) (*oauthIntrospectionResponse, error) {
	httpClient := fleethttp.NewClient(fleethttp.WithTimeout(20 * time.Second))
	introspectionRequest := url.Values{
		"client_id": []string{idpClientID},
		"token":     []string{idpToken},
	}
	introspectionBody := introspectionRequest.Encode()
	req, err := http.NewRequestWithContext(ctx, "POST", idpOauthURL, strings.NewReader(introspectionBody))
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "Failed to create introspection request")
	}
	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "Failed to introspect IDP token")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ctxerr.Errorf(ctx, "IDP token introspection failed with status code %d", resp.StatusCode)
	}

	oauthIntrospectionResponse := &oauthIntrospectionResponse{}
	if err := json.NewDecoder(resp.Body).Decode(oauthIntrospectionResponse); err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "Failed to decode IDP token introspection response")
	}

	return oauthIntrospectionResponse, nil
}

func (svc *Service) parseCSR(ctx context.Context, csr string) (*x509.CertificateRequest, error) {
	// unescape newlines
	block, _ := pem.Decode([]byte(strings.ReplaceAll(csr, "\\n", "\n")))
	if block == nil {
		return nil, ctxerr.New(ctx, "invalid CSR format")
	}

	req, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "failed to parse CSR")
	}
	// Signature verification cost grows with RSA key size.
	if key, ok := req.PublicKey.(*rsa.PublicKey); ok && key.N.BitLen() > cryptoutil.MaxRSAKeyBits {
		return nil, ctxerr.Errorf(ctx, "CSR RSA public key size is larger than supported: %d", key.N.BitLen())
	}
	// Go can't verify every signature a CA can, such as Ed448 or RSA-PSS with a salt longer than the hash. Those are left
	// to the CA.
	if err := req.CheckSignature(); err != nil && !errors.Is(err, x509.ErrUnsupportedAlgorithm) {
		return nil, ctxerr.Wrap(ctx, err, "checking CSR signature")
	}
	if err := checkCSRAttributes(req); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "checking CSR attributes")
	}
	if err := checkCSRSubjectAltNames(req); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "checking CSR subject alternative names")
	}

	return req, nil
}

var (
	oidExtensionRequest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 14}
	// Microsoft CAs also take requested extensions, and SANs, from these attributes.
	oidMicrosoftCertExtensions      = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 1, 14}
	oidMicrosoftEnrollmentNameValue = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 13, 2, 1}
	// An EST client can ask the CA for another subject and SAN with this attribute (RFC 7030 section 4.2.1).
	oidCMCChangeSubjectName = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 7, 36}
)

// checkCSRAttributes refuses the attribute data that Go skips and a CA could take certificate contents from. The CA
// receives the CSR as the client signed it, while the identity checks read what Go parsed, and Go skips an attribute it
// can't decode as DER, data after the fields it knows, every value of an extension request but the first, and attributes
// it doesn't know. A CA that reads any of those could issue a certificate for an identity that was never checked. Of the
// attributes Go doesn't know, only the ones that ask for certificate contents are refused. The rest, such as a challenge
// password, must be DER and pass.
func checkCSRAttributes(req *x509.CertificateRequest) error {
	tbs, err := unmarshalExactDER[struct {
		Version    int
		Subject    asn1.RawValue
		PublicKey  asn1.RawValue
		Attributes []asn1.RawValue `asn1:"tag:0"`
	}](req.RawTBSCertificateRequest)
	if err != nil {
		return fmt.Errorf("CSR: %w", err)
	}
	extensionRequests := 0
	for _, raw := range tbs.Attributes {
		attr, err := unmarshalExactDER[struct {
			Type   asn1.ObjectIdentifier
			Values []asn1.RawValue `asn1:"set"`
		}](raw.FullBytes)
		if err != nil {
			return fmt.Errorf("CSR attribute: %w", err)
		}
		for _, value := range attr.Values {
			if err := checkNestedDER(value.FullBytes, 0); err != nil {
				return fmt.Errorf("CSR attribute %s: %w", attr.Type, err)
			}
		}
		switch {
		case attr.Type.Equal(oidExtensionRequest):
			extensionRequests++
			if extensionRequests > 1 || len(attr.Values) != 1 {
				return errors.New("CSR must request its extensions in a single extension request attribute, with a single value")
			}
			// Go ignores data after an extension's fields, and accepts an explicit non-critical flag that DER leaves out.
			if canonical, err := asn1.Marshal(req.Extensions); err != nil || !bytes.Equal(canonical, attr.Values[0].FullBytes) {
				return errors.New("CSR extension request is not DER, or holds data Go doesn't read")
			}
		case attr.Type.Equal(oidMicrosoftCertExtensions), attr.Type.Equal(oidMicrosoftEnrollmentNameValue),
			attr.Type.Equal(oidCMCChangeSubjectName):
			return fmt.Errorf("CSR has an attribute (%s) that can request certificate contents, use the extension request", attr.Type)
		}
	}
	return nil
}

var oidSubjectAltName = asn1.ObjectIdentifier{2, 5, 29, 17}

// checkCSRSubjectAltNames requires each SAN extension to be exact DER, with every name in the form DER gives its
// GeneralName choice. Go skips a name in another form, such as a constructed rfc822Name, that other parsers read, so it
// would reach the CA without the identity checks seeing it.
func checkCSRSubjectAltNames(req *x509.CertificateRequest) error {
	for _, ext := range req.Extensions {
		if !ext.Id.Equal(oidSubjectAltName) {
			continue
		}
		names, err := unmarshalExactDER[[]asn1.RawValue](ext.Value)
		if err != nil {
			return fmt.Errorf("SAN: %w", err)
		}
		if err := checkNestedDER(ext.Value, 0); err != nil {
			return fmt.Errorf("SAN: %w", err)
		}
		for _, name := range names {
			// otherName [0], x400Address [3], directoryName [4] and ediPartyName [5] are constructed, and the other
			// choices, up to registeredID [8], primitive.
			constructed := name.Tag == 0 || name.Tag == 3 || name.Tag == 4 || name.Tag == 5
			if name.Class != asn1.ClassContextSpecific || name.Tag > 8 || name.IsCompound != constructed {
				return fmt.Errorf("SAN: name with class %d and tag %d isn't a GeneralName in DER form", name.Class, name.Tag)
			}
		}
	}
	return nil
}

// maxNestedDERDepth is well above what any CSR attribute value needs, and bounds the recursion.
const maxNestedDERDepth = 32

// checkNestedDER requires every element in der, at any depth, to have a DER tag and length, and the form DER gives its
// type if it is universal. Go checks only the levels it decodes into a type, and attribute values it doesn't know stay raw.
func checkNestedDER(der []byte, depth int) error {
	if depth > maxNestedDERDepth {
		return errors.New("nested too deeply")
	}
	for len(der) > 0 {
		var v asn1.RawValue
		rest, err := asn1.Unmarshal(der, &v)
		if err != nil {
			return fmt.Errorf("not DER: %w", err)
		}
		if v.Class == asn1.ClassUniversal && v.Tag == 0 {
			// End-of-contents only closes an indefinite length, which DER doesn't have.
			return errors.New("not DER: end-of-contents marker")
		}
		if v.Class == asn1.ClassUniversal && v.IsCompound != derConstructedUniversal(v.Tag) {
			return fmt.Errorf("not DER: universal tag %d in the wrong form", v.Tag)
		}
		if v.IsCompound {
			if err := checkNestedDER(v.Bytes, depth+1); err != nil {
				return err
			}
		}
		der = rest
	}
	return nil
}

// derConstructedUniversal reports whether DER encodes the universal type with this tag constructed: SEQUENCE, SET,
// EXTERNAL, EMBEDDED PDV and CHARACTER STRING. Every other universal type is primitive.
func derConstructedUniversal(tag int) bool {
	switch tag {
	case asn1.TagSequence, asn1.TagSet, 8, 11, 29:
		return true
	}
	return false
}

// unmarshalExactDER decodes der as a T, requiring it to be T's DER encoding exactly: nothing after it, nothing T has no
// field for, and nothing encoded another way than DER allows.
func unmarshalExactDER[T any](der []byte) (T, error) {
	var v T
	rest, err := asn1.Unmarshal(der, &v)
	if err != nil {
		return v, fmt.Errorf("not DER: %w", err)
	}
	if len(rest) > 0 {
		return v, errors.New("data after the DER")
	}
	if again, err := asn1.Marshal(v); err != nil || !bytes.Equal(again, der) {
		return v, errors.New("not DER, or holds data Go doesn't read")
	}
	return v, nil
}

// Extract email and UPN fields from the provided CSR. Requires exactly one email and exactly one
// UPN SAN entry, and errors otherwise. More than one of either is rejected rather than picked
// between: every identity check binds to these values and the CSR is forwarded to the CA
// unchanged, so an unchecked second identity would be issued.
func (svc *Service) extractCSRUserInfo(ctx context.Context, req *x509.CertificateRequest) (string, string, error) {
	if len(req.EmailAddresses) < 1 {
		return "", "", ctxerr.New(ctx, "CSR does not contain an email address")
	}
	if len(req.EmailAddresses) > 1 {
		return "", "", ctxerr.Errorf(ctx, "CSR contains %d email addresses, only 1 is supported", len(req.EmailAddresses))
	}

	upn, err := extractCSRUPN(ctx, req)
	if err != nil {
		return "", "", ctxerr.Wrap(ctx, err, "failed to extract UPN from CSR")
	}

	return req.EmailAddresses[0], upn, nil
}

// extractCSROnlyUPN returns the CSR's UPN when the CSR asks for nothing else, the shape Fleet sends
// to Google CAS: DER with a single extension request, whose only extension is a SAN holding one
// strictly encoded UPN.
func extractCSROnlyUPN(ctx context.Context, req *x509.CertificateRequest) (string, error) {
	sanOID := asn1.ObjectIdentifier{2, 5, 29, 17}
	if len(req.Extensions) != 1 || !req.Extensions[0].Id.Equal(sanOID) {
		return "", ctxerr.Errorf(ctx, "CSR must request only a SAN extension, but requests %d extensions", len(req.Extensions))
	}
	if err := checkCSRIsCanonical(req); err != nil {
		return "", ctxerr.Wrap(ctx, err, "CSR must be DER with a single extension request")
	}
	return parseOnlyUPNSAN(ctx, req.Extensions[0].Value)
}

// checkCSRIsCanonical requires the request to be exactly version 0, the subject, the key and one
// extension request holding the extensions, signed, in DER: the only shape sent to Google CAS.
func checkCSRIsCanonical(req *x509.CertificateRequest) error {
	if req.PublicKey == nil {
		return errors.New("CSR's public key algorithm is not supported")
	}
	spki, err := x509.MarshalPKIXPublicKey(req.PublicKey)
	if err != nil || !bytes.Equal(spki, req.RawSubjectPublicKeyInfo) {
		return errors.New("CSR's public key encoding is not canonical")
	}
	var outer struct{ TBS, Algorithm, Signature asn1.RawValue }
	if rest, err := asn1.Unmarshal(req.Raw, &outer); err != nil || len(rest) > 0 {
		return errors.New("CSR is malformed")
	}
	if again, err := asn1.Marshal(outer); err != nil || !bytes.Equal(again, req.Raw) {
		return errors.New("CSR encoding is not canonical")
	}
	extensions, err := asn1.Marshal(req.Extensions)
	if err != nil {
		return err
	}
	attribute, err := asn1.Marshal(struct {
		Type   asn1.ObjectIdentifier
		Values []asn1.RawValue `asn1:"set"`
	}{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 14}, []asn1.RawValue{{FullBytes: extensions}}})
	if err != nil {
		return err
	}
	tbs, err := asn1.Marshal(struct {
		Version    int
		Subject    asn1.RawValue
		PublicKey  asn1.RawValue
		Attributes []asn1.RawValue `asn1:"tag:0"`
	}{0, asn1.RawValue{FullBytes: req.RawSubject}, asn1.RawValue{FullBytes: req.RawSubjectPublicKeyInfo}, []asn1.RawValue{{FullBytes: attribute}}})
	if err != nil {
		return err
	}
	if !bytes.Equal(tbs, req.RawTBSCertificateRequest) {
		return errors.New("CSR encoding is not canonical")
	}
	return nil
}

// parseOnlyUPNSAN returns the UPN from a SAN extension value whose only entry is a UPN otherName:
// SEQUENCE { type-id OID, value [0] EXPLICIT UTF8String }, with nothing else at any level.
func parseOnlyUPNSAN(ctx context.Context, value []byte) (string, error) {
	upnOID := asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 20, 2, 3}
	var sans []asn1.RawValue
	if rest, err := asn1.Unmarshal(value, &sans); err != nil || len(rest) > 0 {
		return "", ctxerr.New(ctx, "malformed SAN extension")
	}
	if len(sans) != 1 {
		return "", ctxerr.Errorf(ctx, "SAN must have exactly one entry, a UPN, but has %d", len(sans))
	}
	if sans[0].Class != asn1.ClassContextSpecific || sans[0].Tag != 0 || !sans[0].IsCompound {
		return "", ctxerr.Errorf(ctx, "only SAN entry must be a UPN, not a tag %d entry", sans[0].Tag)
	}
	var oid asn1.ObjectIdentifier
	rest, err := asn1.Unmarshal(sans[0].Bytes, &oid)
	if err != nil || !oid.Equal(upnOID) {
		return "", ctxerr.New(ctx, "only SAN entry must be a UPN, not another otherName")
	}
	var explicit asn1.RawValue
	if rest, err = asn1.Unmarshal(rest, &explicit); err != nil || len(rest) > 0 ||
		explicit.Class != asn1.ClassContextSpecific || explicit.Tag != 0 || !explicit.IsCompound {
		return "", ctxerr.New(ctx, "malformed UPN")
	}
	var upnValue asn1.RawValue
	if rest, err = asn1.Unmarshal(explicit.Bytes, &upnValue); err != nil || len(rest) > 0 ||
		upnValue.Class != asn1.ClassUniversal || upnValue.Tag != asn1.TagUTF8String || upnValue.IsCompound {
		return "", ctxerr.New(ctx, "UPN must be a single UTF8String")
	}
	upn := string(upnValue.Bytes)
	if upn == "" || !utf8.ValidString(upn) || strings.ContainsFunc(upn, unicode.IsControl) {
		return "", ctxerr.New(ctx, "UPN is empty, not valid UTF-8, or has control characters")
	}
	return upn, nil
}

// checkCSROnlyUPNSubject allows the request script's subject: empty, or a single UTF8String or
// PrintableString common name of the UPN, optionally after a prefix of letters, digits, spaces, dots,
// underscores or hyphens and a colon.
func checkCSROnlyUPNSubject(ctx context.Context, req *x509.CertificateRequest, upn string) error {
	var rdns []asn1.RawValue
	if rest, err := asn1.Unmarshal(req.RawSubject, &rdns); err != nil || len(rest) > 0 {
		return ctxerr.New(ctx, "CSR's subject is malformed")
	}
	if len(rdns) == 0 {
		return nil
	}
	var names []asn1.RawValue
	if len(rdns) != 1 {
		return ctxerr.New(ctx, "CSR's subject must be empty or a single common name")
	}
	if rest, err := asn1.UnmarshalWithParams(rdns[0].FullBytes, &names, "set"); err != nil || len(rest) > 0 || len(names) != 1 {
		return ctxerr.New(ctx, "CSR's subject must be empty or a single common name")
	}
	var name struct {
		Type  asn1.ObjectIdentifier
		Value asn1.RawValue
	}
	if rest, err := asn1.Unmarshal(names[0].FullBytes, &name); err != nil || len(rest) > 0 {
		return ctxerr.New(ctx, "CSR's common name is malformed")
	}
	if again, err := asn1.Marshal(name); err != nil || !bytes.Equal(again, names[0].FullBytes) {
		return ctxerr.New(ctx, "CSR's common name encoding is not canonical")
	}
	cn := string(name.Value.Bytes)
	switch {
	case !name.Type.Equal(asn1.ObjectIdentifier{2, 5, 4, 3}) || name.Value.Class != asn1.ClassUniversal || name.Value.IsCompound:
		return ctxerr.New(ctx, "CSR's subject must be empty or a single common name")
	case name.Value.Tag == asn1.TagUTF8String && utf8.ValidString(cn):
	case name.Value.Tag == asn1.TagPrintableString && strings.Trim(cn, printableStringChars) == "":
	default:
		return ctxerr.New(ctx, "CSR's common name must be a valid UTF8String or PrintableString")
	}
	if equalFoldASCII(cn, upn) {
		return nil
	}
	if prefix, rest, found := strings.Cut(cn, ":"); found && prefix != "" && strings.Trim(prefix, subjectPrefixChars) == "" && equalFoldASCII(rest, upn) {
		return nil
	}
	return ctxerr.New(ctx, "CSR's common name must be the UPN, optionally after a prefix and a colon")
}

const (
	subjectPrefixChars   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ._-"
	printableStringChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 '()+,-./:=?"
)

// equalFoldASCII compares case-insensitively, folding ASCII letters only.
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// The go standard library does not provide a way to extract the UPN from a CSR, so we must do it
// manually by first finding the SAN extension then looking in othernames for the UPN and parsing it.
// Every othername is scanned so a second UPN is detected rather than silently left in the CSR.
func extractCSRUPN(ctx context.Context, csr *x509.CertificateRequest) (string, error) {
	sanOID := asn1.ObjectIdentifier{2, 5, 29, 17}
	upnOID := asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 20, 2, 3}
	var upns []string
	for _, ext := range csr.Extensions {
		if ext.Id.Equal(sanOID) {
			nameValues := []asn1.RawValue{}
			if _, err := asn1.Unmarshal(ext.Value, &nameValues); err != nil {
				return "", fmt.Errorf("failed to unmarshal SAN extension: %w", err)
			}
			for _, names := range nameValues {
				// We are looking for the othernames(tag 0) in the SAN extension
				if names.Tag == 0 {
					var oid asn1.ObjectIdentifier
					var rawValue asn1.RawValue
					var err error
					remainingBytes := names.Bytes
					// This will be a sequence of OID-value pairs that we must parse
					for len(remainingBytes) > 0 {
						remainingBytes, err = asn1.Unmarshal(remainingBytes, &oid)
						if err != nil {
							return "", fmt.Errorf("failed to unmarshal othername OID: %w", err)
						}
						// I am not sure what this would indicate. Perhaps a malformed CSR?
						if len(remainingBytes) == 0 {
							return "", fmt.Errorf("unexpected end of input bytes after unmarshalling othername OID %s but before unmarshaling value", oid.String())
						}
						remainingBytes, err = asn1.Unmarshal(remainingBytes, &rawValue)
						if err != nil {
							return "", fmt.Errorf("failed to unmarshal othername value: %w", err)
						}
						if oid.Equal(upnOID) {
							// Unmarshal the raw value into a string
							var upn asn1.RawValue
							if _, err := asn1.Unmarshal(rawValue.Bytes, &upn); err != nil {
								return "", fmt.Errorf("failed to unmarshal UPN value: %w", err)
							}
							upns = append(upns, string(upn.Bytes))
						}
					}
				}
			}
		}
	}
	switch {
	case len(upns) == 0:
		return "", ctxerr.New(ctx, "CSR does not contain a UPN")
	case len(upns) > 1:
		return "", ctxerr.Errorf(ctx, "CSR contains %d UPNs, only 1 is supported", len(upns))
	case upns[0] == "":
		return "", ctxerr.New(ctx, "CSR contains an empty UPN")
	}
	return upns[0], nil
}
