package fleet

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/fleetdm/fleet/v4/server/ptr"
)

// TODO HCA these types can/should be removed once appconfig CA support is removed
type CAConfigAssetType string

const (
	CAConfigNDES            CAConfigAssetType = "ndes"
	CAConfigDigiCert        CAConfigAssetType = "digicert"
	CAConfigCustomSCEPProxy CAConfigAssetType = "custom_scep_proxy"
	CAConfigSmallstep       CAConfigAssetType = "smallstep"
	CAConfigEJBCA           CAConfigAssetType = "ejbca"
	// CAConfigConditionalAccess marks certificates issued by Fleet's own conditional access SCEP server. It is a
	// managed certificate type only, never a certificate authority admins configure.
	CAConfigConditionalAccess CAConfigAssetType = "conditional_access"
)

// ListCATypesWithRenewalSupport returns the CA types that support renewal by Fleet
func ListCATypesWithRenewalSupport() []CAConfigAssetType {
	return []CAConfigAssetType{CAConfigDigiCert, CAConfigCustomSCEPProxy, CAConfigNDES, CAConfigSmallstep, CAConfigEJBCA, CAConfigConditionalAccess}
}

// ListCATypesWithRenewalIDSupport returns the CA types that support renewal IDs within the profile. Digicert
// is not included as renewal does not need special support within the profile
func ListCATypesWithRenewalIDSupport() []CAConfigAssetType {
	return []CAConfigAssetType{CAConfigCustomSCEPProxy, CAConfigNDES, CAConfigSmallstep, CAConfigConditionalAccess}
}

// SupportsRenewalID returns whether the CA type supports renewal IDs.
func (t CAConfigAssetType) SupportsRenewalID() bool {
	return slices.Contains(ListCATypesWithRenewalIDSupport(), t)
}

// Scan implements sql.Scanner so that a NULL value in the
// host_mdm_managed_certificates.type column (allowed for ingestion-created
// rows from non-proxied flows) scans into the zero value rather than
// producing "converting NULL to string is unsupported". Empty string is the
// canonical "type unknown" sentinel — the matcher's SupportsRenewalID guard
// and the renewal cron's null-safe equal both honor it.
func (t *CAConfigAssetType) Scan(value any) error {
	if value == nil {
		*t = ""
		return nil
	}
	raw, ok := value.([]byte)
	if !ok {
		return fmt.Errorf("unexpected type for CAConfigAssetType: %T", value)
	}
	*t = CAConfigAssetType(raw)
	return nil
}

type CAType string

const (
	CATypeNDESSCEPProxy   CAType = "ndes_scep_proxy"
	CATypeDigiCert        CAType = "digicert"
	CATypeCustomSCEPProxy CAType = "custom_scep_proxy"
	CATypeHydrant         CAType = "hydrant"
	CATypeCustomESTProxy  CAType = "custom_est_proxy" // Enrollment over Secure Transport
	CATypeSmallstep       CAType = "smallstep"
	CATypeEJBCA           CAType = "ejbca"
	CATypeGoogleCAS       CAType = "google_cas" // Google Cloud Certificate Authority Service
)

// IssuedCertificate is a certificate a CA issued for a host, with the key Fleet generated for it, in a PKCS#12 bundle that Password opens.
type IssuedCertificate struct {
	PfxData        []byte
	Password       string
	NotValidBefore time.Time
	NotValidAfter  time.Time
	SerialNumber   string
}

type CertificateAuthoritySummary struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`

	// MTLSCertExpiresAt is when the client certificate of an EJBCA CA expires, so the list shows it without a request per CA. The datastore
	// derives it from MTLSCertPEM, which is not serialized.
	MTLSCertExpiresAt *time.Time `json:"mtls_cert_expires_at,omitempty" db:"-"`
	MTLSCertPEM       *string    `json:"-" db:"mtls_cert_pem"`
}

type CertificateAuthority struct {
	ID   uint   `json:"id" db:"id"`
	Type string `json:"type" db:"type"`

	// common
	Name *string `json:"name" db:"name"`
	URL  *string `json:"url" db:"url"`

	// Digicert
	APIToken                      *string   `json:"api_token,omitempty" db:"-"`
	ProfileID                     *string   `json:"profile_id,omitempty" db:"profile_id"`
	CertificateCommonName         *string   `json:"certificate_common_name,omitempty" db:"certificate_common_name"`
	CertificateUserPrincipalNames *[]string `json:"certificate_user_principal_names,omitempty" db:"-"`
	CertificateSeatID             *string   `json:"certificate_seat_id,omitempty" db:"certificate_seat_id"`

	// NDES SCEP Proxy
	AdminURL *string `json:"admin_url,omitempty" db:"admin_url"`

	// Smallstep
	ChallengeURL *string `json:"challenge_url,omitempty" db:"challenge_url"`

	// Username is stored by Smallstep, NDES, and EST CA types
	Username *string `json:"username,omitempty" db:"username"`
	// Password is stored by Smallstep, NDES, and EST CA types
	Password *string `json:"password,omitempty" db:"-"`

	// Custom SCEP Proxy
	Challenge *string `json:"challenge,omitempty" db:"-"`

	// Hydrant
	ClientID     *string `json:"client_id,omitempty" db:"client_id"`
	ClientSecret *string `json:"client_secret,omitempty" db:"-"`

	// EJBCA. The mTLS cert and key are never serialized and the key is encrypted at rest. The CSR common name and UPNs use the DigiCert
	// fields. The username template is optional and defaults to the common name template.
	MTLSCertPEM                 *string    `json:"-" db:"mtls_cert_pem"`
	MTLSKeyPEM                  *string    `json:"-" db:"-"`
	TrustCABundlePEM            *string    `json:"trust_ca_bundle,omitempty" db:"trust_ca_bundle_pem"`
	EJBCACAName                 *string    `json:"certificate_authority_name,omitempty" db:"ejbca_ca_name"`
	EJBCACertificateProfileName *string    `json:"certificate_profile_name,omitempty" db:"ejbca_certificate_profile_name"`
	EJBCAEndEntityProfileName   *string    `json:"end_entity_profile_name,omitempty" db:"ejbca_end_entity_profile_name"`
	EJBCAUsernameTemplate       *string    `json:"username_template,omitempty" db:"ejbca_username_template"`
	MTLSCertExpiresAt           *time.Time `json:"mtls_cert_expires_at,omitempty" db:"-"` // derived from MTLSCertPEM on read

	// Google CAS. The CA pool is identified by project, location and pool name; the service account key is encrypted at rest.
	GoogleCASProject    *string `json:"project,omitempty" db:"google_cas_project"`
	GoogleCASLocation   *string `json:"location,omitempty" db:"google_cas_location"`
	GoogleCASCAPool     *string `json:"ca_pool,omitempty" db:"google_cas_ca_pool"`
	GoogleCASAPIKeyJSON *string `json:"api_key_json,omitempty" db:"-"`

	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
}

func (c *CertificateAuthority) AuthzType() string {
	return "certificate_authority"
}

// EffectiveEJBCAUsernameTemplate returns the template for the EJBCA username, which defaults to the common name template when unset.
func (c *CertificateAuthority) EffectiveEJBCAUsernameTemplate() string {
	if c.EJBCAUsernameTemplate != nil && *c.EJBCAUsernameTemplate != "" {
		return *c.EJBCAUsernameTemplate
	}
	if c.CertificateCommonName != nil {
		return *c.CertificateCommonName
	}
	return ""
}

// EJBCA returns the settings of an EJBCA CA, with the empty value for what isn't set.
func (c *CertificateAuthority) EJBCA() EJBCA {
	ejbca := EJBCA{
		ID:                       c.ID,
		Name:                     ptr.ValOrZero(c.Name),
		URL:                      ptr.ValOrZero(c.URL),
		MTLSCertPEM:              ptr.ValOrZero(c.MTLSCertPEM),
		MTLSKeyPEM:               ptr.ValOrZero(c.MTLSKeyPEM),
		TrustCABundlePEM:         ptr.ValOrZero(c.TrustCABundlePEM),
		CertificateAuthorityName: ptr.ValOrZero(c.EJBCACAName),
		CertificateProfileName:   ptr.ValOrZero(c.EJBCACertificateProfileName),
		EndEntityProfileName:     ptr.ValOrZero(c.EJBCAEndEntityProfileName),
		CertificateCommonName:    ptr.ValOrZero(c.CertificateCommonName),
		UsernameTemplate:         ptr.ValOrZero(c.EJBCAUsernameTemplate),
	}
	if c.CertificateUserPrincipalNames != nil {
		ejbca.CertificateUserPrincipalNames = *c.CertificateUserPrincipalNames
	}
	return ejbca
}

// CertificateAuthority returns the stored form of the EJBCA CA. The required fields are always set, and the empty optional username
// template, trust bundle, and UPN list are stored as NULL.
func (e *EJBCA) CertificateAuthority() *CertificateAuthority {
	ca := &CertificateAuthority{
		ID:                          e.ID,
		Type:                        string(CATypeEJBCA),
		Name:                        &e.Name,
		URL:                         &e.URL,
		MTLSCertPEM:                 &e.MTLSCertPEM,
		MTLSKeyPEM:                  &e.MTLSKeyPEM,
		EJBCACAName:                 &e.CertificateAuthorityName,
		EJBCACertificateProfileName: &e.CertificateProfileName,
		EJBCAEndEntityProfileName:   &e.EndEntityProfileName,
		CertificateCommonName:       &e.CertificateCommonName,
	}
	if e.TrustCABundlePEM != "" {
		ca.TrustCABundlePEM = &e.TrustCABundlePEM
	}
	if e.UsernameTemplate != "" {
		ca.EJBCAUsernameTemplate = &e.UsernameTemplate
	}
	if len(e.CertificateUserPrincipalNames) > 0 {
		ca.CertificateUserPrincipalNames = &e.CertificateUserPrincipalNames
	}
	return ca
}

// ESTProxyCA returns the EST connection settings of a Hydrant or custom EST CA, which store
// their credentials in different fields.
func (c *CertificateAuthority) ESTProxyCA() (ESTProxyCA, error) {
	var username, password *string
	switch CAType(c.Type) {
	case CATypeHydrant:
		if c.ClientID == nil {
			return ESTProxyCA{}, errors.New("Certificate authority does not have a client ID configured.")
		}
		if c.ClientSecret == nil {
			return ESTProxyCA{}, errors.New("Certificate authority does not have a client secret configured.")
		}
		username, password = c.ClientID, c.ClientSecret
	case CATypeCustomESTProxy:
		if c.Username == nil {
			return ESTProxyCA{}, errors.New("Certificate authority does not have a username configured.")
		}
		if c.Password == nil {
			return ESTProxyCA{}, errors.New("Certificate authority does not have a password configured.")
		}
		username, password = c.Username, c.Password
	default:
		return ESTProxyCA{}, fmt.Errorf("Certificate authority of type %s is not an EST certificate authority.", c.Type)
	}
	if c.URL == nil {
		return ESTProxyCA{}, errors.New("Certificate authority does not have a URL configured.")
	}
	var name string
	if c.Name != nil {
		name = *c.Name
	}
	return ESTProxyCA{
		ID:       c.ID,
		Name:     name,
		URL:      *c.URL,
		Username: *username,
		Password: *password,
	}, nil
}

// GoogleCASCA returns the Google CAS settings of a Google CAS CA, which needs all of them to issue a certificate.
func (c *CertificateAuthority) GoogleCASCA() (GoogleCASCA, error) {
	if CAType(c.Type) != CATypeGoogleCAS {
		return GoogleCASCA{}, fmt.Errorf("Certificate authority of type %s is not a Google CAS certificate authority.", c.Type)
	}
	for _, field := range []struct {
		value *string
		label string
	}{
		{c.GoogleCASProject, "Google Cloud project ID"},
		{c.GoogleCASLocation, "location"},
		{c.GoogleCASCAPool, "CA pool"},
		{c.GoogleCASAPIKeyJSON, "service account key"},
	} {
		if field.value == nil || *field.value == "" {
			return GoogleCASCA{}, fmt.Errorf("Certificate authority does not have a %s configured.", field.label)
		}
	}
	return GoogleCASCA{
		ID:         c.ID,
		Name:       ptr.ValOrZero(c.Name),
		Project:    *c.GoogleCASProject,
		Location:   *c.GoogleCASLocation,
		CAPool:     *c.GoogleCASCAPool,
		APIKeyJSON: GoogleCASKeyJSON(*c.GoogleCASAPIKeyJSON),
	}, nil
}

type CertificateAuthorityPayload struct {
	DigiCert        *DigiCertCA           `json:"digicert,omitempty"`
	NDESSCEPProxy   *NDESSCEPProxyCA      `json:"ndes_scep_proxy,omitempty"`
	CustomSCEPProxy *CustomSCEPProxyCA    `json:"custom_scep_proxy,omitempty"`
	Hydrant         *HydrantCA            `json:"hydrant,omitempty"`
	CustomESTProxy  *ESTProxyCA           `json:"custom_est_proxy,omitempty"`
	Smallstep       *SmallstepSCEPProxyCA `json:"smallstep,omitempty"`
	EJBCA           *EJBCA                `json:"ejbca,omitempty"`
	GoogleCAS       *GoogleCASCA          `json:"google_cas,omitempty"`
}

// If you update this struct, make sure to adjust the Equals and NeedToVerify methods below
type DigiCertCA struct {
	ID                            uint     `json:"-"`
	Name                          string   `json:"name"`
	URL                           string   `json:"url"`
	APIToken                      string   `json:"api_token"`
	ProfileID                     string   `json:"profile_id"`
	CertificateCommonName         string   `json:"certificate_common_name"`
	CertificateUserPrincipalNames []string `json:"certificate_user_principal_names"`
	CertificateSeatID             string   `json:"certificate_seat_id"`
}

// Equals checks if two DigiCertCA instances are equal, including sensitive fields (e.g., APIToken)
func (d *DigiCertCA) Equals(other *DigiCertCA) bool {
	return d.Name == other.Name &&
		d.URL == other.URL &&
		d.APIToken == other.APIToken &&
		d.ProfileID == other.ProfileID &&
		d.CertificateCommonName == other.CertificateCommonName &&
		slices.Equal(d.CertificateUserPrincipalNames, other.CertificateUserPrincipalNames) &&
		d.CertificateSeatID == other.CertificateSeatID
}

func (d *DigiCertCA) Preprocess() {
	d.Name = Preprocess(d.Name)
	d.URL = Preprocess(d.URL)
	d.ProfileID = Preprocess(d.ProfileID)
}

// Enrollment over Secure Transport Certificate Authority
type ESTProxyCA struct {
	ID       uint   `json:"-"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Equals checks if two ESTProxyCA instances are equal, including the password
func (h *ESTProxyCA) Equals(other *ESTProxyCA) bool {
	return h.Name == other.Name &&
		h.URL == other.URL &&
		h.Username == other.Username &&
		h.Password == other.Password
}

func (h *ESTProxyCA) NeedToVerify(other *ESTProxyCA) bool {
	return h.Name != other.Name ||
		h.URL != other.URL ||
		h.Username != other.Username ||
		!(h.Password == "" || h.Password == MaskedPassword || h.Password == other.Password)
}

func (h *ESTProxyCA) Preprocess() {
	h.Name = Preprocess(h.Name)
	h.URL = Preprocess(h.URL)
}

type HydrantCA struct {
	ID           uint   `json:"-"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	ClientID     string `json:"client_id,omitempty" db:"client_id"`
	ClientSecret string `json:"client_secret,omitempty" db:"-"`
}

// Equals checks if two HydrantCA instances are equal, including the client secret
func (h *HydrantCA) Equals(other *HydrantCA) bool {
	return h.Name == other.Name &&
		h.URL == other.URL &&
		h.ClientID == other.ClientID &&
		h.ClientSecret == other.ClientSecret
}

func (h *HydrantCA) NeedToVerify(other *HydrantCA) bool {
	return h.Name != other.Name ||
		h.URL != other.URL ||
		h.ClientID != other.ClientID ||
		!(h.ClientSecret == "" || h.ClientSecret == MaskedPassword || h.ClientSecret == other.ClientSecret)
}

func (h *HydrantCA) Preprocess() {
	h.Name = Preprocess(h.Name)
	h.URL = Preprocess(h.URL)
}

// NDESSCEPProxyCA configures SCEP proxy for NDES SCEP server. Premium feature.
type NDESSCEPProxyCA struct {
	ID       uint   `json:"-"`
	URL      string `json:"url"`
	AdminURL string `json:"admin_url"`
	Username string `json:"username"`
	Password string `json:"password"` // not stored here -- encrypted in DB
}

func (n *NDESSCEPProxyCA) Preprocess() {
	n.URL = Preprocess(n.URL)
	n.AdminURL = Preprocess(n.AdminURL)
	n.Username = Preprocess(n.Username)
}

type SCEPConfigService interface {
	ValidateNDESSCEPAdminURL(ctx context.Context, proxy NDESSCEPProxyCA) error
	GetNDESSCEPChallenge(ctx context.Context, proxy NDESSCEPProxyCA) (string, error)
	ValidateSCEPURL(ctx context.Context, url string) error
	ValidateSmallstepChallengeURL(ctx context.Context, ca SmallstepSCEPProxyCA) error
	GetSmallstepSCEPChallenge(ctx context.Context, ca SmallstepSCEPProxyCA) (string, error)
}

// SCEPEnrollmentClient enrolls caller-supplied CSRs with an external SCEP CA on the caller's
// behalf.
type SCEPEnrollmentClient interface {
	// GetCertificate enrolls csr, which must already carry any challenge the CA requires, against
	// the SCEP server at url and returns the issued certificate. A failure expected to clear on its
	// own is a CertificateAuthorityTransientError.
	GetCertificate(ctx context.Context, url string, csr *x509.CertificateRequest) (*x509.Certificate, error)
}

type CustomSCEPProxyCA struct {
	ID        uint   `json:"-"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Challenge string `json:"challenge"`
}

// Equals checks if two CustomSCEPProxyCA instances are equal, including the challenge
func (s *CustomSCEPProxyCA) Equals(other *CustomSCEPProxyCA) bool {
	return s.Name == other.Name &&
		s.URL == other.URL &&
		s.Challenge == other.Challenge
}

func (s *CustomSCEPProxyCA) Preprocess() {
	s.Name = Preprocess(s.Name)
	s.URL = Preprocess(s.URL)
}

type CertificateAuthorityUpdatePayload struct {
	*DigiCertCAUpdatePayload           `json:"digicert,omitempty"`
	*NDESSCEPProxyCAUpdatePayload      `json:"ndes_scep_proxy,omitempty"`
	*CustomSCEPProxyCAUpdatePayload    `json:"custom_scep_proxy,omitempty"`
	*HydrantCAUpdatePayload            `json:"hydrant,omitempty"`
	*CustomESTCAUpdatePayload          `json:"custom_est_proxy,omitempty"`
	*SmallstepSCEPProxyCAUpdatePayload `json:"smallstep,omitempty"`
	*EJBCAUpdatePayload                `json:"ejbca,omitempty"`
	*GoogleCASCAUpdatePayload          `json:"google_cas,omitempty"`
}

// ValidatePayload checks that only one CA type is specified in the update payload and that the private key is provided.
func (p *CertificateAuthorityUpdatePayload) ValidatePayload(privateKey string, errPrefix string) error {
	caInPayload := 0
	if p.DigiCertCAUpdatePayload != nil {
		caInPayload++
	}
	if p.HydrantCAUpdatePayload != nil {
		caInPayload++
	}
	if p.CustomESTCAUpdatePayload != nil {
		caInPayload++
	}
	if p.NDESSCEPProxyCAUpdatePayload != nil {
		caInPayload++
	}
	if p.CustomSCEPProxyCAUpdatePayload != nil {
		caInPayload++
	}
	if p.SmallstepSCEPProxyCAUpdatePayload != nil {
		caInPayload++
	}
	if p.EJBCAUpdatePayload != nil {
		caInPayload++
	}
	if p.GoogleCASCAUpdatePayload != nil {
		caInPayload++
	}
	if caInPayload == 0 {
		return &BadRequestError{Message: fmt.Sprintf("%sA certificate authority must be specified", errPrefix)}
	}
	if caInPayload > 1 {
		return &BadRequestError{Message: fmt.Sprintf("%sOnly one certificate authority can be edited at a time", errPrefix)}
	}

	if len(privateKey) == 0 {
		return &BadRequestError{Message: fmt.Sprintf("%sPrivate key must be configured. Learn more: https://fleetdm.com/learn-more-about/fleet-server-private-key", errPrefix)}
	}
	return nil
}

type DigiCertCAUpdatePayload struct {
	Name                          *string   `json:"name"`
	URL                           *string   `json:"url"`
	APIToken                      *string   `json:"api_token"`
	ProfileID                     *string   `json:"profile_id"`
	CertificateCommonName         *string   `json:"certificate_common_name"`
	CertificateUserPrincipalNames *[]string `json:"certificate_user_principal_names"`
	CertificateSeatID             *string   `json:"certificate_seat_id"`
}

// IsEmpty checks if the struct only has all empty values
func (dcp DigiCertCAUpdatePayload) IsEmpty() bool {
	return dcp.Name == nil && dcp.URL == nil && dcp.APIToken == nil &&
		dcp.ProfileID == nil && dcp.CertificateCommonName == nil &&
		dcp.CertificateUserPrincipalNames == nil && dcp.CertificateSeatID == nil
}

// ValidateRelatedFields verifies that fields that are related to each other are set correctly.
// For example if the URL is provided then the API token must also be provided.
func (dcp *DigiCertCAUpdatePayload) ValidateRelatedFields(errPrefix string, certName string) error {
	// TODO: add cert name
	if (dcp.URL != nil || dcp.ProfileID != nil) && dcp.APIToken == nil {
		return &BadRequestError{Message: fmt.Sprintf(`%s"api_token" must be set when modifying "url", or "profile_id" of an existing certificate authority: %s`, errPrefix, certName)}
	}
	return nil
}

func (dcp *DigiCertCAUpdatePayload) Preprocess() {
	if dcp.Name != nil {
		*dcp.Name = Preprocess(*dcp.Name)
	}
	if dcp.URL != nil {
		*dcp.URL = Preprocess(*dcp.URL)
	}
	if dcp.ProfileID != nil {
		*dcp.ProfileID = Preprocess(*dcp.ProfileID)
	}
}

type NDESSCEPProxyCAUpdatePayload struct {
	URL      *string `json:"url"`
	AdminURL *string `json:"admin_url"`
	Username *string `json:"username"`
	Password *string `json:"password"`
}

// IsEmpty checks if the struct only has all empty values
func (ndesp *NDESSCEPProxyCAUpdatePayload) IsEmpty() bool {
	return ndesp.URL == nil && ndesp.AdminURL == nil && ndesp.Username == nil && ndesp.Password == nil
}

// ValidateRelatedFields verifies that fields that are related to each other are set correctly.
// For example if the Admin URL is provided then the Password must also be provided.
func (ndesp *NDESSCEPProxyCAUpdatePayload) ValidateRelatedFields(errPrefix string, certName string) error {
	// TODO: add cert name
	if (ndesp.URL != nil || ndesp.AdminURL != nil || ndesp.Username != nil) && ndesp.Password == nil {
		return &BadRequestError{Message: fmt.Sprintf(`%s"password" must be set when modifying an existing certificate authority: %s`, errPrefix, certName)}
	}
	return nil
}

func (ndesp *NDESSCEPProxyCAUpdatePayload) Preprocess() {
	if ndesp.URL != nil {
		*ndesp.URL = Preprocess(*ndesp.URL)
	}
	if ndesp.AdminURL != nil {
		*ndesp.AdminURL = Preprocess(*ndesp.AdminURL)
	}
	if ndesp.Username != nil {
		*ndesp.Username = Preprocess(*ndesp.Username)
	}
}

type CustomSCEPProxyCAUpdatePayload struct {
	Name      *string `json:"name"`
	URL       *string `json:"url"`
	Challenge *string `json:"challenge"`
}

// IsEmpty checks if the struct only has all empty values
func (cscepp CustomSCEPProxyCAUpdatePayload) IsEmpty() bool {
	return cscepp.Name == nil && cscepp.URL == nil && cscepp.Challenge == nil
}

// ValidateRelatedFields verifies that fields that are related to each other are set correctly.
// For example if the Name is provided then the Challenge must also be provided.
func (cscepp *CustomSCEPProxyCAUpdatePayload) ValidateRelatedFields(errPrefix string, certName string) error {
	// TODO: add cert name
	if cscepp.URL != nil && cscepp.Challenge == nil {
		return &BadRequestError{Message: fmt.Sprintf(`%s"challenge" must be set when modifying "url" of an existing certificate authority: %s`, errPrefix, certName)}
	}
	return nil
}

func (cscepp *CustomSCEPProxyCAUpdatePayload) Preprocess() {
	if cscepp.Name != nil {
		*cscepp.Name = Preprocess(*cscepp.Name)
	}
	if cscepp.URL != nil {
		*cscepp.URL = Preprocess(*cscepp.URL)
	}
}

type HydrantCAUpdatePayload struct {
	Name         *string `json:"name"`
	URL          *string `json:"url"`
	ClientID     *string `json:"client_id"`
	ClientSecret *string `json:"client_secret"`
}

// IsEmpty checks if the struct only has all empty values
func (hp HydrantCAUpdatePayload) IsEmpty() bool {
	return hp.Name == nil && hp.URL == nil && hp.ClientID == nil && hp.ClientSecret == nil
}

// ValidateRelatedFields verifies that fields that are related to each other are set correctly.
// For example if the Name is provided then the Client ID and Client Secret must also be provided
func (hp *HydrantCAUpdatePayload) ValidateRelatedFields(errPrefix string, certName string) error {
	if hp.URL != nil && (hp.ClientID == nil || hp.ClientSecret == nil) {
		return &BadRequestError{Message: fmt.Sprintf(`%s"client_secret" must be set when modifying "url" of an existing certificate authority: %s.`, errPrefix, certName)}
	}
	return nil
}

func (hp *HydrantCAUpdatePayload) Preprocess() {
	if hp.Name != nil {
		*hp.Name = Preprocess(*hp.Name)
	}
	if hp.URL != nil {
		*hp.URL = Preprocess(*hp.URL)
	}
}

type CustomESTCAUpdatePayload struct {
	Name     *string `json:"name"`
	URL      *string `json:"url"`
	Username *string `json:"username"`
	Password *string `json:"password"`
}

// IsEmpty checks if the struct only has all empty values
func (ep CustomESTCAUpdatePayload) IsEmpty() bool {
	return ep.Name == nil && ep.URL == nil && ep.Username == nil && ep.Password == nil
}

// ValidateRelatedFields verifies that fields that are related to each other are set correctly.
// For example if the Name is provided then the Username and Password must also be provided
func (ep *CustomESTCAUpdatePayload) ValidateRelatedFields(errPrefix string, certName string) error {
	if ep.URL != nil && (ep.Username == nil || ep.Password == nil) {
		return &BadRequestError{Message: fmt.Sprintf(`%s"password" must be set when modifying "url" of an existing certificate authority: %s.`, errPrefix, certName)}
	}
	return nil
}

func (ep *CustomESTCAUpdatePayload) Preprocess() {
	if ep.Name != nil {
		*ep.Name = Preprocess(*ep.Name)
	}
	if ep.URL != nil {
		*ep.URL = Preprocess(*ep.URL)
	}
}

type SmallstepSCEPProxyCAUpdatePayload struct {
	Name         *string `json:"name"`
	URL          *string `json:"url"`
	ChallengeURL *string `json:"challenge_url"`
	Username     *string `json:"username"`
	Password     *string `json:"password"`
}

// IsEmpty checks if the struct only has all empty values
func (sscepp SmallstepSCEPProxyCAUpdatePayload) IsEmpty() bool {
	return sscepp.Name == nil && sscepp.URL == nil && sscepp.ChallengeURL == nil && sscepp.Username == nil && sscepp.Password == nil
}

// ValidateRelatedFields verifies that fields that are related to each other are set correctly.
// For example if the Name is provided then the Challenge URL, Username and Password must also be provided
func (sscepp *SmallstepSCEPProxyCAUpdatePayload) ValidateRelatedFields(errPrefix string, certName string) error {
	if (sscepp.URL != nil || sscepp.ChallengeURL != nil || sscepp.Username != nil) && sscepp.Password == nil {
		return &BadRequestError{Message: fmt.Sprintf(`%s"password" must be set when modifying "url", "challenge_url", or "username" of an existing certificate authority: %s`, errPrefix, certName)}
	}

	return nil
}

func (sscepp *SmallstepSCEPProxyCAUpdatePayload) Preprocess() {
	if sscepp.Name != nil {
		*sscepp.Name = Preprocess(*sscepp.Name)
	}
	if sscepp.URL != nil {
		*sscepp.URL = Preprocess(*sscepp.URL)
	}
	if sscepp.ChallengeURL != nil {
		*sscepp.ChallengeURL = Preprocess(*sscepp.ChallengeURL)
	}
	if sscepp.Username != nil {
		*sscepp.Username = Preprocess(*sscepp.Username)
	}
}

type RequestCertificatePayload struct {
	ID                   uint    `url:"id"`                      // ID Of the CA the cert is to be requested from.
	CSR                  string  `json:"csr"`                    // PEM-encoded CSR
	IDPOauthURL          *string `json:"idp_oauth_url"`          // OAuth introspection URL for validating IDP Authentication
	IDPToken             *string `json:"idp_token"`              // Token for IDP Authentication
	IDPClientID          *string `json:"idp_client_id"`          // Client ID for IDP Authentication
	ReturnPEMCertificate bool    `json:"return_pem_certificate"` // If true, the issued certificate is returned as a PEM-encoded CERTIFICATE block; if false or omitted, a PEM-encoded PKCS7 block is returned.
}

func (c *RequestCertificatePayload) AuthzType() string {
	return "certificate_request"
}

// IdPCredentialsProvided reports whether the request carries IdP credentials. The three must be
// supplied together or not at all: a partial set would clear the allowlist on the fields it does
// carry and then skip introspection entirely, because that only runs once all three are present.
func (c RequestCertificatePayload) IdPCredentialsProvided() (bool, error) {
	provided := c.IDPOauthURL != nil && c.IDPToken != nil && c.IDPClientID != nil
	if !provided && (c.IDPOauthURL != nil || c.IDPToken != nil || c.IDPClientID != nil) {
		return false, &BadRequestError{
			Message: "IDP Client ID, Token, and OAuth URL all must be provided, if any are provided when requesting a certificate.",
		}
	}
	return provided, nil
}

type GroupedCertificateAuthorities struct {
	EST             []ESTProxyCA           `json:"custom_est_proxy"` // Enrollment over Secure Transport
	Hydrant         []HydrantCA            `json:"hydrant"`
	DigiCert        []DigiCertCA           `json:"digicert"`
	NDESSCEP        *NDESSCEPProxyCA       `json:"ndes_scep_proxy"`
	CustomScepProxy []CustomSCEPProxyCA    `json:"custom_scep_proxy"`
	Smallstep       []SmallstepSCEPProxyCA `json:"smallstep"`
	EJBCA           []EJBCA                `json:"ejbca"`
	GoogleCAS       []GoogleCASCA          `json:"google_cas"`
}

// IsEmpty returns true if no certificate authorities of any type are configured.
func (g *GroupedCertificateAuthorities) IsEmpty() bool {
	return len(g.EST) == 0 &&
		len(g.Hydrant) == 0 &&
		len(g.DigiCert) == 0 &&
		g.NDESSCEP == nil &&
		len(g.CustomScepProxy) == 0 &&
		len(g.Smallstep) == 0 &&
		len(g.EJBCA) == 0 &&
		len(g.GoogleCAS) == 0
}

// NamesOnly returns a copy with only the normalized name of each DigiCert, EJBCA, custom SCEP and Smallstep CA, the types
// that profiles' Fleet variables name. The copy carries no secrets.
func (g *GroupedCertificateAuthorities) NamesOnly() *GroupedCertificateAuthorities {
	if g == nil {
		return nil
	}
	names := &GroupedCertificateAuthorities{}
	for _, ca := range g.DigiCert {
		names.DigiCert = append(names.DigiCert, DigiCertCA{Name: Preprocess(ca.Name)})
	}
	for _, ca := range g.EJBCA {
		names.EJBCA = append(names.EJBCA, EJBCA{Name: Preprocess(ca.Name)})
	}
	for _, ca := range g.CustomScepProxy {
		names.CustomScepProxy = append(names.CustomScepProxy, CustomSCEPProxyCA{Name: Preprocess(ca.Name)})
	}
	for _, ca := range g.Smallstep {
		names.Smallstep = append(names.Smallstep, SmallstepSCEPProxyCA{Name: Preprocess(ca.Name)})
	}
	return names
}

// ToCustomSCEPProxyCAMap converts the CustomScepProxy slice to a map keyed by CA name
func (g *GroupedCertificateAuthorities) ToCustomSCEPProxyCAMap() map[string]*CustomSCEPProxyCA {
	customSCEPCAs := make(map[string]*CustomSCEPProxyCA, len(g.CustomScepProxy))
	for _, ca := range g.CustomScepProxy {
		customSCEPCAs[ca.Name] = &ca
	}
	return customSCEPCAs
}

func GroupCertificateAuthoritiesByType(cas []*CertificateAuthority) (*GroupedCertificateAuthorities, error) {
	grouped := &GroupedCertificateAuthorities{
		DigiCert:        []DigiCertCA{},
		Hydrant:         []HydrantCA{},
		EST:             []ESTProxyCA{},
		CustomScepProxy: []CustomSCEPProxyCA{},
		NDESSCEP:        nil,
		Smallstep:       []SmallstepSCEPProxyCA{},
		EJBCA:           []EJBCA{},
		GoogleCAS:       []GoogleCASCA{},
	}

	for _, ca := range cas {
		switch ca.Type {
		case string(CATypeDigiCert):
			grouped.DigiCert = append(grouped.DigiCert, DigiCertCA{
				ID:                            ca.ID,
				Name:                          *ca.Name,
				CertificateCommonName:         *ca.CertificateCommonName,
				CertificateSeatID:             *ca.CertificateSeatID,
				CertificateUserPrincipalNames: *ca.CertificateUserPrincipalNames,
				APIToken:                      *ca.APIToken,
				URL:                           *ca.URL,
				ProfileID:                     *ca.ProfileID,
			})
		case string(CATypeNDESSCEPProxy):
			if grouped.NDESSCEP != nil {
				return nil, errors.New("multiple NDESSCEP proxy CAs found when grouping")
			}

			grouped.NDESSCEP = &NDESSCEPProxyCA{
				ID:       ca.ID,
				URL:      *ca.URL,
				AdminURL: *ca.AdminURL,
				Username: *ca.Username,
				Password: *ca.Password,
			}

		case string(CATypeHydrant):
			grouped.Hydrant = append(grouped.Hydrant, HydrantCA{
				ID:           ca.ID,
				Name:         *ca.Name,
				URL:          *ca.URL,
				ClientID:     *ca.ClientID,
				ClientSecret: *ca.ClientSecret,
			})
		case string(CATypeCustomESTProxy):
			grouped.EST = append(grouped.EST, ESTProxyCA{
				ID:       ca.ID,
				Name:     *ca.Name,
				URL:      *ca.URL,
				Username: *ca.Username,
				Password: *ca.Password,
			})
		case string(CATypeCustomSCEPProxy):
			grouped.CustomScepProxy = append(grouped.CustomScepProxy, CustomSCEPProxyCA{
				ID:        ca.ID,
				Name:      *ca.Name,
				URL:       *ca.URL,
				Challenge: *ca.Challenge,
			})
		case string(CATypeEJBCA):
			grouped.EJBCA = append(grouped.EJBCA, ca.EJBCA())
		case string(CATypeSmallstep):
			grouped.Smallstep = append(grouped.Smallstep, SmallstepSCEPProxyCA{
				ID:           ca.ID,
				Name:         *ca.Name,
				URL:          *ca.URL,
				ChallengeURL: *ca.ChallengeURL,
				Username:     *ca.Username,
				Password:     *ca.Password,
			})
		case string(CATypeGoogleCAS):
			grouped.GoogleCAS = append(grouped.GoogleCAS, GoogleCASCA{
				ID:         ca.ID,
				Name:       *ca.Name,
				Project:    ptr.ValOrZero(ca.GoogleCASProject),
				Location:   ptr.ValOrZero(ca.GoogleCASLocation),
				CAPool:     ptr.ValOrZero(ca.GoogleCASCAPool),
				APIKeyJSON: GoogleCASKeyJSON(ptr.ValOrZero(ca.GoogleCASAPIKeyJSON)),
			})
		}
	}

	return grouped, nil
}

func ValidateCertificateAuthoritiesSpec(incoming interface{}) (*GroupedCertificateAuthorities, error) {
	var groupedCAs GroupedCertificateAuthorities

	// TODO(hca): Is all of this really necessary? It was pulled over from the old implementation,
	// but maybe it is overly complex for the current usage where we aren't supporting patch behavior.
	var spec interface{}
	if incoming == nil {
		spec = map[string]interface{}{}
	} else {
		spec = incoming
	}
	spec, ok := spec.(map[string]interface{})
	if !ok {
		return nil, errors.New("org_settings.certificate_authorities config is not a map")
	}

	if ndesSCEPProxy, ok := spec.(map[string]interface{})["ndes_scep_proxy"]; !ok || ndesSCEPProxy == nil {
		groupedCAs.NDESSCEP = nil
	} else {
		if _, ok = ndesSCEPProxy.(map[string]interface{}); !ok {
			return nil, errors.New("org_settings.certificate_authorities.ndes_scep_proxy config is not a map")
		}
		// We unmarshal NDES SCEP Proxy integration into its dedicated type for additional
		// validation.
		var ndesSCEPProxyData NDESSCEPProxyCA
		ndesSCEPProxyJSON, err := json.Marshal(ndesSCEPProxy)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.ndes_scep_proxy cannot be marshalled into JSON: %w", err)
		}
		err = json.Unmarshal(ndesSCEPProxyJSON, &ndesSCEPProxyData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.ndes_scep_proxy cannot be parsed: %w", err)
		}
		groupedCAs.NDESSCEP = &ndesSCEPProxyData
	}

	if digicertIntegration, ok := spec.(map[string]interface{})["digicert"]; !ok || digicertIntegration == nil {
		groupedCAs.DigiCert = []DigiCertCA{}
	} else {
		// We unmarshal DigiCert integration into its dedicated type for additional validation.
		digicertJSON, err := json.Marshal(spec.(map[string]interface{})["digicert"])
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.digicert cannot be marshalled into JSON: %w", err)
		}
		var digicertData []DigiCertCA
		err = json.Unmarshal(digicertJSON, &digicertData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.digicert cannot be parsed: %w", err)
		}
		groupedCAs.DigiCert = digicertData
	}

	if customSCEPIntegration, ok := spec.(map[string]interface{})["custom_scep_proxy"]; !ok || customSCEPIntegration == nil {
		groupedCAs.CustomScepProxy = []CustomSCEPProxyCA{}
	} else {
		// We unmarshal Custom SCEP integration into its dedicated type for additional validation
		customSCEPJSON, err := json.Marshal(spec.(map[string]interface{})["custom_scep_proxy"])
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.custom_scep_proxy cannot be marshalled into JSON: %w", err)
		}
		var customSCEPData []CustomSCEPProxyCA
		err = json.Unmarshal(customSCEPJSON, &customSCEPData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.custom_scep_proxy cannot be parsed: %w", err)
		}
		groupedCAs.CustomScepProxy = customSCEPData
	}

	if hydrantCA, ok := spec.(map[string]interface{})["hydrant"]; !ok || hydrantCA == nil {
		groupedCAs.Hydrant = []HydrantCA{}
	} else {
		// We unmarshal Hydrant CA integration into its dedicated type for additional validation
		hydrantJSON, err := json.Marshal(spec.(map[string]interface{})["hydrant"])
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.hydrant cannot be marshalled into JSON: %w", err)
		}
		var hydrantData []HydrantCA
		err = json.Unmarshal(hydrantJSON, &hydrantData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.hydrant cannot be parsed: %w", err)
		}
		groupedCAs.Hydrant = hydrantData
	}

	if ESTCA, ok := spec.(map[string]any)["custom_est_proxy"]; !ok || ESTCA == nil {
		groupedCAs.EST = []ESTProxyCA{}
	} else {
		// We unmarshal EST CA integration into its dedicated type for additional validation
		estJSON, err := json.Marshal(spec.(map[string]any)["custom_est_proxy"])
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.custom_est_proxy cannot be marshalled into JSON: %w", err)
		}
		var estData []ESTProxyCA
		err = json.Unmarshal(estJSON, &estData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.custom_est_proxy cannot be parsed: %w", err)
		}
		groupedCAs.EST = estData
	}

	// TODO(sca): confirm this
	if smallstepSCEPCA, ok := spec.(map[string]interface{})["smallstep"]; !ok || smallstepSCEPCA == nil {
		groupedCAs.Smallstep = []SmallstepSCEPProxyCA{}
	} else {
		// We unmarshal Smallstep SCEP integration into its dedicated type for additional validation
		smallstepJSON, err := json.Marshal(smallstepSCEPCA)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.smallstep cannot be marshalled into JSON: %w", err)
		}
		var smallstepData []SmallstepSCEPProxyCA
		err = json.Unmarshal(smallstepJSON, &smallstepData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.smallstep cannot be parsed: %w", err)
		}
		groupedCAs.Smallstep = smallstepData
	}

	if ejbcaCA, ok := spec.(map[string]any)["ejbca"]; !ok || ejbcaCA == nil {
		groupedCAs.EJBCA = []EJBCA{}
	} else {
		// We unmarshal EJBCA integration into its dedicated type for additional validation
		ejbcaJSON, err := json.Marshal(ejbcaCA)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.ejbca cannot be marshalled into JSON: %w", err)
		}
		var ejbcaData []EJBCA
		err = json.Unmarshal(ejbcaJSON, &ejbcaData)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.ejbca cannot be parsed: %w", err)
		}
		groupedCAs.EJBCA = ejbcaData
	}

	if googleCAS, ok := spec.(map[string]any)["google_cas"]; !ok || googleCAS == nil {
		groupedCAs.GoogleCAS = []GoogleCASCA{}
	} else {
		googleCASJSON, err := json.Marshal(googleCAS)
		if err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.google_cas cannot be marshalled into JSON: %w", err)
		}
		var googleCASData []GoogleCASCA
		if err := json.Unmarshal(googleCASJSON, &googleCASData); err != nil {
			return nil, fmt.Errorf("org_settings.certificate_authorities.google_cas cannot be parsed: %w", err)
		}
		groupedCAs.GoogleCAS = googleCASData
	}

	return &groupedCAs, nil
}

// BatchApplyCertificateAuthoritiesOpts controls which operations the batch apply endpoint performs.
type BatchApplyCertificateAuthoritiesOpts struct {
	DryRun      bool
	ViaGitOps   bool
	SkipDeletes bool // Process creates/updates only; skip deletions.
}

// CertificateAuthoritiesBatchOperations groups the operations for batch processing of certificate authorities.
type CertificateAuthoritiesBatchOperations struct {
	Delete []*CertificateAuthority
	Add    []*CertificateAuthority
	Update []*CertificateAuthority
	// DeleteCertificateTemplates deletes the certificate templates that use the deleted CAs with them.
	DeleteCertificateTemplates bool
}

// CertificateAuthorityChanges lists the CAs that a batch apply adds, updates and deletes, so that GitOps can report them.
type CertificateAuthorityChanges struct {
	Added   []CertificateAuthorityRef `json:"added"`
	Updated []CertificateAuthorityRef `json:"updated"`
	Deleted []CertificateAuthorityRef `json:"deleted"`
}

// CertificateAuthorityRef names a CA by its type and name.
type CertificateAuthorityRef struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

// Changes lists the operations' CAs, sorted by type and then name.
func (ops *CertificateAuthoritiesBatchOperations) Changes() CertificateAuthorityChanges {
	refs := func(cas []*CertificateAuthority) []CertificateAuthorityRef {
		out := make([]CertificateAuthorityRef, 0, len(cas))
		for _, ca := range cas {
			out = append(out, CertificateAuthorityRef{Type: ca.Type, Name: ptr.ValOrZero(ca.Name)})
		}
		slices.SortFunc(out, func(a, b CertificateAuthorityRef) int {
			return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Name, b.Name))
		})
		return out
	}
	return CertificateAuthorityChanges{Added: refs(ops.Add), Updated: refs(ops.Update), Deleted: refs(ops.Delete)}
}

type SmallstepSCEPProxyCA struct {
	ID           uint   `json:"-"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	ChallengeURL string `json:"challenge_url,omitempty"`
	Username     string `json:"username"`
	Password     string `json:"password"` // not stored here -- encrypted in DB
}

// Equals checks if two SmallstepSCEPProxyCA instances are equal, including the password
func (s *SmallstepSCEPProxyCA) Equals(other *SmallstepSCEPProxyCA) bool {
	return s.Name == other.Name &&
		s.URL == other.URL &&
		s.ChallengeURL == other.ChallengeURL &&
		s.Username == other.Username &&
		s.Password == other.Password
}

func (s *SmallstepSCEPProxyCA) Preprocess() {
	s.Name = Preprocess(s.Name)
	s.URL = Preprocess(s.URL)
	s.ChallengeURL = Preprocess(s.ChallengeURL)
	s.Username = Preprocess(s.Username)
}

// SmallstepChallengeRequestBody represents the minimumrequest body for obtaining a challenge from a
// Smallstep SCEP server. See also https://developer.jamf.com/jamf-pro/docs/webhooks-1#scepchallenge
// Example:
//
//	{
//	  "webhook": {
//	    "webhookEvent": "SCEPChallenge",
//	    "id": 1,
//	    "eventTimestamp": 1757435578,
//	    "name": ""
//	  },
//	  "event": {
//	    "scepServerUrl": "https://example.scep.smallstep.com/p/agents/integration-jamf-5d7c45e9",
//	    "payloadIdentifier": "CDB0BC64-F3EB-4B1A-AA5E-9A5D994CA593",
//	    "payloadTypes": [
//	      "com.apple.security.scep"
//	    ]
//	  }
//	}
type SmallstepChallengeRequestBody struct {
	Webhook SmallstepChallengeWebhook `json:"webhook"`
	Event   SmallstepChallengeEvent   `json:"event"`
}

// SmallstepChallengeWebhook represents the webhook information in the Smallstep SCEP challenge request.
type SmallstepChallengeWebhook struct {
	WebhookEvent   string `json:"webhookEvent"`
	ID             int    `json:"id"`
	EventTimestamp int64  `json:"eventTimestamp"`
	Name           string `json:"name"`
}

// SmallstepChallengeEvent represents the event information in the Smallstep SCEP challenge request.
type SmallstepChallengeEvent struct {
	SCEPServerURL     string   `json:"scepServerUrl"`
	PayloadIdentifier string   `json:"payloadIdentifier"`
	PayloadTypes      []string `json:"payloadTypes"`
}
