package service

import (
	"errors"
	"net/http"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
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

func (s *enrolledSerialCheckinService) Authenticate(r *mdm.Request, m *mdm.Authenticate) error {
	// Without a UDID, nanomdm stores the enrollment under the device-chosen enrollment ID (see mdm.Enrollment.Resolved)
	// whatever serial is claimed.
	uuid, accountDriven := m.UDID, false
	if uuid == "" {
		uuid, accountDriven = m.EnrollmentID, true
	}
	err := s.ds.RejectAppleMDMCheckin(r.Context, uuid, m.SerialNumber, accountDriven)
	if conflict, ok := errors.AsType[*fleet.ConflictError](err); ok {
		return nano_service.NewHTTPStatusError(http.StatusConflict, conflict)
	}
	if err != nil {
		return ctxerr.Wrap(r.Context, err, "checking apple mdm check-in")
	}
	return s.CheckinAndCommandService.Authenticate(r, m)
}
