package fleet

import (
	"context"
	"crypto/x509"
)

// ACMEWriteService is the subset of the ACME service module service
// used by the legacy service layer for write operations.
type ACMEWriteService interface {
	// NewACMEEnrollment creates a new enrollment in the acme_enrollments table for the host identifier (the
	// hardware serial) and returns its path_identifier. The purpose is written into the issued certificate's
	// binding. enrollmentID is the enrollment's device channel ID, required for acme_renewal and nil for acme.
	// allowUnattested lets a device that can't attest answer device-attest-01 with an empty object.
	NewACMEEnrollment(ctx context.Context, hostIdentifier string, purpose AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error)
}

// ACMEOTAService is the part of the ACME service module OTA enrollment uses.
type ACMEOTAService interface {
	// GetIssuedCertificatePurpose returns the purpose of the ACME enrollment that issued cert, or "" if no ACME order issued it. It reads the primary.
	GetIssuedCertificatePurpose(ctx context.Context, cert *x509.Certificate) (AppleMDMCertPurpose, error)
}
