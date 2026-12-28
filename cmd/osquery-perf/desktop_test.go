package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/cmd/osquery-perf/osquery_perf"
	"github.com/stretchr/testify/require"
)

func TestDesktopTick(t *testing.T) {
	var pings, summaries atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/fleet/device/ping":
			pings.Add(1)
		case strings.HasSuffix(r.URL.Path, "/desktop"):
			summaries.Add(1)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client, err := fleetclient.NewDeviceClient(srv.URL, true, "", nil, "")
	require.NoError(t, err)
	a := &agent{
		stats:               &osquery_perf.Stats{},
		deviceAuthToken:     new("token"),
		desktopPingInterval: time.Minute,
	}

	// Not relying on orbit: the first tick pings, the next ones within a
	// minute don't, and the summary waits for its 5 minutes.
	d := desktopSim{lastSummary: time.Now(), jitter: 1}
	a.desktopTick(&d, client)
	a.desktopTick(&d, client)
	require.EqualValues(t, 1, pings.Load())
	require.EqualValues(t, 0, summaries.Load())

	d.lastPing = d.lastPing.Add(-time.Minute)
	d.lastSummary = d.lastSummary.Add(-desktopLegacySummaryInterval)
	a.desktopTick(&d, client)
	require.EqualValues(t, 2, pings.Load())
	require.EqualValues(t, 1, summaries.Load())

	// Relying on a connected orbit: no pings, and a summary only on a nudge
	// or the fallback.
	a.ws = newWSTransport(a)
	a.ws.connected.Store(true)
	a.desktopPollInterval.Store(600)
	a.desktopTick(&d, client)
	require.EqualValues(t, 1, summaries.Load())

	a.desktopGeneration.Add(1)
	a.desktopTick(&d, client)
	a.desktopTick(&d, client)
	require.EqualValues(t, 2, summaries.Load())

	d.jitter = 1
	d.lastSummary = d.lastSummary.Add(-10 * time.Minute)
	a.desktopTick(&d, client)
	require.EqualValues(t, 3, summaries.Load())
	require.EqualValues(t, 2, pings.Load())

	// The WebSocket drops: back to pinging.
	a.ws.connected.Store(false)
	d.lastPing = d.lastPing.Add(-time.Minute)
	a.desktopTick(&d, client)
	require.EqualValues(t, 3, pings.Load())
}

func TestDesktopTickRecovery(t *testing.T) {
	var summaries atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/desktop") {
			summaries.Add(1)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client, err := fleetclient.NewDeviceClient(srv.URL, true, "", nil, "")
	require.NoError(t, err)
	a := &agent{
		stats:               &osquery_perf.Stats{},
		deviceAuthToken:     new("token"),
		desktopPingInterval: time.Minute,
	}

	// Offline shown: the first successful ping fetches the summary right away.
	d := desktopSim{lastSummary: time.Now(), jitter: 1, failedPings: desktopOfflineAfterFailedPings}
	a.desktopTick(&d, client)
	require.EqualValues(t, 1, summaries.Load())

	// Same when orbit's WebSocket connects while offline is shown.
	a.ws = newWSTransport(a)
	a.ws.connected.Store(true)
	a.desktopPollInterval.Store(600)
	d.failedPings = desktopOfflineAfterFailedPings
	a.desktopTick(&d, client)
	require.EqualValues(t, 2, summaries.Load())
	a.desktopTick(&d, client)
	require.EqualValues(t, 2, summaries.Load())
}
