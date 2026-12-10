package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/profiles"
	"github.com/stretchr/testify/require"
)

// loadEnrollSecret is shared by the two delivery channels (the packaged secret file and, on Windows, the registry value Fleet MDM
// writes). onDelivered is what discards the delivery copy.
func TestLoadEnrollSecretDiscardsTheDeliveryCopyOnlyOnceStored(t *testing.T) {
	for _, tc := range []struct {
		name            string
		keystore        *fakeKeystore
		disableKeystore bool
		wantDelivered   bool
		wantAdds        int
		wantUpdates     int
	}{
		{
			name:          "keystore empty, secret added",
			keystore:      &fakeKeystore{supported: true},
			wantDelivered: true,
			wantAdds:      1,
		},
		{
			name:          "keystore holds a different secret, so it is updated",
			keystore:      &fakeKeystore{supported: true, secret: "stale"},
			wantDelivered: true,
			wantUpdates:   1,
		},
		{
			name:          "keystore already holds this secret",
			keystore:      &fakeKeystore{supported: true, secret: "delivered"},
			wantDelivered: true,
		},
		{
			// The delivery copy has to survive so the next start can retry.
			name:          "add fails",
			keystore:      &fakeKeystore{supported: true, addErr: errors.New("boom")},
			wantDelivered: false,
			wantAdds:      1,
		},
		{
			name:          "update fails",
			keystore:      &fakeKeystore{supported: true, secret: "stale", updateErr: errors.New("boom")},
			wantDelivered: false,
			wantUpdates:   1,
		},
		{
			name:          "keystore unreadable",
			keystore:      &fakeKeystore{supported: true, getErr: errors.New("boom")},
			wantDelivered: false,
		},
		{
			// With no keystore there is nothing to sync into, so the delivery copy is left alone.
			name:          "keystore unsupported",
			keystore:      &fakeKeystore{supported: false},
			wantDelivered: false,
		},
		{
			name:            "keystore disabled",
			keystore:        &fakeKeystore{supported: true},
			disableKeystore: true,
			wantDelivered:   false,
		},
		{
			// The keystore took the write without storing it. Nothing errors, so only the re-read catches it.
			name:          "add stores the wrong secret",
			keystore:      &fakeKeystore{supported: true, corruptOnWrite: true},
			wantDelivered: false,
			wantAdds:      1,
		},
		{
			name:          "update stores the wrong secret",
			keystore:      &fakeKeystore{supported: true, secret: "stale", corruptOnWrite: true},
			wantDelivered: false,
			wantUpdates:   1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var set string
			delivered := false

			err := loadEnrollSecret("delivered", tc.keystore, tc.disableKeystore,
				func(secret string) error { set = secret; return nil },
				func() { delivered = true },
			)

			require.NoError(t, err)
			require.Equal(t, "delivered", set, "the secret must become active regardless of keystore outcome")
			require.Equal(t, tc.wantDelivered, delivered)
			require.Equal(t, tc.wantAdds, tc.keystore.addCalls)
			require.Equal(t, tc.wantUpdates, tc.keystore.updateCalls)
		})
	}
}

func TestLoadEnrollSecretPropagatesSetFailure(t *testing.T) {
	delivered := false

	err := loadEnrollSecret("delivered", &fakeKeystore{supported: true}, false,
		func(string) error { return errors.New("boom") },
		func() { delivered = true },
	)

	require.Error(t, err)
	require.False(t, delivered, "a secret that could not be made active must not have its delivery copy discarded")
}

func TestLoadDeliveredEnrollSecret(t *testing.T) {
	for _, tc := range []struct {
		name       string
		readErr    error
		clearErr   error
		wantLoaded bool
		wantErr    bool
	}{
		{
			// The ordinary state on a host that has already loaded its secret: nothing waiting is not
			// an error, so orbit falls through to the file and keystore rather than failing to start.
			name:    "nothing waiting",
			readErr: profiles.ErrEnrollSecretNotFound,
		},
		{
			// Platforms with no delivery channel at all take the same path.
			name:    "no delivery channel on this platform",
			readErr: profiles.ErrNotImplemented,
		},
		{
			name:    "delivery channel fails",
			readErr: errors.New("registry exploded"),
			wantErr: true,
		},
		{
			name:       "secret waiting",
			wantLoaded: true,
		},
		{
			// Not fatal: the secret is already in the keystore, so orbit can still enroll. The value
			// lingering only means the next start loads it again, harmlessly.
			name:       "clearing the delivered copy fails",
			clearErr:   errors.New("registry locked"),
			wantLoaded: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ks := &fakeKeystore{supported: true}
			cleared := false
			var set string

			// Fleet may write the same secret to the installer's file as well, so that an older fleetd
			// that cannot read the registry still enrolls. Loading has to retire that copy too.
			secretPath := filepath.Join(t.TempDir(), "secret.txt")
			require.NoError(t, os.WriteFile(secretPath, []byte("delivered"), 0o600))

			loaded, err := loadDeliveredEnrollSecret(
				func() (string, error) { return "delivered", tc.readErr },
				func() error { cleared = true; return tc.clearErr },
				secretPath, ks, false,
				func(secret string) error { set = secret; return nil },
			)

			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantLoaded, loaded)

			// Loading is all or nothing: the secret reaches the keystore, becomes active, and both copies
			// it was delivered in are retired. Otherwise none of that happens and the copies stay put.
			_, statErr := os.Stat(secretPath)
			if tc.wantLoaded {
				require.Equal(t, 1, ks.addCalls)
				require.Equal(t, "delivered", set)
				require.True(t, cleared, "the registry copy must be cleared")
				require.ErrorIs(t, statErr, os.ErrNotExist, "the installer's copy must not outlive loading")
			} else {
				require.Zero(t, ks.addCalls)
				require.Empty(t, set)
				require.False(t, cleared, "the delivery copy is discarded only once stored")
				require.NoError(t, statErr, "a secret that was not loaded leaves the file for the file path to read")
			}
		})
	}

	t.Run("without a keystore the enroll secret file becomes the store, created or replaced", func(t *testing.T) {
		for _, existing := range []string{"", "an older, longer secret"} {
			secretPath := filepath.Join(t.TempDir(), "secret.txt")
			if existing != "" {
				require.NoError(t, os.WriteFile(secretPath, []byte(existing), 0o644))
			}
			cleared := false
			var set string

			loaded, err := loadDeliveredEnrollSecret(
				func() (string, error) { return "delivered", nil },
				func() error { cleared = true; return nil },
				secretPath, &fakeKeystore{supported: true}, true,
				func(secret string) error { set = secret; return nil },
			)
			require.NoError(t, err)
			require.True(t, loaded)
			require.Equal(t, "delivered", set)
			// Left in the registry, the delivered copy would win every start and enroll attempt, even once spent.
			require.True(t, cleared)
			got, err := os.ReadFile(secretPath)
			require.NoError(t, err)
			require.Equal(t, "delivered", string(got), "the next start must read it from the file")
			if runtime.GOOS != "windows" {
				info, err := os.Stat(secretPath)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(constant.DefaultFileMode), info.Mode().Perm())
			}
		}
	})

	t.Run("without a keystore or an enroll secret path the delivered copy stays the store", func(t *testing.T) {
		cleared := false
		loaded, err := loadDeliveredEnrollSecret(
			func() (string, error) { return "delivered", nil },
			func() error { cleared = true; return nil },
			"", &fakeKeystore{supported: false}, false,
			func(string) error { return nil },
		)
		require.NoError(t, err)
		require.True(t, loaded)
		require.False(t, cleared, "with no path configured, no file would be read back on the next start")
	})
}

func TestThrottledMDMSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var syncs atomic.Int32
		enrolled := false
		syncMDM := throttledMDMSync(5*time.Minute,
			func() bool { return enrolled },
			func() error { syncs.Add(1); return nil },
		)
		trigger := func() {
			syncMDM()
			synctest.Wait()
		}

		// No Fleet MDM enrollment means no channel to sync, and the check must not use up the interval.
		trigger()
		require.Zero(t, syncs.Load())

		enrolled = true
		trigger()
		require.EqualValues(t, 1, syncs.Load())

		// A burst, such as rejected enroll retries, triggers a single sync.
		time.Sleep(time.Minute)
		trigger()
		require.EqualValues(t, 1, syncs.Load())

		time.Sleep(5 * time.Minute)
		trigger()
		require.EqualValues(t, 2, syncs.Load())
	})
}
