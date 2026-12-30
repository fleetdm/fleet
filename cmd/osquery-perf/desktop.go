package main

import (
	"log"
	"math/rand/v2"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
)

// Fleet Desktop timings, mirroring orbit/cmd/desktop/tick.go.
const (
	desktopOfflinePingInterval     = 10 * time.Second
	desktopOfflineAfterFailedPings = 5
	desktopLegacySummaryInterval   = 5 * time.Minute
	desktopTickSlack               = time.Second
)

// desktopSim is the state of a simulated Fleet Desktop.
type desktopSim struct {
	lastPing       time.Time
	lastSummary    time.Time
	lastGeneration int64
	failedPings    int
	// jitter scales the next fallback summary interval (0.5 to 1.5).
	jitter float64
}

// desktopTick simulates one tick of Fleet Desktop's timer: while orbit's
// WebSocket is connected and relays desktop nudges, it fetches its summary on
// a nudge or the jittered fallback and never pings; otherwise it pings every
// desktopPingInterval (10s once offline) and fetches its summary every 5
// minutes.
func (a *agent) desktopTick(d *desktopSim, client *fleetclient.DeviceClient) {
	now := time.Now()
	// Like Desktop, a summary clears the offline icon right away.
	offlineShown := d.failedPings >= desktopOfflineAfterFailedPings
	if interval := a.desktopPollInterval.Load(); interval > 0 && a.wsConnected() {
		d.failedPings = 0
		generation := a.desktopGeneration.Load()
		var cause string
		switch {
		case generation != d.lastGeneration:
			cause = "nudge"
		case offlineShown:
			cause = "recovery"
		case now.Sub(d.lastSummary) >= max(desktopLegacySummaryInterval, time.Duration(float64(interval)*float64(time.Second)*d.jitter))-desktopTickSlack:
			cause = "fallback"
		default:
			return
		}
		d.lastGeneration = generation
		d.jitter = 0.5 + rand.Float64() //nolint:gosec // ignore weak randomizer
		a.desktopSummary(d, client, cause, now)
		return
	}

	interval := a.desktopPingInterval
	if d.failedPings >= desktopOfflineAfterFailedPings {
		interval = desktopOfflinePingInterval
	}
	if !d.lastPing.IsZero() && now.Sub(d.lastPing) < interval-desktopTickSlack {
		return
	}
	d.lastPing = now
	a.stats.IncrementDesktopPings()
	if err := client.Ping(); err != nil {
		d.failedPings++
		a.stats.IncrementDesktopErrors()
		log.Println("deviceClient.Ping: ", err)
		return
	}
	d.failedPings = 0
	cause := "legacy"
	switch {
	case offlineShown:
		cause = "recovery"
	case now.Sub(d.lastSummary) < desktopLegacySummaryInterval-desktopTickSlack:
		return
	}
	a.desktopSummary(d, client, cause, now)
}

func (a *agent) desktopSummary(d *desktopSim, client *fleetclient.DeviceClient, cause string, now time.Time) {
	d.lastSummary = now
	a.stats.IncrementDesktopSummaries(cause)
	if _, err := client.DesktopSummary(*a.deviceAuthToken); err != nil {
		a.stats.IncrementDesktopErrors()
		log.Println("deviceClient.DesktopSummary: ", err)
	}
}
