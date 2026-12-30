package keepawake

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStart(t *testing.T) {
	cases := []struct {
		name                string
		limit               time.Duration
		acquireErr          error
		wantReleasedAtLimit bool // released before stop is called
		wantReleases        int32
	}{
		{name: "until stopped", limit: time.Hour, wantReleases: 1},
		{name: "until the limit", limit: 10 * time.Millisecond, wantReleasedAtLimit: true, wantReleases: 1},
		{name: "no time left", limit: -time.Hour},
		{name: "not supported on this system", limit: time.Hour, acquireErr: errors.ErrUnsupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var released atomic.Int32
			stop := start(func(string) (func(), error) { return func() { released.Add(1) }, c.acquireErr }, "test", c.limit)
			if c.wantReleasedAtLimit {
				require.Eventually(t, func() bool { return released.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
			}
			stop()
			stop()
			require.Equal(t, c.wantReleases, released.Load())
		})
	}
}
