package service

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	nano_service "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/service"
	"github.com/stretchr/testify/require"
)

// nextCommandService returns cmd as the next queued command. Like nanomdm's core service, it resolves the
// request's enrollment ID.
type nextCommandService struct {
	nano_service.CheckinAndCommandService
	enrollID *mdm.EnrollID
	cmd      *mdm.Command
	err      error
}

func (n *nextCommandService) CommandAndReportResults(r *mdm.Request, _ *mdm.CommandResults) (*mdm.Command, error) {
	r.EnrollID = n.enrollID
	return n.cmd, n.err
}

func TestPersonalEnrollmentCheckinServiceRefetchApps(t *testing.T) {
	const refetchUUID = fleet.RefetchAppsCommandUUIDPrefix + "abc"

	device := &mdm.EnrollID{Type: mdm.Device, ID: "host-uuid"}
	userEnrollment := &mdm.EnrollID{Type: mdm.UserEnrollmentDevice, ID: "host-uuid"}
	personalParams := map[string]string{apple_mdm.FleetPersonalEnrollmentKey: "1"}

	fullList := func(cmdUUID string) []byte { return apple_mdm.InstalledApplicationListCommand(cmdUUID, false) }
	managedList := func(cmdUUID string) []byte { return apple_mdm.InstalledApplicationListCommand(cmdUUID, true) }
	otherCommand := bytes.ReplaceAll(fullList(refetchUUID), []byte("InstalledApplicationList"), []byte("CertificateList"))
	// a custom command's UUID is chosen by an admin
	const escapedUUID = fleet.RefetchAppsCommandUUIDPrefix + "a&b"

	for _, tc := range []struct {
		name          string
		params        map[string]string
		enrollID      *mdm.EnrollID
		raw           []byte
		want          []byte
		wantRewritten bool
	}{
		{"personal profile", personalParams, device, fullList(refetchUUID), managedList(refetchUUID), true},
		{"user enrollment", nil, userEnrollment, fullList(refetchUUID), managedList(refetchUUID), true},
		{"personal profile, UUID needs escaping", personalParams, device, fullList(escapedUUID), managedList(escapedUUID), true},
		{"personal profile, already managed only", personalParams, device, managedList(refetchUUID), managedList(refetchUUID), false},
		{"company-owned profile", nil, device, fullList(refetchUUID), fullList(refetchUUID), false},
		{"enrollment not resolved", nil, nil, fullList(refetchUUID), fullList(refetchUUID), false},
		{"other UUID prefix", personalParams, device, fullList(fleet.VerifySoftwareInstallVPPPrefix + "abc"), fullList(fleet.VerifySoftwareInstallVPPPrefix + "abc"), false},
		{"other request type", personalParams, device, otherCommand, otherCommand, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := mdm.DecodeCommand(tc.raw)
			require.NoError(t, err)
			cmdUUID := cmd.CommandUUID

			var logs bytes.Buffer
			svc := newPersonalEnrollmentCheckinService(&nextCommandService{enrollID: tc.enrollID, cmd: cmd}, nil,
				slog.New(slog.NewTextHandler(&logs, nil)))
			got, err := svc.CommandAndReportResults(&mdm.Request{Context: t.Context(), Params: tc.params},
				&mdm.CommandResults{})
			require.NoError(t, err)
			require.Equal(t, string(tc.want), string(got.Raw))

			// the device reads the raw command, so the UUID it reports back must still match the queued one
			delivered, err := mdm.DecodeCommand(got.Raw)
			require.NoError(t, err)
			require.Equal(t, cmdUUID, delivered.CommandUUID)

			require.Equal(t, tc.wantRewritten, logs.Len() > 0, "only a rewrite is logged")
		})
	}

	t.Run("no command or an error passes through", func(t *testing.T) {
		wantErr := errors.New("boom")
		for _, next := range []*nextCommandService{{}, {err: wantErr}} {
			svc := newPersonalEnrollmentCheckinService(next, nil, slog.New(slog.DiscardHandler))
			got, err := svc.CommandAndReportResults(&mdm.Request{Context: t.Context(), Params: personalParams}, &mdm.CommandResults{})
			require.Equal(t, next.err, err)
			require.Nil(t, got)
		}
	})
}
