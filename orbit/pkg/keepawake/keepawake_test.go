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
		name       string
		limit      time.Duration
		acquireErr error
		// wantReleasedAtLimit: released before stop is called.
		wantReleasedAtLimit bool
		wantReleases        int32
	}{
		{name: "until stopped", limit: time.Hour, wantReleases: 1},
		{name: "until the limit", limit: 10 * time.Millisecond, wantReleasedAtLimit: true, wantReleases: 1},
		{name: "no time left"},
		{name: "not supported on this system", limit: time.Hour, acquireErr: errors.ErrUnsupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var acquired bool
			var released atomic.Int32
			stop := start(func(string, bool) (func(), error) {
				acquired = true
				return func() { released.Add(1) }, c.acquireErr
			}, "test", false, c.limit)
			require.Equal(t, c.limit > 0, acquired)
			if c.wantReleasedAtLimit {
				require.Eventually(t, func() bool { return released.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
			} else {
				require.Zero(t, released.Load())
			}
			stop()
			stop()
			require.Equal(t, c.wantReleases, released.Load())
		})
	}
}
