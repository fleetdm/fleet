package service

import (
	"crypto/x509"
	"errors"
	"net/http"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nano_service "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/service"
)

// enrolledSerialCheckinService refuses an Authenticate that may not land on the host it matches (see
// RejectAppleMDMCheckin). Fleet's checkin service refuses the host update too, but it runs as a multi.New sub service whose errors never
// reach the device, so this wraps the whole chain like abOnlyEnrollmentCheckinService and refuses before nanomdm
// stores the enrollment.
type enrolledSerialCheckinService struct {
	nano_service.CheckinAndCommandService
	ds fleet.Datastore
}

func newEnrolledSerialCheckinService(next nano_service.CheckinAndCommandService, ds fleet.Datastore) nano_service.CheckinAndCommandService {
	return &enrolledSerialCheckinService{CheckinAndCommandService: next, ds: ds}
}

// appleSerialAttestedByCert reports whether the identity certificate binds the Authenticate's serial to a value Apple
// vouched for. ADE and OTA certificates bind the serial and UDID from Apple-signed MachineInfo, which is only trusted
// while its signature verification is enforced. ACME certificates bind the serial from Apple's hardware attestation,
// and no UDID, which doesn't matter: a device claiming another host's UDID matches that host, not one an agent took
// with its serial. It reads the certificate itself rather than relying on the check-in verifier, which lets some
// certificates through without a matching binding (resends, static challenges, renewals).
func appleSerialAttestedByCert(cert *x509.Certificate, m *mdm.Authenticate) bool {
	if cert == nil || m.SerialNumber == "" || m.UDID == "" {
		return false
	}
	binding, err := apple_mdm.ParseAppleMDMCertificateBindingExtension(cert)
	if err != nil || binding == nil || binding.Serial == nil || *binding.Serial != m.SerialNumber {
		return false
	}
	switch binding.Purpose {
	case fleet.AppleMDMCertPurposeADE, fleet.AppleMDMCertPurposeOTAPhaseTwo:
		return apple_mdm.MachineInfoVerificationEnabled() && binding.UDID != nil && *binding.UDID == m.UDID
	case fleet.AppleMDMCertPurposeACME:
		return true
	default:
		return false
	}
}

func (s *enrolledSerialCheckinService) Authenticate(r *mdm.Request, m *mdm.Authenticate) error {
	// Without a UDID, nanomdm stores the enrollment under the device-chosen enrollment ID (see mdm.Enrollment.Resolved)
	// whatever serial is claimed.
	uuid, accountDriven := m.UDID, false
	if uuid == "" {
		uuid, accountDriven = m.EnrollmentID, true
	}
	err := s.ds.RejectAppleMDMCheckin(r.Context, uuid, m.SerialNumber, accountDriven, appleSerialAttestedByCert(r.Certificate, m))
	if conflict, ok := errors.AsType[*fleet.ConflictError](err); ok {
		return nano_service.NewHTTPStatusError(http.StatusConflict, conflict)
	}
	if err != nil {
		return ctxerr.Wrap(r.Context, err, "checking apple mdm check-in")
	}
	return s.CheckinAndCommandService.Authenticate(r, m)
}
