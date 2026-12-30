package keepawake

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStart(t *testing.T) {
	cases := []struct {
		name          string
		limit, retake time.Duration
		acquireErr    error
		// Reached before stop is called: how often the request was taken, at least, and how many requests are held.
		wantAcquires, wantHeld int32
	}{
		{name: "until stopped", limit: time.Hour, retake: time.Hour, wantAcquires: 1, wantHeld: 1},
		{name: "until the limit", limit: 10 * time.Millisecond, retake: time.Hour, wantAcquires: 1},
		{name: "taken anew", limit: time.Hour, retake: 5 * time.Millisecond, wantAcquires: 3, wantHeld: 1},
		{name: "no time left", limit: -time.Hour, retake: time.Hour},
		{name: "not supported on this system", limit: time.Hour, retake: time.Hour, acquireErr: errors.ErrUnsupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var acquired, released atomic.Int32
			stop := start(func(string) (func(), error) {
				if c.acquireErr != nil {
					return nil, c.acquireErr
				}
				acquired.Add(1)
				var gone atomic.Bool
				return func() {
					assert.False(t, gone.Swap(true), "a request is released once")
					released.Add(1)
				}, nil
			}, "test", c.limit, c.retake)
			require.Eventually(t, func() bool {
				return acquired.Load() >= c.wantAcquires && acquired.Load()-released.Load() == c.wantHeld
			}, 5*time.Second, time.Millisecond)
			stop()
			stop()
			require.Equal(t, acquired.Load(), released.Load(), "every request is released")
			require.Equal(t, c.wantAcquires == 0, acquired.Load() == 0)
		})
	}
}
