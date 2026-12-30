package fleet

type CertificateRequestSpec struct {
	Name                   string `json:"name"`
	Team                   string `json:"fleet,omitempty"`
	CertificateAuthorityId uint   `json:"certificate_authority_id"`
	SubjectName            string `json:"subject_name"`
	SubjectAlternativeName string `json:"subject_alternative_name,omitempty"`
}

type CertificateTemplate struct {
	Name                   string `json:"name"`
	TeamID                 uint   `json:"fleet_id"`
	CertificateAuthorityID uint   `json:"certificate_authority_id"`
	SubjectName            string `json:"subject_name"`
	SubjectAlternativeName string `json:"subject_alternative_name,omitempty"`
}

func (c *CertificateTemplate) AuthzType() string {
	return "certificate_template"
}

type CertificateTemplateResponseSummary struct {
	ID                       uint   `json:"id" db:"id"`
	Name                     string `json:"name" db:"name"`
	SubjectName              string `json:"subject_name" db:"subject_name"`
	SubjectAlternativeName   string `json:"subject_alternative_name,omitempty" db:"subject_alternative_name"`
	CertificateAuthorityId   uint   `json:"certificate_authority_id" db:"certificate_authority_id"`
	CertificateAuthorityName string `json:"certificate_authority_name" db:"certificate_authority_name"`
	CreatedAt                string `json:"created_at" db:"created_at"`
}

// CertificateTemplateResponse contains certificate template details without host-specific data.
type CertificateTemplateResponse struct {
	CertificateTemplateResponseSummary
	CertificateAuthorityType string `json:"certificate_authority_type" db:"certificate_authority_type"`
	TeamID                   uint   `json:"-" db:"team_id"`
}

// CertificateTemplateResponseForHost contains certificate template details with host-specific data.
// Used when a host (Android agent) requests its certificate.
type CertificateTemplateResponseForHost struct {
	CertificateTemplateResponse
	Status                 CertificateTemplateStatus `json:"status" db:"status"`
	UUID                   string                    `json:"uuid" db:"uuid"`
	SCEPChallenge          *string                   `json:"scep_challenge" db:"scep_challenge"`
	FleetChallenge         *string                   `json:"fleet_challenge" db:"-"`
	SCEPChallengeEncrypted []byte                    `json:"-" db:"scep_challenge_encrypted"`
	// FleetChallengeEncrypted is the stored form of FleetChallenge.
	FleetChallengeEncrypted []byte `json:"-" db:"fleet_challenge_encrypted"`
}

type CertificateTemplateStatus string

var (
	CertificateTemplatePending    CertificateTemplateStatus = "pending"
	CertificateTemplateDelivering CertificateTemplateStatus = "delivering"
	CertificateTemplateDelivered  CertificateTemplateStatus = "delivered"
	CertificateTemplateFailed     CertificateTemplateStatus = "failed"
	CertificateTemplateVerified   CertificateTemplateStatus = "verified"
)

// CertificateActivityStatus represents the status of a certificate install activity.
type CertificateActivityStatus string

const (
	CertificateActivityInstalled     CertificateActivityStatus = "installed"
	CertificateActivityFailedInstall CertificateActivityStatus = "failed_install"
)

// CertificateTemplateStatusToMDMDeliveryStatus converts a CertificateTemplateStatus to MDMDeliveryStatus.
// This is used when converting HostCertificateTemplate to HostMDMProfile for the GetHost endpoint.
func CertificateTemplateStatusToMDMDeliveryStatus(s CertificateTemplateStatus) MDMDeliveryStatus {
	switch s {
	case CertificateTemplateVerified:
		return MDMDeliveryVerified
	case CertificateTemplateFailed:
		return MDMDeliveryFailed
	default:
		// All in-progress states (pending, delivering, delivered) map to MDMDeliveryPending
		return MDMDeliveryPending
	}
}

// HostCertificateTemplateForDelivery represents a certificate template being prepared
// for delivery to a host, including its current status and operation type.
type HostCertificateTemplateForDelivery struct {
	CertificateTemplateID uint
	Status                CertificateTemplateStatus
	OperationType         MDMOperationType
	UUID                  string
}

// HostCertificateTemplatesForDelivery contains the result of preparing certificate templates
// for delivery to a host.
type HostCertificateTemplatesForDelivery struct {
	// DeliveringTemplateIDs are the certificate template IDs that were transitioned
	// from pending to delivering status in this operation. Used for challenge generation.
	DeliveringTemplateIDs []uint
	// Templates contains all certificate templates with their current status and operation.
	// Pending templates will show as delivering (their post-transition status).
	Templates []HostCertificateTemplateForDelivery
}
