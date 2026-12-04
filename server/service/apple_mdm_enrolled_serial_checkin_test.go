package service

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nano_service "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/service"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

type authenticateRecorder struct {
	nano_service.CheckinAndCommandService
	called bool
}

func (a *authenticateRecorder) Authenticate(*mdm.Request, *mdm.Authenticate) error {
	a.called = true
	return nil
}

func TestEnrolledSerialCheckinService(t *testing.T) {
	for _, c := range []struct {
		udid, enrollmentID, serial string
		wantAccountDriven          bool
		wantRefused                bool
	}{
		{enrollmentID: "taken", wantAccountDriven: true, wantRefused: true},
		// a claimed serial doesn't change which ID nanomdm stores the enrollment under
		{enrollmentID: "taken", serial: "some-serial", wantAccountDriven: true, wantRefused: true},
		{enrollmentID: "own", wantAccountDriven: true},
		{udid: "taken", serial: "some-serial", wantRefused: true},
		{udid: "own", serial: "some-serial"},
	} {
		ds := new(mock.Store)
		ds.RejectAppleMDMCheckinFunc = func(ctx context.Context, uuid, serial string, accountDriven bool) error {
			require.Equal(t, c.serial, serial, c)
			require.Equal(t, c.wantAccountDriven, accountDriven, c)
			if uuid == "taken" {
				return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: "taken"})
			}
			return nil
		}
		next := &authenticateRecorder{}
		svc := newEnrolledSerialCheckinService(next, ds)
		m := &mdm.Authenticate{SerialNumber: c.serial}
		m.UDID = c.udid
		m.EnrollmentID = c.enrollmentID
		err := svc.Authenticate(&mdm.Request{Context: t.Context()}, m)
		if c.wantRefused {
			statusErr, ok := errors.AsType[*nano_service.HTTPStatusError](err)
			require.True(t, ok, c)
			require.Equal(t, http.StatusConflict, statusErr.Status, c)
		} else {
			require.NoError(t, err, c)
		}
		require.Equal(t, !c.wantRefused, next.called, c)
	}
}
