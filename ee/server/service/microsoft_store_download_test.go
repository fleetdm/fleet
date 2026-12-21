package service

import (
	"context"
	"io"
	"net/http"
	"testing"

	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

func TestOrbitDownloadMicrosoftStorePlaceholder(t *testing.T) {
	host := &fleet.Host{ID: 42, Platform: "windows"}

	newSvc := func(t *testing.T, active bool) (*Service, *mock.Store, context.Context) {
		ds := new(mock.Store)
		ds.HostHasActiveStoreAppInstallFunc = func(ctx context.Context, hostID uint) (bool, error) {
			require.Equal(t, host.ID, hostID)
			return active, nil
		}
		return newTestService(t, ds), ds, hostctx.NewContext(t.Context(), host)
	}

	t.Run("active Store install gets the placeholder", func(t *testing.T) {
		svc, ds, ctx := newSvc(t, true)
		p, err := svc.OrbitDownloadSoftwareInstaller(ctx, 0)
		require.NoError(t, err)
		require.Equal(t, "microsoft-store-app.txt", p.Filename)
		b, err := io.ReadAll(p.Installer)
		require.NoError(t, err)
		require.Equal(t, "Fleet installs this app from the Microsoft Store.\n", string(b))
		require.EqualValues(t, len(b), p.Size)
		require.False(t, ds.ValidateOrbitSoftwareInstallerAccessFuncInvoked)
		require.False(t, ds.GetSoftwareInstallerMetadataByIDFuncInvoked)
	})

	t.Run("no active Store install is forbidden", func(t *testing.T) {
		svc, ds, ctx := newSvc(t, false)
		_, err := svc.OrbitDownloadSoftwareInstaller(ctx, 0)
		require.Error(t, err)
		var statusErr interface{ StatusCode() int }
		require.ErrorAs(t, err, &statusErr)
		require.Equal(t, http.StatusForbidden, statusErr.StatusCode())
		require.Contains(t, err.Error(), "Host doesn't have access to this installer")
		require.False(t, ds.ValidateOrbitSoftwareInstallerAccessFuncInvoked)
		require.False(t, ds.GetSoftwareInstallerMetadataByIDFuncInvoked)
	})

	t.Run("a package ID never takes the Store path", func(t *testing.T) {
		svc, ds, ctx := newSvc(t, true)
		ds.ValidateOrbitSoftwareInstallerAccessFunc = func(ctx context.Context, hostID, installerID uint) (bool, error) {
			return false, nil
		}
		_, err := svc.OrbitDownloadSoftwareInstaller(ctx, 1)
		require.Error(t, err)
		require.True(t, ds.ValidateOrbitSoftwareInstallerAccessFuncInvoked)
		require.False(t, ds.HostHasActiveStoreAppInstallFuncInvoked)
	})
}
