package service

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"time"

	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/acme/internal/types"
)

func (s *Service) NewACMEEnrollment(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error) {
	// skipauth: No authorization check needed; caller is authenticated via DEP device identity.
	if az, ok := authz_ctx.FromContext(ctx); ok {
		az.SetChecked()
	}

	switch purpose {
	case fleet.AppleMDMCertPurposeACME:
		if enrollmentID != nil {
			return "", ctxerr.New(ctx, "an acme enrollment can't carry an enrollment ID")
		}
	case fleet.AppleMDMCertPurposeACMEOTAPhaseOne, fleet.AppleMDMCertPurposeACMEOTA:
		if enrollmentID == nil || *enrollmentID == "" {
			return "", ctxerr.New(ctx, fmt.Sprintf("an %s enrollment requires the device's UDID as its enrollment ID", purpose))
		}
	case fleet.AppleMDMCertPurposeACMEADUE:
		if enrollmentID == nil || *enrollmentID == "" {
			return "", ctxerr.New(ctx, "an acme_adue enrollment requires the IdP account as its enrollment ID")
		}
	case fleet.AppleMDMCertPurposeACMERenewal:
		if enrollmentID == nil || *enrollmentID == "" {
			return "", ctxerr.New(ctx, "an acme_renewal enrollment requires an enrollment ID")
		}
	default:
		return "", ctxerr.New(ctx, fmt.Sprintf("unsupported ACME enrollment purpose: %s", purpose))
	}

	// Made when the device asks for its profile, which it uses right away, so it expires like a SCEP challenge.
	var notValidAfter *time.Time
	if purpose == fleet.AppleMDMCertPurposeACMEADUE || purpose == fleet.AppleMDMCertPurposeACMEOTAPhaseOne || purpose == fleet.AppleMDMCertPurposeACMEOTA {
		notValidAfter = new(time.Now().Add(fleet.AppleSCEPEnrollmentChallengeTTL))
	}
	return s.store.NewEnrollment(ctx, hostIdentifier, string(purpose), enrollmentID, allowUnattested, notValidAfter)
}

func (s *Service) GetIssuedCertificatePurpose(ctx context.Context, cert *x509.Certificate) (fleet.AppleMDMCertPurpose, error) {
	// skipauth: No authorization check needed; the caller verified the certificate.
	if az, ok := authz_ctx.FromContext(ctx); ok {
		az.SetChecked()
	}

	// Issued serials are recorded as int64, so no ACME order issued a larger one.
	if cert == nil || cert.SerialNumber == nil || !cert.SerialNumber.IsInt64() {
		return "", nil
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	enrollment, err := s.store.GetEnrollmentByIssuedCertificate(ctx, cert.SerialNumber.Int64(), certPEM)
	if err != nil {
		if types.IsEnrollmentNotFound(err) {
			return "", nil
		}
		return "", err
	}
	return fleet.AppleMDMCertPurpose(enrollment.Purpose), nil
}
