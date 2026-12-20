package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWindowsMDMPreAuth tests the wrapper on its own. That the Windows MDM routes use it is checked by
// TestMDMNotConfiguredEndpoints.
func TestWindowsMDMPreAuth(t *testing.T) {
	ds := new(mock.Store)
	svc, _ := newTestService(t, ds, nil, nil)
	var windowsMDMEnabled bool
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: windowsMDMEnabled}}, nil
	}

	var gzipped bytes.Buffer
	gz := gzip.NewWriter(&gzipped)
	_, err := gz.Write([]byte(strings.Repeat(`<Status/>`, 10_000)))
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	for _, c := range []struct {
		name    string
		enabled bool
	}{
		{"Windows MDM off", false},
		{"Windows MDM on", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			windowsMDMEnabled = c.enabled
			body := &uploadPreAuthBody{Reader: bytes.NewReader(gzipped.Bytes())}
			ran := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ran = true
				_, err := io.Copy(io.Discard, r.Body)
				assert.NoError(t, err)
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodPost, microsoft_mdm.MDE2ManagementPath, body)
			req.Header.Set("Content-Type", "application/vnd.syncml.dm+xml")
			req.Header.Set("Content-Encoding", "gzip")
			w := httptest.NewRecorder()
			windowsMDMPreAuth(svc, slog.New(slog.DiscardHandler))(next).ServeHTTP(w, req)

			if c.enabled {
				assert.Equal(t, http.StatusOK, w.Code)
				assert.True(t, ran)
				assert.Equal(t, gzipped.Len(), body.bytesRead)
				return
			}
			assert.Equal(t, fleet.ErrWindowsMDMNotConfigured.StatusCode(), w.Code)
			assert.Contains(t, w.Body.String(), fleet.ErrWindowsMDMNotConfigured.Error())
			assert.False(t, ran)
			assert.Zero(t, body.bytesRead)
		})
	}
}
