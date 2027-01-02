package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	setupexperience "github.com/fleetdm/fleet/v4/orbit/pkg/setup_experience"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeKeystore is a test double for enrollSecretKeystore.
type fakeKeystore struct {
	supported bool
	secret    string
	getErr    error
	addErr    error
	updateErr error
	// corruptOnWrite accepts a write but reports a different value afterwards
	corruptOnWrite bool

	getCalls    int
	addCalls    int
	updateCalls int
}

func (f *fakeKeystore) Supported() bool { return f.supported }
func (f *fakeKeystore) Name() string    { return "fake keystore" }

func (f *fakeKeystore) GetSecret() (string, error) {
	f.getCalls++
	if f.getErr != nil {
		return "", f.getErr
	}
	return f.secret, nil
}

func (f *fakeKeystore) AddSecret(secret string) error {
	f.addCalls++
	if f.addErr != nil {
		return f.addErr
	}
	f.store(secret)
	return nil
}

func (f *fakeKeystore) UpdateSecret(secret string) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	f.store(secret)
	return nil
}

func (f *fakeKeystore) store(secret string) {
	if f.corruptOnWrite {
		secret = "corrupted"
	}
	f.secret = secret
}

func TestReadEnrollSecretFromFile(t *testing.T) {
	t.Run("empty file does not touch keystore or set the secret", func(t *testing.T) {
		// Reproduces the --use-system-configuration ABM scenario: an empty
		// secret.txt must not trigger keystore.AddSecret (which rejects empty
		// secrets with "secret cannot be empty").
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("   \n"), 0o600))

		ks := &fakeKeystore{supported: true}
		var setCalled bool
		err := readEnrollSecretFromFile(path, ks, false, func(string) error {
			setCalled = true
			return nil
		})
		require.NoError(t, err)
		require.False(t, setCalled, "enroll secret should not be set from an empty file")
		require.Zero(t, ks.addCalls, "AddSecret must not be attempted with an empty secret")
		require.Zero(t, ks.getCalls)
		require.FileExists(t, path, "empty file should be left untouched")
	})

	t.Run("empty file does not touch an existing keystore secret", func(t *testing.T) {
		// With a populated keystore, the old code reached the update branch and
		// logged a spurious "failed to update enroll secret" warning (UpdateSecret
		// rejects the empty secret). The early return must skip the keystore
		// entirely and leave the stored secret intact.
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("\n  \n"), 0o600))

		ks := &fakeKeystore{supported: true, secret: "existing"}
		err := readEnrollSecretFromFile(path, ks, false, func(string) error {
			t.Fatal("setSecret must not be called for an empty file")
			return nil
		})
		require.NoError(t, err)
		require.Zero(t, ks.getCalls, "keystore must not be queried for an empty file")
		require.Zero(t, ks.addCalls)
		require.Zero(t, ks.updateCalls)
		require.Equal(t, "existing", ks.secret, "existing keystore secret must be preserved")
	})

	t.Run("missing file is a no-op when keystore is supported", func(t *testing.T) {
		ks := &fakeKeystore{supported: true}
		err := readEnrollSecretFromFile(filepath.Join(t.TempDir(), "missing.txt"), ks, false, func(string) error {
			return nil
		})
		require.NoError(t, err)
	})

	t.Run("missing file errors when keystore is unsupported", func(t *testing.T) {
		ks := &fakeKeystore{supported: false}
		err := readEnrollSecretFromFile(filepath.Join(t.TempDir(), "missing.txt"), ks, false, func(string) error {
			return nil
		})
		require.Error(t, err)
	})

	t.Run("missing file errors as ErrNotExist when keystore is disabled", func(t *testing.T) {
		// The --use-system-configuration loop relies on errors.Is(err, os.ErrNotExist)
		// matching through the wrap to keep polling when the local secret file is
		// absent during bootstrap.
		ks := &fakeKeystore{supported: true}
		err := readEnrollSecretFromFile(filepath.Join(t.TempDir(), "missing.txt"), ks, true, func(string) error {
			return nil
		})
		require.Error(t, err)
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("adds secret to empty keystore and deletes file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte(" mysecret \n"), 0o600))

		ks := &fakeKeystore{supported: true}
		var got string
		err := readEnrollSecretFromFile(path, ks, false, func(s string) error {
			got = s
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, "mysecret", got)
		require.Equal(t, 1, ks.addCalls)
		require.Equal(t, "mysecret", ks.secret)
		require.NoFileExists(t, path, "file should be deleted once stored in keystore")
	})

	t.Run("disabled keystore sets secret but does not store or delete", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("mysecret"), 0o600))

		ks := &fakeKeystore{supported: true}
		var got string
		err := readEnrollSecretFromFile(path, ks, true, func(s string) error {
			got = s
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, "mysecret", got)
		require.Zero(t, ks.addCalls)
		require.FileExists(t, path)
	})

	t.Run("matching keystore secret deletes file without writing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("mysecret"), 0o600))

		ks := &fakeKeystore{supported: true, secret: "mysecret"}
		err := readEnrollSecretFromFile(path, ks, false, func(string) error { return nil })
		require.NoError(t, err)
		require.Zero(t, ks.addCalls)
		require.Zero(t, ks.updateCalls)
		require.NoFileExists(t, path)
	})

	t.Run("different keystore secret is updated", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.txt")
		require.NoError(t, os.WriteFile(path, []byte("newsecret"), 0o600))

		ks := &fakeKeystore{supported: true, secret: "oldsecret"}
		err := readEnrollSecretFromFile(path, ks, false, func(string) error { return nil })
		require.NoError(t, err)
		require.Equal(t, 1, ks.updateCalls)
		require.Equal(t, "newsecret", ks.secret)
		require.NoFileExists(t, path)
	})
}

func TestRestrictEnrollSecretFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes don't reflect ACLs on Windows")
	}

	path := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(path, []byte("mysecret"), 0o644))
	restrictEnrollSecretFile(path)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(constant.DefaultFileMode), info.Mode().Perm())
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "mysecret", string(b))

	missing := filepath.Join(t.TempDir(), "missing.txt")
	restrictEnrollSecretFile(missing)
	require.NoFileExists(t, missing)
}

func TestTryReadEnrollSecretFromKeystore(t *testing.T) {
	t.Run("empty keystore is not an error", func(t *testing.T) {
		// Regression for the malformed `%!w(<nil>)` log: an empty keystore must
		// return nil (nothing to load), not a wrapped nil error.
		ks := &fakeKeystore{supported: true, secret: ""}
		var setCalled bool
		err := tryReadEnrollSecretFromKeystore("", ks, false, func(string) error {
			setCalled = true
			return nil
		})
		require.NoError(t, err)
		require.False(t, setCalled)
	})

	t.Run("propagates keystore read error", func(t *testing.T) {
		ks := &fakeKeystore{supported: true, getErr: errors.New("boom")}
		err := tryReadEnrollSecretFromKeystore("", ks, false, func(string) error { return nil })
		require.Error(t, err)
		require.Contains(t, err.Error(), "boom")
	})

	t.Run("loads secret from keystore", func(t *testing.T) {
		ks := &fakeKeystore{supported: true, secret: "fromkeystore"}
		var got string
		err := tryReadEnrollSecretFromKeystore("", ks, false, func(s string) error {
			got = s
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, "fromkeystore", got)
	})

	t.Run("no-op when secret already set", func(t *testing.T) {
		ks := &fakeKeystore{supported: true, secret: "fromkeystore"}
		err := tryReadEnrollSecretFromKeystore("already-set", ks, false, func(string) error { return nil })
		require.NoError(t, err)
		require.Zero(t, ks.getCalls)
	})

	t.Run("no-op when keystore unsupported", func(t *testing.T) {
		ks := &fakeKeystore{supported: false}
		err := tryReadEnrollSecretFromKeystore("", ks, false, func(string) error { return nil })
		require.NoError(t, err)
		require.Zero(t, ks.getCalls)
	})

	t.Run("no-op when keystore disabled", func(t *testing.T) {
		ks := &fakeKeystore{supported: true, secret: "fromkeystore"}
		err := tryReadEnrollSecretFromKeystore("", ks, true, func(string) error { return nil })
		require.NoError(t, err)
		require.Zero(t, ks.getCalls)
	})
}

func TestCfgsDiffer(t *testing.T) {
	for _, tc := range []struct {
		name           string
		overrideCfg    *serverOverridesConfig
		orbitConfig    *fleet.OrbitConfig
		desktopEnabled bool
		expected       bool
	}{
		{
			name:        "initial set of remote configuration",
			overrideCfg: &serverOverridesConfig{},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Orbit:    "stable",
					Osqueryd: "stable",
					Desktop:  "stable",
				},
			},
			desktopEnabled: false,
			expected:       false,
		},
		{
			name:        "initial set of remote configuration, omit some channels",
			overrideCfg: &serverOverridesConfig{},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Orbit: "stable",
				},
			},
			desktopEnabled: false,
			expected:       false,
		},
		{
			name:        "initial set of remote configuration, change orbit and omit some channels",
			overrideCfg: &serverOverridesConfig{},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Orbit: "edge",
				},
			},
			desktopEnabled: false,
			expected:       true,
		},
		{
			name:        "initial set of remote configuration, set desktop when Fleet Desktop disabled",
			overrideCfg: &serverOverridesConfig{},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Desktop: "foobar",
				},
			},
			desktopEnabled: false,
			expected:       false,
		},
		{
			name:        "initial set of remote configuration, set desktop with Fleet Desktop enabled",
			overrideCfg: &serverOverridesConfig{},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Desktop: "foobar",
				},
			},
			desktopEnabled: true,
			expected:       true,
		},
		{
			name: "overrides update, set desktop with Fleet Desktop enabled",
			overrideCfg: &serverOverridesConfig{
				DesktopChannel: "other",
			},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Desktop: "foobar",
				},
			},
			desktopEnabled: true,
			expected:       true,
		},
		{
			name: "overrides update, change orbit",
			overrideCfg: &serverOverridesConfig{
				OrbitChannel: "first",
			},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Orbit: "second",
				},
			},
			desktopEnabled: false,
			expected:       true,
		},
		{
			name: "overrides update, change osqueryd",
			overrideCfg: &serverOverridesConfig{
				OsquerydChannel: "first",
			},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{
					Osqueryd: "second",
				},
			},
			desktopEnabled: false,
			expected:       true,
		},
		{
			name: "overrides update, empty means stable",
			overrideCfg: &serverOverridesConfig{
				OrbitChannel:    "stable",
				OsquerydChannel: "stable",
				DesktopChannel:  "stable",
			},
			orbitConfig: &fleet.OrbitConfig{
				UpdateChannels: &fleet.OrbitUpdateChannels{},
			},
			desktopEnabled: true,
			expected:       false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := cfgsDiffer(tc.overrideCfg, tc.orbitConfig, tc.desktopEnabled)
			require.Equal(t, tc.expected, v)
		})
	}
}

func TestProcessLog(t *testing.T) {
	runner := desktopRunner{}
	runner.errorNotifyCh = make(chan string, 1)

	// Nothing to report
	runner.processLog("")
	assert.Empty(t, runner.errorNotifyCh)
	assert.Nil(t, runner.errorsReported)

	// No errors found
	runner.processLog("line 1\nline 2")
	assert.Empty(t, runner.errorNotifyCh)
	assert.Nil(t, runner.errorsReported)

	// Process log with known error
	runner.processLog("line 1\n" + string(logErrorLaunchServicesSubstr) + "bozo")
	require.Len(t, runner.errorNotifyCh, 1)
	msg := <-runner.errorNotifyCh
	assert.Equal(t, string(logErrorLaunchServicesMsg), msg)

	// Process known error again
	runner.processLog(string(logErrorLaunchServicesSubstr))
	assert.Empty(t, runner.errorNotifyCh)

	// Process another error
	runner.processLog("line 1" + string(logErrorMissingExecSubstr) + "\nbozo")
	require.Len(t, runner.errorNotifyCh, 1)
	msg = <-runner.errorNotifyCh
	assert.Equal(t, string(logErrorMissingExecMsg), msg)
}

type fakeSetupExperienceClient struct {
	initResult  fleet.SetupExperienceInitResult
	initErr     error
	status      *fleet.SetupExperienceStatusPayload
	statusErr   error
	statusCalls int
	receivers   []fleet.OrbitConfigReceiver
}

func (f *fakeSetupExperienceClient) GetServerCapabilities() fleet.CapabilityMap {
	return fleet.CapabilityMap{fleet.CapabilityWebSetupExperience: {}}
}

func (f *fakeSetupExperienceClient) InitiateSetupExperience() (fleet.SetupExperienceInitResult, error) {
	return f.initResult, f.initErr
}

func (f *fakeSetupExperienceClient) RegisterConfigReceiver(cr fleet.OrbitConfigReceiver) {
	f.receivers = append(f.receivers, cr)
}

func (f *fakeSetupExperienceClient) GetSetupExperienceStatus(bool) (*fleet.SetupExperienceStatusPayload, error) {
	f.statusCalls++
	return f.status, f.statusErr
}

// fakeKeepAwake records the limits the computer is kept awake for, and how often that was stopped.
type fakeKeepAwake struct {
	limits []time.Duration
	stops  int
}

func (f *fakeKeepAwake) start(limit time.Duration) func() {
	f.limits = append(f.limits, limit)
	return func() { f.stops++ }
}

func (f *fakeSetupExperienceClient) poll() []error {
	var errs []error
	for _, r := range f.receivers {
		if err := r.Run(&fleet.OrbitConfig{}); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func TestProcessSetupExperience(t *testing.T) {
	pending := &fleet.SetupExperienceStatusPayload{
		Software: []*fleet.SetupExperienceStatusResult{{Name: "Firefox", Status: fleet.SetupExperienceStatusPending}},
	}
	cases := []struct {
		name            string
		client          *fakeSetupExperienceClient
		wantEnabled     bool
		wantStatusCalls int
	}{
		{
			name: "Fleet Free",
			client: &fakeSetupExperienceClient{
				initErr:   fleetclient.ErrMissingLicense,
				statusErr: fleetclient.ErrMissingLicense,
			},
		},
		{
			name: "setup experience not enabled for the host",
			client: &fakeSetupExperienceClient{
				initResult: fleet.SetupExperienceInitResult{Enabled: false},
				status:     &fleet.SetupExperienceStatusPayload{},
			},
		},
		{
			name: "setup experience enabled",
			client: &fakeSetupExperienceClient{
				initResult: fleet.SetupExperienceInitResult{Enabled: true},
				status:     pending,
			},
			wantEnabled:     true,
			wantStatusCalls: 3,
		},
		{
			name: "queued software not in the status yet",
			client: &fakeSetupExperienceClient{
				initResult: fleet.SetupExperienceInitResult{Enabled: true},
				status:     &fleet.SetupExperienceStatusPayload{},
			},
			wantEnabled:     true,
			wantStatusCalls: 3,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rootDir := t.TempDir()
			var pageOpens int
			awake := &fakeKeepAwake{}
			err := processSetupExperience(c.client, rootDir, func() error {
				pageOpens++
				return nil
			}, awake.start)
			require.NoError(t, err)

			info, err := setupexperience.ReadSetupExperienceStatusFile(rootDir)
			require.NoError(t, err)
			require.NotNil(t, info)
			require.Equal(t, c.wantEnabled, info.Enabled)

			var pollErrs []error
			for range 3 {
				pollErrs = append(pollErrs, c.client.poll()...)
			}
			require.Equal(t, c.wantStatusCalls, c.client.statusCalls, "setup experience status requests over 3 config polls")
			require.Empty(t, pollErrs)
			require.Zero(t, awake.stops)
			if c.wantEnabled {
				require.Equal(t, 1, pageOpens)
				require.Equal(t, []time.Duration{setupExperienceKeepAwakeLimit}, awake.limits)
			} else {
				require.Zero(t, pageOpens)
				require.Empty(t, awake.limits)
			}
		})
	}

	// fleetd restarted during the setup experience. A limit of zero or less keeps nothing awake.
	for name, c := range map[string]struct{ initiatedAgo, wantLimit time.Duration }{
		"kept awake for the rest of the limit": {time.Hour, setupExperienceKeepAwakeLimit - time.Hour},
		"clock set back since the start":       {-10 * time.Hour, setupExperienceKeepAwakeLimit},
	} {
		t.Run(name, func(t *testing.T) {
			rootDir := t.TempDir()
			require.NoError(t, setupexperience.WriteSetupExperienceStatusFile(rootDir, &setupexperience.SetupExperienceInfo{
				TimeInitiated: time.Now().Add(-c.initiatedAgo),
				Enabled:       true,
			}))
			client := &fakeSetupExperienceClient{status: &fleet.SetupExperienceStatusPayload{}}
			awake := &fakeKeepAwake{}
			require.NoError(t, processSetupExperience(client, rootDir, nil, awake.start))
			require.Len(t, awake.limits, 1)
			require.InDelta(t, c.wantLimit, awake.limits[0], float64(time.Minute))
			require.Empty(t, client.poll())
			require.Equal(t, 1, awake.stops, "the software is installed")
		})
	}
}

func TestMakeFleetURLFileReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits are not supported on Windows")
	}

	const fleetURL = "https://fleet.example.com"

	requireFile := func(t *testing.T, path string, mode os.FileMode, contents string) {
		t.Helper()
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, mode, info.Mode().Perm())
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, contents, string(b))
	}

	t.Run("only the URL file becomes world-readable", func(t *testing.T) {
		root := t.TempDir()
		urlPath := filepath.Join(root, constant.FleetURLFileName)
		secretPath := filepath.Join(root, constant.OsqueryEnrollSecretFileName)
		require.NoError(t, writeFleetURL(fleetURL, root))
		require.NoError(t, writeSecret("secret", root))
		requireFile(t, urlPath, 0o600, fleetURL)

		require.NoError(t, makeFleetURLFileReadable(root))
		requireFile(t, urlPath, 0o644, fleetURL)
		requireFile(t, secretPath, 0o600, "secret")

		// Rewriting the URL on the next startup keeps the file readable.
		require.NoError(t, writeFleetURL(fleetURL+"/new", root))
		requireFile(t, urlPath, 0o644, fleetURL+"/new")
	})

	t.Run("missing file is not an error", func(t *testing.T) {
		require.NoError(t, makeFleetURLFileReadable(t.TempDir()))
	})
}

type fakeDeviceToken struct {
	mu        sync.Mutex
	token     string
	readErr   error
	rotateErr error
	rotations int
}

func (f *fakeDeviceToken) Read() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.token, f.readErr
}

func (f *fakeDeviceToken) Rotate() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rotateErr != nil {
		return f.rotateErr
	}
	f.rotations++
	f.token = "rotated-" + strconv.Itoa(f.rotations)
	return nil
}

func (f *fakeDeviceToken) setRotateErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rotateErr = err
}

func (f *fakeDeviceToken) rotationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rotations
}

func TestZeroTouchSetupPageURL(t *testing.T) {
	browserURL := func(token string) string { return "https://fleet.example.com/device/" + token }
	pageURLFor := func(token string) string { return browserURL(token) + "?setup_only=1&sign_in_screen=1" }
	// checkToken answers like Fleet: known for a registered token, checkErr for the one fleetd sent at first.
	checkToken := func(checks *atomic.Int32, checkErr error) func(string) error {
		return func(token string) error {
			checks.Add(1)
			if token == "sent" {
				return checkErr
			}
			return nil
		}
	}

	for _, tc := range []struct {
		name          string
		checkErr      error
		wantToken     string
		wantChecks    int32
		wantRotations int
	}{
		{name: "known token", wantToken: "sent", wantChecks: 1},
		{
			name: "unknown token is registered once", checkErr: fleetclient.ErrUnauthenticated,
			wantToken: "rotated-1", wantChecks: 1, wantRotations: 1,
		},
		{
			name: "unreachable Fleet is checked again", checkErr: errors.New("HEAD /device/sent/ping: i/o timeout"),
			wantToken: "sent", wantChecks: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trw := &fakeDeviceToken{token: "sent"}
			var checks atomic.Int32
			pageURL := zeroTouchSetupPageURL(trw, checkToken(&checks, tc.checkErr), browserURL, time.Minute, time.Hour)
			for range 2 {
				got, err := pageURL()
				require.NoError(t, err)
				assert.Equal(t, pageURLFor(tc.wantToken), got)
			}
			// A check after the first one runs in the background.
			require.Eventually(t, func() bool { return checks.Load() == tc.wantChecks }, 5*time.Second, 10*time.Millisecond)
			assert.Never(t, func() bool { return checks.Load() > tc.wantChecks }, 100*time.Millisecond, 10*time.Millisecond)
			assert.Equal(t, tc.wantRotations, trw.rotationCount())
		})
	}

	t.Run("failed registration is retried", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent", rotateErr: errors.New("fleet unreachable")}
		var checks atomic.Int32
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, check, browserURL, time.Minute, time.Hour)
		got, err := pageURL()
		require.NoError(t, err)
		assert.Equal(t, pageURLFor("sent"), got)

		trw.setRotateErr(nil)
		require.Eventually(t, func() bool {
			got, err := pageURL()
			return err == nil && got == pageURLFor("rotated-1")
		}, 5*time.Second, 10*time.Millisecond)
		assert.EqualValues(t, 2, checks.Load())
	})

	t.Run("only the run's first check is waited for", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent", rotateErr: errors.New("registration refused")}
		var checks, calls atomic.Int32
		first, hang := make(chan struct{}), make(chan struct{})
		t.Cleanup(func() { close(hang) })
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			if calls.Add(1) == 1 {
				<-first
			} else {
				<-hang
			}
			return check(token)
		}, browserURL, 2*time.Second, time.Hour)
		// The first check outlasts the wait and then fails. The next one gets no answer, and no call waits for it.
		got, err := pageURL()
		require.NoError(t, err)
		assert.Equal(t, pageURLFor("sent"), got)
		close(first)
		deadline := time.Now().Add(5 * time.Second)
		for calls.Load() < 2 && time.Now().Before(deadline) {
			start := time.Now()
			_, err := pageURL()
			require.NoError(t, err)
			require.Less(t, time.Since(start), time.Second)
			time.Sleep(10 * time.Millisecond)
		}
		require.EqualValues(t, 2, calls.Load())
	})

	t.Run("a check Fleet doesn't answer doesn't hold up the caller", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent"}
		var checks atomic.Int32
		answer := make(chan struct{})
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			<-answer
			return check(token)
		}, browserURL, 10*time.Millisecond, time.Hour)
		for range 2 {
			got, err := pageURL()
			require.NoError(t, err)
			assert.Equal(t, pageURLFor("sent"), got)
		}

		// Once Fleet answers, the registered token is used, and no second check started meanwhile.
		close(answer)
		require.Eventually(t, func() bool {
			got, err := pageURL()
			return err == nil && got == pageURLFor("rotated-1")
		}, 5*time.Second, 10*time.Millisecond)
		assert.EqualValues(t, 1, checks.Load())
		assert.Equal(t, 1, trw.rotationCount())
	})

	t.Run("a check that fails after the caller stopped waiting is started again", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent"}
		var checks atomic.Int32
		answer := make(chan struct{})
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			if checks.Load() == 0 {
				<-answer
				checks.Add(1)
				return errors.New("500 Internal Server Error")
			}
			return check(token)
		}, browserURL, 10*time.Millisecond, time.Hour)
		got, err := pageURL()
		require.NoError(t, err)
		assert.Equal(t, pageURLFor("sent"), got)

		close(answer)
		require.Eventually(t, func() bool {
			got, err := pageURL()
			return err == nil && got == pageURLFor("rotated-1")
		}, 5*time.Second, 10*time.Millisecond)
		assert.EqualValues(t, 2, checks.Load())
		assert.Equal(t, 1, trw.rotationCount())
	})

	t.Run("a check that never ends is left behind", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent"}
		var checks, calls atomic.Int32
		hang := make(chan struct{})
		t.Cleanup(func() { close(hang) })
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			if calls.Add(1) == 1 {
				<-hang
				return errors.New("never answered")
			}
			return check(token)
		}, browserURL, 10*time.Millisecond, 500*time.Millisecond)
		got, err := pageURL()
		require.NoError(t, err)
		assert.Equal(t, pageURLFor("sent"), got)

		require.Eventually(t, func() bool {
			got, err := pageURL()
			return err == nil && got == pageURLFor("rotated-1")
		}, 5*time.Second, 10*time.Millisecond)
		assert.EqualValues(t, 2, calls.Load())
		assert.Equal(t, 1, trw.rotationCount())
	})

	t.Run("a slow check that starts after one was left behind isn't left behind too", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent"}
		var checks, calls atomic.Int32
		hang := make(chan struct{})
		t.Cleanup(func() { close(hang) })
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			if calls.Add(1) == 1 {
				<-hang
				return errors.New("never answered")
			}
			// Longer than wait, shorter than giveUp.
			time.Sleep(100 * time.Millisecond)
			return check(token)
		}, browserURL, 10*time.Millisecond, time.Second)
		require.Eventually(t, func() bool {
			got, err := pageURL()
			return err == nil && got == pageURLFor("rotated-1")
		}, 5*time.Second, 10*time.Millisecond)
		for range 3 {
			_, err := pageURL()
			require.NoError(t, err)
		}
		assert.EqualValues(t, 2, calls.Load())
		assert.Equal(t, 1, trw.rotationCount())
	})

	t.Run("a check left behind registers no token", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent"}
		var checks, calls atomic.Int32
		answer := make(chan struct{})
		check := checkToken(&checks, fleetclient.ErrUnauthenticated)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			if calls.Add(1) == 1 {
				<-answer
			}
			return check(token)
		}, browserURL, 10*time.Millisecond, 500*time.Millisecond)
		require.Eventually(t, func() bool {
			got, err := pageURL()
			return err == nil && got == pageURLFor("rotated-1")
		}, 5*time.Second, 10*time.Millisecond)

		// Fleet answers the check that was left behind: it rejects the token that check sent.
		close(answer)
		assert.Never(t, func() bool { return trw.rotationCount() > 1 }, 200*time.Millisecond, 10*time.Millisecond)
		assert.EqualValues(t, 2, checks.Load())
	})

	t.Run("a check that finished after the caller stopped waiting isn't left behind", func(t *testing.T) {
		trw := &fakeDeviceToken{token: "sent"}
		var checks atomic.Int32
		answer, answered := make(chan struct{}), make(chan struct{})
		check := checkToken(&checks, nil)
		pageURL := zeroTouchSetupPageURL(trw, func(token string) error {
			if checks.Load() == 0 {
				<-answer
				defer close(answered)
			}
			return check(token)
		}, browserURL, 10*time.Millisecond, 50*time.Millisecond)
		got, err := pageURL()
		require.NoError(t, err)
		assert.Equal(t, pageURLFor("sent"), got)

		close(answer)
		<-answered
		// Past giveUp, with the check's answer waiting to be read.
		time.Sleep(200 * time.Millisecond)
		got, err = pageURL()
		require.NoError(t, err)
		assert.Equal(t, pageURLFor("sent"), got)
		assert.EqualValues(t, 1, checks.Load())
	})

	t.Run("empty token", func(t *testing.T) {
		trw := &fakeDeviceToken{token: ""}
		_, err := zeroTouchSetupPageURL(trw, func(string) error { return nil }, browserURL, time.Minute, time.Hour)()
		require.Error(t, err)
	})

	t.Run("unreadable token", func(t *testing.T) {
		trw := &fakeDeviceToken{readErr: os.ErrNotExist}
		_, err := zeroTouchSetupPageURL(trw, func(string) error { return nil }, browserURL, time.Minute, time.Hour)()
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestOsqueryFlagsAfterFlagfile(t *testing.T) {
	for _, tc := range []struct {
		name           string
		scriptsEnabled bool
		want           []string
	}{
		{name: "scripts disabled", want: []string{"--host-identifier", "uuid", "--logger_path", "/opt/orbit/osquery_log"}},
		{name: "scripts enabled", scriptsEnabled: true, want: []string{"--host-identifier", "uuid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, osqueryFlagsAfterFlagfile("uuid", "/opt/orbit/osquery_log", tc.scriptsEnabled))
		})
	}
}

func TestUseInstanceHostIdentifier(t *testing.T) {
	const (
		hardwareUUID = "4C4C4544-0051-3610-8052-B4C04F4D5433"
		instanceID   = "0d1e3c5a-9b1f-4a70-9a57-6d6f0a1f2b3c"
	)
	for _, tc := range []struct {
		name       string
		goos       string
		instanceID string
		wantUUID   string
	}{
		{name: "linux reports the instance ID as its UUID", goos: "linux", instanceID: instanceID, wantUUID: instanceID},
		{name: "linux keeps the hardware UUID without an instance ID", goos: "linux", wantUUID: hardwareUUID},
		{name: "macOS keeps the hardware UUID", goos: "darwin", instanceID: instanceID, wantUUID: hardwareUUID},
		{name: "windows keeps the hardware UUID", goos: "windows", instanceID: instanceID, wantUUID: hardwareUUID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostInfo := fleet.OrbitHostInfo{HardwareUUID: hardwareUUID}
			useInstanceHostIdentifier(&hostInfo, tc.instanceID, tc.goos)
			assert.Equal(t, tc.instanceID, hostInfo.OsqueryIdentifier)
			assert.Equal(t, tc.wantUUID, hostInfo.HardwareUUID)
		})
	}
}
