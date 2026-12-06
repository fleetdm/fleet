package main

import (
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/desktopstate"
	"github.com/stretchr/testify/assert"
)

func TestPingDue(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name        string
		lastPing    time.Time
		failedPings int
		forced      bool
		want        bool
	}{
		{"never pinged", time.Time{}, 0, false, true},
		{"pinged 10s ago", now.Add(-10 * time.Second), 0, false, false},
		{"pinged 50s ago", now.Add(-50 * time.Second), 0, false, false},
		{"pinged a minute ago, timer drift", now.Add(-pingInterval + 500*time.Millisecond), 0, false, true},
		{"pinged a minute ago", now.Add(-pingInterval), 0, false, true},
		{"forced", now.Add(-time.Second), 0, true, true},
		{"failing, below offline threshold", now.Add(-10 * time.Second), offlineAfterFailedPings - 1, false, false},
		{"offline, pinged 10s ago", now.Add(-10 * time.Second), offlineAfterFailedPings, false, true},
		{"offline, pinged 5s ago", now.Add(-5 * time.Second), offlineAfterFailedPings, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, pingDue(now, c.lastPing, c.failedPings, c.forced))
		})
	}
}

func TestConnectedSummaryDue(t *testing.T) {
	now := time.Now()
	state := &desktopstate.State{Connected: true, Generation: 7, SummaryPollInterval: 600}
	recent := now.Add(-time.Minute)
	for _, c := range []struct {
		name           string
		lastSummary    time.Time
		lastGeneration int64
		jitter         float64
		forced         bool
		offlineShown   bool
		migration      bool
		want           bool
	}{
		{"idle", recent, 7, 1, false, false, false, false},
		{"never fetched", time.Time{}, 7, 1, false, false, false, true},
		{"notified", recent, 6, 1, false, false, false, true},
		{"generation reset by an orbit restart", recent, 8, 1, false, false, false, true},
		{"forced", recent, 7, 1, true, false, false, true},
		{"offline icon shown", recent, 7, 1, false, true, false, true},
		{"fallback due", now.Add(-10 * time.Minute), 7, 1, false, false, false, true},
		{"fallback not due with jitter", now.Add(-10 * time.Minute), 7, 1.5, false, false, false, false},
		{"fallback due with jitter", now.Add(-5 * time.Minute), 7, 0.5, false, false, false, true},
		{"jitter never below the legacy interval", now.Add(-4 * time.Minute), 7, 0.5, false, false, false, false},
		{"migration pending: legacy interval", now.Add(-legacySummaryInterval), 7, 1.5, false, false, true, true},
		{"migration pending: not due yet", now.Add(-4 * time.Minute), 7, 1, false, false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, connectedSummaryDue(state, now, c.lastSummary, c.lastGeneration, c.jitter, c.forced, c.offlineShown, c.migration))
		})
	}
}

func TestLegacySummaryDue(t *testing.T) {
	now := time.Now()
	assert.True(t, legacySummaryDue(now, time.Time{}, false, false))
	assert.False(t, legacySummaryDue(now, now.Add(-time.Minute), false, false))
	assert.True(t, legacySummaryDue(now, now.Add(-time.Minute), true, false))
	assert.True(t, legacySummaryDue(now, now.Add(-time.Minute), false, true))
	assert.True(t, legacySummaryDue(now, now.Add(-legacySummaryInterval), false, false))
}

func TestFallbackJitter(t *testing.T) {
	for range 100 {
		j := fallbackJitter()
		assert.GreaterOrEqual(t, j, 0.5)
		assert.Less(t, j, 1.5)
	}
}
