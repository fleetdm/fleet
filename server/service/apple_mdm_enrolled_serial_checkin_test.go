package service

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"testing"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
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
		ds.RejectAppleMDMCheckinFunc = func(ctx context.Context, uuid, serial string, accountDriven, serialAttested bool) error {
			require.Equal(t, c.serial, serial, c)
			require.Equal(t, c.wantAccountDriven, accountDriven, c)
			require.False(t, serialAttested, "no certificate binds the serial")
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

func TestAppleSerialAttestedByCert(t *testing.T) {
	const serial, udid = "SERIAL1", "UDID-1"
	auth := &mdm.Authenticate{SerialNumber: serial, UDID: udid}
	bound := func(purpose fleet.AppleMDMCertPurpose, serial, udid string) *x509.Certificate {
		return newBindingCert(t, &apple_mdm.AppleMDMCertificateBindingExtension{Purpose: purpose, Serial: &serial, UDID: &udid})
	}

	for _, c := range []struct {
		name   string
		cert   *x509.Certificate
		verify bool
		want   bool
	}{
		{"ADE", bound(fleet.AppleMDMCertPurposeADE, serial, udid), true, true},
		{"OTA phase 2", bound(fleet.AppleMDMCertPurposeOTAPhaseTwo, serial, udid), true, true},
		{"MachineInfo verification off", bound(fleet.AppleMDMCertPurposeADE, serial, udid), false, false},
		{"other serial", bound(fleet.AppleMDMCertPurposeADE, "OTHER", udid), true, false},
		{"other UDID", bound(fleet.AppleMDMCertPurposeADE, serial, "OTHER"), true, false},
		{"OTA phase 1", bound(fleet.AppleMDMCertPurposeOTAPhaseOne, serial, udid), true, false},
		{"ACME", newBindingCert(t, &apple_mdm.AppleMDMCertificateBindingExtension{
			Purpose: fleet.AppleMDMCertPurposeACME, Serial: new(serial),
		}), true, true},
		{"ACME with MachineInfo verification off", newBindingCert(t, &apple_mdm.AppleMDMCertificateBindingExtension{
			Purpose: fleet.AppleMDMCertPurposeACME, Serial: new(serial),
		}), false, true},
		{"ACME with another serial", newBindingCert(t, &apple_mdm.AppleMDMCertificateBindingExtension{
			Purpose: fleet.AppleMDMCertPurposeACME, Serial: new("OTHER"),
		}), true, false},
		{"ACME renewal", newBindingCert(t, &apple_mdm.AppleMDMCertificateBindingExtension{
			Purpose: fleet.AppleMDMCertPurposeACMERenewal, Serial: new(serial), EnrollmentID: new(udid),
		}), true, false},
		{"renewal", newBindingCert(t, &apple_mdm.AppleMDMCertificateBindingExtension{
			Purpose: fleet.AppleMDMCertPurposeSCEPRenewal, EnrollmentID: new(udid),
		}), true, false},
		{"no binding", newBindingCert(t, nil), true, false},
		{"no certificate", nil, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			apple_mdm.SetMachineInfoVerificationForTest(t, c.verify)
			require.Equal(t, c.want, appleSerialAttestedByCert(c.cert, auth))
		})
	}
}
