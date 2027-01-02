package client

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewOrbitClientBypassEndUserAuth(t *testing.T) {
	newClient := func(bypassEndUserAuth bool) *OrbitClient {
		oc, err := NewOrbitClient(
			t.TempDir(),
			"https://fleet.example.com",
			"",
			true,
			"secret",
			nil,
			fleet.OrbitHostInfo{HardwareUUID: "uuid", Hostname: "host"},
			nil,
			nil,
			"",
			bypassEndUserAuth,
		)
		require.NoError(t, err)
		return oc
	}

	// With bypass enabled, orbit must not advertise the end-user auth capability.
	require.NotContains(t, newClient(true).ClientCapabilities, fleet.CapabilityEndUserAuth)

	// Without bypass, capabilities are unchanged from the default set.
	require.Equal(t, fleet.GetOrbitClientCapabilities(), newClient(false).ClientCapabilities)
}

func clientWithConfig(t *testing.T, cfg *fleet.OrbitConfig) *OrbitClient {
	srv := &configServer{}
	srv.set(*cfg)
	return newNudgeTestClient(t, srv)
}

func TestOrbitClientResponseHeaderTimeout(t *testing.T) {
	orig := responseHeaderTimeout
	responseHeaderTimeout = 100 * time.Millisecond
	t.Cleanup(func() { responseHeaderTimeout = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("installer"))
	}))
	t.Cleanup(srv.Close)

	oc, err := NewOrbitClient(t.TempDir(), srv.URL, "", true, "secret", nil,
		fleet.OrbitHostInfo{HardwareUUID: "uuid", Hostname: "host"}, nil, nil, "", false)
	require.NoError(t, err)
	_, err = oc.DownloadSoftwareInstallerFromURL(srv.URL+"/app.pkg", "app.pkg", t.TempDir(), nil)
	require.ErrorContains(t, err, "timeout awaiting response headers")
}

func TestConfigReceiverCalls(t *testing.T) {
	var called1, called2 bool

	testmsg := json.RawMessage(`"testing"`)

	rfunc1 := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		if !reflect.DeepEqual(cfg.Flags, testmsg) {
			return errors.New("not equal testmsg")
		}
		called1 = true
		return nil
	})
	rfunc2 := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		if !reflect.DeepEqual(cfg.Flags, testmsg) {
			return errors.New("not equal testmsg")
		}
		called2 = true
		return nil
	})

	client := clientWithConfig(t, &fleet.OrbitConfig{Flags: testmsg})
	client.RegisterConfigReceiver(rfunc1)
	client.RegisterConfigReceiver(rfunc2)

	err := client.RunConfigReceivers()
	require.NoError(t, err)

	require.True(t, called1)
	require.True(t, called2)
}

func TestConfigReceiverErrors(t *testing.T) {
	var called1, called2 bool

	rfunc1 := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		called1 = true
		return nil
	})
	rfunc2 := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		called2 = true
		return nil
	})
	err1 := errors.New("error1")
	err2 := errors.New("error2")
	efunc1 := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		return err1
	})
	efunc2 := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		return err2
	})
	// Make sure we don't get stuck or crash on receiver panic
	pfunc := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		panic("woah")
	})

	client := clientWithConfig(t, &fleet.OrbitConfig{})
	client.RegisterConfigReceiver(efunc1)
	client.RegisterConfigReceiver(rfunc1)
	client.RegisterConfigReceiver(efunc2)
	client.RegisterConfigReceiver(rfunc2)
	client.RegisterConfigReceiver(pfunc)

	err := client.RunConfigReceivers()
	require.ErrorIs(t, err, err1)
	require.ErrorIs(t, err, err2)

	require.True(t, called1)
	require.True(t, called2)
}

func TestExecuteConfigReceiversCancel(t *testing.T) {
	client := clientWithConfig(t, &fleet.OrbitConfig{})
	client.DefaultConfigPollInterval = 100 * time.Millisecond

	var calls1, calls2 int
	requiredCalls := 4

	cfunc := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		calls1++
		if calls1 == requiredCalls {
			client.receiverUpdateCancelFunc()
		}
		return nil
	})

	rfunc := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		calls2++
		return nil
	})

	client.RegisterConfigReceiver(cfunc)
	client.RegisterConfigReceiver(rfunc)

	err := client.ExecuteConfigReceivers()

	require.Nil(t, err)
	require.Equal(t, requiredCalls, calls1)
	require.Equal(t, requiredCalls, calls2)
}

func TestExecuteConfigReceiversInterrupt(t *testing.T) {
	client := clientWithConfig(t, &fleet.OrbitConfig{})
	defer client.receiverUpdateCancelFunc()

	client.DefaultConfigPollInterval = 100 * time.Millisecond

	var called bool
	rfunc := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		called = true
		return nil
	})

	client.RegisterConfigReceiver(rfunc)

	finChan := make(chan error)
	go func() {
		finChan <- client.ExecuteConfigReceivers()
	}()

	go func() {
		time.Sleep(500 * time.Millisecond)
		client.receiverUpdateCancelFunc()
	}()

	select {
	case err := <-finChan:
		require.Nil(t, err)
		require.True(t, called)
	case <-time.NewTimer(2 * time.Second).C:
		require.Fail(t, "receiver interrupt cancel didn't work")
	}
}

func TestExecuteConfigReceiversNoBackoffOnError(t *testing.T) {
	client := clientWithConfig(t, &fleet.OrbitConfig{})
	client.DefaultConfigPollInterval = 500 * time.Millisecond

	var callTimes []time.Time
	targetCalls := 4

	rfunc := fleet.OrbitConfigReceiverFunc(func(cfg *fleet.OrbitConfig) error {
		callTimes = append(callTimes, time.Now())
		if len(callTimes) >= targetCalls {
			client.receiverUpdateCancelFunc()
			return nil
		}
		return errors.New("receiver failed")
	})

	client.RegisterConfigReceiver(rfunc)

	done := make(chan error, 1)
	go func() { done <- client.ExecuteConfigReceivers() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("test timed out waiting for ExecuteConfigReceivers")
	}
	require.Len(t, callTimes, targetCalls)

	// Errors don't grow the interval: every run is a default interval after the previous one.
	for i := 1; i < len(callTimes); i++ {
		assert.Less(t, callTimes[i].Sub(callTimes[i-1]), 900*time.Millisecond, "interval %d->%d", i-1, i)
	}
}

func TestOpenSSOWindowIfDue(t *testing.T) {
	oc := &OrbitClient{}
	require.False(t, oc.openSSOWindowIfDue(), "no function set")

	var opened int
	var result error
	oc.SetOpenSSOWindowFunc(func() error { opened++; return result })

	result = ErrSSOWindowNotOpened
	require.True(t, oc.openSSOWindowIfDue())
	require.True(t, oc.openSSOWindowIfDue())
	require.Equal(t, 2, opened, "asked again at the next retry")

	result = errors.New("no browser")
	require.False(t, oc.openSSOWindowIfDue())
	require.Equal(t, 3, opened)

	result = nil
	require.True(t, oc.openSSOWindowIfDue())
	require.True(t, oc.openSSOWindowIfDue())
	require.Equal(t, 4, opened, "not opened again within the interval")
}

func TestSSOWindowReopenSchedule(t *testing.T) {
	var opened int
	oc := &OrbitClient{}
	oc.SetOpenSSOWindowFunc(func() error { opened++; return nil })
	openAfter := func(elapsed time.Duration) bool {
		before := opened
		if schedule, ok := oc.ssoWindowSchedules[""]; ok {
			schedule.lastOpen = time.Now().Round(0).Add(-elapsed)
			oc.ssoWindowSchedules[""] = schedule
		}
		require.True(t, oc.openSSOWindowIfDue())
		return opened > before
	}

	require.True(t, openAfter(0), "opens right away")
	for i := range 3 {
		require.False(t, openAfter(59*time.Minute), "hourly reopen %d", i+1)
		require.True(t, openAfter(time.Hour), "hourly reopen %d", i+1)
	}
	for i := range 3 {
		require.False(t, openAfter(23*time.Hour), "daily reopen %d", i+1)
		require.True(t, openAfter(24*time.Hour), "daily reopen %d", i+1)
	}

	require.True(t, openAfter(-time.Hour), "clock set back")
}

func TestSSOWindowOpensForEachUser(t *testing.T) {
	var opened int
	var user string
	var userErr error
	oc := &OrbitClient{}
	oc.SetOpenSSOWindowFunc(func() error { opened++; return nil })
	oc.SetLoginUserFunc(func() (string, error) { return user, userErr })
	opensFor := func(name string, err error) bool {
		before := opened
		user, userErr = name, err
		require.True(t, oc.openSSOWindowIfDue())
		return opened > before
	}

	require.True(t, opensFor("admin", nil))
	require.False(t, opensFor("admin", nil))
	require.False(t, opensFor("", nil), "admin logged out")
	require.False(t, opensFor("", errors.New("lookup failed")))
	require.True(t, opensFor("enduser", nil), "end user logged in")
	require.False(t, opensFor("enduser", nil))
	require.False(t, opensFor("admin", nil), "switching back doesn't add another tab")

	schedule := oc.ssoWindowSchedules["enduser"]
	schedule.lastOpen = schedule.lastOpen.Add(-time.Hour)
	oc.ssoWindowSchedules["enduser"] = schedule
	require.False(t, opensFor("admin", nil), "only the end user's window is due")
	require.True(t, opensFor("enduser", nil))
}

func TestSSOWindowScheduleResetsOnEnroll(t *testing.T) {
	_, nodeKeyPath := newNodeKeyFile(t, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeEnrollResponse(t, w, "new-key")
	}))
	t.Cleanup(srv.Close)

	oc := newReenrollTestClient(t, srv.URL, nodeKeyPath)
	oc.ssoWindowSchedules = map[string]ssoWindowSchedule{"": {lastOpen: time.Now(), opens: 4}}
	require.False(t, oc.ssoWindowSchedules[""].due())

	_, err := oc.getNodeKeyOrEnroll()
	require.NoError(t, err)
	require.True(t, oc.ssoWindowSchedules[""].due())
}
