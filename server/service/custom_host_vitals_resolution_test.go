package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

func TestCreateScriptValidatesCustomHostVitals(t *testing.T) {
	ds := new(mock.Store)
	license := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error { return nil }

	// Simulate the real datastore: unknown ids -> MissingCustomHostVitalsError.
	ds.ValidateReferencedCustomHostVitalsFunc = func(ctx context.Context, documents []string) error {
		want := map[uint]struct{}{}
		for _, d := range documents {
			for _, id := range fleet.FindCustomHostVitalIDs(d) {
				want[id] = struct{}{}
			}
		}
		// only id 1 exists
		var missing []uint
		for id := range want {
			if id != 1 {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			return &fleet.MissingCustomHostVitalsError{MissingIDs: missing}
		}
		return nil
	}

	// Unknown id (999) should be rejected.
	_, err := svc.NewScript(ctx, nil, "myscript.sh", strings.NewReader("#!/bin/sh\necho $FLEET_HOST_VITAL_999\n"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "FLEET_HOST_VITAL_999")

	// ValidateReferencedCustomHostVitals must actually have been called.
	require.True(t, ds.ValidateReferencedCustomHostVitalsFuncInvoked)
}
