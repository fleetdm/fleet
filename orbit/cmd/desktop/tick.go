package main

import (
	"math/rand/v2"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/desktopstate"
)

const (
	// tickInterval is how often Fleet Desktop reads orbit's state file and
	// decides whether to call the server. The read is local and costs nothing.
	tickInterval = 10 * time.Second
	// pingInterval is how often Fleet Desktop pings the server when it doesn't
	// rely on orbit.
	pingInterval = time.Minute
	// offlinePingInterval is the ping interval while the offline icon shows,
	// so it clears soon after the server is reachable again.
	offlinePingInterval = tickInterval
	// offlineAfterFailedPings is how many consecutive failed pings show the
	// offline icon (about 5 minutes at pingInterval).
	offlineAfterFailedPings = 5
	// legacySummaryInterval is how often Fleet Desktop fetches its summary
	// when it doesn't rely on orbit.
	legacySummaryInterval = 5 * time.Minute
	// tickSlack absorbs timer drift: a ping due every 6 ticks must not slip to
	// the 7th.
	tickSlack = time.Second
)

// skipMissedSummaries moves lastSummary forward by whole legacy intervals, to
// the latest such time not after now. Called when Fleet Desktop reaches the
// server again after failed pings, or stops relying on orbit: every host
// does so at the same moment after an outage or a server restart, and
// catching up on the fetches missed meanwhile would send them all in the same
// tick. Skipping them keeps each host's own phase, which is already spread.
func skipMissedSummaries(lastSummary, now time.Time) time.Time {
	if lastSummary.IsZero() {
		return lastSummary
	}
	missed := now.Sub(lastSummary) / legacySummaryInterval
	if missed <= 0 {
		return lastSummary
	}
	return lastSummary.Add(missed * legacySummaryInterval)
}

// pingDue reports whether Fleet Desktop, not relying on orbit, should ping
// the server on this tick.
func pingDue(now, lastPing time.Time, failedPings int, forced bool) bool {
	if forced || lastPing.IsZero() {
		return true
	}
	interval := pingInterval
	if failedPings >= offlineAfterFailedPings {
		interval = offlinePingInterval
	}
	return now.Sub(lastPing) >= interval-tickSlack
}

// connectedSummaryDue reports whether Fleet Desktop, relying on a connected
// orbit (state), should fetch its summary on this tick: after a desktop
// notification, on a forced refresh (menu click), or on the server's fallback
// interval scaled by jitter.
//
// While an MDM migration is pending, the summary keeps its legacy interval:
// each fetch also re-shows the migration dialog when due and detects a
// completed migration.
func connectedSummaryDue(state *desktopstate.State, now, lastSummary time.Time, lastGeneration int64, jitter float64, forced, migrationPending bool) bool {
	if forced || lastSummary.IsZero() || state.Generation != lastGeneration {
		return true
	}
	fallback := legacySummaryInterval
	if !migrationPending {
		// Never more often than when not relying on orbit, so connecting
		// never adds load.
		fallback = max(legacySummaryInterval, time.Duration(float64(time.Duration(state.SummaryPollInterval)*time.Second)*jitter))
	}
	return now.Sub(lastSummary) >= fallback-tickSlack
}

// legacySummaryDue reports whether Fleet Desktop, not relying on orbit,
// should fetch its summary while the server is reachable.
func legacySummaryDue(now, lastSummary time.Time, forced bool) bool {
	return forced || lastSummary.IsZero() || now.Sub(lastSummary) >= legacySummaryInterval
}

// fallbackJitter spreads the fallback summary fetches of connected hosts by
// ±50%, so a server restart doesn't align them.
func fallbackJitter() float64 {
	return 0.5 + rand.Float64() //nolint:gosec // not security sensitive
}
