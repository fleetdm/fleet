package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nano_service "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/service"
)

// personalEnrollmentCheckinService wraps the whole chain, like abOnlyEnrollmentCheckinService, so that what it returns
// is what the device gets. For requests from a personal profile, it:
//   - Refuses an Authenticate on a company-owned host. Fleet would otherwise record the host with lock and erase that
//     the personal profile doesn't grant.
//   - Narrows an app refetch to managed apps, in case Fleet wrongly recorded the host as company-owned.
type personalEnrollmentCheckinService struct {
	nano_service.CheckinAndCommandService
	ds     fleet.Datastore
	logger *slog.Logger
}

func newPersonalEnrollmentCheckinService(next nano_service.CheckinAndCommandService, ds fleet.Datastore, logger *slog.Logger) nano_service.CheckinAndCommandService {
	return &personalEnrollmentCheckinService{CheckinAndCommandService: next, ds: ds, logger: logger}
}

func (s *personalEnrollmentCheckinService) Authenticate(r *mdm.Request, m *mdm.Authenticate) error {
	// r.ID isn't set yet: nanomdm's core service, which this wraps, resolves it.
	if r.Params[apple_mdm.FleetPersonalEnrollmentKey] != "1" || m.UDID == "" {
		return s.CheckinAndCommandService.Authenticate(r, m)
	}

	info, err := s.ds.GetHostMDMCheckinInfo(r.Context, m.UDID)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(r.Context, err, "getting checkin info for personal enrollment")
	}
	// A renewal keeps the rights the host enrolled with. A new enrollment's cert carries
	// apple_mdm.FleetEnrollmentSubjectOU even while a renewal is pending.
	if info != nil && info.SCEPRenewalInProgress && !apple_mdm.CertIsFromNewEnrollment(r.Certificate) {
		return s.CheckinAndCommandService.Authenticate(r, m)
	}
	reason, err := personalEnrollmentRefusal(r.Context, s.ds, info, m.SerialNumber)
	if err != nil {
		return err
	}
	if reason != "" {
		s.logger.InfoContext(r.Context, "refusing personal enrollment", "udid", m.UDID, "serial", m.SerialNumber, "reason", reason)
		returnErr := fleet.PersonalEnrollmentForbiddenError{InternalErr: errors.New(reason)}
		return nano_service.NewHTTPStatusError(returnErr.StatusCode(), &returnErr)
	}
	return s.CheckinAndCommandService.Authenticate(r, m)
}

// CommandAndReportResults overrides nanomdm's method because delivery is the only point where Fleet has both the queued
// command and the device's own request. Fleet picks managed-only or all apps when it queues the command, from the host's
// record. If that record wrongly says company-owned, a personal device would be asked for every app its owner installed.
//
// It only changes what this device receives. The stored command can be shared with other hosts, and the host's record
// stays as is because a device must not be able to relabel itself as personal.
func (s *personalEnrollmentCheckinService) CommandAndReportResults(r *mdm.Request, results *mdm.CommandResults) (*mdm.Command, error) {
	// Must run first: nanomdm's core service resolves r.EnrollID, which requestFromPersonalProfile reads.
	cmd, err := s.CheckinAndCommandService.CommandAndReportResults(r, results)
	if err != nil || cmd == nil {
		return cmd, err
	}
	if strings.TrimSpace(cmd.Command.RequestType) != "InstalledApplicationList" ||
		!strings.HasPrefix(cmd.CommandUUID, fleet.RefetchAppsCommandUUIDPrefix) ||
		!requestFromPersonalProfile(r) {
		return cmd, nil
	}
	// Always rebuild rather than inspect the queued command, so there's no parsing that could fail and let it through.
	managedOnly := apple_mdm.InstalledApplicationListCommand(cmd.CommandUUID, true)
	if !bytes.Equal(cmd.Raw, managedOnly) {
		s.logger.WarnContext(r.Context, "rewrote an app refetch as managed apps only: the device's enrollment profile is personal",
			"host_uuid", results.Identifier(), "command_uuid", cmd.CommandUUID)
		cmd.Raw = managedOnly
	}
	return cmd, nil
}

// requestFromPersonalProfile reports whether the device's own request, not Fleet's record, says its enrollment is
// personal.
func requestFromPersonalProfile(r *mdm.Request) bool {
	if r.Params[apple_mdm.FleetPersonalEnrollmentKey] == "1" {
		return true
	}
	return r.EnrollID != nil && r.Type == mdm.UserEnrollmentDevice
}

// refusePersonalEnrollment returns a PersonalEnrollmentForbiddenError if the device can't enroll as personal.
func refusePersonalEnrollment(ctx context.Context, ds fleet.Datastore, udid, serial string) error {
	info, err := ds.GetHostMDMCheckinInfo(ctx, udid)
	if err != nil && !fleet.IsNotFound(err) {
		return ctxerr.Wrap(ctx, err, "getting checkin info for personal enrollment")
	}
	reason, err := personalEnrollmentRefusal(ctx, ds, info, serial)
	if err != nil {
		return err
	}
	if reason != "" {
		return &fleet.PersonalEnrollmentForbiddenError{InternalErr: errors.New(reason)}
	}
	return nil
}
