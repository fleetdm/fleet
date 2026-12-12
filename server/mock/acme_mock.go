package mock

import (
	"context"
	"crypto/x509"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// MockACMEService is a mock implementation of fleet.ACMEWriteService and fleet.ACMEOTAService
// for unit tests that use mock.Store instead of real MySQL connections.
type MockACMEService struct {
	NewACMEEnrollmentFunc        func(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error)
	NewACMEEnrollmentFuncInvoked bool

	GetIssuedCertificatePurposeFunc        func(ctx context.Context, cert *x509.Certificate) (fleet.AppleMDMCertPurpose, error)
	GetIssuedCertificatePurposeFuncInvoked bool
}

var (
	_ fleet.ACMEWriteService = (*MockACMEService)(nil)
	_ fleet.ACMEOTAService   = (*MockACMEService)(nil)
)

func (m *MockACMEService) NewACMEEnrollment(ctx context.Context, hostIdentifier string, purpose fleet.AppleMDMCertPurpose, enrollmentID *string, allowUnattested bool) (string, error) {
	m.NewACMEEnrollmentFuncInvoked = true
	if m.NewACMEEnrollmentFunc != nil {
		return m.NewACMEEnrollmentFunc(ctx, hostIdentifier, purpose, enrollmentID, allowUnattested)
	}
	return "", nil
}

func (m *MockACMEService) GetIssuedCertificatePurpose(ctx context.Context, cert *x509.Certificate) (fleet.AppleMDMCertPurpose, error) {
	m.GetIssuedCertificatePurposeFuncInvoked = true
	if m.GetIssuedCertificatePurposeFunc != nil {
		return m.GetIssuedCertificatePurposeFunc(ctx, cert)
	}
	return "", nil
}
